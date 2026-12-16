// Command app은 io에서 차량 에이전트 컨테이너를 띄우고 지켜보는 Mac 앱이다.
package main

import (
	"embed"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/sshkey"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/store"
)

//go:embed all:frontend/dist
var assets embed.FS

// version은 빌드 때 -ldflags "-X main.version=x.y.z"로 넣는다(app-v 태그 빌드).
// 직접 빌드하면 dev이고, 업데이트 확인은 Release의 어떤 버전이든 새것으로 본다.
var version = "dev"

func main() {
	if sshkey.AskpassMain() {
		return
	}
	st, err := store.Default()
	if err != nil {
		log.Fatalf("config dir: %v", err)
	}
	app := newApp(st)
	ws, ok, err := st.LoadWindow()
	if err != nil {
		log.Printf("window state: %v", err)
	}
	width, height, start := windowOptions(ws, ok)
	err = wails.Run(&options.App{
		Title:            "ORBIT Load Test",
		Width:            width,
		Height:           height,
		MinWidth:         minWidth,
		MinHeight:        minHeight,
		WindowStartState: start,
		AssetServer:      &assetserver.Options{Assets: assets},
		OnStartup:        app.startup,
		OnDomReady:       app.restoreWindow,
		OnBeforeClose:    app.beforeClose,
		OnShutdown:       app.shutdown,
		Bind:             []interface{}{app},
		// A는 0~255다. 1이면 창 바탕이 거의 투명해 macOS 창 캡처가 비거나 잘린다.
		BackgroundColour: &options.RGBA{R: 255, G: 255, B: 255, A: 255},
	})
	if err != nil {
		log.Fatal(err)
	}
}
