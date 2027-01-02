package shell

import (
	"fmt"
	"sync/atomic"
	"testing"
)

type fakeShortcutRegistry struct {
	callbacks map[string]func()
}

func newFakeShortcutRegistry() *fakeShortcutRegistry {
	return &fakeShortcutRegistry{callbacks: map[string]func(){}}
}

func (f *fakeShortcutRegistry) Register(accelerator string, callback func()) error {
	if _, exists := f.callbacks[accelerator]; exists {
		return fmt.Errorf("shortcut already registered")
	}
	f.callbacks[accelerator] = callback
	return nil
}

func (f *fakeShortcutRegistry) Unregister(accelerator string) error {
	if _, exists := f.callbacks[accelerator]; !exists {
		return fmt.Errorf("shortcut is not registered")
	}
	delete(f.callbacks, accelerator)
	return nil
}

func (f *fakeShortcutRegistry) IsRegistered(accelerator string) bool {
	_, exists := f.callbacks[accelerator]
	return exists
}

func TestParseHotkeyAltQ(t *testing.T) {
	spec, err := ParseHotkey("alt+q")
	if err != nil {
		t.Fatal(err)
	}
	if spec.KeyCode != 'Q' || spec.Modifiers&(modAlt|modNoRepeat) != (modAlt|modNoRepeat) {
		t.Fatalf("unexpected Alt+Q spec: %#v", spec)
	}
}

func TestParseHotkeyAltA(t *testing.T) {
	spec, err := ParseHotkey("alt+a")
	if err != nil {
		t.Fatal(err)
	}
	if spec.KeyCode != 'A' || spec.Modifiers&(modAlt|modNoRepeat) != (modAlt|modNoRepeat) {
		t.Fatalf("unexpected Alt+A spec: %#v", spec)
	}
}

func TestParseHotkeyRejectsMissingModifier(t *testing.T) {
	if _, err := ParseHotkey("q"); err == nil {
		t.Fatal("expected hotkey without modifier to fail")
	}
}

func TestParseHotkeySupportsFunctionKeys(t *testing.T) {
	spec, err := ParseHotkey("ctrl+shift+f12")
	if err != nil {
		t.Fatal(err)
	}
	if spec.KeyCode != 0x7B || spec.Modifiers&(modControl|modShift|modNoRepeat) != (modControl|modShift|modNoRepeat) {
		t.Fatalf("unexpected F12 spec: %#v", spec)
	}
}

func TestParseHotkeyAllowsBareFunctionKeys(t *testing.T) {
	spec, err := ParseHotkey("F1")
	if err != nil {
		t.Fatal(err)
	}
	if spec.KeyCode != 0x70 || spec.Modifiers != modNoRepeat || spec.KeyName != "F1" {
		t.Fatalf("unexpected bare F1 spec: %#v", spec)
	}
}

func TestScreenshotHotkeyPressIsConsumedBeforeForegroundDelivery(t *testing.T) {
	order := []string{}
	decision := HandleScreenshotHotkey(ScreenshotHotkeyEvent{
		KeyDown: true,
		Repeat:  false,
		Matches: true,
	}, func() {
		order = append(order, "freeze")
	})
	if !decision.Consume || !decision.Freeze || len(order) != 1 || order[0] != "freeze" {
		t.Fatalf("screenshot keydown must freeze and swallow the key before the menu sees it, got %#v order=%v", decision, order)
	}

	repeat := HandleScreenshotHotkey(ScreenshotHotkeyEvent{
		KeyDown: true,
		Repeat:  true,
		Matches: true,
	}, func() {
		order = append(order, "repeat")
	})
	if !repeat.Consume || repeat.Freeze || len(order) != 1 {
		t.Fatalf("holding the screenshot key must stay swallowed without freezing again, got %#v order=%v", repeat, order)
	}

	release := HandleScreenshotHotkey(ScreenshotHotkeyEvent{
		KeyDown: false,
		Matches: true,
	}, func() {
		order = append(order, "release")
	})
	if !release.Consume || release.Freeze || len(order) != 1 {
		t.Fatalf("screenshot key release must stay swallowed, got %#v order=%v", release, order)
	}

	other := HandleScreenshotHotkey(ScreenshotHotkeyEvent{
		KeyDown: true,
		Matches: false,
	}, func() {
		order = append(order, "other")
	})
	if other.Consume || other.Freeze || len(order) != 1 {
		t.Fatalf("unrelated keys must still reach the foreground window, got %#v order=%v", other, order)
	}
}

func TestManagedGlobalHotkeyUsesRegistryLifecycle(t *testing.T) {
	registry := newFakeShortcutRegistry()
	spec, err := ParseHotkey("ctrl shift f12")
	if err != nil {
		t.Fatal(err)
	}
	fired := false

	registration, err := RegisterManagedGlobalHotkey(registry, spec, func() { fired = true })
	if err != nil {
		t.Fatal(err)
	}
	callback, registered := registry.callbacks["Ctrl+Shift+F12"]
	if !registered {
		t.Fatalf("expected canonical accelerator, got %#v", registry.callbacks)
	}
	callback()
	if !fired {
		t.Fatal("expected registered callback to run")
	}
	if err := registration.Stop(); err != nil {
		t.Fatal(err)
	}
	if registry.IsRegistered("Ctrl+Shift+F12") {
		t.Fatal("expected stopped registration to be removed")
	}
}

func TestParseHotkeySupportsSuperModifier(t *testing.T) {
	spec, err := ParseHotkey("Super+Shift+K")
	if err != nil {
		t.Fatalf("expected Super modifier to parse: %v", err)
	}
	if spec.Modifiers&modWin == 0 || spec.Modifiers&modShift == 0 || spec.KeyName != "K" {
		t.Fatalf("unexpected Super spec: %#v", spec)
	}
	if got := spec.Accelerator(); got != "Shift+Super+K" {
		t.Fatalf("unexpected canonical accelerator: %q", got)
	}
}

func TestEvaluateScreenshotKeyEventRejectsExtraModifiersAndClearsDeadlockOnModifierReleaseFirst(t *testing.T) {
	spec, err := ParseHotkey("alt+a")
	if err != nil {
		t.Fatal(err)
	}
	var down atomic.Bool

	// Ctrl+Alt+A must NOT fire Alt+A (extra non-required modifier pressed).
	extra := evaluateScreenshotKeyEvent(spec, &down, 'A', true, false, modAlt|modControl)
	if extra.Consume || extra.Freeze || down.Load() {
		t.Fatalf("Ctrl+Alt+A must not match Alt+A, got decision=%#v down=%v", extra, down.Load())
	}

	// Exact Alt+A fires and consumes.
	first := evaluateScreenshotKeyEvent(spec, &down, 'A', true, false, modAlt)
	if !first.Consume || !first.Freeze || !down.Load() {
		t.Fatalf("Alt+A keydown must freeze and consume, got decision=%#v down=%v", first, down.Load())
	}

	// Holding Alt+A repeats: consumed without firing again.
	rep := evaluateScreenshotKeyEvent(spec, &down, 'A', true, false, modAlt)
	if !rep.Consume || rep.Freeze {
		t.Fatalf("Alt+A repeat must consume without freezing, got %#v", rep)
	}

	// User releases Alt BEFORE releasing A (pressedMods == 0 on A keyup):
	// down MUST be cleared so subsequent Alt+A never deadlocks!
	relNoMod := evaluateScreenshotKeyEvent(spec, &down, 'A', false, true, 0)
	if down.Load() {
		t.Fatal("A keyup after Alt release must clear down state to prevent deadlock")
	}
	if !relNoMod.Consume || relNoMod.Freeze {
		t.Fatalf("A keyup after armed Alt+A should consume release cleanly, got %#v", relNoMod)
	}

	// Next Alt+A MUST fire again (no deadlock).
	second := evaluateScreenshotKeyEvent(spec, &down, 'A', true, false, modAlt)
	if !second.Consume || !second.Freeze {
		t.Fatalf("second Alt+A press after modifier-first release must fire, got %#v", second)
	}

	// Unrelated keyup of A when not down and without Alt must NOT be consumed.
	down.Store(false)
	unrelatedUp := evaluateScreenshotKeyEvent(spec, &down, 'A', false, true, 0)
	if unrelatedUp.Consume || unrelatedUp.Freeze {
		t.Fatalf("unrelated A keyup should not be consumed, got %#v", unrelatedUp)
	}
}
