package scenario

import (
	"context"
	"sync"
	"time"
)

// Run은 ctx가 끝날 때까지 every마다 진행을 읽고(Tick), 그와 따로 every마다 정한 때가 된 일(TickSchedule)을 한다.
// io가 바쁘면 현황 읽기가 틱 제한 시간까지 걸려 Tick이 그동안 다시 불리지 않으므로, 캠페인 시작·장애가
// 그만큼 밀리지 않게 둘을 다른 고루틴에서 돌린다.
//
// 한 번의 Tick·TickSchedule은 timeout까지 쓰고, ctx가 끝나도 하던 것은 마친다(캠페인 등록 도중 끊기지 않게).
// 둘 다 멈추면 돌아온다. 실행 중이 아니면 Tick·TickSchedule은 아무것도 하지 않는다.
func (r *Runner) Run(ctx context.Context, every, timeout time.Duration) {
	var wg sync.WaitGroup
	for _, tick := range []func(context.Context){r.Tick, r.TickSchedule} {
		wg.Go(func() {
			t := time.NewTicker(every)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
					tick(tctx)
					cancel()
				}
			}
		})
	}
	wg.Wait()
}
