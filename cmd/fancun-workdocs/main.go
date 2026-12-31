package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"fancun/assets"
	workdocsui "fancun/internal/mygotools/workdocs"
	"fancun/internal/windowidentity"
	"fancun/internal/workdocs"

	"github.com/egoist/mygo"
)

const (
	appDisplayName = "方寸工作文档"
	appDataDirName = "FancunWorkDocs"
)

var appVersion = "dev"

type savedWindowState struct {
	Width     int  `json:"width"`
	Height    int  `json:"height"`
	Maximized bool `json:"maximized"`
}

func standaloneStorageDir() string {
	if env := strings.TrimSpace(os.Getenv("FANCUN_WORKDOCS_DIR")); env != "" {
		return env
	}
	if runtime.GOOS == "windows" {
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			return filepath.Join(appData, appDataDirName)
		}
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, appDataDirName)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".fancun-workdocs")
}

func parseMCPArgs(args []string) (remoteURL, remoteToken string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--url" && i+1 < len(args):
			i++
			remoteURL = args[i]
		case strings.HasPrefix(arg, "--url="):
			remoteURL = strings.TrimPrefix(arg, "--url=")
		case arg == "--token" && i+1 < len(args):
			i++
			remoteToken = args[i]
		case strings.HasPrefix(arg, "--token="):
			remoteToken = strings.TrimPrefix(arg, "--token=")
		}
	}
	return strings.TrimSpace(remoteURL), strings.TrimSpace(remoteToken)
}

func loadWindowState(storageDir string) savedWindowState {
	def := savedWindowState{Width: 1360, Height: 860}
	raw, err := os.ReadFile(filepath.Join(storageDir, "window_state.json"))
	if err != nil || len(raw) == 0 {
		return def
	}
	var st savedWindowState
	if err := json.Unmarshal(raw, &st); err != nil {
		return def
	}
	if st.Width < 960 || st.Width > 7680 {
		st.Width = def.Width
	}
	if st.Height < 640 || st.Height > 4320 {
		st.Height = def.Height
	}
	return st
}

func saveWindowState(storageDir string, st savedWindowState) {
	if storageDir == "" || st.Width < 960 || st.Height < 640 {
		return
	}
	_ = os.MkdirAll(storageDir, 0o755)
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	path := filepath.Join(storageDir, "window_state.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err == nil {
		_ = os.Rename(tmp, path)
	}
}

func main() {
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(50)
	}

	if len(os.Args) > 1 {
		switch strings.ToLower(strings.TrimSpace(os.Args[1])) {
		case "--version", "-v", "version":
			fmt.Printf("%s %s (%s/%s)\n", appDisplayName, appVersion, runtime.GOOS, runtime.GOARCH)
			return
		case "mcp-docs":
			storageDir := standaloneStorageDir()
			remoteURL, remoteToken := parseMCPArgs(os.Args[2:])
			var err error
			if remoteURL != "" {
				err = workdocs.RunStdioMCPBridge(context.Background(), os.Stdin, os.Stdout, remoteURL, remoteToken)
			} else {
				svc := workdocs.NewServiceWithDir(storageDir, nil)
				defer svc.Close()
				err = workdocs.RunStdioMCP(context.Background(), os.Stdin, os.Stdout, svc)
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s mcp-docs: %v\n", appDisplayName, err)
				os.Exit(1)
			}
			return
		}
	}

	storageDir := standaloneStorageDir()
	svc := workdocs.NewServiceWithDir(storageDir, nil)
	if svc.MCPConfig().Enabled {
		_ = svc.StartMCP()
	}

	mygo.App.SetName(appDisplayName)
	mygo.App.SetLocale("zh-Hans")

	var mainWinMu sync.Mutex
	var mainWin *mygo.Window

	content, bind, _, cleanup := workdocsui.NewView(workdocsui.Deps{
		AppTitle: appDisplayName,
		Service:  svc,
		CopyText: func(text string) bool {
			mygo.Clipboard.WriteText(text)
			return true
		},
		ReadClipboard: func() string {
			return mygo.Clipboard.ReadText()
		},
		OpenWithSystem: func(path string) {
			if strings.TrimSpace(path) != "" {
				_ = mygo.Shell.OpenPath(path)
			}
		},
		RevealInExplorer: func(path string) error {
			if strings.TrimSpace(path) == "" {
				return nil
			}
			mygo.Shell.ShowItemInFolder(path)
			return nil
		},
		PickDirectory: func() (string, error) {
			mainWinMu.Lock()
			parent := mainWin
			mainWinMu.Unlock()
			res, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:    parent,
				Title:     "选择工作文档文件夹",
				Directory: true,
			})
			if err != nil || len(res) == 0 {
				return "", err
			}
			return res[0], nil
		},
	})

	mygo.App.WhenReady(func() {
		st := loadWindowState(storageDir)
		opts := mygo.WindowOptions{
			Title:             appDisplayName,
			Content:           content,
			Width:             st.Width,
			Height:            st.Height,
			MinWidth:          980,
			MinHeight:         660,
			Maximized:         st.Maximized,
			TitleBarStyle:     mygo.TitleBarHidden,
			TitleBarHeight:    34,
			HideWindowButtons: true,
		}
		win := mygo.NewWindow(opts)
		if win == nil {
			svc.Close()
			mygo.App.Quit()
			return
		}
		mainWinMu.Lock()
		mainWin = win
		mainWinMu.Unlock()

		if len(assets.WorkDocsLogoPNG) > 0 {
			win.SetIcon(assets.WorkDocsLogoPNG)
		}
		windowidentity.Apply(win, "work-docs")
		if bind != nil {
			bind(win)
		}
		if st.Maximized && !win.IsMaximized() {
			win.Maximize()
		}

		// Persist standalone window geometry with debounce.
		var saveMu sync.Mutex
		var saveTimer *time.Timer
		curState := st
		scheduleSave := func() {
			saveMu.Lock()
			if saveTimer != nil {
				saveTimer.Stop()
			}
			snap := curState
			saveTimer = time.AfterFunc(300*time.Millisecond, func() {
				saveWindowState(storageDir, snap)
			})
			saveMu.Unlock()
		}
		win.OnResize(func() {
			if win.IsMaximized() || win.IsMinimized() {
				return
			}
			w, h := win.Size()
			if w < 960 || h < 640 {
				return
			}
			saveMu.Lock()
			curState.Width = w
			curState.Height = h
			curState.Maximized = false
			saveMu.Unlock()
			scheduleSave()
		})
		win.OnMaximize(func() {
			saveMu.Lock()
			curState.Maximized = true
			saveMu.Unlock()
			scheduleSave()
		})
		win.OnUnmaximize(func() {
			saveMu.Lock()
			curState.Maximized = false
			saveMu.Unlock()
			scheduleSave()
		})

		var closeOnce sync.Once
		win.OnClosed(func() {
			closeOnce.Do(func() {
				saveMu.Lock()
				if saveTimer != nil {
					saveTimer.Stop()
				}
				snap := curState
				saveMu.Unlock()
				saveWindowState(storageDir, snap)
				if cleanup != nil {
					cleanup()
				}
				svc.Close()
				mygo.App.Quit()
			})
		})
	})

	if err := mygo.App.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "%s启动失败: %v\n", appDisplayName, err)
		svc.Close()
		os.Exit(1)
	}
}
