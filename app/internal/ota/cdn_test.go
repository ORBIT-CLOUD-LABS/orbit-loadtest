package ota

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEdgePurges(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Cdn-Token") != "edge" || r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		require.Equal(t, "/api/v1/internal/cdn/purges", r.URL.Path)
		if !r.URL.Query().Has("after") {
			_, _ = w.Write([]byte(`{"isSuccess":true,"data":{"lastId":12,"paths":[]}}`))
			return
		}
		assert.Equal(t, "12", r.URL.Query().Get("after"))
		_, _ = w.Write([]byte(`{"isSuccess":true,"data":{"lastId":13,"paths":["/firmware/SONATA/1.0.1/firmware.bin"]}}`))
	}))
	defer srv.Close()
	c := EdgeClient{BaseURL: srv.URL, Token: "edge"}

	p, err := c.Purges(context.Background(), -1)
	require.NoError(t, err)
	assert.Equal(t, Purges{LastID: 12, Paths: []string{}}, p)
	p, err = c.Purges(context.Background(), 12)
	require.NoError(t, err)
	assert.Equal(t, Purges{LastID: 13, Paths: []string{"/firmware/SONATA/1.0.1/firmware.bin"}}, p)

	_, err = EdgeClient{BaseURL: srv.URL, Token: "wrong"}.Purges(context.Background(), -1)
	var ae *APIError
	require.True(t, errors.As(err, &ae))
	assert.Equal(t, http.StatusUnauthorized, ae.Status)
}
