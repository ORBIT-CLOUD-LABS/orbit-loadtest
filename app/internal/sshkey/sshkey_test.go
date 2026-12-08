package sshkey

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIdentityFiles(t *testing.T) {
	out := "user orbit\nidentityfile ~/.ssh/id_ed25519\nidentityfile /keys/other\nport 22\n"
	assert.Equal(t, []string{"/Users/me/.ssh/id_ed25519", "/keys/other"}, IdentityFiles(out, "/Users/me"))
}

// AppendScript는 두 번 돌려도 한 줄만 남아야 한다. 따옴표가 든 주석도 그대로 들어가야 한다.
func TestAppendScriptIsIdempotent(t *testing.T) {
	home := t.TempDir()
	line := "ssh-ed25519 AAAAC3Nza it's-me"
	sh := func(script string) string {
		cmd := exec.Command("sh", "-c", script)
		cmd.Env = append(os.Environ(), "HOME="+home)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return string(out)
	}
	assert.Equal(t, "no\n", sh(CheckScript(line)))
	assert.Equal(t, "ok\n", sh(AppendScript(line)))
	assert.Equal(t, "ok\n", sh(AppendScript(line)))
	b, err := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
	require.NoError(t, err)
	assert.Equal(t, line+"\n", string(b))
	assert.Equal(t, "yes\n", sh(CheckScript(line)))
	st, err := os.Stat(filepath.Join(home, ".ssh", "authorized_keys"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())
	assert.False(t, strings.Contains(AppendScript(line), "\n\n"))
}
