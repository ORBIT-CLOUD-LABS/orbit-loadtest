package runapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faultrun"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
)

// InfraFaults는 인프라 장애 넣기와 자동 복구다. (*faultrun.Manager)가 채운다.
type InfraFaults interface {
	Inject(ctx context.Context, f faults.InfraFault, owner string) (faultrun.Record, error)
	Status() faultrun.Status
	Retry() (faultrun.Record, error)
	Dismiss() (faultrun.Record, error)
	Sheet(from, to time.Time) []runreport.FaultRecord
}

// errNoInfra는 실행 서버에 장애 스크립트 키가 없어 인프라 장애를 받지 않을 때다.
var errNoInfra = errors.New("실행 서버에 인프라 장애 키(-fault-key-file, -fault-host)가 없어 인프라 장애를 받지 않습니다")

// InfraFaultRequest는 인프라 장애 넣기 요청이다. 부품·대상은 catalog 목록에 있어야 한다.
type InfraFaultRequest struct {
	Owner       string `json:"owner"`
	Part        string `json:"part"`
	Target      string `json:"target"`
	DurationSec int    `json:"durationSec,omitempty"`
}

func (s *Server) infraRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/infra-faults", s.withInfra(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.Infra.Status())
	}))
	mux.HandleFunc("POST /v1/infra-faults", s.withInfra(s.injectInfra))
	mux.HandleFunc("POST /v1/infra-faults/retry", s.withInfra(func(w http.ResponseWriter, _ *http.Request) {
		writeResolve(w, http.StatusAccepted)(s.Infra.Retry())
	}))
	mux.HandleFunc("POST /v1/infra-faults/dismiss", s.withInfra(func(w http.ResponseWriter, _ *http.Request) {
		writeResolve(w, http.StatusOK)(s.Infra.Dismiss())
	}))
	mux.HandleFunc("GET /v1/infra-faults/sheet", s.withInfra(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.Infra.Sheet(time.Time{}, time.Time{}))
	}))
	mux.HandleFunc("GET /v1/infra-faults/sheet.csv", s.withInfra(func(w http.ResponseWriter, _ *http.Request) {
		out, err := runreport.FaultSheetCSV(s.Infra.Sheet(time.Time{}, time.Time{}), time.Local)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		_, _ = w.Write([]byte(out))
	}))
	mux.HandleFunc("GET /v1/infra-faults/sheet.md", s.withInfra(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		_, _ = w.Write([]byte(runreport.FaultSheetMarkdown(s.Infra.Sheet(time.Time{}, time.Time{}), time.Local)))
	}))
}

// withInfra는 인프라 장애를 받지 않는 서버면 503으로 답한다.
func (s *Server) withInfra(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Infra == nil {
			writeError(w, http.StatusServiceUnavailable, errNoInfra)
			return
		}
		h(w, r)
	}
}

// injectInfra는 장애를 넣고 돌아온다. 길이 뒤 복구는 실행 서버가 이어 가므로 앱을 닫아도 된다.
// 넣다가 실패하면(거부가 아니면) 서버가 바로 되돌리며, 기록과 함께 502로 답한다.
func (s *Server) injectInfra(w http.ResponseWriter, r *http.Request) {
	var req InfraFaultRequest
	if !readJSON(w, r, &req) {
		return
	}
	req.Owner = strings.TrimSpace(req.Owner)
	if req.Owner == "" {
		writeError(w, http.StatusBadRequest, errors.New("owner(장애를 넣는 사람)가 필요합니다"))
		return
	}
	f, err := faults.NewInfraFault(req.Part, req.Target, req.DurationSec)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	rec, err := s.Infra.Inject(r.Context(), f, req.Owner)
	switch {
	case errors.Is(err, faultrun.ErrBusy), errors.Is(err, faultrun.ErrBlocked), errors.Is(err, faultrun.ErrNotOpen):
		writeError(w, http.StatusConflict, err)
	case err != nil:
		writeError(w, http.StatusBadGateway, err)
	default:
		writeJSON(w, http.StatusAccepted, rec)
	}
}

// writeResolve는 다시 복구·확인 결과를 답한다. 실패한 장애가 없으면 409다.
func writeResolve(w http.ResponseWriter, ok int) func(faultrun.Record, error) {
	return func(rec faultrun.Record, err error) {
		switch {
		case errors.Is(err, faultrun.ErrNothingToResolve), errors.Is(err, faultrun.ErrNotOpen):
			writeError(w, http.StatusConflict, err)
		case err != nil:
			writeError(w, http.StatusInternalServerError, err)
		default:
			writeJSON(w, ok, rec)
		}
	}
}
