package scenario

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
)

type fakeOTA struct {
	next     int64
	reg      []ota.NewCampaign
	status   map[int64]string
	others   []ota.Campaign
	stats    map[int64]ota.Stats
	noFW     string
	failName string
	// versions가 있으면 차종마다 이 버전의 펌웨어가 있다. 없으면 1.1.0~1.3.0이다.
	versions []string
}

func (f *fakeOTA) Artifacts(_ context.Context, model string) ([]ota.Artifact, error) {
	var out []ota.Artifact
	versions := f.versions
	if versions == nil {
		versions = []string{"1.1.0", "1.2.0", "1.3.0"}
	}
	for i, v := range versions {
		if model+" "+v == f.noFW {
			continue
		}
		out = append(out, ota.Artifact{ArtifactID: int64(100 + i), Model: model, Version: v, Status: "ACTIVE"})
	}
	return out, nil
}

func (f *fakeOTA) RegisterCampaign(_ context.Context, nc ota.NewCampaign) (int64, error) {
	if nc.Name == f.failName {
		return 0, &ota.APIError{Status: 409, Code: "ACTIVE_CAMPAIGN_EXISTS"}
	}
	f.next++
	f.reg = append(f.reg, nc)
	f.status[f.next] = ota.StatusActive
	return f.next, nil
}

func (f *fakeOTA) Campaigns(context.Context, string) ([]ota.Campaign, error) { return f.others, nil }

func (f *fakeOTA) SetCampaignStatus(_ context.Context, id int64, s string) error {
	f.status[id] = s
	return nil
}

func (f *fakeOTA) CampaignStats(_ context.Context, id int64) (ota.Stats, error) {
	return f.stats[id], nil
}

type env struct {
	ota    *fakeOTA
	snap   fleet.Snapshot
	now    time.Time
	events []string
	runner *Runner
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{ota: &fakeOTA{status: map[int64]string{}, stats: map[int64]ota.Stats{}}, now: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)}
	e.snap.Host = fleet.Host{DiskTotalBytes: 100, DiskUsedBytes: 40}
	for i := range 10 {
		model := "SONATA"
		if i >= 6 {
			model = "AVANTE"
		}
		e.snap.Vehicles = append(e.snap.Vehicles, fleet.VehicleStatus{ID: fmt.Sprintf("v%d", i), Model: model, CurrentVersion: "1.0.0", Container: "running"})
	}
	// 대상이 아닌 차종은 세지 않는다
	e.snap.Vehicles = append(e.snap.Vehicles, fleet.VehicleStatus{ID: "x", Model: "CASPER", CurrentVersion: "1.0.0", Container: "running"})
	e.runner = NewRunner(Deps{
		OTA:      func() (OTA, error) { return e.ota, nil },
		Snapshot: func(context.Context) (fleet.Snapshot, error) { return e.snap, nil },
		Now:      func() time.Time { return e.now },
		Emit:     func(ev string, data any) { e.events = append(e.events, ev) },
	}, State{})
	return e
}

func (e *env) upgrade(n int, version string) {
	for i := range e.snap.Vehicles[:n] {
		e.snap.Vehicles[i].CurrentVersion = version
	}
}

func testScenario() Scenario {
	s := New()
	s.Title = "test"
	s.Models = []ModelTarget{{Model: "SONATA"}, {Model: "AVANTE", HWVersions: []string{"CCNC"}}}
	s.Phases = []Phase{
		{Version: "1.1.0", Start: StartRule{Mode: StartAfter}, Reminders: []Reminder{{AfterMinutes: 1, Text: "rp-cdn-1 내리기"}}},
		{Version: "1.2.0", Start: StartRule{Mode: StartOverlap, OverlapPercent: 50}},
		{Version: "1.3.0", Start: StartRule{Mode: StartAfter, Confirm: true}},
	}
	s.AutoPause.StallMinutes = 0
	return s
}

func TestValidate(t *testing.T) {
	s := testScenario()
	assert.Empty(t, s.Validate())
	s.Phases[1].Version = "1.0.5"
	s.Phases[0].Start.Mode = StartOverlap
	s.Models = append(s.Models, ModelTarget{Model: "SONATA"})
	p := s.Validate()
	assert.Contains(t, p, "2단계 버전 1.0.5는 앞 버전 1.1.0보다 높아야 합니다")
	assert.Contains(t, p, "1단계는 겹쳐 시작할 수 없습니다")
	assert.Contains(t, p, "차종 SONATA가 두 번 있습니다")
}

func TestLoadSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.campaign")
	s := testScenario()
	require.NoError(t, Save(path, s))
	got, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, s, got)
	assert.Equal(t, "P2-SONATA-1.2.0", s.CampaignName(2, "SONATA", "1.2.0"))
	assert.Equal(t, -1, CompareVersions("1.9.0", "1.10.0"))
}

func TestRunnerPhases(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	s := testScenario()
	// 테스트 차량은 HW가 비어 있어 HW 조건을 빼야 AVANTE 4대도 센다.
	s.Models[1].HWVersions = nil
	require.NoError(t, e.runner.Start(ctx, "a.campaign", s))
	require.Len(t, e.ota.reg, 2)
	assert.Equal(t, "P1-SONATA-1.1.0", e.ota.reg[0].Name)
	assert.Equal(t, e.now.Add(3*time.Minute), e.ota.reg[0].StartAt)
	assert.Equal(t, e.now.Add(123*time.Minute), e.ota.reg[0].EndAt)

	// 2단계는 1단계 50% 진행 뒤 겹쳐 시작한다
	e.now = e.now.Add(5 * time.Minute)
	e.upgrade(4, "1.1.0")
	e.runner.Tick(ctx)
	st := e.runner.State()
	assert.Equal(t, 4, st.Phases[0].Done)
	assert.Equal(t, 10, st.Phases[0].Total)
	assert.Equal(t, PhaseWaiting, st.Phases[1].Status)
	assert.Contains(t, e.events, EventReminder, "시작 후 1분 알림")
	e.upgrade(5, "1.1.0")
	e.runner.Tick(ctx)
	st = e.runner.State()
	assert.Equal(t, PhaseRunning, st.Phases[1].Status)
	assert.Len(t, e.ota.reg, 4)

	// 1·2단계가 끝나도 3단계는 사람 확인을 기다린다
	e.upgrade(10, "1.2.0")
	e.runner.Tick(ctx)
	st = e.runner.State()
	assert.Equal(t, PhaseDone, st.Phases[0].Status)
	assert.Equal(t, PhaseDone, st.Phases[1].Status)
	require.NotNil(t, st.Next)
	assert.True(t, st.Next.Ready)
	assert.True(t, st.Next.NeedsConfirm)
	assert.Len(t, e.ota.reg, 4)
	require.NoError(t, e.runner.StartNext(ctx, false))
	assert.Len(t, e.ota.reg, 6)

	e.upgrade(10, "1.3.0")
	e.runner.Tick(ctx)
	st = e.runner.State()
	assert.True(t, st.Finished)
	assert.False(t, st.Running)
}

// 꺼진 차량은 캠페인을 받지 못하므로 진행률에서 빼고, 켜진 차량이 다 받으면 단계가 끝난다.
func TestRunnerCountsOnlineVehicles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	s := testScenario()
	s.Models[1].HWVersions = nil
	require.NoError(t, e.runner.Start(ctx, "a", s))
	e.snap.Vehicles[8].Container = "exited"
	e.snap.Vehicles[9].Container = "exited"
	e.upgrade(8, "1.1.0")
	e.runner.Tick(ctx)
	st := e.runner.State()
	assert.Equal(t, 8, st.Phases[0].Total)
	assert.Equal(t, 2, st.Phases[0].Off)
	assert.Equal(t, PhaseDone, st.Phases[0].Status)
	assert.True(t, logHas(st, "1단계 완료 · 켜진 차량 8대 · 꺼진 차량 2대"))
}

// 앞 단계가 50%에서 멈추고 나머지가 받는 중이면, 겹쳐 시작 비율을 넘어도 다음 단계를 자동으로 시작하지 않는다.
func TestRunnerWaitsWhilePrevUpdating(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	s := testScenario()
	s.Models[1].HWVersions = nil
	require.NoError(t, e.runner.Start(ctx, "a", s))
	e.upgrade(5, "1.1.0")
	for i := 5; i < 10; i++ {
		e.snap.Vehicles[i].Status = "DOWNLOADING"
	}
	e.runner.Tick(ctx)
	e.runner.Tick(ctx)
	st := e.runner.State()
	assert.Equal(t, PhaseWaiting, st.Phases[1].Status)
	assert.Len(t, e.ota.reg, 2)
	require.NotNil(t, st.Next)
	assert.False(t, st.Next.Ready)
	assert.Equal(t, 5, st.Next.PrevUpdating)
	assert.Equal(t, 5, st.Next.PrevRemaining)

	// 기준을 두면 그만큼은 받는 중이어도 시작한다
	s.Phases[1].Start.MaxUpdating = 5
	e2 := newEnv(t)
	require.NoError(t, e2.runner.Start(ctx, "a", s))
	e2.snap = e.snap
	e2.runner.Tick(ctx)
	assert.Equal(t, PhaseRunning, e2.runner.State().Phases[1].Status)

	// 강제 시작은 그때의 진행률을 기록에 남긴다
	require.NoError(t, e.runner.StartNext(ctx, true))
	assert.True(t, logHas(e.runner.State(), "2단계를 조건 무시하고 강제 시작 · 1단계 50% · 남은 차량 5대 · 받는 중 5대"))
}

// 시간만 정한 알림은 앞 단계가 안 끝났으면 진행률을 붙여 뜨고, '앞 단계 완료 뒤' 알림은 앞 단계가 끝날 때까지 기다린다.
func TestRunnerReminderConditions(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	s := testScenario()
	s.Models[1].HWVersions = nil
	s.Phases[0].Reminders = nil
	s.Phases[1].Reminders = []Reminder{
		{AfterMinutes: 0, Text: "Edge 확인"},
		{AfterMinutes: 0, Text: "3단계 준비", When: RemindAfterPrevDone},
	}
	require.Empty(t, s.Validate())
	require.NoError(t, e.runner.Start(ctx, "a", s))
	e.upgrade(5, "1.1.0")
	e.runner.Tick(ctx) // 2단계 등록
	e.now = e.now.Add(10 * time.Minute)
	e.snap.Vehicles[5].Status = "DOWNLOADING"
	e.runner.Tick(ctx)
	st := e.runner.State()
	assert.Equal(t, []bool{true, false}, st.Phases[1].RemindersSent)
	assert.True(t, logHas(st, "2단계 손 작업 알림 · Edge 확인 (앞 단계 끝나지 않음 · 1단계 50% · 남은 차량 5대 · 받는 중 1대"))

	e.upgrade(10, "1.1.0")
	e.runner.Tick(ctx)
	st = e.runner.State()
	assert.Equal(t, []bool{true, true}, st.Phases[1].RemindersSent)
	assert.True(t, logHas(st, "2단계 손 작업 알림 · 3단계 준비"))

	s.Phases[1].Reminders[0].When = "x"
	assert.Contains(t, s.Validate(), `2단계 손 작업 알림 조건 "x"를 모릅니다`)
}

// 제한 시간이 지나도 끝나지 않은 단계는 끝내고, 이유를 실행 기록과 핀에 남긴다.
func TestRunnerPhaseTimeout(t *testing.T) {
	e := newEnv(t)
	var pins []string
	e.runner.deps.Pin = func(_ context.Context, cat, text string, _ time.Time) error {
		pins = append(pins, cat+" "+text)
		return nil
	}
	ctx := context.Background()
	s := testScenario()
	s.Models[1].HWVersions = nil
	s.PhaseTimeoutMinutes = 30
	require.NoError(t, e.runner.Start(ctx, "a", s))
	start := e.now.Add(3 * time.Minute)
	e.upgrade(3, "1.1.0")

	e.now = start.Add(29 * time.Minute)
	e.runner.Tick(ctx)
	assert.Equal(t, PhaseRunning, e.runner.State().Phases[0].Status)

	e.now = start.Add(30 * time.Minute)
	e.runner.Tick(ctx)
	st := e.runner.State()
	assert.Equal(t, PhaseDone, st.Phases[0].Status)
	assert.True(t, st.Phases[0].TimedOut)
	assert.True(t, logHas(st, "1단계 제한 시간 30분 지나 끝냄 · 1단계 30% · 남은 차량 7대"))
	assert.Equal(t, []string{"POINT 1단계 1.1.0 · 제한 시간"}, pins)

	// 제한 시간으로 끝낸 단계 캠페인은 남은 차량에 계속 배포되므로 중단에 함께 묶는다
	require.NoError(t, e.runner.Stop(ctx))
	assert.Equal(t, ota.StatusInactive, e.ota.status[1])
}

// 이 설정 전에 시작해 저장된 실행(제한 시간 0)은 앱을 올려도 제한 시간으로 끝내지 않는다.
func TestSavedRunWithoutTimeoutKeepsRunning(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	s := testScenario()
	s.Models[1].HWVersions = nil
	require.NoError(t, e.runner.Start(ctx, "a", s))
	saved := e.runner.State()
	saved.Scenario.PhaseTimeoutMinutes = 0
	e.runner = NewRunner(e.runner.deps, saved)
	e.now = e.now.Add(5 * time.Hour)
	e.runner.Tick(ctx)
	assert.Equal(t, PhaseRunning, e.runner.State().Phases[0].Status)
}

func TestLoadDefaultsPhaseTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.scenario")
	require.NoError(t, os.WriteFile(path, []byte(`{"version":1,"title":"old","phases":[]}`), 0o644))
	s, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, DefaultPhaseTimeoutMinutes, s.PhaseTimeoutMinutes)
}

// io 현황 읽기가 실패하거나 1분 넘게 걸리면 실행 기록에 남겨, 늦어진 틱을 기록만 보고 찾을 수 있다.
// 잇따른 빠른 실패는 처음 한 번만 남긴다.
func TestRunnerLogsSlowAndFailedSnapshot(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	require.NoError(t, e.runner.Start(ctx, "a.campaign", testScenario()))
	var took time.Duration
	var fail error
	e.runner.deps.Snapshot = func(context.Context) (fleet.Snapshot, error) {
		e.now = e.now.Add(took)
		return e.snap, fail
	}
	count := func(text string) int { return logCount(e.runner.State(), text) }

	took = 20 * time.Second
	e.runner.Tick(ctx)
	assert.Zero(t, count("io 현황 읽기"), "1분 안에 읽으면 남기지 않는다")

	took, fail = time.Second, errors.New("connection refused")
	e.runner.Tick(ctx)
	e.runner.Tick(ctx)
	assert.Equal(t, 1, count("io 현황 읽기 실패 · 1초 걸림 · connection refused"), "빠른 실패가 이어지면 처음만 남긴다")

	took, fail = 2*time.Minute, context.DeadlineExceeded
	e.runner.Tick(ctx)
	assert.Equal(t, 1, count("io 현황 읽기 실패 · 2분 0초 걸림 · context deadline exceeded"), "1분 넘게 걸린 실패는 남긴다")
	assert.Contains(t, e.runner.State().Error, "io 현황 읽기 실패")

	took, fail = 70*time.Second, nil
	e.runner.Tick(ctx)
	assert.Equal(t, 1, count("io 현황 읽기 다시 됨 · 3번 실패 뒤 · 1분 10초 걸림"))
	assert.Empty(t, e.runner.State().Error)

	e.runner.Tick(ctx)
	assert.Equal(t, 1, count("io 현황 읽기 1분 10초 걸림"))
}

// io 현황을 10분 넘게 못 읽으면 자동 일시 중지가 판단하지 못하므로, 한 번 알리고 일시 중지한다(#186).
// 읽기가 틱 제한 시간을 다 써 끊긴 틱에서는 TickSchedule이 맡는다.
func TestRunnerPausesWhenSnapshotBlind(t *testing.T) {
	e := newEnv(t)
	var alerts []string
	e.runner.deps.Alert = func(text string) { alerts = append(alerts, text) }
	ctx := context.Background()
	require.NoError(t, e.runner.Start(ctx, "a.campaign", testScenario()))
	e.runner.Tick(ctx)
	require.Equal(t, PhaseRunning, e.runner.State().Phases[0].Status)
	e.runner.deps.Snapshot = func(context.Context) (fleet.Snapshot, error) {
		e.now = e.now.Add(2 * time.Minute)
		return fleet.Snapshot{}, errors.New("local: signal: killed")
	}
	cut, cancel := context.WithCancel(ctx)
	cancel() // 틱 제한 시간을 다 쓴 읽기

	for range 4 {
		e.runner.Tick(cut)
		e.runner.TickSchedule(ctx)
	}
	assert.Empty(t, alerts, "8분은 아직 기다린다")
	assert.False(t, e.runner.State().Paused)

	e.runner.Tick(cut)
	e.runner.TickSchedule(ctx)
	st := e.runner.State()
	require.True(t, st.Paused)
	require.NotNil(t, st.Pause)
	assert.True(t, st.Pause.Auto)
	assert.Contains(t, st.Pause.Reason, "io 현황을 10분 0초 동안 못 읽음")
	assert.Equal(t, []string{"자동 일시 중지 · io 현황을 10분 0초 동안 못 읽음 · 자동 일시 중지를 판단하지 못함"}, alerts)
	assert.Equal(t, 1, logCount(st, "자동 일시 중지 · io 현황을"))
	require.NotEmpty(t, st.Phases[0].Campaigns)
	for _, c := range st.Phases[0].Campaigns {
		assert.Equal(t, ota.StatusPaused, e.ota.status[c.ID])
	}

	e.runner.Tick(cut)
	e.runner.TickSchedule(ctx)
	assert.Len(t, alerts, 1, "실패가 이어져도 한 번만 알린다")
}

// 멈출 캠페인이 없을 때(단계가 아직 시작 전이거나 다음 단계 확인을 기다리는 중)는 일시 중지로 두지 않고 알리기만 한다.
// 일시 중지로 두면 읽기가 돌아와도 다음 단계가 시작되지 않는다.
func TestRunnerBlindWithoutLiveCampaignsOnlyAlerts(t *testing.T) {
	e := newEnv(t)
	var alerts []string
	e.runner.deps.Alert = func(text string) { alerts = append(alerts, text) }
	ctx := context.Background()
	require.NoError(t, e.runner.Start(ctx, "a.campaign", testScenario()))
	// 1·2단계를 끝내 3단계(사람 확인)를 기다리게 한다.
	e.upgrade(len(e.snap.Vehicles), "1.2.0")
	for range 5 {
		e.now = e.now.Add(time.Minute)
		e.runner.Tick(ctx)
	}
	phases := e.runner.State().Phases
	require.Equal(t, PhaseDone, phases[1].Status)
	require.Equal(t, PhaseWaiting, phases[2].Status)
	for _, p := range phases {
		require.False(t, p.Status == PhaseRunning || p.TimedOut, "멈출 캠페인이 없다")
	}
	e.runner.deps.Snapshot = func(context.Context) (fleet.Snapshot, error) {
		e.now = e.now.Add(2 * time.Minute)
		return fleet.Snapshot{}, errors.New("local: signal: killed")
	}

	for range 6 {
		e.runner.Tick(ctx)
	}
	assert.Equal(t, []string{"io 현황을 10분 0초 동안 못 읽음 · 자동 일시 중지를 판단하지 못함"}, alerts)
	assert.False(t, e.runner.State().Paused)
}

// 자동 일시 중지 기준이 없는 시나리오는 멈추지 않고 알리기만 한다. 다시 읽히면 다음 실패 때 다시 센다.
func TestRunnerAlertsBlindWithoutAutoPause(t *testing.T) {
	e := newEnv(t)
	var alerts []string
	e.runner.deps.Alert = func(text string) { alerts = append(alerts, text) }
	ctx := context.Background()
	s := testScenario()
	s.AutoPause = AutoPause{}
	require.NoError(t, e.runner.Start(ctx, "a.campaign", s))
	var fail error
	e.runner.deps.Snapshot = func(context.Context) (fleet.Snapshot, error) {
		e.now = e.now.Add(2 * time.Minute)
		return e.snap, fail
	}

	fail = errors.New("local: signal: killed")
	for range 6 {
		e.runner.Tick(ctx)
	}
	assert.Equal(t, []string{"io 현황을 10분 0초 동안 못 읽음 · 자동 일시 중지를 판단하지 못함"}, alerts)
	assert.False(t, e.runner.State().Paused)

	fail = nil
	e.runner.Tick(ctx)
	fail = errors.New("local: signal: killed")
	for range 6 {
		e.runner.Tick(ctx)
	}
	assert.Len(t, alerts, 2, "다시 읽힌 뒤의 실패는 새로 센다")
}

// io 현황을 읽는 동안에도 상태 읽기·중단이 기다리지 않고, 읽는 사이 중단한 실행에는 읽은 현황을 쓰지 않는다.
func TestRunnerReadsSnapshotOutsideLock(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	require.NoError(t, e.runner.Start(ctx, "a.campaign", testScenario()))
	e.runner.deps.Snapshot = func(context.Context) (fleet.Snapshot, error) {
		done := make(chan error, 1)
		go func() { done <- e.runner.Stop(ctx) }()
		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Error("현황을 읽는 동안 중단이 막혔다")
		}
		return e.snap, nil
	}
	e.upgrade(10, "1.1.0")
	e.runner.Tick(ctx)
	st := e.runner.State()
	assert.False(t, st.Running)
	assert.False(t, st.Finished, "중단한 실행을 읽은 현황으로 완료로 바꾸지 않는다")
	assert.Zero(t, st.Phases[0].Done)
}

func logHas(st State, text string) bool { return logCount(st, text) > 0 }

// logCount는 실행 기록 가운데 text가 든 줄 수다.
func logCount(st State, text string) int {
	n := 0
	for _, l := range st.Log {
		if strings.Contains(l.Text, text) {
			n++
		}
	}
	return n
}

func TestRunnerAutoPauseAndStop(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	s := testScenario()
	s.Models[1].HWVersions = nil
	s.AutoPause = AutoPause{DiskPercent: 90, RestartingVehicles: 1, FailurePercent: 5}
	require.NoError(t, e.runner.Start(ctx, "a", s))
	e.snap.Vehicles[0].Container = "restarting"
	e.snap.Vehicles[1].Container = "restarting"
	e.runner.Tick(ctx)
	st := e.runner.State()
	require.True(t, st.Paused)
	assert.Contains(t, st.Pause.Reason, "재시작 중 차량 2대")
	assert.Equal(t, ota.StatusPaused, e.ota.status[1])

	require.NoError(t, e.runner.Resume(ctx))
	assert.Equal(t, ota.StatusActive, e.ota.status[1])
	e.snap.Vehicles[0].Container, e.snap.Vehicles[1].Container = "running", "running"
	e.ota.stats[1] = ota.Stats{Succeeded: 18, Failed: 3}
	e.runner.Tick(ctx)
	st = e.runner.State()
	require.True(t, st.Paused)
	assert.Contains(t, st.Pause.Reason, "업데이트 실패 14.3%")

	require.NoError(t, e.runner.Stop(ctx))
	assert.Equal(t, ota.StatusInactive, e.ota.status[1])
	assert.Equal(t, ota.StatusInactive, e.ota.status[2])
	assert.ErrorIs(t, e.runner.Pause(ctx), ErrNotRunning)
}

func TestRunnerStartFailsRollsBack(t *testing.T) {
	e := newEnv(t)
	e.ota.noFW = "AVANTE 1.1.0"
	err := e.runner.Start(context.Background(), "a", testScenario())
	require.ErrorContains(t, err, "AVANTE 1.1.0 펌웨어 없음")
	assert.Equal(t, ota.StatusInactive, e.ota.status[1], "먼저 등록한 SONATA 캠페인은 되돌린다")
	assert.False(t, e.runner.State().Running)
}

func TestOtherCampaignBlocksNext(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	s := testScenario()
	s.Models[1].HWVersions = nil
	require.NoError(t, e.runner.Start(ctx, "a", s))
	e.ota.others = []ota.Campaign{{CampaignID: 99, Name: "manual", Model: "SONATA", Status: ota.StatusActive}}
	e.upgrade(10, "1.1.0")
	e.runner.Tick(ctx)
	st := e.runner.State()
	require.NotNil(t, st.Next)
	assert.False(t, st.Next.Ready)
	assert.Len(t, e.ota.reg, 2)
}

// 차종이 없는 새 시나리오도 models가 null이 아닌 []로 나가야 화면에서 차종을 고를 수 있다.
func TestNewModelsIsEmptyList(t *testing.T) {
	b, err := json.Marshal(New())
	require.NoError(t, err)
	assert.Contains(t, string(b), `"models":[]`)
}

func TestRunnerPhasePins(t *testing.T) {
	e := newEnv(t)
	type pinCall struct {
		cat, text string
		at        time.Time
	}
	var pins []pinCall
	e.runner.deps.Pin = func(_ context.Context, cat, text string, at time.Time) error {
		pins = append(pins, pinCall{cat, text, at})
		return nil
	}
	ctx := context.Background()
	s := testScenario()
	s.Models[1].HWVersions = nil
	s.StartDelayMinutes = 3
	s.Phases[0].Pins = []PhasePin{
		{At: PinAtStart, Category: "POINT", Text: "1단계 캠페인 시작"},
		{At: PinAtStart, AfterMinutes: 5, Category: "CDN", Text: "Edge 캐시 확인"},
		{At: PinAtDone, Category: "SERVER"},
	}
	require.Empty(t, s.Validate())
	require.NoError(t, e.runner.Start(ctx, "a.campaign", s))
	start := e.now.Add(3 * time.Minute)

	e.runner.Tick(ctx)
	assert.Empty(t, pins, "캠페인 시작 전에는 찍지 않는다")

	e.now = start
	e.runner.Tick(ctx)
	require.Len(t, pins, 1)
	assert.Equal(t, pinCall{"POINT", "1단계 1.1.0 · 1단계 캠페인 시작", start}, pins[0])

	e.now = start.Add(6 * time.Minute)
	e.runner.Tick(ctx)
	require.Len(t, pins, 2)
	assert.Equal(t, start.Add(5*time.Minute), pins[1].at, "핀 시각은 정한 때다")

	e.upgrade(10, "1.1.0")
	e.runner.Tick(ctx)
	e.runner.Tick(ctx)
	require.Len(t, pins, 3, "한 번만 찍는다")
	assert.Equal(t, pinCall{"SERVER", "1단계 1.1.0", e.now}, pins[2])

	s.Phases[0].Pins[0].Category = "X"
	assert.Contains(t, s.Validate(), "1단계 핀의 때·분류가 맞지 않습니다")
}
