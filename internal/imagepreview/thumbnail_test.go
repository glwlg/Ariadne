package imagepreview

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestCreatePNGThumbnailFromImageSupportsNRGBAAndRGBAAndSkipsSmallImages(t *testing.T) {
	small := image.NewRGBA(image.Rect(0, 0, 64, 32))
	if _, _, _, ok, err := CreatePNGThumbnailFromImage(small, DefaultMaxSide); err != nil || ok {
		t.Fatalf("small image should skip thumbnailing, ok=%t err=%v", ok, err)
	}

	nrgba := image.NewNRGBA(image.Rect(10, 20, 1010, 520))
	for y := 20; y < 520; y++ {
		for x := 10; x < 1010; x++ {
			nrgba.SetNRGBA(x, y, color.NRGBA{R: 12, G: 34, B: 56, A: 200})
		}
	}
	thumbBytes, w, h, ok, err := CreatePNGThumbnailFromImage(nrgba, 200)
	if err != nil || !ok || w != 200 || h != 100 {
		t.Fatalf("unexpected NRGBA thumbnail result: ok=%t size=%dx%d err=%v", ok, w, h, err)
	}
	decoded, err := png.Decode(bytes.NewReader(thumbBytes))
	if err != nil {
		t.Fatalf("decode NRGBA thumbnail: %v", err)
	}
	got := color.NRGBAModel.Convert(decoded.At(0, 0)).(color.NRGBA)
	if absDiffU8(got.R, 12) > 1 || absDiffU8(got.G, 34) > 1 || absDiffU8(got.B, 56) > 1 || absDiffU8(got.A, 200) > 1 {
		t.Fatalf("unexpected NRGBA pixel: %#v", got)
	}

	rgba := image.NewRGBA(image.Rect(0, 0, 1000, 500))
	for y := 0; y < 500; y++ {
		for x := 0; x < 1000; x++ {
			rgba.SetRGBA(x, y, color.RGBA{R: 50, G: 100, B: 128, A: 128})
		}
	}
	thumbRGBA, w2, h2, ok, err := CreatePNGThumbnailFromImage(rgba, 200)
	if err != nil || !ok || w2 != 200 || h2 != 100 {
		t.Fatalf("unexpected RGBA thumbnail result: ok=%t size=%dx%d err=%v", ok, w2, h2, err)
	}
	decodedRGBA, err := png.Decode(bytes.NewReader(thumbRGBA))
	if err != nil {
		t.Fatalf("decode RGBA thumbnail: %v", err)
	}
	wantPremul := color.NRGBAModel.Convert(color.RGBA{R: 50, G: 100, B: 128, A: 128}).(color.NRGBA)
	gotRGBA := color.NRGBAModel.Convert(decodedRGBA.At(0, 0)).(color.NRGBA)
	if absDiffU8(gotRGBA.R, wantPremul.R) > 2 || absDiffU8(gotRGBA.G, wantPremul.G) > 2 || absDiffU8(gotRGBA.B, wantPremul.B) > 2 || absDiffU8(gotRGBA.A, wantPremul.A) > 2 {
		t.Fatalf("unexpected premultiplied RGBA pixel: got=%#v want=%#v", gotRGBA, wantPremul)
	}
}

func TestCreatePNGThumbnailBiLinearSmoothsCheckerboard(t *testing.T) {
	// Alternating black/white 1px stripes downscaled 2x should average to mid-gray with BiLinear,
	// rather than aliasing to pure 0 or 255 as nearest-neighbor does.
	img := image.NewNRGBA(image.Rect(0, 0, 400, 400))
	for y := 0; y < 400; y++ {
		for x := 0; x < 400; x++ {
			if (x+y)%2 == 0 {
				img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: 255})
			}
		}
	}
	thumb, w, h, ok, err := CreatePNGThumbnailFromImage(img, 200)
	if err != nil || !ok || w != 200 || h != 200 {
		t.Fatalf("unexpected checkerboard thumbnail: ok=%t %dx%d err=%v", ok, w, h, err)
	}
	dec, err := png.Decode(bytes.NewReader(thumb))
	if err != nil {
		t.Fatal(err)
	}
	px := color.NRGBAModel.Convert(dec.At(100, 100)).(color.NRGBA)
	if px.R < 90 || px.R > 165 {
		t.Fatalf("expected BiLinear downscale of 1px checkerboard to blend near mid-gray, got %#v", px)
	}
}

func TestCreatePNGThumbnailMatchesCreatePNGThumbnailFromImage(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 800, 400))
	for y := 0; y < 400; y++ {
		for x := 0; x < 800; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	fromBytes, w1, h1, ok1, err1 := CreatePNGThumbnail(buf.Bytes(), 200)
	fromImage, w2, h2, ok2, err2 := CreatePNGThumbnailFromImage(img, 200)
	if err1 != nil || err2 != nil || !ok1 || !ok2 || w1 != w2 || h1 != h2 {
		t.Fatalf("mismatch: bytes=(%d,%d,%t,%v) image=(%d,%d,%t,%v)", w1, h1, ok1, err1, w2, h2, ok2, err2)
	}
	if !bytes.Equal(fromBytes, fromImage) {
		t.Fatalf("expected identical PNG bytes between byte and in-memory thumbnail paths")
	}
}

func absDiffU8(a, b uint8) uint8 {
	if a >= b {
		return a - b
	}
	return b - a
}
