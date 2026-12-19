package fleet

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStatusPartsScriptReadsOnlyRequestedParts(t *testing.T) {
	s := StatusPartsScript("docker:29-cli", []string{PartIO, PartVehicles}, "r1")
	assert.Contains(t, s, sectionContainers)
	assert.Contains(t, s, sectionHost)
	assert.Contains(t, s, sectionRefresh)
	assert.NotContains(t, s, sectionStates, "상태 파일 보조 컨테이너는 states 조각에서만 띄운다")
	assert.NotContains(t, s, "docker run")
	assert.NotContains(t, s, sectionScenario)
}

// 시나리오 실행기가 읽는 조각은 켜진 차량의 볼륨만 읽는다(#186). 멈춘 묶음 볼륨까지 읽으면 io 디스크 읽기가 늘어난다.
func TestOnlineStatesReadsOnlyRunningVolumes(t *testing.T) {
	s := StatusPartsScript("docker:29-cli", []string{PartVehicles, PartOnlineStates}, "r1")
	assert.Equal(t, 1, strings.Count(s, "echo '"+sectionStates+"'"))
	assert.Contains(t, s, "--filter status=running --filter status=restarting --format '{{.Names}}' | docker run --rm --label")
	assert.Contains(t, s, " -i --entrypoint sh")
	assert.NotContains(t, s, "for d in /v/", "볼륨 폴더 전체를 돌지 않는다")
	assert.Contains(t, s, "--filter status=running --filter status=restarting | xargs -r docker inspect", "재시작 수도 켜진 차량만 읽는다")
	assert.Contains(t, s, sectionTargets)
	shellSyntaxOK(t, s)
}

func TestStatesWinsOverOnlineStates(t *testing.T) {
	s := StatusPartsScript("docker:29-cli", []string{PartOnlineStates, PartStates}, "r1")
	assert.Equal(t, 1, strings.Count(s, "echo '"+sectionStates+"'"), "같은 구역을 두 번 찍지 않는다")
	assert.Contains(t, s, "for d in /v/", "전체를 읽는 쪽을 남긴다")
}

// cutRunner는 첫 실행(현황 읽기)을 실패시키고, 실행마다 스크립트와 그때 ctx가 끝났는지를 남긴다.
type cutRunner struct {
	scripts []string
	ctxDone []bool
}

func (c *cutRunner) Run(ctx context.Context, script string) (string, error) {
	c.scripts = append(c.scripts, script)
	c.ctxDone = append(c.ctxDone, ctx.Err() != nil)
	if len(c.scripts) == 1 {
		return "#containers\n", errors.New("local: signal: killed")
	}
	return "", nil
}

func (c *cutRunner) Stream(context.Context, string, func(string)) error { return nil }

var statusReadLabel = regexp.MustCompile(regexp.QuoteMeta(LabelStatusRead) + `=([A-Z0-9]+)`)

// 현황 읽기가 틱 제한 시간에 끊기면 그 읽기가 띄운 상태 파일 보조 컨테이너를 지운다(#186).
func TestReadStatusRemovesReaderWhenCut(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 틱 제한 시간이 지나 끊긴 읽기
	r := &cutRunner{}

	_, err := ReadStatus(ctx, r, "docker:29-cli", AllParts)

	require.Error(t, err)
	require.Len(t, r.scripts, 2, "읽기 뒤 보조 컨테이너 지우기를 부른다")
	read := statusReadLabel.FindStringSubmatch(r.scripts[0])
	require.NotNil(t, read, "보조 컨테이너에 읽기 ID 라벨을 붙인다")
	assert.Equal(t, 2, strings.Count(r.scripts[1], "docker rm -f"), "만들기 요청이 늦게 끝난 컨테이너도 지우게 두 번 지운다")
	assert.Equal(t, read, statusReadLabel.FindStringSubmatch(r.scripts[1]), "이 읽기의 컨테이너만 지운다")
	assert.False(t, r.ctxDone[1], "끊긴 ctx가 아닌 따로 둔 제한 시간으로 지운다")
}

func TestReadStatusSkipsCleanupWhenNothingLeft(t *testing.T) {
	cut, cancel := context.WithCancel(context.Background())
	cancel()
	r := &cutRunner{}
	_, err := ReadStatus(cut, r, "docker:29-cli", []string{PartVehicles, PartIO})
	require.Error(t, err)
	assert.Len(t, r.scripts, 1, "보조 컨테이너를 띄우지 않는 조각이면 지울 것이 없다")

	r = &cutRunner{}
	_, err = ReadStatus(context.Background(), r, "docker:29-cli", AllParts)
	require.Error(t, err)
	assert.Len(t, r.scripts, 1, "끊기지 않은 실패는 docker run이 끝났거나 시작하지 않아 남은 컨테이너가 없다")
}

func TestReadStatusUsesNewIDEachRead(t *testing.T) {
	r := &fakeRunner{}
	_, err := ReadStatus(context.Background(), r, "docker:29-cli", AllParts)
	require.NoError(t, err)
	_, err = ReadStatus(context.Background(), r, "docker:29-cli", AllParts)
	require.NoError(t, err)

	require.Len(t, r.scripts, 2, "성공한 읽기는 지우기를 부르지 않는다")
	assert.NotEqual(t, statusReadLabel.FindString(r.scripts[0]), statusReadLabel.FindString(r.scripts[1]))
}

func TestSectionsCacheKeepsUnreadParts(t *testing.T) {
	full := "#containers\nv1\trunning\tb1\tn0\t\tSEDAN\tHW1\tKR\tF1\n" +
		"#states\nv1\t100\t{\"status\":\"IDLE\",\"current_version\":\"1.0.0\"}\n" +
		"#host\n0.5 0.5 0.5 1/1 1\n4\n"
	cache := SplitSections(full)
	// 다음 갱신은 컨테이너만 읽었다: 상태 파일은 그대로 남아야 한다.
	got := SplitSections("#containers\nv1\trunning\tb1\tn0\t\tSEDAN\tHW1\tKR\tF1\nv2\tcreated\tb1\tn0\t\tSEDAN\tHW1\tKR\tF1\n")
	for _, sec := range PartSections[PartVehicles] {
		cache[sec] = got[sec]
	}
	snap := ParseStatus(JoinSections(cache))
	require.Len(t, snap.Vehicles, 2)
	assert.Equal(t, "1.0.0", snap.Vehicles[0].CurrentVersion)
	assert.Equal(t, 4, snap.Host.CPUs)
}

func TestSplitSectionsKeepsEmptySection(t *testing.T) {
	m := SplitSections("#scenario\n#host\n4\n")
	v, ok := m[sectionScenario]
	assert.True(t, ok, "읽었는데 비어 있는 구역도 남긴다")
	assert.Empty(t, v)
}

func TestParseRefreshRule(t *testing.T) {
	snap := ParseStatus("#refresh\n{\"by\":\"hyn128\",\"at\":1,\"clients\":{\"a@mac\":60}}\n")
	require.NotNil(t, snap.Refresh)
	assert.Equal(t, 60, snap.Refresh.Clients["a@mac"])
	script, err := SetRefreshRuleScript(*snap.Refresh)
	require.NoError(t, err)
	assert.Contains(t, script, RefreshRuleFile)
	assert.Contains(t, script, `"a@mac":60`)
}

func TestExportLogs(t *testing.T) {
	s := ExportLogsScript([]string{"v1", "v2"}, "30m")
	assert.Equal(t, 2, strings.Count(s, "docker logs --since '30m'"))
	out := logExportMark + "v1\n2026-12-09T00:00:00Z a\n2026-12-09T00:00:01Z b\n" + logExportMark + "v2\n"
	order, logs := SplitExportedLogs(out)
	assert.Equal(t, []string{"v1", "v2"}, order)
	assert.Len(t, logs["v1"], 2)
	assert.Empty(t, logs["v2"])
}

func TestLogsHaveNoDockerTimestamps(t *testing.T) {
	assert.NotContains(t, LogsFollowScript("v1", 200), "--timestamps", "시각은 에이전트가 적는다")
	assert.NotContains(t, BatchLogScript("b", "x", ""), "--timestamps", "결과 요약은 JSON 줄을 그대로 읽는다")
}
