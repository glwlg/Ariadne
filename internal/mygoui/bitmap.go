package mygoui

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// DecodeDataURLBitmap decodes a base64 data:image/... URL into a MyGo GPU bitmap.
func DecodeDataURLBitmap(dataURL string) *ui.Bitmap {
	raw := decodeDataURLBytes(dataURL)
	if len(raw) == 0 {
		return nil
	}
	return DecodeImageBytes(raw)
}

// DecodeDataURLScaled decodes a base64 data:image/... URL scaled so neither side exceeds maxSide.
func DecodeDataURLScaled(dataURL string, maxSide int) *ui.Bitmap {
	raw := decodeDataURLBytes(dataURL)
	if len(raw) == 0 {
		return nil
	}
	return DecodeImageScaled(raw, maxSide)
}

// DecodeImageBytes decodes PNG/JPEG/GIF/WebP/BMP bytes into a MyGo GPU bitmap.
// In mygo 1.0, ui.DecodeBitmap supports PNG/JPEG/GIF (up to 64MP), so we fall back
// to Go's image.Decode (covering WebP & BMP) and strip-scaled decoding for >64MP photos.
func DecodeImageBytes(raw []byte) *ui.Bitmap {
	if len(raw) == 0 {
		return nil
	}
	if bmp, err := ui.DecodeBitmap(raw); err == nil && bmp != nil {
		return bmp
	}
	if img, _, err := image.Decode(bytes.NewReader(raw)); err == nil && img != nil {
		return ui.NewBitmap(toRGBA(img))
	}
	if bmp, err := ui.DecodeBitmapScaled(raw, 8192); err == nil && bmp != nil {
		return bmp
	}
	return nil
}

// DecodeImageScaled decodes PNG/JPEG/GIF/WebP/BMP bytes scaled so neither side exceeds maxSide.
func DecodeImageScaled(raw []byte, maxSide int) *ui.Bitmap {
	if len(raw) == 0 {
		return nil
	}
	if maxSide <= 0 {
		return DecodeImageBytes(raw)
	}
	if bmp, err := ui.DecodeBitmapScaled(raw, maxSide); err == nil && bmp != nil {
		return bmp
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil || img == nil {
		return nil
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	if w <= maxSide && h <= maxSide {
		return ui.NewBitmap(toRGBA(img))
	}
	var dstW, dstH int
	if w >= h {
		dstW = maxSide
		dstH = max(1, h*maxSide/w)
	} else {
		dstH = maxSide
		dstW = max(1, w*maxSide/h)
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	return ui.NewBitmap(dst)
}

func toRGBA(img image.Image) *image.RGBA {
	if rgba, ok := img.(*image.RGBA); ok && rgba.Bounds().Min == (image.Point{}) {
		return rgba
	}
	b := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	return dst
}

func decodeDataURLBytes(dataURL string) []byte {
	trimmed := strings.TrimSpace(dataURL)
	if !strings.HasPrefix(trimmed, "data:image/") {
		return nil
	}
	comma := strings.IndexByte(trimmed, ',')
	if comma <= 0 || comma >= len(trimmed)-1 {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(trimmed[comma+1:])
	if err != nil || len(raw) == 0 {
		return nil
	}
	return raw
}

// BitmapCache is a thread-safe bounded LRU cache for decoded GPU bitmaps.
type BitmapCache struct {
	mu    sync.Mutex
	limit int
	order []string
	items map[string]*ui.Bitmap
}

func NewBitmapCache(limit int) *BitmapCache {
	if limit <= 0 {
		limit = 16
	}
	return &BitmapCache{
		limit: limit,
		items: make(map[string]*ui.Bitmap, limit),
	}
}

func (c *BitmapCache) Get(key string) (*ui.Bitmap, bool) {
	if c == nil || key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	bmp, ok := c.items[key]
	if ok {
		c.touchLocked(key)
	}
	return bmp, ok
}

func (c *BitmapCache) Set(key string, bmp *ui.Bitmap) {
	if c == nil || key == "" || bmp == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.items[key]; exists {
		c.items[key] = bmp
		c.touchLocked(key)
		return
	}
	if len(c.order) >= c.limit {
		evict := c.order[0]
		c.order = c.order[1:]
		delete(c.items, evict)
	}
	c.order = append(c.order, key)
	c.items[key] = bmp
}

func (c *BitmapCache) Delete(key string) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[key]; !ok {
		return
	}
	delete(c.items, key)
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}

func (c *BitmapCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.order = nil
	c.items = make(map[string]*ui.Bitmap, c.limit)
	c.mu.Unlock()
}

func (c *BitmapCache) touchLocked(key string) {
	n := len(c.order)
	if n <= 1 || c.order[n-1] == key {
		return
	}
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			c.order = append(c.order, key)
			return
		}
	}
}
