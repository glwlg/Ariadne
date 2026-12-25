package fluidlauncher

import (
	"bytes"
	"encoding/base64"
	"image/color"
	"strings"
	"sync"

	"fancun/internal/contracts"

	"github.com/skip2/go-qrcode"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
)

func resultGlyph(resultType contracts.SearchResultType, iconName string) lucide.Icon {
	switch iconName {
	case "app":
		return lucide.AppWindow
	case "capture":
		return lucide.Camera
	case "clipboard":
		return lucide.Clipboard
	case "command":
		return lucide.Terminal
	case "file":
		return lucide.FileText
	case "folder":
		return lucide.FolderOpen
	case "open":
		return lucide.ExternalLink
	case "pin":
		return lucide.Pin
	case "plugin", "plugin_result", "plugin_trigger":
		return lucide.Code
	case "settings":
		return lucide.Settings
	case "workflow":
		return lucide.Workflow
	}
	switch resultType {
	case contracts.ResultApp:
		return lucide.AppWindow
	case contracts.ResultCapture:
		return lucide.Camera
	case contracts.ResultClipboard:
		return lucide.Clipboard
	case contracts.ResultCommand:
		return lucide.Terminal
	case contracts.ResultFile:
		return lucide.FileText
	case contracts.ResultPluginTrigger, contracts.ResultPluginResult:
		return lucide.Code
	case contracts.ResultSettings:
		return lucide.Settings
	case contracts.ResultWorkflow:
		return lucide.Workflow
	default:
		return lucide.FileText
	}
}

func sourceTint(resultType contracts.SearchResultType) color.NRGBA {
	switch resultType {
	case contracts.ResultClipboard:
		return colorWarning
	case contracts.ResultFile:
		return colorInfo
	case contracts.ResultWorkflow:
		return colorPrimary
	default:
		return colorMutedText
	}
}

type bitmapCache struct {
	mu      sync.Mutex
	entries map[string]*fluidui.Bitmap
	order   []string
	maxSize int
}

func newBitmapCache(maxSize int) *bitmapCache {
	if maxSize <= 0 {
		maxSize = 128
	}
	return &bitmapCache{
		entries: make(map[string]*fluidui.Bitmap, maxSize),
		order:   make([]string, 0, maxSize),
		maxSize: maxSize,
	}
}

func (c *bitmapCache) Get(key string) (*fluidui.Bitmap, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	bmp, ok := c.entries[key]
	return bmp, ok
}

func (c *bitmapCache) Clear() {
	c.mu.Lock()
	clear(c.entries)
	c.order = c.order[:0]
	c.mu.Unlock()
}

func (c *bitmapCache) Set(key string, bmp *fluidui.Bitmap) {
	if key == "" || bmp == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; exists {
		c.entries[key] = bmp
		return
	}
	if len(c.order) >= c.maxSize {
		evict := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, evict)
	}
	c.entries[key] = bmp
	c.order = append(c.order, key)
}

func decodeDataURLBitmap(dataURL string) *fluidui.Bitmap {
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
	bmp, err := fluidui.DecodeBitmap(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	return bmp
}

func encodeQRBitmap(text string) *fluidui.Bitmap {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	pngBytes, err := qrcode.Encode(trimmed, qrcode.Medium, 192)
	if err != nil || len(pngBytes) == 0 {
		return nil
	}
	bmp, err := fluidui.DecodeBitmap(bytes.NewReader(pngBytes))
	if err != nil {
		return nil
	}
	return bmp
}
