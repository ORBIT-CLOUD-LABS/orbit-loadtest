package query

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// astraScript는 astra의 조회 강제 명령이다(#107). 래퍼가 보낸 kubectl 인자를 한 번 더 보므로
// 받는 플래그와 클러스터 목록이 이 패키지와 같아야 한다.
const astraScript = "../../../infra-query/orbit-query-astra.sh"

// scriptWords는 스크립트의 NAME="..." 목록(여러 줄 가능)을 단어로 나눈 것이다.
func scriptWords(t *testing.T, src, name string) []string {
	t.Helper()
	m := regexp.MustCompile(`(?ms)^` + name + `="([^"]*)"`).FindStringSubmatch(src)
	require.NotNil(t, m, "스크립트에 %s가 없음", name)
	w := strings.Fields(m[1])
	slices.Sort(w)
	return w
}

func TestAstraScriptMatchesKubectlAllowList(t *testing.T) {
	b, err := os.ReadFile(astraScript)
	require.NoError(t, err)
	src := string(b)

	var withValue, without []string
	for name, takes := range kubectlFlags {
		if takes {
			withValue = append(withValue, name)
		} else {
			without = append(without, name)
		}
	}
	slices.Sort(withValue)
	slices.Sort(without)
	assert.Equal(t, withValue, scriptWords(t, src, "KUBECTL_VALUE_FLAGS"))
	assert.Equal(t, without, scriptWords(t, src, "KUBECTL_BOOL_FLAGS"))
	assert.Equal(t, slices.Sorted(maps.Keys(kubectlOutputs)), scriptWords(t, src, "KUBECTL_OUTPUTS"))
	assert.Equal(t, slices.Sorted(maps.Keys(kubectlContexts)), scriptWords(t, src, "CLUSTERS"))
	assert.Contains(t, src, "MAX_JOURNAL_LINES="+strconv.Itoa(maxJournalLines))
}
