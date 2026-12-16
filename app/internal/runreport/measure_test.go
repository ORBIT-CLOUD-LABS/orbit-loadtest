package runreport

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/rangereport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// promSource는 조회 글에 들어 있는 낱말로 답을 고른다. 처음 맞는 규칙을 쓴다.
type promSource struct {
	rules   []promRule
	queries []string
}

type promRule struct {
	match string
	// at이 zero가 아니면 그 시각 조회에만 맞는다.
	at  time.Time
	res []grafana.PromSample
	err error
}

func (f *promSource) PromInstant(_ context.Context, q string, at time.Time) ([]grafana.PromSample, error) {
	f.queries = append(f.queries, q)
	for _, r := range f.rules {
		if strings.Contains(q, r.match) && (r.at.IsZero() || r.at.Equal(at)) {
			return r.res, r.err
		}
	}
	return nil, nil
}

func (f *promSource) Msearch(context.Context, string, []any) ([]json.RawMessage, error) {
	return nil, errors.New("로그는 읽지 않는다")
}

func sample(v float64, kv ...string) grafana.PromSample {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return grafana.PromSample{Metric: m, Value: v}
}

func alert(at time.Time, name string) grafana.PromSample {
	return sample(float64(at.Unix()), "alertname", name, "alertstate", "firing", "severity", "warning")
}

func testRange() rangereport.Range {
	from := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	return rangereport.Range{Text: "회차 7", From: from, To: from.Add(30 * time.Minute)}
}

func TestMeasure(t *testing.T) {
	r := testRange()
	src := &promSource{rules: []promRule{
		{match: `status=~"5.."`, res: []grafana.PromSample{sample(3)}},
		{match: "http_server_requests_seconds_count", res: []grafana.PromSample{sample(600)}},
		{match: "histogram_quantile(0.95", res: []grafana.PromSample{sample(0.12)}},
		{match: "histogram_quantile(0.99", res: []grafana.PromSample{sample(math.NaN())}},
		{match: "min_over_time(timestamp(ALERTS", res: []grafana.PromSample{alert(r.From.Add(5*time.Minute), "VehicleApiErrorRateHigh"), alert(r.From.Add(time.Minute), "PodNotReady")}},
		{match: "max_over_time(timestamp(ALERTS", res: []grafana.PromSample{alert(r.From.Add(8*time.Minute), "VehicleApiErrorRateHigh"), alert(r.From.Add(2*time.Minute), "PodNotReady")}},
	}}

	m := Measure(context.Background(), src, r, nil)

	assert.InDelta(t, 0.5, m[MetricErrorRate].V, 1e-9)
	assert.Equal(t, "차량 API 5xx 3 / 600건", m[MetricErrorRate].Note)
	assert.Equal(t, 0.12, m[MetricP95].V)
	assert.Equal(t, "차량 API 요청 없음", m[MetricP99].Err, "요청이 없어 분위수가 NaN이면 재지 못함이다")
	assert.Equal(t, 180.0, m[MetricRecovery].V, "가장 오래 울린 알림의 감지~해제 시간이다")
	assert.False(t, m[MetricRecovery].Open)
	assert.Contains(t, m[MetricRecovery].Note, "VehicleApiErrorRateHigh")
	assert.NotContains(t, m, MetricLost)
	for _, q := range src.queries {
		if strings.Contains(q, "http_server") {
			assert.Contains(t, q, "[1800s]")
			assert.Contains(t, q, vehicleAPI)
		}
	}
}

func TestMeasureLatencyAboveTopBucket(t *testing.T) {
	src := &promSource{rules: []promRule{{match: "histogram_quantile(0.99", res: []grafana.PromSample{sample(math.Inf(1))}}}}
	m := Measure(context.Background(), src, testRange(), nil)
	assert.True(t, m[MetricP99].Open, "가장 큰 bucket을 넘으면 값은 몰라도 넘은 것이다")
	assert.Empty(t, m[MetricP99].Err)
	v := Judge(Criteria{LatencyP99Seconds: ptr(1)}, m)
	assert.Equal(t, StatusFail, v.Checks[3].Status)
}

func TestMeasureAlertRecovery(t *testing.T) {
	r := testRange()
	firing := alert(r.From.Add(20*time.Minute), "PodNotReady")
	before := alert(r.From.Add(-time.Hour), "NodeDiskSpaceLow")
	src := &promSource{rules: []promRule{
		{match: "min_over_time(timestamp(ALERTS", res: []grafana.PromSample{firing, before}},
		{match: "max_over_time(timestamp(ALERTS", res: []grafana.PromSample{alert(r.To, "PodNotReady"), alert(r.To, "NodeDiskSpaceLow")}},
		{match: "ALERTS{", at: r.From, res: []grafana.PromSample{before}},
		{match: "ALERTS{", at: r.To, res: []grafana.PromSample{firing, before}},
	}}
	v := Measure(context.Background(), src, r, nil)[MetricRecovery]
	assert.True(t, v.Open, "구간 끝까지 울리면 복구 안 됨이다")
	assert.Equal(t, 600.0, v.V)
	assert.Contains(t, v.Note, "PodNotReady", "구간 전부터 울리던 알림은 빼고 본다")

	none := Measure(context.Background(), &promSource{}, r, nil)
	assert.Equal(t, Value{Note: "울린 알림 없음 (장애 기록지 없음, 알림 기준)"}, none[MetricRecovery])
	assert.Equal(t, "차량 API 요청 없음", none[MetricErrorRate].Err)

	bad := Measure(context.Background(), &promSource{rules: []promRule{{match: "", err: errors.New("bad_data")}}}, r, nil)
	for _, m := range []Metric{MetricRecovery, MetricErrorRate, MetricP95, MetricP99} {
		assert.Contains(t, bad[m].Err, "bad_data", m)
	}
}

func TestMeasureFaultRecovery(t *testing.T) {
	r := testRange()
	src := &promSource{}
	faults := []FaultRecord{
		{Name: "서버 파드 종료", Injected: r.From.Add(time.Minute), Recovered: r.From.Add(4 * time.Minute)},
		// 장애 길이(5분)는 빠지고 복구 시작~복구 끝(2분)만 잰다
		{Name: "VM 강제 종료", Injected: r.From.Add(5 * time.Minute), RecoveryStarted: r.From.Add(10 * time.Minute), Recovered: r.From.Add(12 * time.Minute)},
	}
	v := Measure(context.Background(), src, r, faults)[MetricRecovery]
	require.Equal(t, 180.0, v.V)
	assert.Contains(t, v.Note, "서버 파드 종료 복구 시작~복구 끝")
	for _, q := range src.queries {
		assert.NotContains(t, q, "ALERTS", "장애 기록지가 있으면 알림으로 재지 않는다")
	}

	faults = append(faults, FaultRecord{Name: "DB 끊김", Injected: r.To.Add(-time.Minute)})
	v = Measure(context.Background(), src, r, faults)[MetricRecovery]
	assert.True(t, v.Open, "복구하지 못한 장애가 있으면 그것을 쓴다")
	assert.Equal(t, 60.0, v.V)

	// 구간 끝에 아직 길이를 기다리던 장애는 재지 않는다
	waiting := []FaultRecord{{Name: "VM 강제 종료", Injected: r.To.Add(-time.Minute), RecoverAt: r.To.Add(4 * time.Minute)}}
	v = Measure(context.Background(), src, r, waiting)[MetricRecovery]
	assert.NotEmpty(t, v.Err)
	v = Measure(context.Background(), src, r, append(waiting, faults[0]))[MetricRecovery]
	assert.Equal(t, Value{V: 180, Note: "서버 파드 종료 복구 시작~복구 끝 (장애 기록지)"}, v)
}
