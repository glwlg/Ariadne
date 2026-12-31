//go:build !windows

package workdocs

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
	cfg SafeDeskConfig
}

func StartSafeHotkeyManager(cfg SafeDeskConfig, _ SafeHotkeyCallbacks) *SafeHotkeyManager {
	return &SafeHotkeyManager{cfg: normalizeSafeDeskConfig(cfg)}
}

func (m *SafeHotkeyManager) UpdateConfig(cfg SafeDeskConfig) {
	if m != nil {
		m.cfg = normalizeSafeDeskConfig(cfg)
	}
}

func (m *SafeHotkeyManager) Statuses() []HotkeyBindStatus {
	if m == nil {
		return nil
	}
	return []HotkeyBindStatus{
		{ID: "safe_paste", Label: "安全粘贴（剪贴板脱敏）", Combo: m.cfg.SafePasteHotkey, Active: false},
		{ID: "safe_restore", Label: "一键还原粘贴", Combo: m.cfg.SafeRestoreHotkey, Active: false},
	}
}

func (m *SafeHotkeyManager) Close() {}
