package schedule

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/plan"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/recovery"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
)

// nginxLongRequest는 testdata 안전 한도(durationSec 300, maxTargets 1) 안의 목록 추가 요청이다.
const nginxLongRequest = `{
  "id": "fault-rp-cdn-nginx-long",
  "kind": "fault",
  "reason": "60초 멈춤은 바로 넘어갔다. 길게 멈추면 Sub가 버티는지 본다",
  "fault": {
    "part": "infra.service-stop",
    "targets": ["rp-cdn-1:nginx", "rp-cdn-2:nginx"],
    "maxTargets": 1,
    "values": {"durationSec": {"min": 120, "max": 300}},
    "at": {"from": "progress", "min": 20, "max": 60},
    "recovery": "recovery.service-start"
  }
}`

func TestStandingAnalysisNotifiesSummaryAndTakesCatalogRequests(t *testing.T) {
	r := newRig(t)
	reqDir := r.s.Config.Standing.CatalogRequestDir
	r.analyst.onAnalyze = func() {
		require.NoError(t, os.MkdirAll(reqDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(reqDir, "a-nginx.json"), []byte(nginxLongRequest), 0o644))
		// 하루 상한(1개)에 걸린다
		second := strings.Replace(nginxLongRequest, "fault-rp-cdn-nginx-long", "fault-rp-cdn-nginx-longer", 1)
		require.NoError(t, os.WriteFile(filepath.Join(reqDir, "b-nginx.json"), []byte(second), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(reqDir, "c-broken.json"), []byte(`{"id": "x", "status": "검증됨"}`), 0o644))
		r.writePlan(t, "next.json", canaryPlan)
	}
	r.writePlan(t, "canary.json", canaryPlan)
	require.NoError(t, r.s.Enable(false, true))
	r.step()
	r.s.update(func(st *State) { st.Current.RecoveryStatus = recovery.StatusRecovered })
	r.q.finish(1, runqueue.StatusDone)
	r.step()

	require.Len(t, r.analyst.finished, 1)
	assert.Equal(t, Finished{RunID: "20261216T0730Z-job1", JobID: 1,
		Combo: plan.Combo{Scenario: "scenario-canary-phased", Fault: "fault-nginx-stop"}, Recovery: recovery.StatusRecovered}, r.analyst.finished[0])
	all := strings.Join(r.sent, "\n")
	assert.Contains(t, all, "[일정] 분석: 20261216T0730Z-job1")
	assert.Contains(t, all, "상시 시험 목록 추가: fault-rp-cdn-nginx-long")
	assert.Contains(t, all, "상시 시험 목록 추가 거부: fault-rp-cdn-nginx-longer")
	assert.Contains(t, all, "오늘 추가 상한")
	assert.Contains(t, all, "상시 시험 목록 추가 거부: c-broken.json")

	cat, err := catalog.Load(r.s.CatalogPath)
	require.NoError(t, err)
	it, ok := cat.Find("fault-rp-cdn-nginx-long")
	require.True(t, ok, "통과한 요청은 목록 파일에 남는다")
	assert.Equal(t, catalog.StatusNew, it.Status)
	assert.Equal(t, catalog.AuthorClaude, it.Author)
	assert.FileExists(t, filepath.Join(reqDir, doneDir, "a-nginx.json"))
	assert.FileExists(t, filepath.Join(reqDir, rejectedDir, "b-nginx.json"))
	assert.FileExists(t, filepath.Join(reqDir, rejectedDir, "c-broken.json"))

	// Claude가 쓴 다음 계획으로 이어 간다.
	r.step()
	assert.Len(t, r.q.Jobs(), 2)
	assert.Empty(t, r.s.Status().Held)
}

func TestCatalogRequestRejectsFleetMissingFromLayout(t *testing.T) {
	r := newRig(t)
	reqDir := r.s.Config.Standing.CatalogRequestDir
	r.s.Config.Limits.Values = map[string]float64{catalog.ParamVehicles: 2000}
	require.NoError(t, os.MkdirAll(reqDir, 0o755))
	req := `{"id": "fleet-small", "kind": "fleet", "reason": "작게",
	  "fleet": {"models": [{"model": "PORTER", "count": 10}]}}`
	require.NoError(t, os.WriteFile(filepath.Join(reqDir, "a-fleet.json"), []byte(req), 0o644))

	r.s.takeCatalogRequests(t.Context())

	_, ok := r.s.Catalog.Find("fleet-small")
	assert.False(t, ok, "구성에 없는 차량 묶음은 목록에 넣지 않는다(다시 뜰 때 구성 검사에 걸림)")
	assert.Contains(t, strings.Join(r.sent, "\n"), "차량 묶음 구성과 맞지 않습니다")
	assert.FileExists(t, filepath.Join(reqDir, rejectedDir, "a-fleet.json"))
	assert.Empty(t, r.s.Layout.Validate(r.s.Catalog))
}

func TestStandingAnalysisFailureLeavesCatalogRequests(t *testing.T) {
	r := newRig(t)
	reqDir := r.s.Config.Standing.CatalogRequestDir
	require.NoError(t, os.MkdirAll(reqDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(reqDir, "a.json"), []byte(nginxLongRequest), 0o644))
	r.analyst.err = errors.New("허용 밖 도구 사용: Bash \"kubectl delete pod x\"")
	r.writePlan(t, "canary.json", canaryPlan)
	require.NoError(t, r.s.Enable(false, true))
	r.step()
	r.q.finish(1, runqueue.StatusDone)
	r.step()

	assert.Contains(t, r.s.Status().Held, "허용 밖 도구 사용")
	assert.Contains(t, r.last(), "상시 시험을 멈췄습니다")
	assert.FileExists(t, filepath.Join(reqDir, "a.json"), "분석이 실패하면 요청을 반영하지 않는다")
}
