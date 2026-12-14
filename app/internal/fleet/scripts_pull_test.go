package fleet

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// 가짜 docker로 받기를 돌려, 몇 번 실패해도 다시 해 보고 끝내 실패하면 멈추는지 본다.
func TestPullScriptRetries(t *testing.T) {
	if testing.Short() {
		t.Skip("sleep 포함")
	}
	dir := t.TempDir()
	fake := `#!/bin/sh
n=$(cat "$DIR/n" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$DIR/n"
[ "$n" -ge "$OK_AT" ] && exit 0
echo "lookup ghcr.io on 127.0.0.53:53: server misbehaving" >&2; exit 1
`
	assert.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(fake), 0o755))
	run := func(okAt string) (string, error) {
		os.Remove(filepath.Join(dir, "n"))
		cmd := exec.Command("sh", "-c", strings.ReplaceAll(PullScript("ghcr.io/x/agent:1.4.0"), "sleep 3", "sleep 0"))
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "DIR="+dir, "OK_AT="+okAt)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	_, err := run("3")
	assert.NoError(t, err, "두 번 실패해도 세 번째에 받는다")
	out, err := run("99")
	assert.Error(t, err)
	assert.Contains(t, out, "server misbehaving")
}
