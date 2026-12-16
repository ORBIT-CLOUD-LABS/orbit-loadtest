package settle

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleetlayout"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/plan"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/recovery"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// Prometheus는 즉시 조회다. grafana.Client가 채운다.
type Prometheus interface {
	PromInstant(ctx context.Context, query string, at time.Time) ([]grafana.PromSample, error)
}

// Fleet은 io 차량 현황이다. *fleet.Manager가 채운다.
type Fleet interface {
	Status(ctx context.Context) (fleet.Snapshot, error)
}

// Campaigns는 OTA 서버 캠페인 목록이다. ota.Client가 채운다.
type Campaigns interface {
	Campaigns(ctx context.Context, status string) ([]ota.Campaign, error)
}

// ErrNoServerCount는 서버의 대상 차량 수 조회 API가 아직 없을 때다(orbit-server#277).
// 그때까지 카나리 단계 배포 계획은 검사에서 걸린다.
var ErrNoServerCount = errors.New("서버의 대상 차량 수 조회 API가 아직 없습니다(orbit-server#277)")

// Checker는 잔잔함과 계획 검사가 읽는 바깥 상태다. plan.State와 recovery.Cluster를 채운다.
type Checker struct {
	Rules []Rule
	// Prom은 규칙을 조회한다. 규칙이 있는데 nil이면 확인 실패다.
	Prom  Prometheus
	Fleet Fleet
	OTA   Campaigns
	// Layout은 io 묶음이 어느 차량 묶음인지 찾는다(묶음별 차량 수·버전).
	Layout *fleetlayout.Layout
	Now    func() time.Time
}

var (
	_ plan.State       = Checker{}
	_ recovery.Cluster = Checker{}
)

func (c Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Unsettled는 잔잔하지 않은 이유를 모두 모아 돌려준다. 잔잔하면 빈 문자열이다. 캠페인은 OpenCampaigns가 따로 본다.
func (c Checker) Unsettled(ctx context.Context) (string, error) {
	snap, err := c.Fleet.Status(ctx)
	if err != nil {
		return "", fmt.Errorf("io 차량 현황: %w", err)
	}
	var reasons []string
	if n := updating(snap); n > 0 {
		reasons = append(reasons, fmt.Sprintf("받는 중인 차량 %d대", n))
	}
	if len(c.Rules) > 0 && c.Prom == nil {
		return "", errors.New("잔잔함 규칙을 조회할 Grafana 토큰이 없습니다")
	}
	at := c.now()
	for _, r := range c.Rules {
		samples, err := c.Prom.PromInstant(ctx, r.Query, at)
		if err != nil {
			return "", fmt.Errorf("잔잔함 규칙 %s 조회: %w", r.Name, err)
		}
		if len(samples) == 0 {
			reasons = append(reasons, r.Name+": 값 없음")
			continue
		}
		for _, s := range samples {
			if why := r.outside(s.Value); why != "" {
				reasons = append(reasons, fmt.Sprintf("%s%s: %s", r.Name, labels(s.Metric), why))
			}
		}
	}
	return strings.Join(reasons, "; "), nil
}

// updating은 켜진 차량 가운데 받는 중(다운로드·설치)인 차량 수다. 시나리오 실행기와 같은 기준이다.
func updating(snap fleet.Snapshot) int {
	n := 0
	for _, v := range snap.Vehicles {
		if v.Container == "running" && (v.Status == "DOWNLOADING" || v.Status == "INSTALLING") {
			n++
		}
	}
	return n
}

// labels는 여러 줄이 나오는 규칙에서 어느 줄인지 알 수 있게 label을 붙인다.
func labels(m map[string]string) string {
	if len(m) == 0 {
		return ""
	}
	var kv []string
	for k, v := range m {
		if k != "__name__" {
			kv = append(kv, k+"="+v)
		}
	}
	if len(kv) == 0 {
		return ""
	}
	slices.Sort(kv)
	return "{" + strings.Join(kv, ",") + "}"
}

// OpenCampaigns는 활성 · 일시 중지 캠페인 이름이다.
func (c Checker) OpenCampaigns(ctx context.Context) ([]string, error) {
	cs, err := c.OTA.Campaigns(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("캠페인 목록: %w", err)
	}
	var names []string
	for _, cp := range cs {
		if cp.Status == ota.StatusActive || cp.Status == ota.StatusPaused {
			names = append(names, cp.Name)
		}
	}
	return names, nil
}

// fleetVehicles는 차량 묶음 fleetID의 io 차량 가운데 대상 조건 t에 맞는 것이다.
func (c Checker) fleetVehicles(ctx context.Context, fleetID string, t plan.Target) ([]fleet.VehicleStatus, error) {
	if c.Layout == nil {
		return nil, errors.New("차량 묶음 구성이 없습니다")
	}
	snap, err := c.Fleet.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("io 차량 현황: %w", err)
	}
	var out []fleet.VehicleStatus
	for _, v := range snap.Vehicles {
		if id, ok := c.Layout.FleetOf(v.Batch); ok && id == fleetID && matches(t, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

// matches는 차량이 대상 조건에 맞는지다. 버전 조건은 지금 버전으로 본다.
func matches(t plan.Target, v fleet.VehicleStatus) bool {
	in := func(list []string, s string) bool { return len(list) == 0 || slices.Contains(list, s) }
	if !in(t.Models, v.Model) || !in(t.HWVersions, v.HWVersion) || !in(t.Regions, v.Region) || !in(t.Factories, v.Factory) {
		return false
	}
	if v.CurrentVersion == "" {
		return t.CurrentVersionMin == "" && t.CurrentVersionMax == ""
	}
	if t.CurrentVersionMin != "" && scenario.CompareVersions(v.CurrentVersion, t.CurrentVersionMin) < 0 {
		return false
	}
	return t.CurrentVersionMax == "" || scenario.CompareVersions(v.CurrentVersion, t.CurrentVersionMax) <= 0
}

// CurrentVersions는 묶음 안 대상 차량의 지금 버전(서로 다른 값)이다. 꺼진 차량도 볼륨에 남은 버전으로 센다.
func (c Checker) CurrentVersions(ctx context.Context, fleetID string, t plan.Target) ([]string, error) {
	vs, err := c.fleetVehicles(ctx, fleetID, t)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, v := range vs {
		if v.CurrentVersion != "" && !slices.Contains(out, v.CurrentVersion) {
			out = append(out, v.CurrentVersion)
		}
	}
	slices.SortFunc(out, scenario.CompareVersions)
	return out, nil
}

// IOTargetCount는 io에 켜진 대상 차량 수다.
func (c Checker) IOTargetCount(ctx context.Context, fleetID string, t plan.Target) (int, error) {
	vs, err := c.fleetVehicles(ctx, fleetID, t)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, v := range vs {
		if v.Container == "running" {
			n++
		}
	}
	return n, nil
}

// ServerTargetCount는 서버에 등록된 대상 차량 수다. 조회 API가 생기기 전까지는 ErrNoServerCount다.
func (c Checker) ServerTargetCount(context.Context, plan.Target) (int, error) {
	return 0, ErrNoServerCount
}
