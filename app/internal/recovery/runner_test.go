package recovery

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// world는 흐름이 부르는 바깥의 가짜다. 복구를 실행하면 fixes일 때 잔잔해진다.
type world struct {
	stuck      bool // 처음부터 잔잔하지 않음
	fixes      bool // 복구하면 잔잔해짐
	executed   bool
	execErr    error
	open       []string
	sub        Submission
	adviseErr  error
	advised    *Situation
	stopped    []string
	notified   []string
	reported   []string
	pins       []string
	pinEnded   bool
	improveOut bytes.Buffer
}

func (w *world) Unsettled(context.Context) (string, error) {
	if !w.stuck || (w.executed && w.fixes) {
		return "", nil
	}
	return "VIP가 제자리가 아님", nil
}
func (w *world) OpenCampaigns(context.Context) ([]string, error) { return w.open, nil }
func (w *world) Advise(_ context.Context, s Situation) (Submission, error) {
	w.advised = &s
	return w.sub, w.adviseErr
}
func (w *world) Execute(context.Context, Round, Decision) error {
	w.executed = true
	return w.execErr
}
func (w *world) Create(_ context.Context, text string, _ []string, _, _ time.Time) (string, error) {
	w.pins = append(w.pins, text)
	return "7", nil
}
func (w *world) SetEnd(context.Context, string, time.Time) error { w.pinEnded = true; return nil }

func (w *world) runner() Runner {
	return Runner{
		Config:  Config{Wait: 20 * time.Millisecond, Poll: time.Millisecond},
		Cluster: w, Advisor: w, Executor: w, Pins: w,
		Report: func(_ context.Context, runID, line string) error {
			w.reported = append(w.reported, runID+": "+line)
			return nil
		},
		StopSchedule: func(_ context.Context, reason string) error { w.stopped = append(w.stopped, reason); return nil },
		Notify:       func(_ context.Context, msg string) error { w.notified = append(w.notified, msg); return nil },
		Improve:      &w.improveOut,
	}
}

func nginxWorld() *world {
	return &world{stuck: true, fixes: true, sub: submit("recovery.service-start", "rp-cdn-2:nginx")}
}

func TestRunSettledWithoutRecovery(t *testing.T) {
	w := &world{}
	out, err := w.runner().Run(context.Background(), nginxRound())
	require.NoError(t, err)
	assert.Equal(t, StatusSettled, out.Status)
	assert.Nil(t, w.advised)
	assert.False(t, w.executed)
}

func TestRunRecoversNginx(t *testing.T) {
	w := nginxWorld()
	out, err := w.runner().Run(context.Background(), nginxRound())
	require.NoError(t, err)
	require.NoError(t, out.Err)
	assert.Equal(t, StatusRecovered, out.Status)

	require.NotNil(t, w.advised)
	assert.Equal(t, "VIP가 제자리가 아님", w.advised.Unsettled)
	assert.Len(t, w.advised.Candidates, 1)
	assert.True(t, w.executed)
	assert.Equal(t, []string{"[RECOVERY] 자동 복구 실패, Claude가 복구: 서비스 다시 시작(recovery.service-start) rp-cdn-2:nginx"}, w.pins)
	assert.True(t, w.pinEnded)
	require.Len(t, w.reported, 1)
	assert.Contains(t, w.reported[0], "run-1: 자동 복구 실패, Claude가 복구: 서비스 다시 시작(recovery.service-start) rp-cdn-2:nginx")
	assert.Contains(t, w.reported[0], "결과: 돌아옴")
	assert.Equal(t, "개선 대상: run-1 scenario-constant-load · fault-nginx-stop — Claude 복구 서비스 다시 시작(recovery.service-start) rp-cdn-2:nginx (돌아옴)\n", w.improveOut.String())
	assert.Empty(t, w.stopped)
	require.Len(t, w.notified, 1)
	assert.Contains(t, w.notified[0], "복구 요청 통과")
}

func TestRunStopsWhenStillUnsettledAfterRecovery(t *testing.T) {
	w := nginxWorld()
	w.fixes = false
	out, err := w.runner().Run(context.Background(), nginxRound())
	require.NoError(t, err)
	assert.Equal(t, StatusStopped, out.Status)
	assert.True(t, w.executed)
	require.Len(t, w.stopped, 1)
	assert.Contains(t, out.StopReason, "복구 뒤")
	require.Len(t, w.notified, 1)
	assert.Contains(t, w.notified[0], "사람이 확인해 주세요")
	assert.Contains(t, w.reported[0], "돌아오지 않음")
	assert.Contains(t, out.Improvement, "개선 대상: run-1")
	assert.NotEmpty(t, w.improveOut.String())
}

func TestRunStopsOnRequestOutsideList(t *testing.T) {
	w := nginxWorld()
	w.sub = submit("shell", "rp-cdn-2:nginx")
	out, err := w.runner().Run(context.Background(), nginxRound())
	require.NoError(t, err)
	assert.Equal(t, StatusStopped, out.Status)
	assert.False(t, w.executed, "목록 밖 복구는 실행하지 않는다")
	assert.Empty(t, w.pins)
	assert.Empty(t, out.Improvement)
	require.NotNil(t, out.Decision)
	assert.Equal(t, VerdictRejected, out.Decision.Verdict)
	require.Len(t, w.stopped, 1)
	assert.Contains(t, w.notified[0], "복구 목록에 없는 복구 shell")
}

func TestRunStopsWhenClaudeFindsNoMatch(t *testing.T) {
	w := nginxWorld()
	w.sub = submit("", "")
	out, err := w.runner().Run(context.Background(), nginxRound())
	require.NoError(t, err)
	assert.Equal(t, StatusStopped, out.Status)
	assert.False(t, w.executed)
	assert.Contains(t, w.notified[0], "맞는 복구가 목록에 없음")
}

func TestRunStopsWithoutAskingWhenNoCandidate(t *testing.T) {
	w := nginxWorld()
	out, err := w.runner().Run(context.Background(), Round{RunID: "run-3"})
	require.NoError(t, err)
	assert.Equal(t, StatusStopped, out.Status)
	assert.Nil(t, w.advised)
	assert.Contains(t, out.StopReason, "맞는 복구가 목록에 없습니다")
}

func TestRunStopsWhenAdviceFails(t *testing.T) {
	w := nginxWorld()
	w.adviseErr = errors.New("claude 시간 초과")
	out, err := w.runner().Run(context.Background(), nginxRound())
	require.NoError(t, err)
	assert.Equal(t, StatusStopped, out.Status)
	assert.Contains(t, out.StopReason, "claude 시간 초과")
	assert.False(t, w.executed)
}

func TestRunStopsWhenExecutionFails(t *testing.T) {
	w := nginxWorld()
	w.execErr = errors.New("rejected")
	out, err := w.runner().Run(context.Background(), nginxRound())
	require.NoError(t, err)
	assert.Equal(t, StatusStopped, out.Status)
	assert.True(t, w.pinEnded)
	assert.Contains(t, w.reported[0], "실행 실패: rejected")
	assert.Contains(t, out.Improvement, "실행 실패")
}

func TestRunCanceled(t *testing.T) {
	w := nginxWorld()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := w.runner()
	r.Config.Wait = time.Hour
	_, err := r.Run(ctx, nginxRound())
	assert.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, w.stopped)
}

func TestRunNeedsConfig(t *testing.T) {
	_, err := Runner{}.Run(context.Background(), nginxRound())
	assert.Error(t, err)
}
