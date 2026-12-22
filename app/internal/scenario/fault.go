package scenario

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
)

// 시나리오 장애 항목(#101)은 "기준 시각에서 N분 뒤, 대상, 종류, 길이"다. 형식은 상시 시험 목록의 장애 항목과
// 같은 catalog.Step이라, 부품·대상·값 이름을 한쪽에서 바꾸면 다른 쪽도 같이 바뀐다. 단계별 배포는 단계마다
// (기준: 그 단계 캠페인 시작), 일정 부하는 유지 구간에(기준: 유지 구간 시작) 둔다.
// 같은 시험을 다시 돌려 비교하려고 넣는 것이라 값은 범위가 아니라 하나로 적는다(Min과 Max가 같음).
// 넣기와 자동 복구는 실행 서버(faultrun)와 앱 직접 실행(#97)이 같은 인프라 장애 경로로 하므로 인프라 장애만 받는다.

// NewFault는 시나리오 장애 항목 하나다. afterMinutes는 기준 시각에서 넣을 때까지의 분이고,
// durationSec는 길이를 받지 않는 종류(파드 강제 삭제)면 0이다.
func NewFault(part, target string, afterMinutes float64, durationSec int) catalog.Step {
	p, _ := catalog.FindPart(part)
	st := catalog.Step{
		Part: part, Targets: []string{target}, MaxTargets: catalog.MaxInfraFaultTargets, Recovery: p.Recovery,
		At: &catalog.Timing{From: catalog.AtStart, Range: catalog.Range{Min: afterMinutes, Max: afterMinutes}},
	}
	if p.HasParam(catalog.ParamDurationSec) {
		d := float64(durationSec)
		st.Values = map[string]catalog.Range{catalog.ParamDurationSec: {Min: d, Max: d}}
	}
	return st
}

// faultSpec은 시나리오 장애 항목을 넣을 장애와 기준 시각에서의 때로 읽는다. 시나리오에 쓸 수 없는 모양이면 오류다.
// 부품·대상·복구 짝이 목록에 맞는지는 catalog.CheckFault가 먼저 본다.
func faultSpec(st catalog.Step) (faults.InfraFault, time.Duration, error) {
	if p, ok := catalog.FindPart(st.Part); !ok || p.Kind != catalog.PartInfraFault {
		return faults.InfraFault{}, 0, fmt.Errorf("시나리오에는 인프라 장애만 넣을 수 있습니다(%s)", st.Part)
	}
	if len(st.Targets) != 1 {
		return faults.InfraFault{}, 0, fmt.Errorf("대상은 하나만 적습니다(%d개)", len(st.Targets))
	}
	if st.At == nil || st.At.From != catalog.AtStart || st.At.Min != st.At.Max {
		return faults.InfraFault{}, 0, fmt.Errorf("넣는 때는 기준 시각에서 N분 하나로 적습니다")
	}
	d := st.Values[catalog.ParamDurationSec]
	if d.Min != d.Max || d.Min != math.Trunc(d.Min) {
		return faults.InfraFault{}, 0, fmt.Errorf("길이는 초 단위 값 하나로 적습니다")
	}
	f, err := faults.NewInfraFault(st.Part, st.Targets[0], int(d.Min))
	if err != nil {
		return faults.InfraFault{}, 0, err
	}
	return f, time.Duration(st.At.Min * float64(time.Minute)), nil
}

// faultRecoveryGap은 길이가 지난 뒤 복구 짝을 부르고 원래대로 돌아오기까지 비워 두는 때다. 자동 복구(faultrun)는
// 복구가 끝나야 다음 장애를 받으므로, 앞 장애 길이가 끝나자마자 넣는 장애는 실행 중에 거부된다.
const faultRecoveryGap = time.Minute

// faultSpan은 기준 시각에서 장애가 걸려 있는 때(복구 여유 포함)다. 길이를 받지 않는 종류는 복구 여유만큼이다.
type faultSpan struct {
	n          int
	start, end time.Duration
	label      string
}

// validateFaults는 where(“2단계”, “유지 구간”)의 장애 항목을 본다. window가 0보다 크면 넣는 때가 그 안이어야 한다.
// 같은 기준의 장애끼리 시간이 겹치면 막는다. 시나리오 장애는 한 번에 하나만 넣어(faultrun.InjectAlone) 뒤 장애가
// 거부되기 때문이다.
func validateFaults(where string, list []catalog.Step, window time.Duration) []string {
	var p []string
	var spans []faultSpan
	for i, st := range list {
		head := fmt.Sprintf("%s 장애 %d: ", where, i+1)
		if q := catalog.CheckFault(st); len(q) > 0 {
			for _, x := range q {
				p = append(p, head+x)
			}
			continue
		}
		f, at, err := faultSpec(st)
		if err != nil {
			p = append(p, head+err.Error())
			continue
		}
		if window > 0 && at >= window {
			p = append(p, fmt.Sprintf("%s넣는 때 %g분이 %s(%g분) 안이 아닙니다", head, st.At.Min, where, window.Minutes()))
		}
		length := time.Duration(f.DurationSec) * time.Second
		spans = append(spans, faultSpan{n: i + 1, start: at, end: at + length + faultRecoveryGap, label: f.Label()})
	}
	sort.SliceStable(spans, func(a, b int) bool { return spans[a].start < spans[b].start })
	// last는 앞에서 가장 늦게 끝나는 장애다. 짧은 장애를 건너 그보다 앞 장애와 겹치는 것도 잡는다.
	for i, last := 1, 0; i < len(spans); i++ {
		prev, cur := spans[last], spans[i]
		if cur.start < prev.end {
			p = append(p, fmt.Sprintf("%s 장애 %d(%s)와 장애 %d(%s)의 시간이 겹칩니다. 앞 장애가 끝나고 복구 여유 1분이 지난 %s 뒤에 넣어 주십시오",
				where, prev.n, prev.label, cur.n, cur.label, minutesText(prev.end)))
		}
		if cur.end > prev.end {
			last = i
		}
	}
	return p
}

// minutesText는 기준 시각에서의 때를 "20분", "20분 30초"로 적는다.
func minutesText(d time.Duration) string {
	m, s := int(d/time.Minute), int(d%time.Minute/time.Second)
	if s == 0 {
		return fmt.Sprintf("%d분", m)
	}
	return fmt.Sprintf("%d분 %d초", m, s)
}

// HasFaults는 실행하면 넣을 시나리오 장애가 있는지다.
func (s Scenario) HasFaults() bool {
	if s.Kind == KindSteady {
		return len(s.Steady.Faults) > 0
	}
	for _, ph := range s.Phases {
		if len(ph.Faults) > 0 {
			return true
		}
	}
	return false
}
