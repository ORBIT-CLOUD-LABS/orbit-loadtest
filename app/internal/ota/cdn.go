package ota

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// EdgeClient는 CDN Edge 전용 내부 API(/api/v1/internal/cdn)를 Edge 토큰(X-Cdn-Token)으로 부른다.
// 관리자 토큰으로는 부를 수 없다.
type EdgeClient struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

// Purges는 Edge 캐시에서 지울 경로 목록이다. 서버 CdnPurgesResponse와 같다.
type Purges struct {
	// LastID는 다음 요청의 after다. 기록한 지 30초가 지나지 않은 기록은 이 위치 뒤에 남아 다음 응답에도 다시 담긴다.
	LastID int64    `json:"lastId"`
	Paths  []string `json:"paths"`
}

// Purges는 after 뒤에 기록된 퍼지 경로를 읽는다. after가 음수면 경로 없이 지금 위치(LastID)만 받는다.
// Edge Pod는 같은 API를 5초마다 불러 받은 경로를 자기 캐시에서 지운다.
func (c EdgeClient) Purges(ctx context.Context, after int64) (Purges, error) {
	path := "/api/v1/internal/cdn/purges"
	if after >= 0 {
		path += "?after=" + strconv.FormatInt(after, 10)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.BaseURL, "/")+path, nil)
	if err != nil {
		return Purges{}, err
	}
	req.Header.Set("X-Cdn-Token", c.Token)
	req.Header.Set("Accept", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	var out Purges
	err = do(hc, req, &out)
	return out, err
}
