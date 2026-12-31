package workdocs

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

var (
	utf8TokenPrefixBytes = []byte("⟪")
	reEncodedXMLToken    = regexp.MustCompile(`(?:⟪|&#10218;|&#[xX]27[eE][aA];|%[eE]2%9[fF]%[aA][aA]|&lt;&lt;|【)([^⟪⟫<>&\r\n【】]{1,48})(?:⟫|&#10219;|&#[xX]27[eE][bB];|%[eE]2%9[fF]%[aA][bB]|&gt;&gt;|】)`)
	reEncodedJSONToken   = regexp.MustCompile(`(?:⟪|\\u27[eE][aA]|<<|【)([^⟪⟫<>"\\\r\n【】]{1,48})(?:⟫|\\u27[eE][bB]|>>|】)`)
)

func mayContainTokenBytes(data []byte) bool {
	return bytes.Contains(data, utf8TokenPrefixBytes) ||
		bytes.Contains(data, []byte("&#10218;")) ||
		bytes.Contains(data, []byte("&#x27ea;")) ||
		bytes.Contains(data, []byte("&#x27EA;")) ||
		bytes.Contains(data, []byte("&#X27EA;")) ||
		bytes.Contains(data, []byte("&#X27ea;")) ||
		bytes.Contains(data, []byte("%E2%9F%AA")) ||
		bytes.Contains(data, []byte("%e2%9f%aa")) ||
		bytes.Contains(data, []byte("&lt;&lt;")) ||
		bytes.Contains(data, []byte("【"))
}

func mayContainJSONTokenBytes(data []byte) bool {
	return bytes.Contains(data, utf8TokenPrefixBytes) ||
		bytes.Contains(data, []byte(`\u27ea`)) ||
		bytes.Contains(data, []byte(`\u27EA`)) ||
		bytes.Contains(data, []byte("<<")) ||
		bytes.Contains(data, []byte("【"))
}

// RehydrateBinaryPayload restores reversible deterministic tokens (`⟪ORG_001⟫`, `⟪IP_004⟫`, etc.)
// inside binary `content_base64` overwrite payloads while strictly blocking high-risk `⟪SECRET_*⟫` tokens.
// Supported binary containers:
//   - OOXML Office files (`.xlsx`, `.xlsm`, `.docx`, `.pptx`): lossless ZIP/XML run-aware rehydration
//     across `sharedStrings.xml`, worksheets, workbook sheet names, Word paragraphs/headers/footers/tables,
//     PPT slides/notes/charts, and drawings.
//   - XMind workbooks (`.xmind`): ZIP `content.json` / `content.xml` rehydration.
//   - Base64-encoded UTF-8 text documents (`.md`, `.txt`, `.csv`, `.json`, `.html`, `.drawio`, etc.).
func (s *Service) RehydrateBinaryPayload(targetPath string, rawPayload []byte) ([]byte, int, int, error) {
	if len(rawPayload) == 0 {
		return rawPayload, 0, 0, nil
	}
	ext := strings.ToLower(filepath.Ext(targetPath))
	switch ext {
	case ".xlsx", ".xlsm", ".docx", ".pptx":
		return s.rehydrateOOXMLBytes(ext, rawPayload)
	case ".xmind":
		return s.rehydrateXMindBytes(rawPayload)
	default:
		if isUTF8TextExtension(ext) && utf8.Valid(rawPayload) && mayContainJSONTokenBytes(rawPayload) {
			res := s.RehydrateText(string(rawPayload))
			return []byte(res.RestoredText), res.RestoredCount, res.BlockedSecrets, nil
		}
		return rawPayload, 0, 0, nil
	}
}

func isUTF8TextExtension(ext string) bool {
	switch ext {
	case ".md", ".markdown", ".txt", ".csv", ".tsv", ".json", ".yaml", ".yml",
		".xml", ".html", ".htm", ".svg", ".drawio", ".mmd", ".mermaid",
		".excalidraw", ".sql", ".ini", ".conf", ".cfg", ".log", ".toml", ".env":
		return true
	}
	return false
}

func (s *Service) rehydrateOOXMLBytes(ext string, rawPayload []byte) ([]byte, int, int, error) {
	zr, err := zip.NewReader(bytes.NewReader(rawPayload), int64(len(rawPayload)))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("解析 Office ZIP 归档失败: %w", err)
	}

	var outBuf bytes.Buffer
	outBuf.Grow(len(rawPayload) + 1024)
	zw := zip.NewWriter(&outBuf)

	totalRestored := 0
	totalBlocked := 0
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

		lower := strings.ToLower(cleanName)
		payload := raw
		if (strings.HasSuffix(lower, ".xml") || strings.HasSuffix(lower, ".rels")) && mayContainTokenBytes(raw) {
			patched := raw
			partRestored := 0
			partBlocked := 0
			handledStructured := false

			// 1. Run-aware cross-run rehydration on primary OOXML text containers so tokens split across
			//    multiple `<w:t>`, `<a:t>`, or `<t>` runs are restored cleanly with proper `xml:space="preserve"`.
			for _, pair := range ooxmlRehydrateContainerPairs(ext, lower) {
				nextBytes, r, b := s.rehydrateXMLContainers(patched, pair[0], pair[1])
				patched = nextBytes
				partRestored += r
				partBlocked += b
				handledStructured = true
			}

			// 2. Direct XML-escaped token sweep for any remaining XML parts, `.rels` hyperlinks, or attributes
			//    (e.g. `xl/workbook.xml` sheet names, drawings, charts, worksheet string `<v>` cells, hyperlinks).
			if mayContainTokenBytes(patched) {
				nextBytes, r, b := s.rehydrateXMLTokensDirect(patched, !handledStructured)
				patched = nextBytes
				partRestored += r
				partBlocked += b
			}

			totalRestored += partRestored
			totalBlocked += partBlocked
			payload = patched
		}

		if err := writeCleanZipEntry(zw, cleanName, payload, f.Modified); err != nil {
			_ = zw.Close()
			return nil, 0, 0, err
		}
	}

	if err := zw.Close(); err != nil {
		return nil, 0, 0, err
	}
	return outBuf.Bytes(), totalRestored, totalBlocked, nil
}

func ooxmlRehydrateContainerPairs(ext, lower string) [][2]string {
	switch ext {
	case ".xlsx", ".xlsm":
		switch {
		case lower == "xl/sharedstrings.xml":
			return [][2]string{{"si", "t"}}
		case strings.HasPrefix(lower, "xl/worksheets/sheet"):
			return [][2]string{{"is", "t"}, {"c", "v"}}
		case strings.HasPrefix(lower, "xl/comments"):
			return [][2]string{{"text", "t"}}
		case strings.HasPrefix(lower, "xl/drawings/") || strings.HasPrefix(lower, "xl/charts/"):
			return [][2]string{{"a:p", "a:t"}}
		}
	case ".docx":
		switch {
		case lower == "word/document.xml" ||
			lower == "word/footnotes.xml" ||
			lower == "word/endnotes.xml" ||
			lower == "word/comments.xml" ||
			strings.HasPrefix(lower, "word/header") ||
			strings.HasPrefix(lower, "word/footer"):
			return [][2]string{{"w:p", "w:t"}, {"a:p", "a:t"}}
		case strings.HasPrefix(lower, "word/charts/") || strings.HasPrefix(lower, "word/diagrams/"):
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
	}
	return nil
}

// rehydrateXMLContainers performs cross-run paragraph/shared-string-aware token restoration
// on OOXML bytes, XML-escaping restored plaintext and preserving all surrounding tags/styles.
func (s *Service) rehydrateXMLContainers(data []byte, containerTag, textTag string) ([]byte, int, int) {
	if !mayContainTokenBytes(data) {
		return data, 0, 0
	}
	openPrefix := "<" + containerTag
	closeTag := "</" + containerTag + ">"
	n := len(data)

	type rangePair struct{ start, end int }
	var stack []int
	var leafContainers []rangePair
	hadChildContainer := make(map[int]bool)

	for i := 0; i < n; {
		lt := bytes.IndexByte(data[i:], '<')
		if lt < 0 {
			break
		}
		pos := i + lt
		if pos+len(closeTag) <= n && string(data[pos:pos+len(closeTag)]) == closeTag {
			if len(stack) > 0 {
				top := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if !hadChildContainer[top] {
					leafContainers = append(leafContainers, rangePair{top, pos + len(closeTag)})
				}
			}
			i = pos + len(closeTag)
			continue
		}
		if pos+len(openPrefix) < n && string(data[pos:pos+len(openPrefix)]) == openPrefix {
			next := data[pos+len(openPrefix)]
			if next == '>' || next == ' ' || next == '\t' || next == '\n' || next == '\r' || next == '/' {
				gt := bytes.IndexByte(data[pos:], '>')
				if gt < 0 {
					break
				}
				tagEnd := pos + gt
				if tagEnd > pos && data[tagEnd-1] != '/' {
					if len(stack) > 0 {
						hadChildContainer[stack[len(stack)-1]] = true
					}
					stack = append(stack, pos)
				}
				i = tagEnd + 1
				continue
			}
		}
		i = pos + 1
	}

	if len(leafContainers) == 0 {
		return data, 0, 0
	}

	var allRepls []xmlReplacement
	totalRestored := 0
	totalBlocked := 0

	for _, c := range leafContainers {
		if !mayContainTokenBytes(data[c.start:c.end]) {
			continue
		}
		runs := scanXMLTextRuns(data, c.start, c.end, textTag)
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
		if !strings.Contains(fullStr, "⟪") && !strings.Contains(fullStr, "<<") && !strings.Contains(fullStr, "【") {
			continue
		}

		locs := reTolerantToken.FindAllStringSubmatchIndex(fullStr, -1)
		if len(locs) == 0 {
			continue
		}
		var spans []RedactionSpan
		for _, loc := range locs {
			inner := ""
			for g := 2; g+1 < len(loc); g += 2 {
				if loc[g] >= 0 && loc[g+1] >= loc[g] {
					inner = strings.TrimSpace(fullStr[loc[g]:loc[g+1]])
					break
				}
			}
			if inner == "" {
				continue
			}
			tok := "⟪" + inner + "⟫"
			entry, ok := s.redactor.LookupToken(tok)
			if !ok {
				continue
			}
			if !entry.Rehydratable || entry.Category == CatSecret {
				totalBlocked++
				continue
			}
			totalRestored++
			spans = append(spans, RedactionSpan{
				OrigStart: loc[0],
				OrigEnd:   loc[1],
				Token:     entry.Plaintext, // applySpansToRun emits sp.Token verbatim into the run
			})
		}
		if len(spans) == 0 {
			continue
		}

		for idx := range runs {
			r := runs[idx]
			newText, changed := applySpansToRun(r.decoded, r.fullStart, r.fullEnd, spans)
			if !changed {
				continue
			}
			escaped := xmlEscapeString(newText)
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
		return data, totalRestored, totalBlocked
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
	return out.Bytes(), totalRestored, totalBlocked
}

func (s *Service) rehydrateXMLTokensDirect(data []byte, countBlocked bool) ([]byte, int, int) {
	if !mayContainTokenBytes(data) {
		return data, 0, 0
	}
	restored := 0
	blocked := 0
	replaced := reEncodedXMLToken.ReplaceAllFunc(data, func(match []byte) []byte {
		sub := reEncodedXMLToken.FindSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		tok := "⟪" + string(sub[1]) + "⟫"
		entry, ok := s.redactor.LookupToken(tok)
		if !ok {
			return match
		}
		if !entry.Rehydratable || entry.Category == CatSecret {
			if countBlocked {
				blocked++
			}
			return match
		}
		restored++
		return []byte(xmlEscapeString(entry.Plaintext))
	})
	return replaced, restored, blocked
}

func (s *Service) rehydrateXMindBytes(rawPayload []byte) ([]byte, int, int, error) {
	zr, err := zip.NewReader(bytes.NewReader(rawPayload), int64(len(rawPayload)))
	if err != nil {
		return rawPayload, 0, 0, nil
	}
	var outBuf bytes.Buffer
	outBuf.Grow(len(rawPayload) + 512)
	zw := zip.NewWriter(&outBuf)
	totalRestored := 0
	totalBlocked := 0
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

		lower := strings.ToLower(cleanName)
		payload := raw
		if lower == "content.json" && mayContainJSONTokenBytes(raw) {
			payload = reEncodedJSONToken.ReplaceAllFunc(raw, func(match []byte) []byte {
				sub := reEncodedJSONToken.FindSubmatch(match)
				if len(sub) < 2 {
					return match
				}
				entry, ok := s.redactor.LookupToken("⟪" + string(sub[1]) + "⟫")
				if !ok {
					return match
				}
				if !entry.Rehydratable || entry.Category == CatSecret {
					totalBlocked++
					return match
				}
				totalRestored++
				b, _ := json.Marshal(entry.Plaintext)
				if len(b) >= 2 && b[0] == '"' && b[len(b)-1] == '"' {
					return b[1 : len(b)-1]
				}
				return b
			})
		} else if lower == "content.xml" && mayContainTokenBytes(raw) {
			var r, b int
			payload, r, b = s.rehydrateXMLTokensDirect(raw, true)
			totalRestored += r
			totalBlocked += b
		}

		if err := writeCleanZipEntry(zw, cleanName, payload, f.Modified); err != nil {
			_ = zw.Close()
			return nil, 0, 0, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, 0, 0, err
	}
	return outBuf.Bytes(), totalRestored, totalBlocked, nil
}
