package runserver

import (
	"context"
	"errors"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// round는 자동 회차 작업이면 처음에는 회차를 준비하고(job.Scenario를 회차 버전으로 바꿈),
// 서버가 다시 떠 이어 갈 때는 남긴 회차 기록을 읽는다. 자동 회차가 아니면 nil이다.
func (e *ScenarioExecutor) round(ctx context.Context, run *runqueue.Run, job *ScenarioJob) (*Round, error) {
	if job.Auto == nil {
		return nil, nil
	}
	if e.Rounds == nil {
		return nil, errors.New("이 실행 서버는 자동 회차를 설정하지 않았습니다")
	}
	id := RunID(run.Job)
	if run.Resumed {
		r, err := e.Rounds.Load(id)
		if err != nil {
			return nil, err
		}
		return &r, nil
	}
	// 펌웨어 등록 도중 취소로 끊기면 등록한 것을 되돌리지 못하므로 끝까지 마친다(Start와 같은 이유).
	s, r, err := e.Rounds.Prepare(context.WithoutCancel(ctx), id, job.Scenario, *job.Auto, run.Logf)
	if err != nil {
		return nil, err
	}
	job.Scenario = s
	return &r, nil
}

// finishRound는 자동 회차를 정리한다. 보고서는 정리 순서 안에서 남긴다. 자동 회차가 아니면 아무것도 하지 않는다.
// 취소된 작업도 서버에 남은 것을 지워야 하므로 취소와 떼어 둔다.
func (e *ScenarioExecutor) finishRound(ctx context.Context, run *runqueue.Run, round *Round, r *scenario.Runner) error {
	if round == nil {
		return nil
	}
	report := func(ctx context.Context) error { return e.writeReport(ctx, run, r.State()) }
	return e.Rounds.Finish(context.WithoutCancel(ctx), *round, r.State().CampaignIDs(), report, run.Logf)
}
