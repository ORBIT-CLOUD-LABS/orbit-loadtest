package fleet

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResetStateScript(t *testing.T) {
	s := ResetStateScript("docker:29-cli", []string{"v1", "v2"})
	assert.Contains(t, s, "status=running")
	assert.Contains(t, s, "docker stop -t 5 $run")
	assert.Contains(t, s, "docker start $run")
	assert.Contains(t, s, "state.json")
	assert.Contains(t, s, `/v/orbit-lt-$n/_data`)
	assert.Less(t, indexOf(s, "docker stop"), indexOf(s, "docker run --rm"), "켜진 차량은 지우기 전에 멈춘다")
	assert.Less(t, indexOf(s, "docker run --rm"), indexOf(s, "docker start"))
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestParseStateReset(t *testing.T) {
	r := ParseStateReset("ok v1\nok v2\nnone v3\nrestarted 1\n")
	assert.Equal(t, StateResetResult{Reset: 2, Restarted: 1, Missing: 1}, r)
}

func TestBatchLogScriptAllBatches(t *testing.T) {
	if s := BatchLogScript("", "x", "", false); !strings.Contains(s, "label=orbit.loadtest=1") {
		t.Fatalf("all batches filter missing: %s", s)
	}
	if s := BatchLogScript("b1", "x", "", false); !strings.Contains(s, "label=orbit.loadtest.batch=b1") {
		t.Fatalf("batch filter missing: %s", s)
	}
}
