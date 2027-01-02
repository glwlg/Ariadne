package workdocs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

const maxPDFOCRPages = 40

func nativeDocParseAvailable() bool {
	return findDocParseLibPath() != "" || findPDFiumLibPath() != ""
}

func (s *Service) hasDocParseUpgradeIndexed(wsID string) bool {
	key := "docparse_v2_ws_" + wsID
	var found bool
	_ = s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `SELECT 1 FROM wd_config WHERE key = ?1 LIMIT 1;`, &sqlitex.ExecOptions{
			Args: []any{key},
			ResultFunc: func(*sqlite.Stmt) error {
				found = true
				return nil
			},
		})
	})
	return found
}

func (s *Service) markDocParseUpgradeIndexed(wsID string) {
	if wsID == "" || !nativeDocParseAvailable() {
		return
	}
	_ = s.persistConfigValue("docparse_v2_ws_"+wsID, true)
}

// extractWithAnydoc converts PDF, legacy Office (.doc/.xls/.ppt), RTF, OpenDocument
// (.odt/.ods/.odp), or EPUB documents to clean GitHub-Flavored Markdown via the native
// Rust `anydoc` library.
func extractWithAnydoc(path string) (ExtractedDoc, NativeDocParseResult, bool) {
	f, err := os.Open(path)
	if err != nil {
		return ExtractedDoc{}, NativeDocParseResult{}, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxExtractFileBytes))
	if err != nil || len(raw) == 0 {
		return ExtractedDoc{}, NativeDocParseResult{}, false
	}
	res, ok := ParseDocumentBytesWithAnydoc(raw, filepath.Base(path))
	if !ok {
		return ExtractedDoc{}, NativeDocParseResult{}, false
	}
	if !res.OK {
		return ExtractedDoc{PageCount: res.PageCount}, res, true
	}
	md := strings.TrimSpace(res.Markdown)
	return ExtractedDoc{
		Text:      md,
		Outline:   extractMarkdownOutline(md),
		PageCount: res.PageCount,
	}, res, true
}

func extractMarkdownOutline(md string) []OutlineItem {
	if strings.TrimSpace(md) == "" {
		return nil
	}
	var outline []OutlineItem
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "#") {
			continue
		}
		lvl := 0
		for lvl < len(trimmed) && trimmed[lvl] == '#' {
			lvl++
		}
		if lvl >= 1 && lvl <= 4 && len(trimmed) > lvl && trimmed[lvl] == ' ' {
			title := strings.TrimSpace(trimmed[lvl+1:])
			if title != "" {
				outline = append(outline, OutlineItem{Level: lvl, Title: clipRunes(title, 80)})
				if len(outline) >= 80 {
					break
				}
			}
		}
	}
	return outline
}

// extractPDFHybrid upgrades PDF text extraction with a 3-tier native pipeline:
//  1. Native Rust `anydoc` (pdf-inspector) -> clean GitHub-Flavored Markdown with reading order & tables
//  2. Native PDFium (Chrome PDF engine) -> exact page count, UTF-16 text fallback, and scanned-page detection
//  3. Pure-Go regex stream parser fallback (only if native DLL/dylib is unavailable)
func extractPDFHybrid(path string) ExtractedDoc {
	f, err := os.Open(path)
	if err != nil {
		return ExtractedDoc{}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxExtractFileBytes))
	if err != nil || len(raw) == 0 {
		return ExtractedDoc{}
	}

	anydocRes, anydocOK := ParseDocumentBytesWithAnydoc(raw, filepath.Base(path))
	pdfiumInsp, pdfiumOK := InspectPDFBytesWithPDFium(raw)

	pageCount := 0
	if pdfiumOK && pdfiumInsp.PageCount > 0 {
		pageCount = pdfiumInsp.PageCount
	} else if anydocOK && anydocRes.PageCount > 0 {
		pageCount = anydocRes.PageCount
	}

	// Encrypted PDF: never index garbage bytes.
	if (anydocOK && anydocRes.ErrorKind == "encrypted") || (pdfiumOK && pdfiumInsp.Encrypted) {
		return ExtractedDoc{
			PageCount: pageCount,
			Excerpt:   "加密 PDF 文档（受密码保护），无法自动提取正文。",
		}
	}

	// Tier 1: anydoc succeeded with rich Markdown.
	if anydocOK && anydocRes.OK && strings.TrimSpace(anydocRes.Markdown) != "" {
		md := strings.TrimSpace(anydocRes.Markdown)
		if pageCount == 0 {
			pageCount = len(pdfPageRe.FindAll(raw, -1))
			if pageCount == 0 {
				pageCount = 1
			}
		}
		out := ExtractedDoc{
			Text:      md,
			Outline:   extractMarkdownOutline(md),
			PageCount: pageCount,
		}
		if pdfiumOK && len(pdfiumInsp.ScannedPages) > 0 {
			out.Excerpt = buildExcerpt(md, 140) + fmt.Sprintf("（另含 %d 页图片扫描页，可点击 OCR 补全）", len(pdfiumInsp.ScannedPages))
		}
		return out
	}

	// Tier 2: PDFium per-page extraction (handles mixed text + scanned PDFs and complex CJK encodings).
	if pdfiumOK && pdfiumInsp.PageCount > 0 {
		var textParts []string
		for _, p := range pdfiumInsp.Pages {
			if t := strings.TrimSpace(p.Text); t != "" {
				textParts = append(textParts, fmt.Sprintf("## 第 %d 页\n\n%s", p.PageNum, t))
			}
		}
		if len(textParts) > 0 {
			joined := strings.Join(textParts, "\n\n")
			out := ExtractedDoc{
				Text:      joined,
				Outline:   extractMarkdownOutline(joined),
				PageCount: pdfiumInsp.PageCount,
			}
			if len(pdfiumInsp.ScannedPages) > 0 {
				out.Excerpt = buildExcerpt(joined, 130) + fmt.Sprintf("（另含 %d 页扫描页，可点 OCR 识别）", len(pdfiumInsp.ScannedPages))
			}
			return out
		}
		if len(pdfiumInsp.ScannedPages) > 0 {
			return ExtractedDoc{
				PageCount: pdfiumInsp.PageCount,
				Excerpt:   fmt.Sprintf("扫描版 PDF（共 %d 页，含 %d 页图片扫描页），点击「OCR 识别」可调用 OCR 模型提取文字。", pdfiumInsp.PageCount, len(pdfiumInsp.ScannedPages)),
			}
		}
	}

	// anydoc explicitly flagged scanned PDF (when PDFium wasn't loaded).
	if anydocOK && anydocRes.ErrorKind == "needs_ocr" {
		pc := anydocRes.PageCount
		if pc == 0 {
			pc = len(anydocRes.NeedsOCRPages)
		}
		return ExtractedDoc{
			PageCount: pc,
			Excerpt:   fmt.Sprintf("扫描版 PDF（共 %d 页，含 %d 页图片扫描页），点击「OCR 识别」提取文字。", pc, len(anydocRes.NeedsOCRPages)),
		}
	}

	// Tier 3: Pure-Go fallback if neither anydoc nor PDFium is available.
	return extractPDF(path)
}

// ExtractPDFWithOCR performs OpsCore-style hybrid PDF parsing: extracts text layers natively
// via PDFium/anydoc, renders image-only scanned pages via PDFium to PNG (max 2048px), calls
// the configured Fancun OCR provider per scanned page, and splices all pages in page order.
func ExtractPDFWithOCR(path string, ocr OCRProvider) (ExtractedDoc, error) {
	if ocr == nil {
		return ExtractedDoc{}, errors.New("OCR 服务未配置")
	}
	f, err := os.Open(path)
	if err != nil {
		return ExtractedDoc{}, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxExtractFileBytes))
	if err != nil || len(raw) == 0 {
		return ExtractedDoc{}, errors.New("读取 PDF 文件失败")
	}

	insp, pdfiumOK := InspectPDFBytesWithPDFium(raw)
	if !pdfiumOK {
		return ExtractedDoc{}, errors.New("未加载 PDFium 渲染库（doc-parse/pdfium），无法渲染扫描版 PDF 页面进行 OCR")
	}
	if insp.Encrypted {
		return ExtractedDoc{}, errors.New("该 PDF 受密码加密保护，无法执行 OCR")
	}
	if insp.PageCount == 0 {
		return ExtractedDoc{}, errors.New("PDF 无有效页面")
	}

	// Identify pages needing OCR: scanned pages detected by PDFium, plus any pages flagged by anydoc.
	ocrPageSet := make(map[int]bool, len(insp.ScannedPages))
	for _, p := range insp.ScannedPages {
		ocrPageSet[p] = true
	}
	anydocRes, anydocOK := ParseDocumentBytesWithAnydoc(raw, filepath.Base(path))
	if anydocOK && !anydocRes.OK && anydocRes.ErrorKind == "needs_ocr" {
		for _, p := range anydocRes.NeedsOCRPages {
			ocrPageSet[p] = true
		}
	}

	// If no scanned pages at all, return anydoc Markdown or PDFium text directly.
	if len(ocrPageSet) == 0 {
		if anydocOK && anydocRes.OK && strings.TrimSpace(anydocRes.Markdown) != "" {
			md := strings.TrimSpace(anydocRes.Markdown)
			return ExtractedDoc{
				Text:      md,
				Excerpt:   buildExcerpt(md, 180),
				Outline:   extractMarkdownOutline(md),
				PageCount: insp.PageCount,
			}, nil
		}
		var parts []string
		for _, p := range insp.Pages {
			if t := strings.TrimSpace(p.Text); t != "" {
				parts = append(parts, fmt.Sprintf("## 第 %d 页\n\n%s", p.PageNum, t))
			}
		}
		joined := strings.Join(parts, "\n\n")
		return ExtractedDoc{
			Text:      joined,
			Excerpt:   buildExcerpt(joined, 180),
			Outline:   extractMarkdownOutline(joined),
			PageCount: insp.PageCount,
		}, nil
	}

	// Collect up to maxPDFOCRPages scanned page numbers in ascending order.
	pagesToRender := make([]int, 0, len(ocrPageSet))
	for p := 1; p <= insp.PageCount; p++ {
		if ocrPageSet[p] {
			pagesToRender = append(pagesToRender, p)
			if len(pagesToRender) >= maxPDFOCRPages {
				break
			}
		}
	}

	rendered, err := RenderPDFPagesToPNG(raw, pagesToRender, pdfiumOCRMaxSide)
	if err != nil {
		return ExtractedDoc{}, fmt.Errorf("渲染 PDF 扫描页失败: %w", err)
	}

	ocrByPage := make(map[int]string, len(rendered))
	var firstOCRErr string
	ocrSucceeded := 0
	for _, pageNum := range pagesToRender {
		pngBytes := rendered[pageNum]
		if len(pngBytes) == 0 {
			continue
		}
		tmp, err := os.CreateTemp("", fmt.Sprintf("fancun-pdf-p%d-*.png", pageNum))
		if err != nil {
			continue
		}
		tmpPath := tmp.Name()
		_, wErr := tmp.Write(pngBytes)
		_ = tmp.Close()
		if wErr != nil {
			_ = os.Remove(tmpPath)
			continue
		}
		res := ocr.RecognizeImagePath(tmpPath)
		_ = os.Remove(tmpPath)
		if res.OK {
			if txt := strings.TrimSpace(res.Text); txt != "" {
				ocrByPage[pageNum] = txt
				ocrSucceeded++
			}
		} else if firstOCRErr == "" {
			firstOCRErr = strings.TrimSpace(res.Error)
		}
	}

	// Assemble all pages in strict 1..N order.
	var sections []string
	for _, p := range insp.Pages {
		if txt, ok := ocrByPage[p.PageNum]; ok {
			sections = append(sections, fmt.Sprintf("## 第 %d 页（OCR）\n\n%s", p.PageNum, txt))
			continue
		}
		if t := strings.TrimSpace(p.Text); t != "" {
			sections = append(sections, fmt.Sprintf("## 第 %d 页\n\n%s", p.PageNum, t))
		}
	}
	if len(sections) == 0 {
		if firstOCRErr != "" {
			return ExtractedDoc{}, errors.New(firstOCRErr)
		}
		return ExtractedDoc{}, errors.New("PDF 扫描页 OCR 未识别到文字内容")
	}

	joined := clipRunes(strings.Join(sections, "\n\n"), maxExtractTextRunes)
	excerpt := buildExcerpt(joined, 180)
	if ocrSucceeded > 0 && len(ocrPageSet) > maxPDFOCRPages {
		excerpt = fmt.Sprintf("已完成前 %d/%d 页扫描页 OCR；%s", maxPDFOCRPages, len(ocrPageSet), buildExcerpt(joined, 120))
	}
	return ExtractedDoc{
		Text:      joined,
		Excerpt:   excerpt,
		Outline:   extractMarkdownOutline(joined),
		PageCount: insp.PageCount,
	}, nil
}
