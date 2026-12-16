package faultrun

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
)

func TestSnapshotChangedAndRestored(t *testing.T) {
	base := Snapshot{VIP: map[string]string{"ota": "instance=ota-main-1"}, Pods: map[string]float64{"orbit-server": 3, "traefik": 2}}

	scaled := Snapshot{VIP: base.VIP, Pods: map[string]float64{"orbit-server": 5, "traefik": 2}}
	assert.False(t, scaled.Changed(base), "부하로 파드가 늘어난 것은 장애가 아니다")
	assert.True(t, scaled.Restored(base))

	down := Snapshot{VIP: base.VIP, Pods: map[string]float64{"orbit-server": 0, "traefik": 2}}
	assert.True(t, down.Changed(base))
	assert.Equal(t, "orbit-server 파드 3 → 0", down.diff(base))

	moved := Snapshot{VIP: map[string]string{"ota": "instance=ota-main-2"}, Pods: base.Pods}
	assert.Equal(t, "VIP ota 주인 instance=ota-main-1 → instance=ota-main-2", moved.diff(base))

	missing := Snapshot{}
	assert.False(t, missing.Restored(base), "읽히지 않는 신호는 돌아오지 않은 것으로 본다")
}

func TestPodQuery(t *testing.T) {
	q := func(name string) string {
		tg, ok := catalog.FindTarget(name)
		require.True(t, ok, name)
		return podQuery(tg)
	}
	assert.Empty(t, q("rp-cdn-1"), "fw·rp는 파드가 없다")
	assert.Equal(t, `sum by (deployment) (kube_deployment_status_replicas_available{cluster="ota-main",namespace=~"ota|cdn|kube-system"})`, q("ota-main-2"))
	assert.Equal(t, q("ota-main-2"), q("ota-main-2:k3s"))
	assert.Equal(t, `sum by (deployment) (kube_deployment_status_replicas_available{cluster="cdn-sub",namespace=~"ota|cdn|kube-system",deployment=~"edge-.*"})`, q("cdn-sub/edge"))
	// 모든 워크로드 대상에 Deployment 조건이 있다
	for _, tg := range catalog.Targets() {
		if tg.Class == catalog.TargetWorkload {
			assert.NotContains(t, podQuery(tg), `deployment=~""`, tg.Name)
		}
	}
}

type fakeProm map[string][]grafana.PromSample

func (p fakeProm) PromInstant(_ context.Context, q string, _ time.Time) ([]grafana.PromSample, error) {
	return p[q], nil
}

func TestPromSignalsRead(t *testing.T) {
	f, err := faults.NewInfraFault("infra.deployment-zero", "ota-main/orbit-server", 60)
	require.NoError(t, err)
	p := fakeProm{
		`orbit_vip_owner{pair="ota"}`: {
			{Metric: map[string]string{"__name__": "orbit_vip_owner", "pair": "ota", "instance": "ota-main-2"}, Value: 0},
			{Metric: map[string]string{"__name__": "orbit_vip_owner", "pair": "ota", "instance": "ota-main-1"}, Value: 1},
		},
		podQuery(f.Target): {{Metric: map[string]string{"deployment": "orbit-server"}, Value: 3}},
	}
	s, err := PromSignals{Prom: p}.Read(context.Background(), f)
	require.NoError(t, err)
	assert.Equal(t, Snapshot{VIP: map[string]string{"ota": "instance=ota-main-1"}, Pods: map[string]float64{"orbit-server": 3}}, s)

	none, err := PromSignals{Prom: fakeProm{}}.Read(context.Background(), f)
	require.NoError(t, err)
	assert.True(t, none.Empty())
}
