package analysis

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
)

// Row는 조합 표 한 줄이다. 회차 수치(복구 시간·오류율·유실)는 보고서(verdict.json)에서, 판정·다음에 볼 것은
// Claude 요약에서, 조합·자동 복구 여부는 실행 서버 일정에서 채운다.
type Row struct {
	RunID    string
	Scenario string
	// Fault는 장애 항목 ID다. 장애가 없는 회차면 비운다.
	Fault string
	// AutoRecovery는 자동 복구 여부(예, 아니오 · Claude 복구, 아니오 · 사람 호출)다.
	AutoRecovery string
	RecoveryTime string
	ErrorRate    string
	Lost         string
	Verdict      string
	NextLook     string
}

// tableHeader는 조합 표 머리다. 표가 없으면 처음 줄을 쓸 때 함께 쓴다.
const tableHeader = "# 상시 시험 조합 표\n\n" +
	"실행 서버가 회차 분석(#108)이 끝날 때마다 한 줄씩 더한다. 분석 문서는 `analysis/<RUN_ID>/analysis.md`.\n\n" +
	"| RUN_ID | 시나리오 | 장애 | 자동 복구 | 복구 시간 | 오류율 | 유실 | 판정 | 다음에 볼 것 |\n" +
	"| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n"

// AppendRow는 조합 표 파일에 한 줄을 더한다. 파일이 없으면 머리와 함께 만든다.
func AppendRow(path string, r Row) error {
	head := ""
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		head = tableHeader
	} else if err != nil {
		return err
	}
	fault := r.Fault
	if fault == "" {
		fault = "없음"
	}
	cells := []string{r.RunID, r.Scenario, fault, r.AutoRecovery, r.RecoveryTime, r.ErrorRate, r.Lost, r.Verdict, r.NextLook}
	for i, c := range cells {
		cells[i] = cell(c)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	_, err = f.WriteString(head + "| " + strings.Join(cells, " | ") + " |\n")
	return errors.Join(err, f.Close())
}

// cell은 표 칸 하나다. 줄바꿈은 공백으로, |는 \|로 바꾼다.
func cell(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return "-"
	}
	return strings.ReplaceAll(s, "|", `\|`)
}

// Measured는 회차 보고서 폴더의 판정 보고서(verdict.json)에서 복구 시간·오류율·유실을 표에 쓸 글로 읽는다.
func Measured(jobDir string) (recovery, errorRate, lost string, err error) {
	b, err := os.ReadFile(filepath.Join(jobDir, "verdict.json"))
	if err != nil {
		return "", "", "", err
	}
	var rep runreport.Report
	if err := json.Unmarshal(b, &rep); err != nil {
		return "", "", "", fmt.Errorf("verdict.json: %w", err)
	}
	got := map[runreport.Metric]string{}
	for _, c := range rep.Verdict.Checks {
		got[c.Metric] = measured(c)
	}
	text := func(m runreport.Metric) string {
		if v, ok := got[m]; ok {
			return v
		}
		return "재지 못함"
	}
	return text(runreport.MetricRecovery), text(runreport.MetricErrorRate), text(runreport.MetricLost), nil
}

func measured(c runreport.Check) string {
	switch {
	case c.Value.Err != "":
		return "재지 못함"
	case c.Value.Open && c.Metric == runreport.MetricRecovery:
		return "돌아오지 않음(" + c.Metric.Format(c.Value.V) + "+)"
	case c.Value.Open:
		return "측정 범위 넘음"
	}
	return c.Metric.Format(c.Value.V)
}
