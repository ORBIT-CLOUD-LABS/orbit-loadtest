package runserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// RoundFault는 회차에 넣는 장애 하나다. 일정(#105)이 검사를 통과한 계획(plan.Run.Fault)과 목록 항목으로 채운다.
// 한 회차의 장애는 하나라 작업에도 하나만 담는다.
type RoundFault struct {
	// Item은 목록의 장애 항목 ID, Part는 그 항목의 장애 부품 ID다(복구 짝은 catalog가 정한다).
	Item string `json:"item"`
	Part string `json:"part"`
	// Targets는 인프라 장애 대상이다. 차량 장애는 비우고 값 vehicles로 차량 수를 정한다.
	Targets []string `json:"targets,omitempty"`
	// Values는 장애 값이다. 길이는 durationSec다.
	Values map[string]float64 `json:"values,omitempty"`
	// At은 넣는 때이고, From은 그 기준(catalog.AtStart면 시작에서 분, catalog.AtProgress면 진행률 %)이다.
	At   float64 `json:"at"`
	From string  `json:"from,omitempty"`
}

// RoundFaults는 회차가 도는 동안 장애를 넣고 길이가 지나면 자동으로 되돌린다. 장애 자동 복구(#98, faultrun)가 채운다.
type RoundFaults interface {
	// Run은 정한 때에 f를 넣고 길이가 지나면 복구 짝으로 되돌린다. ctx가 끝나면(시나리오 끝·취소·회차 제한 시간)
	// 아직 남은 장애를 되돌린 뒤 돌아오고, 서버 종료(이유 ErrServerStopping)면 바로 돌아온다. 서버가 다시 떠
	// 작업을 이어 가면 Run이 다시 불리므로 같은 회차에 장애를 두 번 넣지 않아야 한다. state는 지금 실행 상태
	// (진행률 기준 시점에 쓴다)다.
	// 되돌리지 못했으면 오류를 돌려준다. 작업이 실패로 끝나 일정이 다음 회차를 넣지 않는다.
	Run(ctx context.Context, runID string, f RoundFault, state func() scenario.State, logf func(string, ...any)) error
}

// RoundFaults.Run의 ctx가 끝난 이유(context.Cause)다. ErrRoundEnded면 회차가 끝났으니 남은 장애를 되돌린 뒤
// 돌아오고, ErrServerStopping이면 서버가 꺼지는 것이라 기다리지 않고 돌아온다(다시 뜨면 작업과 함께 이어 감).
var (
	ErrRoundEnded     = errors.New("회차가 끝났습니다")
	ErrServerStopping = errors.New("실행 서버가 꺼집니다")
)

// ErrNoFaults는 장애가 있는 작업인데 장애 넣기·자동 복구가 연결되지 않았을 때다. 넣은 장애를 되돌릴 수 없으므로 시작하지 않는다.
var ErrNoFaults = errors.New("장애 넣기·자동 복구가 연결되지 않아 장애가 있는 회차를 시작하지 않습니다")

// ErrTwoFaults는 회차 장애(ScenarioJob.Fault)와 시나리오 장애(#101)가 함께 있는 작업이다. 한 회차의 장애는
// 하나라는 원칙(계획 검사·장애 기록지)을 지키려고 시작하지 않는다. 일정은 상시 시험 틀에 시나리오 장애를 두지 않는다.
var ErrTwoFaults = errors.New("한 회차에는 장애를 하나만 넣습니다. 회차 장애와 시나리오 장애가 함께 있어 시작하지 않습니다")

// serverStopping은 작업 ctx(Execute가 받은 것)가 서버 종료로 끝났는지다. 작업 취소(runqueue.ErrCanceled)는 아니다.
// 장애 되돌리기는 작업이 끝나거나 취소돼도 끝까지 기다리고, 서버가 꺼질 때만 기다리지 않는다(다시 뜨면 이어 감).
func serverStopping(ctx context.Context) bool {
	return ctx.Err() != nil && !errors.Is(context.Cause(ctx), runqueue.ErrCanceled)
}

// CheckFaults는 작업의 장애를 넣을 수 있는지 본다. roundFaults·scenarioFaults는 회차 장애(Fault)와 시나리오
// 장애(#101)를 넣고 되돌릴 곳이 연결됐는지다. 한 회차에는 장애 하나라는 원칙으로 둘이 함께 있으면 ErrTwoFaults다.
// 실행기와 일정이 같이 쓴다.
func (j ScenarioJob) CheckFaults(roundFaults, scenarioFaults bool) error {
	switch {
	case j.Fault != nil && j.Scenario.HasFaults():
		return ErrTwoFaults
	case j.Fault != nil && !roundFaults, j.Scenario.HasFaults() && !scenarioFaults:
		return ErrNoFaults
	}
	return nil
}

// startFault는 f가 있으면 장애 흐름을 따로 돌리고, 회차가 끝날 때 부를 멈춤 함수를 돌려준다.
// 멈춤 함수는 장애 흐름에 끝을 알리고 되돌리기가 끝날 때까지 기다린다.
func (e *ScenarioExecutor) startFault(ctx context.Context, run *runqueue.Run, f *RoundFault, r *scenario.Runner) func() error {
	if f == nil {
		return func() error { return nil }
	}
	// 취소·회차 제한 시간에도 되돌리기는 끝까지 하도록 작업 취소와 떼고, 회차가 끝나면 직접 끝을 알린다.
	// 서버가 꺼질 때는 이유를 ErrServerStopping으로 알려, 장애 흐름이 되돌리기를 기다리지 않고 돌아오게 한다.
	fctx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	done := make(chan error, 1)
	go func() {
		done <- e.Faults.Run(fctx, RunID(run.Job), *f, r.State, run.Logf)
	}()
	return func() error {
		cause := ErrRoundEnded
		if serverStopping(ctx) {
			cause = ErrServerStopping
		}
		cancel(cause)
		if err := <-done; err != nil {
			return fmt.Errorf("장애 %s(%s): %w", f.Item, f.Part, err)
		}
		return nil
	}
}
