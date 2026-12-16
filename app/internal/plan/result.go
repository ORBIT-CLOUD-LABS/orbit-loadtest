package plan

import (
	"fmt"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

// CheckID는 실행 전 검사 항목이다.
type CheckID string

// 실행 전 검사 9개다. 순서대로 본다.
const (
	CheckCatalog     CheckID = "catalog"      // 목록에 있는지(사용 안 함 거부, 값이 항목 범위 안인지)
	CheckTargetCount CheckID = "target-count" // 대상 차량 수(0대 · 상한 초과)
	CheckVersion     CheckID = "version"      // 목표 버전이 대상 차량의 지금 버전보다 높은지
	CheckSingleFault CheckID = "single-fault" // 장애가 하나인지
	CheckSafety      CheckID = "safety"       // 안전 한도
	CheckQuiet       CheckID = "quiet"        // 앞 회차가 잔잔해졌는지
	CheckCampaigns   CheckID = "campaigns"    // 활성 · 일시 중지 캠페인이 없는지
	CheckCanaryCount CheckID = "canary-count" // 카나리 단계 배포면 서버와 io의 대상 차량 수가 같은지
	CheckConsecutive CheckID = "consecutive"  // 같은 조합 연속 상한
)

// Label은 알림에 쓰는 검사 이름이다.
func (c CheckID) Label() string {
	switch c {
	case CheckCatalog:
		return "목록"
	case CheckTargetCount:
		return "대상 차량 수"
	case CheckVersion:
		return "버전"
	case CheckSingleFault:
		return "장애 하나"
	case CheckSafety:
		return "안전 한도"
	case CheckQuiet:
		return "앞 회차 잔잔함"
	case CheckCampaigns:
		return "남은 캠페인"
	case CheckCanaryCount:
		return "서버·io 대상 차량 수"
	case CheckConsecutive:
		return "같은 조합 연속"
	}
	return string(c)
}

// Problem은 검사에 걸린 이유 하나다.
type Problem struct {
	Check   CheckID `json:"check"`
	Message string  `json:"message"`
}

// Result는 계획 하나의 검사 결과다. 걸리면 Run이 nil이고, 실행 서버는 실행하지 않고 Message를 알린다.
type Result struct {
	File     string         `json:"file"`
	Author   catalog.Author `json:"author"`
	Reason   string         `json:"reason"`
	Problems []Problem      `json:"problems,omitempty"`
	Run      *Run           `json:"run,omitempty"`
}

// OK는 검사를 모두 통과했는지다.
func (r Result) OK() bool { return len(r.Problems) == 0 && r.Run != nil }

// Message는 알림에 보낼 글이다.
func (r Result) Message() string {
	var b strings.Builder
	who := "Claude"
	if r.Author == catalog.AuthorHuman {
		who = "사람"
	}
	if r.OK() {
		fmt.Fprintf(&b, "상시 시험 계획 통과: %s (%s)", r.File, who)
		if r.Run.Trial() {
			b.WriteString("\n신규 항목이 있어 차량 수와 장애 길이를 줄여 실행합니다")
		}
	} else {
		fmt.Fprintf(&b, "상시 시험 계획 실행 안 함: %s (%s)", r.File, who)
		for _, p := range r.Problems {
			fmt.Fprintf(&b, "\n- [%s] %s", p.Check.Label(), p.Message)
		}
	}
	if r.Reason != "" {
		fmt.Fprintf(&b, "\n고른 이유: %s", r.Reason)
	}
	return b.String()
}
