package scenario

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
)

// faultRec는 가짜 장애 넣기가 받은 장애 하나다.
type faultRec struct {
	label, owner string
	at           time.Time
}

// savedState는 실행 상태 파일 대신이다. 저장할 때마다 JSON으로 남겨, 실행기가 뒤에서 바꾸는 값과 섞이지 않는다.
type savedState struct {
	mu sync.Mutex
	b  []byte
}

func (s *savedState) save(st State) error {
	b, err := json.Marshal(st)
	s.mu.Lock()
	s.b = b
	s.mu.Unlock()
	return err
}

func (s *savedState) load(t *testing.T) State {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st State
	require.NoError(t, json.Unmarshal(s.b, &st))
	return st
}

// withFaults는 e의 실행기에 가짜 장애 넣기와 실행 상태 저장을 붙인다.
// err가 nil이 아니면 그 장애는 거부된 것으로 돌려준다.
func withFaults(e *env, err func(f faults.InfraFault) error) (*[]faultRec, *savedState) {
	got := &[]faultRec{}
	saved := &savedState{}
	e.runner.deps.Save = saved.save
	e.runner.deps.Fault = func(_ context.Context, f faults.InfraFault, owner string) error {
		*got = append(*got, faultRec{label: f.Label(), owner: owner, at: e.now})
		if err != nil {
			return err(f)
		}
		return nil
	}
	return got, saved
}

// tickUntil은 15초마다 틱하며 시계를 end까지 돌린다. 틱마다 넣고 있는 장애가 끝나기를 기다린다.
func (e *env) tickUntil(ctx context.Context, end time.Time) {
	for !e.now.Add(15 * time.Second).After(end) {
		e.now = e.now.Add(15 * time.Second)
		e.runner.Tick(ctx)
		e.runner.WaitFaults()
	}
}

func faultScenario() Scenario {
	s := testScenario()
	s.Models[1].HWVersions = nil
	s.Phases[0].Faults = threeFaults()
	return s
}

// 장애 3개를 적은 시나리오를 두 번 실행하면 두 번 모두 단계 시작 기준 같은 때에 같은 장애가 들어간다.
func TestScenarioFaultsSameTimeEachRun(t *testing.T) {
	run := func(start time.Time) []string {
		e := newEnv(t)
		e.now = start
		got, _ := withFaults(e, nil)
		ctx := context.Background()
		require.NoError(t, e.runner.Start(ctx, "a.scenario", faultScenario()))
		base := e.runner.State().Phases[0].StartAt
		e.tickUntil(ctx, start.Add(45*time.Minute))
		var out []string
		for _, g := range *got {
			out = append(out, fmt.Sprintf("%s +%s", g.label, g.at.Sub(base)))
			assert.Equal(t, "시나리오 test · 1단계 장애 "+fmt.Sprint(len(out)), g.owner)
		}
		st := e.runner.State()
		assert.Equal(t, []bool{true, true, true}, st.Phases[0].FaultsSent)
		assert.True(t, logHas(st, "1단계 장애 3 넣음 · 파드 강제 삭제 ota-main/orbit-server"))
		return out
	}
	first := run(time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	second := run(time.Date(2026, 12, 9, 15, 7, 30, 0, time.UTC))
	assert.Equal(t, []string{
		"서비스 멈춤 rp-cdn-2:nginx 300초 +5m0s",
		"VM NIC 끊기 rp-ota-1 180초 +20m0s",
		"파드 강제 삭제 ota-main/orbit-server +35m0s",
	}, first)
	assert.Equal(t, first, second)
}

// 넣기 전에 넣었다고 실행 상태에 남겨, 다시 켜면 같은 장애를 다시 넣지 않는다.
func TestScenarioFaultsNotRepeatedAfterRestart(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var savedAtInject []bool
	got, saved := withFaults(e, nil)
	fault := e.runner.deps.Fault
	e.runner.deps.Fault = func(ctx context.Context, f faults.InfraFault, owner string) error {
		savedAtInject = saved.load(t).Phases[0].FaultsSent
		return fault(ctx, f, owner)
	}
	require.NoError(t, e.runner.Start(ctx, "a.scenario", faultScenario()))
	e.tickUntil(ctx, e.now.Add(9*time.Minute))
	require.Len(t, *got, 1)
	assert.Equal(t, []bool{true, false, false}, savedAtInject, "넣기 전에 저장한다")

	// 다시 켜면 저장한 상태에서 이어 가고, 넣은 장애는 다시 넣지 않는다.
	deps := e.runner.deps
	e.runner = NewRunner(deps, saved.load(t))
	e.tickUntil(ctx, e.now.Add(16*time.Minute))
	require.Len(t, *got, 2)
	assert.Equal(t, "VM NIC 끊기 rp-ota-1 180초", (*got)[1].label)
}

// 앞 장애가 아직 안 풀려 거부되면 건너뛰고 기록하고, 다음 장애는 정한 때에 넣는다.
func TestScenarioFaultsSkipWhenBusy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	got, _ := withFaults(e, func(f faults.InfraFault) error {
		if f.Part.ID == "infra.vm-nic-down" {
			return errors.New("앞 인프라 장애가 아직 끝나지 않았습니다")
		}
		return nil
	})
	require.NoError(t, e.runner.Start(ctx, "a.scenario", faultScenario()))
	e.tickUntil(ctx, e.now.Add(45*time.Minute))
	assert.Len(t, *got, 3)
	st := e.runner.State()
	assert.True(t, logHas(st, "1단계 장애 2 건너뜀 · VM NIC 끊기 rp-ota-1 180초 · 앞 인프라 장애가 아직 끝나지 않았습니다"))
	assert.True(t, logHas(st, "1단계 장애 3 넣음"))
}

// 정한 때보다 많이 늦었거나(앱을 닫았던 동안) 일시 중지 중이면 넣지 않고 건너뛴다.
func TestScenarioFaultsSkipLateAndPaused(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	got, _ := withFaults(e, nil)
	require.NoError(t, e.runner.Start(ctx, "a.scenario", faultScenario()))
	base := e.runner.State().Phases[0].StartAt

	e.now = base.Add(10 * time.Minute)
	e.runner.Tick(ctx)
	e.runner.WaitFaults()
	assert.Empty(t, *got)
	assert.True(t, logHas(e.runner.State(), "1단계 장애 1 건너뜀 · 서비스 멈춤 rp-cdn-2:nginx 300초 · 정한 때"))

	require.NoError(t, e.runner.Pause(ctx))
	e.tickUntil(ctx, base.Add(21*time.Minute))
	assert.Empty(t, *got)
	assert.True(t, logHas(e.runner.State(), "1단계 장애 2 건너뜀 · VM NIC 끊기 rp-ota-1 180초 · 일시 중지 중"))
}

// 겹치는 장애를 적은 시나리오는 실행 전에 막히고, 장애 넣기가 없으면 장애 있는 시나리오를 시작하지 않는다.
func TestScenarioFaultsBlockedBeforeRun(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	s := faultScenario()
	s.Phases[0].Faults[1] = NewFault("infra.vm-nic-down", "rp-ota-1", 7, 180)
	err := e.runner.Start(ctx, "a.scenario", s)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "1단계 장애 1(서비스 멈춤 rp-cdn-2:nginx 300초)와 장애 2(VM NIC 끊기 rp-ota-1 180초)의 시간이 겹칩니다")
	assert.Empty(t, e.ota.reg)

	err = e.runner.Start(ctx, "a.scenario", faultScenario())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "장애 넣기가 연결되지 않아")
	assert.Empty(t, e.ota.reg)
}

// 일정 부하는 유지 구간 시작 기준으로 넣는다.
func TestSteadyFaultsAtHoldStart(t *testing.T) {
	e, s, _ := steadyEnv(t)
	ctx := context.Background()
	got, _ := withFaults(e, nil)
	s.Steady.Faults = []catalog.Step{
		NewFault("infra.service-stop", "rp-cdn-2:nginx", 1, 30),
		NewFault("infra.vm-nic-down", "rp-ota-1", 3, 30),
	}
	require.NoError(t, e.runner.Start(ctx, "s.scenario", s))
	hold := e.runner.State().Steady.Sections[1].Start
	e.tickUntil(ctx, e.now.Add(10*time.Minute))
	require.Len(t, *got, 2)
	assert.Equal(t, hold.Add(time.Minute), (*got)[0].at)
	assert.Equal(t, hold.Add(3*time.Minute), (*got)[1].at)
	assert.Equal(t, "시나리오 steady · 유지 구간 장애 2", (*got)[1].owner)
	assert.Equal(t, []bool{true, true}, e.runner.State().Steady.FaultsSent)
}
