package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/plan"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/settle"
)

type fakeQueue struct {
	mu   sync.Mutex
	jobs []runqueue.Job
}

func (q *fakeQueue) Submit(title, owner string, payload json.RawMessage) (runqueue.Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j := runqueue.Job{ID: int64(len(q.jobs) + 1), Title: title, Owner: owner, Payload: payload, Status: runqueue.StatusQueued,
		CreatedAt: time.Date(2026, 12, 16, 7, 30, 0, 0, time.UTC)}
	q.jobs = append(q.jobs, j)
	return j, nil
}

func (q *fakeQueue) Job(id int64) (runqueue.Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if id < 1 || int(id) > len(q.jobs) {
		return runqueue.Job{}, runqueue.ErrNotFound
	}
	return q.jobs[id-1], nil
}

func (q *fakeQueue) Jobs() []runqueue.Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]runqueue.Job(nil), q.jobs...)
}

func (q *fakeQueue) finish(id int64, s runqueue.Status) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.jobs[id-1].Status = s
}

func (q *fakeQueue) payload(t *testing.T, id int64) runserver.ScenarioJob {
	t.Helper()
	j, err := q.Job(id)
	require.NoError(t, err)
	var sj runserver.ScenarioJob
	require.NoError(t, json.Unmarshal(j.Payload, &sj))
	return sj
}

// fakeCluster는 잔잔한 클러스터다. unsettled·open을 채우면 잔잔하지 않다.
type fakeCluster struct {
	unsettled string
	open      []string
	// serverDiff·ioDiff는 서버·io 대상 차량 수가 묶음 구성(1000대)보다 많은 대수다. serverErr면 서버 수를 읽지 못한다.
	serverDiff, ioDiff int
	serverErr          error
}

func (c *fakeCluster) Unsettled(context.Context) (string, error)       { return c.unsettled, nil }
func (c *fakeCluster) OpenCampaigns(context.Context) ([]string, error) { return c.open, nil }
func (c *fakeCluster) CurrentVersions(context.Context, string, plan.Target) ([]string, error) {
	return []string{"1.0.0"}, nil
}
func (c *fakeCluster) ServerTargetCount(context.Context, plan.Target) (int, error) {
	return 1000 + c.serverDiff, c.serverErr
}
func (c *fakeCluster) IOTargetCount(context.Context, string, plan.Target) (int, error) {
	return 1000 + c.ioDiff, nil
}

type fakeFleets struct {
	ensured []string
	err     error
	// onEnsure는 전환 도중 일어나는 일(일정 끄기 등)이다.
	onEnsure func()
}

func (f *fakeFleets) Ensure(_ context.Context, id string, _ func(string, ...any)) error {
	f.ensured = append(f.ensured, id)
	if f.onEnsure != nil {
		f.onEnsure()
	}
	return f.err
}

type fakeGate struct{ blocked string }

func (g *fakeGate) Blocked() string { return g.blocked }

type fakeAnalyst struct {
	runIDs   []string
	finished []Finished
	err      error
	// onAnalyze는 Claude가 하는 일(계획·요청 파일 쓰기)이다.
	onAnalyze func()
}

func (a *fakeAnalyst) Analyze(_ context.Context, f Finished) (string, error) {
	a.runIDs = append(a.runIDs, f.RunID)
	a.finished = append(a.finished, f)
	if a.onAnalyze != nil {
		a.onAnalyze()
	}
	return "분석: " + f.RunID, a.err
}

type rig struct {
	s       *Scheduler
	q       *fakeQueue
	cluster *fakeCluster
	fleets  *fakeFleets
	analyst *fakeAnalyst
	sent    []string
	claude  string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	c, cat, l := fixtures(t)
	dir := t.TempDir()
	c.StopFile = filepath.Join(dir, "STOP")
	c.Standing.HumanDir = filepath.Join(dir, "human")
	c.Standing.ClaudeDir = filepath.Join(dir, "claude")
	c.Standing.CatalogRequestDir = filepath.Join(dir, "requests")
	c.Standing.MaxCatalogAddsPerDay = 1
	c.Standing.TrialVehicles = 500
	c.Baseline.Rounds = []BaselineRound{
		{File: "scenario-canary-phased.scenario", Fleet: "fleet-porter", FirmwareSizeMB: 50},
		{File: "scenario-constant-load.scenario", Fleet: "fleet-five-models", FirmwareSizeMB: 50},
	}
	r := &rig{q: &fakeQueue{}, cluster: &fakeCluster{}, fleets: &fakeFleets{}, analyst: &fakeAnalyst{}, claude: c.Standing.ClaudeDir}
	catPath := filepath.Join(dir, "catalog.json")
	require.NoError(t, cat.Save(catPath))
	r.s = &Scheduler{
		Config: c, Queue: r.q, Catalog: cat, CatalogPath: catPath, Layout: l, Cluster: r.cluster, Fleets: r.fleets, Analyst: r.analyst,
		Faults: &fakeGate{},
		Notify: func(_ context.Context, msg string) error { r.sent = append(r.sent, msg); return nil },
	}
	require.NoError(t, r.s.Open(filepath.Join(dir, "state")))
	return r
}

func (r *rig) step() { r.s.step(context.Background()) }

func (r *rig) last() string {
	if len(r.sent) == 0 {
		return ""
	}
	return r.sent[len(r.sent)-1]
}

func (r *rig) writePlan(t *testing.T, name string, p string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(r.claude, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(r.claude, name), []byte(p), 0o644))
}

const canaryPlan = `{
  "scenario": {"item": "scenario-canary-phased", "target": {"models": ["PORTER"], "hwVersions": ["HW1"]},
    "version": "2.0.0", "firmwareSizeMb": 50, "values": {"phases": 3}},
  "faults": [{"item": "fault-nginx-stop", "targets": ["rp-cdn-1:nginx"], "values": {"durationSec": 120}, "at": 10}],
  "reason": "카나리 단계 사이에 nginx를 멈춘다"
}`

func TestBaselineLoopsThroughRoundsAndNotifiesStartAndEnd(t *testing.T) {
	r := newRig(t)
	r.step()
	assert.Empty(t, r.q.Jobs(), "꺼져 있으면 넣지 않는다")

	require.NoError(t, r.s.Enable(true, false))
	r.step()
	require.Len(t, r.q.Jobs(), 1)
	j := r.q.payload(t, 1)
	assert.Equal(t, &runserver.AutoRound{SizeMB: 50}, j.Auto)
	assert.Equal(t, 180, j.TimeoutMinutes)
	assert.Equal(t, []string{"fleet-porter"}, r.fleets.ensured)
	assert.Contains(t, r.last(), "회차 시작: 기준 시험 · scenario-canary-phased.scenario (작업 #1, RUN_ID 20261216T0730Z-job1")
	assert.Equal(t, int64(1), r.s.Status().Current.JobID)
	assert.True(t, r.s.Status().NextRun.IsZero(), "작업이 도는 동안은 다음 시각이 없다")

	r.step() // 아직 돈다
	assert.Len(t, r.q.Jobs(), 1)

	r.q.finish(1, runqueue.StatusDone)
	r.step()
	assert.Contains(t, r.last(), "회차 끝: 기준 시험 · scenario-canary-phased.scenario")
	assert.Nil(t, r.s.Status().Current)
	r.step()
	require.Len(t, r.q.Jobs(), 2)
	assert.Equal(t, []string{"fleet-porter", "fleet-five-models"}, r.fleets.ensured)
	assert.Empty(t, r.analyst.runIDs, "기준 시험은 Claude를 부르지 않는다")
}

func TestStopFileBlocksNewRoundsAndNotifiesOnce(t *testing.T) {
	r := newRig(t)
	require.NoError(t, r.s.Enable(true, false))
	require.NoError(t, os.WriteFile(r.s.Config.StopFile, nil, 0o644))

	r.step()
	r.step()
	assert.Empty(t, r.q.Jobs())
	assert.Len(t, r.sent, 1)
	assert.Contains(t, r.sent[0], "중지 파일")
	assert.True(t, r.s.Status().StopFile)

	require.NoError(t, os.Remove(r.s.Config.StopFile))
	r.step()
	assert.Len(t, r.q.Jobs(), 1)
}

func TestUnsettledClusterBlocksStart(t *testing.T) {
	r := newRig(t)
	r.cluster.unsettled, r.cluster.open = "받는 중인 차량 3대", []string{"P1-PORTER-1.0.1"}
	require.NoError(t, r.s.Enable(true, false))

	r.step()
	assert.Empty(t, r.q.Jobs())
	assert.Contains(t, r.last(), "앞 회차가 아직 잔잔해지지 않았습니다: 받는 중인 차량 3대; 활성 · 일시 중지 캠페인이 남아 있습니다: P1-PORTER-1.0.1")
}

func TestFleetSwitchFailureBlocksAndWaits(t *testing.T) {
	r := newRig(t)
	r.fleets.err = errors.New("대기 상태가 되지 않았습니다")
	require.NoError(t, r.s.Enable(true, false))

	r.step()
	assert.Empty(t, r.q.Jobs())
	assert.Contains(t, r.last(), "차량 묶음 fleet-porter 전환 실패로 시작하지 않습니다")
	assert.False(t, r.s.Status().NextRun.Before(time.Now().Add(9*time.Minute)), "휴지만큼 뒤에 다시 본다")
}

// 다른 쪽(API 띄우기)이 묶음 잠금을 잡고 있으면 알리지 않고 조금 뒤 다시 본다.
func TestFleetLockBusyWaitsWithoutNotify(t *testing.T) {
	r := newRig(t)
	r.fleets.err = fmt.Errorf("%w: API 차량 띄우기", fleet.ErrBusy)
	require.NoError(t, r.s.Enable(true, false))
	sent := len(r.sent)

	r.step()
	assert.Empty(t, r.q.Jobs())
	assert.Len(t, r.sent, sent, "띄우기가 끝나면 풀리므로 알리지 않는다")
	assert.Contains(t, r.s.Status().Blocked, "API 차량 띄우기")
	next := r.s.Status().NextRun
	assert.True(t, next.After(time.Now().Add(waitRetry-time.Minute)) && next.Before(time.Now().Add(waitRetry+time.Minute)),
		"휴지가 아니라 waitRetry 뒤에 다시 본다: %s", next)

	r.fleets.err = nil
	r.s.update(func(st *State) { st.NextAt = time.Time{} })
	r.step()
	assert.Len(t, r.q.Jobs(), 1)
}

func TestFailedRoundTurnsScheduleOff(t *testing.T) {
	r := newRig(t)
	require.NoError(t, r.s.Enable(true, false))
	r.step()
	r.q.finish(1, runqueue.StatusFailed)
	r.step()

	assert.Contains(t, r.last(), "회차 중단(failed)")
	assert.False(t, r.s.Status().Enabled())
	r.step()
	assert.Len(t, r.q.Jobs(), 1)
}

func TestOverLimitBaselineIsTurnedOff(t *testing.T) {
	r := newRig(t)
	r.s.Config.Limits.Values = map[string]float64{"vehicles": 100, "firmwareSizeMb": 100}
	require.NoError(t, r.s.Enable(true, false))

	r.step()
	assert.Empty(t, r.q.Jobs())
	assert.Contains(t, r.last(), "안전 한도: 대상 차량 수 2000가 한도 100를 넘습니다")
	assert.False(t, r.s.Status().Baseline)
	assert.Empty(t, r.fleets.ensured, "한도를 넘으면 묶음도 바꾸지 않는다")
}

func TestBlockedFaultRecoveryStopsNewRounds(t *testing.T) {
	r := newRig(t)
	gate := &fakeGate{blocked: "#3 rp-cdn-1 nginx 멈춤 복구 실패"}
	r.s.Faults = gate
	require.NoError(t, r.s.Enable(true, false))

	r.step()
	r.step()
	assert.Empty(t, r.q.Jobs())
	assert.Len(t, r.sent, 1, "같은 이유는 한 번만 알린다")
	assert.Contains(t, r.last(), "복구에 실패한 인프라 장애가 있어 새 회차를 시작하지 않습니다")

	gate.blocked = ""
	r.step()
	assert.Len(t, r.q.Jobs(), 1)
}

func TestFaultPlanIsRejectedWithoutFaults(t *testing.T) {
	r := newRig(t)
	r.s.Faults = nil
	r.writePlan(t, "canary.json", canaryPlan)
	require.NoError(t, r.s.Enable(false, true))

	r.step()
	assert.Empty(t, r.q.Jobs())
	assert.FileExists(t, filepath.Join(r.claude, rejectedDir, "canary.json"))
	assert.Contains(t, r.last(), runserver.ErrNoFaults.Error())
	assert.True(t, r.s.Status().Standing, "일정은 끄지 않는다")
}

func TestDisableDuringFleetSwitchDoesNotSubmit(t *testing.T) {
	r := newRig(t)
	require.NoError(t, r.s.Enable(true, false))
	r.fleets.onEnsure = r.s.Disable

	r.step()
	assert.Empty(t, r.q.Jobs())
}

func TestStandingRunsPlanThenAnalyzesAndRecordsTrial(t *testing.T) {
	r := newRig(t)
	r.writePlan(t, "canary.json", canaryPlan)
	require.NoError(t, r.s.Enable(false, true))

	r.step()
	require.Len(t, r.q.Jobs(), 1)
	j := r.q.payload(t, 1)
	require.NotNil(t, j.Fault)
	assert.Equal(t, 60.0, j.Fault.Values["durationSec"], "신규 항목이라 장애 길이를 줄인다")
	assert.Equal(t, "infra.service-stop", j.Fault.Part)
	cur := r.s.Status().Current
	require.NotNil(t, cur.Recovery)
	assert.Equal(t, "infra.service-stop", cur.Recovery.FaultPart)

	r.q.finish(1, runqueue.StatusDone)
	r.step()
	assert.FileExists(t, filepath.Join(r.claude, doneDir, "canary.json"))
	assert.NoFileExists(t, filepath.Join(r.claude, "canary.json"))
	assert.Equal(t, []string{"20261216T0730Z-job1"}, r.analyst.runIDs)
	st := r.s.Status()
	assert.Equal(t, []plan.Combo{{Scenario: "scenario-canary-phased", Fault: "fault-nginx-stop"}}, st.History)

	cat, err := catalog.Load(r.s.CatalogPath)
	require.NoError(t, err)
	it, _ := cat.Find("fault-nginx-stop")
	assert.Equal(t, catalog.StatusVerified, it.Status, "사람 없이 끝난 신규 항목은 검증됨")

	// 다음 계획이 없으면 상시 시험만 멈추고 기다린다.
	r.step()
	assert.Equal(t, "다음 계획 파일이 없습니다", r.s.Status().Held)
	assert.Contains(t, r.last(), "계획 파일이 생기면 이어 갑니다")
	r.step()
	assert.Len(t, r.q.Jobs(), 1)
}

func TestStandingHoldsWhenClaudeFailsButBaselineContinues(t *testing.T) {
	r := newRig(t)
	r.analyst.err = errors.New("claude -p 시간 초과")
	r.writePlan(t, "canary.json", canaryPlan)
	require.NoError(t, r.s.Enable(true, true))

	r.step() // 기준 시험부터
	r.q.finish(1, runqueue.StatusDone)
	r.step()
	r.step() // 상시 시험
	require.Len(t, r.q.Jobs(), 2)
	assert.Equal(t, TrackStanding, r.s.Status().Current.Track)
	r.q.finish(2, runqueue.StatusDone)
	r.step()
	st := r.s.Status()
	assert.Contains(t, st.Held, "Claude 분석 호출 실패")
	assert.True(t, st.HeldUntilPlan)

	r.step()
	require.Len(t, r.q.Jobs(), 3, "기준 시험은 그대로 돈다")
	assert.Equal(t, TrackBaseline, r.s.Status().Current.Track)
	r.q.finish(3, runqueue.StatusDone)
	r.step()

	// 계획 파일이 생기면 이어 간다.
	r.writePlan(t, "next.json", strings.Replace(canaryPlan, `"phases": 3`, `"phases": 2`, 1))
	r.step()
	require.Len(t, r.q.Jobs(), 4)
	assert.Equal(t, TrackStanding, r.s.Status().Current.Track)
	assert.Contains(t, strings.Join(r.sent, "\n"), "계획 파일이 생겨 상시 시험을 이어 갑니다")
}

func TestRecoveryStopWaitsForHuman(t *testing.T) {
	r := newRig(t)
	r.writePlan(t, "canary.json", canaryPlan)
	require.NoError(t, r.s.Enable(false, true))
	r.s.HoldStanding(context.Background(), "복구 뒤 10분 안에 돌아오지 않음", false)

	r.step()
	assert.Empty(t, r.q.Jobs(), "사람이 다시 켤 때까지 계획이 있어도 넣지 않는다")
	require.NoError(t, r.s.Enable(false, true))
	r.step()
	assert.Len(t, r.q.Jobs(), 1)
}

func TestBadPlansAreMovedToRejected(t *testing.T) {
	r := newRig(t)
	r.writePlan(t, "broken.json", `{"scenario": {}, "author": "human"}`)
	r.writePlan(t, "unknown.json", strings.Replace(canaryPlan, "scenario-canary-phased", "scenario-none", 1))
	require.NoError(t, r.s.Enable(false, true))

	r.step()
	assert.FileExists(t, filepath.Join(r.claude, rejectedDir, "broken.json"))
	r.step()
	assert.FileExists(t, filepath.Join(r.claude, rejectedDir, "unknown.json"))
	assert.Contains(t, strings.Join(r.sent, "\n"), "상시 시험 계획 실행 안 함: unknown.json")
	assert.Empty(t, r.q.Jobs())
}

func TestCanaryPlanIsRejectedBeforeSwitchWhenServerCountCannotMatch(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*fakeCluster)
		want string
	}{
		"조회 API 없음":    {func(c *fakeCluster) { c.serverErr = settle.ErrNoServerCount }, settle.ErrNoServerCount.Error()},
		"서버가 거절":       {func(c *fakeCluster) { c.serverErr = fmt.Errorf("%w: 401", settle.ErrServerCountRefused) }, settle.ErrServerCountRefused.Error()},
		"서버 수가 묶음과 다름": {func(c *fakeCluster) { c.serverDiff = 3 }, "서버에 등록된 대상 차량 1003대와 io에 켜진 대상 차량 1000대가 다릅니다"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			tc.edit(r.cluster)
			r.writePlan(t, "canary.json", canaryPlan)
			require.NoError(t, r.s.Enable(false, true))

			r.step()
			assert.Empty(t, r.q.Jobs())
			assert.Empty(t, r.fleets.ensured, "묶음을 켜기 전에 거른다")
			assert.FileExists(t, filepath.Join(r.claude, rejectedDir, "canary.json"))
			assert.Contains(t, r.last(), tc.want)
		})
	}
}

func TestCanaryPlanWaitsWhileIOCountDiffersAfterSwitch(t *testing.T) {
	r := newRig(t)
	r.cluster.ioDiff = -3
	r.writePlan(t, "canary.json", canaryPlan)
	require.NoError(t, r.s.Enable(false, true))

	r.step()
	assert.Empty(t, r.q.Jobs())
	assert.Equal(t, []string{"fleet-porter"}, r.fleets.ensured, "묶음을 켠 뒤 io에 켜진 수와 대조한다")
	assert.FileExists(t, filepath.Join(r.claude, "canary.json"), "켜진 차량이 늘면 풀릴 수 있어 계획을 두고 기다린다")
	assert.Contains(t, r.last(), "서버에 등록된 대상 차량 1000대와 io에 켜진 대상 차량 997대가 다릅니다")

	r.cluster.ioDiff = 0
	r.s.Now = func() time.Time { return time.Now().Add(waitRetry) }
	r.step()
	assert.Len(t, r.q.Jobs(), 1, "수가 같아지면 실행한다")
}

func TestCanaryPlanSwitchesWhenServerCountIsTemporarilyUnreadable(t *testing.T) {
	r := newRig(t)
	r.cluster.serverErr = errors.New("connection refused")
	r.writePlan(t, "canary.json", canaryPlan)
	require.NoError(t, r.s.Enable(false, true))

	r.step()
	assert.Equal(t, []string{"fleet-porter"}, r.fleets.ensured, "잠깐의 조회 실패로는 거르지 않는다")
	assert.FileExists(t, filepath.Join(r.claude, "canary.json"))
	assert.Contains(t, r.last(), "connection refused")
}

func TestWaitablePlanProblemsKeepPlanAndBlock(t *testing.T) {
	r := newRig(t)
	r.writePlan(t, "canary.json", canaryPlan)
	r.cluster.unsettled = "ota 파드 수: 2 < 최소 3"
	require.NoError(t, r.s.Enable(false, true))

	r.step()
	assert.Empty(t, r.q.Jobs())
	assert.FileExists(t, filepath.Join(r.claude, "canary.json"), "기다리면 풀리는 이유면 계획을 두고 기다린다")
	assert.Contains(t, r.last(), "앞 회차 잔잔함")

	r.cluster.unsettled = ""
	r.step()
	assert.Empty(t, r.q.Jobs(), "바로 다시 점검하지 않고 잠시 뒤에 본다")
	r.s.Now = func() time.Time { return time.Now().Add(waitRetry) }
	r.step()
	assert.Len(t, r.q.Jobs(), 1)
}

func TestEnableRefusesTracksWithoutConfig(t *testing.T) {
	r := newRig(t)
	r.s.Config.Baseline = Baseline{}
	assert.ErrorContains(t, r.s.Enable(true, false), "기준 시험(baseline)이 없습니다")
	assert.Error(t, r.s.Enable(false, false))
	r.s.Config.Standing = Standing{}
	assert.ErrorIs(t, r.s.Enable(false, true), ErrNoConfig)
}

func TestStateSurvivesSchedulerRestart(t *testing.T) {
	r := newRig(t)
	require.NoError(t, r.s.Enable(true, false))
	r.step()

	again := &Scheduler{Config: r.s.Config, Queue: r.q}
	require.NoError(t, again.Open(r.s.dir))
	st := again.Status()
	assert.True(t, st.Baseline)
	require.NotNil(t, st.Current)
	assert.Equal(t, int64(1), st.Current.JobID)
}
