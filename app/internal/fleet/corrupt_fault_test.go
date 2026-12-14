package fleet

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCorruptFirmwareScriptOrder(t *testing.T) {
	s := CorruptFirmwareScript("docker:29-cli", []string{"v1"})
	assert.Less(t, indexOf(s, "docker kill"), indexOf(s, "docker run --rm"), "전원을 끊듯 바로 끈 뒤 바꾼다")
	assert.Less(t, indexOf(s, "docker run --rm"), indexOf(s, "docker start"))
}

func TestCorruptCmdChangesOnlyInstallingFile(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh 없음")
	}
	base := t.TempDir()
	orig := bytes.Repeat([]byte{0xAB}, 4096)
	write := func(id, status string, withFile bool) string {
		d := filepath.Join(base, VolumePrefix+id, "_data")
		require.NoError(t, os.MkdirAll(filepath.Join(d, "downloads"), 0o755))
		body := "{\n  \"vehicle_id\": \"V\",\n  \"status\": \"" + status + "\",\n  \"current_version\": \"1.0.0\",\n  \"pending_update\": {\n    \"campaign_id\": 42,\n    \"target_version\": \"1.1.0\"\n  }\n}\n"
		require.NoError(t, os.WriteFile(filepath.Join(d, "state.json"), []byte(body), 0o644))
		if withFile {
			require.NoError(t, os.WriteFile(filepath.Join(d, "downloads", "42.bin"), orig, 0o644))
		}
		return filepath.Join(d, "downloads", "42.bin")
	}
	inst := write("a", "INSTALLING", true)
	dl := write("b", "DOWNLOADING", true)
	write("c", "INSTALLING", false)
	out, err := exec.Command("sh", "-c", corruptCmd(base, []string{"a", "b", "c", "d"})).CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, CorruptResult{Corrupted: 1, Skipped: 1, Missing: 2}, ParseCorrupt(string(out)))

	got, _ := os.ReadFile(inst)
	assert.Len(t, got, len(orig), "크기는 그대로")
	assert.NotEqual(t, orig, got)
	assert.Equal(t, orig[:2048], got[:2048])
	same, _ := os.ReadFile(dl)
	assert.Equal(t, orig, same)
}

func TestPowerCutScript(t *testing.T) {
	s := PowerCutScript("docker:29-cli", []string{"v1", "v2"}, 20)
	assert.Less(t, indexOf(s, "docker run --rm"), indexOf(s, "docker kill $cut"), "상태를 확인한 뒤 끈다")
	assert.Contains(t, s, "sleep 20; docker start $cut")
	assert.NotContains(t, PowerCutScript("d", []string{"v1"}, -1), "docker start")
	r := ParsePowerCut("cut v1\ncut v3\nchecked 5\n")
	assert.Equal(t, PowerCutResult{Checked: 5, Cut: []string{"v1", "v3"}}, r)
}

func TestInstallingCmd(t *testing.T) {
	base := t.TempDir()
	for id, st := range map[string]string{"a": "INSTALLING", "b": "IDLE"} {
		d := filepath.Join(base, VolumePrefix+id, "_data")
		require.NoError(t, os.MkdirAll(d, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(d, "state.json"), []byte(`{"status": "`+st+`"}`), 0o644))
	}
	out, err := exec.Command("sh", "-c", installingCmd(base, []string{"a", "b", "c"})).CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, "a\n", string(out))
}
