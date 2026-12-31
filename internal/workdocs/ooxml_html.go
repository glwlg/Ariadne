package workdocs

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// RichOfficeHeading represents a heading or slide entry in the offline rich HTML outline.
type RichOfficeHeading struct {
	ID    string `json:"id"`
	Level int    `json:"level"`
	Title string `json:"title"`
}

// RichOfficeDoc is the pure-Go offline HTML render output for .docx and .pptx previews.
type RichOfficeDoc struct {
	Kind       string              `json:"kind"` // "word" | "ppt"
	Title      string              `json:"title"`
	BodyHTML   string              `json:"bodyHtml"`
	TOC        []RichOfficeHeading `json:"toc,omitempty"`
	HitCount   int                 `json:"hitCount"`
	SlideCount int                 `json:"slideCount,omitempty"`
	ImageCount int                 `json:"imageCount,omitempty"`
}

const (
	maxRichImageBytes      = 4 << 20  // 4 MB per single embedded image
	maxRichTotalImageBytes = 24 << 20 // 24 MB total embedded images per document
)

// RenderOfficeToRichHTML renders a .docx or .pptx file offline into high-fidelity HTML
// in pure Go (~30-150ms, zero external Office COM launch). When redacted is true, all
// paragraphs, headings, tables, and slide notes are cross-run redacted using the global
// dictionary before HTML serialization.
func (s *Service) RenderOfficeToRichHTML(srcPath string, redacted bool) (RichOfficeDoc, error) {
	ext := strings.ToLower(filepath.Ext(srcPath))
	switch ext {
	case ".docx":
		return s.RenderDOCXToRichHTML(srcPath, redacted)
	case ".pptx":
		return s.RenderPPTXToRichHTML(srcPath, redacted)
	default:
		return RichOfficeDoc{}, fmt.Errorf("暂不支持 %s 的极速排版渲染", ext)
	}
}

// RenderFallbackOfficeRichHTML builds a clean HTML document from indexed text when
// the source Office file is exclusively locked on disk by Microsoft Word / PowerPoint.
func (s *Service) RenderFallbackOfficeRichHTML(title, kind, extractedText string, redacted bool) RichOfficeDoc {
	body := extractedText
	hitCount := 0
	if redacted {
		res := s.RedactText(body)
		body = res.RedactedText
		hitCount = res.HitCount
	}
	var b strings.Builder
	b.WriteString(`<div style="margin:0 0 14px 0;padding:8px 12px;border-radius:6px;background:#FFFBEB;border:1px solid #FDE68A;color:#92400E;font-size:12px;">原文件正被外部 Office 程序独占打开，当前基于已索引内容渲染展示。</div>`)
	for _, rawLine := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		escaped := html.EscapeString(line)
		switch {
		case strings.HasPrefix(line, "# "):
			b.WriteString("<h1>" + html.EscapeString(strings.TrimPrefix(line, "# ")) + "</h1>")
		case strings.HasPrefix(line, "## "):
			b.WriteString("<h2>" + html.EscapeString(strings.TrimPrefix(line, "## ")) + "</h2>")
		case strings.HasPrefix(line, "### "):
			b.WriteString("<h3>" + html.EscapeString(strings.TrimPrefix(line, "### ")) + "</h3>")
		default:
			b.WriteString("<p>" + escaped + "</p>")
		}
	}
	return RichOfficeDoc{
		Kind:     kind,
		Title:    title,
		BodyHTML: b.String(),
		HitCount: hitCount,
	}
}

// -----------------------------------------------------------------------------
// Shared OOXML Zip, Rel & Media Helpers
// -----------------------------------------------------------------------------

type ooxmlZipIndex struct {
	files      map[string]*zip.File
	imageBytes int
	imageCount int
	dataCache  map[string]string
}

func newOOXMLZipIndex(zr *zip.Reader) *ooxmlZipIndex {
	idx := &ooxmlZipIndex{
		files:     make(map[string]*zip.File, len(zr.File)),
		dataCache: make(map[string]string),
	}
	for _, f := range zr.File {
		norm := strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "/"))
		idx.files[norm] = f
	}
	return idx
}

func (z *ooxmlZipIndex) readFile(name string) ([]byte, bool) {
	norm := strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(name, "\\", "/"), "/"))
	f, ok := z.files[norm]
	if !ok {
		return nil, false
	}
	rc, err := f.Open()
	if err != nil {
		return nil, false
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, 32<<20))
	if err != nil {
		return nil, false
	}
	return raw, true
}

type ooxmlRel struct {
	Target     string
	Type       string
	TargetMode string
}

func (z *ooxmlZipIndex) parseRels(relsPath string) map[string]ooxmlRel {
	raw, ok := z.readFile(relsPath)
	if !ok {
		return nil
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	rels := make(map[string]ooxmlRel)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "Relationship" {
			var id, target, typ, mode string
			for _, a := range se.Attr {
				switch a.Name.Local {
				case "Id":
					id = a.Value
				case "Target":
					target = a.Value
				case "Type":
					typ = a.Value
				case "TargetMode":
					mode = a.Value
				}
			}
			if id != "" && target != "" {
				rels[id] = ooxmlRel{Target: target, Type: typ, TargetMode: mode}
			}
		}
	}
	return rels
}

func resolveOOXMLTarget(baseDir, target string) string {
	target = strings.ReplaceAll(strings.TrimSpace(target), "\\", "/")
	if strings.HasPrefix(target, "/") {
		return strings.TrimPrefix(path.Clean(target), "/")
	}
	return strings.TrimPrefix(path.Clean(path.Join(baseDir, target)), "/")
}

func (z *ooxmlZipIndex) imageDataURI(zipPath string) (string, bool) {
	norm := strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(zipPath, "\\", "/"), "/"))
	if cached, ok := z.dataCache[norm]; ok {
		return cached, cached != ""
	}
	ext := strings.ToLower(path.Ext(norm))
	var mime string
	switch ext {
	case ".png":
		mime = "image/png"
	case ".jpg", ".jpeg":
		mime = "image/jpeg"
	case ".gif":
		mime = "image/gif"
	case ".webp":
		mime = "image/webp"
	case ".bmp":
		mime = "image/bmp"
	case ".svg":
		mime = "image/svg+xml"
	default:
		z.dataCache[norm] = ""
		return "", false
	}
	if z.imageBytes >= maxRichTotalImageBytes {
		z.dataCache[norm] = ""
		return "", false
	}
	f, ok := z.files[norm]
	if !ok {
		z.dataCache[norm] = ""
		return "", false
	}
	if f.UncompressedSize64 > maxRichImageBytes {
		z.dataCache[norm] = ""
		return "", false
	}
	rc, err := f.Open()
	if err != nil {
		z.dataCache[norm] = ""
		return "", false
	}
	raw, err := io.ReadAll(io.LimitReader(rc, maxRichImageBytes+1))
	_ = rc.Close()
	if err != nil || len(raw) == 0 || len(raw) > maxRichImageBytes {
		z.dataCache[norm] = ""
		return "", false
	}
	if z.imageBytes+len(raw) > maxRichTotalImageBytes {
		z.dataCache[norm] = ""
		return "", false
	}
	z.imageBytes += len(raw)
	z.imageCount++
	uri := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)
	z.dataCache[norm] = uri
	return uri, true
}

func isValidHexColor(v string) bool {
	v = strings.TrimPrefix(strings.TrimSpace(v), "#")
	if len(v) != 6 {
		return false
	}
	for i := 0; i < 6; i++ {
		c := v[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func highlightColorCSS(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "yellow":
		return "#FEF08A"
	case "green":
		return "#BBF7D0"
	case "cyan":
		return "#A5F3FC"
	case "magenta":
		return "#F5D0FE"
	case "blue":
		return "#BFDBFE"
	case "red":
		return "#FECACA"
	case "lightgray", "light_gray":
		return "#E7E5E4"
	case "darkgray", "dark_gray":
		return "#D6D3D1"
	case "darkyellow":
		return "#FDE68A"
	default:
		return ""
	}
}

func attrVal(attrs []xml.Attr, local string) string {
	for _, a := range attrs {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

func attrBoolOn(attrs []xml.Attr) bool {
	v := strings.ToLower(strings.TrimSpace(attrVal(attrs, "val")))
	return v == "" || v == "1" || v == "true" || v == "on"
}

func skipXMLElement(dec *xml.Decoder) {
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		switch tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		}
	}
}

// -----------------------------------------------------------------------------
// DOCX -> Rich HTML Renderer
// -----------------------------------------------------------------------------

type docxStyleInfo struct {
	ID         string
	Name       string
	BasedOn    string
	OutlineLvl int // 0..5 if set, else -1
	Bold       bool
	Italic     bool
	Color      string
	FontSizePt float64
}

func parseDOCXStyles(raw []byte) map[string]docxStyleInfo {
	styles := make(map[string]docxStyleInfo)
	if len(raw) == 0 {
		return styles
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	inStyle := false
	inPPr := false
	inRPr := false
	var cur docxStyleInfo
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "style":
				inStyle = true
				inPPr = false
				inRPr = false
				cur = docxStyleInfo{ID: attrVal(t.Attr, "styleId"), OutlineLvl: -1}
			case "name":
				if inStyle {
					cur.Name = attrVal(t.Attr, "val")
				}
			case "basedOn":
				if inStyle {
					cur.BasedOn = attrVal(t.Attr, "val")
				}
			case "pPr":
				if inStyle {
					inPPr = true
				}
			case "rPr":
				if inStyle {
					inRPr = true
				}
			case "outlineLvl":
				if inStyle && inPPr {
					if n, err := strconv.Atoi(attrVal(t.Attr, "val")); err == nil && n >= 0 && n <= 5 {
						cur.OutlineLvl = n
					}
				}
			case "b":
				if inStyle && inRPr {
					cur.Bold = attrBoolOn(t.Attr)
				}
			case "i":
				if inStyle && inRPr {
					cur.Italic = attrBoolOn(t.Attr)
				}
			case "color":
				if inStyle && inRPr {
					if v := attrVal(t.Attr, "val"); isValidHexColor(v) {
						cur.Color = "#" + v
					}
				}
			case "sz":
				if inStyle && inRPr {
					if hp, err := strconv.ParseFloat(attrVal(t.Attr, "val"), 64); err == nil && hp > 0 {
						cur.FontSizePt = hp / 2.0
					}
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "pPr":
				inPPr = false
			case "rPr":
				inRPr = false
			case "style":
				if inStyle && cur.ID != "" {
					styles[cur.ID] = cur
				}
				inStyle = false
			}
		}
	}
	return styles
}

func resolveDOCXStyleHeading(styles map[string]docxStyleInfo, styleID string) int {
	if styleID == "" {
		return 0
	}
	if lvl := docxHeadingLevel(styleID); lvl > 0 {
		return lvl
	}
	visited := make(map[string]bool)
	curID := styleID
	for depth := 0; depth < 6 && curID != "" && !visited[curID]; depth++ {
		visited[curID] = true
		st, ok := styles[curID]
		if !ok {
			break
		}
		if lvl := docxHeadingLevel(st.Name); lvl > 0 {
			return lvl
		}
		if st.OutlineLvl >= 0 && st.OutlineLvl <= 5 {
			return st.OutlineLvl + 1
		}
		curID = st.BasedOn
	}
	return 0
}

// parseDOCXNumbering returns map[numId]map[ilvl]isOrdered.
func parseDOCXNumbering(raw []byte) map[string]map[int]bool {
	out := make(map[string]map[int]bool)
	if len(raw) == 0 {
		return out
	}
	abstract := make(map[string]map[int]bool)
	numToAbstract := make(map[string]string)

	dec := xml.NewDecoder(bytes.NewReader(raw))
	curAbs := ""
	curLvl := -1
	curNum := ""
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "abstractNum":
				curAbs = attrVal(t.Attr, "abstractNumId")
				if curAbs != "" {
					abstract[curAbs] = make(map[int]bool)
				}
			case "lvl":
				if curAbs != "" {
					if n, err := strconv.Atoi(attrVal(t.Attr, "ilvl")); err == nil {
						curLvl = n
					}
				}
			case "numFmt":
				if curAbs != "" && curLvl >= 0 {
					v := strings.ToLower(strings.TrimSpace(attrVal(t.Attr, "val")))
					abstract[curAbs][curLvl] = v != "" && v != "bullet" && v != "none"
				}
			case "num":
				curNum = attrVal(t.Attr, "numId")
			case "abstractNumId":
				if curNum != "" {
					numToAbstract[curNum] = attrVal(t.Attr, "val")
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "abstractNum":
				curAbs = ""
				curLvl = -1
			case "lvl":
				curLvl = -1
			case "num":
				curNum = ""
			}
		}
	}
	for numID, absID := range numToAbstract {
		if lvls, ok := abstract[absID]; ok {
			out[numID] = lvls
		}
	}
	return out
}

type richRunPiece struct {
	kind       string // "text" | "br" | "pagebreak" | "tab" | "img" | "img_unsupported"
	text       string
	bold       bool
	italic     bool
	underline  bool
	strike     bool
	code       bool
	color      string
	bgColor    string
	fontSizePt float64
	vertAlign  string // "superscript" | "subscript"
	href       string
	imgURI     string
	imgWidthPx int
	fullStart  int
	fullEnd    int
}

type richParagraph struct {
	styleID     string
	outlineLvl  int // 0..5 or -1
	align       string
	numID       string
	numLvl      int
	indentPx    int
	firstLinePx int
	shdFill     string
	bottomRule  bool
	pieces      []richRunPiece
}

type richTableCell struct {
	colSpan    int
	vMerge     string // "" | "restart" | "continue"
	rowSpan    int
	omit       bool
	bgColor    string
	blocks     []richBlock
}

type richTableRow struct {
	isHeader bool
	cells    []*richTableCell
}

type richTable struct {
	rows []*richTableRow
}

type richBlock struct {
	para  *richParagraph
	table *richTable
}

func (s *Service) RenderDOCXToRichHTML(srcPath string, redacted bool) (RichOfficeDoc, error) {
	zr, closer, err := openZipSharedRead(srcPath)
	if err != nil {
		return RichOfficeDoc{}, fmt.Errorf("打开 Word 文档失败: %w", err)
	}
	defer closer.Close()

	zidx := newOOXMLZipIndex(zr)
	docXML, ok := zidx.readFile("word/document.xml")
	if !ok {
		return RichOfficeDoc{}, errors.New("未找到 word/document.xml")
	}
	stylesRaw, _ := zidx.readFile("word/styles.xml")
	styles := parseDOCXStyles(stylesRaw)
	numRaw, _ := zidx.readFile("word/numbering.xml")
	numbering := parseDOCXNumbering(numRaw)
	rels := zidx.parseRels("word/_rels/document.xml.rels")

	blocks := parseDOCXBody(docXML, zidx, rels)

	var body strings.Builder
	var toc []RichOfficeHeading
	totalHits := 0
	headingSeq := 0

	var renderBlocks func(list []richBlock, inTable bool, out *strings.Builder)
	renderBlocks = func(list []richBlock, inTable bool, out *strings.Builder) {
		i := 0
		for i < len(list) {
			blk := list[i]
			if blk.table != nil {
				hdrRow, colCats := s.detectRichTableSensitiveCols(blk.table, redacted)
				out.WriteString(`<div class="fc-tbl-wrap"><table class="fc-tbl">`)
				for rIdx, tr := range blk.table.rows {
					kvCat := RedactionCategory("")
					if redacted && len(tr.cells) == 2 && (hdrRow < 0 || rIdx > hdrRow) {
						kvCat = s.classifyAllowedSensitiveHeader(richCellPlainText(tr.cells[0]))
					}
					out.WriteString("<tr>")
					for cIdx, tc := range tr.cells {
						if tc.omit {
							continue
						}
						tag := "td"
						if tr.isHeader {
							tag = "th"
						}
						out.WriteString("<" + tag)
						if tc.colSpan > 1 {
							fmt.Fprintf(out, ` colspan="%d"`, tc.colSpan)
						}
						if tc.rowSpan > 1 {
							fmt.Fprintf(out, ` rowspan="%d"`, tc.rowSpan)
						}
						if tc.bgColor != "" {
							fmt.Fprintf(out, ` style="background:%s;"`, tc.bgColor)
						}
						out.WriteString(">")
						forceCat := RedactionCategory("")
						if redacted && !tr.isHeader {
							if hdrRow >= 0 && rIdx > hdrRow {
								forceCat = colCats[cIdx]
							}
							if forceCat == "" && cIdx == 1 && kvCat != "" {
								forceCat = kvCat
							}
						}
						if len(tc.blocks) == 0 {
							out.WriteString("&nbsp;")
						} else if forceCat != "" && s != nil {
							if redCell, changed := s.redactor.RedactForcedCell(richCellPlainText(tc), forceCat); changed {
								totalHits++
								fmt.Fprintf(out, `<p>%s</p>`, html.EscapeString(redCell))
							} else {
								renderBlocks(tc.blocks, true, out)
							}
						} else {
							renderBlocks(tc.blocks, true, out)
						}
						out.WriteString("</" + tag + ">")
					}
					out.WriteString("</tr>")
				}
				out.WriteString("</table></div>\n")
				i++
				continue
			}

			p := blk.para
			if p == nil {
				i++
				continue
			}

			// Group consecutive list paragraphs sharing ordered/unordered type.
			if p.numID != "" && p.numID != "0" && !inTable {
				ordered := numbering[p.numID][p.numLvl]
				listTag := "ul"
				if ordered {
					listTag = "ol"
				}
				out.WriteString("<" + listTag + ` class="fc-list">`)
				for i < len(list) && list[i].para != nil && list[i].para.numID != "" && list[i].para.numID != "0" {
					curP := list[i].para
					curOrdered := numbering[curP.numID][curP.numLvl]
					if curOrdered != ordered {
						break
					}
					innerHTML, plainText, hits := s.renderParagraphInnerHTML(curP, redacted)
					totalHits += hits
					if strings.TrimSpace(plainText) != "" || strings.Contains(innerHTML, "<img") {
						styleAttr := ""
						if curP.numLvl > 0 {
							indent := curP.numLvl * 20
							if indent > 100 {
								indent = 100
							}
							styleAttr = fmt.Sprintf(` style="margin-left:%dpx;"`, indent)
						}
						fmt.Fprintf(out, "<li%s>%s</li>", styleAttr, innerHTML)
					}
					i++
				}
				out.WriteString("</" + listTag + ">\n")
				continue
			}

			innerHTML, plainText, hits := s.renderParagraphInnerHTML(p, redacted)
			totalHits += hits
			trimmed := strings.TrimSpace(plainText)
			hasVisual := strings.Contains(innerHTML, "<img") || strings.Contains(innerHTML, "fc-page-break") || strings.Contains(innerHTML, "fc-img-ph")
			if trimmed == "" && !hasVisual {
				if p.bottomRule {
					out.WriteString(`<hr class="fc-rule"/>` + "\n")
				} else if !inTable {
					out.WriteString(`<p class="fc-empty"></p>` + "\n")
				}
				i++
				continue
			}

			hLevel := 0
			if !inTable {
				hLevel = resolveDOCXStyleHeading(styles, p.styleID)
				if hLevel == 0 && p.outlineLvl >= 0 && p.outlineLvl <= 5 && len([]rune(trimmed)) <= 120 {
					hLevel = p.outlineLvl + 1
				}
			}
			if hLevel > 6 {
				hLevel = 6
			}

			var css []string
			switch p.align {
			case "center":
				css = append(css, "text-align:center")
			case "right":
				css = append(css, "text-align:right")
			case "both", "justify":
				css = append(css, "text-align:justify")
			}
			if !inTable && hLevel == 0 {
				if p.indentPx > 0 {
					ind := p.indentPx
					if ind > 120 {
						ind = 120
					}
					css = append(css, fmt.Sprintf("margin-left:%dpx", ind))
				}
				if p.firstLinePx > 0 && p.firstLinePx <= 80 {
					css = append(css, fmt.Sprintf("text-indent:%dpx", p.firstLinePx))
				}
			}
			if p.shdFill != "" {
				css = append(css, "background:"+p.shdFill, "padding:6px 10px", "border-radius:4px")
			}
			if p.bottomRule {
				css = append(css, "border-bottom:1px solid #D6D3D1", "padding-bottom:6px")
			}
			styleStr := ""
			if len(css) > 0 {
				styleStr = ` style="` + strings.Join(css, ";") + `"`
			}

			if hLevel > 0 && trimmed != "" {
				id := fmt.Sprintf("h-%d", headingSeq)
				headingSeq++
				toc = append(toc, RichOfficeHeading{ID: id, Level: hLevel, Title: clipRunes(trimmed, 80)})
				fmt.Fprintf(out, `<h%d id="%s"%s>%s</h%d>`+"\n", hLevel, id, styleStr, innerHTML, hLevel)
			} else {
				fmt.Fprintf(out, `<p%s>%s</p>`+"\n", styleStr, innerHTML)
			}
			i++
		}
	}

	renderBlocks(blocks, false, &body)

	return RichOfficeDoc{
		Kind:       "word",
		Title:      filepath.Base(srcPath),
		BodyHTML:   body.String(),
		TOC:        toc,
		HitCount:   totalHits,
		ImageCount: zidx.imageCount,
	}, nil
}

func (s *Service) classifyAllowedSensitiveHeader(header string) RedactionCategory {
	if s == nil {
		return ""
	}
	cat, ok := ClassifySensitiveColumnHeader(header)
	if !ok {
		return ""
	}
	rules := s.BuiltInRules()
	switch cat {
	case CatSecret:
		if rules.Secret {
			return cat
		}
	case CatIDCard:
		if rules.IDCard {
			return cat
		}
	case CatPhone:
		if rules.Phone {
			return cat
		}
	}
	return ""
}

func richCellPlainText(tc *richTableCell) string {
	if tc == nil {
		return ""
	}
	var b strings.Builder
	for _, blk := range tc.blocks {
		if blk.para == nil {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		for _, pc := range blk.para.pieces {
			if pc.kind == "text" {
				b.WriteString(pc.text)
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func (s *Service) detectRichTableSensitiveCols(tbl *richTable, redacted bool) (int, map[int]RedactionCategory) {
	if !redacted || s == nil || tbl == nil || len(tbl.rows) < 2 {
		return -1, nil
	}
	maxProbe := len(tbl.rows)
	if maxProbe > 3 {
		maxProbe = 3
	}
	for r := 0; r < maxProbe; r++ {
		found := make(map[int]RedactionCategory)
		for c, tc := range tbl.rows[r].cells {
			if cat := s.classifyAllowedSensitiveHeader(richCellPlainText(tc)); cat != "" {
				found[c] = cat
			}
		}
		if len(found) > 0 && !(len(tbl.rows[r].cells) == 2 && found[0] != "" && ClassifySensitiveColumnHeaderIsValue(richCellPlainText(tbl.rows[r].cells[1]))) {
			return r, found
		}
	}
	return -1, nil
}

func (s *Service) renderParagraphInnerHTML(p *richParagraph, redacted bool) (string, string, int) {
	// Concatenate all text pieces for cross-run redaction.
	var full strings.Builder
	for i := range p.pieces {
		if p.pieces[i].kind == "text" {
			p.pieces[i].fullStart = full.Len()
			full.WriteString(p.pieces[i].text)
			p.pieces[i].fullEnd = full.Len()
		}
	}
	fullText := full.String()
	var spans []RedactionSpan
	hitCount := 0
	displayPlain := fullText
	if redacted && fullText != "" && s != nil {
		res := s.RedactText(fullText)
		spans = res.Spans
		hitCount = res.HitCount
		displayPlain = res.RedactedText
	}

	var out strings.Builder
	for _, pc := range p.pieces {
		switch pc.kind {
		case "pagebreak":
			out.WriteString(`<hr class="fc-page-break"/>`)
		case "br":
			out.WriteString("<br/>")
		case "tab":
			out.WriteString(`<span class="fc-tab">&emsp;</span>`)
		case "img":
			if pc.imgURI != "" {
				wAttr := ""
				if pc.imgWidthPx > 24 && pc.imgWidthPx < 740 {
					wAttr = fmt.Sprintf(` style="max-width:%dpx;"`, pc.imgWidthPx)
				}
				fmt.Fprintf(&out, `<img class="fc-img" src="%s"%s alt=""/>`, pc.imgURI, wAttr)
			}
		case "img_unsupported":
			out.WriteString(`<span class="fc-img-ph">[内嵌矢量图]</span>`)
		case "text":
			txt := pc.text
			if len(spans) > 0 {
				txt, _ = applySpansToRun(txt, pc.fullStart, pc.fullEnd, spans)
			}
			if txt == "" {
				continue
			}
			escaped := html.EscapeString(txt)
			escaped = strings.ReplaceAll(escaped, "  ", " &nbsp;")

			var styles []string
			if pc.color != "" && !strings.EqualFold(pc.color, "#000000") && !strings.EqualFold(pc.color, "#000") {
				styles = append(styles, "color:"+pc.color)
			}
			if pc.bgColor != "" {
				styles = append(styles, "background:"+pc.bgColor, "padding:0 2px", "border-radius:2px")
			}
			if pc.fontSizePt >= 8 && pc.fontSizePt <= 36 && (pc.fontSizePt < 10 || pc.fontSizePt > 12.5) {
				styles = append(styles, fmt.Sprintf("font-size:%.1fpt", pc.fontSizePt))
			}

			frag := escaped
			if pc.code {
				frag = "<code>" + frag + "</code>"
			}
			if pc.bold {
				frag = "<strong>" + frag + "</strong>"
			}
			if pc.italic {
				frag = "<em>" + frag + "</em>"
			}
			if pc.underline {
				frag = "<u>" + frag + "</u>"
			}
			if pc.strike {
				frag = "<s>" + frag + "</s>"
			}
			if pc.vertAlign == "superscript" {
				frag = "<sup>" + frag + "</sup>"
			} else if pc.vertAlign == "subscript" {
				frag = "<sub>" + frag + "</sub>"
			}
			if len(styles) > 0 {
				frag = `<span style="` + strings.Join(styles, ";") + `">` + frag + `</span>`
			}
			if pc.href != "" {
				safeHref := pc.href
				if redacted && s != nil {
					safeHref = s.RedactText(safeHref).RedactedText
				}
				frag = fmt.Sprintf(`<a class="fc-link" href="%s" target="_blank" rel="noopener">%s</a>`, html.EscapeString(safeHref), frag)
			}
			out.WriteString(frag)
		}
	}
	return out.String(), displayPlain, hitCount
}

func parseDOCXBody(raw []byte, zidx *ooxmlZipIndex, rels map[string]ooxmlRel) []richBlock {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "body" {
			return parseDOCXContainerBlocks(dec, "body", zidx, rels)
		}
	}
}

func parseDOCXContainerBlocks(dec *xml.Decoder, endTag string, zidx *ooxmlZipIndex, rels map[string]ooxmlRel) []richBlock {
	var blocks []richBlock
	for {
		tok, err := dec.Token()
		if err != nil {
			return blocks
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "p":
				p := parseDOCXParagraph(dec, zidx, rels)
				blocks = append(blocks, richBlock{para: p})
			case "tbl":
				tbl := parseDOCXTable(dec, zidx, rels)
				if tbl != nil && len(tbl.rows) > 0 {
					blocks = append(blocks, richBlock{table: tbl})
				}
			case "sdt":
				// Structured document tags (e.g. TOC / cover content controls): descend into sdtContent.
				continue
			case "sdtContent":
				sub := parseDOCXContainerBlocks(dec, "sdtContent", zidx, rels)
				blocks = append(blocks, sub...)
			case "Fallback", "sectPr", "bookmarkStart", "bookmarkEnd":
				skipXMLElement(dec)
			default:
				skipXMLElement(dec)
			}
		case xml.EndElement:
			if t.Name.Local == endTag {
				return blocks
			}
		}
	}
}

func parseDOCXParagraph(dec *xml.Decoder, zidx *ooxmlZipIndex, rels map[string]ooxmlRel) *richParagraph {
	p := &richParagraph{outlineLvl: -1}
	for {
		tok, err := dec.Token()
		if err != nil {
			return p
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "pPr":
				parseDOCXParagraphProps(dec, p)
			case "r":
				pcs := parseDOCXRun(dec, "", zidx, rels)
				p.pieces = append(p.pieces, pcs...)
			case "hyperlink":
				href := ""
				if rid := attrVal(t.Attr, "id"); rid != "" && rels != nil {
					if rel, ok := rels[rid]; ok && strings.EqualFold(rel.TargetMode, "External") {
						href = rel.Target
					}
				}
				pcs := parseDOCXHyperlinkRuns(dec, href, zidx, rels)
				p.pieces = append(p.pieces, pcs...)
			case "fldSimple", "ins", "smartTag", "sdtContent":
				// Inline wrappers containing <w:r>
				pcs := parseDOCXInlineWrapper(dec, t.Name.Local, zidx, rels)
				p.pieces = append(p.pieces, pcs...)
			case "sdt":
				continue
			case "sdtPr", "sdtEndPr", "del", "Fallback", "bookmarkStart", "bookmarkEnd", "proofErr", "commentRangeStart", "commentRangeEnd":
				skipXMLElement(dec)
			default:
				skipXMLElement(dec)
			}
		case xml.EndElement:
			if t.Name.Local == "p" {
				return p
			}
		}
	}
}

func parseDOCXParagraphProps(dec *xml.Decoder, p *richParagraph) {
	inNumPr := false
	inPBdr := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "pStyle":
				p.styleID = attrVal(t.Attr, "val")
			case "outlineLvl":
				if n, err := strconv.Atoi(attrVal(t.Attr, "val")); err == nil && n >= 0 && n <= 5 {
					p.outlineLvl = n
				}
			case "jc":
				p.align = strings.ToLower(attrVal(t.Attr, "val"))
			case "numPr":
				inNumPr = true
			case "numId":
				if inNumPr {
					p.numID = attrVal(t.Attr, "val")
				}
			case "ilvl":
				if inNumPr {
					if n, err := strconv.Atoi(attrVal(t.Attr, "val")); err == nil && n >= 0 {
						p.numLvl = n
					}
				}
			case "ind":
				if v, err := strconv.Atoi(attrVal(t.Attr, "left")); err == nil && v > 0 {
					p.indentPx = v / 15 // twips -> px (~20 twips/pt, ~15 twips/px)
				}
				if v, err := strconv.Atoi(attrVal(t.Attr, "firstLine")); err == nil && v > 0 {
					p.firstLinePx = v / 15
				}
			case "shd":
				if fill := attrVal(t.Attr, "fill"); isValidHexColor(fill) && !strings.EqualFold(fill, "FFFFFF") {
					p.shdFill = "#" + fill
				}
			case "pBdr":
				inPBdr = true
			case "bottom":
				if inPBdr {
					v := strings.ToLower(attrVal(t.Attr, "val"))
					if v != "" && v != "none" && v != "nil" {
						p.bottomRule = true
					}
				}
			case "rPr":
				skipXMLElement(dec)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "numPr":
				inNumPr = false
			case "pBdr":
				inPBdr = false
			case "pPr":
				return
			}
		}
	}
}

func parseDOCXHyperlinkRuns(dec *xml.Decoder, href string, zidx *ooxmlZipIndex, rels map[string]ooxmlRel) []richRunPiece {
	var out []richRunPiece
	for {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "r" {
				out = append(out, parseDOCXRun(dec, href, zidx, rels)...)
			} else {
				skipXMLElement(dec)
			}
		case xml.EndElement:
			if t.Name.Local == "hyperlink" {
				return out
			}
		}
	}
}

func parseDOCXInlineWrapper(dec *xml.Decoder, endTag string, zidx *ooxmlZipIndex, rels map[string]ooxmlRel) []richRunPiece {
	var out []richRunPiece
	for {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "r" {
				out = append(out, parseDOCXRun(dec, "", zidx, rels)...)
			} else if t.Name.Local == "hyperlink" {
				href := ""
				if rid := attrVal(t.Attr, "id"); rid != "" && rels != nil {
					if rel, ok := rels[rid]; ok && strings.EqualFold(rel.TargetMode, "External") {
						href = rel.Target
					}
				}
				out = append(out, parseDOCXHyperlinkRuns(dec, href, zidx, rels)...)
			} else {
				skipXMLElement(dec)
			}
		case xml.EndElement:
			if t.Name.Local == endTag {
				return out
			}
		}
	}
}

func parseDOCXRun(dec *xml.Decoder, href string, zidx *ooxmlZipIndex, rels map[string]ooxmlRel) []richRunPiece {
	base := richRunPiece{kind: "text", href: href}
	var out []richRunPiece
	inRPr := false
	inT := false
	var textBuf strings.Builder

	flushText := func() {
		if textBuf.Len() > 0 {
			pc := base
			pc.text = textBuf.String()
			out = append(out, pc)
			textBuf.Reset()
		}
	}

	for {
		tok, err := dec.Token()
		if err != nil {
			flushText()
			return out
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "rPr":
				inRPr = true
			case "b":
				if inRPr {
					base.bold = attrBoolOn(t.Attr)
				}
			case "i":
				if inRPr {
					base.italic = attrBoolOn(t.Attr)
				}
			case "u":
				if inRPr {
					v := strings.ToLower(attrVal(t.Attr, "val"))
					base.underline = v != "none"
				}
			case "strike", "dstrike":
				if inRPr {
					base.strike = attrBoolOn(t.Attr)
				}
			case "color":
				if inRPr {
					if v := attrVal(t.Attr, "val"); isValidHexColor(v) {
						base.color = "#" + v
					}
				}
			case "highlight":
				if inRPr {
					if css := highlightColorCSS(attrVal(t.Attr, "val")); css != "" {
						base.bgColor = css
					}
				}
			case "shd":
				if inRPr {
					if fill := attrVal(t.Attr, "fill"); isValidHexColor(fill) && !strings.EqualFold(fill, "FFFFFF") {
						base.bgColor = "#" + fill
					}
				}
			case "sz":
				if inRPr {
					if hp, err := strconv.ParseFloat(attrVal(t.Attr, "val"), 64); err == nil && hp > 0 {
						base.fontSizePt = hp / 2.0
					}
				}
			case "rFonts":
				if inRPr {
					f := strings.ToLower(attrVal(t.Attr, "ascii") + " " + attrVal(t.Attr, "hAnsi"))
					if strings.Contains(f, "consolas") || strings.Contains(f, "courier") || strings.Contains(f, "mono") || strings.Contains(f, "menlo") {
						base.code = true
					}
				}
			case "vertAlign":
				if inRPr {
					base.vertAlign = strings.ToLower(attrVal(t.Attr, "val"))
				}
			case "t":
				if !inRPr {
					inT = true
				}
			case "tab":
				if !inRPr {
					flushText()
					out = append(out, richRunPiece{kind: "tab"})
				}
			case "br":
				if !inRPr {
					flushText()
					if strings.EqualFold(attrVal(t.Attr, "type"), "page") {
						out = append(out, richRunPiece{kind: "pagebreak"})
					} else {
						out = append(out, richRunPiece{kind: "br"})
					}
				}
			case "drawing", "pict":
				if !inRPr {
					flushText()
					imgPieces := parseDOCXDrawingImages(dec, t.Name.Local, zidx, rels)
					out = append(out, imgPieces...)
				} else {
					skipXMLElement(dec)
				}
			case "instrText", "delText", "Fallback", "fldChar", "footnoteReference", "endnoteReference", "commentReference":
				skipXMLElement(dec)
			}
		case xml.CharData:
			if inT && !inRPr {
				textBuf.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "rPr":
				inRPr = false
			case "t":
				inT = false
			case "r":
				flushText()
				return out
			}
		}
	}
}

func parseDOCXDrawingImages(dec *xml.Decoder, endTag string, zidx *ooxmlZipIndex, rels map[string]ooxmlRel) []richRunPiece {
	var out []richRunPiece
	widthPx := 0
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "Fallback":
				skipXMLElement(dec)
				depth--
			case "extent":
				if cx, err := strconv.ParseInt(attrVal(t.Attr, "cx"), 10, 64); err == nil && cx > 0 {
					px := int(cx / 9525)
					if px > widthPx {
						widthPx = px
					}
				}
			case "blip":
				rid := attrVal(t.Attr, "embed")
				if rid == "" {
					rid = attrVal(t.Attr, "link")
				}
				if rid != "" && rels != nil {
					if rel, ok := rels[rid]; ok && !strings.EqualFold(rel.TargetMode, "External") {
						zipTarget := resolveOOXMLTarget("word", rel.Target)
						if uri, ok := zidx.imageDataURI(zipTarget); ok {
							out = append(out, richRunPiece{kind: "img", imgURI: uri, imgWidthPx: widthPx})
						} else {
							out = append(out, richRunPiece{kind: "img_unsupported"})
						}
					}
				}
			case "imagedata":
				if rid := attrVal(t.Attr, "id"); rid != "" && rels != nil {
					if rel, ok := rels[rid]; ok && !strings.EqualFold(rel.TargetMode, "External") {
						zipTarget := resolveOOXMLTarget("word", rel.Target)
						if uri, ok := zidx.imageDataURI(zipTarget); ok {
							out = append(out, richRunPiece{kind: "img", imgURI: uri, imgWidthPx: widthPx})
						} else {
							out = append(out, richRunPiece{kind: "img_unsupported"})
						}
					}
				}
			}
		case xml.EndElement:
			depth--
			if depth == 0 && t.Name.Local == endTag {
				return out
			}
		}
	}
	return out
}

func parseDOCXTable(dec *xml.Decoder, zidx *ooxmlZipIndex, rels map[string]ooxmlRel) *richTable {
	tbl := &richTable{}
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "tr":
				row := parseDOCXTableRow(dec, zidx, rels)
				if row != nil && len(row.cells) > 0 {
					tbl.rows = append(tbl.rows, row)
				}
			default:
				skipXMLElement(dec)
			}
		case xml.EndElement:
			if t.Name.Local == "tbl" {
				resolveTableVerticalMerges(tbl)
				return tbl
			}
		}
	}
	resolveTableVerticalMerges(tbl)
	return tbl
}

func parseDOCXTableRow(dec *xml.Decoder, zidx *ooxmlZipIndex, rels map[string]ooxmlRel) *richTableRow {
	row := &richTableRow{}
	for {
		tok, err := dec.Token()
		if err != nil {
			return row
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "trPr":
				row.isHeader = parseDOCXRowPropsHeader(dec)
			case "tc":
				cell := parseDOCXTableCell(dec, zidx, rels)
				row.cells = append(row.cells, cell)
			default:
				skipXMLElement(dec)
			}
		case xml.EndElement:
			if t.Name.Local == "tr" {
				return row
			}
		}
	}
}

func parseDOCXRowPropsHeader(dec *xml.Decoder) bool {
	isHdr := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return isHdr
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "tblHeader" {
				isHdr = attrBoolOn(t.Attr)
			}
			skipXMLElement(dec)
		case xml.EndElement:
			if t.Name.Local == "trPr" {
				return isHdr
			}
		}
	}
}

func parseDOCXTableCell(dec *xml.Decoder, zidx *ooxmlZipIndex, rels map[string]ooxmlRel) *richTableCell {
	cell := &richTableCell{colSpan: 1, rowSpan: 1}
	for {
		tok, err := dec.Token()
		if err != nil {
			return cell
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "tcPr":
				parseDOCXCellProps(dec, cell)
			case "p":
				p := parseDOCXParagraph(dec, zidx, rels)
				cell.blocks = append(cell.blocks, richBlock{para: p})
			case "tbl":
				sub := parseDOCXTable(dec, zidx, rels)
				if sub != nil && len(sub.rows) > 0 {
					cell.blocks = append(cell.blocks, richBlock{table: sub})
				}
			default:
				skipXMLElement(dec)
			}
		case xml.EndElement:
			if t.Name.Local == "tc" {
				return cell
			}
		}
	}
}

func parseDOCXCellProps(dec *xml.Decoder, cell *richTableCell) {
	for {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "gridSpan":
				if n, err := strconv.Atoi(attrVal(t.Attr, "val")); err == nil && n > 1 {
					cell.colSpan = n
				}
			case "vMerge":
				v := strings.ToLower(strings.TrimSpace(attrVal(t.Attr, "val")))
				if v == "restart" {
					cell.vMerge = "restart"
				} else {
					cell.vMerge = "continue"
				}
			case "shd":
				if fill := attrVal(t.Attr, "fill"); isValidHexColor(fill) && !strings.EqualFold(fill, "FFFFFF") {
					cell.bgColor = "#" + fill
				}
			}
			skipXMLElement(dec)
		case xml.EndElement:
			if t.Name.Local == "tcPr" {
				return
			}
		}
	}
}

func resolveTableVerticalMerges(tbl *richTable) {
	if tbl == nil || len(tbl.rows) == 0 {
		return
	}
	activeTop := make(map[int]*richTableCell)
	for _, row := range tbl.rows {
		col := 0
		for _, cell := range row.cells {
			span := cell.colSpan
			if span < 1 {
				span = 1
			}
			if cell.vMerge == "continue" {
				if top := activeTop[col]; top != nil {
					top.rowSpan++
					cell.omit = true
				}
			} else if cell.vMerge == "restart" {
				for c := col; c < col+span; c++ {
					activeTop[c] = cell
				}
			} else {
				for c := col; c < col+span; c++ {
					delete(activeTop, c)
				}
			}
			col += span
		}
	}
}

// -----------------------------------------------------------------------------
// PPTX -> Rich HTML Renderer
// -----------------------------------------------------------------------------

func (s *Service) RenderPPTXToRichHTML(srcPath string, redacted bool) (RichOfficeDoc, error) {
	zr, closer, err := openZipSharedRead(srcPath)
	if err != nil {
		return RichOfficeDoc{}, fmt.Errorf("打开 PPT 文档失败: %w", err)
	}
	defer closer.Close()

	zidx := newOOXMLZipIndex(zr)
	slidePaths := resolvePPTXSlidePaths(zidx)
	if len(slidePaths) == 0 {
		return RichOfficeDoc{}, errors.New("未在 PPTX 中找到幻灯片")
	}

	var body strings.Builder
	var toc []RichOfficeHeading
	totalHits := 0

	for idx, slidePath := range slidePaths {
		raw, ok := zidx.readFile(slidePath)
		if !ok {
			continue
		}
		slideDir := path.Dir(slidePath)
		slideBase := path.Base(slidePath)
		slideRels := zidx.parseRels(path.Join(slideDir, "_rels", slideBase+".rels"))

		title, contentHTML, hits := s.renderPPTXSlideContent(raw, slideDir, slideRels, zidx, redacted)
		totalHits += hits

		// Optional speaker notes
		notesHTML := ""
		for _, rel := range slideRels {
			if strings.Contains(strings.ToLower(rel.Type), "notesslide") {
				notePath := resolveOOXMLTarget(slideDir, rel.Target)
				if noteRaw, ok := zidx.readFile(notePath); ok {
					nt, nHits := s.extractPPTXNotesText(noteRaw, redacted)
					totalHits += nHits
					if nt != "" {
						notesHTML = fmt.Sprintf(`<div class="fc-slide-notes"><strong>演讲者备注：</strong>%s</div>`, html.EscapeString(nt))
					}
				}
				break
			}
		}

		slideNum := idx + 1
		tocTitle := fmt.Sprintf("第 %d 页", slideNum)
		if title != "" {
			tocTitle = fmt.Sprintf("%d. %s", slideNum, clipRunes(title, 60))
		}
		slideID := fmt.Sprintf("s-%d", slideNum)
		toc = append(toc, RichOfficeHeading{ID: slideID, Level: 1, Title: tocTitle})

		fmt.Fprintf(&body, `<section class="fc-slide" id="%s">`, slideID)
		fmt.Fprintf(&body, `<div class="fc-slide-hd"><span>第 %d 页 / 共 %d 页</span></div>`, slideNum, len(slidePaths))
		body.WriteString(`<div class="fc-slide-bd">`)
		if contentHTML == "" {
			body.WriteString(`<p class="fc-slide-empty">（本页无文本或图片内容）</p>`)
		} else {
			body.WriteString(contentHTML)
		}
		body.WriteString(`</div>`)
		body.WriteString(notesHTML)
		body.WriteString("</section>\n")
	}

	return RichOfficeDoc{
		Kind:       "ppt",
		Title:      filepath.Base(srcPath),
		BodyHTML:   body.String(),
		TOC:        toc,
		HitCount:   totalHits,
		SlideCount: len(slidePaths),
		ImageCount: zidx.imageCount,
	}, nil
}

func resolvePPTXSlidePaths(zidx *ooxmlZipIndex) []string {
	if presRaw, ok := zidx.readFile("ppt/presentation.xml"); ok {
		rels := zidx.parseRels("ppt/_rels/presentation.xml.rels")
		dec := xml.NewDecoder(bytes.NewReader(presRaw))
		var ordered []string
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "sldId" {
				if rid := attrVal(se.Attr, "id"); rid != "" && rels != nil {
					if rel, ok := rels[rid]; ok {
						ordered = append(ordered, resolveOOXMLTarget("ppt", rel.Target))
					}
				}
			}
		}
		if len(ordered) > 0 {
			return ordered
		}
	}
	var fallback []string
	for name := range zidx.files {
		if strings.HasPrefix(name, "ppt/slides/slide") && strings.HasSuffix(name, ".xml") {
			fallback = append(fallback, name)
		}
	}
	sort.Slice(fallback, func(i, j int) bool {
		return extractSlideNumber(fallback[i]) < extractSlideNumber(fallback[j])
	})
	return fallback
}

func extractSlideNumber(p string) int {
	base := strings.TrimSuffix(path.Base(p), ".xml")
	base = strings.TrimPrefix(base, "slide")
	n, _ := strconv.Atoi(base)
	return n
}

func (s *Service) renderPPTXSlideContent(raw []byte, slideDir string, rels map[string]ooxmlRel, zidx *ooxmlZipIndex, redacted bool) (slideTitle string, outHTML string, hitCount int) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var out strings.Builder

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "Fallback":
			skipXMLElement(dec)
		case "sp":
			phType, paras := parsePPTXShape(dec)
			isTitle := phType == "title" || phType == "ctrTitle"
			isSub := phType == "subTitle"
			for _, p := range paras {
				inner, plain, hits := s.renderParagraphInnerHTML(p, redacted)
				hitCount += hits
				trimmed := strings.TrimSpace(plain)
				if trimmed == "" {
					continue
				}
				if isTitle {
					if slideTitle == "" {
						slideTitle = trimmed
					}
					fmt.Fprintf(&out, `<h2 class="fc-slide-title">%s</h2>`, inner)
				} else if isSub {
					fmt.Fprintf(&out, `<p class="fc-slide-sub">%s</p>`, inner)
				} else {
					cls := "fc-slide-p"
					styleAttr := ""
					if p.numLvl > 0 {
						styleAttr = fmt.Sprintf(` style="margin-left:%dpx;"`, min(p.numLvl*20, 80))
					}
					fmt.Fprintf(&out, `<p class="%s"%s>%s</p>`, cls, styleAttr, inner)
				}
			}
		case "pic":
			if uri := parsePPTXPicURI(dec, slideDir, rels, zidx); uri != "" {
				fmt.Fprintf(&out, `<figure class="fc-slide-fig"><img class="fc-img" src="%s" alt=""/></figure>`, uri)
			}
		case "tbl":
			tbl := parsePPTXTable(dec)
			if tbl != nil && len(tbl.rows) > 0 {
				hdrRow, colCats := s.detectRichTableSensitiveCols(tbl, redacted)
				out.WriteString(`<div class="fc-tbl-wrap"><table class="fc-tbl">`)
				for rIdx, tr := range tbl.rows {
					kvCat := RedactionCategory("")
					if redacted && len(tr.cells) == 2 && (hdrRow < 0 || rIdx > hdrRow) {
						kvCat = s.classifyAllowedSensitiveHeader(richCellPlainText(tr.cells[0]))
					}
					out.WriteString("<tr>")
					for cIdx, tc := range tr.cells {
						if tc.omit {
							continue
						}
						tag := "td"
						if rIdx == 0 {
							tag = "th"
						}
						out.WriteString("<" + tag)
						if tc.colSpan > 1 {
							fmt.Fprintf(&out, ` colspan="%d"`, tc.colSpan)
						}
						if tc.rowSpan > 1 {
							fmt.Fprintf(&out, ` rowspan="%d"`, tc.rowSpan)
						}
						out.WriteString(">")
						forceCat := RedactionCategory("")
						if redacted && rIdx > 0 {
							if hdrRow >= 0 && rIdx > hdrRow {
								forceCat = colCats[cIdx]
							}
							if forceCat == "" && cIdx == 1 && kvCat != "" {
								forceCat = kvCat
							}
						}
						if forceCat != "" && s != nil {
							if redCell, changed := s.redactor.RedactForcedCell(richCellPlainText(tc), forceCat); changed {
								hitCount++
								fmt.Fprintf(&out, `<p>%s</p>`, html.EscapeString(redCell))
								out.WriteString("</" + tag + ">")
								continue
							}
						}
						for _, blk := range tc.blocks {
							if blk.para != nil {
								inner, plain, hits := s.renderParagraphInnerHTML(blk.para, redacted)
								hitCount += hits
								if strings.TrimSpace(plain) != "" {
									fmt.Fprintf(&out, `<p>%s</p>`, inner)
								}
							}
						}
						out.WriteString("</" + tag + ">")
					}
					out.WriteString("</tr>")
				}
				out.WriteString("</table></div>")
			}
		}
	}
	return slideTitle, out.String(), hitCount
}

func parsePPTXShape(dec *xml.Decoder) (phType string, paras []*richParagraph) {
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "ph":
				phType = attrVal(t.Attr, "type")
			case "p":
				p := parseDrawingMLParagraph(dec)
				paras = append(paras, p)
				depth--
			case "Fallback":
				skipXMLElement(dec)
				depth--
			}
		case xml.EndElement:
			depth--
		}
	}
	return phType, paras
}

func parseDrawingMLParagraph(dec *xml.Decoder) *richParagraph {
	p := &richParagraph{outlineLvl: -1}
	for {
		tok, err := dec.Token()
		if err != nil {
			return p
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "pPr":
				if lvl, err := strconv.Atoi(attrVal(t.Attr, "lvl")); err == nil && lvl > 0 {
					p.numLvl = lvl
				}
				switch strings.ToLower(attrVal(t.Attr, "algn")) {
				case "ctr":
					p.align = "center"
				case "r":
					p.align = "right"
				case "just":
					p.align = "justify"
				}
				skipXMLElement(dec)
			case "r", "fld":
				pcs := parseDrawingMLRun(dec, t.Name.Local)
				p.pieces = append(p.pieces, pcs...)
			case "br":
				p.pieces = append(p.pieces, richRunPiece{kind: "br"})
				skipXMLElement(dec)
			default:
				skipXMLElement(dec)
			}
		case xml.EndElement:
			if t.Name.Local == "p" {
				return p
			}
		}
	}
}

func parseDrawingMLRun(dec *xml.Decoder, endTag string) []richRunPiece {
	base := richRunPiece{kind: "text"}
	var buf strings.Builder
	inT := false
	inRPr := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "rPr":
				inRPr = true
				if attrVal(t.Attr, "b") == "1" {
					base.bold = true
				}
				if attrVal(t.Attr, "i") == "1" {
					base.italic = true
				}
				if u := attrVal(t.Attr, "u"); u != "" && u != "none" {
					base.underline = true
				}
				if s := attrVal(t.Attr, "strike"); s != "" && s != "noStrike" {
					base.strike = true
				}
				if sz, err := strconv.ParseFloat(attrVal(t.Attr, "sz"), 64); err == nil && sz > 0 {
					base.fontSizePt = sz / 100.0
				}
			case "srgbClr":
				if inRPr {
					if v := attrVal(t.Attr, "val"); isValidHexColor(v) {
						base.color = "#" + v
					}
				}
			case "t":
				inT = true
			}
		case xml.CharData:
			if inT {
				buf.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "rPr":
				inRPr = false
			case "t":
				inT = false
			case endTag:
				if buf.Len() == 0 {
					return nil
				}
				base.text = buf.String()
				return []richRunPiece{base}
			}
		}
	}
	if buf.Len() == 0 {
		return nil
	}
	base.text = buf.String()
	return []richRunPiece{base}
}

func parsePPTXPicURI(dec *xml.Decoder, slideDir string, rels map[string]ooxmlRel, zidx *ooxmlZipIndex) string {
	uri := ""
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "blip" && uri == "" {
				rid := attrVal(t.Attr, "embed")
				if rid != "" && rels != nil {
					if rel, ok := rels[rid]; ok && !strings.EqualFold(rel.TargetMode, "External") {
						target := resolveOOXMLTarget(slideDir, rel.Target)
						if u, ok := zidx.imageDataURI(target); ok {
							uri = u
						}
					}
				}
			}
		case xml.EndElement:
			depth--
		}
	}
	return uri
}

func parsePPTXTable(dec *xml.Decoder) *richTable {
	tbl := &richTable{}
	for {
		tok, err := dec.Token()
		if err != nil {
			return tbl
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "tr" {
				row := &richTableRow{}
				for {
					rtok, rerr := dec.Token()
					if rerr != nil {
						break
					}
					switch rt := rtok.(type) {
					case xml.StartElement:
						if rt.Name.Local == "tc" {
							cell := &richTableCell{colSpan: 1, rowSpan: 1}
							if gs, err := strconv.Atoi(attrVal(rt.Attr, "gridSpan")); err == nil && gs > 1 {
								cell.colSpan = gs
							}
							if rs, err := strconv.Atoi(attrVal(rt.Attr, "rowSpan")); err == nil && rs > 1 {
								cell.rowSpan = rs
							}
							if attrVal(rt.Attr, "hMerge") == "1" || attrVal(rt.Attr, "vMerge") == "1" {
								cell.omit = true
							}
							cDepth := 1
							for cDepth > 0 {
								ctok, cerr := dec.Token()
								if cerr != nil {
									break
								}
								switch ct := ctok.(type) {
								case xml.StartElement:
									cDepth++
									if ct.Name.Local == "p" {
										p := parseDrawingMLParagraph(dec)
										cell.blocks = append(cell.blocks, richBlock{para: p})
										cDepth--
									}
								case xml.EndElement:
									cDepth--
								}
							}
							row.cells = append(row.cells, cell)
						} else {
							skipXMLElement(dec)
						}
					case xml.EndElement:
						if rt.Name.Local == "tr" {
							goto rowDone
						}
					}
				}
			rowDone:
				if len(row.cells) > 0 {
					tbl.rows = append(tbl.rows, row)
				}
			} else {
				skipXMLElement(dec)
			}
		case xml.EndElement:
			if t.Name.Local == "tbl" {
				return tbl
			}
		}
	}
}

func (s *Service) extractPPTXNotesText(raw []byte, redacted bool) (string, int) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var lines []string
	var buf strings.Builder
	inT := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "t" {
				inT = true
			}
		case xml.CharData:
			if inT {
				buf.Write(t)
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inT = false
			} else if t.Name.Local == "p" {
				txt := strings.TrimSpace(buf.String())
				buf.Reset()
				// Skip pure slide-number placeholders
				if txt != "" {
					if _, err := strconv.Atoi(txt); err != nil {
						lines = append(lines, txt)
					}
				}
			}
		}
	}
	joined := strings.Join(lines, " · ")
	if joined == "" {
		return "", 0
	}
	if redacted && s != nil {
		res := s.RedactText(joined)
		return res.RedactedText, res.HitCount
	}
	return joined, 0
}
