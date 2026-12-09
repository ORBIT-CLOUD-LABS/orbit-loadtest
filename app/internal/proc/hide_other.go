//go:build !windows

package proc

import "os/exec"

func hide(*exec.Cmd) {}

// NoConsole은 Windows에서만 뜻이 있다.
func NoConsole(*exec.Cmd) {}
