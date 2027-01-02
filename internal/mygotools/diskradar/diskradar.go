package diskradar

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	dr "fancun/internal/diskradar"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
)

// Deps holds backend dependencies and optional host callbacks for the Disk Radar view.
type Deps struct {
	Service       *dr.Service
	CopyText      func(string) error
	OpenFolder    func(string) error
	PickDirectory func() (string, error)
}

type viewStage int

const (
	stagePicker viewStage = iota
	stageWorkspace
)

type viewTab int

const (
	tabTreemap viewTab = iota
	tabDevCaches
	tabSparseCloud
)

type cacheFilter string

const (
	filterAll      cacheFilter = "all"
	filterCargo    cacheFilter = "cargo_target"
	filterNode     cacheFilter = "node_modules"
	filterUV       cacheFilter = "uv_cache"
	filterBackup   cacheFilter = "app_backup"
	filterOtherDev cacheFilter = "other"
)

const (
	minDetailLevel = 1
	maxDetailLevel = 5
	defDetailLevel = 3
)

type deletingItem struct {
	path      string
	name      string
	bytes     uint64
	startedAt time.Time
}

type modelSnapshot struct {
	stage         viewStage
	drives        []dr.DriveInfo
	selectedRoot  string
	scanning      bool
	progress      dr.ScanProgress
	result        *dr.ScanResult
	resultRev     uint64
	lastErr       string
	activeTab     viewTab
	metric        dr.TreemapMetric
	showCloud     bool
	showFreeSpace bool
	catFilter     cacheFilter
	maxDepth      int
	expandedDepth map[string]int
	expandedRev   uint64
	filterQuery   string
	canBack       bool
	currentPath   string
	selectedPath  string
	hoveredPath   string
	confirmDelete string
	deleting      map[string]deletingItem
	deletingRev   uint64
}

type viewSignals struct {
	stage            *ui.Signal[viewStage]
	drives           *ui.Signal[[]dr.DriveInfo]
	selectedRoot     *ui.Signal[string]
	scanning         *ui.Signal[bool]
	progress         *ui.Signal[dr.ScanProgress]
	result           *ui.Signal[*dr.ScanResult]
	resultRev        *ui.Signal[uint64]
	lastErr          *ui.Signal[string]
	activeTab        *ui.Signal[viewTab]
	metric           *ui.Signal[dr.TreemapMetric]
	showCloud        *ui.Signal[bool]
	showFreeSpace    *ui.Signal[bool]
	optionsOpen      *ui.Signal[bool]
	catFilter        *ui.Signal[cacheFilter]
	maxDepth         *ui.Signal[int]
	expandedRev      *ui.Signal[uint64]
	filterQuery      *ui.Signal[string]
	canBack          *ui.Signal[bool]
	currentPath      *ui.Signal[string]
	selectedPath     *ui.Signal[string]
	hoveredPath      *ui.Signal[string]
	hoveredNode      *ui.Signal[*dr.Node]
	confirmDelete    *ui.Signal[string]
	deletingRev      *ui.Signal[uint64]
	deletingCount    *ui.Signal[int]
	deletingTick     *ui.Signal[int64]
	splitWidth       *ui.Signal[float32]
	sidebarCollapsed *ui.Signal[bool]
	outlineExpanded  *ui.Set[string]
	outlineSort      *ui.Signal[ui.SortOrder]
	cacheSort        *ui.Signal[ui.SortOrder]
	sparseSort       *ui.Signal[ui.SortOrder]
	cloudSort        *ui.Signal[ui.SortOrder]
	sparseSplitPct   *ui.Signal[float32]
}

type controller struct {
	deps Deps

	mu      sync.Mutex
	win     *mygo.Window
	uiCtx   *ui.Context
	sigs    *viewSignals
	stopped bool

	state modelSnapshot

	// Navigation history stack
	history      []string
	historyIndex int

	// Hover, double-click disambiguation, right-click target & geometry cache
	hoveredRect          *dr.NestedTreemapRect
	hoverX               float32
	hoverY               float32
	hoverActive          bool
	lastSingleExpandPath string
	lastSingleExpandX    float32
	lastSingleExpandY    float32
	menuTarget           *dr.NestedTreemapRect
	lastCanvasR          ui.Rect
	lastRects            []dr.NestedTreemapRect

	// Smooth 30fps GPU layout animator
	anim *treemapAnimator

	// Counter tracking reactive treemap Memo recomputations (for perf verification)
	treemapComputes atomic.Int64

	toasts mygoui.ToastQueue
}

// NewView builds the native retained mygo 1.0 Disk Radar view.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	ctrl := newController(deps)
	content = ui.View(ctrl.render)
	bindWindow = func(w *mygo.Window) {
		ctrl.mu.Lock()
		if ctrl.stopped {
			ctrl.mu.Unlock()
			return
		}
		ctrl.win = w
		ctrl.mu.Unlock()
		ctrl.refreshDrives()
	}
	refresh = ctrl.refreshDrives
	cleanup = ctrl.cleanup
	return content, bindWindow, refresh, cleanup
}

func newController(deps Deps) *controller {
	if deps.Service == nil {
		deps.Service = dr.NewService()
	}
	c := &controller{
		deps: deps,
		state: modelSnapshot{
			stage:         stagePicker,
			activeTab:     tabTreemap,
			metric:        dr.MetricPhysical,
			catFilter:     filterAll,
			maxDepth:      defDetailLevel,
			expandedDepth: make(map[string]int),
			deleting:      make(map[string]deletingItem),
		},
		anim: newTreemapAnimator(),
	}
	c.state.drives = deps.Service.ListDrives()
	if len(c.state.drives) > 0 {
		c.state.selectedRoot = c.state.drives[0].Path
	}

	deps.Service.SetOnLiveUpdate(func(res *dr.ScanResult) {
		c.handleLiveResultUpdate(res)
	})

	if prev := deps.Service.LastResult(); prev != nil && prev.Tree != nil {
		c.state.stage = stageWorkspace
		c.state.result = prev
		c.state.resultRev = 1
		c.state.selectedRoot = prev.Root
		c.state.currentPath = prev.Tree.Path
		c.state.selectedPath = prev.Tree.Path
		c.history = []string{prev.Tree.Path}
		c.historyIndex = 0
	}
	return c
}

func (c *controller) notifyUI() {
	c.mu.Lock()
	if c.stopped || c.uiCtx == nil || c.sigs == nil {
		c.mu.Unlock()
		return
	}
	ctx := c.uiCtx
	sigs := c.sigs
	c.mu.Unlock()

	ctx.Post(func() {
		c.syncSignalsOnUIThread(sigs)
	})
}

func (c *controller) syncSignalsOnUIThread(sigs *viewSignals) {
	c.mu.Lock()
	if c.stopped || c.sigs != sigs {
		c.mu.Unlock()
		return
	}
	st := c.state
	drivesCopy := append([]dr.DriveInfo(nil), st.drives...)
	delCount := len(st.deleting)
	c.mu.Unlock()

	sigs.stage.Set(st.stage)
	sigs.drives.Set(drivesCopy)
	sigs.selectedRoot.Set(st.selectedRoot)
	sigs.scanning.Set(st.scanning)
	sigs.progress.Set(st.progress)
	sigs.result.Set(st.result)
	sigs.resultRev.Set(st.resultRev)
	sigs.lastErr.Set(st.lastErr)
	sigs.activeTab.Set(st.activeTab)
	sigs.metric.Set(st.metric)
	sigs.showCloud.Set(st.showCloud)
	sigs.showFreeSpace.Set(st.showFreeSpace)
	sigs.catFilter.Set(st.catFilter)
	sigs.maxDepth.Set(st.maxDepth)
	sigs.expandedRev.Set(st.expandedRev)
	sigs.canBack.Set(st.canBack)
	sigs.currentPath.Set(st.currentPath)
	sigs.selectedPath.Set(st.selectedPath)
	sigs.confirmDelete.Set(st.confirmDelete)
	sigs.deletingRev.Set(st.deletingRev)
	sigs.deletingCount.Set(delCount)
	if sigs.filterQuery.Peek() != st.filterQuery {
		sigs.filterQuery.Set(st.filterQuery)
	}
}

func (c *controller) cleanup() {
	c.mu.Lock()
	c.stopped = true
	c.win = nil
	c.uiCtx = nil
	c.sigs = nil
	c.mu.Unlock()
	if c.deps.Service != nil {
		c.deps.Service.SetOnLiveUpdate(nil)
		c.deps.Service.CancelScan()
	}
}

func (c *controller) window() *mygo.Window {
	c.mu.Lock()
	w := c.win
	c.mu.Unlock()
	return w
}

func (c *controller) refreshDrives() {
	drives := c.deps.Service.ListDrives()
	c.mu.Lock()
	c.state.drives = drives
	if c.state.selectedRoot == "" && len(drives) > 0 {
		c.state.selectedRoot = drives[0].Path
	}
	c.mu.Unlock()
	c.notifyUI()
}

func (c *controller) returnToPicker() {
	if c.deps.Service != nil {
		c.deps.Service.CancelScan()
	}
	c.mu.Lock()
	c.state.stage = stagePicker
	c.state.scanning = false
	c.state.lastErr = ""
	c.state.confirmDelete = ""
	c.state.hoveredPath = ""
	c.hoveredRect = nil
	c.hoverActive = false
	c.menuTarget = nil
	c.anim.Reset()
	c.mu.Unlock()
	c.refreshDrives()
}

func (c *controller) setResult(res *dr.ScanResult) {
	c.mu.Lock()
	c.state.result = res
	c.state.resultRev++
	c.state.scanning = false
	c.state.lastErr = ""
	c.state.confirmDelete = ""
	c.state.hoveredPath = ""
	c.hoveredRect = nil
	c.hoverActive = false
	c.menuTarget = nil
	c.state.expandedDepth = make(map[string]int)
	c.state.expandedRev++
	c.lastSingleExpandPath = ""
	c.anim.Reset()
	if res != nil {
		c.state.stage = stageWorkspace
		c.state.selectedRoot = res.Root
		if res.Tree != nil {
			c.state.currentPath = res.Tree.Path
			c.state.selectedPath = res.Tree.Path
			c.history = []string{res.Tree.Path}
			c.historyIndex = 0
			c.state.canBack = false
		} else {
			c.state.currentPath = ""
			c.state.selectedPath = ""
			c.history = nil
			c.historyIndex = -1
			c.state.canBack = false
		}
	}
	c.mu.Unlock()
	if c.deps.Service != nil {
		c.deps.Service.SetResult(res)
	}
	c.notifyUI()
}

func (c *controller) handleLiveResultUpdate(res *dr.ScanResult) {
	if res == nil {
		return
	}
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	c.state.result = res
	c.state.resultRev++
	if res.Tree != nil {
		c.state.currentPath = resolveExistingDirPath(res.Tree, c.state.currentPath)
		if c.state.selectedPath != "" && dr.FindNodeByPath(res.Tree, c.state.selectedPath) == nil {
			c.state.selectedPath = c.state.currentPath
		}
		if c.state.hoveredPath != "" && dr.FindNodeByPath(res.Tree, c.state.hoveredPath) == nil {
			c.state.hoveredPath = ""
			c.hoveredRect = nil
		}
		if c.menuTarget != nil && c.menuTarget.Node != nil && dr.FindNodeByPath(res.Tree, c.menuTarget.Node.Path) == nil {
			c.menuTarget = nil
		}
	}
	c.mu.Unlock()
	c.notifyUI()
}

func resolveExistingDirPath(root *dr.Node, curPath string) string {
	if root == nil {
		return ""
	}
	if curPath == "" {
		return root.Path
	}
	p := curPath
	for i := 0; i < 64; i++ {
		if n := dr.FindNodeByPath(root, p); n != nil && n.IsDir {
			return n.Path
		}
		parent := filepath.Dir(p)
		if parent == p || parent == "" || parent == "." {
			break
		}
		p = parent
	}
	return root.Path
}

func (c *controller) navigateTo(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	c.mu.Lock()
	if dr.NormalizePathLower(path) == dr.NormalizePathLower(c.state.currentPath) {
		c.state.selectedPath = path
		c.mu.Unlock()
		c.notifyUI()
		return
	}
	if c.historyIndex >= 0 && c.historyIndex < len(c.history)-1 {
		c.history = c.history[:c.historyIndex+1]
	}
	c.history = append(c.history, path)
	c.historyIndex = len(c.history) - 1
	c.state.canBack = c.historyIndex > 0
	c.state.currentPath = path
	c.state.selectedPath = path
	c.state.hoveredPath = ""
	c.hoveredRect = nil
	c.state.confirmDelete = ""
	c.lastSingleExpandPath = ""
	c.mu.Unlock()
	c.notifyUI()
}

func (c *controller) goBack() {
	c.mu.Lock()
	if c.historyIndex <= 0 || c.historyIndex-1 >= len(c.history) {
		c.mu.Unlock()
		return
	}
	c.historyIndex--
	target := c.history[c.historyIndex]
	c.state.canBack = c.historyIndex > 0
	c.state.currentPath = target
	c.state.selectedPath = target
	c.state.hoveredPath = ""
	c.hoveredRect = nil
	c.state.confirmDelete = ""
	c.lastSingleExpandPath = ""
	c.mu.Unlock()
	c.notifyUI()
}

func (c *controller) goUp() {
	c.mu.Lock()
	res := c.state.result
	curPath := c.state.currentPath
	c.mu.Unlock()
	if res == nil || res.Tree == nil {
		return
	}
	crumbs := dr.BuildBreadcrumbs(res.Tree, curPath)
	if len(crumbs) >= 2 {
		c.navigateTo(crumbs[len(crumbs)-2].Path)
	}
}

func (c *controller) adjustDetailLevel(delta int) {
	c.mu.Lock()
	next := c.state.maxDepth + delta
	if next < minDetailLevel {
		next = minDetailLevel
	}
	if next > maxDetailLevel {
		next = maxDetailLevel
	}
	changed := next != c.state.maxDepth
	c.state.maxDepth = next
	c.mu.Unlock()
	if changed {
		c.notifyUI()
	}
}

func (c *controller) expandInPlace(path string) {
	norm := dr.NormalizePathLower(path)
	if norm == "" {
		return
	}
	c.mu.Lock()
	if c.state.expandedDepth == nil {
		c.state.expandedDepth = make(map[string]int)
	}
	if c.state.expandedDepth[norm] < 4 {
		c.state.expandedDepth[norm]++
		c.state.expandedRev++
	}
	c.mu.Unlock()
	c.notifyUI()
}

func (c *controller) collapseInPlace(path string) {
	norm := dr.NormalizePathLower(path)
	if norm == "" {
		return
	}
	c.mu.Lock()
	if c.state.expandedDepth != nil && c.state.expandedDepth[norm] > 0 {
		delete(c.state.expandedDepth, norm)
		c.state.expandedRev++
	}
	c.mu.Unlock()
	c.notifyUI()
}

func (c *controller) setActiveTab(tab viewTab) {
	c.mu.Lock()
	c.state.activeTab = tab
	c.state.confirmDelete = ""
	c.mu.Unlock()
	c.notifyUI()
}

func (c *controller) setFilterQuery(q string) {
	c.mu.Lock()
	c.state.filterQuery = q
	c.mu.Unlock()
	c.notifyUI()
}

func (c *controller) setShowFreeSpace(on bool) {
	c.mu.Lock()
	c.state.showFreeSpace = on
	c.mu.Unlock()
	c.notifyUI()
}

func (c *controller) startScan(target string) {
	target = strings.TrimSpace(target)
	if target == "" {
		c.toasts.Warning(c.window(), "请先选择磁盘或目录")
		return
	}
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	c.state.stage = stageWorkspace
	c.state.activeTab = tabTreemap
	c.state.selectedRoot = target
	c.state.scanning = true
	c.state.result = nil
	c.state.resultRev++
	c.state.lastErr = ""
	c.state.confirmDelete = ""
	c.state.expandedDepth = make(map[string]int)
	c.state.expandedRev++
	c.state.currentPath = target
	c.state.selectedPath = target
	c.history = []string{target}
	c.historyIndex = 0
	c.state.canBack = false
	c.state.hoveredPath = ""
	c.hoveredRect = nil
	c.menuTarget = nil
	c.anim.Reset()
	c.state.progress = dr.ScanProgress{Scanning: true, Root: target}
	c.mu.Unlock()
	c.notifyUI()

	err := c.deps.Service.StartScanStreaming(
		target,
		func(p dr.ScanProgress) {
			c.mu.Lock()
			if !c.stopped {
				c.state.progress = p
			}
			c.mu.Unlock()
			c.notifyUI()
		},
		func(snap *dr.ScanResult) {
			if snap == nil || snap.Tree == nil {
				return
			}
			c.mu.Lock()
			if c.stopped || !c.state.scanning {
				c.mu.Unlock()
				return
			}
			c.state.result = snap
			c.state.resultRev++
			if c.state.currentPath == "" || dr.FindNodeByPath(snap.Tree, c.state.currentPath) == nil {
				c.state.currentPath = snap.Tree.Path
				c.state.selectedPath = snap.Tree.Path
				c.history = []string{snap.Tree.Path}
				c.historyIndex = 0
				c.state.canBack = false
			}
			c.mu.Unlock()
			c.notifyUI()
		},
		func(res *dr.ScanResult, scanErr error) {
			c.mu.Lock()
			if c.stopped {
				c.mu.Unlock()
				return
			}
			c.state.scanning = false
			w := c.win
			if scanErr != nil {
				if errors.Is(scanErr, dr.ErrScanCancelled) {
					c.state.lastErr = ""
					c.mu.Unlock()
					c.notifyUI()
					return
				}
				c.state.lastErr = scanErr.Error()
				c.mu.Unlock()
				c.toasts.Error(w, "扫描失败："+scanErr.Error())
				c.notifyUI()
				return
			}
			c.state.result = res
			c.state.resultRev++
			c.state.lastErr = ""
			c.state.hoveredPath = ""
			c.hoveredRect = nil
			c.menuTarget = nil
			if res != nil && res.Tree != nil {
				c.state.currentPath = resolveExistingDirPath(res.Tree, c.state.currentPath)
				if c.state.selectedPath == "" || dr.FindNodeByPath(res.Tree, c.state.selectedPath) == nil {
					c.state.selectedPath = c.state.currentPath
				}
				if len(c.history) == 0 {
					c.history = []string{res.Tree.Path}
					c.historyIndex = 0
					c.state.canBack = false
				}
			}
			c.mu.Unlock()
			c.notifyUI()
		},
	)
	if err != nil {
		c.mu.Lock()
		c.state.scanning = false
		c.state.lastErr = err.Error()
		c.mu.Unlock()
		c.toasts.Error(c.window(), err.Error())
		c.notifyUI()
	}
}

func (c *controller) stopScan() {
	if c.deps.Service != nil {
		c.deps.Service.CancelScan()
	}
	c.mu.Lock()
	c.state.scanning = false
	c.mu.Unlock()
	c.notifyUI()
}

func (c *controller) pickDirectory() {
	win := c.window()
	go func() {
		var chosen string
		var err error
		if c.deps.PickDirectory != nil {
			chosen, err = c.deps.PickDirectory()
		} else if mygo.App.IsReady() {
			paths, dErr := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:    win,
				Title:     "选择要分析的目录",
				Directory: true,
			})
			err = dErr
			if len(paths) > 0 {
				chosen = paths[0]
			}
		}
		if err != nil || strings.TrimSpace(chosen) == "" {
			return
		}
		c.startScan(chosen)
	}()
}

func (c *controller) copyPath(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	var err error
	if c.deps.CopyText != nil {
		err = c.deps.CopyText(path)
	} else {
		c.mu.Lock()
		ctx := c.uiCtx
		c.mu.Unlock()
		if ctx != nil {
			ctx.WriteClipboard(path)
		} else if mygo.App.IsReady() {
			mygo.Clipboard.WriteText(path)
		}
	}
	if err != nil {
		c.toasts.Error(c.window(), "复制路径失败")
		return
	}
	c.toasts.Success(c.window(), "已复制路径")
}

func (c *controller) openFolder(path string) {
	target := strings.TrimSpace(path)
	if target == "" {
		return
	}
	win := c.window()
	run := func() {
		var err error
		if c.deps.OpenFolder != nil {
			err = c.deps.OpenFolder(target)
		} else {
			err = dr.RevealInExplorer(target)
		}
		if err != nil {
			c.toasts.Error(win, "打开资源管理器失败："+err.Error())
		}
	}
	if win != nil {
		go run()
		return
	}
	run()
}

func (c *controller) requestDelete(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	if protected, reason := dr.IsProtectedPath(path); protected {
		c.toasts.Warning(c.window(), "受安全白名单保护，禁止删除："+reason)
		return
	}
	c.mu.Lock()
	c.state.confirmDelete = path
	c.mu.Unlock()
	c.notifyUI()
}

func (c *controller) cancelDelete() {
	c.mu.Lock()
	c.state.confirmDelete = ""
	c.mu.Unlock()
	c.notifyUI()
}

func (c *controller) executeDelete(path string) {
	norm := dr.NormalizePathLower(path)
	if norm == "" {
		return
	}

	c.mu.Lock()
	if c.state.deleting == nil {
		c.state.deleting = make(map[string]deletingItem)
	}
	if _, already := c.state.deleting[norm]; already {
		c.mu.Unlock()
		return
	}
	name := filepath.Base(path)
	var sizeBytes uint64
	if c.state.result != nil {
		for _, dc := range c.state.result.DevCaches {
			if dr.NormalizePathLower(dc.Path) == norm {
				name = dc.Name
				sizeBytes = dc.PhysicalBytes
				break
			}
		}
		if sizeBytes == 0 && c.state.result.Tree != nil {
			if n := dr.FindNodeByPath(c.state.result.Tree, path); n != nil {
				name = n.Name
				sizeBytes = n.PhysicalBytes
			}
		}
	}
	c.state.confirmDelete = ""
	c.state.deleting[norm] = deletingItem{
		path:      path,
		name:      name,
		bytes:     sizeBytes,
		startedAt: time.Now(),
	}
	c.state.deletingRev++
	win := c.win
	c.mu.Unlock()
	c.notifyUI()

	run := func() {
		reclaimed, err := c.deps.Service.DeleteToRecycleBin(path)

		c.mu.Lock()
		delete(c.state.deleting, norm)
		c.state.deletingRev++
		c.state.resultRev++
		stopped := c.stopped
		curWin := c.win
		if err == nil && c.state.result != nil && c.state.result.Tree != nil {
			c.state.currentPath = resolveExistingDirPath(c.state.result.Tree, c.state.currentPath)
			if c.state.selectedPath == "" || dr.FindNodeByPath(c.state.result.Tree, c.state.selectedPath) == nil {
				c.state.selectedPath = c.state.currentPath
			}
			if c.state.hoveredPath != "" && dr.FindNodeByPath(c.state.result.Tree, c.state.hoveredPath) == nil {
				c.state.hoveredPath = ""
				c.hoveredRect = nil
			}
		}
		c.mu.Unlock()

		if stopped {
			return
		}
		if err != nil {
			c.toasts.Error(curWin, err.Error())
		} else {
			c.toasts.Success(curWin, fmt.Sprintf("已移入回收站 · 释放 %s", formatBytesU64(reclaimed)))
		}
		c.notifyUI()
	}

	if win != nil {
		go run()
		return
	}
	run()
}

// ---------------------------------------------------------------------------
// Retained mygo 1.0 Root View
// ---------------------------------------------------------------------------

func (c *controller) render() {
	mygoui.ApplyPreset(mygoui.PresetDiskRadar)
	ctx := ui.Current()

	c.mu.Lock()
	st := c.state
	drivesInit := append([]dr.DriveInfo(nil), st.drives...)
	delCountInit := len(st.deleting)
	sigs := &viewSignals{
		stage:            ui.NewSignal(st.stage),
		drives:           ui.NewSignalFunc(drivesInit, nil),
		selectedRoot:     ui.NewSignal(st.selectedRoot),
		scanning:         ui.NewSignal(st.scanning),
		progress:         ui.NewSignal(st.progress),
		result:           ui.NewSignal(st.result),
		resultRev:        ui.NewSignal(st.resultRev),
		lastErr:          ui.NewSignal(st.lastErr),
		activeTab:        ui.NewSignal(st.activeTab),
		metric:           ui.NewSignal(st.metric),
		showCloud:        ui.NewSignal(st.showCloud),
		showFreeSpace:    ui.NewSignal(st.showFreeSpace),
		optionsOpen:      ui.NewSignal(false),
		catFilter:        ui.NewSignal(st.catFilter),
		maxDepth:         ui.NewSignal(st.maxDepth),
		expandedRev:      ui.NewSignal(st.expandedRev),
		filterQuery:      ui.NewSignal(st.filterQuery),
		canBack:          ui.NewSignal(st.canBack),
		currentPath:      ui.NewSignal(st.currentPath),
		selectedPath:     ui.NewSignal(st.selectedPath),
		hoveredPath:      ui.NewSignal(st.hoveredPath),
		hoveredNode:      ui.NewSignal[*dr.Node](nil),
		confirmDelete:    ui.NewSignal(st.confirmDelete),
		deletingRev:      ui.NewSignal(st.deletingRev),
		deletingCount:    ui.NewSignal(delCountInit),
		deletingTick:     ui.NewSignal[int64](0),
		splitWidth:       ui.NewSignal[float32](330),
		sidebarCollapsed: ui.NewSignal(false),
		outlineExpanded:  ui.NewSet[string](),
		outlineSort:      ui.NewSignal(ui.SortOrder{Column: "physical", Descending: true}),
		cacheSort:        ui.NewSignal(ui.SortOrder{Column: "size", Descending: true}),
		sparseSort:       ui.NewSignal(ui.SortOrder{Column: "saved", Descending: true}),
		cloudSort:        ui.NewSignal(ui.SortOrder{Column: "logical", Descending: true}),
		sparseSplitPct:   ui.NewSignal[float32](0.5),
	}
	c.uiCtx = ctx
	c.sigs = sigs
	c.mu.Unlock()

	ui.OnCleanup(func() {
		c.mu.Lock()
		if c.uiCtx == ctx {
			c.uiCtx = nil
		}
		if c.sigs == sigs {
			c.sigs = nil
		}
		c.mu.Unlock()
	})

	// Debounced filter signal (runs strictly on UI thread via ctx.After, immediate clear when empty)
	debouncedFilter := ui.NewSignal(strings.TrimSpace(st.filterQuery))
	var cancelFilterTimer func()
	ui.Watch(sigs.filterQuery.Get, func(q, _ string) {
		c.mu.Lock()
		c.state.filterQuery = q
		c.mu.Unlock()
		if cancelFilterTimer != nil {
			cancelFilterTimer()
			cancelFilterTimer = nil
		}
		trimmed := strings.TrimSpace(q)
		if trimmed == "" {
			debouncedFilter.Set("")
			return
		}
		cancelFilterTimer = ctx.After(100*time.Millisecond, func() {
			debouncedFilter.Set(trimmed)
		})
	})
	ui.OnCleanup(func() {
		if cancelFilterTimer != nil {
			cancelFilterTimer()
		}
	})

	// Keep selectedPath mirrored back to mutex state when OutlineTable changes selection
	ui.Watch(sigs.selectedPath.Get, func(p, _ string) {
		c.mu.Lock()
		c.state.selectedPath = p
		c.mu.Unlock()
	})

	// Low-rate 250ms elapsed ticker ONLY while an async Recycle Bin deletion is active (0% idle CPU)
	var cancelDelTicker func()
	var scheduleDelTick func()
	scheduleDelTick = func() {
		cancelDelTicker = ctx.After(250*time.Millisecond, func() {
			if sigs.deletingCount.Peek() <= 0 {
				return
			}
			sigs.deletingTick.Update(func(v int64) int64 { return v + 1 })
			scheduleDelTick()
		})
	}
	ui.Watch(sigs.deletingCount.Get, func(cnt, _ int) {
		if cancelDelTicker != nil {
			cancelDelTicker()
			cancelDelTicker = nil
		}
		if cnt > 0 {
			scheduleDelTick()
		}
	})
	ui.OnCleanup(func() {
		if cancelDelTicker != nil {
			cancelDelTicker()
		}
	})

	// Window-level keyboard shortcuts
	ui.Shortcut(0, ui.KeyEscape, func() {
		if sigs.optionsOpen.Peek() {
			sigs.optionsOpen.Set(false)
		}
		if sigs.confirmDelete.Peek() != "" {
			c.cancelDelete()
		}
	})
	ui.Shortcut(0, ui.KeyDelete, func() {
		if sigs.stage.Peek() == stageWorkspace && sigs.activeTab.Peek() == tabTreemap {
			res := sigs.result.Peek()
			sel := sigs.selectedPath.Peek()
			if res != nil && res.Tree != nil && sel != "" &&
				dr.NormalizePathLower(sel) != dr.NormalizePathLower(res.Tree.Path) {
				c.requestDelete(sel)
			}
		}
	})

	isPicker := ui.NewMemo(func() bool {
		return sigs.stage.Get() == stagePicker
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.LightDark(modernCanvasBg(false), modernCanvasBg(true))),
	).Children(func() {
		ui.Show(isPicker, func() {
			c.renderDrivePickerStage(sigs)
		}, func() {
			c.renderWorkspaceStage(sigs, debouncedFilter)
		})

		c.toasts.Bind()
	})
}

// ---------------------------------------------------------------------------
// Stage 1: Drive Picker with ui/chart Donut Rings & Capacity Bar Overview
// ---------------------------------------------------------------------------

func (c *controller) renderDrivePickerStage(sigs *viewSignals) {
	ui.ScrollView().Style(
		s.Grow(1),
		s.Width(s.Fill),
		s.MinHeight(0),
	).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Padding(28, 40),
			s.Align(s.Center),
		).Children(func() {
			ui.Column().Style(
				s.Width(800),
				s.MaxWidth(800),
				s.Gap(22),
				s.Align(s.Stretch),
			).Children(func() {
				// Hero header
				ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
					ui.Box().Style(
						s.Width(42),
						s.Height(42),
						s.Radius(11),
						s.Background(s.Palette.Accent.Alpha(0.12)),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.NoShrink(true),
					).Children(func() {
						ui.Icon(lucide.Radar()).Style(s.Width(22), s.Height(22), s.TextColor(s.Palette.Accent))
					})
					ui.Column().Style(s.Gap(2)).Children(func() {
						ui.Text("选择要分析的磁盘").Style(
							s.FontSize(21), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text), s.NoWrap(true),
						)
						ui.Text("点击任意磁盘立即扫描并实时渲染空间热图 · 自动免疫云盘占位并识别稀疏文件真实占用").Style(
							s.FontSize(12.5), s.TextColor(s.Palette.TextMuted),
						)
					})
				})

				// Drive capacity cards + custom folder card
				ui.Row().Style(s.Gap(14), s.Wrap(true), s.Align(s.Stretch)).Children(func() {
					ui.For(sigs.drives, func(d dr.DriveInfo) string { return d.Path }, func(d dr.DriveInfo) {
						c.renderDriveCard(d)
					})
					c.renderPickFolderCard()
				})

				// Drive capacity overview bar chart (ui/chart.Plot)
				hasDrives := ui.NewMemo(func() bool {
					for _, d := range sigs.drives.Get() {
						if d.TotalBytes > 0 {
							return true
						}
					}
					return false
				})
				ui.Show(hasDrives, func() {
					c.renderDriveCapacityChart(sigs)
				})
			})
		})
	})
}

func (c *controller) renderDriveCard(d dr.DriveInfo) {
	pct := 0.0
	if d.TotalBytes > 0 {
		pct = float64(d.UsedBytes) / float64(d.TotalBytes)
		if pct > 1 {
			pct = 1
		}
	}
	barColor := s.LightDark(s.Hex("#3B82F6"), s.Hex("#60A5FA"))
	if pct >= 0.90 {
		barColor = s.Palette.Danger
	} else if pct >= 0.75 {
		barColor = s.Palette.Warning
	}

	slices := chart.Pie([]float64{float64(d.UsedBytes), float64(d.FreeBytes)}, 0.03)

	ui.ButtonBase().OnClick(func() {
		c.startScan(d.Path)
	}).Style(
		s.Direction(s.Vertical),
		s.Width(252),
		s.Padding(16, 18),
		s.Gap(12),
		s.Radius(12),
		s.Align(s.Stretch),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Cursor(s.CursorPointer),
		s.Hover(s.BorderColor(s.Palette.Accent), s.Background(s.Palette.SurfaceHover)),
	).Children(func() {
		ui.Row().Style(s.Gap(12), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			// Crisp ui/chart Pie/Sector drive usage donut ring
			ui.Box().Style(s.Width(46), s.Height(46), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
				tk := mygoui.TokensFrom(p.Theme())
				cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
				outer := min(r.W, r.H)*0.5 - 1
				inner := outer * 0.64
				usedCol := p.Theme().Resolve(barColor)
				freeCol := tk.Fill
				if d.TotalBytes > 0 && len(slices) >= 2 {
					if path := chart.Sector(cx, cy, inner, outer, slices[0]); path != nil {
						p.FillPath(path, usedCol)
					}
					if path := chart.Sector(cx, cy, inner, outer, slices[1]); path != nil {
						p.FillPath(path, freeCol)
					}
				} else {
					p.Border(ui.Rect{X: cx - outer, Y: cy - outer, W: outer * 2, H: outer * 2}, freeCol, outer-inner, outer)
				}
				lbl := fmt.Sprintf("%d%%", int(math.Round(pct*100)))
				if d.TotalBytes == 0 {
					lbl = "—"
				}
				layout := p.ShapeText(lbl, s.Of(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(10), s.FontWeight(s.Bold)), inner*2)
				if layout != nil {
					p.Text(layout, cx-layout.Width*0.5, cy-layout.Height*0.5, tk.Text)
				}
			})

			ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(d.Path).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text), s.NoWrap(true))
				meta := d.FSType
				if strings.TrimSpace(d.Label) != "" {
					meta = d.Label + " · " + d.FSType
				}
				if meta == "" {
					meta = "本地磁盘"
				}
				ui.Text(meta).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoWrap(true), s.Ellipsis("…"))
			})
		})

		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			if d.TotalBytes > 0 {
				ui.Text(fmt.Sprintf("已用 %s / %s", formatBytesShort(d.UsedBytes), formatBytesShort(d.TotalBytes))).Style(
					s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11.5),
					s.TextColor(s.Palette.TextMuted), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"),
				)
				ui.Text("余 "+formatBytesShort(d.FreeBytes)).Style(
					s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11),
					s.TextColor(s.Palette.TextMuted), s.NoShrink(true), s.NoWrap(true),
				)
			} else {
				ui.Text("点击开始分析").Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
			}
		})
	})
}

func (c *controller) renderPickFolderCard() {
	ui.ButtonBase().OnClick(c.pickDirectory).Style(
		s.Direction(s.Vertical),
		s.Width(252),
		s.Padding(16, 18),
		s.Gap(8),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Radius(12),
		s.Background(s.Palette.Surface.Alpha(0.75)),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Cursor(s.CursorPointer),
		s.Hover(s.BorderColor(s.Palette.Accent), s.Background(s.Palette.Surface)),
	).Children(func() {
		ui.Box().Style(
			s.Width(36), s.Height(36), s.Radius(10),
			s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.04), s.RGBA(255, 255, 255, 0.06))),
			s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Icon(lucide.FolderOpen()).Style(s.Width(18), s.Height(18), s.TextColor(s.Palette.TextMuted))
		})
		ui.Text("选择其他目录…").Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
		ui.Text("分析任意指定文件夹").Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
	})
}

func (c *controller) renderDriveCapacityChart(sigs *viewSignals) {
	ui.Column().Style(
		s.Padding(14, 16),
		s.Gap(10),
		s.Radius(12),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Text("磁盘容量总览").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Grow(1), s.NoWrap(true))
			ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(8), s.Height(8), s.Radius(2), s.Background(s.Palette.Accent))
				ui.Text("已用空间").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			})
			ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(8), s.Height(8), s.Radius(2), s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(255, 255, 255, 0.16))))
				ui.Text("总容量").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			})
		})

		ui.Dynamic(func() {
			drives := sigs.drives.Get()
			valid := make([]dr.DriveInfo, 0, len(drives))
			labels := make([]string, 0, len(drives))
			var maxTotal float64
			for _, d := range drives {
				if d.TotalBytes > 0 {
					valid = append(valid, d)
					labels = append(labels, d.Path)
					if float64(d.TotalBytes) > maxTotal {
						maxTotal = float64(d.TotalBytes)
					}
				}
			}
			if len(valid) == 0 || maxTotal <= 0 {
				return
			}
			xBand := chart.NewBand(labels...).Padding(0.32, 0.18)
			yLin := chart.NewLinear(0, maxTotal).Nice(3)
			yLin.Format = func(v float64) string {
				if v <= 0 {
					return "0"
				}
				return formatBytesShort(uint64(v))
			}

			chart.Plot(chart.Axes{
				Left:   yLin.Ticks(3),
				Bottom: xBand.Ticks(),
				Gap:    6,
				Label: func(_ chart.Side, t chart.Tick) {
					ui.Text(t.Label).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
				},
			}, func(area ui.Element) {
				area.Draw(func(p *ui.Painter, r ui.Rect) {
					tk := mygoui.TokensFrom(p.Theme())
					for _, tick := range yLin.Ticks(3) {
						gy := chart.Y(r, tick.At)
						p.Line(r.X, gy, r.X+r.W, gy, 1, tk.BorderSecondary.Alpha(0.5))
					}
				})
				for i, d := range valid {
					band := xBand.Band(i)
					chart.Rect(band, yLin.Span(0, float64(d.TotalBytes))).Style(
						s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(255, 255, 255, 0.11))),
						s.Radius(5),
					)
					col := s.Palette.Accent
					if float64(d.UsedBytes)/float64(d.TotalBytes) >= 0.90 {
						col = s.Palette.Danger
					} else if float64(d.UsedBytes)/float64(d.TotalBytes) >= 0.75 {
						col = s.Palette.Warning
					}
					chart.Rect(band, yLin.Span(0, float64(d.UsedBytes))).
						Tooltip(fmt.Sprintf("%s: 已用 %s / %s", d.Path, formatBytesShort(d.UsedBytes), formatBytesShort(d.TotalBytes))).
						Style(s.Background(col), s.Radius(5))
				}
			}).Style(s.Height(110), s.Width(s.Fill))
		})
	})
}

// ---------------------------------------------------------------------------
// Stage 2: Workspace Stage (Toolbar + Shimmer + Split Treemap / Tables + Status)
// ---------------------------------------------------------------------------

func (c *controller) renderWorkspaceStage(sigs *viewSignals, debouncedFilter *ui.Signal[string]) {
	curNodeMemo := ui.NewMemoFunc(func() *dr.Node {
		_ = sigs.resultRev.Get()
		res := sigs.result.Get()
		curPath := sigs.currentPath.Get()
		if res == nil || res.Tree == nil {
			return nil
		}
		cur := dr.FindNodeByPath(res.Tree, curPath)
		if cur == nil || !cur.IsDir {
			return res.Tree
		}
		return cur
	}, nil)

	crumbsMemo := ui.NewMemoFunc(func() []*dr.Node {
		_ = sigs.resultRev.Get()
		res := sigs.result.Get()
		cur := curNodeMemo.Get()
		if res == nil || res.Tree == nil || cur == nil {
			return nil
		}
		return dr.BuildBreadcrumbs(res.Tree, cur.Path)
	}, nil)

	atRootMemo := ui.NewMemo(func() bool {
		return len(crumbsMemo.Get()) <= 1
	})

	selNodeMemo := ui.NewMemoFunc(func() *dr.Node {
		_ = sigs.resultRev.Get()
		res := sigs.result.Get()
		cur := curNodeMemo.Get()
		selPath := sigs.selectedPath.Get()
		if res != nil && res.Tree != nil && selPath != "" {
			if n := dr.FindNodeByPath(res.Tree, selPath); n != nil {
				return n
			}
		}
		return cur
	}, nil)

	hasErr := ui.NewMemo(func() bool { return sigs.lastErr.Get() != "" })
	hasTree := ui.NewMemo(func() bool {
		_ = sigs.resultRev.Get()
		res := sigs.result.Get()
		return res != nil && res.Tree != nil
	})
	showConfirmOverlay := ui.NewMemo(func() bool {
		return sigs.activeTab.Get() == tabTreemap && sigs.confirmDelete.Get() != "" && hasTree.Get()
	})
	showDeletingOverlay := ui.NewMemo(func() bool {
		return sigs.activeTab.Get() == tabTreemap && sigs.confirmDelete.Get() == "" && sigs.deletingCount.Get() > 0
	})

	// Single slim 42px top toolbar
	c.renderSlimToolbar(sigs, crumbsMemo, atRootMemo)

	// 30fps GPU ShimmerBar when scanning, 0% CPU 1px hairline when idle
	mygoui.ShimmerBar(sigs.scanning, s.Palette.Accent)

	// Error banner if scan failed
	ui.Show(hasErr, func() {
		ui.Row().Style(
			s.Padding(5, 12),
			s.Gap(8),
			s.Align(s.Center),
			s.Background(s.LightDark(s.Hex("#FEF2F2"), s.Hex("#2E1616"))),
			s.AlignSelf(s.Stretch),
			s.NoShrink(true),
		).Children(func() {
			ui.Icon(lucide.ShieldAlert()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.Danger), s.NoShrink(true))
			ui.Text(sigs.lastErr).Style(
				s.FontSize(12), s.TextColor(s.Palette.Danger), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"),
			)
		})
	})

	// Full-bleed Workspace Body with floating overlays anchored cleanly
	ui.Box().Style(
		s.Grow(1),
		s.MinHeight(0),
		s.Width(s.Fill),
		s.AlignSelf(s.Stretch),
	).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
			ui.DynamicOn(sigs.activeTab.Get, func(tab viewTab) {
				switch tab {
				case tabTreemap:
					ui.Show(hasTree, func() {
						c.renderTreemapSplitWorkspace(sigs, curNodeMemo, atRootMemo, debouncedFilter)
					}, func() {
						c.renderScanningPlaceholder(sigs)
					})
				case tabDevCaches:
					c.renderDevCacheRadar(sigs)
				case tabSparseCloud:
					c.renderSparseCloudPanel(sigs)
				}
			})
		})

		ui.Show(showConfirmOverlay, func() {
			c.renderDeleteConfirmBar(sigs)
		})
		ui.Show(showDeletingOverlay, func() {
			c.renderDeletingProgressBar(sigs)
		})
	})

	// Slim 26px bottom status bar
	mygoui.DividerH()
	c.renderSlimStatusBar(sigs, selNodeMemo)
}

func (c *controller) renderSlimToolbar(
	sigs *viewSignals,
	crumbsMemo *ui.Memo[[]*dr.Node],
	atRootMemo *ui.Memo[bool],
) {
	isTreemapTab := ui.NewMemo(func() bool { return sigs.activeTab.Get() == tabTreemap })

	cacheTabLabel := ui.NewMemo(func() string {
		_ = sigs.resultRev.Get()
		res := sigs.result.Get()
		var reclaimable uint64
		if res != nil {
			for _, dc := range res.DevCaches {
				if !dc.Protected && !dc.Deleted {
					reclaimable += dc.PhysicalBytes
				}
			}
		}
		if reclaimable > 0 {
			return "缓存 " + formatBytesShort(reclaimable)
		}
		return "缓存"
	})

	ui.Row().Style(
		s.Height(42),
		s.Padding(0, 12),
		s.Gap(6),
		s.Align(s.Center),
		s.Background(s.Palette.Surface),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
	).Children(func() {
		slimBtn(lucide.HardDrive(), "更换磁盘", false, false, c.returnToPicker)
		ui.Box().Style(s.Width(1), s.Height(16), s.Background(s.Palette.Border), s.NoShrink(true))

		ui.Show(isTreemapTab, func() {
			slimTextBtn("←", func() bool { return !sigs.canBack.Get() }, c.goBack)
			slimTextBtn("↑", atRootMemo.Get, c.goUp)
		})

		// Clickable Breadcrumb Trail
		ui.Row().Style(s.Gap(2), s.Align(s.Center), s.Grow(1), s.MinWidth(90), s.Overflow(s.Clip)).Children(func() {
			ui.Dynamic(func() {
				crumbs := crumbsMemo.Get()
				if len(crumbs) == 0 {
					ui.Text(sigs.selectedRoot).Style(
						s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text),
						s.NoWrap(true), s.Ellipsis("…"),
					)
					return
				}
				for i, bc := range crumbs {
					if i > 0 {
						ui.Icon(lucide.ChevronRight()).Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					}
					nodePath := bc.Path
					isLast := i == len(crumbs)-1
					slimCrumbBtn(bc.Name, isLast, func() {
						c.setActiveTab(tabTreemap)
						c.navigateTo(nodePath)
					})
				}
			})
		})

		ui.Show(isTreemapTab, func() {
			ui.SearchField(sigs.filterQuery).
				Placeholder("过滤 *.vhdx / >100M").
				Label("过滤文件").
				Style(s.Width(176), s.Height(26), s.NoShrink(true))

			// Detail level stepper: − L3 +
			ui.Row().Style(
				s.Height(26),
				s.Padding(0, 2),
				s.Gap(2),
				s.Align(s.Center),
				s.Radius(7),
				s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.035), s.RGBA(255, 255, 255, 0.05))),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.NoShrink(true),
			).Children(func() {
				slimTextBtn("−", func() bool { return sigs.maxDepth.Get() <= minDetailLevel }, func() { c.adjustDetailLevel(-1) })
				ui.Text(func() string {
					return fmt.Sprintf("L%d", sigs.maxDepth.Get())
				}).Style(
					s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11), s.FontWeight(s.Semibold),
					s.TextColor(s.Palette.TextMuted), s.Padding(0, 3), s.NoShrink(true), s.NoWrap(true),
				)
				slimTextBtn("+", func() bool { return sigs.maxDepth.Get() >= maxDetailLevel }, func() { c.adjustDetailLevel(1) })
			})

			// Sidebar outline toggle
			ui.ButtonBase().OnClick(func() {
				sigs.sidebarCollapsed.Set(!sigs.sidebarCollapsed.Peek())
			}).Tooltip("切换目录明细与分类构成面板").Style(
				s.Height(26),
				s.Padding(0, 8),
				s.Gap(4),
				s.Radius(7),
				s.Align(s.Center),
				s.FontSize(11.5),
				s.FontWeight(s.Medium),
				s.NoShrink(true),
				s.Cursor(s.CursorPointer),
				s.Dynamic(func() s.Attr {
					if !sigs.sidebarCollapsed.Get() {
						return s.Of(s.Background(s.Palette.Accent.Alpha(0.12)), s.TextColor(s.Palette.Accent))
					}
					return s.Of(s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted), s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))
				}),
			).Children(func() {
				ui.Icon(lucide.FolderTree()).Style(s.Width(13), s.Height(13), s.NoShrink(true))
				ui.Text("目录树").Style(s.NoWrap(true))
			})
		})

		// Sleek 2-segment toggle: 空间图 | 缓存
		ui.Row().Style(
			s.Height(26),
			s.Padding(2),
			s.Gap(2),
			s.Align(s.Center),
			s.Radius(7),
			s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.04), s.RGBA(255, 255, 255, 0.06))),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
			s.NoShrink(true),
		).Children(func() {
			segTabBtn("空间图", func() bool { return sigs.activeTab.Get() == tabTreemap }, func() { c.setActiveTab(tabTreemap) })
			segTabBtnDynamic(cacheTabLabel, func() bool { return sigs.activeTab.Get() == tabDevCaches }, func() { c.setActiveTab(tabDevCaches) })
		})

		// Scan / Stop action
		ui.Show(sigs.scanning, func() {
			ui.ButtonBase().OnClick(c.stopScan).Style(
				s.Height(26),
				s.Padding(0, 8),
				s.Gap(5),
				s.Radius(7),
				s.Align(s.Center),
				s.TextColor(s.Palette.Danger),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.Hover(s.Background(s.LightDark(s.Hex("#FEF2F2"), s.Hex("#2E1616")))),
			).Children(func() {
				mygoui.RadarSpinner(13, s.Palette.Danger)
				ui.Text("停止").Style(s.FontSize(12), s.FontWeight(s.Medium), s.NoWrap(true))
			})
		}, func() {
			slimBtn(lucide.RefreshCw(), "刷新", false, false, func() {
				c.startScan(sigs.selectedRoot.Peek())
			})
		})

		// Options gear button + native mygo 1.0 Popover
		optBtn := ui.ButtonBase().Label("视图选项").OnClick(func() {
			sigs.optionsOpen.Set(!sigs.optionsOpen.Peek())
		}).Style(
			s.Width(26),
			s.Height(26),
			s.Radius(7),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.NoShrink(true),
			s.Cursor(s.CursorPointer),
			s.Dynamic(func() s.Attr {
				if sigs.optionsOpen.Get() {
					return s.Of(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Accent))
				}
				return s.Of(s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted), s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))
			}),
		).Children(func() {
			ui.Icon(lucide.Settings()).Style(s.Width(14), s.Height(14))
		})

		ui.Popover(optBtn, sigs.optionsOpen, func(panel ui.Element) {
			panel.Style(
				s.Width(236),
				s.Padding(6),
				s.Gap(2),
				s.Radius(10),
				s.Background(s.Palette.Surface),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				mygoui.PopupMotion(true),
			)
			popoverToggleRow("显示磁盘剩余空间", sigs.showFreeSpace.Get, func() {
				c.setShowFreeSpace(!sigs.showFreeSpace.Peek())
			})
			popoverToggleRow("显示云端 0B 占位", sigs.showCloud.Get, func() {
				c.mu.Lock()
				c.state.showCloud = !c.state.showCloud
				c.mu.Unlock()
				c.notifyUI()
			})
			popoverToggleRow("按逻辑体积绘制", func() bool { return sigs.metric.Get() == dr.MetricLogical }, func() {
				c.mu.Lock()
				if c.state.metric == dr.MetricPhysical {
					c.state.metric = dr.MetricLogical
				} else {
					c.state.metric = dr.MetricPhysical
				}
				c.mu.Unlock()
				c.notifyUI()
			})
			mygoui.DividerH()
			ui.ButtonBase().OnClick(func() {
				sigs.optionsOpen.Set(false)
				c.setActiveTab(tabSparseCloud)
			}).Style(
				s.Height(28),
				s.Padding(0, 8),
				s.Gap(8),
				s.Radius(6),
				s.Align(s.Center),
				s.Justify(s.Start),
				s.AlignSelf(s.Stretch),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			).Children(func() {
				ui.Icon(lucide.Layers()).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Text(func() string {
					_ = sigs.resultRev.Get()
					res := sigs.result.Get()
					if res != nil && (res.SparseFiles > 0 || res.CloudOnlyFiles > 0) {
						return fmt.Sprintf("稀疏 (%d) 与云盘 (%d)…", res.SparseFiles, res.CloudOnlyFiles)
					}
					return "稀疏与云盘详情…"
				}).Style(s.FontSize(12), s.TextColor(s.Palette.Text), s.NoWrap(true), s.Ellipsis("…"))
			})
			ui.Dynamic(func() {
				res := sigs.result.Get()
				if res == nil {
					return
				}
				mygoui.DividerH()
				ui.Text(fmt.Sprintf("扫描模式：%s", res.Mode.DisplayName())).Style(
					s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Padding(4, 8), s.NoWrap(true),
				)
			})
		}, ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4})
	})
}

func (c *controller) renderScanningPlaceholder(sigs *viewSignals) {
	ui.Column().Style(
		s.Grow(1),
		s.MinHeight(0),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(14),
		s.AlignSelf(s.Stretch),
	).Children(func() {
		ui.Show(sigs.scanning, func() {
			ui.Box().Style(
				s.Width(60),
				s.Height(60),
				s.Radius(16),
				s.Background(s.Palette.Accent.Alpha(0.10)),
				s.Align(s.Center),
				s.Justify(s.Center),
			).Children(func() {
				mygoui.RadarSpinner(32, s.Palette.Accent)
			})
			ui.Text(func() string {
				return fmt.Sprintf("正在分析 %s …", sigs.selectedRoot.Get())
			}).Style(s.FontSize(14.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
			ui.Text(func() string {
				p := sigs.progress.Get()
				if p.Files > 0 || p.Dirs > 0 {
					return fmt.Sprintf("已扫描 %d 文件 · %d 目录 · %s", p.Files, p.Dirs, formatBytesU64(p.Bytes))
				}
				return "正在枚举文件系统元数据…"
			}).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
		}, func() {
			mygoui.EmptyState(lucide.Radar(), "暂无扫描数据", "点击上方「刷新」开始分析磁盘空间", nil)
		})
	})
}

func (c *controller) renderDeleteConfirmBar(sigs *viewSignals) {
	ui.Row().Style(
		s.Position(s.Absolute),
		s.Bottom(14),
		s.Left(0),
		s.Right(0),
		s.Justify(s.Center),
	).Children(func() {
		ui.Row().Style(
			s.Padding(9, 16),
			s.Gap(10),
			s.Align(s.Center),
			s.Radius(12),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Danger.Alpha(0.45)),
			s.Shadow(s.BoxShadow{Y: 4, Blur: 14, Color: s.RGBA(0, 0, 0, 0.16)}),
		).Children(func() {
			ui.Icon(lucide.Trash2()).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.Danger), s.NoShrink(true))
			ui.Text(func() string {
				confirmPath := sigs.confirmDelete.Get()
				res := sigs.result.Get()
				name := filepath.Base(confirmPath)
				sizeStr := ""
				if res != nil && res.Tree != nil {
					if node := dr.FindNodeByPath(res.Tree, confirmPath); node != nil {
						name = node.Name
						sizeStr = " (" + formatBytesU64(node.PhysicalBytes) + ")"
					}
				}
				return fmt.Sprintf("将 %s%s 移入回收站？", name, sizeStr)
			}).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))

			mygoui.Button("确认移入回收站", mygoui.ButtonProps{
				Variant: mygoui.BtnPrimary,
				Size:    mygoui.SizeSmall,
				OnClick: func() {
					c.executeDelete(sigs.confirmDelete.Peek())
				},
			})
			mygoui.Button("取消", mygoui.ButtonProps{
				Variant: mygoui.BtnDefault,
				Size:    mygoui.SizeSmall,
				OnClick: c.cancelDelete,
			})
		})
	})
}

func (c *controller) renderDeletingProgressBar(sigs *viewSignals) {
	activeAlways := ui.NewSignal(true)
	ui.Row().Style(
		s.Position(s.Absolute),
		s.Bottom(14),
		s.Left(0),
		s.Right(0),
		s.Justify(s.Center),
	).Children(func() {
		ui.Row().Style(
			s.Padding(8, 16),
			s.Gap(8),
			s.Align(s.Center),
			s.Radius(12),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Warning.Alpha(0.55)),
			s.Shadow(s.BoxShadow{Y: 4, Blur: 14, Color: s.RGBA(0, 0, 0, 0.16)}),
		).Children(func() {
			mygoui.PulseDot(s.Palette.Warning, activeAlways)
			ui.Text(func() string {
				_ = sigs.deletingRev.Get()
				_ = sigs.deletingTick.Get()
				c.mu.Lock()
				first, ok := firstDeletingItem(c.state.deleting)
				cnt := len(c.state.deleting)
				c.mu.Unlock()
				if !ok {
					return "正在移入回收站…"
				}
				elapsed := max(0.0, time.Since(first.startedAt).Seconds())
				if cnt > 1 {
					return fmt.Sprintf("正在移入回收站 (%d 项，含 %s)… %.1fs", cnt, first.name, elapsed)
				}
				return fmt.Sprintf("正在将 %s (%s) 移入回收站… %.1fs", first.name, formatBytesU64(first.bytes), elapsed)
			}).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
		})
	})
}

func firstDeletingItem(deleting map[string]deletingItem) (deletingItem, bool) {
	var best deletingItem
	found := false
	for _, it := range deleting {
		if !found || it.startedAt.Before(best.startedAt) {
			best = it
			found = true
		}
	}
	return best, found
}

// ---------------------------------------------------------------------------
// Developer Cache Radar Tab (Virtualized ui.Table + Protected List)
// ---------------------------------------------------------------------------

func (c *controller) renderDevCacheRadar(sigs *viewSignals) {
	hasRes := ui.NewMemo(func() bool { return sigs.result.Get() != nil })

	reclaimSummaryMemo := ui.NewMemo(func() string {
		_ = sigs.resultRev.Get()
		res := sigs.result.Get()
		if res == nil {
			return "可一键释放开发者缓存：0 B"
		}
		var total uint64
		for _, dc := range res.DevCaches {
			if !dc.Protected && !dc.Deleted {
				total += dc.PhysicalBytes
			}
		}
		return fmt.Sprintf("可一键释放开发者缓存：%s", formatBytesU64(total))
	})

	reclaimSubMemo := ui.NewMemo(func() string {
		_ = sigs.resultRev.Get()
		res := sigs.result.Get()
		sub := "全部移入回收站，安全白名单（Roaming\\uv、WinGet、config 等）已硬锁保护"
		if res != nil && res.ReclaimedBytes > 0 {
			return fmt.Sprintf("已释放 %s · ", formatBytesU64(res.ReclaimedBytes)) + sub
		}
		return sub
	})

	filteredCachesMemo := ui.NewMemoFunc(func() []dr.DevCacheEntry {
		_ = sigs.resultRev.Get()
		res := sigs.result.Get()
		if res == nil {
			return nil
		}
		activeFilter := sigs.catFilter.Get()
		ord := sigs.cacheSort.Get()
		out := make([]dr.DevCacheEntry, 0, len(res.DevCaches))
		for _, dc := range res.DevCaches {
			if matchesCacheFilter(dc.Category, activeFilter) {
				out = append(out, dc)
			}
		}
		sort.SliceStable(out, func(i, j int) bool {
			a, b := out[i], out[j]
			var cmp int
			switch ord.Column {
			case "name":
				cmp = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
			case "category":
				cmp = strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
			case "files":
				cmp = cmpUint64(a.FileCount, b.FileCount)
			default: // size
				cmp = cmpUint64(a.PhysicalBytes, b.PhysicalBytes)
			}
			if cmp == 0 {
				return a.Path < b.Path
			}
			if ord.Descending {
				return cmp > 0
			}
			return cmp < 0
		})
		return out
	}, nil)

	protectedHighlightsMemo := ui.NewMemoFunc(func() []*dr.Node {
		_ = sigs.resultRev.Get()
		res := sigs.result.Get()
		if res == nil || res.Tree == nil {
			return nil
		}
		return collectProtectedHighlights(res.Tree)
	}, nil)

	hasCaches := ui.NewMemo(func() bool { return len(filteredCachesMemo.Get()) > 0 })
	hasProtected := ui.NewMemo(func() bool { return len(protectedHighlightsMemo.Get()) > 0 })

	cols := []ui.TableColumn{
		{ID: "name", Title: "缓存目录 / 路径", MinWidth: 220, Sortable: true},
		{ID: "category", Title: "分类", Width: 164, Sortable: true},
		{ID: "size", Title: "物理占用", Width: 100, Align: s.End, Sortable: true},
		{ID: "files", Title: "文件数", Width: 76, Align: s.End, Sortable: true},
		{ID: "actions", Title: "操作", Width: 236, Align: s.End, Fixed: true},
	}

	ui.Show(hasRes, func() {
		ui.Column().Style(
			s.Padding(12, 16),
			s.Gap(10),
			s.Grow(1),
			s.MinHeight(0),
			s.AlignSelf(s.Stretch),
		).Children(func() {
			// Summary + filter chip header
			ui.Row().Style(
				s.Padding(12, 16),
				s.Gap(12),
				s.Align(s.Center),
				s.Wrap(true),
				s.Radius(10),
				s.Background(s.Palette.Surface),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.AlignSelf(s.Stretch),
				s.NoShrink(true),
			).Children(func() {
				ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(220)).Children(func() {
					ui.Text(reclaimSummaryMemo).Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text), s.NoWrap(true))
					ui.Text(reclaimSubMemo).Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true), s.Ellipsis("…"))
				})
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {
					c.renderCacheFilterChip(sigs, filterAll, "全部")
					c.renderCacheFilterChip(sigs, filterCargo, "Cargo")
					c.renderCacheFilterChip(sigs, filterNode, "node_modules")
					c.renderCacheFilterChip(sigs, filterUV, "uv 缓存")
					c.renderCacheFilterChip(sigs, filterBackup, "旧版备份")
					c.renderCacheFilterChip(sigs, filterOtherDev, "其他")
				})
			})

			// Virtualized ui.Table of Dev Caches
			ui.Column().Style(
				s.Grow(1),
				s.MinHeight(120),
				s.Radius(10),
				s.Background(s.Palette.Surface),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.AlignSelf(s.Stretch),
				s.Overflow(s.Clip),
			).Children(func() {
				ui.Show(hasCaches, func() {
					ui.Table(filteredCachesMemo, func(dc dr.DevCacheEntry) string { return dc.Path }, cols, func(dc dr.DevCacheEntry, col int) {
						c.renderDevCacheCell(sigs, dc, col)
					}).
						RowHeight(48).
						Sort(sigs.cacheSort).
						KeepOffset(true).
						Label("开发者缓存列表").
						CellMenu(func(m *ui.Menu, dc dr.DevCacheEntry, _ int) {
							m.Item("在资源管理器中打开").OnClick(func() { c.openFolder(dc.Path) })
							m.Item("复制完整路径").OnClick(func() { c.copyPath(dc.Path) })
							m.Separator()
							if dc.Protected {
								m.Item("🔒 受安全白名单保护").Disabled(true)
							} else if !dc.Deleted {
								m.Item("移入回收站").Danger().OnClick(func() { c.requestDelete(dc.Path) })
							}
						}).
						Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
				}, func() {
					mygoui.EmptyState(lucide.Sparkles(), "当前分类下未发现可清理的开发者缓存", "", nil)
				})
			})

			// Protected whitelist highlights (virtualized ui.List)
			ui.Show(hasProtected, func() {
				ui.Column().Style(
					s.Height(148),
					s.Radius(10),
					s.Background(s.Palette.Surface),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Danger.Alpha(0.32)),
					s.AlignSelf(s.Stretch),
					s.Overflow(s.Clip),
					s.NoShrink(true),
				).Children(func() {
					ui.Row().Style(
						s.Padding(7, 12),
						s.Gap(6),
						s.Align(s.Center),
						s.Background(s.LightDark(s.Hex("#FEF2F2"), s.Hex("#2E1616"))),
						s.NoShrink(true),
					).Children(func() {
						ui.Icon(lucide.Shield()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.Danger), s.NoShrink(true))
						ui.Text("安全白名单锁定目录（已自动排除，禁止删除）").Style(
							s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true),
						)
					})
					mygoui.DividerH()
					ui.List(protectedHighlightsMemo, func(pn *dr.Node) string { return pn.Path }, func(pn *dr.Node, _ ui.ListRow) {
						ui.Row().Style(s.Padding(6, 12), s.Gap(10), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
							ui.Icon(lucide.ShieldAlert()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.Danger), s.NoShrink(true))
							ui.Column().Style(s.Gap(1), s.Grow(1), s.MinWidth(0)).Children(func() {
								ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
									ui.Text(mygoui.SingleLineText(pn.Name)).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
									mygoui.Tag("受安全白名单保护", mygoui.TagError, lucide.Lock())
								})
								ui.Text(fmt.Sprintf("%s · %s", pn.Path, pn.ProtectedReason)).Style(
									s.Font(mygoui.MonoFont), s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true), s.Ellipsis("…"),
								)
							})
							ui.Text(formatBytesU64(pn.PhysicalBytes)).Style(
								s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.NoShrink(true),
							)
							mygoui.Tag("已锁定", mygoui.TagError, lucide.Lock())
						})
					}).RowHeight(44).Label("安全白名单锁定目录").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
				})
			})
		})
	}, func() {
		mygoui.EmptyState(lucide.Sparkles(), "扫描完成后将自动汇总可清理的开发者缓存", "", nil)
	})
}

func (c *controller) renderDevCacheCell(sigs *viewSignals, dc dr.DevCacheEntry, col int) {
	switch col {
	case 0:
		ui.Column().Style(s.Gap(2), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
				ui.Text(mygoui.SingleLineText(dc.Name)).Style(
					s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true),
				)
				if dc.Protected {
					mygoui.Tag("受安全白名单保护", mygoui.TagError, lucide.Lock())
				}
				if dc.Deleted {
					mygoui.Tag("已移入回收站", mygoui.TagSuccess)
				}
			})
			ui.Text(mygoui.SingleLineText(dc.Path)).Style(
				s.Font(mygoui.MonoFont), s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true), s.Ellipsis("…"),
			)
		})
	case 1:
		mygoui.Tag(dc.Label, mygoui.TagWarning)
	case 2:
		ui.Text(formatBytesU64(dc.PhysicalBytes)).Style(
			s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(12.5),
			s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true),
		)
	case 3:
		ui.Text(strconv.FormatUint(dc.FileCount, 10)).Style(
			s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11.5),
			s.TextColor(s.Palette.TextMuted), s.NoWrap(true),
		)
	case 4:
		normPath := dr.NormalizePathLower(dc.Path)
		ui.Dynamic(func() {
			_ = sigs.deletingRev.Get()
			c.mu.Lock()
			delItem, isDeleting := c.state.deleting[normPath]
			c.mu.Unlock()

			if isDeleting {
				activeAlways := ui.NewSignal(true)
				ui.Row().Style(
					s.Padding(3, 8),
					s.Gap(5),
					s.Align(s.Center),
					s.Radius(6),
					s.Background(s.LightDark(s.Hex("#FFFBEB"), s.Hex("#2D230E"))),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Warning.Alpha(0.5)),
					s.NoShrink(true),
				).Children(func() {
					mygoui.PulseDot(s.Palette.Warning, activeAlways)
					ui.Text(func() string {
						_ = sigs.deletingTick.Get()
						elapsed := max(0.0, time.Since(delItem.startedAt).Seconds())
						return fmt.Sprintf("正在移入回收站… %.1fs", elapsed)
					}).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Warning), s.NoWrap(true))
				})
				return
			}

			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				mygoui.Button("打开", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					OnClick: func() { c.openFolder(dc.Path) },
				})
				if dc.Protected {
					mygoui.Tag("禁止删除", mygoui.TagError, lucide.ShieldAlert())
				} else if dc.Deleted {
					mygoui.Tag("已移入回收站", mygoui.TagSuccess)
				} else {
					ui.Show(func() bool { return sigs.confirmDelete.Get() == dc.Path }, func() {
						mygoui.Button("确认移入回收站", mygoui.ButtonProps{
							Variant: mygoui.BtnPrimary,
							Size:    mygoui.SizeSmall,
							OnClick: func() { c.executeDelete(dc.Path) },
						})
						mygoui.Button("取消", mygoui.ButtonProps{
							Variant: mygoui.BtnDefault,
							Size:    mygoui.SizeSmall,
							OnClick: c.cancelDelete,
						})
					}, func() {
						mygoui.Button("移入回收站", mygoui.ButtonProps{
							Variant: mygoui.BtnDefault,
							Size:    mygoui.SizeSmall,
							OnClick: func() { c.requestDelete(dc.Path) },
						})
					})
				}
			})
		})
	}
}

func (c *controller) renderCacheFilterChip(sigs *viewSignals, target cacheFilter, label string) {
	ui.ButtonBase().OnClick(func() {
		c.mu.Lock()
		c.state.catFilter = target
		c.mu.Unlock()
		sigs.catFilter.Set(target)
	}).Style(
		s.Padding(4, 9),
		s.Radius(6),
		s.Align(s.Center),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.BorderWidth(1),
		s.Dynamic(func() s.Attr {
			if sigs.catFilter.Get() == target {
				return s.Of(
					s.Background(s.Palette.Accent),
					s.BorderColor(s.Palette.Accent),
					s.TextColor(s.Palette.AccentText),
				)
			}
			return s.Of(
				s.Background(s.Palette.Surface),
				s.BorderColor(s.Palette.Border),
				s.TextColor(s.Palette.Text),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.Accent)),
			)
		}),
	).Children(func() {
		ui.Text(label).Style(s.NoWrap(true))
	})
}

// ---------------------------------------------------------------------------
// Sparse & Cloud Inspector (Resizable Split + Two Virtualized ui.Tables)
// ---------------------------------------------------------------------------

func (c *controller) renderSparseCloudPanel(sigs *viewSignals) {
	hasRes := ui.NewMemo(func() bool { return sigs.result.Get() != nil })

	sparseRowsMemo := ui.NewMemoFunc(func() []dr.SparseEntry {
		_ = sigs.resultRev.Get()
		res := sigs.result.Get()
		if res == nil || len(res.LargestSparse) == 0 {
			return nil
		}
		ord := sigs.sparseSort.Get()
		out := append([]dr.SparseEntry(nil), res.LargestSparse...)
		sort.SliceStable(out, func(i, j int) bool {
			a, b := out[i], out[j]
			var cmp int
			switch ord.Column {
			case "name":
				cmp = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
			case "physical":
				cmp = cmpUint64(a.PhysicalBytes, b.PhysicalBytes)
			case "logical":
				cmp = cmpUint64(a.LogicalBytes, b.LogicalBytes)
			default: // saved
				cmp = cmpUint64(a.SavedBytes, b.SavedBytes)
			}
			if cmp == 0 {
				return a.Path < b.Path
			}
			if ord.Descending {
				return cmp > 0
			}
			return cmp < 0
		})
		return out
	}, nil)

	cloudRowsMemo := ui.NewMemoFunc(func() []*dr.Node {
		_ = sigs.resultRev.Get()
		res := sigs.result.Get()
		if res == nil || res.Tree == nil {
			return nil
		}
		ord := sigs.cloudSort.Get()
		out := collectCloudNodes(res.Tree)
		sort.SliceStable(out, func(i, j int) bool {
			a, b := out[i], out[j]
			var cmp int
			switch ord.Column {
			case "name":
				cmp = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
			default: // logical
				cmp = cmpUint64(a.LogicalBytes, b.LogicalBytes)
			}
			if cmp == 0 {
				return a.Path < b.Path
			}
			if ord.Descending {
				return cmp > 0
			}
			return cmp < 0
		})
		return out
	}, nil)

	hasSparse := ui.NewMemo(func() bool { return len(sparseRowsMemo.Get()) > 0 })
	hasCloud := ui.NewMemo(func() bool { return len(cloudRowsMemo.Get()) > 0 })

	sparseCols := []ui.TableColumn{
		{ID: "name", Title: "稀疏 / 虚拟磁盘文件", MinWidth: 160, Sortable: true},
		{ID: "physical", Title: "实占", Width: 86, Align: s.End, Sortable: true},
		{ID: "logical", Title: "逻辑", Width: 86, Align: s.End, Sortable: true},
		{ID: "saved", Title: "节省", Width: 86, Align: s.End, Sortable: true},
	}

	cloudCols := []ui.TableColumn{
		{ID: "name", Title: "云端占位文件", MinWidth: 180, Sortable: true},
		{ID: "local", Title: "本地占用", Width: 76, Align: s.End},
		{ID: "logical", Title: "云端逻辑", Width: 96, Align: s.End, Sortable: true},
	}

	ui.Show(hasRes, func() {
		ui.Column().Style(
			s.Padding(12, 16),
			s.Gap(10),
			s.Grow(1),
			s.MinHeight(0),
			s.AlignSelf(s.Stretch),
		).Children(func() {
			ui.Row().Style(s.Gap(10), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				slimBtn(lucide.ChevronLeft(), "返回空间图", false, false, func() { c.setActiveTab(tabTreemap) })
				ui.Text("稀疏文件真实体积与云盘占位详情").Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
			})

			ui.SplitPercent(sigs.sparseSplitPct,
				func() {
					ui.Column().Style(
						s.Grow(1), s.Height(s.Fill), s.MinHeight(0),
						s.Radius(10), s.Background(s.Palette.Surface),
						s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Overflow(s.Clip),
					).Children(func() {
						ui.Row().Style(
							s.Padding(10, 14), s.Gap(8), s.Align(s.Center),
							s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.02), s.RGBA(255, 255, 255, 0.03))), s.NoShrink(true),
						).Children(func() {
							ui.Icon(lucide.Layers()).Style(s.Width(15), s.Height(15), s.TextColor(s.LightDark(s.Hex("#6366F1"), s.Hex("#818CF8"))), s.NoShrink(true))
							ui.Text(func() string {
								_ = sigs.resultRev.Get()
								res := sigs.result.Get()
								if res == nil {
									return "稀疏 / 虚拟磁盘文件"
								}
								return fmt.Sprintf("稀疏 / 虚拟磁盘文件（%d 项 · 共省 %s）", res.SparseFiles, formatBytesU64(res.SparseSaved))
							}).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Grow(1), s.NoWrap(true), s.Ellipsis("…"))
						})
						mygoui.DividerH()
						ui.Show(hasSparse, func() {
							ui.Table(sparseRowsMemo, func(sp dr.SparseEntry) string { return sp.Path }, sparseCols, func(sp dr.SparseEntry, col int) {
								switch col {
								case 0:
									ui.Column().Style(s.Gap(1), s.MinWidth(0)).Children(func() {
										ui.Text(sp.Name).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true), s.Ellipsis("…"))
										ui.Text(sp.Path).Style(s.Font(mygoui.MonoFont), s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true), s.Ellipsis("…"))
									})
								case 1:
									ui.Text(formatBytesU64(sp.PhysicalBytes)).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11.5), s.TextColor(s.Palette.Text), s.NoWrap(true))
								case 2:
									ui.Text(formatBytesU64(sp.LogicalBytes)).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
								case 3:
									ui.Text(formatBytesU64(sp.SavedBytes)).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Success), s.NoWrap(true))
								}
							}).
								RowHeight(44).
								Sort(sigs.sparseSort).
								KeepOffset(true).
								Label("稀疏文件列表").
								CellMenu(func(m *ui.Menu, sp dr.SparseEntry, _ int) {
									m.Item("在资源管理器中打开").OnClick(func() { c.openFolder(sp.Path) })
									m.Item("复制完整路径").OnClick(func() { c.copyPath(sp.Path) })
								}).
								Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
						}, func() {
							mygoui.EmptyState(lucide.Layers(), "未发现稀疏或虚拟磁盘文件", "", nil)
						})
					})
				},
				func() {
					ui.Column().Style(
						s.Grow(1), s.Height(s.Fill), s.MinHeight(0),
						s.Radius(10), s.Background(s.Palette.Surface),
						s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Overflow(s.Clip),
					).Children(func() {
						ui.Row().Style(
							s.Padding(10, 14), s.Gap(8), s.Align(s.Center),
							s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.02), s.RGBA(255, 255, 255, 0.03))), s.NoShrink(true),
						).Children(func() {
							ui.Icon(lucide.Cloud()).Style(s.Width(15), s.Height(15), s.TextColor(s.LightDark(s.Hex("#0891B2"), s.Hex("#22D3EE"))), s.NoShrink(true))
							ui.Text(func() string {
								_ = sigs.resultRev.Get()
								res := sigs.result.Get()
								if res == nil {
									return "云盘绝对免疫详情"
								}
								return fmt.Sprintf("云盘绝对免疫详情（%d 占位 · 零触发下载）", res.CloudOnlyFiles)
							}).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Grow(1), s.NoWrap(true), s.Ellipsis("…"))
						})
						mygoui.DividerH()
						ui.Column().Style(
							s.Padding(9, 12), s.Gap(3),
							s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.02), s.RGBA(255, 255, 255, 0.03))),
							s.NoShrink(true),
						).Children(func() {
							ui.Text("仅读取目录元数据属性，绝不打开或读取云盘占位文件内容。").Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted))
							ui.Text(func() string {
								_ = sigs.resultRev.Get()
								res := sigs.result.Get()
								if res == nil {
									return ""
								}
								return fmt.Sprintf("已免疫 %d 个云端文件，本地物理占用记为 0 B（省去 %s 误统计）。", res.CloudOnlyFiles, formatBytesU64(res.CloudLogicalSaved))
							}).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
						})
						mygoui.DividerH()
						ui.Show(hasCloud, func() {
							ui.Table(cloudRowsMemo, func(cn *dr.Node) string { return cn.Path }, cloudCols, func(cn *dr.Node, col int) {
								switch col {
								case 0:
									ui.Column().Style(s.Gap(1), s.MinWidth(0)).Children(func() {
										ui.Text(cn.Name).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true), s.Ellipsis("…"))
										ui.Text(cn.Path).Style(s.Font(mygoui.MonoFont), s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true), s.Ellipsis("…"))
									})
								case 1:
									mygoui.Tag("0 B", mygoui.TagCyan)
								case 2:
									ui.Text(formatBytesU64(cn.LogicalBytes)).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
								}
							}).
								RowHeight(44).
								Sort(sigs.cloudSort).
								KeepOffset(true).
								Label("云端占位文件列表").
								CellMenu(func(m *ui.Menu, cn *dr.Node, _ int) {
									m.Item("在资源管理器中打开").OnClick(func() { c.openFolder(cn.Path) })
									m.Item("复制完整路径").OnClick(func() { c.copyPath(cn.Path) })
								}).
								Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
						}, func() {
							mygoui.EmptyState(lucide.Cloud(), "未发现纯云端占位文件", "", nil)
						})
					})
				},
			).
				Gap(10).
				Reset(0.5).
				Limits(ui.SplitLimits{FirstMin: 260, SecondMin: 260}).
				Style(s.Grow(1), s.MinHeight(0), s.AlignSelf(s.Stretch))
		})
	}, func() {
		mygoui.EmptyState(lucide.Cloud(), "完成扫描后可查看稀疏文件真实体积与云盘占位详情", "", nil)
	})
}

// ---------------------------------------------------------------------------
// Slim Bottom Status Bar
// ---------------------------------------------------------------------------

func (c *controller) renderSlimStatusBar(sigs *viewSignals, selNodeMemo *ui.Memo[*dr.Node]) {
	leftMemo := ui.NewMemo(func() string {
		_ = sigs.resultRev.Get()
		metric := sigs.metric.Get()
		displayNode := sigs.hoveredNode.Get()
		if displayNode == nil {
			displayNode = selNodeMemo.Get()
		}
		if displayNode != nil && displayNode.Path != "" {
			sz := formatNodeSizeForMetric(displayNode, metric)
			if displayNode.Sparse {
				sz = fmt.Sprintf("实占 %s / 逻辑 %s", formatBytesU64(displayNode.PhysicalBytes), formatBytesU64(displayNode.LogicalBytes))
			}
			return mygoui.SingleLineText(fmt.Sprintf("%s  ·  %s", displayNode.Path, sz))
		}
		if sigs.scanning.Get() {
			p := sigs.progress.Get()
			return fmt.Sprintf("正在分析 %s · 已发现 %d 文件 · %s · 实时渲染中…", p.Root, p.Files, formatBytesU64(p.Bytes))
		}
		if res := sigs.result.Get(); res != nil {
			return res.Root
		}
		return ""
	})

	rightMemo := ui.NewMemo(func() string {
		_ = sigs.resultRev.Get()
		_ = sigs.deletingRev.Get()
		delCnt := sigs.deletingCount.Get()
		if delCnt > 0 {
			_ = sigs.deletingTick.Get()
			c.mu.Lock()
			firstDel, ok := firstDeletingItem(c.state.deleting)
			c.mu.Unlock()
			if ok {
				elapsed := max(0.0, time.Since(firstDel.startedAt).Seconds())
				if delCnt > 1 {
					return fmt.Sprintf("正在移入回收站 (%d 项) · %.1fs", delCnt, elapsed)
				}
				return fmt.Sprintf("正在移入回收站：%s · %.1fs", firstDel.name, elapsed)
			}
		}
		if sigs.scanning.Get() {
			p := sigs.progress.Get()
			return fmt.Sprintf("扫描中 · %d 文件 · %s · %.1fs", p.Files, formatBytesU64(p.Bytes), float64(p.ElapsedMs)/1000.0)
		}
		if res := sigs.result.Get(); res != nil {
			parts := []string{
				fmt.Sprintf("%d 文件", res.TotalFiles),
				"实占 " + formatBytesU64(res.TotalPhysical),
			}
			if res.SparseSaved > 0 {
				parts = append(parts, "稀疏省 "+formatBytesShort(res.SparseSaved))
			}
			if res.ReclaimedBytes > 0 {
				parts = append(parts, "已释放 "+formatBytesShort(res.ReclaimedBytes))
			}
			parts = append(parts, fmt.Sprintf("%.2fs", float64(res.ElapsedMs)/1000.0))
			return strings.Join(parts, " · ")
		}
		return ""
	})

	ui.Row().Style(
		s.Height(26),
		s.Padding(0, 12),
		s.Gap(12),
		s.Align(s.Center),
		s.Background(s.Palette.Surface),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(leftMemo).Style(
			s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(s.Palette.TextMuted),
			s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"),
		)
		ui.Text(rightMemo).Style(
			s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11),
			s.TextColor(s.Palette.TextMuted), s.NoShrink(true), s.NoWrap(true),
		)
	})
}

// ---------------------------------------------------------------------------
// Crisp Minimal Toolbar & Popover Micro-Components (Retained mygo 1.0)
// ---------------------------------------------------------------------------

func slimBtn(icon *ui.SVG, label string, danger bool, disabled bool, onClick func()) {
	fg := s.Palette.Text
	iconCol := s.Palette.TextMuted
	hoverBg := s.Palette.SurfaceHover
	if danger {
		fg = s.Palette.Danger
		iconCol = s.Palette.Danger
		hoverBg = s.LightDark(s.Hex("#FEF2F2"), s.Hex("#2E1616"))
	}
	btn := ui.ButtonBase().Disabled(disabled).Style(
		s.Height(26),
		s.Padding(0, 8),
		s.Gap(5),
		s.Radius(7),
		s.Align(s.Center),
		s.NoShrink(true),
		s.Background(s.Transparent),
		s.TextColor(fg),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(hoverBg)),
	)
	if onClick != nil && !disabled {
		btn.OnClick(onClick)
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(13), s.Height(13), s.TextColor(iconCol), s.NoShrink(true))
		}
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.NoWrap(true))
	})
}

func slimTextBtn(label string, disabled func() bool, onClick func()) {
	ui.ButtonBase().Disabled(disabled).OnClick(func() {
		if disabled != nil && disabled() {
			return
		}
		if onClick != nil {
			onClick()
		}
	}).Style(
		s.Height(22),
		s.Padding(0, 6),
		s.Radius(5),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Background(s.Transparent),
		s.TextColor(s.Palette.Text),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.NoWrap(true))
	})
}

func slimCrumbBtn(label string, current bool, onClick func()) {
	fg := s.Palette.TextMuted
	weight := s.Medium
	if current {
		fg = s.Palette.Text
		weight = s.Bold
	}
	ui.ButtonBase().OnClick(onClick).Style(
		s.Height(24),
		s.Padding(0, 6),
		s.Radius(6),
		s.Align(s.Center),
		s.NoShrink(true),
		s.Background(s.Transparent),
		s.TextColor(fg),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	).Children(func() {
		ui.Text(label).Style(s.FontSize(12.5), s.FontWeight(weight), s.NoWrap(true))
	})
}

func segTabBtn(label string, active func() bool, onClick func()) {
	ui.ButtonBase().OnClick(onClick).Style(
		s.Height(22),
		s.Padding(0, 9),
		s.Radius(5),
		s.Align(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Dynamic(func() s.Attr {
			if active() {
				return s.Of(s.Background(s.Palette.Surface), s.TextColor(s.Palette.Text), s.FontWeight(s.Semibold))
			}
			return s.Of(s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted), s.FontWeight(s.Medium), s.Hover(s.TextColor(s.Palette.Text)))
		}),
	).Children(func() {
		ui.Text(label).Style(s.FontSize(11.5), s.NoWrap(true))
	})
}

func segTabBtnDynamic[V ui.StringValue](label V, active func() bool, onClick func()) {
	ui.ButtonBase().OnClick(onClick).Style(
		s.Height(22),
		s.Padding(0, 9),
		s.Radius(5),
		s.Align(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Dynamic(func() s.Attr {
			if active() {
				return s.Of(s.Background(s.Palette.Surface), s.TextColor(s.Palette.Text), s.FontWeight(s.Semibold))
			}
			return s.Of(s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted), s.FontWeight(s.Medium), s.Hover(s.TextColor(s.Palette.Text)))
		}),
	).Children(func() {
		ui.Text(label).Style(s.FontSize(11.5), s.NoWrap(true))
	})
}

func popoverToggleRow(label string, checked func() bool, onClick func()) {
	ui.ButtonBase().OnClick(onClick).Style(
		s.Height(28),
		s.Padding(0, 8),
		s.Gap(8),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Start),
		s.AlignSelf(s.Stretch),
		s.Background(s.Transparent),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Children(func() {
		ui.Box().Style(s.Width(14), s.Height(14), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			ui.Show(checked, func() {
				ui.Icon(lucide.Check()).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.Accent))
			})
		})
		ui.Text(label).Style(s.FontSize(12), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.NoWrap(true))
	})
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func hitTestNestedRects(rects []dr.NestedTreemapRect, x, y float32) *dr.NestedTreemapRect {
	for i := len(rects) - 1; i >= 0; i-- {
		r := rects[i]
		if r.W <= 0 || r.H <= 0 {
			continue
		}
		if x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H {
			cp := r
			return &cp
		}
	}
	return nil
}

func formatNodeSizeForMetric(n *dr.Node, metric dr.TreemapMetric) string {
	if n == nil {
		return "0 B"
	}
	if n.CloudOnly {
		return "云端 0 B"
	}
	if metric == dr.MetricLogical {
		return "逻辑 " + formatBytesU64(n.LogicalBytes)
	}
	return formatBytesU64(n.PhysicalBytes)
}

func matchesCacheFilter(cat string, f cacheFilter) bool {
	switch f {
	case filterAll:
		return true
	case filterCargo:
		return cat == "cargo_target"
	case filterNode:
		return cat == "node_modules"
	case filterUV:
		return cat == "uv_cache"
	case filterBackup:
		return cat == "app_backup"
	case filterOtherDev:
		return cat != "cargo_target" && cat != "node_modules" && cat != "uv_cache" && cat != "app_backup"
	default:
		return true
	}
}

func collectProtectedHighlights(root *dr.Node) []*dr.Node {
	if root == nil {
		return nil
	}
	var out []*dr.Node
	var walk func(n *dr.Node, depth int)
	walk = func(n *dr.Node, depth int) {
		if n == nil || depth > 6 || len(out) >= 24 {
			return
		}
		if depth > 0 && n.Protected && !n.Synthetic {
			out = append(out, n)
			return
		}
		for _, ch := range n.Children {
			walk(ch, depth+1)
		}
	}
	walk(root, 0)
	sort.Slice(out, func(i, j int) bool {
		return out[i].PhysicalBytes > out[j].PhysicalBytes
	})
	return out
}

func collectCloudNodes(root *dr.Node) []*dr.Node {
	if root == nil {
		return nil
	}
	var out []*dr.Node
	var walk func(n *dr.Node)
	walk = func(n *dr.Node) {
		if n == nil || len(out) >= 500 {
			return
		}
		if !n.IsDir && n.CloudOnly && !n.Synthetic {
			out = append(out, n)
			return
		}
		for _, ch := range n.Children {
			walk(ch)
		}
	}
	walk(root)
	sort.Slice(out, func(i, j int) bool {
		return out[i].LogicalBytes > out[j].LogicalBytes
	})
	return out
}

func formatBytesU64(n uint64) string {
	const (
		kb = 1024.0
		mb = 1024.0 * kb
		gb = 1024.0 * mb
		tb = 1024.0 * gb
	)
	v := float64(n)
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case v < mb:
		return fmt.Sprintf("%.1f KB", v/kb)
	case v < gb:
		return fmt.Sprintf("%.2f MB", v/mb)
	case v < tb:
		return fmt.Sprintf("%.2f GB", v/gb)
	default:
		return fmt.Sprintf("%.2f TB", v/tb)
	}
}

func formatBytesShort(n uint64) string {
	const (
		kb = 1024.0
		mb = 1024.0 * kb
		gb = 1024.0 * mb
		tb = 1024.0 * gb
	)
	v := float64(n)
	switch {
	case n < 1024:
		return fmt.Sprintf("%dB", n)
	case v < mb:
		return fmt.Sprintf("%.0fK", v/kb)
	case v < gb:
		return fmt.Sprintf("%.0fM", v/mb)
	case v < tb:
		return fmt.Sprintf("%.1fG", v/gb)
	default:
		return fmt.Sprintf("%.1fT", v/tb)
	}
}

func truncateRunes(s string, maxChars int) string {
	r := []rune(s)
	if len(r) <= maxChars {
		return s
	}
	if maxChars <= 1 {
		return "…"
	}
	return string(r[:maxChars-1]) + "…"
}
