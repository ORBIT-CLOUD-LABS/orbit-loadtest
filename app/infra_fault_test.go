package main

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

func TestInfraPinCategory(t *testing.T) {
	cat := func(name string) string {
		tg, ok := catalog.FindTarget(name)
		assert.True(t, ok, name)
		return infraPinCategory(tg.Pair)
	}
	assert.Equal(t, "NETWORK", cat("fw-1"))
	assert.Equal(t, "CDN", cat("rp-cdn-1"))
	assert.Equal(t, "CDN", cat("cdn-sub/edge"))
	assert.Equal(t, "SERVER", cat("ota-main-2:k3s"))
	// AddPin은 모르는 분류를 거부하므로 모든 대상이 핀 분류 안에 들어야 한다
	for _, tg := range catalog.Targets() {
		assert.True(t, slices.Contains(PinCategories, infraPinCategory(tg.Pair)), tg.Name)
	}
}
