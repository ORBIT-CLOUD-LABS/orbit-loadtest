package plan

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleetlayout"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// ParamFirmwareSizeMB는 펌웨어 크기의 안전 한도 이름이다. 그 밖의 한도 이름은 catalog의 값 이름을 쓴다.
const ParamFirmwareSizeMB = "firmwareSizeMb"

// canaryType은 서버와 io의 대상 차량 수를 맞춰 보는 시나리오 종류다.
const canaryType = "canary-phased"

// Config는 실행 전 검사 설정이다. 값은 기준 시험을 돌려 본 뒤 정하므로(#105) 코드에 두지 않는다.
type Config struct {
	// Limits는 값 이름별 안전 한도(최댓값)다. 대상 차량 수는 catalog.ParamVehicles, 장애 대상 수는
	// catalog.ParamMaxTargets, 펌웨어 크기는 ParamFirmwareSizeMB로 본다. 계획이 쓰는 값에 한도가
	// 없으면 거부한다.
	Limits map[string]float64
	// MaxConsecutive는 Claude가 같은 조합을 연속으로 고를 수 있는 횟수다. 0이면 Claude 계획은 모두 걸린다.
	MaxConsecutive int
	// Trial은 `신규` 항목을 쓰는 회차를 줄이는 값이다.
	Trial TrialConfig
}

// State는 검사가 읽는 바깥 상태다. 실행 서버가 io·OTA 서버·Prometheus를 읽어 채운다.
// 읽지 못하면(오류) 그 검사는 걸린 것으로 본다.
type State interface {
	// Unsettled는 앞 회차가 아직 잔잔해지지 않은 이유다(#105 잔잔함 기준). 잔잔하면 빈 문자열이다.
	Unsettled(ctx context.Context) (string, error)
	// OpenCampaigns는 활성 · 일시 중지 캠페인 이름이다.
	OpenCampaigns(ctx context.Context) ([]string, error)
	// CurrentVersions는 묶음 안 대상 차량의 지금 버전(서로 다른 값)이다.
	CurrentVersions(ctx context.Context, fleet string, t Target) ([]string, error)
	// ServerTargetCount는 서버에 등록된 대상 차량 수다(서버 대상 차량 수 조회 API). t.Models는 비어 있지 않다.
	ServerTargetCount(ctx context.Context, t Target) (int, error)
	// IOTargetCount는 io에 켜진 대상 차량 수다.
	IOTargetCount(ctx context.Context, fleet string, t Target) (int, error)
}

// Checker는 계획을 실행 전에 검사한다.
type Checker struct {
	Catalog *catalog.Catalog
	// Layout은 차량 묶음 구성이다. 대상 차량 수를 묶음 기준으로 센다.
	Layout *fleetlayout.Layout
	State  State
	Config Config
}

type problems []Problem

func (p *problems) add(c CheckID, format string, args ...any) {
	*p = append(*p, Problem{Check: c, Message: fmt.Sprintf(format, args...)})
}

func (p *problems) failed(c CheckID, what string, err error) {
	p.add(c, "%s 확인 실패: %v", what, err)
}

// Check는 계획 하나를 검사 9개로 본다. history는 지금까지 돈 회차의 조합(오래된 것부터)이다.
// 걸린 이유를 모두 모아 돌려주고, 하나라도 걸리면 Run을 돌려주지 않는다.
func (c Checker) Check(ctx context.Context, s Submission, history []Combo) Result {
	res := Result{File: s.File, Author: s.Author, Reason: s.Plan.Reason}
	var p problems
	checkFields(s.Plan, &p)

	if n := len(s.Plan.Faults); n > 1 {
		p.add(CheckSingleFault, "한 회차의 장애는 하나입니다(%d개)", n)
	}
	c.checkCluster(ctx, &p)
	c.checkConsecutive(s, history, &p)
	// 목록 항목을 쓸 수 있을 때만 항목에 기대는 검사를 본다. 걸린 이유는 끝에서 검사 순서로 줄 세운다.
	run := c.resolve(s, &p)
	if run != nil {
		c.countTargets(run, &p)
		if run.Trial() {
			run.shrink(c.Config.Trial)
		}
		c.checkVehicleLimit(run, &p)
		c.checkVersion(ctx, run, &p)
		c.checkSafety(run, &p)
		if run.ScenarioType == canaryType {
			c.checkCanary(ctx, run, &p)
		}
	}

	slices.SortStableFunc(p, func(a, b Problem) int { return order(a.Check) - order(b.Check) })
	res.Problems = p
	if len(p) == 0 {
		res.Run = run
	}
	return res
}

var checkOrder = []CheckID{CheckCatalog, CheckTargetCount, CheckVersion, CheckSingleFault, CheckSafety,
	CheckQuiet, CheckCampaigns, CheckCanaryCount, CheckConsecutive}

func order(c CheckID) int { return slices.Index(checkOrder, c) }

// checkFields는 목록과 상관없이 계획 파일만으로 알 수 있는 빈 값을 본다.
func checkFields(pl Plan, p *problems) {
	if strings.TrimSpace(pl.Reason) == "" {
		p.add(CheckCatalog, "고른 이유가 없습니다")
	}
	if strings.TrimSpace(pl.Scenario.Version) == "" {
		p.add(CheckVersion, "목표 버전이 없습니다")
	}
	if pl.Scenario.FirmwareSizeMB <= 0 {
		p.add(CheckCatalog, "펌웨어 크기는 1MB 이상이어야 합니다(%d)", pl.Scenario.FirmwareSizeMB)
	}
	if pl.Scenario.IntervalSec < 0 {
		p.add(CheckCatalog, "간격은 0초 이상이어야 합니다(%d)", pl.Scenario.IntervalSec)
	}
}

// resolve는 계획이 가리키는 항목을 목록에서 찾아 값이 항목 범위 안인지 보고 Run을 만든다.
// 항목을 쓸 수 없으면 nil이다.
func (c Checker) resolve(s Submission, p *problems) *Run {
	pl := s.Plan
	run := &Run{File: s.File, Author: s.Author, Plan: pl, Raw: s.Raw, Combo: pl.Combo()}
	ok := true

	sc, err := c.Catalog.Usable(pl.Scenario.Item)
	switch {
	case err != nil:
		p.add(CheckCatalog, "시나리오: %v", err)
		ok = false
	case sc.Kind != catalog.KindScenario:
		p.add(CheckCatalog, "항목 %s는 시나리오가 아닙니다", sc.ID)
		ok = false
	default:
		run.ScenarioType, run.Fleet = sc.Scenario.Type, sc.Scenario.Fleet
		fleet, _ := c.Catalog.Find(sc.Scenario.Fleet) // Usable이 있는 것을 확인했다
		for _, q := range checkScenarioValues(*sc.Scenario, pl.Scenario.Values) {
			p.add(CheckCatalog, "시나리오 %s: %s", sc.ID, q)
		}
		for _, m := range pl.Scenario.Target.Models {
			if !slices.ContainsFunc(fleet.Fleet.Models, func(fm catalog.FleetModel) bool { return fm.Model == m }) {
				p.add(CheckCatalog, "차종 %s는 시나리오가 쓰는 차량 묶음 %s에 없습니다", m, fleet.ID)
			}
		}
		run.markTrial(sc, *fleet)
	}

	for i, fc := range pl.Faults {
		it, err := c.Catalog.Usable(fc.Item)
		switch {
		case err != nil:
			p.add(CheckCatalog, "장애: %v", err)
			ok = false
			continue
		case it.Kind != catalog.KindFault:
			p.add(CheckCatalog, "항목 %s는 장애가 아닙니다", it.ID)
			ok = false
			continue
		}
		for _, q := range checkFaultChoice(*it.Fault, fc) {
			p.add(CheckCatalog, "장애 %s: %s", it.ID, q)
		}
		if i == 0 {
			f := fc
			run.Fault = &f
			run.markTrial(it)
		}
	}
	if !ok {
		return nil
	}
	return run
}

func (r *Run) markTrial(items ...catalog.Item) {
	for _, it := range items {
		if it.Status == catalog.StatusNew && !slices.Contains(r.TrialItems, it.ID) {
			r.TrialItems = append(r.TrialItems, it.ID)
		}
	}
}

// checkScenarioValues는 시나리오 단계에 범위가 있는 값을 모두 골랐고, 고른 값이 범위 안인지 본다.
func checkScenarioValues(s catalog.Scenario, values map[string]float64) []string {
	ranges := map[string][]catalog.Range{}
	for _, st := range s.Steps {
		for name, r := range st.Values {
			ranges[name] = append(ranges[name], r)
		}
	}
	return checkValues(ranges, values)
}

func checkValues(ranges map[string][]catalog.Range, values map[string]float64) []string {
	var p []string
	for _, name := range slices.Sorted(maps.Keys(values)) {
		rs, ok := ranges[name]
		if !ok {
			p = append(p, fmt.Sprintf("값 %s를 받지 않습니다", name))
			continue
		}
		v := values[name]
		for _, r := range rs {
			if v < r.Min || v > r.Max {
				p = append(p, fmt.Sprintf("값 %s %g는 항목 범위 %g~%g 밖입니다", name, v, r.Min, r.Max))
				break
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(ranges)) {
		if _, ok := values[name]; !ok {
			p = append(p, fmt.Sprintf("값 %s를 고르지 않았습니다", name))
		}
	}
	return p
}

// checkFaultChoice는 고른 대상·값·시각이 장애 항목 안인지 본다.
func checkFaultChoice(st catalog.Step, fc FaultChoice) []string {
	var p []string
	if len(st.Targets) == 0 {
		if len(fc.Targets) > 0 {
			p = append(p, "대상을 받지 않습니다. 차량 장애는 값 vehicles로 차량 수를 고릅니다")
		}
	} else {
		// 목록 검사를 거치지 않은 항목이 와도 장애 스크립트가 받는 수(catalog.MaxInfraFaultTargets)를 넘지 않게 한다
		switch n, limit := len(fc.Targets), min(st.MaxTargets, catalog.MaxInfraFaultTargets); {
		case n == 0:
			p = append(p, "대상을 고르지 않았습니다")
		case n > limit:
			p = append(p, fmt.Sprintf("대상은 %d개까지 고릅니다(%d개)", limit, n))
		}
		seen := map[string]bool{}
		for _, t := range fc.Targets {
			if seen[t] {
				p = append(p, fmt.Sprintf("대상 %s가 두 번 적혀 있습니다", t))
			}
			seen[t] = true
			if !slices.Contains(st.Targets, t) {
				p = append(p, fmt.Sprintf("항목에 없는 대상 %s", t))
			}
		}
	}
	ranges := map[string][]catalog.Range{}
	for name, r := range st.Values {
		ranges[name] = []catalog.Range{r}
	}
	p = append(p, checkValues(ranges, fc.Values)...)
	if st.At != nil && (fc.At < st.At.Min || fc.At > st.At.Max) {
		unit := "분"
		if st.At.From == catalog.AtProgress {
			unit = "%"
		}
		p = append(p, fmt.Sprintf("시각 %g%s: 항목 범위 %g~%g%s 밖입니다", fc.At, unit, st.At.Min, st.At.Max, unit))
	}
	return p
}

// countTargets는 시나리오가 쓰는 차량 묶음 구성으로 대상 조건에 맞는 차량 수를 센다.
// 버전 조건(currentVersionMin·Max)은 구성의 시작 버전으로 센다. 실행 서버는 회차를 시작하기 전에
// 묶음 차량 상태를 지워(fleet 상태 지우기) 시작 버전으로 되돌린다고 본다(#105). 묶음이 꺼져 있어도
// 셀 수 있게 io가 아니라 구성으로 센다.
func (c Checker) countTargets(run *Run, p *problems) {
	n, err := c.LayoutTargetCount(run.Fleet, run.Plan.Scenario.Target)
	if err != nil {
		p.add(CheckTargetCount, "%v", err)
		return
	}
	run.TargetVehicles = n
	run.Vehicles = run.TargetVehicles
	if run.TargetVehicles == 0 {
		p.add(CheckTargetCount, "차량 묶음 %s에 대상 조건에 맞는 차량이 없습니다", run.Fleet)
	}
}

// LayoutTargetCount는 묶음 구성으로 센 묶음 fleetID의 대상 차량 수다. 묶음을 모두 켰을 때 io에 켜질 대상 차량 수다.
func (c Checker) LayoutTargetCount(fleetID string, t Target) (int, error) {
	lf, ok := c.Layout.Find(fleetID)
	if !ok {
		return 0, fmt.Errorf("차량 묶음 %s의 구성이 없습니다", fleetID)
	}
	it, ok := c.Catalog.Find(fleetID)
	if !ok || it.Fleet == nil {
		return 0, fmt.Errorf("목록에 없는 차량 묶음 %s", fleetID)
	}
	groups, err := lf.Groups(*it.Fleet)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, g := range groups {
		if t.matches(g) {
			n += g.Count
		}
	}
	return n, nil
}

// checkVehicleLimit는 이번 회차에 쓸 대상 차량 수(신규 실행이면 줄인 수)가 상한 안인지 본다.
func (c Checker) checkVehicleLimit(run *Run, p *problems) {
	lim, ok := c.Config.Limits[catalog.ParamVehicles]
	switch {
	case !ok:
		p.add(CheckTargetCount, "대상 차량 수 상한이 정해지지 않았습니다")
	case float64(run.Vehicles) > lim:
		p.add(CheckTargetCount, "대상 차량 %d대가 상한 %g대를 넘습니다", run.Vehicles, lim)
	}
}

// checkVersion은 목표 버전이 대상 차량의 지금 버전보다 모두 높은지 본다.
func (c Checker) checkVersion(ctx context.Context, run *Run, p *problems) {
	want := run.Plan.Scenario.Version
	if strings.TrimSpace(want) == "" {
		return // checkFields가 이미 걸렀다
	}
	versions, err := c.State.CurrentVersions(ctx, run.Fleet, run.Plan.Scenario.Target)
	if err != nil {
		p.failed(CheckVersion, "대상 차량의 지금 버전", err)
		return
	}
	for _, v := range versions {
		if scenario.CompareVersions(want, v) <= 0 {
			p.add(CheckVersion, "목표 버전 %s가 대상 차량의 지금 버전 %s보다 높지 않습니다", want, v)
		}
	}
}

func (t Target) matches(g fleetlayout.Group) bool {
	in := func(list []string, v string) bool { return len(list) == 0 || slices.Contains(list, v) }
	if !in(t.Models, g.Model) || !in(t.HWVersions, g.HWVersion) || !in(t.Regions, g.Region) || !in(t.Factories, g.Factory) {
		return false
	}
	if t.CurrentVersionMin != "" && scenario.CompareVersions(g.InitialVersion, t.CurrentVersionMin) < 0 {
		return false
	}
	return t.CurrentVersionMax == "" || scenario.CompareVersions(g.InitialVersion, t.CurrentVersionMax) <= 0
}

// checkSafety는 실제로 돌릴 값(신규 실행이면 줄인 값)이 안전 한도 안인지 본다.
func (c Checker) checkSafety(run *Run, p *problems) {
	limit := func(where, name string, v float64) {
		lim, ok := c.Config.Limits[name]
		switch {
		case !ok:
			p.add(CheckSafety, "%s: 값 %s의 안전 한도가 정해지지 않았습니다", where, name)
		case v > lim:
			p.add(CheckSafety, "%s: 값 %s %g가 안전 한도 %g를 넘습니다", where, name, v, lim)
		}
	}
	sc := run.Plan.Scenario
	limit("시나리오", ParamFirmwareSizeMB, float64(sc.FirmwareSizeMB))
	for _, name := range slices.Sorted(maps.Keys(sc.Values)) {
		limit("시나리오", name, sc.Values[name])
	}
	if f := run.Fault; f != nil {
		for _, name := range slices.Sorted(maps.Keys(f.Values)) {
			limit("장애", name, f.Values[name])
		}
		if len(f.Targets) > 0 {
			limit("장애", catalog.ParamMaxTargets, float64(len(f.Targets)))
		}
	}
	if run.Trial() && (c.Config.Trial.Vehicles <= 0 || c.Config.Trial.FaultDurationSec <= 0) {
		p.add(CheckSafety, "신규 항목(%s)을 줄여 실행할 차량 수·장애 길이가 정해지지 않았습니다", strings.Join(run.TrialItems, ", "))
	}
}

// checkCluster는 앞 회차가 잔잔해졌는지와 남은 캠페인이 없는지 본다.
func (c Checker) checkCluster(ctx context.Context, p *problems) {
	if reason, err := c.State.Unsettled(ctx); err != nil {
		p.failed(CheckQuiet, "앞 회차 잔잔함", err)
	} else if reason != "" {
		p.add(CheckQuiet, "앞 회차가 아직 잔잔해지지 않았습니다: %s", reason)
	}
	if names, err := c.State.OpenCampaigns(ctx); err != nil {
		p.failed(CheckCampaigns, "활성 · 일시 중지 캠페인", err)
	} else if len(names) > 0 {
		p.add(CheckCampaigns, "활성 · 일시 중지 캠페인이 남아 있습니다: %s", strings.Join(names, ", "))
	}
}

// checkCanary는 서버에 등록된 대상 차량 수와 io에 켜진 대상 차량 수가 같은지 본다.
// 다르면 단계 비율이 io 차량 기준과 어긋나 단계 진행을 판정할 수 없다. 서버는 차종을 하나씩 세므로 차종이
// 비었으면(묶음 전체) 시나리오가 캠페인을 등록할 때처럼 묶음의 차종으로 채워 묻는다.
func (c Checker) checkCanary(ctx context.Context, run *Run, p *problems) {
	t := run.Plan.Scenario.Target
	serverTarget := t
	if len(t.Models) == 0 {
		if it, ok := c.Catalog.Find(run.Fleet); ok && it.Fleet != nil {
			for _, m := range it.Fleet.Models {
				serverTarget.Models = append(serverTarget.Models, m.Model)
			}
		}
	}
	server, err := c.State.ServerTargetCount(ctx, serverTarget)
	if err != nil {
		p.failed(CheckCanaryCount, "서버의 대상 차량 수", err)
		return
	}
	onIO, err := c.State.IOTargetCount(ctx, run.Fleet, t)
	if err != nil {
		p.failed(CheckCanaryCount, "io의 켜진 대상 차량 수", err)
		return
	}
	if server != onIO {
		p.add(CheckCanaryCount, "서버에 등록된 대상 차량 %d대와 io에 켜진 대상 차량 %d대가 다릅니다", server, onIO)
	}
}

// checkConsecutive는 Claude가 같은 조합을 연속 상한 넘게 고르지 않았는지 본다. 사람이 쓴 계획은
// 같은 회차를 일부러 다시 돌리는 경우가 있어 세지 않는다(앞 회차로는 센다).
func (c Checker) checkConsecutive(s Submission, history []Combo, p *problems) {
	if s.Author != catalog.AuthorClaude {
		return
	}
	combo := s.Plan.Combo()
	n := 1
	for i := len(history) - 1; i >= 0 && history[i] == combo; i-- {
		n++
	}
	if n > c.Config.MaxConsecutive {
		fault := combo.Fault
		if fault == "" {
			fault = "장애 없음"
		}
		p.add(CheckConsecutive, "같은 조합(%s · %s)을 %d번 연속 고릅니다(상한 %d번)", combo.Scenario, fault, n, c.Config.MaxConsecutive)
	}
}
