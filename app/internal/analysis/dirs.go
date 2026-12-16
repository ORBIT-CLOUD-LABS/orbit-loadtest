package analysis

import (
	"path/filepath"
	"strconv"
)

// DefaultData는 실행 서버 작업 폴더(orbit-runserver -data 기본값)다.
const DefaultData = "/var/lib/orbit-runserver"

// Dirs는 실행 서버 작업 폴더 아래 분석이 읽고 쓰는 경로다(docs/io-setup.md "분석 계정이 읽고 쓰는 폴더").
type Dirs struct {
	// Data는 실행 서버 작업 폴더다.
	Data string
}

// Job은 회차 보고서 폴더다. 분석 계정은 읽기만 한다.
func (d Dirs) Job(jobID int64) string { return filepath.Join(d.Data, strconv.FormatInt(jobID, 10)) }

// Result는 회차 분석 결과 폴더(분석 계정 쓰기)다. Claude는 이 폴더에서 돈다.
func (d Dirs) Result(runID string) string { return filepath.Join(d.Data, "analysis", runID) }

// Plans는 Claude 계획 폴더(schedule.json standing.claudeDir)다.
func (d Dirs) Plans() string { return filepath.Join(d.Data, "plans", "claude") }

// CatalogRequests는 목록 추가 요청 폴더다.
func (d Dirs) CatalogRequests() string { return filepath.Join(d.Data, "requests", "catalog") }

// RecoveryRequests는 복구 요청 폴더다. RecoveryRequest는 회차 하나의 복구 요청 파일이다.
func (d Dirs) RecoveryRequests() string { return filepath.Join(d.Data, "requests", "recovery") }

func (d Dirs) RecoveryRequest(runID string) string {
	return filepath.Join(d.RecoveryRequests(), runID+".json")
}

// Logs는 Claude 도구 사용 기록(stream-json)을 남기는 폴더다. 실행 서버만 쓴다(분석 계정은 읽기만).
func (d Dirs) Logs() string { return filepath.Join(d.Data, "analysis-log") }

// Table은 조합 표다. 실행 서버만 쓴다.
func (d Dirs) Table() string { return filepath.Join(d.Data, "combinations.md") }

// Writable은 분석 계정이 파일을 쓸 수 있는 곳이다. 결과 폴더는 아래 폴더까지, 나머지는 폴더 바로 아래
// .json 파일만이다(계획·요청 폴더의 done·rejected는 실행 서버가 옮겨 두는 곳이다). Claude Code 설정
// (analysis/settings.json)의 Edit 허용과 같다.
func (d Dirs) Writable(path string) bool {
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return false
	}
	if rel, err := filepath.Rel(filepath.Join(d.Data, "analysis"), clean); err == nil && rel != "." && filepath.IsLocal(rel) {
		return true
	}
	for _, dir := range []string{d.Plans(), d.CatalogRequests(), d.RecoveryRequests()} {
		if filepath.Dir(clean) == dir && filepath.Ext(clean) == ".json" {
			return true
		}
	}
	return false
}
