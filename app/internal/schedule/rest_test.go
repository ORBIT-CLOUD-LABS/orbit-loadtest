package schedule

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/recovery"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
)

type fakePins struct {
	mu    sync.Mutex
	texts []string
}

func (p *fakePins) Create(_ context.Context, text string, _ []string, _, _ time.Time) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.texts = append(p.texts, text)
	return "1", nil
}

func (p *fakePins) SetEnd(context.Context, string, time.Time) error { return nil }

func restRig(t *testing.T, standing bool) (*rig, *fakePins) {
	t.Helper()
	r := newRig(t)
	pins := &fakePins{}
	r.s.Pins, r.s.rest, r.s.poll = pins, 40*time.Millisecond, 5*time.Millisecond
	if standing {
		r.writePlan(t, "canary.json", canaryPlan)
		require.NoError(t, r.s.Enable(false, true))
	} else {
		require.NoError(t, r.s.Enable(true, false))
	}
	r.step()
	require.Len(t, r.q.Jobs(), 1)
	return r, pins
}

func (r *rig) sentText() string { return strings.Join(r.sent, "\n") }

func (r *rig) runID(t *testing.T) string {
	t.Helper()
	j, err := r.q.Job(1)
	require.NoError(t, err)
	return runserver.RunID(j)
}

func TestSettleRestsBetweenScheduledRoundsWithPins(t *testing.T) {
	r, pins := restRig(t, false)
	start := time.Now()
	require.NoError(t, r.s.Settle(context.Background(), runserver.Round{RunID: r.runID(t)}))

	assert.GreaterOrEqual(t, time.Since(start), 40*time.Millisecond, "잔잔해도 휴지만큼 쉰다")
	assert.Equal(t, []string{
		"[POINT] 휴지 시작 · 20261216T0730Z-job1 (40ms)",
		"[POINT] 휴지 끝 · 20261216T0730Z-job1",
	}, pins.texts)
}

func TestSettleSkipsRoundsNotFromSchedule(t *testing.T) {
	r, pins := restRig(t, false)
	start := time.Now()
	require.NoError(t, r.s.Settle(context.Background(), runserver.Round{RunID: "20261216T0800Z-job9"}))
	assert.Less(t, time.Since(start), 40*time.Millisecond)
	assert.Empty(t, pins.texts)
}

func TestSettleKeepsCleanupGoingWhenBaselineStaysUnsettled(t *testing.T) {
	r, _ := restRig(t, false)
	r.cluster.unsettled = "받는 중인 차량 2대"
	require.NoError(t, r.s.Settle(context.Background(), runserver.Round{RunID: r.runID(t)}))
	assert.True(t, r.s.Status().Baseline, "기준 시험은 복구 흐름을 타지 않는다. 다음 점검이 막는다")
}

func TestSettleRunsRecoveryForStandingRoundAndStopsWithoutAdvisor(t *testing.T) {
	r, _ := restRig(t, true)
	r.cluster.unsettled = "rp-cdn-1 nginx 멈춤"
	require.NoError(t, r.s.Settle(context.Background(), runserver.Round{RunID: r.runID(t)}))

	st := r.s.Status()
	assert.Contains(t, st.Held, "복구 요청을 받지 못했습니다")
	assert.False(t, st.HeldUntilPlan, "복구 흐름이 멈추면 사람이 다시 켤 때까지 기다린다")
	require.NotNil(t, st.Current)
	assert.True(t, st.Current.CalledHuman)
	assert.Equal(t, recovery.StatusStopped, st.Current.RecoveryStatus, "조합 표의 자동 복구 칸에 쓴다")

	// 회차가 끝나면 신규 항목은 사람을 불렀으므로 사용 안 함이 된다.
	r.q.finish(1, runqueue.StatusDone)
	r.step()
	assert.Contains(t, r.sentText(), "fault-nginx-stop 신규 → 사용 안 함")
}

func TestSettleStopsWhenServerShutsDownEvenIfCleanupIgnoresCancel(t *testing.T) {
	r, _ := restRig(t, false)
	r.s.rest = time.Hour
	server, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.s.Run(server); close(done) }()
	require.Eventually(t, func() bool { r.s.mu.Lock(); defer r.s.mu.Unlock(); return r.s.serverCtx != nil }, time.Second, time.Millisecond)

	errc := make(chan error, 1)
	// 정리 순서는 취소와 뗀 ctx로 Settle을 부른다.
	round := runserver.Round{RunID: r.runID(t)}
	go func() { errc <- r.s.Settle(context.WithoutCancel(context.Background()), round) }()
	stop()
	select {
	case err := <-errc:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("서버가 꺼졌는데 휴지가 끝나지 않음")
	}
	<-done
}

func TestSettleStopsOnShutdown(t *testing.T) {
	r, _ := restRig(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, r.s.Settle(ctx, runserver.Round{RunID: r.runID(t)}), context.Canceled)
}
