package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/analysis"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/recovery"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/redact"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/schedule"
)

// recoveryFile은 복구 흐름이 회차 보고서 폴더에 한 줄씩 더하는 파일이다. 복구 흐름은 정리의 휴지 단계에서 돌아
// 보고서(verdict.md 등)를 쓰기 전이므로, 보고서가 덮어쓰지 않는 따로 된 파일에 남긴다.
const recoveryFile = "recovery.md"

// analyst는 일정의 Claude 분석(schedule.Analyst)이다. 분석 계정의 Claude를 부르고(analysis.Analyst),
// 요약을 Discord 글로 만든다.
type analyst struct {
	a analysis.Analyst
}

func (a analyst) Analyze(ctx context.Context, f schedule.Finished) (string, error) {
	sum, err := a.a.Analyze(ctx, analysis.Round{
		RunID: f.RunID, JobID: f.JobID, Scenario: f.Combo.Scenario, Fault: f.Combo.Fault, AutoRecovery: autoRecovery(f.Recovery),
	})
	if err != nil {
		return "", err
	}
	fault := f.Combo.Fault
	if fault == "" {
		fault = "장애 없음"
	}
	msg := fmt.Sprintf("분석: %s %s · %s — 판정 %s\n%s\n다음에 볼 것: %s\n분석 문서: %s\n기록지: %s",
		f.RunID, f.Combo.Scenario, fault, sum.Verdict, sum.Summary, sum.NextLook,
		filepath.Join(a.a.Client.Dirs.Result(f.RunID), analysis.AnalysisFile),
		filepath.Join(a.a.Client.Dirs.Job(f.JobID), analysis.RecordFile))
	return redact.Default().String(msg), nil
}

// autoRecovery는 조합 표의 자동 복구 칸이다.
func autoRecovery(s recovery.Status) string {
	switch s {
	case recovery.StatusSettled:
		return "예"
	case recovery.StatusRecovered:
		return "아니오 · Claude 복구"
	case recovery.StatusStopped:
		return "아니오 · 사람 호출"
	}
	return "-"
}

// wireAnalysis는 일정에 Claude 분석·복구 고르기와 복구 흐름 보고서 줄을 연결한다. socket이 비면 Claude를 부르지
// 않는다(계획 폴더에 들어온 계획만 돌리고, 잔잔해지지 않으면 복구를 고르지 못해 사람을 부름). writeJob은 검사한
// 기록지를 회차 보고서 폴더에 쓴다(작업 큐).
func wireAnalysis(s *schedule.Scheduler, socket, dataDir string, writeJob analysis.WriteJobFile) {
	dirs := analysis.Dirs{Data: dataDir}
	s.Report = func(_ context.Context, runID, line string) error { return appendRecoveryLine(dirs, runID, line) }
	if socket == "" {
		return
	}
	c := analysis.Client{Socket: socket, Dirs: dirs}
	s.Analyst = analyst{a: analysis.Analyst{Client: c, WriteJobFile: writeJob}}
	s.Advisor = analysis.Advisor{Client: c}
}

// appendRecoveryLine은 회차 보고서 폴더의 recovery.md에 복구 흐름 한 줄을 더한다.
func appendRecoveryLine(dirs analysis.Dirs, runID, line string) error {
	job, err := analysis.JobOf(runID)
	if err != nil {
		return err
	}
	path := filepath.Join(dirs.Job(job), recoveryFile)
	head := ""
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		head = fmt.Sprintf("# 회차 %s 복구 기록\n\n", runID)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "%s- %s\n", head, redact.Default().String(line))
	return errors.Join(err, f.Close())
}
