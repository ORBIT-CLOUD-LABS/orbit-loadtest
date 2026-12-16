package runserver

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
)

// OriginPath는 서버가 차종·버전 펌웨어를 두는 Origin 경로다. Edge 캐시 키와 퍼지 목록의 경로가 이 형식이다
// (orbit-server ArtifactRelease.originPath). 같은 차종·버전을 다시 등록하면 같은 경로를 쓰므로,
// 퍼지가 Edge에 닿기 전에 다음 회차를 등록하면 Edge가 옛 파일을 내려 차량이 해시 검증에 실패한다.
func OriginPath(model, version string) string {
	return "/firmware/" + model + "/" + version + "/firmware.bin"
}

// EdgeCache는 펌웨어를 지운 뒤 Edge 캐시가 지워졌는지 확인한다.
type EdgeCache interface {
	// Mark는 펌웨어를 지우기 전에 부른다. 돌려준 위치를 Confirm에 넘긴다.
	Mark(ctx context.Context) (int64, error)
	// Confirm은 Mark 뒤에 지운 펌웨어 경로가 Edge 캐시에서 지워졌다고 볼 수 있을 때까지 기다린다.
	Confirm(ctx context.Context, mark int64, paths []string) error
}

// PurgeLister는 서버의 Edge 퍼지 목록이다. ota.EdgeClient가 채운다.
type PurgeLister interface {
	Purges(ctx context.Context, after int64) (ota.Purges, error)
}

// Edge Pod가 퍼지 목록을 읽는 주기다(orbit-server CdnPurgeController).
const edgePurgePoll = 5 * time.Second

// PurgeWatch는 서버 퍼지 목록으로 Edge 캐시가 지워졌는지 본다. Edge Pod는 캐시를 지웠는지 바깥에 알리지 않으므로,
// 지운 경로가 Edge가 읽는 퍼지 목록에 실린 것을 확인한 뒤 Edge가 두 번 읽을 시간(Settle)을 더 기다린다.
type PurgeWatch struct {
	Purges PurgeLister
	// Every는 퍼지 목록을 다시 읽는 주기다. 0이면 Edge 주기(5초)다.
	Every time.Duration
	// Timeout은 경로가 목록에 실리기를 기다리는 시간이다. 0이면 2분이다.
	Timeout time.Duration
	// Settle은 경로가 실린 뒤 더 기다리는 시간이다. 0이면 Edge 주기 두 번과 여유 5초다.
	Settle time.Duration
}

// Mark는 지금 퍼지 목록 위치다. 이 뒤에 기록되는 퍼지만 Confirm이 본다.
func (w PurgeWatch) Mark(ctx context.Context) (int64, error) {
	p, err := w.Purges.Purges(ctx, -1)
	if err != nil {
		return 0, fmt.Errorf("Edge 퍼지 목록 위치: %w", err)
	}
	return p.LastID, nil
}

// Confirm은 paths가 모두 mark 뒤 퍼지 목록에 실리면 Settle만큼 더 기다리고 돌아온다.
// Timeout 안에 실리지 않으면 오류다.
func (w PurgeWatch) Confirm(ctx context.Context, mark int64, paths []string) error {
	every, timeout, settle := w.Every, w.Timeout, w.Settle
	if every <= 0 {
		every = edgePurgePoll
	}
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	if settle <= 0 {
		settle = 2*edgePurgePoll + 5*time.Second
	}
	var missing []string
	done, err := poll(ctx, every, timeout, func() (bool, error) {
		p, err := w.Purges.Purges(ctx, mark)
		if err != nil {
			return false, fmt.Errorf("Edge 퍼지 목록: %w", err)
		}
		missing = slices.DeleteFunc(slices.Clone(paths), func(s string) bool { return slices.Contains(p.Paths, s) })
		return len(missing) == 0, nil
	})
	if err != nil {
		return err
	}
	if !done {
		return fmt.Errorf("Edge 퍼지 목록에 %s가 실리지 않았습니다", strings.Join(missing, ", "))
	}
	return sleep(ctx, settle)
}

// poll은 check가 끝났다고 할 때까지 every마다 부른다. timeout이 지나도 끝나지 않으면 거짓이다.
func poll(ctx context.Context, every, timeout time.Duration, check func() (bool, error)) (bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		done, err := check()
		if err != nil || done {
			return done, err
		}
		if time.Now().After(deadline) {
			return false, nil
		}
		if err := sleep(ctx, every); err != nil {
			return false, err
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
