package settle

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleetlayout"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/plan"
)

type fakeFleet struct {
	snap fleet.Snapshot
	err  error
}

func (f fakeFleet) Status(context.Context) (fleet.Snapshot, error) { return f.snap, f.err }

type fakeProm map[string][]grafana.PromSample

func (f fakeProm) PromInstant(_ context.Context, q string, _ time.Time) ([]grafana.PromSample, error) {
	if q == "broken" {
		return nil, errors.New("down")
	}
	return f[q], nil
}

type fakeOTA []ota.Campaign

func (f fakeOTA) Campaigns(context.Context, string) ([]ota.Campaign, error) { return f, nil }
func (f fakeOTA) TargetVehicleCount(context.Context, ota.Target) (int64, error) {
	return 0, errors.New("쓰지 않음")
}

func num(v float64) *float64 { return &v }

var layout = &fleetlayout.Layout{Fleets: []fleetlayout.Fleet{
	{ID: "fleet-porter", Title: "Porter"},
	{ID: "fleet-five-models", Title: "FiveModels"},
}}

func TestUnsettledCollectsUpdatingVehiclesAndRuleViolations(t *testing.T) {
	c := Checker{
		Fleet: fakeFleet{snap: fleet.Snapshot{Vehicles: []fleet.VehicleStatus{
			{ID: "a", Container: "running", Status: "DOWNLOADING"},
			{ID: "b", Container: "running", Status: "IDLE"},
			{ID: "c", Container: "exited", Status: "INSTALLING"}, // 꺼진 차량은 세지 않는다
		}}},
		Prom: fakeProm{
			"pods": {{Metric: map[string]string{"namespace": "ota"}, Value: 2}, {Metric: map[string]string{"namespace": "cdn"}, Value: 3}},
			"vip":  {{Value: 1}},
		},
		Rules: []Rule{
			{Name: "파드 수", Query: "pods", Min: num(3)},
			{Name: "VIP 주인", Query: "vip", Min: num(1), Max: num(1)},
			{Name: "DB 연결", Query: "db", Max: num(50)},
		},
	}
	reason, err := c.Unsettled(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "받는 중인 차량 1대; 파드 수{namespace=ota}: 2 < 최소 3; DB 연결: 값 없음", reason)
}

func TestUnsettledEmptyWhenCalm(t *testing.T) {
	c := Checker{
		Fleet: fakeFleet{snap: fleet.Snapshot{Vehicles: []fleet.VehicleStatus{{Container: "running", Status: "IDLE"}}}},
		Prom:  fakeProm{"vip": {{Value: 1}}},
		Rules: []Rule{{Name: "VIP 주인", Query: "vip", Min: num(1)}},
	}
	reason, err := c.Unsettled(context.Background())
	require.NoError(t, err)
	assert.Empty(t, reason)
}

func TestUnsettledFailsWhenItCannotRead(t *testing.T) {
	_, err := Checker{Fleet: fakeFleet{err: errors.New("ssh")}}.Unsettled(context.Background())
	assert.ErrorContains(t, err, "io 차량 현황")

	_, err = Checker{Fleet: fakeFleet{}, Rules: []Rule{{Name: "x", Query: "q", Min: num(0)}}}.Unsettled(context.Background())
	assert.ErrorContains(t, err, "Grafana 토큰")

	_, err = Checker{Fleet: fakeFleet{}, Prom: fakeProm{}, Rules: []Rule{{Name: "x", Query: "broken", Min: num(0)}}}.Unsettled(context.Background())
	assert.ErrorContains(t, err, "잔잔함 규칙 x 조회")
}

func TestOpenCampaignsListsActiveAndPaused(t *testing.T) {
	c := Checker{OTA: fakeOTA{
		{Name: "a", Status: ota.StatusActive}, {Name: "b", Status: ota.StatusInactive}, {Name: "c", Status: ota.StatusPaused},
	}}
	names, err := c.OpenCampaigns(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "c"}, names)
}

func TestFleetCountsOnlyVehiclesOfThatFleet(t *testing.T) {
	c := Checker{Layout: layout, Fleet: fakeFleet{snap: fleet.Snapshot{Vehicles: []fleet.VehicleStatus{
		{Batch: "1216-1-Porter1", Container: "running", Model: "PORTER", CurrentVersion: "1.1.0"},
		{Batch: "1216-1-Porter2", Container: "exited", Model: "PORTER", CurrentVersion: "1.0.0"},
		{Batch: "1216-2-FiveModels1", Container: "running", Model: "SONATA", CurrentVersion: "2.0.0"},
		{Batch: "1216-3-manual", Container: "running", Model: "PORTER", CurrentVersion: "3.0.0"},
	}}}}
	ctx := context.Background()

	versions, err := c.CurrentVersions(ctx, "fleet-porter", plan.Target{})
	require.NoError(t, err)
	assert.Equal(t, []string{"1.0.0", "1.1.0"}, versions)

	n, err := c.IOTargetCount(ctx, "fleet-porter", plan.Target{})
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	n, err = c.IOTargetCount(ctx, "fleet-porter", plan.Target{CurrentVersionMax: "1.0.5"})
	require.NoError(t, err)
	assert.Zero(t, n)
}

// otaServer는 대상 차량 수 조회에 차종별 수로 답하는 OTA 서버다. status가 0이 아니면 그 상태로 실패한다.
func otaServer(t *testing.T, counts map[string]int, status int, code string) ota.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != 0 {
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"isSuccess":false,"code":%q,"message":"x"}`, code)
			return
		}
		assert.Equal(t, []string{"HW1"}, r.URL.Query()["hwVersions"])
		_, _ = fmt.Fprintf(w, `{"isSuccess":true,"code":"OK","data":{"vehicleCount":%d}}`, counts[r.URL.Query().Get("model")])
	}))
	t.Cleanup(srv.Close)
	return ota.Client{BaseURL: srv.URL, Token: "tok"}
}

func TestServerTargetCountAddsEachModel(t *testing.T) {
	c := Checker{OTA: otaServer(t, map[string]int{"PORTER": 300, "SONATA": 200}, 0, "")}
	n, err := c.ServerTargetCount(context.Background(), plan.Target{Models: []string{"PORTER", "SONATA"}, HWVersions: []string{"HW1"}})
	require.NoError(t, err)
	assert.Equal(t, 500, n)

	n, err = c.ServerTargetCount(context.Background(), plan.Target{Models: []string{"PORTER", "PORTER"}, HWVersions: []string{"HW1"}})
	require.NoError(t, err)
	assert.Equal(t, 300, n, "같은 차종이 두 번 적혀도 한 번만 센다")

	_, err = c.ServerTargetCount(context.Background(), plan.Target{})
	require.Error(t, err, "차종이 없으면 세지 않는다")
	assert.NotErrorIs(t, err, ErrNoServerCount)
}

func TestServerTargetCountWithoutAPI(t *testing.T) {
	target := plan.Target{Models: []string{"PORTER"}, HWVersions: []string{"HW1"}}
	for name, c := range map[string]Checker{
		"404":             {OTA: otaServer(t, nil, http.StatusNotFound, "RESOURCE_NOT_FOUND")},
		"v2.8.0 전 서버 400": {OTA: otaServer(t, nil, http.StatusBadRequest, "INVALID_INPUT")},
	} {
		_, err := c.ServerTargetCount(context.Background(), target)
		assert.ErrorIs(t, err, ErrNoServerCount, name)
		assert.Contains(t, err.Error(), "OTA 서버", "서버 응답을 남겨 잘못 가른 경우를 알아볼 수 있게 한다")
	}

	_, err := Checker{OTA: otaServer(t, nil, http.StatusForbidden, "FORBIDDEN")}.ServerTargetCount(context.Background(), target)
	assert.ErrorIs(t, err, ErrServerCountRefused, "권한 부족처럼 기다려도 풀리지 않는 거절")
	assert.NotErrorIs(t, err, ErrNoServerCount)

	_, err = Checker{OTA: otaServer(t, nil, http.StatusInternalServerError, "INTERNAL_ERROR")}.ServerTargetCount(context.Background(), target)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNoServerCount, "서버 오류는 API가 없는 것과 다르다")
	assert.NotErrorIs(t, err, ErrServerCountRefused, "서버 오류는 잠깐일 수 있다")
}

func TestValidateRules(t *testing.T) {
	assert.NoError(t, ValidateRules([]Rule{{Name: "a", Query: "q", Max: num(1)}}))
	err := ValidateRules([]Rule{
		{Name: "a", Query: "q"},
		{Name: "a", Query: "q", Min: num(2), Max: num(1)},
		{Query: ""},
	})
	assert.ErrorContains(t, err, "기준 값")
	assert.ErrorContains(t, err, "두 번")
	assert.ErrorContains(t, err, "min 2가 max 1보다")
	assert.ErrorContains(t, err, "조회식이 없습니다")
}
