package report

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
)

func TestUpdatesReadsNewAgentLogs(t *testing.T) {
	lines := []fleet.LogLine{
		{Vehicle: "v1", Line: `{"level":"info","ts":"2026-12-14T15:36:28.380+0900","msg":"state changed","step":"download","from":"IDLE","to":"DOWNLOADING","campaignId":7,"vehicleId":"v1"}`},
		{Vehicle: "v1", Line: `{"level":"info","ts":"2026-12-14T15:36:40.380+0900","msg":"state changed","step":"install","from":"DOWNLOADING","to":"INSTALLING","campaignId":7}`},
		{Vehicle: "v1", Line: `{"level":"info","ts":"2026-12-14T15:36:41.880+0900","msg":"update finished","step":"verify","campaignId":7,"result":"FAILED","failureReason":"HASH_MISMATCH","edgeId":"edge-seoul"}`},
	}
	ups := Updates(lines)
	require.Len(t, ups, 1)
	assert.Equal(t, int64(7), ups[0].CampaignID)
	assert.Equal(t, "HASH_MISMATCH", ups[0].FailureReason)
	assert.Equal(t, "edge-seoul", ups[0].EdgeID)
	assert.Equal(t, 13500*time.Millisecond, ups[0].Duration())
	assert.Equal(t, 1500*time.Millisecond, ups[0].InstallDuration())
}

func TestUpdatesAndMarkdown(t *testing.T) {
	lines := []fleet.LogLine{
		{Vehicle: "v1", Line: `{"level":"info","ts":1000.0,"msg":"state changed","from":"IDLE","to":"DOWNLOADING","campaign_id":7}`},
		{Vehicle: "v1", Line: `{"level":"info","ts":1010.0,"msg":"state changed","from":"DOWNLOADING","to":"INSTALLING","campaign_id":7}`},
		{Vehicle: "v1", Line: `{"level":"info","ts":1012.5,"msg":"update finished","campaign_id":7,"result":"SUCCEEDED","edge_id":"edge-seoul"}`},
		{Vehicle: "v2", Line: `{"level":"info","ts":1001.0,"msg":"state changed","from":"IDLE","to":"DOWNLOADING","campaign_id":7}`},
		{Vehicle: "v2", Line: `{"level":"info","ts":1031.0,"msg":"update finished","campaign_id":7,"result":"FAILED","failure_reason":"DOWNLOAD_FAILED"}`},
		{Vehicle: "v3", Line: `not json`},
	}
	ups := Updates(lines)
	require.Len(t, ups, 2)
	assert.Equal(t, "v1", ups[0].Vehicle)
	assert.Equal(t, 12500*time.Millisecond, ups[0].Duration())
	assert.Equal(t, "DOWNLOAD_FAILED", ups[1].FailureReason)
	assert.Equal(t, 30*time.Second, ups[1].Duration())

	md := Markdown(Input{
		Batch:      "1207-1-LoadTest",
		Spec:       fleet.Spec{Count: 2, AgentVersion: "1.0.0", RatePerSecond: 1, Mix: []fleet.MixEntry{{Model: "M", HWVersion: "h", Region: "r", Factory: "f", Percent: 100}}},
		Summary:    fleet.BatchSummary{Total: 2, Running: 2, Restarts: 3, ByVersion: map[string]int{"1.1.0": 1, "1.0.0": 1}},
		Vehicles:   []fleet.VehicleStatus{{ID: "v1", Restarts: 0}, {ID: "v2", Restarts: 3, Status: "IDLE", CurrentVersion: "1.0.0"}},
		Host:       fleet.Host{Load1: 1.5, CPUs: 12, MemTotalBytes: 32 << 30, MemAvailBytes: 30 << 30, DiskTotalBytes: 100 << 30, DiskUsedBytes: 10 << 30},
		Updates:    ups,
		GrafanaURL: "https://grafana.example/",
		Generated:  time.Date(2026, 12, 7, 1, 0, 0, 0, time.UTC),
	})
	for _, want := range []string{"# 부하 시험 결과 1207-1-LoadTest", "| 성공률 | 50.0% |", "| DOWNLOAD_FAILED | 1 |", "| 전체 | 2 | 12.5초 | 21.2초 | 12.5초 | 30.0초 | 30.0초 | 30.0초 |",
		"| 다운로드 | 1 | 10.0초 |", "| 설치 | 1 | 2.5초 |",
		"| edge-seoul | 1 | 1 | 0 | 100.0% | 12.5초 | 12.5초 |", "| (없음) | 1 | 0 | 1 | 0.0% |",
		"| #7 | 2 | 1 | 1 | 50.0% |", "| 00:16 | 1 | 0 | 1 |", "| 00:17 | 0 | 1 | 2 |",
		"| v2 | #7 | DOWNLOAD_FAILED | - | 1970-01-01 00:17:11 |", "| v2 | 3 | IDLE | 1.0.0 |",
		"https://grafana.example/d/orbit-server?from=700000&to=1331000", "| CPU 부하(1분) | 1.50 / 12코어 |", "| 메모리 사용 | 2.0GB / 32.0GB |", "1.0.0 1, 1.1.0 1"} {
		assert.Contains(t, md, want)
	}

	c, err := CSV(ups)
	require.NoError(t, err)
	rows := strings.Split(strings.TrimSpace(c), "\n")
	require.Len(t, rows, 3)
	assert.True(t, strings.HasPrefix(rows[1], "v1,7,SUCCEEDED,,edge-seoul,"))
	assert.True(t, strings.HasSuffix(rows[1], ",12.500,10.000,2.500"), rows[1])
}

func TestForCampaignsAndScopeMarkdown(t *testing.T) {
	ups := []Update{{Vehicle: "1", CampaignID: 3, Result: "SUCCEEDED"}, {Vehicle: "2", CampaignID: 4, Result: "FAILED"}}
	if got := ForCampaigns(ups, nil); len(got) != 2 {
		t.Fatalf("no filter = %d", len(got))
	}
	got := ForCampaigns(ups, []int64{4})
	if len(got) != 1 || got[0].Vehicle != "2" {
		t.Fatalf("filter = %+v", got)
	}
	md := Markdown(Input{Title: "1208 단계 배포", Scope: "모든 묶음, 캠페인 #4", Updates: got, Generated: time.Now()})
	for _, want := range []string{"# 부하 시험 결과 1208 단계 배포", "| 범위 | 모든 묶음, 캠페인 #4 |"} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown에 %q 없음", want)
		}
	}
	if strings.Contains(md, "## 조건") {
		t.Fatal("묶음 없이 조건을 적었다")
	}
}
