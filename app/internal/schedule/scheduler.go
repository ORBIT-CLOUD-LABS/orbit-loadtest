package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleetlayout"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/plan"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/recovery"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/settle"
)

// Owner는 일정이 넣은 작업의 작업자 이름이다.
const Owner = "일정"

// Queue는 일정이 작업을 넣고 읽는 큐다. *runqueue.Queue가 채운다.
type Queue interface {
	Submit(title, owner string, payload json.RawMessage) (runqueue.Job, error)
	Job(id int64) (runqueue.Job, error)
	Jobs() []runqueue.Job
}

// FleetSwitch는 시나리오가 쓰는 차량 묶음만 켜 두고 모든 차량이 대기 상태가 되게 한다. fleetswitch.Switcher가 채운다.
type FleetSwitch interface {
	Ensure(ctx context.Context, fleetID string, logf func(string, ...any)) error
}

// Analyst는 끝난 상시 시험 회차를 분석하고 다음 회차 계획 파일을 Claude 계획 폴더에(필요하면 목록 추가 요청을
// 요청 폴더에) 쓰게 한다. 실행 서버가 분석 계정의 Claude Code를 headless로 부르는 것(#108, internal/analysis)이
// 채운다. 돌려준 글은 분석 요약으로 Discord에 보낸다.
type Analyst interface {
	Analyze(ctx context.Context, r Finished) (string, error)
}

// Finished는 끝나 분석할 상시 시험 회차다.
type Finished struct {
	RunID string
	JobID int64
	Combo plan.Combo
	// Recovery는 휴지 동안의 복구 흐름 결과다. 복구 흐름을 타지 않았으면 비어 있다.
	Recovery recovery.Status
}

// FaultGate는 인프라 장애 자동 복구(faultrun.Manager)의 막힘 상태다.
type FaultGate interface {
	// Blocked는 복구에 실패해 다음 장애를 막고 있는 장애가 있으면 그 설명이다. 없으면 빈 문자열이다.
	Blocked() string
}

// Scheduler는 일정이다. Run 하나가 회차를 넣고, API는 Enable·Disable·Status로 다룬다.
type Scheduler struct {
	Config  Config
	Queue   Queue
	Catalog *catalog.Catalog
	// CatalogPath는 신규 항목의 첫 실행 결과(catalog.RecordTrial)를 남길 목록 파일이다. 비면 남기지 않는다.
	CatalogPath string
	Layout      *fleetlayout.Layout
	// Cluster는 잔잔함·남은 캠페인과 계획 검사가 읽는 바깥 상태다(settle.Checker).
	Cluster plan.State
	Fleets  FleetSwitch
	// Analyst는 상시 시험 회차가 끝나면 부른다. nil이면 부르지 않고 계획 폴더에 들어온 파일만 돌린다.
	Analyst Analyst
	// Advisor·Recovery는 휴지 동안 잔잔해지지 않은 상시 시험 회차의 복구 흐름(recovery.Runner)에 쓴다.
	// Advisor가 nil이면 복구를 고를 수 없어 일정을 멈추고 사람을 부른다.
	Advisor  recovery.Advisor
	Recovery recovery.Executor
	// Faults는 실행기에 연결된 인프라 장애 자동 복구(runserver.ScenarioExecutor.Faults, faultrun)의 상태다.
	// nil이면 장애가 있는 계획은 실행기가 시작하지 않아 작업이 실패하므로, 큐에 넣지 않고 rejected로 옮긴다.
	Faults FaultGate
	// Report는 복구 흐름이 회차 보고서에 한 줄을 더한다. nil이면 더하지 않는다.
	Report func(ctx context.Context, runID, line string) error
	// Pins는 휴지·복구 핀을 남긴다. nil이면 남기지 않는다.
	Pins recovery.Annotator
	// Notify는 Discord로 알린다. nil이면 로그에만 남긴다.
	Notify func(ctx context.Context, msg string) error
	Now    func() time.Time

	dir string
	// rest·poll은 시험에서 휴지·확인 간격을 줄일 때 쓴다. 0이면 Config 값이다.
	rest, poll time.Duration
	// serverCtx는 Run이 받은 서버 수명 ctx다. 휴지(Settle)는 정리 순서가 취소와 떼어 부르므로 이것으로 서버 종료를 안다.
	serverCtx context.Context
	mu        sync.Mutex
	st        State
	wake      chan struct{}
}

// ErrNoConfig는 일정 설정 파일 없이 일정을 켜려 할 때다.
var ErrNoConfig = errors.New("일정 설정 파일(-schedule-file)이 없어 일정을 켤 수 없습니다")

// Open은 dir에 남은 일정 상태를 읽는다. 서버가 다시 떠도 켜 둔 일정과 돌던 작업을 이어 본다.
func (s *Scheduler) Open(dir string) error {
	st, err := loadState(dir)
	if err != nil {
		return fmt.Errorf("일정 상태 읽기: %w", err)
	}
	s.dir, s.st, s.wake = dir, st, make(chan struct{}, 1)
	return nil
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// update는 상태를 바꾸고 남긴다.
func (s *Scheduler) update(f func(*State)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.st)
	if err := saveState(s.dir, s.st); err != nil {
		slog.Error("일정 상태 저장 실패", "err", err)
	}
}

func (s *Scheduler) state() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.st
	st.History = slices.Clone(st.History)
	if st.Current != nil {
		c := *st.Current
		st.Current = &c
	}
	return st
}

func (s *Scheduler) notify(ctx context.Context, msg string) {
	slog.Info("일정", "msg", msg)
	if s.Notify == nil {
		return
	}
	if err := s.Notify(ctx, "[일정] "+msg); err != nil {
		slog.Warn("일정 알림 실패", "err", err)
	}
}

func (s *Scheduler) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Status는 API가 돌려주는 일정 상태다.
type Status struct {
	State
	// StopFile은 중지 파일이 지금 있는지다.
	StopFile bool `json:"stopFile"`
	// NextRun은 다음 회차를 넣을 수 있는 가장 이른 시각이다. 꺼져 있거나 일정이 넣은 작업이 도는 중이면 비어 있다.
	NextRun time.Time `json:"nextRun,omitzero"`
	// CanBaseline·CanStanding은 설정 파일에 그 갈래가 있는지다.
	CanBaseline bool `json:"canBaseline"`
	CanStanding bool `json:"canStanding"`
}

// Status는 지금 일정 상태다.
func (s *Scheduler) Status() Status {
	st := s.state()
	out := Status{State: st, CanBaseline: s.Config.HasBaseline(), CanStanding: s.Config.HasStanding()}
	if s.Config.StopFile != "" {
		_, err := os.Stat(s.Config.StopFile)
		out.StopFile = err == nil
	}
	if st.Enabled() && st.Current == nil {
		out.NextRun = s.now()
		if st.NextAt.After(out.NextRun) {
			out.NextRun = st.NextAt
		}
	}
	return out
}

// Enable은 갈래를 켠다. 상시 시험을 켜면 멈춰 기다리던 것도 푼다.
func (s *Scheduler) Enable(baseline, standing bool) error {
	switch {
	case !s.Config.HasBaseline() && !s.Config.HasStanding():
		return ErrNoConfig
	case !baseline && !standing:
		return errors.New("켤 갈래(baseline, standing)를 하나 이상 고르십시오")
	case baseline && !s.Config.HasBaseline():
		return errors.New("일정 설정 파일에 기준 시험(baseline)이 없습니다")
	case standing && !s.Config.HasStanding():
		return errors.New("일정 설정 파일에 상시 시험(standing)이 없습니다")
	}
	s.update(func(st *State) {
		st.Baseline = st.Baseline || baseline
		if standing {
			st.Standing = true
			st.unhold()
		}
		st.Blocked, st.NextAt = "", time.Time{}
	})
	s.poke()
	return nil
}

// Disable은 일정을 끈다. 돌던 작업은 끝까지 돈다(멈추려면 작업을 취소한다).
func (s *Scheduler) Disable() {
	s.update(func(st *State) { st.Baseline, st.Standing, st.Blocked = false, false, "" })
}

// HoldStanding은 상시 시험만 멈추고 기다린다. untilPlan이면 계획 파일이 새로 생길 때 이어 가고,
// 아니면 사람이 다시 켤 때까지 기다린다. 기준 시험은 그대로 돈다. 복구 흐름의 StopSchedule로도 쓴다.
func (s *Scheduler) HoldStanding(ctx context.Context, reason string, untilPlan bool) {
	var already bool
	s.update(func(st *State) {
		// 같은 이유·같은 방식으로 이미 멈춰 있을 때만 알리지 않는다(계획 기다림에서 사람 기다림으로 바뀌면 알린다).
		already = st.Held == reason && st.HeldUntilPlan == untilPlan
		st.Held, st.HeldUntilPlan, st.HeldAt = reason, untilPlan, s.now()
		if st.Current != nil && st.Current.Track == TrackStanding && !untilPlan {
			st.Current.CalledHuman = true
		}
	})
	if !already {
		how := "사람이 다시 켤 때까지 기다립니다"
		if untilPlan {
			how = "계획 파일이 생기면 이어 갑니다"
		}
		s.notify(ctx, fmt.Sprintf("상시 시험을 멈췄습니다(기준 시험은 그대로 돕니다). %s\n%s", how, reason))
	}
}

// Run은 ctx가 끝날 때까지 일정을 돈다.
func (s *Scheduler) Run(ctx context.Context) {
	s.mu.Lock()
	s.serverCtx = ctx
	s.mu.Unlock()
	t := time.NewTicker(s.pollFor())
	defer t.Stop()
	for {
		s.step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wake:
		}
	}
}

// step은 일정이 넣은 작업을 지켜보고, 끝났으면 다음 회차를 넣는다.
func (s *Scheduler) step(ctx context.Context) {
	st := s.state()
	if st.Current != nil {
		s.watch(ctx, *st.Current)
		return
	}
	// 설정 파일을 빼고 다시 떴으면 남은 상태가 켜져 있어도 넣지 않는다.
	if !st.Enabled() || s.now().Before(st.NextAt) || (!s.Config.HasBaseline() && !s.Config.HasStanding()) {
		return
	}
	if s.stopped(ctx) {
		return
	}
	if s.Faults != nil {
		if why := s.Faults.Blocked(); why != "" {
			s.block(ctx, "복구에 실패한 인프라 장애가 있어 새 회차를 시작하지 않습니다. 대상을 확인하고 "+
				"POST /v1/infra-faults/retry 또는 /dismiss로 푼 뒤 이어 갑니다: "+why, true)
			return
		}
	}
	if busy := slices.ContainsFunc(s.Queue.Jobs(), func(j runqueue.Job) bool { return !j.Finished() }); busy {
		s.block(ctx, "큐에 다른 작업이 있어 끝나기를 기다립니다", false)
		return
	}
	r, ok := s.next(ctx, st)
	if !ok {
		return
	}
	if p := limitProblems(s.Config.Limits, r); len(p) > 0 {
		s.refuse(ctx, r, "안전 한도: "+strings.Join(p, "; "))
		return
	}
	if err := s.Fleets.Ensure(ctx, r.fleet, func(f string, a ...any) { slog.Info("일정 · " + fmt.Sprintf(f, a...)) }); err != nil {
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, fleet.ErrBusy) {
			// API 띄우기처럼 다른 쪽이 묶음을 바꾸는 중이다. 끝나면 풀리므로 알리지 않고 다시 본다.
			s.block(ctx, fmt.Sprintf("%s: 차량 묶음을 바꾸지 못해 기다립니다: %v", r.title, err), false)
			s.retryLater()
			return
		}
		s.block(ctx, fmt.Sprintf("%s: 차량 묶음 %s 전환 실패로 시작하지 않습니다: %v", r.title, r.fleet, err), true)
		s.update(func(st *State) { st.NextAt = s.now().Add(s.Config.Rest()) })
		return
	}
	if r.track == TrackStanding {
		// 묶음을 켠 뒤에 모두 검사한다(카나리 단계 배포는 io에 켜진 대상 차량 수를 본다).
		if res := s.checker().Check(ctx, r.sub, st.History); !res.OK() {
			s.planProblems(ctx, r.planPath, res)
			return
		}
	} else if why := s.quiet(ctx); why != "" {
		s.block(ctx, r.title+": "+why, true)
		s.retryLater()
		return
	}
	// 묶음 전환(최대 FleetSwitchMinutes)과 점검 사이에 일정을 끄거나 중지 파일을 두었으면 넣지 않는다.
	if !s.state().on(r.track) || s.stopped(ctx) {
		return
	}
	s.submit(ctx, r)
}

// waitRetry는 기다리면 풀리는 점검(잔잔함, 남은 캠페인)에 걸렸을 때 다시 보는 간격이다. 점검마다 io 차량 현황·
// Prometheus·OTA 서버를 읽으므로 확인 간격(기본 30초)마다 되풀이하지 않는다.
const waitRetry = 2 * time.Minute

// retryLater는 waitRetry 뒤에 다시 보게 한다.
func (s *Scheduler) retryLater() {
	s.update(func(st *State) { st.NextAt = s.now().Add(waitRetry) })
}

// stopped는 중지 파일이 있으면 막힌 이유로 남기고 참을 돌려준다.
func (s *Scheduler) stopped(ctx context.Context) bool {
	if _, err := os.Stat(s.Config.StopFile); err != nil {
		return false
	}
	s.block(ctx, fmt.Sprintf("중지 파일 %s가 있어 새 회차를 시작하지 않습니다", s.Config.StopFile), true)
	return true
}

// block은 새 회차를 넣지 못하는 이유를 남긴다. 같은 이유는 한 번만 알리고, 상태 파일도 다시 쓰지 않는다.
func (s *Scheduler) block(ctx context.Context, reason string, notify bool) {
	if s.state().Blocked == reason {
		return
	}
	s.update(func(st *State) { st.Blocked = reason })
	if notify {
		s.notify(ctx, reason)
	}
}

// next는 이번에 넣을 회차를 고른다. 둘 다 켜져 있으면 지난번과 다른 갈래부터 본다.
func (s *Scheduler) next(ctx context.Context, st State) (round, bool) {
	tracks := []Track{TrackBaseline, TrackStanding}
	if st.Last == TrackBaseline {
		tracks = []Track{TrackStanding, TrackBaseline}
	}
	for _, t := range tracks {
		switch {
		case t == TrackBaseline && st.Baseline && s.Config.HasBaseline():
			rounds := s.Config.Baseline.Rounds
			br := rounds[st.BaselineNext%len(rounds)]
			r, err := baselineRound(s.Config, s.Catalog, br)
			if err == nil {
				// 기준 시험 시나리오의 장애(유지 20·35·50분 등)는 실행기가 자동 복구로 넣으므로 없으면 시작하지 않는다.
				err = s.checkFaults(r.job)
			}
			if err != nil {
				s.update(func(st *State) { st.Baseline = false })
				s.notify(ctx, fmt.Sprintf("기준 시험 %s를 만들지 못해 기준 시험을 껐습니다: %v", br.File, err))
				continue
			}
			return r, true
		case t == TrackStanding && st.Standing && s.Config.HasStanding():
			if r, ok := s.nextStanding(ctx, st); ok {
				return r, true
			}
		}
	}
	return round{}, false
}

// nextStanding은 계획 폴더에서 다음 계획을 골라 검사한다. 걸린 계획은 rejected로 옮기고 알린다.
// 앞 회차가 잔잔하지 않거나 캠페인이 남은 것처럼 기다리면 풀리는 이유로만 걸렸으면 옮기지 않고 기다린다.
func (s *Scheduler) nextStanding(ctx context.Context, st State) (round, bool) {
	if st.Held != "" && !st.HeldUntilPlan {
		return round{}, false
	}
	plans, bad, err := s.readPlans()
	if err != nil {
		s.HoldStanding(ctx, err.Error(), false)
		return round{}, false
	}
	for path, perr := range bad {
		s.reject(ctx, path, fmt.Sprintf("계획 파일 %s를 읽지 못해 실행하지 않습니다: %v", path, perr))
	}
	if len(plans) == 0 {
		if st.Held == "" {
			s.HoldStanding(ctx, "다음 계획 파일이 없습니다", true)
		}
		return round{}, false
	}
	if st.Held != "" {
		s.update(func(st *State) { st.unhold() })
		s.notify(ctx, "계획 파일이 생겨 상시 시험을 이어 갑니다")
	}
	// 묶음을 켜기 전에는 기다리면 풀리는 검사를 빼고 본다. 모두 보는 검사는 묶음을 켠 뒤 step이 한다.
	pf := plans[0]
	c := s.checker()
	c.State = &beforeSwitch{State: c.State, layoutCount: c.LayoutTargetCount}
	res := c.Check(ctx, pf.sub, st.History)
	if !res.OK() {
		s.reject(ctx, pf.path, res.Message())
		return round{}, false
	}
	r, err := standingRound(s.Config, s.Catalog, s.Layout, res.Run, pf.path)
	if err != nil {
		s.reject(ctx, pf.path, fmt.Sprintf("상시 시험 계획 실행 안 함: %s\n%v", pf.sub.File, err))
		return round{}, false
	}
	why := s.checkFaults(r.job)
	if f := r.job.Fault; why == nil && f != nil {
		if p, ok := catalog.FindPart(f.Part); !ok || p.Kind != catalog.PartInfraFault {
			why = fmt.Errorf("장애 부품 %s는 인프라 장애가 아니라 일정이 아직 넣지 못합니다", f.Part)
		}
	}
	if why != nil {
		s.reject(ctx, pf.path, fmt.Sprintf("상시 시험 계획 실행 안 함: %s\n%v", pf.sub.File, why))
		return round{}, false
	}
	r.sub = pf.sub
	return r, true
}

// checkFaults는 실행기가 j의 장애를 넣을 수 있는지 본다(runserver.ScenarioJob.CheckFaults). 실행 서버는 인프라 장애
// 자동 복구가 있으면 회차 장애와 시나리오 장애를 함께 연결하므로 둘 다 s.Faults로 본다.
func (s *Scheduler) checkFaults(j runserver.ScenarioJob) error {
	return j.CheckFaults(s.Faults != nil, s.Faults != nil)
}

// waitable은 기다리면 풀릴 수 있는 검사(앞 회차 잔잔함, 남은 캠페인, 묶음을 켜야 셀 수 있는 카나리 대상 차량 수)다.
func waitable(p plan.Problem) bool {
	return p.Check == plan.CheckQuiet || p.Check == plan.CheckCampaigns || p.Check == plan.CheckCanaryCount
}

func (s *Scheduler) checker() plan.Checker {
	return plan.Checker{Catalog: s.Catalog, Layout: s.Layout, State: s.Cluster, Config: s.Config.PlanConfig()}
}

// beforeSwitch는 묶음을 켜기 전 검사에 쓰는 plan.State다. 기다리면 풀리는 검사(waitable)는 통과로 본다.
// 카나리 대상 차량 수는 io에 켜진 수 대신 묶음 구성으로 센 수(layoutCount)와 서버 수를 대조한다. 검사 한 번에 하나씩 쓴다.
type beforeSwitch struct {
	plan.State
	layoutCount func(fleet string, t plan.Target) (int, error)
	// serverUnread는 서버 수를 잠깐 읽지 못해 대조를 묶음을 켠 뒤 검사에 맡긴 것이다.
	serverUnread bool
}

func (*beforeSwitch) Unsettled(context.Context) (string, error)       { return "", nil }
func (*beforeSwitch) OpenCampaigns(context.Context) ([]string, error) { return nil, nil }

// ServerTargetCount는 서버 수를 그대로 돌려준다. 서버 수는 묶음을 켜는 것과 상관없어 묶음을 켜기 전에 대조한다.
// 서버 수가 묶음 구성과 다르면 묶음을 켜도 io 수와 같아지지 않고, 조회 API가 없거나(settle.ErrNoServerCount,
// orbit-server v2.8.0 전) 서버가 거절하면(settle.ErrServerCountRefused) 기다려도 풀리지 않는다. 묶음을 켠 뒤
// 검사는 이를 waitable로 보고 끝없이 기다리므로, 켜기 전에 걸러 계획을 rejected로 옮기게 한다. 그 밖의 조회
// 오류(연결 실패 등)는 잠깐일 수 있어 통과로 보고 묶음을 켠 뒤 검사에 맡긴다.
func (b *beforeSwitch) ServerTargetCount(ctx context.Context, t plan.Target) (int, error) {
	n, err := b.State.ServerTargetCount(ctx, t)
	if err != nil && !errors.Is(err, settle.ErrNoServerCount) && !errors.Is(err, settle.ErrServerCountRefused) {
		b.serverUnread = true
		return 0, nil
	}
	return n, err
}

// IOTargetCount는 묶음을 모두 켰을 때 io에 켜질 대상 차량 수(묶음 구성)다. plan.Checker는 서버 수를 읽은 뒤에
// 부른다. 서버 수를 읽지 못해 통과로 본 경우는 그 0에 맞춘다.
func (b *beforeSwitch) IOTargetCount(_ context.Context, fleet string, t plan.Target) (int, error) {
	if b.serverUnread {
		return 0, nil
	}
	return b.layoutCount(fleet, t)
}

// planProblems는 검사에 걸린 계획을 처리한다. 기다리면 풀리는 이유로만 걸렸으면 그대로 두고 알린다.
func (s *Scheduler) planProblems(ctx context.Context, path string, res plan.Result) {
	if !slices.ContainsFunc(res.Problems, func(p plan.Problem) bool { return !waitable(p) }) {
		s.block(ctx, res.Message(), true)
		// 다음에는 기준 시험부터 보게 해, 기다리는 상시 계획이 기준 시험을 막지 않게 한다.
		s.update(func(st *State) { st.Last = TrackStanding })
		s.retryLater()
		return
	}
	s.reject(ctx, path, res.Message())
}

// reject는 계획 파일을 rejected 폴더로 옮기고 알린다.
func (s *Scheduler) reject(ctx context.Context, path, msg string) {
	if err := movePlan(path, rejectedDir); err != nil {
		msg += fmt.Sprintf("\n(계획 파일을 옮기지 못했습니다: %v. 상시 시험을 멈춥니다)", err)
		s.HoldStanding(ctx, msg, false)
		return
	}
	s.notify(ctx, msg)
}

// refuse는 안전 한도를 넘은 회차를 시작하지 않는다. 상시 시험은 계획을 rejected로 옮기고,
// 기준 시험은 설정을 고치기 전에는 같은 회차가 계속 걸리므로 기준 시험을 끈다.
func (s *Scheduler) refuse(ctx context.Context, r round, why string) {
	msg := fmt.Sprintf("%s 실행 안 함 · %s", r.title, why)
	if r.track == TrackStanding {
		s.reject(ctx, r.planPath, msg)
		return
	}
	s.update(func(st *State) { st.Baseline = false })
	s.notify(ctx, msg+"\n기준 시험을 껐습니다. 설정을 고친 뒤 다시 켜 주십시오")
}

// quiet는 앞 회차가 잔잔하지 않거나 캠페인이 남았으면 그 이유다. 읽지 못해도 시작하지 않는다.
func (s *Scheduler) quiet(ctx context.Context) string {
	var p []string
	if reason, err := s.Cluster.Unsettled(ctx); err != nil {
		p = append(p, fmt.Sprintf("잔잔함 확인 실패: %v", err))
	} else if reason != "" {
		p = append(p, "앞 회차가 아직 잔잔해지지 않았습니다: "+reason)
	}
	if names, err := s.Cluster.OpenCampaigns(ctx); err != nil {
		p = append(p, fmt.Sprintf("남은 캠페인 확인 실패: %v", err))
	} else if len(names) > 0 {
		p = append(p, "활성 · 일시 중지 캠페인이 남아 있습니다: "+strings.Join(names, ", "))
	}
	if len(p) == 0 {
		return ""
	}
	return "시작하지 않습니다. " + strings.Join(p, "; ")
}

// submit은 회차를 큐에 넣고 알린다.
func (s *Scheduler) submit(ctx context.Context, r round) {
	payload, err := json.Marshal(r.job)
	if err == nil {
		var j runqueue.Job
		if j, err = s.Queue.Submit(r.title, Owner, payload); err == nil {
			s.started(ctx, r, j)
			return
		}
	}
	s.block(ctx, fmt.Sprintf("%s: 큐에 넣지 못했습니다: %v", r.title, err), true)
}

func (s *Scheduler) started(ctx context.Context, r round, j runqueue.Job) {
	cur := &Current{JobID: j.ID, Track: r.track, RunID: runserver.RunID(j), Title: r.title, Plan: r.plan, PlanPath: r.planPath}
	if r.plan != nil {
		if rr, err := recovery.NewRound(cur.RunID, r.plan, s.Catalog); err == nil {
			cur.Recovery = &rr
		}
	}
	s.update(func(st *State) {
		st.Current, st.Last, st.Blocked = cur, r.track, ""
		if r.track == TrackBaseline {
			st.BaselineNext++
		}
	})
	s.notify(ctx, fmt.Sprintf("회차 시작: %s (작업 #%d, RUN_ID %s, 차량 묶음 %s)", r.title, j.ID, cur.RunID, r.fleet))
}

// watch는 일정이 넣은 작업이 끝났는지 보고, 끝났으면 뒷일(알림, 계획 파일 옮기기, 신규 항목 결과, 분석 호출)을 한다.
// 작업이 실패하거나 취소되면 일정을 모두 끈다.
func (s *Scheduler) watch(ctx context.Context, cur Current) {
	j, err := s.Queue.Job(cur.JobID)
	if errors.Is(err, runqueue.ErrNotFound) {
		s.update(func(st *State) { st.Current = nil })
		return
	}
	if err != nil || !j.Finished() {
		return
	}
	ok := j.Status == runqueue.StatusDone
	if ok {
		s.notify(ctx, fmt.Sprintf("회차 끝: %s (작업 #%d, RUN_ID %s)", cur.Title, j.ID, cur.RunID))
	} else {
		s.notify(ctx, fmt.Sprintf("회차 중단(%s): %s (작업 #%d, RUN_ID %s) %s\n일정을 껐습니다. 확인한 뒤 다시 켜 주십시오",
			j.Status, cur.Title, j.ID, cur.RunID, j.Error))
	}
	if cur.Plan != nil {
		if err := movePlan(cur.PlanPath, doneDir); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.notify(ctx, fmt.Sprintf("돌린 계획 파일 %s를 옮기지 못했습니다: %v", cur.PlanPath, err))
		}
		s.recordTrial(ctx, cur, !ok)
	}
	s.update(func(st *State) {
		st.Current = nil
		if cur.Plan != nil {
			st.remember(cur.Plan.Combo)
		}
		if !ok {
			st.Baseline, st.Standing = false, false
		}
	})
	if ok && cur.Plan != nil && s.Analyst != nil {
		s.analyze(ctx, cur)
	}
}

// analyze는 끝난 상시 시험 회차를 Claude로 분석하고, 요약을 알린 뒤 Claude가 쓴 목록 추가 요청을 반영한다.
// 실패하면 상시 시험만 멈추고(계획 파일이 생기면 이어 감) 알린다. 기준 시험은 그대로 돈다.
func (s *Scheduler) analyze(ctx context.Context, cur Current) {
	msg, err := s.Analyst.Analyze(ctx, Finished{RunID: cur.RunID, JobID: cur.JobID, Combo: cur.Plan.Combo, Recovery: cur.RecoveryStatus})
	if err != nil {
		if ctx.Err() == nil {
			s.HoldStanding(ctx, fmt.Sprintf("Claude 분석 호출 실패(%s): %v", cur.RunID, err), true)
		}
		return
	}
	s.notify(ctx, msg)
	s.takeCatalogRequests(ctx)
}

// recordTrial은 신규 항목을 쓴 회차의 결과를 목록에 남긴다. 사람을 불렀거나 회차가 실패했으면 `사용 안 함`이다.
func (s *Scheduler) recordTrial(ctx context.Context, cur Current, failed bool) {
	if len(cur.Plan.TrialItems) == 0 || s.CatalogPath == "" {
		return
	}
	called := failed || cur.CalledHuman
	note := "신규 실행 " + cur.RunID
	for _, id := range cur.Plan.TrialItems {
		ev, err := s.Catalog.RecordTrial(id, called, note, s.now())
		if err != nil {
			continue // 이미 다른 회차가 결과를 남겼다
		}
		s.notify(ctx, ev.Message())
	}
	if err := s.Catalog.Save(s.CatalogPath); err != nil {
		s.notify(ctx, fmt.Sprintf("목록 파일 저장 실패: %v", err))
	}
}
