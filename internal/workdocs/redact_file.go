package workdocs

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"hash/crc32"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// RedactionVersion returns a deterministic hash of the active built-in rules and
// global dictionary entries so cached high-fidelity redacted renders automatically
// refresh whenever any privacy rule changes.
func (s *Service) RedactionVersion() string {
	s.mu.RLock()
	rules := s.rules
	lmCfg := s.localModelCfg
	entries := append([]RedactionEntry(nil), s.dictEntries...)
	s.mu.RUnlock()

	h := sha256.New()
	rawRules, _ := json.Marshal(rules)
	h.Write(rawRules)
	rawLM, _ := json.Marshal(lmCfg)
	h.Write(rawLM)
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	for _, e := range entries {
		h.Write([]byte("|"))
		h.Write([]byte(e.Plaintext))
		h.Write([]byte("="))
		h.Write([]byte(e.Token))
		h.Write([]byte(":"))
		h.Write([]byte(e.Category))
		if e.Rehydratable {
			h.Write([]byte("1"))
		} else {
			h.Write([]byte("0"))
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// TokenPlaintextMap returns a snapshot map of token -> plaintext for interactive
// redacted HTML/spreadsheet/diagram views so hovering/clicking a token reveals
// its original plaintext locally.
func (s *Service) TokenPlaintextMap() map[string]string {
	s.mu.RLock()
	entries := append([]RedactionEntry(nil), s.dictEntries...)
	s.mu.RUnlock()

	out := make(map[string]string, len(entries))
	for _, e := range entries {
		if e.Token != "" && e.Plaintext != "" {
			out[e.Token] = e.Plaintext
		}
	}
	// Also include auto-learned runtime tokens from the redactor.
	s.redactor.mu.RLock()
	for tok, e := range s.redactor.byToken {
		if _, exists := out[tok]; !exists && e.Plaintext != "" {
			out[tok] = e.Plaintext
		}
	}
	s.redactor.mu.RUnlock()
	return out
}

// EnsureRedactedOfficeCopy creates or reuses a cached lossless redacted copy of a
// .docx / .pptx / .xlsx / .xlsm file without modifying the original document.
func (s *Service) EnsureRedactedOfficeCopy(docID string) (string, int, error) {
	doc, ok := s.GetDocument(docID)
	if !ok {
		return "", 0, errors.New("文档不存在")
	}
	if doc.CloudOnly {
		return "", 0, errors.New("纯云端占位文件请先同步到本地")
	}
	ext := strings.ToLower(filepath.Ext(doc.FullPath))
	switch ext {
	case ".docx", ".pptx", ".xlsx", ".xlsm":
	default:
		return "", 0, fmt.Errorf("不支持 %s 的原版脱敏排版", ext)
	}

	redVer := s.RedactionVersion()
	key := fmt.Sprintf("v2|%s|%d|%d|%s", filepath.Clean(doc.FullPath), doc.ModTime, doc.Size, redVer)
	sum := sha256.Sum256([]byte(key))
	cacheDir := filepath.Join(s.storageDir, "redacted_office_cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", 0, err
	}
	outPath := filepath.Join(cacheDir, hex.EncodeToString(sum[:12])+ext)
	if info, err := os.Stat(outPath); err == nil && info.Size() > 0 {
		// Return hit count from cached extraction or quick estimate.
		res := s.RedactText(doc.ExtractedText)
		return outPath, res.HitCount, nil
	}

	tmpPath := outPath + ".tmp"
	hits, err := s.WriteRedactedOOXML(doc.FullPath, tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", 0, err
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", 0, err
	}
	pruneRedactedOfficeCache(cacheDir, 40)
	return outPath, hits, nil
}

func pruneRedactedOfficeCache(dir string, maxKeep int) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= maxKeep {
		return
	}
	type item struct {
		path string
		mod  int64
	}
	list := make([]item, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		list = append(list, item{path: filepath.Join(dir, e.Name()), mod: info.ModTime().UnixNano()})
	}
	if len(list) <= maxKeep {
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod > list[j].mod })
	for _, old := range list[maxKeep:] {
		_ = os.Remove(old.path)
	}
}

// WriteRedactedOOXML creates a lossless, metadata-scrubbed, post-audit-verified redacted
// .docx / .pptx / .xlsx / .xlsm copy at dstPath without modifying the original file.
func (s *Service) WriteRedactedOOXML(srcPath, dstPath string) (int, error) {
	rep, err := s.WriteRedactedOOXMLWithAudit(srcPath, dstPath)
	return rep.HitTotal, err
}

func normalizeOOXMLZipName(name string) string {
	return strings.TrimLeft(strings.ReplaceAll(name, "\\", "/"), "/")
}

// writeCleanZipEntry writes a canonical PKZIP 2.0 entry with exact CRC32 and
// sizes right in the Local File Header (Flags bit 3 / data descriptor = 0,
// Extra = nil). This guarantees compatibility with Microsoft Excel's strict OPC
// reader even when the source .xlsx came from Apache POI / DBeaver ZIP64 streams.
func writeCleanZipEntry(zw *zip.Writer, name string, raw []byte, modified time.Time) error {
	cleanName := normalizeOOXMLZipName(name)
	if cleanName == "" || strings.HasSuffix(cleanName, "/") {
		return nil
	}

	method := uint16(zip.Store)
	body := raw
	if len(raw) > 0 {
		var comp bytes.Buffer
		fw, err := flate.NewWriter(&comp, flate.DefaultCompression)
		if err != nil {
			return err
		}
		if _, err := fw.Write(raw); err != nil {
			_ = fw.Close()
			return err
		}
		if err := fw.Close(); err != nil {
			return err
		}
		if comp.Len() < len(raw) {
			method = zip.Deflate
			body = comp.Bytes()
		}
	}

	var flags uint16
	for i := 0; i < len(cleanName); i++ {
		if cleanName[i] >= 0x80 {
			flags = 0x800 // UTF-8 filename bit only; no 0x08 data descriptor
			break
		}
	}
	dosDate, dosTime := timeToMSDOS(modified)
	hdr := &zip.FileHeader{
		Name:               cleanName,
		CreatorVersion:     20,
		ReaderVersion:      20,
		Flags:              flags,
		Method:             method,
		ModifiedTime:       dosTime,
		ModifiedDate:       dosDate,
		CRC32:              crc32.ChecksumIEEE(raw),
		CompressedSize64:   uint64(len(body)),
		UncompressedSize64: uint64(len(raw)),
	}
	w, err := zw.CreateRaw(hdr)
	if err != nil {
		return err
	}
	if len(body) == 0 {
		return nil
	}
	_, err = w.Write(body)
	return err
}

func timeToMSDOS(t time.Time) (dosDate, dosTime uint16) {
	if t.IsZero() {
		// Default canonical DOS timestamp: 1980-01-01 00:00:00
		return (1 << 5) | 1, 0
	}
	t = t.UTC()
	year := t.Year()
	if year < 1980 {
		return (1 << 5) | 1, 0
	}
	if year > 2107 {
		year = 2107
	}
	dosDate = uint16((year-1980)<<9) | uint16(t.Month()<<5) | uint16(t.Day())
	dosTime = uint16(t.Hour()<<11) | uint16(t.Minute()<<5) | uint16(t.Second()/2)
	return dosDate, dosTime
}

func validateXMLBytes(data []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	dec.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) {
		return input, nil
	}
	for {
		_, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func writeFileAtomic(dstPath string, data []byte) error {
	dstDir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(dstDir, ".fancun-export-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.Write(data); err != nil {
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	committed = true
	return nil
}

func ooxmlTargetTags(ext, entryName string) (containerTag, textTag string, ok bool) {
	lower := strings.ToLower(strings.ReplaceAll(entryName, "\\", "/"))
	if !strings.HasSuffix(lower, ".xml") {
		return "", "", false
	}
	switch ext {
	case ".docx":
		if lower == "word/document.xml" ||
			lower == "word/footnotes.xml" ||
			lower == "word/endnotes.xml" ||
			lower == "word/comments.xml" ||
			strings.HasPrefix(lower, "word/header") ||
			strings.HasPrefix(lower, "word/footer") {
			return "w:p", "w:t", true
		}
	case ".pptx":
		if strings.HasPrefix(lower, "ppt/slides/slide") ||
			strings.HasPrefix(lower, "ppt/notesslides/notesslide") ||
			strings.HasPrefix(lower, "ppt/comments/comment") ||
			strings.HasPrefix(lower, "ppt/charts/chart") {
			return "a:p", "a:t", true
		}
	case ".xlsx", ".xlsm":
		if lower == "xl/sharedstrings.xml" {
			return "si", "t", true
		}
		if strings.HasPrefix(lower, "xl/worksheets/sheet") {
			return "is", "t", true
		}
		if strings.HasPrefix(lower, "xl/comments") {
			return "text", "t", true
		}
	}
	return "", "", false
}

type xmlTextRun struct {
	openTagStart int // start of `<w:t...>`
	openTagEnd   int // index of `>` closing open tag
	innerStart   int // openTagEnd + 1
	innerEnd     int // start of `</w:t>`
	decoded      string
	fullStart    int // byte offset in concatenated paragraph string
	fullEnd      int
}

type xmlReplacement struct {
	start int
	end   int
	value string
}

// redactXMLContainers performs cross-run paragraph-aware redaction on OOXML bytes
// without re-serializing unrelated XML tags, preserving 100% of original namespaces,
// formatting, styles, tables, and embedded drawings.
func (s *Service) redactXMLContainers(data []byte, containerTag, textTag string) ([]byte, int) {
	return s.redactXMLContainersCached(data, containerTag, textTag, nil)
}

// collectXMLContainerRunGroups walks XML bytes once with a container stack so every
// <textTag> run is owned strictly by its innermost enclosing <containerTag>.
// Unlike leaf-only container filtering, outer <w:p> runs before/after a nested
// <w:txbxContent><w:p> are NEVER skipped and never overlap with inner textbox runs.
func collectXMLContainerRunGroups(data []byte, containerTag, textTag string) [][]xmlTextRun {
	openContPrefix := "<" + containerTag
	closeContTag := "</" + containerTag + ">"
	openTextPrefix := "<" + textTag
	closeTextTag := "</" + textTag + ">"
	n := len(data)

	type containerFrame struct {
		runs []xmlTextRun
	}
	var stack []*containerFrame
	var groups [][]xmlTextRun

	isTagDelim := func(b byte) bool {
		return b == '>' || b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '/'
	}

	for i := 0; i < n; {
		lt := bytes.IndexByte(data[i:], '<')
		if lt < 0 {
			break
		}
		pos := i + lt

		// Skip XML comments <!-- ... -->
		if pos+4 <= n && string(data[pos:pos+4]) == "<!--" {
			endIdx := bytes.Index(data[pos+4:], []byte("-->"))
			if endIdx < 0 {
				break
			}
			i = pos + 4 + endIdx + 3
			continue
		}
		// Skip CDATA blocks <![CDATA[ ... ]]> outside text tags
		if pos+9 <= n && string(data[pos:pos+9]) == "<![CDATA[" {
			endIdx := bytes.Index(data[pos+9:], []byte("]]>"))
			if endIdx < 0 {
				break
			}
			i = pos + 9 + endIdx + 3
			continue
		}

		// Closing container tag </containerTag>
		if pos+len(closeContTag) <= n && string(data[pos:pos+len(closeContTag)]) == closeContTag {
			if len(stack) > 0 {
				top := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if len(top.runs) > 0 {
					groups = append(groups, top.runs)
				}
			}
			i = pos + len(closeContTag)
			continue
		}

		// Opening container tag <containerTag...>
		if pos+len(openContPrefix) < n && string(data[pos:pos+len(openContPrefix)]) == openContPrefix && isTagDelim(data[pos+len(openContPrefix)]) {
			gt := bytes.IndexByte(data[pos:], '>')
			if gt < 0 {
				break
			}
			tagEnd := pos + gt
			if tagEnd > pos && data[tagEnd-1] != '/' {
				stack = append(stack, &containerFrame{})
			}
			i = tagEnd + 1
			continue
		}

		// Opening text tag <textTag...> when inside at least one container
		if len(stack) > 0 && pos+len(openTextPrefix) < n && string(data[pos:pos+len(openTextPrefix)]) == openTextPrefix && isTagDelim(data[pos+len(openTextPrefix)]) {
			gt := bytes.IndexByte(data[pos:], '>')
			if gt < 0 {
				break
			}
			tagEnd := pos + gt
			if tagEnd > pos && data[tagEnd-1] == '/' {
				i = tagEnd + 1
				continue
			}
			innerStart := tagEnd + 1
			closeIdx := bytes.Index(data[innerStart:], []byte(closeTextTag))
			if closeIdx < 0 {
				break
			}
			innerEnd := innerStart + closeIdx
			rawInner := string(data[innerStart:innerEnd])
			var decoded string
			if strings.HasPrefix(rawInner, "<![CDATA[") && strings.HasSuffix(rawInner, "]]>") {
				decoded = rawInner[len("<![CDATA[") : len(rawInner)-len("]]>")]
			} else {
				decoded = html.UnescapeString(rawInner)
			}
			top := stack[len(stack)-1]
			top.runs = append(top.runs, xmlTextRun{
				openTagStart: pos,
				openTagEnd:   tagEnd,
				innerStart:   innerStart,
				innerEnd:     innerEnd,
				decoded:      decoded,
			})
			i = innerEnd + len(closeTextTag)
			continue
		}

		i = pos + 1
	}

	// Flush any unclosed frames defensively so runs are never silently dropped.
	for k := len(stack) - 1; k >= 0; k-- {
		if len(stack[k].runs) > 0 {
			groups = append(groups, stack[k].runs)
		}
	}
	return groups
}

func (s *Service) redactXMLContainersCached(data []byte, containerTag, textTag string, cache map[string]RedactResult) ([]byte, int) {
	runGroups := collectXMLContainerRunGroups(data, containerTag, textTag)
	if len(runGroups) == 0 {
		return data, 0
	}

	var allRepls []xmlReplacement
	totalHits := 0

	for _, runs := range runGroups {
		if len(runs) == 0 {
			continue
		}
		var joined strings.Builder
		for idx := range runs {
			runs[idx].fullStart = joined.Len()
			joined.WriteString(runs[idx].decoded)
			runs[idx].fullEnd = joined.Len()
		}
		fullStr := joined.String()
		if strings.TrimSpace(fullStr) == "" {
			continue
		}
		var res RedactResult
		if cache != nil {
			if cached, ok := cache[fullStr]; ok {
				res = cached
			} else {
				res = s.RedactText(fullStr)
				cache[fullStr] = res
			}
		} else {
			res = s.RedactText(fullStr)
		}
		if res.HitCount == 0 || len(res.Spans) == 0 {
			continue
		}
		totalHits += res.HitCount

		// Apply non-overlapping sorted spans cleanly across runs.
		for idx := range runs {
			r := runs[idx]
			newText, changed := applySpansToRun(r.decoded, r.fullStart, r.fullEnd, res.Spans)
			if !changed {
				continue
			}
			escaped := xmlEscapeString(newText)
			// Ensure xml:space="preserve" if leading/trailing whitespace exists.
			openTag := string(data[r.openTagStart : r.openTagEnd+1])
			needsPreserve := len(newText) > 0 && (newText[0] == ' ' || newText[len(newText)-1] == ' ' || strings.Contains(newText, "  "))
			if needsPreserve && !strings.Contains(openTag, "xml:space") {
				newOpen := openTag[:len(openTag)-1] + ` xml:space="preserve">`
				allRepls = append(allRepls, xmlReplacement{
					start: r.openTagStart,
					end:   r.innerEnd,
					value: newOpen + escaped,
				})
			} else {
				allRepls = append(allRepls, xmlReplacement{
					start: r.innerStart,
					end:   r.innerEnd,
					value: escaped,
				})
			}
		}
	}

	if len(allRepls) == 0 {
		return data, totalHits
	}

	sort.Slice(allRepls, func(i, j int) bool { return allRepls[i].start < allRepls[j].start })
	var out bytes.Buffer
	out.Grow(len(data) + 256)
	cursor := 0
	for _, rep := range allRepls {
		if rep.start < cursor {
			continue
		}
		out.Write(data[cursor:rep.start])
		out.WriteString(rep.value)
		cursor = rep.end
	}
	out.Write(data[cursor:])
	return out.Bytes(), totalHits
}

func scanXMLTextRuns(data []byte, start, end int, textTag string) []xmlTextRun {
	openPrefix := "<" + textTag
	closeTag := "</" + textTag + ">"
	var runs []xmlTextRun

	for i := start; i < end; {
		lt := bytes.IndexByte(data[i:end], '<')
		if lt < 0 {
			break
		}
		pos := i + lt
		if pos+len(openPrefix) < end && string(data[pos:pos+len(openPrefix)]) == openPrefix {
			next := data[pos+len(openPrefix)]
			if next == '>' || next == ' ' || next == '\t' || next == '\n' || next == '\r' || next == '/' {
				gt := bytes.IndexByte(data[pos:end], '>')
				if gt < 0 {
					break
				}
				tagEnd := pos + gt
				if tagEnd > pos && data[tagEnd-1] == '/' {
					// Self-closing <w:t/>
					i = tagEnd + 1
					continue
				}
				innerStart := tagEnd + 1
				closeIdx := bytes.Index(data[innerStart:end], []byte(closeTag))
				if closeIdx < 0 {
					break
				}
				innerEnd := innerStart + closeIdx
				rawInner := string(data[innerStart:innerEnd])
				var decoded string
				if strings.HasPrefix(rawInner, "<![CDATA[") && strings.HasSuffix(rawInner, "]]>") {
					decoded = rawInner[len("<![CDATA[") : len(rawInner)-len("]]>")]
				} else {
					decoded = html.UnescapeString(rawInner)
				}
				runs = append(runs, xmlTextRun{
					openTagStart: pos,
					openTagEnd:   tagEnd,
					innerStart:   innerStart,
					innerEnd:     innerEnd,
					decoded:      decoded,
				})
				i = innerEnd + len(closeTag)
				continue
			}
		}
		i = pos + 1
	}
	return runs
}

func applySpansToRun(runText string, runStart, runEnd int, spans []RedactionSpan) (string, bool) {
	if runEnd <= runStart {
		return runText, false
	}
	var out strings.Builder
	cursor := runStart
	changed := false

	for _, sp := range spans {
		spStart, spEnd := sp.OrigStart, sp.OrigEnd
		if spEnd <= runStart {
			continue
		}
		if spStart >= runEnd {
			break
		}
		ovStart := max(spStart, runStart)
		ovEnd := min(spEnd, runEnd)
		if ovStart > cursor {
			out.WriteString(runText[cursor-runStart : ovStart-runStart])
		}
		// Emit the token ONLY in the run where the span begins; subsequent runs
		// covered by the same cross-run span simply drop their consumed prefix.
		if spStart >= runStart && spStart < runEnd {
			out.WriteString(sp.Token)
		}
		cursor = ovEnd
		changed = true
	}
	if !changed {
		return runText, false
	}
	if cursor < runEnd {
		out.WriteString(runText[cursor-runStart:])
	}
	return out.String(), true
}

func xmlEscapeString(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

// RedactSpreadsheetSheets returns a redacted copy of all spreadsheet cells, applying
// column-header-aware whole-cell redaction for sensitive columns (密码/密钥/Secret/Token/AK/SK/身份证/手机号)
// as well as 2-column vertical KV sheets.
func (s *Service) RedactSpreadsheetSheets(sheets []SpreadsheetSheet) ([]SpreadsheetSheet, int) {
	rules := s.BuiltInRules()
	allowCat := func(cat RedactionCategory) bool {
		switch cat {
		case CatSecret:
			return rules.Secret
		case CatIDCard:
			return rules.IDCard
		case CatPhone:
			return rules.Phone
		default:
			return false
		}
	}

	total := 0
	out := make([]SpreadsheetSheet, len(sheets))
	for i, sh := range sheets {
		nameRes := s.RedactText(sh.Name)
		total += nameRes.HitCount

		// Locate the header row (within the first 4 rows) that declares sensitive columns.
		headerRow := -1
		colCats := make(map[int]RedactionCategory)
		maxProbe := len(sh.Rows)
		if maxProbe > 4 {
			maxProbe = 4
		}
		for r := 0; r < maxProbe; r++ {
			found := make(map[int]RedactionCategory)
			for c, cell := range sh.Rows[r] {
				if cat, ok := ClassifySensitiveColumnHeader(cell); ok && allowCat(cat) {
					found[c] = cat
				}
			}
			// Ignore a 2-col KV row (`密码 | actual_password`) as a table header; handle it per-row below.
			if len(found) > 0 && !(len(sh.Rows[r]) == 2 && found[0] != "" && !IsNonSecretCellPlaceholder(sh.Rows[r][1]) && ClassifySensitiveColumnHeaderIsValue(sh.Rows[r][1])) {
				headerRow = r
				colCats = found
				break
			}
		}

		rows := make([][]string, len(sh.Rows))
		for r, row := range sh.Rows {
			nr := make([]string, len(row))
			kvCat := RedactionCategory("")
			if len(row) >= 2 && (headerRow < 0 || r > headerRow) {
				if cat, ok := ClassifySensitiveColumnHeader(row[0]); ok && allowCat(cat) {
					if _, col1IsHdr := ClassifySensitiveColumnHeader(row[1]); !col1IsHdr {
						kvCat = cat
					}
				}
			}
			for c, cell := range row {
				if cell == "" {
					continue
				}
				if headerRow >= 0 && r > headerRow {
					if cat, ok := colCats[c]; ok {
						if redCell, changed := s.redactor.RedactForcedCell(cell, cat); changed {
							nr[c] = redCell
							total++
							continue
						}
					}
				}
				if c == 1 && kvCat != "" {
					if redCell, changed := s.redactor.RedactForcedCell(cell, kvCat); changed {
						nr[c] = redCell
						total++
						continue
					}
				}
				res := s.RedactText(cell)
				nr[c] = res.RedactedText
				total += res.HitCount
			}
			rows[r] = nr
		}
		out[i] = SpreadsheetSheet{Name: nameRes.RedactedText, Rows: rows}
	}
	return out, total
}

func ClassifySensitiveColumnHeaderIsValue(cell string) bool {
	if _, ok := ClassifySensitiveColumnHeader(cell); ok {
		return false
	}
	low := strings.ToLower(strings.TrimSpace(cell))
	switch low {
	case "值", "内容", "详情", "value", "content", "detail", "备注", "说明":
		return false
	}
	return true
}

// RedactXMindSheets returns a redacted copy of an XMind workbook tree.
func (s *Service) RedactXMindSheets(sheets []XMindRenderSheet) ([]XMindRenderSheet, int) {
	total := 0
	var walk func(n XMindRenderNode) XMindRenderNode
	walk = func(n XMindRenderNode) XMindRenderNode {
		res := s.RedactText(n.Title)
		total += res.HitCount
		out := XMindRenderNode{Title: res.RedactedText}
		if len(n.Children) > 0 {
			out.Children = make([]XMindRenderNode, len(n.Children))
			for i, ch := range n.Children {
				out.Children[i] = walk(ch)
			}
		}
		return out
	}
	out := make([]XMindRenderSheet, len(sheets))
	for i, sh := range sheets {
		tr := s.RedactText(sh.Title)
		total += tr.HitCount
		out[i] = XMindRenderSheet{Title: tr.RedactedText, Root: walk(sh.Root)}
	}
	return out, total
}

var (
	reDrawioAttr = regexp.MustCompile(`\b(value|label)="([^"]*)"`)
	reDrawioPage = regexp.MustCompile(`(?is)(<diagram\b[^>]*>)(.*?)(</diagram>)`)
)

// RedactDrawioXML redacts all visible node/edge labels and diagram names in a .drawio XML document.
// For Fail-Closed file exports that must reject undecodable compressed pages, use RedactDrawioXMLStrict.
func (s *Service) RedactDrawioXML(xmlStr string) (string, int) {
	out, hits, err := s.RedactDrawioXMLStrict(xmlStr)
	if err != nil {
		return out, hits
	}
	return out, hits
}

var reDrawioDiagramNameAttr = regexp.MustCompile(`(\bname=")([^"]*)(")`)

// RedactDrawioXMLStrict redacts all visible node/edge labels and page names in a .drawio XML
// document, failing closed with an error if any compressed <diagram> page fails to decompress.
func (s *Service) RedactDrawioXMLStrict(xmlStr string) (string, int, error) {
	totalHits := 0
	var decodeErr error
	redactModelXML := func(modelXML string) string {
		return reDrawioAttr.ReplaceAllStringFunc(modelXML, func(match string) string {
			sub := reDrawioAttr.FindStringSubmatch(match)
			if len(sub) != 3 || sub[2] == "" {
				return match
			}
			attrName := sub[1]
			unescaped := html.UnescapeString(sub[2])
			// Redact only text outside inner HTML formatting tags (e.g. <b>text</b><br>line2)
			redactedVal, hits := s.RedactHTMLDocument(unescaped)
			if hits == 0 {
				return match
			}
			totalHits += hits
			return attrName + `="` + xmlEscapeString(redactedVal) + `"`
		})
	}

	if !reDrawioPage.MatchString(xmlStr) {
		return redactModelXML(xmlStr), totalHits, nil
	}
	out := reDrawioPage.ReplaceAllStringFunc(xmlStr, func(seg string) string {
		sub := reDrawioPage.FindStringSubmatch(seg)
		if len(sub) != 4 {
			return seg
		}
		openTag, inner, closeTag := sub[1], strings.TrimSpace(sub[2]), sub[3]
		openTag = reDrawioDiagramNameAttr.ReplaceAllStringFunc(openTag, func(m string) string {
			s2 := reDrawioDiagramNameAttr.FindStringSubmatch(m)
			if len(s2) != 4 || s2[2] == "" {
				return m
			}
			res := s.RedactText(html.UnescapeString(s2[2]))
			if res.HitCount == 0 {
				return m
			}
			totalHits += res.HitCount
			return s2[1] + xmlEscapeString(res.RedactedText) + s2[3]
		})
		if inner == "" {
			return openTag + closeTag
		}
		if strings.Contains(inner, "<mxGraphModel") {
			return openTag + redactModelXML(inner) + closeTag
		}
		if decoded := decodeDrawioCompressedPayload(inner); decoded != "" {
			return openTag + redactModelXML(decoded) + closeTag
		}
		if decodeErr == nil {
			decodeErr = errors.New("Draw.io 图表压缩页解压失败，为防止未脱敏内容外泄已自动拦截")
		}
		return seg
	})
	if decodeErr != nil {
		return "", totalHits, decodeErr
	}
	return out, totalHits, nil
}

// RedactExcalidrawJSON redacts all text elements inside an Excalidraw JSON scene.
func (s *Service) RedactExcalidrawJSON(raw string) (string, int) {
	var scene map[string]any
	if err := json.Unmarshal([]byte(raw), &scene); err != nil {
		res := s.RedactText(raw)
		return res.RedactedText, res.HitCount
	}
	totalHits := 0
	if els, ok := scene["elements"].([]any); ok {
		for _, item := range els {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			for _, field := range []string{"text", "originalText"} {
				if val, ok := m[field].(string); ok && val != "" {
					res := s.RedactText(val)
					if res.HitCount > 0 {
						m[field] = res.RedactedText
						totalHits += res.HitCount
					}
				}
			}
		}
	}
	out, err := json.MarshalIndent(scene, "", "  ")
	if err != nil {
		return raw, 0
	}
	return string(out), totalHits
}

var reHTMLAttr = regexp.MustCompile(`(?i)\b([a-z][a-z0-9_:-]*)\s*=\s*(?:"([^"]*)"|'([^']*)')`)

func isHTMLSensitiveAttr(nameLower string) bool {
	if strings.HasPrefix(nameLower, "data-") {
		return true
	}
	switch nameLower {
	case "title", "alt", "aria-label", "aria-description", "placeholder", "content", "value", "label", "href", "xlink:title", "xlink:href":
		return true
	}
	return false
}

func (s *Service) redactHTMLTagAttrs(tag string) (string, int) {
	if len(tag) < 4 || tag[1] == '/' || tag[1] == '!' || !strings.Contains(tag, "=") {
		return tag, 0
	}
	hits := 0
	out := reHTMLAttr.ReplaceAllStringFunc(tag, func(m string) string {
		sub := reHTMLAttr.FindStringSubmatch(m)
		if len(sub) != 4 {
			return m
		}
		attrName := sub[1]
		lowerName := strings.ToLower(attrName)
		if !isHTMLSensitiveAttr(lowerName) {
			return m
		}
		quote := `"`
		rawVal := sub[2]
		if strings.Contains(m, "='") || (sub[2] == "" && sub[3] != "") {
			quote = `'`
			rawVal = sub[3]
		}
		if strings.TrimSpace(rawVal) == "" {
			return m
		}
		// Preserve inline base64 data:image URIs verbatim
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawVal)), "data:image/") {
			return m
		}
		res := s.RedactText(html.UnescapeString(rawVal))
		if res.HitCount == 0 {
			return m
		}
		hits += res.HitCount
		return attrName + "=" + quote + html.EscapeString(res.RedactedText) + quote
	})
	return out, hits
}

// RedactHTMLDocument redacts visible text nodes, HTML comments, <script>/<style>/<textarea>
// blocks, and data-*/text attributes inside HTML/SVG documents so zero sensitive plaintext leaks.
func (s *Service) RedactHTMLDocument(rawHTML string) (string, int) {
	n := len(rawHTML)
	var out strings.Builder
	out.Grow(n + 64)
	totalHits := 0
	inRawTag := ""

	for i := 0; i < n; {
		if inRawTag != "" {
			closePat := "</" + inRawTag
			idx := indexCaseInsensitive(rawHTML[i:], closePat)
			if idx < 0 {
				body := rawHTML[i:]
				if strings.TrimSpace(body) != "" {
					res := s.RedactText(body)
					totalHits += res.HitCount
					out.WriteString(res.RedactedText)
				} else {
					out.WriteString(body)
				}
				break
			}
			body := rawHTML[i : i+idx]
			if strings.TrimSpace(body) != "" {
				if inRawTag == "textarea" {
					res := s.RedactText(html.UnescapeString(body))
					if res.HitCount > 0 {
						totalHits += res.HitCount
						out.WriteString(html.EscapeString(res.RedactedText))
					} else {
						out.WriteString(body)
					}
				} else {
					res := s.RedactText(body)
					totalHits += res.HitCount
					out.WriteString(res.RedactedText)
				}
			} else {
				out.WriteString(body)
			}
			gt := strings.IndexByte(rawHTML[i+idx:], '>')
			if gt < 0 {
				out.WriteString(rawHTML[i+idx:])
				break
			}
			end := i + idx + gt + 1
			out.WriteString(rawHTML[i+idx : end])
			i = end
			inRawTag = ""
			continue
		}

		lt := strings.IndexByte(rawHTML[i:], '<')
		if lt < 0 {
			seg := rawHTML[i:]
			if strings.TrimSpace(seg) != "" {
				res := s.RedactText(html.UnescapeString(seg))
				if res.HitCount > 0 {
					totalHits += res.HitCount
					out.WriteString(html.EscapeString(res.RedactedText))
				} else {
					out.WriteString(seg)
				}
			} else {
				out.WriteString(seg)
			}
			break
		}

		if lt > 0 {
			seg := rawHTML[i : i+lt]
			if strings.TrimSpace(seg) != "" {
				res := s.RedactText(html.UnescapeString(seg))
				if res.HitCount > 0 {
					totalHits += res.HitCount
					out.WriteString(html.EscapeString(res.RedactedText))
				} else {
					out.WriteString(seg)
				}
			} else {
				out.WriteString(seg)
			}
		}

		tagStart := i + lt
		// Scrub HTML comments <!-- ... --> (strip comment body to prevent stealth plaintext leaks)
		if strings.HasPrefix(rawHTML[tagStart:], "<!--") {
			endIdx := strings.Index(rawHTML[tagStart+4:], "-->")
			if endIdx < 0 {
				break
			}
			commentBody := rawHTML[tagStart+4 : tagStart+4+endIdx]
			if res := s.RedactText(commentBody); res.HitCount > 0 {
				totalHits += res.HitCount
			}
			i = tagStart + 4 + endIdx + 3
			continue
		}

		// Find closing '>' respecting quotes
		gt := findTagClose(rawHTML, tagStart)
		if gt < 0 {
			out.WriteString(rawHTML[tagStart:])
			break
		}
		tag := rawHTML[tagStart : gt+1]
		scrubbedTag, attrHits := s.redactHTMLTagAttrs(tag)
		totalHits += attrHits
		out.WriteString(scrubbedTag)
		i = gt + 1

		// Detect opening <script>, <style>, <textarea>
		if len(tag) >= 3 && tag[1] != '/' && tag[1] != '!' && tag[len(tag)-2] != '/' {
			name := extractTagNameLower(tag[1 : len(tag)-1])
			if name == "script" || name == "style" || name == "textarea" {
				inRawTag = name
			}
		}
	}
	return out.String(), totalHits
}

func findTagClose(s string, start int) int {
	var quote byte
	for i := start + 1; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '>' {
			return i
		}
	}
	return -1
}

func extractTagNameLower(inner string) string {
	end := 0
	for end < len(inner) {
		c := inner[end]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '/' {
			break
		}
		end++
	}
	return strings.ToLower(inner[:end])
}

func indexCaseInsensitive(s, sub string) int {
	return strings.Index(strings.ToLower(s), strings.ToLower(sub))
}

// ExportRedactedDocument exports a ready-to-share redacted copy of docID to destPath
// while keeping the original file completely untouched.
func (s *Service) ExportRedactedDocument(docID, destPath string) (int, error) {
	doc, ok := s.GetDocument(docID)
	if !ok {
		return 0, errors.New("文档不存在")
	}
	if doc.CloudOnly {
		return 0, errors.New("纯云端占位文件请先同步到本地后再导出脱敏副本")
	}
	if strings.TrimSpace(destPath) == "" {
		return 0, errors.New("导出路径不能为空")
	}
	if strings.EqualFold(filepath.Clean(destPath), filepath.Clean(doc.FullPath)) {
		return 0, errors.New("导出路径不能覆盖原文件")
	}

	lower := strings.ToLower(doc.FullPath)
	ext := strings.ToLower(filepath.Ext(doc.FullPath))

	switch {
	case ext == ".docx" || ext == ".pptx" || ext == ".xlsx" || ext == ".xlsm":
		return s.WriteRedactedOOXML(doc.FullPath, destPath)

	case ext == ".drawio" || ext == ".dio" || strings.HasSuffix(lower, ".drawio.xml"):
		raw, err := os.ReadFile(doc.FullPath)
		if err != nil {
			return 0, err
		}
		red, hits, err := s.RedactDrawioXMLStrict(string(raw))
		if err != nil {
			return 0, err
		}
		if err := writeFileAtomic(destPath, []byte(red)); err != nil {
			return 0, err
		}
		if audit := s.AuditRedactedFile(destPath); !audit.Passed {
			_ = os.Remove(destPath)
			return 0, fmt.Errorf("二次回扫安全拦截: %s", audit.BlockedReason)
		}
		return hits, nil

	case ext == ".excalidraw" || strings.HasSuffix(lower, ".excalidraw.json"):
		raw, err := os.ReadFile(doc.FullPath)
		if err != nil {
			return 0, err
		}
		red, hits := s.RedactExcalidrawJSON(string(raw))
		if err := writeFileAtomic(destPath, []byte(red)); err != nil {
			return 0, err
		}
		if audit := s.AuditRedactedFile(destPath); !audit.Passed {
			_ = os.Remove(destPath)
			return 0, fmt.Errorf("二次回扫安全拦截: %s", audit.BlockedReason)
		}
		return hits, nil

	case ext == ".html" || ext == ".htm" || ext == ".svg":
		raw, err := os.ReadFile(doc.FullPath)
		if err != nil {
			return 0, err
		}
		red, hits := s.RedactHTMLDocument(decodeTextBytes(raw))
		if err := writeFileAtomic(destPath, []byte(red)); err != nil {
			return 0, err
		}
		if audit := s.AuditRedactedFile(destPath); !audit.Passed {
			_ = os.Remove(destPath)
			return 0, fmt.Errorf("二次回扫安全拦截: %s", audit.BlockedReason)
		}
		return hits, nil

	case ext == ".pdf":
		rep, err := s.WriteVisualRedactedPDF(doc.FullPath, destPath)
		if err != nil {
			return 0, err
		}
		return rep.HitTotal, nil

	case doc.Kind == KindMarkdown || doc.Kind == KindText || doc.Kind == KindTable || ext == ".mmd" || ext == ".mermaid":
		raw, err := os.ReadFile(doc.FullPath)
		if err != nil {
			return 0, err
		}
		res := s.RedactText(decodeTextBytes(raw))
		if err := writeFileAtomic(destPath, []byte(res.RedactedText)); err != nil {
			return 0, err
		}
		if audit := s.AuditRedactedFile(destPath); !audit.Passed {
			_ = os.Remove(destPath)
			return 0, fmt.Errorf("二次回扫安全拦截: %s", audit.BlockedReason)
		}
		return res.HitCount, nil

	default:
		// Fallback for legacy formats: export clean redacted extracted text + audit.
		res := s.RedactText(doc.ExtractedText)
		if strings.TrimSpace(res.RedactedText) == "" {
			return 0, errors.New("当前文件类型暂无可导出的脱敏文本内容")
		}
		if err := writeFileAtomic(destPath, []byte(res.RedactedText)); err != nil {
			return 0, err
		}
		if audit := s.AuditRedactedFile(destPath); !audit.Passed {
			_ = os.Remove(destPath)
			return 0, fmt.Errorf("二次回扫安全拦截: %s", audit.BlockedReason)
		}
		return res.HitCount, nil
	}
}
