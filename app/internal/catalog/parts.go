package catalog

import (
	"fmt"
	"math"
	"strings"
)

// PartKind는 부품 갈래다.
type PartKind string

const (
	// PartCampaign은 캠페인 동작(등록, 단계 배포, 일시 중지, 비활성)이다.
	PartCampaign PartKind = "campaign"
	// PartVehicleFault는 차량 쪽 장애다. 대상은 차량 묶음 안의 차량 수로 정한다.
	PartVehicleFault PartKind = "vehicle-fault"
	// PartInfraFault는 인프라 장애(장애 스크립트 동작)다. 대상은 Targets 목록에서 고른다.
	PartInfraFault PartKind = "infra-fault"
	// PartRecovery는 장애를 되돌리는 동작이다. 사람만 코드로 더한다.
	PartRecovery PartKind = "recovery"
)

// TargetClass는 인프라 장애가 받는 대상 갈래다.
type TargetClass string

const (
	// TargetVM은 VM 이름이다(fw-1, rp-cdn-2, ota-main-1 등).
	TargetVM TargetClass = "vm"
	// TargetService는 "<VM>:<서비스>"다(rp-cdn-2:nginx 등).
	TargetService TargetClass = "service"
	// TargetWorkload는 "<클러스터>/<워크로드>"다(ota-main/orbit-server 등).
	TargetWorkload TargetClass = "workload"
)

// Param은 부품이 받는 값 하나와 코드가 받을 수 있는 범위다. 안전 한도는 여기가 아니라
// 설정(Config.Limits)에서 정한다.
type Param struct {
	Name     string
	Min, Max float64
	Required bool
}

// Part는 코드에 있는 동작 하나다. 목록 항목은 부품을 엮어 만들고, 새 부품은 사람이 코드로 더한다.
type Part struct {
	ID     string
	Kind   PartKind
	Name   string
	Params []Param
	// Targets는 인프라 장애가 받는 대상 갈래다. 그 밖의 부품은 비어 있다.
	Targets TargetClass
	// Recovery는 장애 부품의 복구 짝(복구 부품 ID)이다. 장애 부품은 반드시 짝이 있다.
	Recovery string
}

// 값 이름이다. 안전 한도(Config.Limits)도 이 이름으로 정한다.
const (
	ParamVehicles       = "vehicles"
	ParamDurationSec    = "durationSec"
	ParamDelayMS        = "delayMs"
	ParamLossPercent    = "lossPercent"
	ParamRateKbit       = "rateKbit"
	ParamPhases         = "phases"
	ParamOverlapPercent = "overlapPercent"
	// ParamMaxTargets는 인프라 장애가 함께 내릴 대상 수(Step.MaxTargets)의 안전 한도 이름이다.
	ParamMaxTargets = "maxTargets"
)

// MaxInfraFaultTargets는 인프라 장애 하나가 함께 내릴 수 있는 대상 수다. 장애 스크립트
// (infra-fault/orbit-fault.sh)는 한 번 부를 때 대상 하나만 받으므로 Step.MaxTargets와 계획이 고르는
// 대상 수는 이 값을 넘지 않는다. 안전 한도(ParamMaxTargets)와 달리 설정으로 늘릴 수 없다.
// 장비가 다른 장애를 따로 불러 함께 넣는 것은 Target.Conflict가 정한다.
const MaxInfraFaultTargets = 1

var inf = math.Inf(1)

func vehicles() Param { return Param{Name: ParamVehicles, Min: 1, Max: inf, Required: true} }
func duration() Param { return Param{Name: ParamDurationSec, Min: 1, Max: inf, Required: true} }

// parts는 부품 전체다. 장애 부품을 더할 때는 복구 짝도 함께 더한다(#110).
var parts = []Part{
	{ID: "campaign.register", Kind: PartCampaign, Name: "캠페인 등록"},
	{ID: "campaign.phased-deploy", Kind: PartCampaign, Name: "단계 배포", Params: []Param{
		{Name: ParamPhases, Min: 1, Max: inf, Required: true},
		{Name: ParamOverlapPercent, Min: 0, Max: 100},
	}},
	{ID: "campaign.pause", Kind: PartCampaign, Name: "캠페인 일시 중지", Params: []Param{
		{Name: ParamDurationSec, Min: 1, Max: inf},
	}},
	{ID: "campaign.deactivate", Kind: PartCampaign, Name: "캠페인 비활성"},

	{ID: "vehicle.netem", Kind: PartVehicleFault, Name: "지연·손실·대역 제한", Recovery: "recovery.netem-clear", Params: []Param{
		vehicles(), duration(),
		{Name: ParamDelayMS, Min: 0, Max: inf},
		{Name: ParamLossPercent, Min: 0, Max: 100},
		{Name: ParamRateKbit, Min: 0, Max: inf},
	}},
	{ID: "vehicle.mass-reboot", Kind: PartVehicleFault, Name: "대량 재부팅", Recovery: "recovery.vehicle-start", Params: []Param{vehicles(), duration()}},
	{ID: "vehicle.power-cut-during-install", Kind: PartVehicleFault, Name: "설치 중 전원 차단", Recovery: "recovery.vehicle-start", Params: []Param{vehicles(), duration()}},
	{ID: "vehicle.corrupt-file", Kind: PartVehicleFault, Name: "파일 손상 후 재부팅", Recovery: "recovery.vehicle-start", Params: []Param{vehicles()}},

	{ID: "infra.vm-poweroff", Kind: PartInfraFault, Name: "VM 강제 종료", Targets: TargetVM, Recovery: "recovery.vm-start", Params: []Param{duration()}},
	{ID: "infra.vm-nic-down", Kind: PartInfraFault, Name: "VM NIC 끊기", Targets: TargetVM, Recovery: "recovery.vm-nic-up", Params: []Param{duration()}},
	{ID: "infra.service-stop", Kind: PartInfraFault, Name: "서비스 멈춤", Targets: TargetService, Recovery: "recovery.service-start", Params: []Param{duration()}},
	{ID: "infra.pod-delete", Kind: PartInfraFault, Name: "파드 강제 삭제", Targets: TargetWorkload, Recovery: "recovery.pod-ready"},
	{ID: "infra.deployment-zero", Kind: PartInfraFault, Name: "Deployment 0개", Targets: TargetWorkload, Recovery: "recovery.deployment-restore", Params: []Param{duration()}},

	{ID: "recovery.netem-clear", Kind: PartRecovery, Name: "netem 지우기"},
	{ID: "recovery.vehicle-start", Kind: PartRecovery, Name: "차량 다시 켜기"},
	{ID: "recovery.vm-start", Kind: PartRecovery, Name: "VM 켜기"},
	{ID: "recovery.vm-nic-up", Kind: PartRecovery, Name: "VM NIC 잇기"},
	{ID: "recovery.service-start", Kind: PartRecovery, Name: "서비스 다시 시작"},
	{ID: "recovery.pod-ready", Kind: PartRecovery, Name: "새 파드 준비 기다리기"},
	{ID: "recovery.deployment-restore", Kind: PartRecovery, Name: "Deployment 개수 되돌리기"},
}

// Parts는 부품 전체를 돌려준다. 돌려받은 목록을 바꿔도 코드의 부품은 그대로다.
func Parts() []Part {
	out := make([]Part, len(parts))
	copy(out, parts)
	return out
}

// FindPart는 ID로 부품을 찾는다.
func FindPart(id string) (Part, bool) {
	for _, p := range parts {
		if p.ID == id {
			return p, true
		}
	}
	return Part{}, false
}

// IsFault는 장애 부품인지다.
func (p Part) IsFault() bool { return p.Kind == PartVehicleFault || p.Kind == PartInfraFault }

func (p Part) param(name string) (Param, bool) {
	for _, q := range p.Params {
		if q.Name == name {
			return q, true
		}
	}
	return Param{}, false
}

// HasParam은 부품이 그 이름의 값을 받는지다.
func (p Part) HasParam(name string) bool {
	_, ok := p.param(name)
	return ok
}

// ScenarioTypes는 코드에 있는 시나리오 종류다.
var ScenarioTypes = map[string]string{
	"constant-load":        "일정 부하",
	"concurrent-campaigns": "동시 다른 캠페인",
	"full-rollout":         "전체 일괄 배포",
	"canary-phased":        "카나리 단계 배포",
	"mixed-targets":        "대상 조건 섞기",
}

// Side는 쌍 안의 자리다.
type Side string

const (
	SideMain Side = "main"
	SideSub  Side = "sub"
)

// Target은 인프라 장애를 넣을 수 있는 대상이다. 같은 Pair의 Main과 Sub를 함께 내리면
// 서비스가 끊기므로 Conflict가 둘이 함께 내려가지 않게 막는다.
type Target struct {
	Name  string
	Class TargetClass
	Pair  string
	Side  Side
}

// Slot은 장애를 하나만 받는 장비다. VM의 서비스는 그 VM이고(rp-cdn-2:nginx → rp-cdn-2), VM과 워크로드는
// 이름 그대로다. 장애 스크립트의 target_slot과 같다.
func (t Target) Slot() string {
	if t.Class == TargetService {
		if host, _, ok := strings.Cut(t.Name, ":"); ok {
			return host
		}
	}
	return t.Name
}

// Conflict는 o에 끝나지 않은 장애가 있을 때 t에 장애를 넣지 못하는 이유다. 장비마다 장애는 하나이고,
// 같은 쌍의 반대쪽에는 앞 장애가 끝나야 넣는다. 함께 넣을 수 있으면 빈 문자열이다.
// 장애 스크립트의 conflict와 같다(catalog/faultscript_test.go가 대조).
func (t Target) Conflict(o Target) string {
	switch {
	case t.Slot() == o.Slot():
		return fmt.Sprintf("같은 장비(%s)에 끝나지 않은 장애가 있습니다", t.Slot())
	case t.Pair != "" && t.Pair == o.Pair && !t.SameSide(o):
		return fmt.Sprintf("같은 쌍(%s)의 반대쪽(%s)에 끝나지 않은 장애가 있습니다", t.Pair, o.Name)
	}
	return ""
}

// SameSide는 t와 o가 같은 쌍의 같은 쪽인지다. 그런 대상은 감지 신호(쌍의 VIP 주인·노드, 클러스터의 파드 수)를
// 함께 흔든다. 쌍이 없는 대상은 거짓이다.
func (t Target) SameSide(o Target) bool {
	return t.Pair != "" && t.Pair == o.Pair && t.Side == o.Side
}

// Untouchable은 장애를 넣지 않는 대상이다. 이름 앞부분이 같으면 막는다(vault-1, astra:nginx 등).
var Untouchable = []string{"vault", "log", "metric", "secure", "astra", "io"}

// targets는 orbit-infrastructure docs/vms.md·k3s.md의 VM과 #96·#97의 대상 목록이다.
var targets = buildTargets()

func buildTargets() []Target {
	var ts []Target
	vm := func(name, pair string, side Side, services ...string) {
		ts = append(ts, Target{Name: name, Class: TargetVM, Pair: pair, Side: side})
		for _, s := range services {
			ts = append(ts, Target{Name: name + ":" + s, Class: TargetService, Pair: pair, Side: side})
		}
	}
	vm("fw-1", "fw", SideMain, "keepalived")
	vm("fw-2", "fw", SideSub, "keepalived")
	for _, rp := range []string{"rp-core", "rp-ota", "rp-cdn"} {
		vm(rp+"-1", rp, SideMain, "nginx", "keepalived")
		vm(rp+"-2", rp, SideSub, "nginx", "keepalived")
	}
	clusters := []struct {
		name, pair string
		side       Side
		workloads  []string
	}{
		{"ota-main", "ota", SideMain, []string{"orbit-server", "traefik"}},
		{"ota-sub", "ota", SideSub, []string{"orbit-server", "traefik"}},
		{"cdn-main", "cdn", SideMain, []string{"edge", "traefik"}},
		{"cdn-sub", "cdn", SideSub, []string{"edge", "traefik"}},
	}
	for _, c := range clusters {
		for _, n := range []string{"1", "2", "3"} {
			vm(c.name+"-"+n, c.pair, c.side, "k3s")
		}
		for _, w := range c.workloads {
			ts = append(ts, Target{Name: c.name + "/" + w, Class: TargetWorkload, Pair: c.pair, Side: c.side})
		}
	}
	return ts
}

// Targets는 대상 전체를 돌려준다.
func Targets() []Target {
	out := make([]Target, len(targets))
	copy(out, targets)
	return out
}

// FindTarget은 이름으로 대상을 찾는다.
func FindTarget(name string) (Target, bool) {
	for _, t := range targets {
		if t.Name == name {
			return t, true
		}
	}
	return Target{}, false
}

// IsUntouchable은 손대지 않는 대상인지다. 이름의 VM·클러스터 부분으로 본다.
func IsUntouchable(name string) bool {
	host := strings.ToLower(name)
	if i := strings.IndexAny(host, ":/"); i >= 0 {
		host = host[:i]
	}
	for _, u := range Untouchable {
		if host == u || strings.HasPrefix(host, u+"-") {
			return true
		}
	}
	return false
}
