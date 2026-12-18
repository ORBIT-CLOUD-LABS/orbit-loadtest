package runapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
)

// FleetLauncher는 io에 차량 묶음 띄우기를 시작한다. 실행 서버(cmd/orbit-runserver)가 채운다.
//
// Start는 묶음 이름을 정하고 이미지·네트워크 준비가 끝나 첫 차량을 띄울 때까지 기다린 뒤 그 진행을
// 돌려준다. 나머지 차량은 실행 서버가 뒤에서 이어 띄운다. 준비가 실패하면 오류다. ctx가 먼저 끝나면
// 띄우기는 이어 가고 묶음 이름만 채운 진행을 돌려준다. 다른 띄우기가 진행 중이면 ErrLaunchBusy다.
//
// Busy는 띄우기가 아직 진행 중인지다. 그동안 작업 넣기·일정 켜기를 409로 거절한다.
type FleetLauncher interface {
	Start(ctx context.Context, spec fleet.Spec) (fleet.Progress, error)
	Busy() bool
}

// checkNoLaunch는 API로 시작한 차량 띄우기가 진행 중이면 409로 답하고 거짓이다. 띄우는 도중에 시작한
// 시나리오는 차량 수가 늘어나는 중에 재고, 일정의 묶음 전환은 같은 현황으로 차수·네트워크를 골라 겹친다.
func (s *Server) checkNoLaunch(w http.ResponseWriter, what string) bool {
	if s.Launcher != nil && s.Launcher.Busy() {
		writeError(w, http.StatusConflict, fmt.Errorf("차량 띄우기(POST /v1/fleet)가 진행 중이라 %s 않습니다. 끝난 뒤 다시 하십시오", what))
		return false
	}
	return true
}

// ErrLaunchBusy는 앞서 시작한 차량 띄우기가 아직 끝나지 않았을 때다. 동시에 띄우면 묶음 차수·네트워크를
// 같은 현황으로 정해 겹친다.
var ErrLaunchBusy = errors.New("앞서 시작한 차량 띄우기가 아직 진행 중입니다")

// errNoLauncher는 차량 띄우기 없이 뜬 서버(시험 등)다.
var errNoLauncher = errors.New("이 실행 서버에는 차량 띄우기가 없습니다")

// launchFleet는 본문의 fleet.Spec으로 io에 묶음 띄우기를 시작하고 202로 첫 진행을 돌려준다. 이어지는
// 진행은 GET /v1/fleet로 본다. 시나리오 작업이 돌고 있거나 일정이 켜져 있으면 차량 수·묶음이 시험
// 도중에 바뀌므로 409로 거절한다.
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
	if j, running := s.Queue.Running(); running {
		writeError(w, http.StatusConflict, fmt.Errorf("작업 %d(%s)이 돌고 있어 차량을 띄우지 않습니다", j.ID, j.Title))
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
	case errors.Is(err, ErrLaunchBusy):
		writeError(w, http.StatusConflict, err)
	case err != nil:
		writeError(w, http.StatusBadGateway, err)
	default:
		writeJSON(w, http.StatusAccepted, prog)
	}
}
