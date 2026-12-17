package main

import (
	"encoding/json"
	"fmt"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/analysis"
)

// prompt는 Claude에 넘기는 지시다. 무엇을 읽고 쓰는지·하지 않을 것은 분석 지침(analysis/CLAUDE.md, 분석 계정의
// ~/.claude/CLAUDE.md)에 있고, 여기에는 이번 회차의 경로와 할 절차만 적는다.
func prompt(d analysis.Dirs, req analysis.Request) (string, error) {
	switch req.Mode {
	case analysis.ModeAnalyze:
		return fmt.Sprintf(`회차 %[1]s(작업 #%[2]d)가 끝났습니다. ~/.claude/CLAUDE.md의 "회차 분석" 절차를 처음부터 끝까지 한 번에 하십시오.

- 보고서 폴더(읽기): %[3]s/
- 분석 결과 폴더(쓰기, 지금 작업 폴더): %[4]s/ — %[5]s, %[9]s, %[6]s
- 다음 회차 계획 폴더(쓰기): %[7]s/
- 목록 추가 요청 폴더(쓰기, 필요할 때만): %[8]s/`,
			req.RunID, req.JobID, d.Job(req.JobID), d.Result(req.RunID), analysis.AnalysisFile, analysis.SummaryFile,
			d.Plans(), d.CatalogRequests(), analysis.RecordFile), nil
	case analysis.ModeRecover:
		s, err := json.MarshalIndent(req.Situation, "", "  ")
		if err != nil {
			return "", err
		}
		return fmt.Sprintf(`회차 %[1]s(작업 #%[2]d)가 끝난 뒤 휴지 동안 잔잔해지지 않았습니다. ~/.claude/CLAUDE.md의 "복구 고르기" 절차대로 복구 요청 파일 하나만 쓰고 끝내십시오.

- 보고서 폴더(읽기): %[3]s/
- 복구 요청 파일(쓰기): %[4]s
- 실행 서버가 넘긴 상황(candidates 밖의 복구는 실행 서버가 거부합니다):

%[5]s`, req.RunID, req.JobID, d.Job(req.JobID), d.RecoveryRequest(req.RunID), "```json\n"+string(s)+"\n```"), nil
	}
	return "", fmt.Errorf("모르는 일 %q", req.Mode)
}
