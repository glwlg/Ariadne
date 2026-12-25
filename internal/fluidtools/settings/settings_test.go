package settingsui

import (
	"path/filepath"
	"testing"

	"fancun/internal/filesearch"
	"fancun/internal/fluiduiapp"
	"fancun/internal/migration"
	"fancun/internal/ocr"
	"fancun/internal/platform"
	"fancun/internal/plugins"
	"fancun/internal/release"
	"fancun/internal/secrets"
	"fancun/internal/settings"
	"fancun/internal/toolwindows"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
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

func newTestDeps(t *testing.T) Deps {
	t.Helper()
	tmp := t.TempDir()
	cfgSvc := settings.NewServiceWithPaths(
		filepath.Join(tmp, "config.json"),
		filepath.Join(tmp, "legacy", "config.json"),
	)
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
	migSvc := migration.NewServiceWithRoot(filepath.Join(tmp, "legacy"), nil, nil)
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
		Migration:   migSvc,
		Release:     relSvc,
		OCR:         ocrSvc,
		CopyText:    func(string) bool { return true },
	}
}

func TestSectionSwitching(t *testing.T) {
	deps := newTestDeps(t)
	content, refresh := NewContent(deps)
	if content == nil {
		t.Fatalf("expected non-nil application.Content")
	}
	if refresh == nil {
		t.Fatalf("expected non-nil refresh callback")
	}

	ctrl := newController(deps)
	ctrl.Refresh()
	if tree := ctrl.buildTree(); tree.Widget == nil {
		t.Fatalf("expected buildTree to return a valid root element")
	}

	if got := ctrl.currentSection(); got != sectionGeneral {
		t.Fatalf("expected initial section %q, got %q", sectionGeneral, got)
	}
	if !ctrl.sectionVis[sectionGeneral].Get() {
		t.Fatalf("expected initial section visibility true")
	}

	for _, meta := range allSections {
		ctrl.selectSection(meta.id)
		if got := ctrl.currentSection(); got != meta.id {
			t.Fatalf("expected active section %q, got %q", meta.id, got)
		}
		if ctrl.headerTitleProp.Get() != meta.label {
			t.Fatalf("expected header title %q, got %q", meta.label, ctrl.headerTitleProp.Get())
		}
		for _, other := range allSections {
			wantVis := other.id == meta.id
			if gotVis := ctrl.sectionVis[other.id].Get(); gotVis != wantVis {
				t.Fatalf("section %q visibility: want %v, got %v (active=%q)", other.id, wantVis, gotVis, meta.id)
			}
			wantVar := fluidui.Outline
			if wantVis {
				wantVar = fluidui.Default
			}
			if gotVar := ctrl.navVariants[other.id].Get(); gotVar != wantVar {
				t.Fatalf("nav %q variant: want %q, got %q", other.id, wantVar, gotVar)
			}
		}
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	deps := newTestDeps(t)
	ctrl := newController(deps)
	ctrl.Refresh()

	// 1. General toggle
	if _, ok := ctrl.mutateSettings(func(s *settings.AppSettings) {
		s.General.RunOnStartup = true
	}); !ok {
		t.Fatalf("mutateSettings failed for RunOnStartup")
	}
	if !deps.Settings.GetSettings().General.RunOnStartup {
		t.Fatalf("expected RunOnStartup=true persisted")
	}

	// 2. Hotkeys save + validation
	ctrl.hkToggleProp.Set("Ctrl+Shift+Space")
	ctrl.hkScreenshotProp.Set("Alt+S")
	ctrl.hkPinClipProp.Set("Alt+P")
	ctrl.handleSaveHotkeys()
	hk := deps.Settings.GetSettings().Hotkeys
	if hk.ToggleWindow != "ctrl+shift+space" || hk.Screenshot != "alt+s" || hk.PinClipboard != "alt+p" {
		t.Fatalf("unexpected persisted hotkeys: %+v", hk)
	}

	// Duplicate hotkeys must be rejected without clobbering stored values
	ctrl.hkPinClipProp.Set("alt+s")
	ctrl.handleSaveHotkeys()
	if deps.Settings.GetSettings().Hotkeys.PinClipboard != "alt+p" {
		t.Fatalf("duplicate hotkey should not overwrite saved hotkey")
	}

	// 3. Plugin toggle syncs to Settings.Plugins.Enabled
	ctrl.setPluginEnabled("calculator", "计算器", false)
	if enabled, ok := deps.Settings.GetSettings().Plugins.Enabled["calculator"]; !ok || enabled {
		t.Fatalf("expected calculator plugin disabled in settings")
	}

	// 4. Screenshot + redact settings round-trip
	ctrl.shotSaveDirProp.Set("/tmp/fancun-shots")
	ctrl.shotTemplateProp.Set("shot_{date}")
	ctrl.shotQualityProp.Set("85")
	ctrl.shotRedactKwProp.Set("secret-token\npassword")
	ctrl.handleSaveScreenshotSettings()
	shot := deps.Settings.GetSettings().Screenshot
	if shot.SaveDir != "/tmp/fancun-shots" || shot.FilenameTemplate != "shot_{date}" || shot.Quality != 85 || len(shot.RedactKeywords) != 2 {
		t.Fatalf("unexpected screenshot settings: %+v", shot)
	}

	// 5. Network mini anchor & auto-hide
	ctrl.handleSetNetworkMiniAnchor("bottom-right")
	ctrl.handleSetNetworkMiniAutoHide(false)
	netSt := deps.ToolWindows.NetworkMiniStatus()
	if netSt.Anchor != "bottom-right" || netSt.AutoHideFullscreen {
		t.Fatalf("unexpected network mini status: %+v", netSt)
	}
	ctrl.handleResetNetworkMini()
	if deps.ToolWindows.NetworkMiniStatus().Anchor != "taskbar-left" {
		t.Fatalf("expected network mini anchor reset to taskbar-left")
	}

	// 6. OCR model & secret save/clear round-trip
	ctrl.ocrRemoteProp.Set(true)
	ctrl.ocrProviderProp.Set("ollama")
	ctrl.ocrBaseURLProp.Set("http://127.0.0.1:11434")
	ctrl.ocrModelProp.Set("qwen2.5-vl")
	ctrl.handleSaveOCRSettings()
	ai := deps.Settings.GetSettings().AI
	if !ai.OCRModelEnabled || ai.OCRProvider != "ollama" || ai.OCRBaseURL != "http://127.0.0.1:11434" || ai.OCRModel != "qwen2.5-vl" {
		t.Fatalf("unexpected AI OCR settings: %+v", ai)
	}

	ctrl.ocrSecretInputProp.Set("sk-test-123456")
	ctrl.handleSaveOCRSecret()
	if ctrl.ocrSecretInputProp.Get() != "" {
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
	if deps.Secrets.Status().Records[0].Stored {
		t.Fatalf("second click should clear stored secret")
	}

	// 7. Search rules round-trip
	ctrl.searchExFoldersProp.Set("C:\\Temp\nD:\\Cache")
	ctrl.searchExPatternsProp.Set("(?i)\\.bak$")
	ctrl.searchIncExtProp.Set(".pdf\n.md")
	ctrl.searchExExtProp.Set(".tmp")
	ctrl.handleSaveSearchSettings()
	srch := deps.Settings.GetSettings().Search
	if len(srch.FileExcludeFolders) != 2 || len(srch.FileIncludeExtensions) != 2 || len(srch.FileExcludeExtensions) != 1 {
		t.Fatalf("unexpected search settings: %+v", srch)
	}

	// 8. History retention round-trip (must not clobber earlier settings)
	ctrl.histRetainDaysProp.Set("90")
	ctrl.histMaxMBProp.Set("2048")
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
	resetCfg := deps.Settings.GetSettings()
	if resetCfg.General.RunOnStartup || resetCfg.Hotkeys.ToggleWindow != "alt+q" || resetCfg.History.RetentionDays != 30 {
		t.Fatalf("expected defaults after confirmed reset, got %+v", resetCfg)
	}
}

func TestSettingsLayoutNoHorizontalOverflowAndFloatingTip(t *testing.T) {
	deps := newTestDeps(t)
	ctrl := newController(deps)
	ctrl.Refresh()

	ui := fluidui.NewUI()
	ui.MeasureWidget = func(w *fluidui.Widget) (float64, float64) {
		runes := float64(len([]rune(w.Text)))
		if runes < 4 {
			runes = 4
		}
		return runes * 11, 22
	}
	if err := ui.AddTree(ctrl.buildTree()); err != nil {
		t.Fatalf("AddTree failed: %v", err)
	}
	viewport := fluidui.Rect{W: 980, H: 680}

	var scrollID string
	for _, info := range ui.Inspect() {
		if info.Kind == fluidui.ScrollAreaKind {
			scrollID = info.ID
			break
		}
	}
	if scrollID == "" {
		t.Fatalf("expected ScrollArea in settings layout")
	}

	isDescendantOf := func(id, ancestor string) bool {
		cur := id
		for cur != "" {
			w, ok := ui.Lookup(cur)
			if !ok {
				return false
			}
			if w.Parent == ancestor {
				return true
			}
			cur = w.Parent
		}
		return false
	}

	for _, meta := range allSections {
		ctrl.selectSection(meta.id)
		if err := ui.Layout(viewport); err != nil {
			t.Fatalf("Layout failed on section %q: %v", meta.id, err)
		}
		scrollBounds, ok := ui.Bounds(scrollID)
		if !ok || scrollBounds.W <= 0 {
			t.Fatalf("invalid scroll area bounds on section %q: %+v", meta.id, scrollBounds)
		}
		for _, info := range ui.Inspect() {
			w, exists := ui.Lookup(info.ID)
			if !exists || w.Hidden || !isDescendantOf(info.ID, scrollID) {
				continue
			}
			if b, ok := ui.Bounds(info.ID); ok {
				if b.X+b.W > scrollBounds.X+scrollBounds.W+1.0 {
					t.Fatalf("section %q overflows scroll viewport horizontally: widget=%q kind=%v text=%q rightEdge=%.1f > viewportRight=%.1f",
						meta.id, w.ID, w.Kind, w.Text, b.X+b.W, scrollBounds.X+scrollBounds.W)
				}
			}
		}
	}

	// Verify showing a floating tip does not shift the scroll viewport.
	ctrl.selectSection(sectionGeneral)
	if err := ui.Layout(viewport); err != nil {
		t.Fatalf("Layout before tip failed: %v", err)
	}
	beforeScroll, _ := ui.Bounds(scrollID)
	ctrl.showBanner("设置已保存", fluiduiapp.ColorPrimaryInk)
	if err := ui.Layout(viewport); err != nil {
		t.Fatalf("Layout with tip failed: %v", err)
	}
	afterScroll, _ := ui.Bounds(scrollID)
	if beforeScroll != afterScroll {
		t.Fatalf("floating tip shifted settings scroll area: before=%+v after=%+v", beforeScroll, afterScroll)
	}
}
