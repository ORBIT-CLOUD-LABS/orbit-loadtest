package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckLoopback(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:8740", "[::1]:8740", "localhost:8740", "127.0.0.2:1"} {
		assert.NoError(t, checkLoopback(ok), ok)
	}
	for _, bad := range []string{":8740", "0.0.0.0:8740", "192.168.100.50:8740", "io.orbit-labs.space:8740", "127.0.0.1"} {
		assert.Error(t, checkLoopback(bad), bad)
	}
}

func TestParseFlags(t *testing.T) {
	o, err := parseFlags([]string{"-ota-token-file", "/run/credentials/x/ota-admin-token"})
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:8740", o.listen)
	assert.Equal(t, "/etc/orbit-loadtest/agent.env", o.envFile)
	assert.NotEmpty(t, o.images.Agent)

	assert.Empty(t, o.vaultRoleID, "AppRole이 없으면 자동 회차만 돌리지 않는다")

	_, err = parseFlags([]string{"-ota-token-file", "t", "-vault-role-id", "r"})
	assert.ErrorContains(t, err, "-vault-secret-id-file")
	_, err = parseFlags(nil)
	assert.ErrorContains(t, err, "-ota-token-file")
	_, err = parseFlags([]string{"-ota-token-file", "t", "-listen", "0.0.0.0:8740"})
	assert.ErrorContains(t, err, "로컬 주소")
}

func TestReadSecret(t *testing.T) {
	p := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(p, []byte("  abc\n"), 0o600))
	s, err := readSecret(p)
	require.NoError(t, err)
	assert.Equal(t, "abc", s)
	s, err = readSecret("")
	require.NoError(t, err)
	assert.Empty(t, s)
}
