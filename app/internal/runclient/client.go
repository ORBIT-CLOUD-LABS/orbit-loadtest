// Package runclient는 io 실행 서버 API(internal/runapi)를 부르는 클라이언트다. 관리 앱이 SSH 터널로
// 실행 서버 소켓(RemoteSocket)을 전달한 로컬 주소에 붙어 시나리오 작업을 넣고, 상태를 읽고, 일시 중지·다음 단계·취소·장애 주입·차량 띄우기·펌웨어 만들기를 요청한다.
// 요청·응답은 runapi·runqueue 타입을 그대로 쓴다.
package runclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faultrun"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runapi"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
)

// RemoteSocket은 io에서 본 실행 서버 API 소켓이다(runapi.SocketPath).
const RemoteSocket = runapi.SocketPath

// ErrVersion은 실행 서버의 API 판(runapi.APIVersion)이 앱과 다를 때다.
var ErrVersion = errors.New("실행 서버 API 판이 앱과 다릅니다")

// maxErrorBody는 오류 응답에서 읽는 본문 상한이다.
const maxErrorBody = 64 << 10

// APIError는 실행 서버가 2xx가 아닌 상태로 답한 오류다. Message는 서버가 준 설명이다.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("실행 서버 응답 %d", e.Status)
	}
	return e.Message
}

// Client는 BaseURL(예: http://127.0.0.1:50123)의 실행 서버를 부른다. 시간 제한은 ctx로 정한다.
type Client struct {
	BaseURL string
	// HTTP가 nil이면 http.DefaultClient다.
	HTTP *http.Client
}

// Health는 서버 버전과 API 판이다.
func (c *Client) Health(ctx context.Context) (runapi.Health, error) {
	var h runapi.Health
	err := c.do(ctx, http.MethodGet, "/v1/health", nil, &h)
	return h, err
}

// Check는 서버가 답하고 API 판이 앱과 같은지 본다. 다르면 ErrVersion을 감싼 오류다.
func (c *Client) Check(ctx context.Context) (runapi.Health, error) {
	h, err := c.Health(ctx)
	if err != nil {
		return h, err
	}
	if h.API != runapi.APIVersion {
		return h, fmt.Errorf("%w: 서버 %d(버전 %s), 앱 %d", ErrVersion, h.API, h.Version, runapi.APIVersion)
	}
	return h, nil
}

// Jobs는 큐의 모든 작업이다(기다림·돌고 있음·끝남).
func (c *Client) Jobs(ctx context.Context) ([]runqueue.Job, error) {
	var jobs []runqueue.Job
	err := c.do(ctx, http.MethodGet, "/v1/jobs", nil, &jobs)
	return jobs, err
}

// Job은 작업 하나와 마지막 실행 상태다.
func (c *Client) Job(ctx context.Context, id int64) (runapi.JobDetail, error) {
	var d runapi.JobDetail
	err := c.do(ctx, http.MethodGet, jobPath(id, ""), nil, &d)
	return d, err
}

// Submit은 시나리오 작업을 큐에 넣는다.
func (c *Client) Submit(ctx context.Context, req runapi.SubmitRequest) (runqueue.Job, error) {
	var j runqueue.Job
	err := c.do(ctx, http.MethodPost, "/v1/jobs", req, &j)
	return j, err
}

// Cancel은 기다리는 작업을 빼거나, 돌고 있는 작업을 끝낸다(캠페인 INACTIVE, 보고서 남김).
func (c *Client) Cancel(ctx context.Context, id int64) (runqueue.Job, error) {
	var j runqueue.Job
	err := c.do(ctx, http.MethodPost, jobPath(id, "/cancel"), nil, &j)
	return j, err
}

// Pause는 돌고 있는 작업 id의 캠페인을 일시 중지한다.
func (c *Client) Pause(ctx context.Context, id int64) error {
	return c.do(ctx, http.MethodPost, jobPath(id, "/pause"), nil, nil)
}

// Resume은 일시 중지한 작업 id를 다시 진행한다.
func (c *Client) Resume(ctx context.Context, id int64) error {
	return c.do(ctx, http.MethodPost, jobPath(id, "/resume"), nil, nil)
}

// StartNext는 돌고 있는 작업 id의 다음 단계를 지금 시작한다. force면 조건이 덜 맞아도 시작한다.
func (c *Client) StartNext(ctx context.Context, id int64, force bool) error {
	p := jobPath(id, "/next")
	if force {
		p += "?force=true"
	}
	return c.do(ctx, http.MethodPost, p, nil, nil)
}

// LaunchFleet은 io에 차량 묶음 띄우기를 시작하고 첫 차량을 띄운 진행(묶음 이름 포함)을 돌려준다.
// 나머지 차량은 실행 서버가 뒤에서 띄우므로 이어지는 진행은 io 차량 현황(GET /v1/fleet)으로 본다.
func (c *Client) LaunchFleet(ctx context.Context, spec fleet.Spec) (fleet.Progress, error) {
	var p fleet.Progress
	err := c.do(ctx, http.MethodPost, "/v1/fleet", spec, &p)
	return p, err
}

// MakeFirmware는 실행 서버의 자격증명으로 차종×버전 펌웨어를 만들어 서명·등록하고 파일마다 결과를 돌려준다.
// 이미 등록된 차종·버전은 skipped, 등록하지 못한 파일은 failed로 온다. 서버는 runapi.FirmwareTimeout까지
// 쓰므로 ctx는 그보다 조금 길게 둔다.
func (c *Client) MakeFirmware(ctx context.Context, req runapi.FirmwareRequest) ([]runserver.Registration, error) {
	var out []runserver.Registration
	err := c.do(ctx, http.MethodPost, "/v1/firmware", req, &out)
	return out, err
}

// Fault는 io 차량에 장애를 걸거나 푼다.
func (c *Client) Fault(ctx context.Context, req runapi.FaultRequest) (runapi.FaultResult, error) {
	var r runapi.FaultResult
	err := c.do(ctx, http.MethodPost, "/v1/faults", req, &r)
	return r, err
}

// InfraStatus는 끝나지 않은 인프라 장애, 새 장애를 막고 있는 장애, 최근 기록이다.
func (c *Client) InfraStatus(ctx context.Context) (faultrun.Status, error) {
	var s faultrun.Status
	err := c.do(ctx, http.MethodGet, "/v1/infra-faults", nil, &s)
	return s, err
}

// InjectInfra는 인프라 장애를 넣는다. 길이 뒤 복구는 실행 서버가 이어 간다.
func (c *Client) InjectInfra(ctx context.Context, req runapi.InfraFaultRequest) (faultrun.Record, error) {
	var r faultrun.Record
	err := c.do(ctx, http.MethodPost, "/v1/infra-faults", req, &r)
	return r, err
}

// RetryInfra는 복구에 실패한 인프라 장애 id의 복구를 다시 부른다. id가 0이면 가장 나중에 넣은 것이다.
func (c *Client) RetryInfra(ctx context.Context, id int64) (faultrun.Record, error) {
	var r faultrun.Record
	err := c.do(ctx, http.MethodPost, "/v1/infra-faults/retry"+infraID(id), nil, &r)
	return r, err
}

// DismissInfra는 복구에 실패한 인프라 장애 id를 확인 처리한다. id가 0이면 가장 나중에 넣은 것이다.
// 복구에 실패한 장애가 더 없으면 서버가 새 장애를 다시 받는다.
func (c *Client) DismissInfra(ctx context.Context, id int64) (faultrun.Record, error) {
	var r faultrun.Record
	err := c.do(ctx, http.MethodPost, "/v1/infra-faults/dismiss"+infraID(id), nil, &r)
	return r, err
}

// infraID는 다시 복구·확인할 장애를 고르는 조회 글이다. 0이면 고르지 않는다.
func infraID(id int64) string {
	if id == 0 {
		return ""
	}
	return "?id=" + strconv.FormatInt(id, 10)
}

// InfraSheet는 장애 기록지 전체(넣은 순서)다. 표는 runreport.FaultSheetCSV·FaultSheetMarkdown으로 만든다.
func (c *Client) InfraSheet(ctx context.Context) ([]runreport.FaultRecord, error) {
	var recs []runreport.FaultRecord
	err := c.do(ctx, http.MethodGet, "/v1/infra-faults/sheet", nil, &recs)
	return recs, err
}

func jobPath(id int64, suffix string) string {
	return "/v1/jobs/" + strconv.FormatInt(id, 10) + suffix
}

// do는 body를 JSON으로 보내고, 2xx면 응답을 out에 읽는다. out이 nil이면 본문을 버린다.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.BaseURL, "/")+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("실행 서버 요청 실패: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return readAPIError(res)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, res.Body)
		return nil
	}
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		return fmt.Errorf("실행 서버 응답 읽기 실패: %w", err)
	}
	return nil
}

// readAPIError는 runapi의 {"error": "..."} 응답을 APIError로 바꾼다. 모양이 다르면 본문을 그대로 쓴다.
func readAPIError(res *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(res.Body, maxErrorBody))
	var e struct {
		Error string `json:"error"`
	}
	msg := strings.TrimSpace(string(b))
	if json.Unmarshal(b, &e) == nil && e.Error != "" {
		msg = e.Error
	}
	return &APIError{Status: res.StatusCode, Message: msg}
}
