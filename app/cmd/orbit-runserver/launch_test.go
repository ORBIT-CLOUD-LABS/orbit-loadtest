package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleetswitch"
)

// stepFleet은 띄우기를 붙잡아 두고 steps에서 받은 진행을 차례로 알린다. steps가 닫히면 setupErr로 끝난다.
type stepFleet struct {
	prepareErr error
	setupErr   error
	steps      chan fleet.Progress
	done       chan struct{}
}

func newStepFleet() *stepFleet {
	return &stepFleet{steps: make(chan fleet.Progress), done: make(chan struct{})}
}

func (f *stepFleet) Prepare(_ context.Context, spec fleet.Spec) (fleet.Prepared, error) {
	if f.prepareErr != nil {
		return fleet.Prepared{}, f.prepareErr
	}
	return fleet.Prepared{Batch: "1218-1-" + spec.Title, Vehicles: make([]fleet.Vehicle, spec.Count)}, nil
}

func (f *stepFleet) Launch(ctx context.Context, _ fleet.Prepared, _ fleet.Spec, _ string, onProgress func(fleet.Progress)) error {
	defer close(f.done)
	for {
		select {
		case pr, ok := <-f.steps:
			if !ok {
				return f.setupErr
			}
			onProgress(pr)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func newLauncher(t *testing.T, f *stepFleet) *fleetLauncher {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return &fleetLauncher{ctx: ctx, fleet: f, lock: &fleet.ChangeLock{}}
}

// locked는 l의 묶음 잠금을 다른 쪽이 잡을 수 없는지다.
func locked(l *fleetLauncher) bool {
	release, err := l.lock.TryAcquire("시험")
	if err != nil {
		return true
	}
	release()
	return false
}

func startAsync(l *fleetLauncher, ctx context.Context) (chan fleet.Progress, chan error) {
	got, errs := make(chan fleet.Progress, 1), make(chan error, 1)
	go func() {
		pr, err := l.Start(ctx, fleet.Spec{Title: "LoadTest", Count: 3})
		got <- pr
		errs <- err
	}()
	return got, errs
}

// 첫 진행까지만 기다려 돌려주고, 끝날 때까지 다른 띄우기를 받지 않는다.
func TestFleetLauncherReturnsFirstProgress(t *testing.T) {
	f := newStepFleet()
	l := newLauncher(t, f)
	got, errs := startAsync(l, context.Background())
	f.steps <- fleet.Progress{Batch: "1218-1-LoadTest", Total: 3, Started: 1}
	require.NoError(t, <-errs)
	assert.Equal(t, 1, (<-got).Started)
	assert.True(t, locked(l), "첫 차량 뒤에도 끝날 때까지 진행 중")

	_, err := l.Start(context.Background(), fleet.Spec{Title: "Other", Count: 1})
	require.ErrorIs(t, err, fleet.ErrBusy, "띄우는 동안 다른 띄우기는 거절")

	f.steps <- fleet.Progress{Batch: "1218-1-LoadTest", Total: 3, Started: 3, Done: true}
	close(f.steps)
	<-f.done
	require.Eventually(t, func() bool { return !locked(l) }, 5*time.Second, 10*time.Millisecond, "끝나면 다시 받는다")
}

// 첫 차량 전에 준비가 실패하면 그 오류를 돌려주고 다음 띄우기를 받는다.
func TestFleetLauncherSetupError(t *testing.T) {
	f := newStepFleet()
	f.setupErr = errors.New("이미지·네트워크 준비: pull 실패")
	l := newLauncher(t, f)
	close(f.steps)
	_, err := l.Start(context.Background(), fleet.Spec{Title: "LoadTest", Count: 3})
	require.ErrorContains(t, err, "pull 실패")
	require.Eventually(t, func() bool { return !locked(l) }, 5*time.Second, 10*time.Millisecond)
}

func TestFleetLauncherPrepareError(t *testing.T) {
	f := newStepFleet()
	f.prepareErr = errors.New("현황 읽기 실패")
	l := newLauncher(t, f)
	_, err := l.Start(context.Background(), fleet.Spec{Title: "LoadTest", Count: 3})
	require.ErrorContains(t, err, "현황 읽기 실패")
	assert.False(t, locked(l), "준비 실패는 붙잡지 않는다")
}

// 요청이 먼저 끝나도 띄우기는 실행 서버 수명 동안 이어 간다.
func TestFleetLauncherOutlivesRequest(t *testing.T) {
	f := newStepFleet()
	l := newLauncher(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	got, errs := startAsync(l, ctx)
	cancel()
	require.NoError(t, <-errs)
	assert.Equal(t, fleet.Progress{Batch: "1218-1-LoadTest", Total: 3}, <-got)

	f.steps <- fleet.Progress{Batch: "1218-1-LoadTest", Total: 3, Started: 3, Done: true}
	close(f.steps)
	<-f.done
}

// API 띄우기가 끝날 때까지 일정의 묶음 전환과 시나리오 작업 시작이 같은 잠금으로 막힌다.
func TestLaunchHoldsFleetLockAgainstSwitchAndJobs(t *testing.T) {
	f := newStepFleet()
	l := newLauncher(t, f)
	_, errs := startAsync(l, context.Background())
	f.steps <- fleet.Progress{Batch: "1218-1-LoadTest", Total: 3, Started: 1}
	require.NoError(t, <-errs)

	sw := fleetswitch.Switcher{Lock: l.lock}
	err := sw.Ensure(context.Background(), "fleet-porter", func(string, ...any) {})
	require.ErrorIs(t, err, fleet.ErrBusy, "띄우는 동안 일정은 묶음을 바꾸지 않는다")
	assert.Contains(t, err.Error(), launchHolder)

	q, exec := runLockedQueue(t, l.lock)
	_, err = q.Submit("LoadTest", "kim", []byte(`{}`))
	require.NoError(t, err)
	select {
	case <-exec.started:
		t.Fatal("띄우는 도중에 작업을 시작했다")
	case <-time.After(50 * time.Millisecond):
	}

	f.steps <- fleet.Progress{Batch: "1218-1-LoadTest", Total: 3, Started: 3, Done: true}
	close(f.steps)
	assert.Equal(t, int64(1), <-exec.started, "띄우기가 끝나면 작업을 시작한다")
	close(exec.finish)
}
