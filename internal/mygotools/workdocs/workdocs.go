package workdocsui

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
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
	ManageScreenshotHotkey  bool // True in standalone SafeDesk; false in full Fancun (managed by main Settings -> Hotkeys)
	QueryHotkeyStatuses     func() []wd.HotkeyBindStatus
	ToggleQuickDrop         func(show bool)
	OnSafeDeskConfigUpdated func(cfg wd.SafeDeskConfig)
}

type pageMode int

const (
	pageWorkspace pageMode = iota
	pageSettings
)

type docSelectionState struct {
	doc wd.Document
	ok  bool
}

type dirCountsState struct {
	direct int
	total  int
}

type docCountsState struct {
	ver  map[string]int
	snap map[string]int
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
	uiCtx *ui.Context
	unsub func()

	offResize      func()
	svcSyncPending atomic.Bool

	// Embedded native preview hosts (zero idle cost when inactive)
	officeHost *officePreviewHost
	officeConv *officePDFConverter
	webHost    *webPreviewHost

	// Retained reactive service revision signals (separate audit rev prevents UI thrash on read-only audits)
	svcRev   *ui.Signal[uint64]
	auditRev *ui.Signal[uint64]

	// Core navigation & split sizes
	page            *ui.Signal[pageMode]
	settingsTab     *ui.Signal[string]
	railWidth       *ui.Signal[float32]
	listWidth       *ui.Signal[float32]
	auditSplitWidth *ui.Signal[float32]
	savedRailWidth  float32
	savedListWidth  float32
	panePersistTmr  *time.Timer

	// Workspace & filter signals
	activeWorkspaceID *ui.Signal[string]
	unmountConfirmID  *ui.Signal[string]
	smartView         *ui.Signal[string] // "all", "recent", "starred", "versions"
	activeDirRel      *ui.Signal[string]
	dirScopeOverride  *ui.Signal[string] // "", "direct", "all"
	dirScopeForDir    string
	activeKind        *ui.Signal[wd.DocKind]
	activeTag         *ui.Signal[string]
	query             *ui.Signal[string]
	searchScope       *ui.Signal[string] // "all", "content", "ocr", "filename"
	sortBy            *ui.Signal[string] // "modified", "name", "size"
	foldVersion       *ui.Signal[bool]
	filtersExpanded   *ui.Signal[bool]
	excludedExpanded  *ui.Signal[bool]
	hydratingDocID    *ui.Signal[string]

	// Window & top menu / popover signals
	windowMaximized     *ui.Signal[bool]
	wsMenuOpen          *ui.Signal[bool]
	menuWSOpen          *ui.Signal[bool]
	menuDocOpen         *ui.Signal[bool]
	overflowOpen        *ui.Signal[bool]
	entitiesPopoverOpen *ui.Signal[bool]
	mcpRunningSig       *ui.Signal[bool]

	// Element focus refs
	searchFieldEl ui.Element
	treeFilterEl  ui.Element

	// Inline document/folder bars
	createMode      *ui.Signal[string] // "", "file", "folder"
	createTargetDir *ui.Signal[string]
	createNameDraft *ui.Signal[string]
	renameDocID     *ui.Signal[string]
	renameDraft     *ui.Signal[string]
	deleteDocID     *ui.Signal[string]
	batchOCRRunning *ui.Signal[bool]

	// Command Palette (Ctrl+K / Cmd+K)
	cmdPalette *command.State

	// Native mygo 1.0 toast queue
	toasts mygoui.ToastQueue

	// Folder tree & multi-select state
	treeFilterOpen   *ui.Signal[bool]
	treeFilterQuery  *ui.Signal[string]
	expandedDirs     *ui.Set[string]
	expandedDirsByWS map[string]map[string]bool
	activeDirByWS    map[string]string
	activeDocByWS    map[string]string

	selectedDocID     *ui.Signal[string]
	selectedDocIDs    *ui.Set[string]
	selectionAnchorID string
	lastCardClickMods ui.Modifiers
	lastHits          []wd.SearchHit

	dragHoverDir   string
	dragHoverTimer *time.Timer

	// Browser-style document tabs
	openTabs        *ui.Signal[[]string]
	pinnedTabs      *ui.Set[string]
	tabsByWorkspace map[string][]string
	tabMenuOpen     *ui.Signal[bool]
	closedAllTabs   *ui.Signal[bool]

	// Preview pane state
	expandedVersionKey     *ui.Signal[string]
	redactedViewDocs       *ui.Set[string]
	redactedPlainTextDocs  *ui.Set[string]
	redOfficeMu            sync.Mutex
	redOfficeMap           map[string]*redactedOfficePrepEntry
	redOfficeRev           *ui.Signal[uint64]
	hoverRevealOrig        *ui.Signal[bool]
	inspectedToken         *ui.Signal[string]
	showOutline            *ui.Signal[bool]
	lastQuickDictTrigger   time.Time
	activeNativeSelection  string
	tagInputOpen           *ui.Signal[bool]
	tagDraft               *ui.Signal[string]
	noteEditOpen           *ui.Signal[bool]
	noteDraft              *ui.Signal[string]
	imageCachePath         string
	imageCacheBmp          *ui.Bitmap
	ocrBusyDocID           *ui.Signal[string]
	forceTextPreviewDocID  *ui.Signal[string]
	htmlShowSourceDocID    *ui.Signal[string]
	htmlSourceCachePath    string
	htmlSourceCacheText    string
	officeViewMode         map[string]string // docID -> "", "sheet", "embed", "redpdf"
	officeViewModeRev      *ui.Signal[uint64]
	richViewMode           map[string]string // docID -> "", "native", "jsontree"
	richViewModeRev        *ui.Signal[uint64]
	mediaFallbackWebDocIDs *ui.Set[string]

	// Move Tree Modal state
	moveModalOpen          *ui.Signal[bool]
	moveModalDocIDs        *ui.Signal[[]string]
	moveModalFolderRel     *ui.Signal[string]
	moveModalTargetDir     *ui.Signal[string]
	moveModalTargetSet     *ui.Signal[bool]
	moveModalSearch        *ui.Signal[string]
	moveModalExpanded      *ui.Set[string]
	moveModalNewFolderOpen *ui.Signal[bool]
	moveModalNewFolderName *ui.Signal[string]
	recentMoveDirsByWS     map[string][]string
	lastMoveUndo           *moveUndoRecord

	// Share-Target Archive Modal state
	shareStatusQueried atomic.Bool
	shareTargetStatus  *ui.Signal[wd.ShareTargetStatus]
	shareModalOpen     *ui.Signal[bool]
	shareModalItemID   *ui.Signal[string]
	shareSelectedFiles *ui.Set[string]
	shareSaveTextNote  *ui.Signal[bool]
	shareNoteFilename  *ui.Signal[string]
	shareTargetWS      *ui.Signal[string]
	shareTargetDir     *ui.Signal[string]
	shareSearch        *ui.Signal[string]
	shareModalExpanded *ui.Set[string]
	shareNewFolderOpen *ui.Signal[bool]
	shareNewFolderName *ui.Signal[string]

	// Privacy / Dictionary / Sandbox / Modals
	dictSearch           *ui.Signal[string]
	dictCatFilter        *ui.Signal[wd.RedactionCategory]
	dictSort             *ui.Signal[ui.SortOrder]
	dictSelectedIDs      *ui.Set[string]
	sandboxInput         *ui.Signal[string]
	addDictOpen          *ui.Signal[bool]
	editingDictID        *ui.Signal[string]
	addDictPlain         *ui.Signal[string]
	addDictAlias         *ui.Signal[string]
	addDictCat           *ui.Signal[wd.RedactionCategory]
	addDictGroupBase     *ui.Signal[string]
	addDictGroupAllLines *ui.Signal[bool]
	addDictRehyd         *ui.Signal[bool]

	sniffModalOpen  *ui.Signal[bool]
	sniffCandidates *ui.Signal[[]wd.SniffedCandidate]
	sniffSelected   *ui.Set[int]

	modelScanModalOpen *ui.Signal[bool]
	modelScanDocID     string
	modelScanRawText   string
	modelScanTitle     *ui.Signal[string]
	modelScanLoading   *ui.Signal[bool]
	modelScanErr       *ui.Signal[string]
	modelScanAutoRun   *ui.Signal[bool]
	modelScanGen       uint64
	modelScanFindings  *ui.Signal[[]wd.LocalModelFinding]
	modelScanSelected  *ui.Set[int]
	modelScanCats      *ui.Signal[map[int]wd.RedactionCategory]

	// SafeDesk & Compliance drafts
	sdDraftsLoaded bool
	sdPasteHK      *ui.Signal[ui.KeyShortcut]
	sdRestoreHK    *ui.Signal[ui.KeyShortcut]
	sdShotHK       *ui.Signal[ui.KeyShortcut]
	sdOCRProvider  *ui.Signal[string]
	sdOCRURL       *ui.Signal[string]
	sdOCRModel     *ui.Signal[string]
	sdOCRKey       *ui.Signal[string]
	sdOCRKeyHidden *ui.Signal[bool]
	sdMirrorRoot   *ui.Signal[string]
	ctxMenuStatus  *ui.Signal[wd.SafeContextMenuStatus]
	ctxMenuFetched atomic.Bool
	complianceSort *ui.Signal[ui.SortOrder]

	// MCP / Stats / Audit state
	mcpStatsRange         *ui.Signal[string]
	mcpConfigTab          *ui.Signal[string]
	mcpAgentRegion        *ui.Signal[string]
	mcpAgentsLoaded       atomic.Bool
	mcpAgents             *ui.Signal[[]wd.AgentIntegrationStatus]
	mcpAstrorderInstalled *ui.Signal[bool]
	auditFilter           *ui.Signal[string]
	auditSearch           *ui.Signal[string]
	auditSort             *ui.Signal[ui.SortOrder]
	selectedAuditID       *ui.Signal[string]
	showTokenPlain        *ui.Signal[bool]
	mcpPingStatus         *ui.Signal[string]
	mcpPingOK             *ui.Signal[bool]
	mcpPortDraft          *ui.Signal[string]
	mcpSnapDraft          *ui.Signal[string]
	addPolicyOpen         *ui.Signal[bool]
	addPolicyRel          *ui.Signal[string]
	addPolicyAccess       *ui.Signal[wd.DirAccess]
}

func newController(deps Deps) *controller {
	var initRev, initAuditRev uint64
	var initMCPRunning bool
	if deps.Service != nil {
		initRev = deps.Service.Revision()
		initAuditRev = deps.Service.AuditRevision()
		initMCPRunning = deps.Service.IsMCPRunning()
	}

	c := &controller{
		deps:                   deps,
		officeHost:             newOfficePreviewHost(),
		officeConv:             newOfficePDFConverter(),
		webHost:                newWebPreviewHost(),
		svcRev:                 ui.NewSignal(initRev),
		auditRev:               ui.NewSignal(initAuditRev),
		page:                   ui.NewSignal(pageWorkspace),
		settingsTab:            ui.NewSignal(settingsTabConnect),
		railWidth:              ui.NewSignal[float32](244),
		listWidth:              ui.NewSignal[float32](372),
		auditSplitWidth:        ui.NewSignal[float32](560),
		savedRailWidth:         244,
		savedListWidth:         372,
		activeWorkspaceID:      ui.NewSignal(""),
		unmountConfirmID:       ui.NewSignal(""),
		smartView:              ui.NewSignal("all"),
		activeDirRel:           ui.NewSignal(""),
		dirScopeOverride:       ui.NewSignal(""),
		activeKind:             ui.NewSignal(wd.DocKind("")),
		activeTag:              ui.NewSignal(""),
		query:                  ui.NewSignal(""),
		searchScope:            ui.NewSignal("all"),
		sortBy:                 ui.NewSignal("modified"),
		foldVersion:            ui.NewSignal(true),
		filtersExpanded:        ui.NewSignal(false),
		excludedExpanded:       ui.NewSignal(false),
		hydratingDocID:         ui.NewSignal(""),
		windowMaximized:        ui.NewSignal(false),
		wsMenuOpen:             ui.NewSignal(false),
		menuWSOpen:             ui.NewSignal(false),
		menuDocOpen:            ui.NewSignal(false),
		overflowOpen:           ui.NewSignal(false),
		entitiesPopoverOpen:    ui.NewSignal(false),
		mcpRunningSig:          ui.NewSignal(initMCPRunning),
		createMode:             ui.NewSignal(""),
		createTargetDir:        ui.NewSignal(""),
		createNameDraft:        ui.NewSignal(""),
		renameDocID:            ui.NewSignal(""),
		renameDraft:            ui.NewSignal(""),
		deleteDocID:            ui.NewSignal(""),
		batchOCRRunning:        ui.NewSignal(false),
		cmdPalette:             command.NewState(),
		treeFilterOpen:         ui.NewSignal(false),
		treeFilterQuery:        ui.NewSignal(""),
		expandedDirs:           ui.NewSet[string](),
		expandedDirsByWS:       make(map[string]map[string]bool),
		activeDirByWS:          make(map[string]string),
		activeDocByWS:          make(map[string]string),
		selectedDocID:          ui.NewSignal(""),
		selectedDocIDs:         ui.NewSet[string](),
		openTabs:               ui.NewSignalFunc([]string(nil), nil),
		pinnedTabs:             ui.NewSet[string](),
		tabsByWorkspace:        make(map[string][]string),
		tabMenuOpen:            ui.NewSignal(false),
		closedAllTabs:          ui.NewSignal(false),
		expandedVersionKey:     ui.NewSignal(""),
		redactedViewDocs:       ui.NewSet[string](),
		redactedPlainTextDocs:  ui.NewSet[string](),
		redOfficeMap:           make(map[string]*redactedOfficePrepEntry),
		redOfficeRev:           ui.NewSignal[uint64](0),
		hoverRevealOrig:        ui.NewSignal(true),
		inspectedToken:         ui.NewSignal(""),
		showOutline:            ui.NewSignal(true),
		tagInputOpen:           ui.NewSignal(false),
		tagDraft:               ui.NewSignal(""),
		noteEditOpen:           ui.NewSignal(false),
		noteDraft:              ui.NewSignal(""),
		ocrBusyDocID:           ui.NewSignal(""),
		forceTextPreviewDocID:  ui.NewSignal(""),
		htmlShowSourceDocID:    ui.NewSignal(""),
		officeViewMode:         make(map[string]string),
		officeViewModeRev:      ui.NewSignal[uint64](0),
		richViewMode:           make(map[string]string),
		richViewModeRev:        ui.NewSignal[uint64](0),
		mediaFallbackWebDocIDs: ui.NewSet[string](),
		moveModalOpen:          ui.NewSignal(false),
		moveModalDocIDs:        ui.NewSignalFunc([]string(nil), nil),
		moveModalFolderRel:     ui.NewSignal(""),
		moveModalTargetDir:     ui.NewSignal(""),
		moveModalTargetSet:     ui.NewSignal(false),
		moveModalSearch:        ui.NewSignal(""),
		moveModalExpanded:      ui.NewSet[string](),
		moveModalNewFolderOpen: ui.NewSignal(false),
		moveModalNewFolderName: ui.NewSignal(""),
		recentMoveDirsByWS:     make(map[string][]string),
		shareTargetStatus:      ui.NewSignal(wd.ShareTargetStatus{}),
		shareModalOpen:         ui.NewSignal(false),
		shareModalItemID:       ui.NewSignal(""),
		shareSelectedFiles:     ui.NewSet[string](),
		shareSaveTextNote:      ui.NewSignal(false),
		shareNoteFilename:      ui.NewSignal(""),
		shareTargetWS:          ui.NewSignal(""),
		shareTargetDir:         ui.NewSignal(""),
		shareSearch:            ui.NewSignal(""),
		shareModalExpanded:     ui.NewSet[string](),
		shareNewFolderOpen:     ui.NewSignal(false),
		shareNewFolderName:     ui.NewSignal(""),
		dictSearch:             ui.NewSignal(""),
		dictCatFilter:          ui.NewSignal(wd.RedactionCategory("")),
		dictSort:               ui.NewSignal(ui.SortOrder{}),
		dictSelectedIDs:        ui.NewSet[string](),
		sandboxInput:           ui.NewSignal("负责人张明已将 api.prod.internal (10.20.30.40) 接入星云金融科技部"),
		addDictOpen:            ui.NewSignal(false),
		editingDictID:          ui.NewSignal(""),
		addDictPlain:           ui.NewSignal(""),
		addDictAlias:           ui.NewSignal(""),
		addDictCat:             ui.NewSignal(wd.CatOrg),
		addDictGroupBase:       ui.NewSignal(""),
		addDictGroupAllLines:   ui.NewSignal(false),
		addDictRehyd:           ui.NewSignal(true),
		sniffModalOpen:         ui.NewSignal(false),
		sniffCandidates:        ui.NewSignalFunc([]wd.SniffedCandidate(nil), nil),
		sniffSelected:          ui.NewSet[int](),
		modelScanModalOpen:     ui.NewSignal(false),
		modelScanTitle:         ui.NewSignal(""),
		modelScanLoading:       ui.NewSignal(false),
		modelScanErr:           ui.NewSignal(""),
		modelScanAutoRun:       ui.NewSignal(false),
		modelScanFindings:      ui.NewSignalFunc([]wd.LocalModelFinding(nil), nil),
		modelScanSelected:      ui.NewSet[int](),
		modelScanCats:          ui.NewSignalFunc(map[int]wd.RedactionCategory{}, nil),
		sdPasteHK:              ui.NewSignal(parseShortcutOrDefault("Ctrl+Shift+V")),
		sdRestoreHK:            ui.NewSignal(parseShortcutOrDefault("Ctrl+Shift+R")),
		sdShotHK:               ui.NewSignal(parseShortcutOrDefault("Ctrl+Shift+A")),
		sdOCRProvider:          ui.NewSignal(""),
		sdOCRURL:               ui.NewSignal(""),
		sdOCRModel:             ui.NewSignal(""),
		sdOCRKey:               ui.NewSignal(""),
		sdOCRKeyHidden:         ui.NewSignal(true),
		sdMirrorRoot:           ui.NewSignal(""),
		ctxMenuStatus:          ui.NewSignal(wd.SafeContextMenuStatus{}),
		complianceSort:         ui.NewSignal(ui.SortOrder{Column: "time", Descending: true}),
		mcpStatsRange:          ui.NewSignal("7d"),
		mcpConfigTab:           ui.NewSignal(""),
		mcpAgentRegion:         ui.NewSignal("all"),
		mcpAgents:              ui.NewSignalFunc([]wd.AgentIntegrationStatus(nil), nil),
		mcpAstrorderInstalled:  ui.NewSignal(false),
		auditFilter:            ui.NewSignal("all"),
		auditSearch:            ui.NewSignal(""),
		auditSort:              ui.NewSignal(ui.SortOrder{Column: "time", Descending: true}),
		selectedAuditID:        ui.NewSignal(""),
		showTokenPlain:         ui.NewSignal(false),
		mcpPingStatus:          ui.NewSignal(""),
		mcpPingOK:              ui.NewSignal(false),
		mcpPortDraft:           ui.NewSignal(""),
		mcpSnapDraft:           ui.NewSignal(""),
		addPolicyOpen:          ui.NewSignal(false),
		addPolicyRel:           ui.NewSignal(""),
		addPolicyAccess:        ui.NewSignal(wd.AccessDeny),
	}

	c.webHost.SetService(deps.Service)
	c.webHost.SetPost(c.post)
	c.webHost.SetOnAddSensitive(func(text string, cat wd.RedactionCategory, openEdit bool) {
		c.post(func() {
			c.quickAddSensitiveWord(text, cat, openEdit)
		})
	})
	c.webHost.SetOnSaveFile(c.saveEditedFileByPath)
	c.officeHost.SetPost(c.post)

	if deps.Service != nil {
		c.restorePersistedUIState()
		c.unsub = deps.Service.Subscribe(c.onServiceChanged)
	}
	return c
}

func parseShortcutOrDefault(raw string) ui.KeyShortcut {
	if ks, err := ui.ParseKeyShortcut(strings.TrimSpace(raw)); err == nil {
		return ks
	}
	return ui.KeyShortcut{}
}

func (c *controller) getUIContext() *ui.Context {
	c.mu.Lock()
	ctx := c.uiCtx
	c.mu.Unlock()
	return ctx
}

// post executes fn safely on the UI thread via ui.Context.Post (or directly in headless tests before mount).
func (c *controller) post(fn func()) {
	if fn == nil {
		return
	}
	if ctx := c.getUIContext(); ctx != nil {
		ctx.Post(fn)
		return
	}
	fn()
}

// onServiceChanged coalesces background service notifications onto a single main-thread signal update.
func (c *controller) onServiceChanged() {
	if !c.svcSyncPending.CompareAndSwap(false, true) {
		return
	}
	c.post(func() {
		c.svcSyncPending.Store(false)
		if c.deps.Service == nil {
			return
		}
		if r := c.deps.Service.Revision(); r != c.svcRev.Peek() {
			c.svcRev.Set(r)
		}
		if ar := c.deps.Service.AuditRevision(); ar != c.auditRev.Peek() {
			c.auditRev.Set(ar)
		}
		running := c.deps.Service.IsMCPRunning()
		if running != c.mcpRunningSig.Peek() {
			c.mcpRunningSig.Set(running)
		}
	})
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
	c.pinnedTabs.Replace(st.PinnedTabs...)

	if st.RailWidth >= 180 && st.RailWidth <= 420 {
		c.railWidth.Set(st.RailWidth)
		c.savedRailWidth = st.RailWidth
	}
	if st.ListWidth >= 260 && st.ListWidth <= 580 {
		c.listWidth.Set(st.ListWidth)
		c.savedListWidth = st.ListWidth
	}

	validWS := false
	if st.ActiveWorkspaceID != "" {
		for _, ws := range wsList {
			if ws.ID == st.ActiveWorkspaceID {
				c.activeWorkspaceID.Set(ws.ID)
				validWS = true
				break
			}
		}
	}
	if !validWS && len(wsList) > 0 {
		c.activeWorkspaceID.Set(wsList[0].ID)
	}
	if wsID := c.activeWorkspaceID.Peek(); wsID != "" {
		c.loadWorkspaceUIState(wsID)
	}
}

func (c *controller) loadWorkspaceUIState(wsID string) {
	var expKeys []string
	for rel, on := range c.expandedDirsByWS[wsID] {
		if on && rel != "" {
			expKeys = append(expKeys, rel)
		}
	}
	c.expandedDirs.Replace(expKeys...)
	c.activeDirRel.Set(c.activeDirByWS[wsID])
	tabs := append([]string(nil), c.tabsByWorkspace[wsID]...)
	c.openTabs.Set(tabs)
	c.closedAllTabs.Set(false)
	if docID := c.activeDocByWS[wsID]; docID != "" {
		c.selectedDocID.Set(docID)
	} else if len(tabs) > 0 {
		c.selectedDocID.Set(tabs[0])
	} else {
		c.selectedDocID.Set("")
	}
}

func (c *controller) snapshotUIState() wd.UIState {
	wsID := c.activeWorkspaceID.Peek()
	if wsID != "" {
		expKeys := c.expandedDirs.PeekKeys()
		expCopy := make(map[string]bool, len(expKeys))
		for _, rel := range expKeys {
			if rel != "" {
				expCopy[rel] = true
			}
		}
		if c.expandedDirsByWS == nil {
			c.expandedDirsByWS = make(map[string]map[string]bool)
		}
		c.expandedDirsByWS[wsID] = expCopy
		if c.activeDirByWS == nil {
			c.activeDirByWS = make(map[string]string)
		}
		c.activeDirByWS[wsID] = c.activeDirRel.Peek()
		if c.tabsByWorkspace == nil {
			c.tabsByWorkspace = make(map[string][]string)
		}
		c.tabsByWorkspace[wsID] = append([]string(nil), c.openTabs.Peek()...)
		if c.activeDocByWS == nil {
			c.activeDocByWS = make(map[string]string)
		}
		c.activeDocByWS[wsID] = c.selectedDocID.Peek()
	}

	rw := c.railWidth.Peek()
	lw := c.listWidth.Peek()
	st := wd.UIState{
		ActiveWorkspaceID: wsID,
		ActiveDirByWS:     make(map[string]string, len(c.activeDirByWS)),
		ExpandedDirsByWS:  make(map[string][]string, len(c.expandedDirsByWS)),
		OpenTabsByWS:      make(map[string][]string, len(c.tabsByWorkspace)),
		ActiveDocByWS:     make(map[string]string, len(c.activeDocByWS)),
		RailWidth:         rw,
		ListWidth:         lw,
	}
	for id, dir := range c.activeDirByWS {
		if dir != "" {
			st.ActiveDirByWS[id] = dir
		}
	}
	for id, m := range c.expandedDirsByWS {
		var list []string
		for rel, on := range m {
			if on && rel != "" {
				list = append(list, rel)
			}
		}
		if len(list) > 0 {
			sort.Strings(list)
			st.ExpandedDirsByWS[id] = list
		}
	}
	for id, tabs := range c.tabsByWorkspace {
		if len(tabs) > 0 {
			st.OpenTabsByWS[id] = append([]string(nil), tabs...)
		}
	}
	for id, docID := range c.activeDocByWS {
		if docID != "" {
			st.ActiveDocByWS[id] = docID
		}
	}
	pinned := c.pinnedTabs.PeekKeys()
	for _, id := range pinned {
		if id != "" {
			st.PinnedTabs = append(st.PinnedTabs, id)
		}
	}
	sort.Strings(st.PinnedTabs)
	c.savedRailWidth = rw
	c.savedListWidth = lw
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
	rw := c.railWidth.Peek()
	lw := c.listWidth.Peek()
	if rw == c.savedRailWidth && lw == c.savedListWidth {
		return
	}
	snap := c.snapshotUIState()
	svc := c.deps.Service
	c.mu.Lock()
	if c.panePersistTmr != nil {
		c.panePersistTmr.Stop()
	}
	c.panePersistTmr = time.AfterFunc(400*time.Millisecond, func() {
		c.mu.Lock()
		c.panePersistTmr = nil
		c.mu.Unlock()
		_ = svc.SaveUIState(snap)
	})
	c.mu.Unlock()
}

var (
	pendingSettingsTabMu sync.Mutex
	pendingSettingsTab   string
)

// RequestOpenSettingsTab schedules the Work Docs window to open directly on a
// specific settings tab (e.g. "dict", "safedesk", "connect") when opened or focused.
func RequestOpenSettingsTab(tab string) {
	pendingSettingsTabMu.Lock()
	pendingSettingsTab = strings.TrimSpace(tab)
	pendingSettingsTabMu.Unlock()
}

func consumePendingSettingsTab() string {
	pendingSettingsTabMu.Lock()
	tab := pendingSettingsTab
	pendingSettingsTab = ""
	pendingSettingsTabMu.Unlock()
	return tab
}

func NewView(deps Deps) (mygo.Content, func(*mygo.Window), func(), func()) {
	c := newController(deps)
	bind := func(win *mygo.Window) {
		c.mu.Lock()
		if c.offResize != nil {
			c.offResize()
			c.offResize = nil
		}
		c.win = win
		if win != nil {
			c.offResize = win.OnResize(func() {
				c.post(func() {
					c.windowMaximized.Set(c.isMaximized())
				})
			})
		}
		c.mu.Unlock()
		c.post(func() {
			c.windowMaximized.Set(c.isMaximized())
		})
		c.officeHost.SetWindow(win)
		c.webHost.SetWindow(win)
		c.installWindowAccelerators(win)
	}
	refresh := func() {
		c.webHost.SetOnAddSensitive(func(text string, cat wd.RedactionCategory, openEdit bool) {
			c.post(func() {
				c.quickAddSensitiveWord(text, cat, openEdit)
			})
		})
		if tab := consumePendingSettingsTab(); tab != "" {
			c.post(func() {
				c.openSettings(tab)
			})
		}
		if deps.Service != nil {
			deps.Service.IndexAllAsync()
		}
		c.onServiceChanged()
	}
	cleanup := func() {
		c.mu.Lock()
		if c.panePersistTmr != nil {
			c.panePersistTmr.Stop()
			c.panePersistTmr = nil
		}
		if c.dragHoverTimer != nil {
			c.dragHoverTimer.Stop()
			c.dragHoverTimer = nil
		}
		if c.offResize != nil {
			c.offResize()
			c.offResize = nil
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
						c.post(c.triggerQuickDictFromShortcut)
					},
				},
				{
					Label:       "命令面板 / 快速切换",
					Accelerator: "CmdOrCtrl+K",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						c.post(func() {
							c.cmdPalette.Open.Set(true)
						})
					},
				},
				{
					Label:       "聚焦全局搜索",
					Accelerator: "CmdOrCtrl+F",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						c.post(c.focusGlobalSearch)
					},
				},
				{
					Label:       "复制当前文档脱敏全文",
					Accelerator: "CmdOrCtrl+Shift+C",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						c.post(c.copySelectedRedacted)
					},
				},
				{
					Label:       "关闭当前文档标签",
					Accelerator: "CmdOrCtrl+W",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						c.post(func() {
							if c.page.Peek() == pageWorkspace && len(c.openTabs.Peek()) > 0 {
								c.closeActiveTab()
							}
						})
					},
				},
			},
		},
	}))
}

func (c *controller) focusGlobalSearch() {
	c.page.Set(pageWorkspace)
	if c.searchFieldEl.Valid() {
		c.searchFieldEl.Focus()
	}
}

func (c *controller) copySelectedRedacted() {
	docID := c.selectedDocID.Peek()
	if c.deps.Service != nil && docID != "" {
		if doc, ok := c.deps.Service.GetDocument(docID); ok {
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
	c.expandedDirs.Toggle(relPath)
	c.persistUIState()
}

func (c *controller) collapseAllDirs() {
	if c.expandedDirs.Clear() {
		c.persistUIState()
	}
}

func (c *controller) isEffectiveDirDirectOnly(activeDir, query, smartView, scopeOverride string, direct, total int) bool {
	if activeDir == "" || strings.TrimSpace(query) != "" || smartView != "all" {
		return false
	}
	switch scopeOverride {
	case "direct":
		return true
	case "all":
		return false
	default:
		return direct > 0 && total > direct
	}
}

func (c *controller) navigateToFolder(dirRel string) {
	dirRel = strings.Trim(strings.ReplaceAll(strings.TrimSpace(dirRel), "\\", "/"), "/")
	c.activeDirRel.Set(dirRel)
	c.smartView.Set("all")
	c.dirScopeOverride.Set("")
	c.dirScopeForDir = dirRel
	if dirRel != "" {
		parts := strings.Split(dirRel, "/")
		for i := 1; i < len(parts); i++ {
			c.expandedDirs.Add(strings.Join(parts[:i], "/"))
		}
	}
	c.persistUIState()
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
		c.post(func() {
			c.redOfficeRev.Set(c.redOfficeRev.Peek() + 1)
		})
	}()
	return "", true, ""
}

func (c *controller) retryRedactedOfficeCopy(key string) {
	c.redOfficeMu.Lock()
	delete(c.redOfficeMap, key)
	c.redOfficeMu.Unlock()
	c.redOfficeRev.Set(c.redOfficeRev.Peek() + 1)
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
		extLower == ".pdf" || extLower == ".drawio" || extLower == ".dio" || extLower == ".excalidraw" ||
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

func (c *controller) showToast(msg string) {
	c.toasts.Info(c.currentWindow(), msg)
}

func (c *controller) showUndoToast(msg string, rec moveUndoRecord) {
	c.lastMoveUndo = &rec
	c.toasts.Action(c.currentWindow(), msg, "撤销", func() {
		c.undoLastMove()
	})
}

func (c *controller) saveEditedFileByPath(filePath string, data []byte) error {
	if c.deps.Service == nil {
		return fmt.Errorf("工作文档服务不可用")
	}
	clean := filepath.Clean(filePath)
	if docID := c.selectedDocID.Peek(); docID != "" {
		if d, ok := c.deps.Service.GetDocument(docID); ok && strings.EqualFold(filepath.Clean(d.FullPath), clean) {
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

func (c *controller) copyText(text string, toast string) {
	if text == "" {
		return
	}
	ok := false
	if c.deps.CopyText != nil {
		ok = c.deps.CopyText(text)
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
		cands := c.deps.Service.SniffWorkspaceCandidates(ws.ID, 20)
		c.post(func() {
			c.switchWorkspaceTabs(c.activeWorkspaceID.Peek(), ws.ID)
			c.activeWorkspaceID.Set(ws.ID)
			c.smartView.Set("all")
			c.page.Set(pageWorkspace)
			c.persistUIState()
			c.showToast(fmt.Sprintf("已挂载「%s」（%d 份文档）", ws.Name, ws.DocCount))
			if len(cands) > 0 {
				c.openSnifferModalWithCandidates(cands)
			}
		})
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

func (c *controller) buildCommandItems() []command.Item {
	items := []command.Item{
		{ID: "act:search", Title: "聚焦全局文档搜索", Detail: "搜索文件名、正文、拼音与标签", Keywords: "search find 搜索", Shortcut: ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyF}},
		{ID: "act:mount", Title: "挂载新的工作文件夹…", Detail: "将本地或 OneDrive 目录接入文档台", Keywords: "mount workspace 挂载 目录"},
		{ID: "act:new-doc", Title: "新建 Markdown 文档…", Detail: "在当前目录创建 .md 文件", Keywords: "new file 新建 文档"},
		{ID: "act:new-dir", Title: "新建子文件夹…", Detail: "在当前目录创建子目录", Keywords: "new folder 新建 文件夹"},
		{ID: "act:toggle-redact", Title: "切换原文 / 脱敏视角", Detail: "查看当前文档脱敏结果", Keywords: "redact 脱敏 原文", Shortcut: ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyM}},
		{ID: "act:quick-dict", Title: "快速新增敏感词…", Detail: "向全局脱敏词典添加敏感词条", Keywords: "dict 敏感词 词典", Shortcut: ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyD}},
		{ID: "act:copy-redacted", Title: "复制当前文档脱敏全文", Detail: "脱敏后写入剪贴板", Keywords: "copy 复制 脱敏", Shortcut: ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyC}},
		{ID: "act:workspace", Title: "返回文档工作台", Detail: "切换回三栏文档工作台", Keywords: "home workspace 文档台"},
		{ID: "set:" + settingsTabSafeDesk, Title: "设置 · 脱敏入口与打码截图", Detail: "全局热键、右键菜单、投递角与 OCR 配置", Keywords: "safedesk hotkey ocr 截图 热键"},
		{ID: "set:" + settingsTabMirror, Title: "设置 · 脱敏副本与还原", Detail: "自动同步脱敏副本文件夹与结果还原", Keywords: "mirror 副本 还原"},
		{ID: "set:" + settingsTabDict, Title: "设置 · 脱敏词典", Detail: "管理全局敏感词条、词组与验证台", Keywords: "dict 脱敏 词典"},
		{ID: "set:" + settingsTabRulesAI, Title: "设置 · 识别与本地 AI", Detail: "配置内置敏感规则与离线本地模型", Keywords: "ai model rules 识别 模型"},
		{ID: "set:" + settingsTabConnect, Title: "设置 · Agent 接入", Detail: "一键接入常用 AI Agent 与 MCP 配置", Keywords: "mcp agent 接入"},
		{ID: "set:" + settingsTabPolicy, Title: "设置 · 网络与安全", Detail: "局域网监听、覆盖权限与目录隔离", Keywords: "policy network security 安全 隔离"},
		{ID: "set:" + settingsTabStats, Title: "设置 · 统计概览", Detail: "查看 AI 调用趋势与文档库分布", Keywords: "stats chart 统计 概览"},
		{ID: "set:" + settingsTabCompliance, Title: "设置 · 脱敏安全记录", Detail: "审计所有入口脱敏、打码与拦截记录", Keywords: "compliance log 安全 记录"},
		{ID: "set:" + settingsTabAudit, Title: "设置 · 审计与快照", Detail: "查看 MCP 调用时间线与覆盖快照回滚", Keywords: "audit snapshot diff 审计 快照"},
		{ID: "set:" + settingsTabGeneral, Title: "设置 · 通用与集成", Detail: "管理已挂载工作区与快捷键总览", Keywords: "general workspace 通用"},
	}
	if c.deps.TriggerScreenshot != nil {
		items = append(items, command.Item{ID: "act:screenshot", Title: "立即打码截图", Detail: "框选屏幕区域并自动遮盖敏感信息", Keywords: "screenshot 截图 打码"})
	}
	if c.deps.Service != nil {
		_ = c.svcRev.Get()
		wsList := c.deps.Service.Workspaces()
		for _, ws := range wsList {
			items = append(items, command.Item{
				ID:       "ws:" + ws.ID,
				Title:    "切换工作区 · " + ws.Name,
				Detail:   ws.RootPath,
				Keywords: "workspace 切换 " + ws.Name,
			})
		}
		if wsID := c.activeWorkspaceID.Get(); wsID != "" {
			hits := c.deps.Service.ListDocuments(wd.ListFilter{WorkspaceID: wsID, SortBy: "modified"})
			limit := min(len(hits), 40)
			for i := 0; i < limit; i++ {
				d := hits[i].Doc
				items = append(items, command.Item{
					ID:       "doc:" + d.ID,
					Title:    d.Name,
					Detail:   displayDirTarget(d.DirRel),
					Keywords: d.RelPath + " " + strings.Join(d.Tags, " "),
				})
			}
		}
	}
	return items
}

func (c *controller) runCommand(id string) {
	switch {
	case id == "act:search":
		c.focusGlobalSearch()
	case id == "act:mount":
		c.pickAndMountWorkspace()
	case id == "act:new-doc":
		c.page.Set(pageWorkspace)
		c.beginCreateInDir("file", c.activeDirRel.Peek())
	case id == "act:new-dir":
		c.page.Set(pageWorkspace)
		c.beginCreateInDir("folder", c.activeDirRel.Peek())
	case id == "act:toggle-redact":
		if docID := c.selectedDocID.Peek(); docID != "" {
			c.page.Set(pageWorkspace)
			c.setDocRedactedView(docID, !c.isDocRedactedView(docID))
			c.inspectedToken.Set("")
		}
	case id == "act:quick-dict":
		c.openQuickDictPrefilled("")
	case id == "act:copy-redacted":
		c.copySelectedRedacted()
	case id == "act:workspace":
		c.page.Set(pageWorkspace)
	case id == "act:screenshot":
		if c.deps.TriggerScreenshot != nil {
			c.deps.TriggerScreenshot()
		}
	case strings.HasPrefix(id, "set:"):
		c.openSettings(strings.TrimPrefix(id, "set:"))
	case strings.HasPrefix(id, "ws:"):
		wsID := strings.TrimPrefix(id, "ws:")
		c.switchWorkspaceTabs(c.activeWorkspaceID.Peek(), wsID)
		c.activeWorkspaceID.Set(wsID)
		c.page.Set(pageWorkspace)
		c.persistUIState()
	case strings.HasPrefix(id, "doc:"):
		c.page.Set(pageWorkspace)
		c.openDocInTab(strings.TrimPrefix(id, "doc:"))
	}
}

func (c *controller) render() {
	ctx := ui.Current()
	c.mu.Lock()
	c.uiCtx = ctx
	c.mu.Unlock()
	ui.OnCleanup(func() {
		c.mu.Lock()
		if c.uiCtx == ctx {
			c.uiCtx = nil
		}
		c.mu.Unlock()
	})

	mygoui.ApplyPreset(mygoui.PresetWorkDocs)
	c.toasts.Bind()
	ctx.Root().Style(s.Background(pal.canvas))

	// Global keyboard shortcuts (cross-platform ui.Cmd: Cmd on macOS, Ctrl on Windows/Linux).
	ui.Shortcut(ui.Cmd, ui.KeyComma, func() {
		if c.page.Peek() == pageSettings {
			c.page.Set(pageWorkspace)
		} else {
			c.openSettings("")
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyK, func() {
		c.cmdPalette.Open.Set(!c.cmdPalette.Open.Peek())
	})
	ui.Shortcut(ui.Cmd, ui.KeyF, func() {
		c.focusGlobalSearch()
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyM, func() {
		if docID := c.selectedDocID.Peek(); c.page.Peek() == pageWorkspace && docID != "" {
			c.setDocRedactedView(docID, !c.isDocRedactedView(docID))
			c.inspectedToken.Set("")
		}
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyC, func() {
		c.copySelectedRedacted()
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyD, func() {
		c.triggerQuickDictFromShortcut()
	})
	ui.Shortcut(ui.Cmd, ui.KeyW, func() {
		if c.page.Peek() == pageWorkspace && len(c.openTabs.Peek()) > 0 {
			c.closeActiveTab()
		}
	})
	ui.Shortcut(ui.Ctrl, ui.KeyTab, func() {
		if c.page.Peek() == pageWorkspace {
			c.cycleOpenTab(1)
		}
	})
	ui.Shortcut(ui.Ctrl|ui.Shift, ui.KeyTab, func() {
		if c.page.Peek() == pageWorkspace {
			c.cycleOpenTab(-1)
		}
	})
	ui.Shortcut(0, ui.KeyUp, func() {
		if c.page.Peek() == pageWorkspace && !c.hasInlineTextPrompt() && len(c.lastHits) > 0 {
			c.stepDocSelection(-1)
		}
	})
	ui.Shortcut(0, ui.KeyDown, func() {
		if c.page.Peek() == pageWorkspace && !c.hasInlineTextPrompt() && len(c.lastHits) > 0 {
			c.stepDocSelection(1)
		}
	})
	ui.Shortcut(0, ui.KeyF2, func() {
		docID := c.selectedDocID.Peek()
		if c.page.Peek() == pageWorkspace && !c.moveModalOpen.Peek() && docID != "" && c.deps.Service != nil {
			if d, ok := c.deps.Service.GetDocument(docID); ok && !d.CloudOnly {
				c.beginRenameDoc(d)
			}
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyM, func() {
		if c.page.Peek() == pageWorkspace && !c.hasInlineTextPrompt() {
			if ids := c.selectedDocIDList(); len(ids) > 0 {
				c.beginMoveDocs(ids)
			}
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyZ, func() {
		if c.page.Peek() == pageWorkspace && !c.hasInlineTextPrompt() && c.lastMoveUndo != nil {
			c.undoLastMove()
		}
	})
	ui.Shortcut(0, ui.KeyEscape, func() {
		switch {
		case c.inspectedToken.Peek() != "":
			c.inspectedToken.Set("")
		case c.createMode.Peek() != "" || c.renameDocID.Peek() != "" || c.deleteDocID.Peek() != "":
			c.clearInlineListBars()
		case c.overflowOpen.Peek() || c.wsMenuOpen.Peek() || c.anyTopMenuOpenPeek() || c.tagInputOpen.Peek() || c.noteEditOpen.Peek() || c.entitiesPopoverOpen.Peek() || c.tabMenuOpen.Peek():
			c.overflowOpen.Set(false)
			c.wsMenuOpen.Set(false)
			c.closeAllTopMenus()
			c.unmountConfirmID.Set("")
			c.tagInputOpen.Set(false)
			c.noteEditOpen.Set(false)
			c.entitiesPopoverOpen.Set(false)
			c.tabMenuOpen.Set(false)
		case c.selectedDocIDs.PeekLen() > 0:
			c.clearMultiSelect()
		case c.treeFilterOpen.Peek():
			c.treeFilterOpen.Set(false)
			c.treeFilterQuery.Set("")
		case c.page.Peek() != pageWorkspace:
			c.page.Set(pageWorkspace)
		case c.query.Peek() != "":
			c.query.Set("")
		}
	})

	// Reactive Watchers (compute tracked, apply untracked — safe for signal writes & side effects!)
	ui.Watch(c.svcRev.Get, func(_, _ uint64) {
		if c.deps.Service == nil {
			return
		}
		if focusID := c.deps.Service.ConsumePendingShareFocus(); focusID != "" {
			c.openShareArchiveModal(focusID)
		}
		wsList := c.deps.Service.Workspaces()
		curWS := c.activeWorkspaceID.Peek()
		if curWS == "" && len(wsList) > 0 {
			c.activeWorkspaceID.Set(wsList[0].ID)
			c.loadWorkspaceUIState(wsList[0].ID)
		} else if curWS != "" {
			stillExists := false
			for _, ws := range wsList {
				if ws.ID == curWS {
					stillExists = true
					break
				}
			}
			if !stillExists {
				nextWS := ""
				if len(wsList) > 0 {
					nextWS = wsList[0].ID
				}
				c.switchWorkspaceTabs(curWS, nextWS)
				c.activeWorkspaceID.Set(nextWS)
			}
		}
	})

	ui.Watch(func() [2]float32 {
		return [2]float32{c.railWidth.Get(), c.listWidth.Get()}
	}, func(_, _ [2]float32) {
		c.schedulePaneWidthPersistIfChanged()
	})

	ui.Watch(c.page.Get, func(p, _ pageMode) {
		if p == pageSettings {
			c.releaseEmbeddedPreviews()
		}
	})

	// Command Palette (Ctrl+K / Cmd+K)
	cmdItems := ui.NewMemoFunc(c.buildCommandItems, nil)
	command.Palette(c.cmdPalette, cmdItems, c.runCommand)

	// Main Shell
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.canvas)).Children(func() {
		c.renderTitleBar()

		ui.DynamicOn(c.page.Get, func(p pageMode) {
			switch p {
			case pageSettings:
				c.renderSettingsPage()
			default:
				c.renderWorkspacePage()
			}
		})
	})

	// Native ui.Dialog Modals (paint cleanly above hole-punched ui.WebView with zero occlusion hack!)
	c.renderMoveTreeModal()
	c.renderShareArchiveModal()
	c.renderModelScanModal()
	c.renderDictEntryModal()
	c.renderSnifferModal()
}

func (c *controller) renderWorkspacePage() {
	if c.deps.Service == nil {
		return
	}
	hasWorkspaces := ui.NewMemo(func() bool {
		_ = c.svcRev.Get()
		return len(c.deps.Service.Workspaces()) > 0
	})
	ui.Show(hasWorkspaces, func() {
		c.renderWorkspace3Pane()
	}, func() {
		c.releaseEmbeddedPreviews()
		c.renderEmptyOnboarding()
	})
}

func (c *controller) renderWorkspace3Pane() {
	statsMemo := ui.NewMemoFunc(func() wd.ServiceStats {
		_ = c.svcRev.Get()
		return c.deps.Service.Stats(c.activeWorkspaceID.Get())
	}, nil)

	pinsMemo := ui.NewMemoFunc(func() []wd.PinnedProject {
		_ = c.svcRev.Get()
		return c.deps.Service.PinnedProjects(c.activeWorkspaceID.Get())
	}, nil)

	excludedMemo := ui.NewMemoFunc(func() []wd.ExcludedDir {
		_ = c.svcRev.Get()
		return c.deps.Service.ExcludedDirectories(c.activeWorkspaceID.Get())
	}, nil)

	folderTreeMemo := ui.NewMemoFunc(func() []*wd.FolderNode {
		_ = c.svcRev.Get()
		wsID := c.activeWorkspaceID.Get()
		q := c.treeFilterQuery.Get()
		roots := c.deps.Service.FolderTree(wsID)
		return filterFolderTreeNodes(roots, q)
	}, nil)

	dirCountsMemo := ui.NewMemo(func() dirCountsState {
		_ = c.svcRev.Get()
		wsID := c.activeWorkspaceID.Get()
		dirRel := c.activeDirRel.Get()
		if dirRel == "" {
			return dirCountsState{}
		}
		direct, total := c.deps.Service.DirDirectAndTotalCounts(wsID, dirRel)
		return dirCountsState{direct: direct, total: total}
	})

	countsMemo := ui.NewMemoFunc(func() docCountsState {
		_ = c.svcRev.Get()
		ver, snap := c.deps.Service.VersionAndSnapshotCounts(c.activeWorkspaceID.Get())
		return docCountsState{ver: ver, snap: snap}
	}, nil)

	hitsMemo := ui.NewMemoFunc(func() []wd.SearchHit {
		_ = c.svcRev.Get()
		wsID := c.activeWorkspaceID.Get()
		smartView := c.smartView.Get()
		dirRel := c.activeDirRel.Get()
		q := c.query.Get()
		scopeOverride := c.dirScopeOverride.Get()
		dc := dirCountsMemo.Get()
		directOnly := c.isEffectiveDirDirectOnly(dirRel, q, smartView, scopeOverride, dc.direct, dc.total)
		return c.deps.Service.ListDocuments(wd.ListFilter{
			WorkspaceID: wsID,
			SmartView:   smartView,
			DirRel:      dirRel,
			DirectOnly:  directOnly,
			Kind:        c.activeKind.Get(),
			Tag:         c.activeTag.Get(),
			Query:       q,
			SearchScope: c.searchScope.Get(),
			SortBy:      c.sortBy.Get(),
			FoldVersion: c.foldVersion.Get(),
		})
	}, nil)

	selectedDocMemo := ui.NewMemoFunc(func() docSelectionState {
		_ = c.svcRev.Get()
		wsID := c.activeWorkspaceID.Get()
		docID := c.selectedDocID.Get()
		if docID == "" {
			return docSelectionState{}
		}
		if d, ok := c.deps.Service.GetDocument(docID); ok && d.WorkspaceID == wsID {
			return docSelectionState{doc: d, ok: true}
		}
		return docSelectionState{}
	}, nil)

	// Reset per-folder scope override when activeDirRel changes, and persist activeDirRel.
	ui.Watch(c.activeDirRel.Get, func(dirRel, prev string) {
		if dirRel != c.dirScopeForDir {
			c.dirScopeOverride.Set("")
			c.dirScopeForDir = dirRel
		}
		if dirRel != "" && c.smartView.Peek() != "all" {
			c.smartView.Set("all")
		}
		if dirRel != prev {
			c.persistUIState()
		}
	})

	// Auto-expand filtered folder tree branches when user types in quick folder filter.
	ui.Watch(c.treeFilterQuery.Get, func(q, _ string) {
		if strings.TrimSpace(q) == "" {
			return
		}
		roots := folderTreeMemo.Peek()
		var walk func(nodes []*wd.FolderNode)
		walk = func(nodes []*wd.FolderNode) {
			for _, n := range nodes {
				if len(n.Children) > 0 {
					c.expandedDirs.Add(n.RelPath)
					walk(n.Children)
				}
			}
		}
		walk(roots)
	})

	// Keep lastHits & auto-selection synced cleanly (signal writes inside Watch apply!).
	ui.Watch(func() string {
		hits := hitsMemo.Get()
		sel := selectedDocMemo.Get()
		closedAll := c.closedAllTabs.Get()
		firstID := ""
		if len(hits) > 0 {
			firstID = hits[0].Doc.ID
		}
		return fmt.Sprintf("%d|%s|%t|%t", len(hits), firstID, sel.ok, closedAll)
	}, func(_, _ string) {
		hits := hitsMemo.Peek()
		c.lastHits = hits
		sel := selectedDocMemo.Peek()
		if !sel.ok && !c.closedAllTabs.Peek() && len(hits) > 0 {
			firstID := hits[0].Doc.ID
			c.selectedDocID.Set(firstID)
			if c.findTabIndex(firstID) < 0 {
				nextTabs := append(append([]string(nil), c.openTabs.Peek()...), firstID)
				c.openTabs.Set(nextTabs)
			}
		}
	})

	// Persist expanded directory set whenever user toggles arrows in native ui.Tree.
	ui.Watch(func() string {
		keys := c.expandedDirs.Keys()
		sort.Strings(keys)
		return strings.Join(keys, "\x00")
	}, func(cur, prev string) {
		if cur != prev && prev != "" {
			c.persistUIState()
		}
	})

	// Draggable 3-column desktop split (Left Rail | Middle List | Right Preview)
	ui.Split(c.railWidth, func() {
		c.renderLeftRail(statsMemo, pinsMemo, excludedMemo, folderTreeMemo)
	}, func() {
		ui.Split(c.listWidth, func() {
			c.renderMiddleList(hitsMemo, countsMemo, dirCountsMemo, statsMemo)
		}, func() {
			c.renderRightPreview(selectedDocMemo, statsMemo)
		}).Limits(ui.SplitLimits{FirstMin: 260, FirstMax: 580, SecondMin: 360}).Reset(372).
			Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0))
	}).Limits(ui.SplitLimits{FirstMin: 180, FirstMax: 420, SecondMin: 600}).Reset(244).
		Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0))
}

func (c *controller) renderEmptyOnboarding() {
	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Grow(1),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(pal.canvas), s.Gap(16),
	).Children(func() {
		ui.Box().Style(s.Width(64), s.Height(64), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			if bmp := getWorkDocsBrandBitmap(); bmp != nil {
				ui.Image(bmp).Fit(ui.Contain).Style(s.Width(58), s.Height(58))
			} else {
				ui.Icon(lucide.FolderLock()).Style(s.Width(44), s.Height(44), s.TextColor(pal.inkPrimary))
			}
		})
		ui.Text("挂载你的工作文档目录").Style(s.FontSize(20), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
		ui.Text("零侵入原位管理 OneDrive / 本地多格式工作文档（Office / PDF / HTML / 表格 / Markdown / 图片 / 音视频），内置全文秒搜与读写双向自动脱敏 MCP。").
			Style(s.FontSize(13), s.TextColor(pal.inkSecondary), s.MaxWidth(540))

		ui.Row().Style(s.Gap(10), s.Margin(8, 0, 0, 0), s.Align(s.Center)).Children(func() {
			wdButton("+ 选择工作文件夹", true, func() {
				c.pickAndMountWorkspace()
			}, s.Height(36), s.Padding(0, 18))
			wdButton("配置全局脱敏词典", false, func() {
				c.openSettings(settingsTabDict)
			}, s.Height(36), s.Padding(0, 16))
			wdButton("查看 MCP 接入", false, func() {
				c.openSettings(settingsTabConnect)
			}, s.Height(36), s.Padding(0, 16))
		})
	})
}

func (c *controller) renderLeftRail(
	statsMemo *ui.Memo[wd.ServiceStats],
	pinsMemo *ui.Memo[[]wd.PinnedProject],
	excludedMemo *ui.Memo[[]wd.ExcludedDir],
	folderTreeMemo *ui.Memo[[]*wd.FolderNode],
) {
	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(pal.rail),
		s.BorderWidth(0, 1, 0, 0),
		s.BorderColor(pal.border),
	).Children(func() {
		// 1. Smart Views
		ui.Column().Style(s.Padding(10, 10, 6, 10), s.Gap(2), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
			ui.Text("智能视图").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.inkMuted), s.Padding(0, 8, 3, 8))
			smartItems := []struct {
				id    string
				label string
				icon  *ui.SVG
				count func(wd.ServiceStats) int
			}{
				{"all", "全部文档", lucide.FileText(), func(st wd.ServiceStats) int { return st.TotalDocs }},
				{"recent", "最近修改", lucide.Clock(), func(st wd.ServiceStats) int { return st.RecentDocs }},
				{"starred", "星标收藏", lucide.Star(), func(st wd.ServiceStats) int { return st.StarredDocs }},
				{"versions", "版本归组", lucide.Layers(), func(st wd.ServiceStats) int { return st.VersionGroups }},
			}
			for _, item := range smartItems {
				item := item
				dropOver := ui.NewSignal(false)
				isActive := func() bool {
					return c.activeDirRel.Get() == "" && c.smartView.Get() == item.id && c.activeKind.Get() == "" && c.activeTag.Get() == ""
				}
				row := ui.Row().Style(
					s.Height(29), s.Padding(0, 8), s.Gap(8), s.Radius(6),
					s.Align(s.Center), s.AlignSelf(s.Stretch), s.Cursor(s.CursorPointer),
					s.Dynamic(func() s.Attr {
						if dropOver.Get() {
							return s.Of(s.Background(pal.accentBg), s.BorderWidth(1.5), s.BorderColor(pal.accent))
						}
						if isActive() {
							return s.Of(s.Background(pal.selected), s.BorderWidth(0, 0, 0, 3), s.BorderColor(pal.accent))
						}
						return s.Hover(s.Background(pal.hover))
					}),
				).OnClick(func() {
					c.smartView.Set(item.id)
					c.activeDirRel.Set("")
					c.activeKind.Set("")
					c.activeTag.Set("")
				})
				if item.id == "all" {
					row.OnDragOver(func(p workdocDragPayload, over bool) {
						dropOver.Set(over && c.canDropPayloadOnDir(p, ""))
					})
					row.OnDrop(func(p workdocDragPayload, _ ui.Point) {
						dropOver.Set(false)
						if c.canDropPayloadOnDir(p, "") {
							c.executeDragDrop(p, "")
						}
					})
				}
				row.Children(func() {
					ui.Icon(item.icon).Style(
						s.Width(14), s.Height(14), s.NoShrink(true),
						s.Dynamic(func() s.Attr {
							if isActive() || dropOver.Get() {
								return s.TextColor(pal.accent)
							}
							return s.TextColor(pal.inkSecondary)
						}),
					)
					ui.Text(item.label).Style(
						s.FontSize(13), s.Grow(1), s.NoWrap(true),
						s.Dynamic(func() s.Attr {
							if isActive() || dropOver.Get() {
								return s.Of(s.FontWeight(s.Semibold), s.TextColor(pal.accentText))
							}
							return s.Of(s.FontWeight(s.Regular), s.TextColor(pal.inkSecondary))
						}),
					)
					ui.Text(func() string {
						if dropOver.Get() {
							return "移至根目录"
						}
						return fmt.Sprintf("%d", item.count(statsMemo.Get()))
					}).Style(
						s.Font(mygoui.MonoFont), s.FontSize(11), s.NoWrap(true), s.NoShrink(true),
						s.Dynamic(func() s.Attr {
							if dropOver.Get() {
								return s.Of(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.accentText))
							}
							if isActive() {
								return s.Of(s.FontWeight(s.Semibold), s.TextColor(pal.accent))
							}
							return s.Of(s.FontWeight(s.Regular), s.TextColor(pal.inkMuted))
						}),
					)
				})
			}
		})

		// 2. Pinned Projects (only if any)
		hasPins := ui.NewMemo(func() bool { return len(pinsMemo.Get()) > 0 })
		ui.Show(hasPins, func() {
			topPins := ui.NewMemoFunc(func() []wd.PinnedProject {
				pins := pinsMemo.Get()
				if len(pins) > 4 {
					return pins[:4]
				}
				return pins
			}, nil)
			ui.Column().Style(
				s.Padding(4, 10, 6, 10), s.Gap(2), s.AlignSelf(s.Stretch),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.NoShrink(true),
			).Children(func() {
				ui.Text("常用项目").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.inkMuted), s.Padding(4, 8, 2, 8))
				ui.For(topPins, func(p wd.PinnedProject) string { return p.ID }, func(p wd.PinnedProject) {
					dropOver := ui.NewSignal(false)
					isActive := func() bool { return c.activeDirRel.Get() == p.RelPath }
					row := ui.Row().Style(
						s.Height(28), s.Padding(0, 8), s.Gap(6), s.Radius(6),
						s.Align(s.Center), s.AlignSelf(s.Stretch), s.Cursor(s.CursorPointer),
						s.Dynamic(func() s.Attr {
							if dropOver.Get() {
								return s.Of(s.Background(pal.accentBg), s.BorderWidth(1.5), s.BorderColor(pal.accent))
							}
							if isActive() {
								return s.Of(s.Background(pal.selected), s.BorderWidth(0, 0, 0, 3), s.BorderColor(pal.accent))
							}
							return s.Hover(s.Background(pal.hover))
						}),
					).OnClick(func() {
						c.activeDirRel.Set(p.RelPath)
						c.smartView.Set("all")
						c.persistUIState()
					})
					row.OnDragOver(func(payload workdocDragPayload, over bool) {
						dropOver.Set(over && c.canDropPayloadOnDir(payload, p.RelPath))
					})
					row.OnDrop(func(payload workdocDragPayload, _ ui.Point) {
						dropOver.Set(false)
						if c.canDropPayloadOnDir(payload, p.RelPath) {
							c.executeDragDrop(payload, p.RelPath)
						}
					})
					row.Children(func() {
						ui.Icon(lucide.Pin()).Style(s.Width(12), s.Height(12), s.TextColor(pal.accent), s.NoShrink(true))
						ui.Text(p.Name).Style(
							s.FontSize(12), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"),
							s.Dynamic(func() s.Attr {
								if isActive() || dropOver.Get() {
									return s.TextColor(pal.accentText)
								}
								return s.TextColor(pal.inkPrimary)
							}),
						)
						ui.Show(dropOver, func() {
							ui.Text("移入").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.accentText), s.NoWrap(true))
						})
					})
				})
			})
		})

		// 3. Directory Tree Header + Virtualized ui.Tree
		ui.Row().Style(
			s.Padding(8, 12, 4, 16), s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.NoShrink(true),
		).Children(func() {
			ui.Text("目录树").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.inkMuted), s.Grow(1))

			hasExpanded := ui.NewMemo(func() bool { return c.expandedDirs.Len() > 0 })
			ui.Show(hasExpanded, func() {
				ui.Row().Style(
					s.Padding(2, 5), s.Radius(4), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.hover)),
				).OnClick(func() {
					c.collapseAllDirs()
				}).Children(func() {
					ui.Text("全部收起").Style(s.FontSize(11), s.TextColor(pal.inkSecondary), s.NoWrap(true))
				})
			})

			hasActiveDir := ui.NewMemo(func() bool { return c.activeDirRel.Get() != "" })
			ui.Show(hasActiveDir, func() {
				ui.Row().Style(
					s.Padding(2, 5), s.Radius(4), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.hover)),
				).OnClick(func() {
					dir := c.activeDirRel.Peek()
					if dir == "" {
						return
					}
					added, _ := c.deps.Service.TogglePinProject(c.activeWorkspaceID.Peek(), dir, filepath.Base(dir))
					if added {
						c.showToast("已钉选到常用项目")
					} else {
						c.showToast("已取消项目钉选")
					}
				}).Children(func() {
					ui.Text("钉选").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.accent), s.NoWrap(true))
				})
			})

			// Quick folder-tree search toggle
			ui.ButtonBase().Tooltip("筛选目录树").Style(
				s.Width(20), s.Height(20), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
				s.Dynamic(func() s.Attr {
					if c.treeFilterOpen.Get() || c.treeFilterQuery.Get() != "" {
						return s.Background(pal.selected)
					}
					return s.Hover(s.Background(pal.hover))
				}),
			).OnClick(func() {
				next := !c.treeFilterOpen.Peek()
				c.treeFilterOpen.Set(next)
				if !next {
					c.treeFilterQuery.Set("")
				} else if c.treeFilterEl.Valid() {
					c.treeFilterEl.Focus()
				}
			}).Children(func() {
				ui.Icon(lucide.Search()).Style(
					s.Width(12), s.Height(12),
					s.Dynamic(func() s.Attr {
						if c.treeFilterOpen.Get() || c.treeFilterQuery.Get() != "" {
							return s.TextColor(pal.accent)
						}
						return s.TextColor(pal.inkSecondary)
					}),
				)
			})

			// New folder button
			ui.ButtonBase().Tooltip("新建子文件夹").Style(
				s.Width(20), s.Height(20), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.hover)),
			).OnClick(func() {
				c.beginCreateInDir("folder", c.activeDirRel.Peek())
			}).Children(func() {
				ui.Icon(lucide.FolderPlus()).Style(s.Width(12), s.Height(12), s.TextColor(pal.inkSecondary))
			})
		})

		// Quick folder-tree filter bar
		ui.Show(c.treeFilterOpen, func() {
			ui.Row().Style(s.Padding(2, 10, 6, 10), s.Gap(4), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
				ui.SearchField(c.treeFilterQuery).Placeholder("筛选目录名…").
					Ref(&c.treeFilterEl).AutoFocus().
					Style(s.Grow(1), s.MinWidth(0), s.Height(26))
			})
		})

		// Virtualized native ui.Tree for folder hierarchy
		ui.Tree(folderTreeMemo, func(n *wd.FolderNode) string {
			return n.RelPath
		}, func(n *wd.FolderNode) []*wd.FolderNode {
			if len(n.Children) == 0 {
				return nil
			}
			return n.Children
		}, func(n *wd.FolderNode, r ui.TreeRow) {
			dropOver := ui.NewSignal(false)
			isActive := func() bool { return c.activeDirRel.Get() == n.RelPath }

			rowEl := r.Element()
			rowEl.Drag(workdocDragPayload{
				FolderRel: n.RelPath,
				Label:     n.DisplayName,
			})
			rowEl.OnDragOver(func(payload workdocDragPayload, over bool) {
				valid := over && c.canDropPayloadOnDir(payload, n.RelPath)
				dropOver.Set(valid)
				if valid {
					c.noteDragHoverDir(n.RelPath, r.HasChildren(), c.expandedDirs.PeekHas(n.RelPath))
				} else if c.dragHoverDir == n.RelPath {
					c.cancelDragHoverDir()
				}
			})
			rowEl.OnDrop(func(payload workdocDragPayload, _ ui.Point) {
				dropOver.Set(false)
				c.cancelDragHoverDir()
				if c.canDropPayloadOnDir(payload, n.RelPath) {
					c.executeDragDrop(payload, n.RelPath)
				}
			})
			c.attachFolderContextMenu(rowEl, n, r.HasChildren())

			ui.Row().Style(
				s.Height(28), s.Grow(1), s.MinWidth(0), s.Gap(6), s.Padding(0, 8, 0, 2), s.Radius(5),
				s.Align(s.Center), s.Cursor(s.CursorPointer),
				s.Dynamic(func() s.Attr {
					if dropOver.Get() {
						return s.Of(s.Background(pal.accentBg), s.BorderWidth(1.5), s.BorderColor(pal.accent))
					}
					if isActive() {
						return s.Of(s.Background(pal.selected), s.BorderWidth(0, 0, 0, 3), s.BorderColor(pal.accent))
					}
					return s.Hover(s.Background(pal.hover))
				}),
			).Children(func() {
				ui.Icon(func() *ui.SVG {
					if n.Access == wd.AccessDeny {
						return lucide.Lock()
					}
					if r.Expanded() || dropOver.Get() {
						return lucide.FolderOpen()
					}
					return lucide.Folder()
				}).Style(
					s.Width(13), s.Height(13), s.NoShrink(true),
					s.Dynamic(func() s.Attr {
						if n.Access == wd.AccessDeny {
							return s.TextColor(pal.crimson)
						}
						if isActive() || r.Expanded() || dropOver.Get() {
							return s.TextColor(pal.accent)
						}
						return s.TextColor(pal.inkSecondary)
					}),
				)
				ui.Text(n.DisplayName).Style(
					s.FontSize(12), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"),
					s.Dynamic(func() s.Attr {
						if isActive() || dropOver.Get() {
							return s.Of(s.FontWeight(s.Semibold), s.TextColor(pal.accentText))
						}
						return s.Of(s.FontWeight(s.Regular), s.TextColor(pal.inkSecondary))
					}),
				)
				ui.Show(dropOver, func() {
					ui.Row().Style(s.Height(17), s.Padding(0, 5), s.Radius(3), s.Background(pal.accent), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						ui.Text("移入").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.white), s.NoWrap(true))
					})
				}, func() {
					if n.Access == wd.AccessDeny {
						ui.Row().Style(s.Height(17), s.Padding(0, 5), s.Radius(3), s.Background(pal.crimsonBg), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							ui.Text("禁止").Style(s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(pal.crimson), s.NoWrap(true))
						})
					} else if n.DocCount > 0 {
						cntLbl := fmt.Sprintf("%d", n.DocCount)
						if n.DirectDocCount > 0 && n.DirectDocCount < n.DocCount {
							cntLbl = fmt.Sprintf("%d/%d", n.DirectDocCount, n.DocCount)
						}
						ui.Text(cntLbl).Style(
							s.Font(mygoui.MonoFont), s.FontSize(11), s.NoWrap(true), s.NoShrink(true),
							s.Dynamic(func() s.Attr {
								if isActive() {
									return s.TextColor(pal.accent)
								}
								return s.TextColor(pal.inkMuted)
							}),
						)
					}
				})
			})
		}).
			Expanded(c.expandedDirs).
			Select(c.activeDirRel).
			OnActivate(func(n *wd.FolderNode) {
				c.activeDirRel.Set(n.RelPath)
				c.smartView.Set("all")
				if len(n.Children) > 0 {
					c.toggleDirExpanded(n.RelPath)
				} else {
					c.persistUIState()
				}
			}).
			RowHeight(28).
			Indent(14).
			RowLabel(func(n *wd.FolderNode) string { return n.DisplayName }).
			Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.AlignSelf(s.Stretch), s.Padding(0, 4))

		// 4. Excluded Directories recovery strip
		hasExcluded := ui.NewMemo(func() bool { return len(excludedMemo.Get()) > 0 })
		ui.Show(hasExcluded, func() {
			ui.Column().Style(
				s.Padding(6, 10), s.Gap(5), s.AlignSelf(s.Stretch),
				s.Background(pal.chrome), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.NoShrink(true),
			).Children(func() {
				ui.Row().Style(
					s.Height(22), s.Padding(0, 4), s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch), s.Cursor(s.CursorPointer),
				).OnClick(func() {
					c.excludedExpanded.Set(!c.excludedExpanded.Peek())
				}).Children(func() {
					ui.Icon(func() *ui.SVG {
						if c.excludedExpanded.Get() {
							return lucide.ChevronDown()
						}
						return lucide.ChevronRight()
					}).Style(s.Width(12), s.Height(12), s.TextColor(pal.inkMuted))
					ui.Text(func() string {
						return fmt.Sprintf("已排除目录 (%d)", len(excludedMemo.Get()))
					}).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.inkMuted), s.Grow(1))
				})

				ui.Show(c.excludedExpanded, func() {
					ui.ScrollView().Style(s.MaxHeight(120), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Column().Style(s.Gap(3), s.AlignSelf(s.Stretch)).Children(func() {
							ui.For(excludedMemo, func(ex wd.ExcludedDir) string { return ex.ID }, func(ex wd.ExcludedDir) {
								ui.Row().Style(
									s.Height(24), s.Padding(0, 6), s.Gap(6), s.Radius(4),
									s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
									s.Align(s.Center), s.AlignSelf(s.Stretch),
								).Children(func() {
									ui.Icon(lucide.FolderX()).Style(s.Width(11), s.Height(11), s.TextColor(pal.inkMuted), s.NoShrink(true))
									ui.Text(ex.RelPath).Style(s.FontSize(11), s.TextColor(pal.inkSecondary), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
									ui.Row().Style(
										s.Padding(1, 5), s.Radius(3), s.Cursor(s.CursorPointer), s.NoShrink(true),
										s.Hover(s.Background(pal.accentBg)),
									).OnClick(func() {
										go func(wsID, rel string) {
											if err := c.deps.Service.RestoreExcludedDirectory(wsID, rel); err != nil {
												c.showToast("恢复失败：" + err.Error())
											} else {
												c.showToast("已恢复目录：" + rel)
											}
										}(ex.WorkspaceID, ex.RelPath)
									}).Children(func() {
										ui.Text("恢复").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.accent), s.NoWrap(true))
									})
								})
							})
						})
					})
				})
			})
		})

		// 5. Bottom compact Type & Tag Filter Drawer
		ui.Column().Style(
			s.Padding(8, 10), s.Gap(6), s.AlignSelf(s.Stretch),
			s.Background(pal.chrome), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.NoShrink(true),
		).Children(func() {
			hasActiveFilter := ui.NewMemo(func() bool {
				return c.activeKind.Get() != "" || c.activeTag.Get() != ""
			})
			ui.Row().Style(
				s.Height(22), s.Padding(0, 4), s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch), s.Cursor(s.CursorPointer),
			).OnClick(func() {
				c.filtersExpanded.Set(!c.filtersExpanded.Peek())
			}).Children(func() {
				ui.Icon(func() *ui.SVG {
					if c.filtersExpanded.Get() {
						return lucide.ChevronDown()
					}
					return lucide.ChevronRight()
				}).Style(s.Width(12), s.Height(12), s.TextColor(pal.inkMuted))
				ui.Text("类型与标签筛选").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.inkMuted), s.Grow(1))
				ui.Show(hasActiveFilter, func() {
					ui.Row().Style(s.Height(18), s.Padding(0, 5), s.Radius(3), s.Background(pal.accent), s.Align(s.Center)).Children(func() {
						ui.Text("已筛选").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.white), s.NoWrap(true))
					})
				})
			})

			showFilterBody := ui.NewMemo(func() bool {
				return c.filtersExpanded.Get() || hasActiveFilter.Get()
			})
			ui.Show(showFilterBody, func() {
				ui.Row().Style(s.Gap(4), s.Wrap(true), s.AlignSelf(s.Stretch)).Children(func() {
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
						item := item
						chipPill(item.label, func() bool { return c.activeKind.Get() == item.k }, func() {
							if c.activeKind.Peek() == item.k {
								c.activeKind.Set("")
							} else {
								c.activeKind.Set(item.k)
							}
						})
					}
				})

				tagsMemo := ui.NewMemoFunc(func() []string {
					st := statsMemo.Get()
					if len(st.TagCounts) == 0 {
						return nil
					}
					tags := make([]string, 0, len(st.TagCounts))
					for t := range st.TagCounts {
						tags = append(tags, t)
					}
					sort.Strings(tags)
					if len(tags) > 12 {
						tags = tags[:12]
					}
					return tags
				}, nil)
				hasTags := ui.NewMemo(func() bool { return len(tagsMemo.Get()) > 0 })
				ui.Show(hasTags, func() {
					ui.Row().Style(s.Gap(4), s.Wrap(true), s.AlignSelf(s.Stretch)).Children(func() {
						ui.For(tagsMemo, func(t string) string { return t }, func(tag string) {
							chipPill("#"+tag, func() bool { return c.activeTag.Get() == tag }, func() {
								if c.activeTag.Peek() == tag {
									c.activeTag.Set("")
								} else {
									c.activeTag.Set(tag)
								}
							})
						})
					})
				})
			})
		})

		// 6. Pinned Bottom MCP Status & Settings Entry
		ui.Row().Style(
			s.Height(38), s.Padding(0, 12), s.Gap(6),
			s.Align(s.Center), s.AlignSelf(s.Stretch),
			s.Background(pal.chrome), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border),
			s.Cursor(s.CursorPointer), s.NoShrink(true),
			s.Hover(s.Background(pal.hover)),
		).OnClick(func() {
			c.openSettings(settingsTabConnect)
		}).Children(func() {
			ui.Show(c.mcpRunningSig, func() {
				mygoui.PulseDot(pal.statusDot, c.mcpRunningSig)
			}, func() {
				ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(pal.inkMuted), s.NoShrink(true))
			})
			ui.Text(func() string {
				if c.mcpRunningSig.Get() {
					return "MCP 运行中 · 脱敏保护"
				}
				return "MCP 服务已停止"
			}).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(pal.inkSecondary), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
			ui.Icon(lucide.Settings()).Style(s.Width(13), s.Height(13), s.TextColor(pal.inkMuted), s.NoShrink(true))
		})
	})
}

func (c *controller) renderMiddleList(
	hitsMemo *ui.Memo[[]wd.SearchHit],
	countsMemo *ui.Memo[docCountsState],
	dirCountsMemo *ui.Memo[dirCountsState],
	statsMemo *ui.Memo[wd.ServiceStats],
) {
	fileDragOver := ui.NewSignal(false)
	searching := ui.NewMemo(func() bool { return strings.TrimSpace(c.query.Get()) != "" })

	listCol := ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(pal.listBg),
		s.BorderWidth(0, 1, 0, 0),
		s.BorderColor(pal.border),
	)
	listCol.OnFileDragOver(func(over bool) {
		fileDragOver.Set(over)
	})
	listCol.OnFileDrop(func(files []string) {
		fileDragOver.Set(false)
		wsID := c.activeWorkspaceID.Peek()
		dirRel := c.activeDirRel.Peek()
		if len(files) == 0 || c.deps.Service == nil || wsID == "" {
			return
		}
		imported, err := c.deps.Service.ImportExternalFiles(wsID, dirRel, files)
		if err != nil {
			c.showToast(err.Error())
			return
		}
		if len(imported) > 0 {
			c.openDocInTab(imported[0].ID)
			dest := dirRel
			if dest == "" {
				dest = "根目录"
			}
			c.showToast(fmt.Sprintf("已拖入归档 %d 份文档至「%s」", len(imported), dest))
		}
	})

	listCol.Children(func() {
		// Sticky list header
		ui.Show(searching, func() {
			ui.Row().Style(
				s.MinHeight(40), s.Padding(7, 10), s.GapX(5), s.GapY(5), s.Wrap(true),
				s.Align(s.Center), s.AlignSelf(s.Stretch),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true),
			).Children(func() {
				chipPillText(func() string {
					return fmt.Sprintf("全部 (%d)", len(hitsMemo.Get()))
				}, func() bool { return c.searchScope.Get() == "all" }, func() {
					c.searchScope.Set("all")
				})
				for _, sc := range []struct{ id, label string }{
					{"content", "正文"},
					{"ocr", "OCR"},
					{"filename", "文件名"},
				} {
					sc := sc
					chipPill(sc.label, func() bool { return c.searchScope.Get() == sc.id }, func() {
						c.searchScope.Set(sc.id)
					})
				}
			})
		}, func() {
			ui.Row().Style(
				s.MinHeight(40), s.Padding(7, 10), s.GapX(4), s.GapY(6), s.Wrap(true),
				s.Align(s.Center), s.AlignSelf(s.Stretch),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true),
			).Children(func() {
				c.renderBreadcrumbs()

				ui.Row().Style(
					s.Gap(5), s.Align(s.Center), s.Justify(s.End), s.Grow(1), s.NoShrink(true),
				).Children(func() {
					ui.ButtonBase().Tooltip("新建文档或文件夹").Style(
						s.Width(24), s.Height(24), s.Radius(4),
						s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
						s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
						s.Hover(s.Background(pal.subtle)),
					).OnClick(func() {
						if c.createMode.Peek() != "" {
							c.clearInlineListBars()
						} else {
							c.beginCreateInDir("file", c.activeDirRel.Peek())
						}
					}).Children(func() {
						ui.Icon(lucide.Plus()).Style(s.Width(13), s.Height(13), s.TextColor(pal.inkPrimary))
					})

					chipPill("折叠", c.foldVersion.Get, func() {
						c.foldVersion.Set(!c.foldVersion.Peek())
					})

					ui.Row().Style(
						s.Height(24), s.Padding(0, 6), s.Radius(4), s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
						s.Hover(s.Background(pal.subtle)),
					).OnClick(func() {
						switch c.sortBy.Peek() {
						case "modified":
							c.sortBy.Set("name")
						case "name":
							c.sortBy.Set("size")
						default:
							c.sortBy.Set("modified")
						}
					}).Children(func() {
						ui.Text(func() string {
							switch c.sortBy.Get() {
							case "name":
								return "名称 ▾"
							case "size":
								return "大小 ▾"
							default:
								return "时间 ▾"
							}
						}).Style(s.FontSize(12), s.TextColor(pal.inkSecondary), s.NoWrap(true))
					})
				})
			})
		})

		// Scope strip when selected directory has descendant subfolder files
		showScopeBar := ui.NewMemo(func() bool {
			if searching.Get() || c.smartView.Get() != "all" || c.activeDirRel.Get() == "" {
				return false
			}
			dc := dirCountsMemo.Get()
			return dc.total > dc.direct
		})
		ui.Show(showScopeBar, func() {
			ui.Row().Style(
				s.Padding(5, 10), s.Gap(6), s.Align(s.Center), s.Wrap(true),
				s.Background(pal.chrome), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true),
			).Children(func() {
				hasDirect := ui.NewMemo(func() bool { return dirCountsMemo.Get().direct > 0 })
				ui.Show(hasDirect, func() {
					isDirectOnly := func() bool {
						dc := dirCountsMemo.Get()
						return c.isEffectiveDirDirectOnly(c.activeDirRel.Get(), c.query.Get(), c.smartView.Get(), c.dirScopeOverride.Get(), dc.direct, dc.total)
					}
					chipPillText(func() string {
						return fmt.Sprintf("当前目录 (%d)", dirCountsMemo.Get().direct)
					}, isDirectOnly, func() {
						c.dirScopeOverride.Set("direct")
					})
					chipPillText(func() string {
						return fmt.Sprintf("含子目录 (%d)", dirCountsMemo.Get().total)
					}, func() bool { return !isDirectOnly() }, func() {
						c.dirScopeOverride.Set("all")
					})
				}, func() {
					ui.Icon(lucide.FolderOpen()).Style(s.Width(11), s.Height(11), s.TextColor(pal.inkMuted))
					ui.Text(func() string {
						return fmt.Sprintf("直属 0 份 · 显示子目录全部 %d 份", dirCountsMemo.Get().total)
					}).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
				})
			})
		})

		// Drag-and-drop external file archive banner
		ui.Show(fileDragOver, func() {
			ui.Row().Style(
				s.Padding(9, 14), s.Gap(8), s.Align(s.Center),
				s.Background(pal.accentBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.accent), s.NoShrink(true),
			).Children(func() {
				ui.Icon(lucide.Upload()).Style(s.Width(14), s.Height(14), s.TextColor(pal.accent))
				ui.Text(func() string {
					dest := c.activeDirRel.Get()
					if dest == "" {
						dest = "工作区根目录"
					}
					return "松开鼠标即可将文件归档至「" + dest + "」并自动索引"
				}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.accentText), s.NoWrap(true), s.Ellipsis("…"))
			})
		})

		// Inline Create / Rename / Recycle-Bin Confirm bars
		c.renderListInlineActionBars()

		// Empty state vs Virtualized Document List
		hasHits := ui.NewMemo(func() bool { return len(hitsMemo.Get()) > 0 })
		ui.Show(hasHits, func() {
			ui.List(hitsMemo, func(h wd.SearchHit) string {
				return h.Doc.ID
			}, func(hit wd.SearchHit, _ ui.ListRow) {
				c.renderDocListCard(hit, countsMemo, dirCountsMemo, searching)
			}).
				RowLabel(func(h wd.SearchHit) string { return h.Doc.Name }).
				Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.AlignSelf(s.Stretch))
		}, func() {
			ui.Column().Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.Padding(40, 20),
				s.Align(s.Center), s.Justify(s.Center), s.Gap(8),
			).Children(func() {
				ui.Show(func() bool { return statsMemo.Get().Indexing }, func() {
					mygoui.Spinner(24, pal.accent)
					ui.Text("正在建立增量索引…").Style(s.FontSize(13), s.TextColor(pal.inkSecondary))
				}, func() {
					ui.Icon(lucide.FileSearch()).Style(s.Width(28), s.Height(28), s.TextColor(pal.inkMuted))
					ui.Text("没有匹配的文档").Style(s.FontSize(13), s.TextColor(pal.inkSecondary))
				})
			})
		})

		// Batch Action Bar when >= 2 documents are multi-selected
		hasMultiSel := ui.NewMemo(func() bool { return c.selectedDocIDs.Len() > 1 })
		ui.Show(hasMultiSel, func() {
			ui.Row().Style(
				s.Padding(8, 12), s.Gap(6), s.Wrap(true),
				s.Align(s.Center), s.AlignSelf(s.Stretch),
				s.Background(pal.selected),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.accentBorder), s.NoShrink(true),
			).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("已选 %d 项", c.selectedDocIDs.Len())
				}).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.accentText), s.NoWrap(true))
				ui.Text("可拖拽至左侧目录或点击移动").Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Grow(1), s.MinWidth(0), s.Ellipsis("…"))
				wdButton("移动到…", true, func() {
					c.beginMoveDocs(c.selectedDocIDList())
				}, s.Height(25))
				wdButton("星标", false, func() {
					selIDs := c.selectedDocIDList()
					for _, id := range selIDs {
						_, _ = c.deps.Service.ToggleStar(id)
					}
					c.clearMultiSelect()
					c.showToast(fmt.Sprintf("已切换 %d 份文档的星标状态", len(selIDs)))
				}, s.Height(25))
				wdButton("取消", false, func() {
					c.clearMultiSelect()
				}, s.Height(25))
			})
		})
	})
}

func (c *controller) renderDocListCard(
	hit wd.SearchHit,
	countsMemo *ui.Memo[docCountsState],
	dirCountsMemo *ui.Memo[dirCountsState],
	searching *ui.Memo[bool],
) {
	d := hit.Doc
	isSelected := func() bool { return c.selectedDocID.Get() == d.ID }
	isMultiSel := func() bool { return c.selectedDocIDs.Has(d.ID) }
	isExpanded := func() bool { return c.expandedVersionKey.Get() == d.ID }

	card := ui.Column().Style(
		s.Padding(10, 14), s.Gap(4), s.AlignSelf(s.Stretch),
		s.Cursor(s.CursorPointer),
		s.Dynamic(func() s.Attr {
			if isMultiSel() || isSelected() {
				return s.Of(s.Background(pal.selected), s.BorderWidth(0, 0, 1, 3), s.BorderColor(pal.accent))
			}
			return s.Of(s.Background(pal.canvas), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.Hover(s.Background(pal.subtle)))
		}),
	)
	if !d.CloudOnly {
		card.DragFrom(func() any { return c.docDragPayloadFor(d) })
	}
	card.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 0 {
			c.lastCardClickMods = ev.Mods
		}
	})
	card.OnClick(func() {
		c.handleDocCardClick(d, c.lastCardClickMods)
	})
	c.attachDocContextMenu(card, d)

	card.Children(func() {
		// Row 1: Checkbox (if multi-selecting) + Type Badge + Title + Star / Location tag
		ui.Row().Style(s.Gap(7), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			showMultiChk := ui.NewMemo(func() bool { return c.selectedDocIDs.Len() > 0 })
			ui.Show(showMultiChk, func() {
				ui.Row().Style(
					s.Width(15), s.Height(15), s.Radius(4),
					s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Dynamic(func() s.Attr {
						if isMultiSel() {
							return s.Of(s.Background(pal.accent), s.BorderWidth(1), s.BorderColor(pal.accent))
						}
						return s.Of(s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.borderStrong))
					}),
				).Children(func() {
					ui.Show(isMultiSel, func() {
						ui.Icon(lucide.Check()).Style(s.Width(10), s.Height(10), s.TextColor(pal.white))
					})
				})
			})

			fileDocBadge(d)
			ui.Text(d.Name).Style(
				s.FontSize(13), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"),
				s.Dynamic(func() s.Attr {
					if d.CloudOnly {
						return s.TextColor(pal.inkMuted)
					}
					if isSelected() || isMultiSel() {
						return s.TextColor(pal.accentText)
					}
					return s.TextColor(pal.inkPrimary)
				}),
			)
			if d.Starred {
				ui.Icon(lucide.Star()).Style(s.Width(12), s.Height(12), s.TextColor(pal.amber), s.NoShrink(true))
			}
			if hit.LocationTag != "" {
				ui.Show(searching, func() {
					ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(3), s.Background(pal.accentBg), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						ui.Text(hit.LocationTag).Style(s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(pal.accentText), s.NoWrap(true))
					})
				})
			}
		})

		// Row 2: Size · Time · Subdir chip · Cloud/OCR · Version Stack toggle
		ui.Row().Style(s.GapX(6), s.GapY(3), s.Wrap(true), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			meta := fmt.Sprintf("%s · %s", wd.FormatBytes(d.Size), formatShortTime(d.ModTime))
			ui.Text(meta).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))

			showSubdir := ui.NewMemo(func() bool {
				activeDir := c.activeDirRel.Get()
				if activeDir == "" || d.DirRel == "" || d.DirRel == activeDir {
					return false
				}
				dc := dirCountsMemo.Get()
				return !c.isEffectiveDirDirectOnly(activeDir, c.query.Get(), c.smartView.Get(), c.dirScopeOverride.Get(), dc.direct, dc.total)
			})
			ui.Show(showSubdir, func() {
				ui.Row().Style(
					s.Height(17), s.Padding(0, 5), s.Gap(3), s.Radius(3),
					s.Background(pal.subtle), s.Align(s.Center), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.hover)),
				).OnClick(func() {
					c.navigateToFolder(d.DirRel)
				}).Children(func() {
					ui.Icon(lucide.Folder()).Style(s.Width(10), s.Height(10), s.TextColor(pal.inkMuted))
					ui.Text(func() string {
						relSub := d.DirRel
						if cur := c.activeDirRel.Get(); cur != "" && strings.HasPrefix(relSub, cur+"/") {
							relSub = strings.TrimPrefix(relSub, cur+"/")
						}
						return clipText(relSub, 22)
					}).Style(s.FontSize(10), s.TextColor(pal.inkSecondary), s.NoWrap(true))
				})
			})

			if d.CloudOnly {
				ui.Text("☁ 仅云端").Style(s.FontSize(11), s.TextColor(pal.accent), s.NoWrap(true))
			} else if d.OCRIndexed {
				ui.Row().Style(s.Height(17), s.Padding(0, 5), s.Radius(3), s.Background(pal.accentBg), s.Align(s.Center)).Children(func() {
					ui.Text("OCR").Style(s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(pal.accentText), s.NoWrap(true))
				})
			}

			verLabelMemo := ui.NewMemo(func() string {
				cnt := countsMemo.Get()
				vc := cnt.ver[d.WorkspaceID+"::"+d.VersionGroupKey]
				sc := cnt.snap[d.ID]
				if vc <= 1 && sc <= 0 {
					return ""
				}
				if sc > 0 && vc <= 1 {
					return fmt.Sprintf("%d 份快照 ▾", sc)
				}
				return fmt.Sprintf("%d 个版本 ▾", vc)
			})
			hasVer := ui.NewMemo(func() bool { return verLabelMemo.Get() != "" })
			ui.Show(hasVer, func() {
				ui.Row().Style(
					s.Height(19), s.Padding(0, 6), s.Radius(4),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
					s.Align(s.Center), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.hover)),
				).OnClick(func() {
					if c.expandedVersionKey.Peek() == d.ID {
						c.expandedVersionKey.Set("")
					} else {
						c.expandedVersionKey.Set(d.ID)
					}
				}).Children(func() {
					ui.Text(verLabelMemo).Style(s.FontSize(11), s.TextColor(pal.inkSecondary), s.NoWrap(true))
				})
			})
		})

		// Row 3: Tags
		if len(d.Tags) > 0 {
			ui.Row().Style(s.Gap(4), s.Wrap(true)).Children(func() {
				for _, tg := range d.Tags {
					ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(3), s.Background(pal.subtle), s.Align(s.Center)).Children(func() {
						ui.Text("#"+tg).Style(s.FontSize(11), s.TextColor(pal.inkSecondary), s.NoWrap(true))
					})
				}
			})
		}

		// Row 4: Excerpt / Highlighted Search Snippet
		if snip := strings.TrimSpace(hit.Snippet); snip != "" {
			if len(hit.Highlights) > 0 {
				ui.Show(searching, func() {
					renderHighlightedSnippet(snip, hit.Highlights)
				}, func() {
					ui.Text(clipText(snip, 80)).Style(s.FontSize(12), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
				})
			} else {
				ui.Text(clipText(snip, 80)).Style(s.FontSize(12), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
			}
		}

		// Optional Inline Expanded Version Stack + AI Overwrite Snapshots
		ui.Show(isExpanded, func() {
			c.renderInlineVersionStack(d.ID)
		})
	})
}

func (c *controller) renderInlineVersionStack(docID string) {
	versionsMemo := ui.NewMemoFunc(func() []wd.Document {
		_ = c.svcRev.Get()
		return c.deps.Service.VersionMembers(docID)
	}, nil)
	snapsMemo := ui.NewMemoFunc(func() []wd.OverwriteSnapshot {
		_ = c.svcRev.Get()
		snaps := c.deps.Service.SnapshotsForDoc(docID)
		if len(snaps) > 3 {
			return snaps[:3]
		}
		return snaps
	}, nil)

	ui.Column().Style(
		s.Margin(4, 0, 0, 0), s.Padding(6, 8), s.Gap(4), s.Radius(5),
		s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
		s.AlignSelf(s.Stretch),
	).Children(func() {
		ui.Dynamic(func() {
			versions := versionsMemo.Get()
			for vIdx, vm := range versions {
				vm := vm
				lbl := vm.VersionLabel
				if lbl == "" {
					lbl = vm.Name
				}
				isCur := func() bool { return c.selectedDocID.Get() == vm.ID }
				ui.Row().Style(
					s.Height(24), s.Padding(0, 6), s.Radius(4), s.Gap(6),
					s.Align(s.Center), s.AlignSelf(s.Stretch), s.Cursor(s.CursorPointer),
					s.Dynamic(func() s.Attr {
						if isCur() {
							return s.Background(pal.subtle)
						}
						return s.Hover(s.Background(pal.chrome))
					}),
				).OnClick(func() {
					c.openDocInTab(vm.ID)
				}).Children(func() {
					ui.Text(fmt.Sprintf("%s · %s", lbl, formatShortTime(vm.ModTime))).
						Style(s.FontSize(11), s.TextColor(pal.inkPrimary), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
					if vIdx == 0 {
						ui.Row().Style(s.Height(16), s.Padding(0, 5), s.Radius(3), s.Background(pal.accent), s.Align(s.Center)).Children(func() {
							ui.Text("当前").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.white), s.NoWrap(true))
						})
					}
				})
			}
		})
		ui.For(snapsMemo, func(snap wd.OverwriteSnapshot) string { return snap.ID }, func(snap wd.OverwriteSnapshot) {
			ui.Row().Style(
				s.Height(24), s.Padding(0, 6), s.Radius(4), s.Gap(6),
				s.Align(s.Center), s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Text(fmt.Sprintf("AI 覆盖前快照 · %s", formatShortTime(snap.CreatedAt))).
					Style(s.FontSize(11), s.TextColor(pal.inkSecondary), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
				ui.Row().Style(
					s.Padding(2, 6), s.Radius(3), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.accentBg)),
				).OnClick(func() {
					if _, err := c.deps.Service.RollbackSnapshot(snap.ID); err != nil {
						c.showToast("回滚失败：" + err.Error())
					} else {
						c.showToast("已恢复覆盖前快照 #" + snap.ID)
					}
				}).Children(func() {
					ui.Text("回滚").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.accentText), s.NoWrap(true))
				})
			})
		})
	})
}

func (c *controller) hasInlineTextPrompt() bool {
	return c.createMode.Peek() != "" ||
		c.renameDocID.Peek() != "" ||
		c.moveModalOpen.Peek() ||
		c.shareModalOpen.Peek() ||
		c.addDictOpen.Peek() ||
		c.modelScanModalOpen.Peek() ||
		c.sniffModalOpen.Peek() ||
		c.tagInputOpen.Peek() ||
		c.noteEditOpen.Peek() ||
		c.treeFilterOpen.Peek() ||
		c.cmdPalette.Open.Peek()
}

func (c *controller) stepDocSelection(delta int) {
	if len(c.lastHits) == 0 {
		return
	}
	curID := c.selectedDocID.Peek()
	curIdx := -1
	for i := range c.lastHits {
		if c.lastHits[i].Doc.ID == curID {
			curIdx = i
			break
		}
	}
	nextIdx := curIdx + delta
	if nextIdx < 0 {
		nextIdx = 0
	}
	if nextIdx >= len(c.lastHits) {
		nextIdx = len(c.lastHits) - 1
	}
	nextID := c.lastHits[nextIdx].Doc.ID
	if nextID != curID {
		c.openDocInTab(nextID)
	}
}

// filterFolderTreeNodes returns roots unchanged when query is empty, or clones matching
// subtrees preserving ancestor hierarchy when query is non-empty.
func filterFolderTreeNodes(roots []*wd.FolderNode, query string) []*wd.FolderNode {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return roots
	}
	var filter func(nodes []*wd.FolderNode) []*wd.FolderNode
	filter = func(nodes []*wd.FolderNode) []*wd.FolderNode {
		var out []*wd.FolderNode
		for _, n := range nodes {
			selfHit := strings.Contains(strings.ToLower(n.DisplayName), q) || strings.Contains(strings.ToLower(n.RelPath), q)
			kids := filter(n.Children)
			if selfHit || len(kids) > 0 {
				cp := *n
				if len(kids) > 0 {
					cp.Children = kids
				} else if selfHit {
					cp.Children = nil
				}
				out = append(out, &cp)
			}
		}
		return out
	}
	return filter(roots)
}

func renderHighlightedSnippet(snippet string, terms []string) {
	// Rune-safe case-insensitive search so Unicode case-folding length differences never panic.
	runes := []rune(snippet)
	lowerRunes := make([]rune, len(runes))
	for i, r := range runes {
		if lr := []rune(strings.ToLower(string(r))); len(lr) > 0 {
			lowerRunes[i] = lr[0]
		} else {
			lowerRunes[i] = r
		}
	}
	bestIdx := -1
	bestLen := 0
	for _, t := range terms {
		tRunes := []rune(strings.ToLower(t))
		if len(tRunes) == 0 || len(tRunes) > len(lowerRunes) {
			continue
		}
		for i := 0; i <= len(lowerRunes)-len(tRunes); i++ {
			ok := true
			for j := range tRunes {
				if lowerRunes[i+j] != tRunes[j] {
					ok = false
					break
				}
			}
			if ok {
				if bestIdx < 0 || i < bestIdx {
					bestIdx = i
					bestLen = len(tRunes)
				}
				break
			}
		}
	}
	if bestIdx < 0 || bestLen <= 0 || bestIdx+bestLen > len(runes) {
		ui.Text(clipText(snippet, 88)).Style(s.FontSize(12), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
		return
	}
	before := string(runes[:bestIdx])
	match := string(runes[bestIdx : bestIdx+bestLen])
	after := string(runes[bestIdx+bestLen:])
	ui.Row().Style(s.Gap(0), s.Wrap(true), s.Align(s.Center)).Children(func() {
		if before != "" {
			ui.Text(clipText(before, 32)).Style(s.FontSize(12), s.TextColor(pal.inkSecondary))
		}
		ui.Row().Style(s.Padding(0, 3), s.Radius(2), s.Background(pal.searchHitBg)).Children(func() {
			ui.Text(match).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
		})
		if after != "" {
			ui.Text(clipText(after, 44)).Style(s.FontSize(12), s.TextColor(pal.inkSecondary))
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

func clipText(str string, maxRunes int) string {
	if utf8.RuneCountInString(str) <= maxRunes {
		return str
	}
	r := []rune(str)
	return string(r[:maxRunes]) + "…"
}
