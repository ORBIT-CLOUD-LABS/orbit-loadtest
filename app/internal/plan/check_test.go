package plan

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleetlayout"
)

// fakeState는 검사가 읽는 바깥 상태의 가짜다. 기본값은 모든 검사를 통과한다.
type fakeState struct {
	unsettled  string
	open       []string
	versions   []string
	server, io int
	serverErr  error
	// serverTarget은 서버 대상 차량 수를 물은 조건이다.
	serverTarget Target
}

func (f *fakeState) Unsettled(context.Context) (string, error)       { return f.unsettled, nil }
func (f *fakeState) OpenCampaigns(context.Context) ([]string, error) { return f.open, nil }
func (f *fakeState) CurrentVersions(context.Context, string, Target) ([]string, error) {
	return f.versions, nil
}
func (f *fakeState) ServerTargetCount(_ context.Context, t Target) (int, error) {
	f.serverTarget = t
	return f.server, f.serverErr
}
func (f *fakeState) IOTargetCount(context.Context, string, Target) (int, error) { return f.io, nil }

func testLayout() *fleetlayout.Layout {
	model := func(name string) fleetlayout.Model {
		return fleetlayout.Model{Model: name, HWVersions: []string{"HW1", "HW2"}, Factories: []string{"F1", "F2"}, InitialVersions: []string{"1.0.0", "1.1.0"}}
	}
	return &fleetlayout.Layout{Version: 1, Fleets: []fleetlayout.Fleet{
		{ID: "fleet-five-models", Title: "FiveModels", Region: "KR",
			Models: []fleetlayout.Model{model("SONATA"), model("AVANTE"), model("GRANDEUR"), model("TUCSON"), model("CASPER")}},
		{ID: "fleet-porter", Title: "Porter", Region: "KR", Models: []fleetlayout.Model{model("PORTER")}},
	}}
}

func testConfig() Config {
	return Config{
		Limits: map[string]float64{
			catalog.ParamVehicles: 2000, catalog.ParamDurationSec: 600, catalog.ParamPhases: 10,
			catalog.ParamMaxTargets: 1, ParamFirmwareSizeMB: 100,
		},
		MaxConsecutive: 2,
		Trial:          TrialConfig{Vehicles: 100, FaultDurationSec: 60},
	}
}

type fixture struct {
	checker Checker
	state   *fakeState
	sub     Submission
	history []Combo
}

// newFixture는 검사를 모두 통과하는 카나리 계획(testdata/canary.json)과 상태다.
// verified면 목록 항목을 모두 `검증됨`으로 바꿔 신규 실행이 아니게 한다.
func newFixture(t *testing.T, verified bool) *fixture {
	t.Helper()
	cat, err := catalog.Seed()
	require.NoError(t, err)
	if verified {
		for i := range cat.Items {
			cat.Items[i].Status = catalog.StatusVerified
		}
	}
	layout := testLayout()
	require.Empty(t, layout.Validate(cat))
	sub, err := Load("testdata/canary.json", catalog.AuthorClaude)
	require.NoError(t, err)
	st := &fakeState{versions: []string{"1.0.0", "1.1.0"}, server: 1000, io: 1000}
	return &fixture{
		checker: Checker{Catalog: cat, Layout: layout, State: st, Config: testConfig()},
		state:   st,
		sub:     sub,
	}
}

func (f *fixture) check() Result {
	return f.checker.Check(context.Background(), f.sub, f.history)
}

func TestCheckPassesValidPlan(t *testing.T) {
	f := newFixture(t, true)
	res := f.check()

	require.True(t, res.OK(), res.Problems)
	r := res.Run
	assert.Equal(t, "canary-phased", r.ScenarioType)
	assert.Equal(t, "fleet-porter", r.Fleet, "카나리 단계 배포는 차종 1개 묶음을 쓴다")
	assert.Equal(t, 1000, r.TargetVehicles, "PORTER 2,000대 가운데 HW1")
	assert.Equal(t, 1000, r.Vehicles)
	assert.False(t, r.Trial())
	assert.Equal(t, 120.0, r.Fault.Values[catalog.ParamDurationSec])
	assert.Equal(t, f.sub.Raw, r.Raw)
	assert.Contains(t, res.Message(), "고른 이유: 지난 회차")
}

func TestCheckShrinksRunThatUsesNewItems(t *testing.T) {
	f := newFixture(t, false) // 시드 항목은 모두 `신규`다
	res := f.check()

	require.True(t, res.OK(), res.Problems)
	r := res.Run
	assert.True(t, r.Trial())
	assert.ElementsMatch(t, []string{"scenario-canary-phased", "fleet-porter", "fault-nginx-stop"}, r.TrialItems)
	assert.Equal(t, 1000, r.TargetVehicles)
	assert.Equal(t, 100, r.Vehicles)
	assert.Equal(t, 60.0, r.Fault.Values[catalog.ParamDurationSec])
	assert.Equal(t, 120.0, f.sub.Plan.Faults[0].Values[catalog.ParamDurationSec], "계획 자체는 바꾸지 않는다")
	assert.Contains(t, res.Message(), "줄여 실행합니다")
}

func TestCheckRejects(t *testing.T) {
	cases := []struct {
		name  string
		edit  func(f *fixture)
		check CheckID
		want  string
	}{
		// 1. 목록
		{"목록에 없는 장애", func(f *fixture) { f.sub.Plan.Faults[0].Item = "fault-rm-rf" }, CheckCatalog, "목록에 없는 항목 fault-rm-rf"},
		{"사용 안 함 항목", func(f *fixture) {
			_, err := f.checker.Catalog.Disable("fault-nginx-stop", "사람을 불렀다", f.sub.SubmittedAt)
			require.NoError(t, err)
		}, CheckCatalog, "사용 안 함"},
		{"사용 안 함 차량 묶음", func(f *fixture) {
			_, err := f.checker.Catalog.Disable("fleet-porter", "io 부족", f.sub.SubmittedAt)
			require.NoError(t, err)
		}, CheckCatalog, "차량 묶음: 항목 fleet-porter는 사용 안 함"},
		{"시나리오 자리에 장애", func(f *fixture) { f.sub.Plan.Scenario.Item = "fault-nginx-stop" }, CheckCatalog, "시나리오가 아닙니다"},
		{"항목에 없는 장애 대상", func(f *fixture) { f.sub.Plan.Faults[0].Targets = []string{"fw-1:nginx"} }, CheckCatalog, "항목에 없는 대상 fw-1:nginx"},
		{"장애 대상 수 초과", func(f *fixture) {
			f.sub.Plan.Faults[0].Targets = []string{"rp-cdn-1:nginx", "rp-ota-1:nginx"}
		}, CheckCatalog, "대상은 1개까지"},
		{"장애 스크립트가 받는 대상 수 초과", func(f *fixture) {
			// 목록 검사를 거치지 않고 maxTargets가 2인 항목이 와도 장애 스크립트가 받는 1개까지만 고른다
			f.checker.Catalog.Items[indexOf(t, f.checker.Catalog, "fault-nginx-stop")].Fault.MaxTargets = 2
			f.sub.Plan.Faults[0].Targets = []string{"rp-cdn-1:nginx", "rp-ota-1:nginx"}
		}, CheckCatalog, "대상은 1개까지 고릅니다(2개)"},
		{"장애 길이 범위 밖", func(f *fixture) { f.sub.Plan.Faults[0].Values["durationSec"] = 30 }, CheckCatalog, "durationSec 30는 항목 범위 60~300 밖"},
		{"장애 길이 안 고름", func(f *fixture) { f.sub.Plan.Faults[0].Values = nil }, CheckCatalog, "값 durationSec를 고르지 않았습니다"},
		{"장애 시각 범위 밖", func(f *fixture) { f.sub.Plan.Faults[0].At = 45 }, CheckCatalog, "시각 45분: 항목 범위 5~30분 밖"},
		{"단계 수 범위 밖", func(f *fixture) { f.sub.Plan.Scenario.Values["phases"] = 8 }, CheckCatalog, "phases 8는 항목 범위 2~4 밖"},
		{"묶음에 없는 차종", func(f *fixture) { f.sub.Plan.Scenario.Target.Models = []string{"SONATA"} }, CheckCatalog, "차종 SONATA는 시나리오가 쓰는 차량 묶음 fleet-porter에 없습니다"},
		{"고른 이유 없음", func(f *fixture) { f.sub.Plan.Reason = " " }, CheckCatalog, "고른 이유가 없습니다"},
		{"펌웨어 크기 없음", func(f *fixture) { f.sub.Plan.Scenario.FirmwareSizeMB = 0 }, CheckCatalog, "펌웨어 크기는 1MB 이상이어야 합니다(0)"},
		// 2. 대상 차량 수
		{"대상 0대", func(f *fixture) { f.sub.Plan.Scenario.Target.HWVersions = []string{"HW9"} }, CheckTargetCount, "대상 조건에 맞는 차량이 없습니다"},
		{"대상 상한 초과", func(f *fixture) { f.checker.Config.Limits[catalog.ParamVehicles] = 500 }, CheckTargetCount, "대상 차량 1000대가 상한 500대를 넘습니다"},
		{"묶음 구성 없음", func(f *fixture) { f.checker.Layout.Fleets = f.checker.Layout.Fleets[:1] }, CheckTargetCount, "fleet-porter의 구성이 없습니다"},
		{"묶음 구성이 목록과 어긋남", func(f *fixture) {
			f.checker.Layout.Fleets[1].Models[0].Factories = []string{"F1", "F2", "F3"}
		}, CheckTargetCount, "fleet-porter의 구성이 목록과 맞지 않습니다"},
		// 3. 버전
		{"목표 버전이 낮음", func(f *fixture) { f.state.versions = []string{"1.0.0", "2.0.0"} }, CheckVersion, "목표 버전 2.0.0가 대상 차량의 지금 버전 2.0.0보다 높지 않습니다"},
		{"목표 버전 없음", func(f *fixture) { f.sub.Plan.Scenario.Version = "" }, CheckVersion, "목표 버전이 없습니다"},
		// 4. 장애 하나
		{"장애 둘", func(f *fixture) {
			f.sub.Plan.Faults = append(f.sub.Plan.Faults, FaultChoice{Item: "fault-pod-delete", Targets: []string{"ota-main/traefik"}, At: 10})
		}, CheckSingleFault, "장애는 하나입니다(2개)"},
		// 5. 안전 한도
		{"펌웨어 크기 초과", func(f *fixture) { f.sub.Plan.Scenario.FirmwareSizeMB = 500 }, CheckSafety, "firmwareSizeMb 500가 안전 한도 100를 넘습니다"},
		{"장애 길이 한도 초과", func(f *fixture) { f.checker.Config.Limits[catalog.ParamDurationSec] = 90 }, CheckSafety, "durationSec 120가 안전 한도 90를 넘습니다"},
		{"한도 없는 값", func(f *fixture) { delete(f.checker.Config.Limits, catalog.ParamPhases) }, CheckSafety, "phases의 안전 한도가 정해지지 않았습니다"},
		// 6. 앞 회차 잔잔함
		{"앞 회차가 덜 끝남", func(f *fixture) { f.state.unsettled = "받는 중 차량 12대" }, CheckQuiet, "잔잔해지지 않았습니다: 받는 중 차량 12대"},
		// 7. 남은 캠페인
		{"활성 캠페인 남음", func(f *fixture) { f.state.open = []string{"P1-PORTER-2.0.0"} }, CheckCampaigns, "P1-PORTER-2.0.0"},
		// 8. 카나리 서버·io 대상 차량 수
		{"서버와 io 수 다름", func(f *fixture) { f.state.server = 900 }, CheckCanaryCount, "서버에 등록된 대상 차량 900대와 io에 켜진 대상 차량 1000대가 다릅니다"},
		{"서버 수를 읽지 못함", func(f *fixture) { f.state.serverErr = errors.New("404") }, CheckCanaryCount, "서버의 대상 차량 수 확인 실패: 404"},
		// 9. 같은 조합 연속
		{"같은 조합 연속 상한", func(f *fixture) {
			f.history = []Combo{{Scenario: "scenario-full-rollout"}, f.sub.Plan.Combo(), f.sub.Plan.Combo()}
		}, CheckConsecutive, "3번 연속 고릅니다(상한 2번)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, true)
			tc.edit(f)
			res := f.check()

			assert.False(t, res.OK())
			assert.Nil(t, res.Run)
			require.NotEmpty(t, res.Problems)
			var got []string
			for _, p := range res.Problems {
				if p.Check == tc.check {
					got = append(got, p.Message)
				}
			}
			require.NotEmpty(t, got, "검사 %s에 걸려야 한다: %v", tc.check, res.Problems)
			assert.Contains(t, strings.Join(got, "\n"), tc.want)
			assert.Contains(t, res.Message(), "실행 안 함")
			assert.Contains(t, res.Message(), "["+tc.check.Label()+"]")
		})
	}
}

func TestCanaryCountIsCheckedOnlyForCanary(t *testing.T) {
	f := newFixture(t, true)
	f.state.server = 0
	f.state.versions = []string{"1.0.0"}
	f.sub.Plan.Scenario = ScenarioChoice{
		Item: "scenario-full-rollout", Version: "2.0.0", FirmwareSizeMB: 50,
		Target: Target{Models: []string{"SONATA", "AVANTE"}},
	}
	res := f.check()

	require.True(t, res.OK(), res.Problems)
	assert.Equal(t, "fleet-five-models", res.Run.Fleet, "전체 일괄 배포는 차종 5개 묶음을 쓴다")
	assert.Equal(t, 800, res.Run.TargetVehicles)
}

func TestCanaryServerCountAsksFleetModelsWhenTargetHasNone(t *testing.T) {
	f := newFixture(t, true)
	f.sub.Plan.Scenario.Target.Models = nil
	require.True(t, f.check().OK())
	assert.Equal(t, []string{"PORTER"}, f.state.serverTarget.Models, "묶음의 차종으로 채워 묻는다")
	assert.Equal(t, []string{"HW1"}, f.state.serverTarget.HWVersions)
	assert.Nil(t, f.sub.Plan.Scenario.Target.Models, "계획 자체는 바꾸지 않는다")
}

func TestConsecutiveLimitSkipsHumanPlans(t *testing.T) {
	f := newFixture(t, true)
	f.sub.Author = catalog.AuthorHuman
	f.history = []Combo{f.sub.Plan.Combo(), f.sub.Plan.Combo(), f.sub.Plan.Combo()}
	assert.True(t, f.check().OK())

	f.sub.Author = catalog.AuthorClaude
	f.history = []Combo{f.sub.Plan.Combo(), {Scenario: "scenario-full-rollout"}, f.sub.Plan.Combo()}
	assert.True(t, f.check().OK(), "끊긴 연속은 세지 않는다")
}

func TestTrialWithoutShrinkConfigIsRejected(t *testing.T) {
	f := newFixture(t, false)
	f.checker.Config.Trial = TrialConfig{}
	res := f.check()
	require.False(t, res.OK())
	assert.Contains(t, res.Message(), "줄여 실행할 차량 수·장애 길이가 정해지지 않았습니다")
}

func TestProblemsComeInCheckOrder(t *testing.T) {
	f := newFixture(t, true)
	f.state.open = []string{"X"}
	f.state.unsettled = "VIP"
	f.sub.Plan.Scenario.FirmwareSizeMB = 500
	f.state.versions = []string{"9.0.0"}
	res := f.check()

	var got []CheckID
	for _, p := range res.Problems {
		got = append(got, p.Check)
	}
	assert.Equal(t, []CheckID{CheckVersion, CheckSafety, CheckQuiet, CheckCampaigns}, got)
}

func indexOf(t *testing.T, c *catalog.Catalog, id string) int {
	t.Helper()
	for i, it := range c.Items {
		if it.ID == id {
			return i
		}
	}
	t.Fatalf("목록에 %s가 없다", id)
	return -1
}
