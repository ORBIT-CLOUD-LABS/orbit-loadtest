package runserver

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
)

// ScenarioFaults는 시나리오에 적은 장애(#101)를 넣고 되돌리기 끝을 기다린다. 회차 장애와 같은 인프라 장애 자동
// 복구(faultrun)가 채운다. 넣는 때는 시나리오 실행기가 정하고, 회차는 넣은 장애가 되돌려질 때까지 보고서·정리를
// 미룬다. 되돌리지 못하면 회차 장애처럼 작업을 실패로 끝내 일정이 다음 회차를 넣지 않게 한다.
type ScenarioFaults interface {
	// Inject는 장애를 넣고 기록 번호를 돌려준다. 앞 장애가 끝나지 않았거나 막혀 있으면 오류다.
	Inject(ctx context.Context, f faults.InfraFault, owner string) (int64, error)
	// Wait는 id 장애가 끝날 때까지 기다리고, 되돌리지 못했으면 오류를 돌려준다.
	Wait(ctx context.Context, id int64) error
}

// scenarioFaultRun은 작업 하나가 넣은 시나리오 장애다. scenario.Deps.Fault로 넣고, 회차가 끝날 때 되돌리기를 기다린다.
// 서버가 다시 떠 이어 간 작업은 다시 뜨기 전에 넣은 장애를 모르므로 기다리지 않는다(되돌리기는 faultrun이 이어 감).
type scenarioFaultRun struct {
	faults ScenarioFaults
	mu     sync.Mutex
	ids    []int64
}

func (s *scenarioFaultRun) inject(ctx context.Context, f faults.InfraFault, owner string) error {
	id, err := s.faults.Inject(ctx, f, owner)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.ids = append(s.ids, id)
	s.mu.Unlock()
	return nil
}

// wait는 넣은 장애가 모두 끝날 때까지 기다린다. 작업 취소에도 되돌리기는 끝까지 기다리고, 서버가 꺼질 때만
// 기다리지 않는다(ctx는 Execute가 받은 것).
func (s *scenarioFaultRun) wait(ctx context.Context) error {
	s.mu.Lock()
	ids := append([]int64(nil), s.ids...)
	s.mu.Unlock()
	if len(ids) == 0 {
		return nil
	}
	wctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		if !errors.Is(context.Cause(ctx), runqueue.ErrCanceled) {
			cancel()
		}
	})
	defer stop()
	var errs []error
	for _, id := range ids {
		if err := s.faults.Wait(wctx, id); err != nil {
			errs = append(errs, fmt.Errorf("시나리오 장애: %w", err))
		}
	}
	return errors.Join(errs...)
}
