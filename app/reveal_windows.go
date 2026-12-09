//go:build windows

package main

import (
	"os/exec"
	"path/filepath"
)

// reveal은 탐색기를 열어 path를 골라 둔다. explorer는 성공해도 종료 코드 1을
// 돌려줄 때가 있어 시작만 본다.
func reveal(path string) error {
	return exec.Command("explorer", "/select,", filepath.Clean(path)).Start()
}
