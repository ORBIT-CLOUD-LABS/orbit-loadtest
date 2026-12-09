package main

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
)

func TestPinText(t *testing.T) {
	assert.Equal(t, "[SERVER] ota 5xx", pinText("SERVER", "  ota 5xx "))
	assert.Equal(t, "[CDN]", pinText("CDN", " "))
}

func TestMergeByTimeNewestFirst(t *testing.T) {
	got := mergeByTime([]grafana.Item{{ID: 1, Time: 100}, {ID: 2, Time: 300}}, []grafana.Item{{ID: 3, Time: 200}})
	assert.Equal(t, []int64{2, 3, 1}, []int64{got[0].ID, got[1].ID, got[2].ID})
}
