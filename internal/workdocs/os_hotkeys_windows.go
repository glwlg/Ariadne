//go:build windows

package workdocs

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	hkModAlt      = 0x0001
	hkModControl  = 0x0002
	hkModShift    = 0x0004
	hkModWin      = 0x0008
	hkModNoRepeat = 0x4000

	hkIDPaste      = 9101
	hkIDRestore    = 9102
	hkIDScreenshot = 9103

	wmHotKeyConst = 0x0312
	wmQuitConst   = 0x0012
	wmAppRebind   = 0x8002
)

var (
	procRegisterHotKeyWD     = user32WD.NewProc("RegisterHotKey")
	procUnregisterHotKeyWD   = user32WD.NewProc("UnregisterHotKey")
	procGetMessageWD         = user32WD.NewProc("GetMessageW")
	procPostThreadMessageWD  = user32WD.NewProc("PostThreadMessageW")
	procPeekMessageWD        = user32WD.NewProc("PeekMessageW")
	procGetCurrentThreadIDWD = kernel32WorkDocs.NewProc("GetCurrentThreadId")
)

type hkWinMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	ptX     int32
	ptY     int32
}

// HotkeyBindStatus describes live registration state for one global SafeDesk hotkey.
type HotkeyBindStatus struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Combo         string `json:"combo"`
	Active        bool   `json:"active"`
	ConflictError string `json:"conflictError,omitempty"`
}

// SafeHotkeyCallbacks defines handlers triggered by global SafeDesk hotkeys.
type SafeHotkeyCallbacks struct {
	OnSafePaste   func()
	OnSafeRestore func()
	OnScreenshot  func() // optional (standalone app registers screenshot hotkey; main app uses shell.Manager)
}

// SafeHotkeyManager manages dynamic Win32 RegisterHotKey bindings on a dedicated OS thread.
type SafeHotkeyManager struct {
	mu       sync.RWMutex
	cfg      SafeDeskConfig
	cbs      SafeHotkeyCallbacks
	statuses []HotkeyBindStatus
	threadID uint32
	readyCh  chan struct{}
	closed   bool
}

func StartSafeHotkeyManager(cfg SafeDeskConfig, cbs SafeHotkeyCallbacks) *SafeHotkeyManager {
	m := &SafeHotkeyManager{
		cfg:     normalizeSafeDeskConfig(cfg),
		cbs:     cbs,
		readyCh: make(chan struct{}),
	}
	go m.loop()
	<-m.readyCh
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
	tid := m.threadID
	m.mu.Unlock()
	if tid != 0 {
		procPostThreadMessageWD.Call(uintptr(tid), wmAppRebind, 0, 0)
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
	tid := m.threadID
	m.mu.Unlock()
	if tid != 0 {
		procPostThreadMessageWD.Call(uintptr(tid), wmQuitConst, 0, 0)
	}
}

func (m *SafeHotkeyManager) loop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Ensure thread message queue exists before signalling ready.
	var peek hkWinMsg
	procPeekMessageWD.Call(uintptr(unsafe.Pointer(&peek)), 0, 0, 0, 0)
	tid, _, _ := procGetCurrentThreadIDWD.Call()

	m.mu.Lock()
	m.threadID = uint32(tid)
	m.mu.Unlock()

	m.bindAll()
	close(m.readyCh)

	defer m.unbindAll()
	var msg hkWinMsg
	for {
		ret, _, _ := procGetMessageWD.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			return
		}
		switch msg.message {
		case wmAppRebind:
			m.unbindAll()
			m.bindAll()
		case wmHotKeyConst:
			switch int(msg.wParam) {
			case hkIDPaste:
				if m.cbs.OnSafePaste != nil {
					go m.cbs.OnSafePaste()
				}
			case hkIDRestore:
				if m.cbs.OnSafeRestore != nil {
					go m.cbs.OnSafeRestore()
				}
			case hkIDScreenshot:
				if m.cbs.OnScreenshot != nil {
					go m.cbs.OnScreenshot()
				}
			}
		}
	}
}

func (m *SafeHotkeyManager) unbindAll() {
	procUnregisterHotKeyWD.Call(0, hkIDPaste)
	procUnregisterHotKeyWD.Call(0, hkIDRestore)
	procUnregisterHotKeyWD.Call(0, hkIDScreenshot)
}

func (m *SafeHotkeyManager) bindAll() {
	m.mu.RLock()
	cfg := m.cfg
	hasShot := m.cbs.OnScreenshot != nil
	m.mu.RUnlock()

	var statuses []HotkeyBindStatus
	registerOne := func(id int, keyID, label, combo string, enabled bool) {
		st := HotkeyBindStatus{ID: keyID, Label: label, Combo: combo}
		if !enabled {
			statuses = append(statuses, st)
			return
		}
		mods, vk, err := parseWinHotkeyCombo(combo)
		if err != nil {
			st.ConflictError = err.Error()
			statuses = append(statuses, st)
			return
		}
		r, _, callErr := procRegisterHotKeyWD.Call(0, uintptr(id), uintptr(mods|hkModNoRepeat), uintptr(vk))
		if r == 0 {
			if errno, ok := callErr.(syscall.Errno); ok && errno == 1409 {
				st.ConflictError = "快捷键已被其他程序占用，建议在下方修改组合键"
			} else {
				st.ConflictError = fmt.Sprintf("注册失败: %v", callErr)
			}
		} else {
			st.Active = true
		}
		statuses = append(statuses, st)
	}

	registerOne(hkIDPaste, "safe_paste", "安全粘贴（剪贴板脱敏）", cfg.SafePasteHotkey, cfg.HotkeysEnabled)
	registerOne(hkIDRestore, "safe_restore", "一键还原粘贴", cfg.SafeRestoreHotkey, cfg.HotkeysEnabled)
	if hasShot {
		registerOne(hkIDScreenshot, "screenshot", "自动打码截图", cfg.ScreenshotHotkey, cfg.HotkeysEnabled)
	}

	m.mu.Lock()
	m.statuses = statuses
	m.mu.Unlock()
}

func parseWinHotkeyCombo(combo string) (uint32, uint32, error) {
	parts := strings.Split(strings.TrimSpace(combo), "+")
	if len(parts) < 2 {
		return 0, 0, fmt.Errorf("无效快捷键组合: %s", combo)
	}
	var mods uint32
	var vk uint32
	for _, raw := range parts {
		tok := strings.ToUpper(strings.TrimSpace(raw))
		switch tok {
		case "CTRL", "CONTROL":
			mods |= hkModControl
		case "SHIFT":
			mods |= hkModShift
		case "ALT", "OPTION":
			mods |= hkModAlt
		case "WIN", "SUPER", "CMD", "META":
			mods |= hkModWin
		default:
			if len(tok) == 1 && tok[0] >= 'A' && tok[0] <= 'Z' {
				vk = uint32(tok[0])
			} else if len(tok) == 1 && tok[0] >= '0' && tok[0] <= '9' {
				vk = uint32(tok[0])
			} else if strings.HasPrefix(tok, "F") && len(tok) <= 3 {
				var fn int
				if _, err := fmt.Sscanf(tok, "F%d", &fn); err == nil && fn >= 1 && fn <= 12 {
					vk = uint32(0x70 + fn - 1)
				}
			}
		}
	}
	if mods == 0 || vk == 0 {
		return 0, 0, fmt.Errorf("快捷键需包含修饰键与主按键: %s", combo)
	}
	return mods, vk, nil
}
