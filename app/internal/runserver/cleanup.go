package runserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
)

// ArtifactDeleter는 서버 펌웨어 삭제 API다. ota.Client가 채운다.
type ArtifactDeleter interface {
	DeleteArtifact(ctx context.Context, id int64) error
}

// FirmwareDeletion은 서버 펌웨어 하나의 삭제 결과다. Error가 비면 지워졌다.
type FirmwareDeletion struct {
	ArtifactID int64  `json:"artifactId"`
	Error      string `json:"error,omitempty"`
}

// DeleteFirmware는 고른 펌웨어를 서버와 Origin 저장소에서 지운다. 되돌릴 수 없다.
// 캠페인이 쓰는 펌웨어는 서버가 거절하므로 그 캠페인을 먼저 DeleteCampaigns로 지워야 한다.
func DeleteFirmware(ctx context.Context, c ArtifactDeleter, ids []int64) []FirmwareDeletion {
	out := make([]FirmwareDeletion, 0, len(ids))
	for _, id := range ids {
		d := FirmwareDeletion{ArtifactID: id}
		if err := c.DeleteArtifact(ctx, id); err != nil {
			d.Error = deleteFirmwareError(err)
		}
		out = append(out, d)
	}
	return out
}

func deleteFirmwareError(err error) string {
	var ae *ota.APIError
	if errors.As(err, &ae) {
		switch ae.Code {
		case "ARTIFACT_IN_USE":
			return "캠페인이 쓰는 중입니다. 그 캠페인을 먼저 지워야 합니다"
		case "ARTIFACT_NOT_FOUND":
			return "서버에 없습니다(이미 지워짐)"
		}
		if ae.Status == 404 || ae.Status == 405 {
			return "서버가 삭제를 지원하지 않습니다(orbit-server 펌웨어 삭제 API 배포 확인)"
		}
	}
	return fmt.Sprint(err)
}

// VehicleDeleter는 서버 차량 삭제 API다. ota.Client가 채운다.
type VehicleDeleter interface {
	DeleteVehicles(ctx context.Context, ids []string) ota.DeleteResult
}

// BatchVehicles는 io 묶음의 차량 ID를 읽는다. *fleet.Manager가 채운다.
type BatchVehicles interface {
	BatchVehicleIDs(ctx context.Context, batch string) ([]string, error)
}

// ClearServerVehicles는 고른 차량을 OTA 서버 DB에서만 지운다. 컨테이너는 그대로 둔다.
// 시나리오를 처음부터 다시 돌릴 때 서버 기록(업데이트 결과·이벤트)을 비우는 용도다.
// 켜져 있는 차량은 다음 체크인 때 다시 등록된다.
func ClearServerVehicles(ctx context.Context, c VehicleDeleter, ids []string) ota.DeleteResult {
	if len(ids) == 0 {
		return ota.DeleteResult{}
	}
	return c.DeleteVehicles(ctx, ids)
}

// ClearServerBatch는 묶음 차량을 OTA 서버 DB에서만 지운다. 컨테이너는 그대로 둔다.
func ClearServerBatch(ctx context.Context, fleet BatchVehicles, c VehicleDeleter, batch string) (ota.DeleteResult, error) {
	ids, err := fleet.BatchVehicleIDs(ctx, batch)
	if err != nil {
		return ota.DeleteResult{}, err
	}
	return ClearServerVehicles(ctx, c, ids), nil
}
