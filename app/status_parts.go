package main

import (
	"context"
	"slices"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
)

// StatusFor는 parts에 든 현황 조각만 io에서 읽고, 나머지 조각은 마지막으로 읽은
// 내용으로 채운 현황이다. 화면마다 필요한 조각만 부르게 해 io 부담을 줄인다.
// parts가 비면 전체를 읽는다. io 조각(자원·접속한 앱·주기 지정)은 가벼워 늘 읽는다.
func (a *App) StatusFor(parts []string) (fleet.Snapshot, error) {
	want := normalizeParts(parts)
	a.statusMu.Lock()
	defer a.statusMu.Unlock()
	ctx, cancel := context.WithTimeout(a.ctx, 90*time.Second)
	defer cancel()
	out, err := a.runner().Run(ctx, fleet.StatusPartsScript(a.config().DockerCLIImage, want))
	if err != nil {
		return fleet.Snapshot{}, err
	}
	got := fleet.SplitSections(out)
	if a.sections == nil {
		a.sections, a.partsAt = map[string]string{}, map[string]time.Time{}
	}
	now := time.Now()
	for _, p := range want {
		for _, sec := range fleet.PartSections[p] {
			a.sections[sec] = got[sec] // 읽었는데 없는 구역은 빈 값으로 바꾼다
		}
		a.partsAt[p] = now
	}
	s := fleet.ParseStatus(fleet.JoinSections(a.sections))
	s.PartsAt = map[string]int64{}
	for p, t := range a.partsAt {
		s.PartsAt[p] = t.UnixMilli()
	}
	a.mu.Lock()
	a.lastStatus = s
	// 시나리오 실행기는 차량 상태가 새것인지만 본다. 차량 조각을 둘 다 읽었을 때만 새로 고친 것으로 친다.
	if slices.Contains(want, fleet.PartVehicles) && slices.Contains(want, fleet.PartStates) {
		a.lastStatusAt = now
	}
	a.mu.Unlock()
	return s, nil
}

// normalizeParts는 알 수 없는 이름을 빼고 io 조각을 더한다. 비면 전체다.
func normalizeParts(parts []string) []string {
	if len(parts) == 0 {
		return fleet.AllParts
	}
	out := []string{fleet.PartIO}
	for _, p := range fleet.AllParts {
		if p != fleet.PartIO && slices.Contains(parts, p) {
			out = append(out, p)
		}
	}
	return out
}
