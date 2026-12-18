package fleet

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChangeLockTryAcquireIsExclusive(t *testing.T) {
	var l ChangeLock
	release, err := l.TryAcquire("API 차량 띄우기")
	require.NoError(t, err)

	_, err = l.TryAcquire("일정 차량 묶음 전환")
	require.ErrorIs(t, err, ErrBusy)
	assert.Contains(t, err.Error(), "API 차량 띄우기", "잡은 쪽을 알린다")

	release()
	release() // 두 번 놓아도 다음 쪽을 막지 않는다
	again, err := l.TryAcquire("일정 차량 묶음 전환")
	require.NoError(t, err)
	again()
}

func TestChangeLockAcquireWaitsForRelease(t *testing.T) {
	var l ChangeLock
	release, err := l.TryAcquire("API 차량 띄우기")
	require.NoError(t, err)

	got := make(chan error, 1)
	go func() {
		r, err := l.Acquire(context.Background(), "작업 1")
		if err == nil {
			defer r()
		}
		got <- err
	}()
	select {
	case <-got:
		t.Fatal("놓기 전에 잡았다")
	case <-time.After(20 * time.Millisecond):
	}
	release()
	require.NoError(t, <-got)
}

func TestChangeLockAcquireStopsWithContext(t *testing.T) {
	var l ChangeLock
	release, err := l.TryAcquire("API 차량 띄우기")
	require.NoError(t, err)
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = l.Acquire(ctx, "작업 1")
	require.ErrorIs(t, err, context.Canceled)
}
