package query

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunGrafanaSendsGetWithToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "Bearer viewer-token", r.Header.Get("Authorization"))
		assert.Equal(t, "/api/search", r.URL.Path)
		assert.Equal(t, "ota", r.URL.Query().Get("query"))
		_, _ = w.Write([]byte(`[{"uid":"orbit-ota"}]`))
	}))
	defer srv.Close()

	r := Runner{Config: Config{Grafana: GrafanaConfig{URL: srv.URL + "/", Token: "viewer-token"}}}
	out, err := r.Run(context.Background(), Request{Kind: KindGrafana, Path: "/api/search?query=ota"})
	require.NoError(t, err)
	assert.JSONEq(t, `[{"uid":"orbit-ota"}]`, string(out))
}

func TestRunSearchUsesReadOnlyAccount(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		user, pass, ok := r.BasicAuth()
		assert.True(t, ok)
		assert.Equal(t, "reader", user)
		assert.Equal(t, "pw", pass)
		assert.Equal(t, "/orbit-k8s-*/_search", r.URL.Path)
		assert.Equal(t, "level:ERROR", r.URL.Query().Get("q"))
		assert.Equal(t, "20", r.URL.Query().Get("size"))
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"denied"}`))
	}))
	defer srv.Close()

	r := Runner{Config: Config{Elasticsearch: ElasticsearchConfig{URL: srv.URL, Username: "reader", Password: "pw"}}}
	out, err := r.Run(context.Background(), Request{Kind: KindSearch, Index: "orbit-k8s-*", Query: "level:ERROR", Size: 20})
	assert.ErrorContains(t, err, "HTTP 403")
	assert.Contains(t, string(out), "denied", "오류 본문도 돌려줘 이유를 볼 수 있게 한다")
}

func TestRunRefusesWhenNotConfigured(t *testing.T) {
	for _, req := range []Request{{Kind: KindGrafana}, {Kind: KindSearch}, {Kind: KindAstra, Remote: []string{"kubectl"}}} {
		_, err := Runner{}.Run(context.Background(), req)
		assert.ErrorIs(t, err, errNotConfigured)
	}
}

func TestRunAstraCallsSSHWithFixedKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("echo로 ssh를 흉내 낸다")
	}
	astra := AstraConfig{Host: "astra", User: "orbit-query", IdentityFile: "/etc/orbit-query/astra_ed25519", KnownHostsFile: "/etc/orbit-query/known_hosts"}
	var gotName string
	r := Runner{
		Config: Config{Astra: astra},
		Command: func(ctx context.Context, name string, args ...string) *exec.Cmd {
			gotName = name
			return exec.CommandContext(ctx, "echo", args...)
		},
	}
	out, err := r.Run(context.Background(), Request{Kind: KindAstra, Remote: []string{"kubectl", "get", "pods"}})
	require.NoError(t, err)
	assert.Equal(t, "ssh", gotName)
	assert.Equal(t, "-F none -i /etc/orbit-query/astra_ed25519 -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=yes "+
		"-o UserKnownHostsFile=/etc/orbit-query/known_hosts -o ConnectTimeout=10 orbit-query@astra -- kubectl get pods\n", string(out))
}

func TestLoadConfigRejectsReadableByOthers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("파일 권한 비트가 없다")
	}
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"grafana":{"url":"http://g","token":"t"}}`), 0o640))
	_, err := LoadConfig(path)
	assert.ErrorContains(t, err, "0600")

	require.NoError(t, os.Chmod(path, 0o600))
	c, err := LoadConfig(path)
	require.NoError(t, err)
	assert.Equal(t, "http://g", c.Grafana.URL)
	assert.Equal(t, []string{"t", ""}, c.Secrets())
}
