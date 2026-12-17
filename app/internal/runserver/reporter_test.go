package runserver

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/panelshot"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// reportGrafana는 지표는 이미지·요청 수만, annotation은 태그별 목록을 준다.
type reportGrafana struct {
	items map[string][]grafana.Item
}

func (g reportGrafana) PromInstant(_ context.Context, q string, _ time.Time) ([]grafana.PromSample, error) {
	switch {
	case strings.Contains(q, "kube_pod_container_info"):
		return []grafana.PromSample{{Metric: map[string]string{"namespace": "ota", "container": "orbit-server", "image": "sha256:d423ed2f", "image_spec": "ghcr.io/orbit/server:1.4.0@sha256:d12cda3a"}, Value: 1}}, nil
	case strings.Contains(q, `status=~"5.."`):
		return []grafana.PromSample{{Value: 50}}, nil
	case strings.Contains(q, "sum(increase(http_server_requests_seconds_count"):
		return []grafana.PromSample{{Value: 1000}}, nil
	}
	return nil, nil
}

func (g reportGrafana) Msearch(context.Context, string, []any) ([]json.RawMessage, error) {
	return nil, errors.New("로그 없음")
}

func (g reportGrafana) List(_ context.Context, tag string, _ int) ([]grafana.Item, error) {
	return g.items[tag], nil
}

type specFleet struct{ jobFleet }

func (f *specFleet) Status(context.Context) (fleet.Snapshot, error) {
	return fleet.Snapshot{Batches: []fleet.BatchSummary{{Name: "b1", Total: 200}, {Name: "b2", Total: 100}}}, nil
}

func (f *specFleet) BatchSpec(_ context.Context, batch string) (fleet.Spec, error) {
	if batch == "b1" {
		return fleet.Spec{AgentVersion: "0.9.1"}, nil
	}
	return fleet.Spec{}, errors.New("컨테이너 없음")
}

func TestReporterWrite(t *testing.T) {
	start := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	g := reportGrafana{items: map[string][]grafana.Item{
		launchTag: {
			{Time: start.Add(-2 * time.Hour).UnixMilli(), Text: "b1 200대 · 접속 주소 192.168.100.102 (접속 주소 고정)"},
			{Time: start.Add(-48 * time.Hour).UnixMilli(), Text: "너무 옛 띄우기"},
		},
		pinTag: {{Time: start.Add(time.Minute).UnixMilli(), Text: "단계 1 시작"}},
	}}
	errRate := 1.0
	var sent []string
	p := &Reporter{
		Fleet: &specFleet{}, Grafana: g, GrafanaURL: "http://grafana", Stats: &fakeScenarioOTA{},
		Criteria:   runreport.Criteria{ErrorRatePercent: &errRate},
		AgentImage: "ghcr.io/orbit/agent", Access: "접속 주소 고정 192.168.100.102", Dir: "/var/lib/orbit-runserver",
		Notify: func(_ context.Context, text string) error { sent = append(sent, text); return nil },
		Now:    func() time.Time { return end.Add(time.Minute) },
	}
	st := scenario.State{File: "canary.scenario", Scenario: scenario.Scenario{Title: "카나리"}, StartedAt: start}
	files := map[string]string{}
	rep, err := p.Write(context.Background(), runqueue.Job{ID: 7}, st, end, func(name string, data []byte) error {
		files[name] = string(data)
		return nil
	})
	require.NoError(t, err)

	assert.Equal(t, []string{VerdictFile, VerdictJSONFile, RangeFile, ReportFile, ReportCSVFile}, rep.Files)
	for _, name := range rep.Files {
		assert.Contains(t, files, name)
	}
	assert.Equal(t, runreport.Fail, rep.Verdict.Outcome, "오류율 5%는 기준 1%를 넘는다")
	assert.Equal(t, start, rep.Range.From)
	assert.Equal(t, end, rep.Range.To)

	v := files[VerdictFile]
	assert.Contains(t, v, "# 회차 7 판정: 카나리")
	assert.Contains(t, v, "| 차량 수 (io) | 300대 |")
	assert.Contains(t, v, "| 묶음 b1 | 200대 · agent ghcr.io/orbit/agent:0.9.1 |")
	assert.Contains(t, v, "| 묶음 b2 | 100대 · agent 읽지 못함 |")
	assert.Contains(t, v, "| server 이미지 | orbit-server ghcr.io/orbit/server:1.4.0 |")
	assert.Contains(t, v, "| 유실 건수 | 미정 | 재지 못함 | 재지 못함 | 등록한 캠페인 없음 |")
	assert.NotContains(t, v, "너무 옛 띄우기")
	assert.NotContains(t, v, "192.168.100.102", "보고서는 가림 필터를 거친다")
	assert.Contains(t, files[RangeFile], "단계 1 시작")
	assert.Contains(t, files[RangeFile], "## 시험 조건")

	var back runreport.Report
	require.NoError(t, json.Unmarshal([]byte(files[VerdictJSONFile]), &back))
	assert.Equal(t, int64(7), back.RunID)

	require.NoError(t, p.Send(context.Background(), rep))
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0], "**[불합격]** 회차 7 · 카나리\n걸린 기준: 오류율 5.00% (기준 1.00%)")
	assert.Contains(t, sent[0], "보고서: /var/lib/orbit-runserver/7")
	assert.NotContains(t, sent[0], "192.168.100.102")
}

func TestReporterWritesFaultSheet(t *testing.T) {
	start := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	var asked [2]time.Time
	recovery := 60.0
	p := &Reporter{
		Fleet: &specFleet{}, Grafana: reportGrafana{}, Criteria: runreport.Criteria{RecoverySeconds: &recovery},
		Faults: func(from, to time.Time) []runreport.FaultRecord {
			asked = [2]time.Time{from, to}
			return []runreport.FaultRecord{{
				RunID: 7, Name: "VM 강제 종료 rp-cdn-1 60초", Kind: "VM 강제 종료", Target: "rp-cdn-1",
				Injected: start.Add(time.Minute), Detected: start.Add(time.Minute + 5*time.Second),
				RecoveryStarted: start.Add(2 * time.Minute), Recovered: start.Add(2*time.Minute + 40*time.Second),
			}}
		},
		Now: func() time.Time { return end },
	}
	st := scenario.State{Scenario: scenario.Scenario{Title: "장애"}, StartedAt: start}
	files := map[string]string{}
	rep, err := p.Write(context.Background(), runqueue.Job{ID: 7}, st, end, func(name string, data []byte) error {
		files[name] = string(data)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, [2]time.Time{start, end}, asked, "회차 구간의 장애만 읽는다")
	assert.Contains(t, rep.Files, FaultsFile)
	assert.Contains(t, rep.Files, FaultsCSVFile)
	assert.Contains(t, files[FaultsCSVFile], "7,VM 강제 종료,rp-cdn-1,2026-12-16 14:01:00,2026-12-16 14:01:05,2026-12-16 14:02:00,2026-12-16 14:02:40,5,40,-")
	assert.Contains(t, files[FaultsFile], "# 회차 7 장애 기록지: 장애")
	assert.Contains(t, files[VerdictFile], "| 7 | VM 강제 종료 | rp-cdn-1 |")
	for _, c := range rep.Verdict.Checks {
		if c.Metric == runreport.MetricRecovery {
			assert.Equal(t, 40.0, c.Value.V, "복구 시간은 장애 기록지의 복구 시작~복구 끝이다")
			assert.Equal(t, runreport.StatusPass, c.Status)
		}
	}
}

// shotRenderer는 패널 사진을 PNG 대신 패널 id 글자로 준다. 패널 13은 받지 못한다.
type shotRenderer struct{}

func (shotRenderer) RenderPanel(_ context.Context, _ string, id int, _, _ time.Time) ([]byte, error) {
	if id == 13 {
		return nil, errors.New("grafana GET /render: 500 http://192.168.100.107:3000")
	}
	return []byte(strconv.Itoa(id)), nil
}

func TestReporterWritesPanelShots(t *testing.T) {
	start := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	p := &Reporter{
		Fleet: &specFleet{}, Grafana: reportGrafana{}, Shots: shotRenderer{}, GrafanaURL: "http://grafana",
		Faults: func(time.Time, time.Time) []runreport.FaultRecord {
			return []runreport.FaultRecord{{Target: "rp-cdn-1", Injected: start.Add(10 * time.Minute), Recovered: start.Add(12 * time.Minute)}}
		},
		Now: func() time.Time { return end.In(time.UTC) },
	}
	files := map[string]string{}
	rep, err := p.Write(context.Background(), runqueue.Job{ID: 7}, scenario.State{StartedAt: start}, end, func(name string, data []byte) error {
		files[name] = string(data)
		return nil
	})
	require.NoError(t, err)
	assert.Contains(t, rep.Files, panelshot.Index)
	// 실행 서버 시각이 UTC여도 파일 이름과 구간은 렌더러 tz와 같은 KST로 적는다.
	assert.Equal(t, "35", files["첨부/20261216-230500-r7-network-35.png"], "사진은 받은 그대로 남긴다")
	assert.Equal(t, "23", files["첨부/20261216-230000-r7-ota-server-23.png"])
	assert.NotContains(t, files, "첨부/20261216-230500-r7-ota-server-13.png")
	assert.Contains(t, files[panelshot.Index], "| 사진 2 주입부터 복구 끝까지 | `첨부/20261216-230500-r7-network-35.png` |")
	assert.Contains(t, files[panelshot.Index], "2026-12-16 23:05:00 ~ 2026-12-16 23:17:00")
	assert.Contains(t, files[panelshot.Index], "사진 없음: grafana GET /render: 500")
	assert.NotContains(t, files[panelshot.Index], "192.168.100.107", "사진 목록은 가림 필터를 거친다")
}
