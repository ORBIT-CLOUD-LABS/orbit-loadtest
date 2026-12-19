//go:build !windows

package remote

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 현황 읽기가 틱 제한 시간에 끊기면 sh가 띄운 docker 명령도 함께 멈춰야 한다(#186).
// sleep이 docker 명령 자리이고, 출력 파이프를 쥔 채 오래 돈다.
func TestLocalRunTimeoutKillsChildProcesses(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	script := "sleep 60 &\necho $! > " + Quote(pidFile) + "\nwait\n"
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	began := time.Now()
	_, err := Local{}.Run(ctx, script)
	took := time.Since(began)

	require.Error(t, err)
	assert.Less(t, took, localWaitDelay, "하위 프로세스가 출력 파이프를 쥐고 남으면 WaitDelay까지 기다린다")
	raw, err := os.ReadFile(pidFile)
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	require.NoError(t, err)
	assert.Eventually(t, func() bool {
		return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	}, 2*time.Second, 20*time.Millisecond, "sh가 띄운 프로세스 %d가 남았다", pid)
}
