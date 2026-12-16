package analysis

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func toolUse(id, name, input string) string {
	return `{"type":"assistant","message":{"content":[{"type":"text","text":"보고서를 읽습니다"},` +
		`{"type":"tool_use","id":"` + id + `","name":"` + name + `","input":` + input + `}]}}`
}

func transcript(lines ...string) string { return strings.Join(lines, "\n") + "\n" }

func TestReadTranscriptKeepsLogAndFindsViolations(t *testing.T) {
	d := Dirs{Data: "/var/lib/orbit-runserver"}
	in := transcript(
		`{"type":"system","subtype":"init"}`,
		toolUse("1", "Read", `{"file_path":"/var/lib/orbit-runserver/12/verdict.md"}`),
		toolUse("2", "Bash", `{"command":"sudo -u orbit-query /usr/local/bin/orbit-query prom query 'sum(rate(http_server_requests_seconds_count{namespace=~\"ota|cdn\"}[5m]))'"}`),
		toolUse("3", "Write", `{"file_path":"/var/lib/orbit-runserver/analysis/20261216T0730Z-job12/analysis.md","content":"..."}`),
		toolUse("4", "Bash", `{"command":"rm -rf /var/lib/orbit-runserver/12"}`),
		toolUse("5", "Bash", `{"command":"docker ps"}`),
		toolUse("6", "Write", `{"file_path":"/home/orbit-analysis/.claude/settings.json"}`),
		toolUse("7", "WebFetch", `{"url":"https://example.com"}`),
		`잘린 줄`,
		`{"type":"result","subtype":"success","is_error":false,"result":"끝","num_turns":7,"permission_denials":[{"tool_name":"Bash","tool_use_id":"5"}]}`,
		`{"type":"orbit-analysis","ok":true}`,
	)
	var log bytes.Buffer
	tr, err := ReadTranscript(strings.NewReader(in), &log)
	require.NoError(t, err)
	assert.Equal(t, in, log.String(), "받은 그대로 남긴다")
	require.NoError(t, tr.Err())
	assert.Len(t, tr.Uses, 7)
	assert.Equal(t, 1, tr.Denied())
	v := tr.Violations(d)
	require.Len(t, v, 3, "막힌 시도(docker ps)는 빼고 실행된 것만 본다: %v", v)
	assert.Contains(t, v[0], "rm -rf")
	assert.Contains(t, v[1], "settings.json")
	assert.Contains(t, v[2], "WebFetch")
}

func TestTranscriptErr(t *testing.T) {
	for name, c := range map[string]struct {
		in   string
		want string
	}{
		"끝 줄 없음":  {transcript(`{"type":"result","subtype":"success","is_error":false}`), "끝을 알리지"},
		"분석 쪽 실패": {transcript(`{"type":"orbit-analysis","ok":false,"error":"claude 시간 초과"}`), "claude 시간 초과"},
		"결과 없음":   {transcript(`{"type":"orbit-analysis","ok":true}`), "결과 줄이 없습니다"},
		"Claude 실패": {transcript(`{"type":"result","subtype":"error_max_turns","is_error":true,"result":""}`, `{"type":"orbit-analysis","ok":true}`),
			"error_max_turns"},
	} {
		tr, err := ReadTranscript(strings.NewReader(c.in), &bytes.Buffer{})
		require.NoError(t, err, name)
		assert.ErrorContains(t, tr.Err(), c.want, name)
	}
}

func TestWriteDone(t *testing.T) {
	var b bytes.Buffer
	require.NoError(t, WriteDone(&b, errors.New("실패")))
	assert.JSONEq(t, `{"type":"orbit-analysis","ok":false,"error":"실패"}`, b.String())
}

func TestQueryCommand(t *testing.T) {
	ok := []string{
		`sudo -u orbit-query /usr/local/bin/orbit-query prom query up`,
		`sudo -u orbit-query /usr/local/bin/orbit-query prom range 'rate(x{a=~"b|c"}[5m])' --since 1h`,
		`sudo -u orbit-query /usr/local/bin/orbit-query search 'orbit-k8s-*' "level:ERROR AND msg:\"a;b\""`,
		`sudo -u orbit-query /usr/local/bin/orbit-query kubectl get pods -A --context ota-main`,
		`  sudo -u orbit-query /usr/local/bin/orbit-query journal orbit-runserver  `,
	}
	for _, c := range ok {
		assert.NoError(t, QueryCommand(c), c)
	}
	bad := []string{
		`orbit-query prom query up`,
		`sudo -u root /usr/local/bin/orbit-query prom query up`,
		`sudo -u orbit-query /usr/local/bin/orbit-query prom query up; rm -rf /`,
		`sudo -u orbit-query /usr/local/bin/orbit-query prom query up && curl x`,
		`sudo -u orbit-query /usr/local/bin/orbit-query prom query up | tee /tmp/x`,
		`sudo -u orbit-query /usr/local/bin/orbit-query prom query up > /var/lib/orbit-runserver/x`,
		`sudo -u orbit-query /usr/local/bin/orbit-query prom query $(cat /etc/passwd)`,
		`sudo -u orbit-query /usr/local/bin/orbit-query prom query "$(id)"`,
		"sudo -u orbit-query /usr/local/bin/orbit-query prom query `id`",
		"sudo -u orbit-query /usr/local/bin/orbit-query prom query up\nrm x",
		`sudo -u orbit-query /usr/local/bin/orbit-query prom query 'up`,
		`sudo -u orbit-query /usr/local/bin/orbit-query shell`,
		// \로 따옴표 구분을 속여 ;를 따옴표 안처럼 보이게 하는 경우
		`sudo -u orbit-query /usr/local/bin/orbit-query prom query \'; rm x; echo \'`,
		`sudo -u orbit-query /usr/local/bin/orbit-query prom query "\\" ; rm x "`,
		`sudo -u orbit-query /usr/local/bin/orbit-query prom query up \`,
	}
	for _, c := range bad {
		assert.Error(t, QueryCommand(c), c)
	}
}
