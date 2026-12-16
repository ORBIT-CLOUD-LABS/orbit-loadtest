package schedule

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleetlayout"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/plan"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// round는 큐에 넣을 회차 하나다.
type round struct {
	track Track
	title string
	fleet string
	// vehicles는 안전 한도(처리량)로 보는 대상 차량 수다.
	vehicles int
	job      runserver.ScenarioJob
	// plan·planPath·sub는 상시 시험 회차의 계획, 파일 경로, 읽은 계획 파일이다(묶음을 켠 뒤 다시 검사한다).
	plan     *plan.Run
	planPath string
	sub      plan.Submission
}

// baselineRound는 기준 시험 회차 r을 자동 회차 작업으로 만든다. 대상 차량 수는 묶음 전체로 본다.
func baselineRound(c Config, cat *catalog.Catalog, r BaselineRound) (round, error) {
	s, err := scenario.Load(filepath.Join(c.Baseline.Dir, r.File))
	if err != nil {
		return round{}, err
	}
	fillSteadyVersions(&s)
	if p := s.Validate(); len(p) > 0 {
		return round{}, fmt.Errorf("시나리오 %s 확인 필요: %s", r.File, strings.Join(p, ", "))
	}
	it, ok := cat.Find(r.Fleet)
	if !ok || it.Kind != catalog.KindFleet || it.Fleet == nil {
		return round{}, fmt.Errorf("목록에 없는 차량 묶음 %s", r.Fleet)
	}
	return round{
		track: TrackBaseline, title: "기준 시험 · " + r.File, fleet: r.Fleet, vehicles: it.Fleet.Total(),
		job: runserver.ScenarioJob{
			File: r.File, Scenario: s, Auto: &runserver.AutoRound{SizeMB: r.FirmwareSizeMB}, TimeoutMinutes: c.RoundTimeoutMinutes,
		},
	}, nil
}

// standingRound는 검사를 통과한 계획을 자동 회차 작업으로 만든다. 시나리오는 항목별 틀(<항목 ID>.scenario)에
// 계획 값(대상, 간격, 단계 값)을 넣어 만든다. 목표 버전은 자동 회차가 차량의 지금 버전에서 정하므로 쓰지 않는다.
func standingRound(c Config, cat *catalog.Catalog, layout *fleetlayout.Layout, run *plan.Run, path string) (round, error) {
	sc := run.Plan.Scenario
	if sc.Target.CurrentVersionMin != "" || sc.Target.CurrentVersionMax != "" {
		// 캠페인 대상 조건에 버전 범위가 없어, 검사에서 센 것보다 많은 차량이 받을 수 있다.
		return round{}, fmt.Errorf("대상 버전 조건(currentVersionMin·Max)은 아직 실행 서버가 캠페인에 넣지 못합니다")
	}
	file := sc.Item + ".scenario"
	s, err := scenario.Load(filepath.Join(c.Standing.ScenarioDir, file))
	if err != nil {
		return round{}, fmt.Errorf("시나리오 항목 %s의 틀: %w", sc.Item, err)
	}
	if s.HasFaults() {
		// 상시 시험의 장애는 계획(검사·안전 한도·같은 조합 상한을 거친 것)으로만 넣는다. 틀에 적은 장애는
		// 그 검사를 거치지 않고, 계획 장애와 한 회차에 겹치면 한 회차 장애 하나 원칙도 깨진다.
		return round{}, fmt.Errorf("틀 %s에 시나리오 장애가 있습니다. 상시 시험의 장애는 계획의 faults로 넣습니다", file)
	}
	if s.Models, err = targetModels(cat, layout, run); err != nil {
		return round{}, err
	}
	if sc.IntervalSec > 0 {
		if s.Kind != scenario.KindSteady {
			return round{}, fmt.Errorf("틀 %s는 일정 부하가 아니라 간격을 받지 않습니다", file)
		}
		s.Steady.IntervalSeconds = sc.IntervalSec
	}
	if err := applyValues(&s, sc.Values); err != nil {
		return round{}, fmt.Errorf("틀 %s: %w", file, err)
	}
	fillSteadyVersions(&s)
	s.Title = fmt.Sprintf("%s · %s", s.Title, run.File)
	if p := s.Validate(); len(p) > 0 {
		return round{}, fmt.Errorf("계획 %s로 만든 시나리오 확인 필요: %s", run.File, strings.Join(p, ", "))
	}
	job := runserver.ScenarioJob{
		File: run.File, Scenario: s, Auto: &runserver.AutoRound{SizeMB: sc.FirmwareSizeMB}, TimeoutMinutes: c.RoundTimeoutMinutes,
	}
	if f := run.Fault; f != nil {
		it, ok := cat.Find(f.Item)
		if !ok || it.Fault == nil {
			return round{}, fmt.Errorf("목록에 없는 장애 항목 %s", f.Item)
		}
		from := catalog.AtStart
		if it.Fault.At != nil {
			from = it.Fault.At.From
		}
		job.Fault = &runserver.RoundFault{
			Item: f.Item, Part: it.Fault.Part, Targets: slices.Clone(f.Targets), Values: maps.Clone(f.Values), At: f.At, From: from,
		}
	}
	title := "상시 시험 · " + run.Combo.Scenario
	if run.Combo.Fault != "" {
		title += " · " + run.Combo.Fault
	}
	return round{track: TrackStanding, title: title, fleet: run.Fleet, vehicles: run.Vehicles, job: job, plan: run, planPath: path}, nil
}

// targetModels는 계획의 대상 조건을 시나리오 대상 차종으로 바꾼다. 신규 항목이라 대상 차량 수를 줄여야 하면
// 차종마다 HW 버전·공장 조합 하나씩만 골라 줄인 수 안에 들게 한다(캠페인 대상 조건은 차종마다 목록의 곱이라
// 조합을 하나만 고르면 센 수와 맞는다). 줄였으면 run.Vehicles를 실제로 고른 대수로 바꾼다.
func targetModels(cat *catalog.Catalog, layout *fleetlayout.Layout, run *plan.Run) ([]scenario.ModelTarget, error) {
	t := run.Plan.Scenario.Target
	it, ok := cat.Find(run.Fleet)
	if !ok || it.Fleet == nil {
		return nil, fmt.Errorf("목록에 없는 차량 묶음 %s", run.Fleet)
	}
	models := t.Models
	if len(models) == 0 {
		for _, m := range it.Fleet.Models {
			models = append(models, m.Model)
		}
	}
	if run.Vehicles >= run.TargetVehicles {
		out := make([]scenario.ModelTarget, 0, len(models))
		for _, m := range models {
			out = append(out, scenario.ModelTarget{Model: m, HWVersions: t.HWVersions, Regions: t.Regions, Factories: t.Factories})
		}
		return out, nil
	}

	lf, ok := layout.Find(run.Fleet)
	if !ok {
		return nil, fmt.Errorf("차량 묶음 %s의 구성이 없습니다", run.Fleet)
	}
	groups, err := lf.Groups(*it.Fleet)
	if err != nil {
		return nil, err
	}
	in := func(list []string, s string) bool { return len(list) == 0 || slices.Contains(list, s) }
	type combo struct{ hw, factory string }
	var out []scenario.ModelTarget
	total := 0
	for _, m := range models {
		counts := map[combo]int{}
		var order []combo
		for _, g := range groups {
			if g.Model != m || !in(t.HWVersions, g.HWVersion) || !in(t.Factories, g.Factory) || !in(t.Regions, g.Region) {
				continue
			}
			k := combo{g.HWVersion, g.Factory}
			if _, seen := counts[k]; !seen {
				order = append(order, k)
			}
			counts[k] += g.Count
		}
		if len(order) == 0 {
			continue
		}
		k := order[0]
		if total+counts[k] > run.Vehicles {
			break
		}
		total += counts[k]
		out = append(out, scenario.ModelTarget{Model: m, HWVersions: []string{k.hw}, Regions: t.Regions, Factories: []string{k.factory}})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("신규 실행 차량 수 %d대 안에 드는 차종·HW 버전·공장 조합이 없습니다", run.Vehicles)
	}
	run.Vehicles = total
	return out, nil
}

// applyValues는 계획의 시나리오 단계 값을 틀에 넣는다. phases는 단계 수(틀의 앞에서부터 그만큼),
// overlapPercent는 둘째 단계부터의 겹쳐 시작 비율이다. 틀에 넣지 못하는 값은 오류다.
func applyValues(s *scenario.Scenario, values map[string]float64) error {
	for _, name := range slices.Sorted(maps.Keys(values)) {
		v := values[name]
		switch name {
		case catalog.ParamPhases:
			n := int(v)
			if s.Kind == scenario.KindSteady || n < 1 || n > len(s.Phases) {
				return fmt.Errorf("단계 %d개를 만들 수 없습니다(틀의 단계 %d개)", n, len(s.Phases))
			}
			s.Phases = s.Phases[:n]
		case catalog.ParamOverlapPercent:
			for i := 1; i < len(s.Phases); i++ {
				s.Phases[i].Start.Mode, s.Phases[i].Start.OverlapPercent = scenario.StartOverlap, int(v)
			}
		default:
			return fmt.Errorf("값 %s를 시나리오에 넣지 못합니다", name)
		}
	}
	return nil
}

// fillSteadyVersions는 일정 부하의 버전 목록을 필요한 수만큼 채운다. 자동 회차는 시나리오에 적은 버전을 쓰지 않고
// 차량의 지금 버전에서 다시 정하므로 값은 자리만 채운다. 차종 수·간격이 바뀌면 필요한 수도 바뀐다.
func fillSteadyVersions(s *scenario.Scenario) {
	if s.Kind == scenario.KindSteady {
		s.Steady.Versions = nextVersions(s.BaseVersion, s.VersionsNeeded())
	}
}

// nextVersions는 base 뒤로 패치 자리를 하나씩 올린 버전 n개다. base를 읽지 못하면 1.0.0 뒤로 만든다.
func nextVersions(base string, n int) []string {
	if _, ok := runserver.PatchUp(base, 0); !ok {
		base = "1.0.0"
	}
	out := make([]string, n)
	for i := range out {
		out[i], _ = runserver.PatchUp(base, i+1)
	}
	return out
}

// campaignsAtOnce는 시나리오가 한꺼번에 켜 두는 캠페인 수다. 단계별 배포는 차종마다 단계 하나(겹쳐 시작하면 둘),
// 일정 부하는 캠페인 기간(DurationMinutes) 동안 겹치는 캠페인이 가장 많을 때다.
func campaignsAtOnce(s scenario.Scenario) int {
	if s.Kind == scenario.KindSteady {
		starts := s.Steady.Plan()
		d := time.Duration(s.DurationMinutes) * time.Minute
		most := 0
		for _, t := range starts {
			n := 0
			for _, u := range starts {
				if u <= t && t < u+d {
					n++
				}
			}
			most = max(most, n)
		}
		return most
	}
	per := 1
	if slices.ContainsFunc(s.Phases, func(p scenario.Phase) bool { return p.Start.Mode == scenario.StartOverlap }) {
		per = 2
	}
	return len(s.Models) * per
}

// limitProblems는 회차가 안전 한도(처리량·장애 길이·펌웨어 크기·동시 캠페인 수) 안인지 본다.
// 정하지 않은 한도는 넘은 것으로 본다.
func limitProblems(l Limits, r round) []string {
	var p []string
	check := func(what, name string, v float64) {
		lim, ok := l.Values[name]
		switch {
		case !ok:
			p = append(p, fmt.Sprintf("%s 한도(%s)가 정해지지 않았습니다", what, name))
		case v > lim:
			p = append(p, fmt.Sprintf("%s %g가 한도 %g를 넘습니다", what, v, lim))
		}
	}
	check("대상 차량 수", catalog.ParamVehicles, float64(r.vehicles))
	if r.job.Auto != nil {
		check("펌웨어 크기(MB)", plan.ParamFirmwareSizeMB, float64(r.job.Auto.SizeMB))
	}
	if f := r.job.Fault; f != nil {
		check("장애 길이(초)", catalog.ParamDurationSec, f.Values[catalog.ParamDurationSec])
	}
	switch n := campaignsAtOnce(r.job.Scenario); {
	case l.CampaignsAtOnce <= 0:
		p = append(p, "동시 캠페인 수 한도(campaignsAtOnce)가 정해지지 않았습니다")
	case n > l.CampaignsAtOnce:
		p = append(p, fmt.Sprintf("동시 캠페인 %d개가 한도 %d개를 넘습니다", n, l.CampaignsAtOnce))
	}
	return p
}
