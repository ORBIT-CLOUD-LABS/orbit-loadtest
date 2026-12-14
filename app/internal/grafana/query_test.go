package grafana

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPromInstantAndMsearch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/api/datasources/proxy/uid/prometheus/api/v1/query":
			require.NoError(t, r.ParseForm())
			assert.Equal(t, "up", r.PostForm.Get("query"))
			assert.Equal(t, "1765000000", r.PostForm.Get("time"))
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"a"},"value":[1765000000,"3"]},{"metric":{},"value":[1765000000,"NaN"]}]}}`))
		case "/api/datasources/proxy/uid/efk-k8s/_msearch":
			body, _ := io.ReadAll(r.Body)
			lines := strings.Split(strings.TrimSpace(string(body)), "\n")
			assert.Len(t, lines, 4)
			assert.Contains(t, lines[0], `"index":"orbit-k8s-*"`)
			assert.Equal(t, "application/x-ndjson", r.Header.Get("Content-Type"))
			_, _ = w.Write([]byte(`{"responses":[{"hits":{}},{"hits":{}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL, Token: "tok"}
	res, err := c.PromInstant(context.Background(), "up", time.Unix(1765000000, 0))
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, 3.0, res[0].Value)
	out, err := c.Msearch(context.Background(), "orbit-k8s-*", []any{map[string]any{"size": 0}, map[string]any{"size": 0}})
	require.NoError(t, err)
	assert.Len(t, out, 2)
}
