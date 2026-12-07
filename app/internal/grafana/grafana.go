// Package grafana는 묶음 시작과 끝을 Grafana annotation(구간 표시)으로 남긴다.
package grafana

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Client는 Grafana HTTP API 클라이언트다. Token은 annotation 쓰기 권한이 있는
// 서비스 계정 토큰이다.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

type annotation struct {
	Time    int64    `json:"time,omitempty"`
	TimeEnd int64    `json:"timeEnd,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	Text    string   `json:"text,omitempty"`
}

// Create는 구간 annotation을 만들고 id를 반환한다. end가 0이면 시작 시점만
// 남긴다.
func (c Client) Create(ctx context.Context, text string, tags []string, start, end time.Time) (string, error) {
	a := annotation{Time: start.UnixMilli(), Tags: tags, Text: text}
	if !end.IsZero() {
		a.TimeEnd = end.UnixMilli()
	}
	var resp struct {
		ID int64 `json:"id"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/annotations", a, &resp); err != nil {
		return "", err
	}
	return strconv.FormatInt(resp.ID, 10), nil
}

// SetEnd는 annotation의 끝 시각을 바꾼다. 유지 시간 전에 멈췄을 때 쓴다.
func (c Client) SetEnd(ctx context.Context, id string, end time.Time) error {
	return c.do(ctx, http.MethodPatch, "/api/annotations/"+id, annotation{TimeEnd: end.UnixMilli()}, nil)
}

func (c Client) do(ctx context.Context, method, path string, body, out any) error {
	if c.BaseURL == "" || c.Token == "" {
		return fmt.Errorf("Grafana 주소나 토큰이 없다")
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("grafana %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("grafana %s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(data)))
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}
