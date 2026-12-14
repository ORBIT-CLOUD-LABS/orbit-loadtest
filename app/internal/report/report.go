// Package report는 묶음 시험 결과를 Markdown과 CSV로 만든다.
package report

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
)

// Update는 차량 한 대의 업데이트 한 번이다.
type Update struct {
	Vehicle       string
	CampaignID    int64
	Result        string
	FailureReason string
	EdgeID        string
	Started       time.Time
	Installing    time.Time
	Finished      time.Time
}

// Duration은 다운로드 시작부터 결과 저장까지 걸린 시간이다. 시작 로그가 없으면
// 0이다.
func (u Update) Duration() time.Duration {
	if u.Started.IsZero() || u.Finished.IsZero() {
		return 0
	}
	return u.Finished.Sub(u.Started)
}

// DownloadDuration은 다운로드 시작부터 설치 시작까지다. 둘 중 하나가 없으면 0이다.
func (u Update) DownloadDuration() time.Duration {
	if u.Started.IsZero() || u.Installing.IsZero() {
		return 0
	}
	return u.Installing.Sub(u.Started)
}

// InstallDuration은 설치 시작부터 결과 저장까지다. 설치 시작이 없으면 0이다.
func (u Update) InstallDuration() time.Duration {
	if u.Installing.IsZero() || u.Finished.IsZero() {
		return 0
	}
	return u.Finished.Sub(u.Installing)
}

// logEntry는 에이전트 로그 한 줄에서 쓰는 값이다. 에이전트는 #74부터 필드 이름을 camelCase로,
// #77부터 시간(ts)을 ISO8601 문자열로 바꿨다. 옛 이미지(snake_case, epoch 초)로 띄운 묶음도
// 요약할 수 있게 둘 다 읽는다.
type logEntry struct {
	TS            time.Time
	Msg           string
	To            string
	CampaignID    int64
	Result        string
	FailureReason string
	EdgeID        string
}

// agentTimeLayouts는 에이전트 ts 문자열 형식이다(zap ISO8601TimeEncoder).
var agentTimeLayouts = []string{"2006-01-02T15:04:05.000Z0700", time.RFC3339Nano}

func parseLogEntry(line string) (logEntry, bool) {
	var raw map[string]json.RawMessage
	if json.Unmarshal([]byte(line), &raw) != nil {
		return logEntry{}, false
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			var v string
			if json.Unmarshal(raw[k], &v) == nil && v != "" {
				return v
			}
		}
		return ""
	}
	var e logEntry
	e.Msg = str("msg")
	e.To = str("to")
	e.Result = str("result")
	e.FailureReason = str("failureReason", "failure_reason")
	e.EdgeID = str("edgeId", "edge_id")
	for _, k := range []string{"campaignId", "campaign_id"} {
		if json.Unmarshal(raw[k], &e.CampaignID) == nil && e.CampaignID != 0 {
			break
		}
	}
	var sec float64
	if json.Unmarshal(raw["ts"], &sec) == nil {
		e.TS = time.UnixMilli(int64(math.Round(sec * 1000)))
	} else if ts := str("ts"); ts != "" {
		for _, layout := range agentTimeLayouts {
			if t, err := time.Parse(layout, ts); err == nil {
				e.TS = t
				break
			}
		}
	}
	return e, true
}

// Updates는 에이전트의 "state changed"(DOWNLOADING으로)와 "update finished"
// 로그를 차량·캠페인별로 짝지어 업데이트 목록을 만든다.
func Updates(lines []fleet.LogLine) []Update {
	type key struct {
		vehicle  string
		campaign int64
	}
	started := map[key]time.Time{}
	installing := map[key]time.Time{}
	var out []Update
	for _, l := range lines {
		e, ok := parseLogEntry(l.Line)
		if !ok {
			continue
		}
		ts := e.TS
		k := key{l.Vehicle, e.CampaignID}
		switch e.Msg {
		case "state changed":
			switch e.To {
			case "DOWNLOADING":
				if _, ok := started[k]; !ok {
					started[k] = ts
				}
			case "INSTALLING":
				installing[k] = ts
			}
		case "update finished":
			out = append(out, Update{
				Vehicle:       l.Vehicle,
				CampaignID:    e.CampaignID,
				Result:        e.Result,
				FailureReason: e.FailureReason,
				EdgeID:        e.EdgeID,
				Started:       started[k],
				Installing:    installing[k],
				Finished:      ts,
			})
			delete(started, k)
			delete(installing, k)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Finished.Before(out[j].Finished) })
	return out
}

// Input은 결과 요약의 재료다.
type Input struct {
	Batch string
	// Title은 문서 제목이다. 비면 Batch다.
	Title string
	// Scope는 요약 범위(묶음, 캠페인, 시나리오)를 사람이 읽는 글로 적은 것이다.
	Scope      string
	Spec       fleet.Spec
	Summary    fleet.BatchSummary
	Vehicles   []fleet.VehicleStatus // 이 묶음의 차량
	Host       fleet.Host            // 요약을 만든 때의 io 자원
	Updates    []Update
	GrafanaURL string
	Generated  time.Time
}

// maxListed는 실패·재시작 차량 목록에 적는 최대 줄 수다. 전체는 CSV에 있다.
const maxListed = 50

// Markdown은 결과 요약 문서를 만든다. 시각은 Generated의 시간대로 적는다.
func Markdown(in Input) string {
	var b strings.Builder
	loc := in.Generated.Location()
	tf := func(t time.Time) string { return t.In(loc).Format("2006-01-02 15:04:05") }
	s := in.Spec
	row := func(k, v string) { fmt.Fprintf(&b, "| %s | %s |\n", k, v) }

	title := in.Title
	if title == "" {
		title = in.Batch
	}
	fmt.Fprintf(&b, "# 부하 시험 결과 %s\n\n", title)
	fmt.Fprintf(&b, "작성: %s\n\n", in.Generated.Format("2006-01-02 15:04:05 MST"))

	first, last := span(in.Updates)
	b.WriteString("## 개요\n\n| 항목 | 값 |\n| --- | --- |\n")
	if in.Scope != "" {
		row("범위", in.Scope)
	}
	if first.IsZero() {
		row("업데이트 구간", "기록 없음")
	} else {
		row("업데이트 구간", fmt.Sprintf("%s ~ %s (%s)", tf(first), tf(last), last.Sub(first).Round(time.Second)))
		if in.GrafanaURL != "" {
			from, to := first.Add(-5*time.Minute).UnixMilli(), last.Add(5*time.Minute).UnixMilli()
			base := strings.TrimRight(in.GrafanaURL, "/")
			for _, d := range []struct{ name, uid string }{{"OTA 서버 현황", "orbit-server"}, {"네트워크 현황", "adwc4tx"}, {"클러스터 파드", "orbit-k8s-pods"}} {
				row("Grafana "+d.name, fmt.Sprintf("[열기](%s/d/%s?from=%d&to=%d)", base, d.uid, from, to))
			}
		}
	}

	// 묶음을 고르지 않으면 묶음마다 띄운 값이 달라 조건을 적지 않는다
	if s.Count > 0 {
		writeSpec(&b, s)
	}

	sum := in.Summary
	ok, fail := 0, 0
	reasons := map[string]int{}
	for _, u := range in.Updates {
		if u.Result == "SUCCEEDED" {
			ok++
		} else {
			fail++
			reasons[u.FailureReason]++
		}
	}
	b.WriteString("\n## 결과\n\n| 항목 | 값 |\n| --- | --- |\n")
	row("차량", fmt.Sprintf("%d대 (실행 중 %d)", sum.Total, sum.Running))
	row("재시작 합계", fmt.Sprint(sum.Restarts))
	row("업데이트 성공", fmt.Sprint(ok))
	row("업데이트 실패", fmt.Sprint(fail))
	if ok+fail > 0 {
		row("성공률", rate(ok, ok+fail))
	}
	if sum.Total > 0 {
		row("업데이트를 마친 차량 비율", rate(countVehicles(in.Updates), sum.Total))
	}
	row("현재 버전 분포", mapText(sum.ByVersion))
	row("현재 상태 분포", mapText(sum.ByStatus))

	b.WriteString("\n## 단계별 소요 시간\n\n전체는 다운로드 시작(`DOWNLOADING`)부터 결과 저장(`update finished`)까지, 다운로드는 설치 시작(`INSTALLING`)까지, 설치는 그 뒤부터 결과 저장까지다.\n\n")
	b.WriteString("| 단계 | 건수 | 최소 | 평균 | p50 | p90 | p99 | 최대 |\n| --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, ph := range []struct {
		name string
		f    func(Update) time.Duration
	}{{"전체", Update.Duration}, {"다운로드", Update.DownloadDuration}, {"설치", Update.InstallDuration}} {
		fmt.Fprintf(&b, "| %s | %s |\n", ph.name, statsRow(durations(in.Updates, ph.f)))
	}

	b.WriteString("\n## Edge별\n\n| Edge | 건수 | 성공 | 실패 | 성공률 | 전체 p50 | 전체 p90 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	writeGroups(&b, in.Updates, func(u Update) string {
		if u.EdgeID == "" {
			return "(없음)"
		}
		return u.EdgeID
	})

	b.WriteString("\n## 캠페인별\n\n| 캠페인 | 건수 | 성공 | 실패 | 성공률 | 전체 p50 | 전체 p90 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	writeGroups(&b, in.Updates, func(u Update) string { return fmt.Sprintf("#%d", u.CampaignID) })

	b.WriteString("\n## 분당 완료\n\n| 시각 | 성공 | 실패 | 누적 |\n| --- | --- | --- | --- |\n")
	if len(in.Updates) == 0 {
		b.WriteString("| 기록 없음 | | | |\n")
	}
	type minute struct{ ok, fail int }
	byMin := map[time.Time]*minute{}
	var mins []time.Time
	for _, u := range in.Updates {
		m := u.Finished.In(loc).Truncate(time.Minute)
		if byMin[m] == nil {
			byMin[m] = &minute{}
			mins = append(mins, m)
		}
		if u.Result == "SUCCEEDED" {
			byMin[m].ok++
		} else {
			byMin[m].fail++
		}
	}
	sort.Slice(mins, func(i, j int) bool { return mins[i].Before(mins[j]) })
	total := 0
	for _, m := range mins {
		total += byMin[m].ok + byMin[m].fail
		fmt.Fprintf(&b, "| %s | %d | %d | %d |\n", m.Format("15:04"), byMin[m].ok, byMin[m].fail, total)
	}

	if len(reasons) > 0 {
		b.WriteString("\n## 실패 이유\n\n| 이유 | 수 |\n| --- | --- |\n")
		for _, k := range sortedKeys(reasons) {
			row(k, fmt.Sprint(reasons[k]))
		}
		fmt.Fprintf(&b, "\n## 실패한 업데이트\n\n최대 %d건. 전체는 CSV에 있다.\n\n| 차량 | 캠페인 | 이유 | Edge | 완료 |\n| --- | --- | --- | --- | --- |\n", maxListed)
		n := 0
		for _, u := range in.Updates {
			if u.Result == "SUCCEEDED" || n >= maxListed {
				continue
			}
			n++
			fmt.Fprintf(&b, "| %s | #%d | %s | %s | %s |\n", u.Vehicle, u.CampaignID, dash(u.FailureReason), dash(u.EdgeID), tf(u.Finished))
		}
	}

	var restarted []fleet.VehicleStatus
	for _, v := range in.Vehicles {
		if v.Restarts > 0 {
			restarted = append(restarted, v)
		}
	}
	if len(restarted) > 0 {
		sort.SliceStable(restarted, func(i, j int) bool { return restarted[i].Restarts > restarted[j].Restarts })
		fmt.Fprintf(&b, "\n## 재시작한 차량\n\n%d대, 많은 순 최대 %d대.\n\n| 차량 | 재시작 | 상태 | 버전 |\n| --- | --- | --- | --- |\n", len(restarted), maxListed)
		for i, v := range restarted {
			if i >= maxListed {
				break
			}
			fmt.Fprintf(&b, "| %s | %d | %s | %s |\n", v.ID, v.Restarts, dash(v.Status), dash(v.CurrentVersion))
		}
	}

	if h := in.Host; h.CPUs > 0 {
		b.WriteString("\n## io 자원 (요약 작성 때)\n\n| 항목 | 값 |\n| --- | --- |\n")
		row("CPU 부하(1분)", fmt.Sprintf("%.2f / %d코어", h.Load1, h.CPUs))
		row("메모리 사용", fmt.Sprintf("%s / %s", gb(h.MemTotalBytes-h.MemAvailBytes), gb(h.MemTotalBytes)))
		row("디스크(Docker) 사용", fmt.Sprintf("%s / %s", gb(h.DiskUsedBytes), gb(h.DiskTotalBytes)))
		if h.TempC > 0 {
			row("CPU 온도", fmt.Sprintf("%.0f°C", h.TempC))
		}
	}
	return b.String()
}

// writeSpec은 묶음을 띄운 값을 적는다.
func writeSpec(b *strings.Builder, s fleet.Spec) {
	row := func(k, v string) { fmt.Fprintf(b, "| %s | %s |\n", k, v) }
	b.WriteString("\n## 조건\n\n| 항목 | 값 |\n| --- | --- |\n")
	row("대수", fmt.Sprint(s.Count))
	row("agent 버전", s.AgentVersion)
	row("시작 버전", s.InitialVersion)
	row("체크인 주기(서버 값 없을 때)", fmt.Sprintf("%d초", s.CheckInInterval))
	row("위치 모드", s.LocationMode)
	row("띄우는 속도", fmt.Sprintf("초당 %d대", s.RatePerSecond))
	row("유지 시간", durationText(s.DurationMinutes))
	row("컨테이너 상한", fmt.Sprintf("메모리 %dMB, CPU %g", s.MemoryMB, s.CPUs))
	if s.InstallDelaySeconds > 0 {
		row("설치 시간", fmt.Sprintf("%d초", s.InstallDelaySeconds))
	}
	for i, m := range s.Mix {
		row(fmt.Sprintf("분포 %d", i+1), fmt.Sprintf("%s / %s / %s / %s, %d%%", m.Model, m.HWVersion, m.Region, m.Factory, m.Percent))
	}
}

// ForCampaigns는 고른 캠페인의 업데이트만 남긴다. ids가 비면 그대로다.
func ForCampaigns(ups []Update, ids []int64) []Update {
	if len(ids) == 0 {
		return ups
	}
	want := map[int64]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var out []Update
	for _, u := range ups {
		if want[u.CampaignID] {
			out = append(out, u)
		}
	}
	return out
}

func span(ups []Update) (first, last time.Time) {
	for _, u := range ups {
		start := u.Started
		if start.IsZero() {
			start = u.Finished
		}
		if first.IsZero() || start.Before(first) {
			first = start
		}
		if u.Finished.After(last) {
			last = u.Finished
		}
	}
	return first, last
}

func countVehicles(ups []Update) int {
	seen := map[string]bool{}
	for _, u := range ups {
		seen[u.Vehicle] = true
	}
	return len(seen)
}

func durations(ups []Update, f func(Update) time.Duration) []time.Duration {
	var ds []time.Duration
	for _, u := range ups {
		if d := f(u); d > 0 {
			ds = append(ds, d)
		}
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	return ds
}

// statsRow는 정렬된 ds로 "건수 | 최소 | 평균 | p50 | p90 | p99 | 최대"를 만든다.
func statsRow(ds []time.Duration) string {
	if len(ds) == 0 {
		return "0 | - | - | - | - | - | -"
	}
	var total time.Duration
	for _, d := range ds {
		total += d
	}
	return fmt.Sprintf("%d | %s | %s | %s | %s | %s | %s", len(ds), secs(ds[0]), secs(total/time.Duration(len(ds))),
		secs(pct(ds, 50)), secs(pct(ds, 90)), secs(pct(ds, 99)), secs(ds[len(ds)-1]))
}

func writeGroups(b *strings.Builder, ups []Update, key func(Update) string) {
	groups := map[string][]Update{}
	for _, u := range ups {
		groups[key(u)] = append(groups[key(u)], u)
	}
	if len(groups) == 0 {
		b.WriteString("| 기록 없음 | | | | | | |\n")
		return
	}
	names := make([]string, 0, len(groups))
	for k := range groups {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		g := groups[k]
		ok := 0
		for _, u := range g {
			if u.Result == "SUCCEEDED" {
				ok++
			}
		}
		ds := durations(g, Update.Duration)
		p50, p90 := "-", "-"
		if len(ds) > 0 {
			p50, p90 = secs(pct(ds, 50)), secs(pct(ds, 90))
		}
		fmt.Fprintf(b, "| %s | %d | %d | %d | %s | %s | %s |\n", k, len(g), ok, len(g)-ok, rate(ok, len(g)), p50, p90)
	}
}

func rate(n, total int) string {
	if total == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", float64(n)*100/float64(total))
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func gb(n int64) string { return fmt.Sprintf("%.1fGB", float64(n)/(1<<30)) }

// CSV는 업데이트 한 건을 한 줄로 쓴다.
func CSV(updates []Update) (string, error) {
	var b strings.Builder
	w := csv.NewWriter(&b)
	_ = w.Write([]string{"vehicle_id", "campaign_id", "result", "failure_reason", "edge_id", "started_at", "installing_at", "finished_at", "duration_seconds", "download_seconds", "install_seconds"})
	for _, u := range updates {
		started := ""
		if !u.Started.IsZero() {
			started = u.Started.Format(time.RFC3339Nano)
		}
		installing := ""
		if !u.Installing.IsZero() {
			installing = u.Installing.Format(time.RFC3339Nano)
		}
		_ = w.Write([]string{u.Vehicle, fmt.Sprint(u.CampaignID), u.Result, u.FailureReason, u.EdgeID, started, installing,
			u.Finished.Format(time.RFC3339Nano), secText(u.Duration()), secText(u.DownloadDuration()), secText(u.InstallDuration())})
	}
	w.Flush()
	return b.String(), w.Error()
}

func secText(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return fmt.Sprintf("%.3f", d.Seconds())
}

func pct(sorted []time.Duration, p int) time.Duration {
	i := int(math.Ceil(float64(p)/100*float64(len(sorted)))) - 1
	return sorted[max(0, min(i, len(sorted)-1))]
}

func secs(d time.Duration) string { return fmt.Sprintf("%.1f초", d.Seconds()) }

func durationText(m int) string {
	if m == 0 {
		return "끝없음(손으로 멈춤)"
	}
	return fmt.Sprintf("%d분", m)
}

func mapText(m map[string]int) string {
	if len(m) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(m))
	for _, k := range sortedKeys(m) {
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	return strings.Join(parts, ", ")
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
