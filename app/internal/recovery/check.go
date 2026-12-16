package recovery

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

// Candidate는 이번 회차에 실행 조건이 맞는 복구 하나(목록 항목과 대상)다.
type Candidate struct {
	Entry  Entry  `json:"entry"`
	Target string `json:"target,omitempty"`
	// Condition은 Entry의 실행 조건 글이다. Claude가 고를 때 읽는다.
	Condition string `json:"condition"`
}

// Candidates는 회차와 남은 캠페인(open)으로 실행 조건이 맞는 복구를 모두 돌려준다.
// 비어 있으면 맞는 복구가 목록에 없는 것이라 Claude를 부르지 않고 사람을 부른다.
func Candidates(r Round, open []string) []Candidate {
	var out []Candidate
	for _, e := range List() {
		var targets []string
		switch e.Kind {
		case KindInfra:
			targets = r.FaultTargets
		case KindVehicle:
			targets = []string{""}
		case KindCampaign:
			targets = open
		}
		for _, t := range targets {
			if len(unmet(e, t, r, open)) == 0 {
				out = append(out, Candidate{Entry: e, Target: t, Condition: e.Condition()})
			}
		}
	}
	return out
}

// unmet은 복구 e를 target에 실행할 조건 가운데 맞지 않는 것을 돌려준다.
func unmet(e Entry, target string, r Round, open []string) []string {
	var p []string
	pairOfRound := func() {
		switch {
		case r.FaultPart == "":
			p = append(p, "이번 회차에 넣은 장애가 없습니다")
		case !slices.Contains(e.Faults, r.FaultPart):
			p = append(p, fmt.Sprintf("이번 회차 장애 %s의 복구 짝이 아닙니다", r.FaultPart))
		}
	}
	switch e.Kind {
	case KindInfra:
		pairOfRound()
		if !slices.Contains(r.FaultTargets, target) {
			p = append(p, fmt.Sprintf("대상 %q는 이번 회차 장애 대상(%s)이 아닙니다", target, strings.Join(r.FaultTargets, ", ")))
		}
	case KindVehicle:
		pairOfRound()
		if target != "" {
			p = append(p, "차량 복구는 대상을 적지 않습니다(장애를 받은 차량에 실행)")
		}
	case KindCampaign:
		if len(open) == 0 {
			p = append(p, "활성 · 일시 중지 캠페인이 남아 있지 않습니다")
		} else if !slices.Contains(open, target) {
			p = append(p, fmt.Sprintf("대상 %q는 남은 캠페인(%s)이 아닙니다", target, strings.Join(open, ", ")))
		}
	}
	return p
}

// Verdict는 복구 요청 검사 결과 갈래다.
type Verdict string

const (
	// VerdictRun은 목록에 있고 실행 조건이 맞아 실행한다.
	VerdictRun Verdict = "run"
	// VerdictNoMatch는 요청이 맞는 복구가 목록에 없다고 했다(action을 비움). 일정을 멈추고 사람을 부른다.
	VerdictNoMatch Verdict = "no-match"
	// VerdictRejected는 목록 밖이거나 조건이 맞지 않아 실행하지 않는다. 일정을 멈추고 사람을 부른다.
	VerdictRejected Verdict = "rejected"
)

// Decision은 복구 요청 하나의 검사 결과다.
type Decision struct {
	File     string         `json:"file"`
	Author   catalog.Author `json:"author"`
	Request  Request        `json:"request"`
	Verdict  Verdict        `json:"verdict"`
	Problems []string       `json:"problems,omitempty"`
	// Entry는 실행할 복구 목록 항목이다. VerdictRun일 때만 채운다.
	Entry Entry `json:"entry,omitzero"`
}

// OK는 실행해도 되는지다.
func (d Decision) OK() bool { return d.Verdict == VerdictRun }

// Check는 복구 요청이 목록에 있고 이번 회차에 실행 조건이 맞는지 본다. open은 남은
// 활성 · 일시 중지 캠페인이다. 걸린 이유를 모두 모아 돌려준다.
func Check(r Round, open []string, s Submission) Decision {
	req := s.Request
	d := Decision{File: s.File, Author: s.Author, Request: req}
	if strings.TrimSpace(req.Action) == "" {
		d.Verdict = VerdictNoMatch
		return d
	}
	if strings.TrimSpace(req.Reason) == "" {
		d.Problems = append(d.Problems, "고른 이유가 없습니다")
	}
	e, ok := Find(req.Action)
	if !ok {
		d.Problems = append(d.Problems, fmt.Sprintf("복구 목록에 없는 복구 %s", req.Action))
	} else {
		d.Problems = append(d.Problems, unmet(e, req.Target, r, open)...)
	}
	if len(d.Problems) > 0 {
		d.Verdict = VerdictRejected
		return d
	}
	d.Verdict, d.Entry = VerdictRun, e
	return d
}

// Label은 알림·보고서에 쓰는 "이름(action) 대상"이다.
func (d Decision) Label() string {
	s := d.Request.Action
	if d.Entry.Name != "" {
		s = d.Entry.Name + "(" + s + ")"
	}
	if d.Request.Target != "" {
		s += " " + d.Request.Target
	}
	return s
}

// Message는 알림에 보낼 글이다.
func (d Decision) Message() string {
	var b strings.Builder
	switch d.Verdict {
	case VerdictRun:
		fmt.Fprintf(&b, "복구 요청 통과: %s (%s, %s)", d.Label(), d.File, who(d.Author))
	case VerdictNoMatch:
		fmt.Fprintf(&b, "맞는 복구가 목록에 없음: %s (%s)", d.File, who(d.Author))
	default:
		fmt.Fprintf(&b, "복구 요청 실행 안 함: %s (%s, %s)", d.Label(), d.File, who(d.Author))
		for _, p := range d.Problems {
			b.WriteString("\n- " + p)
		}
	}
	if d.Request.Reason != "" {
		fmt.Fprintf(&b, "\n고른 이유: %s", d.Request.Reason)
	}
	return b.String()
}
