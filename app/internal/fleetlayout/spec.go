package fleetlayout

import (
	"fmt"
	"strconv"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
)

// Specs는 차량 묶음 하나를 띄우는 io 묶음 값들을 만든다. fleet.Spec은 시작 버전을 하나만 받으므로
// 시작 버전마다 io 묶음을 하나씩 만들고, 그 안에서 차종·HW 버전·공장을 비율로 섞는다.
// 묶음 이름의 제목은 Title 뒤에 번호(1부터, 시작 버전 순서)를 붙인다.
func (f Fleet) Specs(cf catalog.Fleet) ([]fleet.Spec, error) {
	all, err := f.Groups(cf)
	if err != nil {
		return nil, err
	}
	byVersion := map[string][]Group{}
	var versions []string
	for _, g := range all {
		if _, ok := byVersion[g.InitialVersion]; !ok {
			versions = append(versions, g.InitialVersion)
		}
		byVersion[g.InitialVersion] = append(byVersion[g.InitialVersion], g)
	}
	if len(versions) == 0 {
		return nil, fmt.Errorf("차량 묶음 %s에 띄울 차량이 없습니다", f.ID)
	}
	var specs []fleet.Spec
	for i, v := range versions {
		groups := byVersion[v]
		total := 0
		for _, g := range groups {
			total += g.Count
		}
		mix := make([]fleet.MixEntry, 0, len(groups))
		for _, g := range groups {
			// 띄우기는 비율(정수 %)로 나누므로, 비율로 정확히 나타낼 수 없으면 대수가 어긋난다.
			if g.Count*100%total != 0 {
				return nil, fmt.Errorf("차량 묶음 %s 시작 버전 %s: %s %s %s %d대는 %d대 가운데 정수 비율이 아닙니다",
					f.ID, v, g.Model, g.HWVersion, g.Factory, g.Count, total)
			}
			mix = append(mix, fleet.MixEntry{Model: g.Model, HWVersion: g.HWVersion, Region: g.Region, Factory: g.Factory, Percent: g.Count * 100 / total})
		}
		s := fleet.Spec{
			Title:               f.Title + strconv.Itoa(i+1),
			Count:               total,
			AgentVersion:        f.Launch.AgentVersion,
			Mix:                 mix,
			InitialVersion:      v,
			CheckInInterval:     f.Launch.CheckInInterval,
			LocationMode:        fleet.LocationFixed,
			RatePerSecond:       f.Launch.RatePerSecond,
			Phases:              f.Launch.Phases,
			PhaseLoadPercent:    f.Launch.PhaseLoadPercent,
			MemoryMB:            f.Launch.MemoryMB,
			CPUs:                f.Launch.CPUs,
			InstallDelaySeconds: f.Launch.InstallDelaySeconds,
		}
		if err := s.Validate(); err != nil {
			return nil, fmt.Errorf("차량 묶음 %s 시작 버전 %s: %w", f.ID, v, err)
		}
		specs = append(specs, s)
	}
	return specs, nil
}
