package notepadui

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"fancun/internal/mygoui"
	"fancun/internal/notepad"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/markdown"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

type Deps struct {
	Notepad            *notepad.Service
	CopyText           func(string) bool
	OpenURL            func(string) error
	OpenPath           func(string) error
	OpenDetachedWindow func(windowID string, pos *mygo.Point)
	WindowBounds       func(windowID string) (mygo.Rectangle, bool)
}

type controller struct {
	deps Deps

	mu          sync.Mutex
	win         *mygo.Window
	stop        bool
	maximized   bool
	windowID    string
	reattaching bool
	unsubChange func()

	// Active UI-bound state (stable addresses across frames)
	tabs            []notepad.Tab
	activeTabID     string
	recentFiles     []notepad.RecentFile
	activeContent   string
	lastSyncedText  string
	fontSize        float32
	theme           notepad.Theme
	defaultWordWrap bool
	defaultEOL      notepad.EOL
	canReopenClosed bool

	// Editor tracking
	editorLines  ui.TextLines
	editorScroll ui.ScrollState
	anchorRune   int
	caretRune    int
	pendingSel   bool
	pendingStart int
	pendingEnd   int

	// Syntax + URL + Find highlight cache
	hlCache highlightCache

	// Cached document/caret stats (avoids recomputing rune offsets every static frame)
	statsText   string
	statsEOL    notepad.EOL
	statsAnchor int
	statsCaret  int
	statsValid  bool
	statsCached notepad.Stats

	// Find bar state
	findOpen          bool
	findQuery         string
	findCaseSensitive bool
	findActiveIndex   int
	focusFindNext     bool

	// Popover & modal open flags
	recentPopoverOpen   bool
	encodingPopoverOpen bool
	langPopoverOpen     bool
	menuFileOpen        bool
	menuEditOpen        bool
	menuSearchOpen      bool
	menuEncodingOpen    bool
	menuLangOpen        bool
	settingsModalOpen   bool
	renameModalOpen     bool
	renameTabID         string
	renameDraft         string
	focusRenameNext     bool
	assocStatus         notepad.ShellIntegrationStatus
	assocStatusLoaded   bool

	// Collapsible JSON tree state
	jsonTree jsonTreeState

	// Virtualized large-file mmap viewer state
	large largeViewState

	// Tab drag (reorder / split / detach), horizontal wheel scroll, context menu, and dual-pane split editor
	tabScroll   ui.ScrollState
	tabStripBox ui.Rect
	tabDrag     tabDragState
	tabMenu     tabContextMenuState
	split       splitPaneState

	toasts mygoui.ToastQueue
}

// NewView builds the native Fancun Notepad tool window.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	return NewDetachedView(deps, "")
}

// NewDetachedView builds a Notepad view scoped to windowID ("" for the main window).
func NewDetachedView(deps Deps, windowID string) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	ctrl := newControllerWithWindow(deps, windowID)
	content = ui.View(ctrl.render)
	bindWindow = func(w *mygo.Window) {
		ctrl.mu.Lock()
		if !ctrl.stop {
			ctrl.win = w
		}
		ctrl.mu.Unlock()
		if w != nil {
			ctrl.setMaximized(w.IsMaximized())
			w.OnMaximize(func() {
				ctrl.setMaximized(true)
			})
			w.OnUnmaximize(func() {
				ctrl.setMaximized(false)
			})
			w.OnFileDrop(func(e *mygo.FileDropEvent) {
				if e != nil && len(e.Paths) > 0 {
					ctrl.handleDroppedFiles(e.Paths)
				}
			})
		}
		ctrl.updateWindowTitle()
	}
	refresh = ctrl.refreshFromService
	cleanup = ctrl.cleanup
	return content, bindWindow, refresh, cleanup
}

func newController(deps Deps) *controller {
	return newControllerWithWindow(deps, "")
}

func newControllerWithWindow(deps Deps, windowID string) *controller {
	c := &controller{
		deps:     deps,
		windowID: windowID,
		fontSize: notepad.DefaultFontSize,
		theme:    notepad.ThemeGitHubLight,
		large:    newLargeViewState(),
		split:    newSplitPaneState(),
	}
	if deps.Notepad != nil {
		c.unsubChange = deps.Notepad.AddOnChange(func() {
			c.handleServiceChange()
		})
	}
	registerNotepadController(c)
	c.refreshFromService()
	return c
}

func (c *controller) currentWindow() *mygo.Window {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.win
}

func (c *controller) cleanup() {
	unregisterNotepadController(c)
	c.clearDockPreview()
	c.mu.Lock()
	c.stop = true
	c.win = nil
	unsub := c.unsubChange
	c.unsubChange = nil
	winID := c.windowID
	reattaching := c.reattaching
	if c.large.searchCancel != nil {
		c.large.searchCancel()
		c.large.searchCancel = nil
	}
	c.mu.Unlock()
	if unsub != nil {
		unsub()
	}
	if c.deps.Notepad != nil {
		c.deps.Notepad.Flush()
		if winID != "" && !reattaching {
			c.deps.Notepad.CloseWindowTabs(winID)
		}
	}
}

func (c *controller) refreshFromService() {
	if c.deps.Notepad == nil {
		return
	}
	snap := c.deps.Notepad.Snapshot()
	var filtered []notepad.Tab
	for _, t := range snap.Tabs {
		if t.WindowID == c.windowID {
			filtered = append(filtered, t)
		}
	}

	c.mu.Lock()
	c.tabs = filtered
	if c.windowID == "" {
		c.activeTabID = snap.ActiveTabID
	}
	// Ensure activeTabID belongs to this window's tabs.
	foundActive := false
	for i := range c.tabs {
		if c.tabs[i].ID == c.activeTabID {
			foundActive = true
			break
		}
	}
	if !foundActive {
		if len(c.tabs) > 0 {
			c.activeTabID = c.tabs[0].ID
		} else {
			c.activeTabID = ""
		}
	}
	c.recentFiles = snap.RecentFiles
	c.fontSize = notepad.ClampFontSize(snap.FontSize)
	c.theme = notepad.NormalizeTheme(snap.Theme)
	c.defaultWordWrap = snap.DefaultWordWrap
	c.defaultEOL = notepad.NormalizeEOL(snap.DefaultEOL)
	c.canReopenClosed = snap.CanReopenClosed
	active := c.activeTabLocked()
	if active != nil {
		c.activeContent = active.Content
		c.lastSyncedText = active.Content
		c.anchorRune = active.CaretRune
		c.caretRune = active.CaretRune
		c.pendingSel = true
		c.pendingStart = active.CaretRune
		c.pendingEnd = active.CaretRune
	} else {
		c.activeContent = ""
		c.lastSyncedText = ""
		c.anchorRune = 0
		c.caretRune = 0
	}
	win := c.win
	shouldCloseEmptyDetached := c.windowID != "" && len(c.tabs) == 0 && !c.stop
	c.mu.Unlock()

	c.syncSplitStateAfterRefresh()
	if shouldCloseEmptyDetached && win != nil && !win.IsDestroyed() {
		win.Close()
		return
	}
	c.updateWindowTitle()
	mygoui.Invalidate(win)
}

func (c *controller) activeTabLocked() *notepad.Tab {
	for i := range c.tabs {
		if c.tabs[i].ID == c.activeTabID {
			return &c.tabs[i]
		}
	}
	if len(c.tabs) > 0 {
		c.activeTabID = c.tabs[0].ID
		return &c.tabs[0]
	}
	return nil
}

func (c *controller) activeTabCopy() (notepad.Tab, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	tab := c.activeTabLocked()
	if tab == nil {
		return notepad.Tab{}, false
	}
	return *tab, true
}

func (c *controller) setMaximized(v bool) {
	c.mu.Lock()
	changed := c.maximized != v
	c.maximized = v
	win := c.win
	c.mu.Unlock()
	if changed {
		mygoui.Invalidate(win)
	}
}

func (c *controller) isMaximized() bool {
	c.mu.Lock()
	v := c.maximized
	c.mu.Unlock()
	return v
}

func (c *controller) windowTitleText() string {
	tab, ok := c.activeTabCopy()
	if !ok {
		return "Fancun 记事本"
	}
	prefix := ""
	if tab.Dirty {
		prefix = "*"
	}
	return fmt.Sprintf("%s%s - Fancun 记事本", prefix, tab.Title)
}

func (c *controller) updateWindowTitle() {
	win := c.currentWindow()
	if win == nil || win.IsDestroyed() {
		return
	}
	win.SetTitle(c.windowTitleText())
}

func (c *controller) render(ctx *ui.Context) {
	tk, pal := applyNotepadTheme(ctx, c.currentTheme())

	c.handleShortcuts(ctx)

	root := ui.Column(ctx).Fill().Background(pal.editorBg)
	c.tabDrag.rootRect = root.Bounds()
	root.HandleInput(c.handleInputEvent)
	dragOver := root.FileDragOver()
	if dropped := root.DroppedFiles(); len(dropped) > 0 {
		c.handleDroppedFiles(dropped)
	}
	root.Children(func() {
		c.renderTitleMenuBar(ctx, tk, pal)
		notepadDividerH(ctx, pal)
		c.renderToolbar(ctx, tk, pal)
		notepadDividerH(ctx, pal)
		c.renderTabBar(ctx, pal)
		notepadDividerH(ctx, pal)
		if c.findOpen {
			c.renderFindBar(ctx, tk, pal)
			notepadDividerH(ctx, pal)
		}
		if tab, ok := c.activeTabCopy(); ok && tab.Large && c.large.gotoOpen {
			c.renderLargeGotoBar(ctx, pal, c.ensureLargeState(tab))
			notepadDividerH(ctx, pal)
		}
		c.renderMainArea(ctx, pal)
		notepadDividerH(ctx, pal)
		c.renderStatusBar(ctx, tk, pal)
		if dragOver {
			c.renderDropOverlay(ctx, tk, pal)
		}
		c.renderTabDragOverlay(ctx, pal)
		c.renderTabContextMenu(ctx, pal)
		if c.settingsModalOpen {
			c.renderSettingsModal(ctx, tk, pal)
		}
		if c.renameModalOpen {
			c.renderRenameModal(ctx, tk, pal)
		}
		c.toasts.FlushAndRender(ctx)
	})
}

func (c *controller) handleInputEvent(ev ui.InputEvent) bool {
	if ev.Kind == ui.InputScroll && ev.Mods&ui.Ctrl != 0 && ev.DY != 0 {
		if ev.DY < 0 {
			c.adjustFontSize(1)
		} else {
			c.adjustFontSize(-1)
		}
		return true
	}
	if ev.Kind == ui.InputZoom && ev.Scale != 0 {
		if ev.Scale > 0 {
			c.adjustFontSize(1)
		} else {
			c.adjustFontSize(-1)
		}
		return true
	}
	return false
}

func (c *controller) handleShortcuts(ctx *ui.Context) {
	if ctx.Shortcut(ui.Ctrl, ui.KeyN) {
		c.createNewTab()
	}
	if ctx.Shortcut(ui.Ctrl, ui.KeyO) {
		c.openFileDialog()
	}
	if ctx.Shortcut(ui.Ctrl|ui.Alt, ui.KeyS) {
		c.saveActiveTabAsDialog()
	} else if ctx.Shortcut(ui.Ctrl|ui.Shift, ui.KeyS) {
		c.saveAllTabs()
	} else if ctx.Shortcut(ui.Ctrl, ui.KeyS) {
		c.saveActiveTab()
	}
	if ctx.Shortcut(ui.Ctrl|ui.Shift, ui.KeyW) {
		c.closeAllTabs()
	} else if ctx.Shortcut(ui.Ctrl, ui.KeyW) {
		c.closeTab(c.activeTabID)
	}
	if ctx.Shortcut(ui.Ctrl|ui.Shift, ui.KeyT) {
		c.reopenLastClosed()
	}
	if ctx.Shortcut(ui.Ctrl, ui.KeyF) {
		c.findOpen = true
		c.focusFindNext = true
	}
	if ctx.Shortcut(ui.Ctrl, ui.KeyEqual) {
		c.adjustFontSize(1)
	}
	if ctx.Shortcut(ui.Ctrl, ui.KeyMinus) {
		c.adjustFontSize(-1)
	}
	if ctx.Shortcut(ui.Ctrl, ui.Key0) {
		c.resetFontSize()
	}
	if ctx.Shortcut(ui.Ctrl, ui.KeyG) {
		if tab, ok := c.activeTabCopy(); ok && tab.Large {
			c.large.gotoOpen = true
			c.large.focusGotoNext = true
		}
	}
	if ctx.Shortcut(0, ui.KeyEscape) {
		c.closeAllMenuPopovers()
		c.tabMenu.open = false
		c.finishTabDrag(true)
		if c.settingsModalOpen {
			c.settingsModalOpen = false
		}
		if c.renameModalOpen {
			c.renameModalOpen = false
		}
		if c.findOpen {
			c.findOpen = false
		}
		if c.large.gotoOpen {
			c.large.gotoOpen = false
		}
		if c.large.editingLine >= 0 {
			c.large.editingLine = -1
			c.large.editDraft = ""
		}
	}
}

func (c *controller) renderTabBar(ctx *ui.Context, pal *notepadPalette) {
	c.mu.Lock()
	tabs := append([]notepad.Tab(nil), c.tabs...)
	activeID := c.activeTabID
	winID := c.windowID
	c.mu.Unlock()

	c.tabDrag.tabRects = c.tabDrag.tabRects[:0]

	tabBar := ui.Row(ctx).
		Height(35).
		Padding(4, 8, 0, 8).
		Gap(4).
		AlignItems(ui.Stretch).
		Background(pal.chromeBg).
		Shrink(0)
	barBounds := tabBar.Bounds()
	c.tabDrag.tabBarRect = barBounds

	// Fixed-origin HandleInput on tabBar:
	// - Vertical or horizontal mouse wheel scrolls the tab strip horizontally.
	// - Tab drag uses barBounds.X + ev.X (immutable origin -> ZERO coordinate jump / ZERO flicker).
	tabBar.HandleInput(func(ev ui.InputEvent) bool {
		wx := barBounds.X + ev.X
		wy := barBounds.Y + ev.Y
		switch ev.Kind {
		case ui.InputScroll:
			if ev.Mods&ui.Ctrl != 0 {
				return false
			}
			delta := ev.DX
			if delta == 0 {
				delta = ev.DY
			}
			if delta != 0 {
				if c.tabScroll.MaxX <= 0 {
					return false
				}
				nextX := c.tabScroll.X + delta
				if nextX < 0 {
					nextX = 0
				}
				if nextX > c.tabScroll.MaxX {
					nextX = c.tabScroll.MaxX
				}
				c.tabScroll.X = nextX
				return true
			}
		case ui.InputPointerDown:
			// Ignore presses outside the visible scrollable tab strip (e.g. '+' or '合回主窗口' buttons).
			if c.tabStripBox.W > 0 && (wx < c.tabStripBox.X || wx > c.tabStripBox.X+c.tabStripBox.W) {
				return false
			}
			// Locate which tab rect (if any) was pressed.
			for _, entry := range c.tabDrag.tabRects {
				r := entry.rect
				if r.W <= 0 || wx < r.X || wx > r.X+r.W || wy < r.Y || wy > r.Y+r.H {
					continue
				}
				var tabCopy notepad.Tab
				found := false
				for i := range tabs {
					if tabs[i].ID == entry.id {
						tabCopy = tabs[i]
						found = true
						break
					}
				}
				if !found {
					break
				}
				if ev.Button == 0 {
					// Leave the right-hand pin/close button (26px) to its own click handler.
					if r.W > 28 && wx >= r.X+r.W-26 {
						return false
					}
					c.beginTabPress(tabCopy, wx, wy)
					if tabCopy.ID != activeID {
						c.selectTab(tabCopy.ID)
					}
					return true
				}
				if ev.Button == 1 {
					c.openTabContextMenu(tabCopy.ID, wx, wy)
					return true
				}
				if ev.Button == 2 {
					if !tabCopy.Pinned {
						c.closeTab(tabCopy.ID)
					}
					return true
				}
			}
		case ui.InputPointerMove:
			if c.tabDrag.tabID != "" {
				c.updateTabDrag(wx, wy)
				return true
			}
		case ui.InputPointerUp:
			if c.tabDrag.tabID != "" {
				c.finishTabDrag(ev.Canceled)
				return true
			}
		}
		return false
	})

	tabBar.Children(func() {
		// Horizontally scrollable tab strip (mouse wheel scrolls left/right when tabs overflow)
		strip := ui.ScrollHorizontal(ctx).
			Grow(1).
			MinWidth(0).
			FillHeight().
			AlignItems(ui.Stretch).
			Gap(2).
			Scrollbars(false).
			TrackScroll(&c.tabScroll)
		c.tabStripBox = strip.Bounds()

		strip.Children(func() {
			sawPinned := false
			for idx, tab := range tabs {
				tab := tab
				tabIdx := idx
				if tab.Pinned {
					sawPinned = true
				} else if sawPinned {
					// Subtle separator between pinned tabs and unpinned tabs
					ui.Box(ctx).Width(1).Margin(6, 4, 6, 4).Background(pal.border).Shrink(0)
					sawPinned = false
				}

				isActive := tab.ID == activeID
				isSplit := tab.ID == c.split.tabID
				isDragging := c.tabDrag.active && c.tabDrag.tabID == tab.ID
				bg := pal.chromeBg
				textCol := pal.textMuted
				borderCol := ui.Transparent
				if isActive {
					bg = pal.editorBg
					textCol = pal.text
					borderCol = pal.border
				} else if isSplit {
					bg = pal.activeBg
					textCol = pal.text
					borderCol = pal.border
				}

				item := ui.Row(ctx.Key(tab.ID)).
					Padding(0, 8, 0, 10).
					Gap(6).
					AlignItems(ui.Center).
					Background(bg).
					Border(1, borderCol).
					Radius(6, 6, 0, 0).
					MaxWidth(210).
					Shrink(0).
					Cursor(ui.CursorPointer)
				if isDragging {
					item.Opacity(0.45).Cursor(ui.CursorGrabbing)
				} else if !isActive && !isSplit && item.Hovered() {
					item.Background(pal.hoverBg)
				}

				bounds := item.Bounds()
				c.tabDrag.tabRects = append(c.tabDrag.tabRects, tabRectEntry{
					id:     tab.ID,
					index:  tabIdx,
					pinned: tab.Pinned,
					rect:   bounds,
				})

				var closeClicked bool
				var pinClicked bool
				item.Children(func() {
					dotCol := pal.cleanDot
					if tab.Dirty {
						dotCol = pal.dirtyDot
					}
					ui.Box(ctx).Width(7).Height(7).Radius(4).Background(dotCol).Shrink(0)

					title := tab.Title
					if tab.Dirty {
						title = "*" + title
					}
					ui.Text(ctx, title).
						FontSize(12.5).
						FontWeight(boolWeight(isActive || isSplit, 600, 400)).
						TextColor(textCol).
						SingleLine().
						Ellipsis("…").
						Grow(1).
						MinWidth(0)

					if tab.Pinned {
						pinBtn := ui.Box(ctx).
							Width(18).
							Height(18).
							Radius(4).
							AlignItems(ui.Center).
							Justify(ui.Center).
							Shrink(0).
							Cursor(ui.CursorPointer)
						if pinBtn.Hovered() {
							pinBtn.Background(pal.hoverBg)
						}
						pinBtn.Children(func() {
							ui.Icon(ctx, lucide.Pin()).Size(12, 12).TextColor(pal.synLink)
						})
						if pinBtn.Clicked() {
							pinClicked = true
						}
					} else {
						closeBtn := ui.Box(ctx).
							Width(18).
							Height(18).
							Radius(4).
							AlignItems(ui.Center).
							Justify(ui.Center).
							Shrink(0).
							Cursor(ui.CursorPointer)
						if closeBtn.Hovered() {
							closeBtn.Background(pal.hoverBg)
						}
						closeBtn.Children(func() {
							ui.Icon(ctx, lucide.X()).Size(12, 12).TextColor(pal.textMuted)
						})
						if closeBtn.Clicked() {
							closeClicked = true
						}
					}
				})

				if pinClicked {
					c.togglePinTab(tab.ID)
				} else if closeClicked {
					c.closeTab(tab.ID)
				}
			}

			// Blank area spacer: double-click anywhere here creates a new tab (Notepad++ behavior)
			spacer := ui.Box(ctx).Grow(1).FillHeight().MinWidth(28)
			if spacer.DoubleClicked() {
				c.createNewTab()
			}
		})

		// Pinned right-hand actions: always visible even when tabs overflow horizontally
		ui.Row(ctx).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			addBtn := ui.Box(ctx).
				Width(26).
				Height(26).
				Radius(5).
				AlignItems(ui.Center).
				Justify(ui.Center).
				Shrink(0).
				Cursor(ui.CursorPointer)
			if addBtn.Hovered() {
				addBtn.Background(pal.hoverBg)
			}
			addBtn.Children(func() {
				ui.Icon(ctx, lucide.Plus()).Size(14, 14).TextColor(pal.textMuted)
			})
			if addBtn.Clicked() {
				c.createNewTab()
			}

			if winID != "" {
				if toolBtn(ctx, pal, lucide.Merge(), "合回主窗口", false).Clicked() {
					c.reattachActiveWindowTabs()
				}
			}
		})
	})
}

func (c *controller) renderToolbar(ctx *ui.Context, tk *theme.Tokens, pal *notepadPalette) {
	tab, ok := c.activeTabCopy()
	if !ok {
		return
	}

	ui.Row(ctx).
		Height(38).
		Padding(0, 10).
		Gap(4).
		AlignItems(ui.Center).
		Background(pal.editorBg).
		Shrink(0).
		Children(func() {
			if toolBtn(ctx, pal, lucide.FolderOpen(), "打开", false).Clicked() {
				c.openFileDialog()
			}

			recentAnchor := toolBtn(ctx, pal, lucide.History(), "最近", c.recentPopoverOpen)
			desktopMenuPopup(ctx, recentAnchor, &c.recentPopoverOpen, tk, pal, 340, 340, menuAnchorBottomLeft, func() {
				c.renderRecentPopover(ctx, pal)
			})

			if toolBtn(ctx, pal, lucide.Save(), "保存", false).Clicked() {
				c.saveActiveTab()
			}

			if toolBtn(ctx, pal, nil, "另存为", false).Clicked() {
				c.saveActiveTabAsDialog()
			}

			notepadDividerV(ctx, pal)

			if toolBtn(ctx, pal, lucide.Search(), "查找", c.findOpen).Clicked() {
				c.findOpen = !c.findOpen
				if c.findOpen {
					c.focusFindNext = true
				}
			}

			if tab.Large {
				doc := c.ensureLargeState(tab)
				if toolBtn(ctx, pal, nil, "跳行", c.large.gotoOpen).Clicked() {
					c.large.gotoOpen = !c.large.gotoOpen
					if c.large.gotoOpen {
						c.large.focusGotoNext = true
					}
				}
				if toolBtn(ctx, pal, nil, "编辑此行", c.large.editingLine >= 0).Clicked() {
					c.beginEditLargeLine(doc, c.large.selectedLine)
				}
				notepadDividerV(ctx, pal)
				badge := fmt.Sprintf("极速大文件 · %s", formatLargeSize(tab.FileSize))
				if doc != nil && !doc.IndexingDone() {
					badge += " · 索引中…"
				}
				ui.Row(ctx).Padding(2, 8).Radius(4).Background(pal.activeBg).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(ctx, badge).FontSize(11.5).FontWeight(500).TextColor(pal.synLink).SingleLine()
				})

				ui.Box(ctx).Grow(1)

				if toolBtn(ctx, pal, lucide.Copy(), "复制选中行", false).Clicked() {
					if doc != nil && c.deps.CopyText != nil {
						if line, _ := doc.LineText(c.large.selectedLine, false); c.deps.CopyText(line) {
							c.toasts.Success(c.currentWindow(), fmt.Sprintf("已复制第 %d 行", c.large.selectedLine+1))
						}
					}
				}
				return
			}

			if toolBtn(ctx, pal, lucide.WrapText(), "换行", tab.WordWrap).Clicked() {
				c.toggleWordWrap()
			}

			// Contextual actions for supported document types
			switch tab.Language {
			case notepad.LangJSON:
				notepadDividerV(ctx, pal)
				if toolBtn(ctx, pal, lucide.Braces(), "格式化", false).Clicked() {
					c.formatActiveJSON()
				}
				if toolBtn(ctx, pal, lucide.Minimize2(), "压缩", false).Clicked() {
					c.minifyActiveJSON()
				}
				if toolBtn(ctx, pal, lucide.Code(), "折叠树", tab.ViewMode == notepad.ViewTree).Clicked() {
					if tab.ViewMode == notepad.ViewTree {
						c.setActiveViewMode(notepad.ViewEdit)
					} else {
						c.setActiveViewMode(notepad.ViewTree)
					}
				}

			case notepad.LangMarkdown:
				notepadDividerV(ctx, pal)
				c.renderModeButton(ctx, pal, "编辑", tab.ViewMode == notepad.ViewEdit, func() { c.setActiveViewMode(notepad.ViewEdit) })
				c.renderModeButton(ctx, pal, "分栏", tab.ViewMode == notepad.ViewSplit, func() { c.setActiveViewMode(notepad.ViewSplit) })
				c.renderModeButton(ctx, pal, "预览", tab.ViewMode == notepad.ViewPreview, func() { c.setActiveViewMode(notepad.ViewPreview) })

			case notepad.LangHTML:
				notepadDividerV(ctx, pal)
				if toolBtn(ctx, pal, lucide.Globe(), "浏览器预览", false).Clicked() {
					c.previewActiveHTMLInBrowser()
				}

			case notepad.LangSQL:
				notepadDividerV(ctx, pal)
				if toolBtn(ctx, pal, lucide.Code(), "格式化", false).Clicked() {
					c.formatActiveSQL()
				}
				if toolBtn(ctx, pal, lucide.Minimize2(), "压缩", false).Clicked() {
					c.minifyActiveSQL()
				}

			case notepad.LangXML:
				notepadDividerV(ctx, pal)
				if toolBtn(ctx, pal, lucide.Code(), "格式化", false).Clicked() {
					c.formatActiveXML()
				}
				if toolBtn(ctx, pal, lucide.Minimize2(), "压缩", false).Clicked() {
					c.minifyActiveXML()
				}

			default:
				if mygoui.LooksLikeJSON(c.activeContent) {
					notepadDividerV(ctx, pal)
					if toolBtn(ctx, pal, lucide.Braces(), "格式化 JSON", false).Clicked() {
						c.formatActiveJSON()
					}
				} else if notepad.LooksLikeSQL(c.activeContent) {
					notepadDividerV(ctx, pal)
					if toolBtn(ctx, pal, lucide.Code(), "格式化 SQL", false).Clicked() {
						c.formatActiveSQL()
					}
				}
			}

			ui.Box(ctx).Grow(1)

			if toolBtn(ctx, pal, lucide.Copy(), "复制全部", false).Clicked() {
				if c.deps.CopyText != nil && c.deps.CopyText(c.activeContent) {
					c.toasts.Success(c.currentWindow(), "已复制全部文本")
				}
			}
		})
}

func toolBtn(ctx *ui.Context, pal *notepadPalette, icon *ui.SVG, label string, active bool) ui.Element {
	el := ui.Row(ctx).
		Height(26).
		Padding(0, 8).
		Gap(5).
		Radius(5).
		AlignItems(ui.Center).
		Shrink(0).
		Cursor(ui.CursorPointer)
	bg := ui.Transparent
	fg := pal.textMuted
	if active {
		bg = pal.activeBg
		fg = pal.synLink
	} else if el.Hovered() {
		bg = pal.hoverBg
		fg = pal.text
	}
	el.Background(bg)
	el.Children(func() {
		if icon != nil {
			ui.Icon(ctx, icon).Size(14, 14).TextColor(fg)
		}
		if label != "" {
			ui.Text(ctx, label).FontSize(12.5).FontWeight(boolWeight(active, 600, 500)).TextColor(fg).SingleLine()
		}
	})
	return el
}

func (c *controller) renderModeButton(ctx *ui.Context, pal *notepadPalette, label string, active bool, onClick func()) {
	if toolBtn(ctx, pal, nil, label, active).Clicked() {
		onClick()
	}
}

func (c *controller) renderFindBar(ctx *ui.Context, tk *theme.Tokens, pal *notepadPalette) {
	tab, _ := c.activeTabCopy()
	var countText string
	var onNext, onPrev func()

	if tab.Large {
		doc := c.ensureLargeState(tab)
		c.triggerLargeSearch(doc, c.findQuery, c.findCaseSensitive)
		c.mu.Lock()
		searching := c.large.searching
		mLen := len(c.large.matches)
		mIdx := c.large.activeMatch
		capped := c.large.searchCapped
		c.mu.Unlock()
		switch {
		case searching:
			countText = "搜索中…"
		case mLen > 0:
			if mIdx < 0 || mIdx >= mLen {
				mIdx = 0
			}
			if capped {
				countText = fmt.Sprintf("%d / %d+", mIdx+1, mLen)
			} else {
				countText = fmt.Sprintf("%d / %d", mIdx+1, mLen)
			}
		default:
			countText = "0 / 0"
		}
		onNext = func() { c.jumpLargeFindMatch(1) }
		onPrev = func() { c.jumpLargeFindMatch(-1) }
	} else {
		_, matches := c.hlCache.update(pal, c.activeContent, c.activeLanguage(), c.findQuery, c.findCaseSensitive, c.findActiveIndex)
		countText = "0 / 0"
		if len(matches) > 0 {
			idx := c.findActiveIndex
			if idx < 0 || idx >= len(matches) {
				idx = 0
			}
			countText = fmt.Sprintf("%d / %d", idx+1, len(matches))
		}
		onNext = func() { c.jumpFindMatch(1) }
		onPrev = func() { c.jumpFindMatch(-1) }
	}

	ui.Row(ctx).
		Height(38).
		Padding(0, 12).
		Gap(8).
		AlignItems(ui.Center).
		Background(pal.chromeBg).
		Shrink(0).
		Children(func() {
			inp := field.Input(ctx, &c.findQuery, field.InputProps{
				Placeholder: "查找内容… (Enter 下一个)",
				Size:        theme.Small,
				Prefix:      lucide.Search(),
			}).Width(260)
			if c.focusFindNext {
				inp.Focus()
				c.focusFindNext = false
			}
			if inp.Submitted() {
				onNext()
			}

			ui.Text(ctx, countText).Font("monospace").FontSize(12).TextColor(pal.textMuted).Width(86)

			if action.Button(ctx, "上一个", action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Default,
			}).Clicked() {
				onPrev()
			}
			if action.Button(ctx, "下一个", action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Default,
			}).Clicked() {
				onNext()
			}

			if toolBtn(ctx, pal, nil, "Aa", c.findCaseSensitive).Clicked() {
				c.findCaseSensitive = !c.findCaseSensitive
				c.findActiveIndex = 0
			}

			ui.Box(ctx).Grow(1)

			if toolBtn(ctx, pal, lucide.X(), "", false).Clicked() {
				c.findOpen = false
			}
		})
}

func (c *controller) renderMainArea(ctx *ui.Context, pal *notepadPalette) {
	tab, ok := c.activeTabCopy()
	if !ok {
		return
	}

	ui.Row(ctx).Grow(1).MinHeight(0).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
		if splitTab, hasSplit := c.splitTabCopy(); hasSplit {
			c.renderSplitContainer(ctx, pal, tab, splitTab)
			return
		}
		c.renderSingleTabView(ctx, pal, tab)
	})
}

func (c *controller) renderSingleTabView(ctx *ui.Context, pal *notepadPalette, tab notepad.Tab) {
	switch {
	case tab.Large:
		doc := c.ensureLargeState(tab)
		c.renderLargePane(ctx, pal, tab, doc)

	case tab.Language == notepad.LangJSON && tab.ViewMode == notepad.ViewTree:
		c.renderJSONTree(ctx, pal)

	case tab.Language == notepad.LangMarkdown && tab.ViewMode == notepad.ViewPreview:
		c.renderMarkdownPreview(ctx, pal)

	case tab.Language == notepad.LangMarkdown && tab.ViewMode == notepad.ViewSplit:
		ui.Row(ctx).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			c.renderEditorPane(ctx, pal, tab)
		})
		notepadDividerVFull(ctx, pal)
		ui.Row(ctx).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			c.renderMarkdownPreview(ctx, pal)
		})

	default:
		c.renderEditorPane(ctx, pal, tab)
	}
}

func (c *controller) renderEditorPane(ctx *ui.Context, pal *notepadPalette, tab notepad.Tab) {
	const (
		editorLineHeight float32 = 1.55
		editorPadTop     float32 = 10
		editorPadLeft    float32 = 12
		editorPadRight   float32 = 14
	)
	editorFontSize := c.currentFontSize()
	ranges, _ := c.hlCache.update(pal, c.activeContent, tab.Language, c.findQuery, c.findCaseSensitive, c.findActiveIndex)
	stats := c.currentStats(tab.EOL)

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
		// Synchronized virtualized line-number gutter (O(visible_lines))
		gutter := ui.Box(ctx).
			Width(gutterWidth).
			FillHeight().
			Clip().
			Background(pal.chromeBg).
			Shrink(0)
		gutter.Children(func() {
			totalLines := c.editorLines.Count()
			if totalLines <= 0 {
				totalLines = stats.Lines
			}
			scrollY := c.editorScroll.Y
			first := c.editorLines.At(scrollY)
			if first < 0 {
				first = 0
			}
			// Render visible window (~80 lines max, fast even on 100k-line files)
			last := c.editorLines.At(scrollY + 1400)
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
				top := c.editorLines.Top(i) - scrollY + editorPadTop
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
					LineHeight(1.55).
					FontWeight(weight).
					TextColor(col).
					SingleLine()
			}
		})
		notepadDividerVFull(ctx, pal)

		// Monospace text editor
		ed := ui.TextAreaBase(ctx, &c.activeContent).
			Grow(1).
			MinHeight(0).
			MinWidth(0).
			Padding(editorPadTop, editorPadRight, 24, editorPadLeft).
			Font("monospace").
			FontSize(editorFontSize).
			LineHeight(editorLineHeight).
			TextColor(pal.text).
			Background(pal.editorBg).
			TrackLines(&c.editorLines).
			TrackScroll(&c.editorScroll)

		if tab.WordWrap {
			ed.Wrap()
		} else {
			ed.NoWrap()
		}
		if len(ranges) > 0 {
			ed.TextRanges(ranges...)
		}
		if c.pendingSel {
			ed.SetTextSelection(c.pendingStart, c.pendingEnd)
			c.pendingSel = false
		}

		// Draw crisp underlines for visible URLs and switch cursor to pointing hand on hover.
		var hoveredURL string
		if len(c.hlCache.urlMatches) > 0 {
			viewH := ed.Bounds().H
			linkSegs := computeVisibleLinkSegments(
				ctx,
				c.activeContent,
				c.hlCache.urlMatches,
				c.hlCache.lineStarts,
				&c.editorLines,
				c.editorScroll.X,
				c.editorScroll.Y,
				editorPadLeft,
				editorPadTop,
				editorFontSize,
				editorLineHeight,
				viewH,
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
		if anchor != c.anchorRune || caret != c.caretRune {
			c.anchorRune = anchor
			c.caretRune = caret
			if c.deps.Notepad != nil {
				c.deps.Notepad.UpdateCursor(tab.ID, caret, c.editorScroll.Y)
			}
		}

		if ed.DoubleClicked() {
			targetURL := hoveredURL
			if targetURL == "" {
				targetURL = notepad.ExtractURLAtRuneOffset(c.activeContent, anchor, caret)
			}
			if targetURL != "" {
				c.openExternalURL(targetURL)
			}
		}

		if c.activeContent != c.lastSyncedText {
			c.lastSyncedText = c.activeContent
			c.syncActiveContent(tab.ID, c.activeContent)
		}
	})
}

func (c *controller) renderMarkdownPreview(ctx *ui.Context, pal *notepadPalette) {
	ui.Scroll(ctx).
		Grow(1).
		MinHeight(0).
		MinWidth(0).
		AlignSelf(ui.Stretch).
		Background(pal.editorBg).
		Padding(20, 28).
		Children(func() {
			if strings.TrimSpace(c.activeContent) == "" {
				ui.Text(ctx, "Markdown 预览区域 — 开始输入内容后将实时渲染").FontSize(13).TextColor(pal.textMuted)
				return
			}
			markdown.Markdown(ctx, c.activeContent, markdown.MarkdownProps{
				FontSize:              c.currentFontSize() + 1,
				LineHeight:            1.7,
				FullFeaturedCodeBlock: true,
				OnLink:                c.openExternalURL,
			})
		})
}

func (c *controller) renderStatusBar(ctx *ui.Context, tk *theme.Tokens, pal *notepadPalette) {
	tab, ok := c.activeTabCopy()
	if !ok {
		return
	}
	var lengthText, posText string
	if tab.Large {
		doc := c.ensureLargeState(tab)
		lines := 1
		indexingSuffix := ""
		var byteOff int64
		if doc != nil {
			lines = doc.LineCount()
			if !doc.IndexingDone() {
				indexingSuffix = "+"
			}
			byteOff = doc.LineByteOffset(c.large.selectedLine)
		}
		lengthText = fmt.Sprintf("length: %d   lines: %d%s", tab.FileSize, lines, indexingSuffix)
		posText = fmt.Sprintf("Ln: %d   Col: 1   Pos: %d", c.large.selectedLine+1, byteOff+1)
	} else {
		stats := c.currentStats(tab.EOL)
		lengthText = fmt.Sprintf("length: %d   lines: %d", stats.Length, stats.Lines)
		posText = fmt.Sprintf("Ln: %d   Col: %d   Pos: %d", stats.Line, stats.Col, stats.Pos)
		if stats.Selection > 0 {
			posText += fmt.Sprintf("   Sel: %d", stats.Selection)
		}
	}

	ui.Row(ctx).
		Height(28).
		Padding(0, 12).
		Gap(10).
		AlignItems(ui.Center).
		Background(pal.chromeBg).
		Shrink(0).
		Children(func() {
			// Document type selector (left, matching Notepad++)
			langBtn := statusPill(ctx, pal, tab.Language.Label())
			desktopMenuPopup(ctx, langBtn, &c.langPopoverOpen, tk, pal, 176, 360, menuAnchorTopLeft, func() {
				c.renderLanguageMenuItems(ctx, pal, tab.Language, &c.langPopoverOpen)
			})

			if tab.FilePath != "" {
				ui.Text(ctx, tab.FilePath).
					FontSize(11.5).
					TextColor(pal.textMuted).
					SingleLine().
					Ellipsis("…").
					Grow(1).
					MinWidth(0)
			} else {
				ui.Text(ctx, "自动存档").FontSize(11.5).TextColor(pal.lineNum).SingleLine()
				ui.Box(ctx).Grow(1)
			}

			// Length & lines
			ui.Text(ctx, lengthText).
				Font("monospace").
				FontSize(11.5).
				TextColor(pal.textMuted).
				SingleLine().
				Shrink(0)

			notepadDividerV(ctx, pal)

			// Ln / Col / Pos (+ Sel when selecting)
			ui.Text(ctx, posText).
				Font("monospace").
				FontSize(11.5).
				TextColor(pal.textMuted).
				SingleLine().
				Shrink(0)

			notepadDividerV(ctx, pal)

			// Clickable zoom percentage pill (click to reset to 100%)
			zoomPct := int((c.currentFontSize()/notepad.DefaultFontSize)*100 + 0.5)
			if statusPill(ctx, pal, fmt.Sprintf("%d%%", zoomPct)).Clicked() {
				c.resetFontSize()
			}

			notepadDividerV(ctx, pal)

			// Clickable EOL toggle
			eolBtn := statusPill(ctx, pal, tab.EOL.Label())
			if eolBtn.Clicked() {
				c.toggleEOL()
			}

			notepadDividerV(ctx, pal)

			// Clickable encoding popover (Convert / Reopen)
			encBtn := statusPill(ctx, pal, string(tab.Encoding))
			desktopMenuPopup(ctx, encBtn, &c.encodingPopoverOpen, tk, pal, 200, 420, menuAnchorTopRight, func() {
				c.renderEncodingMenuItems(ctx, pal, tab, &c.encodingPopoverOpen)
			})
		})
}

func statusPill(ctx *ui.Context, pal *notepadPalette, label string) ui.Element {
	el := ui.Row(ctx).
		Padding(2, 6).
		Radius(4).
		AlignItems(ui.Center).
		Shrink(0).
		Cursor(ui.CursorPointer)
	if el.Hovered() {
		el.Background(pal.hoverBg)
	}
	el.Children(func() {
		ui.Text(ctx, label).FontSize(11.5).TextColor(pal.textMuted).SingleLine()
	})
	return el
}

func (c *controller) renderRecentPopover(ctx *ui.Context, pal *notepadPalette) {
	c.mu.Lock()
	recent := append([]notepad.RecentFile(nil), c.recentFiles...)
	c.mu.Unlock()

	ui.Row(ctx).Padding(4, 8, 4, 8).AlignItems(ui.Center).Children(func() {
		ui.Text(ctx, "最近打开的文件").FontSize(11.5).FontWeight(600).TextColor(pal.textMuted).Grow(1)
		if len(recent) > 0 {
			if action.Button(ctx, "清空", action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Text,
			}).Clicked() {
				if c.deps.Notepad != nil {
					c.deps.Notepad.ClearRecentFiles()
					c.refreshFromService()
				}
				c.recentPopoverOpen = false
			}
		}
	})
	if len(recent) == 0 {
		ui.Text(ctx, "暂无最近打开记录").FontSize(12).TextColor(pal.textMuted).Padding(10, 8)
		return
	}
	for _, item := range recent {
		item := item
		row := ui.Column(ctx).Padding(5, 8).Gap(1).Radius(4).AlignSelf(ui.Stretch).Cursor(ui.CursorPointer)
		if row.Hovered() {
			row.Background(pal.hoverBg)
		}
		row.Children(func() {
			ui.Text(ctx, item.Title).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine().Ellipsis("…")
			ui.Text(ctx, item.Path).FontSize(11).TextColor(pal.textMuted).SingleLine().Ellipsis("…")
		})
		if row.Clicked() {
			c.recentPopoverOpen = false
			c.openFilePath(item.Path)
		}
	}
}

func (c *controller) refreshShellAssocStatus() {
	c.assocStatus = notepad.QueryShellIntegration()
	c.assocStatusLoaded = true
}

func (c *controller) renderDropOverlay(ctx *ui.Context, tk *theme.Tokens, pal *notepadPalette) {
	ui.Column(ctx).
		Absolute().
		Top(0).Left(0).Right(0).Bottom(0).
		Padding(24).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Background(tk.BgMask).
		Children(func() {
			ui.Column(ctx).
				Padding(28, 42).
				Gap(8).
				Radius(10).
				Background(pal.editorBg).
				Border(2, pal.synLink).
				AlignItems(ui.Center).
				Children(func() {
					ui.Icon(ctx, lucide.FolderOpen()).Size(28, 28).TextColor(pal.synLink)
					ui.Text(ctx, "松开以在 Fancun 记事本中打开").FontSize(15).FontWeight(600).TextColor(pal.text)
					ui.Text(ctx, "支持拖拽任意格式文件与百兆大文件").FontSize(12).TextColor(pal.textMuted)
				})
		})
}

func (c *controller) handleServiceChange() {
	if c.deps.Notepad == nil {
		return
	}
	snap := c.deps.Notepad.Snapshot()
	var filtered []notepad.Tab
	for _, t := range snap.Tabs {
		if t.WindowID == c.windowID {
			filtered = append(filtered, t)
		}
	}
	c.mu.Lock()
	needsRefresh := len(filtered) != len(c.tabs) || snap.Theme != c.theme || notepad.ClampFontSize(snap.FontSize) != c.fontSize
	if !needsRefresh && c.windowID == "" && snap.ActiveTabID != c.activeTabID {
		needsRefresh = true
	}
	if !needsRefresh {
		for i := range filtered {
			if filtered[i].ID != c.tabs[i].ID || filtered[i].Pinned != c.tabs[i].Pinned || filtered[i].Title != c.tabs[i].Title {
				needsRefresh = true
				break
			}
		}
	}
	win := c.win
	c.mu.Unlock()
	if needsRefresh {
		c.refreshFromService()
		return
	}
	mygoui.Invalidate(win)
}

func (c *controller) handleDroppedFiles(paths []string) {
	if c.deps.Notepad == nil || len(paths) == 0 {
		return
	}
	opened := 0
	skippedDirs := 0
	var lastErr string
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			skippedDirs++
			continue
		}
		if _, err := c.deps.Notepad.OpenFile(p); err != nil {
			lastErr = err.Error()
			continue
		}
		opened++
	}
	if opened > 0 {
		c.refreshFromService()
	}
	if lastErr != "" {
		c.toasts.Error(c.currentWindow(), "部分文件打开失败："+lastErr)
	} else if opened == 0 && skippedDirs > 0 {
		c.toasts.Warning(c.currentWindow(), "暂不支持直接打开文件夹，请拖入文件")
	}
}

func (c *controller) currentStats(eol notepad.EOL) notepad.Stats {
	if c.statsValid && c.statsText == c.activeContent && c.statsEOL == eol && c.statsAnchor == c.anchorRune && c.statsCaret == c.caretRune {
		return c.statsCached
	}
	c.statsCached = notepad.ComputeStats(c.activeContent, eol, c.anchorRune, c.caretRune)
	c.statsText = c.activeContent
	c.statsEOL = eol
	c.statsAnchor = c.anchorRune
	c.statsCaret = c.caretRune
	c.statsValid = true
	return c.statsCached
}

func (c *controller) activeLanguage() notepad.Language {
	tab, ok := c.activeTabCopy()
	if !ok {
		return notepad.LangText
	}
	return tab.Language
}

func (c *controller) syncActiveContent(tabID, content string) {
	if c.deps.Notepad == nil {
		return
	}
	updated, changed := c.deps.Notepad.UpdateContent(tabID, content)
	if !changed {
		return
	}
	c.mu.Lock()
	for i := range c.tabs {
		if c.tabs[i].ID == tabID {
			c.tabs[i] = updated
			break
		}
	}
	c.mu.Unlock()
	c.updateWindowTitle()
}

func (c *controller) createNewTab() {
	if c.deps.Notepad == nil {
		return
	}
	c.deps.Notepad.Flush()
	tab := c.deps.Notepad.NewTabInWindow(c.windowID)
	if c.windowID != "" {
		c.mu.Lock()
		c.activeTabID = tab.ID
		c.mu.Unlock()
	}
	c.refreshFromService()
}

func (c *controller) selectTab(id string) {
	if c.deps.Notepad == nil {
		return
	}
	c.deps.Notepad.Flush()
	if c.windowID != "" {
		c.mu.Lock()
		c.activeTabID = id
		c.mu.Unlock()
		c.refreshFromService()
		return
	}
	if c.deps.Notepad.SelectTab(id) {
		c.refreshFromService()
	}
}

func (c *controller) closeTab(id string) {
	if c.deps.Notepad == nil {
		return
	}
	c.deps.Notepad.Flush()
	c.deps.Notepad.CloseTab(id)
	c.refreshFromService()
}

func (c *controller) openFileDialog() {
	win := c.currentWindow()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:   win,
			Title:    "打开文件",
			Multiple: true,
			Filters: []mygo.FileFilter{
				{Name: "常用文本 / 代码 / 配置", Extensions: []string{"txt", "json", "sql", "md", "markdown", "html", "htm", "xml", "yaml", "yml", "py", "go", "js", "ts", "sh", "ps1", "ini", "conf", "cfg", "log", "csv"}},
				{Name: "所有文件", Extensions: []string{"*"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		for _, p := range paths {
			c.openFilePath(p)
		}
	}()
}

func (c *controller) openFilePath(path string) {
	if c.deps.Notepad == nil {
		return
	}
	if _, err := c.deps.Notepad.OpenFile(path); err != nil {
		c.toasts.Error(c.currentWindow(), "打开文件失败："+err.Error())
		return
	}
	c.refreshFromService()
}

func (c *controller) saveActiveTab() {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	if strings.TrimSpace(tab.FilePath) == "" {
		c.saveActiveTabAsDialog()
		return
	}
	c.deps.Notepad.Flush()
	if _, err := c.deps.Notepad.SaveTab(tab.ID); err != nil {
		c.toasts.Error(c.currentWindow(), "保存失败："+err.Error())
		return
	}
	c.refreshFromService()
	c.toasts.Success(c.currentWindow(), "已保存")
}

func (c *controller) saveActiveTabAsDialog() {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	defaultName := tab.Title
	if tab.FilePath != "" {
		defaultName = tab.FilePath
	} else if !strings.Contains(defaultName, ".") {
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
	win := c.currentWindow()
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
		if err != nil || strings.TrimSpace(path) == "" {
			return
		}
		if _, err := c.deps.Notepad.SaveTabAs(tab.ID, path); err != nil {
			c.toasts.Error(win, "保存失败："+err.Error())
			return
		}
		c.refreshFromService()
		c.toasts.Success(win, "已保存到 "+filepath.Base(path))
	}()
}

func (c *controller) toggleWordWrap() {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	if updated, ok := c.deps.Notepad.SetWordWrap(tab.ID, !tab.WordWrap); ok {
		c.replaceCachedTab(updated)
	}
}

func (c *controller) toggleEOL() {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	next := notepad.EOLLF
	if tab.EOL == notepad.EOLLF {
		next = notepad.EOLCRLF
	}
	if updated, ok := c.deps.Notepad.SetEOL(tab.ID, next); ok {
		c.replaceCachedTab(updated)
		c.toasts.Info(c.currentWindow(), "换行符已切换为 "+next.Label())
	}
}

func (c *controller) setActiveLanguage(lang notepad.Language) {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	if updated, ok := c.deps.Notepad.SetLanguage(tab.ID, lang); ok {
		c.replaceCachedTab(updated)
	}
}

func (c *controller) setActiveViewMode(mode notepad.ViewMode) {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	if updated, ok := c.deps.Notepad.SetViewMode(tab.ID, mode); ok {
		c.replaceCachedTab(updated)
	}
}

func (c *controller) convertActiveEncoding(enc notepad.Encoding) {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	updated, err := c.deps.Notepad.ConvertEncoding(tab.ID, enc)
	if err != nil {
		c.toasts.Error(c.currentWindow(), "编码转换失败："+err.Error())
		return
	}
	c.replaceCachedTab(updated)
	c.toasts.Success(c.currentWindow(), "编码已转换为 "+string(enc))
}

func (c *controller) reloadActiveEncoding(enc notepad.Encoding) {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	if _, err := c.deps.Notepad.ReloadWithEncoding(tab.ID, enc); err != nil {
		c.toasts.Error(c.currentWindow(), "重新读取失败："+err.Error())
		return
	}
	c.refreshFromService()
	c.toasts.Info(c.currentWindow(), "已按 "+string(enc)+" 重新打开")
}

func (c *controller) formatActiveJSON() {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	updated, err := c.deps.Notepad.FormatJSON(tab.ID)
	if err != nil {
		c.toasts.Error(c.currentWindow(), "JSON 格式化失败："+err.Error())
		return
	}
	c.applyContentUpdate(updated)
	c.toasts.Success(c.currentWindow(), "JSON 已无损格式化")
}

func (c *controller) minifyActiveJSON() {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	updated, err := c.deps.Notepad.MinifyJSON(tab.ID)
	if err != nil {
		c.toasts.Error(c.currentWindow(), "JSON 压缩失败："+err.Error())
		return
	}
	c.applyContentUpdate(updated)
	c.toasts.Success(c.currentWindow(), "JSON 已压缩")
}

func (c *controller) formatActiveSQL() {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	updated, err := c.deps.Notepad.FormatSQL(tab.ID)
	if err != nil {
		c.toasts.Error(c.currentWindow(), "SQL 格式化失败："+err.Error())
		return
	}
	c.applyContentUpdate(updated)
	c.toasts.Success(c.currentWindow(), "SQL 已格式化")
}

func (c *controller) minifyActiveSQL() {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	updated, err := c.deps.Notepad.MinifySQL(tab.ID)
	if err != nil {
		c.toasts.Error(c.currentWindow(), "SQL 压缩失败："+err.Error())
		return
	}
	c.applyContentUpdate(updated)
	c.toasts.Success(c.currentWindow(), "SQL 已压缩")
}

func (c *controller) formatActiveXML() {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	updated, err := c.deps.Notepad.FormatXML(tab.ID)
	if err != nil {
		c.toasts.Error(c.currentWindow(), "XML 格式化失败："+err.Error())
		return
	}
	c.applyContentUpdate(updated)
	c.toasts.Success(c.currentWindow(), "XML 已格式化")
}

func (c *controller) minifyActiveXML() {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	updated, err := c.deps.Notepad.MinifyXML(tab.ID)
	if err != nil {
		c.toasts.Error(c.currentWindow(), "XML 压缩失败："+err.Error())
		return
	}
	c.applyContentUpdate(updated)
	c.toasts.Success(c.currentWindow(), "XML 已压缩")
}

func (c *controller) currentFontSize() float32 {
	c.mu.Lock()
	fs := c.fontSize
	c.mu.Unlock()
	return notepad.ClampFontSize(fs)
}

func (c *controller) currentTheme() notepad.Theme {
	c.mu.Lock()
	t := c.theme
	c.mu.Unlock()
	return notepad.NormalizeTheme(t)
}

func (c *controller) setTheme(mode notepad.Theme) {
	mode = notepad.NormalizeTheme(mode)
	c.mu.Lock()
	changed := c.theme != mode
	c.theme = mode
	win := c.win
	c.mu.Unlock()
	if !changed {
		return
	}
	if c.deps.Notepad != nil {
		c.deps.Notepad.SetTheme(mode)
	}
	mygoui.Invalidate(win)
}

func (c *controller) adjustFontSize(delta float32) {
	c.mu.Lock()
	next := notepad.ClampFontSize(c.fontSize + delta)
	changed := next != c.fontSize
	c.fontSize = next
	win := c.win
	c.mu.Unlock()
	if !changed {
		return
	}
	if c.deps.Notepad != nil {
		c.deps.Notepad.SetFontSize(next)
	}
	mygoui.Invalidate(win)
}

func (c *controller) resetFontSize() {
	c.mu.Lock()
	changed := c.fontSize != notepad.DefaultFontSize
	c.fontSize = notepad.DefaultFontSize
	win := c.win
	c.mu.Unlock()
	if !changed {
		return
	}
	if c.deps.Notepad != nil {
		c.deps.Notepad.SetFontSize(notepad.DefaultFontSize)
	}
	mygoui.Invalidate(win)
}

func (c *controller) previewActiveHTMLInBrowser() {
	tab, ok := c.activeTabCopy()
	if !ok {
		return
	}
	target := tab.FilePath
	if target == "" || tab.Dirty {
		tmpPath := filepath.Join(os.TempDir(), "fancun-notepad-preview.html")
		if err := os.WriteFile(tmpPath, []byte(c.activeContent), 0o644); err != nil {
			c.toasts.Error(c.currentWindow(), "生成 HTML 预览文件失败："+err.Error())
			return
		}
		target = tmpPath
	}
	go func() {
		var err error
		if c.deps.OpenPath != nil {
			err = c.deps.OpenPath(target)
		} else {
			err = mygo.Shell.OpenPath(target)
		}
		if err != nil {
			c.toasts.Error(c.currentWindow(), "浏览器打开失败："+err.Error())
		}
	}()
}

func (c *controller) openExternalURL(url string) {
	url = strings.TrimSpace(url)
	if url == "" {
		return
	}
	go func() {
		var err error
		if c.deps.OpenURL != nil {
			err = c.deps.OpenURL(url)
		} else {
			err = mygo.Shell.OpenExternal(url)
		}
		if err != nil {
			c.toasts.Error(c.currentWindow(), "打开链接失败："+err.Error())
			return
		}
		c.toasts.Info(c.currentWindow(), "已打开链接")
	}()
}

func (c *controller) jumpFindMatch(delta int) {
	matches := findAllMatches(c.activeContent, c.findQuery, c.findCaseSensitive)
	if len(matches) == 0 {
		return
	}
	next := (c.findActiveIndex + delta) % len(matches)
	if next < 0 {
		next += len(matches)
	}
	c.findActiveIndex = next
	m := matches[next]
	c.pendingSel = true
	c.pendingStart = m.startRune
	c.pendingEnd = m.endRune
	c.anchorRune = m.startRune
	c.caretRune = m.endRune
}

func (c *controller) replaceCachedTab(updated notepad.Tab) {
	c.mu.Lock()
	for i := range c.tabs {
		if c.tabs[i].ID == updated.ID {
			c.tabs[i] = updated
			break
		}
	}
	win := c.win
	c.mu.Unlock()
	c.updateWindowTitle()
	mygoui.Invalidate(win)
}

func (c *controller) applyContentUpdate(updated notepad.Tab) {
	c.mu.Lock()
	for i := range c.tabs {
		if c.tabs[i].ID == updated.ID {
			c.tabs[i] = updated
			break
		}
	}
	c.activeContent = updated.Content
	c.lastSyncedText = updated.Content
	win := c.win
	c.mu.Unlock()
	c.updateWindowTitle()
	mygoui.Invalidate(win)
}

func boolWeight(cond bool, yes, no int) int {
	if cond {
		return yes
	}
	return no
}
