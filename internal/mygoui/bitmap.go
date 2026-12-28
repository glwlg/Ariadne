package mygoui

import (
	"encoding/base64"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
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
	if maxSide <= 0 {
		return DecodeImageBytes(raw)
	}
	bmp, err := ui.DecodeBitmapScaled(raw, maxSide)
	if err != nil {
		return nil
	}
	return bmp
}

// DecodeImageBytes decodes encoded PNG/JPEG/GIF/WebP bytes into a MyGo GPU bitmap.
func DecodeImageBytes(raw []byte) *ui.Bitmap {
	if len(raw) == 0 {
		return nil
	}
	bmp, err := ui.DecodeBitmap(raw)
	if err != nil {
		return nil
	}
	return bmp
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

// BitmapCache is a thread-safe bounded FIFO/LRU cache for decoded GPU bitmaps.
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
	return bmp, ok
}

func (c *BitmapCache) Set(key string, bmp *ui.Bitmap) {
	if c == nil || key == "" || bmp == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.items[key]; !exists {
		if len(c.order) >= c.limit {
			evict := c.order[0]
			c.order = c.order[1:]
			delete(c.items, evict)
		}
		c.order = append(c.order, key)
	}
	c.items[key] = bmp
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
