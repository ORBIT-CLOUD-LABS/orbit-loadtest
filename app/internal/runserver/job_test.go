package runserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// jobOTA는 고루틴에서 불러도 되는 OTA 가짜다. 등록한 캠페인과 바꾼 상태를 모은다.
type jobOTA struct {
	mu         sync.Mutex
	fake       fakeScenarioOTA
	statusSets []string
}

func (o *jobOTA) Artifacts(ctx context.Context, model string) ([]ota.Artifact, error) {
	return o.fake.Artifacts(ctx, model)
}

func (o *jobOTA) RegisterCampaign(ctx context.Context, nc ota.NewCampaign) (int64, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.fake.RegisterCampaign(ctx, nc)
}

func (o *jobOTA) Campaigns(ctx context.Context, status string) ([]ota.Campaign, error) {
	return o.fake.Campaigns(ctx, status)
}

func (o *jobOTA) SetCampaignStatus(_ context.Context, _ int64, status string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.statusSets = append(o.statusSets, status)
	return nil
}

func (o *jobOTA) CampaignStats(ctx context.Context, id int64) (ota.Stats, error) {
	return o.fake.CampaignStats(ctx, id)
}

func (o *jobOTA) counts() (registered int, statuses []string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.fake.registered), append([]string(nil), o.statusSets...)
}

// jobFleet은 io 차량 하나의 현황이다. 버전을 바꿔 단계 진행을 흉내 낸다.
type jobFleet struct {
	mu      sync.Mutex
	version string
	// gone이면 차량을 지운 뒤처럼 현황을 읽지 못한다.
	gone bool
}

func (f *jobFleet) setVersion(v string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.version = v
}

func (f *jobFleet) setGone() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gone = true
}

func (f *jobFleet) Status(context.Context) (fleet.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gone {
		return fleet.Snapshot{}, errors.New("차량 없음")
	}
	return fleet.Snapshot{Vehicles: []fleet.VehicleStatus{{ID: "v1", Model: "K6-A", CurrentVersion: f.version, Container: "running"}}}, nil
}

func (f *jobFleet) BatchFlowLogs(context.Context, string) ([]fleet.LogLine, error) { return nil, nil }

func (f *jobFleet) BatchSpec(context.Context, string) (fleet.Spec, error) { return fleet.Spec{}, nil }

// notices는 보낸 판정 알림을 모은다.
type notices struct {
	mu    sync.Mutex
	texts []string
}

func (n *notices) send(_ context.Context, text string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.texts = append(n.texts, text)
	return nil
}

func (n *notices) all() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.texts...)
}

func newExecutor(o *jobOTA, f *jobFleet) *ScenarioExecutor {
	return newExecutorNotify(o, f, nil)
}

func newExecutorNotify(o *jobOTA, f *jobFleet, n *notices) *ScenarioExecutor {
	r := &Reporter{Fleet: f, Stats: o, Dir: "/var/lib/orbit-runserver"}
	if n != nil {
		r.Notify = n.send
	}
	return &ScenarioExecutor{
		Deps:    ScenarioDeps{OTA: o, Snapshot: f.Status},
		Reports: r, Every: 10 * time.Millisecond,
	}
}

func scenarioPayload(t *testing.T) json.RawMessage {
	s := oneModelScenario()
	// 사람 확인 없이 끝나도록 시작 지연을 없앤다.
	s.StartDelayMinutes = 0
	b, err := json.Marshal(ScenarioJob{File: "a.scenario", Scenario: s})
	require.NoError(t, err)
	return b
}

func runQueue(q *runqueue.Queue) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { q.Run(ctx); close(done) }()
	return func() { cancel(); <-done }
}

func waitJob(t *testing.T, q *runqueue.Queue, id int64, want runqueue.Status) runqueue.Job {
	t.Helper()
	var j runqueue.Job
	require.Eventually(t, func() bool {
		j, _ = q.Job(id)
		return j.Status == want
	}, 5*time.Second, 10*time.Millisecond, "작업 상태가 %s가 되지 않음", want)
	return j
}

func savedState(t *testing.T, q *runqueue.Queue, id int64) scenario.State {
	t.Helper()
	b, err := q.State(id)
	require.NoError(t, err)
	var st scenario.State
	require.NoError(t, json.Unmarshal(b, &st))
	return st
}

func TestScenarioJobRunsToEndAndWritesReport(t *testing.T) {
	o, f, sent := &jobOTA{}, &jobFleet{version: "1.0.0"}, &notices{}
	e := newExecutorNotify(o, f, sent)
	q, err := runqueue.Open(t.TempDir(), e)
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	j, err := q.Submit("a", "kim", scenarioPayload(t))
	require.NoError(t, err)
	require.Eventually(t, func() bool { n, _ := o.counts(); return n == 1 }, 5*time.Second, 10*time.Millisecond)
	f.setVersion("1.1.0")

	waitJob(t, q, j.ID, runqueue.StatusDone)
	assert.True(t, savedState(t, q, j.ID).Finished)
	md, err := q.File(j.ID, ReportFile)
	require.NoError(t, err)
	assert.Contains(t, string(md), "# 부하 시험 결과 runserver")
	assert.Contains(t, string(md), "캠페인 #1")
	_, err = q.File(j.ID, ReportCSVFile)
	assert.NoError(t, err)
	verdict, err := q.File(j.ID, VerdictFile)
	require.NoError(t, err)
	assert.Contains(t, string(verdict), "## 판정: 판정 보류")
	assert.Contains(t, string(verdict), "| #1 | 0 | 0 | 0 | 0 | 0 | 0 |", "이 회차 캠페인의 유실을 통계 API와 맞춘다")
	_, err = q.File(j.ID, VerdictJSONFile)
	assert.NoError(t, err)
	_, err = q.File(j.ID, RangeFile)
	assert.ErrorIs(t, err, runqueue.ErrNotFound, "Grafana 토큰이 없으면 구간 리포트를 남기지 않는다")
	log, err := q.Log(j.ID)
	require.NoError(t, err)
	assert.Contains(t, string(log), "시나리오 시작")
	assert.Contains(t, string(log), "시나리오 완료")
	assert.Contains(t, string(log), "보고서 저장 · 판정 판정 보류")
	require.Len(t, sent.all(), 1)
	assert.Contains(t, sent.all()[0], "**[판정 보류]** 회차 1 · runserver")
	assert.Contains(t, sent.all()[0], "보고서: /var/lib/orbit-runserver/1")

	// 같은 작업 ID로 다시 만든다. 구간은 처음과 같고 알림은 다시 보내지 않는다.
	// 그사이 io 차량을 지워도(현황을 못 읽어도) 처음 보고서의 결과 요약·유실 대조를 그대로 쓴다.
	first := savedState(t, q, j.ID).StartedAt
	done, _ := q.Job(j.ID)
	f.setGone()
	rep, err := e.Reports.Rebuild(context.Background(), q, j.ID)
	require.NoError(t, err)
	assert.Equal(t, j.ID, rep.RunID)
	assert.True(t, rep.Range.From.Equal(first))
	assert.True(t, rep.Range.To.Equal(done.EndedAt))
	require.Len(t, rep.Loss, 1)
	assert.Equal(t, int64(1), rep.Loss[0].CampaignID)
	again, err := q.File(j.ID, ReportFile)
	require.NoError(t, err)
	assert.Equal(t, md, again, "결과 요약은 처음 것을 둔다")
	assert.Len(t, sent.all(), 1)
}

func TestRebuildRefusesUnfinishedJob(t *testing.T) {
	o, f := &jobOTA{}, &jobFleet{version: "1.0.0"}
	e := newExecutor(o, f)
	q, err := runqueue.Open(t.TempDir(), e)
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	j, err := q.Submit("a", "kim", scenarioPayload(t))
	require.NoError(t, err)
	require.Eventually(t, func() bool { n, _ := o.counts(); return n == 1 }, 5*time.Second, 10*time.Millisecond)
	_, err = e.Reports.Rebuild(context.Background(), q, j.ID)
	assert.ErrorIs(t, err, ErrJobNotFinished)
	_, err = e.Reports.Rebuild(context.Background(), q, 99)
	assert.ErrorIs(t, err, runqueue.ErrNotFound)
}

func TestScenarioJobResumesAfterRestartWithoutRegisteringAgain(t *testing.T) {
	dir := t.TempDir()
	o, f := &jobOTA{}, &jobFleet{version: "1.0.0"}
	q, err := runqueue.Open(dir, newExecutor(o, f))
	require.NoError(t, err)
	stop := runQueue(q)
	j, err := q.Submit("a", "kim", scenarioPayload(t))
	require.NoError(t, err)
	require.Eventually(t, func() bool { n, _ := o.counts(); return n == 1 }, 5*time.Second, 10*time.Millisecond)
	// 서버가 꺼진다(강제 종료와 같다: 디스크에는 running과 마지막 실행 상태만 남는다).
	stop()
	assert.True(t, savedState(t, q, j.ID).Running)

	// 꺼진 동안 차량이 올라갔다.
	f.setVersion("1.1.0")
	q2, err := runqueue.Open(dir, newExecutor(o, f))
	require.NoError(t, err)
	stop2 := runQueue(q2)
	defer stop2()

	got := waitJob(t, q2, j.ID, runqueue.StatusDone)
	assert.Equal(t, 1, got.Resumes)
	n, _ := o.counts()
	assert.Equal(t, 1, n, "이어 갈 때 캠페인을 다시 등록하지 않는다")
	assert.True(t, savedState(t, q2, j.ID).Finished)
	_, err = q2.File(j.ID, ReportFile)
	assert.NoError(t, err)
}

func TestScenarioJobCancelStopsCampaigns(t *testing.T) {
	o, f := &jobOTA{}, &jobFleet{version: "1.0.0"}
	e := newExecutor(o, f)
	q, err := runqueue.Open(t.TempDir(), e)
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	j, err := q.Submit("a", "kim", scenarioPayload(t))
	require.NoError(t, err)
	require.Eventually(t, func() bool { n, _ := o.counts(); return n == 1 }, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, e.Pause(context.Background()))

	_, err = q.Cancel(j.ID)
	require.NoError(t, err)
	waitJob(t, q, j.ID, runqueue.StatusCanceled)
	_, statuses := o.counts()
	assert.Equal(t, []string{ota.StatusPaused, ota.StatusInactive}, statuses, "취소하면 캠페인을 끈다")
	assert.False(t, savedState(t, q, j.ID).Running)
	_, err = q.File(j.ID, ReportFile)
	assert.NoError(t, err, "취소한 작업도 보고서를 남긴다")
	verdict, err := q.File(j.ID, VerdictFile)
	require.NoError(t, err)
	assert.Contains(t, string(verdict), "(취소됨, 취소 전까지 잰 값)", "취소한 회차는 끝까지 돌린 회차와 구분한다")
	assert.ErrorIs(t, e.Pause(context.Background()), ErrNoRun)
}

func TestScenarioJobResumeWithoutStateFails(t *testing.T) {
	dir := t.TempDir()
	// 시작 도중 꺼진 작업: running인데 실행 상태가 없다.
	blocked := make(chan struct{})
	q, err := runqueue.Open(dir, blockExec{blocked})
	require.NoError(t, err)
	stop := runQueue(q)
	j, err := q.Submit("a", "kim", scenarioPayload(t))
	require.NoError(t, err)
	<-blocked
	stop()

	o, f := &jobOTA{}, &jobFleet{version: "1.0.0"}
	q2, err := runqueue.Open(dir, newExecutor(o, f))
	require.NoError(t, err)
	stop2 := runQueue(q2)
	defer stop2()
	got := waitJob(t, q2, j.ID, runqueue.StatusFailed)
	assert.Contains(t, got.Error, "이어 갈 수 없습니다")
	n, _ := o.counts()
	assert.Zero(t, n)
}

// alertExec는 실행기 알림 두 개를 보낸다. 첫 알림은 보내기가 실패한다.
type alertExec struct {
	notify func(context.Context, string) error
}

func (a alertExec) Execute(_ context.Context, run *runqueue.Run) error {
	alert := jobAlert(run, a.notify)
	alert("io 현황을 10분 0초 동안 못 읽음")
	alert("둘째")
	return nil
}

// 실행기 알림은 작업 번호를 붙여 따로 보내고, 보내지 못하면 작업 기록에 남긴다(#186).
func TestJobAlertSendsWithJobIDAndLogsFailure(t *testing.T) {
	sent := &notices{}
	notify := func(ctx context.Context, text string) error {
		if text == "작업 1 · io 현황을 10분 0초 동안 못 읽음" {
			return errors.New("webhook 404")
		}
		return sent.send(ctx, text)
	}
	q, err := runqueue.Open(t.TempDir(), alertExec{notify})
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	j, err := q.Submit("a", "kim", scenarioPayload(t))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(sent.all()) == 1 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, []string{"작업 1 · 둘째"}, sent.all())
	require.Eventually(t, func() bool {
		log, _ := q.Log(j.ID)
		return strings.Contains(string(log), "알림 보내기 실패 · webhook 404")
	}, 5*time.Second, 10*time.Millisecond)
}

// blockExec는 시작했다고 알린 뒤 서버가 꺼질 때까지 기다린다.
type blockExec struct{ started chan struct{} }

func (b blockExec) Execute(ctx context.Context, _ *runqueue.Run) error {
	close(b.started)
	<-ctx.Done()
	return ctx.Err()
}
