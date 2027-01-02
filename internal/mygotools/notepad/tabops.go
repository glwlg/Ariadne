package notepadui

import (
	"sync"

	"fancun/internal/mygoui/lucide"
	"fancun/internal/notepad"
	"fancun/internal/windowidentity"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// Process-wide registry of live Notepad controllers (main + detached windows)
// so tabs can be dragged from a detached window back into the main window (or vice versa).
var notepadWinReg = struct {
	mu    sync.Mutex
	ctrls map[*controller]struct{}
}{
	ctrls: make(map[*controller]struct{}),
}

func registerNotepadController(c *controller) {
	if c == nil {
		return
	}
	notepadWinReg.mu.Lock()
	notepadWinReg.ctrls[c] = struct{}{}
	notepadWinReg.mu.Unlock()
}

func unregisterNotepadController(c *controller) {
	if c == nil {
		return
	}
	notepadWinReg.mu.Lock()
	delete(notepadWinReg.ctrls, c)
	notepadWinReg.mu.Unlock()
}

func otherNotepadControllers(self *controller) []*controller {
	notepadWinReg.mu.Lock()
	defer notepadWinReg.mu.Unlock()
	out := make([]*controller, 0, len(notepadWinReg.ctrls))
	for c := range notepadWinReg.ctrls {
		if c != self && c.deps.Notepad == self.deps.Notepad {
			out = append(out, c)
		}
	}
	return out
}

func (c *controller) screenBounds() (mygo.Rectangle, bool) {
	if c.deps.WindowBounds != nil {
		return c.deps.WindowBounds(c.windowID)
	}
	win := c.currentWindow()
	if win == nil || win.IsDestroyed() {
		return mygo.Rectangle{}, false
	}
	return win.Bounds(), true
}

func (c *controller) findDockTarget(wx, wy float32) (*controller, float32, float32) {
	srcBounds, ok := c.screenBounds()
	if !ok {
		return nil, 0, 0
	}
	screenX := srcBounds.X + int(wx)
	screenY := srcBounds.Y + int(wy)

	for _, other := range otherNotepadControllers(c) {
		tb, ok := other.screenBounds()
		if !ok || tb.Width <= 0 || tb.Height <= 0 {
			continue
		}
		if screenX >= tb.X && screenX <= tb.X+tb.Width && screenY >= tb.Y && screenY <= tb.Y+tb.Height {
			return other, float32(screenX - tb.X), float32(screenY - tb.Y)
		}
	}
	return nil, 0, 0
}

// handleTabDragMissed resolves a tab dropped outside the ui.TabsBase strip:
//   - Dropped over another Notepad window -> dock into that window
//   - Dropped outside current window -> detach into an independent window
//   - Dropped in the editor area -> open dual-pane shared-buffer split (left or right half)
func (c *controller) handleTabDragMissed(tabID string, at ui.Point) {
	if tabID == "" {
		return
	}
	rootB := c.rootEl.Bounds()
	winW := rootB.W
	winH := rootB.H
	if winW <= 0 {
		winW = 1080
	}
	if winH <= 0 {
		winH = 720
	}

	outside := at.X < 0 || at.X > winW || at.Y < 0 || at.Y > winH
	if outside {
		if target, _, ty := c.findDockTarget(at.X, at.Y); target != nil {
			splitSide := 0 // 0 = tab bar, 1 = left split, 2 = right split
			if ty > 132 {
				splitSide = 2
			}
			c.dockTabIntoTarget(tabID, target, splitSide)
			return
		}
		if c.canDetachTab(tabID) {
			c.detachTabToWindow(tabID, at.X, at.Y)
			return
		}
	}

	// Inside editor region below tab bar -> open shared-buffer dual-pane split!
	if at.Y > 110 && at.X >= 0 && at.X <= winW && at.Y <= winH {
		c.openSplitWithTab(tabID, at.X < winW*0.5)
	}
}

func (c *controller) dockTabIntoTarget(tabID string, target *controller, splitSide int) {
	if c.deps.Notepad == nil || target == nil {
		return
	}
	c.deps.Notepad.Flush()
	if c.splitTabIDSig.Peek() == tabID {
		c.closeSplitPane()
	}

	c.mu.Lock()
	closingSelf := c.windowID != "" && len(c.tabs) <= 1
	if closingSelf {
		c.reattaching = true
	}
	srcWin := c.win
	c.mu.Unlock()

	if !c.deps.Notepad.MoveTabToWindow(tabID, target.windowID, -1) {
		return
	}
	target.postUI(func() {
		if target.windowID != "" {
			target.activeTabIDSig.Set(tabID)
		}
		target.refreshFromServiceSync()
		if splitSide == 1 {
			target.openSplitWithTab(tabID, true)
		} else if splitSide == 2 {
			target.openSplitWithTab(tabID, false)
		}
		if targetWin := target.currentWindow(); targetWin != nil && !targetWin.IsDestroyed() {
			targetWin.Show()
			targetWin.Focus()
		}
	})

	if closingSelf && srcWin != nil && !srcWin.IsDestroyed() {
		srcWin.Close()
		return
	}
	c.refreshFromServiceSync()
}

func (c *controller) canDetachTab(tabID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.windowID != "" {
		return len(c.tabs) > 1
	}
	return len(c.tabs) >= 1
}

func (c *controller) togglePinTab(tabID string) {
	if c.deps.Notepad == nil {
		return
	}
	if updated, ok := c.deps.Notepad.TogglePinTab(tabID); ok {
		c.refreshFromServiceSync()
		if updated.Pinned {
			c.toasts.Info(c.currentWindow(), "已固定标签页「"+updated.Title+"」")
		} else {
			c.toasts.Info(c.currentWindow(), "已取消固定「"+updated.Title+"」")
		}
	}
}

func (c *controller) openSplitWithTab(tabID string, leftSide bool) {
	c.mu.Lock()
	found := false
	var fallbackPrimary string
	for i := range c.tabs {
		if c.tabs[i].ID == tabID {
			found = true
		} else if fallbackPrimary == "" {
			fallbackPrimary = c.tabs[i].ID
		}
	}
	c.mu.Unlock()
	if !found {
		return
	}

	// If splitting the currently active tab and another tab exists, switch primary to neighbor so both panes show distinct tabs
	// (while still allowing same-tab shared-buffer split when only 1 tab exists!).
	if c.activeTabIDSig.Peek() == tabID && fallbackPrimary != "" {
		c.selectTab(fallbackPrimary)
	}

	c.splitLeftSideSig.Set(leftSide)
	c.splitTabIDSig.Set(tabID)
	pct := c.splitPercentSig.Peek()
	if pct < 20 || pct > 80 {
		c.splitPercentSig.Set(50)
	}
}

func (c *controller) closeSplitPane() {
	if c.splitTabIDSig.Peek() == "" {
		return
	}
	c.splitTabIDSig.Set("")
	c.mu.Lock()
	c.splitEdState = nil
	c.splitEdTabID = ""
	c.mu.Unlock()
}

func (c *controller) swapSplitPanes() {
	if c.splitTabIDSig.Peek() == "" {
		return
	}
	c.splitLeftSideSig.Set(!c.splitLeftSideSig.Peek())
}

func (c *controller) splitTabCopy() (notepad.Tab, bool) {
	id := c.splitTabIDSig.Peek()
	if id == "" {
		return notepad.Tab{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.tabs {
		if c.tabs[i].ID == id {
			return c.tabs[i], true
		}
	}
	return notepad.Tab{}, false
}

func (c *controller) detachTabToWindow(tabID string, dropWX, dropWY float32) {
	if c.deps.Notepad == nil || !c.canDetachTab(tabID) {
		return
	}
	c.deps.Notepad.Flush()
	newWinID, ok := c.deps.Notepad.DetachTab(tabID)
	if !ok {
		return
	}
	if c.splitTabIDSig.Peek() == tabID {
		c.closeSplitPane()
	}
	c.refreshFromServiceSync()

	var pos *mygo.Point
	if b, ok := c.screenBounds(); ok {
		if dropWX != 0 || dropWY != 0 {
			pos = &mygo.Point{
				X: b.X + int(dropWX) - 180,
				Y: b.Y + int(dropWY) - 18,
			}
		} else {
			pos = &mygo.Point{X: b.X + 36, Y: b.Y + 36}
		}
	}

	if c.deps.OpenDetachedWindow != nil {
		c.deps.OpenDetachedWindow(newWinID, pos)
		return
	}
	openDetachedNotepadWindow(c.deps, newWinID, pos)
}

func (c *controller) reattachActiveWindowTabs() {
	if c.deps.Notepad == nil || c.windowID == "" {
		return
	}
	c.deps.Notepad.Flush()
	c.mu.Lock()
	tabs := append([]notepad.Tab(nil), c.tabs...)
	c.reattaching = true
	win := c.win
	c.mu.Unlock()
	for _, t := range tabs {
		c.deps.Notepad.ReattachTab(t.ID)
	}
	if win != nil && !win.IsDestroyed() {
		win.Close()
	}
}

func (c *controller) reattachSingleTab(tabID string) {
	if c.deps.Notepad == nil || c.windowID == "" {
		return
	}
	c.deps.Notepad.Flush()
	c.mu.Lock()
	remaining := len(c.tabs) - 1
	if remaining <= 0 {
		c.reattaching = true
	}
	win := c.win
	c.mu.Unlock()
	c.deps.Notepad.ReattachTab(tabID)
	if remaining <= 0 && win != nil && !win.IsDestroyed() {
		win.Close()
	}
}

func openDetachedNotepadWindow(deps Deps, windowID string, pos *mygo.Point) {
	content, bindWin, _, cleanup := NewDetachedView(deps, windowID)
	opts := mygo.WindowOptions{
		Title:             "Fancun 记事本",
		Content:           content,
		Width:             960,
		Height:            660,
		MinWidth:          640,
		MinHeight:         420,
		TitleBarStyle:     mygo.TitleBarHidden,
		TitleBarHeight:    34,
		HideWindowButtons: true,
		Position:          pos,
	}
	win := mygo.NewWindow(opts)
	if win == nil {
		cleanup()
		return
	}
	windowidentity.Apply(win, "notepad")
	// bindWin registers win.OnClose unsaved confirmation; cleanup runs strictly in OnClosed!
	bindWin(win)
	win.OnClosed(cleanup)
	win.Show()
	win.Focus()
}

func (c *controller) buildTabContextMenu(tabID string, m *ui.Menu) {
	c.mu.Lock()
	var target notepad.Tab
	found := false
	tabIdx := -1
	tabCount := len(c.tabs)
	hasRightUnpinned := false
	hasOtherUnpinned := false
	for i := range c.tabs {
		if c.tabs[i].ID == tabID {
			target = c.tabs[i]
			found = true
			tabIdx = i
			break
		}
	}
	if found {
		for i, t := range c.tabs {
			if t.ID != target.ID && !t.Pinned {
				hasOtherUnpinned = true
				if i > tabIdx {
					hasRightUnpinned = true
				}
			}
		}
	}
	c.mu.Unlock()
	if !found {
		return
	}

	pinLabel := "固定标签页"
	if target.Pinned {
		pinLabel = "取消固定"
	}
	m.Item(pinLabel).OnClick(func() { c.togglePinTab(target.ID) })

	if c.splitTabIDSig.Peek() == target.ID {
		m.Item("关闭分栏").OnClick(c.closeSplitPane)
	} else {
		m.Item("在右侧分栏显示").OnClick(func() { c.openSplitWithTab(target.ID, false) })
		m.Item("在左侧分栏显示").OnClick(func() { c.openSplitWithTab(target.ID, true) })
	}

	if c.windowID == "" {
		m.Item("独立窗口打开").Disabled(!c.canDetachTab(target.ID)).OnClick(func() {
			c.detachTabToWindow(target.ID, 0, 0)
		})
	} else {
		m.Item("合回主窗口").OnClick(func() { c.reattachSingleTab(target.ID) })
		if tabCount > 1 {
			m.Item("拆分为新独立窗口").OnClick(func() { c.detachTabToWindow(target.ID, 0, 0) })
		}
	}

	m.Separator()

	m.Item("重命名...").OnClick(func() { c.openRenameModal(target) })
	m.Item("关闭标签页").Shortcut(ui.Cmd, ui.KeyW).Disabled(target.Pinned).OnClick(func() { c.closeTab(target.ID) })
	m.Item("关闭其他标签页").Disabled(!hasOtherUnpinned).OnClick(func() { c.closeOtherTabs(target.ID) })
	m.Item("关闭右侧标签页").Disabled(!hasRightUnpinned).OnClick(func() { c.closeTabsToRight(target.ID) })
}

// renderSplitContainer renders a resizable dual-pane split using native ui.SplitPercent
// where secondary panes share the exact same *editor.Buffer (zero content sync bugs!).
func (c *controller) renderSplitContainer(primaryTab, secondaryTab notepad.Tab, leftSide bool) {
	primaryFn := func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
			c.renderSingleTabView(primaryTab)
		})
	}
	secondaryFn := func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Background(npEditorBg)).Children(func() {
			c.renderSecondarySplitPane(secondaryTab)
		})
	}

	firstFn, secondFn := primaryFn, secondaryFn
	if leftSide {
		firstFn, secondFn = secondaryFn, primaryFn
	}

	ui.SplitPercent(c.splitPercentSig, firstFn, secondFn).
		Limits(ui.SplitLimits{FirstMin: 200, SecondMin: 200}).
		Reset(50).
		Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0))
}

func (c *controller) renderSecondarySplitPane(tab notepad.Tab) {
	tabID := tab.ID

	// Compact secondary pane header
	ui.Row().Style(
		s.Height(28),
		s.Padding(0, 8),
		s.Gap(6),
		s.Align(s.Center),
		s.Background(npChromeBg),
		s.NoShrink(true),
	).Children(func() {
		ui.Box().Style(
			s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
			s.Dynamic(func() s.Attr {
				if c.isTabDirtyByIDReactive(tabID) {
					return s.Background(npDirtyDot)
				}
				return s.Background(npCleanDot)
			}),
		)
		ui.Text(func() string {
			t, ok := c.tabMetaReactive(tabID)
			if !ok {
				return tab.Title
			}
			if t.Dirty {
				return "*" + t.Title
			}
			return t.Title
		}).Style(
			s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(npText),
			s.NoWrap(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
		)
		ui.Text(tab.Language.ShortLabel()).Style(
			s.FontSize(11), s.TextColor(npTextMuted), s.NoWrap(true), s.NoShrink(true),
		)

		npToolBtn(lucide.ArrowLeftRight(), "", false, c.swapSplitPanes)
		if c.canDetachTab(tabID) {
			npToolBtn(lucide.ExternalLink(), "", false, func() { c.detachTabToWindow(tabID, 0, 0) })
		}
		npToolBtn(lucide.X(), "", false, c.closeSplitPane)
	})
	npDividerH()

	if tab.Large {
		c.renderSecondaryLargePane(tab)
		return
	}

	// Shared-buffer dual-pane editor: second *editor.State pointing to the exact same *editor.Buffer!
	st := c.ensureSplitEditorState(tab)
	if st == nil {
		return
	}
	editor.View(st).Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
		s.MinWidth(0),
	)
}
