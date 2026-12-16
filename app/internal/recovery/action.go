package recovery

import (
	"context"
	"errors"
	"fmt"
	"regexp"
)

// Executor는 검사를 통과한 복구를 실행한다. Actions가 채운다.
type Executor interface {
	Execute(ctx context.Context, r Round, d Decision) error
}

// Actions는 복구 갈래별 실행 수단이다. 실행 서버(#105)가 io·astra·OTA 서버 호출로 채운다.
type Actions struct {
	// Infra는 io에서 `ssh orbit-fault <command>`를 부른다. command는 InfraCommand가 만든
	// "<복구 부품> <대상>"이고, 장애 스크립트(infra-fault/orbit-fault.sh)가 지금 장애의 복구 짝·대상인지 다시 본다.
	// 자동 복구가 이미 되돌린 장애면 스크립트가 마지막 장애의 같은 복구를 정한 시간 안에서 다시 실행하고 성공으로 답한다.
	Infra func(ctx context.Context, command string) error
	// Vehicle은 이번 회차 차량 장애를 받은 차량에 복구 부품(action)을 실행한다.
	Vehicle func(ctx context.Context, action string, r Round) error
	// DeactivateCampaign은 OTA 서버에서 캠페인을 비활성으로 바꾼다.
	DeactivateCampaign func(ctx context.Context, name string) error
}

// errNotWired는 실행 수단이 연결되지 않았을 때다.
var errNotWired = errors.New("실행 수단이 연결되지 않았습니다")

// safeWord는 장애 스크립트가 받는 글자(소문자·숫자·.:/-)다.
var safeWord = regexp.MustCompile(`^[a-z0-9.:/-]+$`)

// InfraCommand는 장애 스크립트에 넘길 "<복구 부품> <대상>"을 만든다. 스크립트가 받지 않는 글자가 있으면 오류다.
func InfraCommand(action, target string) (string, error) {
	for _, w := range []string{action, target} {
		if !safeWord.MatchString(w) {
			return "", fmt.Errorf("장애 스크립트가 받지 않는 값 %q", w)
		}
	}
	return action + " " + target, nil
}

// Execute는 검사를 통과한 복구를 갈래에 맞는 수단으로 실행한다. 통과하지 않은 결과는 실행하지 않는다.
func (a Actions) Execute(ctx context.Context, r Round, d Decision) error {
	if !d.OK() {
		return fmt.Errorf("검사를 통과하지 않은 복구 요청입니다(%s)", d.Verdict)
	}
	req := d.Request
	switch d.Entry.Kind {
	case KindInfra:
		if a.Infra == nil {
			return fmt.Errorf("인프라 복구: %w", errNotWired)
		}
		cmd, err := InfraCommand(req.Action, req.Target)
		if err != nil {
			return err
		}
		return a.Infra(ctx, cmd)
	case KindVehicle:
		if a.Vehicle == nil {
			return fmt.Errorf("차량 복구: %w", errNotWired)
		}
		return a.Vehicle(ctx, req.Action, r)
	case KindCampaign:
		if a.DeactivateCampaign == nil {
			return fmt.Errorf("캠페인 비활성: %w", errNotWired)
		}
		return a.DeactivateCampaign(ctx, req.Target)
	}
	return fmt.Errorf("모르는 복구 갈래 %q", d.Entry.Kind)
}
