// orbit-analysis는 io 분석 계정(orbit-analysis)으로 Claude Code를 headless(`claude -p`)로 한 번 부르는 명령이다(#108).
//
// 실행 서버가 소켓(init/orbit-analysis.socket)에 붙으면 systemd가 분석 계정으로 이 명령을 띄운다
// (init/orbit-analysis@.service, 표준 입출력이 소켓). 요청 한 줄(analysis.Request)을 읽어 정한 인자·제한 시간으로
// Claude를 부르고, Claude 기록(stream-json)을 그대로 소켓으로 돌려준 뒤 끝 줄(analysis.Done)을 쓴다.
// 무엇을 읽고 쓰는지는 분석 지침(analysis/CLAUDE.md), 허용하는 도구는 Claude Code 설정(analysis/settings.json)이다.
// 설치는 docs/io-setup.md "실행 서버가 분석 계정을 부르는 길".
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/analysis"
)

// tokenCredential은 unit LoadCredential로 받는 무인 실행 토큰(`claude setup-token`) 이름이다.
const tokenCredential = "claude-token"

// maxTurns는 한 번 부를 때 Claude가 도는 횟수 상한이다. 제한 시간과 함께 끝없이 돌지 않게 한다.
var maxTurns = map[analysis.Mode]int{analysis.ModeAnalyze: 100, analysis.ModeRecover: 30}

type runner struct {
	claude string
	dirs   analysis.Dirs
	// token은 무인 실행 토큰 파일이다. 비었거나 없으면 분석 계정의 로그인(~/.claude)을 쓴다.
	token   string
	stderr  io.Writer
	timeout func(analysis.Mode) time.Duration
}

func main() {
	fs := flag.NewFlagSet("orbit-analysis", flag.ExitOnError)
	claude := fs.String("claude", "/home/orbit-analysis/.local/bin/claude", "Claude Code 실행 파일")
	data := fs.String("data", analysis.DefaultData, "실행 서버 작업 폴더")
	_ = fs.Parse(os.Args[1:])
	r := runner{claude: *claude, dirs: analysis.Dirs{Data: *data}, stderr: os.Stderr, timeout: analysis.Mode.Timeout}
	if d := os.Getenv("CREDENTIALS_DIRECTORY"); d != "" {
		r.token = filepath.Join(d, tokenCredential)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := r.serve(ctx, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "orbit-analysis:", err)
		os.Exit(1)
	}
}

// serve는 요청 하나를 처리하고 끝 줄을 쓴다.
func (r runner) serve(ctx context.Context, in io.Reader, out io.Writer) error {
	req, err := analysis.ReadRequest(in)
	if err == nil {
		err = r.call(ctx, req, out)
	}
	return errors.Join(err, analysis.WriteDone(out, err))
}

// call은 Claude를 한 번 부른다. 작업 폴더는 회차 분석 결과 폴더다.
func (r runner) call(ctx context.Context, req analysis.Request, out io.Writer) error {
	text, err := prompt(r.dirs, req)
	if err != nil {
		return err
	}
	dir := r.dirs.Result(req.RunID)
	if err := os.MkdirAll(dir, 0o770); err != nil {
		return fmt.Errorf("분석 결과 폴더: %w", err)
	}
	env, err := r.env()
	if err != nil {
		return err
	}
	limit := r.timeout(req.Mode)
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.claude, args(text, req.Mode)...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, out, r.stderr
	ownGroup(cmd)
	cmd.WaitDelay = 10 * time.Second
	err = cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("Claude 제한 시간 %s 초과", limit)
	}
	if err != nil {
		return fmt.Errorf("Claude 실행: %w", err)
	}
	return nil
}

// args는 Claude Code 인자다. 설정은 분석 계정 사용자 설정(~/.claude/settings.json)만 읽고(작업 폴더의 프로젝트
// 설정·hook은 읽지 않음), 허용하지 않은 도구는 묻지 않고 거부한다(dontAsk). 기록은 stream-json으로 소켓에 낸다.
func args(prompt string, m analysis.Mode) []string {
	return []string{
		"-p", prompt,
		"--output-format", "stream-json", "--verbose",
		"--permission-mode", "dontAsk",
		"--setting-sources", "user",
		"--max-turns", fmt.Sprint(maxTurns[m]),
	}
}

// env는 Claude 환경이다. 무인 실행 토큰이 있으면 CLAUDE_CODE_OAUTH_TOKEN으로 넘긴다(값은 남기지 않는다).
func (r runner) env() ([]string, error) {
	env := os.Environ()
	if r.token == "" {
		return env, nil
	}
	b, err := os.ReadFile(r.token)
	if errors.Is(err, os.ErrNotExist) {
		return env, nil
	}
	if err != nil {
		return nil, fmt.Errorf("무인 실행 토큰 읽기: %w", err)
	}
	if tok := strings.TrimSpace(string(b)); tok != "" {
		env = append(env, "CLAUDE_CODE_OAUTH_TOKEN="+tok)
	}
	return env, nil
}
