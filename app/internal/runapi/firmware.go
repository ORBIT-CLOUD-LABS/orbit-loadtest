package runapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/firmware"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
)

// FirmwareTimeout은 펌웨어 만들기 요청에 쓰는 시간이다. 차종×버전마다 파일을 만들어 서명하고 올리므로
// 다른 요청보다 길게 둔다. 이 안에 끝나지 않는 조합은 남은 파일이 실패로 돌아온다.
const FirmwareTimeout = 10 * time.Minute

// FirmwareMaker는 실행 서버의 자격증명(Vault AppRole, OTA 관리자 토큰)으로 펌웨어를 만들어 서명·등록하고
// 파일마다 결과를 돌려준다. *runserver.Rounds가 채운다.
//
// 자격증명이 없으면 runserver.ErrNoFirmwareCredentials, 앞 자동 회차 정리가 끝나지 않았으면
// runserver.ErrRoundPending, 앞 만들기가 돌고 있으면 runserver.ErrFirmwareBusy다. 한 파일의 등록 실패는
// 오류가 아니라 결과(failed)에 담긴다.
type FirmwareMaker interface {
	MakeFirmware(ctx context.Context, r firmware.Request) ([]runserver.Registration, error)
}

// FirmwareRequest는 펌웨어 만들기 요청이다. 차종×버전의 모든 짝을 SizeMB 크기로 만든다.
type FirmwareRequest struct {
	Models   []string `json:"models"`
	Versions []string `json:"versions"`
	SizeMB   int      `json:"sizeMb"`
}

// errNoFirmware는 펌웨어 만들기 없이 뜬 서버(시험 등)다.
var errNoFirmware = errors.New("이 실행 서버에는 펌웨어 만들기가 없습니다")

// makeFirmware는 본문의 차종×버전 펌웨어를 만들어 서명·등록하고, 파일마다 결과(registered, skipped,
// failed)를 200으로 돌려준다. 자동 회차는 시작할 때 같은 차종·버전이 서버에 있으면 시작하지 않고 끝날 때
// 자기 펌웨어를 지우므로, 자동 회차가 돌거나 정리가 끝나지 않은 동안에는 409로 거절한다.
func (s *Server) makeFirmware(w http.ResponseWriter, r *http.Request) {
	if s.Firmware == nil {
		writeError(w, http.StatusServiceUnavailable, errNoFirmware)
		return
	}
	var req FirmwareRequest
	if !readJSON(w, r, &req) {
		return
	}
	fr := firmware.Request{Models: req.Models, Versions: req.Versions, SizeMB: req.SizeMB}
	if err := runserver.CheckFirmwareRequest(fr); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if j, ok := s.runningAutoRound(); ok {
		writeError(w, http.StatusConflict, fmt.Errorf("자동 회차(작업 %d)가 돌고 있어 펌웨어를 만들지 않습니다", j.ID))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), FirmwareTimeout)
	defer cancel()
	out, err := s.Firmware.MakeFirmware(ctx, fr)
	logFirmware(fr, out, err)
	switch {
	case errors.Is(err, runserver.ErrNoFirmwareCredentials):
		writeError(w, http.StatusServiceUnavailable, err)
	case errors.Is(err, runserver.ErrRoundPending), errors.Is(err, runserver.ErrFirmwareBusy):
		writeError(w, http.StatusConflict, err)
	case err != nil:
		writeError(w, http.StatusBadGateway, err)
	default:
		writeJSON(w, http.StatusOK, out)
	}
}

// logFirmware는 만들기 결과를 서버 로그에 남긴다. 이 API로 등록한 펌웨어는 서버가 지우지 않으므로,
// 요청이 도중에 끊겨 응답을 받지 못해도 무엇이 서버에 남았는지 로그로 찾을 수 있어야 한다.
func logFirmware(r firmware.Request, out []runserver.Registration, err error) {
	if err != nil {
		slog.Error("펌웨어 만들기 실패", "models", r.Models, "versions", r.Versions, "size_mb", r.SizeMB, "err", err)
		return
	}
	var registered, skipped, failed []string
	for _, x := range out {
		switch x.State {
		case runserver.FirmwareRegistered:
			registered = append(registered, fmt.Sprintf("%s(#%d)", x.Name, x.ArtifactID))
		case runserver.FirmwareSkipped:
			skipped = append(skipped, x.Name)
		default:
			failed = append(failed, x.Name+": "+x.Error)
		}
	}
	slog.Info("펌웨어 만들기 끝", "size_mb", r.SizeMB, "registered", registered, "skipped", skipped, "failed", failed)
}

// runningAutoRound는 지금 돌고 있는 작업이 자동 회차면 그 작업이다. 자동 회차는 준비를 시작한 뒤에야
// 정리 대기 표시를 남기므로, 그 전(차량 버전을 기다리는 동안)은 큐에서 본다.
func (s *Server) runningAutoRound() (runqueue.Job, bool) {
	j, ok := s.Queue.Running()
	if !ok {
		return runqueue.Job{}, false
	}
	var job runserver.ScenarioJob
	if err := json.Unmarshal(j.Payload, &job); err != nil || job.Auto == nil {
		return runqueue.Job{}, false
	}
	return j, true
}
