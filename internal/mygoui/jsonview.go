package mygoui

import (
	"encoding/json/jsontext"
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// LooksLikeJSON reports whether trimmed text starts with a JSON object or array delimiter.
func LooksLikeJSON(str string) bool {
	trimmed := strings.TrimSpace(str)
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
// syntax-colored mygo 1.0 ui.Span slices using ThemeTokens.
func JSONSpans(tk *ThemeTokens, src string) []ui.Span {
	if src == "" {
		return nil
	}
	if tk == nil {
		tk = PresetTokens(PresetDefault, false)
	}
	spans := make([]ui.Span, 0, 32)
	var lastCol s.Color
	var lastWeight s.Weight
	appendSpan := func(text string, col s.Color, weight s.Weight) {
		if text == "" {
			return
		}
		if n := len(spans); n > 0 && lastCol == col && lastWeight == weight {
			spans[n-1].Text += text
			return
		}
		lastCol = col
		lastWeight = weight
		var attr s.Attr
		if weight != 0 {
			attr = s.Of(s.TextColor(col), s.FontWeight(weight))
		} else {
			attr = s.TextColor(col)
		}
		spans = append(spans, ui.Span{Text: text, Style: attr})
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
			j := i
			for j < n && (src[j] == ' ' || src[j] == '\t' || src[j] == '\r' || src[j] == '\n') {
				j++
			}
			if j < n && src[j] == ':' {
				appendSpan(src[start:i], tk.Geekblue, s.Medium)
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
			appendSpan("true", tk.Purple, s.Semibold)
			i += 4
		case b == 'f' && strings.HasPrefix(src[i:], "false") && isJSONBoundary(src, i+5):
			appendSpan("false", tk.Purple, s.Semibold)
			i += 5
		case b == 'n' && strings.HasPrefix(src[i:], "null") && isJSONBoundary(src, i+4):
			appendSpan("null", tk.Purple, s.Semibold)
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

// JSONBlock renders syntax-highlighted JSON inside a bordered monospace surface
// with reactive memoized tokenization (zero re-lexing on unrelated frames).
func JSONBlock(src func() string, fontSize float32) ui.Element {
	if fontSize <= 0 {
		fontSize = 12
	}
	c := ui.Current()
	spans := ui.NewMemoFunc(func() []ui.Span {
		tk := TokensFrom(c.Theme())
		return JSONSpans(tk, src())
	}, nil)

	return ui.Column().Style(
		s.Padding(10, 12),
		s.Radius(6),
		s.Background(s.Palette.Background),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
	).Children(func() {
		ui.Spans(spans).Style(
			s.Font(MonoFont),
			s.FontSize(fontSize),
			s.LineHeight(1.6),
			s.AlignSelf(s.Stretch),
		)
	})
}
