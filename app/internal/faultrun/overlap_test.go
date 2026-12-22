package faultrun

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
)

// cluster는 노드 셋에 orbit-server 파드가 하나씩 있는 가짜 클러스터다. 노드를 끄면 준비된 파드가 하나 줄고,
// 켜면 돌아온다. stuck이면 켜도 돌아오지 않는다.
type cluster struct {
	mu    sync.Mutex
	down  map[string]bool
	stuck bool
	// reject가 있으면 장애 스크립트가 넣기를 거부한다.
	reject error
}

func (c *cluster) StartInfra(_ context.Context, f faults.InfraFault) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reject != nil {
		return "", c.reject
	}
	if c.down == nil {
		c.down = map[string]bool{}
	}
	c.down[f.Target.Name] = true
	return "ok", nil
}

func (c *cluster) RecoverInfra(_ context.Context, f faults.InfraFault) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.stuck {
		delete(c.down, f.Target.Name)
	}
	return "ok", nil
}

func (c *cluster) Read(context.Context, faults.InfraFault) (Snapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Snapshot{Pods: map[string]float64{"orbit-server": float64(3 - len(c.down))}}, nil
}

func newClusterManager(t *testing.T, c *cluster) *Manager {
	t.Helper()
	m := newManager(t, &world{}, &pins{}) // Settle 5초
	m.Injector, m.Signals = c, c
	return m
}

// 같은 클러스터의 노드 둘을 겹쳐 끄면, 먼저 켠 노드는 나중 노드가 켜질 때까지 파드 수가 돌아오지 않는다.
// 기다리는 시간(Settle)을 나중 노드의 복구 짝이 끝난 때부터 다시 재므로 실패로 끝나지 않는다.
func TestSameSideOverlapIsNotedAndSettleRestarts(t *testing.T) {
	m := newClusterManager(t, &cluster{})

	first, err := m.Inject(context.Background(), infra(t, "infra.vm-poweroff", "ota-main-1", 20), "tester")
	require.NoError(t, err)
	second, err := m.Inject(context.Background(), infra(t, "infra.vm-poweroff", "ota-main-2", 120), "tester")
	require.NoError(t, err)
	assert.Equal(t, "같은 쌍 같은 쪽 장애와 겹침: #1 VM 강제 종료 ota-main-1 20초", second.Note)

	first = wait(t, m, first.ID)
	second = wait(t, m, second.ID)
	require.Equal(t, StateDone, first.State, first.Error)
	require.Equal(t, StateDone, second.State, second.Error)
	assert.Equal(t, "같은 쌍 같은 쪽 장애와 겹침: #2 VM 강제 종료 ota-main-2 120초", first.Note)
	assert.Equal(t, first.Note, first.Sheet().Note, "기록지 비고에 남는다")
	assert.True(t, first.RecoveryStarted.Before(second.RecoveryStarted))
	assert.True(t, first.Recovered.After(second.RecoveryStarted), "나중 노드가 켜진 뒤에야 넣기 전으로 돌아온다")
	assert.Greater(t, first.Recovered.Sub(first.RecoveryStarted), m.Settle, "기다리는 시간을 다시 쟀다")
}

// 장애 스크립트가 거부해 들어가지 않은 장애는 겹친 것이 아니므로 앞 장애의 비고에 남기지 않는다.
func TestRejectedFaultLeavesNoOverlapNote(t *testing.T) {
	c := &cluster{}
	m := newClusterManager(t, c)

	first, err := m.Inject(context.Background(), infra(t, "infra.vm-poweroff", "ota-main-1", 20), "tester")
	require.NoError(t, err)
	c.mu.Lock()
	c.reject = exitErr(t, 2)
	c.mu.Unlock()
	second, err := m.Inject(context.Background(), infra(t, "infra.vm-poweroff", "ota-main-2", 20), "tester")
	require.Error(t, err)
	require.Equal(t, StateRejected, second.State)

	assert.NotContains(t, wait(t, m, first.ID).Note, "겹침")
}

// 겹친 장애가 모두 복구 짝을 끝낸 뒤에도 돌아오지 않으면 둘 다 기다리는 시간 뒤 실패로 끝난다.
func TestSameSideOverlapStillFailsWhenNeverRestored(t *testing.T) {
	c := &cluster{}
	m := newClusterManager(t, c)

	first, err := m.Inject(context.Background(), infra(t, "infra.vm-poweroff", "ota-main-1", 20), "tester")
	require.NoError(t, err)
	c.mu.Lock()
	c.stuck = true
	c.mu.Unlock()
	second, err := m.Inject(context.Background(), infra(t, "infra.vm-poweroff", "ota-main-2", 40), "tester")
	require.NoError(t, err)

	first, second = wait(t, m, first.ID), wait(t, m, second.ID)
	assert.Equal(t, StateFailed, first.State)
	assert.Contains(t, first.Error, "원래대로 돌아오지 않음: orbit-server 파드 3 → 1")
	assert.Equal(t, StateFailed, second.State)
	assert.Contains(t, second.Error, "원래대로 돌아오지 않음: orbit-server 파드 2 → 1")
	assert.Len(t, m.Status().BlockedAll, 2)
}

// 쌍이 다르거나 같은 쌍이라도 겹치지 않으면 비고를 남기지 않는다.
func TestNoOverlapNoteAcrossPairs(t *testing.T) {
	m := newClusterManager(t, &cluster{})
	m.Signals = nil

	fw, err := m.Inject(context.Background(), infra(t, "infra.vm-poweroff", "fw-1", 20), "tester")
	require.NoError(t, err)
	node, err := m.Inject(context.Background(), infra(t, "infra.vm-poweroff", "ota-main-1", 20), "tester")
	require.NoError(t, err)
	fw, node = wait(t, m, fw.ID), wait(t, m, node.ID)
	assert.NotContains(t, fw.Note, "겹침")
	assert.NotContains(t, node.Note, "겹침")

	// 앞 장애가 끝난 뒤 같은 쪽에 넣으면 겹친 것이 아니다
	next, err := m.Inject(context.Background(), infra(t, "infra.vm-poweroff", "ota-main-2", 1), "tester")
	require.NoError(t, err)
	assert.NotContains(t, wait(t, m, next.ID).Note, "겹침")
}
