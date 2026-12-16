package schedule

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/recovery"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
)

// restTags는 휴지 핀 태그다. loadtest-pin은 앱·실행 서버 핀과 같아 대시보드 핀 목록에 함께 보인다.
var restTags = []string{"loadtest-pin", "pin:rest"}

// errNoAdvisor는 복구를 고를 Claude 호출(#108)이 연결되지 않았을 때다. 복구 흐름이 일정을 멈추고 사람을 부른다.
var errNoAdvisor = errors.New("복구를 고를 Claude 호출이 연결되지 않았습니다")

type noAdvisor struct{}

func (noAdvisor) Advise(context.Context, recovery.Situation) (recovery.Submission, error) {
	return recovery.Submission{}, errNoAdvisor
}

func (s *Scheduler) restFor() time.Duration {
	if s.rest > 0 {
		return s.rest
	}
	return s.Config.Rest()
}

func (s *Scheduler) pollFor() time.Duration {
	if s.poll > 0 {
		return s.poll
	}
	return s.Config.Poll()
}

// Settle은 자동 회차 정리의 휴지·잔잔함 확인 단계(runserver.Rounds.Settle)다. 일정이 넣은 회차에만 휴지를 둔다
// (사람이 넣은 자동 회차는 바로 보고서로 넘어간다). 휴지 시작·끝에 Grafana 핀을 남기고, 휴지 동안 잔잔해지기를
// 기다린다. 상시 시험 회차가 휴지 안에 잔잔해지지 않으면 복구 흐름(recovery.Runner)을 탄다. 잔잔해지지 않아도
// 정리는 이어 간다(다음 회차 시작 전 점검이 막고 알린다). 서버가 꺼질 때만 오류(ctx 오류)다. 정리 순서는 작업 취소·
// 서버 종료와 떼어 Settle을 부르므로, 서버가 꺼지면 휴지를 끊도록 Run이 받은 ctx도 함께 본다. 끊긴 작업은
// 큐가 남겨 두고 서버가 다시 뜨면 정리 순서를 처음부터 다시 밟는다(휴지도 다시 쉰다).
func (s *Scheduler) Settle(ctx context.Context, r runserver.Round) error {
	cur := s.state().Current
	if cur == nil || cur.RunID != r.RunID {
		return nil
	}
	s.mu.Lock()
	server := s.serverCtx
	s.mu.Unlock()
	if server != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(server, cancel)()
	}
	rest := s.restFor()
	start := s.now()
	s.pin(ctx, fmt.Sprintf("[POINT] 휴지 시작 · %s (%s)", r.RunID, rest), start)

	if cur.Recovery != nil {
		out, err := s.recoveryRunner(rest).Run(ctx, *cur.Recovery)
		if err != nil {
			return err
		}
		if out.Err != nil {
			slog.Warn("복구 흐름 부수 동작 실패", "run", r.RunID, "err", out.Err)
		}
		s.update(func(st *State) {
			if st.Current != nil && st.Current.RunID == r.RunID {
				st.Current.RecoveryStatus = out.Status
			}
		})
	} else if why, err := s.waitSettled(ctx, rest); err != nil {
		return err
	} else if why != "" {
		slog.Warn("휴지 동안 잔잔해지지 않음", "run", r.RunID, "reason", why)
	}

	if err := sleep(ctx, rest-s.now().Sub(start)); err != nil {
		return err
	}
	s.pin(ctx, "[POINT] 휴지 끝 · "+r.RunID, s.now())
	return nil
}

func (s *Scheduler) recoveryRunner(wait time.Duration) recovery.Runner {
	var adv recovery.Advisor = noAdvisor{}
	if s.Advisor != nil {
		adv = s.Advisor
	}
	exec := s.Recovery
	if exec == nil {
		exec = recovery.Actions{} // 실행 수단이 없으면 실행 실패로 끝나 일정을 멈춘다
	}
	return recovery.Runner{
		Config: recovery.Config{Wait: wait, Poll: s.pollFor()}, Cluster: s.Cluster, Advisor: adv, Executor: exec,
		Pins: s.Pins, Report: s.Report, Notify: s.Notify,
		StopSchedule: func(ctx context.Context, reason string) error {
			s.HoldStanding(ctx, reason, false)
			return nil
		},
	}
}

// waitSettled는 wait까지 잔잔해지기를 기다린다. 잔잔해지면 빈 문자열, 아니면 마지막 이유다.
func (s *Scheduler) waitSettled(ctx context.Context, wait time.Duration) (string, error) {
	deadline := s.now().Add(wait)
	for {
		reason, err := s.Cluster.Unsettled(ctx)
		if err != nil {
			reason = fmt.Sprintf("잔잔함 확인 실패: %v", err)
		}
		left := deadline.Sub(s.now())
		if reason == "" || left <= 0 {
			return reason, nil
		}
		if err := sleep(ctx, min(s.pollFor(), left)); err != nil {
			return "", err
		}
	}
}

func (s *Scheduler) pin(ctx context.Context, text string, at time.Time) {
	if s.Pins == nil {
		return
	}
	if _, err := s.Pins.Create(ctx, text, restTags, at, time.Time{}); err != nil {
		slog.Warn("휴지 핀 실패", "text", text, "err", err)
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
