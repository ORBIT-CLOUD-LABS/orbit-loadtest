// Package ota는 OTA 서버 관리자 API를 부른다. 차량 삭제와 캠페인 시나리오(펌웨어·캠페인·진행 현황)에 쓴다.
package ota

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// Client는 관리자 토큰으로 OTA 서버를 부른다.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

// DeleteResult는 차량 삭제 결과다. 404(이미 없음)는 실패로 세지 않는다.
type DeleteResult struct {
	Deleted int      `json:"deleted"`
	Missing int      `json:"missing"`
	Failed  []string `json:"failed"` // "<차량> <이유>"
}

// Summary는 결과를 한 줄로 쓴다.
func (r DeleteResult) Summary() string {
	s := fmt.Sprintf("서버 삭제 %d", r.Deleted)
	if r.Missing > 0 {
		s += fmt.Sprintf(", 이미 없음 %d", r.Missing)
	}
	if len(r.Failed) > 0 {
		s += fmt.Sprintf(", 실패 %d (%s)", len(r.Failed), r.Failed[0])
	}
	return s
}

// workers는 동시에 보내는 삭제 요청 수다. 삭제는 차량 행을 잠그고 딸린
// 데이터를 지우므로 서버 DB에 몰리지 않게 작게 둔다.
const workers = 8

// DeleteVehicles는 DELETE /api/v1/admin/vehicles/{id}를 차량마다 부른다.
func (c Client) DeleteVehicles(ctx context.Context, ids []string) DeleteResult {
	var (
		mu  sync.Mutex
		res DeleteResult
		wg  sync.WaitGroup
	)
	jobs := make(chan string)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for id := range jobs {
				code, err := c.deleteOne(ctx, id)
				mu.Lock()
				switch {
				case err != nil:
					res.Failed = append(res.Failed, id+" "+err.Error())
				case code == http.StatusNoContent || code == http.StatusOK:
					res.Deleted++
				case code == http.StatusNotFound:
					res.Missing++
				default:
					res.Failed = append(res.Failed, fmt.Sprintf("%s HTTP %d", id, code))
				}
				mu.Unlock()
			}
		}()
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		jobs <- id
	}
	close(jobs)
	wg.Wait()
	sort.Strings(res.Failed)
	return res
}

func (c Client) deleteOne(ctx context.Context, id string) (int, error) {
	u := strings.TrimRight(c.BaseURL, "/") + "/api/v1/admin/vehicles/" + url.PathEscape(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}
