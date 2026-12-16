package ota

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 캠페인 상태 값이다. 서버 CampaignStatus와 같다.
const (
	StatusActive   = "ACTIVE"
	StatusPaused   = "PAUSED"
	StatusInactive = "INACTIVE"
)

// Artifact는 서버에 등록된 펌웨어 파일이다.
type Artifact struct {
	ArtifactID int64  `json:"artifactId"`
	Model      string `json:"model"`
	Version    string `json:"version"`
	FileSize   int64  `json:"fileSize"`
	SHA256     string `json:"sha256"`
	KeyID      string `json:"keyId"`
	Status     string `json:"status"`
}

// Target은 캠페인 대상 차량 조건이다. 빈 목록은 전체다.
type Target struct {
	Model             string   `json:"model"`
	HWVersions        []string `json:"hwVersions,omitempty"`
	Regions           []string `json:"regions,omitempty"`
	Factories         []string `json:"factories,omitempty"`
	CurrentVersionMin string   `json:"currentVersionMin,omitempty"`
	CurrentVersionMax string   `json:"currentVersionMax,omitempty"`
}

// NewCampaign은 캠페인 등록 요청이다. 카나리(rollout)는 쓰지 않아 대상 전체에 한 번에 배포한다.
type NewCampaign struct {
	Name          string    `json:"name"`
	ArtifactID    int64     `json:"artifactId"`
	TargetVersion string    `json:"targetVersion"`
	Target        Target    `json:"target"`
	StartAt       time.Time `json:"startAt"`
	EndAt         time.Time `json:"endAt"`
}

// Campaign은 캠페인 목록의 한 줄이다.
type Campaign struct {
	CampaignID    int64     `json:"campaignId"`
	Name          string    `json:"name"`
	Model         string    `json:"model"`
	TargetVersion string    `json:"targetVersion"`
	Status        string    `json:"status"`
	StartAt       time.Time `json:"startAt"`
	EndAt         time.Time `json:"endAt"`
}

// Stats는 캠페인 진행 현황이다.
type Stats struct {
	CampaignID     int64            `json:"campaignId"`
	TargetVehicles int64            `json:"targetVehicles"`
	Succeeded      int64            `json:"succeeded"`
	Failed         int64            `json:"failed"`
	FailureReasons map[string]int64 `json:"failureReasons"`
	InProgress     int64            `json:"inProgress"`
}

// APIError는 서버가 실패로 답한 경우다. Code는 서버 오류 코드(예: ACTIVE_CAMPAIGN_EXISTS)다.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("OTA 서버 %d %s: %s", e.Status, e.Code, e.Message)
	}
	return fmt.Sprintf("OTA 서버 HTTP %d", e.Status)
}

// envelope는 서버 공통 응답(ApiResponse)이다.
type envelope struct {
	IsSuccess bool            `json:"isSuccess"`
	Code      string          `json:"code"`
	Message   string          `json:"message"`
	Data      json.RawMessage `json:"data"`
}

func (c Client) call(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	ct := ""
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd, ct = bytes.NewReader(b), "application/json"
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return c.send(ctx, hc, method, path, rd, ct, out)
}

// send는 요청을 보내고 공통 응답을 풀어 out에 넣는다.
func (c Client) send(ctx context.Context, hc *http.Client, method, path string, body io.Reader, contentType string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return do(hc, req, out)
}

// do는 요청을 보내고 공통 응답(ApiResponse)을 풀어 out에 넣는다.
func do(hc *http.Client, req *http.Request, out any) error {
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	var env envelope
	_ = json.Unmarshal(raw, &env)
	if resp.StatusCode >= 300 || (len(raw) > 0 && !env.IsSuccess && env.Code != "") {
		return &APIError{Status: resp.StatusCode, Code: env.Code, Message: env.Message}
	}
	if out == nil || len(env.Data) == 0 {
		return nil
	}
	return json.Unmarshal(env.Data, out)
}

// Artifacts는 차종의 펌웨어 파일 목록이다. model이 비면 전체다.
func (c Client) Artifacts(ctx context.Context, model string) ([]Artifact, error) {
	q := ""
	if model != "" {
		q = "?model=" + url.QueryEscape(model)
	}
	var out struct {
		Artifacts []Artifact `json:"artifacts"`
	}
	err := c.call(ctx, http.MethodGet, "/api/v1/admin/artifacts"+q, nil, &out)
	return out.Artifacts, err
}

// NewArtifact는 펌웨어 등록 요청이다. Path의 파일을 그대로 올린다.
type NewArtifact struct {
	Path      string
	Model     string
	Version   string
	SHA256    string
	KeyID     string
	Signature string
}

// RegisterArtifact는 펌웨어 파일을 서버(Origin)에 올리고 등록한다. 파일은 메모리에
// 다 올리지 않고 흘려 보낸다. 크기가 GB 단위일 수 있어 시간 제한은 ctx로만 둔다.
func (c Client) RegisterArtifact(ctx context.Context, a NewArtifact) (int64, error) {
	f, err := os.Open(a.Path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		err := func() error {
			for _, kv := range [][2]string{{"model", a.Model}, {"version", a.Version}, {"sha256", a.SHA256}, {"keyId", a.KeyID}, {"signature", a.Signature}} {
				if kv[1] == "" {
					continue
				}
				if err := mw.WriteField(kv[0], kv[1]); err != nil {
					return err
				}
			}
			part, err := mw.CreateFormFile("file", filepath.Base(a.Path))
			if err != nil {
				return err
			}
			if _, err := io.Copy(part, f); err != nil {
				return err
			}
			return mw.Close()
		}()
		pw.CloseWithError(err)
	}()
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{}
	}
	var out struct {
		ArtifactID int64 `json:"artifactId"`
	}
	err = c.send(ctx, hc, http.MethodPost, "/api/v1/admin/artifacts", pr, mw.FormDataContentType(), &out)
	pr.Close()
	return out.ArtifactID, err
}

// RegisterCampaign은 캠페인을 등록하고 번호를 돌려준다.
func (c Client) RegisterCampaign(ctx context.Context, nc NewCampaign) (int64, error) {
	var out struct {
		CampaignID int64 `json:"campaignId"`
	}
	err := c.call(ctx, http.MethodPost, "/api/v1/admin/campaigns", nc, &out)
	return out.CampaignID, err
}

// Campaigns는 상태로 거른 캠페인 목록이다. status가 비면 전체다.
func (c Client) Campaigns(ctx context.Context, status string) ([]Campaign, error) {
	q := ""
	if status != "" {
		q = "?status=" + url.QueryEscape(status)
	}
	var out struct {
		Campaigns []Campaign `json:"campaigns"`
	}
	err := c.call(ctx, http.MethodGet, "/api/v1/admin/campaigns"+q, nil, &out)
	return out.Campaigns, err
}

// 대상 차량 수 조회가 기다려도 풀리지 않는 이유로 실패했을 때다. 서버 응답(*APIError)을 함께 감싼다.
var (
	// ErrNoTargetCountAPI는 서버에 대상 차량 수 조회 API가 없을 때다(orbit-server v2.8.0 전).
	ErrNoTargetCountAPI = errors.New("서버에 대상 차량 수 조회 API가 없습니다(orbit-server v2.8.0 전)")
	// ErrTargetCountRefused는 서버가 조회를 4xx로 거절했을 때다(토큰 만료·권한 부족 등). 시간 초과(408)와
	// 요청 과다(429)는 잠깐일 수 있어 넣지 않는다.
	ErrTargetCountRefused = errors.New("서버가 대상 차량 수 조회를 거절했습니다")
)

// TargetVehicleCount는 캠페인을 등록하기 전에 대상 조건에 맞는 등록 차량 수를 조회한다(orbit-server#277).
// 같은 조건으로 등록한 캠페인의 카나리 단계 대상 수와 같은 규칙으로 세고, 켜져 있는지와 지금 버전은 보지 않아
// t의 버전 조건은 보내지 않는다. 목록 조건은 값마다 파라미터를 반복해 보낸다(서버가 쉼표를 값의 일부로 본다).
//
// API가 없는 서버는 ErrNoTargetCountAPI, 그 밖의 거절은 ErrTargetCountRefused다. v2.8.0 전 서버는 경로를 캠페인
// 상세(/{campaignId})로 읽어 400 INVALID_INPUT으로, 경로가 아예 없으면 404로 답한다. 새 서버의 400 INVALID_INPUT은
// 차종이 비었거나 50자를 넘을 때뿐이라 차종이 빈 경우는 먼저 거른다.
func (c Client) TargetVehicleCount(ctx context.Context, t Target) (int64, error) {
	if strings.TrimSpace(t.Model) == "" {
		return 0, errors.New("대상 차량 수 조회: 차종이 없습니다")
	}
	q := url.Values{"model": {t.Model}}
	q["hwVersions"], q["regions"], q["factories"] = t.HWVersions, t.Regions, t.Factories
	var out struct {
		VehicleCount int64 `json:"vehicleCount"`
	}
	err := c.call(ctx, http.MethodGet, "/api/v1/admin/campaigns/target-vehicle-count?"+q.Encode(), nil, &out)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return out.VehicleCount, err
	}
	switch s := apiErr.Status; {
	case s == http.StatusNotFound || s == http.StatusBadRequest && apiErr.Code == "INVALID_INPUT":
		return 0, fmt.Errorf("%w: %w", ErrNoTargetCountAPI, err)
	case s >= 400 && s < 500 && s != http.StatusRequestTimeout && s != http.StatusTooManyRequests:
		return 0, fmt.Errorf("%w: %w", ErrTargetCountRefused, err)
	}
	return 0, err
}

// SetCampaignStatus는 캠페인을 ACTIVE·PAUSED·INACTIVE로 바꾼다.
func (c Client) SetCampaignStatus(ctx context.Context, id int64, status string) error {
	return c.call(ctx, http.MethodPatch, fmt.Sprintf("/api/v1/admin/campaigns/%d", id), map[string]string{"status": status}, nil)
}

// CampaignStats는 캠페인 진행 현황이다.
func (c Client) CampaignStats(ctx context.Context, id int64) (Stats, error) {
	var out Stats
	err := c.call(ctx, http.MethodGet, fmt.Sprintf("/api/v1/admin/campaigns/%d/stats", id), nil, &out)
	return out, err
}

// DeleteCampaign은 캠페인을 상태와 관계없이 지운다. 대상·롤아웃 정책과 업데이트 결과·차량 이벤트
// 이력도 서버 DB에서 함께 지워진다. 되돌릴 수 없다.
func (c Client) DeleteCampaign(ctx context.Context, id int64) error {
	return c.call(ctx, http.MethodDelete, fmt.Sprintf("/api/v1/admin/campaigns/%d", id), nil, nil)
}

// DeleteArtifact는 캠페인에 쓰이지 않는 펌웨어를 서버와 Origin 저장소에서 함께 지운다.
// 되돌릴 수 없다. 캠페인이 쓰는 파일이면 서버가 ARTIFACT_IN_USE로 거절한다.
func (c Client) DeleteArtifact(ctx context.Context, id int64) error {
	return c.call(ctx, http.MethodDelete, fmt.Sprintf("/api/v1/admin/artifacts/%d", id), nil, nil)
}
