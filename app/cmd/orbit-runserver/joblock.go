package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
)

// fleetGate는 시나리오 작업이 도는 동안 io 차량 묶음 잠금을 잡게 하는 runqueue.Gate다. 시험 도중에 API
// 띄우기나 일정의 묶음 전환이 차량 수·묶음을 바꾸지 못한다. 다른 쪽이 잡고 있으면 작업은 queued로 남아
// 놓을 때까지 기다렸다 시작한다.
func fleetGate(lock *fleet.ChangeLock) runqueue.Gate {
	return func(ctx context.Context, j runqueue.Job, logf func(string, ...any)) (func(), error) {
		holder := fmt.Sprintf("작업 %d(%s)", j.ID, j.Title)
		release, err := lock.TryAcquire(holder)
		if errors.Is(err, fleet.ErrBusy) {
			logf("차량 묶음을 쓰는 쪽이 끝나기를 기다림 · %v", err)
			return lock.Acquire(ctx, holder)
		}
		return release, err
	}
}
