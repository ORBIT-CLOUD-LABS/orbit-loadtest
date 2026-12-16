//go:build !windows

package remote

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeSSHEnv가 있으면 테스트 바이너리가 ssh 대신 돈다. listen이면 -L의 로컬 포트를 열고 기다리고,
// fail이면 접속 실패처럼 끝난다.
const fakeSSHEnv = "REMOTE_FAKE_SSH"

func TestMain(m *testing.M) {
	switch os.Getenv(fakeSSHEnv) {
	case "":
		os.Exit(m.Run())
	case "fail":
		fmt.Fprintln(os.Stderr, "orbit@io: Permission denied (publickey).")
		os.Exit(255)
	case "listen":
		fakeListen(os.Args[1:])
	}
}

// fakeListen은 -L <로컬 주소>:<원격 주소>의 로컬 주소를 열고 붙는 연결을 받기만 한다.
func fakeListen(args []string) {
	for i, a := range args {
		if a != "-L" || i+1 >= len(args) {
			continue
		}
		parts := strings.SplitN(args[i+1], ":", 3)
		ln, err := net.Listen("tcp", parts[0]+":"+parts[1])
		if err != nil {
			os.Exit(1)
		}
		for {
			c, err := ln.Accept()
			if err != nil {
				os.Exit(1)
			}
			_ = c.Close()
		}
	}
	os.Exit(2)
}

// useFakeSSH는 PATH 앞에 테스트 바이너리를 ssh라는 이름으로 둔다.
func useFakeSSH(t *testing.T, mode string) {
	exe, err := os.Executable()
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.Symlink(exe, filepath.Join(dir, "ssh")))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(fakeSSHEnv, mode)
}

func TestForwardOpensLocalPortAndCloses(t *testing.T) {
	useFakeSSH(t, "listen")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tun, err := SSH{Host: "orbit@io"}.Forward(ctx, "/run/orbit-runserver/api.sock")
	require.NoError(t, err)
	assert.True(t, tun.Alive())
	c, err := net.Dial("tcp", tun.LocalAddr)
	require.NoError(t, err, "로컬 포트로 붙는다")
	_ = c.Close()

	tun.Close()
	tun.Close()
	assert.False(t, tun.Alive(), "Close 뒤에는 ssh가 끝나 있다")
}

func TestForwardReportsSSHFailure(t *testing.T) {
	useFakeSSH(t, "fail")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := SSH{Host: "orbit@io"}.Forward(ctx, "127.0.0.1:8740")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Permission denied", "ssh가 남긴 이유를 그대로 보인다")
}

func TestForwardNeedsHost(t *testing.T) {
	_, err := SSH{}.Forward(context.Background(), "127.0.0.1:8740")
	assert.Error(t, err)
}

func TestForwardArgsSkipSharedConnection(t *testing.T) {
	args := forwardArgs("orbit@io", "127.0.0.1:5000", "127.0.0.1:8740")
	assert.Equal(t, []string{"-L", "127.0.0.1:5000:127.0.0.1:8740", "orbit@io"}, args[len(args)-3:])
	args = forwardArgs("orbit@io", "127.0.0.1:5000", "/run/orbit-runserver/api.sock")
	assert.Equal(t, []string{"-L", "127.0.0.1:5000:/run/orbit-runserver/api.sock", "orbit@io"}, args[len(args)-3:],
		"유닉스 소켓은 ssh -L <로컬 포트>:<소켓 경로>로 전달한다")
	assert.Contains(t, args, "ControlPath=none", "공유 연결에 전달을 걸지 않는다")
	assert.Contains(t, args, "BatchMode=yes")
}
