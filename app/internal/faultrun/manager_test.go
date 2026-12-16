package faultrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
)

// clock은 읽을 때마다 100ms씩 가는 시계다. 실제로 기다리지 않고 길이·시간 제한을 지나게 한다.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(100 * time.Millisecond)
	return c.now
}

// world는 가짜 장애 스크립트와 감지 신호다. 넣으면 VIP 주인이 바뀌고, 복구하면 restoreAfter번 읽은 뒤 돌아온다.
type world struct {
	mu           sync.Mutex
	injected     bool
	recovered    bool
	reads        int
	restoreAfter int
	injectErr    error
	recoverErr   error
	calls        []string
	neverRestore bool
	nopreempt    bool
	// preemptDelay는 rp-cdn-1이 돌아온 뒤 VIP를 되찾기까지 읽는 횟수다(preempt 쌍).
	preemptDelay int
}

func (w *world) StartInfra(_ context.Context, f faults.InfraFault) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, f.Part.ID)
	if w.injectErr != nil && faults.IsRejected(w.injectErr) {
		return "", w.injectErr
	}
	w.injected = true
	return "ok " + f.Part.ID, w.injectErr
}

func (w *world) RecoverInfra(_ context.Context, f faults.InfraFault) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, f.Recovery.ID)
	if w.recoverErr != nil {
		return "", w.recoverErr
	}
	w.recovered, w.reads = true, 0
	return "ok " + f.Recovery.ID, nil
}

// Read는 rp-cdn-1을 끈 쌍이다. 넣으면 rp-cdn-1 줄이 사라지고 VIP가 rp-cdn-2로 간다. 복구하면 rp-cdn-1이
// 돌아오고, nopreempt가 아니면 VIP도 되찾는다. neverRestore면 rp-cdn-1이 돌아오지 않는다.
func (w *world) Read(context.Context, faults.InfraFault) (Snapshot, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	owner, nodes := "rp-cdn-1", []string{"rp-cdn-1", "rp-cdn-2"}
	if w.injected {
		owner, nodes = "rp-cdn-2", []string{"rp-cdn-2"}
	}
	if w.recovered && !w.neverRestore {
		if w.reads++; w.reads > w.restoreAfter {
			nodes = []string{"rp-cdn-1", "rp-cdn-2"}
			if !w.nopreempt && w.reads > w.restoreAfter+w.preemptDelay {
				owner = "rp-cdn-1"
			}
		}
	}
	return Snapshot{VIP: map[string]string{"rp-cdn": owner}, VIPNodes: map[string][]string{"rp-cdn": nodes}}, nil
}

func (w *world) Calls() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.calls...)
}

type pinned struct {
	category, text string
	at             time.Time
}

type pins struct {
	mu   sync.Mutex
	list []pinned
}

func (p *pins) Pin(_ context.Context, category, text string, at time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.list = append(p.list, pinned{category, text, at})
	return nil
}

func (p *pins) All() []pinned {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]pinned(nil), p.list...)
}

func newManager(t *testing.T, w *world, p *pins) *Manager {
	t.Helper()
	m := &Manager{
		Injector: w, Signals: w, Pin: p.Pin, RunID: func() int64 { return 7 },
		Dir: t.TempDir(), Poll: time.Millisecond, Settle: 5 * time.Second, Hold: time.Second,
		Now: (&clock{now: time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)}).Now,
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); m.wg.Wait() })
	require.NoError(t, m.Open(ctx))
	return m
}

func vmOff(t *testing.T, sec int) faults.InfraFault {
	t.Helper()
	f, err := faults.NewInfraFault("infra.vm-poweroff", "rp-cdn-1", sec)
	require.NoError(t, err)
	return f
}

func wait(t *testing.T, m *Manager, id int64) Record {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rec, err := m.Wait(ctx, id)
	require.NoError(t, err)
	return rec
}

func TestInjectRecoversAfterDurationAndPinsEachStep(t *testing.T) {
	w, p := &world{restoreAfter: 2}, &pins{}
	m := newManager(t, w, p)

	rec, err := m.Inject(context.Background(), vmOff(t, 60), "tester")
	require.NoError(t, err)
	assert.Equal(t, StateInjected, rec.State)
	assert.Equal(t, rec.Injected.Add(time.Minute), rec.RecoverAt)

	rec = wait(t, m, rec.ID)
	require.Equal(t, StateDone, rec.State, rec.Error)
	assert.Equal(t, []string{"infra.vm-poweroff", "recovery.vm-start"}, w.Calls())
	assert.Equal(t, int64(7), rec.RunID)
	assert.True(t, rec.Injected.Before(rec.Detected))
	assert.True(t, rec.Detected.Before(rec.RecoveryStarted))
	assert.False(t, rec.RecoveryStarted.Before(rec.RecoverAt), "길이가 지난 뒤 복구한다")
	assert.True(t, rec.RecoveryStarted.Before(rec.Recovered))

	// 기록지 시각과 핀 시각이 같다
	got := p.All()
	require.Len(t, got, 4)
	assert.Equal(t, pinned{"CDN", "인프라 장애 넣음 VM 강제 종료 rp-cdn-1 60초 (회차 7)", rec.Injected}, got[0])
	assert.Equal(t, pinned{"CDN", "인프라 장애 감지됨 VM 강제 종료 rp-cdn-1 60초 (회차 7)", rec.Detected}, got[1])
	assert.Equal(t, pinned{"CDN", "인프라 복구 시작 VM 강제 종료 rp-cdn-1 60초 (회차 7)", rec.RecoveryStarted}, got[2])
	assert.Equal(t, pinned{"CDN", "인프라 복구 끝 VM 강제 종료 rp-cdn-1 60초 (회차 7)", rec.Recovered}, got[3])
	assert.Empty(t, rec.Note, "주인이 돌아온 쌍은 비고가 없다")

	sheet := m.Sheet(time.Time{}, time.Time{})
	require.Len(t, sheet, 1)
	assert.Equal(t, rec.Sheet(), sheet[0])
	assert.Equal(t, "VM 강제 종료", sheet[0].Kind)
	assert.Empty(t, m.Sheet(rec.Injected.Add(time.Second), time.Time{}))

	// 파일에 남아 다시 열어도 같다
	b, err := os.ReadFile(filepath.Join(m.Dir, FileName))
	require.NoError(t, err)
	var saved []Record
	require.NoError(t, json.Unmarshal(b, &saved))
	assert.Equal(t, StateDone, saved[0].State)
}

func TestNopreemptPairRecoversWithMovedOwner(t *testing.T) {
	w, p := &world{restoreAfter: 2, nopreempt: true}, &pins{}
	m := newManager(t, w, p)

	rec, err := m.Inject(context.Background(), vmOff(t, 60), "tester")
	require.NoError(t, err)
	rec = wait(t, m, rec.ID)
	require.Equal(t, StateDone, rec.State, rec.Error)
	assert.Equal(t, "VIP rp-cdn 주인 rp-cdn-1 → rp-cdn-2(nopreempt)", rec.Note)
	assert.Equal(t, rec.Note, rec.Sheet().Note)
	got := p.All()
	assert.Equal(t, pinned{"CDN", "인프라 복구 끝 VM 강제 종료 rp-cdn-1 60초 (회차 7) · VIP rp-cdn 주인 rp-cdn-1 → rp-cdn-2(nopreempt)", rec.Recovered}, got[len(got)-1])
	assert.Nil(t, m.Status().Blocked, "다음 장애를 막지 않는다")
}

func TestPreemptPairWaitsForOwnerToReturn(t *testing.T) {
	w, p := &world{restoreAfter: 2, preemptDelay: 5}, &pins{}
	m := newManager(t, w, p)
	m.Hold = time.Hour // 주인이 바뀐 채로는 끝내지 않는다

	rec, err := m.Inject(context.Background(), vmOff(t, 60), "tester")
	require.NoError(t, err)
	rec = wait(t, m, rec.ID)
	require.Equal(t, StateDone, rec.State, rec.Error)
	assert.Empty(t, rec.Note, "노드가 돌아온 직후 잠시 남은 주인은 nopreempt로 적지 않는다")
	got := p.All()
	assert.Equal(t, "인프라 복구 끝 VM 강제 종료 rp-cdn-1 60초 (회차 7)", got[len(got)-1].text)
}

func TestRecoveryFailureBlocksNextFault(t *testing.T) {
	w, p := &world{recoverErr: errors.New("ssh: 연결 거부")}, &pins{}
	m := newManager(t, w, p)

	rec, err := m.Inject(context.Background(), vmOff(t, 1), "tester")
	require.NoError(t, err)
	rec = wait(t, m, rec.ID)
	assert.Equal(t, StateFailed, rec.State)
	assert.Contains(t, rec.Error, "VM 켜기 실패: ssh: 연결 거부")
	assert.Equal(t, "인프라 복구 실패 VM 강제 종료 rp-cdn-1 1초 (회차 7)", p.All()[len(p.All())-1].text)
	st := m.Status()
	require.NotNil(t, st.Blocked)
	assert.Nil(t, st.Active)

	_, err = m.Inject(context.Background(), vmOff(t, 1), "tester")
	assert.ErrorIs(t, err, ErrBlocked)

	// 다시 복구하면 풀린다
	w.mu.Lock()
	w.recoverErr = nil
	w.mu.Unlock()
	rec, err = m.Retry()
	require.NoError(t, err)
	rec = wait(t, m, rec.ID)
	assert.Equal(t, StateDone, rec.State, rec.Error)
	assert.Contains(t, rec.Note, "다시 복구: VM 켜기 실패")
	assert.Nil(t, m.Status().Blocked)
	_, err = m.Retry()
	assert.ErrorIs(t, err, ErrNothingToResolve)
}

func TestNotRestoredInTimeFailsAndDismissUnblocks(t *testing.T) {
	w, p := &world{neverRestore: true}, &pins{}
	m := newManager(t, w, p)

	rec, err := m.Inject(context.Background(), vmOff(t, 1), "tester")
	require.NoError(t, err)
	rec = wait(t, m, rec.ID)
	assert.Equal(t, StateFailed, rec.State)
	assert.Contains(t, rec.Error, "원래대로 돌아오지 않음: VIP rp-cdn 노드 rp-cdn-1 읽히지 않음")
	assert.True(t, rec.Recovered.IsZero())
	assert.Contains(t, rec.Sheet().Note, "원래대로 돌아오지 않음")

	rec, err = m.Dismiss()
	require.NoError(t, err)
	assert.True(t, rec.Dismissed)
	assert.Nil(t, m.Status().Blocked)
	w.mu.Lock()
	w.neverRestore = false
	w.mu.Unlock()
	_, err = m.Inject(context.Background(), vmOff(t, 1), "tester")
	assert.NoError(t, err)
}

func TestRejectedFaultIsNotRecovered(t *testing.T) {
	w, p := &world{injectErr: exitErr(t, 2)}, &pins{}
	m := newManager(t, w, p)

	rec, err := m.Inject(context.Background(), vmOff(t, 60), "tester")
	assert.Error(t, err)
	assert.Equal(t, StateRejected, rec.State)
	assert.Equal(t, []string{"infra.vm-poweroff"}, w.Calls())
	assert.Empty(t, p.All())
	assert.Empty(t, m.Sheet(time.Time{}, time.Time{}))
	assert.Nil(t, m.Status().Blocked)
}

func TestInjectFailureRecoversAtOnce(t *testing.T) {
	w, p := &world{injectErr: exitErr(t, 1)}, &pins{}
	m := newManager(t, w, p)

	rec, err := m.Inject(context.Background(), vmOff(t, 3600), "tester")
	assert.Error(t, err)
	assert.Equal(t, rec.Injected, rec.RecoverAt, "길이를 기다리지 않는다")
	rec = wait(t, m, rec.ID)
	assert.Equal(t, StateDone, rec.State, rec.Error)
	assert.Equal(t, []string{"infra.vm-poweroff", "recovery.vm-start"}, w.Calls())
}

func TestBusyWhileActive(t *testing.T) {
	w := &world{}
	m := newManager(t, w, &pins{})
	m.Now = time.Now // 길이(1시간)를 실제로 기다리게 둔다

	_, err := m.Inject(context.Background(), vmOff(t, 3600), "tester")
	require.NoError(t, err)
	_, err = m.Inject(context.Background(), vmOff(t, 60), "tester")
	assert.ErrorIs(t, err, ErrBusy)
	assert.NotNil(t, m.Status().Active)
}

func TestOpenResumesUnfinishedFault(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	base := Snapshot{VIP: map[string]string{"rp-cdn": "rp-cdn-1"}}
	require.NoError(t, save(dir, []Record{{
		ID: 3, Part: "infra.vm-poweroff", Recovery: "recovery.vm-start", Kind: "VM 강제 종료", Target: "rp-cdn-1",
		Label: "VM 강제 종료 rp-cdn-1 60초", DurationSec: 60, State: StateInjected,
		Injected: start, RecoverAt: start.Add(time.Minute), Baseline: &base,
	}}))
	w := &world{injected: true}
	m := &Manager{Injector: w, Signals: w, Dir: dir, Poll: time.Millisecond, Now: (&clock{now: start.Add(2 * time.Minute)}).Now}
	ctx, cancel := context.WithCancel(context.Background())
	// 뒤에서 도는 일이 기록 파일을 다 쓴 뒤에 TempDir을 지우게 끝을 기다린다.
	t.Cleanup(func() { cancel(); m.wg.Wait() })
	require.NoError(t, m.Open(ctx))

	rec := wait(t, m, 3)
	assert.Equal(t, StateDone, rec.State, rec.Error)
	assert.Equal(t, []string{"recovery.vm-start"}, w.Calls())

	// 다음 기록 번호는 이어서 붙는다
	rec, err := m.Inject(context.Background(), vmOff(t, 1), "tester")
	require.NoError(t, err)
	assert.Equal(t, int64(4), rec.ID)
}

func TestRecoveringRejectedByScriptIsTreatedAsRecovered(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, save(dir, []Record{{
		ID: 1, Part: "infra.vm-poweroff", Recovery: "recovery.vm-start", Kind: "VM 강제 종료", Target: "rp-cdn-1",
		Label: "VM 강제 종료 rp-cdn-1 60초", DurationSec: 60, State: StateRecovering,
	}}))
	w := &world{recoverErr: exitErr(t, 2)}
	m := &Manager{Injector: w, Dir: dir, Poll: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	// 뒤에서 도는 일이 기록 파일을 다 쓴 뒤에 TempDir을 지우게 끝을 기다린다.
	t.Cleanup(func() { cancel(); m.wg.Wait() })
	require.NoError(t, m.Open(ctx))

	rec := wait(t, m, 1)
	assert.Equal(t, StateDone, rec.State, rec.Error)
	assert.Contains(t, rec.RecoveryOutput, "이미 되돌린 것으로 봄")
}

func TestOpenInjectingRecoversOnlyIfScriptWasCalled(t *testing.T) {
	for _, called := range []bool{false, true} {
		t.Run(fmt.Sprint("called=", called), func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, save(dir, []Record{{
				ID: 1, Part: "infra.vm-poweroff", Recovery: "recovery.vm-start", Kind: "VM 강제 종료", Target: "rp-cdn-1",
				Label: "VM 강제 종료 rp-cdn-1 60초", DurationSec: 60, State: StateInjecting, Called: called,
			}}))
			w := &world{}
			m := &Manager{Injector: w, Dir: dir, Poll: time.Millisecond}
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(func() { cancel(); m.wg.Wait() })
			require.NoError(t, m.Open(ctx))

			rec := wait(t, m, 1)
			if called {
				assert.Equal(t, StateDone, rec.State, rec.Error)
				assert.Equal(t, []string{"recovery.vm-start"}, w.Calls())
				return
			}
			assert.Equal(t, StateRejected, rec.State)
			assert.Empty(t, w.Calls(), "부르지 않은 장애는 되돌리지 않는다")
			assert.Nil(t, m.Status().Blocked)
		})
	}
}

func TestWithoutSignalsRecoveredIsRecoveryEnd(t *testing.T) {
	w, p := &world{}, &pins{}
	m := newManager(t, w, p)
	m.Signals = nil

	rec, err := m.Inject(context.Background(), vmOff(t, 1), "tester")
	require.NoError(t, err)
	rec = wait(t, m, rec.ID)
	assert.Equal(t, StateDone, rec.State)
	assert.True(t, rec.Detected.IsZero())
	assert.False(t, rec.Recovered.IsZero())
	assert.Contains(t, rec.Note, "감지 신호 없음")
	assert.Len(t, p.All(), 3, "감지 핀만 빠진다")
}

func exitErr(t *testing.T, code int) error {
	t.Helper()
	err := exec.Command("sh", "-c", fmt.Sprintf("exit %d", code)).Run()
	require.Error(t, err)
	return fmt.Errorf("ssh: %w", err)
}
