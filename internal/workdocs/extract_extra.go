package workdocs

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/binary"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"mime"
	"net/mail"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// SpreadsheetSheet holds parsed tabular data for interactive WebView2 spreadsheet rendering.
type SpreadsheetSheet struct {
	Name string     `json:"name"`
	Rows [][]string `json:"rows"`
}

// XMindRenderNode is a normalized node structure exported for interactive Mind Map rendering.
type XMindRenderNode struct {
	Title    string            `json:"title"`
	Children []XMindRenderNode `json:"children,omitempty"`
}

// XMindRenderSheet holds one sheet/canvas of an XMind workbook.
type XMindRenderSheet struct {
	Title string          `json:"title"`
	Root  XMindRenderNode `json:"root"`
}

var (
	reHTMLScriptStyle = regexp.MustCompile(`(?is)<(?:script|style|noscript|template)\b[^>]*>.*?</(?:script|style|noscript|template)>`)
	reHTMLComment     = regexp.MustCompile(`(?s)<!--.*?-->`)
	reHTMLHeading     = regexp.MustCompile(`(?is)<(h[1-3]|title)\b[^>]*>(.*?)</(?:h[1-3]|title)>`)
	reHTMLBlockTag    = regexp.MustCompile(`(?i)</?(?:p|div|br|li|tr|h[1-6]|section|article|header|footer|blockquote|pre|td|th)\b[^>]*>`)
	reHTMLTag         = regexp.MustCompile(`(?s)<[^>]+>`)
	reRTFGroupSkip    = regexp.MustCompile(`(?s)\{\\\*(?:[^{}]|\{[^{}]*\})*\}`)
	reRTFCtrl         = regexp.MustCompile(`\\[a-zA-Z]+-?\d*\s?|[{}]`)
)

func extractHTMLOrSVG(path string, isSVG bool) ExtractedDoc {
	f, err := os.Open(path)
	if err != nil {
		return ExtractedDoc{}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil || len(raw) == 0 {
		return ExtractedDoc{}
	}
	src := decodeTextBytes(raw)
	if isSVG {
		return extractSVGText(src)
	}

	cleaned := reHTMLComment.ReplaceAllString(src, " ")
	cleaned = reHTMLScriptStyle.ReplaceAllString(cleaned, " ")

	var outline []OutlineItem
	seenHead := make(map[string]bool)
	for _, m := range reHTMLHeading.FindAllStringSubmatch(cleaned, 60) {
		tag := strings.ToLower(m[1])
		txt := strings.Join(strings.Fields(html.UnescapeString(reHTMLTag.ReplaceAllString(m[2], " "))), " ")
		if txt == "" || seenHead[txt] {
			continue
		}
		seenHead[txt] = true
		lvl := 2
		switch tag {
		case "title", "h1":
			lvl = 1
		case "h3":
			lvl = 3
		}
		outline = append(outline, OutlineItem{Level: lvl, Title: clipRunes(txt, 80)})
	}

	withBreaks := reHTMLBlockTag.ReplaceAllString(cleaned, "\n")
	plain := html.UnescapeString(reHTMLTag.ReplaceAllString(withBreaks, " "))
	var lines []string
	for _, line := range strings.Split(plain, "\n") {
		l := strings.Join(strings.Fields(line), " ")
		if l != "" {
			lines = append(lines, l)
		}
	}
	return ExtractedDoc{
		Text:    strings.Join(lines, "\n"),
		Outline: outline,
	}
}

func extractSVGText(src string) ExtractedDoc {
	dec := xml.NewDecoder(strings.NewReader(src))
	dec.Strict = false
	var lines []string
	inText := false
	var buf strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "text" || t.Name.Local == "tspan" || t.Name.Local == "title" {
				inText = true
				buf.Reset()
			}
		case xml.CharData:
			if inText {
				buf.Write(t)
			}
		case xml.EndElement:
			if t.Name.Local == "text" || t.Name.Local == "tspan" || t.Name.Local == "title" {
				if s := strings.TrimSpace(buf.String()); s != "" {
					lines = append(lines, s)
				}
				inText = false
			}
		}
	}
	text := strings.Join(lines, "\n")
	ex := buildExcerpt(text, 180)
	if ex == "" {
		ex = "SVG 矢量图（支持无损缩放与文本选择）"
	}
	return ExtractedDoc{Text: text, Excerpt: ex}
}

func extractDelimitedTable(path string, isTSV bool) ExtractedDoc {
	sheets := ParseSpreadsheetSheets(path)
	if len(sheets) == 0 || len(sheets[0].Rows) == 0 {
		return extractPlainOrMarkdown(path, false)
	}
	rows := sheets[0].Rows
	if len(rows) > maxExcelRowsPerSheet {
		rows = rows[:maxExcelRowsPerSheet]
	}
	return ExtractedDoc{
		Text:       formatMarkdownTable(rows),
		SheetNames: []string{sheets[0].Name},
	}
}

// ParseSpreadsheetSheets parses .xlsx/.xlsm/.csv/.tsv into structured sheets
// for interactive WebView2 spreadsheet rendering (selectable cells + right-click redaction).
func ParseSpreadsheetSheets(path string) []SpreadsheetSheet {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".csv", ".tsv":
		f, err := openFileSharedRead(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		raw, err := io.ReadAll(io.LimitReader(f, 8<<20))
		if err != nil || len(raw) == 0 {
			return nil
		}
		text := decodeTextBytes(raw)
		r := csv.NewReader(strings.NewReader(text))
		r.FieldsPerRecord = -1
		r.LazyQuotes = true
		if ext == ".tsv" {
			r.Comma = '\t'
		}
		var rows [][]string
		for len(rows) < 2000 {
			rec, err := r.Read()
			if err != nil {
				break
			}
			if hasAnyNonEmpty(rec) {
				rows = append(rows, rec)
			}
		}
		return []SpreadsheetSheet{{Name: filepath.Base(path), Rows: rows}}

	case ".xlsx", ".xlsm":
		zr, closer, err := openZipSharedRead(path)
		if err != nil {
			return nil
		}
		defer closer.Close()
		return readXLSXSheetsFromZip(zr)
	default:
		return nil
	}
}

type xlsxWorkbookSheetRef struct {
	Name  string
	RelID string
}

func readXLSXWorkbookSheetRefs(f *zip.File) []xlsxWorkbookSheetRef {
	if f == nil {
		return nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer rc.Close()
	dec := xml.NewDecoder(rc)
	var refs []xlsxWorkbookSheetRef
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "sheet" {
			var name, relID string
			for _, a := range se.Attr {
				switch a.Name.Local {
				case "name":
					name = a.Value
				case "id":
					relID = a.Value
				}
			}
			refs = append(refs, xlsxWorkbookSheetRef{Name: name, RelID: relID})
		}
	}
	return refs
}

func readXLSXWorkbookRels(f *zip.File) map[string]string {
	if f == nil {
		return nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer rc.Close()
	dec := xml.NewDecoder(rc)
	rels := make(map[string]string)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "Relationship" {
			var id, target string
			for _, a := range se.Attr {
				switch a.Name.Local {
				case "Id":
					id = a.Value
				case "Target":
					target = a.Value
				}
			}
			if id != "" && target != "" {
				rels[id] = target
			}
		}
	}
	return rels
}

func resolveXLSXRelTarget(target string) string {
	t := strings.ReplaceAll(strings.TrimSpace(target), "\\", "/")
	if t == "" {
		return ""
	}
	if strings.HasPrefix(t, "/") {
		return strings.ToLower(strings.TrimPrefix(path.Clean(t), "/"))
	}
	return strings.ToLower(strings.TrimPrefix(path.Clean("xl/"+t), "/"))
}

// readXLSXSheetsFromZip extracts sheets case-insensitively using workbook.xml + workbook.xml.rels
// (falling back to xl/worksheets/*.xml when rels are absent or malformed).
func readXLSXSheetsFromZip(zr *zip.Reader) []SpreadsheetSheet {
	if zr == nil {
		return nil
	}
	files := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		norm := strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "/"))
		files[norm] = f
	}
	sharedStrings := readXLSXSharedStrings(files["xl/sharedstrings.xml"])
	sheetRefs := readXLSXWorkbookSheetRefs(files["xl/workbook.xml"])
	rels := readXLSXWorkbookRels(files["xl/_rels/workbook.xml.rels"])

	type resolvedSheet struct {
		name string
		file *zip.File
	}
	var resolved []resolvedSheet
	seenPaths := make(map[string]bool)

	if len(sheetRefs) > 0 && len(rels) > 0 {
		for idx, ref := range sheetRefs {
			target := resolveXLSXRelTarget(rels[ref.RelID])
			zf := files[target]
			if zf == nil {
				continue
			}
			title := strings.TrimSpace(ref.Name)
			if title == "" {
				title = fmt.Sprintf("Sheet%d", idx+1)
			}
			seenPaths[target] = true
			resolved = append(resolved, resolvedSheet{name: title, file: zf})
		}
	}

	// Fallback: pick up any xl/worksheets/*.xml not already matched via workbook.xml.rels
	if len(resolved) == 0 {
		var sheetFiles []string
		for name := range files {
			if strings.HasPrefix(name, "xl/worksheets/") && strings.HasSuffix(name, ".xml") && !strings.Contains(name, "/_rels/") {
				sheetFiles = append(sheetFiles, name)
			}
		}
		sort.Slice(sheetFiles, func(i, j int) bool {
			ni, nj := trailingNumber(sheetFiles[i]), trailingNumber(sheetFiles[j])
			if ni != nj {
				return ni < nj
			}
			return sheetFiles[i] < sheetFiles[j]
		})
		for idx, sf := range sheetFiles {
			if seenPaths[sf] {
				continue
			}
			title := fmt.Sprintf("Sheet%d", idx+1)
			if idx < len(sheetRefs) && strings.TrimSpace(sheetRefs[idx].Name) != "" {
				title = strings.TrimSpace(sheetRefs[idx].Name)
			}
			resolved = append(resolved, resolvedSheet{name: title, file: files[sf]})
		}
	}

	out := make([]SpreadsheetSheet, 0, len(resolved))
	for _, item := range resolved {
		rows := readXLSXSheetRows(item.file, sharedStrings)
		out = append(out, SpreadsheetSheet{Name: item.name, Rows: rows})
	}
	return out
}

// ParseSpreadsheetSheetsFromMarkdown reconstructs structured SpreadsheetSheets from
// indexed Markdown tables (`## SheetName` + `| col | ... |`), used as a lossless fallback
// when the source .xlsx/.csv file is exclusively locked on disk by Excel/WPS.
func ParseSpreadsheetSheetsFromMarkdown(extractedText string, sheetNames []string) []SpreadsheetSheet {
	src := strings.ReplaceAll(extractedText, "\r\n", "\n")
	if strings.TrimSpace(src) == "" {
		return nil
	}
	defaultTitle := "Sheet1"
	if len(sheetNames) > 0 && strings.TrimSpace(sheetNames[0]) != "" {
		defaultTitle = strings.TrimSpace(sheetNames[0])
	}

	var sheets []SpreadsheetSheet
	curName := ""
	var curRows [][]string

	flush := func() {
		if len(curRows) == 0 {
			return
		}
		name := strings.TrimSpace(curName)
		if name == "" {
			if len(sheets) < len(sheetNames) && strings.TrimSpace(sheetNames[len(sheets)]) != "" {
				name = strings.TrimSpace(sheetNames[len(sheets)])
			} else if len(sheets) == 0 {
				name = defaultTitle
			} else {
				name = fmt.Sprintf("Sheet%d", len(sheets)+1)
			}
		}
		sheets = append(sheets, SpreadsheetSheet{Name: name, Rows: curRows})
		curRows = nil
	}

	for _, rawLine := range strings.Split(src, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			flush()
			curName = strings.TrimSpace(strings.TrimPrefix(line, "## "))
			continue
		}
		if strings.HasPrefix(line, "|") && strings.HasSuffix(line, "|") && len(line) >= 2 {
			inner := line[1 : len(line)-1]
			parts := strings.Split(inner, "|")
			cells := make([]string, len(parts))
			isSep := true
			for i, p := range parts {
				c := strings.TrimSpace(p)
				cells[i] = c
				trimmedSep := strings.Trim(c, "-: ")
				if trimmedSep != "" {
					isSep = false
				}
			}
			if isSep {
				continue
			}
			if hasAnyNonEmpty(cells) {
				curRows = append(curRows, cells)
			}
		}
	}
	flush()
	return sheets
}

func extractRTF(path string) ExtractedDoc {
	f, err := os.Open(path)
	if err != nil {
		return ExtractedDoc{}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 2<<20))
	if err != nil || len(raw) == 0 {
		return ExtractedDoc{}
	}
	s := string(raw)
	s = reRTFGroupSkip.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, `\par`, "\n")
	s = strings.ReplaceAll(s, `\line`, "\n")
	s = reRTFCtrl.ReplaceAllString(s, " ")
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		l := strings.Join(strings.Fields(line), " ")
		if l != "" {
			lines = append(lines, l)
		}
	}
	return ExtractedDoc{Text: strings.Join(lines, "\n")}
}

func extractEML(path string) ExtractedDoc {
	f, err := os.Open(path)
	if err != nil {
		return ExtractedDoc{}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil || len(raw) == 0 {
		return ExtractedDoc{}
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return extractPlainOrMarkdown(path, false)
	}
	dec := new(mime.WordDecoder)
	decodeHdr := func(k string) string {
		v := msg.Header.Get(k)
		if d, err := dec.DecodeHeader(v); err == nil && d != "" {
			return d
		}
		return v
	}
	subj := decodeHdr("Subject")
	from := decodeHdr("From")
	to := decodeHdr("To")
	date := decodeHdr("Date")

	bodyRaw, _ := io.ReadAll(io.LimitReader(msg.Body, 2<<20))
	bodyText := decodeTextBytes(bodyRaw)
	if strings.Contains(strings.ToLower(bodyText), "<html") || strings.Contains(strings.ToLower(bodyText), "<body") {
		cleaned := reHTMLScriptStyle.ReplaceAllString(reHTMLComment.ReplaceAllString(bodyText, " "), " ")
		bodyText = html.UnescapeString(reHTMLTag.ReplaceAllString(reHTMLBlockTag.ReplaceAllString(cleaned, "\n"), " "))
	}

	var b strings.Builder
	var outline []OutlineItem
	if subj != "" {
		b.WriteString("# " + subj + "\n\n")
		outline = append(outline, OutlineItem{Level: 1, Title: clipRunes(subj, 80)})
	}
	if from != "" {
		b.WriteString("发件人：" + from + "\n")
	}
	if to != "" {
		b.WriteString("收件人：" + to + "\n")
	}
	if date != "" {
		b.WriteString("时间：" + date + "\n")
	}
	b.WriteString("\n")
	for _, line := range strings.Split(bodyText, "\n") {
		l := strings.Join(strings.Fields(line), " ")
		if l != "" {
			b.WriteString(l + "\n")
		}
	}
	return ExtractedDoc{Text: b.String(), Outline: outline}
}

func extractXMind(path string) ExtractedDoc {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return ExtractedDoc{}
	}
	defer zr.Close()

	// Modern XMind (>= 8/2020): content.json
	for _, f := range zr.File {
		if f.Name == "content.json" {
			rc, err := f.Open()
			if err != nil {
				break
			}
			raw, _ := io.ReadAll(io.LimitReader(rc, 8<<20))
			_ = rc.Close()
			if doc, ok := parseXMindJSON(raw); ok {
				return doc
			}
		}
	}
	// Legacy XMind: content.xml
	for _, f := range zr.File {
		if f.Name == "content.xml" {
			rc, err := f.Open()
			if err != nil {
				break
			}
			raw, _ := io.ReadAll(io.LimitReader(rc, 8<<20))
			_ = rc.Close()
			return parseXMindXML(raw)
		}
	}
	return ExtractedDoc{Excerpt: "XMind 思维导图文件"}
}

type xmindSheet struct {
	Title     string     `json:"title"`
	RootTopic xmindTopic `json:"rootTopic"`
}

type xmindTopic struct {
	Title    string `json:"title"`
	Children struct {
		Attached []xmindTopic `json:"attached"`
	} `json:"children"`
}

func parseXMindJSON(raw []byte) (ExtractedDoc, bool) {
	var sheets []xmindSheet
	if err := json.Unmarshal(raw, &sheets); err != nil || len(sheets) == 0 {
		return ExtractedDoc{}, false
	}
	var lines []string
	var outline []OutlineItem
	var walk func(t xmindTopic, depth int)
	walk = func(t xmindTopic, depth int) {
		title := strings.TrimSpace(t.Title)
		if title != "" {
			switch {
			case depth == 0:
				lines = append(lines, "# "+title)
				outline = append(outline, OutlineItem{Level: 1, Title: clipRunes(title, 80)})
			case depth == 1:
				lines = append(lines, "## "+title)
				outline = append(outline, OutlineItem{Level: 2, Title: clipRunes(title, 80)})
			default:
				indent := strings.Repeat("  ", min(depth-2, 5))
				lines = append(lines, indent+"- "+title)
			}
		}
		for _, ch := range t.Children.Attached {
			walk(ch, depth+1)
		}
	}
	for _, sh := range sheets {
		walk(sh.RootTopic, 0)
	}
	return ExtractedDoc{Text: strings.Join(lines, "\n"), Outline: outline}, len(lines) > 0
}

func parseXMindXML(raw []byte) ExtractedDoc {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var lines []string
	inTitle := false
	var buf strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "title" {
				inTitle = true
				buf.Reset()
			}
		case xml.CharData:
			if inTitle {
				buf.Write(t)
			}
		case xml.EndElement:
			if t.Name.Local == "title" {
				if s := strings.TrimSpace(buf.String()); s != "" {
					lines = append(lines, "- "+s)
				}
				inTitle = false
			}
		}
	}
	return ExtractedDoc{Text: strings.Join(lines, "\n")}
}

// extractOFD parses Chinese GB/T 33190 OFD fixed-layout documents (ZIP of XML pages).
func extractOFD(path string) ExtractedDoc {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return ExtractedDoc{Excerpt: "OFD 国标版式文档"}
	}
	defer zr.Close()

	var pageFiles []*zip.File
	for _, f := range zr.File {
		lower := strings.ToLower(f.Name)
		if strings.HasSuffix(lower, "content.xml") && strings.Contains(lower, "page") {
			pageFiles = append(pageFiles, f)
		}
	}
	sort.Slice(pageFiles, func(i, j int) bool { return pageFiles[i].Name < pageFiles[j].Name })

	var lines []string
	for _, pf := range pageFiles {
		rc, err := pf.Open()
		if err != nil {
			continue
		}
		dec := xml.NewDecoder(rc)
		inTextCode := false
		var buf strings.Builder
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if strings.EqualFold(t.Name.Local, "TextCode") {
					inTextCode = true
					buf.Reset()
				}
			case xml.CharData:
				if inTextCode {
					buf.Write(t)
				}
			case xml.EndElement:
				if strings.EqualFold(t.Name.Local, "TextCode") {
					if s := strings.TrimSpace(buf.String()); s != "" {
						lines = append(lines, s)
					}
					inTextCode = false
				}
			}
		}
		_ = rc.Close()
	}
	return ExtractedDoc{
		Text:      strings.Join(lines, "\n"),
		PageCount: len(pageFiles),
	}
}

func extractZIPListing(path string) ExtractedDoc {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return ExtractedDoc{Excerpt: "ZIP 压缩包（无法读取目录清单）"}
	}
	defer zr.Close()

	rows := [][]string{{"包内路径", "大小", "修改时间"}}
	var totalBytes uint64
	fileCount := 0
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		fileCount++
		totalBytes += f.UncompressedSize64
		if len(rows) <= 300 {
			name := decodeTextBytes([]byte(f.Name))
			rows = append(rows, []string{
				name,
				FormatBytes(int64(f.UncompressedSize64)),
				f.Modified.Format("2006-01-02 15:04"),
			})
		}
	}
	header := fmt.Sprintf("# 压缩包内容清单（共 %d 个文件，解压约 %s）\n\n", fileCount, FormatBytes(int64(totalBytes)))
	return ExtractedDoc{
		Text:    header + formatMarkdownTable(rows),
		Excerpt: fmt.Sprintf("ZIP 归档 · 共 %d 个文件（解压约 %s）", fileCount, FormatBytes(int64(totalBytes))),
	}
}

// ParseXMindSheets parses modern (.json) or legacy (.xml) .xmind files into a
// structured tree for interactive visual Mind Map rendering.
func ParseXMindSheets(path string) []XMindRenderSheet {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil
	}
	defer zr.Close()

	for _, f := range zr.File {
		if f.Name == "content.json" {
			rc, err := f.Open()
			if err != nil {
				break
			}
			raw, _ := io.ReadAll(io.LimitReader(rc, 8<<20))
			_ = rc.Close()
			var rawSheets []xmindSheet
			if err := json.Unmarshal(raw, &rawSheets); err == nil && len(rawSheets) > 0 {
				out := make([]XMindRenderSheet, 0, len(rawSheets))
				var convert func(t xmindTopic) XMindRenderNode
				convert = func(t xmindTopic) XMindRenderNode {
					n := XMindRenderNode{Title: strings.TrimSpace(t.Title)}
					if n.Title == "" {
						n.Title = "未命名主题"
					}
					for _, ch := range t.Children.Attached {
						n.Children = append(n.Children, convert(ch))
					}
					return n
				}
				for idx, sh := range rawSheets {
					title := strings.TrimSpace(sh.Title)
					if title == "" {
						title = fmt.Sprintf("画布 %d", idx+1)
					}
					out = append(out, XMindRenderSheet{
						Title: title,
						Root:  convert(sh.RootTopic),
					})
				}
				return out
			}
		}
	}

	// Legacy XMind XML fallback
	for _, f := range zr.File {
		if f.Name == "content.xml" {
			rc, err := f.Open()
			if err != nil {
				break
			}
			raw, _ := io.ReadAll(io.LimitReader(rc, 8<<20))
			_ = rc.Close()
			if sheets := parseLegacyXMindXMLSheets(raw); len(sheets) > 0 {
				return sheets
			}
		}
	}
	return nil
}

func parseLegacyXMindXMLSheets(raw []byte) []XMindRenderSheet {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var sheets []XMindRenderSheet
	var stack []*XMindRenderNode
	var curSheetTitle string
	inTitle := false
	var titleBuf strings.Builder

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "sheet":
				curSheetTitle = ""
			case "topic":
				node := &XMindRenderNode{}
				stack = append(stack, node)
			case "title":
				inTitle = true
				titleBuf.Reset()
			}
		case xml.CharData:
			if inTitle {
				titleBuf.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "title":
				txt := strings.TrimSpace(titleBuf.String())
				if len(stack) > 0 && stack[len(stack)-1].Title == "" {
					stack[len(stack)-1].Title = txt
				} else if curSheetTitle == "" {
					curSheetTitle = txt
				}
				inTitle = false
			case "topic":
				if len(stack) == 0 {
					continue
				}
				done := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if done.Title == "" {
					done.Title = "未命名主题"
				}
				if len(stack) > 0 {
					parent := stack[len(stack)-1]
					parent.Children = append(parent.Children, *done)
				} else {
					st := curSheetTitle
					if st == "" {
						st = fmt.Sprintf("画布 %d", len(sheets)+1)
					}
					sheets = append(sheets, XMindRenderSheet{Title: st, Root: *done})
				}
			}
		}
	}
	return sheets
}

// extractDrawio parses .drawio / .dio / .drawio.xml / .drawio.svg files (supporting
// both raw <mxGraphModel> and deflate-raw+base64 encoded <diagram> pages) so full-text
// search, outline, excerpts, and redaction work cleanly on diagram labels instead of XML.
func extractDrawio(path string) ExtractedDoc {
	f, err := os.Open(path)
	if err != nil {
		return ExtractedDoc{}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 8<<20))
	if err != nil || len(raw) == 0 {
		return ExtractedDoc{}
	}
	src := decodeTextBytes(raw)
	if strings.HasSuffix(strings.ToLower(path), ".drawio.svg") {
		if embedded := extractDrawioContentAttrFromSVG(src); embedded != "" {
			src = embedded
		} else {
			return extractSVGText(src)
		}
	}

	var outline []OutlineItem
	var sections []string
	var previewLabels []string
	totalLabels := 0

	dec := xml.NewDecoder(strings.NewReader(src))
	dec.Strict = false

	type diagramPage struct {
		name      string
		innerXML  string
		innerText string
	}
	var pages []diagramPage

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok || !strings.EqualFold(se.Name.Local, "diagram") {
			continue
		}
		pName := ""
		for _, a := range se.Attr {
			if strings.EqualFold(a.Name.Local, "name") {
				pName = strings.TrimSpace(a.Value)
			}
		}
		var rawDiagram struct {
			Inner []byte `xml:",innerxml"`
		}
		if err := dec.DecodeElement(&rawDiagram, &se); err != nil {
			continue
		}
		inner := strings.TrimSpace(string(rawDiagram.Inner))
		if strings.Contains(inner, "<mxGraphModel") {
			pages = append(pages, diagramPage{name: pName, innerXML: inner})
		} else if decoded := decodeDrawioCompressedPayload(inner); decoded != "" {
			pages = append(pages, diagramPage{name: pName, innerXML: decoded})
		} else {
			pages = append(pages, diagramPage{name: pName, innerText: inner})
		}
	}

	// Fallback: standalone <mxGraphModel> without outer <diagram> wrapper
	if len(pages) == 0 && strings.Contains(src, "<mxGraphModel") {
		pages = append(pages, diagramPage{name: "第 1 页", innerXML: src})
	}

	for idx, p := range pages {
		title := p.name
		if title == "" {
			title = fmt.Sprintf("第 %d 页", idx+1)
		}
		outline = append(outline, OutlineItem{Level: 1, Title: clipRunes(title, 80)})
		labels := extractMXGraphLabels(p.innerXML)
		totalLabels += len(labels)
		for _, lbl := range labels {
			if len(previewLabels) < 12 {
				previewLabels = append(previewLabels, lbl)
			}
		}
		if len(labels) > 0 {
			sections = append(sections, "# "+title+"\n\n- "+strings.Join(labels, "\n- "))
		} else {
			sections = append(sections, "# "+title)
		}
	}

	text := strings.Join(sections, "\n\n")
	var excerpt string
	if len(pages) > 0 {
		prefix := fmt.Sprintf("架构流程图 · %d 页", len(pages))
		if totalLabels > 0 {
			prefix += fmt.Sprintf(" · %d 个节点", totalLabels)
		}
		if len(previewLabels) > 0 {
			excerpt = clipRunes(prefix+" · "+strings.Join(previewLabels, " / "), 160)
		} else {
			excerpt = prefix
		}
	} else {
		excerpt = "Draw.io 矢量架构图（点击右侧交互式渲染与编辑）"
	}
	return ExtractedDoc{
		Text:      text,
		Excerpt:   excerpt,
		Outline:   outline,
		PageCount: len(pages),
	}
}

func extractDrawioContentAttrFromSVG(svg string) string {
	dec := xml.NewDecoder(strings.NewReader(svg))
	dec.Strict = false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if se, ok := tok.(xml.StartElement); ok && strings.EqualFold(se.Name.Local, "svg") {
			for _, a := range se.Attr {
				if strings.EqualFold(a.Name.Local, "content") && strings.Contains(a.Value, "<mxfile") {
					return a.Value
				}
			}
			break
		}
	}
	return ""
}

func decodeDrawioCompressedPayload(encoded string) string {
	clean := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, encoded)
	if clean == "" {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(clean)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(clean)
		if err != nil {
			return ""
		}
	}
	fr := flate.NewReader(bytes.NewReader(raw))
	defer fr.Close()
	inflated, err := io.ReadAll(io.LimitReader(fr, 8<<20))
	if err != nil || len(inflated) == 0 {
		return ""
	}
	unescaped, err := url.QueryUnescape(string(inflated))
	if err == nil && strings.Contains(unescaped, "<mxGraphModel") {
		return unescaped
	}
	return string(inflated)
}

func extractMXGraphLabels(mxXML string) []string {
	if strings.TrimSpace(mxXML) == "" {
		return nil
	}
	dec := xml.NewDecoder(strings.NewReader(mxXML))
	dec.Strict = false
	seen := make(map[string]bool)
	var out []string
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		local := strings.ToLower(se.Name.Local)
		if local != "mxcell" && local != "object" && local != "userobject" {
			continue
		}
		var rawVal string
		for _, a := range se.Attr {
			an := strings.ToLower(a.Name.Local)
			if an == "value" || an == "label" {
				rawVal = a.Value
				break
			}
		}
		if rawVal == "" {
			continue
		}
		// Strip embedded HTML formatting (e.g. <div><b>...</b></div>)
		plain := reHTMLBlockTag.ReplaceAllString(rawVal, " ")
		plain = html.UnescapeString(reHTMLTag.ReplaceAllString(plain, " "))
		plain = strings.Join(strings.Fields(plain), " ")
		if plain == "" || seen[plain] {
			continue
		}
		seen[plain] = true
		out = append(out, plain)
	}
	return out
}

func extractExcalidraw(path string) ExtractedDoc {
	f, err := os.Open(path)
	if err != nil {
		return ExtractedDoc{}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 8<<20))
	if err != nil || len(raw) == 0 {
		return ExtractedDoc{}
	}
	if strings.HasSuffix(strings.ToLower(path), ".excalidraw.svg") {
		return extractSVGText(decodeTextBytes(raw))
	}
	var payload struct {
		Elements []struct {
			Type      string `json:"type"`
			Text      string `json:"text"`
			IsDeleted bool   `json:"isDeleted"`
		} `json:"elements"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ExtractedDoc{Excerpt: "Excalidraw 手绘白板（点击右侧交互式渲染）"}
	}
	var labels []string
	seen := make(map[string]bool)
	activeCount := 0
	for _, el := range payload.Elements {
		if el.IsDeleted {
			continue
		}
		activeCount++
		if txt := strings.Join(strings.Fields(el.Text), " "); txt != "" && !seen[txt] {
			seen[txt] = true
			labels = append(labels, txt)
		}
	}
	ex := fmt.Sprintf("手绘白板 · %d 个图形元素", activeCount)
	if len(labels) > 0 {
		ex = clipRunes(ex+" · "+strings.Join(labels[:min(len(labels), 10)], " / "), 160)
	}
	return ExtractedDoc{
		Text:    strings.Join(labels, "\n"),
		Excerpt: ex,
	}
}

func extractMermaid(path string) ExtractedDoc {
	doc := extractPlainOrMarkdown(path, false)
	firstLine := ""
	for _, ln := range strings.Split(doc.Text, "\n") {
		if t := strings.TrimSpace(ln); t != "" && !strings.HasPrefix(t, "%%") {
			firstLine = t
			break
		}
	}
	if firstLine != "" {
		doc.Excerpt = clipRunes("Mermaid 图表 · "+firstLine, 160)
	} else {
		doc.Excerpt = "Mermaid 矢量图表（点击右侧交互式缩放预览）"
	}
	return doc
}

func extract3DModel(path string, fileSize int64) ExtractedDoc {
	ext := strings.ToUpper(strings.TrimPrefix(filepath.Ext(path), "."))
	detail := fmt.Sprintf("3D 模型 (%s) · %s · 360° 轨道交互预览", ext, FormatBytes(fileSize))

	f, err := os.Open(path)
	if err != nil {
		return ExtractedDoc{Excerpt: detail}
	}
	defer f.Close()

	switch ext {
	case "STL":
		var hdr [84]byte
		if n, _ := io.ReadFull(f, hdr[:]); n == 84 {
			tris := binary.LittleEndian.Uint32(hdr[80:84])
			expectedBinSize := int64(84) + int64(tris)*50
			if tris > 0 && expectedBinSize == fileSize {
				detail = fmt.Sprintf("3D 模型 (STL) · %d 三角面 · %s", tris, FormatBytes(fileSize))
			}
		}
	case "GLB":
		var hdr [12]byte
		if n, _ := io.ReadFull(f, hdr[:]); n == 12 && string(hdr[:4]) == "glTF" {
			ver := binary.LittleEndian.Uint32(hdr[4:8])
			detail = fmt.Sprintf("3D 模型 (glTF %d.0 二进制) · %s · PBR 交互预览", ver, FormatBytes(fileSize))
		}
	case "OBJ":
		buf, _ := io.ReadAll(io.LimitReader(f, 1<<20))
		verts, faces := 0, 0
		for _, ln := range strings.Split(string(buf), "\n") {
			if strings.HasPrefix(ln, "v ") {
				verts++
			} else if strings.HasPrefix(ln, "f ") {
				faces++
			}
		}
		if verts > 0 {
			detail = fmt.Sprintf("3D 模型 (OBJ) · %d 顶点 / %d 面 · %s", verts, faces, FormatBytes(fileSize))
		}
	}
	return ExtractedDoc{Excerpt: detail}
}
