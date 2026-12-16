package main

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
)

// ---- 인프라 장애 ----
// 앱 → io(SSH) → astra 장애 스크립트(전용 키, 강제 명령). 종류·대상은 catalog 목록만 고를 수 있다.
// 길이 뒤 복구는 앱이 부른다. io에서 도는 복구 타이머는 자동 복구(#98)가 맡는다.

// eventInfraFault는 인프라 장애 진행 줄(넣음·핀·복구)을 화면 기록으로 보낸다.
const eventInfraFault = "infra-fault:log"

// InfraFaultLine은 화면 기록 한 줄이다.
type InfraFaultLine struct {
	Text string `json:"text"`
	Err  bool   `json:"err"`
}

func (a *App) infraLog(text string, isErr bool) {
	log.Printf("인프라 장애: %s", text)
	runtime.EventsEmit(a.ctx, eventInfraFault, InfraFaultLine{Text: text, Err: isErr})
}

// InfraFaultOptions는 고를 수 있는 인프라 장애 종류와 대상이다.
func (a *App) InfraFaultOptions() faults.InfraOptions { return faults.Options() }

// InfraFaultImpact는 넣기 전 확인 창에 보일 영향 범위다. 목록에 없으면 오류다.
func (a *App) InfraFaultImpact(part, target string, durationSec int) (string, error) {
	f, err := faults.NewInfraFault(part, target, durationSec)
	if err != nil {
		return "", err
	}
	return f.Impact(), nil
}

// InjectInfraFault는 인프라 장애를 넣고, 넣으면 Grafana 핀을 남긴 뒤, 길이가 지나면
// 복구 짝을 부른다. 끝날 때까지 돌아오지 않는다. 오류도 기록 줄로 보낸다.
func (a *App) InjectInfraFault(part, target string, durationSec int) (faults.InfraResult, error) {
	f, err := faults.NewInfraFault(part, target, durationSec)
	if err != nil {
		a.infraLog(err.Error(), true)
		return faults.InfraResult{}, err
	}
	ctx, cancel := context.WithTimeout(a.ctx, time.Duration(durationSec)*time.Second+10*time.Minute)
	defer cancel()
	res, err := a.injector().InjectInfra(ctx, f, func(out string) {
		a.infraLog(f.Label()+" 넣음: "+out, false)
		if _, perr := a.AddPin(infraPinCategory(f.Target.Name), "인프라 장애 "+f.Label(), 0); perr != nil {
			a.infraLog("핀을 남기지 못했습니다: "+perr.Error(), true)
		}
	})
	if err != nil {
		a.infraLog(err.Error(), true)
	} else {
		a.infraLog(f.Label()+" 되돌림: "+res.RecoveryOutput, false)
	}
	return res, err
}

// RecoverInfraFault는 지금 장애의 복구 짝을 부른다. 앱이 복구를 부르지 못했을 때 쓴다.
func (a *App) RecoverInfraFault(part, target string) (string, error) {
	f, err := faults.FindInfraFault(part, target)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Minute)
	defer cancel()
	return a.injector().RecoverInfra(ctx, f)
}

// InfraFaultStatus는 astra에 풀리지 않은 장애가 있는지 읽는다. 없으면 none이다.
func (a *App) InfraFaultStatus() (string, error) {
	ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
	defer cancel()
	return a.injector().InfraStatus(ctx)
}

// infraPinCategory는 대상에 맞는 핀 분류다. fw는 망, CDN 쪽 rp·클러스터는 CDN, 나머지는 서버다.
func infraPinCategory(target string) string {
	switch {
	case strings.HasPrefix(target, "fw-"):
		return "NETWORK"
	case strings.HasPrefix(target, "rp-cdn-"), strings.HasPrefix(target, "cdn-"):
		return "CDN"
	default:
		return "SERVER"
	}
}
