package catalog

import (
	"fmt"
	"math"
	"regexp"
	"strings"
)

// idPattern은 항목 ID 형식이다. 계획 파일이 이 ID로 항목을 가리킨다.
var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// checkDefinition은 항목 내용이 코드의 부품·대상으로 만들 수 있는지 본다. 안전 한도는 보지 않는다.
func (c *Catalog) checkDefinition(id string, d Definition) []string {
	var p []string
	if !idPattern.MatchString(id) {
		p = append(p, fmt.Sprintf("항목 ID %q는 영문 소문자·숫자·하이픈 1~64자여야 합니다", id))
	}
	set := 0
	for _, has := range []bool{d.Scenario != nil, d.Fleet != nil, d.Fault != nil} {
		if has {
			set++
		}
	}
	if set != 1 {
		return append(p, "scenario, fleet, fault 가운데 하나만 적습니다")
	}
	switch d.Kind {
	case KindScenario:
		if d.Scenario == nil {
			return append(p, "kind가 scenario인데 scenario가 없습니다")
		}
		p = append(p, c.checkScenario(*d.Scenario)...)
	case KindFleet:
		if d.Fleet == nil {
			return append(p, "kind가 fleet인데 fleet이 없습니다")
		}
		p = append(p, checkFleet(*d.Fleet)...)
	case KindFault:
		if d.Fault == nil {
			return append(p, "kind가 fault인데 fault가 없습니다")
		}
		p = append(p, checkFault(*d.Fault)...)
	default:
		p = append(p, fmt.Sprintf("모르는 항목 갈래 %q", d.Kind))
	}
	return p
}

func (c *Catalog) checkScenario(s Scenario) []string {
	var p []string
	if _, ok := ScenarioTypes[s.Type]; !ok {
		p = append(p, fmt.Sprintf("코드에 없는 시나리오 종류 %q", s.Type))
	}
	if f, ok := c.Find(s.Fleet); !ok || f.Kind != KindFleet {
		p = append(p, fmt.Sprintf("목록에 없는 차량 묶음 %q", s.Fleet))
	} else if f.Status == StatusDisabled {
		p = append(p, fmt.Sprintf("차량 묶음 %s는 %s입니다", s.Fleet, f.Status.Label()))
	}
	for i, st := range s.Steps {
		var q []string
		part, ok := FindPart(st.Part)
		switch {
		case !ok:
			q = []string{unknownPart(st)}
		case part.Kind != PartCampaign:
			q = []string{fmt.Sprintf("시나리오 단계는 캠페인 동작만 씁니다(%s). 장애는 장애 항목으로 따로 둡니다", st.Part)}
		default:
			q = checkStep(part, st)
		}
		for _, x := range q {
			p = append(p, fmt.Sprintf("단계 %d: %s", i+1, x))
		}
	}
	return p
}

func checkFleet(f Fleet) []string {
	var p []string
	if len(f.Models) == 0 {
		p = append(p, "차량 묶음에 차종이 없습니다")
	}
	seen := map[string]bool{}
	for _, m := range f.Models {
		name := strings.TrimSpace(m.Model)
		if name == "" {
			p = append(p, "이름 없는 차종이 있습니다")
		} else if seen[name] {
			p = append(p, fmt.Sprintf("차종 %s가 두 번 있습니다", name))
		}
		seen[name] = true
		if m.Count <= 0 {
			p = append(p, fmt.Sprintf("차종 %s의 차량 수는 1대 이상이어야 합니다", name))
		}
	}
	return p
}

func checkFault(st Step) []string {
	part, ok := FindPart(st.Part)
	if !ok {
		return []string{unknownPart(st)}
	}
	if part.Kind == PartRecovery {
		return []string{fmt.Sprintf("%s는 복구 동작입니다. 복구 목록은 사람만 코드로 더합니다", st.Part)}
	}
	if !part.IsFault() {
		return []string{fmt.Sprintf("%s는 장애가 아닙니다", st.Part)}
	}
	p := checkStep(part, st)
	if st.At == nil {
		p = append(p, "장애를 넣을 시점(at)이 없습니다")
	}
	return p
}

func unknownPart(st Step) string { return fmt.Sprintf("코드에 없는 부품 %q", st.Part) }

// checkStep은 값·대상·시점·복구 짝이 부품(st.Part를 찾은 것)에 맞는지 본다.
func checkStep(part Part, st Step) []string {
	var p []string
	for name, r := range st.Values {
		q, ok := part.param(name)
		if !ok {
			p = append(p, fmt.Sprintf("%s는 값 %s를 받지 않습니다", st.Part, name))
			continue
		}
		p = append(p, checkRange(name, r, q.Min, q.Max)...)
	}
	for _, q := range part.Params {
		if _, ok := st.Values[q.Name]; q.Required && !ok {
			p = append(p, fmt.Sprintf("%s에 값 %s가 없습니다", st.Part, q.Name))
		}
	}
	p = append(p, checkTargets(part, st)...)
	if st.At != nil {
		switch st.At.From {
		case AtStart:
			p = append(p, checkRange("시점(분)", st.At.Range, 0, math.Inf(1))...)
		case AtProgress:
			p = append(p, checkRange("시점(%)", st.At.Range, 0, 100)...)
		default:
			p = append(p, fmt.Sprintf("시점 기준은 %s 또는 %s입니다(%q)", AtStart, AtProgress, st.At.From))
		}
	}
	switch {
	case part.IsFault() && st.Recovery == "":
		p = append(p, fmt.Sprintf("%s에 복구 짝이 없습니다(코드의 짝: %s)", st.Part, part.Recovery))
	case st.Recovery != part.Recovery:
		p = append(p, fmt.Sprintf("%s의 복구 짝은 %q가 아니라 %q입니다. 복구 목록은 이 경로로 바꾸지 않습니다", st.Part, st.Recovery, part.Recovery))
	}
	return p
}

func checkRange(name string, r Range, lo, hi float64) []string {
	if math.IsNaN(r.Min) || math.IsNaN(r.Max) || r.Min > r.Max {
		return []string{fmt.Sprintf("%s 범위가 맞지 않습니다(%g~%g)", name, r.Min, r.Max)}
	}
	if r.Min < lo || r.Max > hi {
		return []string{fmt.Sprintf("%s는 %g~%g 안이어야 합니다(%g~%g)", name, lo, hi, r.Min, r.Max)}
	}
	return nil
}

func checkTargets(part Part, st Step) []string {
	if part.Targets == "" {
		if len(st.Targets) > 0 || st.MaxTargets != 0 {
			return []string{fmt.Sprintf("%s는 대상을 받지 않습니다", st.Part)}
		}
		return nil
	}
	var p []string
	if len(st.Targets) == 0 {
		p = append(p, fmt.Sprintf("%s에 대상이 없습니다", st.Part))
	}
	if limit := min(len(st.Targets), MaxInfraFaultTargets); st.MaxTargets < 1 || st.MaxTargets > limit {
		p = append(p, fmt.Sprintf("함께 내릴 대상 수(maxTargets)는 1~%d입니다(장애 스크립트는 한 번에 대상 %d개만 받습니다)", max(limit, 1), MaxInfraFaultTargets))
	}
	seen := map[string]bool{}
	for _, n := range st.Targets {
		if seen[n] {
			p = append(p, fmt.Sprintf("대상 %s가 두 번 적혀 있습니다", n))
		}
		seen[n] = true
		if IsUntouchable(n) {
			p = append(p, fmt.Sprintf("%s는 손대지 않는 대상입니다", n))
			continue
		}
		t, ok := FindTarget(n)
		if !ok {
			p = append(p, fmt.Sprintf("대상 목록에 없는 %q", n))
		} else if t.Class != part.Targets {
			p = append(p, fmt.Sprintf("%s는 %s 대상이 아닙니다", n, part.Name))
		}
	}
	// 둘 이상을 함께 내릴 수 있으면, 고를 수 있는 대상에 같은 쌍의 Main과 Sub가 함께 있으면 안 된다.
	if st.MaxTargets > 1 {
		for _, pair := range PairConflicts(st.Targets) {
			p = append(p, fmt.Sprintf("같은 쌍(%s)의 Main과 Sub를 함께 내릴 수 있습니다", pair))
		}
	}
	return p
}
