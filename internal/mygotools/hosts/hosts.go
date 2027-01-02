package hostsui

import (
	"fmt"
	"strings"
	"sync"
	"time"

	hostsservice "fancun/internal/hosts"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const armedTimeout = 5 * time.Second

// Deps supplies backend services and clipboard hooks for the Hosts center window.
type Deps struct {
	Hosts    *hostsservice.Service
	CopyText func(string) bool
}

// NewView constructs the retained mygo 1.0 UI view for the Hosts Manager window.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	ctrl := newController(deps)
	return ui.View(ctrl.render), ctrl.bindWindow, ctrl.reload, ctrl.cleanup
}

type diagSummary struct {
	Errors   int
	Warnings int
	Summary  string
}

type controller struct {
	deps   Deps
	toasts mygoui.ToastQueue

	mu     sync.Mutex
	win    *mygo.Window
	ctx    *ui.Context
	closed bool

	deleteTimer        *time.Timer
	applyTimer         *time.Timer
	rollbackTimer      *time.Timer
	backupRollbackTm   *time.Timer
	edSyncing          bool
	lastPreviewDetail  string
	lastPreviewSummary string

	// Reactive signals (mutated only on UI thread or before mount)
	statusSig              *ui.Signal[hostsservice.Status]
	profilesSig            *ui.Signal[[]hostsservice.Profile]
	backupsSig             *ui.Signal[[]hostsservice.Backup]
	selectedIDSig          *ui.Signal[string]
	searchSig              *ui.Signal[string]
	sidebarWidthSig        *ui.Signal[float32]
	draftTitleSig          *ui.Signal[string]
	draftURLSig            *ui.Signal[string]
	draftContentSig        *ui.Signal[string]
	draftEnabledSig        *ui.Signal[bool]
	dirtySig               *ui.Signal[bool]
	diagSig                *ui.Signal[diagSummary]
	busySig                *ui.Signal[bool]
	busyOpSig              *ui.Signal[string]
	deleteArmedIDSig       *ui.Signal[string]
	applyArmedSig          *ui.Signal[bool]
	rollbackArmedSig       *ui.Signal[bool]
	showPreviewSig         *ui.Signal[bool]
	previewSig             *ui.Signal[*hostsservice.ApplyPreview]
	diffLayoutSig          *ui.Signal[editor.DiffLayout]
	diffExpandedSig        *ui.Signal[bool]
	showBackupsSig         *ui.Signal[bool]
	selectedBackupIDSig    *ui.Signal[int64]
	backupRollbackArmedSig *ui.Signal[int64]
	unsavedDialogOpenSig   *ui.Signal[bool]
	pendingSelectIDSig     *ui.Signal[string]

	// Code editor & native diff viewers
	edBuf          *editor.Buffer
	edState        *editor.State
	previewOldBuf  *editor.Buffer
	previewNewBuf  *editor.Buffer
	previewDiff    *editor.DiffState
	backupOldBuf   *editor.Buffer
	backupNewBuf   *editor.Buffer
	backupDiff     *editor.DiffState
	edOffEdit      func()
}

func newController(deps Deps) *controller {
	edBuf := editor.NewBuffer("")
	edBuf.SetLanguage(hostsLanguage())
	edState := &editor.State{
		Buffer:          edBuf,
		Font:            editor.Font{Family: mygoui.MonoFont, Size: 12.5},
		LineHeight:      1.55,
		LineNumbers:     editor.LineNumbersOn,
		GutterDigits:    3,
		NoFolding:       true,
		NoIndentGuides:  true,
		NoStickyScroll:  true,
		NoScrollPastEnd: true,
		Placeholder:     "127.0.0.1 example.local",
		Label:           "Hosts 内容编辑器",
	}

	previewOldBuf := editor.NewBuffer("")
	previewOldBuf.SetLanguage(hostsLanguage())
	previewNewBuf := editor.NewBuffer("")
	previewNewBuf.SetLanguage(hostsLanguage())
	previewDiff := &editor.DiffState{
		Old:          previewOldBuf,
		New:          previewNewBuf,
		Layout:       editor.DiffSplit,
		Inline:       editor.DiffInlineWordAlt,
		ContextLines: 3,
		Font:         editor.Font{Family: mygoui.MonoFont, Size: 12},
		LineHeight:   1.5,
	}

	backupOldBuf := editor.NewBuffer("")
	backupOldBuf.SetLanguage(hostsLanguage())
	backupNewBuf := editor.NewBuffer("")
	backupNewBuf.SetLanguage(hostsLanguage())
	backupDiff := &editor.DiffState{
		Old:          backupOldBuf,
		New:          backupNewBuf,
		Layout:       editor.DiffSplit,
		Inline:       editor.DiffInlineWordAlt,
		ContextLines: 3,
		Font:         editor.Font{Family: mygoui.MonoFont, Size: 12},
		LineHeight:   1.5,
	}

	c := &controller{
		deps:                   deps,
		statusSig:              ui.NewSignalFunc(hostsservice.Status{}, nil),
		profilesSig:            ui.NewSignalFunc([]hostsservice.Profile(nil), nil),
		backupsSig:             ui.NewSignalFunc([]hostsservice.Backup(nil), nil),
		selectedIDSig:          ui.NewSignal(""),
		searchSig:              ui.NewSignal(""),
		sidebarWidthSig:        ui.NewSignal[float32](284),
		draftTitleSig:          ui.NewSignal(""),
		draftURLSig:            ui.NewSignal(""),
		draftContentSig:        ui.NewSignal(""),
		draftEnabledSig:        ui.NewSignal(false),
		dirtySig:               ui.NewSignal(false),
		diagSig:                ui.NewSignal(diagSummary{Summary: "语法正常"}),
		busySig:                ui.NewSignal(false),
		busyOpSig:              ui.NewSignal(""),
		deleteArmedIDSig:       ui.NewSignal(""),
		applyArmedSig:          ui.NewSignal(false),
		rollbackArmedSig:       ui.NewSignal(false),
		showPreviewSig:         ui.NewSignal(false),
		previewSig:             ui.NewSignalFunc[*hostsservice.ApplyPreview](nil, nil),
		diffLayoutSig:          ui.NewSignal(editor.DiffSplit),
		diffExpandedSig:        ui.NewSignal(false),
		showBackupsSig:         ui.NewSignal(false),
		selectedBackupIDSig:    ui.NewSignal[int64](0),
		backupRollbackArmedSig: ui.NewSignal[int64](0),
		unsavedDialogOpenSig:   ui.NewSignal(false),
		pendingSelectIDSig:     ui.NewSignal(""),
		edBuf:                  edBuf,
		edState:                edState,
		previewOldBuf:          previewOldBuf,
		previewNewBuf:          previewNewBuf,
		previewDiff:            previewDiff,
		backupOldBuf:           backupOldBuf,
		backupNewBuf:           backupNewBuf,
		backupDiff:             backupDiff,
	}

	c.edOffEdit = edBuf.OnEdit(func(_, next editor.Snapshot, _ []editor.Change) {
		c.mu.Lock()
		syncing := c.edSyncing
		c.mu.Unlock()
		if syncing {
			return
		}
		text := next.String()
		c.postUI(func() {
			if c.draftContentSig.Peek() == text {
				return
			}
			c.draftContentSig.Set(text)
			c.onDraftChangedUI()
		})
	})

	c.reloadSync()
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
	c.ctx = nil
	offEdit := c.edOffEdit
	c.edOffEdit = nil
	for _, t := range []*time.Timer{c.deleteTimer, c.applyTimer, c.rollbackTimer, c.backupRollbackTm} {
		if t != nil {
			t.Stop()
		}
	}
	c.deleteTimer = nil
	c.applyTimer = nil
	c.rollbackTimer = nil
	c.backupRollbackTm = nil
	c.mu.Unlock()
	if offEdit != nil {
		offEdit()
	}
}

func (c *controller) window() *mygo.Window {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	return c.win
}

func (c *controller) postUI(fn func()) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	ctx := c.ctx
	c.mu.Unlock()
	if ctx != nil {
		ctx.Post(fn)
		return
	}
	fn()
}

func (c *controller) notifyInfo(msg string)    { c.toasts.Info(c.window(), msg) }
func (c *controller) notifySuccess(msg string) { c.toasts.Success(c.window(), msg) }
func (c *controller) notifyWarning(msg string) { c.toasts.Warning(c.window(), msg) }
func (c *controller) notifyError(msg string)   { c.toasts.Error(c.window(), msg) }

func (c *controller) reload() {
	c.postUI(func() {
		c.reloadSync()
	})
}

func (c *controller) reloadSync() {
	c.clearArmedFlagsUI()
	if c.deps.Hosts == nil {
		c.statusSig.Set(hostsservice.Status{})
		c.profilesSig.Set(nil)
		c.backupsSig.Set(nil)
		c.selectedIDSig.Set("")
		c.syncDraftToProfileUI(hostsservice.Profile{}, false)
		return
	}
	status := c.deps.Hosts.Status()
	backups := c.deps.Hosts.ListBackups()
	c.applyStatusUI(status, "", backups)
}

func (c *controller) applyStatusUI(status hostsservice.Status, preferredID string, backups []hostsservice.Backup) {
	profiles := append([]hostsservice.Profile(nil), status.Profiles...)
	targetID := strings.TrimSpace(preferredID)
	if targetID == "" {
		targetID = c.selectedIDSig.Peek()
	}
	var chosen hostsservice.Profile
	found := false
	for _, p := range profiles {
		if p.ID == targetID {
			chosen = p
			found = true
			break
		}
	}
	if !found && len(profiles) > 0 {
		chosen = profiles[0]
		found = true
	}

	c.statusSig.Set(status)
	c.profilesSig.Set(profiles)
	c.backupsSig.Set(backups)
	if found {
		c.selectedIDSig.Set(chosen.ID)
	} else {
		c.selectedIDSig.Set("")
	}
	c.syncDraftToProfileUI(chosen, found)
	if c.showBackupsSig.Peek() {
		c.syncSelectedBackupDiffUI()
	}
}

func (c *controller) syncDraftToProfileUI(p hostsservice.Profile, ok bool) {
	if !ok {
		c.draftTitleSig.Set("")
		c.draftURLSig.Set("")
		c.draftContentSig.Set("")
		c.draftEnabledSig.Set(false)
		c.resetEditorBufferUI("", true)
		c.dirtySig.Set(false)
		c.updateDiagnosticsUI()
		return
	}
	c.draftTitleSig.Set(p.Title)
	c.draftURLSig.Set(p.URL)
	c.draftContentSig.Set(p.Content)
	c.draftEnabledSig.Set(p.Enabled)
	c.resetEditorBufferUI(p.Content, p.System || c.busySig.Peek())
	c.dirtySig.Set(false)
	c.updateDiagnosticsUI()
}

func (c *controller) resetEditorBufferUI(content string, readOnly bool) {
	c.mu.Lock()
	c.edSyncing = true
	c.mu.Unlock()
	c.edBuf.Reset(content)
	c.edBuf.MarkSaved()
	c.mu.Lock()
	c.edSyncing = false
	c.mu.Unlock()

	c.edState.ReadOnly = readOnly
	c.edState.Refresh()
}

func (c *controller) selectedProfileUI() (hostsservice.Profile, bool) {
	id := c.selectedIDSig.Peek()
	for _, p := range c.profilesSig.Peek() {
		if p.ID == id {
			return p, true
		}
	}
	return hostsservice.Profile{}, false
}

func (c *controller) currentSelectedID() string {
	return c.selectedIDSig.Peek()
}

func (c *controller) currentDraft() (hostsservice.Profile, bool) {
	sel, ok := c.selectedProfileUI()
	if !ok {
		return hostsservice.Profile{}, false
	}
	draft := sel
	if !draft.System {
		draft.Title = strings.TrimSpace(c.draftTitleSig.Peek())
		draft.URL = strings.TrimSpace(c.draftURLSig.Peek())
		draft.Content = c.draftContentSig.Peek()
		draft.Enabled = c.draftEnabledSig.Peek()
		if draft.URL != "" {
			draft.Type = "remote"
		} else {
			draft.Type = "local"
		}
	}
	return draft, true
}

func (c *controller) isDraftModified() bool {
	sel, ok := c.selectedProfileUI()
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

func (c *controller) onDraftChangedUI() {
	c.dirtySig.Set(c.isDraftModified())
	c.disarmApplyUI()
	c.disarmRollbackUI()
	c.updateDiagnosticsUI()
}

func (c *controller) setDraftTitle(v string) {
	if c.draftTitleSig.Peek() == v {
		return
	}
	c.draftTitleSig.Set(v)
	c.onDraftChangedUI()
}

func (c *controller) setDraftURL(v string) {
	if c.draftURLSig.Peek() == v {
		return
	}
	c.draftURLSig.Set(v)
	c.onDraftChangedUI()
}

func (c *controller) setDraftContent(v string) {
	if c.draftContentSig.Peek() == v {
		return
	}
	c.draftContentSig.Set(v)
	sel, _ := c.selectedProfileUI()
	c.resetEditorBufferUI(v, sel.System || c.busySig.Peek())
	c.onDraftChangedUI()
}

func (c *controller) updateDiagnosticsUI() {
	sel, ok := c.selectedProfileUI()
	if !ok {
		c.edState.SetDiagnostics(c.edBuf.Version(), nil)
		c.diagSig.Set(diagSummary{Summary: "无内容"})
		return
	}
	content := c.draftContentSig.Peek()
	var peers []hostsservice.Profile
	if !sel.System {
		for _, p := range c.profilesSig.Peek() {
			if p.ID == sel.ID {
				continue
			}
			if p.System {
				// Only compare against non-managed base lines of system hosts so active profile isn't compared against itself.
				base := stripSystemManagedForPeers(p.Content)
				if strings.TrimSpace(base) != "" {
					peers = append(peers, hostsservice.Profile{ID: p.ID, Title: p.Title, Content: base})
				}
				continue
			}
			if p.Enabled {
				peers = append(peers, p)
			}
		}
	}
	rawDiags := hostsservice.DiagnoseProfile(content, peers)
	edDiags := make([]editor.Diagnostic, 0, len(rawDiags))
	errCount := 0
	warnCount := 0
	lineCount := c.edBuf.LineCount()
	for _, d := range rawDiags {
		if d.Line < 0 || d.Line >= lineCount {
			continue
		}
		sev := editor.SeverityWarning
		if d.Severity == hostsservice.DiagnosticError {
			sev = editor.SeverityError
			errCount++
		} else {
			warnCount++
		}
		startOff := c.edBuf.Offset(editor.Pos{Line: d.Line, Col: d.StartCol})
		endOff := c.edBuf.Offset(editor.Pos{Line: d.Line, Col: d.EndCol})
		if endOff <= startOff {
			endOff = startOff + 1
		}
		edDiags = append(edDiags, editor.Diagnostic{
			Start:    startOff,
			End:      endOff,
			Severity: sev,
			Message:  d.Message,
			Source:   "hosts",
		})
	}
	c.edState.SetDiagnostics(c.edBuf.Version(), edDiags)
	summary := "语法正常"
	switch {
	case errCount > 0 && warnCount > 0:
		summary = fmt.Sprintf("%d 处语法错误 · %d 处告警", errCount, warnCount)
	case errCount > 0:
		summary = fmt.Sprintf("%d 处语法错误", errCount)
	case warnCount > 0:
		summary = fmt.Sprintf("%d 处冲突/告警", warnCount)
	}
	c.diagSig.Set(diagSummary{Errors: errCount, Warnings: warnCount, Summary: summary})
}

func stripSystemManagedForPeers(content string) string {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n"), "\n")
	var out []string
	inManaged := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == markerFancunStart || trimmed == markerLegacyStart {
			inManaged = true
			continue
		}
		if trimmed == markerFancunEnd || trimmed == markerLegacyEnd {
			inManaged = false
			continue
		}
		if !inManaged {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// requestSelectProfile warns before discarding unsaved edits when switching profiles.
func (c *controller) requestSelectProfile(id string) {
	if id == "" || id == c.selectedIDSig.Peek() {
		return
	}
	if c.isDraftModified() {
		c.pendingSelectIDSig.Set(id)
		c.unsavedDialogOpenSig.Set(true)
		return
	}
	c.selectProfile(id)
}

func (c *controller) selectProfile(id string) {
	if id == "" || id == c.selectedIDSig.Peek() {
		return
	}
	var chosen hostsservice.Profile
	found := false
	for _, p := range c.profilesSig.Peek() {
		if p.ID == id {
			chosen = p
			found = true
			break
		}
	}
	if !found {
		return
	}
	c.selectedIDSig.Set(chosen.ID)
	c.syncDraftToProfileUI(chosen, true)
	c.clearArmedFlagsUI()
}

func (c *controller) handleEnabledToggled(next bool) {
	sel, ok := c.selectedProfileUI()
	if !ok || sel.System || c.busySig.Peek() || c.deps.Hosts == nil {
		return
	}
	c.toggleProfileEnabled(sel.ID, next)
}

func (c *controller) toggleProfileEnabled(id string, next bool) {
	if c.deps.Hosts == nil || id == "" || c.busySig.Peek() {
		return
	}
	var target hostsservice.Profile
	found := false
	for _, p := range c.profilesSig.Peek() {
		if p.ID == id {
			target = p
			found = true
			break
		}
	}
	if !found || target.System || target.Enabled == next {
		return
	}

	c.disarmApplyUI()
	c.disarmRollbackUI()

	isSelected := c.selectedIDSig.Peek() == id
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

	backups := c.deps.Hosts.ListBackups()
	if status.LastSaveError != "" {
		c.notifyError("切换状态失败: " + status.LastSaveError)
		c.applyStatusUI(status, c.selectedIDSig.Peek(), backups)
		return
	}
	c.applyStatusUI(status, c.selectedIDSig.Peek(), backups)
	if next {
		c.notifySuccess("已启用配置：" + label)
	} else {
		c.notifyInfo("已停用配置：" + label)
	}
}

func (c *controller) createProfile() {
	if c.deps.Hosts == nil || c.busySig.Peek() {
		return
	}
	c.clearArmedFlagsUI()

	before := make(map[string]bool)
	for _, p := range c.profilesSig.Peek() {
		before[p.ID] = true
	}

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
	c.applyStatusUI(status, createdID, c.deps.Hosts.ListBackups())
	c.notifySuccess("已新建 Hosts 配置")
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
	c.applyStatusUI(status, draft.ID, c.deps.Hosts.ListBackups())
	c.notifySuccess("已保存配置：" + draft.Title)
	return true
}

func (c *controller) deleteSelected() {
	if c.deps.Hosts == nil || c.busySig.Peek() {
		return
	}
	sel, ok := c.selectedProfileUI()
	if !ok || sel.System {
		return
	}
	c.disarmApplyUI()
	c.disarmRollbackUI()

	if c.deleteArmedIDSig.Peek() != sel.ID {
		c.armDeleteUI(sel.ID)
		c.notifyWarning("再次点击“确认删除”以移除配置：" + sel.Title)
		return
	}
	c.disarmDeleteUI()

	status := c.deps.Hosts.Remove(sel.ID)
	if status.LastSaveError != "" {
		c.notifyError("删除失败: " + status.LastSaveError)
		return
	}
	c.applyStatusUI(status, "", c.deps.Hosts.ListBackups())
	c.notifySuccess("已删除配置：" + sel.Title)
}

func (c *controller) fetchRemoteAsync() {
	if c.deps.Hosts == nil || c.busySig.Peek() {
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

	c.setBusyUI(true, "fetch")
	go func(id string) {
		status := c.deps.Hosts.FetchRemote(id)
		backups := c.deps.Hosts.ListBackups()
		c.postUI(func() {
			c.setBusyUI(false, "fetch")
			c.applyStatusUI(status, id, backups)
			if status.LastRemoteError != "" {
				c.notifyError("拉取远程失败: " + status.LastRemoteError)
				return
			}
			c.notifySuccess("已拉取远程 Hosts 内容")
		})
	}(draft.ID)
}

func (c *controller) previewApply() bool {
	if c.deps.Hosts == nil {
		return false
	}
	c.disarmRollbackUI()
	if c.isDraftModified() {
		if !c.saveDraft() {
			return false
		}
	}
	preview := c.deps.Hosts.PreviewApply()
	c.showPreviewResultUI(preview)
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
	if c.deps.Hosts == nil || c.busySig.Peek() {
		return
	}
	c.disarmRollbackUI()
	if c.isDraftModified() {
		if !c.saveDraft() {
			return
		}
	}
	if !c.applyArmedSig.Peek() {
		preview := c.deps.Hosts.PreviewApply()
		c.showPreviewResultUI(preview)
		c.armApplyUI()
		c.notifyWarning("请检查生效预览，再次点击“确认写入系统 Hosts”以写入")
		return
	}

	c.disarmApplyUI()
	c.setBusyUI(true, "apply")
	selectedID := c.selectedIDSig.Peek()
	go func() {
		res := c.deps.Hosts.ApplyEnabledProfiles(true)
		status := c.deps.Hosts.Status()
		backups := c.deps.Hosts.ListBackups()
		c.postUI(func() {
			c.finishApplyUI(res, status, backups, selectedID)
		})
	}()
}

func (c *controller) applyConfirmedSync() {
	c.setBusyUI(true, "apply")
	selectedID := c.selectedIDSig.Peek()
	res := c.deps.Hosts.ApplyEnabledProfiles(true)
	status := c.deps.Hosts.Status()
	backups := c.deps.Hosts.ListBackups()
	c.finishApplyUI(res, status, backups, selectedID)
}

func (c *controller) finishApplyUI(res hostsservice.ApplyResult, status hostsservice.Status, backups []hostsservice.Backup, selectedID string) {
	c.setBusyUI(false, "apply")
	c.showPreviewResultUI(res.Preview)
	c.applyStatusUI(status, selectedID, backups)
	if res.OK {
		c.notifySuccess(res.Message)
	} else {
		msg := res.LastApplyError
		if msg == "" {
			msg = res.Message
		}
		c.notifyError("写入失败: " + msg)
	}
}

func (c *controller) rollbackHosts() {
	if c.deps.Hosts == nil || c.busySig.Peek() || !c.statusSig.Peek().CanRollback {
		return
	}
	c.disarmApplyUI()
	if !c.rollbackArmedSig.Peek() {
		c.armRollbackUI()
		c.notifyWarning("再次点击“确认回滚备份”以恢复上次备份的系统 Hosts")
		return
	}

	c.disarmRollbackUI()
	c.setBusyUI(true, "rollback")
	selectedID := c.selectedIDSig.Peek()
	go func() {
		res := c.deps.Hosts.RollbackHosts()
		status := c.deps.Hosts.Status()
		backups := c.deps.Hosts.ListBackups()
		c.postUI(func() {
			c.finishRollbackUI(res, status, backups, selectedID)
		})
	}()
}

func (c *controller) rollbackConfirmedSync() {
	c.setBusyUI(true, "rollback")
	selectedID := c.selectedIDSig.Peek()
	res := c.deps.Hosts.RollbackHosts()
	status := c.deps.Hosts.Status()
	backups := c.deps.Hosts.ListBackups()
	c.finishRollbackUI(res, status, backups, selectedID)
}

func (c *controller) finishRollbackUI(res hostsservice.ApplyResult, status hostsservice.Status, backups []hostsservice.Backup, selectedID string) {
	c.setBusyUI(false, "rollback")
	c.showPreviewResultUI(res.Preview)
	c.applyStatusUI(status, selectedID, backups)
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

func (c *controller) openBackupHistory() {
	if c.deps.Hosts == nil {
		return
	}
	backups := c.deps.Hosts.ListBackups()
	c.backupsSig.Set(backups)
	c.disarmBackupRollbackUI()
	if len(backups) > 0 {
		curID := c.selectedBackupIDSig.Peek()
		valid := false
		for _, b := range backups {
			if b.ID == curID {
				valid = true
				break
			}
		}
		if !valid {
			c.selectedBackupIDSig.Set(backups[0].ID)
		}
	} else {
		c.selectedBackupIDSig.Set(0)
	}
	c.syncSelectedBackupDiffUI()
	c.showBackupsSig.Set(true)
}

func (c *controller) selectBackupUI(id int64) {
	c.selectedBackupIDSig.Set(id)
	c.disarmBackupRollbackUI()
	c.syncSelectedBackupDiffUI()
}

func (c *controller) selectedBackupUI() (hostsservice.Backup, bool) {
	id := c.selectedBackupIDSig.Peek()
	for _, b := range c.backupsSig.Peek() {
		if b.ID == id {
			return b, true
		}
	}
	return hostsservice.Backup{}, false
}

func (c *controller) syncSelectedBackupDiffUI() {
	current := ""
	for _, p := range c.profilesSig.Peek() {
		if p.System {
			current = p.Content
			break
		}
	}
	b, ok := c.selectedBackupUI()
	c.backupOldBuf.Reset(current)
	if ok {
		c.backupNewBuf.Reset(b.Content)
	} else {
		c.backupNewBuf.Reset(current)
	}
	c.backupDiff.Layout = c.diffLayoutSig.Peek()
	c.backupDiff.Refresh()
}

func (c *controller) rollbackToSelectedBackup() {
	if c.deps.Hosts == nil || c.busySig.Peek() {
		return
	}
	b, ok := c.selectedBackupUI()
	if !ok {
		return
	}
	if c.backupRollbackArmedSig.Peek() != b.ID {
		c.armBackupRollbackUI(b.ID)
		c.notifyWarning("再次点击“确认恢复此备份”以恢复 " + b.CreatedAtText)
		return
	}
	c.disarmBackupRollbackUI()
	c.setBusyUI(true, "rollback")
	selectedID := c.selectedIDSig.Peek()
	backupID := b.ID
	go func() {
		res := c.deps.Hosts.RollbackToBackup(backupID)
		status := c.deps.Hosts.Status()
		backups := c.deps.Hosts.ListBackups()
		c.postUI(func() {
			c.showBackupsSig.Set(false)
			c.finishRollbackUI(res, status, backups, selectedID)
		})
	}()
}

func (c *controller) rollbackToBackupSync(id int64) {
	c.setBusyUI(true, "rollback")
	selectedID := c.selectedIDSig.Peek()
	res := c.deps.Hosts.RollbackToBackup(id)
	status := c.deps.Hosts.Status()
	backups := c.deps.Hosts.ListBackups()
	c.showBackupsSig.Set(false)
	c.finishRollbackUI(res, status, backups, selectedID)
}

func (c *controller) setDiffLayoutUI(layout editor.DiffLayout) {
	c.diffLayoutSig.Set(layout)
	c.previewDiff.Layout = layout
	c.previewDiff.Refresh()
	c.backupDiff.Layout = layout
	c.backupDiff.Refresh()
}

func (c *controller) toggleDiffExpandedUI() {
	next := !c.diffExpandedSig.Peek()
	c.diffExpandedSig.Set(next)
	if next {
		c.previewDiff.ExpandAll()
		c.backupDiff.ExpandAll()
	} else {
		c.previewDiff.CollapseAll()
		c.backupDiff.CollapseAll()
	}
}

func (c *controller) showPreviewResultUI(preview hostsservice.ApplyPreview) {
	p := preview
	c.mu.Lock()
	c.lastPreviewSummary = formatPreviewSummary(preview)
	c.lastPreviewDetail = formatPreviewDetail(preview)
	c.mu.Unlock()

	c.previewOldBuf.Reset(preview.CurrentContent)
	c.previewNewBuf.Reset(preview.FinalContent)
	c.previewDiff.Layout = c.diffLayoutSig.Peek()
	c.previewDiff.Refresh()
	c.previewSig.Set(&p)
	c.showPreviewSig.Set(true)
}

func (c *controller) hidePreviewUI() {
	c.showPreviewSig.Set(false)
}

func (c *controller) copyPreview() {
	if c.deps.CopyText == nil {
		return
	}
	c.mu.Lock()
	detail := strings.TrimSpace(c.lastPreviewDetail)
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

func (c *controller) setBusyUI(busy bool, op string) {
	c.busySig.Set(busy)
	if busy {
		c.busyOpSig.Set(op)
	} else if c.busyOpSig.Peek() == op {
		c.busyOpSig.Set("")
	}
	sel, ok := c.selectedProfileUI()
	c.edState.ReadOnly = !ok || sel.System || busy
	c.edState.Refresh()
}

func (c *controller) armDeleteUI(id string) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.deleteTimer != nil {
		c.deleteTimer.Stop()
	}
	c.deleteTimer = time.AfterFunc(armedTimeout, func() {
		c.postUI(c.disarmDeleteUI)
	})
	c.mu.Unlock()
	c.deleteArmedIDSig.Set(id)
}

func (c *controller) disarmDeleteUI() {
	c.mu.Lock()
	if c.deleteTimer != nil {
		c.deleteTimer.Stop()
		c.deleteTimer = nil
	}
	c.mu.Unlock()
	c.deleteArmedIDSig.Set("")
}

func (c *controller) armApplyUI() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.applyTimer != nil {
		c.applyTimer.Stop()
	}
	c.applyTimer = time.AfterFunc(armedTimeout, func() {
		c.postUI(c.disarmApplyUI)
	})
	c.mu.Unlock()
	c.applyArmedSig.Set(true)
}

func (c *controller) disarmApplyUI() {
	c.mu.Lock()
	if c.applyTimer != nil {
		c.applyTimer.Stop()
		c.applyTimer = nil
	}
	c.mu.Unlock()
	c.applyArmedSig.Set(false)
}

func (c *controller) armRollbackUI() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.rollbackTimer != nil {
		c.rollbackTimer.Stop()
	}
	c.rollbackTimer = time.AfterFunc(armedTimeout, func() {
		c.postUI(c.disarmRollbackUI)
	})
	c.mu.Unlock()
	c.rollbackArmedSig.Set(true)
}

func (c *controller) disarmRollbackUI() {
	c.mu.Lock()
	if c.rollbackTimer != nil {
		c.rollbackTimer.Stop()
		c.rollbackTimer = nil
	}
	c.mu.Unlock()
	c.rollbackArmedSig.Set(false)
}

func (c *controller) armBackupRollbackUI(id int64) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.backupRollbackTm != nil {
		c.backupRollbackTm.Stop()
	}
	c.backupRollbackTm = time.AfterFunc(armedTimeout, func() {
		c.postUI(c.disarmBackupRollbackUI)
	})
	c.mu.Unlock()
	c.backupRollbackArmedSig.Set(id)
}

func (c *controller) disarmBackupRollbackUI() {
	c.mu.Lock()
	if c.backupRollbackTm != nil {
		c.backupRollbackTm.Stop()
		c.backupRollbackTm = nil
	}
	c.mu.Unlock()
	c.backupRollbackArmedSig.Set(0)
}

func (c *controller) clearArmedFlagsUI() {
	c.disarmDeleteUI()
	c.disarmApplyUI()
	c.disarmRollbackUI()
	c.disarmBackupRollbackUI()
}

func (c *controller) render() {
	mygoui.ApplyPreset(mygoui.PresetSlate)
	c.toasts.Bind()
	ui.ToastViewport(func(v ui.Element) {
		v.Style(s.AlignSelf(s.End), s.MarginTop(s.AutoMargin), s.MarginRight(16), s.MarginBottom(16))
	})

	ctx := ui.Current()
	c.mu.Lock()
	c.ctx = ctx
	c.mu.Unlock()
	ui.OnCleanup(func() {
		c.mu.Lock()
		if c.ctx == ctx {
			c.ctx = nil
		}
		c.mu.Unlock()
	})

	subtitleMemo := ui.NewMemo(func() string {
		st := c.statusSig.Get()
		prev := c.previewSig.Get()
		conflicts := 0
		if prev != nil {
			conflicts = len(prev.Conflicts)
		}
		if conflicts > 0 {
			return fmt.Sprintf("%d 个方案启用 · %d 处冲突", st.EnabledCount, conflicts)
		}
		return fmt.Sprintf("%d 个方案启用 · 无冲突", st.EnabledCount)
	})

	busyLabelMemo := ui.NewMemo(func() string {
		switch c.busyOpSig.Get() {
		case "fetch":
			return "拉取远程 Hosts 中..."
		case "apply":
			return "管理员提权写入 & 刷新 DNS..."
		case "rollback":
			return "回滚备份 & 刷新 DNS..."
		default:
			return "处理中..."
		}
	})

	applyLabelMemo := ui.NewMemo(func() string {
		if c.busySig.Get() && c.busyOpSig.Get() == "apply" {
			return "写入中..."
		}
		if c.applyArmedSig.Get() {
			return "确认写入系统 Hosts"
		}
		return "应用到系统 Hosts"
	})

	rollbackLabelMemo := ui.NewMemo(func() string {
		if c.busySig.Get() && c.busyOpSig.Get() == "rollback" {
			return "回滚中..."
		}
		if c.rollbackArmedSig.Get() {
			return "确认回滚备份"
		}
		return "回滚备份"
	})

	rollbackDisabledMemo := ui.NewMemo(func() bool {
		return c.busySig.Get() || !c.statusSig.Get().CanRollback
	})

	backupBtnLabelMemo := ui.NewMemo(func() string {
		n := len(c.backupsSig.Get())
		if n > 0 {
			return fmt.Sprintf("备份历史 (%d)", n)
		}
		return "备份历史"
	})

	unsavedMsgMemo := ui.NewMemo(func() string {
		title := strings.TrimSpace(c.draftTitleSig.Get())
		if title == "" {
			title = "当前配置"
		}
		return fmt.Sprintf("配置「%s」存在未保存的更改，切换前是否保存？", title)
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Background),
	).Children(func() {
		// Top Page Header
		ui.Row().Style(
			s.Padding(12, 18),
			s.Gap(12),
			s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.NoShrink(true),
		).Children(func() {
			ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text("Hosts 管理中心").Style(
					s.FontSize(16),
					s.FontWeight(s.Bold),
					s.TextColor(s.Palette.Text),
					s.NoWrap(true),
				)
				ui.Text(subtitleMemo).Style(
					s.FontSize(12),
					s.TextColor(s.Palette.TextMuted),
					s.NoWrap(true),
					s.Ellipsis("…"),
				)
			})

			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Show(c.busySig, func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Padding(3, 8), s.Radius(6), s.Background(s.Palette.Accent.Alpha(0.10))).Children(func() {
						mygoui.Spinner(13, s.Palette.Accent)
						ui.Text(busyLabelMemo).Style(s.FontSize(11.5), s.TextColor(s.Palette.Accent), s.NoWrap(true))
					})
				})

				reactiveButton(ui.NewMemo(func() string { return "预览差异" }), btnStyleDefault, c.busySig.Get, nil, s.Attr{}, func() {
					c.previewApply()
				})

				reactiveButton(backupBtnLabelMemo, btnStyleDefault, c.busySig.Get, nil, s.Attr{}, func() {
					c.openBackupHistory()
				})

				reactiveButton(rollbackLabelMemo, btnStyleDefault, rollbackDisabledMemo.Get, c.rollbackArmedSig.Get, btnStyleDangerArmed, func() {
					c.rollbackHosts()
				})

				reactiveButton(applyLabelMemo, btnStylePrimary, c.busySig.Get, c.applyArmedSig.Get, btnStyleWarningArmed, func() {
					c.applyHosts()
				})

				reactiveButton(ui.NewMemo(func() string { return "刷新" }), btnStyleDefault, c.busySig.Get, nil, s.Attr{}, func() {
					c.reloadSync()
					c.notifyInfo("已刷新 Hosts 配置")
				})
			})
		})

		mygoui.ShimmerBar(c.busySig, s.Palette.Accent)

		// Resizable Split Workspace (Sidebar + Main Editor/Diff)
		ui.Split(c.sidebarWidthSig, c.renderSidebar, c.renderEditorPane).
			Limits(ui.SplitLimits{FirstMin: 220, FirstMax: 440, SecondMin: 420}).
			Reset(284).
			Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))

		mygoui.DividerH()
		c.renderFooter()
	})

	// Unsaved Edits Switch Warning Dialog
	ui.AlertDialog(c.unsavedDialogOpenSig, "存在未保存的修改", unsavedMsgMemo,
		ui.AlertButton{
			Label: "取消",
			OnClick: func() {
				c.pendingSelectIDSig.Set("")
			},
		},
		ui.AlertButton{
			Label:       "放弃修改并切换",
			Destructive: true,
			OnClick: func() {
				target := c.pendingSelectIDSig.Peek()
				c.pendingSelectIDSig.Set("")
				c.selectProfile(target)
			},
		},
		ui.AlertButton{
			Label: "保存并切换",
			OnClick: func() {
				target := c.pendingSelectIDSig.Peek()
				c.pendingSelectIDSig.Set("")
				if c.saveDraft() {
					c.selectProfile(target)
				}
			},
		},
	)

	// Backup History Modal with Native DiffView
	c.renderBackupHistoryDialog()
}

func (c *controller) renderSidebar() {
	filteredMemo := ui.NewMemoFunc(func() []hostsservice.Profile {
		return filterProfiles(c.profilesSig.Get(), c.searchSig.Get())
	}, nil)

	hasFilteredMemo := ui.NewMemo(func() bool {
		return len(filteredMemo.Get()) > 0
	})

	countTextMemo := ui.NewMemo(func() string {
		profiles := c.profilesSig.Get()
		nonSystem := 0
		for _, p := range profiles {
			if !p.System {
				nonSystem++
			}
		}
		enabled := c.statusSig.Get().EnabledCount
		q := strings.TrimSpace(c.searchSig.Get())
		if q != "" {
			return fmt.Sprintf("匹配 %d · 已启用 %d / %d", len(filteredMemo.Get()), enabled, nonSystem)
		}
		return fmt.Sprintf("已启用 %d / %d", enabled, nonSystem)
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Background),
		s.Overflow(s.Clip),
	).Children(func() {
		// Sidebar Header
		ui.Row().Style(
			s.Padding(12, 12, 8, 12),
			s.Gap(8),
			s.Align(s.Center),
			s.NoShrink(true),
		).Children(func() {
			ui.Icon(lucide.Server()).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.Accent), s.NoShrink(true))
			ui.Text("Hosts 配置").Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.NoWrap(true))
			reactiveButton(ui.NewMemo(func() string { return "新建配置" }), btnStylePrimary, c.busySig.Get, nil, s.Attr{}, func() {
				c.createProfile()
			})
		})

		// Search Filter
		ui.Box().Style(s.Padding(0, 12, 10, 12), s.Width(s.Fill), s.NoShrink(true)).Children(func() {
			ui.SearchField(c.searchSig).
				Placeholder("搜索配置名称、URL 或规则...").
				Style(s.Width(s.Fill), s.FontSize(12))
		})

		mygoui.DividerH()

		// Scrollable Profile List
		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Padding(8), s.Gap(6), s.Width(s.Fill)).Children(func() {
				ui.Show(hasFilteredMemo, func() {
					ui.For(filteredMemo, func(p hostsservice.Profile) string { return p.ID }, func(initial hostsservice.Profile) {
						c.renderProfileRow(initial)
					})
				}, func() {
					mygoui.EmptyState(lucide.Server(), "无匹配配置", "尝试清空搜索词或新建一个 Hosts 配置", nil)
				})
			})
		})

		mygoui.DividerH()

		// Sidebar Footer Count
		ui.Row().Style(s.Padding(8, 12), s.Align(s.Center), s.Background(s.Palette.Surface), s.NoShrink(true)).Children(func() {
			ui.Text(countTextMemo).Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.MinWidth(0), s.NoWrap(true))
		})
	})
}

func (c *controller) renderProfileRow(initial hostsservice.Profile) {
	id := initial.ID
	isSystem := initial.System

	profileMemo := ui.NewMemoFunc(func() hostsservice.Profile {
		for _, p := range c.profilesSig.Get() {
			if p.ID == id {
				return p
			}
		}
		return initial
	}, nil)

	selectedMemo := ui.NewMemo(func() bool {
		return c.selectedIDSig.Get() == id
	})

	isDirtyRowMemo := ui.NewMemo(func() bool {
		return c.selectedIDSig.Get() == id && c.dirtySig.Get()
	})

	titleMemo := ui.NewMemo(func() string {
		return mygoui.SingleLineText(profileMemo.Get().Title)
	})

	subtitleMemo := ui.NewMemo(func() string {
		return mygoui.SingleLineText(profileRowSubtitle(profileMemo.Get()))
	})

	kindLabelMemo := ui.NewMemo(func() string {
		p := profileMemo.Get()
		if p.System {
			return "只读"
		}
		if p.Type == "remote" || strings.TrimSpace(p.URL) != "" {
			return "远程"
		}
		return "本地"
	})

	isRemoteMemo := ui.NewMemo(func() bool {
		p := profileMemo.Get()
		return !p.System && (p.Type == "remote" || strings.TrimSpace(p.URL) != "")
	})

	ui.Row().Style(
		s.Padding(8, 10, 8, 8),
		s.Gap(8),
		s.Align(s.Center),
		s.Radius(8),
		s.Width(s.Fill),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.When(selectedMemo,
			s.Background(s.Palette.Accent.Alpha(0.08)),
			s.BorderColor(s.Palette.Accent.Alpha(0.45)),
		),
	).Children(func() {
		ui.Box().Style(
			s.Width(3),
			s.Height(22),
			s.Radius(2),
			s.NoShrink(true),
			s.Background(s.Transparent),
			s.When(selectedMemo, s.Background(s.Palette.Accent)),
		)

		ui.ButtonBase().OnClick(func() {
			c.requestSelectProfile(id)
		}).Style(
			s.Direction(s.Vertical),
			s.Align(s.Start),
			s.Gap(4),
			s.Grow(1),
			s.MinWidth(0),
			s.Background(s.Transparent),
			s.Cursor(s.CursorPointer),
		).Children(func() {
			ui.Row().Style(s.Gap(5), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
				ui.Text(titleMemo).Style(
					s.FontSize(13),
					s.FontWeight(s.Semibold),
					s.TextColor(s.Palette.Text),
					s.NoWrap(true),
					s.Ellipsis("…"),
					s.Grow(1),
					s.MinWidth(0),
				)
				ui.Show(isDirtyRowMemo, func() {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(s.Palette.Warning), s.NoShrink(true))
				})
			})

			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
				ui.Row().Style(
					s.Padding(1, 5),
					s.Radius(4),
					s.BorderWidth(1),
					s.NoShrink(true),
					s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.04), s.RGBA(255, 255, 255, 0.07))),
					s.BorderColor(s.Palette.Border),
					s.When(isRemoteMemo,
						s.Background(s.Palette.Accent.Alpha(0.12)),
						s.BorderColor(s.Palette.Accent.Alpha(0.32)),
					),
				).Children(func() {
					ui.Text(kindLabelMemo).Style(
						s.FontSize(10.5),
						s.FontWeight(s.Medium),
						s.TextColor(s.Palette.TextMuted),
						s.When(isRemoteMemo, s.TextColor(s.Palette.Accent)),
						s.NoWrap(true),
					)
				})

				ui.Text(subtitleMemo).Style(
					s.FontSize(11),
					s.TextColor(s.Palette.TextMuted),
					s.Grow(1),
					s.MinWidth(0),
					s.NoWrap(true),
					s.Ellipsis("…"),
				)
			})
		})

		if isSystem {
			mygoui.Tag("系统", mygoui.TagWarning)
		} else {
			rowEnabledSig := ui.NewSignal(initial.Enabled)
			enabledMemo := ui.NewMemo(func() bool {
				return profileMemo.Get().Enabled
			})
			ui.Watch(enabledMemo.Get, func(on, _ bool) {
				rowEnabledSig.Set(on)
			})
			ui.Switch(rowEnabledSig, "").
				Disabled(c.busySig).
				OnChange(func() {
					c.toggleProfileEnabled(id, rowEnabledSig.Peek())
				}).
				Style(s.NoShrink(true))
		}
	})
}

func (c *controller) renderEditorPane() {
	hasSelectionMemo := ui.NewMemo(func() bool {
		id := c.selectedIDSig.Get()
		for _, p := range c.profilesSig.Get() {
			if p.ID == id {
				return true
			}
		}
		return false
	})

	selectedMemo := ui.NewMemoFunc(func() hostsservice.Profile {
		id := c.selectedIDSig.Get()
		for _, p := range c.profilesSig.Get() {
			if p.ID == id {
				return p
			}
		}
		return hostsservice.Profile{}
	}, nil)

	isSystemMemo := ui.NewMemo(func() bool {
		return selectedMemo.Get().System
	})

	notEditableMemo := ui.NewMemo(func() bool {
		return selectedMemo.Get().System || c.busySig.Get()
	})

	canFetchRemoteMemo := ui.NewMemo(func() bool {
		return !selectedMemo.Get().System && strings.TrimSpace(c.draftURLSig.Get()) != ""
	})

	fetchingRemoteMemo := ui.NewMemo(func() bool {
		return c.busySig.Get() && c.busyOpSig.Get() == "fetch"
	})

	fetchLabelMemo := ui.NewMemo(func() string {
		if fetchingRemoteMemo.Get() {
			return "拉取中..."
		}
		return "拉取远程"
	})

	deleteArmedMemo := ui.NewMemo(func() bool {
		id := c.selectedIDSig.Get()
		return id != "" && c.deleteArmedIDSig.Get() == id
	})

	deleteLabelMemo := ui.NewMemo(func() string {
		if deleteArmedMemo.Get() {
			return "确认删除"
		}
		return "删除"
	})

	metaTextMemo := ui.NewMemo(func() string {
		sel := selectedMemo.Get()
		meta := sel
		if !sel.System {
			meta.Title = c.draftTitleSig.Get()
			meta.URL = c.draftURLSig.Get()
			meta.Content = c.draftContentSig.Get()
			if strings.TrimSpace(meta.URL) != "" {
				meta.Type = "remote"
			} else {
				meta.Type = "local"
			}
		}
		return mygoui.SingleLineText(formatProfileMeta(meta))
	})

	diagTextMemo := ui.NewMemo(func() string {
		return c.diagSig.Get().Summary
	})

	diagHasErrMemo := ui.NewMemo(func() bool {
		return c.diagSig.Get().Errors > 0
	})

	diagHasWarnMemo := ui.NewMemo(func() bool {
		d := c.diagSig.Get()
		return d.Errors == 0 && d.Warnings > 0
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Surface),
		s.Overflow(s.Clip),
	).Children(func() {
		ui.Show(hasSelectionMemo, func() {
			ui.Column().Style(
				s.Padding(14, 18),
				s.Gap(10),
				s.Width(s.Fill),
				s.Grow(1),
				s.MinHeight(0),
			).Children(func() {
				// Row 1: Title + System Badge + Dirty Badge + Switch + Save + Delete
				ui.Row().Style(s.Gap(12), s.Align(s.End), s.Width(s.Fill), s.NoShrink(true)).Children(func() {
					ui.Column().Style(s.Gap(4), s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
						ui.Text("配置名称").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
						ui.TextInput(c.draftTitleSig).
							Placeholder("例如：开发环境 / 测试集群").
							ReadOnly(notEditableMemo).
							OnChange(c.onDraftChangedUI).
							Style(s.Width(s.Fill), s.FontSize(13))
					})

					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						ui.Show(isSystemMemo, func() {
							mygoui.Tag("系统只读", mygoui.TagWarning)
						})
						ui.Show(c.dirtySig, func() {
							mygoui.Tag("未保存", mygoui.TagWarning)
						})

						ui.Switch(c.draftEnabledSig, "启用").
							Disabled(notEditableMemo).
							OnChange(func() {
								c.handleEnabledToggled(c.draftEnabledSig.Peek())
							}).
							Style(s.NoShrink(true))

						reactiveButton(ui.NewMemo(func() string { return "保存" }), btnStylePrimary, notEditableMemo.Get, nil, s.Attr{}, func() {
							c.saveDraft()
						})

						reactiveButton(deleteLabelMemo, btnStyleDangerSubtle, notEditableMemo.Get, deleteArmedMemo.Get, btnStyleDangerArmed, func() {
							c.deleteSelected()
						})
					})
				})

				// Row 2: Remote URL Input + Fetch Button
				ui.Column().Style(s.Gap(4), s.Width(s.Fill), s.NoShrink(true)).Children(func() {
					ui.Text("远程 Hosts URL（可选，留空为本地配置）").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
						ui.TextInput(c.draftURLSig).
							Placeholder("https://example.com/hosts.txt").
							ReadOnly(notEditableMemo).
							OnChange(c.onDraftChangedUI).
							Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.FontSize(12.5))

						ui.Show(canFetchRemoteMemo, func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								ui.Show(fetchingRemoteMemo, func() {
									mygoui.Spinner(13, s.Palette.Accent)
								})
								reactiveButton(fetchLabelMemo, btnStyleDefault, notEditableMemo.Get, nil, s.Attr{}, func() {
									c.fetchRemoteAsync()
								})
							})
						})
					})
				})

				// Row 3: Metadata + Live Syntax/Conflict Diagnostic Pill
				ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Width(s.Fill), s.NoShrink(true)).Children(func() {
					ui.Text(metaTextMemo).Style(
						s.FontSize(11.5),
						s.TextColor(s.Palette.TextMuted),
						s.Grow(1),
						s.MinWidth(0),
						s.NoWrap(true),
						s.Ellipsis("…"),
					)

					ui.Row().Style(
						s.Padding(2, 8),
						s.Gap(5),
						s.Radius(5),
						s.BorderWidth(1),
						s.Align(s.Center),
						s.NoShrink(true),
						s.Background(s.LightDark(s.RGB(0xEC, 0xFD, 0xF5), s.RGB(0x0F, 0x29, 0x20))),
						s.BorderColor(s.LightDark(s.RGB(0xA7, 0xF3, 0xD0), s.RGB(0x16, 0x65, 0x34))),
						s.When(diagHasWarnMemo,
							s.Background(s.LightDark(s.RGB(0xFF, 0xFB, 0xEB), s.RGB(0x2D, 0x23, 0x0E))),
							s.BorderColor(s.LightDark(s.RGB(0xFD, 0xE6, 0x8A), s.RGB(0x85, 0x4D, 0x0E))),
						),
						s.When(diagHasErrMemo,
							s.Background(s.LightDark(s.RGB(0xFE, 0xF2, 0xF2), s.RGB(0x2E, 0x16, 0x16))),
							s.BorderColor(s.LightDark(s.RGB(0xFE, 0xCA, 0xCA), s.RGB(0x99, 0x1B, 0x1B))),
						),
					).Children(func() {
						ui.Text(diagTextMemo).Style(
							s.FontSize(11),
							s.FontWeight(s.Medium),
							s.TextColor(s.Palette.Success),
							s.When(diagHasWarnMemo, s.TextColor(s.Palette.Warning)),
							s.When(diagHasErrMemo, s.TextColor(s.Palette.Danger)),
							s.NoWrap(true),
						)
					})
				})

				// Row 4: Native Syntax-Highlighted Hosts Code Editor with Live Wavy Diagnostics
				ui.Column().Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.MinHeight(140),
					s.Radius(8),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Border),
					s.Background(s.Palette.Background),
					s.Overflow(s.Clip),
				).Children(func() {
					editor.View(c.edState).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
				})

				// Row 5: Collapsible Apply Preview / Native DiffView Panel
				ui.Show(c.showPreviewSig, func() {
					c.renderPreviewSection()
				})
			})
		}, func() {
			mygoui.EmptyState(
				lucide.Server(),
				"请选择或新建一个 Hosts 配置",
				"支持本地编辑、远程 URL 拉取、实时语法/冲突波浪线校验、DiffView 预览与历史备份恢复",
				func() {
					mygoui.Button("新建配置", mygoui.ButtonProps{
						Variant: mygoui.BtnPrimary,
						OnClick: c.createProfile,
					})
				},
			)
		})
	})
}

func (c *controller) renderPreviewSection() {
	conflictCountMemo := ui.NewMemo(func() int {
		p := c.previewSig.Get()
		if p == nil {
			return 0
		}
		return len(p.Conflicts)
	})
	hasConflictsMemo := ui.NewMemo(func() bool {
		return conflictCountMemo.Get() > 0
	})
	conflictBadgeTextMemo := ui.NewMemo(func() string {
		if n := conflictCountMemo.Get(); n > 0 {
			return fmt.Sprintf("%d 处冲突", n)
		}
		return "无冲突"
	})
	summaryMemo := ui.NewMemo(func() string {
		p := c.previewSig.Get()
		if p == nil {
			return ""
		}
		return mygoui.SingleLineText(formatPreviewSummary(*p))
	})
	conflictDescMemo := ui.NewMemo(func() string {
		p := c.previewSig.Get()
		if p == nil || len(p.Conflicts) == 0 {
			return ""
		}
		var lines []string
		for _, cf := range p.Conflicts {
			fam := ""
			if cf.Family != "" {
				fam = "[" + strings.ToUpper(cf.Family) + "] "
			}
			lines = append(lines, fmt.Sprintf("%s%s -> %s", fam, cf.Host, strings.Join(cf.IPs, ", ")))
		}
		return strings.Join(lines, "；")
	})
	isSplitMemo := ui.NewMemo(func() bool {
		return c.diffLayoutSig.Get() == editor.DiffSplit
	})
	isUnifiedMemo := ui.NewMemo(func() bool {
		return c.diffLayoutSig.Get() == editor.DiffUnified
	})
	expandLabelMemo := ui.NewMemo(func() string {
		if c.diffExpandedSig.Get() {
			return "折叠未变更"
		}
		return "展开全部"
	})

	ui.Column().Style(
		s.Padding(10, 12),
		s.Gap(8),
		s.Radius(10),
		s.Background(s.Palette.Background),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Width(s.Fill),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
			ui.Icon(lucide.FileDiff()).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.Accent), s.NoShrink(true))
			ui.Text("生效预览 / 差异对比").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoShrink(true), s.NoWrap(true))

			ui.Row().Style(
				s.Padding(2, 7),
				s.Radius(5),
				s.BorderWidth(1),
				s.NoShrink(true),
				s.Background(s.LightDark(s.RGB(0xEC, 0xFD, 0xF5), s.RGB(0x0F, 0x29, 0x20))),
				s.BorderColor(s.LightDark(s.RGB(0xA7, 0xF3, 0xD0), s.RGB(0x16, 0x65, 0x34))),
				s.When(hasConflictsMemo,
					s.Background(s.LightDark(s.RGB(0xFF, 0xFB, 0xEB), s.RGB(0x2D, 0x23, 0x0E))),
					s.BorderColor(s.LightDark(s.RGB(0xFD, 0xE6, 0x8A), s.RGB(0x85, 0x4D, 0x0E))),
				),
			).Children(func() {
				ui.Text(conflictBadgeTextMemo).Style(
					s.FontSize(11),
					s.FontWeight(s.Medium),
					s.TextColor(s.Palette.Success),
					s.When(hasConflictsMemo, s.TextColor(s.Palette.Warning)),
					s.NoWrap(true),
				)
			})

			ui.Text(summaryMemo).Style(
				s.FontSize(11.5),
				s.TextColor(s.Palette.TextMuted),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)

			// DiffSplit / DiffUnified toggle
			reactiveButton(ui.NewMemo(func() string { return "分栏对比" }), btnStyleDefault, nil, isSplitMemo.Get, btnStylePrimary, func() {
				c.setDiffLayoutUI(editor.DiffSplit)
			})
			reactiveButton(ui.NewMemo(func() string { return "统一视图" }), btnStyleDefault, nil, isUnifiedMemo.Get, btnStylePrimary, func() {
				c.setDiffLayoutUI(editor.DiffUnified)
			})
			reactiveButton(expandLabelMemo, btnStyleDefault, nil, nil, s.Attr{}, func() {
				c.toggleDiffExpandedUI()
			})

			if c.deps.CopyText != nil {
				reactiveButton(ui.NewMemo(func() string { return "复制预览" }), btnStyleDefault, nil, nil, s.Attr{}, func() {
					c.copyPreview()
				})
			}
			reactiveButton(ui.NewMemo(func() string { return "收起" }), btnStyleFilled, nil, nil, s.Attr{}, func() {
				c.hidePreviewUI()
			})
		})

		ui.Show(hasConflictsMemo, func() {
			ui.Column().Style(
				s.Padding(8, 10),
				s.Gap(3),
				s.Radius(8),
				s.Background(s.LightDark(s.RGB(0xFF, 0xFB, 0xEB), s.RGB(0x2D, 0x23, 0x0E))),
				s.BorderWidth(1),
				s.BorderColor(s.LightDark(s.RGB(0xFD, 0xE6, 0x8A), s.RGB(0x85, 0x4D, 0x0E))),
				s.Width(s.Fill),
			).Children(func() {
				ui.Text("检测到域名 IP 冲突，应用前请确认优先级").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Warning))
				ui.Text(conflictDescMemo).Style(s.FontSize(11.5), s.TextColor(s.Palette.Text))
			})
		})

		ui.Box().Style(
			s.Width(s.Fill),
			s.Height(220),
			s.Radius(6),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
			s.Overflow(s.Clip),
		).Children(func() {
			editor.DiffView(c.previewDiff).Style(s.Width(s.Fill), s.Height(s.Fill))
		})
	})
}

func (c *controller) renderBackupHistoryDialog() {
	hasBackupsMemo := ui.NewMemo(func() bool {
		return len(c.backupsSig.Get()) > 0
	})
	isSplitMemo := ui.NewMemo(func() bool {
		return c.diffLayoutSig.Get() == editor.DiffSplit
	})
	isUnifiedMemo := ui.NewMemo(func() bool {
		return c.diffLayoutSig.Get() == editor.DiffUnified
	})
	selectedBackupMetaMemo := ui.NewMemo(func() string {
		id := c.selectedBackupIDSig.Get()
		for _, b := range c.backupsSig.Get() {
			if b.ID == id {
				return fmt.Sprintf("备份 #%d · %s · %s · %s", b.ID, b.CreatedAtText, backupReasonLabel(b.Reason), mygoui.FormatBytes(int64(len(b.Content))))
			}
		}
		return "请选择一条历史备份以对比差异"
	})
	restoreDisabledMemo := ui.NewMemo(func() bool {
		return c.busySig.Get() || c.selectedBackupIDSig.Get() <= 0
	})
	restoreArmedMemo := ui.NewMemo(func() bool {
		id := c.selectedBackupIDSig.Get()
		return id > 0 && c.backupRollbackArmedSig.Get() == id
	})
	restoreLabelMemo := ui.NewMemo(func() string {
		if restoreArmedMemo.Get() {
			return "确认恢复此备份"
		}
		return "恢复此备份"
	})

	ui.Dialog(c.showBackupsSig, func(panel ui.Element) {
		panel.Style(
			s.Width(860),
			s.MaxWidth(960),
			s.Padding(16),
			s.Gap(12),
			s.Radius(12),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
		)

		// Dialog Header
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill), s.NoShrink(true)).Children(func() {
			ui.Icon(lucide.History()).Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.Accent), s.NoShrink(true))
			ui.Text("系统 Hosts 备份历史（最近 20 次）").Style(
				s.FontSize(14.5),
				s.FontWeight(s.Bold),
				s.TextColor(s.Palette.Text),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
			)
			reactiveButton(ui.NewMemo(func() string { return "分栏对比" }), btnStyleDefault, nil, isSplitMemo.Get, btnStylePrimary, func() {
				c.setDiffLayoutUI(editor.DiffSplit)
			})
			reactiveButton(ui.NewMemo(func() string { return "统一视图" }), btnStyleDefault, nil, isUnifiedMemo.Get, btnStylePrimary, func() {
				c.setDiffLayoutUI(editor.DiffUnified)
			})
			reactiveButton(ui.NewMemo(func() string { return "关闭" }), btnStyleFilled, nil, nil, s.Attr{}, func() {
				c.showBackupsSig.Set(false)
			})
		})

		mygoui.DividerH()

		ui.Show(hasBackupsMemo, func() {
			ui.Row().Style(s.Gap(12), s.Width(s.Fill), s.Height(390)).Children(func() {
				// Backup List
				ui.ScrollView().Style(
					s.Width(226),
					s.Height(s.Fill),
					s.NoShrink(true),
					s.Radius(8),
					s.Background(s.Palette.Background),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Border),
				).Children(func() {
					ui.Column().Style(s.Padding(6), s.Gap(4), s.Width(s.Fill)).Children(func() {
						ui.For(c.backupsSig, func(b hostsservice.Backup) int64 { return b.ID }, func(b hostsservice.Backup) {
							bID := b.ID
							selected := ui.NewMemo(func() bool {
								return c.selectedBackupIDSig.Get() == bID
							})
							ui.ButtonBase().OnClick(func() {
								c.selectBackupUI(bID)
							}).Style(
								s.Direction(s.Vertical),
								s.Align(s.Start),
								s.Gap(3),
								s.Padding(8, 10),
								s.Radius(6),
								s.Width(s.Fill),
								s.Background(s.Palette.Surface),
								s.BorderWidth(1),
								s.BorderColor(s.Palette.Border),
								s.Cursor(s.CursorPointer),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
								s.When(selected,
									s.Background(s.Palette.Accent.Alpha(0.10)),
									s.BorderColor(s.Palette.Accent.Alpha(0.5)),
								),
							).Children(func() {
								ui.Text(fmt.Sprintf("#%d · %s", b.ID, mygoui.FormatTimestamp(b.CreatedAt))).Style(
									s.FontSize(12),
									s.FontWeight(s.Semibold),
									s.TextColor(s.Palette.Text),
									s.NoWrap(true),
								)
								ui.Text(fmt.Sprintf("%s · %s", backupReasonLabel(b.Reason), mygoui.FormatBytes(int64(len(b.Content))))).Style(
									s.FontSize(11),
									s.TextColor(s.Palette.TextMuted),
									s.NoWrap(true),
								)
							})
						})
					})
				})

				// Backup DiffView (Current -> Backup)
				ui.Column().Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Height(s.Fill),
					s.Gap(6),
				).Children(func() {
					ui.Text("对比：当前系统 Hosts（左/旧）→ 选中备份（右/新）").Style(
						s.FontSize(11.5),
						s.TextColor(s.Palette.TextMuted),
						s.NoShrink(true),
					)
					ui.Box().Style(
						s.Width(s.Fill),
						s.Grow(1),
						s.MinHeight(0),
						s.Radius(8),
						s.Background(s.Palette.Background),
						s.BorderWidth(1),
						s.BorderColor(s.Palette.Border),
						s.Overflow(s.Clip),
					).Children(func() {
						editor.DiffView(c.backupDiff).Style(s.Width(s.Fill), s.Height(s.Fill))
					})
				})
			})
		}, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(220)).Children(func() {
				mygoui.EmptyState(lucide.History(), "暂无系统 Hosts 备份记录", "每次成功应用到系统 Hosts 前会自动生成快照（最多保留 20 条）", nil)
			})
		})

		mygoui.DividerH()

		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Width(s.Fill), s.NoShrink(true)).Children(func() {
			ui.Text(selectedBackupMetaMemo).Style(
				s.FontSize(11.5),
				s.TextColor(s.Palette.TextMuted),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
			reactiveButton(restoreLabelMemo, btnStylePrimary, restoreDisabledMemo.Get, restoreArmedMemo.Get, btnStyleDangerArmed, func() {
				c.rollbackToSelectedBackup()
			})
		})
	})
}

func (c *controller) renderFooter() {
	hostsPathMemo := ui.NewMemo(func() string {
		p := c.statusSig.Get().HostsPath
		if p == "" {
			return "系统 Hosts"
		}
		return mygoui.SingleLineText(p)
	})
	backupTextMemo := ui.NewMemo(func() string {
		st := c.statusSig.Get()
		if st.LastBackupAt != "" {
			return fmt.Sprintf("最近备份：%s（共 %d 条）", st.LastBackupAt, st.BackupCount)
		}
		return "尚无历史备份"
	})
	canRollbackMemo := ui.NewMemo(func() bool {
		return c.statusSig.Get().CanRollback
	})
	virtualizedMemo := ui.NewMemo(func() bool {
		return c.statusSig.Get().VirtualizedExists
	})

	ui.Row().Style(
		s.Padding(8, 18),
		s.Gap(10),
		s.Align(s.Center),
		s.Background(s.Palette.Surface),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(hostsPathMemo).Style(
			s.Font(mygoui.MonoFont),
			s.FontSize(11.5),
			s.TextColor(s.Palette.TextMuted),
			s.Grow(1),
			s.MinWidth(0),
			s.NoWrap(true),
			s.Ellipsis("…"),
		)

		ui.Row().Style(
			s.Padding(2, 7),
			s.Radius(5),
			s.BorderWidth(1),
			s.NoShrink(true),
			s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.04), s.RGBA(255, 255, 255, 0.07))),
			s.BorderColor(s.Palette.Border),
			s.When(canRollbackMemo,
				s.Background(s.LightDark(s.RGB(0xEC, 0xFD, 0xF5), s.RGB(0x0F, 0x29, 0x20))),
				s.BorderColor(s.LightDark(s.RGB(0xA7, 0xF3, 0xD0), s.RGB(0x16, 0x65, 0x34))),
			),
		).Children(func() {
			ui.Text(backupTextMemo).Style(
				s.FontSize(11),
				s.FontWeight(s.Medium),
				s.TextColor(s.Palette.TextMuted),
				s.When(canRollbackMemo, s.TextColor(s.Palette.Success)),
				s.NoWrap(true),
			)
		})

		ui.Show(virtualizedMemo, func() {
			mygoui.Tag("检测到虚拟化 Hosts", mygoui.TagWarning)
		})

		ui.Text("写入前自动备份 · SHA-256 提权校验并刷新 DNS").Style(
			s.FontSize(11),
			s.TextColor(s.Palette.TextMuted),
			s.NoShrink(true),
			s.NoWrap(true),
		)
	})
}

var (
	btnStyleDefault = s.Of(
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.TextColor(s.Palette.Text),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.Accent)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
	btnStylePrimary = s.Of(
		s.Background(s.Palette.Accent),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Accent),
		s.TextColor(s.Palette.AccentText),
		s.Hover(s.Background(s.Palette.AccentHover)),
		s.Pressed(s.Background(s.Palette.AccentPressed)),
	)
	btnStyleFilled = s.Of(
		s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.05), s.RGBA(255, 255, 255, 0.08))),
		s.BorderWidth(1),
		s.BorderColor(s.Transparent),
		s.TextColor(s.Palette.Text),
		s.Hover(s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.09), s.RGBA(255, 255, 255, 0.13)))),
		s.Pressed(s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.13), s.RGBA(255, 255, 255, 0.18)))),
	)
	btnStyleDangerSubtle = s.Of(
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.LightDark(s.RGB(0xFE, 0xCA, 0xCA), s.RGB(0x99, 0x1B, 0x1B))),
		s.TextColor(s.Palette.Danger),
		s.Hover(s.Background(s.LightDark(s.RGB(0xFE, 0xF2, 0xF2), s.RGB(0x2E, 0x16, 0x16)))),
	)
	btnStyleDangerArmed = s.Of(
		s.Background(s.Palette.Danger),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Danger),
		s.TextColor(s.RGB(255, 255, 255)),
		s.Hover(s.Opacity(0.9)),
	)
	btnStyleWarningArmed = s.Of(
		s.Background(s.Palette.Warning),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Warning),
		s.TextColor(s.RGB(255, 255, 255)),
		s.Hover(s.Opacity(0.9)),
	)
)

func reactiveButton[V ui.StringValue](
	label V,
	base s.Attr,
	disabled func() bool,
	armed func() bool,
	armedStyle s.Attr,
	onClick func(),
) ui.Element {
	attrs := []s.Attr{
		s.Padding(4, 10),
		s.Gap(5),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		base,
	}
	if armed != nil {
		attrs = append(attrs, s.When(armed, armedStyle))
	}
	btn := ui.ButtonBase()
	if disabled != nil {
		btn.Disabled(disabled)
	}
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Style(attrs...).Children(func() {
		ui.Text(label).Style(s.NoWrap(true))
	})
	return btn
}

func backupReasonLabel(reason string) string {
	switch reason {
	case "pre_apply":
		return "应用前自动备份"
	default:
		if strings.TrimSpace(reason) == "" {
			return "系统备份"
		}
		return reason
	}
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
