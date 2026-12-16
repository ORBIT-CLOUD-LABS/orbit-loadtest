// orbit-query는 분석 계정(Claude Code)이 지표·로그를 읽는 단 하나의 조회 명령이다.
//
// 래퍼 계정으로 실행되고(sudo -u orbit-query), 그 계정만 읽는 설정 파일(/etc/orbit-query/config.json)의
// 읽기 전용 자격증명을 쓴다. 허용 목록 밖 조회는 거부하고, 결과와 오류는 모두 redact 필터를 거쳐
// 토큰·서명을 가리고 사설 IP를 VM 이름으로 바꿔 내보낸다. 설치는 docs/io-setup.md.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/query"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/redact"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	filter := redact.Default()
	fail := func(code int, err error) int {
		fmt.Fprintln(os.Stderr, "orbit-query:", filter.String(err.Error()))
		return code
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(os.Stderr, query.Usage)
		return 2
	}
	req, err := query.Parse(args, time.Now())
	if err != nil {
		fmt.Fprintln(os.Stderr, query.Usage)
		return fail(2, err)
	}
	cfg, err := query.LoadConfig(query.DefaultConfigPath)
	if err != nil {
		return fail(1, err)
	}
	filter = filter.WithSecrets(cfg.Secrets()...)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	out, err := query.Runner{Config: cfg}.Run(ctx, req)
	if len(out) > 0 {
		_, _ = io.WriteString(os.Stdout, filter.String(string(out)))
	}
	if err != nil {
		if errors.Is(err, query.ErrNotAllowed) {
			return fail(2, err)
		}
		return fail(1, err)
	}
	return 0
}
