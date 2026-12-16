package runserver

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// roundJobFleet은 jobFleet에 차량 되돌리기를 더한다. 되돌리면 시작 버전(1.0.0)이 된다.
type roundJobFleet struct {
	*jobFleet
	log *roundLog
}

func (f roundJobFleet) ResetState(_ context.Context, ids []string, _ func(int, int)) (fleet.StateResetResult, error) {
	f.log.add("reset " + joinIDs(ids))
	f.setVersion("1.0.0")
	return fleet.StateResetResult{Reset: len(ids)}, nil
}

func TestAutoRoundJobSignsRunsAndCleansUp(t *testing.T) {
	rs, log, o := newRounds(t)
	f := roundJobFleet{jobFleet: &jobFleet{version: "1.0.0"}, log: log}
	rs.Fleet = f
	e := &ScenarioExecutor{
		Deps: ScenarioDeps{OTA: o, Snapshot: f.Status}, Reports: &Reporter{Fleet: f, Stats: o},
		Every: 10 * time.Millisecond, Rounds: rs,
	}
	q, err := runqueue.Open(t.TempDir(), e)
	require.NoError(t, err)
	stop := runQueue(q)
	defer stop()

	s := oneModelScenario()
	s.StartDelayMinutes = 0
	payload, err := json.Marshal(ScenarioJob{File: "a.scenario", Scenario: s, Auto: &AutoRound{SizeMB: 1}})
	require.NoError(t, err)
	j, err := q.Submit("a", "kim", payload)
	require.NoError(t, err)
	runID := RunID(j)

	campaign := "campaign P1-K6-A-1.0.1-" + runID
	require.Eventually(t, func() bool { return slices.Contains(log.snapshot(), campaign) }, 5*time.Second, 10*time.Millisecond)
	f.setVersion("1.0.1") // 차량이 서명 검증을 통과해 설치했다

	waitJob(t, q, j.ID, runqueue.StatusDone)
	assert.Equal(t, []string{
		"register K6-A 1.0.1", campaign,
		"reset v1", "delete-campaign 10", "edge-mark", "delete-artifact 1",
		"edge-confirm 7 /firmware/K6-A/1.0.1/firmware.bin",
	}, log.snapshot())
	_, err = q.File(j.ID, ReportFile)
	assert.NoError(t, err, "보고서는 정리 순서 안에서 남긴다")
	text, err := q.Log(j.ID)
	require.NoError(t, err)
	assert.Contains(t, string(text), "정리 9/9 Edge 캐시 확인")
	assert.Contains(t, string(text), "정리 4/9 유실 집계")
	_, err = q.File(j.ID, VerdictFile)
	assert.NoError(t, err, "판정 보고서도 캠페인을 지우기 전에 남긴다")

	// 정리가 끝났으니 다음 회차가 다시 기준 버전에서 같은 버전으로 시작한다.
	j2, err := q.Submit("b", "kim", payload)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return slices.Contains(log.snapshot(), "campaign P1-K6-A-1.0.1-"+RunID(j2))
	}, 5*time.Second, 10*time.Millisecond)
}

func TestLossCounted(t *testing.T) {
	counted := runreport.Report{Verdict: runreport.Judge(runreport.Criteria{}, runreport.Measurements{runreport.MetricLost: {V: 0}})}
	assert.NoError(t, lossCounted(counted, []int64{10}))

	failed := runreport.Report{Verdict: runreport.Judge(runreport.Criteria{}, runreport.Measurements{runreport.MetricLost: {Err: "캠페인 1개의 통계를 읽지 못함"}})}
	assert.ErrorContains(t, lossCounted(failed, []int64{10}), "통계를 읽지 못함")
	assert.NoError(t, lossCounted(failed, nil), "등록한 캠페인이 없으면 셀 것이 없다")
	assert.Error(t, lossCounted(runreport.Report{}, []int64{10}), "보고서를 못 만들었으면 지우지 않는다")
}
