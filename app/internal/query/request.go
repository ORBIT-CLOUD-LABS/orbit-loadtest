// Package query는 분석 계정(Claude Code)이 쓰는 조회 래퍼 orbit-query의 허용 목록과 조회다.
//
// 받는 조회는 Grafana(Prometheus·Loki 데이터 소스 프록시 포함) GET, Elasticsearch 검색,
// astra의 `kubectl get`·`logs`, 서비스 로그(journalctl)뿐이다. 목록 밖은 Parse가 ErrNotAllowed로
// 거부한다. 결과는 부르는 쪽(cmd/orbit-query)이 redact 필터를 거쳐 내보낸다.
package query

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
)

// ErrNotAllowed는 허용 목록 밖의 조회다.
var ErrNotAllowed = errors.New("허용하지 않는 조회입니다")

// Kind는 조회 대상이다.
type Kind int

const (
	// KindGrafana는 Grafana HTTP API GET이다. Path에 쿼리 문자열까지 들어 있다.
	KindGrafana Kind = iota + 1
	// KindSearch는 Elasticsearch `<Index>/_search?q=<Query>`다.
	KindSearch
	// KindAstra는 astra에서 도는 읽기 명령이다. Remote가 명령과 인자다.
	KindAstra
)

// Request는 검사를 통과한 조회 하나다.
type Request struct {
	Kind   Kind
	Path   string
	Index  string
	Query  string
	Size   int
	Remote []string
}

// Usage는 명령 사용법이다.
const Usage = `사용법: orbit-query <조회> ...

  prom query [-time T] <PromQL>                     Prometheus 즉시 조회 (Grafana 프록시)
  prom range [-start T] [-end T] [-step 30s] <PromQL> Prometheus 구간 조회
  grafana <경로>                                     Grafana API GET (검색·대시보드·annotation·데이터 소스 조회만)
  search [-size N] <인덱스> <Lucene 쿼리>            Elasticsearch 검색 (최근 순)
  kubectl get|logs <인자...>                         astra의 읽기 전용 kubeconfig로 kubectl
                                                    (클러스터는 --context ota-main|ota-sub|cdn-main|cdn-sub)
  journal [-since T] [-until T] [-lines N] <유닛>   astra 서비스 로그 (journalctl)

T는 RFC3339, 유닉스 초, 또는 지금부터 얼마 전(1h, 30m)이다.
출력의 토큰·서명·비밀번호는 가려지고 사설 IP는 VM 이름(없으면 대역)으로 바뀐다.`

// Parse는 명령 인자(프로그램 이름 뺌)를 검사해 조회로 바꾼다. now는 상대 시각의 기준이다.
func Parse(args []string, now time.Time) (Request, error) {
	if len(args) == 0 {
		return Request{}, fmt.Errorf("%w: 조회 종류가 없습니다", ErrNotAllowed)
	}
	switch args[0] {
	case "prom":
		return parseProm(args[1:], now)
	case "grafana":
		if len(args) != 2 {
			return Request{}, fmt.Errorf("%w: grafana <경로> 하나만 받습니다", ErrNotAllowed)
		}
		return grafanaRequest(args[1])
	case "search":
		return parseSearch(args[1:])
	case "kubectl":
		return parseKubectl(args[1:])
	case "journal":
		return parseJournal(args[1:], now)
	}
	return Request{}, fmt.Errorf("%w: %q", ErrNotAllowed, args[0])
}

func newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrNotAllowed, fs.Name(), err)
	}
	return nil
}

// prometheusPath는 Prometheus 데이터 소스 프록시 경로다.
const prometheusPath = "/api/datasources/proxy/uid/" + grafana.PrometheusUID + "/api/v1/"

func unixText(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }

func parseProm(args []string, now time.Time) (Request, error) {
	if len(args) == 0 {
		return Request{}, fmt.Errorf("%w: prom query 또는 prom range", ErrNotAllowed)
	}
	fs := newFlags("prom " + args[0])
	q := url.Values{}
	endpoint := "query"
	switch args[0] {
	case "query":
		at := fs.String("time", "", "")
		if err := parseFlags(fs, args[1:]); err != nil {
			return Request{}, err
		}
		if *at != "" {
			t, err := parseTime(*at, now)
			if err != nil {
				return Request{}, err
			}
			q.Set("time", unixText(t))
		}
	case "range":
		endpoint = "query_range"
		start := fs.String("start", "1h", "")
		end := fs.String("end", "0s", "")
		step := fs.Duration("step", 30*time.Second, "")
		if err := parseFlags(fs, args[1:]); err != nil {
			return Request{}, err
		}
		s, err := parseTime(*start, now)
		if err != nil {
			return Request{}, err
		}
		e, err := parseTime(*end, now)
		if err != nil {
			return Request{}, err
		}
		if !s.Before(e) || *step <= 0 {
			return Request{}, fmt.Errorf("%w: start는 end보다 앞이고 step은 0보다 커야 합니다", ErrNotAllowed)
		}
		q.Set("start", unixText(s))
		q.Set("end", unixText(e))
		q.Set("step", strconv.FormatFloat(step.Seconds(), 'f', -1, 64))
	default:
		return Request{}, fmt.Errorf("%w: prom %q", ErrNotAllowed, args[0])
	}
	if fs.NArg() != 1 || strings.TrimSpace(fs.Arg(0)) == "" {
		return Request{}, fmt.Errorf("%w: PromQL 하나를 줍니다", ErrNotAllowed)
	}
	q.Set("query", fs.Arg(0))
	return Request{Kind: KindGrafana, Path: prometheusPath + endpoint + "?" + q.Encode()}, nil
}

// grafanaPaths는 받는 Grafana API 경로다. 모두 읽기이고 GET으로만 부른다. 데이터 소스 설정
// (`/api/datasources`)처럼 접속 정보가 나오는 경로는 넣지 않는다.
var grafanaPaths = []*regexp.Regexp{
	regexp.MustCompile(`^/api/search$`),
	regexp.MustCompile(`^/api/dashboards/uid/[A-Za-z0-9_-]+$`),
	regexp.MustCompile(`^/api/annotations$`),
	regexp.MustCompile(`^/api/datasources/proxy/uid/[A-Za-z0-9_-]+/api/v1/(query|query_range|series|labels|label/[A-Za-z0-9_]+/values|metadata|rules|alerts|targets)$`),
	regexp.MustCompile(`^/api/datasources/proxy/uid/[A-Za-z0-9_-]+/loki/api/v1/(query|query_range|series|labels|label/[A-Za-z0-9_]+/values)$`),
}

func grafanaRequest(raw string) (Request, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Fragment != "" || u.RawPath != "" {
		return Request{}, fmt.Errorf("%w: grafana 경로는 /api/... 형식입니다", ErrNotAllowed)
	}
	for _, re := range grafanaPaths {
		if re.MatchString(u.Path) {
			return Request{Kind: KindGrafana, Path: u.RequestURI()}, nil
		}
	}
	return Request{}, fmt.Errorf("%w: grafana %s", ErrNotAllowed, u.Path)
}

// indexPattern은 검색할 수 있는 인덱스 이름(와일드카드 포함)이다. `_`로 시작하는 시스템 API와
// 여러 경로 조각은 받지 않는다.
var indexPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.*-]{0,99}$`)

const maxSearchSize = 500

func parseSearch(args []string) (Request, error) {
	fs := newFlags("search")
	size := fs.Int("size", 50, "")
	if err := parseFlags(fs, args); err != nil {
		return Request{}, err
	}
	if fs.NArg() != 2 || !indexPattern.MatchString(fs.Arg(0)) {
		return Request{}, fmt.Errorf("%w: search <인덱스> <Lucene 쿼리>", ErrNotAllowed)
	}
	if *size < 1 || *size > maxSearchSize {
		return Request{}, fmt.Errorf("%w: -size는 1~%d입니다", ErrNotAllowed, maxSearchSize)
	}
	return Request{Kind: KindSearch, Index: fs.Arg(0), Query: fs.Arg(1), Size: *size}, nil
}

// safeArg는 astra로 넘기는 인자 글자다. SSH는 인자를 공백으로 이어 보내므로 따옴표·공백·셸
// 특수 문자를 막아 강제 명령이 공백으로 나눠도 같은 인자가 되게 한다.
var safeArg = regexp.MustCompile(`^[A-Za-z0-9._:/=,@%+-]{1,253}$`)

// kubectlFlags는 받는 kubectl 플래그와 값을 받는지다. 대상·자격증명을 바꾸는 플래그(--kubeconfig,
// --server, --token, --as 등)와 끝나지 않는 플래그(-f, -w)는 목록에 없어 거부된다. --context는 astra의
// 읽기 전용 kubeconfig 안에서 클러스터만 고르므로 kubectlContexts 값만 받는다.
// astra 강제 명령(infra-query/orbit-query-astra.sh)도 같은 목록으로 한 번 더 본다.
var kubectlFlags = map[string]bool{
	"-n": true, "--namespace": true, "-A": false, "--all-namespaces": false,
	"-l": true, "--selector": true, "--field-selector": true,
	"-o": true, "--output": true, "--show-labels": false, "--no-headers": false, "--sort-by": true,
	"-c": true, "--container": true, "--all-containers": false, "--prefix": false,
	"--tail": true, "--since": true, "--since-time": true, "--timestamps": false,
	"-p": false, "--previous": false, "--limit-bytes": true,
	"--context": true,
}

// kubectlContexts는 astra 읽기 전용 kubeconfig의 context(클러스터) 이름이다.
var kubectlContexts = map[string]bool{"ota-main": true, "ota-sub": true, "cdn-main": true, "cdn-sub": true}

var kubectlOutputs = map[string]bool{"wide": true, "yaml": true, "json": true, "name": true}

func parseKubectl(args []string) (Request, error) {
	if len(args) < 2 || (args[0] != "get" && args[0] != "logs") {
		return Request{}, fmt.Errorf("%w: kubectl은 get·logs만 받습니다", ErrNotAllowed)
	}
	for i := 1; i < len(args); i++ {
		a := args[i]
		if !safeArg.MatchString(a) {
			return Request{}, fmt.Errorf("%w: kubectl 인자 %q", ErrNotAllowed, a)
		}
		if !strings.HasPrefix(a, "-") {
			if args[0] == "get" && namesSecret(a) {
				return Request{}, fmt.Errorf("%w: secret은 조회하지 않습니다", ErrNotAllowed)
			}
			continue
		}
		name, value, hasValue := strings.Cut(a, "=")
		takesValue, ok := kubectlFlags[name]
		if !ok || (hasValue && !takesValue) {
			return Request{}, fmt.Errorf("%w: kubectl 플래그 %s", ErrNotAllowed, name)
		}
		if takesValue && !hasValue {
			if i+1 >= len(args) || !safeArg.MatchString(args[i+1]) {
				return Request{}, fmt.Errorf("%w: kubectl %s 값이 없습니다", ErrNotAllowed, name)
			}
			i++
			value = args[i]
		}
		// 값 자리에 플래그를 넣으면 kubectl이 그 값을 다음 플래그처럼 읽을 수 있다
		if takesValue && (value == "" || strings.HasPrefix(value, "-")) {
			return Request{}, fmt.Errorf("%w: kubectl %s 값 %q", ErrNotAllowed, name, value)
		}
		if (name == "-o" || name == "--output") && !kubectlOutputs[value] {
			return Request{}, fmt.Errorf("%w: kubectl -o는 wide·yaml·json·name만 받습니다", ErrNotAllowed)
		}
		if name == "--context" && !kubectlContexts[value] {
			return Request{}, fmt.Errorf("%w: kubectl --context는 ota-main·ota-sub·cdn-main·cdn-sub만 받습니다", ErrNotAllowed)
		}
	}
	return Request{Kind: KindAstra, Remote: append([]string{"kubectl"}, args...)}, nil
}

// namesSecret은 get 대상(`secrets`, `pods,secret`, `secret/x`)에 secret이 있는지 본다.
func namesSecret(arg string) bool {
	kinds, _, _ := strings.Cut(arg, "/")
	for k := range strings.SplitSeq(strings.ToLower(kinds), ",") {
		if k == "secret" || k == "secrets" || strings.HasPrefix(k, "secrets.") || strings.HasPrefix(k, "secret.") {
			return true
		}
	}
	return false
}

var unitPattern = regexp.MustCompile(`^[A-Za-z0-9@._:-]{1,128}$`)

const maxJournalLines = 5000

func parseJournal(args []string, now time.Time) (Request, error) {
	fs := newFlags("journal")
	since := fs.String("since", "1h", "")
	until := fs.String("until", "", "")
	lines := fs.Int("lines", 500, "")
	if err := parseFlags(fs, args); err != nil {
		return Request{}, err
	}
	if fs.NArg() != 1 || !unitPattern.MatchString(fs.Arg(0)) {
		return Request{}, fmt.Errorf("%w: journal <유닛>", ErrNotAllowed)
	}
	if *lines < 1 || *lines > maxJournalLines {
		return Request{}, fmt.Errorf("%w: -lines는 1~%d입니다", ErrNotAllowed, maxJournalLines)
	}
	s, err := parseTime(*since, now)
	if err != nil {
		return Request{}, err
	}
	remote := []string{"journalctl", "-u", fs.Arg(0), "--no-pager", "-o", "short-iso", "-n", strconv.Itoa(*lines), "--since", "@" + unixText(s)}
	if *until != "" {
		u, err := parseTime(*until, now)
		if err != nil {
			return Request{}, err
		}
		remote = append(remote, "--until", "@"+unixText(u))
	}
	return Request{Kind: KindAstra, Remote: remote}, nil
}

// parseTime은 RFC3339, 유닉스 초, 또는 now에서 뺄 기간(1h, 30m)을 받는다.
func parseTime(s string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Unix(n, 0), nil
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("%w: 시각 %q (RFC3339, 유닉스 초, 1h 같은 기간)", ErrNotAllowed, s)
}
