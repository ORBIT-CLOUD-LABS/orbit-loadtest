package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faultrun"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// faultCheck는 회차 장애를 넣을 때가 됐는지 다시 보는 간격이다.
const faultCheck = 5 * time.Second

// faultRuns는 인프라 장애 자동 복구다. *faultrun.Manager가 채운다. 회차·시나리오 장애는 한 번에 하나만 넣으므로
// 장비가 달라도 앞 장애가 끝나야 받는 InjectAlone으로 넣는다(사람이 넣는 장애는 장비가 다르면 함께 받는다).
type faultRuns interface {
	InjectAlone(ctx context.Context, f faults.InfraFault, owner string) (faultrun.Record, error)
	Wait(ctx context.Context, id int64) (faultrun.Record, error)
	Status() faultrun.Status
}

// roundFaults는 일정 회차의 장애(runserver.RoundFaults)를 인프라 장애 자동 복구로 넣고 되돌린다.
// 넣은 장애는 faultrun이 길이가 지나면 복구 짝으로 되돌리고 기록지·핀을 남긴다. 복구에 실패하면 faultrun이
// 다음 장애를 막고, 이 회차는 실패로 끝나 일정이 꺼진다(일정은 막힘이 풀릴 때까지 새 회차도 넣지 않는다).
type roundFaults struct {
	runs  faultRuns
	every time.Duration
	now   func() time.Time
}

// owner는 회차 장애 기록의 넣은 쪽이다. 서버가 다시 떠 Run이 다시 불려도 이것으로 이미 넣은 장애를 찾는다.
func owner(runID string) string { return "일정 " + runID }

func (r roundFaults) Run(ctx context.Context, runID string, f runserver.RoundFault, state func() scenario.State, logf func(string, ...any)) error {
	if len(f.Targets) != 1 {
		return fmt.Errorf("인프라 장애 대상은 하나여야 합니다(%d개)", len(f.Targets))
	}
	fault, err := faults.NewInfraFault(f.Part, f.Targets[0], int(f.Values[catalog.ParamDurationSec]))
	if err != nil {
		return err
	}
	rec, found := r.injected(runID)
	if !found {
		if !r.waitDue(ctx, f, state) {
			logf("회차가 끝나 장애 %s를 넣지 않음", fault.Label())
			return nil
		}
		if rec, err = r.runs.InjectAlone(ctx, fault, owner(runID)); err != nil {
			return err
		}
		logf("인프라 장애 #%d 넣음: %s (%d초 뒤 자동 복구)", rec.ID, fault.Label(), fault.DurationSec)
	}
	return r.waitRecovered(ctx, rec, logf)
}

// injected는 이 회차가 이미 넣은 장애 기록이다.
func (r roundFaults) injected(runID string) (faultrun.Record, bool) {
	for _, rec := range r.runs.Status().Recent {
		if rec.Owner == owner(runID) {
			return rec, true
		}
	}
	return faultrun.Record{}, false
}

// waitDue는 장애를 넣을 때(시작에서 At분, 또는 진행률 At%)까지 기다린다. 그 전에 회차가 끝나면 거짓이다.
func (r roundFaults) waitDue(ctx context.Context, f runserver.RoundFault, state func() scenario.State) bool {
	every := r.every
	if every <= 0 {
		every = faultCheck
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for !due(f, state(), r.clock()) {
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
		}
	}
	return true
}

func (r roundFaults) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

// due는 장애를 넣을 때가 됐는지다. 진행률은 단계별 배포의 모든 단계 대상 차량 가운데 끝난 차량 비율이다.
func due(f runserver.RoundFault, st scenario.State, now time.Time) bool {
	if st.StartedAt.IsZero() {
		return false
	}
	if f.From != catalog.AtProgress {
		return !now.Before(st.StartedAt.Add(time.Duration(f.At * float64(time.Minute))))
	}
	done, total := 0, 0
	for _, p := range st.Phases {
		done, total = done+p.Done, total+p.Total
	}
	return total > 0 && float64(done)*100/float64(total) >= f.At
}

// waitRecovered는 넣은 장애가 끝날(복구 끝·실패) 때까지 기다린다. 회차가 끝나도 되돌리기는 끝까지 기다리고,
// 서버가 꺼질 때만 기다리지 않는다(faultrun이 다시 뜰 때 복구 타이머를 이어 간다).
func (r roundFaults) waitRecovered(ctx context.Context, rec faultrun.Record, logf func(string, ...any)) error {
	wctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		if errors.Is(context.Cause(ctx), runserver.ErrServerStopping) {
			cancel()
		}
	})
	defer stop()
	done, err := waitDone(wctx, r.runs, rec.ID)
	if err != nil {
		return err
	}
	logf("인프라 장애 #%d %s", done.ID, done.State)
	return nil
}

// waitDone은 id 장애가 끝날 때까지 기다린다. 복구에 실패했으면 오류다.
func waitDone(ctx context.Context, runs faultRuns, id int64) (faultrun.Record, error) {
	done, err := runs.Wait(ctx, id)
	if err != nil {
		return done, err
	}
	if done.State == faultrun.StateFailed {
		return done, fmt.Errorf("인프라 장애 #%d %s 복구 실패(다음 장애를 막음): %s", done.ID, done.Label, done.Error)
	}
	return done, nil
}

// scenarioFaults는 시나리오 장애(#101)를 회차 장애와 같은 자동 복구로 넣고 기다리는 runserver.ScenarioFaults다.
// 길이 뒤 되돌리기·감지·핀·기록지는 faultrun이 맡는다. 앞 장애가 끝나지 않았거나 막혀 있으면 faultrun이
// 거부하고(ErrBusy·ErrBlocked) 실행기가 건너뛰어 기록한다.
type scenarioFaults struct{ runs faultRuns }

func (s scenarioFaults) Inject(ctx context.Context, f faults.InfraFault, owner string) (int64, error) {
	rec, err := s.runs.InjectAlone(ctx, f, owner)
	return rec.ID, err
}

func (s scenarioFaults) Wait(ctx context.Context, id int64) error {
	_, err := waitDone(ctx, s.runs, id)
	return err
}

// faultGate는 일정이 보는 인프라 장애 막힘 상태다.
type faultGate struct{ runs faultRuns }

func (g faultGate) Blocked() string {
	if b := g.runs.Status().Blocked; b != nil {
		return fmt.Sprintf("#%d %s: %s", b.ID, b.Label, b.Error)
	}
	return ""
}
