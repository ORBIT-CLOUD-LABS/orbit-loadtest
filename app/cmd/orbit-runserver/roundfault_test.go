package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faultrun"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// fakeRuns는 장애 자동 복구다. 넣은 장애는 finish가 올 때 end 상태로 끝난다.
type fakeRuns struct {
	mu      sync.Mutex
	recs    []faultrun.Record
	injects int
	finish  chan faultrun.State
}

func (f *fakeRuns) InjectAlone(_ context.Context, fault faults.InfraFault, owner string) (faultrun.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.injects++
	rec := faultrun.Record{ID: int64(len(f.recs) + 1), Owner: owner, Label: fault.Label(), State: faultrun.StateInjected}
	f.recs = append(f.recs, rec)
	return rec, nil
}

func (f *fakeRuns) Wait(ctx context.Context, id int64) (faultrun.Record, error) {
	select {
	case s := <-f.finish:
		f.mu.Lock()
		defer f.mu.Unlock()
		f.recs[id-1].State = s
		if s == faultrun.StateFailed {
			f.recs[id-1].Error = "VM이 켜지지 않음"
		}
		return f.recs[id-1], nil
	case <-ctx.Done():
		return faultrun.Record{}, ctx.Err()
	}
}

func (f *fakeRuns) Status() faultrun.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := faultrun.Status{}
	for i := len(f.recs) - 1; i >= 0; i-- {
		s.Recent = append(s.Recent, f.recs[i])
		if f.recs[i].Blocking() && s.Blocked == nil {
			b := f.recs[i]
			s.Blocked = &b
		}
	}
	return s
}

func (f *fakeRuns) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.injects
}

var nginxStop = runserver.RoundFault{Item: "fault-nginx-stop", Part: "infra.service-stop", Targets: []string{"rp-cdn-1:nginx"},
	Values: map[string]float64{"durationSec": 60}, At: 5, From: catalog.AtStart}

func started(at time.Time) func() scenario.State {
	return func() scenario.State { return scenario.State{StartedAt: at} }
}

func nolog(string, ...any) {}

func TestRoundFaultInjectsAtTimeAndWaitsForRecovery(t *testing.T) {
	runs := &fakeRuns{finish: make(chan faultrun.State, 1)}
	rf := roundFaults{runs: runs, every: time.Millisecond}
	errc := make(chan error, 1)
	go func() {
		errc <- rf.Run(context.Background(), "R1", nginxStop, started(time.Now().Add(-6*time.Minute)), nolog)
	}()
	require.Eventually(t, func() bool { return runs.count() == 1 }, time.Second, time.Millisecond)
	runs.finish <- faultrun.StateDone
	require.NoError(t, <-errc)
	assert.Equal(t, "일정 R1", runs.recs[0].Owner)
	assert.Empty(t, faultGate{runs}.Blocked())
}

func TestRoundFaultNotInjectedWhenRoundEndsFirst(t *testing.T) {
	runs := &fakeRuns{}
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(runserver.ErrRoundEnded)
	err := roundFaults{runs: runs, every: time.Millisecond}.Run(ctx, "R1", nginxStop, started(time.Now()), nolog)
	require.NoError(t, err)
	assert.Zero(t, runs.count())
}

func TestRoundFaultFailedRecoveryFailsRoundAndBlocks(t *testing.T) {
	runs := &fakeRuns{finish: make(chan faultrun.State, 1)}
	runs.finish <- faultrun.StateFailed
	err := roundFaults{runs: runs, every: time.Millisecond}.Run(context.Background(), "R1", nginxStop, started(time.Now().Add(-time.Hour)), nolog)
	assert.ErrorContains(t, err, "복구 실패(다음 장애를 막음): VM이 켜지지 않음")
	assert.Contains(t, faultGate{runs}.Blocked(), "VM이 켜지지 않음")
}

func TestRoundFaultResumesWithoutInjectingTwiceAndStopsOnShutdown(t *testing.T) {
	runs := &fakeRuns{recs: []faultrun.Record{{ID: 1, Owner: "일정 R1", State: faultrun.StateInjected}}}
	ctx, cancel := context.WithCancelCause(context.Background())
	errc := make(chan error, 1)
	go func() {
		errc <- roundFaults{runs: runs, every: time.Millisecond}.Run(ctx, "R1", nginxStop, started(time.Now().Add(-time.Hour)), nolog)
	}()
	cancel(runserver.ErrServerStopping)
	select {
	case err := <-errc:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("서버가 꺼지는데 복구를 기다림")
	}
	assert.Zero(t, runs.count(), "이미 넣은 장애는 다시 넣지 않는다")
}

func TestDueByProgress(t *testing.T) {
	f := runserver.RoundFault{At: 50, From: catalog.AtProgress}
	st := scenario.State{StartedAt: time.Now(), Phases: []scenario.PhaseState{{Total: 100, Done: 40}, {Total: 100, Done: 50}}}
	assert.False(t, due(f, st, time.Now()))
	st.Phases[0].Done = 50
	assert.True(t, due(f, st, time.Now()))
	assert.False(t, due(f, scenario.State{}, time.Now()), "시작 전에는 넣지 않는다")
}

// 시나리오 장애는 회차 장애와 같은 자동 복구에 넣는 쪽(owner)과 함께 넘기고, 복구에 실패하면 Wait가 오류다.
func TestScenarioFaultsInjectAndWaitThroughFaultRun(t *testing.T) {
	runs := &fakeRuns{finish: make(chan faultrun.State, 2)}
	sf := scenarioFaults{runs: runs}
	f, err := faults.NewInfraFault("infra.service-stop", "rp-cdn-2:nginx", 60)
	require.NoError(t, err)
	id, err := sf.Inject(context.Background(), f, "시나리오 기준 · 유지 구간 장애 1")
	require.NoError(t, err)
	st := runs.Status()
	require.Len(t, st.Recent, 1)
	assert.Equal(t, "시나리오 기준 · 유지 구간 장애 1", st.Recent[0].Owner)
	assert.Equal(t, "서비스 멈춤 rp-cdn-2:nginx 60초", st.Recent[0].Label)

	runs.finish <- faultrun.StateDone
	assert.NoError(t, sf.Wait(context.Background(), id))

	id, err = sf.Inject(context.Background(), f, "시나리오 기준 · 유지 구간 장애 2")
	require.NoError(t, err)
	runs.finish <- faultrun.StateFailed
	assert.ErrorContains(t, sf.Wait(context.Background(), id), "복구 실패")
}
