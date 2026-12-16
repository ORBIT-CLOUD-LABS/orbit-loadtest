package query

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// MaxOutput는 조회 결과 한 번의 크기 한도다. 넘는 부분은 자르고 표시를 붙인다.
const MaxOutput = 16 << 20

// timeout은 조회 한 번의 제한 시간이다.
const timeout = 2 * time.Minute

// Runner는 검사를 통과한 조회를 실행한다.
type Runner struct {
	Config Config
	// HTTP가 nil이면 Grafana·Elasticsearch마다 기본 클라이언트를 만든다(테스트는 바꿔 끼운다).
	HTTP *http.Client
	// Command는 ssh 프로세스를 만든다. nil이면 exec.CommandContext다.
	Command func(ctx context.Context, name string, args ...string) *exec.Cmd
}

// Run은 조회를 실행하고 결과를 돌려준다. 결과는 아직 가리지 않은 원문이다.
func (r Runner) Run(ctx context.Context, req Request) ([]byte, error) {
	switch req.Kind {
	case KindGrafana:
		return r.grafana(ctx, req)
	case KindSearch:
		return r.search(ctx, req)
	case KindAstra:
		return r.astra(ctx, req)
	}
	return nil, fmt.Errorf("%w: 조회 종류 %d", ErrNotAllowed, req.Kind)
}

func (r Runner) grafana(ctx context.Context, req Request) ([]byte, error) {
	c := r.Config.Grafana
	if c.URL == "" || c.Token == "" {
		return nil, fmt.Errorf("grafana: %w", errNotConfigured)
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.URL, "/")+req.Path, nil)
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("Authorization", "Bearer "+c.Token)
	return do(r.HTTP, hreq)
}

func (r Runner) search(ctx context.Context, req Request) ([]byte, error) {
	c := r.Config.Elasticsearch
	if c.URL == "" || c.Username == "" {
		return nil, fmt.Errorf("elasticsearch: %w", errNotConfigured)
	}
	q := url.Values{
		"q":                  {req.Query},
		"size":               {strconv.Itoa(req.Size)},
		"sort":               {"@timestamp:desc"},
		"ignore_unavailable": {"true"},
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.URL, "/")+"/"+url.PathEscape(req.Index)+"/_search?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	hreq.SetBasicAuth(c.Username, c.Password)
	hc := r.HTTP
	if hc == nil && c.CACert != "" {
		if hc, err = caClient(c.CACert); err != nil {
			return nil, err
		}
	}
	return do(hc, hreq)
}

func caClient(path string) (*http.Client, error) {
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("elasticsearch CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("elasticsearch CA: %s에 인증서가 없습니다", path)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return &http.Client{Transport: tr, Timeout: timeout}, nil
}

func do(hc *http.Client, req *http.Request) ([]byte, error) {
	if hc == nil {
		hc = &http.Client{Timeout: timeout}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := readLimited(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return body, fmt.Errorf("%s %s: HTTP %d", req.Method, req.URL.Path, resp.StatusCode)
	}
	return body, nil
}

func readLimited(rd io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(rd, MaxOutput+1))
	if len(b) > MaxOutput {
		// 비밀값 중간에서 잘리면 가림 규칙이 맞지 않아 앞부분이 새므로, 마지막 구분 글자(줄바꿈·공백·쉼표·&)
		// 앞에서 자른다.
		cut := MaxOutput
		if i := bytes.LastIndexAny(b[:MaxOutput], "\n ,&"); i >= 0 {
			cut = i
		}
		b = append(b[:cut], "\n… (결과가 16MB를 넘어 잘림)\n"...)
	}
	return b, err
}

// sshArgs는 astra 읽기 명령을 부르는 ssh 인자다. 래퍼 계정의 ssh 설정(~/.ssh/config)을 읽지 않고,
// 알려진 호스트 키만 받으며, 이 키 하나로만 붙는다.
func (c AstraConfig) sshArgs(remote []string) []string {
	args := []string{
		"-F", "none",
		"-i", c.IdentityFile,
		"-o", "IdentitiesOnly=yes",
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile=" + c.KnownHostsFile,
		"-o", "ConnectTimeout=10",
		c.User + "@" + c.Host,
		"--",
	}
	return append(args, remote...)
}

func (r Runner) astra(ctx context.Context, req Request) ([]byte, error) {
	c := r.Config.Astra
	if c.Host == "" || c.User == "" || c.IdentityFile == "" || c.KnownHostsFile == "" {
		return nil, fmt.Errorf("astra: %w", errNotConfigured)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	command := r.Command
	if command == nil {
		command = exec.CommandContext
	}
	cmd := command(ctx, "ssh", c.sshArgs(req.Remote)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &limitedWriter{w: &stderr, n: 64 << 10}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	out, readErr := readLimited(stdout)
	_, _ = io.Copy(io.Discard, stdout) // 한도를 넘은 나머지를 비워야 ssh가 막히지 않고 끝난다
	if err := cmd.Wait(); err != nil {
		return out, fmt.Errorf("%s: %v: %s", req.Remote[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, readErr
}

// limitedWriter는 n바이트까지만 쓰고 나머지는 버린다(ssh 오류 출력이 끝없이 늘지 않게).
type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		l.n -= k
		_, _ = l.w.Write(p[:k])
	}
	return len(p), nil
}
