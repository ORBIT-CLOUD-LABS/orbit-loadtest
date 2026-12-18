package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
)

// holdExecutor는 작업을 시작하면 started에 알리고 finish가 닫힐 때까지 돈다.
type holdExecutor struct {
	started chan int64
	finish  chan struct{}
}

func (e holdExecutor) Execute(ctx context.Context, run *runqueue.Run) error {
	e.started <- run.Job.ID
	select {
	case <-e.finish:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func runLockedQueue(t *testing.T, lock *fleet.ChangeLock) (*runqueue.Queue, holdExecutor) {
	t.Helper()
	exec := holdExecutor{started: make(chan int64, 1), finish: make(chan struct{})}
	q, err := runqueue.Open(t.TempDir(), exec)
	require.NoError(t, err)
	q.Gate = fleetGate(lock)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { q.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return q, exec
}

// 다른 쪽이 묶음을 바꾸는 동안 작업은 기다렸다가, 놓으면 시작한다.
func TestJobWaitsForFleetLock(t *testing.T) {
	lock := &fleet.ChangeLock{}
	release, err := lock.TryAcquire("API 차량 띄우기")
	require.NoError(t, err)
	q, exec := runLockedQueue(t, lock)

	_, err = q.Submit("LoadTest", "kim", []byte(`{}`))
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		log, err := q.Log(1)
		return err == nil && strings.Contains(string(log), "끝나기를 기다림 · "+fleet.ErrBusy.Error()+": API 차량 띄우기")
	}, 5*time.Second, 10*time.Millisecond)
	select {
	case <-exec.started:
		t.Fatal("묶음을 바꾸는 도중에 작업을 시작했다")
	case <-time.After(20 * time.Millisecond):
	}
	j, err := q.Job(1)
	require.NoError(t, err)
	assert.Equal(t, runqueue.StatusQueued, j.Status, "기다리는 동안은 돌고 있는 작업이 아니다")
	assert.True(t, j.StartedAt.IsZero(), "기다린 시간은 시작 시각·제한 시간에 들지 않는다")
	_, running := q.Running()
	assert.False(t, running)

	release()
	assert.Equal(t, int64(1), <-exec.started)
}

// 작업이 도는 동안에는 잠금을 잡고 있어 다른 쪽이 묶음을 바꾸지 못하고, 끝나면 놓는다.
func TestJobHoldsFleetLockWhileRunning(t *testing.T) {
	lock := &fleet.ChangeLock{}
	q, exec := runLockedQueue(t, lock)
	_, err := q.Submit("LoadTest", "kim", []byte(`{}`))
	require.NoError(t, err)
	<-exec.started

	_, err = lock.TryAcquire("API 차량 띄우기")
	require.ErrorIs(t, err, fleet.ErrBusy)
	assert.Contains(t, err.Error(), "작업 1(LoadTest)")

	close(exec.finish)
	require.Eventually(t, func() bool {
		release, err := lock.TryAcquire("API 차량 띄우기")
		if err == nil {
			release()
		}
		return err == nil
	}, 5*time.Second, 10*time.Millisecond, "작업이 끝나면 놓는다")
}

// 기다리는 동안 작업을 취소하면 시작하지 않고 취소로 끝난다.
func TestJobCanceledWhileWaitingForFleetLock(t *testing.T) {
	lock := &fleet.ChangeLock{}
	release, err := lock.TryAcquire("API 차량 띄우기")
	require.NoError(t, err)
	defer release()
	q, exec := runLockedQueue(t, lock)

	_, err = q.Submit("LoadTest", "kim", []byte(`{}`))
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		log, err := q.Log(1)
		return err == nil && strings.Contains(string(log), "끝나기를 기다림")
	}, 5*time.Second, 10*time.Millisecond)
	_, err = q.Cancel(1)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		j, err := q.Job(1)
		return err == nil && j.Status == runqueue.StatusCanceled
	}, 5*time.Second, 10*time.Millisecond)
	assert.Empty(t, exec.started)

	release()
	_, err = q.Submit("Next", "kim", []byte(`{}`))
	require.NoError(t, err)
	assert.Equal(t, int64(2), <-exec.started, "취소한 작업은 건너뛰고 다음 작업을 시작한다")
	close(exec.finish)
}
