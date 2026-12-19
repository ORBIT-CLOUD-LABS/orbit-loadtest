// Package grafana는 묶음 시작과 끝을 Grafana annotation(구간 표시)으로 남긴다.
package grafana

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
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

// Update는 annotation의 글과 끝 시각을 함께 바꾼다. 열어 둔 구간을 끝낼 때 결과를 글에 덧붙이는 데 쓴다.
// 시작 시각과 태그는 그대로 둔다.
func (c Client) Update(ctx context.Context, id, text string, end time.Time) error {
	return c.do(ctx, http.MethodPatch, "/api/annotations/"+id, annotation{Text: text, TimeEnd: end.UnixMilli()}, nil)
}

// Item은 Grafana에 남은 annotation 하나다. 시각은 유닉스 밀리초이고, TimeEnd가
// Time과 같으면 끝을 정하지 않은(열린) 구간이다.
type Item struct {
	ID      int64    `json:"id"`
	Time    int64    `json:"time"`
	TimeEnd int64    `json:"timeEnd"`
	Text    string   `json:"text"`
	Tags    []string `json:"tags"`
}

// List는 tag가 붙은 annotation을 최근 것부터 limit개까지 읽는다.
func (c Client) List(ctx context.Context, tag string, limit int) ([]Item, error) {
	q := url.Values{"tags": {tag}, "limit": {strconv.Itoa(limit)}, "type": {"annotation"}}
	var out []Item
	if err := c.do(ctx, http.MethodGet, "/api/annotations?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Delete는 annotation 하나를 지운다. 되돌릴 수 없다.
func (c Client) Delete(ctx context.Context, id int64) error {
	return c.do(ctx, http.MethodDelete, "/api/annotations/"+strconv.FormatInt(id, 10), nil, nil)
}

func (c Client) do(ctx context.Context, method, path string, body, out any) error {
	// 읽기·지우기는 본문 없이 보낸다.
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(data)
	}
	return c.send(ctx, method, path, "application/json", payload, 64*1024, 10*time.Second, out)
}

// send는 본문 형식과 응답 크기 한도를 정해 보낸다. 지표·로그 조회는 응답이 커서 한도를 늘린다.
// out이 *[]byte면 응답을 JSON으로 풀지 않고 그대로 담는다(패널 사진).
func (c Client) send(ctx context.Context, method, path, contentType string, payload io.Reader, limit int64, timeout time.Duration, out any) error {
	if c.BaseURL == "" || c.Token == "" {
		return fmt.Errorf("Grafana 주소나 토큰이 없다")
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, payload)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: timeout}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("grafana %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, limit))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("grafana %s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(data)))
	}
	if raw, ok := out.(*[]byte); ok {
		*raw = data
		return nil
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}
