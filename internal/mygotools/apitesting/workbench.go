package apitestingui

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"fancun/internal/apitesting"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/syntax"
)

const (
	sidebarTabCollections = iota
	sidebarTabHistory
)

const (
	editorTabParams = iota
	editorTabHeaders
	editorTabBody
	editorTabAuth
	editorTabAssertions
	editorTabEnv
	editorTabSettings
	editorTabGitIO
)

const (
	respTabBody = iota
	respTabHeaders
	respTabTiming
	respTabSent
	respTabAssertions
	respTabSSE
	respTabRunner
)

// Deps supplies the backend API testing service and optional clipboard helper.
type Deps struct {
	API      *apitesting.Service
	CopyText func(string) bool
}

type workbench struct {
	deps   Deps
	toasts mygoui.ToastQueue

	mu                sync.Mutex
	noUIMu            sync.Mutex
	win               *mygo.Window
	ctx               *ui.Context
	closed            bool
	status            apitesting.Status
	draft             *apitesting.Collection
	activeCollection  string
	activeRequest     string
	activeEnv         string
	dirty             bool
	runningReq        bool
	activeRunID       string
	runningCollection bool
	batchCancel       context.CancelFunc
	gitBusy           bool
	ioBusy            bool
	responses         map[string]apitesting.RunResult
	sseHistory        map[string][]sseEventItem
	runnerResult      *apitesting.CollectionRunResult
	gitStatus         *apitesting.GitStatus

	// Native file/folder dialog hooks (overridable in tests)
	pickOpenFile func(opts mygo.OpenDialogOptions) ([]string, error)
	pickSaveFile func(opts mygo.SaveDialogOptions) (string, error)

	// Layout & Navigation Signals
	sidebarWidthSig   *ui.Signal[float32]
	editorSplitPctSig *ui.Signal[float32]
	sidebarTabSig     *ui.Signal[int]
	editorTabSig      *ui.Signal[int]
	respTabSig        *ui.Signal[int]

	// Collection / Tree / History Signals
	collectionsSig       *ui.Signal[[]apitesting.Collection]
	activeCollectionSig  *ui.Signal[string]
	colSelectIDSig       *ui.Signal[string]
	activeRequestSig     *ui.Signal[string]
	activeEnvSig         *ui.Signal[string]
	draftRequestsSig     *ui.Signal[[]apitesting.Request]
	draftEnvsSig         *ui.Signal[[]apitesting.Environment]
	dirtySig             *ui.Signal[bool]
	filterQuerySig       *ui.Signal[string]
	treeExpandedSet      *ui.Set[string]
	treeSelectedKeySig   *ui.Signal[string]
	historySig           *ui.Signal[[]apitesting.HistoryEntry]
	historyFilterSig     *ui.Signal[string]
	selectedHistoryIDSig *ui.Signal[string]

	// Active Request Editor Signals
	methodSig                 *ui.Signal[string]
	urlSig                    *ui.Signal[string]
	reqNameSig                *ui.Signal[string]
	reqFolderSig              *ui.Signal[string]
	bodyModeSig               *ui.Signal[string]
	paramsRowsSig             *ui.Signal[[]*paramRowState]
	paramsBulkSig             *ui.Signal[bool]
	paramsTextSig             *ui.Signal[string]
	headersRowsSig            *ui.Signal[[]*kvRowState]
	headersBulkSig            *ui.Signal[bool]
	headersTextSig            *ui.Signal[string]
	formFieldsRowsSig         *ui.Signal[[]*formFieldRowState]
	authTypeSig               *ui.Signal[string]
	authTokenSig              *ui.Signal[string]
	authUserSig               *ui.Signal[string]
	authPassSig               *ui.Signal[string]
	authKeySig                *ui.Signal[string]
	authValSig                *ui.Signal[string]
	authInSig                 *ui.Signal[string]
	assertionsRowsSig         *ui.Signal[[]*assertionRowState]
	assertionsBulkSig         *ui.Signal[bool]
	assertionsTextSig         *ui.Signal[string]
	extractsRowsSig           *ui.Signal[[]*extractRowState]
	extractsBulkSig           *ui.Signal[bool]
	extractsTextSig           *ui.Signal[string]
	settingsTimeoutSig        *ui.Signal[string]
	settingsFollowRedirectSig *ui.Signal[bool]
	settingsInsecureSig       *ui.Signal[bool]
	notesSig                  *ui.Signal[string]
	assertSplitPctSig         *ui.Signal[float32]

	// Environment & Variables Signals
	envNameSig      *ui.Signal[string]
	envVarRowsSig   *ui.Signal[[]*varRowState]
	envVarsBulkSig  *ui.Signal[bool]
	envVarsTextSig  *ui.Signal[string]
	colVarRowsSig   *ui.Signal[[]*varRowState]
	colVarsBulkSig  *ui.Signal[bool]
	colVarsTextSig  *ui.Signal[string]
	varsSplitPctSig *ui.Signal[float32]

	// Collection Settings Modal Signals
	colSettingsOpenSig *ui.Signal[bool]
	colSettingsNameSig *ui.Signal[string]
	colAuthTypeSig     *ui.Signal[string]
	colAuthTokenSig    *ui.Signal[string]
	colAuthUserSig     *ui.Signal[string]
	colAuthPassSig     *ui.Signal[string]
	colAuthKeySig      *ui.Signal[string]
	colAuthValSig      *ui.Signal[string]
	colAuthInSig       *ui.Signal[string]
	colHeadersRowsSig  *ui.Signal[[]*kvRowState]

	// Unsaved Warning & cURL Import Modals
	unsavedDialogOpenSig   *ui.Signal[bool]
	pendingCollectionIDSig *ui.Signal[string]
	curlDialogOpenSig      *ui.Signal[bool]
	curlInputSig           *ui.Signal[string]
	curlErrorSig           *ui.Signal[string]

	// Git & IO Signals
	gitRepoPathSig *ui.Signal[string]
	gitRemoteSig   *ui.Signal[string]
	gitCommitMsgSig *ui.Signal[string]
	gitStatusSig   *ui.Signal[*apitesting.GitStatus]
	gitBusySig     *ui.Signal[bool]
	importPathSig  *ui.Signal[string]
	exportPathSig  *ui.Signal[string]
	ioBusySig      *ui.Signal[bool]

	// Execution / Response / SSE Signals
	runningReqSig          *ui.Signal[bool]
	runningCollectionSig   *ui.Signal[bool]
	activeRespSig          *ui.Signal[*apitesting.RunResult]
	respImageSig           *ui.Signal[ui.ImageSource]
	respSVGPreviewSig      *ui.Signal[bool]
	runnerResultSig        *ui.Signal[*apitesting.CollectionRunResult]
	selectedRunnerReqIDSig *ui.Signal[string]
	sseEventsSig           *ui.Signal[[]sseEventItem]
	sseRawModeSig          *ui.Signal[bool]
	sseChronologicalSig    *ui.Signal[bool]
	sseHidePingSig         *ui.Signal[bool]
	sseExpandedSet         *ui.Set[int]

	// Native mygo 1.0 code editors
	reqBodyBuf     *editor.Buffer
	reqBodyState   *editor.State
	reqBodyOffEdit func()
	reqBodySyncing bool

	gqlVarsBuf     *editor.Buffer
	gqlVarsState   *editor.State
	gqlVarsOffEdit func()
	gqlVarsSyncing bool

	respBodyBuf   *editor.Buffer
	respBodyState *editor.State

	sseRawBuf   *editor.Buffer
	sseRawState *editor.State
}

// NewView constructs the retained mygo 1.0 API Testing workbench view and lifecycle hooks.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	wb := newWorkbench(deps)
	content = ui.View(wb.render)

	bindWindow = func(win *mygo.Window) {
		wb.mu.Lock()
		if !wb.closed {
			wb.win = win
		}
		wb.mu.Unlock()
		mygoui.Invalidate(win)
	}

	refresh = func() {
		wb.mu.Lock()
		closed := wb.closed
		dirty := wb.dirty
		wb.mu.Unlock()
		if closed || dirty {
			return
		}
		wb.postUI(func() {
			wb.loadInitialStateUI()
		})
	}

	cleanup = func() {
		wb.dispose()
	}

	return content, bindWindow, refresh, cleanup
}

func newWorkbench(deps Deps) *workbench {
	reqBodyBuf := editor.NewBuffer("")
	reqBodyState := &editor.State{
		Buffer:          reqBodyBuf,
		Font:            editor.Font{Family: mygoui.MonoFont, Size: 12.5},
		LineHeight:      1.5,
		LineNumbers:     editor.LineNumbersOn,
		GutterDigits:    3,
		SoftWrap:        true,
		KeepFoldMarkers: true,
		BracketColors:   true,
		NoScrollPastEnd: true,
		Placeholder:     "输入请求体内容...",
		Label:           "请求体编辑器",
	}

	gqlVarsBuf := editor.NewBuffer("")
	gqlVarsBuf.SetLanguage(syntax.LanguageNamed("json"))
	gqlVarsState := &editor.State{
		Buffer:          gqlVarsBuf,
		Font:            editor.Font{Family: mygoui.MonoFont, Size: 12},
		LineHeight:      1.45,
		LineNumbers:     editor.LineNumbersOn,
		GutterDigits:    2,
		SoftWrap:        true,
		BracketColors:   true,
		NoScrollPastEnd: true,
		Placeholder:     "{\n  \"id\": \"1\"\n}",
		Label:           "GraphQL 变量编辑器",
	}

	respBodyBuf := editor.NewBuffer("")
	respBodyState := &editor.State{
		Buffer:          respBodyBuf,
		Font:            editor.Font{Family: mygoui.MonoFont, Size: 12.5},
		LineHeight:      1.5,
		LineNumbers:     editor.LineNumbersOn,
		GutterDigits:    3,
		ReadOnly:        true,
		SoftWrap:        true,
		KeepFoldMarkers: true,
		BracketColors:   true,
		NoScrollPastEnd: true,
		Placeholder:     "发送请求后将在此显示响应正文...",
		Label:           "响应正文",
	}

	sseRawBuf := editor.NewBuffer("")
	sseRawState := &editor.State{
		Buffer:          sseRawBuf,
		Font:            editor.Font{Family: mygoui.MonoFont, Size: 12},
		LineHeight:      1.45,
		LineNumbers:     editor.LineNumbersOn,
		GutterDigits:    3,
		ReadOnly:        true,
		SoftWrap:        true,
		NoScrollPastEnd: true,
		Placeholder:     "等待 SSE 原始数据流...",
		Label:           "SSE 原始流",
	}

	w := &workbench{
		deps:         deps,
		responses:    make(map[string]apitesting.RunResult),
		sseHistory:   make(map[string][]sseEventItem),
		pickOpenFile: mygo.Dialog.Open,
		pickSaveFile: mygo.Dialog.Save,

		sidebarWidthSig:   ui.NewSignal[float32](268),
		editorSplitPctSig: ui.NewSignal[float32](48),
		sidebarTabSig:     ui.NewSignal(sidebarTabCollections),
		editorTabSig:      ui.NewSignal(editorTabParams),
		respTabSig:        ui.NewSignal(respTabBody),

		collectionsSig:       ui.NewSignalFunc([]apitesting.Collection(nil), nil),
		activeCollectionSig:  ui.NewSignal(""),
		colSelectIDSig:       ui.NewSignal(""),
		activeRequestSig:     ui.NewSignal(""),
		activeEnvSig:         ui.NewSignal(""),
		draftRequestsSig:     ui.NewSignalFunc([]apitesting.Request(nil), nil),
		draftEnvsSig:         ui.NewSignalFunc([]apitesting.Environment(nil), nil),
		dirtySig:             ui.NewSignal(false),
		filterQuerySig:       ui.NewSignal(""),
		treeExpandedSet:      ui.NewSet[string](),
		treeSelectedKeySig:   ui.NewSignal(""),
		historySig:           ui.NewSignalFunc([]apitesting.HistoryEntry(nil), nil),
		historyFilterSig:     ui.NewSignal(""),
		selectedHistoryIDSig: ui.NewSignal(""),

		methodSig:                 ui.NewSignal("GET"),
		urlSig:                    ui.NewSignal(""),
		reqNameSig:                ui.NewSignal(""),
		reqFolderSig:              ui.NewSignal(""),
		bodyModeSig:               ui.NewSignal("none"),
		paramsRowsSig:             ui.NewSignalFunc([]*paramRowState(nil), nil),
		paramsBulkSig:             ui.NewSignal(false),
		paramsTextSig:             ui.NewSignal(""),
		headersRowsSig:            ui.NewSignalFunc([]*kvRowState(nil), nil),
		headersBulkSig:            ui.NewSignal(false),
		headersTextSig:            ui.NewSignal(""),
		formFieldsRowsSig:         ui.NewSignalFunc([]*formFieldRowState(nil), nil),
		authTypeSig:               ui.NewSignal("none"),
		authTokenSig:              ui.NewSignal(""),
		authUserSig:               ui.NewSignal(""),
		authPassSig:               ui.NewSignal(""),
		authKeySig:                ui.NewSignal(""),
		authValSig:                ui.NewSignal(""),
		authInSig:                 ui.NewSignal("header"),
		assertionsRowsSig:         ui.NewSignalFunc([]*assertionRowState(nil), nil),
		assertionsBulkSig:         ui.NewSignal(false),
		assertionsTextSig:         ui.NewSignal(""),
		extractsRowsSig:           ui.NewSignalFunc([]*extractRowState(nil), nil),
		extractsBulkSig:           ui.NewSignal(false),
		extractsTextSig:           ui.NewSignal(""),
		settingsTimeoutSig:        ui.NewSignal("30"),
		settingsFollowRedirectSig: ui.NewSignal(true),
		settingsInsecureSig:       ui.NewSignal(false),
		notesSig:                  ui.NewSignal(""),
		assertSplitPctSig:         ui.NewSignal[float32](56),

		envNameSig:      ui.NewSignal(""),
		envVarRowsSig:   ui.NewSignalFunc([]*varRowState(nil), nil),
		envVarsBulkSig:  ui.NewSignal(false),
		envVarsTextSig:  ui.NewSignal(""),
		colVarRowsSig:   ui.NewSignalFunc([]*varRowState(nil), nil),
		colVarsBulkSig:  ui.NewSignal(false),
		colVarsTextSig:  ui.NewSignal(""),
		varsSplitPctSig: ui.NewSignal[float32](52),

		colSettingsOpenSig: ui.NewSignal(false),
		colSettingsNameSig: ui.NewSignal(""),
		colAuthTypeSig:     ui.NewSignal("none"),
		colAuthTokenSig:    ui.NewSignal(""),
		colAuthUserSig:     ui.NewSignal(""),
		colAuthPassSig:     ui.NewSignal(""),
		colAuthKeySig:      ui.NewSignal(""),
		colAuthValSig:      ui.NewSignal(""),
		colAuthInSig:       ui.NewSignal("header"),
		colHeadersRowsSig:  ui.NewSignalFunc([]*kvRowState(nil), nil),

		unsavedDialogOpenSig:   ui.NewSignal(false),
		pendingCollectionIDSig: ui.NewSignal(""),
		curlDialogOpenSig:      ui.NewSignal(false),
		curlInputSig:           ui.NewSignal(""),
		curlErrorSig:           ui.NewSignal(""),

		gitRepoPathSig:  ui.NewSignal(""),
		gitRemoteSig:    ui.NewSignal(""),
		gitCommitMsgSig: ui.NewSignal(""),
		gitStatusSig:    ui.NewSignalFunc[*apitesting.GitStatus](nil, nil),
		gitBusySig:      ui.NewSignal(false),
		importPathSig:   ui.NewSignal(""),
		exportPathSig:   ui.NewSignal(""),
		ioBusySig:       ui.NewSignal(false),

		runningReqSig:          ui.NewSignal(false),
		runningCollectionSig:   ui.NewSignal(false),
		activeRespSig:          ui.NewSignalFunc[*apitesting.RunResult](nil, nil),
		respImageSig:           ui.NewSignalFunc[ui.ImageSource](nil, nil),
		respSVGPreviewSig:      ui.NewSignal(false),
		runnerResultSig:        ui.NewSignalFunc[*apitesting.CollectionRunResult](nil, nil),
		selectedRunnerReqIDSig: ui.NewSignal(""),
		sseEventsSig:           ui.NewSignalFunc([]sseEventItem(nil), nil),
		sseRawModeSig:          ui.NewSignal(false),
		sseChronologicalSig:    ui.NewSignal(false),
		sseHidePingSig:         ui.NewSignal(false),
		sseExpandedSet:         ui.NewSet[int](),

		reqBodyBuf:    reqBodyBuf,
		reqBodyState:  reqBodyState,
		gqlVarsBuf:    gqlVarsBuf,
		gqlVarsState:  gqlVarsState,
		respBodyBuf:   respBodyBuf,
		respBodyState: respBodyState,
		sseRawBuf:     sseRawBuf,
		sseRawState:   sseRawState,
	}

	w.reqBodyOffEdit = reqBodyBuf.OnEdit(func(_, next editor.Snapshot, _ []editor.Change) {
		w.mu.Lock()
		syncing := w.reqBodySyncing
		w.mu.Unlock()
		if syncing {
			return
		}
		text := next.String()
		w.postUI(func() {
			w.mutateActiveRequestUI(func(req *apitesting.Request) {
				req.Body = text
			}, false)
		})
	})

	w.gqlVarsOffEdit = gqlVarsBuf.OnEdit(func(_, next editor.Snapshot, _ []editor.Change) {
		w.mu.Lock()
		syncing := w.gqlVarsSyncing
		w.mu.Unlock()
		if syncing {
			return
		}
		text := next.String()
		w.postUI(func() {
			w.mutateActiveRequestUI(func(req *apitesting.Request) {
				req.GraphQLVariables = text
			}, false)
		})
	})

	w.loadInitialStateUI()
	return w
}

func (w *workbench) dispose() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	runID := w.activeRunID
	w.activeRunID = ""
	w.runningReq = false
	batchCancel := w.batchCancel
	w.batchCancel = nil
	w.runningCollection = false
	w.win = nil
	w.ctx = nil
	api := w.deps.API
	offReq := w.reqBodyOffEdit
	w.reqBodyOffEdit = nil
	offGQL := w.gqlVarsOffEdit
	w.gqlVarsOffEdit = nil
	w.mu.Unlock()

	if offReq != nil {
		offReq()
	}
	if offGQL != nil {
		offGQL()
	}
	if batchCancel != nil {
		batchCancel()
	}
	if runID != "" && api != nil {
		go api.StopRun(runID)
	}
}

func (w *workbench) window() *mygo.Window {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	return w.win
}

func (w *workbench) postUI(fn func()) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	ctx := w.ctx
	w.mu.Unlock()
	if ctx != nil {
		ctx.Post(fn)
		return
	}
	w.noUIMu.Lock()
	fn()
	w.noUIMu.Unlock()
}

func (w *workbench) notifyInfo(msg string)    { w.toasts.Info(w.window(), msg) }
func (w *workbench) notifySuccess(msg string) { w.toasts.Success(w.window(), msg) }
func (w *workbench) notifyWarning(msg string) { w.toasts.Warning(w.window(), msg) }
func (w *workbench) notifyError(msg string)   { w.toasts.Error(w.window(), msg) }

// --- State Loading & Signal Synchronization ---

func (w *workbench) loadInitialStateUI() {
	if w.deps.API == nil {
		w.notifyError("API 测试服务未初始化")
		return
	}
	st := w.deps.API.Status()
	w.applyServiceStatusUI(st, st.ActiveCollectionID, "", "")
	w.reloadHistoryUI()
	if st.LastLoadError != "" {
		w.notifyError("加载警告：" + st.LastLoadError)
	}
}

func (w *workbench) reloadHistoryUI() {
	if w.deps.API == nil {
		w.historySig.Set(nil)
		return
	}
	items := w.deps.API.ListHistory(100)
	w.historySig.Set(items)
}

func (w *workbench) applyServiceStatusUI(st apitesting.Status, preferColID, preferReqID, preferEnvID string) {
	var target *apitesting.Collection
	for i := range st.Collections {
		if preferColID != "" && st.Collections[i].ID == preferColID {
			copied := cloneCollection(st.Collections[i])
			target = &copied
			break
		}
	}
	if target == nil {
		for i := range st.Collections {
			if st.Collections[i].ID == st.ActiveCollectionID {
				copied := cloneCollection(st.Collections[i])
				target = &copied
				break
			}
		}
	}
	if target == nil && len(st.Collections) > 0 {
		copied := cloneCollection(st.Collections[0])
		target = &copied
	}

	var activeColID, activeReqID, activeEnvID string
	if target != nil {
		activeColID = target.ID
		activeReqID = resolveRequestID(target, preferReqID)
		target.ActiveRequestID = activeReqID
		activeEnvID = resolveEnvironmentID(target, preferEnvID)
		target.ActiveEnvironmentID = activeEnvID
	}

	w.mu.Lock()
	w.status = st
	w.draft = target
	w.activeCollection = activeColID
	w.activeRequest = activeReqID
	w.activeEnv = activeEnvID
	w.dirty = false
	w.gitStatus = nil
	hasGit := target != nil && strings.TrimSpace(target.Git.Path) != ""
	w.mu.Unlock()

	w.collectionsSig.Set(append([]apitesting.Collection(nil), st.Collections...))
	w.activeCollectionSig.Set(activeColID)
	w.colSelectIDSig.Set(activeColID)
	w.activeRequestSig.Set(activeReqID)
	w.treeSelectedKeySig.Set(activeReqID)
	w.activeEnvSig.Set(activeEnvID)
	w.dirtySig.Set(false)
	w.gitStatusSig.Set(nil)

	w.syncDraftSignalsUI(target, activeReqID, activeEnvID)
	w.syncActiveResponseForRequestUI(activeReqID)

	if hasGit {
		w.refreshGitStatus()
	}
}

func (w *workbench) syncDraftSignalsUI(col *apitesting.Collection, activeReqID, activeEnvID string) {
	if col == nil {
		w.draftRequestsSig.Set(nil)
		w.draftEnvsSig.Set(nil)
		w.gitRepoPathSig.Set("")
		w.gitRemoteSig.Set("")
		w.colVarRowsSig.Set(nil)
		w.colVarsTextSig.Set("")
		w.envNameSig.Set("")
		w.envVarRowsSig.Set(nil)
		w.envVarsTextSig.Set("")
		w.loadCollectionSettingsSignalsUI(nil)
		w.loadRequestIntoSignalsUI(nil)
		return
	}

	reqsCopy := make([]apitesting.Request, len(col.Requests))
	for i, r := range col.Requests {
		reqsCopy[i] = cloneRequest(r)
	}
	w.draftRequestsSig.Set(reqsCopy)
	_, folderKeys := buildRequestTree(reqsCopy, "")
	for _, fk := range folderKeys {
		w.treeExpandedSet.Add(fk)
	}

	envsCopy := make([]apitesting.Environment, len(col.Environments))
	copy(envsCopy, col.Environments)
	w.draftEnvsSig.Set(envsCopy)

	w.gitRepoPathSig.Set(col.Git.Path)
	w.gitRemoteSig.Set(col.Git.Remote)
	w.colVarRowsSig.Set(variablesToRowStates(col.Variables))
	w.colVarsTextSig.Set(FormatVariablesText(col.Variables))
	w.loadCollectionSettingsSignalsUI(col)
	w.syncEnvSignalsUI(col, activeEnvID)

	var activeReq *apitesting.Request
	for i := range col.Requests {
		if col.Requests[i].ID == activeReqID {
			r := cloneRequest(col.Requests[i])
			activeReq = &r
			break
		}
	}
	w.loadRequestIntoSignalsUI(activeReq)
}

func (w *workbench) syncEnvSignalsUI(col *apitesting.Collection, envID string) {
	if col == nil {
		w.envNameSig.Set("")
		w.envVarRowsSig.Set(nil)
		w.envVarsTextSig.Set("")
		return
	}
	for i := range col.Environments {
		if col.Environments[i].ID == envID {
			w.envNameSig.Set(col.Environments[i].Name)
			w.envVarRowsSig.Set(variablesToRowStates(col.Environments[i].Variables))
			w.envVarsTextSig.Set(FormatVariablesText(col.Environments[i].Variables))
			return
		}
	}
	w.envNameSig.Set("")
	w.envVarRowsSig.Set(nil)
	w.envVarsTextSig.Set("")
}

func (w *workbench) loadCollectionSettingsSignalsUI(col *apitesting.Collection) {
	if col == nil {
		w.colSettingsNameSig.Set("")
		w.colAuthTypeSig.Set("none")
		w.colAuthTokenSig.Set("")
		w.colAuthUserSig.Set("")
		w.colAuthPassSig.Set("")
		w.colAuthKeySig.Set("")
		w.colAuthValSig.Set("")
		w.colAuthInSig.Set("header")
		w.colHeadersRowsSig.Set(nil)
		return
	}
	w.colSettingsNameSig.Set(col.Name)
	if col.Auth != nil {
		at := normalizeAuthType(col.Auth.Type)
		if at == "inherit" {
			at = "none"
		}
		w.colAuthTypeSig.Set(at)
		w.colAuthTokenSig.Set(col.Auth.Token)
		w.colAuthUserSig.Set(col.Auth.Username)
		w.colAuthPassSig.Set(col.Auth.Password)
		w.colAuthKeySig.Set(col.Auth.Key)
		w.colAuthValSig.Set(col.Auth.Value)
		w.colAuthInSig.Set(normalizeAPIKeyIn(col.Auth.In))
	} else {
		w.colAuthTypeSig.Set("none")
		w.colAuthTokenSig.Set("")
		w.colAuthUserSig.Set("")
		w.colAuthPassSig.Set("")
		w.colAuthKeySig.Set("")
		w.colAuthValSig.Set("")
		w.colAuthInSig.Set("header")
	}
	w.colHeadersRowsSig.Set(headersToRowStates(col.Headers))
}

func (w *workbench) loadRequestIntoSignalsUI(req *apitesting.Request) {
	if req == nil {
		w.methodSig.Set("GET")
		w.urlSig.Set("")
		w.reqNameSig.Set("")
		w.reqFolderSig.Set("")
		w.bodyModeSig.Set("none")
		w.paramsRowsSig.Set(nil)
		w.paramsTextSig.Set("")
		w.headersRowsSig.Set(nil)
		w.headersTextSig.Set("")
		w.formFieldsRowsSig.Set(nil)
		w.authTypeSig.Set("none")
		w.authTokenSig.Set("")
		w.authUserSig.Set("")
		w.authPassSig.Set("")
		w.authKeySig.Set("")
		w.authValSig.Set("")
		w.authInSig.Set("header")
		w.assertionsRowsSig.Set(nil)
		w.assertionsTextSig.Set("")
		w.extractsRowsSig.Set(nil)
		w.extractsTextSig.Set("")
		w.settingsTimeoutSig.Set("30")
		w.settingsFollowRedirectSig.Set(true)
		w.settingsInsecureSig.Set(false)
		w.notesSig.Set("")
		w.resetReqEditorsUI("", "", "none")
		return
	}

	mode := normalizeBodyMode(req.BodyType)
	w.methodSig.Set(normalizeMethod(req.Method))
	w.urlSig.Set(req.URL)
	w.reqNameSig.Set(req.Name)
	w.reqFolderSig.Set(req.Folder)
	w.bodyModeSig.Set(mode)
	w.paramsRowsSig.Set(paramsToRowStates(req.Params))
	w.paramsTextSig.Set(FormatParamsText(req.Params))
	w.headersRowsSig.Set(headersToRowStates(req.Headers))
	w.headersTextSig.Set(FormatHeadersText(req.Headers))
	w.formFieldsRowsSig.Set(formFieldsToRowStates(req.FormFields))

	if req.Auth != nil {
		w.authTypeSig.Set(normalizeAuthType(req.Auth.Type))
		w.authTokenSig.Set(req.Auth.Token)
		w.authUserSig.Set(req.Auth.Username)
		w.authPassSig.Set(req.Auth.Password)
		w.authKeySig.Set(req.Auth.Key)
		w.authValSig.Set(req.Auth.Value)
		w.authInSig.Set(normalizeAPIKeyIn(req.Auth.In))
	} else {
		w.authTypeSig.Set("none")
		w.authTokenSig.Set("")
		w.authUserSig.Set("")
		w.authPassSig.Set("")
		w.authKeySig.Set("")
		w.authValSig.Set("")
		w.authInSig.Set("header")
	}

	w.assertionsRowsSig.Set(assertionsToRowStates(req.Assertions))
	w.assertionsTextSig.Set(FormatAssertionsText(req.Assertions))
	w.extractsRowsSig.Set(extractsToRowStates(req.Vars))
	w.extractsTextSig.Set(FormatVarExtractsText(req.Vars))

	timeoutSec := 30
	follow := true
	insecure := false
	if req.Settings != nil {
		if req.Settings.TimeoutSeconds > 0 {
			timeoutSec = req.Settings.TimeoutSeconds
		}
		if req.Settings.FollowRedirects != nil {
			follow = *req.Settings.FollowRedirects
		}
		insecure = req.Settings.InsecureSkipVerify
	}
	w.settingsTimeoutSig.Set(strconv.Itoa(timeoutSec))
	w.settingsFollowRedirectSig.Set(follow)
	w.settingsInsecureSig.Set(insecure)
	w.notesSig.Set(req.Notes)

	w.resetReqEditorsUI(req.Body, req.GraphQLVariables, mode)
}

func (w *workbench) resetReqEditorsUI(body, gqlVars, mode string) {
	w.mu.Lock()
	w.reqBodySyncing = true
	w.gqlVarsSyncing = true
	w.mu.Unlock()

	w.reqBodyBuf.SetLanguage(syntaxLanguageForBodyMode(mode))
	w.reqBodyBuf.Reset(body)
	w.reqBodyState.Refresh()

	w.gqlVarsBuf.Reset(gqlVars)
	w.gqlVarsState.Refresh()

	w.mu.Lock()
	w.reqBodySyncing = false
	w.gqlVarsSyncing = false
	w.mu.Unlock()
}

func (w *workbench) syncActiveResponseForRequestUI(reqID string) {
	w.mu.Lock()
	var resCopy *apitesting.RunResult
	var sseItems []sseEventItem
	if reqID != "" {
		if r, ok := w.responses[reqID]; ok {
			rc := r
			resCopy = &rc
		}
		if evs, ok := w.sseHistory[reqID]; ok {
			sseItems = append([]sseEventItem(nil), evs...)
		}
	}
	w.mu.Unlock()
	w.applyResponseViewUI(resCopy, sseItems)
}

func (w *workbench) applyResponseViewUI(res *apitesting.RunResult, sseItems []sseEventItem) {
	w.activeRespSig.Set(res)
	w.sseExpandedSet.Clear()

	if res == nil {
		w.respImageSig.Set(nil)
		w.respSVGPreviewSig.Set(false)
		w.respBodyBuf.SetLanguage(nil)
		w.respBodyBuf.Reset("")
		w.respBodyState.Refresh()
		w.sseEventsSig.Set(nil)
		w.sseRawBuf.Reset("")
		w.sseRawState.Refresh()
		return
	}

	if img, ok := decodeResponseImage(res); ok {
		w.respImageSig.Set(img)
	} else {
		w.respImageSig.Set(nil)
	}
	w.respSVGPreviewSig.Set(isSVGResponse(res))

	if res.Streaming {
		if len(sseItems) == 0 && strings.TrimSpace(res.Body) != "" {
			sseItems = ParseSSEEvents(res.Body)
		}
		w.sseEventsSig.Set(sseItems)
		w.sseRawBuf.Reset(res.Body)
		w.sseRawState.Refresh()
	} else {
		w.sseEventsSig.Set(nil)
		w.sseRawBuf.Reset("")
		w.sseRawState.Refresh()
	}

	displayBody := res.Body
	if !res.Streaming && mygoui.LooksLikeJSON(res.Body) && len(res.Body) <= 512*1024 {
		if pretty, ok := mygoui.FormatJSONLossless(res.Body); ok {
			displayBody = pretty
		}
	}
	w.respBodyBuf.SetLanguage(syntaxLanguageForResponse(res))
	w.respBodyBuf.Reset(displayBody)
	w.respBodyState.Refresh()
}

func resolveRequestID(col *apitesting.Collection, preferred string) string {
	if col == nil || len(col.Requests) == 0 {
		return ""
	}
	for _, r := range col.Requests {
		if preferred != "" && r.ID == preferred {
			return r.ID
		}
	}
	for _, r := range col.Requests {
		if col.ActiveRequestID != "" && r.ID == col.ActiveRequestID {
			return r.ID
		}
	}
	return col.Requests[0].ID
}

func resolveEnvironmentID(col *apitesting.Collection, preferred string) string {
	if col == nil || len(col.Environments) == 0 {
		return ""
	}
	for _, e := range col.Environments {
		if preferred != "" && e.ID == preferred {
			return e.ID
		}
	}
	for _, e := range col.Environments {
		if col.ActiveEnvironmentID != "" && e.ID == col.ActiveEnvironmentID {
			return e.ID
		}
	}
	return col.Environments[0].ID
}

// --- Model Mutations ---

func (w *workbench) mutateActiveRequestUI(fn func(*apitesting.Request), refreshTree bool) {
	w.mu.Lock()
	if w.draft == nil || w.activeRequest == "" {
		w.mu.Unlock()
		return
	}
	var updatedReqs []apitesting.Request
	for i := range w.draft.Requests {
		if w.draft.Requests[i].ID == w.activeRequest {
			fn(&w.draft.Requests[i])
			w.draft.Requests[i].UpdatedAt = time.Now().Unix()
			w.dirty = true
			if refreshTree {
				updatedReqs = make([]apitesting.Request, len(w.draft.Requests))
				for j, r := range w.draft.Requests {
					updatedReqs[j] = cloneRequest(r)
				}
			}
			break
		}
	}
	w.mu.Unlock()

	w.dirtySig.Set(true)
	if refreshTree && updatedReqs != nil {
		w.draftRequestsSig.Set(updatedReqs)
		_, folderKeys := buildRequestTree(updatedReqs, "")
		for _, fk := range folderKeys {
			w.treeExpandedSet.Add(fk)
		}
	}
}

func (w *workbench) setActiveAuthUI(fn func(*apitesting.AuthConfig)) {
	w.mutateActiveRequestUI(func(req *apitesting.Request) {
		if req.Auth == nil {
			req.Auth = &apitesting.AuthConfig{Type: "none", In: "header"}
		}
		fn(req.Auth)
		req.Auth.Type = normalizeAuthType(req.Auth.Type)
		req.Auth.In = normalizeAPIKeyIn(req.Auth.In)
	}, false)
}

func (w *workbench) commitSettingsUI() {
	timeoutSec := 30
	if n, err := strconv.Atoi(strings.TrimSpace(w.settingsTimeoutSig.Peek())); err == nil && n > 0 {
		if n > 120 {
			n = 120
		}
		timeoutSec = n
	}
	follow := w.settingsFollowRedirectSig.Peek()
	insecure := w.settingsInsecureSig.Peek()
	notes := w.notesSig.Peek()
	w.mutateActiveRequestUI(func(req *apitesting.Request) {
		f := follow
		req.Settings = &apitesting.RequestSettings{
			TimeoutSeconds:     timeoutSec,
			FollowRedirects:    &f,
			InsecureSkipVerify: insecure,
		}
		req.Notes = notes
	}, false)
}

func (w *workbench) commitParamRowsUI() {
	params := rowStatesToParams(w.paramsRowsSig.Peek())
	w.paramsTextSig.Set(FormatParamsText(params))
	w.mutateActiveRequestUI(func(req *apitesting.Request) {
		req.Params = params
	}, false)
}

func (w *workbench) addParamRowUI() {
	rows := append([]*paramRowState(nil), w.paramsRowsSig.Peek()...)
	rows = append(rows, &paramRowState{
		ID:      newLocalID("prm"),
		Enabled: ui.NewSignal(true),
		Type:    ui.NewSignal("query"),
		Key:     ui.NewSignal(""),
		Value:   ui.NewSignal(""),
	})
	w.paramsRowsSig.Set(rows)
	w.commitParamRowsUI()
}

func (w *workbench) removeParamRowUI(id string) {
	cur := w.paramsRowsSig.Peek()
	next := make([]*paramRowState, 0, len(cur))
	for _, r := range cur {
		if r.ID != id {
			next = append(next, r)
		}
	}
	w.paramsRowsSig.Set(next)
	w.commitParamRowsUI()
}

func (w *workbench) commitHeaderRowsUI() {
	headers := rowStatesToHeaders(w.headersRowsSig.Peek())
	w.headersTextSig.Set(FormatHeadersText(headers))
	w.mutateActiveRequestUI(func(req *apitesting.Request) {
		req.Headers = headers
	}, false)
}

func (w *workbench) addHeaderRowUI() {
	rows := append([]*kvRowState(nil), w.headersRowsSig.Peek()...)
	rows = append(rows, &kvRowState{
		ID:      newLocalID("hdr"),
		Enabled: ui.NewSignal(true),
		Key:     ui.NewSignal(""),
		Value:   ui.NewSignal(""),
	})
	w.headersRowsSig.Set(rows)
	w.commitHeaderRowsUI()
}

func (w *workbench) removeHeaderRowUI(id string) {
	cur := w.headersRowsSig.Peek()
	next := make([]*kvRowState, 0, len(cur))
	for _, r := range cur {
		if r.ID != id {
			next = append(next, r)
		}
	}
	w.headersRowsSig.Set(next)
	w.commitHeaderRowsUI()
}

func (w *workbench) commitFormFieldsUI() {
	fields := rowStatesToFormFields(w.formFieldsRowsSig.Peek())
	w.mutateActiveRequestUI(func(req *apitesting.Request) {
		req.FormFields = fields
	}, false)
}

func (w *workbench) addFormFieldRowUI(fieldType string) {
	if fieldType != "file" {
		fieldType = "text"
	}
	rows := append([]*formFieldRowState(nil), w.formFieldsRowsSig.Peek()...)
	rows = append(rows, &formFieldRowState{
		ID:      newLocalID("fld"),
		Enabled: ui.NewSignal(true),
		Name:    ui.NewSignal(""),
		Type:    ui.NewSignal(fieldType),
		Value:   ui.NewSignal(""),
	})
	w.formFieldsRowsSig.Set(rows)
	w.commitFormFieldsUI()
}

func (w *workbench) removeFormFieldRowUI(id string) {
	cur := w.formFieldsRowsSig.Peek()
	next := make([]*formFieldRowState, 0, len(cur))
	for _, r := range cur {
		if r.ID != id {
			next = append(next, r)
		}
	}
	w.formFieldsRowsSig.Set(next)
	w.commitFormFieldsUI()
}

func (w *workbench) commitAssertionsUI() {
	asserts := rowStatesToAssertions(w.assertionsRowsSig.Peek())
	w.assertionsTextSig.Set(FormatAssertionsText(asserts))
	w.mutateActiveRequestUI(func(req *apitesting.Request) {
		req.Assertions = asserts
	}, false)
}

func (w *workbench) addAssertionRowUI(kind, target, op, expected string) {
	rows := append([]*assertionRowState(nil), w.assertionsRowsSig.Peek()...)
	rows = append(rows, &assertionRowState{
		ID:       newLocalID("ast"),
		Enabled:  ui.NewSignal(true),
		Kind:     ui.NewSignal(firstNonEmpty(kind, "status")),
		Target:   ui.NewSignal(target),
		Operator: ui.NewSignal(firstNonEmpty(op, "equals")),
		Expected: ui.NewSignal(expected),
	})
	w.assertionsRowsSig.Set(rows)
	w.commitAssertionsUI()
}

func (w *workbench) removeAssertionRowUI(id string) {
	cur := w.assertionsRowsSig.Peek()
	next := make([]*assertionRowState, 0, len(cur))
	for _, r := range cur {
		if r.ID != id {
			next = append(next, r)
		}
	}
	w.assertionsRowsSig.Set(next)
	w.commitAssertionsUI()
}

func (w *workbench) commitExtractsUI() {
	extracts := rowStatesToExtracts(w.extractsRowsSig.Peek())
	w.extractsTextSig.Set(FormatVarExtractsText(extracts))
	w.mutateActiveRequestUI(func(req *apitesting.Request) {
		req.Vars = extracts
	}, false)
}

func (w *workbench) addExtractRowUI() {
	rows := append([]*extractRowState(nil), w.extractsRowsSig.Peek()...)
	rows = append(rows, &extractRowState{
		ID:      newLocalID("ext"),
		Enabled: ui.NewSignal(true),
		Name:    ui.NewSignal(""),
		Source:  ui.NewSignal("json"),
		Target:  ui.NewSignal("$.data.token"),
		Scope:   ui.NewSignal("environment"),
	})
	w.extractsRowsSig.Set(rows)
	w.commitExtractsUI()
}

func (w *workbench) removeExtractRowUI(id string) {
	cur := w.extractsRowsSig.Peek()
	next := make([]*extractRowState, 0, len(cur))
	for _, r := range cur {
		if r.ID != id {
			next = append(next, r)
		}
	}
	w.extractsRowsSig.Set(next)
	w.commitExtractsUI()
}

func (w *workbench) commitEnvVarRowsUI() {
	vars := rowStatesToVariables(w.envVarRowsSig.Peek())
	w.envVarsTextSig.Set(FormatVariablesText(vars))
	w.mu.Lock()
	if w.draft != nil {
		for i := range w.draft.Environments {
			if w.draft.Environments[i].ID == w.activeEnv {
				w.draft.Environments[i].Variables = vars
				w.draft.Environments[i].UpdatedAt = time.Now().Unix()
				w.dirty = true
				break
			}
		}
	}
	w.mu.Unlock()
	w.dirtySig.Set(true)
}

func (w *workbench) addEnvVarRowUI() {
	rows := append([]*varRowState(nil), w.envVarRowsSig.Peek()...)
	rows = append(rows, &varRowState{
		ID:      newLocalID("var"),
		Enabled: ui.NewSignal(true),
		Key:     ui.NewSignal(""),
		Value:   ui.NewSignal(""),
		Secret:  ui.NewSignal(false),
		Reveal:  ui.NewSignal(false),
	})
	w.envVarRowsSig.Set(rows)
	w.commitEnvVarRowsUI()
}

func (w *workbench) removeEnvVarRowUI(id string) {
	cur := w.envVarRowsSig.Peek()
	next := make([]*varRowState, 0, len(cur))
	for _, r := range cur {
		if r.ID != id {
			next = append(next, r)
		}
	}
	w.envVarRowsSig.Set(next)
	w.commitEnvVarRowsUI()
}

func (w *workbench) commitColVarRowsUI() {
	vars := rowStatesToVariables(w.colVarRowsSig.Peek())
	w.colVarsTextSig.Set(FormatVariablesText(vars))
	w.mu.Lock()
	if w.draft != nil {
		w.draft.Variables = vars
		w.dirty = true
	}
	w.mu.Unlock()
	w.dirtySig.Set(true)
}

func (w *workbench) addColVarRowUI() {
	rows := append([]*varRowState(nil), w.colVarRowsSig.Peek()...)
	rows = append(rows, &varRowState{
		ID:      newLocalID("var"),
		Enabled: ui.NewSignal(true),
		Key:     ui.NewSignal(""),
		Value:   ui.NewSignal(""),
		Secret:  ui.NewSignal(false),
		Reveal:  ui.NewSignal(false),
	})
	w.colVarRowsSig.Set(rows)
	w.commitColVarRowsUI()
}

func (w *workbench) removeColVarRowUI(id string) {
	cur := w.colVarRowsSig.Peek()
	next := make([]*varRowState, 0, len(cur))
	for _, r := range cur {
		if r.ID != id {
			next = append(next, r)
		}
	}
	w.colVarRowsSig.Set(next)
	w.commitColVarRowsUI()
}

func (w *workbench) setActiveEnvNameUI(name string) {
	w.mu.Lock()
	var envsCopy []apitesting.Environment
	if w.draft != nil {
		for i := range w.draft.Environments {
			if w.draft.Environments[i].ID == w.activeEnv {
				w.draft.Environments[i].Name = name
				w.draft.Environments[i].UpdatedAt = time.Now().Unix()
				w.dirty = true
				break
			}
		}
		envsCopy = append([]apitesting.Environment(nil), w.draft.Environments...)
	}
	w.mu.Unlock()
	w.dirtySig.Set(true)
	if envsCopy != nil {
		w.draftEnvsSig.Set(envsCopy)
	}
}

func (w *workbench) setActiveEnvVarsTextUI(text string) {
	w.mu.Lock()
	var parsed []apitesting.Variable
	if w.draft != nil {
		for i := range w.draft.Environments {
			if w.draft.Environments[i].ID == w.activeEnv {
				parsed = ParseVariablesText(text, w.draft.Environments[i].Variables)
				w.draft.Environments[i].Variables = parsed
				w.draft.Environments[i].UpdatedAt = time.Now().Unix()
				w.dirty = true
				break
			}
		}
	}
	w.mu.Unlock()
	w.envVarsTextSig.Set(text)
	w.envVarRowsSig.Set(variablesToRowStates(parsed))
	w.dirtySig.Set(true)
}

func (w *workbench) setCollectionVarsTextUI(text string) {
	w.mu.Lock()
	var parsed []apitesting.Variable
	if w.draft != nil {
		parsed = ParseVariablesText(text, w.draft.Variables)
		w.draft.Variables = parsed
		w.dirty = true
	}
	w.mu.Unlock()
	w.colVarsTextSig.Set(text)
	w.colVarRowsSig.Set(variablesToRowStates(parsed))
	w.dirtySig.Set(true)
}

func (w *workbench) commitCollectionSettingsUI() {
	name := strings.TrimSpace(w.colSettingsNameSig.Peek())
	authType := normalizeAuthType(w.colAuthTypeSig.Peek())
	if authType == "inherit" {
		authType = "none"
	}
	authCfg := &apitesting.AuthConfig{
		Type:     authType,
		Token:    w.colAuthTokenSig.Peek(),
		Username: w.colAuthUserSig.Peek(),
		Password: w.colAuthPassSig.Peek(),
		Key:      w.colAuthKeySig.Peek(),
		Value:    w.colAuthValSig.Peek(),
		In:       normalizeAPIKeyIn(w.colAuthInSig.Peek()),
	}
	headers := rowStatesToHeaders(w.colHeadersRowsSig.Peek())

	w.mu.Lock()
	if w.draft != nil {
		if name != "" {
			w.draft.Name = name
		}
		w.draft.Auth = authCfg
		w.draft.Headers = headers
		w.dirty = true
	}
	w.mu.Unlock()
	w.dirtySig.Set(true)
}

func (w *workbench) addCollectionHeaderRowUI() {
	rows := append([]*kvRowState(nil), w.colHeadersRowsSig.Peek()...)
	rows = append(rows, &kvRowState{
		ID:      newLocalID("chdr"),
		Enabled: ui.NewSignal(true),
		Key:     ui.NewSignal(""),
		Value:   ui.NewSignal(""),
	})
	w.colHeadersRowsSig.Set(rows)
	w.commitCollectionSettingsUI()
}

func (w *workbench) removeCollectionHeaderRowUI(id string) {
	cur := w.colHeadersRowsSig.Peek()
	next := make([]*kvRowState, 0, len(cur))
	for _, r := range cur {
		if r.ID != id {
			next = append(next, r)
		}
	}
	w.colHeadersRowsSig.Set(next)
	w.commitCollectionSettingsUI()
}

// --- Collection Switching with Unsaved Warning ---

func (w *workbench) requestSwitchCollectionUI(targetID string) {
	targetID = strings.TrimSpace(targetID)
	curID := w.activeCollectionSig.Peek()
	if targetID == "" || targetID == curID {
		return
	}
	if w.dirtySig.Peek() {
		w.colSelectIDSig.Set(curID)
		w.pendingCollectionIDSig.Set(targetID)
		w.unsavedDialogOpenSig.Set(true)
		return
	}
	w.performSwitchCollectionUI(targetID)
}

func (w *workbench) performSwitchCollectionUI(id string) {
	if w.deps.API == nil {
		return
	}
	st := w.deps.API.SetActiveCollection(id)
	w.applyServiceStatusUI(st, id, "", "")
}

func (w *workbench) saveAndSwitchCollectionUI() {
	targetID := w.pendingCollectionIDSig.Peek()
	w.unsavedDialogOpenSig.Set(false)
	w.pendingCollectionIDSig.Set("")
	if !w.saveCollection() {
		return
	}
	if targetID != "" {
		w.performSwitchCollectionUI(targetID)
	}
}

func (w *workbench) discardAndSwitchCollectionUI() {
	targetID := w.pendingCollectionIDSig.Peek()
	w.unsavedDialogOpenSig.Set(false)
	w.pendingCollectionIDSig.Set("")
	if targetID != "" {
		w.performSwitchCollectionUI(targetID)
	}
}

func (w *workbench) cancelPendingCollectionSwitchUI() {
	w.unsavedDialogOpenSig.Set(false)
	w.pendingCollectionIDSig.Set("")
	w.colSelectIDSig.Set(w.activeCollectionSig.Peek())
}

// --- Selection & CRUD ---

func (w *workbench) selectRequestUI(id string) {
	w.mu.Lock()
	if w.draft == nil || w.activeRequest == id {
		w.mu.Unlock()
		return
	}
	var target *apitesting.Request
	for i := range w.draft.Requests {
		if w.draft.Requests[i].ID == id {
			r := cloneRequest(w.draft.Requests[i])
			target = &r
			break
		}
	}
	if target == nil {
		w.mu.Unlock()
		return
	}
	w.activeRequest = id
	w.draft.ActiveRequestID = id
	w.mu.Unlock()

	w.activeRequestSig.Set(id)
	w.treeSelectedKeySig.Set(id)
	w.loadRequestIntoSignalsUI(target)
	w.syncActiveResponseForRequestUI(id)
}

func (w *workbench) selectEnvironmentUI(id string) {
	w.mu.Lock()
	if w.draft == nil || w.activeEnv == id {
		w.mu.Unlock()
		return
	}
	var colCopy *apitesting.Collection
	for i := range w.draft.Environments {
		if w.draft.Environments[i].ID == id {
			w.activeEnv = id
			w.draft.ActiveEnvironmentID = id
			w.dirty = true
			c := cloneCollection(*w.draft)
			colCopy = &c
			break
		}
	}
	w.mu.Unlock()
	if colCopy != nil {
		w.activeEnvSig.Set(id)
		w.dirtySig.Set(true)
		w.syncEnvSignalsUI(colCopy, id)
	}
}

func (w *workbench) createCollectionUI() {
	if w.deps.API == nil {
		w.notifyError("API 测试服务未初始化")
		return
	}
	st := w.deps.API.NewCollection()
	if st.LastSaveError != "" {
		w.notifyError("创建集合失败：" + st.LastSaveError)
		return
	}
	w.applyServiceStatusUI(st, st.ActiveCollectionID, "", "")
	w.notifySuccess("已创建新集合")
}

func (w *workbench) deleteCollectionUI() {
	if w.deps.API == nil {
		w.notifyError("API 测试服务未初始化")
		return
	}
	w.mu.Lock()
	colCount := len(w.status.Collections)
	colID := w.activeCollection
	w.mu.Unlock()
	if colCount <= 1 || colID == "" {
		w.notifyError("至少保留一个集合")
		return
	}
	st := w.deps.API.RemoveCollection(colID)
	if st.LastSaveError != "" {
		w.notifyError("删除集合失败：" + st.LastSaveError)
		return
	}
	w.applyServiceStatusUI(st, st.ActiveCollectionID, "", "")
	w.notifySuccess("已删除集合")
}

func (w *workbench) addRequestUI() {
	w.mu.Lock()
	if w.draft == nil {
		w.mu.Unlock()
		w.notifyError("请先创建集合")
		return
	}
	newReq := apitesting.Request{
		ID:       newLocalID("req"),
		Name:     fmt.Sprintf("新请求 %d", len(w.draft.Requests)+1),
		Method:   "GET",
		URL:      "{{baseUrl}}/",
		BodyType: "none",
		Params:   []apitesting.Param{},
		Headers: []apitesting.Header{
			{ID: newLocalID("hdr"), Name: "Accept", Value: "application/json", Enabled: true},
		},
		Assertions: []apitesting.Assertion{},
		UpdatedAt:  time.Now().Unix(),
	}
	w.draft.Requests = append(w.draft.Requests, newReq)
	w.activeRequest = newReq.ID
	w.draft.ActiveRequestID = newReq.ID
	w.dirty = true
	reqsCopy := make([]apitesting.Request, len(w.draft.Requests))
	for i, r := range w.draft.Requests {
		reqsCopy[i] = cloneRequest(r)
	}
	w.mu.Unlock()

	w.dirtySig.Set(true)
	w.draftRequestsSig.Set(reqsCopy)
	w.activeRequestSig.Set(newReq.ID)
	w.treeSelectedKeySig.Set(newReq.ID)
	w.editorTabSig.Set(editorTabParams)
	w.loadRequestIntoSignalsUI(&newReq)
	w.syncActiveResponseForRequestUI(newReq.ID)
}

func (w *workbench) importParsedRequestUI(parsed apitesting.Request, asNew bool) {
	w.mu.Lock()
	if w.draft == nil {
		w.mu.Unlock()
		return
	}
	var activeReq apitesting.Request
	if asNew || w.activeRequest == "" {
		parsed.ID = newLocalID("req")
		parsed.UpdatedAt = time.Now().Unix()
		w.draft.Requests = append(w.draft.Requests, parsed)
		w.activeRequest = parsed.ID
		w.draft.ActiveRequestID = parsed.ID
		activeReq = cloneRequest(parsed)
	} else {
		for i := range w.draft.Requests {
			if w.draft.Requests[i].ID == w.activeRequest {
				parsed.ID = w.draft.Requests[i].ID
				if parsed.Folder == "" {
					parsed.Folder = w.draft.Requests[i].Folder
				}
				parsed.UpdatedAt = time.Now().Unix()
				w.draft.Requests[i] = parsed
				activeReq = cloneRequest(parsed)
				break
			}
		}
	}
	w.dirty = true
	reqsCopy := make([]apitesting.Request, len(w.draft.Requests))
	for i, r := range w.draft.Requests {
		reqsCopy[i] = cloneRequest(r)
	}
	w.mu.Unlock()

	w.dirtySig.Set(true)
	w.draftRequestsSig.Set(reqsCopy)
	w.activeRequestSig.Set(activeReq.ID)
	w.treeSelectedKeySig.Set(activeReq.ID)
	w.loadRequestIntoSignalsUI(&activeReq)
	w.notifySuccess("已导入 cURL 请求：" + activeReq.Name)
}

func (w *workbench) duplicateRequestUI(targetID string) {
	w.mu.Lock()
	if w.draft == nil {
		w.mu.Unlock()
		return
	}
	if targetID == "" {
		targetID = w.activeRequest
	}
	idx := -1
	for i := range w.draft.Requests {
		if w.draft.Requests[i].ID == targetID {
			idx = i
			break
		}
	}
	if idx < 0 {
		w.mu.Unlock()
		return
	}
	copied := cloneRequest(w.draft.Requests[idx])
	copied.ID = newLocalID("req")
	copied.Name = firstNonEmpty(copied.Name, "请求") + " 副本"
	copied.UpdatedAt = time.Now().Unix()

	next := make([]apitesting.Request, 0, len(w.draft.Requests)+1)
	next = append(next, w.draft.Requests[:idx+1]...)
	next = append(next, copied)
	next = append(next, w.draft.Requests[idx+1:]...)
	w.draft.Requests = next
	w.activeRequest = copied.ID
	w.draft.ActiveRequestID = copied.ID
	w.dirty = true
	reqsCopy := make([]apitesting.Request, len(w.draft.Requests))
	for i, r := range w.draft.Requests {
		reqsCopy[i] = cloneRequest(r)
	}
	w.mu.Unlock()

	w.dirtySig.Set(true)
	w.draftRequestsSig.Set(reqsCopy)
	w.activeRequestSig.Set(copied.ID)
	w.treeSelectedKeySig.Set(copied.ID)
	w.loadRequestIntoSignalsUI(&copied)
	w.syncActiveResponseForRequestUI(copied.ID)
	w.notifySuccess("已复制请求：" + copied.Name)
}

func (w *workbench) deleteRequestByIDUI(targetID string) {
	w.mu.Lock()
	if w.draft == nil {
		w.mu.Unlock()
		return
	}
	if targetID == "" {
		targetID = w.activeRequest
	}
	if len(w.draft.Requests) <= 1 {
		w.mu.Unlock()
		w.notifyError("至少保留一个请求")
		return
	}
	nextReqs := make([]apitesting.Request, 0, len(w.draft.Requests)-1)
	removedIdx := -1
	for i, r := range w.draft.Requests {
		if r.ID == targetID {
			removedIdx = i
			continue
		}
		nextReqs = append(nextReqs, r)
	}
	if removedIdx < 0 {
		w.mu.Unlock()
		return
	}
	w.draft.Requests = nextReqs
	if w.activeRequest == targetID {
		nextIdx := removedIdx
		if nextIdx >= len(nextReqs) {
			nextIdx = len(nextReqs) - 1
		}
		w.activeRequest = nextReqs[nextIdx].ID
		w.draft.ActiveRequestID = w.activeRequest
	}
	delete(w.responses, targetID)
	delete(w.sseHistory, targetID)
	w.dirty = true
	activeID := w.activeRequest
	var activeReq *apitesting.Request
	reqsCopy := make([]apitesting.Request, len(w.draft.Requests))
	for i, r := range w.draft.Requests {
		reqsCopy[i] = cloneRequest(r)
		if r.ID == activeID {
			cp := cloneRequest(r)
			activeReq = &cp
		}
	}
	w.mu.Unlock()

	w.dirtySig.Set(true)
	w.draftRequestsSig.Set(reqsCopy)
	w.activeRequestSig.Set(activeID)
	w.treeSelectedKeySig.Set(activeID)
	w.loadRequestIntoSignalsUI(activeReq)
	w.syncActiveResponseForRequestUI(activeID)
	w.notifyInfo("已删除请求（点击「保存」以持久化）")
}

func (w *workbench) addEnvironmentUI() {
	w.mu.Lock()
	if w.draft == nil {
		w.mu.Unlock()
		return
	}
	env := apitesting.Environment{
		ID:        newLocalID("env"),
		Name:      fmt.Sprintf("环境 %d", len(w.draft.Environments)+1),
		Variables: []apitesting.Variable{},
		UpdatedAt: time.Now().Unix(),
	}
	w.draft.Environments = append(w.draft.Environments, env)
	w.activeEnv = env.ID
	w.draft.ActiveEnvironmentID = env.ID
	w.dirty = true
	colCopy := cloneCollection(*w.draft)
	w.mu.Unlock()

	w.dirtySig.Set(true)
	w.draftEnvsSig.Set(append([]apitesting.Environment(nil), colCopy.Environments...))
	w.activeEnvSig.Set(env.ID)
	w.syncEnvSignalsUI(&colCopy, env.ID)
	w.notifyInfo("已新建环境，编辑后点击「保存变量」生效")
}

func (w *workbench) deleteEnvironmentUI() {
	w.mu.Lock()
	if w.draft == nil || len(w.draft.Environments) <= 1 {
		w.mu.Unlock()
		w.notifyError("至少保留一个环境")
		return
	}
	targetID := w.activeEnv
	nextEnvs := make([]apitesting.Environment, 0, len(w.draft.Environments)-1)
	for _, e := range w.draft.Environments {
		if e.ID != targetID {
			nextEnvs = append(nextEnvs, e)
		}
	}
	w.draft.Environments = nextEnvs
	w.activeEnv = nextEnvs[0].ID
	w.draft.ActiveEnvironmentID = w.activeEnv
	w.dirty = true
	colCopy := cloneCollection(*w.draft)
	w.mu.Unlock()

	w.dirtySig.Set(true)
	w.draftEnvsSig.Set(append([]apitesting.Environment(nil), colCopy.Environments...))
	w.activeEnvSig.Set(colCopy.ActiveEnvironmentID)
	w.syncEnvSignalsUI(&colCopy, colCopy.ActiveEnvironmentID)
	w.notifyInfo("已删除环境（点击「保存变量」以持久化）")
}

func (w *workbench) saveCollection() bool {
	if w.deps.API == nil {
		w.notifyError("API 测试服务未初始化")
		return false
	}
	w.mu.Lock()
	if w.draft == nil {
		w.mu.Unlock()
		return false
	}
	toSave := cloneCollection(*w.draft)
	colID := toSave.ID
	reqID := w.activeRequest
	envID := w.activeEnv
	w.mu.Unlock()

	st := w.deps.API.UpsertCollection(toSave)
	if st.LastSaveError != "" {
		w.notifyError("保存失败：" + st.LastSaveError)
		return false
	}
	w.applyServiceStatusUI(st, colID, reqID, envID)
	w.notifySuccess("已保存集合")
	return true
}

// saveVariablesPreservingDraft saves collection/environment variables without discarding
// unsaved edits in the current request draft (persisting the full active draft cleanly).
func (w *workbench) saveEnvironmentsUI() {
	if w.saveCollection() {
		w.notifySuccess("环境变量已保存")
	}
}

// mergeExtractedVariablesIntoDraftUI updates extracted variables directly inside the active
// in-memory draft and variable signals so unsaved edits in the current request are NEVER lost!
func (w *workbench) mergeExtractedVariablesIntoDraftUI(colID, envID string, extracted []apitesting.ExtractedVariable) {
	if len(extracted) == 0 {
		return
	}
	valid := make([]apitesting.ExtractedVariable, 0, len(extracted))
	for _, item := range extracted {
		if item.OK && strings.TrimSpace(item.Name) != "" {
			valid = append(valid, item)
		}
	}
	if len(valid) == 0 {
		return
	}

	upsertVar := func(vars []apitesting.Variable, name, val string) []apitesting.Variable {
		for i := range vars {
			if strings.TrimSpace(vars[i].Name) == name {
				vars[i].Value = val
				vars[i].Enabled = true
				return vars
			}
		}
		return append(vars, apitesting.Variable{
			ID:      newLocalID("var"),
			Name:    name,
			Value:   val,
			Enabled: true,
		})
	}

	w.mu.Lock()
	if w.draft == nil || w.draft.ID != colID {
		w.mu.Unlock()
		return
	}
	targetEnvID := envID
	if targetEnvID == "" {
		targetEnvID = w.activeEnv
	}
	envIdx := -1
	for i := range w.draft.Environments {
		if w.draft.Environments[i].ID == targetEnvID {
			envIdx = i
			break
		}
	}
	for _, item := range valid {
		if item.Scope == "collection" || envIdx < 0 {
			w.draft.Variables = upsertVar(w.draft.Variables, item.Name, item.Value)
		} else {
			w.draft.Environments[envIdx].Variables = upsertVar(w.draft.Environments[envIdx].Variables, item.Name, item.Value)
			w.draft.Environments[envIdx].UpdatedAt = time.Now().Unix()
		}
	}
	colCopy := cloneCollection(*w.draft)
	curEnvID := w.activeEnv
	w.mu.Unlock()

	w.colVarRowsSig.Set(variablesToRowStates(colCopy.Variables))
	w.colVarsTextSig.Set(FormatVariablesText(colCopy.Variables))
	w.draftEnvsSig.Set(append([]apitesting.Environment(nil), colCopy.Environments...))
	w.syncEnvSignalsUI(&colCopy, curEnvID)
}

// --- Execution (Incremental SSE Push, Zero Polling) ---

func (w *workbench) effectiveVariablesLocked() map[string]string {
	vars := make(map[string]string)
	if w.draft == nil {
		return vars
	}
	for _, v := range w.draft.Variables {
		if v.Enabled && strings.TrimSpace(v.Name) != "" {
			vars[strings.TrimSpace(v.Name)] = v.Value
		}
	}
	for _, env := range w.draft.Environments {
		if env.ID == w.activeEnv {
			for _, v := range env.Variables {
				if v.Enabled && strings.TrimSpace(v.Name) != "" {
					vars[strings.TrimSpace(v.Name)] = v.Value
				}
			}
			break
		}
	}
	return vars
}

func (w *workbench) sendRequest() {
	if w.deps.API == nil {
		w.notifyError("API 测试服务未初始化")
		return
	}
	w.mu.Lock()
	if w.closed || w.runningReq || w.draft == nil || w.activeRequest == "" {
		w.mu.Unlock()
		return
	}
	var req apitesting.Request
	found := false
	for _, r := range w.draft.Requests {
		if r.ID == w.activeRequest {
			req = cloneRequest(r)
			found = true
			break
		}
	}
	if !found {
		w.mu.Unlock()
		return
	}
	if strings.TrimSpace(req.URL) == "" {
		w.mu.Unlock()
		w.notifyError("请输入请求 URL")
		return
	}
	runID := newLocalID("run")
	w.runningReq = true
	w.activeRunID = runID
	delete(w.responses, req.ID)
	delete(w.sseHistory, req.ID)

	timeoutSec := 30
	if req.Settings != nil && req.Settings.TimeoutSeconds > 0 {
		timeoutSec = req.Settings.TimeoutSeconds
	}
	reqID := req.ID
	colID := w.draft.ID
	envID := w.activeEnv
	api := w.deps.API

	runReq := apitesting.RunRequest{
		CollectionID:      colID,
		EnvironmentID:     envID,
		Request:           req,
		TimeoutSeconds:    timeoutSec,
		RunID:             runID,
		Variables:         w.effectiveVariablesLocked(),
		CollectionAuth:    w.draft.Auth,
		CollectionHeaders: append([]apitesting.Header(nil), w.draft.Headers...),
	}
	w.mu.Unlock()

	w.postUI(func() {
		w.runningReqSig.Set(true)
		w.respTabSig.Set(respTabBody)
		w.applyResponseViewUI(nil, nil)
	})

	// Incremental push callbacks (zero polling, zero O(N^2) string conversions!)
	runReq.OnResponseHeaders = func(hdrRes apitesting.RunResult) {
		w.mu.Lock()
		if w.closed || w.activeRunID != runID {
			w.mu.Unlock()
			return
		}
		w.responses[reqID] = hdrRes
		sameActive := w.activeRequest == reqID
		w.mu.Unlock()

		if sameActive {
			cp := hdrRes
			w.postUI(func() {
				w.activeRespSig.Set(&cp)
				if cp.Streaming {
					w.respTabSig.Set(respTabSSE)
				}
			})
		}
	}

	runReq.OnSSEEvent = func(ev apitesting.SSEEvent) {
		item := sseEventItem{
			Seq:        ev.Seq,
			Event:      ev.Event,
			ID:         ev.ID,
			Data:       ev.Data,
			Bytes:      ev.Bytes,
			ReceivedAt: ev.ReceivedAt,
		}
		w.mu.Lock()
		if w.closed || w.activeRunID != runID {
			w.mu.Unlock()
			return
		}
		w.sseHistory[reqID] = append(w.sseHistory[reqID], item)
		sameActive := w.activeRequest == reqID
		w.mu.Unlock()

		if sameActive {
			rawChunk := formatSSEEventRawLine(ev)
			w.postUI(func() {
				cur := w.sseEventsSig.Peek()
				next := make([]sseEventItem, len(cur)+1)
				copy(next, cur)
				next[len(cur)] = item
				w.sseEventsSig.Set(next)
				w.sseRawBuf.EditRemote(editor.Edit{Start: w.sseRawBuf.Len(), End: w.sseRawBuf.Len(), Text: rawChunk})
			})
		}
	}

	go func() {
		res := api.Run(runReq)

		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		if w.activeRunID == runID {
			w.runningReq = false
			w.activeRunID = ""
		}
		w.responses[reqID] = res
		sameActive := w.activeRequest == reqID
		sseItems := append([]sseEventItem(nil), w.sseHistory[reqID]...)
		w.mu.Unlock()

		cp := res
		w.postUI(func() {
			w.runningReqSig.Set(false)
			if len(cp.ExtractedVariables) > 0 {
				w.mergeExtractedVariablesIntoDraftUI(colID, envID, cp.ExtractedVariables)
			}
			if sameActive {
				w.applyResponseViewUI(&cp, sseItems)
			}
			w.reloadHistoryUI()
			if !cp.OK && cp.Error != "" {
				w.notifyError(firstNonEmpty(cp.Message, "请求失败") + "：" + cp.Error)
			} else {
				w.notifySuccess(firstNonEmpty(cp.Message, "请求完成"))
			}
		})
	}()
}

func formatSSEEventRawLine(ev apitesting.SSEEvent) string {
	var sb strings.Builder
	if ev.Event != "" && ev.Event != "message" {
		sb.WriteString("event: ")
		sb.WriteString(ev.Event)
		sb.WriteByte('\n')
	}
	if ev.ID != "" {
		sb.WriteString("id: ")
		sb.WriteString(ev.ID)
		sb.WriteByte('\n')
	}
	for _, line := range strings.Split(ev.Data, "\n") {
		sb.WriteString("data: ")
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	sb.WriteByte('\n')
	return sb.String()
}

func (w *workbench) stopRequest() {
	w.mu.Lock()
	runID := w.activeRunID
	api := w.deps.API
	w.mu.Unlock()
	if runID == "" || api == nil {
		return
	}
	go func() {
		res := api.StopRun(runID)
		if res.OK {
			w.notifyInfo(firstNonEmpty(res.Message, "正在停止请求"))
		} else {
			w.notifyError(firstNonEmpty(res.Message, "停止请求失败"))
		}
	}()
}

func (w *workbench) runCollectionBatch() {
	if w.deps.API == nil {
		w.notifyError("API 测试服务未初始化")
		return
	}
	w.mu.Lock()
	if w.closed || w.runningCollection || w.draft == nil || len(w.draft.Requests) == 0 {
		w.mu.Unlock()
		return
	}
	isDirty := w.dirty
	w.mu.Unlock()

	if isDirty {
		if !w.saveCollection() {
			return
		}
	}

	w.mu.Lock()
	if w.draft == nil {
		w.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.runningCollection = true
	w.batchCancel = cancel
	w.runnerResult = nil
	colReq := apitesting.CollectionRunRequest{
		CollectionID:   w.draft.ID,
		EnvironmentID:  w.activeEnv,
		TimeoutSeconds: 30,
		Variables:      w.effectiveVariablesLocked(),
		CollectionAuth: w.draft.Auth,
	}
	api := w.deps.API
	w.mu.Unlock()

	w.postUI(func() {
		w.runningCollectionSig.Set(true)
		w.runnerResultSig.Set(nil)
		w.respTabSig.Set(respTabRunner)
	})

	go func() {
		defer cancel()
		res := api.RunCollectionContext(ctx, colReq, func(progress apitesting.CollectionRunResult) {
			cp := progress
			w.mu.Lock()
			if !w.closed {
				w.runnerResult = &cp
			}
			w.mu.Unlock()
			w.postUI(func() {
				w.runnerResultSig.Set(&cp)
			})
		})
		w.applyRunnerResult(res)
	}()
}

func (w *workbench) cancelCollectionBatch() {
	w.mu.Lock()
	cancel := w.batchCancel
	w.mu.Unlock()
	if cancel != nil {
		cancel()
		w.notifyInfo("正在取消批量运行...")
	}
}

func (w *workbench) applyRunnerResult(res apitesting.CollectionRunResult) {
	cp := res
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.runningCollection = false
	w.batchCancel = nil
	w.runnerResult = &cp
	w.mu.Unlock()

	w.postUI(func() {
		w.runningCollectionSig.Set(false)
		w.runnerResultSig.Set(&cp)
		w.reloadHistoryUI()
		if cp.OK {
			w.notifySuccess(firstNonEmpty(cp.Message, "批量运行完成"))
		} else {
			w.notifyError(firstNonEmpty(cp.Message, "批量运行完成（存在失败或已取消）"))
		}
	})
}

// --- History Actions ---

func (w *workbench) inspectHistoryEntryUI(entry apitesting.HistoryEntry) {
	resCopy := entry.Result
	w.applyResponseViewUI(&resCopy, nil)
	w.respTabSig.Set(respTabBody)
}

func (w *workbench) restoreHistoryRequestUI(entry apitesting.HistoryEntry) {
	w.importParsedRequestUI(cloneRequest(entry.Request), true)
	w.inspectHistoryEntryUI(entry)
	w.sidebarTabSig.Set(sidebarTabCollections)
}

func (w *workbench) deleteHistoryEntryUI(id string) {
	if w.deps.API == nil {
		return
	}
	if err := w.deps.API.DeleteHistory(id); err != nil {
		w.notifyError("删除历史记录失败：" + err.Error())
		return
	}
	w.reloadHistoryUI()
}

func (w *workbench) clearHistoryUI() {
	if w.deps.API == nil {
		return
	}
	if err := w.deps.API.ClearHistory(); err != nil {
		w.notifyError("清空历史失败：" + err.Error())
		return
	}
	w.reloadHistoryUI()
	w.notifyInfo("已清空请求历史")
}

// --- Git & Import / Export with Native File/Folder Pickers ---

func (w *workbench) pickGitRepoDir() {
	win := w.window()
	cur := strings.TrimSpace(w.gitRepoPathSig.Peek())
	go func() {
		paths, err := w.pickOpenFile(mygo.OpenDialogOptions{
			Parent:      win,
			Title:       "选择 Git 仓库目录",
			DefaultPath: cur,
			Directory:   true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		p := paths[0]
		w.postUI(func() {
			w.gitRepoPathSig.Set(p)
		})
	}()
}

func (w *workbench) pickImportFile(directory bool) {
	win := w.window()
	cur := strings.TrimSpace(w.importPathSig.Peek())
	title := "选择待导入文件 (JSON / Postman / Bruno .bru)"
	var filters []mygo.FileFilter
	if directory {
		title = "选择 Bruno .bru 集合目录"
	} else {
		filters = []mygo.FileFilter{
			{Name: "API 集合文件", Extensions: []string{"json", "bru"}},
		}
	}
	go func() {
		paths, err := w.pickOpenFile(mygo.OpenDialogOptions{
			Parent:      win,
			Title:       title,
			DefaultPath: cur,
			Directory:   directory,
			Filters:     filters,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		p := paths[0]
		w.postUI(func() {
			w.importPathSig.Set(p)
		})
	}()
}

func (w *workbench) pickExportFile() {
	win := w.window()
	cur := strings.TrimSpace(w.exportPathSig.Peek())
	if cur == "" {
		cur = "collection.json"
	}
	go func() {
		target, err := w.pickSaveFile(mygo.SaveDialogOptions{
			Parent:      win,
			Title:       "导出集合为 JSON",
			DefaultPath: cur,
			Filters: []mygo.FileFilter{
				{Name: "JSON 文件", Extensions: []string{"json"}},
			},
		})
		if err != nil || strings.TrimSpace(target) == "" {
			return
		}
		w.postUI(func() {
			w.exportPathSig.Set(target)
		})
	}()
}

func (w *workbench) saveResponseToFile() {
	res := w.activeRespSig.Peek()
	if res == nil || w.deps.API == nil {
		w.notifyError("当前没有可保存的响应内容")
		return
	}
	cp := *res
	win := w.window()
	api := w.deps.API
	defaultName := defaultResponseFilename(&cp)
	go func() {
		target, err := w.pickSaveFile(mygo.SaveDialogOptions{
			Parent:      win,
			Title:       "保存响应内容",
			DefaultPath: defaultName,
		})
		if err != nil || strings.TrimSpace(target) == "" {
			return
		}
		var saveRes apitesting.ExportResult
		if cp.BodyBase64 != "" {
			saveRes = api.SaveResponseBinary(target, cp.BodyBase64)
		} else {
			saveRes = api.SaveResponseBody(target, cp.Body)
		}
		w.postUI(func() {
			if saveRes.OK {
				w.notifySuccess("响应已保存：" + filepath.Base(saveRes.Path))
			} else {
				w.notifyError(firstNonEmpty(saveRes.Error, saveRes.Message, "保存响应失败"))
			}
		})
	}()
}

func (w *workbench) configureGit(repoPath, remote string) {
	if w.deps.API == nil {
		return
	}
	w.mu.Lock()
	if w.gitBusy || w.draft == nil {
		w.mu.Unlock()
		return
	}
	w.gitBusy = true
	colID := w.draft.ID
	reqID := w.activeRequest
	envID := w.activeEnv
	api := w.deps.API
	w.mu.Unlock()

	w.gitBusySig.Set(true)

	go func() {
		res := api.ConfigureGit(colID, strings.TrimSpace(repoPath), strings.TrimSpace(remote))
		st := api.Status()
		cp := res

		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.gitBusy = false
		w.gitStatus = &cp
		w.mu.Unlock()

		w.postUI(func() {
			w.gitBusySig.Set(false)
			w.gitStatusSig.Set(&cp)
			if cp.OK {
				w.applyServiceStatusUI(st, colID, reqID, envID)
				w.notifySuccess(firstNonEmpty(cp.Message, "Git 配置完成"))
			} else {
				w.notifyError(firstNonEmpty(cp.Error, cp.Message, "Git 配置失败"))
			}
		})
	}()
}

func (w *workbench) refreshGitStatus() {
	if w.deps.API == nil {
		return
	}
	w.mu.Lock()
	if w.gitBusy || w.draft == nil {
		w.mu.Unlock()
		return
	}
	w.gitBusy = true
	colID := w.draft.ID
	api := w.deps.API
	w.mu.Unlock()

	w.postUI(func() { w.gitBusySig.Set(true) })

	go func() {
		res := api.GitStatus(colID)
		cp := res
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.gitBusy = false
		w.gitStatus = &cp
		w.mu.Unlock()

		w.postUI(func() {
			w.gitBusySig.Set(false)
			w.gitStatusSig.Set(&cp)
		})
	}()
}

func (w *workbench) gitPull() {
	if w.deps.API == nil {
		return
	}
	w.mu.Lock()
	if w.gitBusy || w.draft == nil {
		w.mu.Unlock()
		return
	}
	w.gitBusy = true
	colID := w.draft.ID
	reqID := w.activeRequest
	envID := w.activeEnv
	api := w.deps.API
	w.mu.Unlock()

	w.gitBusySig.Set(true)

	go func() {
		res := api.GitPull(colID)
		var st *apitesting.Status
		if res.OK {
			loaded := api.Status()
			st = &loaded
		}
		cp := res
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.gitBusy = false
		w.gitStatus = &cp
		w.mu.Unlock()

		w.postUI(func() {
			w.gitBusySig.Set(false)
			w.gitStatusSig.Set(&cp)
			if st != nil {
				w.applyServiceStatusUI(*st, colID, reqID, envID)
			}
			if cp.OK {
				w.notifySuccess(firstNonEmpty(cp.Message, "Git 拉取完成"))
			} else {
				w.notifyError(firstNonEmpty(cp.Error, cp.Message, "Git 拉取失败"))
			}
		})
	}()
}

func (w *workbench) gitCommitPush(commitMsg string) {
	if w.deps.API == nil {
		return
	}
	w.mu.Lock()
	if w.gitBusy || w.draft == nil {
		w.mu.Unlock()
		return
	}
	isDirty := w.dirty
	w.mu.Unlock()

	if isDirty {
		if !w.saveCollection() {
			return
		}
	}

	w.mu.Lock()
	if w.draft == nil {
		w.mu.Unlock()
		return
	}
	w.gitBusy = true
	colID := w.draft.ID
	api := w.deps.API
	w.mu.Unlock()

	w.gitBusySig.Set(true)

	go func() {
		res := api.GitCommitPush(colID, strings.TrimSpace(commitMsg))
		cp := res
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.gitBusy = false
		w.gitStatus = &cp
		w.mu.Unlock()

		w.postUI(func() {
			w.gitBusySig.Set(false)
			w.gitStatusSig.Set(&cp)
			if cp.OK {
				w.notifySuccess(firstNonEmpty(cp.Message, "Git 提交推送完成"))
			} else {
				w.notifyError(firstNonEmpty(cp.Error, cp.Message, "Git 提交推送失败"))
			}
		})
	}()
}

func (w *workbench) importRequests(path string) {
	if w.deps.API == nil {
		return
	}
	path = strings.TrimSpace(path)
	if path == "" {
		w.notifyError("请选择或输入待导入的文件/目录路径")
		return
	}
	w.mu.Lock()
	if w.ioBusy {
		w.mu.Unlock()
		return
	}
	w.ioBusy = true
	colID := w.activeCollection
	envID := w.activeEnv
	api := w.deps.API
	w.mu.Unlock()

	w.ioBusySig.Set(true)

	go func() {
		res := api.ImportRequests(path, colID)
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.ioBusy = false
		w.mu.Unlock()

		w.postUI(func() {
			w.ioBusySig.Set(false)
			if res.OK {
				w.applyServiceStatusUI(res.Status, res.Status.ActiveCollectionID, "", envID)
				w.notifySuccess(firstNonEmpty(res.Message, "导入完成"))
			} else {
				w.notifyError(firstNonEmpty(res.Error, res.Message, "导入失败"))
			}
		})
	}()
}

func (w *workbench) exportCollection(path string) {
	if w.deps.API == nil {
		return
	}
	path = strings.TrimSpace(path)
	if path == "" {
		w.notifyError("请选择或输入导出目标文件路径")
		return
	}
	w.mu.Lock()
	if w.ioBusy || w.draft == nil {
		w.mu.Unlock()
		return
	}
	isDirty := w.dirty
	w.mu.Unlock()

	if isDirty {
		if !w.saveCollection() {
			return
		}
	}

	w.mu.Lock()
	if w.draft == nil {
		w.mu.Unlock()
		return
	}
	w.ioBusy = true
	colID := w.draft.ID
	api := w.deps.API
	w.mu.Unlock()

	w.ioBusySig.Set(true)

	go func() {
		res := api.ExportCollection(colID, path)
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.ioBusy = false
		w.mu.Unlock()

		w.postUI(func() {
			w.ioBusySig.Set(false)
			msg := firstNonEmpty(res.Message, res.Error, "导出完成")
			if res.OK && res.Path != "" {
				msg = fmt.Sprintf("%s：%s", msg, res.Path)
			}
			if res.OK {
				w.notifySuccess(msg)
			} else {
				w.notifyError(msg)
			}
		})
	}()
}

// --- Undoable Formatting & Clipboard Actions ---

func (w *workbench) formatRequestJSONUI() {
	raw := w.reqBodyBuf.String()
	if strings.TrimSpace(raw) == "" {
		w.notifyInfo("请求体为空")
		return
	}
	formatted, err := FormatJSON(raw)
	if err != nil {
		w.notifyError("JSON 格式无效：" + err.Error())
		return
	}
	// Undoable edit via Buffer.Edit (supports Ctrl+Z)
	w.reqBodyBuf.Edit(editor.Edit{Start: 0, End: w.reqBodyBuf.Len(), Text: formatted})
	if w.bodyModeSig.Peek() == "none" {
		w.bodyModeSig.Set("json")
		w.reqBodyBuf.SetLanguage(syntaxLanguageForBodyMode("json"))
		w.mutateActiveRequestUI(func(req *apitesting.Request) {
			req.BodyType = "json"
			req.Body = formatted
		}, false)
	}
	w.notifySuccess("请求体 JSON 已格式化")
}

func (w *workbench) minifyRequestJSONUI() {
	raw := w.reqBodyBuf.String()
	if strings.TrimSpace(raw) == "" {
		w.notifyInfo("请求体为空")
		return
	}
	minified, err := MinifyJSON(raw)
	if err != nil {
		w.notifyError("JSON 格式无效：" + err.Error())
		return
	}
	w.reqBodyBuf.Edit(editor.Edit{Start: 0, End: w.reqBodyBuf.Len(), Text: minified})
	w.notifySuccess("请求体 JSON 已压缩")
}

func (w *workbench) formatResponseJSONUI() {
	res := w.activeRespSig.Peek()
	if res == nil || strings.TrimSpace(res.Body) == "" {
		w.notifyInfo("当前响应体为空")
		return
	}
	formatted, err := FormatJSON(res.Body)
	if err != nil {
		w.notifyError("响应内容不是有效的 JSON")
		return
	}
	w.respBodyBuf.Edit(editor.Edit{Start: 0, End: w.respBodyBuf.Len(), Text: formatted})
	w.notifySuccess("响应 JSON 已格式化")
}

func (w *workbench) minifyResponseJSONUI() {
	res := w.activeRespSig.Peek()
	if res == nil || strings.TrimSpace(res.Body) == "" {
		w.notifyInfo("当前响应体为空")
		return
	}
	minified, err := MinifyJSON(res.Body)
	if err != nil {
		w.notifyError("响应内容不是有效的 JSON")
		return
	}
	w.respBodyBuf.Edit(editor.Edit{Start: 0, End: w.respBodyBuf.Len(), Text: minified})
	w.notifySuccess("响应 JSON 已压缩")
}

func (w *workbench) copyResponseBody() {
	res := w.activeRespSig.Peek()
	if res == nil || res.Body == "" {
		w.notifyError("没有可复制的响应内容")
		return
	}
	if w.deps.CopyText == nil {
		w.notifyError("剪贴板能力未配置")
		return
	}
	if w.deps.CopyText(res.Body) {
		w.notifySuccess("响应体已复制到剪贴板")
	} else {
		w.notifyError("复制响应体失败")
	}
}

func (w *workbench) copyCurlCommand() {
	w.mu.Lock()
	if w.draft == nil || w.activeRequest == "" {
		w.mu.Unlock()
		w.notifyError("当前没有选中的请求")
		return
	}
	var req apitesting.Request
	found := false
	for _, r := range w.draft.Requests {
		if r.ID == w.activeRequest {
			req = cloneRequest(r)
			found = true
			break
		}
	}
	vars := w.effectiveVariablesLocked()
	colAuth := w.draft.Auth
	colHeaders := append([]apitesting.Header(nil), w.draft.Headers...)
	w.mu.Unlock()

	if !found {
		return
	}
	cmd := BuildCurlCommand(req, vars, colAuth, colHeaders)
	if w.deps.CopyText == nil {
		w.notifyError("剪贴板能力未配置")
		return
	}
	if w.deps.CopyText(cmd) {
		w.notifySuccess("已复制 cURL 命令到剪贴板")
	} else {
		w.notifyError("复制 cURL 失败")
	}
}

func (w *workbench) clearResponseUI() {
	w.mu.Lock()
	if w.activeRequest != "" {
		delete(w.responses, w.activeRequest)
		delete(w.sseHistory, w.activeRequest)
	}
	w.mu.Unlock()
	w.applyResponseViewUI(nil, nil)
}

// --- Retained mygo 1.0 View Tree (Runs ONCE) ---

func (w *workbench) render() {
	mygoui.ApplyPreset(mygoui.PresetAPITesting)
	w.toasts.Bind()

	c := ui.Current()
	w.mu.Lock()
	w.ctx = c
	w.mu.Unlock()
	ui.OnCleanup(func() {
		w.mu.Lock()
		if w.ctx == c {
			w.ctx = nil
		}
		w.mu.Unlock()
	})

	ui.Shortcut(ui.Cmd, ui.KeyS, func() {
		w.saveCollection()
	})
	ui.Shortcut(ui.Cmd, ui.KeyEnter, func() {
		w.sendRequest()
	})

	ui.Box().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Background),
		s.Overflow(s.Clip),
	).Children(func() {
		ui.Split(w.sidebarWidthSig, w.renderSidebar, w.renderMainPane).
			Limits(ui.SplitLimits{FirstMin: 220, FirstMax: 420, SecondMin: 560}).
			Reset(268).
			Style(s.Width(s.Fill), s.Height(s.Fill))
	})

	w.renderDialogs()
}

func (w *workbench) renderSidebar() {
	reqCountMemo := ui.NewMemo(func() string {
		return fmt.Sprintf("%d", len(w.draftRequestsSig.Get()))
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.MinWidth(0),
		s.Background(s.Palette.Surface),
		s.Overflow(s.Clip),
	).Children(func() {
		// Sidebar Header
		ui.Row().Style(
			s.Padding(10, 12, 8, 12),
			s.Gap(8),
			s.Align(s.Center),
			s.NoShrink(true),
		).Children(func() {
			ui.Icon(lucide.Send()).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.Accent), s.NoShrink(true))
			ui.Text("API 测试").Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.NoWrap(true))
			ui.Text(reqCountMemo).Style(
				s.Padding(2, 6),
				s.Radius(5),
				s.Background(s.Palette.Background),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.Font(mygoui.MonoFont),
				s.FontSize(11),
				s.TextColor(s.Palette.TextMuted),
				s.NoShrink(true),
			)
		})

		// Sidebar Tabs: Collections vs History
		ui.Box().Style(s.Padding(0, 10, 8, 10), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
			ui.Tabs(w.sidebarTabSig, "集合请求", "历史记录").FillEqually().Style(s.Width(s.Fill))
		})

		mygoui.DividerH()

		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
			ui.DynamicOn(w.sidebarTabSig.Get, func(tab int) {
				if tab == sidebarTabHistory {
					w.renderHistorySidebar()
					return
				}
				w.renderCollectionsSidebar()
			})
		})
	})
}

func (w *workbench) renderCollectionsSidebar() {
	colIDsMemo := ui.NewMemoFunc(func() []string {
		cols := w.collectionsSig.Get()
		ids := make([]string, 0, len(cols))
		for _, c := range cols {
			ids = append(ids, c.ID)
		}
		return ids
	}, nil)
	colNameByID := func(id string) string {
		for _, c := range w.collectionsSig.Get() {
			if c.ID == id {
				return firstNonEmpty(c.Name, "未命名集合")
			}
		}
		return "选择集合"
	}

	envIDsMemo := ui.NewMemoFunc(func() []string {
		envs := w.draftEnvsSig.Get()
		ids := make([]string, 0, len(envs))
		for _, e := range envs {
			ids = append(ids, e.ID)
		}
		return ids
	}, nil)
	envNameByID := func(id string) string {
		for _, e := range w.draftEnvsSig.Get() {
			if e.ID == id {
				return firstNonEmpty(e.Name, "未命名环境")
			}
		}
		return "选择环境"
	}

	canDeleteColMemo := ui.NewMemo(func() bool { return len(w.collectionsSig.Get()) <= 1 })
	canBatchMemo := ui.NewMemo(func() bool {
		return len(w.draftRequestsSig.Get()) == 0 || w.runningCollectionSig.Get()
	})
	treeRootsMemo := ui.NewMemoFunc(func() []reqTreeNode {
		roots, _ := buildRequestTree(w.draftRequestsSig.Get(), w.filterQuerySig.Get())
		return roots
	}, nil)
	hasTreeNodesMemo := ui.NewMemo(func() bool { return len(treeRootsMemo.Get()) > 0 })
	canDeleteReqMemo := ui.NewMemo(func() bool { return len(w.draftRequestsSig.Get()) > 1 })

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		// Collection & Environment Controls
		ui.Column().Style(s.Padding(8, 10), s.Gap(6), s.NoShrink(true)).Children(func() {
			ui.SelectNamed(w.colSelectIDSig, colIDsMemo, colNameByID).
				Label("选择集合").
				OnChange(func() {
					w.requestSwitchCollectionUI(w.colSelectIDSig.Peek())
				}).
				Style(s.Width(s.Fill))

			ui.Row().Style(s.Gap(4), s.AlignSelf(s.Stretch)).Children(func() {
				mygoui.Button("+ 集合", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					OnClick: w.createCollectionUI,
				})
				mygoui.Button("集合配置", mygoui.ButtonProps{
					Variant: mygoui.BtnFilled,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Settings(),
					OnClick: func() {
						w.colSettingsOpenSig.Set(true)
					},
				})
				smallReactiveButton(ui.NewMemo(func() string { return "删除" }), canDeleteColMemo, w.deleteCollectionUI)
			})

			// Environment selector + Batch runner / cancel
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
				ui.SelectNamed(w.activeEnvSig, envIDsMemo, envNameByID).
					Label("选择环境").
					OnChange(func() {
						w.selectEnvironmentUI(w.activeEnvSig.Peek())
					}).
					Style(s.Grow(1), s.MinWidth(0))
				mygoui.ActionIcon(lucide.SlidersHorizontal(), mygoui.ActionIconProps{
					Size:  mygoui.SizeSmall,
					Title: "管理环境变量",
					OnClick: func() {
						w.editorTabSig.Set(editorTabEnv)
					},
				})
			})

			ui.Show(w.runningCollectionSig, func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					mygoui.Spinner(14, s.Palette.Accent)
					ui.Text("批量运行中...").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.MinWidth(0))
					mygoui.Button("取消", mygoui.ButtonProps{
						Variant: mygoui.BtnDanger,
						Size:    mygoui.SizeSmall,
						OnClick: w.cancelCollectionBatch,
					})
				})
			}, func() {
				smallReactiveButton(ui.NewMemo(func() string { return "批量运行集合" }), canBatchMemo, w.runCollectionBatch).
					Style(s.Width(s.Fill))
			})
		})

		mygoui.DividerH()

		// Filter + Add Request row
		ui.Row().Style(s.Padding(8, 10, 6, 10), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.TextInput(w.filterQuerySig).
				Placeholder("筛选请求...").
				Label("筛选请求").
				Style(s.Grow(1), s.MinWidth(0), s.FontSize(12))
			mygoui.Button("+ 请求", mygoui.ButtonProps{
				Variant: mygoui.BtnPrimary,
				Size:    mygoui.SizeSmall,
				OnClick: w.addRequestUI,
			})
		})

		// Folder-Grouped Request Tree (ui.Tree)
		ui.Show(hasTreeNodesMemo, func() {
			ui.Tree(
				treeRootsMemo,
				func(n reqTreeNode) string { return n.Key },
				func(n reqTreeNode) []reqTreeNode {
					if n.IsFolder {
						return n.Children
					}
					return nil
				},
				func(n reqTreeNode, r ui.TreeRow) {
					if n.IsFolder {
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
							ui.Icon(lucide.Folder()).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.Accent), s.NoShrink(true))
							ui.Text(n.Label).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
							ui.Text(fmt.Sprintf("%d", n.Count)).Style(s.Font(mygoui.MonoFont), s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
						})
						return
					}
					reqID := n.ReqID
					ui.Row().Style(s.Gap(5), s.Align(s.Center), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
						mygoui.Tag(n.Method, methodTagColor(n.Method))
						ui.Text(n.Label).Style(s.FontSize(12.5), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
						mygoui.ActionIcon(lucide.CopyPlus(), mygoui.ActionIconProps{
							Size:  mygoui.SizeSmall,
							Title: "复制请求",
							OnClick: func() {
								w.duplicateRequestUI(reqID)
							},
						})
						ui.Show(canDeleteReqMemo, func() {
							mygoui.ActionIcon(lucide.Trash2(), mygoui.ActionIconProps{
								Size:   mygoui.SizeSmall,
								Danger: true,
								Title:  "删除请求",
								OnClick: func() {
									w.deleteRequestByIDUI(reqID)
								},
							})
						})
					})
				},
			).
				Expanded(w.treeExpandedSet).
				Select(w.treeSelectedKeySig).
				Indent(14).
				RowHeight(32).
				Label("请求目录树").
				OnChange(func() {
					key := w.treeSelectedKeySig.Peek()
					if key == "" {
						return
					}
					if strings.HasPrefix(key, "folder:") {
						w.treeExpandedSet.Toggle(key)
						return
					}
					w.selectRequestUI(key)
				}).
				Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
		}, func() {
			mygoui.EmptyState(lucide.Search(), "暂无匹配请求", "尝试调整筛选条件或新建请求", nil)
		})
	})
}

func (w *workbench) renderHistorySidebar() {
	filteredHistoryMemo := ui.NewMemoFunc(func() []apitesting.HistoryEntry {
		all := w.historySig.Get()
		q := strings.ToLower(strings.TrimSpace(w.historyFilterSig.Get()))
		if q == "" {
			return all
		}
		out := make([]apitesting.HistoryEntry, 0, len(all))
		for _, item := range all {
			if strings.Contains(strings.ToLower(item.URL), q) ||
				strings.Contains(strings.ToLower(item.Method), q) ||
				strings.Contains(strings.ToLower(item.RequestName), q) ||
				strings.Contains(strconv.Itoa(item.StatusCode), q) {
				out = append(out, item)
			}
		}
		return out
	}, nil)
	hasHistoryMemo := ui.NewMemo(func() bool { return len(filteredHistoryMemo.Get()) > 0 })

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Padding(8, 10), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.TextInput(w.historyFilterSig).
				Placeholder("搜索历史 URL/状态码...").
				Label("搜索历史").
				Style(s.Grow(1), s.MinWidth(0), s.FontSize(12))
			mygoui.ActionIcon(lucide.RefreshCw(), mygoui.ActionIconProps{
				Size:    mygoui.SizeSmall,
				Title:   "刷新历史",
				OnClick: w.reloadHistoryUI,
			})
			mygoui.ActionIcon(lucide.Trash2(), mygoui.ActionIconProps{
				Size:    mygoui.SizeSmall,
				Danger:  true,
				Title:   "清空历史",
				OnClick: w.clearHistoryUI,
			})
		})

		mygoui.DividerH()

		ui.Show(hasHistoryMemo, func() {
			cols := []ui.TableColumn{
				{ID: "method", Title: "方法", Width: 60, Fixed: true},
				{ID: "url", Title: "请求 / 状态", MinWidth: 110},
				{ID: "act", Title: "", Width: 56, Fixed: true, Align: s.End},
			}
			ui.Table(filteredHistoryMemo, func(h apitesting.HistoryEntry) string { return h.ID }, cols, func(h apitesting.HistoryEntry, col int) {
				entry := h
				switch col {
				case 0:
					m := normalizeMethod(entry.Method)
					mygoui.Tag(m, methodTagColor(m))
				case 1:
					statusStr := fmt.Sprintf("%d · %d ms", entry.StatusCode, entry.DurationMs)
					if entry.StatusCode == 0 {
						statusStr = "失败"
					}
					ui.Column().Style(s.Gap(1), s.MinWidth(0), s.Grow(1)).Children(func() {
						ui.Text(mygoui.SingleLineText(firstNonEmpty(entry.RequestName, entry.URL))).Style(
							s.FontSize(12),
							s.FontWeight(s.Medium),
							s.TextColor(s.Palette.Text),
							s.NoWrap(true),
							s.Ellipsis("…"),
						)
						ui.Text(fmt.Sprintf("%s · %s", statusStr, mygoui.FormatTimestamp(entry.CreatedAt))).Style(
							s.Font(mygoui.MonoFont),
							s.FontSize(10.5),
							s.TextColor(s.Palette.TextMuted),
							s.NoWrap(true),
							s.Ellipsis("…"),
						)
					})
				case 2:
					ui.Row().Style(s.Gap(2), s.Align(s.Center)).Children(func() {
						mygoui.ActionIcon(lucide.RotateCcw(), mygoui.ActionIconProps{
							Size:  mygoui.SizeSmall,
							Title: "恢复为新请求",
							OnClick: func() {
								w.restoreHistoryRequestUI(entry)
							},
						})
						mygoui.ActionIcon(lucide.Trash2(), mygoui.ActionIconProps{
							Size:   mygoui.SizeSmall,
							Danger: true,
							Title:  "删除该条历史",
							OnClick: func() {
								w.deleteHistoryEntryUI(entry.ID)
							},
						})
					})
				}
			}).
				RowHeight(42).
				Select(w.selectedHistoryIDSig).
				OnActivate(func(entry apitesting.HistoryEntry) {
					w.restoreHistoryRequestUI(entry)
				}).
				Label("请求历史表").
				OnChange(func() {
					id := w.selectedHistoryIDSig.Peek()
					if id == "" {
						return
					}
					for _, item := range w.historySig.Peek() {
						if item.ID == id {
							w.inspectHistoryEntryUI(item)
							return
						}
					}
				}).
				Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
		}, func() {
			mygoui.EmptyState(lucide.History(), "暂无请求历史", "发送请求后将自动记录到 SQLite 历史中", nil)
		})
	})
}

func (w *workbench) renderMainPane() {
	busyMemo := ui.NewMemo(func() bool {
		return w.runningReqSig.Get() || w.runningCollectionSig.Get()
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.MinWidth(0),
		s.Overflow(s.Clip),
	).Children(func() {
		w.renderTopRequestBar()
		mygoui.ShimmerBar(busyMemo, s.Palette.Accent)
		ui.SplitPercent(w.editorSplitPctSig, w.renderRequestEditor, w.renderResponsePane).
			Limits(ui.SplitLimits{FirstMin: 300, SecondMin: 300}).
			Reset(48).
			Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
	})
}

func (w *workbench) renderTopRequestBar() {
	noReqMemo := ui.NewMemo(func() bool { return w.activeRequestSig.Get() == "" })
	saveLabelMemo := ui.NewMemo(func() string {
		if w.dirtySig.Get() {
			return "保存 *"
		}
		return "保存"
	})

	ui.Row().Style(
		s.Padding(10, 12),
		s.Gap(8),
		s.Align(s.Center),
		s.Background(s.Palette.Surface),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
	).Children(func() {
		// Method SelectNamed
		ui.SelectNamed(w.methodSig, httpMethods, func(m string) string { return m }).
			Disabled(noReqMemo).
			Label("HTTP 方法").
			OnChange(func() {
				val := normalizeMethod(w.methodSig.Peek())
				w.mutateActiveRequestUI(func(req *apitesting.Request) {
					req.Method = val
				}, true)
			}).
			Style(s.Width(100), s.NoShrink(true), s.Font(mygoui.MonoFont), s.FontWeight(s.Semibold))

		// URL Input
		ui.TextInput(w.urlSig).
			Placeholder("输入请求地址，例如 {{baseUrl}}/users/:id").
			OnChange(func() {
				val := w.urlSig.Peek()
				w.mutateActiveRequestUI(func(req *apitesting.Request) {
					req.URL = val
				}, false)
			}).
			OnSubmit(func() {
				if !w.runningReqSig.Peek() {
					w.sendRequest()
				}
			}).
			Disabled(noReqMemo).
			Label("请求地址").
			Style(s.Grow(1), s.MinWidth(0), s.Font(mygoui.MonoFont), s.FontSize(12.5))

		// Send / Stop Button with Spinner
		ui.Show(w.runningReqSig, func() {
			ui.ButtonBase().
				OnClick(w.stopRequest).
				Style(
					s.Padding(6, 12),
					s.Gap(6),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.FontSize(13),
					s.FontWeight(s.Medium),
					s.NoShrink(true),
					s.Cursor(s.CursorPointer),
					s.Background(s.Palette.Danger),
					s.TextColor(s.RGB(255, 255, 255)),
				).
				Children(func() {
					mygoui.Spinner(13, s.RGB(255, 255, 255))
					ui.Text("停止").Style(s.NoWrap(true))
				})
		}, func() {
			ui.ButtonBase().
				Disabled(noReqMemo).
				OnClick(w.sendRequest).
				Style(
					s.Padding(6, 14),
					s.Gap(6),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.FontSize(13),
					s.FontWeight(s.Medium),
					s.NoShrink(true),
					s.Cursor(s.CursorPointer),
					s.Background(s.Palette.Accent),
					s.TextColor(s.Palette.AccentText),
					s.Hover(s.Background(s.Palette.AccentHover)),
					s.Pressed(s.Background(s.Palette.AccentPressed)),
				).
				Children(func() {
					ui.Icon(lucide.Send()).Style(s.Width(13), s.Height(13))
					ui.Text("发送").Style(s.NoWrap(true))
				})
		})

		// Save Button
		smallReactiveButton(saveLabelMemo, noReqMemo, func() {
			w.saveCollection()
		})

		// Import cURL Modal Trigger
		mygoui.Button("导入 cURL", mygoui.ButtonProps{
			Variant: mygoui.BtnDefault,
			Size:    mygoui.SizeSmall,
			Icon:    lucide.Terminal(),
			OnClick: func() {
				w.curlErrorSig.Set("")
				w.curlDialogOpenSig.Set(true)
			},
		})

		// Copy cURL Button
		mygoui.Button("复制 cURL", mygoui.ButtonProps{
			Variant: mygoui.BtnDefault,
			Size:    mygoui.SizeSmall,
			Icon:    lucide.Copy(),
			OnClick: w.copyCurlCommand,
		})
	})
}

func (w *workbench) renderRequestEditor() {
	noReqMemo := ui.NewMemo(func() bool { return w.activeRequestSig.Get() == "" })

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.MinWidth(0),
		s.Background(s.Palette.Background),
		s.Overflow(s.Clip),
	).Children(func() {
		// Request Name & Folder inline bar
		ui.Row().Style(
			s.Padding(8, 12, 6, 12),
			s.Gap(8),
			s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.AlignSelf(s.Stretch),
			s.NoShrink(true),
		).Children(func() {
			ui.TextInput(w.reqNameSig).
				Placeholder("请求名称").
				Disabled(noReqMemo).
				Label("请求名称").
				OnChange(func() {
					val := w.reqNameSig.Peek()
					w.mutateActiveRequestUI(func(req *apitesting.Request) {
						req.Name = val
					}, true)
				}).
				Style(s.Grow(1), s.MinWidth(0), s.FontSize(12.5))
			ui.TextInput(w.reqFolderSig).
				Placeholder("分组目录（如 用户/登录）").
				Disabled(noReqMemo).
				Label("分组目录").
				OnChange(func() {
					val := strings.TrimSpace(w.reqFolderSig.Peek())
					w.mutateActiveRequestUI(func(req *apitesting.Request) {
						req.Folder = val
					}, true)
				}).
				Style(s.Width(160), s.NoShrink(true), s.FontSize(12))
		})

		// Editor Tabs
		ui.Row().Style(
			s.Padding(4, 10, 6, 10),
			s.Background(s.Palette.Surface),
			s.AlignSelf(s.Stretch),
			s.NoShrink(true),
			s.Overflow(s.ScrollX),
		).Children(func() {
			ui.Tabs(w.editorTabSig, "参数", "请求头", "Body", "认证", "断言", "变量", "设置", "同步")
		})

		mygoui.DividerH()

		// Tab Content
		ui.Column().Style(
			s.Padding(12),
			s.Gap(10),
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
			s.Overflow(s.Clip),
		).Children(func() {
			ui.DynamicOn(w.editorTabSig.Get, func(tab int) {
				switch tab {
				case editorTabParams:
					w.renderParamsTab()
				case editorTabHeaders:
					w.renderHeadersTab()
				case editorTabBody:
					w.renderBodyTab()
				case editorTabAuth:
					w.renderAuthTab()
				case editorTabAssertions:
					w.renderAssertionsTab()
				case editorTabEnv:
					w.renderEnvTab()
				case editorTabSettings:
					w.renderSettingsTab()
				case editorTabGitIO:
					w.renderGitIOTab()
				}
			})
		})
	})
}

func (w *workbench) renderParamsTab() {
	bulkLabelMemo := ui.NewMemo(func() string {
		if w.paramsBulkSig.Get() {
			return "表格编辑"
		}
		return "批量编辑"
	})

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
			ui.Text("Query / Path 参数（支持 :id / {id} 路径段替换与 {{变量}}）").Style(
				s.FontSize(12),
				s.TextColor(s.Palette.TextMuted),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
			ui.Show(func() bool { return !w.paramsBulkSig.Get() }, func() {
				mygoui.Button("+ 添加参数", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					OnClick: w.addParamRowUI,
				})
			})
			smallReactiveButton(bulkLabelMemo, nil, func() {
				if w.paramsBulkSig.Peek() {
					parsed := ParseParamsText(w.paramsTextSig.Peek(), rowStatesToParams(w.paramsRowsSig.Peek()))
					w.paramsRowsSig.Set(paramsToRowStates(parsed))
					w.paramsBulkSig.Set(false)
				} else {
					w.paramsTextSig.Set(FormatParamsText(rowStatesToParams(w.paramsRowsSig.Peek())))
					w.paramsBulkSig.Set(true)
				}
			})
		})

		ui.Show(w.paramsBulkSig, func() {
			ui.TextArea(w.paramsTextSig).
				Placeholder("page=1\nsize=20\n# debug=true").
				Lines(8, 20).
				Label("Query 参数批量编辑").
				OnChange(func() {
					val := w.paramsTextSig.Peek()
					parsed := ParseParamsText(val, rowStatesToParams(w.paramsRowsSig.Peek()))
					w.paramsRowsSig.Set(paramsToRowStates(parsed))
					w.mutateActiveRequestUI(func(req *apitesting.Request) {
						req.Params = parsed
					}, false)
				}).
				Style(s.Width(s.Fill), s.Grow(1), s.Font(mygoui.MonoFont), s.FontSize(12.5))
		}, func() {
			w.renderParamsTable()
		})
	})
}

func (w *workbench) renderHeadersTab() {
	bulkLabelMemo := ui.NewMemo(func() string {
		if w.headersBulkSig.Get() {
			return "表格编辑"
		}
		return "批量编辑"
	})

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
			ui.Text("请求头 (Headers，同名优先覆盖集合公共请求头)").Style(
				s.FontSize(12),
				s.TextColor(s.Palette.TextMuted),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
			ui.Show(func() bool { return !w.headersBulkSig.Get() }, func() {
				mygoui.Button("+ 添加请求头", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					OnClick: w.addHeaderRowUI,
				})
			})
			smallReactiveButton(bulkLabelMemo, nil, func() {
				if w.headersBulkSig.Peek() {
					parsed := ParseHeadersText(w.headersTextSig.Peek(), rowStatesToHeaders(w.headersRowsSig.Peek()))
					w.headersRowsSig.Set(headersToRowStates(parsed))
					w.headersBulkSig.Set(false)
				} else {
					w.headersTextSig.Set(FormatHeadersText(rowStatesToHeaders(w.headersRowsSig.Peek())))
					w.headersBulkSig.Set(true)
				}
			})
		})

		ui.Show(w.headersBulkSig, func() {
			ui.TextArea(w.headersTextSig).
				Placeholder("Accept: application/json\nAuthorization: Bearer {{token}}\n# X-Debug: 1").
				Lines(8, 20).
				Label("请求头批量编辑").
				OnChange(func() {
					val := w.headersTextSig.Peek()
					parsed := ParseHeadersText(val, rowStatesToHeaders(w.headersRowsSig.Peek()))
					w.headersRowsSig.Set(headersToRowStates(parsed))
					w.mutateActiveRequestUI(func(req *apitesting.Request) {
						req.Headers = parsed
					}, false)
				}).
				Style(s.Width(s.Fill), s.Grow(1), s.Font(mygoui.MonoFont), s.FontSize(12.5))
		}, func() {
			w.renderHeadersTable(
				w.headersRowsSig,
				w.commitHeaderRowsUI,
				w.removeHeaderRowUI,
				"例如 X-Trace-Id",
				"例如 {{traceId}}",
				"请求头表",
			)
		})
	})
}

func (w *workbench) renderBodyTab() {
	isTextBodyMemo := ui.NewMemo(func() bool {
		m := w.bodyModeSig.Get()
		return m == "json" || m == "text" || m == "xml" || m == "graphql"
	})

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
		// Body Mode Selector + Format/Minify/Find
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
			ui.Text("Body 模式").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoShrink(true))
			ui.SelectNamed(w.bodyModeSig, bodyModeValues, bodyModeLabel).
				Label("Body 模式").
				OnChange(func() {
					val := normalizeBodyMode(w.bodyModeSig.Peek())
					w.reqBodyBuf.SetLanguage(syntaxLanguageForBodyMode(val))
					w.reqBodyState.Refresh()
					w.mutateActiveRequestUI(func(req *apitesting.Request) {
						req.BodyType = val
					}, false)
				}).
				Style(s.Width(210), s.NoShrink(true))
			ui.Box().Style(s.Grow(1), s.MinWidth(0))
			ui.Show(isTextBodyMemo, func() {
				mygoui.Button("格式化", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					OnClick: w.formatRequestJSONUI,
				})
				mygoui.Button("压缩", mygoui.ButtonProps{
					Variant: mygoui.BtnText,
					Size:    mygoui.SizeSmall,
					OnClick: w.minifyRequestJSONUI,
				})
				mygoui.Button("查找", mygoui.ButtonProps{
					Variant: mygoui.BtnText,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Search(),
					OnClick: func() {
						w.reqBodyState.Run(editor.Find)
					},
				})
			})
		})

		ui.DynamicOn(w.bodyModeSig.Get, func(mode string) {
			switch mode {
			case "none":
				mygoui.EmptyState(lucide.FileText(), "无请求体 (none)", "选择 JSON、Form、Multipart、XML、纯文本或 GraphQL 以编辑请求体", nil)
			case "form":
				ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
						ui.Text("表单字段 (application/x-www-form-urlencoded)").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.MinWidth(0))
						mygoui.Button("+ 添加字段", mygoui.ButtonProps{
							Variant: mygoui.BtnDefault,
							Size:    mygoui.SizeSmall,
							OnClick: func() { w.addFormFieldRowUI("text") },
						})
					})
					w.renderFormFieldsTable(false)
				})
			case "multipart":
				ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
						ui.Text("多部分表单 (multipart/form-data，发送时自动生成 boundary)").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.MinWidth(0))
						mygoui.Button("+ 文本字段", mygoui.ButtonProps{
							Variant: mygoui.BtnDefault,
							Size:    mygoui.SizeSmall,
							OnClick: func() { w.addFormFieldRowUI("text") },
						})
						mygoui.Button("+ 文件字段", mygoui.ButtonProps{
							Variant: mygoui.BtnFilled,
							Size:    mygoui.SizeSmall,
							Icon:    lucide.Paperclip(),
							OnClick: func() { w.addFormFieldRowUI("file") },
						})
					})
					w.renderFormFieldsTable(true)
				})
			case "graphql":
				ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
					ui.Text("GraphQL Query").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					ui.Box().Style(
						s.Width(s.Fill),
						s.Grow(2),
						s.MinHeight(120),
						s.Radius(8),
						s.BorderWidth(1),
						s.BorderColor(s.Palette.Border),
						s.Background(s.Palette.Surface),
						s.Overflow(s.Clip),
					).Children(func() {
						editor.View(w.reqBodyState).Style(s.Width(s.Fill), s.Height(s.Fill))
					})
					ui.Text("GraphQL Variables (JSON)").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					ui.Box().Style(
						s.Width(s.Fill),
						s.Grow(1),
						s.MinHeight(90),
						s.Radius(8),
						s.BorderWidth(1),
						s.BorderColor(s.Palette.Border),
						s.Background(s.Palette.Surface),
						s.Overflow(s.Clip),
					).Children(func() {
						editor.View(w.gqlVarsState).Style(s.Width(s.Fill), s.Height(s.Fill))
					})
				})
			default:
				ui.Box().Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.MinHeight(160),
					s.Radius(8),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Border),
					s.Background(s.Palette.Surface),
					s.Overflow(s.Clip),
				).Children(func() {
					editor.View(w.reqBodyState).Style(s.Width(s.Fill), s.Height(s.Fill))
				})
			}
		})
	})
}

func (w *workbench) renderAuthTab() {
	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		mygoui.SectionCard("请求认证 (Auth)", "配置 Bearer Token、Basic Auth 或 API Key；支持 {{变量}} 占位符", func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Text("认证方式").Style(s.Width(72), s.NoShrink(true), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
				ui.SelectNamed(w.authTypeSig, authModeValues, authModeLabel).
					Label("请求认证方式").
					OnChange(func() {
						val := normalizeAuthType(w.authTypeSig.Peek())
						w.setActiveAuthUI(func(a *apitesting.AuthConfig) { a.Type = val })
					}).
					Style(s.Grow(1), s.MinWidth(0))
			})

			ui.DynamicOn(w.authTypeSig.Get, func(mode string) {
				switch mode {
				case "bearer":
					ui.Column().Style(s.Gap(4), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Text("Bearer Token").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
						ui.TextInput(w.authTokenSig).
							Placeholder("例如 {{token}} 或实际访问令牌").
							Label("Bearer Token").
							OnChange(func() {
								val := w.authTokenSig.Peek()
								w.setActiveAuthUI(func(a *apitesting.AuthConfig) { a.Token = val })
							}).
							Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12.5))
					})
				case "basic":
					ui.Column().Style(s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Column().Style(s.Gap(4), s.AlignSelf(s.Stretch)).Children(func() {
							ui.Text("用户名").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
							ui.TextInput(w.authUserSig).
								Placeholder("用户名").
								Label("Basic 用户名").
								OnChange(func() {
									val := w.authUserSig.Peek()
									w.setActiveAuthUI(func(a *apitesting.AuthConfig) { a.Username = val })
								}).
								Style(s.Width(s.Fill), s.FontSize(12.5))
						})
						ui.Column().Style(s.Gap(4), s.AlignSelf(s.Stretch)).Children(func() {
							ui.Text("密码").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
							ui.TextInput(w.authPassSig).
								Placeholder("密码或 {{password}}").
								Password(true).
								Label("Basic 密码").
								OnChange(func() {
									val := w.authPassSig.Peek()
									w.setActiveAuthUI(func(a *apitesting.AuthConfig) { a.Password = val })
								}).
								Style(s.Width(s.Fill), s.FontSize(12.5))
						})
					})
				case "apikey":
					ui.Column().Style(s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Row().Style(s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
							ui.Column().Style(s.Gap(4), s.Grow(1), s.MinWidth(0)).Children(func() {
								ui.Text("Key 名称").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
								ui.TextInput(w.authKeySig).
									Placeholder("X-API-Key").
									Label("API Key 名称").
									OnChange(func() {
										val := w.authKeySig.Peek()
										w.setActiveAuthUI(func(a *apitesting.AuthConfig) { a.Key = val })
									}).
									Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12.5))
							})
							ui.Column().Style(s.Gap(4), s.Width(130), s.NoShrink(true)).Children(func() {
								ui.Text("传递位置").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
								ui.SelectNamed(w.authInSig, apiKeyInValues, apiKeyInLabel).
									Label("API Key 传递位置").
									OnChange(func() {
										val := normalizeAPIKeyIn(w.authInSig.Peek())
										w.setActiveAuthUI(func(a *apitesting.AuthConfig) { a.In = val })
									}).
									Style(s.Width(s.Fill))
							})
						})
						ui.Column().Style(s.Gap(4), s.AlignSelf(s.Stretch)).Children(func() {
							ui.Text("Value 值").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
							ui.TextInput(w.authValSig).
								Placeholder("{{apiKey}}").
								Label("API Key 值").
								OnChange(func() {
									val := w.authValSig.Peek()
									w.setActiveAuthUI(func(a *apitesting.AuthConfig) { a.Value = val })
								}).
								Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12.5))
						})
					})
				case "inherit":
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Text("将继承当前集合的默认认证配置。").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.MinWidth(0))
						mygoui.Button("编辑集合认证", mygoui.ButtonProps{
							Variant: mygoui.BtnDefault,
							Size:    mygoui.SizeSmall,
							OnClick: func() { w.colSettingsOpenSig.Set(true) },
						})
					})
				default:
					ui.Text("当前请求不附加认证头。").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				}
			})
		})
	})
}

func (w *workbench) renderAssertionsTab() {
	ui.SplitVerticalPercent(w.assertSplitPctSig, func() {
		// Top: Assertions Table
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(6), s.Padding(0, 0, 6, 0)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
				ui.Text("响应断言 (Assertions)").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
				mygoui.Button("+ 状态码 200", mygoui.ButtonProps{
					Variant: mygoui.BtnText,
					Size:    mygoui.SizeSmall,
					OnClick: func() { w.addAssertionRowUI("status", "", "equals", "200") },
				})
				mygoui.Button("+ 耗时 < 1s", mygoui.ButtonProps{
					Variant: mygoui.BtnText,
					Size:    mygoui.SizeSmall,
					OnClick: func() { w.addAssertionRowUI("response_time", "", "less_than", "1000") },
				})
				mygoui.Button("+ 添加断言", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					OnClick: func() { w.addAssertionRowUI("json", "$.ok", "equals", "true") },
				})
			})
			w.renderAssertionsTable()
		})
	}, func() {
		// Bottom: Post-Response Variable Extracts Table
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(6), s.Padding(6, 0, 0, 0)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
				ui.Text("响应变量提取 (Post-Response Vars)").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
				mygoui.Button("+ 添加提取规则", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					OnClick: w.addExtractRowUI,
				})
			})
			w.renderVarExtractsTable()
		})
	}).Limits(ui.SplitLimits{FirstMin: 140, SecondMin: 130}).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
}

func (w *workbench) renderEnvTab() {
	envIDsMemo := ui.NewMemoFunc(func() []string {
		envs := w.draftEnvsSig.Get()
		ids := make([]string, 0, len(envs))
		for _, e := range envs {
			ids = append(ids, e.ID)
		}
		return ids
	}, nil)
	envNameByID := func(id string) string {
		for _, e := range w.draftEnvsSig.Get() {
			if e.ID == id {
				return firstNonEmpty(e.Name, "未命名环境")
			}
		}
		return "选择环境"
	}
	noDelEnvMemo := ui.NewMemo(func() bool { return len(w.draftEnvsSig.Get()) <= 1 })

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
		// Env selector & actions
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
			ui.SelectNamed(w.activeEnvSig, envIDsMemo, envNameByID).
				Label("当前环境").
				OnChange(func() { w.selectEnvironmentUI(w.activeEnvSig.Peek()) }).
				Style(s.Grow(1), s.MinWidth(0))
			mygoui.Button("+ 环境", mygoui.ButtonProps{
				Variant: mygoui.BtnDefault,
				Size:    mygoui.SizeSmall,
				OnClick: w.addEnvironmentUI,
			})
			smallReactiveButton(ui.NewMemo(func() string { return "删除" }), noDelEnvMemo, w.deleteEnvironmentUI)
			mygoui.Button("保存变量", mygoui.ButtonProps{
				Variant: mygoui.BtnPrimary,
				Size:    mygoui.SizeSmall,
				Icon:    lucide.Save(),
				OnClick: w.saveEnvironmentsUI,
			})
		})

		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
			ui.Text("环境名称").Style(s.Width(64), s.NoShrink(true), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
			ui.TextInput(w.envNameSig).
				Placeholder("例如：开发环境 / 生产环境").
				Label("环境名称").
				OnChange(func() { w.setActiveEnvNameUI(w.envNameSig.Peek()) }).
				Style(s.Grow(1), s.MinWidth(0), s.FontSize(12.5))
		})

		// Split Env Vars (top) & Collection Vars (bottom) with Secret mask toggles
		ui.SplitVerticalPercent(w.varsSplitPctSig, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(6), s.Padding(0, 0, 6, 0)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
					ui.Text("当前环境变量（优先覆盖集合变量）").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
					mygoui.Button("+ 添加环境变量", mygoui.ButtonProps{
						Variant: mygoui.BtnDefault,
						Size:    mygoui.SizeSmall,
						OnClick: w.addEnvVarRowUI,
					})
				})
				w.renderVariablesTable(w.envVarRowsSig, w.commitEnvVarRowsUI, w.removeEnvVarRowUI, "例如 token", "例如 dev-123 或 fancun-{{$timestamp}}", "环境变量表")
			})
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(6), s.Padding(6, 0, 0, 0)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
					ui.Text("集合共享变量（集合内所有环境生效）").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
					mygoui.Button("+ 添加集合变量", mygoui.ButtonProps{
						Variant: mygoui.BtnDefault,
						Size:    mygoui.SizeSmall,
						OnClick: w.addColVarRowUI,
					})
				})
				w.renderVariablesTable(w.colVarRowsSig, w.commitColVarRowsUI, w.removeColVarRowUI, "例如 baseUrl", "例如 https://api.example.com", "集合变量表")
			})
		}).Limits(ui.SplitLimits{FirstMin: 140, SecondMin: 130}).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
	})
}

func (w *workbench) renderSettingsTab() {
	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			mygoui.SectionCard("请求执行设置 (Request Settings)", "控制单次请求的超时时间、重定向跟随与 TLS 证书校验", func() {
				ui.Row().Style(s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Text("超时时间 (秒)").Style(s.Width(120), s.NoShrink(true), s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
					ui.TextInput(w.settingsTimeoutSig).
						Placeholder("30 (范围 1-120)").
						Label("请求超时秒数").
						OnChange(w.commitSettingsUI).
						Style(s.Width(120), s.Font(mygoui.MonoFont), s.FontSize(12.5))
					ui.Text("默认 30 秒，SSE 仅用于连接与响应头超时").Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.MinWidth(0))
				})

				ui.Row().Style(s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Switch(w.settingsFollowRedirectSig, "自动跟随 HTTP 重定向 (301/302/307/308)").
						Label("自动跟随重定向").
						OnChange(w.commitSettingsUI)
				})

				ui.Row().Style(s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Switch(w.settingsInsecureSig, "跳过 TLS/HTTPS 证书校验 (InsecureSkipVerify / curl -k)").
						Label("跳过 TLS 证书校验").
						OnChange(w.commitSettingsUI)
				})
			})

			mygoui.SectionCard("请求备注 (Notes)", "记录接口说明或联调注意事项", func() {
				ui.TextArea(w.notesSig).
					Placeholder("输入接口备注...").
					Lines(4, 10).
					Label("请求备注").
					OnChange(w.commitSettingsUI).
					Style(s.Width(s.Fill), s.FontSize(12.5))
			})
		})
	})
}

func (w *workbench) renderGitIOTab() {
	gitSummaryMemo := ui.NewMemo(func() string {
		return FormatGitStatusSummary(w.gitStatusSig.Get(), w.gitBusySig.Get())
	})

	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			mygoui.SectionCard("Git 仓库同步", "双向同步集合至本地 Git 仓库（密钥变量与 Auth 密钥自动脱敏）", func() {
				ui.Column().Style(s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Text("本地仓库目录").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.TextInput(w.gitRepoPathSig).
							Placeholder(`例如：D:\repos\api-collections`).
							Label("本地仓库目录").
							Style(s.Grow(1), s.MinWidth(0), s.Font(mygoui.MonoFont), s.FontSize(12))
						mygoui.Button("选择目录", mygoui.ButtonProps{
							Variant: mygoui.BtnDefault,
							Size:    mygoui.SizeSmall,
							Icon:    lucide.FolderOpen(),
							OnClick: w.pickGitRepoDir,
						})
					})

					ui.Text("远端地址（可选）").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					ui.TextInput(w.gitRemoteSig).
						Placeholder("https://... 或 git@...").
						Label("远端地址").
						Style(s.Width(s.Fill), s.Font(mygoui.MonoFont), s.FontSize(12))

					ui.Text("提交说明（提交推送时使用）").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					ui.TextInput(w.gitCommitMsgSig).
						Placeholder("留空则自动生成提交说明").
						Label("提交说明").
						Style(s.Width(s.Fill), s.FontSize(12))

					ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
						smallReactiveButton(ui.NewMemo(func() string { return "保存配置" }), w.gitBusySig, func() {
							w.configureGit(w.gitRepoPathSig.Peek(), w.gitRemoteSig.Peek())
						})
						smallReactiveButton(ui.NewMemo(func() string { return "刷新状态" }), w.gitBusySig, w.refreshGitStatus)
						smallReactiveButton(ui.NewMemo(func() string { return "拉取 (Pull)" }), w.gitBusySig, w.gitPull)
						smallReactiveButton(ui.NewMemo(func() string { return "提交推送 (Push)" }), w.gitBusySig, func() {
							msg := w.gitCommitMsgSig.Peek()
							w.gitCommitMsgSig.Set("")
							w.gitCommitPush(msg)
						})
					})

					ui.Column().Style(
						s.Padding(8, 10),
						s.Radius(6),
						s.Background(s.Palette.Background),
						s.BorderWidth(1),
						s.BorderColor(s.Palette.Border),
						s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Text(gitSummaryMemo).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.TextColor(s.Palette.Text))
					})
				})
			})

			mygoui.SectionCard("导入 / 导出", "支持 Postman / Fancun JSON / Bruno .bru 文件或目录", func() {
				ui.Column().Style(s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Text("导入路径").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.TextInput(w.importPathSig).
							Placeholder("选择待导入的文件或 Bruno 目录").
							Label("导入路径").
							Style(s.Grow(1), s.MinWidth(0), s.Font(mygoui.MonoFont), s.FontSize(12))
						mygoui.Button("选文件", mygoui.ButtonProps{
							Variant: mygoui.BtnDefault,
							Size:    mygoui.SizeSmall,
							OnClick: func() { w.pickImportFile(false) },
						})
						mygoui.Button("选目录", mygoui.ButtonProps{
							Variant: mygoui.BtnDefault,
							Size:    mygoui.SizeSmall,
							OnClick: func() { w.pickImportFile(true) },
						})
						smallReactiveButton(ui.NewMemo(func() string { return "导入" }), w.ioBusySig, func() {
							w.importRequests(w.importPathSig.Peek())
						})
					})

					ui.Text("导出路径（导出当前集合为 JSON）").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.TextInput(w.exportPathSig).
							Placeholder(`例如：D:\exports\collection.json`).
							Label("导出路径").
							Style(s.Grow(1), s.MinWidth(0), s.Font(mygoui.MonoFont), s.FontSize(12))
						mygoui.Button("浏览...", mygoui.ButtonProps{
							Variant: mygoui.BtnDefault,
							Size:    mygoui.SizeSmall,
							OnClick: w.pickExportFile,
						})
						smallReactiveButton(ui.NewMemo(func() string { return "导出" }), w.ioBusySig, func() {
							w.exportCollection(w.exportPathSig.Peek())
						})
					})
				})
			})
		})
	})
}
