package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/proc"
)

// tunnelPoll은 터널이 열렸는지 로컬 포트를 두드려 보는 간격이다.
const tunnelPoll = 100 * time.Millisecond

// Tunnel은 ssh -L로 연 로컬 포트 전달이다. 이 컴퓨터의 LocalAddr로 붙으면 Host 쪽 주소로 이어진다.
// 다 쓰면 Close로 닫는다.
type Tunnel struct {
	// LocalAddr는 전달을 받는 이 컴퓨터의 주소(127.0.0.1:<포트>)다.
	LocalAddr string

	host   string
	cmd    *exec.Cmd
	stderr bytes.Buffer
	done   chan struct{}
	err    error
	closer sync.Once
}

// Forward는 Host에 ssh로 붙어 remoteAddr(Host 쪽에서 본 주소, 예: 127.0.0.1:8740)를 이 컴퓨터의 빈 로컬
// 포트로 전달한다. 접속은 Run과 같은 키·옵션을 쓰고, 연결 나눠 쓰기는 쓰지 않는다(전달이 공유 연결에 걸리면
// 공유 연결이 끝날 때 함께 끊긴다). 로컬 포트가 열릴 때까지 기다린다.
func (s SSH) Forward(ctx context.Context, remoteAddr string) (*Tunnel, error) {
	if s.Host == "" {
		return nil, errors.New("ssh host is empty")
	}
	local, err := freeLocalAddr()
	if err != nil {
		return nil, err
	}
	t := &Tunnel{LocalAddr: local, host: s.Host, done: make(chan struct{})}
	// 터널은 요청 하나보다 오래 살아 ctx에 묶지 않는다. Close로 끝낸다.
	t.cmd = proc.Command("ssh", forwardArgs(s.Host, local, remoteAddr)...)
	t.cmd.Stderr = &t.stderr
	if err := t.cmd.Start(); err != nil {
		return nil, fmt.Errorf("ssh %s 터널: %w", s.Host, err)
	}
	go func() {
		t.err = t.cmd.Wait()
		close(t.done)
	}()
	if err := t.waitReady(ctx); err != nil {
		t.Close()
		return nil, err
	}
	return t, nil
}

func forwardArgs(host, local, remoteAddr string) []string {
	return slices.Concat(
		[]string{"-N",
			// 로컬 포트를 못 열면 터널 없이 붙어 있지 않고 끝낸다.
			"-o", "ExitOnForwardFailure=yes",
			// 노트북이 잠들었다 깨는 등으로 끊긴 연결을 1분 30초 안에 알아채고 끝낸다.
			"-o", "ServerAliveInterval=30", "-o", "ServerAliveCountMax=3",
			"-o", "ControlMaster=no", "-o", "ControlPath=none",
		},
		baseOpts,
		[]string{"-L", local + ":" + remoteAddr, host},
	)
}

// freeLocalAddr는 지금 비어 있는 127.0.0.1 포트다.
func freeLocalAddr() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	addr := ln.Addr().String()
	return addr, ln.Close()
}

// waitReady는 ssh가 로컬 포트를 열 때까지 기다린다. ssh가 먼저 끝나면 그 이유를 돌려준다.
func (t *Tunnel) waitReady(ctx context.Context) error {
	tick := time.NewTicker(tunnelPoll)
	defer tick.Stop()
	for {
		if c, err := net.DialTimeout("tcp", t.LocalAddr, tunnelPoll); err == nil {
			_ = c.Close()
			return nil
		}
		select {
		case <-t.done:
			return t.exitError()
		case <-ctx.Done():
			return fmt.Errorf("ssh %s 터널: %w", t.host, ctx.Err())
		case <-tick.C:
		}
	}
}

func (t *Tunnel) exitError() error {
	msg := strings.TrimSpace(t.stderr.String())
	if t.err == nil {
		return fmt.Errorf("ssh %s 터널이 끝났습니다: %s", t.host, msg)
	}
	return fmt.Errorf("ssh %s 터널: %w: %s", t.host, t.err, msg)
}

// Done은 ssh가 끝나면(끊김, Close) 닫힌다.
func (t *Tunnel) Done() <-chan struct{} { return t.done }

// Alive면 ssh가 아직 돌고 있다.
func (t *Tunnel) Alive() bool {
	select {
	case <-t.done:
		return false
	default:
		return true
	}
}

// Close는 ssh를 끝내고 끝날 때까지 기다린다. 여러 번 불러도 된다.
func (t *Tunnel) Close() {
	t.closer.Do(func() {
		if t.Alive() {
			_ = t.cmd.Process.Kill()
		}
		<-t.done
	})
}
