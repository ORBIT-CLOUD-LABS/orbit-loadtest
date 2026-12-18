package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
)

// lockedExecutor는 시나리오 작업이 도는 동안 io 차량 묶음 잠금을 잡는다. 시험 도중에 API 띄우기나 일정의
// 묶음 전환이 차량 수·묶음을 바꾸지 못한다. 다른 쪽이 잡고 있으면 놓을 때까지 기다렸다 시작한다.
type lockedExecutor struct {
	runqueue.Executor
	lock *fleet.ChangeLock
}

// Execute는 runqueue.Executor다.
func (e lockedExecutor) Execute(ctx context.Context, run *runqueue.Run) error {
	holder := fmt.Sprintf("작업 %d(%s)", run.Job.ID, run.Job.Title)
	release, err := e.lock.TryAcquire(holder)
	if errors.Is(err, fleet.ErrBusy) {
		run.Logf("차량 묶음을 쓰는 쪽이 끝나기를 기다림 · %v", err)
		release, err = e.lock.Acquire(ctx, holder)
	}
	if err != nil {
		return err
	}
	defer release()
	return e.Executor.Execute(ctx, run)
}
