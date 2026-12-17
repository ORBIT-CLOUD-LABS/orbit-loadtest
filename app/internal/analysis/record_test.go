package analysis

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublishRecordRedactsIntoJobFolder(t *testing.T) {
	d := Dirs{Data: t.TempDir()}
	writeFile(t, filepath.Join(d.Result(runID), RecordFile), goodRecord+"\nVIP 주인 10.10.20.31 → 10.10.20.32, Authorization: Bearer abcdef0123456789\n")

	require.NoError(t, PublishRecord(d, runID, 12))
	b, err := os.ReadFile(filepath.Join(d.Job(12), RecordFile))
	require.NoError(t, err)
	assert.Contains(t, string(b), "## 11. 원자료")
	assert.NotContains(t, string(b), "10.10.20.31", "사설 IP는 VM 이름으로 바꾼다")
	assert.NotContains(t, string(b), "abcdef0123456789", "비밀값은 가린다")
	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(d.Job(12), RecordFile))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(recordMode), st.Mode().Perm())
	}
}

func TestPublishRecordWithoutRecord(t *testing.T) {
	assert.ErrorContains(t, PublishRecord(Dirs{Data: t.TempDir()}, runID, 12), "기록지")
}
