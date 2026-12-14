package main

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// 핀은 문제가 보인 한 시점을 Grafana에 남긴다. 구간(loadtest)과 태그를 나눈 것은
// 대시보드의 구간 목록 패널이 누르면 시작~끝으로 범위를 바꾸는데, 폭이 0인 핀이
// 섞이면 빈 범위로 이동하기 때문이다. Grafana는 핀 전용 쿼리·목록을 따로 둔다.
const pinTag = "loadtest-pin"

// PinCategories는 핀 분류다. 태그는 pin:<소문자>, 글은 [<대문자>] 메모다.
var PinCategories = scenario.PinCategories

// pinRecentLimit는 핀 창 아래에 보이는 최근 핀 수다.
const pinRecentLimit = 5

// pinText는 Grafana에 보일 글이다. 메모가 없으면 분류만 남긴다.
func pinText(category, memo string) string {
	if memo = strings.TrimSpace(memo); memo == "" {
		return "[" + category + "]"
	}
	return "[" + category + "] " + memo
}

// AddPin은 at(유닉스 밀리초, 0이면 지금) 시점에 핀을 남긴다. at은 핀 창을 연 시각이라
// 메모를 쓰는 동안 시각이 밀리지 않는다.
func (a *App) AddPin(category, memo string, at int64) (grafana.Item, error) {
	category = strings.ToUpper(strings.TrimSpace(category))
	if !slices.Contains(PinCategories, category) {
		return grafana.Item{}, fmt.Errorf("모르는 핀 분류입니다: %s", category)
	}
	g, ok := a.grafana()
	if !ok {
		return grafana.Item{}, fmt.Errorf("설정에 Grafana 토큰이 없다")
	}
	when := time.Now()
	if at > 0 {
		when = time.UnixMilli(at)
	}
	text := pinText(category, memo)
	tags := []string{pinTag, "pin:" + strings.ToLower(category)}
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	id, err := g.Create(ctx, text, tags, when, time.Time{})
	if err != nil {
		return grafana.Item{}, err
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return grafana.Item{}, fmt.Errorf("핀은 남겼지만 id를 읽지 못했습니다: %s", id)
	}
	return grafana.Item{ID: n, Time: when.UnixMilli(), TimeEnd: when.UnixMilli(), Text: text, Tags: tags}, nil
}

// RecentPins는 최근 핀을 새것부터 읽는다.
func (a *App) RecentPins() ([]grafana.Item, error) {
	g, ok := a.grafana()
	if !ok {
		return nil, fmt.Errorf("설정에 Grafana 토큰이 없다")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	return g.List(ctx, pinTag, pinRecentLimit)
}

// mergeByTime은 구간과 핀을 한 목록으로 합쳐 새것부터 늘어놓는다.
func mergeByTime(lists ...[]grafana.Item) []grafana.Item {
	var out []grafana.Item
	for _, l := range lists {
		out = append(out, l...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time > out[j].Time })
	return out
}
