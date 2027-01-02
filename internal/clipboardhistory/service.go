package clipboardhistory

import (
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fancun/internal/appdb"
	"fancun/internal/capturehistory"
	"fancun/internal/contracts"
	"fancun/internal/imagepreview"
	"fancun/internal/qrscan"
)

type EntryType string

const (
	EntryText  EntryType = "text"
	EntryImage EntryType = "image"
)

var errClipboardUnsupported = errors.New("system clipboard is only supported on windows")

var historySaveDebounceDelay = 600 * time.Millisecond

func WriteImageToSystemClipboard(path string) error {
	return writeImageToSystemClipboard(path)
}

func WritePNGToSystemClipboard(data []byte) error {
	return writePNGToSystemClipboard(data)
}

func WriteTextToSystemClipboard(text string) error {
	return writeTextToSystemClipboard(text)
}

type Entry struct {
	ID              string    `json:"id"`
	Type            EntryType `json:"type"`
	Text            string    `json:"text"`
	ImagePath       string    `json:"imagePath,omitempty"`
	ThumbnailPath   string    `json:"thumbnailPath,omitempty"`
	ThumbnailWidth  int       `json:"thumbnailWidth,omitempty"`
	ThumbnailHeight int       `json:"thumbnailHeight,omitempty"`
	ThumbnailBytes  int64     `json:"thumbnailBytes,omitempty"`
	CreatedAt       int64     `json:"createdAt"`
	Pinned          bool      `json:"pinned"`
	Signature       string    `json:"signature"`
	ContentType     string    `json:"contentType"`
	Source          string    `json:"source"`
	Summary         string    `json:"summary"`
	Width           int       `json:"width,omitempty"`
	Height          int       `json:"height,omitempty"`
	Bytes           int64     `json:"bytes,omitempty"`
	Tags            []string  `json:"tags,omitempty"`
}

type Status struct {
	Path             string  `json:"path"`
	ImageDir         string  `json:"imageDir"`
	ThumbnailDir     string  `json:"thumbnailDir,omitempty"`
	Count            int     `json:"count"`
	PinnedCount      int     `json:"pinnedCount"`
	ImageCount       int     `json:"imageCount"`
	ThumbnailCount   int     `json:"thumbnailCount"`
	ThumbnailBytes   int64   `json:"thumbnailBytes"`
	LastEntryAt      int64   `json:"lastEntryAt,omitempty"`
	LastSaveError    string  `json:"lastSaveError,omitempty"`
	WatcherEnabled   bool    `json:"watcherEnabled"`
	WatcherRunning   bool    `json:"watcherRunning"`
	LastWatcherAt    int64   `json:"lastWatcherAt,omitempty"`
	LastWatcherError string  `json:"lastWatcherError,omitempty"`
	Entries          []Entry `json:"entries,omitempty"`
}

type CollectCurrentResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Entry   Entry  `json:"entry,omitempty"`
	Status  Status `json:"status"`
}

type RetentionResult struct {
	OK             bool  `json:"ok"`
	RetentionDays  int   `json:"retentionDays"`
	KeepPinned     bool  `json:"keepPinned"`
	CutoffAt       int64 `json:"cutoffAt,omitempty"`
	Removed        int   `json:"removed"`
	RemovedImages  int   `json:"removedImages"`
	Kept           int   `json:"kept"`
	KeptPinned     int   `json:"keptPinned"`
	RemainingCount int   `json:"remainingCount"`
	AppliedAt      int64 `json:"appliedAt"`
}

type thumbnailBackfillResult struct {
	Created int
	Skipped int
	Failed  int
}

type changeHandlerEntry struct {
	id uint64
	fn func()
}

type Service struct {
	mu                    sync.RWMutex
	path                  string
	imageDir              string
	thumbnailDir          string
	entries               []Entry
	maxEntries            int
	lastError             string
	watcherEnabled        bool
	watcherRunning        bool
	watcherPrimed         bool
	lastWatcherAt         int64
	lastWatcherError      string
	lastWatcherSignature  string
	watcherStop           chan struct{}
	watcherDone           chan struct{}
	clipboardReader       func(string, string) (Entry, error)
	textWriter            func(string) error
	watcherSourceOverride string
	captureSink           CaptureSink
	observers             []func(Entry)
	nextChangeHandlerID   uint64
	changeHandlers        []changeHandlerEntry
	deleteHandlers        []func([]string)
	saveDirty             bool
	saveScheduled         bool
	dirtyUpserts          map[string]Entry
	dirtyDeletes          map[string]struct{}
	thumbStatsMu          sync.Mutex
	thumbStatsValid       bool
	thumbCount            int
	thumbBytes            int64
}

const maxClipboardTextBytes = 1024 * 1024

type CaptureSink interface {
	AddPNG(data []byte, width int, height int, source string, savedPath string, actions []string) capturehistory.Status
}

func NewService(captureSinks ...CaptureSink) *Service {
	service := NewServiceWithPath(defaultHistoryPath())
	if len(captureSinks) > 0 {
		service.captureSink = captureSinks[0]
	}
	return service
}

func NewServiceWithPath(path string) *Service {
	return NewServiceWithPaths(path, defaultImageDir(path))
}

func NewServiceWithPaths(path string, imageDir string) *Service {
	service := &Service{
		path:            path,
		imageDir:        imageDir,
		thumbnailDir:    defaultThumbnailDir(imageDir),
		maxEntries:      200,
		clipboardReader: readSystemClipboardEntry,
		textWriter:      writeTextToSystemClipboard,
	}
	service.load()
	return service
}

func BackfillThumbnails(service *Service) {
	if service == nil {
		return
	}
	service.ensureThumbnails()
}

func RegisterDeleteHandler(service *Service, handler func([]string)) {
	if service == nil || handler == nil {
		return
	}
	service.mu.Lock()
	service.deleteHandlers = append(service.deleteHandlers, handler)
	service.mu.Unlock()
}

func (s *Service) Status() Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.statusLocked(false)
}

func (s *Service) List(query string, limit int) []Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listLocked(query, limit)
}

func RegisterEntryObserver(service *Service, observer func(Entry)) {
	if service == nil {
		return
	}
	service.registerEntryObserver(observer)
}

func (s *Service) registerEntryObserver(observer func(Entry)) {
	if observer == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observers = append(s.observers, observer)
}

func RegisterChangeHandler(service *Service, handler func()) {
	_ = RegisterChangeHandlerWithCleanup(service, handler)
}

func RegisterChangeHandlerWithCleanup(service *Service, handler func()) func() {
	if service == nil || handler == nil {
		return func() {}
	}
	service.mu.Lock()
	service.nextChangeHandlerID++
	id := service.nextChangeHandlerID
	service.changeHandlers = append(service.changeHandlers, changeHandlerEntry{id: id, fn: handler})
	service.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			service.mu.Lock()
			defer service.mu.Unlock()
			for i, item := range service.changeHandlers {
				if item.id == id {
					service.changeHandlers = append(service.changeHandlers[:i], service.changeHandlers[i+1:]...)
					break
				}
			}
		})
	}
}

func (s *Service) AddText(text string, source string) Status {
	entry := makeTextEntry(text, source)
	s.mu.Lock()
	entry = s.addEntryLocked(entry)
	status := s.statusLocked(true)
	s.mu.Unlock()
	s.notifyEntryObservers(entry)
	if entry.ID != "" {
		s.notifyChangeHandlers()
	}
	return status
}

func (s *Service) AddPNG(pngBytes []byte, source string) Status {
	entry, err := s.makeImageEntryFromPNG(pngBytes, source)
	s.mu.Lock()
	if err != nil {
		s.lastError = err.Error()
		status := s.statusLocked(true)
		s.mu.Unlock()
		return status
	}
	entry = s.addEntryLocked(entry)
	status := s.statusLocked(true)
	s.mu.Unlock()
	s.notifyEntryObservers(entry)
	if entry.ID != "" {
		s.notifyChangeHandlers()
	}
	return status
}

func (s *Service) CollectCurrent(source string) Status {
	return s.CollectCurrentEntry(source).Status
}

func (s *Service) CollectCurrentEntry(source string) CollectCurrentResult {
	reader := s.clipboardReader
	if reader == nil {
		reader = readSystemClipboardEntry
	}
	entry, err := reader(s.imageDir, source)
	s.mu.Lock()
	if err != nil {
		if errors.Is(err, errClipboardUnsupported) {
			s.lastError = "当前平台不支持原生剪贴板读取"
		} else {
			s.lastError = err.Error()
		}
		status := s.statusLocked(true)
		message := s.lastError
		s.mu.Unlock()
		return CollectCurrentResult{OK: false, Message: message, Status: status}
	}
	entry = normalizeEntry(entry)
	if !entryIsValid(entry) {
		s.removeEntryFile(entry)
		s.lastError = "当前剪贴板没有可收集的文本或图片"
		status := s.statusLocked(true)
		message := s.lastError
		s.mu.Unlock()
		return CollectCurrentResult{OK: false, Message: message, Status: status}
	}
	s.lastError = ""
	entry = s.addEntryLocked(entry)
	status := s.statusLocked(true)
	s.mu.Unlock()
	s.notifyEntryObservers(entry)
	if entry.ID != "" {
		s.notifyChangeHandlers()
	}
	return CollectCurrentResult{OK: entry.ID != "", Message: "已读取当前剪贴板", Entry: entry, Status: status}
}

func (s *Service) CopyImage(id string) contracts.ActionResult {
	id = strings.TrimSpace(id)
	s.mu.RLock()
	var entry Entry
	for _, candidate := range s.entries {
		if candidate.ID == id {
			entry = candidate
			break
		}
	}
	s.mu.RUnlock()
	if entry.ID == "" {
		return contracts.ActionResult{OK: false, Message: "未找到剪贴板图片"}
	}
	if entry.Type != EntryImage {
		return contracts.ActionResult{OK: false, Message: "该记录不是图片"}
	}
	s.mu.Lock()
	prevSig := s.lastWatcherSignature
	s.lastWatcherSignature = entry.Signature
	s.mu.Unlock()
	if err := writeImageToSystemClipboard(entry.ImagePath); err != nil {
		s.mu.Lock()
		if s.lastWatcherSignature == entry.Signature {
			s.lastWatcherSignature = prevSig
		}
		s.mu.Unlock()
		return contracts.ActionResult{OK: false, Message: err.Error()}
	}
	return contracts.ActionResult{OK: true, Message: "图片已复制"}
}

func (s *Service) CopyText(id string) contracts.ActionResult {
	id = strings.TrimSpace(id)
	s.mu.RLock()
	var entry Entry
	for _, candidate := range s.entries {
		if candidate.ID == id {
			entry = candidate
			break
		}
	}
	writer := s.textWriter
	s.mu.RUnlock()
	if entry.ID == "" {
		return contracts.ActionResult{OK: false, Message: "未找到剪贴板文本"}
	}
	if entry.Type != EntryText {
		return contracts.ActionResult{OK: false, Message: "该记录不是文本"}
	}
	if writer == nil {
		writer = writeTextToSystemClipboard
	}
	sig := entry.Signature
	if sig == "" {
		sig = "txt:" + sha1Hex(entry.Text)
	}
	s.mu.Lock()
	prevSig := s.lastWatcherSignature
	s.lastWatcherSignature = sig
	s.mu.Unlock()
	if err := writer(entry.Text); err != nil {
		s.mu.Lock()
		if s.lastWatcherSignature == sig {
			s.lastWatcherSignature = prevSig
		}
		s.mu.Unlock()
		return contracts.ActionResult{OK: false, Message: err.Error()}
	}
	return contracts.ActionResult{OK: true, Message: "文本已复制"}
}

// SuppressWatcherText records text's signature so an immediate clipboard write
// performed by the UI does not echo back as a new watcher capture.
func (s *Service) SuppressWatcherText(text string) {
	if s == nil || strings.TrimSpace(text) == "" {
		return
	}
	if len(text) > maxClipboardTextBytes {
		text = truncateUTF8Bytes(text, maxClipboardTextBytes)
	}
	sig := "txt:" + sha1Hex(text)
	s.mu.Lock()
	s.lastWatcherSignature = sig
	s.mu.Unlock()
}

// ReadImageBytes returns the raw PNG bytes for an image entry directly from disk,
// avoiding any base64 round-trip for native bitmap decoding.
func (s *Service) ReadImageBytes(id string, preferThumbnail bool) []byte {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	s.mu.RLock()
	var imagePath string
	for _, entry := range s.entries {
		if entry.ID == id && entry.Type == EntryImage {
			imagePath = entry.ImagePath
			if preferThumbnail && entry.ThumbnailPath != "" && fileExists(entry.ThumbnailPath) {
				imagePath = entry.ThumbnailPath
			}
			break
		}
	}
	s.mu.RUnlock()
	if imagePath == "" {
		return nil
	}
	raw, err := os.ReadFile(imagePath)
	if err != nil {
		return nil
	}
	return raw
}

func (s *Service) ImageDataURL(id string) string {
	return s.imageDataURL(id, false)
}

func (s *Service) ThumbnailDataURL(id string) string {
	return s.imageDataURL(id, true)
}

func (s *Service) imageDataURL(id string, preferThumbnail bool) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	s.mu.RLock()
	var imagePath string
	for _, entry := range s.entries {
		if entry.ID == id && entry.Type == EntryImage {
			imagePath = entry.ImagePath
			if preferThumbnail && entry.ThumbnailPath != "" && fileExists(entry.ThumbnailPath) {
				imagePath = entry.ThumbnailPath
			}
			break
		}
	}
	s.mu.RUnlock()
	if imagePath == "" {
		return ""
	}
	raw, err := os.ReadFile(imagePath)
	if err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)
}

func (s *Service) Entry(id string) Entry {
	id = strings.TrimSpace(id)
	if id == "" {
		return Entry{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, entry := range s.entries {
		if entry.ID == id {
			return entry
		}
	}
	return Entry{}
}

func (s *Service) AddImageToCapture(id string) capturehistory.Status {
	entry := s.imageEntry(id)
	if entry.ID == "" {
		return capturehistory.Status{LastCaptureError: "未找到剪贴板图片"}
	}
	if s.captureSink == nil {
		return capturehistory.Status{LastCaptureError: "截图历史服务不可用"}
	}
	raw, err := os.ReadFile(entry.ImagePath)
	if err != nil {
		return capturehistory.Status{LastCaptureError: err.Error()}
	}
	status := s.captureSink.AddPNG(raw, entry.Width, entry.Height, "clipboard_image", "", []string{"clipboard", "image"})
	return status
}

func (s *Service) DecodeImageQRCode(id string) qrscan.Result {
	entry := s.imageEntry(id)
	if entry.ID == "" {
		return qrscan.Result{OK: false, Source: "clipboard_history", Error: "未找到剪贴板图片", DecodedAt: time.Now().Unix()}
	}
	result := qrscan.DecodeImagePath(entry.ImagePath)
	result.Source = "clipboard_history"
	result.ImagePath = entry.ImagePath
	result.Width = entry.Width
	result.Height = entry.Height
	return result
}

func (s *Service) imageEntry(id string) Entry {
	id = strings.TrimSpace(id)
	if id == "" {
		return Entry{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, entry := range s.entries {
		if entry.ID == id && entry.Type == EntryImage {
			return entry
		}
	}
	return Entry{}
}

func (s *Service) ApplyWatcherSettings(privacyMode bool, sourceClipboard bool) Status {
	s.mu.Lock()
	defer s.mu.Unlock()

	enabled := sourceClipboard && !privacyMode
	s.watcherEnabled = enabled
	if enabled {
		s.startWatcherLocked()
	} else {
		if privacyMode {
			s.lastWatcherError = "隐私模式已开启，剪贴板监听已暂停"
		} else {
			s.lastWatcherError = ""
		}
		s.stopWatcherLocked()
	}
	return s.statusLocked(false)
}

func (s *Service) StopWatcher() Status {
	s.mu.Lock()
	s.watcherEnabled = false
	done := s.stopWatcherLocked()
	s.mu.Unlock()
	if done != nil {
		<-done
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveDirty {
		s.flushIncrementalLocked()
	}
	return s.statusLocked(false)
}

func (s *Service) TogglePin(id string) Status {
	id = strings.TrimSpace(id)
	s.mu.Lock()
	changed := false
	var updated Entry
	for i := range s.entries {
		if s.entries[i].ID == id {
			s.entries[i].Pinned = !s.entries[i].Pinned
			updated = s.entries[i]
			changed = true
			break
		}
	}
	if changed && s.path != "" {
		s.markDirtyLocked([]Entry{updated}, nil)
		s.flushIncrementalLocked()
	}
	status := s.statusLocked(true)
	s.mu.Unlock()
	if changed {
		s.notifyChangeHandlers()
	}
	return status
}

func (s *Service) Delete(id string) Status {
	id = strings.TrimSpace(id)
	s.mu.Lock()
	var removedIDs []string
	next := make([]Entry, 0, len(s.entries))
	for _, entry := range s.entries {
		if entry.ID != id {
			next = append(next, entry)
		} else {
			s.removeEntryFile(entry)
			removedIDs = append(removedIDs, entry.ID)
		}
	}
	s.entries = next
	if len(removedIDs) > 0 {
		s.invalidateThumbStats()
		s.markDirtyLocked(nil, removedIDs)
		s.flushIncrementalLocked()
	}
	status := s.statusLocked(true)
	s.mu.Unlock()
	if len(removedIDs) > 0 {
		s.notifyDeleteHandlers(removedIDs)
		s.notifyChangeHandlers()
	}
	return status
}

func (s *Service) ClearUnpinned() Status {
	s.mu.Lock()
	var removedIDs []string
	next := make([]Entry, 0, len(s.entries))
	for _, entry := range s.entries {
		if entry.Pinned {
			next = append(next, entry)
		} else {
			s.removeEntryFile(entry)
			removedIDs = append(removedIDs, entry.ID)
		}
	}
	s.entries = next
	if len(removedIDs) > 0 {
		s.invalidateThumbStats()
		s.markDirtyLocked(nil, removedIDs)
		s.flushIncrementalLocked()
	}
	status := s.statusLocked(true)
	s.mu.Unlock()
	if len(removedIDs) > 0 {
		s.notifyDeleteHandlers(removedIDs)
		s.notifyChangeHandlers()
	}
	return status
}

func (s *Service) ApplyRetentionPolicy(retentionDays int, keepPinned bool) RetentionResult {
	if retentionDays <= 0 {
		retentionDays = 30
	}
	now := time.Now()
	cutoff := now.Add(-time.Duration(retentionDays) * 24 * time.Hour).Unix()
	result := RetentionResult{
		OK:            true,
		RetentionDays: retentionDays,
		KeepPinned:    keepPinned,
		CutoffAt:      cutoff,
		AppliedAt:     now.Unix(),
	}

	s.mu.Lock()
	var removedIDs []string
	next := make([]Entry, 0, len(s.entries))
	for _, entry := range s.entries {
		if keepPinned && entry.Pinned {
			result.Kept++
			result.KeptPinned++
			next = append(next, entry)
			continue
		}
		if entry.CreatedAt == 0 || entry.CreatedAt >= cutoff {
			result.Kept++
			next = append(next, entry)
			continue
		}
		result.Removed++
		removedIDs = append(removedIDs, entry.ID)
		if entry.Type == EntryImage {
			result.RemovedImages++
		}
		s.removeEntryFile(entry)
	}
	s.entries = next
	if len(removedIDs) > 0 {
		s.invalidateThumbStats()
		s.markDirtyLocked(nil, removedIDs)
		s.flushIncrementalLocked()
	}
	result.RemainingCount = len(s.entries)
	s.mu.Unlock()
	if len(removedIDs) > 0 {
		s.notifyDeleteHandlers(removedIDs)
		s.notifyChangeHandlers()
	}
	return result
}

func (s *Service) Search(query string) []contracts.SearchResult {
	query = clipboardQuery(query)
	if len([]rune(query)) < 2 {
		return nil
	}
	entries := s.List(query, 20)
	results := make([]contracts.SearchResult, 0, len(entries))
	normalized := strings.ToLower(query)
	for _, entry := range entries {
		score := scoreEntry(entry, normalized)
		if score <= 0 {
			continue
		}
		results = append(results, entryToResult(entry, score))
	}
	sort.SliceStable(results, func(i, j int) bool {
		return results[i].Score > results[j].Score
	})
	return results
}

func clipboardQuery(query string) string {
	query = strings.TrimSpace(query)
	parts := strings.Fields(query)
	if len(parts) == 0 {
		return ""
	}
	switch strings.ToLower(parts[0]) {
	case "clip", "clipboard", "剪贴板":
		return strings.TrimSpace(strings.TrimPrefix(query, parts[0]))
	default:
		return query
	}
}

func (s *Service) listLocked(query string, limit int) []Entry {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	normalized := strings.ToLower(strings.TrimSpace(query))
	items := make([]Entry, 0, len(s.entries))
	for _, entry := range s.entries {
		if normalized == "" || entryMatches(entry, normalized) {
			items = append(items, entry)
		}
	}
	sortEntries(items)
	if len(items) > limit {
		items = items[:limit]
	}
	return append([]Entry{}, items...)
}

func (s *Service) cachedThumbStats() (int, int64) {
	s.thumbStatsMu.Lock()
	defer s.thumbStatsMu.Unlock()
	if !s.thumbStatsValid {
		s.thumbCount, s.thumbBytes = countFilesInDir(s.thumbnailDir)
		s.thumbStatsValid = true
	}
	return s.thumbCount, s.thumbBytes
}

func (s *Service) invalidateThumbStats() {
	s.thumbStatsMu.Lock()
	s.thumbStatsValid = false
	s.thumbStatsMu.Unlock()
}

func (s *Service) notifyDeleteHandlers(ids []string) {
	if len(ids) == 0 {
		return
	}
	s.mu.RLock()
	handlers := append([]func([]string){}, s.deleteHandlers...)
	s.mu.RUnlock()
	for _, handler := range handlers {
		handler(ids)
	}
}

func (s *Service) statusLocked(includeEntries bool) Status {
	thumbnailCount, thumbnailBytes := s.cachedThumbStats()
	status := Status{
		Path:             firstNonEmpty(appdb.DatabasePathForPath(s.path), s.path),
		ImageDir:         s.imageDir,
		ThumbnailDir:     s.thumbnailDir,
		Count:            len(s.entries),
		ThumbnailCount:   thumbnailCount,
		ThumbnailBytes:   thumbnailBytes,
		LastSaveError:    s.lastError,
		WatcherEnabled:   s.watcherEnabled,
		WatcherRunning:   s.watcherRunning,
		LastWatcherAt:    s.lastWatcherAt,
		LastWatcherError: s.lastWatcherError,
	}
	for _, entry := range s.entries {
		if entry.Pinned {
			status.PinnedCount++
		}
		if entry.Type == EntryImage {
			status.ImageCount++
		}
		if entry.CreatedAt > status.LastEntryAt {
			status.LastEntryAt = entry.CreatedAt
		}
	}
	if includeEntries {
		status.Entries = s.listLocked("", s.maxEntries)
	}
	return status
}

func (s *Service) addEntryLocked(entry Entry) Entry {
	return s.addEntryLockedWithSave(entry, true)
}

func (s *Service) addEntryLockedWithSave(entry Entry, immediateSave bool) Entry {
	entry = normalizeEntry(entry)
	if !entryIsValid(entry) {
		s.removeEntryFile(entry)
		return Entry{}
	}

	next := make([]Entry, 0, len(s.entries)+1)
	for _, existing := range s.entries {
		if existing.Signature == entry.Signature {
			entry.ID = existing.ID
			entry.Pinned = existing.Pinned
			entry.Tags = mergeTags(entry.Tags, existing.Tags)
			if existing.ImagePath != "" && existing.ImagePath != entry.ImagePath {
				s.removeEntryFile(existing)
			}
			continue
		}
		next = append(next, existing)
	}
	if entry.ID == "" {
		entry.ID = stableID(entry.Signature + "|" + time.Unix(entry.CreatedAt, 0).UTC().Format(time.RFC3339Nano))
	}
	if entry.Type == EntryImage {
		s.invalidateThumbStats()
	}
	s.entries = append([]Entry{entry}, next...)
	evictedIDs := s.trimLocked()
	s.markDirtyLocked([]Entry{entry}, evictedIDs)
	if immediateSave {
		s.flushIncrementalLocked()
	} else {
		s.scheduleSaveLocked()
	}
	return entry
}

func (s *Service) load() {
	if s.path == "" {
		return
	}
	entries, ok, err := loadEntriesFromSQLite(s.path)
	if err != nil || !ok {
		return
	}
	for _, entry := range entries {
		entry = normalizeEntry(entry)
		if entryIsValid(entry) {
			s.entries = append(s.entries, entry)
		}
	}
	sortEntries(s.entries)
	if evictedIDs := s.trimLocked(); len(evictedIDs) > 0 {
		s.markDirtyLocked(nil, evictedIDs)
		s.flushIncrementalLocked()
	}
}

func (s *Service) saveLockedWithStatus() {
	s.saveDirty = false
	s.lastError = ""
	if err := s.saveLocked(); err != nil {
		s.lastError = err.Error()
	}
}

func (s *Service) scheduleSaveLocked() {
	if s.path == "" {
		return
	}
	s.lastError = ""
	s.saveDirty = true
	if s.saveScheduled {
		return
	}
	delay := historySaveDebounceDelay
	if delay <= 0 {
		s.saveLockedWithStatus()
		return
	}
	s.saveScheduled = true
	time.AfterFunc(delay, s.runScheduledSave)
}

func (s *Service) markDirtyLocked(upserts []Entry, deleteIDs []string) {
	if s.dirtyUpserts == nil {
		s.dirtyUpserts = map[string]Entry{}
	}
	if s.dirtyDeletes == nil {
		s.dirtyDeletes = map[string]struct{}{}
	}
	for _, entry := range upserts {
		if entry.ID == "" {
			continue
		}
		delete(s.dirtyDeletes, entry.ID)
		s.dirtyUpserts[entry.ID] = entry
	}
	for _, id := range deleteIDs {
		if id == "" {
			continue
		}
		delete(s.dirtyUpserts, id)
		s.dirtyDeletes[id] = struct{}{}
	}
	s.saveDirty = len(s.dirtyUpserts) > 0 || len(s.dirtyDeletes) > 0
}

func (s *Service) flushIncrementalLocked() {
	s.saveDirty = false
	s.lastError = ""
	if s.path == "" {
		s.dirtyUpserts = nil
		s.dirtyDeletes = nil
		return
	}
	upserts := make([]Entry, 0, len(s.dirtyUpserts))
	for _, entry := range s.dirtyUpserts {
		upserts = append(upserts, entry)
	}
	deletes := make([]string, 0, len(s.dirtyDeletes))
	for id := range s.dirtyDeletes {
		deletes = append(deletes, id)
	}
	s.dirtyUpserts = nil
	s.dirtyDeletes = nil
	if len(upserts) == 0 && len(deletes) == 0 {
		return
	}
	if err := upsertAndDeleteClipboardEntriesToSQLite(s.path, upserts, deletes); err != nil {
		s.lastError = err.Error()
	}
}

func (s *Service) runScheduledSave() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saveScheduled = false
	if !s.saveDirty {
		return
	}
	s.flushIncrementalLocked()
}

func (s *Service) saveLocked() error {
	if s.path == "" {
		return nil
	}
	return saveEntriesToSQLite(s.path, s.entries)
}

func (s *Service) trimLocked() []string {
	var removed []string
	for len(s.entries) > s.maxEntries {
		remove := -1
		for i := len(s.entries) - 1; i >= 0; i-- {
			if !s.entries[i].Pinned {
				remove = i
				break
			}
		}
		if remove < 0 {
			break
		}
		removed = append(removed, s.entries[remove].ID)
		s.removeEntryFile(s.entries[remove])
		s.entries = append(s.entries[:remove], s.entries[remove+1:]...)
	}
	if len(removed) > 0 {
		s.invalidateThumbStats()
	}
	return removed
}

func (s *Service) PruneOrphanFiles(minAge time.Duration) int {
	if minAge <= 0 {
		minAge = 10 * time.Minute
	}
	cutoff := time.Now().Add(-minAge)
	s.mu.RLock()
	activeImages := make(map[string]struct{}, len(s.entries))
	activeThumbs := make(map[string]struct{}, len(s.entries))
	for _, entry := range s.entries {
		if entry.ImagePath != "" {
			activeImages[strings.ToLower(filepath.Clean(entry.ImagePath))] = struct{}{}
		}
		if entry.ThumbnailPath != "" {
			activeThumbs[strings.ToLower(filepath.Clean(entry.ThumbnailPath))] = struct{}{}
		}
	}
	imageDir := s.imageDir
	thumbDir := s.thumbnailDir
	s.mu.RUnlock()

	removed := pruneOrphanDir(imageDir, activeImages, cutoff)
	removedThumbs := pruneOrphanDir(thumbDir, activeThumbs, cutoff)
	if removedThumbs > 0 {
		s.invalidateThumbStats()
	}
	return removed + removedThumbs
}

func pruneOrphanDir(dir string, active map[string]struct{}, cutoff time.Time) int {
	if strings.TrimSpace(dir) == "" {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		fullPath := filepath.Clean(filepath.Join(dir, entry.Name()))
		if _, ok := active[strings.ToLower(fullPath)]; ok {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		if os.Remove(fullPath) == nil {
			removed++
		}
	}
	return removed
}

func (s *Service) ensureThumbnails() thumbnailBackfillResult {
	result := thumbnailBackfillResult{}
	s.mu.RLock()
	snapshot := append([]Entry(nil), s.entries...)
	thumbDir := s.thumbnailDir
	s.mu.RUnlock()

	type thumbUpdate struct {
		id              string
		thumbnailPath   string
		thumbnailWidth  int
		thumbnailHeight int
		thumbnailBytes  int64
		clear           bool
	}
	var updates []thumbUpdate
	for _, entry := range snapshot {
		if entry.Type != EntryImage {
			result.Skipped++
			continue
		}
		if entry.ThumbnailPath != "" && fileExists(entry.ThumbnailPath) {
			result.Skipped++
			continue
		}
		if entry.Width > 0 && entry.Height > 0 && entry.Width <= imagepreview.DefaultMaxSide && entry.Height <= imagepreview.DefaultMaxSide {
			if entry.ThumbnailPath != "" {
				updates = append(updates, thumbUpdate{id: entry.ID, clear: true})
			}
			result.Skipped++
			continue
		}
		raw, err := os.ReadFile(entry.ImagePath)
		if err != nil || len(raw) == 0 {
			result.Failed++
			continue
		}
		filename := filepath.Base(entry.ImagePath)
		thumbnailPath, thumbnailWidth, thumbnailHeight, thumbnailBytes := writeThumbnail(raw, thumbDir, filename)
		if thumbnailPath == "" {
			if entry.Width > imagepreview.DefaultMaxSide || entry.Height > imagepreview.DefaultMaxSide {
				result.Failed++
			} else {
				result.Skipped++
				updates = append(updates, thumbUpdate{id: entry.ID, clear: true})
			}
			continue
		}
		updates = append(updates, thumbUpdate{
			id:              entry.ID,
			thumbnailPath:   thumbnailPath,
			thumbnailWidth:  thumbnailWidth,
			thumbnailHeight: thumbnailHeight,
			thumbnailBytes:  thumbnailBytes,
		})
		result.Created++
	}
	if len(updates) == 0 {
		return result
	}
	byID := make(map[string]thumbUpdate, len(updates))
	for _, u := range updates {
		byID[u.id] = u
	}
	s.mu.Lock()
	var changedEntries []Entry
	for i := range s.entries {
		u, ok := byID[s.entries[i].ID]
		if !ok {
			continue
		}
		if u.clear {
			clearThumbnailFields(&s.entries[i])
		} else {
			s.entries[i].ThumbnailPath = u.thumbnailPath
			s.entries[i].ThumbnailWidth = u.thumbnailWidth
			s.entries[i].ThumbnailHeight = u.thumbnailHeight
			s.entries[i].ThumbnailBytes = u.thumbnailBytes
		}
		changedEntries = append(changedEntries, s.entries[i])
	}
	if len(changedEntries) > 0 {
		s.invalidateThumbStats()
		s.markDirtyLocked(changedEntries, nil)
		s.flushIncrementalLocked()
	}
	s.mu.Unlock()
	return result
}

func (s *Service) startWatcherLocked() {
	if s.watcherStop != nil {
		s.watcherRunning = true
		return
	}
	s.watcherPrimed = false
	s.lastWatcherSignature = ""
	s.lastWatcherError = ""
	stop := make(chan struct{})
	done := make(chan struct{})
	s.watcherStop = stop
	s.watcherDone = done
	s.watcherRunning = true
	go s.runWatcher(stop, done)
}

func (s *Service) stopWatcherLocked() chan struct{} {
	done := s.watcherDone
	if s.watcherStop != nil {
		close(s.watcherStop)
		s.watcherStop = nil
	}
	s.watcherDone = nil
	s.watcherRunning = false
	s.watcherPrimed = false
	s.lastWatcherSignature = ""
	return done
}

func (s *Service) runWatcher(stop chan struct{}, done chan struct{}) {
	defer close(done)
	s.pollClipboard(false, false)
	events := make(chan struct{}, 1)
	workerStop := make(chan struct{})
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		for {
			select {
			case <-stop:
				return
			case <-workerStop:
				return
			case <-events:
				s.pollClipboard(true, false)
			}
		}
	}()
	err := watchSystemClipboard(stop, func() {
		select {
		case events <- struct{}{}:
		default:
		}
	})
	close(workerStop)
	<-workerDone
	s.mu.Lock()
	if s.watcherStop == stop {
		if err != nil {
			if errors.Is(err, errClipboardUnsupported) {
				s.lastWatcherError = "当前平台不支持原生剪贴板监听"
			} else {
				s.lastWatcherError = err.Error()
			}
		}
		s.watcherRunning = false
		s.watcherStop = nil
		if s.watcherDone == done {
			s.watcherDone = nil
		}
	}
	s.mu.Unlock()
}

func (s *Service) pollClipboardOnce(recordChange bool) Status {
	return s.pollClipboard(recordChange, true)
}

func (s *Service) pollClipboard(recordChange bool, needStatus bool) Status {
	reader := s.clipboardReader
	if reader == nil {
		reader = readSystemClipboardEntry
	}
	entry, err := reader(s.imageDir, s.watcherSource())
	now := time.Now().Unix()

	s.mu.Lock()
	s.lastWatcherAt = now
	if err != nil {
		if errors.Is(err, errClipboardUnsupported) {
			s.lastWatcherError = "当前平台不支持原生剪贴板监听"
		} else {
			s.lastWatcherError = err.Error()
		}
		var status Status
		if needStatus {
			status = s.statusLocked(false)
		}
		s.mu.Unlock()
		return status
	}
	s.lastWatcherError = ""

	entry = normalizeEntry(entry)
	signature := entry.Signature
	if !entryIsValid(entry) {
		signature = ""
		s.removeEntryFile(entry)
	}
	if !s.watcherPrimed {
		s.watcherPrimed = true
		s.lastWatcherSignature = signature
		if !recordChange {
			s.removeEntryFile(entry)
			var status Status
			if needStatus {
				status = s.statusLocked(false)
			}
			s.mu.Unlock()
			return status
		}
	}
	if signature == "" || signature == s.lastWatcherSignature {
		s.removeEntryFile(entry)
		var status Status
		if needStatus {
			status = s.statusLocked(false)
		}
		s.mu.Unlock()
		return status
	}
	s.lastWatcherSignature = signature
	entry = s.addEntryLockedWithSave(entry, false)
	var status Status
	if needStatus {
		status = s.statusLocked(false)
	}
	s.mu.Unlock()
	s.notifyEntryObservers(entry)
	if entry.ID != "" {
		s.notifyChangeHandlers()
	}
	return status
}

func (s *Service) notifyChangeHandlers() {
	s.mu.RLock()
	handlers := make([]func(), 0, len(s.changeHandlers))
	for _, item := range s.changeHandlers {
		handlers = append(handlers, item.fn)
	}
	s.mu.RUnlock()
	for _, handler := range handlers {
		handler()
	}
}

func (s *Service) notifyEntryObservers(entry Entry) {
	if entry.ID == "" {
		return
	}
	s.mu.RLock()
	observers := append([]func(Entry){}, s.observers...)
	s.mu.RUnlock()
	for _, observer := range observers {
		observer(entry)
	}
}

func (s *Service) watcherSource() string {
	if s.watcherSourceOverride != "" {
		return s.watcherSourceOverride
	}
	return "clipboard_watcher"
}

func makeTextEntry(text string, source string) Entry {
	if strings.TrimSpace(text) == "" {
		return Entry{}
	}
	if len(text) > maxClipboardTextBytes {
		text = truncateUTF8Bytes(text, maxClipboardTextBytes)
	}
	source = strings.TrimSpace(source)
	if source == "" {
		source = "manual"
	}
	signature := "txt:" + sha1Hex(text)
	contentType, tags := classifyText(text)
	return Entry{
		Type:        EntryText,
		Text:        text,
		CreatedAt:   time.Now().Unix(),
		Signature:   signature,
		ContentType: contentType,
		Source:      source,
		Summary:     summarize(text, 120),
		Tags:        tags,
	}
}

func truncateUTF8Bytes(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	cut := maxBytes
	for cut > 0 && (value[cut]&0xC0) == 0x80 {
		cut--
	}
	return value[:cut]
}

func (s *Service) makeImageEntryFromPNG(pngBytes []byte, source string) (Entry, error) {
	return makeImageEntryFromPNG(pngBytes, s.imageDir, source, s.thumbnailDir)
}

func makeImageEntryFromPNG(pngBytes []byte, imageDir string, source string, thumbnailDirs ...string) (Entry, error) {
	pngBytes = append([]byte{}, pngBytes...)
	if len(pngBytes) == 0 {
		return Entry{}, fmt.Errorf("剪贴板图片为空")
	}
	config, err := decodePNGConfig(pngBytes)
	if err != nil {
		return Entry{}, err
	}
	return makeImageEntryWithThumbnail(config.Width, config.Height, pngBytes, nil, imageDir, source, thumbnailDirs...)
}

func makeImageEntryFromImage(img image.Image, pngBytes []byte, imageDir string, source string, thumbnailDirs ...string) (Entry, error) {
	if img == nil {
		return makeImageEntryFromPNG(pngBytes, imageDir, source, thumbnailDirs...)
	}
	bounds := img.Bounds()
	return makeImageEntryWithThumbnail(bounds.Dx(), bounds.Dy(), pngBytes, img, imageDir, source, thumbnailDirs...)
}

func makeImageEntryWithThumbnail(width int, height int, pngBytes []byte, img image.Image, imageDir string, source string, thumbnailDirs ...string) (Entry, error) {
	if len(pngBytes) == 0 {
		return Entry{}, fmt.Errorf("剪贴板图片为空")
	}
	if width <= 0 || height <= 0 {
		return Entry{}, fmt.Errorf("剪贴板图片尺寸无效")
	}
	if imageDir == "" {
		return Entry{}, fmt.Errorf("缺少剪贴板图片目录")
	}
	signature := "img:" + sha1HexBytes(pngBytes)
	filename := stableID(signature+"|"+time.Now().UTC().Format(time.RFC3339Nano)) + ".png"
	path := filepath.Join(imageDir, filename)
	thumbnailDir := defaultThumbnailDir(imageDir)
	if len(thumbnailDirs) > 0 && strings.TrimSpace(thumbnailDirs[0]) != "" {
		thumbnailDir = strings.TrimSpace(thumbnailDirs[0])
	}
	if err := os.MkdirAll(imageDir, 0o755); err != nil {
		return Entry{}, err
	}
	if err := os.WriteFile(path, pngBytes, 0o600); err != nil {
		return Entry{}, err
	}
	var thumbnailPath string
	var thumbnailWidth, thumbnailHeight int
	var thumbnailBytes int64
	if img != nil {
		thumbnailPath, thumbnailWidth, thumbnailHeight, thumbnailBytes = writeThumbnailFromImage(img, thumbnailDir, filename)
	} else {
		thumbnailPath, thumbnailWidth, thumbnailHeight, thumbnailBytes = writeThumbnail(pngBytes, thumbnailDir, filename)
	}
	source = strings.TrimSpace(source)
	if source == "" {
		source = "manual"
	}
	return Entry{
		Type:            EntryImage,
		ImagePath:       path,
		ThumbnailPath:   thumbnailPath,
		ThumbnailWidth:  thumbnailWidth,
		ThumbnailHeight: thumbnailHeight,
		ThumbnailBytes:  thumbnailBytes,
		CreatedAt:       time.Now().Unix(),
		Signature:       signature,
		ContentType:     "image",
		Source:          source,
		Summary:         fmt.Sprintf("剪贴板图片 %dx%d", width, height),
		Width:           width,
		Height:          height,
		Bytes:           int64(len(pngBytes)),
		Tags:            []string{"剪贴板", "图片", fmt.Sprintf("%dx%d", width, height)},
	}, nil
}

func normalizeEntry(entry Entry) Entry {
	entry.ID = strings.TrimSpace(entry.ID)
	if entry.Type != EntryImage {
		entry.Type = EntryText
	}
	if entry.Type == EntryText && strings.TrimSpace(entry.Text) == "" {
		entry.Text = ""
	}
	entry.ImagePath = strings.TrimSpace(entry.ImagePath)
	entry.ThumbnailPath = strings.TrimSpace(entry.ThumbnailPath)
	entry.Signature = strings.TrimSpace(entry.Signature)
	if entry.Signature == "" && entry.Type == EntryText && entry.Text != "" {
		entry.Signature = "txt:" + sha1Hex(entry.Text)
	}
	if entry.Signature == "" && entry.Type == EntryImage && entry.ImagePath != "" {
		entry.Signature = "img:" + sha1Hex(entry.ImagePath)
	}
	if entry.ID == "" {
		entry.ID = stableID(entry.Signature)
	}
	if entry.CreatedAt == 0 {
		entry.CreatedAt = time.Now().Unix()
	}
	entry.Source = strings.TrimSpace(entry.Source)
	if entry.Source == "" {
		entry.Source = "import"
	}
	if entry.Type == EntryImage {
		entry.ContentType = "image"
		if entry.ThumbnailWidth < 0 {
			entry.ThumbnailWidth = 0
		}
		if entry.ThumbnailHeight < 0 {
			entry.ThumbnailHeight = 0
		}
		if entry.ThumbnailBytes < 0 {
			entry.ThumbnailBytes = 0
		}
		if entry.Summary == "" {
			entry.Summary = fmt.Sprintf("剪贴板图片 %dx%d", entry.Width, entry.Height)
		}
		if entry.Width > 0 && entry.Height > 0 {
			entry.Tags = mergeTags([]string{"剪贴板", "图片", fmt.Sprintf("%dx%d", entry.Width, entry.Height)}, entry.Tags)
		} else {
			entry.Tags = mergeTags([]string{"剪贴板", "图片"}, entry.Tags)
		}
		return entry
	}
	var classifiedTags []string
	entry.ContentType, classifiedTags = classifyText(entry.Text)
	entry.Tags = mergeTags(classifiedTags, entry.Tags)
	entry.Summary = summarize(entry.Text, 120)
	return entry
}

func cleanStrings(items []string) []string {
	return mergeTags(nil, items)
}

func stringListContainsFold(items []string, value string) bool {
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item), value) {
			return true
		}
	}
	return false
}

func mergeTags(base []string, extra []string) []string {
	seen := map[string]bool{}
	merged := []string{}
	for _, group := range [][]string{base, extra} {
		for _, item := range group {
			item = strings.TrimSpace(item)
			if item == "" || seen[item] {
				continue
			}
			seen[item] = true
			merged = append(merged, item)
		}
	}
	return merged
}

func classifyText(text string) (string, []string) {
	value := strings.TrimSpace(text)
	if value == "" {
		return "text", []string{"剪贴板", "文本"}
	}
	if len(value) <= 256*1024 && (value[0] == '{' || value[0] == '[') && json.Valid([]byte(value)) {
		return "json", []string{"剪贴板", "JSON"}
	}
	lower := strings.ToLower(value)
	if parsed, err := url.ParseRequestURI(value); err == nil && parsed.Scheme != "" {
		return "url", []string{"剪贴板", "URL"}
	}
	if looksLikeSQL(value) {
		return "sql", []string{"剪贴板", "SQL"}
	}
	if strings.ContainsAny(value, "\n{}();") && (strings.Contains(lower, "func ") || strings.Contains(lower, "const ") || strings.Contains(lower, "import ") || strings.Contains(lower, "def ")) {
		return "code", []string{"剪贴板", "代码"}
	}
	if looksLikePath(value) {
		return "path", []string{"剪贴板", "路径"}
	}
	if strings.HasPrefix(lower, "git ") || strings.HasPrefix(lower, "go ") || strings.HasPrefix(lower, "cargo ") || strings.HasPrefix(lower, "pnpm ") || strings.HasPrefix(lower, "npm ") {
		return "command", []string{"剪贴板", "命令"}
	}
	return "text", []string{"剪贴板", "文本"}
}

func looksLikeSQL(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	// Strip leading SQL line comments (`-- ...`) so commented queries still match.
	lines := strings.Split(trimmed, "\n")
	startIdx := 0
	for startIdx < len(lines) {
		l := strings.TrimSpace(lines[startIdx])
		if l == "" || strings.HasPrefix(l, "--") {
			startIdx++
			continue
		}
		break
	}
	if startIdx >= len(lines) {
		return false
	}
	norm := strings.ToLower(strings.Join(strings.Fields(strings.Join(lines[startIdx:], " ")), " "))
	if norm == "" {
		return false
	}

	// CTE: WITH <name> AS (...) SELECT/INSERT/UPDATE/DELETE
	if strings.HasPrefix(norm, "with ") && strings.Contains(norm, " as (") &&
		(strings.Contains(norm, " select ") || strings.Contains(norm, " insert ") || strings.Contains(norm, " update ") || strings.Contains(norm, " delete ")) {
		return true
	}

	// DML / DDL with unambiguous leading statement + clause structure
	for _, prefix := range []string{
		"insert into ",
		"insert or ",
		"replace into ",
		"delete from ",
		"create table ",
		"create temp table ",
		"create temporary table ",
		"create index ",
		"create unique index ",
		"create view ",
		"create trigger ",
		"create database ",
		"create schema ",
		"create or replace ",
		"alter table ",
		"drop table ",
		"drop index ",
		"drop view ",
		"drop database ",
		"truncate table ",
		"pragma ",
	} {
		if strings.HasPrefix(norm, prefix) {
			return true
		}
	}

	if strings.HasPrefix(norm, "update ") && strings.Contains(norm, " set ") {
		return true
	}

	if strings.HasPrefix(norm, "select ") {
		fromIdx := strings.Index(norm, " from ")
		if fromIdx <= len("select ") {
			return false
		}
		cols := strings.TrimSpace(norm[len("select "):fromIdx])
		rest := strings.TrimSpace(norm[fromIdx+len(" from "):])
		if cols == "" || rest == "" {
			return false
		}
		// Require SQL clause structure or SQL projection/table syntax to avoid English prose like "Select your option from the list".
		if strings.Contains(rest, " where ") ||
			strings.Contains(rest, " join ") ||
			strings.Contains(rest, " group by ") ||
			strings.Contains(rest, " order by ") ||
			strings.Contains(rest, " limit ") ||
			strings.Contains(rest, " having ") ||
			strings.Contains(rest, " union ") ||
			strings.HasSuffix(rest, ";") {
			return true
		}
		if cols == "*" || strings.HasPrefix(cols, "distinct ") || strings.ContainsAny(cols, ",*().`\"'") {
			return true
		}
		// Simple `SELECT col FROM tbl` (single projection identifier and single table identifier, optionally with alias).
		colFields := strings.Fields(cols)
		restFields := strings.Fields(strings.TrimRight(rest, ";"))
		if len(colFields) == 1 && (len(restFields) == 1 || (len(restFields) == 3 && restFields[1] == "as")) {
			return true
		}
	}

	return false
}

func looksLikePath(value string) bool {
	if strings.Contains(value, ":\\") || strings.HasPrefix(value, "\\\\") {
		return true
	}
	return strings.HasPrefix(value, "/") && strings.Count(value, "/") >= 2
}

func entryToResult(entry Entry, score float64) contracts.SearchResult {
	if entry.Type == EntryImage {
		return imageEntryToResult(entry, score)
	}
	pinID := "clipboard_pin"
	pinLabel := "置顶"
	pinSuccess := "已置顶"
	if entry.Pinned {
		pinID = "clipboard_unpin"
		pinLabel = "取消置顶"
		pinSuccess = "已取消置顶"
	}
	return contracts.SearchResult{
		ID:       "clipboard-" + entry.ID,
		Type:     contracts.ResultClipboard,
		Title:    summarize(entry.Text, 72),
		Subtitle: "剪贴板历史 · " + entry.ContentType,
		Detail:   entry.Text,
		Icon:     "clipboard",
		Score:    score,
		Tags:     append([]string{}, entry.Tags...),
		Payload: map[string]interface{}{
			"clipboardId": entry.ID,
			"contentType": entry.ContentType,
			"pinned":      entry.Pinned,
		},
		Preview: contracts.PreviewDescriptor{
			Kind:     contracts.PreviewText,
			Title:    "剪贴板历史",
			Subtitle: entry.ContentType,
			Text:     entry.Text,
			Meta: []contracts.LabelValue{
				{Label: "来源", Value: entry.Source},
				{Label: "类型", Value: entry.ContentType},
				{Label: "置顶", Value: boolLabel(entry.Pinned)},
			},
			Evidence: []contracts.LabelValue{
				{Label: "记录时间", Value: time.Unix(entry.CreatedAt, 0).Format("2006-01-02 15:04:05")},
			},
		},
		Actions: []contracts.PreviewAction{
			contracts.CopyAction("copy_clipboard_text", "复制内容", entry.Text, "Enter"),
			{
				ID:    pinID,
				Label: pinLabel,
				Icon:  "pin",
				Kind:  contracts.ActionPin,
				Payload: map[string]interface{}{
					"clipboardId": entry.ID,
				},
				Feedback: &contracts.ActionFeedback{SuccessLabel: pinSuccess, DurationMS: 1400},
			},
			{
				ID:    "clipboard_delete",
				Label: "删除",
				Icon:  "run",
				Kind:  contracts.ActionDanger,
				Payload: map[string]interface{}{
					"clipboardId":          entry.ID,
					"requiresConfirmation": true,
				},
				Feedback: &contracts.ActionFeedback{SuccessLabel: "已删除", DurationMS: 1400},
			},
		},
	}
}

func imageEntryToResult(entry Entry, score float64) contracts.SearchResult {
	pinID := "clipboard_pin"
	pinLabel := "置顶"
	pinSuccess := "已置顶"
	if entry.Pinned {
		pinID = "clipboard_unpin"
		pinLabel = "取消置顶"
		pinSuccess = "已取消置顶"
	}
	dimension := fmt.Sprintf("%dx%d", entry.Width, entry.Height)
	return contracts.SearchResult{
		ID:       "clipboard-" + entry.ID,
		Type:     contracts.ResultClipboard,
		Title:    "剪贴板图片 " + dimension,
		Subtitle: "剪贴板历史 · 图片",
		Detail:   entry.ImagePath,
		Icon:     "image",
		Score:    score,
		Tags:     append([]string{}, entry.Tags...),
		Payload: map[string]interface{}{
			"clipboardId":   entry.ID,
			"contentType":   "image",
			"pinned":        entry.Pinned,
			"imagePath":     entry.ImagePath,
			"thumbnailPath": entry.ThumbnailPath,
		},
		Preview: contracts.PreviewDescriptor{
			Kind:      contracts.PreviewImage,
			Title:     "剪贴板图片",
			Subtitle:  dimension,
			ImageHint: entry.ImagePath,
			Meta: []contracts.LabelValue{
				{Label: "来源", Value: entry.Source},
				{Label: "尺寸", Value: dimension},
				{Label: "置顶", Value: boolLabel(entry.Pinned)},
			},
			Evidence: []contracts.LabelValue{
				{Label: "记录时间", Value: time.Unix(entry.CreatedAt, 0).Format("2006-01-02 15:04:05")},
				{Label: "图片路径", Value: entry.ImagePath},
				{Label: "预览图", Value: thumbnailLabel(entry)},
			},
		},
		Actions: []contracts.PreviewAction{
			{
				ID:       "copy_clipboard_image",
				Label:    "复制图片",
				Icon:     "copy",
				Kind:     contracts.ActionPlugin,
				Shortcut: "Enter",
				Payload: map[string]interface{}{
					"clipboardId": entry.ID,
				},
				Feedback: &contracts.ActionFeedback{SuccessLabel: "图片已复制", DurationMS: 1400},
			},
			{
				ID:    "pin_clipboard_image",
				Label: "贴到屏幕",
				Icon:  "pin",
				Kind:  contracts.ActionPin,
				Payload: map[string]interface{}{
					"clipboardId": entry.ID,
				},
				Feedback: &contracts.ActionFeedback{SuccessLabel: "已创建贴图", DurationMS: 1400},
			},
			{
				ID:    "recognize_clipboard_qr",
				Label: "识别二维码",
				Icon:  "plugin",
				Kind:  contracts.ActionPlugin,
				Payload: map[string]interface{}{
					"clipboardId": entry.ID,
				},
				Feedback: &contracts.ActionFeedback{SuccessLabel: "已识别二维码", DurationMS: 1600},
			},
			{
				ID:    "clipboard_image_to_capture",
				Label: "加入截图历史",
				Icon:  "capture",
				Kind:  contracts.ActionPlugin,
				Payload: map[string]interface{}{
					"clipboardId": entry.ID,
				},
				Feedback: &contracts.ActionFeedback{SuccessLabel: "已加入截图历史", DurationMS: 1400},
			},
			{
				ID:    pinID,
				Label: pinLabel,
				Icon:  "pin",
				Kind:  contracts.ActionPin,
				Payload: map[string]interface{}{
					"clipboardId": entry.ID,
				},
				Feedback: &contracts.ActionFeedback{SuccessLabel: pinSuccess, DurationMS: 1400},
			},
			{
				ID:    "clipboard_delete",
				Label: "删除",
				Icon:  "run",
				Kind:  contracts.ActionDanger,
				Payload: map[string]interface{}{
					"clipboardId":          entry.ID,
					"requiresConfirmation": true,
				},
				Feedback: &contracts.ActionFeedback{SuccessLabel: "已删除", DurationMS: 1400},
			},
		},
	}
}

func scoreEntry(entry Entry, query string) float64 {
	if query == "" {
		return 0
	}
	score := 0.0
	if entry.Type == EntryImage {
		haystack := strings.ToLower(strings.Join([]string{
			entry.Summary,
			entry.ContentType,
			entry.Source,
			fmt.Sprintf("%dx%d", entry.Width, entry.Height),
			"image 图片 剪贴板",
		}, " "))
		if strings.Contains(haystack, query) {
			score = 76
		}
	}
	text := strings.ToLower(entry.Text)
	if strings.Contains(text, query) {
		score = 78
		if strings.HasPrefix(text, query) {
			score = 90
		}
	}
	if strings.Contains(strings.ToLower(entry.ContentType), query) {
		score += 8
	}
	for _, tag := range entry.Tags {
		if strings.Contains(strings.ToLower(tag), query) {
			score += 8
		}
	}
	if entry.Pinned {
		score += 10
	}
	return score
}

func entryMatches(entry Entry, query string) bool {
	if query == "" {
		return true
	}
	parts := []string{
		entry.Text,
		entry.Summary,
		entry.ContentType,
		entry.Source,
		entry.ImagePath,
		fmt.Sprintf("%dx%d", entry.Width, entry.Height),
	}
	parts = append(parts, entry.Tags...)
	return strings.Contains(strings.ToLower(strings.Join(parts, " ")), query)
}

func entryIsValid(entry Entry) bool {
	if entry.ID == "" && entry.Signature == "" {
		return false
	}
	if entry.Type == EntryImage {
		return entry.ImagePath != "" && fileExists(entry.ImagePath)
	}
	return strings.TrimSpace(entry.Text) != ""
}

func (s *Service) removeEntryFile(entry Entry) {
	if entry.Type == EntryImage {
		removeFileInside(entry.ImagePath, s.imageDir)
		removeFileInside(entry.ThumbnailPath, s.thumbnailDir)
	}
}

func writeThumbnail(pngBytes []byte, thumbnailDir string, filename string) (string, int, int, int64) {
	thumbnail, width, height, ok, err := imagepreview.CreatePNGThumbnail(pngBytes, imagepreview.DefaultMaxSide)
	return persistThumbnailBytes(thumbnail, width, height, ok, err, thumbnailDir, filename)
}

func writeThumbnailFromImage(img image.Image, thumbnailDir string, filename string) (string, int, int, int64) {
	thumbnail, width, height, ok, err := imagepreview.CreatePNGThumbnailFromImage(img, imagepreview.DefaultMaxSide)
	return persistThumbnailBytes(thumbnail, width, height, ok, err, thumbnailDir, filename)
}

func persistThumbnailBytes(thumbnail []byte, width int, height int, ok bool, err error, thumbnailDir string, filename string) (string, int, int, int64) {
	if err != nil || !ok || thumbnailDir == "" {
		return "", 0, 0, 0
	}
	if err := os.MkdirAll(thumbnailDir, 0o755); err != nil {
		return "", 0, 0, 0
	}
	stem := strings.TrimSuffix(filename, filepath.Ext(filename))
	path := filepath.Join(thumbnailDir, stem+".thumb.png")
	if err := os.WriteFile(path, thumbnail, 0o600); err != nil {
		return "", 0, 0, 0
	}
	return path, width, height, int64(len(thumbnail))
}

func clearThumbnailFields(entry *Entry) {
	entry.ThumbnailPath = ""
	entry.ThumbnailWidth = 0
	entry.ThumbnailHeight = 0
	entry.ThumbnailBytes = 0
}

func decodePNGConfig(pngBytes []byte) (image.Config, error) {
	config, err := png.DecodeConfig(bytes.NewReader(pngBytes))
	if err != nil {
		return image.Config{}, fmt.Errorf("无法读取剪贴板图片: %w", err)
	}
	return config, nil
}

func sortEntries(entries []Entry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Pinned != entries[j].Pinned {
			return entries[i].Pinned
		}
		return entries[i].CreatedAt > entries[j].CreatedAt
	})
}

func summarize(value string, limit int) string {
	value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "..."
}

func stableID(value string) string {
	return sha1Hex(strings.ToLower(value))[:12]
}

func sha1Hex(value string) string {
	sum := sha1.Sum([]byte(value))
	return hex.EncodeToString(sum[:])
}

func sha1HexBytes(value []byte) string {
	sum := sha1.Sum(value)
	return hex.EncodeToString(sum[:])
}

func boolLabel(value bool) string {
	if value {
		return "是"
	}
	return "否"
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func thumbnailLabel(entry Entry) string {
	if entry.ThumbnailPath == "" {
		return "原图预览"
	}
	if entry.ThumbnailWidth > 0 && entry.ThumbnailHeight > 0 {
		return fmt.Sprintf("%dx%d · %s", entry.ThumbnailWidth, entry.ThumbnailHeight, formatBytes(entry.ThumbnailBytes))
	}
	return entry.ThumbnailPath
}

func formatBytes(value int64) string {
	if value <= 0 {
		return "0 B"
	}
	if value < 1024 {
		return fmt.Sprintf("%d B", value)
	}
	if value < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(value)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(value)/(1024*1024))
}

func countFilesInDir(root string) (int, int64) {
	if root == "" {
		return 0, 0
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0, 0
	}
	count := 0
	bytes := int64(0)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		count++
		bytes += info.Size()
	}
	return count, bytes
}

func defaultHistoryPath() string {
	base := os.Getenv("APPDATA")
	if base == "" {
		if dir, err := os.UserConfigDir(); err == nil {
			base = dir
		}
	}
	if base == "" {
		base = "."
	}
	return filepath.Join(base, "Fancun", "clipboard_history.json")
}

func defaultImageDir(historyPath string) string {
	if historyPath != "" {
		return filepath.Join(filepath.Dir(historyPath), "clipboard_images")
	}
	base := os.Getenv("APPDATA")
	if base == "" {
		if dir, err := os.UserConfigDir(); err == nil {
			base = dir
		}
	}
	if base == "" {
		base = "."
	}
	return filepath.Join(base, "Fancun", "clipboard_images")
}

func defaultThumbnailDir(imageDir string) string {
	if imageDir != "" {
		return filepath.Join(filepath.Dir(imageDir), "clipboard_thumbnails")
	}
	return filepath.Join(filepath.Dir(defaultHistoryPath()), "clipboard_thumbnails")
}

func fileExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func removeFileInside(path string, root string) {
	if path == "" || root == "" {
		return
	}
	resolvedPath, err := filepath.Abs(path)
	if err != nil {
		return
	}
	resolvedRoot, err := filepath.Abs(root)
	if err != nil {
		return
	}
	rel, err := filepath.Rel(resolvedRoot, resolvedPath)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return
	}
	_ = os.Remove(resolvedPath)
}
