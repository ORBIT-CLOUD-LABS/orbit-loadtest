//go:build !windows

package selfupdate

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// AssetName은 이 OS가 받는 Release 파일이다.
const AssetName = MacAsset

// Install은 dmg를 받아 새 .app을 준비하고, 앱이 끝나면 지금 .app을 바꿔 다시 여는
// 프로세스를 띄운다. 호출한 쪽은 곧바로 앱을 끝낸다.
func (c Client) Install(ctx context.Context, exe string, r Release) error {
	bundle, err := BundlePath(exe)
	if err != nil {
		return err
	}
	newApp, err := c.Prepare(ctx, r.Asset)
	if err != nil {
		return err
	}
	if err := StartSwap(bundle, newApp); err != nil {
		return fmt.Errorf("업데이트 시작: %w", err)
	}
	return nil
}

// CleanupOld는 Windows에서 바꾸고 남은 옛 실행 파일을 지운다. Mac은 바꾸는
// 스크립트가 지우므로 할 일이 없다.
func CleanupOld(string) {}

// BundlePath는 실행 파일(…/X.app/Contents/MacOS/x)이 들어 있는 .app 경로다.
func BundlePath(exe string) (string, error) {
	dir := filepath.Dir(exe)
	for dir != "/" && dir != "." {
		if strings.HasSuffix(dir, ".app") {
			return dir, nil
		}
		dir = filepath.Dir(dir)
	}
	return "", fmt.Errorf(".app 안에서 실행 중이 아니다(%s). dmg로 설치한 앱에서만 업데이트한다", exe)
}

// Prepare는 dmg를 받아 열고 그 안의 .app을 임시 폴더에 복사한 뒤 dmg를 닫는다.
// 반환값은 복사한 새 .app 경로다.
func (c Client) Prepare(ctx context.Context, dmgURL string) (string, error) {
	dir, err := os.MkdirTemp("", "orbit-loadtest-update-")
	if err != nil {
		return "", err
	}
	dmg := filepath.Join(dir, AssetName)
	if err := c.download(ctx, dmgURL, dmg); err != nil {
		return "", err
	}
	mnt := filepath.Join(dir, "mnt")
	if out, err := exec.CommandContext(ctx, "hdiutil", "attach", dmg, "-nobrowse", "-readonly", "-noautoopen", "-mountpoint", mnt).CombinedOutput(); err != nil {
		return "", fmt.Errorf("dmg 열기: %v: %s", err, strings.TrimSpace(string(out)))
	}
	defer exec.Command("hdiutil", "detach", mnt, "-force").Run()
	apps, _ := filepath.Glob(filepath.Join(mnt, "*.app"))
	if len(apps) != 1 {
		return "", fmt.Errorf("dmg 안 .app이 %d개다", len(apps))
	}
	dst := filepath.Join(dir, filepath.Base(apps[0]))
	if out, err := exec.CommandContext(ctx, "ditto", apps[0], dst).CombinedOutput(); err != nil {
		return "", fmt.Errorf("새 앱 복사: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return dst, nil
}

// SwapScript는 pid가 끝나기를 기다렸다가 bundle을 newApp으로 바꾸고 다시 여는
// 셸 스크립트다. 바꾸기에 실패하면 옛 앱을 되돌리고 연다.
func SwapScript(pid int, bundle, newApp string) string {
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	return fmt.Sprintf(`set -u
while kill -0 %d 2>/dev/null; do sleep 0.3; done
old=%s.old-$$
mv %s "$old" || { open %s; exit 1; }
if mv %s %s; then
  xattr -dr com.apple.quarantine %s 2>/dev/null
  rm -rf "$old"
else
  mv "$old" %s
fi
open %s
`, pid, q(bundle), q(bundle), q(bundle), q(newApp), q(bundle), q(bundle), q(bundle), q(bundle))
}

// StartSwap은 SwapScript를 앱과 떨어진 프로세스로 띄운다. 호출한 쪽은 곧바로 앱을 끝낸다.
func StartSwap(bundle, newApp string) error {
	cmd := exec.Command("/bin/sh", "-c", SwapScript(os.Getpid(), bundle, newApp))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}
