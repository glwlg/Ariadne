package imageviewer

import (
	"container/list"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
)

// NaturalLess compares two strings in natural order (e.g., "img2.png" < "img10.png"),
// comparing ASCII letters case-insensitively with exact-case tie-breaking.
func NaturalLess(a, b string) bool {
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		ca, cb := a[ia], b[ib]
		da := isASCIIDigit(ca)
		db := isASCIIDigit(cb)
		if da && db {
			ea := ia
			for ea < len(a) && isASCIIDigit(a[ea]) {
				ea++
			}
			eb := ib
			for eb < len(b) && isASCIIDigit(b[eb]) {
				eb++
			}
			numA := trimLeadingZeros(a[ia:ea])
			numB := trimLeadingZeros(b[ib:eb])
			if len(numA) != len(numB) {
				return len(numA) < len(numB)
			}
			if numA != numB {
				return numA < numB
			}
			// Equal numeric value: prefer fewer leading zeros, then continue
			if (ea - ia) != (eb - ib) {
				return (ea - ia) < (eb - ib)
			}
			ia, ib = ea, eb
			continue
		}
		la := toLowerASCII(ca)
		lb := toLowerASCII(cb)
		if la != lb {
			return la < lb
		}
		ia++
		ib++
	}
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func toLowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func trimLeadingZeros(s string) string {
	i := 0
	for i < len(s)-1 && s[i] == '0' {
		i++
	}
	return s[i:]
}

// ListSiblingImages returns all supported image files in the directory containing path,
// sorted naturally by filename, along with the index of path (-1 if not found).
func ListSiblingImages(path string) (files []string, currentIndex int, err error) {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if cleaned == "" || cleaned == "." {
		return nil, -1, nil
	}
	dir := filepath.Dir(cleaned)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, -1, err
	}

	files = make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !IsSupportedImage(name) {
			continue
		}
		files = append(files, filepath.Join(dir, name))
	}

	sort.Slice(files, func(i, j int) bool {
		return NaturalLess(filepath.Base(files[i]), filepath.Base(files[j]))
	})

	currentIndex = -1
	targetBase := filepath.Base(cleaned)
	for i, f := range files {
		if samePath(f, cleaned) || sameFilename(filepath.Base(f), targetBase) {
			currentIndex = i
			break
		}
	}
	return files, currentIndex, nil
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func sameFilename(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// Navigator tracks the current image within a naturally-sorted folder listing.
type Navigator struct {
	mu    sync.RWMutex
	files []string
	index int
}

// NewNavigator returns an empty image navigator.
func NewNavigator() *Navigator {
	return &Navigator{index: -1}
}

// Open loads siblings for path and sets the current index.
func (n *Navigator) Open(path string) (current string, index int, total int, err error) {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	files, idx, err := ListSiblingImages(cleaned)
	if err != nil {
		return "", -1, 0, err
	}
	if idx < 0 && cleaned != "" {
		// File may exist with an unusual extension or wasn't listed yet; include it explicitly.
		if info, statErr := os.Stat(cleaned); statErr == nil && !info.IsDir() {
			files = append(files, cleaned)
			sort.Slice(files, func(i, j int) bool {
				return NaturalLess(filepath.Base(files[i]), filepath.Base(files[j]))
			})
			for i, f := range files {
				if samePath(f, cleaned) {
					idx = i
					break
				}
			}
		}
	}

	n.mu.Lock()
	n.files = files
	n.index = idx
	n.mu.Unlock()

	if idx >= 0 && idx < len(files) {
		return files[idx], idx, len(files), nil
	}
	return cleaned, idx, len(files), nil
}

// Current returns the currently selected file path, index, and total sibling count.
func (n *Navigator) Current() (path string, index int, total int) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.index < 0 || n.index >= len(n.files) {
		return "", -1, len(n.files)
	}
	return n.files[n.index], n.index, len(n.files)
}

// Siblings returns a snapshot copy of the current sorted sibling file paths and active index.
func (n *Navigator) Siblings() ([]string, int) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	cp := make([]string, len(n.files))
	copy(cp, n.files)
	return cp, n.index
}

// Step moves the navigator by delta (wrapping around) and returns the new path, index, and total.
func (n *Navigator) Step(delta int) (path string, index int, total int, ok bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	total = len(n.files)
	if total == 0 {
		return "", -1, 0, false
	}
	if n.index < 0 {
		n.index = 0
	} else {
		n.index = (n.index + delta) % total
		if n.index < 0 {
			n.index += total
		}
	}
	return n.files[n.index], n.index, total, true
}

// Len returns the number of sibling images currently tracked by the navigator.
func (n *Navigator) Len() int {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return len(n.files)
}

// SetIndex jumps directly to the given sibling index if within bounds.
func (n *Navigator) SetIndex(idx int) (path string, index int, total int, ok bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	total = len(n.files)
	if idx < 0 || idx >= total {
		return "", n.index, total, false
	}
	n.index = idx
	return n.files[idx], idx, total, true
}

// Next advances to the next image.
func (n *Navigator) Next() (string, int, int, bool) { return n.Step(1) }

// Prev moves to the previous image.
func (n *Navigator) Prev() (string, int, int, bool) { return n.Step(-1) }

// Remove deletes path from the sibling list and selects the next remaining neighbor (if any).
func (n *Navigator) Remove(path string) (nextPath string, nextIndex int, total int, hasNext bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.files) == 0 {
		n.index = -1
		return "", -1, 0, false
	}
	target := filepath.Clean(strings.TrimSpace(path))
	removeIdx := -1
	for i, f := range n.files {
		if samePath(f, target) {
			removeIdx = i
			break
		}
	}
	if removeIdx < 0 {
		if n.index >= 0 && n.index < len(n.files) {
			return n.files[n.index], n.index, len(n.files), true
		}
		return "", -1, len(n.files), false
	}
	n.files = append(n.files[:removeIdx], n.files[removeIdx+1:]...)
	total = len(n.files)
	if total == 0 {
		n.index = -1
		return "", -1, 0, false
	}
	if n.index > removeIdx {
		n.index--
	}
	if n.index >= total {
		n.index = total - 1
	}
	if n.index < 0 {
		n.index = 0
	}
	return n.files[n.index], n.index, total, true
}

// DefaultPreloadCapacity keeps current + prev 2 + next 2 = 5 entries max.
const DefaultPreloadCapacity = 5

// DefaultPreloadMaxBytes caps total estimated pixel memory in PreloadCache (64 MB).
const DefaultPreloadMaxBytes int64 = 64 << 20

type cacheEntry struct {
	key   string
	img   *DecodedImage
	bytes int64
}

type inflightDecode struct {
	done chan struct{}
	img  *DecodedImage
	err  error
}

// PreloadCache is a byte-budgeted bounded LRU cache with asynchronous background pre-decoding.
type PreloadCache struct {
	capacity int
	maxBytes int64
	decodeFn func(string) (*DecodedImage, error)

	mu           sync.Mutex
	ll           *list.List
	items        map[string]*list.Element
	inflight     map[string]*inflightDecode
	totalBytes   int64
	pinnedKey    string
	evictedBytes atomic.Int64
	gen          atomic.Uint64
	sem          chan struct{}
	closed       atomic.Bool
}

// NewPreloadCache creates a bounded, byte-budgeted LRU cache (defaulting to 5 entries, 64 MB, and DecodeFile).
func NewPreloadCache(capacity int, decodeFn func(string) (*DecodedImage, error)) *PreloadCache {
	if capacity <= 0 {
		capacity = DefaultPreloadCapacity
	}
	if decodeFn == nil {
		decodeFn = DecodeFile
	}
	return &PreloadCache{
		capacity: capacity,
		maxBytes: DefaultPreloadMaxBytes,
		decodeFn: decodeFn,
		ll:       list.New(),
		items:    make(map[string]*list.Element, capacity),
		inflight: make(map[string]*inflightDecode),
		sem:      make(chan struct{}, 2),
	}
}

// SetMaxBytes updates the estimated pixel memory budget (bytes) and evicts excess entries.
func (c *PreloadCache) SetMaxBytes(maxBytes int64) {
	if maxBytes <= 0 {
		maxBytes = DefaultPreloadMaxBytes
	}
	c.mu.Lock()
	c.maxBytes = maxBytes
	c.evictLocked("")
	c.mu.Unlock()
}

// Pin marks path as the active displayed image so background preloads never evict or dispose it.
func (c *PreloadCache) Pin(path string) {
	key := cacheKey(path)
	c.mu.Lock()
	c.pinnedKey = key
	if el, ok := c.items[key]; ok {
		c.ll.MoveToFront(el)
	}
	c.mu.Unlock()
}

// TotalBytes returns the current estimated pixel memory held in the cache.
func (c *PreloadCache) TotalBytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.totalBytes
}

// TakeEvictedBytes returns and resets the cumulative estimated bytes evicted since the last call.
func (c *PreloadCache) TakeEvictedBytes() int64 {
	return c.evictedBytes.Swap(0)
}

func cacheKey(path string) string {
	p := filepath.Clean(strings.TrimSpace(path))
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

// Peek returns a cached decoded image without blocking or triggering a decode.
func (c *PreloadCache) Peek(path string) (*DecodedImage, bool) {
	key := cacheKey(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.ll.MoveToFront(el)
		return el.Value.(*cacheEntry).img, true
	}
	return nil, false
}

// Get returns the cached image immediately if available, or decodes it synchronously
// (coalescing with any in-flight background decode for the same path).
func (c *PreloadCache) Get(path string) (*DecodedImage, error) {
	key := cacheKey(path)
	c.mu.Lock()
	if el, ok := c.items[key]; ok {
		c.ll.MoveToFront(el)
		img := el.Value.(*cacheEntry).img
		c.mu.Unlock()
		return img, nil
	}
	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		<-call.done
		return call.img, call.err
	}
	call := &inflightDecode{done: make(chan struct{})}
	c.inflight[key] = call
	c.mu.Unlock()

	img, err := c.decodeFn(path)

	c.mu.Lock()
	call.img = img
	call.err = err
	delete(c.inflight, key)
	if err == nil && img != nil && !c.closed.Load() {
		c.putLocked(key, img)
	}
	close(call.done)
	c.mu.Unlock()
	return img, err
}

func (c *PreloadCache) putLocked(key string, img *DecodedImage) {
	est := img.EstimatedBytes()
	if el, ok := c.items[key]; ok {
		ent := el.Value.(*cacheEntry)
		c.totalBytes -= ent.bytes
		ent.img = img
		ent.bytes = est
		c.totalBytes += est
		c.ll.MoveToFront(el)
		c.evictLocked(key)
		return
	}
	// If a non-pinned entry alone exceeds the byte budget while another entry is pinned,
	// skip caching it so we never exceed budget or dispose the pinned active image.
	if key != c.pinnedKey && c.maxBytes > 0 && est > c.maxBytes && c.ll.Len() > 0 {
		return
	}
	el := c.ll.PushFront(&cacheEntry{key: key, img: img, bytes: est})
	c.items[key] = el
	c.totalBytes += est
	c.evictLocked(key)
}

func (c *PreloadCache) evictLocked(keepKey string) {
	for c.ll.Len() > 1 && (c.ll.Len() > c.capacity || (c.maxBytes > 0 && c.totalBytes > c.maxBytes)) {
		// Evict least-recently-used entry that is neither pinned nor the entry just inserted.
		var victim *list.Element
		for el := c.ll.Back(); el != nil; el = el.Prev() {
			k := el.Value.(*cacheEntry).key
			if k != c.pinnedKey && k != keepKey {
				victim = el
				break
			}
		}
		if victim == nil {
			break
		}
		c.ll.Remove(victim)
		ent := victim.Value.(*cacheEntry)
		delete(c.items, ent.key)
		c.totalBytes -= ent.bytes
		if c.totalBytes < 0 {
			c.totalBytes = 0
		}
		c.evictedBytes.Add(ent.bytes)
		if ent.img != nil {
			ent.img.Dispose()
		}
	}
}

// PreloadAround asynchronously pre-decodes neighbors around currentIdx
// (in priority order: +1, -1, +2, -2), bounded by capacity and byte budget.
func (c *PreloadCache) PreloadAround(files []string, currentIdx int) {
	if c.closed.Load() || len(files) <= 1 || currentIdx < 0 || currentIdx >= len(files) {
		return
	}
	gen := c.gen.Add(1)
	curPath := files[currentIdx]
	c.Pin(curPath)

	offsets := []int{1, -1, 2, -2}
	maxNeighbors := min(len(offsets), max(0, c.capacity-1))
	if curImg, ok := c.Peek(curPath); ok && c.maxBytes > 0 {
		curBytes := curImg.EstimatedBytes()
		if curBytes >= c.maxBytes {
			return
		}
		if curBytes > 0 {
			budgetSlots := int(c.maxBytes/curBytes) - 1
			if budgetSlots < 0 {
				budgetSlots = 0
			}
			if budgetSlots < maxNeighbors {
				maxNeighbors = budgetSlots
			}
		}
	}
	if maxNeighbors <= 0 {
		return
	}

	seen := make(map[string]struct{}, maxNeighbors+1)
	seen[cacheKey(curPath)] = struct{}{}

	targets := make([]string, 0, maxNeighbors)
	for _, off := range offsets {
		if len(targets) >= maxNeighbors {
			break
		}
		idx := (currentIdx + off) % len(files)
		if idx < 0 {
			idx += len(files)
		}
		p := files[idx]
		k := cacheKey(p)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		targets = append(targets, p)
	}

	for _, target := range targets {
		p := target
		if _, ok := c.Peek(p); ok {
			continue
		}
		go func() {
			if c.closed.Load() || c.gen.Load() != gen {
				return
			}
			c.sem <- struct{}{}
			defer func() { <-c.sem }()

			if c.closed.Load() || c.gen.Load() != gen {
				return
			}
			_, _ = c.Get(p)
		}()
	}
}

// Len returns the current number of cached entries.
func (c *PreloadCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

// Evict removes a single path from the cache.
func (c *PreloadCache) Evict(path string) {
	key := cacheKey(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.ll.Remove(el)
		ent := el.Value.(*cacheEntry)
		delete(c.items, key)
		c.totalBytes -= ent.bytes
		if c.totalBytes < 0 {
			c.totalBytes = 0
		}
		c.evictedBytes.Add(ent.bytes)
		if ent.img != nil && key != c.pinnedKey {
			ent.img.Dispose()
		}
	}
}

// Clear drops all cached images and cancels pending preload generations.
func (c *PreloadCache) Clear() {
	c.gen.Add(1)
	c.mu.Lock()
	for el := c.ll.Front(); el != nil; el = el.Next() {
		ent := el.Value.(*cacheEntry)
		c.evictedBytes.Add(ent.bytes)
		if ent.img != nil {
			ent.img.Dispose()
		}
	}
	c.ll.Init()
	clear(c.items)
	c.totalBytes = 0
	c.pinnedKey = ""
	c.mu.Unlock()
}

// Close marks the cache closed and clears entries.
func (c *PreloadCache) Close() {
	c.closed.Store(true)
	c.Clear()
}

// FormatFileSize returns a human-readable size string (B, KB, MB, GB).
func FormatFileSize(bytes int64) string {
	if bytes < 0 {
		return "0 B"
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case bytes >= gb:
		return formatOneDecimal(float64(bytes)/float64(gb)) + " GB"
	case bytes >= mb:
		return formatOneDecimal(float64(bytes)/float64(mb)) + " MB"
	case bytes >= kb:
		return formatOneDecimal(float64(bytes)/float64(kb)) + " KB"
	default:
		return itoa64(bytes) + " B"
	}
}

func formatOneDecimal(v float64) string {
	tenths := int64(v*10 + 0.5)
	whole := tenths / 10
	frac := tenths % 10
	if frac == 0 {
		return itoa64(whole)
	}
	return itoa64(whole) + "." + string(rune('0'+frac))
}

func itoa64(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// unused import guard for unicode if needed in future normalization
var _ = unicode.ToLower
