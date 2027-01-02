//go:build windows

package filesearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const rustSearchDLLName = "fancun_search.dll"
const rustSearchOutBufSize = 256 * 1024

var rustSearchBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, rustSearchOutBufSize)
		return &buf
	},
}

type rustSearchDLL struct {
	dll           *windows.LazyDLL
	newFn         *windows.LazyProc
	freeFn        *windows.LazyProc
	loadFn        *windows.LazyProc
	syncFn        *windows.LazyProc
	buildFn       *windows.LazyProc
	buildDiskFn   *windows.LazyProc
	appendFn      *windows.LazyProc
	searchFn      *windows.LazyProc
	statsFn       *windows.LazyProc
}

var (
	rustDLLOnce sync.Once
	rustDLLInst *rustSearchDLL
	rustDLLErr  error
)

func loadRustSearchDLL() (*rustSearchDLL, error) {
	rustDLLOnce.Do(func() {
		dllPath := findRustSearchDLLPath()
		if dllPath == "" {
			rustDLLErr = errors.New("fancun_search.dll not found")
			return
		}
		dll := windows.NewLazyDLL(dllPath)
		if err := dll.Load(); err != nil {
			rustDLLErr = fmt.Errorf("load %s: %w", dllPath, err)
			return
		}
		inst := &rustSearchDLL{
			dll:         dll,
			newFn:       dll.NewProc("fancun_engine_new"),
			freeFn:      dll.NewProc("fancun_engine_free"),
			loadFn:      dll.NewProc("fancun_engine_load"),
			syncFn:      dll.NewProc("fancun_engine_sync"),
			buildFn:     dll.NewProc("fancun_engine_build_ntfs"),
			buildDiskFn: dll.NewProc("fancun_build_ntfs_disk_only"),
			appendFn:    dll.NewProc("fancun_engine_append"),
			searchFn:    dll.NewProc("fancun_engine_search"),
			statsFn:     dll.NewProc("fancun_engine_stats"),
		}
		for _, proc := range []*windows.LazyProc{
			inst.newFn, inst.freeFn, inst.loadFn, inst.syncFn,
			inst.buildFn, inst.buildDiskFn, inst.appendFn, inst.searchFn, inst.statsFn,
		} {
			if err := proc.Find(); err != nil {
				rustDLLErr = fmt.Errorf("resolve symbol in %s: %w", dllPath, err)
				return
			}
		}
		rustDLLInst = inst
	})
	return rustDLLInst, rustDLLErr
}

func findRustSearchDLLPath() string {
	candidates := []string{}
	if envPath := strings.TrimSpace(os.Getenv("FANCUN_SEARCH_DLL")); envPath != "" {
		candidates = append(candidates, envPath)
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "file-search", rustSearchDLLName),
			filepath.Join(dir, rustSearchDLLName),
		)
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		candidates = append(candidates,
			filepath.Join(wd, "bin", "file-search", rustSearchDLLName),
			filepath.Join(wd, "native", "fancun-search", "target", "x86_64-pc-windows-msvc", "release", rustSearchDLLName),
		)
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

type rustEngineStats struct {
	Count       int      `json:"count"`
	Volumes     []string `json:"volumes"`
	Trigrams    int      `json:"trigrams"`
	MemoryBytes uint64   `json:"memoryBytes"`
	LastError   string   `json:"lastError"`
}

type rustFileIndex struct {
	mu         sync.RWMutex
	dll        *rustSearchDLL
	handle     uintptr
	closed     bool
	count      int
	volumes    []string
	lastSyncAt time.Time
}

func openRustFileIndex(path string) (*rustFileIndex, error) {
	dll, err := loadRustSearchDLL()
	if err != nil {
		return nil, err
	}
	handle, _, _ := dll.newFn.Call()
	if handle == 0 {
		return nil, errors.New("fancun_engine_new returned null")
	}
	pathBytes := []byte(strings.TrimSpace(path))
	if len(pathBytes) == 0 {
		dll.freeFn.Call(handle)
		return nil, errors.New("empty index path")
	}
	ret, _, _ := dll.loadFn.Call(
		handle,
		uintptr(unsafe.Pointer(&pathBytes[0])),
		uintptr(len(pathBytes)),
	)
	runtime.KeepAlive(pathBytes)
	if int64(ret) <= 0 {
		stats := queryRustStats(dll, handle)
		dll.freeFn.Call(handle)
		if stats.LastError != "" {
			return nil, errors.New(stats.LastError)
		}
		return nil, fmt.Errorf("rust index load failed (code %d)", int64(ret))
	}
	stats := queryRustStats(dll, handle)
	return &rustFileIndex{
		dll:     dll,
		handle:  handle,
		count:   int(ret),
		volumes: stats.Volumes,
	}, nil
}

type rustBuildDiskSummary struct {
	Count    int      `json:"count"`
	Volumes  []string `json:"volumes"`
	Snapshot string   `json:"snapshot"`
}

// diskOnlyFileIndex is held by the background Fancun.Service process after building the
// shared FCIDX002 snapshot. It keeps ZERO index bytes in memory and streams watcher
// additions/removals into the active snapshot's companion `.delta` log.
type diskOnlyFileIndex struct {
	mu       sync.Mutex
	basePath string
	count    int
	volumes  []string
}

func buildRustNTFSDiskOnly(basePath string, policy FileSearchPolicy) (*diskOnlyFileIndex, error) {
	dll, err := loadRustSearchDLL()
	if err != nil {
		return nil, err
	}
	outBytes := []byte(strings.TrimSpace(basePath))
	if len(outBytes) == 0 {
		return nil, errors.New("empty output path")
	}
	filterSpec := []byte(encodeRustFilterSpec(policy))
	var filterPtr uintptr
	if len(filterSpec) > 0 {
		filterPtr = uintptr(unsafe.Pointer(&filterSpec[0]))
	}
	var summaryBuf [16384]byte
	ret, _, _ := dll.buildDiskFn.Call(
		uintptr(unsafe.Pointer(&outBytes[0])),
		uintptr(len(outBytes)),
		filterPtr,
		uintptr(len(filterSpec)),
		uintptr(unsafe.Pointer(&summaryBuf[0])),
		uintptr(len(summaryBuf)),
	)
	runtime.KeepAlive(outBytes)
	runtime.KeepAlive(filterSpec)
	runtime.KeepAlive(&summaryBuf)
	if int64(ret) <= 0 {
		return nil, fmt.Errorf("rust disk-only NTFS build failed (code %d)", int64(ret))
	}
	var summary rustBuildDiskSummary
	trimmed := strings.TrimRight(string(summaryBuf[:]), "\x00")
	_ = json.Unmarshal([]byte(trimmed), &summary)
	count := summary.Count
	if count <= 0 {
		count = int(ret)
	}
	return &diskOnlyFileIndex{
		basePath: basePath,
		count:    count,
		volumes:  summary.Volumes,
	}, nil
}

func (d *diskOnlyFileIndex) Search(string, int) []rawResult { return nil }
func (d *diskOnlyFileIndex) SearchContext(context.Context, string, int) []rawResult {
	return nil
}
func (d *diskOnlyFileIndex) Close() {}

func (d *diskOnlyFileIndex) Count() int {
	if d == nil {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.count
}

func (d *diskOnlyFileIndex) Volumes() []string {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.volumes...)
}

func (d *diskOnlyFileIndex) AppendRawResults(entries []rawResult) (int, error) {
	if d == nil || len(entries) == 0 {
		return 0, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	deltaPath := activeDeltaPathForBase(d.basePath)
	if deltaPath == "" {
		return 0, nil
	}
	if err := os.MkdirAll(filepath.Dir(deltaPath), 0o755); err != nil {
		return 0, err
	}
	file, err := os.OpenFile(deltaPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	var sb strings.Builder
	sb.Grow(len(entries) * 72)
	delta := 0
	for _, entry := range entries {
		cleanPath := filepath.Clean(strings.TrimSpace(entry.Path))
		if cleanPath == "" || cleanPath == "." {
			continue
		}
		if entry.Removed {
			sb.WriteString("-\t")
			sb.WriteString(cleanPath)
			sb.WriteByte('\n')
			delta--
			continue
		}
		sb.WriteString("+\t")
		if entry.IsDirectory {
			sb.WriteByte('1')
		} else {
			sb.WriteByte('0')
		}
		sb.WriteByte('\t')
		sb.WriteString(cleanPath)
		sb.WriteByte('\n')
		delta++
	}
	if sb.Len() == 0 {
		_ = file.Close()
		return 0, nil
	}
	_, writeErr := file.WriteString(sb.String())
	closeErr := file.Close()
	if writeErr != nil {
		return 0, writeErr
	}
	if closeErr != nil {
		return 0, closeErr
	}
	d.count += delta
	if d.count < 0 {
		d.count = 0
	}
	return delta, nil
}

func activeDeltaPathForBase(basePath string) string {
	basePath = strings.TrimSpace(basePath)
	if basePath == "" {
		return ""
	}
	ext := filepath.Ext(basePath)
	stem := strings.TrimSuffix(basePath, ext)
	ptrPath := stem + ".current"
	if raw, err := os.ReadFile(ptrPath); err == nil {
		name := strings.TrimSpace(string(raw))
		if name != "" {
			snap := name
			if !filepath.IsAbs(snap) {
				snap = filepath.Join(filepath.Dir(basePath), snap)
			}
			snapExt := filepath.Ext(snap)
			return strings.TrimSuffix(snap, snapExt) + ".delta"
		}
	}
	return stem + ".delta"
}

func buildRustNTFSIndex(outPath string, policy FileSearchPolicy) (*rustFileIndex, error) {
	dll, err := loadRustSearchDLL()
	if err != nil {
		return nil, err
	}
	handle, _, _ := dll.newFn.Call()
	if handle == 0 {
		return nil, errors.New("fancun_engine_new returned null")
	}
	outBytes := []byte(strings.TrimSpace(outPath))
	if len(outBytes) == 0 {
		dll.freeFn.Call(handle)
		return nil, errors.New("empty output path")
	}
	filterSpec := []byte(encodeRustFilterSpec(policy))
	var filterPtr uintptr
	if len(filterSpec) > 0 {
		filterPtr = uintptr(unsafe.Pointer(&filterSpec[0]))
	}
	ret, _, _ := dll.buildFn.Call(
		handle,
		uintptr(unsafe.Pointer(&outBytes[0])),
		uintptr(len(outBytes)),
		filterPtr,
		uintptr(len(filterSpec)),
	)
	runtime.KeepAlive(outBytes)
	runtime.KeepAlive(filterSpec)
	if int64(ret) <= 0 {
		stats := queryRustStats(dll, handle)
		dll.freeFn.Call(handle)
		if stats.LastError != "" {
			return nil, errors.New(stats.LastError)
		}
		return nil, fmt.Errorf("rust NTFS index build failed (code %d)", int64(ret))
	}
	stats := queryRustStats(dll, handle)
	return &rustFileIndex{
		dll:     dll,
		handle:  handle,
		count:   int(ret),
		volumes: stats.Volumes,
	}, nil
}

func queryRustStats(dll *rustSearchDLL, handle uintptr) rustEngineStats {
	var buf [16384]byte
	ret, _, _ := dll.statsFn.Call(
		handle,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	runtime.KeepAlive(&buf)
	n := int64(ret)
	if n <= 0 || int(n) > len(buf) {
		return rustEngineStats{}
	}
	var stats rustEngineStats
	_ = json.Unmarshal(buf[:n], &stats)
	return stats
}

func (idx *rustFileIndex) Search(query string, limit int) []rawResult {
	return idx.SearchContext(context.Background(), query, limit)
}

func (idx *rustFileIndex) SearchContext(ctx context.Context, query string, limit int) []rawResult {
	if idx == nil {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		return nil
	}
	query = strings.TrimSpace(query)
	if len([]rune(query)) < 2 {
		return nil
	}
	if limit <= 0 {
		limit = int(defaultMaxResults)
	}

	// syncFn mutates Rust internal engine state on reload, so guard it with an
	// exclusive write lock (throttled to avoid serializing fast search reads).
	idx.mu.RLock()
	needSync := !idx.closed && idx.handle != 0 && time.Since(idx.lastSyncAt) >= 2*time.Second
	idx.mu.RUnlock()
	if needSync {
		idx.mu.Lock()
		if !idx.closed && idx.handle != 0 && time.Since(idx.lastSyncAt) >= 2*time.Second {
			if synced, _, _ := idx.dll.syncFn.Call(idx.handle); int64(synced) > 0 {
				idx.count = int(synced)
			}
			idx.lastSyncAt = time.Now()
		}
		idx.mu.Unlock()
	}

	idx.mu.RLock()
	if idx.closed || idx.handle == 0 {
		idx.mu.RUnlock()
		return nil
	}
	dll := idx.dll
	handle := idx.handle

	qBytes := []byte(query)
	bufPtr := rustSearchBufPool.Get().(*[]byte)
	buf := *bufPtr
	defer rustSearchBufPool.Put(bufPtr)

	ret, _, _ := dll.searchFn.Call(
		handle,
		uintptr(unsafe.Pointer(&qBytes[0])),
		uintptr(len(qBytes)),
		uintptr(uint32(limit)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	runtime.KeepAlive(qBytes)
	runtime.KeepAlive(buf)
	idx.mu.RUnlock()

	n := int64(ret)
	if n <= 0 || int(n) > len(buf) {
		return nil
	}
	return parseRustSearchOutput(buf[:n], limit)
}

func parseRustSearchOutput(data []byte, capHint int) []rawResult {
	lines := strings.Split(string(data), "\n")
	results := make([]rawResult, 0, minInt(len(lines), capHint))
	for _, line := range lines {
		if line == "" {
			continue
		}
		// Format: is_dir\tscore\tname\tpath
		t1 := strings.IndexByte(line, '\t')
		if t1 <= 0 {
			continue
		}
		rest := line[t1+1:]
		t2 := strings.IndexByte(rest, '\t')
		if t2 <= 0 {
			continue
		}
		rest2 := rest[t2+1:]
		t3 := strings.IndexByte(rest2, '\t')
		if t3 <= 0 {
			continue
		}
		isDir := line[0] == '1'
		name := rest2[:t3]
		path := rest2[t3+1:]
		if path == "" {
			continue
		}
		results = append(results, rawResult{
			Name:        name,
			Path:        path,
			IsDirectory: isDir,
		})
	}
	return results
}

func (idx *rustFileIndex) AppendRawResults(entries []rawResult) (int, error) {
	if idx == nil || len(entries) == 0 {
		return 0, nil
	}
	var sb strings.Builder
	sb.Grow(len(entries) * 72)
	for _, entry := range entries {
		cleanPath := filepath.Clean(strings.TrimSpace(entry.Path))
		if cleanPath == "" || cleanPath == "." {
			continue
		}
		if entry.Removed {
			sb.WriteString("-\t")
			sb.WriteString(cleanPath)
			sb.WriteByte('\n')
			continue
		}
		cleaned, ok := normalizeLineFileRawResult(entry)
		if !ok {
			continue
		}
		sb.WriteString("+\t")
		if cleaned.IsDirectory {
			sb.WriteByte('1')
		} else {
			sb.WriteByte('0')
		}
		sb.WriteByte('\t')
		sb.WriteString(cleaned.Path)
		sb.WriteByte('\n')
	}
	if sb.Len() == 0 {
		return 0, nil
	}
	payload := []byte(sb.String())

	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.closed || idx.handle == 0 {
		return 0, nil
	}
	ret, _, _ := idx.dll.appendFn.Call(
		idx.handle,
		uintptr(unsafe.Pointer(&payload[0])),
		uintptr(len(payload)),
	)
	runtime.KeepAlive(payload)
	added := int(int64(ret))
	if added > 0 {
		idx.count += added
	}
	return maxInt(0, added), nil
}

func (idx *rustFileIndex) Count() int {
	if idx == nil {
		return 0
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if idx.closed || idx.handle == 0 {
		return idx.count
	}
	stats := queryRustStats(idx.dll, idx.handle)
	if stats.Count > 0 {
		return stats.Count
	}
	return idx.count
}

func (idx *rustFileIndex) Volumes() []string {
	if idx == nil {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if !idx.closed && idx.handle != 0 {
		stats := queryRustStats(idx.dll, idx.handle)
		if len(stats.Volumes) > 0 {
			return stats.Volumes
		}
	}
	return append([]string(nil), idx.volumes...)
}

func (idx *rustFileIndex) Close() {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.closed {
		return
	}
	idx.closed = true
	if idx.handle != 0 && idx.dll != nil {
		idx.dll.freeFn.Call(idx.handle)
		idx.handle = 0
	}
}

func encodeRustFilterSpec(policy FileSearchPolicy) string {
	policy = NormalizeFileSearchPolicy(policy)
	filter := newFileSearchFilter(policy)
	var sb strings.Builder
	for _, prefix := range filter.folderPrefixes {
		sb.WriteString("F\t")
		sb.WriteString(prefix)
		sb.WriteByte('\n')
	}
	for _, ext := range filter.excludeExtensions {
		sb.WriteString("X\t")
		sb.WriteString(ext)
		sb.WriteByte('\n')
	}
	for _, ext := range filter.includeExtensions {
		sb.WriteString("I\t")
		sb.WriteString(ext)
		sb.WriteByte('\n')
	}
	// High-value directory/file segment exclusions that apply cleanly even when users relax folder exclusions.
	for _, seg := range extractRustExcludeSegments(policy.ExcludePatterns) {
		sb.WriteString("S\t")
		sb.WriteString(seg)
		sb.WriteByte('\n')
	}
	_ = strconv.Itoa // keep import clean if needed
	return sb.String()
}

func extractRustExcludeSegments(patterns []string) []string {
	if len(patterns) == 0 {
		return nil
	}
	joined := strings.ToLower(strings.Join(patterns, "\n"))
	known := []string{
		"$recycle.bin", "system volume information", "ebwebview",
		".git", ".hg", ".svn", "node_modules", ".pnpm-store", "__pycache__",
		".pytest_cache", ".ruff_cache", ".mypy_cache", ".gradle", ".idea",
		".vscode", ".cache", ".venv", "site-packages", "dist-packages",
		"d3dscache", "dxcache", "gpucache", "shadercache", "dawncache",
		"$mft", "$logfile", "$bitmap", "$boot", "$badclus", "$secure",
		"$upcase", "$volume", "$attrdef", "pagefile.sys", "hiberfil.sys",
		"swapfile.sys", "thumbs.db", "desktop.ini",
	}
	out := make([]string, 0, len(known))
	for _, seg := range known {
		if strings.Contains(joined, seg) || strings.Contains(joined, strings.ReplaceAll(seg, ".", `\.`)) || strings.Contains(joined, strings.ReplaceAll(seg, "$", `\$`)) {
			out = append(out, seg)
		}
	}
	return out
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
