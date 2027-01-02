package workdocs

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

const (
	maxExtractFileBytes = 32 << 20 // 32 MiB cap for content extraction
	maxExtractTextRunes = 200_000  // cap indexed text size per document
	maxExcelRowsPerSheet = 400
	maxExcelColsPerRow   = 24
)

type ExtractedDoc struct {
	Text       string
	Excerpt    string
	Outline    []OutlineItem
	PageCount  int
	SheetNames []string
}

func ClassifyDocKind(name string) (DocKind, string) {
	lower := strings.ToLower(strings.TrimSpace(name))
	// Check compound diagram suffixes before single filepath.Ext
	switch {
	case strings.HasSuffix(lower, ".drawio.xml"):
		return KindDiagram, ".drawio.xml"
	case strings.HasSuffix(lower, ".drawio.svg"):
		return KindDiagram, ".drawio.svg"
	case strings.HasSuffix(lower, ".excalidraw.json"):
		return KindDiagram, ".excalidraw.json"
	case strings.HasSuffix(lower, ".excalidraw.svg"):
		return KindDiagram, ".excalidraw.svg"
	}
	ext := strings.ToLower(filepath.Ext(lower))
	switch ext {
	case ".docx", ".doc", ".rtf", ".odt", ".epub":
		return KindWord, ext
	case ".xlsx", ".xls", ".xlsm", ".xlsb", ".ods":
		return KindExcel, ext
	case ".csv", ".tsv":
		return KindTable, ext
	case ".pptx", ".ppt", ".odp":
		return KindPPT, ext
	case ".pdf":
		return KindPDF, ext
	case ".html", ".htm", ".mht", ".mhtml", ".svg":
		return KindHTML, ext
	case ".md", ".markdown", ".mdx":
		return KindMarkdown, ext
	case ".drawio", ".dio", ".excalidraw", ".mmd", ".mermaid", ".xmind":
		return KindDiagram, ext
	case ".stl", ".obj", ".gltf", ".glb":
		return Kind3D, ext
	case ".txt", ".log", ".json", ".jsonc", ".yaml", ".yml", ".toml", ".xml", ".sql",
		".ini", ".conf", ".cfg", ".env", ".properties", ".css", ".js", ".ts", ".tsx", ".jsx",
		".go", ".py", ".rs", ".java", ".c", ".cpp", ".h", ".hpp", ".sh", ".ps1", ".bat",
		".eml", ".ofd":
		return KindText, ext
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".ico", ".tif", ".tiff", ".avif":
		return KindImage, ext
	case ".mp4", ".webm", ".mov", ".mkv", ".mp3", ".wav", ".m4a", ".ogg", ".flac":
		return KindMedia, ext
	case ".zip", ".7z", ".rar", ".tar", ".gz":
		return KindArchive, ext
	default:
		return KindOther, ext
	}
}

func IsSupportedWorkDoc(name string) bool {
	if strings.HasPrefix(name, "~$") || strings.HasPrefix(name, ".") {
		return false
	}
	kind, _ := ClassifyDocKind(name)
	return kind != KindOther
}

func ExtractDocumentContent(path string, kind DocKind) ExtractedDoc {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return ExtractedDoc{}
	}
	if info.Size() > maxExtractFileBytes && kind != KindText && kind != KindMarkdown && kind != KindMedia && kind != KindArchive && kind != Kind3D {
		return ExtractedDoc{
			Excerpt: fmt.Sprintf("大文件（%s），仅索引元数据，双击使用系统默认程序打开。", FormatBytes(info.Size())),
		}
	}

	var out ExtractedDoc
	lower := strings.ToLower(path)
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case kind == KindHTML:
		out = extractHTMLOrSVG(path, ext == ".svg")
	case kind == KindTable:
		out = extractDelimitedTable(path, ext == ".tsv")
	case kind == KindDiagram:
		switch {
		case ext == ".xmind":
			out = extractXMind(path)
		case ext == ".drawio" || ext == ".dio" || strings.HasSuffix(lower, ".drawio.xml") || strings.HasSuffix(lower, ".drawio.svg"):
			out = extractDrawio(path)
		case ext == ".excalidraw" || strings.HasSuffix(lower, ".excalidraw.json") || strings.HasSuffix(lower, ".excalidraw.svg"):
			out = extractExcalidraw(path)
		case ext == ".mmd" || ext == ".mermaid":
			out = extractMermaid(path)
		default:
			out = extractPlainOrMarkdown(path, false)
		}
	case kind == Kind3D:
		out = extract3DModel(path, info.Size())
	case ext == ".rtf":
		if doc, res, ok := extractWithAnydoc(path); ok && res.OK && strings.TrimSpace(doc.Text) != "" {
			out = doc
		} else {
			out = extractRTF(path)
		}
	case ext == ".doc" || ext == ".xls" || ext == ".xlsb" || ext == ".ppt" || ext == ".odt" || ext == ".ods" || ext == ".odp" || ext == ".epub":
		if doc, res, ok := extractWithAnydoc(path); ok && res.OK {
			out = doc
		}
	case ext == ".eml":
		out = extractEML(path)
	case ext == ".ofd":
		out = extractOFD(path)
	case ext == ".zip":
		out = extractZIPListing(path)
	case kind == KindArchive:
		out = ExtractedDoc{Excerpt: fmt.Sprintf("压缩归档文件（%s），点击右上角用系统解压工具打开。", FormatBytes(info.Size()))}
	case kind == KindMedia:
		out = ExtractedDoc{Excerpt: fmt.Sprintf("音视频媒体文件（%s），可在右侧直接播放。", FormatBytes(info.Size()))}
	case kind == KindMarkdown || kind == KindText:
		out = extractPlainOrMarkdown(path, kind == KindMarkdown)
	case ext == ".docx":
		out = extractDOCX(path)
	case ext == ".xlsx" || ext == ".xlsm":
		out = extractXLSX(path)
	case ext == ".pptx":
		out = extractPPTX(path)
	case ext == ".pdf":
		out = extractPDFHybrid(path)
	case kind == KindImage:
		return ExtractedDoc{}
	}

	out.Text = clipRunes(strings.TrimSpace(out.Text), maxExtractTextRunes)
	if out.Excerpt == "" {
		out.Excerpt = buildExcerpt(out.Text, 180)
	}
	return out
}

func extractPlainOrMarkdown(path string, isMarkdown bool) ExtractedDoc {
	f, err := os.Open(path)
	if err != nil {
		return ExtractedDoc{}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 2<<20))
	if err != nil || len(raw) == 0 {
		return ExtractedDoc{}
	}
	text := decodeTextBytes(raw)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	var outline []OutlineItem
	if isMarkdown {
		for _, line := range strings.Split(text, "\n") {
			trimmed := strings.TrimSpace(line)
			if !strings.HasPrefix(trimmed, "#") {
				continue
			}
			lvl := 0
			for lvl < len(trimmed) && lvl < 4 && trimmed[lvl] == '#' {
				lvl++
			}
			if lvl > 0 && lvl < len(trimmed) && trimmed[lvl] == ' ' {
				title := strings.TrimSpace(trimmed[lvl+1:])
				if title != "" {
					outline = append(outline, OutlineItem{Level: lvl, Title: title})
				}
			}
		}
	}
	return ExtractedDoc{
		Text:    text,
		Outline: outline,
	}
}

func decodeTextBytes(raw []byte) string {
	// Strip UTF-8 BOM.
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		return string(raw[3:])
	}
	// UTF-16 LE / BE BOM.
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		return decodeUTF16(raw[2:], binary.LittleEndian)
	}
	if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
		return decodeUTF16(raw[2:], binary.BigEndian)
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	if decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw); err == nil {
		return string(decoded)
	}
	return string(raw)
}

func decodeUTF16(b []byte, order binary.ByteOrder) string {
	n := len(b) / 2
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		u16[i] = order.Uint16(b[i*2:])
	}
	return string(utf16.Decode(u16))
}

func extractDOCX(path string) ExtractedDoc {
	zr, closer, err := openZipSharedRead(path)
	if err != nil {
		return ExtractedDoc{}
	}
	defer closer.Close()

	var docFile *zip.File
	for _, f := range zr.File {
		norm := strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "/"))
		if norm == "word/document.xml" {
			docFile = f
			break
		}
	}
	if docFile == nil {
		return ExtractedDoc{}
	}
	rc, err := docFile.Open()
	if err != nil {
		return ExtractedDoc{}
	}
	defer rc.Close()

	dec := xml.NewDecoder(rc)
	var blocks []string
	var outline []OutlineItem

	inTable := false
	var tableRows [][]string
	var curRow []string
	inCell := false
	var cellParts []string

	inPara := false
	inText := false
	skipDepth := 0
	var paraText strings.Builder
	paraStyle := ""

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if skipDepth > 0 {
				skipDepth++
				continue
			}
			switch t.Name.Local {
			case "instrText", "delText", "Fallback":
				skipDepth = 1
				continue
			case "tbl":
				inTable = true
				tableRows = nil
			case "tr":
				if inTable {
					curRow = nil
				}
			case "tc":
				if inTable {
					inCell = true
					cellParts = nil
				}
			case "p":
				inPara = true
				inText = false
				paraText.Reset()
				paraStyle = ""
			case "t":
				if inPara {
					inText = true
				}
			case "pStyle":
				if inPara {
					for _, a := range t.Attr {
						if a.Name.Local == "val" {
							paraStyle = a.Value
						}
					}
				}
			case "tab":
				if inPara {
					paraText.WriteString("  ")
				}
			case "br":
				if inPara {
					paraText.WriteString("\n")
				}
			}
		case xml.CharData:
			if inPara && inText && skipDepth == 0 {
				paraText.Write(t)
			}
		case xml.EndElement:
			if skipDepth > 0 {
				skipDepth--
				continue
			}
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				if inPara {
					text := strings.TrimSpace(paraText.String())
					inPara = false
					inText = false
					if text != "" {
						if inCell {
							cellParts = append(cellParts, text)
						} else {
							lvl := docxHeadingLevel(paraStyle)
							if lvl > 0 {
								outline = append(outline, OutlineItem{Level: lvl, Title: text})
								blocks = append(blocks, strings.Repeat("#", lvl)+" "+text)
							} else {
								blocks = append(blocks, text)
							}
						}
					}
				}
			case "tc":
				if inCell {
					inCell = false
					curRow = append(curRow, strings.Join(cellParts, " "))
				}
			case "tr":
				if inTable && len(curRow) > 0 {
					tableRows = append(tableRows, curRow)
				}
			case "tbl":
				if inTable {
					inTable = false
					if md := formatMarkdownTable(tableRows); md != "" {
						blocks = append(blocks, md)
					}
				}
			}
		}
	}

	return ExtractedDoc{
		Text:    strings.Join(blocks, "\n\n"),
		Outline: outline,
	}
}

func docxHeadingLevel(style string) int {
	s := strings.ToLower(strings.TrimSpace(style))
	if s == "" {
		return 0
	}
	if s == "title" {
		return 1
	}
	if strings.HasPrefix(s, "heading") {
		rest := strings.TrimSpace(strings.TrimPrefix(s, "heading"))
		if n, err := strconv.Atoi(rest); err == nil && n >= 1 && n <= 4 {
			return n
		}
		return 1
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 1 && n <= 4 {
		return n
	}
	if strings.Contains(s, "标题") {
		for _, r := range s {
			if r >= '1' && r <= '4' {
				return int(r - '0')
			}
		}
		return 1
	}
	return 0
}

func extractXLSX(path string) ExtractedDoc {
	zr, closer, err := openZipSharedRead(path)
	if err != nil {
		return ExtractedDoc{}
	}
	defer closer.Close()

	sheets := readXLSXSheetsFromZip(zr)
	var blocks []string
	var outline []OutlineItem
	var resolvedNames []string

	for _, sh := range sheets {
		resolvedNames = append(resolvedNames, sh.Name)
		outline = append(outline, OutlineItem{Level: 1, Title: sh.Name})
		if len(sh.Rows) > 0 {
			blocks = append(blocks, "## "+sh.Name+"\n\n"+formatMarkdownTable(sh.Rows))
		}
	}

	return ExtractedDoc{
		Text:       strings.Join(blocks, "\n\n"),
		Outline:    outline,
		SheetNames: resolvedNames,
	}
}

func readXLSXSharedStrings(f *zip.File) []string {
	if f == nil {
		return nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer rc.Close()
	dec := xml.NewDecoder(rc)
	var list []string
	inSI := false
	inT := false
	var cur strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inSI = true
				cur.Reset()
			case "t":
				if inSI {
					inT = true
				}
			}
		case xml.CharData:
			if inT {
				cur.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inT = false
			case "si":
				if inSI {
					inSI = false
					list = append(list, cur.String())
				}
			}
		}
	}
	return list
}

func readXLSXSheetRows(f *zip.File, shared []string) [][]string {
	if f == nil {
		return nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer rc.Close()
	dec := xml.NewDecoder(rc)
	var rows [][]string
	var curRow []string
	inCell := false
	cellType := ""
	inVal := false
	var valBuf strings.Builder

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				if len(rows) >= maxExcelRowsPerSheet {
					return rows
				}
				curRow = nil
			case "c":
				inCell = true
				cellType = ""
				valBuf.Reset()
				for _, a := range t.Attr {
					if a.Name.Local == "t" {
						cellType = a.Value
					}
				}
			case "v", "t":
				if inCell {
					inVal = true
				}
			}
		case xml.CharData:
			if inVal {
				valBuf.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v", "t":
				inVal = false
			case "c":
				if inCell {
					inCell = false
					raw := strings.TrimSpace(valBuf.String())
					val := raw
					if cellType == "s" {
						if idx, err := strconv.Atoi(raw); err == nil && idx >= 0 && idx < len(shared) {
							val = strings.TrimSpace(shared[idx])
						}
					}
					if len(curRow) < maxExcelColsPerRow {
						curRow = append(curRow, val)
					}
				}
			case "row":
				if hasAnyNonEmpty(curRow) {
					rows = append(rows, curRow)
				}
			}
		}
	}
	return rows
}

func extractPPTX(path string) ExtractedDoc {
	zr, closer, err := openZipSharedRead(path)
	if err != nil {
		return ExtractedDoc{}
	}
	defer closer.Close()

	var slides []*zip.File
	for _, f := range zr.File {
		norm := strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "/"))
		if strings.HasPrefix(norm, "ppt/slides/slide") && strings.HasSuffix(norm, ".xml") {
			slides = append(slides, f)
		}
	}
	sort.Slice(slides, func(i, j int) bool {
		return trailingNumber(slides[i].Name) < trailingNumber(slides[j].Name)
	})

	var blocks []string
	var outline []OutlineItem
	for idx, f := range slides {
		lines := readPPTXSlideText(f)
		if len(lines) == 0 {
			continue
		}
		slideTitle := fmt.Sprintf("第 %d 页", idx+1)
		if lines[0] != "" {
			slideTitle = fmt.Sprintf("第 %d 页 · %s", idx+1, clipRunes(lines[0], 36))
		}
		outline = append(outline, OutlineItem{Level: 1, Title: slideTitle})
		blocks = append(blocks, fmt.Sprintf("## %s\n\n%s", slideTitle, strings.Join(lines, "\n")))
	}
	return ExtractedDoc{
		Text:      strings.Join(blocks, "\n\n"),
		Outline:   outline,
		PageCount: len(slides),
	}
}

func readPPTXSlideText(f *zip.File) []string {
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer rc.Close()
	dec := xml.NewDecoder(rc)
	var lines []string
	inP := false
	inT := false
	var cur strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "p":
				inP = true
				cur.Reset()
			case "t":
				if inP {
					inT = true
				}
			}
		case xml.CharData:
			if inT {
				cur.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inT = false
			case "p":
				if inP {
					inP = false
					if s := strings.TrimSpace(cur.String()); s != "" {
						lines = append(lines, s)
					}
				}
			}
		}
	}
	return lines
}

func cleanPDFString(s string) string {
	var b strings.Builder
	printable := 0
	total := 0
	for _, r := range s {
		total++
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			b.WriteRune(r)
			if !unicode.IsSpace(r) {
				printable++
			}
		}
	}
	if printable == 0 || (total > 4 && printable*2 < total) {
		return ""
	}
	return strings.TrimSpace(b.String())
}

var versionSuffixPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)[-_\s]+(v?\d+(?:\.\d+){0,2})$`),
	regexp.MustCompile(`[-_\s]+(终版|最终版|定稿|评审稿|评审修改稿|修改稿|初稿|草稿|修订版|副本)$`),
	regexp.MustCompile(`\s*[\(（]\s*(\d+|终版|修订版|副本)\s*[\)）]$`),
	regexp.MustCompile(`[-_\s]+(20\d{6})$`),
}

// ParseVersionStem normalizes a document filename into a version-group key and display version label.
func ParseVersionStem(fileName string) (groupKey string, versionLabel string) {
	ext := strings.ToLower(filepath.Ext(fileName))
	stem := strings.TrimSuffix(fileName, filepath.Ext(fileName))
	base := strings.TrimSpace(stem)
	var labels []string
	for pass := 0; pass < 2; pass++ {
		matched := false
		for _, re := range versionSuffixPatterns {
			if loc := re.FindStringSubmatchIndex(base); loc != nil && loc[0] > 0 {
				lbl := strings.TrimSpace(base[loc[2]:loc[3]])
				if lbl != "" {
					labels = append([]string{lbl}, labels...)
				}
				base = strings.TrimSpace(base[:loc[0]])
				matched = true
				break
			}
		}
		if !matched {
			break
		}
	}
	if base == "" {
		base = stem
	}
	return strings.ToLower(base + ext), strings.Join(labels, " · ")
}

func formatMarkdownTable(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	cols := 0
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	if cols == 0 {
		return ""
	}
	var b strings.Builder
	writeRow := func(r []string) {
		b.WriteByte('|')
		for i := 0; i < cols; i++ {
			cell := ""
			if i < len(r) {
				cell = strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(r[i]), "\n", " "), "|", "\\|")
			}
			b.WriteString(" " + cell + " |")
		}
		b.WriteByte('\n')
	}
	writeRow(rows[0])
	b.WriteByte('|')
	for i := 0; i < cols; i++ {
		b.WriteString(" --- |")
	}
	b.WriteByte('\n')
	for _, r := range rows[1:] {
		writeRow(r)
	}
	return strings.TrimRight(b.String(), "\n")
}

func hasAnyNonEmpty(row []string) bool {
	for _, c := range row {
		if strings.TrimSpace(c) != "" {
			return true
		}
	}
	return false
}

func trailingNumber(name string) int {
	base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	i := len(base)
	for i > 0 && base[i-1] >= '0' && base[i-1] <= '9' {
		i--
	}
	n, _ := strconv.Atoi(base[i:])
	return n
}

func buildExcerpt(text string, maxRunes int) string {
	// Strip noisy Markdown table pipes/separators and heading markers so document
	// list snippets read cleanly (especially for Excel sheets and Word tables).
	var parts []string
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			trimmed = strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
		}
		if strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|") {
			cells := strings.Split(strings.Trim(trimmed, "|"), "|")
			var cleanCells []string
			sepOnly := true
			for _, c := range cells {
				c = strings.TrimSpace(c)
				if c == "" {
					continue
				}
				if strings.Trim(c, ":-") != "" {
					sepOnly = false
					cleanCells = append(cleanCells, c)
				}
			}
			if sepOnly || len(cleanCells) == 0 {
				continue
			}
			trimmed = strings.Join(cleanCells, " · ")
		}
		if trimmed != "" {
			parts = append(parts, trimmed)
		}
		if len(parts) >= 8 {
			break
		}
	}
	cleaned := strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
	return clipRunes(cleaned, maxRunes)
}

func clipRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

func FormatBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(n)/1024.0)
	}
	if n < 1024*1024*1024 {
		return fmt.Sprintf("%.1f MB", float64(n)/(1024.0*1024.0))
	}
	return fmt.Sprintf("%.2f GB", float64(n)/(1024.0*1024.0*1024.0))
}
