package runserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/redact"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// 작업 폴더에 남기는 결과 파일 이름이다.
const (
	ReportFile    = "report.md"
	ReportCSVFile = "report.csv"
)

// 서버가 끝날 때 하는 일(취소한 캠페인 끄기, 보고서 만들기)에 쓰는 시간이다.
const (
	stopTimeout   = 2 * time.Minute
	reportTimeout = 10 * time.Minute
)

// ScenarioJob은 큐에 넣는 시나리오 실행 작업의 내용(runqueue.Job.Payload)이다.
type ScenarioJob struct {
	// File은 시나리오 파일 이름이다. 보고서 제목과 앱의 실행 목록에 쓴다.
	File     string            `json:"file,omitempty"`
	Scenario scenario.Scenario `json:"scenario"`
	// Auto가 있으면 자동 회차다. 서버가 차량 버전에 맞춰 펌웨어를 만들어 등록하고, 끝나면 회차를 정리한다(round.go).
	Auto *AutoRound `json:"auto,omitempty"`
}

// ScenarioExecutor는 큐의 시나리오 작업을 돌리는 runqueue.Executor다. 시나리오를 시작해 끝날 때까지
// 진행을 읽고(핀·자동 일시 중지·다음 단계 포함), 끝나면 보고서를 작업 폴더에 남긴다.
// 실행 상태는 바뀔 때마다 작업 폴더에 남겨, 서버가 다시 뜨면 그 상태에서 이어 간다.
type ScenarioExecutor struct {
	// Deps는 OTA·Grafana·현황 읽기다. Save·Emit은 작업마다 채우므로 비워 둔다.
	Deps ScenarioDeps
	// Fleet은 보고서에 쓰는 io 현황과 업데이트 기록이다.
	Fleet      ReportFleet
	GrafanaURL string
	// Every는 진행을 읽는 주기다. 0이면 ScenarioTick이다.
	Every time.Duration
	// Rounds는 자동 회차(ScenarioJob.Auto)의 준비·정리다. nil이면 자동 회차 작업은 실패한다.
	Rounds *Rounds

	mu  sync.Mutex
	cur *scenario.Runner
}

// ErrNoRun은 지금 돌고 있는 시나리오 작업이 없을 때다.
var ErrNoRun = errors.New("지금 돌고 있는 시나리오 작업이 없습니다")

// Execute는 runqueue.Executor를 구현한다.
func (e *ScenarioExecutor) Execute(ctx context.Context, run *runqueue.Run) error {
	var job ScenarioJob
	if err := json.Unmarshal(run.Job.Payload, &job); err != nil {
		return fmt.Errorf("작업 내용 읽기 실패: %w", err)
	}
	var saved scenario.State
	if run.Resumed {
		ok, err := run.LoadState(&saved)
		if err != nil {
			return fmt.Errorf("저장한 실행 상태 읽기 실패: %w", err)
		}
		if !ok {
			// 시작(캠페인 등록) 도중 꺼졌다. 다시 시작하면 캠페인을 두 번 등록할 수 있어 멈춘다.
			return errors.New("저장한 실행 상태가 없어 이어 갈 수 없습니다. OTA 서버에 이 작업이 등록한 캠페인이 남았는지 확인해 주십시오")
		}
	}

	round, err := e.round(ctx, run, &job)
	if err != nil {
		return err
	}

	d := e.Deps
	d.Save = func(s scenario.State) error { return run.SaveState(s) }
	d.Log = func(l scenario.LogEntry) { run.Log(l.At, l.Text) }
	r := NewScenarioRunner(d, saved)
	e.setCurrent(r)
	defer e.setCurrent(nil)

	if !run.Resumed {
		// 캠페인 등록 도중 취소·종료로 끊기면 등록한 캠페인을 되돌리지 못하고 남으므로 끝까지 마친다.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tickTimeout)
		err := r.Start(sctx, job.File, job.Scenario)
		cancel()
		if err != nil {
			return errors.Join(err, e.finishRound(ctx, run, round, r))
		}
	}
	if err := e.wait(ctx, r); err != nil {
		return err
	}
	if round != nil {
		return e.finishRound(ctx, run, round, r)
	}
	return e.writeReport(context.WithoutCancel(ctx), run, r.State())
}

// wait는 시나리오가 끝날 때까지 진행을 읽는다. 취소되면 캠페인을 끄고(Stop) 돌아오고,
// 서버가 꺼지면 그대로 돌아온다(다시 뜨면 이어 감).
func (e *ScenarioExecutor) wait(ctx context.Context, r *scenario.Runner) error {
	every := e.Every
	if every <= 0 {
		every = ScenarioTick
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for r.State().Running {
		select {
		case <-ctx.Done():
			if !errors.Is(context.Cause(ctx), runqueue.ErrCanceled) {
				return ctx.Err()
			}
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
			defer cancel()
			if err := r.Stop(sctx); err != nil && !errors.Is(err, scenario.ErrNotRunning) {
				return fmt.Errorf("캠페인 끄기 실패: %w", err)
			}
			return nil
		case <-t.C:
			// 다음 단계 캠페인 등록 도중 끊기지 않게 취소·종료와 떼어 둔다(Start와 같은 이유).
			tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tickTimeout)
			r.Tick(tctx)
			cancel()
		}
	}
	return nil
}

func (e *ScenarioExecutor) writeReport(ctx context.Context, run *runqueue.Run, st scenario.State) error {
	ctx, cancel := context.WithTimeout(ctx, reportTimeout)
	defer cancel()
	now := time.Now
	if e.Deps.Now != nil {
		now = e.Deps.Now
	}
	md, csv, err := ScenarioReport(ctx, e.Fleet, st, e.GrafanaURL, now())
	// 보고서는 분석 계정(Claude)에게도 넘기므로 비밀값을 가리고 사설 IP를 VM 이름으로 바꿔 남긴다.
	f := redact.Default()
	if err == nil {
		err = run.WriteFile(ReportFile, []byte(f.String(md)))
	}
	if err == nil {
		err = run.WriteFile(ReportCSVFile, []byte(f.String(csv)))
	}
	if err != nil {
		return fmt.Errorf("시나리오는 끝났지만 보고서를 만들지 못했습니다: %w", err)
	}
	run.Logf("보고서 저장")
	return nil
}

func (e *ScenarioExecutor) setCurrent(r *scenario.Runner) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cur = r
}

func (e *ScenarioExecutor) current() (*scenario.Runner, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cur == nil {
		return nil, ErrNoRun
	}
	return e.cur, nil
}

// Pause는 돌고 있는 시나리오의 캠페인을 일시 중지한다.
func (e *ScenarioExecutor) Pause(ctx context.Context) error {
	r, err := e.current()
	if err != nil {
		return err
	}
	return r.Pause(ctx)
}

// Resume은 일시 중지한 시나리오를 다시 진행한다.
func (e *ScenarioExecutor) Resume(ctx context.Context) error {
	r, err := e.current()
	if err != nil {
		return err
	}
	return r.Resume(ctx)
}

// StartNext는 사람 확인이 필요한 다음 단계를 시작한다. force면 조건이 덜 맞아도 시작한다.
func (e *ScenarioExecutor) StartNext(ctx context.Context, force bool) error {
	r, err := e.current()
	if err != nil {
		return err
	}
	return r.StartNext(ctx, force)
}
