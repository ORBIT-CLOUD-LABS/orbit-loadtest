package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/rangereport"
)

// 차량 띄우기 기록은 띄운 묶음과 실제로 넣은 접속 주소를 Grafana에 남겨, 구간 리포트의
// 시험 조건에 적는다. 접속 주소에 따라 fw 주소 변환을 거치는지가 달라 수치를 비교할 수
// 있는지가 갈린다. 구간(loadtest)·핀(loadtest-pin)과 태그를 나눠 대시보드에 섞이지 않게 한다.
const launchTag = "loadtest-launch"

// launchText는 띄우기 기록의 글이다.
func launchText(p fleet.Progress) string {
	addr := "고정 안 됨(Docker DNS)"
	switch {
	case p.PinnedHost != "" && p.PinnedFixed:
		addr = p.PinnedHost + " (접속 주소 고정)"
	case p.PinnedHost != "":
		addr = p.PinnedHost + " (이름 풀이)"
	}
	return fmt.Sprintf("%s %s대 · 접속 주소 %s", p.Batch, comma(p.Total), addr)
}

// recordLaunch는 띄우기 기록을 Grafana에 남긴다. 토큰이 없거나 실패해도 띄우기는 이어간다.
func (a *App) recordLaunch(p fleet.Progress, at time.Time) error {
	g, ok := a.grafana()
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	_, err := g.Create(ctx, launchText(p), []string{launchTag}, at, time.Time{})
	return err
}

// launchesFor는 구간 안의 띄우기와, 구간 시작 전 마지막 띄우기(구간에도 돌고 있었을 묶음)를
// 시각 순으로 고른다. list는 최근 것부터다.
func launchesFor(list []grafana.Item, r rangereport.Range) []rangereport.Pin {
	var out []rangereport.Pin
	for i := len(list) - 1; i >= 0; i-- {
		t := time.UnixMilli(list[i].Time)
		if t.After(r.To) {
			continue
		}
		p := rangereport.Pin{Text: list[i].Text, At: t}
		if t.Before(r.From) {
			out = []rangereport.Pin{p} // 구간 전 것은 가장 늦은 하나만 남긴다
			continue
		}
		out = append(out, p)
	}
	return out
}
