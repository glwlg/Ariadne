package toolwindows

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fancun/internal/networkmonitor"

	"github.com/egoist/mygo"
)

func TestNormalizeViewAcceptsKnownToolViews(t *testing.T) {
	for _, view := range []string{"clipboard", "capture", "hosts", "workflow", "json-compare", "api-testing", "airplay", "network-monitor", "network-mini", "notepad", "disk-radar", "image-viewer", "work-docs", "settings"} {
		if normalizeView(" "+view+" ") != view {
			t.Fatalf("expected %q to be accepted", view)
		}
	}
}

func TestNormalizeViewRejectsLauncherAndUnknownViews(t *testing.T) {
	for _, view := range []string{"launcher", "pinned-image", "capture-overlay", "process-network", "dashboard", ""} {
		if normalizeView(view) != "" {
			t.Fatalf("expected %q to be rejected", view)
		}
	}
}

func TestToolWindowSizingKeepsPaletteSeparateFromToolWindows(t *testing.T) {
	width, height := toolSize("capture")
	if width != 1120 || height != 720 {
		t.Fatalf("unexpected work memory size: %dx%d", width, height)
	}

	width, height = toolSize("json-compare")
	if width != 1180 || height != 760 {
		t.Fatalf("unexpected json compare size: %dx%d", width, height)
	}

	if minWidth("network-monitor") >= minWidth("capture") {
		t.Fatalf("network monitor should keep a smaller minimum width")
	}
	if width, height = toolSize("network-monitor"); width != 1240 || height != 760 {
		t.Fatalf("unexpected network monitor size: %dx%d", width, height)
	}

	width, height = toolSize("network-mini")
	if width != networkMiniWidth || height != networkMiniHeight {
		t.Fatalf("unexpected network mini size: %dx%d", width, height)
	}
	if !disableResize("network-mini") || !alwaysOnTop("network-mini") {
		t.Fatal("network mini should be locked and topmost")
	}
	if maxWidth("network-mini") != networkMiniWidth || maxHeight("network-mini") != networkMiniHeight {
		t.Fatalf("network mini should have fixed max size, got %dx%d", maxWidth("network-mini"), maxHeight("network-mini"))
	}
}

func TestSettingsAndHostsUseDesignSpecificWindowGeometry(t *testing.T) {
	settingsWidth, settingsHeight := toolSize("settings")
	if settingsWidth != 1240 || settingsHeight != 800 || minWidth("settings") != 980 || minHeight("settings") != 680 {
		t.Fatalf("unexpected settings geometry: %dx%d min %dx%d", settingsWidth, settingsHeight, minWidth("settings"), minHeight("settings"))
	}
	hostsWidth, hostsHeight := toolSize("hosts")
	if hostsWidth != 1360 || hostsHeight != 860 || minWidth("hosts") != 1120 || minHeight("hosts") != 720 {
		t.Fatalf("unexpected hosts geometry: %dx%d min %dx%d", hostsWidth, hostsHeight, minWidth("hosts"), minHeight("hosts"))
	}
}

func TestOnlyNetworkMiniUsesFramelessFixedUtilityWindow(t *testing.T) {
	for _, view := range []string{"clipboard", "capture", "hosts", "workflow", "json-compare", "api-testing", "airplay", "network-monitor", "notepad", "disk-radar", "image-viewer", "work-docs", "settings"} {
		if frameless(view) {
			t.Fatalf("%s should use native window chrome", view)
		}
		if disableIcon(view) {
			t.Fatalf("%s should show the Fancun titlebar icon", view)
		}
		if hiddenOnTaskbar(view) {
			t.Fatalf("%s should have its own taskbar button", view)
		}
		if disableResize(view) {
			t.Fatalf("%s should remain resizable", view)
		}
	}
	if !frameless("network-mini") {
		t.Fatal("network mini should stay frameless")
	}
	if !disableIcon("network-mini") || !hiddenOnTaskbar("network-mini") {
		t.Fatal("network mini should hide titlebar icon and taskbar button")
	}
}

func TestAirPlayUsesIndependentOrdinaryToolWindow(t *testing.T) {
	if toolTitle("airplay") != "Fancun - iPhone 投屏" {
		t.Fatal("airplay should use the Fancun tool title")
	}
	width, height := toolSize("airplay")
	if width != 1080 || height != 760 || minWidth("airplay") != 820 || minHeight("airplay") != 560 {
		t.Fatalf("unexpected airplay window geometry: %dx%d", width, height)
	}
	if !ordinaryTaskbarToggleAllowed("airplay") || frameless("airplay") || hiddenOnTaskbar("airplay") {
		t.Fatal("airplay should use normal native window and taskbar controls")
	}
}

func TestScreenInfosFromDisplaysHandlesMixedDPIBounds(t *testing.T) {
	// Primary: 1920x1080 @ 100% (scale=1.0), physical (0,0,1920,1080).
	// Secondary to right: 3840x2160 @ 200% (scale=2.0), physical (1920,0,3840,2160),
	// with 80px bottom taskbar -> physical work (1920,0,3840,2080).
	// In MyGo's dipSpace (minScale = 1.0):
	// secondary Bounds = (1920, 0, 1920, 1080), WorkArea = (1920, 0, 1920, 1040).
	displays := []mygo.Display{
		{
			ID:          1,
			Label:       "Primary",
			Primary:     true,
			Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
			WorkArea:    mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040},
			ScaleFactor: 1.0,
		},
		{
			ID:          2,
			Label:       "HiDPI",
			Primary:     false,
			Bounds:      mygo.Rectangle{X: 1920, Y: 0, Width: 1920, Height: 1080},
			WorkArea:    mygo.Rectangle{X: 1920, Y: 0, Width: 1920, Height: 1040},
			ScaleFactor: 2.0,
		},
	}

	screens, primary := screenInfosFromDisplays(displays)
	if len(screens) != 2 || primary == nil || primary.ID != "1" {
		t.Fatalf("unexpected screens result: len=%d primary=%#v", len(screens), primary)
	}
	sec := screens[1]
	wantPhysBounds := mygo.Rectangle{X: 1920, Y: 0, Width: 3840, Height: 2160}
	wantPhysWork := mygo.Rectangle{X: 1920, Y: 0, Width: 3840, Height: 2080}
	if sec.PhysicalBounds != wantPhysBounds {
		t.Fatalf("mixed-DPI PhysicalBounds mismatch: got %+v, want %+v", sec.PhysicalBounds, wantPhysBounds)
	}
	if sec.PhysicalWorkArea != wantPhysWork {
		t.Fatalf("mixed-DPI PhysicalWorkArea mismatch: got %+v, want %+v", sec.PhysicalWorkArea, wantPhysWork)
	}

	// Verify cursor in physical pixels (2400, 300) resolves to secondary monitor, NOT primary!
	selected := selectNetworkMiniScreen(
		networkMiniConfig{ScreenMode: "cursor"},
		screens,
		primary,
		mygo.Point{X: 2400, Y: 300},
		true,
	)
	if selected == nil || selected.ID != "2" {
		t.Fatalf("expected cursor at physical (2400,300) to select HiDPI display, got %#v", selected)
	}
}

func TestConcurrentOpenSerializesPerView(t *testing.T) {
	service := NewServiceWithOptions("", nil)
	service.mu.Lock()
	service.attached = true
	service.mu.Unlock()

	var inFlight atomic.Int32
	var maxConcurrent atomic.Int32
	service.SetToolWindowContentFactory(func(view string) (mygo.Content, func(*mygo.Window), func(), func(), bool) {
		cur := inFlight.Add(1)
		for {
			prev := maxConcurrent.Load()
			if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
		inFlight.Add(-1)
		return nil, nil, nil, nil, false
	})

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = service.open("settings")
		}()
	}
	wg.Wait()

	if got := maxConcurrent.Load(); got != 1 {
		t.Fatalf("expected concurrent open(settings) calls to serialize (maxConcurrent=1), got %d", got)
	}
}

func TestTaskbarToggleOnlyAppliesToOrdinaryToolWindows(t *testing.T) {
	for _, view := range []string{"clipboard", "capture", "hosts", "workflow", "json-compare", "api-testing", "airplay", "network-monitor", "notepad", "disk-radar", "image-viewer", "work-docs", "settings"} {
		if !ordinaryTaskbarToggleAllowed(view) {
			t.Fatalf("%s should keep ordinary taskbar minimise behaviour", view)
		}
	}
	for _, view := range []string{"launcher", "network-mini", "capture-overlay", "pinned-image", ""} {
		if ordinaryTaskbarToggleAllowed(view) {
			t.Fatalf("%s should not receive ordinary taskbar minimise styles", view)
		}
	}
}

func TestNetworkMiniPlacementDefaultsToTaskbarLeft(t *testing.T) {
	screen := &screenInfo{
		Bounds:   mygo.Rectangle{Width: 1920, Height: 1080},
		WorkArea: mygo.Rectangle{Width: 1920, Height: 1040},
	}

	position, x, y, target := toolPlacement("network-mini", networkMiniWidth, networkMiniHeight, screen, "taskbar-left")

	if position != placementXY || target != screen {
		t.Fatalf("expected network mini to use screen-relative XY placement, got position=%v target=%#v", position, target)
	}
	if x != networkMiniMargin || y != 1043 {
		t.Fatalf("unexpected taskbar-left placement: %d,%d", x, y)
	}
}

func TestNetworkMiniTaskbarPlacementUsesWorkAreaRelativeCoordinates(t *testing.T) {
	tests := []struct {
		name     string
		screen   *screenInfo
		expected networkMiniWindowFrame
		absolute [2]int
	}{
		{
			name: "top taskbar",
			screen: &screenInfo{
				Bounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
				WorkArea: mygo.Rectangle{X: 0, Y: 40, Width: 1920, Height: 1040},
			},
			expected: networkMiniWindowFrame{X: networkMiniMargin, Y: -37, Width: networkMiniWidth, Height: 33},
			absolute: [2]int{networkMiniMargin, 3},
		},
		{
			name: "left taskbar",
			screen: &screenInfo{
				Bounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
				WorkArea: mygo.Rectangle{X: 40, Y: 0, Width: 1880, Height: 1080},
			},
			expected: networkMiniWindowFrame{X: -40, Y: networkMiniMargin, Width: networkMiniWidth, Height: 33},
			absolute: [2]int{0, networkMiniMargin},
		},
		{
			name: "secondary screen bottom taskbar",
			screen: &screenInfo{
				Bounds:   mygo.Rectangle{X: 1920, Y: 0, Width: 1280, Height: 720},
				WorkArea: mygo.Rectangle{X: 1920, Y: 0, Width: 1280, Height: 680},
			},
			expected: networkMiniWindowFrame{X: networkMiniMargin, Y: 683, Width: networkMiniWidth, Height: 33},
			absolute: [2]int{1926, 683},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			frame := networkMiniTaskbarFrame(tt.screen, networkMiniWidth, networkMiniHeight)
			if frame != tt.expected {
				t.Fatalf("unexpected work-area-relative frame: %#v", frame)
			}
			x, y := networkMiniAbsolutePosition(tt.screen, frame)
			if x != tt.absolute[0] || y != tt.absolute[1] {
				t.Fatalf("unexpected absolute position: %d,%d", x, y)
			}
		})
	}
}

func TestNetworkMiniPlacementFallsBackWhenScreenUnavailable(t *testing.T) {
	position, x, y, target := toolPlacement("network-mini", 318, 168, nil, "bottom-right")

	if position != placementCentered || x != 0 || y != 0 || target != nil {
		t.Fatalf("expected centered fallback, got position=%v x=%d y=%d target=%#v", position, x, y, target)
	}
}

func TestNetworkMiniPlacementSupportsAllAnchors(t *testing.T) {
	tests := map[string][2]int{
		"top-left":     {networkMiniMargin, networkMiniMargin},
		"top-right":    {1758, networkMiniMargin},
		"bottom-left":  {networkMiniMargin, 994},
		"bottom-right": {1758, 994},
	}

	for anchor, expected := range tests {
		x, y := networkMiniAnchorPosition(anchor, 1920, 1040, networkMiniWidth, networkMiniHeight)
		if x != expected[0] || y != expected[1] {
			t.Fatalf("unexpected placement for %s: %d,%d", anchor, x, y)
		}
	}
}

func TestNetworkMiniStatusDefaultsToLockedTaskbarLeftAutoHide(t *testing.T) {
	service := NewServiceWithOptions(filepath.Join(t.TempDir(), "network-mini.json"), nil)

	status := service.NetworkMiniStatus()

	if status.Anchor != "taskbar-left" || status.ScreenMode != "cursor" || !status.AutoHideFullscreen || !status.Locked {
		t.Fatalf("unexpected default status: %#v", status)
	}
	if status.LastError != "" {
		t.Fatalf("unexpected default status error: %s", status.LastError)
	}
}

func TestNetworkMiniAnchorPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network-mini.json")
	service := NewServiceWithOptions(path, nil)

	status := service.SetNetworkMiniAnchor("top-left")
	if status.Anchor != "top-left" || status.LastError != "" {
		t.Fatalf("unexpected status after anchor save: %#v", status)
	}

	reloaded := NewServiceWithOptions(path, nil)
	if got := reloaded.NetworkMiniStatus().Anchor; got != "top-left" {
		t.Fatalf("expected persisted top-left anchor, got %q", got)
	}
}

func TestNetworkMiniRejectsInvalidAnchorWithoutPersisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network-mini.json")
	service := NewServiceWithOptions(path, nil)

	status := service.SetNetworkMiniAnchor("middle")

	if status.Anchor != "taskbar-left" || status.LastError == "" {
		t.Fatalf("expected invalid anchor to preserve default and report error, got %#v", status)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("invalid anchor should not write config, stat err=%v", err)
	}
}

func TestNetworkMiniAutoHideSettingPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network-mini.json")
	service := NewServiceWithOptions(path, nil)

	status := service.SetNetworkMiniAutoHideFullscreen(false)
	if status.AutoHideFullscreen {
		t.Fatalf("expected auto-hide to be disabled: %#v", status)
	}

	reloaded := NewServiceWithOptions(path, nil)
	if reloaded.NetworkMiniStatus().AutoHideFullscreen {
		t.Fatal("expected disabled auto-hide setting to persist")
	}
}

func TestNetworkMiniVisibleStatePersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network-mini.json")
	service := NewServiceWithOptions(path, nil)

	service.markNetworkMiniVisible()

	reloaded := NewServiceWithOptions(path, nil)
	if !reloaded.NetworkMiniStatus().Visible {
		t.Fatal("expected network mini visible state to persist after opening")
	}
}

func TestNetworkMiniLayerRefreshIsThrottled(t *testing.T) {
	service := NewServiceWithOptions(filepath.Join(t.TempDir(), "network-mini.json"), nil)

	if !service.shouldRefreshNetworkMiniLayer() {
		t.Fatal("first layer refresh should be allowed")
	}
	if service.shouldRefreshNetworkMiniLayer() {
		t.Fatal("immediate second layer refresh should be throttled")
	}
	service.mu.Lock()
	service.networkMiniLayerAt = time.Now().Add(-networkMiniLayerRefresh - time.Second)
	service.mu.Unlock()
	if !service.shouldRefreshNetworkMiniLayer() {
		t.Fatal("stale layer refresh should be allowed")
	}
}

func TestCaptureFocusSuspensionPausesNetworkMiniTopmostRefresh(t *testing.T) {
	service := NewServiceWithOptions(filepath.Join(t.TempDir(), "network-mini.json"), nil)
	if !service.shouldRefreshNetworkMiniLayerNow(true) {
		t.Fatal("taskbar foreground should refresh before capture starts")
	}

	service.SetCaptureFocusSuspended(true)
	if service.shouldRefreshNetworkMiniLayerNow(true) {
		t.Fatal("capture should pause taskbar-triggered topmost refresh")
	}
	if service.shouldRefreshNetworkMiniLayerNow(false) {
		t.Fatal("capture should pause periodic topmost refresh")
	}
	if service.networkMiniCaptureAction(true, false, true) != networkMiniCaptureHold {
		t.Fatal("fullscreen auto-hide must not restore the network mini during capture")
	}
	if service.networkMiniCaptureAction(false, true, true) != networkMiniCaptureHold {
		t.Fatal("disabled auto-hide must not show the network mini during capture")
	}

	service.SetCaptureFocusSuspended(false)
	if !service.shouldRefreshNetworkMiniLayerNow(true) {
		t.Fatal("ending capture should restore taskbar-triggered topmost refresh")
	}
	if service.networkMiniCaptureAction(false, true, true) != networkMiniCaptureShow {
		t.Fatal("a mini hidden by capture should be restored afterwards")
	}
}

func TestNetworkMiniTaskbarForegroundBypassesLayerRefreshThrottle(t *testing.T) {
	service := NewServiceWithOptions(filepath.Join(t.TempDir(), "network-mini.json"), nil)

	if !service.shouldRefreshNetworkMiniLayerNow(true) {
		t.Fatal("taskbar foreground should refresh the network mini layer immediately")
	}
	if !service.shouldRefreshNetworkMiniLayerNow(true) {
		t.Fatal("taskbar foreground should bypass normal layer refresh throttling")
	}
	if service.shouldRefreshNetworkMiniLayerNow(false) {
		t.Fatal("non-taskbar refresh should still use normal throttling")
	}
}

func TestNetworkMiniTaskbarClassNames(t *testing.T) {
	for _, className := range []string{"Shell_TrayWnd", " Shell_SecondaryTrayWnd "} {
		if !isNetworkMiniTaskbarClassName(className) {
			t.Fatalf("expected %q to be treated as a taskbar window class", className)
		}
	}
	for _, className := range []string{"", "WorkerW", "Progman", "Chrome_WidgetWin_1"} {
		if isNetworkMiniTaskbarClassName(className) {
			t.Fatalf("expected %q to be ignored", className)
		}
	}
}

func TestNetworkMiniLayoutSignatureTracksResolutionAndWorkAreaChanges(t *testing.T) {
	original := &screenInfo{
		ID:               "primary",
		IsPrimary:        true,
		Bounds:           mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
		WorkArea:         mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040},
		PhysicalBounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
		PhysicalWorkArea: mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040},
	}
	same := &screenInfo{
		ID:               "primary",
		IsPrimary:        true,
		Bounds:           mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
		WorkArea:         mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040},
		PhysicalBounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
		PhysicalWorkArea: mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040},
	}
	resized := &screenInfo{
		ID:               "primary",
		IsPrimary:        true,
		Bounds:           mygo.Rectangle{X: 0, Y: 0, Width: 1536, Height: 864},
		WorkArea:         mygo.Rectangle{X: 0, Y: 0, Width: 1536, Height: 824},
		PhysicalBounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1536, Height: 864},
		PhysicalWorkArea: mygo.Rectangle{X: 0, Y: 0, Width: 1536, Height: 824},
	}
	workAreaMoved := &screenInfo{
		ID:               "primary",
		IsPrimary:        true,
		Bounds:           mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
		WorkArea:         mygo.Rectangle{X: 0, Y: 40, Width: 1920, Height: 1040},
		PhysicalBounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
		PhysicalWorkArea: mygo.Rectangle{X: 0, Y: 40, Width: 1920, Height: 1040},
	}

	layout := networkMiniScreenLayoutSignature([]*screenInfo{original}, original)
	if layout == "" {
		t.Fatal("expected populated screen layout signature")
	}
	if layout != networkMiniScreenLayoutSignature([]*screenInfo{same}, same) {
		t.Fatal("same screen geometry should keep the same layout signature")
	}
	if layout == networkMiniScreenLayoutSignature([]*screenInfo{resized}, resized) {
		t.Fatal("resolution changes should change the layout signature")
	}
	if layout == networkMiniScreenLayoutSignature([]*screenInfo{workAreaMoved}, workAreaMoved) {
		t.Fatal("taskbar/work-area changes should change the layout signature")
	}
}

func TestNetworkMiniPlacementRefreshDetectsKnownLayoutChanges(t *testing.T) {
	service := NewServiceWithOptions(filepath.Join(t.TempDir(), "network-mini.json"), nil)
	original := "primary=primary|screen=primary:true:0,0,1920,1080:0,0,1920,1040:0,0,1920,1080:0,0,1920,1040"
	resized := "primary=primary|screen=primary:true:0,0,1536,864:0,0,1536,824:0,0,1536,864:0,0,1536,824"

	if service.shouldReapplyNetworkMiniPlacementForLayout(original) {
		t.Fatal("unknown previous layout should not force an immediate reapply")
	}
	service.mu.Lock()
	service.networkMiniLayout = original
	service.mu.Unlock()
	if service.shouldReapplyNetworkMiniPlacementForLayout(original) {
		t.Fatal("same layout should not reapply placement")
	}
	if !service.shouldReapplyNetworkMiniPlacementForLayout(resized) {
		t.Fatal("changed layout should reapply placement")
	}
}

func TestNetworkMiniResetPlacementPreservesVisibleState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network-mini.json")
	service := NewServiceWithOptions(path, nil)
	service.markNetworkMiniVisible()
	status := service.SetNetworkMiniAnchor("top-left")
	if status.Anchor != "top-left" || !status.Visible {
		t.Fatalf("expected visible custom placement before reset, got %#v", status)
	}

	status = service.ResetNetworkMiniPlacement()
	if status.Anchor != networkMiniDefaultAnchor || !status.Visible {
		t.Fatalf("reset should preserve visible state while restoring placement, got %#v", status)
	}

	reloaded := NewServiceWithOptions(path, nil)
	if !reloaded.NetworkMiniStatus().Visible {
		t.Fatal("expected reset visible state to persist")
	}
}

func TestNetworkMiniLegacyConfigWithoutAutoHideKeepsDefaultEnabled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network-mini.json")
	if err := os.WriteFile(path, []byte(`{"anchor":"top-right"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	service := NewServiceWithOptions(path, nil)
	status := service.NetworkMiniStatus()

	if status.Anchor != "top-right" || !status.AutoHideFullscreen {
		t.Fatalf("expected legacy config to keep explicit anchor and default auto-hide, got %#v", status)
	}
}

func TestNetworkMiniLegacyConfigWithScreenIDUsesSpecificScreenMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network-mini.json")
	if err := os.WriteFile(path, []byte(`{"anchor":"top-right","screenId":"display-2"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	service := NewServiceWithOptions(path, nil)
	status := service.NetworkMiniStatus()

	if status.ScreenMode != "screen" || status.ScreenID != "display-2" {
		t.Fatalf("legacy screenId should be preserved as specific-screen mode, got %#v", status)
	}
}

func TestNetworkMiniScreenModePersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network-mini.json")
	service := NewServiceWithOptions(path, nil)

	status := service.SetNetworkMiniScreenMode("screen", "display-2")
	if status.ScreenMode != "screen" || status.ScreenID != "display-2" || status.LastError != "" {
		t.Fatalf("unexpected status after screen mode save: %#v", status)
	}

	reloaded := NewServiceWithOptions(path, nil)
	status = reloaded.NetworkMiniStatus()
	if status.ScreenMode != "screen" || status.ScreenID != "display-2" {
		t.Fatalf("expected persisted screen mode, got %#v", status)
	}

	status = reloaded.SetNetworkMiniScreenMode("primary", "display-2")
	if status.ScreenMode != "primary" || status.ScreenID != "" || status.LastError != "" {
		t.Fatalf("primary mode should clear specific screen ID, got %#v", status)
	}
}

func TestNetworkMiniRejectsInvalidScreenModeWithoutPersisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network-mini.json")
	service := NewServiceWithOptions(path, nil)

	status := service.SetNetworkMiniScreenMode("teleport", "")

	if status.ScreenMode != "cursor" || status.LastError == "" {
		t.Fatalf("expected invalid mode to preserve default and report error, got %#v", status)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("invalid screen mode should not write config, stat err=%v", err)
	}
}

func TestNetworkMiniRejectsSpecificScreenModeWithoutID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network-mini.json")
	service := NewServiceWithOptions(path, nil)

	status := service.SetNetworkMiniScreenMode("screen", "")

	if status.ScreenMode != "cursor" || status.LastError == "" {
		t.Fatalf("expected missing screen ID to preserve default and report error, got %#v", status)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("missing screen ID should not write config, stat err=%v", err)
	}
}

func TestNetworkMiniSelectsCursorScreenAcrossMonitors(t *testing.T) {
	primary := &screenInfo{
		ID:             "primary",
		Name:           "Primary",
		IsPrimary:      true,
		PhysicalBounds: mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
	}
	secondary := &screenInfo{
		ID:             "secondary",
		Name:           "Secondary",
		PhysicalBounds: mygo.Rectangle{X: 1920, Y: 0, Width: 1280, Height: 1024},
	}

	selected := selectNetworkMiniScreen(
		networkMiniConfig{ScreenMode: "cursor"},
		[]*screenInfo{primary, secondary},
		primary,
		mygo.Point{X: 2200, Y: 240},
		true,
	)
	if selected != secondary {
		t.Fatalf("cursor mode should follow the monitor under the pointer, got %#v", selected)
	}

	selected = selectNetworkMiniScreen(
		networkMiniConfig{ScreenMode: "cursor"},
		[]*screenInfo{primary, secondary},
		primary,
		mygo.Point{},
		false,
	)
	if selected != primary {
		t.Fatalf("cursor mode should fall back to primary when cursor is unavailable, got %#v", selected)
	}
}

func TestNetworkMiniSpecificScreenFallsBackWhenMissing(t *testing.T) {
	primary := &screenInfo{
		ID:             "primary",
		Name:           "Primary",
		IsPrimary:      true,
		PhysicalBounds: mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
	}
	secondary := &screenInfo{
		ID:             "secondary",
		Name:           "Secondary",
		PhysicalBounds: mygo.Rectangle{X: 1920, Y: 0, Width: 1280, Height: 1024},
	}

	selected := selectNetworkMiniScreen(
		networkMiniConfig{ScreenMode: "screen", ScreenID: "removed-monitor"},
		[]*screenInfo{primary, secondary},
		primary,
		mygo.Point{X: 2300, Y: 200},
		true,
	)
	if selected != primary {
		t.Fatalf("missing specific screen should fall back to primary, got %#v", selected)
	}
}

func TestLauncherToggleHideDecision(t *testing.T) {
	if !shouldToggleHideLauncher(true, true, false) {
		t.Fatal("visible focused launcher should toggle-hide")
	}
	if !shouldToggleHideLauncher(true, false, true) {
		t.Fatal("visible foreground launcher should toggle-hide even if WebView child holds focus")
	}
	if shouldToggleHideLauncher(true, false, false) {
		t.Fatal("visible unfocused background launcher should focus instead of hiding")
	}
	if shouldToggleHideLauncher(false, true, true) {
		t.Fatal("hidden launcher should show instead of hiding")
	}
}

func TestLauncherPreviousForegroundCaptureAndRestoreLifecycle(t *testing.T) {
	const (
		editorHWND   = uintptr(0x1001)
		launcherHWND = uintptr(0x2002)
	)
	now := time.Unix(1700000000, 0)
	currentFG := editorHWND
	var restored []uintptr

	service := NewServiceWithOptions("", nil)
	service.launcherNow = func() time.Time { return now }
	service.captureForegroundFn = func() uintptr { return currentFG }
	service.restoreForegroundFn = func(hwnd uintptr) { restored = append(restored, hwnd) }

	// Capturing when editor is foreground saves editorHWND.
	service.captureAndNoteLauncherShown(nil)
	if service.launcherPrevHWND != editorHWND {
		t.Fatalf("expected previous hwnd %#x, got %#x", editorHWND, service.launcherPrevHWND)
	}

	// Esc / toggle hide restores previous HWND once.
	service.hideLauncherWindow(nil, true)
	if len(restored) != 1 || restored[0] != editorHWND || service.launcherPrevHWND != 0 {
		t.Fatalf("expected restore of %#x once, got %#v", editorHWND, restored)
	}

	// Blur-hide clears previous HWND without stealing focus from newly clicked app.
	currentFG = editorHWND
	service.captureAndNoteLauncherShown(nil)
	service.hideLauncherWindow(nil, false)
	service.handleLauncherHidden()
	if len(restored) != 1 || service.launcherPrevHWND != 0 {
		t.Fatalf("blur-hide must not restore previous foreground window, restored=%#v", restored)
	}

	// Direct WindowHide (e.g. frontend Esc) restores saved HWND.
	currentFG = editorHWND
	service.captureAndNoteLauncherShown(nil)
	service.handleLauncherHidden()
	if len(restored) != 2 || restored[1] != editorHWND {
		t.Fatalf("WindowHide after Esc should restore %#x, got %#v", editorHWND, restored)
	}

	// Opening another tool window clears saved previous HWND so hiding launcher doesn't steal focus from the tool window.
	currentFG = editorHWND
	service.captureAndNoteLauncherShown(nil)
	service.clearLauncherPrevHWND()
	service.handleLauncherHidden()
	if len(restored) != 2 {
		t.Fatalf("clearing previous HWND should suppress restore, got %#v", restored)
	}

	// Stop suppresses further restores.
	currentFG = launcherHWND
	service.captureAndNoteLauncherShown(nil)
	service.Stop()
	service.handleLauncherHidden()
	if len(restored) != 2 {
		t.Fatalf("Stop should clear and suppress foreground restore, got %#v", restored)
	}
}

func TestLauncherLostFocusRespectsShowAndResizeGraceGuard(t *testing.T) {
	base := time.Unix(1700000000, 0)
	service := NewServiceWithOptions("", nil)
	service.launcherNow = func() time.Time { return base }

	service.captureAndNoteLauncherShown(nil)

	// Within show grace window -> must not hide immediately, returns remaining grace.
	hide, retry := service.shouldHideLauncherOnBlurLocked(base.Add(50*time.Millisecond), true, false, false)
	if hide || retry <= 0 {
		t.Fatalf("expected show grace deferral, got hide=%t retry=%s", hide, retry)
	}

	// Past show grace, but a resize just occurred -> must defer for resize grace.
	service.launcherNow = func() time.Time { return base.Add(250 * time.Millisecond) }
	service.noteLauncherResize()
	hide, retry = service.shouldHideLauncherOnBlurLocked(base.Add(300*time.Millisecond), true, false, false)
	if hide || retry <= 0 {
		t.Fatalf("expected resize grace deferral, got hide=%t retry=%s", hide, retry)
	}

	// If focus settled back onto launcher or child after grace -> do not hide.
	hide, retry = service.shouldHideLauncherOnBlurLocked(base.Add(600*time.Millisecond), true, false, true)
	if hide || retry != 0 {
		t.Fatalf("foreground child should prevent blur hide, got hide=%t retry=%s", hide, retry)
	}

	// After both grace periods expire and focus is elsewhere -> hide.
	hide, retry = service.shouldHideLauncherOnBlurLocked(base.Add(600*time.Millisecond), true, false, false)
	if !hide || retry != 0 {
		t.Fatalf("expected blur hide after grace expiry, got hide=%t retry=%s", hide, retry)
	}
}

func TestTickNetworkMiniAutoHideSkipsDetectorWhenHiddenOrAutoHideDisabled(t *testing.T) {
	detectorCalls := 0
	service := NewServiceWithOptions("", func() (bool, error) {
		detectorCalls++
		return true, nil
	})
	renderer := &recordingNativeMini{}
	ConfigureNativeNetworkMini(service, renderer, func() networkmonitor.TrafficSnapshot {
		return networkmonitor.TrafficSnapshot{}
	})
	service.mu.Lock()
	service.attached = true
	service.networkMiniConfig.Visible = false
	service.networkMiniConfig.AutoHideFullscreen = true
	service.mu.Unlock()

	// Hidden native mini must skip fullscreen detector and pipe updates.
	service.tickNetworkMiniAutoHide()
	if detectorCalls != 0 || len(renderer.states) != 0 {
		t.Fatalf("hidden mini should skip detector and pipe calls: detector=%d states=%d", detectorCalls, len(renderer.states))
	}

	// Visible but AutoHideFullscreen=false must skip fullscreen detector.
	service.mu.Lock()
	service.networkMiniConfig.Visible = true
	service.networkMiniConfig.AutoHideFullscreen = false
	service.mu.Unlock()
	service.tickNetworkMiniAutoHide()
	if detectorCalls != 0 {
		t.Fatalf("autoHide=false should skip fullscreen detector, got %d calls", detectorCalls)
	}

	// Visible with AutoHideFullscreen=true runs detector once.
	service.mu.Lock()
	service.networkMiniConfig.AutoHideFullscreen = true
	service.mu.Unlock()
	service.tickNetworkMiniAutoHide()
	if detectorCalls != 1 || !service.NetworkMiniStatus().FullscreenActive {
		t.Fatalf("expected fullscreen detector to run once and detect fullscreen, calls=%d status=%#v", detectorCalls, service.NetworkMiniStatus())
	}
}

func TestPrepareQuitAllowsLauncherWindowClose(t *testing.T) {
	service := NewService()
	if service.isLauncherStopping() {
		t.Fatal("launcher should not be stopping initially")
	}
	service.PrepareQuit()
	if !service.isLauncherStopping() {
		t.Fatal("PrepareQuit must mark launcher stopping so OnClose does not cancel MyGo App.Quit")
	}
}

func TestRestorableToolWindowsPersistAndAutoRestoreAcrossRestart(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "network_mini_window.json")
	svc1 := NewServiceWithOptions(cfgPath, nil)
	defer svc1.Stop()

	// Recording notepad, work-docs, and a non-restorable view (settings): only notepad & work-docs persist.
	svc1.recordRestorableViewOpen("notepad", true)
	svc1.recordRestorableViewOpen("work-docs", true)
	svc1.recordRestorableViewOpen("settings", true)

	got := svc1.RestorableOpenViews()
	if len(got) != 2 || got[0] != "work-docs" || got[1] != "notepad" {
		t.Fatalf("expected [work-docs notepad], got %v", got)
	}

	// Simulate user closing notepad manually (not quitting) -> notepad removed, work-docs remains.
	svc1.recordRestorableViewOpen("notepad", false)
	got = svc1.RestorableOpenViews()
	if len(got) != 1 || got[0] != "work-docs" {
		t.Fatalf("expected only [work-docs] after closing notepad, got %v", got)
	}

	// Re-open notepad, then simulate app shutdown (PrepareQuit sets stopping=true; open state stays persisted).
	svc1.recordRestorableViewOpen("notepad", true)
	svc1.PrepareQuit()
	if !svc1.isLauncherStopping() {
		t.Fatal("expected launcherStopping=true after PrepareQuit")
	}

	// Brand-new Service instance against the same SQLite DB simulates Fancun restart!
	svc2 := NewServiceWithOptions(cfgPath, nil)
	defer svc2.Stop()

	restoredCh := make(chan string, 4)
	svc2.restoreOpenFn = func(view string) error {
		restoredCh <- view
		return nil
	}
	svc2.Attach()

	var restored []string
	deadline := time.After(2 * time.Second)
	for len(restored) < 2 {
		select {
		case v := <-restoredCh:
			restored = append(restored, v)
		case <-deadline:
			t.Fatalf("timed out waiting for auto-restored windows; got %v", restored)
		}
	}
	if restored[0] != "work-docs" || restored[1] != "notepad" {
		t.Fatalf("unexpected auto-restore order: %v", restored)
	}
}

func TestToolWindowSizePersistenceAndClamping(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "network_mini_window.json")
	svc1 := NewServiceWithOptions(cfgPath, nil)
	defer svc1.Stop()

	// 1. Save normal window sizes for multiple views; ignore fixed-size network-mini and bogus tiny sizes.
	svc1.recordWindowSize("work-docs", 1520, 940, false, true)
	svc1.recordWindowSize("notepad", 980, 680, false, true)
	svc1.recordWindowSize("work-docs", 160, 28, false, true) // simulated minimized junk -> must be ignored
	svc1.recordWindowSize(networkMiniView, 500, 300, false, true)

	// 2. Maximizing preserves normal restore dimensions (1520x940) while setting Maximized=true.
	svc1.recordWindowSize("work-docs", 0, 0, true, true)

	stWD, ok := svc1.SavedWindowSize("work-docs")
	if !ok || stWD.Width != 1520 || stWD.Height != 940 || !stWD.Maximized {
		t.Fatalf("unexpected work-docs saved state: ok=%v state=%+v", ok, stWD)
	}
	if _, ok := svc1.SavedWindowSize(networkMiniView); ok {
		t.Fatal("network-mini must not persist window size")
	}

	// 3. Reload from SQLite in a fresh Service instance.
	svc2 := NewServiceWithOptions(cfgPath, nil)
	defer svc2.Stop()

	reWD, ok := svc2.SavedWindowSize("work-docs")
	if !ok || reWD.Width != 1520 || reWD.Height != 940 || !reWD.Maximized {
		t.Fatalf("reloaded work-docs mismatch: ok=%v state=%+v", ok, reWD)
	}
	reNP, ok := svc2.SavedWindowSize("notepad")
	if !ok || reNP.Width != 980 || reNP.Height != 680 || reNP.Maximized {
		t.Fatalf("reloaded notepad mismatch: ok=%v state=%+v", ok, reNP)
	}

	// 4. Clamping against smaller screen work area & minimum view dimensions.
	cw, ch, cmax := ClampWindowSize("work-docs", WindowSizeState{Width: 3200, Height: 1800, Maximized: true}, mygo.Rectangle{Width: 1920, Height: 1040})
	if cw != 1896 || ch != 1016 || !cmax {
		t.Fatalf("expected clamped 1896x1016 max=true, got %dx%d max=%v", cw, ch, cmax)
	}
	fw, fh, fmax := ClampWindowSize("work-docs", WindowSizeState{Width: 400, Height: 300, Maximized: false}, mygo.Rectangle{Width: 1920, Height: 1040})
	if fw != minWidth("work-docs") || fh != minHeight("work-docs") || fmax {
		t.Fatalf("expected floored to min %dx%d, got %dx%d", minWidth("work-docs"), minHeight("work-docs"), fw, fh)
	}
}
