package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/firmware"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizePartsAlwaysReadsIO(t *testing.T) {
	assert.Equal(t, fleet.AllParts, normalizeParts(nil))
	assert.Equal(t, []string{fleet.PartIO, fleet.PartVehicles}, normalizeParts([]string{"vehicles", "nope"}))
}

func TestGitHubLogin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer pat" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"login":"hyn128"}`))
	}))
	defer srv.Close()
	old := githubAPI
	githubAPI = srv.URL
	defer func() { githubAPI = old }()
	login, err := githubLogin(context.Background(), srv.Client(), "pat")
	require.NoError(t, err)
	assert.Equal(t, "hyn128", login)
	_, err = githubLogin(context.Background(), srv.Client(), "bad")
	assert.Error(t, err)
}

func TestDeleteFirmwareFilesUpdatesCSV(t *testing.T) {
	dir := t.TempDir()
	files, err := firmware.Generate(firmware.Request{Models: []string{"SEDAN"}, Versions: []string{"1.0.0", "1.0.1"}, SizeMB: 1, Dir: dir}, nil)
	require.NoError(t, err)
	n, err := (&App{}).DeleteFirmwareFiles(files[:1])
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	_, err = os.Stat(files[0].Path)
	assert.True(t, os.IsNotExist(err))
	rest, err := firmware.ReadCSV(filepath.Join(dir, "firmware.csv"))
	require.NoError(t, err)
	require.Len(t, rest, 1)
	assert.Equal(t, "1.0.1", rest[0].Version)
}

func TestDeleteCampaignError(t *testing.T) {
	if got := deleteCampaignError(&ota.APIError{Status: 404, Code: "CAMPAIGN_NOT_FOUND"}); got != "서버에 없습니다(이미 지워짐)" {
		t.Fatalf("not found = %q", got)
	}
	if got := deleteCampaignError(&ota.APIError{Status: 405}); !strings.Contains(got, "캠페인 삭제 API") {
		t.Fatalf("405 = %q", got)
	}
}
