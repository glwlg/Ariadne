package mygolauncher

import (
	"strings"
	"unicode"

	"fancun/internal/pinyin"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// highlightTitleSpans splits title into normal and highlighted spans matching any
// space-separated query token via case-insensitive literal match OR CJK pinyin-initial match.
// Returns nil when no characters matched (caller can render plain ui.Text).
func highlightTitleSpans(title string, query string, tk *theme.Tokens) []ui.Span {
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(tokens) == 0 || title == "" {
		return nil
	}
	runes := []rune(title)
	if len(runes) == 0 {
		return nil
	}
	lowerRunes := make([]rune, len(runes))
	for i, r := range runes {
		lowerRunes[i] = unicode.ToLower(r)
	}

	marked := make([]bool, len(runes))
	anyMarked := false

	// Build pinyin-initial projection with rune index mapping for CJK highlighting.
	var pyBytes []byte
	var pyRuneIdx []int
	hasCJK := pinyin.HasCJK(title)
	if hasCJK {
		pyBytes = make([]byte, 0, len(runes))
		pyRuneIdx = make([]int, 0, len(runes))
		for i, r := range runes {
			if r < 0x80 {
				c := byte(r)
				if c >= 'A' && c <= 'Z' {
					c += 'a' - 'A'
				}
				if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' {
					pyBytes = append(pyBytes, c)
					pyRuneIdx = append(pyRuneIdx, i)
				}
			} else if ini := pinyin.Initial(r); ini != 0 {
				pyBytes = append(pyBytes, ini)
				pyRuneIdx = append(pyRuneIdx, i)
			}
		}
	}
	pyStr := string(pyBytes)

	for _, tok := range tokens {
		tokRunes := []rune(tok)
		if len(tokRunes) == 0 {
			continue
		}
		// 1. Direct case-insensitive rune match
		matchedLiteral := false
		limit := len(lowerRunes) - len(tokRunes)
		for start := 0; start <= limit; start++ {
			ok := true
			for k := 0; k < len(tokRunes); k++ {
				if lowerRunes[start+k] != tokRunes[k] {
					ok = false
					break
				}
			}
			if ok {
				for k := 0; k < len(tokRunes); k++ {
					marked[start+k] = true
				}
				matchedLiteral = true
				anyMarked = true
				break
			}
		}
		if matchedLiteral || !hasCJK || pyStr == "" {
			continue
		}
		// 2. Pinyin-initial match (ASCII query tokens matching CJK runes)
		if idx := strings.Index(pyStr, tok); idx >= 0 {
			for k := 0; k < len(tok) && idx+k < len(pyRuneIdx); k++ {
				marked[pyRuneIdx[idx+k]] = true
				anyMarked = true
			}
		}
	}

	if !anyMarked {
		return nil
	}

	normalColor := ui.Hex("#111827")
	accentColor := ui.Hex("#2563EB")
	if tk != nil {
		normalColor = tk.Text
		accentColor = tk.Primary
	}

	spans := make([]ui.Span, 0, 8)
	start := 0
	for start < len(runes) {
		isHit := marked[start]
		end := start + 1
		for end < len(runes) && marked[end] == isHit {
			end++
		}
		col := normalColor
		weight := 600
		if isHit {
			col = accentColor
			weight = 700
		}
		spans = append(spans, ui.Span{
			Text:   string(runes[start:end]),
			Color:  col,
			Weight: weight,
		})
		start = end
	}
	return spans
}
