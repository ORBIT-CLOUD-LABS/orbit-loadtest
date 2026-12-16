// orbit-analysis는 io 분석 계정(orbit-analysis)으로 Claude Code를 headless(`claude -p`)로 한 번 부르는 명령이다(#108).
//
// 실행 서버가 소켓(init/orbit-analysis.socket)에 붙으면 systemd가 분석 계정으로 이 명령을 띄운다
// (init/orbit-analysis@.service, 표준 입출력이 소켓). 요청 한 줄(analysis.Request)을 읽어 정한 인자·제한 시간으로
// Claude를 부르고, Claude 기록(stream-json)을 그대로 소켓으로 돌려준 뒤 끝 줄(analysis.Done)을 쓴다.
// 무엇을 읽고 쓰는지는 분석 지침(analysis/CLAUDE.md), 허용하는 도구는 Claude Code 설정(analysis/settings.json)이다.
// 설치는 docs/io-setup.md "실행 서버가 분석 계정을 부르는 길".
package main

import (
	"bytes"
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
	// claudeDir는 분석 계정 Claude Code 설정 폴더(~/.claude), reference는 설치 스크립트가 root 소유로 둔
	// 설치본 폴더다. reference가 비면 대조하지 않는다.
	claudeDir, reference string
}

// claudeFiles는 Claude를 부르기 전에 설치본과 대조하는 지침·권한 파일이다(analysis/).
var claudeFiles = []string{"CLAUDE.md", "settings.json"}

func main() {
	fs := flag.NewFlagSet("orbit-analysis", flag.ExitOnError)
	claude := fs.String("claude", "/home/orbit-analysis/.local/bin/claude", "Claude Code 실행 파일")
	data := fs.String("data", analysis.DefaultData, "실행 서버 작업 폴더")
	reference := fs.String("reference", "/usr/local/share/orbit-analysis", "Claude Code 지침·설정 설치본 폴더(root 소유). ~/.claude의 파일이 이것과 다르면 부르지 않는다")
	_ = fs.Parse(os.Args[1:])
	home, _ := os.UserHomeDir()
	r := runner{claude: *claude, dirs: analysis.Dirs{Data: *data}, stderr: os.Stderr, timeout: analysis.Mode.Timeout,
		claudeDir: filepath.Join(home, ".claude"), reference: *reference}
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

// errPeerGone은 실행 서버가 소켓을 닫은 것이다(실행 서버 재시작·제한 시간). 남은 Claude를 바로 끝내야
// 소켓(MaxConnections=1)이 다음 호출을 받는다.
var errPeerGone = errors.New("실행 서버가 연결을 끊었습니다")

// serve는 요청 하나를 처리하고 끝 줄을 쓴다. 요청 뒤 입력이 끝나면(실행 서버가 연결을 닫음) Claude를 끝낸다.
func (r runner) serve(ctx context.Context, in io.Reader, out io.Writer) error {
	req, err := analysis.ReadRequest(in)
	if err == nil {
		var cancel context.CancelCauseFunc
		ctx, cancel = context.WithCancelCause(ctx)
		defer cancel(nil)
		go func() {
			_, _ = io.Copy(io.Discard, in)
			cancel(errPeerGone)
		}()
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
	if err := r.checkSettings(); err != nil {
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
	if cause := context.Cause(ctx); errors.Is(cause, errPeerGone) {
		return cause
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

// checkSettings는 ~/.claude의 지침·권한 파일이 설치본과 같은지 본다. 분석 계정은 ~/.claude 폴더 주인이라
// root 소유 파일도 지우고 새로 만들 수 있으므로, 바뀐 설정(넓힌 권한)으로는 부르지 않는다.
func (r runner) checkSettings() error {
	if r.reference == "" {
		return nil
	}
	for _, name := range claudeFiles {
		want, err := os.ReadFile(filepath.Join(r.reference, name))
		if err != nil {
			return fmt.Errorf("Claude Code %s 설치본: %w", name, err)
		}
		got, err := os.ReadFile(filepath.Join(r.claudeDir, name))
		if err != nil || !bytes.Equal(got, want) {
			return fmt.Errorf("%s가 설치본(%s)과 달라 부르지 않습니다. install.sh로 다시 설치하십시오",
				filepath.Join(r.claudeDir, name), r.reference)
		}
	}
	return nil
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
