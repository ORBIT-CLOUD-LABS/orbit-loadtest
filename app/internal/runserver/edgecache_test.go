package runserver

import (
	"context"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakePurges는 퍼지 목록 가짜다. 부를 때마다 lists에서 하나씩 꺼내고, 다 쓰면 마지막 것을 준다.
type fakePurges struct {
	last   int64
	lists  [][]string
	afters []int64
}

func (f *fakePurges) Purges(_ context.Context, after int64) (ota.Purges, error) {
	f.afters = append(f.afters, after)
	if after < 0 {
		return ota.Purges{LastID: f.last}, nil
	}
	var paths []string
	if len(f.lists) > 0 {
		paths = f.lists[0]
		if len(f.lists) > 1 {
			f.lists = f.lists[1:]
		}
	}
	return ota.Purges{LastID: f.last, Paths: paths}, nil
}

func TestOriginPath(t *testing.T) {
	assert.Equal(t, "/firmware/K6-A/1.0.1/firmware.bin", OriginPath("K6-A", "1.0.1"))
}

func TestPurgeWatchWaitsUntilAllPathsListed(t *testing.T) {
	a, b := OriginPath("K6-A", "1.0.1"), OriginPath("K6-B", "1.0.1")
	f := &fakePurges{last: 40, lists: [][]string{{}, {a}, {"/other", a, b}}}
	w := PurgeWatch{Purges: f, Every: time.Millisecond, Timeout: time.Second, Settle: time.Millisecond}

	mark, err := w.Mark(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(40), mark)
	require.NoError(t, w.Confirm(context.Background(), mark, []string{a, b}))
	assert.Equal(t, []int64{-1, 40, 40, 40}, f.afters, "Mark 위치 뒤만 본다")
}

func TestPurgeWatchFailsWhenPathNeverListed(t *testing.T) {
	f := &fakePurges{lists: [][]string{{OriginPath("K6-A", "1.0.1")}}}
	w := PurgeWatch{Purges: f, Every: time.Millisecond, Timeout: 10 * time.Millisecond, Settle: time.Millisecond}
	err := w.Confirm(context.Background(), 0, []string{OriginPath("K6-A", "1.0.1"), OriginPath("K6-B", "1.0.1")})
	assert.ErrorContains(t, err, "/firmware/K6-B/1.0.1/firmware.bin가 실리지 않았습니다")
}
