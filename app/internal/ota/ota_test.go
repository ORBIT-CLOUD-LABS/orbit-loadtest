package ota

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDeleteVehicles(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch strings.TrimPrefix(r.URL.Path, "/api/v1/admin/vehicles/") {
		case "gone":
			w.WriteHeader(http.StatusNotFound)
		case "bad":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	res := Client{BaseURL: srv.URL + "/", Token: "tok"}.DeleteVehicles(context.Background(), []string{"a", "b", "gone", "bad"})
	assert.Equal(t, 2, res.Deleted)
	assert.Equal(t, 1, res.Missing)
	assert.Equal(t, []string{"bad HTTP 500"}, res.Failed)
	assert.Equal(t, "서버 삭제 2, 이미 없음 1, 실패 1 (bad HTTP 500)", res.Summary())

	res = Client{BaseURL: srv.URL, Token: "wrong"}.DeleteVehicles(context.Background(), []string{"a"})
	assert.Equal(t, []string{"a HTTP 401"}, res.Failed)
}
