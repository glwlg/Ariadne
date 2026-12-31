package workflowui

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"fancun/internal/mygoui"
	"fancun/internal/workflows"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

const armedTimeout = 5 * time.Second

// Deps supplies backend services and clipboard hooks for the Workflow center window.
type Deps struct {
	Workflows     *workflows.Service
	ReadClipboard func() string
	CopyText      func(string) bool
}

// NewView constructs the MyGo + Lobe UI view for the Workflow Manager window.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	ctrl := newController(deps)
	return ui.View(ctrl.render), ctrl.bindWindow, ctrl.reload, ctrl.cleanup
}

type renderSnapshot struct {
	items          []workflows.Workflow
	disabledIDs    map[string]bool
	selectedID     string
	selected       workflows.Workflow
	hasSelection   bool
	running        bool
	showImport     bool
	deleteArmedID  string
	runRiskArmedID string
	runStatus      string
	runState       runVisualState
	lastRunResult  *workflows.RunResult
	lastRunOutput  string
}

type runVisualState int

const (
	runStateIdle runVisualState = iota
	runStateRunning
	runStateSuccess
	runStateWarning
	runStateError
)

type controller struct {
	deps   Deps
	toasts mygoui.ToastQueue

	mu             sync.Mutex
	win            *mygo.Window
	closed         bool
	status         workflows.Status
	items          []workflows.Workflow
	disabledIDs    map[string]bool
	selectedID     string
	draftName      string
	draftKeyword   string
	draftDesc      string
	draftStepsText string
	draftEnabled   bool
	draftSyncGen   uint64

	showImport    bool
	importJSONRaw string
	importSyncGen uint64

	runInputRaw    string
	runInputGen    uint64
	running        bool
	deleteArmedID  string
	runRiskArmedID string
	runStatus      string
	runState       runVisualState
	lastRunResult  *workflows.RunResult
	lastRunOutput  string

	deleteTimer *time.Timer
	riskTimer   *time.Timer

	// UI-thread-only state bound to MyGo widgets.
	uiSearch    string
	uiName      string
	uiKeyword   string
	uiDesc      string
	uiStepsText string
	uiEnabled   bool
	uiSyncGen   uint64

	uiImportJSON string
	uiImportGen  uint64

	uiRunInput    string
	uiRunInputGen uint64
}

func newController(deps Deps) *controller {
	c := &controller{
		deps:        deps,
		disabledIDs: map[string]bool{},
		runStatus:   "待运行",
		runState:    runStateIdle,
	}
	c.reload()
	return c
}

func (c *controller) bindWindow(win *mygo.Window) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.win = win
	c.mu.Unlock()
	mygoui.Invalidate(win)
}

func (c *controller) cleanup() {
	c.mu.Lock()
	c.closed = true
	c.win = nil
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
}

func (c *controller) window() *mygo.Window {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	return c.win
}

func (c *controller) invalidate() {
	mygoui.Invalidate(c.window())
}

func (c *controller) notifyInfo(msg string) {
	c.toasts.Info(c.window(), msg)
}

func (c *controller) notifySuccess(msg string) {
	c.toasts.Success(c.window(), msg)
}

func (c *controller) notifyWarning(msg string) {
	c.toasts.Warning(c.window(), msg)
}

func (c *controller) notifyError(msg string) {
	c.toasts.Error(c.window(), msg)
}

func (c *controller) reload() {
	c.clearArmedFlags()
	if c.deps.Workflows == nil {
		c.mu.Lock()
		c.status = workflows.Status{}
		c.items = nil
		c.selectedID = ""
		c.syncDraftLocked(workflows.Workflow{}, false)
		c.mu.Unlock()
		c.invalidate()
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
	c.syncDraftLocked(chosen, found)
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) isEnabledLocked(wf workflows.Workflow) bool {
	return len(wf.Steps) > 0 && !c.disabledIDs[wf.ID]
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
		c.draftEnabled = c.isEnabledLocked(wf)
	}
	c.draftSyncGen++
}

func (c *controller) selectWorkflow(id string) {
	c.mu.Lock()
	if id == "" || id == c.selectedID {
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
	c.syncDraftLocked(chosen, true)
	c.mu.Unlock()

	c.clearArmedFlags()
	c.resetRunOutput()
	c.invalidate()
}

func (c *controller) syncDraftFromUI() {
	c.mu.Lock()
	changed := c.draftName != c.uiName ||
		c.draftKeyword != c.uiKeyword ||
		c.draftDesc != c.uiDesc ||
		c.draftStepsText != c.uiStepsText
	c.draftName = c.uiName
	c.draftKeyword = c.uiKeyword
	c.draftDesc = c.uiDesc
	c.draftStepsText = c.uiStepsText
	c.mu.Unlock()
	if changed {
		c.disarmRisk()
	}
}

func (c *controller) syncImportFromUI() {
	c.mu.Lock()
	c.importJSONRaw = c.uiImportJSON
	c.mu.Unlock()
}

func (c *controller) syncRunInputFromUI() {
	c.mu.Lock()
	c.runInputRaw = c.uiRunInput
	c.mu.Unlock()
}

func (c *controller) setDraftName(v string) {
	c.mu.Lock()
	changed := c.draftName != v
	c.draftName = v
	c.draftSyncGen++
	c.mu.Unlock()
	if changed {
		c.disarmRisk()
		c.invalidate()
	}
}

func (c *controller) setDraftKeyword(v string) {
	c.mu.Lock()
	changed := c.draftKeyword != v
	c.draftKeyword = v
	c.draftSyncGen++
	c.mu.Unlock()
	if changed {
		c.disarmRisk()
		c.invalidate()
	}
}

func (c *controller) setDraftDesc(v string) {
	c.mu.Lock()
	changed := c.draftDesc != v
	c.draftDesc = v
	c.draftSyncGen++
	c.mu.Unlock()
	if changed {
		c.disarmRisk()
		c.invalidate()
	}
}

func (c *controller) setDraftStepsText(v string) {
	c.mu.Lock()
	changed := c.draftStepsText != v
	c.draftStepsText = v
	c.draftSyncGen++
	c.mu.Unlock()
	if changed {
		c.disarmRisk()
		c.invalidate()
	}
}

func (c *controller) setRunInput(v string) {
	c.mu.Lock()
	c.runInputRaw = v
	c.runInputGen++
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) setImportJSON(v string) {
	c.mu.Lock()
	c.importJSONRaw = v
	c.importSyncGen++
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) handleEnabledToggled(next bool) {
	c.mu.Lock()
	id := c.selectedID
	if id == "" {
		c.mu.Unlock()
		return
	}
	if next {
		delete(c.disabledIDs, id)
	} else {
		c.disabledIDs[id] = true
	}
	c.draftEnabled = next
	c.draftSyncGen++
	c.mu.Unlock()

	if next {
		c.notifySuccess("已启用工作流：" + id)
	} else {
		c.notifyWarning("已停用工作流：" + id)
	}
	c.invalidate()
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
	c.applyStatus(status, createdID)
	c.notifySuccess("已新建工作流")
}

func (c *controller) appendTemplateStep() {
	c.mu.Lock()
	cur := strings.TrimRight(c.draftStepsText, "\r\n")
	next := "url {prev} | 编码结果"
	if cur != "" {
		next = cur + "\n" + next
	}
	c.draftStepsText = next
	c.draftSyncGen++
	c.mu.Unlock()
	c.disarmRisk()
	c.invalidate()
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

	status := c.deps.Workflows.Upsert(draft)
	if status.LastSaveError != "" {
		c.notifyError("保存失败: " + status.LastSaveError)
		return false
	}
	if origID != "" && origID != draft.ID {
		c.mu.Lock()
		if c.disabledIDs[origID] {
			delete(c.disabledIDs, origID)
			c.disabledIDs[draft.ID] = true
		}
		c.mu.Unlock()
		status = c.deps.Workflows.Remove(origID)
	}
	c.applyStatus(status, draft.ID)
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
	c.mu.Lock()
	delete(c.disabledIDs, id)
	c.mu.Unlock()
	c.resetRunOutput()
	c.applyStatus(status, "")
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

	if next && empty && c.deps.ReadClipboard != nil {
		clip := strings.TrimSpace(c.deps.ReadClipboard())
		if strings.HasPrefix(clip, "{") || strings.HasPrefix(clip, "[") {
			c.setImportJSON(clip)
		}
	}
	c.invalidate()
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
	c.importSyncGen++
	c.showImport = false
	c.mu.Unlock()
	c.applyStatus(res.Status, "")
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
	disabled := c.disabledIDs[id]
	riskArmed := c.runRiskArmedID == id
	input := c.runInputRaw
	c.mu.Unlock()
	if id == "" {
		return workflows.RunRequest{}, "未选择工作流", false
	}
	if disabled {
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

func (c *controller) finishRun(req workflows.RunRequest, res workflows.RunResult) workflows.RunResult {
	r := res
	c.mu.Lock()
	c.running = false
	c.lastRunResult = &r
	c.lastRunOutput = res.Output
	switch {
	case res.RequiresConfirmation:
		c.runStatus = "需要二次确认 · " + res.Message
		c.runState = runStateWarning
	case res.OK:
		c.runStatus = "运行成功 · " + res.Message
		c.runState = runStateSuccess
	default:
		c.runStatus = "运行失败 · " + res.Message
		c.runState = runStateError
	}
	c.mu.Unlock()

	if res.RequiresConfirmation {
		c.armRisk(req.WorkflowID)
		c.notifyWarning("工作流包含高风险步骤，请确认后再次点击“确认运行”")
		c.invalidate()
		return res
	}
	c.disarmRisk()

	if res.OK {
		c.notifySuccess(res.Message)
	} else {
		c.notifyError(res.Message)
	}
	c.invalidate()
	return res
}

// runSelectedAsync starts asynchronous workflow execution and updates live status & step results.
func (c *controller) runSelectedAsync() <-chan workflows.RunResult {
	done := make(chan workflows.RunResult, 1)
	req, errMsg, ok := c.prepareRun()
	if !ok {
		done <- workflows.RunResult{OK: false, Message: errMsg}
		return done
	}

	c.mu.Lock()
	c.running = true
	c.runStatus = "运行中..."
	c.runState = runStateRunning
	c.mu.Unlock()
	c.invalidate()

	go func() {
		res := c.deps.Workflows.Run(req)
		done <- c.finishRun(req, res)
	}()
	return done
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
	res := c.deps.Workflows.Run(req)
	return c.finishRun(req, res)
}

func (c *controller) resetRunOutput() {
	c.mu.Lock()
	c.lastRunResult = nil
	c.lastRunOutput = ""
	c.runStatus = "待运行"
	c.runState = runStateIdle
	c.mu.Unlock()
	c.invalidate()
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
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.deleteTimer != nil {
		c.deleteTimer.Stop()
	}
	c.deleteArmedID = id
	c.deleteTimer = time.AfterFunc(armedTimeout, func() {
		c.disarmDelete()
	})
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) disarmDelete() {
	c.mu.Lock()
	if c.deleteTimer != nil {
		c.deleteTimer.Stop()
		c.deleteTimer = nil
	}
	changed := c.deleteArmedID != ""
	c.deleteArmedID = ""
	c.mu.Unlock()
	if changed {
		c.invalidate()
	}
}

func (c *controller) armRisk(id string) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.riskTimer != nil {
		c.riskTimer.Stop()
	}
	c.runRiskArmedID = id
	c.riskTimer = time.AfterFunc(armedTimeout, func() {
		c.disarmRisk()
	})
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) disarmRisk() {
	c.mu.Lock()
	if c.riskTimer != nil {
		c.riskTimer.Stop()
		c.riskTimer = nil
	}
	changed := c.runRiskArmedID != ""
	c.runRiskArmedID = ""
	c.mu.Unlock()
	if changed {
		c.invalidate()
	}
}

func (c *controller) clearArmedFlags() {
	c.disarmDelete()
	c.disarmRisk()
}

func (c *controller) snapshotAndSyncUI() renderSnapshot {
	c.mu.Lock()
	if c.uiSyncGen != c.draftSyncGen {
		c.uiName = c.draftName
		c.uiKeyword = c.draftKeyword
		c.uiDesc = c.draftDesc
		c.uiStepsText = c.draftStepsText
		c.uiEnabled = c.draftEnabled
		c.uiSyncGen = c.draftSyncGen
	} else {
		draftChanged := false
		if c.uiName != c.draftName {
			c.draftName = c.uiName
			draftChanged = true
		}
		if c.uiKeyword != c.draftKeyword {
			c.draftKeyword = c.uiKeyword
			draftChanged = true
		}
		if c.uiDesc != c.draftDesc {
			c.draftDesc = c.uiDesc
			draftChanged = true
		}
		if c.uiStepsText != c.draftStepsText {
			c.draftStepsText = c.uiStepsText
			draftChanged = true
		}
		if draftChanged {
			if c.riskTimer != nil {
				c.riskTimer.Stop()
				c.riskTimer = nil
			}
			c.runRiskArmedID = ""
		}
	}

	if c.uiImportGen != c.importSyncGen {
		c.uiImportJSON = c.importJSONRaw
		c.uiImportGen = c.importSyncGen
	} else if c.uiImportJSON != c.importJSONRaw {
		c.importJSONRaw = c.uiImportJSON
	}

	if c.uiRunInputGen != c.runInputGen {
		c.uiRunInput = c.runInputRaw
		c.uiRunInputGen = c.runInputGen
	} else if c.uiRunInput != c.runInputRaw {
		c.runInputRaw = c.uiRunInput
	}

	var sel workflows.Workflow
	hasSel := false
	for _, wf := range c.items {
		if wf.ID == c.selectedID {
			sel = wf
			hasSel = true
			break
		}
	}
	disabledCopy := make(map[string]bool, len(c.disabledIDs))
	for k, v := range c.disabledIDs {
		disabledCopy[k] = v
	}
	var runResCopy *workflows.RunResult
	if c.lastRunResult != nil {
		cp := *c.lastRunResult
		cp.Steps = append([]workflows.StepRun(nil), c.lastRunResult.Steps...)
		cp.RiskReasons = append([]string(nil), c.lastRunResult.RiskReasons...)
		runResCopy = &cp
	}

	snap := renderSnapshot{
		items:          append([]workflows.Workflow(nil), c.items...),
		disabledIDs:    disabledCopy,
		selectedID:     c.selectedID,
		selected:       sel,
		hasSelection:   hasSel,
		running:        c.running,
		showImport:     c.showImport,
		deleteArmedID:  c.deleteArmedID,
		runRiskArmedID: c.runRiskArmedID,
		runStatus:      c.runStatus,
		runState:       c.runState,
		lastRunResult:  runResCopy,
		lastRunOutput:  c.lastRunOutput,
	}
	c.mu.Unlock()
	return snap
}

func (c *controller) render(ctx *ui.Context) {
	mygoui.ApplyPreset(ctx, mygoui.PresetWorkflow)
	tk := mygoui.Tokens(ctx)
	snap := c.snapshotAndSyncUI()

	subtitle := fmt.Sprintf("共 %d 个工作流 · 变量 {clipboard} {input} {prev}", len(snap.items))

	ui.Column(ctx).Fill().Background(tk.BgLayout).Children(func() {
		// Top Page Header
		mygoui.PageHeader(ctx, "工作流中心", subtitle, func() {
			if action.Button(ctx, "新建工作流", action.ButtonProps{
				Variant: action.Primary,
				Size:    theme.Small,
			}).Disabled(snap.running).Clicked() {
				c.createWorkflow()
			}
			if action.Button(ctx, "导出 JSON", action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Clicked() {
				c.exportJSON()
			}
			if action.Button(ctx, "导入 JSON", action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Clicked() {
				c.toggleImportPanel()
			}
			if action.Button(ctx, "刷新", action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Disabled(snap.running).Clicked() {
				c.reload()
				c.notifyInfo("已刷新工作流列表")
			}
		})

		mygoui.ShimmerBar(ctx, "wf-running", snap.running, tk.Primary)

		// Main Split Workspace
		ui.Row(ctx).Grow(1).MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
			c.renderSidebar(ctx, tk, snap)
			mygoui.DividerV(ctx)
			c.renderEditorPane(ctx, tk, snap)
		})

		// Floating Toasts
		c.toasts.FlushAndRender(ctx)
	})
}

func (c *controller) renderSidebar(ctx *ui.Context, tk *theme.Tokens, snap renderSnapshot) {
	filtered := filterWorkflows(snap.items, c.uiSearch)
	countLabel := fmt.Sprintf("共 %d 个工作流", len(snap.items))
	if strings.TrimSpace(c.uiSearch) != "" {
		countLabel = fmt.Sprintf("匹配 %d / 共 %d 个工作流", len(filtered), len(snap.items))
	}

	ui.Column(ctx).Width(284).Shrink(0).FillHeight().Background(tk.BgLayout).Clip().Children(func() {
		// Search Bar
		ui.Column(ctx).Padding(12, 12, 10, 12).Gap(8).Shrink(0).Children(func() {
			ui.Row(ctx).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(ctx, lucide.Workflow()).FontSize(15).TextColor(tk.Primary).Shrink(0)
				ui.Text(ctx, "工作流列表").FontSize(13.5).FontWeight(600).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()
			})
			field.SearchBar(ctx.Key("workflow-search"), &c.uiSearch, field.SearchBarProps{
				Placeholder: "搜索名称、关键词或描述...",
				Size:        theme.Small,
			})
		})

		mygoui.DividerH(ctx)

		// Scrollable Workflow List
		layout.ScrollArea(ctx, layout.ScrollAreaProps{Direction: layout.Vertical}, func() {
			ui.Column(ctx).Padding(8).Gap(6).FillWidth().Children(func() {
				if len(filtered) == 0 {
					display.Empty(ctx, display.EmptyProps{
						Icon:        lucide.Workflow(),
						Title:       "无匹配工作流",
						Description: "尝试清空搜索词或新建一个工作流",
					})
					return
				}
				for _, wf := range filtered {
					enabled := len(wf.Steps) > 0 && !snap.disabledIDs[wf.ID]
					c.renderWorkflowRow(ctx, tk, wf, enabled, wf.ID == snap.selectedID)
				}
			})
		}).Grow(1).MinHeight(0).FillWidth()

		mygoui.DividerH(ctx)

		// Sidebar Footer Count
		ui.Row(ctx).Padding(8, 12).AlignItems(ui.Center).Background(tk.BgContainer).Shrink(0).Children(func() {
			ui.Text(ctx, countLabel).FontSize(11.5).TextColor(tk.TextSecondary).Grow(1).MinWidth(0).SingleLine()
		})
	})
}

func (c *controller) renderWorkflowRow(ctx *ui.Context, tk *theme.Tokens, wf workflows.Workflow, enabled bool, selected bool) {
	row := ui.Row(ctx.Key("wf-row-"+wf.ID)).
		Padding(8, 10, 8, 8).
		Gap(8).
		AlignItems(ui.Center).
		Radius(8).
		FillWidth().
		Cursor(ui.CursorPointer)

	switch {
	case selected:
		row.Background(tk.PrimaryFillQuaternary).Border(1, tk.PrimaryBorder)
	case row.Hovered():
		row.Background(tk.BgContainer).Border(1, tk.Border)
	default:
		row.Background(tk.BgContainer).Border(1, tk.BorderSecondary)
	}

	row.Children(func() {
		if selected {
			mygoui.AccentPill(ctx, tk.Primary, 24)
		} else {
			ui.Box(ctx).Width(3).Height(24).Shrink(0)
		}
		ui.Column(ctx).Gap(5).Grow(1).MinWidth(0).Children(func() {
			ui.Row(ctx).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
				ui.Text(ctx, mygoui.SingleLineText(wf.Name)).
					FontSize(13).
					FontWeight(600).
					TextColor(tk.Text).
					Grow(1).
					MinWidth(0).
					SingleLine()

				if enabled {
					display.Tag(ctx, "已启用", display.TagProps{
						Variant: display.TagFilled,
						Color:   display.TagSuccess,
						Size:    theme.Small,
					}).Shrink(0)
				} else {
					display.Tag(ctx, "已停用", display.TagProps{
						Variant: display.TagFilled,
						Color:   display.TagGray,
						Size:    theme.Small,
					}).Shrink(0)
				}
			})

			ui.Row(ctx).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
				display.Tag(ctx, mygoui.SingleLineText(wf.ID), display.TagProps{
					Variant: display.TagFilled,
					Color:   display.TagInfo,
					Size:    theme.Small,
				}).Font("monospace").Shrink(0)

				display.Tag(ctx, fmt.Sprintf("%d 步", len(wf.Steps)), display.TagProps{
					Variant: display.TagOutlined,
					Color:   display.TagGray,
					Size:    theme.Small,
				}).Shrink(0)

				if desc := mygoui.SingleLineText(wf.Description); desc != "" {
					ui.Text(ctx, desc).
						FontSize(11).
						TextColor(tk.TextSecondary).
						Grow(1).
						MinWidth(0).
						SingleLine()
				}
			})
		})
	})

	if row.Clicked() {
		c.selectWorkflow(wf.ID)
	}
}

func (c *controller) renderEditorPane(ctx *ui.Context, tk *theme.Tokens, snap renderSnapshot) {
	ui.Column(ctx).Grow(1).Basis(0).MinWidth(0).FillHeight().Background(tk.BgContainer).Clip().Children(func() {
		layout.ScrollArea(ctx, layout.ScrollAreaProps{Direction: layout.Vertical}, func() {
			ui.Column(ctx).Padding(16, 20).Gap(12).FillWidth().Children(func() {
				// Optional Import JSON Panel
				if snap.showImport {
					c.renderImportPanel(ctx, tk)
				}

				if !snap.hasSelection {
					ui.Column(ctx).Padding(36, 16).AlignItems(ui.Center).FillWidth().Children(func() {
						display.Empty(ctx, display.EmptyProps{
							Icon:        lucide.Workflow(),
							Title:       "请选择或新建一个工作流",
							Description: "支持多步命令链编排、JSON 导入导出与交互式运行调试",
							Action: func() {
								if action.Button(ctx, "新建工作流", action.ButtonProps{
									Variant: action.Primary,
									Size:    theme.Middle,
								}).Clicked() {
									c.createWorkflow()
								}
							},
						})
					})
					return
				}

				sel := snap.selected
				deleteArmed := snap.deleteArmedID == sel.ID
				riskArmed := snap.runRiskArmedID == sel.ID

				deleteLabel := "删除"
				if deleteArmed {
					deleteLabel = "确认删除"
				}

				// Editor Header
				ui.Row(ctx).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
					ui.Text(ctx, "工作流编辑").FontSize(14).FontWeight(600).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()

					ui.Row(ctx).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(ctx, "启用").FontSize(12.5).FontWeight(500).TextColor(tk.Text).SingleLine()
						sw := choice.Switch(ctx.Key("wf-ed-sw-"+sel.ID), &c.uiEnabled, choice.SwitchProps{
							Size: theme.Middle,
						}).Disabled(snap.running)
						if sw.Changed() {
							c.handleEnabledToggled(c.uiEnabled)
						}
					})

					if action.Button(ctx, "保存", action.ButtonProps{
						Variant: action.Primary,
						Size:    theme.Small,
					}).Disabled(snap.running).Clicked() {
						c.saveDraft()
					}

					delBtn := action.Button(ctx, deleteLabel, action.ButtonProps{
						Variant: action.Default,
						Size:    theme.Small,
					}).Disabled(snap.running)
					if deleteArmed {
						delBtn.Background(tk.Error).Border(1, tk.Error).TextColor(tk.White)
					} else if !snap.running {
						delBtn.TextColor(tk.ErrorText).Border(1, tk.ErrorBorder)
					}
					if delBtn.Clicked() {
						c.deleteSelected()
					}
				})

				// Name & Keyword Row
				ui.Row(ctx).Gap(12).FillWidth().Children(func() {
					ui.Column(ctx).Gap(4).Grow(1).Basis(0).MinWidth(0).Children(func() {
						ui.Text(ctx, "名称").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
						nameIn := field.Input(ctx.Key("wf-name-"+sel.ID), &c.uiName, field.InputProps{
							Placeholder: "例如：剪贴板文本 -> MD5",
							Size:        theme.Middle,
						}).ReadOnly(snap.running)
						if nameIn.Changed() {
							c.syncDraftFromUI()
						}
					})
					ui.Column(ctx).Gap(4).Grow(1).Basis(0).MinWidth(0).Children(func() {
						ui.Text(ctx, "关键词 / ID（小写字母、数字、短横线）").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
						kwIn := field.Input(ctx.Key("wf-kw-"+sel.ID), &c.uiKeyword, field.InputProps{
							Placeholder: "clip-md5",
							Size:        theme.Middle,
						}).Font("monospace").ReadOnly(snap.running)
						if kwIn.Changed() {
							c.syncDraftFromUI()
						}
					})
				})

				// Description Row
				ui.Column(ctx).Gap(4).FillWidth().Children(func() {
					ui.Text(ctx, "描述").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
					descIn := field.Input(ctx.Key("wf-desc-"+sel.ID), &c.uiDesc, field.InputProps{
						Placeholder: "描述这个命令链的用途",
						Size:        theme.Middle,
					}).ReadOnly(snap.running)
					if descIn.Changed() {
						c.syncDraftFromUI()
					}
				})

				// Steps Editor
				ui.Column(ctx).Gap(6).FillWidth().Children(func() {
					ui.Row(ctx).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
						ui.Text(ctx, "步骤列表（每行一步：命令 | 匹配结果标题）").
							FontSize(12).
							TextColor(tk.TextSecondary).
							Grow(1).
							MinWidth(0).
							SingleLine()
						if action.Button(ctx, "+ 添加步骤", action.ButtonProps{
							Variant: action.Default,
							Size:    theme.Small,
						}).Disabled(snap.running).Shrink(0).Clicked() {
							c.appendTemplateStep()
						}
					})

					stepsArea := field.TextArea(ctx.Key("wf-steps-"+sel.ID), &c.uiStepsText, field.TextAreaProps{
						Placeholder: "hash {clipboard} | MD5\nurl {prev} | 编码结果",
						MinRows:     5,
						MaxRows:     12,
					}).Font("monospace").FontSize(12.5).ReadOnly(snap.running)
					if stepsArea.Changed() {
						c.syncDraftFromUI()
					}

					draftSteps := parseSteps(c.uiStepsText)
					metaWF := sel
					if kw := strings.TrimSpace(strings.ToLower(c.uiKeyword)); kw != "" {
						metaWF.ID = kw
					}
					metaWF.Steps = draftSteps
					ui.Text(ctx, mygoui.SingleLineText(formatWorkflowMeta(metaWF))).
						FontSize(11.5).
						TextColor(tk.TextSecondary).
						SingleLine()
				})

				// Interactive Runner Section
				c.renderRunnerSection(ctx, tk, snap, sel, riskArmed)
			})
		}).Grow(1).MinHeight(0).FillWidth()
	})
}

func (c *controller) renderImportPanel(ctx *ui.Context, tk *theme.Tokens) {
	ui.Column(ctx).
		Padding(12, 14).
		Gap(8).
		Radius(tk.BorderRadiusLG).
		Background(tk.BgLayout).
		Border(1, tk.BorderSecondary).
		FillWidth().
		Shrink(0).
		Children(func() {
			ui.Row(ctx).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
				ui.Text(ctx, "导入工作流 JSON").FontSize(13).FontWeight(600).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()
				if c.deps.ReadClipboard != nil {
					if action.Button(ctx, "粘贴剪贴板", action.ButtonProps{
						Variant: action.Default,
						Size:    theme.Small,
					}).Shrink(0).Clicked() {
						if clip := strings.TrimSpace(c.deps.ReadClipboard()); clip != "" {
							c.setImportJSON(clip)
						} else {
							c.notifyWarning("剪贴板为空")
						}
					}
				}
				if action.Button(ctx, "确认导入", action.ButtonProps{
					Variant: action.Primary,
					Size:    theme.Small,
				}).Shrink(0).Clicked() {
					c.importJSON()
				}
				if action.Button(ctx, "取消", action.ButtonProps{
					Variant: action.Filled,
					Size:    theme.Small,
				}).Shrink(0).Clicked() {
					c.mu.Lock()
					c.showImport = false
					c.mu.Unlock()
					c.invalidate()
				}
			})

			impArea := field.TextArea(ctx.Key("wf-import-json"), &c.uiImportJSON, field.TextAreaProps{
				Placeholder: "粘贴 Fancun 导出的工作流 JSON...",
				MinRows:     3,
				MaxRows:     6,
			}).Font("monospace").FontSize(12)
			if impArea.Changed() {
				c.syncImportFromUI()
			}
		})
}

func (c *controller) renderRunnerSection(ctx *ui.Context, tk *theme.Tokens, snap renderSnapshot, sel workflows.Workflow, riskArmed bool) {
	runBtnLabel := "运行工作流"
	if snap.running {
		runBtnLabel = "运行中..."
	} else if riskArmed {
		runBtnLabel = "确认运行"
	}

	canRun := !snap.running && !snap.disabledIDs[sel.ID] && len(parseSteps(c.uiStepsText)) > 0

	statusTagText := "待运行"
	statusTagColor := display.TagGray
	switch snap.runState {
	case runStateRunning:
		statusTagText = "运行中"
		statusTagColor = display.TagProcessing
	case runStateSuccess:
		statusTagText = "运行成功"
		statusTagColor = display.TagSuccess
	case runStateWarning:
		statusTagText = "需要确认"
		statusTagColor = display.TagWarning
	case runStateError:
		statusTagText = "运行失败"
		statusTagColor = display.TagError
	}

	ui.Column(ctx).
		Padding(14, 16).
		Gap(10).
		Radius(tk.BorderRadiusLG).
		Background(tk.BgLayout).
		Border(1, tk.BorderSecondary).
		FillWidth().
		Shrink(0).
		Children(func() {
			// Runner Header
			ui.Row(ctx).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
				ui.Icon(ctx, lucide.Play()).FontSize(14).TextColor(tk.Primary).Shrink(0)
				ui.Text(ctx, "交互式测试运行").FontSize(13).FontWeight(600).TextColor(tk.Text).Shrink(0).SingleLine()
				display.Tag(ctx, statusTagText, display.TagProps{
					Variant: display.TagFilled,
					Color:   statusTagColor,
					Size:    theme.Small,
				}).Shrink(0)
				ui.Text(ctx, mygoui.SingleLineText(snap.runStatus)).
					FontSize(12).
					TextColor(tk.TextSecondary).
					Grow(1).
					MinWidth(0).
					SingleLine()

				if strings.TrimSpace(snap.lastRunOutput) != "" && c.deps.CopyText != nil {
					if action.Button(ctx, "复制输出", action.ButtonProps{
						Variant: action.Default,
						Size:    theme.Small,
					}).Shrink(0).Clicked() {
						c.copyRunOutput()
					}
				}
			})

			// Runner Input + Run Button
			ui.Row(ctx).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
				ui.Column(ctx).Grow(1).Basis(0).MinWidth(0).Children(func() {
					runIn := field.Input(ctx.Key("wf-run-input"), &c.uiRunInput, field.InputProps{
						Placeholder: "测试输入（在步骤中使用 {input} 引用）...",
						Size:        theme.Middle,
					}).ReadOnly(snap.running)
					if runIn.Changed() {
						c.syncRunInputFromUI()
					}
				})

				runBtn := action.Button(ctx, runBtnLabel, action.ButtonProps{
					Variant: action.Primary,
					Size:    theme.Middle,
				}).Disabled(!canRun).Shrink(0)
				if riskArmed {
					runBtn.Background(tk.Warning).Border(1, tk.Warning).TextColor(tk.White)
				}
				if runBtn.Clicked() {
					c.runSelectedAsync()
				}
			})

			// Live Status & Step Results
			ui.Column(ctx).
				Padding(10, 12).
				Gap(8).
				Radius(tk.BorderRadius).
				Background(tk.BgContainer).
				Border(1, tk.BorderSecondary).
				FillWidth().
				Children(func() {
					if snap.running {
						ui.Text(ctx, "正在异步执行工作流步骤，请稍候...").
							FontSize(12).
							TextColor(tk.Primary)
						return
					}
					if snap.lastRunResult == nil {
						ui.Text(ctx, "点击“运行工作流”查看每一步渲染命令与执行输出。").
							FontSize(12).
							TextColor(tk.TextTertiary)
						return
					}

					res := snap.lastRunResult
					if len(res.RiskReasons) > 0 {
						feedback.Alert(ctx, "高风险步骤提示", feedback.AlertProps{
							Type:        feedback.Warning,
							Variant:     feedback.Soft,
							Description: strings.Join(res.RiskReasons, "；"),
						})
					}

					if len(res.Steps) > 0 {
						for _, st := range res.Steps {
							c.renderStepResultRow(ctx, tk, st)
						}
					} else if strings.TrimSpace(res.Message) != "" {
						ui.Text(ctx, res.Message).Font("monospace").FontSize(12).TextColor(tk.Text)
					}

					if strings.TrimSpace(res.Output) != "" {
						ui.Column(ctx).
							Padding(8, 10).
							Gap(4).
							Radius(tk.BorderRadiusSM).
							Background(tk.PrimaryFillQuaternary).
							Border(1, tk.PrimaryBorder).
							FillWidth().
							Children(func() {
								ui.Text(ctx, "最终输出").FontSize(11.5).FontWeight(600).TextColor(tk.PrimaryText).SingleLine()
								ui.Text(ctx, res.Output).Font("monospace").FontSize(12).TextColor(tk.Text)
							})
					}
				})
		})
}

func (c *controller) renderStepResultRow(ctx *ui.Context, tk *theme.Tokens, st workflows.StepRun) {
	cmd := st.RenderedCommand
	if cmd == "" {
		cmd = st.Command
	}
	tagLabel := "OK"
	tagColor := display.TagSuccess
	if !st.OK {
		tagLabel = "ERR"
		tagColor = display.TagError
	}

	ui.Column(ctx.Key(fmt.Sprintf("wf-step-res-%d", st.Index))).
		Padding(6, 8).
		Gap(3).
		Radius(tk.BorderRadiusSM).
		Background(tk.FillQuaternary).
		FillWidth().
		Children(func() {
			ui.Row(ctx).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
				ui.Text(ctx, fmt.Sprintf("#%d", st.Index)).Font("monospace").FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary).Shrink(0).SingleLine()
				display.Tag(ctx, tagLabel, display.TagProps{
					Variant: display.TagFilled,
					Color:   tagColor,
					Size:    theme.Small,
				}).Shrink(0)
				ui.Text(ctx, mygoui.SingleLineText(cmd)).Font("monospace").FontSize(12).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()
			})
			if st.OK {
				if st.PickedTitle != "" {
					ui.Text(ctx, "命中: "+mygoui.SingleLineText(st.PickedTitle)).FontSize(11.5).TextColor(tk.TextSecondary).SingleLine()
				}
				if st.Output != "" {
					ui.Text(ctx, "输出: "+st.Output).Font("monospace").FontSize(11.5).TextColor(tk.Text)
				}
			} else if st.Message != "" {
				ui.Text(ctx, "错误: "+st.Message).FontSize(11.5).TextColor(tk.ErrorText)
			}
		})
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
		wf.ID, len(wf.Steps), mygoui.FormatTimestamp(wf.UpdatedAt))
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
