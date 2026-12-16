package recovery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

func TestLoadExample(t *testing.T) {
	s, err := Load("testdata/nginx.json", catalog.AuthorClaude)
	require.NoError(t, err)
	assert.Equal(t, "nginx.json", s.File)
	assert.Equal(t, catalog.AuthorClaude, s.Author)
	assert.Equal(t, Request{Action: "recovery.service-start", Target: "rp-cdn-2:nginx", Reason: s.Request.Reason}, s.Request)
	assert.NotEmpty(t, s.Request.Reason)
	assert.NotEmpty(t, s.Raw)
}

func TestParseRejectsUnknownFieldsAndTrailingContent(t *testing.T) {
	for name, body := range map[string]string{
		"작성자":     `{"action":"recovery.vm-start","target":"fw-1","reason":"x","author":"human"}`,
		"명령":      `{"action":"recovery.vm-start","command":"virsh start fw-1","reason":"x"}`,
		"뒤에 더":    `{"action":"recovery.vm-start","target":"fw-1","reason":"x"} {}`,
		"JSON 아님": `virsh start fw-1`,
	} {
		_, err := Parse(strings.NewReader(body))
		assert.Error(t, err, name)
	}
}

func TestLoadRejectsUnknownAuthor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"action":"","reason":"x"}`), 0o600))
	_, err := Load(path, "robot")
	assert.Error(t, err)
}
