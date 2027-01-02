package captureoverlay

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fancun/internal/capturehistory"
	"fancun/internal/nativecapture"
	"fancun/internal/ocr"
	"fancun/internal/pinnedimage"

	"github.com/egoist/mygo"
	goqrcode "github.com/skip2/go-qrcode"
)

type failingPinService struct{}

type fakeOCRProvider struct {
	mu          sync.Mutex
	result      ocr.Result
	paths       []string
	delay       time.Duration
	regionCalls int
}

func (f *fakeOCRProvider) RecognizeImageRegions(path string) ocr.Result {
	f.mu.Lock()
	f.regionCalls++
	f.mu.Unlock()
	return f.RecognizeImagePath(path)
}

func (f *fakeOCRProvider) RecognizeImagePath(path string) ocr.Result {
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = append(f.paths, path)
	return f.result
}

func (f *fakeOCRProvider) pathCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.paths)
}

func (f failingPinService) OpenCapture(id string) pinnedimage.OpenResult {
	return pinnedimage.OpenResult{OK: false, Message: "pin failed", PinID: id}
}

type positionedPinRecorder struct {
	id    string
	x     int
	y     int
	calls int
}

type blockingCaptureSink struct {
	called  chan struct{}
	release chan struct{}
}

type panicCaptureSink struct{}

func (b *blockingCaptureSink) AddPNG(data []byte, width int, height int, source string, savedPath string, actions []string) capturehistory.Status {
	close(b.called)
	<-b.release
	return capturehistory.Status{
		Entries: []capturehistory.Entry{{
			ID:        "cap-async",
			ImagePath: "async.png",
			Width:     width,
			Height:    height,
		}},
	}
}

func (panicCaptureSink) AddPNG(data []byte, width int, height int, source string, savedPath string, actions []string) capturehistory.Status {
	panic("OCR text action must not write screenshot history")
}

func (p *positionedPinRecorder) OpenCapture(id string) pinnedimage.OpenResult {
	p.calls++
	p.id = id
	return pinnedimage.OpenResult{OK: true, Message: "pinned", PinID: id}
}

func (p *positionedPinRecorder) OpenCaptureAt(id string, x int, y int) pinnedimage.OpenResult {
	p.calls++
	p.id = id
	p.x = x
	p.y = y
	return pinnedimage.OpenResult{OK: true, Message: "pinned", PinID: id}
}

func TestOpenGuardRejectsConcurrentOpen(t *testing.T) {
	service := NewService(nil, nil)

	if !service.tryBeginOpen() {
		t.Fatal("first open should acquire the guard")
	}
	if service.tryBeginOpen() {
		t.Fatal("concurrent open should not acquire the guard")
	}
	service.finishOpen()
	if !service.tryBeginOpen() {
		t.Fatal("guard should be reusable after finishing open")
	}
	service.finishOpen()
}

func TestOpenNativeUsesOpenGuard(t *testing.T) {
	service := NewServiceWithNative(nil, nil, nativecapture.NewManager(nativecapture.Options{
		ExePath: filepath.Join(t.TempDir(), "missing-native-host.exe"),
	}))

	if !service.tryBeginOpen() {
		t.Fatal("test should acquire the open guard")
	}
	defer service.finishOpen()

	result := service.Open()
	if !result.OK || result.Message != "截图覆盖层正在打开" {
		t.Fatalf("native open should reuse open guard before starting host, got %#v", result)
	}
}

func TestCaptureNativeSelectionRedactsBeforeSaveAs(t *testing.T) {
	dir := t.TempDir()
	captures := capturehistory.NewServiceWithPaths(filepath.Join(dir, "capture_history.json"), filepath.Join(dir, "capture_images"))
	ocrProvider := &fakeOCRProvider{
		result: ocr.Result{
			OK: true,
			Lines: []ocr.Line{
				{Text: "联系电话 13800138000", Rect: ocr.Rect{X: 2, Y: 2, Width: 5, Height: 4}},
			},
		},
	}
	service := NewService(captures, nil, ocrProvider)
	savePath := filepath.Join(dir, "exports", "native-redacted.png")

	result := service.captureNativeSelection(nativecapture.Response{
		OK:        true,
		Action:    "save_as",
		PNGBase64: base64.StdEncoding.EncodeToString(testOverlayPNG(t, 12, 8)),
		Width:     12,
		Height:    8,
		SavedPath: savePath,
	}, ScreenshotPolicy{AutoRedact: true, RedactPhones: true})

	if !result.OK || result.CaptureID == "" || !strings.Contains(result.Message, "已打码") {
		t.Fatalf("expected redacted native save_as capture, got %#v", result)
	}
	for _, path := range []string{result.ImagePath, result.SavedPath} {
		img := readPNG(t, path)
		if !sameRGBA(img.At(3, 3), color.RGBA{R: 24, G: 26, B: 30, A: 255}) {
			t.Fatalf("expected redacted pixel in %s, got %#v", path, img.At(3, 3))
		}
	}
	entry := captures.Entry(result.CaptureID)
	if !containsString(entry.Actions, "redacted") || !containsString(entry.Actions, "save_as") || !containsString(entry.Actions, "save") {
		t.Fatalf("expected redacted save_as metadata, got %#v", entry.Actions)
	}
}

func TestCaptureNativeSelectionRedactCopyRedactsBeforeClipboard(t *testing.T) {
	dir := t.TempDir()
	captures := capturehistory.NewServiceWithPaths(filepath.Join(dir, "capture_history.json"), filepath.Join(dir, "capture_images"))
	ocrProvider := &fakeOCRProvider{
		result: ocr.Result{
			OK: true,
			Lines: []ocr.Line{
				{Text: "TOKEN=abcdef", Rect: ocr.Rect{X: 4, Y: 1, Width: 4, Height: 3}},
			},
		},
	}
	service := NewService(captures, nil, ocrProvider)
	copiedPNG := stubPNGClipboardWriter(t)

	result := service.captureNativeSelection(nativecapture.Response{
		OK:        true,
		Action:    "redact_copy",
		PNGBase64: base64.StdEncoding.EncodeToString(testOverlayPNG(t, 12, 8)),
		Width:     12,
		Height:    8,
	}, ScreenshotPolicy{RedactKeywords: []string{"token"}})

	if !result.OK || result.CaptureID == "" || len(*copiedPNG) == 0 {
		t.Fatalf("expected redacted native copy, got result=%#v copied_png=%d", result, len(*copiedPNG))
	}
	img := readPNG(t, result.ImagePath)
	if !sameRGBA(img.At(5, 2), color.RGBA{R: 24, G: 26, B: 30, A: 255}) {
		t.Fatalf("expected copied image to be redacted, got %#v", img.At(5, 2))
	}
}

func TestNativeRedactCopyActionWritesClipboardBeforeReturning(t *testing.T) {
	dir := t.TempDir()
	ocrProvider := &fakeOCRProvider{
		result: ocr.Result{
			OK: true,
			Lines: []ocr.Line{
				{Text: "TOKEN=abcdef", Rect: ocr.Rect{X: 4, Y: 1, Width: 4, Height: 3}},
			},
		},
	}
	service := NewService(nil, nil, ocrProvider)
	service.ApplyScreenshotPolicy(ScreenshotPolicy{RedactKeywords: []string{"token"}})
	copiedPNG := stubPNGClipboardWriter(t)
	imagePath := filepath.Join(dir, "selection.png")
	if err := os.WriteFile(imagePath, testOverlayPNG(t, 12, 8), 0o644); err != nil {
		t.Fatal(err)
	}

	response := service.handleNativePinAction(nativecapture.PinActionRequest{
		Action:    "redact_copy",
		ImagePath: imagePath,
	})

	if !response.OK || !response.ClipboardWritten || response.PNGBase64 == "" {
		t.Fatalf("expected successful native redact copy response, got %#v", response)
	}
	if response.Width != 12 || response.Height != 8 {
		t.Fatalf("expected redacted image dimensions, got %dx%d", response.Width, response.Height)
	}
	if len(*copiedPNG) == 0 {
		t.Fatal("expected callback to write the clipboard before returning")
	}
	if ocrProvider.regionCalls != 1 {
		t.Fatalf("redaction must request OCR coordinates, got %d region calls", ocrProvider.regionCalls)
	}
	img := decodePNGBytes(t, *copiedPNG)
	if !sameRGBA(img.At(5, 2), color.RGBA{R: 24, G: 26, B: 30, A: 255}) {
		t.Fatalf("expected clipboard image to be redacted, got %#v", img.At(5, 2))
	}
}

func TestNativeRedactCopyDoesNotCopyWhenOCRFails(t *testing.T) {
	service := NewService(nil, nil, &fakeOCRProvider{result: ocr.Result{Error: "本地识别不可用"}})
	service.ApplyScreenshotPolicy(ScreenshotPolicy{RedactPhones: true})
	copiedPNG := stubPNGClipboardWriter(t)
	imagePath := filepath.Join(t.TempDir(), "selection.png")
	if err := os.WriteFile(imagePath, testOverlayPNG(t, 12, 8), 0o644); err != nil {
		t.Fatal(err)
	}
	response := service.handleNativePinAction(nativecapture.PinActionRequest{Action: "redact_copy", ImagePath: imagePath})
	if response.OK || response.ClipboardWritten || !strings.Contains(response.Message, "本地识别不可用") || len(*copiedPNG) != 0 {
		t.Fatalf("failed redaction must report the error without copying: %#v, copied=%d", response, len(*copiedPNG))
	}
}

func TestCaptureNativeSelectionTrustsNativeClipboardAndPersistsHistoryAsync(t *testing.T) {
	captures := &blockingCaptureSink{called: make(chan struct{}), release: make(chan struct{})}
	service := NewService(captures, nil)
	previousWriter := writeImageToClipboard
	copiedPNG := stubPNGClipboardWriter(t)
	imageWriterCalled := false
	writeImageToClipboard = func(path string) error {
		imageWriterCalled = true
		return nil
	}
	t.Cleanup(func() {
		writeImageToClipboard = previousWriter
	})

	result := service.captureNativeSelection(nativecapture.Response{
		OK:               true,
		Action:           "copy",
		PNGBase64:        base64.StdEncoding.EncodeToString(testOverlayPNG(t, 12, 8)),
		Width:            12,
		Height:           8,
		ClipboardWritten: true,
	}, ScreenshotPolicy{})

	if !result.OK || result.CaptureID != "" || !strings.Contains(result.Message, "已复制截图") {
		t.Fatalf("expected native clipboard copy result, got %#v", result)
	}
	if len(*copiedPNG) != 0 {
		t.Fatal("Go clipboard writer must not run after native host reports clipboardWritten")
	}
	if imageWriterCalled {
		t.Fatal("path-based clipboard writer must not run after native host reports clipboardWritten")
	}
	select {
	case <-captures.called:
	case <-time.After(time.Second):
		t.Fatal("expected native copy history to be persisted asynchronously")
	}
	close(captures.release)
}

func TestCaptureNativeSelectionTrustsNativeRedactCopyClipboard(t *testing.T) {
	captures := &blockingCaptureSink{called: make(chan struct{}), release: make(chan struct{})}
	service := NewService(captures, nil)
	previousWriter := writeImageToClipboard
	copiedPNG := stubPNGClipboardWriter(t)
	imageWriterCalled := false
	writeImageToClipboard = func(path string) error {
		imageWriterCalled = true
		return nil
	}
	t.Cleanup(func() {
		writeImageToClipboard = previousWriter
	})

	result := service.captureNativeSelection(nativecapture.Response{
		OK:               true,
		Action:           "redact_copy",
		Message:          "已打码复制",
		PNGBase64:        base64.StdEncoding.EncodeToString(testOverlayPNG(t, 12, 8)),
		Width:            12,
		Height:           8,
		ClipboardWritten: true,
	}, ScreenshotPolicy{RedactKeywords: []string{"token"}})

	if !result.OK || result.CaptureID != "" || !strings.Contains(result.Message, "已打码复制") {
		t.Fatalf("expected native redact copy clipboard result, got %#v", result)
	}
	if len(*copiedPNG) != 0 {
		t.Fatal("Go clipboard writer must not run after native redact copy reports clipboardWritten")
	}
	if imageWriterCalled {
		t.Fatal("path-based clipboard writer must not run after native redact copy reports clipboardWritten")
	}
	select {
	case <-captures.called:
	case <-time.After(time.Second):
		t.Fatal("expected native redact copy history to be persisted asynchronously")
	}
	close(captures.release)
}

func TestNativeCaptureRequestUsesNativeClipboardForPlainCopy(t *testing.T) {
	request := nativeCaptureRequest(ScreenshotPolicy{})
	if !request.DirectClipboardCopy {
		t.Fatal("plain native capture should write the clipboard in the native host")
	}
}

func TestNativeCaptureRequestDisablesDirectCopyWhenAutoRedactIsEnabled(t *testing.T) {
	request := nativeCaptureRequest(ScreenshotPolicy{AutoRedact: true, RedactKeywords: []string{"token"}, AutoCopy: true})
	if request.DirectClipboardCopy {
		t.Fatal("native capture must disable direct clipboard copy when AutoRedact has active rules")
	}
	if !request.AutoCopy {
		t.Fatal("native capture must propagate AutoCopy to native overlay")
	}
	noRules := nativeCaptureRequest(ScreenshotPolicy{AutoRedact: true})
	if !noRules.DirectClipboardCopy {
		t.Fatal("native capture should keep direct clipboard copy when AutoRedact has no phone or keyword rules")
	}
}

func TestCaptureNativeSelectionTrustsInOverlayAutoRedactedCopyWithoutReRunningOCR(t *testing.T) {
	captures := &blockingCaptureSink{called: make(chan struct{}), release: make(chan struct{})}
	ocrProvider := &fakeOCRProvider{
		result: ocr.Result{OK: true},
	}
	service := NewService(captures, nil, ocrProvider)
	copiedPNG := stubPNGClipboardWriter(t)

	result := service.captureNativeSelection(nativecapture.Response{
		OK:               true,
		Action:           "copy",
		Message:          "已打码复制",
		PNGBase64:        base64.StdEncoding.EncodeToString(testOverlayPNG(t, 12, 8)),
		Width:            12,
		Height:           8,
		ClipboardWritten: true,
		Redacted:         true,
	}, ScreenshotPolicy{AutoRedact: true, RedactPhones: true})

	if !result.OK || !strings.Contains(result.Message, "已打码复制") {
		t.Fatalf("expected pre-redacted native copy to succeed, got %#v", result)
	}
	if ocrProvider.pathCount() != 0 || ocrProvider.regionCalls != 0 {
		t.Fatalf("must not re-run OCR after overlay already completed redacted copy, got path=%d region=%d", ocrProvider.pathCount(), ocrProvider.regionCalls)
	}
	if len(*copiedPNG) != 0 {
		t.Fatal("must not re-write clipboard after overlay already completed redacted copy")
	}
	select {
	case <-captures.called:
	case <-time.After(time.Second):
		t.Fatal("expected pre-redacted native copy history to persist asynchronously")
	}
	close(captures.release)
}

func TestCaptureNativeSelectionPinWithPreWrittenClipboardDoesNotRewriteClipboard(t *testing.T) {
	dir := t.TempDir()
	captures := capturehistory.NewServiceWithPaths(filepath.Join(dir, "capture_history.json"), filepath.Join(dir, "capture_images"))
	ocrProvider := &fakeOCRProvider{result: ocr.Result{OK: true}}
	service := NewService(captures, nil, ocrProvider)
	imageWriterCalled := false
	previousWriter := writeImageToClipboard
	writeImageToClipboard = func(path string) error {
		imageWriterCalled = true
		return nil
	}
	t.Cleanup(func() {
		writeImageToClipboard = previousWriter
	})

	result := service.captureNativeSelection(nativecapture.Response{
		OK:               true,
		Action:           "pin",
		Pinned:           true,
		NativePinID:      "pin-auto-copy",
		PNGBase64:        base64.StdEncoding.EncodeToString(testOverlayPNG(t, 12, 8)),
		Width:            12,
		Height:           8,
		ClipboardWritten: true,
		Redacted:         true,
	}, ScreenshotPolicy{AutoCopy: true, AutoRedact: true, RedactPhones: true})

	if !result.OK || result.Pin == nil {
		t.Fatalf("expected pinned native selection to succeed, got %#v", result)
	}
	waitForCondition(t, time.Second, func() bool {
		return captures.Status().Count == 1
	})
	if imageWriterCalled {
		t.Fatal("must not rewrite clipboard in background goroutine when overlay already wrote clipboard")
	}
	if ocrProvider.pathCount() != 0 {
		t.Fatalf("must not re-run OCR for pre-redacted pin, got %d calls", ocrProvider.pathCount())
	}
}

func TestNativeQRCopyActionFailsWithoutClosingWhenNoQRFound(t *testing.T) {
	service := NewService(nil, nil)
	copiedText := stubTextClipboardWriter(t)
	imagePath := filepath.Join(t.TempDir(), "blank.png")
	if err := os.WriteFile(imagePath, testOverlayPNG(t, 24, 24), 0o644); err != nil {
		t.Fatal(err)
	}
	response := service.handleNativePinAction(nativecapture.PinActionRequest{
		Action:    "qr_copy",
		ImagePath: imagePath,
	})
	if response.OK || response.ClipboardWritten || *copiedText != "" {
		t.Fatalf("blank image must not claim QR clipboard write: %#v copied=%q", response, *copiedText)
	}
}

func TestCaptureNativeSelectionRedactsPlainCopyWhenAutoRedactIsEnabled(t *testing.T) {
	dir := t.TempDir()
	captures := capturehistory.NewServiceWithPaths(filepath.Join(dir, "capture_history.json"), filepath.Join(dir, "capture_images"))
	ocrProvider := &fakeOCRProvider{
		result: ocr.Result{
			OK: true,
			Lines: []ocr.Line{
				{Text: "数字国联整体架构图", Rect: ocr.Rect{X: 0, Y: 0, Width: 90, Height: 10}},
			},
		},
	}
	service := NewService(captures, nil, ocrProvider)
	copiedPNG := stubPNGClipboardWriter(t)

	result := service.captureNativeSelection(nativecapture.Response{
		OK:               true,
		Action:           "copy",
		PNGBase64:        base64.StdEncoding.EncodeToString(testOverlayPNG(t, 90, 12)),
		Width:            90,
		Height:           12,
		ClipboardWritten: false,
	}, ScreenshotPolicy{AutoRedact: true, RedactKeywords: []string{"国联"}})

	if !result.OK || result.CaptureID == "" || len(*copiedPNG) == 0 {
		t.Fatalf("expected redacted native copy result, got result=%#v copied_png=%d", result, len(*copiedPNG))
	}
	if ocrProvider.pathCount() != 1 {
		t.Fatalf("auto-redacted native copy should run OCR once, got %d calls", ocrProvider.pathCount())
	}
	img := readPNG(t, result.ImagePath)
	if !sameRGBA(img.At(35, 5), color.RGBA{R: 24, G: 26, B: 30, A: 255}) {
		t.Fatalf("auto-redacted native copy should redact keyword pixels, got %#v", img.At(35, 5))
	}
	entry := captures.Entry(result.CaptureID)
	if !containsString(entry.Actions, "redacted") {
		t.Fatalf("auto-redacted native copy should record redacted action, got %#v", entry.Actions)
	}
}

func TestCaptureNativeSelectionWritesClipboardBeforeHistory(t *testing.T) {
	captures := &blockingCaptureSink{called: make(chan struct{}), release: make(chan struct{})}
	service := NewService(captures, nil)
	copiedDone := make(chan struct{}, 1)
	previousWriter := writePNGToClipboard
	writePNGToClipboard = func(data []byte) error {
		if len(data) > 0 {
			select {
			case copiedDone <- struct{}{}:
			default:
			}
		}
		return nil
	}
	t.Cleanup(func() {
		writePNGToClipboard = previousWriter
	})

	done := make(chan CaptureResult, 1)
	go func() {
		done <- service.captureNativeSelection(nativecapture.Response{
			OK:        true,
			Action:    "copy",
			PNGBase64: base64.StdEncoding.EncodeToString(testOverlayPNG(t, 12, 8)),
			Width:     12,
			Height:    8,
		}, ScreenshotPolicy{})
	}()

	select {
	case <-copiedDone:
	case <-time.After(time.Second):
		t.Fatal("expected clipboard write to complete")
	}
	select {
	case <-captures.called:
	case <-time.After(time.Second):
		t.Fatal("expected history write to start after clipboard write")
	}
	select {
	case result := <-done:
		t.Fatalf("copy result should wait on blocked history in this test, got %#v", result)
	default:
	}
	close(captures.release)
	result := <-done
	if !result.OK {
		t.Fatalf("expected copy to finish after history release, got %#v", result)
	}
}

func TestCaptureNativeSelectionDecodesQRFromHistoryEntry(t *testing.T) {
	dir := t.TempDir()
	captures := capturehistory.NewServiceWithPaths(filepath.Join(dir, "capture_history.json"), filepath.Join(dir, "capture_images"))
	service := NewService(captures, nil)
	copiedText := stubTextClipboardWriter(t)
	text := "https://fancun.local/native-qr"
	data, err := goqrcode.Encode(text, goqrcode.Medium, 192)
	if err != nil {
		t.Fatal(err)
	}

	result := service.captureNativeSelection(nativecapture.Response{
		OK:        true,
		Action:    "qr",
		PNGBase64: base64.StdEncoding.EncodeToString(data),
	}, ScreenshotPolicy{})

	if !result.OK || result.QR == nil || !result.QR.OK || result.QR.Text != text {
		t.Fatalf("expected native QR decode result, got %#v", result)
	}
	if *copiedText != text || result.Message != "二维码已复制" {
		t.Fatalf("expected native QR text copied, got copied=%q message=%q", *copiedText, result.Message)
	}
	if result.QR.CaptureID != result.CaptureID || result.QR.Source != "capture_overlay" {
		t.Fatalf("expected QR evidence to reference history entry, got %#v", result.QR)
	}
	entry := captures.Entry(result.CaptureID)
	if !containsString(entry.Actions, "qr") {
		t.Fatalf("expected qr action metadata, got %#v", entry.Actions)
	}
}

func TestCaptureNativeSelectionPinsThroughPinnedService(t *testing.T) {
	dir := t.TempDir()
	captures := capturehistory.NewServiceWithPaths(filepath.Join(dir, "capture_history.json"), filepath.Join(dir, "capture_images"))
	pins := &positionedPinRecorder{}
	service := NewService(captures, pins)

	result := service.captureNativeSelection(nativecapture.Response{
		OK:        true,
		Action:    "pin",
		PNGBase64: base64.StdEncoding.EncodeToString(testOverlayPNG(t, 10, 6)),
		X:         50,
		Y:         70,
		Width:     10,
		Height:    6,
	}, ScreenshotPolicy{})

	if !result.OK || result.Pin == nil || !result.Pin.OK || result.Pin.PinID == "native" {
		t.Fatalf("expected manageable native pin, got %#v", result)
	}
	if pins.id != result.CaptureID || pins.x != 50 || pins.y != 70 {
		t.Fatalf("expected pinned service call at native selection origin, got id=%q x=%d y=%d", pins.id, pins.x, pins.y)
	}
}

func TestCaptureNativeSelectionDoesNotReopenPinnedServiceWhenNativeResponseReportsPinned(t *testing.T) {
	dir := t.TempDir()
	captures := capturehistory.NewServiceWithPaths(filepath.Join(dir, "capture_history.json"), filepath.Join(dir, "capture_images"))
	pins := &positionedPinRecorder{}
	service := NewService(captures, pins)

	result := service.captureNativeSelection(nativecapture.Response{
		OK:        true,
		Action:    "pin",
		PNGBase64: base64.StdEncoding.EncodeToString(testOverlayPNG(t, 10, 6)),
		X:         50,
		Y:         70,
		Width:     10,
		Height:    6,
		Pinned:    true,
	}, ScreenshotPolicy{})

	if !result.OK || result.CaptureID != "" || result.Pin == nil || !result.Pin.OK || !strings.HasPrefix(result.Pin.PinID, "native-") {
		t.Fatalf("expected native pinned image result, got %#v", result)
	}
	if pins.calls != 0 {
		t.Fatalf("native pinned response must not reopen pinned service, got calls=%d", pins.calls)
	}
	waitCaptureHistoryCount(t, captures, 1)
}

func TestCaptureNativeSelectionReturnsBeforeHistoryWriteForNativePin(t *testing.T) {
	captures := &blockingCaptureSink{called: make(chan struct{}), release: make(chan struct{})}
	service := NewService(captures, &positionedPinRecorder{})
	defer close(captures.release)

	done := make(chan CaptureResult, 1)
	go func() {
		done <- service.captureNativeSelection(nativecapture.Response{
			OK:          true,
			Action:      "pin",
			PNGBase64:   base64.StdEncoding.EncodeToString(testOverlayPNG(t, 10, 6)),
			Width:       10,
			Height:      6,
			Pinned:      true,
			NativePinID: "native-test",
		}, ScreenshotPolicy{})
	}()

	select {
	case result := <-done:
		if !result.OK || result.CaptureID != "" || result.Pin == nil || result.Pin.PinID != "native-native-test" {
			t.Fatalf("expected immediate native pin result without capture id, got %#v", result)
		}
	case <-time.After(150 * time.Millisecond):
		t.Fatal("native pin result waited for screenshot history write")
	}

	select {
	case <-captures.called:
	case <-time.After(time.Second):
		t.Fatal("expected screenshot history write to run in background")
	}
}

func TestCaptureNativeSelectionOcrDoesNotRequirePNGOrHistory(t *testing.T) {
	service := NewService(panicCaptureSink{}, &positionedPinRecorder{})

	result := service.captureNativeSelection(nativecapture.Response{
		OK:      true,
		Action:  "ocr",
		Message: "OCR 文本已复制",
	}, ScreenshotPolicy{AutoCopy: true, AutoSave: true, AutoPin: true})

	if !result.OK || result.Message != "OCR 文本已复制" {
		t.Fatalf("expected OCR text result, got %#v", result)
	}
	if result.CaptureID != "" || result.ImagePath != "" || result.Pin != nil {
		t.Fatalf("OCR text action should not create image artifacts, got %#v", result)
	}
}

func TestCaptureNativeSelectionColorDoesNotRequirePNGOrHistory(t *testing.T) {
	service := NewService(panicCaptureSink{}, &positionedPinRecorder{})

	result := service.captureNativeSelection(nativecapture.Response{
		OK:               true,
		Action:           "color",
		Message:          "颜色已复制: #1F2933",
		ClipboardWritten: true,
	}, ScreenshotPolicy{AutoCopy: true, AutoSave: true, AutoPin: true})

	if !result.OK || result.Message != "颜色已复制: #1F2933" {
		t.Fatalf("expected copied color result, got %#v", result)
	}
	if result.CaptureID != "" || result.ImagePath != "" || result.Pin != nil {
		t.Fatalf("color action should not create image artifacts, got %#v", result)
	}
}

func TestRedactSelectionPNGPhoneMatches(t *testing.T) {
	ocrProvider := &fakeOCRProvider{
		result: ocr.Result{
			OK: true,
			Lines: []ocr.Line{
				{Text: "联系电话 13800138000", Rect: ocr.Rect{X: 2, Y: 2, Width: 5, Height: 4}},
			},
		},
	}
	service := NewService(nil, nil, ocrProvider)
	redacted, count, err := service.redactSelectionPNG(testOverlayPNG(t, 12, 8), ScreenshotPolicy{AutoRedact: true, RedactPhones: true})
	if err != nil || count == 0 {
		t.Fatalf("expected phone redaction, count=%d err=%v", count, err)
	}
	img := decodePNGBytes(t, redacted)
	if !sameRGBA(img.At(3, 3), color.RGBA{R: 24, G: 26, B: 30, A: 255}) {
		t.Fatalf("expected redacted pixel, got %#v", img.At(3, 3))
	}
}

func TestRedactSelectionPNGKeywordMatches(t *testing.T) {
	ocrProvider := &fakeOCRProvider{
		result: ocr.Result{
			OK: true,
			Lines: []ocr.Line{
				{Text: "TOKEN=abcdef", Rect: ocr.Rect{X: 6, Y: 1, Width: 4, Height: 3}},
			},
		},
	}
	service := NewService(nil, nil, ocrProvider)
	redacted, count, err := service.redactSelectionPNG(testOverlayPNG(t, 12, 8), ScreenshotPolicy{AutoRedact: true, RedactKeywords: []string{"token"}})
	if err != nil || count == 0 {
		t.Fatalf("expected keyword redaction, count=%d err=%v", count, err)
	}
	img := decodePNGBytes(t, redacted)
	if !sameRGBA(img.At(7, 2), color.RGBA{R: 24, G: 26, B: 30, A: 255}) {
		t.Fatalf("expected keyword redacted pixel, got %#v", img.At(7, 2))
	}
}

func TestRedactSelectionPNGOnlyKeywordSegment(t *testing.T) {
	ocrProvider := &fakeOCRProvider{
		result: ocr.Result{
			OK: true,
			Lines: []ocr.Line{
				{Text: "数字国联整体架构图", Rect: ocr.Rect{X: 0, Y: 0, Width: 90, Height: 10}},
			},
		},
	}
	service := NewService(nil, nil, ocrProvider)
	redacted, count, err := service.redactSelectionPNG(testOverlayPNG(t, 90, 12), ScreenshotPolicy{AutoRedact: true, RedactKeywords: []string{"国联"}})
	if err != nil || count == 0 {
		t.Fatalf("expected keyword segment redaction, count=%d err=%v", count, err)
	}
	img := decodePNGBytes(t, redacted)
	if sameRGBA(img.At(8, 5), color.RGBA{R: 24, G: 26, B: 30, A: 255}) {
		t.Fatalf("non-matching text should not be redacted, got %#v", img.At(8, 5))
	}
	if !sameRGBA(img.At(35, 5), color.RGBA{R: 24, G: 26, B: 30, A: 255}) {
		t.Fatalf("keyword segment should be redacted, got %#v", img.At(35, 5))
	}
	if sameRGBA(img.At(75, 5), color.RGBA{R: 24, G: 26, B: 30, A: 255}) {
		t.Fatalf("text after keyword should not be redacted, got %#v", img.At(75, 5))
	}
}

func TestRedactSelectionPNGKeywordSplitAcrossAdjacentOCRLines(t *testing.T) {
	ocrProvider := &fakeOCRProvider{
		result: ocr.Result{
			OK: true,
			Lines: []ocr.Line{
				{Text: "数字国", Rect: ocr.Rect{X: 0, Y: 0, Width: 60, Height: 10}},
				{Text: "联APP", Rect: ocr.Rect{X: 0, Y: 12, Width: 80, Height: 10}},
			},
		},
	}
	service := NewService(nil, nil, ocrProvider)
	redacted, count, err := service.redactSelectionPNG(testOverlayPNG(t, 90, 28), ScreenshotPolicy{AutoRedact: true, RedactKeywords: []string{"国联"}})
	if err != nil || count == 0 {
		t.Fatalf("expected split keyword redaction, count=%d err=%v", count, err)
	}
	img := decodePNGBytes(t, redacted)
	if sameRGBA(img.At(10, 5), color.RGBA{R: 24, G: 26, B: 30, A: 255}) {
		t.Fatalf("first line prefix should not be redacted, got %#v", img.At(10, 5))
	}
	if !sameRGBA(img.At(50, 5), color.RGBA{R: 24, G: 26, B: 30, A: 255}) {
		t.Fatalf("first line split keyword segment should be redacted, got %#v", img.At(50, 5))
	}
	if !sameRGBA(img.At(10, 17), color.RGBA{R: 24, G: 26, B: 30, A: 255}) {
		t.Fatalf("second line split keyword segment should be redacted, got %#v", img.At(10, 17))
	}
	if sameRGBA(img.At(50, 17), color.RGBA{R: 24, G: 26, B: 30, A: 255}) {
		t.Fatalf("second line suffix should not be redacted, got %#v", img.At(50, 17))
	}
}

func TestRedactSelectionPNGFailsWhenOCRHasNoGeometry(t *testing.T) {
	ocrProvider := &fakeOCRProvider{
		result: ocr.Result{
			OK:    true,
			Lines: []ocr.Line{{Text: "联系电话 13800138000"}},
		},
	}
	service := NewService(nil, nil, ocrProvider)
	_, _, err := service.redactSelectionPNG(testOverlayPNG(t, 12, 8), ScreenshotPolicy{AutoRedact: true, RedactPhones: true})
	if err == nil || !strings.Contains(err.Error(), "OCR 未返回可打码位置") {
		t.Fatalf("expected missing geometry error, got %v", err)
	}
}

func TestCaptureNativeLivePinActionSucceedsWithoutPNG(t *testing.T) {
	service := NewService(nil, nil, nil)
	result := service.captureNativeSelection(nativecapture.Response{
		OK:      true,
		Action:  "live_pin",
		Message: "已创建实时浮窗",
		Width:   791,
		Height:  304,
		Pinned:  true,
	}, ScreenshotPolicy{})
	if !result.OK {
		t.Fatalf("expected live_pin action to succeed without PNG payload, got %#v", result)
	}
	if result.Message != "已创建实时浮窗" || result.Width != 791 || result.Height != 304 {
		t.Fatalf("unexpected live_pin result: %#v", result)
	}
}

func TestCaptureNativeRecordActionSucceedsWithoutPNG(t *testing.T) {
	service := NewService(nil, nil, nil)
	result := service.captureNativeSelection(nativecapture.Response{
		OK:      true,
		Action:  "record",
		Message: "已进入区域录屏",
		Width:   800,
		Height:  600,
	}, ScreenshotPolicy{})
	if !result.OK {
		t.Fatalf("expected record action to succeed without PNG payload, got %#v", result)
	}
	if result.Message != "已进入区域录屏" || result.Width != 800 || result.Height != 600 {
		t.Fatalf("unexpected record result: %#v", result)
	}
}

func testOverlayPNG(t testing.TB, width int, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 120, A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func readPNG(t *testing.T, path string) image.Image {
	t.Helper()
	raw, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	img, err := png.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func decodePNGBytes(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func stubImageClipboardWriter(t *testing.T) *string {
	t.Helper()
	previousWriter := writeImageToClipboard
	copiedPath := ""
	writeImageToClipboard = func(path string) error {
		copiedPath = path
		return nil
	}
	t.Cleanup(func() {
		writeImageToClipboard = previousWriter
	})
	return &copiedPath
}

func stubPNGClipboardWriter(t *testing.T) *[]byte {
	t.Helper()
	previousWriter := writePNGToClipboard
	var copied []byte
	writePNGToClipboard = func(data []byte) error {
		copied = append([]byte(nil), data...)
		return nil
	}
	t.Cleanup(func() {
		writePNGToClipboard = previousWriter
	})
	return &copied
}

func stubTextClipboardWriter(t *testing.T) *string {
	t.Helper()
	previousWriter := writeTextToClipboard
	copiedText := ""
	writeTextToClipboard = func(text string) error {
		copiedText = text
		return nil
	}
	t.Cleanup(func() {
		writeTextToClipboard = previousWriter
	})
	return &copiedText
}

func waitCaptureHistoryCount(t *testing.T, captures *capturehistory.Service, expected int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if captures.Status().Count >= expected {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected capture history count to reach %d, got %d", expected, captures.Status().Count)
}

func containsString(items []string, value string) bool {
	for _, item := range items {
		if item == value {
			return true
		}
	}
	return false
}

func waitForCondition(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition was not met before timeout")
}

func sameRGBA(a color.Color, b color.RGBA) bool {
	r, g, bl, alpha := a.RGBA()
	return uint8(r>>8) == b.R && uint8(g>>8) == b.G && uint8(bl>>8) == b.B && uint8(alpha>>8) == b.A
}

func TestNativeScrollCaptureAndHistorySave(t *testing.T) {
	dir := t.TempDir()
	captures := capturehistory.NewServiceWithPaths(filepath.Join(dir, "capture_history.json"), filepath.Join(dir, "capture_images"))
	service := NewService(captures, nil)

	start := service.captureNativeSelection(nativecapture.Response{
		OK:      true,
		Action:  "scroll",
		Message: "已开始滚动截图",
		Width:   640,
		Height:  800,
	}, ScreenshotPolicy{})
	if !start.OK || start.Width != 640 || start.Height != 800 {
		t.Fatalf("unexpected scroll start result: %+v", start)
	}

	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 120, 2600))
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode synthetic long png: %v", err)
	}
	tempPath := filepath.Join(t.TempDir(), "scroll.png")
	if err := os.WriteFile(tempPath, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write temp png: %v", err)
	}

	resp := service.handleNativePinAction(nativecapture.PinActionRequest{
		Action:    "scroll_save",
		ImagePath: tempPath,
	})
	if !resp.OK || resp.Width != 120 || resp.Height != 2600 || resp.CaptureID == "" {
		t.Fatalf("unexpected scroll_save response: %+v", resp)
	}
	waitCaptureHistoryCount(t, captures, 1)
}

func TestCaptureNativeSelectionCopyWithAutoPinOpensUnifiedFluidPin(t *testing.T) {
	dir := t.TempDir()
	captures := capturehistory.NewServiceWithPaths(filepath.Join(dir, "capture_history.json"), filepath.Join(dir, "capture_images"))
	pins := &positionedPinRecorder{}
	service := NewService(captures, pins)

	result := service.captureNativeSelection(nativecapture.Response{
		OK:               true,
		Action:           "copy",
		PNGBase64:        base64.StdEncoding.EncodeToString(testOverlayPNG(t, 40, 24)),
		X:                120,
		Y:                180,
		Width:            40,
		Height:           24,
		ClipboardWritten: true,
		Pinned:           false,
	}, ScreenshotPolicy{AutoCopy: true, AutoPin: true})

	if !result.OK || result.Pin == nil || !result.Pin.OK {
		t.Fatalf("expected unified pin to open when AutoPin=true, got %+v", result)
	}
	if pins.calls != 1 || pins.x != 120 || pins.y != 180 || pins.id == "" {
		t.Fatalf("expected positioned pin call at (120,180), got %+v", pins)
	}
}

func TestNativePinImageActionReusesCaptureIDAndOpensFromFile(t *testing.T) {
	dir := t.TempDir()
	captures := capturehistory.NewServiceWithPaths(filepath.Join(dir, "capture_history.json"), filepath.Join(dir, "capture_images"))
	pins := &positionedPinRecorder{}
	service := NewService(captures, pins)

	tempPath := filepath.Join(t.TempDir(), "scroll.png")
	if err := os.WriteFile(tempPath, testOverlayPNG(t, 64, 96), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. scroll_save persists once and returns CaptureID; pin_image reuses it without duplicating history.
	saved := service.handleNativePinAction(nativecapture.PinActionRequest{
		Action:    "scroll_save",
		ImagePath: tempPath,
	})
	if !saved.OK || saved.CaptureID == "" {
		t.Fatalf("expected scroll_save to return CaptureID, got %+v", saved)
	}
	pinned := service.handleNativePinAction(nativecapture.PinActionRequest{
		Action:    "pin_image",
		CaptureID: saved.CaptureID,
		X:         80,
		Y:         90,
		Width:     64,
		Height:    96,
	})
	if !pinned.OK || pinned.CaptureID != saved.CaptureID {
		t.Fatalf("expected pin_image with CaptureID to succeed, got %+v", pinned)
	}
	if captures.Status().Count != 1 {
		t.Fatalf("expected capture history count to remain 1, got %d", captures.Status().Count)
	}
	if pins.calls != 1 || pins.id != saved.CaptureID || pins.x != 80 || pins.y != 90 {
		t.Fatalf("unexpected positioned pin call: %+v", pins)
	}

	// 2. pin_image with ImagePath (LivePin snapshot) persists and opens unified static pin.
	snapPath := filepath.Join(t.TempDir(), "snap.png")
	if err := os.WriteFile(snapPath, testOverlayPNG(t, 32, 32), 0o644); err != nil {
		t.Fatal(err)
	}
	snapResp := service.handleNativePinAction(nativecapture.PinActionRequest{
		Action:    "pin_image",
		ImagePath: snapPath,
		X:         200,
		Y:         240,
	})
	if !snapResp.OK || snapResp.CaptureID == "" || snapResp.CaptureID == saved.CaptureID {
		t.Fatalf("expected pin_image from file to persist and open pin, got %+v", snapResp)
	}
	if captures.Status().Count != 2 {
		t.Fatalf("expected capture history count 2 after livepin snapshot, got %d", captures.Status().Count)
	}
	if pins.calls != 2 || pins.id != snapResp.CaptureID || pins.x != 200 || pins.y != 240 {
		t.Fatalf("unexpected livepin snapshot pin call: %+v", pins)
	}
}

var _ PinService = failingPinService{}

func TestNativeClipboardSatisfiedRespectsUnifiedSensitiveMatcher(t *testing.T) {
	service := NewService(nil, nil, nil)
	service.SetSensitiveMatcher(func(text string) []SensitiveSpan {
		if idx := strings.Index(text, "机密"); idx >= 0 {
			return []SensitiveSpan{{Start: idx, End: idx + len("机密")}}
		}
		return nil
	})
	resp := nativecapture.Response{Action: "copy", ClipboardWritten: true}
	policy := ScreenshotPolicy{AutoRedact: true, RedactPhones: false, RedactKeywords: nil}
	if service.nativeClipboardSatisfied(resp, "copy", policy) {
		t.Fatal("nativeClipboardSatisfied must return false when unified sensitiveMatcher is active")
	}
}

func TestPersistNativePinnedSelectionFailClosedAndAudits(t *testing.T) {
	dir := t.TempDir()
	captures := capturehistory.NewServiceWithPaths(filepath.Join(dir, "capture_history.json"), filepath.Join(dir, "capture_images"))
	ocrProvider := &fakeOCRProvider{result: ocr.Result{OK: false, Error: "ocr offline"}}
	service := NewService(captures, nil, ocrProvider)
	copied := stubPNGClipboardWriter(t)

	var auditRegions int
	var auditReason string
	service.SetOnRedactionAudit(func(regions int, blockedReason string) {
		auditRegions = regions
		auditReason = blockedReason
	})

	service.persistNativePinnedSelection(
		nativecapture.Response{Action: "pin", Width: 10, Height: 6, Pinned: true},
		ScreenshotPolicy{AutoRedact: true, RedactPhones: true, AutoCopy: true},
		testOverlayPNG(t, 10, 6),
		10,
		6,
		"pin",
		nil,
		true,
	)

	if captures.Status().Count != 0 {
		t.Fatalf("fail-closed pin must not save unredacted history, count=%d", captures.Status().Count)
	}
	if len(*copied) != 0 {
		t.Fatalf("fail-closed pin must not copy unredacted png to clipboard")
	}
	if auditRegions != 0 || !strings.Contains(auditReason, "ocr offline") {
		t.Fatalf("expected fail-closed redaction audit, got regions=%d reason=%q", auditRegions, auditReason)
	}
}

func TestScrollSaveAndRedactCopyApplyFailClosedRedactionAndAudit(t *testing.T) {
	dir := t.TempDir()
	captures := capturehistory.NewServiceWithPaths(filepath.Join(dir, "capture_history.json"), filepath.Join(dir, "capture_images"))
	ocrProvider := &fakeOCRProvider{
		result: ocr.Result{
			OK: true,
			Lines: []ocr.Line{
				{Text: "  客户 13800138000", Rect: ocr.Rect{X: 0, Y: 0, Width: 100, Height: 12}},
			},
		},
	}
	service := NewService(captures, nil, ocrProvider)
	service.ApplyScreenshotPolicy(ScreenshotPolicy{AutoRedact: true, RedactPhones: true})
	copied := stubPNGClipboardWriter(t)

	var audits []struct {
		regions int
		reason  string
	}
	service.SetOnRedactionAudit(func(regions int, blockedReason string) {
		audits = append(audits, struct {
			regions int
			reason  string
		}{regions, blockedReason})
	})

	tempPath := filepath.Join(t.TempDir(), "scroll_secret.png")
	if err := os.WriteFile(tempPath, testOverlayPNG(t, 100, 16), 0o644); err != nil {
		t.Fatal(err)
	}

	scrollResp := service.handleNativePinAction(nativecapture.PinActionRequest{
		Action:    "scroll_save",
		ImagePath: tempPath,
	})
	if !scrollResp.OK || scrollResp.CaptureID == "" {
		t.Fatalf("expected redacted scroll_save success, got %+v", scrollResp)
	}
	if len(*copied) == 0 {
		t.Fatal("expected redacted scroll_save to update clipboard with redacted PNG")
	}

	redactResp := service.handleNativePinAction(nativecapture.PinActionRequest{
		Action:    "redact_copy",
		ImagePath: tempPath,
	})
	if !redactResp.OK {
		t.Fatalf("expected redact_copy success, got %+v", redactResp)
	}
	if len(audits) < 2 || audits[0].regions == 0 || audits[1].regions == 0 {
		t.Fatalf("expected redaction audits for scroll_save and redact_copy, got %+v", audits)
	}
}

func TestPhysicalToDIPPointMixedDPIMonitors(t *testing.T) {
	displays := []mygo.Display{
		{Bounds: mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080}, ScaleFactor: 1.0},
		{Bounds: mygo.Rectangle{X: 1920, Y: 0, Width: 2560, Height: 1440}, ScaleFactor: 1.5},
	}
	// Secondary monitor starts at physical X=1920 (1920*minScale(1.0)), scale 1.5.
	// Physical point (2220, 300) is +300px inside monitor 2 => +200 DIP => DIP (2120, 200).
	got := physicalToDIPPoint(displays, mygo.Point{X: 2220, Y: 300})
	if got.X != 2120 || got.Y != 200 {
		t.Fatalf("expected mixed-DPI DIP (2120,200), got %+v", got)
	}
}
