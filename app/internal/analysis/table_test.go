package analysis

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAppendRowWritesHeaderOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "combinations.md")
	require.NoError(t, AppendRow(path, Row{
		RunID: "20261216T0730Z-job12", Scenario: "scenario-canary-phased", Fault: "fault-nginx-stop", AutoRecovery: "예",
		RecoveryTime: "42초", ErrorRate: "0.40%", Lost: "0건", Verdict: "판정 보류", NextLook: "VIP 넘어가는 동안\nEdge 5xx | 4xx",
	}))
	require.NoError(t, AppendRow(path, Row{RunID: "20261216T0930Z-job13", Scenario: "scenario-constant-load"}))
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, tableHeader+
		"| 20261216T0730Z-job12 | scenario-canary-phased | fault-nginx-stop | 예 | 42초 | 0.40% | 0건 | 판정 보류 | VIP 넘어가는 동안 Edge 5xx \\| 4xx |\n"+
		"| 20261216T0930Z-job13 | scenario-constant-load | 없음 | - | - | - | - | - | - |\n", string(b))
}

func TestMeasuredReadsVerdictJSON(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "verdict.json"), []byte(`{"verdict": {"outcome": "불합격", "checks": [
		{"metric": "recovery", "value": {"value": 600, "open": true}, "status": "넘음"},
		{"metric": "errorRate", "value": {"value": 1.234}, "status": "넘음"},
		{"metric": "lostUpdates", "value": {"value": 0, "error": "캠페인 통계 API 응답 없음"}, "status": "재지 못함"}
	]}}`), 0o644))
	rec, rate, lost, err := Measured(dir)
	require.NoError(t, err)
	assert.Contains(t, rec, "돌아오지 않음")
	assert.Equal(t, "1.23%", rate)
	assert.Equal(t, "재지 못함", lost)

	_, _, _, err = Measured(t.TempDir())
	assert.Error(t, err)
}
