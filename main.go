// Loaded Mile demo: a window around one self-contained page. It opens no
// network connections of its own and holds made-up patients only.
package main

import (
	"embed"
	"os"
	"path/filepath"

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
	err := wails.Run(&options.App{
		Title:            "Loaded Mile demo",
		Width:            1280,
		Height:           720,
		MinWidth:         400,
		MinHeight:        480,
		WindowStartState: options.Maximised,
		BackgroundColour: options.NewRGB(255, 255, 255),
		AssetServer:      &assetserver.Options{Assets: assets},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "loaded-mile-demo-5f0c1f6e",
		},
		Windows: &windows.Options{
			WebviewUserDataPath:  dataDir(),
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
