package toolwindows

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"fancun/assets"
	"fancun/internal/appdb"
	"fancun/internal/launcherwindow"
	"fancun/internal/networkmonitor"
	"fancun/internal/toolregistry"
	"fancun/internal/windowidentity"

	"github.com/egoist/mygo"
)

const (
	launcherWindowName       = "tool-launcher"
	launcherShowFocusGrace   = 220 * time.Millisecond
	launcherResizeFocusGrace = 180 * time.Millisecond
	launcherBlurSettleDelay  = 50 * time.Millisecond
	networkMiniView          = "network-mini"
	networkMiniDefaultAnchor = "taskbar-left"
	networkMiniMargin        = 6
	networkMiniFillRatio     = 82
	networkMiniLayerRefresh  = 30 * time.Second
	networkMiniLayerWatch    = 500 * time.Millisecond
	nativeNetworkMiniWatch   = time.Second
)

var (
	networkMiniDefinition, _ = toolregistry.Lookup(networkMiniView)
	networkMiniWidth         = networkMiniDefinition.Width
	networkMiniHeight        = networkMiniDefinition.Height
)

type OpenResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	View    string `json:"view,omitempty"`
}

type NetworkMiniStatus struct {
	Anchor             string                    `json:"anchor"`
	ScreenMode         string                    `json:"screenMode"`
	ScreenID           string                    `json:"screenId,omitempty"`
	ActiveScreenID     string                    `json:"activeScreenId,omitempty"`
	ScreenName         string                    `json:"screenName,omitempty"`
	ScreenLabel        string                    `json:"screenLabel,omitempty"`
	ScreenCount        int                       `json:"screenCount"`
	Screens            []NetworkMiniScreenStatus `json:"screens,omitempty"`
	AutoHideFullscreen bool                      `json:"autoHideFullscreen"`
	FullscreenActive   bool                      `json:"fullscreenActive"`
	AutoHidden         bool                      `json:"autoHidden"`
	Visible            bool                      `json:"visible"`
	Locked             bool                      `json:"locked"`
	ConfigPath         string                    `json:"configPath,omitempty"`
	LastError          string                    `json:"lastError,omitempty"`
}

type NetworkMiniScreenStatus struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Primary    bool   `json:"primary"`
	X          int    `json:"x"`
	Y          int    `json:"y"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	WorkX      int    `json:"workX"`
	WorkY      int    `json:"workY"`
	WorkWidth  int    `json:"workWidth"`
	WorkHeight int    `json:"workHeight"`
}

type screenInfo struct {
	ID               string
	Name             string
	IsPrimary        bool
	Bounds           mygo.Rectangle
	WorkArea         mygo.Rectangle
	PhysicalBounds   mygo.Rectangle
	PhysicalWorkArea mygo.Rectangle
	ScaleFactor      float64
}

type windowPlacementKind int

const (
	placementCentered windowPlacementKind = iota
	placementXY
)

type networkMiniConfig struct {
	Anchor             string `json:"anchor"`
	ScreenMode         string `json:"screenMode,omitempty"`
	ScreenID           string `json:"screenId,omitempty"`
	AutoHideFullscreen bool   `json:"autoHideFullscreen"`
	Visible            bool   `json:"visible,omitempty"`
}

type FullscreenDetector func() (bool, error)

type LauncherHost struct {
	CreateWindow func(hidden bool) *mygo.Window
	OnShow       func(reset bool)
	OnHide       func()
}

type ToolWindowContentFactory func(view string) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func(), ok bool)

type Service struct {
	mu                   sync.RWMutex
	attached             bool
	launcherHost         LauncherHost
	launcherWindow       *mygo.Window
	toolContentFactory   ToolWindowContentFactory
	toolRefreshers       map[string]func()
	toolCleanups         map[string]func()
	toolWindows          map[string]*mygo.Window
	openMuMap            map[string]*sync.Mutex
	restorableOpenViews  map[string]bool
	windowSizes          map[string]WindowSizeState
	windowSizeTimers     map[string]*time.Timer
	restoreOpenFn        func(view string) error
	memoryReclaimTimer   *time.Timer
	windowIcon           []byte
	networkMiniPath      string
	networkMiniConfig    networkMiniConfig
	fullscreenDetector   FullscreenDetector
	fullscreenActive     bool
	networkMiniHidden    bool
	networkMiniError     string
	monitorStop          chan struct{}
	monitorDone          chan struct{}
	networkMiniLayerAt   time.Time
	networkMiniLayout    string
	captureFocusPaused   bool
	captureMiniHidden    bool
	nativeMiniMu         sync.Mutex
	nativeMiniRenderer   nativeNetworkMini
	nativeMiniSnapshot   func() networkmonitor.TrafficSnapshot
	nativeMiniTraffic    networkmonitor.TrafficSnapshot
	nativeMiniSampleAt   time.Time
	nativeMiniWasVisible bool
	launcherInitMu       sync.Mutex
	launcherPrevHWND     uintptr
	launcherShownAt      time.Time
	launcherResizeAt     time.Time
	launcherStopping     bool
	launcherBlurTimer    *time.Timer
	launcherBlurToken    uint64
	launcherNow          func() time.Time
	captureForegroundFn  func() uintptr
	restoreForegroundFn  func(uintptr)
	launcherForegroundFn func(*mygo.Window) bool
	windowHWNDGetter     func(*mygo.Window) uintptr
}

func NewService() *Service {
	return NewServiceWithOptions(defaultNetworkMiniConfigPath(), defaultFullscreenDetector)
}

func NewServiceWithOptions(networkMiniPath string, detector FullscreenDetector) *Service {
	if detector == nil {
		detector = func() (bool, error) { return false, nil }
	}
	service := &Service{
		networkMiniPath:      networkMiniPath,
		networkMiniConfig:    defaultNetworkMiniConfig(),
		fullscreenDetector:   detector,
		toolRefreshers:       make(map[string]func()),
		toolCleanups:         make(map[string]func()),
		toolWindows:          make(map[string]*mygo.Window),
		openMuMap:            make(map[string]*sync.Mutex),
		restorableOpenViews:  make(map[string]bool),
		windowSizes:          make(map[string]WindowSizeState),
		windowSizeTimers:     make(map[string]*time.Timer),
		launcherNow:          time.Now,
		captureForegroundFn:  captureForegroundWindowHWND,
		restoreForegroundFn:  restoreForegroundWindowHWND,
		launcherForegroundFn: isLauncherOrChildForeground,
		windowHWNDGetter:     windowHWND,
	}
	service.loadNetworkMiniConfig()
	service.loadRestorableOpenViews()
	service.loadWindowSizes()
	return service
}

func (s *Service) Attach() {
	s.mu.Lock()
	s.attached = true
	s.startNetworkMiniMonitorLocked()
	restoreNetworkMini := s.networkMiniConfig.Visible
	restoreViews := s.restorableViewsToRestoreLocked()
	s.mu.Unlock()
	if restoreNetworkMini {
		s.restoreVisibleNetworkMiniAfterStartup()
	}
	if len(restoreViews) > 0 {
		s.restoreOpenToolWindowsAfterStartup(restoreViews)
	}
}

func (s *Service) SetCaptureFocusSuspended(suspended bool) {
	s.mu.Lock()
	s.captureFocusPaused = suspended
	s.mu.Unlock()
	if s.usesNativeNetworkMini() {
		_ = s.syncNativeNetworkMini()
		return
	}
	if suspended {
		s.hideNetworkMiniForCapture()
		return
	}
	s.restoreNetworkMiniAfterCapture()
}

func (s *Service) hideNetworkMiniForCapture() {
	window, ok := s.networkMiniWindow()
	if !ok {
		return
	}
	s.mu.Lock()
	wasHidden := s.networkMiniHidden
	s.mu.Unlock()
	if window.IsVisible() {
		window.Hide()
		s.mu.Lock()
		s.captureMiniHidden = true
		s.networkMiniHidden = true
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	s.captureMiniHidden = wasHidden
	s.mu.Unlock()
}

func (s *Service) restoreNetworkMiniAfterCapture() {
	s.mu.Lock()
	shouldRestore := s.captureMiniHidden
	s.captureMiniHidden = false
	s.networkMiniHidden = false
	s.mu.Unlock()
	if !shouldRestore {
		return
	}
	window, ok := s.networkMiniWindow()
	if !ok {
		return
	}
	s.applyNetworkMiniPlacement(window)
	window.SetAlwaysOnTop(true)
	window.Show()
	s.refreshNetworkMiniTaskbarLayerNow()
}

func (s *Service) captureFocusSuspended() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.captureFocusPaused
}

func (s *Service) SetWindowIcon(icon []byte) {
	s.mu.Lock()
	if len(icon) == 0 {
		s.windowIcon = nil
	} else {
		s.windowIcon = append([]byte(nil), icon...)
	}
	s.mu.Unlock()
}

func (s *Service) SetLauncherHost(host LauncherHost) {
	s.mu.Lock()
	s.launcherHost = host
	s.mu.Unlock()
}

func (s *Service) SetToolWindowContentFactory(factory ToolWindowContentFactory) {
	s.mu.Lock()
	s.toolContentFactory = factory
	if s.toolRefreshers == nil {
		s.toolRefreshers = make(map[string]func())
	}
	if s.toolCleanups == nil {
		s.toolCleanups = make(map[string]func())
	}
	s.mu.Unlock()
}

func (s *Service) NoteLauncherResize() {
	s.noteLauncherResize()
}

func (s *Service) HideLauncher(restoreFocus bool) {
	s.mu.RLock()
	existing := s.launcherWindow
	s.mu.RUnlock()
	if existing != nil && !existing.IsDestroyed() {
		s.hideLauncherWindow(existing, restoreFocus)
	}
}

func (s *Service) Open(view string) OpenResult {
	view = normalizeView(view)
	if view == "" {
		return OpenResult{OK: false, Message: "未知工具窗口"}
	}
	if err := s.open(view); err != nil {
		return OpenResult{OK: false, Message: err.Error(), View: view}
	}
	return OpenResult{OK: true, Message: toolTitle(view) + " 已打开", View: view}
}

func WarmLauncher(service *Service) {
	if service == nil {
		return
	}
	service.warmLauncher()
}

func (s *Service) warmLauncher() {
	s.launcherInitMu.Lock()
	defer s.launcherInitMu.Unlock()

	s.mu.RLock()
	attached := s.attached
	stopping := s.launcherStopping
	existing := s.launcherWindow
	s.mu.RUnlock()
	if !attached || stopping {
		return
	}
	if existing != nil && !existing.IsDestroyed() {
		return
	}
	window := s.createLauncherWindow(true)
	if window != nil {
		window.Hide()
	}
}

func (s *Service) ShowLauncher() OpenResult {
	s.launcherInitMu.Lock()
	defer s.launcherInitMu.Unlock()

	s.mu.RLock()
	attached := s.attached
	stopping := s.launcherStopping
	existing := s.launcherWindow
	s.mu.RUnlock()
	if !attached || stopping {
		return OpenResult{OK: false, Message: "Fancun 窗口服务尚未就绪", View: "launcher"}
	}
	if existing != nil && !existing.IsDestroyed() {
		if shouldToggleHideLauncher(existing.IsVisible(), existing.IsFocused(), s.isLauncherForeground(existing)) {
			s.hideLauncherWindow(existing, true)
			return OpenResult{OK: true, Message: "启动器已隐藏", View: "launcher"}
		}
		s.captureAndNoteLauncherShown(existing)
		existing.Restore()
		existing.SetAlwaysOnTop(false)
		launcherwindow.ApplyPlacement(existing, primaryMyGoDisplay())
		existing.Show()
		existing.Focus()
		s.notifyLauncherShown(existing, false)
		return OpenResult{OK: true, Message: "启动器已打开", View: "launcher"}
	}

	s.captureAndNoteLauncherShown(nil)
	window := s.createLauncherWindow(false)
	if window == nil {
		return OpenResult{OK: false, Message: "启动器窗口宿主尚未就绪", View: "launcher"}
	}
	launcherwindow.ApplyCollapsed(window, primaryMyGoDisplay())
	window.Show()
	window.Focus()
	s.notifyLauncherShown(window, false)
	return OpenResult{OK: true, Message: "启动器已打开", View: "launcher"}
}

func (s *Service) createLauncherWindow(hidden bool) *mygo.Window {
	s.mu.RLock()
	customCreate := s.launcherHost.CreateWindow
	s.mu.RUnlock()
	if customCreate == nil {
		return nil
	}
	window := customCreate(hidden)
	if window == nil {
		return nil
	}
	s.mu.Lock()
	s.launcherWindow = window
	s.mu.Unlock()
	s.bindLauncherHooks(window)
	return window
}

func primaryMyGoDisplay() mygo.Display {
	if !mygo.App.IsReady() {
		return mygo.Display{}
	}
	return mygo.Screen.PrimaryDisplay()
}

func (s *Service) bindLauncherHooks(window *mygo.Window) {
	if window == nil {
		return
	}
	window.OnClose(func(event *mygo.CloseEvent) {
		if s.isLauncherStopping() {
			return
		}
		event.PreventDefault()
		s.hideLauncherWindow(window, true)
	})
	window.OnClosed(func() {
		s.mu.Lock()
		if s.launcherWindow == window {
			s.launcherWindow = nil
		}
		s.mu.Unlock()
	})
	window.OnResize(func() {
		s.noteLauncherResize()
	})
	window.OnFocus(func() {
		s.cancelLauncherBlurTimer()
	})
	window.OnBlur(func() {
		s.scheduleLauncherBlurCheck(window)
	})
	window.OnHide(func() {
		s.handleLauncherHidden()
	})
}

func shouldToggleHideLauncher(visible bool, focused bool, isForeground bool) bool {
	return visible && (focused || isForeground)
}

func (s *Service) now() time.Time {
	if s.launcherNow != nil {
		return s.launcherNow()
	}
	return time.Now()
}

func (s *Service) captureForeground() uintptr {
	if s.captureForegroundFn != nil {
		return s.captureForegroundFn()
	}
	return captureForegroundWindowHWND()
}

func (s *Service) restoreForeground(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	if s.restoreForegroundFn != nil {
		s.restoreForegroundFn(hwnd)
		return
	}
	restoreForegroundWindowHWND(hwnd)
}

func (s *Service) isLauncherForeground(window *mygo.Window) bool {
	if window == nil {
		return false
	}
	if s.launcherForegroundFn != nil {
		return s.launcherForegroundFn(window)
	}
	return isLauncherOrChildForeground(window)
}

func (s *Service) windowHWND(window *mygo.Window) uintptr {
	if window == nil {
		return 0
	}
	if s.windowHWNDGetter != nil {
		return s.windowHWNDGetter(window)
	}
	return windowHWND(window)
}

func (s *Service) captureAndNoteLauncherShown(existing *mygo.Window) {
	launcherHWND := s.windowHWND(existing)
	fg := s.captureForeground()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelLauncherBlurTimerLocked()
	s.launcherShownAt = s.now()
	if fg != 0 && fg != launcherHWND {
		s.launcherPrevHWND = fg
	}
}

func (s *Service) clearLauncherPrevHWND() {
	s.mu.Lock()
	s.launcherPrevHWND = 0
	s.cancelLauncherBlurTimerLocked()
	s.mu.Unlock()
}

func (s *Service) noteLauncherResize() {
	s.mu.Lock()
	s.launcherResizeAt = s.now()
	s.mu.Unlock()
}

func (s *Service) isLauncherStopping() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.launcherStopping
}

func (s *Service) cancelLauncherBlurTimer() {
	s.mu.Lock()
	s.cancelLauncherBlurTimerLocked()
	s.mu.Unlock()
}

func (s *Service) cancelLauncherBlurTimerLocked() {
	s.launcherBlurToken++
	if s.launcherBlurTimer != nil {
		s.launcherBlurTimer.Stop()
		s.launcherBlurTimer = nil
	}
}

func (s *Service) launcherRemainingGraceLocked(now time.Time) time.Duration {
	var remaining time.Duration
	if !s.launcherShownAt.IsZero() {
		if d := s.launcherShownAt.Add(launcherShowFocusGrace).Sub(now); d > remaining {
			remaining = d
		}
	}
	if !s.launcherResizeAt.IsZero() {
		if d := s.launcherResizeAt.Add(launcherResizeFocusGrace).Sub(now); d > remaining {
			remaining = d
		}
	}
	return remaining
}

func (s *Service) shouldHideLauncherOnBlurLocked(now time.Time, visible bool, focused bool, isForeground bool) (bool, time.Duration) {
	if s.launcherStopping || !visible || focused || isForeground {
		return false, 0
	}
	if rem := s.launcherRemainingGraceLocked(now); rem > 0 {
		return false, rem
	}
	return true, 0
}

func (s *Service) scheduleLauncherBlurCheck(window *mygo.Window) {
	if window == nil {
		return
	}
	s.mu.Lock()
	if s.launcherStopping {
		s.mu.Unlock()
		return
	}
	delay := max(launcherBlurSettleDelay, s.launcherRemainingGraceLocked(s.now()))
	s.launcherBlurToken++
	token := s.launcherBlurToken
	if s.launcherBlurTimer != nil {
		s.launcherBlurTimer.Stop()
	}
	s.launcherBlurTimer = time.AfterFunc(delay, func() {
		s.runLauncherBlurCheck(window, token)
	})
	s.mu.Unlock()
}

func (s *Service) runLauncherBlurCheck(window *mygo.Window, token uint64) {
	visible := window != nil && !window.IsDestroyed() && window.IsVisible()
	focused := window != nil && !window.IsDestroyed() && window.IsFocused()
	isForeground := s.isLauncherForeground(window)

	s.mu.Lock()
	if token != s.launcherBlurToken {
		s.mu.Unlock()
		return
	}
	hide, retryAfter := s.shouldHideLauncherOnBlurLocked(s.now(), visible, focused, isForeground)
	if !hide && retryAfter > 0 {
		s.launcherBlurToken++
		nextToken := s.launcherBlurToken
		s.launcherBlurTimer = time.AfterFunc(retryAfter, func() {
			s.runLauncherBlurCheck(window, nextToken)
		})
		s.mu.Unlock()
		return
	}
	s.launcherBlurTimer = nil
	s.mu.Unlock()

	if hide {
		s.hideLauncherWindow(window, false)
	}
}

func (s *Service) hideLauncherWindow(window *mygo.Window, restoreFocus bool) {
	var prev uintptr
	s.mu.Lock()
	s.cancelLauncherBlurTimerLocked()
	if restoreFocus {
		prev = s.launcherPrevHWND
	}
	s.launcherPrevHWND = 0
	s.mu.Unlock()

	if window != nil && !window.IsDestroyed() {
		window.SetAlwaysOnTop(false)
		window.Hide()
	}
	s.notifyLauncherHidden()
	if restoreFocus && prev != 0 {
		s.restoreForeground(prev)
	}
}

func (s *Service) notifyLauncherShown(_ *mygo.Window, reset bool) {
	s.mu.RLock()
	onShow := s.launcherHost.OnShow
	s.mu.RUnlock()
	if onShow != nil {
		onShow(reset)
	}
	s.mu.Lock()
	if s.memoryReclaimTimer != nil {
		s.memoryReclaimTimer.Stop()
		s.memoryReclaimTimer = nil
	}
	s.mu.Unlock()
}

func (s *Service) notifyLauncherHidden() {
	s.mu.RLock()
	onHide := s.launcherHost.OnHide
	s.mu.RUnlock()
	if onHide != nil {
		onHide()
	}
}

func (s *Service) handleLauncherHidden() {
	s.mu.Lock()
	s.cancelLauncherBlurTimerLocked()
	prev := s.launcherPrevHWND
	s.launcherPrevHWND = 0
	stopping := s.launcherStopping
	onHide := s.launcherHost.OnHide
	s.mu.Unlock()
	if onHide != nil {
		onHide()
	}
	if !stopping && prev != 0 {
		s.restoreForeground(prev)
	}
	if !stopping {
		s.scheduleMemoryReclaim(3 * time.Second)
	}
}

func (s *Service) scheduleMemoryReclaim(delay time.Duration) {
	s.mu.Lock()
	if s.memoryReclaimTimer != nil {
		s.memoryReclaimTimer.Stop()
	}
	s.memoryReclaimTimer = time.AfterFunc(delay, func() {
		reclaimProcessMemory()
	})
	s.mu.Unlock()
}

func (s *Service) OpenFromShell(view string) bool {
	if strings.EqualFold(strings.TrimSpace(view), "launcher") {
		return s.ShowLauncher().OK
	}
	return s.Open(view).OK
}

func (s *Service) EnableTaskbarToggle(_ context.Context, view string) OpenResult {
	view = normalizeView(view)
	if !ordinaryTaskbarToggleAllowed(view) {
		return OpenResult{OK: false, Message: "该窗口不使用任务栏最小化样式", View: view}
	}

	s.mu.RLock()
	window := s.toolWindows["tool-"+view]
	s.mu.RUnlock()
	if window == nil || window.IsDestroyed() {
		return OpenResult{OK: false, Message: "当前窗口不可用", View: view}
	}
	s.applyOrdinaryWindowPolicy(window, view)
	return OpenResult{OK: true, Message: "窗口任务栏最小化样式已启用", View: view}
}

func (s *Service) NetworkMiniStatus() NetworkMiniStatus {
	s.mu.RLock()
	status := s.networkMiniStatusLocked()
	attached := s.attached
	config := s.networkMiniConfig
	s.mu.RUnlock()
	if attached {
		enrichNetworkMiniStatus(&status, config)
	}
	return status
}

func (s *Service) SetNetworkMiniAnchor(anchor string) NetworkMiniStatus {
	anchor = normalizeNetworkMiniAnchor(anchor)
	s.mu.Lock()
	if anchor == "" {
		s.networkMiniError = "未知小窗贴边位置"
		s.mu.Unlock()
		return s.NetworkMiniStatus()
	}
	s.networkMiniConfig.Anchor = anchor
	s.networkMiniError = ""
	if err := s.saveNetworkMiniConfigLocked(); err != nil {
		s.networkMiniError = err.Error()
	}
	s.mu.Unlock()

	s.applyNetworkMiniPlacementToExisting()
	return s.NetworkMiniStatus()
}

func (s *Service) SetNetworkMiniScreenMode(mode string, screenID string) NetworkMiniStatus {
	mode = normalizeNetworkMiniScreenMode(mode)
	screenID = strings.TrimSpace(screenID)
	s.mu.Lock()
	if mode == "" {
		s.networkMiniError = "未知小窗屏幕模式"
		s.mu.Unlock()
		return s.NetworkMiniStatus()
	}
	if mode == "screen" && screenID == "" {
		s.networkMiniError = "指定屏幕模式需要屏幕 ID"
		s.mu.Unlock()
		return s.NetworkMiniStatus()
	}
	if mode != "screen" {
		screenID = ""
	}
	s.networkMiniConfig.ScreenMode = mode
	s.networkMiniConfig.ScreenID = screenID
	s.networkMiniError = ""
	if err := s.saveNetworkMiniConfigLocked(); err != nil {
		s.networkMiniError = err.Error()
	}
	s.mu.Unlock()

	s.applyNetworkMiniPlacementToExisting()
	return s.NetworkMiniStatus()
}

func (s *Service) SetNetworkMiniAutoHideFullscreen(enabled bool) NetworkMiniStatus {
	s.mu.Lock()
	s.networkMiniConfig.AutoHideFullscreen = enabled
	s.networkMiniError = ""
	if err := s.saveNetworkMiniConfigLocked(); err != nil {
		s.networkMiniError = err.Error()
	}
	s.mu.Unlock()

	if !enabled {
		s.restoreAutoHiddenNetworkMini()
	}
	return s.NetworkMiniStatus()
}

func (s *Service) ResetNetworkMiniPlacement() NetworkMiniStatus {
	s.mu.Lock()
	visible := s.networkMiniConfig.Visible
	s.networkMiniConfig = defaultNetworkMiniConfig()
	s.networkMiniConfig.Visible = visible
	s.networkMiniError = ""
	if err := s.saveNetworkMiniConfigLocked(); err != nil {
		s.networkMiniError = err.Error()
	}
	s.mu.Unlock()

	s.applyNetworkMiniPlacementToExisting()
	return s.NetworkMiniStatus()
}

func (s *Service) CloseNetworkMini() OpenResult {
	s.mu.Lock()
	s.networkMiniConfig.Visible = false
	s.networkMiniHidden = false
	s.networkMiniError = ""
	if err := s.saveNetworkMiniConfigLocked(); err != nil {
		s.networkMiniError = err.Error()
	}
	window := s.toolWindows["tool-"+networkMiniView]
	s.mu.Unlock()
	if s.usesNativeNetworkMini() {
		if err := s.syncNativeNetworkMini(); err != nil {
			return OpenResult{OK: false, Message: err.Error(), View: networkMiniView}
		}
		return OpenResult{OK: true, Message: "网速小窗已关闭", View: networkMiniView}
	}
	if window != nil && !window.IsDestroyed() {
		window.Hide()
	}
	return OpenResult{OK: true, Message: "网速小窗已关闭", View: networkMiniView}
}

// PrepareQuit marks the launcher window as shutting down before MyGo iterates
// windows in prepareQuit so the launcher's OnClose hook does not PreventDefault
// and cancel application exit.
func (s *Service) PrepareQuit() {
	if s == nil {
		return
	}
	s.flushAllOpenWindowSizes()
	s.mu.Lock()
	s.launcherStopping = true
	s.cancelLauncherBlurTimerLocked()
	s.mu.Unlock()
}

func (s *Service) Stop() {
	s.flushAllOpenWindowSizes()
	s.mu.Lock()
	s.launcherStopping = true
	s.cancelLauncherBlurTimerLocked()
	s.launcherPrevHWND = 0
	if s.memoryReclaimTimer != nil {
		s.memoryReclaimTimer.Stop()
		s.memoryReclaimTimer = nil
	}
	for k, t := range s.windowSizeTimers {
		if t != nil {
			t.Stop()
		}
		delete(s.windowSizeTimers, k)
	}
	stop := s.monitorStop
	done := s.monitorDone
	s.monitorStop = nil
	cleanups := make([]func(), 0, len(s.toolCleanups))
	for k, fn := range s.toolCleanups {
		if fn != nil {
			cleanups = append(cleanups, fn)
		}
		delete(s.toolCleanups, k)
	}
	s.mu.Unlock()
	for _, fn := range cleanups {
		fn()
	}
	if stop != nil {
		close(stop)
		<-done
	}
	releaseOrdinaryWindowIcons()
}

func (s *Service) viewOpenMutex(view string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.openMuMap == nil {
		s.openMuMap = make(map[string]*sync.Mutex)
	}
	mu, ok := s.openMuMap[view]
	if !ok {
		mu = &sync.Mutex{}
		s.openMuMap[view] = mu
	}
	return mu
}

func (s *Service) open(view string) error {
	viewMu := s.viewOpenMutex(view)
	viewMu.Lock()
	defer viewMu.Unlock()

	s.mu.RLock()
	attached := s.attached
	s.mu.RUnlock()
	if !attached {
		return errors.New("Fancun 工具窗口服务尚未就绪")
	}
	if view == networkMiniView && s.usesNativeNetworkMini() {
		s.markNetworkMiniVisible()
		return s.syncNativeNetworkMini()
	}
	s.clearLauncherPrevHWND()

	name := "tool-" + view
	s.mu.RLock()
	existing := s.toolWindows[name]
	refresh := s.toolRefreshers[name]
	s.mu.RUnlock()
	if existing != nil && !existing.IsDestroyed() {
		if refresh != nil {
			go refresh()
		}
		if view == networkMiniView {
			s.applyNetworkMiniPlacement(existing)
			existing.SetAlwaysOnTop(true)
			existing.Show()
			s.markNetworkMiniVisible()
		} else {
			existing.Restore()
			existing.Show()
			existing.Focus()
			s.applyOrdinaryWindowPolicy(existing, view)
			s.recordRestorableViewOpen(view, true)
		}
		return nil
	}

	s.mu.RLock()
	factory := s.toolContentFactory
	s.mu.RUnlock()
	if factory == nil {
		return errors.New("Fancun 原生窗口工厂尚未就绪")
	}
	if view == "image-viewer" {
		if launchStandaloneImageViewer() {
			return nil
		}
	}
	content, bindWindow, refresh, cleanup, ok := factory(view)
	if !ok || content == nil {
		return fmt.Errorf("未注册原生窗口视图：%s", view)
	}

	width, height := toolSize(view)
	startMaximized := false
	if !disableResize(view) {
		width, height, startMaximized = s.resolvedInitialWindowSize(view)
	}
	config := s.networkMiniConfigSnapshot()
	placementScreen := screenForNetworkMini(config)
	if view == networkMiniView && placementScreen == nil {
		if cleanup != nil {
			cleanup()
		}
		return errors.New("网速小窗屏幕信息尚未就绪")
	}
	position, x, y, screen := toolPlacement(view, width, height, placementScreen, config.Anchor)
	if view == networkMiniView {
		frame := networkMiniFrame(screen, config.Anchor, width, height)
		width = frame.Width
		height = frame.Height
		absX, absY := networkMiniAbsolutePosition(screen, frame)
		x = absX
		y = absY
	}

	opts := mygo.WindowOptions{
		Title:         toolTitle(view),
		Content:       content,
		Width:         width,
		Height:        height,
		MinWidth:      minWidth(view),
		MinHeight:     minHeight(view),
		Maximized:     startMaximized,
		AlwaysOnTop:   alwaysOnTop(view),
		Frameless:     frameless(view),
		DisableResize: disableResize(view),
		SkipTaskbar:   hiddenOnTaskbar(view),
	}
	if view == "notepad" || view == "image-viewer" || view == "work-docs" {
		opts.TitleBarStyle = mygo.TitleBarHidden
		opts.TitleBarHeight = 34
		opts.HideWindowButtons = true
	}
	if view == networkMiniView {
		opts.Transparent = true
		opts.DisableShadow = true
		if position == placementXY {
			opts.Position = &mygo.Point{X: x, Y: y}
		}
	}

	window := mygo.NewWindow(opts)
	if window == nil {
		if cleanup != nil {
			cleanup()
		}
		return errors.New("创建工具窗口失败")
	}
	if bindWindow != nil {
		bindWindow(window)
	}
	if !disableIcon(view) {
		if icon := s.windowIconForView(view); len(icon) > 0 {
			_ = window.SetIcon(icon)
		}
		windowidentity.ApplyAppIDOnly(window, view)
	}

	s.mu.Lock()
	if s.toolWindows == nil {
		s.toolWindows = make(map[string]*mygo.Window)
	}
	if s.toolRefreshers == nil {
		s.toolRefreshers = make(map[string]func())
	}
	if s.toolCleanups == nil {
		s.toolCleanups = make(map[string]func())
	}
	s.toolWindows[name] = window
	if refresh != nil {
		s.toolRefreshers[name] = refresh
	}
	if cleanup != nil {
		s.toolCleanups[name] = cleanup
	}
	s.mu.Unlock()

	if !disableResize(view) {
		s.bindWindowSizePersistence(window, view, width, height, startMaximized)
	}

	window.OnClosed(func() {
		var fn func()
		s.mu.Lock()
		stopping := s.launcherStopping
		if s.toolWindows[name] == window {
			delete(s.toolWindows, name)
			delete(s.toolRefreshers, name)
			fn = s.toolCleanups[name]
			delete(s.toolCleanups, name)
		}
		s.mu.Unlock()
		if !stopping {
			s.recordRestorableViewOpen(view, false)
		}
		if fn != nil {
			fn()
		}
		s.scheduleMemoryReclaim(700 * time.Millisecond)
	})

	if view == networkMiniView {
		s.applyNetworkMiniPlacement(window)
		s.markNetworkMiniVisible()
	} else {
		if !startMaximized {
			window.Center()
		}
		window.Show()
		if startMaximized && !window.IsMaximized() {
			window.Maximize()
		}
		window.Focus()
		s.applyOrdinaryWindowPolicy(window, view)
		s.recordRestorableViewOpen(view, true)
	}
	return nil
}

func normalizeView(view string) string {
	view = strings.ToLower(strings.TrimSpace(view))
	if _, ok := toolregistry.Lookup(view); ok {
		return view
	}
	return ""
}

func toolTitle(view string) string {
	definition, ok := toolregistry.Lookup(view)
	if !ok {
		return "Fancun"
	}
	return definition.Title
}

func toolSize(view string) (int, int) {
	definition, _ := toolregistry.Lookup(view)
	return definition.Width, definition.Height
}

func minWidth(view string) int {
	definition, _ := toolregistry.Lookup(view)
	return definition.MinWidth
}

func minHeight(view string) int {
	definition, _ := toolregistry.Lookup(view)
	return definition.MinHeight
}

func maxWidth(view string) int {
	if view == networkMiniView {
		return networkMiniWidth
	}
	return 0
}

func maxHeight(view string) int {
	if view == networkMiniView {
		return networkMiniHeight
	}
	return 0
}

func disableResize(view string) bool {
	return view == networkMiniView
}

func disableIcon(view string) bool {
	return view == networkMiniView
}

func hiddenOnTaskbar(view string) bool {
	return view == networkMiniView
}

func frameless(view string) bool {
	return view == networkMiniView
}

func alwaysOnTop(view string) bool {
	return view == networkMiniView
}

func ordinaryTaskbarToggleAllowed(view string) bool {
	view = normalizeView(view)
	return view != "" && view != networkMiniView
}

func (s *Service) applyOrdinaryWindowPolicy(window *mygo.Window, view string) {
	icon := s.windowIconForView(view)
	applyOrdinaryWindowPolicyNow(window, view, icon)
}

func applyOrdinaryWindowPolicyNow(window *mygo.Window, view string, icon []byte) {
	if !isOrdinaryWindowAlive(window) {
		return
	}
	windowidentity.ApplyAppIDOnly(window, view)
	setOrdinaryWindowIcon(window, icon)
}

func (s *Service) windowIconForView(view string) []byte {
	return assets.WindowIconForView(view, s.windowIconSnapshot())
}

func (s *Service) windowIconSnapshot() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.windowIcon) == 0 {
		return nil
	}
	return append([]byte(nil), s.windowIcon...)
}

func toolPlacement(view string, width int, height int, screen *screenInfo, anchor string) (windowPlacementKind, int, int, *screenInfo) {
	if view != networkMiniView || screen == nil {
		return placementCentered, 0, 0, nil
	}
	if normalizeNetworkMiniAnchor(anchor) == "taskbar-left" {
		frame := networkMiniTaskbarFrame(screen, width, height)
		return placementXY, frame.X, frame.Y, screen
	}
	x, y := networkMiniAnchorPosition(anchor, screen.WorkArea.Width, screen.WorkArea.Height, width, height)
	return placementXY, x, y, screen
}

func networkMiniAnchorPosition(anchor string, workWidth int, workHeight int, width int, height int) (int, int) {
	right := workWidth - width - networkMiniMargin
	bottom := workHeight - height - networkMiniMargin
	if right < networkMiniMargin {
		right = networkMiniMargin
	}
	if bottom < networkMiniMargin {
		bottom = networkMiniMargin
	}
	switch normalizeNetworkMiniAnchor(anchor) {
	case "top-left":
		return networkMiniMargin, networkMiniMargin
	case "top-right":
		return right, networkMiniMargin
	case "bottom-left":
		return networkMiniMargin, bottom
	default:
		return right, bottom
	}
}

type networkMiniWindowFrame struct {
	X      int
	Y      int
	Width  int
	Height int
}

func networkMiniFrame(screen *screenInfo, anchor string, width int, height int) networkMiniWindowFrame {
	if normalizeNetworkMiniAnchor(anchor) == "taskbar-left" {
		return networkMiniTaskbarFrame(screen, width, height)
	}
	x, y := networkMiniAnchorPosition(anchor, screen.WorkArea.Width, screen.WorkArea.Height, width, height)
	return networkMiniWindowFrame{X: x, Y: y, Width: width, Height: height}
}

func networkMiniTaskbarFrame(screen *screenInfo, width int, fallbackHeight int) networkMiniWindowFrame {
	bounds := usableScreenBounds(screen)
	work := usableWorkArea(screen, bounds)
	taskbar := inferNetworkMiniTaskbarRect(bounds, work, fallbackHeight)
	horizontal := taskbar.Width >= taskbar.Height
	thickness := taskbar.Height
	if !horizontal {
		thickness = taskbar.Width
	}
	height := maxInt(24, (thickness*networkMiniFillRatio+50)/100)
	if fallbackHeight > 0 {
		height = minInt(maxInt(height, 24), maxInt(fallbackHeight+8, height))
	}
	if width <= 0 {
		width = networkMiniWidth
	}

	x := taskbar.X + networkMiniMargin
	y := taskbar.Y
	if horizontal {
		y += maxInt(0, (taskbar.Height-height)/2)
	} else {
		x = taskbar.X + maxInt(0, (taskbar.Width-width)/2)
		y += networkMiniMargin
	}
	x = clampInt(x, bounds.X, maxInt(bounds.X, rectRight(bounds)-width))
	y = clampInt(y, bounds.Y, maxInt(bounds.Y, rectBottom(bounds)-height))
	return networkMiniWindowFrame{
		X:      x - work.X,
		Y:      y - work.Y,
		Width:  width,
		Height: height,
	}
}

func usableScreenBounds(screen *screenInfo) mygo.Rectangle {
	if screen == nil {
		return mygo.Rectangle{Width: networkMiniWidth + networkMiniMargin*2, Height: networkMiniHeight + networkMiniMargin*2}
	}
	if screen.Bounds.Width > 0 && screen.Bounds.Height > 0 {
		return screen.Bounds
	}
	if screen.PhysicalBounds.Width > 0 && screen.PhysicalBounds.Height > 0 {
		return screen.PhysicalBounds
	}
	if screen.WorkArea.Width > 0 && screen.WorkArea.Height > 0 {
		return mygo.Rectangle{X: screen.WorkArea.X, Y: screen.WorkArea.Y, Width: screen.WorkArea.Width, Height: screen.WorkArea.Height + networkMiniHeight}
	}
	return mygo.Rectangle{Width: networkMiniWidth + networkMiniMargin*2, Height: networkMiniHeight + networkMiniMargin*2}
}

func usableWorkArea(screen *screenInfo, bounds mygo.Rectangle) mygo.Rectangle {
	if screen != nil && screen.WorkArea.Width > 0 && screen.WorkArea.Height > 0 {
		return screen.WorkArea
	}
	return bounds
}

func inferNetworkMiniTaskbarRect(bounds mygo.Rectangle, work mygo.Rectangle, fallbackHeight int) mygo.Rectangle {
	topBand := maxInt(0, work.Y-bounds.Y)
	bottomBand := maxInt(0, rectBottom(bounds)-rectBottom(work))
	leftBand := maxInt(0, work.X-bounds.X)
	rightBand := maxInt(0, rectRight(bounds)-rectRight(work))
	largest := maxInt(maxInt(topBand, bottomBand), maxInt(leftBand, rightBand))
	if largest <= 0 {
		height := minInt(maxInt(fallbackHeight, 1), maxInt(bounds.Height, 1))
		return mygo.Rectangle{X: bounds.X, Y: rectBottom(bounds) - height, Width: bounds.Width, Height: height}
	}
	switch largest {
	case bottomBand:
		return mygo.Rectangle{X: bounds.X, Y: rectBottom(work), Width: bounds.Width, Height: bottomBand}
	case topBand:
		return mygo.Rectangle{X: bounds.X, Y: bounds.Y, Width: bounds.Width, Height: topBand}
	case leftBand:
		return mygo.Rectangle{X: bounds.X, Y: bounds.Y, Width: leftBand, Height: bounds.Height}
	default:
		return mygo.Rectangle{X: rectRight(work), Y: bounds.Y, Width: rightBand, Height: bounds.Height}
	}
}

func rectRight(rect mygo.Rectangle) int {
	return rect.X + rect.Width
}

func rectBottom(rect mygo.Rectangle) int {
	return rect.Y + rect.Height
}

func clampInt(value int, minValue int, maxValue int) int {
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}

func minInt(left int, right int) int {
	if left < right {
		return left
	}
	return right
}

func maxInt(left int, right int) int {
	if left > right {
		return left
	}
	return right
}

func normalizeNetworkMiniAnchor(anchor string) string {
	switch strings.ToLower(strings.TrimSpace(anchor)) {
	case "", "taskbar", "taskbar-left", "任务栏", "任务栏左侧":
		return "taskbar-left"
	case "top-left", "top-right", "bottom-left", "bottom-right":
		return strings.ToLower(strings.TrimSpace(anchor))
	default:
		return ""
	}
}

func defaultNetworkMiniConfig() networkMiniConfig {
	return networkMiniConfig{
		Anchor:             networkMiniDefaultAnchor,
		ScreenMode:         "cursor",
		AutoHideFullscreen: true,
	}
}

func (s *Service) networkMiniConfigSnapshot() networkMiniConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.networkMiniConfig
}

func (s *Service) networkMiniStatusLocked() NetworkMiniStatus {
	anchor := normalizeNetworkMiniAnchor(s.networkMiniConfig.Anchor)
	if anchor == "" {
		anchor = networkMiniDefaultAnchor
	}
	mode := normalizeNetworkMiniScreenMode(s.networkMiniConfig.ScreenMode)
	if mode == "" {
		mode = "cursor"
	}
	return NetworkMiniStatus{
		Anchor:             anchor,
		ScreenMode:         mode,
		ScreenID:           strings.TrimSpace(s.networkMiniConfig.ScreenID),
		AutoHideFullscreen: s.networkMiniConfig.AutoHideFullscreen,
		FullscreenActive:   s.fullscreenActive,
		AutoHidden:         s.networkMiniHidden,
		Visible:            s.networkMiniConfig.Visible,
		Locked:             true,
		ConfigPath:         firstNonEmpty(appdb.DatabasePathForPath(s.networkMiniPath), s.networkMiniPath),
		LastError:          s.networkMiniError,
	}
}

func (s *Service) loadNetworkMiniConfig() {
	if strings.TrimSpace(s.networkMiniPath) == "" {
		return
	}
	config, ok, err := loadNetworkMiniConfigFromSQLite(s.networkMiniPath, s.networkMiniConfig)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.networkMiniError = "读取网速小窗配置失败: " + err.Error()
		}
		return
	}
	if !ok {
		return
	}
	s.networkMiniConfig = config
}

func (s *Service) saveNetworkMiniConfigLocked() error {
	if strings.TrimSpace(s.networkMiniPath) == "" {
		return nil
	}
	if err := saveNetworkMiniConfigToSQLite(s.networkMiniPath, s.networkMiniConfig); err != nil {
		return fmt.Errorf("写入网速小窗配置失败: %w", err)
	}
	return nil
}

func (s *Service) startNetworkMiniMonitorLocked() {
	if s.monitorStop != nil {
		return
	}
	stop := make(chan struct{})
	s.monitorStop = stop
	done := make(chan struct{})
	s.monitorDone = done
	go func() {
		defer close(done)
		s.runNetworkMiniMonitor(stop)
	}()
}

func (s *Service) runNetworkMiniMonitor(stop <-chan struct{}) {
	if s.usesNativeNetworkMini() {
		ticker := time.NewTicker(nativeNetworkMiniWatch)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.tickNetworkMiniAutoHide()
			}
		}
	}
	ticker := time.NewTicker(networkMiniLayerWatch)
	defer ticker.Stop()
	taskbarEvents := make(chan struct{}, 1)
	go func() {
		_ = watchNetworkMiniTaskbarForeground(stop, func() {
			select {
			case taskbarEvents <- struct{}{}:
			default:
			}
		})
	}()
	for {
		select {
		case <-stop:
			return
		case <-taskbarEvents:
			if !s.captureFocusSuspended() {
				s.refreshNetworkMiniTaskbarLayerNow()
			}
		case <-ticker.C:
			s.tickNetworkMiniAutoHide()
			if !s.captureFocusSuspended() {
				s.refreshNetworkMiniTaskbarLayerNow()
			}
		}
	}
}

func (s *Service) tickNetworkMiniAutoHide() {
	s.mu.RLock()
	attached := s.attached
	config := s.networkMiniConfig
	detector := s.fullscreenDetector
	capturePaused := s.captureFocusPaused
	s.mu.RUnlock()

	if !attached {
		return
	}
	nativeMode := s.usesNativeNetworkMini()
	if !config.Visible {
		s.mu.Lock()
		s.fullscreenActive = false
		s.mu.Unlock()
		if nativeMode {
			s.nativeMiniMu.Lock()
			wasVisible := s.nativeMiniWasVisible
			s.nativeMiniMu.Unlock()
			if wasVisible {
				_ = s.syncNativeNetworkMini()
			}
			return
		}
		if window, ok := s.networkMiniWindow(); !ok || !window.IsVisible() {
			s.mu.Lock()
			s.networkMiniHidden = false
			s.mu.Unlock()
			return
		}
	}

	var fullscreen bool
	var err error
	if config.Visible && config.AutoHideFullscreen && (!nativeMode || !capturePaused) {
		fullscreen, err = detector()
	}
	s.mu.Lock()
	s.fullscreenActive = fullscreen
	if err != nil {
		s.networkMiniError = "检测全屏窗口失败: " + err.Error()
	} else if strings.HasPrefix(s.networkMiniError, "检测全屏窗口失败:") {
		s.networkMiniError = ""
	}
	enabled := config.AutoHideFullscreen
	wasAutoHidden := s.networkMiniHidden
	s.mu.Unlock()

	if err != nil {
		return
	}
	if nativeMode {
		_ = s.syncNativeNetworkMini()
		return
	}

	window, ok := s.networkMiniWindow()
	if !ok {
		s.mu.Lock()
		s.networkMiniHidden = false
		s.mu.Unlock()
		return
	}
	switch s.networkMiniCaptureAction(fullscreen, enabled, wasAutoHidden || !window.IsVisible()) {
	case networkMiniCaptureHold:
		return
	case networkMiniCaptureHide:
		if window.IsVisible() {
			window.Hide()
		}
		s.mu.Lock()
		s.networkMiniHidden = true
		s.mu.Unlock()
		return
	case networkMiniCaptureShow:
		s.applyNetworkMiniPlacement(window)
		window.SetAlwaysOnTop(true)
		window.Show()
		s.mu.Lock()
		s.networkMiniHidden = false
		s.mu.Unlock()
		return
	}
	if window.IsVisible() {
		s.refreshVisibleNetworkMini(window)
	}
}

type networkMiniCaptureDecision int

const (
	networkMiniCaptureRefresh networkMiniCaptureDecision = iota
	networkMiniCaptureHold
	networkMiniCaptureHide
	networkMiniCaptureShow
)

func (s *Service) networkMiniCaptureAction(fullscreen bool, autoHideEnabled bool, hiddenOrInvisible bool) networkMiniCaptureDecision {
	if s.captureFocusSuspended() {
		return networkMiniCaptureHold
	}
	if !autoHideEnabled {
		if hiddenOrInvisible {
			return networkMiniCaptureShow
		}
		return networkMiniCaptureRefresh
	}
	if fullscreen {
		return networkMiniCaptureHide
	}
	if hiddenOrInvisible {
		return networkMiniCaptureShow
	}
	return networkMiniCaptureRefresh
}

func (s *Service) restoreAutoHiddenNetworkMini() {
	s.mu.RLock()
	attached := s.attached
	wasAutoHidden := s.networkMiniHidden
	s.mu.RUnlock()
	if !attached || !wasAutoHidden || s.captureFocusSuspended() {
		return
	}
	if s.usesNativeNetworkMini() {
		_ = s.syncNativeNetworkMini()
		return
	}
	if window, ok := s.networkMiniWindow(); ok {
		s.applyNetworkMiniPlacement(window)
		window.SetAlwaysOnTop(true)
		window.Show()
	}
	s.mu.Lock()
	s.networkMiniHidden = false
	s.mu.Unlock()
}

func (s *Service) applyNetworkMiniPlacementToExisting() {
	s.mu.RLock()
	attached := s.attached
	s.mu.RUnlock()
	if !attached {
		return
	}
	if s.usesNativeNetworkMini() {
		_ = s.syncNativeNetworkMini()
		return
	}
	if window, ok := s.networkMiniWindow(); ok {
		s.applyNetworkMiniPlacement(window)
	}
}

func (s *Service) applyNetworkMiniPlacement(window *mygo.Window) {
	if window == nil || window.IsDestroyed() {
		return
	}
	config := s.networkMiniConfigSnapshot()
	screen := screenForNetworkMini(config)
	if screen == nil {
		return
	}
	frame := networkMiniFrame(screen, config.Anchor, networkMiniWidth, networkMiniHeight)
	window.SetSize(frame.Width, frame.Height)
	x, y := networkMiniAbsolutePosition(screen, frame)
	window.SetPosition(x, y)
	applyNetworkMiniTaskbarOwner(window)
	s.markNetworkMiniLayoutRefreshed()
	s.markNetworkMiniLayerRefreshed()
}

func (s *Service) refreshVisibleNetworkMini(window *mygo.Window) {
	if s.captureFocusSuspended() {
		return
	}
	if s.shouldReapplyNetworkMiniPlacement() {
		s.applyNetworkMiniPlacement(window)
		return
	}
	if s.shouldRefreshNetworkMiniLayerNow(networkMiniTaskbarForegroundActive()) {
		refreshNetworkMiniTaskbarLayer(window)
	}
}

func (s *Service) refreshNetworkMiniTaskbarLayerNow() {
	if s.captureFocusSuspended() {
		return
	}
	window, ok := s.networkMiniWindow()
	if !ok || !window.IsVisible() {
		return
	}
	refreshNetworkMiniTaskbarLayer(window)
	s.markNetworkMiniLayerRefreshed()
}

func (s *Service) networkMiniWindow() (*mygo.Window, bool) {
	s.mu.RLock()
	window := s.toolWindows["tool-"+networkMiniView]
	s.mu.RUnlock()
	if window == nil || window.IsDestroyed() {
		return nil, false
	}
	return window, true
}

func (s *Service) shouldReapplyNetworkMiniPlacement() bool {
	screens, primary := currentScreens()
	if len(screens) == 0 && primary == nil {
		return false
	}
	return s.shouldReapplyNetworkMiniPlacementForLayout(networkMiniScreenLayoutSignature(screens, primary))
}

func (s *Service) shouldReapplyNetworkMiniPlacementForLayout(layout string) bool {
	if layout == "" {
		return false
	}
	s.mu.RLock()
	previous := s.networkMiniLayout
	s.mu.RUnlock()
	return previous != "" && previous != layout
}

func (s *Service) markNetworkMiniLayoutRefreshed() {
	screens, primary := currentScreens()
	layout := networkMiniScreenLayoutSignature(screens, primary)
	if layout == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.networkMiniLayout = layout
}

func (s *Service) shouldRefreshNetworkMiniLayer() bool {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.networkMiniLayerAt.IsZero() && now.Sub(s.networkMiniLayerAt) < networkMiniLayerRefresh {
		return false
	}
	s.networkMiniLayerAt = now
	return true
}

func (s *Service) shouldRefreshNetworkMiniLayerNow(taskbarForeground bool) bool {
	if s.captureFocusSuspended() {
		return false
	}
	if taskbarForeground {
		s.markNetworkMiniLayerRefreshed()
		return true
	}
	return s.shouldRefreshNetworkMiniLayer()
}

func (s *Service) markNetworkMiniLayerRefreshed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.networkMiniLayerAt = time.Now()
}

func isRestorableToolView(view string) bool {
	switch strings.ToLower(strings.TrimSpace(view)) {
	case "notepad", "work-docs":
		return true
	default:
		return false
	}
}

var restorableToolViewOrder = []string{"work-docs", "notepad"}

func (s *Service) loadRestorableOpenViews() {
	if strings.TrimSpace(s.networkMiniPath) == "" {
		return
	}
	views, err := loadRestorableOpenViewsFromSQLite(s.networkMiniPath)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.restorableOpenViews = views
	s.mu.Unlock()
}

func (s *Service) restorableViewsToRestoreLocked() []string {
	var out []string
	for _, view := range restorableToolViewOrder {
		if s.restorableOpenViews[view] {
			out = append(out, view)
		}
	}
	return out
}

func (s *Service) RestorableOpenViews() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.restorableViewsToRestoreLocked()
}

func (s *Service) recordRestorableViewOpen(view string, open bool) {
	view = normalizeView(view)
	if !isRestorableToolView(view) {
		return
	}
	s.mu.Lock()
	if s.restorableOpenViews == nil {
		s.restorableOpenViews = make(map[string]bool)
	}
	if open {
		s.restorableOpenViews[view] = true
	} else {
		delete(s.restorableOpenViews, view)
	}
	path := s.networkMiniPath
	s.mu.Unlock()
	if strings.TrimSpace(path) != "" {
		_ = saveRestorableOpenViewToSQLite(path, view, open)
	}
}

func (s *Service) loadWindowSizes() {
	if strings.TrimSpace(s.networkMiniPath) == "" {
		return
	}
	sizes, err := loadWindowSizesFromSQLite(s.networkMiniPath)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.windowSizes = sizes
	s.mu.Unlock()
}

// ClampWindowSize clamps a persisted window size against the view's minimum bounds
// and the target screen work area so unplugging a larger display never creates an
// off-screen or unusable window.
func ClampWindowSize(view string, state WindowSizeState, workArea mygo.Rectangle) (width, height int, maximized bool) {
	defW, defH := toolSize(view)
	minW, minH := minWidth(view), minHeight(view)
	if minW <= 0 {
		minW = 320
	}
	if minH <= 0 {
		minH = 240
	}
	w, h := state.Width, state.Height
	if w <= 0 || h <= 0 {
		w, h = defW, defH
	}
	if w < minW {
		w = minW
	}
	if h < minH {
		h = minH
	}
	if workArea.Width > 0 && workArea.Height > 0 {
		maxW := workArea.Width - 24
		if maxW < minW {
			maxW = workArea.Width
		}
		maxH := workArea.Height - 24
		if maxH < minH {
			maxH = workArea.Height
		}
		if maxW > 0 && w > maxW {
			w = maxW
		}
		if maxH > 0 && h > maxH {
			h = maxH
		}
	}
	return w, h, state.Maximized
}

// LoadSavedWindowSize loads the persisted window size for a tool view from the shared
// Fancun SQLite database (also used by standalone helper processes such as fancun-viewer).
func LoadSavedWindowSize(view string) (int, int, bool) {
	view = normalizeView(view)
	defW, defH := toolSize(view)
	if view == "" || disableResize(view) {
		return defW, defH, false
	}
	sizes, err := loadWindowSizesFromSQLite(defaultNetworkMiniConfigPath())
	if err != nil {
		return defW, defH, false
	}
	state, ok := sizes[view]
	if !ok {
		return defW, defH, false
	}
	return ClampWindowSize(view, state, primaryWorkArea())
}

// SaveStandaloneWindowSize persists a window size state into the shared Fancun SQLite database.
func SaveStandaloneWindowSize(view string, state WindowSizeState) error {
	return saveWindowSizeToSQLite(defaultNetworkMiniConfigPath(), view, state)
}

// BindStandaloneWindowSizePersistence attaches resize/maximize/close listeners to a
// standalone mygo.Window (e.g. fancun-viewer.exe) so its size & maximized state are
// saved back to the shared Fancun SQLite database.
func BindStandaloneWindowSizePersistence(window *mygo.Window, view string, initialW, initialH int, initialMax bool) {
	if window == nil || disableResize(view) {
		return
	}
	var mu sync.Mutex
	cur := WindowSizeState{Width: initialW, Height: initialH, Maximized: initialMax}
	var timer *time.Timer

	capture := func(immediate bool) {
		if window.IsDestroyed() || window.IsMinimized() {
			return
		}
		maxed := window.IsMaximized()
		mu.Lock()
		next := cur
		if maxed {
			next.Maximized = true
		} else {
			w, h := window.Size()
			minW, minH := minWidth(view), minHeight(view)
			if minW <= 0 {
				minW = 240
			}
			if minH <= 0 {
				minH = 180
			}
			if w >= minW && h >= minH {
				next.Width = w
				next.Height = h
				next.Maximized = false
			}
		}
		cur = next
		if timer != nil {
			timer.Stop()
			timer = nil
		}
		if immediate {
			mu.Unlock()
			_ = SaveStandaloneWindowSize(view, next)
			return
		}
		timer = time.AfterFunc(350*time.Millisecond, func() {
			mu.Lock()
			snap := cur
			timer = nil
			mu.Unlock()
			_ = SaveStandaloneWindowSize(view, snap)
		})
		mu.Unlock()
	}

	window.OnResize(func() { capture(false) })
	window.OnMaximize(func() { capture(true) })
	window.OnUnmaximize(func() { capture(true) })
	window.OnClose(func(*mygo.CloseEvent) { capture(true) })
}

func primaryWorkArea() mygo.Rectangle {
	d := primaryMyGoDisplay()
	if d.WorkArea.Width > 0 && d.WorkArea.Height > 0 {
		return d.WorkArea
	}
	return d.Bounds
}

func (s *Service) resolvedInitialWindowSize(view string) (int, int, bool) {
	view = normalizeView(view)
	s.mu.RLock()
	state, ok := s.windowSizes[view]
	s.mu.RUnlock()
	if !ok {
		w, h := toolSize(view)
		return w, h, false
	}
	return ClampWindowSize(view, state, primaryWorkArea())
}

// SavedWindowSize returns the current remembered size state for a tool view (primarily for diagnostics/tests).
func (s *Service) SavedWindowSize(view string) (WindowSizeState, bool) {
	view = normalizeView(view)
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.windowSizes[view]
	return st, ok
}

func (s *Service) recordWindowSize(view string, width, height int, maximized bool, immediate bool) {
	view = normalizeView(view)
	if view == "" || disableResize(view) {
		return
	}
	minW, minH := minWidth(view), minHeight(view)
	if minW <= 0 {
		minW = 240
	}
	if minH <= 0 {
		minH = 180
	}

	s.mu.Lock()
	if s.windowSizes == nil {
		s.windowSizes = make(map[string]WindowSizeState)
	}
	if s.windowSizeTimers == nil {
		s.windowSizeTimers = make(map[string]*time.Timer)
	}
	next, hasPrev := s.windowSizes[view]
	if !hasPrev || next.Width <= 0 || next.Height <= 0 {
		defW, defH := toolSize(view)
		next.Width = defW
		next.Height = defH
	}
	if maximized {
		// Preserve normal restore dimensions when window is maximized.
		next.Maximized = true
	} else if width >= minW && height >= minH {
		next.Width = width
		next.Height = height
		next.Maximized = false
	} else {
		s.mu.Unlock()
		return
	}
	s.windowSizes[view] = next
	path := s.networkMiniPath
	if t := s.windowSizeTimers[view]; t != nil {
		t.Stop()
		delete(s.windowSizeTimers, view)
	}
	if !immediate && strings.TrimSpace(path) != "" {
		s.windowSizeTimers[view] = time.AfterFunc(350*time.Millisecond, func() {
			s.mu.Lock()
			snap, ok := s.windowSizes[view]
			p := s.networkMiniPath
			delete(s.windowSizeTimers, view)
			s.mu.Unlock()
			if ok && strings.TrimSpace(p) != "" {
				_ = saveWindowSizeToSQLite(p, view, snap)
			}
		})
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	if strings.TrimSpace(path) != "" {
		_ = saveWindowSizeToSQLite(path, view, next)
	}
}

func (s *Service) bindWindowSizePersistence(window *mygo.Window, view string, initialW, initialH int, initialMax bool) {
	if window == nil || disableResize(view) {
		return
	}
	// Seed in-memory baseline so maximizing immediately after launch retains initial restore size.
	s.mu.Lock()
	if s.windowSizes == nil {
		s.windowSizes = make(map[string]WindowSizeState)
	}
	if _, exists := s.windowSizes[view]; !exists && initialW > 0 && initialH > 0 {
		s.windowSizes[view] = WindowSizeState{Width: initialW, Height: initialH, Maximized: initialMax}
	}
	s.mu.Unlock()

	capture := func(immediate bool) {
		if window.IsDestroyed() || window.IsMinimized() {
			return
		}
		if window.IsMaximized() {
			s.recordWindowSize(view, 0, 0, true, immediate)
			return
		}
		w, h := window.Size()
		s.recordWindowSize(view, w, h, false, immediate)
	}

	window.OnResize(func() { capture(false) })
	window.OnMaximize(func() { capture(true) })
	window.OnUnmaximize(func() { capture(true) })
	window.OnClose(func(*mygo.CloseEvent) { capture(true) })
}

func (s *Service) flushAllOpenWindowSizes() {
	s.mu.RLock()
	type openWin struct {
		view string
		win  *mygo.Window
	}
	list := make([]openWin, 0, len(s.toolWindows))
	for name, win := range s.toolWindows {
		view := strings.TrimPrefix(name, "tool-")
		if win != nil && !disableResize(view) {
			list = append(list, openWin{view: view, win: win})
		}
	}
	s.mu.RUnlock()

	for _, item := range list {
		if item.win.IsDestroyed() || item.win.IsMinimized() {
			continue
		}
		if item.win.IsMaximized() {
			s.recordWindowSize(item.view, 0, 0, true, true)
		} else {
			w, h := item.win.Size()
			s.recordWindowSize(item.view, w, h, false, true)
		}
	}
}

func (s *Service) restoreOpenToolWindowsAfterStartup(views []string) {
	if len(views) == 0 {
		return
	}
	go func() {
		time.Sleep(240 * time.Millisecond)
		for _, view := range views {
			if s.isLauncherStopping() {
				return
			}
			s.mu.RLock()
			stillWanted := s.restorableOpenViews[view]
			existing := s.toolWindows["tool-"+view]
			openFn := s.restoreOpenFn
			s.mu.RUnlock()
			if !stillWanted || (existing != nil && !existing.IsDestroyed()) {
				continue
			}
			if openFn == nil {
				openFn = s.open
			}
			_ = openFn(view)
		}
	}()
}

func (s *Service) restoreVisibleNetworkMiniAfterStartup() {
	go func() {
		var lastErr error
		for attempt := 0; attempt < 12; attempt++ {
			time.Sleep(250 * time.Millisecond)
			s.mu.RLock()
			visible := s.networkMiniConfig.Visible
			s.mu.RUnlock()
			if !visible {
				return
			}
			if err := s.open(networkMiniView); err != nil {
				lastErr = err
				continue
			}
			return
		}
		if lastErr != nil {
			s.mu.Lock()
			s.networkMiniError = "恢复网速小窗失败: " + lastErr.Error()
			s.mu.Unlock()
		}
	}()
}

func networkMiniAbsolutePosition(screen *screenInfo, frame networkMiniWindowFrame) (int, int) {
	bounds := usableScreenBounds(screen)
	work := usableWorkArea(screen, bounds)
	return work.X + frame.X, work.Y + frame.Y
}

func networkMiniScreenLayoutSignature(screens []*screenInfo, primary *screenInfo) string {
	if len(screens) == 0 && primary == nil {
		return ""
	}
	var builder strings.Builder
	if primary != nil {
		builder.WriteString("primary=")
		builder.WriteString(primary.ID)
	}
	for _, screen := range screens {
		if screen == nil {
			continue
		}
		bounds := usableScreenBounds(screen)
		work := usableWorkArea(screen, bounds)
		builder.WriteString("|screen=")
		builder.WriteString(firstNonEmpty(screen.ID, screen.Name))
		builder.WriteString(fmt.Sprintf(
			":%t:%d,%d,%d,%d:%d,%d,%d,%d:%d,%d,%d,%d:%d,%d,%d,%d",
			screen.IsPrimary,
			bounds.X, bounds.Y, bounds.Width, bounds.Height,
			work.X, work.Y, work.Width, work.Height,
			screen.PhysicalBounds.X, screen.PhysicalBounds.Y, screen.PhysicalBounds.Width, screen.PhysicalBounds.Height,
			screen.PhysicalWorkArea.X, screen.PhysicalWorkArea.Y, screen.PhysicalWorkArea.Width, screen.PhysicalWorkArea.Height,
		))
	}
	signature := builder.String()
	if strings.TrimSpace(signature) == "" {
		return ""
	}
	return signature
}

func (s *Service) markNetworkMiniVisible() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.networkMiniHidden = false
	if !s.networkMiniConfig.Visible {
		s.networkMiniConfig.Visible = true
		s.networkMiniError = ""
		if err := s.saveNetworkMiniConfigLocked(); err != nil {
			s.networkMiniError = err.Error()
		}
	}
}

func currentScreens() ([]*screenInfo, *screenInfo) {
	if !mygo.App.IsReady() {
		return nil, nil
	}
	return screenInfosFromDisplays(mygo.Screen.Displays())
}

func screenInfosFromDisplays(displays []mygo.Display) ([]*screenInfo, *screenInfo) {
	if len(displays) == 0 {
		return nil, nil
	}
	// In MyGo's mixed-DPI virtual DIP space on Windows, each display's top-left origin
	// is scaled by the minimum ScaleFactor across all connected monitors, while each
	// monitor's own width, height, and work-area offset from its Bounds origin are
	// scaled by that monitor's own ScaleFactor.
	minScale := 0.0
	for _, d := range displays {
		sf := d.ScaleFactor
		if sf <= 0 {
			sf = 1
		}
		if minScale == 0 || sf < minScale {
			minScale = sf
		}
	}
	if minScale <= 0 {
		minScale = 1
	}

	screens := make([]*screenInfo, 0, len(displays))
	var primary *screenInfo
	for _, d := range displays {
		info := screenInfoFromDisplayWithOriginScale(d, minScale)
		screens = append(screens, info)
		if info.IsPrimary && primary == nil {
			primary = info
		}
	}
	if primary == nil && len(screens) > 0 {
		primary = screens[0]
	}
	return screens, primary
}

func screenInfoFromDisplay(d mygo.Display) *screenInfo {
	scale := d.ScaleFactor
	if scale <= 0 {
		scale = 1
	}
	return screenInfoFromDisplayWithOriginScale(d, scale)
}

func screenInfoFromDisplayWithOriginScale(d mygo.Display, originScale float64) *screenInfo {
	scale := d.ScaleFactor
	if scale <= 0 {
		scale = 1
	}
	if originScale <= 0 {
		originScale = scale
	}
	physBounds := mygo.Rectangle{
		X:      int(math.Round(float64(d.Bounds.X) * originScale)),
		Y:      int(math.Round(float64(d.Bounds.Y) * originScale)),
		Width:  int(math.Round(float64(d.Bounds.Width) * scale)),
		Height: int(math.Round(float64(d.Bounds.Height) * scale)),
	}
	work := d.WorkArea
	if work.Width <= 0 || work.Height <= 0 {
		work = d.Bounds
	}
	physWork := mygo.Rectangle{
		X:      physBounds.X + int(math.Round(float64(work.X-d.Bounds.X)*scale)),
		Y:      physBounds.Y + int(math.Round(float64(work.Y-d.Bounds.Y)*scale)),
		Width:  int(math.Round(float64(work.Width) * scale)),
		Height: int(math.Round(float64(work.Height) * scale)),
	}
	return &screenInfo{
		ID:               strconv.FormatInt(d.ID, 10),
		Name:             d.Label,
		IsPrimary:        d.Primary,
		Bounds:           d.Bounds,
		WorkArea:         d.WorkArea,
		PhysicalBounds:   physBounds,
		PhysicalWorkArea: physWork,
		ScaleFactor:      scale,
	}
}

func screenForNetworkMini(config networkMiniConfig) *screenInfo {
	screens, primary := currentScreens()
	if len(screens) == 0 && primary == nil {
		return nil
	}
	cursor, cursorOK := networkMiniCursorPoint()
	return selectNetworkMiniScreen(config, screens, primary, cursor, cursorOK)
}

func defaultNetworkMiniConfigPath() string {
	if dir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(dir) != "" {
		return filepath.Join(dir, "Fancun", "network_mini_window.json")
	}
	return filepath.Join(".", "network_mini_window.json")
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func normalizeNetworkMiniScreenMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "cursor", "current":
		return "cursor"
	case "primary":
		return "primary"
	case "screen", "specific":
		return "screen"
	default:
		return ""
	}
}

func selectNetworkMiniScreen(config networkMiniConfig, screens []*screenInfo, primary *screenInfo, cursor mygo.Point, cursorOK bool) *screenInfo {
	mode := normalizeNetworkMiniScreenMode(config.ScreenMode)
	if mode == "" {
		mode = "cursor"
	}
	if mode == "screen" {
		if screen := screenByID(screens, strings.TrimSpace(config.ScreenID)); screen != nil {
			return screen
		}
	}
	if mode == "cursor" && cursorOK {
		if screen := screenNearestPhysicalPoint(screens, cursor); screen != nil {
			return screen
		}
	}
	if primary != nil {
		return primary
	}
	if len(screens) > 0 {
		return screens[0]
	}
	return nil
}

func screenByID(screens []*screenInfo, id string) *screenInfo {
	if id == "" {
		return nil
	}
	for _, screen := range screens {
		if screen != nil && screen.ID == id {
			return screen
		}
	}
	return nil
}

func screenNearestPhysicalPoint(screens []*screenInfo, point mygo.Point) *screenInfo {
	var nearest *screenInfo
	bestDistance := 0
	for _, screen := range screens {
		if screen == nil {
			continue
		}
		rect := screen.PhysicalBounds
		if rect.Width <= 0 || rect.Height <= 0 {
			rect = screen.Bounds
		}
		distance := pointDistanceToRectSquared(point, rect)
		if nearest == nil || distance < bestDistance {
			nearest = screen
			bestDistance = distance
		}
		if distance < 0 {
			return screen
		}
	}
	return nearest
}

func pointDistanceToRectSquared(point mygo.Point, rect mygo.Rectangle) int {
	if rect.Width <= 0 || rect.Height <= 0 {
		return 1<<31 - 1
	}
	if point.X >= rect.X && point.X < rect.X+rect.Width && point.Y >= rect.Y && point.Y < rect.Y+rect.Height {
		return -rect.Width * rect.Height
	}
	dx := 0
	if point.X < rect.X {
		dx = rect.X - point.X
	} else if point.X >= rect.X+rect.Width {
		dx = point.X - (rect.X + rect.Width - 1)
	}
	dy := 0
	if point.Y < rect.Y {
		dy = rect.Y - point.Y
	} else if point.Y >= rect.Y+rect.Height {
		dy = point.Y - (rect.Y + rect.Height - 1)
	}
	return dx*dx + dy*dy
}

func enrichNetworkMiniStatus(status *NetworkMiniStatus, config networkMiniConfig) {
	if status == nil {
		return
	}
	screens, primary := currentScreens()
	if len(screens) == 0 && primary == nil {
		return
	}
	cursor, cursorOK := networkMiniCursorPoint()
	selected := selectNetworkMiniScreen(config, screens, primary, cursor, cursorOK)
	status.ScreenCount = len(screens)
	status.Screens = make([]NetworkMiniScreenStatus, 0, len(screens))
	for _, screen := range screens {
		if screen == nil {
			continue
		}
		status.Screens = append(status.Screens, networkMiniScreenStatus(screen))
	}
	if selected != nil {
		status.ActiveScreenID = selected.ID
		status.ScreenName = networkMiniScreenName(selected)
		status.ScreenLabel = networkMiniScreenLabel(status.ScreenMode, selected)
	}
}

func networkMiniScreenStatus(screen *screenInfo) NetworkMiniScreenStatus {
	return NetworkMiniScreenStatus{
		ID:         screen.ID,
		Name:       networkMiniScreenName(screen),
		Primary:    screen.IsPrimary,
		X:          screen.Bounds.X,
		Y:          screen.Bounds.Y,
		Width:      screen.Bounds.Width,
		Height:     screen.Bounds.Height,
		WorkX:      screen.WorkArea.X,
		WorkY:      screen.WorkArea.Y,
		WorkWidth:  screen.WorkArea.Width,
		WorkHeight: screen.WorkArea.Height,
	}
}

func networkMiniScreenName(screen *screenInfo) string {
	if screen == nil {
		return ""
	}
	if name := strings.TrimSpace(screen.Name); name != "" {
		return name
	}
	if screen.IsPrimary {
		return "主屏"
	}
	if strings.TrimSpace(screen.ID) != "" {
		return "屏幕 " + screen.ID
	}
	return "屏幕"
}

func networkMiniScreenLabel(mode string, screen *screenInfo) string {
	name := networkMiniScreenName(screen)
	switch normalizeNetworkMiniScreenMode(mode) {
	case "primary":
		return "主屏 · " + name
	case "screen":
		return "指定屏 · " + name
	default:
		return "跟随当前屏幕 · " + name
	}
}

func launchStandaloneImageViewer() bool {
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return false
	}
	viewerPath := filepath.Join(filepath.Dir(exe), "fancun-viewer.exe")
	info, err := os.Stat(viewerPath)
	if err != nil || info.IsDir() {
		return false
	}
	cmd := exec.Command(viewerPath)
	return cmd.Start() == nil
}
