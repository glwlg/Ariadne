package workdocsui

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fancun/internal/mygoui"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// Deps holds backend service and host integration callbacks for Work Docs / SafeDesk.
type Deps struct {
	AppTitle                string // Optional window title suffix (defaults to "Fancun 工作文档")
	Service                 *wd.Service
	CopyText                func(string) bool
	ReadClipboard           func() string
	OpenInNotepad           func(path string)
	OpenInImageViewer       func(path string)
	OpenWithSystem          func(path string)
	RevealInExplorer        func(path string) error
	PickDirectory           func() (string, error)
	PickFile                func(title string, exts []string) (string, error)
	SaveFile                func(title, defaultName string) (string, error)
	TriggerScreenshot       func()
	QueryHotkeyStatuses     func() []wd.HotkeyBindStatus
	ToggleQuickDrop         func(show bool)
	OnSafeDeskConfigUpdated func(cfg wd.SafeDeskConfig)
}

type pageMode int

const (
	pageWorkspace pageMode = iota
	pageSettings
)

type flatTreeRow struct {
	node        *wd.FolderNode
	hasChildren bool
	expanded    bool
}

type hitsFilterKey struct {
	rev         uint64
	workspaceID string
	smartView   string
	dirRel      string
	directOnly  bool
	kind        wd.DocKind
	tag         string
	query       string
	searchScope string
	sortBy      string
	foldVersion bool
}

type redactedOfficePrepEntry struct {
	loading bool
	path    string
	err     string
}

type controller struct {
	deps  Deps
	mu    sync.Mutex
	win   *mygo.Window
	unsub func()

	// Embedded native preview hosts (zero idle cost when inactive)
	officeHost *officePreviewHost
	officeConv *officePDFConverter
	webHost    *webPreviewHost

	page pageMode

	// Workspace & filter state
	railWidth         float32
	listWidth         float32
	savedRailWidth    float32
	savedListWidth    float32
	panePersistTimer  *time.Timer
	activeWorkspaceID string
	unmountConfirmID  string
	smartView         string // "all", "recent", "starred", "versions"
	activeDirRel      string
	dirScopeOverride  string // "", "direct", "all"
	dirScopeForDir    string
	activeKind        wd.DocKind
	activeTag         string
	query             string
	searchScope       string // "all", "content", "ocr", "filename"
	sortBy            string // "modified", "name", "size"
	foldVersion       bool
	focusSearchNext   bool
	wsMenuOpen       bool
	menuWSOpen       bool
	menuDocOpen      bool
	filtersExpanded  bool
	excludedExpanded  bool
	hydratingDocID    string

	// File/folder inline operation & tree-picker move modal state
	createMode             string // "", "file", "folder"
	createTargetDir        string
	createNameDraft        string
	renameDocID            string
	renameDraft            string
	moveDocID              string
	moveSearch             string
	moveDirOptions         []string
	deleteDocID            string
	batchOCRRunning        bool
	entitiesPopoverOpen    bool
	moveModalOpen          bool
	moveModalDocIDs        []string
	moveModalFolderRel     string
	moveModalTargetDir     string
	moveModalTargetSet     bool
	moveModalSearch        string
	moveModalFocusSearch   bool
	moveModalExpanded      map[string]bool
	moveModalTreeRev       uint64
	moveModalTreeWS        string
	moveModalTree          []*wd.FolderNode
	moveModalListState     ui.ListState
	moveModalNewFolderOpen bool
	moveModalNewFolderName string
	recentMoveDirsByWS     map[string][]string
	lastMoveUndo           *moveUndoRecord
	toastHasUndo           bool

	// External / WeChat Share-Target archive inbox modal state
	shareCacheRev       uint64
	shareCacheReady     bool
	cachedPendingShares []wd.ShareInboxItem
	shareStatusQueried  bool
	shareTargetStatus   wd.ShareTargetStatus
	shareModalOpen      bool
	shareModalItemID    string
	shareSelectedFiles  map[string]bool
	shareSaveTextNote   bool
	shareNoteFilename   string
	shareTargetWS       string
	shareTargetDir      string
	shareSearch         string
	shareFocusSearch    bool
	shareModalExpanded  map[string]bool
	shareTreeRev        uint64
	shareTreeWS         string
	shareTree           []*wd.FolderNode
	shareListState      ui.ListState
	shareNewFolderOpen  bool
	shareNewFolderName  string

	// Multi-select & drag-and-drop state
	selectedDocIDs    map[string]bool
	selectionAnchorID string
	lastCardClickMods ui.Modifiers
	dragHoverDir      string
	dragHoverSince    time.Time

	// Left directory tree quick filter
	treeFilterOpen      bool
	treeFilterQuery     string
	treeFilterFocusNext bool
	treeCacheFilter     string

	// Folder tree expand/collapse state (default collapsed; persisted per workspace in SQLite)
	expandedDirs     map[string]bool
	expandedDirsByWS map[string]map[string]bool
	activeDirByWS    map[string]string
	activeDocByWS    map[string]string
	expandRev        uint64
	treeListState    ui.ListState
	docListState     ui.ListState

	// Frame-level memoization caches so scroll/hover frames do O(1) work
	wsCacheRev        uint64
	cachedWorkspaces  []wd.Workspace
	cachedMCPRunning  bool
	statsCacheRev     uint64
	statsCacheWS      string
	cachedStats       wd.ServiceStats
	pinsCacheRev      uint64
	pinsCacheWS       string
	cachedPins        []wd.PinnedProject
	excludedCacheRev  uint64
	excludedCacheWS   string
	cachedExcluded    []wd.ExcludedDir
	treeCacheRev      uint64
	treeCacheWS       string
	treeCacheExpRev   uint64
	cachedTree        []*wd.FolderNode
	cachedFlatTree    []flatTreeRow
	hitsCacheReady    bool
	hitsCacheKey      hitsFilterKey
	cachedHits        []wd.SearchHit
	cachedVerCounts   map[string]int
	cachedSnapCounts  map[string]int
	dirCntCacheRev    uint64
	dirCntCacheWS     string
	dirCntCacheDir    string
	cachedDirDirect   int
	cachedDirTotal    int
	previewCacheRev   uint64
	previewCacheDocID string
	cachedRedactRes   wd.RedactResult
	cachedDocAccess   wd.DirAccess
	verStackCacheRev  uint64
	verStackCacheID   string
	cachedVerMembers  []wd.Document
	cachedVerSnaps    []wd.OverwriteSnapshot

	// Selection, browser-style tabs & preview state
	selDocCacheRev        uint64
	selDocCacheID         string
	selDocCacheOK         bool
	selDocCache           wd.Document
	selectedDocID         string
	openTabs              []string
	pinnedTabs            map[string]bool
	tabsByWorkspace       map[string][]string
	tabRev                uint64
	tabDocsCacheRev       uint64
	tabDocsCacheTabRev    uint64
	tabDocsCacheWS        string
	cachedTabDocs         []wd.Document
	tabScroll             ui.ScrollState
	tabMenuOpen           bool
	closedAllTabs         bool
	expandedVersionKey     string
	redactedViewByDoc      map[string]bool
	redactedPlainTextByDoc map[string]bool
	redVerCacheRev         uint64
	cachedRedVer          string
	redOfficeMu           sync.Mutex
	redOfficeMap          map[string]*redactedOfficePrepEntry
	hoverRevealOrig       bool
	inspectedToken        string
	showOutline           bool
	overflowOpen          bool
	lastQuickDictTrigger  time.Time
	activeNativeSelection string
	tagInputOpen          bool
	tagDraft              string
	noteEditOpen          bool
	noteDraft             string
	imageCachePath        string
	imageCacheBmp         *ui.Bitmap
	ocrBusyDocID          string
	forceTextPreviewDocID string
	officeViewMode        map[string]string // docID -> "" (Office PDF), "sheet" (interactive table), "embed" (legacy previewer)
	richViewMode          map[string]string // docID -> "" (default), "native" (skip markdown mermaid webview), "jsontree"
	htmlShowSourceDocID   string
	htmlSourceCachePath   string
	htmlSourceCacheText   string

	// Privacy center & local NER smart-scan modal state
	dictSearch         string
	dictCatFilter      wd.RedactionCategory
	dictSelectedIDs    map[string]bool
	addDictOpen          bool
	addDictPlain         string
	addDictAlias         string
	addDictCat           wd.RedactionCategory
	addDictGroupBase     string
	addDictGroupAllLines bool
	addDictFocusNext     bool
	addDictRehyd         bool
	editingDictID        string
	sniffModalOpen       bool
	sniffCandidates      []wd.SniffedCandidate
	sniffSelected        map[int]bool
	sdDraftsLoaded       bool
	sdPasteHKDraft       string
	sdRestoreHKDraft     string
	sdShotHKDraft        string
	sdOCRProviderDraft   string
	sdOCRURLDraft        string
	sdOCRModelDraft      string
	sdOCRKeyDraft        string
	sdMirrorRootDraft    string
	addPolicyOpen        bool
	addPolicyRel       string
	addPolicyAccess    wd.DirAccess
	sandboxInput       string
	modelScanModalOpen bool
	modelScanDocID     string
	modelScanTitle     string
	modelScanRawText   string
	modelScanLoading   bool
	modelScanErr       string
	modelScanAutoRun   bool
	modelScanGen       uint64
	modelScanFindings  []wd.LocalModelFinding
	modelScanSelected  map[int]bool
	modelScanCats      map[int]wd.RedactionCategory

	// Unified Settings Center state
	settingsTab           string // settingsTabConnect / Policy / Dict / RulesAI / Stats / Audit / General
	mcpStatsRange         string // "today", "7d", "all"
	mcpConfigTab          string // "http", "lan", "stdio"
	mcpAgentRegion        string // "all", "global", "domestic"
	mcpAgentsLoaded       bool
	mcpAgents             []wd.AgentIntegrationStatus
	mcpAstrorderInstalled bool
	auditFilter           string // "all", "overwrite", "read", "denied"
	auditSearch           string
	selectedAuditID       string
	showTokenPlain        bool
	mcpPingStatus         string
	mcpPingOK             bool
	mcpPortDraft          string
	mcpSnapDraft          string
	mcpConfigEdit         bool

	// Toast feedback
	toast      string
	toastUntil time.Time
}

func newController(deps Deps) *controller {
	c := &controller{
		deps:            deps,
		officeHost:      newOfficePreviewHost(),
		officeConv:      newOfficePDFConverter(),
		webHost:         newWebPreviewHost(),
		railWidth:       244,
		listWidth:       372,
		savedRailWidth:  244,
		savedListWidth:  372,
		smartView:       "all",
		searchScope:     "all",
		sortBy:          "modified",
		foldVersion:     true,
		hoverRevealOrig: true,
		showOutline:     true,
		expandedDirs:     make(map[string]bool),
		expandedDirsByWS: make(map[string]map[string]bool),
		activeDirByWS:    make(map[string]string),
		activeDocByWS:    make(map[string]string),
		pinnedTabs:             make(map[string]bool),
		tabsByWorkspace:        make(map[string][]string),
		redactedViewByDoc:      make(map[string]bool),
		redactedPlainTextByDoc: make(map[string]bool),
		officeViewMode:         make(map[string]string),
		richViewMode:       make(map[string]string),
		redOfficeMap:       make(map[string]*redactedOfficePrepEntry),
		selectedDocIDs:     make(map[string]bool),
		dictSelectedIDs:    make(map[string]bool),
		recentMoveDirsByWS: make(map[string][]string),
		moveModalExpanded:  make(map[string]bool),
		addDictCat:         wd.CatOrg,
		addDictRehyd:       true,
		addPolicyAccess:    wd.AccessDeny,
		settingsTab:        settingsTabConnect,
		mcpStatsRange:      "7d",
		auditFilter:        "all",
		sandboxInput:       "负责人张明已将 api.prod.internal (10.20.30.40) 接入星云金融科技部",
	}
	c.webHost.SetService(deps.Service)
	c.webHost.SetOnAddSensitive(c.quickAddSensitiveWord)
	c.webHost.SetOnSaveFile(c.saveEditedFileByPath)
	if deps.Service != nil {
		c.restorePersistedUIState()
		c.unsub = deps.Service.Subscribe(func() {
			c.invalidate()
		})
	}
	return c
}

func (c *controller) restorePersistedUIState() {
	if c.deps.Service == nil {
		return
	}
	wsList := c.deps.Service.Workspaces()
	st := c.deps.Service.UIState()

	for wsID, dirs := range st.ExpandedDirsByWS {
		m := make(map[string]bool, len(dirs))
		for _, d := range dirs {
			if d != "" {
				m[d] = true
			}
		}
		if len(m) > 0 {
			c.expandedDirsByWS[wsID] = m
		}
	}
	for wsID, dir := range st.ActiveDirByWS {
		c.activeDirByWS[wsID] = dir
	}
	for wsID, tabs := range st.OpenTabsByWS {
		if len(tabs) > 0 {
			c.tabsByWorkspace[wsID] = append([]string(nil), tabs...)
		}
	}
	for wsID, docID := range st.ActiveDocByWS {
		c.activeDocByWS[wsID] = docID
	}
	for _, id := range st.PinnedTabs {
		if id != "" {
			c.pinnedTabs[id] = true
		}
	}

	if st.RailWidth >= 180 && st.RailWidth <= 420 {
		c.railWidth = st.RailWidth
		c.savedRailWidth = st.RailWidth
	}
	if st.ListWidth >= 260 && st.ListWidth <= 580 {
		c.listWidth = st.ListWidth
		c.savedListWidth = st.ListWidth
	}

	validWS := false
	if st.ActiveWorkspaceID != "" {
		for _, ws := range wsList {
			if ws.ID == st.ActiveWorkspaceID {
				c.activeWorkspaceID = ws.ID
				validWS = true
				break
			}
		}
	}
	if !validWS && len(wsList) > 0 {
		c.activeWorkspaceID = wsList[0].ID
	}
	if c.activeWorkspaceID != "" {
		c.loadWorkspaceUIState(c.activeWorkspaceID)
	}
}

func (c *controller) loadWorkspaceUIState(wsID string) {
	c.expandedDirs = make(map[string]bool)
	for rel, on := range c.expandedDirsByWS[wsID] {
		if on {
			c.expandedDirs[rel] = true
		}
	}
	c.activeDirRel = c.activeDirByWS[wsID]
	c.openTabs = append([]string(nil), c.tabsByWorkspace[wsID]...)
	c.closedAllTabs = false
	if docID := c.activeDocByWS[wsID]; docID != "" {
		c.selectedDocID = docID
	} else if len(c.openTabs) > 0 {
		c.selectedDocID = c.openTabs[0]
	} else {
		c.selectedDocID = ""
	}
	c.expandRev++
	c.tabRev++
}

func (c *controller) snapshotUIState() wd.UIState {
	if c.activeWorkspaceID != "" {
		expCopy := make(map[string]bool, len(c.expandedDirs))
		for rel, on := range c.expandedDirs {
			if on {
				expCopy[rel] = true
			}
		}
		if c.expandedDirsByWS == nil {
			c.expandedDirsByWS = make(map[string]map[string]bool)
		}
		c.expandedDirsByWS[c.activeWorkspaceID] = expCopy
		if c.activeDirByWS == nil {
			c.activeDirByWS = make(map[string]string)
		}
		c.activeDirByWS[c.activeWorkspaceID] = c.activeDirRel
		if c.tabsByWorkspace == nil {
			c.tabsByWorkspace = make(map[string][]string)
		}
		c.tabsByWorkspace[c.activeWorkspaceID] = append([]string(nil), c.openTabs...)
		if c.activeDocByWS == nil {
			c.activeDocByWS = make(map[string]string)
		}
		c.activeDocByWS[c.activeWorkspaceID] = c.selectedDocID
	}

	st := wd.UIState{
		ActiveWorkspaceID: c.activeWorkspaceID,
		ActiveDirByWS:     make(map[string]string, len(c.activeDirByWS)),
		ExpandedDirsByWS:  make(map[string][]string, len(c.expandedDirsByWS)),
		OpenTabsByWS:      make(map[string][]string, len(c.tabsByWorkspace)),
		ActiveDocByWS:     make(map[string]string, len(c.activeDocByWS)),
		RailWidth:         c.railWidth,
		ListWidth:         c.listWidth,
	}
	for wsID, dir := range c.activeDirByWS {
		if dir != "" {
			st.ActiveDirByWS[wsID] = dir
		}
	}
	for wsID, m := range c.expandedDirsByWS {
		var list []string
		for rel, on := range m {
			if on && rel != "" {
				list = append(list, rel)
			}
		}
		if len(list) > 0 {
			sort.Strings(list)
			st.ExpandedDirsByWS[wsID] = list
		}
	}
	for wsID, tabs := range c.tabsByWorkspace {
		if len(tabs) > 0 {
			st.OpenTabsByWS[wsID] = append([]string(nil), tabs...)
		}
	}
	for wsID, docID := range c.activeDocByWS {
		if docID != "" {
			st.ActiveDocByWS[wsID] = docID
		}
	}
	for id, on := range c.pinnedTabs {
		if on && id != "" {
			st.PinnedTabs = append(st.PinnedTabs, id)
		}
	}
	sort.Strings(st.PinnedTabs)
	c.savedRailWidth = c.railWidth
	c.savedListWidth = c.listWidth
	return st
}

func (c *controller) persistUIState() {
	if c.deps.Service == nil {
		return
	}
	st := c.snapshotUIState()
	_ = c.deps.Service.SaveUIState(st)
}

func (c *controller) schedulePaneWidthPersistIfChanged() {
	if c.deps.Service == nil {
		return
	}
	if c.railWidth == c.savedRailWidth && c.listWidth == c.savedListWidth {
		return
	}
	snap := c.snapshotUIState()
	svc := c.deps.Service
	c.mu.Lock()
	if c.panePersistTimer != nil {
		c.panePersistTimer.Stop()
	}
	c.panePersistTimer = time.AfterFunc(400*time.Millisecond, func() {
		c.mu.Lock()
		c.panePersistTimer = nil
		c.mu.Unlock()
		_ = svc.SaveUIState(snap)
	})
	c.mu.Unlock()
}

func NewView(deps Deps) (mygo.Content, func(*mygo.Window), func(), func()) {
	c := newController(deps)
	bind := func(win *mygo.Window) {
		c.mu.Lock()
		c.win = win
		c.mu.Unlock()
		c.officeHost.SetWindow(win)
		c.webHost.SetWindow(win)
		c.installWindowAccelerators(win)
	}
	refresh := func() {
		c.webHost.SetOnAddSensitive(c.quickAddSensitiveWord)
		if deps.Service != nil {
			deps.Service.IndexAllAsync()
		}
		c.invalidate()
	}
	cleanup := func() {
		c.mu.Lock()
		if c.panePersistTimer != nil {
			c.panePersistTimer.Stop()
			c.panePersistTimer = nil
		}
		c.mu.Unlock()
		c.persistUIState()
		c.officeHost.Close()
		c.officeConv.Close()
		c.webHost.Close()
		if c.unsub != nil {
			c.unsub()
		}
	}
	return ui.View(c.render), bind, refresh, cleanup
}

func (c *controller) installWindowAccelerators(win *mygo.Window) {
	if win == nil || win.IsDestroyed() {
		return
	}
	win.SetAutoHideMenuBar(true)
	win.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{
			Label: "文档",
			Submenu: []*mygo.MenuItem{
				{
					Label:       "添加敏感词到全局词典",
					Accelerator: "CmdOrCtrl+Shift+D",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						c.triggerQuickDictFromShortcut()
					},
				},
				{
					Label:       "聚焦全局搜索",
					Accelerator: "CmdOrCtrl+K",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						c.page = pageWorkspace
						c.focusSearchNext = true
						c.invalidate()
					},
				},
				{
					Label:       "复制当前文档脱敏全文",
					Accelerator: "CmdOrCtrl+Shift+C",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						c.copySelectedRedacted()
					},
				},
				{
					Label:       "关闭当前文档标签",
					Accelerator: "CmdOrCtrl+W",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						if c.page == pageWorkspace && len(c.openTabs) > 0 {
							c.closeActiveTab()
						}
					},
				},
			},
		},
	}))
}

func (c *controller) copySelectedRedacted() {
	if c.deps.Service != nil && c.selectedDocID != "" {
		if doc, ok := c.deps.Service.GetDocument(c.selectedDocID); ok {
			red := c.deps.Service.RedactText(doc.ExtractedText)
			c.copyText(red.RedactedText, fmt.Sprintf("已复制脱敏全文（隐藏 %d 处）", red.HitCount))
		}
	}
}

func (c *controller) currentWindow() *mygo.Window {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.win
}

func (c *controller) invalidate() {
	mygoui.Invalidate(c.currentWindow())
}

func (c *controller) releaseEmbeddedPreviews() {
	if c.officeHost != nil {
		c.officeHost.Release()
	}
	if c.webHost != nil {
		c.webHost.Release()
	}
}

func (c *controller) toggleDirExpanded(relPath string) {
	if relPath == "" {
		return
	}
	if c.expandedDirs == nil {
		c.expandedDirs = make(map[string]bool)
	}
	if c.expandedDirs[relPath] {
		delete(c.expandedDirs, relPath)
	} else {
		c.expandedDirs[relPath] = true
	}
	c.expandRev++
	c.persistUIState()
	c.invalidate()
}

func (c *controller) collapseAllDirs() {
	if len(c.expandedDirs) == 0 {
		return
	}
	c.expandedDirs = make(map[string]bool)
	c.expandRev++
	c.persistUIState()
	c.invalidate()
}

func (c *controller) isEffectiveDirDirectOnly() bool {
	if c.activeDirRel == "" || strings.TrimSpace(c.query) != "" || c.smartView != "all" {
		return false
	}
	switch c.dirScopeOverride {
	case "direct":
		return true
	case "all":
		return false
	default:
		// Smart default: if this folder has direct files AND subfolder files, focus on its direct files first.
		return c.cachedDirDirect > 0 && c.cachedDirTotal > c.cachedDirDirect
	}
}

func (c *controller) navigateToFolder(dirRel string) {
	dirRel = strings.Trim(strings.ReplaceAll(strings.TrimSpace(dirRel), "\\", "/"), "/")
	c.activeDirRel = dirRel
	c.smartView = "all"
	c.dirScopeOverride = ""
	c.dirScopeForDir = dirRel
	if dirRel != "" {
		parts := strings.Split(dirRel, "/")
		for i := 1; i < len(parts); i++ {
			c.expandedDirs[strings.Join(parts[:i], "/")] = true
		}
		c.expandRev++
	}
	c.persistUIState()
	c.invalidate()
}

func (c *controller) ensureHeaderCache(rev uint64) ([]wd.Workspace, bool) {
	if c.deps.Service == nil {
		return nil, false
	}
	if c.wsCacheRev != rev || c.cachedWorkspaces == nil {
		c.cachedWorkspaces = c.deps.Service.Workspaces()
		c.cachedMCPRunning = c.deps.Service.IsMCPRunning()
		c.wsCacheRev = rev
	}
	return c.cachedWorkspaces, c.cachedMCPRunning
}

func (c *controller) ensureWorkspaceData(rev uint64) (wd.ServiceStats, []wd.PinnedProject, []flatTreeRow, []wd.SearchHit) {
	wsID := c.activeWorkspaceID

	if c.statsCacheRev != rev || c.statsCacheWS != wsID {
		c.cachedStats = c.deps.Service.Stats(wsID)
		c.statsCacheRev = rev
		c.statsCacheWS = wsID
	}

	if c.pinsCacheRev != rev || c.pinsCacheWS != wsID {
		c.cachedPins = c.deps.Service.PinnedProjects(wsID)
		c.pinsCacheRev = rev
		c.pinsCacheWS = wsID
	}

	if c.excludedCacheRev != rev || c.excludedCacheWS != wsID {
		c.cachedExcluded = c.deps.Service.ExcludedDirectories(wsID)
		c.excludedCacheRev = rev
		c.excludedCacheWS = wsID
	}

	if c.treeCacheRev != rev || c.treeCacheWS != wsID {
		c.cachedTree = c.deps.Service.FolderTree(wsID)
		c.treeCacheRev = rev
		c.treeCacheWS = wsID
		c.treeCacheExpRev = ^uint64(0) // force re-flatten
	}
	if c.treeCacheExpRev != c.expandRev || c.treeCacheFilter != c.treeFilterQuery {
		c.cachedFlatTree = buildFilteredFlatTree(c.cachedTree, c.expandedDirs, c.treeFilterQuery)
		c.treeCacheExpRev = c.expandRev
		c.treeCacheFilter = c.treeFilterQuery
	}

	if c.activeDirRel != c.dirScopeForDir {
		c.dirScopeOverride = ""
		c.dirScopeForDir = c.activeDirRel
	}
	if c.dirCntCacheRev != rev || c.dirCntCacheWS != wsID || c.dirCntCacheDir != c.activeDirRel {
		if c.activeDirRel != "" {
			c.cachedDirDirect, c.cachedDirTotal = c.deps.Service.DirDirectAndTotalCounts(wsID, c.activeDirRel)
		} else {
			c.cachedDirDirect, c.cachedDirTotal = 0, 0
		}
		c.dirCntCacheRev = rev
		c.dirCntCacheWS = wsID
		c.dirCntCacheDir = c.activeDirRel
	}
	effectiveDirectOnly := c.isEffectiveDirDirectOnly()

	key := hitsFilterKey{
		rev:         rev,
		workspaceID: wsID,
		smartView:   c.smartView,
		dirRel:      c.activeDirRel,
		directOnly:  effectiveDirectOnly,
		kind:        c.activeKind,
		tag:         c.activeTag,
		query:       c.query,
		searchScope: c.searchScope,
		sortBy:      c.sortBy,
		foldVersion: c.foldVersion,
	}
	if !c.hitsCacheReady || c.hitsCacheKey != key {
		filterChanged := c.hitsCacheReady && (c.hitsCacheKey.workspaceID != key.workspaceID ||
			c.hitsCacheKey.smartView != key.smartView ||
			c.hitsCacheKey.dirRel != key.dirRel ||
			c.hitsCacheKey.directOnly != key.directOnly ||
			c.hitsCacheKey.kind != key.kind ||
			c.hitsCacheKey.tag != key.tag ||
			c.hitsCacheKey.query != key.query ||
			c.hitsCacheKey.searchScope != key.searchScope ||
			c.hitsCacheKey.sortBy != key.sortBy ||
			c.hitsCacheKey.foldVersion != key.foldVersion)

		c.cachedHits = c.deps.Service.ListDocuments(wd.ListFilter{
			WorkspaceID: wsID,
			SmartView:   c.smartView,
			DirRel:      c.activeDirRel,
			DirectOnly:  effectiveDirectOnly,
			Kind:        c.activeKind,
			Tag:         c.activeTag,
			Query:       c.query,
			SearchScope: c.searchScope,
			SortBy:      c.sortBy,
			FoldVersion: c.foldVersion,
		})
		if !c.hitsCacheReady || c.hitsCacheKey.rev != rev || c.hitsCacheKey.workspaceID != wsID {
			c.cachedVerCounts, c.cachedSnapCounts = c.deps.Service.VersionAndSnapshotCounts(wsID)
		}
		if filterChanged {
			c.docListState = ui.ListState{}
		}
		c.hitsCacheKey = key
		c.hitsCacheReady = true
	}

	return c.cachedStats, c.cachedPins, c.cachedFlatTree, c.cachedHits
}

func (c *controller) ensurePreviewMeta(rev uint64, d wd.Document) (wd.RedactResult, wd.DirAccess) {
	if c.previewCacheRev != rev || c.previewCacheDocID != d.ID {
		c.cachedRedactRes = c.deps.Service.RedactText(d.ExtractedText)
		c.cachedDocAccess = c.deps.Service.ResolveDirAccess(d.WorkspaceID, d.RelPath)
		c.previewCacheRev = rev
		c.previewCacheDocID = d.ID
	}
	return c.cachedRedactRes, c.cachedDocAccess
}

func (c *controller) ensureRedactionVersion(rev uint64) string {
	if c.deps.Service == nil {
		return ""
	}
	if c.redVerCacheRev != rev || c.cachedRedVer == "" {
		c.cachedRedVer = c.deps.Service.RedactionVersion()
		c.redVerCacheRev = rev
	}
	return c.cachedRedVer
}

func (c *controller) ensureRedactedOfficeCopyAsync(docID, key string) (path string, loading bool, errMsg string) {
	if c.deps.Service == nil {
		return "", false, "工作文档服务不可用"
	}
	c.redOfficeMu.Lock()
	if entry, ok := c.redOfficeMap[key]; ok {
		p, l, e := entry.path, entry.loading, entry.err
		c.redOfficeMu.Unlock()
		return p, l, e
	}
	if len(c.redOfficeMap) >= 32 {
		c.redOfficeMap = make(map[string]*redactedOfficePrepEntry)
	}
	entry := &redactedOfficePrepEntry{loading: true}
	c.redOfficeMap[key] = entry
	c.redOfficeMu.Unlock()

	go func() {
		outPath, _, err := c.deps.Service.EnsureRedactedOfficeCopy(docID)
		c.redOfficeMu.Lock()
		if cur, ok := c.redOfficeMap[key]; ok && cur == entry {
			cur.loading = false
			if err != nil {
				cur.err = err.Error()
			} else {
				cur.path = outPath
			}
		}
		c.redOfficeMu.Unlock()
		c.invalidate()
	}()
	return "", true, ""
}

func (c *controller) retryRedactedOfficeCopy(key string) {
	c.redOfficeMu.Lock()
	delete(c.redOfficeMap, key)
	c.redOfficeMu.Unlock()
}

func redactedExportDefaultName(d wd.Document) (name string, extNoDot string) {
	lower := strings.ToLower(d.Name)
	for _, compound := range []string{".drawio.xml", ".excalidraw.json"} {
		if strings.HasSuffix(lower, compound) {
			stem := d.Name[:len(d.Name)-len(compound)]
			return stem + "_脱敏" + compound, strings.TrimPrefix(filepath.Ext(compound), ".")
		}
	}
	ext := filepath.Ext(d.Name)
	stem := strings.TrimSuffix(d.Name, ext)
	if stem == "" {
		stem = "文档"
	}
	extLower := strings.ToLower(ext)
	switch {
	case extLower == ".docx" || extLower == ".pptx" || extLower == ".xlsx" || extLower == ".xlsm" ||
		extLower == ".drawio" || extLower == ".dio" || extLower == ".excalidraw" ||
		extLower == ".html" || extLower == ".htm" || extLower == ".svg" ||
		extLower == ".mmd" || extLower == ".mermaid" ||
		d.Kind == wd.KindMarkdown || d.Kind == wd.KindText || d.Kind == wd.KindTable:
		if ext == "" {
			ext = ".txt"
		}
		return stem + "_脱敏" + ext, strings.TrimPrefix(strings.ToLower(ext), ".")
	default:
		return stem + "_脱敏.txt", "txt"
	}
}

func (c *controller) exportRedactedDocumentDialog(d wd.Document) {
	if c.deps.Service == nil {
		return
	}
	if d.CloudOnly {
		c.showToast("纯云端占位文件请先同步到本地后再导出脱敏副本")
		return
	}
	defName, extNoDot := redactedExportDefaultName(d)
	defPath := defName
	if d.FullPath != "" {
		defPath = filepath.Join(filepath.Dir(d.FullPath), defName)
	}
	filters := []mygo.FileFilter{}
	if extNoDot != "" {
		filters = append(filters, mygo.FileFilter{
			Name:       fmt.Sprintf("脱敏文档 (*.%s)", extNoDot),
			Extensions: []string{extNoDot},
		})
	}
	filters = append(filters, mygo.FileFilter{Name: "所有文件", Extensions: []string{"*"}})
	win := c.currentWindow()
	go func() {
		dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      win,
			Title:       "导出脱敏副本（不修改原文件）",
			DefaultPath: defPath,
			Filters:     filters,
		})
		if err != nil || strings.TrimSpace(dest) == "" {
			return
		}
		c.showToast(fmt.Sprintf("正在导出脱敏副本「%s」，请稍候…", filepath.Base(dest)))
		hits, err := c.deps.Service.ExportRedactedDocument(d.ID, dest)
		if err != nil {
			c.showToast("导出失败：" + err.Error())
			return
		}
		c.showToast(fmt.Sprintf("已导出脱敏副本「%s」（替换 %d 处敏感内容）", filepath.Base(dest), hits))
	}()
}

func (c *controller) ensureVersionStack(rev uint64, docID string) ([]wd.Document, []wd.OverwriteSnapshot) {
	if c.verStackCacheRev != rev || c.verStackCacheID != docID {
		c.cachedVerMembers = c.deps.Service.VersionMembers(docID)
		c.cachedVerSnaps = c.deps.Service.SnapshotsForDoc(docID)
		c.verStackCacheRev = rev
		c.verStackCacheID = docID
	}
	return c.cachedVerMembers, c.cachedVerSnaps
}

func flattenFolderTree(nodes []*wd.FolderNode, expanded map[string]bool) []flatTreeRow {
	var out []flatTreeRow
	var walk func(list []*wd.FolderNode)
	walk = func(list []*wd.FolderNode) {
		for _, n := range list {
			hasCh := len(n.Children) > 0
			exp := hasCh && expanded[n.RelPath]
			out = append(out, flatTreeRow{
				node:        n,
				hasChildren: hasCh,
				expanded:    exp,
			})
			if exp {
				walk(n.Children)
			}
		}
	}
	walk(nodes)
	return out
}

func (c *controller) showToast(msg string) {
	until := time.Now().Add(2400 * time.Millisecond)
	c.mu.Lock()
	c.toast = msg
	c.toastHasUndo = false
	c.toastUntil = until
	c.mu.Unlock()
	c.invalidate()
	go func(msg string, expectedUntil time.Time) {
		time.Sleep(2500 * time.Millisecond)
		c.mu.Lock()
		cleared := false
		if c.toast == msg && c.toastUntil.Equal(expectedUntil) && time.Now().After(c.toastUntil) {
			c.toast = ""
			c.toastHasUndo = false
			cleared = true
		}
		c.mu.Unlock()
		if cleared {
			c.invalidate()
		}
	}(msg, until)
}

func (c *controller) currentToast() (msg string, hasUndo bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.toast == "" || !time.Now().Before(c.toastUntil) {
		return "", false
	}
	return c.toast, c.toastHasUndo
}

func (c *controller) saveEditedFileByPath(filePath string, data []byte) error {
	if c.deps.Service == nil {
		return fmt.Errorf("工作文档服务不可用")
	}
	clean := filepath.Clean(filePath)
	if c.selectedDocID != "" {
		if d, ok := c.deps.Service.GetDocument(c.selectedDocID); ok && strings.EqualFold(filepath.Clean(d.FullPath), clean) {
			_, err := c.deps.Service.SaveLocalFileContent(d.ID, data)
			return err
		}
	}
	for _, ws := range c.deps.Service.Workspaces() {
		rel, err := filepath.Rel(ws.RootPath, clean)
		if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			continue
		}
		docs := c.deps.Service.ListDocuments(wd.ListFilter{WorkspaceID: ws.ID})
		for _, h := range docs {
			if strings.EqualFold(filepath.Clean(h.Doc.FullPath), clean) {
				_, err := c.deps.Service.SaveLocalFileContent(h.Doc.ID, data)
				return err
			}
		}
	}
	return fmt.Errorf("未找到对应的工作区文档")
}

func (c *controller) copyText(s string, toast string) {
	if s == "" {
		return
	}
	ok := false
	if c.deps.CopyText != nil {
		ok = c.deps.CopyText(s)
	}
	if ok {
		c.showToast(toast)
	} else {
		c.showToast("复制失败")
	}
}

func (c *controller) isMaximized() bool {
	if w := c.currentWindow(); w != nil && !w.IsDestroyed() {
		return w.IsMaximized()
	}
	return false
}

func (c *controller) pickAndMountWorkspace() {
	win := c.currentWindow()
	go func() {
		var chosen string
		var err error
		if c.deps.PickDirectory != nil {
			chosen, err = c.deps.PickDirectory()
		} else {
			paths, dErr := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:    win,
				Title:     "选择要挂载的工作文档文件夹",
				Directory: true,
			})
			err = dErr
			if len(paths) > 0 {
				chosen = paths[0]
			}
		}
		if err != nil || strings.TrimSpace(chosen) == "" || c.deps.Service == nil {
			return
		}
		ws, err := c.deps.Service.AddWorkspace(chosen, "")
		if err != nil {
			c.showToast("挂载失败：" + err.Error())
			return
		}
		c.switchWorkspaceTabs(c.activeWorkspaceID, ws.ID)
		c.activeWorkspaceID = ws.ID
		c.smartView = "all"
		c.persistUIState()
		c.showToast(fmt.Sprintf("已挂载「%s」（%d 份文档）", ws.Name, ws.DocCount))
		// 0-second cold-start onboarding: automatically sniff high-frequency candidate sensitive words.
		if cands := c.deps.Service.SniffWorkspaceCandidates(ws.ID, 20); len(cands) > 0 {
			c.openSnifferModal(ws.ID)
		}
	}()
}

func (c *controller) openDocumentPrimary(doc wd.Document) {
	if doc.FullPath == "" {
		return
	}
	switch doc.Kind {
	case wd.KindMarkdown, wd.KindText:
		if c.deps.OpenInNotepad != nil {
			c.deps.OpenInNotepad(doc.FullPath)
			return
		}
	case wd.KindImage:
		if c.deps.OpenInImageViewer != nil {
			c.deps.OpenInImageViewer(doc.FullPath)
			return
		}
	}
	if c.deps.OpenWithSystem != nil {
		c.deps.OpenWithSystem(doc.FullPath)
	}
}

func (c *controller) render(ctx *ui.Context) {
	mygoui.ApplyPreset(ctx, mygoui.PresetWorkDocs)
	ctx.Root().Background(pal.canvas)

	// Keyboard shortcuts matching the approved HCI workflow.
	ctx.OnWindowShortcut(ui.Ctrl, ui.KeyComma, func() {
		if c.page == pageSettings {
			c.page = pageWorkspace
			c.invalidate()
		} else {
			c.openSettings("")
		}
	})
	ctx.OnWindowShortcut(ui.Ctrl, ui.KeyK, func() {
		c.page = pageWorkspace
		c.focusSearchNext = true
		c.invalidate()
	})
	ctx.OnWindowShortcut(ui.Ctrl, ui.KeyF, func() {
		c.page = pageWorkspace
		c.focusSearchNext = true
		c.invalidate()
	})
	ctx.OnWindowShortcut(ui.Ctrl|ui.Shift, ui.KeyM, func() {
		if c.page == pageWorkspace && c.selectedDocID != "" {
			c.setDocRedactedView(c.selectedDocID, !c.isDocRedactedView(c.selectedDocID))
			c.inspectedToken = ""
			c.invalidate()
		}
	})
	ctx.OnWindowShortcut(ui.Ctrl|ui.Shift, ui.KeyC, func() {
		c.copySelectedRedacted()
	})
	ctx.OnWindowShortcut(ui.Ctrl|ui.Shift, ui.KeyD, func() {
		c.triggerQuickDictFromShortcut()
	})
	ctx.OnWindowShortcut(ui.Ctrl, ui.KeyW, func() {
		if c.page == pageWorkspace && len(c.openTabs) > 0 {
			c.closeActiveTab()
		}
	})
	ctx.OnWindowShortcut(ui.Ctrl, ui.KeyTab, func() {
		if c.page == pageWorkspace {
			c.cycleOpenTab(1)
		}
	})
	ctx.OnWindowShortcut(ui.Ctrl|ui.Shift, ui.KeyTab, func() {
		if c.page == pageWorkspace {
			c.cycleOpenTab(-1)
		}
	})
	ctx.OnWindowShortcut(0, ui.KeyUp, func() {
		if c.page == pageWorkspace && !c.hasInlineTextPrompt() && len(c.cachedHits) > 0 {
			c.stepDocSelection(-1)
		}
	})
	ctx.OnWindowShortcut(0, ui.KeyDown, func() {
		if c.page == pageWorkspace && !c.hasInlineTextPrompt() && len(c.cachedHits) > 0 {
			c.stepDocSelection(1)
		}
	})
	ctx.OnWindowShortcut(0, ui.KeyF2, func() {
		if c.page == pageWorkspace && !c.moveModalOpen && c.selectedDocID != "" && c.deps.Service != nil {
			if d, ok := c.deps.Service.GetDocument(c.selectedDocID); ok && !d.CloudOnly {
				c.beginRenameDoc(d)
			}
		}
	})
	ctx.OnWindowShortcut(ui.Ctrl, ui.KeyM, func() {
		if c.page == pageWorkspace && !c.hasInlineTextPrompt() {
			if ids := c.selectedDocIDList(); len(ids) > 0 {
				c.beginMoveDocs(ids)
			}
		}
	})
	ctx.OnWindowShortcut(ui.Ctrl, ui.KeyZ, func() {
		if c.page == pageWorkspace && !c.hasInlineTextPrompt() && c.lastMoveUndo != nil {
			c.undoLastMove()
		}
	})
	ctx.OnWindowShortcut(0, ui.KeyEscape, func() {
		switch {
		case c.sniffModalOpen:
			c.closeSnifferModal()
		case c.addDictOpen:
			c.closeDictModal()
		case c.modelScanModalOpen:
			c.closeModelScanModal()
		case c.moveModalOpen:
			c.closeMoveModal()
		case c.shareModalOpen:
			c.closeShareArchiveModal()
		case c.inspectedToken != "":
			c.inspectedToken = ""
		case c.createMode != "" || c.renameDocID != "" || c.moveDocID != "" || c.deleteDocID != "":
			c.clearInlineListBars()
		case c.overflowOpen || c.wsMenuOpen || c.anyTopMenuOpen() || c.tagInputOpen || c.noteEditOpen || c.entitiesPopoverOpen || c.tabMenuOpen:
			c.overflowOpen = false
			c.wsMenuOpen = false
			c.closeAllTopMenus()
			c.unmountConfirmID = ""
			c.tagInputOpen = false
			c.noteEditOpen = false
			c.entitiesPopoverOpen = false
			c.tabMenuOpen = false
		case len(c.selectedDocIDs) > 0:
			c.clearMultiSelect()
		case c.treeFilterOpen:
			c.treeFilterOpen = false
			c.treeFilterQuery = ""
		case c.page != pageWorkspace:
			c.page = pageWorkspace
		case c.query != "":
			c.query = ""
		}
		c.invalidate()
	})

	var rev uint64
	if c.deps.Service != nil {
		rev = c.deps.Service.Revision()
		if focusID := c.deps.Service.ConsumePendingShareFocus(); focusID != "" {
			c.openShareArchiveModal(focusID)
		}
	}

	ui.Column(ctx).Fill().Background(pal.canvas).Children(func() {
		c.renderTitleBar(ctx, rev)

		switch c.page {
		case pageSettings:
			c.releaseEmbeddedPreviews()
			c.renderSettingsPage(ctx)
		default:
			c.renderWorkspacePage(ctx, rev)
		}

		// Spacious Tree-Picker Move Modal (renders over dimmed backdrop; hides native WebView/Office via occlusion)
		c.renderMoveTreeModal(ctx)
		// Incoming WeChat / Windows Share-Target Archive Modal
		c.renderShareArchiveModal(ctx, rev)
		// Local NER Model Smart Scan Discovery Modal
		c.renderModelScanModal(ctx)
		// Add / Batch / Edit Sensitive Word Modal
		c.renderDictEntryModal(ctx)
		// Directory High-Frequency Candidate Sniffer Onboarding Modal
		c.renderSnifferModal(ctx)

		// Non-layout-shifting toast feedback pill (with interactive 1-click Undo for moves).
		if toastMsg, toastUndo := c.currentToast(); toastMsg != "" {
			canUndo := toastUndo && c.lastMoveUndo != nil
			toastRow := ui.Row(ctx.Key("wd-toast")).
				Absolute().
				Right(18).
				Bottom(44).
				Padding(7, 13).
				Gap(10).
				Radius(7).
				AlignItems(ui.Center).
				Background(pal.inkPrimary).
				Shadow(0, 6, 18, 0, ui.RGBA(28, 25, 23, 0.22))
			if !canUndo {
				toastRow.PassThrough()
			}
			toastRow.Children(func() {
				ui.Text(ctx, toastMsg).FontSize(12).TextColor(pal.white).SingleLine()
				if canUndo {
					uBtn := ui.Row(ctx.Key("wd-toast-undo")).
						Height(22).Padding(0, 8).Radius(4).
						Background(pal.accent).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if uBtn.Hovered() {
						uBtn.Background(pal.accentHover)
					}
					uBtn.Children(func() {
						ui.Text(ctx, "撤销").FontSize(11).FontWeight(600).TextColor(pal.white).SingleLine()
					})
					if uBtn.Clicked() {
						c.undoLastMove()
					}
				}
			})
		}
	})
}

func (c *controller) renderWorkspacePage(ctx *ui.Context, rev uint64) {
	if c.deps.Service == nil {
		return
	}
	workspaces, mcpRunning := c.ensureHeaderCache(rev)
	if len(workspaces) == 0 {
		c.releaseEmbeddedPreviews()
		c.renderEmptyOnboarding(ctx)
		return
	}
	if c.activeWorkspaceID == "" {
		c.activeWorkspaceID = workspaces[0].ID
	}

	stats, pins, flatTree, hits := c.ensureWorkspaceData(rev)

	// Keep selection valid in O(1) without scanning hits on every scroll/hover frame.
	var selectedDoc *wd.Document
	if c.selectedDocID != "" {
		if c.selDocCacheRev == rev && c.selDocCacheID == c.selectedDocID && c.selDocCacheOK {
			d := c.selDocCache
			selectedDoc = &d
		} else if d, ok := c.deps.Service.GetDocument(c.selectedDocID); ok && d.WorkspaceID == c.activeWorkspaceID {
			c.selDocCache = d
			c.selDocCacheRev = rev
			c.selDocCacheID = c.selectedDocID
			c.selDocCacheOK = true
			selectedDoc = &d
		} else {
			c.selDocCacheOK = false
		}
	}
	if selectedDoc == nil && !c.closedAllTabs && len(hits) > 0 {
		d := hits[0].Doc
		selectedDoc = &d
		c.selectedDocID = d.ID
		c.selDocCache = d
		c.selDocCacheRev = rev
		c.selDocCacheID = d.ID
		c.selDocCacheOK = true
		if c.findTabIndex(d.ID) < 0 {
			c.openTabs = append(c.openTabs, d.ID)
			c.tabRev++
		}
	}

	// Draggable 3-column desktop split (Left Rail | Middle List | Right Preview)
	ui.Split(ctx, &c.railWidth, func() {
		c.renderLeftRail(ctx, stats, pins, flatTree, mcpRunning)
	}, func() {
		ui.Split(ctx, &c.listWidth, func() {
			c.renderMiddleList(ctx, rev, hits, stats)
		}, func() {
			c.renderRightPreview(ctx, rev, selectedDoc, stats)
		}).SplitLimits(ui.SplitLimits{FirstMin: 260, FirstMax: 580, SecondMin: 360}).SplitReset(372).Fill()
	}).SplitLimits(ui.SplitLimits{FirstMin: 180, FirstMax: 420, SecondMin: 600}).SplitReset(244).Fill().Grow(1).MinHeight(0)
	c.schedulePaneWidthPersistIfChanged()
}

func (c *controller) renderEmptyOnboarding(ctx *ui.Context) {
	ui.Column(ctx).Fill().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Gap(16).Children(func() {
		ui.Box(ctx).Size(64, 64).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if bmp := getWorkDocsBrandBitmap(); bmp != nil {
				ui.Image(ctx, bmp).Size(58, 58).Fit(ui.Contain)
			} else {
				ui.Icon(ctx, lucide.FolderLock()).Size(44, 44).TextColor(pal.inkPrimary)
			}
		})
		ui.Text(ctx, "挂载你的工作文档目录").FontSize(20).FontWeight(600).TextColor(pal.inkPrimary)
		ui.Text(ctx, "零侵入原位管理 OneDrive / 本地多格式工作文档（Office / PDF / HTML / 表格 / Markdown / 图片 / 音视频），内置全文秒搜与读写双向自动脱敏 MCP。").
			FontSize(13).TextColor(pal.inkSecondary).MaxWidth(540)

		ui.Row(ctx).Gap(10).Margin(8, 0, 0, 0).AlignItems(ui.Center).Children(func() {
			if obsidianButton(ctx.Key("onboard-mount"), "+ 选择工作文件夹", true).Height(36).Padding(0, 18).Clicked() {
				c.pickAndMountWorkspace()
			}
			if obsidianButton(ctx.Key("onboard-dict"), "配置全局脱敏词典", false).Height(36).Padding(0, 16).Clicked() {
				c.openSettings(settingsTabDict)
			}
			if obsidianButton(ctx.Key("onboard-mcp"), "查看 MCP 接入", false).Height(36).Padding(0, 16).Clicked() {
				c.openSettings(settingsTabConnect)
			}
		})
	})
}

func (c *controller) renderLeftRail(ctx *ui.Context, stats wd.ServiceStats, pins []wd.PinnedProject, flatTree []flatTreeRow, mcpRunning bool) {
	ui.Column(ctx).
		Fill().
		Background(pal.rail).
		BorderWidth(0, 1, 0, 0).
		BorderColor(pal.border).
		Children(func() {
			// 1. Smart Views (compact fixed top block)
			ui.Column(ctx).Padding(10, 10, 6, 10).Gap(2).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
				ui.Text(ctx, "智能视图").FontSize(11).FontWeight(600).TextColor(pal.inkMuted).Padding(0, 8, 3, 8)
				smartItems := []struct {
					id    string
					label string
					icon  *ui.SVG
					count int
				}{
					{"all", "全部文档", lucide.FileText(), stats.TotalDocs},
					{"recent", "最近修改", lucide.Clock(), stats.RecentDocs},
					{"starred", "星标收藏", lucide.Star(), stats.StarredDocs},
					{"versions", "版本归组", lucide.Layers(), stats.VersionGroups},
				}
				for _, item := range smartItems {
					active := c.activeDirRel == "" && c.smartView == item.id && c.activeKind == "" && c.activeTag == ""
					row := ui.Row(ctx.Key("smart-"+item.id)).
						Height(29).Padding(0, 8).Gap(8).Radius(6).
						AlignItems(ui.Center).AlignSelf(ui.Stretch).Cursor(ui.CursorPointer)
					dropHighlight := false
					if item.id == "all" {
						if p, over := ui.DragOver[workdocDragPayload](row); over && c.canDropPayloadOnDir(p, "") {
							dropHighlight = true
						}
						if p, dropped := ui.Drop[workdocDragPayload](row); dropped && c.canDropPayloadOnDir(p, "") {
							c.executeDragDrop(p, "")
						}
					}
					if dropHighlight {
						row.Background(pal.accentBg).Border(1.5, pal.accent)
					} else if active {
						row.Background(pal.selected).BorderWidth(0, 0, 0, 3).BorderColor(pal.accent)
					} else if row.Hovered() {
						row.Background(pal.hover)
					}
					row.Children(func() {
						iconCol := pal.inkSecondary
						fw := 400
						fg := pal.inkSecondary
						cntCol := pal.inkMuted
						if active || dropHighlight {
							iconCol = pal.accent
							fw = 600
							fg = pal.accentText
							cntCol = pal.accent
						}
						ui.Icon(ctx, item.icon).Size(14, 14).TextColor(iconCol)
						ui.Text(ctx, item.label).FontSize(13).FontWeight(fw).TextColor(fg).Grow(1).SingleLine()
						if dropHighlight {
							ui.Text(ctx, "移至根目录").FontSize(10).FontWeight(600).TextColor(pal.accentText).SingleLine()
						} else {
							ui.Text(ctx, fmt.Sprintf("%d", item.count)).Font(mygoui.MonoFont).FontSize(11).FontWeight(fw).TextColor(cntCol).SingleLine()
						}
					})
					if row.Clicked() {
						c.smartView = item.id
						c.activeDirRel = ""
						c.activeKind = ""
						c.activeTag = ""
						c.invalidate()
					}
				}
			})

			// 2. Pinned Projects (only if any)
			if len(pins) > 0 {
				ui.Column(ctx).Padding(4, 10, 6, 10).Gap(2).AlignSelf(ui.Stretch).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).Shrink(0).Children(func() {
					ui.Text(ctx, "常用项目").FontSize(11).FontWeight(600).TextColor(pal.inkMuted).Padding(4, 8, 2, 8)
					for _, p := range pins[:min(len(pins), 4)] {
						p := p
						active := c.activeDirRel == p.RelPath
						row := ui.Row(ctx.Key("pin-"+p.ID)).
							Height(28).Padding(0, 8).Gap(6).Radius(6).
							AlignItems(ui.Center).AlignSelf(ui.Stretch).Cursor(ui.CursorPointer)
						dropHighlight := false
						if payload, over := ui.DragOver[workdocDragPayload](row); over && c.canDropPayloadOnDir(payload, p.RelPath) {
							dropHighlight = true
						}
						if payload, dropped := ui.Drop[workdocDragPayload](row); dropped && c.canDropPayloadOnDir(payload, p.RelPath) {
							c.executeDragDrop(payload, p.RelPath)
						}
						if dropHighlight {
							row.Background(pal.accentBg).Border(1.5, pal.accent)
						} else if active {
							row.Background(pal.selected).BorderWidth(0, 0, 0, 3).BorderColor(pal.accent)
						} else if row.Hovered() {
							row.Background(pal.hover)
						}
						row.Children(func() {
							ui.Icon(ctx, lucide.Pin()).Size(12, 12).TextColor(pal.accent)
							fg := pal.inkPrimary
							if active || dropHighlight {
								fg = pal.accentText
							}
							ui.Text(ctx, p.Name).FontSize(12).FontWeight(600).TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if dropHighlight {
								ui.Text(ctx, "移入").FontSize(10).FontWeight(600).TextColor(pal.accentText).SingleLine()
							}
						})
						if row.Clicked() {
							c.activeDirRel = p.RelPath
							c.smartView = "all"
							c.persistUIState()
							c.invalidate()
						}
					}
				})
			}

			// 3. Directory Tree Header + Virtualized ui.List (default collapsed, double-click expands/collapses)
			ui.Row(ctx).
				Padding(8, 12, 4, 16).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).
				BorderWidth(1, 0, 0, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					ui.Text(ctx, "目录树").FontSize(11).FontWeight(600).TextColor(pal.inkMuted).Grow(1)
					if len(c.expandedDirs) > 0 {
						colAll := ui.Row(ctx.Key("collapse-all-dirs")).Padding(2, 5).Radius(4).Cursor(ui.CursorPointer)
						if colAll.Hovered() {
							colAll.Background(pal.hover)
						}
						colAll.Children(func() {
							ui.Text(ctx, "全部收起").FontSize(11).TextColor(pal.inkSecondary).SingleLine()
						})
						if colAll.Clicked() {
							c.collapseAllDirs()
						}
					}
					if c.activeDirRel != "" {
						pinBtn := ui.Row(ctx.Key("pin-cur-dir")).Padding(2, 5).Radius(4).Cursor(ui.CursorPointer)
						if pinBtn.Hovered() {
							pinBtn.Background(pal.hover)
						}
						pinBtn.Children(func() {
							ui.Text(ctx, "钉选").FontSize(11).FontWeight(500).TextColor(pal.accent).SingleLine()
						})
						if pinBtn.Clicked() {
							added, _ := c.deps.Service.TogglePinProject(c.activeWorkspaceID, c.activeDirRel, filepath.Base(c.activeDirRel))
							if added {
								c.showToast("已钉选到常用项目")
							} else {
								c.showToast("已取消项目钉选")
							}
						}
					}
					// Quick directory tree search button (for workspaces with hundreds of folders)
					filterBtn := ui.ButtonBase(ctx.Key("tree-filter-toggle")).Size(20, 20).Radius(4).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
					if c.treeFilterOpen || c.treeFilterQuery != "" {
						filterBtn.Background(pal.selected)
					} else if filterBtn.Hovered() {
						filterBtn.Background(pal.hover)
					}
					filterBtn.Children(func() {
						icCol := pal.inkSecondary
						if c.treeFilterOpen || c.treeFilterQuery != "" {
							icCol = pal.accent
						}
						ui.Icon(ctx, lucide.Search()).Size(12, 12).TextColor(icCol)
					})
					if filterBtn.Clicked() {
						c.treeFilterOpen = !c.treeFilterOpen
						if c.treeFilterOpen {
							c.treeFilterFocusNext = true
						} else {
							c.treeFilterQuery = ""
						}
						c.invalidate()
					}

					addDirBtn := ui.ButtonBase(ctx.Key("tree-new-folder")).Size(20, 20).Radius(4).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
					if addDirBtn.Hovered() {
						addDirBtn.Background(pal.hover)
					}
					addDirBtn.Children(func() {
						ui.Icon(ctx, lucide.FolderPlus()).Size(12, 12).TextColor(pal.inkSecondary)
					})
					if addDirBtn.Clicked() {
						c.beginCreateInDir("folder", c.activeDirRel)
					}
				})

			// Quick folder-tree filter bar
			if c.treeFilterOpen {
				ui.Row(ctx).Padding(2, 10, 6, 10).Gap(4).AlignItems(ui.Center).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
					inp := field.Input(ctx.Key("tree-filter-inp"), &c.treeFilterQuery, field.InputProps{
						Size:        theme.Small,
						Placeholder: "筛选目录名…",
						Prefix:      lucide.Search(),
					}).Grow(1)
					if c.treeFilterFocusNext {
						inp.Focus()
						c.treeFilterFocusNext = false
					}
					if inp.Changed() {
						c.invalidate()
					}
					if c.treeFilterQuery != "" {
						clr := ui.ButtonBase(ctx.Key("tree-filter-clear")).Size(20, 20).Radius(4).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if clr.Hovered() {
							clr.Background(pal.hover)
						}
						clr.Children(func() {
							ui.Icon(ctx, lucide.X()).Size(11, 11).TextColor(pal.inkMuted)
						})
						if clr.Clicked() {
							c.treeFilterQuery = ""
							c.invalidate()
						}
					}
				})
			}

			c.treeListState.Key = func(i int) any {
				if i >= 0 && i < len(flatTree) {
					return flatTree[i].node.RelPath
				}
				return i
			}
			ui.List(ctx, &c.treeListState, len(flatTree), func(idx int) {
				if idx < 0 || idx >= len(flatTree) {
					return
				}
				item := flatTree[idx]
				n := item.node
				active := c.activeDirRel == n.RelPath
				indent := float32(6 + min(n.Depth, 5)*14)

				rowWrap := ui.Row(ctx.Key("trow-"+n.RelPath)).
					Height(28).
					Padding(0, 8, 0, indent).
					Gap(2).
					AlignItems(ui.Center).
					AlignSelf(ui.Stretch)

				// Support BOTH dropping docs/folders onto this directory AND dragging this folder elsewhere!
				dropHighlight := false
				if payload, over := ui.DragOver[workdocDragPayload](rowWrap); over && c.canDropPayloadOnDir(payload, n.RelPath) {
					dropHighlight = true
					c.noteDragHoverDir(n.RelPath, item.hasChildren, item.expanded)
				}
				if payload, dropped := ui.Drop[workdocDragPayload](rowWrap); dropped && c.canDropPayloadOnDir(payload, n.RelPath) {
					c.executeDragDrop(payload, n.RelPath)
				}
				rowWrap.Drag(workdocDragPayload{
					FolderRel: n.RelPath,
					Label:     n.DisplayName,
				})

				if dropHighlight {
					rowWrap.Background(pal.accentBg).Border(1.5, pal.accent).Radius(5)
				} else if active {
					rowWrap.Background(pal.selected).BorderWidth(0, 0, 0, 3).BorderColor(pal.accent)
				} else if rowWrap.Hovered() {
					rowWrap.Background(pal.hover)
				}

				rowWrap.Children(func() {
					// Disclosure chevron (single click toggles expand/collapse)
					if item.hasChildren {
						chev := ui.ButtonBase(ctx.Key("tchev-"+n.RelPath)).
							Size(18, 22).Radius(4).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if chev.Hovered() {
							chev.Background(pal.selected)
						}
						chev.Children(func() {
							if item.expanded {
								ui.Icon(ctx, lucide.ChevronDown()).Size(12, 12).TextColor(pal.inkMuted)
							} else {
								ui.Icon(ctx, lucide.ChevronRight()).Size(12, 12).TextColor(pal.inkMuted)
							}
						})
						if chev.Clicked() {
							c.toggleDirExpanded(n.RelPath)
						}
					} else {
						ui.Box(ctx).Width(18).Height(22).Shrink(0)
					}

					// Main folder label area: single click selects, double click expands/collapses
					body := ui.Row(ctx.Key("tbody-"+n.RelPath)).
						FillHeight().Grow(1).MinWidth(0).Gap(6).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					body.Children(func() {
						if n.Access == wd.AccessDeny {
							ui.Icon(ctx, lucide.Lock()).Size(13, 13).TextColor(pal.crimson)
						} else if item.expanded || dropHighlight {
							ui.Icon(ctx, lucide.FolderOpen()).Size(13, 13).TextColor(pal.accent)
						} else if active {
							ui.Icon(ctx, lucide.Folder()).Size(13, 13).TextColor(pal.accent)
						} else {
							ui.Icon(ctx, lucide.Folder()).Size(13, 13).TextColor(pal.inkSecondary)
						}
						fg := pal.inkSecondary
						fw := 400
						if active || dropHighlight {
							fg = pal.accentText
							fw = 600
						}
						ui.Text(ctx, n.DisplayName).FontSize(12).FontWeight(fw).TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if dropHighlight {
							ui.Row(ctx).Height(17).Padding(0, 5).Radius(3).Background(pal.accent).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Text(ctx, "移入").FontSize(10).FontWeight(600).TextColor(pal.white).SingleLine()
							})
						} else if n.Access == wd.AccessDeny {
							ui.Row(ctx).Height(17).Padding(0, 5).Radius(3).Background(pal.crimsonBg).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Text(ctx, "禁止").FontSize(10).FontWeight(500).TextColor(pal.crimson).SingleLine()
							})
						} else if n.DocCount > 0 {
							cntCol := pal.inkMuted
							if active {
								cntCol = pal.accent
							}
							cntLbl := fmt.Sprintf("%d", n.DocCount)
							if n.DirectDocCount > 0 && n.DirectDocCount < n.DocCount {
								cntLbl = fmt.Sprintf("%d/%d", n.DirectDocCount, n.DocCount)
							}
							ui.Text(ctx, cntLbl).Font(mygoui.MonoFont).FontSize(11).TextColor(cntCol).SingleLine().Shrink(0)
						}
					})
					if body.DoubleClicked() {
						c.activeDirRel = n.RelPath
						c.smartView = "all"
						if item.hasChildren {
							c.toggleDirExpanded(n.RelPath)
						} else {
							c.persistUIState()
							c.invalidate()
						}
					} else if body.Clicked() {
						c.activeDirRel = n.RelPath
						c.smartView = "all"
						c.persistUIState()
						c.invalidate()
					}
				})
				c.attachFolderContextMenu(rowWrap, item)
			}).Grow(1).MinHeight(0).MinWidth(0).AlignSelf(ui.Stretch)

			// 4. Excluded Directories recovery strip (only shown when >=1 excluded folder exists)
			if len(c.cachedExcluded) > 0 {
				ui.Column(ctx).
					Padding(6, 10).Gap(5).AlignSelf(ui.Stretch).
					Background(pal.chrome).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).Shrink(0).
					Children(func() {
						exHdr := ui.Row(ctx.Key("toggle-excluded")).Height(22).Padding(0, 4).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Cursor(ui.CursorPointer)
						exHdr.Children(func() {
							if c.excludedExpanded {
								ui.Icon(ctx, lucide.ChevronDown()).Size(12, 12).TextColor(pal.inkMuted)
							} else {
								ui.Icon(ctx, lucide.ChevronRight()).Size(12, 12).TextColor(pal.inkMuted)
							}
							ui.Text(ctx, fmt.Sprintf("已排除目录 (%d)", len(c.cachedExcluded))).FontSize(11).FontWeight(600).TextColor(pal.inkMuted).Grow(1)
						})
						if exHdr.Clicked() {
							c.excludedExpanded = !c.excludedExpanded
							c.invalidate()
						}
						if c.excludedExpanded {
							ui.Scroll(ctx).MaxHeight(120).AlignSelf(ui.Stretch).Children(func() {
								ui.Column(ctx).Gap(3).AlignSelf(ui.Stretch).Children(func() {
									for _, ex := range c.cachedExcluded {
										ex := ex
										ui.Row(ctx.Key("exrow-"+ex.ID)).
											Height(24).Padding(0, 6).Gap(6).Radius(4).
											Background(pal.canvas).Border(1, pal.border).
											AlignItems(ui.Center).AlignSelf(ui.Stretch).
											Children(func() {
												ui.Icon(ctx, lucide.FolderX()).Size(11, 11).TextColor(pal.inkMuted)
												ui.Text(ctx, ex.RelPath).FontSize(11).TextColor(pal.inkSecondary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
												resBtn := ui.Row(ctx.Key("ex-restore-"+ex.ID)).Padding(1, 5).Radius(3).Cursor(ui.CursorPointer).Shrink(0)
												if resBtn.Hovered() {
													resBtn.Background(pal.accentBg)
												}
												resBtn.Children(func() {
													ui.Text(ctx, "恢复").FontSize(11).FontWeight(500).TextColor(pal.accent).SingleLine()
												})
												if resBtn.Clicked() {
													go func(wsID, rel string) {
														if err := c.deps.Service.RestoreExcludedDirectory(wsID, rel); err != nil {
															c.showToast("恢复失败：" + err.Error())
														} else {
															c.showToast("已恢复目录：" + rel)
														}
													}(ex.WorkspaceID, ex.RelPath)
												}
											})
									}
								})
							})
						}
					})
			}

			// 5. Bottom compact Type & Tag Filter Drawer (collapsible so Directory Tree gets maximum height)
			ui.Column(ctx).
				Padding(8, 10).Gap(6).AlignSelf(ui.Stretch).
				Background(pal.chrome).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					hdr := ui.Row(ctx.Key("toggle-filters")).Height(22).Padding(0, 4).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Cursor(ui.CursorPointer)
					hdr.Children(func() {
						if c.filtersExpanded {
							ui.Icon(ctx, lucide.ChevronDown()).Size(12, 12).TextColor(pal.inkMuted)
						} else {
							ui.Icon(ctx, lucide.ChevronRight()).Size(12, 12).TextColor(pal.inkMuted)
						}
						ui.Text(ctx, "类型与标签筛选").FontSize(11).FontWeight(600).TextColor(pal.inkMuted).Grow(1)
						if c.activeKind != "" || c.activeTag != "" {
							ui.Row(ctx).Height(18).Padding(0, 5).Radius(3).Background(pal.accent).AlignItems(ui.Center).Children(func() {
								ui.Text(ctx, "已筛选").FontSize(10).FontWeight(600).TextColor(pal.white).SingleLine()
							})
						}
					})
					if hdr.Clicked() {
						c.filtersExpanded = !c.filtersExpanded
						c.invalidate()
					}

					if c.filtersExpanded || c.activeKind != "" || c.activeTag != "" {
						ui.Row(ctx).Gap(4).Wrap().AlignSelf(ui.Stretch).Children(func() {
							kinds := []struct {
								k     wd.DocKind
								label string
							}{
								{wd.KindWord, "Word"},
								{wd.KindExcel, "Excel"},
								{wd.KindTable, "CSV"},
								{wd.KindPPT, "PPT"},
								{wd.KindPDF, "PDF"},
								{wd.KindHTML, "网页"},
								{wd.KindMarkdown, "MD"},
								{wd.KindDiagram, "图表"},
								{wd.Kind3D, "3D"},
								{wd.KindText, "文本"},
								{wd.KindImage, "图片"},
								{wd.KindMedia, "音视频"},
								{wd.KindArchive, "压缩包"},
							}
							for _, item := range kinds {
								if chipPill(ctx.Key("kind-"+string(item.k)), item.label, c.activeKind == item.k).Clicked() {
									if c.activeKind == item.k {
										c.activeKind = ""
									} else {
										c.activeKind = item.k
									}
									c.invalidate()
								}
							}
						})
						if len(stats.TagCounts) > 0 {
							tags := make([]string, 0, len(stats.TagCounts))
							for t := range stats.TagCounts {
								tags = append(tags, t)
							}
							sort.Strings(tags)
							ui.Row(ctx).Gap(4).Wrap().AlignSelf(ui.Stretch).Children(func() {
								for _, tag := range tags[:min(len(tags), 12)] {
									if chipPill(ctx.Key("tag-"+tag), "#"+tag, c.activeTag == tag).Clicked() {
										if c.activeTag == tag {
											c.activeTag = ""
										} else {
											c.activeTag = tag
										}
										c.invalidate()
									}
								}
							})
						}
					}
				})

			// 6. Pinned Bottom MCP Status & Settings Entry (zero-hunting access)
			mcpFooter := ui.Row(ctx.Key("rail-mcp-footer")).
				Height(38).Padding(0, 12).Gap(8).
				AlignItems(ui.Center).AlignSelf(ui.Stretch).
				Background(pal.chrome).
				BorderWidth(1, 0, 0, 0).BorderColor(pal.border).
				Cursor(ui.CursorPointer).Shrink(0)
			if mcpFooter.Hovered() {
				mcpFooter.Background(pal.hover)
			}
			mcpFooter.Children(func() {
				dotCol := pal.inkMuted
				statusLbl := "MCP 服务已停止"
				if mcpRunning {
					dotCol = pal.statusDot
					statusLbl = "MCP 运行中 · 脱敏保护"
				}
				ui.Box(ctx).Size(7, 7).Radius(4).Background(dotCol).Shrink(0)
				ui.Text(ctx, statusLbl).FontSize(11.5).FontWeight(500).TextColor(pal.inkSecondary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Icon(ctx, lucide.Settings()).Size(13, 13).TextColor(pal.inkMuted).Shrink(0)
			})
			if mcpFooter.Clicked() {
				c.openSettings(settingsTabConnect)
			}
		})
}

func (c *controller) renderMiddleList(ctx *ui.Context, rev uint64, hits []wd.SearchHit, stats wd.ServiceStats) {
	searching := strings.TrimSpace(c.query) != ""

	listCol := ui.Column(ctx.Key("wd-middle-dropzone")).
		Fill().
		Background(pal.listBg).
		BorderWidth(0, 1, 0, 0).
		BorderColor(pal.border)

	dragOver := listCol.FileDragOver()
	if dropped := listCol.DroppedFiles(); len(dropped) > 0 && c.deps.Service != nil && c.activeWorkspaceID != "" {
		imported, err := c.deps.Service.ImportExternalFiles(c.activeWorkspaceID, c.activeDirRel, dropped)
		if err != nil {
			c.showToast(err.Error())
		} else {
			c.openDocInTab(imported[0].ID)
			dest := c.activeDirRel
			if dest == "" {
				dest = "根目录"
			}
			c.showToast(fmt.Sprintf("已拖入归档 %d 份文档至「%s」", len(imported), dest))
		}
	}

	listCol.Children(func() {
		// Sticky list header (either clickable breadcrumbs + create/fold/sort OR search scope chips)
		if searching {
			ui.Row(ctx.Key("list-search-header")).
				MinHeight(40).Padding(7, 10).GapX(5).GapY(5).Wrap().
				AlignItems(ui.Center).AlignSelf(ui.Stretch).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					scopes := []struct {
						id    string
						label string
					}{
						{"all", fmt.Sprintf("全部 (%d)", len(hits))},
						{"content", "正文"},
						{"ocr", "OCR"},
						{"filename", "文件名"},
					}
					for _, sc := range scopes {
						if chipPill(ctx.Key("scope-"+sc.id), sc.label, c.searchScope == sc.id).Clicked() {
							c.searchScope = sc.id
							c.invalidate()
						}
					}
				})
		} else {
			ui.Row(ctx.Key("list-path-header")).
				MinHeight(40).Padding(7, 10).GapX(4).GapY(6).Wrap().
				AlignItems(ui.Center).AlignSelf(ui.Stretch).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					c.renderBreadcrumbs(ctx)

					ui.Row(ctx.Key("list-header-actions")).
						Gap(5).AlignItems(ui.Center).Justify(ui.End).
						Grow(1).Shrink(0).
						Children(func() {
							newBtn := ui.ButtonBase(ctx.Key("list-new-btn")).
								Size(24, 24).Radius(4).Background(pal.canvas).Border(1, pal.border).
								AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if newBtn.Hovered() {
								newBtn.Background(pal.subtle)
							}
							newBtn.Children(func() {
								ui.Icon(ctx, lucide.Plus()).Size(13, 13).TextColor(pal.inkPrimary)
							})
							if newBtn.Clicked() {
								if c.createMode != "" {
									c.clearInlineListBars()
								} else {
									c.beginCreateInDir("file", c.activeDirRel)
								}
								c.invalidate()
							}

							foldLabel := "折叠"
							if chipPill(ctx.Key("fold-toggle"), foldLabel, c.foldVersion).Clicked() {
								c.foldVersion = !c.foldVersion
								c.invalidate()
							}

							sortLabel := "时间"
							if c.sortBy == "name" {
								sortLabel = "名称"
							} else if c.sortBy == "size" {
								sortLabel = "大小"
							}
							sortBtn := ui.Row(ctx.Key("sort-cycle")).Height(24).Padding(0, 6).Radius(4).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if sortBtn.Hovered() {
								sortBtn.Background(pal.subtle)
							}
							sortBtn.Children(func() {
								ui.Text(ctx, sortLabel+" ▾").FontSize(12).TextColor(pal.inkSecondary).SingleLine()
							})
							if sortBtn.Clicked() {
								switch c.sortBy {
								case "modified":
									c.sortBy = "name"
								case "name":
									c.sortBy = "size"
								default:
									c.sortBy = "modified"
								}
								c.invalidate()
							}
						})
				})
		}

		// Scope strip when selected directory has descendant subfolder files:
		// defaults to "当前目录 (N)" whenever direct files exist, with 1-click "含子目录 (Total)".
		effectiveDirectOnly := c.isEffectiveDirDirectOnly()
		if !searching && c.smartView == "all" && c.activeDirRel != "" && c.cachedDirTotal > c.cachedDirDirect {
			ui.Row(ctx.Key("list-dir-scope-bar")).
				Padding(5, 10).Gap(6).AlignItems(ui.Center).Wrap().
				Background(pal.chrome).BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					if c.cachedDirDirect > 0 {
						if chipPill(ctx.Key("dir-scope-direct"), fmt.Sprintf("当前目录 (%d)", c.cachedDirDirect), effectiveDirectOnly).Clicked() {
							c.dirScopeOverride = "direct"
							c.invalidate()
						}
						if chipPill(ctx.Key("dir-scope-all"), fmt.Sprintf("含子目录 (%d)", c.cachedDirTotal), !effectiveDirectOnly).Clicked() {
							c.dirScopeOverride = "all"
							c.invalidate()
						}
					} else {
						ui.Icon(ctx, lucide.FolderOpen()).Size(11, 11).TextColor(pal.inkMuted)
						ui.Text(ctx, fmt.Sprintf("直属 0 份 · 显示子目录全部 %d 份", c.cachedDirTotal)).FontSize(11).TextColor(pal.inkMuted).SingleLine()
					}
				})
		}

		// Drag-and-drop archive banner when user drags external files over the list
		if dragOver {
			dest := c.activeDirRel
			if dest == "" {
				dest = "工作区根目录"
			}
			ui.Row(ctx).
				Padding(9, 14).Gap(8).AlignItems(ui.Center).
				Background(pal.accentBg).BorderWidth(0, 0, 1, 0).BorderColor(pal.accent).Shrink(0).
				Children(func() {
					ui.Icon(ctx, lucide.Upload()).Size(14, 14).TextColor(pal.accent)
					ui.Text(ctx, "松开鼠标即可将文件归档至「"+dest+"」并自动索引").FontSize(12).FontWeight(500).TextColor(pal.accentText).SingleLine().Ellipsis("…")
				})
		}

		// Inline Create / Rename / Move / Recycle-Bin Confirm bars
		c.renderListInlineActionBars(ctx)

			if len(hits) == 0 {
				ui.Column(ctx).Fill().Grow(1).Padding(40, 20).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
					ui.Icon(ctx, lucide.FileSearch()).Size(28, 28).TextColor(pal.inkMuted)
					if stats.Indexing {
						ui.Text(ctx, "正在建立增量索引…").FontSize(13).TextColor(pal.inkSecondary)
					} else {
						ui.Text(ctx, "没有匹配的文档").FontSize(13).TextColor(pal.inkSecondary)
					}
				})
				return
			}

			// True Virtualized Document List: builds ONLY the ~10-15 visible cards!
			c.docListState.Key = func(i int) any {
				if i >= 0 && i < len(hits) {
					return hits[i].Doc.ID
				}
				return i
			}
			ui.List(ctx, &c.docListState, len(hits), func(idx int) {
				if idx < 0 || idx >= len(hits) {
					return
				}
				hit := hits[idx]
				d := hit.Doc
				selected := d.ID == c.selectedDocID
				multiSelected := len(c.selectedDocIDs) > 0 && c.selectedDocIDs[d.ID]
				vCount := c.cachedVerCounts[d.WorkspaceID+"::"+d.VersionGroupKey]
				sCount := c.cachedSnapCounts[d.ID]
				hasVersions := vCount > 1 || sCount > 0
				expanded := c.expandedVersionKey == d.ID

				card := ui.Column(ctx.Key("doc-"+d.ID)).
					Padding(10, 14).
					Gap(4).
					AlignSelf(ui.Stretch).
					Background(pal.canvas).
					BorderWidth(0, 0, 1, 0).
					BorderColor(pal.border).
					Cursor(ui.CursorPointer)
				if !d.CloudOnly {
					card.Drag(c.docDragPayloadFor(d))
				}
				card.ObserveInput(func(ev ui.InputEvent) {
					if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
						c.lastCardClickMods = ev.Mods
					}
				})
				if multiSelected || selected {
					card.Background(pal.selected).BorderWidth(0, 0, 1, 3).BorderColor(pal.accent)
				} else if card.Hovered() {
					card.Background(pal.subtle)
				}

				card.Children(func() {
					// Row 1: Type Badge + Title + Star / Location badge
					ui.Row(ctx).Gap(7).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						if len(c.selectedDocIDs) > 0 {
							chkBg := pal.canvas
							chkBorder := pal.borderStrong
							if multiSelected {
								chkBg = pal.accent
								chkBorder = pal.accent
							}
							ui.Row(ctx).Size(15, 15).Radius(4).Background(chkBg).Border(1, chkBorder).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
								if multiSelected {
									ui.Icon(ctx, lucide.Check()).Size(10, 10).TextColor(pal.white)
								}
							})
						}
						fileDocBadge(ctx, d)
						titleColor := pal.inkPrimary
						if selected || multiSelected {
							titleColor = pal.accentText
						}
						if d.CloudOnly {
							titleColor = pal.inkMuted
						}
						ui.Text(ctx, d.Name).FontSize(13).FontWeight(600).TextColor(titleColor).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if d.Starred {
							ui.Icon(ctx, lucide.Star()).Size(12, 12).TextColor(pal.amber)
						}
						if hit.LocationTag != "" && searching {
							ui.Row(ctx).Height(18).Padding(0, 6).Radius(3).Background(pal.accentBg).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Text(ctx, hit.LocationTag).FontSize(10).FontWeight(500).TextColor(pal.accentText).SingleLine()
							})
						}
					})

					// Row 2: Size · Time · Cloud/OCR · Version Stack toggle (O(1) lookup!)
					ui.Row(ctx).GapX(6).GapY(3).Wrap().AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						meta := fmt.Sprintf("%s · %s", wd.FormatBytes(d.Size), formatShortTime(d.ModTime))
						ui.Text(ctx, meta).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkMuted).SingleLine()
						if !effectiveDirectOnly && c.activeDirRel != "" && d.DirRel != "" && d.DirRel != c.activeDirRel {
							relSub := d.DirRel
							if c.activeDirRel != "" && strings.HasPrefix(relSub, c.activeDirRel+"/") {
								relSub = strings.TrimPrefix(relSub, c.activeDirRel+"/")
							}
							subBtn := ui.Row(ctx.Key("sub-"+d.ID)).
								Height(17).Padding(0, 5).Gap(3).Radius(3).
								Background(pal.subtle).AlignItems(ui.Center).Cursor(ui.CursorPointer)
							if subBtn.Hovered() {
								subBtn.Background(pal.hover)
							}
							subBtn.Children(func() {
								ui.Icon(ctx, lucide.Folder()).Size(10, 10).TextColor(pal.inkMuted)
								ui.Text(ctx, clipText(relSub, 22)).FontSize(10).TextColor(pal.inkSecondary).SingleLine()
							})
							if subBtn.Clicked() {
								c.navigateToFolder(d.DirRel)
							}
						}
						if d.CloudOnly {
							ui.Text(ctx, "☁ 仅云端").FontSize(11).TextColor(pal.accent).SingleLine()
						} else if d.OCRIndexed {
							ui.Row(ctx).Height(17).Padding(0, 5).Radius(3).Background(pal.accentBg).AlignItems(ui.Center).Children(func() {
								ui.Text(ctx, "OCR").FontSize(10).FontWeight(500).TextColor(pal.accentText).SingleLine()
							})
						}
						if hasVersions {
							vLabel := fmt.Sprintf("%d 个版本", vCount)
							if sCount > 0 && vCount <= 1 {
								vLabel = fmt.Sprintf("%d 份快照", sCount)
							}
							vBtn := ui.Row(ctx.Key("ver-"+d.ID)).
								Height(19).Padding(0, 6).Radius(4).
								Background(pal.canvas).Border(1, pal.border).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							if vBtn.Hovered() {
								vBtn.Background(pal.hover)
							}
							vBtn.Children(func() {
								ui.Text(ctx, vLabel+" ▾").FontSize(11).TextColor(pal.inkSecondary).SingleLine()
							})
							if vBtn.Clicked() {
								if expanded {
									c.expandedVersionKey = ""
								} else {
									c.expandedVersionKey = d.ID
								}
								c.invalidate()
							}
						}
					})

					// Row 3: Tags (if any)
					if len(d.Tags) > 0 {
						ui.Row(ctx).Gap(4).Wrap().Children(func() {
							for _, tg := range d.Tags {
								ui.Row(ctx).Height(18).Padding(0, 6).Radius(3).Background(pal.subtle).AlignItems(ui.Center).Children(func() {
									ui.Text(ctx, "#"+tg).FontSize(11).TextColor(pal.inkSecondary).SingleLine()
								})
							}
						})
					}

					// Row 4: Excerpt / Highlighted Search Snippet
					if snip := strings.TrimSpace(hit.Snippet); snip != "" {
						if searching && len(hit.Highlights) > 0 {
							renderHighlightedSnippet(ctx, snip, hit.Highlights)
						} else {
							ui.Text(ctx, clipText(snip, 80)).FontSize(12).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
						}
					}

					// Optional Inline Expanded Version Stack + AI Overwrite Snapshots (only fetched for the 1 expanded item!)
					if expanded && hasVersions {
						versions, snaps := c.ensureVersionStack(rev, d.ID)
						ui.Column(ctx).
							Margin(4, 0, 0, 0).
							Padding(6, 8).
							Gap(4).
							Radius(5).
							Background(pal.canvas).
							Border(1, pal.border).
							AlignSelf(ui.Stretch).
							Children(func() {
								for vIdx, vm := range versions {
									vRow := ui.Row(ctx.Key("vm-"+vm.ID)).
										Height(24).Padding(0, 6).Radius(4).Gap(6).
										AlignItems(ui.Center).AlignSelf(ui.Stretch).Cursor(ui.CursorPointer)
									if vm.ID == c.selectedDocID {
										vRow.Background(pal.subtle)
									} else if vRow.Hovered() {
										vRow.Background(pal.chrome)
									}
									vRow.Children(func() {
										lbl := vm.VersionLabel
										if lbl == "" {
											lbl = vm.Name
										}
										ui.Text(ctx, fmt.Sprintf("%s · %s", lbl, formatShortTime(vm.ModTime))).
											FontSize(11).TextColor(pal.inkPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
										if vIdx == 0 {
											ui.Row(ctx).Height(16).Padding(0, 5).Radius(3).Background(pal.accent).AlignItems(ui.Center).Children(func() {
												ui.Text(ctx, "当前").FontSize(10).FontWeight(600).TextColor(pal.white).SingleLine()
											})
										}
									})
									if vRow.Clicked() {
										c.openDocInTab(vm.ID)
									}
								}
								for _, snap := range snaps[:min(len(snaps), 3)] {
									snap := snap
									ui.Row(ctx.Key("snap-inline-"+snap.ID)).
										Height(24).Padding(0, 6).Radius(4).Gap(6).
										AlignItems(ui.Center).AlignSelf(ui.Stretch).
										Children(func() {
											ui.Text(ctx, fmt.Sprintf("AI 覆盖前快照 · %s", formatShortTime(snap.CreatedAt))).
												FontSize(11).TextColor(pal.inkSecondary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
											rb := ui.Row(ctx.Key("rb-inline-"+snap.ID)).Padding(2, 6).Radius(3).Cursor(ui.CursorPointer)
											if rb.Hovered() {
												rb.Background(pal.accentBg)
											}
											rb.Children(func() {
												ui.Text(ctx, "回滚").FontSize(11).FontWeight(500).TextColor(pal.accentText).SingleLine()
											})
											if rb.Clicked() {
												if _, err := c.deps.Service.RollbackSnapshot(snap.ID); err != nil {
													c.showToast("回滚失败：" + err.Error())
												} else {
													c.showToast("已恢复覆盖前快照 #" + snap.ID)
												}
											}
										})
								}
							})
					}
				})

				if card.Clicked() {
					c.handleDocCardClick(d, c.lastCardClickMods)
				}
				c.attachDocContextMenu(card, d)
			}).Grow(1).MinHeight(0).MinWidth(0).AlignSelf(ui.Stretch)

			// Sleek Batch Action Bar when >= 2 documents are multi-selected (Ctrl+Click / Shift+Click)
			if len(c.selectedDocIDs) > 1 {
				selIDs := c.selectedDocIDList()
				ui.Row(ctx.Key("batch-action-bar")).
					Padding(8, 12).Gap(6).Wrap().
					AlignItems(ui.Center).AlignSelf(ui.Stretch).
					Background(pal.selected).
					BorderWidth(1, 0, 0, 0).BorderColor(pal.accentBorder).
					Shrink(0).
					Children(func() {
						ui.Text(ctx, fmt.Sprintf("已选 %d 项", len(selIDs))).FontSize(12).FontWeight(600).TextColor(pal.accentText).SingleLine()
						ui.Text(ctx, "可拖拽至左侧目录或点击移动").FontSize(11).TextColor(pal.inkMuted).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
						if obsidianButton(ctx.Key("batch-move"), "移动到…", true).Height(25).Clicked() {
							c.beginMoveDocs(selIDs)
						}
						if obsidianButton(ctx.Key("batch-star"), "星标", false).Height(25).Clicked() {
							for _, id := range selIDs {
								_, _ = c.deps.Service.ToggleStar(id)
							}
							c.clearMultiSelect()
							c.showToast(fmt.Sprintf("已切换 %d 份文档的星标状态", len(selIDs)))
						}
						if obsidianButton(ctx.Key("batch-clear"), "取消", false).Height(25).Clicked() {
							c.clearMultiSelect()
							c.invalidate()
						}
					})
			}
		})
}

func (c *controller) hasInlineTextPrompt() bool {
	return c.createMode != "" || c.renameDocID != "" || c.moveDocID != "" || c.moveModalOpen || c.shareModalOpen || c.addDictOpen || c.modelScanModalOpen || c.sniffModalOpen || c.tagInputOpen || c.noteEditOpen || c.treeFilterOpen
}

func (c *controller) stepDocSelection(delta int) {
	if len(c.cachedHits) == 0 {
		return
	}
	curIdx := -1
	for i := range c.cachedHits {
		if c.cachedHits[i].Doc.ID == c.selectedDocID {
			curIdx = i
			break
		}
	}
	nextIdx := curIdx + delta
	if nextIdx < 0 {
		nextIdx = 0
	}
	if nextIdx >= len(c.cachedHits) {
		nextIdx = len(c.cachedHits) - 1
	}
	nextID := c.cachedHits[nextIdx].Doc.ID
	if nextID != c.selectedDocID {
		c.docListState.ScrollIntoView(nextIdx)
		c.openDocInTab(nextID)
	}
}

func renderHighlightedSnippet(ctx *ui.Context, snippet string, terms []string) {
	lower := strings.ToLower(snippet)
	term := ""
	idx := -1
	for _, t := range terms {
		if i := strings.Index(lower, strings.ToLower(t)); i >= 0 && (idx < 0 || i < idx) {
			idx = i
			term = t
		}
	}
	if idx < 0 || term == "" {
		ui.Text(ctx, clipText(snippet, 88)).FontSize(12).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
		return
	}
	before := snippet[:idx]
	match := snippet[idx : idx+len(term)]
	after := snippet[idx+len(term):]
	ui.Row(ctx).Gap(0).Wrap().AlignItems(ui.Center).Children(func() {
		if before != "" {
			ui.Text(ctx, clipText(before, 32)).FontSize(12).TextColor(pal.inkSecondary)
		}
		ui.Row(ctx).Padding(0, 3).Radius(2).Background(pal.searchHitBg).Children(func() {
			ui.Text(ctx, match).FontSize(12).FontWeight(600).TextColor(pal.inkPrimary).SingleLine()
		})
		if after != "" {
			ui.Text(ctx, clipText(after, 44)).FontSize(12).TextColor(pal.inkSecondary)
		}
	})
}

func formatShortTime(unix int64) string {
	if unix <= 0 {
		return "-"
	}
	t := time.Unix(unix, 0)
	now := time.Now()
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return "今天 " + t.Format("15:04")
	}
	if t.Year() == now.Year() {
		return t.Format("01/02 15:04")
	}
	return t.Format("2006/01/02")
}

func clipText(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}
