package notepad

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	xunicode "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

type Encoding string

const (
	EncodingUTF8    Encoding = "UTF-8"
	EncodingUTF8BOM Encoding = "UTF-8-BOM"
	EncodingGBK     Encoding = "GBK"
	EncodingUTF16LE Encoding = "UTF-16 LE"
	EncodingUTF16BE Encoding = "UTF-16 BE"
)

var AllEncodings = []Encoding{
	EncodingUTF8,
	EncodingUTF8BOM,
	EncodingGBK,
	EncodingUTF16LE,
	EncodingUTF16BE,
}

type EOL string

const (
	EOLCRLF EOL = "CRLF"
	EOLLF   EOL = "LF"
)

func (e EOL) Label() string {
	if e == EOLLF {
		return "Unix (LF)"
	}
	return "Windows (CR LF)"
}

type Language string

const (
	LangText     Language = "text"
	LangJSON     Language = "json"
	LangSQL      Language = "sql"
	LangMarkdown Language = "markdown"
	LangHTML     Language = "html"
	LangXML      Language = "xml"
	LangYAML     Language = "yaml"
	LangPython   Language = "python"
	LangGo       Language = "go"
	LangJS       Language = "javascript"
	LangShell    Language = "shell"
	LangINI      Language = "ini"
)

var AllLanguages = []Language{
	LangText,
	LangJSON,
	LangSQL,
	LangMarkdown,
	LangHTML,
	LangXML,
	LangYAML,
	LangPython,
	LangGo,
	LangJS,
	LangShell,
	LangINI,
}

func (l Language) Label() string {
	switch l {
	case LangJSON:
		return "JSON"
	case LangSQL:
		return "SQL"
	case LangMarkdown:
		return "Markdown"
	case LangHTML:
		return "HTML"
	case LangXML:
		return "XML"
	case LangYAML:
		return "YAML"
	case LangPython:
		return "Python"
	case LangGo:
		return "Go"
	case LangJS:
		return "JavaScript / TS"
	case LangShell:
		return "Shell / Script"
	case LangINI:
		return "INI / Config"
	default:
		return "Normal text file"
	}
}

func (l Language) ShortLabel() string {
	switch l {
	case LangJSON:
		return "JSON"
	case LangSQL:
		return "SQL"
	case LangMarkdown:
		return "Markdown"
	case LangHTML:
		return "HTML"
	case LangXML:
		return "XML"
	case LangYAML:
		return "YAML"
	case LangPython:
		return "Python"
	case LangGo:
		return "Go"
	case LangJS:
		return "JS / TS"
	case LangShell:
		return "Shell"
	case LangINI:
		return "INI"
	default:
		return "纯文本"
	}
}

type ViewMode string

const (
	ViewEdit    ViewMode = "edit"
	ViewSplit   ViewMode = "split"
	ViewPreview ViewMode = "preview"
	ViewTree    ViewMode = "tree"
)

func NormalizeEncoding(enc Encoding) Encoding {
	switch Encoding(strings.ToUpper(strings.TrimSpace(string(enc)))) {
	case EncodingUTF8BOM:
		return EncodingUTF8BOM
	case EncodingGBK, "GB18030", "GB2312":
		return EncodingGBK
	case EncodingUTF16LE, "UTF-16LE":
		return EncodingUTF16LE
	case EncodingUTF16BE, "UTF-16BE":
		return EncodingUTF16BE
	default:
		return EncodingUTF8
	}
}

func NormalizeEOL(eol EOL) EOL {
	if strings.EqualFold(strings.TrimSpace(string(eol)), string(EOLLF)) {
		return EOLLF
	}
	return EOLCRLF
}

func NormalizeLanguage(lang Language) Language {
	switch Language(strings.ToLower(strings.TrimSpace(string(lang)))) {
	case LangJSON:
		return LangJSON
	case LangSQL:
		return LangSQL
	case LangMarkdown, "md":
		return LangMarkdown
	case LangHTML, "htm":
		return LangHTML
	case LangXML:
		return LangXML
	case LangYAML, "yml":
		return LangYAML
	case LangPython, "py":
		return LangPython
	case LangGo, "golang":
		return LangGo
	case LangJS, "js", "ts", "typescript":
		return LangJS
	case LangShell, "sh", "bash", "ps1", "bat":
		return LangShell
	case LangINI, "conf", "cfg", "toml", "properties":
		return LangINI
	default:
		return LangText
	}
}

func DetectEOL(text string) EOL {
	if strings.Contains(text, "\r\n") {
		return EOLCRLF
	}
	if strings.Contains(text, "\n") {
		return EOLLF
	}
	return EOLCRLF
}

func NormalizeNewlinesToLF(text string) string {
	if !strings.ContainsRune(text, '\r') {
		return text
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n")
}

// DetectAndDecode detects encoding and EOL from raw file bytes and returns normalized LF text.
func DetectAndDecode(raw []byte) (string, Encoding, EOL) {
	if len(raw) == 0 {
		return "", EncodingUTF8, EOLCRLF
	}
	switch {
	case len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF:
		decoded := string(raw[3:])
		return NormalizeNewlinesToLF(decoded), EncodingUTF8BOM, DetectEOL(decoded)
	case len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE:
		decoded, err := DecodeWithEncoding(raw, EncodingUTF16LE)
		if err == nil {
			return NormalizeNewlinesToLF(decoded), EncodingUTF16LE, DetectEOL(decoded)
		}
	case len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF:
		decoded, err := DecodeWithEncoding(raw, EncodingUTF16BE)
		if err == nil {
			return NormalizeNewlinesToLF(decoded), EncodingUTF16BE, DetectEOL(decoded)
		}
	}
	if utf8.Valid(raw) {
		decoded := string(raw)
		return NormalizeNewlinesToLF(decoded), EncodingUTF8, DetectEOL(decoded)
	}
	decoded, err := DecodeWithEncoding(raw, EncodingGBK)
	if err == nil {
		return NormalizeNewlinesToLF(decoded), EncodingGBK, DetectEOL(decoded)
	}
	fallback := string(raw)
	return NormalizeNewlinesToLF(fallback), EncodingUTF8, DetectEOL(fallback)
}

// DecodeWithEncoding decodes raw bytes using a caller-specified encoding (preserving raw EOL for inspection).
func DecodeWithEncoding(raw []byte, enc Encoding) (string, error) {
	enc = NormalizeEncoding(enc)
	switch enc {
	case EncodingUTF8:
		return string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})), nil
	case EncodingUTF8BOM:
		return string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})), nil
	case EncodingGBK:
		out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), raw)
		if err != nil {
			return "", err
		}
		return string(out), nil
	case EncodingUTF16LE:
		dec := xunicode.UTF16(xunicode.LittleEndian, xunicode.UseBOM).NewDecoder()
		out, _, err := transform.Bytes(dec, raw)
		if err != nil {
			return "", err
		}
		return string(out), nil
	case EncodingUTF16BE:
		dec := xunicode.UTF16(xunicode.BigEndian, xunicode.UseBOM).NewDecoder()
		out, _, err := transform.Bytes(dec, raw)
		if err != nil {
			return "", err
		}
		return string(out), nil
	default:
		return string(raw), nil
	}
}

// Encode converts internal LF text into target EOL and byte encoding for writing to disk.
func Encode(text string, enc Encoding, eol EOL) ([]byte, error) {
	enc = NormalizeEncoding(enc)
	eol = NormalizeEOL(eol)
	normalized := NormalizeNewlinesToLF(text)
	if eol == EOLCRLF {
		normalized = strings.ReplaceAll(normalized, "\n", "\r\n")
	}
	switch enc {
	case EncodingUTF8:
		return []byte(normalized), nil
	case EncodingUTF8BOM:
		out := make([]byte, 3+len(normalized))
		out[0], out[1], out[2] = 0xEF, 0xBB, 0xBF
		copy(out[3:], normalized)
		return out, nil
	case EncodingGBK:
		out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewEncoder(), []byte(normalized))
		return out, err
	case EncodingUTF16LE:
		encoder := xunicode.UTF16(xunicode.LittleEndian, xunicode.ExpectBOM).NewEncoder()
		out, _, err := transform.Bytes(encoder, []byte(normalized))
		return out, err
	case EncodingUTF16BE:
		encoder := xunicode.UTF16(xunicode.BigEndian, xunicode.ExpectBOM).NewEncoder()
		out, _, err := transform.Bytes(encoder, []byte(normalized))
		return out, err
	default:
		return []byte(normalized), nil
	}
}

type Stats struct {
	Length    int // byte length with active EOL (matching Notepad++)
	Lines     int // total lines (at least 1)
	Line      int // 1-based current line
	Col       int // 1-based current column (in runes)
	Pos       int // 1-based absolute position (in runes, matching Notepad++ on ASCII/UTF-8)
	Selection int // selected rune count when anchor != caret
}

// ComputeStats calculates Notepad++-style document and caret statistics from rune offsets.
func ComputeStats(text string, eol EOL, anchorRune, caretRune int) Stats {
	eol = NormalizeEOL(eol)
	lines := 1
	newlineCount := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			lines++
			newlineCount++
		}
	}
	length := len(text)
	if eol == EOLCRLF {
		length += newlineCount
	}

	if caretRune < 0 {
		caretRune = 0
	}
	if anchorRune < 0 {
		anchorRune = 0
	}

	line := 1
	col := 1
	pos := 1
	seenRunes := 0
	for _, r := range text {
		if seenRunes >= caretRune {
			break
		}
		seenRunes++
		if r == '\n' {
			line++
			col = 1
			if eol == EOLCRLF {
				pos += 2
			} else {
				pos++
			}
		} else {
			col++
			pos++
		}
	}

	sel := caretRune - anchorRune
	if sel < 0 {
		sel = -sel
	}

	return Stats{
		Length:    length,
		Lines:     lines,
		Line:      line,
		Col:       col,
		Pos:       pos,
		Selection: sel,
	}
}

type URLMatch struct {
	StartRune int
	EndRune   int
	URL       string
}

// FindURLRanges scans text for http:// and https:// URLs and returns their rune ranges.
func FindURLRanges(text string) []URLMatch {
	nextHTTP := strings.Index(text, "http://")
	nextHTTPS := strings.Index(text, "https://")
	if nextHTTP < 0 && nextHTTPS < 0 {
		return nil
	}
	var matches []URLMatch
	searchFrom := 0
	runeOffset := 0
	lastByte := 0
	advanceRunes := func(targetByte int) int {
		if targetByte > lastByte {
			runeOffset += utf8.RuneCountInString(text[lastByte:targetByte])
			lastByte = targetByte
		}
		return runeOffset
	}

	for searchFrom < len(text) {
		if nextHTTP >= 0 && nextHTTP < searchFrom {
			if idx := strings.Index(text[searchFrom:], "http://"); idx >= 0 {
				nextHTTP = searchFrom + idx
			} else {
				nextHTTP = -1
			}
		}
		if nextHTTPS >= 0 && nextHTTPS < searchFrom {
			if idx := strings.Index(text[searchFrom:], "https://"); idx >= 0 {
				nextHTTPS = searchFrom + idx
			} else {
				nextHTTPS = -1
			}
		}

		var startByte int
		switch {
		case nextHTTP < 0 && nextHTTPS < 0:
			return matches
		case nextHTTP < 0:
			startByte = nextHTTPS
		case nextHTTPS < 0:
			startByte = nextHTTP
		case nextHTTP < nextHTTPS:
			startByte = nextHTTP
		default:
			startByte = nextHTTPS
		}

		endByte := scanURLEnd(text, startByte)
		raw := trimTrailingURLPunct(text[startByte:endByte])
		if len(raw) > len("https://") || (strings.HasPrefix(raw, "http://") && len(raw) > len("http://")) {
			actualEndByte := startByte + len(raw)
			startRune := advanceRunes(startByte)
			endRune := advanceRunes(actualEndByte)
			matches = append(matches, URLMatch{
				StartRune: startRune,
				EndRune:   endRune,
				URL:       raw,
			})
			searchFrom = actualEndByte
			continue
		}
		searchFrom = startByte + 4
	}
	return matches
}

// ExtractURLAtRuneOffset returns the URL containing runeOffset (or overlapping [anchor, caret]), if any.
func ExtractURLAtRuneOffset(text string, anchorRune, caretRune int) string {
	if anchorRune > caretRune {
		anchorRune, caretRune = caretRune, anchorRune
	}
	for _, m := range FindURLRanges(text) {
		if caretRune >= m.StartRune && anchorRune <= m.EndRune {
			return m.URL
		}
	}
	return ""
}

func scanURLEnd(s string, start int) int {
	i := start
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) || r == '"' || r == '\'' || r == '<' || r == '>' || r == '`' || r == '{' || r == '}' || r == '\\' || r > 127 && isCJKBoundary(r) {
			break
		}
		i += size
	}
	return i
}

func isCJKBoundary(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		r == '，' || r == '。' || r == '；' || r == '：' ||
		r == '（' || r == '）' || r == '【' || r == '】' ||
		r == '《' || r == '》' || r == '、' || r == '！' || r == '？' ||
		r == '“' || r == '”' || r == '‘' || r == '’'
}

func trimTrailingURLPunct(raw string) string {
	for len(raw) > 0 {
		last := raw[len(raw)-1]
		switch last {
		case '.', ',', ';', ':', '!', '?', '\'', '"':
			raw = raw[:len(raw)-1]
		case ')':
			if strings.Count(raw, ")") > strings.Count(raw, "(") {
				raw = raw[:len(raw)-1]
			} else {
				return raw
			}
		case ']':
			if strings.Count(raw, "]") > strings.Count(raw, "[") {
				raw = raw[:len(raw)-1]
			} else {
				return raw
			}
		default:
			return raw
		}
	}
	return raw
}
