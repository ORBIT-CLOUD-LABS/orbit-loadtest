package runreport

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/report"
)

// StatsReader는 캠페인 통계 API(GET /api/v1/admin/campaigns/{id}/stats)다. ota.Client가 채운다.
type StatsReader interface {
	CampaignStats(ctx context.Context, id int64) (ota.Stats, error)
}

// CampaignLoss는 캠페인 하나의 차량 보고와 서버 총계 대조다.
type CampaignLoss struct {
	CampaignID     int64 `json:"campaignId"`
	AgentSucceeded int   `json:"agentSucceeded"`
	AgentFailed    int   `json:"agentFailed"`
	// Server는 서버 통계다. 서버에 캠페인이 없으면(404) nil이고, 그 캠페인의 차량 결과는 모두 유실로 센다.
	Server *ota.Stats `json:"server,omitempty"`
	Lost   int        `json:"lost"`
	// Err는 통계를 읽지 못한 이유다. 이때 Lost는 세지 않는다.
	Err string `json:"error,omitempty"`
}

// CountLoss는 차량이 보고한 업데이트 결과와 캠페인 통계 API의 총계를 맞춰 유실 건수를 센다.
// 기준은 ha/update_loss.py의 통계 API 대조와 같다: 차량·캠페인마다 마지막 결과 하나를 세고,
// 캠페인마다 (차량 성공 - 서버 성공)과 (차량 실패 - 서버 실패) 중 0보다 큰 만큼을 더한다.
// 서버 총계에 io 밖 차량의 결과가 섞이면 유실이 적게 나온다(추정값).
func CountLoss(ctx context.Context, src StatsReader, updates []report.Update, ids []int64) ([]CampaignLoss, Value) {
	if len(ids) == 0 {
		return nil, failed("등록한 캠페인 없음")
	}
	type key struct {
		vehicle  string
		campaign int64
	}
	latest := map[key]report.Update{}
	for _, u := range updates {
		k := key{u.Vehicle, u.CampaignID}
		if prev, ok := latest[k]; !ok || !u.Finished.Before(prev.Finished) {
			latest[k] = u
		}
	}
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	out := make([]CampaignLoss, len(sorted))
	index := map[int64]int{}
	for i, id := range sorted {
		out[i].CampaignID = id
		index[id] = i
	}
	for _, u := range latest {
		i, ok := index[u.CampaignID]
		if !ok {
			continue
		}
		switch u.Result {
		case "SUCCEEDED":
			out[i].AgentSucceeded++
		case "FAILED":
			out[i].AgentFailed++
		}
	}

	total, readErrs := 0, 0
	for i := range out {
		row := &out[i]
		st, err := src.CampaignStats(ctx, row.CampaignID)
		var ae *ota.APIError
		switch {
		case errors.As(err, &ae) && ae.Status == http.StatusNotFound:
			row.Lost = row.AgentSucceeded + row.AgentFailed
		case err != nil:
			row.Err = err.Error()
			readErrs++
			continue
		default:
			row.Server = &st
			row.Lost = max(0, row.AgentSucceeded-int(st.Succeeded)) + max(0, row.AgentFailed-int(st.Failed))
		}
		total += row.Lost
	}
	if readErrs > 0 {
		return out, failed("캠페인 %d개의 통계를 읽지 못함", readErrs)
	}
	return out, Value{V: float64(total), Note: fmt.Sprintf("캠페인 %d개, 차량 보고와 통계 API 총계 대조(추정)", len(out))}
}
