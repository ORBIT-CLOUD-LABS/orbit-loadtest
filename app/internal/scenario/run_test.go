package scenario

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
)

// io 현황 읽기가 끝나지 않는 동안에도 Run은 다음 묶음 캠페인을 정한 때에 등록하고, ctx가 끝나면
// 하던 읽기가 끝난 뒤 돌아온다.
func TestRunLaunchesWhileSnapshotBlocks(t *testing.T) {
	e, s, _ := steadyEnv(t)
	ctx := context.Background()
	release, reading := make(chan struct{}), make(chan struct{}, 1)
	e.runner.deps.Snapshot = func(context.Context) (fleet.Snapshot, error) {
		select {
		case reading <- struct{}{}:
		default:
		}
		<-release
		return e.snap, nil
	}
	require.NoError(t, e.runner.Start(ctx, "s.scenario", s))
	require.Len(t, e.ota.reg, 1)
	// 첫 묶음 시작 뒤로 시계를 옮겨 다음 묶음 등록 때가 지나게 한다. 시계는 더 움직이지 않는다.
	e.now = e.now.Add(2 * time.Minute)

	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.runner.Run(rctx, time.Millisecond, time.Second)
	}()
	<-reading
	assert.Eventually(t, func() bool { return e.runner.State().Steady.Launches >= 2 }, 5*time.Second, time.Millisecond,
		"현황을 읽는 동안에도 다음 묶음을 등록한다")

	cancel()
	select {
	case <-done:
		t.Fatal("하던 현황 읽기가 끝나기 전에 돌아왔다")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ctx가 끝났는데 돌아오지 않았다")
	}
	assert.False(t, logHas(e.runner.State(), "늦어 지금부터 다시 셈"))
}
