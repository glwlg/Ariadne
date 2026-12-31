package notepadui

import (
	"fmt"
	"path/filepath"
	"strings"

	"fancun/internal/mygoui"
	"fancun/internal/notepad"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// needsSaveConfirmation reports whether closing tab requires user confirmation.
//   - Pinned tabs are never closed by close requests.
//   - Unsaved new tabs (no FilePath) only require confirmation when they have non-empty content.
//   - Existing files on disk require confirmation when they have unsaved edits (Dirty == true).
func needsSaveConfirmation(tab notepad.Tab) bool {
	if tab.Pinned {
		return false
	}
	if strings.TrimSpace(tab.FilePath) == "" {
		return tab.Content != ""
	}
	return tab.Dirty
}

func (c *controller) findTabInService(id string) (notepad.Tab, bool) {
	if c.deps.Notepad == nil || id == "" {
		return notepad.Tab{}, false
	}
	snap := c.deps.Notepad.Snapshot()
	for _, t := range snap.Tabs {
		if t.ID == id {
			return t, true
		}
	}
	return notepad.Tab{}, false
}

// requestCloseTabs closes clean/empty tabs immediately and queues any unsaved
// non-empty tabs for sequential save-confirmation prompts.
func (c *controller) requestCloseTabs(ids []string) {
	if c.deps.Notepad == nil || len(ids) == 0 {
		return
	}
	c.deps.Notepad.Flush()

	snap := c.deps.Notepad.Snapshot()
	byID := make(map[string]notepad.Tab, len(snap.Tabs))
	for _, t := range snap.Tabs {
		byID[t.ID] = t
	}

	seen := make(map[string]bool, len(ids))
	var closeNow []string
	var confirmIDs []string
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		tab, ok := byID[id]
		if !ok || tab.Pinned {
			continue
		}
		if needsSaveConfirmation(tab) {
			confirmIDs = append(confirmIDs, id)
		} else {
			closeNow = append(closeNow, id)
		}
	}

	for _, id := range closeNow {
		c.deps.Notepad.CloseTab(id)
	}
	if len(closeNow) > 0 {
		c.refreshFromService()
	}

	if len(confirmIDs) == 0 {
		return
	}
	c.mu.Lock()
	c.closeConfirmQueue = confirmIDs
	c.closeConfirmSaving = false
	c.mu.Unlock()
	c.focusNextCloseConfirmTab()
}

func (c *controller) closeOtherTabs(keepID string) {
	if c.deps.Notepad == nil {
		return
	}
	snap := c.deps.Notepad.Snapshot()
	var ids []string
	for _, t := range snap.Tabs {
		if t.WindowID == c.windowID && t.ID != keepID && !t.Pinned {
			ids = append(ids, t.ID)
		}
	}
	c.requestCloseTabs(ids)
}

func (c *controller) closeTabsToRight(anchorID string) {
	if c.deps.Notepad == nil {
		return
	}
	snap := c.deps.Notepad.Snapshot()
	seenAnchor := false
	var ids []string
	for _, t := range snap.Tabs {
		if t.WindowID != c.windowID {
			continue
		}
		if t.ID == anchorID {
			seenAnchor = true
			continue
		}
		if seenAnchor && !t.Pinned {
			ids = append(ids, t.ID)
		}
	}
	c.requestCloseTabs(ids)
}

func (c *controller) closeAllTabs() {
	if c.deps.Notepad == nil {
		return
	}
	snap := c.deps.Notepad.Snapshot()
	var ids []string
	for _, t := range snap.Tabs {
		if t.WindowID == c.windowID && !t.Pinned {
			ids = append(ids, t.ID)
		}
	}
	c.requestCloseTabs(ids)
}

func (c *controller) currentCloseConfirmTab() (tab notepad.Tab, remaining int, ok bool) {
	c.mu.Lock()
	queue := append([]string(nil), c.closeConfirmQueue...)
	c.mu.Unlock()
	if len(queue) == 0 || c.deps.Notepad == nil {
		return notepad.Tab{}, 0, false
	}
	snap := c.deps.Notepad.Snapshot()
	byID := make(map[string]notepad.Tab, len(snap.Tabs))
	for _, t := range snap.Tabs {
		byID[t.ID] = t
	}
	var valid []string
	for _, id := range queue {
		if t, exists := byID[id]; exists && needsSaveConfirmation(t) {
			valid = append(valid, id)
		}
	}
	if len(valid) != len(queue) {
		c.mu.Lock()
		c.closeConfirmQueue = valid
		c.mu.Unlock()
	}
	if len(valid) == 0 {
		return notepad.Tab{}, 0, false
	}
	return byID[valid[0]], len(valid), true
}

func (c *controller) hasCloseConfirm() bool {
	c.mu.Lock()
	has := len(c.closeConfirmQueue) > 0
	c.mu.Unlock()
	return has
}

func (c *controller) focusNextCloseConfirmTab() {
	tab, _, ok := c.currentCloseConfirmTab()
	if !ok {
		mygoui.Invalidate(c.currentWindow())
		return
	}
	if tab.ID != c.activeTabID {
		c.selectTab(tab.ID)
	} else {
		mygoui.Invalidate(c.currentWindow())
	}
}

func (c *controller) popCloseConfirmHead() {
	c.mu.Lock()
	if len(c.closeConfirmQueue) > 0 {
		c.closeConfirmQueue = c.closeConfirmQueue[1:]
	}
	c.closeConfirmSaving = false
	c.mu.Unlock()
}

func (c *controller) cancelCloseConfirm() {
	c.mu.Lock()
	c.closeConfirmQueue = nil
	c.closeConfirmSaving = false
	c.mu.Unlock()
	mygoui.Invalidate(c.currentWindow())
}

func (c *controller) confirmCloseDiscard() {
	tab, _, ok := c.currentCloseConfirmTab()
	if !ok {
		c.cancelCloseConfirm()
		return
	}
	c.popCloseConfirmHead()
	c.deps.Notepad.Flush()
	c.deps.Notepad.CloseTab(tab.ID)
	c.refreshFromService()
	c.focusNextCloseConfirmTab()
}

func (c *controller) confirmCloseDiscardAll() {
	c.mu.Lock()
	queue := append([]string(nil), c.closeConfirmQueue...)
	c.closeConfirmQueue = nil
	c.closeConfirmSaving = false
	c.mu.Unlock()
	if c.deps.Notepad == nil {
		return
	}
	c.deps.Notepad.Flush()
	for _, id := range queue {
		c.deps.Notepad.CloseTab(id)
	}
	c.refreshFromService()
}

func (c *controller) confirmCloseSave() {
	tab, _, ok := c.currentCloseConfirmTab()
	if !ok {
		c.cancelCloseConfirm()
		return
	}
	c.mu.Lock()
	if c.closeConfirmSaving {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	if strings.TrimSpace(tab.FilePath) != "" {
		c.deps.Notepad.Flush()
		if _, err := c.deps.Notepad.SaveTab(tab.ID); err != nil {
			c.toasts.Error(c.currentWindow(), "保存失败："+err.Error())
			return
		}
		c.popCloseConfirmHead()
		c.deps.Notepad.CloseTab(tab.ID)
		c.refreshFromService()
		c.focusNextCloseConfirmTab()
		return
	}

	// Unsaved new tab: prompt Save-As path; close only if user completes saving.
	c.mu.Lock()
	c.closeConfirmSaving = true
	c.mu.Unlock()
	mygoui.Invalidate(c.currentWindow())

	c.saveTabAsWithCallback(tab, func(_ string) {
		c.popCloseConfirmHead()
		c.deps.Notepad.CloseTab(tab.ID)
		c.refreshFromService()
		c.focusNextCloseConfirmTab()
	}, func() {
		// User canceled Save-As dialog -> keep tab open and stop closing queue.
		c.cancelCloseConfirm()
	})
}

func defaultSaveFileName(tab notepad.Tab) string {
	defaultName := tab.Title
	if tab.FilePath != "" {
		return tab.FilePath
	}
	if !strings.Contains(defaultName, ".") {
		switch tab.Language {
		case notepad.LangJSON:
			defaultName += ".json"
		case notepad.LangMarkdown:
			defaultName += ".md"
		case notepad.LangHTML:
			defaultName += ".html"
		case notepad.LangSQL:
			defaultName += ".sql"
		case notepad.LangXML:
			defaultName += ".xml"
		case notepad.LangYAML:
			defaultName += ".yaml"
		case notepad.LangPython:
			defaultName += ".py"
		case notepad.LangGo:
			defaultName += ".go"
		case notepad.LangJS:
			defaultName += ".js"
		case notepad.LangShell:
			defaultName += ".sh"
		case notepad.LangINI:
			defaultName += ".ini"
		default:
			defaultName += ".txt"
		}
	}
	return defaultName
}

func (c *controller) saveTabAsWithCallback(tab notepad.Tab, onSaved func(path string), onCanceled func()) {
	if c.deps.Notepad == nil {
		if onCanceled != nil {
			onCanceled()
		}
		return
	}
	defaultName := defaultSaveFileName(tab)
	win := c.currentWindow()

	finish := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" {
			if onCanceled != nil {
				onCanceled()
			}
			return
		}
		c.deps.Notepad.Flush()
		if _, err := c.deps.Notepad.SaveTabAs(tab.ID, path); err != nil {
			c.toasts.Error(win, "保存失败："+err.Error())
			if onCanceled != nil {
				onCanceled()
			}
			return
		}
		c.refreshFromService()
		c.toasts.Success(win, "已保存到 "+filepath.Base(path))
		if onSaved != nil {
			onSaved(path)
		}
	}

	if c.deps.SaveFileDialog != nil {
		if path, ok := c.deps.SaveFileDialog(defaultName); ok {
			finish(path)
		} else if onCanceled != nil {
			onCanceled()
		}
		return
	}

	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      win,
			Title:       "另存为",
			DefaultPath: defaultName,
			Filters: []mygo.FileFilter{
				{Name: "文本文档 (*.txt)", Extensions: []string{"txt"}},
				{Name: "JSON (*.json)", Extensions: []string{"json"}},
				{Name: "SQL (*.sql)", Extensions: []string{"sql"}},
				{Name: "Markdown (*.md)", Extensions: []string{"md", "markdown"}},
				{Name: "HTML / XML (*.html;*.xml)", Extensions: []string{"html", "htm", "xml"}},
				{Name: "Python / Go / JS (*.py;*.go;*.js;*.ts)", Extensions: []string{"py", "go", "js", "ts"}},
				{Name: "YAML / INI / Shell (*.yaml;*.ini;*.sh)", Extensions: []string{"yaml", "yml", "ini", "conf", "sh", "ps1"}},
				{Name: "所有文件", Extensions: []string{"*"}},
			},
		})
		if err != nil {
			if onCanceled != nil {
				onCanceled()
			}
			return
		}
		finish(path)
	}()
}

func (c *controller) renderCloseConfirmModal(ctx *ui.Context, tk *theme.Tokens, pal *notepadPalette) {
	tab, remaining, ok := c.currentCloseConfirmTab()
	if !ok {
		return
	}
	c.mu.Lock()
	saving := c.closeConfirmSaving
	c.mu.Unlock()

	backdrop := ui.Column(ctx.Key("np-close-confirm-backdrop")).
		Absolute().
		Top(0).Left(0).Right(0).Bottom(0).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Background(tk.BgMask)

	backdrop.Children(func() {
		ui.Column(ctx.Key("np-close-confirm-dialog")).
			Width(430).
			Padding(20).
			Gap(14).
			Radius(10).
			Background(pal.editorBg).
			Border(1, pal.border).
			Shadow(0, 14, 36, 0, ui.RGBA(0, 0, 0, 0.22)).
			Children(func() {
				// Header
				ui.Row(ctx).Gap(10).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
					ui.Row(ctx).
						Size(30, 30).Radius(8).
						Background(pal.activeBg).Border(1, pal.border).
						AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
						Children(func() {
							ui.Icon(ctx, lucide.Save()).Size(15, 15).TextColor(pal.dirtyDot)
						})
					ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Row(ctx).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(ctx, "保存更改？").FontSize(15).FontWeight(700).TextColor(pal.text)
							if remaining > 1 {
								ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.activeBg).Border(1, pal.border).AlignItems(ui.Center).Children(func() {
									ui.Text(ctx, fmt.Sprintf("剩余 %d 个未保存", remaining)).FontSize(11).FontWeight(500).TextColor(pal.textMuted).SingleLine()
								})
							}
						})
					})
				})

				// Body message
				ui.Column(ctx).Gap(6).AlignSelf(ui.Stretch).Children(func() {
					ui.Text(ctx, fmt.Sprintf("是否保存对「%s」的更改？", tab.Title)).
						FontSize(13).FontWeight(500).TextColor(pal.text)
					if strings.TrimSpace(tab.FilePath) != "" {
						ui.Text(ctx, tab.FilePath).
							FontSize(11).TextColor(pal.textMuted).SingleLine().Ellipsis("…")
						ui.Text(ctx, "如果不保存，您所做的更改将会丢失。").
							FontSize(12).TextColor(pal.textMuted)
					} else {
						ui.Text(ctx, "该新建文档尚未保存到本地，关闭前可选择另存为文件。").
							FontSize(12).TextColor(pal.textMuted)
					}
				})

				// Actions
				ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
					if remaining > 1 {
						discardAllBtn := action.Button(ctx.Key("np-cc-discard-all"), "全部不保存", action.ButtonProps{
							Size:    theme.Small,
							Variant: action.Text,
						}).Disabled(saving)
						if discardAllBtn.Clicked() && !saving {
							c.confirmCloseDiscardAll()
						}
					}
					ui.Box(ctx).Grow(1)
					cancelBtn := action.Button(ctx.Key("np-cc-cancel"), "取消", action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Default,
					}).Disabled(saving)
					if cancelBtn.Clicked() && !saving {
						c.cancelCloseConfirm()
					}
					discardBtn := action.Button(ctx.Key("np-cc-discard"), "不保存", action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Default,
					}).Disabled(saving)
					if discardBtn.Clicked() && !saving {
						c.confirmCloseDiscard()
					}
					saveLabel := "保存"
					if strings.TrimSpace(tab.FilePath) == "" {
						saveLabel = "另存并关闭"
					}
					saveBtn := action.Button(ctx.Key("np-cc-save"), saveLabel, action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Disabled(saving)
					if saveBtn.Clicked() && !saving {
						c.confirmCloseSave()
					}
				})
			})
	})
}
