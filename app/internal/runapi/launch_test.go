package runapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
)

// fakeLauncher는 받은 Spec을 남기고 err가 있으면 그것을, 없으면 첫 진행을 돌려준다.
type fakeLauncher struct {
	specs []fleet.Spec
	err   error
	busy  bool
}

func (f *fakeLauncher) Busy() bool { return f.busy }

func (f *fakeLauncher) Start(_ context.Context, spec fleet.Spec) (fleet.Progress, error) {
	f.specs = append(f.specs, spec)
	if f.err != nil {
		return fleet.Progress{}, f.err
	}
	return fleet.Progress{Batch: "1218-1-" + spec.Title, Total: spec.Count, Started: 1}, nil
}

func launchSpec() fleet.Spec {
	return fleet.Spec{
		Title: "LoadTest", Count: 3, AgentVersion: "1.4.0", InitialVersion: "1.0.0", CheckInInterval: 30,
		RatePerSecond: 1, MemoryMB: 32, CPUs: 0.1,
		Mix: []fleet.MixEntry{{Model: "K6-A", HWVersion: "h1", Region: "KR", Factory: "f1", Percent: 100}},
	}
}

func TestLaunchFleet(t *testing.T) {
	f := newFixture(t)
	l := &fakeLauncher{}
	f.server.Launcher = l

	res, b := f.do(t, "POST", "/v1/fleet", launchSpec())
	require.Equal(t, http.StatusAccepted, res.StatusCode, string(b))
	var prog fleet.Progress
	require.NoError(t, json.Unmarshal(b, &prog))
	assert.Equal(t, "1218-1-LoadTest", prog.Batch)
	assert.Equal(t, 3, prog.Total)
	require.Len(t, l.specs, 1)
	assert.Equal(t, launchSpec(), l.specs[0])

	bad := launchSpec()
	bad.Title = "load-test"
	res, b = f.do(t, "POST", "/v1/fleet", bad)
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)
	assert.Contains(t, string(b), "제목")
	res, _ = f.do(t, "POST", "/v1/fleet", map[string]any{"title": "A", "unknown": 1})
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)
	assert.Len(t, l.specs, 1, "잘못된 Spec은 io를 건드리지 않는다")
}

func TestLaunchFleetErrors(t *testing.T) {
	f := newFixture(t)
	res, _ := f.do(t, "POST", "/v1/fleet", launchSpec())
	assert.Equal(t, http.StatusServiceUnavailable, res.StatusCode, "띄우기가 없는 서버")

	f.server.Launcher = &fakeLauncher{err: ErrLaunchBusy}
	res, _ = f.do(t, "POST", "/v1/fleet", launchSpec())
	assert.Equal(t, http.StatusConflict, res.StatusCode, "앞 띄우기가 진행 중")

	f.server.Launcher = &fakeLauncher{err: errors.New("이미지·네트워크 준비: pull 실패")}
	res, b := f.do(t, "POST", "/v1/fleet", launchSpec())
	assert.Equal(t, http.StatusBadGateway, res.StatusCode)
	assert.Contains(t, string(b), "pull 실패")
}

// 띄우는 동안에는 작업을 넣거나 일정을 켜지 않는다.
func TestBusyLaunchBlocksJobsAndSchedule(t *testing.T) {
	f := newFixture(t)
	l := &fakeLauncher{busy: true}
	f.server.Launcher = l
	sch := &fakeSchedule{}
	f.server.Schedule = sch

	res, b := f.do(t, "POST", "/v1/jobs", submitReq("kim", "", "", validScenario()))
	assert.Equal(t, http.StatusConflict, res.StatusCode)
	assert.Contains(t, string(b), "차량 띄우기")
	res, _ = f.do(t, "POST", "/v1/schedule/on", ScheduleOnRequest{Standing: true})
	assert.Equal(t, http.StatusConflict, res.StatusCode)
	assert.False(t, sch.st.Standing)

	l.busy = false
	res, _ = f.do(t, "POST", "/v1/schedule/on", ScheduleOnRequest{Standing: true})
	assert.Equal(t, http.StatusOK, res.StatusCode)
	res, _ = f.do(t, "POST", "/v1/jobs", submitReq("kim", "", "", validScenario()))
	assert.Equal(t, http.StatusCreated, res.StatusCode)
}

func TestLaunchFleetRefusedDuringRun(t *testing.T) {
	f := newFixture(t)
	l := &fakeLauncher{}
	f.server.Launcher = l
	sch := &fakeSchedule{}
	sch.st.Standing = true
	f.server.Schedule = sch
	res, b := f.do(t, "POST", "/v1/fleet", launchSpec())
	assert.Equal(t, http.StatusConflict, res.StatusCode)
	assert.Contains(t, string(b), "일정")

	f.server.Schedule = nil
	f.do(t, "POST", "/v1/jobs", submitReq("kim", "", "", validScenario()))
	f.waitStarted(t)
	res, b = f.do(t, "POST", "/v1/fleet", launchSpec())
	assert.Equal(t, http.StatusConflict, res.StatusCode)
	assert.Contains(t, string(b), "작업 1")
	assert.Empty(t, l.specs, "시험 도중에는 띄우지 않는다")
}
