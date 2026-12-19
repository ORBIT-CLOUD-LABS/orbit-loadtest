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
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// 서버가 끝날 때 하는 일(취소한 캠페인 끄기, 보고서 만들기, 판정 알리기)에 쓰는 시간이다.
const (
	stopTimeout   = 2 * time.Minute
	reportTimeout = 10 * time.Minute
	notifyTimeout = time.Minute
)

// ScenarioJob은 큐에 넣는 시나리오 실행 작업의 내용(runqueue.Job.Payload)이다.
type ScenarioJob struct {
	// File은 시나리오 파일 이름이다. 보고서 제목과 앱의 실행 목록에 쓴다.
	File     string            `json:"file,omitempty"`
	Scenario scenario.Scenario `json:"scenario"`
	// Auto가 있으면 자동 회차다. 서버가 차량 버전에 맞춰 펌웨어를 만들어 등록하고, 끝나면 회차를 정리한다(round.go).
	Auto *AutoRound `json:"auto,omitempty"`
	// TimeoutMinutes가 0보다 크면 회차 제한 시간이다. 작업 시작에서 이만큼 지나도 시나리오가 끝나지 않으면
	// 캠페인을 비활성으로 바꾸고 회차를 끝낸다(자동 회차면 정리 순서대로 이어 감). 일정(#105)이 채운다.
	TimeoutMinutes int `json:"timeoutMinutes,omitempty"`
	// Fault는 회차에 넣을 장애 하나다. 넣기와 자동 복구는 ScenarioExecutor.Faults가 한다(round_fault.go).
	Fault *RoundFault `json:"fault,omitempty"`
}

// ScenarioExecutor는 큐의 시나리오 작업을 돌리는 runqueue.Executor다. 시나리오를 시작해 끝날 때까지
// 진행을 읽고(핀·자동 일시 중지·다음 단계 포함), 끝나면 보고서를 작업 폴더에 남기고 판정을 알린다.
// 실행 상태는 바뀔 때마다 작업 폴더에 남겨, 서버가 다시 뜨면 그 상태에서 이어 간다.
type ScenarioExecutor struct {
	// Deps는 OTA·Grafana·현황 읽기다. Save·Emit은 작업마다 채우므로 비워 둔다.
	Deps ScenarioDeps
	// Reports는 회차가 끝나면 보고서를 만들고 판정을 알린다.
	Reports *Reporter
	// Every는 진행을 읽는 주기다. 0이면 ScenarioTick이다.
	Every time.Duration
	// Rounds는 자동 회차(ScenarioJob.Auto)의 준비·정리다. nil이면 자동 회차 작업은 실패한다.
	Rounds *Rounds
	// Faults는 회차에 장애를 넣고 자동으로 되돌린다. nil이면 장애가 있는 작업은 시작하지 않는다.
	Faults RoundFaults
	// ScenarioFaults는 시나리오에 적은 장애(#101)를 넣고 되돌리기를 기다린다. nil이면 시나리오 장애가 있는 작업은
	// 시작하지 않는다. Deps.Fault는 작업마다 이것으로 채운다.
	ScenarioFaults ScenarioFaults

	mu  sync.Mutex
	cur *scenario.Runner
}

// ErrNoRun은 지금 돌고 있는 시나리오 작업이 없을 때다.
var ErrNoRun = errors.New("지금 돌고 있는 시나리오 작업이 없습니다")

// Execute는 runqueue.Executor를 구현한다. 작업 전체(펌웨어 준비부터 정리까지)를 Grafana 회차 핀 하나로 남긴다
// (여기서 열고 Ended에서 끝냄, job_pin.go).
func (e *ScenarioExecutor) Execute(ctx context.Context, run *runqueue.Run) error {
	var job ScenarioJob
	if err := json.Unmarshal(run.Job.Payload, &job); err != nil {
		return fmt.Errorf("작업 내용 읽기 실패: %w", err)
	}
	e.openJobPin(ctx, run, job.Auto != nil)
	if err := job.CheckFaults(e.Faults != nil, e.ScenarioFaults != nil); err != nil {
		return err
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
	sf := &scenarioFaultRun{faults: e.ScenarioFaults}
	if e.ScenarioFaults != nil {
		d.Fault = sf.inject
	}
	d.Save = func(s scenario.State) error { return run.SaveState(s) }
	d.Log = func(l scenario.LogEntry) { run.Log(l.At, l.Text) }
	if e.Reports != nil && e.Reports.Notify != nil {
		d.Alert = jobAlert(run, e.Reports.Notify)
	}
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
	stopFault := e.startFault(ctx, run, job.Fault, r)
	err = e.wait(ctx, run, r, job.TimeoutMinutes)
	// 넣고 있던 시나리오 장애가 들어가고 되돌려질 때까지 기다린 뒤 보고서·정리로 넘어간다(회차 장애와 같음).
	r.WaitFaults()
	faultErr := errors.Join(stopFault(), sf.wait(ctx))
	if err != nil {
		return errors.Join(err, faultErr)
	}
	// 되돌리지 못한 장애가 있어도 보고서와 정리는 남기고, 작업은 실패로 끝내 일정이 다음 회차를 넣지 않게 한다.
	if round != nil {
		return errors.Join(faultErr, e.finishRound(ctx, run, round, r))
	}
	_, err = e.writeReport(context.WithoutCancel(ctx), run, endedJob(ctx, run), r.State())
	return errors.Join(faultErr, err)
}

// endedJob은 보고서에 넘기는 작업이다. 취소된 회차면 보고서·알림에 그렇게 적도록 상태를 canceled로 둔다.
// 큐는 Execute가 돌아온 뒤에 canceled로 바꾸므로 ctx(Execute가 받은 것)의 취소 이유로 정한다.
func endedJob(ctx context.Context, run *runqueue.Run) runqueue.Job {
	j := run.Job
	if errors.Is(context.Cause(ctx), runqueue.ErrCanceled) {
		j.Status = runqueue.StatusCanceled
	}
	return j
}

// jobAlert는 실행기 알림(scenario.Deps.Alert)을 작업 번호를 붙여 notify(Discord)로 보낸다. 실행기는 잠금을 쥔 채
// 부르므로 따로 보내고 바로 돌아온다. 보내지 못하면 작업 기록에 남긴다. 판정 요약처럼 가림 필터를 거친다.
func jobAlert(run *runqueue.Run, notify func(context.Context, string) error) func(string) {
	return func(text string) {
		msg := redact.Default().String(fmt.Sprintf("작업 %d · %s", run.Job.ID, text))
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), notifyTimeout)
			defer cancel()
			if err := notify(ctx, msg); err != nil {
				run.Logf("알림 보내기 실패 · %s", err)
			}
		}()
	}
}

// wait는 시나리오가 끝날 때까지 진행을 읽는다. 취소되거나 회차 제한 시간(timeoutMinutes, 작업 시작부터)이
// 지나면 캠페인을 끄고(Stop) 돌아오고, 서버가 꺼지면 그대로 돌아온다(다시 뜨면 이어 감).
func (e *ScenarioExecutor) wait(ctx context.Context, run *runqueue.Run, r *scenario.Runner, timeoutMinutes int) error {
	every := e.Every
	if every <= 0 {
		every = ScenarioTick
	}
	// 진행 읽기와 정한 때 일은 Run이 따로 돌린다. 한 번 하던 것은 취소·종료와 떼어 마치므로(Start와 같은 이유)
	// 다음 단계 캠페인 등록 도중 끊기지 않는다. 이 함수가 돌아올 때 멈추고, 하던 것이 끝날 때까지 기다린다.
	lctx, stopLoop := context.WithCancel(ctx)
	var loop sync.WaitGroup
	loop.Go(func() { RunScenario(lctx, r, every) })
	defer func() {
		stopLoop()
		loop.Wait()
	}()
	t := time.NewTicker(every)
	defer t.Stop()
	var timeout <-chan time.Time
	if timeoutMinutes > 0 {
		// 서버가 다시 떠 이어 가도 처음 시작에서 센다.
		left := run.Job.StartedAt.Add(time.Duration(timeoutMinutes) * time.Minute).Sub(e.now())
		tm := time.NewTimer(max(left, 0))
		defer tm.Stop()
		timeout = tm.C
	}
	stop := func() error {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
		defer cancel()
		if err := r.Stop(sctx); err != nil && !errors.Is(err, scenario.ErrNotRunning) {
			return fmt.Errorf("캠페인 끄기 실패: %w", err)
		}
		return nil
	}
	for r.State().Running {
		select {
		case <-ctx.Done():
			if !errors.Is(context.Cause(ctx), runqueue.ErrCanceled) {
				return ctx.Err()
			}
			return stop()
		case <-timeout:
			run.Logf("회차 제한 시간 %d분이 지나 캠페인을 비활성으로 바꾸고 회차를 끝냄", timeoutMinutes)
			return stop()
		case <-t.C:
			// 끝났는지 다시 본다.
		}
	}
	return nil
}

// writeReport는 보고서를 남기고 판정을 알린다. 돌려준 보고서는 자동 회차 정리의 유실 집계 단계가 쓴다.
func (e *ScenarioExecutor) writeReport(ctx context.Context, run *runqueue.Run, job runqueue.Job, st scenario.State) (runreport.Report, error) {
	rctx, cancel := context.WithTimeout(ctx, reportTimeout)
	defer cancel()
	rep, err := e.Reports.Write(rctx, job, st, e.now(), run.WriteFile)
	if err != nil {
		return rep, fmt.Errorf("시나리오는 끝났지만 보고서를 만들지 못했습니다: %w", err)
	}
	run.Logf("보고서 저장 · 판정 %s", rep.Verdict.Outcome)
	// 알림이 실패해도 보고서는 남았으므로 작업은 실패로 만들지 않는다.
	nctx, ncancel := context.WithTimeout(ctx, notifyTimeout)
	defer ncancel()
	if err := e.Reports.Send(nctx, rep); err != nil {
		run.Logf("판정 알림 실패: %v", err)
	}
	return rep, nil
}

func (e *ScenarioExecutor) now() time.Time {
	if e.Deps.Now != nil {
		return e.Deps.Now()
	}
	return time.Now()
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
