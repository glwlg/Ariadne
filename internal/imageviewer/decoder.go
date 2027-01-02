package imageviewer

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

var (
	// ErrUnsupportedFormat is returned when an image cannot be decoded by any built-in or OS codec.
	ErrUnsupportedFormat = errors.New("imageviewer: unsupported image format")
	// ErrEmptyData is returned when the input file or byte slice is empty.
	ErrEmptyData = errors.New("imageviewer: empty image data")
)

// SupportedExtensions lists all image file extensions handled by the viewer and sibling navigator.
var SupportedExtensions = []string{
	".png", ".jpg", ".jpeg", ".webp", ".avif", ".heic", ".heif",
	".gif", ".svg", ".bmp", ".ico", ".tif", ".tiff", ".jfif",
}

var supportedExtSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(SupportedExtensions))
	for _, ext := range SupportedExtensions {
		m[ext] = struct{}{}
	}
	return m
}()

// IsSupportedImage reports whether path has a supported image extension (case-insensitive).
func IsSupportedImage(path string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	if ext == "" {
		return false
	}
	_, ok := supportedExtSet[ext]
	return ok
}

// DecodedImage holds the decoded GPU bitmaps, optional lazy RGBA pixels, animated GIF/APNG
// streaming decoder/frames, or native vector SVG along with file metadata.
type DecodedImage struct {
	mu sync.Mutex

	Path            string
	Width           int
	Height          int
	FileSize        int64
	Format          string
	IsSVG           bool
	Frames          []*image.RGBA
	Delays          []time.Duration
	FrameBitmaps    []*ui.Bitmap
	FramePixelated  []*ui.Bitmap
	RawRGBA         *image.RGBA
	Bitmap          *ui.Bitmap
	PixelatedBitmap *ui.Bitmap
	SVG             *ui.SVG

	// Streaming animation state (ui.NewGIFDecoder / ui.NewAPNGDecoder) so long
	// animations play with bounded memory instead of materializing 200+ full RGBA frames.
	animDecoder   ui.VideoDecoder
	animFrameDur  time.Duration
	animFramesEst int
	isAnimated    bool

	// rawData is kept ONLY for in-memory decoded images without a disk Path.
	rawData []byte
}

// IsAnimated reports whether this image contains multiple animation frames.
func (d *DecodedImage) IsAnimated() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.isAnimated || d.animDecoder != nil || len(d.Frames) > 1
}

// IsStreamingAnimated reports whether this animated image uses a streaming decoder
// (StepAnimationFrame) rather than pre-materialized per-frame slices.
func (d *DecodedImage) IsStreamingAnimated() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.animDecoder != nil
}

// CurrentFrameDelay returns the display duration of the currently active streaming frame.
func (d *DecodedImage) CurrentFrameDelay() time.Duration {
	if d == nil {
		return 100 * time.Millisecond
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.animFrameDur >= 20*time.Millisecond {
		return d.animFrameDur
	}
	if len(d.Delays) > 0 && d.Delays[0] >= 20*time.Millisecond {
		return d.Delays[0]
	}
	return 100 * time.Millisecond
}

// StepAnimationFrame advances a streaming GIF/APNG animation by one frame, updating
// Bitmap (and PixelatedBitmap if allocated) in place with bounded memory.
// Returns the next frame's display duration and whether a frame was advanced.
func (d *DecodedImage) StepAnimationFrame() (time.Duration, bool) {
	if d == nil {
		return 0, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.animDecoder == nil {
		return 0, false
	}
	frame, err := d.animDecoder.Next()
	if errors.Is(err, io.EOF) {
		if rwErr := d.animDecoder.Rewind(); rwErr != nil {
			return 0, false
		}
		frame, err = d.animDecoder.Next()
	}
	if err != nil || frame.Image == nil {
		return 0, false
	}
	if d.Bitmap == nil {
		d.Bitmap = ui.NewBitmap(frame.Image)
	} else {
		d.Bitmap.Update(frame.Image)
	}
	if d.PixelatedBitmap != nil {
		d.PixelatedBitmap.Update(frame.Image)
	}
	dur := frame.Duration
	if dur < 20*time.Millisecond {
		dur = 100 * time.Millisecond
	}
	d.animFrameDur = dur
	return dur, true
}

// FrameCount returns the number of frames (1 for static images, N for animated images).
func (d *DecodedImage) FrameCount() int {
	if d == nil {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.Frames) > 0 {
		return len(d.Frames)
	}
	if d.animFramesEst > 0 {
		return d.animFramesEst
	}
	if d.Bitmap != nil || d.SVG != nil {
		return 1
	}
	return 0
}

// BitmapForFrame returns the smooth or pixelated GPU bitmap for the given frame index.
// Pixelated bitmaps are created lazily only when pixelated == true (zoom >= 250%).
func (d *DecodedImage) BitmapForFrame(frameIdx int, pixelated bool) *ui.Bitmap {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	if len(d.FrameBitmaps) > 0 {
		idx := frameIdx % len(d.FrameBitmaps)
		if idx < 0 {
			idx += len(d.FrameBitmaps)
		}
		if pixelated {
			if len(d.FramePixelated) < len(d.FrameBitmaps) {
				d.FramePixelated = make([]*ui.Bitmap, len(d.FrameBitmaps))
			}
			if d.FramePixelated[idx] == nil && idx < len(d.Frames) && d.Frames[idx] != nil {
				d.FramePixelated[idx] = ui.NewBitmap(d.Frames[idx]).Pixelated()
			}
			if d.FramePixelated[idx] != nil {
				return d.FramePixelated[idx]
			}
		}
		return d.FrameBitmaps[idx]
	}

	if pixelated {
		if d.PixelatedBitmap == nil {
			data := d.rawData
			if len(data) == 0 && d.Path != "" && d.animDecoder == nil {
				data, _ = os.ReadFile(d.Path)
			}
			if len(data) > 0 && d.animDecoder == nil {
				if bmp, err := ui.DecodeBitmap(data); err == nil && bmp != nil {
					d.PixelatedBitmap = bmp.Pixelated()
				}
			}
			if d.PixelatedBitmap == nil {
				if rgba, err := d.ensureRawRGBALocked(); err == nil && rgba != nil {
					d.PixelatedBitmap = ui.NewBitmap(rgba).Pixelated()
				}
			}
		}
		if d.PixelatedBitmap != nil {
			return d.PixelatedBitmap
		}
	}
	return d.Bitmap
}

// EnsureRawRGBA lazily decodes and caches full-resolution RGBA pixels only when
// needed by Mosaic annotation, Copy to Clipboard, or Save Copy.
func (d *DecodedImage) EnsureRawRGBA() (*image.RGBA, error) {
	if d == nil {
		return nil, ErrEmptyData
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ensureRawRGBALocked()
}

func (d *DecodedImage) ensureRawRGBALocked() (*image.RGBA, error) {
	if d.RawRGBA != nil {
		return d.RawRGBA, nil
	}
	if d.IsSVG {
		return nil, nil
	}
	if len(d.Frames) > 0 && d.Frames[0] != nil {
		d.RawRGBA = d.Frames[0]
		return d.RawRGBA, nil
	}
	data := d.rawData
	if len(data) == 0 && d.Path != "" {
		var err error
		data, err = os.ReadFile(d.Path)
		if err != nil {
			return nil, err
		}
	}
	if len(data) == 0 {
		return nil, ErrEmptyData
	}
	rgba, err := decodeBytesToRGBA(data, d.Path)
	if err != nil {
		return nil, err
	}
	d.RawRGBA = rgba
	return d.RawRGBA, nil
}

// DropPixelated releases lazily-created pixelated bitmaps when switching away from an image.
func (d *DecodedImage) DropPixelated() {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.PixelatedBitmap = nil
	d.FramePixelated = nil
	d.mu.Unlock()
}

// DropRawRGBA releases the lazily-created CPU RGBA buffer (compressed bytes / disk path remain intact).
func (d *DecodedImage) DropRawRGBA() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if len(d.Frames) <= 1 {
		d.RawRGBA = nil
	}
	d.mu.Unlock()
}

// ReleasePixels drops CPU pixel buffers on the main thread after GPU texture upload
// while keeping compact compressed bytes so the renderer can restore if needed.
func (d *DecodedImage) ReleasePixels() {
	if d == nil {
		return
	}
	d.mu.Lock()
	bmp := d.Bitmap
	pix := d.PixelatedBitmap
	frames := d.FrameBitmaps
	framePix := d.FramePixelated
	d.mu.Unlock()

	if d.Bitmap != nil {
		// Streaming animated bitmaps are mutated in place via Update(), so don't release.
		if d.animDecoder != nil {
			return
		}
	}
	if bmp != nil {
		if d.Path != "" {
			path := d.Path
			bmp.ReleasePixelsWith(func() (image.Image, error) {
				raw, err := os.ReadFile(path)
				if err != nil {
					return nil, err
				}
				return decodeBytesToRGBA(raw, path)
			})
		} else {
			bmp.ReleasePixels()
		}
	}
	if pix != nil {
		pix.ReleasePixels()
	}
	for _, f := range frames {
		if f != nil {
			f.ReleasePixels()
		}
	}
	for _, f := range framePix {
		if f != nil {
			f.ReleasePixels()
		}
	}
}

// Dispose releases all bitmap, frame, and compressed data references held by this image.
func (d *DecodedImage) Dispose() {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.Bitmap = nil
	d.PixelatedBitmap = nil
	d.RawRGBA = nil
	d.Frames = nil
	d.FrameBitmaps = nil
	d.FramePixelated = nil
	d.SVG = nil
	d.animDecoder = nil
	d.rawData = nil
	d.mu.Unlock()
}

// EstimatedBytes returns the approximate pixel memory footprint of this decoded image.
func (d *DecodedImage) EstimatedBytes() int64 {
	if d == nil {
		return 0
	}
	if d.IsSVG {
		return int64(len(d.rawData)) + 64*1024
	}
	w, h := int64(d.Width), int64(d.Height)
	if w <= 0 || h <= 0 {
		return 1 << 20
	}
	frames := int64(1)
	if len(d.Frames) > 1 {
		frames = int64(len(d.Frames))
	}
	est := w*h*4*frames + int64(len(d.rawData))
	if est < 4096 {
		est = 4096
	}
	return est
}

// DecodeFile reads and decodes an image file from disk.
func DecodeFile(path string) (*DecodedImage, error) {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if cleaned == "" || cleaned == "." {
		return nil, errors.New("imageviewer: empty file path")
	}
	data, err := os.ReadFile(cleaned)
	if err != nil {
		return nil, err
	}
	img, err := DecodeBytes(data, cleaned)
	if err != nil {
		return nil, err
	}
	img.mu.Lock()
	img.Path = cleaned
	img.FileSize = int64(len(data))
	// Disk-backed images never need to retain raw compressed bytes in RAM;
	// EnsureRawRGBA and pixelated fallback re-read from disk lazily.
	img.rawData = nil
	img.mu.Unlock()
	return img, nil
}

// DecodeBytes decodes raw image bytes with an optional filename/path hint for extension detection.
func DecodeBytes(data []byte, pathHint string) (*DecodedImage, error) {
	if len(data) == 0 {
		return nil, ErrEmptyData
	}
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(pathHint)))

	// 1. Native vector SVG
	if ext == ".svg" || looksLikeSVG(data) {
		svgDoc, err := ui.ParseSVG(data)
		if err != nil {
			return nil, fmt.Errorf("imageviewer: parse svg: %w", err)
		}
		sw, sh := svgDoc.Size()
		w := int(math.Round(float64(sw)))
		h := int(math.Round(float64(sh)))
		if w <= 0 {
			w = 512
		}
		if h <= 0 {
			h = 512
		}
		return &DecodedImage{
			Path:     pathHint,
			Width:    w,
			Height:   h,
			FileSize: int64(len(data)),
			Format:   "SVG",
			IsSVG:    true,
			SVG:      svgDoc,
		}, nil
	}

	// 2. GIF (streaming ui.NewGIFDecoder for large/long animations, compact path for small GIFs)
	if isGIFBytes(data) {
		if decoded, err := decodeGIF(data, pathHint); err == nil {
			return decoded, nil
		}
	}

	// 2b. Animated PNG (APNG: PNG containing an acTL animation control chunk)
	if isAPNGBytes(data) {
		if decoded, err := decodeAPNG(data, pathHint); err == nil {
			return decoded, nil
		}
	}

	// 3. ICO (multi-size Windows icon container: PNG-compressed or DIB BMP entries)
	if ext == ".ico" || isICOBytes(data) {
		if rgba, err := decodeICO(data); err == nil {
			return buildStaticDecoded(rgba, "ICO", pathHint, data), nil
		}
	}

	// 4. Baseline TIFF (pure-Go decoder for uncompressed / PackBits TIFF on all OSes;
	// complex TIFF variants fall through to WIC on Windows)
	if ext == ".tif" || ext == ".tiff" || isTIFFBytes(data) {
		if rgba, err := decodeBaselineTIFF(data); err == nil {
			return buildStaticDecoded(rgba, "TIFF", pathHint, data), nil
		}
	}

	// 5. Fast mygo/ui DecodeBitmap (PNG, JPEG with native EXIF auto-orientation, single-frame GIF up to 64MP)
	// Avoids eager RawRGBA and PixelatedBitmap copies and enables Bitmap.ReleasePixels() after GPU upload.
	if bmp, err := ui.DecodeBitmap(data); err == nil && bmp != nil {
		w, h := bmp.Size()
		normFmt := detectFormatFromHeader(data, ext)
		return &DecodedImage{
			Path:     pathHint,
			Width:    w,
			Height:   h,
			FileSize: int64(len(data)),
			Format:   normFmt,
			Bitmap:   bmp,
			rawData:  data,
		}, nil
	}

	// 5b. Scaled fallback for >64MP PNG/JPEG images that exceed ui.DecodeBitmap's 64MP guard.
	if bmp, err := ui.DecodeBitmapScaled(data, 8192); err == nil && bmp != nil {
		w, h := bmp.Size()
		normFmt := detectFormatFromHeader(data, ext)
		return &DecodedImage{
			Path:     pathHint,
			Width:    w,
			Height:   h,
			FileSize: int64(len(data)),
			Format:   normFmt,
			Bitmap:   bmp,
			rawData:  data,
		}, nil
	}

	// 5c. Go standard/x/image fallback (explicitly covers WebP & BMP dropped from mygo 1.0 DecodeBitmap).
	if img, format, err := image.Decode(bytes.NewReader(data)); err == nil && img != nil {
		rgba := ToRGBA(img)
		normFmt := normalizeFormat(format, ext)
		if normFmt == "JPEG" {
			if orient := parseJPEGExifOrientation(data); orient > 1 {
				rgba = applyOrientation(rgba, orient)
			}
		}
		return buildStaticDecoded(rgba, normFmt, pathHint, data), nil
	}

	// 6. Windows Imaging Component (WIC) native fallback (AVIF, HEIC, WebP, TIFF, RAW, etc.)
	if rgba, wicFmt, err := decodeWithWIC(data, pathHint); err == nil && rgba != nil {
		return buildStaticDecoded(rgba, normalizeFormat(wicFmt, ext), pathHint, data), nil
	}

	return nil, fmt.Errorf("%w (%s)", ErrUnsupportedFormat, ext)
}

func decodeBytesToRGBA(data []byte, pathHint string) (*image.RGBA, error) {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(pathHint)))
	if ext == ".ico" || isICOBytes(data) {
		if rgba, err := decodeICO(data); err == nil {
			return rgba, nil
		}
	}
	if ext == ".tif" || ext == ".tiff" || isTIFFBytes(data) {
		if rgba, err := decodeBaselineTIFF(data); err == nil {
			return rgba, nil
		}
	}
	if img, format, err := image.Decode(bytes.NewReader(data)); err == nil {
		rgba := ToRGBA(img)
		if normalizeFormat(format, ext) == "JPEG" {
			if orient := parseJPEGExifOrientation(data); orient > 1 {
				rgba = applyOrientation(rgba, orient)
			}
		}
		return rgba, nil
	}
	if rgba, _, err := decodeWithWIC(data, pathHint); err == nil && rgba != nil {
		return rgba, nil
	}
	return nil, fmt.Errorf("%w (%s)", ErrUnsupportedFormat, ext)
}

func detectFormatFromHeader(data []byte, ext string) string {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "PNG"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "JPEG"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "WEBP"
	case len(data) >= 2 && data[0] == 'B' && data[1] == 'M':
		return "BMP"
	case isGIFBytes(data):
		return "GIF"
	default:
		return normalizeFormat("", ext)
	}
}

func buildStaticDecoded(rgba *image.RGBA, format, path string, rawData []byte) *DecodedImage {
	b := rgba.Bounds()
	smooth := ui.NewBitmap(rgba)
	return &DecodedImage{
		Path:     path,
		Width:    b.Dx(),
		Height:   b.Dy(),
		FileSize: int64(len(rawData)),
		Format:   format,
		Bitmap:   smooth,
		rawData:  rawData,
	}
}

func normalizeFormat(format, ext string) string {
	f := strings.ToUpper(strings.TrimSpace(format))
	switch f {
	case "JPG", "JPEG", "JFIF":
		return "JPEG"
	case "TIF", "TIFF":
		return "TIFF"
	case "PNG", "GIF", "WEBP", "BMP", "ICO", "SVG", "AVIF", "HEIC", "HEIF":
		return f
	}
	switch strings.ToLower(ext) {
	case ".jpg", ".jpeg", ".jfif":
		return "JPEG"
	case ".tif", ".tiff":
		return "TIFF"
	case ".png":
		return "PNG"
	case ".webp":
		return "WEBP"
	case ".avif":
		return "AVIF"
	case ".heic":
		return "HEIC"
	case ".heif":
		return "HEIF"
	case ".gif":
		return "GIF"
	case ".bmp":
		return "BMP"
	case ".ico":
		return "ICO"
	case ".svg":
		return "SVG"
	}
	if f != "" {
		return f
	}
	return "IMAGE"
}

// ToRGBA converts any image.Image into a tight (0,0)-origin *image.RGBA copy/view.
func ToRGBA(src image.Image) *image.RGBA {
	if src == nil {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	if rgba, ok := src.(*image.RGBA); ok && b.Min.X == 0 && b.Min.Y == 0 && rgba.Stride == w*4 {
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		copy(dst.Pix, rgba.Pix)
		return dst
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

func looksLikeSVG(data []byte) bool {
	head := data
	if len(head) > 1024 {
		head = head[:1024]
	}
	s := strings.TrimSpace(strings.TrimPrefix(string(head), "\xef\xbb\xbf"))
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "<svg") {
		return true
	}
	return strings.HasPrefix(lower, "<?xml") && strings.Contains(lower, "<svg")
}

func isGIFBytes(data []byte) bool {
	return len(data) >= 6 && (bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")))
}

// isAPNGBytes reports whether PNG data contains an acTL chunk before the first IDAT chunk.
func isAPNGBytes(data []byte) bool {
	if len(data) < 33 || !bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return false
	}
	pos := 8
	for pos+12 <= len(data) {
		chunkLen := int(binary.BigEndian.Uint32(data[pos : pos+4]))
		chunkType := string(data[pos+4 : pos+8])
		if chunkType == "acTL" {
			return true
		}
		if chunkType == "IDAT" || chunkType == "IEND" {
			return false
		}
		if chunkLen < 0 || pos+12+chunkLen > len(data) {
			return false
		}
		pos += 12 + chunkLen
	}
	return false
}

func decodeAPNG(data []byte, pathHint string) (*DecodedImage, error) {
	dec, err := ui.NewAPNGDecoder(data)
	if err != nil {
		return nil, err
	}
	first, err := dec.Next()
	if err != nil || first.Image == nil {
		return nil, errors.New("imageviewer: empty apng")
	}
	// Probe if there is a second frame to distinguish animated vs single-frame PNG.
	_, err2 := dec.Next()
	if errors.Is(err2, io.EOF) {
		return nil, errors.New("imageviewer: static png")
	}
	if err := dec.Rewind(); err != nil {
		return nil, err
	}
	first, err = dec.Next()
	if err != nil || first.Image == nil {
		return nil, err
	}
	b := first.Image.Bounds()
	dur := first.Duration
	if dur < 20*time.Millisecond {
		dur = 100 * time.Millisecond
	}
	return &DecodedImage{
		Path:          pathHint,
		Width:         b.Dx(),
		Height:        b.Dy(),
		FileSize:      int64(len(data)),
		Format:        "APNG",
		Bitmap:        ui.NewBitmap(first.Image),
		animDecoder:   dec,
		animFrameDur:  dur,
		animFramesEst: 2,
		isAnimated:    true,
		rawData:       data,
	}, nil
}

// maxMaterializedGIFBytes caps total RGBA memory for eager frame materialization (8 MB).
// Larger or longer GIFs (e.g., 200+ frames) automatically use mygo's streaming ui.NewGIFDecoder
// so memory stays bounded to a single reusable GPU texture instead of OOMing.
const (
	maxMaterializedGIFFrames = 16
	maxMaterializedGIFBytes  = 8 << 20
)

func decodeGIF(data []byte, pathHint string) (*DecodedImage, error) {
	// Peek GIF config first to avoid eagerly decoding 200+ frames into RGBA buffers.
	cfg, err := gif.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, errors.New("imageviewer: invalid gif header")
	}
	// Try streaming ui.NewGIFDecoder when file size or pixel dimensions indicate a multi-frame
	// animation that would exceed our bounded eager-frame budget.
	frameBytes := int64(cfg.Width) * int64(cfg.Height) * 4
	if frameBytes > maxMaterializedGIFBytes/4 || len(data) > 512*1024 {
		if streamed, sErr := decodeGIFStreaming(data, pathHint); sErr == nil {
			return streamed, nil
		}
	}

	g, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		return decodeGIFStreaming(data, pathHint)
	}
	if len(g.Image) == 0 {
		return nil, errors.New("imageviewer: empty gif")
	}

	// Single-frame static GIFs can use DecodeBitmap for ReleasePixels support and minimal RAM.
	if len(g.Image) == 1 {
		if bmp, bmpErr := ui.DecodeBitmap(data); bmpErr == nil && bmp != nil {
			bw, bh := bmp.Size()
			return &DecodedImage{
				Path:     pathHint,
				Width:    bw,
				Height:   bh,
				FileSize: int64(len(data)),
				Format:   "GIF",
				Bitmap:   bmp,
				rawData:  data,
			}, nil
		}
	}

	w, h := g.Config.Width, g.Config.Height
	if w <= 0 || h <= 0 {
		b := g.Image[0].Bounds()
		w, h = b.Dx(), b.Dy()
	}
	if w <= 0 || h <= 0 {
		return nil, errors.New("imageviewer: invalid gif dimensions")
	}

	// Stream any GIF with >16 frames or >8MB total RGBA footprint via ui.NewGIFDecoder.
	if len(g.Image) > maxMaterializedGIFFrames || int64(w)*int64(h)*4*int64(len(g.Image)) > maxMaterializedGIFBytes {
		if streamed, sErr := decodeGIFStreaming(data, pathHint); sErr == nil {
			streamed.animFramesEst = len(g.Image)
			return streamed, nil
		}
	}

	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	frames := make([]*image.RGBA, 0, len(g.Image))
	delays := make([]time.Duration, 0, len(g.Image))

	for i, palImg := range g.Image {
		var prev *image.RGBA
		disposal := byte(gif.DisposalNone)
		if i < len(g.Disposal) {
			disposal = g.Disposal[i]
		}
		if disposal == gif.DisposalPrevious {
			prev = cloneRGBA(canvas)
		}

		frameRect := palImg.Bounds()
		draw.Draw(canvas, frameRect, palImg, frameRect.Min, draw.Over)

		snap := cloneRGBA(canvas)
		frames = append(frames, snap)

		delayCs := 10
		if i < len(g.Delay) {
			delayCs = g.Delay[i]
		}
		if delayCs <= 1 {
			delayCs = 10 // standard browser/viewer fallback for 0/10ms GIF frames
		}
		delays = append(delays, time.Duration(delayCs)*10*time.Millisecond)

		switch disposal {
		case gif.DisposalBackground:
			draw.Draw(canvas, frameRect, image.Transparent, image.Point{}, draw.Src)
		case gif.DisposalPrevious:
			if prev != nil {
				copy(canvas.Pix, prev.Pix)
			}
		}
	}

	first := frames[0]
	res := &DecodedImage{
		Path:     pathHint,
		Width:    w,
		Height:   h,
		FileSize: int64(len(data)),
		Format:   "GIF",
		Frames:   frames,
		Delays:   delays,
		RawRGBA:  first,
		Bitmap:   ui.NewBitmap(first),
		rawData:  data,
	}
	if len(frames) > 1 {
		res.isAnimated = true
		res.animFramesEst = len(frames)
		res.FrameBitmaps = make([]*ui.Bitmap, len(frames))
		res.FrameBitmaps[0] = res.Bitmap
		for i := 1; i < len(frames); i++ {
			res.FrameBitmaps[i] = ui.NewBitmap(frames[i])
		}
	}
	return res, nil
}

func decodeGIFStreaming(data []byte, pathHint string) (*DecodedImage, error) {
	dec, err := ui.NewGIFDecoder(data)
	if err != nil {
		return nil, err
	}
	first, err := dec.Next()
	if err != nil || first.Image == nil {
		return nil, errors.New("imageviewer: empty gif stream")
	}
	b := first.Image.Bounds()
	w, h := b.Dx(), b.Dy()
	// Check if there is at least a second frame.
	_, err2 := dec.Next()
	if errors.Is(err2, io.EOF) {
		return &DecodedImage{
			Path:     pathHint,
			Width:    w,
			Height:   h,
			FileSize: int64(len(data)),
			Format:   "GIF",
			Bitmap:   ui.NewBitmap(first.Image),
			rawData:  data,
		}, nil
	}
	if err := dec.Rewind(); err != nil {
		return nil, err
	}
	first, err = dec.Next()
	if err != nil || first.Image == nil {
		return nil, err
	}
	dur := first.Duration
	if dur < 20*time.Millisecond {
		dur = 100 * time.Millisecond
	}
	return &DecodedImage{
		Path:          pathHint,
		Width:         w,
		Height:        h,
		FileSize:      int64(len(data)),
		Format:        "GIF",
		Bitmap:        ui.NewBitmap(first.Image),
		animDecoder:   dec,
		animFrameDur:  dur,
		animFramesEst: 2,
		isAnimated:    true,
		rawData:       data,
	}, nil
}

func cloneRGBA(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(src.Rect)
	copy(dst.Pix, src.Pix)
	return dst
}

func isICOBytes(data []byte) bool {
	if len(data) < 22 {
		return false
	}
	reserved := binary.LittleEndian.Uint16(data[0:2])
	typ := binary.LittleEndian.Uint16(data[2:4])
	count := binary.LittleEndian.Uint16(data[4:6])
	return reserved == 0 && (typ == 1 || typ == 2) && count > 0 && len(data) >= 6+int(count)*16
}

func decodeICO(data []byte) (*image.RGBA, error) {
	if !isICOBytes(data) {
		return nil, errors.New("imageviewer: invalid ico header")
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	bestScore := -1
	var bestChunk []byte
	var bestW, bestH int

	for i := 0; i < count; i++ {
		off := 6 + i*16
		w := int(data[off])
		h := int(data[off+1])
		if w == 0 {
			w = 256
		}
		if h == 0 {
			h = 256
		}
		bpp := int(binary.LittleEndian.Uint16(data[off+6 : off+8]))
		size := int(binary.LittleEndian.Uint32(data[off+8 : off+12]))
		imgOff := int(binary.LittleEndian.Uint32(data[off+12 : off+16]))
		if size <= 0 || imgOff < 0 || imgOff+size > len(data) {
			continue
		}
		score := w*h*64 + bpp
		if score > bestScore {
			bestScore = score
			bestChunk = data[imgOff : imgOff+size]
			bestW, bestH = w, h
		}
	}
	if len(bestChunk) == 0 {
		return nil, errors.New("imageviewer: no valid ico entries")
	}
	// PNG-encoded ICO entry (Windows Vista+ standard for 256x256 icons)
	if len(bestChunk) >= 8 && bytes.Equal(bestChunk[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		img, err := png.Decode(bytes.NewReader(bestChunk))
		if err != nil {
			return nil, err
		}
		return ToRGBA(img), nil
	}
	return decodeICODIB(bestChunk, bestW, bestH)
}

func decodeICODIB(dib []byte, entryW, entryH int) (*image.RGBA, error) {
	if len(dib) < 40 {
		return nil, errors.New("imageviewer: truncated ico dib")
	}
	hdrSize := int(binary.LittleEndian.Uint32(dib[0:4]))
	if hdrSize < 40 || hdrSize > len(dib) {
		return nil, errors.New("imageviewer: unsupported ico dib header")
	}
	w := int(int32(binary.LittleEndian.Uint32(dib[4:8])))
	rawH := int(int32(binary.LittleEndian.Uint32(dib[8:12])))
	bpp := int(binary.LittleEndian.Uint16(dib[14:16]))
	compression := binary.LittleEndian.Uint32(dib[16:20])
	colorsUsed := int(binary.LittleEndian.Uint32(dib[32:36]))

	if compression != 0 {
		return nil, errors.New("imageviewer: compressed ico dib unsupported")
	}
	topDown := rawH < 0
	if rawH < 0 {
		rawH = -rawH
	}
	h := rawH / 2
	if w <= 0 {
		w = entryW
	}
	if h <= 0 {
		h = entryH
	}
	if w <= 0 || h <= 0 || w > 4096 || h > 4096 {
		return nil, errors.New("imageviewer: invalid ico dimensions")
	}

	var palette []color.RGBA
	palStart := hdrSize
	if bpp <= 8 {
		n := colorsUsed
		if n == 0 {
			n = 1 << bpp
		}
		if palStart+n*4 > len(dib) {
			return nil, errors.New("imageviewer: truncated ico palette")
		}
		palette = make([]color.RGBA, n)
		for i := 0; i < n; i++ {
			o := palStart + i*4
			palette[i] = color.RGBA{R: dib[o+2], G: dib[o+1], B: dib[o], A: 255}
		}
		palStart += n * 4
	}

	xorStride := ((w*bpp + 31) / 32) * 4
	andStride := ((w + 31) / 32) * 4
	xorEnd := palStart + xorStride*h
	if xorEnd > len(dib) {
		return nil, errors.New("imageviewer: truncated ico xor pixels")
	}
	hasAND := xorEnd+andStride*h <= len(dib)
	out := image.NewRGBA(image.Rect(0, 0, w, h))

	hasNonZeroAlpha := false
	for row := 0; row < h; row++ {
		y := h - 1 - row
		if topDown {
			y = row
		}
		rowData := dib[palStart+row*xorStride : palStart+(row+1)*xorStride]
		var andRow []byte
		if hasAND {
			andRow = dib[xorEnd+row*andStride : xorEnd+(row+1)*andStride]
		}
		for x := 0; x < w; x++ {
			var r, g, b, a uint8
			a = 255
			switch bpp {
			case 32:
				o := x * 4
				b, g, r, a = rowData[o], rowData[o+1], rowData[o+2], rowData[o+3]
				if a != 0 {
					hasNonZeroAlpha = true
				}
			case 24:
				o := x * 3
				b, g, r = rowData[o], rowData[o+1], rowData[o+2]
			case 8:
				idx := int(rowData[x])
				if idx < len(palette) {
					c := palette[idx]
					r, g, b = c.R, c.G, c.B
				}
			case 4:
				v := rowData[x/2]
				var idx int
				if x%2 == 0 {
					idx = int(v >> 4)
				} else {
					idx = int(v & 0x0f)
				}
				if idx < len(palette) {
					c := palette[idx]
					r, g, b = c.R, c.G, c.B
				}
			case 1:
				bit := (rowData[x/8] >> uint(7-(x%8))) & 1
				if int(bit) < len(palette) {
					c := palette[bit]
					r, g, b = c.R, c.G, c.B
				}
			default:
				return nil, fmt.Errorf("imageviewer: unsupported ico bpp %d", bpp)
			}

			if bpp != 32 && len(andRow) > 0 {
				masked := (andRow[x/8] >> uint(7-(x%8))) & 1
				if masked == 1 {
					a = 0
				}
			}
			// Premultiply for *image.RGBA
			if a == 0 {
				r, g, b = 0, 0, 0
			} else if a < 255 {
				r = uint8((uint16(r)*uint16(a) + 127) / 255)
				g = uint8((uint16(g)*uint16(a) + 127) / 255)
				b = uint8((uint16(b)*uint16(a) + 127) / 255)
			}
			out.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: a})
		}
	}

	// Legacy 32-bit ICOs sometimes leave all alpha bytes 0 and rely on the AND mask.
	if bpp == 32 && !hasNonZeroAlpha && hasAND {
		for row := 0; row < h; row++ {
			y := h - 1 - row
			if topDown {
				y = row
			}
			rowData := dib[palStart+row*xorStride : palStart+(row+1)*xorStride]
			andRow := dib[xorEnd+row*andStride : xorEnd+(row+1)*andStride]
			for x := 0; x < w; x++ {
				masked := (andRow[x/8] >> uint(7-(x%8))) & 1
				if masked == 1 {
					out.SetRGBA(x, y, color.RGBA{})
				} else {
					o := x * 4
					out.SetRGBA(x, y, color.RGBA{R: rowData[o+2], G: rowData[o+1], B: rowData[o], A: 255})
				}
			}
		}
	}
	return out, nil
}

func isTIFFBytes(data []byte) bool {
	if len(data) < 8 {
		return false
	}
	return (data[0] == 'I' && data[1] == 'I' && data[2] == 42 && data[3] == 0) ||
		(data[0] == 'M' && data[1] == 'M' && data[2] == 0 && data[3] == 42)
}

// decodeBaselineTIFF decodes uncompressed or PackBits baseline TIFF images (RGB, RGBA, Grayscale, Palette).
// Compressed variants (LZW, Deflate, JPEG-in-TIFF) fall back to Windows WIC automatically.
func decodeBaselineTIFF(data []byte) (*image.RGBA, error) {
	if !isTIFFBytes(data) {
		return nil, errors.New("imageviewer: invalid tiff header")
	}
	var bo binary.ByteOrder
	if data[0] == 'I' {
		bo = binary.LittleEndian
	} else {
		bo = binary.BigEndian
	}
	ifdOff := int(bo.Uint32(data[4:8]))
	if ifdOff < 8 || ifdOff+2 > len(data) {
		return nil, errors.New("imageviewer: invalid tiff ifd")
	}
	numEntries := int(bo.Uint16(data[ifdOff : ifdOff+2]))
	if ifdOff+2+numEntries*12 > len(data) {
		return nil, errors.New("imageviewer: truncated tiff ifd")
	}

	readInts := func(typ uint16, count uint32, valOff int) []uint32 {
		out := make([]uint32, 0, count)
		var elemSize int
		switch typ {
		case 1:
			elemSize = 1
		case 3:
			elemSize = 2
		case 4:
			elemSize = 4
		default:
			return nil
		}
		total := int(count) * elemSize
		start := valOff
		if total > 4 {
			if valOff+4 > len(data) {
				return nil
			}
			start = int(bo.Uint32(data[valOff : valOff+4]))
		}
		if start < 0 || start+total > len(data) {
			return nil
		}
		for i := 0; i < int(count); i++ {
			o := start + i*elemSize
			switch typ {
			case 1:
				out = append(out, uint32(data[o]))
			case 3:
				out = append(out, uint32(bo.Uint16(data[o:o+2])))
			case 4:
				out = append(out, bo.Uint32(data[o:o+4]))
			}
		}
		return out
	}

	var (
		width, height   int
		compression     uint32 = 1
		photometric     uint32 = 2
		samplesPerPixel        = 1
		rowsPerStrip           = 0
		bitsPerSample   []uint32
		stripOffsets    []uint32
		stripByteCounts []uint32
		colorMap        []uint32
	)

	for i := 0; i < numEntries; i++ {
		e := ifdOff + 2 + i*12
		tag := bo.Uint16(data[e : e+2])
		typ := bo.Uint16(data[e+2 : e+4])
		cnt := bo.Uint32(data[e+4 : e+8])
		vals := readInts(typ, cnt, e+8)
		if len(vals) == 0 {
			continue
		}
		switch tag {
		case 256: // ImageWidth
			width = int(vals[0])
		case 257: // ImageLength
			height = int(vals[0])
		case 258: // BitsPerSample
			bitsPerSample = vals
		case 259: // Compression
			compression = vals[0]
		case 262: // PhotometricInterpretation
			photometric = vals[0]
		case 273: // StripOffsets
			stripOffsets = vals
		case 277: // SamplesPerPixel
			samplesPerPixel = int(vals[0])
		case 278: // RowsPerStrip
			rowsPerStrip = int(vals[0])
		case 279: // StripByteCounts
			stripByteCounts = vals
		case 320: // ColorMap
			colorMap = vals
		}
	}

	if width <= 0 || height <= 0 || len(stripOffsets) == 0 {
		return nil, errors.New("imageviewer: incomplete tiff metadata")
	}
	if compression != 1 && compression != 32773 {
		return nil, fmt.Errorf("imageviewer: tiff compression %d requires OS codec", compression)
	}
	if len(bitsPerSample) > 0 && bitsPerSample[0] != 8 {
		return nil, fmt.Errorf("imageviewer: tiff bits %d requires OS codec", bitsPerSample[0])
	}
	if rowsPerStrip <= 0 {
		rowsPerStrip = height
	}
	if samplesPerPixel <= 0 {
		samplesPerPixel = 1
	}

	out := image.NewRGBA(image.Rect(0, 0, width, height))
	rowBytes := width * samplesPerPixel
	y := 0
	for sIdx, off32 := range stripOffsets {
		if y >= height {
			break
		}
		off := int(off32)
		if off < 0 || off >= len(data) {
			return nil, errors.New("imageviewer: invalid tiff strip offset")
		}
		end := len(data)
		if sIdx < len(stripByteCounts) {
			c := int(stripByteCounts[sIdx])
			if off+c <= len(data) {
				end = off + c
			}
		}
		strip := data[off:end]
		if compression == 32773 {
			strip = decodePackBits(strip)
		}
		stripRows := min(rowsPerStrip, height-y)
		for sr := 0; sr < stripRows; sr++ {
			base := sr * rowBytes
			if base+rowBytes > len(strip) {
				break
			}
			row := strip[base : base+rowBytes]
			for x := 0; x < width; x++ {
				var r, g, b, a uint8
				a = 255
				switch photometric {
				case 0: // WhiteIsZero
					v := 255 - row[x*samplesPerPixel]
					r, g, b = v, v, v
				case 1: // BlackIsZero
					v := row[x*samplesPerPixel]
					r, g, b = v, v, v
				case 2: // RGB
					o := x * samplesPerPixel
					if samplesPerPixel >= 3 {
						r, g, b = row[o], row[o+1], row[o+2]
						if samplesPerPixel >= 4 {
							a = row[o+3]
						}
					}
				case 3: // Palette
					idx := int(row[x*samplesPerPixel])
					n := len(colorMap) / 3
					if idx < n {
						r = uint8(colorMap[idx] >> 8)
						g = uint8(colorMap[n+idx] >> 8)
						b = uint8(colorMap[2*n+idx] >> 8)
					}
				default:
					return nil, fmt.Errorf("imageviewer: tiff photometric %d unsupported", photometric)
				}
				if a < 255 {
					r = uint8((uint16(r)*uint16(a) + 127) / 255)
					g = uint8((uint16(g)*uint16(a) + 127) / 255)
					b = uint8((uint16(b)*uint16(a) + 127) / 255)
				}
				out.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: a})
			}
			y++
		}
	}
	return out, nil
}

func decodePackBits(src []byte) []byte {
	out := make([]byte, 0, len(src)*2)
	for i := 0; i < len(src); {
		n := int(int8(src[i]))
		i++
		if n >= 0 {
			cnt := n + 1
			if i+cnt > len(src) {
				cnt = len(src) - i
			}
			out = append(out, src[i:i+cnt]...)
			i += cnt
		} else if n != -128 {
			cnt := 1 - n
			if i >= len(src) {
				break
			}
			b := src[i]
			i++
			for k := 0; k < cnt; k++ {
				out = append(out, b)
			}
		}
	}
	return out
}

// parseJPEGExifOrientation returns EXIF orientation (1..8) from JPEG bytes, or 0 if absent.
func parseJPEGExifOrientation(jpg []byte) int {
	if len(jpg) < 4 || jpg[0] != 0xff || jpg[1] != 0xd8 {
		return 0
	}
	for i := 2; i+4 <= len(jpg); {
		if jpg[i] != 0xff {
			return 0
		}
		marker := jpg[i+1]
		size := int(binary.BigEndian.Uint16(jpg[i+2 : i+4]))
		if marker == 0xda || size < 2 || i+2+size > len(jpg) {
			return 0
		}
		seg := jpg[i+4 : i+2+size]
		if marker == 0xe1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			t := seg[6:]
			var bo binary.ByteOrder
			switch string(t[:2]) {
			case "II":
				bo = binary.LittleEndian
			case "MM":
				bo = binary.BigEndian
			default:
				return 0
			}
			ifd := int(bo.Uint32(t[4:8]))
			if ifd < 8 || ifd+2 > len(t) {
				return 0
			}
			n := int(bo.Uint16(t[ifd : ifd+2]))
			for e := ifd + 2; e+12 <= len(t) && n > 0; e, n = e+12, n-1 {
				if bo.Uint16(t[e:e+2]) == 0x0112 && bo.Uint16(t[e+2:e+4]) == 3 {
					o := int(bo.Uint16(t[e+8 : e+10]))
					if o >= 1 && o <= 8 {
						return o
					}
					return 0
				}
			}
		}
		i += 2 + size
	}
	return 0
}

func applyOrientation(src *image.RGBA, o int) *image.RGBA {
	if o <= 1 || o > 8 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			var sx, sy int
			switch o {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			default:
				sx, sy = x, y
			}
			sOff := sy*src.Stride + sx*4
			dOff := y*dst.Stride + x*4
			copy(dst.Pix[dOff:dOff+4], src.Pix[sOff:sOff+4])
		}
	}
	return dst
}
