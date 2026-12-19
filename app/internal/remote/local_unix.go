//go:build !windows

package remote

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// killGroupOnCancel은 sh를 새 프로세스 그룹으로 띄우고, ctx가 끝나면 그룹 전체를 죽이게 한다.
// sh만 죽이면 sh가 띄운 docker 명령(docker ps, docker run 등)이 남아 끝까지 돈다.
func killGroupOnCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// 음수 PID는 그 프로세스 그룹 전체다. 그룹 머리(sh)의 PID가 그룹 번호다.
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			// 그룹이 이미 끝났다. 기본 Cancel(Process.Kill)처럼 알려, 정상으로 끝난 명령을 실패로 만들지 않는다.
			return os.ErrProcessDone
		}
		return err
	}
}
