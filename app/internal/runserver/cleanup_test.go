package runserver

import (
	"context"
	"errors"
	"testing"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeArtifactDeleter map[int64]error

func (f fakeArtifactDeleter) DeleteArtifact(_ context.Context, id int64) error { return f[id] }

func TestDeleteFirmware(t *testing.T) {
	c := fakeArtifactDeleter{
		2: &ota.APIError{Status: 409, Code: "ARTIFACT_IN_USE"},
		3: &ota.APIError{Status: 405},
		4: errors.New("연결 끊김"),
	}
	out := DeleteFirmware(context.Background(), c, []int64{1, 2, 3, 4})
	require.Len(t, out, 4)
	assert.Empty(t, out[0].Error)
	assert.Contains(t, out[1].Error, "캠페인이 쓰는 중")
	assert.Contains(t, out[2].Error, "삭제를 지원하지 않습니다")
	assert.Equal(t, "연결 끊김", out[3].Error)
}

// fakeVehicles는 서버 차량 삭제 API와 io 묶음 목록 가짜다.
type fakeVehicles struct {
	batches map[string][]string
	deleted [][]string
}

func (f *fakeVehicles) DeleteVehicles(_ context.Context, ids []string) ota.DeleteResult {
	f.deleted = append(f.deleted, ids)
	return ota.DeleteResult{Deleted: len(ids)}
}

func (f *fakeVehicles) BatchVehicleIDs(_ context.Context, batch string) ([]string, error) {
	ids, ok := f.batches[batch]
	if !ok {
		return nil, errors.New("묶음 없음")
	}
	return ids, nil
}

func TestClearServerVehicles(t *testing.T) {
	f := &fakeVehicles{batches: map[string][]string{"b1": {"v1", "v2"}, "empty": nil}}
	ctx := context.Background()

	assert.Equal(t, ota.DeleteResult{}, ClearServerVehicles(ctx, f, nil))
	assert.Empty(t, f.deleted, "지울 차량이 없으면 서버를 부르지 않는다")

	res, err := ClearServerBatch(ctx, f, f, "b1")
	require.NoError(t, err)
	assert.Equal(t, 2, res.Deleted)
	assert.Equal(t, [][]string{{"v1", "v2"}}, f.deleted)

	_, err = ClearServerBatch(ctx, f, f, "none")
	assert.Error(t, err)
	res, err = ClearServerBatch(ctx, f, f, "empty")
	require.NoError(t, err)
	assert.Zero(t, res.Deleted)
	assert.Len(t, f.deleted, 1)
}
