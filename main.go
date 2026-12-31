package main

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"fancun/internal/aiclient"
	"fancun/internal/airplay"
	"fancun/internal/apitesting"
	"fancun/internal/appdb"
	"fancun/internal/applog"
	"fancun/internal/apps"
	"fancun/internal/appupdate"
	"fancun/internal/capturehistory"
	"fancun/internal/captureoverlay"

	"fancun/internal/clipboardhistory"
	"fancun/internal/contracts"

	"fancun/internal/diskradar"
	"fancun/internal/filesearch"
	"fancun/internal/hosts"
	"fancun/internal/imageindex"
	"fancun/internal/imageviewer"
	"fancun/internal/jsoncompare"
	"fancun/internal/launchers"
	"fancun/internal/launcherwindow"
	"fancun/internal/mygolauncher"
	airplayui "fancun/internal/mygotools/airplay"
	apitestingui "fancun/internal/mygotools/apitesting"
	captureui "fancun/internal/mygotools/capture"
	clipboardui "fancun/internal/mygotools/clipboard"
	diskradarui "fancun/internal/mygotools/diskradar"
	hostsui "fancun/internal/mygotools/hosts"
	imageviewerui "fancun/internal/mygotools/imageviewer"
	"fancun/internal/mygotools/jsoncmp"
	"fancun/internal/mygotools/netmon"
	notepadui "fancun/internal/mygotools/notepad"
	pinnedui "fancun/internal/mygotools/pinned"
	settingsui "fancun/internal/mygotools/settings"
	workdocsui "fancun/internal/mygotools/workdocs"
	workflowui "fancun/internal/mygotools/workflow"
	"fancun/internal/mygoui"
	"fancun/internal/nativecapture"
	"fancun/internal/networkmonitor"
	"fancun/internal/notepad"
	"fancun/internal/ocr"
	"fancun/internal/pinnedimage"
	"fancun/internal/platform"
	"fancun/internal/plugins"
	"fancun/internal/qrscan"
	"fancun/internal/release"
	"fancun/internal/search"
	"fancun/internal/secrets"
	"fancun/internal/settings"
	"fancun/internal/shell"
	"fancun/internal/toolwindows"
	"fancun/internal/workdocs"
	"fancun/internal/workflows"

	"github.com/egoist/mygo"
)

//go:embed assets/logo.png
var appIcon []byte

//go:embed assets/logo.png
var trayIcon []byte

var appVersion = "dev"

func main() {
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(50)
	}
	if _, err := handleRestartReplacementArgs(os.Args[1:], os.Getpid(), waitForRestartReplacementProcess); err != nil {
		fmt.Fprintf(os.Stderr, "Fancun restart replacement: %v\n", err)
	}

	if len(os.Args) > 1 && strings.EqualFold(os.Args[1], "filesearch-service") {
		if err := filesearch.RunWindowsServiceWithPolicyProvider(os.Args[2:], fileSearchPolicyProvider(os.Args[2:])); err != nil {
			fmt.Fprintf(os.Stderr, "Fancun file search service: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && strings.EqualFold(os.Args[1], "filesearch-service-install") {
		exePath, err := os.Executable()
		if err == nil {
			err = filesearch.InstallWindowsService("Fancun", exePath, "--settings-config", settings.NewService().ConfigPath())
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "Fancun search service install: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && strings.EqualFold(os.Args[1], "filesearch-service-remove") {
		if err := filesearch.RemoveWindowsService(); err != nil {
			fmt.Fprintf(os.Stderr, "Fancun search service remove: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && strings.EqualFold(os.Args[1], "--redact-copy") {
		ocrSvc := ocr.NewService(nil, nil)
		ocr.RegisterAIClient(ocrSvc, aiclient.NewOpenAICompatibleImageOCR())
		applyOCRAIRuntime(ocrSvc, settings.NewService().GetSettings().AI)
		tmpSvc := workdocs.NewService(workDocsOCRAdapter{ocr: ocrSvc})
		matcher := func(text string) []captureoverlay.SensitiveSpan {
			spans := tmpSvc.FindSensitiveSpans(text)
			out := make([]captureoverlay.SensitiveSpan, 0, len(spans))
			for _, sp := range spans {
				out = append(out, captureoverlay.SensitiveSpan{Start: sp.OrigStart, End: sp.OrigEnd})
			}
			return out
		}
		tmpSvc.Close()
		summary, err := workdocs.RunCLIFileRedactCopy("", workDocsOCRAdapter{ocr: ocrSvc}, func(img []byte) ([]byte, int, error) {
			return captureoverlay.RedactImageBytesWithOCR(img, ocrSvc, matcher)
		}, os.Args[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "Fancun redact-copy: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(summary)
		return
	}
	if len(os.Args) > 1 && strings.EqualFold(os.Args[1], "mcp-docs") {
		var remoteURL, remoteToken string
		for i := 2; i < len(os.Args); i++ {
			arg := os.Args[i]
			switch {
			case arg == "--url" && i+1 < len(os.Args):
				i++
				remoteURL = os.Args[i]
			case strings.HasPrefix(arg, "--url="):
				remoteURL = strings.TrimPrefix(arg, "--url=")
			case arg == "--token" && i+1 < len(os.Args):
				i++
				remoteToken = os.Args[i]
			case strings.HasPrefix(arg, "--token="):
				remoteToken = strings.TrimPrefix(arg, "--token=")
			}
		}
		var err error
		if strings.TrimSpace(remoteURL) != "" {
			err = workdocs.RunStdioMCPBridge(context.Background(), os.Stdin, os.Stdout, remoteURL, remoteToken)
		} else {
			err = workdocs.RunStdioMCP(context.Background(), os.Stdin, os.Stdout, nil)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "Fancun workdocs mcp: %v\n", err)
			os.Exit(1)
		}
		return
	}

	logService := applog.NewService()
	if err := logService.Start(); err != nil {
		log.Printf("start app log: %v", err)
	} else {
		log.SetOutput(io.MultiWriter(os.Stderr, logService))
		if logDir := strings.TrimSpace(logService.Status().Directory); logDir != "" {
			if crashFile, err := os.OpenFile(filepath.Join(logDir, "crash.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
				_ = debug.SetCrashOutput(crashFile, debug.CrashOptions{})
				_ = crashFile.Close()
			}
		}
		log.Println("Fancun starting")
	}
	appService := apps.NewService()
	fileSearchService := filesearch.NewService()
	appService.SetIconHandlers(
		func(path string) *contracts.IconAsset {
			return fileSearchService.LookupCachedFileIcon(path, false)
		},
		func(path string) *contracts.IconAsset {
			return fileSearchService.PreloadFileIcon(path, false)
		},
	)
	launcherService := launchers.NewService()
	captureService := capturehistory.NewService()
	clipboardService := clipboardhistory.NewService(captureService)
	pinnedImageService := pinnedimage.NewService(captureService, clipboardService)
	hostsService := hosts.NewService()
	jsonCompareService := jsoncompare.NewService()
	apiTestingService := apitesting.NewService()
	notepadService := notepad.NewService()
	diskRadarService := diskradar.NewService()
	networkMonitorService := networkmonitor.NewService()
	networkMonitorService.SetProcessIconResolver(func(path string) string {
		if icon := fileSearchService.ResolveFileIcon(path); icon != nil {
			return icon.URL
		}
		return ""
	})
	qrScanService := qrscan.NewService(captureService)
	airplayService := airplay.NewService()
	pluginService := plugins.NewService()
	workflowService := workflows.NewService(pluginService)
	secretsService := secrets.NewService()
	settingsService := settings.NewService()
	pluginService.ApplyEnabled(settingsService.GetSettings().Plugins.Enabled)
	releaseService := release.NewService()
	ocrService := ocr.NewService(captureService, clipboardService)
	ocr.RegisterAIClient(ocrService, aiclient.NewOpenAICompatibleImageOCR())
	workDocsService := workdocs.NewService(workDocsOCRAdapter{ocr: ocrService})
	toolWindowService := toolwindows.NewService()
	toolWindowService.SetWindowIcon(appIcon)
	var nativeCaptureManager *nativecapture.Manager
	if runtime.GOOS == "windows" {
		nativeCaptureManager = nativecapture.NewManager(nativecapture.Options{})
		toolwindows.ConfigureNativeNetworkMini(toolWindowService, nativeCaptureManager, networkMonitorService.Snapshot)
	}
	captureOverlayService := captureoverlay.NewServiceWithNative(captureService, pinnedImageService, nativeCaptureManager, ocrService)
	captureOverlayService.SetFocusSuspension(toolWindowService.SetCaptureFocusSuspended)

	// Unify screenshot redaction and workdocs redaction on ONE shared sensitive engine & OCR model.
	unifiedSpanMatcher := func(text string) []captureoverlay.SensitiveSpan {
		spans := workDocsService.FindSensitiveSpans(text)
		if len(spans) == 0 {
			return nil
		}
		out := make([]captureoverlay.SensitiveSpan, 0, len(spans))
		for _, sp := range spans {
			out = append(out, captureoverlay.SensitiveSpan{Start: sp.OrigStart, End: sp.OrigEnd})
		}
		return out
	}
	captureOverlayService.SetSensitiveMatcher(unifiedSpanMatcher)
	captureOverlayService.SetOnRedactionAudit(workDocsService.RecordScreenshotRedactionEvent)
	workDocsService.SetImageRedactor(func(img []byte) ([]byte, int, error) {
		return captureoverlay.RedactImageBytesWithOCR(img, ocrService, unifiedSpanMatcher)
	})
	// One-time gentle migration of legacy screenshot-only RedactKeywords into the unified dictionary.
	for _, kw := range settingsService.GetSettings().Screenshot.RedactKeywords {
		if strings.TrimSpace(kw) != "" {
			_, _ = workDocsService.AddRedactionEntryWithOptions(kw, workdocs.CatTerm, "", "personal", true)
		}
	}
	stopRedactIPC := workDocsService.StartRedactCopyIPCServer(func(ok bool, summary string) {
		if !ok {
			log.Printf("workdocs redact-copy blocked: %s", summary)
		}
	})
	defer stopRedactIPC()
	safeHotkeyMgr := workdocs.StartSafeHotkeyManager(workDocsService.SafeDeskConfig(), workdocs.SafeHotkeyCallbacks{
		OnSafePaste: func() {
			txt, err := workdocs.ReadSystemClipboardText()
			if err != nil || strings.TrimSpace(txt) == "" {
				return
			}
			res, err := workDocsService.SafePasteText(txt)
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
			res, err := workDocsService.SafeRestoreText(txt)
			if err != nil {
				return
			}
			if err := workdocs.WriteSystemClipboardText(res.RestoredText); err == nil {
				_ = workdocs.SimulatePasteKeystroke()
			}
		},
	})
	defer safeHotkeyMgr.Close()
	workDocsService.SetOnSafeDeskConfigChanged(func(cfg workdocs.SafeDeskConfig) {
		safeHotkeyMgr.UpdateConfig(cfg)
		if cfg.OCR.Enabled && cfg.OCR.BaseURL != "" {
			if cfg.OCR.APIKey != "" {
				_ = os.Setenv("FANCUN_OCR_API_KEY", cfg.OCR.APIKey)
			}
			ocrService.ApplyAIOCRPolicy(ocr.AIOCRPolicy{
				Enabled:  cfg.OCR.Enabled,
				Provider: firstNonEmpty(cfg.OCR.Provider, "openai-compatible"),
				BaseURL:  cfg.OCR.BaseURL,
				Model:    cfg.OCR.Model,
			})
		}
	})
	imageIndexService := imageindex.NewService(captureService, clipboardService, ocrService)
	searchService := search.NewService(fileSearchService, appService, launcherService, captureService, imageIndexService, workflowService, pluginService)
	initialHotkeys := settingsService.GetSettings().Hotkeys
	shellManager := shell.NewManager(
		initialHotkeys.ToggleWindow,
		initialHotkeys.Screenshot,
		initialHotkeys.PinClipboard,
		toolWindowService.OpenFromShell,
		func() bool {
			result := captureOverlayService.Open()
			if !result.OK {
				log.Printf("open screenshot overlay: %s", result.Message)
			}
			return result.OK
		},
		func() bool {
			result := pinnedImageService.OpenCurrentClipboard()
			if !result.OK {
				log.Printf("pin clipboard: %s", result.Message)
			}
			return result.OK
		},
	)
	platformService := platform.NewService(
		platform.WithShellStatus(func() platform.ShellStatus {
			return platformShellStatus(shellManager.Status())
		}),
		platform.WithHotkeyRetry(func() platform.ShellStatus {
			return platformShellStatus(shellManager.RetryHotkeyRegistration())
		}),
		platform.WithSearchPerformance(func() platform.SearchPerformanceStatus {
			status := searchService.PerformanceStatus()
			return platform.SearchPerformanceStatus{
				SampleCount:     status.SampleCount,
				TargetP95Ms:     status.TargetP95Ms,
				LastQuery:       status.LastQuery,
				LastElapsedMs:   status.LastElapsedMs,
				LastResultCount: status.LastResultCount,
				AverageMs:       status.AverageMs,
				P95Ms:           status.P95Ms,
				MaxMs:           status.MaxMs,
				WithinTarget:    status.WithinTarget,
				LastUpdatedAt:   status.LastUpdatedAt,
			}
		}),
		platform.WithFileSearchStatus(func() platform.FileSearchStatus {
			status := fileSearchService.Status()
			return platform.FileSearchStatus{
				DLLPath:         status.DLLPath,
				DLLFound:        status.DLLFound,
				Ready:           status.Ready,
				Provider:        status.Provider,
				Indexing:        status.Indexing,
				IndexedCount:    status.IndexedCount,
				VolumeCount:     status.VolumeCount,
				RequiresAdmin:   status.RequiresAdmin,
				Elevated:        status.Elevated,
				IndexStartedAt:  status.IndexStartedAt,
				IndexFinishedAt: status.IndexFinishedAt,
				LastError:       status.LastError,
				LastQuery:       status.LastQuery,
				LastElapsedMs:   status.LastElapsedMs,
				LastResultCount: status.LastResultCount,
				LastUpdatedAt:   status.LastUpdatedAt,
				CoverageHint:    status.CoverageHint,
				PolicyErrors:    status.PolicyErrors,
			}
		}),
		platform.WithLogStatus(func() platform.LogStatus {
			return appLogStatus(logService.Status())
		}),
		platform.WithApplicationQuit(func() {
			shellManager.Quit()
		}),
	)

	maintenanceCtx, stopMaintenance := context.WithCancel(context.Background())

	handleLaunchArgs := func(args []string, cwd string) {
		if batchID, hasShare := extractShareInboxArg(args); hasShare {
			workDocsService.NotifyShareInboxArrived(batchID)
			_ = toolWindowService.Open("work-docs")
		}
		if view := extractLaunchViewArg(args); view != "" {
			_ = toolWindowService.Open(view)
		}
		files := notepad.ExtractOpenFileArgs(args, cwd)
		if len(files) == 0 {
			return
		}
		opened := 0
		for _, p := range files {
			if _, err := notepadService.OpenFile(p); err != nil {
				log.Printf("open notepad file %s: %v", p, err)
				continue
			}
			opened++
		}
		if opened > 0 {
			_ = toolWindowService.Open("notepad")
		}
	}
	shellManager.SetSecondInstanceHandler(handleLaunchArgs)

	mygo.App.SetName("Fancun")
	mygo.App.SetVersion(appVersion)
	mygo.App.SetLocale("zh-Hans")
	if !shellManager.ConfigureSingleInstance() {
		log.Println("Fancun single-instance lock already held; exiting")
		return
	}
	// Stay resident in the system tray when all windows are closed or hidden.
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnBeforeQuit(func(_ *mygo.QuitEvent) {
		toolWindowService.PrepareQuit()
	})
	mygo.App.OnQuit(func() {
		log.Println("Fancun shutting down")
		stopMaintenance()
		if result := airplayService.Stop(); !result.OK {
			log.Printf("stop airplay: %s", result.Message)
		}
		if err := shellManager.Stop(); err != nil {
			log.Printf("stop shell: %v", err)
		}
		toolWindowService.Stop()
		pinnedImageService.Stop()
		if nativeCaptureManager != nil {
			if err := nativeCaptureManager.Stop(); err != nil {
				log.Printf("stop native capture host: %v", err)
			}
		}
		fileSearchService.Close()
		clipboardService.StopWatcher()
		captureService.Flush()
		notepadService.Close()
		workDocsService.Close()
		appdb.CloseAll()
		if err := logService.Stop(); err != nil {
			log.Printf("stop app log: %v", err)
		}
	})

	appUpdateService, err := appupdate.Configure(appVersion, func() error {
		checkpoint := releaseService.CreateRollbackCheckpoint(release.BackupRequest{Reason: "pre_app_update:" + appVersion})
		if !checkpoint.OK {
			return fmt.Errorf("%s", checkpoint.Message)
		}
		return nil
	})
	if err != nil {
		log.Printf("configure updater: %v", err)
	}

	readClipboardText := func() string {
		if !mygo.App.IsReady() {
			return ""
		}
		return mygo.Clipboard.ReadText()
	}
	writeClipboardText := func(text string) bool {
		if !mygo.App.IsReady() {
			return false
		}
		mygo.Clipboard.WriteText(text)
		return true
	}

	capturehistory.RegisterDeleteHandler(captureService, func(ids []string) {
		for _, id := range ids {
			imageIndexService.RemoveBySource(imageindex.SourceCaptureHistory, id)
		}
	})
	clipboardhistory.RegisterDeleteHandler(clipboardService, func(ids []string) {
		for _, id := range ids {
			imageIndexService.RemoveBySource(imageindex.SourceClipboardHistory, id)
		}
	})
	pinnedImageService.SetWindowOpener(func(pin pinnedimage.PinnedImage) error {
		pinnedui.OpenWindow(pinnedui.Deps{
			Pinned:   pinnedImageService,
			OCR:      ocrService,
			CopyText: writeClipboardText,
		}, pin)
		return nil
	})

	launcherController := mygolauncher.NewController(mygolauncher.Deps{
		Search:     searchService,
		FileSearch: fileSearchService,
		ActionDeps: mygolauncher.ActionDeps{
			Platform:       platformService,
			Capture:        captureService,
			Clipboard:      clipboardService,
			Pinned:         pinnedImageService,
			QRScan:         qrScanService,
			ImageIndex:     imageIndexService,
			Workflow:       workflowService,
			CaptureOverlay: captureOverlayService,
			OpenToolView: func(view string) bool {
				return toolWindowService.Open(view).OK
			},
			RecordResultUse: func(resultID string) {
				_, _ = searchService.RecordUse(resultID)
			},
			SetResultFavorite: func(resultID string, favorite bool) bool {
				_, err := searchService.SetFavorite(resultID, favorite)
				return err == nil
			},
			ReadClipboardText:  readClipboardText,
			WriteClipboardText: writeClipboardText,
		},
		ToggleHotkey: func() string {
			return settingsService.GetSettings().Hotkeys.ToggleWindow
		},
		OnRequestHide: func() {
			toolWindowService.HideLauncher(true)
		},
		OnDidResize: func() {
			toolWindowService.NoteLauncherResize()
		},
		PlaceWindow: func(win *mygo.Window, expanded bool) {
			w, h := launcherwindow.Size(expanded)
			win.SetSize(w, h)
			launcherwindow.ApplyPlacement(win, mygo.Screen.PrimaryDisplay())
		},
	})
	toolWindowService.SetLauncherHost(toolwindows.LauncherHost{
		CreateWindow: launcherController.CreateWindow,
		OnShow:       launcherController.OnShow,
		OnHide:       launcherController.OnHide,
	})
	toolWindowService.SetToolWindowContentFactory(func(view string) (mygo.Content, func(*mygo.Window), func(), func(), bool) {
		switch view {
		case "network-monitor":
			content, bind, refresh, cleanup := netmon.NewView(netmon.Deps{
				Monitor:    networkMonitorService,
				FileSearch: fileSearchService,
				OpenMini:   func() bool { return toolWindowService.Open("network-mini").OK },
				CloseMini:  func() bool { return toolWindowService.CloseNetworkMini().OK },
				MiniVisible: func() bool {
					return toolWindowService.NetworkMiniStatus().Visible
				},
			})
			return content, bind, refresh, cleanup, true
		case "network-mini":
			content, bind, refresh, cleanup := netmon.NewMiniView(netmon.Deps{
				Monitor:    networkMonitorService,
				FileSearch: fileSearchService,
			})
			return content, bind, refresh, cleanup, true
		case "airplay":
			content, bind, refresh, cleanup := airplayui.NewView(airplayui.Deps{
				AirPlay:  airplayService,
				CopyText: writeClipboardText,
			})
			return content, bind, refresh, cleanup, true
		case "json-compare":
			content, bind, refresh, cleanup := jsoncmp.NewView(jsoncmp.Deps{
				Compare:  jsonCompareService,
				CopyText: writeClipboardText,
			})
			return content, bind, refresh, cleanup, true
		case "capture":
			content, bind, refresh, cleanup := captureui.NewView(captureui.Deps{
				Capture:            captureService,
				Pinned:             pinnedImageService,
				OCR:                ocrService,
				QRScan:             qrScanService,
				ImageIndex:         imageIndexService,
				OpenCaptureOverlay: func() bool { return captureOverlayService.Open().OK },
				CopyText:           writeClipboardText,
				OpenPath: func(path string) {
					_ = platformService.ExecuteAction(contracts.PreviewAction{
						ID:      "open",
						Kind:    contracts.ActionOpen,
						Payload: map[string]interface{}{"path": path},
					})
				},
			})
			return content, bind, refresh, cleanup, true
		case "clipboard":
			content, bind, refresh, cleanup := clipboardui.NewView(clipboardui.Deps{
				Clipboard: clipboardService,
				Pinned:    pinnedImageService,
				OCR:       ocrService,
				CopyText:  writeClipboardText,
			})
			return content, bind, refresh, cleanup, true
		case "hosts":
			content, bind, refresh, cleanup := hostsui.NewView(hostsui.Deps{
				Hosts:    hostsService,
				CopyText: writeClipboardText,
			})
			return content, bind, refresh, cleanup, true
		case "workflow":
			content, bind, refresh, cleanup := workflowui.NewView(workflowui.Deps{
				Workflows:     workflowService,
				ReadClipboard: readClipboardText,
				CopyText:      writeClipboardText,
			})
			return content, bind, refresh, cleanup, true
		case "settings":
			content, bind, refresh, cleanup := settingsui.NewView(settingsui.Deps{
				Settings:    settingsService,
				Secrets:     secretsService,
				Plugins:     pluginService,
				FileSearch:  fileSearchService,
				ToolWindows: toolWindowService,
				Platform:    platformService,
				Release:     releaseService,
				AppUpdate:   appUpdateService,
				OCR:         ocrService,
				CopyText:    writeClipboardText,
			})
			return content, bind, refresh, cleanup, true
		case "api-testing":
			content, bind, refresh, cleanup := apitestingui.NewView(apitestingui.Deps{
				API:      apiTestingService,
				CopyText: writeClipboardText,
			})
			return content, bind, refresh, cleanup, true
		case "notepad":
			content, bind, refresh, cleanup := notepadui.NewView(notepadui.Deps{
				Notepad:  notepadService,
				CopyText: writeClipboardText,
			})
			return content, bind, refresh, cleanup, true
		case "disk-radar":
			content, bind, refresh, cleanup := diskradarui.NewView(diskradarui.Deps{
				Service: diskRadarService,
				CopyText: func(text string) error {
					if !writeClipboardText(text) {
						return fmt.Errorf("写入剪贴板失败")
					}
					return nil
				},
				OpenFolder: platform.RevealInExplorer,
			})
			return content, bind, refresh, cleanup, true
		case "image-viewer":
			content, bind, refresh, cleanup := imageviewerui.NewView(imageviewerui.Deps{})
			return content, bind, refresh, cleanup, true
		case "work-docs":
			var mainQDWin *mygo.Window
			var mainQDMu sync.Mutex
			content, bind, refresh, cleanup := workdocsui.NewView(workdocsui.Deps{
				Service:       workDocsService,
				CopyText:      writeClipboardText,
				ReadClipboard: readClipboardText,
				TriggerScreenshot: func() {
					go func() {
						res := captureOverlayService.Open()
						if !res.OK {
							log.Printf("workdocs trigger screenshot: %s", res.Message)
						}
					}()
				},
				QueryHotkeyStatuses: safeHotkeyMgr.Statuses,
				ToggleQuickDrop: func(show bool) {
					mainQDMu.Lock()
					existing := mainQDWin
					mainQDMu.Unlock()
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
						Service: workDocsService,
						TriggerScreenshot: func() {
							go func() { _ = captureOverlayService.Open() }()
						},
						RevealInExplorer: platform.RevealInExplorer,
						OnClose: func() {
							mainQDMu.Lock()
							mainQDWin = nil
							mainQDMu.Unlock()
						},
					})
					mainQDMu.Lock()
					mainQDWin = w
					mainQDMu.Unlock()
				},
				OpenInNotepad: func(path string) {
					if _, err := notepadService.OpenFile(path); err != nil {
						log.Printf("workdocs open in notepad %s: %v", path, err)
						return
					}
					_ = toolWindowService.Open("notepad")
				},
				OpenInImageViewer: func(path string) {
					if launchStandaloneImageViewerWithPath(path) {
						return
					}
					_ = platformService.ExecuteAction(contracts.PreviewAction{
						ID:      "open",
						Kind:    contracts.ActionOpen,
						Payload: map[string]interface{}{"path": path},
					})
				},
				OpenWithSystem: func(path string) {
					_ = platformService.ExecuteAction(contracts.PreviewAction{
						ID:      "open",
						Kind:    contracts.ActionOpen,
						Payload: map[string]interface{}{"path": path},
					})
				},
				RevealInExplorer: platform.RevealInExplorer,
			})
			return content, bind, refresh, cleanup, true
		default:
			return nil, nil, nil, nil, false
		}
	})

	settings.RegisterChangeHandler(settingsService, func(next settings.AppSettings) {
		mygoui.SetThemeMode(next.General.Theme)
		shellManager.ApplyHotkeys(next.Hotkeys.ToggleWindow, next.Hotkeys.Screenshot, next.Hotkeys.PinClipboard)
		if err := shellManager.ApplyAutostart(next.General.RunOnStartup); err != nil {
			log.Printf("apply autostart: %v", err)
		}
		applyCaptureOverlayRuntime(captureOverlayService, next.Screenshot)
		applyOCRAIRuntime(ocrService, next.AI)
		applyRetentionPolicies(captureService, clipboardService, imageIndexService, next.History)
		clipboardService.ApplyWatcherSettings(next.History.PrivacyMode, next.History.ClipboardEnabled)
		pluginService.ApplyEnabled(next.Plugins.Enabled)
		applyFileSearchRuntime(fileSearchService, next.Search)
	})
	initialSettings := settingsService.GetSettings()
	applyFileSearchRuntime(fileSearchService, initialSettings.Search)
	applyCaptureOverlayRuntime(captureOverlayService, initialSettings.Screenshot)
	applyOCRAIRuntime(ocrService, initialSettings.AI)

	mygo.App.WhenReady(func() {
		mygoui.SetThemeMode(initialSettings.General.Theme)
		captureOverlayService.Attach()
		pinnedImageService.Attach()
		toolWindowService.Attach()
		shellManager.Attach(trayIcon)
		handleLaunchArgs(os.Args[1:], "")
		go func() {
			if st := notepad.QueryShellIntegration(); st.Supported && (st.ContextMenuRegistered || st.DefaultAppRegistered) {
				_ = notepad.RegisterShellIntegration("", "", st.ContextMenuRegistered, st.DefaultAppRegistered)
			}
			if st := imageviewer.QueryShellIntegration(); st.Supported && (st.ContextMenuRegistered || st.DefaultAppRegistered) {
				_ = imageviewer.RegisterShellIntegration("", "", st.ContextMenuRegistered, st.DefaultAppRegistered)
			}
		}()
		if err := shellManager.ApplyAutostart(initialSettings.General.RunOnStartup); err != nil {
			log.Printf("apply autostart: %v", err)
		}
		if nativeCaptureManager != nil {
			go func() {
				if err := nativeCaptureManager.Start(); err != nil {
					log.Printf("start native capture host: %v", err)
				}
			}()
		}
		go func() {
			if workDocsService.MCPConfig().Enabled {
				if err := workDocsService.StartMCP(); err != nil {
					log.Printf("start workdocs mcp: %v", err)
				}
			}
		}()
		deferStartupMaintenance(func() {
			latest := settingsService.GetSettings()
			applyOCRAIRuntime(ocrService, latest.AI)
			clipboardService.ApplyWatcherSettings(latest.History.PrivacyMode, latest.History.ClipboardEnabled)
			// Run user-visible readiness tasks concurrently ahead of retention & thumbnail backfill.
			go appService.Shortcuts()
			go toolwindows.WarmLauncher(toolWindowService)
			go fileSearchService.StartIndexing()
			go workDocsService.IndexAllAsync()
			go appService.Warmup()

			applyRetentionPolicies(captureService, clipboardService, imageIndexService, latest.History)
			capturehistory.BackfillThumbnails(captureService)
			clipboardhistory.BackfillThumbnails(clipboardService)
			captureService.PruneOrphanFiles(10 * time.Minute)
			clipboardService.PruneOrphanFiles(10 * time.Minute)
			searchService.PruneUsage(2000, 180*24*time.Hour)
			if err := appdb.Maintain(settingsService.ConfigPath()); err != nil {
				log.Printf("sqlite startup maintain: %v", err)
			}
			startPeriodicMaintenance(maintenanceCtx, 6*time.Hour, func() {
				current := settingsService.GetSettings()
				applyRetentionPolicies(captureService, clipboardService, imageIndexService, current.History)
				captureService.PruneOrphanFiles(10 * time.Minute)
				clipboardService.PruneOrphanFiles(10 * time.Minute)
				searchService.PruneUsage(2000, 180*24*time.Hour)
				if err := appdb.Maintain(settingsService.ConfigPath()); err != nil {
					log.Printf("sqlite periodic maintain: %v", err)
				}
			})
		})
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func platformShellStatus(status shell.Status) platform.ShellStatus {
	return platform.ShellStatus{
		SingleInstanceConfigured:     status.SingleInstanceConfigured,
		TrayConfigured:               status.TrayConfigured,
		GlobalHotkeyRegistered:       status.GlobalHotkeyRegistered,
		GlobalHotkey:                 status.GlobalHotkey,
		ScreenshotHotkeyRegistered:   status.ScreenshotHotkeyRegistered,
		ScreenshotHotkey:             status.ScreenshotHotkey,
		PinClipboardHotkeyRegistered: status.PinClipboardHotkeyRegistered,
		PinClipboardHotkey:           status.PinClipboardHotkey,
		AutostartSupported:           status.AutostartSupported,
		AutostartEnabled:             status.AutostartEnabled,
		AutostartPath:                status.AutostartPath,
		AutostartIdentifier:          status.AutostartIdentifier,
		AutostartValueName:           status.AutostartValueName,
		AutostartCommand:             status.AutostartCommand,
		AutostartCommandValid:        status.AutostartCommandValid,
		AutostartHiddenArgPresent:    status.AutostartHiddenArgPresent,
		AutostartNotes:               status.AutostartNotes,
		LastError:                    status.LastError,
	}
}

func appLogStatus(status applog.Status) platform.LogStatus {
	return platform.LogStatus{
		Path:            status.Path,
		Directory:       status.Directory,
		DirectoryExists: status.DirectoryExists,
		Exists:          status.Exists,
		Bytes:           status.Bytes,
		LastModifiedAt:  status.LastModifiedAt,
		LastError:       status.LastError,
	}
}

func deferStartupMaintenance(fn func()) {
	go func() {
		time.Sleep(1500 * time.Millisecond)
		fn()
	}()
}

func startPeriodicMaintenance(ctx context.Context, interval time.Duration, fn func()) {
	if interval <= 0 || fn == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				fn()
			}
		}
	}()
}

func applyRetentionPolicies(
	captureService *capturehistory.Service,
	clipboardService *clipboardhistory.Service,
	imageIndexService *imageindex.Service,
	config settings.HistorySettings,
) {
	captureService.ApplyRetentionPolicy(config.RetentionDays, config.KeepFavoritesForever)
	captureService.ApplyStoragePolicy(config.MaxStorageMB, config.KeepFavoritesForever)
	clipboardService.ApplyRetentionPolicy(config.RetentionDays, config.KeepFavoritesForever)
	imageIndexService.ApplyRetentionPolicy(config.RetentionDays)
}

func applyFileSearchRuntime(service *filesearch.Service, config settings.SearchSettings) {
	service.ApplyPolicy(fileSearchPolicyFromSettings(config))
}

func fileSearchPolicyProvider(args []string) filesearch.PolicyProvider {
	configPath := fileSearchSettingsConfigPath(args)
	dbPath := appdb.DatabasePathForPath(configPath)
	if dbPath == "" {
		dbPath = appdb.DatabasePathForPath(settings.DefaultConfigPath())
	}
	type fileStamp struct {
		exists  bool
		modNano int64
		size    int64
	}
	readStamp := func(path string) fileStamp {
		if path == "" {
			return fileStamp{}
		}
		info, err := os.Stat(path)
		if err != nil {
			return fileStamp{}
		}
		return fileStamp{exists: true, modNano: info.ModTime().UnixNano(), size: info.Size()}
	}
	var lastDB, lastWAL fileStamp
	var cached filesearch.FileSearchPolicy
	hasCached := false
	return func() filesearch.FileSearchPolicy {
		curDB := readStamp(dbPath)
		curWAL := readStamp(dbPath + "-wal")
		if hasCached && curDB == lastDB && curWAL == lastWAL {
			return cached
		}
		cached = fileSearchPolicyFromSettings(settings.LoadSearchSettingsReadOnly(configPath))
		lastDB = curDB
		lastWAL = curWAL
		hasCached = true
		return cached
	}
}

func fileSearchSettingsConfigPath(args []string) string {
	configPath := ""
	for index := 0; index < len(args); index++ {
		arg := strings.TrimSpace(args[index])
		if strings.EqualFold(arg, "--settings-config") || strings.EqualFold(arg, "-settings-config") {
			if index+1 < len(args) {
				configPath = args[index+1]
			}
			break
		}
		if strings.HasPrefix(strings.ToLower(arg), "--settings-config=") {
			configPath = strings.TrimSpace(arg[len("--settings-config="):])
			break
		}
	}
	configPath = strings.TrimSpace(configPath)
	if strings.EqualFold(filepath.Base(configPath), "fancun.sqlite") {
		return filepath.Join(filepath.Dir(configPath), "config.json")
	}
	return configPath
}

func fileSearchPolicyFromSettings(config settings.SearchSettings) filesearch.FileSearchPolicy {
	return filesearch.FileSearchPolicy{
		ExcludeFolders:    config.FileExcludeFolders,
		ExcludePatterns:   config.FileExcludePatterns,
		IncludeExtensions: config.FileIncludeExtensions,
		ExcludeExtensions: config.FileExcludeExtensions,
	}
}

func applyCaptureOverlayRuntime(service *captureoverlay.Service, config settings.ScreenshotSettings) {
	service.ApplyScreenshotPolicy(captureoverlay.ScreenshotPolicy{
		AutoCopy:         config.AutoCopy,
		AutoPin:          config.AutoPin,
		AutoSave:         config.AutoSave,
		SaveDir:          config.SaveDir,
		FilenameTemplate: config.FilenameTemplate,
		Quality:          config.Quality,
		AutoRedact:       config.AutoRedact,
		RedactPhones:     config.RedactPhones,
		RedactKeywords:   config.RedactKeywords,
	})
}

func applyOCRAIRuntime(service *ocr.Service, config settings.AISettings) {
	provider := firstNonEmpty(config.OCRProvider, "openai-compatible")
	service.ApplyAIOCRPolicy(ocr.AIOCRPolicy{
		Enabled:  config.OCRModelEnabled,
		Provider: provider,
		BaseURL:  ocrAIBaseURL(provider, config),
		Model:    firstNonEmpty(config.OCRModel, os.Getenv("FANCUN_OCR_MODEL")),
	})
}

func ocrAIBaseURL(provider string, config settings.AISettings) string {
	if isOllamaOCRProvider(provider) {
		return firstNonEmpty(config.OCRBaseURL, os.Getenv("FANCUN_OCR_BASE_URL"))
	}
	return firstNonEmpty(config.OCRBaseURL, os.Getenv("FANCUN_OCR_BASE_URL"), os.Getenv("OPENAI__BASE_URL"))
}

func isOllamaOCRProvider(provider string) bool {
	switch strings.TrimSpace(strings.ToLower(provider)) {
	case "ollama", "ollama-generate", "ollama_generate":
		return true
	default:
		return false
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func extractLaunchViewArg(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		lower := strings.ToLower(arg)
		if lower == "--view" || lower == "-view" {
			if i+1 < len(args) {
				return strings.TrimSpace(args[i+1])
			}
			return ""
		}
		if strings.HasPrefix(lower, "--view=") {
			return strings.TrimSpace(arg[len("--view="):])
		}
		if strings.HasPrefix(lower, "-view=") {
			return strings.TrimSpace(arg[len("-view="):])
		}
	}
	return ""
}

func extractShareInboxArg(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		lower := strings.ToLower(arg)
		if lower == "--share-inbox" || lower == "-share-inbox" {
			if i+1 < len(args) && !strings.HasPrefix(strings.TrimSpace(args[i+1]), "-") {
				return strings.TrimSpace(args[i+1]), true
			}
			return "", true
		}
		if strings.HasPrefix(lower, "--share-inbox=") {
			return strings.TrimSpace(arg[len("--share-inbox="):]), true
		}
		if strings.HasPrefix(lower, "-share-inbox=") {
			return strings.TrimSpace(arg[len("-share-inbox="):]), true
		}
	}
	return "", false
}

type workDocsOCRAdapter struct {
	ocr *ocr.Service
}

func (a workDocsOCRAdapter) RecognizeImagePath(path string) workdocs.OCRTextResult {
	if a.ocr == nil {
		return workdocs.OCRTextResult{OK: false, Error: "OCR 服务未初始化"}
	}
	res := a.ocr.RecognizeImagePath(path)
	return workdocs.OCRTextResult{
		OK:    res.OK,
		Text:  res.Text,
		Error: res.Error,
	}
}

func launchStandaloneImageViewerWithPath(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return false
	}
	viewerPath := filepath.Join(filepath.Dir(exe), "fancun-viewer.exe")
	info, err := os.Stat(viewerPath)
	if err != nil || info.IsDir() {
		return false
	}
	cmd := exec.Command(viewerPath, path)
	return cmd.Start() == nil
}
