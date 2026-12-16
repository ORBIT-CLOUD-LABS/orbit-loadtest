package runserver

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/report"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// ReportFleet은 결과 요약에 쓰는 io 차량 현황과 업데이트 기록이다. (*fleet.Manager)가 채운다.
type ReportFleet interface {
	Status(ctx context.Context) (fleet.Snapshot, error)
	BatchFlowLogs(ctx context.Context, batch string) ([]fleet.LogLine, error)
}

// ScenarioReport는 시나리오 실행 하나의 결과 요약(Markdown)과 차량별 기록(CSV)이다.
// 앱의 결과 요약에서 "모든 묶음 + 그 시나리오의 캠페인"을 고른 것과 같다.
func ScenarioReport(ctx context.Context, f ReportFleet, st scenario.State, grafanaURL string, now time.Time) (md, csv string, err error) {
	snap, err := f.Status(ctx)
	if err != nil {
		return "", "", err
	}
	lines, err := f.BatchFlowLogs(ctx, "")
	if err != nil {
		return "", "", err
	}
	var ids []int64
	for _, c := range st.CampaignRefs() {
		if c.ID > 0 {
			ids = append(ids, c.ID)
		}
	}
	// 캠페인을 하나도 등록하지 못한 실행은 모든 캠페인으로 넓히지 않고 빈 결과로 둔다.
	var updates []report.Update
	if len(ids) > 0 {
		updates = report.ForCampaigns(report.Updates(lines), ids)
	}
	if csv, err = report.CSV(updates); err != nil {
		return "", "", err
	}
	title := scenarioTitle(st)
	summary, vehicles := allBatches(snap)
	md = report.Markdown(report.Input{
		Title: title, Scope: scenarioScope(title, ids), Summary: summary, Vehicles: vehicles,
		Host: snap.Host, Updates: updates, GrafanaURL: grafanaURL, Generated: now,
	})
	return md, csv, nil
}

func scenarioTitle(st scenario.State) string {
	if t := strings.TrimSpace(st.Scenario.Title); t != "" {
		return t
	}
	if st.File != "" {
		return strings.TrimSuffix(filepath.Base(st.File), filepath.Ext(st.File))
	}
	return "시나리오"
}

func scenarioScope(title string, ids []int64) string {
	if len(ids) == 0 {
		return "모든 묶음, " + title + " (등록한 캠페인 없음)"
	}
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = fmt.Sprintf("#%d", id)
	}
	return "모든 묶음, " + title + " (캠페인 " + strings.Join(s, " ") + ")"
}

// allBatches는 모든 묶음을 합친 현황과 차량이다.
func allBatches(snap fleet.Snapshot) (fleet.BatchSummary, []fleet.VehicleStatus) {
	sum := fleet.BatchSummary{ByStatus: map[string]int{}, ByVersion: map[string]int{}, ByFailure: map[string]int{}}
	for _, b := range snap.Batches {
		sum.Total += b.Total
		sum.Target += b.Target
		sum.Running += b.Running
		sum.Restarts += b.Restarts
		sum.Succeeded += b.Succeeded
		sum.Failed += b.Failed
		for _, mm := range []struct{ to, from map[string]int }{{sum.ByStatus, b.ByStatus}, {sum.ByVersion, b.ByVersion}, {sum.ByFailure, b.ByFailure}} {
			for k, v := range mm.from {
				mm.to[k] += v
			}
		}
	}
	return sum, snap.Vehicles
}
