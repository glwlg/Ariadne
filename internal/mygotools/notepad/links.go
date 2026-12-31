package notepadui

import (
	"sort"

	"fancun/internal/mygoui"
	"fancun/internal/notepad"

	"github.com/egoist/mygo/ui"
)

type linkVisualSeg struct {
	x0, x1 float32
	yTop   float32
	yBot   float32
	yLine  float32
	url    string
}

// computeLineStartRunes builds the 0-based starting rune offset of every line in text.
func computeLineStartRunes(text string) []int {
	starts := []int{0}
	runeIdx := 0
	for _, r := range text {
		runeIdx++
		if r == '\n' {
			starts = append(starts, runeIdx)
		}
	}
	return starts
}

// computeVisibleLinkSegments computes editor-local bounding rects and underline coordinates
// only for URLs inside the currently visible lines of the editor.
func computeVisibleLinkSegments(
	ctx *ui.Context,
	text string,
	urls []notepad.URLMatch,
	lineStarts []int,
	lines *ui.TextLines,
	scrollX, scrollY float32,
	padLeft, padTop float32,
	fontSize float32,
	lineHeightMult float32,
	viewHeight float32,
) []linkVisualSeg {
	if len(urls) == 0 || len(lineStarts) == 0 || lines == nil {
		return nil
	}
	if viewHeight <= 0 {
		viewHeight = 900
	}
	totalLines := lines.Count()
	if totalLines <= 0 {
		totalLines = len(lineStarts)
	}
	firstLine := lines.At(scrollY)
	if firstLine < 0 {
		firstLine = 0
	}
	lastLine := lines.At(scrollY + viewHeight + 60)
	if lastLine < firstLine {
		lastLine = firstLine
	}
	if lastLine >= len(lineStarts) {
		lastLine = len(lineStarts) - 1
	}
	if lastLine >= totalLines {
		lastLine = totalLines - 1
	}

	visStartRune := lineStarts[firstLine]
	visEndRune := int(1<<31 - 1)
	if lastLine+1 < len(lineStarts) {
		visEndRune = lineStarts[lastLine+1]
	}

	// Binary search the first URL that may overlap [visStartRune, visEndRune)
	startIdx := sort.Search(len(urls), func(i int) bool {
		return urls[i].EndRune > visStartRune
	})
	if startIdx >= len(urls) || urls[startIdx].StartRune >= visEndRune {
		return nil
	}

	var segs []linkVisualSeg
	defaultRowH := fontSize * lineHeightMult
	var allRunes []rune
	var rowBuf []int

	for i := startIdx; i < len(urls); i++ {
		u := urls[i]
		if u.StartRune >= visEndRune {
			break
		}
		if allRunes == nil {
			allRunes = []rune(text)
		}

		// Find which logical line contains u.StartRune
		lineIdx := sort.Search(len(lineStarts), func(k int) bool {
			return lineStarts[k] > u.StartRune
		}) - 1
		if lineIdx < firstLine || lineIdx > lastLine {
			continue
		}
		lineStartRune := lineStarts[lineIdx]
		lineEndRune := len(allRunes)
		if lineIdx+1 < len(lineStarts) {
			lineEndRune = lineStarts[lineIdx+1] - 1 // exclude '\n'
		}
		if lineEndRune < lineStartRune {
			lineEndRune = lineStartRune
		}
		lineRunes := allRunes[lineStartRune:lineEndRune]

		uStartInLine := max(0, u.StartRune-lineStartRune)
		uEndInLine := min(len(lineRunes), u.EndRune-lineStartRune)
		if uEndInLine <= uStartInLine {
			continue
		}

		rowBuf = lines.AppendRows(rowBuf[:0], lineIdx)
		if len(rowBuf) == 0 {
			rowBuf = append(rowBuf, 0)
		}
		lineTop := lines.Top(lineIdx)
		rowH := defaultRowH
		if lineIdx+1 < totalLines {
			if spanH := lines.Top(lineIdx+1) - lineTop; spanH > 1 {
				rowH = spanH / float32(len(rowBuf))
			}
		}

		for rIdx := 0; rIdx < len(rowBuf); rIdx++ {
			rStart := rowBuf[rIdx]
			rEnd := len(lineRunes)
			if rIdx+1 < len(rowBuf) {
				rEnd = rowBuf[rIdx+1]
			}
			sStart := max(uStartInLine, rStart)
			sEnd := min(uEndInLine, rEnd)
			if sEnd <= sStart {
				continue
			}

			var prefixW float32
			if sStart > rStart {
				prefixW, _ = ctx.MeasureText(0, ui.Span{
					Text: string(lineRunes[rStart:sStart]),
					Font: mygoui.MonoFont,
					Size: fontSize,
				})
			}
			segW, _ := ctx.MeasureText(0, ui.Span{
				Text:   string(lineRunes[sStart:sEnd]),
				Font:   mygoui.MonoFont,
				Size:   fontSize,
				Weight: 500,
			})
			if segW <= 0 {
				continue
			}

			x0 := padLeft - scrollX + prefixW
			x1 := x0 + segW
			yTop := lineTop + float32(rIdx)*rowH - scrollY + padTop
			yBot := yTop + rowH
			yLine := yBot - 3.0

			segs = append(segs, linkVisualSeg{
				x0:    x0,
				x1:    x1,
				yTop:  yTop,
				yBot:  yBot,
				yLine: yLine,
				url:   u.URL,
			})
		}
	}
	return segs
}

func hitTestLinkSegments(segs []linkVisualSeg, x, y float32) string {
	for _, seg := range segs {
		if x >= seg.x0 && x <= seg.x1 && y >= seg.yTop && y <= seg.yBot {
			return seg.url
		}
	}
	return ""
}
