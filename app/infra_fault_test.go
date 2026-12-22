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
	// 목록은 넣은 순서로 오고, 글도 그 순서로 모두 적는다
	v := InfraFaultView{Status: faultrun.Status{
		Actives: []faultrun.Record{
			{Label: "VM 강제 종료 fw-1 60초", State: faultrun.StateInjected},
			{Label: "서비스 멈춤 rp-ota-1:nginx 120초", State: faultrun.StateSettling},
		},
		BlockedAll: []faultrun.Record{{Label: "서비스 멈춤 rp-cdn-2:nginx 30초", Error: "서비스 시작 실패"}},
	}}
	assert.Equal(t, "진행 중 VM 강제 종료 fw-1 60초 (injected) · 진행 중 서비스 멈춤 rp-ota-1:nginx 120초 (settling) · "+
		"복구 실패로 막힘 서비스 멈춤 rp-cdn-2:nginx 30초: 서비스 시작 실패", infraStatusText(v))
}

func TestFillInfraLists(t *testing.T) {
	st := fillInfraLists(faultrun.Status{})
	assert.NotNil(t, st.Actives)
	assert.NotNil(t, st.BlockedAll)
	assert.NotNil(t, st.Recent)

	// 장애를 하나만 받던 실행 서버의 답은 목록으로 옮긴다
	old := fillInfraLists(faultrun.Status{
		Active:  &faultrun.Record{ID: 2, State: faultrun.StateInjected},
		Blocked: &faultrun.Record{ID: 1, State: faultrun.StateFailed},
	})
	require.Len(t, old.Actives, 1)
	assert.Equal(t, int64(2), old.Actives[0].ID)
	require.Len(t, old.BlockedAll, 1)
	assert.Equal(t, int64(1), old.BlockedAll[0].ID)

	// 새 실행 서버의 목록은 그대로 둔다
	now := fillInfraLists(faultrun.Status{Active: &faultrun.Record{ID: 3}, Actives: []faultrun.Record{{ID: 3}, {ID: 2}}})
	assert.Len(t, now.Actives, 2)
}
