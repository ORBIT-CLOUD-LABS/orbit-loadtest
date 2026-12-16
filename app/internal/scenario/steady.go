package scenario

import (
	"fmt"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

// 시나리오 종류다.
const (
	// KindPhased는 단계마다 버전 하나를 대상 전체에 배포한다. 옛 파일은 종류가 비어 있어 이것이다.
	KindPhased = ""
	// KindSteady는 차종 묶음마다 정한 간격으로 새 버전 캠페인을 돌아가며 시작해 부하를 일정하게 준다.
	KindSteady = "steady"
)

// Steady는 일정 부하 설정이다. 묶음은 대상 차종(Models) 하나씩이고, 간격마다 다음 묶음에
// 그 묶음의 다음 버전 캠페인을 시작한다. 올리기 구간은 간격을 2배에서 정한 값까지 줄이고,
// 유지 구간은 정한 간격으로 시작하며, 내리기 구간은 새 캠페인 없이 남은 다운로드를 기다린다.
type Steady struct {
	IntervalSeconds int `json:"intervalSeconds"`
	RampUpMinutes   int `json:"rampUpMinutes"`
	HoldMinutes     int `json:"holdMinutes"`
	RampDownMinutes int `json:"rampDownMinutes"`
	// Versions는 묶음마다 차례로 쓸 버전이다. 묶음의 k번째 캠페인은 Versions[k]를 쓴다.
	Versions []string `json:"versions"`
	// Faults는 유지 구간에 넣을 장애다. 기준 시각은 유지 구간 시작이고, 넣는 때는 유지 시간 안이어야 한다(fault.go).
	Faults []catalog.Step `json:"faults,omitempty"`
}

// 구간 이름이다.
const (
	SectionRampUp   = "rampUp"
	SectionHold     = "hold"
	SectionRampDown = "rampDown"
	SectionDone     = "done"
)

// SectionLabels는 실행 기록과 핀에 쓰는 구간 이름이다.
var SectionLabels = map[string]string{SectionRampUp: "올리기", SectionHold: "유지", SectionRampDown: "내리기", SectionDone: "끝남"}

func (st Steady) interval() time.Duration { return time.Duration(st.IntervalSeconds) * time.Second }
func (st Steady) rampUp() time.Duration   { return time.Duration(st.RampUpMinutes) * time.Minute }
func (st Steady) hold() time.Duration     { return time.Duration(st.HoldMinutes) * time.Minute }
func (st Steady) rampDown() time.Duration { return time.Duration(st.RampDownMinutes) * time.Minute }

// launchEnd는 첫 캠페인 시작에서 새 캠페인을 그만 시작하는 때까지다(유지 구간 끝).
func (st Steady) launchEnd() time.Duration { return st.rampUp() + st.hold() }

// gap은 첫 캠페인 시작에서 t 지난 때에 시작한 묶음 다음까지의 간격이다.
// 올리기 구간은 간격의 2배에서 시작해 구간 끝에서 정한 간격이 되도록 고르게 줄인다.
func (st Steady) gap(t time.Duration) time.Duration {
	iv, ramp := st.interval(), st.rampUp()
	if ramp <= 0 || t >= ramp {
		return iv
	}
	if t < 0 {
		t = 0
	}
	return 2*iv - time.Duration(float64(iv)*float64(t)/float64(ramp))
}

// sectionAt은 첫 캠페인 시작에서 t 지난 때의 구간이다. 첫 캠페인 시작 전(시작 지연)은 올리기다.
func (st Steady) sectionAt(t time.Duration) string {
	switch {
	case t < st.rampUp():
		return SectionRampUp
	case t < st.launchEnd():
		return SectionHold
	case t < st.launchEnd()+st.rampDown():
		return SectionRampDown
	}
	return SectionDone
}

// Plan은 늦어지지 않았을 때 캠페인을 시작하는 때(첫 캠페인 시작부터)다. 간격이 0 이하면 빈 목록이다.
func (st Steady) Plan() []time.Duration {
	if st.IntervalSeconds <= 0 || st.HoldMinutes < 0 || st.RampUpMinutes < 0 {
		return nil
	}
	var out []time.Duration
	for t := time.Duration(0); t < st.launchEnd(); t += st.gap(t) {
		out = append(out, t)
	}
	return out
}

// versionsNeeded는 캠페인 n개를 묶음 groups개로 돌릴 때 묶음마다 필요한 버전 수다.
func versionsNeeded(n, groups int) int {
	if groups <= 0 {
		return 0
	}
	return (n + groups - 1) / groups
}

// validate는 일정 부하 설정을 본다. groups는 묶음(차종) 수다.
func (st Steady) validate(base string, groups int) []string {
	var p []string
	if st.IntervalSeconds < 1 {
		p = append(p, "일정 부하 간격은 1초 이상이어야 합니다")
	}
	if st.RampUpMinutes < 0 || st.RampDownMinutes < 0 {
		p = append(p, "올리기·내리기 시간은 0분 이상이어야 합니다")
	}
	if st.HoldMinutes < 1 {
		p = append(p, "유지 시간은 1분 이상이어야 합니다")
	}
	if len(st.Versions) == 0 {
		p = append(p, "일정 부하 버전 목록이 없습니다")
	}
	prev := base
	for _, v := range st.Versions {
		if bad := versionProblem("일정 부하 버전", v, prev); bad != "" {
			p = append(p, bad)
		}
		prev = v
	}
	if len(p) == 0 {
		n := len(st.Plan())
		if need := versionsNeeded(n, groups); len(st.Versions) < need {
			p = append(p, fmt.Sprintf("일정 부하 버전이 모자랍니다. 캠페인 %d개를 묶음 %d개에 돌리면 차종마다 %d개가 필요한데 %d개입니다", n, groups, need, len(st.Versions)))
		}
	}
	return append(p, validateFaults("유지 구간", st.Faults, st.hold())...)
}
