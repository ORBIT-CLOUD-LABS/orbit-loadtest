package fleet

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClearFirmwareSkipsBusyVehicles(t *testing.T) {
	base := t.TempDir()
	mk := func(id, state string) string {
		d := filepath.Join(base, VolumePrefix+id, "_data")
		require.NoError(t, os.MkdirAll(filepath.Join(d, "downloads"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(d, "firmware"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(d, "downloads", "7.bin"), make([]byte, 64*1024), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(d, "firmware", "current.bin"), make([]byte, 64*1024), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(d, "state.json"), []byte(state), 0o644))
		return d
	}
	idle := mk("1209-1-A-0001", `{"status":"IDLE"}`)
	busy := mk("1209-1-A-0002", `{"status":"DOWNLOADING","pending_update":{"campaign_id":7}}`)

	out, err := exec.Command("sh", "-c", clearFirmwareCmd(base, []string{"1209-1-A-0001", "1209-1-A-0002", "gone"})).CombinedOutput()
	require.NoError(t, err, string(out))
	r := ParseFirmwareClear(string(out))

	assert.Equal(t, 1, r.Cleared)
	assert.Greater(t, r.FreedKB, int64(100))
	assert.Equal(t, []string{"1209-1-A-0002"}, r.Busy)
	assert.Equal(t, 1, r.Missing)
	assert.NoDirExists(t, filepath.Join(idle, "downloads"))
	assert.NoDirExists(t, filepath.Join(idle, "firmware"))
	assert.FileExists(t, filepath.Join(idle, "state.json"))
	assert.FileExists(t, filepath.Join(busy, "downloads", "7.bin"))
}
