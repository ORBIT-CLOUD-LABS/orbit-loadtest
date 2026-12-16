// Package faults는 장애를 건다. 차량 장애는 고른 차량에만 걸린다(차량마다 네트워크
// 공간이 따로라 다른 차량에는 영향이 없다). 인프라 장애(infra.go)는 io를 거쳐 astra의
// 장애 스크립트를 부른다.
package faults

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/remote"
)

// Injector는 io에서 장애 주입 명령을 실행한다.
type Injector struct {
	Runner   remote.Runner
	Netshoot string
	// Infra는 인프라 장애 스크립트에 붙는 방법이다. 빈 값이면 ~/.ssh/config의 FaultHost를 쓴다.
	Infra InfraSSH
	// Wait는 인프라 장애 길이를 기다린다. 비어 있으면 실제로 기다린다(시험에서 바꾼다).
	Wait func(ctx context.Context, d time.Duration) error
}

// Netem은 지연(ms), 손실(%), 대역 제한(kbit/s)을 건다. 모두 0이면 오류다.
type Netem struct {
	DelayMS     int     `json:"delayMs"`
	JitterMS    int     `json:"jitterMs"`
	LossPercent float64 `json:"lossPercent"`
	RateKbit    int     `json:"rateKbit"`
}

// NetemScript는 차량 컨테이너의 네트워크 공간에 들어가 tc netem을 건다.
func NetemScript(ids []string, n Netem, netshoot string) (string, error) {
	if n.DelayMS < 0 || n.JitterMS < 0 || n.RateKbit < 0 || n.LossPercent < 0 || n.LossPercent > 100 {
		return "", fmt.Errorf("지연·흔들림·대역은 0 이상, 손실은 0~100%%다")
	}
	if n.DelayMS == 0 && n.LossPercent == 0 && n.RateKbit == 0 {
		return "", fmt.Errorf("지연, 손실, 대역 제한 중 하나는 넣는다")
	}
	args := []string{"tc", "qdisc", "replace", "dev", "eth0", "root", "netem"}
	if n.DelayMS > 0 {
		args = append(args, "delay", fmt.Sprintf("%dms", n.DelayMS))
		if n.JitterMS > 0 {
			args = append(args, fmt.Sprintf("%dms", n.JitterMS))
		}
	}
	if n.LossPercent > 0 {
		args = append(args, "loss", fmt.Sprintf("%g%%", n.LossPercent))
	}
	if n.RateKbit > 0 {
		args = append(args, "rate", fmt.Sprintf("%dkbit", n.RateKbit))
	}
	return perVehicle(ids, func(id string) string {
		return inNetns(id, netshoot, strings.Join(args, " "))
	}), nil
}

// ClearNetemScript는 netem을 지운다. 걸려 있지 않아도 오류로 보지 않는다.
func ClearNetemScript(ids []string, netshoot string) string {
	return perVehicle(ids, func(id string) string {
		return inNetns(id, netshoot, "tc qdisc del dev eth0 root 2>/dev/null; true")
	})
}

func inNetns(id, netshoot, cmd string) string {
	q := remote.Quote
	return fmt.Sprintf("docker run --rm --net container:%s --cap-add NET_ADMIN --entrypoint sh %s -c %s", q(id), q(netshoot), q(cmd))
}

// DisconnectScript는 차량을 붙어 있는 네트워크에서 모두 떼어 낸다. 다시 붙일
// 네트워크는 ReconnectScript가 현황에서 받는다.
func DisconnectScript(ids []string) string {
	return perVehicle(ids, func(id string) string {
		q := remote.Quote(id)
		return fmt.Sprintf(`for n in $(docker inspect --format '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' %s); do docker network disconnect "$n" %s; done`, q, q)
	})
}

// ReconnectScript는 떼어 낸 차량을 차량 ID에 맞는 네트워크에 다시 붙인다.
func ReconnectScript(ids []string, networkOf func(id string) string) string {
	return perVehicle(ids, func(id string) string {
		return fmt.Sprintf("docker network connect %s %s", remote.Quote(networkOf(id)), remote.Quote(id))
	})
}

// KillScript는 차량을 강제로 죽이고 afterSec초 뒤 다시 켠다. afterSec이 0보다
// 작으면 다시 켜지 않는다.
func KillScript(ids []string, afterSec int) string {
	q := make([]string, len(ids))
	for i, id := range ids {
		q[i] = remote.Quote(id)
	}
	all := strings.Join(q, " ")
	s := "docker kill " + all + " >/dev/null\n"
	if afterSec >= 0 {
		s += fmt.Sprintf("sleep %d\ndocker start %s >/dev/null\n", afterSec, all)
	}
	return s
}

// Later는 script를 afterSec초 뒤 io에서 따로 실행되게 한다. 앱을 닫거나 SSH가
// 끊겨도 io에서 그대로 돈다(장애 자동 풀기). afterSec이 0 이하면 빈 문자열이다.
func Later(afterSec int, script string) string {
	if afterSec <= 0 || script == "" {
		return ""
	}
	inner := fmt.Sprintf("sleep %d\n%s", afterSec, script)
	return fmt.Sprintf("nohup sh -c %s >/dev/null 2>&1 &\n", remote.Quote(inner))
}

func perVehicle(ids []string, line func(id string) string) string {
	var b strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&b, "( %s ) && echo ok %s || echo fail %s\n", line(id), remote.Quote(id), remote.Quote(id))
	}
	return b.String()
}

// Run은 script를 실행하고 실패한 차량 수를 센다.
func (f Injector) Run(ctx context.Context, script string) (ok, failed int, err error) {
	out, err := f.Runner.Run(ctx, script)
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(l, "ok "):
			ok++
		case strings.HasPrefix(l, "fail "):
			failed++
		}
	}
	return ok, failed, err
}
