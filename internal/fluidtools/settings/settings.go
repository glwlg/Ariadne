package settingsui

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fancun/internal/appupdate"
	"fancun/internal/filesearch"
	"fancun/internal/fluiduiapp"
	"fancun/internal/migration"
	"fancun/internal/ocr"
	"fancun/internal/platform"
	"fancun/internal/plugins"
	"fancun/internal/release"
	"fancun/internal/secrets"
	"fancun/internal/settings"
	"fancun/internal/toolwindows"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	fluidwin "github.com/wailsapp/wails/v3/pkg/fluidui/window"
)

const (
	armedWindowDuration = 5 * time.Second
	bannerHideDuration  = 4 * time.Second
)

type sectionID string

const (
	sectionGeneral     sectionID = "general"
	sectionHotkeys     sectionID = "hotkeys"
	sectionPlugins     sectionID = "plugins"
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
	icon     lucide.Icon
}

var allSections = []sectionMeta{
	{id: sectionGeneral, label: "通用与更新", subtitle: "开机自启、外观偏好、应用更新与诊断", icon: lucide.Settings},
	{id: sectionHotkeys, label: "快捷键", subtitle: "全局唤起、区域截图与剪贴板贴图热键", icon: lucide.Keyboard},
	{id: sectionPlugins, label: "插件", subtitle: "内置命令与工具窗口启用开关", icon: lucide.Puzzle},
	{id: sectionCaptureNet, label: "截图与网速小窗", subtitle: "截图动作、自动打码与贴边网速小窗", icon: lucide.Camera},
	{id: sectionOCR, label: "OCR 模型", subtitle: "远端视觉模型、安全密钥与引擎状态", icon: lucide.ScanText},
	{id: sectionSearch, label: "搜索与索引", subtitle: "本机文件索引状态与过滤规则", icon: lucide.Search},
	{id: sectionStorage, label: "数据与存储", subtitle: "历史保留策略、存储状态、迁移与回滚检查点", icon: lucide.Database},
	{id: sectionDiagnostics, label: "平台与诊断", subtitle: "运行环境、搜索性能、日志与旧版冲突处理", icon: lucide.HardDrive},
}

// Deps bundles the backend services used by the native Settings Center window.
type Deps struct {
	Settings    *settings.Service
	Secrets     *secrets.Service
	Plugins     *plugins.Service
	FileSearch  *filesearch.Service
	ToolWindows *toolwindows.Service
	Platform    *platform.Service
	Migration   *migration.Service
	Release     *release.Service
	AppUpdate   *appupdate.Service
	OCR         *ocr.Service
	CopyText    func(string) bool
}

// NewContent constructs the Wails v3.2.0 FluidUI Settings Center window content
// along with a refresh callback suitable for re-syncing state when shown.
func NewContent(deps Deps) (application.Content, func()) {
	ctrl := newController(deps)
	ctrl.Refresh()

	content := fluidwin.Content(
		ctrl.buildTree,
		fluidwin.WithView(func(v *fluidwin.View) {
			v.ShowTheme(fluiduiapp.LightTheme())
			ctrl.attachView(v)
		}),
	)
	return content, ctrl.Refresh
}

type pluginEntry struct {
	manifest plugins.PluginManifest
	enabled  *fluidui.Property[bool]
}

type controller struct {
	deps Deps

	mu      sync.Mutex
	view    *fluidwin.View
	syncing atomic.Bool

	activeSection sectionID
	sectionVis    map[sectionID]*fluidui.Property[bool]
	navVariants   map[sectionID]*fluidui.Property[fluidui.Variant]

	headerTitleProp    *fluidui.Property[string]
	headerSubtitleProp *fluidui.Property[string]

	// Banner notification
	bannerTextProp *fluidui.Property[string]
	bannerVisProp  *fluidui.Property[bool]
	bannerToneProp *fluidui.Property[color.NRGBA]
	bannerTimer    *time.Timer

	// Confirmation timers & labels
	resetArmed        bool
	resetTimer        *time.Timer
	resetBtnLabelProp *fluidui.Property[string]
	resetBtnVarProp   *fluidui.Property[fluidui.Variant]

	clearSecretArmed        bool
	clearSecretTimer        *time.Timer
	clearSecretBtnLabelProp *fluidui.Property[string]
	clearSecretBtnVarProp   *fluidui.Property[fluidui.Variant]

	restoreArmed        bool
	restoreTimer        *time.Timer
	restoreBtnLabelProp *fluidui.Property[string]
	restoreBtnVarProp   *fluidui.Property[fluidui.Variant]

	handoffArmed        bool
	handoffTimer        *time.Timer
	handoffBtnLabelProp *fluidui.Property[string]
	handoffBtnVarProp   *fluidui.Property[fluidui.Variant]

	// Section 1: General & Update
	runOnStartupProp   *fluidui.Property[bool]
	silentStartProp    *fluidui.Property[string]
	themeProp          *fluidui.Property[string]
	languageProp       *fluidui.Property[string]
	appVersionProp     *fluidui.Property[string]
	updateStateProp    *fluidui.Property[string]
	updateDetailProp   *fluidui.Property[string]
	updateCanCheckProp *fluidui.Property[bool]
	updateCanInstProp  *fluidui.Property[bool]
	updateShowInstProp *fluidui.Property[bool]
	diagPathProp       *fluidui.Property[string]
	diagSummaryProp    *fluidui.Property[string]
	diagHasPathProp    *fluidui.Property[bool]
	quitStatusProp     *fluidui.Property[string]
	quitAvailableProp  *fluidui.Property[bool]

	// Section 2: Hotkeys
	hkToggleProp     *fluidui.Property[string]
	hkScreenshotProp *fluidui.Property[string]
	hkPinClipProp    *fluidui.Property[string]
	hkToggleStatProp *fluidui.Property[string]
	hkShotStatProp   *fluidui.Property[string]
	hkPinStatProp    *fluidui.Property[string]
	hkErrorProp      *fluidui.Property[string]
	hkHasErrorProp   *fluidui.Property[bool]

	// Section 3: Plugins
	pluginRows       []pluginEntry
	pluginSummaryProp *fluidui.Property[string]

	// Section 4: Screenshot & Network Mini
	shotAutoCopyProp   *fluidui.Property[bool]
	shotAutoPinProp    *fluidui.Property[bool]
	shotAutoSaveProp   *fluidui.Property[bool]
	shotSaveDirProp    *fluidui.Property[string]
	shotTemplateProp   *fluidui.Property[string]
	shotQualityProp    *fluidui.Property[string]
	shotAutoRedactProp *fluidui.Property[bool]
	shotRedactPhnProp  *fluidui.Property[bool]
	shotRedactKwProp   *fluidui.Property[string]

	netMiniVisibleProp  *fluidui.Property[bool]
	netMiniAutoHideProp *fluidui.Property[bool]
	netMiniStatusProp   *fluidui.Property[string]
	netMiniErrorProp    *fluidui.Property[string]
	netMiniHasErrProp   *fluidui.Property[bool]
	netAnchorVariants   map[string]*fluidui.Property[fluidui.Variant]
	netScreenVariants   map[string]*fluidui.Property[fluidui.Variant]

	// Section 5: OCR Model & Secrets
	ocrRemoteProp      *fluidui.Property[bool]
	ocrProviderProp    *fluidui.Property[string]
	ocrBaseURLProp     *fluidui.Property[string]
	ocrModelProp       *fluidui.Property[string]
	ocrSecretInputProp *fluidui.Property[string]
	ocrSecretStatProp  *fluidui.Property[string]
	ocrSecretAvailProp *fluidui.Property[bool]
	ocrSecretClearProp *fluidui.Property[bool]
	ocrEngineAvailProp *fluidui.Property[string]
	ocrEngineProvProp  *fluidui.Property[string]
	ocrEngineModeProp  *fluidui.Property[string]
	ocrEngineNoteProp  *fluidui.Property[string]

	// Section 6: Search & Index
	searchExFoldersProp  *fluidui.Property[string]
	searchExPatternsProp *fluidui.Property[string]
	searchIncExtProp     *fluidui.Property[string]
	searchExExtProp      *fluidui.Property[string]
	idxCountProp         *fluidui.Property[string]
	idxVolumesProp       *fluidui.Property[string]
	idxServiceProp       *fluidui.Property[string]
	idxDetailProp        *fluidui.Property[string]
	idxErrorProp         *fluidui.Property[string]
	idxHasErrorProp      *fluidui.Property[bool]
	idxCanInstallProp    *fluidui.Property[bool]

	// Section 7: Data & Storage
	histClipEnabledProp *fluidui.Property[bool]
	histPrivacyProp     *fluidui.Property[bool]
	histKeepFavProp     *fluidui.Property[bool]
	histRetainDaysProp  *fluidui.Property[string]
	histMaxMBProp       *fluidui.Property[string]

	storageStateProp    *fluidui.Property[string]
	storageSizeProp     *fluidui.Property[string]
	storagePathProp     *fluidui.Property[string]
	storageDetailProp   *fluidui.Property[string]
	storageErrProp      *fluidui.Property[string]
	storageHasErrProp   *fluidui.Property[bool]
	migrationConfigProp *fluidui.Property[string]
	migrationDataProp   *fluidui.Property[string]
	migrationNoteProp   *fluidui.Property[string]
	migrationCanCfgProp *fluidui.Property[bool]
	migrationCanDatProp *fluidui.Property[bool]
	backupSummaryProp   *fluidui.Property[string]
	backupDirProp       *fluidui.Property[string]
	backupLatestProp    *fluidui.Property[string]
	backupCanRestProp   *fluidui.Property[bool]

	// Section 8: Platform & Diagnostics
	diagRuntimeProp *fluidui.Property[string]
	diagPerfProp    *fluidui.Property[string]
	diagLogsProp    *fluidui.Property[string]
	diagCapsProp    *fluidui.Property[string]
	diagLegacyProp  *fluidui.Property[string]
	diagShowHandProp *fluidui.Property[bool]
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

func newController(deps Deps) *controller {
	c := &controller{
		deps:                    deps,
		activeSection:           sectionGeneral,
		sectionVis:              make(map[sectionID]*fluidui.Property[bool], len(allSections)),
		navVariants:             make(map[sectionID]*fluidui.Property[fluidui.Variant], len(allSections)),
		headerTitleProp:         fluidui.NewProperty(allSections[0].label),
		headerSubtitleProp:      fluidui.NewProperty(allSections[0].subtitle),
		bannerTextProp:          fluidui.NewProperty(""),
		bannerVisProp:           fluidui.NewProperty(false),
		bannerToneProp:          fluidui.NewProperty(fluiduiapp.ColorPrimaryInk),
		resetBtnLabelProp:       fluidui.NewProperty("重置全部设置"),
		resetBtnVarProp:         fluidui.NewProperty(fluidui.Outline),
		clearSecretBtnLabelProp: fluidui.NewProperty("清除密钥"),
		clearSecretBtnVarProp:   fluidui.NewProperty(fluidui.Outline),
		restoreBtnLabelProp:     fluidui.NewProperty("恢复最近检查点"),
		restoreBtnVarProp:       fluidui.NewProperty(fluidui.Outline),
		handoffBtnLabelProp:     fluidui.NewProperty("交接旧版热键冲突"),
		handoffBtnVarProp:       fluidui.NewProperty(fluidui.Outline),

		runOnStartupProp:   fluidui.NewProperty(false),
		silentStartProp:    fluidui.NewProperty("开机自启默认以静默托盘模式 (--hidden) 启动"),
		themeProp:          fluidui.NewProperty("cloud-blue"),
		languageProp:       fluidui.NewProperty("zh-CN"),
		appVersionProp:     fluidui.NewProperty("dev"),
		updateStateProp:    fluidui.NewProperty("未配置更新通道"),
		updateDetailProp:   fluidui.NewProperty("通过 GitHub Releases 检查 Fancun Windows 安装器"),
		updateCanCheckProp: fluidui.NewProperty(false),
		updateCanInstProp:  fluidui.NewProperty(false),
		updateShowInstProp: fluidui.NewProperty(false),
		diagPathProp:       fluidui.NewProperty(""),
		diagSummaryProp:    fluidui.NewProperty("导出本地运行状态、指标与日志压缩包，不包含截图与密钥。"),
		diagHasPathProp:    fluidui.NewProperty(false),
		quitStatusProp:     fluidui.NewProperty("当前可通过系统托盘菜单退出 Fancun"),
		quitAvailableProp:  fluidui.NewProperty(hasQuitApplication(deps.Platform)),

		hkToggleProp:     fluidui.NewProperty("alt+q"),
		hkScreenshotProp: fluidui.NewProperty("alt+a"),
		hkPinClipProp:    fluidui.NewProperty("alt+v"),
		hkToggleStatProp: fluidui.NewProperty("未检测"),
		hkShotStatProp:   fluidui.NewProperty("未检测"),
		hkPinStatProp:    fluidui.NewProperty("未检测"),
		hkErrorProp:      fluidui.NewProperty(""),
		hkHasErrorProp:   fluidui.NewProperty(false),

		pluginSummaryProp: fluidui.NewProperty("0 / 0 启用"),

		shotAutoCopyProp:   fluidui.NewProperty(false),
		shotAutoPinProp:    fluidui.NewProperty(false),
		shotAutoSaveProp:   fluidui.NewProperty(false),
		shotSaveDirProp:    fluidui.NewProperty(""),
		shotTemplateProp:   fluidui.NewProperty("fancun_{date}_{time}"),
		shotQualityProp:    fluidui.NewProperty("90"),
		shotAutoRedactProp: fluidui.NewProperty(false),
		shotRedactPhnProp:  fluidui.NewProperty(true),
		shotRedactKwProp:   fluidui.NewProperty(""),

		netMiniVisibleProp:  fluidui.NewProperty(false),
		netMiniAutoHideProp: fluidui.NewProperty(true),
		netMiniStatusProp:   fluidui.NewProperty("未加载网速小窗状态"),
		netMiniErrorProp:    fluidui.NewProperty(""),
		netMiniHasErrProp:   fluidui.NewProperty(false),
		netAnchorVariants:   make(map[string]*fluidui.Property[fluidui.Variant], len(netMiniAnchors)),
		netScreenVariants:   make(map[string]*fluidui.Property[fluidui.Variant], len(netMiniScreenModes)),

		ocrRemoteProp:      fluidui.NewProperty(false),
		ocrProviderProp:    fluidui.NewProperty("openai-compatible"),
		ocrBaseURLProp:     fluidui.NewProperty(""),
		ocrModelProp:       fluidui.NewProperty(""),
		ocrSecretInputProp: fluidui.NewProperty(""),
		ocrSecretStatProp:  fluidui.NewProperty("未检测凭据存储"),
		ocrSecretAvailProp: fluidui.NewProperty(false),
		ocrSecretClearProp: fluidui.NewProperty(false),
		ocrEngineAvailProp: fluidui.NewProperty("检测中"),
		ocrEngineProvProp:  fluidui.NewProperty("-"),
		ocrEngineModeProp:  fluidui.NewProperty("-"),
		ocrEngineNoteProp:  fluidui.NewProperty(""),

		searchExFoldersProp:  fluidui.NewProperty(""),
		searchExPatternsProp: fluidui.NewProperty(""),
		searchIncExtProp:     fluidui.NewProperty(""),
		searchExExtProp:      fluidui.NewProperty(""),
		idxCountProp:         fluidui.NewProperty("0"),
		idxVolumesProp:       fluidui.NewProperty("0"),
		idxServiceProp:       fluidui.NewProperty("未加载"),
		idxDetailProp:        fluidui.NewProperty(""),
		idxErrorProp:         fluidui.NewProperty(""),
		idxHasErrorProp:      fluidui.NewProperty(false),
		idxCanInstallProp:    fluidui.NewProperty(true),

		histClipEnabledProp: fluidui.NewProperty(true),
		histPrivacyProp:     fluidui.NewProperty(false),
		histKeepFavProp:     fluidui.NewProperty(true),
		histRetainDaysProp:  fluidui.NewProperty("30"),
		histMaxMBProp:       fluidui.NewProperty("1024"),

		storageStateProp:    fluidui.NewProperty("未加载"),
		storageSizeProp:     fluidui.NewProperty("0 B"),
		storagePathProp:     fluidui.NewProperty(""),
		storageDetailProp:   fluidui.NewProperty(""),
		storageErrProp:      fluidui.NewProperty(""),
		storageHasErrProp:   fluidui.NewProperty(false),
		migrationConfigProp: fluidui.NewProperty("未发现旧版配置"),
		migrationDataProp:   fluidui.NewProperty("未发现旧版历史数据"),
		migrationNoteProp:   fluidui.NewProperty("仅复制旧版数据，不会删除或修改旧目录。"),
		migrationCanCfgProp: fluidui.NewProperty(false),
		migrationCanDatProp: fluidui.NewProperty(false),
		backupSummaryProp:   fluidui.NewProperty("暂无检查点"),
		backupDirProp:       fluidui.NewProperty(""),
		backupLatestProp:    fluidui.NewProperty("尚无最近检查点"),
		backupCanRestProp:   fluidui.NewProperty(false),

		diagRuntimeProp:  fluidui.NewProperty("-"),
		diagPerfProp:     fluidui.NewProperty("暂无搜索耗时样本"),
		diagLogsProp:     fluidui.NewProperty("-"),
		diagCapsProp:     fluidui.NewProperty("-"),
		diagLegacyProp:   fluidui.NewProperty("未发现旧版运行时冲突"),
		diagShowHandProp: fluidui.NewProperty(false),
	}

	for _, s := range allSections {
		active := s.id == sectionGeneral
		c.sectionVis[s.id] = fluidui.NewProperty(active)
		v := fluidui.Outline
		if active {
			v = fluidui.Default
		}
		c.navVariants[s.id] = fluidui.NewProperty(v)
	}
	for _, a := range netMiniAnchors {
		v := fluidui.Outline
		if a.id == "taskbar-left" {
			v = fluidui.Default
		}
		c.netAnchorVariants[a.id] = fluidui.NewProperty(v)
	}
	for _, m := range netMiniScreenModes {
		v := fluidui.Outline
		if m.id == "cursor" {
			v = fluidui.Default
		}
		c.netScreenVariants[m.id] = fluidui.NewProperty(v)
	}

	if deps.Plugins != nil {
		list := deps.Plugins.List()
		c.pluginRows = make([]pluginEntry, 0, len(list))
		for _, m := range list {
			c.pluginRows = append(c.pluginRows, pluginEntry{
				manifest: m,
				enabled:  fluidui.NewProperty(true),
			})
		}
	}

	return c
}

func (c *controller) attachView(v *fluidwin.View) {
	if v == nil || v.UI == nil {
		return
	}
	c.mu.Lock()
	c.view = v
	c.mu.Unlock()

	for _, s := range allSections {
		bindVariant(v.UI, navButtonID(s.id), c.navVariants[s.id])
	}
	for _, a := range netMiniAnchors {
		bindVariant(v.UI, netAnchorButtonID(a.id), c.netAnchorVariants[a.id])
	}
	for _, m := range netMiniScreenModes {
		bindVariant(v.UI, netScreenButtonID(m.id), c.netScreenVariants[m.id])
	}
	bindVariant(v.UI, "settings-reset-btn", c.resetBtnVarProp)
	bindVariant(v.UI, "settings-ocr-clear-secret-btn", c.clearSecretBtnVarProp)
	bindVariant(v.UI, "settings-backup-restore-btn", c.restoreBtnVarProp)
	bindVariant(v.UI, "settings-legacy-handoff-btn", c.handoffBtnVarProp)
	fluiduiapp.BindAccentColor(v.UI, "settings-banner-text", c.bannerToneProp)

	prevClose := v.Close
	v.Close = func() {
		c.close()
		if prevClose != nil {
			prevClose()
		}
	}
}

func (c *controller) close() {
	c.mu.Lock()
	for _, t := range []*time.Timer{c.bannerTimer, c.resetTimer, c.clearSecretTimer, c.restoreTimer, c.handoffTimer} {
		if t != nil {
			t.Stop()
		}
	}
	c.bannerTimer = nil
	c.resetTimer = nil
	c.clearSecretTimer = nil
	c.restoreTimer = nil
	c.handoffTimer = nil
	c.view = nil
	c.mu.Unlock()
}

func (c *controller) selectSection(target sectionID) {
	var meta sectionMeta
	found := false
	for _, s := range allSections {
		if s.id == target {
			meta = s
			found = true
			break
		}
	}
	if !found {
		return
	}

	c.mu.Lock()
	c.activeSection = target
	c.mu.Unlock()

	c.headerTitleProp.Set(meta.label)
	c.headerSubtitleProp.Set(meta.subtitle)

	for _, s := range allSections {
		active := s.id == target
		c.sectionVis[s.id].Set(active)
		if active {
			c.navVariants[s.id].Set(fluidui.Default)
		} else {
			c.navVariants[s.id].Set(fluidui.Outline)
		}
	}
}

func (c *controller) currentSection() sectionID {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.activeSection
}

// Refresh reloads settings synchronously and refreshes service status snapshots.
func (c *controller) Refresh() {
	c.syncFromSettings()
	c.refreshAuxStatus()
}

func (c *controller) syncFromSettings() {
	if c.deps.Settings == nil {
		return
	}
	cfg := c.deps.Settings.GetSettings()
	c.applySettingsToProps(cfg)
}

func (c *controller) applySettingsToProps(cfg settings.AppSettings) {
	c.syncing.Store(true)
	defer c.syncing.Store(false)

	// General
	c.runOnStartupProp.Set(cfg.General.RunOnStartup)
	c.themeProp.Set(firstNonEmpty(cfg.General.Theme, "cloud-blue"))
	c.languageProp.Set(firstNonEmpty(cfg.General.Language, "zh-CN"))

	// Hotkeys
	c.hkToggleProp.Set(cfg.Hotkeys.ToggleWindow)
	c.hkScreenshotProp.Set(cfg.Hotkeys.Screenshot)
	c.hkPinClipProp.Set(cfg.Hotkeys.PinClipboard)

	// Plugins
	enabledCount := 0
	for _, row := range c.pluginRows {
		on := isPluginEnabled(cfg.Plugins.Enabled, row.manifest.ID)
		row.enabled.Set(on)
		if on {
			enabledCount++
		}
	}
	c.pluginSummaryProp.Set(fmt.Sprintf("%d / %d 启用", enabledCount, len(c.pluginRows)))

	// Screenshot
	c.shotAutoCopyProp.Set(cfg.Screenshot.AutoCopy)
	c.shotAutoPinProp.Set(cfg.Screenshot.AutoPin)
	c.shotAutoSaveProp.Set(cfg.Screenshot.AutoSave)
	c.shotSaveDirProp.Set(cfg.Screenshot.SaveDir)
	c.shotTemplateProp.Set(cfg.Screenshot.FilenameTemplate)
	c.shotQualityProp.Set(strconv.Itoa(cfg.Screenshot.Quality))
	c.shotAutoRedactProp.Set(cfg.Screenshot.AutoRedact)
	c.shotRedactPhnProp.Set(cfg.Screenshot.RedactPhones)
	c.shotRedactKwProp.Set(strings.Join(cfg.Screenshot.RedactKeywords, "\n"))

	// OCR
	c.ocrRemoteProp.Set(cfg.AI.OCRModelEnabled)
	c.ocrProviderProp.Set(firstNonEmpty(cfg.AI.OCRProvider, "openai-compatible"))
	c.ocrBaseURLProp.Set(cfg.AI.OCRBaseURL)
	c.ocrModelProp.Set(cfg.AI.OCRModel)

	// Search
	c.searchExFoldersProp.Set(strings.Join(cfg.Search.FileExcludeFolders, "\n"))
	c.searchExPatternsProp.Set(strings.Join(cfg.Search.FileExcludePatterns, "\n"))
	c.searchIncExtProp.Set(strings.Join(cfg.Search.FileIncludeExtensions, "\n"))
	c.searchExExtProp.Set(strings.Join(cfg.Search.FileExcludeExtensions, "\n"))

	// History
	c.histClipEnabledProp.Set(cfg.History.ClipboardEnabled)
	c.histPrivacyProp.Set(cfg.History.PrivacyMode)
	c.histKeepFavProp.Set(cfg.History.KeepFavoritesForever)
	c.histRetainDaysProp.Set(strconv.Itoa(cfg.History.RetentionDays))
	c.histMaxMBProp.Set(strconv.Itoa(cfg.History.MaxStorageMB))
}

func (c *controller) refreshAuxStatus() {
	c.refreshAppUpdateStatus()
	c.refreshPlatformStatus()
	c.refreshNetworkMiniStatus()
	c.refreshSecretsStatus()
	c.refreshOCRStatus()
	c.refreshStorageAndMigrationStatus()
	c.refreshReleaseStatus()
}

func (c *controller) mutateSettings(mutate func(*settings.AppSettings)) (settings.AppSettings, bool) {
	if c.deps.Settings == nil {
		c.showBanner("设置服务未初始化", fluiduiapp.ColorDanger)
		return settings.AppSettings{}, false
	}
	next := c.deps.Settings.GetSettings()
	mutate(&next)
	updated := c.deps.Settings.UpdateSettings(next)
	c.applySettingsToProps(updated)
	c.refreshStorageAndMigrationStatus()
	return updated, true
}

func (c *controller) invalidate() {
	c.mu.Lock()
	v := c.view
	c.mu.Unlock()
	if v != nil {
		v.Invalidate()
	}
}

func (c *controller) showBanner(msg string, tone color.NRGBA) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return
	}
	c.bannerToneProp.Set(tone)
	c.bannerTextProp.Set(msg)
	c.bannerVisProp.Set(true)
	c.invalidate()

	c.mu.Lock()
	if c.bannerTimer != nil {
		c.bannerTimer.Stop()
	}
	c.bannerTimer = time.AfterFunc(bannerHideDuration, func() {
		c.bannerVisProp.Set(false)
		c.invalidate()
	})
	c.mu.Unlock()
}

func (c *controller) buildTree() fluidui.Element {
	navItems := make([]fluidui.Element, 0, len(allSections))
	for _, meta := range allSections {
		sec := meta
		navItems = append(navItems,
			fluidui.Button(sec.label).
				ID(navButtonID(sec.id)).
				Variant(c.navVariants[sec.id].Get()).
				Fluid().
				OnClick(func() {
					c.selectSection(sec.id)
				}),
		)
	}

	sidebar := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.Settings, fluidui.IconOptions{Color: fluiduiapp.ColorPrimary, StrokeWidth: 2}).
				Width(fluidui.Px(18)).Height(fluidui.Px(18)).NoShrink(),
			fluidui.Text("设置中心").FontSize(16).Weight(700).Color(fluiduiapp.ColorForeground),
		).Gap(8).Align(fluidui.AlignCenter).Padding(4, 4, 8, 4).NoShrink(),
		fluidui.FlexColumn(navItems...).Gap(6).Grow(1),
		fluiduiapp.DividerH(),
		fluidui.Button("刷新全部状态").
			Variant(fluidui.Secondary).
			Small().
			Fluid().
			OnClick(func() {
				go func() {
					c.Refresh()
					c.showBanner("设置与运行状态已刷新", fluiduiapp.ColorPrimaryInk)
				}()
			}),
	).
		Width(fluidui.Px(204)).
		Padding(16, 12).
		Gap(10).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		NoShrink()

	header := fluidui.FlexRow(
		fluidui.FlexColumn(
			fluidui.Text("").BindText(c.headerTitleProp).FontSize(18).Weight(700).Color(fluiduiapp.ColorForeground),
			fluidui.Text("").BindText(c.headerSubtitleProp).FontSize(12).Muted(),
		).Gap(2).Grow(1).MinWidth(fluidui.Px(0)),
	).
		Padding(14, 22).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		NoShrink()

	body := fluidui.ScrollArea(
		fluidui.FlexColumn(
			c.buildGeneralSection().BindVisible(c.sectionVis[sectionGeneral]),
			c.buildHotkeysSection().BindVisible(c.sectionVis[sectionHotkeys]),
			c.buildPluginsSection().BindVisible(c.sectionVis[sectionPlugins]),
			c.buildCaptureNetSection().BindVisible(c.sectionVis[sectionCaptureNet]),
			c.buildOCRSection().BindVisible(c.sectionVis[sectionOCR]),
			c.buildSearchSection().BindVisible(c.sectionVis[sectionSearch]),
			c.buildStorageSection().BindVisible(c.sectionVis[sectionStorage]),
			c.buildDiagnosticsSection().BindVisible(c.sectionVis[sectionDiagnostics]),
		).Gap(14).Padding(16, 22, 24, 22).Fluid(),
	).Grow(1).MinWidth(fluidui.Px(0))

	rightPane := fluidui.FlexColumn(
		header,
		fluiduiapp.DividerH(),
		body,
	).Grow(1).MinWidth(fluidui.Px(0)).Background(fluidui.Solid(fluiduiapp.ColorShellBg)).ClipContent(true)

	return fluidui.FlexRow(
		sidebar,
		fluiduiapp.DividerV(),
		rightPane,
		fluiduiapp.FloatingTip("settings-banner-text", c.bannerTextProp, c.bannerVisProp),
	).Fill().Background(fluidui.Solid(fluiduiapp.ColorShellBg)).ClipContent(true)
}

// Reusable layout helpers

func sectionCard(title string, subtitle string, children ...fluidui.Element) fluidui.Element {
	headerChildren := []fluidui.Element{
		fluidui.Text(title).FontSize(14.5).Weight(700).Color(fluiduiapp.ColorForeground),
	}
	if strings.TrimSpace(subtitle) != "" {
		headerChildren = append(headerChildren, fluidui.Text(subtitle).FontSize(12).Muted())
	}
	items := []fluidui.Element{
		fluidui.FlexColumn(headerChildren...).Gap(2).NoShrink(),
		fluiduiapp.DividerH(),
	}
	items = append(items, children...)
	return fluidui.FlexColumn(items...).
		Padding(16, 18).
		Gap(12).
		Radius(12).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()
}

func toggleRow(title string, description string, prop *fluidui.Property[bool], onChange func(bool)) fluidui.Element {
	left := fluidui.FlexColumn(
		fluidui.Text(title).FontSize(13).Weight(600).Color(fluiduiapp.ColorForeground),
		fluidui.Text(description).FontSize(11.5).Muted(),
	).Gap(2).Grow(1).MinWidth(fluidui.Px(0))

	sw := fluidui.Switch().BindChecked(prop).OnChange(onChange).NoShrink()
	return fluidui.FlexRow(left, sw).
		Gap(14).
		Align(fluidui.AlignCenter).
		Padding(8, 12).
		Radius(8).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()
}

func labeledControl(label string, control fluidui.Element) fluidui.Element {
	return fluidui.FlexColumn(
		fluidui.Text(label).FontSize(12).Weight(600).Color(fluiduiapp.ColorForeground),
		control,
	).Gap(6).Grow(1).MinWidth(fluidui.Px(0))
}

func statusLine(label string, valueProp *fluidui.Property[string]) fluidui.Element {
	return fluidui.FlexRow(
		fluidui.Text(label).FontSize(12).Muted().Width(fluidui.Px(110)).NoShrink(),
		fluidui.Text("").BindText(valueProp).FontSize(12.5).Weight(500).Color(fluiduiapp.ColorForeground).Grow(1).Truncate(true),
	).
		Padding(8, 12).
		Gap(10).
		Align(fluidui.AlignCenter).
		Radius(8).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()
}

func passwordInput(placeholder string, prop *fluidui.Property[string]) fluidui.Element {
	el := fluidui.Input().Placeholder(placeholder).BindValue(prop).Fluid()
	if el.Widget != nil {
		el.Widget.Password = true
	}
	return el
}

func bindVariant(ui *fluidui.UI, id string, prop *fluidui.Property[fluidui.Variant]) {
	if ui == nil || prop == nil || id == "" {
		return
	}
	_, _ = fluidui.Bind(ui, id, prop, fluidui.Target[fluidui.Variant]{
		Name:   "variant",
		OneWay: true,
		Apply: func(_ *fluidui.UI, w *fluidui.Widget, v fluidui.Variant) error {
			w.Variant = v
			return nil
		},
	})
}

func navButtonID(id sectionID) string {
	return "settings-nav-" + string(id)
}

func netAnchorButtonID(anchor string) string {
	return "settings-net-anchor-" + anchor
}

func netScreenButtonID(mode string) string {
	return "settings-net-screen-" + mode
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
	_, ok := any(p).(interface{ QuitApplication() })
	return ok
}
