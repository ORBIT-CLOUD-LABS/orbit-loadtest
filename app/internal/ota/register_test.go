package ota

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegisterArtifactSendsMultipart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "SONATA-1.1.0.bin")
	require.NoError(t, os.WriteFile(path, []byte("firmware-bytes"), 0o644))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/admin/artifacts", r.URL.Path)
		require.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		require.NoError(t, r.ParseMultipartForm(1<<20))
		if r.FormValue("version") == "9.9.9" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"isSuccess":false,"code":"SIGNATURE_INVALID","message":"서명 불일치"}`))
			return
		}
		assert.Equal(t, "SONATA", r.FormValue("model"))
		assert.Equal(t, "1.1.0", r.FormValue("version"))
		assert.Equal(t, "v1", r.FormValue("keyId"))
		assert.Equal(t, "sig==", r.FormValue("signature"))
		assert.Equal(t, "abc", r.FormValue("sha256"))
		f, h, err := r.FormFile("file")
		require.NoError(t, err)
		b, _ := io.ReadAll(f)
		assert.Equal(t, "SONATA-1.1.0.bin", h.Filename)
		assert.Equal(t, "firmware-bytes", string(b))
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"isSuccess":true,"data":{"artifactId":12}}`))
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL, Token: "tok"}
	a := NewArtifact{Path: path, Model: "SONATA", Version: "1.1.0", SHA256: "abc", KeyID: "v1", Signature: "sig=="}

	id, err := c.RegisterArtifact(context.Background(), a)
	require.NoError(t, err)
	assert.Equal(t, int64(12), id)

	a.Version = "9.9.9"
	_, err = c.RegisterArtifact(context.Background(), a)
	var ae *APIError
	require.True(t, errors.As(err, &ae))
	assert.Equal(t, "SIGNATURE_INVALID", ae.Code)

	a.Path = filepath.Join(t.TempDir(), "none.bin")
	_, err = c.RegisterArtifact(context.Background(), a)
	assert.Error(t, err)
}
