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
)

// Sections는 분석 문서에 꼭 있어야 하는 절이다(분석 지침 "쓸 것").
var Sections = []string{"## 수치 요약", "## 원인", "## 근거", "## 판정", "## 개선안"}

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

// LoadResult는 회차 분석 결과 폴더의 분석 문서와 요약을 검사하고 요약을 돌려준다.
func LoadResult(dir string) (Summary, error) {
	doc, err := os.ReadFile(filepath.Join(dir, AnalysisFile))
	if err != nil {
		return Summary{}, fmt.Errorf("분석 문서: %w", err)
	}
	var missing []string
	for _, s := range Sections {
		if !hasHeading(doc, s) {
			missing = append(missing, s)
		}
	}
	if len(missing) > 0 {
		return Summary{}, fmt.Errorf("분석 문서 %s에 절이 없습니다: %s", AnalysisFile, strings.Join(missing, ", "))
	}
	b, err := os.ReadFile(filepath.Join(dir, SummaryFile))
	if err != nil {
		return Summary{}, fmt.Errorf("요약: %w", err)
	}
	return ParseSummary(bytes.NewReader(b))
}

// hasHeading은 doc에 줄 하나가 통째로 heading인 줄이 있는지다.
func hasHeading(doc []byte, heading string) bool {
	for line := range strings.Lines(string(doc)) {
		if strings.TrimSpace(line) == heading {
			return true
		}
	}
	return false
}
