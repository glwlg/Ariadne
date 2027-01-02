//go:build !windows

package workdocs

import (
	"fmt"
	"strings"
	"sync"

	"github.com/egoist/mygo"
)

type HotkeyBindStatus struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Combo         string `json:"combo"`
	Active        bool   `json:"active"`
	ConflictError string `json:"conflictError,omitempty"`
}

type SafeHotkeyCallbacks struct {
	OnSafePaste   func()
	OnSafeRestore func()
	OnScreenshot  func()
}

type SafeHotkeyManager struct {
	mu         sync.RWMutex
	cfg        SafeDeskConfig
	cbs        SafeHotkeyCallbacks
	statuses   []HotkeyBindStatus
	registered []string
	closed     bool
}

func StartSafeHotkeyManager(cfg SafeDeskConfig, cbs SafeHotkeyCallbacks) *SafeHotkeyManager {
	m := &SafeHotkeyManager{
		cfg: normalizeSafeDeskConfig(cfg),
		cbs: cbs,
	}
	if mygo.App.IsReady() {
		m.rebind()
	} else {
		m.setInactiveStatuses()
		mygo.App.WhenReady(func() {
			m.rebind()
		})
	}
	return m
}

func (m *SafeHotkeyManager) UpdateConfig(cfg SafeDeskConfig) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.cfg = normalizeSafeDeskConfig(cfg)
	m.mu.Unlock()
	if mygo.App.IsReady() {
		m.rebind()
	} else {
		m.setInactiveStatuses()
	}
}

func (m *SafeHotkeyManager) Statuses() []HotkeyBindStatus {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]HotkeyBindStatus, len(m.statuses))
	copy(out, m.statuses)
	return out
}

func (m *SafeHotkeyManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	accs := append([]string(nil), m.registered...)
	m.registered = nil
	m.mu.Unlock()
	if mygo.App.IsReady() {
		for _, acc := range accs {
			mygo.GlobalShortcut.Unregister(acc)
		}
	}
}

func (m *SafeHotkeyManager) setInactiveStatuses() {
	m.mu.Lock()
	defer m.mu.Unlock()
	statuses := []HotkeyBindStatus{
		{ID: "safe_paste", Label: "安全粘贴（剪贴板脱敏）", Combo: m.cfg.SafePasteHotkey, Active: false},
		{ID: "safe_restore", Label: "一键还原粘贴", Combo: m.cfg.SafeRestoreHotkey, Active: false},
	}
	if m.cbs.OnScreenshot != nil {
		statuses = append(statuses, HotkeyBindStatus{ID: "screenshot", Label: "自动打码截图", Combo: m.cfg.ScreenshotHotkey, Active: false})
	}
	m.statuses = statuses
}

func (m *SafeHotkeyManager) rebind() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	prev := append([]string(nil), m.registered...)
	m.registered = nil
	cfg := m.cfg
	cbs := m.cbs
	m.mu.Unlock()

	for _, acc := range prev {
		mygo.GlobalShortcut.Unregister(acc)
	}

	var registered []string
	var statuses []HotkeyBindStatus

	registerOne := func(keyID, label, combo string, enabled bool, fn func()) {
		st := HotkeyBindStatus{ID: keyID, Label: label, Combo: combo}
		if !enabled || fn == nil {
			statuses = append(statuses, st)
			return
		}
		acc, err := normalizeMyGoAccelerator(combo)
		if err != nil {
			st.ConflictError = err.Error()
			statuses = append(statuses, st)
			return
		}
		if err := mygo.GlobalShortcut.Register(acc, func() { go fn() }); err != nil {
			st.ConflictError = fmt.Sprintf("快捷键注册失败或已被占用: %v", err)
		} else {
			st.Active = true
			registered = append(registered, acc)
		}
		statuses = append(statuses, st)
	}

	registerOne("safe_paste", "安全粘贴（剪贴板脱敏）", cfg.SafePasteHotkey, cfg.HotkeysEnabled, cbs.OnSafePaste)
	registerOne("safe_restore", "一键还原粘贴", cfg.SafeRestoreHotkey, cfg.HotkeysEnabled, cbs.OnSafeRestore)
	if cbs.OnScreenshot != nil {
		registerOne("screenshot", "自动打码截图", cfg.ScreenshotHotkey, cfg.HotkeysEnabled, cbs.OnScreenshot)
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		for _, acc := range registered {
			mygo.GlobalShortcut.Unregister(acc)
		}
		return
	}
	m.registered = registered
	m.statuses = statuses
	m.mu.Unlock()
}

func normalizeMyGoAccelerator(combo string) (string, error) {
	parts := strings.Split(strings.TrimSpace(combo), "+")
	if len(parts) < 2 {
		return "", fmt.Errorf("无效快捷键组合: %s", combo)
	}
	var out []string
	hasMod := false
	hasKey := false
	for _, raw := range parts {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		switch strings.ToUpper(tok) {
		case "CTRL", "CONTROL":
			out = append(out, "Ctrl")
			hasMod = true
		case "CMD", "COMMAND", "SUPER", "WIN", "META":
			out = append(out, "Cmd")
			hasMod = true
		case "CMDORCTRL", "COMMANDORCONTROL":
			out = append(out, "CmdOrCtrl")
			hasMod = true
		case "SHIFT":
			out = append(out, "Shift")
			hasMod = true
		case "ALT", "OPTION":
			out = append(out, "Alt")
			hasMod = true
		default:
			out = append(out, strings.ToUpper(tok))
			hasKey = true
		}
	}
	if !hasMod || !hasKey {
		return "", fmt.Errorf("快捷键需包含修饰键与主按键: %s", combo)
	}
	return strings.Join(out, "+"), nil
}
