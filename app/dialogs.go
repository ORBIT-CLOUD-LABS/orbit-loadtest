package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/sshkey"
)

// ---- Finder 창 ----

// dirOf는 Finder 창이 처음 열릴 폴더다. 파일 경로면 그 폴더, 없으면 빈 값이다.
func dirOf(path string) string {
	if path == "" {
		return ""
	}
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		return path
	}
	if d := filepath.Dir(path); d != "." {
		if _, err := os.Stat(d); err == nil {
			return d
		}
	}
	return ""
}

// ChooseFile은 파일 하나를 고르는 Finder 창을 띄운다. 취소하면 빈 문자열이다.
func (a *App) ChooseFile(title, current string) (string, error) {
	return runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{Title: title, DefaultDirectory: dirOf(current)})
}

// ChooseDir는 폴더를 고르는 Finder 창을 띄운다. 취소하면 빈 문자열이다.
func (a *App) ChooseDir(title, current string) (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: title, DefaultDirectory: dirOf(current), CanCreateDirectories: true,
	})
}

// ExportFirmwareCSV는 펌웨어를 만든 폴더의 firmware.csv(서명 포함)를 Finder에서 고른
// 곳에 저장한다. madeFile은 이번에 만든 파일 하나의 경로다. 취소하면 빈 문자열이다.
func (a *App) ExportFirmwareCSV(madeFile string) (string, error) {
	src := filepath.Join(filepath.Dir(madeFile), "firmware.csv")
	if madeFile == "" {
		src = filepath.Join(a.config().FirmwareDir, "firmware.csv")
	}
	if _, err := os.Stat(src); err != nil {
		return "", fmt.Errorf("firmware.csv 없음: 펌웨어를 먼저 만들어 주십시오")
	}
	dst, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:            "펌웨어 CSV 저장",
		DefaultDirectory: filepath.Dir(src),
		DefaultFilename:  "firmware-" + time.Now().Format("0102-1504") + ".csv",
		Filters:          []runtime.FileFilter{{DisplayName: "CSV", Pattern: "*.csv"}},
	})
	if err != nil || dst == "" {
		return "", err
	}
	if !strings.HasSuffix(strings.ToLower(dst), ".csv") {
		dst += ".csv"
	}
	if err := copyFile(src, dst); err != nil {
		return "", err
	}
	return dst, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// ---- Mac 공개 키 io 등록 ----

// SSHKeyInfo는 Mac 공개 키가 있는지, io에 등록되어 있는지다.
type SSHKeyInfo struct {
	Path       string `json:"path"`
	Exists     bool   `json:"exists"`
	Registered bool   `json:"registered"`
}

// SSHKeyState는 io SSH 호스트에 쓰는 공개 키와 등록 여부를 본다. 키로 못 붙으면 미등록이다.
func (a *App) SSHKeyState() (SSHKeyInfo, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	host := a.config().SSHHost
	key, ok, err := sshkey.Find(ctx, host)
	if err != nil || !ok {
		return SSHKeyInfo{}, err
	}
	out, err := a.runner().Run(ctx, sshkey.CheckScript(key.Line))
	return SSHKeyInfo{Path: key.Path, Exists: true, Registered: err == nil && strings.TrimSpace(out) == "yes"}, nil
}

// SSHKeyResult는 등록 결과다. NeedPassword면 키로 못 붙었으니 비밀번호를 물어 다시 부른다.
type SSHKeyResult struct {
	NeedPassword bool   `json:"needPassword"`
	Host         string `json:"host"`
	Message      string `json:"message"`
}

// RegisterSSHKey는 Mac 공개 키를 io의 authorized_keys에 넣는다. 키가 없으면 만든다.
// password가 비면 지금 SSH 연결로 넣고, 그게 안 되면 NeedPassword를 돌려준다.
// 비밀번호는 이 호출의 ssh에만 넘기고 저장하지 않는다.
func (a *App) RegisterSSHKey(password string) (SSHKeyResult, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	host := a.config().SSHHost
	if host == "" {
		return SSHKeyResult{}, fmt.Errorf("설정에 io SSH 호스트가 없습니다")
	}
	key, ok, err := sshkey.Find(ctx, host)
	if err != nil {
		return SSHKeyResult{}, err
	}
	created := ""
	if !ok {
		if key, err = sshkey.Create(ctx); err != nil {
			return SSHKeyResult{}, err
		}
		created = "새 키 만들어짐, "
	}
	if password == "" {
		if _, err := a.runner().Run(ctx, sshkey.AppendScript(key.Line)); err != nil {
			return SSHKeyResult{NeedPassword: true, Host: host}, nil
		}
	} else if err := sshkey.AppendWithPassword(ctx, host, password, key); err != nil {
		return SSHKeyResult{}, err
	}
	return SSHKeyResult{Host: host, Message: fmt.Sprintf("공개 키 등록됨 (%s%s)", created, key.Path)}, nil
}
