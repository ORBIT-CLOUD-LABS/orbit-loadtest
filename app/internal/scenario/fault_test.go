package scenario

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
)

// threeFaults는 1단계에 넣는 장애 3개다(5분 nginx 5분, 20분 VM NIC 3분, 35분 파드 강제 삭제).
func threeFaults() []catalog.Step {
	return []catalog.Step{
		NewFault("infra.service-stop", "rp-cdn-2:nginx", 5, 300),
		NewFault("infra.vm-nic-down", "rp-ota-1", 20, 180),
		NewFault("infra.pod-delete", "ota-main/orbit-server", 35, 0),
	}
}

func TestFaultsValidate(t *testing.T) {
	s := testScenario()
	s.Phases[0].Faults = threeFaults()
	assert.Empty(t, s.Validate())
	assert.True(t, s.HasFaults())

	// 장애 형식은 상시 시험 목록의 장애 항목과 같아 목록 검사를 그대로 통과한다.
	for _, st := range s.Phases[0].Faults {
		assert.Empty(t, catalog.CheckFault(st))
	}
}

func TestFaultsValidateRejects(t *testing.T) {
	cases := map[string]struct {
		faults []catalog.Step
		want   string
	}{
		"겹침": {
			[]catalog.Step{NewFault("infra.service-stop", "rp-cdn-2:nginx", 5, 600), NewFault("infra.vm-nic-down", "rp-ota-1", 10, 60)},
			"1단계 장애 1(서비스 멈춤 rp-cdn-2:nginx 600초)와 장애 2(VM NIC 끊기 rp-ota-1 60초)의 시간이 겹칩니다. 앞 장애가 끝나고 복구 여유 1분이 지난 16분 뒤에 넣어 주십시오",
		},
		// 앞 장애 길이가 끝나자마자 넣으면 복구가 끝나기 전이라 자동 복구가 거부하므로 막는다.
		"복구 여유 없음": {
			[]catalog.Step{NewFault("infra.service-stop", "rp-cdn-2:nginx", 5, 600), NewFault("infra.vm-nic-down", "rp-ota-1", 15, 60)},
			"1단계 장애 1(서비스 멈춤 rp-cdn-2:nginx 600초)와 장애 2(VM NIC 끊기 rp-ota-1 60초)의 시간이 겹칩니다. 앞 장애가 끝나고 복구 여유 1분이 지난 16분 뒤에 넣어 주십시오",
		},
		// 짧은 장애를 건너 그 앞 긴 장애와 겹치는 것도 잡는다.
		"건너 겹침": {
			[]catalog.Step{
				NewFault("infra.service-stop", "rp-cdn-2:nginx", 0, 1200), NewFault("infra.pod-delete", "ota-main/orbit-server", 0, 0),
				NewFault("infra.vm-nic-down", "rp-ota-1", 10, 60),
			},
			"1단계 장애 1(서비스 멈춤 rp-cdn-2:nginx 1200초)와 장애 3(VM NIC 끊기 rp-ota-1 60초)의 시간이 겹칩니다. 앞 장애가 끝나고 복구 여유 1분이 지난 21분 뒤에 넣어 주십시오",
		},
		"같은 때 길이 없는 장애": {
			[]catalog.Step{NewFault("infra.pod-delete", "ota-main/orbit-server", 3, 0), NewFault("infra.pod-delete", "cdn-main/edge", 3, 0)},
			"1단계 장애 1(파드 강제 삭제 ota-main/orbit-server)와 장애 2(파드 강제 삭제 cdn-main/edge)의 시간이 겹칩니다. 앞 장애가 끝나고 복구 여유 1분이 지난 4분 뒤에 넣어 주십시오",
		},
		"목록에 없는 대상": {
			[]catalog.Step{NewFault("infra.vm-poweroff", "fw-9", 5, 60)},
			`1단계 장애 1: 대상 목록에 없는 "fw-9"`,
		},
		"손대지 않는 대상": {
			[]catalog.Step{NewFault("infra.vm-poweroff", "vault-1", 5, 60)},
			"1단계 장애 1: vault-1는 손대지 않는 대상입니다",
		},
		"차량 장애": {
			[]catalog.Step{{Part: "vehicle.mass-reboot", Recovery: "recovery.vehicle-start", At: &catalog.Timing{From: catalog.AtStart},
				Values: map[string]catalog.Range{catalog.ParamVehicles: {Min: 10, Max: 10}, catalog.ParamDurationSec: {Min: 60, Max: 60}}}},
			"1단계 장애 1: 시나리오에는 인프라 장애만 넣을 수 있습니다(vehicle.mass-reboot)",
		},
		"범위 값": {
			[]catalog.Step{func() catalog.Step {
				st := NewFault("infra.vm-poweroff", "fw-1", 5, 60)
				st.Values[catalog.ParamDurationSec] = catalog.Range{Min: 60, Max: 120}
				return st
			}()},
			"1단계 장애 1: 길이는 초 단위 값 하나로 적습니다",
		},
		"길이 상한": {
			[]catalog.Step{NewFault("infra.vm-poweroff", "fw-1", 5, 4000)},
			"1단계 장애 1: VM 강제 종료 길이는 1~3600초입니다: 4000",
		},
		"진행률 기준": {
			[]catalog.Step{func() catalog.Step {
				st := NewFault("infra.vm-poweroff", "fw-1", 5, 60)
				st.At.From = catalog.AtProgress
				return st
			}()},
			"1단계 장애 1: 넣는 때는 기준 시각에서 N분 하나로 적습니다",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := testScenario()
			s.Phases[0].Faults = c.faults
			assert.Contains(t, s.Validate(), c.want)
		})
	}
}

// 일정 부하는 유지 구간에 넣고(기준 시험: 유지 20·35·50분), 넣는 때가 유지 시간 안이어야 한다.
func TestSteadyFaultsValidate(t *testing.T) {
	s := steadyScenario()
	s.Steady = baseline()
	for i := range 20 {
		s.Steady.Versions = append(s.Steady.Versions, fmt.Sprintf("1.%d.0", i+1))
	}
	s.Steady.Faults = []catalog.Step{
		NewFault("infra.service-stop", "rp-cdn-2:nginx", 20, 300),
		NewFault("infra.vm-nic-down", "rp-ota-1", 35, 300),
		NewFault("infra.deployment-zero", "cdn-sub/edge", 50, 300),
	}
	assert.Empty(t, s.Validate())
	assert.True(t, s.HasFaults())

	s.Steady.Faults = append(s.Steady.Faults, NewFault("infra.vm-poweroff", "fw-2", 60, 60))
	assert.Contains(t, s.Validate(), "유지 구간 장애 4: 넣는 때 60분이 유지 구간(60분) 안이 아닙니다")

	// 단계별 배포의 장애는 일정 부하에서 쓰지 않는다.
	s.Steady.Faults = nil
	s.Phases = []Phase{{Version: "1.1.0", Faults: threeFaults()}}
	assert.False(t, s.HasFaults())
}

// 핀은 모르는 분류를 거부하므로 인프라 장애의 핀 분류(faults.PinCategory)는 모두 PinCategories 안에 들어야 한다.
func TestInfraPinCategoriesAreKnown(t *testing.T) {
	for _, tg := range catalog.Targets() {
		assert.True(t, slices.Contains(PinCategories, faults.PinCategory(tg.Pair)), tg.Name)
	}
}

func TestFaultsLoadSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.scenario")
	s := testScenario()
	s.Phases[1].Faults = threeFaults()
	require.NoError(t, Save(path, s))
	got, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, s, got)
}
