package workdocs

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const maxEmbeddedOOXMLDepth = 3

// FileRedactReport summarizes one completed or Fail-Closed-blocked file redaction operation.
// Contains zero sensitive plaintext.
type FileRedactReport struct {
	SourcePath           string         `json:"sourcePath"`
	OutputPath           string         `json:"outputPath"`
	OutputName           string         `json:"outputName"`
	HitTotal             int            `json:"hitTotal"`
	CategoryCounts       map[string]int `json:"categoryCounts,omitempty"`
	ScrubbedMetadata     int            `json:"scrubbedMetadata"`
	UnredactedMediaCount int            `json:"unredactedMediaCount,omitempty"`
	Warnings             []string       `json:"warnings,omitempty"`
	AuditPassed          bool           `json:"auditPassed"`
	AuditBlockedReason   string         `json:"auditBlockedReason,omitempty"`
	ConvertedExt         string         `json:"convertedExt,omitempty"`
}

// PostAuditResult reports the outcome of independent post-redaction verification.
type PostAuditResult struct {
	Passed        bool   `json:"passed"`
	BlockedReason string `json:"blockedReason,omitempty"`
	ScannedParts  int    `json:"scannedParts"`
}

var (
	reAuthorAttr      = regexp.MustCompile(`\b((?:w:)?author|(?:w:)?initials|displayName|userId)="([^"]*)"`)
	reSheetNameAttr   = regexp.MustCompile(`(<sheet\b[^>]*\bname=")([^"]*)(")`)
	rePivotStrValAttr = regexp.MustCompile(`(<s\b[^>]*\bv=")([^"]*)(")`)
	reRelsTargetAttr  = regexp.MustCompile(`(\bTarget=")((?:https?|mailto|ftp|file):[^"]*)(")`)
	reThumbnailRel         = regexp.MustCompile(`(?i)<Relationship\b[^>]*(?:Type="[^"]*/metadata/thumbnail"|Target="[^"]*docProps/thumbnail[^"]*")[^>]*(?:/>|>[^<]*</Relationship>)`)
	reCustomXMLRel         = regexp.MustCompile(`(?i)<Relationship\b[^>]*(?:Target="[^"]*customXml[^"]*"|Type="[^"]*customXml[^"]*")[^>]*(?:/>|>[^<]*</Relationship>)`)
	reStrippedPartOverride = regexp.MustCompile(`(?i)<Override\b[^>]*PartName="/(?:customXml/|docProps/thumbnail)[^"]*"[^>]*(?:/>|>[^<]*</Override>)`)
	reCorePropTags    = regexp.MustCompile(`(?s)(<(?:dc:creator|cp:lastModifiedBy|dc:title|dc:subject|cp:keywords|dc:description|cp:category)(?:\s[^>]*)?>)(.*?)(</(?:dc:creator|cp:lastModifiedBy|dc:title|dc:subject|cp:keywords|dc:description|cp:category)>)`)
	reAppPropTags     = regexp.MustCompile(`(?s)(<(?:Company|Manager|HyperlinkBase|Template)(?:\s[^>]*)?>)(.*?)(</(?:Company|Manager|HyperlinkBase|Template)>)`)
	reExcelFormulaTag = regexp.MustCompile(`(?s)(<f\b[^>]*>)(.*?)(</f>)`)
	reExcelCachedVal  = regexp.MustCompile(`(?s)<v>.*?</v>`)
	reExcelValTag     = regexp.MustCompile(`(?s)(<v\b[^>]*>)(.*?)(</v>)`)
	reExcelDefinedNm  = regexp.MustCompile(`(?s)(<definedName\b[^>]*>)(.*?)(</definedName>)`)
	reExcelTableForm  = regexp.MustCompile(`(?s)(<(?:calculatedColumnFormula|totalsRowFormula)\b[^>]*>)(.*?)(</(?:calculatedColumnFormula|totalsRowFormula)>)`)
	reExcelNameAttrs  = regexp.MustCompile(`\b(name|displayName|caption|sheet|sourceFile)="([^"]*)"`)
	reFormulaQuote    = regexp.MustCompile(`"([^"\r\n]{2,})"`)
)

func ooxmlAllTargetPairs(ext, cleanName string) [][2]string {
	lower := strings.ToLower(strings.ReplaceAll(cleanName, "\\", "/"))
	if !strings.HasSuffix(lower, ".xml") {
		return nil
	}
	switch ext {
	case ".docx":
		if lower == "word/document.xml" ||
			lower == "word/footnotes.xml" ||
			lower == "word/endnotes.xml" ||
			lower == "word/comments.xml" ||
			strings.HasPrefix(lower, "word/header") ||
			strings.HasPrefix(lower, "word/footer") {
			return [][2]string{{"w:p", "w:t"}, {"w:p", "w:delText"}, {"a:p", "a:t"}}
		}
		if strings.HasPrefix(lower, "word/charts/") || strings.HasPrefix(lower, "word/diagrams/") {
			return [][2]string{{"a:p", "a:t"}}
		}
	case ".pptx":
		if strings.HasPrefix(lower, "ppt/slides/slide") ||
			strings.HasPrefix(lower, "ppt/notesslides/notesslide") ||
			strings.HasPrefix(lower, "ppt/comments/comment") ||
			strings.HasPrefix(lower, "ppt/charts/") ||
			strings.HasPrefix(lower, "ppt/diagrams/") ||
			strings.HasPrefix(lower, "ppt/slidelayouts/") ||
			strings.HasPrefix(lower, "ppt/slidemasters/") {
			return [][2]string{{"a:p", "a:t"}}
		}
	case ".xlsx", ".xlsm":
		switch {
		case lower == "xl/sharedstrings.xml":
			return [][2]string{{"si", "t"}}
		case strings.HasPrefix(lower, "xl/worksheets/sheet"):
			return [][2]string{{"is", "t"}}
		case strings.HasPrefix(lower, "xl/comments"):
			return [][2]string{{"text", "t"}}
		case strings.HasPrefix(lower, "xl/threadedcomments/"):
			return [][2]string{{"threadedComment", "text"}}
		case strings.HasPrefix(lower, "xl/drawings/") || strings.HasPrefix(lower, "xl/charts/"):
			return [][2]string{{"a:p", "a:t"}}
		}
	}
	return nil
}

// WriteRedactedOOXMLWithAudit creates a lossless, metadata-scrubbed, recursively verified
// redacted OOXML file (.docx/.xlsx/.xlsm/.pptx) at dstPath, then runs an independent
// full-archive post-redaction audit before committing. Fails closed on any leak or error.
func (s *Service) WriteRedactedOOXMLWithAudit(srcPath, dstPath string) (FileRedactReport, error) {
	report := FileRedactReport{
		SourcePath:     srcPath,
		OutputPath:     dstPath,
		OutputName:     filepath.Base(dstPath),
		CategoryCounts: make(map[string]int),
	}
	zr, closer, err := openZipSharedRead(srcPath)
	if err != nil {
		return report, fmt.Errorf("打开 Office 文件失败（文件可能已加密或损坏）: %w", err)
	}
	defer closer.Close()

	ext := strings.ToLower(filepath.Ext(srcPath))
	outBytes, hits, scrubbed, unredactedMedia, err := s.redactOOXMLZipReader(zr, ext, 0)
	if err != nil {
		return report, err
	}
	report.HitTotal = hits
	report.ScrubbedMetadata = scrubbed
	report.UnredactedMediaCount = unredactedMedia
	if unredactedMedia > 0 {
		report.Warnings = append(report.Warnings, fmt.Sprintf("文档内嵌 %d 个未经过识图打码的媒体文件，建议开启图片 OCR 自动打码或人工复核", unredactedMedia))
	}

	if err := writeFileAtomic(dstPath, outBytes); err != nil {
		return report, err
	}

	// Verify ZIP integrity + independent full-archive post-redaction audit.
	if vr, err := zip.OpenReader(dstPath); err != nil {
		_ = os.Remove(dstPath)
		return report, fmt.Errorf("导出归档自检失败: %w", err)
	} else {
		_ = vr.Close()
	}

	audit := s.auditRedactedFileWithExt(dstPath, ext)
	report.AuditPassed = audit.Passed
	report.AuditBlockedReason = audit.BlockedReason
	if !audit.Passed {
		_ = os.Remove(dstPath)
		return report, fmt.Errorf("二次回扫安全拦截: %s", audit.BlockedReason)
	}
	return report, nil
}

func (s *Service) redactOOXMLBytesRecursive(ext string, raw []byte, depth int) ([]byte, int, int, int, error) {
	if depth > maxEmbeddedOOXMLDepth {
		return nil, 0, 0, 0, errors.New("内嵌 Office 对象嵌套过深，已拦截导出")
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, 0, 0, 0, fmt.Errorf("解析内嵌 Office 文档失败: %w", err)
	}
	return s.redactOOXMLZipReader(zr, ext, depth)
}

func (s *Service) redactOOXMLZipReader(zr *zip.Reader, ext string, depth int) ([]byte, int, int, int, error) {
	var outBuf bytes.Buffer
	zw := zip.NewWriter(&outBuf)

	totalHits := 0
	totalScrubbed := 0
	unredactedMedia := 0
	cellCache := make(map[string]RedactResult, 256)
	seen := make(map[string]struct{}, len(zr.File))

	s.mu.RLock()
	imgRedactor := s.imageRedactor
	s.mu.RUnlock()

	// Pre-compute Excel sheet rename map from xl/workbook.xml so worksheet/definedName/table/pivot formulas
	// stay valid when sensitive sheet names are redacted.
	var sheetRenames map[string]string
	var workbookPrePatched []byte
	var workbookPreHits int
	if ext == ".xlsx" || ext == ".xlsm" {
		for _, f := range zr.File {
			if strings.ToLower(normalizeOOXMLZipName(f.Name)) == "xl/workbook.xml" {
				if rc, err := f.Open(); err == nil {
					if rawWB, rErr := io.ReadAll(rc); rErr == nil {
						patched, hits, renames := s.scrubExcelWorkbook(rawWB)
						sheetRenames = renames
						if hits > 0 && validateXMLBytes(patched) == nil {
							workbookPrePatched = patched
							workbookPreHits = hits
						}
					}
					_ = rc.Close()
				}
				break
			}
		}
	}

	for _, f := range zr.File {
		cleanName := normalizeOOXMLZipName(f.Name)
		if cleanName == "" || f.FileInfo().IsDir() || strings.HasSuffix(cleanName, "/") {
			continue
		}
		if _, dup := seen[cleanName]; dup {
			continue
		}
		seen[cleanName] = struct{}{}

		lower := strings.ToLower(cleanName)

		// Fail-Closed block on opaque VBA macro binaries (can conceal credentials/business logic).
		if strings.HasSuffix(lower, "vbaproject.bin") {
			_ = zw.Close()
			return nil, 0, 0, 0, errors.New("文档包含宏代码（vbaProject.bin），可能暗藏敏感信息，已按安全策略拦截导出")
		}

		// Strip stealth leak vectors: embedded thumbnails and customXml blobs.
		if strings.HasPrefix(lower, "docprops/thumbnail") || strings.HasPrefix(lower, "customxml/") {
			totalScrubbed++
			continue
		}

		rc, err := f.Open()
		if err != nil {
			_ = zw.Close()
			return nil, 0, 0, 0, err
		}
		raw, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			_ = zw.Close()
			return nil, 0, 0, 0, err
		}

		// Handle embedded Office objects: recurse into OOXML, Fail-Closed on opaque binaries.
		if strings.HasPrefix(lower, "word/embeddings/") ||
			strings.HasPrefix(lower, "xl/embeddings/") ||
			strings.HasPrefix(lower, "ppt/embeddings/") {
			embExt := strings.ToLower(filepath.Ext(lower))
			switch embExt {
			case ".xlsx", ".xlsm", ".docx", ".pptx":
				patchedEmb, embHits, embScrub, embMedia, err := s.redactOOXMLBytesRecursive(embExt, raw, depth+1)
				if err != nil {
					_ = zw.Close()
					return nil, 0, 0, 0, fmt.Errorf("内嵌对象 %s 脱敏失败: %w", filepath.Base(cleanName), err)
				}
				totalHits += embHits
				totalScrubbed += embScrub
				unredactedMedia += embMedia
				if err := writeCleanZipEntry(zw, cleanName, patchedEmb, f.Modified); err != nil {
					_ = zw.Close()
					return nil, 0, 0, 0, err
				}
				continue
			default:
				_ = zw.Close()
				return nil, 0, 0, 0, fmt.Errorf("文档包含无法自动脱敏的嵌入式对象 (%s)，已按安全策略拦截导出", filepath.Base(cleanName))
			}
		}

		// Audit/redact embedded media/* assets (word/media/, xl/media/, ppt/media/).
		if strings.HasPrefix(lower, "word/media/") || strings.HasPrefix(lower, "xl/media/") || strings.HasPrefix(lower, "ppt/media/") {
			mediaExt := strings.ToLower(filepath.Ext(lower))
			if mediaExt == ".svg" {
				redSVG, svgHits := s.RedactHTMLDocument(decodeTextBytes(raw))
				totalHits += svgHits
				if err := writeCleanZipEntry(zw, cleanName, []byte(redSVG), f.Modified); err != nil {
					_ = zw.Close()
					return nil, 0, 0, 0, err
				}
				continue
			}
			if isImageExtension(mediaExt) && imgRedactor != nil && len(raw) > 0 {
				redImg, imgHits, rErr := imgRedactor(raw)
				if rErr != nil {
					_ = zw.Close()
					return nil, 0, 0, 0, fmt.Errorf("内嵌图片 %s 识图打码失败: %w", filepath.Base(cleanName), rErr)
				}
				totalHits += imgHits
				totalScrubbed++
				if err := writeCleanZipEntry(zw, cleanName, redImg, f.Modified); err != nil {
					_ = zw.Close()
					return nil, 0, 0, 0, err
				}
				continue
			}
			unredactedMedia++
			if err := writeCleanZipEntry(zw, cleanName, raw, f.Modified); err != nil {
				_ = zw.Close()
				return nil, 0, 0, 0, err
			}
			continue
		}

		payload := raw

		// 1. Metadata scrubbing (docProps/core.xml, app.xml, custom.xml)
		switch lower {
		case "docprops/core.xml":
			cleaned, n := scrubCorePropsXML(payload)
			if n > 0 {
				payload = cleaned
				totalScrubbed += n
			}
		case "docprops/app.xml":
			cleaned, n := scrubAppPropsXML(payload)
			if n > 0 {
				payload = cleaned
				totalScrubbed += n
			}
		case "docprops/custom.xml":
			payload = []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/custom-properties"></Properties>`)
			totalScrubbed++
		case "[content_types].xml":
			cleaned := reStrippedPartOverride.ReplaceAll(payload, nil)
			if !bytes.Equal(cleaned, payload) && validateXMLBytes(cleaned) == nil {
				payload = cleaned
				totalScrubbed++
			}
		}

		// 2. Clean stripped-part relationships (customXml, thumbnails) and external URLs across ALL .rels files
		// (including _rels/.rels, word/_rels/document.xml.rels, xl/_rels/workbook.xml.rels, etc.) so Word/Excel/PPT
		// never encounter dangling relationships or "unreadable content" recovery dialogs.
		if strings.HasSuffix(lower, ".rels") {
			cleaned := reThumbnailRel.ReplaceAll(payload, nil)
			cleaned = reCustomXMLRel.ReplaceAll(cleaned, nil)
			if !bytes.Equal(cleaned, payload) && validateXMLBytes(cleaned) == nil {
				payload = cleaned
				totalScrubbed++
			}
			urlCleaned, n := s.scrubRelsExternalTargets(payload)
			if n > 0 && validateXMLBytes(urlCleaned) == nil {
				payload = urlCleaned
				totalHits += n
			}
		}

		// 3. Redact primary XML text runs (including Word <w:delText>, DrawingML <a:t>, charts, diagrams).
		for _, pair := range ooxmlAllTargetPairs(ext, cleanName) {
			patched, hits := s.redactXMLContainersCached(payload, pair[0], pair[1], cellCache)
			if hits > 0 {
				if err := validateXMLBytes(patched); err != nil {
					_ = zw.Close()
					return nil, 0, 0, 0, fmt.Errorf("脱敏后 XML 校验失败 (%s): %w", cleanName, err)
				}
				payload = patched
				totalHits += hits
			}
		}

		// 4. Excel workbook sheet names, definedNames, formulas, cached string values, connections,
		// externalLinks, tables, and pivotCache definitions/records.
		if ext == ".xlsx" || ext == ".xlsm" {
			switch {
			case lower == "xl/workbook.xml":
				if workbookPrePatched != nil {
					payload = workbookPrePatched
					totalHits += workbookPreHits
				}
			case lower == "xl/connections.xml":
				payload = []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><connections xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"/>`)
				totalScrubbed++
			case strings.HasPrefix(lower, "xl/worksheets/sheet") && strings.HasSuffix(lower, ".xml"):
				patched, hits := s.scrubExcelWorksheetCells(payload, sheetRenames)
				if hits > 0 && validateXMLBytes(patched) == nil {
					payload = patched
					totalHits += hits
				}
			case strings.HasPrefix(lower, "xl/externallinks/") && strings.HasSuffix(lower, ".xml"):
				patched, hits := s.scrubExcelExternalLinkXML(payload)
				if hits > 0 && validateXMLBytes(patched) == nil {
					payload = patched
					totalHits += hits
					totalScrubbed++
				}
			case strings.HasPrefix(lower, "xl/tables/") && strings.HasSuffix(lower, ".xml"):
				patched, hits := s.scrubExcelTableXML(payload, sheetRenames)
				if hits > 0 && validateXMLBytes(patched) == nil {
					payload = patched
					totalHits += hits
					totalScrubbed++
				}
			case strings.HasPrefix(lower, "xl/pivotcache/") && strings.HasSuffix(lower, ".xml"):
				patched, hits := s.scrubExcelPivotXML(payload, sheetRenames)
				if hits > 0 && validateXMLBytes(patched) == nil {
					payload = patched
					totalHits += hits
					totalScrubbed++
				}
			case strings.HasPrefix(lower, "xl/charts/") && strings.HasSuffix(lower, ".xml") && len(sheetRenames) > 0:
				patched, changed := rewriteExcelFormulaTagsSheetRefs(payload, sheetRenames)
				if changed && validateXMLBytes(patched) == nil {
					payload = patched
				}
			}
		}

		// 5. Scrub author/initials attributes on comments, tracked changes & persons tables.
		if strings.HasSuffix(lower, ".xml") &&
			(strings.Contains(lower, "comment") || lower == "word/document.xml" || strings.HasPrefix(lower, "xl/persons/")) {
			cleaned, n := scrubAuthorAttributes(payload)
			if n > 0 && validateXMLBytes(cleaned) == nil {
				payload = cleaned
				totalScrubbed += n
			}
		}

		if err := writeCleanZipEntry(zw, cleanName, payload, f.Modified); err != nil {
			_ = zw.Close()
			return nil, 0, 0, 0, err
		}
	}

	if err := zw.Close(); err != nil {
		return nil, 0, 0, 0, err
	}
	return outBuf.Bytes(), totalHits, totalScrubbed, unredactedMedia, nil
}

func scrubCorePropsXML(data []byte) ([]byte, int) {
	count := 0
	out := reCorePropTags.ReplaceAllFunc(data, func(m []byte) []byte {
		sub := reCorePropTags.FindSubmatch(m)
		if len(sub) != 4 || len(bytes.TrimSpace(sub[2])) == 0 {
			return m
		}
		count++
		var b bytes.Buffer
		b.Write(sub[1])
		b.Write(sub[3])
		return b.Bytes()
	})
	return out, count
}

func scrubAppPropsXML(data []byte) ([]byte, int) {
	count := 0
	out := reAppPropTags.ReplaceAllFunc(data, func(m []byte) []byte {
		sub := reAppPropTags.FindSubmatch(m)
		if len(sub) != 4 || len(bytes.TrimSpace(sub[2])) == 0 {
			return m
		}
		count++
		var b bytes.Buffer
		b.Write(sub[1])
		b.Write(sub[3])
		return b.Bytes()
	})
	return out, count
}

func scrubAuthorAttributes(data []byte) ([]byte, int) {
	count := 0
	out := reAuthorAttr.ReplaceAllFunc(data, func(m []byte) []byte {
		sub := reAuthorAttr.FindSubmatch(m)
		if len(sub) != 3 || len(bytes.TrimSpace(sub[2])) == 0 {
			return m
		}
		val := strings.TrimSpace(string(sub[2]))
		if val == "匿名" || val == "AN" {
			return m
		}
		count++
		attr := string(sub[1])
		if strings.HasSuffix(strings.ToLower(attr), "initials") {
			return []byte(attr + `="AN"`)
		}
		return []byte(attr + `="匿名"`)
	})
	return out, count
}

func sanitizeRedactedURLForOPC(raw string) string {
	// Microsoft Word's OPC loader rejects raw non-ASCII delimiters (`⟪`/`⟫`) or whitespace
	// inside `.rels` Target URI attributes. Convert tokens to RFC 3986 ASCII-safe slugs.
	sanitized := reAnyToken.ReplaceAllStringFunc(raw, func(tok string) string {
		inner := strings.TrimPrefix(strings.TrimSuffix(tok, "⟫"), "⟪")
		var b strings.Builder
		for _, r := range strings.ToLower(inner) {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
				b.WriteRune(r)
			}
		}
		slug := b.String()
		if slug == "" {
			slug = "redacted"
		}
		return slug + ".invalid"
	})
	sanitized = strings.ReplaceAll(sanitized, " ", "%20")
	return sanitized
}

func (s *Service) scrubRelsExternalTargets(data []byte) ([]byte, int) {
	hits := 0
	out := reRelsTargetAttr.ReplaceAllFunc(data, func(m []byte) []byte {
		sub := reRelsTargetAttr.FindSubmatch(m)
		if len(sub) != 4 {
			return m
		}
		decoded := html.UnescapeString(string(sub[2]))
		res := s.redactor.redactText(decoded, false, true)
		if res.HitCount == 0 {
			return m
		}
		hits += res.HitCount
		var b bytes.Buffer
		b.Write(sub[1])
		b.WriteString(xmlEscapeString(sanitizeRedactedURLForOPC(res.RedactedText)))
		b.Write(sub[3])
		return b.Bytes()
	})
	return out, hits
}

func sanitizeExcelSheetName(name string, used map[string]struct{}) string {
	repl := strings.NewReplacer(":", "_", "\\", "_", "/", "_", "?", "_", "*", "_", "[", "(", "]", ")")
	clean := strings.TrimSpace(repl.Replace(name))
	if clean == "" {
		clean = "Sheet"
	}
	runes := []rune(clean)
	if len(runes) > 31 {
		clean = string(runes[:31])
	}
	cand := clean
	for idx := 2; ; idx++ {
		key := strings.ToLower(cand)
		if _, dup := used[key]; !dup {
			used[key] = struct{}{}
			return cand
		}
		suffix := fmt.Sprintf("_%d", idx)
		maxBase := 31 - len([]rune(suffix))
		baseRunes := []rune(clean)
		if len(baseRunes) > maxBase {
			baseRunes = baseRunes[:maxBase]
		}
		cand = string(baseRunes) + suffix
	}
}

func quoteExcelSheetNameForFormula(name string) string {
	escaped := strings.ReplaceAll(name, "'", "''")
	return "'" + escaped + "'"
}

func rewriteExcelSheetRefs(formula string, renames map[string]string) (string, bool) {
	if len(renames) == 0 || !strings.Contains(formula, "!") {
		return formula, false
	}
	// Replace longest sheet names first to prevent partial prefix substitution.
	keys := make([]string, 0, len(renames))
	for oldName := range renames {
		keys = append(keys, oldName)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })

	cur := formula
	changed := false
	for _, oldName := range keys {
		newName := renames[oldName]
		if oldName == "" || newName == "" || oldName == newName {
			continue
		}
		quotedOld := quoteExcelSheetNameForFormula(oldName) + "!"
		quotedNew := quoteExcelSheetNameForFormula(newName) + "!"
		if strings.Contains(cur, quotedOld) {
			cur = strings.ReplaceAll(cur, quotedOld, quotedNew)
			changed = true
		}
		bareOld := oldName + "!"
		if strings.Contains(cur, bareOld) {
			cur = strings.ReplaceAll(cur, bareOld, quotedNew)
			changed = true
		}
	}
	return cur, changed
}

func rewriteExcelFormulaTagsSheetRefs(data []byte, renames map[string]string) ([]byte, bool) {
	if len(renames) == 0 || !bytes.Contains(data, []byte("<f")) {
		return data, false
	}
	changed := false
	out := reExcelFormulaTag.ReplaceAllFunc(data, func(m []byte) []byte {
		sub := reExcelFormulaTag.FindSubmatch(m)
		if len(sub) != 4 {
			return m
		}
		decoded := html.UnescapeString(string(sub[2]))
		next, ok := rewriteExcelSheetRefs(decoded, renames)
		if !ok {
			return m
		}
		changed = true
		var b bytes.Buffer
		b.Write(sub[1])
		b.WriteString(xmlEscapeString(next))
		b.Write(sub[3])
		return b.Bytes()
	})
	return out, changed
}

func (s *Service) scrubExcelWorkbook(data []byte) ([]byte, int, map[string]string) {
	hits := 0
	used := make(map[string]struct{})
	renames := make(map[string]string)

	out := reSheetNameAttr.ReplaceAllFunc(data, func(m []byte) []byte {
		sub := reSheetNameAttr.FindSubmatch(m)
		if len(sub) != 4 {
			return m
		}
		decoded := html.UnescapeString(string(sub[2]))
		res := s.redactor.redactText(decoded, false, true)
		if res.HitCount == 0 {
			used[strings.ToLower(decoded)] = struct{}{}
			return m
		}
		hits += res.HitCount
		safe := sanitizeExcelSheetName(res.RedactedText, used)
		renames[decoded] = safe
		var b bytes.Buffer
		b.Write(sub[1])
		b.WriteString(xmlEscapeString(safe))
		b.Write(sub[3])
		return b.Bytes()
	})

	// Scrub <definedName name="...">formula_or_value</definedName>
	out = reExcelDefinedNm.ReplaceAllFunc(out, func(m []byte) []byte {
		sub := reExcelDefinedNm.FindSubmatch(m)
		if len(sub) != 4 {
			return m
		}
		openTag := sub[1]
		localHits := 0
		openTag = reExcelNameAttrs.ReplaceAllFunc(openTag, func(am []byte) []byte {
			as := reExcelNameAttrs.FindSubmatch(am)
			if len(as) != 3 {
				return am
			}
			dec := html.UnescapeString(string(as[2]))
			r := s.redactor.redactText(dec, false, true)
			if r.HitCount == 0 {
				return am
			}
			localHits += r.HitCount
			safe := sanitizeExcelDefinedName(r.RedactedText)
			return []byte(string(as[1]) + `="` + xmlEscapeString(safe) + `"`)
		})
		bodyDec := html.UnescapeString(string(sub[2]))
		nextBody, refChanged := rewriteExcelSheetRefs(bodyDec, renames)
		bodyRed := s.redactor.redactText(nextBody, false, true)
		if bodyRed.HitCount > 0 {
			localHits += bodyRed.HitCount
			nextBody = bodyRed.RedactedText
		}
		if localHits == 0 && !refChanged {
			return m
		}
		hits += localHits
		var b bytes.Buffer
		b.Write(openTag)
		b.WriteString(xmlEscapeString(nextBody))
		b.Write(sub[3])
		return b.Bytes()
	})
	return out, hits, renames
}

func sanitizeExcelDefinedName(s string) string {
	var b strings.Builder
	for i, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if r >= 0x4e00 && r <= 0x9fff {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	res := strings.Trim(b.String(), "_")
	if res == "" {
		return "_redacted_name"
	}
	return res
}

// replaceExcelCellBlocks scans individual non-nested `<c ...>...</c>` XML cell blocks
// linearly without greedy cross-cell regex backtracking.
func replaceExcelCellBlocks(data []byte, fn func(cell []byte) []byte) []byte {
	n := len(data)
	var out bytes.Buffer
	out.Grow(n)
	cursor := 0
	for i := 0; i < n; {
		idx := bytes.Index(data[i:], []byte("<c"))
		if idx < 0 {
			break
		}
		pos := i + idx
		if pos+2 >= n {
			break
		}
		next := data[pos+2]
		if next != '>' && next != ' ' && next != '\t' && next != '\n' && next != '\r' && next != '/' {
			i = pos + 2
			continue
		}
		gt := bytes.IndexByte(data[pos:], '>')
		if gt < 0 {
			break
		}
		tagEnd := pos + gt
		if tagEnd > pos && data[tagEnd-1] == '/' {
			// Self-closing <c .../>
			i = tagEnd + 1
			continue
		}
		closeIdx := bytes.Index(data[tagEnd+1:], []byte("</c>"))
		if closeIdx < 0 {
			break
		}
		cellEnd := tagEnd + 1 + closeIdx + len("</c>")
		cell := data[pos:cellEnd]
		replaced := fn(cell)
		out.Write(data[cursor:pos])
		out.Write(replaced)
		cursor = cellEnd
		i = cellEnd
	}
	if cursor == 0 {
		return data
	}
	out.Write(data[cursor:])
	return out.Bytes()
}

func (s *Service) scrubExcelWorksheetCells(data []byte, sheetRenames map[string]string) ([]byte, int) {
	if !bytes.Contains(data, []byte("<c")) {
		return data, 0
	}
	hits := 0
	out := replaceExcelCellBlocks(data, func(cell []byte) []byte {
		cellChanged := false
		cur := cell

		// 1. Scrub formula string literals & update renamed sheet references inside <f>...</f>.
		if bytes.Contains(cur, []byte("<f")) {
			formulaChanged := false
			cur = reExcelFormulaTag.ReplaceAllFunc(cur, func(fm []byte) []byte {
				sub := reExcelFormulaTag.FindSubmatch(fm)
				if len(sub) != 4 {
					return fm
				}
				formulaDecoded := html.UnescapeString(string(sub[2]))
				nextFormula, refUpdated := rewriteExcelSheetRefs(formulaDecoded, sheetRenames)
				formulaHits := 0
				nextFormula = reFormulaQuote.ReplaceAllStringFunc(nextFormula, func(lit string) string {
					inner := lit[1 : len(lit)-1]
					res := s.redactor.redactText(inner, false, true)
					if res.HitCount == 0 {
						return lit
					}
					formulaHits += res.HitCount
					return `"` + res.RedactedText + `"`
				})
				if formulaHits == 0 && !refUpdated {
					return fm
				}
				hits += formulaHits
				formulaChanged = true
				var b bytes.Buffer
				b.Write(sub[1])
				b.WriteString(xmlEscapeString(nextFormula))
				b.Write(sub[3])
				return b.Bytes()
			})
			if formulaChanged {
				cellChanged = true
				// Strip cached <v>...</v> so stale plaintext formula result never leaks.
				cur = reExcelCachedVal.ReplaceAll(cur, nil)
			}
		}

		// 2. Scrub cached string cell values `<c ... t="str"...><v>...</v></c>`.
		if bytes.Contains(cur, []byte(`t="str"`)) && bytes.Contains(cur, []byte("<v")) {
			cur = reExcelValTag.ReplaceAllFunc(cur, func(vm []byte) []byte {
				sub := reExcelValTag.FindSubmatch(vm)
				if len(sub) != 4 {
					return vm
				}
				decoded := html.UnescapeString(string(sub[2]))
				res := s.RedactText(decoded)
				if res.HitCount == 0 {
					return vm
				}
				hits += res.HitCount
				cellChanged = true
				var b bytes.Buffer
				b.Write(sub[1])
				b.WriteString(xmlEscapeString(res.RedactedText))
				b.Write(sub[3])
				return b.Bytes()
			})
		}

		if !cellChanged {
			return cell
		}
		return cur
	})
	return out, hits
}

func (s *Service) scrubExcelExternalLinkXML(data []byte) ([]byte, int) {
	hits := 0
	out := reExcelValTag.ReplaceAllFunc(data, func(vm []byte) []byte {
		sub := reExcelValTag.FindSubmatch(vm)
		if len(sub) != 4 {
			return vm
		}
		res := s.RedactText(html.UnescapeString(string(sub[2])))
		if res.HitCount == 0 {
			return vm
		}
		hits += res.HitCount
		var b bytes.Buffer
		b.Write(sub[1])
		b.WriteString(xmlEscapeString(res.RedactedText))
		b.Write(sub[3])
		return b.Bytes()
	})
	out, h2 := s.scrubExcelPivotXML(out, nil)
	return out, hits + h2
}

func (s *Service) scrubExcelTableXML(data []byte, sheetRenames map[string]string) ([]byte, int) {
	hits := 0
	out := reExcelNameAttrs.ReplaceAllFunc(data, func(m []byte) []byte {
		sub := reExcelNameAttrs.FindSubmatch(m)
		if len(sub) != 3 {
			return m
		}
		res := s.redactor.redactText(html.UnescapeString(string(sub[2])), false, true)
		if res.HitCount == 0 {
			return m
		}
		hits += res.HitCount
		return []byte(string(sub[1]) + `="` + xmlEscapeString(res.RedactedText) + `"`)
	})
	out = reExcelTableForm.ReplaceAllFunc(out, func(m []byte) []byte {
		sub := reExcelTableForm.FindSubmatch(m)
		if len(sub) != 4 {
			return m
		}
		decoded := html.UnescapeString(string(sub[2]))
		next, refChanged := rewriteExcelSheetRefs(decoded, sheetRenames)
		res := s.redactor.redactText(next, false, true)
		if res.HitCount == 0 && !refChanged {
			return m
		}
		hits += res.HitCount
		if res.HitCount > 0 {
			next = res.RedactedText
		}
		var b bytes.Buffer
		b.Write(sub[1])
		b.WriteString(xmlEscapeString(next))
		b.Write(sub[3])
		return b.Bytes()
	})
	return out, hits
}

func (s *Service) scrubExcelPivotXML(data []byte, sheetRenames map[string]string) ([]byte, int) {
	hits := 0
	out := rePivotStrValAttr.ReplaceAllFunc(data, func(m []byte) []byte {
		sub := rePivotStrValAttr.FindSubmatch(m)
		if len(sub) != 4 {
			return m
		}
		decoded := html.UnescapeString(string(sub[2]))
		res := s.redactor.redactText(decoded, false, true)
		if res.HitCount == 0 {
			return m
		}
		hits += res.HitCount
		var b bytes.Buffer
		b.Write(sub[1])
		b.WriteString(xmlEscapeString(res.RedactedText))
		b.Write(sub[3])
		return b.Bytes()
	})
	out = reExcelNameAttrs.ReplaceAllFunc(out, func(m []byte) []byte {
		sub := reExcelNameAttrs.FindSubmatch(m)
		if len(sub) != 3 {
			return m
		}
		attr := string(sub[1])
		decoded := html.UnescapeString(string(sub[2]))
		if strings.EqualFold(attr, "sheet") && len(sheetRenames) > 0 {
			if renamed, ok := sheetRenames[decoded]; ok {
				hits++
				return []byte(attr + `="` + xmlEscapeString(renamed) + `"`)
			}
		}
		res := s.redactor.redactText(decoded, false, true)
		if res.HitCount == 0 {
			return m
		}
		hits += res.HitCount
		return []byte(attr + `="` + xmlEscapeString(res.RedactedText) + `"`)
	})
	return out, hits
}

// AuditRedactedFile performs an independent Post-Redaction Audit over an already-written
// output file. For OOXML/XMind archives it inspects EVERY XML/RELS/JSON member inside the ZIP;
// for text files it scans the full text. Any remaining dictionary plaintext or high-risk secret
// triggers a Fail-Closed block.
func (s *Service) AuditRedactedFile(path string) PostAuditResult {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".tmp" {
		ext = strings.ToLower(filepath.Ext(strings.TrimSuffix(path, filepath.Ext(path))))
	}
	return s.auditRedactedFileWithExt(path, ext)
}

func (s *Service) auditRedactedFileWithExt(path, ext string) PostAuditResult {
	s.mu.RLock()
	entries := append([]RedactionEntry(nil), s.dictEntries...)
	rules := s.rules
	s.mu.RUnlock()

	plainNeedles := make([]string, 0, len(entries))
	for _, e := range entries {
		p := strings.TrimSpace(e.Plaintext)
		if len([]rune(p)) >= 2 {
			plainNeedles = append(plainNeedles, strings.ToLower(p))
		}
	}
	sort.Slice(plainNeedles, func(i, j int) bool { return len(plainNeedles[i]) > len(plainNeedles[j]) })

	checkText := func(partLabel, text string) (bool, string) {
		if strings.TrimSpace(text) == "" {
			return true, ""
		}
		// Strip valid redacted ⟪...⟫ tokens first so semantic aliases never false-positive.
		cleaned := reAnyToken.ReplaceAllString(text, " ")
		lower := strings.ToLower(cleaned)
		for _, needle := range plainNeedles {
			if strings.Contains(lower, needle) {
				return false, fmt.Sprintf("检测到词库明文残留（部件: %s）", partLabel)
			}
		}
		if rules.Secret {
			for _, pat := range reSecretPatterns {
				if pat.MatchString(cleaned) {
					return false, fmt.Sprintf("检测到高危凭证残留（部件: %s）", partLabel)
				}
			}
		}
		if hit, cat := s.redactor.DetectAnySensitive(cleaned); hit {
			return false, fmt.Sprintf("检测到未脱敏的%s残留（部件: %s）", CategoryDisplayName(cat), partLabel)
		}
		return true, ""
	}

	ext = strings.ToLower(ext)
	switch ext {
	case ".docx", ".xlsx", ".xlsm", ".pptx", ".xmind":
		zr, err := zip.OpenReader(path)
		if err != nil {
			return PostAuditResult{Passed: false, BlockedReason: "脱敏产物 ZIP 损坏无法回扫"}
		}
		defer zr.Close()
		parts := 0
		for _, f := range zr.File {
			lower := strings.ToLower(normalizeOOXMLZipName(f.Name))
			if strings.HasPrefix(lower, "docprops/thumbnail") || strings.HasPrefix(lower, "customxml/") || strings.HasSuffix(lower, "vbaproject.bin") {
				return PostAuditResult{Passed: false, BlockedReason: fmt.Sprintf("检测到未清除的隐形元数据或宏部件 (%s)", f.Name)}
			}
			if !strings.HasSuffix(lower, ".xml") && !strings.HasSuffix(lower, ".rels") && !strings.HasSuffix(lower, ".json") && !strings.HasSuffix(lower, ".svg") {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return PostAuditResult{Passed: false, BlockedReason: "无法读取归档部件进行安全回扫"}
			}
			raw, err := io.ReadAll(rc)
			_ = rc.Close()
			if err != nil {
				return PostAuditResult{Passed: false, BlockedReason: "无法读取归档部件进行安全回扫"}
			}
			parts++
			extracted := extractAllXMLTextAndSensitiveAttrs(raw)
			if strings.HasSuffix(lower, ".json") {
				extracted = string(raw)
			}
			if ok, reason := checkText(f.Name, extracted); !ok {
				return PostAuditResult{Passed: false, BlockedReason: reason, ScannedParts: parts}
			}
		}
		return PostAuditResult{Passed: true, ScannedParts: parts}
	case ".pdf":
		raw, err := os.ReadFile(path)
		if err != nil {
			return PostAuditResult{Passed: false, BlockedReason: "无法读取脱敏 PDF 进行安全回扫"}
		}
		if len(raw) < 5 || !bytes.HasPrefix(raw, []byte("%PDF-")) {
			return PostAuditResult{Passed: false, BlockedReason: "脱敏产物不是有效 PDF 文件"}
		}
		insp, ok := InspectPDFBytesWithPDFium(raw)
		if !ok {
			return PostAuditResult{Passed: false, BlockedReason: "PDF 解析引擎不可用，无法执行二次安全回扫，已按安全策略拦截"}
		}
		if insp.Encrypted {
			return PostAuditResult{Passed: false, BlockedReason: "脱敏产物 PDF 异常加密"}
		}
		for _, p := range insp.Pages {
			if okText, reason := checkText(fmt.Sprintf("page-%d", p.PageNum), p.Text); !okText {
				return PostAuditResult{Passed: false, BlockedReason: reason, ScannedParts: p.PageNum}
			}
		}
		return PostAuditResult{Passed: true, ScannedParts: insp.PageCount}
	case ".drawio", ".dio", ".svg", ".xml", ".html", ".htm":
		raw, err := os.ReadFile(path)
		if err != nil {
			return PostAuditResult{Passed: false, BlockedReason: "无法读取脱敏产物进行安全回扫"}
		}
		if !utf8.Valid(raw) {
			return PostAuditResult{Passed: false, BlockedReason: "脱敏产物编码异常，已拦截"}
		}
		extracted := extractAllXMLTextAndSensitiveAttrs(raw)
		if ok, reason := checkText(filepath.Base(path), extracted); !ok {
			return PostAuditResult{Passed: false, BlockedReason: reason, ScannedParts: 1}
		}
		return PostAuditResult{Passed: true, ScannedParts: 1}
	default:
		raw, err := os.ReadFile(path)
		if err != nil {
			return PostAuditResult{Passed: false, BlockedReason: "无法读取脱敏产物进行安全回扫"}
		}
		if !utf8.Valid(raw) {
			// Images (redacted via OCR pixel overwrite) pass as binary media once verified non-empty.
			if isImageExtension(ext) && len(raw) > 0 {
				return PostAuditResult{Passed: true, ScannedParts: 1}
			}
			return PostAuditResult{Passed: false, BlockedReason: "非文本二进制文件未经受控脱敏，已拦截"}
		}
		if ok, reason := checkText(filepath.Base(path), string(raw)); !ok {
			return PostAuditResult{Passed: false, BlockedReason: reason, ScannedParts: 1}
		}
		return PostAuditResult{Passed: true, ScannedParts: 1}
	}
}

func extractAllXMLTextAndSensitiveAttrs(raw []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = false
	dec.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	var out strings.Builder
	out.Grow(len(raw) / 2)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.CharData:
			if len(bytes.TrimSpace(t)) > 0 {
				out.Write(t)
				out.WriteByte('\n')
			}
		case xml.StartElement:
			for _, a := range t.Attr {
				lname := strings.ToLower(a.Name.Local)
				if lname == "name" || lname == "v" || lname == "target" || lname == "author" ||
					lname == "displayname" || lname == "value" || lname == "label" ||
					lname == "title" || lname == "alt" || lname == "content" ||
					lname == "placeholder" || lname == "href" || strings.HasPrefix(lname, "data-") {
					if strings.TrimSpace(a.Value) != "" {
						out.WriteString(a.Value)
						out.WriteByte('\n')
					}
				}
			}
		}
	}
	return out.String()
}

func isImageExtension(ext string) bool {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".webp", ".bmp", ".gif":
		return true
	}
	return false
}

// RedactProgress carries fine-grained stage updates emitted during file redaction
// so UI widgets (Quick Drop corner, right-click IPC) can show concrete live status.
type RedactProgress struct {
	Stage   string  `json:"stage"`
	Detail  string  `json:"detail"`
	Percent float32 `json:"percent"` // 0..100
}

// RedactProgressFunc receives real-time redaction milestones. Implementations must be goroutine-safe.
type RedactProgressFunc func(RedactProgress)

func emitRedactProgress(cb RedactProgressFunc, stage, detail string, percent float32) {
	if cb == nil {
		return
	}
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	cb(RedactProgress{Stage: stage, Detail: detail, Percent: percent})
}

// RedactFileToPath executes Fail-Closed redaction for any supported local file (Office,
// XMind, UTF-8 text/Markdown/JSON/HTML/SQL/Draw.io, PDF, or image via OCR)
// into dstDir (choosing a redacted filename automatically unless dstPathOverride is non-empty),
// runs Post-Redaction Audit, and logs a zero-plaintext compliance record.
func (s *Service) RedactFileToPath(srcPath, dstDir, dstPathOverride, channel string) (FileRedactReport, error) {
	return s.RedactFileToPathWithProgress(srcPath, dstDir, dstPathOverride, channel, nil)
}

// RedactFileToPathWithProgress is RedactFileToPath with optional real-time milestone callbacks.
func (s *Service) RedactFileToPathWithProgress(srcPath, dstDir, dstPathOverride, channel string, onProgress RedactProgressFunc) (FileRedactReport, error) {
	return s.RedactFileToPathWithContext(context.Background(), srcPath, dstDir, dstPathOverride, channel, onProgress)
}

// RedactFileToPathWithContext executes Fail-Closed redaction with cancellation support.
func (s *Service) RedactFileToPathWithContext(ctx context.Context, srcPath, dstDir, dstPathOverride, channel string, onProgress RedactProgressFunc) (FileRedactReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return FileRedactReport{SourcePath: srcPath}, err
	}
	report := FileRedactReport{
		SourcePath:     srcPath,
		CategoryCounts: make(map[string]int),
	}
	baseRedacted := s.RedactFilename(filepath.Base(srcPath))
	info, err := os.Stat(srcPath)
	if err != nil || info.IsDir() {
		reason := "目标文件不存在或为目录"
		report.AuditBlockedReason = reason
		s.recordCompliance(channel, "blocked", baseRedacted, 0, nil, 0, "blocked", reason)
		return report, errors.New(reason)
	}
	if isCloudOnlyFile(srcPath, info) {
		reason := "纯云端占位文件未同步到本地，已按安全策略跳过"
		report.AuditBlockedReason = reason
		s.recordCompliance(channel, "blocked", baseRedacted, 0, nil, 0, "skipped", reason)
		return report, errors.New(reason)
	}

	lowerPath := strings.ToLower(srcPath)
	ext := strings.ToLower(filepath.Ext(srcPath))
	if dstPathOverride == "" {
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			return report, err
		}
	}

	resolveDst := func(finalExt string) string {
		if dstPathOverride != "" {
			if finalExt != "" && ext == ".pdf" && !strings.HasSuffix(strings.ToLower(dstPathOverride), strings.ToLower(finalExt)) {
				base := dstPathOverride
				if strings.HasSuffix(strings.ToLower(base), ".redacted.md") {
					base = base[:len(base)-len(".redacted.md")]
				} else {
					base = strings.TrimSuffix(base, filepath.Ext(base))
				}
				return base + finalExt
			}
			return dstPathOverride
		}
		name := baseRedacted
		if finalExt != "" && !strings.EqualFold(filepath.Ext(name), finalExt) {
			name = strings.TrimSuffix(name, filepath.Ext(name)) + finalExt
		}
		return filepath.Join(dstDir, name)
	}

	switch {
	case ext == ".docx" || ext == ".xlsx" || ext == ".xlsm" || ext == ".pptx":
		emitRedactProgress(onProgress, "正在深度脱敏 Office 文档", "替换敏感词并清洗隐形元数据与修订记录", 35)
		dst := resolveDst(ext)
		rep, err := s.WriteRedactedOOXMLWithAudit(srcPath, dst)
		if err != nil {
			s.recordCompliance(channel, "blocked", baseRedacted, rep.HitTotal, rep.CategoryCounts, rep.ScrubbedMetadata, "blocked", err.Error())
			return rep, err
		}
		emitRedactProgress(onProgress, "二次安全回扫通过", fmt.Sprintf("已脱敏 %d 处 · 洗白 %d 项元数据", rep.HitTotal, rep.ScrubbedMetadata), 95)
		s.recordCompliance(channel, "redact_file", filepath.Base(dst), rep.HitTotal, rep.CategoryCounts, rep.ScrubbedMetadata, "passed", "文档无损脱敏 + 清理隐藏信息 + 安全复查通过")
		return rep, nil

	case ext == ".xmind":
		emitRedactProgress(onProgress, "正在脱敏思维导图", filepath.Base(srcPath), 35)
		raw, err := os.ReadFile(srcPath)
		if err != nil {
			return report, err
		}
		patched, hits, err := s.redactXMindBytes(raw)
		if err != nil {
			s.recordCompliance(channel, "blocked", baseRedacted, 0, nil, 0, "blocked", err.Error())
			return report, err
		}
		dst := resolveDst(ext)
		if err := writeFileAtomic(dst, patched); err != nil {
			return report, err
		}
		audit := s.AuditRedactedFile(dst)
		report.OutputPath = dst
		report.OutputName = filepath.Base(dst)
		report.HitTotal = hits
		report.AuditPassed = audit.Passed
		report.AuditBlockedReason = audit.BlockedReason
		if !audit.Passed {
			_ = os.Remove(dst)
			s.recordCompliance(channel, "blocked", baseRedacted, hits, nil, 0, "blocked", audit.BlockedReason)
			return report, fmt.Errorf("二次回扫安全拦截: %s", audit.BlockedReason)
		}
		s.recordCompliance(channel, "redact_file", filepath.Base(dst), hits, nil, 0, "passed", "XMind 脱敏 + 回扫通过")
		return report, nil

	case ext == ".pdf":
		emitRedactProgress(onProgress, "正在分析 PDF 页面结构", "检测文本层与内嵌截图分布", 6)
		// Scheme 1 PDF redaction:
		// - If the PDF contains ANY embedded images / diagrams / scanned pages, render via native
		//   PDFium, mask text-layer sensitive spans with pixel-exact glyph boxes AND apply Fail-Closed
		//   OCR visual redaction on image pages, then repack as a clean metadata-free `.pdf` preserving
		//   layout and images with zero underlying plaintext.
		// - If the PDF is pure text (zero images), output a clean, reversible-token `.redacted.md`.
		rawPDF, readErr := os.ReadFile(srcPath)
		if readErr != nil {
			return report, readErr
		}
		insp, pdfiumOK := InspectPDFBytesWithPDFium(rawPDF)
		if pdfiumOK && insp.Encrypted {
			reason := "该 PDF 受密码加密无法读取，为防泄密已自动拦截"
			report.AuditBlockedReason = reason
			s.recordCompliance(channel, "blocked", baseRedacted, 0, nil, 0, "blocked", reason)
			return report, errors.New(reason)
		}
		hasAnyImage := false
		if pdfiumOK {
			for _, p := range insp.Pages {
				if p.HasImage {
					hasAnyImage = true
					break
				}
			}
		}
		if pdfiumOK && (hasAnyImage || len(insp.ScannedPages) > 0) {
			dst := resolveDst(".pdf")
			rep, err := s.WriteVisualRedactedPDFWithContext(ctx, srcPath, dst, onProgress)
			if err != nil {
				rep.AuditBlockedReason = err.Error()
				s.recordCompliance(channel, "blocked", baseRedacted, rep.HitTotal, rep.CategoryCounts, rep.ScrubbedMetadata, "blocked", err.Error())
				return rep, err
			}
			s.recordCompliance(channel, "redact_file", rep.OutputName, rep.HitTotal, rep.CategoryCounts, rep.ScrubbedMetadata, "passed", "含图/扫描 PDF 视觉打码重封 .pdf + 回扫通过")
			return rep, nil
		}

		// Pure-text PDF (or fallback when PDFium unavailable): extract Markdown text layer & redact.
		emitRedactProgress(onProgress, "正在提取纯文本 PDF 内容", "未含图片，将输出轻量可还原 Markdown", 32)
		extRes := ExtractDocumentContent(srcPath, KindPDF)
		if strings.TrimSpace(extRes.Text) == "" {
			reason := "该扫描/加密 PDF 无法提取文字，为避免未打码原图外泄已自动拦截"
			report.AuditBlockedReason = reason
			s.recordCompliance(channel, "blocked", baseRedacted, 0, nil, 0, "blocked", reason)
			return report, errors.New(reason)
		}
		emitRedactProgress(onProgress, "正在替换敏感词并执行回扫", filepath.Base(srcPath), 72)
		red := s.RedactText(extRes.Text)
		catCounts := countSpansByCategory(red.Spans)
		dst := resolveDst(".redacted.md")
		header := fmt.Sprintf("# %s（脱敏文本版）\n\n> 原 PDF 已按安全策略提取文本层并完成脱敏与回扫。\n\n", strings.TrimSuffix(baseRedacted, ext))
		if err := writeFileAtomic(dst, []byte(header+red.RedactedText)); err != nil {
			return report, err
		}
		audit := s.AuditRedactedFile(dst)
		report.OutputPath = dst
		report.OutputName = filepath.Base(dst)
		report.ConvertedExt = ".redacted.md"
		report.HitTotal = red.HitCount
		report.CategoryCounts = catCounts
		report.AuditPassed = audit.Passed
		report.AuditBlockedReason = audit.BlockedReason
		if !audit.Passed {
			_ = os.Remove(dst)
			s.recordCompliance(channel, "blocked", baseRedacted, red.HitCount, catCounts, 0, "blocked", audit.BlockedReason)
			return report, fmt.Errorf("二次回扫安全拦截: %s", audit.BlockedReason)
		}
		s.recordCompliance(channel, "redact_file", filepath.Base(dst), red.HitCount, catCounts, 0, "passed", "纯文本 PDF 脱敏转换 Markdown + 回扫通过")
		return report, nil

	case ext == ".drawio" || ext == ".dio" || strings.HasSuffix(lowerPath, ".drawio.xml"):
		emitRedactProgress(onProgress, "正在结构化脱敏 Draw.io 图表", baseRedacted, 35)
		raw, err := os.ReadFile(srcPath)
		if err != nil {
			return report, err
		}
		redStr, hits, err := s.RedactDrawioXMLStrict(decodeTextBytes(raw))
		if err != nil {
			report.AuditBlockedReason = err.Error()
			s.recordCompliance(channel, "blocked", baseRedacted, hits, nil, 0, "blocked", err.Error())
			return report, err
		}
		dst := resolveDst(ext)
		if err := writeFileAtomic(dst, []byte(redStr)); err != nil {
			return report, err
		}
		audit := s.AuditRedactedFile(dst)
		report.OutputPath = dst
		report.OutputName = filepath.Base(dst)
		report.HitTotal = hits
		report.AuditPassed = audit.Passed
		report.AuditBlockedReason = audit.BlockedReason
		if !audit.Passed {
			_ = os.Remove(dst)
			s.recordCompliance(channel, "blocked", baseRedacted, hits, nil, 0, "blocked", audit.BlockedReason)
			return report, fmt.Errorf("二次回扫安全拦截: %s", audit.BlockedReason)
		}
		s.recordCompliance(channel, "redact_file", filepath.Base(dst), hits, nil, 0, "passed", "Draw.io 结构化脱敏 + 回扫通过")
		return report, nil

	case ext == ".excalidraw" || strings.HasSuffix(lowerPath, ".excalidraw.json"):
		emitRedactProgress(onProgress, "正在结构化脱敏 Excalidraw 白板", baseRedacted, 35)
		raw, err := os.ReadFile(srcPath)
		if err != nil {
			return report, err
		}
		redStr, hits := s.RedactExcalidrawJSON(decodeTextBytes(raw))
		dst := resolveDst(ext)
		if err := writeFileAtomic(dst, []byte(redStr)); err != nil {
			return report, err
		}
		audit := s.AuditRedactedFile(dst)
		report.OutputPath = dst
		report.OutputName = filepath.Base(dst)
		report.HitTotal = hits
		report.AuditPassed = audit.Passed
		report.AuditBlockedReason = audit.BlockedReason
		if !audit.Passed {
			_ = os.Remove(dst)
			s.recordCompliance(channel, "blocked", baseRedacted, hits, nil, 0, "blocked", audit.BlockedReason)
			return report, fmt.Errorf("二次回扫安全拦截: %s", audit.BlockedReason)
		}
		s.recordCompliance(channel, "redact_file", filepath.Base(dst), hits, nil, 0, "passed", "Excalidraw 结构化脱敏 + 回扫通过")
		return report, nil

	case ext == ".html" || ext == ".htm" || ext == ".svg":
		emitRedactProgress(onProgress, "正在结构化脱敏 HTML/SVG 文档", baseRedacted, 35)
		raw, err := os.ReadFile(srcPath)
		if err != nil {
			return report, err
		}
		redStr, hits := s.RedactHTMLDocument(decodeTextBytes(raw))
		dst := resolveDst(ext)
		if err := writeFileAtomic(dst, []byte(redStr)); err != nil {
			return report, err
		}
		audit := s.AuditRedactedFile(dst)
		report.OutputPath = dst
		report.OutputName = filepath.Base(dst)
		report.HitTotal = hits
		report.AuditPassed = audit.Passed
		report.AuditBlockedReason = audit.BlockedReason
		if !audit.Passed {
			_ = os.Remove(dst)
			s.recordCompliance(channel, "blocked", baseRedacted, hits, nil, 0, "blocked", audit.BlockedReason)
			return report, fmt.Errorf("二次回扫安全拦截: %s", audit.BlockedReason)
		}
		s.recordCompliance(channel, "redact_file", filepath.Base(dst), hits, nil, 0, "passed", "HTML/SVG 结构化脱敏 + 回扫通过")
		return report, nil

	case isUTF8TextExtension(ext):
		raw, err := os.ReadFile(srcPath)
		if err != nil {
			return report, err
		}
		if !utf8.Valid(raw) {
			reason := "文件不是有效 UTF-8 文本，已按安全策略拦截"
			report.AuditBlockedReason = reason
			s.recordCompliance(channel, "blocked", baseRedacted, 0, nil, 0, "blocked", reason)
			return report, errors.New(reason)
		}
		red := s.RedactText(string(raw))
		catCounts := countSpansByCategory(red.Spans)
		dst := resolveDst(ext)
		if err := writeFileAtomic(dst, []byte(red.RedactedText)); err != nil {
			return report, err
		}
		audit := s.AuditRedactedFile(dst)
		report.OutputPath = dst
		report.OutputName = filepath.Base(dst)
		report.HitTotal = red.HitCount
		report.CategoryCounts = catCounts
		report.AuditPassed = audit.Passed
		report.AuditBlockedReason = audit.BlockedReason
		if !audit.Passed {
			_ = os.Remove(dst)
			s.recordCompliance(channel, "blocked", baseRedacted, red.HitCount, catCounts, 0, "blocked", audit.BlockedReason)
			return report, fmt.Errorf("二次回扫安全拦截: %s", audit.BlockedReason)
		}
		s.recordCompliance(channel, "redact_file", filepath.Base(dst), red.HitCount, catCounts, 0, "passed", "文本脱敏 + 回扫通过")
		return report, nil

	case isImageExtension(ext):
		emitRedactProgress(onProgress, "正在调用视觉 OCR 精准打码", "识别图片文字坐标并绘制遮罩，请稍候", 28)
		s.mu.RLock()
		imgRedactor := s.imageRedactor
		s.mu.RUnlock()
		if imgRedactor == nil {
			reason := "未配置可用的识图打码服务，为避免原图外泄已自动拦截"
			report.AuditBlockedReason = reason
			s.recordCompliance(channel, "blocked", baseRedacted, 0, nil, 0, "blocked", reason)
			return report, errors.New(reason)
		}
		raw, err := os.ReadFile(srcPath)
		if err != nil {
			return report, err
		}
		redactedPNG, hitRects, err := imgRedactor(raw)
		if err != nil {
			report.AuditBlockedReason = err.Error()
			s.recordCompliance(channel, "blocked", baseRedacted, 0, nil, 0, "blocked", err.Error())
			return report, fmt.Errorf("图片 OCR 视觉打码拦截: %w", err)
		}
		dst := resolveDst(".png")
		if err := writeFileAtomic(dst, redactedPNG); err != nil {
			return report, err
		}
		report.OutputPath = dst
		report.OutputName = filepath.Base(dst)
		report.HitTotal = hitRects
		report.ScrubbedMetadata = 1 // re-encoded PNG strips EXIF/tEXt metadata
		report.AuditPassed = true
		s.recordCompliance(channel, "redact_image", filepath.Base(dst), hitRects, map[string]int{"image_ocr": hitRects}, 1, "passed", "OCR 视觉精准打码 + 元数据重编码剥离")
		return report, nil

	default:
		reason := fmt.Sprintf("暂不支持 %s 文件自动脱敏（如旧版 .doc/.xls/.zip 等），为防泄密已自动拦截", ext)
		report.AuditBlockedReason = reason
		s.recordCompliance(channel, "blocked", baseRedacted, 0, nil, 0, "blocked", reason)
		return report, errors.New(reason)
	}
}

func (s *Service) redactXMindBytes(raw []byte) ([]byte, int, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, 0, fmt.Errorf("解析 XMind 归档失败: %w", err)
	}
	var outBuf bytes.Buffer
	zw := zip.NewWriter(&outBuf)
	totalHits := 0
	for _, f := range zr.File {
		cleanName := normalizeOOXMLZipName(f.Name)
		if cleanName == "" || f.FileInfo().IsDir() || strings.HasSuffix(cleanName, "/") {
			continue
		}
		if strings.HasPrefix(strings.ToLower(cleanName), "thumbnails/") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			_ = zw.Close()
			return nil, 0, err
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			_ = zw.Close()
			return nil, 0, err
		}
		lower := strings.ToLower(cleanName)
		payload := data
		if lower == "content.json" || lower == "content.xml" || lower == "metadata.json" {
			res := s.RedactText(string(data))
			if res.HitCount > 0 {
				payload = []byte(res.RedactedText)
				totalHits += res.HitCount
			}
		}
		if err := writeCleanZipEntry(zw, cleanName, payload, f.Modified); err != nil {
			_ = zw.Close()
			return nil, 0, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, 0, err
	}
	return outBuf.Bytes(), totalHits, nil
}

func countSpansByCategory(spans []RedactionSpan) map[string]int {
	if len(spans) == 0 {
		return nil
	}
	out := make(map[string]int)
	for _, sp := range spans {
		out[string(sp.Category)]++
	}
	return out
}
