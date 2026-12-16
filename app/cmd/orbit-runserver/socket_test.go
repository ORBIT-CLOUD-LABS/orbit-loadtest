//go:build !windows

package main

import (
	"context"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// socketDir은 소켓 경로 길이 제한(macOS 104바이트) 안에 드는 임시 폴더다.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "rs")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestListenSocketOpensOnlyToGroup(t *testing.T) {
	u, err := user.Current()
	require.NoError(t, err)
	g, err := user.LookupGroupId(u.Gid)
	require.NoError(t, err)
	path := filepath.Join(socketDir(t), "api.sock")

	ln, err := listenSocket(path, g.Name)
	require.NoError(t, err)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })}
	go srv.Serve(ln)
	defer srv.Close()

	st, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, fs.ModeSocket, st.Mode().Type())
	assert.Equal(t, fs.FileMode(0o660), st.Mode().Perm(), "소유자·그룹만 붙는다(다른 계정은 쓰기 권한이 없어 거부)")
	assert.Equal(t, u.Gid, strconv.Itoa(int(st.Sys().(*syscall.Stat_t).Gid)))

	hc := http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
	res, err := hc.Get("http://runserver/v1/health")
	require.NoError(t, err)
	res.Body.Close()
	assert.Equal(t, http.StatusNoContent, res.StatusCode)
}

func TestListenSocketReplacesStaleSocket(t *testing.T) {
	path := filepath.Join(socketDir(t), "api.sock")
	old, err := net.Listen("unix", path)
	require.NoError(t, err)
	// 죽은 서버가 남긴 소켓 파일처럼 지우지 않고 닫는다
	old.(*net.UnixListener).SetUnlinkOnClose(false)
	require.NoError(t, old.Close())

	ln, err := listenSocket(path, "")
	require.NoError(t, err)
	ln.Close()
}

func TestListenSocketKeepsOtherFiles(t *testing.T) {
	path := filepath.Join(socketDir(t), "api.sock")
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
	_, err := listenSocket(path, "")
	assert.ErrorContains(t, err, "소켓이 아닌 파일")
	_, err = os.Stat(path)
	assert.NoError(t, err, "소켓이 아닌 파일은 지우지 않는다")

	_, err = listenSocket(filepath.Join(socketDir(t), "b.sock"), "no-such-group-orbit")
	assert.ErrorContains(t, err, "-socket-group")
}
