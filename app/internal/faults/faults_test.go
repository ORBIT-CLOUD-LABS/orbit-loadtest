package faults

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNetemScript(t *testing.T) {
	s, err := NetemScript([]string{"v1", "v2"}, Netem{DelayMS: 300, JitterMS: 50, LossPercent: 5}, "nicolaka/netshoot:v0.17")
	require.NoError(t, err)
	assert.Contains(t, s, "--net container:'v1' --cap-add NET_ADMIN")
	assert.Contains(t, s, "tc qdisc replace dev eth0 root netem delay 300ms 50ms loss 5%")
	assert.Equal(t, 2, strings.Count(s, "echo ok"))
	shellOK(t, s)

	_, err = NetemScript([]string{"v1"}, Netem{}, "x")
	assert.Error(t, err)
	_, err = NetemScript([]string{"v1"}, Netem{LossPercent: 120}, "x")
	assert.Error(t, err)
}

func TestOtherScripts(t *testing.T) {
	shellOK(t, ClearNetemScript([]string{"v1"}, "x"))
	shellOK(t, DisconnectScript([]string{"v1"}))
	r := ReconnectScript([]string{"v1"}, func(string) string { return "fleet-0" })
	assert.Contains(t, r, "docker network connect 'fleet-0' 'v1'")
	shellOK(t, r)

	k := KillScript([]string{"v1", "v2"}, 5)
	assert.Contains(t, k, "docker kill 'v1' 'v2'")
	assert.Contains(t, k, "sleep 5")
	assert.Contains(t, k, "docker start 'v1' 'v2'")
	assert.NotContains(t, KillScript([]string{"v1"}, -1), "docker start")
	shellOK(t, k)
}

func shellOK(t *testing.T, script string) {
	t.Helper()
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s\n%s", out, script)
}
