package workdocs

import (
	"bytes"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"
)

type pdfiumFSRectF struct {
	Left   float32
	Top    float32
	Right  float32
	Bottom float32
}

// isLikelyScannedPDFPage detects scanned / image-dominant PDF pages even when a tiny
// page number, header watermark, or single-line OCR artifact exists in the text layer.
func isLikelyScannedPDFPage(pageText string, hasImage bool) bool {
	if !hasImage {
		return false
	}
	trimmed := strings.TrimSpace(pageText)
	if trimmed == "" {
		return true
	}
	meaningful := 0
	for _, r := range trimmed {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			meaningful++
		}
	}
	return meaningful < 12
}

const (
	pdfiumBitmapBGRA   = 4
	pdfiumRenderAnnot  = 0x01
	pdfiumPageObjImage = 3
	pdfiumPageObjForm  = 5
	pdfiumErrPassword  = 4
	pdfiumOCRMaxSide   = 2048
)

// PDFPageInspection describes one page inspected via native PDFium.
type PDFPageInspection struct {
	PageNum      int    // 1-based page number
	Text         string // Extracted Unicode text from PDF text layer
	HasImage     bool   // Contains at least one FPDF_PAGEOBJ_IMAGE
	IsScanned    bool   // Empty/near-empty text layer AND contains image object(s)
	WidthPt      float64
	HeightPt     float64
}

// PDFInspectionResult holds whole-document inspection output from native PDFium.
type PDFInspectionResult struct {
	PageCount    int
	Encrypted    bool
	Pages        []PDFPageInspection
	ScannedPages []int // 1-based page numbers requiring OCR
}

var pdfiumMu sync.Mutex

func pdfiumLibFileName() string {
	switch runtime.GOOS {
	case "windows":
		return "pdfium.dll"
	case "darwin":
		return "libpdfium.dylib"
	default:
		return "libpdfium.so"
	}
}

func findPDFiumLibPath() string {
	if env := strings.TrimSpace(os.Getenv("FANCUN_PDFIUM_LIB")); env != "" {
		if info, err := os.Stat(env); err == nil && !info.IsDir() {
			return env
		}
	}
	name := pdfiumLibFileName()
	var candidates []string
	if exe, err := os.Executable(); err == nil && exe != "" {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "doc-parse", name),
			filepath.Join(dir, name),
			filepath.Join(dir, "..", "Frameworks", name),
			filepath.Join(dir, "..", "Resources", "doc-parse", name),
		)
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		candidates = append(candidates,
			filepath.Join(wd, "bin", "doc-parse", name),
			filepath.Join(wd, "..", "..", "bin", "doc-parse", name),
		)
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

func decodeUTF16LEClean(u16 []uint16) string {
	end := len(u16)
	for end > 0 && u16[end-1] == 0 {
		end--
	}
	if end == 0 {
		return ""
	}
	s := string(utf16.Decode(u16[:end]))
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}

func computePDFRenderPixelSize(widthPt, heightPt float64, maxSide int) (int, int) {
	if widthPt <= 1 {
		widthPt = 595
	}
	if heightPt <= 1 {
		heightPt = 842
	}
	if maxSide <= 0 {
		maxSide = pdfiumOCRMaxSide
	}
	maxDim := math.Max(widthPt, heightPt)
	scale := math.Min(2.0, float64(maxSide)/maxDim)
	if scale < 0.5 {
		scale = 0.5
	}
	w := int(math.Round(widthPt * scale))
	h := int(math.Round(heightPt * scale))
	if w < 16 {
		w = 16
	}
	if h < 16 {
		h = 16
	}
	if w > maxSide {
		w = maxSide
	}
	if h > maxSide {
		h = maxSide
	}
	return w, h
}

func encodeBGRAPixelsToPNG(bgra []byte, w, h int) ([]byte, error) {
	// Convert BGRA -> opaque RGBA in-place.
	for i := 0; i+3 < len(bgra); i += 4 {
		bgra[i], bgra[i+2] = bgra[i+2], bgra[i]
		bgra[i+3] = 255
	}
	img := &image.RGBA{
		Pix:    bgra,
		Stride: w * 4,
		Rect:   image.Rect(0, 0, w, h),
	}
	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
