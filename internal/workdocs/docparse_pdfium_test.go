package workdocs

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakePDFOCR struct {
	calls int
	text  string
}

func (f *fakePDFOCR) RecognizeImagePath(path string) OCRTextResult {
	f.calls++
	raw, err := os.ReadFile(path)
	if err != nil {
		return OCRTextResult{OK: false, Error: err.Error()}
	}
	if _, err := png.DecodeConfig(bytes.NewReader(raw)); err != nil {
		return OCRTextResult{OK: false, Error: "invalid png: " + err.Error()}
	}
	return OCRTextResult{OK: true, Text: f.text}
}

// buildMinimalValidPDF creates a standards-compliant PDF 1.4 with proper xref offsets.
// Page 1 has real selectable text; if includeScannedPage2 is true, Page 2 is an image-only scanned page.
func buildMinimalValidPDF(page1Text string, includeScannedPage2 bool) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	var offsets []int
	writeObj := func(num int, body string) {
		offsets = append(offsets, buf.Len())
		buf.WriteString(fmt.Sprintf("%d 0 obj\n%s\nendobj\n", num, body))
	}

	kids := "[3 0 R]"
	pageCount := 1
	if includeScannedPage2 {
		kids = "[3 0 R 6 0 R]"
		pageCount = 2
	}

	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, fmt.Sprintf("<< /Type /Pages /Kids %s /Count %d >>", kids, pageCount))
	writeObj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>")
	writeObj(4, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	stream1 := fmt.Sprintf("BT /F1 18 Tf 72 720 Td (%s) Tj ET", page1Text)
	writeObj(5, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream1), stream1))

	if includeScannedPage2 {
		writeObj(6, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /XObject << /Im1 7 0 R >> >> /Contents 8 0 R >>")
		// 2x2 RGB raw image (12 bytes)
		imgData := "\xff\x00\x00\x00\xff\x00\x00\x00\xff\xff\xff\x00"
		writeObj(7, fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width 2 /Height 2 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Length %d >>\nstream\n%s\nendstream", len(imgData), imgData))
		stream2 := "q 400 0 0 400 72 300 cm /Im1 Do Q"
		writeObj(8, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream2), stream2))
	}

	xrefPos := buf.Len()
	buf.WriteString(fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1))
	for _, off := range offsets {
		buf.WriteString(fmt.Sprintf("%010d 00000 n \n", off))
	}
	buf.WriteString(fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefPos))
	return buf.Bytes()
}

func TestNativeAnydocAndPDFiumHybridPipeline(t *testing.T) {
	// 1. Verify native Rust anydoc parses RTF & valid text PDF cleanly when built locally.
	if lib := findDocParseLibPath(); lib != "" {
		res, ok := ParseDocumentBytesWithAnydoc([]byte(`{\rtf1\ansi Hello Native Anydoc!}`), "hello.rtf")
		if !ok || !res.OK || !strings.Contains(res.Markdown, "Hello Native Anydoc!") {
			t.Fatalf("expected native anydoc RTF parse to succeed, ok=%v res=%+v", ok, res)
		}

		pdfBytes := buildMinimalValidPDF("Fancun Architecture Proposal 2026", false)
		pdfPath := filepath.Join(t.TempDir(), "proposal.pdf")
		if err := os.WriteFile(pdfPath, pdfBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		ext := extractPDFHybrid(pdfPath)
		if !strings.Contains(ext.Text, "Fancun Architecture Proposal 2026") {
			t.Fatalf("expected native hybrid PDF extraction to contain text, got: %+v", ext)
		}
	} else {
		t.Log("skipping native anydoc assertions: fancun_docparse native library not built in this environment")
	}

	// 2. Verify native PDFium scanned-page detection, PNG rendering & hybrid OCR splicing when available.
	if pdfiumLib := findPDFiumLibPath(); pdfiumLib != "" {
		mixedBytes := buildMinimalValidPDF("Page One Native Text", true)
		insp, ok := InspectPDFBytesWithPDFium(mixedBytes)
		if !ok {
			t.Fatalf("InspectPDFBytesWithPDFium failed with lib=%s", pdfiumLib)
		}
		if insp.PageCount != 2 {
			t.Fatalf("expected 2 pages, got %+v", insp)
		}
		if len(insp.ScannedPages) != 1 || insp.ScannedPages[0] != 2 {
			t.Fatalf("expected page 2 detected as scanned image-only page, got %+v", insp.ScannedPages)
		}
		if !strings.Contains(insp.Pages[0].Text, "Page One Native Text") {
			t.Fatalf("expected page 1 text from PDFium, got %q", insp.Pages[0].Text)
		}

		mixedPath := filepath.Join(t.TempDir(), "mixed.pdf")
		if err := os.WriteFile(mixedPath, mixedBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		fakeOCR := &fakePDFOCR{text: "第二页扫描图片识别结果"}
		ocrDoc, err := ExtractPDFWithOCR(mixedPath, fakeOCR)
		if err != nil {
			t.Fatalf("ExtractPDFWithOCR failed: %v", err)
		}
		if fakeOCR.calls != 1 {
			t.Fatalf("expected OCR called once (only for scanned page 2), got %d", fakeOCR.calls)
		}
		if !strings.Contains(ocrDoc.Text, "Page One Native Text") || !strings.Contains(ocrDoc.Text, "第二页扫描图片识别结果") {
			t.Fatalf("expected merged text+OCR pages, got:\n%s", ocrDoc.Text)
		}
	} else {
		t.Log("skipping native PDFium assertions: libpdfium not present in this environment")
	}
}

func TestPDFUserRectToPixelRectRotations(t *testing.T) {
	// Point near top-left of unrotated page: left=50..150, bottom=700..750 on 500x1000 box.
	r0 := pdfUserRectToPixelRect(50, 750, 150, 700, 0, 0, 500, 1000, 0, 500, 1000)
	if r0.Min.X > 50 || r0.Max.X < 150 || r0.Min.Y > 250 || r0.Max.Y < 300 {
		t.Fatalf("unexpected rot=0 rect: %v", r0)
	}
	// 90 deg CW: u in [0.1,0.3], v in [0.7,0.75] -> sx in [0.7,0.75], sy in [0.1,0.3] on 1000x500 canvas.
	r1 := pdfUserRectToPixelRect(50, 750, 150, 700, 0, 0, 500, 1000, 1, 1000, 500)
	if r1.Min.X > 700 || r1.Max.X < 750 || r1.Min.Y > 50 || r1.Max.Y < 150 {
		t.Fatalf("unexpected rot=1 rect: %v", r1)
	}
	// 180 deg: sx in [0.7,0.9], sy in [0.7,0.75] on 500x1000 canvas.
	r2 := pdfUserRectToPixelRect(50, 750, 150, 700, 0, 0, 500, 1000, 2, 500, 1000)
	if r2.Min.X > 350 || r2.Max.X < 450 || r2.Min.Y > 700 || r2.Max.Y < 750 {
		t.Fatalf("unexpected rot=2 rect: %v", r2)
	}
	// 270 deg CW: sx in [0.25,0.3], sy in [0.7,0.9] on 1000x500 canvas.
	r3 := pdfUserRectToPixelRect(50, 750, 150, 700, 0, 0, 500, 1000, 3, 1000, 500)
	if r3.Min.X > 250 || r3.Max.X < 300 || r3.Min.Y > 350 || r3.Max.Y < 450 {
		t.Fatalf("unexpected rot=3 rect: %v", r3)
	}
}

func TestPDFVisualRedactionScheme1(t *testing.T) {
	pdfiumLib := findPDFiumLibPath()
	if pdfiumLib == "" {
		t.Skip("libpdfium not present in this environment")
	}

	tmpDir := t.TempDir()
	svc := NewServiceWithDir(filepath.Join(tmpDir, "data"), nil)
	defer svc.Close()

	if _, err := svc.AddRedactionEntry("NebulaCorp", CatOrg, false); err != nil {
		t.Fatalf("AddRedactionEntry failed: %v", err)
	}

	// 1. Pure-text PDF -> lightweight reversible .redacted.md
	purePath := filepath.Join(tmpDir, "NebulaCorp_pure.pdf")
	if err := os.WriteFile(purePath, buildMinimalValidPDF("Contract for NebulaCorp 2026", false), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(tmpDir, "out")
	repPure, err := svc.RedactFileToPath(purePath, outDir, "", "test")
	if err != nil {
		t.Fatalf("pure-text PDF redaction failed: %v", err)
	}
	if !strings.HasSuffix(repPure.OutputPath, ".redacted.md") {
		t.Fatalf("expected pure-text PDF to output .redacted.md, got %s", repPure.OutputPath)
	}
	mdBytes, err := os.ReadFile(repPure.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mdBytes), "NebulaCorp") || !strings.Contains(string(mdBytes), "⟪ORG_001⟫") {
		t.Fatalf("expected redacted token in pure PDF markdown, got:\n%s", string(mdBytes))
	}

	// 2. Mixed text+image PDF WITHOUT imageRedactor -> MUST Fail-Closed
	mixedPath := filepath.Join(tmpDir, "NebulaCorp_mixed.pdf")
	if err := os.WriteFile(mixedPath, buildMinimalValidPDF("Secret NebulaCorp Diagram Report", true), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RedactFileToPath(mixedPath, outDir, "", "test"); err == nil {
		t.Fatalf("expected Fail-Closed block when PDF contains images and imageRedactor is nil")
	}

	// 3. Mixed text+image PDF WITH imageRedactor -> visual redacted .pdf preserving layout & images
	imgRedactCalls := 0
	svc.SetImageRedactor(func(raw []byte) ([]byte, int, error) {
		imgRedactCalls++
		if _, err := png.DecodeConfig(bytes.NewReader(raw)); err != nil {
			return nil, 0, err
		}
		return raw, 2, nil
	})

	repMixed, err := svc.RedactFileToPath(mixedPath, outDir, "", "test")
	if err != nil {
		t.Fatalf("mixed PDF Scheme 1 visual redaction failed: %v", err)
	}
	if filepath.Ext(repMixed.OutputPath) != ".pdf" {
		t.Fatalf("expected image-containing PDF to output .pdf, got %s", repMixed.OutputPath)
	}
	if imgRedactCalls != 1 {
		t.Fatalf("expected imageRedactor called once (only for page 2 containing image), got %d", imgRedactCalls)
	}
	if !repMixed.AuditPassed || repMixed.HitTotal < 3 {
		t.Fatalf("expected AuditPassed=true and HitTotal>=3 (1 text + 2 image), got %+v", repMixed)
	}

	outBytes, err := os.ReadFile(repMixed.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(outBytes, []byte("%PDF-1.4")) {
		t.Fatalf("expected valid PDF 1.4 output header")
	}
	if bytes.Contains(outBytes, []byte("NebulaCorp")) {
		t.Fatalf("redacted visual PDF must not contain raw plaintext string anywhere in file")
	}

	outInsp, ok := InspectPDFBytesWithPDFium(outBytes)
	if !ok || outInsp.PageCount != 2 {
		t.Fatalf("expected output visual PDF to have 2 readable pages, ok=%v insp=%+v", ok, outInsp)
	}
	for _, p := range outInsp.Pages {
		if strings.TrimSpace(p.Text) != "" {
			t.Fatalf("expected zero text-layer residue in rasterized visual PDF page %d, got %q", p.PageNum, p.Text)
		}
		if !p.HasImage {
			t.Fatalf("expected rasterized page %d to embed page image", p.PageNum)
		}
	}

	// Render page 1 of output visual PDF and confirm dark slate mask block pixels are actually painted!
	renderedPNGs, err := RenderPDFPagesToPNG(outBytes, []int{1}, 1200)
	if err != nil || len(renderedPNGs[1]) == 0 {
		t.Fatalf("RenderPDFPagesToPNG failed on output visual PDF: %v", err)
	}
	img1, err := png.Decode(bytes.NewReader(renderedPNGs[1]))
	if err != nil {
		t.Fatalf("decode rendered page 1 PNG failed: %v", err)
	}
	darkMaskPixels := 0
	b := img1.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := img1.At(x, y).RGBA()
			r8, g8, b8 := int(r>>8), int(g>>8), int(bl>>8)
			// Expect dark slate mask around RGB(24, 28, 36) within JPEG tolerance.
			if absInt(r8-24) <= 22 && absInt(g8-28) <= 22 && absInt(b8-36) <= 22 {
				darkMaskPixels++
			}
		}
	}
	if darkMaskPixels < 200 {
		t.Fatalf("expected visible dark mask rectangle over 'NebulaCorp' on page 1, found only %d dark mask pixels (bounds=%v)", darkMaskPixels, image.Rect(0, 0, b.Dx(), b.Dy()))
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// buildTextAndInlineImagePDF builds a 1-page PDF containing BOTH selectable text
// and a compact embedded image (approx 200x100pt on a 595x842pt page).
func buildTextAndInlineImagePDF(text string) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	var offsets []int
	writeObj := func(num int, body string) {
		offsets = append(offsets, buf.Len())
		buf.WriteString(fmt.Sprintf("%d 0 obj\n%s\nendobj\n", num, body))
	}
	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	writeObj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R >> /XObject << /Im1 6 0 R >> >> /Contents 5 0 R >>")
	writeObj(4, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	stream := fmt.Sprintf("BT /F1 18 Tf 72 720 Td (%s) Tj ET\nq 200 0 0 100 72 400 cm /Im1 Do Q", text)
	writeObj(5, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	imgData := "\xff\x00\x00\x00\xff\x00\x00\x00\xff\xff\xff\x00"
	writeObj(6, fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width 2 /Height 2 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Length %d >>\nstream\n%s\nendstream", len(imgData), imgData))

	xrefPos := buf.Len()
	buf.WriteString(fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1))
	for _, off := range offsets {
		buf.WriteString(fmt.Sprintf("%010d 00000 n \n", off))
	}
	buf.WriteString(fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefPos))
	return buf.Bytes()
}

func TestPDFVisualRedactionCropsInlineImageInsteadOfFullPage(t *testing.T) {
	if findPDFiumLibPath() == "" {
		t.Skip("libpdfium not present in this environment")
	}
	tmpDir := t.TempDir()
	svc := NewServiceWithDir(filepath.Join(tmpDir, "data"), nil)
	defer svc.Close()
	if _, err := svc.AddRedactionEntry("NebulaCorp", CatOrg, false); err != nil {
		t.Fatal(err)
	}

	pdfPath := filepath.Join(tmpDir, "inline_img.pdf")
	if err := os.WriteFile(pdfPath, buildTextAndInlineImagePDF("Header for NebulaCorp"), 0o644); err != nil {
		t.Fatal(err)
	}

	var seenW, seenH int
	svc.SetImageRedactor(func(raw []byte) ([]byte, int, error) {
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			return nil, 0, err
		}
		seenW, seenH = cfg.Width, cfg.Height
		return raw, 1, nil
	})

	var progressStages []string
	rep, err := svc.RedactFileToPathWithProgress(pdfPath, filepath.Join(tmpDir, "out"), "", "test", func(ev RedactProgress) {
		progressStages = append(progressStages, ev.Stage)
	})
	if err != nil {
		t.Fatalf("inline-image PDF redaction failed: %v", err)
	}
	if !rep.AuditPassed || filepath.Ext(rep.OutputPath) != ".pdf" {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if len(progressStages) < 5 {
		t.Fatalf("expected fine-grained progress milestones (>=5), got %v", progressStages)
	}
	// Full page at 2x is ~1190x1684; cropped 200x100pt image (+pad) should be ~420x220!
	if seenW == 0 || seenH == 0 || seenW >= 700 || seenH >= 500 {
		t.Fatalf("expected OCR to receive cropped inline image (~420x220), got %dx%d", seenW, seenH)
	}
}
