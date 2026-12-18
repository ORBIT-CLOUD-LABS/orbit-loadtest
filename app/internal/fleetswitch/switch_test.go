package fleetswitch

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleetlayout"
)

// fakeFleet은 io 묶음을 흉내 낸다. 켜기·띄우기 때 다른 묶음이 켜져 있으면 overlap에 남긴다.
type fakeFleet struct {
	mu       sync.Mutex
	vehicles []fleet.VehicleStatus
	// startStatus는 켜거나 띄운 차량의 상태다. 비면 IDLE이다.
	startStatus string
	calls       []string
	overlap     []string
}

func (f *fakeFleet) Status(context.Context) (fleet.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fleet.Snapshot{Vehicles: append([]fleet.VehicleStatus(nil), f.vehicles...)}, nil
}

func (f *fakeFleet) set(batch, container string) {
	for i := range f.vehicles {
		if f.vehicles[i].Batch == batch {
			f.vehicles[i].Container = container
			f.vehicles[i].Status = f.status()
		}
	}
}

func (f *fakeFleet) status() string {
	if f.startStatus == "" {
		return StatusIdle
	}
	return f.startStatus
}

// title은 묶음 이름에서 차수·번호를 뺀 제목이다(1216-1-Porter2 → Porter).
func title(batch string) string {
	return strings.TrimRight(batch[strings.LastIndex(batch, "-")+1:], "0123456789")
}

func (f *fakeFleet) checkOverlap(batch string) {
	for _, v := range f.vehicles {
		if v.Container == "running" && title(v.Batch) != title(batch) {
			f.overlap = append(f.overlap, batch+" 켜는 중 "+v.Batch+" 켜짐")
			return
		}
	}
}

func (f *fakeFleet) StopBatch(_ context.Context, batch string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "stop "+batch)
	f.set(batch, "exited")
	return nil
}

func (f *fakeFleet) StartBatch(_ context.Context, batch string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "start "+batch)
	f.checkOverlap(batch)
	f.set(batch, "running")
	return nil
}

func (f *fakeFleet) Prepare(_ context.Context, spec fleet.Spec) (fleet.Prepared, error) {
	return fleet.Prepared{Batch: "1216-9-" + spec.Title}, nil
}

func (f *fakeFleet) Launch(_ context.Context, p fleet.Prepared, spec fleet.Spec, _ string, _ func(fleet.Progress)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "launch "+p.Batch)
	f.checkOverlap(p.Batch)
	for i := range spec.Count {
		f.vehicles = append(f.vehicles, fleet.VehicleStatus{ID: fmt.Sprintf("%s-%d", p.Batch, i), Batch: p.Batch, Container: "running", Status: f.status()})
	}
	return nil
}

func addBatch(f *fakeFleet, batch string, n int, container, status string) {
	for i := range n {
		f.vehicles = append(f.vehicles, fleet.VehicleStatus{ID: fmt.Sprintf("%s-%d", batch, i), Batch: batch, Container: container, Status: status})
	}
}

func newSwitcher(t *testing.T, f *fakeFleet) Switcher {
	t.Helper()
	l, err := fleetlayout.Load("../fleetlayout/testdata/layout.json")
	require.NoError(t, err)
	c, err := catalog.Seed()
	require.NoError(t, err)
	return Switcher{Fleet: f, Layout: l, Catalog: c, Wait: 50 * time.Millisecond, Poll: 5 * time.Millisecond, Lock: &fleet.ChangeLock{}}
}

func nolog(string, ...any) {}

func TestEnsureKeepsSameFleetWhenAllIdle(t *testing.T) {
	f := &fakeFleet{}
	addBatch(f, "1216-1-Porter1", 1000, "running", StatusIdle)
	addBatch(f, "1216-1-Porter2", 1000, "running", StatusIdle)
	addBatch(f, "1216-2-FiveModels1", 1000, "exited", StatusIdle)

	require.NoError(t, newSwitcher(t, f).Ensure(context.Background(), "fleet-porter", nolog))
	assert.Empty(t, f.calls)
}

func TestEnsureStopsOtherFleetBeforeStartingTarget(t *testing.T) {
	f := &fakeFleet{}
	addBatch(f, "1216-1-Porter1", 1000, "exited", "")
	addBatch(f, "1216-1-Porter2", 1000, "exited", "")
	addBatch(f, "1216-2-FiveModels1", 1000, "running", StatusIdle)
	addBatch(f, "1216-2-FiveModels2", 1000, "running", StatusIdle)
	addBatch(f, "1216-3-manual", 10, "running", StatusIdle)

	require.NoError(t, newSwitcher(t, f).Ensure(context.Background(), "fleet-porter", nolog))
	assert.Equal(t, []string{
		"stop 1216-2-FiveModels1", "stop 1216-2-FiveModels2", "stop 1216-3-manual",
		"start 1216-1-Porter1", "start 1216-1-Porter2",
	}, f.calls)
	assert.Empty(t, f.overlap)
}

func TestEnsureLaunchesFromLayoutWhenFleetNeverLaunched(t *testing.T) {
	f := &fakeFleet{}
	addBatch(f, "1216-2-FiveModels1", 1000, "running", StatusIdle)

	require.NoError(t, newSwitcher(t, f).Ensure(context.Background(), "fleet-porter", nolog))
	assert.Equal(t, []string{"stop 1216-2-FiveModels1", "launch 1216-9-Porter1", "launch 1216-9-Porter2"}, f.calls)
	assert.Empty(t, f.overlap)
}

func TestEnsureLaunchesOnlyMissingBatchesAfterPartialLaunch(t *testing.T) {
	f := &fakeFleet{}
	addBatch(f, "1216-1-Porter1", 1000, "exited", "")

	require.NoError(t, newSwitcher(t, f).Ensure(context.Background(), "fleet-porter", nolog))
	assert.Equal(t, []string{"launch 1216-9-Porter2", "start 1216-1-Porter1"}, f.calls)
}

func TestEnsureFailsWhenVehiclesDoNotBecomeIdle(t *testing.T) {
	f := &fakeFleet{startStatus: "DOWNLOADING"}
	addBatch(f, "1216-1-Porter1", 1000, "exited", "")
	addBatch(f, "1216-1-Porter2", 1000, "exited", "")

	err := newSwitcher(t, f).Ensure(context.Background(), "fleet-porter", nolog)
	assert.ErrorIs(t, err, ErrNotIdle)
	assert.True(t, strings.Contains(err.Error(), "켜짐 2000/2000대, 대기 상태 0대"), err.Error())
}

func TestEnsureRejectsUnknownFleet(t *testing.T) {
	err := newSwitcher(t, &fakeFleet{}).Ensure(context.Background(), "fleet-none", nolog)
	assert.ErrorContains(t, err, "구성이 없습니다")
}

// 다른 쪽이 묶음 잠금을 잡고 있으면 io를 건드리지 않고, 놓으면 전환한다.
func TestEnsureRefusedWhileLockHeld(t *testing.T) {
	f := &fakeFleet{}
	addBatch(f, "1216-2-FiveModels1", 1000, "running", StatusIdle)
	s := newSwitcher(t, f)
	release, err := s.Lock.TryAcquire("API 차량 띄우기")
	require.NoError(t, err)

	err = s.Ensure(context.Background(), "fleet-porter", nolog)
	require.ErrorIs(t, err, fleet.ErrBusy)
	assert.Empty(t, f.calls)

	release()
	require.NoError(t, s.Ensure(context.Background(), "fleet-porter", nolog))
	assert.NotEmpty(t, f.calls)
	_, err = s.Lock.TryAcquire("API 차량 띄우기")
	require.NoError(t, err, "전환이 끝나면 잠금을 놓는다")
}
