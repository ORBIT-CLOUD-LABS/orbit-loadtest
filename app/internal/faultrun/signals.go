package faultrun

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
)

// Snapshot은 감지 신호를 한 번 읽은 값이다.
type Snapshot struct {
	// VIP는 쌍마다 VIP 주인이다(orbit_vip_owner가 1인 줄의 label). 주인이 없으면 "없음"이다.
	VIP map[string]string `json:"vip,omitempty"`
	// VIPNodes는 쌍마다 orbit_vip_owner 줄(0이든 1이든)이 읽힌 노드다(정렬됨). Prometheus가 노드의
	// node_exporter를 직접 수집하므로 수집에 실패하면 그 줄이 바로 사라진다. 줄이 읽히면 살아 있는 노드다.
	VIPNodes map[string][]string `json:"vipNodes,omitempty"`
	// Pods는 Deployment마다 준비된 파드 수다(kube_deployment_status_replicas_available).
	Pods map[string]float64 `json:"pods,omitempty"`
}

// Empty는 읽은 신호가 하나도 없는지다.
func (s Snapshot) Empty() bool { return len(s.VIP) == 0 && len(s.Pods) == 0 }

// Changed는 base(넣기 전)와 비교해 장애가 보이는지다. VIP 주인이 바뀌었거나, 넣기 전에 읽힌 쌍의 노드가
// 사라졌거나(VIP를 갖지 않은 노드를 끈 때), 파드가 줄었으면 참이다.
// 부하로 파드가 늘어나는 것(HPA)은 장애로 보지 않는다. 지금 읽히지 않는 신호(수집 공백)는 비교하지 않는다.
func (s Snapshot) Changed(base Snapshot) bool {
	for pair, was := range base.VIP {
		now, ok := s.VIP[pair]
		if !ok {
			continue
		}
		if now != was || len(s.missingNodes(base, pair)) > 0 {
			return true
		}
	}
	for d, was := range base.Pods {
		if now, ok := s.Pods[d]; ok && now < was {
			return true
		}
	}
	return false
}

// Restored는 base(넣기 전)로 돌아왔는지다. 쌍마다 VIP 주인이 하나이고 넣기 전에 읽힌 노드가 모두 다시
// 읽히며, 파드가 넣기 전 수 이상이면 참이다. 주인이 넣기 전과 달라도 된다: nopreempt 쌍(fw)은 돌아온
// 노드가 VIP를 되찾지 않는다. 넣기 전에 있던 신호가 지금 읽히지 않으면 돌아오지 않은 것으로 본다.
func (s Snapshot) Restored(base Snapshot) bool { return s.diff(base) == "" }

// diff는 base와 다른 점(원래대로가 아닌 점)을 한 줄로 적는다. 원래대로면 빈 문자열이다.
func (s Snapshot) diff(base Snapshot) string {
	var out []string
	for _, pair := range slices.Sorted(maps.Keys(base.VIP)) {
		now, was := s.VIP[pair], base.VIP[pair]
		// 노드 목록이 없는 기록(#145 전에 남긴 기록)은 노드가 살았는지 몰라, 넣기 전에도 주인이 하나가 아니었으면
		// 그 상태가 원래대로라 예전처럼 주인이 같아야 한다.
		sameOwnerOnly := len(base.VIPNodes[pair]) == 0 || !singleOwner(was)
		if now != was && (sameOwnerOnly || !singleOwner(now)) {
			out = append(out, fmt.Sprintf("VIP %s 주인 %s → %s", pair, was, orNone(now)))
		}
		for _, n := range s.missingNodes(base, pair) {
			out = append(out, fmt.Sprintf("VIP %s 노드 %s 읽히지 않음", pair, n))
		}
	}
	for _, d := range slices.Sorted(maps.Keys(base.Pods)) {
		now, ok := s.Pods[d]
		if was := base.Pods[d]; !ok || now < was {
			out = append(out, fmt.Sprintf("%s 파드 %.0f → %.0f", d, was, now))
		}
	}
	return strings.Join(out, ", ")
}

// vipMoved는 원래대로 돌아왔지만 VIP 주인이 base와 다른 쌍을 적는다(nopreempt 쌍). 없으면 빈 문자열이다.
// Restored가 참일 때 부른다.
func (s Snapshot) vipMoved(base Snapshot) string {
	var out []string
	for _, pair := range slices.Sorted(maps.Keys(base.VIP)) {
		if now, was := s.VIP[pair], base.VIP[pair]; now != was {
			out = append(out, fmt.Sprintf("VIP %s 주인 %s → %s(nopreempt)", pair, was, now))
		}
	}
	return strings.Join(out, ", ")
}

// missingNodes는 넣기 전에 읽힌 pair 쌍의 노드 가운데 지금 읽히지 않는 노드다.
func (s Snapshot) missingNodes(base Snapshot, pair string) []string {
	var out []string
	for _, n := range base.VIPNodes[pair] {
		if !slices.Contains(s.VIPNodes[pair], n) {
			out = append(out, n)
		}
	}
	return out
}

// singleOwner는 주인이 하나 읽혔는지다(읽히지 않음·없음·둘 이상이 아님).
func singleOwner(owner string) bool {
	return owner != "" && owner != noOwner && !strings.Contains(owner, ownerSep)
}

func orNone(s string) string {
	if s == "" {
		return "읽히지 않음"
	}
	return s
}

// Signals는 장애 대상의 감지 신호를 읽는다.
type Signals interface {
	Read(ctx context.Context, f faults.InfraFault) (Snapshot, error)
}

// Prom은 Prometheus 즉시 조회다. grafana.Client(Grafana 데이터 소스 프록시)가 채운다.
type Prom interface {
	PromInstant(ctx context.Context, query string, at time.Time) ([]grafana.PromSample, error)
}

// PromSignals는 Prometheus(Grafana 경유)에서 감지 신호를 읽는다. 구간 리포트(rangereport)와 같은 길이다.
type PromSignals struct {
	Prom Prom
	// Now가 nil이면 time.Now다.
	Now func() time.Time
}

// vipOwnerMetric은 쌍마다 VIP를 가진 VM이 1인 지표다(orbit-infrastructure keepalived 수집).
const vipOwnerMetric = "orbit_vip_owner"

// Read는 대상 쌍의 VIP 주인과, 대상이 클러스터면 그 클러스터의 Deployment별 준비된 파드 수를 읽는다.
func (p PromSignals) Read(ctx context.Context, f faults.InfraFault) (Snapshot, error) {
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	at := now()
	s := Snapshot{}
	if f.Target.Pair != "" {
		res, err := p.Prom.PromInstant(ctx, fmt.Sprintf(`%s{pair=%q}`, vipOwnerMetric, f.Target.Pair), at)
		if err != nil {
			return Snapshot{}, fmt.Errorf("VIP 주인 읽기: %w", err)
		}
		if len(res) > 0 {
			s.VIP = map[string]string{f.Target.Pair: vipOwner(res)}
			s.VIPNodes = map[string][]string{f.Target.Pair: vipNodes(res)}
		}
	}
	if q := podQuery(f.Target); q != "" {
		res, err := p.Prom.PromInstant(ctx, q, at)
		if err != nil {
			return Snapshot{}, fmt.Errorf("파드 수 읽기: %w", err)
		}
		for _, r := range res {
			if s.Pods == nil {
				s.Pods = map[string]float64{}
			}
			s.Pods[r.Metric["deployment"]] = r.Value
		}
	}
	return s, nil
}

// noOwner·ownerSep은 주인이 없을 때의 이름과, 주인이 둘 이상일 때 잇는 글자다.
const (
	noOwner  = "없음"
	ownerSep = " + "
)

// vipOwner는 값이 1인 줄의 노드 이름을 주인 이름으로 쓴다. 둘이면 함께 적는다.
func vipOwner(res []grafana.PromSample) string {
	var owners []string
	for _, r := range res {
		if r.Value == 1 {
			owners = append(owners, nodeName(r))
		}
	}
	if len(owners) == 0 {
		return noOwner
	}
	slices.Sort(owners)
	return strings.Join(owners, ownerSep)
}

// vipNodes는 줄이 읽힌 노드 이름이다(정렬됨).
func vipNodes(res []grafana.PromSample) []string {
	nodes := make([]string, 0, len(res))
	for _, r := range res {
		nodes = append(nodes, nodeName(r))
	}
	slices.Sort(nodes)
	return slices.Compact(nodes)
}

// nodeName은 줄의 label(지표 이름·쌍 제외)을 이어 노드 이름으로 쓴다.
func nodeName(r grafana.PromSample) string {
	var labels []string
	for _, k := range slices.Sorted(maps.Keys(r.Metric)) {
		if k != "__name__" && k != "pair" {
			labels = append(labels, k+"="+r.Metric[k])
		}
	}
	return strings.Join(labels, ",")
}

// workloadDeployments는 워크로드 대상의 Deployment 이름 조건이다(장애 스크립트 workload_deployments와 같다).
var workloadDeployments = map[string]string{
	"orbit-server": "orbit-server",
	"edge":         "edge-.*",
	"traefik":      "traefik",
}

// podQuery는 대상이 클러스터(VM·k3s·워크로드)면 그 클러스터의 Deployment별 준비된 파드 수 조회다.
// 워크로드면 그 워크로드의 Deployment만 본다. 클러스터가 아니면(fw·rp) 빈 문자열이다.
func podQuery(t catalog.Target) string {
	if t.Pair != "ota" && t.Pair != "cdn" {
		return ""
	}
	cluster, sel := clusterOf(t), ""
	if t.Class == catalog.TargetWorkload {
		sel = fmt.Sprintf(`,deployment=~%q`, workloadDeployments[t.Name[len(cluster)+1:]])
	}
	return fmt.Sprintf(`sum by (deployment) (kube_deployment_status_replicas_available{cluster=%q,namespace=~"ota|cdn|kube-system"%s})`, cluster, sel)
}

// clusterOf는 클러스터 대상의 클러스터 이름이다(ota-main-2 → ota-main, ota-main-2:k3s → ota-main,
// ota-main/edge → ota-main).
func clusterOf(t catalog.Target) string {
	name := t.Name
	if i := strings.IndexAny(name, ":/"); i >= 0 {
		if name[i] == '/' {
			return name[:i]
		}
		name = name[:i]
	}
	if i := strings.LastIndex(name, "-"); i >= 0 {
		return name[:i]
	}
	return name
}
