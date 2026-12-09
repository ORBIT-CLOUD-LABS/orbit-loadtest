// Package selfupdate는 GitHub Release에서 앱의 최신 버전을 찾고, 이 OS용 파일(Mac은
// dmg, Windows는 exe)을 받아 지금 실행 중인 앱을 바꾼 뒤 다시 연다.
package selfupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// Repo는 앱 Release를 올리는 저장소다(공개, 로그인 없이 읽음).
	Repo = "ORBIT-CLOUD-LABS/orbit-loadtest"
	// TagPrefix는 앱 Release 태그 앞부분이다(app-v0.1.4).
	TagPrefix = "app-v"
	// MacAsset·WindowsAsset은 Release에 올린 파일 이름이다(.github/workflows/app.yml).
	MacAsset     = "orbit-loadtest-mac.dmg"
	WindowsAsset = "orbit-loadtest-windows.exe"
)

// Release는 앱 Release 하나다.
type Release struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	// Asset은 이 OS용 파일(AssetName)을 받는 주소다.
	Asset string `json:"asset"`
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

// Latest는 draft·prerelease가 아니고 이 OS용 파일이 붙은 app-v<x.y.z> Release 가운데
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
		asset := ""
		for _, a := range r.Assets {
			if a.Name == AssetName {
				asset = a.URL
			}
		}
		if asset == "" {
			continue
		}
		if best.Version == "" || Newer(v, best.Version) {
			best = Release{Version: v, URL: r.HTMLURL, Asset: asset}
		}
	}
	if best.Version == "" {
		return Release{}, fmt.Errorf("%s가 붙은 앱 Release가 없다", AssetName)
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

func (c Client) download(ctx context.Context, url, dst string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	hc := *c.http()
	hc.Timeout = 10 * time.Minute
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("받기: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("받기: %s", resp.Status)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return fmt.Errorf("받기: %w", err)
	}
	return f.Close()
}
