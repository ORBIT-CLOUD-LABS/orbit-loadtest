package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/remote"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/schedule"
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

func TestNewSchedulerWithoutFileCannotBeEnabled(t *testing.T) {
	s, err := newScheduler("", t.TempDir(), scheduleDeps{})
	require.NoError(t, err)
	assert.ErrorIs(t, s.Enable(true, false), schedule.ErrNoConfig)
	assert.False(t, s.Status().CanBaseline)
}

func TestNewSchedulerReadsConfigAndLayout(t *testing.T) {
	dir := t.TempDir()
	layout, err := filepath.Abs("../../internal/fleetlayout/testdata/layout.json")
	require.NoError(t, err)
	cfg := `{"roundTimeoutMinutes": 180, "stopFile": "` + filepath.Join(dir, "STOP") + `", "fleetSwitchMinutes": 30,
		"layoutFile": "` + layout + `", "limits": {"values": {}, "campaignsAtOnce": 4},
		"standing": {"humanDir": "` + dir + `/human", "claudeDir": "` + dir + `/claude", "scenarioDir": "` + dir + `"}}`
	path := filepath.Join(dir, "schedule.json")
	require.NoError(t, os.WriteFile(path, []byte(cfg), 0o600))

	deps := scheduleDeps{cfg: runserver.Config{OTAAdminToken: "t"}, fleet: &fleet.Manager{}, runner: remote.Local{}}
	s, err := newScheduler(path, dir, deps)
	require.NoError(t, err)
	assert.True(t, s.Status().CanStanding)
	require.NoError(t, s.Enable(false, true))
	assert.True(t, s.Status().Standing)

	_, err = newScheduler(path, dir, scheduleDeps{fleet: &fleet.Manager{}})
	assert.ErrorIs(t, err, runserver.ErrNoOTAToken)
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

func TestInfraSSH(t *testing.T) {
	dir := t.TempDir()
	empty, key := filepath.Join(dir, "empty"), filepath.Join(dir, "key")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))
	require.NoError(t, os.WriteFile(key, []byte("-----BEGIN OPENSSH PRIVATE KEY-----\n"), 0o600))

	for _, o := range []options{{}, {faultHost: "astra"}, {faultHost: "astra", faultKeyFile: empty}} {
		_, ok, err := infraSSH(o)
		require.NoError(t, err)
		assert.False(t, ok, "주소·키가 없으면 인프라 장애를 받지 않는다: %+v", o)
	}
	s, ok, err := infraSSH(options{faultHost: "astra", faultKeyFile: key, dataDir: "/var/lib/orbit-runserver"})
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "/var/lib/orbit-runserver/orbit-fault-known_hosts", s.KnownHosts)
	assert.Equal(t, key, s.Key)

	_, _, err = infraSSH(options{faultHost: "astra", faultKeyFile: filepath.Join(dir, "missing")})
	assert.Error(t, err)
}
