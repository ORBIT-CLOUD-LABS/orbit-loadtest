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
	assert.Equal(t, "orbit@io.orbit-labs.space", c.SSHHost)
	assert.Equal(t, []fleet.MixEntry{DefaultMixEntry()}, c.DefaultMix)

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

func TestLastSpec(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	_, ok, err := s.LastSpec()
	require.NoError(t, err)
	assert.False(t, ok)

	require.NoError(t, s.SaveLastSpec(fleet.Spec{Title: "LoadTest", Count: 10}))
	spec, ok, err := s.LastSpec()
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, 10, spec.Count)
}

func TestLoadConfigFillsEmptyMix(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	c := DefaultConfig()
	c.DefaultMix = nil
	require.NoError(t, s.SaveConfig(c))
	c2, err := s.LoadConfig()
	require.NoError(t, err)
	assert.Len(t, c2.DefaultMix, 1)
}

func TestRefreshSecondsHasFloor(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	c, err := s.LoadConfig()
	require.NoError(t, err)
	assert.Equal(t, DefaultRefreshSeconds, c.RefreshSeconds)

	c.RefreshSeconds = 3
	require.NoError(t, s.SaveConfig(c))
	c2, err := s.LoadConfig()
	require.NoError(t, err)
	assert.Equal(t, MinRefreshSeconds, c2.RefreshSeconds)
}

func TestOpenAnnotation(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	_, ok, err := s.OpenAnnotation()
	require.NoError(t, err)
	assert.False(t, ok)

	want := Annotation{ID: "77", Text: "부하 시험 12-08 17:00", StartedAt: 1796700000}
	require.NoError(t, s.SaveOpenAnnotation(want))
	got, ok, err := s.OpenAnnotation()
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, want, got)

	require.NoError(t, s.ClearOpenAnnotation())
	require.NoError(t, s.ClearOpenAnnotation(), "없어도 오류 아님")
	_, ok, _ = s.OpenAnnotation()
	assert.False(t, ok)
}

func TestWindowState(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	_, ok, err := s.LoadWindow()
	require.NoError(t, err)
	assert.False(t, ok)

	want := WindowState{Width: 900, Height: 600, X: 10, Y: 20, HasPosition: true}
	require.NoError(t, s.SaveWindow(want))
	got, ok, err := s.LoadWindow()
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, want, got)
}
