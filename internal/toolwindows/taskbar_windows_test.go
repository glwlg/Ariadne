//go:build windows

package toolwindows

import "testing"

func TestNetworkMiniForegroundHookRefreshesForAnyForegroundWindow(t *testing.T) {
	const hook = uintptr(713)
	called := false
	networkMiniTaskbarForegroundHooks.Store(hook, func() {
		called = true
	})
	defer networkMiniTaskbarForegroundHooks.Delete(hook)

	networkMiniTaskbarForegroundWinEventProc(hook, networkMiniEventSystemForeground, 1, 0, 0, 0, 0)

	if !called {
		t.Fatal("foreground changes should immediately re-raise the Network Mini")
	}
}

func TestOrdinaryTaskbarStyleRestoresOverlappedWindowSemantics(t *testing.T) {
	style := uintptr(twWsVisible | twWsPopup)
	next := ordinaryWindowTaskbarStyle(style)
	if next&uintptr(twWsPopup) != 0 {
		t.Fatalf("ordinary taskbar style should clear WS_POPUP: %#x", next)
	}
	for _, flag := range []struct {
		name string
		bit  uint
	}{
		{name: "WS_VISIBLE", bit: twWsVisible},
		{name: "WS_CAPTION", bit: twWsCaption},
		{name: "WS_SYSMENU", bit: twWsSysMenu},
		{name: "WS_THICKFRAME", bit: twWsThickFrame},
		{name: "WS_MINIMIZEBOX", bit: twWsMinimizeBox},
		{name: "WS_MAXIMIZEBOX", bit: twWsMaximizeBox},
	} {
		if next&uintptr(flag.bit) == 0 {
			t.Fatalf("ordinary taskbar style should include %s: %#x", flag.name, next)
		}
	}
}

func TestOrdinaryTaskbarExStyleUsesAppWindow(t *testing.T) {
	exStyle := uintptr(twWsExToolWindow | twWsExNoActivate | twWsExTopmost)
	next := ordinaryWindowTaskbarExStyle(exStyle)
	if next&uintptr(twWsExAppWindow) == 0 {
		t.Fatalf("ordinary taskbar exstyle should include WS_EX_APPWINDOW: %#x", next)
	}
	for _, flag := range []struct {
		name string
		bit  uint
	}{
		{name: "WS_EX_TOOLWINDOW", bit: twWsExToolWindow},
		{name: "WS_EX_NOACTIVATE", bit: twWsExNoActivate},
		{name: "WS_EX_TOPMOST", bit: twWsExTopmost},
	} {
		if next&uintptr(flag.bit) != 0 {
			t.Fatalf("ordinary taskbar exstyle should clear %s: %#x", flag.name, next)
		}
	}
}

func TestOrdinaryTaskbarSetWindowPosFlagsForceShellRefresh(t *testing.T) {
	flags := ordinaryWindowTaskbarSetWindowPosFlags(true)
	if flags&twSwpShowWindow == 0 {
		t.Fatalf("ordinary taskbar policy should force shell visibility refresh: %#x", flags)
	}
	if flags&twSwpFrameChanged == 0 {
		t.Fatalf("ordinary taskbar policy should report frame changes: %#x", flags)
	}
	if flags&twSwpNoActivate != 0 {
		t.Fatalf("ordinary taskbar policy should not make normal tool windows no-activate: %#x", flags)
	}
}
