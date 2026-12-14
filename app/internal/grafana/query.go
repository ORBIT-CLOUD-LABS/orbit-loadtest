package grafana

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// 데이터 소스 UID. Grafana provisioning(orbit-infrastructure lgtm)에서 정한 값이다.
const (
	PrometheusUID = "prometheus"
	LogsUID       = "efk-k8s"
)

// queryLimit은 지표·로그 조회 응답 크기 한도다. 집계만 받으므로 넉넉하다.
const queryLimit = 8 << 20

// PromSample은 Prometheus 즉시 조회 결과 한 줄이다.
type PromSample struct {
	Metric map[string]string
	Value  float64
}

// PromInstant는 Grafana 데이터 소스 프록시로 Prometheus 즉시 조회를 한다.
func (c Client) PromInstant(ctx context.Context, query string, at time.Time) ([]PromSample, error) {
	form := url.Values{"query": {query}, "time": {strconv.FormatInt(at.Unix(), 10)}}
	var resp struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			ResultType string `json:"resultType"`
			Result     []struct {
				Metric map[string]string `json:"metric"`
				Value  [2]any            `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	path := "/api/datasources/proxy/uid/" + PrometheusUID + "/api/v1/query"
	if err := c.send(ctx, http.MethodPost, path, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()), queryLimit, time.Minute, &resp); err != nil {
		return nil, err
	}
	if resp.Status != "success" {
		return nil, fmt.Errorf("prometheus: %s", resp.Error)
	}
	out := make([]PromSample, 0, len(resp.Data.Result))
	for _, r := range resp.Data.Result {
		s, _ := r.Value[1].(string)
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(v) { // 0으로 나눈 평균 같은 빈 값은 뺀다
			continue
		}
		out = append(out, PromSample{Metric: r.Metric, Value: v})
	}
	return out, nil
}

// Msearch는 Grafana 데이터 소스 프록시로 Elasticsearch _msearch를 한다. 응답은 검색마다 하나다.
func (c Client) Msearch(ctx context.Context, index string, searches []any) ([]json.RawMessage, error) {
	var b bytes.Buffer
	for _, s := range searches {
		head, _ := json.Marshal(map[string]any{"index": index, "ignore_unavailable": true})
		body, err := json.Marshal(s)
		if err != nil {
			return nil, err
		}
		b.Write(head)
		b.WriteByte('\n')
		b.Write(body)
		b.WriteByte('\n')
	}
	var resp struct {
		Responses []json.RawMessage `json:"responses"`
	}
	path := "/api/datasources/proxy/uid/" + LogsUID + "/_msearch"
	if err := c.send(ctx, http.MethodPost, path, "application/x-ndjson", &b, queryLimit, 2*time.Minute, &resp); err != nil {
		return nil, err
	}
	if len(resp.Responses) != len(searches) {
		return nil, fmt.Errorf("elasticsearch: 응답 %d개, 검색 %d개", len(resp.Responses), len(searches))
	}
	return resp.Responses, nil
}
