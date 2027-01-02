//go:build !windows

package shell

import (
	"fmt"
	"sync"

	"github.com/egoist/mygo"
)

type globalShortcutScreenshotHook struct {
	mu  sync.Mutex
	reg *ManagedHotkeyRegistration
}

func (h *globalShortcutScreenshotHook) stop() {
	if h == nil {
		return
	}
	h.mu.Lock()
	reg := h.reg
	h.reg = nil
	h.mu.Unlock()
	if reg != nil {
		_ = reg.Stop()
	}
}

func (h *globalShortcutScreenshotHook) active() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	reg := h.reg
	h.mu.Unlock()
	return reg != nil && reg.IsRegistered()
}

var screenshotShortcutRegistryFactory = func() shortcutRegistry {
	if !mygo.App.IsReady() {
		return nil
	}
	return mygoShortcutRegistry{mod: mygo.GlobalShortcut}
}

func startScreenshotHotkeyHook(spec HotkeySpec, freeze func()) (screenshotHotkeyHook, error) {
	if freeze == nil {
		freeze = func() {}
	}
	registry := screenshotShortcutRegistryFactory()
	if registry == nil {
		return nil, fmt.Errorf("global shortcut manager is not ready")
	}
	reg, err := RegisterManagedGlobalHotkey(registry, spec, freeze)
	if err != nil {
		return nil, err
	}
	return &globalShortcutScreenshotHook{reg: reg}, nil
}
