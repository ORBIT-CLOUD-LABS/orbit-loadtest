package main

import (
	"reflect"
	"testing"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

func TestScopeSummaryAllBatches(t *testing.T) {
	snap := fleet.Snapshot{
		Batches: []fleet.BatchSummary{
			{Name: "a", Total: 2, Running: 1, Succeeded: 1, ByVersion: map[string]int{"1.0.0": 2}},
			{Name: "b", Total: 3, Running: 3, Failed: 1, ByVersion: map[string]int{"1.0.0": 1, "1.1.0": 2}},
		},
		Vehicles: []fleet.VehicleStatus{{ID: "1", Batch: "a"}, {ID: "2", Batch: "b"}},
	}
	sum, vs := scopeSummary(snap, "")
	if sum.Total != 5 || sum.Running != 4 || sum.Succeeded != 1 || sum.Failed != 1 || len(vs) != 2 {
		t.Fatalf("all = %+v, %d vehicles", sum, len(vs))
	}
	if !reflect.DeepEqual(sum.ByVersion, map[string]int{"1.0.0": 3, "1.1.0": 2}) {
		t.Fatalf("byVersion = %v", sum.ByVersion)
	}
	sum, vs = scopeSummary(snap, "b")
	if sum.Name != "b" || sum.Total != 3 || len(vs) != 1 {
		t.Fatalf("b = %+v, %d vehicles", sum, len(vs))
	}
}

func TestScopeTextAndTitle(t *testing.T) {
	req := ReportRequest{CampaignIDs: []int64{3, 4}, Label: "1208 단계 배포"}
	if got := scopeText(req); got != "모든 묶음, 1208 단계 배포 (캠페인 #3 #4)" {
		t.Fatalf("scope = %q", got)
	}
	if got := scopeText(ReportRequest{Batch: "b1"}); got != "묶음 b1, 모든 캠페인" {
		t.Fatalf("scope = %q", got)
	}
	if got := fileSafe(reportTitle(req)); got != "1208-단계-배포" {
		t.Fatalf("file = %q", got)
	}
	if got := reportTitle(ReportRequest{}); got != "전체" {
		t.Fatalf("title = %q", got)
	}
}

func TestScenarioRunsSkipsWithoutCampaigns(t *testing.T) {
	mine := scenario.State{File: "/x/1208-phased.scenario", Phases: []scenario.PhaseState{
		{Campaigns: []scenario.CampaignRef{{ID: 7}, {ID: 8}}},
		{Campaigns: []scenario.CampaignRef{{ID: 0}}},
	}}
	got := scenarioRuns(mine, "me@mac", fleet.Snapshot{})
	if len(got) != 1 || got[0].Title != "1208-phased" || !reflect.DeepEqual(got[0].CampaignIDs, []int64{7, 8}) {
		t.Fatalf("runs = %+v", got)
	}
	if got := scenarioRuns(scenario.State{}, "me@mac", fleet.Snapshot{}); len(got) != 0 {
		t.Fatalf("empty run listed: %+v", got)
	}
	steady := scenario.State{Scenario: scenario.Scenario{Title: "기준 시험"}, Steady: &scenario.SteadyState{Campaigns: []scenario.SteadyCampaign{
		{CampaignRef: scenario.CampaignRef{ID: 11}}, {CampaignRef: scenario.CampaignRef{ID: 12}},
	}}}
	if got := scenarioRuns(steady, "me@mac", fleet.Snapshot{}); len(got) != 1 || !reflect.DeepEqual(got[0].CampaignIDs, []int64{11, 12}) {
		t.Fatalf("steady runs = %+v", got)
	}
}
