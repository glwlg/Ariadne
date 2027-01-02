package settingsui

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fancun/internal/appupdate"
	"fancun/internal/filesearch"
	"fancun/internal/launchers"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	"fancun/internal/ocr"
	"fancun/internal/platform"
	"fancun/internal/plugins"
	"fancun/internal/release"
	"fancun/internal/secrets"
	"fancun/internal/securestore"
	"fancun/internal/settings"
	"fancun/internal/toolwindows"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const armedWindowDuration = 5 * time.Second

type sectionID string

const (
	sectionGeneral     sectionID = "general"
	sectionHotkeys     sectionID = "hotkeys"
	sectionPlugins     sectionID = "plugins"
	sectionLaunchers   sectionID = "launchers"
	sectionCaptureNet  sectionID = "capture_net"
	sectionOCR         sectionID = "ocr"
	sectionSearch      sectionID = "search"
	sectionStorage     sectionID = "storage"
	sectionDiagnostics sectionID = "diagnostics"
)

type sectionMeta struct {
	id       sectionID
	label    string
	subtitle string
	icon     func() *ui.SVG
}

var allSections = []sectionMeta{
	{id: sectionGeneral, label: "通用与更新", subtitle: "开机自启、外观偏好、应用更新与诊断", icon: lucide.Settings},
	{id: sectionHotkeys, label: "快捷键", subtitle: "全局唤起、区域截图与剪贴板贴图热键", icon: lucide.Keyboard},
	{id: sectionPlugins, label: "插件", subtitle: "内置命令与工具窗口启用开关", icon: lucide.Plug},
	{id: sectionCaptureNet, label: "截图与网速小窗", subtitle: "截图动作、自动打码与贴边网速小窗", icon: lucide.Camera},
	{id: sectionOCR, label: "OCR 模型", subtitle: "远端视觉模型、安全密钥与引擎状态", icon: lucide.ScanText},
	{id: sectionSearch, label: "搜索与索引", subtitle: "本机文件索引状态与过滤规则", icon: lucide.Search},
	{id: sectionStorage, label: "数据与存储", subtitle: "历史保留策略、存储状态与回滚检查点", icon: lucide.Database},
	{id: sectionDiagnostics, label: "平台与诊断", subtitle: "运行环境、搜索性能与日志文件状态", icon: lucide.HardDrive},
}

var launchersSectionMeta = sectionMeta{
	id:       sectionLaunchers,
	label:    "自定义启动项",
	subtitle: "管理自定义应用、文件、文件夹、网页与命令启动项",
	icon:     lucide.Zap,
}

// Deps bundles the backend services used by the native Settings Center window.
type Deps struct {
	Settings         *settings.Service
	Secrets          *secrets.Service
	Plugins          *plugins.Service
	Launchers        *launchers.Service
	FileSearch       *filesearch.Service
	ToolWindows      *toolwindows.Service
	Platform         *platform.Service
	Release          *release.Service
	AppUpdate        *appupdate.Service
	OCR              *ocr.Service
	CopyText         func(string) bool
	OpenWorkDocsDict func()
}

// NewView constructs the native MyGo 1.0 Settings Center view along with window binding,
// refresh, and cleanup callbacks.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	ctrl := newController(deps)
	ctrl.Refresh()
	return ui.View(ctrl.render), ctrl.bindWindow, ctrl.Refresh, ctrl.cleanup
}

type pluginEntry struct {
	manifest plugins.PluginManifest
	enabled  bool
}

var netMiniAnchors = []struct {
	id    string
	label string
}{
	{id: "taskbar-left", label: "任务栏左"},
	{id: "bottom-right", label: "右下 / 任务栏右"},
	{id: "bottom-left", label: "左下角"},
	{id: "top-left", label: "左上角"},
	{id: "top-right", label: "右上角"},
}

var netMiniScreenModes = []struct {
	id    string
	label string
}{
	{id: "cursor", label: "跟随鼠标屏"},
	{id: "primary", label: "固定主屏"},
}

var appearanceModes = []struct {
	id    string
	label string
}{
	{id: "light", label: "浅色"},
	{id: "dark", label: "深色"},
	{id: "system", label: "跟随系统"},
}

// auxState stores status snapshots updated by Refresh and background goroutines.
type auxState struct {
	// Confirmation arming states
	resetArmed          bool
	clearSecretArmed    bool
	restoreArmed        bool
	quitArmed           bool
	deleteLauncherArmed string

	// Section 1: General & Update
	silentStart    string
	appVersion     string
	updateState    string
	updateDetail   string
	updateCanCheck bool
	updateCanInst  bool
	updateShowInst bool
	diagPath       string
	diagSummary    string
	diagHasPath    bool
	quitStatus     string
	quitAvailable  bool

	// Section 2: Hotkeys status
	hkToggleReg  bool
	hkShotReg    bool
	hkPinReg     bool
	hkToggleStat string
	hkShotStat   string
	hkPinStat    string
	hkError      string
	hkHasError   bool

	// Section 4: Network Mini status
	netMiniVisible  bool
	netMiniAutoHide bool
	netMiniAnchor   string
	netMiniScreen   string
	netMiniStatus   string
	netMiniError    string
	netMiniHasErr   bool

	// Section 5: OCR & Secrets status
	ocrSecretStat  string
	ocrSecretAvail bool
	ocrSecretClear bool
	ocrEngineReady bool
	ocrEngineAvail string
	ocrEngineProv  string
	ocrEngineMode  string
	ocrEngineNote  string
	ocrTestBusy    bool
	ocrTestOK      bool
	ocrTestStatus  string

	// Section 6: Search & Index status
	idxCount      string
	idxVolumes    string
	idxService    string
	idxDetail     string
	idxError      string
	idxHasError   bool
	idxCanInstall bool

	// Section 7: Data & Storage status
	storageState  string
	storageSize   string
	storagePath   string
	storageDetail string
	storageErr    string
	storageHasErr bool
	backupSummary string
	backupDir     string
	backupLatest  string
	backupCanRest bool

	// Section 8: Platform & Diagnostics status
	diagRuntime string
	diagPerf    string
	diagLogs    string
	diagCaps    string
}

type viewSignals struct {
	activeSection *ui.Signal[string]
	status        *ui.Signal[auxState]

	// General
	runOnStartup   *ui.Signal[bool]
	theme          *ui.Signal[string]
	appearanceMode *ui.Signal[string]
	language       *ui.Signal[string]

	// Hotkeys
	hkToggle     *ui.Signal[ui.KeyShortcut]
	hkScreenshot *ui.Signal[ui.KeyShortcut]
	hkPinClip    *ui.Signal[ui.KeyShortcut]

	// Plugins
	pluginRows    *ui.Signal[[]pluginEntry]
	pluginSummary *ui.Signal[string]

	// Launchers
	launcherItems   *ui.Signal[[]launchers.Launcher]
	launcherEditID  *ui.Signal[string]
	launcherName    *ui.Signal[string]
	launcherKind    *ui.Signal[string]
	launcherTarget  *ui.Signal[string]
	launcherArgs    *ui.Signal[string]
	launcherWorkDir *ui.Signal[string]
	launcherKw      *ui.Signal[string]

	// Screenshot & Net Mini
	shotAutoCopy    *ui.Signal[bool]
	shotAutoPin     *ui.Signal[bool]
	shotAutoSave    *ui.Signal[bool]
	shotSaveDir     *ui.Signal[string]
	shotTemplate    *ui.Signal[string]
	shotQuality     *ui.Signal[string]
	shotAutoRedact  *ui.Signal[bool]
	netMiniVisible  *ui.Signal[bool]
	netMiniAutoHide *ui.Signal[bool]

	// OCR
	ocrRemote      *ui.Signal[bool]
	ocrProvider    *ui.Signal[string]
	ocrBaseURL     *ui.Signal[string]
	ocrModel       *ui.Signal[string]
	ocrSecretInput *ui.Signal[string]

	// Search
	searchExFolders  *ui.Signal[string]
	searchExPatterns *ui.Signal[string]
	searchIncExt     *ui.Signal[string]
	searchExExt      *ui.Signal[string]

	// History
	histClipEnabled *ui.Signal[bool]
	histPrivacy     *ui.Signal[bool]
	histKeepFav     *ui.Signal[bool]
	histRetainDays  *ui.Signal[string]
	histMaxMB       *ui.Signal[string]
}

type controller struct {
	deps Deps

	mu                  sync.Mutex
	win                 *mygo.Window
	uiCtx               *ui.Context
	syncSignalsFn       func()
	syncPending         atomic.Bool
	httpClient          *http.Client
	resetTimer          *time.Timer
	secretTimer         *time.Timer
	restTimer           *time.Timer
	quitTimer           *time.Timer
	deleteLauncherTimer *time.Timer
	refreshWG           sync.WaitGroup

	// Injectable hooks for deterministic tests
	readSavedOCRKey func() (string, bool, error)
	pickDirectory   func(parent *mygo.Window, defaultPath string) (string, error)
	sessionOCRKey   string

	statusMu sync.RWMutex
	status   auxState

	toasts mygoui.ToastQueue

	// State fields (mirrored into retained signals on UI thread)
	stateMu       sync.Mutex
	activeSection sectionID
	scrollState   *ui.ScrollState

	// Section 1: General form fields
	runOnStartup   bool
	theme          string
	appearanceMode string
	language       string

	// Section 2: Hotkeys form fields
	hkToggle     string
	hkScreenshot string
	hkPinClip    string

	// Section 3: Plugins form fields
	pluginRows    []pluginEntry
	pluginSummary string

	// Section Launchers form fields
	launcherItems   []launchers.Launcher
	launcherEditID  string
	launcherName    string
	launcherKind    string
	launcherTarget  string
	launcherArgs    string
	launcherWorkDir string
	launcherKw      string

	// Section 4: Screenshot & Net mini form fields
	shotAutoCopy    bool
	shotAutoPin     bool
	shotAutoSave    bool
	shotSaveDir     string
	shotTemplate    string
	shotQuality     string
	shotAutoRedact  bool
	netMiniVisible  bool
	netMiniAutoHide bool

	// Section 5: OCR form fields
	ocrRemote      bool
	ocrProvider    string
	ocrBaseURL     string
	ocrModel       string
	ocrSecretInput string

	// Section 6: Search form fields
	searchExFolders  string
	searchExPatterns string
	searchIncExt     string
	searchExExt      string

	// Section 7: History form fields
	histClipEnabled bool
	histPrivacy     bool
	histKeepFav     bool
	histRetainDays  string
	histMaxMB       string
}

func newController(deps Deps) *controller {
	c := &controller{
		deps:            deps,
		httpClient:      &http.Client{Timeout: 6 * time.Second},
		readSavedOCRKey: func() (string, bool, error) { return securestore.Read(securestore.TargetOpenAIAPIKey) },
		pickDirectory:   defaultPickDirectory,
		activeSection:   sectionGeneral,
		scrollState:     ui.NewScrollState(),
		theme:           "cloud-blue",
		appearanceMode:  "light",
		language:        "zh-CN",
		hkToggle:        "alt+q",
		hkScreenshot:    "alt+a",
		hkPinClip:       "alt+v",
		pluginSummary:   "0 / 0 启用",
		launcherKind:    string(launchers.LauncherApp),
		shotTemplate:    "fancun_{date}_{time}",
		shotQuality:     "90",
		netMiniAutoHide: true,
		ocrProvider:     "openai-compatible",
		histClipEnabled: true,
		histKeepFav:     true,
		histRetainDays:  "30",
		histMaxMB:       "1024",
		status: auxState{
			silentStart:     "开机自启默认以静默托盘模式 (--hidden) 启动",
			appVersion:      "dev",
			updateState:     "未配置更新通道",
			updateDetail:    "通过 GitHub Releases 检查 Fancun Windows 安装器",
			diagSummary:     "导出本地运行状态、指标与日志压缩包，不包含截图与密钥。",
			quitStatus:      "当前可通过系统托盘菜单退出 Fancun",
			quitAvailable:   hasQuitApplication(deps.Platform),
			hkToggleStat:    "未检测",
			hkShotStat:      "未检测",
			hkPinStat:       "未检测",
			netMiniAnchor:   "taskbar-left",
			netMiniScreen:   "cursor",
			netMiniAutoHide: true,
			netMiniStatus:   "未加载网速小窗状态",
			ocrSecretStat:   "未检测凭据存储",
			ocrEngineAvail:  "检测中",
			ocrEngineProv:   "-",
			ocrEngineMode:   "-",
			idxCount:        "0",
			idxVolumes:      "0",
			idxService:      "未加载",
			idxCanInstall:   true,
			storageState:    "未加载",
			storageSize:     "0 B",
			storagePath:     "-",
			backupSummary:   "暂无检查点",
			backupDir:       "-",
			backupLatest:    "尚无最近检查点",
			diagRuntime:     "-",
			diagPerf:        "暂无搜索耗时样本",
			diagLogs:        "-",
			diagCaps:        "-",
		},
	}

	if deps.Plugins != nil {
		list := deps.Plugins.List()
		c.pluginRows = make([]pluginEntry, 0, len(list))
		for _, m := range list {
			c.pluginRows = append(c.pluginRows, pluginEntry{
				manifest: m,
				enabled:  true,
			})
		}
	}
	if deps.Launchers != nil {
		c.launcherItems = deps.Launchers.List()
	}

	return c
}

func defaultPickDirectory(parent *mygo.Window, defaultPath string) (string, error) {
	if !mygo.App.IsReady() {
		return "", nil
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:      parent,
		Title:       "选择截图保存目录",
		DefaultPath: strings.TrimSpace(defaultPath),
		Directory:   true,
	})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return strings.TrimSpace(paths[0]), nil
}

func (c *controller) sections() []sectionMeta {
	if c.deps.Launchers == nil {
		return allSections
	}
	out := make([]sectionMeta, 0, len(allSections)+1)
	for _, sec := range allSections {
		out = append(out, sec)
		if sec.id == sectionPlugins {
			out = append(out, launchersSectionMeta)
		}
	}
	return out
}

func (c *controller) sectionMetaFor(id sectionID) sectionMeta {
	for _, sec := range c.sections() {
		if sec.id == id {
			return sec
		}
	}
	return allSections[0]
}

func (c *controller) bindWindow(win *mygo.Window) {
	c.mu.Lock()
	c.win = win
	c.mu.Unlock()
}

func (c *controller) window() *mygo.Window {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.win
}

func (c *controller) invalidate() {
	c.scheduleSync()
}

func (c *controller) scheduleSync() {
	c.mu.Lock()
	ctx := c.uiCtx
	syncFn := c.syncSignalsFn
	win := c.win
	c.mu.Unlock()

	if ctx != nil && syncFn != nil {
		if c.syncPending.CompareAndSwap(false, true) {
			ctx.Post(func() {
				c.syncPending.Store(false)
				syncFn()
			})
		}
		return
	}
	mygoui.Invalidate(win)
}

func (c *controller) runAsyncStatus(fn func()) {
	c.refreshWG.Add(1)
	go func() {
		defer c.refreshWG.Done()
		fn()
		c.scheduleSync()
	}()
}

func (c *controller) waitAsyncStatus() {
	c.refreshWG.Wait()
}

func (c *controller) cleanup() {
	c.mu.Lock()
	for _, t := range []*time.Timer{c.resetTimer, c.secretTimer, c.restTimer, c.quitTimer, c.deleteLauncherTimer} {
		if t != nil {
			t.Stop()
		}
	}
	c.resetTimer = nil
	c.secretTimer = nil
	c.restTimer = nil
	c.quitTimer = nil
	c.deleteLauncherTimer = nil
	c.win = nil
	c.mu.Unlock()

	c.statusMu.Lock()
	c.status.resetArmed = false
	c.status.clearSecretArmed = false
	c.status.restoreArmed = false
	c.status.quitArmed = false
	c.status.deleteLauncherArmed = ""
	c.statusMu.Unlock()
}

func (c *controller) snapshotStatus() auxState {
	c.statusMu.RLock()
	defer c.statusMu.RUnlock()
	return c.status
}

func (c *controller) selectSection(target sectionID) {
	for _, sec := range c.sections() {
		if sec.id == target {
			c.stateMu.Lock()
			c.activeSection = target
			c.stateMu.Unlock()
			c.scheduleSync()
			return
		}
	}
}

func (c *controller) currentSection() sectionID {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.activeSection
}

// Refresh reloads settings synchronously and refreshes service status snapshots
// asynchronously off the UI thread.
func (c *controller) Refresh() {
	c.syncFromSettings()
	c.syncLaunchersList()
	c.runAsyncStatus(c.refreshAuxStatus)
	c.scheduleSync()
}

func (c *controller) syncFromSettings() {
	if c.deps.Settings == nil {
		return
	}
	cfg := c.deps.Settings.GetSettings()
	c.applySettingsToState(cfg)
}

func (c *controller) syncLaunchersList() {
	if c.deps.Launchers == nil {
		return
	}
	items := c.deps.Launchers.List()
	c.stateMu.Lock()
	c.launcherItems = items
	c.stateMu.Unlock()
}

func appearanceModeFromTheme(theme string) string {
	switch strings.ToLower(strings.TrimSpace(theme)) {
	case "dark", "obsidian", "slate-dark":
		return "dark"
	case "system", "auto":
		return "system"
	default:
		return "light"
	}
}

func themeStyleForSelect(theme string) string {
	switch strings.ToLower(strings.TrimSpace(theme)) {
	case "light-graphite":
		return "light-graphite"
	case "professional-pink":
		return "professional-pink"
	default:
		return "cloud-blue"
	}
}

func (c *controller) applySettingsToState(cfg settings.AppSettings) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()

	// General
	c.runOnStartup = cfg.General.RunOnStartup
	c.theme = firstNonEmpty(cfg.General.Theme, "cloud-blue")
	c.appearanceMode = appearanceModeFromTheme(c.theme)
	c.language = firstNonEmpty(cfg.General.Language, "zh-CN")

	// Hotkeys
	c.hkToggle = cfg.Hotkeys.ToggleWindow
	c.hkScreenshot = cfg.Hotkeys.Screenshot
	c.hkPinClip = cfg.Hotkeys.PinClipboard

	// Plugins
	enabledCount := 0
	for i := range c.pluginRows {
		on := isPluginEnabled(cfg.Plugins.Enabled, c.pluginRows[i].manifest.ID)
		c.pluginRows[i].enabled = on
		if on {
			enabledCount++
		}
	}
	c.pluginSummary = strconv.Itoa(enabledCount) + " / " + strconv.Itoa(len(c.pluginRows)) + " 启用"

	// Screenshot
	c.shotAutoCopy = cfg.Screenshot.AutoCopy
	c.shotAutoPin = cfg.Screenshot.AutoPin
	c.shotAutoSave = cfg.Screenshot.AutoSave
	c.shotSaveDir = cfg.Screenshot.SaveDir
	c.shotTemplate = cfg.Screenshot.FilenameTemplate
	c.shotQuality = strconv.Itoa(cfg.Screenshot.Quality)
	c.shotAutoRedact = cfg.Screenshot.AutoRedact

	// OCR
	c.ocrRemote = cfg.AI.OCRModelEnabled
	c.ocrProvider = firstNonEmpty(cfg.AI.OCRProvider, "openai-compatible")
	c.ocrBaseURL = cfg.AI.OCRBaseURL
	c.ocrModel = cfg.AI.OCRModel

	// Search
	c.searchExFolders = strings.Join(cfg.Search.FileExcludeFolders, "\n")
	c.searchExPatterns = strings.Join(cfg.Search.FileExcludePatterns, "\n")
	c.searchIncExt = strings.Join(cfg.Search.FileIncludeExtensions, "\n")
	c.searchExExt = strings.Join(cfg.Search.FileExcludeExtensions, "\n")

	// History
	c.histClipEnabled = cfg.History.ClipboardEnabled
	c.histPrivacy = cfg.History.PrivacyMode
	c.histKeepFav = cfg.History.KeepFavoritesForever
	c.histRetainDays = strconv.Itoa(cfg.History.RetentionDays)
	c.histMaxMB = strconv.Itoa(cfg.History.MaxStorageMB)
}

func (c *controller) refreshAuxStatus() {
	c.refreshAppUpdateStatus()
	c.refreshPlatformStatus()
	c.refreshNetworkMiniStatus()
	c.refreshSecretsStatus()
	c.refreshOCRStatus()
	c.refreshStorageStatus()
	c.refreshReleaseStatus()
}

func (c *controller) mutateSettings(mutate func(*settings.AppSettings)) (settings.AppSettings, bool) {
	if c.deps.Settings == nil {
		c.toastError("设置服务未初始化")
		return settings.AppSettings{}, false
	}
	next := c.deps.Settings.GetSettings()
	mutate(&next)
	updated := c.deps.Settings.UpdateSettings(next)
	c.applySettingsToState(updated)
	c.scheduleSync()
	c.runAsyncStatus(c.refreshStorageStatus)
	return updated, true
}

func (c *controller) toastInfo(msg string) {
	c.toasts.Info(c.window(), msg)
}

func (c *controller) toastSuccess(msg string) {
	c.toasts.Success(c.window(), msg)
}

func (c *controller) toastWarning(msg string) {
	c.toasts.Warning(c.window(), msg)
}

func (c *controller) toastError(msg string) {
	c.toasts.Error(c.window(), msg)
}

func (c *controller) newViewSignals() *viewSignals {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	st := c.snapshotStatus()
	pluginsCopy := append([]pluginEntry(nil), c.pluginRows...)
	launchersCopy := append([]launchers.Launcher(nil), c.launcherItems...)
	return &viewSignals{
		activeSection:   ui.NewSignal(string(c.activeSection)),
		status:          ui.NewSignalFunc(st, nil),
		runOnStartup:    ui.NewSignal(c.runOnStartup),
		theme:           ui.NewSignal(themeStyleForSelect(c.theme)),
		appearanceMode:  ui.NewSignal(c.appearanceMode),
		language:        ui.NewSignal(c.language),
		hkToggle:        ui.NewSignal(parseSettingHotkeyToUI(c.hkToggle)),
		hkScreenshot:    ui.NewSignal(parseSettingHotkeyToUI(c.hkScreenshot)),
		hkPinClip:       ui.NewSignal(parseSettingHotkeyToUI(c.hkPinClip)),
		pluginRows:      ui.NewSignalFunc(pluginsCopy, nil),
		pluginSummary:   ui.NewSignal(c.pluginSummary),
		launcherItems:   ui.NewSignalFunc(launchersCopy, nil),
		launcherEditID:  ui.NewSignal(c.launcherEditID),
		launcherName:    ui.NewSignal(c.launcherName),
		launcherKind:    ui.NewSignal(firstNonEmpty(c.launcherKind, string(launchers.LauncherApp))),
		launcherTarget:  ui.NewSignal(c.launcherTarget),
		launcherArgs:    ui.NewSignal(c.launcherArgs),
		launcherWorkDir: ui.NewSignal(c.launcherWorkDir),
		launcherKw:      ui.NewSignal(c.launcherKw),
		shotAutoCopy:    ui.NewSignal(c.shotAutoCopy),
		shotAutoPin:     ui.NewSignal(c.shotAutoPin),
		shotAutoSave:    ui.NewSignal(c.shotAutoSave),
		shotSaveDir:     ui.NewSignal(c.shotSaveDir),
		shotTemplate:    ui.NewSignal(c.shotTemplate),
		shotQuality:     ui.NewSignal(c.shotQuality),
		shotAutoRedact:  ui.NewSignal(c.shotAutoRedact),
		netMiniVisible:  ui.NewSignal(st.netMiniVisible),
		netMiniAutoHide: ui.NewSignal(st.netMiniAutoHide),
		ocrRemote:       ui.NewSignal(c.ocrRemote),
		ocrProvider:     ui.NewSignal(c.ocrProvider),
		ocrBaseURL:      ui.NewSignal(c.ocrBaseURL),
		ocrModel:        ui.NewSignal(c.ocrModel),
		ocrSecretInput:  ui.NewSignal(c.ocrSecretInput),
		searchExFolders: ui.NewSignal(c.searchExFolders),
		searchExPatterns: ui.NewSignal(c.searchExPatterns),
		searchIncExt:    ui.NewSignal(c.searchIncExt),
		searchExExt:     ui.NewSignal(c.searchExExt),
		histClipEnabled: ui.NewSignal(c.histClipEnabled),
		histPrivacy:     ui.NewSignal(c.histPrivacy),
		histKeepFav:     ui.NewSignal(c.histKeepFav),
		histRetainDays:  ui.NewSignal(c.histRetainDays),
		histMaxMB:       ui.NewSignal(c.histMaxMB),
	}
}

func (c *controller) pushToViewSignals(vs *viewSignals) {
	st := c.snapshotStatus()

	c.stateMu.Lock()
	activeSec := string(c.activeSection)
	runOnStartup := c.runOnStartup
	themeSel := themeStyleForSelect(c.theme)
	appearance := c.appearanceMode
	lang := c.language
	hkToggle := parseSettingHotkeyToUI(c.hkToggle)
	hkShot := parseSettingHotkeyToUI(c.hkScreenshot)
	hkPin := parseSettingHotkeyToUI(c.hkPinClip)
	pluginsCopy := append([]pluginEntry(nil), c.pluginRows...)
	pluginSum := c.pluginSummary
	launchersCopy := append([]launchers.Launcher(nil), c.launcherItems...)
	lEditID := c.launcherEditID
	lName := c.launcherName
	lKind := firstNonEmpty(c.launcherKind, string(launchers.LauncherApp))
	lTarget := c.launcherTarget
	lArgs := c.launcherArgs
	lWorkDir := c.launcherWorkDir
	lKw := c.launcherKw
	shotCopy := c.shotAutoCopy
	shotPin := c.shotAutoPin
	shotSave := c.shotAutoSave
	shotDir := c.shotSaveDir
	shotTpl := c.shotTemplate
	shotQual := c.shotQuality
	shotRedact := c.shotAutoRedact
	c.netMiniVisible = st.netMiniVisible
	c.netMiniAutoHide = st.netMiniAutoHide
	ocrRem := c.ocrRemote
	ocrProv := c.ocrProvider
	ocrBase := c.ocrBaseURL
	ocrMod := c.ocrModel
	ocrSec := c.ocrSecretInput
	srchExF := c.searchExFolders
	srchExP := c.searchExPatterns
	srchIncE := c.searchIncExt
	srchExE := c.searchExExt
	hClip := c.histClipEnabled
	hPriv := c.histPrivacy
	hKeep := c.histKeepFav
	hDays := c.histRetainDays
	hMB := c.histMaxMB
	c.stateMu.Unlock()

	vs.activeSection.Set(activeSec)
	vs.status.Set(st)
	vs.runOnStartup.Set(runOnStartup)
	vs.theme.Set(themeSel)
	vs.appearanceMode.Set(appearance)
	vs.language.Set(lang)
	vs.hkToggle.Set(hkToggle)
	vs.hkScreenshot.Set(hkShot)
	vs.hkPinClip.Set(hkPin)
	vs.pluginRows.Set(pluginsCopy)
	vs.pluginSummary.Set(pluginSum)
	vs.launcherItems.Set(launchersCopy)
	vs.launcherEditID.Set(lEditID)
	vs.launcherName.Set(lName)
	vs.launcherKind.Set(lKind)
	vs.launcherTarget.Set(lTarget)
	vs.launcherArgs.Set(lArgs)
	vs.launcherWorkDir.Set(lWorkDir)
	vs.launcherKw.Set(lKw)
	vs.shotAutoCopy.Set(shotCopy)
	vs.shotAutoPin.Set(shotPin)
	vs.shotAutoSave.Set(shotSave)
	vs.shotSaveDir.Set(shotDir)
	vs.shotTemplate.Set(shotTpl)
	vs.shotQuality.Set(shotQual)
	vs.shotAutoRedact.Set(shotRedact)
	vs.netMiniVisible.Set(st.netMiniVisible)
	vs.netMiniAutoHide.Set(st.netMiniAutoHide)
	vs.ocrRemote.Set(ocrRem)
	vs.ocrProvider.Set(ocrProv)
	vs.ocrBaseURL.Set(ocrBase)
	vs.ocrModel.Set(ocrMod)
	vs.ocrSecretInput.Set(ocrSec)
	vs.searchExFolders.Set(srchExF)
	vs.searchExPatterns.Set(srchExP)
	vs.searchIncExt.Set(srchIncE)
	vs.searchExExt.Set(srchExE)
	vs.histClipEnabled.Set(hClip)
	vs.histPrivacy.Set(hPriv)
	vs.histKeepFav.Set(hKeep)
	vs.histRetainDays.Set(hDays)
	vs.histMaxMB.Set(hMB)
}

func (c *controller) render() {
	ctx := ui.Current()
	mygoui.Apply()
	c.toasts.Bind()

	vs := c.newViewSignals()
	var scrollEl ui.Element
	var scrollMounted bool

	syncOnUI := func() {
		c.pushToViewSignals(vs)
	}

	c.mu.Lock()
	c.uiCtx = ctx
	c.syncSignalsFn = syncOnUI
	c.mu.Unlock()
	c.syncPending.Store(false)

	ui.OnCleanup(func() {
		c.mu.Lock()
		if c.uiCtx == ctx {
			c.uiCtx = nil
			c.syncSignalsFn = nil
		}
		c.mu.Unlock()
	})

	// Keep controller.activeSection synced and reset scroll offset when switching tabs.
	ui.Effect(func() {
		next := sectionID(vs.activeSection.Get())
		c.stateMu.Lock()
		changed := c.activeSection != next
		c.activeSection = next
		c.stateMu.Unlock()
		if changed && scrollMounted {
			scrollEl.ScrollTo(0, 0)
		}
	})

	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Align(s.Stretch),
		s.Background(s.Palette.Background),
		s.Overflow(s.Clip),
	).Children(func() {
		c.renderSidebar(vs, syncOnUI)
		mygoui.DividerV()

		ui.Column().Style(
			s.Grow(1),
			s.Basis(0),
			s.MinWidth(0),
			s.AlignSelf(s.Stretch),
			s.Background(s.Palette.Background),
			s.Overflow(s.Clip),
		).Children(func() {
			ui.Dynamic(func() {
				meta := c.sectionMetaFor(sectionID(vs.activeSection.Get()))
				mygoui.PageHeader(meta.label, meta.subtitle, nil)
			})
			mygoui.DividerH()

			scrollEl = ui.ScrollView().
				TrackScroll(c.scrollState).
				Style(
					s.Grow(1),
					s.MinWidth(0),
					s.MinHeight(0),
					s.AlignSelf(s.Stretch),
				)
			scrollMounted = true
			scrollEl.Children(func() {
				ui.Column().Style(
					s.AlignSelf(s.Stretch),
					s.MinWidth(0),
					s.Padding(16, 20, 24, 20),
					s.Gap(14),
				).Children(func() {
					ui.Dynamic(func() {
						switch sectionID(vs.activeSection.Get()) {
						case sectionGeneral:
							c.renderGeneralSection(vs, syncOnUI)
						case sectionHotkeys:
							c.renderHotkeysSection(vs, syncOnUI)
						case sectionPlugins:
							c.renderPluginsSection(vs, syncOnUI)
						case sectionLaunchers:
							c.renderLaunchersSection(vs, syncOnUI)
						case sectionCaptureNet:
							c.renderCaptureNetSection(vs, syncOnUI)
						case sectionOCR:
							c.renderOCRSection(vs, syncOnUI)
						case sectionSearch:
							c.renderSearchSection(vs, syncOnUI)
						case sectionStorage:
							c.renderStorageSection(vs, syncOnUI)
						case sectionDiagnostics:
							c.renderDiagnosticsSection(vs, syncOnUI)
						}
					})
				})
			})
		})
	})
}

func (c *controller) renderSidebar(vs *viewSignals, syncOnUI func()) {
	sections := c.sections()
	ui.Column().Style(
		s.Width(208),
		s.NoShrink(true),
		s.AlignSelf(s.Stretch),
		s.Padding(14, 10),
		s.Gap(8),
		s.Background(s.Palette.Surface),
	).Children(func() {
		ui.Row().Style(
			s.Gap(8),
			s.Align(s.Center),
			s.Padding(4, 8, 6, 8),
			s.NoShrink(true),
		).Children(func() {
			ui.Icon(lucide.Settings()).Style(s.Width(18), s.Height(18), s.TextColor(s.Palette.Accent), s.NoShrink(true))
			ui.Text("设置中心").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text), s.NoWrap(true))
		})

		ui.Sidebar(vs.activeSection, func() {
			ui.SidebarSection("配置项", nil, func() {
				for _, sec := range sections {
					ui.SidebarItem(string(sec.id), sec.icon(), sec.label)
				}
			})
		}).Style(
			s.Grow(1),
			s.MinHeight(0),
			s.Width(s.Fill),
		)

		mygoui.DividerH()

		mygoui.Button("刷新全部状态", mygoui.ButtonProps{
			Variant: mygoui.BtnFilled,
			Size:    mygoui.SizeMiddle,
			Icon:    lucide.RefreshCw(),
			OnClick: func() {
				c.syncFromSettings()
				c.syncLaunchersList()
				syncOnUI()
				c.runAsyncStatus(func() {
					c.refreshAuxStatus()
					c.toastSuccess("设置与运行状态已刷新")
				})
			},
		}).Style(s.AlignSelf(s.Stretch), s.NoShrink(true))
	})
}

// Reusable layout primitives guaranteed not to overflow horizontally.

func renderToggleRow(title, description string, value *ui.Signal[bool], onChange func(bool)) {
	ui.Row().Style(
		s.Gap(12),
		s.Align(s.Center),
		s.Padding(10, 12),
		s.Radius(8),
		s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.025), s.RGBA(255, 255, 255, 0.03))),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border.Alpha(0.7)),
		s.Hover(s.BorderColor(s.Palette.Border)),
		s.AlignSelf(s.Stretch),
		s.MinWidth(0),
		s.NoShrink(true),
	).Children(func() {
		ui.Column().Style(s.Gap(2), s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
			ui.Text(mygoui.SingleLineText(title)).Style(
				s.FontSize(13),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.Text),
				s.NoWrap(true),
			)
			if desc := mygoui.SingleLineText(description); desc != "" {
				ui.Text(desc).Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted))
			}
		})
		sw := ui.Switch(value, "").Label(title).Style(s.NoShrink(true))
		if onChange != nil {
			sw.OnChange(func() {
				onChange(value.Peek())
			})
		}
	})
}

func renderLabeledField(label string, content func()) {
	ui.Column().Style(
		s.Gap(6),
		s.Grow(1),
		s.Basis(0),
		s.MinWidth(0),
		s.Align(s.Stretch),
	).Children(func() {
		ui.Text(mygoui.SingleLineText(label)).Style(
			s.FontSize(12),
			s.FontWeight(s.Semibold),
			s.TextColor(s.Palette.Text),
			s.NoWrap(true),
		)
		if content != nil {
			content()
		}
	})
}

func renderStatusRow(label, value string, tagText string, tagColor mygoui.TagColor) {
	ui.Row().Style(
		s.Padding(8, 12),
		s.Gap(10),
		s.Align(s.Center),
		s.Radius(6),
		s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.025), s.RGBA(255, 255, 255, 0.03))),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border.Alpha(0.7)),
		s.AlignSelf(s.Stretch),
		s.MinWidth(0),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(mygoui.SingleLineText(label)).Style(
			s.FontSize(12),
			s.TextColor(s.Palette.TextMuted),
			s.Width(104),
			s.NoShrink(true),
			s.NoWrap(true),
		)
		ui.Text(mygoui.SingleLineText(value)).Style(
			s.FontSize(12.5),
			s.FontWeight(s.Medium),
			s.TextColor(s.Palette.Text),
			s.Grow(1),
			s.Basis(0),
			s.MinWidth(0),
			s.SingleLine(true),
			s.Ellipsis("…"),
		)
		if tagText != "" {
			mygoui.Tag(tagText, tagColor)
		}
	})
}

func dangerButton(label string, armed bool, disabled bool, onClick func()) ui.Element {
	variant := mygoui.BtnDefault
	if armed {
		variant = mygoui.BtnDanger
	}
	return mygoui.Button(label, mygoui.ButtonProps{
		Variant:  variant,
		Size:     mygoui.SizeSmall,
		Disabled: disabled,
		OnClick:  onClick,
	})
}

func isPluginEnabled(enabled map[string]bool, id string) bool {
	if enabled == nil {
		return true
	}
	val, ok := enabled[strings.ToLower(strings.TrimSpace(id))]
	return !ok || val
}

func splitLines(raw string) []string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func hasQuitApplication(p *platform.Service) bool {
	if p == nil {
		return false
	}
	return p.CanQuitApplication()
}
