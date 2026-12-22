package runserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/firmware"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// 자동 회차는 사람 없이 한 회차를 돈다. 떠 있는 차량의 차종·대수·지금 버전을 읽어 다음 버전 펌웨어를
// 만들고 서명·등록한 뒤 시나리오 실행기가 캠페인을 만든다. 회차가 끝나면 round_cleanup.go의 순서로
// 서버에 만든 것을 모두 지우고 차량을 시작 버전으로 되돌린다. 정리가 끝나기 전에는 다음 회차를 시작하지 않는다.

// 회차 폴더(Rounds.Dir) 안의 파일 이름이다.
const (
	// pendingFile은 정리가 끝나지 않은 회차의 RUN_ID다. 있으면 다른 회차를 시작하지 않는다.
	pendingFile = "pending"
	roundFile   = "round.json"
	firmwareDir = "firmware"
)

// AutoRound는 자동 회차 작업 설정이다(ScenarioJob.Auto). 시나리오의 기준 버전·단계(일정 부하는 버전 목록)
// 버전은 쓰지 않고, 차량의 지금 버전에서 이어지는 버전으로 바꾼다.
type AutoRound struct {
	// SizeMB는 만들 펌웨어 파일 하나의 크기다.
	SizeMB int `json:"sizeMb"`
}

// Round는 자동 회차 하나의 기록이다. 정리는 이 기록에 있는 것만 지운다.
type Round struct {
	RunID string `json:"runId"`
	// BaseVersion은 시작할 때 대상 차량의 가장 높은 버전이다. Versions는 그 뒤로 만든 버전이다.
	BaseVersion string       `json:"baseVersion"`
	Versions    []string     `json:"versions"`
	Models      []RoundModel `json:"models"`
	// VehicleIDs는 시작할 때 켜져 있던 대상 차량이다. 정리할 때 되돌리거나 서버 기록을 지운다.
	VehicleIDs []string `json:"vehicleIds"`
	// Firmware는 이 회차가 등록한 펌웨어다.
	Firmware []Registration `json:"firmware,omitempty"`
	// EdgeMark는 정리가 펌웨어를 지우기 전에 받은 Edge 퍼지 목록 위치다. 정리 도중 서버가 꺼져 다시 정리할 때
	// 앞서 지운 펌웨어의 퍼지도 이 위치 뒤에서 확인한다.
	EdgeMark *int64 `json:"edgeMark,omitempty"`
}

// RoundModel은 차종 하나의 켜진 대수와 지금 버전(겹치지 않게, 낮은 것부터)이다.
type RoundModel struct {
	Model    string   `json:"model"`
	Vehicles int      `json:"vehicles"`
	Versions []string `json:"versions"`
}

// RunID는 작업의 RUN_ID(<넣은 UTC 시각>-job<번호>)다. k6 RUN_ID처럼 시각이 앞에 온다.
// 서버가 다시 떠도 같은 값이 나오게 넣은 시각으로 만든다.
func RunID(j runqueue.Job) string {
	return j.CreatedAt.UTC().Format("20060102T1504Z") + "-job" + strconv.FormatInt(j.ID, 10)
}

// PlanRound는 s의 대상 차종 가운데 켜진 차량으로 회차를 정한다. 다음 버전은 가장 높은 지금 버전의
// 패치 자리를 하나씩 올려 시나리오가 쓰는 버전 수만큼 만든다.
func PlanRound(runID string, s scenario.Scenario, snap fleet.Snapshot) (Round, error) {
	r := Round{RunID: runID}
	byModel := map[string]*RoundModel{}
	for _, m := range s.Models {
		byModel[m.Model] = &RoundModel{Model: m.Model}
	}
	for _, v := range snap.Vehicles {
		m := byModel[v.Model]
		if m == nil || v.Container != "running" {
			continue
		}
		if _, ok := PatchUp(v.CurrentVersion, 0); !ok {
			return Round{}, fmt.Errorf("차량 %s의 지금 버전 %q를 읽지 못했습니다", v.ID, v.CurrentVersion)
		}
		m.Vehicles++
		if !slices.Contains(m.Versions, v.CurrentVersion) {
			m.Versions = append(m.Versions, v.CurrentVersion)
		}
		r.VehicleIDs = append(r.VehicleIDs, v.ID)
		if r.BaseVersion == "" || scenario.CompareVersions(v.CurrentVersion, r.BaseVersion) > 0 {
			r.BaseVersion = v.CurrentVersion
		}
	}
	for _, m := range s.Models {
		rm := byModel[m.Model]
		if rm.Vehicles == 0 {
			return Round{}, fmt.Errorf("차종 %s의 켜진 차량이 없습니다", m.Model)
		}
		slices.SortFunc(rm.Versions, scenario.CompareVersions)
		r.Models = append(r.Models, *rm)
	}
	n := len(s.TargetVersions())
	if n == 0 {
		return Round{}, errors.New("시나리오에 버전 단계가 없습니다")
	}
	for i := 1; i <= n; i++ {
		v, _ := PatchUp(r.BaseVersion, i)
		r.Versions = append(r.Versions, v)
	}
	return r, nil
}

// PatchUp은 x.y.z의 z에 n을 더한다. 형식이 아니면 거짓이다.
func PatchUp(v string, n int) (string, bool) {
	p := strings.Split(v, ".")
	if len(p) != 3 {
		return "", false
	}
	nums := make([]int, 3)
	for i, s := range p {
		x, err := strconv.Atoi(s)
		if err != nil || x < 0 {
			return "", false
		}
		nums[i] = x
	}
	return fmt.Sprintf("%d.%d.%d", nums[0], nums[1], nums[2]+n), true
}

// Apply는 s의 기준 버전·단계 버전을 회차 버전으로 바꾸고, 캠페인 이름 끝에 RUN_ID를 붙인다.
// 캠페인 대시보드가 P<단계>- 접두어로 단계를 묶으므로 RUN_ID는 뒤에 붙인다.
func (r Round) Apply(s scenario.Scenario) scenario.Scenario {
	s.BaseVersion = r.BaseVersion
	if s.Kind == scenario.KindSteady {
		s.Steady.Versions = slices.Clone(r.Versions)
	} else {
		s.Phases = slices.Clone(s.Phases)
		for i := range s.Phases {
			s.Phases[i].Version = r.Versions[i]
		}
	}
	pat := s.NamePattern
	if pat == "" {
		pat = scenario.DefaultNamePattern
	}
	s.NamePattern = pat + "-" + r.RunID
	return s
}

// ArtifactIDs는 이 회차가 등록한 펌웨어 번호다.
func (r Round) ArtifactIDs() []int64 {
	var out []int64
	for _, f := range r.Firmware {
		if f.State == FirmwareRegistered {
			out = append(out, f.ArtifactID)
		}
	}
	return out
}

// RoundOTA는 자동 회차가 부르는 OTA 관리 API다. ota.Client가 채운다.
type RoundOTA interface {
	ArtifactAdmin
	ArtifactDeleter
	CampaignAdmin
	VehicleDeleter
}

// RoundFleet은 자동 회차가 읽고 되돌리는 io 차량이다. *fleet.Manager가 채운다.
type RoundFleet interface {
	Status(ctx context.Context) (fleet.Snapshot, error)
	ResetState(ctx context.Context, ids []string, onChunk func(done, total int)) (fleet.StateResetResult, error)
}

// ErrRoundPending은 앞 회차 정리가 끝나지 않아 새 회차를 시작하지 않을 때다.
var ErrRoundPending = errors.New("앞 회차 정리가 끝나지 않았습니다")

// Rounds는 자동 회차의 준비(Prepare)와 정리(Finish)다.
type Rounds struct {
	// Dir은 회차 기록과 펌웨어를 두는 폴더다. 회차마다 <Dir>/<RUN_ID>/를 쓴다.
	Dir    string
	Signer Signer
	OTA    RoundOTA
	Fleet  RoundFleet
	// Edge는 펌웨어를 지운 뒤 Edge 캐시가 지워졌는지 확인한다. nil이면 회차를 시작하지 않는다.
	Edge EdgeCache
	// Settle은 캠페인을 끈 뒤 휴지·잔잔함을 확인한다(#105). nil이면 건너뛴다.
	Settle func(ctx context.Context, r Round) error
	// VersionWait는 준비할 때 켜진 차량이 지금 버전을 남기기를 기다리는 시간이다. 0이면 2분이다.
	// VersionEvery는 그 사이 현황을 다시 읽는 주기다. 0이면 5초다.
	VersionWait, VersionEvery time.Duration

	// firmwareMu는 회차 밖 펌웨어 만들기(MakeFirmware)가 도는 동안 잡힌다. Prepare는 정리 대기 표시를
	// 남길 때 잡아, 만들기가 끝난 뒤에야 회차 펌웨어를 등록한다.
	firmwareMu sync.Mutex
}

// Ready면 자동 회차에 필요한 서명·Edge 확인·OTA 클라이언트가 모두 있다.
func (rs *Rounds) Ready() bool { return rs.Signer != nil && rs.Edge != nil && rs.OTA != nil }

func (rs *Rounds) roundDir(runID string) string { return filepath.Join(rs.Dir, runID) }

func (rs *Rounds) pendingPath() string { return filepath.Join(rs.Dir, pendingFile) }

// clearPending은 정리 대기 표시를 지운다. 없으면 넘어간다.
func (rs *Rounds) clearPending() error {
	if err := os.Remove(rs.pendingPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("정리 대기 표시 지우기: %w", err)
	}
	return nil
}

// pending은 정리가 끝나지 않은 회차의 RUN_ID다. 없으면 빈 문자열이다.
func (rs *Rounds) pending() (string, error) {
	b, err := os.ReadFile(rs.pendingPath())
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(b)), err
}

func (rs *Rounds) save(r Round) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(rs.roundDir(r.RunID), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(rs.roundDir(r.RunID), roundFile), b, 0o644)
}

// Load는 Prepare가 남긴 회차 기록을 읽는다. 서버가 다시 떠 작업을 이어 갈 때 쓴다.
func (rs *Rounds) Load(runID string) (Round, error) {
	var r Round
	b, err := os.ReadFile(filepath.Join(rs.roundDir(runID), roundFile))
	if err != nil {
		return r, fmt.Errorf("회차 %s 기록 읽기: %w", runID, err)
	}
	return r, json.Unmarshal(b, &r)
}

// Prepare는 회차를 정하고 펌웨어를 만들어 서명·등록한 뒤, 회차 버전과 RUN_ID를 넣은 시나리오를 돌려준다.
// 앞 회차 정리가 끝나지 않았으면 ErrRoundPending이다. 등록이 하나라도 안 되면 이 회차가 등록한 펌웨어를
// 지우고 실패한다. 지우지 못하면 정리 대기로 남아 다음 회차를 막는다.
func (rs *Rounds) Prepare(ctx context.Context, runID string, s scenario.Scenario, auto AutoRound, logf func(string, ...any)) (scenario.Scenario, Round, error) {
	if !rs.Ready() {
		return s, Round{}, errors.New("자동 회차에 필요한 Vault AppRole, Edge 토큰, OTA 관리자 토큰 가운데 설정되지 않은 것이 있습니다")
	}
	p, err := rs.pending()
	if err != nil {
		return s, Round{}, fmt.Errorf("정리 대기 표시 읽기: %w", err)
	}
	if p != "" {
		return s, Round{}, fmt.Errorf("%w(%s): 서버에 남은 캠페인·펌웨어를 확인하고 %s를 지운 뒤 다시 넣어 주십시오", ErrRoundPending, p, rs.pendingPath())
	}
	snap, err := rs.versionsReported(ctx, s)
	if err != nil {
		return s, Round{}, err
	}
	r, err := PlanRound(runID, s, snap)
	if err != nil {
		return s, Round{}, err
	}
	dir := rs.roundDir(runID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return s, Round{}, err
	}
	// 서버에 무언가 만들기 전에 표시해 두어, 도중에 꺼져도 다음 회차가 남은 것 위에서 시작하지 않게 한다.
	// 회차 밖 펌웨어 만들기(MakeFirmware)가 돌고 있으면 끝나기를 기다린 뒤 표시한다. 표시한 뒤에는
	// MakeFirmware가 거절하므로 회차 펌웨어 등록과 겹치지 않는다.
	rs.firmwareMu.Lock()
	err = os.WriteFile(rs.pendingPath(), []byte(runID+"\n"), 0o644)
	rs.firmwareMu.Unlock()
	if err != nil {
		return s, Round{}, err
	}
	for _, m := range r.Models {
		logf("회차 %s · %s %d대 (지금 %s)", runID, m.Model, m.Vehicles, strings.Join(m.Versions, ", "))
	}
	logf("회차 버전 %s → %s", r.BaseVersion, strings.Join(r.Versions, ", "))

	req := firmware.Request{Versions: r.Versions, SizeMB: auto.SizeMB, Dir: filepath.Join(dir, firmwareDir)}
	for _, m := range r.Models {
		req.Models = append(req.Models, m.Model)
	}
	files, err := GenerateFirmware(ctx, req, rs.Signer, nil)
	if err != nil {
		return s, r, rs.abandon(ctx, r, fmt.Errorf("펌웨어 만들기·서명: %w", err), logf)
	}
	r.Firmware, err = RegisterFirmware(ctx, rs.OTA, files, nil)
	if err == nil {
		err = registrationProblem(r.Firmware)
	}
	if err != nil {
		return s, r, rs.abandon(ctx, r, fmt.Errorf("펌웨어 등록: %w", err), logf)
	}
	if err := rs.save(r); err != nil {
		return s, r, rs.abandon(ctx, r, fmt.Errorf("회차 기록 저장: %w", err), logf)
	}
	_ = os.RemoveAll(req.Dir) // 서버에 올렸으니 io 디스크를 비운다
	logf("펌웨어 %d개 서명·등록", len(r.Firmware))
	return r.Apply(s), r, nil
}

// versionsReported는 대상 차종의 켜진 차량이 모두 지금 버전을 남길 때까지 io 현황을 다시 읽는다.
// 앞 회차 정리가 차량 상태(state.json)를 지우고 다시 켜므로, 바로 이어지는 회차는 에이전트가 버전을
// 다시 쓰기 전의 빈 버전을 읽을 수 있다. VersionWait 안에 채워지지 않으면 마지막 현황을 돌려주고 PlanRound가 실패한다.
func (rs *Rounds) versionsReported(ctx context.Context, s scenario.Scenario) (fleet.Snapshot, error) {
	wait, every := rs.VersionWait, rs.VersionEvery
	if wait <= 0 {
		wait = 2 * time.Minute
	}
	if every <= 0 {
		every = 5 * time.Second
	}
	targets := map[string]bool{}
	for _, m := range s.Models {
		targets[m.Model] = true
	}
	var snap fleet.Snapshot
	_, err := poll(ctx, every, wait, func() (bool, error) {
		var err error
		if snap, err = rs.Fleet.Status(ctx); err != nil {
			return false, fmt.Errorf("io 차량 현황: %w", err)
		}
		return !slices.ContainsFunc(snap.Vehicles, func(v fleet.VehicleStatus) bool {
			return targets[v.Model] && v.Container == "running" && v.CurrentVersion == ""
		}), nil
	})
	return snap, err
}

// registrationProblem은 등록되지 않은 펌웨어가 있으면 오류다. 이미 있던 차종·버전은 앞 회차가 남긴 것이라
// 이 회차가 쓰거나 지우면 안 되므로 실패로 본다.
func registrationProblem(rs []Registration) error {
	var bad []string
	for _, r := range rs {
		switch r.State {
		case FirmwareRegistered:
		case FirmwareSkipped:
			bad = append(bad, r.Name+": 이미 서버에 있습니다(앞 회차 정리 확인)")
		default:
			bad = append(bad, r.Name+": "+r.Error)
		}
	}
	if len(bad) > 0 {
		return errors.New(strings.Join(bad, "; "))
	}
	return nil
}

// abandon은 준비에 실패한 회차가 등록한 펌웨어를 지운다. 캠페인이 없어 차량이 받은 적이 없으므로 Edge 캐시는 보지 않는다.
// 모두 지웠으면 정리 대기 표시를 지워 다음 회차를 막지 않는다.
func (rs *Rounds) abandon(ctx context.Context, r Round, cause error, logf func(string, ...any)) error {
	ids := r.ArtifactIDs()
	failed := 0
	for _, d := range DeleteFirmware(ctx, rs.OTA, ids) {
		if d.Error != "" {
			failed++
			logf("펌웨어 #%d 지우기 실패: %s", d.ArtifactID, d.Error)
		}
	}
	_ = os.RemoveAll(filepath.Join(rs.roundDir(r.RunID), firmwareDir))
	if failed > 0 {
		_ = rs.save(r)
		return fmt.Errorf("%w (등록한 펌웨어 %d개를 지우지 못해 다음 회차를 막습니다)", cause, failed)
	}
	if err := rs.clearPending(); err != nil {
		return fmt.Errorf("%w (%v)", cause, err)
	}
	return cause
}
