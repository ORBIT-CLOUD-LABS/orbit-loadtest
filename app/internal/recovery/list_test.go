package recovery

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

func TestListPairsEveryFaultWithItsRecovery(t *testing.T) {
	for _, p := range catalog.Parts() {
		if !p.IsFault() {
			continue
		}
		e, ok := Find(p.Recovery)
		require.True(t, ok, "장애 %s의 복구 짝 %s가 목록에 없다", p.ID, p.Recovery)
		assert.Contains(t, e.Faults, p.ID)
		assert.Equal(t, kindOf(p.Kind), e.Kind, p.ID)
	}
}

func TestListEntries(t *testing.T) {
	e, ok := Find("recovery.service-start")
	require.True(t, ok)
	assert.Equal(t, KindInfra, e.Kind)
	assert.Equal(t, []string{"infra.service-stop"}, e.Faults)

	e, ok = Find("recovery.vehicle-start")
	require.True(t, ok)
	assert.Equal(t, KindVehicle, e.Kind)
	assert.Len(t, e.Faults, 3)

	e, ok = Find(CampaignDeactivate)
	require.True(t, ok)
	assert.Equal(t, KindCampaign, e.Kind)
	assert.Empty(t, e.Faults)

	for _, e := range List() {
		assert.NotEmpty(t, e.Condition(), e.Action)
	}
	_, ok = Find("infra.service-stop")
	assert.False(t, ok, "장애 부품은 복구가 아니다")
}
