package runserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pinRecord는 Grafana에 남은 annotation 하나다. end가 0이면 열린 핀이다.
type pinRecord struct {
	text       string
	tags       []string
	start, end time.Time
}

// rangeGrafana는 annotation을 id로 모으고 끝 시각·글 바꾸기를 반영한다.
type rangeGrafana struct {
	mu   sync.Mutex
	pins map[string]*pinRecord
	n    int
	// failCreates만큼 처음 Create를 실패시킨다.
	failCreates int
	// onUpdate가 있으면 Update 때 부른다.
	onUpdate func()
}

func (g *rangeGrafana) Create(_ context.Context, text string, tags []string, start, end time.Time) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failCreates > 0 {
		g.failCreates--
		return "", errors.New("grafana 503")
	}
	if g.pins == nil {
		g.pins = map[string]*pinRecord{}
	}
	g.n++
	id := fmt.Sprint(g.n)
	g.pins[id] = &pinRecord{text: text, tags: tags, start: start, end: end}
	return id, nil
}

func (g *rangeGrafana) Update(_ context.Context, id, text string, end time.Time) error {
	if g.onUpdate != nil {
		g.onUpdate()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	p, ok := g.pins[id]
	if !ok {
		return errors.New("grafana 404")
	}
	p.text, p.end = text, end
	return nil
}

// rounds는 회차 핀(pin:round)만 돌려준다.
func (g *rangeGrafana) rounds() []pinRecord {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []pinRecord
	for i := 1; i <= g.n; i++ {
		if p := g.pins[fmt.Sprint(i)]; p != nil && slices.Contains(p.tags, "pin:round") {
			out = append(out, *p)
		}
	}
	return out
}

// closedRounds는 회차 핀 n개가 모두 끝날 때까지 기다려 돌려준다. 큐는 작업 상태를 남긴 뒤에 핀을 끝낸다(Ended).
func closedRounds(t *testing.T, g *rangeGrafana, n int) []pinRecord {
	t.Helper()
	var pins []pinRecord
	require.Eventually(t, func() bool {
		pins = g.rounds()
		return len(pins) == n && !slices.ContainsFunc(pins, func(p pinRecord) bool { return p.end.IsZero() })
	}, 5*time.Second, 10*time.Millisecond, "회차 핀 %d개가 끝나지 않음", n)
	return pins
}

func newPinExecutor(o *jobOTA, f *jobFleet, g *rangeGrafana) *ScenarioExecutor {
	e := newExecutor(o, f)
	e.Deps.Grafana = g
	return e
}

func waitRegistered(t *testing.T, o *jobOTA) {
	t.Helper()
	require.Eventually(t, func() bool { n, _ := o.counts(); return n == 1 }, 5*time.Second, 10*time.Millisecond)
}

func TestJobPinText(t *testing.T) {
	j := runqueue.Job{ID: 7, Title: "기준 시험", Owner: "schedule", CreatedAt: time.Date(2026, 12, 19, 1, 2, 0, 0, time.UTC)}
	assert.Equal(t, "[POINT] 회차 · 작업 7 · 기준 시험 · schedule", jobPinText(j, false))
	assert.Equal(t, "[POINT] 회차 · 작업 7 · 기준 시험 · 20261219T0102Z-job7 · schedule", jobPinText(j, true))
	j.Title = " "
	assert.Equal(t, "[POINT] 회차 · 작업 7 · schedule", jobPinText(j, false), "빈 칸은 건너뛴다")
}

func TestJobPinOpensAtStartAndClosesWithResult(t *testing.T) {
	o, f, g := &jobOTA{}, &jobFleet{version: "1.0.0"}, &rangeGrafana{}
	q, err := runqueue.Open(t.TempDir(), newPinExecutor(o, f, g))
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	j, err := q.Submit("a", "kim", scenarioPayload(t))
	require.NoError(t, err)
	waitRegistered(t, o)
	started, _ := q.Job(j.ID)
	open := g.rounds()
	require.Len(t, open, 1)
	assert.Equal(t, "[POINT] 회차 · 작업 1 · a · kim", open[0].text)
	assert.Equal(t, []string{"loadtest-pin", "pin:round"}, open[0].tags)
	assert.True(t, open[0].start.Equal(started.StartedAt), "작업이 running이 된 시각에 연다")
	assert.True(t, open[0].end.IsZero(), "도는 동안은 열려 있다")
	_, err = q.File(j.ID, jobPinFile)
	assert.NoError(t, err, "핀 id를 작업 폴더에 남긴다")

	f.setVersion("1.1.0")
	waitJob(t, q, j.ID, runqueue.StatusDone)
	closed := closedRounds(t, g, 1)
	assert.Equal(t, "[POINT] 회차 · 작업 1 · a · kim · 끝 done", closed[0].text)
	assert.False(t, closed[0].end.Before(closed[0].start))
	log, err := q.Log(j.ID)
	require.NoError(t, err)
	assert.Contains(t, string(log), "회차 핀 끝 · done")
}

func TestJobPinCanceledAndFailed(t *testing.T) {
	o, f, g := &jobOTA{}, &jobFleet{version: "1.0.0"}, &rangeGrafana{}
	q, err := runqueue.Open(t.TempDir(), newPinExecutor(o, f, g))
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	j, err := q.Submit("a", "kim", scenarioPayload(t))
	require.NoError(t, err)
	waitRegistered(t, o)
	_, err = q.Cancel(j.ID)
	require.NoError(t, err)
	waitJob(t, q, j.ID, runqueue.StatusCanceled)

	// 자동 회차를 설정하지 않은 서버라 자동 회차 작업은 바로 실패한다.
	auto, err := json.Marshal(ScenarioJob{Scenario: oneModelScenario(), Auto: &AutoRound{SizeMB: 1}})
	require.NoError(t, err)
	j2, err := q.Submit("b", "schedule", auto)
	require.NoError(t, err)
	waitJob(t, q, j2.ID, runqueue.StatusFailed)

	pins := closedRounds(t, g, 2)
	assert.Equal(t, "[POINT] 회차 · 작업 1 · a · kim · 끝 canceled", pins[0].text)
	assert.Equal(t, "[POINT] 회차 · 작업 2 · b · "+RunID(j2)+" · schedule · 끝 failed", pins[1].text)
	assert.False(t, pins[1].end.IsZero())
}

func TestJobPinStaysOneAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	o, f, g := &jobOTA{}, &jobFleet{version: "1.0.0"}, &rangeGrafana{}
	q, err := runqueue.Open(dir, newPinExecutor(o, f, g))
	require.NoError(t, err)
	stop := runQueue(q)
	j, err := q.Submit("a", "kim", scenarioPayload(t))
	require.NoError(t, err)
	waitRegistered(t, o)
	stop()
	pins := g.rounds()
	require.Len(t, pins, 1)
	assert.True(t, pins[0].end.IsZero(), "서버가 꺼질 때는 이어 갈 것이라 끝내지 않는다")

	f.setVersion("1.1.0")
	q2, err := runqueue.Open(dir, newPinExecutor(o, f, g))
	require.NoError(t, err)
	stop2 := runQueue(q2)
	defer stop2()
	got := waitJob(t, q2, j.ID, runqueue.StatusDone)
	assert.Equal(t, 1, got.Resumes)

	pins = closedRounds(t, g, 1) // 다시 떠도 같은 핀을 이어 쓴다
	assert.True(t, pins[0].start.Equal(got.StartedAt))
	assert.Equal(t, "[POINT] 회차 · 작업 1 · a · kim · 끝 done", pins[0].text)
}

func TestJobPinFailureDoesNotStopJob(t *testing.T) {
	o, f := &jobOTA{}, &jobFleet{version: "1.0.0"}
	g := &rangeGrafana{failCreates: 1}
	q, err := runqueue.Open(t.TempDir(), newPinExecutor(o, f, g))
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	j, err := q.Submit("a", "kim", scenarioPayload(t))
	require.NoError(t, err)
	waitRegistered(t, o)
	assert.Empty(t, g.rounds())
	f.setVersion("1.1.0")
	got := waitJob(t, q, j.ID, runqueue.StatusDone)

	pins := closedRounds(t, g, 1) // 시작 때 못 만들었으면 끝날 때 한 번에 만든다
	assert.True(t, pins[0].start.Equal(got.StartedAt))
	assert.Equal(t, "[POINT] 회차 · 작업 1 · a · kim · 끝 done", pins[0].text)
	log, err := q.Log(j.ID)
	require.NoError(t, err)
	assert.Contains(t, string(log), "회차 핀 실패 · grafana 503")
}

func TestJobPinClosesAfterAutoRoundCleanup(t *testing.T) {
	rs, log, o := newRounds(t)
	f := roundJobFleet{jobFleet: &jobFleet{version: "1.0.0"}, log: log}
	rs.Fleet = f
	g := &rangeGrafana{}
	var atClose []string
	g.onUpdate = func() { atClose = log.snapshot() }
	e := &ScenarioExecutor{
		Deps: ScenarioDeps{OTA: o, Snapshot: f.Status, Grafana: g}, Reports: &Reporter{Fleet: f, Stats: o},
		Every: 10 * time.Millisecond, Rounds: rs,
	}
	q, err := runqueue.Open(t.TempDir(), e)
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	s := oneModelScenario()
	s.StartDelayMinutes = 0
	payload, err := json.Marshal(ScenarioJob{File: "a.scenario", Scenario: s, Auto: &AutoRound{SizeMB: 1}})
	require.NoError(t, err)
	j, err := q.Submit("a", "schedule", payload)
	require.NoError(t, err)
	campaign := "campaign P1-K6-A-1.0.1-" + RunID(j)
	require.Eventually(t, func() bool { return slices.Contains(log.snapshot(), campaign) }, 5*time.Second, 10*time.Millisecond)
	f.setVersion("1.0.1")
	got := waitJob(t, q, j.ID, runqueue.StatusDone)

	pins := closedRounds(t, g, 1)
	assert.Equal(t, "[POINT] 회차 · 작업 1 · a · "+RunID(j)+" · schedule · 끝 done", pins[0].text)
	assert.True(t, pins[0].start.Equal(got.StartedAt), "펌웨어 만들기·서명 전, 작업이 시작된 시각부터 덮는다")
	assert.Equal(t, log.snapshot(), atClose, "정리(Edge 캐시 확인)까지 끝난 뒤에 핀을 끝낸다")
}

func TestJobPinMatchesQueueStatusWhenCancelArrivesWhileClosing(t *testing.T) {
	o, f, g := &jobOTA{}, &jobFleet{version: "1.0.0"}, &rangeGrafana{}
	q, err := runqueue.Open(t.TempDir(), newPinExecutor(o, f, g))
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	var once sync.Once
	cancelErr := make(chan error, 1)
	// 정리까지 마치고 핀을 끝내는 사이에 중지를 누른다(첫 작업 ID는 1).
	g.onUpdate = func() { once.Do(func() { _, err := q.Cancel(1); cancelErr <- err }) }
	j, err := q.Submit("a", "kim", scenarioPayload(t))
	require.NoError(t, err)
	waitRegistered(t, o)
	f.setVersion("1.1.0")
	got := waitJob(t, q, j.ID, runqueue.StatusDone)
	assert.ErrorIs(t, <-cancelErr, runqueue.ErrFinished, "핀을 끝낼 때는 큐가 이미 상태를 남겼다")

	pins := closedRounds(t, g, 1)
	assert.Equal(t, "[POINT] 회차 · 작업 1 · a · kim · 끝 done", pins[0].text, "큐가 남긴 상태와 같다")
	assert.True(t, pins[0].end.Equal(got.EndedAt), "끝 시각은 큐가 남긴 끝 시각이다")
}
