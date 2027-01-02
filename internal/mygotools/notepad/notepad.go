package notepadui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	"fancun/internal/notepad"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

// Deps supplies backend services and host integrations for the Notepad window.
type Deps struct {
	Notepad            *notepad.Service
	CopyText           func(string) bool
	OpenURL            func(string) error
	OpenPath           func(string) error
	OpenDetachedWindow func(windowID string, pos *mygo.Point)
	WindowBounds       func(windowID string) (mygo.Rectangle, bool)
	SaveFileDialog     func(defaultName string) (string, bool)
}

// tabMeta is the lightweight comparable projection rendered in the tab bar so typing inside
// an already-dirty tab never recreates tab strip elements.
type tabMeta struct {
	ID       string
	Title    string
	FilePath string
	Dirty    bool
	Pinned   bool
	Large    bool
	Language notepad.Language
	EOL      notepad.EOL
	Encoding notepad.Encoding
	ViewMode notepad.ViewMode
	WordWrap bool
	FileSize int64
}

func toTabMeta(t notepad.Tab) tabMeta {
	return tabMeta{
		ID:       t.ID,
		Title:    t.Title,
		FilePath: t.FilePath,
		Dirty:    t.Dirty,
		Pinned:   t.Pinned,
		Large:    t.Large,
		Language: t.Language,
		EOL:      t.EOL,
		Encoding: t.Encoding,
		ViewMode: t.ViewMode,
		WordWrap: t.WordWrap,
		FileSize: t.FileSize,
	}
}

type mainViewKey struct {
	tabID        string
	large        bool
	language     notepad.Language
	viewMode     notepad.ViewMode
	splitTabID   string
	splitLeft    bool
	splitLarge   bool
}

type mdPreviewKey struct {
	tabID    string
	filePath string
	fontSize float32
}

type controller struct {
	deps   Deps
	toasts mygoui.ToastQueue

	mu               sync.Mutex
	win              *mygo.Window
	ctx              *ui.Context
	closed           bool
	windowID         string
	reattaching      bool
	allowWindowClose bool
	unsubChange      func()
	winOffs          []func()

	// Cached tabs for this window (read/written under mu)
	tabs []notepad.Tab

	// Isolated per-tab *editor.Buffer & *editor.State + shared-buffer split state
	editors      map[string]*tabEditor
	splitEdState *editor.State
	splitEdTabID string

	// Close confirmation queue (protected by mu)
	closeConfirmQueue       []string
	closeConfirmCloseWindow bool

	// Large-file async search state
	largeMatchesMu       sync.Mutex
	largeSearchCancel    context.CancelFunc
	largeSearchQueryLast string
	largeSearchCaseLast  bool
	largeMatches         []notepad.LargeSearchMatch
	largeActiveMatch     int
	largeSearchCapped    bool
	largeListEl          *ui.ListElement[int32, int32]

	// Elements / scroll tracking
	rootEl         ui.Element
	tabScrollState *ui.ScrollState

	// Reactive signals
	tabMetasSig           *ui.Signal[[]tabMeta]
	activeTabIDSig        *ui.Signal[string]
	activeMetaSig         *ui.Signal[tabMeta]
	selectedTabIdxSig     *ui.Signal[int]
	activeContentSig      *ui.Signal[string]
	editorVerSig          *ui.Signal[uint64]
	recentFilesSig        *ui.Signal[[]notepad.RecentFile]
	fontSizeSig           *ui.Signal[float32]
	themeSig              *ui.Signal[notepad.Theme]
	defaultWordWrapSig    *ui.Signal[bool]
	defaultEOLSig         *ui.Signal[notepad.EOL]
	canReopenSig          *ui.Signal[bool]
	maximizedSig          *ui.Signal[bool]
	windowTitleSig        *ui.Signal[string]
	dragOverSig           *ui.Signal[bool]
	splitTabIDSig         *ui.Signal[string]
	splitLeftSideSig      *ui.Signal[bool]
	splitPercentSig       *ui.Signal[float32]
	mdSplitPercentSig     *ui.Signal[float32]
	menuFileOpenSig       *ui.Signal[bool]
	menuEditOpenSig       *ui.Signal[bool]
	menuSearchOpenSig     *ui.Signal[bool]
	menuEncOpenSig        *ui.Signal[bool]
	menuLangOpenSig       *ui.Signal[bool]
	settingsOpenSig       *ui.Signal[bool]
	assocStatusSig        *ui.Signal[notepad.ShellIntegrationStatus]
	renameOpenSig         *ui.Signal[bool]
	renameTabIDSig        *ui.Signal[string]
	renameDraftSig        *ui.Signal[string]
	closeConfirmOpenSig   *ui.Signal[bool]
	closeConfirmTabSig    *ui.Signal[notepad.Tab]
	closeConfirmRemSig    *ui.Signal[int]
	closeConfirmSavingSig *ui.Signal[bool]

	// JSON tree reactive state
	jsonExpanded  *ui.Set[string]
	jsonSelected  *ui.Signal[string]
	jsonFilterSig *ui.Signal[string]

	// Large-file reactive state
	largeTabIDSig         *ui.Signal[string]
	largeLineCountSig     *ui.Signal[int]
	largeIndexDoneSig     *ui.Signal[bool]
	largeSelLineSig       *ui.Signal[int32]
	largeEditVerSig       *ui.Signal[uint64]
	largeSearchVerSig     *ui.Signal[uint64]
	largeFindOpenSig      *ui.Signal[bool]
	largeFindQuerySig     *ui.Signal[string]
	largeFindCaseSig      *ui.Signal[bool]
	largeSearchingSig     *ui.Signal[bool]
	largeSearchSummarySig *ui.Signal[string]
	largeGotoOpenSig      *ui.Signal[bool]
	largeGotoInputSig     *ui.Signal[string]
	largeEditingLineSig   *ui.Signal[int]
	largeEditDraftSig     *ui.Signal[string]
}

// NewView builds the native Fancun Notepad tool window using retained mygo 1.0 UI.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	return NewDetachedView(deps, "")
}

// NewDetachedView builds a Notepad view scoped to windowID ("" for the main window).
func NewDetachedView(deps Deps, windowID string) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	ctrl := newControllerWithWindow(deps, windowID)
	content = ui.View(ctrl.render)
	return content, ctrl.bindWindow, ctrl.refreshFromService, ctrl.cleanup
}

func newController(deps Deps) *controller {
	return newControllerWithWindow(deps, "")
}

func newControllerWithWindow(deps Deps, windowID string) *controller {
	c := &controller{
		deps:                  deps,
		windowID:              windowID,
		editors:               make(map[string]*tabEditor),
		tabScrollState:        ui.NewScrollState(),
		tabMetasSig:           ui.NewSignalFunc([]tabMeta(nil), nil),
		activeTabIDSig:        ui.NewSignal(""),
		activeMetaSig:         ui.NewSignal(tabMeta{}),
		selectedTabIdxSig:     ui.NewSignal(0),
		activeContentSig:      ui.NewSignal(""),
		editorVerSig:          ui.NewSignal[uint64](0),
		recentFilesSig:        ui.NewSignalFunc([]notepad.RecentFile(nil), nil),
		fontSizeSig:           ui.NewSignal(notepad.DefaultFontSize),
		themeSig:              ui.NewSignal(notepad.ThemeGitHubLight),
		defaultWordWrapSig:    ui.NewSignal(true),
		defaultEOLSig:         ui.NewSignal(notepad.EOLCRLF),
		canReopenSig:          ui.NewSignal(false),
		maximizedSig:          ui.NewSignal(false),
		windowTitleSig:        ui.NewSignal("Fancun 记事本"),
		dragOverSig:           ui.NewSignal(false),
		splitTabIDSig:         ui.NewSignal(""),
		splitLeftSideSig:      ui.NewSignal(false),
		splitPercentSig:       ui.NewSignal[float32](50),
		mdSplitPercentSig:     ui.NewSignal[float32](50),
		menuFileOpenSig:       ui.NewSignal(false),
		menuEditOpenSig:       ui.NewSignal(false),
		menuSearchOpenSig:     ui.NewSignal(false),
		menuEncOpenSig:        ui.NewSignal(false),
		menuLangOpenSig:       ui.NewSignal(false),
		settingsOpenSig:       ui.NewSignal(false),
		assocStatusSig:        ui.NewSignal(notepad.ShellIntegrationStatus{}),
		renameOpenSig:         ui.NewSignal(false),
		renameTabIDSig:        ui.NewSignal(""),
		renameDraftSig:        ui.NewSignal(""),
		closeConfirmOpenSig:   ui.NewSignal(false),
		closeConfirmTabSig:    ui.NewSignal(notepad.Tab{}),
		closeConfirmRemSig:    ui.NewSignal(0),
		closeConfirmSavingSig: ui.NewSignal(false),
		jsonExpanded:          ui.NewSet("$"),
		jsonSelected:          ui.NewSignal("$"),
		jsonFilterSig:         ui.NewSignal(""),
		largeTabIDSig:         ui.NewSignal(""),
		largeLineCountSig:     ui.NewSignal(1),
		largeIndexDoneSig:     ui.NewSignal(true),
		largeSelLineSig:       ui.NewSignal[int32](0),
		largeEditVerSig:       ui.NewSignal[uint64](0),
		largeSearchVerSig:     ui.NewSignal[uint64](0),
		largeFindOpenSig:      ui.NewSignal(false),
		largeFindQuerySig:     ui.NewSignal(""),
		largeFindCaseSig:      ui.NewSignal(false),
		largeSearchingSig:     ui.NewSignal(false),
		largeSearchSummarySig: ui.NewSignal("0 / 0"),
		largeGotoOpenSig:      ui.NewSignal(false),
		largeGotoInputSig:     ui.NewSignal(""),
		largeEditingLineSig:   ui.NewSignal(-1),
		largeEditDraftSig:     ui.NewSignal(""),
	}
	if deps.Notepad != nil {
		c.unsubChange = deps.Notepad.AddOnChange(func() {
			c.handleServiceChange()
		})
	}
	registerNotepadController(c)
	c.refreshFromServiceSync()
	return c
}

func (c *controller) bindWindow(w *mygo.Window) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	oldOffs := c.winOffs
	c.winOffs = nil
	c.win = w
	c.mu.Unlock()

	for _, off := range oldOffs {
		if off != nil {
			off()
		}
	}

	if w != nil {
		var offs []func()
		c.postUI(func() { c.maximizedSig.Set(w.IsMaximized()) })
		offs = append(offs, w.OnMaximize(func() {
			c.postUI(func() { c.maximizedSig.Set(true) })
		}))
		offs = append(offs, w.OnUnmaximize(func() {
			c.postUI(func() { c.maximizedSig.Set(false) })
		}))
		// Guard unsaved changes (including dirty large files & detached windows) on window close.
		offs = append(offs, w.OnClose(func(e *mygo.CloseEvent) {
			c.handleWindowCloseEvent(e)
		}))
		// NOTE: File drop is handled ONCE by root.OnFileDrop (avoiding duplicate OnFileDrop opens).

		c.mu.Lock()
		if !c.closed && c.win == w {
			c.winOffs = offs
		} else {
			c.mu.Unlock()
			for _, off := range offs {
				if off != nil {
					off()
				}
			}
			return
		}
		c.mu.Unlock()
	}

	c.postUI(c.updateWindowTitleAndEdited)
}

func (c *controller) currentWindow() *mygo.Window {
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

func (c *controller) cleanup() {
	unregisterNotepadController(c)
	c.cancelLargeSearch()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.win = nil
	c.ctx = nil
	unsub := c.unsubChange
	c.unsubChange = nil
	offs := c.winOffs
	c.winOffs = nil
	winID := c.windowID
	reattaching := c.reattaching
	editors := c.editors
	c.editors = nil
	c.splitEdState = nil
	c.splitEdTabID = ""
	c.mu.Unlock()

	for _, off := range offs {
		if off != nil {
			off()
		}
	}
	if unsub != nil {
		unsub()
	}
	for _, te := range editors {
		te.close()
	}
	if c.deps.Notepad != nil {
		c.deps.Notepad.Flush()
		if winID != "" && !reattaching {
			c.deps.Notepad.CloseWindowTabs(winID)
		}
	}
}

func (c *controller) refreshFromService() {
	c.postUI(c.refreshFromServiceSync)
}

func (c *controller) refreshFromServiceSync() {
	if c.deps.Notepad == nil {
		return
	}
	snap := c.deps.Notepad.Snapshot()
	filtered := make([]notepad.Tab, 0, len(snap.Tabs))
	liveIDs := make(map[string]bool, len(snap.Tabs))
	for _, t := range snap.Tabs {
		if t.WindowID == c.windowID {
			filtered = append(filtered, t)
			liveIDs[t.ID] = true
		}
	}

	activeID := c.activeTabIDSig.Peek()
	if c.windowID == "" {
		activeID = snap.ActiveTabID
	}
	activeIdx := -1
	for i := range filtered {
		if filtered[i].ID == activeID {
			activeIdx = i
			break
		}
	}
	if activeIdx < 0 && len(filtered) > 0 {
		activeIdx = 0
		activeID = filtered[0].ID
	} else if activeIdx < 0 {
		activeIdx = 0
		activeID = ""
	}

	metas := make([]tabMeta, len(filtered))
	for i, t := range filtered {
		metas[i] = toTabMeta(t)
	}

	c.mu.Lock()
	c.tabs = filtered
	win := c.win
	shouldCloseEmptyDetached := c.windowID != "" && len(c.tabs) == 0 && !c.closed
	c.mu.Unlock()

	c.pruneClosedTabEditors(liveIDs)

	// Clear split pane if its tab was closed or moved to another window.
	if spID := c.splitTabIDSig.Peek(); spID != "" && !liveIDs[spID] {
		c.closeSplitPane()
	}

	c.tabMetasSig.Set(metas)
	c.activeTabIDSig.Set(activeID)
	c.selectedTabIdxSig.Set(activeIdx)
	c.recentFilesSig.Set(append([]notepad.RecentFile(nil), snap.RecentFiles...))
	c.fontSizeSig.Set(notepad.ClampFontSize(snap.FontSize))
	c.themeSig.Set(notepad.NormalizeTheme(snap.Theme))
	c.defaultWordWrapSig.Set(snap.DefaultWordWrap)
	c.defaultEOLSig.Set(notepad.NormalizeEOL(snap.DefaultEOL))
	c.canReopenSig.Set(snap.CanReopenClosed)

	if len(filtered) > 0 && activeIdx < len(filtered) {
		active := filtered[activeIdx]
		c.activeMetaSig.Set(toTabMeta(active))
		if active.Large {
			c.activeContentSig.Set("")
			c.syncLargeDocSignalsUI(active)
		} else {
			te := c.syncTabEditorFromServiceUI(active)
			if te != nil && te.buf != nil {
				c.activeContentSig.Set(te.buf.String())
			} else {
				c.activeContentSig.Set(active.Content)
			}
			c.editorVerSig.Set(c.editorVerSig.Peek() + 1)
		}
	} else {
		c.activeMetaSig.Set(tabMeta{})
		c.activeContentSig.Set("")
	}

	if shouldCloseEmptyDetached && win != nil && !win.IsDestroyed() {
		c.mu.Lock()
		c.allowWindowClose = true
		c.mu.Unlock()
		win.Close()
		return
	}
	c.updateWindowTitleAndEdited()
}

func (c *controller) handleServiceChange() {
	if c.deps.Notepad == nil {
		return
	}
	c.postUI(func() {
		if tab, ok := c.activeTabCopy(); ok && tab.Large {
			if doc := c.deps.Notepad.LargeDoc(tab.ID); doc != nil {
				c.largeLineCountSig.Set(doc.LineCount())
				c.largeIndexDoneSig.Set(doc.IndexingDone())
			}
		}
		c.refreshFromServiceSync()
	})
}

func (c *controller) activeTabCopy() (notepad.Tab, bool) {
	activeID := c.activeTabIDSig.Peek()
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.tabs {
		if c.tabs[i].ID == activeID {
			return c.tabs[i], true
		}
	}
	if len(c.tabs) > 0 {
		return c.tabs[0], true
	}
	return notepad.Tab{}, false
}

func (c *controller) tabMetaReactive(tabID string) (tabMeta, bool) {
	for _, m := range c.tabMetasSig.Get() {
		if m.ID == tabID {
			return m, true
		}
	}
	return tabMeta{}, false
}

func (c *controller) isTabDirtyByIDReactive(tabID string) bool {
	m, ok := c.tabMetaReactive(tabID)
	return ok && m.Dirty
}

func (c *controller) replaceTabInCacheUI(updated notepad.Tab) {
	c.mu.Lock()
	changedMeta := false
	metas := make([]tabMeta, len(c.tabs))
	for i := range c.tabs {
		if c.tabs[i].ID == updated.ID {
			if toTabMeta(c.tabs[i]) != toTabMeta(updated) {
				changedMeta = true
			}
			c.tabs[i] = updated
		}
		metas[i] = toTabMeta(c.tabs[i])
	}
	c.mu.Unlock()

	if changedMeta {
		c.tabMetasSig.Set(metas)
	}
	if updated.ID == c.activeTabIDSig.Peek() {
		c.activeMetaSig.Set(toTabMeta(updated))
	}
}

func (c *controller) updateTabDirtyInCacheUI(tabID string, dirty bool, text string) {
	c.mu.Lock()
	changedMeta := false
	metas := make([]tabMeta, len(c.tabs))
	for i := range c.tabs {
		if c.tabs[i].ID == tabID {
			if c.tabs[i].Dirty != dirty {
				changedMeta = true
			}
			c.tabs[i].Dirty = dirty
			c.tabs[i].Content = text
		}
		metas[i] = toTabMeta(c.tabs[i])
	}
	c.mu.Unlock()
	if changedMeta {
		c.tabMetasSig.Set(metas)
		if tabID == c.activeTabIDSig.Peek() {
			if tab, ok := c.activeTabCopy(); ok {
				c.activeMetaSig.Set(toTabMeta(tab))
			}
		}
	}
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

func (c *controller) hasAnyDirtyTabInWindow() bool {
	c.mu.Lock()
	tabs := append([]notepad.Tab(nil), c.tabs...)
	c.mu.Unlock()
	for _, t := range tabs {
		if t.Large {
			if t.Dirty {
				return true
			}
			if c.deps.Notepad != nil {
				if doc := c.deps.Notepad.LargeDoc(t.ID); doc != nil && doc.Dirty() {
					return true
				}
			}
			continue
		}
		if te := c.tabEditorFor(t.ID); te != nil {
			if te.isDirty() {
				return true
			}
			continue
		}
		if t.Dirty {
			return true
		}
	}
	return false
}

func (c *controller) updateWindowTitleAndEdited() {
	title := c.windowTitleText()
	c.windowTitleSig.Set(title)

	win := c.currentWindow()
	if win == nil || win.IsDestroyed() {
		return
	}
	win.SetTitle(title)
	win.SetDocumentEdited(c.hasAnyDirtyTabInWindow())
}

func recordOSRecentDocument(path string) {
	path = strings.TrimSpace(path)
	if path != "" && mygo.App.IsReady() {
		_ = mygo.App.AddRecentDocument(path)
	}
}

// render mounts the retained mygo 1.0 view tree ONCE.
func (c *controller) render() {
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

	c.installNotepadTheme()
	c.toasts.Bind()
	c.installShortcuts()

	// Sync tab clicks from ui.TabsBase(selectedTabIdxSig) into service active tab.
	ui.Watch(c.selectedTabIdxSig.Get, func(idx, _ int) {
		metas := c.tabMetasSig.Peek()
		if idx < 0 || idx >= len(metas) {
			return
		}
		if metas[idx].ID != c.activeTabIDSig.Peek() {
			c.selectTab(metas[idx].ID)
		}
	})

	// Update editor font sizes reactively when zoom changes.
	ui.Watch(c.fontSizeSig.Get, func(_, _ float32) {
		c.refreshAllEditorStyles(c.isDarkModeFor(c.themeSig.Peek()))
	})

	// Mount native ui.Dialog modals.
	c.mountSettingsDialog()
	c.mountRenameDialog()
	c.mountCloseConfirmDialog()

	c.rootEl = ui.Column().
		OnFileDrop(func(paths []string) {
			c.dragOverSig.Set(false)
			c.handleDroppedFiles(paths)
		}).
		OnFileDragHover(func(over bool) {
			c.dragOverSig.Set(over)
		}).
		OnScroll(c.handleRootScroll).
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Background(npEditorBg),
			s.Position(s.Relative),
		)

	c.rootEl.Children(func() {
		c.renderTitleMenuBar()
		npDividerH()
		c.renderToolbar()
		npDividerH()
		c.renderTabBar()
		npDividerH()

		// Large-file find & go-to-line bars (normal files use ui/editor's native built-in Find/Replace & GoToLine!)
		ui.Show(func() bool {
			return c.activeMetaSig.Get().Large && c.largeFindOpenSig.Get()
		}, func() {
			c.renderLargeFindBar()
			npDividerH()
		})
		ui.Show(func() bool {
			return c.activeMetaSig.Get().Large && c.largeGotoOpenSig.Get()
		}, func() {
			c.renderLargeGotoBar()
			npDividerH()
		})

		c.renderMainArea()
		npDividerH()
		c.renderStatusBar()

		// File drag-over drop zone hint
		ui.Show(c.dragOverSig, func() {
			c.renderDropOverlay()
		})
	})
}

func (c *controller) installShortcuts() {
	ui.Shortcut(ui.Cmd, ui.KeyN, c.createNewTab)
	ui.Shortcut(ui.Cmd, ui.KeyO, c.openFileDialog)
	ui.Shortcut(ui.Cmd, ui.KeyS, c.saveActiveTab)
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyS, c.saveAllTabs)
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyS, c.saveActiveTabAsDialog)
	ui.Shortcut(ui.Cmd, ui.KeyW, func() { c.closeTab(c.activeTabIDSig.Peek()) })
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyW, c.closeAllTabs)
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyT, c.reopenLastClosed)
	ui.Shortcut(ui.Cmd, ui.KeyF, c.openFind)
	ui.Shortcut(ui.Cmd, ui.KeyH, c.openFindReplace)
	ui.Shortcut(ui.Cmd, ui.KeyG, c.openGoToLine)
	ui.Shortcut(ui.Cmd, ui.KeyEqual, func() { c.adjustFontSize(1) })
	ui.Shortcut(ui.Cmd, ui.KeyMinus, func() { c.adjustFontSize(-1) })
	ui.Shortcut(ui.Cmd, ui.Key0, c.resetFontSize)
	ui.Shortcut(0, ui.KeyEscape, func() {
		if c.largeFindOpenSig.Peek() {
			c.largeFindOpenSig.Set(false)
		}
		if c.largeGotoOpenSig.Peek() {
			c.largeGotoOpenSig.Set(false)
		}
		if c.largeEditingLineSig.Peek() >= 0 {
			c.largeEditingLineSig.Set(-1)
			c.largeEditDraftSig.Set("")
		}
	})
}

func (c *controller) handleRootScroll(ev ui.ScrollEvent) bool {
	if (ev.Mods&(ui.Ctrl|ui.Cmd)) != 0 && ev.DY != 0 {
		if ev.DY < 0 {
			c.adjustFontSize(1)
		} else {
			c.adjustFontSize(-1)
		}
		return true
	}
	return false
}

func (c *controller) renderTabBar() {
	tabs := ui.TabsBase(c.selectedTabIdxSig)
	tabs.Reorder(func(from, to int) {
		metas := c.tabMetasSig.Peek()
		if from < 0 || from >= len(metas) || c.deps.Notepad == nil {
			return
		}
		target := to
		if target > from {
			target--
		}
		if c.deps.Notepad.MoveTab(metas[from].ID, target) {
			c.refreshFromServiceSync()
		}
	})
	tabs.OnClose(func(i int) {
		metas := c.tabMetasSig.Peek()
		if i >= 0 && i < len(metas) && !metas[i].Pinned {
			c.closeTab(metas[i].ID)
		}
	})

	ui.Row().Style(
		s.Height(35),
		s.Padding(4, 8, 0, 8),
		s.Gap(4),
		s.Align(s.Stretch),
		s.Background(npChromeBg),
		s.NoShrink(true),
	).Children(func() {
		// Horizontally scrollable native TabsBase strip (vertical wheel translates to horizontal scroll)
		tabs.List.
			Scrollbars(false).
			TrackScroll(c.tabScrollState).
			OnScroll(func(ev ui.ScrollEvent) bool {
				if (ev.Mods & (ui.Ctrl | ui.Cmd)) != 0 {
					return false
				}
				delta := ev.DX
				if delta == 0 {
					delta = ev.DY
				}
				if delta == 0 || c.tabScrollState.MaxX() <= 0 {
					return false
				}
				nextX := c.tabScrollState.X() + delta
				if nextX < 0 {
					nextX = 0
				}
				if maxX := c.tabScrollState.MaxX(); nextX > maxX {
					nextX = maxX
				}
				c.tabScrollState.ScrollTo(nextX, 0)
				return true
			}).
			Style(
				s.Direction(s.Horizontal),
				s.Shrink(1),
				s.MinWidth(0),
				s.Height(31),
				s.Align(s.Stretch),
				s.Gap(2),
				s.Overflow(s.ScrollX),
			).
			Children(func() {
				ui.For(c.tabMetasSig, func(m tabMeta) string { return m.ID }, func(meta tabMeta) {
					tabID := meta.ID
					titleText := meta.Title
					if meta.Dirty {
						titleText = "*" + meta.Title
					}
					dotCol := npCleanDot
					if meta.Dirty {
						dotCol = npDirtyDot
					}

					tabEl := tabs.Tab().
						Label(titleText).
						ContextMenu(func(m *ui.Menu) {
							c.buildTabContextMenu(tabID, m)
						}).
						OnPointer(func(ev ui.PointerEvent) {
							if ev.Kind == ui.PointerPress && ev.Button == 2 && !meta.Pinned {
								c.closeTab(tabID)
							}
						}).
						OnDragMissed(func(at ui.Point) {
							c.handleTabDragMissed(tabID, at)
						}).
						Style(
							s.Direction(s.Horizontal),
							s.Height(31),
							s.Padding(0, 8, 0, 10),
							s.Gap(6),
							s.Align(s.Center),
							s.Radius(6, 6, 0, 0),
							s.MaxWidth(210),
							s.NoShrink(true),
							s.BorderWidth(1),
							s.Cursor(s.CursorPointer),
							s.Position(s.Relative),
							s.Dynamic(func() s.Attr {
								isActive := c.activeTabIDSig.Get() == tabID
								isSplit := c.splitTabIDSig.Get() == tabID
								if isActive {
									return s.Of(
										s.Background(npEditorBg),
										s.BorderColor(npBorder),
										s.TextColor(npText),
									)
								}
								if isSplit {
									return s.Of(
										s.Background(npActiveBg),
										s.BorderColor(npBorder),
										s.TextColor(npText),
									)
								}
								return s.Of(
									s.Background(npChromeBg),
									s.BorderColor(s.Transparent),
									s.TextColor(npTextMuted),
									s.Hover(s.Background(npHoverBg)),
								)
							}),
						)

					tabEl.Children(func() {
						// Active top accent bar
						ui.Show(func() bool { return c.activeTabIDSig.Get() == tabID }, func() {
							ui.Box().PassThrough(true).Style(
								s.Position(s.Absolute),
								s.Top(0), s.Left(0), s.Right(0), s.Height(2),
								s.Background(npCleanDot),
							)
						})

						// Dirty / clean status dot
						ui.Box().Style(
							s.Width(7), s.Height(7), s.Radius(4),
							s.Background(dotCol), s.NoShrink(true),
						)

						// Tab title
						ui.Text(titleText).Style(
							s.FontSize(12),
							s.NoWrap(true),
							s.Ellipsis("…"),
							s.Grow(1),
							s.MinWidth(0),
							s.Dynamic(func() s.Attr {
								if c.activeTabIDSig.Get() == tabID || c.splitTabIDSig.Get() == tabID {
									return s.FontWeight(s.Semibold)
								}
								return s.FontWeight(s.Regular)
							}),
						)

						// Pin button or native TabsBase CloseButton
						if meta.Pinned {
							ui.ButtonBase().
								Label("取消固定").
								OnClick(func() { c.togglePinTab(tabID) }).
								Style(
									s.Width(18), s.Height(18), s.Radius(4),
									s.Align(s.Center), s.Justify(s.Center),
									s.Background(s.Transparent), s.NoShrink(true),
									s.Cursor(s.CursorPointer),
									s.Hover(s.Background(npHoverBg)),
								).
								Children(func() {
									ui.Icon(lucide.Pin()).Style(s.Width(12), s.Height(12), s.TextColor(npLink))
								})
						} else {
							tabs.CloseButton().Style(
								s.Width(18), s.Height(18), s.Radius(4),
								s.Align(s.Center), s.Justify(s.Center),
								s.Background(s.Transparent), s.NoShrink(true),
								s.Cursor(s.CursorPointer),
								s.Hover(s.Background(npHoverBg)),
							).Children(func() {
								ui.Icon(lucide.X()).Style(s.Width(12), s.Height(12), s.TextColor(npTextMuted))
							})
						}
					})
				})
			})

		// Trailing blank area outside ScrollX: stretches across ALL remaining empty space in the tab bar;
		// double-clicking anywhere in this empty region creates a new tab (Notepad++ behavior).
		ui.Box().
			Label("双击空白处新建标签页").
			OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2 {
					c.createNewTab()
				}
			}).
			Style(
				s.Grow(1),
				s.MinWidth(24),
				s.Height(31),
			)

		// Pinned right-hand actions: always visible even when tabs overflow horizontally
		ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.ButtonBase().
				Label("新建标签页").
				Tooltip("新建标签页").
				OnClick(c.createNewTab).
				Style(
					s.Width(26), s.Height(26), s.Radius(5),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(s.Transparent), s.NoShrink(true),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(npHoverBg)),
				).
				Children(func() {
					ui.Icon(lucide.Plus()).Style(s.Width(14), s.Height(14), s.TextColor(npTextMuted))
				})

			if c.windowID != "" {
				npToolBtn(lucide.Merge(), "合回主窗口", false, c.reattachActiveWindowTabs)
			}
		})
	})
}

func (c *controller) renderToolbar() {
	ui.Row().Style(
		s.Height(38),
		s.Padding(0, 10),
		s.Gap(4),
		s.Align(s.Center),
		s.Background(npToolbarBg),
		s.NoShrink(true),
	).Children(func() {
		npToolBtn(lucide.FolderOpen(), "打开", false, c.openFileDialog)

		recentBtn := ui.ButtonBase().
			Label("最近").
			PopoverMenuButton(c.buildRecentMenu, ui.PopoverMenuButtonOptions{
				Placement: ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: 4},
			}).
			Style(
				s.Height(26), s.Padding(0, 8), s.Gap(5), s.Radius(5),
				s.Align(s.Center), s.Background(s.Transparent), s.TextColor(npTextMuted),
				s.NoShrink(true), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(npHoverBg), s.TextColor(npText)),
			)
		recentBtn.Children(func() {
			ui.Icon(lucide.History()).Style(s.Width(14), s.Height(14), s.NoShrink(true))
			ui.Text("最近").Style(s.FontSize(12), s.FontWeight(s.Medium), s.NoWrap(true))
		})

		npToolBtn(lucide.Save(), "保存", false, c.saveActiveTab)
		npToolBtn(nil, "另存为", false, c.saveActiveTabAsDialog)
		npDividerV()
		npToolBtn(lucide.Search(), "查找", false, c.openFind)

		// Dynamic contextual toolbar section keyed on (large, language, viewMode, wordWrap, splitActive)
		type tbKey struct {
			large    bool
			lang     notepad.Language
			viewMode notepad.ViewMode
			wordWrap bool
			splitOn  bool
		}
		ui.DynamicOn(func() tbKey {
			m := c.activeMetaSig.Get()
			return tbKey{
				large:    m.Large,
				lang:     m.Language,
				viewMode: m.ViewMode,
				wordWrap: m.WordWrap,
				splitOn:  c.splitTabIDSig.Get() != "",
			}
		}, func(k tbKey) {
			ui.Row().Style(s.Gap(4), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
				if k.large {
					npToolBtnDynamic(nil, "跳行", c.largeGotoOpenSig.Get, c.openGoToLine)
					npToolBtnDynamic(nil, "编辑此行", func() bool { return c.largeEditingLineSig.Get() >= 0 }, func() {
						if tab, ok := c.activeTabCopy(); ok && tab.Large {
							c.beginEditLargeLine(c.deps.Notepad.LargeDoc(tab.ID), int(c.largeSelLineSig.Peek()))
						}
					})
					npDividerV()
					ui.Row().Style(s.Padding(2, 8), s.Radius(4), s.Background(npActiveBg), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						ui.Text(func() string {
							m := c.activeMetaSig.Get()
							badge := fmt.Sprintf("极速大文件 · %s", formatLargeSize(m.FileSize))
							if !c.largeIndexDoneSig.Get() {
								badge += " · 索引中…"
							}
							return badge
						}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(npLink), s.NoWrap(true))
					})
					ui.Box().Style(s.Grow(1))
					npToolBtn(lucide.Copy(), "复制选中行", false, c.copySelectedLargeLine)
					return
				}

				npToolBtn(nil, "替换", false, c.openFindReplace)
				npToolBtn(nil, "跳行", false, c.openGoToLine)
				npToolBtn(lucide.WrapText(), "换行", k.wordWrap, c.toggleWordWrap)

				switch k.lang {
				case notepad.LangJSON:
					npDividerV()
					npToolBtn(lucide.Braces(), "格式化", false, c.formatActiveJSON)
					npToolBtn(lucide.Minimize2(), "压缩", false, c.minifyActiveJSON)
					npToolBtn(lucide.Code(), "折叠树", k.viewMode == notepad.ViewTree, func() {
						if k.viewMode == notepad.ViewTree {
							c.setActiveViewMode(notepad.ViewEdit)
						} else {
							c.ensureJSONTreeRootExpanded()
							c.setActiveViewMode(notepad.ViewTree)
						}
					})

				case notepad.LangMarkdown:
					npDividerV()
					npToolBtn(nil, "编辑", k.viewMode == notepad.ViewEdit, func() { c.setActiveViewMode(notepad.ViewEdit) })
					npToolBtn(nil, "分栏", k.viewMode == notepad.ViewSplit, func() { c.setActiveViewMode(notepad.ViewSplit) })
					npToolBtn(nil, "预览", k.viewMode == notepad.ViewPreview, func() { c.setActiveViewMode(notepad.ViewPreview) })

				case notepad.LangHTML:
					npDividerV()
					npToolBtn(lucide.Globe(), "浏览器预览", false, c.previewActiveHTMLInBrowser)

				case notepad.LangSQL:
					npDividerV()
					npToolBtn(lucide.Code(), "格式化", false, c.formatActiveSQL)
					npToolBtn(lucide.Minimize2(), "压缩", false, c.minifyActiveSQL)

				case notepad.LangXML:
					npDividerV()
					npToolBtn(lucide.Code(), "格式化", false, c.formatActiveXML)
					npToolBtn(lucide.Minimize2(), "压缩", false, c.minifyActiveXML)
				}

				ui.Box().Style(s.Grow(1))

				if k.splitOn {
					npToolBtn(lucide.Columns2(), "关闭分栏", true, c.closeSplitPane)
				} else {
					npToolBtn(lucide.Columns2(), "分栏对比", false, func() {
						if id := c.activeTabIDSig.Peek(); id != "" {
							c.openSplitWithTab(id, false)
						}
					})
				}
				npToolBtn(lucide.Copy(), "复制全部", false, c.copyActiveContent)
			})
		})
	})
}

func (c *controller) renderMainArea() {
	ui.Row().Style(
		s.Grow(1),
		s.MinHeight(0),
		s.MinWidth(0),
		s.Align(s.Stretch),
		s.AlignSelf(s.Stretch),
	).Children(func() {
		ui.DynamicOn(func() mainViewKey {
			m := c.activeMetaSig.Get()
			spID := c.splitTabIDSig.Get()
			spLarge := false
			if spID != "" {
				if sm, ok := c.tabMetaReactive(spID); ok {
					spLarge = sm.Large
				}
			}
			return mainViewKey{
				tabID:      m.ID,
				large:      m.Large,
				language:   m.Language,
				viewMode:   m.ViewMode,
				splitTabID: spID,
				splitLeft:  c.splitLeftSideSig.Get(),
				splitLarge: spLarge,
			}
		}, func(k mainViewKey) {
			tab, ok := c.activeTabCopy()
			if !ok {
				return
			}
			if k.splitTabID != "" {
				if splitTab, hasSplit := c.splitTabCopy(); hasSplit {
					c.renderSplitContainer(tab, splitTab, k.splitLeft)
					return
				}
			}
			c.renderSingleTabView(tab)
		})
	})
}

func (c *controller) renderSingleTabView(tab notepad.Tab) {
	switch {
	case tab.Large:
		c.renderLargePane(tab)

	case tab.Language == notepad.LangJSON && tab.ViewMode == notepad.ViewTree:
		c.renderJSONTreePane()

	case tab.Language == notepad.LangMarkdown && tab.ViewMode == notepad.ViewPreview:
		c.renderMarkdownPreviewPane(tab)

	case tab.Language == notepad.LangMarkdown && tab.ViewMode == notepad.ViewSplit:
		ui.SplitPercent(
			c.mdSplitPercentSig,
			func() { c.renderEditorPane(tab) },
			func() { c.renderMarkdownPreviewPane(tab) },
		).
			Limits(ui.SplitLimits{FirstMin: 220, SecondMin: 220}).
			Reset(50).
			Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0))

	default:
		c.renderEditorPane(tab)
	}
}

func (c *controller) renderEditorPane(tab notepad.Tab) {
	te := c.ensureTabEditor(tab)
	if te == nil || te.state == nil {
		return
	}
	editor.View(te.state).Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
		s.MinWidth(0),
	)
}

func (c *controller) renderMarkdownPreviewPane(tab notepad.Tab) {
	tabID := tab.ID
	ui.ScrollView().Style(
		s.Grow(1),
		s.MinHeight(0),
		s.MinWidth(0),
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(npEditorBg),
		s.Padding(20, 28),
	).Children(func() {
		ui.Show(func() bool {
			return strings.TrimSpace(c.activeContentSig.Get()) == ""
		}, func() {
			ui.Text("Markdown 预览区域 — 开始输入内容后将实时渲染").Style(s.FontSize(13), s.TextColor(npTextMuted))
		}, func() {
			ui.DynamicOn(func() mdPreviewKey {
				return mdPreviewKey{
					tabID:    tabID,
					filePath: c.activeMetaSig.Get().FilePath,
					fontSize: c.fontSizeSig.Get(),
				}
			}, func(k mdPreviewKey) {
				opts := &markdown.Options{
					Theme: buildMarkdownTheme(k.fontSize),
					OnLink: func(url string) bool {
						if strings.HasPrefix(url, "#") {
							return false // let markdown.View scroll natively to heading anchor
						}
						c.openExternalURL(url)
						return true
					},
					OnTask: func(line int, checked bool) {
						if te := c.tabEditorFor(k.tabID); te != nil && te.buf != nil {
							toggleMarkdownTaskLine(te.buf, line, checked)
						}
					},
				}
				if strings.TrimSpace(k.filePath) != "" {
					opts.LoadImage = markdown.FileImages(filepath.Dir(k.filePath))
				}
				markdown.View(c.activeContentSig, opts).Style(s.Width(s.Fill))
			})
		})
	})
}

func (c *controller) renderStatusBar() {
	lengthMemo := ui.NewMemo(func() string {
		m := c.activeMetaSig.Get()
		if m.ID == "" {
			return ""
		}
		if m.Large {
			lines := c.largeLineCountSig.Get()
			suffix := ""
			if !c.largeIndexDoneSig.Get() {
				suffix = "+"
			}
			return fmt.Sprintf("length: %d   lines: %d%s", m.FileSize, lines, suffix)
		}
		_ = c.editorVerSig.Get()
		te := c.tabEditorFor(m.ID)
		if te != nil && te.state != nil && te.buf != nil {
			_ = te.state.Version()
			snap := te.buf.Snapshot()
			lines := snap.LineCount()
			length := snap.Len()
			if m.EOL == notepad.EOLCRLF && lines > 1 {
				length += lines - 1
			}
			return fmt.Sprintf("length: %d   lines: %d", length, lines)
		}
		st := notepad.ComputeStats(c.activeContentSig.Get(), m.EOL, 0, 0)
		return fmt.Sprintf("length: %d   lines: %d", st.Length, st.Lines)
	})

	posMemo := ui.NewMemo(func() string {
		m := c.activeMetaSig.Get()
		if m.ID == "" {
			return ""
		}
		if m.Large {
			selLine := int(c.largeSelLineSig.Get())
			var byteOff int64
			if c.deps.Notepad != nil {
				if doc := c.deps.Notepad.LargeDoc(m.ID); doc != nil {
					byteOff = doc.LineByteOffset(selLine)
				}
			}
			return fmt.Sprintf("Ln: %d   Col: 1   Pos: %d", selLine+1, byteOff+1)
		}
		_ = c.editorVerSig.Get()
		te := c.tabEditorFor(m.ID)
		if te != nil && te.state != nil && te.buf != nil {
			_ = te.state.Version()
			sels := te.state.Selections()
			p := te.state.CursorPos()
			snap := te.buf.Snapshot()
			lineText := snap.Line(p.Line)
			colRunes := byteOffsetToRuneOffset(lineText, p.Col) + 1
			headOff := snap.Offset(p)
			posVal := headOff + 1
			if m.EOL == notepad.EOLCRLF {
				posVal += p.Line
			}
			selRunes := 0
			if len(sels) > 0 && !sels[len(sels)-1].Empty() {
				last := sels[len(sels)-1]
				selRunes = byteOffsetToRuneOffset(snap.Slice(last.Start(), last.End()), last.End()-last.Start())
			}
			out := fmt.Sprintf("Ln: %d   Col: %d   Pos: %d", p.Line+1, colRunes, posVal)
			if selRunes > 0 {
				out += fmt.Sprintf("   Sel: %d", selRunes)
			}
			return out
		}
		return "Ln: 1   Col: 1   Pos: 1"
	})

	ui.Row().Style(
		s.Height(28),
		s.Padding(0, 12),
		s.Gap(10),
		s.Align(s.Center),
		s.Background(npChromeBg),
		s.NoShrink(true),
	).Children(func() {
		// Document language selector (left, Notepad++ style)
		langPill := ui.ButtonBase().
			PopoverMenuButton(c.buildLanguageMenu, ui.PopoverMenuButtonOptions{
				Placement: ui.Placement{Side: ui.SideTop, Align: s.Start, Offset: 4},
			}).
			Style(
				s.Padding(2, 6), s.Radius(4), s.Align(s.Center),
				s.Background(s.Transparent), s.TextColor(npTextMuted), s.NoShrink(true),
				s.Cursor(s.CursorPointer), s.Hover(s.Background(npHoverBg), s.TextColor(npText)),
			)
		langPill.Children(func() {
			ui.Text(func() string {
				return c.activeMetaSig.Get().Language.Label()
			}).Style(s.FontSize(12), s.NoWrap(true))
		})

		// File path or auto-save indicator
		ui.Text(func() string {
			fp := c.activeMetaSig.Get().FilePath
			if fp != "" {
				return fp
			}
			return "自动存档"
		}).Style(
			s.FontSize(12),
			s.TextColor(npTextMuted),
			s.NoWrap(true),
			s.Ellipsis("…"),
			s.Grow(1),
			s.MinWidth(0),
		)

		// Length & lines
		ui.Text(lengthMemo).Style(
			s.Font(mygoui.MonoFont), s.FontSize(12), s.TextColor(npTextMuted), s.NoWrap(true), s.NoShrink(true),
		)
		npDividerV()

		// Ln / Col / Pos (+ Sel)
		ui.Text(posMemo).Style(
			s.Font(mygoui.MonoFont), s.FontSize(12), s.TextColor(npTextMuted), s.NoWrap(true), s.NoShrink(true),
		)
		npDividerV()

		// Zoom percentage pill (click to reset to 100%)
		npStatusPill(func() string {
			pct := int((c.fontSizeSig.Get()/notepad.DefaultFontSize)*100 + 0.5)
			return fmt.Sprintf("%d%%", pct)
		}, c.resetFontSize)
		npDividerV()

		// EOL toggle pill
		npStatusPill(func() string {
			return c.activeMetaSig.Get().EOL.Label()
		}, c.toggleEOL)
		npDividerV()

		// Encoding selector popover
		encPill := ui.ButtonBase().
			PopoverMenuButton(c.buildEncodingMenu, ui.PopoverMenuButtonOptions{
				Placement: ui.Placement{Side: ui.SideTop, Align: s.End, Offset: 4},
			}).
			Style(
				s.Padding(2, 6), s.Radius(4), s.Align(s.Center),
				s.Background(s.Transparent), s.TextColor(npTextMuted), s.NoShrink(true),
				s.Cursor(s.CursorPointer), s.Hover(s.Background(npHoverBg), s.TextColor(npText)),
			)
		encPill.Children(func() {
			ui.Text(func() string {
				return string(c.activeMetaSig.Get().Encoding)
			}).Style(s.FontSize(12), s.NoWrap(true))
		})
	})
}

func (c *controller) renderDropOverlay() {
	ui.Column().
		PassThrough(true).
		Style(
			s.Position(s.Absolute),
			s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
			s.Padding(24),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Background(npOverlayMask),
		).
		Children(func() {
			ui.Column().Style(
				s.Padding(28, 42),
				s.Gap(8),
				s.Radius(10),
				s.Background(npEditorBg),
				s.BorderWidth(2),
				s.BorderColor(npLink),
				s.Align(s.Center),
			).Children(func() {
				ui.Icon(lucide.FolderOpen()).Style(s.Width(28), s.Height(28), s.TextColor(npLink))
				ui.Text("松开以在 Fancun 记事本中打开").Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(npText))
				ui.Text("支持拖拽任意格式文件与百兆大文件").Style(s.FontSize(12), s.TextColor(npTextMuted))
			})
		})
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
		tab, err := c.deps.Notepad.OpenFile(p)
		if err != nil {
			lastErr = err.Error()
			continue
		}
		if c.windowID != "" && tab.WindowID != c.windowID {
			c.deps.Notepad.MoveTabToWindow(tab.ID, c.windowID, -1)
			c.activeTabIDSig.Set(tab.ID)
		}
		recordOSRecentDocument(tab.FilePath)
		opened++
	}
	if opened > 0 {
		c.refreshFromServiceSync()
	}
	if lastErr != "" {
		c.toasts.Error(c.currentWindow(), "部分文件打开失败："+lastErr)
	} else if opened == 0 && skippedDirs > 0 {
		c.toasts.Warning(c.currentWindow(), "暂不支持直接打开文件夹，请拖入文件")
	}
}

func (c *controller) openFind() {
	tab, ok := c.activeTabCopy()
	if !ok {
		return
	}
	if tab.Large {
		c.largeFindOpenSig.Set(true)
		return
	}
	if st := c.activeEditorState(); st != nil {
		st.Run(editor.Find)
	}
}

func (c *controller) openFindReplace() {
	tab, ok := c.activeTabCopy()
	if !ok || tab.Large {
		return
	}
	if st := c.activeEditorState(); st != nil {
		st.Run(editor.FindReplace)
	}
}

func (c *controller) openGoToLine() {
	tab, ok := c.activeTabCopy()
	if !ok {
		return
	}
	if tab.Large {
		c.largeGotoOpenSig.Set(!c.largeGotoOpenSig.Peek())
		return
	}
	if st := c.activeEditorState(); st != nil {
		st.Run(editor.GoToLine)
	}
}

func (c *controller) createNewTab() {
	if c.deps.Notepad == nil {
		return
	}
	c.deps.Notepad.Flush()
	tab := c.deps.Notepad.NewTabInWindow(c.windowID)
	if c.windowID != "" {
		c.activeTabIDSig.Set(tab.ID)
	}
	c.refreshFromServiceSync()
}

func (c *controller) selectTab(id string) {
	if c.deps.Notepad == nil || id == "" {
		return
	}
	c.deps.Notepad.Flush()
	if c.windowID != "" {
		c.activeTabIDSig.Set(id)
		c.refreshFromServiceSync()
		return
	}
	if c.deps.Notepad.SelectTab(id) {
		c.refreshFromServiceSync()
	}
}

func (c *controller) closeTab(id string) {
	if c.deps.Notepad == nil || id == "" {
		return
	}
	c.requestCloseTabs([]string{id})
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
		c.postUI(func() {
			for _, p := range paths {
				c.openFilePath(p)
			}
		})
	}()
}

func (c *controller) openFilePath(path string) {
	if c.deps.Notepad == nil {
		return
	}
	tab, err := c.deps.Notepad.OpenFile(path)
	if err != nil {
		c.toasts.Error(c.currentWindow(), "打开文件失败："+err.Error())
		return
	}
	if c.windowID != "" && tab.WindowID != c.windowID {
		c.deps.Notepad.MoveTabToWindow(tab.ID, c.windowID, -1)
		c.activeTabIDSig.Set(tab.ID)
	}
	recordOSRecentDocument(tab.FilePath)
	c.refreshFromServiceSync()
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
	saved, err := c.deps.Notepad.SaveTab(tab.ID)
	if err != nil {
		c.toasts.Error(c.currentWindow(), "保存失败："+err.Error())
		return
	}
	recordOSRecentDocument(saved.FilePath)
	if te := c.tabEditorFor(tab.ID); te != nil {
		te.markSaved()
	}
	c.refreshFromServiceSync()
	c.toasts.Success(c.currentWindow(), "已保存")
}

func (c *controller) saveActiveTabAsDialog() {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	c.saveTabAsWithCallback(tab, nil, nil)
}

func (c *controller) toggleWordWrap() {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	if updated, ok := c.deps.Notepad.SetWordWrap(tab.ID, !tab.WordWrap); ok {
		if te := c.tabEditorFor(tab.ID); te != nil && te.state != nil {
			te.state.SoftWrap = updated.WordWrap
			te.state.Refresh()
			c.syncSplitEditorTokensFor(tab.ID, te)
		}
		c.replaceTabInCacheUI(updated)
	}
}

func (c *controller) toggleEOL() {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	next := notepad.EOLLF
	switch tab.EOL {
	case notepad.EOLLF:
		next = notepad.EOLCRLF
	case notepad.EOLCR:
		next = notepad.EOLLF
	default:
		next = notepad.EOLLF
	}
	c.setActiveEOL(next)
}

func (c *controller) setActiveLanguage(lang notepad.Language) {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	if updated, ok := c.deps.Notepad.SetLanguage(tab.ID, lang); ok {
		if te := c.tabEditorFor(tab.ID); te != nil && te.buf != nil {
			te.buf.SetLanguage(resolveEditorLanguage(updated.FilePath, updated.Language))
			te.state.Refresh()
		}
		c.replaceTabInCacheUI(updated)
	}
}

func (c *controller) setActiveViewMode(mode notepad.ViewMode) {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	if mode == notepad.ViewTree {
		c.ensureJSONTreeRootExpanded()
	}
	if updated, ok := c.deps.Notepad.SetViewMode(tab.ID, mode); ok {
		c.replaceTabInCacheUI(updated)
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
	if te := c.tabEditorFor(tab.ID); te != nil {
		te.metaDirty = true
	}
	c.replaceTabInCacheUI(updated)
	c.updateWindowTitleAndEdited()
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
	c.refreshFromServiceSync()
	if tab.Large {
		c.largeEditVerSig.Set(c.largeEditVerSig.Peek() + 1)
	}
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
	c.applyFormattedContentUI(updated)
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
	c.applyFormattedContentUI(updated)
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
	c.applyFormattedContentUI(updated)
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
	c.applyFormattedContentUI(updated)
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
	c.applyFormattedContentUI(updated)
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
	c.applyFormattedContentUI(updated)
	c.toasts.Success(c.currentWindow(), "XML 已压缩")
}

func (c *controller) applyFormattedContentUI(updated notepad.Tab) {
	c.replaceTabInCacheUI(updated)
	if te := c.tabEditorFor(updated.ID); te != nil && te.buf != nil {
		te.buf.SetLanguage(resolveEditorLanguage(updated.FilePath, updated.Language))
		c.replaceTabBufferContentUndoableUI(updated.ID, updated.Content)
	}
	if updated.ID == c.activeTabIDSig.Peek() {
		c.activeContentSig.Set(updated.Content)
		c.editorVerSig.Set(c.editorVerSig.Peek() + 1)
	}
	c.updateWindowTitleAndEdited()
}

func (c *controller) copyActiveContent() {
	if c.deps.CopyText == nil {
		return
	}
	if c.deps.CopyText(c.activeContentSig.Peek()) {
		c.toasts.Success(c.currentWindow(), "已复制全部文本")
	}
}

func (c *controller) copySelectedLargeLine() {
	tab, ok := c.activeTabCopy()
	if !ok || !tab.Large || c.deps.Notepad == nil || c.deps.CopyText == nil {
		return
	}
	doc := c.deps.Notepad.LargeDoc(tab.ID)
	if doc == nil {
		return
	}
	lineIdx := int(c.largeSelLineSig.Peek())
	if line, _ := doc.LineText(lineIdx, false); c.deps.CopyText(line) {
		c.toasts.Success(c.currentWindow(), fmt.Sprintf("已复制第 %d 行", lineIdx+1))
	}
}

func (c *controller) currentFontSize() float32 {
	return notepad.ClampFontSize(c.fontSizeSig.Peek())
}

func (c *controller) currentTheme() notepad.Theme {
	return notepad.NormalizeTheme(c.themeSig.Peek())
}

func (c *controller) setTheme(mode notepad.Theme) {
	mode = notepad.NormalizeTheme(mode)
	if c.themeSig.Peek() == mode {
		return
	}
	c.themeSig.Set(mode)
	if c.deps.Notepad != nil {
		c.deps.Notepad.SetTheme(mode)
	}
}

func (c *controller) adjustFontSize(delta float32) {
	cur := c.fontSizeSig.Peek()
	next := notepad.ClampFontSize(cur + delta)
	if next == cur {
		return
	}
	c.fontSizeSig.Set(next)
	if c.deps.Notepad != nil {
		c.deps.Notepad.SetFontSize(next)
	}
}

func (c *controller) resetFontSize() {
	if c.fontSizeSig.Peek() == notepad.DefaultFontSize {
		return
	}
	c.fontSizeSig.Set(notepad.DefaultFontSize)
	if c.deps.Notepad != nil {
		c.deps.Notepad.SetFontSize(notepad.DefaultFontSize)
	}
}

func (c *controller) previewActiveHTMLInBrowser() {
	tab, ok := c.activeTabCopy()
	if !ok {
		return
	}
	target := tab.FilePath
	if target == "" || tab.Dirty {
		tmpPath := filepath.Join(os.TempDir(), "fancun-notepad-preview.html")
		if err := os.WriteFile(tmpPath, []byte(c.activeContentSig.Peek()), 0o644); err != nil {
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
