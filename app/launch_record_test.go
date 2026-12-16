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

// 구간 끝까지, 구간 시작 전 24시간 안에 띄운 기록을 모두 시각 순으로 고른다.
func TestLaunchesFor(t *testing.T) {
	from := time.Date(2026, 12, 16, 10, 10, 0, 0, time.UTC)
	r := rangereport.Range{From: from, To: from.Add(10 * time.Minute)}
	at := func(d time.Duration) int64 { return from.Add(d).UnixMilli() }
	list := []grafana.Item{ // 최근 것부터
		{Time: at(15 * time.Minute), Text: "after"},
		{Time: at(5 * time.Minute), Text: "in"},
		{Time: at(-5 * time.Minute), Text: "before-b"},
		{Time: at(-10 * time.Minute), Text: "before-a"},
		{Time: at(-25 * time.Hour), Text: "too-old"},
	}
	var got []string
	for _, p := range launchesFor(list, r) {
		got = append(got, p.Text)
	}
	assert.Equal(t, []string{"before-a", "before-b", "in"}, got)
}
