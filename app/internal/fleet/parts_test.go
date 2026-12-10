package fleet

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStatusPartsScriptReadsOnlyRequestedParts(t *testing.T) {
	s := StatusPartsScript("docker:29-cli", []string{PartIO, PartVehicles})
	assert.Contains(t, s, sectionContainers)
	assert.Contains(t, s, sectionHost)
	assert.Contains(t, s, sectionRefresh)
	assert.NotContains(t, s, sectionStates, "상태 파일 보조 컨테이너는 states 조각에서만 띄운다")
	assert.NotContains(t, s, "docker run")
	assert.NotContains(t, s, sectionScenario)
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

func TestLocalLogTime(t *testing.T) {
	kst := time.FixedZone("KST", 9*3600)
	got := LocalLogTime(`2026-12-09T09:56:28.123456789Z {"level":"info","msg":"x"}`, kst)
	assert.Equal(t, `12-09 18:56:28.123  {"level":"info","msg":"x"}`, got)
	assert.Equal(t, "no time here", LocalLogTime("no time here", kst))
}

func TestExportLogs(t *testing.T) {
	s := ExportLogsScript([]string{"v1", "v2"}, "30m")
	assert.Equal(t, 2, strings.Count(s, "docker logs --timestamps --since '30m'"))
	out := logExportMark + "v1\n2026-12-09T00:00:00Z a\n2026-12-09T00:00:01Z b\n" + logExportMark + "v2\n"
	order, logs := SplitExportedLogs(out)
	assert.Equal(t, []string{"v1", "v2"}, order)
	assert.Len(t, logs["v1"], 2)
	assert.Empty(t, logs["v2"])
}

func TestFollowLogsHasTimestamps(t *testing.T) {
	assert.Contains(t, LogsFollowScript("v1", 200), "--timestamps")
	assert.NotContains(t, BatchLogScript("b", "x", "", false), "--timestamps", "결과 요약은 JSON 줄을 그대로 읽는다")
}
