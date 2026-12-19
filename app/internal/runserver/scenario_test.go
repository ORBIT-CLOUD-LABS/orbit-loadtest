package runserver

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeScenarioOTA는 시나리오 실행기가 부르는 OTA 관리 API 가짜다. 모든 버전 펌웨어가 등록돼 있다.
type fakeScenarioOTA struct {
	registered []string
}

func (f *fakeScenarioOTA) Artifacts(_ context.Context, model string) ([]ota.Artifact, error) {
	return []ota.Artifact{{ArtifactID: 1, Model: model, Version: "1.1.0", Status: "ACTIVE", KeyID: "v1"}}, nil
}

func (f *fakeScenarioOTA) RegisterCampaign(_ context.Context, nc ota.NewCampaign) (int64, error) {
	f.registered = append(f.registered, nc.Name)
	return int64(len(f.registered)), nil
}

func (f *fakeScenarioOTA) Campaigns(context.Context, string) ([]ota.Campaign, error) { return nil, nil }

func (f *fakeScenarioOTA) SetCampaignStatus(context.Context, int64, string) error { return nil }

func (f *fakeScenarioOTA) CampaignStats(_ context.Context, id int64) (ota.Stats, error) {
	return ota.Stats{CampaignID: id}, nil
}

// fakeGrafana는 남긴 핀을 모은다.
type fakeGrafana struct {
	mu    sync.Mutex
	texts []string
	tags  [][]string
	at    []time.Time
}

func (g *fakeGrafana) Create(_ context.Context, text string, tags []string, start, _ time.Time) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.texts, g.tags, g.at = append(g.texts, text), append(g.tags, tags), append(g.at, start)
	return fmt.Sprint(len(g.texts)), nil
}

func (g *fakeGrafana) Update(context.Context, string, string, time.Time) error { return nil }

func oneModelScenario() scenario.Scenario {
	s := scenario.New()
	s.Title = "runserver"
	s.Models = []scenario.ModelTarget{{Model: "K6-A"}}
	s.Phases[0].Pins = []scenario.PhasePin{{Category: "SERVER", At: scenario.PinAtStart, Text: "시작"}}
	return s
}

func TestNewScenarioRunnerWiresSnapshotPinEmitSave(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	o, g := &fakeScenarioOTA{}, &fakeGrafana{}
	snap := fleet.Snapshot{Vehicles: []fleet.VehicleStatus{{ID: "v1", Model: "K6-A", CurrentVersion: "1.0.0", Container: "running"}}}
	snapshots := 0
	var events []string
	var saved []scenario.State
	r := NewScenarioRunner(ScenarioDeps{
		OTA: o, Grafana: g,
		Snapshot: func(context.Context) (fleet.Snapshot, error) { snapshots++; return snap, nil },
		Emit:     func(ev string, _ any) { events = append(events, ev) },
		Save:     func(s scenario.State) error { saved = append(saved, s); return nil },
		Now:      func() time.Time { return now },
	}, scenario.State{})

	ctx := context.Background()
	require.NoError(t, r.Start(ctx, "a.scenario", oneModelScenario()))
	assert.Len(t, o.registered, 1, "1단계 캠페인을 서버에 등록한다")

	// 캠페인 시작 시각(시작 지연 뒤)이 지나 차량이 올라갔다.
	startAt := now.Add(time.Duration(oneModelScenario().StartDelayMinutes) * time.Minute)
	now = startAt.Add(time.Minute)
	snap.Vehicles[0].CurrentVersion = "1.1.0"
	r.Tick(ctx)
	assert.Equal(t, 1, snapshots)
	st := r.State()
	assert.True(t, st.Finished, "모든 차량이 올라가면 끝난다")
	assert.Contains(t, events, scenario.EventState)
	require.NotEmpty(t, saved)
	assert.True(t, saved[len(saved)-1].Finished)

	require.Len(t, g.texts, 1)
	assert.Equal(t, "[SERVER] "+scenario.PhasePinText(0, "1.1.0", "시작"), g.texts[0])
	assert.Equal(t, []string{"loadtest-pin", "pin:server"}, g.tags[0])
	assert.Equal(t, startAt, g.at[0], "핀 시각은 단계 시작 시각이다")
}

func TestNewScenarioRunnerWithoutOTAOrGrafana(t *testing.T) {
	r := NewScenarioRunner(ScenarioDeps{
		Snapshot: func(context.Context) (fleet.Snapshot, error) { return fleet.Snapshot{}, nil },
	}, scenario.State{})
	err := r.Start(context.Background(), "a.scenario", oneModelScenario())
	assert.ErrorIs(t, err, ErrNoOTAToken)
}

func TestNewScenarioDepsFromConfig(t *testing.T) {
	d := NewScenarioDeps(Config{}, nil)
	assert.Nil(t, d.OTA)
	assert.Nil(t, d.Grafana)

	d = NewScenarioDeps(Config{OTAURL: "http://ota", OTAAdminToken: "t", GrafanaURL: "http://g", GrafanaToken: "gt"}, nil)
	assert.Equal(t, ota.Client{BaseURL: "http://ota", Token: "t"}, d.OTA)
	assert.Equal(t, grafana.Client{BaseURL: "http://g", Token: "gt"}, d.Grafana)
}

func TestPinFunc(t *testing.T) {
	g := &fakeGrafana{}
	pin := PinFunc(g)
	at := time.Unix(100, 0)
	require.NoError(t, pin(context.Background(), " network ", "", at))
	assert.Equal(t, []string{"[NETWORK]"}, g.texts)
	assert.Equal(t, []string{"loadtest-pin", "pin:network"}, g.tags[0])
	assert.ErrorContains(t, pin(context.Background(), "NOPE", "x", at), "모르는 핀 분류")
}

func TestRunScenarioTicksUntilCancelled(t *testing.T) {
	ticked := make(chan struct{}, 1)
	r := NewScenarioRunner(ScenarioDeps{
		OTA: &fakeScenarioOTA{},
		Snapshot: func(context.Context) (fleet.Snapshot, error) {
			select {
			case ticked <- struct{}{}:
			default:
			}
			return fleet.Snapshot{}, errors.New("io 꺼짐")
		},
	}, scenario.State{Running: true})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { RunScenario(ctx, r, time.Millisecond); close(done) }()
	<-ticked
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("ctx를 끝내도 멈추지 않았다")
	}
	assert.Contains(t, r.State().Error, "io 현황 읽기 실패")
}

// partsRecorder는 읽은 현황 조각을 남긴다.
type partsRecorder struct{ parts []string }

func (p *partsRecorder) StatusParts(_ context.Context, parts []string) (fleet.Snapshot, error) {
	p.parts = parts
	return fleet.Snapshot{}, nil
}

// 실행기는 켜진 차량의 상태만 읽는다. 멈춘 묶음 볼륨·네트워크·공유 시나리오는 읽지 않는다(#186).
func TestRunnerSnapshotReadsOnlyRunnerParts(t *testing.T) {
	p := &partsRecorder{}
	_, err := RunnerSnapshot(p)(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{fleet.PartVehicles, fleet.PartOnlineStates, fleet.PartIO}, p.parts)
}
