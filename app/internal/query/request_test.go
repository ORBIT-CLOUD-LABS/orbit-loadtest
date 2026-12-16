package query

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var now = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

func unix(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }

func TestParseAllowsReadQueries(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want Request
	}{
		{"Grafana 대시보드", []string{"grafana", "/api/dashboards/uid/orbit-ota"},
			Request{Kind: KindGrafana, Path: "/api/dashboards/uid/orbit-ota"}},
		{"Grafana 검색 쿼리 문자열", []string{"grafana", "/api/search?query=ota&type=dash-db"},
			Request{Kind: KindGrafana, Path: "/api/search?query=ota&type=dash-db"}},
		{"Loki 프록시", []string{"grafana", "/api/datasources/proxy/uid/loki/loki/api/v1/query_range?query=%7Bapp%3D%22x%22%7D"},
			Request{Kind: KindGrafana, Path: "/api/datasources/proxy/uid/loki/loki/api/v1/query_range?query=%7Bapp%3D%22x%22%7D"}},
		{"Elasticsearch 검색", []string{"search", "-size", "20", "orbit-k8s-*", "level:ERROR"},
			Request{Kind: KindSearch, Index: "orbit-k8s-*", Query: "level:ERROR", Size: 20}},
		{"kubectl get", []string{"kubectl", "get", "pods", "-n", "ota", "-o", "wide", "-l", "app=orbit-server"},
			Request{Kind: KindAstra, Remote: []string{"kubectl", "get", "pods", "-n", "ota", "-o", "wide", "-l", "app=orbit-server"}}},
		{"kubectl 클러스터 고르기", []string{"kubectl", "get", "deployments", "--context", "cdn-sub", "-n", "cdn"},
			Request{Kind: KindAstra, Remote: []string{"kubectl", "get", "deployments", "--context", "cdn-sub", "-n", "cdn"}}},
		{"kubectl logs", []string{"kubectl", "logs", "deploy/orbit-server", "--namespace=ota", "--tail=200", "--since=1h", "--previous"},
			Request{Kind: KindAstra, Remote: []string{"kubectl", "logs", "deploy/orbit-server", "--namespace=ota", "--tail=200", "--since=1h", "--previous"}}},
		{"서비스 로그", []string{"journal", "-since", "30m", "-lines", "100", "k3s.service"},
			Request{Kind: KindAstra, Remote: []string{"journalctl", "-u", "k3s.service", "--no-pager", "-o", "short-iso", "-n", "100", "--since", "@" + unix(now.Add(-30*time.Minute))}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.args, now)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParsePromBuildsGrafanaProxyPath(t *testing.T) {
	got, err := Parse([]string{"prom", "range", "-start", "2h", "-step", "1m", `sum(rate(http_server_requests_seconds_count{uri="/x"}[5m]))`}, now)
	require.NoError(t, err)
	assert.Equal(t, KindGrafana, got.Kind)
	path, rawQuery, _ := strings.Cut(got.Path, "?")
	assert.Equal(t, "/api/datasources/proxy/uid/prometheus/api/v1/query_range", path)
	q, err := url.ParseQuery(rawQuery)
	require.NoError(t, err)
	assert.Equal(t, `sum(rate(http_server_requests_seconds_count{uri="/x"}[5m]))`, q.Get("query"))
	assert.Equal(t, unix(now.Add(-2*time.Hour)), q.Get("start"))
	assert.Equal(t, unix(now), q.Get("end"))
	assert.Equal(t, "60", q.Get("step"))

	got, err = Parse([]string{"prom", "query", "up"}, now)
	require.NoError(t, err)
	assert.Equal(t, "/api/datasources/proxy/uid/prometheus/api/v1/query?query=up", got.Path)
}

func TestParseRejectsOutsideAllowList(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"빈 명령", nil},
		{"모르는 조회", []string{"curl", "http://x"}},
		{"Grafana 데이터 소스 설정", []string{"grafana", "/api/datasources"}},
		{"Grafana 사용자 API", []string{"grafana", "/api/users"}},
		{"Grafana 바깥 주소", []string{"grafana", "http://evil/api/search"}},
		{"Grafana 경로 거슬러 오르기", []string{"grafana", "/api/dashboards/uid/../../admin"}},
		{"Grafana 인코딩한 경로", []string{"grafana", "/api/dashboards/uid/a%2F..%2Fx"}},
		{"Grafana 프록시 쓰기 API", []string{"grafana", "/api/datasources/proxy/uid/prometheus/api/v1/admin/tsdb/delete_series"}},
		{"Elasticsearch 시스템 API", []string{"search", "_security", "*"}},
		{"Elasticsearch 경로 조각", []string{"search", "orbit/_doc", "*"}},
		{"Elasticsearch 너무 큰 size", []string{"search", "-size", "10000", "orbit-k8s-*", "*"}},
		{"kubectl delete", []string{"kubectl", "delete", "pod", "x"}},
		{"kubectl exec", []string{"kubectl", "exec", "x", "--", "sh"}},
		{"kubectl secret", []string{"kubectl", "get", "secrets", "-n", "ota"}},
		{"kubectl 여러 종류에 secret", []string{"kubectl", "get", "pods,Secret"}},
		{"kubectl secret 하나", []string{"kubectl", "get", "secret/orbit-db"}},
		{"kubectl kubeconfig 바꾸기", []string{"kubectl", "get", "pods", "--kubeconfig=/tmp/admin"}},
		{"kubectl 사용자 흉내", []string{"kubectl", "get", "pods", "--as", "admin"}},
		{"kubectl 서버 바꾸기", []string{"kubectl", "get", "pods", "-s", "https://x"}},
		{"kubectl 따라가기", []string{"kubectl", "logs", "x", "-f"}},
		{"kubectl 템플릿 출력", []string{"kubectl", "get", "pods", "-o", "go-template={{.}}"}},
		{"kubectl 셸 문자", []string{"kubectl", "get", "pods;reboot"}},
		{"kubectl 공백 인자", []string{"kubectl", "get", "pods -A"}},
		{"kubectl 값 없는 플래그에 값", []string{"kubectl", "get", "pods", "-A=x"}},
		{"kubectl 목록 밖 클러스터", []string{"kubectl", "get", "pods", "--context", "admin@prod"}},
		{"kubectl 값 자리에 플래그", []string{"kubectl", "get", "pods", "-l", "--kubeconfig=/tmp/admin"}},
		{"kubectl 값 자리에 짧은 플래그", []string{"kubectl", "get", "pods", "-n", "-A"}},
		{"journal 셸 문자", []string{"journal", "k3s;rm"}},
		{"journal 너무 많은 줄", []string{"journal", "-lines", "100000", "k3s"}},
		{"prom 시각 형식", []string{"prom", "query", "-time", "yesterday", "up"}},
		{"prom 거꾸로 된 구간", []string{"prom", "range", "-start", "1h", "-end", "2h", "up"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(tc.args, now)
			assert.ErrorIs(t, err, ErrNotAllowed)
		})
	}
}
