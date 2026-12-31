package workdocs

import (
	"archive/zip"
	"bytes"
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
	SourcePath         string         `json:"sourcePath"`
	OutputPath         string         `json:"outputPath"`
	OutputName         string         `json:"outputName"`
	HitTotal           int            `json:"hitTotal"`
	CategoryCounts     map[string]int `json:"categoryCounts,omitempty"`
	ScrubbedMetadata   int            `json:"scrubbedMetadata"`
	AuditPassed        bool           `json:"auditPassed"`
	AuditBlockedReason string         `json:"auditBlockedReason,omitempty"`
	ConvertedExt       string         `json:"convertedExt,omitempty"`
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
	reThumbnailRel    = regexp.MustCompile(`<Relationship\b[^>]*Type="[^"]*/metadata/thumbnail"[^>]*/>`)
	reCustomXMLRel    = regexp.MustCompile(`<Relationship\b[^>]*Target="[^"]*customXml[^"]*"[^>]*/>`)
	reCorePropTags    = regexp.MustCompile(`(?s)(<(?:dc:creator|cp:lastModifiedBy|dc:title|dc:subject|cp:keywords|dc:description|cp:category)(?:\s[^>]*)?>)(.*?)(</(?:dc:creator|cp:lastModifiedBy|dc:title|dc:subject|cp:keywords|dc:description|cp:category)>)`)
	reAppPropTags     = regexp.MustCompile(`(?s)(<(?:Company|Manager|HyperlinkBase|Template)(?:\s[^>]*)?>)(.*?)(</(?:Company|Manager|HyperlinkBase|Template)>)`)
	reExcelFormulaStr = regexp.MustCompile(`(?s)(<c\b[^>]*>.*?<f\b[^>]*>)(.*?)(</f>)(.*?)(</c>)`)
	reExcelCachedVal  = regexp.MustCompile(`(?s)<v>.*?</v>`)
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
	outBytes, hits, scrubbed, err := s.redactOOXMLZipReader(zr, ext, 0)
	if err != nil {
		return report, err
	}
	report.HitTotal = hits
	report.ScrubbedMetadata = scrubbed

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

func (s *Service) redactOOXMLBytesRecursive(ext string, raw []byte, depth int) ([]byte, int, int, error) {
	if depth > maxEmbeddedOOXMLDepth {
		return nil, 0, 0, errors.New("内嵌 Office 对象嵌套过深，已拦截导出")
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("解析内嵌 Office 文档失败: %w", err)
	}
	return s.redactOOXMLZipReader(zr, ext, depth)
}

func (s *Service) redactOOXMLZipReader(zr *zip.Reader, ext string, depth int) ([]byte, int, int, error) {
	var outBuf bytes.Buffer
	zw := zip.NewWriter(&outBuf)

	totalHits := 0
	totalScrubbed := 0
	cellCache := make(map[string]RedactResult, 256)
	seen := make(map[string]struct{}, len(zr.File))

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

		// Strip stealth leak vectors: embedded thumbnails and customXml blobs.
		if strings.HasPrefix(lower, "docprops/thumbnail") || strings.HasPrefix(lower, "customxml/") {
			totalScrubbed++
			continue
		}

		rc, err := f.Open()
		if err != nil {
			_ = zw.Close()
			return nil, 0, 0, err
		}
		raw, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			_ = zw.Close()
			return nil, 0, 0, err
		}

		// Handle embedded Office objects: recurse into OOXML, Fail-Closed on opaque binaries.
		if strings.HasPrefix(lower, "word/embeddings/") ||
			strings.HasPrefix(lower, "xl/embeddings/") ||
			strings.HasPrefix(lower, "ppt/embeddings/") {
			embExt := strings.ToLower(filepath.Ext(lower))
			switch embExt {
			case ".xlsx", ".xlsm", ".docx", ".pptx":
				patchedEmb, embHits, embScrub, err := s.redactOOXMLBytesRecursive(embExt, raw, depth+1)
				if err != nil {
					_ = zw.Close()
					return nil, 0, 0, fmt.Errorf("内嵌对象 %s 脱敏失败: %w", filepath.Base(cleanName), err)
				}
				totalHits += embHits
				totalScrubbed += embScrub
				if err := writeCleanZipEntry(zw, cleanName, patchedEmb, f.Modified); err != nil {
					_ = zw.Close()
					return nil, 0, 0, err
				}
				continue
			default:
				_ = zw.Close()
				return nil, 0, 0, fmt.Errorf("文档包含无法自动脱敏的嵌入式对象 (%s)，已按安全策略拦截导出", filepath.Base(cleanName))
			}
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
		case "_rels/.rels":
			cleaned := reThumbnailRel.ReplaceAll(payload, nil)
			cleaned = reCustomXMLRel.ReplaceAll(cleaned, nil)
			if !bytes.Equal(cleaned, payload) {
				payload = cleaned
				totalScrubbed++
			}
		}

		// 2. Clean external URLs in .rels files.
		if strings.HasSuffix(lower, ".rels") {
			cleaned, n := s.scrubRelsExternalTargets(payload)
			if n > 0 {
				payload = cleaned
				totalHits += n
			}
		}

		// 3. Redact primary XML text runs (including Word <w:delText>, DrawingML <a:t>, charts, diagrams).
		for _, pair := range ooxmlAllTargetPairs(ext, cleanName) {
			patched, hits := s.redactXMLContainersCached(payload, pair[0], pair[1], cellCache)
			if hits > 0 {
				if err := validateXMLBytes(patched); err != nil {
					_ = zw.Close()
					return nil, 0, 0, fmt.Errorf("脱敏后 XML 校验失败 (%s): %w", cleanName, err)
				}
				payload = patched
				totalHits += hits
			}
		}

		// 4. Excel workbook sheet names, formula literals & pivotCache string records.
		if ext == ".xlsx" || ext == ".xlsm" {
			switch {
			case lower == "xl/workbook.xml":
				patched, hits := s.scrubExcelSheetNames(payload)
				if hits > 0 && validateXMLBytes(patched) == nil {
					payload = patched
					totalHits += hits
				}
			case strings.HasPrefix(lower, "xl/worksheets/sheet") && strings.HasSuffix(lower, ".xml"):
				patched, hits := s.scrubExcelFormulaLiterals(payload)
				if hits > 0 && validateXMLBytes(patched) == nil {
					payload = patched
					totalHits += hits
				}
			case strings.HasPrefix(lower, "xl/pivotcache/pivotcacherecords") && strings.HasSuffix(lower, ".xml"):
				patched, hits := s.scrubExcelPivotRecords(payload)
				if hits > 0 && validateXMLBytes(patched) == nil {
					payload = patched
					totalHits += hits
					totalScrubbed++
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
			return nil, 0, 0, err
		}
	}

	if err := zw.Close(); err != nil {
		return nil, 0, 0, err
	}
	return outBuf.Bytes(), totalHits, totalScrubbed, nil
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
		b.WriteString(xmlEscapeString(res.RedactedText))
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

func (s *Service) scrubExcelSheetNames(data []byte) ([]byte, int) {
	hits := 0
	used := make(map[string]struct{})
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
		var b bytes.Buffer
		b.Write(sub[1])
		b.WriteString(xmlEscapeString(safe))
		b.Write(sub[3])
		return b.Bytes()
	})
	return out, hits
}

func (s *Service) scrubExcelFormulaLiterals(data []byte) ([]byte, int) {
	if !bytes.Contains(data, []byte("<f")) {
		return data, 0
	}
	hits := 0
	out := reExcelFormulaStr.ReplaceAllFunc(data, func(m []byte) []byte {
		sub := reExcelFormulaStr.FindSubmatch(m)
		if len(sub) != 6 {
			return m
		}
		formulaDecoded := html.UnescapeString(string(sub[2]))
		formulaHits := 0
		newFormula := reFormulaQuote.ReplaceAllStringFunc(formulaDecoded, func(lit string) string {
			inner := lit[1 : len(lit)-1]
			res := s.redactor.redactText(inner, false, true)
			if res.HitCount == 0 {
				return lit
			}
			formulaHits += res.HitCount
			return `"` + res.RedactedText + `"`
		})
		if formulaHits == 0 {
			return m
		}
		hits += formulaHits
		// Also strip cached <v>...</v> so stale plaintext formula result never leaks.
		tail := reExcelCachedVal.ReplaceAll(sub[4], nil)
		var b bytes.Buffer
		b.Write(sub[1])
		b.WriteString(xmlEscapeString(newFormula))
		b.Write(sub[3])
		b.Write(tail)
		b.Write(sub[5])
		return b.Bytes()
	})
	return out, hits
}

func (s *Service) scrubExcelPivotRecords(data []byte) ([]byte, int) {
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
			if strings.HasPrefix(lower, "docprops/thumbnail") || strings.HasPrefix(lower, "customxml/") {
				return PostAuditResult{Passed: false, BlockedReason: fmt.Sprintf("检测到未清除的隐形元数据部件 (%s)", f.Name)}
			}
			if !strings.HasSuffix(lower, ".xml") && !strings.HasSuffix(lower, ".rels") && !strings.HasSuffix(lower, ".json") {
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
				if lname == "name" || lname == "v" || lname == "target" || lname == "author" || lname == "displayname" {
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

// RedactFileToPath executes Fail-Closed redaction for any supported local file (Office,
// XMind, UTF-8 text/Markdown/JSON/HTML/SQL/Draw.io, text PDF -> redacted Markdown, or image via OCR)
// into dstDir (choosing a redacted filename automatically unless dstPathOverride is non-empty),
// runs Post-Redaction Audit, and logs a zero-plaintext compliance record.
func (s *Service) RedactFileToPath(srcPath, dstDir, dstPathOverride, channel string) (FileRedactReport, error) {
	report := FileRedactReport{
		SourcePath:     srcPath,
		CategoryCounts: make(map[string]int),
	}
	info, err := os.Stat(srcPath)
	if err != nil || info.IsDir() {
		reason := "目标文件不存在或为目录"
		report.AuditBlockedReason = reason
		s.recordCompliance(channel, "blocked", filepath.Base(srcPath), 0, nil, 0, "blocked", reason)
		return report, errors.New(reason)
	}
	if isCloudOnlyFile(srcPath, info) {
		reason := "纯云端占位文件未同步到本地，已按安全策略跳过"
		report.AuditBlockedReason = reason
		s.recordCompliance(channel, "blocked", s.RedactFilename(filepath.Base(srcPath)), 0, nil, 0, "skipped", reason)
		return report, errors.New(reason)
	}

	ext := strings.ToLower(filepath.Ext(srcPath))
	baseRedacted := s.RedactFilename(filepath.Base(srcPath))
	if dstPathOverride == "" {
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			return report, err
		}
	}

	resolveDst := func(finalExt string) string {
		if dstPathOverride != "" {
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
		dst := resolveDst(ext)
		rep, err := s.WriteRedactedOOXMLWithAudit(srcPath, dst)
		if err != nil {
			s.recordCompliance(channel, "blocked", baseRedacted, rep.HitTotal, rep.CategoryCounts, rep.ScrubbedMetadata, "blocked", err.Error())
			return rep, err
		}
		s.recordCompliance(channel, "redact_file", filepath.Base(dst), rep.HitTotal, rep.CategoryCounts, rep.ScrubbedMetadata, "passed", "OOXML 无损脱敏 + 元数据洗白 + 回扫通过")
		return rep, nil

	case ext == ".xmind":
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
		// Fail-Closed PDF strategy: extract text layer; scanned/image PDFs with no text layer are blocked unless OCR is enabled.
		extRes := ExtractDocumentContent(srcPath, KindPDF)
		if strings.TrimSpace(extRes.Text) == "" {
			reason := "扫描版/加密 PDF 无可提取文本层，已按 Fail-Closed 策略拦截（避免未打码原图外泄）"
			report.AuditBlockedReason = reason
			s.recordCompliance(channel, "blocked", baseRedacted, 0, nil, 0, "blocked", reason)
			return report, errors.New(reason)
		}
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
		s.recordCompliance(channel, "redact_file", filepath.Base(dst), red.HitCount, catCounts, 0, "passed", "文本 PDF 脱敏转换 Markdown + 回扫通过")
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
		s.mu.RLock()
		imgRedactor := s.imageRedactor
		s.mu.RUnlock()
		if imgRedactor == nil {
			reason := "未配置可用的 OCR 视觉打码服务，图片文件已按 Fail-Closed 策略拦截"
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
		reason := fmt.Sprintf("暂不支持 %s 类型的安全脱敏（如旧版 .doc/.xls/.zip/二进制），已按 Fail-Closed 策略拦截", ext)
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
