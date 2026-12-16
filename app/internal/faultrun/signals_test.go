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

func TestVIPRestoredNeedsOneOwnerAndEveryNode(t *testing.T) {
	both := []string{"host=fw-1", "host=fw-2"}
	base := Snapshot{VIP: map[string]string{"fw": "host=fw-1"}, VIPNodes: map[string][]string{"fw": both}}
	snap := func(owner string, nodes ...string) Snapshot {
		return Snapshot{VIP: map[string]string{"fw": owner}, VIPNodes: map[string][]string{"fw": nodes}}
	}

	// nopreempt: fw-1이 돌아왔지만 VIP는 fw-2에 남는다
	moved := snap("host=fw-2", both...)
	assert.True(t, moved.Changed(base), "감지는 지금처럼 주인 변화로 본다")
	assert.True(t, moved.Restored(base))
	assert.Equal(t, "VIP fw 주인 host=fw-1 → host=fw-2(nopreempt)", moved.vipMoved(base))

	// preempt(rp): 주인이 돌아왔다
	back := snap("host=fw-1", both...)
	assert.True(t, back.Restored(base))
	assert.Empty(t, back.vipMoved(base))

	down := snap("host=fw-2", "host=fw-2")
	assert.False(t, down.Restored(base), "한 노드가 돌아오지 않았다")
	// nopreempt로 주인이 fw-2에 남은 뒤 fw-1을 끄면 주인은 그대로고 노드만 사라진다
	afterMove := snap("host=fw-2", both...)
	assert.True(t, snap("host=fw-2", "host=fw-2").Changed(afterMove), "주인 아닌 노드가 꺼진 것도 감지한다")
	assert.Equal(t, "VIP fw 노드 host=fw-1 읽히지 않음", down.diff(base))

	none := snap("없음", both...)
	assert.False(t, none.Restored(base))
	assert.Equal(t, "VIP fw 주인 host=fw-1 → 없음", none.diff(base))
	assert.False(t, snap("host=fw-1 + host=fw-2", both...).Restored(base), "주인이 둘이다")

	// 노드 목록 없이 남긴 예전 기록은 주인이 같아야 한다
	legacy := Snapshot{VIP: base.VIP}
	assert.False(t, moved.Restored(legacy))
	assert.True(t, back.Restored(legacy))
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
	assert.Equal(t, Snapshot{
		VIP:      map[string]string{"ota": "instance=ota-main-1"},
		VIPNodes: map[string][]string{"ota": {"instance=ota-main-1", "instance=ota-main-2"}},
		Pods:     map[string]float64{"orbit-server": 3},
	}, s)

	none, err := PromSignals{Prom: fakeProm{}}.Read(context.Background(), f)
	require.NoError(t, err)
	assert.True(t, none.Empty())
}
