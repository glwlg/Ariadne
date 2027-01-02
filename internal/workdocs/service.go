package workdocs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"fancun/internal/appdb"
	"fancun/internal/pinyin"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

type Service struct {
	mu          sync.RWMutex
	storageDir  string
	dbPath      string
	snapshotDir string
	ocr         OCRProvider

	workspaces  []Workspace
	pinned      []PinnedProject
	docs        map[string]Document
	dictEntries  []RedactionEntry
	dirPolicies  []DirPolicy
	excludedDirs []ExcludedDir
	rules          BuiltInRulesConfig
	mcpConfig      MCPConfig
	localModelCfg  LocalModelConfig
	safeDeskCfg    SafeDeskConfig
	uiState        UIState
	snapshots      []OverwriteSnapshot
	audits         []AuditEntry
	complianceLogs []ComplianceLogEntry

	cipher              *mappingCipher
	indexing            bool
	lastIndexAt         time.Time
	redactor            *Redactor
	localModel          *localModelManager
	mcpServer           *http.Server
	mcpRunning          bool
	mcpLastErr          string
	listenersMu         sync.Mutex
	listeners           map[int]func()
	nextListenID        int
	rev                 atomic.Uint64
	auditRev            atomic.Uint64

	wsIndexMu           sync.Mutex
	wsIndexLocks        map[string]*sync.Mutex
	indexingCount       atomic.Int32

	runtimeTokMu        sync.Mutex
	runtimeTokPending   []RedactionEntry
	runtimeTokFlushCh   chan struct{}
	runtimeTokStopCh    chan struct{}
	runtimeTokDoneCh    chan struct{}
	runtimeTokStopOnce  sync.Once

	watchMu             sync.Mutex
	watchers            map[string]*workspaceWatcher
	watchPending        map[string]*watchDebounce
	closed              bool
	createdDirs         map[string]map[string]struct{}
	pendingShareFocusID string
	agentEnvOverride    *agentHostEnv
	astrorderDetector   func() bool
	imageRedactor       ImageRedactorFunc
	onSafeDeskCfgChange func(SafeDeskConfig)
	mirrorMu            sync.Mutex
	mirrorRunning       bool
	mirrorStatus        SafeMirrorStatus
	mirrorStopCh        chan struct{}
	mirrorPaused        bool
	mirrorCancelReq     bool
	mirrorWakeCh        chan struct{}
	mirrorSyncCancel    context.CancelFunc
	mirrorSyncDone      chan struct{}
	onMirrorNotify      func(title, body string)

	// Read-path memoization caches (keyed on s.rev so UI render frames do O(1) work).
	queryCacheMu           sync.Mutex
	dictCacheRev           uint64
	dictCacheValid         bool
	cachedRedactionEntries []RedactionEntry
	hitDocsCacheDocsCount  int
	hitDocsCacheLastIndex  int64
	hitDocsByPlaintext     map[string]int
	suggestCacheRev        uint64
	suggestCacheValid      bool
	cachedGroupSuggestions []RedactionGroupSuggestion
	statsCacheRev          uint64
	statsCacheIndexing     bool
	statsCacheMap          map[string]ServiceStats
}

type watchDebounce struct {
	overflow bool
	paths    map[string]struct{}
	timer    *time.Timer
}

func NewService(ocr OCRProvider) *Service {
	return NewServiceWithDir(defaultStorageDir(), ocr)
}

func NewServiceWithDir(storageDir string, ocr OCRProvider) *Service {
	return newServiceWithOptions(storageDir, ocr, true)
}

// NewServiceHeadless constructs a Service for one-shot CLI / stdio tasks without
// launching background directory watchers or the Safe Mirror sync loop.
func NewServiceHeadless(storageDir string, ocr OCRProvider) *Service {
	return newServiceWithOptions(storageDir, ocr, false)
}

func newServiceWithOptions(storageDir string, ocr OCRProvider, startBackground bool) *Service {
	if strings.TrimSpace(storageDir) == "" {
		storageDir = defaultStorageDir()
	}
	_ = os.MkdirAll(storageDir, 0o755)
	snapDir := filepath.Join(storageDir, "workdocs-snapshots")
	_ = os.MkdirAll(snapDir, 0o755)

	cipher, _ := newMappingCipher(storageDir)
	s := &Service{
		storageDir:        storageDir,
		dbPath:            filepath.Join(storageDir, "fancun.sqlite"),
		snapshotDir:       snapDir,
		ocr:               ocr,
		cipher:            cipher,
		docs:              make(map[string]Document),
		rules:             DefaultBuiltInRules(),
		mcpConfig:         DefaultMCPConfig(),
		localModelCfg:     DefaultLocalModelConfig(),
		safeDeskCfg:       DefaultSafeDeskConfig(),
		listeners:         make(map[int]func()),
		wsIndexLocks:      make(map[string]*sync.Mutex),
		runtimeTokFlushCh: make(chan struct{}, 1),
		runtimeTokStopCh:  make(chan struct{}),
		runtimeTokDoneCh:  make(chan struct{}),
		watchers:          make(map[string]*workspaceWatcher),
		watchPending:      make(map[string]*watchDebounce),
		createdDirs:       make(map[string]map[string]struct{}),
	}
	go s.runtimeTokenFlushLoop()
	s.redactor = NewRedactor(s.rules, nil, nil)
	s.redactor.SetOnRuntimeToken(func(entry RedactionEntry) {
		s.enqueueRuntimeToken(entry)
	})
	s.localModel = newLocalModelManager(storageDir, s.notifyChange)
	s.redactor.SetExtraDetector(func(input string) []LocalModelSpan {
		s.mu.RLock()
		cfg := s.localModelCfg
		s.mu.RUnlock()
		if !cfg.Enabled || s.localModel == nil {
			return nil
		}
		// Skip isolated micro-strings (e.g. single spreadsheet cells like "20", "35", "RocketMQ")
		// where a contextual NER model has no surrounding sentence context.
		if len([]rune(strings.TrimSpace(input))) < 6 {
			return nil
		}
		if ok, _ := s.localModel.modelFilesPresent(); !ok {
			return nil
		}
		spans, err := s.localModel.Detect(input, cfg.Threshold, 64)
		if err != nil {
			return nil
		}
		// In real-time fallback mode, omit generic calendar dates (report dates like "2026年12月");
		// users can still review dates explicitly via Mode 1 Smart Scan.
		filtered := spans[:0]
		for _, sp := range spans {
			if sp.Label == "private_date" {
				continue
			}
			filtered = append(filtered, sp)
		}
		return filtered
	})
	_ = s.loadAllFromDB()
	if startBackground {
		_, _ = s.EnsureAstrorderPluginMaterialized()
		s.startAllWatchers()
		s.syncMirrorRuntimeState()
	}
	return s
}

func (s *Service) enqueueRuntimeToken(entry RedactionEntry) {
	if !entry.Rehydratable || entry.Category == CatSecret || strings.TrimSpace(entry.Token) == "" || strings.TrimSpace(entry.Plaintext) == "" {
		return
	}
	s.runtimeTokMu.Lock()
	s.runtimeTokPending = append(s.runtimeTokPending, entry)
	pendingLen := len(s.runtimeTokPending)
	s.runtimeTokMu.Unlock()
	if pendingLen >= 1 {
		select {
		case s.runtimeTokFlushCh <- struct{}{}:
		default:
		}
	}
}

func (s *Service) flushRuntimeTokensNow() {
	s.runtimeTokMu.Lock()
	if len(s.runtimeTokPending) == 0 {
		s.runtimeTokMu.Unlock()
		return
	}
	batch := s.runtimeTokPending
	s.runtimeTokPending = nil
	s.runtimeTokMu.Unlock()
	_ = s.persistRuntimeTokensBatch(batch)
}

func (s *Service) runtimeTokenFlushLoop() {
	defer close(s.runtimeTokDoneCh)
	var timer *time.Timer
	var timerCh <-chan time.Time
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerCh = nil
		}
	}
	for {
		select {
		case <-s.runtimeTokStopCh:
			stopTimer()
			s.flushRuntimeTokensNow()
			return
		case <-s.runtimeTokFlushCh:
			s.runtimeTokMu.Lock()
			n := len(s.runtimeTokPending)
			s.runtimeTokMu.Unlock()
			if n >= 32 {
				stopTimer()
				s.flushRuntimeTokensNow()
			} else if timer == nil {
				timer = time.NewTimer(150 * time.Millisecond)
				timerCh = timer.C
			}
		case <-timerCh:
			timer = nil
			timerCh = nil
			s.flushRuntimeTokensNow()
		}
	}
}

func (s *Service) stopRuntimeTokenFlusher() {
	s.runtimeTokStopOnce.Do(func() {
		if s.runtimeTokStopCh != nil {
			close(s.runtimeTokStopCh)
		}
		if s.runtimeTokDoneCh != nil {
			<-s.runtimeTokDoneCh
		}
	})
}

func (s *Service) lockWorkspaceIndex(workspaceID string) func() {
	s.wsIndexMu.Lock()
	if s.wsIndexLocks == nil {
		s.wsIndexLocks = make(map[string]*sync.Mutex)
	}
	mu, ok := s.wsIndexLocks[workspaceID]
	if !ok {
		mu = &sync.Mutex{}
		s.wsIndexLocks[workspaceID] = mu
	}
	s.wsIndexMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func (s *Service) invalidateHitDocsCache() {
	s.queryCacheMu.Lock()
	s.hitDocsByPlaintext = nil
	s.dictCacheValid = false
	s.queryCacheMu.Unlock()
}

func (s *Service) Subscribe(fn func()) func() {
	if fn == nil {
		return func() {}
	}
	s.listenersMu.Lock()
	id := s.nextListenID
	s.nextListenID++
	s.listeners[id] = fn
	s.listenersMu.Unlock()
	return func() {
		s.listenersMu.Lock()
		delete(s.listeners, id)
		s.listenersMu.Unlock()
	}
}

func (s *Service) Revision() uint64 {
	if s == nil {
		return 0
	}
	return s.rev.Load()
}

func (s *Service) AuditRevision() uint64 {
	if s == nil {
		return 0
	}
	return s.auditRev.Load()
}

func (s *Service) notifyChange() {
	s.rev.Add(1)
	s.notifyUIOnly()
}

// notifyUIOnly invokes registered UI listeners without bumping data revision s.rev,
// used by high-frequency background progress/status ticks (mirror sync, compliance logs)
// so read-side document/dictionary/stats caches stay warm while progress bars repaint live.
func (s *Service) notifyUIOnly() {
	s.listenersMu.Lock()
	cbs := make([]func(), 0, len(s.listeners))
	for _, fn := range s.listeners {
		cbs = append(cbs, fn)
	}
	s.listenersMu.Unlock()
	for _, fn := range cbs {
		fn()
	}
}

func (s *Service) Close() {
	s.stopMirrorRuntime()
	s.stopAllWatchers()
	s.StopMCP()
	s.stopRuntimeTokenFlusher()
	if s.localModel != nil {
		s.localModel.Close()
	}
}

func (s *Service) startAllWatchers() {
	for _, ws := range s.Workspaces() {
		s.ensureWatcher(ws)
	}
}

func (s *Service) ensureWatcher(ws Workspace) {
	s.watchMu.Lock()
	if s.closed {
		s.watchMu.Unlock()
		return
	}
	if _, exists := s.watchers[ws.ID]; exists {
		s.watchMu.Unlock()
		return
	}
	w := startWorkspaceWatcher(s, ws)
	if w != nil {
		s.watchers[ws.ID] = w
	}
	s.watchMu.Unlock()
}

func (s *Service) stopWatcher(workspaceID string) {
	s.watchMu.Lock()
	w := s.watchers[workspaceID]
	delete(s.watchers, workspaceID)
	if deb, ok := s.watchPending[workspaceID]; ok {
		if deb.timer != nil {
			deb.timer.Stop()
		}
		delete(s.watchPending, workspaceID)
	}
	s.watchMu.Unlock()
	if w != nil {
		w.Stop()
	}
}

func (s *Service) stopAllWatchers() {
	s.watchMu.Lock()
	s.closed = true
	list := make([]*workspaceWatcher, 0, len(s.watchers))
	for id, w := range s.watchers {
		list = append(list, w)
		delete(s.watchers, id)
	}
	for id, deb := range s.watchPending {
		if deb.timer != nil {
			deb.timer.Stop()
		}
		delete(s.watchPending, id)
	}
	s.watchMu.Unlock()
	for _, w := range list {
		w.Stop()
	}
}

func (s *Service) queueWatchPath(workspaceID, relPath string) {
	s.watchMu.Lock()
	if s.closed {
		s.watchMu.Unlock()
		return
	}
	deb := s.watchPending[workspaceID]
	if deb == nil {
		deb = &watchDebounce{paths: make(map[string]struct{})}
		s.watchPending[workspaceID] = deb
	}
	if len(deb.paths) > 40 {
		deb.overflow = true
	} else {
		deb.paths[relPath] = struct{}{}
	}
	if deb.timer != nil {
		deb.timer.Stop()
	}
	deb.timer = time.AfterFunc(350*time.Millisecond, func() {
		s.flushWatchDebounce(workspaceID)
	})
	s.watchMu.Unlock()
}

func (s *Service) queueWatchOverflow(workspaceID string) {
	s.watchMu.Lock()
	if s.closed {
		s.watchMu.Unlock()
		return
	}
	deb := s.watchPending[workspaceID]
	if deb == nil {
		deb = &watchDebounce{paths: make(map[string]struct{})}
		s.watchPending[workspaceID] = deb
	}
	deb.overflow = true
	if deb.timer != nil {
		deb.timer.Stop()
	}
	deb.timer = time.AfterFunc(400*time.Millisecond, func() {
		s.flushWatchDebounce(workspaceID)
	})
	s.watchMu.Unlock()
}

func (s *Service) flushWatchDebounce(workspaceID string) {
	s.watchMu.Lock()
	if s.closed {
		s.watchMu.Unlock()
		return
	}
	deb := s.watchPending[workspaceID]
	delete(s.watchPending, workspaceID)
	s.watchMu.Unlock()
	if deb == nil {
		return
	}
	if deb.overflow || len(deb.paths) > 40 {
		_ = s.IndexWorkspace(workspaceID)
		return
	}
	needFull := false
	for rel := range deb.paths {
		if rescan := s.SyncWorkspacePath(workspaceID, rel); rescan {
			needFull = true
			break
		}
	}
	if needFull {
		_ = s.IndexWorkspace(workspaceID)
	}
}

// SyncWorkspacePath incrementally syncs a single added, modified, or deleted
// relative path inside workspaceID without scanning the rest of the workspace.
// Returns true if a directory changed and callers should run incremental IndexWorkspace.
func (s *Service) SyncWorkspacePath(workspaceID, relPath string) (needsFullScan bool) {
	rel := normalizeRelPath(relPath)
	if workspaceID == "" || rel == "" {
		return false
	}
	s.mu.RLock()
	var ws Workspace
	foundWS := false
	for _, item := range s.workspaces {
		if item.ID == workspaceID {
			ws = item
			foundWS = true
			break
		}
	}
	s.mu.RUnlock()
	if !foundWS {
		return false
	}

	fullPath := filepath.Join(ws.RootPath, filepath.FromSlash(rel))
	if s.isPathExcluded(workspaceID, rel) {
		return false
	}
	info, err := os.Stat(fullPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return false
		}
		prefix := rel + "/"
		var removedIDs []string
		s.mu.Lock()
		for id, d := range s.docs {
			if d.WorkspaceID == workspaceID && (d.RelPath == rel || strings.HasPrefix(d.RelPath, prefix)) {
				delete(s.docs, id)
				removedIDs = append(removedIDs, id)
			}
		}
		if len(removedIDs) > 0 {
			s.recountWorkspaceDocsLocked()
		}
		s.mu.Unlock()
		if len(removedIDs) == 0 {
			return false
		}
		s.invalidateHitDocsCache()
		_ = s.withDB(func(conn *sqlite.Conn) error {
			return appdb.Immediate(conn, func() error {
				for _, id := range removedIDs {
					if err := sqlitex.Execute(conn, `DELETE FROM wd_documents WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{id}}); err != nil {
						return err
					}
				}
				return nil
			})
		})
		s.notifyChange()
		return false
	}

	if info.IsDir() {
		return true
	}
	name := filepath.Base(fullPath)
	if !IsSupportedWorkDoc(name) {
		return false
	}

	cloudOnly := isCloudOnlyFile(fullPath, info)
	modTime := info.ModTime().Unix()
	size := info.Size()
	docID := makeDocID(ws.ID, rel)

	kind, ext := ClassifyDocKind(name)
	s.mu.RLock()
	prev, hadPrev := s.docs[docID]
	s.mu.RUnlock()
	if hadPrev && prev.ModTime == modTime && prev.Size == size && prev.CloudOnly == cloudOnly && prev.Kind == kind {
		return false
	}
	groupKey, verLabel := ParseVersionStem(name)
	dirRel := normalizeRelPath(filepath.Dir(rel))
	if dirRel == "." {
		dirRel = ""
	}
	doc := Document{
		ID:              docID,
		WorkspaceID:     ws.ID,
		RelPath:         rel,
		FullPath:        fullPath,
		Name:            name,
		DirRel:          dirRel,
		Kind:            kind,
		Ext:             ext,
		Size:            size,
		ModTime:         modTime,
		CloudOnly:       cloudOnly,
		VersionGroupKey: dirRel + "/" + groupKey,
		VersionLabel:    verLabel,
		IndexedAt:       time.Now().Unix(),
	}
	if hadPrev {
		doc.Tags = prev.Tags
		doc.Note = prev.Note
		doc.Starred = prev.Starred
		doc.MCPReadCount = prev.MCPReadCount
		if kind == KindImage && prev.OCRIndexed && prev.ModTime == modTime {
			doc.ExtractedText = prev.ExtractedText
			doc.Excerpt = prev.Excerpt
			doc.OCRIndexed = true
		}
	}
	if !cloudOnly && !doc.OCRIndexed {
		extDoc := ExtractDocumentContent(fullPath, kind)
		doc.ExtractedText = extDoc.Text
		doc.Excerpt = extDoc.Excerpt
		doc.Outline = extDoc.Outline
		doc.PageCount = extDoc.PageCount
		doc.SheetNames = extDoc.SheetNames
	} else if cloudOnly {
		doc.Excerpt = "仅云端文件（OneDrive 按需可用，不触发自动下载）"
	}

	s.mu.Lock()
	s.docs[doc.ID] = doc
	s.recountWorkspaceDocsLocked()
	s.mu.Unlock()
	s.invalidateHitDocsCache()
	_ = s.persistDocument(doc)
	s.notifyChange()
	return false
}

// -----------------------------------------------------------------------------
// Workspaces & Indexing (Zero-Invasion, OneDrive Files-On-Demand Safe)
// -----------------------------------------------------------------------------

func (s *Service) UIState() UIState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneUIState(s.uiState)
}

func (s *Service) SaveUIState(state UIState) error {
	cp := cloneUIState(state)
	s.mu.Lock()
	s.uiState = cp
	s.mu.Unlock()
	return s.persistConfigValue("ui_state", cp)
}

func cloneUIState(in UIState) UIState {
	out := UIState{
		ActiveWorkspaceID: in.ActiveWorkspaceID,
		RailWidth:         in.RailWidth,
		ListWidth:         in.ListWidth,
	}
	if len(in.ActiveDirByWS) > 0 {
		out.ActiveDirByWS = make(map[string]string, len(in.ActiveDirByWS))
		for k, v := range in.ActiveDirByWS {
			out.ActiveDirByWS[k] = v
		}
	}
	if len(in.ExpandedDirsByWS) > 0 {
		out.ExpandedDirsByWS = make(map[string][]string, len(in.ExpandedDirsByWS))
		for k, list := range in.ExpandedDirsByWS {
			out.ExpandedDirsByWS[k] = append([]string(nil), list...)
		}
	}
	if len(in.OpenTabsByWS) > 0 {
		out.OpenTabsByWS = make(map[string][]string, len(in.OpenTabsByWS))
		for k, list := range in.OpenTabsByWS {
			out.OpenTabsByWS[k] = append([]string(nil), list...)
		}
	}
	if len(in.ActiveDocByWS) > 0 {
		out.ActiveDocByWS = make(map[string]string, len(in.ActiveDocByWS))
		for k, v := range in.ActiveDocByWS {
			out.ActiveDocByWS[k] = v
		}
	}
	if len(in.PinnedTabs) > 0 {
		out.PinnedTabs = append([]string(nil), in.PinnedTabs...)
	}
	return out
}

func (s *Service) Workspaces() []Workspace {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Workspace, len(s.workspaces))
	copy(out, s.workspaces)
	return out
}

func (s *Service) AddWorkspace(rootPath string, displayName string) (Workspace, error) {
	rootPath = strings.TrimSpace(rootPath)
	if rootPath == "" {
		return Workspace{}, errors.New("目录路径不能为空")
	}
	abs, err := filepath.Abs(rootPath)
	if err != nil {
		return Workspace{}, err
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return Workspace{}, errors.New("所选路径不是有效文件夹")
	}
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = filepath.Base(abs)
	}
	lower := strings.ToLower(abs)
	isOneDrive := strings.Contains(lower, "onedrive")

	s.mu.Lock()
	for _, ws := range s.workspaces {
		if strings.EqualFold(filepath.Clean(ws.RootPath), filepath.Clean(abs)) {
			s.mu.Unlock()
			return ws, nil
		}
	}
	ws := Workspace{
		ID:         "ws_" + shortHex(strings.ToLower(abs)),
		Name:       name,
		RootPath:   abs,
		IsOneDrive: isOneDrive,
		CreatedAt:  time.Now().Unix(),
	}
	s.workspaces = append(s.workspaces, ws)
	s.mu.Unlock()

	err = s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `
INSERT OR REPLACE INTO wd_workspaces(id, name, root_path, is_onedrive, created_at, last_indexed_at)
VALUES(?1,?2,?3,?4,?5,?6);`, &sqlitex.ExecOptions{
			Args: []any{ws.ID, ws.Name, ws.RootPath, appdb.BoolInt(ws.IsOneDrive), ws.CreatedAt, ws.LastIndexedAt},
		})
	})
	if err != nil {
		return Workspace{}, err
	}
	if err := s.IndexWorkspace(ws.ID); err != nil {
		return ws, err
	}
	s.ensureWatcher(ws)
	s.mu.RLock()
	for _, cur := range s.workspaces {
		if cur.ID == ws.ID {
			ws = cur
			break
		}
	}
	s.mu.RUnlock()
	return ws, nil
}

func (s *Service) RemoveWorkspace(workspaceID string) error {
	s.stopWatcher(workspaceID)
	s.mu.Lock()
	kept := make([]Workspace, 0, len(s.workspaces))
	for _, ws := range s.workspaces {
		if ws.ID != workspaceID {
			kept = append(kept, ws)
		}
	}
	s.workspaces = kept
	for id, d := range s.docs {
		if d.WorkspaceID == workspaceID {
			delete(s.docs, id)
		}
	}
	keptPins := make([]PinnedProject, 0, len(s.pinned))
	for _, p := range s.pinned {
		if p.WorkspaceID != workspaceID {
			keptPins = append(keptPins, p)
		}
	}
	s.pinned = keptPins
	keptPolicies := make([]DirPolicy, 0, len(s.dirPolicies))
	for _, pol := range s.dirPolicies {
		if pol.WorkspaceID != workspaceID {
			keptPolicies = append(keptPolicies, pol)
		}
	}
	s.dirPolicies = keptPolicies
	s.mu.Unlock()
	s.invalidateHitDocsCache()

	if err := s.withDB(func(conn *sqlite.Conn) error {
		return appdb.Immediate(conn, func() error {
			for _, tbl := range []string{"wd_documents", "wd_pinned_projects", "wd_dir_policies"} {
				if err := sqlitex.Execute(conn, "DELETE FROM "+tbl+" WHERE workspace_id = ?1;", &sqlitex.ExecOptions{Args: []any{workspaceID}}); err != nil {
					return err
				}
			}
			return sqlitex.Execute(conn, `DELETE FROM wd_workspaces WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{workspaceID}})
		})
	}); err != nil {
		return err
	}
	s.mu.Lock()
	keptEx := make([]ExcludedDir, 0, len(s.excludedDirs))
	for _, ex := range s.excludedDirs {
		if ex.WorkspaceID != workspaceID {
			keptEx = append(keptEx, ex)
		}
	}
	s.excludedDirs = keptEx
	delete(s.createdDirs, workspaceID)
	s.mu.Unlock()
	_ = s.persistConfigValue("excluded_dirs", keptEx)
	s.notifyChange()
	return nil
}

func (s *Service) IndexAllAsync() {
	go func() {
		for _, ws := range s.Workspaces() {
			_ = s.IndexWorkspace(ws.ID)
		}
	}()
}

func (s *Service) IndexWorkspace(workspaceID string) error {
	unlockWS := s.lockWorkspaceIndex(workspaceID)
	defer unlockWS()

	s.mu.Lock()
	var ws Workspace
	found := false
	for _, item := range s.workspaces {
		if item.ID == workspaceID {
			ws = item
			found = true
			break
		}
	}
	if !found {
		s.mu.Unlock()
		return errors.New("未找到指定工作区")
	}
	s.indexing = s.indexingCount.Add(1) > 0
	existingByRel := make(map[string]Document)
	for _, d := range s.docs {
		if d.WorkspaceID == workspaceID {
			existingByRel[d.RelPath] = d
		}
	}
	s.mu.Unlock()
	s.notifyChange()

	defer func() {
		s.mu.Lock()
		s.indexing = s.indexingCount.Add(-1) > 0
		s.lastIndexAt = time.Now()
		s.mu.Unlock()
		s.invalidateHitDocsCache()
		s.notifyChange()
	}()

	seen := make(map[string]bool)
	seenDirs := make(map[string]struct{})
	var updated []Document
	nowUnix := time.Now().Unix()
	needDocParseUpgrade := nativeDocParseAvailable() && !s.hasDocParseUpgradeIndexed(workspaceID)

	_ = filepath.WalkDir(ws.RootPath, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		name := entry.Name()
		if entry.IsDir() {
			if path != ws.RootPath {
				if shouldSkipIndexDir(name) {
					return filepath.SkipDir
				}
				if dRel, rErr := filepath.Rel(ws.RootPath, path); rErr == nil {
					normDir := normalizeRelPath(dRel)
					if s.isPathExcluded(ws.ID, normDir) {
						return filepath.SkipDir
					}
					if normDir != "" && normDir != "." {
						seenDirs[normDir] = struct{}{}
					}
				}
			}
			return nil
		}
		if !IsSupportedWorkDoc(name) {
			return nil
		}
		rel, err := filepath.Rel(ws.RootPath, path)
		if err != nil {
			return nil
		}
		rel = normalizeRelPath(rel)
		seen[rel] = true

		info, err := entry.Info()
		if err != nil {
			return nil
		}
		cloudOnly := isCloudOnlyFile(path, info)
		modTime := info.ModTime().Unix()
		size := info.Size()

		kind, ext := ClassifyDocKind(name)
		forceNativeUpgrade := false
		if needDocParseUpgrade && (ext == ".pdf" || ext == ".doc" || ext == ".xls" || ext == ".xlsb" || ext == ".ppt" || ext == ".odt" || ext == ".ods" || ext == ".odp" || ext == ".epub") {
			if prev, ok := existingByRel[rel]; ok && !prev.OCRIndexed && !cloudOnly {
				forceNativeUpgrade = true
			}
		}
		if prev, ok := existingByRel[rel]; ok && !forceNativeUpgrade && prev.ModTime == modTime && prev.Size == size && prev.CloudOnly == cloudOnly && prev.Kind == kind && !(ext == ".docx" && strings.Contains(prev.ExtractedText, "PAGEREF _Toc")) {
			return nil
		}

		groupKey, verLabel := ParseVersionStem(name)
		dirRel := normalizeRelPath(filepath.Dir(rel))
		if dirRel == "." {
			dirRel = ""
		}

		docID := makeDocID(ws.ID, rel)
		doc := Document{
			ID:              docID,
			WorkspaceID:     ws.ID,
			RelPath:         rel,
			FullPath:        path,
			Name:            name,
			DirRel:          dirRel,
			Kind:            kind,
			Ext:             ext,
			Size:            size,
			ModTime:         modTime,
			CloudOnly:       cloudOnly,
			VersionGroupKey: dirRel + "/" + groupKey,
			VersionLabel:    verLabel,
			IndexedAt:       nowUnix,
		}
		// Preserve user metadata (tags, note, star, OCR text, read count).
		if prev, ok := existingByRel[rel]; ok {
			doc.Tags = prev.Tags
			doc.Note = prev.Note
			doc.Starred = prev.Starred
			doc.MCPReadCount = prev.MCPReadCount
			if (kind == KindImage || kind == KindPDF) && prev.OCRIndexed && prev.ModTime == modTime {
				doc.ExtractedText = prev.ExtractedText
				doc.Excerpt = prev.Excerpt
				doc.Outline = prev.Outline
				doc.PageCount = prev.PageCount
				doc.OCRIndexed = true
			}
		}

		if !cloudOnly && !doc.OCRIndexed {
			extDoc := ExtractDocumentContent(path, kind)
			doc.ExtractedText = extDoc.Text
			doc.Excerpt = extDoc.Excerpt
			doc.Outline = extDoc.Outline
			doc.PageCount = extDoc.PageCount
			doc.SheetNames = extDoc.SheetNames
		} else if cloudOnly {
			doc.Excerpt = "仅云端文件（OneDrive 按需可用，不触发自动下载）"
		}
		updated = append(updated, doc)
		return nil
	})

	var removedIDs []string
	for rel, prev := range existingByRel {
		if !seen[rel] {
			removedIDs = append(removedIDs, prev.ID)
		}
	}

	s.mu.Lock()
	if s.createdDirs == nil {
		s.createdDirs = make(map[string]map[string]struct{})
	}
	s.createdDirs[workspaceID] = seenDirs
	for _, id := range removedIDs {
		delete(s.docs, id)
	}
	for _, d := range updated {
		s.docs[d.ID] = d
	}
	for i := range s.workspaces {
		if s.workspaces[i].ID == workspaceID {
			s.workspaces[i].LastIndexedAt = nowUnix
			break
		}
	}
	s.recountWorkspaceDocsLocked()
	s.mu.Unlock()

	err := s.withDB(func(conn *sqlite.Conn) error {
		return appdb.Immediate(conn, func() error {
			for _, id := range removedIDs {
				if err := sqlitex.Execute(conn, `DELETE FROM wd_documents WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{id}}); err != nil {
					return err
				}
			}
			for _, d := range updated {
				outlineJSON, _ := jsonMarshalString(d.Outline)
				sheetsJSON, _ := jsonMarshalString(d.SheetNames)
				tagsJSON, _ := jsonMarshalString(d.Tags)
				if err := sqlitex.Execute(conn, `
INSERT OR REPLACE INTO wd_documents(
  id, workspace_id, rel_path, full_path, name, dir_rel, kind, ext, size, mod_time,
  cloud_only, extracted_text, excerpt, outline_json, ocr_indexed, page_count,
  sheet_names_json, tags_json, note, starred, version_group_key, version_label,
  mcp_read_count, indexed_at
) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15,?16,?17,?18,?19,?20,?21,?22,?23,?24);`, &sqlitex.ExecOptions{
					Args: []any{
						d.ID, d.WorkspaceID, d.RelPath, d.FullPath, d.Name, d.DirRel, string(d.Kind), d.Ext, d.Size, d.ModTime,
						appdb.BoolInt(d.CloudOnly), d.ExtractedText, d.Excerpt, outlineJSON, appdb.BoolInt(d.OCRIndexed), d.PageCount,
						sheetsJSON, tagsJSON, d.Note, appdb.BoolInt(d.Starred), d.VersionGroupKey, d.VersionLabel,
						d.MCPReadCount, d.IndexedAt,
					},
				}); err != nil {
					return err
				}
			}
			return sqlitex.Execute(conn, `UPDATE wd_workspaces SET last_indexed_at = ?1 WHERE id = ?2;`, &sqlitex.ExecOptions{
				Args: []any{nowUnix, workspaceID},
			})
		})
	})
	if err == nil && needDocParseUpgrade {
		s.markDocParseUpgradeIndexed(workspaceID)
	}
	return err
}

func (s *Service) reindexSingleDoc(ws Workspace, fullPath string) (Document, error) {
	rel, err := filepath.Rel(ws.RootPath, fullPath)
	if err != nil {
		return Document{}, err
	}
	rel = normalizeRelPath(rel)
	info, err := os.Stat(fullPath)
	if err != nil {
		return Document{}, err
	}
	name := filepath.Base(fullPath)
	kind, ext := ClassifyDocKind(name)
	groupKey, verLabel := ParseVersionStem(name)
	dirRel := normalizeRelPath(filepath.Dir(rel))
	if dirRel == "." {
		dirRel = ""
	}
	docID := makeDocID(ws.ID, rel)

	s.mu.RLock()
	prev, hadPrev := s.docs[docID]
	s.mu.RUnlock()

	extDoc := ExtractDocumentContent(fullPath, kind)
	doc := Document{
		ID:              docID,
		WorkspaceID:     ws.ID,
		RelPath:         rel,
		FullPath:        fullPath,
		Name:            name,
		DirRel:          dirRel,
		Kind:            kind,
		Ext:             ext,
		Size:            info.Size(),
		ModTime:         info.ModTime().Unix(),
		CloudOnly:       false,
		ExtractedText:   extDoc.Text,
		Excerpt:         extDoc.Excerpt,
		Outline:         extDoc.Outline,
		PageCount:       extDoc.PageCount,
		SheetNames:      extDoc.SheetNames,
		VersionGroupKey: dirRel + "/" + groupKey,
		VersionLabel:    verLabel,
		IndexedAt:       time.Now().Unix(),
	}
	if hadPrev {
		doc.Tags = prev.Tags
		doc.Note = prev.Note
		doc.Starred = prev.Starred
		doc.MCPReadCount = prev.MCPReadCount
	}
	s.mu.Lock()
	s.docs[doc.ID] = doc
	s.recountWorkspaceDocsLocked()
	s.mu.Unlock()
	s.invalidateHitDocsCache()
	_ = s.persistDocument(doc)
	s.notifyChange()
	return doc, nil
}

func (s *Service) recountWorkspaceDocsLocked() {
	counts := make(map[string]int, len(s.workspaces))
	for _, d := range s.docs {
		counts[d.WorkspaceID]++
	}
	for i := range s.workspaces {
		s.workspaces[i].DocCount = counts[s.workspaces[i].ID]
	}
}

// -----------------------------------------------------------------------------
// Querying, Folder Tree, Version Folding & Search
// -----------------------------------------------------------------------------

func (s *Service) Stats(workspaceID string) ServiceStats {
	curRev := s.rev.Load()
	s.mu.RLock()
	indexing := s.indexing
	s.mu.RUnlock()

	s.queryCacheMu.Lock()
	if s.statsCacheMap != nil && s.statsCacheRev == curRev && s.statsCacheIndexing == indexing {
		if cached, ok := s.statsCacheMap[workspaceID]; ok {
			s.queryCacheMu.Unlock()
			return cached
		}
	}
	s.queryCacheMu.Unlock()

	s.mu.RLock()
	defer s.mu.RUnlock()
	st := ServiceStats{
		Indexing:        s.indexing,
		LastIndexedAt:   s.lastIndexAt,
		KindCounts:      make(map[DocKind]int),
		TagCounts:       make(map[string]int),
		DictionaryCount: len(s.dictEntries),
	}
	recentCutoff := time.Now().Add(-14 * 24 * time.Hour).Unix()
	groupCounts := make(map[string]int)
	for _, d := range s.docs {
		if workspaceID != "" && d.WorkspaceID != workspaceID {
			continue
		}
		st.TotalDocs++
		if d.ModTime >= recentCutoff {
			st.RecentDocs++
		}
		if d.Starred {
			st.StarredDocs++
		}
		if d.CloudOnly {
			st.CloudOnlyDocs++
		} else {
			st.IndexedDocs++
		}
		st.KindCounts[d.Kind]++
		for _, tag := range d.Tags {
			st.TagCounts[tag]++
		}
		groupCounts[d.WorkspaceID+"::"+d.VersionGroupKey]++
	}
	for _, cnt := range groupCounts {
		if cnt > 1 {
			st.VersionGroups++
		}
	}
	s.queryCacheMu.Lock()
	if s.statsCacheMap == nil || s.statsCacheRev != curRev || s.statsCacheIndexing != st.Indexing {
		s.statsCacheMap = make(map[string]ServiceStats, 4)
		s.statsCacheRev = curRev
		s.statsCacheIndexing = st.Indexing
	}
	s.statsCacheMap[workspaceID] = st
	s.queryCacheMu.Unlock()
	return st
}

func (s *Service) FolderTree(workspaceID string) []*FolderNode {
	return s.buildFolderTree(workspaceID, true)
}

// FullFolderTree returns the complete uncompacted directory hierarchy for the
// Move Tree Modal so every intermediate folder is individually selectable.
func (s *Service) FullFolderTree(workspaceID string) []*FolderNode {
	return s.buildFolderTree(workspaceID, false)
}

func (s *Service) buildFolderTree(workspaceID string, compactSingleChild bool) []*FolderNode {
	s.mu.RLock()
	defer s.mu.RUnlock()

	type dirAccum struct {
		rel       string
		docCount  int
		directCnt int
	}
	dirs := make(map[string]*dirAccum)
	for _, d := range s.docs {
		if workspaceID != "" && d.WorkspaceID != workspaceID {
			continue
		}
		cur := d.DirRel
		isDirect := true
		for cur != "" {
			if _, ok := dirs[cur]; !ok {
				dirs[cur] = &dirAccum{rel: cur}
			}
			dirs[cur].docCount++
			if isDirect {
				dirs[cur].directCnt++
				isDirect = false
			}
			parent := normalizeRelPath(filepath.Dir(cur))
			if parent == "." || parent == cur {
				break
			}
			cur = parent
		}
	}
	// Also ensure explicit directory policy paths and newly created empty folders show in tree.
	for _, p := range s.dirPolicies {
		if workspaceID != "" && p.WorkspaceID != workspaceID {
			continue
		}
		if p.RelPath != "" && !s.isPathExcludedLocked(p.WorkspaceID, p.RelPath) {
			if _, ok := dirs[p.RelPath]; !ok {
				dirs[p.RelPath] = &dirAccum{rel: p.RelPath}
			}
		}
	}
	for wsID, relSet := range s.createdDirs {
		if workspaceID != "" && wsID != workspaceID {
			continue
		}
		for rel := range relSet {
			if s.isPathExcludedLocked(wsID, rel) {
				continue
			}
			cur := rel
			for cur != "" && cur != "." {
				if _, ok := dirs[cur]; !ok {
					dirs[cur] = &dirAccum{rel: cur}
				}
				parent := normalizeRelPath(filepath.Dir(cur))
				if parent == cur {
					break
				}
				cur = parent
			}
		}
	}

	nodes := make(map[string]*FolderNode, len(dirs))
	var roots []*FolderNode
	rels := make([]string, 0, len(dirs))
	for rel := range dirs {
		rels = append(rels, rel)
	}
	sort.Strings(rels)

	for _, rel := range rels {
		access, explicitDeny := s.resolveDirAccessLocked(workspaceID, rel)
		node := &FolderNode{
			WorkspaceID:    workspaceID,
			RelPath:        rel,
			DisplayName:    filepath.Base(rel),
			DocCount:       dirs[rel].docCount,
			DirectDocCount: dirs[rel].directCnt,
			Access:         access,
			ExplicitDeny:   explicitDeny,
		}
		nodes[rel] = node
		parent := normalizeRelPath(filepath.Dir(rel))
		if parent == "." || parent == "" || parent == rel {
			roots = append(roots, node)
		} else if pNode, ok := nodes[parent]; ok {
			pNode.Children = append(pNode.Children, node)
		} else {
			roots = append(roots, node)
		}
	}

	var assignDepth func(n *FolderNode, depth int) *FolderNode
	assignDepth = func(n *FolderNode, depth int) *FolderNode {
		if compactSingleChild {
			for len(n.Children) == 1 && !n.ExplicitDeny {
				child := n.Children[0]
				if child.DocCount != n.DocCount || child.ExplicitDeny {
					break
				}
				n.DisplayName = n.DisplayName + " / " + child.DisplayName
				n.RelPath = child.RelPath
				n.DirectDocCount = child.DirectDocCount
				n.Access = child.Access
				n.ExplicitDeny = child.ExplicitDeny
				n.Children = child.Children
			}
		}
		n.Depth = depth
		for i, ch := range n.Children {
			n.Children[i] = assignDepth(ch, depth+1)
		}
		return n
	}
	for i, r := range roots {
		roots[i] = assignDepth(r, 0)
	}
	return roots
}

// DirDirectAndTotalCounts returns the number of documents directly inside dirRel
// and the total count including all descendant subfolders.
func (s *Service) DirDirectAndTotalCounts(workspaceID, dirRel string) (direct int, total int) {
	dirRel = normalizeRelPath(dirRel)
	if dirRel == "" {
		return 0, 0
	}
	prefix := dirRel + "/"
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, d := range s.docs {
		if workspaceID != "" && d.WorkspaceID != workspaceID {
			continue
		}
		if d.DirRel == dirRel {
			direct++
			total++
		} else if strings.HasPrefix(d.DirRel, prefix) {
			total++
		}
	}
	return direct, total
}

func (s *Service) ListDocuments(filter ListFilter) []SearchHit {
	s.mu.RLock()
	all := make([]Document, 0, len(s.docs))
	for _, d := range s.docs {
		if filter.WorkspaceID != "" && d.WorkspaceID != filter.WorkspaceID {
			continue
		}
		if filter.DirRel != "" {
			if filter.DirectOnly {
				if d.DirRel != filter.DirRel {
					continue
				}
			} else if d.DirRel != filter.DirRel && !strings.HasPrefix(d.DirRel, filter.DirRel+"/") {
				continue
			}
		}
		if filter.Kind != "" && d.Kind != filter.Kind {
			continue
		}
		if filter.Tag != "" && !containsString(d.Tags, filter.Tag) {
			continue
		}
		switch filter.SmartView {
		case "recent":
			if d.ModTime < time.Now().Add(-14*24*time.Hour).Unix() {
				continue
			}
		case "starred":
			if !d.Starred {
				continue
			}
		}
		all = append(all, d)
	}
	s.mu.RUnlock()

	if filter.SmartView == "versions" {
		counts := make(map[string]int)
		for _, d := range all {
			counts[d.WorkspaceID+"::"+d.VersionGroupKey]++
		}
		filtered := all[:0]
		for _, d := range all {
			if counts[d.WorkspaceID+"::"+d.VersionGroupKey] > 1 {
				filtered = append(filtered, d)
			}
		}
		all = filtered
	}

	query := strings.TrimSpace(filter.Query)
	hits := make([]SearchHit, 0, len(all))
	if query != "" {
		terms := tokenizeSearchQuery(query)
		for _, d := range all {
			hit, ok := matchDocument(d, terms, filter.SearchScope)
			if ok {
				hits = append(hits, hit)
			}
		}
		sort.Slice(hits, func(i, j int) bool {
			if hits[i].Score != hits[j].Score {
				return hits[i].Score > hits[j].Score
			}
			return hits[i].Doc.ModTime > hits[j].Doc.ModTime
		})
	} else {
		for _, d := range all {
			hits = append(hits, SearchHit{
				Doc:     d,
				Snippet: d.Excerpt,
			})
		}
		sort.Slice(hits, func(i, j int) bool {
			// When viewing a folder with subfolders included, keep direct files cleanly at the top.
			if filter.DirRel != "" && !filter.DirectOnly {
				di := hits[i].Doc.DirRel == filter.DirRel
				dj := hits[j].Doc.DirRel == filter.DirRel
				if di != dj {
					return di
				}
			}
			switch filter.SortBy {
			case "name":
				return strings.ToLower(hits[i].Doc.Name) < strings.ToLower(hits[j].Doc.Name)
			case "size":
				return hits[i].Doc.Size > hits[j].Doc.Size
			default:
				if hits[i].Doc.ModTime != hits[j].Doc.ModTime {
					return hits[i].Doc.ModTime > hits[j].Doc.ModTime
				}
				return strings.ToLower(hits[i].Doc.Name) < strings.ToLower(hits[j].Doc.Name)
			}
		})
	}

	if filter.FoldVersion && query == "" {
		seenGroup := make(map[string]bool)
		folded := make([]SearchHit, 0, len(hits))
		for _, h := range hits {
			gk := h.Doc.WorkspaceID + "::" + h.Doc.VersionGroupKey
			if seenGroup[gk] {
				continue
			}
			seenGroup[gk] = true
			folded = append(folded, h)
		}
		hits = folded
	}
	return hits
}

func (s *Service) VersionAndSnapshotCounts(workspaceID string) (versionCounts map[string]int, snapshotCounts map[string]int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	versionCounts = make(map[string]int, len(s.docs))
	for _, d := range s.docs {
		if workspaceID != "" && d.WorkspaceID != workspaceID {
			continue
		}
		versionCounts[d.WorkspaceID+"::"+d.VersionGroupKey]++
	}
	snapshotCounts = make(map[string]int, len(s.snapshots))
	for _, snap := range s.snapshots {
		if workspaceID != "" && snap.WorkspaceID != workspaceID {
			continue
		}
		snapshotCounts[snap.DocID]++
	}
	return versionCounts, snapshotCounts
}

func (s *Service) VersionMembers(docID string) []Document {
	s.mu.RLock()
	defer s.mu.RUnlock()
	base, ok := s.docs[docID]
	if !ok {
		return nil
	}
	var members []Document
	for _, d := range s.docs {
		if d.WorkspaceID == base.WorkspaceID && d.VersionGroupKey == base.VersionGroupKey {
			members = append(members, d)
		}
	}
	sort.Slice(members, func(i, j int) bool {
		if members[i].ModTime != members[j].ModTime {
			return members[i].ModTime > members[j].ModTime
		}
		return members[i].Name > members[j].Name
	})
	return members
}

func (s *Service) GetDocument(docID string) (Document, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.docs[docID]
	return d, ok
}

// -----------------------------------------------------------------------------
// User Metadata, Pinned Projects & On-Demand OCR
// -----------------------------------------------------------------------------

func (s *Service) PinnedProjects(workspaceID string) []PinnedProject {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []PinnedProject
	for _, p := range s.pinned {
		if workspaceID == "" || p.WorkspaceID == workspaceID {
			out = append(out, p)
		}
	}
	return out
}

func (s *Service) TogglePinProject(workspaceID, relPath, name string) (bool, error) {
	relPath = normalizeRelPath(relPath)
	if workspaceID == "" || relPath == "" {
		return false, errors.New("缺少项目路径")
	}
	if strings.TrimSpace(name) == "" {
		name = filepath.Base(relPath)
	}
	s.mu.Lock()
	for i, p := range s.pinned {
		if p.WorkspaceID == workspaceID && p.RelPath == relPath {
			id := p.ID
			s.pinned = append(s.pinned[:i], s.pinned[i+1:]...)
			s.mu.Unlock()
			_ = s.withDB(func(conn *sqlite.Conn) error {
				return sqlitex.Execute(conn, `DELETE FROM wd_pinned_projects WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{id}})
			})
			s.notifyChange()
			return false, nil
		}
	}
	pin := PinnedProject{
		ID:          "pin_" + shortHex(workspaceID+":"+relPath),
		WorkspaceID: workspaceID,
		Name:        strings.TrimSpace(name),
		RelPath:     relPath,
		CreatedAt:   time.Now().Unix(),
	}
	s.pinned = append(s.pinned, pin)
	s.mu.Unlock()
	err := s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `
INSERT OR REPLACE INTO wd_pinned_projects(id, workspace_id, name, rel_path, created_at)
VALUES(?1,?2,?3,?4,?5);`, &sqlitex.ExecOptions{
			Args: []any{pin.ID, pin.WorkspaceID, pin.Name, pin.RelPath, pin.CreatedAt},
		})
	})
	s.notifyChange()
	return true, err
}

func (s *Service) ToggleStar(docID string) (bool, error) {
	s.mu.Lock()
	d, ok := s.docs[docID]
	if !ok {
		s.mu.Unlock()
		return false, errors.New("文档不存在")
	}
	d.Starred = !d.Starred
	s.docs[docID] = d
	s.mu.Unlock()
	err := s.persistDocument(d)
	s.notifyChange()
	return d.Starred, err
}

func (s *Service) UpdateMetadata(docID string, tags []string, note *string) (Document, error) {
	s.mu.Lock()
	d, ok := s.docs[docID]
	if !ok {
		s.mu.Unlock()
		return Document{}, errors.New("文档不存在")
	}
	if tags != nil {
		cleaned := make([]string, 0, len(tags))
		seen := make(map[string]bool)
		for _, t := range tags {
			t = strings.TrimSpace(strings.TrimPrefix(t, "#"))
			if t == "" || seen[t] {
				continue
			}
			seen[t] = true
			cleaned = append(cleaned, t)
		}
		d.Tags = cleaned
	}
	if note != nil {
		d.Note = strings.TrimSpace(*note)
	}
	s.docs[docID] = d
	s.mu.Unlock()
	err := s.persistDocument(d)
	s.notifyChange()
	return d, err
}

func (s *Service) RunDocumentOCR(docID string) (Document, error) {
	if s.ocr == nil {
		return Document{}, errors.New("OCR 服务未配置")
	}
	d, ok := s.GetDocument(docID)
	if !ok {
		return Document{}, errors.New("文档不存在")
	}
	if d.CloudOnly {
		return Document{}, errors.New("纯云端文件请先在本地同步后再执行 OCR")
	}
	if d.Kind == KindPDF {
		extDoc, err := ExtractPDFWithOCR(d.FullPath, s.ocr)
		if err != nil {
			return d, err
		}
		s.mu.Lock()
		d = s.docs[docID]
		d.ExtractedText = strings.TrimSpace(extDoc.Text)
		d.Excerpt = firstNonEmpty(extDoc.Excerpt, buildExcerpt(d.ExtractedText, 180))
		if len(extDoc.Outline) > 0 {
			d.Outline = extDoc.Outline
		}
		if extDoc.PageCount > 0 {
			d.PageCount = extDoc.PageCount
		}
		d.OCRIndexed = true
		s.docs[docID] = d
		s.mu.Unlock()
		s.invalidateHitDocsCache()
		_ = s.persistDocument(d)
		s.notifyChange()
		return d, nil
	}
	res := s.ocr.RecognizeImagePath(d.FullPath)
	if !res.OK {
		return d, errors.New(firstNonEmpty(res.Error, "OCR 识别失败"))
	}
	text := strings.TrimSpace(res.Text)
	s.mu.Lock()
	d = s.docs[docID]
	d.ExtractedText = text
	d.Excerpt = buildExcerpt(text, 180)
	d.OCRIndexed = true
	s.docs[docID] = d
	s.mu.Unlock()
	s.invalidateHitDocsCache()
	_ = s.persistDocument(d)
	s.notifyChange()
	return d, nil
}

// -----------------------------------------------------------------------------
// Global Redaction Dictionary, Built-in Rules & Directory Boundaries
// -----------------------------------------------------------------------------

func (s *Service) BuiltInRules() BuiltInRulesConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rules
}

func (s *Service) UpdateBuiltInRules(rules BuiltInRulesConfig) error {
	s.mu.Lock()
	s.rules = rules
	entries := append([]RedactionEntry(nil), s.dictEntries...)
	s.mu.Unlock()
	s.redactor.Reload(rules, entries)
	err := s.persistConfigValue("builtin_rules", rules)
	s.notifyChange()
	return err
}

func enrichRedactionEntry(e RedactionEntry) RedactionEntry {
	e.GroupKey = TokenGroupBase(e.Token)
	e.IsGroupAlias = TokenIsGroupAlias(e.Token)
	return e
}

func (s *Service) RedactionEntries() []RedactionEntry {
	curRev := s.rev.Load()
	s.queryCacheMu.Lock()
	if s.dictCacheValid && s.dictCacheRev == curRev {
		out := make([]RedactionEntry, len(s.cachedRedactionEntries))
		copy(out, s.cachedRedactionEntries)
		s.queryCacheMu.Unlock()
		return out
	}
	s.queryCacheMu.Unlock()

	s.mu.RLock()
	entries := make([]RedactionEntry, len(s.dictEntries))
	copy(entries, s.dictEntries)
	docsCount := len(s.docs)
	lastIdx := s.lastIndexAt.UnixNano()
	s.mu.RUnlock()

	// Reuse per-plaintext HitDocs cache whenever the document corpus hasn't changed,
	// so editing dictionary aliases/categories never rescans thousands of documents.
	s.queryCacheMu.Lock()
	hitMap := s.hitDocsByPlaintext
	if hitMap == nil || s.hitDocsCacheDocsCount != docsCount || s.hitDocsCacheLastIndex != lastIdx {
		hitMap = make(map[string]int, len(entries))
		s.hitDocsByPlaintext = hitMap
		s.hitDocsCacheDocsCount = docsCount
		s.hitDocsCacheLastIndex = lastIdx
	}
	var missingNeedles []string
	missingSet := make(map[string]struct{})
	for _, e := range entries {
		if _, ok := hitMap[e.Plaintext]; !ok {
			if _, queued := missingSet[e.Plaintext]; !queued {
				missingSet[e.Plaintext] = struct{}{}
				missingNeedles = append(missingNeedles, e.Plaintext)
			}
		}
	}
	s.queryCacheMu.Unlock()

	if len(missingNeedles) > 0 {
		s.mu.RLock()
		docs := make([]Document, 0, len(s.docs))
		for _, d := range s.docs {
			docs = append(docs, d)
		}
		s.mu.RUnlock()

		computed := make(map[string]int, len(missingNeedles))
		for _, needle := range missingNeedles {
			hits := 0
			for _, d := range docs {
				if strings.Contains(d.ExtractedText, needle) || strings.Contains(d.Name, needle) {
					hits++
				}
			}
			computed[needle] = hits
		}
		s.queryCacheMu.Lock()
		if s.hitDocsCacheDocsCount == docsCount && s.hitDocsCacheLastIndex == lastIdx {
			for k, v := range computed {
				s.hitDocsByPlaintext[k] = v
			}
		}
		hitMap = make(map[string]int, len(s.hitDocsByPlaintext))
		for k, v := range s.hitDocsByPlaintext {
			hitMap[k] = v
		}
		s.queryCacheMu.Unlock()
	} else {
		s.queryCacheMu.Lock()
		snap := make(map[string]int, len(s.hitDocsByPlaintext))
		for k, v := range s.hitDocsByPlaintext {
			snap[k] = v
		}
		s.queryCacheMu.Unlock()
		hitMap = snap
	}

	groupMinCreated := make(map[string]int64, len(entries))
	for i := range entries {
		entries[i] = enrichRedactionEntry(entries[i])
		entries[i].HitDocs = hitMap[entries[i].Plaintext]
		gk := entries[i].GroupKey
		if gk == "" {
			gk = entries[i].ID
		}
		if prev, ok := groupMinCreated[gk]; !ok || entries[i].CreatedAt < prev {
			groupMinCreated[gk] = entries[i].CreatedAt
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		gi := entries[i].GroupKey
		if gi == "" {
			gi = entries[i].ID
		}
		gj := entries[j].GroupKey
		if gj == "" {
			gj = entries[j].ID
		}
		if gi != gj {
			ci, cj := groupMinCreated[gi], groupMinCreated[gj]
			if ci != cj {
				return ci < cj
			}
			return gi < gj
		}
		if entries[i].IsGroupAlias != entries[j].IsGroupAlias {
			return !entries[i].IsGroupAlias
		}
		ai := TokenGroupSortSeq(entries[i].Token)
		aj := TokenGroupSortSeq(entries[j].Token)
		if ai != aj {
			return ai < aj
		}
		return entries[i].Token < entries[j].Token
	})

	s.queryCacheMu.Lock()
	s.dictCacheRev = curRev
	s.dictCacheValid = true
	s.cachedRedactionEntries = make([]RedactionEntry, len(entries))
	copy(s.cachedRedactionEntries, entries)
	s.queryCacheMu.Unlock()
	return entries
}

func (s *Service) AddRedactionEntry(plaintext string, cat RedactionCategory, rehydratable bool) (RedactionEntry, error) {
	return s.AddRedactionEntryWithOptions(plaintext, cat, "", "personal", rehydratable)
}

// AddRedactionEntryIfMissing inserts a redaction entry only when no entry with the same
// plaintext exists yet. Unlike AddRedactionEntryWithOptions, it never overwrites an existing
// entry's category, group, or token (safe for one-time legacy migrations).
func (s *Service) AddRedactionEntryIfMissing(plaintext string, cat RedactionCategory, source string, rehydratable bool) (RedactionEntry, bool, error) {
	plaintext = strings.TrimSpace(plaintext)
	if plaintext == "" {
		return RedactionEntry{}, false, errors.New("敏感词明文不能为空")
	}
	s.mu.RLock()
	for _, e := range s.dictEntries {
		if e.Plaintext == plaintext {
			s.mu.RUnlock()
			return e, false, nil
		}
	}
	s.mu.RUnlock()
	entry, err := s.AddRedactionEntryWithOptions(plaintext, cat, "", source, rehydratable)
	return entry, err == nil, err
}

// AddRedactionEntryWithOptions adds or updates a curated redaction entry with an optional
// human-readable semantic delimited alias (e.g. "集团总部" -> "⟪集团总部⟫") and layer source
// ("company" or "personal").
func (s *Service) AddRedactionEntryWithOptions(plaintext string, cat RedactionCategory, semanticAlias string, source string, rehydratable bool) (RedactionEntry, error) {
	plaintext = strings.TrimSpace(plaintext)
	if plaintext == "" {
		return RedactionEntry{}, errors.New("敏感词明文不能为空")
	}
	if cat == "" {
		cat = CatTerm
	}
	if cat == CatSecret {
		rehydratable = false
	}
	if source != "company" {
		source = "personal"
	}
	desiredToken := FormatSemanticToken(semanticAlias)

	s.mu.Lock()
	var entry RedactionEntry
	updated := false
	tokenTakenByOther := func(tok, excludeID string) bool {
		if tok == "" {
			return false
		}
		for _, e := range s.dictEntries {
			if e.Token == tok && e.ID != excludeID {
				return true
			}
		}
		return false
	}
	for i := range s.dictEntries {
		if s.dictEntries[i].Plaintext == plaintext {
			s.dictEntries[i].Category = cat
			s.dictEntries[i].Rehydratable = rehydratable
			s.dictEntries[i].BuiltIn = false
			if source == "company" || s.dictEntries[i].Source == "" {
				s.dictEntries[i].Source = source
			}
			if desiredToken != "" && !tokenTakenByOther(desiredToken, s.dictEntries[i].ID) {
				s.dictEntries[i].Token = desiredToken
			} else if !tokenMatchesCategory(s.dictEntries[i].Token, cat) {
				s.dictEntries[i].Token = nextTokenForEntries(s.dictEntries, cat)
			}
			entry = enrichRedactionEntry(s.dictEntries[i])
			s.dictEntries[i] = entry
			updated = true
			break
		}
	}
	if !updated {
		id := "red_" + shortHex(string(cat)+":"+plaintext+":"+randomHex(2))
		tok := ""
		if desiredToken != "" && !tokenTakenByOther(desiredToken, "") {
			tok = desiredToken
		} else {
			tok = nextTokenForEntries(s.dictEntries, cat)
		}
		entry = enrichRedactionEntry(RedactionEntry{
			ID:           id,
			Plaintext:    plaintext,
			Category:     cat,
			Token:        tok,
			Source:       source,
			Rehydratable: rehydratable,
			BuiltIn:      false,
			CreatedAt:    time.Now().Unix(),
		})
		s.dictEntries = append(s.dictEntries, entry)
	}
	entries := append([]RedactionEntry(nil), s.dictEntries...)
	rules := s.rules
	s.mu.Unlock()

	s.redactor.Reload(rules, entries)
	err := s.persistRedactionEntry(entry)
	s.notifyChange()
	return entry, err
}

func (s *Service) removeCompanyLayerEntries() int {
	s.mu.Lock()
	var kept []RedactionEntry
	var removedIDs []string
	for _, e := range s.dictEntries {
		if e.Source == "company" {
			removedIDs = append(removedIDs, e.ID)
			continue
		}
		kept = append(kept, e)
	}
	s.dictEntries = kept
	entries := append([]RedactionEntry(nil), s.dictEntries...)
	rules := s.rules
	s.mu.Unlock()

	if len(removedIDs) > 0 {
		_ = s.withDB(func(conn *sqlite.Conn) error {
			for _, id := range removedIDs {
				_ = sqlitex.Execute(conn, `DELETE FROM wd_redaction_entries WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{id}})
			}
			return nil
		})
		s.redactor.Reload(rules, entries)
		s.notifyChange()
	}
	return len(removedIDs)
}

// AddRedactionGroup adds one or more related sensitive plaintexts under a shared entity prefix
// (e.g. `⟪ORG_001⟫`, `⟪ORG_001_001⟫`, `⟪ORG_001_002⟫`). If targetGroupBase is non-empty and
// matches cat, all items are attached to that existing group.
func (s *Service) AddRedactionGroup(plaintexts []string, cat RedactionCategory, rehydratable bool, targetGroupBase string) ([]RedactionEntry, error) {
	seen := make(map[string]struct{}, len(plaintexts))
	cleaned := make([]string, 0, len(plaintexts))
	for _, p := range plaintexts {
		for _, piece := range SplitAliasPlaintexts(p) {
			if _, ok := seen[piece]; ok {
				continue
			}
			seen[piece] = struct{}{}
			cleaned = append(cleaned, piece)
		}
	}
	if len(cleaned) == 0 {
		return nil, errors.New("敏感词明文不能为空")
	}
	targetGroupBase = strings.TrimSpace(targetGroupBase)
	if cat == "" {
		if targetGroupBase != "" {
			if parts := strings.SplitN(targetGroupBase, "_", 2); len(parts) == 2 {
				if parsed, ok := CategoryForTokenPrefix(parts[0]); ok {
					cat = parsed
				}
			}
		}
		if cat == "" {
			cat = CatTerm
		}
	}
	if cat == CatSecret {
		rehydratable = false
	}

	s.mu.Lock()
	base := ""
	if targetGroupBase != "" {
		if p, _, _, ok := ParseTokenParts("⟪" + targetGroupBase + "⟫"); ok && p == CategoryTokenPrefix(cat) {
			base = targetGroupBase
		}
	}
	// If no explicit target group, check whether any plaintext already exists in the same category.
	if base == "" {
		for _, pt := range cleaned {
			for _, e := range s.dictEntries {
				if e.Plaintext == pt && tokenMatchesCategory(e.Token, cat) {
					if b := TokenGroupBase(e.Token); b != "" {
						base = b
						break
					}
				}
			}
			if base != "" {
				break
			}
		}
	}
	if base == "" {
		firstLead := nextTokenForEntries(s.dictEntries, cat)
		base = TokenGroupBase(firstLead)
	}

	leadTok := groupRootTokenForBase(base)
	hasToken := func(tok string) bool {
		for _, e := range s.dictEntries {
			if e.Token == tok {
				return true
			}
		}
		return false
	}

	nowUnix := time.Now().Unix()
	changed := make([]RedactionEntry, 0, len(cleaned))
	for _, pt := range cleaned {
		idx := -1
		for i := range s.dictEntries {
			if s.dictEntries[i].Plaintext == pt {
				idx = i
				break
			}
		}
		if idx >= 0 {
			e := s.dictEntries[idx]
			e.Category = cat
			e.Rehydratable = rehydratable
			e.BuiltIn = false
			if TokenGroupBase(e.Token) != base {
				if !hasToken(leadTok) {
					e.Token = leadTok
				} else {
					e.Token = nextAliasTokenForGroup(s.dictEntries, base)
				}
			}
			e = enrichRedactionEntry(e)
			s.dictEntries[idx] = e
			changed = append(changed, e)
		} else {
			tok := leadTok
			if hasToken(leadTok) {
				tok = nextAliasTokenForGroup(s.dictEntries, base)
			}
			e := enrichRedactionEntry(RedactionEntry{
				ID:           "red_" + shortHex(string(cat)+":"+pt),
				Plaintext:    pt,
				Category:     cat,
				Token:        tok,
				Rehydratable: rehydratable,
				BuiltIn:      false,
				CreatedAt:    nowUnix,
			})
			s.dictEntries = append(s.dictEntries, e)
			changed = append(changed, e)
		}
	}
	entries := append([]RedactionEntry(nil), s.dictEntries...)
	rules := s.rules
	s.mu.Unlock()

	s.redactor.Reload(rules, entries)
	err := s.persistRedactionEntriesBatch(changed)
	s.notifyChange()
	return changed, err
}

// GroupRedactionEntries merges existing entries into a single shared entity group prefix
// (keeping the lead entry's `⟪ORG_001⟫` and renumbering others to `⟪ORG_001_001⟫`, `⟪ORG_001_002⟫`, ...).
func (s *Service) GroupRedactionEntries(entryIDs []string, targetBase string) (string, error) {
	idSet := make(map[string]struct{}, len(entryIDs))
	uniqueIDs := make([]string, 0, len(entryIDs))
	for _, id := range entryIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := idSet[id]; ok {
			continue
		}
		idSet[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	targetBase = strings.TrimSpace(targetBase)
	if len(uniqueIDs) == 0 || (targetBase == "" && len(uniqueIDs) < 2) {
		return "", errors.New("请至少选择 2 条敏感词归为同组")
	}

	s.mu.Lock()
	selectedIndices := make([]int, 0, len(uniqueIDs))
	for i := range s.dictEntries {
		if _, ok := idSet[s.dictEntries[i].ID]; ok {
			selectedIndices = append(selectedIndices, i)
		}
	}
	if len(selectedIndices) == 0 || (targetBase == "" && len(selectedIndices) < 2) {
		s.mu.Unlock()
		return "", errors.New("未找到足够的敏感词词条")
	}

	var base string
	var cat RedactionCategory
	if targetBase != "" {
		if p, _, _, ok := ParseTokenParts("⟪" + targetBase + "⟫"); ok {
			if parsedCat, okCat := CategoryForTokenPrefix(p); okCat {
				base = targetBase
				cat = parsedCat
			}
		}
	}
	if base == "" {
		// Choose the most canonical existing entry as lead: non-alias first, then lowest baseSeq, then earliest CreatedAt.
		bestIdx := selectedIndices[0]
		for _, idx := range selectedIndices[1:] {
			cur := s.dictEntries[idx]
			best := s.dictEntries[bestIdx]
			curAlias := TokenIsGroupAlias(cur.Token)
			bestAlias := TokenIsGroupAlias(best.Token)
			if curAlias != bestAlias {
				if !curAlias {
					bestIdx = idx
				}
				continue
			}
			_, curSeq, _, curOK := ParseTokenParts(cur.Token)
			_, bestSeq, _, bestOK := ParseTokenParts(best.Token)
			if curOK && bestOK && curSeq != bestSeq {
				if curSeq < bestSeq {
					bestIdx = idx
				}
				continue
			}
			if cur.CreatedAt < best.CreatedAt {
				bestIdx = idx
			}
		}
		lead := s.dictEntries[bestIdx]
		cat = lead.Category
		if cat == "" {
			cat = CatTerm
		}
		if tokenMatchesCategory(lead.Token, cat) {
			base = TokenGroupBase(lead.Token)
		}
		if base == "" {
			base = TokenGroupBase(nextTokenForEntries(s.dictEntries, cat))
		}
	}

	leadTok := groupRootTokenForBase(base)
	hasToken := func(tok string) bool {
		for _, e := range s.dictEntries {
			if e.Token == tok {
				return true
			}
		}
		return false
	}

	// Stable order for assigning _001, _002, ...
	sort.SliceStable(selectedIndices, func(i, j int) bool {
		ei, ej := s.dictEntries[selectedIndices[i]], s.dictEntries[selectedIndices[j]]
		if ei.CreatedAt != ej.CreatedAt {
			return ei.CreatedAt < ej.CreatedAt
		}
		return ei.Token < ej.Token
	})

	changed := make([]RedactionEntry, 0, len(selectedIndices))
	for _, idx := range selectedIndices {
		e := s.dictEntries[idx]
		e.Category = cat
		if cat == CatSecret {
			e.Rehydratable = false
		}
		e.BuiltIn = false
		if TokenGroupBase(e.Token) != base {
			if !hasToken(leadTok) {
				e.Token = leadTok
			} else {
				e.Token = nextAliasTokenForGroup(s.dictEntries, base)
			}
		}
		e = enrichRedactionEntry(e)
		s.dictEntries[idx] = e
		changed = append(changed, e)
	}
	entries := append([]RedactionEntry(nil), s.dictEntries...)
	rules := s.rules
	s.mu.Unlock()

	s.redactor.Reload(rules, entries)
	err := s.persistRedactionEntriesBatch(changed)
	s.notifyChange()
	return base, err
}

// UngroupRedactionEntry detaches an alias entry into its own standalone top-level token.
func (s *Service) UngroupRedactionEntry(entryID string) (RedactionEntry, error) {
	s.mu.Lock()
	idx := -1
	for i := range s.dictEntries {
		if s.dictEntries[i].ID == entryID {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return RedactionEntry{}, errors.New("词条不存在")
	}
	e := s.dictEntries[idx]
	cat := e.Category
	if cat == "" {
		cat = CatTerm
	}
	e.Token = nextTokenForEntries(s.dictEntries, cat)
	e = enrichRedactionEntry(e)
	s.dictEntries[idx] = e
	entries := append([]RedactionEntry(nil), s.dictEntries...)
	rules := s.rules
	s.mu.Unlock()

	s.redactor.Reload(rules, entries)
	err := s.persistRedactionEntry(e)
	s.notifyChange()
	return e, err
}

// AutoSuggestRedactionGroups detects ungrouped same-category entries whose plaintexts have
// substring/alias relationships (e.g. "国联", "无锡国联", "国联集团", "无锡国联集团") so users can
// merge them under a single entity prefix in one click.
func (s *Service) AutoSuggestRedactionGroups() []RedactionGroupSuggestion {
	curRev := s.rev.Load()
	s.queryCacheMu.Lock()
	if s.suggestCacheValid && s.suggestCacheRev == curRev {
		out := make([]RedactionGroupSuggestion, len(s.cachedGroupSuggestions))
		copy(out, s.cachedGroupSuggestions)
		s.queryCacheMu.Unlock()
		return out
	}
	s.queryCacheMu.Unlock()

	s.mu.RLock()
	entries := make([]RedactionEntry, len(s.dictEntries))
	copy(entries, s.dictEntries)
	s.mu.RUnlock()

	byCat := make(map[RedactionCategory][]RedactionEntry)
	for _, e := range entries {
		e = enrichRedactionEntry(e)
		switch e.Category {
		case CatOrg, CatPerson, CatTerm, CatHost:
			if len([]rune(strings.TrimSpace(e.Plaintext))) >= 2 {
				byCat[e.Category] = append(byCat[e.Category], e)
			}
		}
	}

	catOrder := []RedactionCategory{CatOrg, CatPerson, CatTerm, CatHost}
	var out []RedactionGroupSuggestion
	for _, cat := range catOrder {
		list := byCat[cat]
		n := len(list)
		if n < 2 {
			continue
		}
		parent := make([]int, n)
		for i := range parent {
			parent[i] = i
		}
		var find func(int) int
		find = func(x int) int {
			for parent[x] != x {
				parent[x] = parent[parent[x]]
				x = parent[x]
			}
			return x
		}
		union := func(a, b int) {
			ra, rb := find(a), find(b)
			if ra != rb {
				parent[rb] = ra
			}
		}

		lowered := make([]string, n)
		for i, e := range list {
			lowered[i] = strings.ToLower(strings.TrimSpace(e.Plaintext))
		}
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				a, b := lowered[i], lowered[j]
				if a == b || strings.Contains(a, b) || strings.Contains(b, a) {
					union(i, j)
				}
			}
		}

		comps := make(map[int][]RedactionEntry)
		for i, e := range list {
			r := find(i)
			comps[r] = append(comps[r], e)
		}
		for _, comp := range comps {
			if len(comp) < 2 {
				continue
			}
			distinctGroups := make(map[string]struct{})
			for _, e := range comp {
				gk := e.GroupKey
				if gk == "" {
					gk = e.ID
				}
				distinctGroups[gk] = struct{}{}
			}
			if len(distinctGroups) <= 1 {
				continue // already unified into one group
			}
			sort.Slice(comp, func(i, j int) bool {
				if comp[i].IsGroupAlias != comp[j].IsGroupAlias {
					return !comp[i].IsGroupAlias
				}
				_, si, _, oki := ParseTokenParts(comp[i].Token)
				_, sj, _, okj := ParseTokenParts(comp[j].Token)
				if oki && okj && si != sj {
					return si < sj
				}
				return comp[i].CreatedAt < comp[j].CreatedAt
			})
			out = append(out, RedactionGroupSuggestion{
				Category: cat,
				BaseKey:  comp[0].GroupKey,
				Entries:  comp,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].Entries) != len(out[j].Entries) {
			return len(out[i].Entries) > len(out[j].Entries)
		}
		return out[i].BaseKey < out[j].BaseKey
	})
	s.queryCacheMu.Lock()
	s.suggestCacheRev = curRev
	s.suggestCacheValid = true
	s.cachedGroupSuggestions = make([]RedactionGroupSuggestion, len(out))
	copy(s.cachedGroupSuggestions, out)
	s.queryCacheMu.Unlock()
	return out
}

func (s *Service) UpdateRedactionEntry(id string, plaintext string, cat RedactionCategory, rehydratable bool) (RedactionEntry, error) {
	return s.UpdateRedactionEntryWithAlias(id, plaintext, cat, "", rehydratable, false)
}

// UpdateRedactionEntryWithAlias updates plaintext, category, rehydratability, and optionally
// sets or clears the entry's semantic delimited alias (when updateAlias is true).
func (s *Service) UpdateRedactionEntryWithAlias(id string, plaintext string, cat RedactionCategory, semanticAlias string, rehydratable bool, updateAlias bool) (RedactionEntry, error) {
	plaintext = strings.TrimSpace(plaintext)
	if plaintext == "" {
		return RedactionEntry{}, errors.New("敏感词明文不能为空")
	}
	if cat == CatSecret {
		rehydratable = false
	}
	s.mu.Lock()
	idx := -1
	for i, e := range s.dictEntries {
		if e.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return RedactionEntry{}, errors.New("词条不存在")
	}
	entry := s.dictEntries[idx]
	oldToken := entry.Token
	oldBase := TokenGroupBase(oldToken)
	oldIsRoot := oldBase != "" && !TokenIsGroupAlias(oldToken)

	// Find child alias indices belonging to this root entry before mutating.
	var childIndices []int
	if oldIsRoot {
		for i, other := range s.dictEntries {
			if i != idx && TokenIsGroupAlias(other.Token) && TokenGroupBase(other.Token) == oldBase {
				childIndices = append(childIndices, i)
			}
		}
	}
	// If this standalone entry uniquely matches an orphaned alias group (e.g. root drifted
	// earlier while its `_001`/`_002`/`_003` children stayed orphaned), adopt them cleanly.
	if len(childIndices) == 0 && !TokenIsGroupAlias(oldToken) {
		if orphanBase := findOrphanedGroupBase(s.dictEntries, id, plaintext, cat); orphanBase != "" {
			for i, other := range s.dictEntries {
				if i != idx && TokenIsGroupAlias(other.Token) && TokenGroupBase(other.Token) == orphanBase {
					childIndices = append(childIndices, i)
				}
			}
		}
	}
	sort.SliceStable(childIndices, func(a, b int) bool {
		sa := TokenGroupSortSeq(s.dictEntries[childIndices[a]].Token)
		sb := TokenGroupSortSeq(s.dictEntries[childIndices[b]].Token)
		if sa != sb {
			return sa < sb
		}
		return s.dictEntries[childIndices[a]].Token < s.dictEntries[childIndices[b]].Token
	})

	memberSet := make(map[string]struct{}, 1+len(childIndices))
	memberSet[id] = struct{}{}
	for _, ci := range childIndices {
		memberSet[s.dictEntries[ci].ID] = struct{}{}
	}
	tokenConflictsOutsideGroup := func(tok string) bool {
		for _, other := range s.dictEntries {
			if _, inGroup := memberSet[other.ID]; inGroup {
				continue
			}
			if other.Token == tok {
				return true
			}
		}
		return false
	}

	entry.Plaintext = plaintext
	entry.Category = cat
	entry.Rehydratable = rehydratable
	entry.BuiltIn = false
	changedEntries := make([]RedactionEntry, 0, 1+len(childIndices))

	syncChildrenToBase := func(newBase string) error {
		if len(childIndices) == 0 || newBase == "" {
			return nil
		}
		planned := make([]string, len(childIndices))
		for n := range childIndices {
			tok := groupAliasTokenForBase(newBase, n+1)
			if tokenConflictsOutsideGroup(tok) {
				return fmt.Errorf("同组派生令牌 %s 已被其他词条使用", tok)
			}
			planned[n] = tok
		}
		for n, ci := range childIndices {
			ch := s.dictEntries[ci]
			ch.Category = cat
			if cat == CatSecret {
				ch.Rehydratable = false
			} else {
				ch.Rehydratable = rehydratable
			}
			ch.Token = planned[n]
			ch = enrichRedactionEntry(ch)
			s.dictEntries[ci] = ch
			changedEntries = append(changedEntries, ch)
		}
		return nil
	}

	if updateAlias {
		desired := FormatSemanticToken(semanticAlias)
		if desired != "" {
			// When editing a group root with children, ensure the root itself gets `_001`
			// so children cleanly follow as `_002`, `_003`, ... under the same semantic base.
			if len(childIndices) > 0 {
				if semBase := TokenGroupBase(desired); semBase != "" && !isCodedGroupBase(semBase) {
					desired = groupRootTokenForBase(semBase)
				}
			}
			if tokenConflictsOutsideGroup(desired) {
				s.mu.Unlock()
				return RedactionEntry{}, fmt.Errorf("语义代号 %s 已被其他词条使用", desired)
			}
			if err := syncChildrenToBase(TokenGroupBase(desired)); err != nil {
				s.mu.Unlock()
				return RedactionEntry{}, err
			}
			entry.Token = desired
		} else {
			if reclaimed := findOrphanedGroupRootToken(s.dictEntries, id, plaintext, cat); reclaimed != "" {
				entry.Token = reclaimed
			} else if !tokenMatchesCategory(entry.Token, cat) || IsSemanticToken(entry.Token) {
				entry.Token = nextTokenForEntries(s.dictEntries, cat)
			}
			if err := syncChildrenToBase(TokenGroupBase(entry.Token)); err != nil {
				s.mu.Unlock()
				return RedactionEntry{}, err
			}
		}
	} else if !tokenMatchesCategory(entry.Token, cat) {
		if reclaimed := findOrphanedGroupRootToken(s.dictEntries, id, plaintext, cat); reclaimed != "" {
			entry.Token = reclaimed
		} else {
			entry.Token = nextTokenForEntries(s.dictEntries, cat)
		}
		_ = syncChildrenToBase(TokenGroupBase(entry.Token))
	} else if len(childIndices) > 0 && TokenGroupBase(entry.Token) != "" {
		// Re-sync children if an orphaned group was adopted or category/rehydratable changed.
		_ = syncChildrenToBase(TokenGroupBase(entry.Token))
	}

	entry = enrichRedactionEntry(entry)
	s.dictEntries[idx] = entry
	changedEntries = append([]RedactionEntry{entry}, changedEntries...)
	entries := append([]RedactionEntry(nil), s.dictEntries...)
	rules := s.rules
	s.mu.Unlock()

	s.redactor.Reload(rules, entries)
	err := s.persistRedactionEntriesBatch(changedEntries)
	s.notifyChange()
	return entry, err
}

func findOrphanedGroupBase(entries []RedactionEntry, excludeID, plaintext string, cat RedactionCategory) string {
	tok := findOrphanedGroupRootToken(entries, excludeID, plaintext, cat)
	return TokenGroupBase(tok)
}

// findOrphanedGroupRootToken looks for an entity group base (e.g. "ORG_001") that has child
// alias tokens ("⟪ORG_001_001⟫", ...) in category `cat` but no root token ("⟪ORG_001⟫"),
// where every child alias plaintext contains `plaintext` (case-insensitive, >= 2 runes).
func findOrphanedGroupRootToken(entries []RedactionEntry, excludeID, plaintext string, cat RedactionCategory) string {
	needle := strings.ToLower(strings.TrimSpace(plaintext))
	if len([]rune(needle)) < 2 {
		return ""
	}
	rootPresent := make(map[string]bool)
	aliasesByBase := make(map[string][]RedactionEntry)
	for _, e := range entries {
		if e.ID == excludeID {
			continue
		}
		base := TokenGroupBase(e.Token)
		if base == "" {
			continue
		}
		if !TokenIsGroupAlias(e.Token) {
			rootPresent[base] = true
			continue
		}
		if tokenMatchesCategory(e.Token, cat) {
			aliasesByBase[base] = append(aliasesByBase[base], e)
		}
	}
	var candidates []string
	for base, aliases := range aliasesByBase {
		if rootPresent[base] || len(aliases) == 0 {
			continue
		}
		allContain := true
		for _, a := range aliases {
			if !strings.Contains(strings.ToLower(strings.TrimSpace(a.Plaintext)), needle) {
				allContain = false
				break
			}
		}
		if allContain {
			candidates = append(candidates, base)
		}
	}
	if len(candidates) == 0 {
		return ""
	}
	sort.Strings(candidates)
	return "⟪" + candidates[0] + "⟫"
}

// repairOrphanedGroupRoots repairs any standalone entry whose token drifted away from its
// orphaned child alias group (e.g. ORG_021 alongside orphaned ORG_001_001/002/003).
// Returns the indices of repaired entries.
func repairOrphanedGroupRoots(entries []RedactionEntry) []int {
	rootPresent := make(map[string]bool)
	aliasesByBase := make(map[string][]RedactionEntry)
	for _, e := range entries {
		base := TokenGroupBase(e.Token)
		if base == "" {
			continue
		}
		if !TokenIsGroupAlias(e.Token) {
			rootPresent[base] = true
		} else {
			aliasesByBase[base] = append(aliasesByBase[base], e)
		}
	}
	hasChildren := make(map[string]bool, len(aliasesByBase))
	for base := range aliasesByBase {
		hasChildren[base] = true
	}

	var bases []string
	for base, aliases := range aliasesByBase {
		if !rootPresent[base] && len(aliases) > 0 {
			bases = append(bases, base)
		}
	}
	sort.Strings(bases)

	var repaired []int
	for _, base := range bases {
		aliases := aliasesByBase[base]
		cat := aliases[0].Category
		matchIdx := -1
		ambiguous := false
		for i, e := range entries {
			if e.Category != cat || TokenIsGroupAlias(e.Token) {
				continue
			}
			if eb := TokenGroupBase(e.Token); eb != "" && hasChildren[eb] {
				continue // already root of another group
			}
			needle := strings.ToLower(strings.TrimSpace(e.Plaintext))
			if len([]rune(needle)) < 2 {
				continue
			}
			allContain := true
			for _, a := range aliases {
				if !strings.Contains(strings.ToLower(strings.TrimSpace(a.Plaintext)), needle) {
					allContain = false
					break
				}
			}
			if allContain {
				if matchIdx >= 0 {
					ambiguous = true
					break
				}
				matchIdx = i
			}
		}
		if matchIdx >= 0 && !ambiguous {
			if IsSemanticToken(entries[matchIdx].Token) {
				// Preserve user-chosen semantic alias (e.g. `⟪集团总部⟫` -> `⟪集团总部_001⟫`)
				// and re-attach orphaned children as `⟪集团总部_002⟫`, `⟪集团总部_003⟫`, ...
				rootTok := FormatSemanticToken(entries[matchIdx].Token)
				semBase := TokenGroupBase(rootTok)
				entries[matchIdx].Token = groupRootTokenForBase(semBase)
				entries[matchIdx] = enrichRedactionEntry(entries[matchIdx])
				repaired = append(repaired, matchIdx)

				var orphanIdxs []int
				for i, e := range entries {
					if i != matchIdx && TokenIsGroupAlias(e.Token) && TokenGroupBase(e.Token) == base {
						orphanIdxs = append(orphanIdxs, i)
					}
				}
				sort.SliceStable(orphanIdxs, func(a, b int) bool {
					return TokenGroupSortSeq(entries[orphanIdxs[a]].Token) < TokenGroupSortSeq(entries[orphanIdxs[b]].Token)
				})
				for n, oi := range orphanIdxs {
					entries[oi].Token = groupAliasTokenForBase(semBase, n+1)
					entries[oi] = enrichRedactionEntry(entries[oi])
					repaired = append(repaired, oi)
				}
				rootPresent[semBase] = true
			} else {
				entries[matchIdx].Token = groupRootTokenForBase(base)
				entries[matchIdx] = enrichRedactionEntry(entries[matchIdx])
				rootPresent[base] = true
				repaired = append(repaired, matchIdx)
			}
		}
	}
	return repaired
}

func (s *Service) DeleteRedactionEntry(id string) error {
	s.mu.Lock()
	kept := make([]RedactionEntry, 0, len(s.dictEntries))
	for _, e := range s.dictEntries {
		if e.ID != id {
			kept = append(kept, e)
		}
	}
	s.dictEntries = kept
	entries := append([]RedactionEntry(nil), s.dictEntries...)
	rules := s.rules
	s.mu.Unlock()

	s.redactor.Reload(rules, entries)
	err := s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `DELETE FROM wd_redaction_entries WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{id}})
	})
	s.notifyChange()
	return err
}

// RedactionBatchLine represents one parsed non-empty line in a batch sensitive-word input.
type RedactionBatchLine struct {
	Category RedactionCategory
	Aliases  []string
}

// ParseRedactionBatchLines parses multi-line sensitive word input (one entry per line).
// Blank lines and `#` comments are ignored. Optional trailing `,分类` / `，分类` overrides the
// line's category only when the suffix is a valid category token. Within a single line,
// aliases separated by `|`, `｜`, `;`, or `；` are grouped together.
func ParseRedactionBatchLines(raw string, defaultCat RedactionCategory) []RedactionBatchLine {
	if defaultCat == "" {
		defaultCat = CatOrg
	}
	rawLines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	seenGlobal := make(map[string]struct{}, len(rawLines))
	out := make([]RedactionBatchLine, 0, len(rawLines))
	for _, line := range rawLines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cat := defaultCat
		plain := line
		if idx := strings.LastIndexAny(line, ",，"); idx > 0 {
			_, sepSize := utf8.DecodeRuneInString(line[idx:])
			lhs := strings.TrimSpace(line[:idx])
			rhs := strings.TrimSpace(line[idx+sepSize:])
			if parsed, ok := parseRedactionCategory(rhs); ok && lhs != "" {
				plain = lhs
				cat = parsed
			}
		}
		aliases := SplitAliasPlaintexts(plain)
		dedup := make([]string, 0, len(aliases))
		for _, a := range aliases {
			if _, dup := seenGlobal[a]; dup {
				continue
			}
			seenGlobal[a] = struct{}{}
			dedup = append(dedup, a)
		}
		if len(dedup) == 0 {
			continue
		}
		out = append(out, RedactionBatchLine{
			Category: cat,
			Aliases:  dedup,
		})
	}
	return out
}

// BatchAddRedactionLines adds one or more sensitive words from multi-line input (one per line).
// When groupAllLines is true or targetGroupBase is non-empty, all parsed entries are merged into
// a single sensitive word group sharing one deterministic entity prefix.
func (s *Service) BatchAddRedactionLines(
	raw string,
	defaultCat RedactionCategory,
	rehydratable bool,
	groupAllLines bool,
	targetGroupBase string,
) ([]RedactionEntry, error) {
	if defaultCat == "" {
		defaultCat = CatOrg
	}
	lines := ParseRedactionBatchLines(raw, defaultCat)
	if len(lines) == 0 {
		return nil, errors.New("敏感词明文不能为空")
	}
	targetGroupBase = strings.TrimSpace(targetGroupBase)
	if defaultCat == CatSecret {
		rehydratable = false
		groupAllLines = false
		targetGroupBase = ""
	}
	if groupAllLines || targetGroupBase != "" {
		all := make([]string, 0, len(lines))
		for _, ln := range lines {
			all = append(all, ln.Aliases...)
		}
		return s.AddRedactionGroup(all, defaultCat, rehydratable, targetGroupBase)
	}
	var added []RedactionEntry
	for _, ln := range lines {
		lineRehyd := rehydratable && ln.Category != CatSecret
		if len(ln.Aliases) > 1 {
			items, err := s.AddRedactionGroup(ln.Aliases, ln.Category, lineRehyd, "")
			if err != nil {
				return added, err
			}
			added = append(added, items...)
			continue
		}
		entry, err := s.AddRedactionEntry(ln.Aliases[0], ln.Category, lineRehyd)
		if err != nil {
			return added, err
		}
		added = append(added, entry)
	}
	return added, nil
}

func (s *Service) BulkImportRedactionLines(raw string, defaultCat RedactionCategory) int {
	added, _ := s.BatchAddRedactionLines(raw, defaultCat, true, false, "")
	return len(added)
}

func (s *Service) RedactText(input string) RedactResult {
	return s.redactor.RedactText(input)
}

func (s *Service) RehydrateText(input string) RehydrateResult {
	return s.redactor.RehydrateText(input)
}

func (s *Service) LookupToken(token string) (RedactionEntry, bool) {
	return s.redactor.LookupToken(token)
}

func (s *Service) DirPolicies() []DirPolicy {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]DirPolicy, len(s.dirPolicies))
	copy(out, s.dirPolicies)
	return out
}

func (s *Service) SetDirPolicy(workspaceID, relPath string, access DirAccess) (DirPolicy, error) {
	relPath = normalizeRelPath(relPath)
	if workspaceID == "" || relPath == "" {
		return DirPolicy{}, errors.New("缺少目录路径")
	}
	if access == "" {
		access = AccessReadWrite
	}
	p := DirPolicy{
		ID:          "pol_" + shortHex(workspaceID+":"+relPath),
		WorkspaceID: workspaceID,
		RelPath:     relPath,
		Access:      access,
		CreatedAt:   time.Now().Unix(),
	}
	s.mu.Lock()
	replaced := false
	for i := range s.dirPolicies {
		if s.dirPolicies[i].WorkspaceID == workspaceID && s.dirPolicies[i].RelPath == relPath {
			s.dirPolicies[i].Access = access
			p = s.dirPolicies[i]
			replaced = true
			break
		}
	}
	if !replaced {
		s.dirPolicies = append(s.dirPolicies, p)
	}
	s.mu.Unlock()
	err := s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `
INSERT OR REPLACE INTO wd_dir_policies(id, workspace_id, rel_path, access, created_at)
VALUES(?1,?2,?3,?4,?5);`, &sqlitex.ExecOptions{
			Args: []any{p.ID, p.WorkspaceID, p.RelPath, string(p.Access), p.CreatedAt},
		})
	})
	s.notifyChange()
	return p, err
}

func (s *Service) DeleteDirPolicy(id string) error {
	s.mu.Lock()
	kept := make([]DirPolicy, 0, len(s.dirPolicies))
	for _, p := range s.dirPolicies {
		if p.ID != id {
			kept = append(kept, p)
		}
	}
	s.dirPolicies = kept
	s.mu.Unlock()
	err := s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `DELETE FROM wd_dir_policies WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{id}})
	})
	s.notifyChange()
	return err
}

func (s *Service) ResolveDirAccess(workspaceID, relPath string) DirAccess {
	s.mu.RLock()
	defer s.mu.RUnlock()
	acc, _ := s.resolveDirAccessLocked(workspaceID, relPath)
	return acc
}

func (s *Service) resolveDirAccessLocked(workspaceID, relPath string) (DirAccess, bool) {
	relPath = normalizeRelPath(relPath)
	relLow := strings.ToLower(relPath)
	bestLen := -1
	bestAccess := AccessReadWrite
	explicitDeny := false
	for _, p := range s.dirPolicies {
		if p.WorkspaceID != workspaceID {
			continue
		}
		polLow := strings.ToLower(p.RelPath)
		if relLow == polLow || strings.HasPrefix(relLow, polLow+"/") {
			if p.Access == AccessDeny {
				return AccessDeny, relLow == polLow
			}
			if len(p.RelPath) > bestLen {
				bestLen = len(p.RelPath)
				bestAccess = p.Access
			}
		}
	}
	return bestAccess, explicitDeny
}

// -----------------------------------------------------------------------------
// Full-File Overwrite with Rehydration, Pre-Overwrite Snapshot & 1-Click Rollback
// -----------------------------------------------------------------------------

func (s *Service) OverwriteDocumentFile(
	docID string,
	workspaceID string,
	relPath string,
	rawPayload []byte,
	isBinary bool,
	clientName string,
) (Document, OverwriteSnapshot, error) {
	if strings.TrimSpace(clientName) == "" {
		clientName = "MCP Agent"
	}
	s.mu.RLock()
	cfg := s.mcpConfig
	s.mu.RUnlock()
	if !cfg.AllowOverwrite {
		s.recordAudit(AuditEntry{
			ClientName:    clientName,
			Tool:          "docs_overwrite_file",
			DocID:         docID,
			TargetDisplay: firstNonEmpty(relPath, docID),
			RelPath:       relPath,
			Status:        "denied",
			Detail:        "全局策略已关闭 Agent 整文件覆盖写入",
		})
		return Document{}, OverwriteSnapshot{}, errors.New("当前已关闭 Agent 整文件覆盖写入权限")
	}

	var ws Workspace
	var targetPath string
	var targetRel string

	if docID != "" {
		doc, ok := s.GetDocument(docID)
		if !ok {
			return Document{}, OverwriteSnapshot{}, errors.New("未找到目标文档 doc_id")
		}
		var foundWS bool
		for _, item := range s.Workspaces() {
			if item.ID == doc.WorkspaceID {
				ws = item
				foundWS = true
				break
			}
		}
		if !foundWS {
			return Document{}, OverwriteSnapshot{}, errors.New("目标工作区不存在")
		}
		targetPath = doc.FullPath
		targetRel = doc.RelPath
	} else {
		var foundWS bool
		for _, item := range s.Workspaces() {
			if item.ID == workspaceID {
				ws = item
				foundWS = true
				break
			}
		}
		if !foundWS {
			return Document{}, OverwriteSnapshot{}, errors.New("未找到目标工作区 workspace_id")
		}
		cleanRel := normalizeRelPath(relPath)
		if cleanRel == "" || strings.HasPrefix(cleanRel, "..") || filepath.IsAbs(relPath) {
			return Document{}, OverwriteSnapshot{}, errors.New("非法相对路径")
		}
		joined := filepath.Join(ws.RootPath, filepath.FromSlash(cleanRel))
		absTarget, err := filepath.Abs(joined)
		if err != nil || !isPathInsideRoot(absTarget, ws.RootPath) {
			return Document{}, OverwriteSnapshot{}, errors.New("拒绝写入工作区范围外路径")
		}
		targetPath = absTarget
		targetRel = cleanRel
		docID = makeDocID(ws.ID, targetRel)
	}

	if !isSafeOverwriteExtension(targetPath) {
		return Document{}, OverwriteSnapshot{}, errors.New("安全护栏拒绝覆盖可执行或脚本类型文件")
	}

	if s.isPathExcluded(ws.ID, targetRel) {
		msg := "目标路径位于已排除目录 · 已拦截"
		s.recordAudit(AuditEntry{
			ClientName:    clientName,
			Tool:          "docs_overwrite_file",
			DocID:         docID,
			TargetDisplay: targetRel,
			RelPath:       targetRel,
			Status:        "denied",
			Detail:        msg,
		})
		return Document{}, OverwriteSnapshot{}, errors.New(msg)
	}

	access := s.ResolveDirAccess(ws.ID, targetRel)
	if access != AccessReadWrite {
		msg := "目录策略禁止写入"
		if access == AccessDeny {
			msg = "命中目录隔离黑名单 · 已拦截"
		}
		s.recordAudit(AuditEntry{
			ClientName:    clientName,
			Tool:          "docs_overwrite_file",
			DocID:         docID,
			TargetDisplay: targetRel,
			RelPath:       targetRel,
			Status:        "denied",
			Detail:        msg,
		})
		return Document{}, OverwriteSnapshot{}, errors.New(msg)
	}

	// Read previous file & extracted text for backup snapshot & diff preview.
	var prevBytes []byte
	hadPrev := false
	if existing, err := os.ReadFile(targetPath); err == nil {
		prevBytes = existing
		hadPrev = true
	}
	prevExtractedText := ""
	if prevDoc, ok := s.GetDocument(docID); ok {
		prevExtractedText = prevDoc.ExtractedText
	}

	// Rehydrate deterministic reversible tokens back to real plaintext for BOTH text and binary
	// Office (`.xlsx`/`.xlsm`/`.docx`/`.pptx`), XMind, and base64-encoded UTF-8 payloads.
	// High-risk `⟪SECRET_*⟫` tokens remain strictly blocked from restoration.
	finalBytes := rawPayload
	restoredTokens := 0
	blockedSecrets := 0
	if !isBinary {
		rehyd := s.RehydrateText(string(rawPayload))
		finalBytes = []byte(rehyd.RestoredText)
		restoredTokens = rehyd.RestoredCount
		blockedSecrets = rehyd.BlockedSecrets
	} else {
		rehydBytes, rCount, bCount, rErr := s.RehydrateBinaryPayload(targetPath, rawPayload)
		if rErr != nil {
			return Document{}, OverwriteSnapshot{}, fmt.Errorf("还原二进制文档脱敏令牌失败: %w", rErr)
		}
		finalBytes = rehydBytes
		restoredTokens = rCount
		blockedSecrets = bCount
	}

	// Save pre-overwrite backup snapshot inside Fancun local AppData (never inside OneDrive!).
	snapID := "snap_" + randomHex(4)
	snapSubdir := filepath.Join(s.snapshotDir, docID)
	_ = os.MkdirAll(snapSubdir, 0o755)
	backupPath := filepath.Join(snapSubdir, snapID+".bak")
	if hadPrev {
		if err := os.WriteFile(backupPath, prevBytes, 0o600); err != nil {
			return Document{}, OverwriteSnapshot{}, fmt.Errorf("创建覆盖前快照失败: %w", err)
		}
	} else {
		backupPath = ""
	}

	// Ensure parent directory exists and write atomically via temp file + rename.
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return Document{}, OverwriteSnapshot{}, err
	}
	tmpPath := targetPath + ".fancun-tmp-" + randomHex(4)
	if err := os.WriteFile(tmpPath, finalBytes, 0o644); err != nil {
		return Document{}, OverwriteSnapshot{}, err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		// Windows fallback if destination is locked/exists: direct write + remove temp.
		if wErr := os.WriteFile(targetPath, finalBytes, 0o644); wErr != nil {
			_ = os.Remove(tmpPath)
			return Document{}, OverwriteSnapshot{}, wErr
		}
		_ = os.Remove(tmpPath)
	}

	updatedDoc, err := s.reindexSingleDoc(ws, targetPath)
	if err != nil {
		updatedDoc = Document{ID: docID, WorkspaceID: ws.ID, RelPath: targetRel, FullPath: targetPath, Name: filepath.Base(targetPath)}
	}

	diffText := "（二进制整文件覆盖）"
	added, removed := 0, 0
	if !isBinary {
		diffText, added, removed = ComputeUnifiedDiff(string(prevBytes), string(finalBytes))
	} else if prevExtractedText != "" || updatedDoc.ExtractedText != "" {
		diffText, added, removed = ComputeUnifiedDiff(prevExtractedText, updatedDoc.ExtractedText)
	}

	snap := OverwriteSnapshot{
		ID:             snapID,
		DocID:          docID,
		WorkspaceID:    ws.ID,
		RelPath:        targetRel,
		FileName:       filepath.Base(targetPath),
		BackupPath:     backupPath,
		BeforeBytes:    int64(len(prevBytes)),
		AfterBytes:     int64(len(finalBytes)),
		RestoredTokens: restoredTokens,
		BlockedSecrets: blockedSecrets,
		DiffPreview:    diffText,
		AddedLines:     added,
		RemovedLines:   removed,
		ClientName:     clientName,
		CreatedAt:      time.Now().Unix(),
	}

	s.mu.Lock()
	s.snapshots = append([]OverwriteSnapshot{snap}, s.snapshots...)
	prunedIDs := s.pruneSnapshotsLocked(docID, cfg.SnapshotKeep)
	s.mu.Unlock()
	_ = s.persistSnapshot(snap)
	if len(prunedIDs) > 0 {
		_ = s.deleteSnapshotsByIDs(prunedIDs)
	}

	s.recordAudit(AuditEntry{
		ClientName:    clientName,
		Tool:          "docs_overwrite_file",
		DocID:         updatedDoc.ID,
		TargetDisplay: updatedDoc.Name,
		RelPath:       updatedDoc.RelPath,
		Status:        "ok",
		RestoredCount: restoredTokens,
		SnapshotID:    snap.ID,
		Detail:        fmt.Sprintf("整文件覆盖 %s（已还原 %d 处令牌，快照 #%s）", FormatBytes(snap.AfterBytes), restoredTokens, snap.ID),
	})

	return updatedDoc, snap, nil
}

func (s *Service) RollbackSnapshot(snapshotID string) (Document, error) {
	s.mu.RLock()
	var target OverwriteSnapshot
	found := false
	for _, snap := range s.snapshots {
		if snap.ID == snapshotID {
			target = snap
			found = true
			break
		}
	}
	s.mu.RUnlock()
	if !found {
		return Document{}, errors.New("未找到指定快照")
	}
	if strings.TrimSpace(target.BackupPath) == "" {
		return Document{}, errors.New("该操作为新建文件，无覆盖前原文件可回滚")
	}
	raw, err := os.ReadFile(target.BackupPath)
	if err != nil {
		return Document{}, fmt.Errorf("读取备份快照失败: %w", err)
	}
	var ws Workspace
	foundWS := false
	for _, item := range s.Workspaces() {
		if item.ID == target.WorkspaceID {
			ws = item
			foundWS = true
			break
		}
	}
	if !foundWS {
		return Document{}, errors.New("目标工作区不存在")
	}
	fullPath := filepath.Join(ws.RootPath, filepath.FromSlash(target.RelPath))
	if err := os.WriteFile(fullPath, raw, 0o644); err != nil {
		return Document{}, err
	}
	doc, err := s.reindexSingleDoc(ws, fullPath)
	if err != nil {
		return Document{}, err
	}
	s.recordAudit(AuditEntry{
		ClientName:    "本地用户",
		Tool:          "rollback_snapshot",
		DocID:         doc.ID,
		TargetDisplay: doc.Name,
		RelPath:       doc.RelPath,
		Status:        "ok",
		SnapshotID:    target.ID,
		Detail:        fmt.Sprintf("已一键恢复覆盖前快照 #%s", target.ID),
	})
	return doc, nil
}

func (s *Service) SnapshotsForDoc(docID string) []OverwriteSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []OverwriteSnapshot
	for _, snap := range s.snapshots {
		if docID == "" || snap.DocID == docID {
			out = append(out, snap)
		}
	}
	return out
}

func (s *Service) GetSnapshot(snapshotID string) (OverwriteSnapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, snap := range s.snapshots {
		if snap.ID == snapshotID {
			return snap, true
		}
	}
	return OverwriteSnapshot{}, false
}

func (s *Service) Audits(limit int) []AuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 || limit > len(s.audits) {
		limit = len(s.audits)
	}
	out := make([]AuditEntry, limit)
	copy(out, s.audits[:limit])
	return out
}

func (s *Service) recordAudit(entry AuditEntry) {
	if entry.ID == "" {
		entry.ID = "aud_" + randomHex(6)
	}
	if entry.Timestamp == 0 {
		entry.Timestamp = time.Now().Unix()
	}
	s.mu.Lock()
	s.audits = append([]AuditEntry{entry}, s.audits...)
	if len(s.audits) > 300 {
		s.audits = s.audits[:300]
	}
	s.mu.Unlock()
	_ = s.persistAudit(entry)
	s.auditRev.Add(1)
	s.notifyUIOnly()
}

func (s *Service) pruneSnapshotsLocked(docID string, keep int) []string {
	if keep <= 0 {
		keep = 20
	}
	count := 0
	var prunedIDs []string
	kept := make([]OverwriteSnapshot, 0, len(s.snapshots))
	for _, snap := range s.snapshots {
		if snap.DocID == docID {
			count++
			if count > keep {
				if snap.BackupPath != "" {
					_ = os.Remove(snap.BackupPath)
				}
				prunedIDs = append(prunedIDs, snap.ID)
				continue
			}
		}
		kept = append(kept, snap)
	}
	s.snapshots = kept
	return prunedIDs
}

// -----------------------------------------------------------------------------
// Search Matching & Utility Helpers
// -----------------------------------------------------------------------------

func matchDocument(d Document, terms []string, scope string) (SearchHit, bool) {
	nameLower := strings.ToLower(d.Name)
	namePinyin := pinyin.Initials(d.Name)
	relLower := strings.ToLower(d.RelPath)
	bodyLower := strings.ToLower(d.ExtractedText)
	tagsLower := strings.ToLower(strings.Join(d.Tags, " "))
	noteLower := strings.ToLower(d.Note)

	score := 0
	matchKind := ""
	var matchedTerms []string

	for _, term := range terms {
		inName := strings.Contains(nameLower, term) || (namePinyin != "" && strings.Contains(namePinyin, term)) || strings.Contains(relLower, term)
		inTag := strings.Contains(tagsLower, term) || strings.Contains(noteLower, term)
		inBody := bodyLower != "" && strings.Contains(bodyLower, term)

		switch scope {
		case "filename":
			if !inName {
				return SearchHit{}, false
			}
		case "content":
			if !inBody || d.OCRIndexed {
				return SearchHit{}, false
			}
		case "ocr":
			if !(d.OCRIndexed && inBody) {
				return SearchHit{}, false
			}
		default:
			if !inName && !inTag && !inBody {
				return SearchHit{}, false
			}
		}

		matchedTerms = append(matchedTerms, term)
		if inName {
			score += 60
			if matchKind == "" {
				matchKind = "filename"
			}
		}
		if inTag {
			score += 40
			if matchKind == "" {
				matchKind = "tag"
			}
		}
		if inBody {
			score += 30
			if d.OCRIndexed {
				matchKind = "ocr"
			} else if matchKind == "" || matchKind == "filename" {
				matchKind = "content"
			}
		}
	}

	snippet := d.Excerpt
	if bodyLower != "" && len(matchedTerms) > 0 {
		if s := extractMatchSnippet(d.ExtractedText, matchedTerms[0], 160); s != "" {
			snippet = s
		}
	}
	locTag := ""
	if matchKind == "ocr" {
		locTag = "OCR 命中"
	} else if d.Kind == KindExcel && len(d.SheetNames) > 0 {
		locTag = "Sheet: " + d.SheetNames[0]
	} else if d.Kind == KindPDF && d.PageCount > 0 {
		locTag = fmt.Sprintf("共 %d 页", d.PageCount)
	}
	return SearchHit{
		Doc:         d,
		MatchKind:   matchKind,
		Snippet:     snippet,
		Highlights:  matchedTerms,
		Score:       score,
		LocationTag: locTag,
	}, true
}

func extractMatchSnippet(text, term string, maxRunes int) string {
	termRunes := []rune(strings.ToLower(term))
	if len(termRunes) == 0 || text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) < len(termRunes) {
		return ""
	}
	// Rune-safe case-insensitive search so Unicode case-folding (e.g. Turkish İ -> i\u0307)
	// can never produce out-of-bounds byte offsets on the original string.
	runeIdx := -1
	limit := len(runes) - len(termRunes)
	for i := 0; i <= limit; i++ {
		if unicode.ToLower(runes[i]) != termRunes[0] {
			continue
		}
		matched := true
		for j := 1; j < len(termRunes); j++ {
			if unicode.ToLower(runes[i+j]) != termRunes[j] {
				matched = false
				break
			}
		}
		if matched {
			runeIdx = i
			break
		}
	}
	if runeIdx < 0 {
		return ""
	}
	start := runeIdx - 32
	if start < 0 {
		start = 0
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
	}
	snippet := strings.Join(strings.Fields(string(runes[start:end])), " ")
	if start > 0 {
		snippet = "…" + snippet
	}
	if end < len(runes) {
		snippet += "…"
	}
	return snippet
}

func tokenizeSearchQuery(query string) []string {
	parts := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func makeDocID(workspaceID, relPath string) string {
	return "doc_" + shortHex(workspaceID+"::"+strings.ToLower(normalizeRelPath(relPath)))
}

func normalizeRelPath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	p = strings.Trim(p, "/")
	if p == "." {
		return ""
	}
	return p
}

func shouldSkipIndexDir(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if strings.HasPrefix(lower, ".") {
		return true
	}
	switch lower {
	case "node_modules", "__pycache__", "target", ".git", "$recycle.bin", "system volume information":
		return true
	default:
		return false
	}
}

func isSafeOverwriteExtension(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".exe", ".dll", ".sys", ".bat", ".cmd", ".ps1", ".vbs", ".msi", ".com", ".scr", ".lnk", ".reg":
		return false
	default:
		return true
	}
}

func resolveRealPathWithAncestors(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Abs(resolved)
	}
	// Walk up to the nearest existing ancestor and resolve symlinks there, then re-append tail.
	cur := abs
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Abs(filepath.Join(parts...))
		}
	}
}

func isPathInsideRoot(target, root string) bool {
	absRoot, err1 := resolveRealPathWithAncestors(root)
	absTarget, err2 := resolveRealPathWithAncestors(target)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func parseRedactionCategory(s string) (RedactionCategory, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "org", "组织", "客户", "公司":
		return CatOrg, true
	case "person", "人名", "人员", "姓名":
		return CatPerson, true
	case "term", "系统", "项目", "系统代号", "项目代号", "自定义":
		return CatTerm, true
	case "host", "域名", "内网域名":
		return CatHost, true
	case "ip", "内网ip":
		return CatIP, true
	case "phone", "手机", "手机号":
		return CatPhone, true
	case "email", "邮箱":
		return CatEmail, true
	case "id_card", "id", "身份证":
		return CatIDCard, true
	case "secret", "密钥", "高危密钥", "token":
		return CatSecret, true
	default:
		return "", false
	}
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if strings.EqualFold(s, target) {
			return true
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func jsonMarshalString(v any) (string, error) {
	raw, err := marshalJSON(v)
	return string(raw), err
}

func (s *Service) MCPConfig() MCPConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mcpConfig
}

func (s *Service) UpdateMCPConfig(cfg MCPConfig) error {
	if cfg.Port <= 0 || cfg.Port > 65535 {
		cfg.Port = 18765
	}
	if cfg.SnapshotKeep <= 0 {
		cfg.SnapshotKeep = 20
	}
	if strings.TrimSpace(cfg.Token) == "" {
		cfg.Token = "fc_mcp_" + randomHex(16)
	}
	s.mu.Lock()
	prevPort := s.mcpConfig.Port
	prevEnabled := s.mcpConfig.Enabled
	prevAllowLAN := s.mcpConfig.AllowLAN
	s.mcpConfig = cfg
	s.mu.Unlock()
	if err := s.persistConfigValue("mcp_config", cfg); err != nil {
		return err
	}
	if !cfg.Enabled {
		s.StopMCP()
	} else if !prevEnabled || prevPort != cfg.Port || prevAllowLAN != cfg.AllowLAN || !s.IsMCPRunning() {
		s.StopMCP()
		_ = s.StartMCP()
	}
	_, _ = s.EnsureAstrorderPluginMaterialized()
	s.notifyChange()
	return nil
}

func (s *Service) IsMCPRunning() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mcpRunning
}

func (s *Service) MCPStatus() MCPStatus {
	s.mu.RLock()
	cfg := s.mcpConfig
	running := s.mcpRunning
	lastErr := s.mcpLastErr
	audits := append([]AuditEntry(nil), s.audits...)
	s.mu.RUnlock()

	now := time.Now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Unix()
	reads, overwrites, redacted := 0, 0, 0
	for _, a := range audits {
		if a.Timestamp < dayStart {
			continue
		}
		if a.Tool == "docs_overwrite_file" && a.Status == "ok" {
			overwrites++
		} else if a.Tool == "docs_read" || a.Tool == "docs_search" || a.Tool == "docs_list_tree" {
			reads++
		}
		redacted += a.RedactedCount
	}

	listenAddr := fmt.Sprintf("127.0.0.1:%d", cfg.Port)
	if cfg.AllowLAN {
		listenAddr = fmt.Sprintf("0.0.0.0:%d", cfg.Port)
	}
	lanIPs := DiscoverLANIPv4s()
	lanEndpoints := make([]string, 0, len(lanIPs))
	for _, ip := range lanIPs {
		lanEndpoints = append(lanEndpoints, fmt.Sprintf("http://%s:%d/mcp", ip, cfg.Port))
	}
	primaryLAN := ""
	if len(lanEndpoints) > 0 {
		primaryLAN = lanEndpoints[0]
	}

	stdioExe := "fancun.exe"
	if p, err := os.Executable(); err == nil && strings.TrimSpace(p) != "" {
		base := filepath.Base(p)
		if !strings.HasSuffix(strings.ToLower(base), ".test") && !strings.HasSuffix(strings.ToLower(base), ".test.exe") {
			stdioExe = base
		}
	}

	return MCPStatus{
		Running:         running,
		Enabled:         cfg.Enabled,
		AllowLAN:        cfg.AllowLAN,
		ListenAddr:      listenAddr,
		Endpoint:        fmt.Sprintf("http://127.0.0.1:%d/mcp", cfg.Port),
		LANEndpoint:     primaryLAN,
		LANEndpoints:    lanEndpoints,
		Port:            cfg.Port,
		Token:           cfg.Token,
		AllowOverwrite:  cfg.AllowOverwrite,
		SnapshotKeep:    cfg.SnapshotKeep,
		StdioCommand:    stdioExe + " mcp-docs",
		TodayReads:      reads,
		TodayOverwrites: overwrites,
		TodayRedacted:   redacted,
		LastError:       lastErr,
	}
}

// unused context check helper for MCP shutdown
func shutdownContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Second)
}
