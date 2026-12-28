//go:build windows

package filesearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	dll       *windows.LazyDLL
	newFn     *windows.LazyProc
	freeFn    *windows.LazyProc
	loadFn    *windows.LazyProc
	syncFn    *windows.LazyProc
	buildFn   *windows.LazyProc
	appendFn  *windows.LazyProc
	searchFn  *windows.LazyProc
	statsFn   *windows.LazyProc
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
			dll:      dll,
			newFn:    dll.NewProc("fancun_engine_new"),
			freeFn:   dll.NewProc("fancun_engine_free"),
			loadFn:   dll.NewProc("fancun_engine_load"),
			syncFn:   dll.NewProc("fancun_engine_sync"),
			buildFn:  dll.NewProc("fancun_engine_build_ntfs"),
			appendFn: dll.NewProc("fancun_engine_append"),
			searchFn: dll.NewProc("fancun_engine_search"),
			statsFn:  dll.NewProc("fancun_engine_stats"),
		}
		for _, proc := range []*windows.LazyProc{
			inst.newFn, inst.freeFn, inst.loadFn, inst.syncFn,
			inst.buildFn, inst.appendFn, inst.searchFn, inst.statsFn,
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
	mu      sync.RWMutex
	dll     *rustSearchDLL
	handle  uintptr
	closed  bool
	count   int
	volumes []string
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

	idx.mu.RLock()
	if idx.closed || idx.handle == 0 {
		idx.mu.RUnlock()
		return nil
	}
	dll := idx.dll
	handle := idx.handle

	// Sync is throttled inside Rust (1 stat per 2s) and reloads automatically when background service updates .fcidx.
	if synced, _, _ := dll.syncFn.Call(handle); int64(synced) > 0 && int(synced) != idx.count {
		// Refresh cached metadata lazily on next stats read if needed.
		_ = synced
	}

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
		cleaned, ok := normalizeLineFileRawResult(entry)
		if !ok {
			continue
		}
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
