package recovery

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// Config는 복구 흐름 설정이다. 값은 실행 서버 설정(#105)에서 받는다.
type Config struct {
	// Wait는 잔잔해지기를 기다리는 시간이다(상시 시험 휴지 10분). 복구 뒤에도 같은 시간을 다시 기다린다.
	Wait time.Duration
	// Poll은 잔잔함을 다시 읽는 간격이다.
	Poll time.Duration
}

// Cluster는 흐름이 읽는 바깥 상태다. plan.State를 채우는 것이 그대로 채운다.
type Cluster interface {
	// Unsettled는 아직 잔잔해지지 않은 이유다(#105 잔잔함 기준). 잔잔하면 빈 문자열이다.
	Unsettled(ctx context.Context) (string, error)
	// OpenCampaigns는 활성 · 일시 중지 캠페인 이름이다.
	OpenCampaigns(ctx context.Context) ([]string, error)
}

// Situation은 Claude에 넘기는 복구 상황이다. Candidates 밖의 복구는 검사에서 걸린다.
type Situation struct {
	Round         Round       `json:"round"`
	Unsettled     string      `json:"unsettled"`
	OpenCampaigns []string    `json:"openCampaigns,omitempty"`
	Candidates    []Candidate `json:"candidates"`
}

// Advisor는 복구를 고르는 쪽이다. 실행 서버가 분석 계정의 Claude를 headless로 불러(#108) 요청 폴더에
// 복구 요청 파일을 쓰게 하고, Load로 읽어 돌려준다. 부르지 못하거나 파일이 없으면 오류다.
type Advisor interface {
	Advise(ctx context.Context, s Situation) (Submission, error)
}

// Annotator는 Grafana annotation 쓰기다. grafana.Client가 채운다.
type Annotator interface {
	Create(ctx context.Context, text string, tags []string, start, end time.Time) (string, error)
	SetEnd(ctx context.Context, id string, end time.Time) error
}

// pinTags는 복구 핀 태그다. loadtest-pin은 앱·실행 서버 핀과 같아 대시보드 핀 목록에 함께 보인다.
var pinTags = []string{"loadtest-pin", "pin:recovery"}

// Runner는 회차 뒤 잔잔해지기를 기다리고, 돌아오지 않으면 복구 요청을 받아 검사·실행한다.
// 실행 서버(#105)가 회차가 끝날 때 Run을 부른다.
type Runner struct {
	Config   Config
	Cluster  Cluster
	Advisor  Advisor
	Executor Executor
	// Pins는 복구 시작 · 끝 핀을 남길 곳이다. nil이면 남기지 않는다.
	Pins Annotator
	// Report는 회차 보고서에 한 줄을 더한다.
	Report func(ctx context.Context, runID, line string) error
	// StopSchedule은 상시 시험 일정을 멈춘다. 사람이 다시 켤 때까지 새 회차를 넣지 않는다.
	StopSchedule func(ctx context.Context, reason string) error
	// Notify는 Discord로 알린다.
	Notify func(ctx context.Context, msg string) error
	// Improve는 개선 대상 줄을 받는다. nil이면 Outcome에만 남긴다.
	Improve io.Writer
}

// Status는 복구 흐름 결과 갈래다.
type Status string

const (
	// StatusSettled는 기다리는 동안 잔잔해져 복구하지 않았다.
	StatusSettled Status = "settled"
	// StatusRecovered는 복구한 뒤 잔잔해졌다. 일정은 이어 간다.
	StatusRecovered Status = "recovered"
	// StatusStopped는 일정을 멈추고 사람을 불렀다.
	StatusStopped Status = "stopped"
)

// Outcome은 복구 흐름 결과다.
type Outcome struct {
	Status Status
	// Decision은 복구 요청 검사 결과다. 요청을 받지 못했으면 nil이다.
	Decision *Decision
	// StopReason은 일정을 멈춘 이유다.
	StopReason string
	// Improvement는 복구가 일어난 회차를 개선 대상 목록에 올리는 한 줄이다.
	Improvement string
	// Err는 흐름을 막지 않은 부수 동작(핀, 보고서, 알림, 일정 멈춤)의 실패다.
	Err error
}

// Run은 회차 하나의 복구 흐름이다. ctx가 끝나면 그 오류를 돌려주고(일정은 멈추지 않는다. 복구를 실행한 뒤라면
// 보고서·개선 대상 줄은 남긴 Outcome도 함께 돌려준다), 그 밖의 결과는 Outcome으로 돌려준다.
func (r Runner) Run(ctx context.Context, round Round) (Outcome, error) {
	if r.Config.Wait <= 0 || r.Config.Poll <= 0 {
		return Outcome{}, errors.New("기다릴 시간과 확인 간격이 정해지지 않았습니다")
	}
	var out Outcome
	unsettled, err := r.waitSettled(ctx)
	if err != nil {
		return Outcome{}, err
	}
	if unsettled == "" {
		out.Status = StatusSettled
		return out, nil
	}

	open, err := r.Cluster.OpenCampaigns(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return Outcome{}, ctx.Err()
		}
		return r.stop(ctx, out, fmt.Sprintf("%s 안에 돌아오지 않았고(%s), 남은 캠페인을 읽지 못했습니다: %v", r.Config.Wait, unsettled, err)), nil
	}
	cands := Candidates(round, open)
	if len(cands) == 0 {
		return r.stop(ctx, out, fmt.Sprintf("%s 안에 돌아오지 않았고(%s), 맞는 복구가 목록에 없습니다", r.Config.Wait, unsettled)), nil
	}
	sub, err := r.Advisor.Advise(ctx, Situation{Round: round, Unsettled: unsettled, OpenCampaigns: open, Candidates: cands})
	if err != nil {
		if ctx.Err() != nil {
			return Outcome{}, ctx.Err()
		}
		return r.stop(ctx, out, fmt.Sprintf("%s 안에 돌아오지 않았고(%s), 복구 요청을 받지 못했습니다: %v", r.Config.Wait, unsettled, err)), nil
	}
	d := Check(round, open, sub)
	out.Decision = &d
	if !d.OK() {
		return r.stop(ctx, out, d.Message()), nil
	}

	recovered, result := false, ""
	if err := r.execute(ctx, round, d, &out); err != nil {
		result = fmt.Sprintf("실행 실패: %v", err)
		if ctx.Err() != nil {
			// 복구가 반쯤 실행됐을 수 있으니 흔적은 남기고, 일정은 멈추지 않는다.
			r.record(context.WithoutCancel(ctx), round, d, result, &out)
			return out, ctx.Err()
		}
	} else {
		after, err := r.waitSettled(ctx)
		if err != nil {
			// 복구는 실행했으니 보고서·개선 대상 줄은 남긴다.
			r.record(context.WithoutCancel(ctx), round, d, fmt.Sprintf("복구 뒤 확인 중 멈춤: %v", err), &out)
			return out, err
		}
		recovered, result = after == "", "돌아옴"
		if !recovered {
			result = fmt.Sprintf("복구 뒤 %s 안에 돌아오지 않음: %s", r.Config.Wait, after)
		}
	}
	r.record(ctx, round, d, result, &out)
	if !recovered {
		return r.stop(ctx, out, d.Message()+"\n결과: "+result), nil
	}
	out.Status = StatusRecovered
	out.Err = errors.Join(out.Err, r.notify(ctx, d.Message()+"\n결과: "+result))
	return out, nil
}

// waitSettled는 Config.Wait까지 잔잔해지기를 기다린다. 잔잔해지면 빈 문자열, 아니면 마지막 이유다.
// 잔잔함을 읽지 못하면 잔잔하지 않은 것으로 본다.
func (r Runner) waitSettled(ctx context.Context) (string, error) {
	deadline := time.Now().Add(r.Config.Wait)
	for {
		reason, err := r.Cluster.Unsettled(ctx)
		if err != nil {
			reason = fmt.Sprintf("잔잔함 확인 실패: %v", err)
		}
		if reason == "" {
			return "", nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			return reason, nil
		}
		t := time.NewTimer(min(r.Config.Poll, left))
		select {
		case <-ctx.Done():
			t.Stop()
			return "", ctx.Err()
		case <-t.C:
		}
	}
}

// execute는 복구 시작 · 끝 핀 사이에서 복구를 실행한다.
func (r Runner) execute(ctx context.Context, round Round, d Decision, out *Outcome) error {
	var pinID string
	if r.Pins != nil {
		id, err := r.Pins.Create(ctx, fmt.Sprintf("[RECOVERY] 자동 복구 실패, %s가 복구: %s", who(d.Author), d.Label()), pinTags, time.Now(), time.Time{})
		out.Err = errors.Join(out.Err, err)
		pinID = id
	}
	err := r.Executor.Execute(ctx, round, d)
	if pinID != "" {
		out.Err = errors.Join(out.Err, r.Pins.SetEnd(ctx, pinID, time.Now()))
	}
	return err
}

// record는 보고서 줄과 개선 대상 줄을 남긴다.
func (r Runner) record(ctx context.Context, round Round, d Decision, result string, out *Outcome) {
	line := fmt.Sprintf("자동 복구 실패, %s가 복구: %s. 고른 이유: %s. 결과: %s", who(d.Author), d.Label(), d.Request.Reason, result)
	if r.Report != nil {
		out.Err = errors.Join(out.Err, r.Report(ctx, round.RunID, line))
	}
	fault := round.Combo.Fault
	if fault == "" {
		fault = "장애 없음"
	}
	out.Improvement = fmt.Sprintf("개선 대상: %s %s · %s — %s 복구 %s (%s)", round.RunID, round.Combo.Scenario, fault, who(d.Author), d.Label(), result)
	if r.Improve != nil {
		_, err := fmt.Fprintln(r.Improve, out.Improvement)
		out.Err = errors.Join(out.Err, err)
	}
}

// stop은 일정을 멈추고 Discord로 사람을 부른다.
func (r Runner) stop(ctx context.Context, out Outcome, reason string) Outcome {
	out.Status, out.StopReason = StatusStopped, reason
	if r.StopSchedule != nil {
		out.Err = errors.Join(out.Err, r.StopSchedule(ctx, reason))
	} else {
		out.Err = errors.Join(out.Err, fmt.Errorf("일정 멈춤: %w", errNotWired))
	}
	out.Err = errors.Join(out.Err, r.notify(ctx, "상시 시험 일정을 멈췄습니다. 사람이 확인해 주세요\n"+reason))
	return out
}

func (r Runner) notify(ctx context.Context, msg string) error {
	if r.Notify == nil {
		return nil
	}
	return r.Notify(ctx, msg)
}
