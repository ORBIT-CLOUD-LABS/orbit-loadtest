package plan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

func TestLoadReadsPlanAndKeepsRawFile(t *testing.T) {
	s, err := Load("testdata/canary.json", catalog.AuthorClaude)
	require.NoError(t, err)

	assert.Equal(t, "canary.json", s.File)
	assert.Equal(t, catalog.AuthorClaude, s.Author)
	assert.False(t, s.SubmittedAt.IsZero())
	assert.Equal(t, "scenario-canary-phased", s.Plan.Scenario.Item)
	assert.Equal(t, []string{"PORTER"}, s.Plan.Scenario.Target.Models)
	assert.Equal(t, 3.0, s.Plan.Scenario.Values["phases"])
	require.Len(t, s.Plan.Faults, 1)
	assert.Equal(t, 120.0, s.Plan.Faults[0].Values["durationSec"])
	assert.Equal(t, Combo{Scenario: "scenario-canary-phased", Fault: "fault-nginx-stop"}, s.Plan.Combo())
	raw, _ := os.ReadFile("testdata/canary.json")
	assert.Equal(t, raw, s.Raw)
}

func TestParseRejectsAuthorInFile(t *testing.T) {
	raw, err := os.ReadFile("testdata/canary.json")
	require.NoError(t, err)
	s := strings.Replace(string(raw), `"reason":`, `"author": "human", "reason":`, 1)
	_, err = Parse(strings.NewReader(s))
	assert.ErrorContains(t, err, "author")

	_, err = Parse(strings.NewReader(string(raw) + "{}"))
	assert.Error(t, err)
}

func TestLoadRejectsUnknownAuthor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.json")
	require.NoError(t, os.WriteFile(path, []byte(`{}`), 0o600))
	_, err := Load(path, "robot")
	assert.Error(t, err)
}
