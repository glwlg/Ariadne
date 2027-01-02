package workdocs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"unicode/utf16"
)

// PDFRenderedPageForRedaction holds a single PDF page rendered to RGBA along with
// exact pixel-space text-layer redaction rects and embedded image rects from PDFium.
type PDFRenderedPageForRedaction struct {
	PageNum             int
	WidthPt             float64
	HeightPt            float64
	Image               *image.RGBA
	TextMaskRects       []image.Rectangle
	TextHitCount        int
	HasImage            bool
	HasText             bool
	ImageRects          []image.Rectangle
	ImageBoundsComplete bool
}

type pdfRasterPage struct {
	WidthPt  float64
	HeightPt float64
	WidthPx  int
	HeightPx int
	JPEG     []byte
}

func pdfTextByteOffsetToUTF16Index(text string, byteOffset int) int {
	if byteOffset <= 0 {
		return 0
	}
	if byteOffset > len(text) {
		byteOffset = len(text)
	}
	return len(utf16.Encode([]rune(text[:byteOffset])))
}

func pdfUserRectToPixelRect(left, top, right, bottom, boxL, boxB, boxR, boxT float64, rotation, wPx, hPx int) image.Rectangle {
	boxW := boxR - boxL
	boxH := boxT - boxB
	if boxW <= 0 || boxH <= 0 || wPx <= 0 || hPx <= 0 {
		return image.Rectangle{}
	}
	u0 := (left - boxL) / boxW
	u1 := (right - boxL) / boxW
	v0 := (bottom - boxB) / boxH
	v1 := (top - boxB) / boxH

	var sx0, sy0, sx1, sy1 float64
	switch ((rotation % 4) + 4) % 4 {
	case 1: // 90 deg CW
		sx0, sy0 = v0, u0
		sx1, sy1 = v1, u1
	case 2: // 180 deg
		sx0, sy0 = 1-u1, v0
		sx1, sy1 = 1-u0, v1
	case 3: // 270 deg CW (90 deg CCW)
		sx0, sy0 = 1-v1, 1-u1
		sx1, sy1 = 1-v0, 1-u0
	default: // 0 deg
		sx0, sy0 = u0, 1-v1
		sx1, sy1 = u1, 1-v0
	}
	if sx0 > sx1 {
		sx0, sx1 = sx1, sx0
	}
	if sy0 > sy1 {
		sy0, sy1 = sy1, sy0
	}

	const pad = 2
	x0 := int(math.Floor(sx0*float64(wPx))) - pad
	x1 := int(math.Ceil(sx1*float64(wPx))) + pad
	y0 := int(math.Floor(sy0*float64(hPx))) - pad
	y1 := int(math.Ceil(sy1*float64(hPx))) + pad

	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > wPx {
		x1 = wPx
	}
	if y1 > hPx {
		y1 = hPx
	}
	if x1 <= x0 || y1 <= y0 {
		return image.Rectangle{}
	}
	return image.Rect(x0, y0, x1, y1)
}

func paintPDFTextMasks(img *image.RGBA, rects []image.Rectangle) {
	if img == nil || len(rects) == 0 {
		return
	}
	bounds := img.Bounds()
	fill := color.RGBA{R: 24, G: 28, B: 36, A: 255}
	for _, r := range rects {
		clipped := r.Intersect(bounds)
		if clipped.Empty() {
			continue
		}
		for y := clipped.Min.Y; y < clipped.Max.Y; y++ {
			rowOff := img.PixOffset(clipped.Min.X, y)
			for x := clipped.Min.X; x < clipped.Max.X; x++ {
				img.Pix[rowOff] = fill.R
				img.Pix[rowOff+1] = fill.G
				img.Pix[rowOff+2] = fill.B
				img.Pix[rowOff+3] = fill.A
				rowOff += 4
			}
		}
	}
}

func rgbaToPNGBytes(img *image.RGBA) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decodeImageToRGBA(raw []byte) (*image.RGBA, error) {
	decoded, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if rgba, ok := decoded.(*image.RGBA); ok {
		return rgba, nil
	}
	b := decoded.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			out.Set(x, y, decoded.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return out, nil
}

// buildImageOnlyPDF writes a clean, metadata-free PDF 1.4 containing exclusively
// rasterized redacted page images (DCTDecode JPEG XObjects), eliminating all original
// hidden text layers, author metadata, annotations, and customXml streams.
func buildImageOnlyPDF(pages []pdfRasterPage) ([]byte, error) {
	if len(pages) == 0 {
		return nil, errors.New("无有效页面可生成 PDF")
	}

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")

	// Object ID allocation:
	//   1 = Catalog
	//   2 = Pages
	//   For page i (0-based):
	//     pageObj = 3 + i*3
	//     imgObj  = 4 + i*3
	//     cntObj  = 5 + i*3
	totalObjs := 2 + len(pages)*3
	offsets := make([]int, totalObjs+1)

	writeObj := func(id int, fn func(w *bytes.Buffer)) {
		offsets[id] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n", id)
		fn(&buf)
		buf.WriteString("\nendobj\n")
	}

	writeObj(1, func(w *bytes.Buffer) {
		w.WriteString("<< /Type /Catalog /Pages 2 0 R >>")
	})

	writeObj(2, func(w *bytes.Buffer) {
		w.WriteString("<< /Type /Pages /Kids [")
		for i := range pages {
			if i > 0 {
				w.WriteByte(' ')
			}
			fmt.Fprintf(w, "%d 0 R", 3+i*3)
		}
		fmt.Fprintf(w, "] /Count %d >>", len(pages))
	})

	for i, p := range pages {
		pageObj := 3 + i*3
		imgObj := 4 + i*3
		cntObj := 5 + i*3
		wPt := p.WidthPt
		hPt := p.HeightPt
		if wPt <= 1 {
			wPt = 595.28
		}
		if hPt <= 1 {
			hPt = 841.89
		}
		contentStream := fmt.Sprintf("q %.2f 0 0 %.2f 0 0 cm /Im0 Do Q", wPt, hPt)

		writeObj(pageObj, func(w *bytes.Buffer) {
			fmt.Fprintf(w,
				"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Resources << /XObject << /Im0 %d 0 R >> >> /Contents %d 0 R >>",
				wPt, hPt, imgObj, cntObj,
			)
		})
		writeObj(imgObj, func(w *bytes.Buffer) {
			fmt.Fprintf(w,
				"<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n",
				p.WidthPx, p.HeightPx, len(p.JPEG),
			)
			w.Write(p.JPEG)
			w.WriteString("\nendstream")
		})
		writeObj(cntObj, func(w *bytes.Buffer) {
			fmt.Fprintf(w, "<< /Length %d >>\nstream\n%s\nendstream", len(contentStream), contentStream)
		})
	}

	xrefOffset := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", totalObjs+1)
	for id := 1; id <= totalObjs; id++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[id])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", totalObjs+1, xrefOffset)
	return buf.Bytes(), nil
}

func mergePDFImageRects(rects []image.Rectangle, pageBounds image.Rectangle) []image.Rectangle {
	const pad = 8
	const minDim = 16
	const mergeGap = 12

	filtered := make([]image.Rectangle, 0, len(rects))
	for _, r := range rects {
		clipped := r.Intersect(pageBounds)
		if clipped.Dx() < minDim || clipped.Dy() < minDim {
			continue
		}
		padded := image.Rect(
			clipped.Min.X-pad,
			clipped.Min.Y-pad,
			clipped.Max.X+pad,
			clipped.Max.Y+pad,
		).Intersect(pageBounds)
		if !padded.Empty() {
			filtered = append(filtered, padded)
		}
	}
	if len(filtered) <= 1 {
		return filtered
	}
	changed := true
	for changed {
		changed = false
		out := make([]image.Rectangle, 0, len(filtered))
		used := make([]bool, len(filtered))
		for i := 0; i < len(filtered); i++ {
			if used[i] {
				continue
			}
			cur := filtered[i]
			used[i] = true
			for j := i + 1; j < len(filtered); j++ {
				if used[j] {
					continue
				}
				expanded := image.Rect(
					cur.Min.X-mergeGap, cur.Min.Y-mergeGap,
					cur.Max.X+mergeGap, cur.Max.Y+mergeGap,
				)
				if expanded.Overlaps(filtered[j]) {
					cur = cur.Union(filtered[j])
					used[j] = true
					changed = true
				}
			}
			out = append(out, cur)
		}
		filtered = out
	}
	return filtered
}

func cropRGBA(src *image.RGBA, r image.Rectangle) *image.RGBA {
	clipped := r.Intersect(src.Bounds())
	w, h := clipped.Dx(), clipped.Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		srcOff := src.PixOffset(clipped.Min.X, clipped.Min.Y+y)
		dstOff := out.PixOffset(0, y)
		copy(out.Pix[dstOff:dstOff+w*4], src.Pix[srcOff:srcOff+w*4])
	}
	return out
}

func blitRGBA(dst *image.RGBA, src *image.RGBA, at image.Point) {
	if dst == nil || src == nil {
		return
	}
	sb := src.Bounds()
	db := dst.Bounds()
	for y := 0; y < sb.Dy(); y++ {
		dy := at.Y + y
		if dy < db.Min.Y || dy >= db.Max.Y {
			continue
		}
		xStart := 0
		if at.X < db.Min.X {
			xStart = db.Min.X - at.X
		}
		xEnd := sb.Dx()
		if at.X+xEnd > db.Max.X {
			xEnd = db.Max.X - at.X
		}
		if xEnd <= xStart {
			continue
		}
		srcOff := src.PixOffset(sb.Min.X+xStart, sb.Min.Y+y)
		dstOff := dst.PixOffset(at.X+xStart, dy)
		copy(dst.Pix[dstOff:dstOff+(xEnd-xStart)*4], src.Pix[srcOff:srcOff+(xEnd-xStart)*4])
	}
}

// WriteVisualRedactedPDF renders a PDF containing images/diagrams/scans via native PDFium,
// redacts text-layer sensitive spans with pixel-exact glyph masks AND runs Fail-Closed OCR
// visual redaction on every page containing images, then repacks into a clean metadata-free
// rasterized `.pdf` preserving layout and images with zero underlying plaintext leakage.
func (s *Service) WriteVisualRedactedPDF(srcPath, dstPath string) (FileRedactReport, error) {
	return s.WriteVisualRedactedPDFWithProgress(srcPath, dstPath, nil)
}

// WriteVisualRedactedPDFWithProgress is WriteVisualRedactedPDF with fine-grained stage progress reporting.
func (s *Service) WriteVisualRedactedPDFWithProgress(srcPath, dstPath string, onProgress RedactProgressFunc) (FileRedactReport, error) {
	return s.WriteVisualRedactedPDFWithContext(context.Background(), srcPath, dstPath, onProgress)
}

// WriteVisualRedactedPDFWithContext renders and redacts PDF pages one at a time via native
// PDFium, immediately JPEG-compressing each page to keep peak memory O(1 page), verifying
// OCR output dimensions before blitting, and respecting ctx cancellation.
func (s *Service) WriteVisualRedactedPDFWithContext(ctx context.Context, srcPath, dstPath string, onProgress RedactProgressFunc) (FileRedactReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return FileRedactReport{SourcePath: srcPath, OutputPath: dstPath}, err
	}
	report := FileRedactReport{
		SourcePath:     srcPath,
		OutputPath:     dstPath,
		OutputName:     filepath.Base(dstPath),
		CategoryCounts: make(map[string]int),
	}
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return report, err
	}
	if len(raw) == 0 {
		return report, errors.New("PDF 文件为空")
	}
	if int64(len(raw)) > maxExtractFileBytes {
		return report, fmt.Errorf("PDF 超过大小上限（%d MB），已拦截视觉重绘导出", maxExtractFileBytes>>20)
	}

	s.mu.RLock()
	imgRedactor := s.imageRedactor
	s.mu.RUnlock()

	emitRedactProgress(onProgress, "正在逐页渲染与脱敏 PDF", "流式提取文本坐标与内嵌图片区域", 10)

	var rasterPages []pdfRasterPage
	totalHits := 0

	encrypted, err := RenderAndLocatePDFRedactionsEach(ctx, raw, pdfiumOCRMaxSide, func(text string) []RedactionSpan {
		return s.FindSensitiveSpans(text)
	}, func(totalPages int, p PDFRenderedPageForRedaction) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.Image == nil {
			return nil
		}
		if len(p.TextMaskRects) > 0 {
			paintPDFTextMasks(p.Image, p.TextMaskRects)
			totalHits += p.TextHitCount
		}

		type cropJob struct {
			rect     image.Rectangle
			fullPage bool
		}
		var jobs []cropJob
		if p.HasImage {
			pageBounds := p.Image.Bounds()
			pageArea := int64(pageBounds.Dx()) * int64(pageBounds.Dy())
			if p.HasText && p.ImageBoundsComplete {
				merged := mergePDFImageRects(p.ImageRects, pageBounds)
				if len(merged) == 0 && len(p.ImageRects) > 0 {
					// Decorative sub-16px bitmaps only.
				} else {
					var mergedArea int64
					for _, r := range merged {
						mergedArea += int64(r.Dx()) * int64(r.Dy())
					}
					if len(merged) > 0 && pageArea > 0 && mergedArea*100 < pageArea*75 {
						for _, r := range merged {
							jobs = append(jobs, cropJob{rect: r, fullPage: false})
						}
					} else {
						jobs = append(jobs, cropJob{rect: pageBounds, fullPage: true})
					}
				}
			} else {
				jobs = append(jobs, cropJob{rect: pageBounds, fullPage: true})
			}
		}

		if len(jobs) > 0 {
			if imgRedactor == nil {
				return errors.New("该 PDF 包含图片或扫描页，但未配置识图打码服务，为避免图片敏感信息泄露已自动拦截")
			}
			const maxWorkers = 3
			workers := len(jobs)
			if workers > maxWorkers {
				workers = maxWorkers
			}
			var pageMu sync.Mutex
			jobCh := make(chan cropJob, len(jobs))
			for _, j := range jobs {
				jobCh <- j
			}
			close(jobCh)

			var firstErr atomic.Pointer[error]
			var pageOCRHits atomic.Int64
			var wg sync.WaitGroup
			for w := 0; w < workers; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for job := range jobCh {
						if firstErr.Load() != nil || ctx.Err() != nil {
							return
						}
						pageMu.Lock()
						var targetImg *image.RGBA
						if job.fullPage {
							targetImg = p.Image
						} else {
							targetImg = cropRGBA(p.Image, job.rect)
						}
						expectedSize := targetImg.Bounds().Size()
						pageMu.Unlock()

						pngBytes, encErr := rgbaToPNGBytes(targetImg)
						if encErr != nil {
							wrapped := fmt.Errorf("编码第 %d 页图片失败: %w", p.PageNum, encErr)
							firstErr.CompareAndSwap(nil, &wrapped)
							return
						}
						redactedPNG, imgHits, redErr := imgRedactor(pngBytes)
						if redErr != nil {
							wrapped := fmt.Errorf("第 %d 页图片识图打码失败（已自动拦截）: %w", p.PageNum, redErr)
							firstErr.CompareAndSwap(nil, &wrapped)
							return
						}
						redactedImg, decErr := decodeImageToRGBA(redactedPNG)
						if decErr != nil {
							wrapped := fmt.Errorf("解码第 %d 页打码结果失败: %w", p.PageNum, decErr)
							firstErr.CompareAndSwap(nil, &wrapped)
							return
						}
						if redactedImg.Bounds().Size() != expectedSize {
							wrapped := fmt.Errorf("第 %d 页图片打码输出尺寸不一致（期望 %v，实际 %v），已按安全策略拦截", p.PageNum, expectedSize, redactedImg.Bounds().Size())
							firstErr.CompareAndSwap(nil, &wrapped)
							return
						}
						pageOCRHits.Add(int64(imgHits))
						pageMu.Lock()
						if job.fullPage {
							p.Image = redactedImg
						} else {
							blitRGBA(p.Image, redactedImg, job.rect.Min)
						}
						pageMu.Unlock()
					}
				}()
			}
			wg.Wait()
			if err := ctx.Err(); err != nil {
				return err
			}
			if errPtr := firstErr.Load(); errPtr != nil {
				return *errPtr
			}
			totalHits += int(pageOCRHits.Load())
		}

		var jpegBuf bytes.Buffer
		if err := jpeg.Encode(&jpegBuf, p.Image, &jpeg.Options{Quality: 88}); err != nil {
			return fmt.Errorf("压缩第 %d 页 PDF 图像失败: %w", p.PageNum, err)
		}
		b := p.Image.Bounds()
		rasterPages = append(rasterPages, pdfRasterPage{
			WidthPt:  p.WidthPt,
			HeightPt: p.HeightPt,
			WidthPx:  b.Dx(),
			HeightPx: b.Dy(),
			JPEG:     jpegBuf.Bytes(),
		})
		// Release full RGBA buffer immediately before next page is rendered.
		p.Image = nil

		pct := 12 + float32(p.PageNum)*74.0/float32(max(1, totalPages))
		emitRedactProgress(
			onProgress,
			fmt.Sprintf("正在逐页脱敏 PDF（%d/%d 页）", p.PageNum, totalPages),
			fmt.Sprintf("累计遮盖 %d 处敏感内容", totalHits),
			pct,
		)
		return nil
	})
	if encrypted {
		return report, errors.New("该 PDF 受密码加密无法读取，为防泄密已自动拦截")
	}
	if err != nil {
		return report, err
	}
	if len(rasterPages) == 0 {
		return report, errors.New("PDF 无有效页面")
	}

	emitRedactProgress(onProgress, "正在重封纯净 PDF", fmt.Sprintf("封装 %d 页高清脱敏画面并剥离隐形元数据", len(rasterPages)), 88)
	pdfBytes, err := buildImageOnlyPDF(rasterPages)
	if err != nil {
		return report, err
	}
	if err := writeFileAtomic(dstPath, pdfBytes); err != nil {
		return report, err
	}

	emitRedactProgress(onProgress, "正在执行零明文二次回扫", "核验输出 PDF 无残留敏感原文与元数据", 94)
	audit := s.auditRedactedFileWithExt(dstPath, ".pdf")
	report.HitTotal = totalHits
	report.ScrubbedMetadata = 1
	report.AuditPassed = audit.Passed
	report.AuditBlockedReason = audit.BlockedReason
	if !audit.Passed {
		_ = os.Remove(dstPath)
		return report, fmt.Errorf("二次回扫安全拦截: %s", audit.BlockedReason)
	}
	return report, nil
}
