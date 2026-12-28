package notepadui

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"fancun/internal/notepad"

	"github.com/egoist/mygo/ui"
)

const maxSyntaxHighlightBytes = 256 * 1024

type findMatch struct {
	startRune int
	endRune   int
}

type highlightCache struct {
	src           string
	lang          notepad.Language
	query         string
	caseSensitive bool
	activeMatch   int
	paletteKey    string
	ranges        []ui.TextRange
	matches       []findMatch
	urlMatches    []notepad.URLMatch
	lineStarts    []int
}

func (hc *highlightCache) update(pal *notepadPalette, src string, lang notepad.Language, query string, caseSensitive bool, activeMatch int) ([]ui.TextRange, []findMatch) {
	if hc.src == src && hc.lang == lang && hc.query == query && hc.caseSensitive == caseSensitive && hc.activeMatch == activeMatch && hc.paletteKey == pal.key {
		return hc.ranges, hc.matches
	}

	var ranges []ui.TextRange
	var urlMatches []notepad.URLMatch
	var lineStarts []int
	if len(src) <= maxSyntaxHighlightBytes {
		ranges = appendLanguageRanges(ranges, pal, lang, src)
		urlMatches = notepad.FindURLRanges(src)
		if len(urlMatches) > 0 {
			lineStarts = computeLineStartRunes(src)
			for _, m := range urlMatches {
				ranges = append(ranges, ui.TextRange{
					Start:  m.StartRune,
					End:    m.EndRune,
					Color:  pal.synLink,
					Weight: 500,
				})
			}
		}
	}

	matches := findAllMatches(src, query, caseSensitive)
	for i, m := range matches {
		col := pal.findMatch
		weight := 600
		if i == activeMatch {
			col = pal.findActive
			weight = 700
		}
		ranges = append(ranges, ui.TextRange{
			Start:  m.startRune,
			End:    m.endRune,
			Color:  col,
			Weight: weight,
		})
	}

	*hc = highlightCache{
		src:           src,
		lang:          lang,
		query:         query,
		caseSensitive: caseSensitive,
		activeMatch:   activeMatch,
		paletteKey:    pal.key,
		ranges:        ranges,
		matches:       matches,
		urlMatches:    urlMatches,
		lineStarts:    lineStarts,
	}
	return hc.ranges, hc.matches
}

func findAllMatches(src, query string, caseSensitive bool) []findMatch {
	if query == "" || src == "" {
		return nil
	}
	haystack := src
	needle := query
	if !caseSensitive {
		haystack = strings.ToLower(src)
		needle = strings.ToLower(query)
	}
	// Map matches via rune slices when case-folded so Unicode byte-length differences stay exact.
	if !caseSensitive {
		srcRunes := []rune(src)
		needleRunes := []rune(needle)
		nLen := len(needleRunes)
		if nLen == 0 || len(srcRunes) < nLen {
			return nil
		}
		var out []findMatch
		for i := 0; i <= len(srcRunes)-nLen; i++ {
			matched := true
			for j := 0; j < nLen; j++ {
				if unicode.ToLower(srcRunes[i+j]) != needleRunes[j] {
					matched = false
					break
				}
			}
			if matched {
				out = append(out, findMatch{startRune: i, endRune: i + nLen})
				i += nLen - 1
				if len(out) >= 2000 {
					break
				}
			}
		}
		return out
	}

	var out []findMatch
	needleRunes := utf8.RuneCountInString(needle)
	searchFrom := 0
	lastByte := 0
	runeOffset := 0
	for searchFrom < len(haystack) {
		idx := strings.Index(haystack[searchFrom:], needle)
		if idx < 0 {
			break
		}
		matchByte := searchFrom + idx
		runeOffset += utf8.RuneCountInString(haystack[lastByte:matchByte])
		lastByte = matchByte
		out = append(out, findMatch{
			startRune: runeOffset,
			endRune:   runeOffset + needleRunes,
		})
		searchFrom = matchByte + len(needle)
		if len(out) >= 2000 {
			break
		}
	}
	return out
}

func appendJSONRanges(dst []ui.TextRange, pal *notepadPalette, src string) []ui.TextRange {
	runes := []rune(src)
	n := len(runes)
	i := 0
	for i < n {
		r := runes[i]
		switch {
		case r == ' ' || r == '\t' || r == '\r' || r == '\n':
			i++
		case r == '"':
			start := i
			i++
			escaped := false
			for i < n {
				c := runes[i]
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
			for j < n && (runes[j] == ' ' || runes[j] == '\t' || runes[j] == '\r' || runes[j] == '\n') {
				j++
			}
			if j < n && runes[j] == ':' {
				dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synTag, Weight: 500})
			} else {
				dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synString})
			}
		case r == '{' || r == '}' || r == '[' || r == ']' || r == ':' || r == ',':
			dst = append(dst, ui.TextRange{Start: i, End: i + 1, Color: pal.synPunct})
			i++
		case r == '-' || (r >= '0' && r <= '9'):
			start := i
			if runes[i] == '-' {
				i++
			}
			for i < n && runes[i] >= '0' && runes[i] <= '9' {
				i++
			}
			if i < n && runes[i] == '.' {
				i++
				for i < n && runes[i] >= '0' && runes[i] <= '9' {
					i++
				}
			}
			if i < n && (runes[i] == 'e' || runes[i] == 'E') {
				i++
				if i < n && (runes[i] == '+' || runes[i] == '-') {
					i++
				}
				for i < n && runes[i] >= '0' && runes[i] <= '9' {
					i++
				}
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synNumber})
		case matchWordAt(runes, i, "true"):
			dst = append(dst, ui.TextRange{Start: i, End: i + 4, Color: pal.synConst, Weight: 600})
			i += 4
		case matchWordAt(runes, i, "false"):
			dst = append(dst, ui.TextRange{Start: i, End: i + 5, Color: pal.synConst, Weight: 600})
			i += 5
		case matchWordAt(runes, i, "null"):
			dst = append(dst, ui.TextRange{Start: i, End: i + 4, Color: pal.synKeyword, Weight: 600})
			i += 4
		default:
			i++
		}
	}
	return dst
}

func appendHTMLRanges(dst []ui.TextRange, pal *notepadPalette, src string) []ui.TextRange {
	runes := []rune(src)
	n := len(runes)
	i := 0
	for i < n {
		if runes[i] != '<' {
			i++
			continue
		}
		// Comment <!-- ... -->
		if i+3 < n && runes[i+1] == '!' && runes[i+2] == '-' && runes[i+3] == '-' {
			start := i
			i += 4
			for i+2 < n && !(runes[i] == '-' && runes[i+1] == '-' && runes[i+2] == '>') {
				i++
			}
			if i+2 < n {
				i += 3
			} else {
				i = n
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synComment})
			continue
		}

		// Opening '<' or '</' or '<!'
		tagStart := i
		i++
		if i < n && (runes[i] == '/' || runes[i] == '!' || runes[i] == '?') {
			i++
		}
		for i < n && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i]) || runes[i] == '-' || runes[i] == ':' || runes[i] == '_') {
			i++
		}
		dst = append(dst, ui.TextRange{Start: tagStart, End: i, Color: pal.synTag, Weight: 600})

		// Attributes until '>'
		for i < n && runes[i] != '>' {
			r := runes[i]
			if unicode.IsSpace(r) {
				i++
				continue
			}
			if r == '/' {
				dst = append(dst, ui.TextRange{Start: i, End: i + 1, Color: pal.synTag, Weight: 600})
				i++
				continue
			}
			if r == '"' || r == '\'' {
				quote := r
				qStart := i
				i++
				for i < n && runes[i] != quote {
					i++
				}
				if i < n {
					i++
				}
				dst = append(dst, ui.TextRange{Start: qStart, End: i, Color: pal.synString})
				continue
			}
			if r == '=' {
				dst = append(dst, ui.TextRange{Start: i, End: i + 1, Color: pal.synPunct})
				i++
				continue
			}
			aStart := i
			for i < n && !unicode.IsSpace(runes[i]) && runes[i] != '=' && runes[i] != '>' && runes[i] != '/' && runes[i] != '"' && runes[i] != '\'' {
				i++
			}
			dst = append(dst, ui.TextRange{Start: aStart, End: i, Color: pal.synKey})
		}
		if i < n && runes[i] == '>' {
			dst = append(dst, ui.TextRange{Start: i, End: i + 1, Color: pal.synTag, Weight: 600})
			i++
		}
	}
	return dst
}

func appendMarkdownRanges(dst []ui.TextRange, pal *notepadPalette, src string) []ui.TextRange {
	runes := []rune(src)
	n := len(runes)
	inFence := false
	lineStart := 0
	for lineStart <= n {
		lineEnd := lineStart
		for lineEnd < n && runes[lineEnd] != '\n' {
			lineEnd++
		}
		line := runes[lineStart:lineEnd]
		trimmedStart := 0
		for trimmedStart < len(line) && (line[trimmedStart] == ' ' || line[trimmedStart] == '\t') {
			trimmedStart++
		}
		trimmed := line[trimmedStart:]

		if len(trimmed) >= 3 && trimmed[0] == '`' && trimmed[1] == '`' && trimmed[2] == '`' {
			dst = append(dst, ui.TextRange{Start: lineStart, End: lineEnd, Color: pal.synComment, Weight: 600})
			inFence = !inFence
		} else if inFence {
			dst = append(dst, ui.TextRange{Start: lineStart, End: lineEnd, Color: pal.synString})
		} else if len(trimmed) > 0 && trimmed[0] == '#' {
			dst = append(dst, ui.TextRange{Start: lineStart, End: lineEnd, Color: pal.synKey, Weight: 700})
		} else if len(trimmed) > 0 && trimmed[0] == '>' {
			dst = append(dst, ui.TextRange{Start: lineStart, End: lineEnd, Color: pal.synTag})
		} else {
			i := lineStart
			for i < lineEnd {
				if runes[i] == '`' {
					end := i + 1
					for end < lineEnd && runes[end] != '`' {
						end++
					}
					if end < lineEnd {
						dst = append(dst, ui.TextRange{Start: i, End: end + 1, Color: pal.synNumber})
						i = end + 1
						continue
					}
				}
				if i+1 < lineEnd && runes[i] == '*' && runes[i+1] == '*' {
					end := i + 2
					for end+1 < lineEnd && !(runes[end] == '*' && runes[end+1] == '*') {
						end++
					}
					if end+1 < lineEnd {
						dst = append(dst, ui.TextRange{Start: i, End: end + 2, Color: pal.synAccent, Weight: 700})
						i = end + 2
						continue
					}
				}
				i++
			}
		}

		if lineEnd >= n {
			break
		}
		lineStart = lineEnd + 1
	}
	return dst
}

func appendSQLRanges(dst []ui.TextRange, pal *notepadPalette, src string) []ui.TextRange {
	runes := []rune(src)
	n := len(runes)
	i := 0
	for i < n {
		r := runes[i]
		if r == '-' && i+1 < n && runes[i+1] == '-' {
			start := i
			i += 2
			for i < n && runes[i] != '\n' {
				i++
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synComment})
			continue
		}
		if r == '/' && i+1 < n && runes[i+1] == '*' {
			start := i
			i += 2
			for i+1 < n && !(runes[i] == '*' && runes[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synComment})
			continue
		}
		if r == '\'' {
			start := i
			i++
			for i < n {
				if runes[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if runes[i] == '\'' {
					i++
					if i < n && runes[i] == '\'' {
						i++
						continue
					}
					break
				}
				i++
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synString})
			continue
		}
		if r == '`' || r == '"' {
			quote := r
			start := i
			i++
			for i < n {
				if runes[i] == quote {
					i++
					if i < n && runes[i] == quote {
						i++
						continue
					}
					break
				}
				i++
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synAccent})
			continue
		}
		if r >= '0' && r <= '9' {
			start := i
			i++
			for i < n && ((runes[i] >= '0' && runes[i] <= '9') || runes[i] == '.') {
				i++
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synNumber})
			continue
		}
		if unicode.IsLetter(r) || r == '_' {
			start := i
			i++
			for i < n && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i]) || runes[i] == '_' || runes[i] == '$') {
				i++
			}
			if notepad.IsSQLKeyword(string(runes[start:i])) {
				dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synKeyword, Weight: 600})
			}
			continue
		}
		i++
	}
	return dst
}

func appendLanguageRanges(dst []ui.TextRange, pal *notepadPalette, lang notepad.Language, src string) []ui.TextRange {
	switch lang {
	case notepad.LangJSON:
		return appendJSONRanges(dst, pal, src)
	case notepad.LangHTML, notepad.LangXML:
		return appendHTMLRanges(dst, pal, src)
	case notepad.LangMarkdown:
		return appendMarkdownRanges(dst, pal, src)
	case notepad.LangSQL:
		return appendSQLRanges(dst, pal, src)
	case notepad.LangPython:
		return appendCodeRanges(dst, pal, src, pyKeywords, true, false, true)
	case notepad.LangGo:
		return appendCodeRanges(dst, pal, src, goKeywords, false, true, false)
	case notepad.LangJS:
		return appendCodeRanges(dst, pal, src, jsKeywords, false, true, false)
	case notepad.LangShell:
		return appendShellRanges(dst, pal, src)
	case notepad.LangYAML:
		return appendYAMLRanges(dst, pal, src)
	case notepad.LangINI:
		return appendINIRanges(dst, pal, src)
	default:
		return dst
	}
}

var pyKeywords = map[string]bool{
	"False": true, "None": true, "True": true, "and": true, "as": true, "assert": true,
	"async": true, "await": true, "break": true, "class": true, "continue": true, "def": true,
	"del": true, "elif": true, "else": true, "except": true, "finally": true, "for": true,
	"from": true, "global": true, "if": true, "import": true, "in": true, "is": true,
	"lambda": true, "nonlocal": true, "not": true, "or": true, "pass": true, "raise": true,
	"return": true, "try": true, "while": true, "with": true, "yield": true, "self": true,
	"match": true, "case": true,
}

var goKeywords = map[string]bool{
	"break": true, "case": true, "chan": true, "const": true, "continue": true, "default": true,
	"defer": true, "else": true, "fallthrough": true, "for": true, "func": true, "go": true,
	"goto": true, "if": true, "import": true, "interface": true, "map": true, "package": true,
	"range": true, "return": true, "select": true, "struct": true, "switch": true, "type": true,
	"var": true, "nil": true, "true": true, "false": true, "iota": true, "err": true,
	"string": true, "int": true, "int64": true, "int32": true, "uint": true, "byte": true,
	"rune": true, "bool": true, "float64": true, "float32": true, "error": true, "any": true,
}

var jsKeywords = map[string]bool{
	"async": true, "await": true, "break": true, "case": true, "catch": true, "class": true,
	"const": true, "continue": true, "debugger": true, "default": true, "delete": true, "do": true,
	"else": true, "enum": true, "export": true, "extends": true, "false": true, "finally": true,
	"for": true, "from": true, "function": true, "if": true, "implements": true, "import": true,
	"in": true, "instanceof": true, "interface": true, "let": true, "new": true, "null": true,
	"of": true, "private": true, "protected": true, "public": true, "readonly": true, "return": true,
	"static": true, "super": true, "switch": true, "this": true, "throw": true, "true": true,
	"try": true, "type": true, "typeof": true, "undefined": true, "var": true, "void": true,
	"while": true, "yield": true,
}

var shKeywords = map[string]bool{
	"if": true, "then": true, "else": true, "elif": true, "fi": true, "for": true, "in": true,
	"do": true, "done": true, "while": true, "until": true, "case": true, "esac": true,
	"function": true, "return": true, "exit": true, "local": true, "export": true, "set": true,
	"unset": true, "echo": true, "printf": true, "cd": true, "true": true, "false": true,
}

func appendCodeRanges(dst []ui.TextRange, pal *notepadPalette, src string, keywords map[string]bool, hashComments, slashComments, decorators bool) []ui.TextRange {
	runes := []rune(src)
	n := len(runes)
	i := 0
	for i < n {
		r := runes[i]
		if hashComments && r == '#' {
			start := i
			for i < n && runes[i] != '\n' {
				i++
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synComment})
			continue
		}
		if slashComments && r == '/' && i+1 < n {
			if runes[i+1] == '/' {
				start := i
				for i < n && runes[i] != '\n' {
					i++
				}
				dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synComment})
				continue
			}
			if runes[i+1] == '*' {
				start := i
				i += 2
				for i+1 < n && !(runes[i] == '*' && runes[i+1] == '/') {
					i++
				}
				if i+1 < n {
					i += 2
				} else {
					i = n
				}
				dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synComment})
				continue
			}
		}
		if decorators && r == '@' {
			start := i
			i++
			for i < n && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i]) || runes[i] == '_' || runes[i] == '.') {
				i++
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synAccent, Weight: 500})
			continue
		}
		if hashComments && (r == '"' || r == '\'') && i+2 < n && runes[i+1] == r && runes[i+2] == r {
			q := r
			start := i
			i += 3
			for i+2 < n && !(runes[i] == q && runes[i+1] == q && runes[i+2] == q) {
				if runes[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				i++
			}
			if i+2 < n {
				i += 3
			} else {
				i = n
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synString})
			continue
		}
		if r == '"' || r == '\'' || r == '`' {
			q := r
			start := i
			i++
			for i < n {
				if q != '`' && runes[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if runes[i] == q {
					i++
					break
				}
				if q != '`' && runes[i] == '\n' {
					break
				}
				i++
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synString})
			continue
		}
		if r >= '0' && r <= '9' {
			start := i
			i++
			for i < n && (unicode.IsDigit(runes[i]) || runes[i] == '.' || runes[i] == '_' || runes[i] == 'x' || runes[i] == 'X' || (runes[i] >= 'a' && runes[i] <= 'f') || (runes[i] >= 'A' && runes[i] <= 'F')) {
				i++
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synNumber})
			continue
		}
		if unicode.IsLetter(r) || r == '_' {
			start := i
			i++
			for i < n && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i]) || runes[i] == '_') {
				i++
			}
			if keywords[string(runes[start:i])] {
				dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synKeyword, Weight: 600})
			}
			continue
		}
		i++
	}
	return dst
}

func appendShellRanges(dst []ui.TextRange, pal *notepadPalette, src string) []ui.TextRange {
	runes := []rune(src)
	n := len(runes)
	i := 0
	for i < n {
		r := runes[i]
		if r == '#' {
			start := i
			for i < n && runes[i] != '\n' {
				i++
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synComment})
			continue
		}
		if r == '"' || r == '\'' {
			q := r
			start := i
			i++
			for i < n {
				if q == '"' && runes[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if runes[i] == q {
					i++
					break
				}
				if runes[i] == '\n' {
					break
				}
				i++
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synString})
			continue
		}
		if r == '$' {
			start := i
			i++
			if i < n && runes[i] == '{' {
				for i < n && runes[i] != '}' && runes[i] != '\n' {
					i++
				}
				if i < n && runes[i] == '}' {
					i++
				}
			} else {
				for i < n && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i]) || runes[i] == '_') {
					i++
				}
			}
			dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synAccent})
			continue
		}
		if unicode.IsLetter(r) || r == '_' {
			start := i
			i++
			for i < n && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i]) || runes[i] == '_') {
				i++
			}
			if shKeywords[string(runes[start:i])] {
				dst = append(dst, ui.TextRange{Start: start, End: i, Color: pal.synKeyword, Weight: 600})
			}
			continue
		}
		i++
	}
	return dst
}

func appendYAMLRanges(dst []ui.TextRange, pal *notepadPalette, src string) []ui.TextRange {
	runes := []rune(src)
	n := len(runes)
	lineStart := 0
	for lineStart < n {
		lineEnd := lineStart
		for lineEnd < n && runes[lineEnd] != '\n' {
			lineEnd++
		}
		i := lineStart
		for i < lineEnd && (runes[i] == ' ' || runes[i] == '\t') {
			i++
		}
		if i < lineEnd {
			if runes[i] == '#' {
				dst = append(dst, ui.TextRange{Start: i, End: lineEnd, Color: pal.synComment})
			} else {
				if runes[i] == '-' && i+1 < lineEnd && runes[i+1] == ' ' {
					dst = append(dst, ui.TextRange{Start: i, End: i + 1, Color: pal.synPunct, Weight: 600})
					i += 2
				}
				colon := -1
				for j := i; j < lineEnd; j++ {
					if runes[j] == ':' && (j+1 == lineEnd || runes[j+1] == ' ') {
						colon = j
						break
					}
					if runes[j] == '"' || runes[j] == '\'' || runes[j] == '#' {
						break
					}
				}
				if colon > i {
					dst = append(dst, ui.TextRange{Start: i, End: colon, Color: pal.synTag, Weight: 500})
					valStart := colon + 1
					for valStart < lineEnd && runes[valStart] == ' ' {
						valStart++
					}
					if valStart < lineEnd {
						if runes[valStart] == '#' {
							dst = append(dst, ui.TextRange{Start: valStart, End: lineEnd, Color: pal.synComment})
						} else if runes[valStart] == '"' || runes[valStart] == '\'' {
							dst = append(dst, ui.TextRange{Start: valStart, End: lineEnd, Color: pal.synString})
						} else {
							val := strings.TrimSpace(string(runes[valStart:lineEnd]))
							if val == "true" || val == "false" || val == "null" || val == "~" {
								dst = append(dst, ui.TextRange{Start: valStart, End: lineEnd, Color: pal.synConst, Weight: 600})
							} else if len(val) > 0 && ((val[0] >= '0' && val[0] <= '9') || val[0] == '-') {
								dst = append(dst, ui.TextRange{Start: valStart, End: lineEnd, Color: pal.synNumber})
							}
						}
					}
				}
			}
		}
		lineStart = lineEnd + 1
	}
	return dst
}

func appendINIRanges(dst []ui.TextRange, pal *notepadPalette, src string) []ui.TextRange {
	runes := []rune(src)
	n := len(runes)
	lineStart := 0
	for lineStart < n {
		lineEnd := lineStart
		for lineEnd < n && runes[lineEnd] != '\n' {
			lineEnd++
		}
		i := lineStart
		for i < lineEnd && (runes[i] == ' ' || runes[i] == '\t') {
			i++
		}
		if i < lineEnd {
			switch runes[i] {
			case '#', ';':
				dst = append(dst, ui.TextRange{Start: i, End: lineEnd, Color: pal.synComment})
			case '[':
				dst = append(dst, ui.TextRange{Start: i, End: lineEnd, Color: pal.synAccent, Weight: 600})
			default:
				eq := -1
				for j := i; j < lineEnd; j++ {
					if runes[j] == '=' {
						eq = j
						break
					}
				}
				if eq > i {
					dst = append(dst, ui.TextRange{Start: i, End: eq, Color: pal.synKey, Weight: 500})
					if eq+1 < lineEnd {
						dst = append(dst, ui.TextRange{Start: eq + 1, End: lineEnd, Color: pal.synString})
					}
				}
			}
		}
		lineStart = lineEnd + 1
	}
	return dst
}

func matchWordAt(runes []rune, idx int, word string) bool {
	w := []rune(word)
	if idx+len(w) > len(runes) {
		return false
	}
	for k, r := range w {
		if runes[idx+k] != r {
			return false
		}
	}
	if idx+len(w) < len(runes) {
		next := runes[idx+len(w)]
		if unicode.IsLetter(next) || unicode.IsDigit(next) || next == '_' {
			return false
		}
	}
	return true
}
