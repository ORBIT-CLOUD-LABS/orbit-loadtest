//go:build windows

package proc

import (
	"os/exec"
	"syscall"
)

// createNoWindow는 콘솔 명령을 콘솔 창 없이 띄운다(CREATE_NO_WINDOW).
const createNoWindow = 0x08000000

func hide(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// detachedProcess는 콘솔 없이 띄운다(DETACHED_PROCESS). CREATE_NO_WINDOW와 함께 쓰지 않는다.
const detachedProcess = 0x00000008

// NoConsole은 명령을 콘솔 없이 띄운다. 콘솔에서 입력을 기다리는 명령이 멈추지 않게 한다.
func NoConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: detachedProcess}
}
