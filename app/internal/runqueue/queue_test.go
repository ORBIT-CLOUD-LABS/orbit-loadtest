package runqueue

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeExec는 작업마다 started로 알리고, release에 값이 오거나 ctx가 끝날 때까지 기다린다.
type fakeExec struct {
	started chan *Run
	release chan error
	// onStart가 있으면 시작하자마자 부른다(상태 남기기 등).
	onStart func(*Run)
}

func newFakeExec() *fakeExec {
	return &fakeExec{started: make(chan *Run, 10), release: make(chan error, 10)}
}

func (f *fakeExec) Execute(ctx context.Context, run *Run) error {
	if f.onStart != nil {
		f.onStart(run)
	}
	f.started <- run
	select {
	case err := <-f.release:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func waitRun(t *testing.T, f *fakeExec) *Run {
	t.Helper()
	select {
	case r := <-f.started:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("작업이 시작되지 않음")
		return nil
	}
}

func waitStatus(t *testing.T, q *Queue, id int64, want Status) Job {
	t.Helper()
	var j Job
	require.Eventually(t, func() bool {
		var err error
		j, err = q.Job(id)
		return err == nil && j.Status == want
	}, 5*time.Second, 10*time.Millisecond)
	return j
}

// start는 큐를 돌리고, 끝낼 때 Run이 돌아올 때까지 기다리는 함수를 준다.
func start(q *Queue) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { q.Run(ctx); close(done) }()
	return func() { cancel(); <-done }
}

func TestQueueRunsOneAtATimeInOrder(t *testing.T) {
	f := newFakeExec()
	q, err := Open(t.TempDir(), f)
	require.NoError(t, err)
	stop := start(q)
	defer stop()

	a, err := q.Submit("a", "kim", json.RawMessage(`{}`))
	require.NoError(t, err)
	b, err := q.Submit("b", "lee", json.RawMessage(`{}`))
	require.NoError(t, err)

	r := waitRun(t, f)
	assert.Equal(t, a.ID, r.Job.ID)
	assert.False(t, r.Resumed)
	run, ok := q.Running()
	require.True(t, ok)
	assert.Equal(t, a.ID, run.ID)
	jb, _ := q.Job(b.ID)
	assert.Equal(t, StatusQueued, jb.Status, "앞 작업이 도는 동안 기다린다")
	select {
	case <-f.started:
		t.Fatal("두 작업이 함께 돌면 안 된다")
	case <-time.After(50 * time.Millisecond):
	}

	f.release <- nil
	waitStatus(t, q, a.ID, StatusDone)
	r = waitRun(t, f)
	assert.Equal(t, b.ID, r.Job.ID)
	f.release <- errors.New("boom")
	jb = waitStatus(t, q, b.ID, StatusFailed)
	assert.Equal(t, "boom", jb.Error)
	assert.False(t, jb.EndedAt.IsZero())
}

func TestQueueCancelQueuedNeverRuns(t *testing.T) {
	f := newFakeExec()
	q, err := Open(t.TempDir(), f)
	require.NoError(t, err)
	stop := start(q)
	defer stop()

	a, _ := q.Submit("a", "kim", nil)
	b, _ := q.Submit("b", "kim", nil)
	waitRun(t, f)
	j, err := q.Cancel(b.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusCanceled, j.Status)

	f.release <- nil
	waitStatus(t, q, a.ID, StatusDone)
	select {
	case r := <-f.started:
		t.Fatalf("취소한 작업 %d가 돌았다", r.Job.ID)
	case <-time.After(50 * time.Millisecond):
	}
	_, err = q.Cancel(b.ID)
	assert.ErrorIs(t, err, ErrFinished)
	_, err = q.Cancel(99)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestQueueCancelRunningSignalsExecutor(t *testing.T) {
	var cause error
	f := newFakeExec()
	q, err := Open(t.TempDir(), &causeExec{fakeExec: f, cause: &cause})
	require.NoError(t, err)
	stop := start(q)
	defer stop()

	a, _ := q.Submit("a", "kim", nil)
	waitRun(t, f)
	_, err = q.Cancel(a.ID)
	require.NoError(t, err)
	waitStatus(t, q, a.ID, StatusCanceled)
	assert.ErrorIs(t, cause, ErrCanceled)
}

// causeExec는 끝날 때 ctx의 취소 이유를 남긴다.
type causeExec struct {
	*fakeExec
	cause *error
}

func (c *causeExec) Execute(ctx context.Context, run *Run) error {
	err := c.fakeExec.Execute(ctx, run)
	*c.cause = context.Cause(ctx)
	return err
}

func TestQueueResumesRunningJobAfterRestart(t *testing.T) {
	dir := t.TempDir()
	f := newFakeExec()
	f.onStart = func(r *Run) {
		if !r.Resumed {
			require.NoError(t, r.SaveState(map[string]int{"phase": 2}))
			r.Logf("2단계 진행 중")
		}
	}
	q, err := Open(dir, f)
	require.NoError(t, err)
	stop := start(q)
	a, _ := q.Submit("a", "kim", json.RawMessage(`{"x":1}`))
	b, _ := q.Submit("b", "kim", nil)
	waitRun(t, f)
	// 서버가 꺼진다: 돌던 작업은 running으로 남는다.
	stop()
	ja, _ := q.Job(a.ID)
	assert.Equal(t, StatusRunning, ja.Status)

	f2 := newFakeExec()
	q2, err := Open(dir, f2)
	require.NoError(t, err)
	stop2 := start(q2)
	defer stop2()

	r := waitRun(t, f2)
	assert.Equal(t, a.ID, r.Job.ID, "돌던 작업부터 이어 간다")
	assert.True(t, r.Resumed)
	assert.JSONEq(t, `{"x":1}`, string(r.Job.Payload))
	var st map[string]int
	ok, err := r.LoadState(&st)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, 2, st["phase"])

	f2.release <- nil
	ja = waitStatus(t, q2, a.ID, StatusDone)
	assert.Equal(t, 1, ja.Resumes)
	r = waitRun(t, f2)
	assert.Equal(t, b.ID, r.Job.ID, "대기 작업도 다시 뜬 뒤 이어서 돈다")
	f2.release <- nil
	waitStatus(t, q2, b.ID, StatusDone)

	c, err := q2.Submit("c", "kim", nil)
	require.NoError(t, err)
	assert.Equal(t, b.ID+1, c.ID, "작업 ID는 다시 떠도 이어서 붙는다")

	log, err := q2.Log(a.ID)
	require.NoError(t, err)
	assert.Contains(t, string(log), "2단계 진행 중")
	assert.Contains(t, string(log), "서버 종료")
	assert.Contains(t, string(log), "이어 감")
}

func TestQueuePanicBecomesFailure(t *testing.T) {
	q, err := Open(t.TempDir(), panicExec{})
	require.NoError(t, err)
	stop := start(q)
	defer stop()
	a, _ := q.Submit("a", "kim", nil)
	j := waitStatus(t, q, a.ID, StatusFailed)
	assert.Contains(t, j.Error, "panic")
}

type panicExec struct{}

func (panicExec) Execute(context.Context, *Run) error { panic("oops") }

func TestQueueFiles(t *testing.T) {
	f := newFakeExec()
	f.onStart = func(r *Run) {
		_, err := r.ReadFile("report.md")
		require.ErrorIs(t, err, fs.ErrNotExist)
		require.NoError(t, r.WriteFile("report.md", []byte("# 결과")))
		b, err := r.ReadFile("report.md")
		require.NoError(t, err)
		require.Equal(t, "# 결과", string(b))
		_, err = r.ReadFile("job.json")
		require.Error(t, err, "작업 정보는 Run으로 읽지 않는다")
	}
	q, err := Open(t.TempDir(), f)
	require.NoError(t, err)
	stop := start(q)
	defer stop()
	a, _ := q.Submit("a", "kim", nil)
	waitRun(t, f)

	b, err := q.File(a.ID, "report.md")
	require.NoError(t, err)
	assert.Equal(t, "# 결과", string(b))
	_, err = q.File(a.ID, "report.csv")
	assert.ErrorIs(t, err, ErrNotFound)
	_, err = q.State(a.ID)
	assert.ErrorIs(t, err, ErrNotFound)
	for _, bad := range []string{"../job.json", "job.json", ".hidden", "", "/report.md", "첨부/", "첨부/.png", "a/b/c.png", "./report.md"} {
		_, err = q.File(a.ID, bad)
		assert.Error(t, err, bad)
	}
	assert.ErrorContains(t, q.WriteFile(a.ID, "report.md", []byte("x")), "끝나지 않았습니다", "돌고 있는 작업은 Run이 쓴다")
	f.release <- nil

	waitStatus(t, q, a.ID, StatusDone)
	require.NoError(t, q.WriteFile(a.ID, "report.md", []byte("# 다시 만든 결과")))
	b, err = q.File(a.ID, "report.md")
	require.NoError(t, err)
	assert.Equal(t, "# 다시 만든 결과", string(b))
	require.NoError(t, q.WriteFile(a.ID, "첨부/사진.png", []byte("png")), "하위 폴더 한 단계는 만든다")
	b, err = q.File(a.ID, "첨부/사진.png")
	require.NoError(t, err)
	assert.Equal(t, "png", string(b))
	assert.Error(t, q.WriteFile(a.ID, "job.json", nil))
	assert.ErrorIs(t, q.WriteFile(99, "report.md", nil), ErrNotFound)
}

func TestQueueFilesAreGroupReadable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("유닉스 권한")
	}
	dir := t.TempDir()
	f := newFakeExec()
	f.onStart = func(r *Run) {
		require.NoError(t, r.WriteFile("verdict.md", []byte("# 판정")))
		require.NoError(t, r.WriteFile("첨부/a.png", []byte("png")))
		r.Logf("시작")
	}
	q, err := Open(dir, f)
	require.NoError(t, err)
	stop := start(q)
	defer stop()
	a, _ := q.Submit("a", "kim", nil)
	waitRun(t, f)

	// 분석 계정은 실행 서버 그룹으로 보고서를 읽기만 한다
	for _, name := range []string{"verdict.md", jobFile, logFile, "첨부", "첨부/a.png"} {
		st, err := os.Stat(filepath.Join(dir, strconv.FormatInt(a.ID, 10), name))
		require.NoError(t, err, name)
		assert.NotZero(t, st.Mode().Perm()&0o040, "%s: 그룹 읽기", name)
		assert.Zero(t, st.Mode().Perm()&0o022, "%s: 그룹·다른 계정 쓰기 없음", name)
	}
	f.release <- nil
}

func TestQueueOutcome(t *testing.T) {
	running := context.Background()
	canceled, cancel := context.WithCancelCause(running)
	cancel(ErrCanceled)
	stopping, stop := context.WithCancel(running)
	stop()
	boom := errors.New("boom")

	for _, c := range []struct {
		name   string
		ctx    context.Context
		err    error
		status Status
		ended  bool
	}{
		{"성공", running, nil, StatusDone, true},
		{"실패", running, boom, StatusFailed, true},
		{"취소", canceled, context.Canceled, StatusCanceled, true},
		{"취소 뒤 성공으로 돌아와도 취소", canceled, nil, StatusCanceled, true},
		{"서버 종료로 끊기면 이어 감", stopping, context.Canceled, StatusRunning, false},
		{"서버 종료 중 다른 에러는 실패로 끝냄", stopping, boom, StatusFailed, true},
		{"서버 종료 중 성공은 끝냄", stopping, nil, StatusDone, true},
	} {
		status, ended := outcome(c.ctx, c.err)
		assert.Equal(t, c.status, status, c.name)
		assert.Equal(t, c.ended, ended, c.name)
	}
}

// enderExec는 큐가 알린 끝난 작업을 모은다.
type enderExec struct {
	*fakeExec
	ended chan Job
}

func (e enderExec) Ended(run *Run) { e.ended <- run.Job }

func TestQueueTellsEnderFinalStatus(t *testing.T) {
	dir := t.TempDir()
	e := enderExec{fakeExec: newFakeExec(), ended: make(chan Job, 10)}
	q, err := Open(dir, e)
	require.NoError(t, err)
	stop := start(q)
	a, _ := q.Submit("a", "kim", nil)
	waitRun(t, e.fakeExec)
	// 서버가 꺼져 이어 갈 작업에는 알리지 않는다.
	stop()
	assert.Empty(t, e.ended)

	e2 := enderExec{fakeExec: newFakeExec(), ended: make(chan Job, 10)}
	q2, err := Open(dir, e2)
	require.NoError(t, err)
	stop2 := start(q2)
	defer stop2()
	waitRun(t, e2.fakeExec)
	_, err = q2.Cancel(a.ID)
	require.NoError(t, err)
	got := <-e2.ended
	assert.Equal(t, a.ID, got.ID)
	assert.Equal(t, StatusCanceled, got.Status, "큐가 정해 남긴 상태를 넘긴다")
	assert.False(t, got.EndedAt.IsZero())
	_, err = q2.Cancel(a.ID)
	assert.ErrorIs(t, err, ErrFinished, "알릴 때는 이미 끝난 작업이다")

	b, _ := q2.Submit("b", "kim", nil)
	waitRun(t, e2.fakeExec)
	e2.release <- errors.New("boom")
	got = <-e2.ended
	assert.Equal(t, b.ID, got.ID)
	assert.Equal(t, StatusFailed, got.Status)
}
