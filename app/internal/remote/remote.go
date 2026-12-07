// Package remote는 io에서 셸 스크립트를 실행한다. 접속은 Mac의 ssh와 지금 쓰는
// Vault SSH 인증서를 그대로 쓰고, 연결 하나를 여러 호출이 나눠 쓴다.
package remote

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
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
	return []string{
		"-T",
		"-o", "BatchMode=yes",
		"-o", "ControlMaster=auto",
		"-o", "ControlPath=~/.ssh/orbit-loadtest-%C",
		"-o", "ControlPersist=120",
		s.Host,
		"sh", "-s",
	}
}

func (s SSH) command(ctx context.Context, script string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "ssh", s.sshArgs()...)
	cmd.Stdin = strings.NewReader(script)
	return cmd
}

// Run은 Runner를 구현한다.
func (s SSH) Run(ctx context.Context, script string) (string, error) {
	if s.Host == "" {
		return "", fmt.Errorf("ssh host is empty")
	}
	var stdout, stderr bytes.Buffer
	cmd := s.command(ctx, script)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("ssh %s: %w: %s", s.Host, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// Stream은 Runner를 구현한다.
func (s SSH) Stream(ctx context.Context, script string, onLine func(string)) error {
	if s.Host == "" {
		return fmt.Errorf("ssh host is empty")
	}
	cmd := s.command(ctx, script)
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("ssh %s: %w", s.Host, err)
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
		return fmt.Errorf("ssh %s: %w", s.Host, err)
	}
	return nil
}

// Quote는 s를 sh 작은따옴표 문자열로 만든다.
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
