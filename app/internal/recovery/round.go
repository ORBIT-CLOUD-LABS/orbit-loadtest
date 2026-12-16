package recovery

import (
	"fmt"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/plan"
)

// Round는 복구가 필요한 회차다. 실행 조건(이번 회차에 넣은 장애의 복구 짝인지)을 이것으로 본다.
type Round struct {
	RunID string `json:"runId"`
	// Combo는 회차의 조합(시나리오 · 장애 항목)이다. 개선 대상 줄에 쓴다.
	Combo plan.Combo `json:"combo"`
	// FaultPart는 넣은 장애 부품 ID다. 장애가 없는 회차면 비어 있다.
	FaultPart string `json:"faultPart,omitempty"`
	// FaultTargets는 인프라 장애를 넣은 대상이다.
	FaultTargets []string `json:"faultTargets,omitempty"`
}

// NewRound는 검사를 통과해 돈 회차(plan.Run)로 Round를 만든다.
func NewRound(runID string, run *plan.Run, c *catalog.Catalog) (Round, error) {
	r := Round{RunID: runID, Combo: run.Combo}
	if run.Fault == nil {
		return r, nil
	}
	it, ok := c.Find(run.Fault.Item)
	if !ok || it.Fault == nil {
		return Round{}, fmt.Errorf("목록에 없는 장애 항목 %s", run.Fault.Item)
	}
	r.FaultPart = it.Fault.Part
	r.FaultTargets = run.Fault.Targets
	return r, nil
}
