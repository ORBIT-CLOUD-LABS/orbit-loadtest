package schedule

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleetlayout"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/plan"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

func fixtures(t *testing.T) (Config, *catalog.Catalog, *fleetlayout.Layout) {
	t.Helper()
	c, err := LoadConfig("testdata/schedule.json")
	require.NoError(t, err)
	c.Standing.ScenarioDir = "testdata/scenarios"
	c.Baseline.Dir = "testdata/scenarios"
	cat, err := catalog.Seed()
	require.NoError(t, err)
	l, err := fleetlayout.Load("../fleetlayout/testdata/layout.json")
	require.NoError(t, err)
	return c, cat, l
}

func canaryRun() *plan.Run {
	p := plan.Plan{
		Scenario: plan.ScenarioChoice{
			Item: "scenario-canary-phased", Target: plan.Target{Models: []string{"PORTER"}, HWVersions: []string{"HW1"}},
			Version: "2.0.0", FirmwareSizeMB: 50, Values: map[string]float64{"phases": 3},
		},
		Faults: []plan.FaultChoice{{Item: "fault-nginx-stop", Targets: []string{"rp-cdn-1:nginx"}, Values: map[string]float64{"durationSec": 120}, At: 10}},
		Reason: "이유",
	}
	f := p.Faults[0]
	return &plan.Run{File: "canary.json", Author: catalog.AuthorClaude, Plan: p, Combo: p.Combo(), ScenarioType: "canary-phased",
		Fleet: "fleet-porter", TargetVehicles: 1000, Vehicles: 1000, Fault: &f}
}

func TestStandingRoundFillsTemplateWithPlanValues(t *testing.T) {
	c, cat, l := fixtures(t)
	r, err := standingRound(c, cat, l, canaryRun(), "/plans/claude/canary.json")
	require.NoError(t, err)

	assert.Equal(t, TrackStanding, r.track)
	assert.Equal(t, "상시 시험 · scenario-canary-phased · fault-nginx-stop", r.title)
	assert.Equal(t, "fleet-porter", r.fleet)
	assert.Equal(t, 1000, r.vehicles)
	s := r.job.Scenario
	assert.Len(t, s.Phases, 3)
	assert.Equal(t, []scenario.ModelTarget{{Model: "PORTER", HWVersions: []string{"HW1"}}}, s.Models)
	assert.Equal(t, &runserver.AutoRound{SizeMB: 50}, r.job.Auto)
	assert.Equal(t, 180, r.job.TimeoutMinutes)
	assert.Equal(t, &runserver.RoundFault{Item: "fault-nginx-stop", Part: "infra.service-stop", Targets: []string{"rp-cdn-1:nginx"},
		Values: map[string]float64{"durationSec": 120}, At: 10, From: catalog.AtStart}, r.job.Fault)
	assert.Equal(t, 1, campaignsAtOnce(s))
	assert.Empty(t, limitProblems(c.Limits, r))
}

func TestStandingRoundShrinksTrialToOneComboPerModel(t *testing.T) {
	c, cat, l := fixtures(t)
	run := &plan.Run{File: "load.json", Plan: plan.Plan{Scenario: plan.ScenarioChoice{
		Item: "scenario-constant-load", FirmwareSizeMB: 10, IntervalSec: 300,
	}}, Combo: plan.Combo{Scenario: "scenario-constant-load"}, Fleet: "fleet-five-models", TargetVehicles: 2000, Vehicles: 250}

	r, err := standingRound(c, cat, l, run, "p")
	require.NoError(t, err)
	// 차종마다 HW 버전·공장 조합 하나는 400대 / 4 = 100대라 두 차종까지 든다.
	assert.Equal(t, []scenario.ModelTarget{
		{Model: "SONATA", HWVersions: []string{"HW1"}, Factories: []string{"F1"}},
		{Model: "AVANTE", HWVersions: []string{"HW1"}, Factories: []string{"F1"}},
	}, r.job.Scenario.Models)
	assert.Equal(t, 200, r.vehicles)
	assert.Equal(t, 300, r.job.Scenario.Steady.IntervalSeconds)
	assert.Len(t, r.job.Scenario.Steady.Versions, r.job.Scenario.VersionsNeeded())
	assert.Empty(t, r.job.Scenario.Validate())
}

func TestStandingRoundRefusesWhatItCannotRun(t *testing.T) {
	c, cat, l := fixtures(t)

	run := canaryRun()
	run.Plan.Scenario.Target.CurrentVersionMax = "1.0.0"
	_, err := standingRound(c, cat, l, run, "p")
	assert.ErrorContains(t, err, "대상 버전 조건")

	run = canaryRun()
	run.Plan.Scenario.Values = map[string]float64{"phases": 9}
	_, err = standingRound(c, cat, l, run, "p")
	assert.ErrorContains(t, err, "단계 9개")

	run = canaryRun()
	run.Plan.Scenario.Item = "scenario-full-rollout" // 틀이 없다
	_, err = standingRound(c, cat, l, run, "p")
	assert.ErrorContains(t, err, "틀")

	run = canaryRun()
	run.Vehicles = 10 // 조합 하나(250대)도 들지 않는다
	_, err = standingRound(c, cat, l, run, "p")
	assert.ErrorContains(t, err, "신규 실행 차량 수 10대")
}

func TestBaselineRoundUsesWholeFleetForLimits(t *testing.T) {
	c, cat, _ := fixtures(t)
	r, err := baselineRound(c, cat, BaselineRound{File: "scenario-canary-phased.scenario", Fleet: "fleet-porter", FirmwareSizeMB: 50})
	require.NoError(t, err)
	assert.Equal(t, TrackBaseline, r.track)
	assert.Equal(t, 2000, r.vehicles)
	assert.Equal(t, 180, r.job.TimeoutMinutes)
	assert.Nil(t, r.job.Fault)

	_, err = baselineRound(c, cat, BaselineRound{File: "none.scenario", Fleet: "fleet-porter", FirmwareSizeMB: 50})
	assert.Error(t, err)
}

func TestLimitProblems(t *testing.T) {
	c, cat, l := fixtures(t)
	r, err := standingRound(c, cat, l, canaryRun(), "p")
	require.NoError(t, err)

	lim := Limits{Values: map[string]float64{"vehicles": 500, "firmwareSizeMb": 100}, CampaignsAtOnce: 0}
	assert.Equal(t, []string{
		"대상 차량 수 1000가 한도 500를 넘습니다",
		"장애 길이(초) 한도(durationSec)가 정해지지 않았습니다",
		"동시 캠페인 수 한도(campaignsAtOnce)가 정해지지 않았습니다",
	}, limitProblems(lim, r))

	// 겹쳐 시작하는 단계가 있으면 차종마다 캠페인 둘이 함께 켜진다.
	s := r.job.Scenario
	s.Phases[1].Start = scenario.StartRule{Mode: scenario.StartOverlap, OverlapPercent: 50}
	assert.Equal(t, 2, campaignsAtOnce(s))
}

// withTemplateFaults는 testdata의 틀 file을 장애를 더해 새 폴더에 쓰고 그 폴더를 돌려준다.
func withTemplateFaults(t *testing.T, file string, add func(*scenario.Scenario)) string {
	t.Helper()
	s, err := scenario.Load(filepath.Join("testdata/scenarios", file))
	require.NoError(t, err)
	add(&s)
	dir := t.TempDir()
	require.NoError(t, scenario.Save(filepath.Join(dir, file), s))
	return dir
}

// 상시 시험의 장애는 계획으로만 넣는다. 틀에 시나리오 장애가 있으면 계획 장애와 한 회차에 겹칠 수 있어 거부한다.
func TestStandingRoundRefusesTemplateFaults(t *testing.T) {
	c, cat, l := fixtures(t)
	c.Standing.ScenarioDir = withTemplateFaults(t, "scenario-canary-phased.scenario", func(s *scenario.Scenario) {
		s.Phases[0].Faults = []catalog.Step{scenario.NewFault("infra.vm-nic-down", "rp-ota-1", 5, 60)}
	})
	_, err := standingRound(c, cat, l, canaryRun(), "p")
	assert.ErrorContains(t, err, "틀 scenario-canary-phased.scenario에 시나리오 장애가 있습니다")
}

// 기준 시험 시나리오에 장애(유지 20·35·50분)가 있으면 그대로 작업에 실리고, 장애 자동 복구가 없으면 기준 시험을 끈다.
func TestBaselineScenarioFaults(t *testing.T) {
	addFaults := func(s *scenario.Scenario) {
		s.Steady.Faults = []catalog.Step{
			scenario.NewFault("infra.service-stop", "rp-cdn-2:nginx", 20, 300),
			scenario.NewFault("infra.vm-nic-down", "rp-ota-1", 35, 300),
			scenario.NewFault("infra.deployment-zero", "cdn-sub/edge", 50, 300),
		}
	}
	c, cat, _ := fixtures(t)
	c.Baseline.Dir = withTemplateFaults(t, "scenario-constant-load.scenario", addFaults)
	r, err := baselineRound(c, cat, BaselineRound{File: "scenario-constant-load.scenario", Fleet: "fleet-five-models", FirmwareSizeMB: 50})
	require.NoError(t, err)
	assert.Len(t, r.job.Scenario.Steady.Faults, 3)
	assert.Nil(t, r.job.Fault)

	rig := newRig(t)
	rig.s.Config.Baseline.Dir = c.Baseline.Dir
	rig.s.Config.Baseline.Rounds = []BaselineRound{{File: "scenario-constant-load.scenario", Fleet: "fleet-five-models", FirmwareSizeMB: 50}}
	rig.s.Faults = nil
	require.NoError(t, rig.s.Enable(true, false))
	rig.step()
	assert.Empty(t, rig.q.Jobs())
	assert.Contains(t, rig.last(), runserver.ErrNoFaults.Error())
	assert.False(t, rig.s.Status().Baseline)
}
