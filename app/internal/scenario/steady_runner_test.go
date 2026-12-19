package scenario

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
)

type pinRec struct {
	text string
	at   time.Time
}

// steadyEnv는 일정 부하 시험 환경이다. 시작 지연 1분, 첫 캠페인 시작은 now+1분이다.
func steadyEnv(t *testing.T) (*env, Scenario, *[]pinRec) {
	t.Helper()
	e := newEnv(t)
	pins := &[]pinRec{}
	e.runner.deps.Pin = func(_ context.Context, _, text string, at time.Time) error {
		*pins = append(*pins, pinRec{text, at})
		return nil
	}
	s := steadyScenario("1.1.0", "1.2.0", "1.3.0")
	s.StartDelayMinutes = 1
	require.Empty(t, s.Validate())
	return e, s, pins
}

// runUntil은 15초마다 틱하며 시계를 end까지(넘지 않게) 돌린다.
func (e *env) runUntil(ctx context.Context, end time.Time) {
	for !e.now.Add(15 * time.Second).After(end) {
		e.now = e.now.Add(15 * time.Second)
		e.runner.Tick(ctx)
	}
}

func TestSteadyRunnerLaunchesOnSchedule(t *testing.T) {
	e, s, pins := steadyEnv(t)
	ctx := context.Background()
	start := e.now
	t0 := start.Add(time.Minute)
	require.NoError(t, e.runner.Start(ctx, "s.scenario", s))
	require.Len(t, e.ota.reg, 1, "첫 묶음은 실행하면 바로 등록한다")
	assert.Equal(t, t0, e.ota.reg[0].StartAt)

	e.runUntil(ctx, t0.Add(9*time.Minute))
	st := e.runner.State()
	assert.False(t, st.Running)
	assert.True(t, st.Finished)
	assert.Equal(t, SectionDone, st.Steady.Section)
	assert.Empty(t, st.Phases)

	// 묶음은 차종을 돌아가며, 차종마다 버전을 차례로 쓴다. 시작 시각은 계획 그대로다.
	plan := s.Steady.Plan()
	require.Len(t, e.ota.reg, len(plan))
	want := []struct{ model, version string }{
		{"SONATA", "1.1.0"}, {"AVANTE", "1.1.0"}, {"SONATA", "1.2.0"}, {"AVANTE", "1.2.0"}, {"SONATA", "1.3.0"},
	}
	for i, nc := range e.ota.reg {
		assert.Equal(t, want[i].model, nc.Target.Model)
		assert.Equal(t, want[i].version, nc.TargetVersion)
		assert.Equal(t, t0.Add(plan[i]), nc.StartAt, "%d번째 묶음 시작", i+1)
	}
	assert.Equal(t, "P2-AVANTE-1.2.0", e.ota.reg[3].Name)
	assert.Equal(t, len(plan), st.Steady.Launches)
	assert.Len(t, st.CampaignRefs(), len(plan))
	for id, status := range e.ota.status {
		assert.Equal(t, ota.StatusInactive, status, "끝나면 진행 중인 캠페인 %d를 끈다", id)
	}

	// 구간 핀 여섯 개가 구간 경계 시각으로 남는다.
	assert.Equal(t, []pinRec{
		{"일정 부하 · 올리기 시작", t0}, {"일정 부하 · 올리기 끝", t0.Add(2 * time.Minute)},
		{"일정 부하 · 유지 시작", t0.Add(2 * time.Minute)}, {"일정 부하 · 유지 끝", t0.Add(6 * time.Minute)},
		{"일정 부하 · 내리기 시작", t0.Add(6 * time.Minute)}, {"일정 부하 · 내리기 끝", t0.Add(8 * time.Minute)},
	}, *pins)
}

// io 현황을 읽지 못해도 묶음 캠페인은 계획한 시각에 시작하고, 구간 핀과 끝내기도 정한 때에 한다.
// TickSchedule은 현황을 읽지 않고, Tick은 읽기에 실패해도 같은 일을 한다.
func TestSteadyRunnerLaunchesWithoutSnapshot(t *testing.T) {
	for name, tick := range map[string]func(*env, context.Context){
		"TickSchedule": func(e *env, ctx context.Context) { e.runner.TickSchedule(ctx) },
		"Tick 실패":      func(e *env, ctx context.Context) { e.runner.Tick(ctx) },
	} {
		t.Run(name, func(t *testing.T) {
			e, s, pins := steadyEnv(t)
			ctx := context.Background()
			reads := 0
			e.runner.deps.Snapshot = func(context.Context) (fleet.Snapshot, error) {
				reads++
				return fleet.Snapshot{}, errors.New("timeout")
			}
			t0 := e.now.Add(time.Minute)
			require.NoError(t, e.runner.Start(ctx, "s.scenario", s))
			for end := t0.Add(9 * time.Minute); !e.now.Add(15 * time.Second).After(end); {
				e.now = e.now.Add(15 * time.Second)
				tick(e, ctx)
			}
			st := e.runner.State()
			assert.True(t, st.Finished)
			plan := s.Steady.Plan()
			require.Len(t, e.ota.reg, len(plan))
			for i, nc := range e.ota.reg {
				assert.Equal(t, t0.Add(plan[i]), nc.StartAt, "%d번째 묶음 시작", i+1)
			}
			assert.False(t, logHas(st, "늦어 지금부터 다시 셈"))
			assert.Len(t, *pins, 6)
			if name == "TickSchedule" {
				assert.Zero(t, reads, "현황을 읽지 않는다")
			}
		})
	}
}

// 앱을 닫았다 열면 저장한 상태로 지금 구간에서 이어 간다. 이미 찍은 핀과 등록한 묶음은 다시 하지 않는다.
func TestSteadyRunnerResumesFromSavedState(t *testing.T) {
	e, s, pins := steadyEnv(t)
	ctx := context.Background()
	t0 := e.now.Add(time.Minute)
	require.NoError(t, e.runner.Start(ctx, "s.scenario", s))
	e.runUntil(ctx, t0.Add(150*time.Second))
	before := e.runner.State()
	assert.Equal(t, SectionHold, before.Steady.Section)
	launched, pinned := len(e.ota.reg), len(*pins)
	require.Equal(t, 3, launched)
	require.Equal(t, 3, pinned)

	b, err := json.Marshal(before)
	require.NoError(t, err)
	var saved State
	require.NoError(t, json.Unmarshal(b, &saved))
	deps := e.runner.deps
	e.runner = NewRunner(deps, saved)

	e.runUntil(ctx, t0.Add(9*time.Minute))
	st := e.runner.State()
	assert.True(t, st.Finished)
	assert.Len(t, e.ota.reg, len(s.Steady.Plan()), "이어 간 뒤 남은 묶음만 시작한다")
	assert.Len(t, *pins, 6, "핀은 한 번씩만 찍는다")
	assert.Equal(t, t0.Add(4*time.Minute), e.ota.reg[3].StartAt)
}

// 앱이 오래 꺼져 있다 켜지면 지나간 묶음을 한꺼번에 시작하지 않고 지금부터 다시 간격을 센다.
func TestSteadyRunnerLateDoesNotBurst(t *testing.T) {
	e, s, _ := steadyEnv(t)
	s.Steady.HoldMinutes = 20
	s.Steady.Versions = []string{"1.1.0", "1.2.0", "1.3.0", "1.4.0", "1.5.0", "1.6.0", "1.7.0", "1.8.0", "1.9.0", "1.10.0", "1.11.0"}
	e.ota.versions = s.Steady.Versions
	require.Empty(t, s.Validate())
	ctx := context.Background()
	t0 := e.now.Add(time.Minute)
	require.NoError(t, e.runner.Start(ctx, "s.scenario", s))

	e.now = t0.Add(10 * time.Minute)
	e.runner.Tick(ctx)
	require.Len(t, e.ota.reg, 2, "늦은 묶음은 하나만 시작한다")
	late := e.ota.reg[1].StartAt
	assert.Equal(t, e.now.Add(time.Minute), late, "시작 지연만큼 뒤에 시작한다")

	e.runUntil(ctx, late.Add(-time.Minute+59*time.Second))
	assert.Len(t, e.ota.reg, 2)
	e.runUntil(ctx, late)
	require.Len(t, e.ota.reg, 3)
	assert.Equal(t, late.Add(time.Minute), e.ota.reg[2].StartAt, "유지 구간 간격으로 다음 묶음")
}

func TestSteadyRunnerPauseAndStop(t *testing.T) {
	e, s, _ := steadyEnv(t)
	ctx := context.Background()
	t0 := e.now.Add(time.Minute)
	require.NoError(t, e.runner.Start(ctx, "s.scenario", s))
	e.runUntil(ctx, t0.Add(90*time.Second))
	require.Len(t, e.ota.reg, 2)

	require.NoError(t, e.runner.Pause(ctx))
	for id := range e.ota.status {
		assert.Equal(t, ota.StatusPaused, e.ota.status[id])
	}
	e.runUntil(ctx, t0.Add(4*time.Minute))
	assert.Len(t, e.ota.reg, 2, "일시 중지 중에는 새 묶음을 시작하지 않는다")

	require.NoError(t, e.runner.Resume(ctx))
	e.now = e.now.Add(15 * time.Second)
	e.runner.Tick(ctx)
	assert.Len(t, e.ota.reg, 3, "다시 진행하면 늦은 묶음 하나부터 시작한다")

	require.NoError(t, e.runner.Stop(ctx))
	for id := range e.ota.status {
		assert.Equal(t, ota.StatusInactive, e.ota.status[id])
	}
	assert.False(t, e.runner.State().Running)
}

func TestSteadyRunnerAutoPauseOnDisk(t *testing.T) {
	e, s, _ := steadyEnv(t)
	ctx := context.Background()
	require.NoError(t, e.runner.Start(ctx, "s.scenario", s))
	e.snap.Host.DiskUsedBytes = 95
	e.now = e.now.Add(15 * time.Second)
	e.runner.Tick(ctx)
	st := e.runner.State()
	assert.True(t, st.Paused)
	require.NotNil(t, st.Pause)
	assert.True(t, st.Pause.Auto)
	assert.Equal(t, ota.StatusPaused, e.ota.status[1])
}

// 자동 일시 중지 뒤 다시 시작하면, 현황을 새로 읽기 전의 TickSchedule은 지난 현황으로 다시 멈추지 않는다.
func TestSteadyScheduleDoesNotAutoPauseOnStaleWatch(t *testing.T) {
	e, s, _ := steadyEnv(t)
	ctx := context.Background()
	require.NoError(t, e.runner.Start(ctx, "s.scenario", s))
	e.snap.Host.DiskUsedBytes = 95
	e.now = e.now.Add(15 * time.Second)
	e.runner.Tick(ctx)
	require.True(t, e.runner.State().Paused)

	require.NoError(t, e.runner.Resume(ctx))
	e.now = e.now.Add(15 * time.Second)
	e.runner.TickSchedule(ctx)
	assert.False(t, e.runner.State().Paused)
}

func TestSteadyRunnerCountsByModel(t *testing.T) {
	e, s, _ := steadyEnv(t)
	ctx := context.Background()
	require.NoError(t, e.runner.Start(ctx, "s.scenario", s))
	e.upgrade(3, "1.1.0")
	e.snap.Vehicles[4].Status = "DOWNLOADING"
	e.snap.Vehicles[9].Container = "exited"
	e.now = e.now.Add(15 * time.Second)
	e.runner.Tick(ctx)
	st := e.runner.State().Steady
	assert.Equal(t, 9, st.Total)
	assert.Equal(t, 1, st.Off)
	assert.Equal(t, 1, st.Updating)
	assert.Equal(t, []ModelCount{{Model: "SONATA", Done: 3, Total: 6}, {Model: "AVANTE", Total: 3}}, st.ByModel, "AVANTE는 아직 시작한 캠페인이 없다")
}
