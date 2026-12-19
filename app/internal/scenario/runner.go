package scenario

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
)

// OTA는 실행기가 쓰는 OTA 관리자 API다. ota.Client가 구현한다.
type OTA interface {
	Artifacts(ctx context.Context, model string) ([]ota.Artifact, error)
	RegisterCampaign(ctx context.Context, nc ota.NewCampaign) (int64, error)
	Campaigns(ctx context.Context, status string) ([]ota.Campaign, error)
	SetCampaignStatus(ctx context.Context, id int64, status string) error
	CampaignStats(ctx context.Context, id int64) (ota.Stats, error)
}

// SnapshotParts는 실행기가 쓰는 io 현황 조각이다. 켜진 차량의 차종·상태·버전과 io 디스크만 보므로,
// 멈춘 묶음의 상태 파일·네트워크·공유 시나리오는 읽지 않는다(fleet.Manager.StatusParts에 넘긴다).
var SnapshotParts = []string{fleet.PartVehicles, fleet.PartOnlineStates, fleet.PartIO}

// Deps는 실행기가 바깥과 주고받는 것이다. 테스트에서 바꿔 끼운다.
type Deps struct {
	OTA func() (OTA, error)
	// Snapshot은 io 현황을 새로 읽는다. SnapshotParts 조각만 채워도 된다.
	Snapshot func(ctx context.Context) (fleet.Snapshot, error)
	Now      func() time.Time
	Emit     func(event string, data any)
	// Pin은 Grafana에 핀을 남긴다. nil이면 단계 핀을 건너뛴다.
	Pin  func(ctx context.Context, category, text string, at time.Time) error
	Save func(State) error
	// Log는 실행 기록이 한 줄 붙을 때마다 불린다. State.Log는 최근 200줄만 남으므로 전부 남기려면
	// 여기서 받는다. 실행기 잠금 안에서 부르므로 실행기를 다시 부르지 않는다. nil이면 부르지 않는다.
	Log func(LogEntry)
	// Alert는 사람이 봐야 할 일(io 현황을 오래 못 읽음)을 알린다. 실행 기록에도 같은 글이 남는다.
	// 실행기 잠금 안에서 부르므로 보내기(Discord 등)는 따로 돌리고 바로 돌아온다. nil이면 부르지 않는다.
	Alert func(text string)
	// Fault는 시나리오 장애 하나를 넣는다. 넣으면(또는 거부되면) 돌아오고, 길이가 지나면 되돌리는 것은 넣은 쪽이
	// 맡는다(실행 서버는 faultrun, 앱 직접 실행은 앱). 앞 장애가 끝나지 않았으면 오류를 돌려준다. owner는 기록에
	// 남길 넣은 쪽이다. nil이면 장애가 있는 시나리오를 시작하지 않는다.
	Fault func(ctx context.Context, f faults.InfraFault, owner string) error
}

// 실행기가 보내는 이벤트 이름이다.
const (
	EventState    = "scenario:state"
	EventReminder = "scenario:reminder"
)

// 단계 상태다.
const (
	PhaseWaiting = "waiting"
	PhaseRunning = "running"
	PhaseDone    = "done"
)

// minReports는 실패 비율로 일시 중지를 판단하기 전에 필요한 결과 보고 수다.
const minReports = 20

// rateWindow는 1분당 업데이트 대수를 셀 때 보는 기간이다.
const rateWindow = 3 * time.Minute

// blindLimit은 io 현황을 이만큼 넘게 새로 읽지 못하면 자동 일시 중지가 판단하지 못하는 상태로 보는 기준이다.
// 실행 기록·알림(Deps.Alert)에 남기고, 자동 일시 중지 기준을 정한 시나리오면 일시 중지한다(#186).
// 틱 제한 시간(실행 서버 2분)에 끊기는 읽기 다섯 번쯤이다.
const blindLimit = 10 * time.Minute

// slowSnapshot은 io 현황 읽기가 이만큼 넘게 걸리면 실패하지 않았어도 실행 기록에 남기는 기준이다.
// 묶음 시작을 늦었다고 보는 기준(lateLimit)과 같아, 기록만 보고 늦어진 틱을 찾을 수 있다.
const slowSnapshot = lateLimit

// State는 실행 상태다. 앱을 다시 켜도 이어 가도록 파일로 남긴다.
type State struct {
	Running   bool         `json:"running"`
	Paused    bool         `json:"paused"`
	Finished  bool         `json:"finished"`
	File      string       `json:"file"`
	Scenario  Scenario     `json:"scenario"`
	StartedAt time.Time    `json:"startedAt"`
	Phases    []PhaseState `json:"phases"`
	// Steady는 일정 부하 진행이다. 단계별 배포면 비어 있다.
	Steady *SteadyState `json:"steady,omitempty"`
	Next   *NextInfo    `json:"next,omitempty"`
	Pause  *PauseInfo   `json:"pause,omitempty"`
	Watch  Watch        `json:"watch"`
	Log    []LogEntry   `json:"log"`
	Error  string       `json:"error,omitempty"`
	// samples는 지금 단계의 (시각, 완료 대수) 기록이다. 1분당 대수를 센다.
	Samples []Sample `json:"samples,omitempty"`
}

// CampaignRefs는 이 실행이 등록한 캠페인 전부다.
func (s State) CampaignRefs() []CampaignRef {
	var out []CampaignRef
	for _, p := range s.Phases {
		out = append(out, p.Campaigns...)
	}
	if s.Steady != nil {
		for _, c := range s.Steady.Campaigns {
			out = append(out, c.CampaignRef)
		}
	}
	return out
}

// CampaignIDs는 이 실행이 서버에 등록한 캠페인 ID다(등록 전 0은 뺌).
func (s State) CampaignIDs() []int64 {
	var ids []int64
	for _, c := range s.CampaignRefs() {
		if c.ID > 0 {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

// PhaseState는 단계 하나의 진행이다.
type PhaseState struct {
	Index        int           `json:"index"`
	Version      string        `json:"version"`
	Status       string        `json:"status"`
	RegisteredAt time.Time     `json:"registeredAt,omitzero"`
	StartAt      time.Time     `json:"startAt,omitzero"`
	DoneAt       time.Time     `json:"doneAt,omitzero"`
	Campaigns    []CampaignRef `json:"campaigns,omitempty"`
	Total        int           `json:"total"`
	Done         int           `json:"done"`
	// Off는 대상 가운데 꺼진 차량 수다. Total·Done에는 들지 않는다. 진행 중일 때만 갱신한다.
	Off           int          `json:"off"`
	ByModel       []ModelCount `json:"byModel"`
	Succeeded     int64        `json:"succeeded"`
	Failed        int64        `json:"failed"`
	RemindersSent []bool       `json:"remindersSent,omitempty"`
	PinsSent      []bool       `json:"pinsSent,omitempty"`
	// FaultsSent는 단계 장애마다 때가 되어 처리했는지(넣었거나 건너뜀)다. 다시 켜도 같은 장애를 다시 넣지 않는다.
	FaultsSent []bool `json:"faultsSent,omitempty"`
	// TimedOut은 제한 시간이 지나 끝낸 단계다. 모든 차량이 목표 버전이 된 것은 아니다.
	TimedOut       bool      `json:"timedOut,omitempty"`
	LastProgress   int       `json:"lastProgress"`
	LastProgressAt time.Time `json:"lastProgressAt,omitzero"`
}

// CampaignRef는 실행기가 등록한 캠페인이다.
type CampaignRef struct {
	ID    int64  `json:"id"`
	Model string `json:"model"`
	Name  string `json:"name"`
}

// ModelCount는 차종별 진행이다.
type ModelCount struct {
	Model string `json:"model"`
	Done  int    `json:"done"`
	Total int    `json:"total"`
}

// NextInfo는 다음 단계를 시작하는 조건이다.
type NextInfo struct {
	Index        int         `json:"index"`
	Conditions   []Condition `json:"conditions"`
	Ready        bool        `json:"ready"`
	NeedsConfirm bool        `json:"needsConfirm"`
	// 앞 단계의 지금 진행이다. 강제 시작 확인 창과 기록에 쓴다.
	PrevPercent   int `json:"prevPercent"`
	PrevRemaining int `json:"prevRemaining"`
	PrevUpdating  int `json:"prevUpdating"`
	PrevOff       int `json:"prevOff"`
}

// percent는 단계 진행률(%)이다. 대상이 없으면 0이다.
func (p PhaseState) percent() int {
	if p.Total == 0 {
		return 0
	}
	return p.Done * 100 / p.Total
}

// phaseProgress는 단계 진행 한 줄이다. 강제 시작 기록과 손 작업 알림에 붙인다.
func phaseProgress(p PhaseState, updating int) string {
	return fmt.Sprintf("%d단계 %d%% · 남은 차량 %d대 · 받는 중 %d대 · 꺼진 차량 %d대", p.Index+1, p.percent(), p.Total-p.Done, updating, p.Off)
}

// Condition은 다음 단계 시작 조건 하나다.
type Condition struct {
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
	OK     bool   `json:"ok"`
}

// PauseInfo는 일시 중지 이유다.
type PauseInfo struct {
	Reason string    `json:"reason"`
	Auto   bool      `json:"auto"`
	At     time.Time `json:"at"`
}

// Watch는 자동 일시 중지 조건의 지금 값과 속도다.
type Watch struct {
	DiskPercent      float64 `json:"diskPercent"`
	Restarting       int     `json:"restarting"`
	FailurePercent   float64 `json:"failurePercent"`
	Reports          int64   `json:"reports"`
	PerMinute        float64 `json:"perMinute"`
	RemainingMinutes float64 `json:"remainingMinutes"`
	StallMinutes     float64 `json:"stallMinutes"`
}

// LogEntry는 실행 기록 한 줄이다.
type LogEntry struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// Sample은 진행 기록 한 점이다.
type Sample struct {
	At   time.Time `json:"at"`
	Done int       `json:"done"`
}

// Runner는 시나리오 하나를 실행한다. Tick을 주기적으로 부른다.
type Runner struct {
	deps Deps
	mu   sync.Mutex
	st   State
	// faults는 넣고 있는 시나리오 장애다(fault_runner.go).
	faults sync.WaitGroup
	// snapFails는 io 현황 읽기가 잇따라 실패한 횟수다. 실패가 이어질 때 틱마다 기록이 쌓이지 않게 센다.
	snapFails int
	// blindSince는 잇따른 실패 가운데 첫 읽기를 시작한 때다. 읽기가 되거나 blindLimit을 넘겨 알리면(checkBlind) 비운다.
	blindSince time.Time
	// logged는 지금까지 붙인 실행 기록 줄 수다. State.Log는 최근 200줄만 남아 길이로는 새 기록을 알 수 없어 따로 센다.
	logged int
}

// NewRunner는 저장해 둔 상태(없으면 빈 상태)로 실행기를 만든다.
func NewRunner(deps Deps, saved State) *Runner {
	return &Runner{deps: deps, st: saved}
}

// State는 지금 상태의 사본이다.
func (r *Runner) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.copyState()
}

func (r *Runner) copyState() State {
	s := r.st
	s.Phases = slices.Clone(s.Phases)
	s.Log = slices.Clone(s.Log)
	if s.Steady != nil {
		s.Steady = s.Steady.clone()
	}
	return s
}

func (r *Runner) logf(format string, a ...any) {
	e := LogEntry{At: r.deps.Now(), Text: fmt.Sprintf(format, a...)}
	r.st.Log = append(r.st.Log, e)
	r.logged++
	if r.deps.Log != nil {
		r.deps.Log(e)
	}
	if len(r.st.Log) > 200 {
		r.st.Log = r.st.Log[len(r.st.Log)-200:]
	}
}

func (r *Runner) publish() {
	s := r.copyState()
	if r.deps.Save != nil {
		_ = r.deps.Save(s)
	}
	if r.deps.Emit != nil {
		r.deps.Emit(EventState, s)
	}
}

// Start는 시나리오를 실행한다. 1단계(일정 부하면 첫 묶음) 캠페인을 바로 등록한다.
func (r *Runner) Start(ctx context.Context, file string, s Scenario) error {
	if p := s.Validate(); len(p) > 0 {
		return fmt.Errorf("시나리오 확인 필요: %s", p[0])
	}
	if s.HasFaults() && r.deps.Fault == nil {
		return errors.New("장애 넣기가 연결되지 않아 장애가 있는 시나리오를 실행하지 않습니다")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.st.Running {
		return errors.New("이미 실행 중인 시나리오가 있습니다. 먼저 중단해 주십시오")
	}
	if s.PhaseTimeoutMinutes == 0 {
		s.PhaseTimeoutMinutes = DefaultPhaseTimeoutMinutes
	}
	now := r.deps.Now()
	r.st = State{Running: true, File: file, Scenario: s, StartedAt: now}
	r.snapFails, r.blindSince = 0, time.Time{}
	r.logf("시나리오 시작 · %s", s.Title)
	var err error
	if s.Kind == KindSteady {
		err = r.startSteady(ctx, now)
	} else {
		for i, ph := range s.Phases {
			r.st.Phases = append(r.st.Phases, PhaseState{Index: i, Version: ph.Version, Status: PhaseWaiting, RemindersSent: make([]bool, len(ph.Reminders)), PinsSent: make([]bool, len(ph.Pins)), FaultsSent: make([]bool, len(ph.Faults))})
		}
		err = r.startPhase(ctx, 0)
	}
	if err != nil {
		r.st.Running = false
		r.st.Error = err.Error()
	}
	r.publish()
	return err
}

// startPhase는 i단계 캠페인을 차종마다 등록한다. 하나라도 실패하면 등록한 것을 INACTIVE로 되돌린다.
func (r *Runner) startPhase(ctx context.Context, i int) error {
	s := r.st.Scenario
	ph := s.Phases[i]
	client, err := r.deps.OTA()
	if err != nil {
		return err
	}
	now := r.deps.Now()
	startAt := now.Add(s.startDelay())
	var refs []CampaignRef
	rollback := func() {
		for _, c := range refs {
			_ = client.SetCampaignStatus(ctx, c.ID, ota.StatusInactive)
		}
	}
	for _, m := range s.Models {
		ref, err := registerCampaign(ctx, client, s, m, i+1, ph.Version, startAt)
		if err != nil {
			rollback()
			return err
		}
		refs = append(refs, ref)
	}
	p := &r.st.Phases[i]
	p.Status = PhaseRunning
	p.Campaigns = refs
	p.RegisteredAt = now
	p.StartAt = startAt
	p.LastProgressAt = startAt
	r.st.Samples = nil
	r.logf("%d단계 캠페인 %d개 등록 · %s 시작", i+1, len(refs), startAt.Local().Format("15:04"))
	return nil
}

// registerCampaign은 차종 m에 version 캠페인을 등록한다. 이름의 {단계}는 seq이고, 기간은 startAt부터 진행 시간이다.
func registerCampaign(ctx context.Context, client OTA, s Scenario, m ModelTarget, seq int, version string, startAt time.Time) (CampaignRef, error) {
	art, err := findArtifact(ctx, client, m.Model, version)
	if err != nil {
		return CampaignRef{}, err
	}
	name := s.CampaignName(seq, m.Model, version)
	id, err := client.RegisterCampaign(ctx, ota.NewCampaign{
		Name: name, ArtifactID: art.ArtifactID, TargetVersion: version,
		Target:  ota.Target{Model: m.Model, HWVersions: m.HWVersions, Regions: m.Regions, Factories: m.Factories},
		StartAt: startAt.UTC(), EndAt: startAt.Add(s.duration()).UTC(),
	})
	if err != nil {
		return CampaignRef{}, fmt.Errorf("%s 등록 실패: %w", name, err)
	}
	return CampaignRef{ID: id, Model: m.Model, Name: name}, nil
}

func findArtifact(ctx context.Context, c OTA, model, version string) (ota.Artifact, error) {
	arts, err := c.Artifacts(ctx, model)
	if err != nil {
		return ota.Artifact{}, fmt.Errorf("%s 펌웨어 목록: %w", model, err)
	}
	for _, a := range arts {
		if a.Model == model && a.Version == version && a.Status != "REVOKED" {
			return a, nil
		}
	}
	return ota.Artifact{}, fmt.Errorf("%s %s 펌웨어 없음", model, version)
}

// vehiclesOf는 시나리오 대상 차량이다.
func vehiclesOf(s Scenario, snap fleet.Snapshot) []fleet.VehicleStatus {
	match := func(list []string, v string) bool { return len(list) == 0 || slices.Contains(list, v) }
	var out []fleet.VehicleStatus
	for _, v := range snap.Vehicles {
		for _, m := range s.Models {
			if v.Model == m.Model && match(m.HWVersions, v.HWVersion) && match(m.Regions, v.Region) && match(m.Factories, v.Factory) {
				out = append(out, v)
				break
			}
		}
	}
	return out
}

// online은 켜져 있는(체크인할 수 있는) 차량이다. 꺼진 차량은 캠페인을 받지 못하고,
// 다시 켜지면 그때 활성 캠페인을 받으므로 진행률·다음 단계 조건에서 뺀다.
func online(vs []fleet.VehicleStatus) []fleet.VehicleStatus {
	var out []fleet.VehicleStatus
	for _, v := range vs {
		if v.Container == "running" || v.Container == "restarting" {
			out = append(out, v)
		}
	}
	return out
}

// CountUpdating은 펌웨어를 받거나 설치하는 중인 차량 수다. 켜진 차량만 넘긴다.
func CountUpdating(vs []fleet.VehicleStatus) int {
	n := 0
	for _, v := range vs {
		if v.Status == "DOWNLOADING" || v.Status == "INSTALLING" {
			n++
		}
	}
	return n
}

// progress는 차종마다 want(차종) 버전 이상인 차량 수를 센다. want가 빈 차종은 완료로 세지 않는다.
// vs는 켜진 차량만 넘긴다.
func progress(s Scenario, vs []fleet.VehicleStatus, want func(model string) string) (done, total int, by []ModelCount) {
	idx := map[string]int{}
	for _, m := range s.Models {
		idx[m.Model] = len(by)
		by = append(by, ModelCount{Model: m.Model})
	}
	for _, v := range vs {
		mc := &by[idx[v.Model]]
		mc.Total++
		total++
		if w := want(v.Model); w != "" && CompareVersions(v.CurrentVersion, w) >= 0 {
			mc.Done++
			done++
		}
	}
	return done, total, by
}

// Tick은 진행을 읽고, 손 작업 알림·자동 일시 중지·다음 단계 시작을 처리한다.
// io 현황은 실행기 잠금 밖에서 읽는다. io가 바쁘면 읽기에 몇 분이 걸려, 그동안 상태 읽기·일시 중지·중단이 막히지 않게 한다.
func (r *Runner) Tick(ctx context.Context) {
	r.mu.Lock()
	running, started := r.st.Running, r.st.StartedAt
	r.mu.Unlock()
	if !running {
		return
	}
	began := r.deps.Now()
	snap, err := r.deps.Snapshot(ctx)
	took := r.deps.Now().Sub(began)
	r.mu.Lock()
	defer r.mu.Unlock()
	// 읽는 사이 중단·완료됐거나 다른 실행이 시작됐으면 읽은 현황을 버린다.
	if !r.st.Running || !r.st.StartedAt.Equal(started) {
		return
	}
	defer r.publish()
	if err != nil {
		r.st.Error = "io 현황 읽기 실패: " + err.Error()
		r.snapFails++
		if r.snapFails == 1 {
			r.blindSince = began
		}
		if r.snapFails == 1 || took > slowSnapshot {
			r.logf("io 현황 읽기 실패 · %s 걸림 · %s", dur(took), err)
		}
		// 묶음 시작·장애는 io 현황과 관계없이 정한 때에 한다. 읽기 실패가 이어지면 늦거나 건너뛰게 되기 때문이다.
		// 읽기가 틱 제한 시간을 다 썼으면 등록·핀이 바로 실패하고 핀은 다시 찍지 않으므로 TickSchedule에 맡긴다.
		if ctx.Err() == nil {
			r.schedule(ctx, r.deps.Now())
		}
		return
	}
	switch {
	case r.snapFails > 0:
		r.logf("io 현황 읽기 다시 됨 · %d번 실패 뒤 · %s 걸림", r.snapFails, dur(took))
	case took > slowSnapshot:
		r.logf("io 현황 읽기 %s 걸림", dur(took))
	}
	r.snapFails, r.blindSince = 0, time.Time{}
	r.st.Error = ""
	now := r.deps.Now()
	if r.st.Steady != nil {
		r.tickSteady(ctx, snap, now)
	} else {
		r.tickPhases(ctx, snap, now)
	}
	r.injectFaults(ctx, now)
}

// TickSchedule은 io 현황을 읽지 않고 시각만으로 정해지는 일(schedule)을 한다. io가 바빠 Tick이 틱 주기보다
// 오래 걸려도 캠페인 시작·장애가 정한 때에 일어나게 Tick과 따로 주기적으로 부른다(Run).
// 실행 기록이 붙었을 때만(무언가 했을 때만) 상태를 알린다.
func (r *Runner) TickSchedule(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.st.Running {
		return
	}
	before := r.logged
	r.schedule(ctx, r.deps.Now())
	if r.logged != before {
		r.publish()
	}
}

// schedule은 시각만으로 정해지는 일이다: 현황을 오래 못 읽었을 때 알리기(checkBlind), 일정 부하의 구간·구간 핀·
// 다음 묶음 시작(advanceSteady)과 시나리오 장애. 단계별 배포의 다음 단계 시작은 앞 단계 진행에 달려 있어
// Tick에서만 한다. r.mu를 잡고 부른다.
func (r *Runner) schedule(ctx context.Context, now time.Time) {
	r.checkBlind(ctx, now)
	if r.st.Steady != nil {
		r.advanceSteady(ctx, now, false)
	}
	r.injectFaults(ctx, now)
}

// checkBlind는 io 현황 읽기가 blindLimit 넘게 실패하고 있으면 한 번 실행 기록·알림에 남긴다. 자동 일시 중지는
// 새로 읽은 현황으로만 판단하므로 그동안 멈추지 못한다. 자동 일시 중지 기준을 정한 시나리오면 일시 중지한다.
// 읽기가 틱 제한 시간을 다 써 끊긴 틱에서도 캠페인을 멈출 수 있게, Tick이 아닌 TickSchedule 쪽(schedule)에서 본다.
// r.mu를 잡고 부른다.
func (r *Runner) checkBlind(ctx context.Context, now time.Time) {
	if r.blindSince.IsZero() || now.Sub(r.blindSince) < blindLimit {
		return
	}
	text := fmt.Sprintf("io 현황을 %s 동안 못 읽음 · 자동 일시 중지를 판단하지 못함", dur(now.Sub(r.blindSince)))
	// 한 번만 알린다. 실패가 이어지는 동안(snapFails > 1) Tick은 blindSince를 다시 채우지 않는다.
	r.blindSince = time.Time{}
	// 멈출 캠페인이 없으면(다음 단계 확인을 기다리는 중 등) 알리기만 한다. 일시 중지로 두면 읽기가 돌아와도
	// 다음 단계·묶음이 시작되지 않는다.
	if !r.st.Paused && r.st.Scenario.AutoPause.enabled() && len(r.liveCampaigns()) > 0 {
		if err := r.pauseAuto(ctx, text, now); err != nil {
			text += " · 자동 일시 중지 실패: " + err.Error()
		} else {
			text = "자동 일시 중지 · " + text
		}
	}
	r.logf("%s", text)
	if r.deps.Alert != nil {
		r.deps.Alert(text)
	}
}

// tickPhases는 단계별 배포의 진행을 세고, 손 작업 알림·핀·자동 일시 중지·다음 단계 시작을 처리한다. r.mu를 잡고 부른다.
func (r *Runner) tickPhases(ctx context.Context, snap fleet.Snapshot, now time.Time) {
	s := r.st.Scenario
	vs := vehiclesOf(s, snap)
	on := online(vs)
	off := len(vs) - len(on)
	updating := CountUpdating(on)
	timeout := time.Duration(s.PhaseTimeoutMinutes) * time.Minute

	cur := -1
	for i := range r.st.Phases {
		p := &r.st.Phases[i]
		p.Done, p.Total, p.ByModel = progress(s, on, func(string) string { return p.Version })
		if p.Status == PhaseRunning {
			cur = i
			if p.Done > p.LastProgress {
				p.LastProgress, p.LastProgressAt = p.Done, now
			}
			if p.Off != off {
				r.logf("%d단계 꺼진 차량 %d대 · 진행률에서 뺌", i+1, off)
			}
			p.Off = off
			if p.Total > 0 && p.Done >= p.Total {
				p.Status, p.DoneAt = PhaseDone, now
				r.logf("%d단계 완료 · 켜진 차량 %d대 · 꺼진 차량 %d대 · %s", i+1, p.Total, off, dur(now.Sub(p.StartAt)))
			} else if timeout > 0 && !r.st.Paused && !now.Before(p.StartAt.Add(timeout)) {
				r.endTimedOut(ctx, i, now, updating)
			}
		}
	}
	r.fetchStats(ctx)
	r.remind(now, updating)
	r.pinPhases(ctx, now)
	r.watch(snap, vs, now, cur)
	if !r.st.Paused {
		r.autoPause(ctx, now, cur >= 0)
	}
	r.planNext(ctx, updating)

	if all := r.st.Phases; len(all) > 0 && all[len(all)-1].Status == PhaseDone {
		r.st.Running, r.st.Finished, r.st.Next = false, true, nil
		r.logf("시나리오 완료 · %s", dur(now.Sub(r.st.StartedAt)))
	}
}

// endTimedOut은 제한 시간이 지나도 끝나지 않은 i단계를 끝낸다. 캠페인은 그대로 두고(남은 차량은
// 다음 체크인에 가장 높은 활성 목표 버전을 받는다), 실행 기록과 핀에 '제한 시간'으로 남긴다.
func (r *Runner) endTimedOut(ctx context.Context, i int, now time.Time, updating int) {
	p := &r.st.Phases[i]
	p.Status, p.DoneAt, p.TimedOut = PhaseDone, now, true
	r.logf("%d단계 제한 시간 %d분 지나 끝냄 · %s", i+1, r.st.Scenario.PhaseTimeoutMinutes, phaseProgress(*p, updating))
	if r.deps.Pin == nil {
		return
	}
	text := PhasePinText(i, p.Version, "제한 시간")
	if err := r.deps.Pin(ctx, "POINT", text, now); err != nil {
		r.logf("%d단계 핀 실패 · %s", i+1, err)
	}
}

// fetchStats는 진행 중 단계 캠페인의 성공·실패 보고 수를 서버에서 읽는다. 실패해도 다음 틱에 다시 읽는다.
func (r *Runner) fetchStats(ctx context.Context) {
	client, err := r.deps.OTA()
	if err != nil {
		return
	}
	for i := range r.st.Phases {
		p := &r.st.Phases[i]
		if p.Status != PhaseRunning {
			continue
		}
		var ok, bad int64
		for _, c := range p.Campaigns {
			st, err := client.CampaignStats(ctx, c.ID)
			if err != nil {
				return
			}
			ok += st.Succeeded
			bad += st.Failed
		}
		p.Succeeded, p.Failed = ok, bad
	}
}

// pinPhases는 때가 된 단계 핀을 Grafana에 남긴다. 핀 시각은 정한 때(시작+N분, 완료 시각)이고,
// 실패해도 다시 찍지 않고 기록에 남긴다(같은 핀이 여러 번 생기지 않게).
func (r *Runner) pinPhases(ctx context.Context, now time.Time) {
	if r.deps.Pin == nil {
		return
	}
	for i := range r.st.Phases {
		p := &r.st.Phases[i]
		if p.StartAt.IsZero() {
			continue
		}
		for j, pin := range r.st.Scenario.Phases[i].Pins {
			if j >= len(p.PinsSent) || p.PinsSent[j] {
				continue
			}
			at := p.StartAt.Add(time.Duration(pin.AfterMinutes) * time.Minute)
			if pin.At == PinAtDone {
				if p.DoneAt.IsZero() {
					continue
				}
				at = p.DoneAt
			}
			if now.Before(at) {
				continue
			}
			p.PinsSent[j] = true
			text := PhasePinText(i, p.Version, pin.Text)
			if err := r.deps.Pin(ctx, pin.Category, text, at); err != nil {
				r.logf("%d단계 핀 실패 · %s", i+1, err)
				continue
			}
			r.logf("%d단계 핀 · [%s] %s", i+1, pin.Category, text)
		}
	}
}

// PhasePinText는 핀 글이다. Grafana에서 어느 단계의 핀인지 알 수 있게 단계·버전을 붙인다.
func PhasePinText(i int, version, text string) string {
	head := fmt.Sprintf("%d단계 %s", i+1, version)
	if t := strings.TrimSpace(text); t != "" {
		return head + " · " + t
	}
	return head
}

// remind는 때가 된 손 작업 알림을 띄운다. '앞 단계 완료 뒤' 알림은 앞 단계가 끝날 때까지 미루고,
// 시간만 정한 알림이 앞 단계가 끝나기 전에 뜨면 앞 단계 진행률을 함께 보인다.
func (r *Runner) remind(now time.Time, updating int) {
	for i := range r.st.Phases {
		p := &r.st.Phases[i]
		if p.StartAt.IsZero() {
			continue
		}
		prevOpen := i > 0 && r.st.Phases[i-1].Status != PhaseDone
		for j, rem := range r.st.Scenario.Phases[i].Reminders {
			if j >= len(p.RemindersSent) || p.RemindersSent[j] || now.Before(p.StartAt.Add(time.Duration(rem.AfterMinutes)*time.Minute)) {
				continue
			}
			if rem.When == RemindAfterPrevDone && prevOpen {
				continue
			}
			p.RemindersSent[j] = true
			text, prog := rem.Text, ""
			if prevOpen {
				prog = "앞 단계 끝나지 않음 · " + phaseProgress(r.st.Phases[i-1], updating)
				text += " (" + prog + ")"
			}
			r.logf("%d단계 손 작업 알림 · %s", i+1, text)
			if r.deps.Emit != nil {
				r.deps.Emit(EventReminder, map[string]any{"phase": i + 1, "text": rem.Text, "progress": prog})
			}
		}
	}
}

func (r *Runner) watch(snap fleet.Snapshot, vs []fleet.VehicleStatus, now time.Time, cur int) {
	w := Watch{RemainingMinutes: -1}
	if h := snap.Host; h.DiskTotalBytes > 0 {
		w.DiskPercent = float64(h.DiskUsedBytes) * 100 / float64(h.DiskTotalBytes)
	}
	for _, v := range vs {
		if v.Container == "restarting" {
			w.Restarting++
		}
	}
	if cur >= 0 {
		p := r.st.Phases[cur]
		w.Reports = p.Succeeded + p.Failed
		if w.Reports > 0 {
			w.FailurePercent = float64(p.Failed) * 100 / float64(w.Reports)
		}
		r.st.Samples = append(r.st.Samples, Sample{At: now, Done: p.Done})
		for len(r.st.Samples) > 1 && now.Sub(r.st.Samples[0].At) > rateWindow {
			r.st.Samples = r.st.Samples[1:]
		}
		if first := r.st.Samples[0]; now.Sub(first.At) >= 30*time.Second {
			w.PerMinute = float64(p.Done-first.Done) / now.Sub(first.At).Minutes()
		}
		if w.PerMinute > 0 {
			w.RemainingMinutes = float64(p.Total-p.Done) / w.PerMinute
		}
		if now.After(p.LastProgressAt) {
			w.StallMinutes = now.Sub(p.LastProgressAt).Minutes()
		}
	}
	r.st.Watch = w
}

// autoPause는 기준을 넘으면 캠페인을 일시 중지한다. active는 진행 중인 캠페인이 있는지다.
func (r *Runner) autoPause(ctx context.Context, now time.Time, active bool) {
	if !active {
		return
	}
	a, w := r.st.Scenario.AutoPause, r.st.Watch
	reason := ""
	switch {
	case a.DiskPercent > 0 && w.DiskPercent >= float64(a.DiskPercent):
		reason = fmt.Sprintf("io 디스크 %.0f%% (기준 %d%%)", w.DiskPercent, a.DiskPercent)
	case a.StallMinutes > 0 && w.StallMinutes >= float64(a.StallMinutes):
		reason = fmt.Sprintf("%d분 동안 진행 없음", a.StallMinutes)
	case a.RestartingVehicles > 0 && w.Restarting > a.RestartingVehicles:
		reason = fmt.Sprintf("재시작 중 차량 %d대 (기준 %d대)", w.Restarting, a.RestartingVehicles)
	case a.FailurePercent > 0 && w.Reports >= minReports && w.FailurePercent > float64(a.FailurePercent):
		reason = fmt.Sprintf("업데이트 실패 %.1f%% (기준 %d%%)", w.FailurePercent, a.FailurePercent)
	}
	if reason == "" {
		return
	}
	if r.pauseAuto(ctx, reason, now) == nil {
		r.logf("자동 일시 중지 · %s", reason)
	}
}

// pauseAuto는 reason으로 캠페인을 자동 일시 중지한다. 실패하면 상태 오류에 남기고 돌려준다. 기록은 부르는 쪽이 남긴다.
func (r *Runner) pauseAuto(ctx context.Context, reason string, now time.Time) error {
	if err := r.setRunning(ctx, ota.StatusPaused); err != nil {
		r.st.Error = "자동 일시 중지 실패: " + err.Error()
		return err
	}
	r.st.Paused = true
	r.st.Pause = &PauseInfo{Reason: reason, Auto: true, At: now}
	return nil
}

// setRunning은 진행 중 단계와 제한 시간으로 끝낸 단계의 캠페인을 모두 status로 바꾼다.
// 제한 시간으로 끝낸 단계의 캠페인은 남은 차량에 계속 배포되므로 일시 중지·중단에 함께 묶는다.
// 일정 부하는 시작한 캠페인 가운데 진행 시간(EndAt)이 지나지 않은 것을 바꾼다.
func (r *Runner) setRunning(ctx context.Context, status string) error {
	client, err := r.deps.OTA()
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range r.liveCampaigns() {
		if err := client.SetCampaignStatus(ctx, c.ID, status); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.Name, err))
		}
	}
	return errors.Join(errs...)
}

// liveCampaigns는 setRunning이 상태를 바꾸는 캠페인이다: 진행 중 단계와 제한 시간으로 끝낸 단계의 캠페인,
// 일정 부하는 진행 시간(EndAt)이 지나지 않은 캠페인. 진행 시간이 지난 캠페인은 서버에서 끝났으므로 뺀다.
func (r *Runner) liveCampaigns() []CampaignRef {
	var refs []CampaignRef
	for _, p := range r.st.Phases {
		if p.Status == PhaseRunning || p.TimedOut {
			refs = append(refs, p.Campaigns...)
		}
	}
	if st := r.st.Steady; st != nil {
		now := r.deps.Now()
		for _, c := range st.Campaigns {
			if now.Before(c.EndAt) {
				refs = append(refs, c.CampaignRef)
			}
		}
	}
	return refs
}

// planNext는 다음 단계 조건을 계산하고, 다 맞고 사람 확인이 필요 없으면 시작한다.
func (r *Runner) planNext(ctx context.Context, updating int) {
	next := -1
	for i, p := range r.st.Phases {
		if p.Status == PhaseWaiting {
			next = i
			break
		}
	}
	if next < 0 {
		r.st.Next = nil
		return
	}
	info := r.conditions(ctx, next, updating)
	r.st.Next = &info
	if info.Ready && !info.NeedsConfirm && !r.st.Paused {
		if err := r.startPhase(ctx, next); err != nil {
			r.st.Error = err.Error()
			r.logf("%d단계 시작 실패 · %s", next+1, err)
		}
	}
}

// conditions는 다음 단계 시작 조건이다. updating은 켜진 대상 차량 가운데 받는 중인 차량 수다.
func (r *Runner) conditions(ctx context.Context, next int, updating int) NextInfo {
	s := r.st.Scenario
	rule := s.Phases[next].Start
	prev := r.st.Phases[next-1]
	pct := prev.percent()
	info := NextInfo{
		Index: next, NeedsConfirm: rule.Confirm,
		PrevPercent: pct, PrevRemaining: prev.Total - prev.Done, PrevUpdating: updating, PrevOff: prev.Off,
	}
	if rule.Mode == StartOverlap {
		info.Conditions = append(info.Conditions, Condition{
			Label: fmt.Sprintf("%d단계 %d%% 진행", next, rule.OverlapPercent), Detail: fmt.Sprintf("지금 %d%% · %d / %d대", pct, prev.Done, prev.Total),
			OK: prev.Status != PhaseWaiting && prev.Total > 0 && pct >= rule.OverlapPercent,
		})
	} else {
		info.Conditions = append(info.Conditions, Condition{
			Label: fmt.Sprintf("%d단계 완료", next), Detail: fmt.Sprintf("%d / %d대", prev.Done, prev.Total), OK: prev.Status == PhaseDone,
		})
	}
	// 앞 단계 실패·받는 중 차량은 목표 버전이 아니어서 위 진행률만으로는 보이지 않는다.
	// 받는 중인 차량이 남아 있으면 부하가 겹쳐 단계 결과를 나눠 볼 수 없으므로 기다린다.
	upLabel := "받는 중인 차량 없음"
	if rule.MaxUpdating > 0 {
		upLabel = fmt.Sprintf("받는 중인 차량 %d대 이하", rule.MaxUpdating)
	}
	info.Conditions = append(info.Conditions, Condition{Label: upLabel, Detail: fmt.Sprintf("지금 %d대 (다운로드·설치 중)", updating), OK: updating <= rule.MaxUpdating})
	w := r.st.Watch
	info.Conditions = append(info.Conditions, Condition{Label: "재시작 중인 차량 없음", Detail: fmt.Sprintf("지금 %d대", w.Restarting), OK: w.Restarting == 0})
	if lim := s.AutoPause.DiskPercent; lim > 0 {
		info.Conditions = append(info.Conditions, Condition{Label: "io 디스크 여유 있음", Detail: fmt.Sprintf("%.0f%% 사용 (기준 %d%%)", w.DiskPercent, lim), OK: w.DiskPercent < float64(lim)})
	}
	info.Conditions = append(info.Conditions, r.otherCampaigns(ctx))
	info.Ready = true
	for _, c := range info.Conditions {
		info.Ready = info.Ready && c.OK
	}
	return info
}

// otherCampaigns는 시나리오 차종에 이 실행기가 만들지 않은 활성 캠페인이 있는지 본다.
func (r *Runner) otherCampaigns(ctx context.Context) Condition {
	c := Condition{Label: "다른 캠페인 없음"}
	client, err := r.deps.OTA()
	if err != nil {
		c.Detail = err.Error()
		return c
	}
	list, err := client.Campaigns(ctx, ota.StatusActive)
	if err != nil {
		c.Detail = "캠페인 목록 읽기 실패"
		return c
	}
	ours := map[int64]bool{}
	for _, p := range r.st.Phases {
		for _, x := range p.Campaigns {
			ours[x.ID] = true
		}
	}
	models := map[string]bool{}
	for _, m := range r.st.Scenario.Models {
		models[m.Model] = true
	}
	var names []string
	for _, x := range list {
		if models[x.Model] && !ours[x.CampaignID] {
			names = append(names, x.Name)
		}
	}
	sort.Strings(names)
	c.OK = len(names) == 0
	if !c.OK {
		c.Detail = fmt.Sprintf("%d개 활성 · %s", len(names), names[0])
	}
	return c
}

// StartNext는 사람이 다음 단계를 시작한다. force면 조건이 덜 맞아도 시작한다.
func (r *Runner) StartNext(ctx context.Context, force bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.st.Running {
		return ErrNotRunning
	}
	if r.st.Paused {
		return errors.New("일시 중지 중입니다. 먼저 다시 시작해 주십시오")
	}
	n := r.st.Next
	if n == nil {
		return errors.New("시작할 다음 단계가 없습니다")
	}
	if !n.Ready && !force {
		return errors.New("다음 단계 조건이 아직 맞지 않습니다")
	}
	err := r.startPhase(ctx, n.Index)
	if err == nil && !n.Ready {
		r.logf("%d단계를 조건 무시하고 강제 시작 · %s", n.Index+1, phaseProgress(r.st.Phases[n.Index-1], n.PrevUpdating))
	}
	if err == nil {
		r.st.Next = nil
	}
	r.publish()
	return err
}

// Pause는 진행 중 단계 캠페인을 일시 중지한다.
func (r *Runner) Pause(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.st.Running {
		return ErrNotRunning
	}
	err := r.setRunning(ctx, ota.StatusPaused)
	if err == nil {
		r.st.Paused = true
		r.st.Pause = &PauseInfo{Reason: "직접 일시 중지", At: r.deps.Now()}
		r.logf("일시 중지")
	}
	r.publish()
	return err
}

// Resume은 일시 중지한 캠페인을 다시 진행한다. 진행 없음 기준은 지금부터 다시 센다.
func (r *Runner) Resume(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.st.Running {
		return ErrNotRunning
	}
	err := r.setRunning(ctx, ota.StatusActive)
	if err == nil {
		now := r.deps.Now()
		r.st.Paused, r.st.Pause = false, nil
		for i := range r.st.Phases {
			if r.st.Phases[i].Status == PhaseRunning {
				r.st.Phases[i].LastProgressAt = now
			}
		}
		r.st.Samples = nil
		r.logf("다시 시작")
	}
	r.publish()
	return err
}

// Stop은 시나리오를 끝낸다. 진행 중 단계 캠페인은 INACTIVE로 바꾼다(되돌릴 수 없음).
func (r *Runner) Stop(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.st.Running {
		return ErrNotRunning
	}
	err := r.setRunning(ctx, ota.StatusInactive)
	r.st.Running, r.st.Next = false, nil
	r.logf("중단")
	r.publish()
	return err
}

func dur(d time.Duration) string {
	d = d.Round(time.Second)
	h, m, s := int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60
	switch {
	case h > 0:
		return fmt.Sprintf("%d시간 %d분", h, m)
	case m > 0:
		return fmt.Sprintf("%d분 %d초", m, s)
	}
	return fmt.Sprintf("%d초", s)
}
