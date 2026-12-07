package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
)

func TestConfigAndPresets(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	c, err := s.LoadConfig()
	require.NoError(t, err)
	assert.Equal(t, "io", c.SSHHost)

	c.SSHHost = "io-lab"
	require.NoError(t, s.SaveConfig(c))
	c2, err := s.LoadConfig()
	require.NoError(t, err)
	assert.Equal(t, "io-lab", c2.SSHHost)

	require.NoError(t, s.SavePreset("b", fleet.Spec{Count: 2}))
	require.NoError(t, s.SavePreset("a", fleet.Spec{Count: 1}))
	ps, err := s.Presets()
	require.NoError(t, err)
	require.Len(t, ps, 2)
	assert.Equal(t, "a", ps[0].Name)

	require.NoError(t, s.DeletePreset("a"))
	ps, _ = s.Presets()
	assert.Len(t, ps, 1)
	assert.Error(t, s.SavePreset("", fleet.Spec{}))
}
