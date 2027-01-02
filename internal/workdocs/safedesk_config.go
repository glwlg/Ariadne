package workdocs

import (
	"errors"
	"strings"
)

// SafeMirrorConfig controls the zero-driver user-space Safe Mirror folder and
// built-in `00_AI输出还原区/` auto-rehydration inbox.
type SafeMirrorConfig struct {
	Enabled          bool   `json:"enabled"`
	WorkspaceID      string `json:"workspaceId,omitempty"` // empty = mirror all workspaces
	MirrorRoot       string `json:"mirrorRoot"`            // user-space physical folder path
	AutoRestoreInbox bool   `json:"autoRestoreInbox"`      // watch 00_AI输出还原区/ and emit restored copies
	IncludeImagesOCR bool   `json:"includeImagesOcr"`      // redact images via OCR when available; otherwise skip Fail-Closed
}

// SafeDeskConfig holds the unified configuration for 方寸安全工作台 (hotkeys, OCR,
// screenshot redaction, Explorer context menu, Quick Drop, and Safe Mirror).
// Never contains hardcoded company names, people, or intranet endpoints.
type SafeDeskConfig struct {
	ConfigVersion        int                 `json:"configVersion"`
	SafePasteHotkey      string              `json:"safePasteHotkey"`
	SafeRestoreHotkey    string              `json:"safeRestoreHotkey"`
	ScreenshotHotkey     string              `json:"screenshotHotkey"`
	HotkeysEnabled       bool                `json:"hotkeysEnabled"`
	ScreenshotAutoRedact bool                `json:"screenshotAutoRedact"`
	ContextMenuEnabled   bool                `json:"contextMenuEnabled"`
	QuickDropVisible     bool                `json:"quickDropVisible"`
	OCR                  EnterpriseOCRConfig `json:"ocr"`
	Mirror               SafeMirrorConfig    `json:"mirror"`
}

const currentSafeDeskConfigVersion = 2

func DefaultSafeDeskConfig() SafeDeskConfig {
	return SafeDeskConfig{
		ConfigVersion:        currentSafeDeskConfigVersion,
		SafePasteHotkey:      "Ctrl+Shift+V",
		SafeRestoreHotkey:    "Ctrl+Shift+R",
		ScreenshotHotkey:     "Ctrl+Shift+A",
		HotkeysEnabled:       true,
		ScreenshotAutoRedact: true,
		ContextMenuEnabled:   true,
		QuickDropVisible:     true,
		OCR: EnterpriseOCRConfig{
			Enabled:  false,
			Provider: "openai-compatible",
		},
		Mirror: SafeMirrorConfig{
			Enabled:          false,
			AutoRestoreInbox: true,
			IncludeImagesOCR: false,
		},
	}
}

func normalizeSafeDeskConfig(cfg SafeDeskConfig) SafeDeskConfig {
	def := DefaultSafeDeskConfig()
	// One-time upgrade from v1 where QuickDropVisible defaulted to false: enable by default
	// so users discover the bottom-right corner drop widget and auto-registered context menu.
	if cfg.ConfigVersion < currentSafeDeskConfigVersion {
		cfg.QuickDropVisible = true
		cfg.ContextMenuEnabled = true
		cfg.ConfigVersion = currentSafeDeskConfigVersion
	}
	if strings.TrimSpace(cfg.SafePasteHotkey) == "" {
		cfg.SafePasteHotkey = def.SafePasteHotkey
	}
	if strings.TrimSpace(cfg.SafeRestoreHotkey) == "" {
		cfg.SafeRestoreHotkey = def.SafeRestoreHotkey
	}
	if strings.TrimSpace(cfg.ScreenshotHotkey) == "" {
		cfg.ScreenshotHotkey = def.ScreenshotHotkey
	}
	if strings.TrimSpace(cfg.OCR.Provider) == "" {
		cfg.OCR.Provider = def.OCR.Provider
	}
	cfg.OCR.BaseURL = strings.TrimSpace(cfg.OCR.BaseURL)
	cfg.OCR.Model = strings.TrimSpace(cfg.OCR.Model)
	cfg.OCR.APIKey = strings.TrimSpace(cfg.OCR.APIKey)
	cfg.Mirror.MirrorRoot = strings.TrimSpace(cfg.Mirror.MirrorRoot)
	return cfg
}

// SafeDeskConfig returns a copy of the current unified SafeDesk configuration.
func (s *Service) SafeDeskConfig() SafeDeskConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.safeDeskCfg
}

// UpdateSafeDeskConfig persists SafeDeskConfig and triggers registered runtime hooks
// (OCR service sync, global hotkey rebinding, safe mirror start/stop).
func (s *Service) UpdateSafeDeskConfig(cfg SafeDeskConfig) error {
	cfg = normalizeSafeDeskConfig(cfg)
	storedCfg := cfg
	if s.cipher != nil && storedCfg.OCR.APIKey != "" {
		storedCfg.OCR.APIKey = s.cipher.Encrypt(storedCfg.OCR.APIKey)
	}
	if err := s.persistConfigValue("safe_desk_config", storedCfg); err != nil {
		return err
	}
	s.mu.Lock()
	s.safeDeskCfg = cfg
	cb := s.onSafeDeskCfgChange
	s.mu.Unlock()

	if cb != nil {
		cb(cfg)
	}
	s.syncMirrorRuntimeState()
	s.notifyChange()
	return nil
}

// SetOnSafeDeskConfigChanged registers a listener invoked whenever SafeDeskConfig changes.
func (s *Service) SetOnSafeDeskConfigChanged(fn func(SafeDeskConfig)) {
	s.mu.Lock()
	s.onSafeDeskCfgChange = fn
	cfg := s.safeDeskCfg
	s.mu.Unlock()
	if fn != nil {
		fn(cfg)
	}
}

// ImageRedactorFunc takes raw image bytes (PNG/JPEG/etc.) and returns a newly encoded
// metadata-stripped PNG with sensitive regions visually redacted, plus the count of
// redacted regions. Must fail closed (return non-nil error) if OCR fails or lacks geometry.
type ImageRedactorFunc func(imgBytes []byte) ([]byte, int, error)

// SetImageRedactor wires the shared OCR visual image redaction pipeline into workdocs.
func (s *Service) SetImageRedactor(fn ImageRedactorFunc) {
	s.mu.Lock()
	s.imageRedactor = fn
	s.mu.Unlock()
}

// FindSensitiveSpans exposes the unified redaction detector (company dict + personal dict +
// built-in rules + local ONNX NER) so screenshot and image redaction share one engine.
func (s *Service) FindSensitiveSpans(input string) []RedactionSpan {
	if s == nil || s.redactor == nil {
		return nil
	}
	return s.redactor.FindSensitiveSpans(input)
}

// RedactFilename returns a filesystem-safe filename with sensitive terms replaced.
func (s *Service) RedactFilename(name string) string {
	if s == nil || s.redactor == nil {
		return name
	}
	return s.redactor.RedactFilename(name)
}

// SafePasteText redacts arbitrary clipboard text for global safe-paste hotkeys and logs
// a zero-plaintext compliance record.
func (s *Service) SafePasteText(plain string) (RedactResult, error) {
	if strings.TrimSpace(plain) == "" {
		return RedactResult{}, errors.New("剪贴板为空")
	}
	res := s.RedactText(plain)
	s.recordCompliance("hotkey_paste", "redact_text", "剪贴板文本", res.HitCount, countSpansByCategory(res.Spans), 0, "passed", "全局安全粘贴脱敏")
	return res, nil
}

// SafeRestoreText restores reversible tokens in clipboard text for global restore-paste
// hotkeys while strictly blocking non-rehydratable secret tokens.
func (s *Service) SafeRestoreText(redacted string) (RehydrateResult, error) {
	if strings.TrimSpace(redacted) == "" {
		return RehydrateResult{}, errors.New("剪贴板为空")
	}
	res := s.RehydrateText(redacted)
	reason := "全局一键还原粘贴"
	if res.BlockedSecrets > 0 {
		reason = "全局还原完成（已阻断高危密钥令牌还原）"
	}
	s.recordCompliance("hotkey_restore", "restore_text", "剪贴板文本", res.RestoredCount, nil, 0, "passed", reason)
	return res, nil
}

// VaultStatus returns encryption status and mapping inventory counts.
func (s *Service) VaultStatus() VaultSecurityStatus {
	s.mu.RLock()
	entries := append([]RedactionEntry(nil), s.dictEntries...)
	backend := "local_aes_gcm"
	encrypted := false
	if s.cipher != nil {
		backend = s.cipher.backend
		encrypted = true
	}
	s.mu.RUnlock()

	company, personal := 0, 0
	for _, e := range entries {
		if e.Source == "company" {
			company++
		} else {
			personal++
		}
	}
	s.redactor.mu.RLock()
	runtimeCount := len(s.redactor.modelByPlain)
	s.redactor.mu.RUnlock()

	return VaultSecurityStatus{
		Backend:           backend,
		Encrypted:         encrypted,
		DictEntries:       len(entries),
		CompanyEntries:    company,
		PersonalEntries:   personal,
		RuntimeTokenCount: runtimeCount,
	}
}

// ClearRuntimeTokens wipes session/runtime auto-assigned mappings from SQLite and memory
// while preserving curated company and personal dictionary entries.
func (s *Service) ClearRuntimeTokens() error {
	s.runtimeTokMu.Lock()
	s.runtimeTokPending = nil
	s.runtimeTokMu.Unlock()
	if err := s.clearRuntimeTokensDB(); err != nil {
		return err
	}
	s.redactor.ClearRuntimeTokens()
	s.recordCompliance("vault", "clear_runtime_tokens", "临时映射表", 0, nil, 0, "passed", "已清空运行时临时映射")
	s.notifyChange()
	return nil
}

// RecordScreenshotRedactionEvent records a zero-plaintext compliance audit entry when a
// screenshot is visually redacted via the unified OCR + sensitive dictionary pipeline.
func (s *Service) RecordScreenshotRedactionEvent(redactedRegions int, blockedReason string) {
	if blockedReason != "" {
		s.recordCompliance("screenshot", "blocked", "屏幕截图", 0, nil, 0, "blocked", blockedReason)
		return
	}
	s.recordCompliance("screenshot", "redact_image", "屏幕截图", redactedRegions, map[string]int{"image_ocr": redactedRegions}, 1, "passed", "截图 OCR 视觉精准打码")
}
