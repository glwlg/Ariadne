package captureoverlay

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func noisyTestImage(width int, height int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	var state uint32 = 0x12345678
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			state ^= state << 13
			state ^= state >> 17
			state ^= state << 5
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(state),
				G: uint8(state >> 8),
				B: uint8(state >> 16),
				A: 255,
			})
		}
	}
	return img
}

func TestEncodeOpaqueBestPNGStripsAlphaAndShrinks(t *testing.T) {
	img := noisyTestImage(240, 160)
	// Simulate semi-transparent alpha byte from Pbgra32/RenderTargetBitmap.
	img.SetRGBA(0, 0, color.RGBA{R: 120, G: 80, B: 40, A: 200})

	var defaultOut bytes.Buffer
	if err := png.Encode(&defaultOut, img); err != nil {
		t.Fatal(err)
	}
	optimized, err := encodeOpaqueBestPNG(img)
	if err != nil {
		t.Fatal(err)
	}
	if len(optimized) >= defaultOut.Len() {
		t.Fatalf("expected opaque best-compression PNG (%d) to be smaller than default 32-bit PNG (%d)", len(optimized), defaultOut.Len())
	}
	decoded, err := png.Decode(bytes.NewReader(optimized))
	if err != nil {
		t.Fatalf("optimized PNG decode failed: %v", err)
	}
	if _, _, _, a := decoded.At(0, 0).RGBA(); a != 0xffff {
		t.Fatalf("expected opaque pixel alpha, got %d", a)
	}
}

func TestOptimizeScreenshotImageCapsOversizedPNGAndHonorsQuality100(t *testing.T) {
	previousLimit := targetMaxScreenshotBytes
	previousSteps := screenshotMaxLongEdgeSteps
	targetMaxScreenshotBytes = 12 * 1024
	screenshotMaxLongEdgeSteps = []int{160, 100}
	t.Cleanup(func() {
		targetMaxScreenshotBytes = previousLimit
		screenshotMaxLongEdgeSteps = previousSteps
	})

	img := noisyTestImage(320, 180)

	// Quality 90 downscales oversized PNG while preserving aspect ratio.
	compressed, width, height, err := optimizeScreenshotImage(img, 90, true)
	if err != nil {
		t.Fatal(err)
	}
	if width > 160 || height > 90 {
		t.Fatalf("expected oversized image to scale down to <=160x90, got %dx%d", width, height)
	}
	if len(compressed) == 0 {
		t.Fatal("expected non-empty compressed PNG")
	}

	// Quality 100 keeps native resolution losslessly.
	lossless, losslessW, losslessH, err := optimizeScreenshotImage(img, 100, true)
	if err != nil {
		t.Fatal(err)
	}
	if losslessW != 320 || losslessH != 180 {
		t.Fatalf("quality 100 must keep native dimensions, got %dx%d", losslessW, losslessH)
	}
	if len(lossless) <= len(compressed) {
		t.Fatalf("expected compressed PNG (%d) to be smaller than full-size lossless (%d)", len(compressed), len(lossless))
	}
}

func TestWriteExternalScreenshotJPEGAndAutoFallback(t *testing.T) {
	previousLimit := targetMaxScreenshotBytes
	targetMaxScreenshotBytes = 8 * 1024
	t.Cleanup(func() {
		targetMaxScreenshotBytes = previousLimit
	})

	img := noisyTestImage(220, 140)
	pngBytes, err := encodeOpaqueBestPNG(img)
	if err != nil {
		t.Fatal(err)
	}
	if len(pngBytes) <= targetMaxScreenshotBytes {
		t.Fatalf("test fixture PNG (%d bytes) must exceed threshold (%d)", len(pngBytes), targetMaxScreenshotBytes)
	}

	dir := t.TempDir()

	// Explicit save_as .jpg writes valid JPEG.
	jpgPath, err := writeExternalScreenshot(filepath.Join(dir, "manual.jpg"), pngBytes, 88, false)
	if err != nil {
		t.Fatal(err)
	}
	jpgRaw, err := os.ReadFile(jpgPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jpeg.Decode(bytes.NewReader(jpgRaw)); err != nil {
		t.Fatalf("expected valid JPEG output: %v", err)
	}
	if len(jpgRaw) >= len(pngBytes) {
		t.Fatalf("expected JPEG (%d) to be smaller than PNG (%d)", len(jpgRaw), len(pngBytes))
	}

	// Auto-save falls back to .jpg when PNG exceeds auto-save budget and quality < 100.
	previousAutoLimit := autoSaveJPEGFallbackBytes
	autoSaveJPEGFallbackBytes = targetMaxScreenshotBytes
	t.Cleanup(func() {
		autoSaveJPEGFallbackBytes = previousAutoLimit
	})
	autoPath, err := writeExternalScreenshot(filepath.Join(dir, "auto.png"), pngBytes, 90, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(strings.ToLower(autoPath), ".jpg") {
		t.Fatalf("expected oversized auto-save to fall back to .jpg, got %q", autoPath)
	}

	// Auto-save keeps .png when quality == 100.
	losslessAutoPath, err := writeExternalScreenshot(filepath.Join(dir, "lossless.png"), pngBytes, 100, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(strings.ToLower(losslessAutoPath), ".png") {
		t.Fatalf("expected quality=100 auto-save to stay .png, got %q", losslessAutoPath)
	}

	// Explicit save_as .png never silently renames to .jpg.
	manualPNGPath, err := writeExternalScreenshot(filepath.Join(dir, "manual.png"), pngBytes, 90, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(strings.ToLower(manualPNGPath), ".png") {
		t.Fatalf("expected explicit save_as .png to keep .png extension, got %q", manualPNGPath)
	}
}

func TestScreenshotFilenameAndNativeCaptureRequestQuality(t *testing.T) {
	now := time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC)
	if got := screenshotFilename("shot_{date}.jpg", now); got != "shot_20261211.jpg" {
		t.Fatalf("expected .jpg template to be preserved, got %q", got)
	}
	if got := screenshotFilename("shot_{date}", now); got != "shot_20261211.png" {
		t.Fatalf("expected extensionless template to default to .png, got %q", got)
	}
	req := nativeCaptureRequest(ScreenshotPolicy{Quality: 85})
	if req.Quality != 85 {
		t.Fatalf("expected native request Quality=85, got %d", req.Quality)
	}
	defaultReq := nativeCaptureRequest(ScreenshotPolicy{})
	if defaultReq.Quality != defaultScreenshotQuality {
		t.Fatalf("expected default native request Quality=%d, got %d", defaultScreenshotQuality, defaultReq.Quality)
	}
}

func TestOptimizeScreenshotImageQuantizesUIScreenshotToPNG8(t *testing.T) {
	// Realistic 800x400 UI-style image (light background + crisp dark text strokes + accent bar).
	img := image.NewRGBA(image.Rect(0, 0, 800, 400))
	for y := 0; y < 400; y++ {
		for x := 0; x < 800; x++ {
			switch {
			case y < 44:
				img.SetRGBA(x, y, color.RGBA{R: 245, G: 247, B: 250, A: 255})
			case x < 160:
				img.SetRGBA(x, y, color.RGBA{R: 30, G: 34, B: 42, A: 255})
			case y%24 < 12 && x > 180 && x < 760 && ((x*7+y*13)%5 == 0):
				v := uint8(((x + y) % 10) * 24)
				img.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
			default:
				img.SetRGBA(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
			}
		}
	}

	png24, err := encodeOpaqueBestPNG(img)
	if err != nil {
		t.Fatal(err)
	}
	png8, w, h, err := optimizeScreenshotImage(img, 90, true)
	if err != nil {
		t.Fatal(err)
	}
	if w != 800 || h != 400 {
		t.Fatalf("expected native dimensions 800x400, got %dx%d", w, h)
	}
	if len(png8) >= len(png24)*7/10 {
		t.Fatalf("expected PNG-8 (%d) to shrink UI PNG-24 (%d) by at least 30%%", len(png8), len(png24))
	}
	decoded, err := png.Decode(bytes.NewReader(png8))
	if err != nil {
		t.Fatalf("failed to decode quantized PNG-8: %v", err)
	}
	if _, ok := decoded.(*image.Paletted); !ok {
		t.Fatalf("expected paletted PNG-8 output, got %T", decoded)
	}

	// Re-optimizing an already-paletted PNG keeps it paletted (does not expand back to 24-bit).
	reopt, _, _, err := optimizeScreenshotPNG(png8, 90, true)
	if err != nil {
		t.Fatal(err)
	}
	reDecoded, err := png.Decode(bytes.NewReader(reopt))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reDecoded.(*image.Paletted); !ok {
		t.Fatalf("expected re-optimized PNG to remain paletted, got %T", reDecoded)
	}
}
