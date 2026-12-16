// Package redact는 분석 계정(Claude Code)에게 넘기는 글에서 비밀값을 가리고 사설 IP를 VM 이름으로 바꾼다.
//
// 분석에는 어느 장비인지가 필요하므로 IP는 지우지 않는다. 대응표(hosts.json)에 있는 주소는 이름으로,
// 없는 사설 주소는 대역(`10.10.20.x`)으로 바꾸고, 공인 주소는 그대로 둔다. 토큰·서명·비밀번호는
// `[REDACTED]`로 바꾼다. 조회 래퍼(cmd/orbit-query)가 쓰고, 실행 서버(#102)는 Claude에게 넘기는
// 회차 보고서를 저장할 때 Default().String을 거친다.
package redact

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

// Mask는 가린 값 자리에 넣는 글이다.
const Mask = "[REDACTED]"

// rule은 가림 규칙 하나다. 정규식의 첫 묶음(이름·접두어)은 남기고 나머지를 Mask로 바꾼다.
type rule struct {
	re   *regexp.Regexp
	repl string
}

// secretKey는 값을 가릴 키 이름이다(끝이 이 낱말인 키: ADMIN_TOKEN, client_secret, DB_PASSWORD 등).
const secretKey = `[\w.-]*(?:password|passwd|secret|token)`

func keep(re string) rule { return rule{regexp.MustCompile(re), "${1}" + Mask} }

// rules는 위에서부터 차례로 적용한다. 헤더·서명처럼 형식이 분명한 것을 먼저 가린다.
var rules = []rule{
	// Authorization 헤더. 방식(Bearer·Basic 등)은 남긴다. `Authorization: x`, `authorization="x"`, JSON 모두.
	// 로그 줄이 JSON 문자열 안에 든 경우(Loki·Elasticsearch 응답의 `\"authorization\":\"Bearer x\"`)도 가린다.
	keep(`(?i)(\bauthorization\\?["']?\s*[:=]\s*\\?["']?(?:(?:bearer|basic|token|negotiate)\s+)?)[^\s"',;\\]+`),
	// Vault 토큰(서비스 hvs., 배치 hvb., 복구 hvr.).
	keep(`\b(hv[sbr]\.)[A-Za-z0-9_-]{20,}`),
	// Vault Transit 서명 `vault:v1:<base64>`. 키 버전은 남긴다.
	keep(`\b(vault:v\d+:)[A-Za-z0-9+/=_-]+`),
	// 서명 URL 쿼리(CDN `md5`, S3 `X-Amz-Signature` 등). 만료 시각(expires)은 분석에 쓰므로 남긴다.
	keep(`(?i)([?&](?:md5|signature|sig|x-amz-signature|x-amz-credential|x-amz-security-token|key-pair-id|policy)=)[^&\s"'#<>]+`),
	// key=value 형식(ADMIN_TOKEN=, client_secret=, ?token= 포함).
	keep(`(?i)(\b` + secretKey + `\s*=\s*["']?)[^\s"'&,;]+`),
	// JSON 문자열 값 `"password": "..."`, `"adminToken": "..."`.
	{regexp.MustCompile(`(?i)("` + secretKey + `"\s*:\s*")(?:[^"\\]|\\.)+"`), "${1}" + Mask + `"`},
	// JSON 문자열 안에 든 JSON(Loki·Elasticsearch 응답의 로그 줄) `\"password\":\"...\"`.
	{regexp.MustCompile(`(?i)(\\"` + secretKey + `\\"\s*:\s*\\")(?:[^"\\]|\\[^"])+\\"`), "${1}" + Mask + `\"`},
	// YAML·로그의 `password: ...` (kubectl -o yaml, ConfigMap, 앱 로그).
	keep(`(?i)(\b` + secretKey + `[ \t]*:[ \t]+["']?)[^\s"',;]+`),
	// 컨테이너 env 이름·값 쌍(kubectl -o yaml `name: DB_PASSWORD` 다음 줄 `value: ...`).
	keep(`(?i)(\bname:[ \t]*["']?` + secretKey + `["']?[ \t]*\r?\n[ \t]*value:[ \t]*["']?)[^\s"']+`),
	// 컨테이너 env 이름·값 쌍(kubectl -o json `"name": "DB_PASSWORD", "value": "..."`).
	{regexp.MustCompile(`(?i)("name"\s*:\s*"` + secretKey + `"\s*,\s*"value"\s*:\s*")(?:[^"\\]|\\.)+"`), "${1}" + Mask + `"`},
}

// ipv4는 IPv4 모양의 글이다. 앞뒤가 숫자·점으로 이어지는 경우(버전 `1.10.20.3.4`)는 replaceIPs가 거른다.
var ipv4 = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)

// cgnat는 Tailscale이 쓰는 공유 주소 대역이다. netip.Addr.IsPrivate에 들지 않지만 사설로 본다.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// Filter는 가림 규칙과 주소 → 이름 대응표다. 값을 바꾸지 않으므로 여러 고루틴이 함께 써도 된다.
type Filter struct {
	hosts   map[netip.Addr]string
	secrets []string
}

// New는 대응표 hosts로 필터를 만든다. 보통은 내장 대응표를 쓰는 Default를 쓴다.
func New(hosts map[netip.Addr]string) *Filter {
	return &Filter{hosts: hosts}
}

// WithSecrets는 values 글 자체도 가리는 필터를 돌려준다. 조회 래퍼가 자기 자격증명이 응답에
// 되비쳐 나오는 경우를 막는 데 쓴다. 4자보다 짧은 값은 흔한 글과 겹치므로 넣지 않는다.
func (f *Filter) WithSecrets(values ...string) *Filter {
	out := &Filter{hosts: f.hosts, secrets: append([]string(nil), f.secrets...)}
	for _, v := range values {
		if len(v) >= 4 {
			out.secrets = append(out.secrets, v)
		}
	}
	return out
}

// String은 s의 비밀값을 가리고 사설 IP를 이름이나 대역으로 바꾼다.
func (f *Filter) String(s string) string {
	for _, v := range f.secrets {
		s = strings.ReplaceAll(s, v, Mask)
	}
	for _, r := range rules {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	return f.replaceIPs(s)
}

func (f *Filter) replaceIPs(s string) string {
	locs := ipv4.FindAllStringIndex(s, -1)
	if locs == nil {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		if partOfLonger(s, start, end) {
			continue
		}
		addr, err := netip.ParseAddr(s[start:end])
		if err != nil {
			continue // 256 같은 범위 밖 숫자
		}
		b.WriteString(s[last:start])
		b.WriteString(f.addrText(addr, s[start:end]))
		last = end
	}
	b.WriteString(s[last:])
	return b.String()
}

// addrText는 주소 하나를 바꾼 글이다. 대응표에 있으면 이름, 없는 사설 주소면 대역, 그 밖은 그대로다.
func (f *Filter) addrText(addr netip.Addr, orig string) string {
	if name, ok := f.hosts[addr]; ok {
		return name
	}
	if addr.IsPrivate() || cgnat.Contains(addr) {
		b := addr.As4()
		return fmt.Sprintf("%d.%d.%d.x", b[0], b[1], b[2])
	}
	return orig
}

// partOfLonger는 찾은 주소가 더 긴 점·숫자 열(`1.2.3.4.5`, `v10.10.0.1.2`)의 일부인지 본다.
func partOfLonger(s string, start, end int) bool {
	if start >= 2 && s[start-1] == '.' && isDigit(s[start-2]) {
		return true
	}
	return end+1 < len(s) && s[end] == '.' && isDigit(s[end+1])
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }
