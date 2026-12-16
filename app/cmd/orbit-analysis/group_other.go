//go:build !unix

package main

import "os/exec"

// ownGroup은 io(Linux)에서만 뜻이 있다.
func ownGroup(*exec.Cmd) {}
