package main

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runapi"
)

// launchFleet는 io 묶음 띄우기다. *fleet.Manager가 채운다.
type launchFleet interface {
	Prepare(ctx context.Context, spec fleet.Spec) (fleet.Prepared, error)
	Launch(ctx context.Context, p fleet.Prepared, spec fleet.Spec, annotationID string, onProgress func(fleet.Progress)) error
}

// fleetLauncher는 API(POST /v1/fleet)로 받은 차량 띄우기다(runapi.FleetLauncher). 수천 대는 요청 시간 안에
// 끝나지 않으므로 첫 차량까지만 기다리고 나머지는 실행 서버 수명(ctx) 동안 뒤에서 띄운다. 한 번에 하나만
// 띄운다: 묶음 차수·네트워크를 그때 현황으로 정하므로 겹쳐 띄우면 같은 이름·네트워크를 고른다.
type fleetLauncher struct {
	ctx   context.Context
	fleet launchFleet

	busy atomic.Bool
}

// startResult는 첫 진행, 또는 첫 진행 전에 끝난 띄우기의 오류다.
type startResult struct {
	progress fleet.Progress
	err      error
}

// Start는 runapi.FleetLauncher다.
func (l *fleetLauncher) Start(ctx context.Context, spec fleet.Spec) (fleet.Progress, error) {
	if !l.busy.CompareAndSwap(false, true) {
		return fleet.Progress{}, runapi.ErrLaunchBusy
	}
	p, err := l.fleet.Prepare(ctx, spec)
	if err != nil {
		l.busy.Store(false)
		return fleet.Progress{}, err
	}
	started := make(chan startResult, 1)
	go func() {
		defer l.busy.Store(false)
		var last fleet.Progress
		progressed := false
		err := l.fleet.Launch(l.ctx, p, spec, "", func(pr fleet.Progress) {
			if !progressed {
				progressed = true
				started <- startResult{progress: pr}
			}
			last = pr
		})
		if !progressed {
			if err == nil {
				err = errors.New("띄우기가 진행 없이 끝났습니다")
			}
			started <- startResult{err: err}
		}
		logLaunch(p.Batch, last, err)
	}()
	select {
	case r := <-started:
		return r.progress, r.err
	case <-ctx.Done():
		return fleet.Progress{Batch: p.Batch, Total: len(p.Vehicles)}, nil
	}
}

// Busy는 runapi.FleetLauncher다.
func (l *fleetLauncher) Busy() bool { return l.busy.Load() }

// logLaunch는 API로 띄운 묶음의 마지막 진행을 남긴다. 띄우는 동안의 진행은 GET /v1/fleet로 본다.
func logLaunch(batch string, last fleet.Progress, err error) {
	attrs := []any{"batch", batch, "total", last.Total, "started", last.Started, "failed", last.Failed, "canceled", last.Canceled}
	if len(last.Errors) > 0 {
		attrs = append(attrs, "errors", last.Errors)
	}
	if err != nil {
		slog.Error("차량 띄우기 실패", append(attrs, "err", err)...)
		return
	}
	slog.Info("차량 띄우기 끝", attrs...)
}
