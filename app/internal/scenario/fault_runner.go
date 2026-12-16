package scenario

import (
	"context"
	"fmt"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
)

// faultLate는 장애를 넣을 때가 이만큼 넘게 지났으면 넣지 않고 건너뛰는 기준이다. 틱 주기(15초)만큼 늦는 것은
// 넣고, 앱을 닫았다 연 것처럼 많이 늦으면 다른 시각에 넣은 장애가 되어 회차끼리 비교할 수 없으므로 넣지 않는다.
const faultLate = 2 * time.Minute

// dueFault는 넣을 때가 된 장애 하나다.
type dueFault struct {
	fault faults.InfraFault
	at    time.Time
	label string
}

// injectFaults는 때가 된 시나리오 장애를 넣는다. 장애마다 한 번만 보고(넣었든 건너뛰었든) 실행 상태에 남겨,
// 다시 켜도 같은 장애를 다시 넣지 않는다. 넣기는 실행기 잠금 밖에서 차례로 하고, 앞 장애가 아직 안 풀려
// 거부되면 건너뛰고 기록한다. r.mu를 잡고 부른다.
func (r *Runner) injectFaults(ctx context.Context, now time.Time) {
	if !r.st.Running {
		return
	}
	var due []dueFault
	visit := func(where string, base time.Time, list []catalog.Step, sent []bool) {
		if base.IsZero() {
			return
		}
		for j, st := range list {
			if j >= len(sent) || sent[j] {
				continue
			}
			f, after, err := faultSpec(st)
			at := base.Add(after)
			if err == nil && now.Before(at) {
				continue
			}
			sent[j] = true
			label := fmt.Sprintf("%s 장애 %d", where, j+1)
			switch {
			case err != nil:
				r.logf("%s 건너뜀 · %s", label, err)
			case now.Sub(at) > faultLate:
				r.logf("%s 건너뜀 · %s · 정한 때 %s보다 %s 늦음", label, f.Label(), at.Local().Format("15:04:05"), dur(now.Sub(at)))
			case r.st.Paused:
				r.logf("%s 건너뜀 · %s · 일시 중지 중", label, f.Label())
			case r.deps.Fault == nil:
				r.logf("%s 건너뜀 · %s · 장애 넣기가 연결되지 않음", label, f.Label())
			default:
				due = append(due, dueFault{fault: f, at: at, label: label})
			}
		}
	}
	for i := range r.st.Phases {
		p := &r.st.Phases[i]
		visit(fmt.Sprintf("%d단계", i+1), p.StartAt, r.st.Scenario.Phases[i].Faults, p.FaultsSent)
	}
	if st := r.st.Steady; st != nil && len(st.Sections) > 1 {
		visit("유지 구간", st.Sections[1].Start, r.st.Scenario.Steady.Faults, st.FaultsSent)
	}
	if len(due) == 0 {
		return
	}
	// 넣기 전에 넣었다고 남겨 둔다. 넣는 사이 꺼졌다 다시 떠도 같은 장애를 두 번 넣지 않는다(빠질 수는 있음).
	r.publish()
	r.faults.Add(1)
	go r.runFaults(context.WithoutCancel(ctx), r.st.StartedAt, r.st.Scenario.Title, due)
}

// runFaults는 장애를 차례로 넣는다. 넣으면 돌아오는 Deps.Fault가 복구까지 맡는다. 결과는 같은 실행이
// 아직 이어지고 있을 때만 실행 기록에 남긴다.
func (r *Runner) runFaults(ctx context.Context, started time.Time, title string, due []dueFault) {
	defer r.faults.Done()
	for _, d := range due {
		err := r.deps.Fault(ctx, d.fault, fmt.Sprintf("시나리오 %s · %s", title, d.label))
		r.mu.Lock()
		if r.st.StartedAt.Equal(started) {
			if err != nil {
				r.logf("%s 건너뜀 · %s · %s", d.label, d.fault.Label(), err)
			} else {
				r.logf("%s 넣음 · %s · 정한 때 %s", d.label, d.fault.Label(), d.at.Local().Format("15:04:05"))
			}
			r.publish()
		}
		r.mu.Unlock()
	}
}

// WaitFaults는 넣고 있는 시나리오 장애가 들어갈(또는 거부될) 때까지 기다린다. 복구는 기다리지 않는다.
// 실행이 끝난 뒤 실행 기록을 마저 남기고 정리할 때 부른다.
func (r *Runner) WaitFaults() { r.faults.Wait() }
