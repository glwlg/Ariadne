package apitestingui

import (
	"fmt"
	"image/color"
	"strings"
	"sync"
	"time"

	"fancun/internal/apitesting"
	"fancun/internal/fluiduiapp"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	fluidwin "github.com/wailsapp/wails/v3/pkg/fluidui/window"
)

const (
	editorTabParams = "params"
	editorTabBody   = "body"
	editorTabEnv    = "env"
	editorTabGitIO  = "gitio"

	respTabBody    = "body"
	respTabHeaders = "headers"
	respTabRunner  = "runner"

	idBannerText      = "apitest-banner-text"
	idStatusBadge     = "apitest-resp-status"
	idTabBtnParams    = "apitest-tab-params"
	idTabBtnBody      = "apitest-tab-body"
	idTabBtnEnv       = "apitest-tab-env"
	idTabBtnGitIO     = "apitest-tab-gitio"
	idRespTabBody     = "apitest-resptab-body"
	idRespTabHeaders  = "apitest-resptab-headers"
	idRespTabRunner   = "apitest-resptab-runner"
	idUtilBtnEnv      = "apitest-util-env"
	idUtilBtnGit      = "apitest-util-git"
	idUtilBtnIO       = "apitest-util-io"
	idURLInput        = "apitest-url-input"
	idFilterInput     = "apitest-filter-input"
	feedbackDuration  = 4 * time.Second
)

// Deps supplies the backend API testing service and optional clipboard helper.
type Deps struct {
	API      *apitesting.Service
	CopyText func(string) bool
}

type requestRow struct {
	ID     string
	Method string
	Name   string
	Folder string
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
	deps Deps

	mu                sync.Mutex
	view              *fluidwin.View
	closed            bool
	syncingUI         bool
	status            apitesting.Status
	draft             *apitesting.Collection
	activeCollection  string
	activeRequest     string
	activeEnv         string
	activeEditorTab   string
	activeRespTab     string
	activeUtil        string
	dirty             bool
	runningReq        bool
	activeRunID       string
	runningCollection bool
	gitBusy           bool
	ioBusy            bool
	responses         map[string]apitesting.RunResult
	runnerResult      *apitesting.CollectionRunResult
	gitStatus         *apitesting.GitStatus
	feedbackTimer     *time.Timer

	// Banner & general state
	bannerTextProp  *fluidui.Property[string]
	bannerVisProp   *fluidui.Property[bool]
	bannerColorProp *fluidui.Property[color.NRGBA]

	// Left sidebar properties
	reqCountBadgeProp  *fluidui.Property[string]
	collectionOptsProp *fluidui.Property[[]fluidui.SelectOption]
	collectionIDProp   *fluidui.Property[string]
	canDeleteColProp   *fluidui.Property[bool]
	canBatchRunProp    *fluidui.Property[bool]
	batchRunLabelProp  *fluidui.Property[string]
	filterQueryProp    *fluidui.Property[string]
	requestRowsProp    *fluidui.Property[[]requestRow]
	selectedRowProp    *fluidui.Property[requestRow]
	noRequestsVisProp  *fluidui.Property[bool]
	utilEnvVarProp     *fluidui.Property[fluidui.Variant]
	utilGitVarProp     *fluidui.Property[fluidui.Variant]
	utilIOVarProp      *fluidui.Property[fluidui.Variant]

	// Top request bar properties
	methodProp      *fluidui.Property[string]
	urlProp         *fluidui.Property[string]
	runningVisProp  *fluidui.Property[bool]
	notRunningProp  *fluidui.Property[bool]
	saveLabelProp   *fluidui.Property[string]
	hasRequestProp  *fluidui.Property[bool]
	canDelReqProp   *fluidui.Property[bool]

	// Editor tab visibility & button variants
	tabParamsVisProp  *fluidui.Property[bool]
	tabBodyVisProp    *fluidui.Property[bool]
	tabEnvVisProp     *fluidui.Property[bool]
	tabGitIOVisProp   *fluidui.Property[bool]
	tabParamsVarProp  *fluidui.Property[fluidui.Variant]
	tabBodyVarProp    *fluidui.Property[fluidui.Variant]
	tabEnvVarProp     *fluidui.Property[fluidui.Variant]
	tabGitIOVarProp   *fluidui.Property[fluidui.Variant]

	// Request Editor: Params & Headers
	reqNameProp     *fluidui.Property[string]
	reqFolderProp   *fluidui.Property[string]
	paramsTextProp  *fluidui.Property[string]
	headersTextProp *fluidui.Property[string]

	// Request Editor: Body
	bodyModeProp *fluidui.Property[string]
	bodyTextProp *fluidui.Property[string]

	// Request Editor: Environment
	envOptsProp      *fluidui.Property[[]fluidui.SelectOption]
	envIDProp        *fluidui.Property[string]
	envNameProp      *fluidui.Property[string]
	envVarsTextProp  *fluidui.Property[string]
	colVarsTextProp  *fluidui.Property[string]
	canDeleteEnvProp *fluidui.Property[bool]

	// Request Editor: Git & Import/Export
	gitRepoPathProp  *fluidui.Property[string]
	gitRemoteProp    *fluidui.Property[string]
	gitCommitMsgProp *fluidui.Property[string]
	gitStatusTxtProp *fluidui.Property[string]
	gitNotBusyProp   *fluidui.Property[bool]
	importPathProp   *fluidui.Property[string]
	exportPathProp   *fluidui.Property[string]
	ioNotBusyProp    *fluidui.Property[bool]

	// Response Pane
	respStatusProp      *fluidui.Property[string]
	respStatusColorProp *fluidui.Property[color.NRGBA]
	respElapsedProp     *fluidui.Property[string]
	respSizeProp        *fluidui.Property[string]
	respErrorProp       *fluidui.Property[string]
	respErrorVisProp    *fluidui.Property[bool]
	respBodyProp        *fluidui.Property[string]
	respHeadersProp     *fluidui.Property[string]
	respHdrTabLabelProp *fluidui.Property[string]
	respRunnerLabelProp *fluidui.Property[string]
	respTabBodyVis      *fluidui.Property[bool]
	respTabHeadersVis   *fluidui.Property[bool]
	respTabRunnerVis    *fluidui.Property[bool]
	respTabBodyVar      *fluidui.Property[fluidui.Variant]
	respTabHeadersVar   *fluidui.Property[fluidui.Variant]
	respTabRunnerVar    *fluidui.Property[fluidui.Variant]
	runnerSummaryProp   *fluidui.Property[string]
	runnerRowsProp      *fluidui.Property[[]runnerRow]
	runnerSelectedProp  *fluidui.Property[runnerRow]
	runnerEmptyVisProp  *fluidui.Property[bool]
}

// NewContent constructs the native Wails v3.2.0 FluidUI API Testing Center content
// along with a refresh callback suitable for re-syncing state when re-focused.
func NewContent(deps Deps) (application.Content, func()) {
	wb := newWorkbench(deps)
	content := fluidwin.Content(
		wb.buildTree,
		fluidwin.WithView(func(v *fluidwin.View) {
			v.ShowTheme(fluiduiapp.LightTheme())
			wb.attachView(v)
		}),
	)
	return content, func() {
		wb.mu.Lock()
		closed := wb.closed
		dirty := wb.dirty
		wb.mu.Unlock()
		if closed || dirty {
			return
		}
		wb.loadInitialState()
	}
}

func newWorkbench(deps Deps) *workbench {
	w := &workbench{
		deps:            deps,
		activeEditorTab: editorTabParams,
		activeRespTab:   respTabBody,
		responses:       make(map[string]apitesting.RunResult),

		bannerTextProp:  fluidui.NewProperty(""),
		bannerVisProp:   fluidui.NewProperty(false),
		bannerColorProp: fluidui.NewProperty(fluiduiapp.ColorPrimaryInk),

		reqCountBadgeProp:  fluidui.NewProperty("0"),
		collectionOptsProp: fluidui.NewProperty([]fluidui.SelectOption(nil)),
		collectionIDProp:   fluidui.NewProperty(""),
		canDeleteColProp:   fluidui.NewProperty(false),
		canBatchRunProp:    fluidui.NewProperty(false),
		batchRunLabelProp:  fluidui.NewProperty("批量运行"),
		filterQueryProp:    fluidui.NewProperty(""),
		requestRowsProp:    fluidui.NewProperty([]requestRow(nil)),
		selectedRowProp:    fluidui.NewProperty(requestRow{}),
		noRequestsVisProp:  fluidui.NewProperty(true),
		utilEnvVarProp:     fluidui.NewProperty(fluidui.Ghost),
		utilGitVarProp:     fluidui.NewProperty(fluidui.Ghost),
		utilIOVarProp:      fluidui.NewProperty(fluidui.Ghost),

		methodProp:     fluidui.NewProperty("GET"),
		urlProp:        fluidui.NewProperty(""),
		runningVisProp: fluidui.NewProperty(false),
		notRunningProp: fluidui.NewProperty(true),
		saveLabelProp:  fluidui.NewProperty("保存"),
		hasRequestProp: fluidui.NewProperty(false),
		canDelReqProp:  fluidui.NewProperty(false),

		tabParamsVisProp: fluidui.NewProperty(true),
		tabBodyVisProp:   fluidui.NewProperty(false),
		tabEnvVisProp:    fluidui.NewProperty(false),
		tabGitIOVisProp:  fluidui.NewProperty(false),
		tabParamsVarProp: fluidui.NewProperty(fluidui.Secondary),
		tabBodyVarProp:   fluidui.NewProperty(fluidui.Ghost),
		tabEnvVarProp:    fluidui.NewProperty(fluidui.Ghost),
		tabGitIOVarProp:  fluidui.NewProperty(fluidui.Ghost),

		reqNameProp:     fluidui.NewProperty(""),
		reqFolderProp:   fluidui.NewProperty(""),
		paramsTextProp:  fluidui.NewProperty(""),
		headersTextProp: fluidui.NewProperty(""),

		bodyModeProp: fluidui.NewProperty("none"),
		bodyTextProp: fluidui.NewProperty(""),

		envOptsProp:      fluidui.NewProperty([]fluidui.SelectOption(nil)),
		envIDProp:        fluidui.NewProperty(""),
		envNameProp:      fluidui.NewProperty(""),
		envVarsTextProp:  fluidui.NewProperty(""),
		colVarsTextProp:  fluidui.NewProperty(""),
		canDeleteEnvProp: fluidui.NewProperty(false),

		gitRepoPathProp:  fluidui.NewProperty(""),
		gitRemoteProp:    fluidui.NewProperty(""),
		gitCommitMsgProp: fluidui.NewProperty(""),
		gitStatusTxtProp: fluidui.NewProperty(FormatGitStatusSummary(nil, false)),
		gitNotBusyProp:   fluidui.NewProperty(true),
		importPathProp:   fluidui.NewProperty(""),
		exportPathProp:   fluidui.NewProperty(""),
		ioNotBusyProp:    fluidui.NewProperty(true),

		respStatusProp:      fluidui.NewProperty("就绪"),
		respStatusColorProp: fluidui.NewProperty(fluiduiapp.ColorMuted),
		respElapsedProp:     fluidui.NewProperty("0 ms"),
		respSizeProp:        fluidui.NewProperty("0 B"),
		respErrorProp:       fluidui.NewProperty(""),
		respErrorVisProp:    fluidui.NewProperty(false),
		respBodyProp:        fluidui.NewProperty(""),
		respHeadersProp:     fluidui.NewProperty(""),
		respHdrTabLabelProp: fluidui.NewProperty("响应头"),
		respRunnerLabelProp: fluidui.NewProperty("批量结果"),
		respTabBodyVis:      fluidui.NewProperty(true),
		respTabHeadersVis:   fluidui.NewProperty(false),
		respTabRunnerVis:    fluidui.NewProperty(false),
		respTabBodyVar:      fluidui.NewProperty(fluidui.Secondary),
		respTabHeadersVar:   fluidui.NewProperty(fluidui.Ghost),
		respTabRunnerVar:    fluidui.NewProperty(fluidui.Ghost),
		runnerSummaryProp:   fluidui.NewProperty(FormatRunnerSummary(nil, false)),
		runnerRowsProp:      fluidui.NewProperty([]runnerRow(nil)),
		runnerSelectedProp:  fluidui.NewProperty(runnerRow{}),
		runnerEmptyVisProp:  fluidui.NewProperty(true),
	}

	w.bindWatchers()
	w.loadInitialState()
	return w
}

func (w *workbench) attachView(v *fluidwin.View) {
	w.mu.Lock()
	w.view = v
	w.mu.Unlock()

	fluiduiapp.BindAccentColor(v.UI, idBannerText, w.bannerColorProp)
	fluiduiapp.BindAccentColor(v.UI, idStatusBadge, w.respStatusColorProp)
	bindVariant(v.UI, idTabBtnParams, w.tabParamsVarProp)
	bindVariant(v.UI, idTabBtnBody, w.tabBodyVarProp)
	bindVariant(v.UI, idTabBtnEnv, w.tabEnvVarProp)
	bindVariant(v.UI, idTabBtnGitIO, w.tabGitIOVarProp)
	bindVariant(v.UI, idRespTabBody, w.respTabBodyVar)
	bindVariant(v.UI, idRespTabHeaders, w.respTabHeadersVar)
	bindVariant(v.UI, idRespTabRunner, w.respTabRunnerVar)
	bindVariant(v.UI, idUtilBtnEnv, w.utilEnvVarProp)
	bindVariant(v.UI, idUtilBtnGit, w.utilGitVarProp)
	bindVariant(v.UI, idUtilBtnIO, w.utilIOVarProp)

	prevKey := v.UI.OnKey
	v.UI.OnKey = func(key fluidui.Key, mods fluidui.Modifiers) bool {
		if mods.Control || mods.Meta {
			switch key {
			case fluidui.KeyS:
				w.saveCollection()
				return true
			case fluidui.KeyEnter, fluidui.KeyNumpadEnter:
				w.sendRequest()
				return true
			}
		}
		if prevKey != nil {
			return prevKey(key, mods)
		}
		return false
	}

	prevClose := v.Close
	v.Close = func() {
		w.dispose()
		if prevClose != nil {
			prevClose()
		}
	}
}

func (w *workbench) dispose() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	if w.feedbackTimer != nil {
		w.feedbackTimer.Stop()
		w.feedbackTimer = nil
	}
	runID := w.activeRunID
	w.activeRunID = ""
	w.runningReq = false
	w.view = nil
	api := w.deps.API
	w.mu.Unlock()

	if runID != "" && api != nil {
		go api.StopRun(runID)
	}
}

func (w *workbench) invalidateView() {
	w.mu.Lock()
	v := w.view
	closed := w.closed
	w.mu.Unlock()
	if !closed && v != nil {
		v.Invalidate()
	}
}

func bindVariant(ui *fluidui.UI, id string, prop *fluidui.Property[fluidui.Variant]) {
	if ui == nil || prop == nil || id == "" {
		return
	}
	_, _ = fluidui.Bind(ui, id, prop, fluidui.Target[fluidui.Variant]{
		Name:   "variant",
		OneWay: true,
		Apply: func(_ *fluidui.UI, widget *fluidui.Widget, variant fluidui.Variant) error {
			widget.Variant = variant
			return nil
		},
	})
}

func (w *workbench) isSyncingUI() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.syncingUI
}

func (w *workbench) bindWatchers() {
	w.collectionIDProp.Watch(func(id string) {
		if w.isSyncingUI() || strings.TrimSpace(id) == "" {
			return
		}
		w.selectCollection(id)
	})

	w.filterQueryProp.Watch(func(_ string) {
		if w.isSyncingUI() {
			return
		}
		w.refreshRequestList()
	})

	w.selectedRowProp.Watch(func(row requestRow) {
		if w.isSyncingUI() || row.ID == "" {
			return
		}
		w.selectRequest(row.ID)
	})

	w.methodProp.Watch(func(val string) {
		if w.isSyncingUI() {
			return
		}
		w.mutateActiveRequest(func(req *apitesting.Request) {
			req.Method = normalizeMethod(val)
		}, true)
	})

	w.urlProp.Watch(func(val string) {
		if w.isSyncingUI() {
			return
		}
		w.mutateActiveRequest(func(req *apitesting.Request) {
			req.URL = val
		}, false)
	})

	w.reqNameProp.Watch(func(val string) {
		if w.isSyncingUI() {
			return
		}
		w.mutateActiveRequest(func(req *apitesting.Request) {
			req.Name = val
		}, true)
	})

	w.reqFolderProp.Watch(func(val string) {
		if w.isSyncingUI() {
			return
		}
		w.mutateActiveRequest(func(req *apitesting.Request) {
			req.Folder = strings.TrimSpace(val)
		}, true)
	})

	w.paramsTextProp.Watch(func(val string) {
		if w.isSyncingUI() {
			return
		}
		w.mutateActiveRequest(func(req *apitesting.Request) {
			req.Params = ParseParamsText(val, req.Params)
		}, false)
	})

	w.headersTextProp.Watch(func(val string) {
		if w.isSyncingUI() {
			return
		}
		w.mutateActiveRequest(func(req *apitesting.Request) {
			req.Headers = ParseHeadersText(val, req.Headers)
		}, false)
	})

	w.bodyModeProp.Watch(func(val string) {
		if w.isSyncingUI() {
			return
		}
		w.mutateActiveRequest(func(req *apitesting.Request) {
			req.BodyType = normalizeBodyMode(val)
		}, false)
	})

	w.bodyTextProp.Watch(func(val string) {
		if w.isSyncingUI() {
			return
		}
		w.mutateActiveRequest(func(req *apitesting.Request) {
			req.Body = val
		}, false)
	})

	w.envIDProp.Watch(func(id string) {
		if w.isSyncingUI() || strings.TrimSpace(id) == "" {
			return
		}
		w.selectEnvironment(id)
	})

	w.envNameProp.Watch(func(val string) {
		if w.isSyncingUI() {
			return
		}
		w.mu.Lock()
		if w.draft != nil {
			for i := range w.draft.Environments {
				if w.draft.Environments[i].ID == w.activeEnv {
					w.draft.Environments[i].Name = val
					w.draft.Environments[i].UpdatedAt = time.Now().Unix()
					w.dirty = true
					break
				}
			}
		}
		w.mu.Unlock()
		w.syncSaveLabel()
	})

	w.envVarsTextProp.Watch(func(val string) {
		if w.isSyncingUI() {
			return
		}
		w.mu.Lock()
		if w.draft != nil {
			for i := range w.draft.Environments {
				if w.draft.Environments[i].ID == w.activeEnv {
					w.draft.Environments[i].Variables = ParseVariablesText(val, w.draft.Environments[i].Variables)
					w.draft.Environments[i].UpdatedAt = time.Now().Unix()
					w.dirty = true
					break
				}
			}
		}
		w.mu.Unlock()
		w.syncSaveLabel()
	})

	w.colVarsTextProp.Watch(func(val string) {
		if w.isSyncingUI() {
			return
		}
		w.mu.Lock()
		if w.draft != nil {
			w.draft.Variables = ParseVariablesText(val, w.draft.Variables)
			w.dirty = true
		}
		w.mu.Unlock()
		w.syncSaveLabel()
	})

	w.runnerSelectedProp.Watch(func(row runnerRow) {
		if w.isSyncingUI() || row.RequestID == "" {
			return
		}
		w.selectRequest(row.RequestID)
	})
}

func (w *workbench) loadInitialState() {
	if w.deps.API == nil {
		w.showFeedback("API 测试服务未初始化", true)
		return
	}
	st := w.deps.API.Status()
	w.applyServiceStatus(st, st.ActiveCollectionID, "", "")
	if st.LastLoadError != "" {
		w.showFeedback("加载警告："+st.LastLoadError, true)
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
	w.mu.Unlock()

	w.syncAllUI()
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

func (w *workbench) syncAllUI() {
	w.mu.Lock()
	w.syncingUI = true
	cols := append([]apitesting.Collection(nil), w.status.Collections...)
	var colCopy *apitesting.Collection
	if w.draft != nil {
		c := cloneCollection(*w.draft)
		colCopy = &c
	}
	activeColID := w.activeCollection
	activeReqID := w.activeRequest
	activeEnvID := w.activeEnv
	runningCol := w.runningCollection
	gitSt := w.gitStatus
	gitBusy := w.gitBusy
	w.mu.Unlock()

	colOpts := make([]fluidui.SelectOption, 0, len(cols))
	for _, c := range cols {
		label := firstNonEmpty(c.Name, "未命名集合")
		colOpts = append(colOpts, fluidui.SelectOption{Value: c.ID, Label: label})
	}
	w.collectionOptsProp.Set(colOpts)
	w.collectionIDProp.Set(activeColID)
	w.canDeleteColProp.Set(len(cols) > 1)
	w.canBatchRunProp.Set(colCopy != nil && len(colCopy.Requests) > 0 && !runningCol)

	if colCopy != nil {
		w.reqCountBadgeProp.Set(fmt.Sprintf("%d", len(colCopy.Requests)))
		w.gitRepoPathProp.Set(colCopy.Git.Path)
		w.gitRemoteProp.Set(colCopy.Git.Remote)
		w.colVarsTextProp.Set(FormatVariablesText(colCopy.Variables))

		envOpts := make([]fluidui.SelectOption, 0, len(colCopy.Environments))
		var activeEnv *apitesting.Environment
		for i := range colCopy.Environments {
			e := colCopy.Environments[i]
			envOpts = append(envOpts, fluidui.SelectOption{
				Value: e.ID,
				Label: firstNonEmpty(e.Name, "未命名环境"),
			})
			if e.ID == activeEnvID {
				eCopy := e
				activeEnv = &eCopy
			}
		}
		w.envOptsProp.Set(envOpts)
		w.envIDProp.Set(activeEnvID)
		w.canDeleteEnvProp.Set(len(colCopy.Environments) > 1)
		if activeEnv != nil {
			w.envNameProp.Set(activeEnv.Name)
			w.envVarsTextProp.Set(FormatVariablesText(activeEnv.Variables))
		} else {
			w.envNameProp.Set("")
			w.envVarsTextProp.Set("")
		}
	} else {
		w.reqCountBadgeProp.Set("0")
		w.gitRepoPathProp.Set("")
		w.gitRemoteProp.Set("")
		w.colVarsTextProp.Set("")
		w.envOptsProp.Set(nil)
		w.envIDProp.Set("")
		w.envNameProp.Set("")
		w.envVarsTextProp.Set("")
		w.canDeleteEnvProp.Set(false)
	}

	w.gitStatusTxtProp.Set(FormatGitStatusSummary(gitSt, gitBusy))

	w.mu.Lock()
	w.syncingUI = false
	w.mu.Unlock()

	w.refreshRequestList()
	w.syncActiveRequestFields(activeReqID)
	w.syncSaveLabel()
	w.invalidateView()
}

func (w *workbench) refreshRequestList() {
	w.mu.Lock()
	var reqs []apitesting.Request
	activeReqID := w.activeRequest
	if w.draft != nil {
		reqs = append([]apitesting.Request(nil), w.draft.Requests...)
	}
	w.mu.Unlock()

	filtered := FilterRequests(reqs, w.filterQueryProp.Get())
	rows := make([]requestRow, 0, len(filtered))
	var selectedRow requestRow
	for _, r := range filtered {
		row := requestRow{
			ID:     r.ID,
			Method: normalizeMethod(r.Method),
			Name:   firstNonEmpty(r.Name, r.URL, "未命名请求"),
			Folder: strings.TrimSpace(r.Folder),
		}
		rows = append(rows, row)
		if r.ID == activeReqID {
			selectedRow = row
		}
	}

	w.mu.Lock()
	w.syncingUI = true
	w.mu.Unlock()

	w.requestRowsProp.Set(rows)
	w.selectedRowProp.Set(selectedRow)
	w.noRequestsVisProp.Set(len(rows) == 0)
	w.reqCountBadgeProp.Set(fmt.Sprintf("%d", len(reqs)))
	w.canDelReqProp.Set(len(reqs) > 1)

	w.mu.Lock()
	w.syncingUI = false
	w.mu.Unlock()
}

func (w *workbench) syncActiveRequestFields(reqID string) {
	w.mu.Lock()
	var active *apitesting.Request
	if w.draft != nil {
		for i := range w.draft.Requests {
			if w.draft.Requests[i].ID == reqID {
				r := cloneRequest(w.draft.Requests[i])
				active = &r
				break
			}
		}
	}
	var cachedResp *apitesting.RunResult
	if reqID != "" {
		if r, ok := w.responses[reqID]; ok {
			rc := r
			cachedResp = &rc
		}
	}
	running := w.runningReq
	w.syncingUI = true
	w.mu.Unlock()

	if active != nil {
		w.hasRequestProp.Set(true)
		w.methodProp.Set(normalizeMethod(active.Method))
		w.urlProp.Set(active.URL)
		w.reqNameProp.Set(active.Name)
		w.reqFolderProp.Set(active.Folder)
		w.paramsTextProp.Set(FormatParamsText(active.Params))
		w.headersTextProp.Set(FormatHeadersText(active.Headers))
		w.bodyModeProp.Set(normalizeBodyMode(active.BodyType))
		w.bodyTextProp.Set(active.Body)
	} else {
		w.hasRequestProp.Set(false)
		w.methodProp.Set("GET")
		w.urlProp.Set("")
		w.reqNameProp.Set("")
		w.reqFolderProp.Set("")
		w.paramsTextProp.Set("")
		w.headersTextProp.Set("")
		w.bodyModeProp.Set("none")
		w.bodyTextProp.Set("")
	}

	w.mu.Lock()
	w.syncingUI = false
	w.mu.Unlock()

	w.applyResponseUI(cachedResp, running)
}

func (w *workbench) applyResponseUI(res *apitesting.RunResult, running bool) {
	statusLabel, statusFg := responseStatusSummary(res, running)
	w.respStatusProp.Set(statusLabel)
	w.respStatusColorProp.Set(statusFg)

	if res == nil {
		w.respElapsedProp.Set("0 ms")
		w.respSizeProp.Set("0 B")
		w.respErrorProp.Set("")
		w.respErrorVisProp.Set(false)
		w.respBodyProp.Set("")
		w.respHeadersProp.Set("")
		w.respHdrTabLabelProp.Set("响应头")
		return
	}

	w.respElapsedProp.Set(fmt.Sprintf("%d ms", res.DurationMs))
	w.respSizeProp.Set(fluiduiapp.FormatBytes(int64(res.BodySize)))

	var notices []string
	if strings.TrimSpace(res.Error) != "" {
		notices = append(notices, "错误："+strings.TrimSpace(res.Error))
	}
	if len(res.MissingVariables) > 0 {
		notices = append(notices, "未定义变量："+strings.Join(res.MissingVariables, ", "))
	}
	if len(res.AssertionResults) > 0 {
		notices = append(notices, fmt.Sprintf("断言：%d/%d 通过", res.Passed, len(res.AssertionResults)))
	}
	noticeText := strings.Join(notices, " · ")
	w.respErrorProp.Set(noticeText)
	w.respErrorVisProp.Set(noticeText != "")

	if w.respBodyProp.Get() != res.Body {
		w.respBodyProp.Set(res.Body)
	}
	hdrText := FormatResponseHeaders(res.Headers)
	if w.respHeadersProp.Get() != hdrText {
		w.respHeadersProp.Set(hdrText)
	}
	if len(res.Headers) > 0 {
		w.respHdrTabLabelProp.Set(fmt.Sprintf("响应头 (%d)", len(res.Headers)))
	} else {
		w.respHdrTabLabelProp.Set("响应头")
	}
}

func (w *workbench) syncSaveLabel() {
	w.mu.Lock()
	dirty := w.dirty
	w.mu.Unlock()
	if dirty {
		w.saveLabelProp.Set("保存 *")
	} else {
		w.saveLabelProp.Set("保存")
	}
}

func (w *workbench) mutateActiveRequest(fn func(*apitesting.Request), refreshList bool) {
	w.mu.Lock()
	if w.draft == nil || w.activeRequest == "" {
		w.mu.Unlock()
		return
	}
	found := false
	for i := range w.draft.Requests {
		if w.draft.Requests[i].ID == w.activeRequest {
			fn(&w.draft.Requests[i])
			w.draft.Requests[i].UpdatedAt = time.Now().Unix()
			w.dirty = true
			found = true
			break
		}
	}
	w.mu.Unlock()
	if !found {
		return
	}
	w.syncSaveLabel()
	if refreshList {
		w.refreshRequestList()
	}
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
	w.mu.Unlock()

	w.refreshRequestList()
	w.syncActiveRequestFields(id)
}

func (w *workbench) selectEnvironment(id string) {
	w.mu.Lock()
	if w.draft == nil {
		w.mu.Unlock()
		return
	}
	var env *apitesting.Environment
	for i := range w.draft.Environments {
		if w.draft.Environments[i].ID == id {
			eCopy := w.draft.Environments[i]
			env = &eCopy
			w.activeEnv = id
			w.draft.ActiveEnvironmentID = id
			w.dirty = true
			break
		}
	}
	if env == nil {
		w.mu.Unlock()
		return
	}
	w.syncingUI = true
	w.mu.Unlock()

	w.envNameProp.Set(env.Name)
	w.envVarsTextProp.Set(FormatVariablesText(env.Variables))

	w.mu.Lock()
	w.syncingUI = false
	w.mu.Unlock()
	w.syncSaveLabel()
}

func (w *workbench) setEditorTab(tab string, utilTag string) {
	w.mu.Lock()
	w.activeEditorTab = tab
	w.activeUtil = utilTag
	w.mu.Unlock()

	w.tabParamsVisProp.Set(tab == editorTabParams)
	w.tabBodyVisProp.Set(tab == editorTabBody)
	w.tabEnvVisProp.Set(tab == editorTabEnv)
	w.tabGitIOVisProp.Set(tab == editorTabGitIO)

	w.tabParamsVarProp.Set(tabVariant(tab == editorTabParams))
	w.tabBodyVarProp.Set(tabVariant(tab == editorTabBody))
	w.tabEnvVarProp.Set(tabVariant(tab == editorTabEnv))
	w.tabGitIOVarProp.Set(tabVariant(tab == editorTabGitIO))

	w.utilEnvVarProp.Set(tabVariant(tab == editorTabEnv))
	w.utilGitVarProp.Set(tabVariant(tab == editorTabGitIO && utilTag == "git"))
	w.utilIOVarProp.Set(tabVariant(tab == editorTabGitIO && utilTag == "io"))
}

func (w *workbench) toggleUtilityPanel(targetTab, utilTag string) {
	w.mu.Lock()
	curTab := w.activeEditorTab
	curUtil := w.activeUtil
	w.mu.Unlock()

	if curTab == targetTab && (utilTag == "" || curUtil == utilTag) {
		w.setEditorTab(editorTabParams, "")
		return
	}
	w.setEditorTab(targetTab, utilTag)
}

func (w *workbench) setResponseTab(tab string) {
	w.mu.Lock()
	w.activeRespTab = tab
	w.mu.Unlock()

	w.respTabBodyVis.Set(tab == respTabBody)
	w.respTabHeadersVis.Set(tab == respTabHeaders)
	w.respTabRunnerVis.Set(tab == respTabRunner)

	w.respTabBodyVar.Set(tabVariant(tab == respTabBody))
	w.respTabHeadersVar.Set(tabVariant(tab == respTabHeaders))
	w.respTabRunnerVar.Set(tabVariant(tab == respTabRunner))
}

func tabVariant(active bool) fluidui.Variant {
	if active {
		return fluidui.Secondary
	}
	return fluidui.Ghost
}

func (w *workbench) showFeedback(msg string, isError bool) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if w.feedbackTimer != nil {
		w.feedbackTimer.Stop()
	}
	w.feedbackTimer = time.AfterFunc(feedbackDuration, func() {
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.feedbackTimer = nil
		w.mu.Unlock()
		w.bannerVisProp.Set(false)
		w.invalidateView()
	})
	w.mu.Unlock()

	if isError {
		w.bannerColorProp.Set(fluiduiapp.ColorDanger)
	} else {
		w.bannerColorProp.Set(fluiduiapp.ColorPrimaryInk)
	}
	w.bannerTextProp.Set(msg)
	w.bannerVisProp.Set(true)
	w.invalidateView()
}

// --- Collection / Request / Environment CRUD ---

func (w *workbench) createCollection() {
	if w.deps.API == nil {
		w.showFeedback("API 测试服务未初始化", true)
		return
	}
	st := w.deps.API.NewCollection()
	if st.LastSaveError != "" {
		w.showFeedback("创建集合失败："+st.LastSaveError, true)
		return
	}
	w.applyServiceStatus(st, st.ActiveCollectionID, "", "")
	w.showFeedback("已创建新集合", false)
}

func (w *workbench) deleteCollection() {
	if w.deps.API == nil {
		w.showFeedback("API 测试服务未初始化", true)
		return
	}
	w.mu.Lock()
	colCount := len(w.status.Collections)
	colID := w.activeCollection
	w.mu.Unlock()
	if colCount <= 1 || colID == "" {
		w.showFeedback("至少保留一个集合", true)
		return
	}
	st := w.deps.API.RemoveCollection(colID)
	if st.LastSaveError != "" {
		w.showFeedback("删除集合失败："+st.LastSaveError, true)
		return
	}
	w.applyServiceStatus(st, st.ActiveCollectionID, "", "")
	w.showFeedback("已删除集合", false)
}

func (w *workbench) addRequest() {
	w.mu.Lock()
	if w.draft == nil {
		w.mu.Unlock()
		w.showFeedback("请先创建集合", true)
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
	w.mu.Unlock()

	w.refreshRequestList()
	w.syncActiveRequestFields(newReq.ID)
	w.syncSaveLabel()
	w.setEditorTab(editorTabParams, "")
}

func (w *workbench) deleteRequest() {
	w.mu.Lock()
	if w.draft == nil || w.activeRequest == "" {
		w.mu.Unlock()
		return
	}
	if len(w.draft.Requests) <= 1 {
		w.mu.Unlock()
		w.showFeedback("至少保留一个请求", true)
		return
	}
	targetID := w.activeRequest
	nextReqs := make([]apitesting.Request, 0, len(w.draft.Requests)-1)
	removedIdx := 0
	for i, r := range w.draft.Requests {
		if r.ID == targetID {
			removedIdx = i
			continue
		}
		nextReqs = append(nextReqs, r)
	}
	w.draft.Requests = nextReqs
	nextIdx := removedIdx
	if nextIdx >= len(nextReqs) {
		nextIdx = len(nextReqs) - 1
	}
	nextID := nextReqs[nextIdx].ID
	w.activeRequest = nextID
	w.draft.ActiveRequestID = nextID
	delete(w.responses, targetID)
	w.dirty = true
	w.mu.Unlock()

	w.refreshRequestList()
	w.syncActiveRequestFields(nextID)
	w.syncSaveLabel()
	w.showFeedback("已删除请求（点击「保存」以持久化）", false)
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
	w.mu.Unlock()

	w.syncAllUI()
	w.showFeedback("已新建环境，编辑后点击「保存变量」生效", false)
}

func (w *workbench) deleteEnvironment() {
	w.mu.Lock()
	if w.draft == nil || len(w.draft.Environments) <= 1 {
		w.mu.Unlock()
		w.showFeedback("至少保留一个环境", true)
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
	w.mu.Unlock()

	w.syncAllUI()
	w.showFeedback("已删除环境（点击「保存变量」以持久化）", false)
}

func (w *workbench) saveCollection() bool {
	if w.deps.API == nil {
		w.showFeedback("API 测试服务未初始化", true)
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
		w.showFeedback("保存失败："+st.LastSaveError, true)
		return false
	}
	w.applyServiceStatus(st, colID, reqID, envID)
	w.showFeedback("已保存集合", false)
	return true
}

func (w *workbench) saveEnvironments() {
	if w.saveCollection() {
		w.showFeedback("环境变量已保存", false)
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
		w.showFeedback("API 测试服务未初始化", true)
		return
	}
	w.mu.Lock()
	if w.runningReq || w.draft == nil || w.activeRequest == "" {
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
		w.showFeedback("请输入请求 URL", true)
		return
	}
	runID := newLocalID("run")
	w.runningReq = true
	w.activeRunID = runID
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

	w.runningVisProp.Set(true)
	w.notRunningProp.Set(false)
	w.applyResponseUI(nil, true)
	w.setResponseTab(respTabBody)
	w.invalidateView()

	pollDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(60 * time.Millisecond)
		defer ticker.Stop()
		lastUpdatedAt := int64(-1)
		lastBodyLen := -1
		lastStatus := -1
		for {
			select {
			case <-pollDone:
				return
			case <-ticker.C:
				snap := api.RunSnapshot(runID)
				if !snap.OK || !snap.Running {
					continue
				}
				hasContent := snap.Result.StatusCode > 0 || snap.Result.BodySize > 0 || snap.Result.Streaming
				w.mu.Lock()
				closed := w.closed
				sameRun := w.activeRunID == runID
				sameActive := w.activeRequest == reqID
				if !closed && sameRun && hasContent {
					w.responses[reqID] = snap.Result
				}
				w.mu.Unlock()
				if closed || !sameRun {
					return
				}
				if !sameActive || !hasContent {
					continue
				}
				if snap.UpdatedAt == lastUpdatedAt && len(snap.Result.Body) == lastBodyLen && snap.Result.StatusCode == lastStatus {
					continue
				}
				lastUpdatedAt = snap.UpdatedAt
				lastBodyLen = len(snap.Result.Body)
				lastStatus = snap.Result.StatusCode
				partial := snap.Result
				w.applyResponseUI(&partial, true)
				w.invalidateView()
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
		}
		w.responses[reqID] = res
		sameActive := w.activeRequest == reqID
		extracted := len(res.ExtractedVariables) > 0
		isDirty := w.dirty
		w.mu.Unlock()

		w.runningVisProp.Set(false)
		w.notRunningProp.Set(true)
		if sameActive {
			w.applyResponseUI(&res, false)
		}
		if extracted && !isDirty {
			st := api.Status()
			w.applyServiceStatus(st, colID, reqID, envID)
		}
		if !res.OK && res.Error != "" {
			w.showFeedback(firstNonEmpty(res.Message, "请求失败")+"："+res.Error, true)
		} else {
			w.showFeedback(firstNonEmpty(res.Message, "请求完成"), false)
		}
		w.invalidateView()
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
		w.showFeedback(firstNonEmpty(res.Message, "正在停止请求"), !res.OK)
	}()
}

func (w *workbench) runCollectionBatch() {
	if w.deps.API == nil {
		w.showFeedback("API 测试服务未初始化", true)
		return
	}
	w.mu.Lock()
	if w.runningCollection || w.draft == nil || len(w.draft.Requests) == 0 {
		w.mu.Unlock()
		return
	}
	isDirty := w.dirty
	w.mu.Unlock()

	// Persist current draft so RunCollection executes latest edits.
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
	colReq := apitesting.CollectionRunRequest{
		CollectionID:   w.draft.ID,
		EnvironmentID:  w.activeEnv,
		TimeoutSeconds: 30,
		Variables:      w.effectiveVariablesLocked(),
		CollectionAuth: w.draft.Auth,
	}
	api := w.deps.API
	w.mu.Unlock()

	w.canBatchRunProp.Set(false)
	w.batchRunLabelProp.Set("运行中...")
	w.runnerSummaryProp.Set(FormatRunnerSummary(nil, true))
	w.runnerRowsProp.Set(nil)
	w.runnerEmptyVisProp.Set(true)
	w.setResponseTab(respTabRunner)
	w.invalidateView()

	go func() {
		res := api.RunCollection(colReq)
		w.applyRunnerResult(res)
	}()
}

func (w *workbench) applyRunnerResult(res apitesting.CollectionRunResult) {
	rows := make([]runnerRow, 0, len(res.Items))
	for _, item := range res.Items {
		rows = append(rows, runnerRow{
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
		})
	}

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.runningCollection = false
	copied := res
	w.runnerResult = &copied
	canRun := w.draft != nil && len(w.draft.Requests) > 0
	w.mu.Unlock()

	w.canBatchRunProp.Set(canRun)
	w.batchRunLabelProp.Set("批量运行")
	w.runnerSummaryProp.Set(FormatRunnerSummary(&copied, false))
	w.runnerRowsProp.Set(rows)
	w.runnerEmptyVisProp.Set(len(rows) == 0)
	w.respRunnerLabelProp.Set(fmt.Sprintf("批量结果 (%d/%d)", res.Passed, len(res.Items)))
	w.showFeedback(firstNonEmpty(res.Message, "批量运行完成"), !res.OK)
	w.invalidateView()
}

// --- Git & Import / Export (always off UI thread) ---

func (w *workbench) configureGit() {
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

	repoPath := strings.TrimSpace(w.gitRepoPathProp.Get())
	remote := strings.TrimSpace(w.gitRemoteProp.Get())

	w.gitNotBusyProp.Set(false)
	w.gitStatusTxtProp.Set(FormatGitStatusSummary(nil, true))
	w.invalidateView()

	go func() {
		res := api.ConfigureGit(colID, repoPath, remote)
		st := api.Status()

		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.gitBusy = false
		w.gitStatus = &res
		w.mu.Unlock()

		w.gitNotBusyProp.Set(true)
		if res.OK {
			w.applyServiceStatus(st, colID, reqID, envID)
		}
		w.gitStatusTxtProp.Set(FormatGitStatusSummary(&res, false))
		w.showFeedback(firstNonEmpty(res.Message, res.Error, "Git 配置完成"), !res.OK)
		w.invalidateView()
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

	w.gitNotBusyProp.Set(false)
	w.gitStatusTxtProp.Set(FormatGitStatusSummary(nil, true))
	w.invalidateView()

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

		w.gitNotBusyProp.Set(true)
		w.gitStatusTxtProp.Set(FormatGitStatusSummary(&res, false))
		w.invalidateView()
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

	w.gitNotBusyProp.Set(false)
	w.gitStatusTxtProp.Set(FormatGitStatusSummary(nil, true))
	w.invalidateView()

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

		w.gitNotBusyProp.Set(true)
		if st != nil {
			w.applyServiceStatus(*st, colID, reqID, envID)
		}
		w.gitStatusTxtProp.Set(FormatGitStatusSummary(&res, false))
		w.showFeedback(firstNonEmpty(res.Message, res.Error, "Git 拉取完成"), !res.OK)
		w.invalidateView()
	}()
}

func (w *workbench) gitCommitPush() {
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

	commitMsg := strings.TrimSpace(w.gitCommitMsgProp.Get())
	w.gitNotBusyProp.Set(false)
	w.gitStatusTxtProp.Set(FormatGitStatusSummary(nil, true))
	w.invalidateView()

	go func() {
		res := api.GitCommitPush(colID, commitMsg)
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.gitBusy = false
		w.gitStatus = &res
		w.mu.Unlock()

		w.gitNotBusyProp.Set(true)
		if res.OK {
			w.gitCommitMsgProp.Set("")
		}
		w.gitStatusTxtProp.Set(FormatGitStatusSummary(&res, false))
		w.showFeedback(firstNonEmpty(res.Message, res.Error, "Git 提交推送完成"), !res.OK)
		w.invalidateView()
	}()
}

func (w *workbench) importRequests() {
	if w.deps.API == nil {
		return
	}
	path := strings.TrimSpace(w.importPathProp.Get())
	if path == "" {
		w.showFeedback("请输入要导入的文件或目录路径", true)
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

	w.ioNotBusyProp.Set(false)
	w.invalidateView()

	go func() {
		res := api.ImportRequests(path, colID)
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.ioBusy = false
		w.mu.Unlock()

		w.ioNotBusyProp.Set(true)
		if res.OK {
			w.applyServiceStatus(res.Status, res.Status.ActiveCollectionID, "", envID)
		}
		w.showFeedback(firstNonEmpty(res.Message, res.Error, "导入完成"), !res.OK)
		w.invalidateView()
	}()
}

func (w *workbench) exportCollection() {
	if w.deps.API == nil {
		return
	}
	path := strings.TrimSpace(w.exportPathProp.Get())
	if path == "" {
		w.showFeedback("请输入导出目标文件路径", true)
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

	w.ioNotBusyProp.Set(false)
	w.invalidateView()

	go func() {
		res := api.ExportCollection(colID, path)
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		w.ioBusy = false
		w.mu.Unlock()

		w.ioNotBusyProp.Set(true)
		msg := firstNonEmpty(res.Message, res.Error, "导出完成")
		if res.OK && res.Path != "" {
			msg = fmt.Sprintf("%s：%s", msg, res.Path)
		}
		w.showFeedback(msg, !res.OK)
		w.invalidateView()
	}()
}

// --- Formatting & Response Actions ---

func (w *workbench) formatRequestJSON() {
	raw := w.bodyTextProp.Get()
	if strings.TrimSpace(raw) == "" {
		w.showFeedback("请求体为空", false)
		return
	}
	formatted, err := FormatJSON(raw)
	if err != nil {
		w.showFeedback("JSON 格式无效："+err.Error(), true)
		return
	}
	w.bodyTextProp.Set(formatted)
	if w.bodyModeProp.Get() == "none" {
		w.bodyModeProp.Set("json")
	}
	w.showFeedback("请求体 JSON 已格式化", false)
}

func (w *workbench) formatResponseJSON() {
	raw := w.respBodyProp.Get()
	if strings.TrimSpace(raw) == "" {
		w.showFeedback("当前响应体为空", false)
		return
	}
	formatted, err := FormatJSON(raw)
	if err != nil {
		w.showFeedback("响应内容不是有效的 JSON", true)
		return
	}
	w.respBodyProp.Set(formatted)
	w.showFeedback("响应 JSON 已格式化", false)
}

func (w *workbench) copyResponseBody() {
	body := w.respBodyProp.Get()
	if body == "" {
		w.showFeedback("没有可复制的响应内容", true)
		return
	}
	if w.deps.CopyText == nil {
		w.showFeedback("剪贴板能力未配置", true)
		return
	}
	if w.deps.CopyText(body) {
		w.showFeedback("响应体已复制到剪贴板", false)
	} else {
		w.showFeedback("复制响应体失败", true)
	}
}

func (w *workbench) clearResponse() {
	w.mu.Lock()
	if w.activeRequest != "" {
		delete(w.responses, w.activeRequest)
	}
	running := w.runningReq
	w.mu.Unlock()
	w.applyResponseUI(nil, running)
}

// --- FluidUI Element Tree ---

func (w *workbench) buildTree() fluidui.Element {
	sidebar := w.buildSidebar()
	mainPane := w.buildMainPane()

	return fluidui.FlexRow(
		sidebar,
		fluiduiapp.DividerV(),
		mainPane,
		fluiduiapp.FloatingTip(idBannerText, w.bannerTextProp, w.bannerVisProp),
	).
		Fill().
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		ClipContent(true)
}

func (w *workbench) buildSidebar() fluidui.Element {
	header := fluidui.FlexRow(
		fluidui.NewIcon(lucide.Send, fluidui.IconOptions{
			Color:       fluiduiapp.ColorPrimary,
			StrokeWidth: 2,
		}).Width(fluidui.Px(15)).Height(fluidui.Px(15)).NoShrink(),
		fluidui.Text("API 测试").FontSize(14).Weight(700).Color(fluiduiapp.ColorForeground).Grow(1).Truncate(true),
		fluidui.NewBadge("0", fluidui.Secondary).BindText(w.reqCountBadgeProp).NoShrink(),
	).Gap(8).Align(fluidui.AlignCenter).Padding(12, 12, 8, 12).NoShrink()

	collectionSelect := fluidui.Select().
		Placeholder("选择集合").
		BindOptions(w.collectionOptsProp).
		BindValue(w.collectionIDProp).
		Fluid()

	collectionActions := fluidui.FlexRow(
		fluidui.Button("+ 集合").Variant(fluidui.Outline).Small().OnClick(w.createCollection).Grow(1),
		fluidui.Button("删除集合").Variant(fluidui.Ghost).Small().BindEnabled(w.canDeleteColProp).OnClick(w.deleteCollection),
	).Gap(6).NoShrink()

	batchRunBtn := fluidui.Button("批量运行").
		Variant(fluidui.Secondary).
		Small().
		BindText(w.batchRunLabelProp).
		BindEnabled(w.canBatchRunProp).
		OnClick(w.runCollectionBatch).
		Fluid()

	collectionBox := fluidui.FlexColumn(
		collectionSelect,
		collectionActions,
		batchRunBtn,
	).Gap(6).Padding(0, 12, 10, 12).NoShrink()

	filterRow := fluidui.FlexRow(
		fluidui.Input().
			ID(idFilterInput).
			Placeholder("筛选请求...").
			BindValue(w.filterQueryProp).
			Grow(1),
		fluidui.Button("+ 请求").
			Variant(fluidui.Default).
			Small().
			OnClick(w.addRequest).
			NoShrink(),
	).Gap(6).Align(fluidui.AlignCenter).Padding(10, 12, 6, 12).NoShrink()

	requestList := fluidui.List(w.requestRowsProp, w.renderRequestRow).
		Key(func(r requestRow) string { return r.ID }).
		Select(w.selectedRowProp).
		OnRow(func(r requestRow) error {
			w.selectRequest(r.ID)
			return nil
		}).
		Grow(1)

	emptyReqs := fluidui.FlexColumn(
		fluidui.NewIcon(lucide.Search, fluidui.IconOptions{Color: fluiduiapp.ColorMuted}).Width(fluidui.Px(18)).Height(fluidui.Px(18)),
		fluidui.Text("暂无匹配请求").FontSize(12).Muted(),
	).Center().Gap(6).Grow(1).BindVisible(w.noRequestsVisProp)

	listContainer := fluidui.FlexColumn(
		requestList,
		emptyReqs,
	).Grow(1).Padding(0, 6, 6, 6).ClipContent(true)

	utilityBar := fluidui.FlexRow(
		fluidui.Button("环境变量").
			ID(idUtilBtnEnv).
			Variant(fluidui.Ghost).
			Small().
			OnClick(func() { w.toggleUtilityPanel(editorTabEnv, "env") }).
			Grow(1),
		fluidui.Button("Git 同步").
			ID(idUtilBtnGit).
			Variant(fluidui.Ghost).
			Small().
			OnClick(func() { w.toggleUtilityPanel(editorTabGitIO, "git") }).
			Grow(1),
		fluidui.Button("导入/导出").
			ID(idUtilBtnIO).
			Variant(fluidui.Ghost).
			Small().
			OnClick(func() { w.toggleUtilityPanel(editorTabGitIO, "io") }).
			Grow(1),
	).Gap(4).Padding(8, 8).Background(fluidui.Solid(fluiduiapp.ColorShellBg)).NoShrink()

	return fluidui.FlexColumn(
		header,
		collectionBox,
		fluiduiapp.DividerH(),
		filterRow,
		listContainer,
		fluiduiapp.DividerH(),
		utilityBar,
	).
		Width(fluidui.Px(244)).
		NoShrink().
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		ClipContent(true)
}

func (w *workbench) renderRequestRow(row requestRow) fluidui.Element {
	fg, bg := methodBadgeColors(row.Method)
	methodPill := fluidui.FlexRow(
		fluidui.Text(row.Method).FontSize(10.5).Weight(700).Color(fg).Truncate(true),
	).
		Width(fluidui.Px(48)).
		Padding(2, 4).
		Center().
		Radius(5).
		Background(fluidui.Solid(bg)).
		NoShrink()

	var textElem fluidui.Element
	if row.Folder != "" {
		textElem = fluidui.FlexColumn(
			fluidui.Text(row.Name).FontSize(12.5).Weight(500).Color(fluiduiapp.ColorForeground).Truncate(true),
			fluidui.Text(row.Folder).FontSize(10.5).Muted().Truncate(true),
		).Gap(1).Grow(1).MinWidth(fluidui.Px(0))
	} else {
		textElem = fluidui.Text(row.Name).FontSize(12.5).Weight(500).Color(fluiduiapp.ColorForeground).Grow(1).MinWidth(fluidui.Px(0)).Truncate(true)
	}

	return fluidui.FlexRow(methodPill, textElem).
		Gap(8).
		Padding(5, 6).
		Align(fluidui.AlignCenter).
		Fluid()
}

func (w *workbench) buildMainPane() fluidui.Element {
	topBar := w.buildTopRequestBar()
	requestEditor := w.buildRequestEditor()
	responsePane := w.buildResponsePane()

	splitWorkspace := fluidui.FlexRow(
		requestEditor,
		fluiduiapp.DividerV(),
		responsePane,
	).Grow(1).MinHeight(fluidui.Px(0)).ClipContent(true)

	return fluidui.FlexColumn(
		topBar,
		fluiduiapp.DividerH(),
		splitWorkspace,
	).Grow(1).MinWidth(fluidui.Px(0)).ClipContent(true)
}

func (w *workbench) buildTopRequestBar() fluidui.Element {
	methodSelect := fluidui.Select().
		Options(httpMethodOptions()).
		BindValue(w.methodProp).
		BindEnabled(w.hasRequestProp).
		Width(fluidui.Px(110)).
		NoShrink()

	urlInput := fluidui.Input().
		ID(idURLInput).
		Placeholder("输入请求地址，例如 {{baseUrl}}/get").
		BindValue(w.urlProp).
		BindEnabled(w.hasRequestProp).
		OnCommit(func(string) { w.sendRequest() }).
		Grow(1)

	sendBtn := fluidui.Button("发送").
		Variant(fluidui.Default).
		BindVisible(w.notRunningProp).
		BindEnabled(w.hasRequestProp).
		OnClick(w.sendRequest).
		NoShrink()

	stopBtn := fluidui.Button("停止").
		Variant(fluidui.Destructive).
		BindVisible(w.runningVisProp).
		OnClick(w.stopRequest).
		NoShrink()

	saveBtn := fluidui.Button("保存").
		Variant(fluidui.Outline).
		BindText(w.saveLabelProp).
		OnClick(func() { w.saveCollection() }).
		NoShrink()

	deleteBtn := fluidui.Button("删除请求").
		Variant(fluidui.Ghost).
		BindEnabled(w.canDelReqProp).
		OnClick(w.deleteRequest).
		NoShrink()

	return fluidui.FlexRow(
		methodSelect,
		urlInput,
		sendBtn,
		stopBtn,
		saveBtn,
		deleteBtn,
	).
		Padding(10, 14).
		Gap(8).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		NoShrink()
}

func (w *workbench) buildRequestEditor() fluidui.Element {
	tabBar := fluidui.FlexRow(
		fluidui.Button("参数 & 请求头").
			ID(idTabBtnParams).
			Variant(fluidui.Secondary).
			Small().
			OnClick(func() { w.setEditorTab(editorTabParams, "") }),
		fluidui.Button("请求体 (Body)").
			ID(idTabBtnBody).
			Variant(fluidui.Ghost).
			Small().
			OnClick(func() { w.setEditorTab(editorTabBody, "") }),
		fluidui.Button("环境变量").
			ID(idTabBtnEnv).
			Variant(fluidui.Ghost).
			Small().
			OnClick(func() { w.setEditorTab(editorTabEnv, "env") }),
		fluidui.Button("Git / 导入导出").
			ID(idTabBtnGitIO).
			Variant(fluidui.Ghost).
			Small().
			OnClick(func() { w.setEditorTab(editorTabGitIO, "git") }),
	).
		Gap(6).
		Padding(8, 12).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		NoShrink()

	paramsPanel := w.buildParamsHeadersPanel()
	bodyPanel := w.buildBodyPanel()
	envPanel := w.buildEnvPanel()
	gitIOPanel := w.buildGitIOPanel()

	panelBody := fluidui.FlexColumn(
		paramsPanel,
		bodyPanel,
		envPanel,
		gitIOPanel,
	).Grow(1).MinHeight(fluidui.Px(0)).Padding(12).ClipContent(true)

	return fluidui.FlexColumn(
		tabBar,
		fluiduiapp.DividerH(),
		panelBody,
	).
		Grow(1).
		MinWidth(fluidui.Px(0)).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		ClipContent(true)
}

func (w *workbench) buildParamsHeadersPanel() fluidui.Element {
	metaRow := fluidui.FlexRow(
		fluidui.FlexColumn(
			fluidui.Text("请求名称").FontSize(11.5).Weight(600).Muted(),
			fluidui.Input().Placeholder("请求名称").BindValue(w.reqNameProp).BindEnabled(w.hasRequestProp).Fluid(),
		).Gap(4).Grow(1).MinWidth(fluidui.Px(0)),
		fluidui.FlexColumn(
			fluidui.Text("分组目录").FontSize(11.5).Weight(600).Muted(),
			fluidui.Input().Placeholder("可选分组").BindValue(w.reqFolderProp).BindEnabled(w.hasRequestProp).Fluid(),
		).Gap(4).Width(fluidui.Px(140)).NoShrink(),
	).Gap(8).NoShrink()

	paramsBox := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.Text("Query 参数").FontSize(12).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1),
			fluidui.Text("每行 key=value，# 开头禁用").FontSize(11).Muted().NoShrink(),
		).Align(fluidui.AlignCenter).NoShrink(),
		fluidui.NewTextarea(fluidui.TextareaProps{
			Placeholder: "page=1\nsize=20\n# debug=true",
		}).
			WithFontFamily(fluidui.MonospaceFont).
			FontSize(12.5).
			BindValue(w.paramsTextProp).
			BindEnabled(w.hasRequestProp).
			Grow(1).
			MinHeight(fluidui.Px(90)).
			Fluid(),
	).Gap(6).Grow(1).MinHeight(fluidui.Px(110))

	headersBox := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.Text("请求头 (Headers)").FontSize(12).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1),
			fluidui.Text("每行 Key: Value，# 开头禁用").FontSize(11).Muted().NoShrink(),
		).Align(fluidui.AlignCenter).NoShrink(),
		fluidui.NewTextarea(fluidui.TextareaProps{
			Placeholder: "Accept: application/json\nAuthorization: Bearer {{token}}",
		}).
			WithFontFamily(fluidui.MonospaceFont).
			FontSize(12.5).
			BindValue(w.headersTextProp).
			BindEnabled(w.hasRequestProp).
			Grow(1).
			MinHeight(fluidui.Px(90)).
			Fluid(),
	).Gap(6).Grow(1).MinHeight(fluidui.Px(110))

	return fluidui.FlexColumn(
		metaRow,
		paramsBox,
		headersBox,
	).Gap(10).Grow(1).MinHeight(fluidui.Px(0)).BindVisible(w.tabParamsVisProp)
}

func (w *workbench) buildBodyPanel() fluidui.Element {
	toolbar := fluidui.FlexRow(
		fluidui.Text("Body 模式").FontSize(12).Weight(600).Color(fluiduiapp.ColorForeground).NoShrink(),
		fluidui.Select().
			Options(bodyModeOptions()).
			BindValue(w.bodyModeProp).
			BindEnabled(w.hasRequestProp).
			Width(fluidui.Px(150)).
			NoShrink(),
		fluidui.FlexRow().Grow(1),
		fluidui.Button("格式化 JSON").
			Variant(fluidui.Outline).
			Small().
			BindEnabled(w.hasRequestProp).
			OnClick(w.formatRequestJSON).
			NoShrink(),
	).Gap(8).Align(fluidui.AlignCenter).NoShrink()

	editor := fluidui.NewTextarea(fluidui.TextareaProps{
		Placeholder: "{\n  \"key\": \"value\"\n}",
		LineNumbers: true,
	}).
		WithFontFamily(fluidui.MonospaceFont).
		FontSize(12.5).
		BindValue(w.bodyTextProp).
		BindEnabled(w.hasRequestProp).
		Grow(1).
		MinHeight(fluidui.Px(160)).
		Fluid()

	return fluidui.FlexColumn(
		toolbar,
		editor,
	).Gap(8).Grow(1).MinHeight(fluidui.Px(0)).BindVisible(w.tabBodyVisProp)
}

func (w *workbench) buildEnvPanel() fluidui.Element {
	envTopRow := fluidui.FlexRow(
		fluidui.Select().
			Placeholder("选择环境").
			BindOptions(w.envOptsProp).
			BindValue(w.envIDProp).
			Grow(1),
		fluidui.Button("+ 环境").Variant(fluidui.Outline).Small().OnClick(w.addEnvironment).NoShrink(),
		fluidui.Button("删除").Variant(fluidui.Ghost).Small().BindEnabled(w.canDeleteEnvProp).OnClick(w.deleteEnvironment).NoShrink(),
		fluidui.Button("保存变量").Variant(fluidui.Default).Small().OnClick(w.saveEnvironments).NoShrink(),
	).Gap(6).Align(fluidui.AlignCenter).NoShrink()

	envNameRow := fluidui.FlexRow(
		fluidui.Text("环境名称").FontSize(12).Weight(600).Muted().Width(fluidui.Px(64)).NoShrink(),
		fluidui.Input().Placeholder("例如：开发环境 / 生产环境").BindValue(w.envNameProp).Grow(1),
	).Gap(8).Align(fluidui.AlignCenter).NoShrink()

	envVarsBox := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.Text("当前环境变量").FontSize(12).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1),
			fluidui.Text("每行 KEY=VALUE（优先覆盖集合变量）").FontSize(11).Muted().NoShrink(),
		).Align(fluidui.AlignCenter).NoShrink(),
		fluidui.NewTextarea(fluidui.TextareaProps{
			Placeholder: "baseUrl=https://api.dev.example.com\ntoken=dev-token",
		}).
			WithFontFamily(fluidui.MonospaceFont).
			FontSize(12.5).
			BindValue(w.envVarsTextProp).
			Grow(1).
			MinHeight(fluidui.Px(90)).
			Fluid(),
	).Gap(6).Grow(1).MinHeight(fluidui.Px(110))

	colVarsBox := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.Text("集合共享变量").FontSize(12).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1),
			fluidui.Text("每行 KEY=VALUE，# 开头禁用").FontSize(11).Muted().NoShrink(),
		).Align(fluidui.AlignCenter).NoShrink(),
		fluidui.NewTextarea(fluidui.TextareaProps{
			Placeholder: "baseUrl=https://httpbin.org",
		}).
			WithFontFamily(fluidui.MonospaceFont).
			FontSize(12.5).
			BindValue(w.colVarsTextProp).
			Grow(1).
			MinHeight(fluidui.Px(80)).
			Fluid(),
	).Gap(6).Grow(1).MinHeight(fluidui.Px(100))

	return fluidui.FlexColumn(
		envTopRow,
		envNameRow,
		envVarsBox,
		colVarsBox,
	).Gap(10).Grow(1).MinHeight(fluidui.Px(0)).BindVisible(w.tabEnvVisProp)
}

func (w *workbench) buildGitIOPanel() fluidui.Element {
	gitCard := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.GitBranch, fluidui.IconOptions{Color: fluiduiapp.ColorPrimary}).Width(fluidui.Px(15)).Height(fluidui.Px(15)).NoShrink(),
			fluidui.Text("Git 仓库同步").FontSize(13).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1),
			fluidui.Button("刷新状态").Variant(fluidui.Ghost).Small().BindEnabled(w.gitNotBusyProp).OnClick(w.refreshGitStatus).NoShrink(),
		).Gap(6).Align(fluidui.AlignCenter),
		fluidui.Text("本地仓库目录").FontSize(11.5).Muted(),
		fluidui.Input().Placeholder("例如：D:\\repos\\api-collections").BindValue(w.gitRepoPathProp).Fluid(),
		fluidui.Text("远端地址（可选）").FontSize(11.5).Muted(),
		fluidui.Input().Placeholder("https://... 或 git@...").BindValue(w.gitRemoteProp).Fluid(),
		fluidui.Text("提交说明（提交推送时使用）").FontSize(11.5).Muted(),
		fluidui.Input().Placeholder("留空则自动生成提交说明").BindValue(w.gitCommitMsgProp).Fluid(),
		fluidui.FlexRow(
			fluidui.Button("保存配置").Variant(fluidui.Outline).Small().BindEnabled(w.gitNotBusyProp).OnClick(w.configureGit),
			fluidui.Button("拉取 (Pull)").Variant(fluidui.Secondary).Small().BindEnabled(w.gitNotBusyProp).OnClick(w.gitPull),
			fluidui.Button("提交推送 (Push)").Variant(fluidui.Default).Small().BindEnabled(w.gitNotBusyProp).OnClick(w.gitCommitPush),
		).Gap(6).Wrap(),
		fluidui.FlexColumn(
			fluidui.Text("").BindText(w.gitStatusTxtProp).FontSize(11.5).Color(fluiduiapp.ColorForeground).WithFontFamily(fluidui.MonospaceFont),
		).
			Padding(8, 10).
			Radius(8).
			Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
			Border(1, fluidui.Solid(fluiduiapp.ColorBorder)),
	).
		Padding(12).
		Gap(8).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()

	ioCard := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.FolderOpen, fluidui.IconOptions{Color: fluiduiapp.ColorPrimary}).Width(fluidui.Px(15)).Height(fluidui.Px(15)).NoShrink(),
			fluidui.Text("导入 / 导出").FontSize(13).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1),
		).Gap(6).Align(fluidui.AlignCenter),
		fluidui.Text("导入路径（支持 Postman / Fancun JSON / Bruno .bru 文件或目录）").FontSize(11.5).Muted(),
		fluidui.FlexRow(
			fluidui.Input().Placeholder("输入待导入的文件或目录路径").BindValue(w.importPathProp).Grow(1),
			fluidui.Button("导入请求").Variant(fluidui.Outline).Small().BindEnabled(w.ioNotBusyProp).OnClick(w.importRequests).NoShrink(),
		).Gap(6).Align(fluidui.AlignCenter),
		fluidui.Text("导出路径（导出当前集合为 JSON）").FontSize(11.5).Muted(),
		fluidui.FlexRow(
			fluidui.Input().Placeholder("例如：D:\\exports\\collection.json").BindValue(w.exportPathProp).Grow(1),
			fluidui.Button("导出集合").Variant(fluidui.Outline).Small().BindEnabled(w.ioNotBusyProp).OnClick(w.exportCollection).NoShrink(),
		).Gap(6).Align(fluidui.AlignCenter),
	).
		Padding(12).
		Gap(8).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()

	return fluidui.ScrollArea(
		fluidui.FlexColumn(
			gitCard,
			ioCard,
		).Gap(10).Padding(0, 2, 4, 0).Fluid(),
	).Grow(1).BindVisible(w.tabGitIOVisProp)
}

func (w *workbench) buildResponsePane() fluidui.Element {
	statusPill := fluidui.FlexRow(
		fluidui.Text("就绪").
			ID(idStatusBadge).
			BindText(w.respStatusProp).
			FontSize(12).
			Weight(700).
			Color(fluiduiapp.ColorMuted).
			Truncate(true),
	).
		Padding(4, 10).
		Radius(6).
		Background(fluidui.Solid(fluiduiapp.ColorSubtleBg)).
		NoShrink()

	statusStrip := fluidui.FlexRow(
		statusPill,
		fluidui.Text("0 ms").BindText(w.respElapsedProp).FontSize(12).Muted().WithFontFamily(fluidui.MonospaceFont).NoShrink(),
		fluidui.Text("0 B").BindText(w.respSizeProp).FontSize(12).Muted().WithFontFamily(fluidui.MonospaceFont).NoShrink(),
		fluidui.FlexRow().Grow(1),
		fluidui.Button("复制响应体").Variant(fluidui.Outline).Small().OnClick(w.copyResponseBody).NoShrink(),
		fluidui.Button("格式化 JSON").Variant(fluidui.Outline).Small().OnClick(w.formatResponseJSON).NoShrink(),
		fluidui.Button("清空").Variant(fluidui.Ghost).Small().OnClick(w.clearResponse).NoShrink(),
	).
		Padding(8, 12).
		Gap(8).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		NoShrink()

	respTabs := fluidui.FlexRow(
		fluidui.Button("响应体").
			ID(idRespTabBody).
			Variant(fluidui.Secondary).
			Small().
			OnClick(func() { w.setResponseTab(respTabBody) }),
		fluidui.Button("响应头").
			ID(idRespTabHeaders).
			Variant(fluidui.Ghost).
			Small().
			BindText(w.respHdrTabLabelProp).
			OnClick(func() { w.setResponseTab(respTabHeaders) }),
		fluidui.Button("批量结果").
			ID(idRespTabRunner).
			Variant(fluidui.Ghost).
			Small().
			BindText(w.respRunnerLabelProp).
			OnClick(func() { w.setResponseTab(respTabRunner) }),
	).
		Gap(6).
		Padding(6, 12).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		NoShrink()

	errorNotice := fluidui.FlexRow(
		fluidui.Text("").BindText(w.respErrorProp).FontSize(12).Color(fluiduiapp.ColorDanger).Grow(1).Truncate(true),
	).
		Padding(6, 10).
		Radius(8).
		Background(fluidui.Solid(fluiduiapp.ColorDangerSoft)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		BindVisible(w.respErrorVisProp).
		NoShrink()

	bodyTab := fluidui.FlexColumn(
		errorNotice,
		fluidui.NewTextarea(fluidui.TextareaProps{
			Placeholder: "发送请求后将在此显示响应正文...",
			LineNumbers: true,
		}).
			WithFontFamily(fluidui.MonospaceFont).
			FontSize(12.5).
			BindValue(w.respBodyProp).
			Grow(1).
			MinHeight(fluidui.Px(160)).
			Fluid(),
	).Gap(8).Grow(1).MinHeight(fluidui.Px(0)).BindVisible(w.respTabBodyVis)

	headersTab := fluidui.FlexColumn(
		fluidui.NewTextarea(fluidui.TextareaProps{
			Placeholder: "暂无响应头",
		}).
			WithFontFamily(fluidui.MonospaceFont).
			FontSize(12.5).
			BindValue(w.respHeadersProp).
			Grow(1).
			MinHeight(fluidui.Px(160)).
			Fluid(),
	).Grow(1).MinHeight(fluidui.Px(0)).BindVisible(w.respTabHeadersVis)

	runnerSummaryCard := fluidui.FlexRow(
		fluidui.Text("").BindText(w.runnerSummaryProp).FontSize(12.5).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1).Truncate(true),
	).
		Padding(8, 12).
		Radius(8).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()

	runnerList := fluidui.List(w.runnerRowsProp, w.renderRunnerRow).
		Key(func(r runnerRow) string { return r.RequestID }).
		Select(w.runnerSelectedProp).
		OnRow(func(r runnerRow) error {
			if r.RequestID != "" {
				w.selectRequest(r.RequestID)
			}
			return nil
		}).
		Grow(1)

	runnerEmpty := fluidui.FlexColumn(
		fluidui.NewIcon(lucide.Play, fluidui.IconOptions{Color: fluiduiapp.ColorMuted}).Width(fluidui.Px(20)).Height(fluidui.Px(20)),
		fluidui.Text("暂无批量运行结果").FontSize(12.5).Muted(),
	).Center().Gap(6).Grow(1).BindVisible(w.runnerEmptyVisProp)

	runnerTab := fluidui.FlexColumn(
		runnerSummaryCard,
		runnerList,
		runnerEmpty,
	).Gap(8).Grow(1).MinHeight(fluidui.Px(0)).BindVisible(w.respTabRunnerVis)

	contentArea := fluidui.FlexColumn(
		bodyTab,
		headersTab,
		runnerTab,
	).Grow(1).MinHeight(fluidui.Px(0)).Padding(12).ClipContent(true)

	return fluidui.FlexColumn(
		statusStrip,
		fluiduiapp.DividerH(),
		respTabs,
		fluiduiapp.DividerH(),
		contentArea,
	).
		Grow(1).
		MinWidth(fluidui.Px(0)).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		ClipContent(true)
}

func (w *workbench) renderRunnerRow(row runnerRow) fluidui.Element {
	statusFg := fluiduiapp.ColorPrimaryInk
	statusBg := fluiduiapp.ColorPrimarySoft
	statusTag := "通过"
	if !row.OK {
		statusFg = fluiduiapp.ColorDanger
		statusBg = fluiduiapp.ColorDangerSoft
		statusTag = "失败"
	}

	badge := fluidui.FlexRow(
		fluidui.Text(statusTag).FontSize(10.5).Weight(700).Color(statusFg),
	).
		Width(fluidui.Px(40)).
		Padding(2, 4).
		Center().
		Radius(5).
		Background(fluidui.Solid(statusBg)).
		NoShrink()

	methodFg, methodBg := methodBadgeColors(row.Method)
	methodBadge := fluidui.FlexRow(
		fluidui.Text(row.Method).FontSize(10.5).Weight(700).Color(methodFg),
	).
		Width(fluidui.Px(46)).
		Padding(2, 4).
		Center().
		Radius(5).
		Background(fluidui.Solid(methodBg)).
		NoShrink()

	detail := fmt.Sprintf("%d · %d ms", row.StatusCode, row.DurationMs)
	if row.Error != "" {
		detail = row.Error
	} else if row.Passed+row.Failed > 0 {
		detail = fmt.Sprintf("%d · %d ms · 断言 %d/%d", row.StatusCode, row.DurationMs, row.Passed, row.Passed+row.Failed)
	}

	info := fluidui.FlexColumn(
		fluidui.Text(row.Name).FontSize(12.5).Weight(600).Color(fluiduiapp.ColorForeground).Truncate(true),
		fluidui.Text(detail).FontSize(11).Muted().Truncate(true),
	).Gap(2).Grow(1).MinWidth(fluidui.Px(0))

	return fluidui.FlexRow(badge, methodBadge, info).
		Gap(8).
		Padding(6, 8).
		Align(fluidui.AlignCenter).
		Fluid()
}
