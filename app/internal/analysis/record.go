package analysis

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/redact"
)

// WriteJobFile은 회차 보고서 폴더(Dirs.Job)에 파일 하나를 쓴다. 실행 서버의 작업 큐(runqueue.Queue.WriteFile)가
// 채운다. 보고서 폴더는 큐가 주인이라 권한·바꿔 쓰기를 큐에 맡긴다.
type WriteJobFile func(jobID int64, name string, data []byte) error

// PublishRecord는 검사를 통과한 기록지를 가림 필터를 거쳐 회차 보고서 폴더의 record.md로 쓴다. 기록지는 보고서
// 폴더의 패널 사진(./첨부/...)을 가리키므로 같은 폴더에 있어야 사진이 열린다.
func PublishRecord(d Dirs, runID string, jobID int64, write WriteJobFile) error {
	doc, err := os.ReadFile(filepath.Join(d.Result(runID), RecordFile))
	if err != nil {
		return fmt.Errorf("기록지: %w", err)
	}
	if err := write(jobID, RecordFile, []byte(redact.Default().String(string(doc)))); err != nil {
		return fmt.Errorf("기록지 옮기기: %w", err)
	}
	return nil
}
