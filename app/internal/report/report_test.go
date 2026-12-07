package report

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
)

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
		Batch:     "1207-1-LoadTest",
		Spec:      fleet.Spec{Count: 2, AgentVersion: "1.0.0", RatePerSecond: 1, Mix: []fleet.MixEntry{{Model: "M", HWVersion: "h", Region: "r", Factory: "f", Percent: 100}}},
		Summary:   fleet.BatchSummary{Total: 2, Running: 2, ByVersion: map[string]int{"1.1.0": 1, "1.0.0": 1}},
		Updates:   ups,
		Generated: time.Date(2026, 12, 7, 1, 0, 0, 0, time.UTC),
	})
	for _, want := range []string{"# 부하 시험 결과 1207-1-LoadTest", "| 성공률 | 50.0% |", "| DOWNLOAD_FAILED | 1 |", "| 2 | 12.5초 | 12.5초 | 30.0초 | 30.0초 | 30.0초 |", "1.0.0 1, 1.1.0 1"} {
		assert.Contains(t, md, want)
	}

	c, err := CSV(ups)
	require.NoError(t, err)
	rows := strings.Split(strings.TrimSpace(c), "\n")
	require.Len(t, rows, 3)
	assert.True(t, strings.HasPrefix(rows[1], "v1,7,SUCCEEDED,,edge-seoul,"))
	assert.True(t, strings.HasSuffix(rows[1], ",12.500"))
}
