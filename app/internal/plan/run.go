package plan

import (
	"maps"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

// Run은 검사를 통과해 실제로 돌릴 회차다. 신규 항목을 쓰면 줄인 값이 들어 있다.
type Run struct {
	File   string         `json:"file"`
	Author catalog.Author `json:"author"`
	Plan   Plan           `json:"plan"`
	// Raw는 계획 파일 내용 그대로다. 보고서에 고른 이유와 함께 남긴다.
	Raw   []byte `json:"-"`
	Combo Combo  `json:"combo"`
	// ScenarioType은 시나리오 종류(catalog.ScenarioTypes의 키)다.
	ScenarioType string `json:"scenarioType"`
	// Fleet은 시나리오가 쓰는 차량 묶음 항목 ID다. 실행 서버는 이 묶음만 켜 두고 시작한다(#105).
	Fleet string `json:"fleet"`
	// TargetVehicles는 묶음 기준 대상 차량 수다.
	TargetVehicles int `json:"targetVehicles"`
	// Vehicles는 이번 회차에 쓸 대상 차량 수다. 신규 실행이면 줄인 값이다.
	Vehicles int `json:"vehicles"`
	// Fault는 넣을 장애다(없으면 nil). 신규 실행이면 차량 수와 길이를 줄인 값이다.
	Fault *FaultChoice `json:"fault,omitempty"`
	// TrialItems는 이 회차가 쓰는 `신규` 항목 ID다. 끝나면 catalog.RecordTrial로 상태를 남긴다.
	TrialItems []string `json:"trialItems,omitempty"`
}

// Trial은 `신규` 항목을 써서 줄여 실행하는 회차인지다.
func (r *Run) Trial() bool { return len(r.TrialItems) > 0 }

// TrialConfig는 신규 항목을 줄여 실행하는 값이다.
type TrialConfig struct {
	// Vehicles는 대상 차량 수와 차량 장애 차량 수의 상한이다.
	Vehicles int
	// FaultDurationSec는 장애 길이(durationSec)의 상한이다.
	FaultDurationSec float64
}

// shrink는 신규 실행에 맞게 차량 수와 장애 길이를 줄인다. 계획 자체는 바꾸지 않는다.
func (r *Run) shrink(cfg TrialConfig) {
	r.Vehicles = min(r.Vehicles, cfg.Vehicles)
	if r.Fault == nil {
		return
	}
	f := *r.Fault
	f.Values = maps.Clone(f.Values)
	if v, ok := f.Values[catalog.ParamVehicles]; ok {
		f.Values[catalog.ParamVehicles] = min(v, float64(cfg.Vehicles))
	}
	if v, ok := f.Values[catalog.ParamDurationSec]; ok {
		f.Values[catalog.ParamDurationSec] = min(v, cfg.FaultDurationSec)
	}
	r.Fault = &f
}
