package faults

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/remote"
)

// 인프라 장애는 io에서 전용 키로 astra의 장애 스크립트(infra-fault/orbit-fault.sh)를 부른다.
// 부품 ID와 대상 이름은 catalog와 같고, 스크립트도 같은 목록만 받는다.

// FaultHost는 io의 ~/.ssh/config에 둔 장애 스크립트 접속 이름이다(docs/io-setup.md 인프라 장애 키).
const FaultHost = "orbit-fault"

// MaxInfraDurationSec는 길이 상한이다. 복구는 부른 쪽이 길이를 재고 부르므로, 길게 두면
// 그동안 부른 쪽이 꺼졌을 때 장애가 오래 남는다.
const MaxInfraDurationSec = 3600

// recoveryTimeout은 길이를 기다리던 중 취소돼도 복구를 마저 부를 때 주는 시간이다.
// 파드 준비 기다리기(스크립트 ROLLOUT_TIMEOUT 300s)보다 길다.
const recoveryTimeout = 6 * time.Minute

// InfraKind는 화면에서 고를 수 있는 인프라 장애 종류다.
type InfraKind struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Targets      string `json:"targets"`
	Recovery     string `json:"recovery"`
	RecoveryName string `json:"recoveryName"`
	// Timed는 길이를 받는지다. 받지 않으면(파드 강제 삭제) 넣자마자 복구(준비 기다리기)를 부른다.
	Timed bool `json:"timed"`
}

// InfraTarget은 인프라 장애 대상이다.
type InfraTarget struct {
	Name  string `json:"name"`
	Class string `json:"class"`
	Pair  string `json:"pair"`
	Side  string `json:"side"`
}

// InfraOptions는 고를 수 있는 종류와 대상 전체다. catalog에 없는 것은 들어가지 않는다.
type InfraOptions struct {
	Kinds   []InfraKind   `json:"kinds"`
	Targets []InfraTarget `json:"targets"`
}

// Options는 catalog의 인프라 장애 부품과 대상으로 고를 수 있는 목록을 만든다.
func Options() InfraOptions {
	var o InfraOptions
	for _, p := range catalog.Parts() {
		if p.Kind != catalog.PartInfraFault {
			continue
		}
		rec, _ := catalog.FindPart(p.Recovery)
		o.Kinds = append(o.Kinds, InfraKind{
			ID: p.ID, Name: p.Name, Targets: string(p.Targets),
			Recovery: p.Recovery, RecoveryName: rec.Name, Timed: timed(p),
		})
	}
	for _, t := range catalog.Targets() {
		if catalog.IsUntouchable(t.Name) {
			continue
		}
		o.Targets = append(o.Targets, InfraTarget{Name: t.Name, Class: string(t.Class), Pair: t.Pair, Side: string(t.Side)})
	}
	return o
}

func timed(p catalog.Part) bool {
	for _, q := range p.Params {
		if q.Name == catalog.ParamDurationSec {
			return true
		}
	}
	return false
}

// InfraFault는 검사를 통과한 인프라 장애 하나다. NewInfraFault로만 만든다.
type InfraFault struct {
	Part        catalog.Part
	Recovery    catalog.Part
	Target      catalog.Target
	DurationSec int
}

// NewInfraFault는 부품·대상·길이를 catalog와 대조한다. 목록에 없는 부품·대상, 갈래가 다른
// 대상, 손대지 않는 대상은 거부한다. 길이를 받는 부품은 1~MaxInfraDurationSec초, 받지
// 않는 부품은 0이어야 한다.
func NewInfraFault(partID, target string, durationSec int) (InfraFault, error) {
	f, err := FindInfraFault(partID, target)
	if err != nil {
		return InfraFault{}, err
	}
	switch p := f.Part; {
	case timed(p) && (durationSec < 1 || durationSec > MaxInfraDurationSec):
		return InfraFault{}, fmt.Errorf("%s 길이는 1~%d초입니다: %d", p.Name, MaxInfraDurationSec, durationSec)
	case !timed(p) && durationSec != 0:
		return InfraFault{}, fmt.Errorf("%s은(는) 길이를 받지 않습니다", p.Name)
	}
	f.DurationSec = durationSec
	return f, nil
}

// FindInfraFault는 길이 없이 부품·대상만 catalog와 대조한다. 이미 넣은 장애를 되돌릴 때 쓴다.
func FindInfraFault(partID, target string) (InfraFault, error) {
	p, ok := catalog.FindPart(partID)
	if !ok || p.Kind != catalog.PartInfraFault {
		return InfraFault{}, fmt.Errorf("인프라 장애 목록에 없는 종류입니다: %q", partID)
	}
	t, ok := catalog.FindTarget(target)
	if !ok || catalog.IsUntouchable(t.Name) {
		return InfraFault{}, fmt.Errorf("인프라 장애 목록에 없는 대상입니다: %q", target)
	}
	if t.Class != p.Targets {
		return InfraFault{}, fmt.Errorf("%s은(는) %s 대상을 받습니다: %q는 %s", p.Name, p.Targets, target, t.Class)
	}
	rec, ok := catalog.FindPart(p.Recovery)
	if !ok {
		return InfraFault{}, fmt.Errorf("%s의 복구 짝이 목록에 없습니다: %q", p.Name, p.Recovery)
	}
	return InfraFault{Part: p, Recovery: rec, Target: t}, nil
}

// Label은 기록·핀에 남길 한 줄이다(종류 · 대상 · 길이).
func (f InfraFault) Label() string {
	s := f.Part.Name + " " + f.Target.Name
	if f.DurationSec > 0 {
		s += fmt.Sprintf(" %d초", f.DurationSec)
	}
	return s
}

// Impact는 넣기 전 확인 창에 보일 영향 범위다.
func (f InfraFault) Impact() string {
	host, sub := f.Target.Name, ""
	if i := strings.IndexAny(host, ":/"); i >= 0 {
		host, sub = host[:i], host[i+1:]
	}
	var lines []string
	switch f.Part.ID {
	case "infra.vm-poweroff":
		lines = append(lines, host+" VM이 꺼집니다. 그 VM의 서비스가 모두 멈춥니다.")
	case "infra.vm-nic-down":
		lines = append(lines, host+" VM의 안쪽 NIC가 끊깁니다. VM은 켜져 있지만 망에서 떨어집니다.")
	case "infra.service-stop":
		lines = append(lines, host+" VM의 "+sub+"가 멈춥니다.")
	case "infra.pod-delete":
		lines = append(lines, host+" 클러스터의 "+sub+" 파드 하나가 강제로 지워집니다.")
	case "infra.deployment-zero":
		lines = append(lines, host+" 클러스터의 "+sub+" 파드가 모두 내려갑니다(개수 0).")
	default:
		lines = append(lines, f.Part.Name+": "+f.Target.Name)
	}
	if other := f.otherSide(); len(other) > 0 {
		lines = append(lines, fmt.Sprintf("%s 쌍의 %s 쪽입니다. 같은 쌍의 %s가 받아야 합니다.", f.Target.Pair, f.Target.Side, strings.Join(other, ", ")))
	}
	if f.DurationSec > 0 {
		lines = append(lines, fmt.Sprintf("%d초 뒤 %s(으)로 되돌립니다. 그동안 앱을 닫으면 복구가 불리지 않습니다.", f.DurationSec, f.Recovery.Name))
	} else {
		lines = append(lines, "넣은 뒤 바로 "+f.Recovery.Name+"까지 합니다.")
	}
	return strings.Join(lines, "\n")
}

// otherSide는 같은 쌍 반대쪽의 같은 갈래 대상이다. 서비스·워크로드는 같은 이름만 본다.
func (f InfraFault) otherSide() []string {
	if f.Target.Pair == "" {
		return nil
	}
	suffix := ""
	if i := strings.IndexAny(f.Target.Name, ":/"); i >= 0 {
		suffix = f.Target.Name[i:]
	}
	var out []string
	for _, t := range catalog.Targets() {
		if t.Pair == f.Target.Pair && t.Side != f.Target.Side && t.Class == f.Target.Class && strings.HasSuffix(t.Name, suffix) {
			out = append(out, t.Name)
		}
	}
	return out
}

// InfraScript는 io에서 장애 스크립트에 동작 하나를 보낸다. 받는 쪽이 강제 명령이라
// 셸 없이 SSH_ORIGINAL_COMMAND로 읽는다.
func InfraScript(args ...string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = remote.Quote(a)
	}
	return fmt.Sprintf("ssh -o BatchMode=yes %s %s\n", FaultHost, strings.Join(q, " "))
}

// InfraResult는 인프라 장애를 넣고 되돌린 결과다. 출력은 장애 스크립트가 남긴 줄이다.
type InfraResult struct {
	Fault          string `json:"fault"`
	Output         string `json:"output"`
	Recovered      bool   `json:"recovered"`
	RecoveryOutput string `json:"recoveryOutput"`
}

// InjectInfra는 장애를 넣고, 길이만큼 기다린 뒤 복구 짝을 부른다. 길이를 받지 않는 부품은
// 바로 복구를 부른다. 넣기에 성공하면 onInjected를 부른다(핀·기록). 기다리는 중 ctx가
// 끝나도 복구는 따로 시간을 주어 마저 부른다.
func (f Injector) InjectInfra(ctx context.Context, fault InfraFault, onInjected func(output string)) (InfraResult, error) {
	res := InfraResult{Fault: fault.Label()}
	out, err := f.Runner.Run(ctx, InfraScript(fault.Part.ID, fault.Target.Name))
	res.Output = strings.TrimSpace(out)
	if err != nil {
		return res, fmt.Errorf("%s 넣기: %w", fault.Label(), err)
	}
	if onInjected != nil {
		onInjected(res.Output)
	}
	waitErr := f.wait(ctx, time.Duration(fault.DurationSec)*time.Second)
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recoveryTimeout)
	defer cancel()
	out, err = f.Runner.Run(rctx, InfraScript(fault.Recovery.ID, fault.Target.Name))
	res.RecoveryOutput = strings.TrimSpace(out)
	if err != nil {
		return res, fmt.Errorf("%s %s: %w", fault.Target.Name, fault.Recovery.Name, err)
	}
	res.Recovered = true
	if waitErr != nil {
		return res, fmt.Errorf("길이를 다 기다리지 못하고 되돌렸습니다: %w", waitErr)
	}
	return res, nil
}

// RecoverInfra는 지금 장애의 복구 짝을 부른다. 넣은 뒤 복구가 불리지 못했을 때 쓴다.
func (f Injector) RecoverInfra(ctx context.Context, fault InfraFault) (string, error) {
	out, err := f.Runner.Run(ctx, InfraScript(fault.Recovery.ID, fault.Target.Name))
	return strings.TrimSpace(out), err
}

// InfraStatus는 풀리지 않은 장애를 읽는다. 없으면 none이다.
func (f Injector) InfraStatus(ctx context.Context) (string, error) {
	out, err := f.Runner.Run(ctx, InfraScript("status"))
	return strings.TrimSpace(out), err
}

func (f Injector) wait(ctx context.Context, d time.Duration) error {
	if f.Wait != nil {
		return f.Wait(ctx, d)
	}
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
