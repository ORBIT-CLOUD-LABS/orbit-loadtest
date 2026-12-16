// Package discord는 Discord 웹훅으로 글을 보낸다. 웹훅 URL은 토큰을 담은 비밀값이라 파일로만 받고
// 오류 글에 넣지 않는다.
package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// MaxContent는 웹훅 글 하나의 글자 수 상한이다(Discord content 2000자).
const MaxContent = 2000

const timeout = 30 * time.Second

// Webhook은 웹훅 하나다. URL이 비면 Send가 ErrNoURL이다.
type Webhook struct {
	URL string
	// HTTP가 nil이면 http.DefaultClient를 쓴다.
	HTTP *http.Client
}

// ErrNoURL은 웹훅 URL이 비어 있을 때다.
var ErrNoURL = errors.New("Discord 웹훅 URL이 없습니다")

// Send는 글 하나를 보낸다. 상한을 넘는 글은 잘라 끝에 "…"를 붙인다.
// 사람·역할 멘션은 울리지 않게 막는다.
func (w Webhook) Send(ctx context.Context, content string) error {
	if w.URL == "" {
		return ErrNoURL
	}
	body, err := json.Marshal(map[string]any{
		"content":          truncate(content, MaxContent),
		"allowed_mentions": map[string]any{"parse": []string{}},
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
	if err != nil {
		return errors.New("Discord 웹훅 URL이 올바르지 않습니다")
	}
	req.Header.Set("Content-Type", "application/json")
	c := w.HTTP
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		// url.Error는 URL(토큰 포함)을 글에 담으므로 원인만 남긴다.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("Discord 보내기 실패: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("Discord 보내기 실패: HTTP %d %s", resp.StatusCode, bytes.TrimSpace(msg))
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func truncate(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit-1]) + "…"
}
