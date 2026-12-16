package ota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminCalls(t *testing.T) {
	var got NewCampaign
	var patched map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/artifacts":
			assert.Equal(t, "SONATA", r.URL.Query().Get("model"))
			_, _ = w.Write([]byte(`{"isSuccess":true,"code":"OK","data":{"artifacts":[{"artifactId":7,"model":"SONATA","version":"1.1.0","status":"ACTIVE"}]}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/campaigns":
			require.NoError(t, json.NewDecoder(r.Body).Decode(&got))
			if got.TargetVersion == "9.9.9" {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"isSuccess":false,"code":"ACTIVE_CAMPAIGN_EXISTS","message":"이미 있음"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"isSuccess":true,"data":{"campaignId":41}}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/admin/campaigns/41":
			require.NoError(t, json.NewDecoder(r.Body).Decode(&patched))
			_, _ = w.Write([]byte(`{"isSuccess":true,"data":{}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/campaigns/41/stats":
			_, _ = w.Write([]byte(`{"isSuccess":true,"data":{"campaignId":41,"targetVehicles":530,"succeeded":300,"failed":2,"inProgress":20}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/campaigns":
			assert.Equal(t, "ACTIVE", r.URL.Query().Get("status"))
			_, _ = w.Write([]byte(`{"isSuccess":true,"data":{"campaigns":[{"campaignId":3,"name":"x","status":"ACTIVE"}]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL + "/", Token: "tok"}
	ctx := context.Background()

	arts, err := c.Artifacts(ctx, "SONATA")
	require.NoError(t, err)
	assert.Equal(t, int64(7), arts[0].ArtifactID)

	start := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	id, err := c.RegisterCampaign(ctx, NewCampaign{Name: "P1-SONATA-1.1.0", ArtifactID: 7, TargetVersion: "1.1.0",
		Target: Target{Model: "SONATA"}, StartAt: start, EndAt: start.Add(2 * time.Hour)})
	require.NoError(t, err)
	assert.Equal(t, int64(41), id)
	assert.Equal(t, "SONATA", got.Target.Model)

	_, err = c.RegisterCampaign(ctx, NewCampaign{TargetVersion: "9.9.9"})
	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, "ACTIVE_CAMPAIGN_EXISTS", apiErr.Code)

	require.NoError(t, c.SetCampaignStatus(ctx, 41, StatusPaused))
	assert.Equal(t, "PAUSED", patched["status"])

	st, err := c.CampaignStats(ctx, 41)
	require.NoError(t, err)
	assert.Equal(t, int64(300), st.Succeeded)

	cs, err := c.Campaigns(ctx, StatusActive)
	require.NoError(t, err)
	assert.Len(t, cs, 1)

	_, err = Client{BaseURL: srv.URL, Token: "bad"}.Artifacts(ctx, "")
	assert.ErrorContains(t, err, "401")
}

func TestDeleteArtifact(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/admin/artifacts/7":
			_, _ = w.Write([]byte(`{"isSuccess":true,"code":"OK","data":null}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/admin/artifacts/8":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"isSuccess":false,"code":"ARTIFACT_IN_USE","message":"사용 중"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL, Token: "tok"}
	require.NoError(t, c.DeleteArtifact(context.Background(), 7))
	var ae *APIError
	require.ErrorAs(t, c.DeleteArtifact(context.Background(), 8), &ae)
	assert.Equal(t, "ARTIFACT_IN_USE", ae.Code)
}

func TestDeleteCampaign(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/admin/campaigns/3":
			_, _ = w.Write([]byte(`{"isSuccess":true,"code":"OK","data":null}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/admin/campaigns/4":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"isSuccess":false,"code":"CAMPAIGN_NOT_FOUND","message":"없음"}`))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL, Token: "tok"}
	require.NoError(t, c.DeleteCampaign(context.Background(), 3))
	var ae *APIError
	require.ErrorAs(t, c.DeleteCampaign(context.Background(), 4), &ae)
	assert.Equal(t, "CAMPAIGN_NOT_FOUND", ae.Code)
}

func TestTargetVehicleCount(t *testing.T) {
	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/admin/campaigns/target-vehicle-count", r.URL.Path)
		got = r.URL.Query()
		_, _ = w.Write([]byte(`{"isSuccess":true,"code":"OK","data":{"vehicleCount":530}}`))
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL, Token: "tok"}

	n, err := c.TargetVehicleCount(context.Background(), Target{Model: "PORTER", HWVersions: []string{"HW1", "HW2"},
		Regions: []string{"Seoul,KR"}, CurrentVersionMin: "1.0.0"})
	require.NoError(t, err)
	assert.Equal(t, int64(530), n)
	assert.Equal(t, url.Values{"model": {"PORTER"}, "hwVersions": {"HW1", "HW2"}, "regions": {"Seoul,KR"}}, got,
		"목록은 값마다 반복해 보내고 쉼표가 든 값은 그대로, 서버가 보지 않는 버전 조건은 보내지 않는다")

	_, err = c.TargetVehicleCount(context.Background(), Target{Model: " "})
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNoTargetCountAPI)
}

func TestTargetVehicleCountClassifiesFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		code   string
		want   error // nil이면 기다리면 풀릴 수 있는 실패
	}{
		"경로 없음 404":               {http.StatusNotFound, "RESOURCE_NOT_FOUND", ErrNoTargetCountAPI},
		"v2.8.0 전 캠페인 상세로 읽은 400": {http.StatusBadRequest, "INVALID_INPUT", ErrNoTargetCountAPI},
		"권한 없음 403":               {http.StatusForbidden, "FORBIDDEN", ErrTargetCountRefused},
		"요청 과다 429":               {http.StatusTooManyRequests, "TOO_MANY_REQUESTS", nil},
		"서버 오류 500":               {http.StatusInternalServerError, "INTERNAL_ERROR", nil},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, `{"isSuccess":false,"code":%q,"message":"x"}`, tc.code)
			}))
			defer srv.Close()
			_, err := Client{BaseURL: srv.URL, Token: "tok"}.TargetVehicleCount(context.Background(), Target{Model: "PORTER"})
			var ae *APIError
			require.ErrorAs(t, err, &ae, "서버 응답을 남긴다")
			for _, sentinel := range []error{ErrNoTargetCountAPI, ErrTargetCountRefused} {
				assert.Equal(t, sentinel == tc.want, errors.Is(err, sentinel), sentinel.Error())
			}
		})
	}
}
