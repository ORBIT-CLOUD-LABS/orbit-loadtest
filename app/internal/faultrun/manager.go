package faultrun

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
)

// 기본 주기·시간이다.
const (
	// DefaultPoll은 감지 신호를 읽는 주기다. 수집 간격(5초)과 같다.
	DefaultPoll = 5 * time.Second
	// DefaultSettle은 복구 짝이 끝난 뒤 감지 신호가 넣기 전으로 돌아오기를 기다리는 시간이다.
	DefaultSettle = 10 * time.Minute
	// DefaultHold는 원래대로 돌아왔지만 VIP 주인이 넣기 전과 다를 때, 그 주인이 그대로인지 지켜보는 시간이다.
	// preempt 쌍(rp)은 돌아온 노드가 수집되기 시작한 뒤 VIP를 되찾기까지 수집 간격 몇 번이 걸린다.
	DefaultHold = 30 * time.Second
	// injectTimeout은 넣기 전 신호 읽기와 장애 스크립트 넣기에 쓰는 시간이다.
	injectTimeout = 2 * time.Minute
	// readTimeout·pinTimeout은 신호 한 번 읽기와 핀 하나에 쓰는 시간이다.
	readTimeout = 30 * time.Second
	pinTimeout  = 10 * time.Second
	// recentShown은 Status에 함께 보이는 최근 기록 수다.
	recentShown = 20
)

var (
	// ErrBusy는 같은 장비나 같은 쌍의 반대쪽에 넣은 장애가 아직 끝나지 않았을 때다(catalog.Target.Conflict).
	// 장애 스크립트도 같은 규칙으로 거부한다.
	ErrBusy = errors.New("함께 넣을 수 없는 인프라 장애가 아직 끝나지 않았습니다")
	// ErrBlocked는 복구에 실패한 장애를 확인하지 않았을 때다. 장비가 달라도 새 장애를 모두 막는다.
	ErrBlocked = errors.New("복구에 실패한 인프라 장애가 있어 다음 장애를 넣지 않습니다. 대상을 확인한 뒤 다시 복구하거나 확인 처리해 주십시오")
	// ErrNothingToResolve는 다시 복구·확인할 실패한 장애가 없을 때다.
	ErrNothingToResolve = errors.New("복구에 실패한 인프라 장애가 없습니다")
	// ErrNotOpen은 Open 전에 부를 때다.
	ErrNotOpen = errors.New("장애 기록을 열지 않았습니다")
)

// Injector는 장애 스크립트 넣기·복구다. faults.Injector가 채운다.
type Injector interface {
	StartInfra(ctx context.Context, f faults.InfraFault) (string, error)
	RecoverInfra(ctx context.Context, f faults.InfraFault) (string, error)
}

// PinFunc는 at 시각에 Grafana 핀을 남긴다(runserver.PinFunc).
type PinFunc func(ctx context.Context, category, text string, at time.Time) error

// Manager는 인프라 장애를 넣고, 길이가 지나면 복구 짝을 부르고, 감지·복구 시각을 기록한다.
// 장비마다 장애 하나를 받고, 장비가 다르면 함께 받는다(같은 쌍의 반대쪽은 앞 장애가 끝나야 받는다).
// Open으로 기록을 읽고 끝나지 않은 장애를 이어 간 뒤 쓴다.
type Manager struct {
	Injector Injector
	// Signals가 nil이면 감지·복구 끝을 신호로 재지 않는다(복구 짝이 끝난 시각을 복구 끝으로 적는다).
	Signals Signals
	// Pin이 nil이면 핀을 남기지 않는다.
	Pin PinFunc
	// RunID는 지금 돌고 있는 실행 서버 작업 ID다. nil이거나 0이면 회차 밖이다.
	RunID func() int64
	// Dir은 기록 파일(FileName)을 둘 폴더다.
	Dir string
	// Poll·Settle·Hold가 0이면 DefaultPoll·DefaultSettle·DefaultHold다.
	Poll   time.Duration
	Settle time.Duration
	Hold   time.Duration
	// Now가 nil이면 time.Now다.
	Now func() time.Time

	mu      sync.Mutex
	recs    []Record
	base    context.Context
	changed chan struct{}
	// wg는 뒤에서 도는 일(drive, watchDetect)이다. 시험이 끝날 때 기다린다.
	wg sync.WaitGroup
}

// Open은 기록을 읽고, 끝나지 않은 장애가 있으면 이어 간다(길이가 남았으면 그 시각에, 지났으면 바로 복구).
// 이어 가는 일과 앞으로 넣는 장애의 타이머는 ctx가 끝나면 멈추고, 다시 Open하면 이어 간다.
func (m *Manager) Open(ctx context.Context) error {
	recs, err := load(m.Dir)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.recs, m.base, m.changed = recs, ctx, make(chan struct{})
	var resume []int64
	for _, r := range recs {
		if !r.State.Finished() {
			resume = append(resume, r.ID)
		}
	}
	m.mu.Unlock()
	for _, id := range resume {
		slog.Info("인프라 장애 이어 감", "id", id)
		m.goDrive(id)
	}
	return nil
}

// Inject는 장애를 넣는다. 넣기 전 감지 신호를 적어 두고, 넣으면 핀을 남기고 길이가 지나면 복구 짝을
// 부르는 일을 뒤에서 이어 간다. 넣기만 기다리고 돌아온다. 장애 스크립트가 거부하면 들어가지 않은
// 것이라 기록만 남긴다. 거부가 아닌 실패는 반쯤 들어갔을 수 있어 바로 복구 짝을 부른다.
// 같은 장비나 같은 쌍 반대쪽의 장애가 끝나지 않았으면 ErrBusy, 복구에 실패한 장애가 있으면 ErrBlocked다.
func (m *Manager) Inject(ctx context.Context, f faults.InfraFault, owner string) (Record, error) {
	return m.inject(ctx, f, owner, false)
}

// InjectAlone은 끝나지 않은 장애가 하나도 없을 때만 넣는다. 장비가 달라도 앞 장애가 끝나지 않았으면 ErrBusy다.
// 시나리오와 회차의 장애가 쓴다: 한 회차의 감지·복구 시각을 다른 장애와 섞이지 않게 재려고 한 번에 하나만 넣는다.
func (m *Manager) InjectAlone(ctx context.Context, f faults.InfraFault, owner string) (Record, error) {
	return m.inject(ctx, f, owner, true)
}

func (m *Manager) inject(ctx context.Context, f faults.InfraFault, owner string, alone bool) (Record, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), injectTimeout)
	defer cancel()
	id, err := m.reserve(f, owner, alone)
	if err != nil {
		return Record{}, err
	}

	var baseline *Snapshot
	note := ""
	if m.Signals == nil {
		note = "감지 신호 없음(Grafana 토큰 없음)"
	} else if s, err := m.read(ctx, f); err != nil {
		note = "넣기 전 감지 신호를 읽지 못함: " + err.Error()
	} else if s.Empty() {
		note = "대상의 감지 신호(VIP 주인·파드 수)가 없음"
	} else {
		baseline = &s
	}
	m.update(id, func(r *Record) {
		r.Baseline, r.Called = baseline, true
		if note != "" {
			r.Note = joinNote(r.Note, note) // 예약할 때 적은 겹침 비고 뒤에 붙인다
		}
	})

	out, err := m.Injector.StartInfra(ctx, f)
	now := m.now()
	if err != nil && faults.IsRejected(err) {
		rec := m.update(id, func(r *Record) {
			r.State, r.Output, r.Error = StateRejected, out, "장애 스크립트가 거부함: "+err.Error()
		})
		return rec, fmt.Errorf("%s 넣기: %w", f.Label(), err)
	}
	rec := m.update(id, func(r *Record) {
		r.State, r.Output, r.Injected, r.RecoverAt = StateInjected, out, now, now.Add(time.Duration(f.DurationSec)*time.Second)
		if err != nil {
			// 반쯤 들어갔을 수 있다. 길이를 기다리지 않고 바로 되돌린다.
			r.RecoverAt = now
			r.Note = joinNote(r.Note, "넣기 실패로 바로 되돌림: "+err.Error())
		}
	})
	m.noteOverlap(id)
	m.pin(rec, f, "장애 넣음", "", now)
	m.goDrive(id)
	if err != nil {
		return rec, fmt.Errorf("%s 넣기: %w", f.Label(), err)
	}
	return rec, nil
}

// reserve는 막혀 있지 않고 함께 넣을 수 없는 장애가 없으면 넣는 중인 기록을 만든다.
// alone이면 장비와 관계없이 끝나지 않은 장애가 있으면 만들지 않는다.
func (m *Manager) reserve(f faults.InfraFault, owner string, alone bool) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.base == nil {
		return 0, ErrNotOpen
	}
	// 복구에 실패한 장애가 있으면 장비가 달라도 넣지 않는다. 끝나지 않은 장애보다 먼저 본다.
	for _, r := range m.recs {
		if r.Blocking() {
			return 0, fmt.Errorf("%w (%s: %s)", ErrBlocked, r.Label, r.Error)
		}
	}
	for _, r := range m.recs {
		if r.State.Finished() {
			continue
		}
		// 목록에서 빠진 대상의 기록은 어느 장비인지 몰라 끝날 때까지 새 장애를 모두 막는다.
		why := "끝나지 않은 장애의 대상이 목록에 없습니다"
		if o, ok := catalog.FindTarget(r.Target); ok {
			why = f.Target.Conflict(o)
		}
		if why == "" && alone {
			why = "한 번에 하나만 넣는 장애(시나리오·회차)라 앞 장애가 끝나야 넣습니다"
		}
		if why != "" {
			return 0, fmt.Errorf("%w: %s: %s (%s)", ErrBusy, why, r.Label, r.State)
		}
	}
	var id int64 = 1
	if n := len(m.recs); n > 0 {
		id = m.recs[n-1].ID + 1
	}
	var run int64
	if m.RunID != nil {
		run = m.RunID()
	}
	// 같은 쌍 같은 쪽의 끝나지 않은 장애와는 감지 신호가 섞여 감지·복구 시각이 따로 넣을 때와 다를 수 있다.
	// 이 기록의 비고에 앞 장애를 남긴다. 앞 장애의 비고에는 이 장애가 들어간 뒤에 남긴다(noteOverlap).
	note := ""
	for _, r := range m.recs {
		if !r.State.Finished() && sameSide(r.Target, f.Target.Name) {
			note = joinNote(note, overlapNote(r.ID, r.Label))
		}
	}
	m.recs = append(m.recs, Record{
		ID: id, RunID: run, Owner: owner,
		Part: f.Part.ID, Recovery: f.Recovery.ID, Kind: f.Part.Name, Target: f.Target.Name,
		Label: f.Label(), DurationSec: f.DurationSec, State: StateInjecting, Note: note,
	})
	m.saveLocked()
	return id, nil
}

// sameSide는 두 대상이 같은 쌍의 같은 쪽인지다. 그런 대상은 감지 신호(쌍의 VIP 주인·노드, 클러스터의 파드 수)를
// 함께 흔든다. 목록에 없는 대상은 거짓이다.
func sameSide(a, b string) bool {
	ta, ok := catalog.FindTarget(a)
	if !ok {
		return false
	}
	tb, ok := catalog.FindTarget(b)
	return ok && ta.Pair != "" && ta.Pair == tb.Pair && ta.Side == tb.Side
}

func overlapNote(id int64, label string) string {
	return fmt.Sprintf("같은 쌍 같은 쪽 장애와 겹침: #%d %s", id, label)
}

// noteOverlap은 장애 id가 들어간 뒤, 먼저 넣어 아직 끝나지 않은 같은 쌍 같은 쪽 장애의 비고에 id를 남긴다.
// 장애 스크립트가 거부해 들어가지 않은 장애는 겹친 것이 아니므로 넣기 전(reserve)에는 남기지 않는다.
// id보다 나중에 넣은 장애는 자기가 들어갈 때 id의 비고에 남긴다.
func (m *Manager) noteOverlap(id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(id)
	if i < 0 {
		return
	}
	me, noted := m.recs[i], false
	for j := range m.recs {
		if r := &m.recs[j]; r.ID < id && !r.State.Finished() && sameSide(r.Target, me.Target) {
			r.Note = joinNote(r.Note, overlapNote(me.ID, me.Label))
			noted = true
		}
	}
	if noted {
		m.saveLocked()
	}
}

// overlapHeld는 기록 id와 같은 쌍 같은 쪽에, 아직 복구 짝이 끝나지 않은(대상이 내려가 있는) 다른 장애가 있는지다.
// 그동안은 id의 복구 짝이 끝났어도 감지 신호가 넣기 전으로 돌아올 수 없다.
func (m *Manager) overlapHeld(id int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(id)
	if i < 0 {
		return false
	}
	return slices.ContainsFunc(m.recs, func(r Record) bool {
		down := r.State == StateInjecting || r.State == StateInjected || r.State == StateRecovering
		return r.ID != id && down && sameSide(r.Target, m.recs[i].Target)
	})
}

func (m *Manager) goDrive(id int64) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.drive(id)
	}()
}

// drive는 장애 하나를 끝까지 이어 간다: 길이를 기다리며 감지를 보고, 복구 짝을 부르고, 신호가
// 돌아오기를 기다린다. 단계마다 기록을 남기므로 서버가 꺼졌다 다시 떠도 그 단계부터 이어 간다.
func (m *Manager) drive(id int64) {
	ctx := m.base
	rec, _ := m.get(id)
	f, err := faults.FindInfraFault(rec.Part, rec.Target)
	if err != nil {
		m.fail(id, "목록에 없는 장애라 되돌리지 못함: "+err.Error())
		return
	}
	if rec.State == StateInjecting {
		if !rec.Called {
			// 장애 스크립트를 부르기 전(넣기 전 신호 읽기 중)에 서버가 꺼졌다. 들어가지 않았으므로 되돌리지 않는다.
			m.update(id, func(r *Record) {
				r.State = StateRejected
				r.Note = joinNote(r.Note, "장애 스크립트를 부르기 전에 실행 서버가 꺼져 넣지 않음")
			})
			return
		}
		// 넣는 도중 서버가 꺼졌다. 들어갔는지 몰라 바로 되돌린다(복구 짝은 여러 번 불러도 같다).
		now := m.now()
		rec = m.update(id, func(r *Record) {
			if r.Injected.IsZero() {
				r.Injected = now
			}
			r.State, r.RecoverAt = StateInjected, now
			r.Note = joinNote(r.Note, "넣는 도중 실행 서버가 꺼져 바로 되돌림")
		})
		m.noteOverlap(id) // 들어갔을 수 있으므로 겹친 장애의 비고에도 남긴다
	}

	// 감지는 복구 짝이 끝날 때까지 따로 본다. 파드 강제 삭제처럼 바로 복구를 부르는 장애도 감지를 놓치지 않게
	// 한다. 그 뒤로는 settle이 같은 조회로 감지도 본다.
	dctx, stopDetect := context.WithCancel(ctx)
	defer stopDetect()
	if rec.Baseline != nil && rec.Detected.IsZero() {
		base := *rec.Baseline
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			m.watchDetect(dctx, id, f, base)
		}()
	}

	if rec.State == StateInjected {
		if !m.sleepUntil(ctx, rec.RecoverAt) {
			return
		}
		now := m.now()
		rec = m.update(id, func(r *Record) { r.State, r.RecoveryStarted = StateRecovering, now })
		m.pin(rec, f, "복구 시작", "", now)
	}
	if rec.State == StateRecovering {
		rctx, cancel := context.WithTimeout(ctx, faults.RecoveryTimeout)
		out, err := m.Injector.RecoverInfra(rctx, f)
		cancel()
		if ctx.Err() != nil {
			return // 서버가 끝나는 중이다. 다시 뜨면 복구 짝을 다시 부른다.
		}
		if err != nil && faults.IsRejected(err) {
			// 장애 스크립트가 이 복구를 받지 않는다. 되돌린 뒤 다시 복구는 스크립트가 정한 시간 안에서 다시 실행하므로,
			// 거부는 그 시간이 지났거나 새 장애가 들어간 때다(이미 되돌렸음). 원래대로 돌아오기를 기다린다.
			out = joinNote(out, "장애 스크립트가 거부함(이미 되돌린 것으로 봄): "+err.Error())
			err = nil
		}
		if err != nil {
			m.update(id, func(r *Record) { r.RecoveryOutput = out })
			m.fail(id, fmt.Sprintf("%s 실패: %v", f.Recovery.Name, err))
			return
		}
		rec = m.update(id, func(r *Record) { r.State, r.RecoveryOutput = StateSettling, out })
	}
	if rec.State == StateSettling {
		stopDetect()
		m.settle(ctx, id, f)
	}
}

// watchDetect는 감지 신호가 넣기 전과 달라질 때까지 읽는다. 달라지면 그 시각을 감지로 적고 핀을 남긴다.
func (m *Manager) watchDetect(ctx context.Context, id int64, f faults.InfraFault, base Snapshot) {
	for {
		at := m.now()
		if s, err := m.read(ctx, f); err == nil && m.markDetected(id, f, s, base, at) {
			return
		}
		if !m.sleep(ctx, m.poll()) {
			return
		}
	}
}

// markDetected는 s가 base와 달라졌으면 처음 한 번만 at을 감지로 적고 핀을 남긴다. 달라졌으면 참이다.
func (m *Manager) markDetected(id int64, f faults.InfraFault, s, base Snapshot, at time.Time) bool {
	if !s.Changed(base) {
		return false
	}
	first := false
	rec := m.update(id, func(r *Record) {
		if r.Detected.IsZero() {
			r.Detected, first = at, true
		}
	})
	if first {
		m.pin(rec, f, "장애 감지됨", "", at)
	}
	return true
}

// settle은 복구 짝이 끝난 뒤 감지 신호가 넣기 전으로 돌아오기를 기다린다. 돌아온 시각을 복구 끝으로
// 적는다. 넣기 전 신호가 없으면 복구 짝이 끝난 시각을 복구 끝으로 적는다. 같은 쌍 같은 쪽의 다른 장애가
// 내려가 있는 동안은 기다리는 시간을 재지 않는다(overlapHeld).
func (m *Manager) settle(ctx context.Context, id int64, f faults.InfraFault) {
	rec, _ := m.get(id)
	// 핀을 먼저 남긴다. 기록이 끝나면 기다리던 쪽(Wait)이 바로 다음으로 넘어가기 때문이다.
	// moved는 VIP 주인이 넣기 전과 달라진 채 돌아온 쌍이다(nopreempt). 핀과 기록지 비고에 남긴다.
	finish := func(at time.Time, moved string) {
		m.pin(rec, f, "복구 끝", moved, at)
		m.update(id, func(r *Record) {
			r.State, r.Recovered = StateDone, at
			if moved != "" {
				r.Note = joinNote(r.Note, moved)
			}
		})
	}
	if rec.Baseline == nil {
		finish(m.now(), "")
		return
	}
	settle := m.Settle
	if settle <= 0 {
		settle = DefaultSettle
	}
	hold := m.hold()
	deadline := m.now().Add(settle)
	last := ""
	// moved·since는 원래대로지만 VIP 주인이 넣기 전과 다른 상태와 그 상태를 처음 본 시각이다. preempt 쌍은
	// 노드가 돌아온 뒤 잠시 있다 VIP를 되찾으므로, 주인이 hold 동안 그대로일 때만 바뀐 채 끝난 것으로 본다.
	var moved string
	var since time.Time
	for {
		at := m.now()
		s, err := m.read(ctx, f)
		switch {
		case err != nil:
			last = "감지 신호를 읽지 못함: " + err.Error()
		case s.Restored(*rec.Baseline):
			mv := s.vipMoved(*rec.Baseline)
			if mv == "" {
				finish(at, "")
				return
			}
			if mv != moved {
				moved, since = mv, at
			}
			if at.Sub(since) >= hold {
				finish(since, moved)
				return
			}
			last = "VIP 주인이 자리 잡기를 기다림: " + moved
		default:
			moved, since = "", time.Time{}
			last = s.diff(*rec.Baseline)
			m.markDetected(id, f, s, *rec.Baseline, at)
		}
		if ctx.Err() != nil {
			return // 서버가 끝나는 중이다. 다시 뜨면 다시 기다린다.
		}
		// 같은 쌍 같은 쪽의 다른 장애가 아직 내려가 있으면 신호가 돌아올 수 없으므로, 그 장애의 복구 짝이
		// 끝난 때부터 기다리는 시간을 다시 잰다.
		if m.overlapHeld(id) {
			deadline = at.Add(settle)
		}
		// 기다리는 시간이 끝날 때 주인이 자리 잡기를 기다리는 중이면 hold만큼 더 기다린다.
		limit := deadline
		if !since.IsZero() {
			limit = deadline.Add(hold)
		}
		if !at.Before(limit) {
			m.fail(id, fmt.Sprintf("%s 뒤 %s 안에 원래대로 돌아오지 않음: %s", f.Recovery.Name, settle, last))
			return
		}
		if !m.sleep(ctx, m.poll()) {
			return
		}
	}
}

// fail은 장애를 실패로 끝내고 핀을 남긴다. 확인할 때까지 다음 장애를 막는다.
func (m *Manager) fail(id int64, msg string) {
	now := m.now()
	rec, _ := m.get(id)
	slog.Warn("인프라 장애 복구 실패", "id", id, "fault", rec.Label, "err", msg)
	if f, err := faults.FindInfraFault(rec.Part, rec.Target); err == nil {
		m.pin(rec, f, "복구 실패", "", now)
	}
	m.update(id, func(r *Record) { r.State, r.Error = StateFailed, msg })
}

// Retry는 복구에 실패한 장애 id의 복구 짝을 다시 부르고 신호가 돌아오기를 다시 기다린다. 뒤에서 이어 간다.
// id가 0이면 복구에 실패한 장애 가운데 가장 나중에 넣은 것이다.
func (m *Manager) Retry(id int64) (Record, error) {
	rec, err := m.resolve(id, func(r *Record) {
		r.Note = joinNote(r.Note, "다시 복구: "+r.Error)
		r.State, r.Error = StateRecovering, ""
	})
	if err != nil {
		return rec, err
	}
	m.goDrive(rec.ID)
	return rec, nil
}

// Dismiss는 복구에 실패한 장애 id를 사람이 확인한 것으로 둔다. 대상은 손으로 원래대로 돌려놓은 뒤 부른다.
// id가 0이면 복구에 실패한 장애 가운데 가장 나중에 넣은 것이다. 복구에 실패한 장애가 더 남아 있으면
// 그것도 풀어야 새 장애를 다시 받는다.
func (m *Manager) Dismiss(id int64) (Record, error) {
	return m.resolve(id, func(r *Record) { r.Dismissed = true })
}

// resolve는 복구에 실패한 장애 id(0이면 가장 나중에 넣은 것)를 change로 바꾼다. 그런 장애가 없으면
// ErrNothingToResolve다.
func (m *Manager) resolve(id int64, change func(r *Record)) (Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.base == nil {
		return Record{}, ErrNotOpen
	}
	for i := len(m.recs) - 1; i >= 0; i-- {
		if r := &m.recs[i]; r.Blocking() && (id == 0 || r.ID == id) {
			change(r)
			m.saveLocked()
			return *r, nil
		}
	}
	if id != 0 {
		return Record{}, fmt.Errorf("%w: 기록 %d", ErrNothingToResolve, id)
	}
	return Record{}, ErrNothingToResolve
}

// Status는 끝나지 않은 장애, 새 장애를 막고 있는 장애, 최근 기록이다. 목록은 모두 새것부터다.
type Status struct {
	// Actives는 끝나지 않은 장애 모두, Active는 그 가운데 가장 나중에 넣은 것이다.
	Active  *Record  `json:"active,omitempty"`
	Actives []Record `json:"actives"`
	// BlockedAll은 복구에 실패해 새 장애를 막고 있는 장애 모두, Blocked는 그 가운데 가장 나중에 넣은 것이다.
	Blocked    *Record  `json:"blocked,omitempty"`
	BlockedAll []Record `json:"blockedAll"`
	Recent     []Record `json:"recent"`
}

// Status는 지금 상태를 읽는다.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Status{Actives: []Record{}, BlockedAll: []Record{}, Recent: []Record{}}
	for i := len(m.recs) - 1; i >= 0; i-- {
		r := m.recs[i]
		if !r.State.Finished() {
			s.Actives = append(s.Actives, r)
		}
		if r.Blocking() {
			s.BlockedAll = append(s.BlockedAll, r)
		}
		if len(s.Recent) < recentShown {
			s.Recent = append(s.Recent, r)
		}
	}
	if len(s.Actives) > 0 {
		s.Active = &s.Actives[0]
	}
	if len(s.BlockedAll) > 0 {
		s.Blocked = &s.BlockedAll[0]
	}
	return s
}

// Sheet는 from~to에 넣은 장애의 기록지 줄이다(넣은 순서). to가 비면 끝을 두지 않는다. 거부된 장애는 빠진다.
func (m *Manager) Sheet(from, to time.Time) []runreport.FaultRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []runreport.FaultRecord
	for _, r := range m.recs {
		if r.State == StateRejected || r.Injected.IsZero() || r.Injected.Before(from) || !to.IsZero() && r.Injected.After(to) {
			continue
		}
		out = append(out, r.Sheet())
	}
	return out
}

// Wait는 장애 id가 끝날(복구 끝·실패·거부) 때까지 기다린다. 일정이 다음 장애로 넘어가기 전에 쓴다.
func (m *Manager) Wait(ctx context.Context, id int64) (Record, error) {
	for {
		m.mu.Lock()
		i := m.index(id)
		if i < 0 {
			m.mu.Unlock()
			return Record{}, fmt.Errorf("인프라 장애 기록 %d이 없습니다", id)
		}
		rec, ch := m.recs[i], m.changed
		m.mu.Unlock()
		if rec.State.Finished() {
			return rec, nil
		}
		select {
		case <-ctx.Done():
			return rec, ctx.Err()
		case <-ch:
		}
	}
}

func (m *Manager) get(id int64) (Record, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := m.index(id); i >= 0 {
		return m.recs[i], true
	}
	return Record{}, false
}

func (m *Manager) index(id int64) int {
	return slices.IndexFunc(m.recs, func(r Record) bool { return r.ID == id })
}

// update는 기록 id를 바꿔 남기고 바뀐 기록을 돌려준다.
func (m *Manager) update(id int64, change func(r *Record)) Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(id)
	if i < 0 {
		return Record{}
	}
	change(&m.recs[i])
	m.saveLocked()
	return m.recs[i]
}

// saveLocked는 기록을 파일에 남기고 기다리는 쪽(Wait)을 깨운다. 남기지 못해도 메모리 기록으로 이어 간다.
func (m *Manager) saveLocked() {
	if err := save(m.Dir, m.recs); err != nil {
		slog.Error("인프라 장애 기록 저장 실패", "err", err)
	}
	close(m.changed)
	m.changed = make(chan struct{})
}

func (m *Manager) read(ctx context.Context, f faults.InfraFault) (Snapshot, error) {
	if m.Signals == nil {
		return Snapshot{}, errors.New("감지 신호 없음")
	}
	rctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	return m.Signals.Read(rctx, f)
}

// pin은 단계 핀을 at 시각에 남긴다. note가 있으면 덧붙인다. 기록지 시각과 핀 시각이 같다. 실패해도 장애 흐름은 이어 간다.
func (m *Manager) pin(rec Record, f faults.InfraFault, step, note string, at time.Time) {
	if m.Pin == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(m.base), pinTimeout)
	defer cancel()
	if err := m.Pin(ctx, faults.PinCategory(f.Target.Pair), rec.pinText(step, note), at); err != nil {
		slog.Warn("인프라 장애 핀 실패", "id", rec.ID, "step", step, "err", err)
	}
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) poll() time.Duration {
	if m.Poll > 0 {
		return m.Poll
	}
	return DefaultPoll
}

func (m *Manager) hold() time.Duration {
	if m.Hold > 0 {
		return m.Hold
	}
	return DefaultHold
}

// sleepUntil은 at이 될 때까지 기다린다. ctx가 끝나면 거짓이다. 시계를 주기마다 다시 읽어 Now를 바꾼 시험에서도 맞는다.
func (m *Manager) sleepUntil(ctx context.Context, at time.Time) bool {
	for {
		left := at.Sub(m.now())
		if left <= 0 {
			return true
		}
		if !m.sleep(ctx, min(left, m.poll())) {
			return false
		}
	}
}

func (m *Manager) sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
