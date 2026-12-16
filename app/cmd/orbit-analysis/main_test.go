package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/analysis"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/recovery"
)

// fakeClaude는 인자·작업 폴더·토큰을 파일에 남기고 stream-json 두 줄을 내는 가짜 claude다.
const fakeClaude = `#!/bin/sh
printf '%s\n' "$@" >"$OUT/args"
pwd >"$OUT/cwd"
printf '%s' "${CLAUDE_CODE_OAUTH_TOKEN:-}" >"$OUT/token"
[ -z "$SLEEP" ] || sleep "$SLEEP"
echo '{"type":"assistant","message":{"content":[{"type":"tool_use","id":"1","name":"Read","input":{}}]}}'
echo '{"type":"result","subtype":"success","is_error":false,"result":"끝"}'
`

type rig struct {
	r   runner
	out string
}

func newRig(t *testing.T) rig {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("셸 스크립트 가짜 claude")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	require.NoError(t, os.Mkdir(out, 0o755))
	claude := filepath.Join(dir, "claude")
	require.NoError(t, os.WriteFile(claude, []byte(fakeClaude), 0o755))
	t.Setenv("OUT", out)
	t.Setenv("SLEEP", "")
	return rig{
		r: runner{claude: claude, dirs: analysis.Dirs{Data: filepath.Join(dir, "data")}, stderr: &bytes.Buffer{},
			timeout: analysis.Mode.Timeout},
		out: out,
	}
}

func (g rig) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(g.out, name))
	require.NoError(t, err)
	return string(b)
}

// serve는 실행 서버처럼 요청을 쓰고 끝날 때까지 연결(입력)을 열어 둔다.
func serve(t *testing.T, r runner, req string) (analysis.Transcript, error) {
	t.Helper()
	pr, pw := io.Pipe()
	defer pw.Close()
	go func() { _, _ = io.WriteString(pw, req+"\n") }()
	var out bytes.Buffer
	err := r.serve(context.Background(), pr, &out)
	tr, rerr := analysis.ReadTranscript(&out, &bytes.Buffer{})
	require.NoError(t, rerr)
	return tr, err
}

func TestServeRunsClaudeInResultDirAndStreamsTranscript(t *testing.T) {
	g := newRig(t)
	g.r.token = filepath.Join(t.TempDir(), "claude-token")
	require.NoError(t, os.WriteFile(g.r.token, []byte("sk-ant-oat01-test\n"), 0o600))

	tr, err := serve(t, g.r, `{"mode":"analyze","runId":"20261216T0730Z-job12","jobId":12}`)
	require.NoError(t, err)
	require.NoError(t, tr.Err())
	assert.Len(t, tr.Uses, 1)

	args := strings.Split(strings.TrimSpace(g.read(t, "args")), "\n")
	assert.Equal(t, "-p", args[0])
	assert.Contains(t, strings.Join(args, " "), "--output-format stream-json --verbose --permission-mode dontAsk --setting-sources user --max-turns 100")
	assert.Contains(t, g.read(t, "args"), `"회차 분석" 절차`)
	assert.Contains(t, g.read(t, "args"), filepath.Join(g.r.dirs.Data, "12")+"/")
	cwd, err := filepath.EvalSymlinks(strings.TrimSpace(g.read(t, "cwd")))
	require.NoError(t, err)
	want, err := filepath.EvalSymlinks(g.r.dirs.Result("20261216T0730Z-job12"))
	require.NoError(t, err)
	assert.Equal(t, want, cwd)
	assert.Equal(t, "sk-ant-oat01-test", g.read(t, "token"))
}

func TestServeRecoverPromptCarriesSituation(t *testing.T) {
	g := newRig(t)
	g.r.token = filepath.Join(t.TempDir(), "없는 파일")
	req := analysis.Request{Mode: analysis.ModeRecover, RunID: "20261216T0730Z-job12", JobID: 12, Situation: &recovery.Situation{
		Round:     recovery.Round{RunID: "20261216T0730Z-job12", FaultPart: "infra.service-stop", FaultTargets: []string{"rp-cdn-1:nginx"}},
		Unsettled: "VIP rp-cdn 제자리 아님", Candidates: []recovery.Candidate{{Entry: recovery.Entry{Action: "recovery.service-start"}, Target: "rp-cdn-1:nginx"}},
	}}
	var in bytes.Buffer
	require.NoError(t, analysis.WriteRequest(&in, req))
	tr, err := serve(t, g.r, strings.TrimSpace(in.String()))
	require.NoError(t, err)
	require.NoError(t, tr.Err())
	a := g.read(t, "args")
	assert.Contains(t, a, `"복구 고르기" 절차`)
	assert.Contains(t, a, g.r.dirs.RecoveryRequest("20261216T0730Z-job12"))
	assert.Contains(t, a, `"recovery.service-start"`)
	assert.Contains(t, a, "--max-turns\n30")
	assert.Empty(t, g.read(t, "token"), "토큰 파일이 없으면 넘기지 않는다")
}

func TestServeRefusesBadRequestWithoutCallingClaude(t *testing.T) {
	g := newRig(t)
	tr, err := serve(t, g.r, `{"mode":"analyze","runId":"../../etc","jobId":12}`)
	require.Error(t, err)
	assert.ErrorContains(t, tr.Err(), "RUN_ID")
	assert.NoFileExists(t, filepath.Join(g.out, "args"))
}

func TestServeRefusesChangedClaudeSettings(t *testing.T) {
	g := newRig(t)
	g.r.reference, g.r.claudeDir = t.TempDir(), t.TempDir()
	for _, name := range claudeFiles {
		require.NoError(t, os.WriteFile(filepath.Join(g.r.reference, name), []byte("설치본 "+name), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(g.r.claudeDir, name), []byte("설치본 "+name), 0o644))
	}
	tr, err := serve(t, g.r, `{"mode":"analyze","runId":"20261216T0730Z-job12","jobId":12}`)
	require.NoError(t, err)
	require.NoError(t, tr.Err())

	require.NoError(t, os.WriteFile(filepath.Join(g.r.claudeDir, "settings.json"), []byte(`{"permissions":{"allow":["Bash"]}}`), 0o644))
	require.NoError(t, os.Remove(filepath.Join(g.out, "args")))
	tr, err = serve(t, g.r, `{"mode":"analyze","runId":"20261216T0730Z-job12","jobId":12}`)
	require.Error(t, err)
	assert.ErrorContains(t, tr.Err(), "설치본")
	assert.NoFileExists(t, filepath.Join(g.out, "args"), "바뀐 설정으로는 Claude를 부르지 않는다")
}

func TestServeStopsClaudeWhenRunServerHangsUp(t *testing.T) {
	g := newRig(t)
	t.Setenv("SLEEP", "5")
	start := time.Now()
	var out bytes.Buffer
	// 요청을 보내고 바로 닫는다(실행 서버 재시작).
	err := g.r.serve(context.Background(), strings.NewReader(`{"mode":"analyze","runId":"20261216T0730Z-job12","jobId":12}`+"\n"), &out)
	assert.ErrorIs(t, err, errPeerGone)
	assert.Less(t, time.Since(start), 4*time.Second)
}

func TestServeStopsClaudeAtTimeout(t *testing.T) {
	g := newRig(t)
	t.Setenv("SLEEP", "5")
	g.r.timeout = func(analysis.Mode) time.Duration { return 200 * time.Millisecond }
	start := time.Now()
	tr, err := serve(t, g.r, `{"mode":"analyze","runId":"20261216T0730Z-job12","jobId":12}`)
	require.Error(t, err)
	assert.ErrorContains(t, tr.Err(), "제한 시간")
	assert.Less(t, time.Since(start), 4*time.Second)
}
