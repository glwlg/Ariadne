package hosts

import (
	"fmt"
	"image/color"
	"strings"
	"sync"
	"time"

	"fancun/internal/fluiduiapp"
	hostsservice "fancun/internal/hosts"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	fluidwin "github.com/wailsapp/wails/v3/pkg/fluidui/window"
)

const (
	armedTimeout      = 5 * time.Second
	bannerSuccessWait = 3 * time.Second
	bannerErrorWait   = 6 * time.Second

	bannerTextID = "hosts-status-banner-text"
)

// Deps supplies backend services and clipboard hooks for the Hosts center window.
type Deps struct {
	Hosts    *hostsservice.Service
	CopyText func(string) bool
}

// NewContent constructs the FluidUI content for the Hosts management window and
// returns a refresh callback that reloads state from the hosts service.
func NewContent(deps Deps) (application.Content, func()) {
	ctrl := newController(deps)
	content := fluidwin.Content(
		ctrl.buildTree,
		fluidwin.WithView(func(v *fluidwin.View) {
			v.ShowTheme(fluiduiapp.LightTheme())
			ctrl.attachView(v)
		}),
	)
	return content, ctrl.reload
}

type controller struct {
	deps Deps

	mu            sync.Mutex
	view          *fluidwin.View
	status        hostsservice.Status
	profiles      []hostsservice.Profile
	selectedID    string
	syncing       bool
	busy          bool
	deleteArmedID string
	applyArmed    bool
	rollbackArmed bool
	lastPreview   *hostsservice.ApplyPreview

	deleteTimer   *time.Timer
	applyTimer    *time.Timer
	rollbackTimer *time.Timer
	bannerTimer   *time.Timer

	// Reactive UI properties
	subtitleProp         *fluidui.Property[string]
	countBadgeProp       *fluidui.Property[string]
	hostsPathProp        *fluidui.Property[string]
	bannerTextProp       *fluidui.Property[string]
	bannerVisibleProp    *fluidui.Property[bool]
	bannerToneProp       *fluidui.Property[color.NRGBA]
	profilesProp         *fluidui.Property[[]hostsservice.Profile]
	selectedProp         *fluidui.Property[hostsservice.Profile]
	hasSelectionProp     *fluidui.Property[bool]
	noSelectionProp      *fluidui.Property[bool]
	editableProp         *fluidui.Property[bool]
	systemBadgeVisProp   *fluidui.Property[bool]
	titleProp            *fluidui.Property[string]
	enabledProp          *fluidui.Property[bool]
	urlProp              *fluidui.Property[string]
	contentProp          *fluidui.Property[string]
	metaInfoProp         *fluidui.Property[string]
	showFetchBtnProp     *fluidui.Property[bool]
	fetchBtnLabelProp    *fluidui.Property[string]
	fetchBtnEnabledProp  *fluidui.Property[bool]
	saveBtnEnabledProp   *fluidui.Property[bool]
	deleteBtnLabelProp   *fluidui.Property[string]
	deleteBtnEnabledProp *fluidui.Property[bool]

	previewBtnEnabledProp  *fluidui.Property[bool]
	applyBtnLabelProp      *fluidui.Property[string]
	applyBtnEnabledProp    *fluidui.Property[bool]
	rollbackBtnLabelProp   *fluidui.Property[string]
	rollbackBtnEnabledProp *fluidui.Property[bool]
	showPreviewProp        *fluidui.Property[bool]
	previewSummaryProp     *fluidui.Property[string]
	previewDetailProp      *fluidui.Property[string]
	canCopyPreviewProp     *fluidui.Property[bool]
}

func newController(deps Deps) *controller {
	c := &controller{
		deps:                   deps,
		subtitleProp:           fluidui.NewProperty("0 个方案启用 · 无冲突"),
		countBadgeProp:         fluidui.NewProperty("已启用 0 / 0"),
		hostsPathProp:          fluidui.NewProperty("系统 Hosts"),
		bannerTextProp:         fluidui.NewProperty(""),
		bannerVisibleProp:      fluidui.NewProperty(false),
		bannerToneProp:         fluidui.NewProperty(fluiduiapp.ColorPrimaryInk),
		profilesProp:           fluidui.NewProperty([]hostsservice.Profile(nil)),
		selectedProp:           fluidui.NewProperty(hostsservice.Profile{}),
		hasSelectionProp:       fluidui.NewProperty(false),
		noSelectionProp:        fluidui.NewProperty(true),
		editableProp:           fluidui.NewProperty(false),
		systemBadgeVisProp:     fluidui.NewProperty(false),
		titleProp:              fluidui.NewProperty(""),
		enabledProp:            fluidui.NewProperty(false),
		urlProp:                fluidui.NewProperty(""),
		contentProp:            fluidui.NewProperty(""),
		metaInfoProp:           fluidui.NewProperty(""),
		showFetchBtnProp:       fluidui.NewProperty(false),
		fetchBtnLabelProp:      fluidui.NewProperty("拉取远程"),
		fetchBtnEnabledProp:    fluidui.NewProperty(false),
		saveBtnEnabledProp:     fluidui.NewProperty(false),
		deleteBtnLabelProp:     fluidui.NewProperty("删除"),
		deleteBtnEnabledProp:   fluidui.NewProperty(false),
		previewBtnEnabledProp:  fluidui.NewProperty(true),
		applyBtnLabelProp:      fluidui.NewProperty("应用到系统 Hosts"),
		applyBtnEnabledProp:    fluidui.NewProperty(true),
		rollbackBtnLabelProp:   fluidui.NewProperty("回滚备份"),
		rollbackBtnEnabledProp: fluidui.NewProperty(false),
		showPreviewProp:        fluidui.NewProperty(false),
		previewSummaryProp:     fluidui.NewProperty(""),
		previewDetailProp:      fluidui.NewProperty(""),
		canCopyPreviewProp:     fluidui.NewProperty(false),
	}

	c.selectedProp.Watch(func(sel hostsservice.Profile) {
		c.handleListSelection(sel)
	})
	c.titleProp.Watch(func(_ string) {
		c.handleDraftFieldEdited()
	})
	c.urlProp.Watch(func(nextURL string) {
		c.handleURLChanged(nextURL)
	})
	c.contentProp.Watch(func(_ string) {
		c.handleContentChanged()
	})
	c.enabledProp.Watch(func(next bool) {
		c.handleEnabledToggled(next)
	})

	c.reload()
	return c
}

func (c *controller) attachView(v *fluidwin.View) {
	c.mu.Lock()
	c.view = v
	c.mu.Unlock()

	if v != nil && v.UI != nil {
		fluiduiapp.BindAccentColor(v.UI, bannerTextID, c.bannerToneProp)
		prevClose := v.Close
		v.Close = func() {
			c.close()
			if prevClose != nil {
				prevClose()
			}
		}
	}
	c.reload()
}

func (c *controller) close() {
	c.mu.Lock()
	for _, t := range []*time.Timer{c.deleteTimer, c.applyTimer, c.rollbackTimer, c.bannerTimer} {
		if t != nil {
			t.Stop()
		}
	}
	c.deleteTimer = nil
	c.applyTimer = nil
	c.rollbackTimer = nil
	c.bannerTimer = nil
	c.view = nil
	c.mu.Unlock()
}

func (c *controller) buildTree() fluidui.Element {
	// Top header
	header := fluidui.FlexRow(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.Server, fluidui.IconOptions{
				Color:       fluiduiapp.ColorPrimary,
				StrokeWidth: 2,
			}).Width(fluidui.Px(18)).Height(fluidui.Px(18)).NoShrink(),
		).
			Width(fluidui.Px(34)).Height(fluidui.Px(34)).
			Center().
			Radius(8).
			Background(fluidui.Solid(fluiduiapp.ColorPrimarySoft)).
			NoShrink(),
		fluidui.FlexColumn(
			fluidui.Text("Hosts 管理中心").FontSize(17).Weight(700).Color(fluiduiapp.ColorForeground),
			fluidui.Text("").BindText(c.subtitleProp).FontSize(12).Muted().Truncate(true),
		).Gap(2).Grow(1).MinWidth(fluidui.Px(0)),
		fluidui.Button("刷新").
			Variant(fluidui.Outline).
			Small().
			OnClick(func() {
				c.reload()
				c.showBanner("已刷新 Hosts 配置", fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
			}),
	).
		Padding(12, 18).
		Gap(12).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		NoShrink()

	// Left Sidebar
	sidebarHeader := fluidui.FlexRow(
		fluidui.Text("Hosts 配置").FontSize(13).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1),
		fluidui.Button("新建配置").
			Variant(fluidui.Default).
			Small().
			OnClick(func() {
				c.createProfile()
			}),
	).
		Padding(12, 12, 8, 12).
		Gap(8).
		Align(fluidui.AlignCenter).
		NoShrink()

	profileList := fluidui.List(c.profilesProp, c.renderProfileRow).
		Key(func(p hostsservice.Profile) string { return p.ID }).
		Select(c.selectedProp).
		Grow(1)

	sidebarFooter := fluidui.FlexRow(
		fluidui.Text("").BindText(c.countBadgeProp).FontSize(11.5).Muted().Grow(1).Truncate(true),
	).
		Padding(8, 12).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		NoShrink()

	leftSidebar := fluidui.FlexColumn(
		sidebarHeader,
		fluiduiapp.DividerH(),
		profileList,
		fluiduiapp.DividerH(),
		sidebarFooter,
	).
		Width(fluidui.Px(264)).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		NoShrink().
		ClipContent(true)

	// Right Editor Pane
	nameRow := fluidui.FlexRow(
		fluidui.FlexColumn(
			fluidui.Text("配置名称").FontSize(11.5).Muted(),
			fluidui.Input().
				Placeholder("例如：开发环境 / 测试集群").
				BindValue(c.titleProp).
				BindEnabled(c.editableProp).
				Fluid(),
		).Gap(4).Grow(1).MinWidth(fluidui.Px(0)),
		fluidui.FlexRow(
			fluidui.NewBadge("系统只读", fluidui.Secondary).BindVisible(c.systemBadgeVisProp).NoShrink(),
			fluidui.FlexRow(
				fluidui.Text("启用").FontSize(12).Weight(500).Color(fluiduiapp.ColorForeground).NoShrink(),
				fluidui.Switch().
					BindChecked(c.enabledProp).
					BindEnabled(c.editableProp),
			).Gap(6).Align(fluidui.AlignCenter).NoShrink(),
			fluidui.Button("保存").
				Variant(fluidui.Default).
				Small().
				BindEnabled(c.saveBtnEnabledProp).
				OnClick(func() {
					c.saveDraft()
				}),
			fluidui.Button("删除").
				Variant(fluidui.Destructive).
				Small().
				BindText(c.deleteBtnLabelProp).
				BindEnabled(c.deleteBtnEnabledProp).
				OnClick(func() {
					c.deleteSelected()
				}),
		).Gap(8).Align(fluidui.AlignCenter).Padding(16, 0, 0, 0).NoShrink(),
	).Gap(12).Align(fluidui.AlignCenter).NoShrink()

	urlRow := fluidui.FlexRow(
		fluidui.FlexColumn(
			fluidui.Text("远程 Hosts URL（可选，留空为本地配置）").FontSize(11.5).Muted(),
			fluidui.FlexRow(
				fluidui.Input().
					Placeholder("https://example.com/hosts.txt").
					BindValue(c.urlProp).
					BindEnabled(c.editableProp).
					Grow(1),
				fluidui.Button("拉取远程").
					Variant(fluidui.Outline).
					Small().
					BindText(c.fetchBtnLabelProp).
					BindVisible(c.showFetchBtnProp).
					BindEnabled(c.fetchBtnEnabledProp).
					OnClick(func() {
						c.fetchRemoteAsync()
					}),
			).Gap(8).Align(fluidui.AlignCenter),
		).Gap(4).Grow(1).MinWidth(fluidui.Px(0)),
	).NoShrink()

	metaRow := fluidui.FlexRow(
		fluidui.Text("").BindText(c.metaInfoProp).FontSize(11.5).Muted().Grow(1).Truncate(true),
	).NoShrink()

	contentArea := fluidui.FlexColumn(
		fluidui.Text("Hosts 内容").FontSize(11.5).Muted(),
		fluidui.Textarea().
			Placeholder("127.0.0.1 example.local").
			WithFontFamily(fluidui.MonospaceFont).
			FontSize(12.5).
			BindValue(c.contentProp).
			BindEnabled(c.editableProp).
			Grow(1).
			MinHeight(fluidui.Px(160)),
	).Gap(4).Grow(1).MinHeight(fluidui.Px(180))

	// Inline Preview Panel
	previewPanel := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.FileCode, fluidui.IconOptions{
				Color:       fluiduiapp.ColorPrimary,
				StrokeWidth: 1.9,
			}).Width(fluidui.Px(15)).Height(fluidui.Px(15)).NoShrink(),
			fluidui.Text("生效预览").FontSize(12.5).Weight(600).Color(fluiduiapp.ColorForeground).NoShrink(),
			fluidui.Text("").BindText(c.previewSummaryProp).FontSize(12).Color(fluiduiapp.ColorPrimaryInk).Grow(1).Truncate(true),
			fluidui.Button("复制预览").
				Variant(fluidui.Outline).
				Small().
				BindVisible(c.canCopyPreviewProp).
				OnClick(func() {
					c.copyPreview()
				}),
			fluidui.Button("收起").
				Variant(fluidui.Secondary).
				Small().
				OnClick(func() {
					c.showPreviewProp.Set(false)
				}),
		).Gap(8).Align(fluidui.AlignCenter).NoShrink(),
		fluidui.ScrollArea(
			fluidui.FlexColumn(
				fluidui.Text("").
					BindText(c.previewDetailProp).
					WithFontFamily(fluidui.MonospaceFont).
					FontSize(11.5).
					Color(fluiduiapp.ColorForeground),
			).Padding(6, 8).Fluid(),
		).
			Height(fluidui.Px(120)).
			Radius(6).
			Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
			Border(1, fluidui.Solid(fluiduiapp.ColorBorder)),
	).
		Padding(10, 12).
		Gap(8).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		BindVisible(c.showPreviewProp).
		NoShrink()

	editorBody := fluidui.FlexColumn(
		nameRow,
		urlRow,
		metaRow,
		contentArea,
		previewPanel,
	).
		Padding(14, 18).
		Gap(10).
		Grow(1).
		BindVisible(c.hasSelectionProp)

	emptyEditor := fluidui.FlexColumn(
		fluidui.NewIcon(lucide.Server, fluidui.IconOptions{Color: fluiduiapp.ColorMuted}).Width(fluidui.Px(26)).Height(fluidui.Px(26)),
		fluidui.Text("请选择或新建一个 Hosts 配置").FontSize(13.5).Weight(500).Color(fluiduiapp.ColorForeground),
		fluidui.Text("支持本地编辑、远程 URL 拉取、冲突检测与一键回滚").FontSize(12).Muted(),
	).Center().Gap(8).Grow(1).BindVisible(c.noSelectionProp)

	rightPane := fluidui.FlexColumn(
		editorBody,
		emptyEditor,
	).
		Grow(1).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		ClipContent(true)

	workspace := fluidui.FlexRow(
		leftSidebar,
		fluiduiapp.DividerV(),
		rightPane,
	).Grow(1).ClipContent(true)

	// Bottom Apply Bar
	applyBar := fluidui.FlexRow(
		fluidui.FlexColumn(
			fluidui.Text("").BindText(c.hostsPathProp).FontSize(11.5).Muted().Truncate(true),
			fluidui.Text("写入系统 Hosts 前会自动备份，确认后通过管理员权限应用").FontSize(11).Muted().Truncate(true),
		).Gap(2).Grow(1).MinWidth(fluidui.Px(0)),
		fluidui.FlexRow(
			fluidui.Button("预览生效").
				Variant(fluidui.Outline).
				Small().
				BindEnabled(c.previewBtnEnabledProp).
				OnClick(func() {
					c.previewApply()
				}),
			fluidui.Button("回滚备份").
				Variant(fluidui.Secondary).
				Small().
				BindText(c.rollbackBtnLabelProp).
				BindEnabled(c.rollbackBtnEnabledProp).
				OnClick(func() {
					c.rollbackHosts()
				}),
			fluidui.Button("应用到系统 Hosts").
				Variant(fluidui.Default).
				Small().
				BindText(c.applyBtnLabelProp).
				BindEnabled(c.applyBtnEnabledProp).
				OnClick(func() {
					c.applyHosts()
				}),
		).Gap(8).Align(fluidui.AlignCenter).NoShrink(),
	).
		Padding(10, 18).
		Gap(12).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		NoShrink()

	return fluidui.FlexColumn(
		header,
		fluiduiapp.DividerH(),
		workspace,
		fluiduiapp.DividerH(),
		applyBar,
		fluiduiapp.FloatingTip(bannerTextID, c.bannerTextProp, c.bannerVisibleProp),
	).Fill().Background(fluidui.Solid(fluiduiapp.ColorShellBg))
}

func (c *controller) renderProfileRow(p hostsservice.Profile) fluidui.Element {
	var stateBadge fluidui.Element
	switch {
	case p.System:
		stateBadge = fluidui.NewBadge("系统", fluidui.Secondary).NoShrink()
	case p.Enabled:
		stateBadge = fluidui.NewBadge("已启用", fluidui.Default).NoShrink()
	default:
		stateBadge = fluidui.NewBadge("未启用", fluidui.Outline).NoShrink()
	}

	isRemote := p.Type == "remote" || strings.TrimSpace(p.URL) != ""
	typeLabel := "本地"
	typeBg := fluiduiapp.ColorSubtleBg
	typeFg := fluiduiapp.ColorMuted
	if p.System {
		typeLabel = "只读"
	} else if isRemote {
		typeLabel = "远程"
		typeBg = fluiduiapp.ColorInfoSoft
		typeFg = fluiduiapp.ColorInfo
	}

	typeTag := fluidui.FlexRow(
		fluidui.Text(typeLabel).FontSize(10.5).Weight(500).Color(typeFg),
	).
		Padding(2, 6).
		Radius(4).
		Background(fluidui.Solid(typeBg)).
		NoShrink()

	return fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.Text(p.Title).FontSize(13).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1).Truncate(true),
			stateBadge,
		).Gap(6).Align(fluidui.AlignCenter),
		fluidui.FlexRow(
			typeTag,
			fluidui.Text(profileRowSubtitle(p)).FontSize(11).Muted().Grow(1).Truncate(true),
		).Gap(6).Align(fluidui.AlignCenter),
	).
		Padding(6, 8).
		Gap(4).
		Fluid()
}

func profileRowSubtitle(p hostsservice.Profile) string {
	if p.System {
		return "系统当前 Hosts"
	}
	if strings.TrimSpace(p.URL) != "" {
		return strings.TrimSpace(p.URL)
	}
	lines := countNonEmptyLines(p.Content)
	return fmt.Sprintf("%d 行规则", lines)
}

func (c *controller) reload() {
	c.clearArmedFlags()
	if c.deps.Hosts == nil {
		c.mu.Lock()
		c.profiles = nil
		c.selectedID = ""
		c.mu.Unlock()
		c.profilesProp.Set(nil)
		c.syncEditor(hostsservice.Profile{}, false)
		c.updateGlobalLabels()
		return
	}

	status := c.deps.Hosts.Status()
	c.applyStatus(status, "")
}

func (c *controller) applyStatus(status hostsservice.Status, preferredID string) {
	c.mu.Lock()
	c.status = status
	c.profiles = append([]hostsservice.Profile(nil), status.Profiles...)
	targetID := strings.TrimSpace(preferredID)
	if targetID == "" {
		targetID = c.selectedID
	}
	var chosen hostsservice.Profile
	found := false
	for _, p := range c.profiles {
		if p.ID == targetID {
			chosen = p
			found = true
			break
		}
	}
	if !found && len(c.profiles) > 0 {
		chosen = c.profiles[0]
		found = true
	}
	if found {
		c.selectedID = chosen.ID
	} else {
		c.selectedID = ""
	}
	profilesCopy := append([]hostsservice.Profile(nil), c.profiles...)
	c.mu.Unlock()

	c.profilesProp.Set(profilesCopy)
	if found {
		c.selectedProp.Set(chosen)
		c.syncEditor(chosen, true)
	} else {
		c.selectedProp.Set(hostsservice.Profile{})
		c.syncEditor(hostsservice.Profile{}, false)
	}
	c.updateGlobalLabels()
}

func (c *controller) handleListSelection(sel hostsservice.Profile) {
	c.mu.Lock()
	if sel.ID == "" || sel.ID == c.selectedID {
		c.mu.Unlock()
		return
	}
	// Look up the latest authoritative copy from c.profiles
	chosen := sel
	for _, p := range c.profiles {
		if p.ID == sel.ID {
			chosen = p
			break
		}
	}
	c.selectedID = chosen.ID
	c.mu.Unlock()

	c.clearArmedFlags()
	c.syncEditor(chosen, true)
}

func (c *controller) syncEditor(p hostsservice.Profile, ok bool) {
	c.mu.Lock()
	c.syncing = true
	busy := c.busy
	c.mu.Unlock()

	c.hasSelectionProp.Set(ok)
	c.noSelectionProp.Set(!ok)
	if !ok {
		c.editableProp.Set(false)
		c.systemBadgeVisProp.Set(false)
		c.titleProp.Set("")
		c.enabledProp.Set(false)
		c.urlProp.Set("")
		c.contentProp.Set("")
		c.metaInfoProp.Set("")
		c.showFetchBtnProp.Set(false)
		c.fetchBtnEnabledProp.Set(false)
		c.saveBtnEnabledProp.Set(false)
		c.deleteBtnEnabledProp.Set(false)
		c.mu.Lock()
		c.syncing = false
		c.mu.Unlock()
		return
	}

	editable := !p.System && !busy
	hasURL := strings.TrimSpace(p.URL) != ""

	c.titleProp.Set(p.Title)
	c.enabledProp.Set(p.Enabled)
	c.urlProp.Set(p.URL)
	c.contentProp.Set(p.Content)
	c.editableProp.Set(editable)
	c.systemBadgeVisProp.Set(p.System)
	c.showFetchBtnProp.Set(!p.System && hasURL)
	c.fetchBtnEnabledProp.Set(editable && hasURL)
	c.saveBtnEnabledProp.Set(editable)
	c.deleteBtnEnabledProp.Set(editable)
	c.metaInfoProp.Set(formatProfileMeta(p))

	c.mu.Lock()
	c.syncing = false
	c.mu.Unlock()
}

func (c *controller) handleDraftFieldEdited() {
	c.mu.Lock()
	syncing := c.syncing
	c.mu.Unlock()
	if syncing {
		return
	}
	c.disarmApply()
	c.disarmRollback()
}

func (c *controller) handleURLChanged(nextURL string) {
	c.mu.Lock()
	syncing := c.syncing
	busy := c.busy
	sel, ok := c.selectedProfileLocked()
	c.mu.Unlock()
	if syncing {
		return
	}
	hasURL := strings.TrimSpace(nextURL) != ""
	c.showFetchBtnProp.Set(ok && !sel.System && hasURL)
	c.fetchBtnEnabledProp.Set(ok && !sel.System && !busy && hasURL)
	c.disarmApply()
	c.disarmRollback()
}

func (c *controller) handleContentChanged() {
	c.mu.Lock()
	syncing := c.syncing
	sel, ok := c.selectedProfileLocked()
	c.mu.Unlock()
	if syncing || !ok {
		return
	}
	draft := sel
	draft.Title = c.titleProp.Get()
	draft.URL = c.urlProp.Get()
	draft.Content = c.contentProp.Get()
	if strings.TrimSpace(draft.URL) != "" {
		draft.Type = "remote"
	} else {
		draft.Type = "local"
	}
	c.metaInfoProp.Set(formatProfileMeta(draft))
	c.disarmApply()
	c.disarmRollback()
}

func (c *controller) handleEnabledToggled(next bool) {
	c.mu.Lock()
	syncing := c.syncing
	sel, ok := c.selectedProfileLocked()
	c.mu.Unlock()
	if syncing || !ok || sel.System || c.deps.Hosts == nil {
		return
	}
	if sel.Enabled == next {
		return
	}
	c.disarmApply()
	c.disarmRollback()

	// Preserve any unsaved draft edits while toggling enabled state.
	draft, ok := c.currentDraft()
	var status hostsservice.Status
	if ok && draft.Title != "" && (draft.Title != sel.Title || draft.Content != sel.Content || draft.URL != sel.URL || draft.Type != sel.Type) {
		draft.Enabled = next
		status = c.deps.Hosts.Upsert(draft)
	} else {
		status = c.deps.Hosts.SetEnabled(sel.ID, next)
	}
	if status.LastSaveError != "" {
		c.showBanner("切换状态失败: "+status.LastSaveError, fluiduiapp.ColorDanger, bannerErrorWait)
		c.applyStatus(status, sel.ID)
		return
	}
	c.applyStatus(status, sel.ID)
	label := sel.Title
	if draft.Title != "" {
		label = draft.Title
	}
	if next {
		c.showBanner("已启用配置："+label, fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
	} else {
		c.showBanner("已停用配置："+label, fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
	}
}

func (c *controller) createProfile() {
	if c.deps.Hosts == nil {
		return
	}
	c.clearArmedFlags()

	c.mu.Lock()
	before := make(map[string]bool, len(c.profiles))
	for _, p := range c.profiles {
		before[p.ID] = true
	}
	c.mu.Unlock()

	status := c.deps.Hosts.NewProfile()
	if status.LastSaveError != "" {
		c.showBanner("新建配置失败: "+status.LastSaveError, fluiduiapp.ColorDanger, bannerErrorWait)
		return
	}

	createdID := ""
	for _, p := range status.Profiles {
		if !p.System && !before[p.ID] {
			createdID = p.ID
			break
		}
	}
	c.applyStatus(status, createdID)
	c.showBanner("已新建 Hosts 配置", fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
}

func (c *controller) currentDraft() (hostsservice.Profile, bool) {
	c.mu.Lock()
	sel, ok := c.selectedProfileLocked()
	c.mu.Unlock()
	if !ok {
		return hostsservice.Profile{}, false
	}
	draft := sel
	if !draft.System {
		draft.Title = strings.TrimSpace(c.titleProp.Get())
		draft.URL = strings.TrimSpace(c.urlProp.Get())
		draft.Content = c.contentProp.Get()
		draft.Enabled = c.enabledProp.Get()
		if draft.URL != "" {
			draft.Type = "remote"
		} else {
			draft.Type = "local"
		}
	}
	return draft, true
}

func (c *controller) isDraftModified() bool {
	c.mu.Lock()
	sel, ok := c.selectedProfileLocked()
	c.mu.Unlock()
	if !ok || sel.System {
		return false
	}
	draft, _ := c.currentDraft()
	return draft.Title != sel.Title ||
		draft.URL != sel.URL ||
		draft.Content != sel.Content ||
		draft.Type != sel.Type ||
		draft.Enabled != sel.Enabled
}

func (c *controller) saveDraft() bool {
	if c.deps.Hosts == nil {
		return false
	}
	draft, ok := c.currentDraft()
	if !ok || draft.System {
		return false
	}
	if draft.Title == "" {
		c.showBanner("配置名称不能为空", fluiduiapp.ColorDanger, bannerErrorWait)
		return false
	}
	status := c.deps.Hosts.Upsert(draft)
	if status.LastSaveError != "" {
		c.showBanner("保存失败: "+status.LastSaveError, fluiduiapp.ColorDanger, bannerErrorWait)
		return false
	}
	c.applyStatus(status, draft.ID)
	c.showBanner("已保存配置："+draft.Title, fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
	return true
}

func (c *controller) deleteSelected() {
	if c.deps.Hosts == nil {
		return
	}
	c.mu.Lock()
	sel, ok := c.selectedProfileLocked()
	armedID := c.deleteArmedID
	c.mu.Unlock()
	if !ok || sel.System {
		return
	}

	c.disarmApply()
	c.disarmRollback()

	if armedID != sel.ID {
		c.armDelete(sel.ID)
		c.showBanner("再次点击“确认删除”以移除配置："+sel.Title, fluiduiapp.ColorDanger, armedTimeout)
		return
	}
	c.disarmDelete()

	status := c.deps.Hosts.Remove(sel.ID)
	if status.LastSaveError != "" {
		c.showBanner("删除失败: "+status.LastSaveError, fluiduiapp.ColorDanger, bannerErrorWait)
		return
	}
	c.applyStatus(status, "")
	c.showBanner("已删除配置："+sel.Title, fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
}

func (c *controller) fetchRemoteAsync() {
	if c.deps.Hosts == nil {
		return
	}
	draft, ok := c.currentDraft()
	if !ok || draft.System {
		return
	}
	if strings.TrimSpace(draft.URL) == "" {
		c.showBanner("请先填写远程 Hosts URL", fluiduiapp.ColorWarning, bannerErrorWait)
		return
	}
	if !c.saveDraft() {
		return
	}

	c.setBusy(true, "fetch")
	go func(id string) {
		status := c.deps.Hosts.FetchRemote(id)
		c.setBusy(false, "fetch")
		if status.LastRemoteError != "" {
			c.applyStatus(status, id)
			c.showBanner("拉取远程失败: "+status.LastRemoteError, fluiduiapp.ColorDanger, bannerErrorWait)
			return
		}
		c.applyStatus(status, id)
		c.showBanner("已拉取远程 Hosts 内容", fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
	}(draft.ID)
}

func (c *controller) previewApply() bool {
	if c.deps.Hosts == nil {
		return false
	}
	c.disarmRollback()
	if c.isDraftModified() {
		if !c.saveDraft() {
			return false
		}
	}
	preview := c.deps.Hosts.PreviewApply()
	c.showPreviewResult(preview)
	if preview.LastPreviewError != "" {
		c.showBanner("生成预览失败: "+preview.LastPreviewError, fluiduiapp.ColorDanger, bannerErrorWait)
		return false
	}
	if len(preview.Conflicts) > 0 {
		c.showBanner(fmt.Sprintf("预览已生成：发现 %d 处域名冲突，请确认后再写入", len(preview.Conflicts)), fluiduiapp.ColorWarning, bannerErrorWait)
	} else {
		c.showBanner("已生成生效预览", fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
	}
	return true
}

func (c *controller) applyHosts() {
	if c.deps.Hosts == nil {
		return
	}
	c.disarmRollback()
	if c.isDraftModified() {
		if !c.saveDraft() {
			return
		}
	}

	c.mu.Lock()
	armed := c.applyArmed
	busy := c.busy
	c.mu.Unlock()
	if busy {
		return
	}

	if !armed {
		preview := c.deps.Hosts.PreviewApply()
		c.showPreviewResult(preview)
		c.armApply()
		c.showBanner("请检查生效预览，再次点击“确认写入系统 Hosts”以写入", fluiduiapp.ColorWarning, armedTimeout)
		return
	}

	c.disarmApply()
	c.setBusy(true, "apply")
	go func() {
		c.applyConfirmedSync()
	}()
}

func (c *controller) applyConfirmedSync() {
	defer c.setBusy(false, "apply")
	res := c.deps.Hosts.ApplyEnabledProfiles(true)
	c.showPreviewResult(res.Preview)
	if res.OK {
		c.applyStatus(c.deps.Hosts.Status(), c.currentSelectedID())
		c.showBanner(res.Message, fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
	} else {
		msg := res.LastApplyError
		if msg == "" {
			msg = res.Message
		}
		c.applyStatus(c.deps.Hosts.Status(), c.currentSelectedID())
		c.showBanner("写入失败: "+msg, fluiduiapp.ColorDanger, bannerErrorWait)
	}
}

func (c *controller) rollbackHosts() {
	if c.deps.Hosts == nil {
		return
	}
	c.disarmApply()

	c.mu.Lock()
	armed := c.rollbackArmed
	canRollback := c.status.CanRollback
	busy := c.busy
	c.mu.Unlock()
	if busy || !canRollback {
		return
	}

	if !armed {
		c.armRollback()
		c.showBanner("再次点击“确认回滚备份”以恢复上次备份的系统 Hosts", fluiduiapp.ColorDanger, armedTimeout)
		return
	}

	c.disarmRollback()
	c.setBusy(true, "rollback")
	go func() {
		c.rollbackConfirmedSync()
	}()
}

func (c *controller) rollbackConfirmedSync() {
	defer c.setBusy(false, "rollback")
	res := c.deps.Hosts.RollbackHosts()
	c.showPreviewResult(res.Preview)
	c.applyStatus(c.deps.Hosts.Status(), c.currentSelectedID())
	if res.OK {
		c.showBanner(res.Message, fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
	} else {
		msg := res.LastApplyError
		if msg == "" {
			msg = res.Message
		}
		c.showBanner("回滚失败: "+msg, fluiduiapp.ColorDanger, bannerErrorWait)
	}
}

func (c *controller) showPreviewResult(preview hostsservice.ApplyPreview) {
	c.mu.Lock()
	p := preview
	c.lastPreview = &p
	c.mu.Unlock()

	summary := formatPreviewSummary(preview)
	detail := formatPreviewDetail(preview)
	c.previewSummaryProp.Set(summary)
	c.previewDetailProp.Set(detail)
	c.showPreviewProp.Set(true)
	c.canCopyPreviewProp.Set(c.deps.CopyText != nil && strings.TrimSpace(detail) != "")
	c.updateGlobalLabels()
}

func (c *controller) copyPreview() {
	if c.deps.CopyText == nil {
		return
	}
	detail := strings.TrimSpace(c.previewDetailProp.Get())
	if detail == "" {
		return
	}
	if c.deps.CopyText(detail) {
		c.showBanner("已复制预览内容到剪贴板", fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
	} else {
		c.showBanner("复制预览内容失败", fluiduiapp.ColorDanger, bannerErrorWait)
	}
}

func (c *controller) setBusy(busy bool, op string) {
	c.mu.Lock()
	c.busy = busy
	sel, ok := c.selectedProfileLocked()
	canRollback := c.status.CanRollback
	c.mu.Unlock()

	editable := ok && !sel.System && !busy
	hasURL := strings.TrimSpace(c.urlProp.Get()) != ""

	c.editableProp.Set(editable)
	c.saveBtnEnabledProp.Set(editable)
	c.deleteBtnEnabledProp.Set(editable)
	c.fetchBtnEnabledProp.Set(editable && hasURL)
	c.previewBtnEnabledProp.Set(!busy)
	c.applyBtnEnabledProp.Set(!busy)
	c.rollbackBtnEnabledProp.Set(!busy && canRollback)

	switch op {
	case "fetch":
		if busy {
			c.fetchBtnLabelProp.Set("拉取中...")
		} else {
			c.fetchBtnLabelProp.Set("拉取远程")
		}
	case "apply":
		if busy {
			c.applyBtnLabelProp.Set("写入中...")
		} else {
			c.applyBtnLabelProp.Set("应用到系统 Hosts")
		}
	case "rollback":
		if busy {
			c.rollbackBtnLabelProp.Set("回滚中...")
		} else {
			c.rollbackBtnLabelProp.Set("回滚备份")
		}
	}
}

func (c *controller) updateGlobalLabels() {
	c.mu.Lock()
	st := c.status
	prev := c.lastPreview
	busy := c.busy
	c.mu.Unlock()

	nonSystemTotal := 0
	for _, p := range st.Profiles {
		if !p.System {
			nonSystemTotal++
		}
	}
	c.countBadgeProp.Set(fmt.Sprintf("已启用 %d / %d", st.EnabledCount, nonSystemTotal))

	conflicts := 0
	if prev != nil {
		conflicts = len(prev.Conflicts)
	}
	if conflicts > 0 {
		c.subtitleProp.Set(fmt.Sprintf("%d 个方案启用 · %d 处冲突", st.EnabledCount, conflicts))
	} else {
		c.subtitleProp.Set(fmt.Sprintf("%d 个方案启用 · 无冲突", st.EnabledCount))
	}

	pathText := st.HostsPath
	if pathText == "" {
		pathText = "系统 Hosts"
	}
	if st.LastBackupAt != "" {
		pathText += " · 最近备份 " + st.LastBackupAt
	}
	c.hostsPathProp.Set(pathText)
	c.rollbackBtnEnabledProp.Set(st.CanRollback && !busy)
}

func (c *controller) selectedProfileLocked() (hostsservice.Profile, bool) {
	for _, p := range c.profiles {
		if p.ID == c.selectedID {
			return p, true
		}
	}
	return hostsservice.Profile{}, false
}

func (c *controller) currentSelectedID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.selectedID
}

func (c *controller) armDelete(id string) {
	c.mu.Lock()
	if c.deleteTimer != nil {
		c.deleteTimer.Stop()
	}
	c.deleteArmedID = id
	c.deleteTimer = time.AfterFunc(armedTimeout, func() {
		c.disarmDelete()
	})
	c.mu.Unlock()
	c.deleteBtnLabelProp.Set("确认删除")
}

func (c *controller) disarmDelete() {
	c.mu.Lock()
	if c.deleteTimer != nil {
		c.deleteTimer.Stop()
		c.deleteTimer = nil
	}
	c.deleteArmedID = ""
	c.mu.Unlock()
	c.deleteBtnLabelProp.Set("删除")
}

func (c *controller) armApply() {
	c.mu.Lock()
	if c.applyTimer != nil {
		c.applyTimer.Stop()
	}
	c.applyArmed = true
	c.applyTimer = time.AfterFunc(armedTimeout, func() {
		c.disarmApply()
	})
	c.mu.Unlock()
	c.applyBtnLabelProp.Set("确认写入系统 Hosts")
}

func (c *controller) disarmApply() {
	c.mu.Lock()
	if c.applyTimer != nil {
		c.applyTimer.Stop()
		c.applyTimer = nil
	}
	c.applyArmed = false
	busy := c.busy
	c.mu.Unlock()
	if !busy {
		c.applyBtnLabelProp.Set("应用到系统 Hosts")
	}
}

func (c *controller) armRollback() {
	c.mu.Lock()
	if c.rollbackTimer != nil {
		c.rollbackTimer.Stop()
	}
	c.rollbackArmed = true
	c.rollbackTimer = time.AfterFunc(armedTimeout, func() {
		c.disarmRollback()
	})
	c.mu.Unlock()
	c.rollbackBtnLabelProp.Set("确认回滚备份")
}

func (c *controller) disarmRollback() {
	c.mu.Lock()
	if c.rollbackTimer != nil {
		c.rollbackTimer.Stop()
		c.rollbackTimer = nil
	}
	c.rollbackArmed = false
	busy := c.busy
	c.mu.Unlock()
	if !busy {
		c.rollbackBtnLabelProp.Set("回滚备份")
	}
}

func (c *controller) clearArmedFlags() {
	c.disarmDelete()
	c.disarmApply()
	c.disarmRollback()
}

func (c *controller) showBanner(msg string, tone color.NRGBA, duration time.Duration) {
	c.mu.Lock()
	if c.bannerTimer != nil {
		c.bannerTimer.Stop()
		c.bannerTimer = nil
	}
	if duration > 0 {
		c.bannerTimer = time.AfterFunc(duration, func() {
			if c.bannerTextProp.Get() == msg {
				c.bannerVisibleProp.Set(false)
			}
		})
	}
	c.mu.Unlock()

	c.bannerToneProp.Set(tone)
	c.bannerTextProp.Set(msg)
	c.bannerVisibleProp.Set(strings.TrimSpace(msg) != "")
}

func formatProfileMeta(p hostsservice.Profile) string {
	kind := "本地配置"
	if p.System {
		kind = "系统 Hosts（只读）"
	} else if p.Type == "remote" || strings.TrimSpace(p.URL) != "" {
		kind = "远程配置"
	}
	lines := countNonEmptyLines(p.Content)
	size := fluiduiapp.FormatBytes(int64(len(p.Content)))
	updated := fluiduiapp.FormatTimestamp(p.UpdatedAt)
	return fmt.Sprintf("%s · %d 行 · %s · 更新于 %s", kind, lines, size, updated)
}

func countNonEmptyLines(content string) int {
	if strings.TrimSpace(content) == "" {
		return 0
	}
	n := 0
	for _, line := range strings.Split(content, "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

func formatPreviewSummary(preview hostsservice.ApplyPreview) string {
	enabled := "仅系统基础内容"
	if len(preview.EnabledProfiles) > 0 {
		enabled = strings.Join(preview.EnabledProfiles, "、")
	}
	conflictPart := "无冲突"
	if len(preview.Conflicts) > 0 {
		conflictPart = fmt.Sprintf("%d 处冲突", len(preview.Conflicts))
	}
	return fmt.Sprintf("+%d / -%d 行 · 共 %d 行 · 已纳入：%s · %s",
		preview.AddedLines, preview.RemovedLines, preview.LineCount, enabled, conflictPart)
}

func formatPreviewDetail(preview hostsservice.ApplyPreview) string {
	var b strings.Builder
	if len(preview.Conflicts) > 0 {
		b.WriteString("冲突域名：\n")
		for _, conflict := range preview.Conflicts {
			b.WriteString(fmt.Sprintf("  ! %s -> %s\n", conflict.Host, strings.Join(conflict.IPs, ", ")))
		}
		b.WriteString("\n")
	}
	diff := strings.TrimSpace(preview.DiffText)
	if diff != "" {
		b.WriteString(diff)
	} else if !preview.Changed {
		b.WriteString("与当前系统 Hosts 一致，无变更")
	} else {
		b.WriteString(preview.FinalContent)
	}
	return b.String()
}
