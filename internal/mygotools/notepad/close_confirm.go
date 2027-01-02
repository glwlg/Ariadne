package notepadui

import (
	"fmt"
	"path/filepath"
	"strings"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	"fancun/internal/notepad"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// needsSaveConfirmation reports whether closing tab requires user confirmation.
//   - When skipPinned is true (tab close / batch close), pinned tabs are never closed.
//   - When skipPinned is false (window close), pinned tabs with unsaved changes ARE confirmed.
//   - Empty new tabs (no FilePath and empty content) close immediately without confirmation.
//   - Existing disk files (including LargeDoc > 32MB) require confirmation when dirty.
func needsSaveConfirmation(tab notepad.Tab, liveContent string, liveDirty bool, doc *notepad.LargeDoc, skipPinned bool) bool {
	if skipPinned && tab.Pinned {
		return false
	}
	if tab.Large {
		if doc != nil && doc.Dirty() {
			return true
		}
		return tab.Dirty
	}
	if strings.TrimSpace(tab.FilePath) == "" {
		return liveContent != ""
	}
	return liveDirty
}

func (c *controller) tabNeedsConfirmation(tab notepad.Tab, skipPinned bool) bool {
	if tab.Large {
		var doc *notepad.LargeDoc
		if c.deps.Notepad != nil {
			doc = c.deps.Notepad.LargeDoc(tab.ID)
		}
		return needsSaveConfirmation(tab, "", tab.Dirty, doc, skipPinned)
	}
	liveContent := tab.Content
	liveDirty := tab.Dirty
	if te := c.tabEditorFor(tab.ID); te != nil && te.buf != nil {
		liveContent = te.buf.String()
		liveDirty = te.isDirty()
	}
	return needsSaveConfirmation(tab, liveContent, liveDirty, nil, skipPinned)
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
// non-empty tabs (including dirty large files) for sequential save-confirmation prompts.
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
		if c.tabNeedsConfirmation(tab, true) {
			confirmIDs = append(confirmIDs, id)
		} else {
			closeNow = append(closeNow, id)
		}
	}

	for _, id := range closeNow {
		c.deps.Notepad.CloseTab(id)
	}
	if len(closeNow) > 0 {
		c.refreshFromServiceSync()
	}

	if len(confirmIDs) == 0 {
		return
	}
	c.mu.Lock()
	c.closeConfirmQueue = confirmIDs
	c.closeConfirmCloseWindow = false
	c.mu.Unlock()
	c.closeConfirmSavingSig.Set(false)
	c.focusNextCloseConfirmTab()
}

// handleWindowCloseEvent intercepts win.OnClose on both main and detached windows so unsaved
// tabs (including dirty large-file edits and pinned dirty tabs) trigger save confirmation.
func (c *controller) handleWindowCloseEvent(e *mygo.CloseEvent) {
	c.mu.Lock()
	allow := c.allowWindowClose || c.reattaching || c.closed
	c.mu.Unlock()
	if allow || c.deps.Notepad == nil {
		return
	}

	snap := c.deps.Notepad.Snapshot()
	var confirmIDs []string
	for _, tab := range snap.Tabs {
		if tab.WindowID != c.windowID {
			continue
		}
		if c.tabNeedsConfirmation(tab, false) {
			confirmIDs = append(confirmIDs, tab.ID)
		}
	}
	if len(confirmIDs) == 0 {
		return
	}

	if e != nil {
		e.PreventDefault()
	}
	c.postUI(func() {
		c.mu.Lock()
		c.closeConfirmQueue = confirmIDs
		c.closeConfirmCloseWindow = true
		c.mu.Unlock()
		c.closeConfirmSavingSig.Set(false)
		c.focusNextCloseConfirmTab()
	})
}

func (c *controller) finishPendingWindowCloseIfDone() {
	c.mu.Lock()
	shouldClose := c.closeConfirmCloseWindow && len(c.closeConfirmQueue) == 0
	if shouldClose {
		c.closeConfirmCloseWindow = false
		c.allowWindowClose = true
	}
	win := c.win
	c.mu.Unlock()
	if shouldClose && win != nil && !win.IsDestroyed() {
		win.Close()
	}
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
	closingWin := c.closeConfirmCloseWindow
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
		if t, exists := byID[id]; exists && c.tabNeedsConfirmation(t, !closingWin) {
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

func (c *controller) syncCloseConfirmSignalsUI() {
	tab, remaining, ok := c.currentCloseConfirmTab()
	if !ok {
		c.closeConfirmTabSig.Set(notepad.Tab{})
		c.closeConfirmRemSig.Set(0)
		c.closeConfirmOpenSig.Set(false)
		return
	}
	c.closeConfirmTabSig.Set(tab)
	c.closeConfirmRemSig.Set(remaining)
	c.closeConfirmOpenSig.Set(true)
}

func (c *controller) focusNextCloseConfirmTab() {
	tab, _, ok := c.currentCloseConfirmTab()
	if !ok {
		c.syncCloseConfirmSignalsUI()
		c.finishPendingWindowCloseIfDone()
		return
	}
	if tab.ID != c.activeTabIDSig.Peek() {
		c.selectTab(tab.ID)
	}
	c.syncCloseConfirmSignalsUI()
}

func (c *controller) popCloseConfirmHead() {
	c.mu.Lock()
	if len(c.closeConfirmQueue) > 0 {
		c.closeConfirmQueue = c.closeConfirmQueue[1:]
	}
	c.mu.Unlock()
	c.closeConfirmSavingSig.Set(false)
}

func (c *controller) cancelCloseConfirm() {
	c.mu.Lock()
	c.closeConfirmQueue = nil
	c.closeConfirmCloseWindow = false
	c.mu.Unlock()
	c.closeConfirmSavingSig.Set(false)
	c.closeConfirmOpenSig.Set(false)
}

func (c *controller) confirmCloseDiscard() {
	tab, _, ok := c.currentCloseConfirmTab()
	if !ok {
		c.cancelCloseConfirm()
		return
	}
	c.mu.Lock()
	closingWin := c.closeConfirmCloseWindow
	c.mu.Unlock()

	c.popCloseConfirmHead()
	if !closingWin && c.deps.Notepad != nil {
		c.deps.Notepad.Flush()
		c.deps.Notepad.CloseTab(tab.ID)
		c.refreshFromServiceSync()
	}
	c.focusNextCloseConfirmTab()
}

func (c *controller) confirmCloseDiscardAll() {
	c.mu.Lock()
	queue := append([]string(nil), c.closeConfirmQueue...)
	closingWin := c.closeConfirmCloseWindow
	c.closeConfirmQueue = nil
	c.mu.Unlock()
	c.closeConfirmSavingSig.Set(false)
	c.closeConfirmOpenSig.Set(false)

	if !closingWin && c.deps.Notepad != nil {
		c.deps.Notepad.Flush()
		for _, id := range queue {
			c.deps.Notepad.CloseTab(id)
		}
		c.refreshFromServiceSync()
	}
	c.finishPendingWindowCloseIfDone()
}

func (c *controller) confirmCloseSave() {
	tab, _, ok := c.currentCloseConfirmTab()
	if !ok {
		c.cancelCloseConfirm()
		return
	}
	if c.closeConfirmSavingSig.Peek() {
		return
	}

	c.mu.Lock()
	closingWin := c.closeConfirmCloseWindow
	c.mu.Unlock()

	if strings.TrimSpace(tab.FilePath) != "" {
		c.deps.Notepad.Flush()
		saved, err := c.deps.Notepad.SaveTab(tab.ID)
		if err != nil {
			c.toasts.Error(c.currentWindow(), "保存失败："+err.Error())
			return
		}
		recordOSRecentDocument(saved.FilePath)
		if te := c.tabEditorFor(tab.ID); te != nil {
			te.markSaved()
		}
		c.popCloseConfirmHead()
		if !closingWin {
			c.deps.Notepad.CloseTab(tab.ID)
		}
		c.refreshFromServiceSync()
		c.focusNextCloseConfirmTab()
		return
	}

	// Unsaved new tab: prompt Save-As path; close only if user completes saving.
	c.closeConfirmSavingSig.Set(true)

	c.saveTabAsWithCallback(tab, func(_ string) {
		c.postUI(func() {
			c.popCloseConfirmHead()
			if !closingWin {
				c.deps.Notepad.CloseTab(tab.ID)
			}
			c.refreshFromServiceSync()
			c.focusNextCloseConfirmTab()
		})
	}, func() {
		// User canceled Save-As dialog -> keep tab open and stop closing queue.
		c.postUI(func() {
			c.cancelCloseConfirm()
		})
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
		saved, err := c.deps.Notepad.SaveTabAs(tab.ID, path)
		if err != nil {
			c.toasts.Error(win, "保存失败："+err.Error())
			if onCanceled != nil {
				onCanceled()
			}
			return
		}
		recordOSRecentDocument(saved.FilePath)
		c.postUI(func() {
			if te := c.tabEditorFor(tab.ID); te != nil {
				te.markSaved()
			}
			c.refreshFromServiceSync()
		})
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

func (c *controller) mountCloseConfirmDialog() {
	// Keep close-confirm queue synced when Escape / backdrop dismisses the dialog.
	ui.Watch(c.closeConfirmOpenSig.Get, func(open, prev bool) {
		if !open && prev {
			if c.closeConfirmSavingSig.Peek() {
				c.closeConfirmOpenSig.Set(true)
				return
			}
			c.mu.Lock()
			c.closeConfirmQueue = nil
			c.closeConfirmCloseWindow = false
			c.mu.Unlock()
		}
	})

	ui.Dialog(c.closeConfirmOpenSig, func(panel ui.Element) {
		panel.Style(
			s.Width(440),
			s.Padding(20),
			s.Gap(14),
			s.Radius(10),
			s.Background(npEditorBg),
			s.BorderWidth(1),
			s.BorderColor(npBorder),
			s.Shadow(s.BoxShadow{Y: 14, Blur: 36, Color: s.RGBA(0, 0, 0, 0.22)}),
		)

		// Header
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Row().Style(
				s.Width(30), s.Height(30), s.Radius(8),
				s.Background(npActiveBg),
				s.BorderWidth(1), s.BorderColor(npBorder),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			).Children(func() {
				ui.Icon(lucide.Save()).Style(s.Width(15), s.Height(15), s.TextColor(npDirtyDot))
			})
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text("保存更改？").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(npText))
				ui.Show(func() bool { return c.closeConfirmRemSig.Get() > 1 }, func() {
					ui.Row().Style(
						s.Height(20), s.Padding(0, 6), s.Radius(4),
						s.Background(npActiveBg), s.BorderWidth(1), s.BorderColor(npBorder),
						s.Align(s.Center), s.NoShrink(true),
					).Children(func() {
						ui.Text(func() string {
							return fmt.Sprintf("剩余 %d 个未保存", c.closeConfirmRemSig.Get())
						}).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(npTextMuted), s.NoWrap(true))
					})
				})
			})
		})

		// Body
		ui.Column().Style(s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Text(func() string {
				return fmt.Sprintf("是否保存对「%s」的更改？", c.closeConfirmTabSig.Get().Title)
			}).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(npText))

			ui.Show(func() bool {
				return strings.TrimSpace(c.closeConfirmTabSig.Get().FilePath) != ""
			}, func() {
				ui.Column().Style(s.Gap(4), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Text(func() string {
						return c.closeConfirmTabSig.Get().FilePath
					}).Style(s.FontSize(11), s.TextColor(npTextMuted), s.NoWrap(true), s.Ellipsis("…"))
					ui.Text("如果不保存，您所做的更改将会丢失。").Style(s.FontSize(12), s.TextColor(npTextMuted))
				})
			}, func() {
				ui.Text("该新建文档尚未保存到本地，关闭前可选择另存为文件。").Style(s.FontSize(12), s.TextColor(npTextMuted))
			})
		})

		// Action buttons
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Show(func() bool { return c.closeConfirmRemSig.Get() > 1 }, func() {
				mygoui.Button("全部不保存", mygoui.ButtonProps{
					Size:    mygoui.SizeSmall,
					Variant: mygoui.BtnText,
					OnClick: func() {
						if !c.closeConfirmSavingSig.Peek() {
							c.confirmCloseDiscardAll()
						}
					},
				})
			})
			ui.Box().Style(s.Grow(1))
			mygoui.Button("取消", mygoui.ButtonProps{
				Size:    mygoui.SizeSmall,
				Variant: mygoui.BtnDefault,
				OnClick: func() {
					if !c.closeConfirmSavingSig.Peek() {
						c.cancelCloseConfirm()
					}
				},
			})
			mygoui.Button("不保存", mygoui.ButtonProps{
				Size:    mygoui.SizeSmall,
				Variant: mygoui.BtnDefault,
				OnClick: func() {
					if !c.closeConfirmSavingSig.Peek() {
						c.confirmCloseDiscard()
					}
				},
			})
			ui.Show(func() bool {
				return strings.TrimSpace(c.closeConfirmTabSig.Get().FilePath) == ""
			}, func() {
				mygoui.Button("另存并关闭", mygoui.ButtonProps{
					Size:    mygoui.SizeSmall,
					Variant: mygoui.BtnPrimary,
					OnClick: func() {
						if !c.closeConfirmSavingSig.Peek() {
							c.confirmCloseSave()
						}
					},
				})
			}, func() {
				mygoui.Button("保存", mygoui.ButtonProps{
					Size:    mygoui.SizeSmall,
					Variant: mygoui.BtnPrimary,
					OnClick: func() {
						if !c.closeConfirmSavingSig.Peek() {
							c.confirmCloseSave()
						}
					},
				})
			})
		})
	})
}
