package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faultrun"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
)

func TestRecoveryNote(t *testing.T) {
	timed, err := faults.NewInfraFault("infra.vm-poweroff", "rp-cdn-1", 60)
	require.NoError(t, err)
	assert.Contains(t, recoveryNote(true, timed), "앱을 닫아도 됩니다")
	assert.Contains(t, recoveryNote(false, timed), "그동안 앱을 닫으면 복구가 불리지 않습니다")

	untimed, err := faults.NewInfraFault("infra.pod-delete", "ota-main/orbit-server", 0)
	require.NoError(t, err)
	assert.NotContains(t, recoveryNote(false, untimed), "앱을 닫으면")
}

func TestInfraStatusText(t *testing.T) {
	assert.Equal(t, "none", infraStatusText(InfraFaultView{Server: true}))
	v := InfraFaultView{
		Active:  &faultrun.Record{Label: "VM 강제 종료 rp-cdn-1 60초", State: faultrun.StateInjected},
		Blocked: &faultrun.Record{Label: "서비스 멈춤 rp-cdn-2:nginx 30초", Error: "서비스 시작 실패"},
	}
	assert.Equal(t, "진행 중 VM 강제 종료 rp-cdn-1 60초 (injected) · 복구 실패로 막힘 서비스 멈춤 rp-cdn-2:nginx 30초: 서비스 시작 실패", infraStatusText(v))
}
