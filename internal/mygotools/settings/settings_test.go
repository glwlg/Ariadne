package settingsui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fancun/internal/appupdate"
	"fancun/internal/filesearch"
	"fancun/internal/launchers"
	"fancun/internal/mygoui"
	"fancun/internal/ocr"
	"fancun/internal/platform"
	"fancun/internal/plugins"
	"fancun/internal/release"
	"fancun/internal/secrets"
	"fancun/internal/settings"
	"fancun/internal/toolwindows"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type memorySecretStore struct {
	data map[string]string
}

func (m *memorySecretStore) Available() bool { return true }
func (m *memorySecretStore) Backend() string { return "test-memory" }
func (m *memorySecretStore) Read(target string) (string, bool, error) {
	v, ok := m.data[target]
	return v, ok, nil
}
func (m *memorySecretStore) Write(target, secret string) error {
	m.data[target] = secret
	return nil
}
func (m *memorySecretStore) Delete(target string) error {
	delete(m.data, target)
	return nil
}

type fakeUpdateClient struct {
	version string
	state   appupdate.State
}

func (f *fakeUpdateClient) Check(context.Context) (*appupdate.Release, error) {
	f.state = appupdate.StateUpToDate
	return nil, nil
}
func (f *fakeUpdateClient) DownloadAndInstall(context.Context) error { return nil }
func (f *fakeUpdateClient) DownloadedPath() string                   { return "" }
func (f *fakeUpdateClient) State() appupdate.State                   { return f.state }
func (f *fakeUpdateClient) CurrentVersion() string                   { return f.version }

func newTestDeps(t *testing.T) Deps {
	t.Helper()
	tmp := t.TempDir()
	cfgSvc := settings.NewServiceWithPath(filepath.Join(tmp, "config.json"))
	plugSvc := plugins.NewService()
	secSvc := secrets.NewServiceWithStore(&memorySecretStore{data: map[string]string{}})
	fsSvc := filesearch.NewServiceWithIndex(nil)
	t.Cleanup(fsSvc.Close)
	twSvc := toolwindows.NewServiceWithOptions(filepath.Join(tmp, "network_mini.json"), nil)
	t.Cleanup(twSvc.Stop)
	platSvc := platform.NewService(
		platform.WithShellStatus(func() platform.ShellStatus {
			return platform.ShellStatus{
				GlobalHotkeyRegistered:       true,
				GlobalHotkey:                 "alt+q",
				ScreenshotHotkeyRegistered:   true,
				ScreenshotHotkey:             "alt+a",
				PinClipboardHotkeyRegistered: true,
				PinClipboardHotkey:           "alt+v",
				AutostartSupported:           true,
			}
		}),
	)
	relSvc := release.NewServiceWithRoots(
		[]release.DataRootStatus{{Kind: "roaming", ArchiveName: "roaming", Path: tmp}},
		filepath.Join(tmp, "backups"),
	)
	ocrSvc := ocr.NewService(nil, nil)

	return Deps{
		Settings:    cfgSvc,
		Secrets:     secSvc,
		Plugins:     plugSvc,
		FileSearch:  fsSvc,
		ToolWindows: twSvc,
		Platform:    platSvc,
		Release:     relSvc,
		OCR:         ocrSvc,
		CopyText:    func(string) bool { return true },
	}
}

func TestNewViewAPIContract(t *testing.T) {
	ui.TakeTurn(t)
	deps := newTestDeps(t)
	content, bindWindow, refresh, cleanup := NewView(deps)
	if content == nil {
		t.Fatalf("expected non-nil mygo.Content")
	}
	if bindWindow == nil {
		t.Fatalf("expected non-nil bindWindow callback")
	}
	if refresh == nil {
		t.Fatalf("expected non-nil refresh callback")
	}
	if cleanup == nil {
		t.Fatalf("expected non-nil cleanup callback")
	}
	bindWindow(nil)
	refresh()
	cleanup()
}

func TestAllSectionsRender980x680WithoutOverflow(t *testing.T) {
	ui.TakeTurn(t)
	defer mygoui.SetThemeMode("light")

	deps := newTestDeps(t)
	deps.Launchers = launchers.NewServiceWithPath(filepath.Join(t.TempDir(), "launchers.json"))
	ctrl := newController(deps)
	t.Cleanup(ctrl.cleanup)
	ctrl.Refresh()
	ctrl.waitAsyncStatus()

	const (
		viewW = 980
		viewH = 680
	)
	tt := ui.NewTester(ctrl.render, viewW, viewH)
	t.Cleanup(tt.Close)
	tt.Frame()

	if !tt.HasText("设置中心") || !tt.HasText("刷新全部状态") {
		t.Fatalf("expected sidebar title and refresh button, got texts: %q", tt.Texts())
	}

	sectionExpectations := map[sectionID]string{
		sectionGeneral:     "启动与外观",
		sectionHotkeys:     "全局快捷键设置",
		sectionPlugins:     "内置插件管理",
		sectionLaunchers:   "新增 / 编辑启动项",
		sectionCaptureNet:  "截图行为与保存",
		sectionOCR:         "OCR 模型配置",
		sectionSearch:      "本机文件索引状态",
		sectionStorage:     "历史记录与隐私策略",
		sectionDiagnostics: "运行环境与性能指标",
	}

	for _, meta := range ctrl.sections() {
		if err := tt.Click(meta.label); err != nil {
			t.Fatalf("clicking nav tab %q failed: %v", meta.label, err)
		}
		tt.Frame()

		if got := ctrl.currentSection(); got != meta.id {
			t.Fatalf("expected active section %q after click, got %q", meta.id, got)
		}
		if !tt.HasText(meta.subtitle) {
			t.Fatalf("section %q missing subtitle %q in texts %q", meta.id, meta.subtitle, tt.Texts())
		}
		if wantCard := sectionExpectations[meta.id]; !tt.HasText(wantCard) {
			t.Fatalf("section %q missing expected card title %q", meta.id, wantCard)
		}

		// Verify zero horizontal scroll overflow in right ScrollView.
		if ctrl.scrollState.MaxX() > 0.5 {
			t.Fatalf("section %q has horizontal scroll overflow: MaxX=%.2f", meta.id, ctrl.scrollState.MaxX())
		}

		// Verify all accessible controls stay within 980px viewport width.
		for _, info := range tt.AccessAll() {
			if info.Offscreen || info.Bounds.W <= 0 || info.Bounds.H <= 0 {
				continue
			}
			if info.Bounds.X+info.Bounds.W > float32(viewW)+1.0 {
				t.Fatalf("section %q overflows viewport horizontally: role=%v name=%q bounds=%+v",
					meta.id, info.Role, info.Name, info.Bounds)
			}
		}

		// Verify rendered texts fit within 980px viewport width.
		for _, txt := range tt.Texts() {
			if r, ok := tt.Find(txt); ok && r.W > 0 {
				if r.X+r.W > float32(viewW)+1.0 {
					t.Fatalf("section %q text overflows horizontally: text=%q bounds=%+v", meta.id, txt, r)
				}
			}
		}
	}

	// Verify floating toast does not shift header or content position.
	ctrl.selectSection(sectionGeneral)
	tt.Frame()
	beforeHeader, ok := tt.Find("启动与外观")
	if !ok {
		t.Fatalf("expected to find card title before toast")
	}
	ctrl.toastSuccess("设置已保存")
	tt.Frame()
	if !tt.HasText("设置已保存") {
		t.Fatalf("expected floating toast text to render, got %q", tt.Texts())
	}
	afterHeader, ok := tt.Find("启动与外观")
	if !ok {
		t.Fatalf("expected to find card title after toast")
	}
	if beforeHeader != afterHeader {
		t.Fatalf("floating toast shifted content layout: before=%+v after=%+v", beforeHeader, afterHeader)
	}

	// Verify dark, system & light appearance modes persist and render cleanly.
	for _, mode := range []string{"dark", "system", "light"} {
		ctrl.handleAppearanceModeChanged(mode)
		tt.Frame()
		if got := deps.Settings.GetSettings().General.Theme; got != mode {
			t.Fatalf("expected appearance mode %q persisted in settings, got %q", mode, got)
		}
		if !tt.HasText("设置中心") {
			t.Fatalf("expected clean render after switching appearance mode to %q", mode)
		}
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads in settings view: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects in settings view: %v", se)
	}
	if sw := tt.StoreWrites(); len(sw) > 0 {
		t.Fatalf("unexpected store writes during settings render/effects: %v", sw)
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	ui.TakeTurn(t)
	defer mygoui.SetThemeMode("light")

	deps := newTestDeps(t)
	ctrl := newController(deps)
	t.Cleanup(ctrl.cleanup)
	ctrl.Refresh()
	ctrl.waitAsyncStatus()

	// 1. General toggle, theme style, dark/system persistence & language
	if _, ok := ctrl.mutateSettings(func(s *settings.AppSettings) {
		s.General.RunOnStartup = true
	}); !ok {
		t.Fatalf("mutateSettings failed for RunOnStartup")
	}
	if !deps.Settings.GetSettings().General.RunOnStartup {
		t.Fatalf("expected RunOnStartup=true persisted")
	}
	ctrl.handleAppearanceModeChanged("dark")
	if deps.Settings.GetSettings().General.Theme != "dark" {
		t.Fatalf("expected dark theme persisted, got %q", deps.Settings.GetSettings().General.Theme)
	}
	ctrl.syncFromSettings()
	if ctrl.appearanceMode != "dark" {
		t.Fatalf("expected dark appearanceMode restored on reload, got %q", ctrl.appearanceMode)
	}
	ctrl.handleThemeStyleChanged("light-graphite")
	if deps.Settings.GetSettings().General.Theme != "light-graphite" {
		t.Fatalf("expected theme light-graphite persisted, got %q", deps.Settings.GetSettings().General.Theme)
	}
	ctrl.handleLanguageChanged("en-US")
	if deps.Settings.GetSettings().General.Language != "en-US" {
		t.Fatalf("expected language en-US persisted, got %q", deps.Settings.GetSettings().General.Language)
	}

	// 2. Hotkeys save + shell.ParseHotkey validation + ShortcutRecorder conversion + retry
	ctrl.hkToggle = "Ctrl+Shift+Space"
	ctrl.hkScreenshot = "Alt+S"
	ctrl.hkPinClip = "Alt+P"
	ctrl.handleSaveHotkeys()
	hk := deps.Settings.GetSettings().Hotkeys
	if hk.ToggleWindow != "ctrl+shift+space" || hk.Screenshot != "alt+s" || hk.PinClipboard != "alt+p" {
		t.Fatalf("unexpected persisted hotkeys: %+v", hk)
	}
	if got := shortcutToSettingString(parseSettingHotkeyToUI("ctrl+shift+space")); got != "ctrl+shift+space" {
		t.Fatalf("expected ShortcutRecorder round-trip ctrl+shift+space, got %q", got)
	}

	// Invalid hotkey rejected by shell.ParseHotkey without clobbering saved values
	ctrl.hkPinClip = "not-a-valid-key"
	ctrl.handleSaveHotkeys()
	if deps.Settings.GetSettings().Hotkeys.PinClipboard != "alt+p" {
		t.Fatalf("invalid hotkey should not overwrite saved hotkey")
	}

	// Duplicate hotkeys must be rejected without clobbering stored values
	ctrl.hkPinClip = "alt+s"
	ctrl.handleSaveHotkeys()
	if deps.Settings.GetSettings().Hotkeys.PinClipboard != "alt+p" {
		t.Fatalf("duplicate hotkey should not overwrite saved hotkey")
	}
	ctrl.handleRetryHotkeys()
	ctrl.waitAsyncStatus()

	// 3. Plugin toggle syncs to Settings.Plugins.Enabled
	ctrl.setPluginEnabled("calculator", "计算器", false)
	if enabled, ok := deps.Settings.GetSettings().Plugins.Enabled["calculator"]; !ok || enabled {
		t.Fatalf("expected calculator plugin disabled in settings")
	}

	// 4. Screenshot + redact settings round-trip & invalid quality guard
	ctrl.shotSaveDir = "/tmp/fancun-shots"
	ctrl.shotTemplate = "shot_{date}"
	ctrl.shotQuality = "999"
	ctrl.handleSaveScreenshotSettings()
	if deps.Settings.GetSettings().Screenshot.SaveDir == "/tmp/fancun-shots" {
		t.Fatalf("invalid screenshot quality should reject save")
	}
	ctrl.shotQuality = "85"
	ctrl.handleSaveScreenshotSettings()
	shot := deps.Settings.GetSettings().Screenshot
	if shot.SaveDir != "/tmp/fancun-shots" || shot.FilenameTemplate != "shot_{date}" || shot.Quality != 85 {
		t.Fatalf("unexpected screenshot settings: %+v", shot)
	}

	// 5. Network mini anchor, screen mode, auto-hide & reset
	ctrl.handleSetNetworkMiniAnchor("bottom-right")
	ctrl.handleSetNetworkMiniScreenMode("primary")
	ctrl.handleSetNetworkMiniAutoHide(false)
	netSt := deps.ToolWindows.NetworkMiniStatus()
	if netSt.Anchor != "bottom-right" || netSt.ScreenMode != "primary" || netSt.AutoHideFullscreen {
		t.Fatalf("unexpected network mini status: %+v", netSt)
	}
	ctrl.handleResetNetworkMini()
	if deps.ToolWindows.NetworkMiniStatus().Anchor != "taskbar-left" {
		t.Fatalf("expected network mini anchor reset to taskbar-left")
	}

	// 6. OCR model & secret save/clear round-trip
	ctrl.ocrRemote = true
	ctrl.ocrProvider = "ollama"
	ctrl.ocrBaseURL = "http://127.0.0.1:11434"
	ctrl.ocrModel = "qwen2.5-vl"
	ctrl.handleSaveOCRSettings()
	ai := deps.Settings.GetSettings().AI
	if !ai.OCRModelEnabled || ai.OCRProvider != "ollama" || ai.OCRBaseURL != "http://127.0.0.1:11434" || ai.OCRModel != "qwen2.5-vl" {
		t.Fatalf("unexpected AI OCR settings: %+v", ai)
	}

	ctrl.ocrSecretInput = "sk-test-123456"
	ctrl.handleSaveOCRSecret()
	ctrl.waitAsyncStatus()
	if ctrl.ocrSecretInput != "" {
		t.Fatalf("expected secret input cleared after save")
	}
	if !deps.Secrets.Status().Records[0].Stored {
		t.Fatalf("expected secret stored in credential backend")
	}
	// Two-step clear
	ctrl.handleClearOCRSecret()
	if !deps.Secrets.Status().Records[0].Stored {
		t.Fatalf("first click should only arm secret clear")
	}
	ctrl.handleClearOCRSecret()
	ctrl.waitAsyncStatus()
	if deps.Secrets.Status().Records[0].Stored {
		t.Fatalf("second click should clear stored secret")
	}

	// 7. Search rules round-trip
	ctrl.searchExFolders = "C:\\Temp\nD:\\Cache"
	ctrl.searchExPatterns = "(?i)\\.bak$"
	ctrl.searchIncExt = ".pdf\n.md"
	ctrl.searchExExt = ".tmp"
	ctrl.handleSaveSearchSettings()
	srch := deps.Settings.GetSettings().Search
	if len(srch.FileExcludeFolders) != 2 || len(srch.FileIncludeExtensions) != 2 || len(srch.FileExcludeExtensions) != 1 {
		t.Fatalf("unexpected search settings: %+v", srch)
	}

	// 8. History retention round-trip (must not clobber earlier settings)
	ctrl.histRetainDays = "0"
	ctrl.handleSaveHistorySettings()
	if deps.Settings.GetSettings().History.RetentionDays == 0 {
		t.Fatalf("invalid retention days should be rejected")
	}
	ctrl.histRetainDays = "90"
	ctrl.histMaxMB = "2048"
	ctrl.handleSaveHistorySettings()
	finalCfg := deps.Settings.GetSettings()
	if finalCfg.History.RetentionDays != 90 || finalCfg.History.MaxStorageMB != 2048 {
		t.Fatalf("unexpected history settings: %+v", finalCfg.History)
	}
	if !finalCfg.General.RunOnStartup || finalCfg.AI.OCRModel != "qwen2.5-vl" {
		t.Fatalf("saving history clobbered unrelated settings: %+v", finalCfg)
	}

	// 9. Two-step reset settings
	ctrl.handleResetSettingsClick()
	if !deps.Settings.GetSettings().General.RunOnStartup {
		t.Fatalf("first reset click should only arm reset")
	}
	ctrl.handleResetSettingsClick()
	ctrl.waitAsyncStatus()
	resetCfg := deps.Settings.GetSettings()
	if resetCfg.General.RunOnStartup || resetCfg.Hotkeys.ToggleWindow != "alt+q" || resetCfg.History.RetentionDays != 30 {
		t.Fatalf("expected defaults after confirmed reset, got %+v", resetCfg)
	}
}

func TestAppUpdateStateUpToDateDisplaysChineseLabel(t *testing.T) {
	deps := newTestDeps(t)
	deps.AppUpdate = appupdate.New("1.2.3", &fakeUpdateClient{
		version: "1.2.3",
		state:   appupdate.StateUpToDate,
	})
	ctrl := newController(deps)
	t.Cleanup(ctrl.cleanup)
	ctrl.refreshAppUpdateStatus()

	st := ctrl.snapshotStatus()
	if st.updateState != "已是最新版本" {
		t.Fatalf("expected appupdate.StateUpToDate to render 已是最新版本, got %q", st.updateState)
	}
}

func TestOCRConnectivityProbeAndSavedCredentialFallback(t *testing.T) {
	t.Setenv("FANCUN_OCR_API_KEY", "")
	t.Setenv("FANCUN_AI_API_KEY", "")
	t.Setenv("OPENAI__API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")

	var lastAuth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastAuth.Store(r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer good-key" && r.Header.Get("Authorization") != "Bearer saved-cred-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":[]}`))
		case "/api/tags":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"models":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	deps := newTestDeps(t)
	ctrl := newController(deps)
	t.Cleanup(ctrl.cleanup)
	ctrl.httpClient = srv.Client()
	ctrl.readSavedOCRKey = func() (string, bool, error) {
		return "saved-cred-key", true, nil
	}

	// Empty base URL rejected synchronously
	ctrl.ocrBaseURL = ""
	ctrl.handleTestOCRConnectivity()
	if st := ctrl.snapshotStatus(); st.ocrTestOK || !strings.Contains(st.ocrTestStatus, "请先填写") {
		t.Fatalf("expected validation error for empty URL, got %+v", st)
	}

	// Empty ocrSecretInput falls back to saved Credential Manager key automatically!
	ctrl.ocrProvider = "openai-compatible"
	ctrl.ocrBaseURL = srv.URL
	ctrl.ocrSecretInput = ""
	ctrl.handleTestOCRConnectivity()
	ctrl.waitAsyncStatus()
	if st := ctrl.snapshotStatus(); !st.ocrTestOK || !strings.Contains(st.ocrTestStatus, "HTTP 200") {
		t.Fatalf("expected fallback saved key probe to succeed, got ok=%v status=%q", st.ocrTestOK, st.ocrTestStatus)
	}
	if gotAuth, _ := lastAuth.Load().(string); gotAuth != "Bearer saved-cred-key" {
		t.Fatalf("expected Authorization header from saved Credential Manager key, got %q", gotAuth)
	}

	// Unauthorized key returns clear error
	probeURL, err := buildOCRProbeURL("openai-compatible", srv.URL)
	if err != nil {
		t.Fatalf("unexpected buildOCRProbeURL error: %v", err)
	}
	ctrl.runOCRConnectivityProbe(probeURL, "bad-key")
	if st := ctrl.snapshotStatus(); st.ocrTestOK || !strings.Contains(st.ocrTestStatus, "401") {
		t.Fatalf("expected 401 auth error, got ok=%v status=%q", st.ocrTestOK, st.ocrTestStatus)
	}

	// Ollama probe URL maps to /api/tags
	ollamaURL, err := buildOCRProbeURL("ollama", srv.URL)
	if err != nil {
		t.Fatalf("unexpected ollama probe URL error: %v", err)
	}
	ctrl.runOCRConnectivityProbe(ollamaURL, "")
	if st := ctrl.snapshotStatus(); !st.ocrTestOK {
		t.Fatalf("expected ollama probe success, got %q", st.ocrTestStatus)
	}
}

func TestQuitApplicationTwoStepArming(t *testing.T) {
	ui.TakeTurn(t)
	quitCount := 0
	deps := newTestDeps(t)
	deps.Platform = platform.NewService(
		platform.WithApplicationQuit(func() {
			quitCount++
		}),
	)
	ctrl := newController(deps)
	t.Cleanup(ctrl.cleanup)
	ctrl.Refresh()
	ctrl.waitAsyncStatus()

	tt := ui.NewTester(ctrl.render, 980, 680)
	t.Cleanup(tt.Close)
	tt.Frame()

	// First click arms quit confirmation without quitting.
	ctrl.handleQuitApplication()
	tt.Frame()
	if quitCount != 0 {
		t.Fatalf("first quit click must only arm confirmation, quitCount=%d", quitCount)
	}
	if !ctrl.snapshotStatus().quitArmed {
		t.Fatal("expected quitArmed=true after first click")
	}

	// Second click executes QuitApplication.
	ctrl.handleQuitApplication()
	tt.Frame()
	if quitCount != 1 {
		t.Fatalf("second quit click should invoke QuitApplication once, got %d", quitCount)
	}
}

func TestScreenshotDirectoryPickerUpdatesSaveDir(t *testing.T) {
	deps := newTestDeps(t)
	ctrl := newController(deps)
	t.Cleanup(ctrl.cleanup)
	ctrl.pickDirectory = func(_ *mygo.Window, _ string) (string, error) {
		return "/tmp/picked-screenshots", nil
	}

	ctrl.handlePickScreenshotDir()
	ctrl.waitAsyncStatus()

	if got := deps.Settings.GetSettings().Screenshot.SaveDir; got != "/tmp/picked-screenshots" {
		t.Fatalf("expected picked directory persisted in settings, got %q", got)
	}
}

func TestCustomLaunchersSectionCRUD(t *testing.T) {
	ui.TakeTurn(t)
	deps := newTestDeps(t)
	deps.Launchers = launchers.NewServiceWithPath(filepath.Join(t.TempDir(), "launchers.json"))
	ctrl := newController(deps)
	t.Cleanup(ctrl.cleanup)
	ctrl.Refresh()
	ctrl.waitAsyncStatus()

	// Add custom launcher
	ctrl.launcherName = "研发门户"
	ctrl.launcherKind = string(launchers.LauncherURL)
	ctrl.launcherTarget = "https://dev.example.local"
	ctrl.launcherKw = "portal, 研发"
	ctrl.handleSaveLauncher()

	list := deps.Launchers.List()
	var added *launchers.Launcher
	for i := range list {
		if list[i].Name == "研发门户" {
			added = &list[i]
			break
		}
	}
	if added == nil || !added.Enabled || added.Kind != launchers.LauncherURL {
		t.Fatalf("expected custom launcher persisted, got %+v", list)
	}

	// Toggle enabled off
	ctrl.handleToggleLauncherEnabled(*added, false)
	for _, it := range deps.Launchers.List() {
		if it.ID == added.ID && it.Enabled {
			t.Fatalf("expected launcher disabled after toggle")
		}
	}

	// Two-step delete
	ctrl.handleDeleteLauncher(*added)
	if len(deps.Launchers.List()) != len(list) {
		t.Fatalf("first delete click should only arm deletion")
	}
	ctrl.handleDeleteLauncher(*added)
	for _, it := range deps.Launchers.List() {
		if it.ID == added.ID {
			t.Fatalf("second delete click should remove launcher %q", added.ID)
		}
	}
}

func TestHeadlessSaveResetRefreshFlows(t *testing.T) {
	ui.TakeTurn(t)
	defer mygoui.SetThemeMode("light")

	deps := newTestDeps(t)
	ctrl := newController(deps)
	t.Cleanup(ctrl.cleanup)
	ctrl.Refresh()
	ctrl.waitAsyncStatus()

	tt := ui.NewTester(ctrl.render, 980, 680)
	t.Cleanup(tt.Close)
	tt.Frame()

	// Toggle "开机自启" switch via accessibility bounds
	swInfo, ok := tt.AccessByRole(ui.RoleSwitch, "开机自启")
	if !ok {
		t.Fatalf("expected RunOnStartup switch in accessibility tree")
	}
	tt.ClickAt(ui.Point{X: swInfo.Bounds.X + swInfo.Bounds.W/2, Y: swInfo.Bounds.Y + swInfo.Bounds.H/2})
	tt.Frame()
	if !deps.Settings.GetSettings().General.RunOnStartup {
		t.Fatalf("clicking RunOnStartup switch should persist true")
	}

	// Switch to 快捷键 tab and click "保存快捷键"
	if err := tt.Click("快捷键"); err != nil {
		t.Fatalf("click 快捷键 failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click("保存快捷键"); err != nil {
		t.Fatalf("click 保存快捷键 failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText("快捷键已保存并应用") {
		t.Fatalf("expected hotkey save toast, got %q", tt.Texts())
	}

	// Return to 通用与更新 and exercise two-step reset button
	if err := tt.Click("通用与更新"); err != nil {
		t.Fatalf("click 通用与更新 failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click("重置全部设置"); err != nil {
		t.Fatalf("first click 重置全部设置 failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText("确认重置全部设置") {
		t.Fatalf("expected armed reset confirmation label, got %q", tt.Texts())
	}
	if err := tt.Click("确认重置全部设置"); err != nil {
		t.Fatalf("second click 确认重置全部设置 failed: %v", err)
	}
	tt.Frame()
	if deps.Settings.GetSettings().General.RunOnStartup {
		t.Fatalf("expected confirmed reset to restore RunOnStartup=false")
	}

	// Click "刷新全部状态" button
	if err := tt.Click("刷新全部状态"); err != nil {
		t.Fatalf("click 刷新全部状态 failed: %v", err)
	}
	// Give async status refresh goroutine a moment to push toast
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if tt.HasText("设置与运行状态已刷新") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !tt.HasText("设置与运行状态已刷新") {
		t.Fatalf("expected refresh all toast, got %q", tt.Texts())
	}
}
