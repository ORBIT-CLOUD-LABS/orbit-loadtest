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

func target(t *testing.T, name string) Target {
	t.Helper()
	tg, ok := FindTarget(name)
	require.True(t, ok, name)
	return tg
}

func TestTargetSlot(t *testing.T) {
	for name, want := range map[string]string{
		"fw-1":                  "fw-1",
		"rp-cdn-2:nginx":        "rp-cdn-2",
		"rp-cdn-2:keepalived":   "rp-cdn-2",
		"ota-main-3:k3s":        "ota-main-3",
		"ota-main/orbit-server": "ota-main/orbit-server",
	} {
		assert.Equal(t, want, target(t, name).Slot(), name)
	}
}

func TestTargetConflict(t *testing.T) {
	for _, c := range []struct{ a, b, want string }{
		// 장비가 다르고 쌍이 다르면 함께 넣는다
		{"fw-1", "rp-ota-1", ""},
		{"rp-ota-1:nginx", "ota-main-1", ""},
		{"rp-ota-1", "rp-cdn-2", ""},
		// 같은 쌍 같은 쪽의 다른 장비도 함께 넣는다
		{"ota-main-1", "ota-main-2", ""},
		{"ota-main-1", "ota-main/orbit-server", ""},
		{"ota-main/orbit-server", "ota-main/traefik", ""},
		// VM과 그 VM의 서비스는 같은 장비다
		{"rp-cdn-2", "rp-cdn-2", "같은 장비(rp-cdn-2)"},
		{"rp-cdn-2", "rp-cdn-2:nginx", "같은 장비(rp-cdn-2)"},
		{"rp-cdn-2:nginx", "rp-cdn-2:keepalived", "같은 장비(rp-cdn-2)"},
		{"ota-main/orbit-server", "ota-main/orbit-server", "같은 장비(ota-main/orbit-server)"},
		// 같은 쌍의 반대쪽
		{"fw-1", "fw-2", "같은 쌍(fw)의 반대쪽(fw-2)"},
		{"rp-ota-2:nginx", "rp-ota-1", "같은 쌍(rp-ota)의 반대쪽(rp-ota-1)"},
		{"ota-sub-1", "ota-main-3:k3s", "같은 쌍(ota)의 반대쪽(ota-main-3:k3s)"},
		{"cdn-sub/edge", "cdn-main-1", "같은 쌍(cdn)의 반대쪽(cdn-main-1)"},
	} {
		got := target(t, c.a).Conflict(target(t, c.b))
		if c.want == "" {
			assert.Empty(t, got, "%s, %s", c.a, c.b)
			continue
		}
		assert.Contains(t, got, c.want, "%s, %s", c.a, c.b)
		assert.NotEmpty(t, target(t, c.b).Conflict(target(t, c.a)), "순서를 바꿔도 막는다: %s, %s", c.b, c.a)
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
