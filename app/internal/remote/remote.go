// Package remote는 io에서 셸 스크립트를 실행한다. 앱(SSH)은 Mac의 ssh와 지금 쓰는
// Vault SSH 인증서를 그대로 쓰고, 연결 하나를 여러 호출이 나눠 쓴다.
// io 안에서 도는 실행 서버는 Local로 바로 실행한다.
package remote

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/proc"
)

// Runner는 원격 호스트에서 sh 스크립트를 실행한다.
type Runner interface {
	// Run은 script를 실행하고 표준 출력을 반환한다. 종료 코드가 0이 아니면
	// 표준 에러를 담은 에러를 반환한다.
	Run(ctx context.Context, script string) (string, error)
	// Stream은 script를 실행하며 표준 출력과 표준 에러를 줄 단위로 onLine에
	// 넘긴다. ctx가 취소되면 원격 명령도 끝난다.
	Stream(ctx context.Context, script string, onLine func(string)) error
}

// SSH는 ssh 명령으로 Host에 접속하는 Runner다.
type SSH struct {
	Host string
}

// sshArgs는 연결을 재사용하는 옵션을 붙인다. 현황을 몇 초마다 읽고 띄우기를
// 초마다 보내므로, 매번 새로 접속하면 인증서 확인과 핸드셰이크가 반복된다.
func (s SSH) sshArgs() []string {
	return append(append([]string{"-T"}, controlOpts...), s.Host, "sh", "-s")
}

// baseOpts는 모든 ssh 호출에 붙는 옵션이다.
var baseOpts = []string{
	"-o", "BatchMode=yes",
	"-o", "ConnectTimeout=10",
	// 처음 보는 호스트 키는 받아 known_hosts에 적고, 바뀐 키는 거절한다.
	// BatchMode라 앱에서는 yes를 칠 수 없다.
	"-o", "StrictHostKeyChecking=accept-new",
}

var controlOpts = slices.Concat(baseOpts, muxOpts)

// muxBroken은 공유 연결(master)이 죽고 소켓 파일만 남았을 때 ssh가 내는
// 메시지인지 본다. 이 상태면 소켓을 지울 때까지 매번 실패하거나 공유 없이
// 접속한다.
func muxBroken(stderr string) bool {
	return strings.Contains(stderr, "mux_client") ||
		strings.Contains(stderr, "already exists, disabling multiplexing") ||
		strings.Contains(stderr, "Control socket connect")
}

// resetControl은 남은 공유 연결 소켓을 지운다. 경로는 ssh -G로 %C를 풀어 얻는다.
func (s SSH) resetControl(ctx context.Context) {
	_ = proc.CommandContext(ctx, "ssh", append(append([]string{"-O", "exit"}, controlOpts...), s.Host)...).Run()
	out, err := proc.CommandContext(ctx, "ssh", append(append([]string{"-G"}, controlOpts...), s.Host)...).Output()
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(out), "\n") {
		if path, ok := strings.CutPrefix(line, "controlpath "); ok {
			_ = os.Remove(strings.TrimSpace(path))
		}
	}
}

func (s SSH) command(ctx context.Context, script string) *exec.Cmd {
	cmd := proc.CommandContext(ctx, "ssh", s.sshArgs()...)
	cmd.Stdin = strings.NewReader(script)
	return cmd
}

// Run은 Runner를 구현한다.
func (s SSH) Run(ctx context.Context, script string) (string, error) {
	if s.Host == "" {
		return "", fmt.Errorf("ssh host is empty")
	}
	out, errOut, err := s.run(ctx, script)
	if err != nil && muxBroken(errOut) && ctx.Err() == nil {
		s.resetControl(ctx)
		out, errOut, err = s.run(ctx, script)
	}
	if err != nil {
		return out, fmt.Errorf("ssh %s: %w: %s", s.Host, err, strings.TrimSpace(errOut))
	}
	return out, nil
}

func (s SSH) run(ctx context.Context, script string) (string, string, error) {
	var stdout, stderr bytes.Buffer
	cmd := s.command(ctx, script)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// Stream은 Runner를 구현한다.
func (s SSH) Stream(ctx context.Context, script string, onLine func(string)) error {
	if s.Host == "" {
		return fmt.Errorf("ssh host is empty")
	}
	if err := streamLines(ctx, s.command(ctx, script), onLine); err != nil {
		return fmt.Errorf("ssh %s: %w", s.Host, err)
	}
	return nil
}

// streamLines는 cmd를 실행하며 표준 출력과 표준 에러를 줄 단위로 onLine에 넘긴다.
// ctx가 취소돼 끝난 것은 에러로 보지 않는다.
func streamLines(ctx context.Context, cmd *exec.Cmd, onLine func(string)) error {
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			onLine(sc.Text())
		}
	}()
	err := cmd.Wait()
	pw.Close()
	<-done
	if err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

// Quote는 s를 sh 작은따옴표 문자열로 만든다.
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
