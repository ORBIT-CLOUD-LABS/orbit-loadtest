package main

import (
	"context"
	"encoding/csv"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeCampaigns는 캠페인 정리에 쓰는 OTA 관리 API 가짜다. calls에 부른 순서를 남긴다.
type fakeCampaigns struct {
	list      []ota.Campaign
	deleteErr map[int64]error
	statsErr  map[int64]error
	calls     []string
}

func (f *fakeCampaigns) Campaigns(context.Context, string) ([]ota.Campaign, error) {
	return f.list, nil
}

func (f *fakeCampaigns) SetCampaignStatus(_ context.Context, id int64, s string) error {
	f.calls = append(f.calls, "status "+itoa(id)+" "+s)
	return nil
}

func (f *fakeCampaigns) CampaignStats(_ context.Context, id int64) (ota.Stats, error) {
	f.calls = append(f.calls, "stats "+itoa(id))
	return ota.Stats{CampaignID: id, TargetVehicles: 10, Succeeded: 7, Failed: 1}, f.statsErr[id]
}

func (f *fakeCampaigns) DeleteCampaign(_ context.Context, id int64) error {
	f.calls = append(f.calls, "delete "+itoa(id))
	return f.deleteErr[id]
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }

func noInFlight() (map[int64]InFlight, error) { return nil, nil }

func TestCleanupCampaignsDeactivatesActiveAndPausedBeforeDelete(t *testing.T) {
	f := &fakeCampaigns{list: []ota.Campaign{
		{CampaignID: 1, Status: ota.StatusActive},
		{CampaignID: 2, Status: ota.StatusPaused},
		{CampaignID: 3, Status: ota.StatusInactive},
	}}
	res, err := cleanupCampaigns(context.Background(), f, []int64{1, 2, 3}, noInFlight, false)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"status 1 INACTIVE", "status 2 INACTIVE",
		"stats 1", "delete 1", "stats 2", "delete 2", "stats 3", "delete 3",
	}, f.calls)
	for _, d := range res {
		assert.True(t, d.Deleted, d.CampaignID)
		assert.Empty(t, d.Error)
		require.NotNil(t, d.Stats)
	}
	assert.True(t, res[0].Deactivated)
	assert.True(t, res[1].Deactivated)
	assert.False(t, res[2].Deactivated)
}

func TestCleanupCampaignsKeepsCampaignWithVehiclesInFlight(t *testing.T) {
	f := &fakeCampaigns{list: []ota.Campaign{{CampaignID: 1, Status: ota.StatusActive}}}
	flights := func() (map[int64]InFlight, error) {
		return map[int64]InFlight{1: {Downloading: 2, Installing: 3}}, nil
	}
	res, err := cleanupCampaigns(context.Background(), f, []int64{1}, flights, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"status 1 INACTIVE"}, f.calls)
	assert.False(t, res[0].Deleted)
	assert.True(t, res[0].Deactivated)
	assert.Equal(t, 5, res[0].InFlight.Total())
	assert.Contains(t, res[0].Error, "받는 중 2대 · 설치 중 3대")

	// 사용자가 그래도 지우기를 고르면 지운다. 이미 비활성이라 다시 바꾸지 않는다.
	f.list[0].Status = ota.StatusInactive
	f.calls = nil
	res, err = cleanupCampaigns(context.Background(), f, []int64{1}, flights, true)
	require.NoError(t, err)
	assert.Equal(t, []string{"stats 1", "delete 1"}, f.calls)
	assert.True(t, res[0].Deleted)
}

func TestCleanupCampaignsDoesNotDeleteWithoutStats(t *testing.T) {
	f := &fakeCampaigns{
		list:     []ota.Campaign{{CampaignID: 1, Status: ota.StatusInactive}},
		statsErr: map[int64]error{1: errors.New("timeout")},
	}
	res, err := cleanupCampaigns(context.Background(), f, []int64{1}, noInFlight, true)
	require.NoError(t, err)
	assert.Equal(t, []string{"stats 1"}, f.calls)
	assert.False(t, res[0].Deleted)
	assert.Contains(t, res[0].Error, "유실 집계")
}

func TestCleanupCampaignsReportsConflict(t *testing.T) {
	f := &fakeCampaigns{
		list:      []ota.Campaign{{CampaignID: 1, Status: ota.StatusInactive}},
		deleteErr: map[int64]error{1: &ota.APIError{Status: 409, Code: "CAMPAIGN_IN_PROGRESS"}},
	}
	res, err := cleanupCampaigns(context.Background(), f, []int64{1}, noInFlight, false)
	require.NoError(t, err)
	assert.False(t, res[0].Deleted)
	assert.Contains(t, res[0].Error, "진행 중인 캠페인")
}

func TestCleanupCampaignsKeepsDeactivationWhenInFlightFails(t *testing.T) {
	f := &fakeCampaigns{list: []ota.Campaign{{CampaignID: 1, Status: ota.StatusActive}}}
	failing := func() (map[int64]InFlight, error) { return nil, errors.New("ssh") }
	res, err := cleanupCampaigns(context.Background(), f, []int64{1}, failing, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"status 1 INACTIVE"}, f.calls)
	assert.True(t, res[0].Deactivated)
	assert.False(t, res[0].Deleted)
	assert.Contains(t, res[0].Error, "io 차량 현황")
}

func TestCleanupCampaignsMissingCampaign(t *testing.T) {
	f := &fakeCampaigns{}
	res, err := cleanupCampaigns(context.Background(), f, []int64{9}, noInFlight, false)
	require.NoError(t, err)
	assert.Empty(t, f.calls)
	assert.Equal(t, "서버에 없습니다(이미 지워짐)", res[0].Error)
}

func TestDeleteCampaignError(t *testing.T) {
	assert.Equal(t, "서버에 없습니다(이미 지워짐)", deleteCampaignError(&ota.APIError{Status: 404, Code: "CAMPAIGN_NOT_FOUND"}))
	assert.Contains(t, deleteCampaignError(&ota.APIError{Status: 405}), "캠페인 삭제 API")
	assert.Contains(t, deleteCampaignError(&ota.APIError{Status: 409}), "진행 중인 캠페인")
}

func TestInFlightByCampaignCountsRunningVehiclesOnly(t *testing.T) {
	got := inFlightByCampaign([]fleet.VehicleStatus{
		{Container: "running", Status: "DOWNLOADING", CampaignID: 1},
		{Container: "running", Status: "INSTALLING", CampaignID: 1},
		{Container: "running", Status: "INSTALLING", CampaignID: 2},
		{Container: "exited", Status: "INSTALLING", CampaignID: 1}, // 꺼진 차량
		{Container: "running", Status: "IDLE", CampaignID: 1},      // 끝난 업데이트
	})
	assert.Equal(t, map[int64]InFlight{1: {Downloading: 1, Installing: 1}, 2: {Installing: 1}}, got)
}

func TestWriteCampaignStatsKeepsDeletedOnly(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	path, err := writeCampaignStats(dir, []CampaignDeletion{
		{CampaignID: 1, Name: "P1-AVANTE-2.0.0", Status: ota.StatusActive, Deleted: true,
			Stats: &ota.Stats{TargetVehicles: 400, Succeeded: 352, Failed: 3, FailureReasons: map[string]int64{"TIMEOUT": 2, "HASH_MISMATCH": 1}}},
		{CampaignID: 2, Error: "남음"},
	}, now)
	require.NoError(t, err)
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, []string{"1", "P1-AVANTE-2.0.0", "ACTIVE", "400", "352", "3", "0", "0", "0", "HASH_MISMATCH=1;TIMEOUT=2", "2026-12-16T10:00:00Z"}, rows[1])

	path, err = writeCampaignStats(dir, []CampaignDeletion{{CampaignID: 2, Error: "남음"}}, now)
	require.NoError(t, err)
	assert.Empty(t, path)
}

func TestWriteCampaignStatsDoesNotOverwriteSameSecond(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	var paths []string
	for id := int64(1); id <= 3; id++ {
		path, err := writeCampaignStats(dir, []CampaignDeletion{{CampaignID: id, Deleted: true, Stats: &ota.Stats{}}}, now)
		require.NoError(t, err)
		paths = append(paths, path)
	}
	assert.Equal(t, []string{
		filepath.Join(dir, "campaigns-deleted-20261216-100000.csv"),
		filepath.Join(dir, "campaigns-deleted-20261216-100000-2.csv"),
		filepath.Join(dir, "campaigns-deleted-20261216-100000-3.csv"),
	}, paths)
	for i, path := range paths {
		f, err := os.Open(path)
		require.NoError(t, err)
		rows, err := csv.NewReader(f).ReadAll()
		f.Close()
		require.NoError(t, err)
		assert.Equal(t, strconv.Itoa(i+1), rows[1][0])
	}
}
