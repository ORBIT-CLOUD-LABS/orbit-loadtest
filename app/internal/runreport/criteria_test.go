package runreport

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ptr(v float64) *float64 { return &v }

func writeFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "criteria.json")
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	return p
}

func TestLoadCriteria(t *testing.T) {
	c, err := LoadCriteria("")
	require.NoError(t, err)
	assert.Equal(t, Criteria{}, c)

	c, err = LoadCriteria(writeFile(t, `{"errorRatePercent": 1, "lostUpdates": 0}`))
	require.NoError(t, err)
	v, ok := c.Limit(MetricErrorRate)
	assert.True(t, ok)
	assert.Equal(t, 1.0, v)
	v, ok = c.Limit(MetricLost)
	assert.True(t, ok, "0도 정한 기준이다")
	assert.Equal(t, 0.0, v)
	_, ok = c.Limit(MetricP95)
	assert.False(t, ok)

	_, err = LoadCriteria(writeFile(t, `{"errorRate": 1}`))
	assert.ErrorContains(t, err, "errorRate", "모르는 키는 거부한다")
	_, err = LoadCriteria(writeFile(t, `{"latencyP99Seconds": -1}`))
	assert.ErrorContains(t, err, "음수")
	_, err = LoadCriteria(filepath.Join(t.TempDir(), "none.json"))
	assert.Error(t, err)
}

func TestJudge(t *testing.T) {
	all := Criteria{RecoverySeconds: ptr(300), ErrorRatePercent: ptr(1), LatencyP95Seconds: ptr(0.5), LatencyP99Seconds: ptr(1), LostUpdates: ptr(0)}
	ok := Measurements{
		MetricRecovery: {V: 120}, MetricErrorRate: {V: 0.2}, MetricP95: {V: 0.05}, MetricP99: {V: 0.5}, MetricLost: {V: 0},
	}

	v := Judge(all, ok)
	assert.Equal(t, Pass, v.Outcome)
	assert.Len(t, v.Checks, len(Metrics))
	assert.Empty(t, v.Failed())

	bad := Measurements{}
	for k, x := range ok {
		bad[k] = x
	}
	bad[MetricLost] = Value{V: 3}
	bad[MetricRecovery] = Value{V: 100, Open: true}
	bad[MetricP99] = Value{Err: "요청 없음"}
	v = Judge(all, bad)
	assert.Equal(t, Fail, v.Outcome, "넘은 항목이 있으면 재지 못한 항목이 있어도 불합격이다")
	var failed []Metric
	for _, c := range v.Failed() {
		failed = append(failed, c.Metric)
	}
	assert.Equal(t, []Metric{MetricRecovery, MetricLost}, failed, "복구가 끝나지 않으면 넘은 것으로 본다")
	assert.Equal(t, StatusUnmeasured, v.Checks[3].Status)

	v = Judge(Criteria{ErrorRatePercent: ptr(1)}, ok)
	assert.Equal(t, Hold, v.Outcome, "기준 미정 항목이 있으면 보류다")
	assert.Equal(t, StatusPass, v.Checks[1].Status)
	assert.Equal(t, StatusUnset, v.Checks[0].Status)
	assert.Nil(t, v.Checks[0].Limit)
}

func TestMetricFormat(t *testing.T) {
	assert.Equal(t, "45초", MetricRecovery.Format(45))
	assert.Equal(t, "2분", MetricRecovery.Format(120))
	assert.Equal(t, "2분 5초", MetricRecovery.Format(125.2))
	assert.Equal(t, "0.25%", MetricErrorRate.Format(0.25))
	assert.Equal(t, "120ms", MetricP95.Format(0.12))
	assert.Equal(t, "1.50초", MetricP99.Format(1.5))
	assert.Equal(t, "3건", MetricLost.Format(3))
}
