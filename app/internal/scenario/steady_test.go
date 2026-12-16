package scenario

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// baseline은 이슈의 기준 시험이다(120초, 올리기 10분, 유지 60분, 내리기 10분).
func baseline() Steady {
	return Steady{IntervalSeconds: 120, RampUpMinutes: 10, HoldMinutes: 60, RampDownMinutes: 10}
}

func TestSteadyPlan(t *testing.T) {
	plan := baseline().Plan()
	require.NotEmpty(t, plan)
	assert.Equal(t, time.Duration(0), plan[0])
	// 올리기 구간은 간격 2배(240초)에서 시작해 줄어들고, 유지 구간은 120초 간격이다.
	assert.Equal(t, 240*time.Second, plan[1])
	for i := 1; i < len(plan); i++ {
		gap := plan[i] - plan[i-1]
		assert.GreaterOrEqual(t, gap, 120*time.Second)
		assert.LessOrEqual(t, gap, 240*time.Second)
		if plan[i-1] >= 10*time.Minute {
			assert.Equal(t, 120*time.Second, gap)
		}
	}
	assert.Less(t, plan[len(plan)-1], 70*time.Minute)
	assert.Len(t, plan, 34)
	// 유지 60분 동안 120초마다 한 묶음: 30번
	hold := 0
	for _, at := range plan {
		if at >= 10*time.Minute {
			hold++
		}
	}
	assert.Equal(t, 30, hold)
	// 차종 5묶음이면 차종마다 약 7개
	s := New()
	s.Kind, s.Steady = KindSteady, baseline()
	s.Models = make([]ModelTarget, 5)
	assert.Equal(t, 7, s.VersionsNeeded())
}

func TestSteadySections(t *testing.T) {
	st := baseline()
	assert.Equal(t, SectionRampUp, st.sectionAt(-time.Minute))
	assert.Equal(t, SectionRampUp, st.sectionAt(9*time.Minute))
	assert.Equal(t, SectionHold, st.sectionAt(10*time.Minute))
	assert.Equal(t, SectionRampDown, st.sectionAt(70*time.Minute))
	assert.Equal(t, SectionDone, st.sectionAt(80*time.Minute))
}

func steadyScenario(versions ...string) Scenario {
	s := New()
	s.Title = "steady"
	s.Kind = KindSteady
	s.Phases = nil
	s.Models = []ModelTarget{{Model: "SONATA"}, {Model: "AVANTE"}}
	s.Steady = Steady{IntervalSeconds: 60, RampUpMinutes: 2, HoldMinutes: 4, RampDownMinutes: 2, Versions: versions}
	return s
}

func TestValidateSteady(t *testing.T) {
	s := steadyScenario("1.1.0", "1.2.0", "1.3.0", "1.4.0")
	assert.Empty(t, s.Validate(), "단계가 없어도 일정 부하는 실행할 수 있다")

	s.Steady.Versions = []string{"1.1.0"}
	p := s.Validate()
	require.Len(t, p, 1)
	assert.Contains(t, p[0], "일정 부하 버전이 모자랍니다")
	assert.Contains(t, p[0], "차종마다 3개")

	s.Steady.Versions = []string{"1.2.0", "1.1.0", "x"}
	s.Steady.HoldMinutes = 0
	s.Steady.IntervalSeconds = 0
	p = s.Validate()
	assert.Contains(t, p, "일정 부하 버전 1.1.0는 앞 버전 1.2.0보다 높아야 합니다")
	assert.Contains(t, p, `일정 부하 버전 "x"가 x.y.z 형식이 아닙니다`)
	assert.Contains(t, p, "유지 시간은 1분 이상이어야 합니다")
	assert.Contains(t, p, "일정 부하 간격은 1초 이상이어야 합니다")

	s.Kind = "burst"
	assert.Contains(t, s.Validate(), `시나리오 종류 "burst"를 모릅니다`)
}

func TestSteadyTargetsAndSaveLoad(t *testing.T) {
	s := steadyScenario("1.1.0", "1.2.0", "1.3.0")
	assert.Equal(t, []string{"1.1.0", "1.2.0", "1.3.0"}, s.TargetVersions())
	assert.Equal(t, len(s.Steady.Plan()), s.PlannedCampaigns())

	path := filepath.Join(t.TempDir(), "steady.scenario")
	require.NoError(t, Save(path, s))
	got, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, s.Steady, got.Steady)
	assert.Equal(t, KindSteady, got.Kind)

	// 단계별 배포 파일은 종류가 비어 있고 일정 부하 설정을 쓰지 않는다.
	phased := testScenario()
	assert.Equal(t, []string{"1.1.0", "1.2.0", "1.3.0"}, phased.TargetVersions())
	assert.Equal(t, 6, phased.PlannedCampaigns())
}
