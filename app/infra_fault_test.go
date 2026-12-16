package main

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
)

func TestInfraPinCategory(t *testing.T) {
	assert.Equal(t, "NETWORK", infraPinCategory("fw-1"))
	assert.Equal(t, "CDN", infraPinCategory("rp-cdn-1"))
	assert.Equal(t, "CDN", infraPinCategory("cdn-sub/edge"))
	assert.Equal(t, "SERVER", infraPinCategory("ota-main-2:k3s"))
	// AddPin은 모르는 분류를 거부하므로 모든 대상이 핀 분류 안에 들어야 한다
	for _, tg := range faults.Options().Targets {
		assert.True(t, slices.Contains(PinCategories, infraPinCategory(tg.Name)), tg.Name)
	}
}
