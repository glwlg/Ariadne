package filesearch

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fancun/internal/contracts"
	"fancun/internal/pinyin"
)

const (
	defaultMaxResults uint32 = 24
	fileIndexProvider        = "Fancun USN/MFT"
)

type rawResult struct {
	Name        string
	Path        string
	IsDirectory bool
	Removed     bool
}

type fileMetadata struct {
	Kind        string
	SizeLabel   string
	SizeBytes   int64
	Modified    time.Time
	ModifiedISO string
	Available   bool
	IsDirectory bool
	Error       string
}

type IndexBuildResult struct {
	Entries           []rawResult
	Index             fileIndex
	IndexedCount      int
	Volumes           []string
	Errors            []string
	RequiresElevation bool
	Elevated          bool
}

type fileIndex interface {
	Search(query string, limit int) []rawResult
	Count() int
	Volumes() []string
	Close()
}

type contextFileIndex interface {
	SearchContext(ctx context.Context, query string, limit int) []rawResult
}

type indexBuilder interface {
	Build(ctx context.Context) (IndexBuildResult, error)
}

type cachedIndexBuilder interface {
	CachedIndex(ctx context.Context) (IndexBuildResult, error)
}

type changeWatchingIndexBuilder interface {
	WatchChanges(ctx context.Context, volumes []string, emit func(rawResult)) error
}

type batchChangeWatchingIndexBuilder interface {
	WatchChangeBatches(ctx context.Context, volumes []string, emit func([]rawResult)) error
}

type mutableFileIndex interface {
	AppendRawResults(entries []rawResult) (int, error)
}

type policyAwareIndexBuilder interface {
	ApplyPolicy(policy FileSearchPolicy)
}

type PolicyProvider func() FileSearchPolicy

type Service struct {
	mu              sync.Mutex
	rootCtx         context.Context
	rootCancel      context.CancelFunc
	closed          bool
	wg              sync.WaitGroup
	builder         indexBuilder
	index           fileIndex
	indexStarted    bool
	cacheChecked    bool
	indexing        bool
	indexStartedAt  int64
	indexFinishedAt int64
	indexErrors     []string
	watchCancel     context.CancelFunc
	watching        bool
	policy          FileSearchPolicy
	filter          fileSearchFilter
	requiresAdmin   bool
	elevated        bool
	volumeCount     int
	indexedCount    int
	lastErr         string
	lastQuery       string
	lastElapsedMs   int64
	lastResultCount int
	lastUpdatedAt   int64
	fileIcons       *FileIconStore
}

type FileIndexStatus struct {
	DLLPath         string   `json:"dllPath,omitempty"`
	DLLFound        bool     `json:"dllFound"`
	Ready           bool     `json:"ready"`
	Provider        string   `json:"provider,omitempty"`
	Indexing        bool     `json:"indexing"`
	IndexedCount    int      `json:"indexedCount"`
	VolumeCount     int      `json:"volumeCount"`
	RequiresAdmin   bool     `json:"requiresAdmin"`
	Elevated        bool     `json:"elevated"`
	IndexStartedAt  int64    `json:"indexStartedAt,omitempty"`
	IndexFinishedAt int64    `json:"indexFinishedAt,omitempty"`
	LastError       string   `json:"lastError,omitempty"`
	LastQuery       string   `json:"lastQuery,omitempty"`
	LastElapsedMs   int64    `json:"lastElapsedMs"`
	LastResultCount int      `json:"lastResultCount"`
	LastUpdatedAt   int64    `json:"lastUpdatedAt,omitempty"`
	CoverageHint    string   `json:"coverageHint,omitempty"`
	PolicyErrors    []string `json:"policyErrors,omitempty"`
}

type memoryIndex struct {
	mu      sync.RWMutex
	entries []rawResult
	volumes []string
}

type scoredRawResult struct {
	raw   rawResult
	score float64
}

func NewService() *Service {
	return NewServiceWithIndexer(newDefaultIndexBuilder())
}

func NewServiceWithIndexer(builder indexBuilder) *Service {
	if builder == nil {
		builder = noopIndexBuilder{}
	}
	policy := DefaultFileSearchPolicy()
	rootCtx, rootCancel := context.WithCancel(context.Background())
	service := &Service{
		rootCtx:    rootCtx,
		rootCancel: rootCancel,
		builder:    builder,
		policy:     policy,
		filter:     newFileSearchFilter(policy),
		fileIcons:  NewFileIconStore(),
	}
	service.applyPolicyToBuilder(policy)
	return service
}

func NewServiceWithIndex(entries []rawResult) *Service {
	index := newMemoryIndex(entries, nil)
	policy := DefaultFileSearchPolicy()
	rootCtx, rootCancel := context.WithCancel(context.Background())
	return &Service{
		rootCtx:         rootCtx,
		rootCancel:      rootCancel,
		builder:         noopIndexBuilder{},
		index:           index,
		indexStarted:    true,
		cacheChecked:    true,
		indexFinishedAt: time.Now().Unix(),
		indexedCount:    index.Count(),
		volumeCount:     len(index.Volumes()),
		elevated:        true,
		policy:          policy,
		filter:          newFileSearchFilter(policy),
		fileIcons:       NewFileIconStore(),
	}
}

func NewServiceWithLineIndexPath(path string) *Service {
	policy := DefaultFileSearchPolicy()
	rootCtx, rootCancel := context.WithCancel(context.Background())
	service := &Service{
		rootCtx:      rootCtx,
		rootCancel:   rootCancel,
		builder:      noopIndexBuilder{},
		indexStarted: true,
		cacheChecked: true,
		elevated:     true,
		policy:       policy,
		filter:       newFileSearchFilter(policy),
		fileIcons:    NewFileIconStore(),
	}
	index, err := openLineFileIndex(path)
	if err != nil {
		service.lastErr = err.Error()
		return service
	}
	service.index = index
	service.indexFinishedAt = time.Now().Unix()
	service.indexedCount = index.Count()
	service.volumeCount = len(index.Volumes())
	return service
}

func (s *Service) Search(query string) []contracts.SearchResult {
	return s.SearchContext(context.Background(), query)
}

func (s *Service) FileIconAssetHandler(next http.Handler) http.Handler {
	if s == nil || s.fileIcons == nil {
		return next
	}
	return s.fileIcons.AssetHandler(next)
}

func (s *Service) ResolveFileIcon(path string) *contracts.IconAsset {
	if s == nil || s.fileIcons == nil {
		return nil
	}
	return s.fileIcons.Resolve(path, false)
}

func (s *Service) LookupCachedFileIcon(path string, isDirectory bool) *contracts.IconAsset {
	if s == nil || s.fileIcons == nil {
		return nil
	}
	return s.fileIcons.LookupCached(strings.TrimSpace(path), isDirectory)
}

func (s *Service) PreloadFileIcon(path string, isDirectory bool) *contracts.IconAsset {
	if s == nil || s.fileIcons == nil {
		return nil
	}
	return s.fileIcons.Resolve(strings.TrimSpace(path), isDirectory)
}

func (s *Service) ResolveFileIconPNG(cacheKey string) ([]byte, bool) {
	if s == nil || s.fileIcons == nil {
		return nil, false
	}
	return s.fileIcons.PNGByKey(cacheKey)
}

func (s *Service) StartIndexing() FileIndexStatus {
	s.startIndexing(true)
	return s.Status()
}

func (s *Service) RebuildIndex() FileIndexStatus {
	s.rebuildIndex()
	return s.Status()
}

func (s *Service) SearchContext(ctx context.Context, query string) []contracts.SearchResult {
	if ctx == nil {
		ctx = context.Background()
	}
	query = strings.TrimSpace(query)
	if len([]rune(query)) < 2 {
		return nil
	}
	if ctx.Err() != nil || s.isClosed() {
		return nil
	}

	started := time.Now()
	s.startIndexingContext(ctx, true)
	index, status := s.currentIndexAndStatus(query)
	if ctx.Err() != nil || s.isClosed() {
		return nil
	}
	if index == nil && !s.hasCheckedCache() && s.tryLoadCachedIndex(ctx) {
		index, status = s.currentIndexAndStatus(query)
	}
	if ctx.Err() != nil || s.isClosed() {
		return nil
	}
	if index == nil {
		s.recordQueryStatus(query, time.Since(started).Milliseconds(), 0)
		if shouldReturnCoverageHintResult(status) {
			return []contracts.SearchResult{coverageHintResult(query, status)}
		}
		return nil
	}

	var rawResults []rawResult
	if contextual, ok := index.(contextFileIndex); ok {
		rawResults = contextual.SearchContext(ctx, query, int(defaultMaxResults)*4)
	} else {
		rawResults = index.Search(query, int(defaultMaxResults)*4)
	}
	if ctx.Err() != nil {
		return nil
	}
	s.setLastError(nil)
	filter := s.currentFilter()
	selected := make([]rawResult, 0, minInt(len(rawResults), int(defaultMaxResults)))
	seen := make(map[string]bool, len(rawResults))
	for _, raw := range rawResults {
		if ctx.Err() != nil {
			return nil
		}
		fullPath := strings.TrimSpace(raw.Path)
		if fullPath == "" {
			continue
		}
		key := strings.ToLower(fullPath)
		if seen[key] {
			continue
		}
		if filter.Excludes(fullPath) {
			continue
		}
		seen[key] = true
		selected = append(selected, raw)
		if len(selected) >= int(defaultMaxResults) {
			break
		}
	}
	results := make([]contracts.SearchResult, len(selected))
	for i, raw := range selected {
		if ctx.Err() != nil {
			return nil
		}
		// Zero-I/O hot path: never call os.Stat or SHGetFileInfoW during search.
		// File icons are matched instantaneously via built-in extension icons, and
		// preview size/mtime metadata is fetched asynchronously only for the selected item.
		results[i] = fileToResult(raw, fileScore(raw, query))
	}
	sort.SliceStable(results, func(i, j int) bool {
		return results[i].Score > results[j].Score
	})
	s.recordQueryStatus(query, time.Since(started).Milliseconds(), len(results))
	return results
}

func (s *Service) ApplyPolicy(policy FileSearchPolicy) {
	policy = NormalizeFileSearchPolicy(policy)
	filter := newFileSearchFilter(policy)
	s.mu.Lock()
	s.policy = policy
	s.filter = filter
	builder := s.builder
	s.mu.Unlock()
	if setter, ok := builder.(policyAwareIndexBuilder); ok {
		setter.ApplyPolicy(policy)
	}
}

func (s *Service) LastError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

func (s *Service) Status() FileIndexStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked("")
}

func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.wg.Wait()
		return
	}
	s.closed = true
	rootCancel := s.rootCancel
	index := s.index
	s.index = nil
	watchCancel := s.watchCancel
	s.watchCancel = nil
	s.watching = false
	s.mu.Unlock()
	if watchCancel != nil {
		watchCancel()
	}
	if rootCancel != nil {
		rootCancel()
	}
	s.wg.Wait()
	s.mu.Lock()
	remaining := s.index
	s.index = nil
	s.mu.Unlock()
	if index != nil {
		index.Close()
	}
	if remaining != nil && remaining != index {
		remaining.Close()
	}
}

func (s *Service) ensureRootContextLocked() context.Context {
	if s.rootCtx == nil {
		s.rootCtx, s.rootCancel = context.WithCancel(context.Background())
	}
	return s.rootCtx
}

func (s *Service) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *Service) hasCheckedCache() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cacheChecked
}

func (s *Service) startIndexing(useCache bool) {
	s.startIndexingContext(context.Background(), useCache)
}

func (s *Service) startIndexingContext(ctx context.Context, useCache bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.closed || s.indexStarted || s.index != nil {
		s.mu.Unlock()
		return
	}
	rootCtx := s.ensureRootContextLocked()
	s.indexStarted = true
	s.indexing = true
	s.indexStartedAt = time.Now().Unix()
	if !useCache {
		s.cacheChecked = true
	}
	builder := s.builder
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()

	if cachedBuilder, ok := builder.(cachedIndexBuilder); useCache && ok {
		cacheCtx, cacheCancel := context.WithCancel(rootCtx)
		stopLink := context.AfterFunc(ctx, cacheCancel)
		result, err := cachedBuilder.CachedIndex(cacheCtx)
		stopLink()
		cacheCancel()
		s.mu.Lock()
		s.cacheChecked = true
		if s.closed || rootCtx.Err() != nil {
			s.indexing = false
			if result.Index != nil {
				result.Index.Close()
			}
			s.mu.Unlock()
			return
		}
		if err == nil && (result.Index != nil || len(result.Entries) > 0) {
			s.applyIndexBuildResultLocked(result, nil)
			s.indexing = true
			volumes := append([]string(nil), result.Volumes...)
			if len(volumes) == 0 && s.index != nil {
				volumes = s.index.Volumes()
			}
			s.mu.Unlock()
			s.startChangeWatcher(builder, volumes)
		} else {
			s.mu.Unlock()
		}
	} else {
		s.mu.Lock()
		s.cacheChecked = true
		s.mu.Unlock()
	}

	s.mu.Lock()
	if s.closed || rootCtx.Err() != nil {
		s.indexing = false
		s.mu.Unlock()
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		result, err := builder.Build(rootCtx)
		s.mu.Lock()
		s.indexing = false
		s.indexFinishedAt = time.Now().Unix()
		if s.closed || rootCtx.Err() != nil {
			if result.Index != nil {
				result.Index.Close()
			}
			s.mu.Unlock()
			return
		}
		s.applyIndexBuildResultLocked(result, err)
		volumes := append([]string(nil), result.Volumes...)
		if len(volumes) == 0 && s.index != nil {
			volumes = s.index.Volumes()
		}
		s.mu.Unlock()
		s.startChangeWatcher(builder, volumes)
	}()
}

func (s *Service) rebuildIndex() {
	s.mu.Lock()
	if s.closed || s.indexing {
		s.mu.Unlock()
		return
	}
	index := s.index
	s.index = nil
	s.indexStarted = false
	s.cacheChecked = false
	s.indexStartedAt = 0
	s.indexFinishedAt = 0
	s.indexErrors = nil
	s.requiresAdmin = false
	s.elevated = false
	s.volumeCount = 0
	s.indexedCount = 0
	watchCancel := s.watchCancel
	s.watchCancel = nil
	s.watching = false
	s.mu.Unlock()
	if watchCancel != nil {
		watchCancel()
	}
	if index != nil {
		index.Close()
	}
	s.startIndexing(false)
}

func (s *Service) tryLoadCachedIndex(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	s.mu.Lock()
	if s.closed || s.index != nil {
		ready := !s.closed && s.index != nil
		s.mu.Unlock()
		return ready
	}
	rootCtx := s.ensureRootContextLocked()
	builder := s.builder
	s.mu.Unlock()
	cachedBuilder, ok := builder.(cachedIndexBuilder)
	if !ok {
		s.mu.Lock()
		s.cacheChecked = true
		s.mu.Unlock()
		return false
	}
	cacheCtx, cacheCancel := context.WithCancel(rootCtx)
	stopLink := context.AfterFunc(ctx, cacheCancel)
	result, err := cachedBuilder.CachedIndex(cacheCtx)
	stopLink()
	cacheCancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cacheChecked = true
	if s.closed || rootCtx.Err() != nil {
		if result.Index != nil {
			result.Index.Close()
		}
		return false
	}
	if err != nil || (result.Index == nil && len(result.Entries) == 0) {
		return false
	}
	if s.index != nil {
		if result.Index != nil {
			result.Index.Close()
		}
		return true
	}
	s.applyIndexBuildResultLocked(result, nil)
	return s.index != nil
}

func (s *Service) startChangeWatcher(builder indexBuilder, volumes []string) {
	batchWatcher, hasBatch := builder.(batchChangeWatchingIndexBuilder)
	watcher, hasSingle := builder.(changeWatchingIndexBuilder)
	if (!hasBatch && !hasSingle) || len(volumes) == 0 {
		return
	}
	s.mu.Lock()
	if s.closed || s.watching || s.index == nil {
		s.mu.Unlock()
		return
	}
	rootCtx := s.ensureRootContextLocked()
	if rootCtx.Err() != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(rootCtx)
	s.watchCancel = cancel
	s.watching = true
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		var err error
		if hasBatch {
			err = batchWatcher.WatchChangeBatches(ctx, volumes, s.applyChangedPaths)
		} else {
			err = watcher.WatchChanges(ctx, volumes, s.applyChangedPath)
		}
		if err != nil && ctx.Err() == nil {
			s.mu.Lock()
			s.lastErr = err.Error()
			s.indexErrors = append(s.indexErrors, err.Error())
			s.watching = false
			s.watchCancel = nil
			s.mu.Unlock()
			return
		}
		s.mu.Lock()
		s.watchCancel = nil
		s.watching = false
		s.mu.Unlock()
	}()
}

func (s *Service) applyChangedPath(raw rawResult) {
	s.applyChangedPaths([]rawResult{raw})
}

func (s *Service) applyChangedPaths(raws []rawResult) {
	if len(raws) == 0 {
		return
	}
	filter := s.currentFilter()
	filtered := make([]rawResult, 0, len(raws))
	for _, raw := range raws {
		cleaned, ok := normalizeLineFileRawResult(raw)
		if !ok {
			continue
		}
		if filter.Excludes(cleaned.Path) {
			continue
		}
		filtered = append(filtered, cleaned)
	}
	if len(filtered) == 0 {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	index := s.index
	mutable, ok := index.(mutableFileIndex)
	s.mu.Unlock()
	if !ok || mutable == nil {
		return
	}
	added, err := mutable.AppendRawResults(filtered)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if err != nil {
		s.lastErr = err.Error()
		s.indexErrors = append(s.indexErrors, err.Error())
		return
	}
	if added != 0 {
		s.indexedCount += added
		if s.indexedCount < 0 {
			s.indexedCount = 0
		}
		s.lastErr = ""
	}
}

func (s *Service) applyIndexBuildResultLocked(result IndexBuildResult, err error) {
	s.indexErrors = append([]string(nil), result.Errors...)
	if result.RequiresElevation || result.Elevated {
		s.requiresAdmin = result.RequiresElevation
		s.elevated = result.Elevated
	}
	if len(result.Volumes) > 0 {
		s.volumeCount = len(result.Volumes)
	}
	index := result.Index
	if index == nil && len(result.Entries) > 0 {
		index = newMemoryIndex(result.Entries, result.Volumes)
	}
	if err != nil {
		if errText := strings.TrimSpace(err.Error()); errText != "" {
			s.lastErr = errText
			s.indexErrors = append(s.indexErrors, errText)
		}
		if index == nil {
			return
		}
	}
	if index == nil {
		if result.IndexedCount > 0 {
			s.indexedCount = result.IndexedCount
		}
		return
	}
	previous := s.index
	s.index = index
	if previous != nil && previous != index {
		previous.Close()
	}
	if result.IndexedCount > 0 {
		s.indexedCount = result.IndexedCount
	} else {
		s.indexedCount = index.Count()
	}
	if s.volumeCount == 0 {
		s.volumeCount = len(index.Volumes())
	}
	if s.indexedCount > 0 && err == nil {
		s.lastErr = ""
	}
}

func (s *Service) currentIndexAndStatus(query string) (fileIndex, FileIndexStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.index, s.statusLocked(query)
}

func (s *Service) statusLocked(query string) FileIndexStatus {
	if strings.TrimSpace(query) == "" {
		query = s.lastQuery
	}
	ready := s.index != nil && s.indexedCount > 0
	status := FileIndexStatus{
		Ready:           ready,
		Provider:        fileIndexProvider,
		Indexing:        s.indexing,
		IndexedCount:    s.indexedCount,
		VolumeCount:     s.volumeCount,
		RequiresAdmin:   s.requiresAdmin,
		Elevated:        s.elevated,
		IndexStartedAt:  s.indexStartedAt,
		IndexFinishedAt: s.indexFinishedAt,
		LastError:       s.lastErr,
		LastQuery:       s.lastQuery,
		LastElapsedMs:   s.lastElapsedMs,
		LastResultCount: s.lastResultCount,
		LastUpdatedAt:   s.lastUpdatedAt,
		PolicyErrors:    s.filter.Errors(),
	}
	status.CoverageHint = fileIndexCoverageHint(status, append([]string(nil), s.indexErrors...), query)
	return status
}

func (s *Service) currentFilter() fileSearchFilter {
	s.mu.Lock()
	filter := s.filter
	s.mu.Unlock()
	return filter
}

func (s *Service) excludesPath(path string) bool {
	return s.currentFilter().Excludes(path)
}

func (s *Service) applyPolicyToBuilder(policy FileSearchPolicy) {
	if setter, ok := s.builder.(policyAwareIndexBuilder); ok {
		setter.ApplyPolicy(policy)
	}
}

func (s *Service) setLastError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		s.lastErr = ""
		return
	}
	s.lastErr = err.Error()
}

func (s *Service) recordQueryStatus(query string, elapsedMs int64, resultCount int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastQuery = query
	s.lastElapsedMs = elapsedMs
	s.lastResultCount = resultCount
	s.lastUpdatedAt = time.Now().Unix()
}

func newMemoryIndex(entries []rawResult, volumes []string) *memoryIndex {
	cleaned := make([]rawResult, 0, len(entries))
	seen := map[string]bool{}
	for _, entry := range entries {
		if entry.Removed {
			continue
		}
		entry.Name = strings.TrimSpace(entry.Name)
		entry.Path = filepath.Clean(strings.TrimSpace(entry.Path))
		if entry.Path == "." || entry.Path == "" {
			continue
		}
		if entry.Name == "" {
			entry.Name = filepath.Base(entry.Path)
		}
		key := strings.ToLower(entry.Path)
		if seen[key] {
			continue
		}
		seen[key] = true
		cleaned = append(cleaned, entry)
	}
	index := &memoryIndex{
		entries: cleaned,
		volumes: append([]string(nil), volumes...),
	}
	return index
}

func (s *memoryIndex) Search(query string, limit int) []rawResult {
	return s.SearchContext(context.Background(), query, limit)
}

func (s *memoryIndex) SearchContext(ctx context.Context, query string, limit int) []rawResult {
	if s == nil || limit <= 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	normalized := strings.ToLower(strings.TrimSpace(query))
	if len([]rune(normalized)) < 2 {
		return nil
	}
	tokens := strings.Fields(normalized)
	scored := make([]scoredRawResult, 0, minInt(limit*4, len(s.entries)))
	for index, entry := range s.entries {
		if index&2047 == 0 && ctx.Err() != nil {
			return nil
		}
		lowerName := strings.ToLower(entry.Name)
		lowerPath := strings.ToLower(entry.Path)
		if !matchesFileTokens(lowerName, lowerPath, normalized, tokens) {
			continue
		}
		item := scoredRawResult{raw: entry, score: fileScoreLower(lowerName, lowerPath, normalized)}
		if len(scored) < limit*4 {
			scored = append(scored, item)
			continue
		}
		replaceIndex := -1
		replaceScore := item.score
		for i, existing := range scored {
			if existing.score < replaceScore {
				replaceIndex = i
				replaceScore = existing.score
			}
		}
		if replaceIndex >= 0 {
			scored[replaceIndex] = item
		}
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score == scored[j].score {
			return strings.ToLower(scored[i].raw.Path) < strings.ToLower(scored[j].raw.Path)
		}
		return scored[i].score > scored[j].score
	})
	if len(scored) > limit {
		scored = scored[:limit]
	}
	results := make([]rawResult, 0, len(scored))
	for _, item := range scored {
		results = append(results, item.raw)
	}
	return results
}

func (s *memoryIndex) Count() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.entries)
}

func (s *memoryIndex) Volumes() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.volumes...)
}

func (s *memoryIndex) Close() {}

func (s *memoryIndex) AppendRawResults(entries []rawResult) (int, error) {
	if s == nil || len(entries) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	indexByKey := make(map[string]int, len(s.entries))
	for i, existing := range s.entries {
		indexByKey[strings.ToLower(filepath.Clean(existing.Path))] = i
	}
	removedKeys := map[string]bool{}
	delta := 0
	for _, entry := range entries {
		entry, ok := normalizeLineFileRawResult(entry)
		if !ok {
			continue
		}
		key := strings.ToLower(filepath.Clean(entry.Path))
		if entry.Removed {
			if _, exists := indexByKey[key]; exists {
				delete(indexByKey, key)
				removedKeys[key] = true
				delta--
			}
			continue
		}
		delete(removedKeys, key)
		if _, exists := indexByKey[key]; exists {
			continue
		}
		indexByKey[key] = len(s.entries)
		s.entries = append(s.entries, entry)
		volume := filepath.VolumeName(entry.Path)
		if volume != "" {
			volume += string(filepath.Separator)
			hasVolume := false
			for _, existing := range s.volumes {
				if strings.EqualFold(existing, volume) {
					hasVolume = true
					break
				}
			}
			if !hasVolume {
				s.volumes = append(s.volumes, volume)
			}
		}
		delta++
	}
	if len(removedKeys) > 0 {
		kept := s.entries[:0]
		for _, existing := range s.entries {
			key := strings.ToLower(filepath.Clean(existing.Path))
			if removedKeys[key] {
				continue
			}
			kept = append(kept, existing)
		}
		s.entries = kept
	}
	return delta, nil
}

func fileToResult(raw rawResult, score float64) contracts.SearchResult {
	fullPath := filepath.Clean(raw.Path)
	name := strings.TrimSpace(raw.Name)
	if name == "" {
		name = filepath.Base(fullPath)
	}
	dir := filepath.Dir(fullPath)
	extension := strings.TrimPrefix(filepath.Ext(name), ".")
	lowerExt := strings.ToLower(extension)

	kind := "文件"
	tags := []string{"文件", "Fancun 索引"}
	icon := "file"
	if raw.IsDirectory {
		kind = "目录"
		icon = "folder"
		tags[0] = "目录"
	} else if extension != "" {
		tags = append(tags, strings.ToUpper(extension))
	}

	meta := []contracts.LabelValue{{Label: "类型", Value: kind}}
	if !raw.IsDirectory && extension != "" {
		meta = append(meta, contracts.LabelValue{Label: "扩展名", Value: "." + lowerExt})
	}
	meta = append(meta,
		contracts.LabelValue{Label: "来源", Value: fileIndexProvider},
		contracts.LabelValue{Label: "路径", Value: fullPath},
	)

	payload := map[string]interface{}{
		"path":        fullPath,
		"source":      fileIndexProvider,
		"kind":        kind,
		"isDirectory": raw.IsDirectory,
	}
	if !raw.IsDirectory && lowerExt != "" {
		payload["extension"] = lowerExt
	}
	return contracts.SearchResult{
		ID:       "file-fancun-" + stableID(fullPath),
		Type:     contracts.ResultFile,
		Title:    name,
		Subtitle: dir,
		Detail:   fullPath,
		Icon:     icon,
		Score:    score,
		Tags:     tags,
		Payload:  payload,
		Preview: contracts.PreviewDescriptor{
			Kind:     contracts.PreviewText,
			Title:    name,
			Subtitle: "Fancun 文件索引",
			Text:     fullPath,
			Meta:     meta,
		},
		Actions: []contracts.PreviewAction{
			{
				ID:       "open",
				Label:    "打开",
				Icon:     "open",
				Kind:     contracts.ActionOpen,
				Shortcut: "Enter",
				Payload:  map[string]interface{}{"path": fullPath},
				Feedback: &contracts.ActionFeedback{SuccessLabel: "已打开", DurationMS: 1400},
			},
			{ID: "open_parent", Label: "打开所在文件夹", Icon: "folder", Kind: contracts.ActionOpenParent, Shortcut: "Ctrl+Enter", Payload: map[string]interface{}{"path": fullPath}},
			contracts.CopyAction("copy_path", "复制路径", fullPath, "Ctrl+Shift+C"),
		},
	}
}

// InspectPreviewMeta performs an on-demand os.Stat for the currently selected preview item.
func InspectPreviewMeta(path string, isDirectory bool) []contracts.LabelValue {
	fullPath := filepath.Clean(strings.TrimSpace(path))
	if fullPath == "" || fullPath == "." {
		return nil
	}
	metadata := inspectFileMetadata(fullPath)
	if !metadata.Available && isDirectory {
		metadata.Kind = "目录"
		metadata.IsDirectory = true
	}
	return filePreviewMeta(fullPath, metadata)
}

func inspectFileMetadata(path string) fileMetadata {
	metadata := fileMetadata{Kind: "文件"}
	info, err := os.Stat(path)
	if err != nil {
		metadata.Error = "元数据不可用"
		return metadata
	}
	metadata.Available = true
	metadata.IsDirectory = info.IsDir()
	if metadata.IsDirectory {
		metadata.Kind = "目录"
	} else {
		metadata.SizeBytes = info.Size()
		metadata.SizeLabel = formatFileSize(info.Size())
	}
	metadata.Modified = info.ModTime()
	metadata.ModifiedISO = info.ModTime().Format(time.RFC3339)
	return metadata
}

func filePreviewMeta(path string, metadata fileMetadata) []contracts.LabelValue {
	meta := []contracts.LabelValue{{Label: "类型", Value: metadata.Kind}}
	if metadata.Available {
		if metadata.SizeLabel != "" {
			meta = append(meta, contracts.LabelValue{Label: "大小", Value: metadata.SizeLabel})
		}
		if !metadata.Modified.IsZero() {
			meta = append(meta, contracts.LabelValue{Label: "修改时间", Value: metadata.Modified.Local().Format("2006-01-02 15:04")})
		}
	} else {
		meta = append(meta, contracts.LabelValue{Label: "元数据", Value: metadata.Error})
	}
	meta = append(meta,
		contracts.LabelValue{Label: "来源", Value: fileIndexProvider},
		contracts.LabelValue{Label: "路径", Value: path},
	)
	return meta
}

func formatFileSize(size int64) string {
	if size < 0 {
		return ""
	}
	const unit = 1024
	if size < unit {
		return formatInt(size) + " B"
	}
	value := float64(size)
	for _, suffix := range []string{"KiB", "MiB", "GiB", "TiB"} {
		value = value / unit
		if value < unit {
			return strings.TrimRight(strings.TrimRight(formatFloat(value), "0"), ".") + " " + suffix
		}
	}
	return strings.TrimRight(strings.TrimRight(formatFloat(value), "0"), ".") + " PiB"
}

func formatInt(value int64) string {
	return strconv.FormatInt(value, 10)
}

func formatFloat(value float64) string {
	return strconv.FormatFloat(value, 'f', 1, 64)
}

func fileScore(raw rawResult, query string) float64 {
	name := strings.ToLower(raw.Name)
	path := strings.ToLower(raw.Path)
	query = strings.ToLower(strings.TrimSpace(query))
	return fileScoreLower(name, path, query)
}

func matchesFileTokens(lowerName string, lowerPath string, normalized string, tokens []string) bool {
	py := pinyin.Initials(lowerName)
	if len(tokens) <= 1 {
		return strings.Contains(lowerName, normalized) ||
			strings.Contains(lowerPath, normalized) ||
			(py != "" && strings.Contains(py, normalized))
	}
	for _, tok := range tokens {
		if !strings.Contains(lowerName, tok) &&
			!strings.Contains(lowerPath, tok) &&
			(py == "" || !strings.Contains(py, tok)) {
			return false
		}
	}
	return true
}

func fileScoreLower(name string, path string, query string) float64 {
	if name == query {
		return 95
	}
	if strings.HasPrefix(name, query) {
		return 88
	}
	if strings.Contains(name, query) {
		return 72
	}
	py := pinyin.Initials(name)
	if tokens := strings.Fields(query); len(tokens) >= 2 {
		allInName := true
		inOrder := true
		usedPinyin := false
		prevPos := 0
		nameHits := 0
		for i, tok := range tokens {
			idx := strings.Index(name, tok)
			if idx >= 0 {
				nameHits++
				if i > 0 && !usedPinyin && idx < prevPos {
					inOrder = false
				}
				prevPos = idx + len(tok)
				continue
			}
			if py != "" {
				if pidx := strings.Index(py, tok); pidx >= 0 {
					usedPinyin = true
					nameHits++
					if i > 0 && pidx < prevPos {
						inOrder = false
					}
					prevPos = pidx + len(tok)
					continue
				}
			}
			allInName = false
			if !strings.Contains(path, tok) {
				return 30
			}
		}
		if allInName {
			score := 76.0
			if usedPinyin {
				score = 70.0
			}
			if strings.HasPrefix(name, tokens[0]) || (py != "" && strings.HasPrefix(py, tokens[0])) {
				if usedPinyin {
					score = 78.0
				} else {
					score = 86.0
				}
			}
			if inOrder {
				score += 4.0
			}
			return score
		}
		if nameHits > 0 {
			return 64.0 + float64(minInt(nameHits, 4))
		}
		return 50.0
	}
	if py != "" && strings.Contains(py, query) {
		if py == query {
			return 84
		}
		if strings.HasPrefix(py, query) {
			return 78
		}
		return 68
	}
	if strings.Contains(path, query) {
		return 52
	}
	return 30
}

func shouldReturnCoverageHintResult(status FileIndexStatus) bool {
	return !status.Ready || status.Indexing
}

func isPathLikeQuery(query string) bool {
	return strings.ContainsAny(query, `\/`) || strings.Contains(query, ":")
}

func fileIndexCoverageHint(status FileIndexStatus, indexErrors []string, query string) string {
	if status.RequiresAdmin && !status.Elevated && !status.Ready {
		return "搜索服务未安装。请安装搜索服务后再搜索本机文件。"
	}
	if status.IndexStartedAt == 0 && !status.Ready && !status.Indexing {
		return "Fancun 文件索引尚未启动；应用启动后会自动建立，也可通过首次文件搜索触发。"
	}
	if status.Indexing && !status.Ready {
		return "Fancun 文件索引正在建立；完成后会返回本机文件结果。"
	}
	if strings.TrimSpace(status.LastError) != "" && status.IndexedCount == 0 {
		return "Fancun 文件索引不可用：" + status.LastError
	}
	if !status.Ready {
		return "Fancun 文件索引尚未就绪；NTFS USN/MFT 读取可能需要更高权限。"
	}
	if status.Indexing {
		return "Fancun 文件索引可用；后台正在刷新。"
	}
	if status.RequiresAdmin && !status.Elevated {
		return "搜索服务未运行；当前索引可搜索，后台刷新需安装搜索服务。"
	}
	if len(indexErrors) > 0 {
		return "Fancun 文件索引已完成，部分磁盘未纳入索引：" + strings.Join(indexErrors, "；")
	}
	return ""
}

func coverageHintResult(query string, status FileIndexStatus) contracts.SearchResult {
	hint := status.CoverageHint
	if hint == "" {
		hint = fileIndexCoverageHint(status, nil, query)
	}
	if hint == "" {
		hint = "Fancun 文件索引没有返回文件结果。"
	}
	title := "文件索引未命中"
	subtitle := "文件搜索索引提示"
	previewSubtitle := "没有返回文件结果"
	if status.RequiresAdmin && !status.Elevated && !status.Ready {
		title = "搜索服务未安装"
		subtitle = "安装后可搜索本机文件"
		previewSubtitle = "等待安装"
	} else if status.RequiresAdmin && !status.Elevated {
		title = "文件索引可用"
		subtitle = "搜索服务未运行"
		previewSubtitle = "可搜索"
	} else if status.Indexing && !status.Ready {
		title = "文件索引正在建立"
		subtitle = "索引完成后会返回本机文件结果"
		previewSubtitle = "索引中"
	} else if status.Indexing {
		title = "文件索引可用"
		subtitle = "后台正在刷新"
		previewSubtitle = "可搜索"
	} else if !status.Ready {
		title = "文件索引尚未就绪"
		subtitle = "文件搜索索引提示"
		previewSubtitle = "尚未就绪"
	}
	return contracts.SearchResult{
		ID:       "file-search-coverage-hint",
		Type:     contracts.ResultSettings,
		Title:    title,
		Subtitle: subtitle,
		Detail:   hint,
		Icon:     "settings",
		Score:    38,
		Tags:     []string{"文件", "索引", "诊断"},
		Payload: map[string]interface{}{
			"query":        query,
			"coverageHint": hint,
		},
		Preview: contracts.PreviewDescriptor{
			Kind:     contracts.PreviewText,
			Title:    title,
			Subtitle: previewSubtitle,
			Text:     hint,
			Meta: []contracts.LabelValue{
				{Label: "查询", Value: query},
				{Label: "最近状态", Value: status.LastQuery},
			},
		},
		Actions: coverageHintActions(hint, query, status),
	}
}

func coverageHintActions(hint string, query string, status FileIndexStatus) []contracts.PreviewAction {
	actions := []contracts.PreviewAction{
		contracts.CopyAction("copy_file_index_hint", "复制提示", hint, ""),
	}
	if strings.TrimSpace(query) != "" {
		actions = append(actions, contracts.CopyAction("copy_file_index_query", "复制查询", query, ""))
	}
	if status.RequiresAdmin && !status.Elevated {
		actions = append([]contracts.PreviewAction{installFileSearchServiceAction()}, actions...)
	}
	return actions
}

func installFileSearchServiceAction() contracts.PreviewAction {
	return contracts.PreviewAction{
		ID:       "install_file_search_service",
		Label:    "安装搜索服务",
		Icon:     "shield",
		Kind:     contracts.ActionRun,
		Feedback: &contracts.ActionFeedback{SuccessLabel: "正在安装搜索服务", DurationMS: 1800},
		Payload: map[string]interface{}{
			"source": "file_search",
		},
	}
}

func stableID(value string) string {
	sum := sha1.Sum([]byte(strings.ToLower(value)))
	return hex.EncodeToString(sum[:])[:12]
}

func minInt(left int, right int) int {
	if left < right {
		return left
	}
	return right
}

type noopIndexBuilder struct{}

func (noopIndexBuilder) Build(ctx context.Context) (IndexBuildResult, error) {
	return IndexBuildResult{}, nil
}
