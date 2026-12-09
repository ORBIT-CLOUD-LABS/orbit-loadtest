package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/wailsapp/wails/v2/pkg/options"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/store"
)

func TestWindowOptions(t *testing.T) {
	w, h, start := windowOptions(store.WindowState{}, false)
	assert.Equal(t, []int{defaultWidth, defaultHeight}, []int{w, h})
	assert.Equal(t, options.Normal, start)

	w, h, _ = windowOptions(store.WindowState{Width: 800, Height: 500}, true)
	assert.Equal(t, []int{800, 500}, []int{w, h})

	// 최소보다 작게 남은 값은 쓰지 않는다.
	w, h, _ = windowOptions(store.WindowState{Width: 300, Height: 200}, true)
	assert.Equal(t, []int{defaultWidth, defaultHeight}, []int{w, h})

	_, _, start = windowOptions(store.WindowState{Width: 800, Height: 500, Fullscreen: true}, true)
	assert.Equal(t, options.Fullscreen, start)
	_, _, start = windowOptions(store.WindowState{Width: 800, Height: 500, Maximised: true}, true)
	assert.Equal(t, options.Maximised, start)
}
