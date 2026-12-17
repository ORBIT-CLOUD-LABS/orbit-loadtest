package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/analysis"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/plan"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/recovery"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/schedule"
)

func TestWireAnalysisWithoutSocketOnlyRecordsRecoveryLines(t *testing.T) {
	dir := t.TempDir()
	s := &schedule.Scheduler{}
	wireAnalysis(s, "", dir, nil)
	assert.Nil(t, s.Analyst)
	assert.Nil(t, s.Advisor)
	require.NotNil(t, s.Report)

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "12"), 0o750))
	require.NoError(t, s.Report(context.Background(), "20261216T0730Z-job12", "자동 복구 실패, Claude가 복구: nginx 다시 시작. 결과: 돌아옴"))
	require.NoError(t, s.Report(context.Background(), "20261216T0730Z-job12", "두 번째"))
	b, err := os.ReadFile(filepath.Join(dir, "12", recoveryFile))
	require.NoError(t, err)
	assert.Equal(t, "# 회차 20261216T0730Z-job12 복구 기록\n\n- 자동 복구 실패, Claude가 복구: nginx 다시 시작. 결과: 돌아옴\n- 두 번째\n", string(b))
	assert.Error(t, s.Report(context.Background(), "../x", "줄"))

	wireAnalysis(s, analysis.SocketPath, dir, nil)
	assert.NotNil(t, s.Analyst)
	assert.NotNil(t, s.Advisor)
}

func TestAnalystMessage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("유닉스 소켓")
	}
	data := t.TempDir()
	dirs := analysis.Dirs{Data: data}
	sockDir, err := os.MkdirTemp("", "oa")
	require.NoError(t, err)
	defer os.RemoveAll(sockDir)
	ln, err := net.Listen("unix", filepath.Join(sockDir, "s"))
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		req, err := analysis.ReadRequest(conn)
		if err != nil {
			return
		}
		res := dirs.Result(req.RunID)
		_ = os.MkdirAll(res, 0o750)
		_ = os.WriteFile(filepath.Join(res, analysis.AnalysisFile), []byte("## 수치 요약\n## 원인\n## 근거\n## 판정\n## 개선안\n"), 0o640)
		_ = os.WriteFile(filepath.Join(res, analysis.RecordFile), []byte(strings.Join(analysis.RecordSections, "\n")+"\n"), 0o640)
		_ = os.WriteFile(filepath.Join(res, analysis.SummaryFile), []byte(`{"verdict": "불합격", "summary": "10.10.20.31 nginx 멈춤 동안 오류율 2%",
			"figures": [{"name": "오류율", "value": "2%", "evidence": "verdict.md"}], "nextLook": "Edge 재시도"}`), 0o640)
		_, _ = io.WriteString(conn, `{"type":"result","subtype":"success","is_error":false}`+"\n"+`{"type":"orbit-analysis","ok":true}`+"\n")
	}()

	published := map[string]string{}
	a := analyst{a: analysis.Analyst{Client: analysis.Client{Socket: ln.Addr().String(), Dirs: dirs},
		WriteJobFile: func(job int64, name string, data []byte) error {
			published[fmt.Sprintf("%d/%s", job, name)] = string(data)
			return nil
		}}}
	msg, err := a.Analyze(context.Background(), schedule.Finished{RunID: "20261216T0730Z-job12", JobID: 12,
		Combo: plan.Combo{Scenario: "scenario-canary-phased", Fault: "fault-nginx-stop"}, Recovery: recovery.StatusRecovered})
	require.NoError(t, err)
	assert.Contains(t, msg, "분석: 20261216T0730Z-job12 scenario-canary-phased · fault-nginx-stop — 판정 불합격")
	assert.Contains(t, msg, "다음에 볼 것: Edge 재시도")
	assert.Contains(t, msg, "기록지: "+filepath.Join(dirs.Job(12), analysis.RecordFile))
	assert.NotContains(t, msg, "10.10.20.31", "Discord 글도 가림 필터를 거친다")
	assert.Contains(t, published["12/"+analysis.RecordFile], "## 11. 원자료", "기록지를 보고서 폴더로 옮긴다")
	table, err := os.ReadFile(dirs.Table())
	require.NoError(t, err)
	assert.Contains(t, string(table), "| 아니오 · Claude 복구 |")
}
