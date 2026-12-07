// Package ghcr는 공개 GHCR 이미지의 태그를 로그인 없이 읽는다.
package ghcr

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// Client는 레지스트리 주소와 HTTP 클라이언트다. 빈 값이면 ghcr.io와 기본 클라이언트를 쓴다.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// LatestVersion은 image(예: ghcr.io/orbit-cloud-labs/orbit-vehicle-agent)의
// 태그 가운데 가장 높은 x.y.z를 반환한다. sha- 같은 다른 태그는 무시한다.
func (c Client) LatestVersion(ctx context.Context, image string) (string, error) {
	repo, ok := strings.CutPrefix(image, "ghcr.io/")
	if !ok || repo == "" {
		return "", fmt.Errorf("ghcr.io 이미지가 아니다: %q", image)
	}
	base := c.BaseURL
	if base == "" {
		base = "https://ghcr.io"
	}
	var tok struct {
		Token string `json:"token"`
	}
	if err := c.getJSON(ctx, base+"/token?scope=repository:"+repo+":pull", "", &tok); err != nil {
		return "", fmt.Errorf("GHCR 토큰: %w", err)
	}
	var list struct {
		Tags []string `json:"tags"`
	}
	if err := c.getJSON(ctx, base+"/v2/"+repo+"/tags/list?n=1000", tok.Token, &list); err != nil {
		return "", fmt.Errorf("GHCR 태그 목록: %w", err)
	}
	best := Latest(list.Tags)
	if best == "" {
		return "", fmt.Errorf("%s에 x.y.z 태그가 없다", image)
	}
	return best, nil
}

// Latest는 tags 가운데 가장 높은 x.y.z를 반환한다. 없으면 빈 문자열이다.
func Latest(tags []string) string {
	type v struct {
		tag string
		n   [3]int
	}
	var vs []v
	for _, t := range tags {
		parts := strings.Split(t, ".")
		if len(parts) != 3 {
			continue
		}
		var n [3]int
		ok := true
		for i, p := range parts {
			x, err := strconv.Atoi(p)
			if err != nil || x < 0 {
				ok = false
				break
			}
			n[i] = x
		}
		if ok {
			vs = append(vs, v{t, n})
		}
	}
	if len(vs) == 0 {
		return ""
	}
	sort.Slice(vs, func(i, j int) bool {
		for k := 0; k < 3; k++ {
			if vs[i].n[k] != vs[j].n[k] {
				return vs[i].n[k] > vs[j].n[k]
			}
		}
		return false
	})
	return vs[0].tag
}

func (c Client) getJSON(ctx context.Context, url, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	h := c.HTTP
	if h == nil {
		h = http.DefaultClient
	}
	resp, err := h.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
