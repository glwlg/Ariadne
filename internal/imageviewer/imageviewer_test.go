package imageviewer

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func makeTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func makeTestJPEGWithExifOrientation(t *testing.T, w, h int, orient uint16) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 20, G: 120, B: 220, A: 255})
		}
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	b := raw.Bytes()
	if orient == 0 {
		return b
	}
	// Build minimal APP1 Exif segment with Orientation tag (0x0112)
	var tiff bytes.Buffer
	tiff.WriteString("II")
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(42))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(8))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(1))      // 1 IFD entry
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x0112)) // Orientation
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(3))      // SHORT
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(1))      // count
	_ = binary.Write(&tiff, binary.LittleEndian, orient)         // value
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0))      // pad
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(0))      // next IFD

	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	var seg bytes.Buffer
	seg.Write([]byte{0xFF, 0xE1})
	_ = binary.Write(&seg, binary.BigEndian, uint16(len(payload)+2))
	seg.Write(payload)

	// Insert right after SOI (FF D8)
	var out bytes.Buffer
	out.Write(b[:2])
	out.Write(seg.Bytes())
	out.Write(b[2:])
	return out.Bytes()
}

func makeAnimatedGIF(t *testing.T) []byte {
	t.Helper()
	pal := color.Palette{
		color.RGBA{0, 0, 0, 0},
		color.RGBA{255, 0, 0, 255},
		color.RGBA{0, 255, 0, 255},
	}
	f0 := image.NewPaletted(image.Rect(0, 0, 16, 12), pal)
	f1 := image.NewPaletted(image.Rect(0, 0, 16, 12), pal)
	for y := 0; y < 12; y++ {
		for x := 0; x < 16; x++ {
			f0.SetColorIndex(x, y, 1)
			f1.SetColorIndex(x, y, 2)
		}
	}
	g := &gif.GIF{
		Image:    []*image.Paletted{f0, f1},
		Delay:    []int{8, 15},
		Disposal: []byte{gif.DisposalBackground, gif.DisposalNone},
		Config:   image.Config{ColorModel: pal, Width: 16, Height: 12},
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, g); err != nil {
		t.Fatalf("encode gif: %v", err)
	}
	return buf.Bytes()
}

func makeBMP24(w, h int, r, g, b byte) []byte {
	stride := ((w*3 + 3) / 4) * 4
	pixSize := stride * h
	fileSize := 54 + pixSize
	out := make([]byte, fileSize)
	out[0], out[1] = 'B', 'M'
	binary.LittleEndian.PutUint32(out[2:6], uint32(fileSize))
	binary.LittleEndian.PutUint32(out[10:14], 54)
	binary.LittleEndian.PutUint32(out[14:18], 40)
	binary.LittleEndian.PutUint32(out[18:22], uint32(w))
	binary.LittleEndian.PutUint32(out[22:26], uint32(h))
	binary.LittleEndian.PutUint16(out[26:28], 1)
	binary.LittleEndian.PutUint16(out[28:30], 24)
	for row := 0; row < h; row++ {
		base := 54 + row*stride
		for x := 0; x < w; x++ {
			out[base+x*3] = b
			out[base+x*3+1] = g
			out[base+x*3+2] = r
		}
	}
	return out
}

func makeICOWithDIB(w, h int, c color.RGBA) []byte {
	xorStride := w * 4
	andStride := ((w + 31) / 32) * 4
	dibSize := 40 + xorStride*h + andStride*h
	out := make([]byte, 6+16+dibSize)
	// ICONDIR
	binary.LittleEndian.PutUint16(out[0:2], 0)
	binary.LittleEndian.PutUint16(out[2:4], 1)
	binary.LittleEndian.PutUint16(out[4:6], 1)
	// ICONDIRENTRY
	out[6] = byte(w)
	out[7] = byte(h)
	binary.LittleEndian.PutUint16(out[12:14], 32)
	binary.LittleEndian.PutUint32(out[14:18], uint32(dibSize))
	binary.LittleEndian.PutUint32(out[18:22], 22)
	// BITMAPINFOHEADER
	dib := out[22:]
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(w))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(h*2))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	for row := 0; row < h; row++ {
		base := 40 + row*xorStride
		for x := 0; x < w; x++ {
			dib[base+x*4] = c.B
			dib[base+x*4+1] = c.G
			dib[base+x*4+2] = c.R
			dib[base+x*4+3] = c.A
		}
	}
	return out
}

func makeBaselineTIFFRGB(w, h int, r, g, b byte) []byte {
	pix := make([]byte, w*h*3)
	for i := 0; i < len(pix); i += 3 {
		pix[i], pix[i+1], pix[i+2] = r, g, b
	}
	// Layout: 8-byte header | pixel data | BPS array (6 bytes) | IFD
	pixOff := uint32(8)
	bpsOff := pixOff + uint32(len(pix))
	if bpsOff%2 != 0 {
		bpsOff++
	}
	ifdOff := bpsOff + 6

	var buf bytes.Buffer
	buf.WriteString("II")
	_ = binary.Write(&buf, binary.LittleEndian, uint16(42))
	_ = binary.Write(&buf, binary.LittleEndian, ifdOff)
	buf.Write(pix)
	if buf.Len()%2 != 0 {
		buf.WriteByte(0)
	}
	_ = binary.Write(&buf, binary.LittleEndian, uint16(8))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(8))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(8))

	writeEntry := func(tag, typ uint16, cnt, val uint32) {
		_ = binary.Write(&buf, binary.LittleEndian, tag)
		_ = binary.Write(&buf, binary.LittleEndian, typ)
		_ = binary.Write(&buf, binary.LittleEndian, cnt)
		_ = binary.Write(&buf, binary.LittleEndian, val)
	}
	_ = binary.Write(&buf, binary.LittleEndian, uint16(9))
	writeEntry(256, 4, 1, uint32(w))        // ImageWidth
	writeEntry(257, 4, 1, uint32(h))        // ImageLength
	writeEntry(258, 3, 3, bpsOff)           // BitsPerSample
	writeEntry(259, 3, 1, 1)                // Compression = None
	writeEntry(262, 3, 1, 2)                // Photometric = RGB
	writeEntry(273, 4, 1, pixOff)           // StripOffsets
	writeEntry(277, 3, 1, 3)                // SamplesPerPixel
	writeEntry(278, 4, 1, uint32(h))        // RowsPerStrip
	writeEntry(279, 4, 1, uint32(len(pix))) // StripByteCounts
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	return buf.Bytes()
}

func TestDecodeFormats(t *testing.T) {
	t.Run("PNG", func(t *testing.T) {
		data := makeTestPNG(t, 24, 16, color.RGBA{R: 255, G: 80, B: 40, A: 255})
		dec, err := DecodeBytes(data, "sample.png")
		if err != nil {
			t.Fatalf("decode png: %v", err)
		}
		if dec.Width != 24 || dec.Height != 16 || dec.Format != "PNG" {
			t.Fatalf("unexpected png meta: %+v", dec)
		}
		if dec.Bitmap == nil {
			t.Fatal("expected Bitmap to be populated")
		}
		if dec.RawRGBA != nil || dec.PixelatedBitmap != nil {
			t.Fatal("expected RawRGBA and PixelatedBitmap to be lazy (nil) after DecodeBytes")
		}
		raw, err := dec.EnsureRawRGBA()
		if err != nil || raw == nil {
			t.Fatalf("EnsureRawRGBA: %v", err)
		}
		got := raw.RGBAAt(5, 5)
		if got.R != 255 || got.G != 80 || got.B != 40 || got.A != 255 {
			t.Fatalf("unexpected pixel color: %+v", got)
		}
		if pix := dec.BitmapForFrame(0, true); pix == nil || dec.PixelatedBitmap == nil {
			t.Fatal("expected BitmapForFrame(0, true) to lazily create PixelatedBitmap")
		}
		dec.DropPixelated()
		if dec.PixelatedBitmap != nil {
			t.Fatal("expected DropPixelated to release PixelatedBitmap")
		}
	})

	t.Run("JPEG_EXIF_Orientation6", func(t *testing.T) {
		// 40x20 photo with EXIF orientation 6 (90° CW) must decode upright as 20x40
		data := makeTestJPEGWithExifOrientation(t, 40, 20, 6)
		dec, err := DecodeBytes(data, "photo.jpg")
		if err != nil {
			t.Fatalf("decode jpeg: %v", err)
		}
		if dec.Format != "JPEG" || dec.Width != 20 || dec.Height != 40 {
			t.Fatalf("expected upright 20x40 JPEG, got %s %dx%d", dec.Format, dec.Width, dec.Height)
		}
	})

	t.Run("AnimatedGIF", func(t *testing.T) {
		data := makeAnimatedGIF(t)
		dec, err := DecodeBytes(data, "anim.gif")
		if err != nil {
			t.Fatalf("decode gif: %v", err)
		}
		if !dec.IsAnimated() || len(dec.Frames) != 2 || len(dec.Delays) != 2 || len(dec.FrameBitmaps) != 2 {
			t.Fatalf("expected 2 animated frames, got frames=%d delays=%d bitmaps=%d", len(dec.Frames), len(dec.Delays), len(dec.FrameBitmaps))
		}
		if len(dec.FramePixelated) != 0 {
			t.Fatalf("expected FramePixelated to be lazy initially, got len=%d", len(dec.FramePixelated))
		}
		if pix := dec.BitmapForFrame(1, true); pix == nil || len(dec.FramePixelated) != 2 || dec.FramePixelated[1] == nil {
			t.Fatal("expected lazy pixelated frame creation on demand")
		}
		dec.DropPixelated()
		if dec.FramePixelated != nil {
			t.Fatal("expected DropPixelated to clear FramePixelated")
		}
		if dec.Delays[0] != 80*time.Millisecond || dec.Delays[1] != 150*time.Millisecond {
			t.Fatalf("unexpected delays: %v", dec.Delays)
		}
		if c0 := dec.Frames[0].RGBAAt(1, 1); c0.R != 255 || c0.G != 0 {
			t.Fatalf("frame 0 expected red, got %+v", c0)
		}
		if c1 := dec.Frames[1].RGBAAt(1, 1); c1.G != 255 || c1.R != 0 {
			t.Fatalf("frame 1 expected green, got %+v", c1)
		}
	})

	t.Run("BMP", func(t *testing.T) {
		data := makeBMP24(10, 8, 12, 34, 56)
		dec, err := DecodeBytes(data, "pic.bmp")
		if err != nil {
			t.Fatalf("decode bmp: %v", err)
		}
		if dec.Format != "BMP" || dec.Width != 10 || dec.Height != 8 {
			t.Fatalf("unexpected bmp meta: %s %dx%d", dec.Format, dec.Width, dec.Height)
		}
		raw, err := dec.EnsureRawRGBA()
		if err != nil || raw == nil {
			t.Fatalf("bmp EnsureRawRGBA: %v", err)
		}
		got := raw.RGBAAt(3, 3)
		if got.R != 12 || got.G != 34 || got.B != 56 {
			t.Fatalf("unexpected bmp pixel: %+v", got)
		}
	})

	t.Run("ICO_DIB", func(t *testing.T) {
		data := makeICOWithDIB(16, 16, color.RGBA{R: 10, G: 200, B: 90, A: 255})
		dec, err := DecodeBytes(data, "app.ico")
		if err != nil {
			t.Fatalf("decode ico: %v", err)
		}
		if dec.Format != "ICO" || dec.Width != 16 || dec.Height != 16 {
			t.Fatalf("unexpected ico meta: %s %dx%d", dec.Format, dec.Width, dec.Height)
		}
		raw, err := dec.EnsureRawRGBA()
		if err != nil || raw == nil {
			t.Fatalf("ico EnsureRawRGBA: %v", err)
		}
		got := raw.RGBAAt(4, 4)
		if got.R != 10 || got.G != 200 || got.B != 90 || got.A != 255 {
			t.Fatalf("unexpected ico pixel: %+v", got)
		}
	})

	t.Run("TIFF_Baseline", func(t *testing.T) {
		data := makeBaselineTIFFRGB(12, 6, 180, 60, 240)
		dec, err := DecodeBytes(data, "scan.tiff")
		if err != nil {
			t.Fatalf("decode tiff: %v", err)
		}
		if dec.Format != "TIFF" || dec.Width != 12 || dec.Height != 6 {
			t.Fatalf("unexpected tiff meta: %s %dx%d", dec.Format, dec.Width, dec.Height)
		}
		raw, err := dec.EnsureRawRGBA()
		if err != nil || raw == nil {
			t.Fatalf("tiff EnsureRawRGBA: %v", err)
		}
		got := raw.RGBAAt(2, 2)
		if got.R != 180 || got.G != 60 || got.B != 240 {
			t.Fatalf("unexpected tiff pixel: %+v", got)
		}
	})

	t.Run("SVG_NativeVector", func(t *testing.T) {
		svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="128" height="64" viewBox="0 0 128 64"><rect x="4" y="4" width="120" height="56" rx="8" fill="#2F81F7"/></svg>`)
		dec, err := DecodeBytes(svgBytes, "diagram.svg")
		if err != nil {
			t.Fatalf("decode svg: %v", err)
		}
		if !dec.IsSVG || dec.SVG == nil || dec.Format != "SVG" || dec.Width != 128 || dec.Height != 64 {
			t.Fatalf("unexpected svg decoded: %+v", dec)
		}
	})
}

func TestNaturalSortAndNavigator(t *testing.T) {
	dir := t.TempDir()
	pngData := makeTestPNG(t, 8, 8, color.RGBA{R: 100, G: 100, B: 100, A: 255})

	names := []string{"img10.png", "img2.png", "img1.png", "IMG_20.jpg", "img_3.jpg", "notes.txt", "readme.md"}
	for _, n := range names {
		p := filepath.Join(dir, n)
		if filepath.Ext(n) == ".txt" || filepath.Ext(n) == ".md" {
			_ = os.WriteFile(p, []byte("text"), 0o644)
		} else {
			_ = os.WriteFile(p, pngData, 0o644)
		}
	}

	files, idx, err := ListSiblingImages(filepath.Join(dir, "img2.png"))
	if err != nil {
		t.Fatalf("ListSiblingImages: %v", err)
	}
	wantOrder := []string{"img1.png", "img2.png", "img10.png", "img_3.jpg", "IMG_20.jpg"}
	if len(files) != len(wantOrder) {
		t.Fatalf("expected %d image files, got %d: %v", len(wantOrder), len(files), files)
	}
	for i, w := range wantOrder {
		if filepath.Base(files[i]) != w {
			t.Fatalf("index %d: want %q, got %q (all=%v)", i, w, filepath.Base(files[i]), files)
		}
	}
	if idx != 1 {
		t.Fatalf("expected current index 1 for img2.png, got %d", idx)
	}

	nav := NewNavigator()
	cur, curIdx, total, err := nav.Open(filepath.Join(dir, "img1.png"))
	if err != nil || curIdx != 0 || total != 5 || filepath.Base(cur) != "img1.png" {
		t.Fatalf("nav.Open unexpected: cur=%q idx=%d total=%d err=%v", cur, curIdx, total, err)
	}
	// Wrap backwards from 0 -> 4
	prev, pIdx, _, ok := nav.Prev()
	if !ok || pIdx != 4 || filepath.Base(prev) != "IMG_20.jpg" {
		t.Fatalf("nav.Prev wrap failed: prev=%q idx=%d ok=%v", prev, pIdx, ok)
	}
	// Wrap forwards from 4 -> 0
	next, nIdx, _, ok := nav.Next()
	if !ok || nIdx != 0 || filepath.Base(next) != "img1.png" {
		t.Fatalf("nav.Next wrap failed: next=%q idx=%d ok=%v", next, nIdx, ok)
	}
}

func TestPreloadCachePrev2Next2AndLRUEviction(t *testing.T) {
	files := make([]string, 10)
	for i := range files {
		files[i] = filepath.Join("/virtual", "img"+itoa64(int64(i))+".png")
	}

	var mu sync.Mutex
	decodeCounts := make(map[string]int)
	var totalDecodes atomic.Int32

	cache := NewPreloadCache(7, func(path string) (*DecodedImage, error) {
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		decodeCounts[path]++
		mu.Unlock()
		totalDecodes.Add(1)
		return &DecodedImage{Path: path, Width: 100, Height: 100, Format: "PNG"}, nil
	})
	defer cache.Close()

	// Load current index 5
	if _, err := cache.Get(files[5]); err != nil {
		t.Fatalf("Get(5): %v", err)
	}
	// Trigger background preload of prev 2 (3, 4) and next 2 (6, 7)
	cache.PreloadAround(files, 5)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, ok3 := cache.Peek(files[3])
		_, ok4 := cache.Peek(files[4])
		_, ok6 := cache.Peek(files[6])
		_, ok7 := cache.Peek(files[7])
		if ok3 && ok4 && ok6 && ok7 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	for _, idx := range []int{3, 4, 5, 6, 7} {
		if _, ok := cache.Peek(files[idx]); !ok {
			t.Fatalf("expected neighbor index %d to be preloaded in cache", idx)
		}
	}

	// Verify LRU capacity never exceeds 7 even after loading all 10 files
	for _, f := range files {
		if _, err := cache.Get(f); err != nil {
			t.Fatalf("Get(%s): %v", f, err)
		}
	}
	if gotLen := cache.Len(); gotLen > 7 {
		t.Fatalf("expected bounded LRU <= 7, got %d", gotLen)
	}
}

func TestAnnotationRenderingMosaicAndClipboard(t *testing.T) {
	// Build a 100x100 checkerboard base image (high-frequency alternating red/blue 2x2 tiles)
	base := image.NewRGBA(image.Rect(0, 0, 100, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			if ((x/2)+(y/2))%2 == 0 {
				base.SetRGBA(x, y, color.RGBA{R: 240, G: 20, B: 20, A: 255})
			} else {
				base.SetRGBA(x, y, color.RGBA{R: 20, G: 20, B: 240, A: 255})
			}
		}
	}

	var stack AnnotationStack
	stack.Add(Annotation{Tool: ToolMosaic, X0: 10, Y0: 10, X1: 42, Y1: 42, MosaicBlock: 16})
	stack.Add(Annotation{Tool: ToolRect, X0: 50, Y0: 10, X1: 90, Y1: 40, Color: PaletteColors[3], StrokeWidth: 4})
	stack.Add(Annotation{Tool: ToolCircle, X0: 10, Y0: 55, X1: 45, Y1: 90, Color: PaletteColors[2], StrokeWidth: 4})
	stack.Add(Annotation{Tool: ToolArrow, X0: 55, Y0: 60, X1: 92, Y1: 92, Color: PaletteColors[0], StrokeWidth: 4})

	if stack.Len() != 4 {
		t.Fatalf("expected 4 annotations, got %d", stack.Len())
	}

	out := RenderAnnotated(base, stack.Clone())
	if out.Bounds() != base.Bounds() {
		t.Fatalf("output dimensions changed: got %v want %v", out.Bounds(), base.Bounds())
	}

	// Verify Mosaic block [10..26, 10..26] has uniform averaged color (~130, 20, 130)
	firstMosaic := out.RGBAAt(12, 12)
	secondMosaic := out.RGBAAt(22, 22)
	if firstMosaic != secondMosaic {
		t.Fatalf("expected uniform pixels inside same mosaic block, got %+v vs %+v", firstMosaic, secondMosaic)
	}
	if firstMosaic.R < 100 || firstMosaic.R > 160 || firstMosaic.B < 100 || firstMosaic.B > 160 {
		t.Fatalf("expected averaged purple mosaic color (~130,20,130), got %+v", firstMosaic)
	}

	// Verify pixel outside all annotations (2, 2) is untouched
	if untouched := out.RGBAAt(2, 2); untouched != base.RGBAAt(2, 2) {
		t.Fatalf("pixel outside annotations changed: got %+v want %+v", untouched, base.RGBAAt(2, 2))
	}

	// Verify Green Rect stroke painted along top edge (70, 10)
	rectPx := out.RGBAAt(70, 10)
	if rectPx.G < 180 {
		t.Fatalf("expected green rect stroke at (70,10), got %+v", rectPx)
	}

	// Verify Red Arrow tip painted near (88, 88)
	arrowPx := out.RGBAAt(88, 88)
	if arrowPx.R < 200 || arrowPx.B > 80 {
		t.Fatalf("expected red arrow head near (88,88), got %+v", arrowPx)
	}

	// Verify Undo
	if !stack.Undo() || stack.Len() != 3 {
		t.Fatalf("expected Undo to leave 3 items, got %d", stack.Len())
	}
	stack.Clear()
	if stack.Len() != 0 {
		t.Fatalf("expected Clear to leave 0 items, got %d", stack.Len())
	}

	// Verify CopyImageToClipboard produces valid transfer.PNG bytes
	var captured transfer.Data
	origWriter := clipboardWriteFn
	clipboardWriteFn = func(data transfer.Data) error {
		captured = data
		return nil
	}
	defer func() { clipboardWriteFn = origWriter }()

	if err := CopyImageToClipboard(out); err != nil {
		t.Fatalf("CopyImageToClipboard: %v", err)
	}
	pngBytes, err := captured.Read(transfer.PNG)
	if err != nil || len(pngBytes) < 16 {
		t.Fatalf("expected PNG clipboard bytes, err=%v len=%d", err, len(pngBytes))
	}
	if _, err := png.Decode(bytes.NewReader(pngBytes)); err != nil {
		t.Fatalf("clipboard bytes not valid PNG: %v", err)
	}
}

func TestPreloadCacheByteBudgetAndPinning(t *testing.T) {
	if DefaultPreloadCapacity != 5 {
		t.Fatalf("expected DefaultPreloadCapacity=5, got %d", DefaultPreloadCapacity)
	}
	if DefaultPreloadMaxBytes != 64<<20 {
		t.Fatalf("expected DefaultPreloadMaxBytes=64MB, got %d", DefaultPreloadMaxBytes)
	}

	// Each 2000x1250 image has EstimatedBytes = 10,000,000 (~9.5 MB).
	cache := NewPreloadCache(0, func(path string) (*DecodedImage, error) {
		return &DecodedImage{Path: path, Width: 2000, Height: 1250, Format: "PNG"}, nil
	})
	defer cache.Close()
	cache.SetMaxBytes(22 << 20) // ~22 MB budget -> holds at most 2 images

	p0 := filepath.Join("/virtual", "wall0.png")
	p1 := filepath.Join("/virtual", "wall1.png")
	p2 := filepath.Join("/virtual", "wall2.png")

	cache.Pin(p0)
	if _, err := cache.Get(p0); err != nil {
		t.Fatalf("Get(p0): %v", err)
	}
	if _, err := cache.Get(p1); err != nil {
		t.Fatalf("Get(p1): %v", err)
	}
	if _, err := cache.Get(p2); err != nil {
		t.Fatalf("Get(p2): %v", err)
	}

	// p0 is pinned so p1 must have been evicted instead of p0 to stay under 22 MB!
	if _, ok := cache.Peek(p0); !ok {
		t.Fatal("expected pinned image p0 to remain in cache")
	}
	if _, ok := cache.Peek(p1); ok {
		t.Fatal("expected non-pinned image p1 to be evicted under byte budget")
	}
	if got := cache.TotalBytes(); got > 22<<20 {
		t.Fatalf("expected TotalBytes <= 22MB, got %d", got)
	}
	if evicted := cache.TakeEvictedBytes(); evicted <= 0 {
		t.Fatalf("expected positive evicted bytes, got %d", evicted)
	}
}

func TestMiddleTruncateFilename(t *testing.T) {
	cases := []struct {
		name     string
		maxRunes int
		want     string
	}{
		{"th.jpg", 10, "th.jpg"},
		{"shot10.png", 10, "shot10.png"},
		{"wallhaven-5g6g33.webp", 10, "wallh…webp"},
		{"wallhaven-5g6g33.webp", 6, "w…webp"},
		{"4c8f123456.jpg", 7, "4c8…jpg"},
		{"game_cover_art.jpg", 7, "gam…jpg"},
		{"这是一张非常长的截图文件.png", 10, "这是一张非常…png"},
		{"very_long_filename_without_ext", 10, "very_…_ext"},
		{".hiddenlongfilename", 10, ".hidd…name"},
		{"", 10, ""},
	}
	for _, tc := range cases {
		got := MiddleTruncateFilename(tc.name, tc.maxRunes)
		if got != tc.want {
			t.Errorf("MiddleTruncateFilename(%q, %d) = %q, want %q", tc.name, tc.maxRunes, got, tc.want)
		}
		if tc.maxRunes > 0 && len([]rune(got)) > tc.maxRunes {
			t.Errorf("MiddleTruncateFilename(%q, %d) exceeded rune limit: %q (%d runes)", tc.name, tc.maxRunes, got, len([]rune(got)))
		}
	}
}

func TestThumbnailCacheAsyncDecodeAndLRUEviction(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "wide.png")
	svgPath := filepath.Join(dir, "vec.svg")
	icoPath := filepath.Join(dir, "icon.ico")
	tiffPath := filepath.Join(dir, "scan.tiff")

	if err := os.WriteFile(pngPath, makeTestPNG(t, 400, 200, color.RGBA{R: 30, G: 140, B: 240, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="120" height="80" viewBox="0 0 120 80"><rect width="120" height="80" fill="#2F81F7"/></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(icoPath, makeICOWithDIB(64, 64, color.RGBA{R: 10, G: 200, B: 80, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tiffPath, makeBaselineTIFFRGB(240, 120, 220, 90, 40), 0o644); err != nil {
		t.Fatal(err)
	}

	var readyCalls atomic.Int32
	cache := NewThumbnailCache(3, 96, 4, func() {
		readyCalls.Add(1)
	})
	defer cache.Close()

	// Request first 3 paths (PNG, SVG, TIFF) with duplicate calls to verify in-flight dedup.
	paths := []string{pngPath, svgPath, tiffPath}
	for _, p := range paths {
		if src, ok := cache.GetOrRequest(p); ok || src != nil {
			t.Fatalf("expected initial miss for %s", p)
		}
		_, _ = cache.GetOrRequest(p) // deduplicated in-flight
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		allReady := true
		for _, p := range paths {
			if _, ok := cache.Peek(p); !ok {
				allReady = false
				break
			}
		}
		if allReady {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if readyCalls.Load() < 3 {
		t.Fatalf("expected onReady callback >= 3 times, got %d", readyCalls.Load())
	}

	// Verify PNG and TIFF thumbnails are scaled <= 96px preserving 2:1 aspect ratio.
	for _, p := range []string{pngPath, tiffPath} {
		src, ok := cache.GetOrRequest(p)
		if !ok || src == nil {
			t.Fatalf("expected cached thumbnail for %s", p)
		}
		bmp, isBmp := src.(*ui.Bitmap)
		if !isBmp {
			t.Fatalf("expected *ui.Bitmap thumbnail for %s, got %T", p, src)
		}
		w, h := bmp.Size()
		if w != 96 || h != 48 {
			t.Fatalf("expected scaled 96x48 thumbnail for %s, got %dx%d", p, w, h)
		}
	}
	if src, ok := cache.GetOrRequest(svgPath); !ok {
		t.Fatal("expected cached SVG thumbnail")
	} else if _, isSVG := src.(*ui.SVG); !isSVG {
		t.Fatalf("expected *ui.SVG thumbnail, got %T", src)
	}

	// Request 4th thumbnail (ICO) -> must evict oldest entry so Len() stays <= 3.
	_, _ = cache.GetOrRequest(icoPath)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := cache.Peek(icoPath); ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := cache.Peek(icoPath); !ok {
		t.Fatal("expected ICO thumbnail to finish decoding")
	}
	if gotLen := cache.Len(); gotLen > 3 {
		t.Fatalf("expected bounded LRU <= 3, got %d", gotLen)
	}
}

func TestAnnotationRedoBlurEncodeJPEGAndDiskReload(t *testing.T) {
	base := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			if x < 32 {
				base.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
			} else {
				base.SetRGBA(x, y, color.RGBA{R: 0, G: 0, B: 255, A: 255})
			}
		}
	}

	var stack AnnotationStack
	stack.Add(Annotation{Tool: ToolBlur, X0: 16, Y0: 16, X1: 48, Y1: 48, MosaicBlock: 16})
	if !stack.Undo() || stack.Len() != 0 || !stack.CanRedo() {
		t.Fatalf("expected undo + redo available: len=%d canRedo=%v", stack.Len(), stack.CanRedo())
	}
	if !stack.Redo() || stack.Len() != 1 || stack.CanRedo() {
		t.Fatalf("expected redo to restore item: len=%d canRedo=%v", stack.Len(), stack.CanRedo())
	}

	out := RenderAnnotated(base, stack.Clone())
	boundaryPx := out.RGBAAt(32, 32)
	if boundaryPx.R < 40 || boundaryPx.B < 40 {
		t.Fatalf("expected ToolBlur to blend red/blue across boundary, got %+v", boundaryPx)
	}

	jpgBytes, err := EncodeJPEG(out, 88)
	if err != nil || len(jpgBytes) < 16 {
		t.Fatalf("EncodeJPEG failed: err=%v len=%d", err, len(jpgBytes))
	}
	if _, err := jpeg.Decode(bytes.NewReader(jpgBytes)); err != nil {
		t.Fatalf("EncodeJPEG produced invalid JPEG: %v", err)
	}

	// Verify DecodeFile does not retain rawData in RAM and ReleasePixelsWith reloads from disk.
	p := filepath.Join(t.TempDir(), "photo.png")
	if err := os.WriteFile(p, makeTestPNG(t, 24, 16, color.RGBA{R: 40, G: 180, B: 90, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	dec, err := DecodeFile(p)
	if err != nil {
		t.Fatalf("DecodeFile: %v", err)
	}
	if len(dec.rawData) != 0 {
		t.Fatalf("expected disk-backed DecodeFile to clear rawData, got len=%d", len(dec.rawData))
	}
	dec.ReleasePixels()
	raw, err := dec.EnsureRawRGBA()
	if err != nil || raw == nil || raw.RGBAAt(4, 4).G != 180 {
		t.Fatalf("expected EnsureRawRGBA to reload from disk after ReleasePixels, err=%v", err)
	}

	meta := ExtractImageMeta(p, dec)
	if meta.Width != 24 || meta.Height != 16 || meta.Format != "PNG" || meta.FileSize <= 0 {
		t.Fatalf("unexpected ExtractImageMeta: %+v", meta)
	}
}
