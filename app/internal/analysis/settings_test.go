package analysis

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestClaudeSettingsMatchDirs는 분석 계정 Claude Code 설정(analysis/settings.json)의 허용이 실행 서버의
// 검사(Dirs.Writable, QueryCommand)와 같은지 본다. 둘 중 하나만 바꾸면 걸린다.
func TestClaudeSettingsMatchDirs(t *testing.T) {
	b, err := os.ReadFile("../../../analysis/settings.json")
	require.NoError(t, err)
	var s struct {
		Permissions struct {
			DefaultMode string   `json:"defaultMode"`
			Allow       []string `json:"allow"`
			Deny        []string `json:"deny"`
		} `json:"permissions"`
	}
	require.NoError(t, json.Unmarshal(b, &s))
	assert.Equal(t, "dontAsk", s.Permissions.DefaultMode, "허용 밖 도구는 묻지 않고 거부한다")
	for _, tool := range []string{"WebFetch", "WebSearch"} {
		assert.Contains(t, s.Permissions.Deny, tool)
	}

	d := Dirs{Data: DefaultData}
	want := []string{
		"Bash(" + strings.TrimSpace(queryPrefix) + " *)",
		"Read(/" + d.Data + "/**)",
		"Edit(/" + d.Result("") + "/**)",
		"Edit(/" + d.Plans() + "/*.json)",
		"Edit(/" + d.CatalogRequests() + "/*.json)",
		"Edit(/" + d.RecoveryRequests() + "/*.json)",
	}
	assert.ElementsMatch(t, want, s.Permissions.Allow)
	for _, rule := range s.Permissions.Allow {
		if path, ok := strings.CutPrefix(rule, "Edit(/"); ok {
			path = strings.TrimSuffix(path, ")")
			example := strings.Replace(strings.Replace(path, "**", "20261216T0730Z-job12/analysis.md", 1), "*.json", "x.json", 1)
			assert.True(t, d.Writable(example), "%s는 검사도 허용해야 한다", rule)
		}
	}
	assert.False(t, slices.ContainsFunc(s.Permissions.Allow, func(r string) bool { return r == "Bash" || r == "Edit" || r == "Write" }),
		"도구 전체를 허용하지 않는다")
}
