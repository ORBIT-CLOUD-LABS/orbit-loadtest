// Package fleetswitch는 상시 시험이 쓰는 차량 묶음(목록의 fleet 항목)을 io에 하나만 켜 두는 전환이다.
//
// 시나리오가 쓰는 묶음이 지금 켜진 묶음과 다르면 켜진 묶음을 먼저 끄고, 다음 묶음을 켠 뒤(없으면
// 구성 파일대로 띄운 뒤) 묶음의 차량이 모두 켜져 대기 상태(IDLE)가 될 때까지 기다린다. 끄기를 먼저
// 확인한 다음에 켜므로 두 묶음이 함께 켜진 순간이 없다. 같은 묶음이 이미 모두 대기 상태면 바꾸지 않는다.
package fleetswitch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleetlayout"
)

// StatusIdle은 업데이트를 받지 않고 기다리는 에이전트 상태다.
const StatusIdle = "IDLE"

// Fleet은 io 묶음 다루기다. *fleet.Manager가 채운다.
type Fleet interface {
	Status(ctx context.Context) (fleet.Snapshot, error)
	StopBatch(ctx context.Context, batch string) error
	StartBatch(ctx context.Context, batch string) error
	Prepare(ctx context.Context, spec fleet.Spec) (fleet.Prepared, error)
	Launch(ctx context.Context, p fleet.Prepared, spec fleet.Spec, annotationID string, onProgress func(fleet.Progress)) error
}

// ErrNotIdle은 정한 시간 안에 묶음의 차량이 모두 켜져 대기 상태가 되지 않았을 때다. 회차를 시작하지 않는다.
var ErrNotIdle = errors.New("차량 묶음이 정한 시간 안에 대기 상태가 되지 않았습니다")

// Switcher는 차량 묶음 전환이다.
type Switcher struct {
	Fleet   Fleet
	Layout  *fleetlayout.Layout
	Catalog *catalog.Catalog
	// Wait는 켠 묶음이 모두 대기 상태가 되기를 기다리는 시간이다. Poll은 그 사이 현황을 다시 읽는 간격이다.
	Wait, Poll time.Duration
	// Lock은 io 차량 묶음 잠금이다. 전환하는 동안 잡아 API 띄우기·시나리오 작업과 겹치지 않게 한다.
	Lock *fleet.ChangeLock
}

// lockHolder는 전환이 잠금을 잡을 때 남기는 설명이다.
const lockHolder = "일정의 차량 묶음 전환"

// batchState는 io 묶음 하나의 차량 수다.
type batchState struct {
	name    string
	fleetID string // 구성으로 띄우지 않은 묶음은 비어 있다
	running int
	stopped int
}

func (s Switcher) batches(snap fleet.Snapshot) []batchState {
	var out []batchState
	for _, v := range snap.Vehicles {
		i := slices.IndexFunc(out, func(b batchState) bool { return b.name == v.Batch })
		if i < 0 {
			id, _ := s.Layout.FleetOf(v.Batch)
			out = append(out, batchState{name: v.Batch, fleetID: id})
			i = len(out) - 1
		}
		if v.Container == "running" {
			out[i].running++
		} else {
			out[i].stopped++
		}
	}
	return out
}

// readiness는 fleetID 묶음의 켜진 차량 수와 그 가운데 대기 상태인 수, 다른 묶음의 켜진 차량 수다.
func (s Switcher) readiness(snap fleet.Snapshot, fleetID string) (running, idle, others int) {
	for _, v := range snap.Vehicles {
		if v.Container != "running" {
			continue
		}
		if id, _ := s.Layout.FleetOf(v.Batch); id != fleetID {
			others++
			continue
		}
		running++
		if v.Status == StatusIdle {
			idle++
		}
	}
	return running, idle, others
}

// Ensure는 fleetID 묶음만 켜져 있고 그 차량이 모두 대기 상태가 되게 한다. 구성으로 띄우지 않은 묶음도
// 켜져 있으면 끈다(시험 밖 차량이 부하에 섞이지 않게). Wait 안에 대기 상태가 되지 않으면 ErrNotIdle이다.
// 다른 쪽이 묶음 잠금을 잡고 있으면 io를 건드리지 않고 fleet.ErrBusy다.
func (s Switcher) Ensure(ctx context.Context, fleetID string, logf func(string, ...any)) error {
	release, err := s.Lock.TryAcquire(lockHolder)
	if err != nil {
		return err
	}
	defer release()
	lf, ok := s.Layout.Find(fleetID)
	if !ok {
		return fmt.Errorf("차량 묶음 %s의 구성이 없습니다", fleetID)
	}
	it, ok := s.Catalog.Find(fleetID)
	if !ok || it.Kind != catalog.KindFleet || it.Fleet == nil {
		return fmt.Errorf("목록에 없는 차량 묶음 %s", fleetID)
	}
	total := it.Fleet.Total()
	snap, err := s.Fleet.Status(ctx)
	if err != nil {
		return fmt.Errorf("io 차량 현황: %w", err)
	}
	if running, idle, others := s.readiness(snap, fleetID); others == 0 && running == total && idle == total {
		return nil // 같은 묶음이 이미 켜져 대기 중이면 바꾸지 않는다
	}

	stopped := false
	for _, b := range s.batches(snap) {
		if b.fleetID == fleetID || b.running == 0 {
			continue
		}
		logf("차량 묶음 전환: %s 끄기 (켜진 차량 %d대)", b.name, b.running)
		if err := s.Fleet.StopBatch(ctx, b.name); err != nil {
			return fmt.Errorf("묶음 %s 끄기: %w", b.name, err)
		}
		stopped = true
	}
	// 끈 묶음이 있으면 모두 꺼진 것을 확인한 뒤에 켠다. 두 묶음이 함께 켜진 순간이 없어야 한다.
	if stopped {
		if snap, err = s.Fleet.Status(ctx); err != nil {
			return fmt.Errorf("io 차량 현황: %w", err)
		}
		if _, _, others := s.readiness(snap, fleetID); others > 0 {
			return fmt.Errorf("다른 묶음의 차량 %d대가 아직 켜져 있어 %s를 켜지 않습니다", others, fleetID)
		}
	}

	mine := slices.DeleteFunc(s.batches(snap), func(b batchState) bool { return b.fleetID != fleetID })
	// 앞서 띄우다 중간에 멈췄으면 일부 시작 버전 묶음만 있으므로, 없는 묶음만 마저 띄운다.
	launched := make(map[string]bool, len(mine))
	for _, b := range mine {
		if parts := strings.SplitN(b.name, "-", 3); len(parts) == 3 {
			launched[parts[2]] = true
		}
	}
	if err := s.launch(ctx, lf, *it.Fleet, launched, logf); err != nil {
		return err
	}
	for _, b := range mine {
		if b.stopped == 0 {
			continue
		}
		logf("차량 묶음 전환: %s 켜기 (꺼진 차량 %d대)", b.name, b.stopped)
		if err := s.Fleet.StartBatch(ctx, b.name); err != nil {
			return fmt.Errorf("묶음 %s 켜기: %w", b.name, err)
		}
	}
	return s.waitIdle(ctx, fleetID, total, logf)
}

// launch는 구성 파일대로 묶음을 띄운다. launched에 제목이 있는(이미 띄운) 묶음은 건너뛴다.
func (s Switcher) launch(ctx context.Context, lf fleetlayout.Fleet, cf catalog.Fleet, launched map[string]bool, logf func(string, ...any)) error {
	specs, err := lf.Specs(cf)
	if err != nil {
		return err
	}
	for _, spec := range specs {
		if launched[spec.Title] {
			continue
		}
		p, err := s.Fleet.Prepare(ctx, spec)
		if err != nil {
			return fmt.Errorf("묶음 %s 띄우기 준비: %w", spec.Title, err)
		}
		logf("차량 묶음 전환: %s 띄우기 (%d대, 시작 버전 %s)", p.Batch, spec.Count, spec.InitialVersion)
		if err := s.Fleet.Launch(ctx, p, spec, "", func(fleet.Progress) {}); err != nil {
			return fmt.Errorf("묶음 %s 띄우기: %w", p.Batch, err)
		}
	}
	return nil
}

// waitIdle은 fleetID 묶음의 차량 total대가 모두 켜져 대기 상태가 될 때까지 기다린다.
func (s Switcher) waitIdle(ctx context.Context, fleetID string, total int, logf func(string, ...any)) error {
	deadline := time.Now().Add(s.Wait)
	poll := s.Poll
	if poll <= 0 {
		poll = 5 * time.Second
	}
	for {
		snap, err := s.Fleet.Status(ctx)
		if err != nil {
			return fmt.Errorf("io 차량 현황: %w", err)
		}
		running, idle, others := s.readiness(snap, fleetID)
		switch {
		case others > 0:
			return fmt.Errorf("다른 묶음의 차량 %d대가 켜졌습니다", others)
		case running == total && idle == total:
			logf("차량 묶음 %s %d대 모두 대기 상태", fleetID, total)
			return nil
		case !time.Now().Before(deadline):
			return fmt.Errorf("%w: %s %s 안에 켜짐 %d/%d대, 대기 상태 %d대", ErrNotIdle, fleetID, s.Wait, running, total, idle)
		}
		t := time.NewTimer(min(poll, time.Until(deadline)))
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}
