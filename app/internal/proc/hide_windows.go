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
