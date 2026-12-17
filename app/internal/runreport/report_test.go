package runreport

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/rangereport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImages(t *testing.T) {
	r := testRange()
	src := &promSource{rules: []promRule{{match: "kube_pod_container_info", res: []grafana.PromSample{
		sample(1, "namespace", "ota", "container", "orbit-server",
			"image", "sha256:d423ed2f", "image_spec", "ghcr.io/orbit/server:1.4.0@sha256:d12cda3a"),
		sample(1, "namespace", "ota", "container", "orbit-server",
			"image", "sha256:84c1aa01", "image_spec", "ghcr.io/orbit/server:1.3.9@sha256:5b7e9f20"),
		sample(1, "namespace", "cdn", "container", "nginx", "image", "sha256:0f3e", "image_spec", "nginx:1.27@sha256:aa11"),
		sample(1, "namespace", "cdn", "container", "nginx", "image", "sha256:0f3e", "image_spec", "nginx:1.27@sha256:bb22"),
		sample(1, "namespace", "cdn", "container", "busybox", "image", "busybox:1.36", "image_spec", "busybox:1.36"),
		sample(1, "namespace", "cdn", "container", "exporter", "image", "sha256:77aa"),
		sample(1, "namespace", "cdn", "container", "edge",
			"image", "sha256:9c1d", "image_spec", "registry:5000/orbit/edge@sha256:0123456789abcdef"),
	}}}}

	server, edge, err := Images(context.Background(), src, r)
	require.NoError(t, err)
	assert.Equal(t, []string{"orbit-server ghcr.io/orbit/server:1.3.9", "orbit-server ghcr.io/orbit/server:1.4.0"}, server)
	assert.Equal(t, []string{"busybox busybox:1.36", "edge registry:5000/orbit/edge@sha256:0123456789ab", "exporter (image_spec label 없음)", "nginx nginx:1.27"}, edge)
	assert.Contains(t, src.queries[0], "image_spec")
	assert.Contains(t, src.queries[0], "[1800s]")

	_, _, err = Images(context.Background(), &promSource{rules: []promRule{{err: errors.New("403")}}}, r)
	assert.Error(t, err)
}

func sampleReport() Report {
	kst := time.FixedZone("KST", 9*3600)
	r := testRange()
	m := Measurements{
		MetricRecovery:  {V: 700, Open: true, Note: "PodNotReady 감지~해제 (장애 기록지 없음, 알림 기준)"},
		MetricErrorRate: {V: 0.4, Note: "차량 API 5xx 4 / 1000건"},
		MetricP95:       {V: 0.08},
		MetricP99:       {Err: "지표를 읽지 못함: 403"},
		MetricLost:      {V: 2},
	}
	return Report{
		RunID: 12, Title: "카나리 | 3단계",
		Range: r,
		Conditions: Conditions{
			ScenarioFile: "canary.scenario", Vehicles: 300,
			Batches:      []BatchCondition{{Name: "b1", Vehicles: 200, AgentImage: "ghcr.io/orbit/agent:0.9.1"}, {Name: "b2", Vehicles: 100}},
			ServerImages: []string{"orbit-server ghcr.io/orbit/server:1.4.0"},
			Access:       "접속 주소 고정 10.0.0.9",
			Launches:     []rangereport.Pin{{Text: "b1 200대 · 접속 주소 10.0.0.9 (접속 주소 고정)", At: r.From.Add(-time.Hour)}},
		},
		Verdict: Judge(Criteria{RecoverySeconds: ptr(300), ErrorRatePercent: ptr(1), LostUpdates: ptr(0)}, m),
		Loss: []CampaignLoss{
			{CampaignID: 31, AgentSucceeded: 10, AgentFailed: 1, Server: &ota.Stats{Succeeded: 9, Failed: 0, InProgress: 1}, Lost: 2},
			{CampaignID: 32, AgentSucceeded: 1, Lost: 1},
			{CampaignID: 33, Err: "timeout"},
		},
		Location:  "/var/lib/orbit-runserver/12",
		Files:     []string{"verdict.md", "range.md"},
		Generated: r.To.Add(time.Minute).In(kst),
	}
}

func TestReportMarkdown(t *testing.T) {
	md := sampleReport().Markdown()

	assert.Contains(t, md, "# 회차 12 판정: 카나리 | 3단계")
	assert.Contains(t, md, "## 판정: 불합격")
	assert.Contains(t, md, "걸린 기준: 복구 시간 11분 40초 넘게 (복구 안 됨) (기준 5분), 유실 건수 2건 (기준 0건)")
	assert.Contains(t, md, "| 오류율 | 1.00% | 0.40% | 통과 | 차량 API 5xx 4 / 1000건 |")
	assert.Contains(t, md, "| 응답 시간 p99 | 미정 | 재지 못함 | 재지 못함 | 지표를 읽지 못함: 403 |")
	assert.Contains(t, md, "| 응답 시간 p95 | 미정 | 80ms | 기준 미정 |  |")
	assert.Contains(t, md, "구간: 2026-12-16 23:00:00 ~ 2026-12-16 23:30:00 (30m0s)")

	assert.Contains(t, md, "| 시나리오 파일 | canary.scenario |")
	assert.Contains(t, md, "| 묶음 b1 | 200대 · agent ghcr.io/orbit/agent:0.9.1 |")
	assert.Contains(t, md, "| 묶음 b2 | 100대 · agent 읽지 못함 |")
	assert.Contains(t, md, "| server 이미지 | orbit-server ghcr.io/orbit/server:1.4.0 |")
	assert.Contains(t, md, "| Edge 이미지 | 기록 없음 |")
	assert.Contains(t, md, "| 띄우기 2026-12-16 22:00:00 | b1 200대")

	assert.Contains(t, md, "이 구간에 실행 서버가 넣은 인프라 장애 없음.")
	assert.Contains(t, md, "| #31 | 10 | 9 | 1 | 0 | 1 | 2 |")
	assert.Contains(t, md, "| #32 | 1 | - | 0 | - | - | 1 (서버에 캠페인 없음) |")
	assert.Contains(t, md, "| #33 | 0 | - | 0 | - | - | 읽지 못함: timeout |")
	assert.Contains(t, md, "폴더: `/var/lib/orbit-runserver/12`")
}

func TestReportMarkdownFaults(t *testing.T) {
	r := sampleReport()
	r.Conditions.ImagesErr = "403"
	r.Faults = []FaultRecord{
		{RunID: 12, Name: "Deployment 0개 ota-main/orbit-server 60초", Kind: "Deployment 0개", Target: "ota-main/orbit-server",
			Injected: r.Range.From, Detected: r.Range.From.Add(5 * time.Second),
			RecoveryStarted: r.Range.From.Add(time.Minute), Recovered: r.Range.From.Add(3 * time.Minute)},
		{RunID: 12, Name: "VM 강제 종료 rp-cdn-1 60초", Kind: "VM 강제 종료", Target: "rp-cdn-1", Injected: r.Range.From.Add(10 * time.Minute), Note: "복구 실패"},
	}
	r.Loss = nil
	md := r.Markdown()
	assert.Contains(t, md, "| server · Edge 이미지 | 읽지 못함: 403 |")
	assert.Contains(t, md, "| RUN_ID | 유형 | 대상 | 주입 | 감지 | 복구 시작 | 복구 끝 | 감지까지(초) | 복구까지(초) | 비고 |")
	assert.Contains(t, md, "| 12 | Deployment 0개 | ota-main/orbit-server | 2026-12-16 23:00:00 | 2026-12-16 23:00:05 | 2026-12-16 23:01:00 | 2026-12-16 23:03:00 | 5 | 120 | - |")
	assert.Contains(t, md, "| 12 | VM 강제 종료 | rp-cdn-1 | 2026-12-16 23:10:00 | - | - | - | - | - | 복구 실패 |")
	assert.Contains(t, md, "이 회차가 등록한 캠페인 없음")
}

func TestReportSummary(t *testing.T) {
	assert.Equal(t,
		"**[불합격]** 회차 12 · 카나리 | 3단계\n"+
			"걸린 기준: 복구 시간 11분 40초 넘게 (복구 안 됨) (기준 5분), 유실 건수 2건 (기준 0건)\n"+
			"재지 못함: 응답 시간 p99\n"+
			"기준 미정: 응답 시간 p95\n"+
			"보고서: /var/lib/orbit-runserver/12",
		sampleReport().Summary())

	r := sampleReport()
	r.Verdict = Judge(Criteria{}, Measurements{MetricRecovery: {}, MetricErrorRate: {}, MetricP95: {}, MetricP99: {}, MetricLost: {}})
	assert.Equal(t, "**[판정 보류]** 회차 12 · 카나리 | 3단계\n기준 미정: 복구 시간, 오류율, 응답 시간 p95, 응답 시간 p99, 유실 건수\n보고서: /var/lib/orbit-runserver/12", r.Summary())

	r.Canceled = true
	r.Verdict = Judge(Criteria{LatencyP99Seconds: ptr(1)}, Measurements{MetricP99: {Open: true}})
	assert.Contains(t, r.Summary(), "회차 12 · 카나리 | 3단계 (취소됨, 취소 전까지 잰 값)")
	assert.Contains(t, r.Summary(), "걸린 기준: 응답 시간 p99 측정 범위 넘음 (기준 1.00초)")
	assert.Contains(t, r.Markdown(), "# 회차 12 판정: 카나리 | 3단계 (취소됨, 취소 전까지 잰 값)")
}
