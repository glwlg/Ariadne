package mygolauncher

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"fancun/internal/clipboardhistory"
	"fancun/internal/contracts"
	"fancun/internal/filesearch"
	"fancun/internal/mygoui"
	"fancun/internal/search"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

const (
	WindowWidth     = 1080
	CollapsedHeight = 96
	ExpandedHeight  = 640

	searchDebounceDelay = 90 * time.Millisecond
	maxActionSlots      = 4
	maxMetaSlots        = 5
	maxExampleSlots     = 3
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

type previewState struct {
	hasSelected    bool
	title          string
	subtitle       string
	text           string
	showText       bool
	headerBmp      *ui.Bitmap
	headerGlyph    *ui.SVG
	headerColor    ui.Color
	hasHeaderColor bool
	headerType     contracts.SearchResultType
	imageBmp       *ui.Bitmap
	showImage      bool
	imageHint      string
	showImageHint  bool
	cmdUsage       string
	examples       []string
	metaRows       []contracts.LabelValue
	actions        []contracts.PreviewAction
	emptyPreview   string
}

type Controller struct {
	deps Deps

	mu                 sync.Mutex
	window             *mygo.Window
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
	searchCancel       context.CancelFunc
	searchSeq          uint64
	previewSeq         uint64
	expanded           bool
	isSearching        bool
	elapsedMs          int64
	composing          bool
	wantFocus          bool
	wantSelectAll      bool
	wantCaretEnd       bool
	scrollToSelected   bool
	preview            previewState
	iconBitmaps        *mygoui.BitmapCache
	previewBitmaps     *mygoui.BitmapCache

	// UI-thread only buffer bound to TextInputBase.
	renderQuery string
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
		preview: previewState{
			headerGlyph:  lucide.FileText(),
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
		if h := strings.TrimSpace(c.deps.ToggleHotkey()); h != "" {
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
	win := c.window
	c.mu.Unlock()

	c.applyWindowSize(expanded)
	mygoui.Invalidate(win)
}

func (c *Controller) OnHide() {
	c.ClearTransientState()
	c.mu.Lock()
	c.previewSeq++
	c.preview.imageBmp = nil
	c.preview.showImage = false
	win := c.window
	c.mu.Unlock()
	if c.previewBitmaps != nil {
		c.previewBitmaps.Clear()
	}
	mygoui.Invalidate(win)
}

func (c *Controller) Reset() {
	c.mu.Lock()
	if c.debounceTimer != nil {
		c.debounceTimer.Stop()
		c.debounceTimer = nil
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
		c.runSearch(q)
	}
}

func (c *Controller) MoveSelection(delta int) {
	c.mu.Lock()
	if len(c.results) == 0 {
		c.selected = nil
		c.selectedID = ""
		c.mu.Unlock()
		c.syncPreview(contracts.SearchResult{})
		c.invalidate()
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
	nextIdx := ((idx+delta)%n + n) % n
	next := c.results[nextIdx]
	copied := next
	c.selected = &copied
	c.selectedID = next.ID
	c.scrollToSelected = true
	c.mu.Unlock()

	c.syncPreview(next)
	c.updateExpandedAndFooter()
}

func (c *Controller) isComposing() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.composing
}

func (c *Controller) invalidate() {
	c.mu.Lock()
	win := c.window
	c.mu.Unlock()
	mygoui.Invalidate(win)
}

type renderSnapshot struct {
	query            string
	hotkey           string
	results          []contracts.SearchResult
	selectedID       string
	selected         *contracts.SearchResult
	lastAction       *contracts.ActionResult
	expanded         bool
	isSearching      bool
	elapsedMs        int64
	preview          previewState
	wantFocus        bool
	wantSelectAll    bool
	wantCaretEnd     bool
	scrollToSelected bool
}

func (c *Controller) snapshotForRender() renderSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.queryDirtyFromCode {
		c.renderQuery = c.query
		c.queryDirtyFromCode = false
	}

	snap := renderSnapshot{
		query:            c.query,
		hotkey:           c.hotkey,
		results:          append([]contracts.SearchResult(nil), c.results...),
		selectedID:       c.selectedID,
		expanded:         c.expanded,
		isSearching:      c.isSearching,
		elapsedMs:        c.elapsedMs,
		preview:          c.preview,
		wantFocus:        c.wantFocus,
		wantSelectAll:    c.wantSelectAll,
		wantCaretEnd:     c.wantCaretEnd,
		scrollToSelected: c.scrollToSelected,
	}
	if c.selected != nil {
		selCopy := *c.selected
		snap.selected = &selCopy
	}
	if c.lastAction != nil {
		actCopy := *c.lastAction
		snap.lastAction = &actCopy
	}
	c.wantFocus = false
	c.wantSelectAll = false
	c.wantCaretEnd = false
	c.scrollToSelected = false
	return snap
}

func (c *Controller) render(ctx *ui.Context) {
	mygoui.Apply(ctx)
	tk := mygoui.Tokens(ctx)
	snap := c.snapshotForRender()

	// Window-level shortcuts for navigation and closing when focus is outside input
	// or for keys not consumed by TextInputBase. MyGo suppresses plain-key shortcuts
	// while an IME is composing; we also guard with !c.isComposing().
	ctx.OnWindowShortcut(0, ui.KeyEscape, func() {
		if c.isComposing() {
			return
		}
		c.ClearTransientState()
		c.requestHide()
	})
	ctx.OnWindowShortcut(0, ui.KeyDown, func() {
		if c.isComposing() {
			return
		}
		c.MoveSelection(1)
	})
	ctx.OnWindowShortcut(0, ui.KeyUp, func() {
		if c.isComposing() {
			return
		}
		c.MoveSelection(-1)
	})
	ctx.OnWindowShortcut(0, ui.KeyEnter, func() {
		if c.isComposing() {
			return
		}
		c.runSelectedPrimary()
	})
	ctx.OnWindowShortcut(ui.Cmd, ui.KeyEnter, func() {
		if c.isComposing() {
			return
		}
		c.runSelectedOpenParent()
	})
	ctx.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyC, func() {
		if c.isComposing() {
			return
		}
		c.runSelectedCopyPath()
	})

	ui.Column(ctx).Fill().Padding(6).Children(func() {
		ui.Column(ctx).
			Fill().
			Radius(14).
			Background(tk.BgContainer).
			Border(1, tk.Border).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.14)).
			Clip().
			Children(func() {
				c.renderSearchBar(ctx, tk, snap)
				if snap.expanded {
					mygoui.ShimmerBar(ctx, "launcher-search", snap.isSearching, tk.Primary)
					c.renderBody(ctx, tk, snap)
					mygoui.DividerH(ctx)
					c.renderFooter(ctx, tk, snap)
				} else if snap.isSearching {
					mygoui.ShimmerBar(ctx, "launcher-search-collapsed", true, tk.Primary)
				}
			})
	})
}

func (c *Controller) renderSearchBar(ctx *ui.Context, tk *theme.Tokens, snap renderSnapshot) {
	ui.Row(ctx).
		Height(70).
		Padding(12, 18).
		Gap(12).
		AlignItems(ui.Center).
		Background(tk.BgContainer).
		Shrink(0).
		Children(func() {
			searchIconColor := tk.TextTertiary
			if snap.isSearching {
				searchIconColor = tk.Primary
			}
			ui.Icon(ctx, lucide.Search()).Size(19, 19).TextColor(searchIconColor).Shrink(0)

			input := ui.TextInputBase(ctx.Key("launcher-search-input"), &c.renderQuery).
				Placeholder("搜索，或输入命令：jsondiff / hosts / clip token / wf ...").
				PlaceholderColor(tk.TextPlaceholder).
				FontSize(16).
				TextColor(tk.Text).
				FocusRing(false).
				Grow(1).
				MinWidth(0)

			composing := input.Composing()
			c.mu.Lock()
			c.composing = composing
			c.mu.Unlock()

			input.OnTextKey(func(k ui.TextKey) bool {
				if c.isComposing() {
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
					return true
				case ui.KeyUp:
					c.MoveSelection(-1)
					return true
				case ui.KeyEnter:
					c.runSelectedPrimary()
					return true
				case ui.KeyEscape:
					c.ClearTransientState()
					c.requestHide()
					return true
				}
				return false
			})

			if snap.wantFocus {
				input.Focus()
			}
			if snap.wantSelectAll {
				if n := utf8.RuneCountInString(c.renderQuery); n > 0 {
					input.SetTextSelection(0, n)
				}
			} else if snap.wantCaretEnd {
				n := utf8.RuneCountInString(c.renderQuery)
				input.SetTextSelection(n, n)
			}

			if input.Changed() {
				next := c.renderQuery
				c.handleQueryChanged(next)
			}

			display.Hotkey(ctx, snap.hotkey, display.HotkeyProps{
				Variant: display.HotkeyFilled,
				Compact: true,
			})
		})
}

func (c *Controller) renderBody(ctx *ui.Context, tk *theme.Tokens, snap renderSnapshot) {
	ui.Row(ctx).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Clip().Children(func() {
		c.renderLeftPane(ctx, tk, snap)
		mygoui.DividerV(ctx)
		c.renderRightPane(ctx, tk, snap)
	})
}

func (c *Controller) renderLeftPane(ctx *ui.Context, tk *theme.Tokens, snap renderSnapshot) {
	countLabel := fmt.Sprintf("%d", len(snap.results))
	emptyMsg := "没有找到匹配线索"
	if snap.isSearching && len(snap.results) == 0 {
		countLabel = "搜索中..."
		emptyMsg = "正在搜索线索..."
	}

	ui.Column(ctx).
		WidthPercent(52).
		AlignSelf(ui.Stretch).
		MinHeight(0).
		Padding(14, 14, 14, 18).
		Gap(4).
		Background(tk.BgLayout).
		Clip().
		Children(func() {
			ui.Row(ctx).
				AlignItems(ui.Center).
				Padding(2, 6, 8, 6).
				Shrink(0).
				Children(func() {
					ui.Text(ctx, "搜索结果").FontSize(12).FontWeight(600).TextColor(tk.Text).Grow(1).SingleLine()
					display.Tag(ctx, countLabel, display.TagProps{
						Variant: display.TagFilled,
						Size:    theme.Small,
					})
				})

			if len(snap.results) == 0 {
				ui.Column(ctx).
					Grow(1).
					AlignItems(ui.Center).
					Justify(ui.Center).
					Gap(8).
					Children(func() {
						ui.Icon(ctx, lucide.Search()).Size(22, 22).TextColor(tk.TextTertiary)
						ui.Text(ctx, emptyMsg).FontSize(13).TextColor(tk.TextSecondary).SingleLine()
					})
				return
			}

			ui.Scroll(ctx).Grow(1).MinHeight(0).Children(func() {
				ui.Column(ctx).Gap(2).AlignSelf(ui.Stretch).Children(func() {
					for i := range snap.results {
						r := snap.results[i]
						isSelected := r.ID == snap.selectedID
						rowKey := r.ID
						if rowKey == "" {
							rowKey = fmt.Sprintf("row-%d", i)
						}
						row := c.renderResultRow(ctx, tk, rowKey, snap.query, r, isSelected)
						if isSelected && snap.scrollToSelected {
							row.ScrollIntoView()
						}
					}
				})
			})
		})
}

func (c *Controller) renderResultRow(ctx *ui.Context, tk *theme.Tokens, rowKey string, query string, r contracts.SearchResult, selected bool) ui.Element {
	row := ui.Row(ctx.Key(rowKey)).
		Padding(7, 10, 7, 8).
		Gap(9).
		AlignItems(ui.Center).
		AlignSelf(ui.Stretch).
		Radius(8).
		Cursor(ui.CursorPointer)

	bg := ui.Transparent
	if selected {
		bg = tk.PrimaryBg
	} else if row.Hovered() {
		bg = tk.FillQuaternary
	}
	row.Background(bg)
	if selected {
		row.Border(1, tk.PrimaryBorder)
	} else {
		row.Border(1, ui.Transparent)
	}

	title := mygoui.SingleLineText(r.Title)
	subtitle := mygoui.SingleLineText(r.Subtitle)

	row.Children(func() {
		if selected {
			mygoui.AccentPill(ctx, tk.Primary, 20)
		} else {
			ui.Box(ctx).Width(3).Height(20).Shrink(0)
		}

		ui.Row(ctx).
			Size(32, 32).
			AlignItems(ui.Center).
			Justify(ui.Center).
			Radius(8).
			Background(tk.BgContainer).
			Border(1, tk.BorderSecondary).
			Shrink(0).
			Children(func() {
				if bmp := c.resolveIconBitmap(r); bmp != nil {
					ui.Image(ctx, bmp).Fit(ui.Contain).Size(22, 22)
				} else {
					vis := resultIconVisual(r, tk)
					ui.Icon(ctx, vis.glyph).Size(18, 18).TextColor(vis.color)
				}
			})

		ui.Column(ctx).Gap(2).Grow(1).MinWidth(0).Children(func() {
			if spans := highlightTitleSpans(title, query, tk); len(spans) > 0 {
				ui.RichText(ctx, spans...).FontSize(13.5).SingleLine().Ellipsis("…")
			} else {
				ui.Text(ctx, title).FontSize(13.5).FontWeight(600).TextColor(tk.Text).SingleLine().Ellipsis("…")
			}
			if subtitle != "" {
				ui.Text(ctx, subtitle).FontSize(11.5).TextColor(tk.TextSecondary).SingleLine().Ellipsis("…")
			}
		})
	})

	if row.DoubleClicked() {
		copied := r
		c.selectResult(copied)
		c.runPrimaryOrCommand(&copied)
	} else if row.Clicked() {
		copied := r
		c.selectResult(copied)
	}
	return row
}

func (c *Controller) renderRightPane(ctx *ui.Context, tk *theme.Tokens, snap renderSnapshot) {
	pv := snap.preview
	ui.Column(ctx).
		Grow(1).
		MinWidth(0).
		AlignSelf(ui.Stretch).
		MinHeight(0).
		Padding(16, 18).
		Background(tk.BgContainer).
		Clip().
		Children(func() {
			if !pv.hasSelected {
				emptyMsg := pv.emptyPreview
				if emptyMsg == "" {
					emptyMsg = "输入关键词或选择左侧结果查看预览"
				}
				ui.Column(ctx).
					Grow(1).
					AlignItems(ui.Center).
					Justify(ui.Center).
					Gap(8).
					Children(func() {
						ui.Icon(ctx, lucide.Search()).Size(24, 24).TextColor(tk.TextTertiary)
						ui.Text(ctx, emptyMsg).FontSize(13).FontWeight(500).TextColor(tk.Text).SingleLine()
						ui.Text(ctx, "支持文件、应用、剪贴板、截图、工作流与内置命令").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
					})
				return
			}

			ui.Column(ctx).Gap(12).Grow(1).MinHeight(0).Children(func() {
				// Preview Header
				ui.Row(ctx).Gap(12).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Row(ctx).
						Size(42, 42).
						AlignItems(ui.Center).
						Justify(ui.Center).
						Radius(10).
						Background(tk.FillQuaternary).
						Border(1, tk.BorderSecondary).
						Shrink(0).
						Children(func() {
							if pv.headerBmp != nil {
								ui.Image(ctx, pv.headerBmp).Fit(ui.Contain).Size(28, 28)
							} else {
								glyph := pv.headerGlyph
								if glyph == nil {
									glyph = lucide.FileText()
								}
								color := tk.Primary
								if pv.hasHeaderColor {
									color = pv.headerColor
								}
								ui.Icon(ctx, glyph).Size(22, 22).TextColor(color)
							}
						})

					ui.Column(ctx).Gap(2).Grow(1).MinWidth(0).Children(func() {
						ui.Text(ctx, pv.title).FontSize(15).FontWeight(600).TextColor(tk.Text).SingleLine().Ellipsis("…")
						if pv.subtitle != "" {
							ui.Text(ctx, pv.subtitle).FontSize(12).TextColor(tk.TextSecondary).SingleLine().Ellipsis("…")
						}
					})
				})

				mygoui.DividerH(ctx)

				// Scrollable preview body
				ui.Scroll(ctx).Grow(1).MinHeight(0).Children(func() {
					ui.Column(ctx).Gap(10).Padding(0, 2, 4, 0).AlignSelf(ui.Stretch).Children(func() {
						if pv.showImage && pv.imageBmp != nil {
							ui.Column(ctx).
								Padding(8).
								Radius(tk.BorderRadius).
								Background(tk.BgLayout).
								Border(1, tk.BorderSecondary).
								AlignSelf(ui.Stretch).
								Shrink(0).
								Children(func() {
									ui.Image(ctx, pv.imageBmp).
										Fit(ui.Contain).
										Height(124).
										WidthPercent(100).
										Radius(8)
								})
						} else if pv.showImageHint {
							ui.Row(ctx).
								Padding(12).
								Gap(8).
								AlignItems(ui.Center).
								Justify(ui.Center).
								Radius(tk.BorderRadius).
								Background(tk.BgLayout).
								Border(1, tk.BorderSecondary).
								AlignSelf(ui.Stretch).
								Shrink(0).
								Children(func() {
									ui.Icon(ctx, lucide.Image()).Size(16, 16).TextColor(tk.TextTertiary).Shrink(0)
									ui.Text(ctx, mygoui.SingleLineText(pv.imageHint)).FontSize(12).TextColor(tk.TextSecondary).SingleLine()
								})
						}

						if pv.showText {
							if mygoui.LooksLikeJSON(pv.text) {
								mygoui.JSONBlock(ctx.Key("preview-json"), pv.text, 12.5)
							} else {
								ui.Column(ctx).
									Padding(12).
									Radius(tk.BorderRadius).
									Background(tk.BgLayout).
									Border(1, tk.BorderSecondary).
									AlignSelf(ui.Stretch).
									Shrink(0).
									Children(func() {
										ui.Text(ctx, pv.text).
											Font("monospace").
											FontSize(12.5).
											TextColor(tk.Text).
											AlignSelf(ui.Stretch)
									})
							}
						}

						if pv.cmdUsage != "" {
							ui.Column(ctx).
								Padding(10, 12).
								Gap(8).
								Radius(tk.BorderRadius).
								Background(tk.PrimaryBg).
								Border(1, tk.PrimaryBorder).
								AlignSelf(ui.Stretch).
								Shrink(0).
								Children(func() {
									ui.Row(ctx).Gap(6).AlignItems(ui.Center).Children(func() {
										ui.Icon(ctx, lucide.Terminal()).Size(14, 14).TextColor(tk.Primary).Shrink(0)
										ui.Text(ctx, mygoui.SingleLineText(pv.cmdUsage)).
											Font("monospace").
											FontSize(12).
											FontWeight(600).
											TextColor(tk.Text).
											Grow(1).
											MinWidth(0).
											SingleLine()
									})
									if len(pv.examples) > 0 {
										ui.Row(ctx).Gap(6).Wrap().Children(func() {
											for i, ex := range pv.examples {
												example := ex
												btn := action.Button(ctx.Key(i), example, action.ButtonProps{
													Variant: action.Default,
													Size:    theme.Small,
												})
												if btn.Clicked() {
													c.applyCommandSuggestion(example)
												}
											}
										})
									}
								})
						}

						if len(pv.metaRows) > 0 {
							ui.Column(ctx).Gap(6).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
								for i, row := range pv.metaRows {
									if i >= maxMetaSlots {
										break
									}
									mygoui.MetaRow(ctx, row.Label, row.Value)
								}
							})
						}
					})
				})
			})
		})
}

func (c *Controller) renderFooter(ctx *ui.Context, tk *theme.Tokens, snap renderSnapshot) {
	statusText := fmt.Sprintf("搜索耗时 %d 毫秒", snap.elapsedMs)
	statusColor := tk.TextSecondary
	if snap.lastAction != nil {
		statusText = mygoui.SingleLineText(snap.lastAction.Message)
		switch {
		case snap.lastAction.RequiresConfirmation:
			statusColor = tk.WarningText
		case !snap.lastAction.OK:
			statusColor = tk.ErrorText
		default:
			statusColor = tk.PrimaryText
		}
	} else if snap.selected != nil && len(snap.selected.Actions) > 0 {
		statusText += "  ·  按 Enter " + mygoui.SingleLineText(snap.selected.Actions[0].Label)
	}

	ui.Row(ctx).
		Height(46).
		Padding(0, 18).
		Gap(12).
		AlignItems(ui.Center).
		Background(tk.BgLayout).
		Shrink(0).
		Children(func() {
			ui.Text(ctx, statusText).
				FontSize(12).
				TextColor(statusColor).
				Grow(1).
				MinWidth(0).
				SingleLine()

			if len(snap.preview.actions) > 0 {
				ui.Row(ctx).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					limit := min(len(snap.preview.actions), maxActionSlots)
					for i := limit - 1; i >= 0; i-- {
						idx := i
						act := snap.preview.actions[idx]
						isPrimary := idx == 0
						variant := action.Default
						if isPrimary {
							variant = action.Primary
						}
						btnCtx := ctx.Key(idx)
						btn := action.StyleButton(btnCtx, ui.ButtonBase(btnCtx), "", action.ButtonProps{
							Variant: variant,
							Size:    theme.Small,
						}).Label(act.Label)
						shortcutHint := actionShortcutHint(act, isPrimary)
						btn.Children(func() {
							ui.Text(btnCtx, act.Label).SingleLine()
							if shortcutHint != "" {
								mygoui.KbdChip(btnCtx, shortcutHint, isPrimary)
							}
						})
						if btn.Clicked() {
							go c.triggerAction(act)
						}
					}
				})
			}
		})
}

func (c *Controller) resolveIconBitmap(r contracts.SearchResult) *ui.Bitmap {
	if r.IconAsset == nil || r.IconAsset.Kind != "windows-shell" || r.IconAsset.CacheKey == "" || c.deps.FileSearch == nil {
		return nil
	}
	if bmp, ok := c.iconBitmaps.Get(r.IconAsset.CacheKey); ok {
		return bmp
	}
	pngBytes, ok := c.deps.FileSearch.ResolveFileIconPNG(r.IconAsset.CacheKey)
	if !ok || len(pngBytes) == 0 {
		return nil
	}
	bmp := mygoui.DecodeImageBytes(pngBytes)
	if bmp == nil {
		return nil
	}
	c.iconBitmaps.Set(r.IconAsset.CacheKey, bmp)
	return bmp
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
	if sc := strings.TrimSpace(act.Shortcut); sc != "" {
		return sc
	}
	if isOpenParentAction(act) {
		return "Ctrl+Enter"
	}
	if isCopyPathAction(act) {
		return "Ctrl+Shift+C"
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
		c.searchSeq++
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
	c.debounceTimer = time.AfterFunc(searchDebounceDelay, func() {
		c.runSearch(query)
	})
	c.mu.Unlock()

	c.updateExpandedAndFooter()
}

func (c *Controller) runSearch(query string) {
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
		finalResp := svc.SearchWithProgress(ctx, query, func(partial contracts.SearchResponse) {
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
		c.previewSeq++
		emptyMsg := c.preview.emptyPreview
		if emptyMsg == "" {
			emptyMsg = "输入关键词或选择左侧结果查看预览"
		}
		c.preview = previewState{
			headerGlyph:  lucide.FileText(),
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

	headerBmp := c.resolveIconBitmap(sel)
	vis := resultIconVisual(sel, nil)
	headerGlyph := vis.glyph
	headerColor := vis.color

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
		hasSelected:    true,
		title:          title,
		subtitle:       sub,
		text:           txt,
		showText:       showTxt,
		headerBmp:      headerBmp,
		headerGlyph:    headerGlyph,
		headerColor:    headerColor,
		hasHeaderColor: true,
		headerType:     sel.Type,
		cmdUsage:       usage,
		examples:       examples,
		metaRows:       metaRows,
		actions:        actions,
		emptyPreview:   c.preview.emptyPreview,
	}
	c.mu.Unlock()

	c.loadPreviewAsync(sel)
}

func (c *Controller) loadPreviewAsync(sel contracts.SearchResult) {
	c.mu.Lock()
	c.previewSeq++
	seq := c.previewSeq
	if sel.Type == contracts.ResultFile {
		c.preview.imageBmp = nil
		c.preview.showImage = false
		c.preview.showImageHint = false
		c.preview.imageHint = ""
		c.mu.Unlock()
		fullPath := strings.TrimSpace(payloadString(sel.Payload, "path"))
		if fullPath == "" {
			fullPath = strings.TrimSpace(sel.Detail)
		}
		isDir, _ := sel.Payload["isDirectory"].(bool)
		if fullPath != "" {
			go func() {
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
				c.invalidate()
			}()
		}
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
	hint := sel.Preview.ImageHint
	if hint == "" {
		hint = "正在加载预览图..."
	}
	c.preview.imageBmp = nil
	c.preview.showImage = false
	c.preview.imageHint = hint
	c.preview.showImageHint = true
	c.mu.Unlock()

	qrText := payloadString(sel.Payload, "qrText")
	captureID := payloadString(sel.Payload, "captureId")
	if captureID == "" && payloadString(sel.Payload, "source") == "capture_history" {
		captureID = payloadString(sel.Payload, "sourceId")
	}
	clipboardID := payloadString(sel.Payload, "clipboardId")
	if clipboardID == "" && payloadString(sel.Payload, "source") == "clipboard_history" {
		clipboardID = payloadString(sel.Payload, "sourceId")
	}

	go func() {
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
		win := c.window
		c.mu.Unlock()

		mygoui.Invalidate(win)
	}()
}

func (c *Controller) updateExpandedAndFooter() {
	c.mu.Lock()
	qTrim := strings.TrimSpace(c.query)
	nextExpanded := qTrim != "" || len(c.results) > 0 || c.lastAction != nil
	changedExpanded := nextExpanded != c.expanded
	c.expanded = nextExpanded
	win := c.window
	c.mu.Unlock()

	if changedExpanded {
		c.applyWindowSize(nextExpanded)
	}
	mygoui.Invalidate(win)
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

	c.runSearch(value)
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
	})
	c.mu.Unlock()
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
				if s, ok := item.(string); ok {
					if t := strings.TrimSpace(s); t != "" {
						examples = append(examples, t)
					}
				}
			}
		}
	}
	return usage, examples
}
