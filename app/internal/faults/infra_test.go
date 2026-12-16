package faults

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// scriptRunner는 받은 스크립트를 남기고, fail에 든 스크립트는 실패로 답한다.
type scriptRunner struct {
	scripts []string
	fail    map[string]int // 스크립트 → 종료 코드(2는 거부, 1은 넣다가 실패)
}

func (r *scriptRunner) Run(_ context.Context, script string) (string, error) {
	r.scripts = append(r.scripts, script)
	if code := r.fail[script]; code != 0 {
		err := exec.Command("sh", "-c", fmt.Sprintf("exit %d", code)).Run()
		return "", fmt.Errorf("ssh io: %w: 장애 스크립트 실패", err)
	}
	return "ok\n", nil
}

func (r *scriptRunner) Stream(context.Context, string, func(string)) error { return nil }

func TestOptionsComeFromCatalog(t *testing.T) {
	o := Options()
	var ids []string
	for _, k := range o.Kinds {
		ids = append(ids, k.ID)
		p, ok := catalog.FindPart(k.ID)
		require.True(t, ok)
		assert.Equal(t, catalog.PartInfraFault, p.Kind)
		rec, _ := catalog.FindPart(p.Recovery)
		assert.Equal(t, rec.Name, k.RecoveryName)
	}
	assert.Contains(t, ids, "infra.vm-poweroff")
	assert.Len(t, o.Targets, len(catalog.Targets()))
	for _, tg := range o.Targets {
		assert.False(t, catalog.IsUntouchable(tg.Name), tg.Name)
	}
}

func TestNewInfraFaultRejectsOffList(t *testing.T) {
	for _, c := range []struct {
		part, target string
		sec          int
	}{
		{"infra.vm-poweroff", "vault-1", 60},             // 손대지 않는 대상
		{"infra.vm-poweroff", "rp-cdn-9", 60},            // 목록에 없는 대상
		{"infra.vm-poweroff", "rp-cdn-1:nginx", 60},      // 갈래가 다름
		{"vehicle.netem", "rp-cdn-1", 60},                // 인프라 장애가 아님
		{"recovery.vm-start", "rp-cdn-1", 0},             // 복구 부품
		{"infra.vm-poweroff", "rp-cdn-1", 0},             // 길이 없음
		{"infra.vm-poweroff", "rp-cdn-1", 3601},          // 길이 상한
		{"infra.pod-delete", "ota-main/orbit-server", 5}, // 길이를 받지 않음
	} {
		_, err := NewInfraFault(c.part, c.target, c.sec)
		assert.Error(t, err, "%s %s %d", c.part, c.target, c.sec)
	}
}

// catalog에 인프라 장애 부품을 더하면 Impact에도 무엇이 멈추는지 적는다.
func TestImpactDescribesEveryKind(t *testing.T) {
	o := Options()
	for _, k := range o.Kinds {
		for _, tg := range o.Targets {
			if tg.Class != k.Targets {
				continue
			}
			sec := 0
			if k.Timed {
				sec = 60
			}
			f, err := NewInfraFault(k.ID, tg.Name, sec)
			require.NoError(t, err)
			assert.NotContains(t, f.Impact(), k.Name+": ", k.ID)
			break
		}
	}
}

func TestImpactNamesOtherSide(t *testing.T) {
	f, err := NewInfraFault("infra.vm-poweroff", "rp-cdn-1", 60)
	require.NoError(t, err)
	assert.Equal(t, "VM 강제 종료 rp-cdn-1 60초", f.Label())
	assert.Contains(t, f.Impact(), "rp-cdn-1 VM이 꺼집니다")
	assert.Contains(t, f.Impact(), "같은 쌍의 rp-cdn-2가 받아야")
	assert.Contains(t, f.Impact(), "60초 뒤 VM 켜기")

	s, err := NewInfraFault("infra.service-stop", "rp-cdn-2:nginx", 30)
	require.NoError(t, err)
	assert.Contains(t, s.Impact(), "같은 쌍의 rp-cdn-1:nginx가")
	assert.NotContains(t, s.Impact(), "keepalived")

	w, err := NewInfraFault("infra.pod-delete", "ota-main/orbit-server", 0)
	require.NoError(t, err)
	assert.Contains(t, w.Impact(), "같은 쌍의 ota-sub/orbit-server가")
	assert.Contains(t, w.Impact(), "바로 새 파드 준비 기다리기")
}

func TestInjectInfraRecoversAfterDuration(t *testing.T) {
	r := &scriptRunner{}
	var waited time.Duration
	inj := Injector{Runner: r, Wait: func(_ context.Context, d time.Duration) error { waited = d; return nil }}
	f, err := NewInfraFault("infra.vm-poweroff", "rp-cdn-1", 60)
	require.NoError(t, err)

	pinned := false
	res, err := inj.InjectInfra(context.Background(), f, func(string) { pinned = true })
	require.NoError(t, err)
	assert.True(t, pinned)
	assert.True(t, res.Recovered)
	assert.Equal(t, 60*time.Second, waited)
	assert.Equal(t, []string{
		"ssh -o BatchMode=yes orbit-fault 'infra.vm-poweroff' 'rp-cdn-1'\n",
		"ssh -o BatchMode=yes orbit-fault 'recovery.vm-start' 'rp-cdn-1'\n",
	}, r.scripts)
	for _, s := range r.scripts {
		shellOK(t, s)
	}
}

func TestInjectInfraStopsWhenRejected(t *testing.T) {
	r := &scriptRunner{fail: map[string]int{InfraScript("infra.vm-poweroff", "fw-1"): rejectExitCode}}
	inj := Injector{Runner: r, Wait: func(context.Context, time.Duration) error { t.Fatal("넣지 못했는데 기다림"); return nil }}
	f, err := NewInfraFault("infra.vm-poweroff", "fw-1", 10)
	require.NoError(t, err)

	res, err := inj.InjectInfra(context.Background(), f, func(string) { t.Fatal("넣지 못했는데 핀") })
	assert.Error(t, err)
	assert.False(t, res.Recovered)
	assert.Len(t, r.scripts, 1)
}

func TestInjectInfraRecoversWhenInjectFails(t *testing.T) {
	r := &scriptRunner{fail: map[string]int{InfraScript("infra.deployment-zero", "cdn-main/edge"): 1}}
	inj := Injector{Runner: r, Wait: func(context.Context, time.Duration) error { t.Fatal("넣지 못했는데 기다림"); return nil }}
	f, err := NewInfraFault("infra.deployment-zero", "cdn-main/edge", 10)
	require.NoError(t, err)

	res, err := inj.InjectInfra(context.Background(), f, func(string) { t.Fatal("넣지 못했는데 핀") })
	assert.Error(t, err)
	assert.True(t, res.Recovered)
	assert.Equal(t, []string{
		InfraScript("infra.deployment-zero", "cdn-main/edge"),
		InfraScript("recovery.deployment-restore", "cdn-main/edge"),
	}, r.scripts)
}

func TestInjectInfraRecoversWhenCanceled(t *testing.T) {
	r := &scriptRunner{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	inj := Injector{Runner: r}
	f, err := NewInfraFault("infra.deployment-zero", "cdn-main/edge", 600)
	require.NoError(t, err)

	res, err := inj.InjectInfra(ctx, f, nil)
	assert.ErrorIs(t, err, context.Canceled)
	assert.True(t, res.Recovered)
	assert.Equal(t, InfraScript("recovery.deployment-restore", "cdn-main/edge"), r.scripts[1])
}

func TestInfraStatusAndRecover(t *testing.T) {
	r := &scriptRunner{}
	inj := Injector{Runner: r}
	_, err := inj.InfraStatus(context.Background())
	require.NoError(t, err)
	f, err := FindInfraFault("infra.vm-nic-down", "ota-sub-2")
	require.NoError(t, err)
	_, err = inj.RecoverInfra(context.Background(), f)
	require.NoError(t, err)
	assert.Equal(t, []string{InfraScript("status"), InfraScript("recovery.vm-nic-up", "ota-sub-2")}, r.scripts)
}

func TestPinCategory(t *testing.T) {
	cat := func(name string) string {
		tg, ok := catalog.FindTarget(name)
		assert.True(t, ok, name)
		return PinCategory(tg.Pair)
	}
	assert.Equal(t, "NETWORK", cat("fw-1"))
	assert.Equal(t, "CDN", cat("rp-cdn-1"))
	assert.Equal(t, "CDN", cat("cdn-sub/edge"))
	assert.Equal(t, "SERVER", cat("ota-main-2:k3s"))
	// 핀은 모르는 분류를 거부하므로 모든 대상이 핀 분류 안에 들어야 한다
	for _, tg := range catalog.Targets() {
		assert.True(t, slices.Contains(scenario.PinCategories, PinCategory(tg.Pair)), tg.Name)
	}
}

func TestInfraSSHWithKey(t *testing.T) {
	s := InfraSSH{Host: "10.0.0.5", Key: "/run/credentials/orbit-runserver.service/orbit-fault-key", KnownHosts: "/var/lib/orbit-runserver/orbit-fault-known_hosts"}
	got := s.Script("status")
	assert.Equal(t, "ssh -o BatchMode=yes -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new -i '/run/credentials/orbit-runserver.service/orbit-fault-key' -o UserKnownHostsFile='/var/lib/orbit-runserver/orbit-fault-known_hosts' 'orbit-fault@10.0.0.5' 'status'\n", got)
	shellOK(t, got)
	assert.Equal(t, "ssh -o BatchMode=yes orbit-fault 'status'\n", InfraSSH{}.Script("status"))
}
