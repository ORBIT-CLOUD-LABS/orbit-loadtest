package catalog

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var kst = time.FixedZone("KST", 9*3600)

func testConfig() Config {
	return Config{
		MaxAddsPerDay: 3,
		Limits: map[string]float64{
			ParamDurationSec: 600, ParamVehicles: 2000, ParamDelayMS: 5000, ParamLossPercent: 30,
			ParamRateKbit: 1e6, ParamPhases: 10, ParamOverlapPercent: 100, ParamMaxTargets: 1,
		},
		Location: kst,
	}
}

var testNow = time.Date(2026, 12, 17, 10, 0, 0, 0, kst)

// nginxRequest는 검사를 통과하는 요청이다. 각 테스트가 한 곳만 바꿔 걸리게 한다.
const nginxRequest = `{
  "id": "fault-rp-cdn-nginx-long",
  "kind": "fault",
  "reason": "지난 회차에 rp-cdn nginx 60초 멈춤이 바로 넘어갔다. 길게 멈추면 Sub가 버티는지 본다",
  "fault": {
    "part": "infra.service-stop",
    "targets": ["rp-cdn-1:nginx", "rp-cdn-2:nginx"],
    "maxTargets": 1,
    "values": {"durationSec": {"min": 300, "max": 600}},
    "at": {"from": "progress", "min": 20, "max": 60},
    "recovery": "recovery.service-start"
  }
}`

func parse(t *testing.T, s string) Request {
	t.Helper()
	req, err := ParseRequest(strings.NewReader(s))
	require.NoError(t, err)
	return req
}

func TestAddAcceptsValidRequestAsNew(t *testing.T) {
	c := seedCatalog(t)
	ev := c.Add(parse(t, nginxRequest), testConfig(), testNow)

	require.Equal(t, EventAdded, ev.Kind, ev.Problems)
	it, err := c.Usable("fault-rp-cdn-nginx-long")
	require.NoError(t, err)
	assert.Equal(t, StatusNew, it.Status)
	assert.Equal(t, AuthorClaude, it.Author)
	assert.Equal(t, testNow, it.AddedAt)
	assert.Contains(t, ev.Message(), "추가한 이유: 지난 회차에")
	assert.Empty(t, c.Validate())
}

func TestParseRequestRejectsFieldsTheServerOwns(t *testing.T) {
	for _, field := range []string{`"status": "verified"`, `"author": "human"`, `"recoveries": []`} {
		s := strings.Replace(nginxRequest, `"kind": "fault",`, `"kind": "fault", `+field+`,`, 1)
		_, err := ParseRequest(strings.NewReader(s))
		assert.Error(t, err, field)
	}
	_, err := ParseRequest(strings.NewReader(nginxRequest + `{}`))
	assert.Error(t, err)
}

func TestAddRejects(t *testing.T) {
	cases := []struct {
		name, from, to, want string
	}{
		{"코드에 없는 부품", `"part": "infra.service-stop"`, `"part": "infra.rm-rf"`, `코드에 없는 부품 "infra.rm-rf"`},
		{"복구 짝 없음", `"recovery": "recovery.service-start"`, `"recovery": ""`, "복구 짝이 없습니다"},
		{"복구 짝 바꾸기", `"recovery": "recovery.service-start"`, `"recovery": "recovery.vm-start"`, "복구 목록은 이 경로로 바꾸지 않습니다"},
		{"복구 동작을 장애로", `"part": "infra.service-stop"`, `"part": "recovery.service-start"`, "복구 목록은 사람만 코드로 더합니다"},
		{"Main과 Sub 함께", `"maxTargets": 1`, `"maxTargets": 2`, "같은 쌍(rp-cdn)의 Main과 Sub"},
		{"장애 스크립트가 받는 대상 수 초과", `"maxTargets": 1`, `"maxTargets": 2`, "maxTargets)는 1~1입니다"},
		{"손대지 않는 대상", `"rp-cdn-2:nginx"`, `"vault:nginx"`, "vault:nginx는 손대지 않는 대상"},
		{"astra 호스트", `"rp-cdn-2:nginx"`, `"astra:nginx"`, "astra:nginx는 손대지 않는 대상"},
		{"목록에 없는 대상", `"rp-cdn-2:nginx"`, `"rp-cdn-3:nginx"`, `대상 목록에 없는 "rp-cdn-3:nginx"`},
		{"대상 갈래가 다름", `"rp-cdn-2:nginx"`, `"rp-cdn-2"`, "rp-cdn-2는 서비스 멈춤 대상이 아닙니다"},
		{"안전 한도 넘음", `"max": 600}`, `"max": 601}`, "안전 한도 600를 넘습니다"},
		{"코드 범위 밖 시점", `"min": 20, "max": 60`, `"min": 20, "max": 120`, "시점(%)는 0~100 안이어야"},
		{"모르는 값", `"durationSec"`, `"lossPercent"`, "값 lossPercent를 받지 않습니다"},
		{"시점 없음", `"at": {"from": "progress", "min": 20, "max": 60},`, ``, "시점(at)이 없습니다"},
		{"ID 형식", `"id": "fault-rp-cdn-nginx-long"`, `"id": "Fault/../x"`, "영문 소문자"},
		{"이미 있는 ID", `"id": "fault-rp-cdn-nginx-long"`, `"id": "fault-nginx-stop"`, "항목 ID fault-nginx-stop가 이미 있습니다"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := strings.Replace(nginxRequest, tc.from, tc.to, 1)
			require.NotEqual(t, nginxRequest, s)
			c := seedCatalog(t)
			n := len(c.Items)
			ev := c.Add(parse(t, s), testConfig(), testNow)
			require.Equal(t, EventRejected, ev.Kind)
			assert.Len(t, c.Items, n)
			assert.Contains(t, ev.Message(), tc.want)
		})
	}
}

func TestAddRejectsMissingReason(t *testing.T) {
	req := parse(t, nginxRequest)
	req.Reason = " "
	ev := seedCatalog(t).Add(req, testConfig(), testNow)
	assert.Contains(t, ev.Problems, "추가하는 이유가 없습니다")
}

func TestAddChecksMaxTargetsAgainstSafetyLimit(t *testing.T) {
	// maxTargets는 코드가 1까지로 막으므로(MaxInfraFaultTargets) 안전 한도를 0으로 낮춰 본다
	s := `{"id": "fault-fw-poweroff", "kind": "fault", "reason": "방화벽 VM",
	  "fault": {"part": "infra.vm-poweroff", "targets": ["fw-1"], "maxTargets": 1,
	    "values": {"durationSec": {"min": 60, "max": 60}}, "at": {"from": "start", "min": 5, "max": 5},
	    "recovery": "recovery.vm-start"}}`
	cfg := testConfig()
	cfg.Limits[ParamMaxTargets] = 0
	ev := seedCatalog(t).Add(parse(t, s), cfg, testNow)
	assert.Contains(t, ev.Problems, "장애: 값 maxTargets 최대 1가 안전 한도 0를 넘습니다")

	cfg = testConfig()
	delete(cfg.Limits, ParamMaxTargets)
	ev = seedCatalog(t).Add(parse(t, s), cfg, testNow)
	assert.Contains(t, ev.Problems, "장애: 값 maxTargets의 안전 한도가 정해지지 않았습니다")
}

func TestUsableDoesNotLoopOnScenarioPointingToScenario(t *testing.T) {
	c := seedCatalog(t)
	it, _ := c.Find("scenario-full-rollout")
	it.Scenario.Fleet = "scenario-full-rollout"
	_, err := c.Usable("scenario-full-rollout")
	assert.ErrorContains(t, err, "목록에 없는 차량 묶음")
}

func TestAddRejectsValueWithoutSafetyLimit(t *testing.T) {
	cfg := testConfig()
	delete(cfg.Limits, ParamDurationSec)
	ev := seedCatalog(t).Add(parse(t, nginxRequest), cfg, testNow)
	assert.Contains(t, ev.Problems, "장애: 값 durationSec의 안전 한도가 정해지지 않았습니다")
}

func TestAddRejectsDuplicateOfExistingItem(t *testing.T) {
	c := seedCatalog(t)
	seed, _ := c.Find("fault-nginx-stop")
	dup := *seed.Fault
	dup.Targets = []string{"rp-cdn-2:nginx", "rp-cdn-1:nginx", "rp-ota-2:nginx", "rp-ota-1:nginx", "rp-core-2:nginx", "rp-core-1:nginx"}
	req := Request{ID: "fault-nginx-again", Reason: "다시", Definition: Definition{Kind: KindFault, Fault: &dup}}
	ev := c.Add(req, testConfig(), testNow)
	assert.Contains(t, ev.Problems, "이미 있는 항목 fault-nginx-stop와 같습니다")
}

func TestAddStopsAtDailyLimit(t *testing.T) {
	c := seedCatalog(t)
	cfg := testConfig()
	add := func(id string, durMax int, at time.Time) Event {
		s := strings.Replace(nginxRequest, "fault-rp-cdn-nginx-long", id, 1)
		s = strings.Replace(s, `"max": 600}`, `"max": `+strconv.Itoa(durMax)+`}`, 1)
		return c.Add(parse(t, s), cfg, at)
	}
	for i := range cfg.MaxAddsPerDay {
		require.Equal(t, EventAdded, add("fault-a"+strconv.Itoa(i), 400+i, testNow).Kind)
	}
	ev := add("fault-over", 500, testNow.Add(time.Hour))
	assert.Contains(t, ev.Problems, "오늘 추가 상한(3개)에 닿았습니다")

	// 다음 날(KST)에는 다시 받는다.
	tomorrow := time.Date(2026, 12, 18, 0, 1, 0, 0, kst)
	assert.Equal(t, EventAdded, add("fault-next-day", 500, tomorrow).Kind)
}

func TestAddRejectsWhenDailyLimitIsZero(t *testing.T) {
	cfg := testConfig()
	cfg.MaxAddsPerDay = 0
	ev := seedCatalog(t).Add(parse(t, nginxRequest), cfg, testNow)
	assert.Contains(t, ev.Problems, "오늘 추가 상한(0개)에 닿았습니다")
}

func TestAddScenarioRequest(t *testing.T) {
	ok := `{"id": "scenario-canary-two-step", "kind": "scenario", "reason": "단계 2개만 빠르게",
	  "scenario": {"type": "canary-phased", "fleet": "fleet-porter",
	    "steps": [{"part": "campaign.phased-deploy", "values": {"phases": {"min": 2, "max": 2}, "overlapPercent": {"min": 50, "max": 50}}}]}}`
	c := seedCatalog(t)
	ev := c.Add(parse(t, ok), testConfig(), testNow)
	require.Equal(t, EventAdded, ev.Kind, ev.Problems)

	cases := map[string][2]string{
		"시나리오에 장애":     {`"part": "campaign.phased-deploy"`, `"part": "vehicle.netem"`},
		"코드에 없는 종류":    {`"type": "canary-phased"`, `"type": "chaos-monkey"`},
		"목록에 없는 차량 묶음": {`"fleet": "fleet-porter"`, `"fleet": "fleet-tesla"`},
	}
	want := map[string]string{
		"시나리오에 장애":     "시나리오 단계는 캠페인 동작만 씁니다",
		"코드에 없는 종류":    `코드에 없는 시나리오 종류 "chaos-monkey"`,
		"목록에 없는 차량 묶음": `목록에 없는 차량 묶음 "fleet-tesla"`,
	}
	for name, r := range cases {
		s := strings.Replace(strings.Replace(ok, "scenario-canary-two-step", "scenario-x", 1), r[0], r[1], 1)
		ev := seedCatalog(t).Add(parse(t, s), testConfig(), testNow)
		require.Equal(t, EventRejected, ev.Kind, name)
		assert.Contains(t, ev.Message(), want[name], name)
	}
}

func TestAddFleetOverVehicleLimit(t *testing.T) {
	s := `{"id": "fleet-big", "kind": "fleet", "reason": "많이",
	  "fleet": {"models": [{"model": "PORTER", "count": 1500}, {"model": "SONATA", "count": 600}]}}`
	ev := seedCatalog(t).Add(parse(t, s), testConfig(), testNow)
	assert.Contains(t, ev.Problems, "차량 묶음: 값 vehicles 최대 2100가 안전 한도 2000를 넘습니다")
}

func TestAddVehicleFaultHasNoTargets(t *testing.T) {
	s := `{"id": "fault-mobile", "kind": "fault", "reason": "모바일망",
	  "fault": {"part": "vehicle.netem", "targets": ["fw-1"], "maxTargets": 1,
	    "values": {"vehicles": {"min": 100, "max": 500}, "durationSec": {"min": 60, "max": 120}, "delayMs": {"min": 200, "max": 400}},
	    "at": {"from": "start", "min": 5, "max": 10}, "recovery": "recovery.netem-clear"}}`
	ev := seedCatalog(t).Add(parse(t, s), testConfig(), testNow)
	assert.Contains(t, ev.Message(), "vehicle.netem는 대상을 받지 않습니다")

	s = strings.Replace(s, `"targets": ["fw-1"], "maxTargets": 1,`, "", 1)
	ev = seedCatalog(t).Add(parse(t, s), testConfig(), testNow)
	assert.Equal(t, EventAdded, ev.Kind, ev.Problems)
}
