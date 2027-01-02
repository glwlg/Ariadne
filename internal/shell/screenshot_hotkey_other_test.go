//go:build !windows

package shell

import "testing"

func TestScreenshotHotkeyOtherDoesNotReportActiveWhenUnavailable(t *testing.T) {
	spec, err := ParseHotkey("alt+a")
	if err != nil {
		t.Fatal(err)
	}
	hook, err := startScreenshotHotkeyHook(spec, func() {})
	if err == nil {
		t.Fatalf("expected error when mygo app is not ready, got hook=%#v", hook)
	}
	if hook != nil && hook.active() {
		t.Fatal("inactive screenshot hook must never report active()==true")
	}

	var nilHook *globalShortcutScreenshotHook
	if nilHook.active() {
		t.Fatal("nil hook must report active()==false")
	}
	emptyHook := &globalShortcutScreenshotHook{}
	if emptyHook.active() {
		t.Fatal("unregistered hook must report active()==false")
	}
}

func TestScreenshotHotkeyOtherWiresGlobalShortcutRegistryLifecycle(t *testing.T) {
	fakeReg := newFakeShortcutRegistry()
	origFactory := screenshotShortcutRegistryFactory
	screenshotShortcutRegistryFactory = func() shortcutRegistry { return fakeReg }
	t.Cleanup(func() { screenshotShortcutRegistryFactory = origFactory })

	spec, err := ParseHotkey("alt+a")
	if err != nil {
		t.Fatal(err)
	}
	fired := 0
	hook, err := startScreenshotHotkeyHook(spec, func() { fired++ })
	if err != nil {
		t.Fatalf("expected screenshot shortcut registration to succeed: %v", err)
	}
	if !hook.active() {
		t.Fatal("expected active()==true after registration")
	}
	if !fakeReg.IsRegistered("Alt+A") {
		t.Fatalf("expected Alt+A registered, got %#v", fakeReg.callbacks)
	}
	fakeReg.callbacks["Alt+A"]()
	if fired != 1 {
		t.Fatalf("expected callback to fire once, got %d", fired)
	}

	hook.stop()
	if hook.active() {
		t.Fatal("expected active()==false after stop()")
	}
	if fakeReg.IsRegistered("Alt+A") {
		t.Fatal("expected Alt+A unregistered after stop()")
	}
}
