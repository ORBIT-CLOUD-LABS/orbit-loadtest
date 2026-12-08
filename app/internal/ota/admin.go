package ota

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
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
