// Package scenario는 배포 시나리오(.scenario 파일, 옛 .campaign)를 읽고 쓰고, 실행한다.
// 단계별 배포는 차종 여러 개를 버전 단계마다 OTA 캠페인으로 등록하고, 앞 단계가 끝나거나
// 정한 비율만큼 진행되면 다음 단계를 등록한다. 진행률은 io 차량의 현재 버전으로 센다.
// 일정 부하는 차종 묶음마다 정한 간격으로 새 버전 캠페인을 돌아가며 시작한다(steady.go).
// 실행기는 화면과 떨어져 있어 Deps만 채우면 다른 곳(실행 서버)에서도 그대로 돌릴 수 있다.
package scenario

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

// DefaultPhaseTimeoutMinutes는 단계 제한 시간 기본값(2시간)이다.
const DefaultPhaseTimeoutMinutes = 120

// FileVersion은 시나리오 파일 형식 버전이다.
const FileVersion = 1

// DefaultNamePattern은 캠페인 이름 규칙이다. 캠페인 대시보드가 P<단계>- 접두어로 단계를 묶는다.
const DefaultNamePattern = "P{단계}-{차종}-{버전}"

// 시작 방식이다.
const (
	// StartAfter는 앞 단계 차량이 모두 이 단계 앞 버전에 도달한 뒤 시작한다.
	StartAfter = "after"
	// StartOverlap은 앞 단계가 OverlapPercent만큼 진행되면 시작한다. 서버는 차량마다
	// 가장 높은 활성 목표 버전을 주므로, 앞 버전을 아직 못 받은 차량은 이 버전을 바로 받는다.
	StartOverlap = "overlap"
)

// Scenario는 시나리오 파일 하나다.
type Scenario struct {
	Version int    `json:"version"`
	Title   string `json:"title"`
	// Kind는 시나리오 종류다(KindPhased, KindSteady).
	Kind        string        `json:"kind,omitempty"`
	BaseVersion string        `json:"baseVersion"`
	Models      []ModelTarget `json:"models"`
	NamePattern string        `json:"namePattern"`
	// StartDelayMinutes는 등록하고 캠페인 시작(startAt)까지 기다리는 시간이다.
	StartDelayMinutes int `json:"startDelayMinutes"`
	// DurationMinutes는 캠페인 적용 기간(startAt~endAt)이다.
	DurationMinutes int `json:"durationMinutes"`
	// PhaseTimeoutMinutes는 단계 제한 시간이다. 캠페인 시작에서 이만큼 지나도 끝나지 않으면 단계를 끝낸다.
	// 옛 파일은 0이라 Load·실행 시작이 DefaultPhaseTimeoutMinutes로 채운다. 실행 상태에 0이 남아 있으면
	// (이 설정 전에 시작한 실행) 제한 시간을 두지 않는다.
	PhaseTimeoutMinutes int     `json:"phaseTimeoutMinutes"`
	Phases              []Phase `json:"phases"`
	// Steady는 일정 부하 설정이다. Kind가 KindSteady일 때만 쓴다.
	Steady    Steady    `json:"steady,omitzero"`
	AutoPause AutoPause `json:"autoPause"`
}

// ModelTarget은 대상 차종과 조건이다. 빈 목록은 전체다.
type ModelTarget struct {
	Model      string   `json:"model"`
	HWVersions []string `json:"hwVersions,omitempty"`
	Regions    []string `json:"regions,omitempty"`
	Factories  []string `json:"factories,omitempty"`
}

// Phase는 버전 단계 하나다. 차종마다 캠페인 하나씩 등록한다.
type Phase struct {
	Version   string     `json:"version"`
	Note      string     `json:"note,omitempty"`
	Start     StartRule  `json:"start"`
	Reminders []Reminder `json:"reminders,omitempty"`
	// Pins는 이 단계에서 Grafana에 남길 핀이다. 실행기가 정한 때에 자동으로 찍는다.
	Pins []PhasePin `json:"pins,omitempty"`
	// Faults는 이 단계에서 넣을 장애다. 기준 시각은 이 단계 캠페인 시작(startAt)이다(fault.go).
	Faults []catalog.Step `json:"faults,omitempty"`
}

// 핀을 찍는 때다.
const (
	// PinAtStart는 캠페인 시작(startAt)에서 AfterMinutes 뒤다.
	PinAtStart = "start"
	// PinAtDone은 단계가 끝났을 때(모든 대상 차량이 목표 버전)다.
	PinAtDone = "done"
)

// PinCategories는 핀 분류다. 앱 머리줄의 핀 찍기와 같다.
var PinCategories = []string{"POINT", "SERVER", "CDN", "AWS", "AGENT", "NETWORK"}

// PhasePin은 단계에서 남길 핀 하나다. 핀 글에는 단계·버전이 앞에 붙는다.
type PhasePin struct {
	At           string `json:"at"`
	AfterMinutes int    `json:"afterMinutes,omitempty"`
	Category     string `json:"category"`
	Text         string `json:"text"`
}

// StartRule은 단계를 언제 시작할지다. 첫 단계는 실행하면 바로 시작한다.
type StartRule struct {
	Mode           string `json:"mode"`
	OverlapPercent int    `json:"overlapPercent,omitempty"`
	// Confirm이면 조건이 맞아도 사람이 "다음 단계 시작"을 눌러야 시작한다.
	Confirm bool `json:"confirm,omitempty"`
	// MaxUpdating은 시작할 때 받는 중(다운로드·설치)이어도 되는 차량 수다. 0이면 하나도 없어야 한다.
	MaxUpdating int `json:"maxUpdating,omitempty"`
}

// 손 작업 알림을 띄우는 조건이다.
const (
	// RemindAfterTime은 단계 시작 뒤 정한 분이 지나면 띄운다(앞 단계가 안 끝났으면 진행률을 붙인다).
	RemindAfterTime = ""
	// RemindAfterPrevDone은 정한 분이 지나고 앞 단계도 끝난 뒤에 띄운다.
	RemindAfterPrevDone = "prevDone"
)

// Reminder는 단계 시작 뒤 정한 때에 사람에게 띄우는 손 작업 알림이다. 앱은 알리기만 한다.
type Reminder struct {
	AfterMinutes int    `json:"afterMinutes"`
	Text         string `json:"text"`
	When         string `json:"when,omitempty"`
}

// AutoPause는 진행 중 단계의 캠페인을 일시 중지하는 조건이다. 0이면 쓰지 않는다.
type AutoPause struct {
	DiskPercent        int `json:"diskPercent"`
	StallMinutes       int `json:"stallMinutes"`
	RestartingVehicles int `json:"restartingVehicles"`
	FailurePercent     int `json:"failurePercent"`
}

// enabled는 자동 일시 중지 기준을 하나라도 정했는지다. 0은 그 기준을 쓰지 않는 것이다.
func (a AutoPause) enabled() bool {
	return a.DiskPercent > 0 || a.StallMinutes > 0 || a.RestartingVehicles > 0 || a.FailurePercent > 0
}

// New는 빈 시나리오다.
func New() Scenario {
	return Scenario{
		Version: FileVersion, Title: "새 시나리오", BaseVersion: "1.0.0", NamePattern: DefaultNamePattern,
		StartDelayMinutes: 3, DurationMinutes: 120, PhaseTimeoutMinutes: DefaultPhaseTimeoutMinutes,
		// 빈 목록으로 둬야 JSON이 null이 아닌 []가 된다. null이면 화면에서 차종을 고를 때 멈췄다.
		Models:    []ModelTarget{},
		Phases:    []Phase{{Version: "1.1.0", Start: StartRule{Mode: StartAfter}}},
		AutoPause: AutoPause{DiskPercent: 90, StallMinutes: 5, RestartingVehicles: 50, FailurePercent: 5},
	}
}

// Load는 시나리오 파일을 읽는다.
func Load(path string) (Scenario, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Scenario{}, err
	}
	var s Scenario
	if err := json.Unmarshal(b, &s); err != nil {
		return Scenario{}, fmt.Errorf("%s: 시나리오 파일 형식이 아닙니다: %w", path, err)
	}
	if s.Version > FileVersion {
		return Scenario{}, fmt.Errorf("%s: 더 새 앱에서 만든 파일입니다(형식 %d)", path, s.Version)
	}
	s.Version = FileVersion
	if s.NamePattern == "" {
		s.NamePattern = DefaultNamePattern
	}
	if s.Models == nil {
		s.Models = []ModelTarget{}
	}
	if s.PhaseTimeoutMinutes == 0 {
		s.PhaseTimeoutMinutes = DefaultPhaseTimeoutMinutes
	}
	if s.Kind == KindSteady && s.Steady.Versions == nil {
		s.Steady.Versions = []string{}
	}
	return s, nil
}

// Save는 시나리오 파일로 쓴다. 쓰기 전에 검사하지 않는다(만들던 것도 저장할 수 있게).
func Save(path string, s Scenario) error {
	s.Version = FileVersion
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// Validate는 실행할 수 있는 시나리오인지 본다. 문제를 모두 모아 돌려준다.
func (s Scenario) Validate() []string {
	var p []string
	if len(s.Models) == 0 {
		p = append(p, "대상 차종이 없습니다")
	}
	seen := map[string]bool{}
	for _, m := range s.Models {
		name := strings.TrimSpace(m.Model)
		if name == "" {
			p = append(p, "이름 없는 차종이 있습니다")
		} else if seen[name] {
			p = append(p, fmt.Sprintf("차종 %s가 두 번 있습니다", name))
		}
		seen[name] = true
	}
	if s.DurationMinutes <= 0 {
		p = append(p, "진행 시간은 1분 이상이어야 합니다")
	}
	if s.PhaseTimeoutMinutes < 0 {
		p = append(p, "단계 제한 시간은 0분 이상이어야 합니다")
	}
	if s.StartDelayMinutes < 0 {
		p = append(p, "시작 지연은 0분 이상이어야 합니다")
	}
	switch s.Kind {
	case KindPhased:
		p = append(p, s.validatePhases()...)
	case KindSteady:
		p = append(p, s.Steady.validate(s.BaseVersion, len(s.Models))...)
	default:
		p = append(p, fmt.Sprintf("시나리오 종류 %q를 모릅니다", s.Kind))
	}
	return p
}

// validatePhases는 단계별 배포의 단계를 본다.
func (s Scenario) validatePhases() []string {
	var p []string
	if len(s.Phases) == 0 {
		p = append(p, "단계가 없습니다")
	}
	prev := s.BaseVersion
	for i, ph := range s.Phases {
		n := i + 1
		if bad := versionProblem(fmt.Sprintf("%d단계 버전", n), ph.Version, prev); bad != "" {
			p = append(p, bad)
		}
		prev = ph.Version
		switch ph.Start.Mode {
		case StartAfter:
		case StartOverlap:
			if i == 0 {
				p = append(p, "1단계는 겹쳐 시작할 수 없습니다")
			}
			if ph.Start.OverlapPercent < 1 || ph.Start.OverlapPercent > 99 {
				p = append(p, fmt.Sprintf("%d단계 겹쳐 시작 비율은 1~99%%입니다", n))
			}
		default:
			p = append(p, fmt.Sprintf("%d단계 시작 방식 %q를 모릅니다", n, ph.Start.Mode))
		}
		if ph.Start.MaxUpdating < 0 {
			p = append(p, fmt.Sprintf("%d단계 받는 중 차량 기준은 0대 이상입니다", n))
		}
		for _, pin := range ph.Pins {
			if (pin.At != PinAtStart && pin.At != PinAtDone) || pin.AfterMinutes < 0 || !slices.Contains(PinCategories, pin.Category) {
				p = append(p, fmt.Sprintf("%d단계 핀의 때·분류가 맞지 않습니다", n))
			}
		}
		for _, r := range ph.Reminders {
			if r.AfterMinutes < 0 || strings.TrimSpace(r.Text) == "" {
				p = append(p, fmt.Sprintf("%d단계 손 작업 알림에 빈 내용이나 음수 시간이 있습니다", n))
			}
			if r.When != RemindAfterTime && r.When != RemindAfterPrevDone {
				p = append(p, fmt.Sprintf("%d단계 손 작업 알림 조건 %q를 모릅니다", n, r.When))
			}
		}
		p = append(p, validateFaults(fmt.Sprintf("%d단계", n), ph.Faults, 0)...)
	}
	return p
}

// versionProblem은 버전 v가 x.y.z 형식이고 앞 버전 prev보다 높은지 본다. 맞으면 빈 문자열이다.
func versionProblem(label, v, prev string) string {
	if _, ok := parseVersion(v); !ok {
		return fmt.Sprintf("%s %q가 x.y.z 형식이 아닙니다", label, v)
	}
	if prev != "" && CompareVersions(v, prev) <= 0 {
		return fmt.Sprintf("%s %s는 앞 버전 %s보다 높아야 합니다", label, v, prev)
	}
	return ""
}

func (s Scenario) startDelay() time.Duration { return time.Duration(s.StartDelayMinutes) * time.Minute }
func (s Scenario) duration() time.Duration   { return time.Duration(s.DurationMinutes) * time.Minute }

// VersionsNeeded는 일정 부하에서 차종마다 필요한 버전 수다. 단계별 배포면 0이다.
func (s Scenario) VersionsNeeded() int {
	if s.Kind != KindSteady {
		return 0
	}
	return versionsNeeded(len(s.Steady.Plan()), len(s.Models))
}

// TargetVersions는 실행하며 캠페인에 쓸 버전이다. 실행 전 펌웨어 확인에 쓴다.
func (s Scenario) TargetVersions() []string {
	if s.Kind == KindSteady {
		return s.Steady.Versions
	}
	out := make([]string, 0, len(s.Phases))
	for _, ph := range s.Phases {
		out = append(out, ph.Version)
	}
	return out
}

// PlannedCampaigns는 실행하면 등록할 캠페인 수다. 일정 부하는 늦어지지 않았을 때의 수다.
func (s Scenario) PlannedCampaigns() int {
	if s.Kind == KindSteady {
		return len(s.Steady.Plan())
	}
	return len(s.Models) * len(s.Phases)
}

// CampaignName은 이름 규칙에 단계·차종·버전을 넣는다.
func (s Scenario) CampaignName(phase int, model, version string) string {
	pat := s.NamePattern
	if pat == "" {
		pat = DefaultNamePattern
	}
	return strings.NewReplacer("{단계}", strconv.Itoa(phase), "{차종}", model, "{버전}", version).Replace(pat)
}

// parseVersion은 x.y.z(앞의 v 허용)를 숫자 세 개로 읽는다.
func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, s := range parts {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// CompareVersions는 a<b면 -1, 같으면 0, a>b면 1이다. 읽지 못하는 버전은 가장 낮다.
func CompareVersions(a, b string) int {
	x, okA := parseVersion(a)
	y, okB := parseVersion(b)
	switch {
	case !okA && !okB:
		return 0
	case !okA:
		return -1
	case !okB:
		return 1
	}
	for i := range 3 {
		if x[i] != y[i] {
			if x[i] < y[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// ErrNotRunning은 실행 중인 시나리오가 없을 때다.
var ErrNotRunning = errors.New("실행 중인 시나리오가 없습니다")
