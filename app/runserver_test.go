package main

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runapi"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runclient"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
)

func job(id int64, st runqueue.Status, started bool) runqueue.Job {
	j := runqueue.Job{ID: id, Status: st}
	if started {
		j.StartedAt = time.Unix(id, 0)
	}
	return j
}

func ids(jobs []runqueue.Job) []int64 {
	out := make([]int64, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, j.ID)
	}
	return out
}

func TestVisibleJobsShowsRunningAndQueue(t *testing.T) {
	jobs := []runqueue.Job{job(1, runqueue.StatusDone, true), job(2, runqueue.StatusRunning, true), job(3, runqueue.StatusQueued, false)}
	shown, cur := visibleJobs(jobs)
	assert.Equal(t, []int64{1, 2, 3}, ids(shown), "넣은 순서 그대로")
	require.NotNil(t, cur)
	assert.Equal(t, int64(2), cur.ID, "돌고 있는 작업을 그린다")
}

func TestVisibleJobsFallsBackToLastStarted(t *testing.T) {
	jobs := []runqueue.Job{job(1, runqueue.StatusDone, true), job(2, runqueue.StatusFailed, true), job(3, runqueue.StatusCanceled, false)}
	_, cur := visibleJobs(jobs)
	require.NotNil(t, cur)
	assert.Equal(t, int64(2), cur.ID, "시작 전에 취소한 작업은 그릴 상태가 없어 건너뛴다")

	_, cur = visibleJobs(nil)
	assert.Nil(t, cur)
}

func TestVisibleJobsTrimsOldFinished(t *testing.T) {
	var jobs []runqueue.Job
	for i := int64(1); i <= finishedJobsShown+5; i++ {
		jobs = append(jobs, job(i, runqueue.StatusDone, true))
	}
	jobs = append(jobs, job(100, runqueue.StatusQueued, false))
	shown, _ := visibleJobs(jobs)
	require.Len(t, shown, finishedJobsShown+1)
	assert.Equal(t, int64(6), shown[0].ID, "오래된 끝난 작업부터 뺀다")
	assert.Equal(t, int64(100), shown[len(shown)-1].ID, "기다리는 작업은 모두 보인다")
}

func TestServerRunDecodesState(t *testing.T) {
	r, err := serverRun(runapi.JobDetail{Job: job(1, runqueue.StatusRunning, true), State: []byte(`{"running":true,"file":"a.scenario"}`)})
	require.NoError(t, err)
	require.NotNil(t, r.State)
	assert.True(t, r.State.Running)

	r, err = serverRun(runapi.JobDetail{Job: job(2, runqueue.StatusQueued, false)})
	require.NoError(t, err)
	assert.Nil(t, r.State, "시작 전 작업은 상태가 없다")
}

func TestCheckHintExplainsUnreachableSocket(t *testing.T) {
	err := checkHint(errors.New("실행 서버 요청 실패: EOF"))
	assert.ErrorContains(t, err, runclient.RemoteSocket)
	assert.ErrorContains(t, err, "docker 그룹")

	ver := fmt.Errorf("%w: 서버 1", runclient.ErrVersion)
	assert.Equal(t, ver, checkHint(ver), "판이 다르다는 오류는 그대로 둔다")
	apiErr := &runclient.APIError{Status: 500, Message: "x"}
	assert.Equal(t, error(apiErr), checkHint(apiErr), "서버가 답한 오류는 그대로 둔다")
}
