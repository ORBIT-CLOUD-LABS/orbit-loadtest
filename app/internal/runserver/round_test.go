package runserver

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// roundLog는 자동 회차 가짜들이 부른 순서를 함께 남기는 곳이다. 실행 서버 고루틴에서도 불린다.
type roundLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *roundLog) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, s)
}

func (l *roundLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.calls)
}

// fakeRoundOTA는 자동 회차가 부르는 OTA 관리 API 가짜다.
type fakeRoundOTA struct {
	*roundLog
	have      []ota.Artifact
	campaigns []ota.Campaign
	regErr    map[string]error
	delArtErr map[int64]error
	nextID    int64
}

func (f *fakeRoundOTA) Artifacts(_ context.Context, model string) ([]ota.Artifact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ota.Artifact
	for _, a := range f.have {
		if a.Model == model {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakeRoundOTA) RegisterArtifact(_ context.Context, a ota.NewArtifact) (int64, error) {
	f.add("register " + a.Model + " " + a.Version)
	if err := f.regErr[a.Model+" "+a.Version]; err != nil {
		return 0, err
	}
	f.nextID++
	f.mu.Lock()
	f.have = append(f.have, ota.Artifact{ArtifactID: f.nextID, Model: a.Model, Version: a.Version, Status: "ACTIVE"})
	f.mu.Unlock()
	return f.nextID, nil
}

func (f *fakeRoundOTA) RegisterCampaign(_ context.Context, nc ota.NewCampaign) (int64, error) {
	f.add("campaign " + nc.Name)
	return 10, nil
}

func (f *fakeRoundOTA) DeleteArtifact(_ context.Context, id int64) error {
	f.add("delete-artifact " + itoa(id))
	if err := f.delArtErr[id]; err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.have = slices.DeleteFunc(f.have, func(a ota.Artifact) bool { return a.ArtifactID == id })
	return nil
}

func (f *fakeRoundOTA) Campaigns(context.Context, string) ([]ota.Campaign, error) {
	return f.campaigns, nil
}

func (f *fakeRoundOTA) SetCampaignStatus(_ context.Context, id int64, s string) error {
	f.add("status " + itoa(id) + " " + s)
	return nil
}

func (f *fakeRoundOTA) CampaignStats(_ context.Context, id int64) (ota.Stats, error) {
	return ota.Stats{CampaignID: id}, nil
}

func (f *fakeRoundOTA) DeleteCampaign(_ context.Context, id int64) error {
	f.add("delete-campaign " + itoa(id))
	return nil
}

func (f *fakeRoundOTA) DeleteVehicles(_ context.Context, ids []string) ota.DeleteResult {
	f.add("delete-vehicles " + joinIDs(ids))
	return ota.DeleteResult{Deleted: len(ids)}
}

// fakeRoundFleet은 io 차량 가짜다.
type fakeRoundFleet struct {
	*roundLog
	vehicles []fleet.VehicleStatus
}

func (f *fakeRoundFleet) Status(context.Context) (fleet.Snapshot, error) {
	return fleet.Snapshot{Vehicles: f.vehicles}, nil
}

func (f *fakeRoundFleet) ResetState(_ context.Context, ids []string, _ func(int, int)) (fleet.StateResetResult, error) {
	f.add("reset " + joinIDs(ids))
	return fleet.StateResetResult{Reset: len(ids)}, nil
}

// fakeEdge는 Edge 캐시 확인 가짜다.
type fakeEdge struct {
	*roundLog
	err error
}

func (f *fakeEdge) Mark(context.Context) (int64, error) {
	f.add("edge-mark")
	return 7, nil
}

func (f *fakeEdge) Confirm(_ context.Context, mark int64, paths []string) error {
	f.add("edge-confirm " + itoa(mark) + " " + joinIDs(paths))
	return f.err
}

func joinIDs(ids []string) string {
	out := ""
	for i, id := range ids {
		if i > 0 {
			out += ","
		}
		out += id
	}
	return out
}

func vehicle(id, model, version, container string) fleet.VehicleStatus {
	return fleet.VehicleStatus{ID: id, Model: model, CurrentVersion: version, Container: container}
}

func twoModelScenario() scenario.Scenario {
	s := scenario.New()
	s.Models = []scenario.ModelTarget{{Model: "K6-A"}, {Model: "K6-B"}}
	s.Phases = []scenario.Phase{{Version: "9.0.0", Start: scenario.StartRule{Mode: scenario.StartAfter}}, {Version: "9.1.0", Start: scenario.StartRule{Mode: scenario.StartAfter}}}
	return s
}

func newRounds(t *testing.T, vs ...fleet.VehicleStatus) (*Rounds, *roundLog, *fakeRoundOTA) {
	log := &roundLog{}
	o := &fakeRoundOTA{roundLog: log}
	return &Rounds{
		Dir: t.TempDir(), Signer: newFakeVault(t), OTA: o,
		Fleet: &fakeRoundFleet{roundLog: log, vehicles: vs}, Edge: &fakeEdge{roundLog: log},
	}, log, o
}

func noLog(string, ...any) {}

func TestRunID(t *testing.T) {
	j := runqueue.Job{ID: 12, CreatedAt: time.Date(2026, 12, 16, 16, 30, 0, 0, time.FixedZone("KST", 9*3600))}
	assert.Equal(t, "20261216T0730Z-job12", RunID(j))
}

func TestPlanRound(t *testing.T) {
	snap := fleet.Snapshot{Vehicles: []fleet.VehicleStatus{
		vehicle("a1", "K6-A", "1.0.0", "running"),
		vehicle("a2", "K6-A", "1.0.2", "running"),
		vehicle("a3", "K6-A", "1.9.9", "exited"), // 꺼진 차량은 세지 않는다
		vehicle("b1", "K6-B", "1.0.0", "running"),
		vehicle("c1", "K6-C", "3.0.0", "running"), // 대상이 아닌 차종
	}}
	r, err := PlanRound("RUN", twoModelScenario(), snap)
	require.NoError(t, err)
	assert.Equal(t, "1.0.2", r.BaseVersion)
	assert.Equal(t, []string{"1.0.3", "1.0.4"}, r.Versions)
	assert.Equal(t, []string{"a1", "a2", "b1"}, r.VehicleIDs)
	assert.Equal(t, []RoundModel{
		{Model: "K6-A", Vehicles: 2, Versions: []string{"1.0.0", "1.0.2"}},
		{Model: "K6-B", Vehicles: 1, Versions: []string{"1.0.0"}},
	}, r.Models)

	_, err = PlanRound("RUN", twoModelScenario(), fleet.Snapshot{Vehicles: snap.Vehicles[:2]})
	assert.ErrorContains(t, err, "차종 K6-B의 켜진 차량이 없습니다")
	_, err = PlanRound("RUN", twoModelScenario(), fleet.Snapshot{Vehicles: []fleet.VehicleStatus{vehicle("x", "K6-A", "v1", "running")}})
	assert.ErrorContains(t, err, "지금 버전")
}

func TestRoundApply(t *testing.T) {
	r := Round{RunID: "RUN", BaseVersion: "1.0.2", Versions: []string{"1.0.3", "1.0.4"}}
	tpl := twoModelScenario()
	s := r.Apply(tpl)
	assert.Equal(t, "1.0.2", s.BaseVersion)
	assert.Equal(t, []string{"1.0.3", "1.0.4"}, s.TargetVersions())
	assert.Equal(t, "P1-K6-A-1.0.3-RUN", s.CampaignName(1, "K6-A", "1.0.3"))
	assert.Empty(t, s.Validate())
	assert.Equal(t, "9.0.0", tpl.Phases[0].Version, "받은 시나리오는 바꾸지 않는다")

	steady := scenario.Scenario{Kind: scenario.KindSteady, Steady: scenario.Steady{Versions: []string{"x", "y"}}}
	assert.Equal(t, []string{"1.0.3", "1.0.4"}, r.Apply(steady).Steady.Versions)
}

func TestPrepareRegistersSignedFirmware(t *testing.T) {
	rs, log, _ := newRounds(t, vehicle("a1", "K6-A", "1.0.0", "running"), vehicle("b1", "K6-B", "1.0.0", "running"))
	s, r, err := rs.Prepare(context.Background(), "RUN", twoModelScenario(), AutoRound{SizeMB: 1}, noLog)
	require.NoError(t, err)
	assert.Equal(t, []string{"register K6-A 1.0.1", "register K6-A 1.0.2", "register K6-B 1.0.1", "register K6-B 1.0.2"}, log.calls)
	assert.Equal(t, []int64{1, 2, 3, 4}, r.ArtifactIDs())
	assert.Equal(t, "P2-K6-B-1.0.2-RUN", s.CampaignName(2, "K6-B", "1.0.2"))

	saved, err := rs.Load("RUN")
	require.NoError(t, err)
	assert.Equal(t, r, saved)
	pending, _ := os.ReadFile(filepath.Join(rs.Dir, pendingFile))
	assert.Equal(t, "RUN\n", string(pending))
	_, err = os.Stat(filepath.Join(rs.Dir, "RUN", firmwareDir))
	assert.ErrorIs(t, err, os.ErrNotExist, "올린 펌웨어 파일은 io에서 지운다")

	// 정리가 끝나지 않았으면 다음 회차를 시작하지 않는다.
	_, _, err = rs.Prepare(context.Background(), "NEXT", twoModelScenario(), AutoRound{SizeMB: 1}, noLog)
	assert.ErrorIs(t, err, ErrRoundPending)
}

// readyLaterFleet은 앞 회차 정리로 다시 켜진 차량처럼 처음 읽을 때는 버전이 비어 있다.
type readyLaterFleet struct {
	*fakeRoundFleet
	reads int
}

func (f *readyLaterFleet) Status(ctx context.Context) (fleet.Snapshot, error) {
	f.reads++
	if f.reads == 1 {
		return fleet.Snapshot{Vehicles: []fleet.VehicleStatus{vehicle("a1", "K6-A", "", "running"), vehicle("b1", "K6-B", "", "running")}}, nil
	}
	return f.fakeRoundFleet.Status(ctx)
}

func TestPrepareWaitsForVersionsAfterReset(t *testing.T) {
	rs, _, _ := newRounds(t, vehicle("a1", "K6-A", "1.0.0", "running"), vehicle("b1", "K6-B", "1.0.0", "running"))
	f := &readyLaterFleet{fakeRoundFleet: rs.Fleet.(*fakeRoundFleet)}
	rs.Fleet, rs.VersionEvery = f, time.Millisecond

	_, r, err := rs.Prepare(context.Background(), "RUN", twoModelScenario(), AutoRound{SizeMB: 1}, noLog)
	require.NoError(t, err)
	assert.Equal(t, 2, f.reads)
	assert.Equal(t, "1.0.0", r.BaseVersion)
}

func TestPrepareRollsBackWhenRegistrationFails(t *testing.T) {
	rs, log, o := newRounds(t, vehicle("a1", "K6-A", "1.0.0", "running"), vehicle("b1", "K6-B", "1.0.0", "running"))
	// 앞 회차가 남긴 같은 차종·버전은 이 회차가 쓰지 않는다.
	o.have = []ota.Artifact{{Model: "K6-B", Version: "1.0.2", Status: "ACTIVE"}}
	_, _, err := rs.Prepare(context.Background(), "RUN", twoModelScenario(), AutoRound{SizeMB: 1}, noLog)
	require.ErrorContains(t, err, "K6-B-1.0.2.bin: 이미 서버에 있습니다")
	assert.Equal(t, []string{
		"register K6-A 1.0.1", "register K6-A 1.0.2", "register K6-B 1.0.1",
		"delete-artifact 1", "delete-artifact 2", "delete-artifact 3",
	}, log.calls)
	_, err = os.Stat(filepath.Join(rs.Dir, pendingFile))
	assert.ErrorIs(t, err, os.ErrNotExist, "모두 지웠으면 다음 회차를 막지 않는다")

	// 지우지 못하면 정리 대기로 남는다.
	o.delArtErr = map[int64]error{5: &ota.APIError{Status: 500}}
	_, _, err = rs.Prepare(context.Background(), "RUN2", twoModelScenario(), AutoRound{SizeMB: 1}, noLog)
	require.ErrorContains(t, err, "다음 회차를 막습니다")
	_, _, err = rs.Prepare(context.Background(), "RUN3", twoModelScenario(), AutoRound{SizeMB: 1}, noLog)
	assert.ErrorIs(t, err, ErrRoundPending)
}

func TestPrepareNeedsSignerAndEdge(t *testing.T) {
	rs, _, _ := newRounds(t, vehicle("a1", "K6-A", "1.0.0", "running"))
	rs.Edge = nil
	_, _, err := rs.Prepare(context.Background(), "RUN", twoModelScenario(), AutoRound{SizeMB: 1}, noLog)
	assert.ErrorContains(t, err, "Edge 토큰")
}
