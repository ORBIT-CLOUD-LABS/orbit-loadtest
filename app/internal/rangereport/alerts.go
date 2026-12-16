package rangereport

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Alert는 구간 안에서 울린(firing) 알림 하나다. 같은 알림 이름이라도 대상(label)이 다르면 따로 센다.
type Alert struct {
	Name     string
	Severity string
	// Target은 alertname·alertstate·severity를 뺀 label을 "k=v, ..."로 이은 것이다.
	Target string
	// Start·End는 구간 안에서 울리던 것을 처음·마지막으로 본 규칙 평가 시각이다.
	// 구간 안에서 꺼졌다 다시 울려도 한 줄로 묶인다.
	Start, End time.Time
	// FiringAtStart는 구간 시작 때 이미 울리고 있었다는 뜻이다. 이때 Start는 감지 시각이 아니다.
	FiringAtStart bool
	// FiringAtEnd는 구간이 끝날 때도 울리고 있었다는 뜻이다.
	FiringAtEnd bool
}

// alertStep은 울린 시각을 찾는 하위 조회 간격이다. 규칙 평가 간격(15s)과 같게 둬서
// 시작·끝 시각이 실제 평가 시각에서 어긋나지 않게 한다.
const alertStep = "15s"

// firingAlerts는 항상 울리는 Watchdog를 뺀 울리는 알림이다. Prometheus가 규칙을 평가하며 남기는 시계열이다.
const firingAlerts = `ALERTS{alertstate="firing",alertname!="Watchdog"}`

// Alerts는 구간 안에서 울린 알림을 처음 울린 순서로 돌려준다. 장애를 넣은 시험에서는 그 장애로 울린
// 알림의 Start가 감지 시각이다(FiringAtStart면 구간 전부터 울리던 것이라 감지 시각으로 쓰지 않는다).
//
// Alertmanager API는 지금 울리는 알림만 주므로, 지난 구간은 Prometheus의 ALERTS 시계열로 다시 만든다.
// silence·inhibit로 통지되지 않은 알림도 들어간다.
func Alerts(ctx context.Context, src Source, r Range) ([]Alert, error) {
	window := fmt.Sprintf("[%s:%s]", promDuration(r.To.Sub(r.From)), alertStep)
	first, err := src.PromInstant(ctx, "min_over_time(timestamp("+firingAlerts+")"+window+")", r.To)
	if err != nil {
		return nil, err
	}
	last, err := src.PromInstant(ctx, "max_over_time(timestamp("+firingAlerts+")"+window+")", r.To)
	if err != nil {
		return nil, err
	}
	atStart, err := src.PromInstant(ctx, firingAlerts, r.From)
	if err != nil {
		return nil, err
	}
	atEnd, err := src.PromInstant(ctx, firingAlerts, r.To)
	if err != nil {
		return nil, err
	}

	// severity도 넣는다. 같은 이름·대상에 단계만 다른 규칙(HikariConnectionsPending warning·critical)이 함께 울린다.
	id := func(m map[string]string) string { return m["alertname"] + "|" + m["severity"] + "|" + alertTarget(m) }
	byID := map[string]*Alert{}
	var out []*Alert
	for _, s := range first {
		t := unixTime(s.Value)
		a := &Alert{Name: s.Metric["alertname"], Severity: s.Metric["severity"], Target: alertTarget(s.Metric), Start: t, End: t}
		byID[id(s.Metric)] = a
		out = append(out, a)
	}
	for _, s := range last {
		if a := byID[id(s.Metric)]; a != nil {
			a.End = unixTime(s.Value)
		}
	}
	for _, s := range atStart {
		if a := byID[id(s.Metric)]; a != nil {
			a.FiringAtStart = true
		}
	}
	for _, s := range atEnd {
		if a := byID[id(s.Metric)]; a != nil {
			a.FiringAtEnd = true
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Start.Equal(out[j].Start) {
			return out[i].Start.Before(out[j].Start)
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Target < out[j].Target
	})
	res := make([]Alert, len(out))
	for i, a := range out {
		res[i] = *a
	}
	return res, nil
}

// alertTarget은 알림 이름·상태·심각도를 뺀 label을 정렬해 잇는다. 알림 대상을 나타낸다.
func alertTarget(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		switch k {
		case "__name__", "alertname", "alertstate", "severity":
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + m[k]
	}
	return strings.Join(parts, ", ")
}

func unixTime(sec float64) time.Time {
	whole, frac := math.Modf(sec)
	return time.Unix(int64(whole), int64(math.Round(frac*1e9)))
}

// alertSection은 구간에 울린 알림 표를 쓴다. 알림 수를 판정에 쓰도록 남긴다(읽지 못하면 -1).
func (b *builder) alertSection(r Range, tf func(time.Time) string) {
	b.out.WriteString("\n## 구간에 울린 알림\n\n")
	alerts, err := Alerts(b.ctx, b.src, r)
	if err != nil {
		b.readErrors++
		b.alerts = -1
		fmt.Fprintf(&b.out, "> 알림을 읽지 못함: %s\n", oneLine(err.Error()))
		return
	}
	b.alerts = float64(len(alerts))
	if len(alerts) == 0 {
		b.out.WriteString("울린 알림 없음 (Watchdog 제외)\n")
		return
	}
	b.out.WriteString("시작은 감지 시각으로 쓴다. 시각은 규칙 평가 시각이라 15초 안쪽으로 어긋날 수 있다.\n\n")
	b.out.WriteString("| 시작 (구간 시작부터) | 끝 | 알림 | 심각도 | 대상 |\n| --- | --- | --- | --- | --- |\n")
	for _, a := range alerts {
		start := fmt.Sprintf("%s (+%s)", tf(a.Start), a.Start.Sub(r.From).Round(time.Second))
		if a.FiringAtStart {
			start = "구간 전부터"
		}
		end := tf(a.End)
		if a.FiringAtEnd {
			end = "구간 끝까지 울림"
		}
		fmt.Fprintf(&b.out, "| %s | %s | %s | %s | %s |\n", start, end, cell(a.Name), cell(a.Severity), cell(a.Target))
	}
}
