//go:build windows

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

	"golang.org/x/sys/windows"
)

type pdfiumWinAPI struct {
	dll                 *windows.LazyDLL
	initLibrary         *windows.LazyProc
	loadMemDocument     *windows.LazyProc
	closeDocument       *windows.LazyProc
	getLastError        *windows.LazyProc
	getPageCount        *windows.LazyProc
	getPageSizeByIndex  *windows.LazyProc
	loadPage            *windows.LazyProc
	closePage           *windows.LazyProc
	textLoadPage        *windows.LazyProc
	textCountChars      *windows.LazyProc
	textGetText         *windows.LazyProc
	textCountRects      *windows.LazyProc
	textGetRect         *windows.LazyProc
	textClosePage       *windows.LazyProc
	pageGetCropBox      *windows.LazyProc
	pageGetMediaBox     *windows.LazyProc
	pageGetRotation     *windows.LazyProc
	pageCountObjects    *windows.LazyProc
	pageGetObject       *windows.LazyProc
	pageObjGetType      *windows.LazyProc
	pageObjGetBounds    *windows.LazyProc
	formObjCountObjects *windows.LazyProc
	formObjGetObject    *windows.LazyProc
	pageGetAnnotCount   *windows.LazyProc
	pageGetAnnot        *windows.LazyProc
	pageCloseAnnot      *windows.LazyProc
	annotGetRect        *windows.LazyProc
	annotGetStringValue *windows.LazyProc
	bitmapCreateEx      *windows.LazyProc
	bitmapFillRect      *windows.LazyProc
	renderPageBitmap    *windows.LazyProc
	bitmapDestroy       *windows.LazyProc
}

var (
	pdfiumOnce sync.Once
	pdfiumInst *pdfiumWinAPI
	pdfiumErr  error
)

func loadPDFium() (*pdfiumWinAPI, error) {
	pdfiumOnce.Do(func() {
		libPath := findPDFiumLibPath()
		if libPath == "" {
			pdfiumErr = errors.New("pdfium.dll not found")
			return
		}
		dll := windows.NewLazyDLL(libPath)
		if err := dll.Load(); err != nil {
			pdfiumErr = fmt.Errorf("load %s: %w", libPath, err)
			return
		}
		api := &pdfiumWinAPI{
			dll:                dll,
			initLibrary:        dll.NewProc("FPDF_InitLibrary"),
			loadMemDocument:    dll.NewProc("FPDF_LoadMemDocument"),
			closeDocument:      dll.NewProc("FPDF_CloseDocument"),
			getLastError:       dll.NewProc("FPDF_GetLastError"),
			getPageCount:       dll.NewProc("FPDF_GetPageCount"),
			getPageSizeByIndex: dll.NewProc("FPDF_GetPageSizeByIndex"),
			loadPage:           dll.NewProc("FPDF_LoadPage"),
			closePage:          dll.NewProc("FPDF_ClosePage"),
			textLoadPage:       dll.NewProc("FPDFText_LoadPage"),
			textCountChars:     dll.NewProc("FPDFText_CountChars"),
			textGetText:        dll.NewProc("FPDFText_GetText"),
			textCountRects:     dll.NewProc("FPDFText_CountRects"),
			textGetRect:        dll.NewProc("FPDFText_GetRect"),
			textClosePage:      dll.NewProc("FPDFText_ClosePage"),
			pageGetCropBox:      dll.NewProc("FPDFPage_GetCropBox"),
			pageGetMediaBox:     dll.NewProc("FPDFPage_GetMediaBox"),
			pageGetRotation:     dll.NewProc("FPDFPage_GetRotation"),
			pageCountObjects:    dll.NewProc("FPDFPage_CountObjects"),
			pageGetObject:       dll.NewProc("FPDFPage_GetObject"),
			pageObjGetType:      dll.NewProc("FPDFPageObj_GetType"),
			pageObjGetBounds:    dll.NewProc("FPDFPageObj_GetBounds"),
			formObjCountObjects: dll.NewProc("FPDFFormObj_CountObjects"),
			formObjGetObject:    dll.NewProc("FPDFFormObj_GetObject"),
			pageGetAnnotCount:   dll.NewProc("FPDFPage_GetAnnotCount"),
			pageGetAnnot:        dll.NewProc("FPDFPage_GetAnnot"),
			pageCloseAnnot:      dll.NewProc("FPDFPage_CloseAnnot"),
			annotGetRect:        dll.NewProc("FPDFAnnot_GetRect"),
			annotGetStringValue: dll.NewProc("FPDFAnnot_GetStringValue"),
			bitmapCreateEx:      dll.NewProc("FPDFBitmap_CreateEx"),
			bitmapFillRect:     dll.NewProc("FPDFBitmap_FillRect"),
			renderPageBitmap:   dll.NewProc("FPDF_RenderPageBitmap"),
			bitmapDestroy:      dll.NewProc("FPDFBitmap_Destroy"),
		}
		for _, p := range []*windows.LazyProc{
			api.initLibrary, api.loadMemDocument, api.closeDocument, api.getLastError,
			api.getPageCount, api.getPageSizeByIndex, api.loadPage, api.closePage,
			api.textLoadPage, api.textCountChars, api.textGetText, api.textCountRects, api.textGetRect, api.textClosePage,
			api.pageCountObjects, api.pageGetObject, api.pageObjGetType,
			api.bitmapCreateEx, api.bitmapFillRect, api.renderPageBitmap, api.bitmapDestroy,
		} {
			if err := p.Find(); err != nil {
				pdfiumErr = fmt.Errorf("resolve PDFium symbol %s: %w", p.Name, err)
				return
			}
		}
		api.initLibrary.Call()
		pdfiumInst = api
	})
	return pdfiumInst, pdfiumErr
}

func (api *pdfiumWinAPI) objContainsImage(obj uintptr, depth int) bool {
	if obj == 0 || depth > 4 {
		return false
	}
	t, _, _ := api.pageObjGetType.Call(obj)
	switch int(int32(t)) {
	case pdfiumPageObjImage:
		return true
	case pdfiumPageObjForm:
		if api.formObjCountObjects.Find() != nil || api.formObjGetObject.Find() != nil {
			return false
		}
		n, _, _ := api.formObjCountObjects.Call(obj)
		for i := 0; i < int(int32(n)); i++ {
			sub, _, _ := api.formObjGetObject.Call(obj, uintptr(i))
			if api.objContainsImage(sub, depth+1) {
				return true
			}
		}
	}
	return false
}

func (api *pdfiumWinAPI) pageContainsImage(page uintptr) bool {
	objCount, _, _ := api.pageCountObjects.Call(page)
	for oi := 0; oi < int(int32(objCount)); oi++ {
		obj, _, _ := api.pageGetObject.Call(page, uintptr(oi))
		if api.objContainsImage(obj, 0) {
			return true
		}
	}
	return false
}

func (api *pdfiumWinAPI) pageImageRects(page uintptr, boxL, boxB, boxR, boxT float64, rotation, wPx, hPx int) (bool, []image.Rectangle, bool) {
	hasGetBounds := api.pageObjGetBounds.Find() == nil
	objCount, _, _ := api.pageCountObjects.Call(page)
	hasImg := false
	complete := hasGetBounds
	var rects []image.Rectangle
	for oi := 0; oi < int(int32(objCount)); oi++ {
		obj, _, _ := api.pageGetObject.Call(page, uintptr(oi))
		if !api.objContainsImage(obj, 0) {
			continue
		}
		hasImg = true
		if !hasGetBounds {
			complete = false
			continue
		}
		var l, b, r, t float32
		ok, _, _ := api.pageObjGetBounds.Call(obj,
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

func (api *pdfiumWinAPI) readAnnotString(annot uintptr, key string) string {
	if annot == 0 || api.annotGetStringValue.Find() != nil {
		return ""
	}
	keyBytes := append([]byte(key), 0)
	need, _, _ := api.annotGetStringValue.Call(annot, uintptr(unsafe.Pointer(&keyBytes[0])), 0, 0)
	nBytes := int(uint32(need))
	if nBytes <= 2 || nBytes > 1<<20 {
		runtime.KeepAlive(keyBytes)
		return ""
	}
	buf := make([]uint16, (nBytes+1)/2)
	got, _, _ := api.annotGetStringValue.Call(annot, uintptr(unsafe.Pointer(&keyBytes[0])), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2))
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

func (api *pdfiumWinAPI) extractPageAnnotations(page uintptr, boxL, boxB, boxR, boxT float64, rotation, wPx, hPx int, findSpans func(text string) []RedactionSpan) (allText string, maskRects []image.Rectangle, hits int) {
	if api.pageGetAnnotCount.Find() != nil || api.pageGetAnnot.Find() != nil || api.pageCloseAnnot.Find() != nil {
		return "", nil, 0
	}
	rawCnt, _, _ := api.pageGetAnnotCount.Call(page)
	cnt := int(int32(rawCnt))
	if cnt <= 0 || cnt > 4096 {
		return "", nil, 0
	}
	hasRect := api.annotGetRect.Find() == nil
	var sb strings.Builder
	for ai := 0; ai < cnt; ai++ {
		annot, _, _ := api.pageGetAnnot.Call(page, uintptr(ai))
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
					if hasRect {
						var fr pdfiumFSRectF
						if ok, _, _ := api.annotGetRect.Call(annot, uintptr(unsafe.Pointer(&fr))); ok != 0 && fr.Right > fr.Left && fr.Top > fr.Bottom {
							if pxRect := pdfUserRectToPixelRect(float64(fr.Left), float64(fr.Top), float64(fr.Right), float64(fr.Bottom), boxL, boxB, boxR, boxT, rotation, wPx, hPx); !pxRect.Empty() {
								maskRects = append(maskRects, pxRect)
							}
						}
					}
				}
			}
		}
		api.pageCloseAnnot.Call(annot)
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

	doc, _, _ := api.loadMemDocument.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0)
	defer runtime.KeepAlive(data)
	if doc == 0 {
		code, _, _ := api.getLastError.Call()
		if uint32(code) == pdfiumErrPassword {
			return PDFInspectionResult{Encrypted: true}, true
		}
		return PDFInspectionResult{}, false
	}
	defer api.closeDocument.Call(doc)

	rawCount, _, _ := api.getPageCount.Call(doc)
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
		api.getPageSizeByIndex.Call(doc, uintptr(i), uintptr(unsafe.Pointer(&wPt)), uintptr(unsafe.Pointer(&hPt)))

		page, _, _ := api.loadPage.Call(doc, uintptr(i))
		if page == 0 {
			continue
		}
		pageText := ""
		if tp, _, _ := api.textLoadPage.Call(page); tp != 0 {
			nChars, _, _ := api.textCountChars.Call(tp)
			if cnt := int(int32(nChars)); cnt > 0 && cnt < 2_000_000 {
				buf := make([]uint16, cnt+2)
				written, _, _ := api.textGetText.Call(tp, 0, uintptr(cnt), uintptr(unsafe.Pointer(&buf[0])))
				runtime.KeepAlive(buf)
				wLen := int(int32(written))
				if wLen > len(buf) {
					wLen = len(buf)
				}
				if wLen > 0 {
					pageText = decodeUTF16LEClean(buf[:wLen])
				}
			}
			api.textClosePage.Call(tp)
		}
		if annotText, _, _ := api.extractPageAnnotations(page, 0, 0, wPt, hPt, 0, 0, 0, nil); annotText != "" {
			if pageText != "" {
				pageText += "\n" + annotText
			} else {
				pageText = annotText
			}
		}

		hasImg := api.pageContainsImage(page)
		api.closePage.Call(page)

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

	doc, _, _ := api.loadMemDocument.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0)
	defer runtime.KeepAlive(data)
	if doc == 0 {
		return nil, errors.New("PDFium 无法打开该 PDF 文档")
	}
	defer api.closeDocument.Call(doc)

	rawCount, _, _ := api.getPageCount.Call(doc)
	pageCount := int(int32(rawCount))

	out := make(map[int][]byte, len(pageNums))
	for _, pageNum := range pageNums {
		idx := pageNum - 1
		if idx < 0 || idx >= pageCount {
			continue
		}
		var wPt, hPt float64
		api.getPageSizeByIndex.Call(doc, uintptr(idx), uintptr(unsafe.Pointer(&wPt)), uintptr(unsafe.Pointer(&hPt)))
		wPx, hPx := computePDFRenderPixelSize(wPt, hPt, maxSide)

		page, _, _ := api.loadPage.Call(doc, uintptr(idx))
		if page == 0 {
			continue
		}
		buf := make([]byte, wPx*hPx*4)
		stride := wPx * 4
		bmp, _, _ := api.bitmapCreateEx.Call(uintptr(wPx), uintptr(hPx), pdfiumBitmapBGRA, uintptr(unsafe.Pointer(&buf[0])), uintptr(stride))
		if bmp != 0 {
			api.bitmapFillRect.Call(bmp, 0, 0, uintptr(wPx), uintptr(hPx), 0xFFFFFFFF)
			api.renderPageBitmap.Call(bmp, page, 0, 0, uintptr(wPx), uintptr(hPx), 0, pdfiumRenderAnnot)
			api.bitmapDestroy.Call(bmp)
			runtime.KeepAlive(buf)
			if pngBytes, err := encodeBGRAPixelsToPNG(buf, wPx, hPx); err == nil {
				out[pageNum] = pngBytes
			}
		}
		api.closePage.Call(page)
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

	doc, _, _ := api.loadMemDocument.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0)
	defer runtime.KeepAlive(data)
	if doc == 0 {
		code, _, _ := api.getLastError.Call()
		if uint32(code) == pdfiumErrPassword {
			return true, errors.New("加密 PDF 受密码保护")
		}
		return false, errors.New("PDFium 无法解析该 PDF 文档")
	}
	defer api.closeDocument.Call(doc)

	rawCount, _, _ := api.getPageCount.Call(doc)
	pageCount := int(int32(rawCount))
	if pageCount <= 0 {
		return false, nil
	}

	hasCropBox := api.pageGetCropBox.Find() == nil
	hasMediaBox := api.pageGetMediaBox.Find() == nil
	hasRotation := api.pageGetRotation.Find() == nil

	for i := 0; i < pageCount; i++ {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		var wPt, hPt float64
		api.getPageSizeByIndex.Call(doc, uintptr(i), uintptr(unsafe.Pointer(&wPt)), uintptr(unsafe.Pointer(&hPt)))
		wPx, hPx := computePDFRenderPixelSize(wPt, hPt, maxSide)

		page, _, _ := api.loadPage.Call(doc, uintptr(i))
		if page == 0 {
			continue
		}

		rotation := 0
		if hasRotation {
			rotRaw, _, _ := api.pageGetRotation.Call(page)
			rotation = int(int32(rotRaw))
		}

		boxL, boxB, boxR, boxT := 0.0, 0.0, wPt, hPt
		if rotation%2 == 1 {
			boxR, boxT = hPt, wPt
		}
		var fl, fb, fr, ft float32
		if hasCropBox {
			if ok, _, _ := api.pageGetCropBox.Call(page, uintptr(unsafe.Pointer(&fl)), uintptr(unsafe.Pointer(&fb)), uintptr(unsafe.Pointer(&fr)), uintptr(unsafe.Pointer(&ft))); ok != 0 && fr > fl && ft > fb {
				boxL, boxB, boxR, boxT = float64(fl), float64(fb), float64(fr), float64(ft)
			} else if hasMediaBox {
				if ok2, _, _ := api.pageGetMediaBox.Call(page, uintptr(unsafe.Pointer(&fl)), uintptr(unsafe.Pointer(&fb)), uintptr(unsafe.Pointer(&fr)), uintptr(unsafe.Pointer(&ft))); ok2 != 0 && fr > fl && ft > fb {
					boxL, boxB, boxR, boxT = float64(fl), float64(fb), float64(fr), float64(ft)
				}
			}
		}

		var maskRects []image.Rectangle
		textHits := 0
		hasText := false
		if tp, _, _ := api.textLoadPage.Call(page); tp != 0 {
			nChars, _, _ := api.textCountChars.Call(tp)
			if cnt := int(int32(nChars)); cnt > 0 && cnt < 2_000_000 {
				buf := make([]uint16, cnt+2)
				written, _, _ := api.textGetText.Call(tp, 0, uintptr(cnt), uintptr(unsafe.Pointer(&buf[0])))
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
								rcRaw, _, _ := api.textCountRects.Call(tp, uintptr(uStart), uintptr(uEnd-uStart))
								rc := int(int32(rcRaw))
								for ri := 0; ri < rc; ri++ {
									var l, t, r, b float64
									ok, _, _ := api.textGetRect.Call(tp, uintptr(ri),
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
			api.textClosePage.Call(tp)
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
		bmp, _, _ := api.bitmapCreateEx.Call(uintptr(wPx), uintptr(hPx), pdfiumBitmapBGRA, uintptr(unsafe.Pointer(&buf[0])), uintptr(stride))
		if bmp != 0 {
			api.bitmapFillRect.Call(bmp, 0, 0, uintptr(wPx), uintptr(hPx), 0xFFFFFFFF)
			api.renderPageBitmap.Call(bmp, page, 0, 0, uintptr(wPx), uintptr(hPx), 0, pdfiumRenderAnnot)
			api.bitmapDestroy.Call(bmp)
			runtime.KeepAlive(buf)
			for p := 0; p+3 < len(buf); p += 4 {
				buf[p], buf[p+2] = buf[p+2], buf[p]
				buf[p+3] = 255
			}
			renderedImg = &image.RGBA{Pix: buf, Stride: stride, Rect: image.Rect(0, 0, wPx, hPx)}
		}
		api.closePage.Call(page)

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
