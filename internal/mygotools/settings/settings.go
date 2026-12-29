package settingsui

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"fancun/internal/appupdate"
	"fancun/internal/filesearch"
	"fancun/internal/migration"
	"fancun/internal/mygoui"
	"fancun/internal/ocr"
	"fancun/internal/platform"
	"fancun/internal/plugins"
	"fancun/internal/release"
	"fancun/internal/secrets"
	"fancun/internal/settings"
	"fancun/internal/toolwindows"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

const armedWindowDuration = 5 * time.Second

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
	icon     func() *ui.SVG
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

// NewView constructs the MyGo + Lobe Settings Center view along with window binding,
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
	resetArmed       bool
	clearSecretArmed bool
	restoreArmed     bool
	handoffArmed     bool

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

	// Section 7: Data, Storage & Migration status
	storageState    string
	storageSize     string
	storagePath     string
	storageDetail   string
	storageErr      string
	storageHasErr   bool
	migrationConfig string
	migrationData   string
	migrationNote   string
	migrationCanCfg bool
	migrationCanDat bool
	backupSummary   string
	backupDir       string
	backupLatest    string
	backupCanRest   bool

	// Section 8: Platform & Diagnostics status
	diagRuntime  string
	diagPerf     string
	diagLogs     string
	diagCaps     string
	diagLegacy   string
	diagShowHand bool

	// Pending form syncs queued from background goroutines
	pendingSettings *settings.AppSettings
}

type controller struct {
	deps Deps

	mu          sync.Mutex
	win         *mygo.Window
	httpClient  *http.Client
	resetTimer  *time.Timer
	secretTimer *time.Timer
	restTimer   *time.Timer
	handTimer   *time.Timer

	statusMu sync.RWMutex
	status   auxState

	toasts mygoui.ToastQueue

	// UI thread state
	activeSection sectionID
	scrollState   ui.ScrollState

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

	// Section 4: Screenshot & Net mini form fields
	shotAutoCopy   bool
	shotAutoPin    bool
	shotAutoSave   bool
	shotSaveDir    string
	shotTemplate   string
	shotQuality    string
	shotAutoRedact bool
	shotRedactPhn  bool
	shotRedactKw   string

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
		deps:           deps,
		httpClient:     &http.Client{Timeout: 6 * time.Second},
		activeSection:  sectionGeneral,
		theme:          "cloud-blue",
		appearanceMode: "light",
		language:       "zh-CN",
		hkToggle:       "alt+q",
		hkScreenshot:   "alt+a",
		hkPinClip:      "alt+v",
		pluginSummary:  "0 / 0 启用",
		shotTemplate:   "fancun_{date}_{time}",
		shotQuality:    "90",
		shotRedactPhn:  true,
		netMiniAutoHide: true,
		ocrProvider:    "openai-compatible",
		histClipEnabled: true,
		histKeepFav:    true,
		histRetainDays: "30",
		histMaxMB:      "1024",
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
			migrationConfig: "未发现旧版配置",
			migrationData:   "未发现旧版历史数据",
			migrationNote:   "仅复制旧版数据，不会删除或修改旧目录。",
			backupSummary:   "暂无检查点",
			backupDir:       "-",
			backupLatest:    "尚无最近检查点",
			diagRuntime:     "-",
			diagPerf:        "暂无搜索耗时样本",
			diagLogs:        "-",
			diagCaps:        "-",
			diagLegacy:      "未发现旧版运行时冲突",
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

	return c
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
	mygoui.Invalidate(c.window())
}

func (c *controller) cleanup() {
	c.mu.Lock()
	for _, t := range []*time.Timer{c.resetTimer, c.secretTimer, c.restTimer, c.handTimer} {
		if t != nil {
			t.Stop()
		}
	}
	c.resetTimer = nil
	c.secretTimer = nil
	c.restTimer = nil
	c.handTimer = nil
	c.win = nil
	c.mu.Unlock()

	c.statusMu.Lock()
	c.status.resetArmed = false
	c.status.clearSecretArmed = false
	c.status.restoreArmed = false
	c.status.handoffArmed = false
	c.statusMu.Unlock()
}

func (c *controller) snapshotStatus() auxState {
	c.statusMu.RLock()
	defer c.statusMu.RUnlock()
	return c.status
}

func (c *controller) selectSection(target sectionID) {
	for _, s := range allSections {
		if s.id == target {
			c.activeSection = target
			c.scrollState.Y = 0
			c.scrollState.X = 0
			c.invalidate()
			return
		}
	}
}

func (c *controller) currentSection() sectionID {
	return c.activeSection
}

func (c *controller) activeSectionMeta() sectionMeta {
	for _, s := range allSections {
		if s.id == c.activeSection {
			return s
		}
	}
	return allSections[0]
}

// Refresh reloads settings synchronously and refreshes service status snapshots.
func (c *controller) Refresh() {
	c.syncFromSettings()
	c.refreshAuxStatus()
	c.invalidate()
}

func (c *controller) syncFromSettings() {
	if c.deps.Settings == nil {
		return
	}
	cfg := c.deps.Settings.GetSettings()
	c.applySettingsToState(cfg)
}

func (c *controller) applySettingsToState(cfg settings.AppSettings) {
	// General
	c.runOnStartup = cfg.General.RunOnStartup
	c.theme = firstNonEmpty(cfg.General.Theme, "cloud-blue")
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
	c.shotRedactPhn = cfg.Screenshot.RedactPhones
	c.shotRedactKw = strings.Join(cfg.Screenshot.RedactKeywords, "\n")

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
	c.refreshStorageAndMigrationStatus()
	c.refreshReleaseStatus()
}

func (c *controller) drainPendingState() {
	c.statusMu.Lock()
	pending := c.status.pendingSettings
	c.status.pendingSettings = nil
	netVis := c.status.netMiniVisible
	netAutoHide := c.status.netMiniAutoHide
	c.statusMu.Unlock()

	if pending != nil {
		c.applySettingsToState(*pending)
	}
	c.netMiniVisible = netVis
	c.netMiniAutoHide = netAutoHide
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
	c.refreshStorageAndMigrationStatus()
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

func (c *controller) render(ctx *ui.Context) {
	mygoui.Apply(ctx)
	tk := mygoui.Tokens(ctx)
	c.drainPendingState()
	st := c.snapshotStatus()
	meta := c.activeSectionMeta()

	ui.Row(ctx).Fill().AlignItems(ui.Stretch).Background(tk.BgLayout).Clip().Children(func() {
		c.renderSidebar(ctx, tk)
		mygoui.DividerV(ctx)
		ui.Column(ctx).Grow(1).Basis(0).MinWidth(0).AlignSelf(ui.Stretch).Background(tk.BgLayout).Clip().Children(func() {
			mygoui.PageHeader(ctx, meta.label, meta.subtitle, nil)
			mygoui.DividerH(ctx)
			layout.ScrollArea(ctx, layout.ScrollAreaProps{
				Direction: layout.Vertical,
				State:     &c.scrollState,
			}, func() {
				ui.Column(ctx.Key(string(c.activeSection))).
					AlignSelf(ui.Stretch).
					MinWidth(0).
					Padding(16, 20, 24, 20).
					Gap(14).
					Children(func() {
						switch c.activeSection {
						case sectionGeneral:
							c.renderGeneralSection(ctx, tk, st)
						case sectionHotkeys:
							c.renderHotkeysSection(ctx, tk, st)
						case sectionPlugins:
							c.renderPluginsSection(ctx, tk, st)
						case sectionCaptureNet:
							c.renderCaptureNetSection(ctx, tk, st)
						case sectionOCR:
							c.renderOCRSection(ctx, tk, st)
						case sectionSearch:
							c.renderSearchSection(ctx, tk, st)
						case sectionStorage:
							c.renderStorageSection(ctx, tk, st)
						case sectionDiagnostics:
							c.renderDiagnosticsSection(ctx, tk, st)
						}
					})
			}).Grow(1).MinWidth(0).AlignSelf(ui.Stretch)
		})
	})

	c.toasts.FlushAndRender(ctx)
}

func (c *controller) renderSidebar(ctx *ui.Context, tk *theme.Tokens) {
	ui.Column(ctx).
		Width(200).
		Shrink(0).
		AlignSelf(ui.Stretch).
		Padding(16, 12).
		Gap(10).
		Background(tk.BgContainer).
		Children(func() {
			ui.Row(ctx).Gap(8).AlignItems(ui.Center).Padding(4, 6, 8, 6).Shrink(0).Children(func() {
				ui.Icon(ctx, lucide.Settings()).FontSize(18).TextColor(tk.Primary).Shrink(0)
				ui.Text(ctx, "设置中心").FontSize(16).FontWeight(700).TextColor(tk.Text).SingleLine()
			})

			ui.Column(ctx).Gap(4).Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
				for _, sec := range allSections {
					active := c.activeSection == sec.id
					btn := ui.ButtonBase(ctx.Key(string(sec.id))).
						Height(36).
						Padding(0, 10, 0, 8).
						Gap(8).
						Radius(8).
						AlignItems(ui.Center).
						AlignSelf(ui.Stretch).
						Cursor(ui.CursorPointer).
						Label(sec.label)

					bg := ui.Transparent
					fg := tk.TextSecondary
					iconColor := tk.TextTertiary
					weight := 500
					switch {
					case active:
						bg = tk.PrimaryBg
						fg = tk.Primary
						iconColor = tk.Primary
						weight = 600
					case btn.Hovered():
						bg = tk.FillTertiary
						fg = tk.Text
						iconColor = tk.TextSecondary
					}
					btn.Background(bg).Children(func() {
						if active {
							mygoui.AccentPill(ctx, tk.Primary, 16)
						} else {
							ui.Box(ctx).Width(3).Height(16).Shrink(0)
						}
						ui.Icon(ctx, sec.icon()).FontSize(15).TextColor(iconColor).Shrink(0)
						ui.Text(ctx, sec.label).FontSize(13).FontWeight(weight).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
					})
					if btn.Clicked() {
						c.selectSection(sec.id)
					}
				}
			})

			mygoui.DividerH(ctx)

			refreshBtn := action.Button(ctx, "刷新全部状态", action.ButtonProps{
				Variant: action.Filled,
				Size:    theme.Middle,
			}).AlignSelf(ui.Stretch).Shrink(0)
			if refreshBtn.Clicked() {
				c.syncFromSettings()
				go func() {
					c.refreshAuxStatus()
					c.toastSuccess("设置与运行状态已刷新")
				}()
			}
		})
}

// Reusable layout primitives guaranteed not to overflow horizontally.

func renderToggleRow(ctx *ui.Context, tk *theme.Tokens, key, title, description string, value *bool, onChange func(bool)) {
	row := ui.Row(ctx.Key(key)).
		Gap(12).
		AlignItems(ui.Center).
		Padding(10, 12).
		Radius(8).
		Background(tk.FillQuaternary).
		Border(1, tk.BorderSecondary).
		AlignSelf(ui.Stretch).
		MinWidth(0).
		Shrink(0)
	if row.Hovered() {
		row.Border(1, tk.Border)
	}
	row.Children(func() {
			ui.Column(ctx).Gap(2).Grow(1).Basis(0).MinWidth(0).Children(func() {
				ui.Text(ctx, mygoui.SingleLineText(title)).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine()
				if desc := mygoui.SingleLineText(description); desc != "" {
					ui.Text(ctx, desc).FontSize(11.5).TextColor(tk.TextSecondary)
				}
			})
			prev := *value
			choice.Switch(ctx, value, choice.SwitchProps{}).Label(title).Shrink(0)
			if *value != prev && onChange != nil {
				onChange(*value)
			}
		})
}

func renderLabeledField(ctx *ui.Context, tk *theme.Tokens, label string, content func()) {
	ui.Column(ctx).
		Gap(6).
		Grow(1).
		Basis(0).
		MinWidth(0).
		AlignItems(ui.Stretch).
		Children(func() {
			ui.Text(ctx, mygoui.SingleLineText(label)).FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
			if content != nil {
				content()
			}
		})
}

func renderStatusRow(ctx *ui.Context, tk *theme.Tokens, label, value string, tagText string, tagColor display.TagColor) {
	ui.Row(ctx).
		Padding(8, 12).
		Gap(10).
		AlignItems(ui.Center).
		Radius(tk.BorderRadius).
		Background(tk.FillQuaternary).
		Border(1, tk.BorderSecondary).
		AlignSelf(ui.Stretch).
		MinWidth(0).
		Shrink(0).
		Children(func() {
			ui.Text(ctx, mygoui.SingleLineText(label)).FontSize(12).TextColor(tk.TextSecondary).Width(104).Shrink(0).SingleLine()
			ui.Text(ctx, mygoui.SingleLineText(value)).FontSize(12.5).FontWeight(500).TextColor(tk.Text).Grow(1).Basis(0).MinWidth(0).SingleLine()
			if tagText != "" {
				display.Tag(ctx, tagText, display.TagProps{
					Variant: display.TagFilled,
					Color:   tagColor,
					Size:    theme.Small,
				}).Shrink(0)
			}
		})
}

func dangerButton(ctx *ui.Context, tk *theme.Tokens, label string, armed bool, disabled bool) ui.Element {
	variant := action.Default
	if armed {
		variant = action.Primary
	}
	b := action.Button(ctx, label, action.ButtonProps{
		Variant: variant,
		Size:    theme.Small,
	}).Disabled(disabled).Shrink(0)
	if armed && !disabled {
		bg := tk.Error
		if b.Hovered() {
			bg = tk.ErrorHover
		}
		b.Background(bg).Border(1, bg).TextColor(ui.RGB(255, 255, 255))
	}
	return b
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
