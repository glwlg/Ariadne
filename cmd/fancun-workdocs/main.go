package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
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

// ocrAuthTransport injects the configured OCR API key in-memory on outbound HTTP requests
// without mutating process environment variables (`os.Setenv`), preventing secret leakage to child processes.
type ocrAuthTransport struct {
	base http.RoundTripper
	key  *atomic.Value // holds string
}

func (t *ocrAuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	if t.key != nil {
		if k, _ := t.key.Load().(string); strings.TrimSpace(k) != "" && req.Header.Get("Authorization") == "" {
			cloned := req.Clone(req.Context())
			cloned.Header.Set("Authorization", "Bearer "+strings.TrimSpace(k))
			return base.RoundTrip(cloned)
		}
	}
	return base.RoundTrip(req)
}

func newScopedOCRClient(apiKeyHolder *atomic.Value) *aiclient.OpenAICompatibleImageOCR {
	client := aiclient.NewOpenAICompatibleImageOCR()
	if client.HTTPClient == nil {
		client.HTTPClient = &http.Client{Timeout: 120 * time.Second}
	}
	client.HTTPClient.Transport = &ocrAuthTransport{
		base: client.HTTPClient.Transport,
		key:  apiKeyHolder,
	}
	return client
}

func applyOCRConfigToService(ocrSvc *ocr.Service, apiKeyHolder *atomic.Value, cfg workdocs.SafeDeskConfig) {
	if apiKeyHolder != nil {
		apiKeyHolder.Store(strings.TrimSpace(cfg.OCR.APIKey))
	}
	if ocrSvc == nil {
		return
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
				svc := workdocs.NewServiceHeadless(storageDir, nil)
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
			if workdocs.TrySendRedactCopyIPC(storageDir, paths) {
				fmt.Println("已交由运行中的方寸安全工作台批量脱敏并写入剪贴板")
				return
			}
			var ocrKeyHolder atomic.Value
			ocrKeyHolder.Store("")
			ocrSvc := ocr.NewService(nil, nil)
			ocr.RegisterAIClient(ocrSvc, newScopedOCRClient(&ocrKeyHolder))
			svc := workdocs.NewServiceHeadless(storageDir, standaloneOCRAdapter{ocr: ocrSvc})
			defer svc.Close()
			applyOCRConfigToService(ocrSvc, &ocrKeyHolder, svc.SafeDeskConfig())
			matcher := buildSpanMatcher(svc)
			svc.SetImageRedactor(func(img []byte) ([]byte, int, error) {
				return captureoverlay.RedactImageBytesWithOCR(img, ocrSvc, matcher)
			})
			res, err := svc.CopyRedactedFilesToClipboard(paths, "right_click")
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s 脱敏复制失败: %v\n", appDisplayName, err)
				os.Exit(1)
			}
			fmt.Println("方寸安全脱敏完成：" + res.FormatReceiptSummary())
			return
		}
	}

	mygo.App.SetName(appDisplayName)
	mygo.App.SetVersion(appVersion)
	mygo.App.SetLocale("zh-Hans")
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}

	var ocrKeyHolder atomic.Value
	ocrKeyHolder.Store("")
	captureSvc := capturehistory.NewService()
	clipboardSvc := clipboardhistory.NewService(captureSvc)
	ocrSvc := ocr.NewService(captureSvc, clipboardSvc)
	ocr.RegisterAIClient(ocrSvc, newScopedOCRClient(&ocrKeyHolder))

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
		applyOCRConfigToService(ocrSvc, &ocrKeyHolder, cfg)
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

	var mainWinMu sync.Mutex
	var mainWin *mygo.Window
	var qdCtrl *workdocsui.QuickDropController

	notifyQuickDrop := func(ok bool, title, detail, outPath string) {
		mainWinMu.Lock()
		ctrl := qdCtrl
		mainWinMu.Unlock()
		if ctrl != nil {
			ctrl.Notify(ok, title, detail, outPath)
		}
	}

	stopIPC := svc.StartRedactCopyIPCServerWithProgress(
		func(paths []string) {
			mainWinMu.Lock()
			ctrl := qdCtrl
			mainWinMu.Unlock()
			if ctrl != nil && len(paths) > 0 {
				label := filepath.Base(paths[0])
				if len(paths) > 1 {
					label = fmt.Sprintf("%s 等 %d 个文件", label, len(paths))
				}
				ctrl.ShowProcessing("redact", label)
			}
		},
		func(ev workdocs.RedactProgress) {
			mainWinMu.Lock()
			ctrl := qdCtrl
			mainWinMu.Unlock()
			if ctrl != nil {
				ctrl.UpdateProgress(ev)
			}
		},
		func(ok bool, summary string) {
			if !ok {
				log.Printf("safedesk redact-copy blocked: %s", summary)
				notifyQuickDrop(false, "右键脱敏已拦截", summary, "")
				return
			}
			notifyQuickDrop(true, "脱敏完成 · 直接 Ctrl+V 上传", summary, "")
		},
	)

	hkMgr := workdocs.StartSafeHotkeyManager(svc.SafeDeskConfig(), workdocs.SafeHotkeyCallbacks{
		OnSafePaste: func() {
			txt, err := workdocs.ReadSystemClipboardText()
			if err != nil || strings.TrimSpace(txt) == "" {
				return
			}
			res, err := svc.SafePasteText(txt)
			if err != nil {
				notifyQuickDrop(false, "剪贴板脱敏失败", err.Error(), "")
				return
			}
			if err := workdocs.WriteSystemClipboardText(res.RedactedText); err == nil {
				_ = workdocs.SimulatePasteKeystroke()
				notifyQuickDrop(true, fmt.Sprintf("安全粘贴 · 已脱敏 %d 处", res.HitCount), "已自动替换为脱敏占位符", "")
			}
		},
		OnSafeRestore: func() {
			txt, err := workdocs.ReadSystemClipboardText()
			if err != nil || strings.TrimSpace(txt) == "" {
				return
			}
			res, err := svc.SafeRestoreText(txt)
			if err != nil {
				notifyQuickDrop(false, "剪贴板还原失败", err.Error(), "")
				return
			}
			if err := workdocs.WriteSystemClipboardText(res.RestoredText); err == nil {
				_ = workdocs.SimulatePasteKeystroke()
				notifyQuickDrop(true, fmt.Sprintf("一键还原 · 已恢复 %d 处", res.RestoredCount), "高危密钥令牌已保持拦截", "")
			}
		},
		OnScreenshot: triggerScreenshot,
	})

	svc.SetOnSafeDeskConfigChanged(func(cfg workdocs.SafeDeskConfig) {
		applyRuntimePolicy(cfg)
		hkMgr.UpdateConfig(cfg)
	})

	mygo.App.OnSecondInstance(func(_ []string, _ string) {
		mainWinMu.Lock()
		w := mainWin
		mainWinMu.Unlock()
		if w != nil && !w.IsDestroyed() {
			if w.IsMinimized() {
				w.Restore()
			}
			w.Show()
			w.Focus()
		}
	})

	toggleQuickDrop := func(show bool) {
		mainWinMu.Lock()
		existing := qdCtrl
		mainWinMu.Unlock()
		if !show {
			if existing != nil {
				existing.Close()
			}
			return
		}
		if existing != nil {
			return
		}
		ctrl := workdocsui.OpenQuickDropCorner(workdocsui.QuickDropDeps{
			Service:           svc,
			TriggerScreenshot: triggerScreenshot,
			RevealInExplorer: func(path string) error {
				if strings.TrimSpace(path) != "" {
					mygo.Shell.ShowItemInFolder(path)
				}
				return nil
			},
			OnDisablePersist: func() {
				cfg := svc.SafeDeskConfig()
				if cfg.QuickDropVisible {
					cfg.QuickDropVisible = false
					_ = svc.UpdateSafeDeskConfig(cfg)
				}
			},
			OnClose: func() {
				mainWinMu.Lock()
				qdCtrl = nil
				mainWinMu.Unlock()
			},
		})
		mainWinMu.Lock()
		qdCtrl = ctrl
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
		TriggerScreenshot:      triggerScreenshot,
		ManageScreenshotHotkey: true,
		QueryHotkeyStatuses:    hkMgr.Statuses,
		ToggleQuickDrop:        toggleQuickDrop,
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
		if svc.SafeDeskConfig().QuickDropVisible {
			toggleQuickDrop(true)
		}
		if runtime.GOOS == "windows" && svc.SafeDeskConfig().ContextMenuEnabled {
			go func() {
				if err := workdocs.RegisterSafeContextMenu("", ""); err != nil {
					log.Printf("auto-register safedesk context menu: %v", err)
				}
			}()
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
				toggleQuickDrop(false)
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
