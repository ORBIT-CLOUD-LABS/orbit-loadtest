package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const eventLogExport = "logs:export"

// logExportChunk는 로그 뽑기에서 한 번에 읽는 차량 수다. 차량마다 로그가 수 MB일 수
// 있어 한 번에 다 받으면 앱 메모리가 커진다. 묶음마다 받아 바로 파일로 쓴다.
const logExportChunk = 20

// LogExportProgress는 로그 뽑기 진행이다. logs:export 이벤트로 보낸다.
type LogExportProgress struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

// LogExportResult는 로그 뽑기 결과다. Dir에 차량마다 <ID>.log가 있다.
type LogExportResult struct {
	Dir     string `json:"dir"`
	Files   int    `json:"files"`
	Lines   int    `json:"lines"`
	Missing int    `json:"missing"`
}

// ExportVehicleLogs는 고른 차량의 컨테이너 로그를 결과 저장 폴더 아래
// logs-<시각> 폴더에 차량마다 한 파일로 저장한다. 줄마다 이 컴퓨터 시간대의 시각을 붙인다.
// sinceMinutes가 0보다 크면 그 시간 안의 로그만 뽑는다.
func (a *App) ExportVehicleLogs(ids []string, sinceMinutes int) (LogExportResult, error) {
	if len(ids) == 0 {
		return LogExportResult{}, fmt.Errorf("고른 차량이 없습니다")
	}
	dir := filepath.Join(expandHome(a.config().ReportDir), "logs-"+time.Now().Format("20060102-150405"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return LogExportResult{}, err
	}
	since := ""
	if sinceMinutes > 0 {
		since = fmt.Sprintf("%dm", sinceMinutes)
	}
	res := LogExportResult{Dir: dir}
	ctx, cancel := context.WithTimeout(a.ctx, time.Hour)
	defer cancel()
	for i := 0; i < len(ids); i += logExportChunk {
		chunk := ids[i:min(i+logExportChunk, len(ids))]
		runtime.EventsEmit(a.ctx, eventLogExport, LogExportProgress{Done: i, Total: len(ids)})
		out, err := a.runner().Run(ctx, fleet.ExportLogsScript(chunk, since))
		if err != nil {
			return res, fmt.Errorf("로그 읽기(%d/%d대째): %w", i, len(ids), err)
		}
		_, logs := fleet.SplitExportedLogs(out)
		for _, id := range chunk {
			lines, ok := logs[id]
			if !ok {
				res.Missing++
				continue
			}
			for j, l := range lines {
				lines[j] = fleet.LocalLogTime(l, time.Local)
			}
			body := strings.Join(lines, "\n")
			if body != "" {
				body += "\n"
			}
			if err := os.WriteFile(filepath.Join(dir, safeFileName(id)+".log"), []byte(body), 0o644); err != nil {
				return res, err
			}
			res.Files++
			res.Lines += len(lines)
		}
	}
	runtime.EventsEmit(a.ctx, eventLogExport, LogExportProgress{Done: len(ids), Total: len(ids)})
	return res, nil
}

// safeFileName은 차량 ID를 파일 이름으로 쓸 때 경로 구분자를 막는다.
func safeFileName(id string) string {
	return strings.NewReplacer("/", "_", `\`, "_", ":", "_").Replace(id)
}
