package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/rangereport"
)

// RangeReport는 Grafana 구간 하나의 지표·로그 요약을 결과 저장 폴더에 Markdown으로 저장하고
// 경로를 돌려준다. 구간 안에 찍힌 핀도 함께 적는다.
func (a *App) RangeReport(id int64) (string, error) {
	g, ok := a.grafana()
	if !ok {
		return "", fmt.Errorf("설정에 Grafana 토큰이 없다")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Minute)
	defer cancel()
	ranges, err := g.List(ctx, annotationTag, annotationListLimit)
	if err != nil {
		return "", err
	}
	var target *grafana.Item
	for i := range ranges {
		if ranges[i].ID == id {
			target = &ranges[i]
		}
	}
	if target == nil {
		return "", fmt.Errorf("Grafana에 그 구간이 없습니다")
	}
	if target.TimeEnd <= target.Time {
		return "", fmt.Errorf("아직 마감하지 않은 구간입니다. 구간 마감 뒤 만듭니다")
	}
	r := rangereport.Range{Text: target.Text, From: time.UnixMilli(target.Time), To: time.UnixMilli(target.TimeEnd)}
	var pins []rangereport.Pin
	if list, err := g.List(ctx, pinTag, annotationListLimit); err == nil {
		pins = pinsIn(list, r)
	}
	var launches []rangereport.Pin
	if list, err := g.List(ctx, launchTag, annotationListLimit); err == nil {
		launches = launchesFor(list, r)
	}
	now := time.Now()
	md := rangereport.Build(ctx, g, r, pins, launches, a.config().GrafanaURL, now)

	dir := a.config().ReportDir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "range-"+fileSafe(target.Text)+"-"+now.Format("20060102-150405")+".md")
	if err := os.WriteFile(path, []byte(md), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// pinsIn은 구간 안에 찍힌 핀을 시각 순으로 고른다.
func pinsIn(list []grafana.Item, r rangereport.Range) []rangereport.Pin {
	var out []rangereport.Pin
	for i := len(list) - 1; i >= 0; i-- { // 목록은 최근 것부터다
		t := time.UnixMilli(list[i].Time)
		if !t.Before(r.From) && !t.After(r.To) {
			out = append(out, rangereport.Pin{Text: list[i].Text, At: t})
		}
	}
	return out
}
