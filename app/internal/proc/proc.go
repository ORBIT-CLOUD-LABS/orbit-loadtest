// Package proc는 앱이 띄우는 명령(ssh, ssh-keygen 등)을 만든다. Windows에서는
// 창 없는 앱이 콘솔 명령을 띄우면 명령마다 검은 창이 떴다 사라지므로 창을 숨긴다.
package proc

import (
	"context"
	"os/exec"
)

// Command는 exec.Command에 OS별 설정을 붙인다.
func Command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	hide(cmd)
	return cmd
}

// CommandContext는 exec.CommandContext에 OS별 설정을 붙인다.
func CommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	hide(cmd)
	return cmd
}
