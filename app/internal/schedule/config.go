package schedule

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/plan"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/settle"
)

// Config는 일정 설정 파일이다. 잔잔함 기준과 안전 한도 값은 기준 시험을 몇 번 돌린 뒤 정하므로
// 코드에 두지 않고 이 파일로 받는다. 정하지 않은 한도가 있으면 그 값을 쓰는 회차는 시작하지 않는다.
type Config struct {
	// RestMinutes는 회차 사이 휴지다. 0이면 10분이다.
	RestMinutes int `json:"restMinutes,omitempty"`
	// PollSeconds는 일정이 큐·중지 파일·계획 폴더를 다시 보는 간격이다. 0이면 30초다.
	PollSeconds int `json:"pollSeconds,omitempty"`
	// RoundTimeoutMinutes는 회차 제한 시간이다. 넘으면 캠페인을 비활성으로 바꾸고 정리 순서대로 이어 간다.
	RoundTimeoutMinutes int `json:"roundTimeoutMinutes"`
	// StopFile이 있으면 새 회차를 시작하지 않는다. 돌던 회차는 끝까지 마친다.
	StopFile string `json:"stopFile"`
	// FleetSwitchMinutes는 차량 묶음을 바꾼 뒤 모든 차량이 대기 상태가 되기를 기다리는 시간이다.
	FleetSwitchMinutes int `json:"fleetSwitchMinutes"`
	// LayoutFile은 차량 묶음 구성 파일(fleetlayout)이다. CatalogFile은 상시 시험 목록 파일이고, 비면 첫 목록(seed)이다.
	LayoutFile  string `json:"layoutFile"`
	CatalogFile string `json:"catalogFile,omitempty"`
	// Settle은 잔잔함 규칙(파드 수 최소 개수, VIP 제자리, DB 연결 평소 수준 등)이다.
	Settle   []settle.Rule `json:"settle,omitempty"`
	Limits   Limits        `json:"limits"`
	Baseline Baseline      `json:"baseline,omitzero"`
	Standing Standing      `json:"standing,omitzero"`
}

// Limits는 안전 한도다. 넘거나 정하지 않은 한도가 있으면 회차를 시작하지 않는다.
type Limits struct {
	// Values는 값 이름별 상한이다(plan.Config.Limits와 같다). vehicles(한 회차 대상 차량 수, 처리량),
	// durationSec(장애 길이), firmwareSizeMb(펌웨어 크기)와 계획이 쓰는 다른 값(phases, delayMs 등)이다.
	Values map[string]float64 `json:"values"`
	// CampaignsAtOnce는 한 회차가 한꺼번에 켜 두는 캠페인 수 상한이다.
	CampaignsAtOnce int `json:"campaignsAtOnce"`
}

// Baseline은 기준 시험(고정 루프)이다. Rounds를 차례로 돌고 끝나면 처음부터 다시 돈다. Claude 없이 돈다.
type Baseline struct {
	// Dir은 시나리오 파일(.scenario)을 두는 폴더다.
	Dir    string          `json:"dir"`
	Rounds []BaselineRound `json:"rounds"`
}

// BaselineRound는 기준 시험 회차 하나다.
type BaselineRound struct {
	// File은 Dir 안 시나리오 파일 이름이다.
	File string `json:"file"`
	// Fleet은 이 시나리오가 쓰는 차량 묶음 항목 ID다. 시작 전에 이 묶음만 켜 둔다.
	Fleet string `json:"fleet"`
	// FirmwareSizeMB는 자동 회차가 만들 펌웨어 크기다.
	FirmwareSizeMB int `json:"firmwareSizeMb"`
}

// Standing은 상시 시험(계획 파일)이다. 계획 폴더의 파일을 plan.Order 순서로 하나씩 검사해 돌린다.
type Standing struct {
	// HumanDir·ClaudeDir은 사람·Claude 계획 폴더다. 작성자는 파일이 있던 폴더로 정한다.
	HumanDir  string `json:"humanDir"`
	ClaudeDir string `json:"claudeDir"`
	// ScenarioDir은 시나리오 항목별 틀(<항목 ID>.scenario)을 두는 폴더다. 계획 값(대상, 간격, 단계 수)을 틀에 넣어 돌린다.
	ScenarioDir string `json:"scenarioDir"`
	// MaxConsecutive는 Claude가 같은 조합을 연속으로 고를 수 있는 횟수다.
	MaxConsecutive int `json:"maxConsecutive"`
	// TrialVehicles·TrialFaultSeconds는 `신규` 항목을 줄여 실행하는 대상 차량 수·장애 길이 상한이다.
	TrialVehicles     int     `json:"trialVehicles"`
	TrialFaultSeconds float64 `json:"trialFaultSeconds"`
	// CatalogRequestDir는 Claude가 쓰는 목록 추가 요청(catalog.Request) 폴더다. 분석이 끝날 때마다 읽어 검사하고,
	// 통과하면 목록 파일(catalogFile)에 `신규`로 넣는다. 비면 읽지 않는다.
	CatalogRequestDir string `json:"catalogRequestDir,omitempty"`
	// MaxCatalogAddsPerDay는 Claude가 하루에 더할 수 있는 항목 수다(catalog.Config.MaxAddsPerDay). 0이면 받지 않는다.
	MaxCatalogAddsPerDay int `json:"maxCatalogAddsPerDay,omitempty"`
}

// Rest는 회차 사이 휴지다.
func (c Config) Rest() time.Duration {
	if c.RestMinutes <= 0 {
		return 10 * time.Minute
	}
	return time.Duration(c.RestMinutes) * time.Minute
}

// Poll은 일정이 다시 보는 간격이다.
func (c Config) Poll() time.Duration {
	if c.PollSeconds <= 0 {
		return 30 * time.Second
	}
	return time.Duration(c.PollSeconds) * time.Second
}

// PlanConfig는 계획 검사 설정이다.
func (c Config) PlanConfig() plan.Config {
	return plan.Config{
		Limits:         c.Limits.Values,
		MaxConsecutive: c.Standing.MaxConsecutive,
		Trial:          plan.TrialConfig{Vehicles: c.Standing.TrialVehicles, FaultDurationSec: c.Standing.TrialFaultSeconds},
	}
}

// HasBaseline·HasStanding은 그 시험을 켤 수 있게 설정했는지다.
func (c Config) HasBaseline() bool { return len(c.Baseline.Rounds) > 0 }

func (c Config) HasStanding() bool { return c.Standing.HumanDir != "" || c.Standing.ClaudeDir != "" }

// Validate는 설정이 쓸 수 있는지 본다. 한도 값 자체는 보지 않는다(회차마다 본다).
func (c Config) Validate() error {
	var p []string
	if c.RoundTimeoutMinutes <= 0 {
		p = append(p, "roundTimeoutMinutes(회차 제한 시간)가 없습니다")
	}
	if strings.TrimSpace(c.StopFile) == "" {
		p = append(p, "stopFile(중지 파일)이 없습니다")
	}
	if c.FleetSwitchMinutes <= 0 {
		p = append(p, "fleetSwitchMinutes(차량 묶음 대기 상태까지 기다리는 시간)가 없습니다")
	}
	if c.LayoutFile == "" {
		p = append(p, "layoutFile(차량 묶음 구성 파일)이 없습니다")
	}
	if !c.HasBaseline() && !c.HasStanding() {
		p = append(p, "baseline(기준 시험)과 standing(상시 시험) 가운데 하나는 있어야 합니다")
	}
	for i, r := range c.Baseline.Rounds {
		if r.File == "" || r.Fleet == "" || r.FirmwareSizeMB <= 0 {
			p = append(p, fmt.Sprintf("baseline.rounds[%d]: file, fleet, firmwareSizeMb가 모두 있어야 합니다", i))
		}
	}
	if c.HasBaseline() && c.Baseline.Dir == "" {
		p = append(p, "baseline.dir(시나리오 파일 폴더)이 없습니다")
	}
	if c.HasStanding() && c.Standing.ScenarioDir == "" {
		p = append(p, "standing.scenarioDir(시나리오 항목별 틀 폴더)이 없습니다")
	}
	if c.Standing.CatalogRequestDir != "" && c.CatalogFile == "" {
		p = append(p, "standing.catalogRequestDir(목록 추가 요청)에는 catalogFile(추가한 항목을 남길 목록 파일)이 있어야 합니다")
	}
	var errs []error
	if len(p) > 0 {
		errs = append(errs, errors.New(strings.Join(p, "; ")))
	}
	if err := settle.ValidateRules(c.Settle); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// ParseConfig는 설정 파일 내용을 읽는다. 모르는 필드가 있으면 거부한다.
func ParseConfig(r io.Reader) (Config, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("일정 설정 파일 형식이 아닙니다: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("일정 설정 파일 형식이 아닙니다: JSON 값 뒤에 내용이 더 있습니다")
	}
	return c, c.Validate()
}

// LoadConfig는 설정 파일을 읽는다.
func LoadConfig(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	c, err := ParseConfig(bytes.NewReader(b))
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}
