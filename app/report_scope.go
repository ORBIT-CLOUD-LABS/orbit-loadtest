package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/report"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// ReportScenario는 결과 요약에서 고를 수 있는 시나리오 실행 하나다.
type ReportScenario struct {
	Title       string    `json:"title"`
	Owner       string    `json:"owner"`
	StartedAt   time.Time `json:"startedAt"`
	CampaignIDs []int64   `json:"campaignIds"`
}

// ReportScopes는 결과 요약 범위로 고를 수 있는 것들이다. 캠페인 목록을 못 읽어도
// 나머지는 쓸 수 있게 오류를 글로 싣는다.
type ReportScopes struct {
	Batches       []string         `json:"batches"`
	Campaigns     []ota.Campaign   `json:"campaigns"`
	CampaignError string           `json:"campaignError,omitempty"`
	Scenarios     []ReportScenario `json:"scenarios"`
}

// ReportRequest는 결과 요약 범위다. Batch가 비면 모든 묶음, CampaignIDs가 비면 모든 캠페인이다.
// Label은 문서 제목과 파일 이름에 쓰는 시나리오·캠페인 이름이다.
type ReportRequest struct {
	Batch       string  `json:"batch"`
	CampaignIDs []int64 `json:"campaignIds"`
	Label       string  `json:"label"`
}

// ReportScopes는 마지막 현황의 묶음, OTA 서버 캠페인, 이 앱과 io에 남은 시나리오 실행을 모은다.
func (a *App) ReportScopes() ReportScopes {
	a.mu.Lock()
	snap := a.lastStatus
	a.mu.Unlock()
	var out ReportScopes
	for _, b := range snap.Batches {
		out.Batches = append(out.Batches, b.Name)
	}
	out.Scenarios = scenarioRuns(a.scenario.State(), scenarioOwner(), snap)

	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	c, err := a.otaAdmin()
	if err == nil {
		out.Campaigns, err = c.Campaigns(ctx, "")
	}
	if err != nil {
		out.CampaignError = err.Error()
	}
	// 최근 캠페인을 위에 둔다
	sort.SliceStable(out.Campaigns, func(i, j int) bool { return out.Campaigns[i].CampaignID > out.Campaigns[j].CampaignID })
	return out
}

// scenarioRuns는 이 앱의 마지막 실행과, 다른 앱이 io에 올린 실행을 고를 수 있게 바꾼다.
// 캠페인을 하나도 등록하지 않은 실행은 뺀다.
func scenarioRuns(mine scenario.State, owner string, snap fleet.Snapshot) []ReportScenario {
	var out []ReportScenario
	add := func(st scenario.State, who string) {
		ids := scenarioCampaignIDs(st)
		if len(ids) == 0 {
			return
		}
		title := st.Scenario.Title
		if title == "" {
			title = strings.TrimSuffix(filepath.Base(st.File), filepath.Ext(st.File))
		}
		out = append(out, ReportScenario{Title: title, Owner: who, StartedAt: st.StartedAt, CampaignIDs: ids})
	}
	add(mine, owner)
	if r, ok := sharedRun(snap); ok && r.Owner != owner {
		add(r.State, r.Owner)
	}
	return out
}

func scenarioCampaignIDs(st scenario.State) []int64 {
	var ids []int64
	for _, p := range st.Phases {
		for _, c := range p.Campaigns {
			if c.ID > 0 {
				ids = append(ids, c.ID)
			}
		}
	}
	return ids
}

// ExportReport는 묶음 결과를 ReportDir에 Markdown·CSV로 저장하고 Markdown 경로를 반환한다.
func (a *App) ExportReport(batch string) (string, error) {
	return a.ExportReportFor(ReportRequest{Batch: batch})
}

// ExportReportFor는 고른 범위(묶음, 캠페인)의 결과를 저장한다.
func (a *App) ExportReportFor(req ReportRequest) (string, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Minute)
	defer cancel()
	m := a.manager()
	var spec fleet.Spec
	if req.Batch != "" {
		var err error
		if spec, err = m.BatchSpec(ctx, req.Batch); err != nil {
			return "", err
		}
	}
	snap, err := m.Status(ctx)
	if err != nil {
		return "", err
	}
	summary, vehicles := scopeSummary(snap, req.Batch)
	lines, err := m.BatchFlowLogs(ctx, req.Batch)
	if err != nil {
		return "", err
	}
	updates := report.ForCampaigns(report.Updates(lines), req.CampaignIDs)
	csvText, err := report.CSV(updates)
	if err != nil {
		return "", err
	}
	now := time.Now()
	title := reportTitle(req)
	md := report.Markdown(report.Input{
		Batch: req.Batch, Title: title, Scope: scopeText(req), Spec: spec, Summary: summary, Vehicles: vehicles,
		Host: snap.Host, Updates: updates, GrafanaURL: a.config().GrafanaURL, Generated: now,
	})

	dir := a.config().ReportDir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	// 같은 범위를 여러 번 요약해도 앞의 파일을 덮어쓰지 않도록 작성 시각을 붙인다
	name := fileSafe(title) + "-" + now.Format("20060102-150405")
	mdPath := filepath.Join(dir, name+".md")
	if err := os.WriteFile(mdPath, []byte(md), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, name+".csv"), []byte(csvText), 0o644); err != nil {
		return "", err
	}
	return mdPath, nil
}

// scopeSummary는 묶음 하나, 또는 묶음을 안 고르면 모든 묶음을 합친 현황이다.
func scopeSummary(snap fleet.Snapshot, batch string) (fleet.BatchSummary, []fleet.VehicleStatus) {
	sum := fleet.BatchSummary{Name: batch, ByStatus: map[string]int{}, ByVersion: map[string]int{}, ByFailure: map[string]int{}}
	for _, b := range snap.Batches {
		if batch != "" && b.Name != batch {
			continue
		}
		if batch != "" {
			sum = b
			break
		}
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
	var vehicles []fleet.VehicleStatus
	for _, v := range snap.Vehicles {
		if batch == "" || v.Batch == batch {
			vehicles = append(vehicles, v)
		}
	}
	return sum, vehicles
}

func reportTitle(req ReportRequest) string {
	switch {
	case req.Label != "":
		return req.Label
	case req.Batch != "":
		return req.Batch
	default:
		return "전체"
	}
}

func scopeText(req ReportRequest) string {
	batch := "모든 묶음"
	if req.Batch != "" {
		batch = "묶음 " + req.Batch
	}
	if len(req.CampaignIDs) == 0 {
		return batch + ", 모든 캠페인"
	}
	ids := make([]string, len(req.CampaignIDs))
	for i, id := range req.CampaignIDs {
		ids[i] = fmt.Sprintf("#%d", id)
	}
	camp := "캠페인 " + strings.Join(ids, " ")
	if req.Label != "" {
		camp = req.Label + " (" + camp + ")"
	}
	return batch + ", " + camp
}

var unsafeName = regexp.MustCompile(`[\\/:*?"<>|\s]+`)

// fileSafe는 이름을 Mac·Windows 파일 이름으로 쓸 수 있게 바꾼다.
func fileSafe(s string) string {
	s = strings.Trim(unsafeName.ReplaceAllString(s, "-"), "-.")
	if s == "" {
		return "report"
	}
	return s
}
