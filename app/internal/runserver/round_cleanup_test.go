package runserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// finishedRound는 a1·a2·b1로 시작해 펌웨어 둘을 등록한 회차다. 정리 대기 표시도 남긴다.
func finishedRound(t *testing.T, rs *Rounds) Round {
	r := Round{
		RunID: "RUN", VehicleIDs: []string{"a1", "a2", "b1"},
		Firmware: []Registration{
			{Model: "K6-A", Version: "1.0.1", State: FirmwareRegistered, ArtifactID: 1},
			{Model: "K6-B", Version: "1.0.1", State: FirmwareRegistered, ArtifactID: 2},
		},
	}
	require.NoError(t, os.WriteFile(filepath.Join(rs.Dir, pendingFile), []byte("RUN\n"), 0o644))
	return r
}

func TestFinishRunsCleanupInFixedOrder(t *testing.T) {
	// a2는 컨테이너를 지워 io에 없다.
	rs, log, o := newRounds(t, vehicle("a1", "K6-A", "1.0.1", "running"), vehicle("b1", "K6-B", "1.0.0", "exited"))
	o.campaigns = []ota.Campaign{{CampaignID: 10, Status: ota.StatusActive}, {CampaignID: 11, Status: ota.StatusInactive}, {CampaignID: 99, Status: ota.StatusActive}}
	rs.Settle = func(context.Context, Round) error { log.add("settle"); return nil }
	losses := func(context.Context) error { log.add("losses"); return nil }
	report := func(context.Context) error { log.add("report"); return nil }

	require.NoError(t, rs.Finish(context.Background(), finishedRound(t, rs), []int64{10, 11}, report, losses, noLog))
	assert.Equal(t, []string{
		"status 10 INACTIVE", // 다른 작업의 캠페인(99)은 건드리지 않는다
		"settle",
		"report",
		"losses",
		"reset a1,b1",
		"delete-vehicles a2",
		"delete-campaign 10",
		"delete-campaign 11",
		"edge-mark",
		"delete-artifact 1",
		"delete-artifact 2",
		"edge-confirm 7 /firmware/K6-A/1.0.1/firmware.bin,/firmware/K6-B/1.0.1/firmware.bin",
	}, log.calls)
	_, err := os.Stat(filepath.Join(rs.Dir, pendingFile))
	assert.ErrorIs(t, err, os.ErrNotExist, "정리가 끝나면 다음 회차를 시작할 수 있다")
}

func TestFinishStopsAndBlocksNextRoundWhenEdgeNotConfirmed(t *testing.T) {
	rs, log, o := newRounds(t, vehicle("a1", "K6-A", "1.0.1", "running"), vehicle("b1", "K6-B", "1.0.1", "running"))
	rs.Edge = &fakeEdge{roundLog: log, err: errors.New("실리지 않음")}
	o.delArtErr = map[int64]error{2: &ota.APIError{Status: 404, Code: "ARTIFACT_NOT_FOUND"}}

	err := rs.Finish(context.Background(), finishedRound(t, rs), nil, func(context.Context) error { return nil }, nil, noLog)
	require.ErrorContains(t, err, "9단계(Edge 캐시 확인) 실패")
	assert.Contains(t, log.calls, "edge-confirm 7 /firmware/K6-A/1.0.1/firmware.bin", "이미 없던 펌웨어는 이번 퍼지로 보지 않는다")
	_, _, err = rs.Prepare(context.Background(), "NEXT", twoModelScenario(), AutoRound{SizeMB: 1}, noLog)
	assert.ErrorIs(t, err, ErrRoundPending)
}

func TestFinishAgainChecksEdgeForFirmwareDeletedBeforeStop(t *testing.T) {
	// 앞선 정리가 펌웨어를 지운 뒤 Edge 확인 전에 꺼졌다. 남긴 위치(5)에서 지운 펌웨어도 다시 확인한다.
	rs, log, o := newRounds(t, vehicle("a1", "K6-A", "1.0.1", "running"), vehicle("b1", "K6-B", "1.0.1", "running"))
	o.delArtErr = map[int64]error{1: &ota.APIError{Status: 404, Code: "ARTIFACT_NOT_FOUND"}}
	r := finishedRound(t, rs)
	mark := int64(5)
	r.EdgeMark = &mark

	require.NoError(t, rs.Finish(context.Background(), r, nil, func(context.Context) error { return nil }, nil, noLog))
	assert.NotContains(t, log.calls, "edge-mark")
	assert.Contains(t, log.calls, "edge-confirm 5 /firmware/K6-A/1.0.1/firmware.bin,/firmware/K6-B/1.0.1/firmware.bin")
}

func TestFinishKeepsCampaignsWhenReportFails(t *testing.T) {
	rs, log, _ := newRounds(t, vehicle("a1", "K6-A", "1.0.1", "running"))
	err := rs.Finish(context.Background(), finishedRound(t, rs), []int64{10}, func(context.Context) error { return errors.New("디스크 가득") }, nil, noLog)
	require.ErrorContains(t, err, "3단계(보고서) 실패")
	assert.NotContains(t, log.calls, "delete-campaign 10", "집계 전에 캠페인을 지우지 않는다")
}

func TestFinishKeepsCampaignsWhenLossesNotCounted(t *testing.T) {
	rs, log, _ := newRounds(t, vehicle("a1", "K6-A", "1.0.1", "running"))
	report := func(context.Context) error { return nil }
	losses := func(context.Context) error { return errors.New("유실 건수를 재지 못했습니다") }
	err := rs.Finish(context.Background(), finishedRound(t, rs), []int64{10}, report, losses, noLog)
	require.ErrorContains(t, err, "4단계(유실 집계) 실패")
	assert.NotContains(t, log.calls, "delete-campaign 10", "유실을 세지 못하면 캠페인을 지우지 않는다")
	_, _, err = rs.Prepare(context.Background(), "NEXT", twoModelScenario(), AutoRound{SizeMB: 1}, noLog)
	assert.ErrorIs(t, err, ErrRoundPending)
}
