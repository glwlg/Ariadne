package captureoverlay

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"fancun/internal/ocr"
)

func makeSolidTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestUnifiedRedactImageBytesWithOCRFailClosedAndMatcher(t *testing.T) {
	srcPNG := makeSolidTestPNG(t, 120, 40, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	matcher := func(text string) []SensitiveSpan {
		idx := strings.Index(text, "星河集团")
		if idx < 0 {
			return nil
		}
		return []SensitiveSpan{{Start: idx, End: idx + len("星河集团")}}
	}

	// 1. Valid OCR with region geometry redacts the matched region cleanly.
	okOCR := &fakeOCRProvider{
		result: ocr.Result{
			OK: true,
			Lines: []ocr.Line{
				{Text: "客户：星河集团 架构图", Rect: ocr.Rect{X: 10, Y: 10, Width: 90, Height: 16}},
			},
		},
	}
	outPNG, hits, err := RedactImageBytesWithOCR(srcPNG, okOCR, matcher)
	if err != nil || hits != 1 || len(outPNG) == 0 {
		t.Fatalf("expected 1 redacted image region, got hits=%d err=%v", hits, err)
	}

	// 2. Missing geometry triggers Fail-Closed error (never leaks original image).
	noGeoOCR := &fakeOCRProvider{
		result: ocr.Result{
			OK:   true,
			Text: "客户：星河集团",
		},
	}
	if _, _, err := RedactImageBytesWithOCR(srcPNG, noGeoOCR, matcher); err == nil {
		t.Fatal("expected Fail-Closed block when OCR omits region geometry")
	}

	// 3. OCR error triggers Fail-Closed error.
	failOCR := &fakeOCRProvider{result: ocr.Result{OK: false, Error: "intranet OCR unreachable"}}
	if _, _, err := RedactImageBytesWithOCR(srcPNG, failOCR, matcher); err == nil {
		t.Fatal("expected Fail-Closed block when OCR service fails")
	}

	// 4. Cross-line wrapped sensitive term via unified matcher must redact both lines.
	wrappedOCR := &fakeOCRProvider{
		result: ocr.Result{
			OK: true,
			Lines: []ocr.Line{
				{Text: "客户：星河", Rect: ocr.Rect{X: 10, Y: 4, Width: 90, Height: 14}},
				{Text: "集团架构图", Rect: ocr.Rect{X: 10, Y: 20, Width: 90, Height: 14}},
			},
		},
	}
	outWrapped, hitsWrapped, err := RedactImageBytesWithOCR(srcPNG, wrappedOCR, matcher)
	if err != nil || hitsWrapped != 2 || len(outWrapped) == 0 {
		t.Fatalf("expected 2 redacted regions across wrapped lines, got hits=%d err=%v", hitsWrapped, err)
	}
}
