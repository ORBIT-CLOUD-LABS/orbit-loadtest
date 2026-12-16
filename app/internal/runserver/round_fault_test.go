package runserver

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// fakeFaults는 장애 흐름이다. 회차가 끝날 때(ctx 끝)까지 기다렸다가 err를 돌려준다.
type fakeFaults struct {
	mu     sync.Mutex
	runIDs []string
	faults []RoundFault
	ended  bool
	err    error
}

func (f *fakeFaults) Run(ctx context.Context, runID string, rf RoundFault, state func() scenario.State, _ func(string, ...any)) error {
	f.mu.Lock()
	f.runIDs, f.faults = append(f.runIDs, runID), append(f.faults, rf)
	f.mu.Unlock()
	_ = state() // 진행률을 읽을 수 있다
	<-ctx.Done()
	f.mu.Lock()
	f.ended = true
	f.mu.Unlock()
	return f.err
}

func (f *fakeFaults) snapshot() ([]string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.runIDs...), f.ended
}

func jobPayload(t *testing.T, mod func(*ScenarioJob)) json.RawMessage {
	s := oneModelScenario()
	s.StartDelayMinutes = 0
	j := ScenarioJob{File: "a.scenario", Scenario: s}
	mod(&j)
	b, err := json.Marshal(j)
	require.NoError(t, err)
	return b
}

var vmFault = &RoundFault{Item: "fault-vm-poweroff", Part: "infra.vm-poweroff", Targets: []string{"ota-main-1"}, Values: map[string]float64{"durationSec": 60}, At: 5, From: "start"}

func TestJobWithFaultNeedsFaultRunner(t *testing.T) {
	o, f := &jobOTA{}, &jobFleet{version: "1.0.0"}
	q, err := runqueue.Open(t.TempDir(), newExecutor(o, f))
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	j, err := q.Submit("a", "kim", jobPayload(t, func(j *ScenarioJob) { j.Fault = vmFault }))
	require.NoError(t, err)
	got := waitJob(t, q, j.ID, runqueue.StatusFailed)
	assert.Contains(t, got.Error, ErrNoFaults.Error())
	n, _ := o.counts()
	assert.Zero(t, n, "되돌릴 수 없으면 캠페인도 만들지 않는다")
}

func TestJobRunsFaultDuringRoundAndEndsItAfterward(t *testing.T) {
	o, f, ff := &jobOTA{}, &jobFleet{version: "1.0.0"}, &fakeFaults{}
	e := newExecutor(o, f)
	e.Faults = ff
	q, err := runqueue.Open(t.TempDir(), e)
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	j, err := q.Submit("a", "kim", jobPayload(t, func(j *ScenarioJob) { j.Fault = vmFault }))
	require.NoError(t, err)
	require.Eventually(t, func() bool { ids, _ := ff.snapshot(); return len(ids) == 1 }, 5*time.Second, 10*time.Millisecond)
	_, ended := ff.snapshot()
	assert.False(t, ended, "회차가 도는 동안 장애 흐름은 이어진다")

	f.setVersion("1.1.0")
	done := waitJob(t, q, j.ID, runqueue.StatusDone)
	ids, ended := ff.snapshot()
	assert.True(t, ended)
	assert.Equal(t, []string{RunID(done)}, ids)
}

func TestJobFailsButKeepsReportWhenFaultNotRecovered(t *testing.T) {
	o, f, ff := &jobOTA{}, &jobFleet{version: "1.1.0"}, &fakeFaults{err: errors.New("VM이 켜지지 않음")}
	e := newExecutor(o, f)
	e.Faults = ff
	q, err := runqueue.Open(t.TempDir(), e)
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	j, err := q.Submit("a", "kim", jobPayload(t, func(j *ScenarioJob) { j.Fault = vmFault }))
	require.NoError(t, err)
	got := waitJob(t, q, j.ID, runqueue.StatusFailed)
	assert.Contains(t, got.Error, "VM이 켜지지 않음")
	_, err = q.File(j.ID, ReportFile)
	assert.NoError(t, err, "되돌리지 못해도 보고서는 남긴다")
}

func TestJobEndsAtRoundTimeoutAndStopsCampaigns(t *testing.T) {
	o, f := &jobOTA{}, &jobFleet{version: "1.0.0"} // 차량이 올라가지 않아 끝나지 않는다
	e := newExecutor(o, f)
	// 실행기 시계를 회차 제한 시간 뒤로 돌려, 시작하자마자 제한 시간이 지난 것으로 본다.
	e.Deps.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	q, err := runqueue.Open(t.TempDir(), e)
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	j, err := q.Submit("a", "kim", jobPayload(t, func(j *ScenarioJob) { j.TimeoutMinutes = 60 }))
	require.NoError(t, err)
	waitJob(t, q, j.ID, runqueue.StatusDone)
	_, statuses := o.counts()
	assert.Equal(t, []string{ota.StatusInactive}, statuses)
	log, err := q.Log(j.ID)
	require.NoError(t, err)
	assert.Contains(t, string(log), "회차 제한 시간 60분이 지나")
	_, err = q.File(j.ID, ReportFile)
	assert.NoError(t, err)
}

// scenarioFaultPayload는 1단계 시작에 장애 하나를 적은 시나리오 작업이다.
func scenarioFaultPayload(t *testing.T, roundFault *RoundFault) json.RawMessage {
	return jobPayload(t, func(j *ScenarioJob) {
		j.Scenario.Phases[0].Faults = []catalog.Step{scenario.NewFault("infra.service-stop", "rp-cdn-2:nginx", 0, 60)}
		j.Fault = roundFault
	})
}

func TestJobWithScenarioFaultsRefusesRoundFaultOrMissingInjector(t *testing.T) {
	o, f := &jobOTA{}, &jobFleet{version: "1.0.0"}
	e := newExecutor(o, f)
	e.Faults = &fakeFaults{}
	q, err := runqueue.Open(t.TempDir(), e)
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	j, err := q.Submit("a", "kim", scenarioFaultPayload(t, vmFault))
	require.NoError(t, err)
	got := waitJob(t, q, j.ID, runqueue.StatusFailed)
	assert.Contains(t, got.Error, ErrTwoFaults.Error(), "한 회차에 장애는 하나")

	j, err = q.Submit("a", "kim", scenarioFaultPayload(t, nil))
	require.NoError(t, err)
	got = waitJob(t, q, j.ID, runqueue.StatusFailed)
	assert.Contains(t, got.Error, ErrNoFaults.Error(), "시나리오 장애를 넣을 곳이 없으면 시작하지 않는다")
	n, _ := o.counts()
	assert.Zero(t, n)
}

// fakeScenarioFaults는 시나리오 장애 자동 복구다. 넣은 장애는 release가 닫힐 때 끝나고, waitErr를 돌려준다.
type fakeScenarioFaults struct {
	mu      sync.Mutex
	owners  []string
	waited  []int64
	release chan struct{}
	waitErr error
}

func (f *fakeScenarioFaults) Inject(_ context.Context, fault faults.InfraFault, owner string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.owners = append(f.owners, owner+" · "+fault.Label())
	return int64(len(f.owners)), nil
}

func (f *fakeScenarioFaults) Wait(ctx context.Context, id int64) error {
	select {
	case <-f.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.waited = append(f.waited, id)
	return f.waitErr
}

func (f *fakeScenarioFaults) snapshot() ([]string, []int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.owners...), append([]int64(nil), f.waited...)
}

// 시나리오 장애는 정한 때에 들어가고, 회차는 그 장애가 되돌려진 뒤에 끝난다.
func TestJobInjectsScenarioFaultAndWaitsForRecovery(t *testing.T) {
	o, f := &jobOTA{}, &jobFleet{version: "1.0.0"}
	sf := &fakeScenarioFaults{release: make(chan struct{})}
	e := newExecutor(o, f)
	e.ScenarioFaults = sf
	q, err := runqueue.Open(t.TempDir(), e)
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	j, err := q.Submit("a", "kim", scenarioFaultPayload(t, nil))
	require.NoError(t, err)
	require.Eventually(t, func() bool { owners, _ := sf.snapshot(); return len(owners) == 1 }, 5*time.Second, 10*time.Millisecond)
	f.setVersion("1.1.0")
	require.Eventually(t, func() bool { r, err := e.current(); return err == nil && r.State().Finished }, 5*time.Second, 10*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	got, err := q.Job(j.ID)
	require.NoError(t, err)
	assert.Equal(t, runqueue.StatusRunning, got.Status, "되돌리기 전에는 회차를 끝내지 않는다")

	close(sf.release)
	waitJob(t, q, j.ID, runqueue.StatusDone)
	owners, waited := sf.snapshot()
	assert.Equal(t, []string{"시나리오 runserver · 1단계 장애 1 · 서비스 멈춤 rp-cdn-2:nginx 60초"}, owners)
	assert.Equal(t, []int64{1}, waited)
	log, err := q.Log(j.ID)
	require.NoError(t, err)
	assert.Contains(t, string(log), "1단계 장애 1 넣음 · 서비스 멈춤 rp-cdn-2:nginx 60초")
	assert.True(t, savedState(t, q, j.ID).Phases[0].FaultsSent[0])
}

// 시나리오 장애를 되돌리지 못하면 회차 장애처럼 보고서는 남기고 작업은 실패로 끝낸다.
func TestJobFailsWhenScenarioFaultNotRecovered(t *testing.T) {
	o, f := &jobOTA{}, &jobFleet{version: "1.0.0"}
	sf := &fakeScenarioFaults{release: make(chan struct{}), waitErr: errors.New("인프라 장애 #1 복구 실패")}
	close(sf.release)
	e := newExecutor(o, f)
	e.ScenarioFaults = sf
	q, err := runqueue.Open(t.TempDir(), e)
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	j, err := q.Submit("a", "kim", scenarioFaultPayload(t, nil))
	require.NoError(t, err)
	require.Eventually(t, func() bool { owners, _ := sf.snapshot(); return len(owners) == 1 }, 5*time.Second, 10*time.Millisecond)
	f.setVersion("1.1.0")
	got := waitJob(t, q, j.ID, runqueue.StatusFailed)
	assert.Contains(t, got.Error, "시나리오 장애: 인프라 장애 #1 복구 실패")
	_, err = q.File(j.ID, ReportFile)
	assert.NoError(t, err)
}
