package hostsui

import (
	"fmt"
	"strings"
	"sync"
	"time"

	hostsservice "fancun/internal/hosts"
	"fancun/internal/mygoui"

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

// Deps supplies backend services and clipboard hooks for the Hosts center window.
type Deps struct {
	Hosts    *hostsservice.Service
	CopyText func(string) bool
}

// NewView constructs the MyGo + Lobe UI view for the Hosts Manager window.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	ctrl := newController(deps)
	return ui.View(ctrl.render), ctrl.bindWindow, ctrl.reload, ctrl.cleanup
}

type renderSnapshot struct {
	status        hostsservice.Status
	profiles      []hostsservice.Profile
	selectedID    string
	selected      hostsservice.Profile
	hasSelection  bool
	busy          bool
	busyOp        string
	deleteArmedID string
	applyArmed    bool
	rollbackArmed bool
	showPreview   bool
	lastPreview   *hostsservice.ApplyPreview
	previewSum    string
	previewDetail string
}

type controller struct {
	deps   Deps
	toasts mygoui.ToastQueue

	mu            sync.Mutex
	win           *mygo.Window
	closed        bool
	status        hostsservice.Status
	profiles      []hostsservice.Profile
	selectedID    string
	draftTitle    string
	draftURL      string
	draftContent  string
	draftEnabled  bool
	draftSyncGen  uint64
	busy          bool
	busyOp        string
	deleteArmedID string
	applyArmed    bool
	rollbackArmed bool
	showPreview   bool
	lastPreview   *hostsservice.ApplyPreview
	previewSum    string
	previewDetail string

	deleteTimer   *time.Timer
	applyTimer    *time.Timer
	rollbackTimer *time.Timer

	// UI-thread-only state bound to MyGo widgets.
	uiSearch     string
	uiTitle      string
	uiURL        string
	uiContent    string
	uiEnabled    bool
	uiSyncGen    uint64
	uiRowEnabled map[string]*bool
}

func newController(deps Deps) *controller {
	c := &controller{
		deps:         deps,
		uiRowEnabled: make(map[string]*bool),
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
	for _, t := range []*time.Timer{c.deleteTimer, c.applyTimer, c.rollbackTimer} {
		if t != nil {
			t.Stop()
		}
	}
	c.deleteTimer = nil
	c.applyTimer = nil
	c.rollbackTimer = nil
	c.deleteArmedID = ""
	c.applyArmed = false
	c.rollbackArmed = false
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
	if c.deps.Hosts == nil {
		c.mu.Lock()
		c.status = hostsservice.Status{}
		c.profiles = nil
		c.selectedID = ""
		c.syncDraftLocked(hostsservice.Profile{}, false)
		c.mu.Unlock()
		c.invalidate()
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
	c.syncDraftLocked(chosen, found)
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) syncDraftLocked(p hostsservice.Profile, ok bool) {
	if !ok {
		c.draftTitle = ""
		c.draftURL = ""
		c.draftContent = ""
		c.draftEnabled = false
	} else {
		c.draftTitle = p.Title
		c.draftURL = p.URL
		c.draftContent = p.Content
		c.draftEnabled = p.Enabled
	}
	c.draftSyncGen++
}

func (c *controller) selectProfile(id string) {
	c.mu.Lock()
	if id == "" || id == c.selectedID {
		c.mu.Unlock()
		return
	}
	var chosen hostsservice.Profile
	found := false
	for _, p := range c.profiles {
		if p.ID == id {
			chosen = p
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
	c.invalidate()
}

func (c *controller) syncDraftFromUI() {
	c.mu.Lock()
	changed := c.draftTitle != c.uiTitle || c.draftURL != c.uiURL || c.draftContent != c.uiContent
	c.draftTitle = c.uiTitle
	c.draftURL = c.uiURL
	c.draftContent = c.uiContent
	c.mu.Unlock()
	if changed {
		c.disarmApply()
		c.disarmRollback()
	}
}

func (c *controller) setDraftTitle(v string) {
	c.mu.Lock()
	changed := c.draftTitle != v
	c.draftTitle = v
	c.draftSyncGen++
	c.mu.Unlock()
	if changed {
		c.disarmApply()
		c.disarmRollback()
		c.invalidate()
	}
}

func (c *controller) setDraftURL(v string) {
	c.mu.Lock()
	changed := c.draftURL != v
	c.draftURL = v
	c.draftSyncGen++
	c.mu.Unlock()
	if changed {
		c.disarmApply()
		c.disarmRollback()
		c.invalidate()
	}
}

func (c *controller) setDraftContent(v string) {
	c.mu.Lock()
	changed := c.draftContent != v
	c.draftContent = v
	c.draftSyncGen++
	c.mu.Unlock()
	if changed {
		c.disarmApply()
		c.disarmRollback()
		c.invalidate()
	}
}

func (c *controller) handleEnabledToggled(next bool) {
	c.mu.Lock()
	sel, ok := c.selectedProfileLocked()
	busy := c.busy
	c.mu.Unlock()
	if !ok || sel.System || busy || c.deps.Hosts == nil {
		return
	}
	c.toggleProfileEnabled(sel.ID, next)
}

func (c *controller) toggleProfileEnabled(id string, next bool) {
	if c.deps.Hosts == nil || id == "" {
		return
	}
	c.mu.Lock()
	if c.busy {
		c.mu.Unlock()
		return
	}
	var target hostsservice.Profile
	found := false
	for _, p := range c.profiles {
		if p.ID == id {
			target = p
			found = true
			break
		}
	}
	isSelected := c.selectedID == id
	c.mu.Unlock()
	if !found || target.System || target.Enabled == next {
		return
	}

	c.disarmApply()
	c.disarmRollback()

	var status hostsservice.Status
	label := target.Title
	if isSelected {
		draft, ok := c.currentDraft()
		if ok && draft.Title != "" && (draft.Title != target.Title || draft.Content != target.Content || draft.URL != target.URL || draft.Type != target.Type) {
			draft.Enabled = next
			status = c.deps.Hosts.Upsert(draft)
			label = draft.Title
		} else {
			status = c.deps.Hosts.SetEnabled(id, next)
		}
	} else {
		status = c.deps.Hosts.SetEnabled(id, next)
	}

	if status.LastSaveError != "" {
		c.notifyError("切换状态失败: " + status.LastSaveError)
		c.applyStatus(status, c.currentSelectedID())
		return
	}
	c.applyStatus(status, c.currentSelectedID())
	if next {
		c.notifySuccess("已启用配置：" + label)
	} else {
		c.notifyInfo("已停用配置：" + label)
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
		c.notifyError("新建配置失败: " + status.LastSaveError)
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
	c.notifySuccess("已新建 Hosts 配置")
}

func (c *controller) currentDraft() (hostsservice.Profile, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sel, ok := c.selectedProfileLocked()
	if !ok {
		return hostsservice.Profile{}, false
	}
	draft := sel
	if !draft.System {
		draft.Title = strings.TrimSpace(c.draftTitle)
		draft.URL = strings.TrimSpace(c.draftURL)
		draft.Content = c.draftContent
		draft.Enabled = c.draftEnabled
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
		c.notifyError("配置名称不能为空")
		return false
	}
	status := c.deps.Hosts.Upsert(draft)
	if status.LastSaveError != "" {
		c.notifyError("保存失败: " + status.LastSaveError)
		return false
	}
	c.applyStatus(status, draft.ID)
	c.notifySuccess("已保存配置：" + draft.Title)
	return true
}

func (c *controller) deleteSelected() {
	if c.deps.Hosts == nil {
		return
	}
	c.mu.Lock()
	sel, ok := c.selectedProfileLocked()
	armedID := c.deleteArmedID
	busy := c.busy
	c.mu.Unlock()
	if !ok || sel.System || busy {
		return
	}

	c.disarmApply()
	c.disarmRollback()

	if armedID != sel.ID {
		c.armDelete(sel.ID)
		c.notifyWarning("再次点击“确认删除”以移除配置：" + sel.Title)
		return
	}
	c.disarmDelete()

	status := c.deps.Hosts.Remove(sel.ID)
	if status.LastSaveError != "" {
		c.notifyError("删除失败: " + status.LastSaveError)
		return
	}
	c.applyStatus(status, "")
	c.notifySuccess("已删除配置：" + sel.Title)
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
		c.notifyWarning("请先填写远程 Hosts URL")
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
			c.notifyError("拉取远程失败: " + status.LastRemoteError)
			return
		}
		c.applyStatus(status, id)
		c.notifySuccess("已拉取远程 Hosts 内容")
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
		c.notifyError("生成预览失败: " + preview.LastPreviewError)
		return false
	}
	if len(preview.Conflicts) > 0 {
		c.notifyWarning(fmt.Sprintf("预览已生成：发现 %d 处域名冲突，请确认后再写入", len(preview.Conflicts)))
	} else {
		c.notifySuccess("已生成生效预览")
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
		c.notifyWarning("请检查生效预览，再次点击“确认写入系统 Hosts”以写入")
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
		c.notifySuccess(res.Message)
	} else {
		msg := res.LastApplyError
		if msg == "" {
			msg = res.Message
		}
		c.applyStatus(c.deps.Hosts.Status(), c.currentSelectedID())
		c.notifyError("写入失败: " + msg)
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
		c.notifyWarning("再次点击“确认回滚备份”以恢复上次备份的系统 Hosts")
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
		c.notifySuccess(res.Message)
	} else {
		msg := res.LastApplyError
		if msg == "" {
			msg = res.Message
		}
		c.notifyError("回滚失败: " + msg)
	}
}

func (c *controller) showPreviewResult(preview hostsservice.ApplyPreview) {
	p := preview
	sum := formatPreviewSummary(preview)
	detail := formatPreviewDetail(preview)
	c.mu.Lock()
	c.lastPreview = &p
	c.previewSum = sum
	c.previewDetail = detail
	c.showPreview = true
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) hidePreview() {
	c.mu.Lock()
	c.showPreview = false
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) copyPreview() {
	if c.deps.CopyText == nil {
		return
	}
	c.mu.Lock()
	detail := strings.TrimSpace(c.previewDetail)
	c.mu.Unlock()
	if detail == "" {
		return
	}
	if c.deps.CopyText(detail) {
		c.notifySuccess("已复制预览内容到剪贴板")
	} else {
		c.notifyError("复制预览内容失败")
	}
}

func (c *controller) setBusy(busy bool, op string) {
	c.mu.Lock()
	c.busy = busy
	if busy {
		c.busyOp = op
	} else if c.busyOp == op {
		c.busyOp = ""
	}
	c.mu.Unlock()
	c.invalidate()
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

func (c *controller) armApply() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.applyTimer != nil {
		c.applyTimer.Stop()
	}
	c.applyArmed = true
	c.applyTimer = time.AfterFunc(armedTimeout, func() {
		c.disarmApply()
	})
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) disarmApply() {
	c.mu.Lock()
	if c.applyTimer != nil {
		c.applyTimer.Stop()
		c.applyTimer = nil
	}
	changed := c.applyArmed
	c.applyArmed = false
	c.mu.Unlock()
	if changed {
		c.invalidate()
	}
}

func (c *controller) armRollback() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.rollbackTimer != nil {
		c.rollbackTimer.Stop()
	}
	c.rollbackArmed = true
	c.rollbackTimer = time.AfterFunc(armedTimeout, func() {
		c.disarmRollback()
	})
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) disarmRollback() {
	c.mu.Lock()
	if c.rollbackTimer != nil {
		c.rollbackTimer.Stop()
		c.rollbackTimer = nil
	}
	changed := c.rollbackArmed
	c.rollbackArmed = false
	c.mu.Unlock()
	if changed {
		c.invalidate()
	}
}

func (c *controller) clearArmedFlags() {
	c.disarmDelete()
	c.disarmApply()
	c.disarmRollback()
}

func (c *controller) snapshotAndSyncUI() renderSnapshot {
	c.mu.Lock()
	if c.uiSyncGen != c.draftSyncGen {
		c.uiTitle = c.draftTitle
		c.uiURL = c.draftURL
		c.uiContent = c.draftContent
		c.uiEnabled = c.draftEnabled
		c.uiSyncGen = c.draftSyncGen
	} else {
		draftChanged := false
		if c.uiTitle != c.draftTitle {
			c.draftTitle = c.uiTitle
			draftChanged = true
		}
		if c.uiURL != c.draftURL {
			c.draftURL = c.uiURL
			draftChanged = true
		}
		if c.uiContent != c.draftContent {
			c.draftContent = c.uiContent
			draftChanged = true
		}
		if draftChanged {
			if c.applyTimer != nil {
				c.applyTimer.Stop()
				c.applyTimer = nil
			}
			c.applyArmed = false
			if c.rollbackTimer != nil {
				c.rollbackTimer.Stop()
				c.rollbackTimer = nil
			}
			c.rollbackArmed = false
		}
	}

	sel, hasSel := c.selectedProfileLocked()
	var prevCopy *hostsservice.ApplyPreview
	if c.lastPreview != nil {
		cp := *c.lastPreview
		prevCopy = &cp
	}
	snap := renderSnapshot{
		status:        c.status,
		profiles:      append([]hostsservice.Profile(nil), c.profiles...),
		selectedID:    c.selectedID,
		selected:      sel,
		hasSelection:  hasSel,
		busy:          c.busy,
		busyOp:        c.busyOp,
		deleteArmedID: c.deleteArmedID,
		applyArmed:    c.applyArmed,
		rollbackArmed: c.rollbackArmed,
		showPreview:   c.showPreview,
		lastPreview:   prevCopy,
		previewSum:    c.previewSum,
		previewDetail: c.previewDetail,
	}
	c.mu.Unlock()

	// Refresh per-row switch states on the UI thread.
	seen := make(map[string]bool, len(snap.profiles))
	for _, p := range snap.profiles {
		seen[p.ID] = true
		if ptr, ok := c.uiRowEnabled[p.ID]; ok {
			*ptr = p.Enabled
		} else {
			v := p.Enabled
			c.uiRowEnabled[p.ID] = &v
		}
	}
	for id := range c.uiRowEnabled {
		if !seen[id] {
			delete(c.uiRowEnabled, id)
		}
	}
	return snap
}

func (c *controller) render(ctx *ui.Context) {
	mygoui.ApplyPreset(ctx, mygoui.PresetSlate)
	tk := mygoui.Tokens(ctx)
	snap := c.snapshotAndSyncUI()

	conflicts := 0
	if snap.lastPreview != nil {
		conflicts = len(snap.lastPreview.Conflicts)
	}
	subtitle := fmt.Sprintf("%d 个方案启用 · 无冲突", snap.status.EnabledCount)
	if conflicts > 0 {
		subtitle = fmt.Sprintf("%d 个方案启用 · %d 处冲突", snap.status.EnabledCount, conflicts)
	}

	applyLabel := "应用到系统 Hosts"
	if snap.busy && snap.busyOp == "apply" {
		applyLabel = "写入中..."
	} else if snap.applyArmed {
		applyLabel = "确认写入系统 Hosts"
	}

	rollbackLabel := "回滚备份"
	if snap.busy && snap.busyOp == "rollback" {
		rollbackLabel = "回滚中..."
	} else if snap.rollbackArmed {
		rollbackLabel = "确认回滚备份"
	}

	ui.Column(ctx).Fill().Background(tk.BgLayout).Children(func() {
		// Top Page Header
		mygoui.PageHeader(ctx, "Hosts 管理中心", subtitle, func() {
			if action.Button(ctx, "预览差异", action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Disabled(snap.busy).Clicked() {
				c.previewApply()
			}

			rbBtn := action.Button(ctx, rollbackLabel, action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Disabled(snap.busy || !snap.status.CanRollback)
			if snap.rollbackArmed {
				rbBtn.Background(tk.Error).Border(1, tk.Error).TextColor(tk.White)
			}
			if rbBtn.Clicked() {
				c.rollbackHosts()
			}

			applyBtn := action.Button(ctx, applyLabel, action.ButtonProps{
				Variant: action.Primary,
				Size:    theme.Small,
			}).Disabled(snap.busy)
			if snap.applyArmed {
				applyBtn.Background(tk.Warning).Border(1, tk.Warning).TextColor(tk.White)
			}
			if applyBtn.Clicked() {
				c.applyHosts()
			}

			if action.Button(ctx, "刷新", action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Disabled(snap.busy).Clicked() {
				c.reload()
				c.notifyInfo("已刷新 Hosts 配置")
			}
		})

		mygoui.ShimmerBar(ctx, "hosts-busy", snap.busy, tk.Primary)

		// Main Split Workspace
		ui.Row(ctx).Grow(1).MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
			c.renderSidebar(ctx, tk, snap)
			mygoui.DividerV(ctx)
			c.renderEditorPane(ctx, tk, snap)
		})

		mygoui.DividerH(ctx)

		// Footer: Hosts File Path & Backup Status
		c.renderFooter(ctx, tk, snap)

		// Floating Toasts
		c.toasts.FlushAndRender(ctx)
	})
}

func (c *controller) renderSidebar(ctx *ui.Context, tk *theme.Tokens, snap renderSnapshot) {
	filtered := filterProfiles(snap.profiles, c.uiSearch)
	nonSystemTotal := 0
	for _, p := range snap.profiles {
		if !p.System {
			nonSystemTotal++
		}
	}

	countText := fmt.Sprintf("已启用 %d / %d", snap.status.EnabledCount, nonSystemTotal)
	if strings.TrimSpace(c.uiSearch) != "" {
		countText = fmt.Sprintf("匹配 %d · 已启用 %d / %d", len(filtered), snap.status.EnabledCount, nonSystemTotal)
	}

	ui.Column(ctx).Width(284).Shrink(0).FillHeight().Background(tk.BgLayout).Clip().Children(func() {
		// Sidebar Header
		ui.Row(ctx).Padding(12, 12, 8, 12).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(ctx, lucide.Server()).FontSize(15).TextColor(tk.Primary).Shrink(0)
			ui.Text(ctx, "Hosts 配置").FontSize(13.5).FontWeight(600).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()
			if action.Button(ctx, "新建配置", action.ButtonProps{
				Variant: action.Primary,
				Size:    theme.Small,
			}).Disabled(snap.busy).Clicked() {
				c.createProfile()
			}
		})

		// Search Filter
		ui.Column(ctx).Padding(0, 12, 10, 12).Shrink(0).Children(func() {
			field.SearchBar(ctx.Key("hosts-search"), &c.uiSearch, field.SearchBarProps{
				Placeholder: "搜索配置名称、URL 或规则...",
				Size:        theme.Small,
			})
		})

		mygoui.DividerH(ctx)

		// Scrollable Profile List
		layout.ScrollArea(ctx, layout.ScrollAreaProps{Direction: layout.Vertical}, func() {
			ui.Column(ctx).Padding(8).Gap(6).FillWidth().Children(func() {
				if len(filtered) == 0 {
					display.Empty(ctx, display.EmptyProps{
						Icon:        lucide.Server(),
						Title:       "无匹配配置",
						Description: "尝试清空搜索词或新建一个 Hosts 配置",
					})
					return
				}
				for _, p := range filtered {
					c.renderProfileRow(ctx, tk, p, p.ID == snap.selectedID, snap.busy)
				}
			})
		}).Grow(1).MinHeight(0).FillWidth()

		mygoui.DividerH(ctx)

		// Sidebar Footer Count
		ui.Row(ctx).Padding(8, 12).AlignItems(ui.Center).Background(tk.BgContainer).Shrink(0).Children(func() {
			ui.Text(ctx, countText).FontSize(11.5).TextColor(tk.TextSecondary).Grow(1).MinWidth(0).SingleLine()
		})
	})
}

func (c *controller) renderProfileRow(ctx *ui.Context, tk *theme.Tokens, p hostsservice.Profile, selected bool, busy bool) {
	row := ui.Row(ctx.Key("hosts-row-"+p.ID)).
		Padding(8, 10, 8, 8).
		Gap(8).
		AlignItems(ui.Center).
		Radius(8).
		FillWidth()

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
			mygoui.AccentPill(ctx, tk.Primary, 22)
		} else {
			ui.Box(ctx).Width(3).Height(22).Shrink(0)
		}
		// Left clickable area for selecting this profile
		infoCol := ui.Column(ctx.Key("hosts-select-"+p.ID)).
			Gap(4).
			Grow(1).
			MinWidth(0).
			Cursor(ui.CursorPointer)
		infoCol.Children(func() {
			ui.Text(ctx, mygoui.SingleLineText(p.Title)).
				FontSize(13).
				FontWeight(600).
				TextColor(tk.Text).
				SingleLine()

			ui.Row(ctx).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
				isRemote := p.Type == "remote" || strings.TrimSpace(p.URL) != ""
				switch {
				case p.System:
					display.Tag(ctx, "只读", display.TagProps{
						Variant: display.TagFilled,
						Color:   display.TagGray,
						Size:    theme.Small,
					}).Shrink(0)
				case isRemote:
					display.Tag(ctx, "远程", display.TagProps{
						Variant: display.TagFilled,
						Color:   display.TagInfo,
						Size:    theme.Small,
					}).Shrink(0)
				default:
					display.Tag(ctx, "本地", display.TagProps{
						Variant: display.TagFilled,
						Color:   display.TagGray,
						Size:    theme.Small,
					}).Shrink(0)
				}
				ui.Text(ctx, mygoui.SingleLineText(profileRowSubtitle(p))).
					FontSize(11).
					TextColor(tk.TextSecondary).
					Grow(1).
					MinWidth(0).
					SingleLine()
			})
		})
		if infoCol.Clicked() {
			c.selectProfile(p.ID)
		}

		// Right enable/disable toggle or system badge
		if p.System {
			display.Tag(ctx, "系统", display.TagProps{
				Variant: display.TagOutlined,
				Color:   display.TagWarning,
				Size:    theme.Small,
			}).Shrink(0)
		} else {
			swPtr := c.uiRowEnabled[p.ID]
			if swPtr == nil {
				v := p.Enabled
				swPtr = &v
				c.uiRowEnabled[p.ID] = swPtr
			}
			sw := choice.Switch(ctx.Key("hosts-row-sw-"+p.ID), swPtr, choice.SwitchProps{
				Size: theme.Small,
			}).Disabled(busy).Shrink(0)
			if sw.Changed() {
				c.toggleProfileEnabled(p.ID, *swPtr)
			}
		}
	})
}

func (c *controller) renderEditorPane(ctx *ui.Context, tk *theme.Tokens, snap renderSnapshot) {
	ui.Column(ctx).Grow(1).Basis(0).MinWidth(0).FillHeight().Background(tk.BgContainer).Clip().Children(func() {
		if !snap.hasSelection {
			ui.Column(ctx).Fill().AlignItems(ui.Center).Justify(ui.Center).Padding(24).Children(func() {
				display.Empty(ctx, display.EmptyProps{
					Icon:        lucide.Server(),
					Title:       "请选择或新建一个 Hosts 配置",
					Description: "支持本地编辑、远程 URL 拉取、冲突检测、生效差异预览与一键回滚",
					Action: func() {
						if action.Button(ctx, "新建配置", action.ButtonProps{
							Variant: action.Primary,
							Size:    theme.Middle,
						}).Clicked() {
							c.createProfile()
						}
					},
				})
			})
			return
		}

		sel := snap.selected
		editable := !sel.System && !snap.busy
		hasURL := strings.TrimSpace(c.uiURL) != ""
		deleteArmed := snap.deleteArmedID == sel.ID

		deleteLabel := "删除"
		if deleteArmed {
			deleteLabel = "确认删除"
		}
		fetchLabel := "拉取远程"
		if snap.busy && snap.busyOp == "fetch" {
			fetchLabel = "拉取中..."
		}

		// Build live draft copy for accurate metadata preview
		draftMeta := sel
		if !sel.System {
			draftMeta.Title = c.uiTitle
			draftMeta.URL = c.uiURL
			draftMeta.Content = c.uiContent
			if hasURL {
				draftMeta.Type = "remote"
			} else {
				draftMeta.Type = "local"
			}
		}

		layout.ScrollArea(ctx, layout.ScrollAreaProps{Direction: layout.Vertical}, func() {
			ui.Column(ctx).Padding(16, 20).Gap(12).FillWidth().Children(func() {
				// Top Row: Title + System Badge + Enabled Switch + Save + Delete
				ui.Row(ctx).Gap(12).AlignItems(ui.End).FillWidth().Children(func() {
					ui.Column(ctx).Gap(4).Grow(1).Basis(0).MinWidth(0).Children(func() {
						ui.Text(ctx, "配置名称").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
						titleIn := field.Input(ctx.Key("hosts-title-"+sel.ID), &c.uiTitle, field.InputProps{
							Placeholder: "例如：开发环境 / 测试集群",
							Size:        theme.Middle,
						}).ReadOnly(!editable)
						if titleIn.Changed() {
							c.syncDraftFromUI()
						}
					})

					ui.Row(ctx).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
						if sel.System {
							display.Tag(ctx, "系统只读", display.TagProps{
								Variant: display.TagFilled,
								Color:   display.TagWarning,
								Size:    theme.Middle,
							}).Shrink(0)
						}

						ui.Row(ctx).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Text(ctx, "启用").FontSize(12.5).FontWeight(500).TextColor(tk.Text).SingleLine()
							sw := choice.Switch(ctx.Key("hosts-ed-sw-"+sel.ID), &c.uiEnabled, choice.SwitchProps{
								Size: theme.Middle,
							}).Disabled(!editable)
							if sw.Changed() {
								c.handleEnabledToggled(c.uiEnabled)
							}
						})

						if action.Button(ctx, "保存", action.ButtonProps{
							Variant: action.Primary,
							Size:    theme.Small,
						}).Disabled(!editable).Clicked() {
							c.saveDraft()
						}

						delBtn := action.Button(ctx, deleteLabel, action.ButtonProps{
							Variant: action.Default,
							Size:    theme.Small,
						}).Disabled(!editable)
						if deleteArmed {
							delBtn.Background(tk.Error).Border(1, tk.Error).TextColor(tk.White)
						} else if editable {
							delBtn.TextColor(tk.ErrorText).Border(1, tk.ErrorBorder)
						}
						if delBtn.Clicked() {
							c.deleteSelected()
						}
					})
				})

				// Remote URL Row
				ui.Column(ctx).Gap(4).FillWidth().Children(func() {
					ui.Text(ctx, "远程 Hosts URL（可选，留空为本地配置）").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
					ui.Row(ctx).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
						ui.Column(ctx).Grow(1).Basis(0).MinWidth(0).Children(func() {
							urlIn := field.Input(ctx.Key("hosts-url-"+sel.ID), &c.uiURL, field.InputProps{
								Placeholder: "https://example.com/hosts.txt",
								Size:        theme.Middle,
							}).ReadOnly(!editable)
							if urlIn.Changed() {
								c.syncDraftFromUI()
							}
						})
						if !sel.System && hasURL {
							if action.Button(ctx, fetchLabel, action.ButtonProps{
								Variant: action.Default,
								Size:    theme.Small,
							}).Disabled(!editable).Shrink(0).Clicked() {
								c.fetchRemoteAsync()
							}
						}
					})
				})

				// Metadata Summary Line
				ui.Text(ctx, mygoui.SingleLineText(formatProfileMeta(draftMeta))).
					FontSize(11.5).
					TextColor(tk.TextSecondary).
					SingleLine()

				// Monospace Hosts Content TextArea
				ui.Column(ctx).Gap(4).FillWidth().Children(func() {
					ui.Text(ctx, "Hosts 内容").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
					area := field.TextArea(ctx.Key("hosts-content-"+sel.ID), &c.uiContent, field.TextAreaProps{
						Placeholder: "127.0.0.1 example.local",
						MinRows:     10,
						MaxRows:     22,
					}).Font("monospace").FontSize(12.5).ReadOnly(!editable)
					if area.Changed() {
						c.syncDraftFromUI()
					}
				})

				// Merged Preview / Diff Panel
				if snap.showPreview {
					c.renderPreviewSection(ctx, tk, snap)
				}
			})
		}).Grow(1).MinHeight(0).FillWidth()
	})
}

func (c *controller) renderPreviewSection(ctx *ui.Context, tk *theme.Tokens, snap renderSnapshot) {
	conflictCount := 0
	if snap.lastPreview != nil {
		conflictCount = len(snap.lastPreview.Conflicts)
	}

	ui.Column(ctx).
		Padding(12, 14).
		Gap(10).
		Radius(tk.BorderRadiusLG).
		Background(tk.BgLayout).
		Border(1, tk.BorderSecondary).
		FillWidth().
		Shrink(0).
		Children(func() {
			ui.Row(ctx).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
				ui.Icon(ctx, lucide.FileCode()).FontSize(15).TextColor(tk.Primary).Shrink(0)
				ui.Text(ctx, "生效预览 / 差异对比").FontSize(13).FontWeight(600).TextColor(tk.Text).Shrink(0).SingleLine()
				if conflictCount > 0 {
					display.Tag(ctx, fmt.Sprintf("%d 处冲突", conflictCount), display.TagProps{
						Variant: display.TagFilled,
						Color:   display.TagWarning,
						Size:    theme.Small,
					}).Shrink(0)
				} else {
					display.Tag(ctx, "无冲突", display.TagProps{
						Variant: display.TagFilled,
						Color:   display.TagSuccess,
						Size:    theme.Small,
					}).Shrink(0)
				}
				ui.Text(ctx, mygoui.SingleLineText(snap.previewSum)).
					FontSize(11.5).
					TextColor(tk.TextSecondary).
					Grow(1).
					MinWidth(0).
					SingleLine()

				if c.deps.CopyText != nil && strings.TrimSpace(snap.previewDetail) != "" {
					if action.Button(ctx, "复制预览", action.ButtonProps{
						Variant: action.Default,
						Size:    theme.Small,
					}).Shrink(0).Clicked() {
						c.copyPreview()
					}
				}
				if action.Button(ctx, "收起", action.ButtonProps{
					Variant: action.Filled,
					Size:    theme.Small,
				}).Shrink(0).Clicked() {
					c.hidePreview()
				}
			})

			if snap.lastPreview != nil && len(snap.lastPreview.Conflicts) > 0 {
				var lines []string
				for _, cf := range snap.lastPreview.Conflicts {
					lines = append(lines, fmt.Sprintf("%s -> %s", cf.Host, strings.Join(cf.IPs, ", ")))
				}
				feedback.Alert(ctx, "检测到域名 IP 冲突，应用前请确认优先级", feedback.AlertProps{
					Type:        feedback.Warning,
					Variant:     feedback.Soft,
					Description: strings.Join(lines, "；"),
				})
			}

			layout.ScrollArea(ctx, layout.ScrollAreaProps{Direction: layout.Vertical}, func() {
				ui.Column(ctx).Padding(8, 10).FillWidth().Children(func() {
					ui.Text(ctx, snap.previewDetail).
						Font("monospace").
						FontSize(11.5).
						TextColor(tk.Text)
				})
			}).Height(168).FillWidth().Radius(tk.BorderRadius).Background(tk.BgContainer).Border(1, tk.BorderSecondary)
		})
}

func (c *controller) renderFooter(ctx *ui.Context, tk *theme.Tokens, snap renderSnapshot) {
	hostsPath := snap.status.HostsPath
	if hostsPath == "" {
		hostsPath = "系统 Hosts"
	}
	backupText := "尚无本次运行备份"
	if snap.status.LastBackupAt != "" {
		backupText = "最近备份：" + snap.status.LastBackupAt
	}

	ui.Row(ctx).
		Padding(8, 20).
		Gap(12).
		AlignItems(ui.Center).
		Background(tk.BgContainer).
		Shrink(0).
		Children(func() {
			ui.Text(ctx, mygoui.SingleLineText(hostsPath)).
				Font("monospace").
				FontSize(11.5).
				TextColor(tk.TextSecondary).
				Grow(1).
				MinWidth(0).
				SingleLine()

			backupColor := display.TagGray
			if snap.status.CanRollback {
				backupColor = display.TagSuccess
			}
			display.Tag(ctx, backupText, display.TagProps{
				Variant: display.TagFilled,
				Color:   backupColor,
				Size:    theme.Small,
			}).Shrink(0)

			if snap.status.VirtualizedExists {
				display.Tag(ctx, "检测到虚拟化 Hosts", display.TagProps{
					Variant: display.TagFilled,
					Color:   display.TagWarning,
					Size:    theme.Small,
				}).Shrink(0)
			}

			ui.Text(ctx, "写入前自动备份 · 二次确认管理员权限生效").
				FontSize(11).
				TextColor(tk.TextTertiary).
				Shrink(0).
				SingleLine()
		})
}

func filterProfiles(profiles []hostsservice.Profile, query string) []hostsservice.Profile {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return profiles
	}
	out := make([]hostsservice.Profile, 0, len(profiles))
	for _, p := range profiles {
		if strings.Contains(strings.ToLower(p.Title), q) ||
			strings.Contains(strings.ToLower(p.URL), q) ||
			strings.Contains(strings.ToLower(p.Content), q) {
			out = append(out, p)
		}
	}
	return out
}

func profileRowSubtitle(p hostsservice.Profile) string {
	if p.System {
		return "系统当前 Hosts"
	}
	if strings.TrimSpace(p.URL) != "" {
		return strings.TrimSpace(p.URL)
	}
	return fmt.Sprintf("%d 行规则", countNonEmptyLines(p.Content))
}

func formatProfileMeta(p hostsservice.Profile) string {
	kind := "本地配置"
	if p.System {
		kind = "系统 Hosts（只读）"
	} else if p.Type == "remote" || strings.TrimSpace(p.URL) != "" {
		kind = "远程配置"
	}
	lines := countNonEmptyLines(p.Content)
	size := mygoui.FormatBytes(int64(len(p.Content)))
	updated := mygoui.FormatTimestamp(p.UpdatedAt)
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
