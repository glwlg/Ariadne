package workdocsui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type officePDFResult struct {
	Supported bool
	PDFPath   string
	Loading   bool
	Error     string
}

type officeConvertFn func(ctx context.Context, kind, srcPath, dstPDFPath string) error

// officePDFConverter invokes the user's installed Microsoft Office (Word, Excel,
// PowerPoint) via COM to export high-fidelity PDFs into a bounded local cache.
// Cached PDFs render inside the built-in PDF reader with full text selection
// (including Excel cells), Ctrl+F search, smooth zoom, and native right-click
// sensitive-word tagging — without prevhost.exe focus stealing or file locking.
type officePDFConverter struct {
	mu          sync.Mutex
	cacheDir    string
	debounce    time.Duration
	supportedFn func() bool
	convertFn   officeConvertFn
	sem         chan struct{}

	ctx        context.Context
	cancel     context.CancelFunc
	desiredKey string
	inFlight   map[string]bool
	failed     map[string]string
}

func newOfficePDFConverter() *officePDFConverter {
	cacheDir := defaultOfficePDFCacheDir()
	ctx, cancel := context.WithCancel(context.Background())
	return &officePDFConverter{
		cacheDir:    cacheDir,
		debounce:    160 * time.Millisecond,
		supportedFn: officeCOMSupported,
		convertFn:   convertOfficeToPDFPlatform,
		sem:         make(chan struct{}, 1),
		ctx:         ctx,
		cancel:      cancel,
		inFlight:    make(map[string]bool),
		failed:      make(map[string]string),
	}
}

func defaultOfficePDFCacheDir() string {
	if base, err := os.UserCacheDir(); err == nil && strings.TrimSpace(base) != "" {
		return filepath.Join(base, "Fancun", "office-pdf-cache")
	}
	return filepath.Join(os.TempDir(), "fancun-office-pdf-cache")
}

func (c *officePDFConverter) Supported() bool {
	if c == nil || c.supportedFn == nil {
		return false
	}
	return c.supportedFn()
}

func (c *officePDFConverter) cachePathFor(filePath, cacheKey string) string {
	key := strings.TrimSpace(cacheKey)
	if key == "" {
		key = filepath.Clean(filePath)
	}
	sum := sha256.Sum256([]byte("v1|" + filepath.Clean(filePath) + "|" + key))
	return filepath.Join(c.cacheDir, hex.EncodeToString(sum[:12])+".pdf")
}

// EnsurePDF returns a cached PDF immediately if available, or schedules a
// debounced, single-flight conversion via the installed Office application.
func (c *officePDFConverter) EnsurePDF(filePath, cacheKey string, onDone func()) officePDFResult {
	if c == nil || !c.Supported() {
		return officePDFResult{Supported: false}
	}
	kind := officeCOMKind(filePath)
	if kind == "" {
		return officePDFResult{Supported: false}
	}

	reqKey := strings.TrimSpace(cacheKey)
	if reqKey == "" {
		reqKey = filepath.Clean(filePath)
	}
	outPath := c.cachePathFor(filePath, reqKey)

	if fi, err := os.Stat(outPath); err == nil && !fi.IsDir() && fi.Size() > 100 {
		return officePDFResult{Supported: true, PDFPath: outPath}
	}

	c.mu.Lock()
	c.desiredKey = reqKey
	if errMsg, hasErr := c.failed[reqKey]; hasErr {
		c.mu.Unlock()
		return officePDFResult{Supported: true, Error: errMsg}
	}
	if c.inFlight[reqKey] {
		c.mu.Unlock()
		return officePDFResult{Supported: true, Loading: true}
	}
	c.inFlight[reqKey] = true
	debounce := c.debounce
	parentCtx := c.ctx
	convertFn := c.convertFn
	c.mu.Unlock()

	go func() {
		defer func() {
			c.mu.Lock()
			delete(c.inFlight, reqKey)
			c.mu.Unlock()
		}()

		// Debounce rapid arrow-key navigation so intermediate Office files never spawn COM.
		if debounce > 0 {
			timer := time.NewTimer(debounce)
			select {
			case <-parentCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}

		c.mu.Lock()
		stillWanted := c.desiredKey == reqKey
		c.mu.Unlock()
		if !stillWanted {
			return
		}

		// Re-check disk cache in case another call finished while waiting.
		if fi, err := os.Stat(outPath); err == nil && !fi.IsDir() && fi.Size() > 100 {
			if onDone != nil {
				onDone()
			}
			return
		}

		// Serialize Office COM exports to avoid concurrent Word/Excel storms.
		select {
		case c.sem <- struct{}{}:
		case <-parentCtx.Done():
			return
		}
		defer func() { <-c.sem }()

		c.mu.Lock()
		stillWanted = c.desiredKey == reqKey
		c.mu.Unlock()
		if !stillWanted {
			return
		}

		if err := os.MkdirAll(c.cacheDir, 0o755); err != nil {
			c.recordError(reqKey, err.Error(), onDone)
			return
		}

		tmpOut := outPath + ".tmp.pdf"
		_ = os.Remove(tmpOut)
		runCtx, cancel := context.WithTimeout(parentCtx, 30*time.Second)
		err := convertFn(runCtx, kind, filePath, tmpOut)
		cancel()

		if err != nil {
			_ = os.Remove(tmpOut)
			if parentCtx.Err() == nil {
				c.recordError(reqKey, err.Error(), onDone)
			}
			return
		}

		fi, statErr := os.Stat(tmpOut)
		if statErr != nil || fi.Size() < 100 {
			_ = os.Remove(tmpOut)
			c.recordError(reqKey, "本机 Office 未输出有效 PDF 预览文件", onDone)
			return
		}
		if err := os.Rename(tmpOut, outPath); err != nil {
			_ = os.Remove(outPath)
			if err2 := os.Rename(tmpOut, outPath); err2 != nil {
				_ = os.Remove(tmpOut)
				c.recordError(reqKey, err2.Error(), onDone)
				return
			}
		}

		c.pruneCacheDir()
		if onDone != nil {
			onDone()
		}
	}()

	return officePDFResult{Supported: true, Loading: true}
}

func (c *officePDFConverter) recordError(reqKey, msg string, onDone func()) {
	c.mu.Lock()
	if len(c.failed) > 64 {
		c.failed = make(map[string]string)
	}
	c.failed[reqKey] = msg
	c.mu.Unlock()
	if onDone != nil {
		onDone()
	}
}

func (c *officePDFConverter) Retry(filePath, cacheKey string) {
	if c == nil {
		return
	}
	reqKey := strings.TrimSpace(cacheKey)
	if reqKey == "" {
		reqKey = filepath.Clean(filePath)
	}
	outPath := c.cachePathFor(filePath, reqKey)
	_ = os.Remove(outPath)
	c.mu.Lock()
	delete(c.failed, reqKey)
	c.mu.Unlock()
}

func (c *officePDFConverter) pruneCacheDir() {
	entries, err := os.ReadDir(c.cacheDir)
	if err != nil || len(entries) <= 100 {
		return
	}
	type pdfFile struct {
		path string
		mod  time.Time
	}
	var list []pdfFile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".pdf") {
			continue
		}
		if info, err := e.Info(); err == nil {
			list = append(list, pdfFile{
				path: filepath.Join(c.cacheDir, e.Name()),
				mod:  info.ModTime(),
			})
		}
	}
	if len(list) <= 100 {
		return
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].mod.After(list[j].mod)
	})
	for _, old := range list[80:] {
		_ = os.Remove(old.path)
	}
}

func (c *officePDFConverter) PurgeCache() {
	if c == nil || strings.TrimSpace(c.cacheDir) == "" {
		return
	}
	entries, err := os.ReadDir(c.cacheDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := strings.ToLower(e.Name())
		if strings.HasSuffix(name, ".pdf") || strings.HasSuffix(name, ".tmp.pdf") {
			_ = os.Remove(filepath.Join(c.cacheDir, e.Name()))
		}
	}
}

func (c *officePDFConverter) purgeStaleCache(maxAge time.Duration) {
	if c == nil || strings.TrimSpace(c.cacheDir) == "" {
		return
	}
	entries, err := os.ReadDir(c.cacheDir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := strings.ToLower(e.Name())
		if !strings.HasSuffix(name, ".pdf") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(c.cacheDir, e.Name()))
		}
	}
}

func (c *officePDFConverter) Close() {
	if c == nil {
		return
	}
	if c.cancel != nil {
		c.cancel()
	}
	// Safely remove temporary or stale cached PDFs (older than 24h) on close.
	c.purgeStaleCache(24 * time.Hour)
}
