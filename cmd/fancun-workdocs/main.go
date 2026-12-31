package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"fancun/assets"
	"fancun/internal/aiclient"
	"fancun/internal/capturehistory"
	"fancun/internal/captureoverlay"
	"fancun/internal/clipboardhistory"
	workdocsui "fancun/internal/mygotools/workdocs"
	"fancun/internal/nativecapture"
	"fancun/internal/ocr"
	"fancun/internal/windowidentity"
	"fancun/internal/workdocs"

	"github.com/egoist/mygo"
)

const (
	appDisplayName = "方寸安全工作台"
	appDataDirName = "FancunWorkDocs"
)

var appVersion = "dev"

type savedWindowState struct {
	Width     int  `json:"width"`
	Height    int  `json:"height"`
	Maximized bool `json:"maximized"`
}

type standaloneOCRAdapter struct {
	ocr *ocr.Service
}

func (a standaloneOCRAdapter) RecognizeImagePath(path string) workdocs.OCRTextResult {
	if a.ocr == nil {
		return workdocs.OCRTextResult{OK: false, Error: "OCR 服务未初始化"}
	}
	res := a.ocr.RecognizeImagePath(path)
	return workdocs.OCRTextResult{OK: res.OK, Text: res.Text, Error: res.Error}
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

func buildSpanMatcher(svc *workdocs.Service) captureoverlay.SensitiveMatcherFunc {
	return func(text string) []captureoverlay.SensitiveSpan {
		spans := svc.FindSensitiveSpans(text)
		if len(spans) == 0 {
			return nil
		}
		out := make([]captureoverlay.SensitiveSpan, 0, len(spans))
		for _, sp := range spans {
			out = append(out, captureoverlay.SensitiveSpan{Start: sp.OrigStart, End: sp.OrigEnd})
		}
		return out
	}
}

func applyOCRConfigToService(ocrSvc *ocr.Service, cfg workdocs.SafeDeskConfig) {
	if ocrSvc == nil {
		return
	}
	if strings.TrimSpace(cfg.OCR.APIKey) != "" {
		_ = os.Setenv("FANCUN_OCR_API_KEY", strings.TrimSpace(cfg.OCR.APIKey))
	}
	provider := strings.TrimSpace(cfg.OCR.Provider)
	if provider == "" {
		provider = "openai-compatible"
	}
	ocrSvc.ApplyAIOCRPolicy(ocr.AIOCRPolicy{
		Enabled:  cfg.OCR.Enabled,
		Provider: provider,
		BaseURL:  strings.TrimSpace(cfg.OCR.BaseURL),
		Model:    strings.TrimSpace(cfg.OCR.Model),
	})
}

func main() {
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(50)
	}

	storageDir := standaloneStorageDir()

	if len(os.Args) > 1 {
		switch strings.ToLower(strings.TrimSpace(os.Args[1])) {
		case "--version", "-v", "version":
			fmt.Printf("%s %s (%s/%s)\n", appDisplayName, appVersion, runtime.GOOS, runtime.GOARCH)
			return
		case "mcp-docs":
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
		case "--redact-copy":
			paths := os.Args[2:]
			ocrSvc := ocr.NewService(nil, nil)
			ocr.RegisterAIClient(ocrSvc, aiclient.NewOpenAICompatibleImageOCR())
			tmpSvc := workdocs.NewServiceWithDir(storageDir, standaloneOCRAdapter{ocr: ocrSvc})
			applyOCRConfigToService(ocrSvc, tmpSvc.SafeDeskConfig())
			matcher := buildSpanMatcher(tmpSvc)
			tmpSvc.Close()

			summary, err := workdocs.RunCLIFileRedactCopy(storageDir, standaloneOCRAdapter{ocr: ocrSvc}, func(img []byte) ([]byte, int, error) {
				return captureoverlay.RedactImageBytesWithOCR(img, ocrSvc, matcher)
			}, paths)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s 脱敏复制失败: %v\n", appDisplayName, err)
				os.Exit(1)
			}
			fmt.Println(summary)
			return
		}
	}

	captureSvc := capturehistory.NewService()
	clipboardSvc := clipboardhistory.NewService(captureSvc)
	ocrSvc := ocr.NewService(captureSvc, clipboardSvc)
	ocr.RegisterAIClient(ocrSvc, aiclient.NewOpenAICompatibleImageOCR())

	svc := workdocs.NewServiceWithDir(storageDir, standaloneOCRAdapter{ocr: ocrSvc})
	spanMatcher := buildSpanMatcher(svc)
	svc.SetImageRedactor(func(img []byte) ([]byte, int, error) {
		return captureoverlay.RedactImageBytesWithOCR(img, ocrSvc, spanMatcher)
	})

	var nativeCaptureMgr *nativecapture.Manager
	var captureOverlaySvc *captureoverlay.Service
	if runtime.GOOS == "windows" {
		nativeCaptureMgr = nativecapture.NewManager(nativecapture.Options{
			PipeName: "fancun-safedesk-capture",
		})
		captureOverlaySvc = captureoverlay.NewServiceWithNative(captureSvc, nil, nativeCaptureMgr, ocrSvc)
		captureOverlaySvc.SetSensitiveMatcher(spanMatcher)
		captureOverlaySvc.SetOnRedactionAudit(svc.RecordScreenshotRedactionEvent)
	}

	applyRuntimePolicy := func(cfg workdocs.SafeDeskConfig) {
		applyOCRConfigToService(ocrSvc, cfg)
		if captureOverlaySvc != nil {
			captureOverlaySvc.ApplyScreenshotPolicy(captureoverlay.ScreenshotPolicy{
				AutoCopy:     true,
				AutoRedact:   cfg.ScreenshotAutoRedact,
				RedactPhones: true,
			})
		}
	}
	applyRuntimePolicy(svc.SafeDeskConfig())

	if svc.MCPConfig().Enabled {
		_ = svc.StartMCP()
	}

	triggerScreenshot := func() {
		go func() {
			if runtime.GOOS == "windows" && captureOverlaySvc != nil {
				res := captureOverlaySvc.Open()
				if !res.OK && res.Message != "" {
					log.Printf("safedesk screenshot: %s", res.Message)
				}
				return
			}
			if runtime.GOOS == "darwin" {
				_, err := svc.CaptureAndRedactScreenshotMacOS(svc.SafeDeskConfig().ScreenshotAutoRedact)
				if err != nil {
					log.Printf("safedesk macOS screenshot: %v", err)
				}
			}
		}()
	}

	stopIPC := svc.StartRedactCopyIPCServer(func(ok bool, summary string) {
		if !ok {
			log.Printf("safedesk redact-copy blocked: %s", summary)
		}
	})

	hkMgr := workdocs.StartSafeHotkeyManager(svc.SafeDeskConfig(), workdocs.SafeHotkeyCallbacks{
		OnSafePaste: func() {
			txt, err := workdocs.ReadSystemClipboardText()
			if err != nil || strings.TrimSpace(txt) == "" {
				return
			}
			res, err := svc.SafePasteText(txt)
			if err != nil {
				return
			}
			if err := workdocs.WriteSystemClipboardText(res.RedactedText); err == nil {
				_ = workdocs.SimulatePasteKeystroke()
			}
		},
		OnSafeRestore: func() {
			txt, err := workdocs.ReadSystemClipboardText()
			if err != nil || strings.TrimSpace(txt) == "" {
				return
			}
			res, err := svc.SafeRestoreText(txt)
			if err != nil {
				return
			}
			if err := workdocs.WriteSystemClipboardText(res.RestoredText); err == nil {
				_ = workdocs.SimulatePasteKeystroke()
			}
		},
		OnScreenshot: triggerScreenshot,
	})

	svc.SetOnSafeDeskConfigChanged(func(cfg workdocs.SafeDeskConfig) {
		applyRuntimePolicy(cfg)
		hkMgr.UpdateConfig(cfg)
	})

	mygo.App.SetName(appDisplayName)
	mygo.App.SetLocale("zh-Hans")

	var mainWinMu sync.Mutex
	var mainWin *mygo.Window
	var qdWin *mygo.Window

	toggleQuickDrop := func(show bool) {
		mainWinMu.Lock()
		existing := qdWin
		mainWinMu.Unlock()
		if !show {
			if existing != nil {
				existing.Close()
			}
			return
		}
		if existing != nil {
			existing.Focus()
			return
		}
		w := workdocsui.OpenQuickDropWindow(workdocsui.QuickDropDeps{
			Service:           svc,
			TriggerScreenshot: triggerScreenshot,
			RevealInExplorer: func(path string) error {
				if strings.TrimSpace(path) != "" {
					mygo.Shell.ShowItemInFolder(path)
				}
				return nil
			},
			OnClose: func() {
				mainWinMu.Lock()
				qdWin = nil
				mainWinMu.Unlock()
			},
		})
		mainWinMu.Lock()
		qdWin = w
		mainWinMu.Unlock()
	}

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
				Title:     "选择文件夹",
				Directory: true,
			})
			if err != nil || len(res) == 0 {
				return "", err
			}
			return res[0], nil
		},
		TriggerScreenshot:   triggerScreenshot,
		QueryHotkeyStatuses: hkMgr.Statuses,
		ToggleQuickDrop:     toggleQuickDrop,
		OnSafeDeskConfigUpdated: func(cfg workdocs.SafeDeskConfig) {
			applyRuntimePolicy(cfg)
			hkMgr.UpdateConfig(cfg)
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
			hkMgr.Close()
			stopIPC()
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
				hkMgr.Close()
				stopIPC()
				svc.Close()
				mygo.App.Quit()
			})
		})
	})

	if err := mygo.App.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "%s启动失败: %v\n", appDisplayName, err)
		hkMgr.Close()
		stopIPC()
		svc.Close()
		os.Exit(1)
	}
}
