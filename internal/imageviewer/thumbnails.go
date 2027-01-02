package imageviewer

import (
	"container/list"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

const (
	// DefaultThumbnailCapacity bounds thumbnail cache entries so total RAM stays < ~3 MB.
	DefaultThumbnailCapacity = 120
	// DefaultThumbnailMaxSide bounds the longest thumbnail edge in pixels.
	DefaultThumbnailMaxSide = 96
	// DefaultThumbnailWorkers is the background worker pool size for async thumbnail decoding.
	DefaultThumbnailWorkers = 4
)

type thumbEntry struct {
	key    string
	src    ui.ImageSource
	failed bool
}

// ThumbnailCache is a bounded LRU thumbnail cache with a fixed background worker pool
// that decodes compact scaled thumbnails without blocking the UI thread.
type ThumbnailCache struct {
	capacity int
	maxSide  int
	decodeFn func(path string, maxSide int) (ui.ImageSource, error)
	onReady  func()

	mu       sync.Mutex
	cond     *sync.Cond
	ll       *list.List
	items    map[string]*list.Element
	inflight map[string]struct{}
	pending  []string
	closed   bool
	wg       sync.WaitGroup
}

// NewThumbnailCache creates an async lazy thumbnail cache with bounded LRU eviction
// and a fixed background worker pool.
func NewThumbnailCache(capacity, maxSide, workers int, onReady func()) *ThumbnailCache {
	return NewThumbnailCacheWithDecoder(capacity, maxSide, workers, DecodeThumbnail, onReady)
}

// NewThumbnailCacheWithDecoder creates a ThumbnailCache with a custom decode function (useful for tests).
func NewThumbnailCacheWithDecoder(
	capacity, maxSide, workers int,
	decodeFn func(path string, maxSide int) (ui.ImageSource, error),
	onReady func(),
) *ThumbnailCache {
	if capacity <= 0 {
		capacity = DefaultThumbnailCapacity
	}
	if maxSide <= 0 {
		maxSide = DefaultThumbnailMaxSide
	}
	if workers <= 0 {
		workers = DefaultThumbnailWorkers
	}
	if decodeFn == nil {
		decodeFn = DecodeThumbnail
	}
	c := &ThumbnailCache{
		capacity: capacity,
		maxSide:  maxSide,
		decodeFn: decodeFn,
		onReady:  onReady,
		ll:       list.New(),
		items:    make(map[string]*list.Element, capacity),
		inflight: make(map[string]struct{}),
	}
	c.cond = sync.NewCond(&c.mu)
	c.wg.Add(workers)
	for range workers {
		go c.workerLoop()
	}
	return c
}

func (c *ThumbnailCache) workerLoop() {
	defer c.wg.Done()
	for {
		c.mu.Lock()
		for !c.closed && len(c.pending) == 0 {
			c.cond.Wait()
		}
		if c.closed {
			c.mu.Unlock()
			return
		}
		path := c.pending[0]
		// Shift queue without retaining old string references.
		copy(c.pending, c.pending[1:])
		c.pending[len(c.pending)-1] = ""
		c.pending = c.pending[:len(c.pending)-1]
		maxSide := c.maxSide
		decodeFn := c.decodeFn
		c.mu.Unlock()

		src, err := decodeFn(path, maxSide)
		key := cacheKey(path)

		c.mu.Lock()
		delete(c.inflight, key)
		closed := c.closed
		if !closed {
			if err != nil || src == nil {
				c.putLocked(key, nil, true)
			} else {
				c.putLocked(key, src, false)
			}
		}
		cb := c.onReady
		c.mu.Unlock()

		if !closed && cb != nil {
			cb()
		}
	}
}

func (c *ThumbnailCache) putLocked(key string, src ui.ImageSource, failed bool) {
	if el, ok := c.items[key]; ok {
		ent := el.Value.(*thumbEntry)
		ent.src = src
		ent.failed = failed
		c.ll.MoveToFront(el)
		return
	}
	el := c.ll.PushFront(&thumbEntry{key: key, src: src, failed: failed})
	c.items[key] = el
	for c.ll.Len() > c.capacity {
		oldest := c.ll.Back()
		if oldest == nil {
			break
		}
		c.ll.Remove(oldest)
		ent := oldest.Value.(*thumbEntry)
		delete(c.items, ent.key)
		ent.src = nil
	}
}

// GetOrRequest returns the cached thumbnail immediately if ready; otherwise it
// enqueues an asynchronous decode (deduplicating in-flight requests) and returns (nil, false).
func (c *ThumbnailCache) GetOrRequest(path string) (src ui.ImageSource, ready bool) {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if cleaned == "" || cleaned == "." {
		return nil, false
	}
	key := cacheKey(cleaned)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, false
	}
	if el, ok := c.items[key]; ok {
		c.ll.MoveToFront(el)
		ent := el.Value.(*thumbEntry)
		if ent.failed || ent.src == nil {
			return nil, false
		}
		return ent.src, true
	}
	if _, active := c.inflight[key]; active {
		return nil, false
	}

	// Cap backlog so fast scrolling through thousands of images stays responsive.
	maxPending := max(32, c.capacity)
	if len(c.pending) >= maxPending {
		dropped := c.pending[0]
		copy(c.pending, c.pending[1:])
		c.pending[len(c.pending)-1] = ""
		c.pending = c.pending[:len(c.pending)-1]
		delete(c.inflight, cacheKey(dropped))
	}

	c.inflight[key] = struct{}{}
	c.pending = append(c.pending, cleaned)
	c.cond.Signal()
	return nil, false
}

// Peek returns a cached thumbnail without scheduling a decode.
func (c *ThumbnailCache) Peek(path string) (ui.ImageSource, bool) {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if cleaned == "" || cleaned == "." {
		return nil, false
	}
	key := cacheKey(cleaned)
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.ll.MoveToFront(el)
		ent := el.Value.(*thumbEntry)
		if ent.failed || ent.src == nil {
			return nil, false
		}
		return ent.src, true
	}
	return nil, false
}

// Len returns the number of entries currently cached.
func (c *ThumbnailCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

// Evict removes a single path from the thumbnail cache.
func (c *ThumbnailCache) Evict(path string) {
	key := cacheKey(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.ll.Remove(el)
		delete(c.items, key)
	}
}

// Clear removes all cached thumbnails and drops queued requests.
func (c *ThumbnailCache) Clear() {
	c.mu.Lock()
	c.ll.Init()
	clear(c.items)
	for _, p := range c.pending {
		delete(c.inflight, cacheKey(p))
	}
	c.pending = nil
	c.mu.Unlock()
}

// Close stops all background worker goroutines cleanly and releases cached thumbnails.
func (c *ThumbnailCache) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.ll.Init()
	clear(c.items)
	clear(c.inflight)
	c.pending = nil
	c.cond.Broadcast()
	c.mu.Unlock()
	c.wg.Wait()
}

// DecodeThumbnail decodes a compact aspect-preserving thumbnail (longest edge <= maxSide)
// using ui.DecodeBitmapScaled for fast low-memory rasters, ui.ParseSVG for SVGs,
// and DecodeBytes + box downscale for ICO/TIFF/WIC(AVIF/HEIC) fallbacks.
func DecodeThumbnail(path string, maxSide int) (ui.ImageSource, error) {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if cleaned == "" || cleaned == "." {
		return nil, ErrEmptyData
	}
	if maxSide <= 0 {
		maxSide = DefaultThumbnailMaxSide
	}
	raw, err := os.ReadFile(cleaned)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, ErrEmptyData
	}

	ext := strings.ToLower(filepath.Ext(cleaned))
	if ext == ".svg" || looksLikeSVG(raw) {
		svgDoc, parseErr := ui.ParseSVG(raw)
		if parseErr != nil {
			return nil, parseErr
		}
		return svgDoc, nil
	}

	// Fast scaled raster path for PNG/JPG/GIF (drops compressed source, keeps tiny pixels only).
	// Do NOT call bmp.ReleasePixels() on this background worker goroutine — pixels must remain
	// intact until uploaded on the main UI thread.
	if ext != ".ico" && ext != ".tif" && ext != ".tiff" && !isICOBytes(raw) && !isTIFFBytes(raw) {
		if bmp, decErr := ui.DecodeBitmapScaled(raw, maxSide); decErr == nil && bmp != nil {
			return bmp, nil
		}
	}

	// Fallback for WebP, BMP, ICO, TIFF, and Windows WIC formats (AVIF, HEIC, etc.).
	dec, decErr := DecodeBytes(raw, cleaned)
	if decErr != nil {
		return nil, decErr
	}
	defer dec.Dispose()

	if dec.IsSVG && dec.SVG != nil {
		return dec.SVG, nil
	}
	rgba, rgbaErr := dec.EnsureRawRGBA()
	if rgbaErr != nil || rgba == nil {
		return nil, ErrUnsupportedFormat
	}
	scaled := downscaleRGBA(rgba, maxSide)
	bmp := ui.NewBitmap(scaled)
	return bmp, nil
}

// downscaleRGBA shrinks src so its longest side is <= maxSide using area/box averaging.
// Images already within maxSide are returned as-is without enlargement.
func downscaleRGBA(src *image.RGBA, maxSide int) *image.RGBA {
	if src == nil || maxSide <= 0 {
		return src
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 || (sw <= maxSide && sh <= maxSide) {
		return src
	}

	dw, dh := maxSide, maxSide
	if sw >= sh {
		dh = max(1, (sh*maxSide+sw/2)/sw)
	} else {
		dw = max(1, (sw*maxSide+sh/2)/sh)
	}

	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		y0 := b.Min.Y + y*sh/dh
		y1 := b.Min.Y + max((y+1)*sh/dh, y*sh/dh+1)
		if y1 > b.Max.Y {
			y1 = b.Max.Y
		}
		for x := 0; x < dw; x++ {
			x0 := b.Min.X + x*sw/dw
			x1 := b.Min.X + max((x+1)*sw/dw, x*sw/dw+1)
			if x1 > b.Max.X {
				x1 = b.Max.X
			}
			var sr, sg, sb, sa uint64
			var cnt uint64
			for sy := y0; sy < y1; sy++ {
				rowOff := (sy - b.Min.Y) * src.Stride
				for sx := x0; sx < x1; sx++ {
					o := rowOff + (sx-b.Min.X)*4
					sr += uint64(src.Pix[o])
					sg += uint64(src.Pix[o+1])
					sb += uint64(src.Pix[o+2])
					sa += uint64(src.Pix[o+3])
					cnt++
				}
			}
			if cnt == 0 {
				continue
			}
			do := y*dst.Stride + x*4
			dst.Pix[do] = uint8((sr + cnt/2) / cnt)
			dst.Pix[do+1] = uint8((sg + cnt/2) / cnt)
			dst.Pix[do+2] = uint8((sb + cnt/2) / cnt)
			dst.Pix[do+3] = uint8((sa + cnt/2) / cnt)
		}
	}
	return dst
}

// MiddleTruncateFilename produces ImageGlass-style compact labels preserving both
// the filename prefix and extension (e.g. "wallhaven-5g6g33.webp" -> "wallh…webp"
// for maxRunes=10, "w…webp" for maxRunes=6, "th.jpg" untouched when <= maxRunes).
func MiddleTruncateFilename(name string, maxRunes int) string {
	if name == "" || maxRunes <= 0 {
		return name
	}
	runes := []rune(name)
	if len(runes) <= maxRunes {
		return name
	}
	if maxRunes == 1 {
		return "…"
	}
	if maxRunes == 2 {
		return string(runes[:1]) + "…"
	}

	ext := filepath.Ext(name)
	extNoDot := strings.TrimPrefix(ext, ".")
	extRunes := []rune(extNoDot)
	stemRunes := []rune(strings.TrimSuffix(name, ext))

	// Preserve prefix + "…" + extension (without leading dot, matching ImageGlass style)
	// whenever there is a non-empty stem and room for at least 1 prefix rune.
	if len(stemRunes) > 0 && len(extRunes) > 0 && len(extRunes) <= 6 && len(extRunes)+2 <= maxRunes {
		prefixLen := maxRunes - 1 - len(extRunes)
		if prefixLen > len(stemRunes) {
			prefixLen = len(stemRunes)
		}
		return string(stemRunes[:prefixLen]) + "…" + string(extRunes)
	}

	// Fallback for files with no extension or unusually long extensions: balanced middle ellipsis.
	headLen := maxRunes / 2
	tailLen := maxRunes - 1 - headLen
	if tailLen <= 0 {
		return string(runes[:maxRunes-1]) + "…"
	}
	return string(runes[:headLen]) + "…" + string(runes[len(runes)-tailLen:])
}
