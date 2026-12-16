package runreport

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/report"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeStats map[int64]any // ota.Stats 또는 error

func (f fakeStats) CampaignStats(_ context.Context, id int64) (ota.Stats, error) {
	switch v := f[id].(type) {
	case ota.Stats:
		return v, nil
	case error:
		return ota.Stats{}, v
	}
	return ota.Stats{}, &ota.APIError{Status: 404, Code: "CAMPAIGN_NOT_FOUND"}
}

func up(vehicle string, campaign int64, result string, finished int) report.Update {
	return report.Update{Vehicle: vehicle, CampaignID: campaign, Result: result, Finished: time.Unix(int64(finished), 0)}
}

func TestCountLoss(t *testing.T) {
	updates := []report.Update{
		up("v1", 31, "FAILED", 10),
		up("v1", 31, "SUCCEEDED", 20), // 다시 시도해 성공한 마지막 결과만 센다
		up("v2", 31, "SUCCEEDED", 15),
		up("v3", 31, "FAILED", 15),
		up("v1", 32, "SUCCEEDED", 30),
		up("v2", 32, "SUCCEEDED", 30),
		up("v9", 99, "SUCCEEDED", 30), // 이 회차 캠페인이 아니다
	}
	src := fakeStats{
		31: ota.Stats{CampaignID: 31, Succeeded: 1, Failed: 1, InProgress: 2},
	}

	rows, v := CountLoss(context.Background(), src, updates, []int64{32, 31, 31})

	require.Len(t, rows, 2)
	assert.Equal(t, int64(31), rows[0].CampaignID)
	assert.Equal(t, 2, rows[0].AgentSucceeded)
	assert.Equal(t, 1, rows[0].AgentFailed)
	assert.Equal(t, 1, rows[0].Lost)
	require.NotNil(t, rows[0].Server)
	assert.Nil(t, rows[1].Server, "서버에 없는 캠페인")
	assert.Equal(t, 2, rows[1].Lost, "서버에 없는 캠페인의 차량 결과는 모두 유실이다")
	assert.Empty(t, v.Err)
	assert.Equal(t, 3.0, v.V)
}

func TestCountLossServerAhead(t *testing.T) {
	// 서버 총계에 io 밖 차량이 섞여 차량 보고보다 많으면 유실은 0이다(음수로 빼지 않는다).
	src := fakeStats{5: ota.Stats{Succeeded: 10, Failed: 0}}
	_, v := CountLoss(context.Background(), src, []report.Update{up("v1", 5, "FAILED", 1)}, []int64{5})
	assert.Equal(t, 1.0, v.V)
}

func TestCountLossErrors(t *testing.T) {
	_, v := CountLoss(context.Background(), fakeStats{}, nil, nil)
	assert.Equal(t, "등록한 캠페인 없음", v.Err)

	rows, v := CountLoss(context.Background(), fakeStats{7: errors.New("timeout")}, []report.Update{up("v1", 7, "SUCCEEDED", 1)}, []int64{7})
	assert.Equal(t, "캠페인 1개의 통계를 읽지 못함", v.Err)
	assert.Equal(t, "timeout", rows[0].Err)
	assert.Equal(t, 1, rows[0].AgentSucceeded)
}
