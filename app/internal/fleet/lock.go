package fleet

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// ErrBusy는 다른 쪽이 io 차량 묶음 잠금(ChangeLock)을 잡고 있을 때다.
var ErrBusy = errors.New("io 차량 묶음을 다른 쪽이 쓰고 있습니다")

// ChangeLock은 io 차량 묶음을 바꾸거나 그 위에서 시험하는 쪽(API 차량 띄우기, 일정의 묶음 전환,
// 시나리오 작업)이 함께 잡는 잠금이다. 한 번에 한 쪽만 잡는다. 띄우는 도중에 시험하면 차량 수가 늘어나는
// 중에 재고, 두 쪽이 같은 현황으로 묶음 차수·네트워크를 고르면 겹친다. 0값으로 쓴다.
type ChangeLock struct {
	mu     sync.Mutex
	holder string
	// released는 잡은 쪽이 놓을 때 닫힌다. nil이면 아무도 잡지 않았다.
	released chan struct{}
}

// TryAcquire는 잠금을 바로 잡는다. holder는 잡은 쪽 설명이다(다른 쪽 오류에 보인다). 이미 잡혀 있으면
// 잡은 쪽을 담은 ErrBusy다. 돌려준 release로 놓는다(두 번 불러도 된다).
func (l *ChangeLock) TryAcquire(holder string) (release func(), err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released != nil {
		return nil, fmt.Errorf("%w: %s", ErrBusy, l.holder)
	}
	return l.take(holder), nil
}

// Acquire는 잠금이 풀릴 때까지 기다려 잡는다. ctx가 먼저 끝나면 ctx.Err()다.
func (l *ChangeLock) Acquire(ctx context.Context, holder string) (release func(), err error) {
	for {
		l.mu.Lock()
		released := l.released
		if released == nil {
			release := l.take(holder)
			l.mu.Unlock()
			return release, nil
		}
		l.mu.Unlock()
		select {
		case <-released:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// take는 holder로 잠금을 잡는다. l.mu를 잡은 채 부른다.
func (l *ChangeLock) take(holder string) func() {
	released := make(chan struct{})
	l.holder, l.released = holder, released
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			l.holder, l.released = "", nil
			l.mu.Unlock()
			close(released)
		})
	}
}
