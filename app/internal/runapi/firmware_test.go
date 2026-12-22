package runapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/firmware"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
)

// fakeFirmware는 받은 요청을 남기고 err가 있으면 그것을, 없으면 차종×버전마다 등록 결과를 돌려준다.
type fakeFirmware struct {
	reqs []firmware.Request
	err  error
}

func (f *fakeFirmware) MakeFirmware(_ context.Context, r firmware.Request) ([]runserver.Registration, error) {
	f.reqs = append(f.reqs, r)
	if f.err != nil {
		return nil, f.err
	}
	var out []runserver.Registration
	for _, m := range r.Models {
		for _, v := range r.Versions {
			out = append(out, runserver.Registration{
				Name: firmware.FileName(m, v), Model: m, Version: v, State: runserver.FirmwareRegistered, ArtifactID: int64(len(out) + 1),
			})
		}
	}
	return out, nil
}

func firmwareReq() FirmwareRequest {
	return FirmwareRequest{Models: []string{"K6-A"}, Versions: []string{"1.0.1", "1.0.2"}, SizeMB: 2}
}

func TestMakeFirmware(t *testing.T) {
	f := newFixture(t)
	m := &fakeFirmware{}
	f.server.Firmware = m

	res, b := f.do(t, "POST", "/v1/firmware", firmwareReq())
	require.Equal(t, http.StatusOK, res.StatusCode, string(b))
	var out []runserver.Registration
	require.NoError(t, json.Unmarshal(b, &out))
	assert.Equal(t, []runserver.Registration{
		{Name: "K6-A-1.0.1.bin", Model: "K6-A", Version: "1.0.1", State: runserver.FirmwareRegistered, ArtifactID: 1},
		{Name: "K6-A-1.0.2.bin", Model: "K6-A", Version: "1.0.2", State: runserver.FirmwareRegistered, ArtifactID: 2},
	}, out)
	require.Len(t, m.reqs, 1)
	assert.Equal(t, firmware.Request{Models: []string{"K6-A"}, Versions: []string{"1.0.1", "1.0.2"}, SizeMB: 2}, m.reqs[0])
}

func TestMakeFirmwareRejectsBadRequest(t *testing.T) {
	f := newFixture(t)
	m := &fakeFirmware{}
	f.server.Firmware = m

	bad := firmwareReq()
	bad.Versions = []string{"1.0"}
	res, b := f.do(t, "POST", "/v1/firmware", bad)
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)
	assert.Contains(t, string(b), "1.2.3 형식")

	bad = firmwareReq()
	bad.SizeMB = firmware.MaxSizeMB + 1
	res, _ = f.do(t, "POST", "/v1/firmware", bad)
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)

	res, _ = f.do(t, "POST", "/v1/firmware", map[string]any{"models": []string{"K6-A"}, "versions": []string{"1.0.1"}, "sizeMb": 1, "dir": "/tmp"})
	assert.Equal(t, http.StatusBadRequest, res.StatusCode, "저장 폴더는 요청으로 받지 않는다")
	assert.Empty(t, m.reqs, "잘못된 요청은 서버에 아무것도 만들지 않는다")
}

func TestMakeFirmwareErrors(t *testing.T) {
	f := newFixture(t)
	res, _ := f.do(t, "POST", "/v1/firmware", firmwareReq())
	assert.Equal(t, http.StatusServiceUnavailable, res.StatusCode, "펌웨어 만들기가 없는 서버")

	f.server.Firmware = &fakeFirmware{err: runserver.ErrNoFirmwareCredentials}
	res, _ = f.do(t, "POST", "/v1/firmware", firmwareReq())
	assert.Equal(t, http.StatusServiceUnavailable, res.StatusCode, "자격증명이 없는 서버")

	f.server.Firmware = &fakeFirmware{err: fmt.Errorf("%w(RUN)", runserver.ErrRoundPending)}
	res, b := f.do(t, "POST", "/v1/firmware", firmwareReq())
	assert.Equal(t, http.StatusConflict, res.StatusCode, "앞 회차 정리 대기")
	assert.Contains(t, string(b), "RUN")

	f.server.Firmware = &fakeFirmware{err: runserver.ErrFirmwareBusy}
	res, _ = f.do(t, "POST", "/v1/firmware", firmwareReq())
	assert.Equal(t, http.StatusConflict, res.StatusCode, "앞 만들기가 도는 중")

	f.server.Firmware = &fakeFirmware{err: errors.New("펌웨어 만들기·서명: Vault 응답 없음")}
	res, b = f.do(t, "POST", "/v1/firmware", firmwareReq())
	assert.Equal(t, http.StatusBadGateway, res.StatusCode)
	assert.Contains(t, string(b), "Vault 응답 없음")
}

// 자동 회차가 돌고 있으면 만들지 않는다. 자동 회차가 아닌 작업은 막지 않는다.
func TestMakeFirmwareRefusedWhileAutoRoundRuns(t *testing.T) {
	f := newFixture(t)
	m := &fakeFirmware{}
	f.server.Firmware = m

	res, b := f.do(t, "POST", "/v1/jobs", submitReq("kim", "", "", validScenario()))
	require.Equal(t, http.StatusCreated, res.StatusCode, string(b))
	f.waitStarted(t)
	res, b = f.do(t, "POST", "/v1/firmware", firmwareReq())
	require.Equal(t, http.StatusOK, res.StatusCode, string(b))
	f.exec.release <- struct{}{}

	auto := submitReq("kim", "", "", validScenario())
	auto.Auto = &runserver.AutoRound{SizeMB: 1}
	res, b = f.do(t, "POST", "/v1/jobs", auto)
	require.Equal(t, http.StatusCreated, res.StatusCode, string(b))
	id := f.waitStarted(t)
	res, b = f.do(t, "POST", "/v1/firmware", firmwareReq())
	assert.Equal(t, http.StatusConflict, res.StatusCode)
	assert.Contains(t, string(b), fmt.Sprintf("작업 %d", id))
	assert.Len(t, m.reqs, 1)
}
