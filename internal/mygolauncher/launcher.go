package mygolauncher

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"fancun/internal/clipboardhistory"
	"fancun/internal/contracts"
	"fancun/internal/filesearch"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	"fancun/internal/search"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/glass"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	WindowWidth     = 1080
	CollapsedHeight = 96
	ExpandedHeight  = 640

	fastSearchDebounceDelay = 12 * time.Millisecond
	fileSearchDebounceDelay = 80 * time.Millisecond
	previewDebounceDelay    = 45 * time.Millisecond
	listRowHeight           = 52
	pageJumpStep            = 6
	maxActionSlots          = 4
	maxMetaSlots            = 5
	maxExampleSlots         = 3
	maxIconFailedEntries    = 512
)

type Deps struct {
	ActionDeps
	Search        *search.Service
	FileSearch    *filesearch.Service
	ToggleHotkey  func() string
	OnRequestHide func()
	OnDidResize   func()
	PlaceWindow   func(win *mygo.Window, expanded bool)
}

type launcherRowItem struct {
	Key    string
	Result contracts.SearchResult
}

type previewState struct {
	hasSelected   bool
	result        contracts.SearchResult
	title         string
	subtitle      string
	text          string
	showText      bool
	headerBmp     *ui.Bitmap
	imageBmp      *ui.Bitmap
	showImage     bool
	imageHint     string
	showImageHint bool
	cmdUsage      string
	examples      []string
	metaRows      []contracts.LabelValue
	actions       []contracts.PreviewAction
	emptyPreview  string
}

type Controller struct {
	deps Deps

	mu                 sync.Mutex
	window             *mygo.Window
	uiCtx              *ui.Context
	syncSignals        func()
	syncPending        atomic.Bool
	query              string
	queryDirtyFromCode bool
	hotkey             string
	results            []contracts.SearchResult
	selected           *contracts.SearchResult
	selectedID         string
	lastAction         *contracts.ActionResult
	pendingConfirmKey  string
	confirmTimer       *time.Timer
	lastActionTimer    *time.Timer
	debounceTimer      *time.Timer
	previewTimer       *time.Timer
	searchCancel       context.CancelFunc
	searchSeq          uint64
	previewSeq         uint64
	expanded           bool
	isSearching        bool
	elapsedMs          int64
	wantFocus          bool
	wantSelectAll      bool
	wantCaretEnd       bool
	scrollToSelected   bool
	preview            previewState
	iconBitmaps        *mygoui.BitmapCache
	previewBitmaps     *mygoui.BitmapCache
	iconInFlight       map[string]struct{}
	iconFailed         map[string]struct{}
	iconVersion        uint64
}

func NewController(deps Deps) *Controller {
	hotkey := "Alt+Q"
	if deps.ToggleHotkey != nil {
		if h := strings.TrimSpace(deps.ToggleHotkey()); h != "" {
			hotkey = h
		}
	}
	return &Controller{
		deps:           deps,
		hotkey:         hotkey,
		iconBitmaps:    mygoui.NewBitmapCache(128),
		previewBitmaps: mygoui.NewBitmapCache(32),
		iconInFlight:   make(map[string]struct{}),
		iconFailed:     make(map[string]struct{}),
		preview: previewState{
			emptyPreview: "输入关键词或选择左侧结果查看预览",
		},
	}
}

// CreateWindow builds the frameless transparent GPU-rendered MyGo launcher window.
func (c *Controller) CreateWindow(hidden bool) *mygo.Window {
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         "Fancun",
		Width:         WindowWidth,
		Height:        CollapsedHeight,
		Hidden:        hidden,
		Frameless:     true,
		Transparent:   true,
		AlwaysOnTop:   true,
		SkipTaskbar:   true,
		DisableResize: true,
		CornerRadius:  14,
		Content:       ui.View(c.render),
	})

	c.mu.Lock()
	c.window = win
	expanded := c.expanded
	c.mu.Unlock()

	if c.deps.PlaceWindow != nil && win != nil {
		c.deps.PlaceWindow(win, expanded)
	}
	return win
}

func (c *Controller) Window() *mygo.Window {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.window
}

func (c *Controller) OnShow(reset bool) {
	if c.deps.ToggleHotkey != nil {
		if h := strings.TrimSpace(depsHotkey(c.deps.ToggleHotkey)); h != "" {
			c.mu.Lock()
			c.hotkey = h
			c.mu.Unlock()
		}
	}
	if reset {
		c.Reset()
	} else {
		c.ClearTransientState()
	}

	c.mu.Lock()
	expanded := c.expanded
	c.wantFocus = true
	c.wantSelectAll = true
	c.wantCaretEnd = false
	c.mu.Unlock()

	c.applyWindowSize(expanded)
	c.scheduleSync()
}

func depsHotkey(fn func() string) string {
	if fn == nil {
		return ""
	}
	return fn()
}

func (c *Controller) OnHide() {
	c.ClearTransientState()
	c.mu.Lock()
	if c.previewTimer != nil {
		c.previewTimer.Stop()
		c.previewTimer = nil
	}
	c.previewSeq++
	c.preview.imageBmp = nil
	c.preview.showImage = false
	c.mu.Unlock()
	if c.previewBitmaps != nil {
		c.previewBitmaps.Clear()
	}
	c.scheduleSync()
}

func (c *Controller) Reset() {
	c.mu.Lock()
	if c.debounceTimer != nil {
		c.debounceTimer.Stop()
		c.debounceTimer = nil
	}
	if c.previewTimer != nil {
		c.previewTimer.Stop()
		c.previewTimer = nil
	}
	if c.searchCancel != nil {
		c.searchCancel()
		c.searchCancel = nil
	}
	c.searchSeq++
	c.previewSeq++
	c.query = ""
	c.queryDirtyFromCode = true
	c.results = nil
	c.selected = nil
	c.selectedID = ""
	c.isSearching = false
	c.elapsedMs = 0
	c.scrollToSelected = false
	c.mu.Unlock()

	c.clearPendingConfirmation()
	c.clearLastAction()
	c.syncPreview(contracts.SearchResult{})
	c.updateExpandedAndFooter()
}

func (c *Controller) ClearTransientState() {
	c.clearPendingConfirmation()
	c.clearLastAction()
	c.updateExpandedAndFooter()
}

func (c *Controller) RefreshQuery() {
	c.mu.Lock()
	q := c.query
	c.mu.Unlock()
	if strings.TrimSpace(q) != "" {
		c.runSearch(q, 0)
	}
}

func (c *Controller) MoveSelection(delta int) {
	c.moveSelection(delta, true)
}

func (c *Controller) moveSelection(delta int, wrap bool) {
	c.mu.Lock()
	if len(c.results) == 0 {
		c.selected = nil
		c.selectedID = ""
		c.mu.Unlock()
		c.syncPreview(contracts.SearchResult{})
		c.scheduleSync()
		return
	}
	idx := 0
	for i, r := range c.results {
		if r.ID == c.selectedID {
			idx = i
			break
		}
	}
	n := len(c.results)
	var nextIdx int
	if wrap {
		nextIdx = ((idx+delta)%n + n) % n
	} else {
		nextIdx = idx + delta
		if nextIdx < 0 {
			nextIdx = 0
		}
		if nextIdx >= n {
			nextIdx = n - 1
		}
	}
	next := c.results[nextIdx]
	copied := next
	c.selected = &copied
	c.selectedID = next.ID
	c.scrollToSelected = true
	c.mu.Unlock()

	c.syncPreview(next)
	c.updateExpandedAndFooter()
}

func (c *Controller) handleEscape() {
	c.mu.Lock()
	hasConfirm := c.pendingConfirmKey != ""
	hasQuery := strings.TrimSpace(c.query) != ""
	c.mu.Unlock()

	if hasConfirm {
		c.ClearTransientState()
		return
	}
	if hasQuery {
		c.Reset()
		c.mu.Lock()
		c.wantFocus = true
		c.mu.Unlock()
		c.scheduleSync()
		return
	}
	c.ClearTransientState()
	c.requestHide()
}

func (c *Controller) completeSelectedTrigger() bool {
	c.mu.Lock()
	sel := c.selected
	c.mu.Unlock()
	if sel == nil {
		return false
	}
	if sel.Type == contracts.ResultPluginTrigger {
		if kw := extractTriggerKeyword(sel); kw != "" {
			c.applyCommandSuggestion(kw + " ")
			return true
		}
	}
	for _, act := range sel.Actions {
		if act.ID == "prepare_command" {
			if cmd := strings.TrimSpace(payloadString(act.Payload, "command")); cmd != "" {
				c.applyCommandSuggestion(cmd + " ")
				return true
			}
		}
	}
	return false
}

func (c *Controller) scheduleSync() {
	c.mu.Lock()
	ctx := c.uiCtx
	syncFn := c.syncSignals
	win := c.window
	c.mu.Unlock()

	if ctx != nil && syncFn != nil {
		if c.syncPending.CompareAndSwap(false, true) {
			ctx.Post(func() {
				c.syncPending.Store(false)
				syncFn()
			})
		}
		return
	}
	mygoui.Invalidate(win)
}

type renderSnapshot struct {
	query              string
	queryDirtyFromCode bool
	hotkey             string
	results            []contracts.SearchResult
	selectedID         string
	selectedIdx        int
	selected           *contracts.SearchResult
	lastAction         *contracts.ActionResult
	pendingConfirmKey  string
	expanded           bool
	isSearching        bool
	elapsedMs          int64
	preview            previewState
	wantFocus          bool
	wantSelectAll      bool
	wantCaretEnd       bool
	scrollToSelected   bool
	iconVersion        uint64
}

func (c *Controller) snapshotForRender() renderSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()

	selectedIdx := -1
	if c.selectedID != "" {
		for i, r := range c.results {
			if r.ID == c.selectedID {
				selectedIdx = i
				break
			}
		}
	}

	snap := renderSnapshot{
		query:              c.query,
		queryDirtyFromCode: c.queryDirtyFromCode,
		hotkey:             c.hotkey,
		results:            append([]contracts.SearchResult(nil), c.results...),
		selectedID:         c.selectedID,
		selectedIdx:        selectedIdx,
		pendingConfirmKey:  c.pendingConfirmKey,
		expanded:           c.expanded,
		isSearching:        c.isSearching,
		elapsedMs:          c.elapsedMs,
		preview:            c.preview,
		wantFocus:          c.wantFocus,
		wantSelectAll:      c.wantSelectAll,
		wantCaretEnd:       c.wantCaretEnd,
		scrollToSelected:   c.scrollToSelected,
		iconVersion:        c.iconVersion,
	}
	if c.selected != nil {
		selCopy := *c.selected
		snap.selected = &selCopy
	}
	if c.lastAction != nil {
		actCopy := *c.lastAction
		snap.lastAction = &actCopy
	}
	c.queryDirtyFromCode = false
	c.wantFocus = false
	c.wantSelectAll = false
	c.wantCaretEnd = false
	c.scrollToSelected = false
	return snap
}

func makeLauncherRowItems(results []contracts.SearchResult) []launcherRowItem {
	if len(results) == 0 {
		return nil
	}
	items := make([]launcherRowItem, 0, len(results))
	seen := make(map[string]int, len(results))
	for i, r := range results {
		key := r.ID
		if key == "" {
			key = fmt.Sprintf("row-%d", i)
		}
		if cnt := seen[key]; cnt > 0 {
			seen[key] = cnt + 1
			key = fmt.Sprintf("%s#%d", key, cnt)
		} else {
			seen[key] = 1
		}
		items = append(items, launcherRowItem{
			Key:    key,
			Result: r,
		})
	}
	return items
}

func launcherRowItemsEqual(a, b []launcherRowItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Key != b[i].Key ||
			a[i].Result.Title != b[i].Result.Title ||
			a[i].Result.Subtitle != b[i].Result.Subtitle ||
			a[i].Result.Type != b[i].Result.Type ||
			a[i].Result.Icon != b[i].Result.Icon {
			return false
		}
		aKey, bKey := "", ""
		if a[i].Result.IconAsset != nil {
			aKey = a[i].Result.IconAsset.CacheKey
		}
		if b[i].Result.IconAsset != nil {
			bKey = b[i].Result.IconAsset.CacheKey
		}
		if aKey != bKey {
			return false
		}
	}
	return true
}

func (c *Controller) render() {
	ctx := ui.Current()
	mygoui.Apply()

	initSnap := c.snapshotForRender()

	querySig := ui.NewSignal(initSnap.query)
	hotkeySig := ui.NewSignal(initSnap.hotkey)
	resultsSig := ui.NewSignalFunc(makeLauncherRowItems(initSnap.results), launcherRowItemsEqual)
	selectedIDSig := ui.NewSignal(initSnap.selectedID)
	selectedSig := ui.NewSignalFunc(initSnap.selected, nil)
	previewSig := ui.NewSignalFunc(initSnap.preview, nil)
	lastActionSig := ui.NewSignalFunc(initSnap.lastAction, nil)
	confirmSig := ui.NewSignal(initSnap.pendingConfirmKey)
	expandedSig := ui.NewSignal(initSnap.expanded)
	isSearchingSig := ui.NewSignal(initSnap.isSearching)
	elapsedMsSig := ui.NewSignal(initSnap.elapsedMs)
	iconVersionSig := ui.NewSignal(initSnap.iconVersion)

	var inputEl *ui.TextInputElement
	var listEl *ui.ListElement[launcherRowItem, string]

	applyInputSelection := func(q string, wantFocus, selectAll, caretEnd bool) {
		if inputEl == nil {
			return
		}
		if wantFocus {
			inputEl.Focus()
		}
		if selectAll {
			if n := utf8.RuneCountInString(q); n > 0 {
				inputEl.SetTextSelection(0, n)
			}
		} else if caretEnd {
			n := utf8.RuneCountInString(q)
			inputEl.SetTextSelection(n, n)
		}
	}

	syncSignalsOnUI := func() {
		snap := c.snapshotForRender()
		if snap.queryDirtyFromCode {
			querySig.Set(snap.query)
		}
		hotkeySig.Set(snap.hotkey)
		resultsSig.Set(makeLauncherRowItems(snap.results))
		selectedIDSig.Set(snap.selectedID)
		selectedSig.Set(snap.selected)
		previewSig.Set(snap.preview)
		lastActionSig.Set(snap.lastAction)
		confirmSig.Set(snap.pendingConfirmKey)
		expandedSig.Set(snap.expanded)
		isSearchingSig.Set(snap.isSearching)
		elapsedMsSig.Set(snap.elapsedMs)
		iconVersionSig.Set(snap.iconVersion)

		applyInputSelection(snap.query, snap.wantFocus, snap.wantSelectAll, snap.wantCaretEnd)

		if snap.scrollToSelected && listEl != nil && snap.selectedIdx >= 0 {
			first, last := listEl.Visible()
			if snap.selectedIdx == 0 {
				listEl.ScrollTo(0, s.Start)
			} else if last < first || snap.selectedIdx < first || snap.selectedIdx > last {
				listEl.ScrollTo(snap.selectedIdx, s.Center)
			}
		}
	}

	c.mu.Lock()
	c.uiCtx = ctx
	c.syncSignals = syncSignalsOnUI
	c.mu.Unlock()
	c.syncPending.Store(false)

	ui.OnCleanup(func() {
		c.mu.Lock()
		if c.uiCtx == ctx {
			c.uiCtx = nil
			c.syncSignals = nil
		}
		c.mu.Unlock()
	})

	isComposing := func() bool {
		return inputEl != nil && inputEl.Composing()
	}

	// Window-level shortcuts for navigation and closing when focus is outside input
	// or for keys not consumed by TextInputBase.
	ui.Shortcut(0, ui.KeyEscape, func() {
		if isComposing() {
			return
		}
		c.handleEscape()
		syncSignalsOnUI()
	})
	ui.Shortcut(0, ui.KeyDown, func() {
		if isComposing() {
			return
		}
		c.MoveSelection(1)
		syncSignalsOnUI()
	})
	ui.Shortcut(0, ui.KeyUp, func() {
		if isComposing() {
			return
		}
		c.MoveSelection(-1)
		syncSignalsOnUI()
	})
	ui.Shortcut(0, ui.KeyPageDown, func() {
		if isComposing() {
			return
		}
		c.moveSelection(pageJumpStep, false)
		syncSignalsOnUI()
	})
	ui.Shortcut(0, ui.KeyPageUp, func() {
		if isComposing() {
			return
		}
		c.moveSelection(-pageJumpStep, false)
		syncSignalsOnUI()
	})
	ui.Shortcut(0, ui.KeyTab, func() {
		if isComposing() {
			return
		}
		if c.completeSelectedTrigger() {
			syncSignalsOnUI()
		}
	})
	ui.Shortcut(0, ui.KeyEnter, func() {
		if isComposing() {
			return
		}
		c.runSelectedPrimary()
		syncSignalsOnUI()
	})
	ui.Shortcut(ui.Cmd, ui.KeyEnter, func() {
		if isComposing() {
			return
		}
		c.runSelectedOpenParent()
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyC, func() {
		if isComposing() {
			return
		}
		c.runSelectedCopyPath()
	})

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(6)).Children(func() {
		card := ui.Column().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Radius(14),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
			s.Shadow(s.BoxShadow{
				Y:     8,
				Blur:  24,
				Color: s.LightDark(s.RGBA(0, 0, 0, 0.14), s.RGBA(0, 0, 0, 0.42)),
			}),
			s.Overflow(s.Clip),
		)
		if ctx.NativeGlassSupported() {
			card.Material(glass.Glass{
				Clarity: 0.42,
				Tint:    s.LightDark(s.RGBA(255, 255, 255, 0.72), s.RGBA(24, 26, 32, 0.76)),
				Native:  true,
			})
		}

		card.Children(func() {
			// Search Bar
			ui.Row().Style(
				s.Height(70),
				s.Padding(12, 18),
				s.Gap(12),
				s.Align(s.Center),
				s.Background(s.Palette.Surface),
				s.NoShrink(true),
			).Children(func() {
				ui.Icon(lucide.Search()).Style(
					s.Width(19),
					s.Height(19),
					s.NoShrink(true),
					s.TextColor(func() s.Color {
						if isSearchingSig.Get() {
							return s.Palette.Accent
						}
						return s.Palette.TextMuted
					}),
				)

				inputEl = ui.TextInputBase(querySig).
					Placeholder("搜索，或输入命令：jsondiff / hosts / clip token / wf ...").
					OnTextKey(func(k ui.TextKey) bool {
						if isComposing() {
							return false
						}
						if k.Mods == ui.Cmd && k.Key == ui.KeyEnter {
							return c.runSelectedOpenParent()
						}
						if k.Mods == (ui.Cmd|ui.Shift) && k.Key == ui.KeyC {
							return c.runSelectedCopyPath()
						}
						if k.Mods != 0 {
							return false
						}
						switch k.Key {
						case ui.KeyDown:
							c.MoveSelection(1)
							syncSignalsOnUI()
							return true
						case ui.KeyUp:
							c.MoveSelection(-1)
							syncSignalsOnUI()
							return true
						case ui.KeyPageDown:
							c.moveSelection(pageJumpStep, false)
							syncSignalsOnUI()
							return true
						case ui.KeyPageUp:
							c.moveSelection(-pageJumpStep, false)
							syncSignalsOnUI()
							return true
						case ui.KeyTab:
							if c.completeSelectedTrigger() {
								syncSignalsOnUI()
								return true
							}
							return false
						case ui.KeyEnter:
							c.runSelectedPrimary()
							syncSignalsOnUI()
							return true
						case ui.KeyEscape:
							c.handleEscape()
							syncSignalsOnUI()
							return true
						}
						return false
					}).
					OnChange(func() {
						c.handleQueryChanged(querySig.Peek())
						syncSignalsOnUI()
					})

				inputElem := inputEl.FocusRing(false).Style(
					s.FontSize(16),
					s.TextColor(s.Palette.Text),
					s.PlaceholderColor(s.Palette.TextMuted),
					s.Background(s.Transparent),
					s.BorderWidth(0),
					s.Grow(1),
					s.MinWidth(0),
				)
				if initSnap.wantFocus {
					inputElem.AutoFocus()
				}

				ui.Row().Style(
					s.Padding(3, 8),
					s.Radius(6),
					s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.045), s.RGBA(255, 255, 255, 0.08))),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Border),
					s.Align(s.Center),
					s.NoShrink(true),
				).Children(func() {
					ui.Text(hotkeySig).Style(
						s.Font(mygoui.MonoFont),
						s.FontSize(11),
						s.FontWeight(s.Semibold),
						s.TextColor(s.Palette.TextMuted),
						s.NoWrap(true),
					)
				})
			})

			// Expanded body or collapsed shimmer bar
			ui.Show(expandedSig, func() {
				mygoui.ShimmerBar(isSearchingSig, s.Palette.Accent)

				// Body: Left virtualized list + Right preview pane
				ui.Row().Style(
					s.Grow(1),
					s.MinHeight(0),
					s.Align(s.Stretch),
					s.Overflow(s.Clip),
				).Children(func() {
					c.renderLeftPane(querySig, resultsSig, selectedIDSig, isSearchingSig, iconVersionSig, &listEl, syncSignalsOnUI)
					mygoui.DividerV()
					c.renderRightPane(ctx, previewSig, iconVersionSig, syncSignalsOnUI)
				})

				mygoui.DividerH()
				c.renderFooter(selectedSig, previewSig, lastActionSig, confirmSig, elapsedMsSig)
			}, func() {
				ui.Show(isSearchingSig, func() {
					mygoui.ShimmerBar(isSearchingSig, s.Palette.Accent)
				})
			})
		})
	})

	if initSnap.wantSelectAll || initSnap.wantCaretEnd {
		q := initSnap.query
		selAll := initSnap.wantSelectAll
		caretEnd := initSnap.wantCaretEnd
		ctx.Post(func() {
			applyInputSelection(q, false, selAll, caretEnd)
		})
	}
}

func (c *Controller) renderLeftPane(
	querySig *ui.Signal[string],
	resultsSig *ui.Signal[[]launcherRowItem],
	selectedIDSig *ui.Signal[string],
	isSearchingSig *ui.Signal[bool],
	iconVersionSig *ui.Signal[uint64],
	activeListOut **ui.ListElement[launcherRowItem, string],
	syncSignalsOnUI func(),
) {
	countLabel := ui.NewMemoFunc(func() string {
		n := len(resultsSig.Get())
		if n == 0 && isSearchingSig.Get() {
			return "搜索中..."
		}
		return fmt.Sprintf("%d", n)
	}, nil)

	emptyMsg := ui.NewMemoFunc(func() string {
		if isSearchingSig.Get() {
			return "正在搜索线索..."
		}
		return "没有找到匹配线索"
	}, nil)

	hasResults := ui.NewMemo(func() bool {
		return len(resultsSig.Get()) > 0
	})

	ui.Column().Style(
		s.Width(s.Percent(52)),
		s.AlignSelf(s.Stretch),
		s.MinHeight(0),
		s.Padding(14, 14, 14, 18),
		s.Gap(4),
		s.Background(s.Palette.Background),
		s.Overflow(s.Clip),
	).Children(func() {
		ui.Row().Style(
			s.Align(s.Center),
			s.Padding(2, 6, 8, 6),
			s.NoShrink(true),
		).Children(func() {
			ui.Text("搜索结果").Style(
				s.FontSize(12),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.Text),
				s.Grow(1),
				s.NoWrap(true),
			)
			ui.Row().Style(
				s.Padding(2, 7),
				s.Radius(5),
				s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.05), s.RGBA(255, 255, 255, 0.08))),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.Align(s.Center),
				s.NoShrink(true),
			).Children(func() {
				ui.Text(countLabel).Style(
					s.FontSize(11),
					s.FontWeight(s.Medium),
					s.TextColor(s.Palette.TextMuted),
					s.NoWrap(true),
				)
			})
		})

		ui.Show(hasResults, func() {
			list := ui.List(resultsSig, func(item launcherRowItem) string {
				return item.Key
			}, func(item launcherRowItem, r ui.ListRow) {
				c.renderResultRow(item, r, querySig, iconVersionSig)
			}).
				RowHeight(listRowHeight).
				Select(selectedIDSig).
				RowLabel(func(item launcherRowItem) string {
					return mygoui.SingleLineText(item.Result.Title)
				}).
				KeepAccent().
				SelectionColor(s.Palette.Accent.Alpha(0.11)).
				SelectionTextColor(s.Palette.Text).
				RowStyle(s.Of(
					s.Radius(8),
					s.Cursor(s.CursorPointer),
				)).
				OnActivate(func(item launcherRowItem) {
					copied := item.Result
					c.selectResult(copied)
					c.runPrimaryOrCommand(&copied)
					syncSignalsOnUI()
				})

			list.OnChange(func() {
				if c.selectByID(selectedIDSig.Peek()) {
					syncSignalsOnUI()
				}
			})
			list.Style(
				s.Grow(1),
				s.MinHeight(0),
				s.AlignSelf(s.Stretch),
			)

			*activeListOut = list
			ui.OnCleanup(func() {
				if *activeListOut == list {
					*activeListOut = nil
				}
			})
		}, func() {
			ui.Column().Style(
				s.Grow(1),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Gap(8),
			).Children(func() {
				ui.Icon(lucide.Search()).Style(s.Width(22), s.Height(22), s.TextColor(s.Palette.TextMuted))
				ui.Text(emptyMsg).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
			})
		})
	})
}

func (c *Controller) renderResultRow(
	item launcherRowItem,
	r ui.ListRow,
	querySig *ui.Signal[string],
	iconVersionSig *ui.Signal[uint64],
) {
	res := item.Result
	title := mygoui.SingleLineText(res.Title)
	subtitle := mygoui.SingleLineText(res.Subtitle)

	titleSpans := ui.NewMemoFunc(func() []ui.Span {
		q := querySig.Get()
		if spans := highlightTitleSpans(title, q, nil); len(spans) > 0 {
			return spans
		}
		return []ui.Span{{
			Text:  title,
			Style: s.Of(s.TextColor(s.Palette.Text), s.FontWeight(s.Semibold)),
		}}
	}, nil)

	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(listRowHeight),
		s.Padding(6, 10, 6, 8),
		s.Gap(9),
		s.Align(s.Center),
		s.Radius(8),
		s.BorderWidth(1),
		s.BorderColor(func() s.Color {
			if r.Selected() {
				return s.Palette.Accent.Alpha(0.35)
			}
			return s.Transparent
		}),
		s.Hover(s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.03), s.RGBA(255, 255, 255, 0.04)))),
	).Children(func() {
		ui.Show(r.Selected, func() {
			mygoui.AccentPill(s.Palette.Accent, 20)
		}, func() {
			ui.Box().Style(s.Width(3), s.Height(20), s.NoShrink(true))
		})

		ui.Row().Style(
			s.Width(32),
			s.Height(32),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Radius(8),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border.Alpha(0.7)),
			s.NoShrink(true),
		).Children(func() {
			if hasShellIconAsset(res) {
				ui.Dynamic(func() {
					_ = iconVersionSig.Get()
					if bmp := c.cachedIconBitmap(res); bmp != nil {
						ui.Image(bmp).Fit(ui.Contain).Style(s.Width(22), s.Height(22))
					} else {
						vis := resultIconVisual(res, nil)
						ui.Icon(vis.glyph).Style(s.Width(18), s.Height(18), s.TextColor(vis.color))
					}
				})
			} else {
				vis := resultIconVisual(res, nil)
				ui.Icon(vis.glyph).Style(s.Width(18), s.Height(18), s.TextColor(vis.color))
			}
		})

		ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Spans(titleSpans).Style(
				s.FontSize(13.5),
				s.SingleLine(true),
				s.Ellipsis("…"),
			)
			if subtitle != "" {
				ui.Text(subtitle).Style(
					s.FontSize(11.5),
					s.TextColor(s.Palette.TextMuted),
					s.SingleLine(true),
					s.Ellipsis("…"),
				)
			}
		})
	})
}

func (c *Controller) renderRightPane(
	ctx *ui.Context,
	previewSig *ui.Signal[previewState],
	iconVersionSig *ui.Signal[uint64],
	syncSignalsOnUI func(),
) {
	ui.Column().Style(
		s.Grow(1),
		s.MinWidth(0),
		s.AlignSelf(s.Stretch),
		s.MinHeight(0),
		s.Padding(16, 18),
		s.Background(s.Palette.Surface),
		s.Overflow(s.Clip),
	).Children(func() {
		ui.Dynamic(func() {
			pv := previewSig.Get()
			if !pv.hasSelected {
				emptyMsg := pv.emptyPreview
				if emptyMsg == "" {
					emptyMsg = "输入关键词或选择左侧结果查看预览"
				}
				ui.Column().Style(
					s.Grow(1),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Gap(8),
				).Children(func() {
					ui.Icon(lucide.Search()).Style(s.Width(24), s.Height(24), s.TextColor(s.Palette.TextMuted))
					ui.Text(emptyMsg).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true))
					ui.Text("支持文件、应用、剪贴板、截图、工作流与内置命令").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
				})
				return
			}

			ui.Column().Style(s.Gap(12), s.Grow(1), s.MinHeight(0), s.AlignSelf(s.Stretch)).Children(func() {
				// Preview Header
				ui.Row().Style(s.Gap(12), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Row().Style(
						s.Width(42),
						s.Height(42),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Radius(10),
						s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.035), s.RGBA(255, 255, 255, 0.06))),
						s.BorderWidth(1),
						s.BorderColor(s.Palette.Border.Alpha(0.75)),
						s.NoShrink(true),
					).Children(func() {
						ui.Dynamic(func() {
							_ = iconVersionSig.Get()
							bmp := pv.headerBmp
							if bmp == nil {
								bmp = c.cachedIconBitmap(pv.result)
							}
							if bmp != nil {
								ui.Image(bmp).Fit(ui.Contain).Style(s.Width(28), s.Height(28))
								return
							}
							tk := mygoui.TokensFrom(ctx.Theme())
							vis := resultIconVisual(pv.result, tk)
							glyph := vis.glyph
							if glyph == nil {
								glyph = lucide.FileText()
							}
							col := vis.color
							if !col.IsSet() {
								col = s.Palette.Accent
							}
							ui.Icon(glyph).Style(s.Width(22), s.Height(22), s.TextColor(col))
						})
					})

					ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Text(pv.title).Style(
							s.FontSize(15),
							s.FontWeight(s.Semibold),
							s.TextColor(s.Palette.Text),
							s.SingleLine(true),
							s.Ellipsis("…"),
						)
						if pv.subtitle != "" {
							ui.Text(pv.subtitle).Style(
								s.FontSize(12),
								s.TextColor(s.Palette.TextMuted),
								s.SingleLine(true),
								s.Ellipsis("…"),
							)
						}
					})
				})

				mygoui.DividerH()

				// Scrollable preview body
				ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Column().Style(
						s.Gap(10),
						s.Padding(0, 2, 4, 0),
						s.AlignSelf(s.Stretch),
					).Children(func() {
						if pv.showImage && pv.imageBmp != nil {
							ui.Column().Style(
								s.Padding(8),
								s.Radius(8),
								s.Background(s.Palette.Background),
								s.BorderWidth(1),
								s.BorderColor(s.Palette.Border.Alpha(0.75)),
								s.AlignSelf(s.Stretch),
								s.NoShrink(true),
							).Children(func() {
								ui.Image(pv.imageBmp).Fit(ui.Contain).Style(
									s.Height(124),
									s.Width(s.Percent(100)),
									s.Radius(8),
								)
							})
						} else if pv.showImageHint {
							ui.Row().Style(
								s.Padding(12),
								s.Gap(8),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Radius(8),
								s.Background(s.Palette.Background),
								s.BorderWidth(1),
								s.BorderColor(s.Palette.Border.Alpha(0.75)),
								s.AlignSelf(s.Stretch),
								s.NoShrink(true),
							).Children(func() {
								ui.Icon(lucide.Image()).Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
								ui.Text(mygoui.SingleLineText(pv.imageHint)).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
							})
						}

						if pv.showText {
							if mygoui.LooksLikeJSON(pv.text) {
								textCopy := pv.text
								mygoui.JSONBlock(func() string { return textCopy }, 12.5)
							} else {
								ui.Column().Style(
									s.Padding(12),
									s.Radius(8),
									s.Background(s.Palette.Background),
									s.BorderWidth(1),
									s.BorderColor(s.Palette.Border.Alpha(0.75)),
									s.AlignSelf(s.Stretch),
									s.NoShrink(true),
								).Children(func() {
									ui.Text(pv.text).Style(
										s.Font(mygoui.MonoFont),
										s.FontSize(12.5),
										s.TextColor(s.Palette.Text),
										s.AlignSelf(s.Stretch),
									)
								})
							}
						}

						if pv.cmdUsage != "" {
							ui.Column().Style(
								s.Padding(10, 12),
								s.Gap(8),
								s.Radius(8),
								s.Background(s.Palette.Accent.Alpha(0.08)),
								s.BorderWidth(1),
								s.BorderColor(s.Palette.Accent.Alpha(0.28)),
								s.AlignSelf(s.Stretch),
								s.NoShrink(true),
							).Children(func() {
								ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
									ui.Icon(lucide.Terminal()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.Accent), s.NoShrink(true))
									ui.Text(mygoui.SingleLineText(pv.cmdUsage)).Style(
										s.Font(mygoui.MonoFont),
										s.FontSize(12),
										s.FontWeight(s.Semibold),
										s.TextColor(s.Palette.Text),
										s.Grow(1),
										s.MinWidth(0),
										s.NoWrap(true),
									)
								})
								if len(pv.examples) > 0 {
									ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
										for _, ex := range pv.examples {
											example := ex
											mygoui.Button(example, mygoui.ButtonProps{
												Variant: mygoui.BtnDefault,
												Size:    mygoui.SizeSmall,
												OnClick: func() {
													c.applyCommandSuggestion(example)
													syncSignalsOnUI()
												},
											})
										}
									})
								}
							})
						}

						if len(pv.metaRows) > 0 {
							ui.Column().Style(s.Gap(6), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
								for i, row := range pv.metaRows {
									if i >= maxMetaSlots {
										break
									}
									mygoui.MetaRow(row.Label, row.Value)
								}
							})
						}
					})
				})
			})
		})
	})
}

func (c *Controller) renderFooter(
	selectedSig *ui.Signal[*contracts.SearchResult],
	previewSig *ui.Signal[previewState],
	lastActionSig *ui.Signal[*contracts.ActionResult],
	confirmSig *ui.Signal[string],
	elapsedMsSig *ui.Signal[int64],
) {
	statusText := ui.NewMemoFunc(func() string {
		if la := lastActionSig.Get(); la != nil {
			return mygoui.SingleLineText(la.Message)
		}
		text := fmt.Sprintf("搜索耗时 %d 毫秒", elapsedMsSig.Get())
		if sel := selectedSig.Get(); sel != nil && len(sel.Actions) > 0 {
			text += "  ·  按 Enter " + mygoui.SingleLineText(sel.Actions[0].Label)
		}
		return text
	}, nil)

	statusColor := func() s.Color {
		if la := lastActionSig.Get(); la != nil {
			switch {
			case la.RequiresConfirmation:
				return s.Palette.Warning
			case !la.OK:
				return s.Palette.Danger
			default:
				return s.Palette.Accent
			}
		}
		if confirmSig.Get() != "" {
			return s.Palette.Warning
		}
		return s.Palette.TextMuted
	}

	ui.Row().Style(
		s.Height(46),
		s.Padding(0, 18),
		s.Gap(12),
		s.Align(s.Center),
		s.Background(s.Palette.Background),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(statusText).Style(
			s.FontSize(12),
			s.TextColor(statusColor),
			s.Grow(1),
			s.MinWidth(0),
			s.SingleLine(true),
			s.Ellipsis("…"),
		)

		ui.Dynamic(func() {
			pv := previewSig.Get()
			if len(pv.actions) == 0 {
				return
			}
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				limit := min(len(pv.actions), maxActionSlots)
				for i := limit - 1; i >= 0; i-- {
					idx := i
					act := pv.actions[idx]
					isPrimary := idx == 0
					shortcutHint := actionShortcutHint(act, isPrimary)

					var btnStyle s.Attr
					if isPrimary {
						btnStyle = s.Of(
							s.Background(s.Palette.Accent),
							s.TextColor(s.Palette.AccentText),
							s.Hover(s.Background(s.Palette.AccentHover)),
							s.Pressed(s.Background(s.Palette.AccentPressed)),
						)
					} else {
						btnStyle = s.Of(
							s.Background(s.Palette.Surface),
							s.BorderWidth(1),
							s.BorderColor(s.Palette.Border),
							s.TextColor(s.Palette.Text),
							s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.Accent)),
							s.Pressed(s.Background(s.Palette.SurfacePressed)),
						)
					}

					btn := ui.ButtonBase().
						Label(act.Label).
						OnClick(func() {
							copied := act
							go c.triggerAction(copied)
						}).
						Style(
							s.Padding(4, 9),
							s.Gap(6),
							s.Radius(6),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.FontSize(12),
							s.FontWeight(s.Medium),
							s.NoShrink(true),
							s.Cursor(s.CursorPointer),
							btnStyle,
						)
					btn.Children(func() {
						ui.Text(act.Label).Style(s.NoWrap(true))
						if shortcutHint != "" {
							mygoui.KbdChip(shortcutHint, isPrimary)
						}
					})
				}
			})
		})
	})
}

func hasShellIconAsset(r contracts.SearchResult) bool {
	return r.IconAsset != nil && r.IconAsset.Kind == "windows-shell" && r.IconAsset.CacheKey != ""
}

// cachedIconBitmap returns a cached bitmap immediately if decoded, otherwise
// schedules an asynchronous off-UI-thread decode without blocking rendering.
func (c *Controller) cachedIconBitmap(r contracts.SearchResult) *ui.Bitmap {
	if !hasShellIconAsset(r) || c.deps.FileSearch == nil {
		return nil
	}
	cacheKey := r.IconAsset.CacheKey
	if bmp, ok := c.iconBitmaps.Get(cacheKey); ok {
		return bmp
	}
	c.requestIconBitmapAsync(cacheKey)
	return nil
}

func (c *Controller) requestIconBitmapAsync(cacheKey string) {
	if cacheKey == "" || c.deps.FileSearch == nil {
		return
	}
	c.mu.Lock()
	if _, pending := c.iconInFlight[cacheKey]; pending {
		c.mu.Unlock()
		return
	}
	if _, failed := c.iconFailed[cacheKey]; failed {
		c.mu.Unlock()
		return
	}
	c.iconInFlight[cacheKey] = struct{}{}
	fs := c.deps.FileSearch
	c.mu.Unlock()

	go func() {
		pngBytes, ok := fs.ResolveFileIconPNG(cacheKey)
		var bmp *ui.Bitmap
		if ok && len(pngBytes) > 0 {
			bmp = mygoui.DecodeImageBytes(pngBytes)
		}

		c.mu.Lock()
		delete(c.iconInFlight, cacheKey)
		if bmp != nil {
			c.iconBitmaps.Set(cacheKey, bmp)
			c.iconVersion++
			if c.selected != nil && hasShellIconAsset(*c.selected) && c.selected.IconAsset.CacheKey == cacheKey {
				c.preview.headerBmp = bmp
			}
			c.mu.Unlock()
			c.scheduleSync()
			return
		}
		if len(c.iconFailed) >= maxIconFailedEntries {
			c.iconFailed = make(map[string]struct{})
		}
		c.iconFailed[cacheKey] = struct{}{}
		c.mu.Unlock()
	}()
}

func (c *Controller) selectResult(sel contracts.SearchResult) {
	c.mu.Lock()
	if sel.ID == "" {
		c.selected = nil
		c.selectedID = ""
	} else {
		copied := sel
		c.selected = &copied
		c.selectedID = sel.ID
	}
	c.mu.Unlock()

	c.syncPreview(sel)
	c.updateExpandedAndFooter()
}

func (c *Controller) selectByID(id string) bool {
	if id == "" {
		return false
	}
	c.mu.Lock()
	if id == c.selectedID {
		c.mu.Unlock()
		return false
	}
	var found *contracts.SearchResult
	for i := range c.results {
		if c.results[i].ID == id {
			copied := c.results[i]
			found = &copied
			break
		}
	}
	if found == nil {
		c.mu.Unlock()
		return false
	}
	c.selected = found
	c.selectedID = found.ID
	c.mu.Unlock()

	c.syncPreview(*found)
	c.updateExpandedAndFooter()
	return true
}

func (c *Controller) runSelectedPrimary() {
	c.mu.Lock()
	sel := c.selected
	c.mu.Unlock()
	c.runPrimaryOrCommand(sel)
}

func (c *Controller) runSelectedOpenParent() bool {
	return c.runSelectedActionMatching(isOpenParentAction)
}

func (c *Controller) runSelectedCopyPath() bool {
	return c.runSelectedActionMatching(isCopyPathAction)
}

func (c *Controller) runSelectedActionMatching(match func(contracts.PreviewAction) bool) bool {
	c.mu.Lock()
	sel := c.selected
	c.mu.Unlock()
	if sel == nil {
		return false
	}
	for _, act := range sel.Actions {
		if match(act) {
			copied := act
			go c.triggerAction(copied)
			return true
		}
	}
	return false
}

func isOpenParentAction(act contracts.PreviewAction) bool {
	return act.Kind == contracts.ActionOpenParent || strings.EqualFold(strings.TrimSpace(act.ID), "open_parent")
}

func isCopyPathAction(act contracts.PreviewAction) bool {
	if strings.EqualFold(strings.TrimSpace(act.ID), "copy_path") {
		return true
	}
	return act.Kind == contracts.ActionCopy && strings.Contains(act.Label, "复制路径")
}

func actionShortcutHint(act contracts.PreviewAction, isPrimary bool) string {
	sc := strings.TrimSpace(act.Shortcut)
	if isOpenParentAction(act) && (sc == "" || strings.EqualFold(sc, "ctrl+enter")) {
		return (ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyEnter}).String()
	}
	if isCopyPathAction(act) && (sc == "" || strings.EqualFold(sc, "ctrl+shift+c")) {
		return (ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyC}).String()
	}
	if sc != "" {
		return sc
	}
	if isPrimary {
		return "Enter"
	}
	return ""
}

func (c *Controller) runPrimaryOrCommand(result *contracts.SearchResult) {
	if result == nil {
		return
	}
	if result.Type == contracts.ResultPluginTrigger {
		if kw := extractTriggerKeyword(result); kw != "" {
			c.applyCommandSuggestion(kw + " ")
			return
		}
	}
	if len(result.Actions) > 0 {
		go c.triggerAction(result.Actions[0])
	}
}

func (c *Controller) handleQueryChanged(query string) {
	c.mu.Lock()
	c.query = query
	if c.debounceTimer != nil {
		c.debounceTimer.Stop()
		c.debounceTimer = nil
	}
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		if c.searchCancel != nil {
			c.searchCancel()
			c.searchCancel = nil
		}
		if c.previewTimer != nil {
			c.previewTimer.Stop()
			c.previewTimer = nil
		}
		c.searchSeq++
		c.previewSeq++
		c.results = nil
		c.selected = nil
		c.selectedID = ""
		c.isSearching = false
		c.elapsedMs = 0
		c.mu.Unlock()

		c.clearPendingConfirmation()
		c.syncPreview(contracts.SearchResult{})
		c.updateExpandedAndFooter()
		return
	}

	c.isSearching = true
	c.preview.emptyPreview = "正在检索结果..."
	c.debounceTimer = time.AfterFunc(fastSearchDebounceDelay, func() {
		c.runSearch(query, fileSearchDebounceDelay)
	})
	c.mu.Unlock()

	c.updateExpandedAndFooter()
}

func (c *Controller) runSearch(query string, fileDelay time.Duration) {
	c.mu.Lock()
	if c.searchCancel != nil {
		c.searchCancel()
		c.searchCancel = nil
	}
	c.searchSeq++
	seq := c.searchSeq
	ctx, cancel := context.WithCancel(context.Background())
	c.searchCancel = cancel
	c.isSearching = true
	svc := c.deps.Search
	c.mu.Unlock()

	c.clearPendingConfirmation()

	if svc == nil {
		cancel()
		c.applySearchResponse(seq, query, contracts.SearchResponse{Query: query}, true)
		return
	}

	go func() {
		defer cancel()
		finalResp := svc.SearchWithFileDelay(ctx, query, fileDelay, func(partial contracts.SearchResponse) {
			c.applySearchResponse(seq, query, partial, false)
		})
		if ctx.Err() != nil {
			return
		}
		c.applySearchResponse(seq, query, finalResp, true)
	}()
}

func (c *Controller) applySearchResponse(seq uint64, query string, resp contracts.SearchResponse, final bool) {
	c.mu.Lock()
	if seq != c.searchSeq {
		c.mu.Unlock()
		return
	}
	c.results = resp.Results
	c.elapsedMs = resp.Elapsed
	if final {
		c.isSearching = false
	}

	prevSelectedID := c.selectedID
	var chosen contracts.SearchResult
	hasChosen := false
	if c.selectedID != "" {
		for _, r := range resp.Results {
			if r.ID == c.selectedID {
				chosen = r
				hasChosen = true
				break
			}
		}
	}
	if !hasChosen && len(resp.Results) > 0 {
		chosen = resp.Results[0]
		hasChosen = true
	}
	if hasChosen {
		copied := chosen
		c.selected = &copied
		c.selectedID = chosen.ID
		if c.selectedID != prevSelectedID {
			c.scrollToSelected = true
		}
	} else {
		c.selected = nil
		c.selectedID = ""
	}
	if c.isSearching && len(resp.Results) == 0 {
		c.preview.emptyPreview = "正在检索结果..."
	} else {
		c.preview.emptyPreview = "输入关键词或选择左侧结果查看预览"
	}
	c.mu.Unlock()

	c.syncPreview(chosen)
	c.updateExpandedAndFooter()
}

func (c *Controller) syncPreview(sel contracts.SearchResult) {
	if sel.ID == "" {
		c.mu.Lock()
		if c.previewTimer != nil {
			c.previewTimer.Stop()
			c.previewTimer = nil
		}
		c.previewSeq++
		emptyMsg := c.preview.emptyPreview
		if emptyMsg == "" {
			emptyMsg = "输入关键词或选择左侧结果查看预览"
		}
		c.preview = previewState{
			emptyPreview: emptyMsg,
		}
		c.mu.Unlock()
		return
	}

	title := sel.Preview.Title
	if title == "" {
		title = sel.Title
	}
	title = mygoui.SingleLineText(title)

	sub := ""
	if sel.Type == contracts.ResultFile && sel.Preview.Text != "" {
		sub = sel.Preview.Text
	} else if sel.Preview.Subtitle != "" {
		sub = sel.Preview.Subtitle
	} else {
		sub = sel.Subtitle
	}
	sub = mygoui.SingleLineText(sub)

	headerBmp := c.cachedIconBitmap(sel)

	showTxt := sel.Type != contracts.ResultFile && sel.Preview.Kind != contracts.PreviewImage && strings.TrimSpace(sel.Preview.Text) != ""
	txt := ""
	if showTxt {
		txt = sel.Preview.Text
		if runes := []rune(txt); len(runes) > 900 {
			txt = string(runes[:900]) + "\n..."
		}
	}

	usage, examples := extractCommandExamples(sel)
	if len(examples) > maxExampleSlots {
		examples = examples[:maxExampleSlots]
	}

	metaRows := make([]contracts.LabelValue, 0, len(sel.Preview.Meta)+len(sel.Preview.Evidence))
	for _, m := range sel.Preview.Meta {
		metaRows = append(metaRows, contracts.LabelValue{
			Label: mygoui.SingleLineText(m.Label),
			Value: mygoui.SingleLineText(m.Value),
		})
	}
	for _, ev := range sel.Preview.Evidence {
		metaRows = append(metaRows, contracts.LabelValue{
			Label: mygoui.SingleLineText(ev.Label),
			Value: mygoui.SingleLineText(ev.Value),
		})
	}
	if len(metaRows) > maxMetaSlots {
		metaRows = metaRows[:maxMetaSlots]
	}

	actions := append([]contracts.PreviewAction(nil), sel.Actions...)
	if len(actions) > maxActionSlots {
		actions = actions[:maxActionSlots]
	}

	c.mu.Lock()
	c.preview = previewState{
		hasSelected:  true,
		result:       sel,
		title:        title,
		subtitle:     sub,
		text:         txt,
		showText:     showTxt,
		headerBmp:    headerBmp,
		cmdUsage:     usage,
		examples:     examples,
		metaRows:     metaRows,
		actions:      actions,
		emptyPreview: c.preview.emptyPreview,
	}
	c.mu.Unlock()

	c.loadPreviewAsync(sel)
}

func (c *Controller) loadPreviewAsync(sel contracts.SearchResult) {
	c.mu.Lock()
	if c.previewTimer != nil {
		c.previewTimer.Stop()
		c.previewTimer = nil
	}
	c.previewSeq++
	seq := c.previewSeq

	if sel.Type == contracts.ResultFile {
		c.preview.imageBmp = nil
		c.preview.showImage = false
		c.preview.showImageHint = false
		c.preview.imageHint = ""
		fullPath := strings.TrimSpace(payloadString(sel.Payload, "path"))
		if fullPath == "" {
			fullPath = strings.TrimSpace(sel.Detail)
		}
		isDir, _ := sel.Payload["isDirectory"].(bool)
		if fullPath != "" {
			c.previewTimer = time.AfterFunc(previewDebounceDelay, func() {
				c.mu.Lock()
				if c.previewSeq != seq {
					c.mu.Unlock()
					return
				}
				c.mu.Unlock()

				meta := filesearch.InspectPreviewMeta(fullPath, isDir)
				if len(meta) == 0 {
					return
				}
				rows := make([]contracts.LabelValue, 0, len(meta))
				for _, m := range meta {
					rows = append(rows, contracts.LabelValue{
						Label: mygoui.SingleLineText(m.Label),
						Value: mygoui.SingleLineText(m.Value),
					})
				}
				if len(rows) > maxMetaSlots {
					rows = rows[:maxMetaSlots]
				}
				c.mu.Lock()
				if c.previewSeq != seq {
					c.mu.Unlock()
					return
				}
				c.preview.metaRows = rows
				c.mu.Unlock()
				c.scheduleSync()
			})
		}
		c.mu.Unlock()
		return
	}

	if sel.Preview.Kind != contracts.PreviewImage {
		c.preview.imageBmp = nil
		c.preview.showImage = false
		c.preview.showImageHint = false
		c.preview.imageHint = ""
		c.mu.Unlock()
		return
	}

	qrText := payloadString(sel.Payload, "qrText")
	captureID := payloadString(sel.Payload, "captureId")
	if captureID == "" && payloadString(sel.Payload, "source") == "capture_history" {
		captureID = payloadString(sel.Payload, "sourceId")
	}
	clipboardID := payloadString(sel.Payload, "clipboardId")
	if clipboardID == "" && payloadString(sel.Payload, "source") == "clipboard_history" {
		clipboardID = payloadString(sel.Payload, "sourceId")
	}

	// Fast path: already cached bitmap shows immediately without debounce delay.
	if cacheKey := previewImageCacheKey(qrText, captureID, clipboardID); cacheKey != "" {
		if cached, ok := c.previewBitmaps.Get(cacheKey); ok && cached != nil {
			c.preview.imageBmp = cached
			c.preview.showImage = true
			c.preview.showImageHint = false
			c.preview.imageHint = ""
			c.mu.Unlock()
			return
		}
	}

	hint := sel.Preview.ImageHint
	if hint == "" {
		hint = "正在加载预览图..."
	}
	c.preview.imageBmp = nil
	c.preview.showImage = false
	c.preview.imageHint = hint
	c.preview.showImageHint = true

	c.previewTimer = time.AfterFunc(previewDebounceDelay, func() {
		c.mu.Lock()
		if seq != c.previewSeq {
			c.mu.Unlock()
			return
		}
		c.mu.Unlock()

		var bmp *ui.Bitmap
		switch {
		case qrText != "":
			cacheKey := "qr:" + qrText
			if cached, ok := c.previewBitmaps.Get(cacheKey); ok {
				bmp = cached
			} else if decoded := encodeQRBitmap(qrText); decoded != nil {
				c.previewBitmaps.Set(cacheKey, decoded)
				bmp = decoded
			}
		case captureID != "" && c.deps.Capture != nil:
			cacheKey := "cap:" + captureID
			if cached, ok := c.previewBitmaps.Get(cacheKey); ok {
				bmp = cached
			} else if decoded := mygoui.DecodeDataURLBitmap(c.deps.Capture.ThumbnailDataURL(captureID)); decoded != nil {
				c.previewBitmaps.Set(cacheKey, decoded)
				bmp = decoded
			}
		case clipboardID != "" && c.deps.Clipboard != nil:
			cacheKey := "clip:" + clipboardID
			if cached, ok := c.previewBitmaps.Get(cacheKey); ok {
				bmp = cached
			} else if decoded := mygoui.DecodeDataURLBitmap(c.deps.Clipboard.ThumbnailDataURL(clipboardID)); decoded != nil {
				c.previewBitmaps.Set(cacheKey, decoded)
				bmp = decoded
			}
		}

		c.mu.Lock()
		if seq != c.previewSeq {
			c.mu.Unlock()
			return
		}
		if bmp != nil {
			c.preview.imageBmp = bmp
			c.preview.showImage = true
			c.preview.showImageHint = false
		} else {
			fallback := sel.Preview.ImageHint
			if fallback == "" {
				fallback = "图片预览不可用"
			}
			c.preview.imageBmp = nil
			c.preview.showImage = false
			c.preview.imageHint = fallback
			c.preview.showImageHint = true
		}
		c.mu.Unlock()

		c.scheduleSync()
	})
	c.mu.Unlock()
}

func previewImageCacheKey(qrText, captureID, clipboardID string) string {
	switch {
	case qrText != "":
		return "qr:" + qrText
	case captureID != "":
		return "cap:" + captureID
	case clipboardID != "":
		return "clip:" + clipboardID
	default:
		return ""
	}
}

func (c *Controller) updateExpandedAndFooter() {
	c.mu.Lock()
	qTrim := strings.TrimSpace(c.query)
	nextExpanded := qTrim != "" || len(c.results) > 0 || c.lastAction != nil
	changedExpanded := nextExpanded != c.expanded
	c.expanded = nextExpanded
	c.mu.Unlock()

	if changedExpanded {
		c.applyWindowSize(nextExpanded)
	}
	c.scheduleSync()
}

func (c *Controller) applyWindowSize(expanded bool) {
	c.mu.Lock()
	win := c.window
	c.mu.Unlock()
	if win == nil {
		return
	}
	if c.deps.OnDidResize != nil {
		c.deps.OnDidResize()
	}
	if c.deps.PlaceWindow != nil {
		c.deps.PlaceWindow(win, expanded)
		return
	}
	h := CollapsedHeight
	if expanded {
		h = ExpandedHeight
	}
	win.SetSize(WindowWidth, h)
}

func (c *Controller) applyCommandSuggestion(value string) {
	c.clearLastAction()
	c.clearPendingConfirmation()

	c.mu.Lock()
	if c.debounceTimer != nil {
		c.debounceTimer.Stop()
		c.debounceTimer = nil
	}
	c.query = value
	c.queryDirtyFromCode = true
	c.wantFocus = true
	c.wantSelectAll = false
	c.wantCaretEnd = true
	c.mu.Unlock()

	c.runSearch(value, fileSearchDebounceDelay)
	c.updateExpandedAndFooter()
}

func (c *Controller) setLastAction(result contracts.ActionResult, duration time.Duration) {
	effective := duration
	if result.RequiresConfirmation || !result.OK {
		if effective < 5*time.Second {
			effective = 5 * time.Second
		}
	}
	if effective <= 0 {
		effective = 1400 * time.Millisecond
	}

	c.mu.Lock()
	if c.lastActionTimer != nil {
		c.lastActionTimer.Stop()
	}
	copied := result
	c.lastAction = &copied
	c.lastActionTimer = time.AfterFunc(effective, func() {
		c.mu.Lock()
		if c.lastAction == &copied {
			c.lastAction = nil
			c.lastActionTimer = nil
		}
		c.mu.Unlock()
		c.updateExpandedAndFooter()
	})
	c.mu.Unlock()

	c.updateExpandedAndFooter()
}

func (c *Controller) clearLastAction() {
	c.mu.Lock()
	if c.lastActionTimer != nil {
		c.lastActionTimer.Stop()
		c.lastActionTimer = nil
	}
	c.lastAction = nil
	c.mu.Unlock()
}

func (c *Controller) setPendingConfirmation(key string, timeout time.Duration) {
	c.mu.Lock()
	if c.confirmTimer != nil {
		c.confirmTimer.Stop()
	}
	c.pendingConfirmKey = key
	c.confirmTimer = time.AfterFunc(timeout, func() {
		c.mu.Lock()
		if c.pendingConfirmKey == key {
			c.pendingConfirmKey = ""
			c.confirmTimer = nil
		}
		c.mu.Unlock()
		c.scheduleSync()
	})
	c.mu.Unlock()
	c.scheduleSync()
}

func (c *Controller) clearPendingConfirmation() {
	c.mu.Lock()
	c.pendingConfirmKey = ""
	if c.confirmTimer != nil {
		c.confirmTimer.Stop()
		c.confirmTimer = nil
	}
	c.mu.Unlock()
}

func (c *Controller) writeClipboardText(text string) bool {
	if c.deps.WriteClipboardText != nil {
		return c.deps.WriteClipboardText(text)
	}
	return clipboardhistory.WriteTextToSystemClipboard(text) == nil
}

func (c *Controller) recordUse(resultID string) {
	if resultID != "" && c.deps.RecordResultUse != nil {
		go c.deps.RecordResultUse(resultID)
	}
}

func (c *Controller) requestHide() {
	if c.deps.OnRequestHide != nil {
		c.deps.OnRequestHide()
	}
}

func extractTriggerKeyword(result *contracts.SearchResult) string {
	if result == nil || result.Payload == nil {
		return ""
	}
	if kw := strings.TrimSpace(payloadString(result.Payload, "keyword")); kw != "" {
		return kw
	}
	usage, _ := extractCommandExamples(*result)
	fields := strings.Fields(usage)
	if len(fields) == 0 {
		return ""
	}
	return strings.Trim(fields[0], "<>[]")
}

func extractCommandExamples(result contracts.SearchResult) (string, []string) {
	if result.Type != contracts.ResultPluginTrigger || result.Payload == nil {
		return "", nil
	}
	raw, ok := result.Payload["commandSchema"]
	if !ok || raw == nil {
		return "", nil
	}
	schemaMap, ok := raw.(map[string]interface{})
	if !ok {
		return "", nil
	}
	usage := strings.TrimSpace(payloadString(schemaMap, "usage"))
	var examples []string
	if exRaw, ok := schemaMap["examples"]; ok && exRaw != nil {
		switch list := exRaw.(type) {
		case []string:
			for _, item := range list {
				if t := strings.TrimSpace(item); t != "" {
					examples = append(examples, t)
				}
			}
		case []interface{}:
			for _, item := range list {
				if str, ok := item.(string); ok {
					if t := strings.TrimSpace(str); t != "" {
						examples = append(examples, t)
					}
				}
			}
		}
	}
	return usage, examples
}
