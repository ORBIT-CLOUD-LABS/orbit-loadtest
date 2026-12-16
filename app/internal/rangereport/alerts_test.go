package rangereport

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// alertSource는 ALERTS 조회에만 답한다. 즉시 조회는 시각(구간 시작·끝)에 따라 다른 답을 준다.
type alertSource struct {
	from    time.Time
	first   []grafana.PromSample
	last    []grafana.PromSample
	atStart []grafana.PromSample
	atEnd   []grafana.PromSample
	fail    bool
	queries []string
}

func (f *alertSource) PromInstant(_ context.Context, q string, at time.Time) ([]grafana.PromSample, error) {
	f.queries = append(f.queries, q)
	if !strings.Contains(q, "ALERTS") {
		return nil, nil
	}
	if f.fail {
		return nil, errors.New("bad_data")
	}
	switch {
	case strings.HasPrefix(q, "min_over_time"):
		return f.first, nil
	case strings.HasPrefix(q, "max_over_time"):
		return f.last, nil
	case at.Equal(f.from):
		return f.atStart, nil
	default:
		return f.atEnd, nil
	}
}

func (f *alertSource) Msearch(context.Context, string, []any) ([]json.RawMessage, error) {
	return []json.RawMessage{json.RawMessage(`{}`), json.RawMessage(`{}`)}, nil
}

func alertSample(at time.Time, kv ...string) grafana.PromSample {
	return s(float64(at.Unix()), append([]string{"__name__", "ALERTS", "alertstate", "firing"}, kv...)...)
}

func TestAlerts(t *testing.T) {
	kst := time.FixedZone("KST", 9*3600)
	from := time.Date(2026, 12, 16, 14, 0, 0, 0, kst)
	r := Range{Text: "장애", From: from, To: from.Add(20 * time.Minute)}
	pod := []string{"alertname", "PodNotReady", "severity", "warning", "namespace", "ota", "pod", "orbit-server-1"}
	down := []string{"alertname", "TargetDown", "severity", "critical", "job", "node", "instance", "10.0.0.5:9100"}
	disk := []string{"alertname", "NodeDiskSpaceLow", "severity", "warning", "instance", "vm:9100"}
	src := &alertSource{
		from: from,
		first: []grafana.PromSample{
			alertSample(from.Add(7*time.Minute+30*time.Second), pod...),
			alertSample(from.Add(5*time.Minute), down...),
			alertSample(from.Add(-10*time.Second), disk...),
		},
		last: []grafana.PromSample{
			alertSample(from.Add(12*time.Minute), pod...),
			alertSample(from.Add(20*time.Minute), down...),
			alertSample(from.Add(20*time.Minute), disk...),
		},
		atStart: []grafana.PromSample{alertSample(from.Add(-10*time.Second), disk...)},
		atEnd:   []grafana.PromSample{alertSample(from.Add(20*time.Minute), down...), alertSample(from.Add(20*time.Minute), disk...)},
	}

	alerts, err := Alerts(context.Background(), src, r)
	require.NoError(t, err)
	require.Len(t, alerts, 3)

	assert.Equal(t, "NodeDiskSpaceLow", alerts[0].Name)
	assert.True(t, alerts[0].FiringAtStart)

	down0 := alerts[1]
	assert.Equal(t, "TargetDown", down0.Name)
	assert.Equal(t, "critical", down0.Severity)
	assert.Equal(t, "instance=10.0.0.5:9100, job=node", down0.Target)
	assert.True(t, down0.Start.Equal(from.Add(5*time.Minute)), "감지 시각은 처음 울린 평가 시각")
	assert.False(t, down0.FiringAtStart)
	assert.True(t, down0.FiringAtEnd)

	assert.Equal(t, "PodNotReady", alerts[2].Name)
	assert.True(t, alerts[2].End.Equal(from.Add(12*time.Minute)))
	assert.False(t, alerts[2].FiringAtEnd)

	for _, q := range src.queries {
		assert.Contains(t, q, `alertname!="Watchdog"`)
	}
	assert.Contains(t, src.queries[0], "[1200s:15s]")

	md := Build(context.Background(), src, r, nil, nil, "", from.Add(time.Hour))
	for _, want := range []string{
		"## 구간에 울린 알림",
		"| 2026-12-16 14:05:00 (+5m0s) | 구간 끝까지 울림 | TargetDown | critical | instance=10.0.0.5:9100, job=node |",
		"| 2026-12-16 14:07:30 (+7m30s) | 2026-12-16 14:12:00 | PodNotReady | warning | namespace=ota, pod=orbit-server-1 |",
		"| 구간 전부터 | 구간 끝까지 울림 | NodeDiskSpaceLow |",
		"- **울린 알림: 3개**",
	} {
		assert.Contains(t, md, want)
	}
}

func TestAlertsSameNameDifferentSeverity(t *testing.T) {
	from := time.Unix(0, 0)
	r := Range{Text: "x", From: from, To: from.Add(10 * time.Minute)}
	warn := []string{"alertname", "HikariConnectionsPending", "severity", "warning", "pod", "orbit-server-1"}
	crit := []string{"alertname", "HikariConnectionsPending", "severity", "critical", "pod", "orbit-server-1"}
	src := &alertSource{
		from:  from,
		first: []grafana.PromSample{alertSample(from.Add(time.Minute), warn...), alertSample(from.Add(3*time.Minute), crit...)},
		last:  []grafana.PromSample{alertSample(from.Add(8*time.Minute), warn...), alertSample(from.Add(6*time.Minute), crit...)},
		atEnd: []grafana.PromSample{alertSample(from.Add(10*time.Minute), warn...)},
	}
	alerts, err := Alerts(context.Background(), src, r)
	require.NoError(t, err)
	require.Len(t, alerts, 2)
	assert.Equal(t, "warning", alerts[0].Severity)
	assert.True(t, alerts[0].End.Equal(from.Add(8*time.Minute)))
	assert.True(t, alerts[0].FiringAtEnd)
	assert.Equal(t, "critical", alerts[1].Severity)
	assert.True(t, alerts[1].End.Equal(from.Add(6*time.Minute)))
	assert.False(t, alerts[1].FiringAtEnd)
}

func TestAlertsNone(t *testing.T) {
	r := Range{Text: "x", From: time.Unix(0, 0), To: time.Unix(600, 0)}
	md := Build(context.Background(), &alertSource{from: r.From}, r, nil, nil, "", time.Unix(700, 0))
	assert.Contains(t, md, "울린 알림 없음 (Watchdog 제외)")
	assert.Contains(t, md, "- 울린 알림: 없음")
}

func TestAlertsUnavailable(t *testing.T) {
	r := Range{Text: "x", From: time.Unix(0, 0), To: time.Unix(600, 0)}
	md := Build(context.Background(), &alertSource{from: r.From, fail: true}, r, nil, nil, "", time.Unix(700, 0))
	assert.Contains(t, md, "> 알림을 읽지 못함: bad_data")
	assert.Contains(t, md, "- 울린 알림: 읽지 못함")
}
