package main

import (
	"context"

	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/store"
)

// 창 기본 크기와 최소 크기. 최소는 처음 정한 1000×700의 60%다. 그보다 좁으면
// 화면이 사이드바를 접고 여백을 줄여 맞춘다(app.js applyLayout).
const (
	defaultWidth  = 1400
	defaultHeight = 900
	minWidth      = 600
	minHeight     = 420
)

// windowOptions는 지난번 창 크기·상태로 시작 크기를 정한다. 위치는 창이 뜬 뒤
// restoreWindow에서 옮긴다(시작 옵션에 위치가 없다).
func windowOptions(ws store.WindowState, ok bool) (w, h int, start options.WindowStartState) {
	w, h, start = defaultWidth, defaultHeight, options.Normal
	if !ok {
		return
	}
	if ws.Width >= minWidth && ws.Height >= minHeight {
		w, h = ws.Width, ws.Height
	}
	switch {
	case ws.Fullscreen:
		start = options.Fullscreen
	case ws.Maximised:
		start = options.Maximised
	}
	return
}

// restoreWindow는 지난번 위치로 창을 옮긴다. 화면 구성이 바뀌어 창이 화면 밖으로
// 나가지 않게, 왼쪽 위가 지금 주 화면 안에 있을 때만 옮긴다.
func (a *App) restoreWindow(ctx context.Context) {
	ws, ok, err := a.store.LoadWindow()
	if err != nil || !ok || !ws.HasPosition || ws.Fullscreen || ws.Maximised {
		return
	}
	screens, err := runtime.ScreenGetAll(ctx)
	if err != nil {
		return
	}
	for _, s := range screens {
		if s.IsPrimary && ws.X >= 0 && ws.Y >= 0 && ws.X < s.Size.Width-100 && ws.Y < s.Size.Height-100 {
			runtime.WindowSetPosition(ctx, ws.X, ws.Y)
			return
		}
	}
}

// SaveWindowState는 지금 창 크기·위치·전체 화면 여부를 남긴다. 화면이 창 크기를 바꿀
// 때마다(잠깐 기다려 한 번) 부르고, 앱을 닫을 때도 부른다. 전체 화면·최대화일 때는
// 그 상태만 남기고 크기는 그 전 보통 크기를 그대로 둔다.
func (a *App) SaveWindowState() error {
	ctx := a.ctx
	prev, _, _ := a.store.LoadWindow()
	ws := prev
	ws.Fullscreen = runtime.WindowIsFullscreen(ctx)
	ws.Maximised = !ws.Fullscreen && runtime.WindowIsMaximised(ctx)
	if !ws.Fullscreen && !ws.Maximised && !runtime.WindowIsMinimised(ctx) {
		ws.Width, ws.Height = runtime.WindowGetSize(ctx)
		ws.X, ws.Y = runtime.WindowGetPosition(ctx)
		ws.HasPosition = true
	}
	if ws == prev {
		return nil
	}
	return a.store.SaveWindow(ws)
}

// ToggleFullscreen은 전체 화면을 켜거나 끄고 바뀐 상태를 돌려준다.
func (a *App) ToggleFullscreen() bool {
	if runtime.WindowIsFullscreen(a.ctx) {
		runtime.WindowUnfullscreen(a.ctx)
		return false
	}
	_ = a.SaveWindowState()
	runtime.WindowFullscreen(a.ctx)
	return true
}

// beforeClose는 닫기 전에 창 상태를 남기고 io의 앱 목록에서 빠진다. false면 그대로 닫는다.
func (a *App) beforeClose(ctx context.Context) bool {
	_ = a.SaveWindowState()
	a.leaveClients()
	return false
}
