//go:build windows

package remote

import "os/exec"

// killGroupOnCancel은 Windows에서는 아무것도 하지 않는다. Local은 io(Linux)에서 도는 실행 서버가 쓴다.
func killGroupOnCancel(*exec.Cmd) {}
