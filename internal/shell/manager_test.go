package shell

import "testing"

func TestSecondInstanceLaunchDoesNotOpenWindow(t *testing.T) {
	opened := []string{}
	manager := NewManager("", "", "", func(view string) bool {
		opened = append(opened, view)
		return true
	}, nil, nil)

	manager.handleSecondInstance([]string{"fancun.exe"}, "")
	if len(opened) > 0 {
		t.Fatalf("second instance launch should stay in background, opened %v", opened)
	}
}

func TestManagerUsesRegistryForDynamicGlobalShortcuts(t *testing.T) {
	registry := newFakeShortcutRegistry()
	opened := []string{}
	screenshots := 0
	pins := 0
	screenshotRegistry := newFakeShortcutRegistry()
	manager := NewManager("alt+q", "alt+a", "alt+v", func(view string) bool {
		opened = append(opened, view)
		return true
	}, func() bool {
		screenshots++
		return true
	}, func() bool {
		pins++
		return true
	})
	manager.screenshotHookStarter = func(spec HotkeySpec, freeze func()) (screenshotHotkeyHook, error) {
		reg, err := RegisterManagedGlobalHotkey(screenshotRegistry, spec, freeze)
		if err != nil {
			return nil, err
		}
		return &fakeScreenshotHook{reg: reg}, nil
	}

	manager.attachShortcutRegistry(registry)
	for _, accelerator := range []string{"Alt+Q", "Alt+V"} {
		if !registry.IsRegistered(accelerator) {
			t.Fatalf("expected %s to be registered, got %#v", accelerator, registry.callbacks)
		}
	}
	if registry.IsRegistered("Alt+A") {
		t.Fatal("screenshot hotkey must not use RegisterHotKey, which dismisses an open menu before the screen freezes")
	}
	if status := manager.Status(); !status.ScreenshotHotkeyRegistered {
		t.Fatalf("expected the pre-delivery screenshot hook to be active, got %#v", status)
	}
	registry.callbacks["Alt+Q"]()
	registry.callbacks["Alt+V"]()
	if len(opened) != 1 || opened[0] != "launcher" || screenshots != 0 || pins != 1 {
		t.Fatalf("unexpected shortcut callbacks: opened=%v screenshots=%d pins=%d", opened, screenshots, pins)
	}

	status := manager.ApplyHotkeys("ctrl+q", "ctrl+a", "ctrl+v")
	if !status.GlobalHotkeyRegistered || !status.ScreenshotHotkeyRegistered || !status.PinClipboardHotkeyRegistered {
		t.Fatalf("expected replacement shortcuts to register, got %#v", status)
	}
	for _, accelerator := range []string{"Alt+Q", "Alt+A", "Alt+V"} {
		if registry.IsRegistered(accelerator) {
			t.Fatalf("expected old shortcut %s to be removed", accelerator)
		}
	}
	for _, accelerator := range []string{"Ctrl+Q", "Ctrl+V"} {
		if !registry.IsRegistered(accelerator) {
			t.Fatalf("expected replacement shortcut %s, got %#v", accelerator, registry.callbacks)
		}
	}
	if registry.IsRegistered("Ctrl+A") {
		t.Fatal("replacement screenshot hotkey must stay on the pre-delivery hook")
	}

	if err := manager.Stop(); err != nil {
		t.Fatal(err)
	}
	if len(registry.callbacks) != 0 || len(screenshotRegistry.callbacks) != 0 {
		t.Fatalf("expected shutdown to unregister shortcuts, got toggle=%#v screenshot=%#v", registry.callbacks, screenshotRegistry.callbacks)
	}
}

type fakeScreenshotHook struct {
	reg *ManagedHotkeyRegistration
}

func (f *fakeScreenshotHook) stop() {
	if f.reg != nil {
		_ = f.reg.Stop()
	}
}

func (f *fakeScreenshotHook) active() bool {
	return f.reg != nil && f.reg.IsRegistered()
}

func TestManagerRetriesShortcutRejectedDuringStartup(t *testing.T) {
	registry := newFakeShortcutRegistry()
	manager := NewManager("alt+q", "alt+a", "alt+v", nil, nil, nil)
	manager.attachShortcutRegistry(registry)

	delete(registry.callbacks, "Alt+Q")
	if status := manager.Status(); status.GlobalHotkeyRegistered {
		t.Fatalf("expected registry state to expose rejected startup shortcut, got %#v", status)
	}

	status := manager.RetryHotkeyRegistration()
	if !status.GlobalHotkeyRegistered || !registry.IsRegistered("Alt+Q") {
		t.Fatalf("expected retry to register rejected shortcut, got status=%#v registry=%#v", status, registry.callbacks)
	}
}
