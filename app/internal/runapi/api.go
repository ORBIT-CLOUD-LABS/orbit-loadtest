// Package runapi는 io 실행 서버의 HTTP API다. 작업 큐(넣기·취소·상태·로그·보고서), 돌고 있는
// 시나리오의 일시 중지·다시 시작·다음 단계, io 차량 현황·띄우기, 펌웨어 만들기·서명·등록, 장애 주입, 인프라 장애 자동 복구·기록지,
// 서버 안 일정(켜기·끄기·상태)을 JSON으로 연다.
// 인증이 없으므로 io의 로컬 주소에만 열고, 바깥에서는 SSH 터널로 붙는다(cmd/orbit-runserver).
package runapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/analysis"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/panelshot"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/schedule"
)

// maxBody는 요청 본문 상한이다. 시나리오 파일 하나면 충분하다.
const maxBody = 1 << 20

// requestTimeout은 OTA 서버·io를 부르는 요청(일시 중지, 현황)에 쓰는 시간이다.
const requestTimeout = 2 * time.Minute

// FaultTimeout은 장애 주입 요청에 쓰는 시간이다. 차량 수천 대에 스크립트를 돌리므로 관리 앱이
// 직접 걸 때와 같게 둔다.
const FaultTimeout = 10 * time.Minute

// Controller는 돌고 있는 시나리오 작업을 다룬다. runserver.ScenarioExecutor가 채운다.
type Controller interface {
	Pause(ctx context.Context) error
	Resume(ctx context.Context) error
	StartNext(ctx context.Context, force bool) error
}

// FleetStatus는 io 차량 현황이다. (*fleet.Manager)가 채운다.
type FleetStatus interface {
	Status(ctx context.Context) (fleet.Snapshot, error)
	StatusParts(ctx context.Context, parts []string) (fleet.Snapshot, error)
}

// ReportBuilder는 끝난 작업의 보고서를 다시 만든다. (*runserver.Reporter)가 채운다.
type ReportBuilder interface {
	Rebuild(ctx context.Context, q *runqueue.Queue, id int64) (runreport.Report, error)
}

// reportTimeout은 보고서 다시 만들기(지표·로그·통계 조회)에 쓰는 시간이다.
const reportTimeout = 10 * time.Minute

// Server는 API 처리기다.
type Server struct {
	Queue   *runqueue.Queue
	Control Controller
	Reports ReportBuilder
	Fleet   FleetStatus
	Faults  faults.Injector
	// Infra가 nil이면 인프라 장애 요청에 503으로 답한다(장애 스크립트 키 없음).
	Infra InfraFaults
	// Schedule은 서버 안 일정이다. nil이면 일정 API는 503이다.
	Schedule Schedule
	// Launcher는 io 차량 띄우기다. nil이면 POST /v1/fleet은 503이다.
	Launcher FleetLauncher
	// Firmware는 펌웨어 만들기·서명·등록이다. nil이면 POST /v1/firmware는 503이다.
	Firmware FirmwareMaker
	// Version은 실행 서버 버전이다. 앱이 맞는 서버인지 볼 때 쓴다.
	Version string
}

// Schedule은 서버 안 일정 켜기·끄기·상태다. *schedule.Scheduler가 채운다.
type Schedule interface {
	Status() schedule.Status
	Enable(baseline, standing bool) error
	Disable()
}

// Handler는 API 경로를 묶은 http.Handler다.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", s.health)
	mux.HandleFunc("GET /v1/jobs", s.listJobs)
	mux.HandleFunc("POST /v1/jobs", s.submitJob)
	mux.HandleFunc("GET /v1/jobs/{id}", s.getJob)
	mux.HandleFunc("POST /v1/jobs/{id}/cancel", s.cancelJob)
	mux.HandleFunc("GET /v1/jobs/{id}/log", s.jobFile(s.Queue.Log, "text/plain; charset=utf-8"))
	mux.HandleFunc("GET /v1/jobs/{id}/report", s.jobFile(s.queueFile(runserver.ReportFile), "text/markdown; charset=utf-8"))
	mux.HandleFunc("GET /v1/jobs/{id}/report.csv", s.jobFile(s.queueFile(runserver.ReportCSVFile), "text/csv; charset=utf-8"))
	mux.HandleFunc("GET /v1/jobs/{id}/verdict", s.jobFile(s.queueFile(runserver.VerdictFile), "text/markdown; charset=utf-8"))
	mux.HandleFunc("GET /v1/jobs/{id}/verdict.json", s.jobFile(s.queueFile(runserver.VerdictJSONFile), "application/json"))
	mux.HandleFunc("GET /v1/jobs/{id}/range", s.jobFile(s.queueFile(runserver.RangeFile), "text/markdown; charset=utf-8"))
	mux.HandleFunc("GET /v1/jobs/{id}/faults.csv", s.jobFile(s.queueFile(runserver.FaultsCSVFile), "text/csv; charset=utf-8"))
	mux.HandleFunc("GET /v1/jobs/{id}/faults.md", s.jobFile(s.queueFile(runserver.FaultsFile), "text/markdown; charset=utf-8"))
	mux.HandleFunc("GET /v1/jobs/{id}/record", s.jobFile(s.queueFile(analysis.RecordFile), "text/markdown; charset=utf-8"))
	mux.HandleFunc("GET /v1/jobs/{id}/attachments/{name}", s.attachment)
	mux.HandleFunc("POST /v1/jobs/{id}/report", s.rebuildReport)
	mux.HandleFunc("POST /v1/jobs/{id}/pause", s.control(func(ctx context.Context, _ *http.Request) error { return s.Control.Pause(ctx) }))
	mux.HandleFunc("POST /v1/jobs/{id}/resume", s.control(func(ctx context.Context, _ *http.Request) error { return s.Control.Resume(ctx) }))
	mux.HandleFunc("POST /v1/jobs/{id}/next", s.control(func(ctx context.Context, r *http.Request) error {
		return s.Control.StartNext(ctx, r.URL.Query().Get("force") == "true")
	}))
	mux.HandleFunc("GET /v1/fleet", s.fleetStatus)
	mux.HandleFunc("POST /v1/fleet", s.launchFleet)
	mux.HandleFunc("POST /v1/firmware", s.makeFirmware)
	mux.HandleFunc("POST /v1/faults", s.injectFault)
	s.infraRoutes(mux)
	mux.HandleFunc("GET /v1/schedule", s.scheduleStatus)
	mux.HandleFunc("POST /v1/schedule/on", s.scheduleOn)
	mux.HandleFunc("POST /v1/schedule/off", s.scheduleOff)
	return mux
}

// ScheduleOnRequest는 일정 켜기 요청이다. 켤 갈래를 하나 이상 고른다. 이미 켜진 갈래는 그대로 둔다.
type ScheduleOnRequest struct {
	Baseline bool `json:"baseline"`
	Standing bool `json:"standing"`
}

// errNoSchedule은 일정 없이 뜬 서버(시험 등)다.
var errNoSchedule = errors.New("이 실행 서버에는 일정이 없습니다")

func (s *Server) scheduleStatus(w http.ResponseWriter, _ *http.Request) {
	if s.Schedule == nil {
		writeError(w, http.StatusServiceUnavailable, errNoSchedule)
		return
	}
	writeJSON(w, http.StatusOK, s.Schedule.Status())
}

func (s *Server) scheduleOn(w http.ResponseWriter, r *http.Request) {
	if s.Schedule == nil {
		writeError(w, http.StatusServiceUnavailable, errNoSchedule)
		return
	}
	var req ScheduleOnRequest
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.Schedule.Enable(req.Baseline, req.Standing); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, schedule.ErrNoConfig) {
			status = http.StatusConflict
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, s.Schedule.Status())
}

func (s *Server) scheduleOff(w http.ResponseWriter, _ *http.Request) {
	if s.Schedule == nil {
		writeError(w, http.StatusServiceUnavailable, errNoSchedule)
		return
	}
	s.Schedule.Disable()
	writeJSON(w, http.StatusOK, s.Schedule.Status())
}

// APIVersion은 이 API의 판 번호다. 요청·응답 모양이나 붙는 길을 앱이 못 쓰게 바꾸면 올린다.
// 앱(internal/runclient)은 이 번호가 자기와 같은 서버에만 붙는다.
//
//	1: io 127.0.0.1:8740 TCP
//	2: io 유닉스 소켓(/run/orbit-runserver/api.sock, docker 그룹만). 분석 계정이 작업을 넣지 못하게(#107)
const APIVersion = 2

// SocketPath는 io에서 실행 서버가 API를 여는 유닉스 소켓이다(orbit-runserver -socket 기본값,
// unit의 RuntimeDirectory 아래). docker 그룹 계정만 붙고, 앱은 SSH 터널로 이 소켓을 전달해 붙는다.
const SocketPath = "/run/orbit-runserver/api.sock"

// Health는 GET /v1/health 응답이다.
type Health struct {
	// Version은 실행 서버 빌드 버전이다.
	Version string `json:"version"`
	// API는 APIVersion이다. 이 필드가 생기기 전 서버는 0이다.
	API int `json:"api"`
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, Health{Version: s.Version, API: APIVersion})
}

func (s *Server) listJobs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Queue.Jobs())
}

// SubmitRequest는 시나리오 작업 넣기 요청이다. 작업 내용(file, scenario)은 그대로 큐에 넣는다.
type SubmitRequest struct {
	// Owner는 작업을 넣는 사람이다. 앱 화면에 누가 시작했는지 보인다.
	Owner string `json:"owner"`
	Title string `json:"title,omitempty"`
	runserver.ScenarioJob
}

func (s *Server) submitJob(w http.ResponseWriter, r *http.Request) {
	var req SubmitRequest
	if !readJSON(w, r, &req) {
		return
	}
	req.Owner = strings.TrimSpace(req.Owner)
	if req.Owner == "" {
		writeError(w, http.StatusBadRequest, errors.New("owner(작업을 넣는 사람)가 필요합니다"))
		return
	}
	if p := req.Scenario.Validate(); len(p) > 0 {
		writeError(w, http.StatusBadRequest, fmt.Errorf("시나리오 확인 필요: %s", strings.Join(p, ", ")))
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = req.Scenario.Title
	}
	payload, err := json.Marshal(req.ScenarioJob)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	j, err := s.Queue.Submit(title, req.Owner, payload)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, j)
}

// JobDetail은 작업과 마지막 실행 상태(scenario.State)다. 아직 시작 전이면 State가 없다.
type JobDetail struct {
	Job   runqueue.Job    `json:"job"`
	State json.RawMessage `json:"state,omitempty"`
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	j, err := s.Queue.Job(id)
	if err != nil {
		writeQueueError(w, err)
		return
	}
	d := JobDetail{Job: j}
	st, err := s.Queue.State(id)
	switch {
	case err == nil:
		d.State = st
	case !errors.Is(err, runqueue.ErrNotFound):
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	j, err := s.Queue.Cancel(id)
	if err != nil {
		writeQueueError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, j)
}

// rebuildReport는 끝난 작업의 보고서를 같은 작업 ID로 다시 만들고 판정을 돌려준다.
func (s *Server) rebuildReport(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), reportTimeout)
	defer cancel()
	rep, err := s.Reports.Rebuild(ctx, s.Queue, id)
	switch {
	case errors.Is(err, runserver.ErrJobNotFinished), errors.Is(err, runserver.ErrNoState):
		writeError(w, http.StatusConflict, err)
	case err != nil:
		writeQueueError(w, err)
	default:
		writeJSON(w, http.StatusOK, rep)
	}
}

func (s *Server) queueFile(name string) func(int64) ([]byte, error) {
	return func(id int64) ([]byte, error) { return s.Queue.File(id, name) }
}

// attachment는 작업 폴더 첨부 폴더의 파일(패널 사진, 사진 목록)이다. 기록지의 ./첨부/<name>과 같은 파일이다.
func (s *Server) attachment(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	contentType := "application/octet-stream"
	switch path.Ext(name) {
	case ".png":
		contentType = "image/png"
	case ".md":
		contentType = "text/markdown; charset=utf-8"
	}
	s.jobFile(s.queueFile(panelshot.Dir+"/"+name), contentType)(w, r)
}

// jobFile은 read로 읽은 작업 파일(로그, 보고서)을 그대로 돌려준다.
func (s *Server) jobFile(read func(int64) ([]byte, error), contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := jobID(w, r)
		if !ok {
			return
		}
		b, err := read(id)
		if err != nil {
			writeQueueError(w, err)
			return
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(b)
	}
}

// control은 {id}가 지금 돌고 있는 작업일 때만 do를 부른다. 다른 작업을 가리킨 요청이
// 돌고 있는 작업을 바꾸지 않게 한다.
func (s *Server) control(do func(ctx context.Context, r *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := jobID(w, r)
		if !ok {
			return
		}
		if cur, running := s.Queue.Running(); !running || cur.ID != id {
			writeError(w, http.StatusConflict, fmt.Errorf("작업 %d은 지금 돌고 있지 않습니다", id))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
		defer cancel()
		if err := do(ctx, r); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, runserver.ErrNoRun) || errors.Is(err, scenario.ErrNotRunning) {
				status = http.StatusConflict
			}
			writeError(w, status, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) fleetStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	snap, err := s.Fleet.Status(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

// 장애 종류다.
const (
	FaultNetem      = "netem"
	FaultClearNetem = "clear-netem"
)

// FaultRequest는 고른 차량에 장애를 걸거나 푸는 요청이다.
type FaultRequest struct {
	Action string       `json:"action"`
	IDs    []string     `json:"ids"`
	Netem  faults.Netem `json:"netem,omitzero"`
	// ClearAfterSec가 0보다 크면 그만큼 뒤에 io에서 netem을 푼다. 풀기 예약은 실행 서버의 자식
	// 프로세스라 systemd가 서비스를 다시 시작하면 함께 사라진다. 그때는 clear-netem으로 푼다.
	ClearAfterSec int `json:"clearAfterSec,omitempty"`
}

// FaultResult는 장애를 건 차량 수다.
type FaultResult struct {
	OK     int `json:"ok"`
	Failed int `json:"failed"`
}

func (s *Server) injectFault(w http.ResponseWriter, r *http.Request) {
	var req FaultRequest
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.IDs) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("장애를 걸 차량(ids)이 필요합니다"))
		return
	}
	var script string
	switch req.Action {
	case FaultNetem:
		var err error
		if script, err = faults.NetemScript(req.IDs, req.Netem, s.Faults.Netshoot); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		script += faults.Later(req.ClearAfterSec, faults.ClearNetemScript(req.IDs, s.Faults.Netshoot))
	case FaultClearNetem:
		script = faults.ClearNetemScript(req.IDs, s.Faults.Netshoot)
	default:
		writeError(w, http.StatusBadRequest, fmt.Errorf("모르는 장애 종류입니다: %q (%s, %s)", req.Action, FaultNetem, FaultClearNetem))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), FaultTimeout)
	defer cancel()
	// 차량 이름만 보면 되므로 볼륨 상태 파일까지 읽는 전체 현황 대신 컨테이너 목록만 읽는다.
	snap, err := s.Fleet.StatusParts(ctx, []string{fleet.PartVehicles})
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("io 차량 현황 읽기 실패: %w", err))
		return
	}
	if err := checkVehicles(snap, req.IDs); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	ok, failed, err := s.Faults.Run(ctx, script)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, FaultResult{OK: ok, Failed: failed})
}

// checkVehicles는 ids가 모두 io 차량 현황에 있는 차량인지 본다. 앱이 만든(orbit.loadtest=1) 차량이
// 아닌 컨테이너의 네트워크에 장애를 걸지 않게 한다.
func checkVehicles(snap fleet.Snapshot, ids []string) error {
	known := make(map[string]bool, len(snap.Vehicles))
	for _, v := range snap.Vehicles {
		known[v.ID] = true
	}
	for _, id := range ids {
		if !known[id] {
			return fmt.Errorf("io 차량 현황에 없는 차량입니다: %q", id)
		}
	}
	return nil
}

func jobID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("작업 ID가 숫자가 아닙니다: %q", r.PathValue("id")))
		return 0, false
	}
	return id, true
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("요청 본문을 읽지 못했습니다: %w", err))
		return false
	}
	return true
}

func writeQueueError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, runqueue.ErrNotFound):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, runqueue.ErrFinished):
		writeError(w, http.StatusConflict, err)
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
