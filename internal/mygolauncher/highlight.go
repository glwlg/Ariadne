package mygolauncher

import (
	"strings"
	"sync"
	"unicode"

	"fancun/internal/mygoui"
	"fancun/internal/pinyin"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const highlightSpanCacheLimit = 512

type highlightCacheKey struct {
	title    string
	query    string
	useToken bool
	dark     bool
	normal   s.Color
	accent   s.Color
}

type highlightSpanCache struct {
	mu    sync.RWMutex
	items map[highlightCacheKey][]ui.Span
	order []highlightCacheKey
}

var defaultHighlightCache = &highlightSpanCache{
	items: make(map[highlightCacheKey][]ui.Span, 64),
}

func (c *highlightSpanCache) get(key highlightCacheKey) ([]ui.Span, bool) {
	c.mu.RLock()
	spans, ok := c.items[key]
	c.mu.RUnlock()
	return spans, ok
}

func (c *highlightSpanCache) set(key highlightCacheKey, spans []ui.Span) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.items[key]; exists {
		c.items[key] = spans
		return
	}
	if len(c.order) >= highlightSpanCacheLimit {
		evict := c.order[0]
		c.order = c.order[1:]
		delete(c.items, evict)
	}
	c.order = append(c.order, key)
	c.items[key] = spans
}

// highlightTitleSpans splits title into normal and highlighted spans matching any
// space-separated query token via case-insensitive literal match OR CJK pinyin-initial match.
// Results are cached in a bounded thread-safe cache. Returns nil when no characters matched.
func highlightTitleSpans(title string, query string, tk *mygoui.ThemeTokens) []ui.Span {
	trimmedQuery := strings.ToLower(strings.TrimSpace(query))
	if trimmedQuery == "" || title == "" {
		return nil
	}

	normalColor := s.Palette.Text
	accentColor := s.Palette.Accent
	key := highlightCacheKey{
		title: title,
		query: trimmedQuery,
	}
	if tk != nil {
		normalColor = tk.Text
		accentColor = tk.Primary
		key.useToken = true
		key.dark = tk.Dark
		key.normal = normalColor
		key.accent = accentColor
	}

	if cached, ok := defaultHighlightCache.get(key); ok {
		return cached
	}

	spans := computeHighlightTitleSpans(title, trimmedQuery, normalColor, accentColor)
	defaultHighlightCache.set(key, spans)
	return spans
}

func computeHighlightTitleSpans(title string, normalizedQuery string, normalColor, accentColor s.Color) []ui.Span {
	tokens := strings.Fields(normalizedQuery)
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

	normalStyle := s.Of(s.TextColor(normalColor), s.FontWeight(s.Semibold))
	accentStyle := s.Of(s.TextColor(accentColor), s.FontWeight(s.Bold))

	spans := make([]ui.Span, 0, 8)
	start := 0
	for start < len(runes) {
		isHit := marked[start]
		end := start + 1
		for end < len(runes) && marked[end] == isHit {
			end++
		}
		attr := normalStyle
		if isHit {
			attr = accentStyle
		}
		spans = append(spans, ui.Span{
			Text:  string(runes[start:end]),
			Style: attr,
		})
		start = end
	}
	return spans
}
