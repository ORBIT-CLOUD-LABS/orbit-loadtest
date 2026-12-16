// Package rangereport는 Grafana 부하 시험 구간 하나의 지표(Prometheus)와 로그(Elasticsearch)를
// 모아 Markdown 요약을 만든다. 둘 다 Grafana 데이터 소스 프록시로 읽는다.
package rangereport

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
)

// Source는 지표와 로그를 읽는 곳이다. grafana.Client가 채운다.
type Source interface {
	PromInstant(ctx context.Context, query string, at time.Time) ([]grafana.PromSample, error)
	Msearch(ctx context.Context, index string, searches []any) ([]json.RawMessage, error)
}

// Range는 요약할 구간이다.
type Range struct {
	Text string
	From time.Time
	To   time.Time
}

// Pin은 구간 안에 찍힌 핀이다.
type Pin struct {
	Text string
	At   time.Time
}

// logIndex는 k3s Pod 로그 인덱스다(orbit-k8s-YYYY.MM.DD).
const logIndex = "orbit-k8s-*"

// step은 최댓값·최솟값을 볼 때 쓰는 하위 조회 간격이다.
const step = "30s"

const server = `job="orbit-server"`

// Build는 구간 요약 Markdown을 만든다. 조회 하나가 실패해도 그 칸에 이유를 적고 나머지를 이어서 만든다.
// launches는 이 구간에 돌던 차량 띄우기 기록(묶음·실제로 넣은 접속 주소)이고 시험 조건에 적는다.
func Build(ctx context.Context, src Source, r Range, pins, launches []Pin, grafanaURL string, now time.Time) string {
	b := &builder{ctx: ctx, src: src, at: r.To, dur: PromDuration(r.To.Sub(r.From))}
	loc := now.Location()
	tf := func(t time.Time) string { return t.In(loc).Format("2006-01-02 15:04:05") }

	fmt.Fprintf(&b.out, "# 구간 리포트 %s\n\n작성: %s\n\n", r.Text, now.Format("2006-01-02 15:04:05 MST"))
	b.out.WriteString("## 개요\n\n| 항목 | 값 |\n| --- | --- |\n")
	b.row("구간", fmt.Sprintf("%s ~ %s (%s)", tf(r.From), tf(r.To), r.To.Sub(r.From).Round(time.Second)))
	if grafanaURL != "" {
		base := strings.TrimRight(grafanaURL, "/")
		for _, d := range []struct{ name, uid string }{{"OTA 서버 현황", "orbit-server"}, {"OTA 업데이트 진행", "orbit-ota-update"}, {"클러스터 파드", "orbit-k8s-pods"}, {"네트워크 현황", "adwc4tx"}} {
			b.row("Grafana "+d.name, fmt.Sprintf("[열기](%s/d/%s?from=%d&to=%d)", base, d.uid, r.From.UnixMilli(), r.To.UnixMilli()))
		}
	}
	verdictAt := b.out.Len()

	if len(launches) > 0 {
		b.out.WriteString("\n## 시험 조건\n\n| 띄운 시각 | 차량 띄우기 |\n| --- | --- |\n")
		for _, l := range launches {
			b.row(tf(l.At), l.Text)
		}
	}

	if len(pins) > 0 {
		b.out.WriteString("\n## 핀\n\n| 시각 | 메모 |\n| --- | --- |\n")
		for _, p := range pins {
			b.row(tf(p.At), p.Text)
		}
	}

	b.alertSection(r, tf)
	b.serverSection()
	b.updateSection()
	b.dbSection()
	b.podSection()
	b.edgeMetricSection()
	b.logSections(r)

	// 판정은 다 모은 뒤 개요 바로 아래에 넣는다
	verdict := b.verdict()
	out := b.out.String()
	return out[:verdictAt] + verdict + out[verdictAt:]
}

type builder struct {
	ctx context.Context
	src Source
	at  time.Time
	dur string
	out strings.Builder

	// 판정에 쓰는 값. 읽지 못하면 -1이다.
	server5xx, hikariTimeout, hikariPending, restarts, edge5xx, updateFailed, updateOK, alerts float64
	readErrors                                                                                 int
}

func (b *builder) row(k, v string) { fmt.Fprintf(&b.out, "| %s | %s |\n", k, cell(v)) }

func (b *builder) prom(q string) ([]grafana.PromSample, bool) {
	q = strings.ReplaceAll(q, "$D", b.dur)
	q = strings.ReplaceAll(q, "$S", step)
	res, err := b.src.PromInstant(b.ctx, q, b.at)
	if err != nil {
		b.readErrors++
		fmt.Fprintf(&b.out, "\n> 지표를 읽지 못함: %s\n", oneLine(err.Error()))
		return nil, false
	}
	return res, true
}

// scalar는 결과 값을 모두 더한다. 결과가 없으면 0이다.
func (b *builder) scalar(q string) float64 {
	res, ok := b.prom(q)
	if !ok {
		return -1
	}
	sum := 0.0
	for _, s := range res {
		sum += s.Value
	}
	return sum
}

func (b *builder) serverSection() {
	b.out.WriteString("\n## OTA 서버 요청\n\n")
	res, ok := b.prom(`round(sum by (method, uri, status) (increase(http_server_requests_seconds_count{` + server + `,uri!~"/actuator.*"}[$D])))`)
	if !ok {
		b.server5xx = -1
		return
	}
	avg := map[string]float64{}
	if a, ok := b.prom(`sum by (method, uri) (increase(http_server_requests_seconds_sum{` + server + `,uri!~"/actuator.*",uri!~".*/stream"}[$D])) / sum by (method, uri) (increase(http_server_requests_seconds_count{` + server + `,uri!~"/actuator.*",uri!~".*/stream"}[$D]))`); ok {
		for _, s := range a {
			avg[s.Metric["method"]+" "+s.Metric["uri"]] = s.Value
		}
	}
	mx := map[string]float64{}
	if m, ok := b.prom(`max by (method, uri) (max_over_time(http_server_requests_seconds_max{` + server + `,uri!~"/actuator.*",uri!~".*/stream"}[$D]))`); ok {
		for _, s := range m {
			mx[s.Metric["method"]+" "+s.Metric["uri"]] = s.Value
		}
	}
	type api struct {
		name   string
		total  float64
		status map[string]float64
	}
	apis := map[string]*api{}
	for _, s := range res {
		if s.Value <= 0 {
			continue
		}
		k := s.Metric["method"] + " " + s.Metric["uri"]
		a := apis[k]
		if a == nil {
			a = &api{name: k, status: map[string]float64{}}
			apis[k] = a
		}
		a.total += s.Value
		a.status[s.Metric["status"]] += s.Value
		if strings.HasPrefix(s.Metric["status"], "5") {
			b.server5xx += s.Value
		}
	}
	list := make([]*api, 0, len(apis))
	for _, a := range apis {
		list = append(list, a)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].total > list[j].total })
	if len(list) == 0 {
		b.out.WriteString("요청 기록 없음\n")
		return
	}
	b.out.WriteString("| API | 요청 | 상태 코드 | 평균 응답 | 최대 응답 |\n| --- | --- | --- | --- | --- |\n")
	for _, a := range list {
		fmt.Fprintf(&b.out, "| %s | %s | %s | %s | %s |\n", cell(a.name), num(a.total), countText(a.status), secOrDash(avg[a.name]), secOrDash(mx[a.name]))
	}
	if lv, ok := b.prom(`round(sum by (level) (increase(logback_events_total{` + server + `,level=~"error|warn"}[$D])))`); ok {
		m := map[string]float64{}
		for _, s := range lv {
			m[s.Metric["level"]] = s.Value
		}
		fmt.Fprintf(&b.out, "\n서버 로그 에러 %s건, 경고 %s건\n", num(m["error"]), num(m["warn"]))
	}
}

func (b *builder) updateSection() {
	b.out.WriteString("\n## 업데이트 결과 (서버 지표)\n\n")
	res, ok := b.prom(`round(sum by (failure_reason) (increase(orbit_update_results_total{` + server + `}[$D])))`)
	if !ok {
		b.updateOK, b.updateFailed = -1, -1
		return
	}
	m := map[string]float64{}
	for _, s := range res {
		if s.Value > 0 {
			m[s.Metric["failure_reason"]] += s.Value
		}
	}
	b.updateOK = m["none"]
	delete(m, "none")
	for _, v := range m {
		b.updateFailed += v
	}
	b.out.WriteString("| 항목 | 값 |\n| --- | --- |\n")
	b.row("성공", num(b.updateOK))
	b.row("실패", num(b.updateFailed))
	if b.updateOK+b.updateFailed > 0 {
		b.row("성공률", fmt.Sprintf("%.1f%%", b.updateOK*100/(b.updateOK+b.updateFailed)))
	}
	b.row("실패 사유", countText(m))
	if j, ok := b.prom(`round(sum by (outcome) (increase(orbit_campaign_rollout_judgements_total{` + server + `}[$D])))`); ok {
		jm := map[string]float64{}
		for _, s := range j {
			if s.Value > 0 {
				jm[s.Metric["outcome"]] = s.Value
			}
		}
		b.row("카나리 판정", countText(jm))
	}
}

func (b *builder) dbSection() {
	b.out.WriteString("\n## DB 커넥션 (Hikari)\n\n| 항목 | 값 |\n| --- | --- |\n")
	b.row("사용 최대 (전체)", numOrFail(b.scalar(`max_over_time(sum(hikaricp_connections_active{`+server+`})[$D:$S])`)))
	b.row("풀 크기 최대 (전체)", numOrFail(b.scalar(`max_over_time(sum(hikaricp_connections_max{`+server+`})[$D:$S])`)))
	b.hikariPending = b.scalar(`max_over_time(sum(hikaricp_connections_pending{` + server + `})[$D:$S])`)
	b.row("대기 최대", numOrFail(b.hikariPending))
	b.hikariTimeout = b.scalar(`round(sum(increase(hikaricp_connections_timeout_total{` + server + `}[$D])))`)
	b.row("타임아웃", numOrFail(b.hikariTimeout))
}

func (b *builder) podSection() {
	b.out.WriteString("\n## 파드\n\n")
	lo, ok1 := b.prom(`min_over_time(sum by (cluster, deployment) (kube_deployment_status_replicas_available{namespace=~"ota|cdn"})[$D:$S])`)
	hi, ok2 := b.prom(`max_over_time(sum by (cluster, deployment) (kube_deployment_status_replicas_available{namespace=~"ota|cdn"})[$D:$S])`)
	if ok1 && ok2 {
		key := func(s grafana.PromSample) string { return s.Metric["cluster"] + " " + s.Metric["deployment"] }
		max := map[string]float64{}
		for _, s := range hi {
			max[key(s)] = s.Value
		}
		sort.Slice(lo, func(i, j int) bool { return key(lo[i]) < key(lo[j]) })
		b.out.WriteString("| 클러스터 · 워크로드 | 실행 파드 (최소 ~ 최대) |\n| --- | --- |\n")
		for _, s := range lo {
			b.row(key(s), fmt.Sprintf("%s ~ %s", num(s.Value), num(max[key(s)])))
		}
	}
	res, ok := b.prom(`round(sum by (cluster, namespace, pod) (increase(kube_pod_container_status_restarts_total{namespace=~"ota|cdn"}[$D]))) > 0`)
	if !ok {
		b.restarts = -1
		return
	}
	for _, s := range res {
		b.restarts += s.Value
	}
	if len(res) == 0 {
		b.out.WriteString("\n재시작한 파드 없음\n")
	} else {
		b.out.WriteString("\n| 재시작한 파드 | 횟수 |\n| --- | --- |\n")
		for _, s := range res {
			b.row(s.Metric["cluster"]+" "+s.Metric["namespace"]+"/"+s.Metric["pod"], num(s.Value))
		}
	}
	if cpu, ok := b.prom(`max_over_time(sum by (cluster) (rate(container_cpu_usage_seconds_total{namespace="ota",pod=~"orbit-server-.*",container!=""}[2m]))[$D:$S])`); ok && len(cpu) > 0 {
		parts := make([]string, 0, len(cpu))
		for _, s := range cpu {
			parts = append(parts, fmt.Sprintf("%s %.2f코어", s.Metric["cluster"], s.Value))
		}
		sort.Strings(parts)
		fmt.Fprintf(&b.out, "\norbit-server CPU 최대: %s\n", strings.Join(parts, ", "))
	}
}

func (b *builder) edgeMetricSection() {
	b.out.WriteString("\n## CDN Edge 응답 (Traefik)\n\n")
	res, ok := b.prom(`round(sum by (code) (increase(traefik_service_requests_total{service=~"cdn-edge-.*-http@kubernetes",service!~".*-health-.*"}[$D])))`)
	if !ok {
		b.edge5xx = -1
		return
	}
	m := map[string]float64{}
	for _, s := range res {
		if s.Value > 0 {
			m[s.Metric["code"]] = s.Value
			if strings.HasPrefix(s.Metric["code"], "5") {
				b.edge5xx += s.Value
			}
		}
	}
	b.out.WriteString("| 항목 | 값 |\n| --- | --- |\n")
	b.row("상태 코드", countText(m))
}

// logSections는 Edge 접근 로그와 서버 로그를 한 번의 _msearch로 집계한다.
func (b *builder) logSections(r Range) {
	timeRange := map[string]any{"range": map[string]any{"@timestamp": map[string]any{"gte": r.From.UTC().Format(time.RFC3339Nano), "lte": r.To.UTC().Format(time.RFC3339Nano)}}}
	edge := map[string]any{
		"size": 0, "track_total_hits": true,
		"query": map[string]any{"bool": map[string]any{"filter": []any{timeRange, map[string]any{"exists": map[string]any{"field": "parsed.nginx.status"}}}}},
		"aggs": map[string]any{
			"status": terms("parsed.nginx.status", 20),
			"edge": map[string]any{"terms": map[string]any{"field": "parsed.nginx.edge_id", "size": 20},
				"aggs": map[string]any{"bytes": map[string]any{"sum": map[string]any{"field": "parsed.nginx.bytes"}}, "ok": map[string]any{"filter": map[string]any{"term": map[string]any{"parsed.nginx.status": 200}}}}},
			"cache":  terms("parsed.nginx.cache", 10),
			"reason": terms("parsed.nginx.reason", 10),
			"bytes":  map[string]any{"sum": map[string]any{"field": "parsed.nginx.bytes"}},
			"time":   map[string]any{"percentiles": map[string]any{"field": "parsed.nginx.request_time", "percents": []float64{50, 90, 99}}},
			"paths":  map[string]any{"filter": map[string]any{"term": map[string]any{"parsed.nginx.status": 200}}, "aggs": map[string]any{"p": terms("parsed.nginx.path", 5)}},
		},
	}
	serverLogs := map[string]any{
		"size": 0, "track_total_hits": true,
		"query": map[string]any{"bool": map[string]any{"filter": []any{timeRange, map[string]any{"term": map[string]any{"kubernetes.container_name": "orbit-server"}}}}},
		"aggs": map[string]any{
			"level":   terms("level", 10),
			"failure": map[string]any{"terms": map[string]any{"field": "parsed.server.failure_reason", "size": 10}, "aggs": map[string]any{"vehicles": map[string]any{"cardinality": map[string]any{"field": "parsed.server.vehicle_id"}}}},
			"detail":  terms("parsed.server.failure_detail", 5),
			"errors":  map[string]any{"filter": map[string]any{"term": map[string]any{"level": "error"}}, "aggs": map[string]any{"type": terms("parsed.server.error_type", 5), "logger": terms("parsed.server.logger", 5)}},
		},
	}
	resps, err := b.src.Msearch(b.ctx, logIndex, []any{edge, serverLogs})
	if err != nil {
		b.readErrors++
		fmt.Fprintf(&b.out, "\n## 로그\n\n> 로그를 읽지 못함: %s\n", oneLine(err.Error()))
		return
	}
	b.edgeLogSection(resps[0])
	b.serverLogSection(resps[1])
}

type esResp struct {
	Error *struct {
		Reason string `json:"reason"`
	} `json:"error"`
	Hits struct {
		Total struct {
			Value int64 `json:"value"`
		} `json:"total"`
	} `json:"hits"`
	Aggregations map[string]json.RawMessage `json:"aggregations"`
}

type bucket struct {
	Key      any     `json:"key"`
	DocCount float64 `json:"doc_count"`
	Bytes    struct {
		Value float64 `json:"value"`
	} `json:"bytes"`
	OK struct {
		DocCount float64 `json:"doc_count"`
	} `json:"ok"`
	Vehicles struct {
		Value float64 `json:"value"`
	} `json:"vehicles"`
}

func (r esResp) buckets(name string) []bucket {
	var a struct {
		Buckets []bucket `json:"buckets"`
	}
	_ = json.Unmarshal(r.Aggregations[name], &a)
	return a.Buckets
}

func (r esResp) value(name string) float64 {
	var a struct {
		Value float64 `json:"value"`
	}
	_ = json.Unmarshal(r.Aggregations[name], &a)
	return a.Value
}

// sub는 filter 집계 안의 집계를 꺼낸다.
func (r esResp) sub(name string) esResp {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(r.Aggregations[name], &m)
	return esResp{Aggregations: m}
}

func parseES(raw json.RawMessage) (esResp, error) {
	var r esResp
	if err := json.Unmarshal(raw, &r); err != nil {
		return r, err
	}
	if r.Error != nil {
		return r, fmt.Errorf("%s", r.Error.Reason)
	}
	return r, nil
}

func (b *builder) edgeLogSection(raw json.RawMessage) {
	b.out.WriteString("\n## CDN Edge 접근 로그\n\n")
	r, err := parseES(raw)
	if err != nil {
		b.readErrors++
		fmt.Fprintf(&b.out, "> 읽지 못함: %s\n", oneLine(err.Error()))
		return
	}
	if r.Hits.Total.Value == 0 {
		b.out.WriteString("접근 로그 없음\n")
		return
	}
	b.out.WriteString("| 항목 | 값 |\n| --- | --- |\n")
	b.row("요청", num(float64(r.Hits.Total.Value)))
	b.row("상태 코드", bucketText(r.buckets("status")))
	b.row("캐시", bucketText(r.buckets("cache")))
	b.row("거부·실패 이유", bucketText(r.buckets("reason")))
	b.row("전송량", gb(r.value("bytes")))
	var pc struct {
		Values map[string]*float64 `json:"values"`
	}
	_ = json.Unmarshal(r.Aggregations["time"], &pc)
	pv := func(k string) string {
		if v := pc.Values[k]; v != nil {
			return secOrDash(*v)
		}
		return "-"
	}
	b.row("요청 시간 p50 / p90 / p99", fmt.Sprintf("%s / %s / %s", pv("50.0"), pv("90.0"), pv("99.0")))
	if edges := r.buckets("edge"); len(edges) > 0 {
		b.out.WriteString("\n| Edge | 요청 | 200 | 전송량 |\n| --- | --- | --- | --- |\n")
		for _, e := range edges {
			fmt.Fprintf(&b.out, "| %s | %s | %s | %s |\n", cell(fmt.Sprint(e.Key)), num(e.DocCount), num(e.OK.DocCount), gb(e.Bytes.Value))
		}
	}
	if paths := r.sub("paths").buckets("p"); len(paths) > 0 {
		b.out.WriteString("\n| 많이 받은 경로 (200) | 건수 |\n| --- | --- |\n")
		for _, p := range paths {
			b.row(fmt.Sprint(p.Key), num(p.DocCount))
		}
	}
}

func (b *builder) serverLogSection(raw json.RawMessage) {
	b.out.WriteString("\n## OTA 서버 로그\n\n")
	r, err := parseES(raw)
	if err != nil {
		b.readErrors++
		fmt.Fprintf(&b.out, "> 읽지 못함: %s\n", oneLine(err.Error()))
		return
	}
	b.out.WriteString("| 항목 | 값 |\n| --- | --- |\n")
	b.row("로그", num(float64(r.Hits.Total.Value)))
	b.row("레벨", bucketText(r.buckets("level")))
	errs := r.sub("errors")
	b.row("에러 예외", bucketText(errs.buckets("type")))
	b.row("에러 로거", bucketText(errs.buckets("logger")))
	if fails := r.buckets("failure"); len(fails) > 0 {
		b.out.WriteString("\n| 업데이트 실패 사유 | 보고 | 차량 수(근삿값) |\n| --- | --- | --- |\n")
		for _, f := range fails {
			fmt.Fprintf(&b.out, "| %s | %s | %s |\n", cell(fmt.Sprint(f.Key)), num(f.DocCount), num(f.Vehicles.Value))
		}
	}
	if details := r.buckets("detail"); len(details) > 0 {
		b.out.WriteString("\n| 실패 상세 (상위 5) | 건수 |\n| --- | --- |\n")
		for _, d := range details {
			b.row(fmt.Sprint(d.Key), num(d.DocCount))
		}
	}
}

// verdict는 한눈에 볼 판정 줄이다.
func (b *builder) verdict() string {
	var lines []string
	check := func(name string, v float64, unit string) {
		switch {
		case v < 0:
			lines = append(lines, fmt.Sprintf("- %s: 읽지 못함", name))
		case v == 0:
			lines = append(lines, fmt.Sprintf("- %s: 없음", name))
		default:
			lines = append(lines, fmt.Sprintf("- **%s: %s%s**", name, num(v), unit))
		}
	}
	check("울린 알림", b.alerts, "개")
	check("서버 5xx", b.server5xx, "건")
	check("DB 커넥션 타임아웃", b.hikariTimeout, "건")
	check("DB 커넥션 대기 최대", b.hikariPending, "")
	check("파드 재시작", b.restarts, "회")
	check("Edge 5xx", b.edge5xx, "건")
	if b.updateOK >= 0 && b.updateFailed >= 0 {
		lines = append(lines, fmt.Sprintf("- 업데이트: 성공 %s, 실패 %s", num(b.updateOK), num(b.updateFailed)))
	}
	head := "\n## 판정\n\n"
	if b.readErrors > 0 {
		head += fmt.Sprintf("조회 %d개를 읽지 못해 일부 칸이 비어 있습니다.\n\n", b.readErrors)
	}
	return head + strings.Join(lines, "\n") + "\n"
}

func terms(field string, size int) map[string]any {
	return map[string]any{"terms": map[string]any{"field": field, "size": size}}
}

// PromDuration은 구간 길이를 PromQL 범위로 바꾼다. 최소 1분이다.
func PromDuration(d time.Duration) string {
	s := int64(math.Ceil(d.Seconds()))
	if s < 60 {
		s = 60
	}
	return fmt.Sprintf("%ds", s)
}

func num(v float64) string {
	if v == math.Trunc(v) {
		return groupDigits(int64(v))
	}
	return fmt.Sprintf("%.1f", v)
}

func numOrFail(v float64) string {
	if v < 0 {
		return "읽지 못함"
	}
	return num(v)
}

func groupDigits(n int64) string {
	s := fmt.Sprint(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var out []string
	for len(s) > 3 {
		out = append([]string{s[len(s)-3:]}, out...)
		s = s[:len(s)-3]
	}
	out = append([]string{s}, out...)
	r := strings.Join(out, ",")
	if neg {
		r = "-" + r
	}
	return r
}

func secOrDash(v float64) string {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return "-"
	}
	if v < 1 {
		return fmt.Sprintf("%.0fms", v*1000)
	}
	return fmt.Sprintf("%.1f초", v)
}

func gb(n float64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1fGB", n/(1<<30))
	}
	return fmt.Sprintf("%.1fMB", n/(1<<20))
}

func countText(m map[string]float64) string {
	if len(m) == 0 {
		return "-"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if m[keys[i]] != m[keys[j]] {
			return m[keys[i]] > m[keys[j]]
		}
		return keys[i] < keys[j]
	})
	parts := make([]string, len(keys))
	for i, k := range keys {
		name := k
		if name == "" {
			name = "(없음)"
		}
		parts[i] = name + " " + num(m[k])
	}
	return strings.Join(parts, ", ")
}

func bucketText(bs []bucket) string {
	m := map[string]float64{}
	for _, x := range bs {
		m[fmt.Sprint(x.Key)] += x.DocCount
	}
	return countText(m)
}

// cell은 표 칸을 깨는 글자를 바꾼다.
func cell(s string) string {
	return strings.ReplaceAll(oneLine(s), "|", "\\|")
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}
