package discord

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSend(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/webhooks/1/secret", r.URL.Path)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&got))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	require.NoError(t, Webhook{URL: srv.URL + "/api/webhooks/1/secret"}.Send(context.Background(), "회차 3 합격 @everyone"))
	assert.Equal(t, "회차 3 합격 @everyone", got["content"])
	assert.Equal(t, map[string]any{"parse": []any{}}, got["allowed_mentions"])
}

func TestSendTruncates(t *testing.T) {
	var content string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Content string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		content = body.Content
	}))
	defer srv.Close()

	require.NoError(t, Webhook{URL: srv.URL}.Send(context.Background(), strings.Repeat("가", MaxContent+10)))
	assert.Equal(t, MaxContent, utf8.RuneCountInString(content))
	assert.True(t, strings.HasSuffix(content, "…"))
}

func TestSendErrorHidesURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unknown webhook", http.StatusNotFound)
	}))
	defer srv.Close()

	err := Webhook{URL: srv.URL + "/api/webhooks/1/secret"}.Send(context.Background(), "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "404")
	assert.NotContains(t, err.Error(), "secret")

	srv.Close()
	err = Webhook{URL: srv.URL + "/api/webhooks/1/secret"}.Send(context.Background(), "x")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret")

	assert.ErrorIs(t, Webhook{}.Send(context.Background(), "x"), ErrNoURL)
}
