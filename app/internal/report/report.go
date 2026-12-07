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

type logEntry struct {
	TS            float64 `json:"ts"`
	Msg           string  `json:"msg"`
	To            string  `json:"to"`
	CampaignID    int64   `json:"campaign_id"`
	Result        string  `json:"result"`
	FailureReason string  `json:"failure_reason"`
	EdgeID        string  `json:"edge_id"`
}

// Updates는 에이전트의 "state changed"(DOWNLOADING으로)와 "update finished"
// 로그를 차량·캠페인별로 짝지어 업데이트 목록을 만든다.
func Updates(lines []fleet.LogLine) []Update {
	type key struct {
		vehicle  string
		campaign int64
	}
	started := map[key]time.Time{}
	var out []Update
	for _, l := range lines {
		var e logEntry
		if json.Unmarshal([]byte(l.Line), &e) != nil {
			continue
		}
		ts := time.UnixMilli(int64(math.Round(e.TS * 1000)))
		k := key{l.Vehicle, e.CampaignID}
		switch e.Msg {
		case "state changed":
			if e.To == "DOWNLOADING" {
				if _, ok := started[k]; !ok {
					started[k] = ts
				}
			}
		case "update finished":
			out = append(out, Update{
				Vehicle:       l.Vehicle,
				CampaignID:    e.CampaignID,
				Result:        e.Result,
				FailureReason: e.FailureReason,
				EdgeID:        e.EdgeID,
				Started:       started[k],
				Finished:      ts,
			})
			delete(started, k)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Finished.Before(out[j].Finished) })
	return out
}

// Input은 결과 요약의 재료다.
type Input struct {
	Batch     string
	Spec      fleet.Spec
	Summary   fleet.BatchSummary
	Updates   []Update
	Generated time.Time
}

// Markdown은 결과 요약 문서를 만든다.
func Markdown(in Input) string {
	var b strings.Builder
	s := in.Spec
	fmt.Fprintf(&b, "# 부하 시험 결과 %s\n\n", in.Batch)
	fmt.Fprintf(&b, "작성: %s\n\n", in.Generated.Format("2006-01-02 15:04:05 MST"))

	b.WriteString("## 조건\n\n| 항목 | 값 |\n| --- | --- |\n")
	row := func(k, v string) { fmt.Fprintf(&b, "| %s | %s |\n", k, v) }
	row("대수", fmt.Sprint(s.Count))
	row("agent 버전", s.AgentVersion)
	row("시작 버전", s.InitialVersion)
	row("체크인 주기(서버 값 없을 때)", fmt.Sprintf("%d초", s.CheckInInterval))
	row("위치 모드", s.LocationMode)
	row("띄우는 속도", fmt.Sprintf("초당 %d대", s.RatePerSecond))
	row("유지 시간", durationText(s.DurationMinutes))
	row("컨테이너 상한", fmt.Sprintf("메모리 %dMB, CPU %g", s.MemoryMB, s.CPUs))
	for i, m := range s.Mix {
		row(fmt.Sprintf("분포 %d", i+1), fmt.Sprintf("%s / %s / %s / %s, %d%%", m.Model, m.HWVersion, m.Region, m.Factory, m.Percent))
	}

	sum := in.Summary
	b.WriteString("\n## 결과\n\n| 항목 | 값 |\n| --- | --- |\n")
	row("차량", fmt.Sprintf("%d대 (실행 중 %d)", sum.Total, sum.Running))
	row("재시작 합계", fmt.Sprint(sum.Restarts))
	ok, fail := 0, 0
	reasons := map[string]int{}
	var durs []time.Duration
	for _, u := range in.Updates {
		if u.Result == "SUCCEEDED" {
			ok++
		} else {
			fail++
			reasons[u.FailureReason]++
		}
		if d := u.Duration(); d > 0 {
			durs = append(durs, d)
		}
	}
	row("업데이트 성공", fmt.Sprint(ok))
	row("업데이트 실패", fmt.Sprint(fail))
	if ok+fail > 0 {
		row("성공률", fmt.Sprintf("%.1f%%", float64(ok)*100/float64(ok+fail)))
	}
	row("현재 버전 분포", mapText(sum.ByVersion))
	row("현재 상태 분포", mapText(sum.ByStatus))

	if len(reasons) > 0 {
		b.WriteString("\n## 실패 이유\n\n| 이유 | 수 |\n| --- | --- |\n")
		for _, k := range sortedKeys(reasons) {
			row(k, fmt.Sprint(reasons[k]))
		}
	}

	b.WriteString("\n## 업데이트 소요 시간\n\n다운로드 시작(`state changed` → `DOWNLOADING`)부터 결과 저장(`update finished`)까지다.\n\n")
	if len(durs) == 0 {
		b.WriteString("기록 없음\n")
	} else {
		sort.Slice(durs, func(i, j int) bool { return durs[i] < durs[j] })
		b.WriteString("| 건수 | 최소 | p50 | p90 | p99 | 최대 |\n| --- | --- | --- | --- | --- | --- |\n")
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s |\n", len(durs),
			secs(durs[0]), secs(pct(durs, 50)), secs(pct(durs, 90)), secs(pct(durs, 99)), secs(durs[len(durs)-1]))
	}
	return b.String()
}

// CSV는 업데이트 한 건을 한 줄로 쓴다.
func CSV(updates []Update) (string, error) {
	var b strings.Builder
	w := csv.NewWriter(&b)
	_ = w.Write([]string{"vehicle_id", "campaign_id", "result", "failure_reason", "edge_id", "started_at", "finished_at", "duration_seconds"})
	for _, u := range updates {
		started := ""
		if !u.Started.IsZero() {
			started = u.Started.Format(time.RFC3339Nano)
		}
		dur := ""
		if d := u.Duration(); d > 0 {
			dur = fmt.Sprintf("%.3f", d.Seconds())
		}
		_ = w.Write([]string{u.Vehicle, fmt.Sprint(u.CampaignID), u.Result, u.FailureReason, u.EdgeID, started, u.Finished.Format(time.RFC3339Nano), dur})
	}
	w.Flush()
	return b.String(), w.Error()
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
