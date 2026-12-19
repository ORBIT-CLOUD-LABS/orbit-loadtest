// Package runqueue는 io 실행 서버의 작업 큐다. 작업은 한 번에 하나만 돌고, 나머지는 넣은 순서대로 기다린다.
// 작업마다 디스크 폴더(<dir>/<작업 ID>/)에 작업 정보·실행 상태·로그·보고서를 남겨,
// 서버가 다시 떠도 돌던 작업을 이어 간다. 작업 내용은 Executor가 정하고, 큐는 순서와 기록만 맡는다.
package runqueue

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Status는 작업 상태다.
type Status string

const (
	StatusQueued   Status = "queued"
	StatusRunning  Status = "running"
	StatusDone     Status = "done"
	StatusFailed   Status = "failed"
	StatusCanceled Status = "canceled"
)

// Job은 큐에 넣은 작업 하나다.
type Job struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	// Owner는 작업을 넣은 사람이다.
	Owner string `json:"owner"`
	// Payload는 Executor가 읽는 작업 내용이다.
	Payload   json.RawMessage `json:"payload"`
	Status    Status          `json:"status"`
	CreatedAt time.Time       `json:"createdAt"`
	StartedAt time.Time       `json:"startedAt,omitzero"`
	EndedAt   time.Time       `json:"endedAt,omitzero"`
	// Resumes는 서버가 다시 떠 이 작업을 이어 간 횟수다.
	Resumes int    `json:"resumes,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Finished면 더 바뀌지 않는 상태다.
func (j Job) Finished() bool {
	return j.Status == StatusDone || j.Status == StatusFailed || j.Status == StatusCanceled
}

// Executor는 작업 하나를 끝까지 돌린다.
type Executor interface {
	// Execute는 run의 작업을 끝까지 돌린다. run.Resumed면 앞서 돌다 멈춘 작업이라 run.LoadState로 이어 간다.
	// ctx가 ErrCanceled로 끝나면 작업을 정리(취소)하고 돌아온다. 다른 이유(서버 종료)로 끝나면
	// 정리하지 않고 상태만 남긴 채 ctx.Err()를 돌려준다. 다음에 서버가 뜨면 이어 간다.
	Execute(ctx context.Context, run *Run) error
}

// Ender는 작업이 끝난 뒤 큐가 정해 남긴 끝 상태(run.Job.Status, EndedAt)를 받는 Executor다. 고를 수 있다.
// 큐는 상태를 남긴 뒤, 다음 작업을 시작하기 전에 부른다. 서버 종료로 끊겨 다시 뜨면 이어 갈 작업에는 부르지 않는다.
// 끝난 결과를 바깥에 남기는 데(Grafana 핀 등) 쓴다. 이때는 이미 끝난 작업이라 Cancel은 ErrFinished다.
type Ender interface {
	Ended(run *Run)
}

// Gate는 작업을 시작(running)하기 전에 잡는 것이다(실행 서버의 io 차량 묶음 잠금). 잡을 때까지 작업은
// queued로 남아 시작 시각·제한 시간이 기다린 시간을 세지 않는다. 다른 쪽이 잡고 있어 기다리면 logf로 작업
// 로그에 남긴다. ctx가 끝났을 때만 오류다. 돌려준 release는 작업이 끝나면 부른다.
type Gate func(ctx context.Context, j Job, logf func(format string, a ...any)) (release func(), err error)

var (
	// ErrCanceled는 사람이 작업을 취소했을 때 Execute의 ctx에 실리는 이유(context.Cause)다.
	ErrCanceled = errors.New("작업을 취소했습니다")
	// ErrNotFound는 없는 작업이다.
	ErrNotFound = errors.New("없는 작업입니다")
	// ErrFinished는 이미 끝난 작업을 취소하려 할 때다.
	ErrFinished = errors.New("이미 끝난 작업입니다")
)

// Run은 Execute에 넘기는 작업 하나의 실행 공간이다. 실행 상태·로그·파일을 작업 폴더에 남긴다.
type Run struct {
	Job Job
	// Resumed면 서버가 다시 떠 이어 가는 작업이다.
	Resumed bool
	store   store
	now     func() time.Time
}

// LoadState는 SaveState로 남긴 실행 상태를 v에 읽는다. 남긴 것이 없으면 거짓이다.
func (r *Run) LoadState(v any) (bool, error) {
	b, err := r.store.readFile(r.Job.ID, stateFile)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

// SaveState는 다시 떴을 때 이어 갈 실행 상태를 남긴다. API로도 읽는다.
func (r *Run) SaveState(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return r.store.writeFile(r.Job.ID, stateFile, b)
}

// Log는 at 시각으로 작업 로그에 한 줄을 남긴다.
func (r *Run) Log(at time.Time, text string) {
	_ = r.store.appendLog(r.Job.ID, at, text)
}

// Logf는 지금 시각으로 작업 로그에 한 줄을 남긴다.
func (r *Run) Logf(format string, a ...any) {
	r.Log(r.now(), fmt.Sprintf(format, a...))
}

// WriteFile은 보고서 같은 결과 파일을 작업 폴더에 남긴다. Queue.File로 읽는다.
func (r *Run) WriteFile(name string, data []byte) error {
	if err := checkName(name); err != nil {
		return err
	}
	return r.store.writeFile(r.Job.ID, name, data)
}

// ReadFile은 WriteFile로 남긴 파일을 읽는다. 서버가 다시 떠 이어 갈 때 앞서 남긴 것을 다시 쓰는 데 쓴다.
// 없으면 fs.ErrNotExist다.
func (r *Run) ReadFile(name string) ([]byte, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	return r.store.readFile(r.Job.ID, name)
}

// Queue는 작업을 하나씩 돌리는 큐다. Run을 한 곳에서만 부른다.
type Queue struct {
	// Gate는 Run 전에 채운다. nil이면 작업을 바로 시작한다.
	Gate Gate

	store store
	exec  Executor
	now   func() time.Time

	mu     sync.Mutex
	jobs   []Job // ID 순
	nextID int64
	// running은 지금 Execute 중인 작업 ID다. 없으면 0이다.
	running int64
	cancel  context.CancelCauseFunc
	wake    chan struct{}
}

// Open은 dir에 남은 작업을 읽어 큐를 만든다. 돌던 작업(running)은 Run이 맨 먼저 이어 간다.
func Open(dir string, exec Executor) (*Queue, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	s := store{dir: dir}
	jobs, err := s.loadJobs()
	if err != nil {
		return nil, err
	}
	slices.SortFunc(jobs, func(a, b Job) int { return cmp.Compare(a.ID, b.ID) })
	q := &Queue{store: s, exec: exec, now: time.Now, jobs: jobs, nextID: 1, wake: make(chan struct{}, 1)}
	if n := len(jobs); n > 0 {
		q.nextID = jobs[n-1].ID + 1
	}
	return q, nil
}

// Submit은 작업을 큐 끝에 넣는다.
func (q *Queue) Submit(title, owner string, payload json.RawMessage) (Job, error) {
	q.mu.Lock()
	j := Job{ID: q.nextID, Title: title, Owner: owner, Payload: payload, Status: StatusQueued, CreatedAt: q.now()}
	if err := q.store.saveJob(j); err != nil {
		q.mu.Unlock()
		return Job{}, err
	}
	q.nextID++
	q.jobs = append(q.jobs, j)
	q.mu.Unlock()
	q.log(j.ID, "큐에 넣음 · %s · %s", title, owner)
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return j, nil
}

// Jobs는 모든 작업을 넣은 순서로 돌려준다.
func (q *Queue) Jobs() []Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Clone(q.jobs)
}

// Job은 작업 하나다.
func (q *Queue) Job(id int64) (Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	i := q.index(id)
	if i < 0 {
		return Job{}, ErrNotFound
	}
	return q.jobs[i], nil
}

// Running은 지금 돌고 있는 작업이다.
func (q *Queue) Running() (Job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if i := q.index(q.running); i >= 0 {
		return q.jobs[i], true
	}
	return Job{}, false
}

// Cancel은 기다리는 작업을 빼거나, 돌고 있는 작업에 취소를 알린다.
// 돌고 있는 작업은 Executor가 정리를 마친 뒤 canceled가 된다.
func (q *Queue) Cancel(id int64) (Job, error) {
	q.mu.Lock()
	i := q.index(id)
	if i < 0 {
		q.mu.Unlock()
		return Job{}, ErrNotFound
	}
	j := q.jobs[i]
	switch {
	case j.Finished():
		q.mu.Unlock()
		return j, ErrFinished
	case id == q.running:
		q.cancel(ErrCanceled)
		q.mu.Unlock()
		q.log(id, "취소 요청")
		return j, nil
	}
	j.Status, j.EndedAt = StatusCanceled, q.now()
	err := q.update(j)
	q.mu.Unlock()
	if err == nil {
		q.log(id, "대기 중 취소")
	}
	return j, err
}

// Log는 작업 로그 전체다.
func (q *Queue) Log(id int64) ([]byte, error) {
	return q.File(id, logFile)
}

// State는 작업의 마지막 실행 상태(JSON)다. 아직 없으면 ErrNotFound다.
func (q *Queue) State(id int64) (json.RawMessage, error) {
	return q.File(id, stateFile)
}

// File은 작업 폴더의 파일(로그, 실행 상태, 보고서)이다. 없으면 ErrNotFound다.
func (q *Queue) File(id int64, name string) ([]byte, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	if _, err := q.Job(id); err != nil {
		return nil, err
	}
	b, err := q.store.readFile(id, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return b, err
}

// WriteFile은 끝난 작업의 결과 파일(보고서)을 다시 쓴다. 돌고 있는 작업은 Run.WriteFile로 쓴다.
func (q *Queue) WriteFile(id int64, name string, data []byte) error {
	if err := checkName(name); err != nil {
		return err
	}
	j, err := q.Job(id)
	if err != nil {
		return err
	}
	if !j.Finished() {
		return fmt.Errorf("작업 %d은 아직 끝나지 않았습니다", id)
	}
	return q.store.writeFile(id, name, data)
}

// checkName은 작업 폴더 밖이나 작업 정보(job.json)를 가리키지 않는 파일 이름인지 본다. 하위 폴더는 한
// 단계(첨부/사진.png)까지 받는다. 이름은 /로 나눈다.
func checkName(name string) error {
	bad := fmt.Errorf("쓸 수 없는 파일 이름입니다: %q", name)
	parts := strings.Split(name, "/")
	if len(parts) > 2 || name == jobFile {
		return bad
	}
	for _, p := range parts {
		if p == "" || p != filepath.Base(p) || strings.HasPrefix(p, ".") {
			return bad
		}
	}
	return nil
}

// Run은 ctx가 끝날 때까지 작업을 하나씩 돌린다. 서버가 다시 뜨면 돌던 작업부터 이어 간다.
// ctx가 끝나면 돌던 작업은 running으로 남기고 돌아온다.
func (q *Queue) Run(ctx context.Context) {
	for ctx.Err() == nil {
		j, ok := q.peek()
		if !ok {
			select {
			case <-ctx.Done():
			case <-q.wake:
			}
			continue
		}
		release, err := q.hold(ctx, j)
		if err != nil {
			continue // ctx가 끝났다
		}
		// 기다리는 동안 그 작업이 취소됐으면 놓고 다시 고른다(잡은 쪽 설명이 그 작업이므로).
		if cur, ok := q.peek(); !ok || cur.ID != j.ID {
			release()
			continue
		}
		if jctx, picked, resumed, ok := q.next(ctx); ok {
			q.execute(jctx, picked, resumed)
		}
		release()
	}
}

// hold는 j를 시작하기 전에 Gate를 잡는다.
func (q *Queue) hold(ctx context.Context, j Job) (func(), error) {
	if q.Gate == nil {
		return func() {}, nil
	}
	return q.Gate(ctx, j, func(format string, a ...any) { q.log(j.ID, format, a...) })
}

// pick은 이어 갈 작업(running)을, 없으면 가장 먼저 넣은 대기 작업의 자리다. 없으면 -1이다. q.mu를 잡은 채 부른다.
func (q *Queue) pick() int {
	if i := slices.IndexFunc(q.jobs, func(j Job) bool { return j.Status == StatusRunning }); i >= 0 {
		return i
	}
	return slices.IndexFunc(q.jobs, func(j Job) bool { return j.Status == StatusQueued })
}

// peek은 다음에 돌릴 작업이다. 상태는 바꾸지 않는다.
func (q *Queue) peek() (Job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if i := q.pick(); i >= 0 {
		return q.jobs[i], true
	}
	return Job{}, false
}

// next는 이어 갈 작업(running)을, 없으면 가장 먼저 넣은 대기 작업을 running으로 바꾸고
// 취소할 수 있는 ctx와 함께 돌려준다. 고르는 것과 running 표시를 한 번에 해, 그 사이에 온 Cancel이
// 대기 작업으로 잘못 처리되지 않게 한다.
func (q *Queue) next(ctx context.Context) (context.Context, Job, bool, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for {
		pick := q.pick()
		if pick < 0 {
			return nil, Job{}, false, false
		}
		j := q.jobs[pick]
		resumed := j.Status == StatusRunning
		if resumed {
			j.Resumes++
		} else {
			j.Status, j.StartedAt = StatusRunning, q.now()
		}
		if err := q.update(j); err != nil {
			// 디스크에 못 쓰면 돌려도 이어 갈 수 없다. 이 실행에서는 실패로 두고 다음 작업을 고른다.
			j.Status, j.Error, j.EndedAt = StatusFailed, "작업 상태 저장 실패: "+err.Error(), q.now()
			q.jobs[pick] = j
			continue
		}
		jctx, cancel := context.WithCancelCause(ctx)
		q.running, q.cancel = j.ID, cancel
		return jctx, j, resumed, true
	}
}

func (q *Queue) execute(jctx context.Context, j Job, resumed bool) {
	if resumed {
		q.log(j.ID, "서버가 다시 떠 이어 감 (%d번째)", j.Resumes)
	} else {
		q.log(j.ID, "시작")
	}

	run := &Run{Job: j, Resumed: resumed, store: q.store, now: q.now}
	err := q.safeExecute(jctx, run)
	if j, ended := q.finish(jctx, j.ID, err); ended {
		run.Job = j
		q.safeEnded(run)
	}
}

// finish는 Execute가 돌아온 작업의 상태를 정해 남기고, 끝났으면 남긴 작업을 돌려준다. 상태는 q.mu 안에서
// 정해, 그사이 온 Cancel(running일 때만 취소를 알림)이 정한 상태에 빠짐없이 들어가거나 ErrFinished가 되게 한다.
func (q *Queue) finish(jctx context.Context, id int64, err error) (Job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	status, ended := outcome(jctx, err)
	q.cancel(nil)
	q.running, q.cancel = 0, nil
	if !ended {
		q.log(id, "서버 종료 · 다시 뜨면 이어 감")
		return Job{}, false
	}
	j := q.jobs[q.index(id)]
	j.Status, j.EndedAt = status, q.now()
	if err != nil {
		j.Error = err.Error()
	}
	if uerr := q.update(j); uerr != nil {
		q.log(j.ID, "작업 상태 저장 실패: %v", uerr)
	}
	q.log(j.ID, "끝 · %s%s", j.Status, errText(err))
	return j, true
}

// safeEnded는 Executor가 Ender면 큐가 정한 끝 상태를 알린다. Execute처럼 panic해도 서버가 죽지 않게 한다.
func (q *Queue) safeEnded(run *Run) {
	e, ok := q.exec.(Ender)
	if !ok {
		return
	}
	defer func() {
		if p := recover(); p != nil {
			q.log(run.Job.ID, "끝 알림 중 panic: %v", p)
		}
	}()
	e.Ended(run)
}

// outcome은 Execute가 err를 돌려준 작업이 끝나는 상태다. ctx는 Execute가 받은 것이다. 서버 종료로 끊긴
// 작업(ctx 에러로 돌아옴)은 다시 뜨면 이어 가므로 ended가 거짓이다. 그 밖의 에러나 성공은 종료 중이어도 끝낸다.
func outcome(ctx context.Context, err error) (status Status, ended bool) {
	switch {
	case errors.Is(context.Cause(ctx), ErrCanceled):
		return StatusCanceled, true
	case ctx.Err() != nil && errors.Is(err, ctx.Err()):
		return StatusRunning, false
	case err != nil:
		return StatusFailed, true
	}
	return StatusDone, true
}

// safeExecute는 Executor가 panic해도 서버가 죽지 않게 실패로 바꾼다.
// 그대로 죽으면 다시 뜰 때 같은 작업을 이어 가다 또 죽는다.
func (q *Queue) safeExecute(ctx context.Context, run *Run) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("실행 중 panic: %v", p)
		}
	}()
	return q.exec.Execute(ctx, run)
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return " · " + err.Error()
}

func (q *Queue) index(id int64) int {
	return slices.IndexFunc(q.jobs, func(j Job) bool { return j.ID == id })
}

// update는 j를 디스크와 목록에 반영한다. q.mu를 잡은 채 부른다.
func (q *Queue) update(j Job) error {
	if err := q.store.saveJob(j); err != nil {
		return err
	}
	q.jobs[q.index(j.ID)] = j
	return nil
}

// log는 작업 로그에 한 줄을 붙인다. 파일만 쓰므로 q.mu를 잡았든 아니든 부를 수 있다.
func (q *Queue) log(id int64, format string, a ...any) {
	_ = q.store.appendLog(id, q.now(), fmt.Sprintf(format, a...))
}
