package analysis

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublishRecordRedactsIntoJobFolder(t *testing.T) {
	d := Dirs{Data: t.TempDir()}
	writeFile(t, filepath.Join(d.Result(runID), RecordFile), goodRecord+"\nVIP 주인 10.10.20.31 → 10.10.20.32, Authorization: Bearer abcdef0123456789\n")

	var got struct {
		job  int64
		name string
		data string
	}
	require.NoError(t, PublishRecord(d, runID, 12, func(job int64, name string, data []byte) error {
		got.job, got.name, got.data = job, name, string(data)
		return nil
	}))
	assert.Equal(t, int64(12), got.job)
	assert.Equal(t, RecordFile, got.name)
	assert.Contains(t, got.data, "## 11. 원자료")
	assert.NotContains(t, got.data, "10.10.20.31", "사설 IP는 VM 이름으로 바꾼다")
	assert.NotContains(t, got.data, "abcdef0123456789", "비밀값은 가린다")
}

// TestClaudeGuideHasRecordSections는 분석 지침(analysis/CLAUDE.md)의 기록지 양식에 실행 서버가 검사하는 절이
// 모두 있는지 본다. 양식이나 RecordSections 하나만 바꾸면 걸린다.
func TestClaudeGuideHasRecordSections(t *testing.T) {
	b, err := os.ReadFile("../../../analysis/CLAUDE.md")
	require.NoError(t, err)
	assert.Empty(t, missingHeadings(b, RecordSections))
}

func TestPublishRecordErrors(t *testing.T) {
	ok := func(int64, string, []byte) error { return nil }
	assert.ErrorContains(t, PublishRecord(Dirs{Data: t.TempDir()}, runID, 12, ok), "기록지")

	d := Dirs{Data: t.TempDir()}
	writeFile(t, filepath.Join(d.Result(runID), RecordFile), goodRecord)
	err := PublishRecord(d, runID, 12, func(int64, string, []byte) error { return errors.New("작업 12은 아직 끝나지 않았습니다") })
	assert.ErrorContains(t, err, "기록지 옮기기")
}
