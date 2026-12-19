package runserver

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// ScenarioTick은 시나리오 실행기가 진행을 읽는 주기다. 앱과 같다.
const ScenarioTick = 15 * time.Second

// tickTimeout은 한 번 진행을 읽는 데 쓰는 시간이다.
const tickTimeout = 2 * time.Minute

// pinTag는 핀에 붙는 태그다. 앱 핀과 같아 Grafana 대시보드의 핀 목록에 함께 보인다.
const pinTag = "loadtest-pin"

// Annotator는 Grafana annotation 쓰기다. grafana.Client가 채운다.
type Annotator interface {
	Create(ctx context.Context, text string, tags []string, start, end time.Time) (string, error)
	// Update는 annotation의 글과 끝 시각을 바꾼다. 열어 둔 회차 핀을 끝낼 때 쓴다(job_pin.go).
	Update(ctx context.Context, id, text string, end time.Time) error
}

// ScenarioDeps는 실행기를 앱 없이 채우는 데 필요한 것이다.
type ScenarioDeps struct {
	// OTA는 관리자 토큰으로 만든 OTA 서버 클라이언트다(Config.OTA). nil이면 서버를 부르는 동작이 ErrNoOTAToken으로 실패한다.
	OTA scenario.OTA
	// Grafana는 단계 핀과 작업마다의 회차 핀을 남길 곳이다(Config.Grafana). nil이면 핀을 남기지 않는다.
	Grafana Annotator
	// Snapshot은 io 차량 현황을 읽는다. 보통 scenario.SnapshotParts 조각만 읽는 (*fleet.Manager).StatusParts다.
	Snapshot SnapshotFunc
	// Emit은 실행기 이벤트(scenario.EventState, scenario.EventReminder)를 받는다. nil이면 버린다.
	Emit func(event string, data any)
	// Save는 상태가 바뀔 때마다 불린다. 다시 켤 때 이어 가려면 파일 등에 남긴다. nil이면 남기지 않는다.
	Save func(scenario.State) error
	// Log는 실행 기록이 한 줄 붙을 때마다 불린다(scenario.Deps.Log). nil이면 부르지 않는다.
	Log func(scenario.LogEntry)
	// Alert는 실행기가 사람을 부를 일(scenario.Deps.Alert)이다. ScenarioExecutor는 작업마다 Reports.Notify로 채운다.
	Alert func(text string)
	// Fault는 시나리오 장애를 넣는다(scenario.Deps.Fault). nil이면 장애가 있는 시나리오는 시작하지 않는다.
	// ScenarioExecutor는 작업마다 ScenarioFaults로 채운다.
	Fault func(ctx context.Context, f faults.InfraFault, owner string) error
	// Now는 지금 시각이다. nil이면 time.Now다.
	Now func() time.Time
}

// PartsReader는 io 현황 가운데 몇 조각만 읽는다. fleet.Manager가 채운다.
type PartsReader interface {
	StatusParts(ctx context.Context, parts []string) (fleet.Snapshot, error)
}

// RunnerSnapshot은 실행기가 쓰는 조각(scenario.SnapshotParts)만 읽는 SnapshotFunc다. 현황 전체를 읽으면 멈춘 묶음의
// 상태 파일까지 읽어, 시험 중 io 디스크를 실행기가 더 바쁘게 만든다(#186).
func RunnerSnapshot(r PartsReader) SnapshotFunc {
	return func(ctx context.Context) (fleet.Snapshot, error) {
		return r.StatusParts(ctx, scenario.SnapshotParts)
	}
}

// NewScenarioDeps는 c의 자격증명으로 OTA·Grafana를 채운 ScenarioDeps다. 토큰이 비어 있는 쪽은 nil로 둔다.
// Emit·Save·Now는 부르는 쪽이 필요하면 채운다.
func NewScenarioDeps(c Config, snapshot SnapshotFunc) ScenarioDeps {
	d := ScenarioDeps{Snapshot: snapshot}
	if o, err := c.OTA(); err == nil {
		d.OTA = o
	}
	if g, ok := c.Grafana(); ok {
		d.Grafana = g
	}
	return d
}

// NewScenarioRunner는 앱의 Wails 이벤트·키체인 대신 d로 채운 시나리오 실행기다.
// saved는 이어 갈 실행 상태이고, 처음이면 빈 값이다. 돌리려면 RunScenario를 부른다.
func NewScenarioRunner(d ScenarioDeps, saved scenario.State) *scenario.Runner {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	deps := scenario.Deps{
		OTA: func() (scenario.OTA, error) {
			if d.OTA == nil {
				return nil, ErrNoOTAToken
			}
			return d.OTA, nil
		},
		Snapshot: d.Snapshot,
		Now:      now,
		Emit:     d.Emit,
		Save:     d.Save,
		Log:      d.Log,
		Alert:    d.Alert,
		Fault:    d.Fault,
	}
	if d.Grafana != nil {
		deps.Pin = PinFunc(d.Grafana)
	}
	return scenario.NewRunner(deps, saved)
}

// RunScenario는 ctx가 끝날 때까지 every마다 실행기 진행을 읽고, 그와 따로 정한 때가 된 일을 한다(scenario.Runner.Run).
// 실행 중이 아니면 아무것도 하지 않는다.
func RunScenario(ctx context.Context, r *scenario.Runner, every time.Duration) {
	r.Run(ctx, every, tickTimeout)
}

// PinFunc는 앱 핀과 같은 태그·글로 Grafana에 핀을 남기는 scenario.Deps.Pin이다.
// 글은 "[분류] 글", 태그는 loadtest-pin과 pin:<소문자 분류>다.
func PinFunc(g Annotator) func(ctx context.Context, category, text string, at time.Time) error {
	return func(ctx context.Context, category, text string, at time.Time) error {
		category = strings.ToUpper(strings.TrimSpace(category))
		if !slices.Contains(scenario.PinCategories, category) {
			return fmt.Errorf("모르는 핀 분류입니다: %s", category)
		}
		body := "[" + category + "]"
		if t := strings.TrimSpace(text); t != "" {
			body += " " + t
		}
		_, err := g.Create(ctx, body, []string{pinTag, "pin:" + strings.ToLower(category)}, at, time.Time{})
		return err
	}
}
