package runserver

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

// snapshotOf는 차량 현황을 돌려주고, 불릴 때 calls에 남긴다(비활성으로 바꾼 뒤에 읽는지 본다).
func snapshotOf(f *fakeCampaigns, vs ...fleet.VehicleStatus) SnapshotFunc {
	return func(context.Context) (fleet.Snapshot, error) {
		f.calls = append(f.calls, "snapshot")
		return fleet.Snapshot{Vehicles: vs}, nil
	}
}

func readRows(t *testing.T, path string) [][]string {
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	require.NoError(t, err)
	return rows
}

func TestDeleteCampaignsDeactivatesThenChecksThenSavesStatsThenDeletes(t *testing.T) {
	f := &fakeCampaigns{list: []ota.Campaign{
		{CampaignID: 1, Name: "P1", Status: ota.StatusActive},
		{CampaignID: 2, Name: "P2", Status: ota.StatusPaused},
		{CampaignID: 3, Name: "P3", Status: ota.StatusInactive},
	}}
	dir := filepath.Join(t.TempDir(), "reports")
	out, err := DeleteCampaigns(context.Background(), f, snapshotOf(f), []int64{1, 2, 3}, false, dir)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"status 1 INACTIVE", "status 2 INACTIVE", "snapshot",
		"stats 1", "delete 1", "stats 2", "delete 2", "stats 3", "delete 3",
	}, f.calls)
	for _, d := range out.Results {
		assert.True(t, d.Deleted, d.CampaignID)
		require.NotNil(t, d.Stats)
	}
	assert.True(t, out.Results[0].Deactivated)
	assert.False(t, out.Results[2].Deactivated)
	require.NotEmpty(t, out.StatsFile)
	assert.Empty(t, out.StatsError)
	rows := readRows(t, out.StatsFile)
	require.Len(t, rows, 4)
	assert.Equal(t, []string{"1", "P1", "ACTIVE", "10", "7", "1"}, rows[1][:6])
}

func TestDeleteCampaignsKeepsCampaignWithVehiclesInFlight(t *testing.T) {
	f := &fakeCampaigns{list: []ota.Campaign{{CampaignID: 1, Status: ota.StatusActive}}}
	vs := []fleet.VehicleStatus{
		{Container: "running", Status: "DOWNLOADING", CampaignID: 1},
		{Container: "running", Status: "INSTALLING", CampaignID: 1},
		{Container: "exited", Status: "INSTALLING", CampaignID: 1}, // 꺼진 차량은 세지 않음
		{Container: "running", Status: "IDLE", CampaignID: 1},
	}
	dir := t.TempDir()
	out, err := DeleteCampaigns(context.Background(), f, snapshotOf(f, vs...), []int64{1}, false, dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"status 1 INACTIVE", "snapshot"}, f.calls)
	d := out.Results[0]
	assert.False(t, d.Deleted)
	assert.True(t, d.Deactivated)
	assert.Equal(t, InFlight{Downloading: 1, Installing: 1}, d.InFlight)
	assert.Contains(t, d.Error, "받는 중 1대 · 설치 중 1대")
	assert.Empty(t, out.StatsFile, "지운 것이 없으면 집계 파일을 쓰지 않는다")

	// force면 남은 차량이 있어도 집계를 받고 지운다. 이미 비활성이라 다시 바꾸지 않는다.
	f.list[0].Status = ota.StatusInactive
	f.calls = nil
	out, err = DeleteCampaigns(context.Background(), f, snapshotOf(f, vs...), []int64{1}, true, dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"snapshot", "stats 1", "delete 1"}, f.calls)
	assert.True(t, out.Results[0].Deleted)
	assert.Equal(t, []string{"1", "", "INACTIVE", "10", "7", "1", "0", "1", "1"}, readRows(t, out.StatsFile)[1][:9])
}

func TestDeleteCampaignsDoesNotDeleteWithoutStats(t *testing.T) {
	f := &fakeCampaigns{
		list:     []ota.Campaign{{CampaignID: 1, Status: ota.StatusInactive}},
		statsErr: map[int64]error{1: errors.New("timeout")},
	}
	out, err := DeleteCampaigns(context.Background(), f, snapshotOf(f), []int64{1}, true, t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, []string{"snapshot", "stats 1"}, f.calls)
	assert.False(t, out.Results[0].Deleted)
	assert.Contains(t, out.Results[0].Error, "유실 집계")
}

func TestDeleteCampaignsKeepsDeactivationWhenSnapshotFails(t *testing.T) {
	f := &fakeCampaigns{list: []ota.Campaign{{CampaignID: 1, Status: ota.StatusActive}}}
	failing := func(context.Context) (fleet.Snapshot, error) { return fleet.Snapshot{}, errors.New("ssh") }
	out, err := DeleteCampaigns(context.Background(), f, failing, []int64{1}, false, t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, []string{"status 1 INACTIVE"}, f.calls)
	assert.True(t, out.Results[0].Deactivated)
	assert.False(t, out.Results[0].Deleted)
	assert.Contains(t, out.Results[0].Error, "io 차량 현황")
}

func TestDeleteCampaignsReportsMissingAndConflict(t *testing.T) {
	f := &fakeCampaigns{
		list:      []ota.Campaign{{CampaignID: 1, Status: ota.StatusInactive}},
		deleteErr: map[int64]error{1: &ota.APIError{Status: 409, Code: "CAMPAIGN_IN_PROGRESS"}},
	}
	out, err := DeleteCampaigns(context.Background(), f, snapshotOf(f), []int64{1, 9}, false, t.TempDir())
	require.NoError(t, err)
	assert.Contains(t, out.Results[0].Error, "진행 중인 캠페인")
	assert.Equal(t, "서버에 없습니다(이미 지워짐)", out.Results[1].Error)
}

func TestWriteCampaignStatsDoesNotOverwriteSameSecond(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	ds := []CampaignDeletion{{CampaignID: 1, Deleted: true, Stats: &ota.Stats{}}}
	first, err := writeCampaignStats(dir, ds, now)
	require.NoError(t, err)
	ds[0].CampaignID = 2
	second, err := writeCampaignStats(dir, ds, now)
	require.NoError(t, err)
	assert.NotEqual(t, first, second)
	assert.Equal(t, "1", readRows(t, first)[1][0])
	assert.Equal(t, "2", readRows(t, second)[1][0])
}

func TestDeleteCampaignsStopsWhenReportDirUnwritable(t *testing.T) {
	f := &fakeCampaigns{list: []ota.Campaign{{CampaignID: 1, Status: ota.StatusActive}}}
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o644))
	_, err := DeleteCampaigns(context.Background(), f, snapshotOf(f), []int64{1}, false, filepath.Join(file, "sub"))
	assert.ErrorContains(t, err, "결과 저장 폴더")
	assert.Empty(t, f.calls, "폴더를 못 쓰면 캠페인을 건드리지 않는다")
}
