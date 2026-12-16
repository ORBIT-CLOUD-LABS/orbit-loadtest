package catalog

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEveryFaultPartHasRecoveryPart(t *testing.T) {
	for _, p := range Parts() {
		if !p.IsFault() {
			assert.Empty(t, p.Recovery, p.ID)
			continue
		}
		r, ok := FindPart(p.Recovery)
		require.True(t, ok, "%s의 복구 짝 %q가 없다", p.ID, p.Recovery)
		assert.Equal(t, PartRecovery, r.Kind, p.ID)
	}
}

func TestPartIDsAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range Parts() {
		assert.False(t, seen[p.ID], p.ID)
		seen[p.ID] = true
	}
}

func TestInfraFaultsTakeTargetsOthersDoNot(t *testing.T) {
	for _, p := range Parts() {
		if p.Kind == PartInfraFault {
			assert.NotEmpty(t, p.Targets, p.ID)
		} else {
			assert.Empty(t, p.Targets, p.ID)
		}
	}
}

func TestTargetsHaveNoUntouchable(t *testing.T) {
	for _, tg := range Targets() {
		assert.False(t, IsUntouchable(tg.Name), tg.Name)
		assert.NotEmpty(t, tg.Pair, tg.Name)
	}
}

func TestIsUntouchable(t *testing.T) {
	for _, n := range []string{"vault", "VAULT", "log", "metric", "secure", "astra", "io", "astra:nginx", "vault-1", "io/orbit-server"} {
		assert.True(t, IsUntouchable(n), n)
	}
	for _, n := range []string{"fw-1", "rp-ota-2:nginx", "ota-main/orbit-server", "logger", "iot-1"} {
		assert.False(t, IsUntouchable(n), n)
	}
}

func TestPairConflicts(t *testing.T) {
	assert.Equal(t, []string{"fw"}, PairConflicts([]string{"fw-1", "fw-2"}))
	assert.Equal(t, []string{"rp-cdn"}, PairConflicts([]string{"rp-cdn-1:nginx", "rp-cdn-2"}))
	assert.Equal(t, []string{"ota"}, PairConflicts([]string{"ota-main-1", "ota-sub/traefik"}))
	assert.Empty(t, PairConflicts([]string{"ota-main-1", "ota-main-2", "cdn-sub-1"}))
	assert.Empty(t, PairConflicts([]string{"rp-core-1", "rp-ota-2"}))
}
