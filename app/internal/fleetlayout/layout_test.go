package fleetlayout

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
)

func load(t *testing.T) (*Layout, *catalog.Catalog) {
	t.Helper()
	l, err := Load("testdata/layout.json")
	require.NoError(t, err)
	c, err := catalog.Seed()
	require.NoError(t, err)
	return l, c
}

func fleetItem(t *testing.T, c *catalog.Catalog, id string) catalog.Fleet {
	t.Helper()
	it, ok := c.Find(id)
	require.True(t, ok)
	return *it.Fleet
}

func TestExampleLayoutMatchesSeedFleets(t *testing.T) {
	l, c := load(t)
	assert.Empty(t, l.Validate(c))
}

func TestGroupsSplitModelEvenlyAcrossCombos(t *testing.T) {
	l, c := load(t)
	f, ok := l.Find("fleet-porter")
	require.True(t, ok)

	groups, err := f.Groups(fleetItem(t, c, "fleet-porter"))
	require.NoError(t, err)
	require.Len(t, groups, 8) // HW 2 × 공장 2 × 시작 버전 2
	total := 0
	for _, g := range groups {
		assert.Equal(t, "PORTER", g.Model)
		assert.Equal(t, "KR", g.Region)
		assert.Equal(t, 250, g.Count)
		total += g.Count
	}
	assert.Equal(t, 2000, total)
}

func TestSpecsMakeOneBatchPerInitialVersion(t *testing.T) {
	l, c := load(t)
	f, _ := l.Find("fleet-five-models")

	specs, err := f.Specs(fleetItem(t, c, "fleet-five-models"))
	require.NoError(t, err)
	require.Len(t, specs, 2)
	for i, s := range specs {
		assert.Equal(t, []string{"FiveModels1", "FiveModels2"}[i], s.Title)
		assert.Equal(t, []string{"1.0.0", "1.1.0"}[i], s.InitialVersion)
		assert.Equal(t, 1000, s.Count)
		assert.Len(t, s.Mix, 20)             // 차종 5 × HW 2 × 공장 2
		assert.Equal(t, 5, s.Mix[0].Percent) // 50대 / 1,000대
		assert.Empty(t, s.Latitude, "위치는 도시마다 퍼뜨린다")
		assert.Equal(t, fleet.LocationFixed, s.LocationMode, "위치 모드를 비우면 fixed")
		assert.Empty(t, s.RoamSpeedKMH)
	}
}

func TestSpecsLaunchRoamBatches(t *testing.T) {
	l, c := load(t)
	f, _ := l.Find("fleet-porter")

	specs, err := f.Specs(fleetItem(t, c, "fleet-porter"))
	require.NoError(t, err)
	require.Len(t, specs, 2)
	for _, s := range specs {
		assert.Equal(t, fleet.LocationRoam, s.LocationMode)
		assert.Equal(t, "60", s.RoamSpeedKMH)
	}
}

// Parse를 거치지 않은 구성도 fleet.Spec이 받는 wander로 띄우지 않는다.
func TestSpecsRejectLocationModeWithoutParse(t *testing.T) {
	l, c := load(t)
	f, _ := l.Find("fleet-porter")
	f.Launch.LocationMode = fleet.LocationWander

	_, err := f.Specs(fleetItem(t, c, "fleet-porter"))
	assert.ErrorContains(t, err, `위치 모드는 fixed, roam 중 하나입니다: "wander"`)
}

func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Layout)
		want string
	}{
		{"목록에 없는 묶음", func(l *Layout) { l.Fleets[0].ID = "fleet-x" }, "목록에 없는 차량 묶음 fleet-x"},
		{"구성 없는 묶음", func(l *Layout) { l.Fleets = l.Fleets[:1] }, "fleet-porter의 구성이 없습니다"},
		{"목록에 없는 차종", func(l *Layout) { l.Fleets[1].Models[0].Model = "BONGO" }, "목록의 묶음에 없는 차종 BONGO"},
		{"빈 값", func(l *Layout) { l.Fleets[1].Models[0].Factories = nil }, "공장 값이 비어 있습니다"},
		{"나누어떨어지지 않음", func(l *Layout) {
			l.Fleets[1].Models[0].HWVersions = []string{"HW1", "HW2", "HW3"}
		}, "조합 12개로 나누어떨어지지 않습니다"},
		{"지역 없음", func(l *Layout) { l.Fleets[0].Region = "" }, "지역이 없습니다"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l, c := load(t)
			tc.edit(l)
			assert.Contains(t, strings.Join(l.Validate(c), "\n"), tc.want)
		})
	}
}

func TestSpecsRejectNonIntegerPercent(t *testing.T) {
	l, c := load(t)
	f, _ := l.Find("fleet-porter")
	f.Models[0].HWVersions = []string{"HW1", "HW2", "HW3", "HW4", "HW5", "HW6", "HW7", "HW8"}
	f.Models[0].Factories = []string{"F1"}
	f.Models[0].InitialVersions = []string{"1.0.0"}

	_, err := f.Specs(fleetItem(t, c, "fleet-porter")) // 250대 / 2,000대 = 12.5%
	assert.ErrorContains(t, err, "정수 비율이 아닙니다")
}

func TestFleetOfMatchesTitleAndNumberOnly(t *testing.T) {
	l, _ := load(t)
	for batch, want := range map[string]string{
		"1216-1-Porter1":     "fleet-porter",
		"1216-3-FiveModels2": "fleet-five-models",
		"1216-2-Porter":      "",
		"1216-2-PorterX1":    "",
		"1216-2-manual":      "",
		"Porter1":            "",
	} {
		got, ok := l.FleetOf(batch)
		assert.Equal(t, want, got, batch)
		assert.Equal(t, want != "", ok, batch)
	}
}

func TestParseRejectsUnknownFields(t *testing.T) {
	_, err := Parse(strings.NewReader(`{"version":1,"fleets":[],"extra":1}`))
	assert.Error(t, err)
}

func TestParseChecksLocationMode(t *testing.T) {
	parse := func(launch string) error {
		_, err := Parse(strings.NewReader(`{"version":1,"fleets":[{"id":"fleet-porter","launch":` + launch + `}]}`))
		return err
	}
	for _, ok := range []string{`{}`, `{"locationMode":"fixed"}`, `{"locationMode":"roam"}`, `{"locationMode":"roam","roamSpeedKmh":"60"}`} {
		assert.NoError(t, parse(ok), ok)
	}
	for launch, want := range map[string]string{
		`{"locationMode":"wander"}`:                     `위치 모드는 fixed, roam 중 하나입니다: "wander"`,
		`{"locationMode":"ROAM"}`:                       `위치 모드는 fixed, roam 중 하나입니다: "ROAM"`,
		`{"roamSpeedKmh":"60"}`:                         "roam 속도는 위치 모드가 roam일 때만 넣습니다",
		`{"locationMode":"fixed","roamSpeedKmh":"60"}`:  "roam 속도는 위치 모드가 roam일 때만 넣습니다",
		`{"locationMode":"roam","roamSpeedKmh":"fast"}`: `roam 속도는 0보다 큰 숫자입니다: "fast"`,
		`{"locationMode":"roam","roamSpeedKmh":"0"}`:    `roam 속도는 0보다 큰 숫자입니다: "0"`,
		`{"locationMode":"roam","roamSpeedKmh":"-5"}`:   `roam 속도는 0보다 큰 숫자입니다: "-5"`,
	} {
		err := parse(launch)
		assert.ErrorContains(t, err, "차량 묶음 fleet-porter: "+want, launch)
	}
}
