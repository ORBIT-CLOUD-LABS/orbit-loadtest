package runreport

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"strings"
	"time"
)

// FaultRecord는 장애 기록지 한 줄(주입·감지·복구)이다. 시각이 비면(zero) 그 단계가 없었다.
// 실행 서버의 장애 자동 복구(internal/faultrun)가 채운다. 없으면 복구 시간을 알림으로 잰다.
type FaultRecord struct {
	// RunID는 장애를 넣을 때 돌던 실행 서버 작업 ID다. 회차 밖에서 넣었으면 0이다.
	RunID int64 `json:"runId,omitempty"`
	// Name은 한 줄 이름(유형 · 대상 · 길이)이다.
	Name string `json:"name"`
	// Kind는 장애 유형(부품 이름), Target은 대상 이름이다.
	Kind   string `json:"kind,omitempty"`
	Target string `json:"target,omitempty"`
	// Injected는 장애를 넣은 시각, Detected는 감지 신호(VIP 주인·파드 수)가 처음 바뀐 시각이다.
	Injected time.Time `json:"injected"`
	Detected time.Time `json:"detected,omitzero"`
	// RecoveryStarted는 복구 짝을 부른 시각, Recovered는 감지 신호가 원래대로 돌아온 시각이다(faultrun.Snapshot.Restored).
	RecoveryStarted time.Time `json:"recoveryStarted,omitzero"`
	Recovered       time.Time `json:"recovered,omitzero"`
	// RecoverAt은 복구 짝을 부를 예정 시각(넣은 시각 + 길이)이다. 표에는 적지 않고 복구 시간 판정에만 쓴다.
	RecoverAt time.Time `json:"recoverAt,omitzero"`
	// Note는 감지 신호를 읽지 못했거나 복구가 실패한 이유다.
	Note string `json:"note,omitempty"`
}

// DetectSeconds는 주입부터 감지까지 걸린 초다. 감지하지 못했으면 거짓이다.
func (f FaultRecord) DetectSeconds() (float64, bool) {
	if f.Detected.IsZero() {
		return 0, false
	}
	return f.Detected.Sub(f.Injected).Seconds(), true
}

// RecoverSeconds는 복구 짝을 부른 뒤 원래대로 돌아오기까지 걸린 초다. 장애 길이(정해 둔 시간)는
// 빠진다. 복구 시작 기록이 없으면 주입부터 잰다. 돌아오지 않았으면 거짓이다.
func (f FaultRecord) RecoverSeconds() (float64, bool) {
	if f.Recovered.IsZero() {
		return 0, false
	}
	return f.Recovered.Sub(f.recoveryFrom()).Seconds(), true
}

func (f FaultRecord) recoveryFrom() time.Time {
	switch {
	case !f.RecoveryStarted.IsZero():
		return f.RecoveryStarted
	case !f.RecoverAt.IsZero():
		return f.RecoverAt
	}
	return f.Injected
}

// faultSheetHeader는 기록지 표의 열이다. CSV와 Markdown이 같다.
var faultSheetHeader = []string{"RUN_ID", "유형", "대상", "주입", "감지", "복구 시작", "복구 끝", "감지까지(초)", "복구까지(초)", "비고"}

// faultSheetRows는 기록지 표의 줄이다. 시각은 loc 기준 초 단위로 적는다.
func faultSheetRows(records []FaultRecord, loc *time.Location) [][]string {
	tf := func(t time.Time) string {
		if t.IsZero() {
			return "-"
		}
		return t.In(loc).Format("2006-01-02 15:04:05")
	}
	secs := func(v float64, ok bool) string {
		if !ok {
			return "-"
		}
		return fmt.Sprintf("%.0f", v)
	}
	rows := make([][]string, 0, len(records))
	for _, f := range records {
		run := "-"
		if f.RunID > 0 {
			run = fmt.Sprint(f.RunID)
		}
		kind := f.Kind
		if kind == "" {
			kind = f.Name
		}
		rows = append(rows, []string{
			run, kind, orDash(f.Target),
			tf(f.Injected), tf(f.Detected), tf(f.RecoveryStarted), tf(f.Recovered),
			secs(f.DetectSeconds()), secs(f.RecoverSeconds()), orDash(f.Note),
		})
	}
	return rows
}

// FaultSheetCSV는 장애 기록지 표를 CSV로 만든다.
func FaultSheetCSV(records []FaultRecord, loc *time.Location) (string, error) {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	if err := w.Write(faultSheetHeader); err != nil {
		return "", err
	}
	if err := w.WriteAll(faultSheetRows(records, loc)); err != nil {
		return "", err
	}
	return b.String(), nil
}

// FaultSheetMarkdown은 장애 기록지 표를 Markdown 표로 만든다. 기록이 없으면 빈 문자열이다.
func FaultSheetMarkdown(records []FaultRecord, loc *time.Location) string {
	if len(records) == 0 {
		return ""
	}
	var b strings.Builder
	line := func(cells []string) {
		for i := range cells {
			cells[i] = cell(cells[i])
		}
		fmt.Fprintf(&b, "| %s |\n", strings.Join(cells, " | "))
	}
	line(append([]string(nil), faultSheetHeader...))
	b.WriteString("|" + strings.Repeat(" --- |", len(faultSheetHeader)) + "\n")
	for _, r := range faultSheetRows(records, loc) {
		line(r)
	}
	return b.String()
}
