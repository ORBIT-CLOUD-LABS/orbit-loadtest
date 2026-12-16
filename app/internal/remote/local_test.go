package remote

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalRunReturnsStdout(t *testing.T) {
	out, err := Local{}.Run(context.Background(), "echo a\necho b\n")
	require.NoError(t, err)
	assert.Equal(t, "a\nb\n", out)
}

func TestLocalRunFailureCarriesStderr(t *testing.T) {
	out, err := Local{}.Run(context.Background(), "echo part\necho boom >&2\nexit 3\n")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
	assert.Equal(t, "part\n", out)
}

func TestLocalStreamPassesStdoutAndStderrLines(t *testing.T) {
	var lines []string
	err := Local{}.Stream(context.Background(), "echo one\necho two >&2\n", func(l string) { lines = append(lines, l) })
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"one", "two"}, lines)
}

func TestLocalStreamCanceledIsNotError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	err := Local{}.Stream(ctx, "echo start\nsleep 5\n", func(string) { cancel() })
	assert.NoError(t, err)
}
