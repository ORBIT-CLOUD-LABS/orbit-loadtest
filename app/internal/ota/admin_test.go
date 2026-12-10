package ota

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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
