package rangereport

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/stretchr/testify/assert"
)

type fakeSource struct {
	queries []string
	failES  bool
}

func s(v float64, kv ...string) grafana.PromSample {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return grafana.PromSample{Metric: m, Value: v}
}

func (f *fakeSource) PromInstant(_ context.Context, q string, _ time.Time) ([]grafana.PromSample, error) {
	f.queries = append(f.queries, q)
	switch {
	case strings.Contains(q, "http_server_requests_seconds_count") && strings.HasPrefix(q, "round"):
		return []grafana.PromSample{
			s(6300, "method", "POST", "uri", "/api/v1/vehicles/check-in", "status", "200"),
			s(22, "method", "POST", "uri", "/api/v1/vehicles/check-in", "status", "500"),
			s(600, "method", "GET", "uri", "/api/v1/campaigns/{id}/manifest", "status", "200"),
		}, nil
	case strings.Contains(q, "orbit_update_results_total"):
		return []grafana.PromSample{s(530, "failure_reason", "none"), s(31, "failure_reason", "download_failed")}, nil
	case strings.Contains(q, "hikaricp_connections_timeout_total"):
		return nil, errors.New("upstream timeout")
	case strings.Contains(q, "hikaricp_connections_pending"):
		return []grafana.PromSample{s(0)}, nil
	case strings.Contains(q, "traefik_service_requests_total"):
		return []grafana.PromSample{s(545, "code", "200"), s(68, "code", "410")}, nil
	}
	return nil, nil
}

func (f *fakeSource) Msearch(_ context.Context, index string, searches []any) ([]json.RawMessage, error) {
	if f.failES {
		return nil, errors.New("403 Forbidden")
	}
	edge := `{"hits":{"total":{"value":613}},"aggregations":{
	  "status":{"buckets":[{"key":200,"doc_count":545},{"key":410,"doc_count":68}]},
	  "edge":{"buckets":[{"key":"daejeon","doc_count":300,"bytes":{"value":5368709120},"ok":{"doc_count":248}}]},
	  "cache":{"buckets":[{"key":"HIT","doc_count":539},{"key":"MISS","doc_count":6}]},
	  "reason":{"buckets":[{"key":"revoked","doc_count":68}]},
	  "bytes":{"value":12133000000},
	  "time":{"values":{"50.0":224.0,"90.0":300.5,"99.0":null}},
	  "paths":{"doc_count":545,"p":{"buckets":[{"key":"/AVANTE/1.0.1/firmware.bin","doc_count":545}]}}}}`
	srv := `{"hits":{"total":{"value":9000}},"aggregations":{
	  "level":{"buckets":[{"key":"info","doc_count":8900},{"key":"error","doc_count":100}]},
	  "failure":{"buckets":[{"key":"DOWNLOAD_FAILED","doc_count":31,"vehicles":{"value":29}}]},
	  "detail":{"buckets":[]},
	  "errors":{"doc_count":100,"type":{"buckets":[{"key":"SQLTransientConnectionException","doc_count":100}]},"logger":{"buckets":[]}}}}`
	return []json.RawMessage{json.RawMessage(edge), json.RawMessage(srv)}, nil
}

func TestBuild(t *testing.T) {
	kst := time.FixedZone("KST", 9*3600)
	from := time.Date(2026, 12, 10, 18, 19, 41, 0, kst)
	r := Range{Text: "1210 사이클테스트", From: from, To: from.Add(8*time.Minute + 22*time.Second)}
	src := &fakeSource{}
	md := Build(context.Background(), src, r, []Pin{{Text: "[POINT] 캠페인 시작", At: from.Add(81 * time.Second)}},
		[]Pin{{Text: "1210-1-LT 1,000대 · 접속 주소 ota.orbit-labs.space:203.0.113.10 (접속 주소 고정)", At: from.Add(-time.Minute)}}, "https://grafana.example", from.Add(time.Hour))

	for _, want := range []string{
		"# 구간 리포트 1210 사이클테스트",
		"2026-12-10 18:19:41 ~ 2026-12-10 18:28:03 (8m22s)",
		"[POINT] 캠페인 시작",
		"| 2026-12-10 18:18:41 | 1210-1-LT 1,000대 · 접속 주소 ota.orbit-labs.space:203.0.113.10 (접속 주소 고정) |",
		"- **서버 5xx: 22건**",
		"- DB 커넥션 타임아웃: 읽지 못함",
		"- DB 커넥션 대기 최대: 없음",
		"| POST /api/v1/vehicles/check-in | 6,322 | 200 6,300, 500 22 |",
		"| 성공 | 530 |",
		"| 실패 사유 | download_failed 31 |",
		"| 상태 코드 | 200 545, 410 68 |",
		"| 캐시 | HIT 539, MISS 6 |",
		"| 요청 시간 p50 / p90 / p99 | 224.0초 / 300.5초 / - |",
		"| daejeon | 300 | 248 | 5.0GB |",
		"| DOWNLOAD_FAILED | 31 | 29 |",
		"| 에러 예외 | SQLTransientConnectionException 100 |",
		"조회 1개를 읽지 못해",
	} {
		assert.Contains(t, md, want)
	}
	assert.Less(t, strings.Index(md, "## 판정"), strings.Index(md, "## 핀"), "판정은 개요 바로 아래")
	for _, q := range src.queries {
		assert.NotContains(t, q, "$D")
		assert.NotContains(t, q, "$S")
	}
	assert.Contains(t, strings.Join(src.queries, "\n"), "[502s]")
}

func TestBuildLogsUnavailable(t *testing.T) {
	r := Range{Text: "x", From: time.Unix(0, 0), To: time.Unix(30, 0)}
	md := Build(context.Background(), &fakeSource{failES: true}, r, nil, nil, "", time.Unix(60, 0))
	assert.Contains(t, md, "> 로그를 읽지 못함: 403 Forbidden")
	assert.NotContains(t, md, "## 핀")
	assert.NotContains(t, md, "## 시험 조건")
}

func TestPromDurationMinimum(t *testing.T) {
	assert.Equal(t, "60s", promDuration(10*time.Second))
	assert.Equal(t, "3601s", promDuration(time.Hour+500*time.Millisecond))
}
