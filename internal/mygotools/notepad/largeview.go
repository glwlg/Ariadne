package notepadui

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	"fancun/internal/notepad"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	lineIndexPoolMu sync.Mutex
	lineIndexPool   []int32
)

// lineIndices returns a read-only slice [0, 1, ..., n-1] backed by a monotonic pool
// so virtualized ui.List renders millions of lines with zero per-frame slice allocations.
func lineIndices(n int) []int32 {
	if n <= 0 {
		return nil
	}
	lineIndexPoolMu.Lock()
	if len(lineIndexPool) < n {
		old := len(lineIndexPool)
		next := make([]int32, n)
		copy(next, lineIndexPool)
		for i := old; i < n; i++ {
			next[i] = int32(i)
		}
		lineIndexPool = next
	}
	out := lineIndexPool[:n]
	lineIndexPoolMu.Unlock()
	return out
}

func (c *controller) syncLargeDocSignalsUI(tab notepad.Tab) *notepad.LargeDoc {
	if !tab.Large || c.deps.Notepad == nil {
		return nil
	}
	doc := c.deps.Notepad.LargeDoc(tab.ID)
	prevTabID := c.largeTabIDSig.Peek()
	if prevTabID != tab.ID {
		c.cancelLargeSearch()
		c.largeTabIDSig.Set(tab.ID)
		sel := int32(max(0, tab.ScrollLine))
		c.largeSelLineSig.Set(sel)
		c.largeEditingLineSig.Set(-1)
		c.largeEditDraftSig.Set("")
		c.largeSearchQueryLast = ""
		c.largeMatchesMu.Lock()
		c.largeMatches = nil
		c.largeActiveMatch = 0
		c.largeSearchCapped = false
		c.largeMatchesMu.Unlock()
		c.largeSearchingSig.Set(false)
		c.largeSearchSummarySig.Set("0 / 0")
		c.largeSearchVerSig.Set(c.largeSearchVerSig.Peek() + 1)
	}
	if doc != nil {
		c.largeLineCountSig.Set(doc.LineCount())
		c.largeIndexDoneSig.Set(doc.IndexingDone())
	} else {
		c.largeLineCountSig.Set(1)
		c.largeIndexDoneSig.Set(true)
	}
	return doc
}

func (c *controller) cancelLargeSearch() {
	c.largeMatchesMu.Lock()
	cancel := c.largeSearchCancel
	c.largeSearchCancel = nil
	c.largeMatchesMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *controller) triggerLargeSearch(doc *notepad.LargeDoc, query string, caseSensitive bool) {
	if doc == nil {
		return
	}
	c.largeMatchesMu.Lock()
	if c.largeSearchQueryLast == query && c.largeSearchCaseLast == caseSensitive {
		c.largeMatchesMu.Unlock()
		return
	}
	if c.largeSearchCancel != nil {
		c.largeSearchCancel()
		c.largeSearchCancel = nil
	}
	c.largeSearchQueryLast = query
	c.largeSearchCaseLast = caseSensitive
	c.largeMatches = nil
	c.largeActiveMatch = 0
	c.largeSearchCapped = false
	if query == "" {
		c.largeMatchesMu.Unlock()
		c.largeSearchingSig.Set(false)
		c.largeSearchSummarySig.Set("0 / 0")
		c.largeSearchVerSig.Set(c.largeSearchVerSig.Peek() + 1)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.largeSearchCancel = cancel
	tabID := c.largeTabIDSig.Peek()
	c.largeMatchesMu.Unlock()

	c.largeSearchingSig.Set(true)
	c.largeSearchSummarySig.Set("搜索中…")

	go func() {
		matches, capped := doc.Search(ctx, query, caseSensitive)
		if ctx.Err() != nil {
			return
		}
		c.postUI(func() {
			if c.largeTabIDSig.Peek() != tabID {
				return
			}
			c.largeMatchesMu.Lock()
			if c.largeSearchQueryLast != query || c.largeSearchCaseLast != caseSensitive {
				c.largeMatchesMu.Unlock()
				return
			}
			c.largeMatches = matches
			c.largeSearchCapped = capped
			c.largeActiveMatch = 0
			c.largeMatchesMu.Unlock()

			c.largeSearchingSig.Set(false)
			c.updateLargeSearchSummaryUI()
			c.largeSearchVerSig.Set(c.largeSearchVerSig.Peek() + 1)
			if len(matches) > 0 {
				target := matches[0].Line
				c.largeSelLineSig.Set(int32(target))
				if c.largeListEl != nil {
					c.largeListEl.ScrollTo(target, s.Center)
				}
			}
		})
	}()
}

func (c *controller) updateLargeSearchSummaryUI() {
	c.largeMatchesMu.Lock()
	n := len(c.largeMatches)
	idx := c.largeActiveMatch
	capped := c.largeSearchCapped
	c.largeMatchesMu.Unlock()

	if n == 0 {
		c.largeSearchSummarySig.Set("0 / 0")
		return
	}
	if idx < 0 || idx >= n {
		idx = 0
	}
	if capped {
		c.largeSearchSummarySig.Set(fmt.Sprintf("%d / %d+", idx+1, n))
	} else {
		c.largeSearchSummarySig.Set(fmt.Sprintf("%d / %d", idx+1, n))
	}
}

func (c *controller) jumpLargeFindMatch(delta int) {
	c.largeMatchesMu.Lock()
	n := len(c.largeMatches)
	if n == 0 {
		c.largeMatchesMu.Unlock()
		return
	}
	next := (c.largeActiveMatch + delta) % n
	if next < 0 {
		next += n
	}
	c.largeActiveMatch = next
	targetLine := c.largeMatches[next].Line
	c.largeMatchesMu.Unlock()

	c.largeSelLineSig.Set(int32(targetLine))
	c.updateLargeSearchSummaryUI()
	c.largeSearchVerSig.Set(c.largeSearchVerSig.Peek() + 1)
	if c.largeListEl != nil {
		c.largeListEl.ScrollTo(targetLine, s.Center)
	}
}

func (c *controller) jumpLargeToLine(doc *notepad.LargeDoc, raw string) {
	if doc == nil {
		return
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 1 {
		c.toasts.Warning(c.currentWindow(), "请输入有效行号")
		return
	}
	total := doc.LineCount()
	target := n - 1
	if target >= total {
		target = total - 1
	}
	c.largeSelLineSig.Set(int32(target))
	c.largeGotoOpenSig.Set(false)
	if c.largeListEl != nil {
		c.largeListEl.ScrollTo(target, s.Center)
	}
	if c.deps.Notepad != nil {
		c.deps.Notepad.UpdateScrollLine(c.activeTabIDSig.Peek(), target)
	}
}

func (c *controller) beginEditLargeLine(doc *notepad.LargeDoc, lineIdx int) {
	if doc == nil || lineIdx < 0 || lineIdx >= doc.LineCount() {
		return
	}
	text, _ := doc.LineText(lineIdx, false)
	c.largeEditingLineSig.Set(lineIdx)
	c.largeEditDraftSig.Set(text)
}

func (c *controller) commitEditLargeLine(tabID string) {
	lineIdx := c.largeEditingLineSig.Peek()
	if lineIdx < 0 || c.deps.Notepad == nil {
		return
	}
	draft := c.largeEditDraftSig.Peek()
	if updated, ok := c.deps.Notepad.UpdateLargeLine(tabID, lineIdx, draft); ok {
		c.replaceTabInCacheUI(updated)
		c.largeEditVerSig.Set(c.largeEditVerSig.Peek() + 1)
		c.updateWindowTitleAndEdited()
		c.toasts.Info(c.currentWindow(), fmt.Sprintf("已修改第 %d 行（按保存流式写回磁盘）", lineIdx+1))
	}
	c.largeEditingLineSig.Set(-1)
	c.largeEditDraftSig.Set("")
}

func (c *controller) renderLargeFindBar() {
	ui.Watch(func() string {
		q := c.largeFindQuerySig.Get()
		cs := c.largeFindCaseSig.Get()
		if cs {
			return "1:" + q
		}
		return "0:" + q
	}, func(_, _ string) {
		tab, ok := c.activeTabCopy()
		if !ok || !tab.Large {
			return
		}
		doc := c.deps.Notepad.LargeDoc(tab.ID)
		c.triggerLargeSearch(doc, c.largeFindQuerySig.Peek(), c.largeFindCaseSig.Peek())
	})

	ui.Row().Style(
		s.Height(38),
		s.Padding(0, 12),
		s.Gap(8),
		s.Align(s.Center),
		s.Background(npChromeBg),
		s.NoShrink(true),
	).Children(func() {
		ui.TextInput(c.largeFindQuerySig).
			Placeholder("大文件极速查找… (Enter 下一个)").
			OnSubmit(func() { c.jumpLargeFindMatch(1) }).
			Style(s.Width(260), s.Height(26), s.FontSize(12))

		ui.Text(c.largeSearchSummarySig).Style(
			s.Font(mygoui.MonoFont),
			s.FontSize(12),
			s.TextColor(npTextMuted),
			s.Width(86),
			s.NoWrap(true),
		)

		mygoui.Button("上一个", mygoui.ButtonProps{
			Size:    mygoui.SizeSmall,
			Variant: mygoui.BtnDefault,
			OnClick: func() { c.jumpLargeFindMatch(-1) },
		})
		mygoui.Button("下一个", mygoui.ButtonProps{
			Size:    mygoui.SizeSmall,
			Variant: mygoui.BtnDefault,
			OnClick: func() { c.jumpLargeFindMatch(1) },
		})

		npToolBtnDynamic(nil, "Aa", c.largeFindCaseSig.Get, func() {
			c.largeFindCaseSig.Set(!c.largeFindCaseSig.Peek())
		})

		ui.Box().Style(s.Grow(1))

		npToolBtn(lucide.X(), "", false, func() {
			c.largeFindOpenSig.Set(false)
		})
	})
}

func (c *controller) renderLargeGotoBar() {
	ui.Row().Style(
		s.Height(38),
		s.Padding(0, 12),
		s.Gap(8),
		s.Align(s.Center),
		s.Background(npChromeBg),
		s.NoShrink(true),
	).Children(func() {
		ui.Text("跳转到行：").Style(s.FontSize(12), s.TextColor(npTextMuted), s.NoWrap(true))
		ui.TextInput(c.largeGotoInputSig).
			Placeholder(func() string {
				return fmt.Sprintf("1 - %d", max(1, c.largeLineCountSig.Get()))
			}).
			OnSubmit(func() {
				if tab, ok := c.activeTabCopy(); ok && tab.Large {
					c.jumpLargeToLine(c.deps.Notepad.LargeDoc(tab.ID), c.largeGotoInputSig.Peek())
				}
			}).
			Style(s.Width(160), s.Height(26), s.FontSize(12))

		mygoui.Button("跳转", mygoui.ButtonProps{
			Size:    mygoui.SizeSmall,
			Variant: mygoui.BtnPrimary,
			OnClick: func() {
				if tab, ok := c.activeTabCopy(); ok && tab.Large {
					c.jumpLargeToLine(c.deps.Notepad.LargeDoc(tab.ID), c.largeGotoInputSig.Peek())
				}
			},
		})
		npToolBtn(nil, "顶部", false, func() {
			if tab, ok := c.activeTabCopy(); ok && tab.Large {
				c.jumpLargeToLine(c.deps.Notepad.LargeDoc(tab.ID), "1")
			}
		})
		npToolBtn(nil, "底部", false, func() {
			if tab, ok := c.activeTabCopy(); ok && tab.Large {
				doc := c.deps.Notepad.LargeDoc(tab.ID)
				if doc != nil {
					c.jumpLargeToLine(doc, strconv.Itoa(doc.LineCount()))
				}
			}
		})
		ui.Box().Style(s.Grow(1))
		npToolBtn(lucide.X(), "", false, func() {
			c.largeGotoOpenSig.Set(false)
		})
	})
}

func (c *controller) renderLargePane(tab notepad.Tab) {
	var doc *notepad.LargeDoc
	if c.deps.Notepad != nil {
		doc = c.deps.Notepad.LargeDoc(tab.ID)
	}
	if doc == nil {
		ui.Column().Style(
			s.Grow(1),
			s.Padding(24),
			s.Gap(8),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Background(npEditorBg),
		).Children(func() {
			ui.Text("无法打开大文件视图").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(npDirtyDot))
			ui.Text(tab.FilePath).Style(s.FontSize(12), s.TextColor(npTextMuted))
		})
		return
	}

	tabID := tab.ID
	lang := tab.Language
	c.largeListEl = nil

	ui.Column().Style(
		s.Grow(1),
		s.MinHeight(0),
		s.MinWidth(0),
		s.AlignSelf(s.Stretch),
		s.Background(npEditorBg),
	).Children(func() {
		// Inline editor strip when editing a single line of a large file
		ui.Show(func() bool { return c.largeEditingLineSig.Get() >= 0 }, func() {
			ui.Row().Style(
				s.Padding(6, 12),
				s.Gap(8),
				s.Align(s.Center),
				s.Background(npChromeBg),
				s.NoShrink(true),
			).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("编辑第 %d 行", c.largeEditingLineSig.Get()+1)
				}).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(npLink), s.NoWrap(true))

				ui.TextInput(c.largeEditDraftSig).
					OnSubmit(func() { c.commitEditLargeLine(tabID) }).
					Style(s.Grow(1), s.MinWidth(0), s.Height(26), s.Font(mygoui.MonoFont), s.FontSize(12))

				mygoui.Button("应用", mygoui.ButtonProps{
					Size:    mygoui.SizeSmall,
					Variant: mygoui.BtnPrimary,
					OnClick: func() { c.commitEditLargeLine(tabID) },
				})
				mygoui.Button("取消", mygoui.ButtonProps{
					Size:    mygoui.SizeSmall,
					Variant: mygoui.BtnDefault,
					OnClick: func() {
						c.largeEditingLineSig.Set(-1)
						c.largeEditDraftSig.Set("")
					},
				})
			})
			npDividerH()
		})

		itemsMemo := ui.NewMemoFunc(func() []int32 {
			return lineIndices(max(1, c.largeLineCountSig.Get()))
		}, nil)

		gutterWidthMemo := ui.NewMemo(func() float32 {
			n := c.largeLineCountSig.Get()
			switch {
			case n >= 10000000:
				return 86
			case n >= 1000000:
				return 78
			case n >= 100000:
				return 70
			case n >= 10000:
				return 64
			default:
				return 58
			}
		})

		fontSize := c.fontSizeSig.Peek()
		rowHeight := max(float32(22), fontSize*1.65)
		ctx := ui.Current()

		listEl := ui.List(
			itemsMemo,
			func(idx int32) int32 { return idx },
			func(rowIdx32 int32, r ui.ListRow) {
				rowIdx := int(rowIdx32)
				spansMemo := ui.NewMemoFunc(func() []ui.Span {
					_ = c.largeEditVerSig.Get()
					_ = c.largeSearchVerSig.Get()
					tk := mygoui.TokensFrom(ctx.Theme())
					lineText, _ := doc.LineText(rowIdx, true)
					urls := notepad.FindURLRanges(lineText)

					c.largeMatchesMu.Lock()
					matches := c.largeMatches
					activeIdx := c.largeActiveMatch
					c.largeMatchesMu.Unlock()

					return buildLargeLineSpans(tk, lineText, lang, urls, matches, activeIdx, rowIdx)
				}, nil)

				ui.Row().Style(
					s.Height(rowHeight),
					s.Align(s.Center),
					s.AlignSelf(s.Stretch),
					s.Width(s.Fill),
				).Children(func() {
					// Unselectable gutter cell: click selects line, double-click edits inline.
					ui.Row().
						Unselectable().
						OnPointer(func(ev ui.PointerEvent) {
							if ev.Kind == ui.PointerPress && ev.Button == 0 {
								c.largeSelLineSig.Set(rowIdx32)
								if ev.Clicks >= 2 {
									c.beginEditLargeLine(doc, rowIdx)
								}
							}
						}).
						Style(
							s.Width(gutterWidthMemo),
							s.Height(s.Fill),
							s.Padding(0, 10, 0, 6),
							s.Align(s.Center),
							s.Justify(s.End),
							s.Background(npGutterBg),
							s.NoShrink(true),
							s.Cursor(s.CursorPointer),
						).
						Children(func() {
							ui.Text(strconv.Itoa(rowIdx + 1)).Style(
								s.Font(mygoui.MonoFont),
								s.FontSize(func() float32 { return max(10, c.fontSizeSig.Get()-1) }),
								s.TextColor(npLineNum),
								s.NoWrap(true),
							)
						})

					npDividerVFull()

					// Selectable line text with syntax, URL, and search match highlighting.
					ui.Row().
						OnPointer(func(ev ui.PointerEvent) {
							if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Mods&ui.Cmd != 0 {
								lineText, _ := doc.LineText(rowIdx, true)
								if urls := notepad.FindURLRanges(lineText); len(urls) > 0 {
									c.openExternalURL(urls[0].URL)
								}
							}
						}).
						Style(
							s.Grow(1),
							s.MinWidth(0),
							s.Height(s.Fill),
							s.Padding(0, 12),
							s.Align(s.Center),
							s.Overflow(s.Clip),
						).
						Children(func() {
							ui.Spans(spansMemo).Style(
								s.Font(mygoui.MonoFont),
								s.FontSize(c.fontSizeSig),
								s.NoWrap(true),
							)
						})
				})
			},
		).
			RowHeight(rowHeight).
			Select(c.largeSelLineSig).
			OnActivate(func(rowIdx32 int32) {
				c.beginEditLargeLine(doc, int(rowIdx32))
			}).
			Style(
				s.Grow(1),
				s.MinHeight(0),
				s.MinWidth(0),
				s.Width(s.Fill),
				s.Height(s.Fill),
			)

		listEl.Selectable()
		c.largeListEl = listEl

		if tab.ScrollLine > 0 {
			listEl.ScrollTo(tab.ScrollLine, s.Start)
		}
	})
}

func (c *controller) renderSecondaryLargePane(tab notepad.Tab) {
	if c.deps.Notepad == nil {
		return
	}
	doc := c.deps.Notepad.LargeDoc(tab.ID)
	if doc == nil {
		ui.Column().Style(
			s.Grow(1), s.Padding(16), s.Align(s.Center), s.Justify(s.Center), s.Background(npEditorBg),
		).Children(func() {
			ui.Text("无法打开大文件分栏视图").Style(s.FontSize(13), s.TextColor(npDirtyDot))
		})
		return
	}

	lang := tab.Language
	fontSize := c.fontSizeSig.Peek()
	rowHeight := max(float32(22), fontSize*1.65)
	ctx := ui.Current()
	lineCount := doc.LineCount()
	selSig := ui.NewSignal[int32](int32(max(0, tab.ScrollLine)))

	listEl := ui.List(
		lineIndices(lineCount),
		func(idx int32) int32 { return idx },
		func(rowIdx32 int32, _ ui.ListRow) {
			rowIdx := int(rowIdx32)
			spansMemo := ui.NewMemoFunc(func() []ui.Span {
				_ = c.largeEditVerSig.Get()
				tk := mygoui.TokensFrom(ctx.Theme())
				lineText, _ := doc.LineText(rowIdx, true)
				urls := notepad.FindURLRanges(lineText)
				return buildLargeLineSpans(tk, lineText, lang, urls, nil, -1, rowIdx)
			}, nil)
			ui.Row().Style(
				s.Height(rowHeight),
				s.Align(s.Center),
				s.AlignSelf(s.Stretch),
				s.Width(s.Fill),
			).Children(func() {
				ui.Row().Unselectable().Style(
					s.Width(64), s.Height(s.Fill), s.Padding(0, 10, 0, 6),
					s.Align(s.Center), s.Justify(s.End), s.Background(npGutterBg), s.NoShrink(true),
				).Children(func() {
					ui.Text(strconv.Itoa(rowIdx + 1)).Style(
						s.Font(mygoui.MonoFont), s.FontSize(max(10, fontSize-1)), s.TextColor(npLineNum), s.NoWrap(true),
					)
				})
				npDividerVFull()
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Padding(0, 10), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
					ui.Spans(spansMemo).Style(s.Font(mygoui.MonoFont), s.FontSize(c.fontSizeSig), s.NoWrap(true))
				})
			})
		},
	).
		RowHeight(rowHeight).
		Select(selSig).
		Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Width(s.Fill), s.Height(s.Fill))

	listEl.Selectable()
}

// buildLargeLineSpans combines mygo's native ui/syntax tokenization (via mygoui.SyntaxSpans)
// with clickable URL highlights and mmap search match highlights.
func buildLargeLineSpans(
	tk *mygoui.ThemeTokens,
	line string,
	lang notepad.Language,
	urls []notepad.URLMatch,
	matches []notepad.LargeSearchMatch,
	activeMatchIdx int,
	rowIdx int,
) []ui.Span {
	if line == "" {
		return []ui.Span{{Text: " ", Style: s.TextColor(npText)}}
	}

	// Collect search match ranges for rowIdx using O(log M) binary search.
	type matchRun struct {
		start, end int
		active     bool
	}
	var rowMatches []matchRun
	if len(matches) > 0 {
		idx := sort.Search(len(matches), func(i int) bool {
			return matches[i].Line >= rowIdx
		})
		for idx < len(matches) && matches[idx].Line == rowIdx {
			rowMatches = append(rowMatches, matchRun{
				start:  matches[idx].StartRune,
				end:    matches[idx].EndRune,
				active: idx == activeMatchIdx,
			})
			idx++
		}
	}

	// Fast path when no URLs or search matches exist on this line.
	if len(urls) == 0 && len(rowMatches) == 0 {
		if lang == notepad.LangText {
			return []ui.Span{{Text: line, Style: s.TextColor(npText)}}
		}
		return mygoui.SyntaxSpans(tk, string(lang), line)
	}

	runes := []rune(line)
	n := len(runes)
	styles := make([]s.Attr, n)
	for i := range styles {
		styles[i] = s.TextColor(npText)
	}

	if lang != notepad.LangText {
		pos := 0
		for _, sp := range mygoui.SyntaxSpans(tk, string(lang), line) {
			rLen := len([]rune(sp.Text))
			end := min(n, pos+rLen)
			for i := pos; i < end; i++ {
				styles[i] = sp.Style
			}
			pos = end
		}
	}

	linkStyle := s.Of(s.TextColor(npLink), s.FontWeight(s.Medium), s.Underline(true))
	for _, u := range urls {
		start := max(0, min(u.StartRune, n))
		end := max(start, min(u.EndRune, n))
		for i := start; i < end; i++ {
			styles[i] = linkStyle
		}
	}

	for _, m := range rowMatches {
		start := max(0, min(m.start, n))
		end := max(start, min(m.end, n))
		bg := npFindMatchBg
		if m.active {
			bg = npFindActiveBg
		}
		for i := start; i < end; i++ {
			styles[i] = s.Of(styles[i], s.Background(bg), s.FontWeight(s.Semibold))
		}
	}

	// Merge adjacent identical styles (by index range).
	var spans []ui.Span
	segStart := 0
	for i := 1; i <= n; i++ {
		if i == n || styles[i] != styles[segStart] {
			spans = append(spans, ui.Span{
				Text:  string(runes[segStart:i]),
				Style: styles[segStart],
			})
			segStart = i
		}
	}
	return spans
}

func formatLargeSize(bytes int64) string {
	switch {
	case bytes >= 1024*1024*1024:
		return fmt.Sprintf("%.2f GB", float64(bytes)/(1024*1024*1024))
	case bytes >= 1024*1024:
		return fmt.Sprintf("%.1f MB", float64(bytes)/(1024*1024))
	case bytes >= 1024:
		return fmt.Sprintf("%.1f KB", float64(bytes)/1024)
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}
