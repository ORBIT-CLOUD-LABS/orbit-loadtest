package main

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
)

// campaignAdmin은 캠페인 정리에 쓰는 OTA 관리 API다. 테스트에서 가짜로 바꾼다.
type campaignAdmin interface {
	Campaigns(ctx context.Context, status string) ([]ota.Campaign, error)
	SetCampaignStatus(ctx context.Context, id int64, status string) error
	CampaignStats(ctx context.Context, id int64) (ota.Stats, error)
	DeleteCampaign(ctx context.Context, id int64) error
}

// InFlight는 캠페인 하나를 지금 받는 중·설치 중인 io 차량 수다. 켜져 있는 차량만 센다.
// 꺼진 차량은 볼륨에 남은 마지막 상태가 DOWNLOADING·INSTALLING이어도 결과를 보내지 않으므로 뺀다.
type InFlight struct {
	Downloading int `json:"downloading"`
	Installing  int `json:"installing"`
}

// Total은 받는 중과 설치 중을 합친 수다.
func (f InFlight) Total() int { return f.Downloading + f.Installing }

// inFlightByCampaign은 io 차량 현황에서 캠페인별 받는 중·설치 중 차량 수를 센다.
// 서버 통계의 inProgress는 대상 수에서 성공·실패를 뺀 값이라 꺼진 차량과 아직 받지 않은
// 차량까지 들어가므로 쓰지 않는다.
func inFlightByCampaign(vs []fleet.VehicleStatus) map[int64]InFlight {
	out := map[int64]InFlight{}
	for _, v := range vs {
		if v.Container != "running" || v.CampaignID == 0 {
			continue
		}
		f := out[v.CampaignID]
		switch v.Status {
		case "DOWNLOADING":
			f.Downloading++
		case "INSTALLING":
			f.Installing++
		default:
			continue
		}
		out[v.CampaignID] = f
	}
	return out
}

// CampaignCheck는 삭제 확인 화면에 보이는 캠페인 하나의 상태와 받는 중·설치 중 차량 수다.
type CampaignCheck struct {
	CampaignID int64    `json:"campaignId"`
	Status     string   `json:"status"`
	InFlight   InFlight `json:"inFlight"`
}

// CampaignDeletion은 캠페인 하나의 정리 결과다. Deleted가 거짓이면 Error나 InFlight에 이유가 있다.
type CampaignDeletion struct {
	CampaignID int64  `json:"campaignId"`
	Name       string `json:"name"`
	// Status는 정리 전 상태다. Deactivated면 앱이 INACTIVE로 바꿨다.
	Status      string   `json:"status"`
	Deactivated bool     `json:"deactivated"`
	InFlight    InFlight `json:"inFlight"`
	// Stats는 지우기 직전에 받은 서버 집계(대상·성공·실패·실패 이유)다. 지운 뒤에도 남기는 값이다.
	Stats   *ota.Stats `json:"stats,omitempty"`
	Deleted bool       `json:"deleted"`
	Error   string     `json:"error,omitempty"`
}

// CheckServerCampaigns는 고른 캠페인의 지금 상태와 io에서 받는 중·설치 중인 차량 수다.
// 삭제 확인 화면에 쓴다.
func (a *App) CheckServerCampaigns(ids []int64) ([]CampaignCheck, error) {
	c, err := a.otaAdmin()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
	defer cancel()
	byID, err := campaignsByID(ctx, c)
	if err != nil {
		return nil, err
	}
	flights, err := a.campaignInFlight()
	if err != nil {
		return nil, err
	}
	out := make([]CampaignCheck, 0, len(ids))
	for _, id := range ids {
		out = append(out, CampaignCheck{CampaignID: id, Status: byID[id].Status, InFlight: flights[id]})
	}
	return out, nil
}

// DeleteServerCampaigns는 고른 캠페인을 "비활성 → 유실 집계 → 삭제" 순서로 정리한다.
// ACTIVE·PAUSED 캠페인은 먼저 INACTIVE로 바꾸고, io에서 그 캠페인을 받는 중·설치 중인 차량이
// 남아 있으면 force가 아닐 때 지우지 않고 그 수를 돌려준다(늦게 오는 결과를 잃지 않게).
// 지우기 전에 서버 집계를 받아 ReportDir의 CSV에 남기고, 집계를 받지 못하면 지우지 않는다.
// 지우면 업데이트 결과·차량 이벤트 이력도 서버에서 함께 지워지고 되돌릴 수 없다.
func (a *App) DeleteServerCampaigns(ids []int64, force bool) (CampaignCleanup, error) {
	c, err := a.otaAdmin()
	if err != nil {
		return CampaignCleanup{}, err
	}
	// 집계 CSV는 지운 뒤에 쓰므로, 쓸 폴더를 먼저 확인해 지우고 나서 집계를 잃지 않게 한다.
	dir := expandHome(a.config().ReportDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return CampaignCleanup{}, fmt.Errorf("결과 저장 폴더를 쓸 수 없어 지우지 않았습니다: %w", err)
	}
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Minute)
	defer cancel()
	res, err := cleanupCampaigns(ctx, c, ids, a.campaignInFlight, force)
	if err != nil {
		return CampaignCleanup{}, err
	}
	out := CampaignCleanup{Results: res}
	if out.StatsFile, err = writeCampaignStats(dir, res, time.Now()); err != nil {
		out.StatsError = fmt.Sprint(err)
	}
	return out, nil
}

// CampaignCleanup은 DeleteServerCampaigns의 결과다. StatsFile은 지운 캠페인의 집계를 남긴 CSV다.
type CampaignCleanup struct {
	Results    []CampaignDeletion `json:"results"`
	StatsFile  string             `json:"statsFile,omitempty"`
	StatsError string             `json:"statsError,omitempty"`
}

// campaignInFlight는 io 차량 목록·상태를 새로 읽어 캠페인별 받는 중·설치 중 차량 수를 센다.
func (a *App) campaignInFlight() (map[int64]InFlight, error) {
	snap, err := a.StatusFor([]string{fleet.PartVehicles, fleet.PartStates})
	if err != nil {
		return nil, fmt.Errorf("io 차량 현황 읽기 실패: %w", err)
	}
	return inFlightByCampaign(snap.Vehicles), nil
}

func campaignsByID(ctx context.Context, c campaignAdmin) (map[int64]ota.Campaign, error) {
	cs, err := c.Campaigns(ctx, "")
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]ota.Campaign, len(cs))
	for _, x := range cs {
		byID[x.CampaignID] = x
	}
	return byID, nil
}

// cleanupCampaigns는 DeleteServerCampaigns의 순서를 따른다. 비활성으로 바꾸기를 모두 끝낸 뒤
// io 현황을 읽어, 바꾸는 사이에 시작한 차량도 센다.
func cleanupCampaigns(ctx context.Context, c campaignAdmin, ids []int64, inFlight func() (map[int64]InFlight, error), force bool) ([]CampaignDeletion, error) {
	byID, err := campaignsByID(ctx, c)
	if err != nil {
		return nil, err
	}
	out := make([]CampaignDeletion, 0, len(ids))
	for _, id := range ids {
		cp, ok := byID[id]
		d := CampaignDeletion{CampaignID: id, Name: cp.Name, Status: cp.Status}
		if !ok {
			d.Error = "서버에 없습니다(이미 지워짐)"
		} else if cp.Status == ota.StatusActive || cp.Status == ota.StatusPaused {
			if err := c.SetCampaignStatus(ctx, id, ota.StatusInactive); err != nil {
				d.Error = "비활성으로 바꾸지 못해 지우지 않았습니다: " + fmt.Sprint(err)
			} else {
				d.Deactivated = true
			}
		}
		out = append(out, d)
	}
	flights, err := inFlight()
	if err != nil {
		// 이미 비활성으로 바꾼 캠페인이 있을 수 있으므로 결과를 버리지 않고 지우지 않은 이유만 남긴다.
		for i := range out {
			if out[i].Error == "" {
				out[i].Error = "io 차량 현황을 읽지 못해 지우지 않았습니다: " + fmt.Sprint(err)
			}
		}
		return out, nil
	}
	for i := range out {
		d := &out[i]
		if d.Error != "" {
			continue
		}
		d.InFlight = flights[d.CampaignID]
		if d.InFlight.Total() > 0 && !force {
			d.Error = fmt.Sprintf("받는 중 %d대 · 설치 중 %d대가 남아 지우지 않았습니다", d.InFlight.Downloading, d.InFlight.Installing)
			continue
		}
		st, err := c.CampaignStats(ctx, d.CampaignID)
		if err != nil {
			d.Error = "유실 집계를 받지 못해 지우지 않았습니다: " + fmt.Sprint(err)
			continue
		}
		d.Stats = &st
		if err := c.DeleteCampaign(ctx, d.CampaignID); err != nil {
			d.Error = deleteCampaignError(err)
			continue
		}
		d.Deleted = true
	}
	return out, nil
}

func deleteCampaignError(err error) string {
	var ae *ota.APIError
	if errors.As(err, &ae) {
		if ae.Code == "CAMPAIGN_NOT_FOUND" {
			return "서버에 없습니다(이미 지워짐)"
		}
		if ae.Status == http.StatusConflict {
			return "진행 중인 캠페인이라 서버가 지우지 않았습니다(비활성으로 바꾼 뒤 다시 지우기)"
		}
		if ae.Status == 404 || ae.Status == 405 {
			return "서버가 삭제를 지원하지 않습니다(orbit-server 캠페인 삭제 API 배포 확인)"
		}
	}
	return fmt.Sprint(err)
}

// writeCampaignStats는 지운 캠페인의 지우기 직전 서버 집계를 dir/campaigns-deleted-<시각>.csv에 쓴다. dir은 있어야 한다.
// 같은 이름의 파일이 이미 있으면 덮어쓰지 않고 이름 뒤에 -2, -3을 붙인다.
// 지운 것이 없으면 쓰지 않고 빈 경로를 돌려준다.
func writeCampaignStats(dir string, ds []CampaignDeletion, now time.Time) (string, error) {
	rows := [][]string{{"campaign_id", "name", "status_before", "target_vehicles", "succeeded", "failed", "in_progress", "downloading", "installing", "failure_reasons", "deleted_at"}}
	for _, d := range ds {
		if !d.Deleted || d.Stats == nil {
			continue
		}
		reasons := make([]string, 0, len(d.Stats.FailureReasons))
		for k, v := range d.Stats.FailureReasons {
			reasons = append(reasons, fmt.Sprintf("%s=%d", k, v))
		}
		slices.Sort(reasons)
		rows = append(rows, []string{
			strconv.FormatInt(d.CampaignID, 10), d.Name, d.Status,
			strconv.FormatInt(d.Stats.TargetVehicles, 10), strconv.FormatInt(d.Stats.Succeeded, 10),
			strconv.FormatInt(d.Stats.Failed, 10), strconv.FormatInt(d.Stats.InProgress, 10),
			strconv.Itoa(d.InFlight.Downloading), strconv.Itoa(d.InFlight.Installing),
			strings.Join(reasons, ";"), now.Format(time.RFC3339),
		})
	}
	if len(rows) == 1 {
		return "", nil
	}
	// 같은 초에 두 번 정리하면 앞 파일을 덮어써 지운 캠페인의 집계를 잃으므로, 있으면 뒤에 번호를 붙인다.
	base := filepath.Join(dir, "campaigns-deleted-"+now.Format("20060102-150405"))
	var (
		path string
		f    *os.File
		err  error
	)
	for n := 1; ; n++ {
		path = base + ".csv"
		if n > 1 {
			path = base + "-" + strconv.Itoa(n) + ".csv"
		}
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if !errors.Is(err, os.ErrExist) {
			break
		}
	}
	if err != nil {
		return "", err
	}
	w := csv.NewWriter(f)
	if err := w.WriteAll(rows); err != nil {
		f.Close()
		return "", err
	}
	return path, f.Close()
}
