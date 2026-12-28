package notepadui

import (
	"math"
	"strconv"
	"sync"

	"fancun/internal/mygoui"
	"fancun/internal/notepad"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
)

// Process-wide registry of live Notepad controllers (main + detached windows)
// so tabs can be dragged seamlessly from a detached window right back into the main window (or vice versa).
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

type tabDragMode int

const (
	dragNone tabDragMode = iota
	dragReorder
	dragSplitLeft
	dragSplitRight
	dragDetach
	dragDockOther
)

type tabRectEntry struct {
	id     string
	index  int
	pinned bool
	rect   ui.Rect
}

type externalDropPreview struct {
	active     bool
	tabTitle   string
	mode       tabDragMode // dragReorder (tab bar), dragSplitLeft, dragSplitRight
	insertIdx  int
	insertX    float32
}

type tabDragState struct {
	tabID       string
	tabTitle    string
	tabPinned   bool
	startX      float32
	startY      float32
	curX        float32
	curY        float32
	active      bool
	mode        tabDragMode
	insertIdx   int
	insertX     float32
	hasInsert   bool
	dockTarget  *controller
	dockLocalX  float32
	dockLocalY  float32
	dockMode    tabDragMode
	dockIdx     int
	tabBarRect  ui.Rect
	rootRect    ui.Rect
	tabRects    []tabRectEntry
	extPreview  externalDropPreview
}

type tabContextMenuState struct {
	open  bool
	tabID string
	x     float32
	y     float32
}

type splitPaneState struct {
	tabID          string
	leftSide       bool // false = secondary on right, true = secondary on left
	content        string
	lastSyncedText string
	editorLines    ui.TextLines
	editorScroll   ui.ScrollState
	hlCache        highlightCache
	anchorRune     int
	caretRune      int
	largeList      ui.ListState
	largeSelLine   int
	ratio          float32 // primary width ratio when secondary on right (0.2..0.8)
	resizing       bool
	resizeStartX   float32
	resizeStartRat float32
}

func newSplitPaneState() splitPaneState {
	return splitPaneState{
		ratio: 0.5,
	}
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

func (c *controller) beginTabPress(tab notepad.Tab, wx, wy float32) {
	c.tabMenu.open = false
	c.clearDockPreview()
	c.tabDrag.tabID = tab.ID
	c.tabDrag.tabTitle = tab.Title
	if tab.Dirty {
		c.tabDrag.tabTitle = "*" + tab.Title
	}
	c.tabDrag.tabPinned = tab.Pinned
	c.tabDrag.startX = wx
	c.tabDrag.startY = wy
	c.tabDrag.curX = wx
	c.tabDrag.curY = wy
	c.tabDrag.active = false
	c.tabDrag.mode = dragNone
	c.tabDrag.hasInsert = false
	c.tabDrag.dockTarget = nil
}

func (c *controller) clearDockPreview() {
	if prev := c.tabDrag.dockTarget; prev != nil {
		prev.setExternalDropPreview(externalDropPreview{})
		c.tabDrag.dockTarget = nil
	}
}

func (c *controller) setExternalDropPreview(p externalDropPreview) {
	c.mu.Lock()
	prev := c.tabDrag.extPreview
	c.tabDrag.extPreview = p
	win := c.win
	c.mu.Unlock()
	if prev != p {
		mygoui.Invalidate(win)
	}
}

// computeInsertionSlot determines the drop index and visual vertical line X in the tab bar
// without mutating the tabs slice mid-drag (zero flicker).
func computeInsertionSlot(rects []tabRectEntry, draggedID string, pinned bool, wx float32, barLeft float32) (insertIdx int, insertX float32, ok bool) {
	if len(rects) == 0 {
		return 0, barLeft + 8, true
	}
	// Filter rects to the matching pinned/unpinned partition.
	var part []tabRectEntry
	for _, e := range rects {
		if e.pinned == pinned {
			part = append(part, e)
		}
	}
	if len(part) == 0 {
		// Appending into an empty partition (e.g. dropping an unpinned tab into a window with only pinned tabs).
		if pinned {
			return 0, rects[0].rect.X, true
		}
		last := rects[len(rects)-1]
		return last.index + 1, last.rect.X + last.rect.W + 1, true
	}

	// Find slot before the first tab in partition whose midpoint is right of wx.
	for _, e := range part {
		mid := e.rect.X + e.rect.W*0.5
		if wx < mid {
			return e.index, e.rect.X - 1, true
		}
	}
	last := part[len(part)-1]
	if draggedID != "" {
		return last.index, last.rect.X + last.rect.W + 1, true
	}
	return last.index + 1, last.rect.X + last.rect.W + 1, true
}

func (c *controller) computeExternalDropAt(tx, ty float32, tabTitle string, pinned bool) externalDropPreview {
	c.mu.Lock()
	bar := c.tabDrag.tabBarRect
	root := c.tabDrag.rootRect
	rects := append([]tabRectEntry(nil), c.tabDrag.tabRects...)
	c.mu.Unlock()

	winW := root.W
	if winW <= 0 {
		winW = 960
	}
	barBottom := bar.Y + bar.H + 24
	if bar.H <= 0 {
		barBottom = 132
	}

	if ty > barBottom {
		mode := dragSplitRight
		if tx < winW*0.5 {
			mode = dragSplitLeft
		}
		return externalDropPreview{
			active:   true,
			tabTitle: tabTitle,
			mode:     mode,
			insertIdx: -1,
		}
	}

	idx, ix, _ := computeInsertionSlot(rects, "", pinned, tx, bar.X)
	return externalDropPreview{
		active:    true,
		tabTitle:  tabTitle,
		mode:      dragReorder,
		insertIdx: idx,
		insertX:   ix,
	}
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

func (c *controller) updateTabDrag(wx, wy float32) {
	if c.tabDrag.tabID == "" {
		return
	}
	c.tabDrag.curX = wx
	c.tabDrag.curY = wy
	if !c.tabDrag.active {
		dx := wx - c.tabDrag.startX
		dy := wy - c.tabDrag.startY
		if math.Hypot(float64(dx), float64(dy)) < 7 {
			return
		}
		c.tabDrag.active = true
	}

	root := c.tabDrag.rootRect
	bar := c.tabDrag.tabBarRect
	winW := root.W
	winH := root.H
	if winW <= 0 {
		winW = 1080
	}
	if winH <= 0 {
		winH = 720
	}

	outsideWindow := wx < 0 || wx > winW || wy < 0 || wy > winH

	// 1. Check if cursor is over ANOTHER Notepad window (enables dragging detached tabs right back into main window!)
	if outsideWindow {
		if target, tx, ty := c.findDockTarget(wx, wy); target != nil {
			if c.tabDrag.dockTarget != nil && c.tabDrag.dockTarget != target {
				c.tabDrag.dockTarget.setExternalDropPreview(externalDropPreview{})
			}
			preview := target.computeExternalDropAt(tx, ty, c.tabDrag.tabTitle, c.tabDrag.tabPinned)
			target.setExternalDropPreview(preview)
			c.tabDrag.dockTarget = target
			c.tabDrag.dockLocalX = tx
			c.tabDrag.dockLocalY = ty
			c.tabDrag.dockMode = preview.mode
			c.tabDrag.dockIdx = preview.insertIdx
			c.tabDrag.mode = dragDockOther
			c.tabDrag.hasInsert = false
			return
		}
	}
	c.clearDockPreview()

	// 2. Strict tear-off threshold: cursor MUST leave the entire window rectangle by > 36px on any side!
	// Never triggers accidentally while cursor is anywhere inside the window.
	const tearMargin float32 = 36
	if wx < -tearMargin || wx > winW+tearMargin || wy < -tearMargin || wy > winH+tearMargin {
		if c.canDetachTab(c.tabDrag.tabID) {
			c.tabDrag.mode = dragDetach
			c.tabDrag.hasInsert = false
			return
		}
	}

	// 3. Inside editor area below the tab bar -> drag-to-split (left or right half)
	barBottom := bar.Y + bar.H + 24
	if bar.H <= 0 {
		barBottom = 132
	}
	if wy > barBottom && wy <= winH+tearMargin && wx >= -tearMargin && wx <= winW+tearMargin {
		if wx < winW*0.5 {
			c.tabDrag.mode = dragSplitLeft
		} else {
			c.tabDrag.mode = dragSplitRight
		}
		c.tabDrag.hasInsert = false
		return
	}

	// 4. Inside tab bar / upper chrome -> static insertion indicator (NO mid-drag shuffling -> zero flicker!)
	c.tabDrag.mode = dragReorder
	idx, ix, ok := computeInsertionSlot(c.tabDrag.tabRects, c.tabDrag.tabID, c.tabDrag.tabPinned, wx, bar.X)
	c.tabDrag.insertIdx = idx
	c.tabDrag.insertX = ix
	c.tabDrag.hasInsert = ok
}

func (c *controller) finishTabDrag(canceled bool) {
	tabID := c.tabDrag.tabID
	active := c.tabDrag.active
	mode := c.tabDrag.mode
	wx := c.tabDrag.curX
	wy := c.tabDrag.curY
	insertIdx := c.tabDrag.insertIdx
	hasInsert := c.tabDrag.hasInsert
	dockTarget := c.tabDrag.dockTarget
	dockMode := c.tabDrag.dockMode
	dockIdx := c.tabDrag.dockIdx

	c.clearDockPreview()
	c.tabDrag.tabID = ""
	c.tabDrag.active = false
	c.tabDrag.mode = dragNone
	c.tabDrag.hasInsert = false

	if canceled || !active || tabID == "" {
		return
	}

	switch mode {
	case dragReorder:
		if hasInsert && c.deps.Notepad != nil {
			// Adjust target index when moving a tab to the right of its current slot.
			curIdx := -1
			for _, e := range c.tabDrag.tabRects {
				if e.id == tabID {
					curIdx = e.index
					break
				}
			}
			target := insertIdx
			if curIdx >= 0 && target > curIdx && target > 0 {
				// insertIdx before a later element corresponds to slot target-1 after removing curIdx,
				// unless we're dropping after the very last element in the partition.
				lastInPart := curIdx
				for _, e := range c.tabDrag.tabRects {
					if e.pinned == c.tabDrag.tabPinned && e.index > lastInPart {
						lastInPart = e.index
					}
				}
				if target <= lastInPart && wx < c.tabDrag.tabRects[lastInPart].rect.X+c.tabDrag.tabRects[lastInPart].rect.W*0.5 {
					target--
				}
			}
			if curIdx >= 0 && target != curIdx {
				if c.deps.Notepad.MoveTab(tabID, target) {
					c.refreshFromService()
				}
			}
		}

	case dragSplitLeft:
		c.openSplitWithTab(tabID, true)

	case dragSplitRight:
		c.openSplitWithTab(tabID, false)

	case dragDockOther:
		if dockTarget != nil && c.deps.Notepad != nil {
			c.dockTabIntoTarget(tabID, dockTarget, dockMode, dockIdx)
		}

	case dragDetach:
		c.detachTabToWindow(tabID, wx, wy)
	}
}

func (c *controller) dockTabIntoTarget(tabID string, target *controller, dockMode tabDragMode, dockIdx int) {
	if c.deps.Notepad == nil || target == nil {
		return
	}
	c.deps.Notepad.Flush()
	if c.split.tabID == tabID {
		c.closeSplitPane()
	}

	// If this detached window has only this tab left, mark reattaching so cleanup won't close the tab.
	c.mu.Lock()
	closingSelf := c.windowID != "" && len(c.tabs) <= 1
	if closingSelf {
		c.reattaching = true
	}
	srcWin := c.win
	c.mu.Unlock()

	if !c.deps.Notepad.MoveTabToWindow(tabID, target.windowID, dockIdx) {
		return
	}
	target.mu.Lock()
	if target.windowID != "" {
		target.activeTabID = tabID
	}
	targetWin := target.win
	target.mu.Unlock()

	target.refreshFromService()
	if dockMode == dragSplitLeft {
		target.openSplitWithTab(tabID, true)
	} else if dockMode == dragSplitRight {
		target.openSplitWithTab(tabID, false)
	}
	if targetWin != nil && !targetWin.IsDestroyed() {
		targetWin.Show()
		targetWin.Focus()
	}
	if closingSelf && srcWin != nil && !srcWin.IsDestroyed() {
		srcWin.Close()
		return
	}
	c.refreshFromService()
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
		c.refreshFromService()
		if updated.Pinned {
			c.toasts.Info(c.currentWindow(), "已固定标签页「"+updated.Title+"」")
		} else {
			c.toasts.Info(c.currentWindow(), "已取消固定「"+updated.Title+"」")
		}
	}
}

func (c *controller) openSplitWithTab(tabID string, leftSide bool) {
	c.mu.Lock()
	var target *notepad.Tab
	var fallbackPrimary string
	for i := range c.tabs {
		if c.tabs[i].ID == tabID {
			t := c.tabs[i]
			target = &t
		} else if fallbackPrimary == "" {
			fallbackPrimary = c.tabs[i].ID
		}
	}
	activeID := c.activeTabID
	c.mu.Unlock()
	if target == nil {
		return
	}

	// If dragging the currently active tab into split, switch primary to a neighbor so both panes show distinct files.
	if activeID == tabID && fallbackPrimary != "" {
		c.selectTab(fallbackPrimary)
	}

	c.split.tabID = target.ID
	c.split.leftSide = leftSide
	c.split.content = target.Content
	c.split.lastSyncedText = target.Content
	c.split.anchorRune = target.CaretRune
	c.split.caretRune = target.CaretRune
	c.split.largeList = ui.ListState{}
	c.split.largeSelLine = target.ScrollLine
	if c.split.ratio < 0.2 || c.split.ratio > 0.8 {
		c.split.ratio = 0.5
	}
	mygoui.Invalidate(c.currentWindow())
}

func (c *controller) closeSplitPane() {
	if c.split.tabID == "" {
		return
	}
	c.split.tabID = ""
	c.split.content = ""
	c.split.lastSyncedText = ""
	mygoui.Invalidate(c.currentWindow())
}

func (c *controller) swapSplitPanes() {
	if c.split.tabID == "" {
		return
	}
	c.split.leftSide = !c.split.leftSide
	mygoui.Invalidate(c.currentWindow())
}

func (c *controller) splitTabCopy() (notepad.Tab, bool) {
	if c.split.tabID == "" {
		return notepad.Tab{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.tabs {
		if c.tabs[i].ID == c.split.tabID {
			return c.tabs[i], true
		}
	}
	return notepad.Tab{}, false
}

func (c *controller) syncSplitStateAfterRefresh() {
	if c.split.tabID == "" {
		return
	}
	tab, ok := c.splitTabCopy()
	if !ok {
		c.split.tabID = ""
		c.split.content = ""
		c.split.lastSyncedText = ""
		return
	}
	if tab.Content != c.split.lastSyncedText {
		c.split.content = tab.Content
		c.split.lastSyncedText = tab.Content
	}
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
	if c.split.tabID == tabID {
		c.closeSplitPane()
	}
	c.refreshFromService()

	// Compute desired screen position near where the user released the tab.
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
	bindWin(win)
	win.OnClose(func(*mygo.CloseEvent) {
		cleanup()
	})
	win.Show()
	win.Focus()
}

func (c *controller) openTabContextMenu(tabID string, wx, wy float32) {
	c.closeAllMenuPopovers()
	c.tabMenu = tabContextMenuState{
		open:  true,
		tabID: tabID,
		x:     wx,
		y:     wy,
	}
	mygoui.Invalidate(c.currentWindow())
}

func (c *controller) renderTabContextMenu(ctx *ui.Context, pal *notepadPalette) {
	if !c.tabMenu.open {
		return
	}
	c.mu.Lock()
	var target notepad.Tab
	found := false
	tabIdx := -1
	tabCount := len(c.tabs)
	for i := range c.tabs {
		if c.tabs[i].ID == c.tabMenu.tabID {
			target = c.tabs[i]
			found = true
			tabIdx = i
			break
		}
	}
	c.mu.Unlock()
	if !found {
		c.tabMenu.open = false
		return
	}

	// Click-outside transparent backdrop
	backdrop := ui.Box(ctx).
		Absolute().
		Top(0).Left(0).Right(0).Bottom(0)
	backdrop.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown {
			c.tabMenu.open = false
			return true
		}
		return false
	})

	menuW := float32(196)
	mx := c.tabMenu.x
	my := c.tabMenu.y
	if c.tabDrag.rootRect.W > 0 && mx+menuW > c.tabDrag.rootRect.W-8 {
		mx = max(8, c.tabDrag.rootRect.W-menuW-8)
	}
	if my < 36 {
		my = 36
	}

	isSplitTarget := c.split.tabID == target.ID
	hasRightUnpinned := false
	hasOtherUnpinned := false
	c.mu.Lock()
	for i, t := range c.tabs {
		if t.ID != target.ID && !t.Pinned {
			hasOtherUnpinned = true
			if i > tabIdx {
				hasRightUnpinned = true
			}
		}
	}
	c.mu.Unlock()

	ui.Column(ctx).
		Absolute().
		Left(mx).
		Top(my).
		Width(menuW).
		Padding(4).
		Gap(1).
		Radius(6).
		Background(pal.editorBg).
		Border(1, pal.border).
		Children(func() {
			pinLabel := "固定标签页"
			if target.Pinned {
				pinLabel = "取消固定"
			}
			if menuActionRow(ctx, pal, pinLabel, "", false).Clicked() {
				c.tabMenu.open = false
				c.togglePinTab(target.ID)
			}

			if isSplitTarget {
				if menuActionRow(ctx, pal, "关闭分栏", "", false).Clicked() {
					c.tabMenu.open = false
					c.closeSplitPane()
				}
			} else {
				if menuActionRow(ctx, pal, "在右侧分栏显示", "", false).Clicked() {
					c.tabMenu.open = false
					c.openSplitWithTab(target.ID, false)
				}
				if menuActionRow(ctx, pal, "在左侧分栏显示", "", false).Clicked() {
					c.tabMenu.open = false
					c.openSplitWithTab(target.ID, true)
				}
			}

			if c.windowID == "" {
				if menuActionRow(ctx, pal, "独立窗口打开", "", !c.canDetachTab(target.ID)).Clicked() && c.canDetachTab(target.ID) {
					c.tabMenu.open = false
					c.detachTabToWindow(target.ID, 0, 0)
				}
			} else {
				if menuActionRow(ctx, pal, "合回主窗口", "", false).Clicked() {
					c.tabMenu.open = false
					c.reattachSingleTab(target.ID)
				}
				if tabCount > 1 {
					if menuActionRow(ctx, pal, "拆分为新独立窗口", "", false).Clicked() {
						c.tabMenu.open = false
						c.detachTabToWindow(target.ID, 0, 0)
					}
				}
			}

			menuSeparator(ctx, pal)

			if menuActionRow(ctx, pal, "重命名...", "", false).Clicked() {
				c.tabMenu.open = false
				c.openRenameModal(target)
			}
			if menuActionRow(ctx, pal, "关闭标签页", "Ctrl+W", target.Pinned).Clicked() && !target.Pinned {
				c.tabMenu.open = false
				c.closeTab(target.ID)
			}
			if menuActionRow(ctx, pal, "关闭其他标签页", "", !hasOtherUnpinned).Clicked() && hasOtherUnpinned {
				c.tabMenu.open = false
				if c.deps.Notepad != nil {
					c.deps.Notepad.CloseOtherTabs(target.ID)
					c.refreshFromService()
				}
			}
			if menuActionRow(ctx, pal, "关闭右侧标签页", "", !hasRightUnpinned).Clicked() && hasRightUnpinned {
				c.tabMenu.open = false
				if c.deps.Notepad != nil {
					c.deps.Notepad.CloseTabsToRight(target.ID)
					c.refreshFromService()
				}
			}
		})
}

func (c *controller) renderTabDragOverlay(ctx *ui.Context, pal *notepadPalette) {
	root := c.tabDrag.rootRect
	winW := root.W
	winH := root.H
	if winW <= 0 {
		winW = 1080
	}
	if winH <= 0 {
		winH = 720
	}
	bar := c.tabDrag.tabBarRect
	barTop := bar.Y
	barH := bar.H
	if barH <= 0 {
		barTop = 74
		barH = 35
	}
	editorTop := barTop + barH + 1
	editorBottom := float32(29)

	// External incoming dock preview (when dragging a tab from another Notepad window over THIS window!)
	c.mu.Lock()
	ext := c.tabDrag.extPreview
	c.mu.Unlock()
	if ext.active {
		if ext.mode == dragReorder {
			ix := min(max(4, ext.insertX), max(4, winW-8))
			ui.Box(ctx).
				Absolute().
				Left(ix).
				Top(barTop + 3).
				Width(2.5).
				Height(barH - 6).
				Radius(2).
				Background(pal.synLink).
				PassThrough()
			ui.Row(ctx).
				Absolute().
				Left(min(max(12, ix-70), max(12, winW-220))).
				Top(barTop + barH + 6).
				Padding(5, 10).
				Gap(6).
				Radius(6).
				Background(pal.editorBg).
				Border(1.5, pal.synLink).
				AlignItems(ui.Center).
				PassThrough().
				Children(func() {
					ui.Icon(ctx, lucide.Merge()).Size(13, 13).TextColor(pal.synLink).PassThrough()
					ui.Text(ctx, "松开以合入此窗口 · "+ext.tabTitle).FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine().PassThrough()
				})
		} else if ext.mode == dragSplitLeft || ext.mode == dragSplitRight {
			renderSplitDropZone(ctx, pal, winW, editorTop, editorBottom, ext.mode == dragSplitRight, "松开以合入并在右侧分栏显示", "松开以合入并在左侧分栏显示")
		}
		return
	}

	if !c.tabDrag.active || c.tabDrag.tabID == "" {
		return
	}

	// Reorder insertion bar inside tab bar (zero tab shuffling -> zero flicker)
	if c.tabDrag.mode == dragReorder && c.tabDrag.hasInsert {
		ix := min(max(4, c.tabDrag.insertX), max(4, winW-8))
		ui.Box(ctx).
			Absolute().
			Left(ix).
			Top(barTop + 3).
			Width(2.5).
			Height(barH - 6).
			Radius(2).
			Background(pal.synLink).
			PassThrough()
	}

	// Split drop zone preview highlight
	if c.tabDrag.mode == dragSplitLeft || c.tabDrag.mode == dragSplitRight {
		renderSplitDropZone(ctx, pal, winW, editorTop, editorBottom, c.tabDrag.mode == dragSplitRight, "松开以在右侧分栏显示", "松开以在左侧分栏显示")
	}

	// Floating ghost chip following pointer
	badgeLabel := c.tabDrag.tabTitle
	var badgeIcon *ui.SVG
	switch c.tabDrag.mode {
	case dragDetach:
		badgeIcon = lucide.ExternalLink()
		badgeLabel = "松开以独立窗口打开 · " + c.tabDrag.tabTitle
	case dragDockOther:
		badgeIcon = lucide.Merge()
		badgeLabel = "松开以移入目标窗口 · " + c.tabDrag.tabTitle
	}
	gx := min(max(8, c.tabDrag.curX-48), max(8, winW-220))
	gy := min(max(38, c.tabDrag.curY-14), max(38, winH-44))
	ui.Row(ctx).
		Absolute().
		Left(gx).
		Top(gy).
		Padding(5, 10).
		Gap(6).
		Radius(6).
		Background(pal.editorBg).
		Border(1.5, pal.synLink).
		AlignItems(ui.Center).
		PassThrough().
		Children(func() {
			if badgeIcon != nil {
				ui.Icon(ctx, badgeIcon).Size(13, 13).TextColor(pal.synLink).PassThrough()
			}
			ui.Text(ctx, badgeLabel).
				FontSize(12).
				FontWeight(600).
				TextColor(pal.text).
				SingleLine().
				Ellipsis("…").
				MaxWidth(260).
				PassThrough()
		})
}

func renderSplitDropZone(ctx *ui.Context, pal *notepadPalette, winW, editorTop, editorBottom float32, right bool, rightHint, leftHint string) {
	halfW := winW * 0.5
	leftX := float32(0)
	hint := leftHint
	if right {
		leftX = halfW
		hint = rightHint
	}
	ui.Column(ctx).
		Absolute().
		Left(leftX + 6).
		Top(editorTop + 6).
		Width(max(120, halfW-12)).
		Bottom(editorBottom + 6).
		Radius(8).
		Background(ui.RGBA(0x09, 0x69, 0xDA, 0x22)).
		Border(2, pal.synLink).
		AlignItems(ui.Center).
		Justify(ui.Center).
		PassThrough().
		Children(func() {
			ui.Row(ctx).
				Padding(8, 14).
				Gap(8).
				Radius(6).
				Background(pal.editorBg).
				Border(1, pal.synLink).
				AlignItems(ui.Center).
				PassThrough().
				Children(func() {
					ui.Icon(ctx, lucide.Columns2()).Size(15, 15).TextColor(pal.synLink).PassThrough()
					ui.Text(ctx, hint).FontSize(12.5).FontWeight(600).TextColor(pal.text).SingleLine().PassThrough()
				})
		})
}

func (c *controller) renderSplitContainer(ctx *ui.Context, pal *notepadPalette, primaryTab notepad.Tab, secondaryTab notepad.Tab) {
	ratio := c.split.ratio
	if ratio < 0.2 {
		ratio = 0.2
	}
	if ratio > 0.8 {
		ratio = 0.8
	}

	container := ui.Row(ctx).Grow(1).MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).AlignSelf(ui.Stretch)
	totalW := container.Bounds().W

	renderPrimary := func(grow float32) {
		ui.Row(ctx).Grow(grow).MinHeight(0).MinWidth(160).AlignItems(ui.Stretch).Children(func() {
			c.renderSingleTabView(ctx, pal, primaryTab)
		})
	}
	renderSecondary := func(grow float32) {
		ui.Column(ctx).Grow(grow).MinHeight(0).MinWidth(160).AlignSelf(ui.Stretch).Children(func() {
			c.renderSecondarySplitPane(ctx, pal, secondaryTab)
		})
	}
	renderSplitter := func() {
		splitter := ui.Box(ctx).
			Width(5).
			AlignSelf(ui.Stretch).
			Background(pal.chromeBg).
			AlignItems(ui.Center).
			Justify(ui.Center).
			Shrink(0).
			Cursor(ui.CursorResizeEW)
		if splitter.Hovered() || c.split.resizing {
			splitter.Background(pal.activeBg)
		}
		splitter.Children(func() {
			ui.Box(ctx).Width(1).FillHeight().Background(pal.border)
		})
		splitterX := splitter.Bounds().X
		splitter.HandleInput(func(ev ui.InputEvent) bool {
			origX := splitterX
			switch ev.Kind {
			case ui.InputPointerDown:
				if ev.Button == 0 {
					c.split.resizing = true
					c.split.resizeStartX = origX + ev.X
					c.split.resizeStartRat = c.split.ratio
					return true
				}
			case ui.InputPointerMove:
				if c.split.resizing && totalW > 200 {
					delta := (origX + ev.X) - c.split.resizeStartX
					next := c.split.resizeStartRat + delta/totalW
					if c.split.leftSide {
						next = c.split.resizeStartRat - delta/totalW
					}
					if next < 0.2 {
						next = 0.2
					}
					if next > 0.8 {
						next = 0.8
					}
					c.split.ratio = next
					return true
				}
			case ui.InputPointerUp:
				if c.split.resizing {
					c.split.resizing = false
					return true
				}
			}
			return false
		})
	}

	container.Children(func() {
		if c.split.leftSide {
			renderSecondary(1 - ratio)
			renderSplitter()
			renderPrimary(ratio)
		} else {
			renderPrimary(ratio)
			renderSplitter()
			renderSecondary(1 - ratio)
		}
	})
}

func (c *controller) renderSecondarySplitPane(ctx *ui.Context, pal *notepadPalette, tab notepad.Tab) {
	// Compact secondary pane header
	ui.Row(ctx).
		Height(28).
		Padding(0, 8).
		Gap(6).
		AlignItems(ui.Center).
		Background(pal.chromeBg).
		Shrink(0).
		Children(func() {
			dotCol := pal.cleanDot
			if tab.Dirty {
				dotCol = pal.dirtyDot
			}
			ui.Box(ctx).Width(6).Height(6).Radius(3).Background(dotCol).Shrink(0)
			title := tab.Title
			if tab.Dirty {
				title = "*" + title
			}
			ui.Text(ctx, title).FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			ui.Text(ctx, tab.Language.ShortLabel()).FontSize(11).TextColor(pal.textMuted).SingleLine().Shrink(0)

			if toolBtn(ctx, pal, lucide.ArrowLeftRight(), "", false).Clicked() {
				c.swapSplitPanes()
			}
			if c.canDetachTab(tab.ID) {
				if toolBtn(ctx, pal, lucide.ExternalLink(), "", false).Clicked() {
					c.detachTabToWindow(tab.ID, 0, 0)
				}
			}
			if toolBtn(ctx, pal, lucide.X(), "", false).Clicked() {
				c.closeSplitPane()
			}
		})
	notepadDividerH(ctx, pal)

	if tab.Large {
		doc := c.deps.Notepad.LargeDoc(tab.ID)
		c.renderSecondaryLargePane(ctx, pal, tab, doc)
		return
	}

	// Editable secondary monospace editor pane
	const (
		editorLineHeight float32 = 1.55
		editorPadTop     float32 = 10
		editorPadLeft    float32 = 12
		editorPadRight   float32 = 14
	)
	if c.split.content == "" && tab.Content != "" && c.split.lastSyncedText != tab.Content {
		c.split.content = tab.Content
		c.split.lastSyncedText = tab.Content
	}
	editorFontSize := c.currentFontSize()
	ranges, _ := c.split.hlCache.update(pal, c.split.content, tab.Language, "", false, 0)
	stats := notepad.ComputeStats(c.split.content, tab.EOL, c.split.anchorRune, c.split.caretRune)

	gutterWidth := float32(46)
	switch {
	case stats.Lines >= 10000:
		gutterWidth = 64
	case stats.Lines >= 1000:
		gutterWidth = 56
	case stats.Lines >= 100:
		gutterWidth = 50
	}

	ui.Row(ctx).Grow(1).MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).Background(pal.editorBg).Children(func() {
		gutter := ui.Box(ctx).
			Width(gutterWidth).
			FillHeight().
			Clip().
			Background(pal.chromeBg).
			Shrink(0)
		gutter.Children(func() {
			totalLines := c.split.editorLines.Count()
			if totalLines <= 0 {
				totalLines = stats.Lines
			}
			scrollY := c.split.editorScroll.Y
			first := c.split.editorLines.At(scrollY)
			if first < 0 {
				first = 0
			}
			last := c.split.editorLines.At(scrollY + 1400)
			if last < first {
				last = first
			}
			if last-first > 120 {
				last = first + 120
			}
			if last >= totalLines {
				last = totalLines - 1
			}
			for i := first; i <= last; i++ {
				top := c.split.editorLines.Top(i) - scrollY + editorPadTop
				if top < -24 || top > 1500 {
					continue
				}
				isCurrent := (i + 1) == stats.Line
				col := pal.lineNum
				weight := 400
				if isCurrent {
					col = pal.lineNumCur
					weight = 600
				}
				ui.Text(ctx, strconv.Itoa(i+1)).
					Absolute().
					Top(top).
					Right(10).
					Font("monospace").
					FontSize(editorFontSize).
					LineHeight(editorLineHeight).
					FontWeight(weight).
					TextColor(col).
					SingleLine()
			}
		})
		notepadDividerVFull(ctx, pal)

		ed := ui.TextAreaBase(ctx.Key("split-ed-"+tab.ID), &c.split.content).
			Grow(1).
			MinHeight(0).
			MinWidth(0).
			Padding(editorPadTop, editorPadRight, 24, editorPadLeft).
			Font("monospace").
			FontSize(editorFontSize).
			LineHeight(editorLineHeight).
			TextColor(pal.text).
			Background(pal.editorBg).
			TrackLines(&c.split.editorLines).
			TrackScroll(&c.split.editorScroll)

		if tab.WordWrap {
			ed.Wrap()
		} else {
			ed.NoWrap()
		}
		if len(ranges) > 0 {
			ed.TextRanges(ranges...)
		}

		var hoveredURL string
		if len(c.split.hlCache.urlMatches) > 0 {
			linkSegs := computeVisibleLinkSegments(
				ctx,
				c.split.content,
				c.split.hlCache.urlMatches,
				c.split.hlCache.lineStarts,
				&c.split.editorLines,
				c.split.editorScroll.X,
				c.split.editorScroll.Y,
				editorPadLeft,
				editorPadTop,
				editorFontSize,
				editorLineHeight,
				ed.Bounds().H,
			)
			if px, py, over := ed.PointerPosition(); over {
				hoveredURL = hitTestLinkSegments(linkSegs, px, py)
				if hoveredURL != "" {
					ed.Cursor(ui.CursorPointer)
				}
			}
			if len(linkSegs) > 0 {
				linkColor := pal.synLink
				activeHovered := hoveredURL
				ed.DrawOver(func(p *ui.Painter, r ui.Rect) {
					minX := r.X + editorPadLeft
					maxX := r.X + r.W - 2
					minY := r.Y + editorPadTop
					maxY := r.Y + r.H - 2
					for _, seg := range linkSegs {
						y := r.Y + seg.yLine
						if y < minY || y > maxY {
							continue
						}
						x0 := max(r.X+seg.x0, minX)
						x1 := min(r.X+seg.x1, maxX)
						if x1 <= x0 {
							continue
						}
						w := float32(1.0)
						if activeHovered != "" && seg.url == activeHovered {
							w = 1.4
						}
						p.Line(x0, y, x1, y, w, linkColor)
					}
				})
			}
		}

		anchor, caret := ed.TextAnchorCaret()
		c.split.anchorRune = anchor
		c.split.caretRune = caret

		if ed.DoubleClicked() {
			targetURL := hoveredURL
			if targetURL == "" {
				targetURL = notepad.ExtractURLAtRuneOffset(c.split.content, anchor, caret)
			}
			if targetURL != "" {
				c.openExternalURL(targetURL)
			}
		}

		if c.split.content != c.split.lastSyncedText {
			c.split.lastSyncedText = c.split.content
			c.syncActiveContent(tab.ID, c.split.content)
			if tab.ID == c.activeTabID {
				c.activeContent = c.split.content
				c.lastSyncedText = c.split.content
			}
		}
	})
}

func (c *controller) renderSecondaryLargePane(ctx *ui.Context, pal *notepadPalette, tab notepad.Tab, doc *notepad.LargeDoc) {
	if doc == nil {
		ui.Column(ctx).Grow(1).Padding(16).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(ctx, "无法打开大文件分栏视图").FontSize(13).TextColor(pal.dirtyDot)
		})
		return
	}
	lineCount := doc.LineCount()
	fontSize := c.currentFontSize()
	rowHeight := max(float32(20), fontSize*1.65)
	gutterWidth := float32(64)

	ui.List(ctx, &c.split.largeList, lineCount, func(rowIdx int) {
		lineText, _ := doc.LineText(rowIdx, true)
		isSel := rowIdx == c.split.largeSelLine
		row := ui.Row(ctx).Height(rowHeight).AlignItems(ui.Center).AlignSelf(ui.Stretch).Background(pal.editorBg)
		if isSel {
			row.Background(pal.chromeBg)
		}
		urls := notepad.FindURLRanges(lineText)
		row.Children(func() {
			ui.Row(ctx).
				Width(gutterWidth).
				FillHeight().
				Padding(0, 10, 0, 6).
				AlignItems(ui.Center).
				Justify(ui.End).
				Background(pal.chromeBg).
				Unselectable().
				Shrink(0).
				Children(func() {
					ui.Text(ctx, strconv.Itoa(rowIdx+1)).
						Font("monospace").
						FontSize(max(10, fontSize-1)).
						TextColor(pal.lineNum).
						SingleLine()
				})
			notepadDividerVFull(ctx, pal)
			spans := buildLargeLineSpans(pal, lineText, tab.Language, urls, nil, -1, rowIdx)
			ui.Row(ctx).Grow(1).MinWidth(0).FillHeight().Padding(0, 10).AlignItems(ui.Center).Clip().Children(func() {
				if len(spans) == 0 {
					ui.Text(ctx, " ").Font("monospace").FontSize(fontSize).SingleLine()
				} else if len(spans) == 1 && spans[0].Color == pal.text && spans[0].Weight == 0 && !spans[0].Underline {
					ui.Text(ctx, spans[0].Text).Font("monospace").FontSize(fontSize).TextColor(pal.text).SingleLine()
				} else {
					ui.RichText(ctx, spans...).Font("monospace").FontSize(fontSize).SingleLine()
				}
			})
		})
	}).Selectable().Grow(1).MinHeight(0).MinWidth(0).AlignSelf(ui.Stretch)
}
