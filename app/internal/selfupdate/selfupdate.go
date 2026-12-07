// Package selfupdate는 GitHub Release에서 앱의 최신 버전을 찾고, dmg를 받아
// 지금 실행 중인 .app을 바꾼 뒤 다시 연다.
package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// Repo는 앱 Release를 올리는 저장소다(공개, 로그인 없이 읽음).
	Repo = "ORBIT-CLOUD-LABS/orbit-loadtest"
	// TagPrefix는 앱 Release 태그 앞부분이다(app-v0.1.4).
	TagPrefix = "app-v"
	// AssetName은 Release에 올린 dmg 이름이다(.github/workflows/app.yml).
	AssetName = "orbit-loadtest-mac.dmg"
)

// Release는 앱 Release 하나다.
type Release struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	DMG     string `json:"dmg"`
}

// Client는 GitHub API 주소와 HTTP 클라이언트다. 빈 값이면 api.github.com을 쓴다.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

func (c Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// Latest는 draft·prerelease가 아니고 dmg가 붙은 app-v<x.y.z> Release 가운데
// 가장 높은 버전을 반환한다.
func (c Client) Latest(ctx context.Context) (Release, error) {
	base := c.BaseURL
	if base == "" {
		base = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/repos/"+Repo+"/releases?per_page=50", nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.http().Do(req)
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return Release{}, fmt.Errorf("GitHub Release 목록: %s %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var list []struct {
		TagName    string `json:"tag_name"`
		HTMLURL    string `json:"html_url"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return Release{}, fmt.Errorf("GitHub Release 목록 읽기: %w", err)
	}
	var best Release
	for _, r := range list {
		v, ok := strings.CutPrefix(r.TagName, TagPrefix)
		if !ok || r.Draft || r.Prerelease || parse(v) == nil {
			continue
		}
		dmg := ""
		for _, a := range r.Assets {
			if a.Name == AssetName {
				dmg = a.URL
			}
		}
		if dmg == "" {
			continue
		}
		if best.Version == "" || Newer(v, best.Version) {
			best = Release{Version: v, URL: r.HTMLURL, DMG: dmg}
		}
	}
	if best.Version == "" {
		return Release{}, errors.New("dmg가 붙은 앱 Release가 없다")
	}
	return best, nil
}

func parse(v string) []int {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return nil
	}
	n := make([]int, 3)
	for i, p := range parts {
		x, err := strconv.Atoi(p)
		if err != nil || x < 0 {
			return nil
		}
		n[i] = x
	}
	return n
}

// Newer는 a가 b보다 높은 x.y.z이면 true다. b가 x.y.z가 아니면(개발 빌드 "dev")
// a가 x.y.z이기만 하면 true다.
func Newer(a, b string) bool {
	x, y := parse(a), parse(b)
	if x == nil {
		return false
	}
	if y == nil {
		return true
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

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

func (c Client) download(ctx context.Context, url, dst string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	hc := *c.http()
	hc.Timeout = 10 * time.Minute
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("dmg 받기: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("dmg 받기: %s", resp.Status)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return fmt.Errorf("dmg 받기: %w", err)
	}
	return f.Close()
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
