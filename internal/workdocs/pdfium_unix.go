//go:build darwin || linux

package workdocs

import (
	"context"
	"errors"
	"fmt"
	"image"
	"runtime"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego"
)

type pdfiumUnixAPI struct {
	initLibrary        uintptr
	loadMemDocument    uintptr
	closeDocument      uintptr
	getLastError       uintptr
	getPageCount       uintptr
	getPageSizeByIndex uintptr
	loadPage           uintptr
	closePage          uintptr
	textLoadPage       uintptr
	textCountChars     uintptr
	textGetText        uintptr
	textCountRects     uintptr
	textGetRect        uintptr
	textClosePage      uintptr
	pageGetCropBox      uintptr
	pageGetMediaBox     uintptr
	pageGetRotation     uintptr
	pageCountObjects    uintptr
	pageGetObject       uintptr
	pageObjGetType      uintptr
	pageObjGetBounds    uintptr
	formObjCountObjects uintptr
	formObjGetObject    uintptr
	pageGetAnnotCount   uintptr
	pageGetAnnot        uintptr
	pageCloseAnnot      uintptr
	annotGetRect        uintptr
	annotGetStringValue uintptr
	bitmapCreateEx      uintptr
	bitmapFillRect     uintptr
	renderPageBitmap   uintptr
	bitmapDestroy      uintptr
}

var (
	pdfiumOnce sync.Once
	pdfiumInst *pdfiumUnixAPI
	pdfiumErr  error
)

func loadPDFium() (*pdfiumUnixAPI, error) {
	pdfiumOnce.Do(func() {
		libPath := findPDFiumLibPath()
		if libPath == "" {
			pdfiumErr = errors.New("libpdfium not found")
			return
		}
		handle, err := purego.Dlopen(libPath, purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			pdfiumErr = fmt.Errorf("dlopen %s: %w", libPath, err)
			return
		}
		resolve := func(name string) (uintptr, error) {
			sym, sErr := purego.Dlsym(handle, name)
			if sErr != nil || sym == 0 {
				return 0, fmt.Errorf("dlsym %s: %w", name, sErr)
			}
			return sym, nil
		}
		api := &pdfiumUnixAPI{}
		bindings := []struct {
			name string
			dst  *uintptr
		}{
			{"FPDF_InitLibrary", &api.initLibrary},
			{"FPDF_LoadMemDocument", &api.loadMemDocument},
			{"FPDF_CloseDocument", &api.closeDocument},
			{"FPDF_GetLastError", &api.getLastError},
			{"FPDF_GetPageCount", &api.getPageCount},
			{"FPDF_GetPageSizeByIndex", &api.getPageSizeByIndex},
			{"FPDF_LoadPage", &api.loadPage},
			{"FPDF_ClosePage", &api.closePage},
			{"FPDFText_LoadPage", &api.textLoadPage},
			{"FPDFText_CountChars", &api.textCountChars},
			{"FPDFText_GetText", &api.textGetText},
			{"FPDFText_CountRects", &api.textCountRects},
			{"FPDFText_GetRect", &api.textGetRect},
			{"FPDFText_ClosePage", &api.textClosePage},
			{"FPDFPage_CountObjects", &api.pageCountObjects},
			{"FPDFPage_GetObject", &api.pageGetObject},
			{"FPDFPageObj_GetType", &api.pageObjGetType},
			{"FPDFBitmap_CreateEx", &api.bitmapCreateEx},
			{"FPDFBitmap_FillRect", &api.bitmapFillRect},
			{"FPDF_RenderPageBitmap", &api.renderPageBitmap},
			{"FPDFBitmap_Destroy", &api.bitmapDestroy},
		}
		for _, b := range bindings {
			sym, rErr := resolve(b.name)
			if rErr != nil {
				pdfiumErr = rErr
				return
			}
			*b.dst = sym
		}
		if sym, rErr := resolve("FPDFPage_GetCropBox"); rErr == nil {
			api.pageGetCropBox = sym
		}
		if sym, rErr := resolve("FPDFPage_GetMediaBox"); rErr == nil {
			api.pageGetMediaBox = sym
		}
		if sym, rErr := resolve("FPDFPage_GetRotation"); rErr == nil {
			api.pageGetRotation = sym
		}
		if sym, rErr := resolve("FPDFPageObj_GetBounds"); rErr == nil {
			api.pageObjGetBounds = sym
		}
		if sym, rErr := resolve("FPDFFormObj_CountObjects"); rErr == nil {
			api.formObjCountObjects = sym
		}
		if sym, rErr := resolve("FPDFFormObj_GetObject"); rErr == nil {
			api.formObjGetObject = sym
		}
		if sym, rErr := resolve("FPDFPage_GetAnnotCount"); rErr == nil {
			api.pageGetAnnotCount = sym
		}
		if sym, rErr := resolve("FPDFPage_GetAnnot"); rErr == nil {
			api.pageGetAnnot = sym
		}
		if sym, rErr := resolve("FPDFPage_CloseAnnot"); rErr == nil {
			api.pageCloseAnnot = sym
		}
		if sym, rErr := resolve("FPDFAnnot_GetRect"); rErr == nil {
			api.annotGetRect = sym
		}
		if sym, rErr := resolve("FPDFAnnot_GetStringValue"); rErr == nil {
			api.annotGetStringValue = sym
		}
		_, _, _ = purego.SyscallN(api.initLibrary)
		pdfiumInst = api
	})
	return pdfiumInst, pdfiumErr
}

func (api *pdfiumUnixAPI) objContainsImage(obj uintptr, depth int) bool {
	if obj == 0 || depth > 4 {
		return false
	}
	t, _, _ := purego.SyscallN(api.pageObjGetType, obj)
	switch int(int32(t)) {
	case pdfiumPageObjImage:
		return true
	case pdfiumPageObjForm:
		if api.formObjCountObjects == 0 || api.formObjGetObject == 0 {
			return false
		}
		n, _, _ := purego.SyscallN(api.formObjCountObjects, obj)
		for i := 0; i < int(int32(n)); i++ {
			sub, _, _ := purego.SyscallN(api.formObjGetObject, obj, uintptr(i))
			if api.objContainsImage(sub, depth+1) {
				return true
			}
		}
	}
	return false
}

func (api *pdfiumUnixAPI) pageContainsImage(page uintptr) bool {
	objCount, _, _ := purego.SyscallN(api.pageCountObjects, page)
	for oi := 0; oi < int(int32(objCount)); oi++ {
		obj, _, _ := purego.SyscallN(api.pageGetObject, page, uintptr(oi))
		if api.objContainsImage(obj, 0) {
			return true
		}
	}
	return false
}

func (api *pdfiumUnixAPI) pageImageRects(page uintptr, boxL, boxB, boxR, boxT float64, rotation, wPx, hPx int) (bool, []image.Rectangle, bool) {
	hasGetBounds := api.pageObjGetBounds != 0
	objCount, _, _ := purego.SyscallN(api.pageCountObjects, page)
	hasImg := false
	complete := hasGetBounds
	var rects []image.Rectangle
	for oi := 0; oi < int(int32(objCount)); oi++ {
		obj, _, _ := purego.SyscallN(api.pageGetObject, page, uintptr(oi))
		if !api.objContainsImage(obj, 0) {
			continue
		}
		hasImg = true
		if !hasGetBounds {
			complete = false
			continue
		}
		var l, b, r, t float32
		ok, _, _ := purego.SyscallN(api.pageObjGetBounds, obj,
			uintptr(unsafe.Pointer(&l)), uintptr(unsafe.Pointer(&b)),
			uintptr(unsafe.Pointer(&r)), uintptr(unsafe.Pointer(&t)))
		if ok == 0 || r <= l || t <= b {
			complete = false
			continue
		}
		pxRect := pdfUserRectToPixelRect(float64(l), float64(t), float64(r), float64(b), boxL, boxB, boxR, boxT, rotation, wPx, hPx)
		if pxRect.Empty() {
			complete = false
			continue
		}
		rects = append(rects, pxRect)
	}
	return hasImg, rects, complete
}

func (api *pdfiumUnixAPI) readAnnotString(annot uintptr, key string) string {
	if annot == 0 || api.annotGetStringValue == 0 {
		return ""
	}
	keyBytes := append([]byte(key), 0)
	need, _, _ := purego.SyscallN(api.annotGetStringValue, annot, uintptr(unsafe.Pointer(&keyBytes[0])), 0, 0)
	nBytes := int(uint32(need))
	if nBytes <= 2 || nBytes > 1<<20 {
		runtime.KeepAlive(keyBytes)
		return ""
	}
	buf := make([]uint16, (nBytes+1)/2)
	got, _, _ := purego.SyscallN(api.annotGetStringValue, annot, uintptr(unsafe.Pointer(&keyBytes[0])), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2))
	runtime.KeepAlive(keyBytes)
	runtime.KeepAlive(buf)
	gotWords := int(uint32(got)) / 2
	if gotWords <= 0 {
		return ""
	}
	if gotWords > len(buf) {
		gotWords = len(buf)
	}
	return decodeUTF16LEClean(buf[:gotWords])
}

func (api *pdfiumUnixAPI) extractPageAnnotations(page uintptr, boxL, boxB, boxR, boxT float64, rotation, wPx, hPx int, findSpans func(text string) []RedactionSpan) (allText string, maskRects []image.Rectangle, hits int) {
	if api.pageGetAnnotCount == 0 || api.pageGetAnnot == 0 || api.pageCloseAnnot == 0 {
		return "", nil, 0
	}
	rawCnt, _, _ := purego.SyscallN(api.pageGetAnnotCount, page)
	cnt := int(int32(rawCnt))
	if cnt <= 0 || cnt > 4096 {
		return "", nil, 0
	}
	var sb strings.Builder
	for ai := 0; ai < cnt; ai++ {
		annot, _, _ := purego.SyscallN(api.pageGetAnnot, page, uintptr(ai))
		if annot == 0 {
			continue
		}
		var parts []string
		for _, k := range []string{"Contents", "V", "T"} {
			if val := api.readAnnotString(annot, k); val != "" {
				parts = append(parts, val)
			}
		}
		if len(parts) > 0 {
			joined := strings.Join(parts, " ")
			if sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(joined)
			if findSpans != nil && wPx > 0 && hPx > 0 {
				if spans := findSpans(joined); len(spans) > 0 {
					hits += len(spans)
					if api.annotGetRect != 0 {
						var fr pdfiumFSRectF
						if ok, _, _ := purego.SyscallN(api.annotGetRect, annot, uintptr(unsafe.Pointer(&fr))); ok != 0 && fr.Right > fr.Left && fr.Top > fr.Bottom {
							if pxRect := pdfUserRectToPixelRect(float64(fr.Left), float64(fr.Top), float64(fr.Right), float64(fr.Bottom), boxL, boxB, boxR, boxT, rotation, wPx, hPx); !pxRect.Empty() {
								maskRects = append(maskRects, pxRect)
							}
						}
					}
				}
			}
		}
		_, _, _ = purego.SyscallN(api.pageCloseAnnot, annot)
	}
	return sb.String(), maskRects, hits
}

// InspectPDFBytesWithPDFium inspects every page of a PDF using native PDFium,
// returning exact page count, text-layer extraction, and 1-based scanned page numbers.
func InspectPDFBytesWithPDFium(data []byte) (PDFInspectionResult, bool) {
	if len(data) == 0 {
		return PDFInspectionResult{}, false
	}
	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()

	api, err := loadPDFium()
	if err != nil || api == nil {
		return PDFInspectionResult{}, false
	}

	doc, _, _ := purego.SyscallN(api.loadMemDocument, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0)
	defer runtime.KeepAlive(data)
	if doc == 0 {
		code, _, _ := purego.SyscallN(api.getLastError)
		if uint32(code) == pdfiumErrPassword {
			return PDFInspectionResult{Encrypted: true}, true
		}
		return PDFInspectionResult{}, false
	}
	defer func() { _, _, _ = purego.SyscallN(api.closeDocument, doc) }()

	rawCount, _, _ := purego.SyscallN(api.getPageCount, doc)
	pageCount := int(int32(rawCount))
	if pageCount <= 0 {
		return PDFInspectionResult{PageCount: 0}, true
	}

	res := PDFInspectionResult{
		PageCount: pageCount,
		Pages:     make([]PDFPageInspection, 0, pageCount),
	}
	for i := 0; i < pageCount; i++ {
		var wPt, hPt float64
		_, _, _ = purego.SyscallN(api.getPageSizeByIndex, doc, uintptr(i), uintptr(unsafe.Pointer(&wPt)), uintptr(unsafe.Pointer(&hPt)))

		page, _, _ := purego.SyscallN(api.loadPage, doc, uintptr(i))
		if page == 0 {
			continue
		}
		pageText := ""
		if tp, _, _ := purego.SyscallN(api.textLoadPage, page); tp != 0 {
			nChars, _, _ := purego.SyscallN(api.textCountChars, tp)
			if cnt := int(int32(nChars)); cnt > 0 && cnt < 2_000_000 {
				buf := make([]uint16, cnt+2)
				written, _, _ := purego.SyscallN(api.textGetText, tp, 0, uintptr(cnt), uintptr(unsafe.Pointer(&buf[0])))
				runtime.KeepAlive(buf)
				wLen := int(int32(written))
				if wLen > len(buf) {
					wLen = len(buf)
				}
				if wLen > 0 {
					pageText = decodeUTF16LEClean(buf[:wLen])
				}
			}
			_, _, _ = purego.SyscallN(api.textClosePage, tp)
		}
		if annotText, _, _ := api.extractPageAnnotations(page, 0, 0, wPt, hPt, 0, 0, 0, nil); annotText != "" {
			if pageText != "" {
				pageText += "\n" + annotText
			} else {
				pageText = annotText
			}
		}

		hasImg := api.pageContainsImage(page)
		_, _, _ = purego.SyscallN(api.closePage, page)

		isScanned := isLikelyScannedPDFPage(pageText, hasImg)
		info := PDFPageInspection{
			PageNum:   i + 1,
			Text:      pageText,
			HasImage:  hasImg,
			IsScanned: isScanned,
			WidthPt:   wPt,
			HeightPt:  hPt,
		}
		res.Pages = append(res.Pages, info)
		if isScanned {
			res.ScannedPages = append(res.ScannedPages, i+1)
		}
	}
	return res, true
}

// RenderPDFPagesToPNG renders the specified 1-based page numbers via native PDFium
// to crisp PNG bytes (capped at maxSide pixels on the longest edge) for VLM/OCR recognition.
func RenderPDFPagesToPNG(data []byte, pageNums []int, maxSide int) (map[int][]byte, error) {
	if len(data) == 0 || len(pageNums) == 0 {
		return nil, nil
	}
	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()

	api, err := loadPDFium()
	if err != nil || api == nil {
		return nil, errors.New("PDFium 渲染引擎不可用")
	}

	doc, _, _ := purego.SyscallN(api.loadMemDocument, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0)
	defer runtime.KeepAlive(data)
	if doc == 0 {
		return nil, errors.New("PDFium 无法打开该 PDF 文档")
	}
	defer func() { _, _, _ = purego.SyscallN(api.closeDocument, doc) }()

	rawCount, _, _ := purego.SyscallN(api.getPageCount, doc)
	pageCount := int(int32(rawCount))

	out := make(map[int][]byte, len(pageNums))
	for _, pageNum := range pageNums {
		idx := pageNum - 1
		if idx < 0 || idx >= pageCount {
			continue
		}
		var wPt, hPt float64
		_, _, _ = purego.SyscallN(api.getPageSizeByIndex, doc, uintptr(idx), uintptr(unsafe.Pointer(&wPt)), uintptr(unsafe.Pointer(&hPt)))
		wPx, hPx := computePDFRenderPixelSize(wPt, hPt, maxSide)

		page, _, _ := purego.SyscallN(api.loadPage, doc, uintptr(idx))
		if page == 0 {
			continue
		}
		buf := make([]byte, wPx*hPx*4)
		stride := wPx * 4
		bmp, _, _ := purego.SyscallN(api.bitmapCreateEx, uintptr(wPx), uintptr(hPx), pdfiumBitmapBGRA, uintptr(unsafe.Pointer(&buf[0])), uintptr(stride))
		if bmp != 0 {
			_, _, _ = purego.SyscallN(api.bitmapFillRect, bmp, 0, 0, uintptr(wPx), uintptr(hPx), 0xFFFFFFFF)
			_, _, _ = purego.SyscallN(api.renderPageBitmap, bmp, page, 0, 0, uintptr(wPx), uintptr(hPx), 0, pdfiumRenderAnnot)
			_, _, _ = purego.SyscallN(api.bitmapDestroy, bmp)
			runtime.KeepAlive(buf)
			if pngBytes, err := encodeBGRAPixelsToPNG(buf, wPx, hPx); err == nil {
				out[pageNum] = pngBytes
			}
		}
		_, _, _ = purego.SyscallN(api.closePage, page)
	}
	return out, nil
}

// RenderAndLocatePDFRedactions renders every page via native PDFium to RGBA and computes
// pixel-exact redaction rectangles for every sensitive span found in the PDF text layer.
func RenderAndLocatePDFRedactions(data []byte, maxSide int, findSpans func(text string) []RedactionSpan) ([]PDFRenderedPageForRedaction, bool, error) {
	var out []PDFRenderedPageForRedaction
	encrypted, err := RenderAndLocatePDFRedactionsEach(context.Background(), data, maxSide, findSpans, func(totalPages int, page PDFRenderedPageForRedaction) error {
		if out == nil && totalPages > 0 {
			out = make([]PDFRenderedPageForRedaction, 0, totalPages)
		}
		out = append(out, page)
		return nil
	})
	return out, encrypted, err
}

// RenderAndLocatePDFRedactionsEach streams pages one at a time via PDFium so callers
// can redact and JPEG-compress each page immediately without keeping all RGBA pages in RAM.
func RenderAndLocatePDFRedactionsEach(
	ctx context.Context,
	data []byte,
	maxSide int,
	findSpans func(text string) []RedactionSpan,
	onPage func(totalPages int, page PDFRenderedPageForRedaction) error,
) (bool, error) {
	if len(data) == 0 {
		return false, errors.New("PDF 内容为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()

	api, err := loadPDFium()
	if err != nil || api == nil {
		return false, errors.New("PDFium 渲染引擎不可用")
	}

	doc, _, _ := purego.SyscallN(api.loadMemDocument, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0)
	defer runtime.KeepAlive(data)
	if doc == 0 {
		code, _, _ := purego.SyscallN(api.getLastError)
		if uint32(code) == pdfiumErrPassword {
			return true, errors.New("加密 PDF 受密码保护")
		}
		return false, errors.New("PDFium 无法解析该 PDF 文档")
	}
	defer func() { _, _, _ = purego.SyscallN(api.closeDocument, doc) }()

	rawCount, _, _ := purego.SyscallN(api.getPageCount, doc)
	pageCount := int(int32(rawCount))
	if pageCount <= 0 {
		return false, nil
	}

	for i := 0; i < pageCount; i++ {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		var wPt, hPt float64
		_, _, _ = purego.SyscallN(api.getPageSizeByIndex, doc, uintptr(i), uintptr(unsafe.Pointer(&wPt)), uintptr(unsafe.Pointer(&hPt)))
		wPx, hPx := computePDFRenderPixelSize(wPt, hPt, maxSide)

		page, _, _ := purego.SyscallN(api.loadPage, doc, uintptr(i))
		if page == 0 {
			continue
		}

		rotation := 0
		if api.pageGetRotation != 0 {
			rotRaw, _, _ := purego.SyscallN(api.pageGetRotation, page)
			rotation = int(int32(rotRaw))
		}

		boxL, boxB, boxR, boxT := 0.0, 0.0, wPt, hPt
		if rotation%2 == 1 {
			boxR, boxT = hPt, wPt
		}
		var fl, fb, fr, ft float32
		if api.pageGetCropBox != 0 {
			if ok, _, _ := purego.SyscallN(api.pageGetCropBox, page, uintptr(unsafe.Pointer(&fl)), uintptr(unsafe.Pointer(&fb)), uintptr(unsafe.Pointer(&fr)), uintptr(unsafe.Pointer(&ft))); ok != 0 && fr > fl && ft > fb {
				boxL, boxB, boxR, boxT = float64(fl), float64(fb), float64(fr), float64(ft)
			} else if api.pageGetMediaBox != 0 {
				if ok2, _, _ := purego.SyscallN(api.pageGetMediaBox, page, uintptr(unsafe.Pointer(&fl)), uintptr(unsafe.Pointer(&fb)), uintptr(unsafe.Pointer(&fr)), uintptr(unsafe.Pointer(&ft))); ok2 != 0 && fr > fl && ft > fb {
					boxL, boxB, boxR, boxT = float64(fl), float64(fb), float64(fr), float64(ft)
				}
			}
		}

		var maskRects []image.Rectangle
		textHits := 0
		hasText := false
		if tp, _, _ := purego.SyscallN(api.textLoadPage, page); tp != 0 {
			nChars, _, _ := purego.SyscallN(api.textCountChars, tp)
			if cnt := int(int32(nChars)); cnt > 0 && cnt < 2_000_000 {
				buf := make([]uint16, cnt+2)
				written, _, _ := purego.SyscallN(api.textGetText, tp, 0, uintptr(cnt), uintptr(unsafe.Pointer(&buf[0])))
				runtime.KeepAlive(buf)
				wLen := int(int32(written))
				if wLen > len(buf) {
					wLen = len(buf)
				}
				if wLen > 1 {
					rawText := string(utf16.Decode(buf[:wLen-1]))
					if strings.TrimSpace(rawText) != "" {
						hasText = true
						if findSpans != nil {
							spans := findSpans(rawText)
							textHits = len(spans)
							for _, sp := range spans {
								uStart := pdfTextByteOffsetToUTF16Index(rawText, sp.OrigStart)
								uEnd := pdfTextByteOffsetToUTF16Index(rawText, sp.OrigEnd)
								if uEnd <= uStart {
									continue
								}
								rcRaw, _, _ := purego.SyscallN(api.textCountRects, tp, uintptr(uStart), uintptr(uEnd-uStart))
								rc := int(int32(rcRaw))
								for ri := 0; ri < rc; ri++ {
									var l, t, r, b float64
									ok, _, _ := purego.SyscallN(api.textGetRect, tp, uintptr(ri),
										uintptr(unsafe.Pointer(&l)), uintptr(unsafe.Pointer(&t)),
										uintptr(unsafe.Pointer(&r)), uintptr(unsafe.Pointer(&b)))
									if ok != 0 {
										if pxRect := pdfUserRectToPixelRect(l, t, r, b, boxL, boxB, boxR, boxT, rotation, wPx, hPx); !pxRect.Empty() {
											maskRects = append(maskRects, pxRect)
										}
									}
								}
							}
						}
					}
				}
			}
			_, _, _ = purego.SyscallN(api.textClosePage, tp)
		}

		if annotText, annotRects, annotHits := api.extractPageAnnotations(page, boxL, boxB, boxR, boxT, rotation, wPx, hPx, findSpans); annotText != "" {
			if len(annotRects) > 0 {
				maskRects = append(maskRects, annotRects...)
				textHits += annotHits
			}
		}

		hasImg, imgRects, imgBoundsOK := api.pageImageRects(page, boxL, boxB, boxR, boxT, rotation, wPx, hPx)

		buf := make([]byte, wPx*hPx*4)
		stride := wPx * 4
		var renderedImg *image.RGBA
		bmp, _, _ := purego.SyscallN(api.bitmapCreateEx, uintptr(wPx), uintptr(hPx), pdfiumBitmapBGRA, uintptr(unsafe.Pointer(&buf[0])), uintptr(stride))
		if bmp != 0 {
			_, _, _ = purego.SyscallN(api.bitmapFillRect, bmp, 0, 0, uintptr(wPx), uintptr(hPx), 0xFFFFFFFF)
			_, _, _ = purego.SyscallN(api.renderPageBitmap, bmp, page, 0, 0, uintptr(wPx), uintptr(hPx), 0, pdfiumRenderAnnot)
			_, _, _ = purego.SyscallN(api.bitmapDestroy, bmp)
			runtime.KeepAlive(buf)
			for p := 0; p+3 < len(buf); p += 4 {
				buf[p], buf[p+2] = buf[p+2], buf[p]
				buf[p+3] = 255
			}
			renderedImg = &image.RGBA{Pix: buf, Stride: stride, Rect: image.Rect(0, 0, wPx, hPx)}
		}
		_, _, _ = purego.SyscallN(api.closePage, page)

		if onPage != nil {
			if err := onPage(pageCount, PDFRenderedPageForRedaction{
				PageNum:             i + 1,
				WidthPt:             wPt,
				HeightPt:            hPt,
				Image:               renderedImg,
				TextMaskRects:       maskRects,
				TextHitCount:        textHits,
				HasImage:            hasImg,
				HasText:             hasText,
				ImageRects:          imgRects,
				ImageBoundsComplete: imgBoundsOK,
			}); err != nil {
				return false, err
			}
		}
	}
	return false, nil
}
