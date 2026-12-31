package workdocs

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	pdfPageRe         = regexp.MustCompile(`/Type\s*/Page\b`)
	pdfObjRe          = regexp.MustCompile(`(?s)(\d+)\s+\d+\s+obj\b(.*?)\bendobj`)
	pdfStreamRe       = regexp.MustCompile(`(?s)stream\r?\n(.*?)\r?\n?endstream`)
	pdfToUnicodeRefRe = regexp.MustCompile(`/ToUnicode\s+(\d+)\s+\d+\s+R`)
	pdfFontResRe      = regexp.MustCompile(`/([A-Za-z0-9_+.\-]+)\s+(\d+)\s+\d+\s+R`)
	pdfBFCharBlockRe  = regexp.MustCompile(`(?s)beginbfchar(.*?)endbfchar`)
	pdfBFRangeBlockRe = regexp.MustCompile(`(?s)beginbfrange(.*?)endbfrange`)
	pdfHexTokenRe     = regexp.MustCompile(`<([0-9A-Fa-f]+)>`)
	pdfBFRangeLineRe  = regexp.MustCompile(`(?s)<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>\s*(?:\[(.*?)\]|<([0-9A-Fa-f]+)>)`)
)

type pdfCMap struct {
	oneByte map[byte]string
	twoByte map[uint16]string
}

func newPDFCMap() *pdfCMap {
	return &pdfCMap{
		oneByte: make(map[byte]string),
		twoByte: make(map[uint16]string),
	}
}

func (m *pdfCMap) empty() bool {
	return m == nil || (len(m.oneByte) == 0 && len(m.twoByte) == 0)
}

func (m *pdfCMap) mergeFrom(other *pdfCMap) {
	if other == nil {
		return
	}
	for k, v := range other.oneByte {
		if _, exists := m.oneByte[k]; !exists {
			m.oneByte[k] = v
		}
	}
	for k, v := range other.twoByte {
		if _, exists := m.twoByte[k]; !exists {
			m.twoByte[k] = v
		}
	}
}

func decodePDFHexUTF16BE(hexStr string) string {
	if len(hexStr)%2 != 0 {
		hexStr = "0" + hexStr
	}
	raw := make([]byte, len(hexStr)/2)
	for i := 0; i < len(raw); i++ {
		v, err := strconv.ParseUint(hexStr[i*2:i*2+2], 16, 8)
		if err != nil {
			return ""
		}
		raw[i] = byte(v)
	}
	if len(raw) == 0 {
		return ""
	}
	if len(raw) == 1 {
		return string(rune(raw[0]))
	}
	u16 := make([]uint16, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		u16 = append(u16, binary.BigEndian.Uint16(raw[i:i+2]))
	}
	return string(utf16.Decode(u16))
}

func parsePDFToUnicodeCMap(data []byte) *pdfCMap {
	s := string(data)
	if !strings.Contains(s, "beginbfchar") && !strings.Contains(s, "beginbfrange") {
		return nil
	}
	cm := newPDFCMap()

	for _, blk := range pdfBFCharBlockRe.FindAllStringSubmatch(s, -1) {
		toks := pdfHexTokenRe.FindAllStringSubmatch(blk[1], -1)
		for i := 0; i+1 < len(toks); i += 2 {
			srcHex := toks[i][1]
			dstHex := toks[i+1][1]
			decoded := decodePDFHexUTF16BE(dstHex)
			if decoded == "" {
				continue
			}
			v, err := strconv.ParseUint(srcHex, 16, 32)
			if err != nil {
				continue
			}
			if len(srcHex) <= 2 {
				cm.oneByte[byte(v)] = decoded
			} else if len(srcHex) <= 4 {
				cm.twoByte[uint16(v)] = decoded
			}
		}
	}

	for _, blk := range pdfBFRangeBlockRe.FindAllStringSubmatch(s, -1) {
		for _, m := range pdfBFRangeLineRe.FindAllStringSubmatch(blk[1], -1) {
			loHex, hiHex, arrStr, baseHex := m[1], m[2], m[3], m[4]
			lo, err1 := strconv.ParseUint(loHex, 16, 32)
			hi, err2 := strconv.ParseUint(hiHex, 16, 32)
			if err1 != nil || err2 != nil || hi < lo || hi-lo > 4096 {
				continue
			}
			isOneByte := len(loHex) <= 2 && len(hiHex) <= 2
			if arrStr != "" {
				items := pdfHexTokenRe.FindAllStringSubmatch(arrStr, -1)
				for idx, it := range items {
					code := lo + uint64(idx)
					if code > hi {
						break
					}
					decoded := decodePDFHexUTF16BE(it[1])
					if decoded == "" {
						continue
					}
					if isOneByte {
						cm.oneByte[byte(code)] = decoded
					} else {
						cm.twoByte[uint16(code)] = decoded
					}
				}
				continue
			}
			if baseHex != "" && len(baseHex) <= 8 {
				baseVal, err := strconv.ParseUint(baseHex, 16, 32)
				if err != nil {
					continue
				}
				for code := lo; code <= hi; code++ {
					r := rune(baseVal + (code - lo))
					if !utf8.ValidRune(r) {
						continue
					}
					if isOneByte {
						cm.oneByte[byte(code)] = string(r)
					} else {
						cm.twoByte[uint16(code)] = string(r)
					}
				}
			}
		}
	}

	if cm.empty() {
		return nil
	}
	return cm
}

func (m *pdfCMap) decodeBytes(raw []byte) (string, bool) {
	if m.empty() || len(raw) == 0 {
		return "", false
	}
	// Prefer 2-byte CID mapping when twoByte table is populated and byte length is even.
	if len(m.twoByte) > 0 && len(raw)%2 == 0 {
		var out strings.Builder
		hits := 0
		total := len(raw) / 2
		for i := 0; i+1 < len(raw); i += 2 {
			code := binary.BigEndian.Uint16(raw[i : i+2])
			if s, ok := m.twoByte[code]; ok {
				out.WriteString(s)
				hits++
			}
		}
		if hits > 0 && hits*2 >= total {
			return out.String(), true
		}
	}
	if len(m.oneByte) > 0 {
		var out strings.Builder
		hits := 0
		for _, b := range raw {
			if s, ok := m.oneByte[b]; ok {
				out.WriteString(s)
				hits++
			} else if b == ' ' || b == '\t' {
				out.WriteByte(b)
			}
		}
		if hits > 0 && hits*2 >= len(raw) {
			return out.String(), true
		}
	}
	return "", false
}

func inflatePDFStreamMaybe(stream []byte) []byte {
	// Trim leading whitespace if any before zlib header
	trimmed := bytes.TrimLeft(stream, "\r\n")
	if zr, err := zlib.NewReader(bytes.NewReader(trimmed)); err == nil {
		inflated, rErr := io.ReadAll(io.LimitReader(zr, 4<<20))
		_ = zr.Close()
		if rErr == nil && len(inflated) > 0 {
			return inflated
		}
	}
	return stream
}

func extractPDF(path string) ExtractedDoc {
	f, err := os.Open(path)
	if err != nil {
		return ExtractedDoc{}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 24<<20))
	if err != nil || len(raw) == 0 {
		return ExtractedDoc{}
	}
	pages := len(pdfPageRe.FindAll(raw, -1))
	if pages == 0 {
		pages = 1
	}

	// Pass 1: Discover ToUnicode CMap streams by object ID and map Font objects -> CMap.
	cmapsByObj := make(map[int]*pdfCMap)
	fontObjToCMapObj := make(map[int]int)
	fontNameToFontObj := make(map[string]int)
	mergedCMap := newPDFCMap()

	type contentStreamEntry struct {
		data []byte
	}
	var contentStreams []contentStreamEntry

	for _, om := range pdfObjRe.FindAllSubmatch(raw, -1) {
		objNum, _ := strconv.Atoi(string(om[1]))
		body := om[2]

		if bytes.Contains(body, []byte("/ToUnicode")) {
			if ref := pdfToUnicodeRefRe.FindSubmatch(body); len(ref) == 2 {
				if cmObj, err := strconv.Atoi(string(ref[1])); err == nil {
					fontObjToCMapObj[objNum] = cmObj
				}
			}
		}
		if bytes.Contains(body, []byte("/Font")) {
			for _, fm := range pdfFontResRe.FindAllSubmatch(body, -1) {
				if fObj, err := strconv.Atoi(string(fm[2])); err == nil {
					name := string(fm[1])
					if _, exists := fontNameToFontObj[name]; !exists {
						fontNameToFontObj[name] = fObj
					}
				}
			}
		}

		if sm := pdfStreamRe.FindSubmatch(body); len(sm) == 2 {
			dec := inflatePDFStreamMaybe(sm[1])
			if bytes.Contains(dec, []byte("beginbfchar")) || bytes.Contains(dec, []byte("beginbfrange")) {
				if cm := parsePDFToUnicodeCMap(dec); cm != nil {
					cmapsByObj[objNum] = cm
					mergedCMap.mergeFrom(cm)
				}
				continue
			}
			if bytes.Contains(dec, []byte("Tj")) || bytes.Contains(dec, []byte("TJ")) {
				contentStreams = append(contentStreams, contentStreamEntry{data: dec})
			}
		}
	}

	// Fallback if PDF objects used compressed object streams without top-level `obj ... endobj`
	if len(contentStreams) == 0 {
		for _, sm := range pdfStreamRe.FindAllSubmatch(raw, -1) {
			dec := inflatePDFStreamMaybe(sm[1])
			if bytes.Contains(dec, []byte("beginbfchar")) || bytes.Contains(dec, []byte("beginbfrange")) {
				if cm := parsePDFToUnicodeCMap(dec); cm != nil {
					mergedCMap.mergeFrom(cm)
				}
				continue
			}
			if bytes.Contains(dec, []byte("Tj")) || bytes.Contains(dec, []byte("TJ")) {
				contentStreams = append(contentStreams, contentStreamEntry{data: dec})
			}
		}
	}

	fontCMaps := make(map[string]*pdfCMap)
	for name, fObj := range fontNameToFontObj {
		if cmObj, ok := fontObjToCMapObj[fObj]; ok {
			if cm := cmapsByObj[cmObj]; cm != nil {
				fontCMaps[name] = cm
			}
		}
	}

	var parts []string
	for _, cs := range contentStreams {
		txt := extractPDFStreamText(cs.data, fontCMaps, mergedCMap)
		if txt != "" {
			parts = append(parts, txt)
		}
	}

	text := strings.TrimSpace(strings.Join(parts, "\n"))
	excerpt := ""
	if text == "" {
		excerpt = fmt.Sprintf("共 %d 页 PDF（自定义字体编码或扫描件，可在预览窗口直接阅读）。", pages)
	}
	return ExtractedDoc{
		Text:      text,
		Excerpt:   excerpt,
		PageCount: pages,
	}
}

func extractPDFStreamText(stream []byte, fontCMaps map[string]*pdfCMap, fallbackCMap *pdfCMap) string {
	var lines []string
	var curLine strings.Builder
	var activeCMap *pdfCMap
	var lastName string

	flushLine := func() {
		line := cleanPDFString(curLine.String())
		curLine.Reset()
		if line != "" && !looksLikeGarbledPDFLine(line) {
			lines = append(lines, line)
		}
	}

	decodeOperand := func(raw []byte, isHex bool) string {
		if len(raw) == 0 {
			return ""
		}
		if activeCMap != nil {
			if dec, ok := activeCMap.decodeBytes(raw); ok {
				return dec
			}
		}
		if isHex && fallbackCMap != nil {
			if dec, ok := fallbackCMap.decodeBytes(raw); ok {
				return dec
			}
		}
		if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
			return decodeUTF16(raw[2:], binary.BigEndian)
		}
		if !isHex && fallbackCMap != nil && containsControlOrNonASCII(raw) {
			if dec, ok := fallbackCMap.decodeBytes(raw); ok {
				return dec
			}
		}
		if utf8.Valid(raw) {
			return string(raw)
		}
		if len(raw)%2 == 0 {
			return decodeUTF16(raw, binary.BigEndian)
		}
		return ""
	}

	// Lightweight PDF content-stream tokenizer handling `/Font Tf`, `(...) Tj`, `<hex> Tj`, `[...] TJ`, `Td`/`TD`/`T*`/`ET`.
	type operand struct {
		raw   []byte
		isHex bool
		isArr bool
		arr   []operand
	}
	var ops []operand

	n := len(stream)
	for i := 0; i < n; {
		b := stream[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == 0 || b == '\f' {
			i++
			continue
		}
		if b == '%' {
			for i < n && stream[i] != '\n' && stream[i] != '\r' {
				i++
			}
			continue
		}
		if b == '/' {
			i++
			start := i
			for i < n && !isPDFDelimiter(stream[i]) {
				i++
			}
			lastName = string(stream[start:i])
			continue
		}
		if b == '(' {
			rawStr, nextI := readPDFParenBytes(stream, i)
			i = nextI
			ops = append(ops, operand{raw: rawStr})
			continue
		}
		if b == '<' {
			if i+1 < n && stream[i+1] == '<' {
				// Dictionary `<< ... >>`, skip delimiter
				i += 2
				continue
			}
			rawHex, nextI := readPDFHexBytes(stream, i)
			i = nextI
			ops = append(ops, operand{raw: rawHex, isHex: true})
			continue
		}
		if b == '[' {
			i++
			var arr []operand
			for i < n && stream[i] != ']' {
				c := stream[i]
				switch {
				case c == '(':
					rawStr, nextI := readPDFParenBytes(stream, i)
					i = nextI
					arr = append(arr, operand{raw: rawStr})
				case c == '<' && (i+1 >= n || stream[i+1] != '<'):
					rawHex, nextI := readPDFHexBytes(stream, i)
					i = nextI
					arr = append(arr, operand{raw: rawHex, isHex: true})
				default:
					i++
				}
			}
			if i < n && stream[i] == ']' {
				i++
			}
			ops = append(ops, operand{isArr: true, arr: arr})
			continue
		}
		if isPDFDelimiter(b) {
			i++
			continue
		}

		start := i
		for i < n && !isPDFDelimiter(stream[i]) {
			i++
		}
		word := string(stream[start:i])
		switch word {
		case "Tf":
			if lastName != "" {
				activeCMap = fontCMaps[lastName]
			}
			ops = ops[:0]
		case "Tj", "'", `"`:
			if len(ops) > 0 {
				last := ops[len(ops)-1]
				if !last.isArr {
					if word != "Tj" {
						flushLine()
					}
					curLine.WriteString(decodeOperand(last.raw, last.isHex))
				}
			}
			ops = ops[:0]
		case "TJ":
			if len(ops) > 0 {
				last := ops[len(ops)-1]
				if last.isArr {
					for _, item := range last.arr {
						curLine.WriteString(decodeOperand(item.raw, item.isHex))
					}
				}
			}
			ops = ops[:0]
		case "T*", "TD", "Td", "Tm", "ET":
			flushLine()
			ops = ops[:0]
		case "BT":
			ops = ops[:0]
		default:
			// Numeric operand or non-text operator; keep operand list bounded
			if len(ops) > 8 {
				ops = ops[:0]
			}
		}
	}
	flushLine()
	return strings.Join(lines, "\n")
}

func isPDFDelimiter(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '\f', 0, '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func readPDFParenBytes(s []byte, start int) ([]byte, int) {
	i := start + 1
	depth := 1
	var out []byte
	for i < len(s) && depth > 0 {
		b := s[i]
		if b == '\\' && i+1 < len(s) {
			i++
			esc := s[i]
			switch esc {
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case '(', ')', '\\':
				out = append(out, esc)
			case '\r':
				if i+1 < len(s) && s[i+1] == '\n' {
					i++
				}
			case '\n':
				// line continuation
			default:
				if esc >= '0' && esc <= '7' {
					val := int(esc - '0')
					for k := 0; k < 2 && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '7'; k++ {
						i++
						val = val*8 + int(s[i]-'0')
					}
					out = append(out, byte(val&0xFF))
				} else {
					out = append(out, esc)
				}
			}
			i++
			continue
		}
		if b == '(' {
			depth++
			out = append(out, b)
			i++
			continue
		}
		if b == ')' {
			depth--
			if depth > 0 {
				out = append(out, b)
			}
			i++
			continue
		}
		out = append(out, b)
		i++
	}
	return out, i
}

func readPDFHexBytes(s []byte, start int) ([]byte, int) {
	i := start + 1
	var hexBuf []byte
	for i < len(s) && s[i] != '>' {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			hexBuf = append(hexBuf, c)
		}
		i++
	}
	if i < len(s) && s[i] == '>' {
		i++
	}
	if len(hexBuf)%2 == 1 {
		hexBuf = append(hexBuf, '0')
	}
	out := make([]byte, len(hexBuf)/2)
	for k := 0; k < len(out); k++ {
		v, err := strconv.ParseUint(string(hexBuf[k*2:k*2+2]), 16, 8)
		if err == nil {
			out[k] = byte(v)
		}
	}
	return out, i
}

func containsControlOrNonASCII(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c >= 0x7F {
			return true
		}
	}
	return false
}

// looksLikeGarbledPDFLine filters out custom-CID raw glyph mojibake such as `- L$ \ ! # ) *`
// when a PDF lacks a ToUnicode CMap, preventing garbled excerpts in WorkDocs & MCP.
func looksLikeGarbledPDFLine(s string) bool {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) == 0 {
		return true
	}
	hanCount := 0
	alphaNumCount := 0
	symCount := 0
	spaceCount := 0
	for _, r := range runes {
		switch {
		case unicode.Is(unicode.Han, r):
			hanCount++
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'):
			alphaNumCount++
		case unicode.IsSpace(r):
			spaceCount++
		case r >= 0x21 && r <= 0x7E:
			symCount++
		}
	}
	if hanCount > 0 {
		return false
	}
	nonSpace := len(runes) - spaceCount
	if nonSpace == 0 {
		return true
	}
	// If symbols dominate (>45% of non-space chars) and there's no multi-char word/number/IP, it's raw CID garbage.
	if symCount*100/nonSpace >= 45 && nonSpace >= 4 {
		hasWord := false
		run := 0
		for _, r := range runes {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
				run++
				if run >= 4 {
					hasWord = true
					break
				}
			} else {
				run = 0
			}
		}
		if !hasWord {
			return true
		}
	}
	// Also reject long runs of single-letter space-separated ASCII fragments like `L $ \ a b c !`
	if nonSpace >= 8 && alphaNumCount > 0 {
		fields := strings.Fields(s)
		if len(fields) >= 4 {
			tiny := 0
			for _, f := range fields {
				if len([]rune(f)) <= 2 {
					tiny++
				}
			}
			if tiny*100/len(fields) >= 80 && symCount >= 2 {
				return true
			}
		}
	}
	return false
}
