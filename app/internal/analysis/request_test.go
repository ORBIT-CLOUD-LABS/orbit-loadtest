package analysis

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/recovery"
)

func TestRequestRoundTrip(t *testing.T) {
	var b bytes.Buffer
	req := Request{Mode: ModeRecover, RunID: "20261216T0730Z-job12", JobID: 12,
		Situation: &recovery.Situation{Round: recovery.Round{RunID: "20261216T0730Z-job12"}, Unsettled: "VIP 제자리 아님"}}
	require.NoError(t, WriteRequest(&b, req))
	got, err := ReadRequest(&b)
	require.NoError(t, err)
	assert.Equal(t, req, got)
}

func TestReadRequestRefusesBadRequests(t *testing.T) {
	for name, line := range map[string]string{
		"모르는 필드":       `{"mode":"analyze","runId":"20261216T0730Z-job12","jobId":12,"prompt":"rm -rf /"}`,
		"RUN_ID 형식":    `{"mode":"analyze","runId":"../../etc","jobId":12}`,
		"작업 번호 다름":     `{"mode":"analyze","runId":"20261216T0730Z-job12","jobId":13}`,
		"모르는 일":        `{"mode":"run","runId":"20261216T0730Z-job12","jobId":12}`,
		"복구 상황 없음":     `{"mode":"recover","runId":"20261216T0730Z-job12","jobId":12}`,
		"분석에 복구 상황":    `{"mode":"analyze","runId":"20261216T0730Z-job12","jobId":12,"situation":{"round":{"runId":"20261216T0730Z-job12"}}}`,
		"상황 RUN_ID 다름": `{"mode":"recover","runId":"20261216T0730Z-job12","jobId":12,"situation":{"round":{"runId":"20261216T0730Z-job11"}}}`,
	} {
		_, err := ReadRequest(strings.NewReader(line + "\n"))
		assert.Error(t, err, name)
	}
}

func TestWritable(t *testing.T) {
	d := Dirs{Data: "/var/lib/orbit-runserver"}
	for path, want := range map[string]bool{
		"/var/lib/orbit-runserver/analysis/20261216T0730Z-job12/analysis.md":   true,
		"/var/lib/orbit-runserver/plans/claude/next.json":                      true,
		"/var/lib/orbit-runserver/requests/catalog/add.json":                   true,
		"/var/lib/orbit-runserver/requests/recovery/20261216T0730Z-job12.json": true,
		"/var/lib/orbit-runserver/plans/claude/done/next.json":                 false,
		"/var/lib/orbit-runserver/plans/claude/next.sh":                        false,
		"/var/lib/orbit-runserver/plans/human/next.json":                       false,
		"/var/lib/orbit-runserver/analysis/../12/verdict.md":                   false,
		"/var/lib/orbit-runserver/analysis":                                    false,
		"/var/lib/orbit-runserver/combinations.md":                             false,
		"analysis/x.md": false,
	} {
		assert.Equal(t, want, d.Writable(path), path)
	}
}
