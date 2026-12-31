package apitestingui

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"fancun/internal/apitesting"
	"fancun/internal/mygoui"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/code"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/nav"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

const (
	editorTabParams = iota
	editorTabHeaders
	editorTabBody
	editorTabAuth
	editorTabAssertions
	editorTabEnv
	editorTabGitIO
)

const (
	respTabBody = iota
	respTabHeaders
	respTabAssertions
	respTabRunner
)

// Deps supplies the backend API testing service and optional clipboard helper.
type Deps struct {
	API      *apitesting.Service
	CopyText func(string) bool
}

type kvRow struct {
	ID      string
	Enabled bool
	Key     string
	Value   string
	Type    string
	Secret  bool
}

type runnerRow struct {
	RequestID  string
	Method     string
	Name       string
	OK         bool
	StatusCode int
	StatusText string
	DurationMs int64
	Passed     int
	Failed     int
	Error      string
}

type workbench struct {
	deps   Deps
	toasts mygoui.ToastQueue

	mu                sync.Mutex
	win               *mygo.Window
	closed            bool
	status            apitesting.Status
	draft             *apitesting.Collection
	activeCollection  string
	activeRequest     string
	activeEnv         string
	activeEditorTab   int
	activeRespTab     int
	dirty             bool
	runningReq        bool
	runningStartedAt  time.Time
	activeRunID       string
	pollStop          chan struct{}
	runningCollection bool
	gitBusy           bool
	ioBusy            bool
	responses         map[string]apitesting.RunResult
	runnerResult      *apitesting.CollectionRunResult
	gitStatus         *apitesting.GitStatus
	editorRev         uint64
	respRev           uint64

	// UI-thread buffers synchronized from model revisions inside render().
	syncedEditorRev uint64
	syncedRespRev   uint64

	uiCollectionID    string
	uiEnvID           string
	uiFilterQuery     string
	uiEditorTab       int
	uiRespTab         int
	uiMethod          string
	uiURL             string
	uiReqName         string
	uiReqFolder       string
	uiParamsText      string
	uiHeadersText     string
	uiParamRows       []kvRow
	uiHeaderRows      []kvRow
	uiParamsBulk      bool
	uiHeadersBulk     bool
	uiBodyMode        string
	uiBodyText        string
	uiGraphQLVarsText string
	uiAuthType        string
	uiAuthToken       string
	uiAuthUser        string
	uiAuthPass        string
	uiAuthKey         string
	uiAuthVal         string
	uiAuthIn          string
	uiAssertionsText  string
	uiVarExtractsText string

	uiEnvName     string
	uiEnvVarsText string
	uiColVarsText string
	uiEnvVarRows  []kvRow
	uiColVarRows  []kvRow
	uiEnvVarsBulk bool
	uiColVarsBulk bool

	uiGitRepoPath  string
	uiGitRemote    string
	uiGitCommitMsg string
	uiImportPath   string
	uiExportPath   string

	uiRespBody         string
	uiRespPrettyBody   string
	uiRespIsJSON       bool
	uiRespHeaders      string
	uiRespHighlight    bool
	uiShowEnvQuickPop  bool
	uiSSEEvents        []sseEventItem
	uiSSERawMode       bool
	uiSSEChronological bool
	uiSSEHidePing      bool
	uiSSEExpanded      map[int]bool
}

// NewView constructs the MyGo + Lobe MyGo API Testing workbench view and lifecycle hooks.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	wb := newWorkbench(deps)
	content = ui.View(wb.render)

	bindWindow = func(win *mygo.Window) {
		wb.mu.Lock()
		wb.win = win
		wb.mu.Unlock()
	}

	refresh = func() {
		wb.mu.Lock()
		closed := wb.closed
		dirty := wb.dirty
		wb.mu.Unlock()
		if closed || dirty {
			return
		}
		wb.loadInitialState()
	}

	cleanup = func() {
		wb.dispose()
	}

	return content, bindWindow, refresh, cleanup
}

func newWorkbench(deps Deps) *workbench {
	w := &workbench{
		deps:            deps,
		activeEditorTab: editorTabParams,
		activeRespTab:   respTabBody,
		responses:       make(map[string]apitesting.RunResult),
		uiMethod:        "GET",
		uiBodyMode:      "none",
		uiAuthType:      "none",
		uiAuthIn:        "header",
		uiRespHighlight: true,
	}
	w.loadInitialState()
	return w
}

func (w *workbench) dispose() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	if w.pollStop != nil {
		close(w.pollStop)
		w.pollStop = nil
	}
	runID := w.activeRunID
	w.activeRunID = ""
	w.runningReq = false
	w.win = nil
	api := w.deps.API
	w.mu.Unlock()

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

func (w *workbench) invalidate() {
	mygoui.Invalidate(w.window())
}

func (w *workbench) notifyInfo(msg string) {
	w.toasts.Info(w.window(), msg)
}

func (w *workbench) notifySuccess(msg string) {
	w.toasts.Success(w.window(), msg)
}

func (w *workbench) notifyError(msg string) {
	w.toasts.Error(w.window(), msg)
}

// --- State Loading & Synchronization ---

func (w *workbench) loadInitialState() {
	if w.deps.API == nil {
		w.notifyError("API 测试服务未初始化")
		return
	}
	st := w.deps.API.Status()
	w.applyServiceStatus(st, st.ActiveCollectionID, "", "")
	if st.LastLoadError != "" {
		w.notifyError("加载警告：" + st.LastLoadError)
	}
}

func (w *workbench) applyServiceStatus(st apitesting.Status, preferColID, preferReqID, preferEnvID string) {
	w.mu.Lock()
	w.status = st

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

	w.draft = target
	w.dirty = false

	if target != nil {
		w.activeCollection = target.ID
		w.activeRequest = resolveRequestID(target, preferReqID)
		target.ActiveRequestID = w.activeRequest
		w.activeEnv = resolveEnvironmentID(target, preferEnvID)
		target.ActiveEnvironmentID = w.activeEnv
	} else {
		w.activeCollection = ""
		w.activeRequest = ""
		w.activeEnv = ""
	}
	w.gitStatus = nil
	hasGit := target != nil && strings.TrimSpace(target.Git.Path) != ""
	w.editorRev++
	w.respRev++
	w.mu.Unlock()

	w.invalidate()
	if hasGit {
		w.refreshGitStatus()
	}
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

// syncUIBuffers pulls model state into UI-thread editing buffers when editorRev/respRev advance.
func (w *workbench) syncUIBuffers() {
	w.mu.Lock()
	edRev := w.editorRev
	rsRev := w.respRev
	needEditor := edRev != w.syncedEditorRev
	needResp := rsRev != w.syncedRespRev

	if !needEditor && !needResp {
		w.mu.Unlock()
		return
	}

	var colCopy *apitesting.Collection
	if needEditor && w.draft != nil {
		c := cloneCollection(*w.draft)
		colCopy = &c
	}
	activeColID := w.activeCollection
	activeReqID := w.activeRequest
	activeEnvID := w.activeEnv
	activeEdTab := w.activeEditorTab
	activeRsTab := w.activeRespTab

	var respCopy *apitesting.RunResult
	if needResp && activeReqID != "" {
		if r, ok := w.responses[activeReqID]; ok {
			rc := r
			respCopy = &rc
		}
	}
	w.mu.Unlock()

	if needEditor {
		w.syncedEditorRev = edRev
		w.uiCollectionID = activeColID
		w.uiEnvID = activeEnvID
		w.uiEditorTab = activeEdTab

		if colCopy != nil {
			w.uiGitRepoPath = colCopy.Git.Path
			w.uiGitRemote = colCopy.Git.Remote
			w.uiColVarsText = FormatVariablesText(colCopy.Variables)
			w.uiColVarRows = variablesToKVRows(colCopy.Variables)

			var activeEnv *apitesting.Environment
			for i := range colCopy.Environments {
				if colCopy.Environments[i].ID == activeEnvID {
					e := colCopy.Environments[i]
					activeEnv = &e
					break
				}
			}
			if activeEnv != nil {
				w.uiEnvName = activeEnv.Name
				w.uiEnvVarsText = FormatVariablesText(activeEnv.Variables)
				w.uiEnvVarRows = variablesToKVRows(activeEnv.Variables)
			} else {
				w.uiEnvName = ""
				w.uiEnvVarsText = ""
				w.uiEnvVarRows = nil
			}

			var activeReq *apitesting.Request
			for i := range colCopy.Requests {
				if colCopy.Requests[i].ID == activeReqID {
					r := colCopy.Requests[i]
					activeReq = &r
					break
				}
			}
			w.loadRequestIntoBuffers(activeReq)
		} else {
			w.uiGitRepoPath = ""
			w.uiGitRemote = ""
			w.uiColVarsText = ""
			w.uiColVarRows = nil
			w.uiEnvName = ""
			w.uiEnvVarsText = ""
			w.uiEnvVarRows = nil
			w.loadRequestIntoBuffers(nil)
		}
	}

	if needResp {
		w.syncedRespRev = rsRev
		w.uiRespTab = activeRsTab
		if respCopy != nil {
			w.uiRespBody = respCopy.Body
			w.uiRespHeaders = FormatResponseHeaders(respCopy.Headers)
			if respCopy.Streaming {
				w.syncSSEEventsFromBody(respCopy.Body)
				w.uiRespPrettyBody = ""
				w.uiRespIsJSON = false
			} else {
				w.uiSSEEvents = nil
				w.uiRespIsJSON = mygoui.LooksLikeJSON(respCopy.Body)
				if w.uiRespIsJSON && len(respCopy.Body) <= 256*1024 {
					if pretty, ok := mygoui.FormatJSONLossless(respCopy.Body); ok {
						w.uiRespPrettyBody = pretty
					} else {
						w.uiRespPrettyBody = respCopy.Body
					}
				} else {
					w.uiRespPrettyBody = respCopy.Body
				}
			}
		} else {
			w.uiRespBody = ""
			w.uiRespPrettyBody = ""
			w.uiRespIsJSON = false
			w.uiRespHeaders = ""
			w.uiSSEEvents = nil
			w.uiSSEExpanded = nil
		}
	}
}

func (w *workbench) loadRequestIntoBuffers(req *apitesting.Request) {
	if req == nil {
		w.uiMethod = "GET"
		w.uiURL = ""
		w.uiReqName = ""
		w.uiReqFolder = ""
		w.uiParamsText = ""
		w.uiHeadersText = ""
		w.uiParamRows = nil
		w.uiHeaderRows = nil
		w.uiBodyMode = "none"
		w.uiBodyText = ""
		w.uiGraphQLVarsText = ""
		w.uiAuthType = "none"
		w.uiAuthToken = ""
		w.uiAuthUser = ""
		w.uiAuthPass = ""
		w.uiAuthKey = ""
		w.uiAuthVal = ""
		w.uiAuthIn = "header"
		w.uiAssertionsText = ""
		w.uiVarExtractsText = ""
		return
	}
	w.uiMethod = normalizeMethod(req.Method)
	w.uiURL = req.URL
	w.uiReqName = req.Name
	w.uiReqFolder = req.Folder
	w.uiParamsText = FormatParamsText(req.Params)
	w.uiHeadersText = FormatHeadersText(req.Headers)
	w.uiParamRows = paramsToKVRows(req.Params)
	w.uiHeaderRows = headersToKVRows(req.Headers)
	w.uiBodyMode = normalizeBodyMode(req.BodyType)
	w.uiBodyText = req.Body
	w.uiGraphQLVarsText = req.GraphQLVariables
	if req.Auth != nil {
		w.uiAuthType = normalizeAuthType(req.Auth.Type)
		w.uiAuthToken = req.Auth.Token
		w.uiAuthUser = req.Auth.Username
		w.uiAuthPass = req.Auth.Password
		w.uiAuthKey = req.Auth.Key
		w.uiAuthVal = req.Auth.Value
		w.uiAuthIn = normalizeAPIKeyIn(req.Auth.In)
	} else {
		w.uiAuthType = "none"
		w.uiAuthToken = ""
		w.uiAuthUser = ""
		w.uiAuthPass = ""
		w.uiAuthKey = ""
		w.uiAuthVal = ""
		w.uiAuthIn = "header"
	}
	w.uiAssertionsText = FormatAssertionsText(req.Assertions)
	w.uiVarExtractsText = FormatVarExtractsText(req.Vars)
}

// --- Model Mutations ---

func (w *workbench) mutateActiveRequest(fn func(*apitesting.Request), bumpRev bool) {
	w.mu.Lock()
	if w.draft == nil || w.activeRequest == "" {
		w.mu.Unlock()
		return
	}
	for i := range w.draft.Requests {
		if w.draft.Requests[i].ID == w.activeRequest {
			fn(&w.draft.Requests[i])
			w.draft.Requests[i].UpdatedAt = time.Now().Unix()
			w.dirty = true
			if bumpRev {
				w.editorRev++
			}
			break
		}
	}
	w.mu.Unlock()
}

func (w *workbench) setActiveAuth(fn func(*apitesting.AuthConfig)) {
	w.mutateActiveRequest(func(req *apitesting.Request) {
		if req.Auth == nil {
			req.Auth = &apitesting.AuthConfig{Type: "none", In: "header"}
		}
		fn(req.Auth)
		req.Auth.Type = normalizeAuthType(req.Auth.Type)
		req.Auth.In = normalizeAPIKeyIn(req.Auth.In)
	}, false)
}

func (w *workbench) setActiveEnvName(name string) {
	w.mu.Lock()
	if w.draft != nil {
		for i := range w.draft.Environments {
			if w.draft.Environments[i].ID == w.activeEnv {
				w.draft.Environments[i].Name = name
				w.draft.Environments[i].UpdatedAt = time.Now().Unix()
				w.dirty = true
				break
			}
		}
	}
	w.mu.Unlock()
}

func (w *workbench) setActiveEnvVars(text string) {
	w.mu.Lock()
	if w.draft != nil {
		for i := range w.draft.Environments {
			if w.draft.Environments[i].ID == w.activeEnv {
				w.draft.Environments[i].Variables = ParseVariablesText(text, w.draft.Environments[i].Variables)
				w.draft.Environments[i].UpdatedAt = time.Now().Unix()
				w.dirty = true
				break
			}
		}
	}
	w.mu.Unlock()
}

func (w *workbench) setCollectionVars(text string) {
	w.mu.Lock()
	if w.draft != nil {
		w.draft.Variables = ParseVariablesText(text, w.draft.Variables)
		w.dirty = true
	}
	w.mu.Unlock()
}

func (w *workbench) selectCollection(id string) {
	w.mu.Lock()
	if w.activeCollection == id && w.draft != nil {
		w.mu.Unlock()
		return
	}
	api := w.deps.API
	w.mu.Unlock()

	if api != nil {
		st := api.SetActiveCollection(id)
		w.applyServiceStatus(st, id, "", "")
	}
}

func (w *workbench) selectRequest(id string) {
	w.mu.Lock()
	if w.draft == nil || w.activeRequest == id {
		w.mu.Unlock()
		return
	}
	exists := false
	for _, r := range w.draft.Requests {
		if r.ID == id {
			exists = true
			break
		}
	}
	if !exists {
		w.mu.Unlock()
		return
	}
	w.activeRequest = id
	w.draft.ActiveRequestID = id
	w.editorRev++
	w.respRev++
	w.mu.Unlock()
	w.invalidate()
}

func (w *workbench) selectEnvironment(id string) {
	w.mu.Lock()
	if w.draft == nil || w.activeEnv == id {
		w.mu.Unlock()
		return
	}
	found := false
	for i := range w.draft.Environments {
		if w.draft.Environments[i].ID == id {
			w.activeEnv = id
			w.draft.ActiveEnvironmentID = id
			w.dirty = true
			w.editorRev++
			found = true
			break
		}
	}
	w.mu.Unlock()
	if found {
		w.invalidate()
	}
}

func (w *workbench) setEditorTab(tab int) {
	w.mu.Lock()
	w.activeEditorTab = tab
	w.editorRev++
	w.mu.Unlock()
	w.uiEditorTab = tab
	w.invalidate()
}

func (w *workbench) setResponseTab(tab int) {
	w.mu.Lock()
	w.activeRespTab = tab
	w.respRev++
	w.mu.Unlock()
	w.uiRespTab = tab
	w.invalidate()
}

// --- Collection / Request / Environment CRUD ---

func (w *workbench) createCollection() {
	if w.deps.API == nil {
		w.notifyError("API 测试服务未初始化")
		return
	}
	st := w.deps.API.NewCollection()
	if st.LastSaveError != "" {
		w.notifyError("创建集合失败：" + st.LastSaveError)
		return
	}
	w.applyServiceStatus(st, st.ActiveCollectionID, "", "")
	w.notifySuccess("已创建新集合")
}

func (w *workbench) deleteCollection() {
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
	w.applyServiceStatus(st, st.ActiveCollectionID, "", "")
	w.notifySuccess("已删除集合")
}

func (w *workbench) addRequest() {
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
	w.activeEditorTab = editorTabParams
	w.dirty = true
	w.editorRev++
	w.respRev++
	w.mu.Unlock()
	w.invalidate()
}

func (w *workbench) duplicateRequest(targetID string) {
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

	// Insert right after source request.
	next := make([]apitesting.Request, 0, len(w.draft.Requests)+1)
	next = append(next, w.draft.Requests[:idx+1]...)
	next = append(next, copied)
	next = append(next, w.draft.Requests[idx+1:]...)
	w.draft.Requests = next
	w.activeRequest = copied.ID
	w.draft.ActiveRequestID = copied.ID
	w.dirty = true
	w.editorRev++
	w.respRev++
	w.mu.Unlock()

	w.notifySuccess("已复制请求：" + copied.Name)
	w.invalidate()
}

func (w *workbench) deleteRequestByID(targetID string) {
	w.mu.Lock()
	if w.draft == nil {
		w.mu.Unlock()
		return
	}
	if targetID == "" {
		targetID = w.activeRequest
	}
	if targetID == "" {
		w.mu.Unlock()
		return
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
	w.dirty = true
	w.editorRev++
	w.respRev++
	w.mu.Unlock()

	w.notifyInfo("已删除请求（点击「保存」以持久化）")
	w.invalidate()
}

func (w *workbench) addEnvironment() {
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
	w.editorRev++
	w.mu.Unlock()

	w.notifyInfo("已新建环境，编辑后点击「保存变量」生效")
	w.invalidate()
}

func (w *workbench) deleteEnvironment() {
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
	w.editorRev++
	w.mu.Unlock()

	w.notifyInfo("已删除环境（点击「保存变量」以持久化）")
	w.invalidate()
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
	w.applyServiceStatus(st, colID, reqID, envID)
	w.notifySuccess("已保存集合")
	return true
}

func (w *workbench) saveEnvironments() {
	if w.saveCollection() {
		w.notifySuccess("环境变量已保存")
	}
}

// --- Execution (always off UI thread) ---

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
	pollStop := make(chan struct{})
	w.runningReq = true
	w.runningStartedAt = time.Now()
	w.activeRunID = runID
	w.pollStop = pollStop
	delete(w.responses, req.ID)
	w.activeRespTab = respTabBody
	w.respRev++
	runReq := apitesting.RunRequest{
		CollectionID:      w.draft.ID,
		EnvironmentID:     w.activeEnv,
		Request:           req,
		TimeoutSeconds:    30,
		RunID:             runID,
		Variables:         w.effectiveVariablesLocked(),
		CollectionAuth:    w.draft.Auth,
		CollectionHeaders: w.draft.Headers,
	}
	reqID := req.ID
	colID := w.draft.ID
	envID := w.activeEnv
	api := w.deps.API
	w.mu.Unlock()

	w.invalidate()

	pollDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(60 * time.Millisecond)
		defer ticker.Stop()
		lastUpdatedAt := int64(-1)
		lastBodyLen := -1
		lastStatus := -1
		lastHeartbeat := time.Now()
		for {
			select {
			case <-pollDone:
				return
			case <-pollStop:
				return
			case <-ticker.C:
				snap := api.RunSnapshot(runID)
				if !snap.OK || !snap.Running {
					continue
				}
				hasContent := snap.Result.StatusCode > 0 || snap.Result.BodySize > 0 || snap.Result.Streaming
				if !hasContent {
					if time.Since(lastHeartbeat) >= 250*time.Millisecond {
						lastHeartbeat = time.Now()
						w.invalidate()
					}
					continue
				}
				if snap.UpdatedAt == lastUpdatedAt && len(snap.Result.Body) == lastBodyLen && snap.Result.StatusCode == lastStatus {
					if time.Since(lastHeartbeat) >= 250*time.Millisecond {
						lastHeartbeat = time.Now()
						w.invalidate()
					}
					continue
				}
				lastHeartbeat = time.Now()
				w.mu.Lock()
				closed := w.closed
				sameRun := w.activeRunID == runID
				sameActive := w.activeRequest == reqID
				if !closed && sameRun {
					w.responses[reqID] = snap.Result
					if sameActive {
						w.respRev++
					}
				}
				w.mu.Unlock()
				if closed || !sameRun {
					return
				}
				lastUpdatedAt = snap.UpdatedAt
				lastBodyLen = len(snap.Result.Body)
				lastStatus = snap.Result.StatusCode
				if sameActive {
					w.invalidate()
				}
			}
		}
	}()

	go func() {
		res := api.Run(runReq)
		close(pollDone)

		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		if w.activeRunID == runID {
			w.runningReq = false
			w.activeRunID = ""
			w.pollStop = nil
		}
		w.responses[reqID] = res
		sameActive := w.activeRequest == reqID
		if sameActive {
			w.respRev++
		}
		extracted := len(res.ExtractedVariables) > 0
		isDirty := w.dirty
		w.mu.Unlock()

		if extracted && !isDirty {
			st := api.Status()
			w.applyServiceStatus(st, colID, reqID, envID)
		}
		if !res.OK && res.Error != "" {
			w.notifyError(firstNonEmpty(res.Message, "请求失败") + "：" + res.Error)
		} else {
			w.notifySuccess(firstNonEmpty(res.Message, "请求完成"))
		}
		w.invalidate()
	}()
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
	w.runningCollection = true
	w.runnerResult = nil
	w.activeRespTab = respTabRunner
	w.respRev++
	colReq := apitesting.CollectionRunRequest{
		CollectionID:   w.draft.ID,
		EnvironmentID:  w.activeEnv,
		TimeoutSeconds: 30,
		Variables:      w.effectiveVariablesLocked(),
		CollectionAuth: w.draft.Auth,
	}
	api := w.deps.API
	w.mu.Unlock()

	w.invalidate()

	go func() {
		res := api.RunCollection(colReq)
		w.applyRunnerResult(res)
	}()
}

func (w *workbench) applyRunnerResult(res apitesting.CollectionRunResult) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.runningCollection = false
	copied := res
	w.runnerResult = &copied
	w.respRev++
	w.mu.Unlock()

	if res.OK {
		w.notifySuccess(firstNonEmpty(res.Message, "批量运行完成"))
	} else {
		w.notifyError(firstNonEmpty(res.Message, "批量运行完成（存在失败项）"))
	}
	w.invalidate()
}

// --- Git & Import / Export (always off UI thread) ---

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

	w.invalidate()

	go func() {
		res := api.ConfigureGit(colID, strings.TrimSpace(repoPath), strings.TrimSpace(remote))
		st := api.Status()

		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.gitBusy = false
		w.gitStatus = &res
		w.mu.Unlock()

		if res.OK {
			w.applyServiceStatus(st, colID, reqID, envID)
			w.notifySuccess(firstNonEmpty(res.Message, "Git 配置完成"))
		} else {
			w.notifyError(firstNonEmpty(res.Error, res.Message, "Git 配置失败"))
		}
		w.invalidate()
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

	w.invalidate()

	go func() {
		res := api.GitStatus(colID)
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.gitBusy = false
		w.gitStatus = &res
		w.mu.Unlock()

		w.invalidate()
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

	w.invalidate()

	go func() {
		res := api.GitPull(colID)
		var st *apitesting.Status
		if res.OK {
			loaded := api.Status()
			st = &loaded
		}
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.gitBusy = false
		w.gitStatus = &res
		w.mu.Unlock()

		if st != nil {
			w.applyServiceStatus(*st, colID, reqID, envID)
		}
		if res.OK {
			w.notifySuccess(firstNonEmpty(res.Message, "Git 拉取完成"))
		} else {
			w.notifyError(firstNonEmpty(res.Error, res.Message, "Git 拉取失败"))
		}
		w.invalidate()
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

	w.invalidate()

	go func() {
		res := api.GitCommitPush(colID, strings.TrimSpace(commitMsg))
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.gitBusy = false
		w.gitStatus = &res
		w.mu.Unlock()

		if res.OK {
			w.notifySuccess(firstNonEmpty(res.Message, "Git 提交推送完成"))
		} else {
			w.notifyError(firstNonEmpty(res.Error, res.Message, "Git 提交推送失败"))
		}
		w.invalidate()
	}()
}

func (w *workbench) importRequests(path string) {
	if w.deps.API == nil {
		return
	}
	path = strings.TrimSpace(path)
	if path == "" {
		w.notifyError("请输入要导入的文件或目录路径")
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

	w.invalidate()

	go func() {
		res := api.ImportRequests(path, colID)
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.ioBusy = false
		w.mu.Unlock()

		if res.OK {
			w.applyServiceStatus(res.Status, res.Status.ActiveCollectionID, "", envID)
			w.notifySuccess(firstNonEmpty(res.Message, "导入完成"))
		} else {
			w.notifyError(firstNonEmpty(res.Error, res.Message, "导入失败"))
		}
		w.invalidate()
	}()
}

func (w *workbench) exportCollection(path string) {
	if w.deps.API == nil {
		return
	}
	path = strings.TrimSpace(path)
	if path == "" {
		w.notifyError("请输入导出目标文件路径")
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

	w.invalidate()

	go func() {
		res := api.ExportCollection(colID, path)
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.ioBusy = false
		w.mu.Unlock()

		msg := firstNonEmpty(res.Message, res.Error, "导出完成")
		if res.OK && res.Path != "" {
			msg = fmt.Sprintf("%s：%s", msg, res.Path)
		}
		if res.OK {
			w.notifySuccess(msg)
		} else {
			w.notifyError(msg)
		}
		w.invalidate()
	}()
}

// --- Formatting & Clipboard Actions ---

func (w *workbench) formatRequestJSON() {
	w.mu.Lock()
	var raw, mode string
	if w.draft != nil {
		for _, r := range w.draft.Requests {
			if r.ID == w.activeRequest {
				raw = r.Body
				mode = normalizeBodyMode(r.BodyType)
				break
			}
		}
	}
	w.mu.Unlock()

	if strings.TrimSpace(raw) == "" {
		w.notifyInfo("请求体为空")
		return
	}
	formatted, err := FormatJSON(raw)
	if err != nil {
		w.notifyError("JSON 格式无效：" + err.Error())
		return
	}
	w.mutateActiveRequest(func(req *apitesting.Request) {
		req.Body = formatted
		if mode == "none" {
			req.BodyType = "json"
		}
	}, true)
	w.notifySuccess("请求体 JSON 已格式化")
	w.invalidate()
}

func (w *workbench) formatResponseJSON() {
	w.mu.Lock()
	reqID := w.activeRequest
	res, ok := w.responses[reqID]
	w.mu.Unlock()

	if !ok || strings.TrimSpace(res.Body) == "" {
		w.notifyInfo("当前响应体为空")
		return
	}
	formatted, err := FormatJSON(res.Body)
	if err != nil {
		w.notifyError("响应内容不是有效的 JSON")
		return
	}
	w.mu.Lock()
	if cur, exists := w.responses[reqID]; exists {
		cur.Body = formatted
		w.responses[reqID] = cur
		w.respRev++
	}
	w.mu.Unlock()
	w.notifySuccess("响应 JSON 已格式化")
	w.invalidate()
}

func (w *workbench) copyResponseBody() {
	w.mu.Lock()
	var body string
	if res, ok := w.responses[w.activeRequest]; ok {
		body = res.Body
	}
	w.mu.Unlock()

	if body == "" {
		w.notifyError("没有可复制的响应内容")
		return
	}
	if w.deps.CopyText == nil {
		w.notifyError("剪贴板能力未配置")
		return
	}
	if w.deps.CopyText(body) {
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

func (w *workbench) clearResponse() {
	w.mu.Lock()
	if w.activeRequest != "" {
		delete(w.responses, w.activeRequest)
		w.respRev++
	}
	w.mu.Unlock()
	w.invalidate()
}

func (w *workbench) appendAssertionPreset(line string) {
	w.mu.Lock()
	if w.draft != nil {
		for i := range w.draft.Requests {
			if w.draft.Requests[i].ID == w.activeRequest {
				cur := FormatAssertionsText(w.draft.Requests[i].Assertions)
				if strings.TrimSpace(cur) != "" {
					cur += "\n"
				}
				cur += line
				w.draft.Requests[i].Assertions = ParseAssertionsText(cur, w.draft.Requests[i].Assertions)
				w.draft.Requests[i].UpdatedAt = time.Now().Unix()
				w.dirty = true
				w.editorRev++
				break
			}
		}
	}
	w.mu.Unlock()
	w.invalidate()
}

// --- View Snapshot ---

type viewSnapshot struct {
	collections       []apitesting.Collection
	draft             *apitesting.Collection
	activeCollection  string
	activeRequest     string
	activeEnv         string
	dirty             bool
	runningReq        bool
	runningStartedAt  time.Time
	runningCollection bool
	gitBusy           bool
	ioBusy            bool
	response          *apitesting.RunResult
	runnerResult      *apitesting.CollectionRunResult
	gitStatus         *apitesting.GitStatus
}

func (w *workbench) snapshot() viewSnapshot {
	w.mu.Lock()
	defer w.mu.Unlock()

	snap := viewSnapshot{
		collections:       append([]apitesting.Collection(nil), w.status.Collections...),
		activeCollection:  w.activeCollection,
		activeRequest:     w.activeRequest,
		activeEnv:         w.activeEnv,
		dirty:             w.dirty,
		runningReq:        w.runningReq,
		runningStartedAt:  w.runningStartedAt,
		runningCollection: w.runningCollection,
		gitBusy:           w.gitBusy,
		ioBusy:            w.ioBusy,
	}
	if w.draft != nil {
		c := cloneCollection(*w.draft)
		snap.draft = &c
	}
	if w.activeRequest != "" {
		if r, ok := w.responses[w.activeRequest]; ok {
			rc := r
			snap.response = &rc
		}
	}
	if w.runnerResult != nil {
		rr := *w.runnerResult
		rr.Items = append([]apitesting.CollectionRunItem(nil), w.runnerResult.Items...)
		snap.runnerResult = &rr
	}
	if w.gitStatus != nil {
		gs := *w.gitStatus
		gs.Files = append([]string(nil), w.gitStatus.Files...)
		snap.gitStatus = &gs
	}
	return snap
}

// --- MyGo + Lobe MyGo Immediate-Mode Render Tree ---

func (w *workbench) render(c *ui.Context) {
	mygoui.ApplyPreset(c, mygoui.PresetAPITesting)
	tk := mygoui.Tokens(c)
	w.syncUIBuffers()

	if c.Shortcut(ui.Cmd, ui.KeyS) {
		w.saveCollection()
	}
	if c.Shortcut(ui.Cmd, ui.KeyEnter) {
		w.sendRequest()
	}

	snap := w.snapshot()

	ui.Row(c).Fill().AlignItems(ui.Stretch).Background(tk.BgLayout).Clip().Children(func() {
		w.renderSidebar(c, tk, snap)
		mygoui.DividerV(c)
		w.renderMainPane(c, tk, snap)
		w.toasts.FlushAndRender(c)
	})
}

func (w *workbench) renderSidebar(c *ui.Context, tk *theme.Tokens, snap viewSnapshot) {
	reqCount := 0
	if snap.draft != nil {
		reqCount = len(snap.draft.Requests)
	}

	colOpts := make([]field.SelectOption, 0, len(snap.collections))
	for _, col := range snap.collections {
		colOpts = append(colOpts, field.SelectOption{
			Value: col.ID,
			Label: firstNonEmpty(col.Name, "未命名集合"),
		})
	}

	envOpts := make([]field.SelectOption, 0)
	if snap.draft != nil {
		for _, env := range snap.draft.Environments {
			envOpts = append(envOpts, field.SelectOption{
				Value: env.ID,
				Label: firstNonEmpty(env.Name, "未命名环境"),
			})
		}
	}

	ui.Column(c).
		Width(256).
		Shrink(0).
		AlignSelf(ui.Stretch).
		Background(tk.BgContainerSecondary).
		Clip().
		Children(func() {
			// Header
			ui.Row(c).Padding(12, 12, 8, 12).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, lucide.Send()).FontSize(15).TextColor(tk.Primary).Shrink(0)
				ui.Text(c, "API 测试").FontSize(14).FontWeight(700).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()
				display.Tag(c, fmt.Sprintf("%d", reqCount), display.TagProps{Size: theme.Small})
			})

			// Collection selector & actions
			ui.Column(c).Padding(0, 12, 10, 12).Gap(6).Shrink(0).Children(func() {
				prevCol := w.uiCollectionID
				field.Select(c, &w.uiCollectionID, field.SelectProps{
					Options:     colOpts,
					Placeholder: "选择集合",
					Size:        theme.Small,
				}).AlignSelf(ui.Stretch)
				if w.uiCollectionID != prevCol && strings.TrimSpace(w.uiCollectionID) != "" {
					w.selectCollection(w.uiCollectionID)
				}

				ui.Row(c).Gap(6).Shrink(0).Children(func() {
					if action.Button(c, "+ 集合", action.ButtonProps{
						Variant: action.Default,
						Size:    theme.Small,
					}).Grow(1).Basis(0).MinWidth(0).Clicked() {
						w.createCollection()
					}
					if action.Button(c, "删除", action.ButtonProps{
						Variant: action.Text,
						Size:    theme.Small,
					}).Disabled(len(snap.collections) <= 1).Shrink(0).Clicked() {
						w.deleteCollection()
					}
				})

				batchLabel := "批量运行"
				if snap.runningCollection {
					batchLabel = "运行中..."
				}
				if action.Button(c, batchLabel, action.ButtonProps{
					Variant: action.Filled,
					Size:    theme.Small,
				}).AlignSelf(ui.Stretch).Disabled(snap.draft == nil || reqCount == 0 || snap.runningCollection).Clicked() {
					w.runCollectionBatch()
				}

				// Environment selector + quick edit toggle
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
						prevEnv := w.uiEnvID
						field.Select(c, &w.uiEnvID, field.SelectProps{
							Options:     envOpts,
							Placeholder: "选择环境",
							Size:        theme.Small,
							Disabled:    len(envOpts) == 0,
						}).AlignSelf(ui.Stretch)
						if w.uiEnvID != prevEnv && strings.TrimSpace(w.uiEnvID) != "" {
							w.selectEnvironment(w.uiEnvID)
						}
					})
					envBtnVar := action.Default
					if w.uiShowEnvQuickPop || w.uiEditorTab == editorTabEnv {
						envBtnVar = action.Filled
					}
					if action.Button(c, "环境", action.ButtonProps{
						Variant: envBtnVar,
						Size:    theme.Small,
					}).Shrink(0).Clicked() {
						w.uiShowEnvQuickPop = !w.uiShowEnvQuickPop
					}
				})

				// Quick Environment Editor Panel
				if w.uiShowEnvQuickPop && snap.draft != nil {
					ui.Column(c).
						Padding(8).
						Gap(6).
						Radius(tk.BorderRadius).
						Background(tk.FillQuaternary).
						Border(1, tk.BorderSecondary).
						Shrink(0).
						Children(func() {
							ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
								ui.Text(c, "快速编辑环境").FontSize(12).FontWeight(600).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()
								if action.Button(c, "保存", action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Shrink(0).Clicked() {
									w.saveEnvironments()
								}
								if action.Button(c, "完整", action.ButtonProps{Variant: action.Text, Size: theme.Small}).Shrink(0).Clicked() {
									w.uiShowEnvQuickPop = false
									w.setEditorTab(editorTabEnv)
								}
							})
							prevQuickVars := w.uiEnvVarsText
							field.TextArea(c, &w.uiEnvVarsText, field.TextAreaProps{
								Placeholder: "KEY=VALUE",
								MinRows:     3,
								MaxRows:     5,
							}).Font(mygoui.MonoFont).FontSize(12).Label("快速环境变量")
							if w.uiEnvVarsText != prevQuickVars {
								w.setActiveEnvVars(w.uiEnvVarsText)
							}
						})
				}
			})

			mygoui.DividerH(c)

			// Filter & + Request row
			ui.Row(c).Padding(8, 12, 6, 12).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					field.Input(c, &w.uiFilterQuery, field.InputProps{
						Placeholder: "筛选请求...",
						Prefix:      lucide.Search(),
						Size:        theme.Small,
					}).Label("筛选请求")
				})
				if action.Button(c, "+ 请求", action.ButtonProps{
					Variant: action.Primary,
					Size:    theme.Small,
				}).Shrink(0).Clicked() {
					w.addRequest()
				}
			})

			// Request list
			var reqs []apitesting.Request
			if snap.draft != nil {
				reqs = snap.draft.Requests
			}
			filtered := FilterRequests(reqs, w.uiFilterQuery)

			layout.ScrollArea(c, layout.ScrollAreaProps{Direction: layout.Vertical}, func() {
				ui.Column(c).Padding(4, 8, 8, 8).Gap(3).AlignSelf(ui.Stretch).Children(func() {
					if len(filtered) == 0 {
						display.Empty(c, display.EmptyProps{
							Icon:        lucide.Search(),
							Title:       "暂无匹配请求",
							Description: "尝试调整筛选条件或新建请求",
						})
						return
					}
					for _, req := range filtered {
						w.renderRequestListItem(c.Key(req.ID), tk, req, req.ID == snap.activeRequest, len(reqs) > 1)
					}
				})
			}).Grow(1).MinHeight(0).AlignSelf(ui.Stretch)

			mygoui.DividerH(c)

			// Bottom utility shortcuts
			ui.Row(c).Padding(8).Gap(4).Background(tk.BgLayout).Shrink(0).Children(func() {
				envVar := action.Text
				if w.uiEditorTab == editorTabEnv {
					envVar = action.Filled
				}
				if action.Button(c, "环境变量", action.ButtonProps{Variant: envVar, Size: theme.Small}).Grow(1).Basis(0).MinWidth(0).Clicked() {
					if w.uiEditorTab == editorTabEnv {
						w.setEditorTab(editorTabParams)
					} else {
						w.setEditorTab(editorTabEnv)
					}
				}
				syncVar := action.Text
				if w.uiEditorTab == editorTabGitIO {
					syncVar = action.Filled
				}
				if action.Button(c, "Git / 导入导出", action.ButtonProps{Variant: syncVar, Size: theme.Small}).Grow(1).Basis(0).MinWidth(0).Clicked() {
					if w.uiEditorTab == editorTabGitIO {
						w.setEditorTab(editorTabParams)
					} else {
						w.setEditorTab(editorTabGitIO)
					}
				}
			})
		})
}

func (w *workbench) renderRequestListItem(c *ui.Context, tk *theme.Tokens, req apitesting.Request, active bool, canDelete bool) {
	row := ui.Row(c).
		Padding(6, 8).
		Gap(6).
		AlignItems(ui.Center).
		Radius(tk.BorderRadius).
		AlignSelf(ui.Stretch).
		Cursor(ui.CursorPointer)

	switch {
	case active:
		row.Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder)
	case row.Hovered():
		row.Background(tk.FillTertiary).Border(1, ui.Transparent)
	default:
		row.Background(ui.Transparent).Border(1, ui.Transparent)
	}

	showActions := active || row.Hovered()
	method := normalizeMethod(req.Method)
	title := mygoui.SingleLineText(firstNonEmpty(req.Name, req.URL, "未命名请求"))
	folder := mygoui.SingleLineText(req.Folder)

	var dupClicked, delClicked bool
	row.Children(func() {
		if active {
			mygoui.AccentPill(c, tk.Primary, 18)
		} else {
			ui.Box(c).Width(3).Height(18).Shrink(0)
		}
		display.Tag(c, method, display.TagProps{
			Color: methodTagColor(method),
			Size:  theme.Small,
		}).Shrink(0)

		ui.Column(c).Gap(1).Grow(1).Basis(0).MinWidth(0).Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(tk.Text).SingleLine()
			if folder != "" {
				ui.Text(c, folder).FontSize(11).TextColor(tk.TextTertiary).SingleLine()
			}
		})

		if showActions {
			if action.ActionIcon(c, lucide.CopyPlus(), action.ActionIconProps{
				Size:  theme.Small,
				Title: "复制请求",
			}).Shrink(0).Clicked() {
				dupClicked = true
			}
			if canDelete {
				if action.ActionIcon(c, lucide.Trash2(), action.ActionIconProps{
					Size:   theme.Small,
					Danger: true,
					Title:  "删除请求",
				}).Shrink(0).Clicked() {
					delClicked = true
				}
			}
		}
	})

	switch {
	case dupClicked:
		w.duplicateRequest(req.ID)
	case delClicked:
		w.deleteRequestByID(req.ID)
	case row.Clicked():
		w.selectRequest(req.ID)
	}
}

func (w *workbench) renderMainPane(c *ui.Context, tk *theme.Tokens, snap viewSnapshot) {
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).AlignSelf(ui.Stretch).Clip().Children(func() {
		w.renderTopRequestBar(c, tk, snap)
		mygoui.ShimmerBar(c, "api-busy", snap.runningReq || snap.runningCollection, tk.Primary)
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Clip().Children(func() {
			w.renderRequestEditor(c, tk, snap)
			mygoui.DividerV(c)
			w.renderResponsePane(c, tk, snap)
		})
	})
}

func (w *workbench) renderTopRequestBar(c *ui.Context, tk *theme.Tokens, snap viewSnapshot) {
	hasReq := snap.draft != nil && snap.activeRequest != ""
	saveLabel := "保存"
	if snap.dirty {
		saveLabel = "保存 *"
	}

	ui.Row(c).
		Padding(10, 14).
		Gap(8).
		AlignItems(ui.Center).
		Background(tk.BgContainer).
		AlignSelf(ui.Stretch).
		Shrink(0).
		Children(func() {
			// Method Select
			ui.Box(c).Width(104).Shrink(0).Children(func() {
				prevMethod := w.uiMethod
				field.Select(c, &w.uiMethod, field.SelectProps{
					Options:  httpMethodOptions(),
					Disabled: !hasReq,
				}).AlignSelf(ui.Stretch)
				if w.uiMethod != prevMethod {
					val := normalizeMethod(w.uiMethod)
					w.uiMethod = val
					w.mutateActiveRequest(func(req *apitesting.Request) {
						req.Method = val
					}, false)
				}
			})

			// URL Input
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
				prevURL := w.uiURL
				urlEl := field.Input(c, &w.uiURL, field.InputProps{
					Placeholder: "输入请求地址，例如 {{baseUrl}}/get",
				}).Font(mygoui.MonoFont).Disabled(!hasReq).Label("请求地址")
				if w.uiURL != prevURL {
					val := w.uiURL
					w.mutateActiveRequest(func(req *apitesting.Request) {
						req.URL = val
					}, false)
				}
				if urlEl.Submitted() && hasReq && !snap.runningReq {
					w.sendRequest()
				}
			})

			// Send or Cancel button
			if snap.runningReq {
				stopBtn := action.Button(c, "停止", action.ButtonProps{
					Variant: action.Primary,
				}).Background(tk.Error).Border(1, tk.Error).Shrink(0)
				if stopBtn.Clicked() {
					w.stopRequest()
				}
			} else {
				if action.Button(c, "发送", action.ButtonProps{
					Variant: action.Primary,
				}).Disabled(!hasReq).Shrink(0).Clicked() {
					w.sendRequest()
				}
			}

			// Save button
			if action.Button(c, saveLabel, action.ButtonProps{
				Variant: action.Default,
			}).Disabled(snap.draft == nil).Shrink(0).Clicked() {
				w.saveCollection()
			}

			// Copy cURL button
			if action.Button(c, "cURL", action.ButtonProps{
				Variant: action.Default,
			}).Disabled(!hasReq).Shrink(0).Clicked() {
				w.copyCurlCommand()
			}

			// Export shortcut button
			if action.Button(c, "导出", action.ButtonProps{
				Variant: action.Text,
			}).Disabled(snap.draft == nil).Shrink(0).Clicked() {
				w.setEditorTab(editorTabGitIO)
			}
		})
}

func (w *workbench) renderRequestEditor(c *ui.Context, tk *theme.Tokens, snap viewSnapshot) {
	hasReq := snap.draft != nil && snap.activeRequest != ""

	paramCount := countEnabledKV(w.uiParamRows)
	headerCount := countEnabledKV(w.uiHeaderRows)
	assertCount := 0
	if snap.draft != nil {
		for _, r := range snap.draft.Requests {
			if r.ID == snap.activeRequest {
				for _, a := range r.Assertions {
					if a.Enabled {
						assertCount++
					}
				}
				break
			}
		}
	}
	paramTabLabel := "参数"
	if paramCount > 0 {
		paramTabLabel = fmt.Sprintf("参数 (%d)", paramCount)
	}
	headerTabLabel := "请求头"
	if headerCount > 0 {
		headerTabLabel = fmt.Sprintf("请求头 (%d)", headerCount)
	}
	assertTabLabel := "断言"
	if assertCount > 0 {
		assertTabLabel = fmt.Sprintf("断言 (%d)", assertCount)
	}

	editorTabs := []nav.TabItem{
		{Label: paramTabLabel},
		{Label: headerTabLabel},
		{Label: "Body"},
		{Label: "认证"},
		{Label: assertTabLabel},
		{Label: "环境"},
		{Label: "同步"},
	}

	ui.Column(c).
		Grow(1).
		Basis(0).
		MinWidth(0).
		AlignSelf(ui.Stretch).
		Background(tk.BgLayout).
		Clip().
		Children(func() {
			// Tab bar (horizontally scrollable if narrow so zero overflow)
			ui.Row(c).
				Padding(6, 10).
				Background(tk.BgContainer).
				AlignSelf(ui.Stretch).
				Shrink(0).
				Children(func() {
					ui.ScrollHorizontal(c).Scrollbars(false).Grow(1).MinWidth(0).Children(func() {
						prevTab := w.uiEditorTab
						nav.Tabs(c, &w.uiEditorTab, nav.TabsProps{
							Items:   editorTabs,
							Variant: nav.TabsRounded,
							Size:    theme.Small,
						}, nil)
						if w.uiEditorTab != prevTab {
							w.mu.Lock()
							w.activeEditorTab = w.uiEditorTab
							w.mu.Unlock()
						}
					})
				})

			mygoui.DividerH(c)

			// Tab Panel Content
			layout.ScrollArea(c, layout.ScrollAreaProps{Direction: layout.Vertical}, func() {
				ui.Column(c).Padding(12).Gap(10).AlignSelf(ui.Stretch).Children(func() {
					switch w.uiEditorTab {
					case editorTabParams:
						w.renderParamsTab(c, tk, hasReq)
					case editorTabHeaders:
						w.renderHeadersTab(c, tk, hasReq)
					case editorTabBody:
						w.renderBodyTab(c, tk, hasReq)
					case editorTabAuth:
						w.renderAuthTab(c, tk, hasReq)
					case editorTabAssertions:
						w.renderAssertionsTab(c, tk, hasReq)
					case editorTabEnv:
						w.renderEnvTab(c, tk, snap)
					case editorTabGitIO:
						w.renderGitIOTab(c, tk, snap)
					}
				})
			}).Grow(1).MinHeight(0).AlignSelf(ui.Stretch)
		})
}

func (w *workbench) renderParamsTab(c *ui.Context, tk *theme.Tokens, hasReq bool) {
	ui.Row(c).Gap(8).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
		ui.Column(c).Gap(4).Grow(1).Basis(0).MinWidth(0).Children(func() {
			ui.Text(c, "请求名称").FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).SingleLine()
			prevName := w.uiReqName
			field.Input(c, &w.uiReqName, field.InputProps{
				Placeholder: "请求名称",
				Size:        theme.Small,
			}).Disabled(!hasReq).Label("请求名称")
			if w.uiReqName != prevName {
				val := w.uiReqName
				w.mutateActiveRequest(func(req *apitesting.Request) {
					req.Name = val
				}, false)
			}
		})
		ui.Column(c).Gap(4).Width(132).Shrink(0).Children(func() {
			ui.Text(c, "分组目录").FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).SingleLine()
			prevFolder := w.uiReqFolder
			field.Input(c, &w.uiReqFolder, field.InputProps{
				Placeholder: "可选分组",
				Size:        theme.Small,
			}).Disabled(!hasReq).Label("分组目录")
			if w.uiReqFolder != prevFolder {
				val := strings.TrimSpace(w.uiReqFolder)
				w.mutateActiveRequest(func(req *apitesting.Request) {
					req.Folder = val
				}, false)
			}
		})
	})

	mygoui.SectionCard(c, "Query / Path 参数", "支持勾选启用/禁用，参数值支持 {{变量}}", func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
			if !w.uiParamsBulk {
				if action.Button(c, "+ 添加参数", action.ButtonProps{
					Variant: action.Default,
					Size:    theme.Small,
				}).Disabled(!hasReq).Shrink(0).Clicked() {
					w.uiParamRows = append(w.uiParamRows, kvRow{ID: newLocalID("prm"), Enabled: true, Type: "query"})
					w.commitParamRows()
				}
			}
			ui.Box(c).Grow(1).MinWidth(0)
			modeLabel := "批量编辑"
			if w.uiParamsBulk {
				modeLabel = "表格编辑"
			}
			if action.Button(c, modeLabel, action.ButtonProps{
				Variant: action.Text,
				Size:    theme.Small,
			}).Disabled(!hasReq).Shrink(0).Clicked() {
				if w.uiParamsBulk {
					w.uiParamRows = paramsToKVRows(ParseParamsText(w.uiParamsText, kvRowsToParams(w.uiParamRows)))
					w.uiParamsBulk = false
				} else {
					w.uiParamsText = FormatParamsText(kvRowsToParams(w.uiParamRows))
					w.uiParamsBulk = true
				}
			}
		})

		if w.uiParamsBulk {
			prevParams := w.uiParamsText
			field.TextArea(c, &w.uiParamsText, field.TextAreaProps{
				Placeholder: "page=1\nsize=20\n# debug=true",
				MinRows:     6,
				MaxRows:     16,
			}).Font(mygoui.MonoFont).FontSize(13).Disabled(!hasReq).Label("Query 参数")
			if w.uiParamsText != prevParams {
				val := w.uiParamsText
				w.mutateActiveRequest(func(req *apitesting.Request) {
					req.Params = ParseParamsText(val, req.Params)
				}, false)
				w.uiParamRows = paramsToKVRows(ParseParamsText(val, kvRowsToParams(w.uiParamRows)))
			}
			return
		}

		if w.renderKVTable(c.Key("params-table"), tk, &w.uiParamRows, kvTableSpec{
			KeyHeader:        "参数名 (Key)",
			ValueHeader:      "参数值 (Value)",
			KeyPlaceholder:   "例如 page",
			ValuePlaceholder: "例如 1 或 {{page}}",
			EmptyText:        "暂无参数，点击「+ 添加参数」新增一行",
			RowPrefix:        "prm",
			Disabled:         !hasReq,
		}) {
			w.commitParamRows()
		}
	})
}

func (w *workbench) renderHeadersTab(c *ui.Context, tk *theme.Tokens, hasReq bool) {
	mygoui.SectionCard(c, "请求头 (Headers)", "支持勾选启用/禁用，请求头值支持 {{变量}}", func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
			if !w.uiHeadersBulk {
				if action.Button(c, "+ 添加请求头", action.ButtonProps{
					Variant: action.Default,
					Size:    theme.Small,
				}).Disabled(!hasReq).Shrink(0).Clicked() {
					w.uiHeaderRows = append(w.uiHeaderRows, kvRow{ID: newLocalID("hdr"), Enabled: true})
					w.commitHeaderRows()
				}
			}
			ui.Box(c).Grow(1).MinWidth(0)
			modeLabel := "批量编辑"
			if w.uiHeadersBulk {
				modeLabel = "表格编辑"
			}
			if action.Button(c, modeLabel, action.ButtonProps{
				Variant: action.Text,
				Size:    theme.Small,
			}).Disabled(!hasReq).Shrink(0).Clicked() {
				if w.uiHeadersBulk {
					w.uiHeaderRows = headersToKVRows(ParseHeadersText(w.uiHeadersText, kvRowsToHeaders(w.uiHeaderRows)))
					w.uiHeadersBulk = false
				} else {
					w.uiHeadersText = FormatHeadersText(kvRowsToHeaders(w.uiHeaderRows))
					w.uiHeadersBulk = true
				}
			}
		})

		if w.uiHeadersBulk {
			prevHeaders := w.uiHeadersText
			field.TextArea(c, &w.uiHeadersText, field.TextAreaProps{
				Placeholder: "Accept: application/json\nAuthorization: Bearer {{token}}\n# X-Debug: 1",
				MinRows:     8,
				MaxRows:     18,
			}).Font(mygoui.MonoFont).FontSize(13).Disabled(!hasReq).Label("请求头")
			if w.uiHeadersText != prevHeaders {
				val := w.uiHeadersText
				w.mutateActiveRequest(func(req *apitesting.Request) {
					req.Headers = ParseHeadersText(val, req.Headers)
				}, false)
				w.uiHeaderRows = headersToKVRows(ParseHeadersText(val, kvRowsToHeaders(w.uiHeaderRows)))
			}
			return
		}

		if w.renderKVTable(c.Key("headers-table"), tk, &w.uiHeaderRows, kvTableSpec{
			KeyHeader:        "请求头名称 (Key)",
			ValueHeader:      "值 (Value)",
			KeyPlaceholder:   "例如 X-Open-Key",
			ValuePlaceholder: "例如 Bearer {{token}}",
			EmptyText:        "暂无请求头，点击「+ 添加请求头」新增一行",
			RowPrefix:        "hdr",
			Disabled:         !hasReq,
		}) {
			w.commitHeaderRows()
		}
	})
}

func (w *workbench) renderBodyTab(c *ui.Context, tk *theme.Tokens, hasReq bool) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
		ui.Text(c, "Body 模式").FontSize(12).FontWeight(600).TextColor(tk.Text).Shrink(0).SingleLine()
		ui.Box(c).Width(176).Shrink(0).Children(func() {
			prevMode := w.uiBodyMode
			field.Select(c, &w.uiBodyMode, field.SelectProps{
				Options:  bodyModeOptions(),
				Size:     theme.Small,
				Disabled: !hasReq,
			}).AlignSelf(ui.Stretch)
			if w.uiBodyMode != prevMode {
				val := normalizeBodyMode(w.uiBodyMode)
				w.uiBodyMode = val
				w.mutateActiveRequest(func(req *apitesting.Request) {
					req.BodyType = val
				}, false)
			}
		})
		ui.Box(c).Grow(1).MinWidth(0)
		if action.Button(c, "格式化 JSON", action.ButtonProps{
			Variant: action.Default,
			Size:    theme.Small,
		}).Disabled(!hasReq).Shrink(0).Clicked() {
			w.formatRequestJSON()
		}
	})

	placeholder := "{\n  \"key\": \"value\"\n}"
	switch w.uiBodyMode {
	case "form":
		placeholder = "grant_type=client_credentials\nscope=read"
	case "graphql":
		placeholder = "query GetUser($id: ID!) {\n  user(id: $id) { id name }\n}"
	case "text":
		placeholder = "输入纯文本请求体..."
	case "xml":
		placeholder = "<request><id>1</id></request>"
	}

	prevBody := w.uiBodyText
	field.TextArea(c, &w.uiBodyText, field.TextAreaProps{
		Placeholder: placeholder,
		MinRows:     10,
		MaxRows:     22,
	}).Font(mygoui.MonoFont).FontSize(13).Disabled(!hasReq).Label("请求体")
	if w.uiBodyText != prevBody {
		val := w.uiBodyText
		w.mutateActiveRequest(func(req *apitesting.Request) {
			req.Body = val
		}, false)
	}

	if w.uiBodyMode == "graphql" {
		mygoui.SectionCard(c, "GraphQL Variables (JSON)", "", func() {
			prevGQL := w.uiGraphQLVarsText
			field.TextArea(c, &w.uiGraphQLVarsText, field.TextAreaProps{
				Placeholder: "{\n  \"id\": \"1\"\n}",
				MinRows:     4,
				MaxRows:     10,
			}).Font(mygoui.MonoFont).FontSize(12).Disabled(!hasReq).Label("GraphQL 变量")
			if w.uiGraphQLVarsText != prevGQL {
				val := w.uiGraphQLVarsText
				w.mutateActiveRequest(func(req *apitesting.Request) {
					req.GraphQLVariables = val
				}, false)
			}
		})
	}
}

func (w *workbench) renderAuthTab(c *ui.Context, tk *theme.Tokens, hasReq bool) {
	mygoui.SectionCard(c, "请求认证 (Auth)", "配置 Bearer Token、Basic Auth 或 API Key；支持 {{变量}} 占位符", func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
			ui.Text(c, "认证方式").FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).Width(72).Shrink(0).SingleLine()
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
				prevAuth := w.uiAuthType
				field.Select(c, &w.uiAuthType, field.SelectProps{
					Options:  authModeOptions(),
					Size:     theme.Small,
					Disabled: !hasReq,
				}).AlignSelf(ui.Stretch)
				if w.uiAuthType != prevAuth {
					val := normalizeAuthType(w.uiAuthType)
					w.uiAuthType = val
					w.setActiveAuth(func(a *apitesting.AuthConfig) {
						a.Type = val
					})
				}
			})
		})

		switch w.uiAuthType {
		case "bearer":
			ui.Column(c).Gap(4).AlignSelf(ui.Stretch).Children(func() {
				ui.Text(c, "Bearer Token").FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).SingleLine()
				prev := w.uiAuthToken
				field.Input(c, &w.uiAuthToken, field.InputProps{
					Placeholder: "例如 {{token}} 或实际访问令牌",
					Size:        theme.Small,
				}).Disabled(!hasReq).Label("Bearer Token")
				if w.uiAuthToken != prev {
					val := w.uiAuthToken
					w.setActiveAuth(func(a *apitesting.AuthConfig) {
						a.Token = val
					})
				}
			})
		case "basic":
			ui.Column(c).Gap(8).AlignSelf(ui.Stretch).Children(func() {
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, "用户名").FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).SingleLine()
					prevU := w.uiAuthUser
					field.Input(c, &w.uiAuthUser, field.InputProps{
						Placeholder: "用户名",
						Size:        theme.Small,
					}).Disabled(!hasReq).Label("Basic 用户名")
					if w.uiAuthUser != prevU {
						val := w.uiAuthUser
						w.setActiveAuth(func(a *apitesting.AuthConfig) {
							a.Username = val
						})
					}
				})
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, "密码").FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).SingleLine()
					prevP := w.uiAuthPass
					field.Input(c, &w.uiAuthPass, field.InputProps{
						Placeholder: "密码或 {{password}}",
						Size:        theme.Small,
					}).Disabled(!hasReq).Label("Basic 密码")
					if w.uiAuthPass != prevP {
						val := w.uiAuthPass
						w.setActiveAuth(func(a *apitesting.AuthConfig) {
							a.Password = val
						})
					}
				})
			})
		case "apikey":
			ui.Column(c).Gap(8).AlignSelf(ui.Stretch).Children(func() {
				ui.Row(c).Gap(8).AlignSelf(ui.Stretch).Children(func() {
					ui.Column(c).Gap(4).Grow(1).Basis(0).MinWidth(0).Children(func() {
						ui.Text(c, "Key 名称").FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).SingleLine()
						prevK := w.uiAuthKey
						field.Input(c, &w.uiAuthKey, field.InputProps{
							Placeholder: "X-API-Key",
							Size:        theme.Small,
						}).Disabled(!hasReq).Label("API Key 名称")
						if w.uiAuthKey != prevK {
							val := w.uiAuthKey
							w.setActiveAuth(func(a *apitesting.AuthConfig) {
								a.Key = val
							})
						}
					})
					ui.Column(c).Gap(4).Width(120).Shrink(0).Children(func() {
						ui.Text(c, "传递位置").FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).SingleLine()
						prevIn := w.uiAuthIn
						field.Select(c, &w.uiAuthIn, field.SelectProps{
							Options:  apiKeyInOptions(),
							Size:     theme.Small,
							Disabled: !hasReq,
						}).AlignSelf(ui.Stretch)
						if w.uiAuthIn != prevIn {
							val := normalizeAPIKeyIn(w.uiAuthIn)
							w.uiAuthIn = val
							w.setActiveAuth(func(a *apitesting.AuthConfig) {
								a.In = val
							})
						}
					})
				})
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, "Value 值").FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).SingleLine()
					prevV := w.uiAuthVal
					field.Input(c, &w.uiAuthVal, field.InputProps{
						Placeholder: "{{apiKey}}",
						Size:        theme.Small,
					}).Disabled(!hasReq).Label("API Key 值")
					if w.uiAuthVal != prevV {
						val := w.uiAuthVal
						w.setActiveAuth(func(a *apitesting.AuthConfig) {
							a.Value = val
						})
					}
				})
			})
		case "inherit":
			ui.Text(c, "将继承当前集合的默认认证配置。").FontSize(12).TextColor(tk.TextSecondary)
		default:
			ui.Text(c, "当前请求不附加认证头。").FontSize(12).TextColor(tk.TextSecondary)
		}
	})
}

func (w *workbench) renderAssertionsTab(c *ui.Context, tk *theme.Tokens, hasReq bool) {
	mygoui.SectionCard(c, "响应断言 (Assertions)", "每行一条规则，例如：status equals 200 / json $.ok equals true / response_time less_than 1000", func() {
		ui.Row(c).Gap(6).Shrink(0).Children(func() {
			if action.Button(c, "+ 状态码 200", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Disabled(!hasReq).Clicked() {
				w.appendAssertionPreset("status equals 200")
			}
			if action.Button(c, "+ 耗时 < 1000ms", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Disabled(!hasReq).Clicked() {
				w.appendAssertionPreset("response_time less_than 1000")
			}
		})
		prevAsserts := w.uiAssertionsText
		field.TextArea(c, &w.uiAssertionsText, field.TextAreaProps{
			Placeholder: "status equals 200\njson $.ok equals true\nheader Content-Type contains json",
			MinRows:     5,
			MaxRows:     12,
		}).Font(mygoui.MonoFont).FontSize(12).Disabled(!hasReq).Label("响应断言")
		if w.uiAssertionsText != prevAsserts {
			val := w.uiAssertionsText
			w.mutateActiveRequest(func(req *apitesting.Request) {
				req.Assertions = ParseAssertionsText(val, req.Assertions)
			}, false)
		}
	})

	mygoui.SectionCard(c, "响应变量提取 (Post-Response Vars)", "格式：变量名 = 来源:路径 [environment|collection]，例如 token = json:$.token [environment]", func() {
		prevVars := w.uiVarExtractsText
		field.TextArea(c, &w.uiVarExtractsText, field.TextAreaProps{
			Placeholder: "token = json:$.data.token [environment]\nrequestId = header:X-Request-Id [environment]",
			MinRows:     4,
			MaxRows:     10,
		}).Font(mygoui.MonoFont).FontSize(12).Disabled(!hasReq).Label("响应变量提取")
		if w.uiVarExtractsText != prevVars {
			val := w.uiVarExtractsText
			w.mutateActiveRequest(func(req *apitesting.Request) {
				req.Vars = ParseVarExtractsText(val, req.Vars)
			}, false)
		}
	})
}

func (w *workbench) renderEnvTab(c *ui.Context, tk *theme.Tokens, snap viewSnapshot) {
	envOpts := make([]field.SelectOption, 0)
	envCount := 0
	if snap.draft != nil {
		envCount = len(snap.draft.Environments)
		for _, env := range snap.draft.Environments {
			envOpts = append(envOpts, field.SelectOption{
				Value: env.ID,
				Label: firstNonEmpty(env.Name, "未命名环境"),
			})
		}
	}

	ui.Row(c).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			prevEnv := w.uiEnvID
			field.Select(c, &w.uiEnvID, field.SelectProps{
				Options:     envOpts,
				Placeholder: "选择环境",
				Size:        theme.Small,
				Disabled:    len(envOpts) == 0,
			}).AlignSelf(ui.Stretch)
			if w.uiEnvID != prevEnv && strings.TrimSpace(w.uiEnvID) != "" {
				w.selectEnvironment(w.uiEnvID)
			}
		})
		if action.Button(c, "+ 环境", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Shrink(0).Clicked() {
			w.addEnvironment()
		}
		if action.Button(c, "删除", action.ButtonProps{Variant: action.Text, Size: theme.Small}).Disabled(envCount <= 1).Shrink(0).Clicked() {
			w.deleteEnvironment()
		}
		if action.Button(c, "保存变量", action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Shrink(0).Clicked() {
			w.saveEnvironments()
		}
	})

	ui.Row(c).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
		ui.Text(c, "环境名称").FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).Width(64).Shrink(0).SingleLine()
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			prevName := w.uiEnvName
			field.Input(c, &w.uiEnvName, field.InputProps{
				Placeholder: "例如：开发环境 / 生产环境",
				Size:        theme.Small,
			}).Label("环境名称")
			if w.uiEnvName != prevName {
				w.setActiveEnvName(w.uiEnvName)
			}
		})
	})

	mygoui.SectionCard(c, "当前环境变量", "当前环境生效，优先覆盖集合共享变量", func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
			if !w.uiEnvVarsBulk {
				if action.Button(c, "+ 添加环境变量", action.ButtonProps{
					Variant: action.Default,
					Size:    theme.Small,
				}).Shrink(0).Clicked() {
					w.uiEnvVarRows = append(w.uiEnvVarRows, kvRow{ID: newLocalID("var"), Enabled: true})
					w.commitEnvVarRows()
				}
			}
			ui.Box(c).Grow(1).MinWidth(0)
			modeLabel := "批量编辑"
			if w.uiEnvVarsBulk {
				modeLabel = "表格编辑"
			}
			if action.Button(c, modeLabel, action.ButtonProps{
				Variant: action.Text,
				Size:    theme.Small,
			}).Shrink(0).Clicked() {
				if w.uiEnvVarsBulk {
					w.uiEnvVarRows = variablesToKVRows(ParseVariablesText(w.uiEnvVarsText, kvRowsToVariables(w.uiEnvVarRows)))
					w.uiEnvVarsBulk = false
				} else {
					w.uiEnvVarsText = FormatVariablesText(kvRowsToVariables(w.uiEnvVarRows))
					w.uiEnvVarsBulk = true
				}
			}
		})
		if w.uiEnvVarsBulk {
			prevEnvVars := w.uiEnvVarsText
			field.TextArea(c, &w.uiEnvVarsText, field.TextAreaProps{
				Placeholder: "baseUrl=https://api.dev.example.com\ntoken=dev-token",
				MinRows:     5,
				MaxRows:     12,
			}).Font(mygoui.MonoFont).FontSize(13).Label("当前环境变量")
			if w.uiEnvVarsText != prevEnvVars {
				w.setActiveEnvVars(w.uiEnvVarsText)
				w.uiEnvVarRows = variablesToKVRows(ParseVariablesText(w.uiEnvVarsText, kvRowsToVariables(w.uiEnvVarRows)))
			}
			return
		}
		if w.renderKVTable(c.Key("env-vars-table"), tk, &w.uiEnvVarRows, kvTableSpec{
			KeyHeader:        "变量名",
			ValueHeader:      "变量值",
			KeyPlaceholder:   "例如 host",
			ValuePlaceholder: "例如 https://api.example.com",
			EmptyText:        "暂无环境变量，点击「+ 添加环境变量」新增一行",
			RowPrefix:        "var",
		}) {
			w.commitEnvVarRows()
		}
	})

	mygoui.SectionCard(c, "集合共享变量", "在集合下所有环境中生效", func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
			if !w.uiColVarsBulk {
				if action.Button(c, "+ 添加集合变量", action.ButtonProps{
					Variant: action.Default,
					Size:    theme.Small,
				}).Shrink(0).Clicked() {
					w.uiColVarRows = append(w.uiColVarRows, kvRow{ID: newLocalID("var"), Enabled: true})
					w.commitColVarRows()
				}
			}
			ui.Box(c).Grow(1).MinWidth(0)
			modeLabel := "批量编辑"
			if w.uiColVarsBulk {
				modeLabel = "表格编辑"
			}
			if action.Button(c, modeLabel, action.ButtonProps{
				Variant: action.Text,
				Size:    theme.Small,
			}).Shrink(0).Clicked() {
				if w.uiColVarsBulk {
					w.uiColVarRows = variablesToKVRows(ParseVariablesText(w.uiColVarsText, kvRowsToVariables(w.uiColVarRows)))
					w.uiColVarsBulk = false
				} else {
					w.uiColVarsText = FormatVariablesText(kvRowsToVariables(w.uiColVarRows))
					w.uiColVarsBulk = true
				}
			}
		})
		if w.uiColVarsBulk {
			prevColVars := w.uiColVarsText
			field.TextArea(c, &w.uiColVarsText, field.TextAreaProps{
				Placeholder: "baseUrl=https://httpbin.org",
				MinRows:     4,
				MaxRows:     10,
			}).Font(mygoui.MonoFont).FontSize(13).Label("集合共享变量")
			if w.uiColVarsText != prevColVars {
				w.setCollectionVars(w.uiColVarsText)
				w.uiColVarRows = variablesToKVRows(ParseVariablesText(w.uiColVarsText, kvRowsToVariables(w.uiColVarRows)))
			}
			return
		}
		if w.renderKVTable(c.Key("col-vars-table"), tk, &w.uiColVarRows, kvTableSpec{
			KeyHeader:        "变量名",
			ValueHeader:      "变量值",
			KeyPlaceholder:   "例如 baseUrl",
			ValuePlaceholder: "例如 https://httpbin.org",
			EmptyText:        "暂无集合变量，点击「+ 添加集合变量」新增一行",
			RowPrefix:        "var",
		}) {
			w.commitColVarRows()
		}
	})
}

func (w *workbench) renderGitIOTab(c *ui.Context, tk *theme.Tokens, snap viewSnapshot) {
	mygoui.SectionCard(c, "Git 仓库同步", "将当前集合双向同步到本地 Git 仓库", func() {
		ui.Column(c).Gap(6).AlignSelf(ui.Stretch).Children(func() {
			ui.Text(c, "本地仓库目录").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
			field.Input(c, &w.uiGitRepoPath, field.InputProps{
				Placeholder: `例如：D:\repos\api-collections`,
				Size:        theme.Small,
			}).Label("本地仓库目录")

			ui.Text(c, "远端地址（可选）").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
			field.Input(c, &w.uiGitRemote, field.InputProps{
				Placeholder: "https://... 或 git@...",
				Size:        theme.Small,
			}).Label("远端地址")

			ui.Text(c, "提交说明（提交推送时使用）").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
			field.Input(c, &w.uiGitCommitMsg, field.InputProps{
				Placeholder: "留空则自动生成提交说明",
				Size:        theme.Small,
			}).Label("提交说明")

			ui.Row(c).Gap(6).Wrap().Children(func() {
				if action.Button(c, "保存配置", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Disabled(snap.gitBusy).Clicked() {
					w.configureGit(w.uiGitRepoPath, w.uiGitRemote)
				}
				if action.Button(c, "刷新状态", action.ButtonProps{Variant: action.Text, Size: theme.Small}).Disabled(snap.gitBusy).Clicked() {
					w.refreshGitStatus()
				}
				if action.Button(c, "拉取 (Pull)", action.ButtonProps{Variant: action.Filled, Size: theme.Small}).Disabled(snap.gitBusy).Clicked() {
					w.gitPull()
				}
				if action.Button(c, "提交推送 (Push)", action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Disabled(snap.gitBusy).Clicked() {
					msg := w.uiGitCommitMsg
					w.uiGitCommitMsg = ""
					w.gitCommitPush(msg)
				}
			})

			ui.Column(c).
				Padding(8, 10).
				Radius(tk.BorderRadius).
				Background(tk.FillQuaternary).
				Border(1, tk.BorderSecondary).
				AlignSelf(ui.Stretch).
				Children(func() {
					ui.Text(c, FormatGitStatusSummary(snap.gitStatus, snap.gitBusy)).
						Font(mygoui.MonoFont).
						FontSize(12).
						TextColor(tk.Text)
				})
		})
	})

	mygoui.SectionCard(c, "导入 / 导出", "支持 Postman / Fancun JSON / Bruno .bru 文件或目录", func() {
		ui.Column(c).Gap(6).AlignSelf(ui.Stretch).Children(func() {
			ui.Text(c, "导入路径").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
			ui.Row(c).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					field.Input(c, &w.uiImportPath, field.InputProps{
						Placeholder: "输入待导入的文件或目录路径",
						Size:        theme.Small,
					}).Label("导入路径")
				})
				if action.Button(c, "导入请求", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Disabled(snap.ioBusy).Shrink(0).Clicked() {
					w.importRequests(w.uiImportPath)
				}
			})

			ui.Text(c, "导出路径（导出当前集合为 JSON）").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
			ui.Row(c).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					field.Input(c, &w.uiExportPath, field.InputProps{
						Placeholder: `例如：D:\exports\collection.json`,
						Size:        theme.Small,
					}).Label("导出路径")
				})
				if action.Button(c, "导出集合", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Disabled(snap.ioBusy).Shrink(0).Clicked() {
					w.exportCollection(w.uiExportPath)
				}
			})
		})
	})
}

func (w *workbench) renderResponsePane(c *ui.Context, tk *theme.Tokens, snap viewSnapshot) {
	statusLabel, statusColor := responseStatusSummary(snap.response, snap.runningReq)
	elapsedText := "0 ms"
	sizeText := "0 B"
	hdrCount := 0
	assertCount := 0
	assertPassed := 0
	if snap.response != nil {
		durMs := snap.response.DurationMs
		if snap.runningReq && !snap.runningStartedAt.IsZero() {
			if liveMs := time.Since(snap.runningStartedAt).Milliseconds(); liveMs > durMs {
				durMs = liveMs
			}
		}
		elapsedText = fmt.Sprintf("%d ms", durMs)
		sizeText = mygoui.FormatBytes(int64(snap.response.BodySize))
		hdrCount = len(snap.response.Headers)
		assertCount = len(snap.response.AssertionResults)
		assertPassed = snap.response.Passed
	} else if snap.runningReq && !snap.runningStartedAt.IsZero() {
		elapsedText = fmt.Sprintf("%d ms", time.Since(snap.runningStartedAt).Milliseconds())
	}

	hdrTabLabel := "响应头"
	if hdrCount > 0 {
		hdrTabLabel = fmt.Sprintf("响应头 (%d)", hdrCount)
	}
	assertTabLabel := "断言"
	if assertCount > 0 {
		assertTabLabel = fmt.Sprintf("断言 (%d/%d)", assertPassed, assertCount)
	}
	runnerTabLabel := "批量结果"
	if snap.runnerResult != nil {
		runnerTabLabel = fmt.Sprintf("批量结果 (%d/%d)", snap.runnerResult.Passed, len(snap.runnerResult.Items))
	}

	respTabs := []nav.TabItem{
		{Label: "响应体"},
		{Label: hdrTabLabel},
		{Label: assertTabLabel},
		{Label: runnerTabLabel},
	}

	ui.Column(c).
		Grow(1).
		Basis(0).
		MinWidth(0).
		AlignSelf(ui.Stretch).
		Background(tk.BgLayout).
		Clip().
		Children(func() {
			// Status Strip
			ui.Row(c).
				Padding(8, 12).
				Gap(8).
				AlignItems(ui.Center).
				Background(tk.BgContainer).
				AlignSelf(ui.Stretch).
				Shrink(0).
				Children(func() {
					display.Tag(c, statusLabel, display.TagProps{
						Color: statusColor,
					}).Shrink(0)
					ui.Text(c, elapsedText).Font(mygoui.MonoFont).FontSize(12).TextColor(tk.TextSecondary).Shrink(0).SingleLine()
					ui.Text(c, sizeText).Font(mygoui.MonoFont).FontSize(12).TextColor(tk.TextSecondary).Shrink(0).SingleLine()
					ui.Box(c).Grow(1).MinWidth(0)

					isSSE := snap.response != nil && snap.response.Streaming
					if !isSSE {
						hlLabel := "高亮"
						hlVar := action.Text
						if w.uiRespHighlight {
							hlLabel = "原文"
							hlVar = action.Filled
						}
						if action.Button(c, hlLabel, action.ButtonProps{Variant: hlVar, Size: theme.Small}).Shrink(0).Clicked() {
							w.uiRespHighlight = !w.uiRespHighlight
						}
					}
					if action.Button(c, "复制", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Shrink(0).Clicked() {
						w.copyResponseBody()
					}
					if !isSSE {
						if action.Button(c, "格式化", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Shrink(0).Clicked() {
							w.formatResponseJSON()
						}
					}
					if action.Button(c, "清空", action.ButtonProps{Variant: action.Text, Size: theme.Small}).Shrink(0).Clicked() {
						w.clearResponse()
					}
				})

			mygoui.DividerH(c)

			// Response Tabs
			ui.Row(c).
				Padding(6, 10).
				Background(tk.BgContainer).
				AlignSelf(ui.Stretch).
				Shrink(0).
				Children(func() {
					ui.ScrollHorizontal(c).Scrollbars(false).Grow(1).MinWidth(0).Children(func() {
						prevTab := w.uiRespTab
						nav.Tabs(c, &w.uiRespTab, nav.TabsProps{
							Items:   respTabs,
							Variant: nav.TabsRounded,
							Size:    theme.Small,
						}, nil)
						if w.uiRespTab != prevTab {
							w.mu.Lock()
							w.activeRespTab = w.uiRespTab
							w.mu.Unlock()
						}
					})
				})

			mygoui.DividerH(c)

			// Response Content Area
			layout.ScrollArea(c, layout.ScrollAreaProps{Direction: layout.Vertical}, func() {
				ui.Column(c).Padding(12).Gap(10).AlignSelf(ui.Stretch).Children(func() {
					switch w.uiRespTab {
					case respTabBody:
						w.renderResponseBodyTab(c, tk, snap)
					case respTabHeaders:
						w.renderResponseHeadersTab(c, tk, snap)
					case respTabAssertions:
						w.renderResponseAssertionsTab(c, tk, snap)
					case respTabRunner:
						w.renderResponseRunnerTab(c, tk, snap)
					}
				})
			}).Grow(1).MinHeight(0).AlignSelf(ui.Stretch)
		})
}

func (w *workbench) renderResponseBodyTab(c *ui.Context, tk *theme.Tokens, snap viewSnapshot) {
	// Error / Missing Variables / Assertion notice banner
	if snap.response != nil {
		var notices []string
		if strings.TrimSpace(snap.response.Error) != "" {
			notices = append(notices, "错误："+strings.TrimSpace(snap.response.Error))
		}
		if len(snap.response.MissingVariables) > 0 {
			notices = append(notices, "未定义变量："+strings.Join(snap.response.MissingVariables, ", "))
		}
		if len(snap.response.AssertionResults) > 0 {
			notices = append(notices, fmt.Sprintf("断言：%d/%d 通过", snap.response.Passed, len(snap.response.AssertionResults)))
		}
		if len(notices) > 0 {
			isErr := strings.TrimSpace(snap.response.Error) != "" || snap.response.Failed > 0
			bg := tk.WarningBg
			border := tk.WarningBorder
			fg := tk.WarningText
			if isErr {
				bg = tk.ErrorBg
				border = tk.ErrorBorder
				fg = tk.ErrorText
			}
			ui.Row(c).
				Padding(8, 10).
				Radius(tk.BorderRadius).
				Background(bg).
				Border(1, border).
				AlignSelf(ui.Stretch).
				Shrink(0).
				Children(func() {
					ui.Text(c, strings.Join(notices, " · ")).FontSize(12).TextColor(fg).Grow(1).MinWidth(0)
				})
		}
	}

	if snap.response != nil && snap.response.Streaming {
		w.renderSSEResponseBody(c, tk, snap)
		return
	}

	if w.uiRespHighlight && !snap.runningReq && strings.TrimSpace(w.uiRespBody) != "" {
		if w.uiRespIsJSON {
			displayBody := w.uiRespPrettyBody
			if displayBody == "" {
				displayBody = w.uiRespBody
			}
			mygoui.JSONBlock(c.Key("resp-json"), displayBody, 13)
			return
		}
		lang := detectResponseLanguage(snap.response)
		code.Highlighter(c, w.uiRespBody, code.HighlighterProps{
			Language: lang,
			Variant:  code.Outlined,
			Wrap:     true,
			NoCopy:   true,
			FontSize: 13,
		})
		return
	}

	field.TextArea(c, &w.uiRespBody, field.TextAreaProps{
		Placeholder: "发送请求后将在此显示响应正文...",
		MinRows:     14,
		MaxRows:     32,
	}).Font(mygoui.MonoFont).FontSize(13).ReadOnly(true).Label("响应正文")
}

func (w *workbench) renderResponseHeadersTab(c *ui.Context, tk *theme.Tokens, snap viewSnapshot) {
	if snap.response == nil || len(snap.response.Headers) == 0 {
		display.Empty(c, display.EmptyProps{
			Icon:        lucide.FileJson(),
			Title:       "暂无响应头",
			Description: "发送请求后将展示服务端返回的 HTTP 响应头",
		})
		return
	}

	ui.Row(c).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
		ui.Text(c, fmt.Sprintf("共 %d 项响应头", len(snap.response.Headers))).FontSize(12).TextColor(tk.TextSecondary).Grow(1).MinWidth(0).SingleLine()
		if action.Button(c, "复制全部", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Shrink(0).Clicked() {
			if w.deps.CopyText != nil && w.deps.CopyText(w.uiRespHeaders) {
				w.notifySuccess("已复制全部响应头")
			}
		}
	})

	ui.Column(c).
		Radius(tk.BorderRadius).
		Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).
		AlignSelf(ui.Stretch).
		Clip().
		Children(func() {
			ui.Row(c).
				Padding(7, 10).
				Gap(8).
				AlignItems(ui.Center).
				Background(tk.FillQuaternary).
				AlignSelf(ui.Stretch).
				Children(func() {
					ui.Text(c, "Header").FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).Grow(2).Basis(0).MinWidth(0).SingleLine()
					ui.Text(c, "Value").FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).Grow(3).Basis(0).MinWidth(0).SingleLine()
					ui.Box(c).Width(26).Shrink(0)
				})
			for i, h := range snap.response.Headers {
				mygoui.DividerH(c)
				rc := c.Key(fmt.Sprintf("rh-%d-%s", i, h.Name))
				row := ui.Row(rc).
					Padding(6, 10).
					Gap(8).
					AlignItems(ui.Center).
					AlignSelf(ui.Stretch)
				if row.Hovered() {
					row.Background(tk.FillQuaternary)
				}
				name, val := h.Name, h.Value
				row.Children(func() {
					ui.Text(rc, name).Font(mygoui.MonoFont).FontSize(12).FontWeight(600).TextColor(tk.Text).Grow(2).Basis(0).MinWidth(0)
					ui.Text(rc, val).Font(mygoui.MonoFont).FontSize(12).TextColor(tk.TextSecondary).Grow(3).Basis(0).MinWidth(0)
					if action.ActionIcon(rc, lucide.Copy(), action.ActionIconProps{
						Size:  theme.Small,
						Title: "复制值",
					}).Shrink(0).Clicked() {
						if w.deps.CopyText != nil && w.deps.CopyText(val) {
							w.notifySuccess("已复制 " + name)
						}
					}
				})
			}
		})
}

func (w *workbench) renderResponseAssertionsTab(c *ui.Context, tk *theme.Tokens, snap viewSnapshot) {
	if snap.response == nil || (len(snap.response.AssertionResults) == 0 && len(snap.response.ExtractedVariables) == 0) {
		display.Empty(c, display.EmptyProps{
			Icon:        lucide.CheckCircle2(),
			Title:       "暂无断言结果",
			Description: "在左侧「断言」标签页添加断言规则并发送请求即可验证响应",
		})
		return
	}

	if len(snap.response.AssertionResults) > 0 {
		mygoui.SectionCard(c, fmt.Sprintf("断言结果 (%d/%d 通过)", snap.response.Passed, len(snap.response.AssertionResults)), "", func() {
			for i, ar := range snap.response.AssertionResults {
				cItem := c.Key(fmt.Sprintf("ar-%d-%s", i, ar.ID))
				tagColor := display.TagSuccess
				tagText := "通过"
				if !ar.Passed {
					tagColor = display.TagError
					tagText = "失败"
				}
				ruleDesc := strings.TrimSpace(strings.Join([]string{ar.Kind, ar.Target, ar.Operator, ar.Expected}, " "))
				detail := firstNonEmpty(ar.Message, fmt.Sprintf("实际值：%s", ar.Actual))
				ui.Row(cItem).
					Padding(8, 10).
					Gap(8).
					AlignItems(ui.Center).
					Radius(tk.BorderRadius).
					Background(tk.FillQuaternary).
					AlignSelf(ui.Stretch).
					Children(func() {
						display.Tag(cItem, tagText, display.TagProps{Color: tagColor, Size: theme.Small}).Shrink(0)
						ui.Column(cItem).Gap(2).Grow(1).Basis(0).MinWidth(0).Children(func() {
							ui.Text(cItem, mygoui.SingleLineText(ruleDesc)).Font(mygoui.MonoFont).FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
							ui.Text(cItem, mygoui.SingleLineText(detail)).FontSize(12).TextColor(tk.TextSecondary).SingleLine()
						})
					})
			}
		})
	}

	if len(snap.response.ExtractedVariables) > 0 {
		mygoui.SectionCard(c, "已提取变量", "", func() {
			for i, ev := range snap.response.ExtractedVariables {
				cItem := c.Key(fmt.Sprintf("ev-%d-%s", i, ev.Name))
				tagColor := display.TagSuccess
				if !ev.OK {
					tagColor = display.TagError
				}
				ui.Row(cItem).
					Padding(6, 10).
					Gap(8).
					AlignItems(ui.Center).
					Radius(tk.BorderRadius).
					Background(tk.FillQuaternary).
					AlignSelf(ui.Stretch).
					Children(func() {
						display.Tag(cItem, firstNonEmpty(ev.Scope, "env"), display.TagProps{Color: tagColor, Size: theme.Small}).Shrink(0)
						ui.Text(cItem, fmt.Sprintf("%s = %s", ev.Name, firstNonEmpty(ev.Value, ev.Message))).
							Font(mygoui.MonoFont).FontSize(12).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()
					})
			}
		})
	}
}

func (w *workbench) renderResponseRunnerTab(c *ui.Context, tk *theme.Tokens, snap viewSnapshot) {
	ui.Row(c).
		Padding(10, 12).
		Radius(tk.BorderRadius).
		Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).
		AlignSelf(ui.Stretch).
		Shrink(0).
		Children(func() {
			ui.Text(c, FormatRunnerSummary(snap.runnerResult, snap.runningCollection)).
				FontSize(13).
				FontWeight(600).
				TextColor(tk.Text).
				Grow(1).
				MinWidth(0)
		})

	if snap.runnerResult == nil || len(snap.runnerResult.Items) == 0 {
		display.Empty(c, display.EmptyProps{
			Icon:        lucide.Play(),
			Title:       "暂无批量运行结果",
			Description: "点击左侧「批量运行」按顺序执行当前集合中的所有请求",
		})
		return
	}

	ui.Column(c).Gap(6).AlignSelf(ui.Stretch).Children(func() {
		for i, item := range snap.runnerResult.Items {
			row := runnerRow{
				RequestID:  item.RequestID,
				Method:     normalizeMethod(item.Method),
				Name:       firstNonEmpty(item.Name, item.RequestURL, "未命名请求"),
				OK:         item.OK,
				StatusCode: item.StatusCode,
				StatusText: item.StatusText,
				DurationMs: item.DurationMs,
				Passed:     item.Passed,
				Failed:     item.Failed,
				Error:      item.Error,
			}
			w.renderRunnerRowItem(c.Key(fmt.Sprintf("run-%d-%s", i, item.RequestID)), tk, row)
		}
	})
}

func (w *workbench) renderRunnerRowItem(c *ui.Context, tk *theme.Tokens, row runnerRow) {
	statusColor := display.TagSuccess
	statusText := "通过"
	if !row.OK {
		statusColor = display.TagError
		statusText = "失败"
	}

	detail := fmt.Sprintf("%d · %d ms", row.StatusCode, row.DurationMs)
	if row.Error != "" {
		detail = row.Error
	} else if row.Passed+row.Failed > 0 {
		detail = fmt.Sprintf("%d · %d ms · 断言 %d/%d", row.StatusCode, row.DurationMs, row.Passed, row.Passed+row.Failed)
	}

	el := ui.Row(c).
		Padding(8, 10).
		Gap(8).
		AlignItems(ui.Center).
		Radius(tk.BorderRadius).
		Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).
		AlignSelf(ui.Stretch).
		Cursor(ui.CursorPointer)
	if el.Hovered() {
		el.Background(tk.FillQuaternary)
	}

	el.Children(func() {
		display.Tag(c, statusText, display.TagProps{Color: statusColor, Size: theme.Small}).Shrink(0)
		display.Tag(c, row.Method, display.TagProps{Color: methodTagColor(row.Method), Size: theme.Small}).Shrink(0)
		ui.Column(c).Gap(2).Grow(1).Basis(0).MinWidth(0).Children(func() {
			ui.Text(c, mygoui.SingleLineText(row.Name)).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine()
			ui.Text(c, mygoui.SingleLineText(detail)).FontSize(11).TextColor(tk.TextSecondary).SingleLine()
		})
	})

	if el.Clicked() && row.RequestID != "" {
		w.selectRequest(row.RequestID)
	}
}
