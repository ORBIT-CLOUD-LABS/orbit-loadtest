package analysis

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/redact"
)

// recordMode는 보고서 폴더에 두는 기록지 권한이다. 다른 보고서 파일처럼 실행 서버 그룹(분석 계정)이 읽는다.
const recordMode = 0o640

// PublishRecord는 검사를 통과한 기록지를 가림 필터를 거쳐 회차 보고서 폴더(Dirs.Job)의 record.md로 둔다.
// 기록지는 보고서 폴더의 패널 사진(./첨부/...)을 가리키므로 같은 폴더에 있어야 사진이 열린다.
func PublishRecord(d Dirs, runID string, jobID int64) error {
	doc, err := os.ReadFile(filepath.Join(d.Result(runID), RecordFile))
	if err != nil {
		return fmt.Errorf("기록지: %w", err)
	}
	dir := d.Job(jobID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("기록지 옮기기: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+RecordFile+".*")
	if err != nil {
		return fmt.Errorf("기록지 옮기기: %w", err)
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(redact.Default().String(string(doc)))
	if err == nil {
		err = tmp.Chmod(recordMode)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(dir, RecordFile))
	}
	if err != nil {
		return fmt.Errorf("기록지 옮기기: %w", err)
	}
	return nil
}
