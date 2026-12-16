package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/rangereport"
)

func TestLaunchText(t *testing.T) {
	p := fleet.Progress{Batch: "1216-1-LT", Total: 1500}
	assert.Equal(t, "1216-1-LT 1,500대 · 접속 주소 고정 안 됨(Docker DNS)", launchText(p))
	p.PinnedHost = "ota.orbit-labs.space:10.10.20.100"
	assert.Equal(t, "1216-1-LT 1,500대 · 접속 주소 ota.orbit-labs.space:10.10.20.100 (이름 풀이)", launchText(p))
	p.PinnedHost, p.PinnedFixed = "ota.orbit-labs.space:203.0.113.10", true
	assert.Equal(t, "1216-1-LT 1,500대 · 접속 주소 ota.orbit-labs.space:203.0.113.10 (접속 주소 고정)", launchText(p))
}

// 구간 안의 띄우기와 구간 시작 전 마지막 띄우기만 시각 순으로 고른다.
func TestLaunchesFor(t *testing.T) {
	r := rangereport.Range{From: time.UnixMilli(1000), To: time.UnixMilli(2000)}
	list := []grafana.Item{ // 최근 것부터
		{Time: 2500, Text: "after"},
		{Time: 1500, Text: "in"},
		{Time: 900, Text: "last-before"},
		{Time: 500, Text: "older"},
	}
	got := launchesFor(list, r)
	assert.Equal(t, []rangereport.Pin{{Text: "last-before", At: time.UnixMilli(900)}, {Text: "in", At: time.UnixMilli(1500)}}, got)
}
