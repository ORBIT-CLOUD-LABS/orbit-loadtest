package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runapi"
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
	return &fleetLauncher{ctx: ctx, fleet: f}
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
	assert.True(t, l.Busy(), "첫 차량 뒤에도 끝날 때까지 진행 중")

	_, err := l.Start(context.Background(), fleet.Spec{Title: "Other", Count: 1})
	require.ErrorIs(t, err, runapi.ErrLaunchBusy, "띄우는 동안 다른 띄우기는 거절")

	f.steps <- fleet.Progress{Batch: "1218-1-LoadTest", Total: 3, Started: 3, Done: true}
	close(f.steps)
	<-f.done
	require.Eventually(t, func() bool { return !l.Busy() }, 5*time.Second, 10*time.Millisecond, "끝나면 다시 받는다")
}

// 첫 차량 전에 준비가 실패하면 그 오류를 돌려주고 다음 띄우기를 받는다.
func TestFleetLauncherSetupError(t *testing.T) {
	f := newStepFleet()
	f.setupErr = errors.New("이미지·네트워크 준비: pull 실패")
	l := newLauncher(t, f)
	close(f.steps)
	_, err := l.Start(context.Background(), fleet.Spec{Title: "LoadTest", Count: 3})
	require.ErrorContains(t, err, "pull 실패")
	require.Eventually(t, func() bool { return !l.Busy() }, 5*time.Second, 10*time.Millisecond)
}

func TestFleetLauncherPrepareError(t *testing.T) {
	f := newStepFleet()
	f.prepareErr = errors.New("현황 읽기 실패")
	l := newLauncher(t, f)
	_, err := l.Start(context.Background(), fleet.Spec{Title: "LoadTest", Count: 3})
	require.ErrorContains(t, err, "현황 읽기 실패")
	assert.False(t, l.Busy(), "준비 실패는 붙잡지 않는다")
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
