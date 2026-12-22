package runclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/firmware"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runapi"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// holdExec는 시작한 작업에 실행 상태를 남기고 취소될 때까지 붙잡는다.
type holdExec struct{ started chan int64 }

func (h *holdExec) Execute(ctx context.Context, run *runqueue.Run) error {
	_ = run.SaveState(scenario.State{Running: true, File: "a.scenario"})
	h.started <- run.Job.ID
	<-ctx.Done()
	return nil
}

type fakeControl struct {
	mu    sync.Mutex
	calls []string
}

func (c *fakeControl) add(s string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, s)
	return nil
}

func (c *fakeControl) Pause(context.Context) error  { return c.add("pause") }
func (c *fakeControl) Resume(context.Context) error { return c.add("resume") }
func (c *fakeControl) StartNext(_ context.Context, force bool) error {
	if force {
		return c.add("next-force")
	}
	return c.add("next")
}

type fakeFleet struct{}

func (fakeFleet) Status(context.Context) (fleet.Snapshot, error) {
	return fleet.Snapshot{Vehicles: []fleet.VehicleStatus{{ID: "v1"}}}, nil
}

func (f fakeFleet) StatusParts(ctx context.Context, _ []string) (fleet.Snapshot, error) {
	return f.Status(ctx)
}

type fakeRunner struct{}

func (fakeRunner) Run(context.Context, string) (string, error)        { return "ok 'v1'\n", nil }
func (fakeRunner) Stream(context.Context, string, func(string)) error { return nil }

// newServer는 실제 runapi 처리기를 띄운 실행 서버와 그 클라이언트다.
func newServer(t *testing.T) (*Client, *holdExec, *fakeControl) {
	h := &holdExec{started: make(chan int64, 10)}
	q, err := runqueue.Open(t.TempDir(), h)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { q.Run(ctx); close(done) }()
	ctl := &fakeControl{}
	api := &runapi.Server{Queue: q, Control: ctl, Fleet: fakeFleet{}, Faults: faults.Injector{Runner: fakeRunner{}, Netshoot: "netshoot"}, Version: "v1.2.3"}
	srv := httptest.NewServer(api.Handler())
	t.Cleanup(func() { srv.Close(); cancel(); <-done })
	return &Client{BaseURL: srv.URL}, h, ctl
}

func submitReq(owner string) runapi.SubmitRequest {
	s := scenario.New()
	s.Title = "단계 배포"
	s.Models = []scenario.ModelTarget{{Model: "K6-A"}}
	return runapi.SubmitRequest{Owner: owner, ScenarioJob: runserver.ScenarioJob{File: "a.scenario", Scenario: s}}
}

func waitStarted(t *testing.T, h *holdExec) int64 {
	t.Helper()
	select {
	case id := <-h.started:
		return id
	case <-time.After(5 * time.Second):
		t.Fatal("작업이 시작되지 않음")
		return 0
	}
}

func TestCheck(t *testing.T) {
	c, _, _ := newServer(t)
	h, err := c.Check(context.Background())
	require.NoError(t, err)
	assert.Equal(t, runapi.Health{Version: "v1.2.3", API: runapi.APIVersion}, h)
}

func TestCheckRejectsOtherAPIVersion(t *testing.T) {
	// API 판 필드가 생기기 전 서버는 version만 준다.
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"v0.9"}`))
	}))
	defer old.Close()
	_, err := (&Client{BaseURL: old.URL}).Check(context.Background())
	assert.ErrorIs(t, err, ErrVersion)
}

func TestSubmitAndReadState(t *testing.T) {
	c, h, _ := newServer(t)
	ctx := context.Background()
	j, err := c.Submit(ctx, submitReq("kim@mac"))
	require.NoError(t, err)
	assert.Equal(t, "kim@mac", j.Owner, "누가 시작했는지 남는다")
	assert.Equal(t, "단계 배포", j.Title)
	require.Equal(t, j.ID, waitStarted(t, h))

	jobs, err := c.Jobs(ctx)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	assert.Equal(t, runqueue.StatusRunning, jobs[0].Status)

	d, err := c.Job(ctx, j.ID)
	require.NoError(t, err)
	var st scenario.State
	require.NoError(t, json.Unmarshal(d.State, &st))
	assert.True(t, st.Running)
	assert.Equal(t, "a.scenario", st.File)
}

func TestControlRunningJob(t *testing.T) {
	c, h, ctl := newServer(t)
	ctx := context.Background()
	j, err := c.Submit(ctx, submitReq("kim@mac"))
	require.NoError(t, err)
	waitStarted(t, h)
	queued, err := c.Submit(ctx, submitReq("lee@win"))
	require.NoError(t, err)

	require.NoError(t, c.Pause(ctx, j.ID))
	require.NoError(t, c.Resume(ctx, j.ID))
	require.NoError(t, c.StartNext(ctx, j.ID, false))
	require.NoError(t, c.StartNext(ctx, j.ID, true))
	assert.Equal(t, []string{"pause", "resume", "next", "next-force"}, ctl.calls)

	err = c.Pause(ctx, queued.ID)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr, "돌고 있지 않은 작업은 서버가 거절한다")
	assert.Equal(t, http.StatusConflict, apiErr.Status)
	assert.Contains(t, apiErr.Error(), "돌고 있지 않습니다", "서버가 준 설명을 그대로 보인다")

	canceled, err := c.Cancel(ctx, queued.ID)
	require.NoError(t, err)
	assert.Equal(t, runqueue.StatusCanceled, canceled.Status)
}

func TestJobNotFound(t *testing.T) {
	c, _, _ := newServer(t)
	_, err := c.Job(context.Background(), 99)
	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, http.StatusNotFound, apiErr.Status)
}

func TestFault(t *testing.T) {
	c, _, _ := newServer(t)
	r, err := c.Fault(context.Background(), runapi.FaultRequest{Action: runapi.FaultNetem, IDs: []string{"v1"}, Netem: faults.Netem{DelayMS: 100}})
	require.NoError(t, err)
	assert.Equal(t, runapi.FaultResult{OK: 1}, r)
}

// echoLauncher는 받은 Spec으로 묶음 이름을 지어 첫 진행처럼 돌려준다.
type echoLauncher struct{}

func (echoLauncher) Busy() bool { return false }

func (echoLauncher) Start(_ context.Context, spec fleet.Spec) (fleet.Progress, error) {
	return fleet.Progress{Batch: "1218-1-" + spec.Title, Total: spec.Count, Started: 1}, nil
}

func TestLaunchFleet(t *testing.T) {
	q, err := runqueue.Open(t.TempDir(), &holdExec{started: make(chan int64, 1)})
	require.NoError(t, err)
	srv := httptest.NewServer((&runapi.Server{Queue: q, Launcher: echoLauncher{}}).Handler())
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}
	spec := fleet.Spec{
		Title: "LoadTest", Count: 3, AgentVersion: "1.4.0", InitialVersion: "1.0.0", CheckInInterval: 30,
		RatePerSecond: 1, MemoryMB: 32, CPUs: 0.1,
		Mix: []fleet.MixEntry{{Model: "K6-A", HWVersion: "h1", Region: "KR", Factory: "f1", Percent: 100}},
	}

	p, err := c.LaunchFleet(context.Background(), spec)
	require.NoError(t, err)
	assert.Equal(t, fleet.Progress{Batch: "1218-1-LoadTest", Total: 3, Started: 1}, p)

	spec.Count = 0
	_, err = c.LaunchFleet(context.Background(), spec)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.Status)
	assert.Contains(t, apiErr.Error(), "대수", "Spec을 받지 않은 이유를 그대로 보인다")
}

// echoFirmware는 받은 차종×버전을 등록한 것처럼 돌려주는 runapi.FirmwareMaker다.
type echoFirmware struct{}

func (echoFirmware) MakeFirmware(_ context.Context, r firmware.Request) ([]runserver.Registration, error) {
	var out []runserver.Registration
	for _, m := range r.Models {
		for _, v := range r.Versions {
			out = append(out, runserver.Registration{Name: firmware.FileName(m, v), Model: m, Version: v, State: runserver.FirmwareRegistered, ArtifactID: int64(len(out) + 1)})
		}
	}
	return out, nil
}

func TestMakeFirmware(t *testing.T) {
	q, err := runqueue.Open(t.TempDir(), &holdExec{started: make(chan int64, 1)})
	require.NoError(t, err)
	srv := httptest.NewServer((&runapi.Server{Queue: q, Firmware: echoFirmware{}}).Handler())
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}
	req := runapi.FirmwareRequest{Models: []string{"K6-A"}, Versions: []string{"1.0.1", "1.0.2"}, SizeMB: 2}

	out, err := c.MakeFirmware(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, []runserver.Registration{
		{Name: "K6-A-1.0.1.bin", Model: "K6-A", Version: "1.0.1", State: runserver.FirmwareRegistered, ArtifactID: 1},
		{Name: "K6-A-1.0.2.bin", Model: "K6-A", Version: "1.0.2", State: runserver.FirmwareRegistered, ArtifactID: 2},
	}, out)

	req.SizeMB = 0
	_, err = c.MakeFirmware(context.Background(), req)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.Status)
	assert.Contains(t, apiErr.Error(), "크기", "요청을 받지 않은 이유를 그대로 보인다")
}

func TestUnreachableServer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := (&Client{BaseURL: url}).Health(context.Background())
	assert.ErrorContains(t, err, "실행 서버 요청 실패")
}
