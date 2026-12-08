package main

import (
	"context"
	"log"
	"os"
	"runtime"
	"time"

	"github.com/local/fanqieweb/internal/appupdate"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

func main() {
	logger := log.New(os.Stdout, "[tomato-desktop] ", log.LstdFlags|log.Lmsgprefix)
	frameless := useFramelessWindow(runtime.GOOS)
	rt := &desktopRuntime{frameless: frameless}

	rootCtx, cancelRoot := context.WithCancel(context.Background())
	defer cancelRoot()

	bridge, err := startLocalBridge(rootCtx, logger, rt)
	if err != nil {
		logger.Fatalf("本地服务启动失败: %v", err)
	}

	appMenu := buildAppMenu()

	err = wails.Run(&options.App{
		Title:            appupdate.AppName,
		Width:            1200,
		Height:           820,
		MinWidth:         420,
		MinHeight:        560,
		Frameless:        frameless,
		BackgroundColour: &options.RGBA{R: 255, G: 255, B: 255, A: 255},
		Menu:             appMenu,
		AssetServer: &assetserver.Options{
			Handler: bridge.ReverseProxy(),
		},
		OnStartup: func(ctx context.Context) {
			rt.SetContext(ctx)
			bridge.StartBackground(rootCtx)
		},
		OnShutdown: func(_ context.Context) {
			cancelRoot()
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			bridge.Shutdown(shutdownCtx)
		},
		Mac: &mac.Options{
			TitleBar:             macTitleBar(),
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			About: &mac.AboutInfo{
				Title:   appupdate.AppName,
				Message: "版本 " + appupdate.Version + "\n" + appupdate.RepoURL,
			},
		},
		Windows: &windows.Options{
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			Theme:                windows.SystemDefault,
		},
	})
	if err != nil {
		logger.Fatalf("桌面窗口启动失败: %v", err)
	}
}

func useFramelessWindow(goos string) bool {
	return goos != "darwin"
}

func macTitleBar() *mac.TitleBar {
	return mac.TitleBarHidden()
}

func buildAppMenu() *menu.Menu {
	if runtime.GOOS != "darwin" {
		return nil
	}
	m := menu.NewMenu()
	m.Append(menu.AppMenu())
	m.Append(menu.EditMenu())
	m.Append(menu.WindowMenu())
	return m
}
