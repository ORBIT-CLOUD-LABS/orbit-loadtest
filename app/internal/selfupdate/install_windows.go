//go:build windows

package selfupdate

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// AssetName은 이 OS가 받는 Release 파일이다.
const AssetName = WindowsAsset

// detachedProcess·createNewProcessGroup은 새 앱이 지금 앱과 함께 끝나지 않게 떼어 띄운다.
const (
	detachedProcess       = 0x00000008
	createNewProcessGroup = 0x00000200
)

// Install은 새 exe를 받아 지금 exe 자리에 놓고 새 앱을 띄운다. Windows는 실행 중인
// exe를 지울 수는 없지만 이름은 바꿀 수 있어, 옛 exe를 .old로 비켜 두고 새 exe를
// 그 이름으로 옮긴다. .old는 다음 실행 때 CleanupOld가 지운다.
func (c Client) Install(ctx context.Context, exe string, r Release) error {
	next, old := exe+".new", exe+".old"
	_ = os.Remove(next)
	if err := c.download(ctx, r.Asset, next); err != nil {
		return err
	}
	_ = os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		os.Remove(next)
		return fmt.Errorf("옛 앱 비켜 두기: %w", err)
	}
	if err := os.Rename(next, exe); err != nil {
		_ = os.Rename(old, exe)
		return fmt.Errorf("새 앱 놓기: %w", err)
	}
	cmd := exec.Command(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | createNewProcessGroup}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("새 앱 열기: %w", err)
	}
	return nil
}

// CleanupOld는 업데이트하고 남은 옛 exe를 지운다. 앱을 켤 때 부른다.
func CleanupOld(exe string) { _ = os.Remove(exe + ".old") }
