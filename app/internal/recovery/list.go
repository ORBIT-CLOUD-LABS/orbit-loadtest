package recovery

import (
	"slices"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

// Kind는 복구를 실행하는 곳이다. 실행 조건도 이것으로 정한다.
type Kind string

const (
	// KindInfra는 장애 스크립트(`ssh orbit-fault <복구 부품> <대상>`)로 되돌리는 인프라 복구다.
	// 이번 회차에 넣은 인프라 장애의 복구 짝이고 대상도 그 장애의 대상일 때만 실행한다.
	KindInfra Kind = "infra"
	// KindVehicle은 io에서 이번 회차 차량 장애를 받은 차량을 되돌리는 복구다.
	// 이번 회차에 넣은 차량 장애의 복구 짝일 때만 실행하고 대상은 적지 않는다.
	KindVehicle Kind = "vehicle"
	// KindCampaign은 남은 캠페인을 비활성으로 바꾸는 복구다. 활성·일시 중지 캠페인이 남아 있을 때
	// 그 캠페인 가운데 하나를 대상으로 실행한다.
	KindCampaign Kind = "campaign"
)

// CampaignDeactivate는 캠페인 비활성 복구다. 목록의 캠페인 부품을 그대로 쓴다.
const CampaignDeactivate = "campaign.deactivate"

// Entry는 복구 목록 항목 하나다.
type Entry struct {
	// Action은 부품 ID다. 복구 요청의 action과 같다.
	Action string `json:"action"`
	Name   string `json:"name"`
	Kind   Kind   `json:"kind"`
	// Faults는 이 복구가 짝인 장애 부품이다. 캠페인 비활성은 비어 있다.
	Faults []string `json:"faults,omitempty"`
}

// Condition은 실행 조건을 사람이 읽는 글로 돌려준다. Claude에 넘기는 상황(Candidate)에 담는다.
func (e Entry) Condition() string {
	switch e.Kind {
	case KindInfra:
		return "이번 회차에 넣은 인프라 장애의 복구 짝일 때, 그 장애의 대상에"
	case KindVehicle:
		return "이번 회차에 넣은 차량 장애의 복구 짝일 때, 대상 없이(장애를 받은 차량에)"
	case KindCampaign:
		return "활성 · 일시 중지 캠페인이 남아 있을 때, 그 캠페인에"
	}
	return ""
}

// List는 복구 목록이다. 코드의 장애 부품마다 복구 짝(catalog.Part.Recovery)을 모으고
// 캠페인 비활성을 더한다. 장애 부품을 더할 때 복구 짝도 함께 더하므로(catalog) 목록도 따라온다.
func List() []Entry {
	var out []Entry
	for _, p := range catalog.Parts() {
		if p.Kind != catalog.PartRecovery {
			continue
		}
		e := Entry{Action: p.ID, Name: p.Name}
		for _, f := range catalog.Parts() {
			if f.IsFault() && f.Recovery == p.ID {
				e.Faults = append(e.Faults, f.ID)
				e.Kind = kindOf(f.Kind)
			}
		}
		if len(e.Faults) > 0 {
			out = append(out, e)
		}
	}
	if p, ok := catalog.FindPart(CampaignDeactivate); ok {
		out = append(out, Entry{Action: p.ID, Name: p.Name, Kind: KindCampaign})
	}
	return out
}

func kindOf(k catalog.PartKind) Kind {
	if k == catalog.PartInfraFault {
		return KindInfra
	}
	return KindVehicle
}

// Find는 복구 목록에서 action을 찾는다.
func Find(action string) (Entry, bool) {
	list := List()
	i := slices.IndexFunc(list, func(e Entry) bool { return e.Action == action })
	if i < 0 {
		return Entry{}, false
	}
	return list[i], true
}
