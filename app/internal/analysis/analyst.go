package analysis

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/recovery"
)

// Round는 분석할 끝난 상시 시험 회차다. 조합·자동 복구 여부는 조합 표에 쓴다.
type Round struct {
	RunID    string
	JobID    int64
	Scenario string
	Fault    string
	// AutoRecovery는 조합 표의 자동 복구 칸이다.
	AutoRecovery string
}

// Analyst는 끝난 상시 시험 회차를 분석 계정의 Claude로 분석하고, 결과를 검사해 조합 표에 한 줄 더한다.
type Analyst struct {
	Client Client
	// WriteJobFile은 검사한 기록지를 회차 보고서 폴더에 쓴다. nil이면 기록지를 옮기지 않는다.
	WriteJobFile WriteJobFile
}

// Analyze는 회차 하나를 분석한다. 분석 문서·요약을 검사하지 못하면 한 번 더 부르고, 그래도 안 되면 오류다.
// 다음 회차 계획 파일과 목록 추가 요청은 일정이 계획·요청 폴더에서 읽어 검사한다.
func (a Analyst) Analyze(ctx context.Context, r Round) (Summary, error) {
	dirs := a.Client.Dirs
	req := Request{Mode: ModeAnalyze, RunID: r.RunID, JobID: r.JobID}
	var sum Summary
	// 부르기 전에 있던 계획·요청은 그대로 두고, 실패한 회가 새로 쓴 것만 다시 부르기 전에 rejected로 옮긴다.
	before := jsonFiles(dirs.Plans(), dirs.CatalogRequests())
	discard := func() {
		for _, path := range jsonFiles(dirs.Plans(), dirs.CatalogRequests()) {
			if !slices.Contains(before, path) {
				_ = moveAside(path, "rejected")
			}
		}
	}
	err := a.Client.Call(ctx, req, func() (err error) {
		sum, err = LoadResult(dirs.Result(r.RunID))
		return err
	}, discard)
	if err != nil {
		return Summary{}, err
	}
	rec, rate, lost, err := Measured(dirs.Job(r.JobID))
	if err != nil {
		rec, rate, lost = "보고서 없음", "보고서 없음", "보고서 없음"
	}
	row := Row{
		RunID: r.RunID, Scenario: r.Scenario, Fault: r.Fault, AutoRecovery: r.AutoRecovery,
		RecoveryTime: rec, ErrorRate: rate, Lost: lost, Verdict: string(sum.Verdict), NextLook: sum.NextLook,
	}
	if err := AppendRow(dirs.Table(), row); err != nil {
		return sum, fmt.Errorf("조합 표 %s: %w", dirs.Table(), err)
	}
	// 기록지 옮기기는 조합 표 뒤에 한다. 옮기지 못해도 검사를 통과한 분석의 조합 표 줄은 남긴다.
	if a.WriteJobFile != nil {
		if err := PublishRecord(dirs, r.RunID, r.JobID, a.WriteJobFile); err != nil {
			return sum, err
		}
	}
	return sum, nil
}

// Advisor는 휴지 동안 잔잔해지지 않은 회차의 복구를 분석 계정의 Claude에 고르게 한다(recovery.Advisor).
type Advisor struct {
	Client Client
}

// Advise는 Claude가 복구 요청 폴더에 쓴 <RUN_ID>.json을 읽어 돌려준다. 검사(recovery.Check)는 부른 쪽이 한다.
// 읽은 요청은 done으로 옮기고, 부르기 전에 남아 있던 같은 이름 파일은 rejected로 옮긴다.
func (a Advisor) Advise(ctx context.Context, s recovery.Situation) (recovery.Submission, error) {
	job, err := JobOf(s.Round.RunID)
	if err != nil {
		return recovery.Submission{}, err
	}
	path := a.Client.Dirs.RecoveryRequest(s.Round.RunID)
	if err := moveAside(path, "rejected"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return recovery.Submission{}, fmt.Errorf("남은 복구 요청 옮기기: %w", err)
	}
	req := Request{Mode: ModeRecover, RunID: s.Round.RunID, JobID: job, Situation: &s}
	var sub recovery.Submission
	err = a.Client.Call(ctx, req, func() (err error) {
		sub, err = recovery.Load(path, catalog.AuthorClaude)
		return err
	}, func() { _ = moveAside(path, "rejected") })
	if err != nil {
		return recovery.Submission{}, err
	}
	if err := moveAside(path, "done"); err != nil {
		return recovery.Submission{}, fmt.Errorf("읽은 복구 요청 옮기기: %w", err)
	}
	return sub, nil
}

// jsonFiles는 폴더들 바로 아래 .json 파일 경로다. 읽지 못한 폴더는 건너뛴다.
func jsonFiles(dirs ...string) []string {
	var out []string
	for _, d := range dirs {
		entries, _ := os.ReadDir(d)
		for _, e := range entries {
			if !e.IsDir() && filepath.Ext(e.Name()) == ".json" {
				out = append(out, filepath.Join(d, e.Name()))
			}
		}
	}
	return out
}

// moveAside는 파일을 같은 폴더 안 sub 폴더로 옮긴다.
func moveAside(path, sub string) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	dir := filepath.Join(filepath.Dir(path), sub)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	return os.Rename(path, filepath.Join(dir, filepath.Base(path)))
}
