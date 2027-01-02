package main

import (
	"fmt"
	"os"
	"runtime/debug"
	"strings"

	imageviewerui "fancun/internal/mygotools/imageviewer"
	"fancun/internal/toolwindows"
	"fancun/internal/windowidentity"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func parseImageArgs(args []string) []string {
	paths := make([]string, 0, len(args))
	for _, arg := range args {
		a := strings.TrimSpace(arg)
		if a == "" || strings.HasPrefix(a, "-") {
			continue
		}
		paths = append(paths, a)
	}
	return paths
}

func main() {
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(30)
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(256 << 20)
	}

	mygo.App.SetName("Fancun 看图")
	mygo.App.SetLocale("zh-Hans")

	initialPaths := parseImageArgs(os.Args[1:])
	ctrl := imageviewerui.NewController(imageviewerui.Deps{
		InitialPaths: initialPaths,
	})
	content := ui.View(ctrl.Render)

	mygo.App.OnOpenFile(func(path string) {
		if strings.TrimSpace(path) != "" {
			ctrl.OpenPaths([]string{path})
		}
	})

	mygo.App.WhenReady(func() {
		opts := imageviewerui.WindowOptions("Fancun 看图", content)
		w, h, startMax := toolwindows.LoadSavedWindowSize("image-viewer")
		if w > 0 && h > 0 {
			opts.Width = w
			opts.Height = h
		}
		opts.Maximized = startMax
		win := mygo.NewWindow(opts)
		if win == nil {
			return
		}
		windowidentity.Apply(win, "image-viewer")
		toolwindows.BindStandaloneWindowSizePersistence(win, "image-viewer", opts.Width, opts.Height, startMax)
		ctrl.BindWindow(win)
		if startMax && !win.IsMaximized() {
			win.Maximize()
		}
		win.OnClosed(func() {
			ctrl.Cleanup()
		})
	})

	if err := mygo.App.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Fancun 看图启动失败: %v\n", err)
		os.Exit(1)
	}
}
