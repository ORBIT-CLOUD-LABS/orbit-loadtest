package runreport

import (
	"fmt"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/rangereport"
)

// Report는 회차 하나의 판정 보고서다. JSON으로도 남겨 앱·분석 계정이 읽는다.
type Report struct {
	// RunID는 실행 서버 작업 ID다. 보고서 폴더 이름이다.
	RunID int64  `json:"runId"`
	Title string `json:"title"`
	// Canceled는 시나리오를 끝까지 돌리지 않고 취소한 회차다. 판정은 취소 전까지 잰 값이다.
	Canceled   bool              `json:"canceled,omitempty"`
	Range      rangereport.Range `json:"range"`
	Conditions Conditions        `json:"conditions"`
	Verdict    Verdict           `json:"verdict"`
	Loss       []CampaignLoss    `json:"loss,omitempty"`
	// Faults는 장애 기록지다. 장애 기록지(#98)가 없으면 비어 있다.
	Faults []FaultRecord `json:"faults,omitempty"`
	// Location은 보고서를 남긴 폴더(io 경로)다.
	Location string `json:"location"`
	// Files는 함께 남긴 파일 이름이다.
	Files     []string  `json:"files,omitempty"`
	Generated time.Time `json:"generated"`
}

// Markdown은 판정 보고서 본문이다.
func (r Report) Markdown() string {
	var b strings.Builder
	tf := func(t time.Time) string { return t.In(r.Generated.Location()).Format("2006-01-02 15:04:05") }
	row := func(cells ...string) {
		for i := range cells {
			cells[i] = cell(cells[i])
		}
		fmt.Fprintf(&b, "| %s |\n", strings.Join(cells, " | "))
	}

	fmt.Fprintf(&b, "# 회차 %d 판정: %s%s\n\n", r.RunID, r.Title, r.canceledText())
	fmt.Fprintf(&b, "작성: %s\n\n", r.Generated.Format("2006-01-02 15:04:05 MST"))
	fmt.Fprintf(&b, "구간: %s ~ %s (%s)\n", tf(r.Range.From), tf(r.Range.To), r.Range.To.Sub(r.Range.From).Round(time.Second))

	fmt.Fprintf(&b, "\n## 판정: %s\n\n", r.Verdict.Outcome)
	if failed := r.Verdict.Failed(); len(failed) > 0 {
		fmt.Fprintf(&b, "걸린 기준: %s\n\n", checkList(failed))
	}
	b.WriteString("| 항목 | 기준 (이하) | 측정값 | 판정 | 비고 |\n| --- | --- | --- | --- | --- |\n")
	for _, c := range r.Verdict.Checks {
		limit := "미정"
		if c.Limit != nil {
			limit = c.Metric.Format(*c.Limit)
		}
		row(c.Metric.Label(), limit, valueText(c.Metric, c.Value), string(c.Status), noteText(c.Value))
	}
	b.WriteString("\n기준 값은 합격 기준 파일에서 읽는다. 기준이 비어 있거나 재지 못한 항목이 있으면 넘은 항목이 없어도 판정 보류다.\n")

	c := r.Conditions
	b.WriteString("\n## 시험 조건\n\n| 항목 | 값 |\n| --- | --- |\n")
	row("시나리오 파일", orDash(c.ScenarioFile))
	row("차량 수 (io)", fmt.Sprintf("%d대", c.Vehicles))
	for _, bc := range c.Batches {
		row("묶음 "+bc.Name, fmt.Sprintf("%d대 · agent %s", bc.Vehicles, orText(bc.AgentImage, "읽지 못함")))
	}
	if c.ImagesErr != "" {
		row("server · Edge 이미지", "읽지 못함: "+c.ImagesErr)
	} else {
		row("server 이미지", orText(strings.Join(c.ServerImages, ", "), "기록 없음"))
		row("Edge 이미지", orText(strings.Join(c.EdgeImages, ", "), "기록 없음"))
	}
	row("접속 경로", orDash(c.Access))
	for _, l := range c.Launches {
		row("띄우기 "+tf(l.At), l.Text)
	}

	b.WriteString("\n## 장애 기록지\n\n")
	if len(r.Faults) == 0 {
		b.WriteString("장애 기록지 없음. 주입·감지·복구 기록은 #98이 채운다. 그 전까지 복구 시간은 구간에 울린 알림의 감지~해제로 잰다.\n")
	} else {
		b.WriteString("| 장애 | 주입 | 감지 | 복구 | 주입~복구 |\n| --- | --- | --- | --- | --- |\n")
		for _, f := range r.Faults {
			took := "복구 안 됨"
			if !f.Recovered.IsZero() {
				took = MetricRecovery.Format(f.Recovered.Sub(f.Injected).Seconds())
			}
			row(f.Name, timeOrDash(tf, f.Injected), timeOrDash(tf, f.Detected), timeOrDash(tf, f.Recovered), took)
		}
	}

	b.WriteString("\n## 유실 대조 (캠페인 통계 API)\n\n")
	if len(r.Loss) == 0 {
		b.WriteString("이 회차가 등록한 캠페인 없음\n")
	} else {
		b.WriteString("| 캠페인 | 차량 성공 | 서버 성공 | 차량 실패 | 서버 실패 | 서버 진행 중 | 유실 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
		for _, l := range r.Loss {
			id := fmt.Sprintf("#%d", l.CampaignID)
			switch {
			case l.Err != "":
				row(id, fmt.Sprint(l.AgentSucceeded), "-", fmt.Sprint(l.AgentFailed), "-", "-", "읽지 못함: "+l.Err)
			case l.Server == nil:
				row(id, fmt.Sprint(l.AgentSucceeded), "-", fmt.Sprint(l.AgentFailed), "-", "-", fmt.Sprintf("%d (서버에 캠페인 없음)", l.Lost))
			default:
				row(id, fmt.Sprint(l.AgentSucceeded), fmt.Sprint(l.Server.Succeeded), fmt.Sprint(l.AgentFailed), fmt.Sprint(l.Server.Failed), fmt.Sprint(l.Server.InProgress), fmt.Sprint(l.Lost))
			}
		}
		b.WriteString("\n차량·캠페인마다 마지막 결과를 센 차량 보고에서 서버 총계를 뺀 추정값이다(`ha/update_loss.py`의 통계 API 대조와 같다). 서버 총계에 io 밖 차량의 결과가 섞이면 적게 나온다. 건별 대조는 `ha/update_loss.py`로 서버 DB를 읽는다.\n")
	}

	if len(r.Files) > 0 {
		fmt.Fprintf(&b, "\n## 함께 남긴 파일\n\n폴더: `%s`\n\n", r.Location)
		for _, f := range r.Files {
			fmt.Fprintf(&b, "- `%s`\n", f)
		}
	}
	return b.String()
}

// Summary는 Discord로 보내는 요약(판정, 걸린 기준, 보고서 위치)이다.
func (r Report) Summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "**[%s]** 회차 %d · %s%s\n", r.Verdict.Outcome, r.RunID, r.Title, r.canceledText())
	if failed := r.Verdict.Failed(); len(failed) > 0 {
		fmt.Fprintf(&b, "걸린 기준: %s\n", checkList(failed))
	}
	var unset, unmeasured []string
	for _, c := range r.Verdict.Checks {
		switch c.Status {
		case StatusUnset:
			unset = append(unset, c.Metric.Label())
		case StatusUnmeasured:
			unmeasured = append(unmeasured, c.Metric.Label())
		}
	}
	if len(unmeasured) > 0 {
		fmt.Fprintf(&b, "재지 못함: %s\n", strings.Join(unmeasured, ", "))
	}
	if len(unset) > 0 {
		fmt.Fprintf(&b, "기준 미정: %s\n", strings.Join(unset, ", "))
	}
	fmt.Fprintf(&b, "보고서: %s", r.Location)
	return b.String()
}

// canceledText는 취소한 회차의 제목 뒤에 붙는 표시다. 끝까지 돌린 회차와 판정을 헷갈리지 않게 한다.
func (r Report) canceledText() string {
	if r.Canceled {
		return " (취소됨, 취소 전까지 잰 값)"
	}
	return ""
}

// checkList는 넘은 항목을 "항목 측정값 (기준 값)"으로 잇는다.
func checkList(cs []Check) string {
	parts := make([]string, len(cs))
	for i, c := range cs {
		parts[i] = fmt.Sprintf("%s %s (기준 %s)", c.Metric.Label(), valueText(c.Metric, c.Value), c.Metric.Format(*c.Limit))
	}
	return strings.Join(parts, ", ")
}

func valueText(m Metric, v Value) string {
	switch {
	case v.Err != "":
		return "재지 못함"
	case v.Open && m == MetricRecovery:
		return m.Format(v.V) + " 넘게 (복구 안 됨)"
	case v.Open:
		return "측정 범위 넘음"
	}
	return m.Format(v.V)
}

func noteText(v Value) string {
	if v.Err != "" {
		return v.Err
	}
	return v.Note
}

func timeOrDash(tf func(time.Time) string, t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return tf(t)
}

func orDash(s string) string { return orText(s, "-") }

func orText(s, alt string) string {
	if s == "" {
		return alt
	}
	return s
}

// cell은 표 칸을 깨는 글자를 바꾼다.
func cell(s string) string {
	return strings.ReplaceAll(strings.Join(strings.Fields(s), " "), "|", "\\|")
}
