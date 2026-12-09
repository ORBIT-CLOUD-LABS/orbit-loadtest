package main

import (
	"context"
	"os/exec"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/proc"
)

// ClientTool은 앱이 이 컴퓨터에서 부르는 명령 하나와 있는지 여부다.
type ClientTool struct {
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
	OK      bool   `json:"ok"`
	Path    string `json:"path"`
	Version string `json:"version"`
	// Hint는 없을 때 설치하는 방법이다.
	Hint string `json:"hint,omitempty"`
}

// clientTools는 앱이 쓰는 명령이다. io 접속과 공개 키 등록이 이 둘에 달려 있다.
var clientTools = []struct{ name, purpose string }{
	{"ssh", "io 접속"},
	{"ssh-keygen", "공개 키 만들기"},
}

// installHint는 OpenSSH 클라이언트를 설치하는 방법이다.
func installHint(goos string) string {
	if goos == "windows" {
		return "Windows 설정 → 시스템 → 선택적 기능 → 기능 추가에서 'OpenSSH 클라이언트'를 설치한 뒤 앱을 다시 켭니다"
	}
	return "macOS에 기본으로 들어 있습니다. 없으면 터미널에서 xcode-select --install을 실행합니다"
}

// CheckClients는 앱이 쓰는 명령(ssh, ssh-keygen)이 이 컴퓨터에 있는지와 버전을 본다.
func (a *App) CheckClients() []ClientTool {
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	return checkClients(exec.LookPath, func(name string) string {
		// ssh -V는 버전을 표준 에러에 찍는다. ssh-keygen은 버전 옵션이 없어 경로만 본다.
		if name != "ssh" {
			return ""
		}
		out, _ := proc.CommandContext(ctx, name, "-V").CombinedOutput()
		return strings.TrimSpace(string(out))
	}, goruntime.GOOS)
}

func checkClients(lookPath func(string) (string, error), version func(string) string, goos string) []ClientTool {
	out := make([]ClientTool, 0, len(clientTools))
	for _, t := range clientTools {
		c := ClientTool{Name: t.name, Purpose: t.purpose}
		if p, err := lookPath(t.name); err == nil {
			c.OK, c.Path, c.Version = true, p, version(t.name)
		} else {
			c.Hint = installHint(goos)
		}
		out = append(out, c)
	}
	return out
}
