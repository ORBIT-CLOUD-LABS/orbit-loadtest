package analysis

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
)

// 회차 분석 결과 폴더(Dirs.Result)에 Claude가 쓰는 파일이다.
const (
	// AnalysisFile은 사람이 읽는 분석 문서다. Sections를 모두 둔다.
	AnalysisFile = "analysis.md"
	// SummaryFile은 실행 서버가 읽는 요약(Summary)이다. 조합 표와 Discord 요약에 쓴다.
	SummaryFile = "summary.json"
	// RecordFile은 팀 공통 장애 검증 부하테스트 기록지(analysis/record-template.md)다. RecordSections를 모두 둔다.
	RecordFile = "record.md"
)

// Sections는 분석 문서에 꼭 있어야 하는 절이다(분석 지침 "쓸 것").
var Sections = []string{"## 수치 요약", "## 원인", "## 근거", "## 판정", "## 개선안"}

// RecordSections는 기록지에 꼭 있어야 하는 절이다(기록지 양식의 1~11절).
var RecordSections = []string{
	"## 1. 한눈에 보는 결론", "## 2. 시험 배경과 검증 목표", "## 3. 실행 직전 환경", "## 4. 실제 실행 절차와 조건",
	"## 5. 당시 상황 타임라인", "## 6. 장애 주입과 복구", "## 7. 차량 쪽 결과", "## 8. 결과와 원인 파악",
	"## 9. 전체 시나리오 재현", "## 10. 후속 조치", "## 11. 원자료",
}

// guidePrefix는 양식의 작성 안내 줄이다. 다 쓴 기록지에는 남기지 않는다(양식 작성 규칙 9).
const guidePrefix = "> 안내:"

// Summary는 summary.json이다.
type Summary struct {
	// Verdict는 Claude 판정이다. 보고서 판정과 같은 말(합격·불합격·판정 보류)을 쓴다.
	Verdict runreport.Outcome `json:"verdict"`
	// Summary는 Discord로 보낼 몇 줄 요약이다.
	Summary string `json:"summary"`
	// Figures는 요약에 쓴 수치와 그 근거(조회 명령 또는 로그·보고서 위치)다.
	Figures []Figure `json:"figures"`
	// NextLook은 다음 회차에서 볼 것이다. 조합 표 마지막 칸이다.
	NextLook string `json:"nextLook"`
}

// Figure는 수치 하나와 근거다.
type Figure struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Evidence string `json:"evidence"`
}

// maxSummary는 Discord 요약 길이 상한(글자)이다. Discord 메시지 한 개(2,000자) 안에 RUN_ID·위치와 함께 들어가게 한다.
const maxSummary = 1000

// ParseSummary는 summary.json 내용을 읽는다. 모르는 필드가 있거나 빈 칸이 있으면 거부한다.
func ParseSummary(r io.Reader) (Summary, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var s Summary
	if err := dec.Decode(&s); err != nil {
		return Summary{}, fmt.Errorf("%s 형식이 아닙니다: %w", SummaryFile, err)
	}
	var p []string
	if !slices.Contains([]runreport.Outcome{runreport.Pass, runreport.Fail, runreport.Hold}, s.Verdict) {
		p = append(p, fmt.Sprintf("verdict %q는 합격·불합격·판정 보류가 아닙니다", s.Verdict))
	}
	if strings.TrimSpace(s.Summary) == "" {
		p = append(p, "summary가 비었습니다")
	} else if n := len([]rune(s.Summary)); n > maxSummary {
		p = append(p, fmt.Sprintf("summary가 %d자로 %d자를 넘습니다", n, maxSummary))
	}
	if strings.TrimSpace(s.NextLook) == "" {
		p = append(p, "nextLook이 비었습니다")
	}
	if len(s.Figures) == 0 {
		p = append(p, "figures(수치와 근거)가 없습니다")
	}
	for i, f := range s.Figures {
		if strings.TrimSpace(f.Name) == "" || strings.TrimSpace(f.Value) == "" || strings.TrimSpace(f.Evidence) == "" {
			p = append(p, fmt.Sprintf("figures[%d]: name, value, evidence(근거)가 모두 있어야 합니다", i))
		}
	}
	if len(p) > 0 {
		return Summary{}, fmt.Errorf("%s: %s", SummaryFile, strings.Join(p, "; "))
	}
	return s, nil
}

// LoadResult는 회차 분석 결과 폴더의 분석 문서, 기록지, 요약을 검사하고 요약을 돌려준다.
func LoadResult(dir string) (Summary, error) {
	doc, err := os.ReadFile(filepath.Join(dir, AnalysisFile))
	if err != nil {
		return Summary{}, fmt.Errorf("분석 문서: %w", err)
	}
	if missing := missingHeadings(doc, Sections); len(missing) > 0 {
		return Summary{}, fmt.Errorf("분석 문서 %s에 절이 없습니다: %s", AnalysisFile, strings.Join(missing, ", "))
	}
	if err := checkRecord(filepath.Join(dir, RecordFile)); err != nil {
		return Summary{}, err
	}
	b, err := os.ReadFile(filepath.Join(dir, SummaryFile))
	if err != nil {
		return Summary{}, fmt.Errorf("요약: %w", err)
	}
	return ParseSummary(bytes.NewReader(b))
}

// checkRecord는 기록지에 양식의 절이 모두 있고 작성 안내 줄이 남지 않았는지 본다.
func checkRecord(path string) error {
	doc, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("기록지: %w", err)
	}
	if missing := missingHeadings(doc, RecordSections); len(missing) > 0 {
		return fmt.Errorf("기록지 %s에 절이 없습니다: %s", RecordFile, strings.Join(missing, ", "))
	}
	for line := range strings.Lines(string(doc)) {
		if strings.HasPrefix(strings.TrimSpace(line), guidePrefix) {
			return fmt.Errorf("기록지 %s에 작성 안내 줄(%s)이 남아 있습니다", RecordFile, guidePrefix)
		}
	}
	return nil
}

// missingHeadings는 headings 가운데 doc에 줄 하나로 통째로 없는 것이다.
func missingHeadings(doc []byte, headings []string) []string {
	have := map[string]bool{}
	for line := range strings.Lines(string(doc)) {
		have[strings.TrimSpace(line)] = true
	}
	var missing []string
	for _, h := range headings {
		if !have[h] {
			missing = append(missing, h)
		}
	}
	return missing
}
