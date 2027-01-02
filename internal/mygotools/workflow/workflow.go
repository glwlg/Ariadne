package workflowui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	"fancun/internal/workflows"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/syntax"
)

const (
	armedTimeout      = 5 * time.Second
	defaultRunTimeout = 30 * time.Second
)

// Deps supplies backend services and clipboard hooks for the Workflow center window.
type Deps struct {
	Workflows     *workflows.Service
	ReadClipboard func() string
	CopyText      func(string) bool
}

// NewView constructs the retained mygo 1.0 view for the Workflow Manager window.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	ctrl := newController(deps)
	return ui.View(ctrl.buildView), ctrl.bindWindow, ctrl.reload, ctrl.cleanup
}

type runVisualState int

const (
	runStateIdle runVisualState = iota
	runStateRunning
	runStateSuccess
	runStateWarning
	runStateError
)

type stepCardItem struct {
	key           string
	index         int
	total         int
	step          workflows.Step
	riskReason    string
	unknownPlugin bool
}

type controller struct {
	deps   Deps
	toasts mygoui.ToastQueue
	closed atomic.Bool

	mu             sync.Mutex
	win            *mygo.Window
	uiCtx          *ui.Context
	status         workflows.Status
	items          []workflows.Workflow
	selectedID     string
	draftName      string
	draftKeyword   string
	draftDesc      string
	draftStepsText string
	draftEnabled   bool

	showImport    bool
	importJSONRaw string

	runInputRaw    string
	running        bool
	runCancel      context.CancelFunc
	deleteArmedID  string
	runRiskArmedID string
	runStatus      string
	runState       runVisualState
	lastRunResult  *workflows.RunResult
	lastRunOutput  string

	pendingSwitchID string

	deleteTimer *time.Timer
	riskTimer   *time.Timer

	// Retained mygo 1.0 signals (mutated only on UI thread or while unmounted).
	splitWidthSig        *ui.Signal[float32]
	searchSig            *ui.Signal[string]
	itemsSig             *ui.Signal[[]workflows.Workflow]
	selectedIDSig        *ui.Signal[string]
	listSelectedIDSig    *ui.Signal[string]
	selectedWFSig        *ui.Signal[workflows.Workflow]
	draftNameSig         *ui.Signal[string]
	draftKeywordSig      *ui.Signal[string]
	draftDescSig         *ui.Signal[string]
	draftStepsTextSig    *ui.Signal[string]
	draftEnabledSig      *ui.Signal[bool]
	stepCardsSig         *ui.Signal[[]stepCardItem]
	stepsDiagSummarySig  *ui.Signal[string]
	stepsDiagHasErrSig   *ui.Signal[bool]
	stepsDiagCountSig    *ui.Signal[int]
	showImportSig        *ui.Signal[bool]
	importDiagSummarySig *ui.Signal[string]
	importDiagHasErrSig  *ui.Signal[bool]
	runInputSig          *ui.Signal[string]
	runningSig           *ui.Signal[bool]
	deleteArmedIDSig     *ui.Signal[string]
	runRiskArmedIDSig    *ui.Signal[string]
	runStatusSig         *ui.Signal[string]
	runStateSig          *ui.Signal[runVisualState]
	lastRunResultSig     *ui.Signal[*workflows.RunResult]
	lastRunOutputSig     *ui.Signal[string]
	discardDialogOpenSig *ui.Signal[bool]
	discardDialogMsgSig  *ui.Signal[string]

	// Retained code editors with syntax highlighting and live SetDiagnostics.
	stepsBuf      *editor.Buffer
	stepsEditor   *editor.State
	offStepsEdit  func()
	importBuf     *editor.Buffer
	importEditor  *editor.State
	offImportEdit func()

	syncingStepsBuf  atomic.Bool
	syncingImportBuf atomic.Bool
	lastStepsDiags   []editor.Diagnostic
	lastImportDiags  []editor.Diagnostic
}

func newController(deps Deps) *controller {
	stepsBuf := editor.NewBuffer("")
	stepsBuf.SetLanguage(workflowStepsLanguage)
	stepsEd := &editor.State{
		Buffer:          stepsBuf,
		SoftWrap:        true,
		LineNumbers:     editor.LineNumbersOn,
		GutterDigits:    2,
		NoStickyScroll:  true,
		NoScrollPastEnd: true,
		Font: editor.Font{
			Family: mygoui.MonoFont,
			Size:   12.5,
		},
	}

	importBuf := editor.NewBuffer("")
	importBuf.SetLanguage(syntax.LanguageNamed("json"))
	importEd := &editor.State{
		Buffer:          importBuf,
		SoftWrap:        true,
		LineNumbers:     editor.LineNumbersOn,
		GutterDigits:    2,
		NoStickyScroll:  true,
		NoScrollPastEnd: true,
		Font: editor.Font{
			Family: mygoui.MonoFont,
			Size:   12,
		},
	}

	c := &controller{
		deps:                 deps,
		runStatus:            "待运行",
		runState:             runStateIdle,
		splitWidthSig:        ui.NewSignal[float32](296),
		searchSig:            ui.NewSignal(""),
		itemsSig:             ui.NewSignalFunc([]workflows.Workflow(nil), nil),
		selectedIDSig:        ui.NewSignal(""),
		listSelectedIDSig:    ui.NewSignal(""),
		selectedWFSig:        ui.NewSignalFunc(workflows.Workflow{}, nil),
		draftNameSig:         ui.NewSignal(""),
		draftKeywordSig:      ui.NewSignal(""),
		draftDescSig:         ui.NewSignal(""),
		draftStepsTextSig:    ui.NewSignal(""),
		draftEnabledSig:      ui.NewSignal(false),
		stepCardsSig:         ui.NewSignalFunc([]stepCardItem(nil), nil),
		stepsDiagSummarySig:  ui.NewSignal("语法正常"),
		stepsDiagHasErrSig:   ui.NewSignal(false),
		stepsDiagCountSig:    ui.NewSignal(0),
		showImportSig:        ui.NewSignal(false),
		importDiagSummarySig: ui.NewSignal(""),
		importDiagHasErrSig:  ui.NewSignal(false),
		runInputSig:          ui.NewSignal(""),
		runningSig:           ui.NewSignal(false),
		deleteArmedIDSig:     ui.NewSignal(""),
		runRiskArmedIDSig:    ui.NewSignal(""),
		runStatusSig:         ui.NewSignal("待运行"),
		runStateSig:          ui.NewSignal(runStateIdle),
		lastRunResultSig:     ui.NewSignalFunc[*workflows.RunResult](nil, nil),
		lastRunOutputSig:     ui.NewSignal(""),
		discardDialogOpenSig: ui.NewSignal(false),
		discardDialogMsgSig:  ui.NewSignal(""),
		stepsBuf:             stepsBuf,
		stepsEditor:          stepsEd,
		importBuf:            importBuf,
		importEditor:         importEd,
	}

	c.offStepsEdit = stepsBuf.OnEdit(func(_ editor.Snapshot, cur editor.Snapshot, _ []editor.Change) {
		if c.syncingStepsBuf.Load() || c.closed.Load() {
			return
		}
		text := cur.String()
		c.mu.Lock()
		changed := c.draftStepsText != text
		c.draftStepsText = text
		c.mu.Unlock()
		c.draftStepsTextSig.Set(text)
		c.refreshStepsDerivedOnUI(text, cur.Version())
		if changed {
			c.disarmRisk()
		}
	})

	c.offImportEdit = importBuf.OnEdit(func(_ editor.Snapshot, cur editor.Snapshot, _ []editor.Change) {
		if c.syncingImportBuf.Load() || c.closed.Load() {
			return
		}
		raw := cur.String()
		c.mu.Lock()
		c.importJSONRaw = raw
		c.mu.Unlock()
		c.refreshImportDiagnosticsOnUI(raw, cur.Version())
	})

	c.reload()
	return c
}

func (c *controller) bindWindow(win *mygo.Window) {
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return
	}
	c.win = win
	c.mu.Unlock()
	mygoui.Invalidate(win)
}

func (c *controller) attachUI(ctx *ui.Context) {
	c.mu.Lock()
	c.uiCtx = ctx
	c.mu.Unlock()
}

func (c *controller) detachUI(ctx *ui.Context) {
	c.mu.Lock()
	if c.uiCtx == ctx {
		c.uiCtx = nil
	}
	c.mu.Unlock()
}

func (c *controller) runOnUI(fn func()) {
	if c.closed.Load() {
		return
	}
	c.mu.Lock()
	ctx := c.uiCtx
	c.mu.Unlock()
	if ctx != nil {
		ctx.Post(func() {
			if !c.closed.Load() {
				fn()
			}
		})
		return
	}
	fn()
}

func (c *controller) cleanup() {
	if !c.closed.CompareAndSwap(false, true) {
		return
	}
	c.mu.Lock()
	cancel := c.runCancel
	c.runCancel = nil
	c.win = nil
	c.uiCtx = nil
	for _, t := range []*time.Timer{c.deleteTimer, c.riskTimer} {
		if t != nil {
			t.Stop()
		}
	}
	c.deleteTimer = nil
	c.riskTimer = nil
	c.deleteArmedID = ""
	c.runRiskArmedID = ""
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if c.offStepsEdit != nil {
		c.offStepsEdit()
	}
	if c.offImportEdit != nil {
		c.offImportEdit()
	}
}

func (c *controller) window() *mygo.Window {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed.Load() {
		return nil
	}
	return c.win
}

func (c *controller) notifyInfo(msg string)    { c.toasts.Info(c.window(), msg) }
func (c *controller) notifySuccess(msg string) { c.toasts.Success(c.window(), msg) }
func (c *controller) notifyWarning(msg string) { c.toasts.Warning(c.window(), msg) }
func (c *controller) notifyError(msg string)   { c.toasts.Error(c.window(), msg) }

func (c *controller) reload() {
	if c.closed.Load() {
		return
	}
	c.clearArmedFlags()
	if c.deps.Workflows == nil {
		c.runOnUI(func() {
			c.applyStatusOnUI(workflows.Status{}, "")
		})
		return
	}
	status := c.deps.Workflows.Status()
	c.runOnUI(func() {
		c.applyStatusOnUI(status, "")
	})
}

func (c *controller) applyStatusOnUI(status workflows.Status, preferredID string) {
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
	c.syncDraftLocked(chosen, found)
	itemsCopy := append([]workflows.Workflow(nil), c.items...)
	c.mu.Unlock()

	c.itemsSig.Set(itemsCopy)
	c.selectedIDSig.Set(chosen.ID)
	c.listSelectedIDSig.Set(chosen.ID)
	c.selectedWFSig.Set(chosen)
	c.pushDraftSignalsOnUI(chosen, found)
}

func (c *controller) syncDraftLocked(wf workflows.Workflow, ok bool) {
	if !ok {
		c.draftName = ""
		c.draftKeyword = ""
		c.draftDesc = ""
		c.draftStepsText = ""
		c.draftEnabled = false
	} else {
		c.draftName = wf.Name
		c.draftKeyword = wf.ID
		c.draftDesc = wf.Description
		c.draftStepsText = formatSteps(wf.Steps)
		c.draftEnabled = wf.Enabled
	}
}

func (c *controller) pushDraftSignalsOnUI(wf workflows.Workflow, ok bool) {
	var name, kw, desc, stepsText string
	var enabled bool
	if ok {
		name = wf.Name
		kw = wf.ID
		desc = wf.Description
		stepsText = formatSteps(wf.Steps)
		enabled = wf.Enabled
	}
	c.draftNameSig.Set(name)
	c.draftKeywordSig.Set(kw)
	c.draftDescSig.Set(desc)
	c.draftStepsTextSig.Set(stepsText)
	c.draftEnabledSig.Set(enabled)

	c.syncingStepsBuf.Store(true)
	c.stepsBuf.Reset(stepsText)
	c.syncingStepsBuf.Store(false)
	c.stepsEditor.Refresh()
	c.refreshStepsDerivedOnUI(stepsText, c.stepsBuf.Version())
}

func (c *controller) selectWorkflow(id string) {
	c.mu.Lock()
	curID := c.selectedID
	if id == "" || id == curID {
		c.mu.Unlock()
		return
	}
	exists := false
	for _, wf := range c.items {
		if wf.ID == id {
			exists = true
			break
		}
	}
	c.mu.Unlock()
	if !exists {
		return
	}

	if c.isDraftModified() {
		c.mu.Lock()
		c.pendingSwitchID = id
		curName := c.draftName
		c.mu.Unlock()
		c.listSelectedIDSig.Set(curID)
		c.discardDialogMsgSig.Set(fmt.Sprintf("当前工作流“%s”有未保存的编辑内容。切换前请选择保存或放弃修改。", nonEmpty(curName, curID)))
		c.discardDialogOpenSig.Set(true)
		return
	}

	c.forceSelectWorkflowOnUI(id)
}

func (c *controller) forceSelectWorkflowOnUI(id string) {
	c.mu.Lock()
	if id == "" {
		c.mu.Unlock()
		return
	}
	var chosen workflows.Workflow
	found := false
	for _, wf := range c.items {
		if wf.ID == id {
			chosen = wf
			found = true
			break
		}
	}
	if !found {
		c.mu.Unlock()
		return
	}
	c.selectedID = chosen.ID
	c.pendingSwitchID = ""
	c.syncDraftLocked(chosen, true)
	c.mu.Unlock()

	c.selectedIDSig.Set(chosen.ID)
	c.listSelectedIDSig.Set(chosen.ID)
	c.selectedWFSig.Set(chosen)
	c.pushDraftSignalsOnUI(chosen, true)

	c.clearArmedFlags()
	c.resetRunOutput()
}

func (c *controller) confirmDiscardAndSwitch() {
	c.mu.Lock()
	target := c.pendingSwitchID
	c.pendingSwitchID = ""
	c.mu.Unlock()
	c.discardDialogOpenSig.Set(false)
	if target != "" {
		c.forceSelectWorkflowOnUI(target)
	}
}

func (c *controller) saveAndSwitch() {
	c.mu.Lock()
	target := c.pendingSwitchID
	c.mu.Unlock()
	c.discardDialogOpenSig.Set(false)
	if c.saveDraft() && target != "" {
		c.mu.Lock()
		c.pendingSwitchID = ""
		c.mu.Unlock()
		c.forceSelectWorkflowOnUI(target)
	}
}

func (c *controller) cancelSwitchDialog() {
	c.mu.Lock()
	c.pendingSwitchID = ""
	curID := c.selectedID
	c.mu.Unlock()
	c.discardDialogOpenSig.Set(false)
	c.listSelectedIDSig.Set(curID)
}

func (c *controller) setDraftName(v string) {
	c.mu.Lock()
	changed := c.draftName != v
	c.draftName = v
	c.mu.Unlock()
	c.draftNameSig.Set(v)
	if changed {
		c.disarmRisk()
	}
}

func (c *controller) setDraftKeyword(v string) {
	c.mu.Lock()
	changed := c.draftKeyword != v
	c.draftKeyword = v
	c.mu.Unlock()
	c.draftKeywordSig.Set(v)
	if changed {
		c.disarmRisk()
	}
}

func (c *controller) setDraftDesc(v string) {
	c.mu.Lock()
	changed := c.draftDesc != v
	c.draftDesc = v
	c.mu.Unlock()
	c.draftDescSig.Set(v)
	if changed {
		c.disarmRisk()
	}
}

func (c *controller) setDraftStepsText(v string) {
	c.mu.Lock()
	changed := c.draftStepsText != v
	c.draftStepsText = v
	c.mu.Unlock()
	c.draftStepsTextSig.Set(v)
	c.syncingStepsBuf.Store(true)
	c.stepsBuf.Reset(v)
	c.syncingStepsBuf.Store(false)
	c.stepsEditor.Refresh()
	c.refreshStepsDerivedOnUI(v, c.stepsBuf.Version())
	if changed {
		c.disarmRisk()
	}
}

func (c *controller) setRunInput(v string) {
	c.mu.Lock()
	c.runInputRaw = v
	c.mu.Unlock()
	c.runInputSig.Set(v)
}

func (c *controller) setImportJSON(v string) {
	c.mu.Lock()
	c.importJSONRaw = v
	c.mu.Unlock()
	c.syncingImportBuf.Store(true)
	c.importBuf.Reset(v)
	c.syncingImportBuf.Store(false)
	c.importEditor.Refresh()
	c.refreshImportDiagnosticsOnUI(v, c.importBuf.Version())
}

// handleEnabledToggled persists Workflow.Enabled directly to SQLite via Service.SetEnabled.
func (c *controller) handleEnabledToggled(next bool) {
	if c.deps.Workflows == nil {
		return
	}
	c.mu.Lock()
	id := c.selectedID
	c.mu.Unlock()
	if id == "" {
		return
	}

	status := c.deps.Workflows.SetEnabled(id, next)
	if status.LastSaveError != "" {
		c.notifyError("切换启用状态失败: " + status.LastSaveError)
		c.draftEnabledSig.Set(!next)
		return
	}

	c.mu.Lock()
	c.status = status
	c.items = append([]workflows.Workflow(nil), status.Workflows...)
	c.draftEnabled = next
	var updated workflows.Workflow
	for _, wf := range c.items {
		if wf.ID == id {
			updated = wf
			break
		}
	}
	itemsCopy := append([]workflows.Workflow(nil), c.items...)
	c.mu.Unlock()

	c.itemsSig.Set(itemsCopy)
	c.selectedWFSig.Set(updated)
	c.draftEnabledSig.Set(next)

	if next {
		c.notifySuccess("已启用工作流：" + id)
	} else {
		c.notifyWarning("已停用工作流：" + id)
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
		c.notifyError("新建失败: " + status.LastSaveError)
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
	c.applyStatusOnUI(status, createdID)
	c.notifySuccess("已新建工作流")
}

func (c *controller) appendTemplateStep() {
	c.mu.Lock()
	cur := strings.TrimRight(c.draftStepsText, "\r\n")
	c.mu.Unlock()
	next := "url {{prev}} | 编码结果"
	if cur != "" {
		next = cur + "\n" + next
	}
	c.setDraftStepsText(next)
}

func (c *controller) moveStepUp(index int) {
	steps := parseSteps(c.draftStepsTextSig.Peek())
	if index <= 0 || index >= len(steps) {
		return
	}
	steps[index-1], steps[index] = steps[index], steps[index-1]
	c.setDraftStepsText(formatSteps(steps))
}

func (c *controller) moveStepDown(index int) {
	steps := parseSteps(c.draftStepsTextSig.Peek())
	if index < 0 || index >= len(steps)-1 {
		return
	}
	steps[index], steps[index+1] = steps[index+1], steps[index]
	c.setDraftStepsText(formatSteps(steps))
}

func (c *controller) removeStepAt(index int) {
	steps := parseSteps(c.draftStepsTextSig.Peek())
	if index < 0 || index >= len(steps) {
		return
	}
	steps = append(steps[:index], steps[index+1:]...)
	c.setDraftStepsText(formatSteps(steps))
}

func (c *controller) reorderSteps(rows []int, to int) {
	steps := parseSteps(c.draftStepsTextSig.Peek())
	if len(steps) == 0 || len(rows) == 0 {
		return
	}
	reordered := ui.MoveItems(steps, rows, to)
	c.setDraftStepsText(formatSteps(reordered))
}

func (c *controller) buildDraft() (workflows.Workflow, string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	origID := c.selectedID
	if origID == "" {
		return workflows.Workflow{}, "", false
	}
	steps := parseSteps(c.draftStepsText)
	wf := workflows.Workflow{
		ID:          strings.TrimSpace(strings.ToLower(c.draftKeyword)),
		Name:        strings.TrimSpace(c.draftName),
		Description: strings.TrimSpace(c.draftDesc),
		Steps:       steps,
		Enabled:     c.draftEnabled,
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
		c.notifyError("关键词 / ID 不能为空（仅支持小写字母、数字和短横线）")
		return false
	}
	if draft.Name == "" {
		c.notifyError("工作流名称不能为空")
		return false
	}
	if len(draft.Steps) == 0 {
		c.notifyError("至少需要配置一个有效步骤")
		return false
	}

	status := c.deps.Workflows.Rename(origID, draft)
	if status.LastSaveError != "" {
		c.notifyError("保存失败: " + status.LastSaveError)
		return false
	}
	c.applyStatusOnUI(status, draft.ID)
	c.notifySuccess("已保存工作流：" + draft.Name)
	return true
}

func (c *controller) deleteSelected() {
	if c.deps.Workflows == nil {
		return
	}
	c.mu.Lock()
	id := c.selectedID
	armedID := c.deleteArmedID
	running := c.running
	c.mu.Unlock()
	if id == "" || running {
		return
	}

	c.disarmRisk()
	if armedID != id {
		c.armDelete(id)
		c.notifyWarning("再次点击“确认删除”以移除工作流：" + id)
		return
	}
	c.disarmDelete()

	status := c.deps.Workflows.Remove(id)
	if status.LastSaveError != "" {
		c.notifyError("删除失败: " + status.LastSaveError)
		return
	}
	c.resetRunOutput()
	c.applyStatusOnUI(status, "")
	c.notifySuccess("已删除工作流：" + id)
}

func (c *controller) exportJSON() {
	if c.deps.Workflows == nil {
		return
	}
	res := c.deps.Workflows.ExportData()
	if !res.OK {
		c.notifyError("导出失败: " + res.Message)
		return
	}
	if c.deps.CopyText != nil && res.JSON != "" {
		if c.deps.CopyText(res.JSON) {
			c.notifySuccess(fmt.Sprintf("已导出 %d 个工作流并复制 JSON（%s）", res.Count, res.Path))
			return
		}
	}
	c.notifySuccess(fmt.Sprintf("已导出 %d 个工作流到 %s", res.Count, res.Path))
}

func (c *controller) toggleImportPanel() {
	c.mu.Lock()
	next := !c.showImport
	c.showImport = next
	empty := strings.TrimSpace(c.importJSONRaw) == ""
	c.mu.Unlock()
	c.showImportSig.Set(next)

	if next && empty && c.deps.ReadClipboard != nil {
		clip := strings.TrimSpace(c.deps.ReadClipboard())
		if strings.HasPrefix(clip, "{") || strings.HasPrefix(clip, "[") {
			c.setImportJSON(clip)
		}
	}
}

func (c *controller) importJSON() {
	if c.deps.Workflows == nil {
		return
	}
	c.mu.Lock()
	raw := strings.TrimSpace(c.importJSONRaw)
	c.mu.Unlock()
	if raw == "" {
		c.notifyWarning("请先粘贴 Fancun 工作流 JSON")
		return
	}
	res := c.deps.Workflows.ImportData(raw)
	if !res.OK {
		c.notifyError("导入失败: " + res.Message)
		return
	}
	c.mu.Lock()
	c.importJSONRaw = ""
	c.showImport = false
	c.mu.Unlock()
	c.setImportJSON("")
	c.showImportSig.Set(false)
	c.applyStatusOnUI(res.Status, "")
	c.notifySuccess(res.Message)
}

// prepareRun validates, auto-saves dirty drafts, and returns the RunRequest ready to execute.
func (c *controller) prepareRun() (workflows.RunRequest, string, bool) {
	if c.deps.Workflows == nil {
		return workflows.RunRequest{}, "工作流服务未初始化", false
	}
	c.mu.Lock()
	if c.running {
		c.mu.Unlock()
		return workflows.RunRequest{}, "工作流正在运行中", false
	}
	id := c.selectedID
	enabled := c.draftEnabled
	riskArmed := c.runRiskArmedID == id
	input := c.runInputRaw
	c.mu.Unlock()
	if id == "" {
		return workflows.RunRequest{}, "未选择工作流", false
	}
	if !enabled {
		c.notifyWarning("当前工作流已停用，请先开启启用开关")
		return workflows.RunRequest{}, "工作流已停用", false
	}

	if c.isDraftModified() {
		if !c.saveDraft() {
			return workflows.RunRequest{}, "保存修改失败", false
		}
		c.mu.Lock()
		id = c.selectedID
		c.mu.Unlock()
	}

	clip := ""
	if c.deps.ReadClipboard != nil {
		clip = c.deps.ReadClipboard()
	}
	return workflows.RunRequest{
		WorkflowID:    id,
		Input:         input,
		ClipboardText: clip,
		Confirmed:     riskArmed,
	}, "", true
}

func (c *controller) finishRun(req workflows.RunRequest, res workflows.RunResult, syncUI bool) workflows.RunResult {
	r := res
	r.Steps = append([]workflows.StepRun(nil), res.Steps...)
	r.RiskReasons = append([]string(nil), res.RiskReasons...)

	c.mu.Lock()
	c.running = false
	c.runCancel = nil
	c.lastRunResult = &r
	c.lastRunOutput = res.Output
	var statusText string
	var state runVisualState
	switch {
	case res.RequiresConfirmation:
		statusText = "需要二次确认 · " + res.Message
		state = runStateWarning
	case res.OK:
		statusText = "运行成功 · " + res.Message
		state = runStateSuccess
	default:
		statusText = "运行失败 · " + res.Message
		state = runStateError
	}
	c.runStatus = statusText
	c.runState = state
	c.mu.Unlock()

	apply := func() {
		c.runningSig.Set(false)
		c.lastRunResultSig.Set(&r)
		c.lastRunOutputSig.Set(res.Output)
		c.runStatusSig.Set(statusText)
		c.runStateSig.Set(state)
		if res.RequiresConfirmation {
			c.armRisk(req.WorkflowID)
		} else {
			c.disarmRisk()
		}
	}
	if syncUI {
		apply()
	} else {
		c.runOnUI(apply)
	}

	if res.RequiresConfirmation {
		c.notifyWarning("工作流包含高风险步骤，请确认后再次点击“确认运行”")
		return res
	}
	if res.OK {
		c.notifySuccess(res.Message)
	} else {
		c.notifyError(res.Message)
	}
	return res
}

// runSelectedAsync starts cancellable asynchronous workflow execution via RunContext.
func (c *controller) runSelectedAsync() <-chan workflows.RunResult {
	done := make(chan workflows.RunResult, 1)
	req, errMsg, ok := c.prepareRun()
	if !ok {
		done <- workflows.RunResult{OK: false, Message: errMsg}
		return done
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultRunTimeout)
	c.mu.Lock()
	c.running = true
	c.runCancel = cancel
	c.runStatus = "运行中..."
	c.runState = runStateRunning
	c.mu.Unlock()

	c.runningSig.Set(true)
	c.runStatusSig.Set("运行中...")
	c.runStateSig.Set(runStateRunning)
	c.setEditorsReadOnly(true)

	go func() {
		defer cancel()
		res := c.deps.Workflows.RunContext(ctx, req)
		c.runOnUI(func() {
			c.setEditorsReadOnly(false)
		})
		done <- c.finishRun(req, res, false)
	}()
	return done
}

func (c *controller) cancelRun() {
	c.mu.Lock()
	cancel := c.runCancel
	running := c.running
	c.mu.Unlock()
	if running && cancel != nil {
		cancel()
		c.notifyWarning("正在取消工作流执行...")
	}
}

// runSelectedSync executes the selected workflow synchronously (used by deterministic tests).
func (c *controller) runSelectedSync() workflows.RunResult {
	req, errMsg, ok := c.prepareRun()
	if !ok {
		return workflows.RunResult{OK: false, Message: errMsg}
	}
	c.mu.Lock()
	c.running = true
	c.runStatus = "运行中..."
	c.runState = runStateRunning
	c.mu.Unlock()
	c.runningSig.Set(true)
	c.runStatusSig.Set("运行中...")
	c.runStateSig.Set(runStateRunning)

	res := c.deps.Workflows.Run(req)
	return c.finishRun(req, res, true)
}

func (c *controller) setEditorsReadOnly(ro bool) {
	c.stepsEditor.ReadOnly = ro
	c.stepsEditor.Refresh()
}

func (c *controller) resetRunOutput() {
	c.mu.Lock()
	c.lastRunResult = nil
	c.lastRunOutput = ""
	c.runStatus = "待运行"
	c.runState = runStateIdle
	c.mu.Unlock()
	c.lastRunResultSig.Set(nil)
	c.lastRunOutputSig.Set("")
	c.runStatusSig.Set("待运行")
	c.runStateSig.Set(runStateIdle)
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
		c.notifySuccess("已复制工作流输出到剪贴板")
	} else {
		c.notifyError("复制输出失败")
	}
}

func (c *controller) armDelete(id string) {
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return
	}
	if c.deleteTimer != nil {
		c.deleteTimer.Stop()
	}
	c.deleteArmedID = id
	c.deleteTimer = time.AfterFunc(armedTimeout, func() {
		c.disarmDeleteAsync()
	})
	c.mu.Unlock()
	c.deleteArmedIDSig.Set(id)
}

func (c *controller) disarmDelete() {
	c.mu.Lock()
	if c.deleteTimer != nil {
		c.deleteTimer.Stop()
		c.deleteTimer = nil
	}
	c.deleteArmedID = ""
	c.mu.Unlock()
	if !c.closed.Load() {
		c.deleteArmedIDSig.Set("")
	}
}

func (c *controller) disarmDeleteAsync() {
	c.mu.Lock()
	if c.deleteTimer != nil {
		c.deleteTimer.Stop()
		c.deleteTimer = nil
	}
	c.deleteArmedID = ""
	c.mu.Unlock()
	c.runOnUI(func() {
		c.deleteArmedIDSig.Set("")
	})
}

func (c *controller) armRisk(id string) {
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return
	}
	if c.riskTimer != nil {
		c.riskTimer.Stop()
	}
	c.runRiskArmedID = id
	c.riskTimer = time.AfterFunc(armedTimeout, func() {
		c.disarmRiskAsync()
	})
	c.mu.Unlock()
	c.runRiskArmedIDSig.Set(id)
}

func (c *controller) disarmRisk() {
	c.mu.Lock()
	if c.riskTimer != nil {
		c.riskTimer.Stop()
		c.riskTimer = nil
	}
	c.runRiskArmedID = ""
	c.mu.Unlock()
	if !c.closed.Load() {
		c.runRiskArmedIDSig.Set("")
	}
}

func (c *controller) disarmRiskAsync() {
	c.mu.Lock()
	if c.riskTimer != nil {
		c.riskTimer.Stop()
		c.riskTimer = nil
	}
	c.runRiskArmedID = ""
	c.mu.Unlock()
	c.runOnUI(func() {
		c.runRiskArmedIDSig.Set("")
	})
}

func (c *controller) clearArmedFlags() {
	c.disarmDelete()
	c.disarmRisk()
}

func (c *controller) refreshStepsDerivedOnUI(text string, version uint64) {
	steps := parseSteps(text)
	cards := make([]stepCardItem, 0, len(steps))
	for i, st := range steps {
		kw, _ := splitCommandFirst(st.Command)
		unknown := kw != "" && !workflows.IsKnownCommandKeyword(kw) && !workflows.IsRecursiveCommand(st.Command) && !strings.Contains(kw, "{")
		cards = append(cards, stepCardItem{
			key:           fmt.Sprintf("step-%d-%s-%s", i, st.Command, st.Pick),
			index:         i,
			total:         len(steps),
			step:          st,
			riskReason:    workflows.InspectCommandRisk(st.Command),
			unknownPlugin: unknown,
		})
	}
	c.stepCardsSig.Set(cards)

	diags := analyzeStepsDiagnostics(text)
	c.lastStepsDiags = diags
	c.stepsEditor.SetDiagnostics(version, diags)

	errCount, warnCount := 0, 0
	for _, d := range diags {
		if d.Severity == editor.SeverityError {
			errCount++
		} else {
			warnCount++
		}
	}
	c.stepsDiagCountSig.Set(len(diags))
	c.stepsDiagHasErrSig.Set(errCount > 0)
	switch {
	case errCount > 0 && warnCount > 0:
		c.stepsDiagSummarySig.Set(fmt.Sprintf("%d 个错误 · %d 个提示", errCount, warnCount))
	case errCount > 0:
		c.stepsDiagSummarySig.Set(fmt.Sprintf("%d 个语法错误", errCount))
	case warnCount > 0:
		c.stepsDiagSummarySig.Set(fmt.Sprintf("%d 个风险/插件提示", warnCount))
	default:
		c.stepsDiagSummarySig.Set("语法正常")
	}
}

func (c *controller) refreshImportDiagnosticsOnUI(raw string, version uint64) {
	diags := analyzeImportJSONDiagnostics(raw)
	c.lastImportDiags = diags
	c.importEditor.SetDiagnostics(version, diags)
	if len(diags) == 0 {
		if strings.TrimSpace(raw) == "" {
			c.importDiagSummarySig.Set("")
		} else {
			c.importDiagSummarySig.Set("JSON 格式有效")
		}
		c.importDiagHasErrSig.Set(false)
		return
	}
	c.importDiagHasErrSig.Set(true)
	c.importDiagSummarySig.Set(diags[0].Message)
}

func (c *controller) buildView() {
	ctx := ui.Current()
	c.attachUI(ctx)
	ui.OnCleanup(func() {
		c.detachUI(ctx)
	})

	mygoui.ApplyPreset(mygoui.PresetWorkflow)
	c.toasts.Bind()
	ui.ToastViewport(func(v ui.Element) {
		v.Style(s.AlignSelf(s.End), s.Margin(s.AutoMargin, 16, 16, 0))
	})

	// Watch sidebar ui.List selection changes and prompt before discarding unsaved drafts.
	ui.Watch(c.listSelectedIDSig.Get, func(nextID, _ string) {
		curID := c.selectedIDSig.Peek()
		if nextID == "" || nextID == curID {
			return
		}
		c.selectWorkflow(nextID)
	})

	// Unsaved draft discard confirmation dialog.
	ui.AlertDialog(
		c.discardDialogOpenSig,
		"存在未保存的修改",
		c.discardDialogMsgSig,
		ui.AlertButton{Label: "取消", OnClick: c.cancelSwitchDialog},
		ui.AlertButton{Label: "放弃修改", Destructive: true, OnClick: c.confirmDiscardAndSwitch},
		ui.AlertButton{Label: "保存并切换", OnClick: c.saveAndSwitch},
	)

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Background),
	).Children(func() {
		// Page Header
		mygoui.PageHeader("工作流中心", "多步命令链编排 · 变量 {{clipboard}} {{input}} {{prev}} {{date}} {{time}} {{uuid}}", func() {
			ui.Show(c.runningSig, func() {
				mygoui.Button("新建工作流", mygoui.ButtonProps{
					Variant:  mygoui.BtnPrimary,
					Size:     mygoui.SizeSmall,
					Icon:     lucide.Plus(),
					Disabled: true,
				})
			}, func() {
				mygoui.Button("新建工作流", mygoui.ButtonProps{
					Variant: mygoui.BtnPrimary,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Plus(),
					OnClick: c.createWorkflow,
				})
			})

			mygoui.Button("导出 JSON", mygoui.ButtonProps{
				Variant: mygoui.BtnDefault,
				Size:    mygoui.SizeSmall,
				Icon:    lucide.Download(),
				OnClick: c.exportJSON,
			})
			mygoui.Button("导入 JSON", mygoui.ButtonProps{
				Variant: mygoui.BtnDefault,
				Size:    mygoui.SizeSmall,
				Icon:    lucide.Upload(),
				OnClick: c.toggleImportPanel,
			})
			ui.Show(c.runningSig, func() {
				mygoui.Button("刷新", mygoui.ButtonProps{
					Variant:  mygoui.BtnDefault,
					Size:     mygoui.SizeSmall,
					Icon:     lucide.RefreshCw(),
					Disabled: true,
				})
			}, func() {
				mygoui.Button("刷新", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.RefreshCw(),
					OnClick: func() {
						c.reload()
						c.notifyInfo("已刷新工作流列表")
					},
				})
			})
		})

		mygoui.ShimmerBar(c.runningSig, s.Palette.Accent)

		// Resizable Split Workspace
		ui.Split(c.splitWidthSig, c.buildSidebar, c.buildEditorPane).
			Limits(ui.SplitLimits{FirstMin: 240, FirstMax: 440, SecondMin: 460}).
			Reset(296).
			Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	})
}

func (c *controller) buildSidebar() {
	filteredMemo := ui.NewMemoFunc(func() []workflows.Workflow {
		return filterWorkflows(c.itemsSig.Get(), c.searchSig.Get())
	}, nil)
	hasFiltered := ui.NewMemo(func() bool {
		return len(filteredMemo.Get()) > 0
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.MinHeight(0),
		s.Background(s.Palette.Background),
		s.Overflow(s.Clip),
	).Children(func() {
		// Search Header
		ui.Column().Style(s.Padding(12, 12, 10, 12), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Icon(lucide.Workflow()).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.Accent), s.NoShrink(true))
				ui.Text("工作流列表").Style(
					s.FontSize(13.5),
					s.FontWeight(s.Semibold),
					s.TextColor(s.Palette.Text),
					s.Grow(1),
					s.MinWidth(0),
					s.NoWrap(true),
				)
			})
			ui.SearchField(c.searchSig).
				Placeholder("搜索名称、关键词或描述...").
				Label("workflow-search").
				Style(s.Width(s.Fill))
		})

		mygoui.DividerH()

		// Virtualized Workflow List
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(8)).Children(func() {
			ui.Show(hasFiltered, func() {
				ui.List(filteredMemo, func(wf workflows.Workflow) string { return wf.ID }, func(wf workflows.Workflow, r ui.ListRow) {
					c.buildWorkflowRow(wf, r)
				}).
					RowHeight(66).
					Select(c.listSelectedIDSig).
					RowLabel(func(wf workflows.Workflow) string { return wf.Name }).
					SelectionColor(s.Palette.Accent.Alpha(0.12)).
					SelectionTextColor(s.Palette.Text).
					Label("工作流侧栏列表").
					Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
			}, func() {
				mygoui.EmptyState(
					lucide.Workflow(),
					"无匹配工作流",
					"尝试清空搜索词或新建一个工作流",
					nil,
				)
			})
		})

		mygoui.DividerH()

		// Sidebar Footer Count
		ui.Row().Style(
			s.Padding(8, 12),
			s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.NoShrink(true),
		).Children(func() {
			ui.Text(func() string {
				all := c.itemsSig.Get()
				shown := filteredMemo.Get()
				if strings.TrimSpace(c.searchSig.Get()) != "" {
					return fmt.Sprintf("匹配 %d / 共 %d 个工作流", len(shown), len(all))
				}
				return fmt.Sprintf("共 %d 个工作流", len(all))
			}).Style(
				s.FontSize(11.5),
				s.TextColor(s.Palette.TextMuted),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
			)
		})
	})
}

func (c *controller) buildWorkflowRow(wf workflows.Workflow, r ui.ListRow) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(62),
		s.Padding(8, 10, 8, 8),
		s.Gap(8),
		s.Align(s.Center),
		s.Radius(8),
		s.Cursor(s.CursorPointer),
		s.Dynamic(func() s.Attr {
			if r.Selected() {
				return s.Of(
					s.Background(s.Palette.Accent.Alpha(0.10)),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Accent.Alpha(0.38)),
				)
			}
			return s.Of(
				s.Background(s.Palette.Surface),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			)
		}),
	).Children(func() {
		ui.Show(r.Selected, func() {
			mygoui.AccentPill(s.Palette.Accent, 24)
		}, func() {
			ui.Box().Style(s.Width(3), s.Height(24), s.NoShrink(true))
		})

		ui.Column().Style(s.Gap(5), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
				ui.Text(mygoui.SingleLineText(wf.Name)).Style(
					s.FontSize(13),
					s.FontWeight(s.Semibold),
					s.TextColor(s.Palette.Text),
					s.Grow(1),
					s.MinWidth(0),
					s.NoWrap(true),
					s.Ellipsis("…"),
				)
				if wf.Enabled && len(wf.Steps) > 0 {
					mygoui.Tag("已启用", mygoui.TagSuccess)
				} else {
					mygoui.Tag("已停用", mygoui.TagDefault)
				}
			})

			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
				mygoui.Tag(mygoui.SingleLineText(wf.ID), mygoui.TagInfo)
				mygoui.Tag(fmt.Sprintf("%d 步", len(wf.Steps)), mygoui.TagDefault)
				if desc := mygoui.SingleLineText(wf.Description); desc != "" {
					ui.Text(desc).Style(
						s.FontSize(11),
						s.TextColor(s.Palette.TextMuted),
						s.Grow(1),
						s.MinWidth(0),
						s.NoWrap(true),
						s.Ellipsis("…"),
					)
				}
			})
		})
	})
}

func (c *controller) buildEditorPane() {
	hasSelection := ui.NewMemo(func() bool {
		return c.selectedIDSig.Get() != ""
	})
	draftDirtyMemo := ui.NewMemo(func() bool {
		orig := c.selectedWFSig.Get()
		if orig.ID == "" {
			return false
		}
		if strings.TrimSpace(strings.ToLower(c.draftKeywordSig.Get())) != orig.ID ||
			strings.TrimSpace(c.draftNameSig.Get()) != orig.Name ||
			strings.TrimSpace(c.draftDescSig.Get()) != orig.Description {
			return true
		}
		return formatSteps(parseSteps(c.draftStepsTextSig.Get())) != formatSteps(orig.Steps)
	})
	deleteArmedMemo := ui.NewMemo(func() bool {
		id := c.selectedIDSig.Get()
		return id != "" && c.deleteArmedIDSig.Get() == id
	})
	hasStepCards := ui.NewMemo(func() bool {
		return len(c.stepCardsSig.Get()) > 0
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.MinWidth(0),
		s.MinHeight(0),
		s.Background(s.Palette.Surface),
		s.Overflow(s.Clip),
	).Children(func() {
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Padding(16, 20), s.Gap(12), s.Width(s.Fill)).Children(func() {
				// Optional Import JSON Panel (with ui/editor.View JSON highlighting + live SetDiagnostics)
				ui.Show(c.showImportSig, func() {
					c.buildImportPanel()
				})

				ui.Show(hasSelection, func() {
					// Editor Header
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
						ui.Text("工作流编辑").Style(
							s.FontSize(14),
							s.FontWeight(s.Semibold),
							s.TextColor(s.Palette.Text),
							s.NoWrap(true),
						)
						ui.Show(draftDirtyMemo, func() {
							mygoui.Tag("未保存", mygoui.TagWarning)
						})
						ui.Spacer()

						ui.Switch(c.draftEnabledSig, "启用").
							Disabled(c.runningSig).
							OnChange(func() {
								c.handleEnabledToggled(c.draftEnabledSig.Peek())
							}).
							Style(s.NoShrink(true))

						ui.Show(c.runningSig, func() {
							mygoui.Button("保存", mygoui.ButtonProps{
								Variant:  mygoui.BtnPrimary,
								Size:     mygoui.SizeSmall,
								Icon:     lucide.Save(),
								Disabled: true,
							})
						}, func() {
							mygoui.Button("保存", mygoui.ButtonProps{
								Variant: mygoui.BtnPrimary,
								Size:    mygoui.SizeSmall,
								Icon:    lucide.Save(),
								OnClick: func() { _ = c.saveDraft() },
							})
						})

						ui.Show(deleteArmedMemo, func() {
							mygoui.Button("确认删除", mygoui.ButtonProps{
								Variant: mygoui.BtnDanger,
								Size:    mygoui.SizeSmall,
								Icon:    lucide.Trash2(),
								OnClick: c.deleteSelected,
							})
						}, func() {
							ui.Show(c.runningSig, func() {
								mygoui.Button("删除", mygoui.ButtonProps{
									Variant:  mygoui.BtnDefault,
									Size:     mygoui.SizeSmall,
									Icon:     lucide.Trash2(),
									Disabled: true,
								})
							}, func() {
								mygoui.Button("删除", mygoui.ButtonProps{
									Variant: mygoui.BtnDefault,
									Size:    mygoui.SizeSmall,
									Icon:    lucide.Trash2(),
									OnClick: c.deleteSelected,
								})
							})
						})
					})

					// Name & Keyword Row
					ui.Row().Style(s.Gap(12), s.Width(s.Fill)).Children(func() {
						ui.Column().Style(s.Gap(4), s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
							ui.Text("名称").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
							ui.TextInput(c.draftNameSig).
								Placeholder("例如：剪贴板文本 -> MD5").
								ReadOnly(c.runningSig).
								OnChange(func() {
									c.setDraftName(c.draftNameSig.Peek())
								}).
								Label("工作流名称").
								Style(s.Width(s.Fill))
						})
						ui.Column().Style(s.Gap(4), s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
							ui.Text("关键词 / ID（小写字母、数字、短横线）").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
							ui.TextInput(c.draftKeywordSig).
								Placeholder("clip-md5").
								ReadOnly(c.runningSig).
								OnChange(func() {
									c.setDraftKeyword(c.draftKeywordSig.Peek())
								}).
								Label("工作流关键词").
								Style(s.Width(s.Fill), s.Font(mygoui.MonoFont))
						})
					})

					// Description Row
					ui.Column().Style(s.Gap(4), s.Width(s.Fill)).Children(func() {
						ui.Text("描述").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
						ui.TextInput(c.draftDescSig).
							Placeholder("描述这个命令链的用途").
							ReadOnly(c.runningSig).
							OnChange(func() {
								c.setDraftDesc(c.draftDescSig.Peek())
							}).
							Label("工作流描述").
							Style(s.Width(s.Fill))
					})

					// Structured Step Cards (with Drag Reorder + Up/Down/Delete Buttons) & Live-Diagnostics Steps Editor
					ui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
						ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
							ui.Text("步骤编排（支持拖拽排序 / 每行一步：命令 | 匹配结果标题）").Style(
								s.FontSize(12),
								s.FontWeight(s.Medium),
								s.TextColor(s.Palette.TextMuted),
								s.Grow(1),
								s.MinWidth(0),
								s.NoWrap(true),
								s.Ellipsis("…"),
							)
							ui.Dynamic(func() {
								summary := c.stepsDiagSummarySig.Get()
								hasErr := c.stepsDiagHasErrSig.Get()
								cnt := c.stepsDiagCountSig.Get()
								col := mygoui.TagSuccess
								if hasErr {
									col = mygoui.TagError
								} else if cnt > 0 {
									col = mygoui.TagWarning
								}
								mygoui.Tag(summary, col)
							})
							ui.Show(c.runningSig, func() {
								mygoui.Button("+ 添加步骤", mygoui.ButtonProps{
									Variant:  mygoui.BtnDefault,
									Size:     mygoui.SizeSmall,
									Disabled: true,
								})
							}, func() {
								mygoui.Button("+ 添加步骤", mygoui.ButtonProps{
									Variant: mygoui.BtnDefault,
									Size:    mygoui.SizeSmall,
									OnClick: c.appendTemplateStep,
								})
							})
						})

						// Structured Step Pipeline Cards with Drag Reorder + Up/Down Buttons
						ui.Show(hasStepCards, func() {
							ui.Column().Style(
								s.Width(s.Fill),
								s.Padding(6),
								s.Radius(8),
								s.Background(s.Palette.Background),
								s.BorderWidth(1),
								s.BorderColor(s.Palette.Border),
								s.Dynamic(func() s.Attr {
									n := len(c.stepCardsSig.Get())
									h := float32(n*44 + 14)
									if h > 196 {
										h = 196
									}
									return s.Height(h)
								}),
							).Children(func() {
								ui.List(c.stepCardsSig, func(item stepCardItem) string { return item.key }, func(item stepCardItem, _ ui.ListRow) {
									c.buildStepCardRow(item)
								}).
									RowHeight(44).
									Reorder(func(rows []int, to int) {
										if !c.runningSig.Peek() {
											c.reorderSteps(rows, to)
										}
									}).
									RowLabel(func(item stepCardItem) string { return item.step.Command }).
									Label("工作流步骤卡片").
									Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
							})
						})

						// Code Editor with Workflow Syntax Highlighting + Live SetDiagnostics
						editor.View(c.stepsEditor).Style(
							s.Width(s.Fill),
							s.Height(156),
							s.Radius(6),
							s.BorderWidth(1),
							s.BorderColor(s.Palette.Border),
						)

						ui.Text(func() string {
							sel := c.selectedWFSig.Get()
							kw := strings.TrimSpace(strings.ToLower(c.draftKeywordSig.Get()))
							if kw == "" {
								kw = sel.ID
							}
							metaWF := sel
							metaWF.ID = kw
							metaWF.Steps = parseSteps(c.draftStepsTextSig.Get())
							return mygoui.SingleLineText(formatWorkflowMeta(metaWF))
						}).Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
					})

					// Interactive Runner Section
					c.buildRunnerSection()
				}, func() {
					mygoui.EmptyState(
						lucide.Workflow(),
						"请选择或新建一个工作流",
						"支持多步命令链编排、JSON 导入导出与交互式运行调试",
						func() {
							mygoui.Button("新建工作流", mygoui.ButtonProps{
								Variant: mygoui.BtnPrimary,
								Size:    mygoui.SizeMiddle,
								Icon:    lucide.Plus(),
								OnClick: c.createWorkflow,
							})
						},
					)
				})
			})
		})
	})
}

func (c *controller) buildStepCardRow(item stepCardItem) {
	idx := item.index
	total := item.total
	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(40),
		s.Padding(4, 8),
		s.Gap(6),
		s.Align(s.Center),
		s.Radius(6),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
	).Children(func() {
		ui.Text(fmt.Sprintf("#%d", idx+1)).Style(
			s.Font(mygoui.MonoFont),
			s.FontSize(11),
			s.FontWeight(s.Bold),
			s.TextColor(s.Palette.Accent),
			s.NoShrink(true),
			s.NoWrap(true),
		)
		ui.Text(mygoui.SingleLineText(item.step.Command)).Style(
			s.Font(mygoui.MonoFont),
			s.FontSize(12),
			s.TextColor(s.Palette.Text),
			s.Grow(1),
			s.MinWidth(0),
			s.NoWrap(true),
			s.Ellipsis("…"),
		)
		if item.step.Pick != "" {
			mygoui.Tag("| "+item.step.Pick, mygoui.TagInfo)
		}
		if item.riskReason != "" {
			mygoui.Tag("高风险", mygoui.TagWarning, lucide.ShieldAlert())
		} else if item.unknownPlugin {
			mygoui.Tag("未知插件", mygoui.TagOrange)
		}
		if idx > 0 {
			mygoui.ActionIcon(lucide.ArrowUp(), mygoui.ActionIconProps{
				Size:  mygoui.SizeSmall,
				Title: "上移步骤",
				OnClick: func() {
					if !c.runningSig.Peek() {
						c.moveStepUp(idx)
					}
				},
			})
		}
		if idx < total-1 {
			mygoui.ActionIcon(lucide.ArrowDown(), mygoui.ActionIconProps{
				Size:  mygoui.SizeSmall,
				Title: "下移步骤",
				OnClick: func() {
					if !c.runningSig.Peek() {
						c.moveStepDown(idx)
					}
				},
			})
		}
		mygoui.ActionIcon(lucide.Trash2(), mygoui.ActionIconProps{
			Size:   mygoui.SizeSmall,
			Title:  "删除步骤",
			Danger: true,
			OnClick: func() {
				if !c.runningSig.Peek() {
					c.removeStepAt(idx)
				}
			},
		})
	})
}

func (c *controller) buildImportPanel() {
	ui.Column().Style(
		s.Padding(12, 14),
		s.Gap(8),
		s.Radius(10),
		s.Background(s.Palette.Background),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Width(s.Fill),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
			ui.Text("导入工作流 JSON").Style(
				s.FontSize(13),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.Text),
				s.NoWrap(true),
			)
			ui.Dynamic(func() {
				summary := c.importDiagSummarySig.Get()
				if summary == "" {
					return
				}
				col := mygoui.TagSuccess
				if c.importDiagHasErrSig.Get() {
					col = mygoui.TagError
				}
				mygoui.Tag(summary, col)
			})
			ui.Spacer()
			if c.deps.ReadClipboard != nil {
				mygoui.Button("粘贴剪贴板", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.ClipboardCopy(),
					OnClick: func() {
						if clip := strings.TrimSpace(c.deps.ReadClipboard()); clip != "" {
							c.setImportJSON(clip)
						} else {
							c.notifyWarning("剪贴板为空")
						}
					},
				})
			}
			mygoui.Button("确认导入", mygoui.ButtonProps{
				Variant: mygoui.BtnPrimary,
				Size:    mygoui.SizeSmall,
				Icon:    lucide.Check(),
				OnClick: c.importJSON,
			})
			mygoui.Button("取消", mygoui.ButtonProps{
				Variant: mygoui.BtnFilled,
				Size:    mygoui.SizeSmall,
				OnClick: func() {
					c.mu.Lock()
					c.showImport = false
					c.mu.Unlock()
					c.showImportSig.Set(false)
				},
			})
		})

		editor.View(c.importEditor).Style(
			s.Width(s.Fill),
			s.Height(148),
			s.Radius(6),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
		)
	})
}

func (c *controller) buildRunnerSection() {
	canCopyOutput := ui.NewMemo(func() bool {
		return strings.TrimSpace(c.lastRunOutputSig.Get()) != "" && c.deps.CopyText != nil
	})
	riskArmedMemo := ui.NewMemo(func() bool {
		id := c.selectedIDSig.Get()
		return id != "" && c.runRiskArmedIDSig.Get() == id
	})
	canRunMemo := ui.NewMemo(func() bool {
		return !c.runningSig.Get() && c.draftEnabledSig.Get() && len(c.stepCardsSig.Get()) > 0
	})

	ui.Column().Style(
		s.Padding(14, 16),
		s.Gap(10),
		s.Radius(10),
		s.Background(s.Palette.Background),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Width(s.Fill),
		s.NoShrink(true),
	).Children(func() {
		// Runner Header
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
			ui.Show(c.runningSig, func() {
				mygoui.Spinner(14, s.Palette.Accent)
			}, func() {
				ui.Icon(lucide.Play()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.Accent), s.NoShrink(true))
			})
			ui.Text("交互式测试运行").Style(
				s.FontSize(13),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.Text),
				s.NoShrink(true),
				s.NoWrap(true),
			)
			ui.Dynamic(func() {
				label, col := runStateBadge(c.runStateSig.Get())
				mygoui.Tag(label, col)
			})
			ui.Text(func() string {
				return mygoui.SingleLineText(c.runStatusSig.Get())
			}).Style(
				s.FontSize(12),
				s.TextColor(s.Palette.TextMuted),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)

			ui.Show(canCopyOutput, func() {
				mygoui.Button("复制输出", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Copy(),
					OnClick: c.copyRunOutput,
				})
			})
		})

		// Runner Input + Run / Cancel Buttons
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
			ui.TextInput(c.runInputSig).
				Placeholder("测试输入（在步骤中使用 {{input}} 或 {input} 引用）...").
				ReadOnly(c.runningSig).
				OnChange(func() {
					c.setRunInput(c.runInputSig.Peek())
				}).
				OnSubmit(func() {
					if canRunMemo.Peek() {
						c.runSelectedAsync()
					}
				}).
				Label("测试输入").
				Style(s.Grow(1), s.Basis(0), s.MinWidth(0))

			ui.Show(c.runningSig, func() {
				mygoui.Button("取消运行", mygoui.ButtonProps{
					Variant: mygoui.BtnDanger,
					Size:    mygoui.SizeMiddle,
					Icon:    lucide.StopCircle(),
					OnClick: c.cancelRun,
				})
			}, func() {
				ui.Show(riskArmedMemo, func() {
					mygoui.Button("确认运行", mygoui.ButtonProps{
						Variant:  mygoui.BtnDanger,
						Size:     mygoui.SizeMiddle,
						Icon:     lucide.ShieldAlert(),
						Disabled: !canRunMemo.Peek(),
						OnClick:  func() { c.runSelectedAsync() },
					})
				}, func() {
					ui.Show(canRunMemo, func() {
						mygoui.Button("运行工作流", mygoui.ButtonProps{
							Variant: mygoui.BtnPrimary,
							Size:    mygoui.SizeMiddle,
							Icon:    lucide.Play(),
							OnClick: func() { c.runSelectedAsync() },
						})
					}, func() {
						mygoui.Button("运行工作流", mygoui.ButtonProps{
							Variant:  mygoui.BtnPrimary,
							Size:     mygoui.SizeMiddle,
							Icon:     lucide.Play(),
							Disabled: true,
						})
					})
				})
			})
		})

		// Live Status & Step Execution Trace
		ui.Column().Style(
			s.Padding(10, 12),
			s.Gap(8),
			s.Radius(6),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
			s.Width(s.Fill),
		).Children(func() {
			ui.Show(c.runningSig, func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					mygoui.Spinner(15, s.Palette.Accent)
					ui.Text("正在异步执行工作流步骤，请稍候...").Style(
						s.FontSize(12),
						s.TextColor(s.Palette.Accent),
					)
				})
			}, func() {
				ui.Dynamic(func() {
					res := c.lastRunResultSig.Get()
					if res == nil {
						ui.Text("点击“运行工作流”查看每一步渲染命令与执行输出。").Style(
							s.FontSize(12),
							s.TextColor(s.Palette.TextMuted),
						)
						return
					}

					if len(res.RiskReasons) > 0 {
						mygoui.Alert(mygoui.AlertWarning, "高风险步骤提示", strings.Join(res.RiskReasons, "；"))
					}

					if len(res.Steps) > 0 {
						for _, st := range res.Steps {
							renderStepResultRow(st)
						}
					} else if strings.TrimSpace(res.Message) != "" {
						ui.Text(res.Message).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.TextColor(s.Palette.Text))
					}

					if strings.TrimSpace(res.Output) != "" {
						ui.Column().Style(
							s.Padding(8, 10),
							s.Gap(4),
							s.Radius(6),
							s.Background(s.Palette.Accent.Alpha(0.08)),
							s.BorderWidth(1),
							s.BorderColor(s.Palette.Accent.Alpha(0.32)),
							s.Width(s.Fill),
						).Children(func() {
							ui.Text("最终输出").Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Accent), s.NoWrap(true))
							ui.Text(res.Output).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.TextColor(s.Palette.Text))
						})
					}
				})
			})
		})
	})
}

func runStateBadge(st runVisualState) (string, mygoui.TagColor) {
	switch st {
	case runStateRunning:
		return "运行中", mygoui.TagPrimary
	case runStateSuccess:
		return "运行成功", mygoui.TagSuccess
	case runStateWarning:
		return "需要确认", mygoui.TagWarning
	case runStateError:
		return "运行失败", mygoui.TagError
	default:
		return "待运行", mygoui.TagDefault
	}
}

func renderStepResultRow(st workflows.StepRun) {
	cmd := st.RenderedCommand
	if cmd == "" {
		cmd = st.Command
	}
	tagLabel := "OK"
	tagColor := mygoui.TagSuccess
	if !st.OK {
		tagLabel = "ERR"
		tagColor = mygoui.TagError
	}

	ui.Column().Style(
		s.Padding(6, 8),
		s.Gap(3),
		s.Radius(5),
		s.Background(s.Palette.Background),
		s.Width(s.Fill),
	).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
			ui.Text(fmt.Sprintf("#%d", st.Index)).Style(
				s.Font(mygoui.MonoFont),
				s.FontSize(11.5),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.TextMuted),
				s.NoShrink(true),
				s.NoWrap(true),
			)
			mygoui.Tag(tagLabel, tagColor)
			ui.Text(mygoui.SingleLineText(cmd)).Style(
				s.Font(mygoui.MonoFont),
				s.FontSize(12),
				s.TextColor(s.Palette.Text),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
		})
		if st.OK {
			if st.PickedTitle != "" {
				ui.Text("命中: "+mygoui.SingleLineText(st.PickedTitle)).Style(
					s.FontSize(11.5),
					s.TextColor(s.Palette.TextMuted),
					s.NoWrap(true),
					s.Ellipsis("…"),
				)
			}
			if st.Output != "" {
				ui.Text("输出: "+st.Output).Style(s.Font(mygoui.MonoFont), s.FontSize(11.5), s.TextColor(s.Palette.Text))
			}
		} else if st.Message != "" {
			ui.Text("错误: "+st.Message).Style(s.FontSize(11.5), s.TextColor(s.Palette.Danger))
		}
	})
}

// workflowStepsLanguage provides syntax highlighting for Fancun workflow step pipelines.
var workflowStepsLanguage = &syntax.Language{
	Name:        "FancunWorkflow",
	LineComment: "#",
	Tokenizer: syntax.TokenizerFunc(func(line string, state uint64, tokens []syntax.Token) ([]syntax.Token, uint64) {
		n := len(line)
		if n == 0 {
			return tokens, state
		}
		i := 0
		for i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i > 0 {
			tokens = append(tokens, syntax.Token{End: i, Kind: syntax.TokenText})
		}
		if i >= n {
			return tokens, state
		}
		if line[i] == '#' {
			tokens = append(tokens, syntax.Token{End: n, Kind: syntax.TokenComment})
			return tokens, state
		}

		// Command keyword (first token)
		kwStart := i
		for i < n && line[i] != ' ' && line[i] != '\t' && line[i] != '|' {
			i++
		}
		if i > kwStart {
			kw := line[kwStart:i]
			kind := syntax.TokenKeyword
			if strings.Contains(kw, "{") {
				kind = syntax.TokenProperty
			}
			tokens = append(tokens, syntax.Token{End: i, Kind: kind})
		}

		inPick := false
		for i < n {
			ch := line[i]
			if ch == '|' && !inPick {
				tokens = append(tokens, syntax.Token{End: i + 1, Kind: syntax.TokenOperator})
				i++
				inPick = true
				continue
			}
			if ch == '{' {
				if i+1 < n && line[i+1] == '{' {
					if rel := strings.Index(line[i+2:], "}}"); rel >= 0 {
						end := i + 2 + rel + 2
						tokens = append(tokens, syntax.Token{End: end, Kind: syntax.TokenProperty})
						i = end
						continue
					}
				} else if rel := strings.IndexByte(line[i+1:], '}'); rel > 0 && !strings.ContainsAny(line[i+1:i+1+rel], " \t\":,{") {
					end := i + 1 + rel + 1
					tokens = append(tokens, syntax.Token{End: end, Kind: syntax.TokenProperty})
					i = end
					continue
				}
			}
			start := i
			i++
			for i < n && line[i] != '{' && (inPick || line[i] != '|') {
				i++
			}
			kind := syntax.TokenText
			if inPick {
				kind = syntax.TokenString
			}
			tokens = append(tokens, syntax.Token{End: i, Kind: kind})
			_ = start
		}
		return tokens, state
	}),
}

func analyzeStepsDiagnostics(raw string) []editor.Diagnostic {
	var diags []editor.Diagnostic
	offset := 0
	for _, line := range strings.Split(raw, "\n") {
		lineLen := len(line)
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			lineStart := offset
			lineEnd := offset + lineLen
			// Trim trailing \r for diagnostic span hygiene.
			if lineEnd > lineStart && raw[lineEnd-1] == '\r' {
				lineEnd--
			}

			cmd, _, hasPipe := strings.Cut(trimmed, "|")
			cmd = strings.TrimSpace(cmd)
			if cmd == "" && hasPipe {
				diags = append(diags, editor.Diagnostic{
					Start:    lineStart,
					End:      lineEnd,
					Severity: editor.SeverityError,
					Message:  "管道符 `|` 前缺少命令",
					Source:   "workflow",
				})
			} else if cmd != "" {
				// 1. Unclosed `{{` brace check
				if strings.Count(trimmed, "{{") != strings.Count(trimmed, "}}") {
					diags = append(diags, editor.Diagnostic{
						Start:    lineStart,
						End:      lineEnd,
						Severity: editor.SeverityError,
						Message:  "模板变量 `{{...}}` 括号未闭合",
						Source:   "workflow",
					})
				}
				// 2. Unknown template placeholders
				if unknown := workflows.UnknownPlaceholders(trimmed); len(unknown) > 0 {
					diags = append(diags, editor.Diagnostic{
						Start:    lineStart,
						End:      lineEnd,
						Severity: editor.SeverityError,
						Message:  "未知模板变量: " + strings.Join(unknown, ", "),
						Source:   "workflow",
					})
				}
				// 3. Recursive workflow call
				if workflows.IsRecursiveCommand(cmd) {
					diags = append(diags, editor.Diagnostic{
						Start:    lineStart,
						End:      lineEnd,
						Severity: editor.SeverityError,
						Message:  "禁止在步骤中递归调用工作流",
						Source:   "workflow",
					})
				} else {
					// 4. Risky command / variable-controlled keyword warning
					if risk := workflows.InspectCommandRisk(cmd); risk != "" {
						diags = append(diags, editor.Diagnostic{
							Start:    lineStart,
							End:      lineEnd,
							Severity: editor.SeverityWarning,
							Message:  "高风险步骤：" + risk,
							Source:   "workflow-risk",
						})
					} else {
						// 5. Unknown plugin keyword warning
						kw, _ := splitCommandFirst(cmd)
						if kw != "" && !workflows.IsKnownCommandKeyword(kw) && !strings.Contains(kw, "{") {
							diags = append(diags, editor.Diagnostic{
								Start:    lineStart,
								End:      lineEnd,
								Severity: editor.SeverityWarning,
								Message:  fmt.Sprintf("未知插件关键词 %q，执行时可能无匹配结果", kw),
								Source:   "workflow-plugin",
							})
						}
					}
				}
			}
		}
		offset += lineLen + 1 // +1 for '\n'
	}
	return diags
}

func analyzeImportJSONDiagnostics(raw string) []editor.Diagnostic {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var anyVal any
	if err := json.Unmarshal([]byte(raw), &anyVal); err != nil {
		start := 0
		end := len(raw)
		if se, ok := err.(*json.SyntaxError); ok && se.Offset > 0 {
			off := int(se.Offset) - 1
			if off >= 0 && off < len(raw) {
				start = off
				end = min(len(raw), off+12)
			}
		}
		return []editor.Diagnostic{{
			Start:    start,
			End:      end,
			Severity: editor.SeverityError,
			Message:  "JSON 语法错误: " + err.Error(),
			Source:   "json",
		}}
	}
	if err := workflows.ValidateImportJSON(raw); err != nil {
		return []editor.Diagnostic{{
			Start:    0,
			End:      len(raw),
			Severity: editor.SeverityWarning,
			Message:  err.Error(),
			Source:   "workflow-import",
		}}
	}
	return nil
}

func splitCommandFirst(value string) (string, string) {
	parts := strings.Fields(strings.TrimSpace(value))
	if len(parts) == 0 {
		return "", ""
	}
	kw := strings.ToLower(parts[0])
	rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(value), parts[0]))
	return kw, rest
}

func filterWorkflows(items []workflows.Workflow, query string) []workflows.Workflow {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return items
	}
	out := make([]workflows.Workflow, 0, len(items))
	for _, wf := range items {
		if strings.Contains(strings.ToLower(wf.Name), q) ||
			strings.Contains(strings.ToLower(wf.ID), q) ||
			strings.Contains(strings.ToLower(wf.Description), q) {
			out = append(out, wf)
		}
	}
	return out
}

func formatSteps(steps []workflows.Step) string {
	lines := make([]string, 0, len(steps))
	for _, st := range steps {
		cmd := strings.TrimSpace(st.Command)
		pick := strings.TrimSpace(st.Pick)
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
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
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
		wf.ID, len(wf.Steps), mygoui.FormatTimestamp(wf.UpdatedAt))
}

func nonEmpty(v, fallback string) string {
	if str := strings.TrimSpace(v); str != "" {
		return str
	}
	return fallback
}
