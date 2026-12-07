package ghcr

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLatest(t *testing.T) {
	assert.Equal(t, "1.10.0", Latest([]string{"1.2.0", "sha-abc", "1.10.0", "1.9.9", "latest", "v2.0.0"}))
	assert.Equal(t, "", Latest([]string{"sha-abc", "latest"}))
}

func TestLatestVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			assert.Equal(t, "repository:orbit-cloud-labs/orbit-vehicle-agent:pull", r.URL.Query().Get("scope"))
			_, _ = w.Write([]byte(`{"token":"t1"}`))
		case "/v2/orbit-cloud-labs/orbit-vehicle-agent/tags/list":
			assert.Equal(t, "Bearer t1", r.Header.Get("Authorization"))
			_, _ = w.Write([]byte(`{"tags":["1.0.0","sha-1","1.1.0"]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	got, err := Client{BaseURL: srv.URL}.LatestVersion(context.Background(), "ghcr.io/orbit-cloud-labs/orbit-vehicle-agent")
	require.NoError(t, err)
	assert.Equal(t, "1.1.0", got)

	_, err = Client{BaseURL: srv.URL}.LatestVersion(context.Background(), "docker.io/x/y")
	assert.Error(t, err)
}
