package notepadui

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"fancun/internal/mygoui"
	"fancun/internal/notepad"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

type largeViewState struct {
	tabID         string
	list          ui.ListState
	selectedLine  int
	editingLine   int // -1 when not editing inline
	editDraft     string
	focusEditNext bool

	// Async mmap search state
	searchQuery  string
	searchCase   bool
	searching    bool
	searchCapped bool
	searchCancel context.CancelFunc
	matches      []notepad.LargeSearchMatch
	activeMatch  int

	// Jump to line (Ctrl+G)
	gotoOpen      bool
	gotoInput     string
	focusGotoNext bool
}

func newLargeViewState() largeViewState {
	// Leave list.Selected nil so ui.List().Selectable() handles native character/multi-line drag selection.
	return largeViewState{
		editingLine: -1,
	}
}

func (s *largeViewState) resetForTab(tabID string, scrollLine int) {
	if s.searchCancel != nil {
		s.searchCancel()
		s.searchCancel = nil
	}
	s.tabID = tabID
	s.selectedLine = scrollLine
	if s.selectedLine < 0 {
		s.selectedLine = 0
	}
	s.editingLine = -1
	s.editDraft = ""
	s.searching = false
	s.searchQuery = ""
	s.matches = nil
	s.activeMatch = 0
	s.searchCapped = false
	s.list = ui.ListState{}
	if scrollLine > 0 {
		s.list.ScrollTo(scrollLine, ui.Start)
	}
}

func (c *controller) ensureLargeState(tab notepad.Tab) *notepad.LargeDoc {
	if !tab.Large || c.deps.Notepad == nil {
		return nil
	}
	if c.large.tabID != tab.ID {
		c.large.resetForTab(tab.ID, tab.ScrollLine)
	}
	return c.deps.Notepad.LargeDoc(tab.ID)
}

func (c *controller) triggerLargeSearch(doc *notepad.LargeDoc, query string, caseSensitive bool) {
	if doc == nil {
		return
	}
	c.mu.Lock()
	if c.large.searchQuery == query && c.large.searchCase == caseSensitive {
		c.mu.Unlock()
		return
	}
	if c.large.searchCancel != nil {
		c.large.searchCancel()
		c.large.searchCancel = nil
	}
	c.large.searchQuery = query
	c.large.searchCase = caseSensitive
	c.large.matches = nil
	c.large.activeMatch = 0
	c.large.searchCapped = false
	if query == "" {
		c.large.searching = false
		c.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.large.searchCancel = cancel
	c.large.searching = true
	tabID := c.large.tabID
	win := c.win
	c.mu.Unlock()

	go func() {
		matches, capped := doc.Search(ctx, query, caseSensitive)
		if ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		if c.large.tabID == tabID && c.large.searchQuery == query && c.large.searchCase == caseSensitive {
			c.large.matches = matches
			c.large.searchCapped = capped
			c.large.searching = false
			c.large.activeMatch = 0
			if len(matches) > 0 {
				c.large.selectedLine = matches[0].Line
				c.large.list.ScrollTo(matches[0].Line, ui.Center)
			}
		}
		w := c.win
		if w == nil {
			w = win
		}
		c.mu.Unlock()
		mygoui.Invalidate(w)
	}()
}

func (c *controller) jumpLargeFindMatch(delta int) {
	c.mu.Lock()
	n := len(c.large.matches)
	if n == 0 {
		c.mu.Unlock()
		return
	}
	next := (c.large.activeMatch + delta) % n
	if next < 0 {
		next += n
	}
	c.large.activeMatch = next
	targetLine := c.large.matches[next].Line
	c.large.selectedLine = targetLine
	c.large.list.ScrollTo(targetLine, ui.Center)
	c.mu.Unlock()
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
	c.large.selectedLine = target
	c.large.list.ScrollTo(target, ui.Center)
	c.large.gotoOpen = false
}

func (c *controller) beginEditLargeLine(doc *notepad.LargeDoc, lineIdx int) {
	if doc == nil || lineIdx < 0 || lineIdx >= doc.LineCount() {
		return
	}
	text, _ := doc.LineText(lineIdx, false)
	c.large.editingLine = lineIdx
	c.large.editDraft = text
	c.large.focusEditNext = true
}

func (c *controller) commitEditLargeLine(tabID string) {
	if c.large.editingLine < 0 || c.deps.Notepad == nil {
		return
	}
	lineIdx := c.large.editingLine
	if updated, ok := c.deps.Notepad.UpdateLargeLine(tabID, lineIdx, c.large.editDraft); ok {
		c.replaceCachedTab(updated)
		c.toasts.Info(c.currentWindow(), fmt.Sprintf("已修改第 %d 行（按 Ctrl+S 流式保存）", lineIdx+1))
	}
	c.large.editingLine = -1
	c.large.editDraft = ""
}

func (c *controller) renderLargeGotoBar(ctx *ui.Context, pal *notepadPalette, doc *notepad.LargeDoc) {
	total := 1
	if doc != nil {
		total = doc.LineCount()
	}
	ui.Row(ctx).
		Height(38).
		Padding(0, 12).
		Gap(8).
		AlignItems(ui.Center).
		Background(pal.chromeBg).
		Shrink(0).
		Children(func() {
			ui.Text(ctx, "跳转到行：").FontSize(12).TextColor(pal.textMuted).SingleLine()
			inp := field.Input(ctx, &c.large.gotoInput, field.InputProps{
				Placeholder: fmt.Sprintf("1 - %d", total),
				Size:        theme.Small,
			}).Width(160)
			if c.large.focusGotoNext {
				inp.Focus()
				c.large.focusGotoNext = false
			}
			if inp.Submitted() {
				c.jumpLargeToLine(doc, c.large.gotoInput)
			}
			if action.Button(ctx, "跳转", action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Clicked() {
				c.jumpLargeToLine(doc, c.large.gotoInput)
			}
			if toolBtn(ctx, pal, nil, "顶部", false).Clicked() {
				c.jumpLargeToLine(doc, "1")
			}
			if toolBtn(ctx, pal, nil, "底部", false).Clicked() {
				c.jumpLargeToLine(doc, strconv.Itoa(total))
			}
			ui.Box(ctx).Grow(1)
			if toolBtn(ctx, pal, lucide.X(), "", false).Clicked() {
				c.large.gotoOpen = false
			}
		})
}

func (c *controller) renderLargePane(ctx *ui.Context, pal *notepadPalette, tab notepad.Tab, doc *notepad.LargeDoc) {
	if doc == nil {
		ui.Column(ctx).Grow(1).Padding(24).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(ctx, "无法打开大文件视图").FontSize(14).FontWeight(600).TextColor(pal.dirtyDot)
			ui.Text(ctx, tab.FilePath).FontSize(12).TextColor(pal.textMuted)
		})
		return
	}

	lineCount := doc.LineCount()
	if c.large.selectedLine >= lineCount {
		c.large.selectedLine = lineCount - 1
	}
	if c.large.selectedLine < 0 {
		c.large.selectedLine = 0
	}

	gutterWidth := float32(58)
	switch {
	case lineCount >= 10000000:
		gutterWidth = 86
	case lineCount >= 1000000:
		gutterWidth = 78
	case lineCount >= 100000:
		gutterWidth = 70
	case lineCount >= 10000:
		gutterWidth = 64
	}

	c.mu.Lock()
	matches := c.large.matches
	activeMatchIdx := c.large.activeMatch
	c.mu.Unlock()

	ui.Column(ctx).Grow(1).MinHeight(0).MinWidth(0).AlignSelf(ui.Stretch).Background(pal.editorBg).Children(func() {
		// Inline editor strip when editing a selected line of a large file
		if c.large.editingLine >= 0 {
			ui.Row(ctx).Padding(6, 12).Gap(8).AlignItems(ui.Center).Background(pal.chromeBg).Shrink(0).Children(func() {
				ui.Text(ctx, fmt.Sprintf("编辑第 %d 行", c.large.editingLine+1)).FontSize(12).FontWeight(600).TextColor(pal.synLink).SingleLine()
				inp := field.Input(ctx, &c.large.editDraft, field.InputProps{
					Size: theme.Small,
				}).Grow(1)
				if c.large.focusEditNext {
					inp.Focus()
					c.large.focusEditNext = false
				}
				if inp.Submitted() {
					c.commitEditLargeLine(tab.ID)
				}
				if action.Button(ctx, "应用", action.ButtonProps{
					Size:    theme.Small,
					Variant: action.Primary,
				}).Clicked() {
					c.commitEditLargeLine(tab.ID)
				}
				if action.Button(ctx, "取消", action.ButtonProps{
					Size:    theme.Small,
					Variant: action.Default,
				}).Clicked() {
					c.large.editingLine = -1
					c.large.editDraft = ""
				}
			})
			notepadDividerH(ctx, pal)
		}

		fontSize := c.currentFontSize()
		rowHeight := max(float32(20), fontSize*1.65)

		// Virtualized selectable row list: renders ONLY ~35 visible rows out of millions of lines
		// and supports native drag-select across single or multiple lines + Ctrl+C (excluding gutter line numbers).
		ui.List(ctx, &c.large.list, lineCount, func(rowIdx int) {
			lineText, _ := doc.LineText(rowIdx, true)
			isSel := rowIdx == c.large.selectedLine

			row := ui.Row(ctx).
				Height(rowHeight).
				AlignItems(ui.Center).
				AlignSelf(ui.Stretch).
				Background(pal.editorBg)
			if isSel {
				row.Background(pal.chromeBg)
			}

			urls := notepad.FindURLRanges(lineText)
			row.Children(func() {
				// Unselectable line-number gutter cell: click selects line, double-click edits inline.
				numCol := pal.lineNum
				numWeight := 400
				if isSel {
					numCol = pal.lineNumCur
					numWeight = 600
				}
				gutterCell := ui.Row(ctx).
					Width(gutterWidth).
					FillHeight().
					Padding(0, 10, 0, 6).
					AlignItems(ui.Center).
					Justify(ui.End).
					Background(pal.gutterBg).
					Unselectable().
					Shrink(0).
					Cursor(ui.CursorPointer)
				gutterCell.Children(func() {
					ui.Text(ctx, strconv.Itoa(rowIdx+1)).
						Font(mygoui.MonoFont).
						FontSize(max(10, fontSize-1)).
						FontWeight(numWeight).
						TextColor(numCol).
						SingleLine()
				})
				if gutterCell.Clicked() {
					c.large.selectedLine = rowIdx
				}
				if gutterCell.DoubleClicked() {
					c.large.selectedLine = rowIdx
					c.beginEditLargeLine(doc, rowIdx)
				}

				notepadDividerVFull(ctx, pal)

				// Single selectable paragraph per row so multi-line drag-select & Ctrl+C copies clean lines
				// without inserting spurious newlines or copying gutter line numbers.
				spans := buildLargeLineSpans(pal, lineText, tab.Language, urls, matches, activeMatchIdx, rowIdx)
				textBox := ui.Row(ctx).
					Grow(1).
					MinWidth(0).
					FillHeight().
					Padding(0, 12).
					AlignItems(ui.Center).
					Clip()
				var hoveredURL string
				var textEl ui.Element
				textBox.Children(func() {
					if len(spans) == 0 {
						textEl = ui.Text(ctx, " ").Font(mygoui.MonoFont).FontSize(fontSize).SingleLine()
					} else if len(spans) == 1 && spans[0].Color == pal.text && spans[0].Weight == 0 && !spans[0].Underline {
						textEl = ui.Text(ctx, spans[0].Text).Font(mygoui.MonoFont).FontSize(fontSize).TextColor(pal.text).SingleLine()
					} else {
						textEl = ui.RichText(ctx, spans...).Font(mygoui.MonoFont).FontSize(fontSize).SingleLine()
					}
					if len(urls) > 0 {
						if px, _, over := textEl.PointerPosition(); over {
							hoveredURL = hitTestLargeLineURL(ctx, lineText, urls, px, fontSize)
							if hoveredURL != "" {
								textEl.Cursor(ui.CursorPointer)
							}
						}
					}
				})
				// Observe pointer events without setting flagClickable so native Selectable() drag-select works cleanly.
				rowCopy := rowIdx
				urlCopy := hoveredURL
				textBox.ObserveInput(func(ev ui.InputEvent) {
					if ev.Kind == ui.InputPointerDown {
						c.large.selectedLine = rowCopy
						if ev.Clicks >= 2 && urlCopy != "" {
							c.openExternalURL(urlCopy)
						}
					}
				})
			})
		}).Selectable().Grow(1).MinHeight(0).MinWidth(0).AlignSelf(ui.Stretch)

		// Persist visible top line lazily for session restore
		if first, _ := c.large.list.Visible(); first >= 0 && first != tab.ScrollLine && c.deps.Notepad != nil {
			c.deps.Notepad.UpdateScrollLine(tab.ID, first)
		}
	})
}

func hitTestLargeLineURL(ctx *ui.Context, line string, urls []notepad.URLMatch, px float32, fontSize float32) string {
	if len(urls) == 0 || px < 0 {
		return ""
	}
	runes := []rune(line)
	n := len(runes)
	for _, u := range urls {
		s := max(0, min(u.StartRune, n))
		e := max(s, min(u.EndRune, n))
		if e <= s {
			continue
		}
		var x0 float32
		if s > 0 {
			x0, _ = ctx.MeasureText(0, ui.Span{Text: string(runes[:s]), Font: mygoui.MonoFont, Size: fontSize})
		}
		w, _ := ctx.MeasureText(0, ui.Span{Text: string(runes[s:e]), Font: mygoui.MonoFont, Size: fontSize, Weight: 500})
		if px >= x0 && px <= x0+w {
			return u.URL
		}
	}
	return ""
}

func buildLargeLineSpans(pal *notepadPalette, line string, lang notepad.Language, urls []notepad.URLMatch, matches []notepad.LargeSearchMatch, activeMatchIdx int, rowIdx int) []ui.Span {
	if line == "" {
		return nil
	}

	type styledRun struct {
		start, end int
		col        ui.Color
		weight     int
		underline  bool
	}
	var runs []styledRun

	if lang != notepad.LangText {
		for _, r := range appendLanguageRanges(nil, pal, lang, line) {
			runs = append(runs, styledRun{start: r.Start, end: r.End, col: r.Color, weight: r.Weight})
		}
	}

	for _, u := range urls {
		runs = append(runs, styledRun{start: u.StartRune, end: u.EndRune, col: pal.synLink, weight: 500, underline: true})
	}

	if len(matches) > 0 {
		// Binary search first match on rowIdx (O(log M))
		idx := sort.Search(len(matches), func(i int) bool {
			return matches[i].Line >= rowIdx
		})
		for idx < len(matches) && matches[idx].Line == rowIdx {
			col := pal.findMatch
			w := 600
			if idx == activeMatchIdx {
				col = pal.findActive
				w = 700
			}
			runs = append(runs, styledRun{
				start:  matches[idx].StartRune,
				end:    matches[idx].EndRune,
				col:    col,
				weight: w,
			})
			idx++
		}
	}

	if len(runs) == 0 {
		return []ui.Span{{Text: line, Color: pal.text}}
	}

	runes := []rune(line)
	n := len(runes)
	colors := make([]ui.Color, n)
	weights := make([]int, n)
	underlines := make([]bool, n)
	for i := range colors {
		colors[i] = pal.text
	}
	for _, r := range runs {
		s := max(0, min(r.start, n))
		e := max(s, min(r.end, n))
		for i := s; i < e; i++ {
			colors[i] = r.col
			weights[i] = r.weight
			if r.underline {
				underlines[i] = true
			}
		}
	}

	var spans []ui.Span
	segStart := 0
	for i := 1; i <= n; i++ {
		if i == n || colors[i] != colors[segStart] || weights[i] != weights[segStart] || underlines[i] != underlines[segStart] {
			spans = append(spans, ui.Span{
				Text:      string(runes[segStart:i]),
				Color:     colors[segStart],
				Weight:    weights[segStart],
				Underline: underlines[segStart],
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
