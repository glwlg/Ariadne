package shell

import (
	"fmt"
	"strings"
	"sync"

	"github.com/egoist/mygo"
)

const (
	autostartID = "com.glwlg.fancun"
)

type Status struct {
	SingleInstanceConfigured     bool
	TrayConfigured               bool
	GlobalHotkeyRegistered       bool
	GlobalHotkey                 string
	ScreenshotHotkeyRegistered   bool
	ScreenshotHotkey             string
	PinClipboardHotkeyRegistered bool
	PinClipboardHotkey           string
	AutostartSupported           bool
	AutostartEnabled             bool
	AutostartPath                string
	AutostartIdentifier          string
	AutostartValueName           string
	AutostartCommand             string
	AutostartCommandValid        bool
	AutostartHiddenArgPresent    bool
	AutostartNotes               []string
	LastError                    string
}

type mygoShortcutRegistry struct {
	mod *mygo.GlobalShortcutModule
}

func (r mygoShortcutRegistry) Register(accelerator string, callback func()) error {
	if r.mod == nil || !mygo.App.IsReady() {
		return fmt.Errorf("global shortcut manager is unavailable")
	}
	return r.mod.Register(accelerator, callback)
}

func (r mygoShortcutRegistry) Unregister(accelerator string) error {
	if r.mod == nil || !mygo.App.IsReady() {
		return nil
	}
	r.mod.Unregister(accelerator)
	return nil
}

func (r mygoShortcutRegistry) IsRegistered(accelerator string) bool {
	if r.mod == nil || !mygo.App.IsReady() {
		return false
	}
	return r.mod.IsRegistered(accelerator)
}

type Manager struct {
	mu                           sync.RWMutex
	attached                     bool
	tray                         *mygo.Tray
	shortcutRegistry             shortcutRegistry
	toggleHotkey                 *ManagedHotkeyRegistration
	screenshotHotkey             *ManagedHotkeyRegistration
	screenshotHotkeyHook         screenshotHotkeyHook
	screenshotHookStarter        func(HotkeySpec, func()) (screenshotHotkeyHook, error)
	pinClipboardHotkey           *ManagedHotkeyRegistration
	toggleHotkeyText             string
	screenshotHotkeyText         string
	pinClipboardHotkeyText       string
	singleInstanceConfigured     bool
	trayConfigured               bool
	globalHotkeyRegistered       bool
	screenshotHotkeyRegistered   bool
	pinClipboardHotkeyRegistered bool
	quitting                     bool
	lastError                    string
	toolOpener                   func(string) bool
	screenshotOpener             func() bool
	pinClipboardOpener           func() bool
	secondInstanceHandler        func([]string, string)
	quitFn                       func()
}

func NewManager(toggleHotkeyText string, screenshotHotkeyText string, pinClipboardHotkeyText string, toolOpener func(string) bool, screenshotOpener func() bool, pinClipboardOpener func() bool) *Manager {
	return &Manager{
		toggleHotkeyText:       normalizeHotkeyText(toggleHotkeyText, "alt+q"),
		screenshotHotkeyText:   normalizeHotkeyText(screenshotHotkeyText, "alt+a"),
		pinClipboardHotkeyText: normalizeHotkeyText(pinClipboardHotkeyText, "alt+v"),
		toolOpener:             toolOpener,
		screenshotOpener:       screenshotOpener,
		pinClipboardOpener:     pinClipboardOpener,
	}
}

// ConfigureSingleInstance acquires the MyGo single-instance lock before App.Run.
// Returns true if this process owns the lock, or false if another instance is already running.
func (m *Manager) ConfigureSingleInstance() bool {
	m.mu.Lock()
	m.singleInstanceConfigured = true
	m.mu.Unlock()
	if !mygo.App.RequestSingleInstanceLock() {
		return false
	}
	mygo.App.OnSecondInstance(m.handleSecondInstance)
	return true
}

// AttachSingleInstance binds second-instance routing after the caller has already
// acquired mygo.App.RequestSingleInstanceLock() early during startup.
func (m *Manager) AttachSingleInstance() {
	m.mu.Lock()
	m.singleInstanceConfigured = true
	m.mu.Unlock()
	mygo.App.OnSecondInstance(m.handleSecondInstance)
}

func (m *Manager) SetSecondInstanceHandler(fn func(args []string, cwd string)) {
	m.mu.Lock()
	m.secondInstanceHandler = fn
	m.mu.Unlock()
}

func (m *Manager) handleSecondInstance(args []string, cwd string) {
	m.mu.RLock()
	handler := m.secondInstanceHandler
	m.mu.RUnlock()
	if handler != nil {
		handler(args, cwd)
	}
}

func (m *Manager) Attach(icon []byte) {
	m.mu.Lock()
	m.attached = true
	m.mu.Unlock()

	m.configureTray(icon)
	m.attachShortcutRegistry(mygoShortcutRegistry{mod: mygo.GlobalShortcut})
}

func (m *Manager) attachShortcutRegistry(registry shortcutRegistry) {
	m.mu.Lock()
	m.shortcutRegistry = registry
	m.mu.Unlock()
	m.registerHotkeys()
}

func (m *Manager) ShowLauncher() {
	m.openView("launcher")
}

func (m *Manager) OpenSettings() {
	m.openView("settings")
}

func (m *Manager) Stop() error {
	m.mu.Lock()
	toggleHotkey := m.toggleHotkey
	screenshotHotkey := m.screenshotHotkey
	screenshotHotkeyHook := m.screenshotHotkeyHook
	pinClipboardHotkey := m.pinClipboardHotkey
	tray := m.tray
	m.toggleHotkey = nil
	m.screenshotHotkey = nil
	m.screenshotHotkeyHook = nil
	m.pinClipboardHotkey = nil
	m.tray = nil
	m.trayConfigured = false
	m.globalHotkeyRegistered = false
	m.screenshotHotkeyRegistered = false
	m.pinClipboardHotkeyRegistered = false
	m.mu.Unlock()

	if tray != nil {
		tray.Destroy()
	}
	if screenshotHotkeyHook != nil {
		screenshotHotkeyHook.stop()
	}
	return stopHotkeys(toggleHotkey, screenshotHotkey, pinClipboardHotkey)
}

func stopHotkeys(registrations ...*ManagedHotkeyRegistration) error {
	var firstErr error
	for _, registration := range registrations {
		if registration == nil {
			continue
		}
		if err := registration.Stop(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (m *Manager) RetryHotkeyRegistration() Status {
	m.mu.Lock()
	m.globalHotkeyRegistered = m.toggleHotkey != nil && m.toggleHotkey.IsRegistered()
	m.screenshotHotkeyRegistered = m.screenshotHotkeyHook != nil && m.screenshotHotkeyHook.active()
	m.pinClipboardHotkeyRegistered = m.pinClipboardHotkey != nil && m.pinClipboardHotkey.IsRegistered()
	retryToggle := !m.globalHotkeyRegistered
	retryScreenshot := !m.screenshotHotkeyRegistered
	retryPinClipboard := !m.pinClipboardHotkeyRegistered
	if !retryToggle && !retryScreenshot && !retryPinClipboard {
		m.mu.Unlock()
		return m.Status()
	}
	var toggleHotkey *ManagedHotkeyRegistration
	var screenshotHook screenshotHotkeyHook
	var pinClipboardHotkey *ManagedHotkeyRegistration
	if retryToggle {
		toggleHotkey = m.toggleHotkey
		m.toggleHotkey = nil
		m.globalHotkeyRegistered = false
	}
	if retryScreenshot {
		screenshotHook = m.screenshotHotkeyHook
		m.screenshotHotkeyHook = nil
		m.screenshotHotkeyRegistered = false
	}
	if retryPinClipboard {
		pinClipboardHotkey = m.pinClipboardHotkey
		m.pinClipboardHotkey = nil
		m.pinClipboardHotkeyRegistered = false
	}
	m.mu.Unlock()

	if retryToggle {
		_ = stopHotkeys(toggleHotkey)
		m.registerToggleHotkey()
	}
	if retryScreenshot {
		if screenshotHook != nil {
			screenshotHook.stop()
		}
		m.registerScreenshotHotkey()
	}
	if retryPinClipboard {
		_ = stopHotkeys(pinClipboardHotkey)
		m.registerPinClipboardHotkey()
	}
	return m.Status()
}

func (m *Manager) ApplyHotkeys(toggleHotkeyText string, screenshotHotkeyText string, pinClipboardHotkeyText string) Status {
	toggleHotkeyText = normalizeHotkeyText(toggleHotkeyText, "alt+q")
	screenshotHotkeyText = normalizeHotkeyText(screenshotHotkeyText, "alt+a")
	pinClipboardHotkeyText = normalizeHotkeyText(pinClipboardHotkeyText, "alt+v")

	m.mu.Lock()
	if strings.EqualFold(m.toggleHotkeyText, toggleHotkeyText) && strings.EqualFold(m.screenshotHotkeyText, screenshotHotkeyText) && strings.EqualFold(m.pinClipboardHotkeyText, pinClipboardHotkeyText) {
		m.mu.Unlock()
		return m.Status()
	}
	toggleHotkey := m.toggleHotkey
	screenshotHook := m.screenshotHotkeyHook
	pinClipboardHotkey := m.pinClipboardHotkey
	m.toggleHotkey = nil
	m.screenshotHotkey = nil
	m.screenshotHotkeyHook = nil
	m.pinClipboardHotkey = nil
	m.toggleHotkeyText = toggleHotkeyText
	m.screenshotHotkeyText = screenshotHotkeyText
	m.pinClipboardHotkeyText = pinClipboardHotkeyText
	m.globalHotkeyRegistered = false
	m.screenshotHotkeyRegistered = false
	m.pinClipboardHotkeyRegistered = false
	m.mu.Unlock()

	if screenshotHook != nil {
		screenshotHook.stop()
	}
	_ = stopHotkeys(toggleHotkey, pinClipboardHotkey)
	m.registerHotkeys()
	return m.Status()
}

func (m *Manager) Quit() {
	m.mu.Lock()
	m.quitting = true
	quitFn := m.quitFn
	attached := m.attached
	m.mu.Unlock()
	if quitFn != nil {
		_ = m.Stop()
		quitFn()
		return
	}
	if attached && mygo.App.IsReady() {
		mygo.App.Quit()
		return
	}
	_ = m.Stop()
}

func (m *Manager) ApplyAutostart(enabled bool) error {
	if err := setAutostartEnabled(autostartID, enabled); err != nil {
		m.setError(fmt.Sprintf("autostart: %v", err))
		return err
	}
	return nil
}

func (m *Manager) Status() Status {
	m.mu.RLock()
	globalHotkeyRegistered := m.toggleHotkey != nil && m.toggleHotkey.IsRegistered()
	screenshotHotkeyRegistered := m.screenshotHotkeyHook != nil && m.screenshotHotkeyHook.active()
	pinClipboardHotkeyRegistered := m.pinClipboardHotkey != nil && m.pinClipboardHotkey.IsRegistered()
	status := Status{
		SingleInstanceConfigured:     m.singleInstanceConfigured,
		TrayConfigured:               m.trayConfigured,
		GlobalHotkeyRegistered:       globalHotkeyRegistered,
		GlobalHotkey:                 m.toggleHotkeyText,
		ScreenshotHotkeyRegistered:   screenshotHotkeyRegistered,
		ScreenshotHotkey:             m.screenshotHotkeyText,
		PinClipboardHotkeyRegistered: pinClipboardHotkeyRegistered,
		PinClipboardHotkey:           m.pinClipboardHotkeyText,
		AutostartIdentifier:          autostartID,
		LastError:                    m.lastError,
	}
	m.mu.RUnlock()

	autostart, err := queryAutostartStatus(autostartID)
	if err == nil {
		status.AutostartSupported = autostart.Supported
		status.AutostartEnabled = autostart.Enabled
		status.AutostartPath = autostart.Path
		if autostart.Supported && autostart.Enabled {
			audit := auditAutostartRegistration(autostartID, autostart.Path)
			status.AutostartValueName = audit.ValueName
			status.AutostartCommand = audit.Command
			status.AutostartCommandValid = audit.CommandValid
			status.AutostartHiddenArgPresent = audit.HiddenArgPresent
			status.AutostartNotes = audit.Notes
		}
	} else if status.LastError == "" {
		status.LastError = "autostart status: " + err.Error()
	}
	return status
}

func (m *Manager) configureTray(icon []byte) {
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "打开启动器", Click: func(*mygo.MenuItem, *mygo.Window) { m.ShowLauncher() }},
		{Label: "工作文档", Click: func(*mygo.MenuItem, *mygo.Window) { m.openView("work-docs") }},
		{Label: "记事本", Click: func(*mygo.MenuItem, *mygo.Window) { m.openView("notepad") }},
		{Label: "极速看图", Click: func(*mygo.MenuItem, *mygo.Window) { m.openView("image-viewer") }},
		{Label: "磁盘雷达", Click: func(*mygo.MenuItem, *mygo.Window) { m.openView("disk-radar") }},
		{Label: "剪贴板历史", Click: func(*mygo.MenuItem, *mygo.Window) { m.openView("clipboard") }},
		{Label: "截图历史", Click: func(*mygo.MenuItem, *mygo.Window) { m.openView("capture") }},
		{Label: "API 测试", Click: func(*mygo.MenuItem, *mygo.Window) { m.openView("api-testing") }},
		{Label: "Hosts 管理", Click: func(*mygo.MenuItem, *mygo.Window) { m.openView("hosts") }},
		{Label: "iPhone 投屏", Click: func(*mygo.MenuItem, *mygo.Window) { m.openView("airplay") }},
		{Label: "网络监控", Click: func(*mygo.MenuItem, *mygo.Window) { m.openView("network-monitor") }},
		{Label: "网速小窗", Click: func(*mygo.MenuItem, *mygo.Window) { m.openView("network-mini") }},
		{Label: "JSON 对比", Click: func(*mygo.MenuItem, *mygo.Window) { m.openView("json-compare") }},
		{Label: "工作流", Click: func(*mygo.MenuItem, *mygo.Window) { m.openView("workflow") }},
		{Label: "设置", Click: func(*mygo.MenuItem, *mygo.Window) { m.OpenSettings() }},
		mygo.Separator(),
		{Label: "退出 Fancun", Click: func(*mygo.MenuItem, *mygo.Window) { m.Quit() }},
	})

	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:      autostartID,
		Icon:    icon,
		ToolTip: "Fancun",
		Menu:    menu,
	})
	if err != nil {
		m.setError(fmt.Sprintf("tray: %v", err))
		return
	}
	tray.OnClick(func() { m.openView("launcher") })

	m.mu.Lock()
	m.tray = tray
	m.trayConfigured = true
	m.mu.Unlock()
}

func (m *Manager) registerHotkeys() {
	m.registerToggleHotkey()
	m.registerScreenshotHotkey()
	m.registerPinClipboardHotkey()
}

func (m *Manager) registerToggleHotkey() {
	spec, err := ParseHotkey(m.currentToggleHotkeyText())
	if err != nil {
		m.setError(err.Error())
		return
	}
	registration, err := RegisterManagedGlobalHotkey(m.currentShortcutRegistry(), spec, func() {
		m.ShowLauncher()
	})
	if err != nil {
		m.mu.Lock()
		m.globalHotkeyRegistered = false
		m.lastError = err.Error()
		m.mu.Unlock()
		return
	}

	m.mu.Lock()
	m.toggleHotkey = registration
	m.globalHotkeyRegistered = true
	if m.screenshotHotkeyRegistered && m.pinClipboardHotkeyRegistered {
		m.lastError = ""
	}
	m.mu.Unlock()
}

func (m *Manager) registerScreenshotHotkey() {
	spec, err := ParseHotkey(m.currentScreenshotHotkeyText())
	if err != nil {
		m.setError(err.Error())
		return
	}
	m.mu.RLock()
	starter := m.screenshotHookStarter
	m.mu.RUnlock()
	if starter == nil {
		starter = startScreenshotHotkeyHook
	}
	hook, err := starter(spec, func() {
		m.openScreenshot()
	})
	if err != nil {
		m.mu.Lock()
		m.screenshotHotkeyRegistered = false
		m.lastError = err.Error()
		m.mu.Unlock()
		return
	}

	m.mu.Lock()
	m.screenshotHotkeyHook = hook
	m.screenshotHotkeyRegistered = true
	if m.globalHotkeyRegistered && m.pinClipboardHotkeyRegistered {
		m.lastError = ""
	}
	m.mu.Unlock()
}

func (m *Manager) registerPinClipboardHotkey() {
	spec, err := ParseHotkey(m.currentPinClipboardHotkeyText())
	if err != nil {
		m.setError(err.Error())
		return
	}
	registration, err := RegisterManagedGlobalHotkey(m.currentShortcutRegistry(), spec, func() {
		m.openPinClipboard()
	})
	if err != nil {
		m.mu.Lock()
		m.pinClipboardHotkeyRegistered = false
		m.lastError = err.Error()
		m.mu.Unlock()
		return
	}

	m.mu.Lock()
	m.pinClipboardHotkey = registration
	m.pinClipboardHotkeyRegistered = true
	if m.globalHotkeyRegistered && m.screenshotHotkeyRegistered {
		m.lastError = ""
	}
	m.mu.Unlock()
}

func (m *Manager) currentToggleHotkeyText() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.toggleHotkeyText
}

func (m *Manager) currentShortcutRegistry() shortcutRegistry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.shortcutRegistry
}

func (m *Manager) currentScreenshotHotkeyText() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.screenshotHotkeyText
}

func (m *Manager) currentPinClipboardHotkeyText() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.pinClipboardHotkeyText
}

func (m *Manager) openScreenshot() {
	m.mu.RLock()
	opener := m.screenshotOpener
	m.mu.RUnlock()
	if opener == nil {
		return
	}
	if !opener() {
		m.setError("screenshot overlay did not open")
	}
}

func (m *Manager) openPinClipboard() {
	m.mu.RLock()
	opener := m.pinClipboardOpener
	m.mu.RUnlock()
	if opener == nil {
		return
	}
	if !opener() {
		m.setError("pin clipboard did not open")
	}
}

func (m *Manager) openView(view string) {
	if m.toolOpener != nil {
		m.toolOpener(view)
	}
}

func (m *Manager) setError(message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastError = message
}

func normalizeHotkeyText(value string, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	return value
}
