package grafana

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderPanel(t *testing.T) {
	png := append([]byte(nil), pngSignature...)
	png = append(png, "body"...)
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		got = r.Method + " " + r.URL.RequestURI()
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	defer srv.Close()

	data, err := Client{BaseURL: srv.URL, Token: "tok"}.RenderPanel(context.Background(), "orbit-server", 23, time.UnixMilli(1000), time.UnixMilli(61000))
	require.NoError(t, err)
	assert.Equal(t, png, data)
	assert.Equal(t, "GET /render/d-solo/orbit-server/x?from=1000&height=500&panelId=23&to=61000&tz=Asia%2FSeoul&width=1000", got)
}

func TestRenderPanelRejectsNonPNG(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>login</html>"))
	}))
	defer srv.Close()

	_, err := Client{BaseURL: srv.URL, Token: "tok"}.RenderPanel(context.Background(), "orbit-server", 23, time.UnixMilli(1000), time.UnixMilli(2000))
	assert.ErrorContains(t, err, "PNG가 아닌 응답")
}

func TestRenderPanelErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Rendering failed", http.StatusInternalServerError)
	}))
	defer srv.Close()

	_, err := Client{BaseURL: srv.URL, Token: "tok"}.RenderPanel(context.Background(), "adwc4tx", 35, time.UnixMilli(1000), time.UnixMilli(2000))
	assert.ErrorContains(t, err, "500")
}

func TestPanelPath(t *testing.T) {
	assert.Equal(t, "/d/adwc4tx?from=1000&to=2000&viewPanel=35", PanelPath("adwc4tx", 35, time.UnixMilli(1000), time.UnixMilli(2000)))
}
