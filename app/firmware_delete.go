package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/firmware"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
)

// ServerFirmware는 서버(Origin)에 등록된 펌웨어 전체다. 차종·버전 순이다.
func (a *App) ServerFirmware() ([]ota.Artifact, error) {
	c, err := a.otaAdmin()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
	defer cancel()
	arts, err := c.Artifacts(ctx, "")
	if err != nil {
		return nil, err
	}
	sort.SliceStable(arts, func(i, j int) bool {
		if arts[i].Model != arts[j].Model {
			return arts[i].Model < arts[j].Model
		}
		return arts[i].Version < arts[j].Version
	})
	return arts, nil
}

// FirmwareDeletion은 서버 펌웨어 하나의 삭제 결과다. Error가 비면 지워졌다.
type FirmwareDeletion struct {
	ArtifactID int64  `json:"artifactId"`
	Error      string `json:"error,omitempty"`
}

// DeleteServerFirmware는 고른 펌웨어를 서버와 Origin 저장소에서 지운다. 되돌릴 수 없다.
// 캠페인이 쓰는 펌웨어는 서버가 거절하므로 그 캠페인을 먼저 지워야 한다.
func (a *App) DeleteServerFirmware(ids []int64) ([]FirmwareDeletion, error) {
	c, err := a.otaAdmin()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Minute)
	defer cancel()
	out := make([]FirmwareDeletion, 0, len(ids))
	for _, id := range ids {
		d := FirmwareDeletion{ArtifactID: id}
		if err := c.DeleteArtifact(ctx, id); err != nil {
			d.Error = deleteFirmwareError(err)
		}
		out = append(out, d)
	}
	return out, nil
}

// ServerCampaigns는 서버에 등록된 캠페인 전체다. 최근 등록한 것이 위다.
func (a *App) ServerCampaigns() ([]ota.Campaign, error) {
	c, err := a.otaAdmin()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
	defer cancel()
	cs, err := c.Campaigns(ctx, "")
	if err != nil {
		return nil, err
	}
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].CampaignID > cs[j].CampaignID })
	return cs, nil
}

// CampaignDeletion은 캠페인 하나의 삭제 결과다. Error가 비면 지워졌다.
type CampaignDeletion struct {
	CampaignID int64  `json:"campaignId"`
	Error      string `json:"error,omitempty"`
}

// DeleteServerCampaigns는 고른 캠페인을 서버에서 지운다. 업데이트 결과·차량 이벤트 이력도
// 함께 지워지고 되돌릴 수 없다. 펌웨어를 지우기 전에 그 펌웨어를 쓰는 캠페인을 지울 때 쓴다.
func (a *App) DeleteServerCampaigns(ids []int64) ([]CampaignDeletion, error) {
	c, err := a.otaAdmin()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Minute)
	defer cancel()
	out := make([]CampaignDeletion, 0, len(ids))
	for _, id := range ids {
		d := CampaignDeletion{CampaignID: id}
		if err := c.DeleteCampaign(ctx, id); err != nil {
			d.Error = deleteCampaignError(err)
		}
		out = append(out, d)
	}
	return out, nil
}

func deleteCampaignError(err error) string {
	var ae *ota.APIError
	if errors.As(err, &ae) {
		if ae.Code == "CAMPAIGN_NOT_FOUND" {
			return "서버에 없습니다(이미 지워짐)"
		}
		if ae.Status == 404 || ae.Status == 405 {
			return "서버가 삭제를 지원하지 않습니다(orbit-server 캠페인 삭제 API 배포 확인)"
		}
	}
	return fmt.Sprint(err)
}

func deleteFirmwareError(err error) string {
	var ae *ota.APIError
	if errors.As(err, &ae) {
		switch ae.Code {
		case "ARTIFACT_IN_USE":
			return "캠페인이 쓰는 중입니다. 아래 서버 캠페인에서 그 캠페인을 먼저 지워야 합니다"
		case "ARTIFACT_NOT_FOUND":
			return "서버에 없습니다(이미 지워짐)"
		}
		if ae.Status == 404 || ae.Status == 405 {
			return "서버가 삭제를 지원하지 않습니다(orbit-server 펌웨어 삭제 API 배포 확인)"
		}
	}
	return fmt.Sprint(err)
}

// DeleteFirmwareFiles는 이 컴퓨터에 만든 펌웨어 파일을 지우고, 같은 폴더의
// firmware.csv에서도 뺀다. 지운 파일 수를 반환한다. 서버에 등록된 것은 그대로다.
func (a *App) DeleteFirmwareFiles(files []firmware.File) (int, error) {
	n := 0
	byDir := map[string][]string{}
	for _, f := range files {
		if f.Path == "" {
			continue
		}
		if err := os.Remove(f.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return n, err
		}
		n++
		byDir[filepath.Dir(f.Path)] = append(byDir[filepath.Dir(f.Path)], filepath.Base(f.Path))
	}
	for dir, names := range byDir {
		csv := filepath.Join(dir, "firmware.csv")
		rest, err := firmware.ReadCSV(csv)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return n, err
		}
		rest = slices.DeleteFunc(rest, func(f firmware.File) bool { return slices.Contains(names, f.Name) })
		if err := firmware.WriteCSV(dir, rest); err != nil {
			return n, err
		}
	}
	return n, nil
}
