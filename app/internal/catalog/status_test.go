package catalog

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTrialWithoutHumanVerifies(t *testing.T) {
	c := seedCatalog(t)
	ev, err := c.RecordTrial("fault-nginx-stop", false, "run 1217-1", testNow)
	require.NoError(t, err)
	assert.Equal(t, StatusNew, ev.From)
	assert.Equal(t, StatusVerified, ev.To)
	assert.Contains(t, ev.Message(), "신규 → 검증됨")

	it, err := c.Usable("fault-nginx-stop")
	require.NoError(t, err)
	assert.Equal(t, StatusVerified, it.Status)
	assert.Equal(t, testNow, it.StatusChangedAt)

	_, err = c.RecordTrial("fault-nginx-stop", false, "", testNow)
	assert.ErrorContains(t, err, "검증됨")
}

func TestTrialCallingHumanDisables(t *testing.T) {
	c := seedCatalog(t)
	ev, err := c.RecordTrial("fault-k3s-stop", true, "10분 안에 돌아오지 않아 사람을 부름", testNow)
	require.NoError(t, err)
	assert.Equal(t, StatusDisabled, ev.To)
	assert.Contains(t, ev.Message(), "이유: 10분 안에")

	_, err = c.Usable("fault-k3s-stop")
	assert.Error(t, err)
}

func TestHumanDisable(t *testing.T) {
	c := seedCatalog(t)
	_, err := c.RecordTrial("scenario-full-rollout", false, "", testNow)
	require.NoError(t, err)

	_, err = c.Disable("scenario-full-rollout", " ", testNow)
	assert.ErrorContains(t, err, "이유가 없습니다")

	ev, err := c.Disable("scenario-full-rollout", "서버 패치 중", testNow)
	require.NoError(t, err)
	assert.Equal(t, StatusVerified, ev.From)
	assert.Equal(t, StatusDisabled, ev.To)
	_, err = c.Usable("scenario-full-rollout")
	assert.ErrorContains(t, err, "사용 안 함")

	_, err = c.Disable("scenario-full-rollout", "또", testNow)
	assert.ErrorContains(t, err, "이미")
	_, err = c.Disable("nope", "x", testNow)
	assert.ErrorContains(t, err, "목록에 없는")
}
