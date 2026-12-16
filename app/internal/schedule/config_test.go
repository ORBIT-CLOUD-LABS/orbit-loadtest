package schedule

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/plan"
)

func TestExampleConfigParses(t *testing.T) {
	c, err := LoadConfig("testdata/schedule.json")
	require.NoError(t, err)
	assert.Equal(t, 10*time.Minute, c.Rest())
	assert.Equal(t, 30*time.Second, c.Poll())
	assert.True(t, c.HasBaseline())
	assert.True(t, c.HasStanding())
	assert.Equal(t, plan.TrialConfig{Vehicles: 200, FaultDurationSec: 60}, c.PlanConfig().Trial)
}

func TestParseConfigRejectsMissingValuesAndUnknownFields(t *testing.T) {
	_, err := ParseConfig(strings.NewReader(`{"limits":{}}`))
	assert.ErrorContains(t, err, "roundTimeoutMinutes")
	assert.ErrorContains(t, err, "stopFile")
	assert.ErrorContains(t, err, "fleetSwitchMinutes")
	assert.ErrorContains(t, err, "가운데 하나는")

	_, err = ParseConfig(strings.NewReader(`{"limits":{},"extra":1}`))
	assert.ErrorContains(t, err, "형식이 아닙니다")

	_, err = ParseConfig(strings.NewReader(`{"roundTimeoutMinutes":60,"stopFile":"/s","fleetSwitchMinutes":30,"layoutFile":"l",
		"baseline":{"rounds":[{"file":"a.scenario"}]},"settle":[{"name":"x","query":"q"}],"limits":{}}`))
	assert.ErrorContains(t, err, "baseline.rounds[0]")
	assert.ErrorContains(t, err, "baseline.dir")
	assert.ErrorContains(t, err, "기준 값")
}

func TestStateSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := loadState(dir)
	require.NoError(t, err)
	assert.False(t, s.Enabled())

	s.Standing, s.Held, s.HeldUntilPlan = true, "다음 계획 파일 없음", true
	for range historyLimit + 5 {
		s.remember(plan.Combo{Scenario: "a"})
	}
	require.NoError(t, saveState(dir, s))
	got, err := loadState(dir)
	require.NoError(t, err)
	assert.Equal(t, s, got)
	assert.Len(t, got.History, historyLimit)
}
