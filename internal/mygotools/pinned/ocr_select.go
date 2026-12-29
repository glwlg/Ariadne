package pinned

import (
	"math"
	"sort"
	"strings"
	"unicode"

	"fancun/internal/ocr"
)

type normRect struct {
	X float64
	Y float64
	W float64
	H float64
}

type ocrLineLayout struct {
	Text    string
	Runes   []rune
	Rect    normRect  // normalized [0..1] in image space
	Adv     []float64 // len == len(Runes)+1; cumulative visual advance [0..1]
	SameRow bool      // true when visually continuing the previous line's horizontal row
}

type ocrSelection struct {
	Active     bool
	AnchorLine int
	AnchorChar int
	FocusLine  int
	FocusChar  int
}

func (s ocrSelection) isEmpty() bool {
	return !s.Active || (s.AnchorLine == s.FocusLine && s.AnchorChar == s.FocusChar)
}

func (s ocrSelection) normalized(lines []ocrLineLayout) (startLine, startChar, endLine, endChar int, ok bool) {
	if !s.Active || len(lines) == 0 {
		return 0, 0, 0, 0, false
	}
	al := clampIntRange(s.AnchorLine, 0, len(lines)-1)
	fl := clampIntRange(s.FocusLine, 0, len(lines)-1)
	ac := clampIntRange(s.AnchorChar, 0, len(lines[al].Runes))
	fc := clampIntRange(s.FocusChar, 0, len(lines[fl].Runes))
	if al < fl || (al == fl && ac <= fc) {
		startLine, startChar, endLine, endChar = al, ac, fl, fc
	} else {
		startLine, startChar, endLine, endChar = fl, fc, al, ac
	}
	if startLine == endLine && startChar == endChar {
		return startLine, startChar, endLine, endChar, false
	}
	return startLine, startChar, endLine, endChar, true
}

func (s ocrSelection) selectedText(lines []ocrLineLayout) string {
	startLine, startChar, endLine, endChar, ok := s.normalized(lines)
	if !ok {
		return ""
	}
	var b strings.Builder
	for i := startLine; i <= endLine; i++ {
		line := lines[i]
		c0 := 0
		c1 := len(line.Runes)
		if i == startLine {
			c0 = startChar
		}
		if i == endLine {
			c1 = endChar
		}
		if c1 <= c0 {
			continue
		}
		if b.Len() > 0 {
			if line.SameRow {
				b.WriteByte(' ')
			} else {
				b.WriteByte('\n')
			}
		}
		b.WriteString(string(line.Runes[c0:c1]))
	}
	return b.String()
}

func (s ocrSelection) highlightRects(lines []ocrLineLayout) []normRect {
	startLine, startChar, endLine, endChar, ok := s.normalized(lines)
	if !ok {
		return nil
	}
	rects := make([]normRect, 0, endLine-startLine+1)
	for i := startLine; i <= endLine; i++ {
		line := lines[i]
		n := len(line.Runes)
		if n == 0 || len(line.Adv) != n+1 {
			continue
		}
		c0 := 0
		c1 := n
		if i == startLine {
			c0 = startChar
		}
		if i == endLine {
			c1 = endChar
		}
		if c1 <= c0 {
			continue
		}
		f0 := line.Adv[c0]
		f1 := line.Adv[c1]
		if f1 <= f0 {
			continue
		}
		rects = append(rects, normRect{
			X: line.Rect.X + line.Rect.W*f0,
			Y: line.Rect.Y,
			W: line.Rect.W * (f1 - f0),
			H: line.Rect.H,
		})
	}
	return rects
}

func buildOCRLineLayouts(lines []ocr.Line, imgW, imgH int) []ocrLineLayout {
	if len(lines) == 0 || imgW <= 0 || imgH <= 0 {
		return nil
	}
	fw := float64(imgW)
	fh := float64(imgH)
	raw := make([]ocrLineLayout, 0, len(lines))
	for _, line := range lines {
		text := strings.TrimSpace(line.Text)
		if text == "" || line.Rect.Width <= 0 || line.Rect.Height <= 0 {
			continue
		}
		x1 := clampFloat(float64(line.Rect.X)/fw, 0, 1)
		y1 := clampFloat(float64(line.Rect.Y)/fh, 0, 1)
		x2 := clampFloat(float64(line.Rect.X+line.Rect.Width)/fw, 0, 1)
		y2 := clampFloat(float64(line.Rect.Y+line.Rect.Height)/fh, 0, 1)
		if x2-x1 <= 1e-6 || y2-y1 <= 1e-6 {
			continue
		}
		runes := []rune(text)
		adv := computeRuneAdvances(runes)
		raw = append(raw, ocrLineLayout{
			Text:  text,
			Runes: runes,
			Rect: normRect{
				X: x1,
				Y: y1,
				W: x2 - x1,
				H: y2 - y1,
			},
			Adv: adv,
		})
	}
	if len(raw) == 0 {
		return nil
	}
	return sortOCRReadingOrder(raw)
}

func sortOCRReadingOrder(items []ocrLineLayout) []ocrLineLayout {
	if len(items) <= 1 {
		return items
	}
	sort.SliceStable(items, func(i, j int) bool {
		ci := items[i].Rect.Y + items[i].Rect.H*0.5
		cj := items[j].Rect.Y + items[j].Rect.H*0.5
		if math.Abs(ci-cj) > 1e-6 {
			return ci < cj
		}
		return items[i].Rect.X < items[j].Rect.X
	})

	type rowGroup struct {
		y1, y2 float64
		items  []ocrLineLayout
	}
	var rows []rowGroup
	for _, item := range items {
		iy1 := item.Rect.Y
		iy2 := item.Rect.Y + item.Rect.H
		placed := false
		for rIdx := range rows {
			row := &rows[rIdx]
			overlap := math.Min(row.y2, iy2) - math.Max(row.y1, iy1)
			minH := math.Min(row.y2-row.y1, item.Rect.H)
			rowCenter := (row.y1 + row.y2) * 0.5
			itemCenter := (iy1 + iy2) * 0.5
			if minH > 0 && (overlap >= 0.45*minH || math.Abs(rowCenter-itemCenter) <= 0.45*minH) {
				row.items = append(row.items, item)
				row.y1 = math.Min(row.y1, iy1)
				row.y2 = math.Max(row.y2, iy2)
				placed = true
				break
			}
		}
		if !placed {
			rows = append(rows, rowGroup{
				y1:    iy1,
				y2:    iy2,
				items: []ocrLineLayout{item},
			})
		}
	}

	sort.SliceStable(rows, func(i, j int) bool {
		return (rows[i].y1+rows[i].y2)*0.5 < (rows[j].y1+rows[j].y2)*0.5
	})

	out := make([]ocrLineLayout, 0, len(items))
	for _, row := range rows {
		sort.SliceStable(row.items, func(i, j int) bool {
			return row.items[i].Rect.X < row.items[j].Rect.X
		})
		for idx, item := range row.items {
			item.SameRow = idx > 0
			out = append(out, item)
		}
	}
	return out
}

func computeRuneAdvances(runes []rune) []float64 {
	adv := make([]float64, len(runes)+1)
	if len(runes) == 0 {
		return adv
	}
	total := 0.0
	for i, r := range runes {
		total += runeVisualWeight(r)
		adv[i+1] = total
	}
	if total <= 0 {
		for i := range runes {
			adv[i+1] = float64(i+1) / float64(len(runes))
		}
		return adv
	}
	for i := 1; i < len(adv)-1; i++ {
		adv[i] /= total
	}
	adv[len(adv)-1] = 1.0
	return adv
}

func runeVisualWeight(r rune) float64 {
	switch r {
	case ' ', '\t':
		return 0.35
	case 'i', 'l', 'I', '1', '.', ',', ':', ';', '!', '|', '\'', '`':
		return 0.34
	case 'f', 'j', 'r', 't', '(', ')', '[', ']', '{', '}', '-', '/', '\\':
		return 0.42
	case 'm', 'w', 'M', 'W', '@', '%':
		return 0.78
	}
	if r >= 0x21 && r <= 0x7E {
		return 0.56
	}
	if isWideRune(r) {
		return 1.00
	}
	return 0.75
}

func isWideRune(r rune) bool {
	if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
		return true
	}
	// CJK punctuation and fullwidth ASCII variants.
	return (r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF)
}

func charIndexInLine(line ocrLineLayout, nx float64) int {
	n := len(line.Runes)
	if n == 0 || line.Rect.W <= 0 || len(line.Adv) != n+1 {
		return 0
	}
	frac := clampFloat((nx-line.Rect.X)/line.Rect.W, 0, 1)
	for i := 0; i < n; i++ {
		mid := (line.Adv[i] + line.Adv[i+1]) * 0.5
		if frac < mid {
			return i
		}
	}
	return n
}

func hitTestOCRLine(lines []ocrLineLayout, nx, ny, tolX, tolY float64) (lineIdx int, charIdx int, hit bool) {
	if len(lines) == 0 {
		return -1, 0, false
	}

	// Pass 1: exact containment.
	bestIdx := -1
	bestVert := math.MaxFloat64
	bestArea := math.MaxFloat64
	for i, line := range lines {
		r := line.Rect
		if nx >= r.X && nx <= r.X+r.W && ny >= r.Y && ny <= r.Y+r.H {
			cy := r.Y + r.H*0.5
			vert := math.Abs(ny - cy)
			area := r.W * r.H
			if bestIdx < 0 || vert < bestVert-1e-6 || (math.Abs(vert-bestVert) <= 1e-6 && area < bestArea) {
				bestIdx = i
				bestVert = vert
				bestArea = area
			}
		}
	}
	if bestIdx >= 0 {
		return bestIdx, charIndexInLine(lines[bestIdx], nx), true
	}

	// Pass 2: small hit tolerance around each text box for comfortable pointer targeting.
	bestDist := math.MaxFloat64
	for i, line := range lines {
		r := line.Rect
		if nx < r.X-tolX || nx > r.X+r.W+tolX || ny < r.Y-tolY || ny > r.Y+r.H+tolY {
			continue
		}
		dx := rectAxisDist(nx, r.X, r.X+r.W)
		dy := rectAxisDist(ny, r.Y, r.Y+r.H)
		d := dy*dy*4 + dx*dx
		if bestIdx < 0 || d < bestDist {
			bestIdx = i
			bestDist = d
		}
	}
	if bestIdx >= 0 {
		return bestIdx, charIndexInLine(lines[bestIdx], nx), true
	}
	return -1, 0, false
}

func nearestOCRCaret(lines []ocrLineLayout, nx, ny float64) (lineIdx int, charIdx int) {
	if len(lines) == 0 {
		return -1, 0
	}

	minY := lines[0].Rect.Y
	firstH := lines[0].Rect.H
	maxY := lines[0].Rect.Y + lines[0].Rect.H
	lastH := lines[0].Rect.H
	for _, line := range lines[1:] {
		if line.Rect.Y < minY {
			minY = line.Rect.Y
			firstH = line.Rect.H
		}
		if bottom := line.Rect.Y + line.Rect.H; bottom > maxY {
			maxY = bottom
			lastH = line.Rect.H
		}
	}
	if ny < minY-firstH*0.5 {
		return 0, 0
	}
	if ny > maxY+lastH*0.5 {
		last := len(lines) - 1
		return last, len(lines[last].Runes)
	}

	// Find minimum vertical distance to any line box.
	minDy := math.MaxFloat64
	for _, line := range lines {
		dy := rectAxisDist(ny, line.Rect.Y, line.Rect.Y+line.Rect.H)
		if dy < minDy {
			minDy = dy
		}
	}

	// Among lines sharing that nearest vertical band, pick the closest horizontally.
	bestIdx := 0
	bestDx := math.MaxFloat64
	bestCenterDy := math.MaxFloat64
	for i, line := range lines {
		r := line.Rect
		dy := rectAxisDist(ny, r.Y, r.Y+r.H)
		if dy > minDy+0.005 {
			continue
		}
		dx := rectAxisDist(nx, r.X, r.X+r.W)
		centerDy := math.Abs(ny - (r.Y + r.H*0.5))
		if dx < bestDx-1e-6 || (math.Abs(dx-bestDx) <= 1e-6 && centerDy < bestCenterDy) {
			bestIdx = i
			bestDx = dx
			bestCenterDy = centerDy
		}
	}
	return bestIdx, charIndexInLine(lines[bestIdx], nx)
}

func rectAxisDist(v, low, high float64) float64 {
	if v < low {
		return low - v
	}
	if v > high {
		return v - high
	}
	return 0
}
