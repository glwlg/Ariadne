package workflow

import (
	"fmt"
	"image/color"
	"strings"
	"sync"
	"time"

	"fancun/internal/fluiduiapp"
	"fancun/internal/workflows"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	fluidwin "github.com/wailsapp/wails/v3/pkg/fluidui/window"
)

const (
	armedTimeout      = 5 * time.Second
	bannerSuccessWait = 3 * time.Second
	bannerErrorWait   = 6 * time.Second

	bannerTextID    = "workflow-status-banner-text"
	runStatusTextID = "workflow-run-status-text"
)

// Deps supplies backend services and clipboard hooks for the Workflow center window.
type Deps struct {
	Workflows     *workflows.Service
	ReadClipboard func() string
	CopyText      func(string) bool
}

// NewContent constructs the FluidUI content for the Workflow center window and
// returns a refresh callback that reloads workflows from the service.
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

type workflowRow struct {
	Workflow workflows.Workflow
	Enabled  bool
}

type controller struct {
	deps Deps

	mu             sync.Mutex
	view           *fluidwin.View
	status         workflows.Status
	items          []workflows.Workflow
	disabledIDs    map[string]bool
	selectedID     string
	syncing        bool
	busy           bool
	deleteArmedID  string
	runRiskArmedID string
	lastRunOutput  string

	deleteTimer *time.Timer
	riskTimer   *time.Timer
	bannerTimer *time.Timer

	// Reactive UI properties
	subtitleProp      *fluidui.Property[string]
	countLabelProp    *fluidui.Property[string]
	bannerTextProp    *fluidui.Property[string]
	bannerVisibleProp *fluidui.Property[bool]
	bannerToneProp    *fluidui.Property[color.NRGBA]

	rowsProp        *fluidui.Property[[]workflowRow]
	selectedRowProp *fluidui.Property[workflowRow]

	showImportProp *fluidui.Property[bool]
	importJSONProp *fluidui.Property[string]

	hasSelectionProp     *fluidui.Property[bool]
	noSelectionProp      *fluidui.Property[bool]
	nameProp             *fluidui.Property[string]
	keywordProp          *fluidui.Property[string]
	descProp             *fluidui.Property[string]
	enabledProp          *fluidui.Property[bool]
	stepsTextProp        *fluidui.Property[string]
	metaInfoProp         *fluidui.Property[string]
	saveBtnEnabledProp   *fluidui.Property[bool]
	deleteBtnLabelProp   *fluidui.Property[string]
	deleteBtnEnabledProp *fluidui.Property[bool]

	runInputProp       *fluidui.Property[string]
	runBtnLabelProp    *fluidui.Property[string]
	runBtnEnabledProp  *fluidui.Property[bool]
	runStatusProp      *fluidui.Property[string]
	runStatusToneProp  *fluidui.Property[color.NRGBA]
	runStepsOutputProp *fluidui.Property[string]
	runFinalOutputProp *fluidui.Property[string]
	hasFinalOutputProp *fluidui.Property[bool]
	canCopyOutputProp  *fluidui.Property[bool]
}

func newController(deps Deps) *controller {
	c := &controller{
		deps:                 deps,
		disabledIDs:          map[string]bool{},
		subtitleProp:         fluidui.NewProperty("命令链编排 · 变量 {clipboard} {input} {prev}"),
		countLabelProp:       fluidui.NewProperty("共 0 个工作流"),
		bannerTextProp:       fluidui.NewProperty(""),
		bannerVisibleProp:    fluidui.NewProperty(false),
		bannerToneProp:       fluidui.NewProperty(fluiduiapp.ColorPrimaryInk),
		rowsProp:             fluidui.NewProperty([]workflowRow(nil)),
		selectedRowProp:      fluidui.NewProperty(workflowRow{}),
		showImportProp:       fluidui.NewProperty(false),
		importJSONProp:       fluidui.NewProperty(""),
		hasSelectionProp:     fluidui.NewProperty(false),
		noSelectionProp:      fluidui.NewProperty(true),
		nameProp:             fluidui.NewProperty(""),
		keywordProp:          fluidui.NewProperty(""),
		descProp:             fluidui.NewProperty(""),
		enabledProp:          fluidui.NewProperty(true),
		stepsTextProp:        fluidui.NewProperty(""),
		metaInfoProp:         fluidui.NewProperty(""),
		saveBtnEnabledProp:   fluidui.NewProperty(false),
		deleteBtnLabelProp:   fluidui.NewProperty("删除"),
		deleteBtnEnabledProp: fluidui.NewProperty(false),
		runInputProp:         fluidui.NewProperty(""),
		runBtnLabelProp:      fluidui.NewProperty("运行工作流"),
		runBtnEnabledProp:    fluidui.NewProperty(false),
		runStatusProp:        fluidui.NewProperty("待运行"),
		runStatusToneProp:    fluidui.NewProperty(fluiduiapp.ColorMuted),
		runStepsOutputProp:   fluidui.NewProperty("点击“运行工作流”查看每一步渲染命令与执行输出。"),
		runFinalOutputProp:   fluidui.NewProperty(""),
		hasFinalOutputProp:   fluidui.NewProperty(false),
		canCopyOutputProp:    fluidui.NewProperty(false),
	}

	c.selectedRowProp.Watch(func(sel workflowRow) {
		c.handleListSelection(sel)
	})
	c.enabledProp.Watch(func(next bool) {
		c.handleEnabledToggled(next)
	})
	c.nameProp.Watch(func(_ string) {
		c.handleDraftEdited()
	})
	c.keywordProp.Watch(func(_ string) {
		c.handleDraftEdited()
	})
	c.descProp.Watch(func(_ string) {
		c.handleDraftEdited()
	})
	c.stepsTextProp.Watch(func(_ string) {
		c.handleDraftEdited()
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
		fluiduiapp.BindAccentColor(v.UI, runStatusTextID, c.runStatusToneProp)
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
	for _, t := range []*time.Timer{c.deleteTimer, c.riskTimer, c.bannerTimer} {
		if t != nil {
			t.Stop()
		}
	}
	c.deleteTimer = nil
	c.riskTimer = nil
	c.bannerTimer = nil
	c.view = nil
	c.mu.Unlock()
}

func (c *controller) buildTree() fluidui.Element {
	// Top Header
	header := fluidui.FlexRow(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.Workflow, fluidui.IconOptions{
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
			fluidui.Text("工作流中心").FontSize(17).Weight(700).Color(fluiduiapp.ColorForeground),
			fluidui.Text("").BindText(c.subtitleProp).FontSize(12).Muted().Truncate(true),
		).Gap(2).Grow(1).MinWidth(fluidui.Px(0)),
		fluidui.Button("刷新").
			Variant(fluidui.Outline).
			Small().
			OnClick(func() {
				c.reload()
				c.showBanner("已刷新工作流列表", fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
			}),
	).
		Padding(12, 18).
		Gap(12).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		NoShrink()

	// Left Sidebar
	sidebarActions := fluidui.FlexColumn(
		fluidui.Button("新建工作流").
			Variant(fluidui.Default).
			Small().
			Fluid().
			OnClick(func() {
				c.createWorkflow()
			}),
		fluidui.FlexRow(
			fluidui.Button("导出 JSON").
				Variant(fluidui.Outline).
				Small().
				Grow(1).
				OnClick(func() {
					c.exportJSON()
				}),
			fluidui.Button("导入 JSON").
				Variant(fluidui.Secondary).
				Small().
				Grow(1).
				OnClick(func() {
					c.toggleImportPanel()
				}),
		).Gap(6),
	).Padding(12, 12, 8, 12).Gap(6).NoShrink()

	wfList := fluidui.List(c.rowsProp, c.renderWorkflowRow).
		Key(func(r workflowRow) string { return r.Workflow.ID }).
		Select(c.selectedRowProp).
		Grow(1)

	sidebarFooter := fluidui.FlexRow(
		fluidui.Text("").BindText(c.countLabelProp).FontSize(11.5).Muted().Grow(1).Truncate(true),
	).
		Padding(8, 12).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		NoShrink()

	leftSidebar := fluidui.FlexColumn(
		sidebarActions,
		fluiduiapp.DividerH(),
		wfList,
		fluiduiapp.DividerH(),
		sidebarFooter,
	).
		Width(fluidui.Px(268)).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		NoShrink().
		ClipContent(true)

	// Collapsible Import JSON Card
	importHeaderBtns := []fluidui.Element{
		fluidui.Text("导入工作流 JSON").FontSize(12.5).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1),
	}
	if c.deps.ReadClipboard != nil {
		importHeaderBtns = append(importHeaderBtns,
			fluidui.Button("粘贴剪贴板").
				Variant(fluidui.Outline).
				Small().
				OnClick(func() {
					if clip := strings.TrimSpace(c.deps.ReadClipboard()); clip != "" {
						c.importJSONProp.Set(clip)
					} else {
						c.showBanner("剪贴板为空", fluiduiapp.ColorWarning, bannerSuccessWait)
					}
				}),
		)
	}
	importHeaderBtns = append(importHeaderBtns,
		fluidui.Button("确认导入").
			Variant(fluidui.Default).
			Small().
			OnClick(func() {
				c.importJSON()
			}),
		fluidui.Button("取消").
			Variant(fluidui.Secondary).
			Small().
			OnClick(func() {
				c.showImportProp.Set(false)
			}),
	)

	importCard := fluidui.FlexColumn(
		fluidui.FlexRow(importHeaderBtns...).Gap(6).Align(fluidui.AlignCenter).NoShrink(),
		fluidui.Textarea().
			Placeholder("粘贴 Fancun 导出的工作流 JSON...").
			WithFontFamily(fluidui.MonospaceFont).
			FontSize(12).
			Height(fluidui.Px(92)).
			BindValue(c.importJSONProp),
	).
		Padding(10, 12).
		Gap(8).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		BindVisible(c.showImportProp).
		NoShrink()

	// Right Editor Section
	editorHeader := fluidui.FlexRow(
		fluidui.Text("工作流编辑").FontSize(13.5).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1),
		fluidui.FlexRow(
			fluidui.Text("启用").FontSize(12).Weight(500).Color(fluiduiapp.ColorForeground).NoShrink(),
			fluidui.Switch().BindChecked(c.enabledProp),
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
	).Gap(8).Align(fluidui.AlignCenter).NoShrink()

	nameKeywordRow := fluidui.FlexRow(
		fluidui.FlexColumn(
			fluidui.Text("名称").FontSize(11.5).Muted(),
			fluidui.Input().
				Placeholder("例如：剪贴板文本 -> MD5").
				BindValue(c.nameProp).
				Fluid(),
		).Gap(4).Grow(1).MinWidth(fluidui.Px(0)),
		fluidui.FlexColumn(
			fluidui.Text("关键词 / ID（小写字母、数字、短横线）").FontSize(11.5).Muted(),
			fluidui.Input().
				Placeholder("clip-md5").
				WithFontFamily(fluidui.MonospaceFont).
				BindValue(c.keywordProp).
				Fluid(),
		).Gap(4).Grow(1).MinWidth(fluidui.Px(0)),
	).Gap(10).NoShrink()

	descRow := fluidui.FlexColumn(
		fluidui.Text("描述").FontSize(11.5).Muted(),
		fluidui.Input().
			Placeholder("描述这个命令链的用途").
			BindValue(c.descProp).
			Fluid(),
	).Gap(4).NoShrink()

	stepsSection := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.Text("步骤列表（每行一步：命令 | 匹配结果标题）").FontSize(11.5).Muted().Grow(1).Truncate(true),
			fluidui.Button("+ 添加步骤").
				Variant(fluidui.Outline).
				Small().
				OnClick(func() {
					c.appendTemplateStep()
				}),
		).Gap(8).Align(fluidui.AlignCenter).NoShrink(),
		fluidui.Textarea().
			Placeholder("hash {clipboard} | MD5\nurl {prev} | 编码结果").
			WithFontFamily(fluidui.MonospaceFont).
			FontSize(12.5).
			BindValue(c.stepsTextProp).
			Grow(1).
			MinHeight(fluidui.Px(110)),
		fluidui.Text("").BindText(c.metaInfoProp).FontSize(11).Muted().Truncate(true),
	).Gap(4).Grow(1).MinHeight(fluidui.Px(140))

	// Interactive Test Runner Box
	runnerBox := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.Play, fluidui.IconOptions{
				Color:       fluiduiapp.ColorPrimary,
				StrokeWidth: 2,
			}).Width(fluidui.Px(14)).Height(fluidui.Px(14)).NoShrink(),
			fluidui.Text("交互式测试运行").FontSize(12.5).Weight(600).Color(fluiduiapp.ColorForeground).NoShrink(),
			fluidui.Text("").ID(runStatusTextID).BindText(c.runStatusProp).FontSize(12).Weight(500).Grow(1).Truncate(true),
			fluidui.Button("复制输出").
				Variant(fluidui.Outline).
				Small().
				BindVisible(c.canCopyOutputProp).
				OnClick(func() {
					c.copyRunOutput()
				}),
		).Gap(8).Align(fluidui.AlignCenter).NoShrink(),
		fluidui.FlexRow(
			fluidui.Input().
				Placeholder("测试输入（在步骤中使用 {input} 引用）...").
				BindValue(c.runInputProp).
				Grow(1),
			fluidui.Button("运行工作流").
				Variant(fluidui.Default).
				Small().
				BindText(c.runBtnLabelProp).
				BindEnabled(c.runBtnEnabledProp).
				OnClick(func() {
					c.runSelected()
				}),
		).Gap(8).Align(fluidui.AlignCenter).NoShrink(),
		fluidui.ScrollArea(
			fluidui.FlexColumn(
				fluidui.Text("").
					BindText(c.runStepsOutputProp).
					WithFontFamily(fluidui.MonospaceFont).
					FontSize(11.5).
					Color(fluiduiapp.ColorForeground),
				fluidui.FlexColumn(
					fluidui.Text("最终输出").FontSize(11).Weight(600).Color(fluiduiapp.ColorPrimaryInk),
					fluidui.Text("").
						BindText(c.runFinalOutputProp).
						WithFontFamily(fluidui.MonospaceFont).
						FontSize(12).
						Color(fluiduiapp.ColorForeground),
				).
					Padding(8, 10).
					Gap(4).
					Radius(6).
					Background(fluidui.Solid(fluiduiapp.ColorPrimarySoft)).
					Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
					BindVisible(c.hasFinalOutputProp),
			).Padding(8, 10).Gap(8).Fluid(),
		).
			Height(fluidui.Px(136)).
			Radius(8).
			Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
			Border(1, fluidui.Solid(fluiduiapp.ColorBorder)),
	).
		Padding(12, 14).
		Gap(8).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()

	editorAndRunner := fluidui.FlexColumn(
		editorHeader,
		nameKeywordRow,
		descRow,
		stepsSection,
		runnerBox,
	).
		Gap(10).
		Grow(1).
		BindVisible(c.hasSelectionProp)

	emptyEditor := fluidui.FlexColumn(
		fluidui.NewIcon(lucide.Workflow, fluidui.IconOptions{Color: fluiduiapp.ColorMuted}).Width(fluidui.Px(26)).Height(fluidui.Px(26)),
		fluidui.Text("请选择或新建一个工作流").FontSize(13.5).Weight(500).Color(fluiduiapp.ColorForeground),
		fluidui.Text("支持多步命令链编排、JSON 导入导出与交互式运行调试").FontSize(12).Muted(),
	).Center().Gap(8).Grow(1).BindVisible(c.noSelectionProp)

	rightPane := fluidui.FlexColumn(
		importCard,
		editorAndRunner,
		emptyEditor,
	).
		Padding(14, 18).
		Gap(10).
		Grow(1).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		ClipContent(true)

	workspace := fluidui.FlexRow(
		leftSidebar,
		fluiduiapp.DividerV(),
		rightPane,
	).Grow(1).ClipContent(true)

	return fluidui.FlexColumn(
		header,
		fluiduiapp.DividerH(),
		workspace,
		fluiduiapp.FloatingTip(bannerTextID, c.bannerTextProp, c.bannerVisibleProp),
	).Fill().Background(fluidui.Solid(fluiduiapp.ColorShellBg))
}

func (c *controller) renderWorkflowRow(row workflowRow) fluidui.Element {
	badge := fluidui.NewBadge("已启用", fluidui.Default).NoShrink()
	if !row.Enabled {
		badge = fluidui.NewBadge("已停用", fluidui.Secondary).NoShrink()
	}

	keywordTag := fluidui.FlexRow(
		fluidui.Text(row.Workflow.ID).
			WithFontFamily(fluidui.MonospaceFont).
			FontSize(10.5).
			Color(fluiduiapp.ColorPrimaryInk),
	).
		Padding(2, 6).
		Radius(4).
		Background(fluidui.Solid(fluiduiapp.ColorPrimarySoft)).
		NoShrink()

	return fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.Text(row.Workflow.Name).FontSize(13).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1).Truncate(true),
			badge,
		).Gap(6).Align(fluidui.AlignCenter),
		fluidui.FlexRow(
			keywordTag,
			fluidui.Text(fmt.Sprintf("%d 步", len(row.Workflow.Steps))).FontSize(11).Muted().Grow(1).Truncate(true),
		).Gap(6).Align(fluidui.AlignCenter),
	).
		Padding(6, 8).
		Gap(4).
		Fluid()
}

func (c *controller) reload() {
	c.clearArmedFlags()
	if c.deps.Workflows == nil {
		c.mu.Lock()
		c.items = nil
		c.selectedID = ""
		c.mu.Unlock()
		c.rowsProp.Set(nil)
		c.syncEditor(workflows.Workflow{}, false)
		c.updateGlobalLabels()
		return
	}
	status := c.deps.Workflows.Status()
	c.applyStatus(status, "")
}

func (c *controller) applyStatus(status workflows.Status, preferredID string) {
	c.mu.Lock()
	c.status = status
	c.items = append([]workflows.Workflow(nil), status.Workflows...)
	targetID := strings.TrimSpace(strings.ToLower(preferredID))
	if targetID == "" {
		targetID = c.selectedID
	}
	var chosen workflows.Workflow
	found := false
	for _, wf := range c.items {
		if wf.ID == targetID {
			chosen = wf
			found = true
			break
		}
	}
	if !found && len(c.items) > 0 {
		chosen = c.items[0]
		found = true
	}
	if found {
		c.selectedID = chosen.ID
	} else {
		c.selectedID = ""
	}
	rows := c.buildRowsLocked()
	var chosenRow workflowRow
	if found {
		chosenRow = workflowRow{Workflow: chosen, Enabled: c.isEnabledLocked(chosen)}
	}
	c.mu.Unlock()

	c.rowsProp.Set(rows)
	if found {
		c.selectedRowProp.Set(chosenRow)
		c.syncEditor(chosen, true)
	} else {
		c.selectedRowProp.Set(workflowRow{})
		c.syncEditor(workflows.Workflow{}, false)
	}
	c.updateGlobalLabels()
}

func (c *controller) buildRowsLocked() []workflowRow {
	rows := make([]workflowRow, 0, len(c.items))
	for _, wf := range c.items {
		rows = append(rows, workflowRow{
			Workflow: wf,
			Enabled:  c.isEnabledLocked(wf),
		})
	}
	return rows
}

func (c *controller) isEnabledLocked(wf workflows.Workflow) bool {
	return len(wf.Steps) > 0 && !c.disabledIDs[wf.ID]
}

func (c *controller) handleListSelection(sel workflowRow) {
	c.mu.Lock()
	if sel.Workflow.ID == "" || sel.Workflow.ID == c.selectedID {
		c.mu.Unlock()
		return
	}
	chosen := sel.Workflow
	for _, wf := range c.items {
		if wf.ID == sel.Workflow.ID {
			chosen = wf
			break
		}
	}
	c.selectedID = chosen.ID
	c.mu.Unlock()

	c.clearArmedFlags()
	c.resetRunOutput()
	c.syncEditor(chosen, true)
}

func (c *controller) syncEditor(wf workflows.Workflow, ok bool) {
	c.mu.Lock()
	c.syncing = true
	enabled := ok && c.isEnabledLocked(wf)
	busy := c.busy
	c.mu.Unlock()

	c.hasSelectionProp.Set(ok)
	c.noSelectionProp.Set(!ok)
	if !ok {
		c.nameProp.Set("")
		c.keywordProp.Set("")
		c.descProp.Set("")
		c.enabledProp.Set(false)
		c.stepsTextProp.Set("")
		c.metaInfoProp.Set("")
		c.saveBtnEnabledProp.Set(false)
		c.deleteBtnEnabledProp.Set(false)
		c.runBtnEnabledProp.Set(false)
		c.mu.Lock()
		c.syncing = false
		c.mu.Unlock()
		return
	}

	c.nameProp.Set(wf.Name)
	c.keywordProp.Set(wf.ID)
	c.descProp.Set(wf.Description)
	c.enabledProp.Set(enabled)
	c.stepsTextProp.Set(formatSteps(wf.Steps))
	c.metaInfoProp.Set(formatWorkflowMeta(wf))
	c.saveBtnEnabledProp.Set(!busy)
	c.deleteBtnEnabledProp.Set(!busy)
	c.runBtnEnabledProp.Set(!busy && enabled)

	c.mu.Lock()
	c.syncing = false
	c.mu.Unlock()
}

func (c *controller) handleDraftEdited() {
	c.mu.Lock()
	syncing := c.syncing
	c.mu.Unlock()
	if syncing {
		return
	}
	c.disarmRisk()
}

func (c *controller) handleEnabledToggled(next bool) {
	c.mu.Lock()
	syncing := c.syncing
	id := c.selectedID
	busy := c.busy
	if syncing || id == "" {
		c.mu.Unlock()
		return
	}
	if next {
		delete(c.disabledIDs, id)
	} else {
		c.disabledIDs[id] = true
	}
	rows := c.buildRowsLocked()
	c.mu.Unlock()

	c.rowsProp.Set(rows)
	c.runBtnEnabledProp.Set(!busy && next)
	if next {
		c.showBanner("已启用工作流："+id, fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
	} else {
		c.showBanner("已停用工作流："+id, fluiduiapp.ColorWarning, bannerSuccessWait)
	}
}

func (c *controller) createWorkflow() {
	if c.deps.Workflows == nil {
		return
	}
	c.clearArmedFlags()

	c.mu.Lock()
	before := make(map[string]bool, len(c.items))
	for _, wf := range c.items {
		before[wf.ID] = true
	}
	c.mu.Unlock()

	status := c.deps.Workflows.NewWorkflow()
	if status.LastSaveError != "" {
		c.showBanner("新建失败: "+status.LastSaveError, fluiduiapp.ColorDanger, bannerErrorWait)
		return
	}
	createdID := ""
	for _, wf := range status.Workflows {
		if !before[wf.ID] {
			createdID = wf.ID
			break
		}
	}
	c.resetRunOutput()
	c.applyStatus(status, createdID)
	c.showBanner("已新建工作流", fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
}

func (c *controller) appendTemplateStep() {
	cur := strings.TrimRight(c.stepsTextProp.Get(), "\r\n")
	next := "url {prev} | 编码结果"
	if cur != "" {
		next = cur + "\n" + next
	}
	c.stepsTextProp.Set(next)
}

func (c *controller) buildDraft() (workflows.Workflow, string, bool) {
	c.mu.Lock()
	origID := c.selectedID
	c.mu.Unlock()
	if origID == "" {
		return workflows.Workflow{}, "", false
	}
	steps := parseSteps(c.stepsTextProp.Get())
	wf := workflows.Workflow{
		ID:          strings.TrimSpace(strings.ToLower(c.keywordProp.Get())),
		Name:        strings.TrimSpace(c.nameProp.Get()),
		Description: strings.TrimSpace(c.descProp.Get()),
		Steps:       steps,
	}
	return wf, origID, true
}

func (c *controller) isDraftModified() bool {
	draft, origID, ok := c.buildDraft()
	if !ok {
		return false
	}
	c.mu.Lock()
	var orig workflows.Workflow
	found := false
	for _, wf := range c.items {
		if wf.ID == origID {
			orig = wf
			found = true
			break
		}
	}
	c.mu.Unlock()
	if !found {
		return false
	}
	if draft.ID != orig.ID || draft.Name != orig.Name || draft.Description != orig.Description {
		return true
	}
	return formatSteps(draft.Steps) != formatSteps(orig.Steps)
}

func (c *controller) saveDraft() bool {
	if c.deps.Workflows == nil {
		return false
	}
	draft, origID, ok := c.buildDraft()
	if !ok {
		return false
	}
	if draft.ID == "" {
		c.showBanner("关键词 / ID 不能为空（仅支持小写字母、数字和短横线）", fluiduiapp.ColorDanger, bannerErrorWait)
		return false
	}
	if draft.Name == "" {
		c.showBanner("工作流名称不能为空", fluiduiapp.ColorDanger, bannerErrorWait)
		return false
	}
	if len(draft.Steps) == 0 {
		c.showBanner("至少需要配置一个有效步骤", fluiduiapp.ColorDanger, bannerErrorWait)
		return false
	}

	status := c.deps.Workflows.Upsert(draft)
	if status.LastSaveError != "" {
		c.showBanner("保存失败: "+status.LastSaveError, fluiduiapp.ColorDanger, bannerErrorWait)
		return false
	}
	if origID != "" && origID != draft.ID {
		// Migrate disabled state and remove old ID after successful rename
		c.mu.Lock()
		if c.disabledIDs[origID] {
			delete(c.disabledIDs, origID)
			c.disabledIDs[draft.ID] = true
		}
		c.mu.Unlock()
		status = c.deps.Workflows.Remove(origID)
	}
	c.applyStatus(status, draft.ID)
	c.showBanner("已保存工作流："+draft.Name, fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
	return true
}

func (c *controller) deleteSelected() {
	if c.deps.Workflows == nil {
		return
	}
	c.mu.Lock()
	id := c.selectedID
	armedID := c.deleteArmedID
	c.mu.Unlock()
	if id == "" {
		return
	}

	c.disarmRisk()
	if armedID != id {
		c.armDelete(id)
		c.showBanner("再次点击“确认删除”以移除工作流："+id, fluiduiapp.ColorDanger, armedTimeout)
		return
	}
	c.disarmDelete()

	status := c.deps.Workflows.Remove(id)
	if status.LastSaveError != "" {
		c.showBanner("删除失败: "+status.LastSaveError, fluiduiapp.ColorDanger, bannerErrorWait)
		return
	}
	c.mu.Lock()
	delete(c.disabledIDs, id)
	c.mu.Unlock()
	c.resetRunOutput()
	c.applyStatus(status, "")
	c.showBanner("已删除工作流："+id, fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
}

func (c *controller) exportJSON() {
	if c.deps.Workflows == nil {
		return
	}
	res := c.deps.Workflows.ExportData()
	if !res.OK {
		c.showBanner("导出失败: "+res.Message, fluiduiapp.ColorDanger, bannerErrorWait)
		return
	}
	if c.deps.CopyText != nil && res.JSON != "" {
		if c.deps.CopyText(res.JSON) {
			c.showBanner(fmt.Sprintf("已导出 %d 个工作流并复制 JSON（%s）", res.Count, res.Path), fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
			return
		}
	}
	c.showBanner(fmt.Sprintf("已导出 %d 个工作流到 %s", res.Count, res.Path), fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
}

func (c *controller) toggleImportPanel() {
	next := !c.showImportProp.Get()
	c.showImportProp.Set(next)
	if next && strings.TrimSpace(c.importJSONProp.Get()) == "" && c.deps.ReadClipboard != nil {
		clip := strings.TrimSpace(c.deps.ReadClipboard())
		if strings.HasPrefix(clip, "{") || strings.HasPrefix(clip, "[") {
			c.importJSONProp.Set(clip)
		}
	}
}

func (c *controller) importJSON() {
	if c.deps.Workflows == nil {
		return
	}
	raw := strings.TrimSpace(c.importJSONProp.Get())
	if raw == "" {
		c.showBanner("请先粘贴 Fancun 工作流 JSON", fluiduiapp.ColorWarning, bannerErrorWait)
		return
	}
	res := c.deps.Workflows.ImportData(raw)
	if !res.OK {
		c.showBanner("导入失败: "+res.Message, fluiduiapp.ColorDanger, bannerErrorWait)
		return
	}
	c.importJSONProp.Set("")
	c.showImportProp.Set(false)
	c.applyStatus(res.Status, "")
	c.showBanner(res.Message, fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
}

func (c *controller) runSelected() workflows.RunResult {
	if c.deps.Workflows == nil {
		return workflows.RunResult{OK: false, Message: "工作流服务未初始化"}
	}
	c.mu.Lock()
	id := c.selectedID
	disabled := c.disabledIDs[id]
	riskArmed := c.runRiskArmedID == id
	c.mu.Unlock()
	if id == "" {
		return workflows.RunResult{OK: false, Message: "未选择工作流"}
	}
	if disabled {
		c.showBanner("当前工作流已停用，请先开启启用开关", fluiduiapp.ColorWarning, bannerErrorWait)
		return workflows.RunResult{OK: false, Message: "工作流已停用"}
	}

	if c.isDraftModified() {
		if !c.saveDraft() {
			return workflows.RunResult{OK: false, Message: "保存修改失败"}
		}
		c.mu.Lock()
		id = c.selectedID
		c.mu.Unlock()
	}

	clip := ""
	if c.deps.ReadClipboard != nil {
		clip = c.deps.ReadClipboard()
	}

	res := c.deps.Workflows.Run(workflows.RunRequest{
		WorkflowID:    id,
		Input:         c.runInputProp.Get(),
		ClipboardText: clip,
		Confirmed:     riskArmed,
	})

	c.displayRunResult(res)

	if res.RequiresConfirmation {
		c.armRisk(id)
		c.showBanner("工作流包含高风险步骤，请确认后再次点击“确认运行”", fluiduiapp.ColorWarning, armedTimeout)
		return res
	}
	c.disarmRisk()

	if res.OK {
		c.showBanner(res.Message, fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
	} else {
		c.showBanner(res.Message, fluiduiapp.ColorDanger, bannerErrorWait)
	}
	return res
}

func (c *controller) displayRunResult(res workflows.RunResult) {
	c.mu.Lock()
	c.lastRunOutput = res.Output
	c.mu.Unlock()

	switch {
	case res.RequiresConfirmation:
		c.runStatusProp.Set("需要二次确认 · " + res.Message)
		c.runStatusToneProp.Set(fluiduiapp.ColorWarning)
	case res.OK:
		c.runStatusProp.Set("运行成功 · " + res.Message)
		c.runStatusToneProp.Set(fluiduiapp.ColorPrimaryInk)
	default:
		c.runStatusProp.Set("运行失败 · " + res.Message)
		c.runStatusToneProp.Set(fluiduiapp.ColorDanger)
	}

	c.runStepsOutputProp.Set(formatRunTrace(res))
	hasOutput := strings.TrimSpace(res.Output) != ""
	c.runFinalOutputProp.Set(res.Output)
	c.hasFinalOutputProp.Set(hasOutput)
	c.canCopyOutputProp.Set(hasOutput && c.deps.CopyText != nil)
}

func (c *controller) resetRunOutput() {
	c.mu.Lock()
	c.lastRunOutput = ""
	c.mu.Unlock()
	c.runStatusProp.Set("待运行")
	c.runStatusToneProp.Set(fluiduiapp.ColorMuted)
	c.runStepsOutputProp.Set("点击“运行工作流”查看每一步渲染命令与执行输出。")
	c.runFinalOutputProp.Set("")
	c.hasFinalOutputProp.Set(false)
	c.canCopyOutputProp.Set(false)
}

func (c *controller) copyRunOutput() {
	if c.deps.CopyText == nil {
		return
	}
	c.mu.Lock()
	out := c.lastRunOutput
	c.mu.Unlock()
	if strings.TrimSpace(out) == "" {
		return
	}
	if c.deps.CopyText(out) {
		c.showBanner("已复制工作流输出到剪贴板", fluiduiapp.ColorPrimaryInk, bannerSuccessWait)
	} else {
		c.showBanner("复制输出失败", fluiduiapp.ColorDanger, bannerErrorWait)
	}
}

func (c *controller) updateGlobalLabels() {
	c.mu.Lock()
	count := len(c.items)
	c.mu.Unlock()
	c.countLabelProp.Set(fmt.Sprintf("共 %d 个工作流", count))
	c.subtitleProp.Set(fmt.Sprintf("共 %d 个工作流 · 变量 {clipboard} {input} {prev}", count))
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

func (c *controller) armRisk(id string) {
	c.mu.Lock()
	if c.riskTimer != nil {
		c.riskTimer.Stop()
	}
	c.runRiskArmedID = id
	c.riskTimer = time.AfterFunc(armedTimeout, func() {
		c.disarmRisk()
	})
	c.mu.Unlock()
	c.runBtnLabelProp.Set("确认运行")
}

func (c *controller) disarmRisk() {
	c.mu.Lock()
	if c.riskTimer != nil {
		c.riskTimer.Stop()
		c.riskTimer = nil
	}
	c.runRiskArmedID = ""
	c.mu.Unlock()
	c.runBtnLabelProp.Set("运行工作流")
}

func (c *controller) clearArmedFlags() {
	c.disarmDelete()
	c.disarmRisk()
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

func formatSteps(steps []workflows.Step) string {
	lines := make([]string, 0, len(steps))
	for _, s := range steps {
		cmd := strings.TrimSpace(s.Command)
		pick := strings.TrimSpace(s.Pick)
		if cmd == "" {
			continue
		}
		if pick != "" {
			lines = append(lines, cmd+" | "+pick)
		} else {
			lines = append(lines, cmd)
		}
	}
	return strings.Join(lines, "\n")
}

func parseSteps(raw string) []workflows.Step {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	var steps []workflows.Step
	for _, line := range strings.Split(normalized, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		cmd, pick, hasPipe := strings.Cut(trimmed, "|")
		cmd = strings.TrimSpace(cmd)
		if cmd == "" {
			continue
		}
		if hasPipe {
			pick = strings.TrimSpace(pick)
		} else {
			pick = ""
		}
		steps = append(steps, workflows.Step{Command: cmd, Pick: pick})
	}
	return steps
}

func formatWorkflowMeta(wf workflows.Workflow) string {
	return fmt.Sprintf("启动器命令：wf %s · 共 %d 步 · 更新于 %s",
		wf.ID, len(wf.Steps), fluiduiapp.FormatTimestamp(wf.UpdatedAt))
}

func formatRunTrace(res workflows.RunResult) string {
	var b strings.Builder
	if len(res.RiskReasons) > 0 {
		b.WriteString("高风险提示：\n")
		for _, reason := range res.RiskReasons {
			b.WriteString("  ! " + reason + "\n")
		}
		if len(res.Steps) > 0 {
			b.WriteString("\n")
		}
	}
	for _, st := range res.Steps {
		tag := "[OK]"
		if !st.OK {
			tag = "[ERR]"
		}
		cmd := st.RenderedCommand
		if cmd == "" {
			cmd = st.Command
		}
		b.WriteString(fmt.Sprintf("#%d %s %s\n", st.Index, tag, cmd))
		if st.OK {
			if st.PickedTitle != "" {
				b.WriteString("    命中: " + st.PickedTitle + "\n")
			}
			if st.Output != "" {
				b.WriteString("    输出: " + st.Output + "\n")
			}
		} else if st.Message != "" {
			b.WriteString("    错误: " + st.Message + "\n")
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return res.Message
	}
	return out
}
