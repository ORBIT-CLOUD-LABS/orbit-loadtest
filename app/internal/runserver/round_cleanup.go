package runserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
)

// roundStep은 회차 정리 한 단계다.
type roundStep struct {
	name string
	run  func() error
}

// Finish는 끝난 회차를 아래 순서로 정리한다. 순서는 서버 제약에서 나온 것이라 바꾸지 않는다.
//
//  1. 캠페인 비활성: 진행 중인 캠페인은 서버가 지우지 않는다
//  2. 휴지·잔잔함 확인(Settle)
//  3. 보고서(report), 4. 유실 집계(Losses): 캠페인을 지우면 업데이트 결과·이벤트가 서버에서 사라지므로 그 전에 한다
//  5. 차량을 시작 버전으로 되돌리기(fleet ResetState): io에 남은 차량만. 다음 체크인 때 서버의 차량 버전이 덮어써진다
//  6. io에 없는 차량(지운 컨테이너)만 서버 차량 기록 지우기
//  7. 그 회차 캠페인 삭제: 캠페인이 쓰는 펌웨어는 서버가 지우지 않는다
//  8. 그 캠페인이 쓰던 펌웨어 삭제: 같은 차종·버전은 다시 등록할 수 없으므로 다음 회차 전에 지운다
//  9. Edge 캐시가 지워진 것 확인: 다음 회차가 같은 경로로 등록하므로 옛 캐시가 남으면 안 된다
//
// campaigns는 이 회차가 등록한 캠페인이다(scenario.State.CampaignIDs). 한 단계라도 실패하면 거기서 멈추고
// 정리 대기로 남겨 다음 회차(Prepare)를 막는다. 모두 끝나면 정리 대기 표시를 지운다.
func (rs *Rounds) Finish(ctx context.Context, r Round, campaigns []int64, report func(context.Context) error, logf func(string, ...any)) error {
	var (
		present, gone []string
		mark          int64
		purged        []string
	)
	steps := []roundStep{
		{"캠페인 비활성", func() error { return rs.deactivate(ctx, campaigns) }},
		{"휴지·잔잔함 확인", func() error {
			if rs.Settle == nil {
				logf("휴지·잔잔함 확인이 아직 없어 건너뜀(#105)")
				return nil
			}
			return rs.Settle(ctx, r)
		}},
		{"보고서", func() error { return report(ctx) }},
		{"유실 집계", func() error {
			if rs.Losses == nil {
				logf("유실 집계가 아직 없어 건너뜀(#106)")
				return nil
			}
			return rs.Losses(ctx, r)
		}},
		{"차량 되돌리기", func() error {
			var err error
			if present, gone, err = rs.split(ctx, r.VehicleIDs); err != nil || len(present) == 0 {
				return err
			}
			res, err := rs.Fleet.ResetState(ctx, present, nil)
			if err == nil {
				logf("차량 %d대 시작 버전으로 되돌림 · 다시 켬 %d대", res.Reset, res.Restarted)
			}
			return err
		}},
		{"io에 없는 차량 서버 기록 지우기", func() error {
			if res := ClearServerVehicles(ctx, rs.OTA, gone); len(res.Failed) > 0 {
				return errors.New(strings.Join(res.Failed, "; "))
			}
			return nil
		}},
		{"캠페인 삭제", func() error { return rs.deleteCampaigns(ctx, campaigns) }},
		{"펌웨어 삭제", func() error {
			// 지우기 전 위치를 받아 두어야 이 회차가 만든 퍼지만 본다. 위치는 회차 기록에 남겨,
			// 정리 도중 꺼져 다시 정리할 때 앞서 지운 펌웨어도 같은 위치 뒤에서 확인한다.
			again := r.EdgeMark != nil
			if !again {
				m, err := rs.Edge.Mark(ctx)
				if err != nil {
					return err
				}
				r.EdgeMark = &m
				if err := rs.save(r); err != nil {
					return fmt.Errorf("회차 기록 저장: %w", err)
				}
			}
			mark = *r.EdgeMark
			var err error
			purged, err = rs.deleteFirmware(ctx, r, again)
			return err
		}},
		{"Edge 캐시 확인", func() error {
			if len(purged) == 0 {
				return nil
			}
			return rs.Edge.Confirm(ctx, mark, purged)
		}},
	}
	for i, st := range steps {
		if err := st.run(); err != nil {
			return fmt.Errorf("회차 %s 정리 %d단계(%s) 실패. 다음 회차를 시작하지 않습니다. 서버에 남은 것을 확인하고 %s를 지워 주십시오: %w",
				r.RunID, i+1, st.name, filepath.Join(rs.Dir, pendingFile), err)
		}
		logf("정리 %d/%d %s", i+1, len(steps), st.name)
	}
	if p, _ := rs.pending(); p == r.RunID {
		if err := os.Remove(filepath.Join(rs.Dir, pendingFile)); err != nil {
			return fmt.Errorf("정리 대기 표시 지우기: %w", err)
		}
	}
	return nil
}

// deactivate는 ids 가운데 ACTIVE·PAUSED인 캠페인을 INACTIVE로 바꾼다. 서버에 없는 캠페인은 넘어간다.
func (rs *Rounds) deactivate(ctx context.Context, ids []int64) error {
	cs, err := rs.OTA.Campaigns(ctx, "")
	if err != nil {
		return err
	}
	for _, c := range cs {
		if !slices.Contains(ids, c.CampaignID) || (c.Status != ota.StatusActive && c.Status != ota.StatusPaused) {
			continue
		}
		if err := rs.OTA.SetCampaignStatus(ctx, c.CampaignID, ota.StatusInactive); err != nil {
			return fmt.Errorf("캠페인 #%d: %w", c.CampaignID, err)
		}
	}
	return nil
}

// split은 ids를 지금 io에 있는 차량과 없는 차량(지운 컨테이너)으로 나눈다.
func (rs *Rounds) split(ctx context.Context, ids []string) (present, gone []string, err error) {
	snap, err := rs.Fleet.Status(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("io 차량 현황: %w", err)
	}
	on := make(map[string]bool, len(snap.Vehicles))
	for _, v := range snap.Vehicles {
		on[v.ID] = true
	}
	for _, id := range ids {
		if on[id] {
			present = append(present, id)
		} else {
			gone = append(gone, id)
		}
	}
	return present, gone, nil
}

// deleteCampaigns는 캠페인을 지운다. 이미 없는 캠페인은 넘어간다.
func (rs *Rounds) deleteCampaigns(ctx context.Context, ids []int64) error {
	for _, id := range ids {
		if err := rs.OTA.DeleteCampaign(ctx, id); err != nil && !isAPICode(err, "CAMPAIGN_NOT_FOUND") {
			return fmt.Errorf("캠페인 #%d: %s", id, deleteCampaignError(err))
		}
	}
	return nil
}

// deleteFirmware는 회차가 등록한 펌웨어를 지우고, 이번에 지운 것의 Origin 경로를 돌려준다.
// 이미 없는 펌웨어는 앞서 지운 것이라 경로에 넣지 않는다. 다만 again(앞선 정리가 같은 위치에서 지우다 멈춤)이면
// 그 퍼지도 위치 뒤에 실렸으므로 경로에 넣어 Edge 캐시 확인을 건너뛰지 않게 한다.
func (rs *Rounds) deleteFirmware(ctx context.Context, r Round, again bool) ([]string, error) {
	var paths []string
	for _, f := range r.Firmware {
		if f.State != FirmwareRegistered {
			continue
		}
		err := rs.OTA.DeleteArtifact(ctx, f.ArtifactID)
		switch {
		case err == nil:
			paths = append(paths, OriginPath(f.Model, f.Version))
		case isAPICode(err, "ARTIFACT_NOT_FOUND"):
			if again {
				paths = append(paths, OriginPath(f.Model, f.Version))
			}
		default:
			return paths, fmt.Errorf("펌웨어 #%d(%s %s): %s", f.ArtifactID, f.Model, f.Version, deleteFirmwareError(err))
		}
	}
	return paths, nil
}

func isAPICode(err error, code string) bool {
	var ae *ota.APIError
	return errors.As(err, &ae) && ae.Code == code
}
