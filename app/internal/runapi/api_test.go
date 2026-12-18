package runapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/analysis"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/panelshot"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// holdExec는 시작한 작업을 남기고 release가 올 때까지 붙잡는다.
type holdExec struct {
	started chan int64
	release chan struct{}
}

func (h *holdExec) Execute(ctx context.Context, run *runqueue.Run) error {
	_ = run.SaveState(scenario.State{Running: true, Scenario: scenario.Scenario{Title: run.Job.Title}})
	h.started <- run.Job.ID
	select {
	case <-h.release:
		for name, data := range map[string]string{analysis.RecordFile: "# 기록지", "첨부/a.png": "png", panelshot.Index: "# 사진"} {
			if err := run.WriteFile(name, []byte(data)); err != nil {
				return err
			}
		}
		return run.WriteFile(runserver.ReportFile, []byte("# 결과"))
	case <-ctx.Done():
		return nil
	}
}

type fakeControl struct{ calls []string }

func (c *fakeControl) Pause(context.Context) error  { c.calls = append(c.calls, "pause"); return nil }
func (c *fakeControl) Resume(context.Context) error { c.calls = append(c.calls, "resume"); return nil }
func (c *fakeControl) StartNext(_ context.Context, force bool) error {
	if force {
		c.calls = append(c.calls, "next-force")
	} else {
		c.calls = append(c.calls, "next")
	}
	return nil
}

// fakeReports는 끝난 작업이면 판정 보고서를 다시 만든 것처럼 verdict.md를 쓴다.
type fakeReports struct{}

func (fakeReports) Rebuild(_ context.Context, q *runqueue.Queue, id int64) (runreport.Report, error) {
	j, err := q.Job(id)
	if err != nil {
		return runreport.Report{}, err
	}
	if !j.Finished() {
		return runreport.Report{}, runserver.ErrJobNotFinished
	}
	rep := runreport.Report{RunID: id, Verdict: runreport.Verdict{Outcome: runreport.Hold}}
	return rep, q.WriteFile(id, runserver.VerdictFile, []byte("# 다시 만든 판정"))
}

type fakeFleet struct{}

func (fakeFleet) Status(context.Context) (fleet.Snapshot, error) {
	return fleet.Snapshot{Vehicles: []fleet.VehicleStatus{{ID: "v1"}, {ID: "v2"}}}, nil
}

func (f fakeFleet) StatusParts(ctx context.Context, _ []string) (fleet.Snapshot, error) {
	return f.Status(ctx)
}

// fakeRunner는 받은 스크립트를 남기고, 차량마다 ok로 답한다.
type fakeRunner struct{ scripts []string }

func (f *fakeRunner) Run(_ context.Context, script string) (string, error) {
	f.scripts = append(f.scripts, script)
	return "ok 'v1'\nok 'v2'\n", nil
}

func (f *fakeRunner) Stream(context.Context, string, func(string)) error { return nil }

type fixture struct {
	srv     *httptest.Server
	exec    *holdExec
	queue   *runqueue.Queue
	control *fakeControl
	runner  *fakeRunner
	server  *Server
}

func newFixture(t *testing.T) *fixture {
	h := &holdExec{started: make(chan int64, 10), release: make(chan struct{}, 10)}
	q, err := runqueue.Open(t.TempDir(), h)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { q.Run(ctx); close(done) }()
	c, r := &fakeControl{}, &fakeRunner{}
	s := &Server{Queue: q, Control: c, Reports: fakeReports{}, Fleet: fakeFleet{}, Faults: faults.Injector{Runner: r, Netshoot: "netshoot"}, Version: "1.2.3"}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); cancel(); <-done })
	return &fixture{srv: srv, exec: h, queue: q, control: c, runner: r, server: s}
}

func (f *fixture) do(t *testing.T, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(t, err)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, f.srv.URL+path, rd)
	require.NoError(t, err)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return res, b
}

func submitReq(owner, title, file string, s scenario.Scenario) SubmitRequest {
	return SubmitRequest{Owner: owner, Title: title, ScenarioJob: runserver.ScenarioJob{File: file, Scenario: s}}
}

func validScenario() scenario.Scenario {
	s := scenario.New()
	s.Title = "단계 배포"
	s.Models = []scenario.ModelTarget{{Model: "K6-A"}}
	return s
}

func (f *fixture) waitStarted(t *testing.T) int64 {
	t.Helper()
	select {
	case id := <-f.exec.started:
		return id
	case <-time.After(5 * time.Second):
		t.Fatal("작업이 시작되지 않음")
		return 0
	}
}

func TestSubmitValidates(t *testing.T) {
	f := newFixture(t)
	res, b := f.do(t, "POST", "/v1/jobs", submitReq("", "", "", validScenario()))
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)
	assert.Contains(t, string(b), "owner")

	bad := validScenario()
	bad.Models = nil
	res, b = f.do(t, "POST", "/v1/jobs", submitReq("kim", "", "", bad))
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)
	assert.Contains(t, string(b), "시나리오 확인 필요")

	res, _ = f.do(t, "POST", "/v1/jobs", map[string]any{"owner": "kim", "unknown": 1})
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)
}

func TestJobLifecycle(t *testing.T) {
	f := newFixture(t)
	res, b := f.do(t, "POST", "/v1/jobs", submitReq("kim", "", "a.scenario", validScenario()))
	require.Equal(t, http.StatusCreated, res.StatusCode, string(b))
	var a runqueue.Job
	require.NoError(t, json.Unmarshal(b, &a))
	assert.Equal(t, "단계 배포", a.Title)
	assert.Equal(t, "kim", a.Owner)
	var payload runserver.ScenarioJob
	require.NoError(t, json.Unmarshal(a.Payload, &payload))
	assert.Equal(t, "a.scenario", payload.File)
	assert.Equal(t, a.ID, f.waitStarted(t))

	// 돌고 있는 동안 넣은 두 번째 작업은 기다린다.
	res, b = f.do(t, "POST", "/v1/jobs", submitReq("lee", "두 번째", "", validScenario()))
	require.Equal(t, http.StatusCreated, res.StatusCode)
	var second runqueue.Job
	require.NoError(t, json.Unmarshal(b, &second))

	res, b = f.do(t, "GET", "/v1/jobs", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	var jobs []runqueue.Job
	require.NoError(t, json.Unmarshal(b, &jobs))
	require.Len(t, jobs, 2)
	assert.Equal(t, runqueue.StatusRunning, jobs[0].Status)
	assert.Equal(t, runqueue.StatusQueued, jobs[1].Status)

	res, b = f.do(t, "GET", "/v1/jobs/1", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	var d JobDetail
	require.NoError(t, json.Unmarshal(b, &d))
	var st scenario.State
	require.NoError(t, json.Unmarshal(d.State, &st))
	assert.True(t, st.Running)

	res, _ = f.do(t, "GET", "/v1/jobs/1/report", nil)
	assert.Equal(t, http.StatusNotFound, res.StatusCode, "끝나기 전에는 보고서가 없다")

	f.exec.release <- struct{}{}
	assert.Equal(t, second.ID, f.waitStarted(t), "앞 작업이 끝나면 다음 작업이 시작한다")

	res, b = f.do(t, "GET", "/v1/jobs/1/report", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, "# 결과", string(b))
	assert.True(t, strings.HasPrefix(res.Header.Get("Content-Type"), "text/markdown"))

	res, b = f.do(t, "GET", "/v1/jobs/1/record", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, "# 기록지", string(b))
	res, b = f.do(t, "GET", "/v1/jobs/1/attachments/a.png", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, "png", string(b))
	assert.Equal(t, "image/png", res.Header.Get("Content-Type"))
	res, b = f.do(t, "GET", "/v1/jobs/1/attachments/shots.md", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, "# 사진", string(b))
	res, _ = f.do(t, "GET", "/v1/jobs/1/attachments/..%2Fjob.json", nil)
	assert.NotEqual(t, http.StatusOK, res.StatusCode, "첨부 폴더 밖은 읽지 않는다")

	res, b = f.do(t, "GET", "/v1/jobs/1/log", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Contains(t, string(b), "큐에 넣음")
	assert.Contains(t, string(b), "끝 · done")

	res, _ = f.do(t, "POST", "/v1/jobs/2/report", nil)
	assert.Equal(t, http.StatusConflict, res.StatusCode, "돌고 있는 작업은 보고서를 다시 만들지 않는다")
	res, _ = f.do(t, "POST", "/v1/jobs/99/report", nil)
	assert.Equal(t, http.StatusNotFound, res.StatusCode)
	res, b = f.do(t, "POST", "/v1/jobs/1/report", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	var rep runreport.Report
	require.NoError(t, json.Unmarshal(b, &rep))
	assert.Equal(t, runreport.Hold, rep.Verdict.Outcome)
	res, b = f.do(t, "GET", "/v1/jobs/1/verdict", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, "# 다시 만든 판정", string(b))
	res, _ = f.do(t, "GET", "/v1/jobs/1/range", nil)
	assert.Equal(t, http.StatusNotFound, res.StatusCode)

	res, _ = f.do(t, "POST", "/v1/jobs/1/cancel", nil)
	assert.Equal(t, http.StatusConflict, res.StatusCode, "끝난 작업은 취소할 수 없다")
	res, _ = f.do(t, "GET", "/v1/jobs/99", nil)
	assert.Equal(t, http.StatusNotFound, res.StatusCode)
	res, _ = f.do(t, "GET", "/v1/jobs/x", nil)
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)

	res, _ = f.do(t, "POST", "/v1/jobs/2/cancel", nil)
	assert.Equal(t, http.StatusAccepted, res.StatusCode)
	require.Eventually(t, func() bool {
		j, _ := f.queue.Job(second.ID)
		return j.Status == runqueue.StatusCanceled
	}, 5*time.Second, 10*time.Millisecond)
}

func TestControlOnlyRunningJob(t *testing.T) {
	f := newFixture(t)
	res, _ := f.do(t, "POST", "/v1/jobs/1/pause", nil)
	assert.Equal(t, http.StatusConflict, res.StatusCode)

	f.do(t, "POST", "/v1/jobs", submitReq("kim", "", "", validScenario()))
	f.do(t, "POST", "/v1/jobs", submitReq("kim", "", "", validScenario()))
	f.waitStarted(t)
	res, _ = f.do(t, "POST", "/v1/jobs/2/pause", nil)
	assert.Equal(t, http.StatusConflict, res.StatusCode, "기다리는 작업은 다룰 수 없다")

	for _, p := range []string{"pause", "resume", "next", "next?force=true"} {
		res, _ = f.do(t, "POST", "/v1/jobs/1/"+p, nil)
		assert.Equal(t, http.StatusNoContent, res.StatusCode, p)
	}
	assert.Equal(t, []string{"pause", "resume", "next", "next-force"}, f.control.calls)
}

func TestFleetAndHealth(t *testing.T) {
	f := newFixture(t)
	res, b := f.do(t, "GET", "/v1/health", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.JSONEq(t, `{"version":"1.2.3","api":2}`, string(b))

	res, b = f.do(t, "GET", "/v1/fleet", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	var snap fleet.Snapshot
	require.NoError(t, json.Unmarshal(b, &snap))
	assert.Len(t, snap.Vehicles, 2)
}

func TestInjectFault(t *testing.T) {
	f := newFixture(t)
	res, b := f.do(t, "POST", "/v1/faults", FaultRequest{Action: FaultNetem, IDs: []string{"v1", "v2"}, Netem: faults.Netem{DelayMS: 200}, ClearAfterSec: 60})
	require.Equal(t, http.StatusOK, res.StatusCode, string(b))
	assert.JSONEq(t, `{"ok":2,"failed":0}`, string(b))
	require.Len(t, f.runner.scripts, 1)
	assert.Contains(t, f.runner.scripts[0], "netem delay 200ms")
	assert.Contains(t, f.runner.scripts[0], "sleep 60", "정한 시간 뒤 풀기를 io에 맡긴다")

	res, _ = f.do(t, "POST", "/v1/faults", FaultRequest{Action: FaultClearNetem, IDs: []string{"v1"}})
	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Contains(t, f.runner.scripts[1], "tc qdisc del")

	res, _ = f.do(t, "POST", "/v1/faults", FaultRequest{Action: "kill", IDs: []string{"v1"}})
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)
	res, _ = f.do(t, "POST", "/v1/faults", FaultRequest{Action: FaultNetem})
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)
	res, _ = f.do(t, "POST", "/v1/faults", FaultRequest{Action: FaultNetem, IDs: []string{"v1"}})
	assert.Equal(t, http.StatusBadRequest, res.StatusCode, "netem 값이 모두 0이면 거절한다")
	res, _ = f.do(t, "POST", "/v1/faults", FaultRequest{Action: FaultClearNetem, IDs: []string{"v1", "other-container"}})
	assert.Equal(t, http.StatusBadRequest, res.StatusCode, "io 차량 현황에 없는 컨테이너는 거절한다")
	assert.Len(t, f.runner.scripts, 2, "거절한 요청은 io에서 실행하지 않는다")
}
