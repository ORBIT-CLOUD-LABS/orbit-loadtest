package analysis

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const goodDoc = `# 회차 20261216T0730Z-job12 분석

## 수치 요약
오류율 0.40% (근거: prom query ...)

## 원인
nginx 멈춤 동안 rp-cdn-2로 VIP가 넘어갔다.

## 근거
- verdict.md 판정 표

## 판정
판정 보류

## 개선안
- keepalived 감지 간격을 줄인다
`

const goodSummary = `{
  "verdict": "판정 보류",
  "summary": "nginx 멈춤 120초 동안 오류율 0.40%, 유실 0건. 복구 시간 기준이 정해지지 않아 판정 보류",
  "figures": [{"name": "오류율", "value": "0.40%", "evidence": "sudo -u orbit-query /usr/local/bin/orbit-query prom query 'x'"}],
  "nextLook": "VIP 넘어가는 동안 Edge 5xx"
}`

func writeResult(t *testing.T, doc, summary string) string {
	t.Helper()
	dir := t.TempDir()
	if doc != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, AnalysisFile), []byte(doc), 0o644))
	}
	if summary != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, SummaryFile), []byte(summary), 0o644))
	}
	return dir
}

func TestLoadResult(t *testing.T) {
	s, err := LoadResult(writeResult(t, goodDoc, goodSummary))
	require.NoError(t, err)
	assert.Equal(t, "판정 보류", string(s.Verdict))
	assert.Equal(t, "VIP 넘어가는 동안 Edge 5xx", s.NextLook)
	require.Len(t, s.Figures, 1)
}

func TestLoadResultRefusesIncompleteResults(t *testing.T) {
	_, err := LoadResult(writeResult(t, "", goodSummary))
	assert.ErrorContains(t, err, "분석 문서")
	_, err = LoadResult(writeResult(t, strings.Replace(goodDoc, "## 근거", "근거", 1), goodSummary))
	assert.ErrorContains(t, err, "## 근거")
	_, err = LoadResult(writeResult(t, goodDoc, ""))
	assert.ErrorContains(t, err, "요약")

	for name, s := range map[string]string{
		"판정 말":    strings.Replace(goodSummary, `"판정 보류"`, `"좋음"`, 1),
		"근거 없음":   strings.Replace(goodSummary, `"evidence": "sudo -u orbit-query /usr/local/bin/orbit-query prom query 'x'"`, `"evidence": " "`, 1),
		"수치 없음":   `{"verdict": "합격", "summary": "a", "figures": [], "nextLook": "b"}`,
		"모르는 필드":  `{"verdict": "합격", "summary": "a", "figures": [{"name":"a","value":"b","evidence":"c"}], "nextLook": "b", "plan": "x"}`,
		"너무 긴 요약": `{"verdict": "합격", "summary": "` + strings.Repeat("가", maxSummary+1) + `", "figures": [{"name":"a","value":"b","evidence":"c"}], "nextLook": "b"}`,
		"JSON 아님": `분석 끝`,
	} {
		_, err := LoadResult(writeResult(t, goodDoc, s))
		assert.Error(t, err, name)
	}
}
