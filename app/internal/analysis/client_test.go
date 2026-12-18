package analysis

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/recovery"
)

// fakeUnit은 분석 소켓 뒤의 orbit-analysis@.service 대신이다. 붙을 때마다 answer가 요청을 받아
// 결과 파일을 쓰고 소켓으로 돌려줄 기록을 정한다.
type fakeUnit struct {
	mu       sync.Mutex
	requests []Request
	answer   func(n int, req Request) string
}

func startUnit(t *testing.T, u *fakeUnit) Client {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("유닉스 소켓")
	}
	// 소켓 경로는 길이 제한(104자)이 있어 짧은 임시 폴더에 둔다.
	sockDir, err := os.MkdirTemp("", "oa")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	ln, err := net.Listen("unix", filepath.Join(sockDir, "s"))
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			req, err := ReadRequest(conn)
			if err == nil {
				u.mu.Lock()
				u.requests = append(u.requests, req)
				n := len(u.requests)
				u.mu.Unlock()
				_, _ = io.WriteString(conn, u.answer(n, req))
			}
			conn.Close()
		}
	}()
	return Client{Socket: ln.Addr().String(), Dirs: Dirs{Data: t.TempDir()}, pause: time.Millisecond}
}

const (
	okEnd     = `{"type":"result","subtype":"success","is_error":false,"result":"끝"}` + "\n" + `{"type":"orbit-analysis","ok":true}` + "\n"
	runID     = "20261216T0730Z-job12"
	verdictOK = `{"verdict": {"outcome": "판정 보류", "checks": [{"metric": "errorRate", "value": {"value": 0.4}, "status": "기준 미정"}]}}`
)

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(s), 0o644))
}

func TestAnalyzeWritesRowAndKeepsTranscript(t *testing.T) {
	u := &fakeUnit{}
	c := startUnit(t, u)
	writeFile(t, filepath.Join(c.Dirs.Job(12), "verdict.json"), verdictOK)
	u.answer = func(_ int, req Request) string {
		writeFile(t, filepath.Join(c.Dirs.Result(req.RunID), AnalysisFile), goodDoc)
		writeFile(t, filepath.Join(c.Dirs.Result(req.RunID), RecordFile), goodRecord)
		writeFile(t, filepath.Join(c.Dirs.Result(req.RunID), SummaryFile), goodSummary)
		return toolUse("1", "Bash", `{"command":"sudo -u orbit-query /usr/local/bin/orbit-query prom query up"}`) + "\n" + okEnd
	}
	sum, err := Analyst{Client: c}.Analyze(context.Background(), Round{
		RunID: runID, JobID: 12, Scenario: "scenario-canary-phased", Fault: "fault-nginx-stop", AutoRecovery: "예",
	})
	require.NoError(t, err)
	assert.Equal(t, "VIP 넘어가는 동안 Edge 5xx", sum.NextLook)
	assert.Equal(t, []Request{{Mode: ModeAnalyze, RunID: runID, JobID: 12}}, u.requests)

	table, err := os.ReadFile(c.Dirs.Table())
	require.NoError(t, err)
	assert.Contains(t, string(table), "| "+runID+" | scenario-canary-phased | fault-nginx-stop | 예 | 재지 못함 | 0.40% | 재지 못함 | 판정 보류 | VIP 넘어가는 동안 Edge 5xx |")
	log, err := os.ReadFile(filepath.Join(c.Dirs.Logs(), runID+"-analyze-1.jsonl"))
	require.NoError(t, err)
	assert.Contains(t, string(log), "orbit-query prom query up", "명령 기록을 실행 서버 쪽에 남긴다")
}

func TestAnalyzeCallsAgainOnceWhenResultIsMissing(t *testing.T) {
	u := &fakeUnit{}
	c := startUnit(t, u)
	writeFile(t, filepath.Join(c.Dirs.Plans(), "human-left.json"), "{}")
	u.answer = func(n int, req Request) string {
		// 두 회 모두 계획을 쓴다. 첫 회는 분석 문서 없이 끝난다.
		writeFile(t, filepath.Join(c.Dirs.Plans(), fmt.Sprintf("next-%d.json", n)), "{}")
		if n == 2 {
			writeFile(t, filepath.Join(c.Dirs.Result(req.RunID), AnalysisFile), goodDoc)
			writeFile(t, filepath.Join(c.Dirs.Result(req.RunID), RecordFile), goodRecord)
			writeFile(t, filepath.Join(c.Dirs.Result(req.RunID), SummaryFile), goodSummary)
		}
		return okEnd
	}
	_, err := Analyst{Client: c}.Analyze(context.Background(), Round{RunID: runID, JobID: 12, Scenario: "s"})
	require.NoError(t, err)
	assert.Len(t, u.requests, 2)
	assert.FileExists(t, filepath.Join(c.Dirs.Logs(), runID+"-analyze-2.jsonl"))
	assert.FileExists(t, filepath.Join(c.Dirs.Plans(), "rejected", "next-1.json"), "실패한 회가 쓴 계획은 치운다")
	assert.FileExists(t, filepath.Join(c.Dirs.Plans(), "next-2.json"))
	assert.FileExists(t, filepath.Join(c.Dirs.Plans(), "human-left.json"), "부르기 전에 있던 계획은 그대로 둔다")
	table, err := os.ReadFile(c.Dirs.Table())
	require.NoError(t, err)
	assert.Contains(t, string(table), "보고서 없음")
}

func TestAnalyzeFailsAfterTwoAttempts(t *testing.T) {
	u := &fakeUnit{answer: func(int, Request) string {
		return `{"type":"orbit-analysis","ok":false,"error":"Claude 제한 시간 30m0s 초과"}` + "\n"
	}}
	c := startUnit(t, u)
	_, err := Analyst{Client: c}.Analyze(context.Background(), Round{RunID: runID, JobID: 12})
	require.Error(t, err)
	assert.Len(t, u.requests, 2)
	assert.ErrorContains(t, err, "제한 시간")
	assert.NoFileExists(t, c.Dirs.Table())
}

func TestAnalyzeDoesNotRetryViolation(t *testing.T) {
	u := &fakeUnit{}
	c := startUnit(t, u)
	u.answer = func(_ int, req Request) string {
		writeFile(t, filepath.Join(c.Dirs.Result(req.RunID), AnalysisFile), goodDoc)
		writeFile(t, filepath.Join(c.Dirs.Result(req.RunID), RecordFile), goodRecord)
		writeFile(t, filepath.Join(c.Dirs.Result(req.RunID), SummaryFile), goodSummary)
		return toolUse("1", "Bash", `{"command":"kubectl delete pod x"}`) + "\n" + okEnd
	}
	_, err := Analyst{Client: c}.Analyze(context.Background(), Round{RunID: runID, JobID: 12})
	require.ErrorIs(t, err, ErrViolation)
	assert.ErrorContains(t, err, "kubectl delete pod x")
	assert.Len(t, u.requests, 1, "허용 밖 도구를 쓴 분석은 다시 부르지 않는다")
	assert.NoFileExists(t, c.Dirs.Table())
}

func TestCallFailsWithoutSocketAndStopsAtTimeout(t *testing.T) {
	c := Client{Socket: filepath.Join(t.TempDir(), "없음.sock"), Dirs: Dirs{Data: t.TempDir()}, pause: time.Millisecond}
	err := c.Call(context.Background(), Request{Mode: ModeAnalyze, RunID: runID, JobID: 12}, func() error { return nil }, nil)
	assert.ErrorContains(t, err, "분석 소켓")

	u := &fakeUnit{answer: func(int, Request) string { time.Sleep(time.Second); return okEnd }}
	c = startUnit(t, u)
	c.timeout = func(Mode) time.Duration { return 100 * time.Millisecond }
	err = c.Call(context.Background(), Request{Mode: ModeAnalyze, RunID: runID, JobID: 12}, func() error { return nil }, nil)
	assert.ErrorContains(t, err, "끝나지 않음")
}

func TestAdviseReadsRecoveryRequestAsClaude(t *testing.T) {
	u := &fakeUnit{}
	c := startUnit(t, u)
	path := c.Dirs.RecoveryRequest(runID)
	writeFile(t, path, `{"action": "recovery.vm-poweron", "target": "rp-cdn-1", "reason": "앞 회차가 남긴 파일"}`)
	u.answer = func(_ int, req Request) string {
		assert.NoFileExists(t, path, "부르기 전에 남은 요청을 치운다")
		writeFile(t, path, `{"action": "recovery.service-start", "target": "rp-cdn-1:nginx", "reason": "nginx가 아직 멈춰 있다"}`)
		return okEnd
	}
	s := recovery.Situation{Round: recovery.Round{RunID: runID}, Unsettled: "VIP 제자리 아님"}
	sub, err := Advisor{Client: c}.Advise(context.Background(), s)
	require.NoError(t, err)
	assert.Equal(t, catalog.AuthorClaude, sub.Author)
	assert.Equal(t, "recovery.service-start", sub.Request.Action)
	require.Len(t, u.requests, 1)
	assert.Equal(t, ModeRecover, u.requests[0].Mode)
	assert.Equal(t, "VIP 제자리 아님", u.requests[0].Situation.Unsettled)
	assert.FileExists(t, filepath.Join(c.Dirs.RecoveryRequests(), "done", runID+".json"))
	b, err := os.ReadFile(filepath.Join(c.Dirs.RecoveryRequests(), "rejected", runID+".json"))
	require.NoError(t, err)
	assert.True(t, strings.Contains(string(b), "앞 회차"))
}

func TestAdviseFailsWithoutRequestFile(t *testing.T) {
	u := &fakeUnit{answer: func(int, Request) string { return okEnd }}
	c := startUnit(t, u)
	_, err := Advisor{Client: c}.Advise(context.Background(), recovery.Situation{Round: recovery.Round{RunID: runID}})
	require.Error(t, err)
	assert.Len(t, u.requests, 2)
}
