package runapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
)

// FleetLauncher는 io에 차량 묶음 띄우기를 시작한다. 실행 서버(cmd/orbit-runserver)가 채운다.
//
// Start는 묶음 이름을 정하고 이미지·네트워크 준비가 끝나 첫 차량을 띄울 때까지 기다린 뒤 그 진행을
// 돌려준다. 나머지 차량은 실행 서버가 뒤에서 이어 띄운다. 준비가 실패하면 오류다. ctx가 먼저 끝나면
// 띄우기는 이어 가고 묶음 이름만 채운 진행을 돌려준다. 다른 띄우기·일정의 묶음 전환·시나리오 작업이 io
// 차량 묶음 잠금(fleet.ChangeLock)을 잡고 있으면 fleet.ErrBusy다.
type FleetLauncher interface {
	Start(ctx context.Context, spec fleet.Spec) (fleet.Progress, error)
}

// errNoLauncher는 차량 띄우기 없이 뜬 서버(시험 등)다.
var errNoLauncher = errors.New("이 실행 서버에는 차량 띄우기가 없습니다")

// launchFleet는 본문의 fleet.Spec으로 io에 묶음 띄우기를 시작하고 202로 첫 진행을 돌려준다. 이어지는
// 진행은 GET /v1/fleet로 본다. 일정이 켜져 있으면 일정이 회차마다 묶음을 바꾸므로 409로 거절한다.
// 다른 쪽이 묶음 잠금을 잡고 있어도(앞 띄우기, 시나리오 작업, 일정의 묶음 전환) 409다.
func (s *Server) launchFleet(w http.ResponseWriter, r *http.Request) {
	if s.Launcher == nil {
		writeError(w, http.StatusServiceUnavailable, errNoLauncher)
		return
	}
	var spec fleet.Spec
	if !readJSON(w, r, &spec) {
		return
	}
	if err := spec.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if s.Schedule != nil && s.Schedule.Status().Enabled() {
		writeError(w, http.StatusConflict, errors.New("일정이 켜져 있어 차량을 띄우지 않습니다. 일정이 회차마다 차량 묶음을 바꿉니다"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	prog, err := s.Launcher.Start(ctx, spec)
	switch {
	case errors.Is(err, fleet.ErrBusy):
		writeError(w, http.StatusConflict, err)
	case err != nil:
		writeError(w, http.StatusBadGateway, err)
	default:
		writeJSON(w, http.StatusAccepted, prog)
	}
}
