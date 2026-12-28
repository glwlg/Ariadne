package mygoui

import (
	"encoding/json/jsontext"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// LooksLikeJSON reports whether trimmed text starts with a JSON object or array delimiter.
func LooksLikeJSON(s string) bool {
	trimmed := strings.TrimSpace(s)
	return strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")
}

// FormatJSONLossless pretty-prints valid JSON using 2-space indentation while
// preserving arbitrary-precision numbers without float64 rounding.
func FormatJSONLossless(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	v := jsontext.Value(trimmed)
	if err := v.Indent(jsontext.WithIndent("  ")); err != nil {
		return raw, false
	}
	return string(v), true
}

// JSONSpans tokenizes JSON (including truncated/partial JSON snippets) into
// syntax-colored spans using Lobe theme tokens.
func JSONSpans(tk *theme.Tokens, src string) []ui.Span {
	if src == "" {
		return nil
	}
	spans := make([]ui.Span, 0, 32)
	appendSpan := func(text string, col ui.Color, weight int) {
		if text == "" {
			return
		}
		if n := len(spans); n > 0 && spans[n-1].Color == col && spans[n-1].Weight == weight {
			spans[n-1].Text += text
			return
		}
		spans = append(spans, ui.Span{Text: text, Color: col, Weight: weight})
	}

	n := len(src)
	i := 0
	for i < n {
		b := src[i]
		switch {
		case b == ' ' || b == '\t' || b == '\r' || b == '\n':
			start := i
			for i < n && (src[i] == ' ' || src[i] == '\t' || src[i] == '\r' || src[i] == '\n') {
				i++
			}
			appendSpan(src[start:i], tk.Text, 0)

		case b == '"':
			start := i
			i++
			escaped := false
			for i < n {
				c := src[i]
				i++
				if escaped {
					escaped = false
					continue
				}
				if c == '\\' {
					escaped = true
					continue
				}
				if c == '"' {
					break
				}
			}
			// Look ahead past whitespace to distinguish object keys ("k":) from string values.
			j := i
			for j < n && (src[j] == ' ' || src[j] == '\t' || src[j] == '\r' || src[j] == '\n') {
				j++
			}
			if j < n && src[j] == ':' {
				appendSpan(src[start:i], tk.Geekblue, 500)
			} else {
				appendSpan(src[start:i], tk.Success, 0)
			}

		case b == '{' || b == '}' || b == '[' || b == ']' || b == ':' || b == ',':
			appendSpan(src[i:i+1], tk.TextTertiary, 0)
			i++

		case b == '-' || (b >= '0' && b <= '9'):
			start := i
			if src[i] == '-' {
				i++
			}
			for i < n && (src[i] >= '0' && src[i] <= '9') {
				i++
			}
			if i < n && src[i] == '.' {
				i++
				for i < n && (src[i] >= '0' && src[i] <= '9') {
					i++
				}
			}
			if i < n && (src[i] == 'e' || src[i] == 'E') {
				i++
				if i < n && (src[i] == '+' || src[i] == '-') {
					i++
				}
				for i < n && (src[i] >= '0' && src[i] <= '9') {
					i++
				}
			}
			appendSpan(src[start:i], tk.Orange, 0)

		case b == 't' && strings.HasPrefix(src[i:], "true") && isJSONBoundary(src, i+4):
			appendSpan("true", tk.Purple, 600)
			i += 4
		case b == 'f' && strings.HasPrefix(src[i:], "false") && isJSONBoundary(src, i+5):
			appendSpan("false", tk.Purple, 600)
			i += 5
		case b == 'n' && strings.HasPrefix(src[i:], "null") && isJSONBoundary(src, i+4):
			appendSpan("null", tk.Purple, 600)
			i += 4

		default:
			start := i
			i++
			for i < n {
				c := src[i]
				if c == '"' || c == '{' || c == '}' || c == '[' || c == ']' || c == ':' || c == ',' || c == ' ' || c == '\t' || c == '\r' || c == '\n' {
					break
				}
				i++
			}
			appendSpan(src[start:i], tk.TextSecondary, 0)
		}
	}
	return spans
}

func isJSONBoundary(src string, idx int) bool {
	if idx >= len(src) {
		return true
	}
	r := rune(src[idx])
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
}

type cachedJSONSpans struct {
	src   string
	dark  bool
	spans []ui.Span
}

// JSONBlock renders syntax-highlighted JSON inside a bordered monospace surface
// with per-element span caching so static frames do zero re-lexing.
func JSONBlock(c *ui.Context, src string, fontSize float32) ui.Element {
	tk := Tokens(c)
	if fontSize <= 0 {
		fontSize = 12
	}
	root := ui.Column(c).
		Padding(10, 12).
		Radius(tk.BorderRadius).
		Background(tk.BgLayout).
		Border(1, tk.BorderSecondary).
		AlignSelf(ui.Stretch).
		Shrink(0)

	cache := ui.Local(root, "json-spans", func() cachedJSONSpans { return cachedJSONSpans{} })
	if cache.src != src || cache.dark != tk.Dark {
		*cache = cachedJSONSpans{
			src:   src,
			dark:  tk.Dark,
			spans: JSONSpans(tk, src),
		}
	}

	root.Children(func() {
		ui.RichText(c, cache.spans...).
			Font("monospace").
			FontSize(fontSize).
			LineHeight(1.6).
			AlignSelf(ui.Stretch)
	})
	return root
}
