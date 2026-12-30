// Loaded Mile demo: a window around one self-contained page. It holds made-up
// patients only. The one thing it ever does online is look for a new version,
// see updater.go, and it works the same without a connection.
package main

import (
	"context"
	"embed"
	"log"
	"os"
	"path/filepath"

	"loadedmile/demo/internal/update"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:dist
var assets embed.FS

// Set only in test builds, to point at a specific copy of WebView2.
var browserPath string

// A fixed folder, so saved progress survives the download being renamed.
func dataDir() string {
	base, err := os.UserCacheDir() // %LocalAppData%
	if err != nil {
		base = os.TempDir()
	}
	return filepath.Join(base, "Loaded Mile Demo")
}

func main() {
	data := dataDir()
	updates := filepath.Join(data, "updates")
	if len(os.Args) == 3 && os.Args[1] == update.FinishFlag {
		if err := update.Finish(os.Args[2], os.Stdin, update.Normal); err != nil {
			os.Exit(1)
		}
		return
	}
	page, err := assets.ReadFile("dist/index.html")
	if err != nil {
		log.Fatal(err)
	}
	releases, err := update.Releases(page)
	if err != nil {
		log.Fatal(err)
	}
	updater := newUpdater(releases[0].Version, updates)

	err = wails.Run(&options.App{
		Title:            "Loaded Mile demo",
		Width:            1280,
		Height:           720,
		MinWidth:         400,
		MinHeight:        480,
		WindowStartState: options.Maximised,
		BackgroundColour: options.NewRGB(255, 255, 255),
		AssetServer:      &assetserver.Options{Assets: assets},
		OnStartup:        func(ctx context.Context) { updater.ctx = ctx },
		Bind:             []any{updater, &Learning{}},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "loaded-mile-demo-5f0c1f6e",
		},
		Windows: &windows.Options{
			WebviewUserDataPath:  data,
			WebviewBrowserPath:   browserPath,
			IsZoomControlEnabled: true,
			ZoomFactor:           1.0,
		},
	})
	if err != nil {
		os.WriteFile(filepath.Join(os.TempDir(), "loaded-mile-demo-error.txt"), []byte(err.Error()), 0o600)
		os.Exit(1)
	}
}
