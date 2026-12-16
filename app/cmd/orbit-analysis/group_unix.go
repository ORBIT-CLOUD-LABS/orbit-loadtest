//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

// ownGroup은 Claude를 새 프로세스 그룹으로 띄우고, 끝낼 때 그룹 전체(Claude가 띄운 조회 명령 포함)를 끝낸다.
// 자식이 출력(소켓)을 쥔 채 남아 제한 시간 뒤에도 끝나지 않는 일을 막는다.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
