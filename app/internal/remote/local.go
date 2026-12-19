package remote

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/proc"
)

// Local은 이 호스트의 sh로 스크립트를 실행하는 Runner다. io 안에서 도는 실행 서버가
// SSH 없이 docker 등을 부를 때 쓴다. 스크립트는 SSH와 같게 표준 입력으로 넘긴다.
type Local struct{}

// localWaitDelay는 ctx가 끝나 sh와 그 하위 프로세스를 죽인 뒤 출력 파이프가 닫히기를 기다리는 시간이다.
const localWaitDelay = 5 * time.Second

func (Local) command(ctx context.Context, script string) *exec.Cmd {
	cmd := proc.CommandContext(ctx, "sh", "-s")
	cmd.Stdin = strings.NewReader(script)
	killGroupOnCancel(cmd)
	// 그룹을 벗어난 프로세스(setsid 등)가 출력 파이프를 쥐고 있어도 Wait가 끝나게 한다.
	cmd.WaitDelay = localWaitDelay
	return cmd
}

// Run은 Runner를 구현한다.
func (l Local) Run(ctx context.Context, script string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := l.command(ctx, script)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("local: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// Stream은 Runner를 구현한다.
func (l Local) Stream(ctx context.Context, script string, onLine func(string)) error {
	if err := streamLines(ctx, l.command(ctx, script), onLine); err != nil {
		return fmt.Errorf("local: %w", err)
	}
	return nil
}
