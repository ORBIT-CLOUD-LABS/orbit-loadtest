package runserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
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
	// 정리는 실행기 상태를 바꾸지 않으므로 한 번 읽어 보고서와 캠페인 목록에 함께 쓴다.
	st := r.State()
	ended := endedJob(ctx, run)
	var rep runreport.Report
	report := func(rctx context.Context) error {
		var err error
		rep, err = e.writeReport(rctx, run, ended, st)
		return err
	}
	losses := func(context.Context) error { return lossCounted(rep, st.CampaignIDs()) }
	return e.Rounds.Finish(context.WithoutCancel(ctx), *round, st.CampaignIDs(), report, losses, run.Logf)
}

// lossCounted는 보고서가 이 회차 캠페인의 유실을 집계했는지 본다. 캠페인을 지우면 서버 기록이 사라져
// 다시 셀 수 없으므로, 재지 못했으면 오류를 돌려 정리를 멈춘다. 등록한 캠페인이 없으면 셀 것도 없다.
func lossCounted(rep runreport.Report, campaigns []int64) error {
	if len(campaigns) == 0 {
		return nil
	}
	for _, c := range rep.Verdict.Checks {
		if c.Metric != runreport.MetricLost {
			continue
		}
		if c.Value.Err != "" {
			return fmt.Errorf("유실 건수를 재지 못했습니다: %s", c.Value.Err)
		}
		return nil
	}
	return errors.New("보고서에 유실 건수가 없습니다")
}
