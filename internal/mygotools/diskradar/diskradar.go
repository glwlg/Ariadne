package diskradar

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fancun/internal/clipboardhistory"
	dr "fancun/internal/diskradar"
	"fancun/internal/mygoui"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/motion"
	"github.com/lobehub/lobe-mygo/pkg/theme"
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

type contextMenuState struct {
	open      bool
	x         float32
	y         float32
	node      *dr.Node
	collapsed bool
	expanded  bool
}

type deletingItem struct {
	path      string
	name      string
	bytes     uint64
	startedAt time.Time
}

type controller struct {
	deps Deps

	mu      sync.Mutex
	win     *mygo.Window
	stopped bool

	stage        viewStage
	drives       []dr.DriveInfo
	selectedRoot string
	scanning     bool
	progress     dr.ScanProgress
	result       *dr.ScanResult
	lastErr      string

	activeTab     viewTab
	metric        dr.TreemapMetric
	showCloud     bool
	showFreeSpace bool
	optionsOpen   bool
	catFilter     cacheFilter

	// Treemap depth & live filter controls
	maxDepth      int
	expandedDepth map[string]int // key = dr.NormalizePathLower(path)
	filterQuery   string

	// Navigation history stack
	history      []string
	historyIndex int

	// Selection, Hover, Double-click disambiguation, Delete Confirmation
	currentPath          string
	selectedPath         string
	hoveredPath          string
	hoveredRect          *dr.NestedTreemapRect
	hoverX               float32
	hoverY               float32
	hoverActive          bool
	lastSingleExpandPath string
	lastSingleExpandX    float32
	lastSingleExpandY    float32
	confirmDelete        string
	deleting             map[string]deletingItem

	// Floating right-click context menu
	ctxMenu contextMenuState

	// Smooth 60fps GPU layout animator
	anim *treemapAnimator

	// Cached geometry from last frame
	lastRootW   float32
	lastRootH   float32
	lastCanvasR ui.Rect
	lastCanvasW float32
	lastCanvasH float32
	lastRects   []dr.NestedTreemapRect

	toasts mygoui.ToastQueue
}

// NewView builds the native GPU Disk Radar view (Two-Stage Drive Picker -> Modern Animated Treemap Workspace).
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
		deps:          deps,
		stage:         stagePicker,
		activeTab:     tabTreemap,
		metric:        dr.MetricPhysical,
		catFilter:     filterAll,
		maxDepth:      defDetailLevel,
		expandedDepth: make(map[string]int),
		deleting:      make(map[string]deletingItem),
		anim:          newTreemapAnimator(),
	}
	c.drives = deps.Service.ListDrives()
	if len(c.drives) > 0 {
		c.selectedRoot = c.drives[0].Path
	}

	deps.Service.SetOnLiveUpdate(func(res *dr.ScanResult) {
		c.handleLiveResultUpdate(res)
	})

	if prev := deps.Service.LastResult(); prev != nil && prev.Tree != nil {
		c.stage = stageWorkspace
		c.result = prev
		c.selectedRoot = prev.Root
		c.currentPath = prev.Tree.Path
		c.selectedPath = prev.Tree.Path
		c.history = []string{prev.Tree.Path}
		c.historyIndex = 0
	}
	return c
}

func (c *controller) cleanup() {
	c.mu.Lock()
	c.stopped = true
	c.win = nil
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

func (c *controller) invalidate() {
	mygoui.Invalidate(c.window())
}

func (c *controller) refreshDrives() {
	drives := c.deps.Service.ListDrives()
	c.mu.Lock()
	c.drives = drives
	if c.selectedRoot == "" && len(drives) > 0 {
		c.selectedRoot = drives[0].Path
	}
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) returnToPicker() {
	if c.deps.Service != nil {
		c.deps.Service.CancelScan()
	}
	c.mu.Lock()
	c.stage = stagePicker
	c.scanning = false
	c.lastErr = ""
	c.confirmDelete = ""
	c.optionsOpen = false
	c.ctxMenu = contextMenuState{}
	c.hoveredPath = ""
	c.hoveredRect = nil
	c.hoverActive = false
	c.anim.Reset()
	c.mu.Unlock()
	c.refreshDrives()
}

func (c *controller) setResult(res *dr.ScanResult) {
	c.mu.Lock()
	c.result = res
	c.scanning = false
	c.lastErr = ""
	c.confirmDelete = ""
	c.hoveredPath = ""
	c.hoveredRect = nil
	c.hoverActive = false
	c.ctxMenu = contextMenuState{}
	c.expandedDepth = make(map[string]int)
	c.lastSingleExpandPath = ""
	c.anim.Reset()
	if res != nil {
		c.stage = stageWorkspace
		c.selectedRoot = res.Root
		if res.Tree != nil {
			c.currentPath = res.Tree.Path
			c.selectedPath = res.Tree.Path
			c.history = []string{res.Tree.Path}
			c.historyIndex = 0
		} else {
			c.currentPath = ""
			c.selectedPath = ""
			c.history = nil
			c.historyIndex = -1
		}
	}
	c.mu.Unlock()
	if c.deps.Service != nil {
		c.deps.Service.SetResult(res)
	}
	c.invalidate()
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
	c.result = res
	if res.Tree != nil {
		c.currentPath = resolveExistingDirPath(res.Tree, c.currentPath)
		if c.selectedPath != "" && dr.FindNodeByPath(res.Tree, c.selectedPath) == nil {
			c.selectedPath = c.currentPath
		}
		if c.hoveredPath != "" && dr.FindNodeByPath(res.Tree, c.hoveredPath) == nil {
			c.hoveredPath = ""
			c.hoveredRect = nil
		}
		if c.ctxMenu.open && c.ctxMenu.node != nil && dr.FindNodeByPath(res.Tree, c.ctxMenu.node.Path) == nil {
			c.ctxMenu.open = false
		}
	}
	c.mu.Unlock()
	c.invalidate()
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
	if dr.NormalizePathLower(path) == dr.NormalizePathLower(c.currentPath) {
		c.selectedPath = path
		c.ctxMenu.open = false
		c.mu.Unlock()
		c.invalidate()
		return
	}
	if c.historyIndex >= 0 && c.historyIndex < len(c.history)-1 {
		c.history = c.history[:c.historyIndex+1]
	}
	c.history = append(c.history, path)
	c.historyIndex = len(c.history) - 1
	c.currentPath = path
	c.selectedPath = path
	c.hoveredPath = ""
	c.hoveredRect = nil
	c.confirmDelete = ""
	c.ctxMenu.open = false
	c.lastSingleExpandPath = ""
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) goBack() {
	c.mu.Lock()
	if c.historyIndex <= 0 || c.historyIndex-1 >= len(c.history) {
		c.mu.Unlock()
		return
	}
	c.historyIndex--
	target := c.history[c.historyIndex]
	c.currentPath = target
	c.selectedPath = target
	c.hoveredPath = ""
	c.hoveredRect = nil
	c.confirmDelete = ""
	c.ctxMenu.open = false
	c.lastSingleExpandPath = ""
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) goUp() {
	c.mu.Lock()
	res := c.result
	curPath := c.currentPath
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
	next := c.maxDepth + delta
	if next < minDetailLevel {
		next = minDetailLevel
	}
	if next > maxDetailLevel {
		next = maxDetailLevel
	}
	changed := next != c.maxDepth
	c.maxDepth = next
	c.ctxMenu.open = false
	c.mu.Unlock()
	if changed {
		c.invalidate()
	}
}

func (c *controller) expandInPlace(path string) {
	norm := dr.NormalizePathLower(path)
	if norm == "" {
		return
	}
	c.mu.Lock()
	if c.expandedDepth == nil {
		c.expandedDepth = make(map[string]int)
	}
	if c.expandedDepth[norm] < 4 {
		c.expandedDepth[norm]++
	}
	c.ctxMenu.open = false
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) collapseInPlace(path string) {
	norm := dr.NormalizePathLower(path)
	if norm == "" {
		return
	}
	c.mu.Lock()
	if c.expandedDepth != nil && c.expandedDepth[norm] > 0 {
		delete(c.expandedDepth, norm)
	}
	c.ctxMenu.open = false
	c.mu.Unlock()
	c.invalidate()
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
	c.stage = stageWorkspace
	c.activeTab = tabTreemap
	c.selectedRoot = target
	c.scanning = true
	c.result = nil
	c.lastErr = ""
	c.confirmDelete = ""
	c.optionsOpen = false
	c.ctxMenu = contextMenuState{}
	c.expandedDepth = make(map[string]int)
	c.currentPath = target
	c.selectedPath = target
	c.history = []string{target}
	c.historyIndex = 0
	c.hoveredPath = ""
	c.hoveredRect = nil
	c.anim.Reset()
	c.progress = dr.ScanProgress{Scanning: true, Root: target}
	c.mu.Unlock()
	c.invalidate()

	err := c.deps.Service.StartScanStreaming(
		target,
		func(p dr.ScanProgress) {
			c.mu.Lock()
			if !c.stopped {
				c.progress = p
			}
			c.mu.Unlock()
			c.invalidate()
		},
		func(snap *dr.ScanResult) {
			if snap == nil || snap.Tree == nil {
				return
			}
			c.mu.Lock()
			if c.stopped || !c.scanning {
				c.mu.Unlock()
				return
			}
			c.result = snap
			if c.currentPath == "" || dr.FindNodeByPath(snap.Tree, c.currentPath) == nil {
				c.currentPath = snap.Tree.Path
				c.selectedPath = snap.Tree.Path
				c.history = []string{snap.Tree.Path}
				c.historyIndex = 0
			}
			c.mu.Unlock()
			c.invalidate()
		},
		func(res *dr.ScanResult, scanErr error) {
			c.mu.Lock()
			if c.stopped {
				c.mu.Unlock()
				return
			}
			c.scanning = false
			w := c.win
			if scanErr != nil {
				if errors.Is(scanErr, dr.ErrScanCancelled) {
					c.lastErr = ""
					c.mu.Unlock()
					c.invalidate()
					return
				}
				c.lastErr = scanErr.Error()
				c.mu.Unlock()
				c.toasts.Error(w, "扫描失败："+scanErr.Error())
				c.invalidate()
				return
			}
			c.result = res
			c.lastErr = ""
			c.hoveredPath = ""
			c.hoveredRect = nil
			c.ctxMenu.open = false
			if res != nil && res.Tree != nil {
				c.currentPath = resolveExistingDirPath(res.Tree, c.currentPath)
				if c.selectedPath == "" || dr.FindNodeByPath(res.Tree, c.selectedPath) == nil {
					c.selectedPath = c.currentPath
				}
				if len(c.history) == 0 {
					c.history = []string{res.Tree.Path}
					c.historyIndex = 0
				}
			}
			c.mu.Unlock()
			c.invalidate()
		},
	)
	if err != nil {
		c.mu.Lock()
		c.scanning = false
		c.lastErr = err.Error()
		c.mu.Unlock()
		c.toasts.Error(c.window(), err.Error())
		c.invalidate()
	}
}

func (c *controller) stopScan() {
	if c.deps.Service != nil {
		c.deps.Service.CancelScan()
	}
	c.mu.Lock()
	c.scanning = false
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) pickDirectory() {
	win := c.window()
	go func() {
		var chosen string
		var err error
		if c.deps.PickDirectory != nil {
			chosen, err = c.deps.PickDirectory()
		} else {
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
		err = clipboardhistory.WriteTextToSystemClipboard(path)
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
	c.confirmDelete = path
	c.ctxMenu.open = false
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) cancelDelete() {
	c.mu.Lock()
	c.confirmDelete = ""
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) executeDelete(path string) {
	norm := dr.NormalizePathLower(path)
	if norm == "" {
		return
	}

	c.mu.Lock()
	if c.deleting == nil {
		c.deleting = make(map[string]deletingItem)
	}
	if _, already := c.deleting[norm]; already {
		c.mu.Unlock()
		return
	}
	name := filepath.Base(path)
	var sizeBytes uint64
	if c.result != nil {
		for _, dc := range c.result.DevCaches {
			if dr.NormalizePathLower(dc.Path) == norm {
				name = dc.Name
				sizeBytes = dc.PhysicalBytes
				break
			}
		}
		if sizeBytes == 0 && c.result.Tree != nil {
			if n := dr.FindNodeByPath(c.result.Tree, path); n != nil {
				name = n.Name
				sizeBytes = n.PhysicalBytes
			}
		}
	}
	c.confirmDelete = ""
	c.ctxMenu.open = false
	c.deleting[norm] = deletingItem{
		path:      path,
		name:      name,
		bytes:     sizeBytes,
		startedAt: time.Now(),
	}
	win := c.win
	c.mu.Unlock()
	c.invalidate()

	run := func() {
		tickDone := make(chan struct{})
		if win != nil {
			go func() {
				ticker := time.NewTicker(200 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-tickDone:
						return
					case <-ticker.C:
						c.invalidate()
					}
				}
			}()
		}

		reclaimed, err := c.deps.Service.DeleteToRecycleBin(path)
		close(tickDone)

		c.mu.Lock()
		delete(c.deleting, norm)
		stopped := c.stopped
		curWin := c.win
		if err == nil && c.result != nil && c.result.Tree != nil {
			c.currentPath = resolveExistingDirPath(c.result.Tree, c.currentPath)
			if c.selectedPath == "" || dr.FindNodeByPath(c.result.Tree, c.selectedPath) == nil {
				c.selectedPath = c.currentPath
			}
			if c.hoveredPath != "" && dr.FindNodeByPath(c.result.Tree, c.hoveredPath) == nil {
				c.hoveredPath = ""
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
		c.invalidate()
	}

	// Never block the native GUI thread when deleting large folders (e.g. 50,000+ cache files)
	if win != nil {
		go run()
		return
	}
	run()
}

func (c *controller) render(ctx *ui.Context) {
	mygoui.ApplyPreset(ctx, mygoui.PresetDiskRadar)
	tk := mygoui.Tokens(ctx)

	if ctx.Shortcut(0, ui.KeyEscape) {
		c.mu.Lock()
		changed := c.ctxMenu.open || c.confirmDelete != "" || c.optionsOpen
		c.ctxMenu.open = false
		c.confirmDelete = ""
		c.optionsOpen = false
		c.mu.Unlock()
		if changed {
			c.invalidate()
		}
	}

	c.mu.Lock()
	stage := c.stage
	drives := append([]dr.DriveInfo(nil), c.drives...)
	selectedRoot := c.selectedRoot
	scanning := c.scanning
	progress := c.progress
	res := c.result
	lastErr := c.lastErr
	activeTab := c.activeTab
	metric := c.metric
	showCloud := c.showCloud
	showFreeSpace := c.showFreeSpace
	catFilter := c.catFilter
	maxDepth := c.maxDepth
	expandedCopy := make(map[string]int, len(c.expandedDepth))
	for k, v := range c.expandedDepth {
		expandedCopy[k] = v
	}
	canBack := c.historyIndex > 0
	currentPath := c.currentPath
	selectedPath := c.selectedPath
	hoveredPath := c.hoveredPath
	var hoveredRectCopy *dr.NestedTreemapRect
	if c.hoveredRect != nil {
		cp := *c.hoveredRect
		hoveredRectCopy = &cp
	}
	hoverX := c.hoverX
	hoverY := c.hoverY
	hoverActive := c.hoverActive
	confirmDelete := c.confirmDelete
	menuState := c.ctxMenu
	deletingCopy := make(map[string]deletingItem, len(c.deleting))
	for k, v := range c.deleting {
		deletingCopy[k] = v
	}
	c.mu.Unlock()

	if stage == stageWorkspace && activeTab == tabTreemap && res != nil && res.Tree != nil {
		if ctx.Shortcut(0, ui.KeyDelete) && selectedPath != "" &&
			dr.NormalizePathLower(selectedPath) != dr.NormalizePathLower(res.Tree.Path) {
			c.requestDelete(selectedPath)
		}
	}

	rootCol := ui.Column(ctx).Fill().Background(modernCanvasBg(tk.Dark))
	rootBounds := rootCol.Bounds()
	if rootBounds.W > 0 && rootBounds.H > 0 {
		c.mu.Lock()
		c.lastRootW = rootBounds.W
		c.lastRootH = rootBounds.H
		c.mu.Unlock()
	}

	rootCol.Children(func() {
		if stage == stagePicker {
			c.renderDrivePickerStage(ctx, tk, drives)
		} else {
			c.renderWorkspaceStage(
				ctx, tk, drives, selectedRoot, scanning, progress, res, lastErr,
				activeTab, metric, showCloud, showFreeSpace, catFilter,
				maxDepth, expandedCopy, canBack,
				currentPath, selectedPath, hoveredPath, hoveredRectCopy,
				hoverX, hoverY, hoverActive, confirmDelete, deletingCopy, menuState,
			)
		}

		c.toasts.FlushAndRender(ctx)
	})
}

// ---------------------------------------------------------------------------
// Stage 1: Modern Clean Drive / Directory Picker
// ---------------------------------------------------------------------------

func (c *controller) renderDrivePickerStage(ctx *ui.Context, tk *theme.Tokens, drives []dr.DriveInfo) {
	ui.Column(ctx).Fill().Center().Padding(32, 40).Children(func() {
		ui.Column(ctx).Width(780).MaxWidth(780).Gap(26).AlignItems(ui.Stretch).Children(func() {
			// Clean modern hero title
			ui.Column(ctx).Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Row(ctx).Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Box(ctx).Width(40).Height(40).Radius(11).
						Background(tk.Primary.Alpha(0.12)).Center().Shrink(0).
						Children(func() {
							ui.Icon(ctx, lucide.Radar()).Size(21, 21).TextColor(tk.Primary)
						})
					ui.Column(ctx).Gap(2).Children(func() {
						ui.Text(ctx, "选择要分析的磁盘").
							FontSize(21).FontWeight(700).TextColor(tk.Text).SingleLine()
						ui.Text(ctx, "点击任意磁盘立即扫描并实时渲染空间热图 · 自动免疫云盘占位并识别稀疏文件真实占用").
							FontSize(12.5).TextColor(tk.TextSecondary)
					})
				})
			})

			// Elevated modern drive cards grid + custom folder card
			ui.Row(ctx).Gap(14).Wrap().AlignItems(ui.Stretch).Children(func() {
				for _, d := range drives {
					c.renderDriveCard(ctx, tk, d)
				}
				c.renderPickFolderCard(ctx, tk)
			})
		})
	})
}

func (c *controller) renderDriveCard(ctx *ui.Context, tk *theme.Tokens, d dr.DriveInfo) {
	pct := 0.0
	if d.TotalBytes > 0 {
		pct = float64(d.UsedBytes) / float64(d.TotalBytes)
		if pct > 1 {
			pct = 1
		}
	}
	barColor := ui.Hex("#3B82F6")
	if pct >= 0.90 {
		barColor = ui.Hex("#EF4444")
	} else if pct >= 0.75 {
		barColor = ui.Hex("#F59E0B")
	}

	card := ui.Column(ctx.Key("pick-drv:"+d.Path)).
		Width(248).
		Padding(18, 20).
		Gap(14).
		Radius(12).
		Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).
		Cursor(ui.CursorPointer)

	if card.Hovered() {
		card.Border(1, tk.Primary)
		if tk.Dark {
			card.Background(tk.BgElevated)
		}
	}
	if card.Clicked() {
		c.startScan(d.Path)
	}

	card.Children(func() {
		ui.Row(ctx).Gap(10).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
			ui.Box(ctx).Width(36).Height(36).Radius(9).
				Background(barColor.Alpha(0.12)).Center().Shrink(0).
				Children(func() {
					ui.Icon(ctx, lucide.HardDrive()).Size(18, 18).TextColor(barColor)
				})
			ui.Column(ctx).Gap(1).Grow(1).MinWidth(0).Children(func() {
				ui.Text(ctx, d.Path).FontSize(15).FontWeight(700).TextColor(tk.Text).SingleLine()
				meta := d.FSType
				if strings.TrimSpace(d.Label) != "" {
					meta = d.Label + " · " + d.FSType
				}
				if meta == "" {
					meta = "本地磁盘"
				}
				ui.Text(ctx, meta).FontSize(11).TextColor(tk.TextTertiary).SingleLine().Ellipsis("…")
			})
			if d.TotalBytes > 0 {
				ui.Box(ctx).Padding(2, 7).Radius(99).Background(barColor.Alpha(0.12)).Shrink(0).Children(func() {
					ui.Text(ctx, fmt.Sprintf("%d%%", int(math.Round(pct*100)))).
						Font("monospace").FontFeatures("tnum").
						FontSize(11.5).FontWeight(700).TextColor(barColor).SingleLine()
				})
			}
		})

		barTrack := ui.Box(ctx).Height(7).FillWidth().Radius(4).Background(tk.FillTertiary).Clip()
		barTrack.Draw(func(p *ui.Painter, r ui.Rect) {
			if pct > 0 && r.W > 0 {
				fw := r.W * float32(pct)
				if fw < 6 {
					fw = 6
				}
				p.Fill(ui.Rect{X: r.X, Y: r.Y, W: fw, H: r.H}, barColor, 4)
			}
		})

		ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
			if d.TotalBytes > 0 {
				ui.Text(ctx, fmt.Sprintf("已用 %s / %s", formatBytesShort(d.UsedBytes), formatBytesShort(d.TotalBytes))).
					Font("monospace").FontFeatures("tnum").FontSize(11.5).TextColor(tk.TextSecondary).
					Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Text(ctx, "余 "+formatBytesShort(d.FreeBytes)).
					Font("monospace").FontFeatures("tnum").FontSize(11).TextColor(tk.TextTertiary).
					Shrink(0).SingleLine()
			} else {
				ui.Text(ctx, "点击开始分析").FontSize(11.5).TextColor(tk.TextSecondary).SingleLine()
			}
		})
	})
}

func (c *controller) renderPickFolderCard(ctx *ui.Context, tk *theme.Tokens) {
	card := ui.Column(ctx.Key("pick-custom-dir")).
		Width(248).
		Padding(18, 20).
		Gap(10).
		Center().
		Radius(12).
		Background(tk.BgContainer.Alpha(0.65)).
		Border(1, tk.Border).
		Cursor(ui.CursorPointer)

	if card.Hovered() {
		card.Border(1, tk.Primary)
		card.Background(tk.BgContainer)
	}
	if card.Clicked() {
		c.pickDirectory()
	}

	card.Children(func() {
		ui.Box(ctx).Width(38).Height(38).Radius(10).Background(tk.FillQuaternary).Center().Children(func() {
			ui.Icon(ctx, lucide.FolderOpen()).Size(19, 19).TextColor(tk.TextSecondary)
		})
		ui.Column(ctx).Gap(2).AlignItems(ui.Center).Children(func() {
			ui.Text(ctx, "选择其他目录…").FontSize(13.5).FontWeight(600).TextColor(tk.Text).SingleLine()
			ui.Text(ctx, "分析任意指定文件夹").FontSize(11.5).TextColor(tk.TextTertiary).SingleLine()
		})
	})
}

// ---------------------------------------------------------------------------
// Stage 2: Minimal Full-Bleed Modern Bento Treemap Workspace
// ---------------------------------------------------------------------------

func (c *controller) renderWorkspaceStage(
	ctx *ui.Context,
	tk *theme.Tokens,
	drives []dr.DriveInfo,
	selectedRoot string,
	scanning bool,
	progress dr.ScanProgress,
	res *dr.ScanResult,
	lastErr string,
	activeTab viewTab,
	metric dr.TreemapMetric,
	showCloud bool,
	showFreeSpace bool,
	catFilter cacheFilter,
	maxDepth int,
	expandedCopy map[string]int,
	canBack bool,
	currentPath string,
	selectedPath string,
	hoveredPath string,
	hoveredRect *dr.NestedTreemapRect,
	hoverX float32,
	hoverY float32,
	hoverActive bool,
	confirmDelete string,
	deleting map[string]deletingItem,
	menuState contextMenuState,
) {
	var curNode *dr.Node
	var crumbs []*dr.Node
	var selNode *dr.Node
	var hovNode *dr.Node
	atRoot := true

	if res != nil && res.Tree != nil {
		curNode = dr.FindNodeByPath(res.Tree, currentPath)
		if curNode == nil || !curNode.IsDir {
			curNode = res.Tree
		}
		crumbs = dr.BuildBreadcrumbs(res.Tree, curNode.Path)
		atRoot = len(crumbs) <= 1

		if selectedPath != "" {
			selNode = dr.FindNodeByPath(res.Tree, selectedPath)
		}
		if selNode == nil {
			selNode = curNode
		}
		if hoveredRect != nil && hoveredRect.Node != nil {
			hovNode = hoveredRect.Node
		} else if hoveredPath != "" {
			hovNode = dr.FindNodeByPath(curNode, hoveredPath)
		}
	}

	// Single slim 42px top toolbar
	c.renderSlimToolbar(
		ctx, tk, res, selectedRoot, scanning, activeTab,
		crumbs, atRoot, canBack, maxDepth, metric, showCloud, showFreeSpace,
	)

	// Smooth animated scanning glider bar (or crisp 1px hairline when idle; deletion progress is shown locally on the item)
	mygoui.ShimmerBar(ctx, "diskradar-scan", scanning, tk.Primary)

	if lastErr != "" {
		ui.Row(ctx).
			Padding(5, 12).
			Gap(8).
			AlignItems(ui.Center).
			Background(tk.ErrorBg).
			AlignSelf(ui.Stretch).
			Shrink(0).
			Children(func() {
				ui.Icon(ctx, lucide.ShieldAlert()).Size(14, 14).TextColor(tk.Error).Shrink(0)
				ui.Text(ctx, mygoui.SingleLineText(lastErr)).FontSize(12).TextColor(tk.Error).Grow(1).SingleLine().Ellipsis("…")
			})
	}

	// Full-bleed Workspace Body
	body := ui.Column(ctx).Grow(1).MinHeight(0).AlignSelf(ui.Stretch)
	body.Children(func() {
		switch activeTab {
		case tabTreemap:
			if res == nil || res.Tree == nil {
				c.renderScanningPlaceholder(ctx, tk, selectedRoot, scanning, progress)
			} else {
				var freeBytes uint64
				if showFreeSpace && atRoot {
					normRoot := dr.NormalizePathLower(res.Root)
					for _, d := range drives {
						if dr.NormalizePathLower(d.Path) == normRoot {
							freeBytes = d.FreeBytes
							break
						}
					}
				}
				c.renderTreemapCanvas(
					ctx, tk, curNode, selectedPath, hoveredPath, hoveredRect,
					hoverX, hoverY, hoverActive,
					metric, showCloud, freeBytes, maxDepth, expandedCopy,
					strings.TrimSpace(c.filterQuery), deleting, menuState.open,
				)
			}
		case tabDevCaches:
			c.renderDevCacheRadar(ctx, tk, res, catFilter, confirmDelete, deleting)
		case tabSparseCloud:
			c.renderSparseCloudPanel(ctx, tk, res)
		}
	})

	// Floating inline delete confirmation OR active deleting progress pill (zero layout jump)
	if confirmDelete != "" && activeTab == tabTreemap && res != nil && res.Tree != nil {
		c.renderDeleteConfirmBar(ctx, tk, res.Tree, confirmDelete)
	} else if len(deleting) > 0 && activeTab == tabTreemap {
		c.renderDeletingProgressBar(ctx, tk, deleting)
	}

	// Slim 26px bottom status bar
	mygoui.DividerH(ctx)
	c.renderSlimStatusBar(ctx, tk, res, scanning, progress, deleting, selNode, hovNode, metric)

	// Floating Right-Click Context Menu Overlay
	if menuState.open && menuState.node != nil {
		c.renderContextMenu(ctx, tk, menuState, expandedCopy)
	}
}

func (c *controller) renderSlimToolbar(
	ctx *ui.Context,
	tk *theme.Tokens,
	res *dr.ScanResult,
	selectedRoot string,
	scanning bool,
	activeTab viewTab,
	crumbs []*dr.Node,
	atRoot bool,
	canBack bool,
	maxDepth int,
	metric dr.TreemapMetric,
	showCloud bool,
	showFreeSpace bool,
) {
	var reclaimable uint64
	if res != nil {
		for _, dc := range res.DevCaches {
			if !dc.Protected && !dc.Deleted {
				reclaimable += dc.PhysicalBytes
			}
		}
	}

	ui.Row(ctx).
		Height(42).
		Padding(0, 12).
		Gap(6).
		AlignItems(ui.Center).
		Background(tk.BgContainer).
		AlignSelf(ui.Stretch).
		Shrink(0).
		Children(func() {
			if slimBtn(ctx.Key("btn-picker"), tk, lucide.HardDrive(), "更换磁盘", false, false).Clicked() {
				c.returnToPicker()
			}

			ui.Box(ctx).Width(1).Height(16).Background(tk.BorderSecondary).Shrink(0)

			if activeTab == tabTreemap {
				if slimTextBtn(ctx.Key("nav-back"), tk, "←", false, !canBack).Clicked() && canBack {
					c.goBack()
				}
				if slimTextBtn(ctx.Key("nav-up"), tk, "↑", false, atRoot).Clicked() && !atRoot {
					c.goUp()
				}
			}

			// Clickable Breadcrumb Trail
			ui.Row(ctx).Gap(2).AlignItems(ui.Center).Grow(1).MinWidth(100).Clip().Children(func() {
				if len(crumbs) == 0 {
					ui.Text(ctx, selectedRoot).FontSize(12.5).FontWeight(600).TextColor(tk.Text).SingleLine().Ellipsis("…")
				} else {
					for i, bc := range crumbs {
						if i > 0 {
							ui.Icon(ctx, lucide.ChevronRight()).Size(12, 12).TextColor(tk.TextTertiary).Shrink(0)
						}
						isLast := i == len(crumbs)-1
						if slimCrumbBtn(ctx.Key("bc:"+bc.Path), tk, bc.Name, isLast).Clicked() {
							c.mu.Lock()
							c.activeTab = tabTreemap
							c.mu.Unlock()
							c.navigateTo(bc.Path)
						}
					}
				}
			})

			if activeTab == tabTreemap {
				ui.Row(ctx).Gap(2).AlignItems(ui.Center).Width(180).Shrink(0).Children(func() {
					inp := field.Input(ctx.Key("treemap-filter"), &c.filterQuery, field.InputProps{
						Size:        theme.Small,
						Placeholder: "过滤 *.vhdx / >100M",
						Prefix:      lucide.Search(),
					}).Grow(1)
					if inp.Changed() {
						c.invalidate()
					}
					if strings.TrimSpace(c.filterQuery) != "" {
						if slimTextBtn(ctx.Key("filter-clear"), tk, "×", false, false).Clicked() {
							c.filterQuery = ""
							c.invalidate()
						}
					}
				})

				ui.Row(ctx).
					Height(26).
					Padding(0, 2).
					Gap(2).
					AlignItems(ui.Center).
					Radius(7).
					Background(tk.FillQuaternary).
					Border(1, tk.BorderSecondary).
					Shrink(0).
					Children(func() {
						if slimTextBtn(ctx.Key("detail-minus"), tk, "−", false, maxDepth <= minDetailLevel).Clicked() {
							c.adjustDetailLevel(-1)
						}
						ui.Text(ctx, fmt.Sprintf("L%d", maxDepth)).
							Font("monospace").FontFeatures("tnum").FontSize(11).FontWeight(600).
							TextColor(tk.TextSecondary).Padding(0, 3).Shrink(0).SingleLine()
						if slimTextBtn(ctx.Key("detail-plus"), tk, "+", false, maxDepth >= maxDetailLevel).Clicked() {
							c.adjustDetailLevel(1)
						}
					})
			}

			// Sleek 2-segment toggle: 空间图 | 缓存
			ui.Row(ctx).
				Height(26).
				Padding(2).
				Gap(2).
				AlignItems(ui.Center).
				Radius(7).
				Background(tk.FillQuaternary).
				Border(1, tk.BorderSecondary).
				Shrink(0).
				Children(func() {
					if segTabBtn(ctx.Key("tab-map"), tk, "空间图", activeTab == tabTreemap).Clicked() {
						c.mu.Lock()
						c.activeTab = tabTreemap
						c.confirmDelete = ""
						c.ctxMenu.open = false
						c.mu.Unlock()
						c.invalidate()
					}
					cacheTitle := "缓存"
					if reclaimable > 0 {
						cacheTitle = "缓存 " + formatBytesShort(reclaimable)
					}
					if segTabBtn(ctx.Key("tab-cache"), tk, cacheTitle, activeTab == tabDevCaches).Clicked() {
						c.mu.Lock()
						c.activeTab = tabDevCaches
						c.confirmDelete = ""
						c.ctxMenu.open = false
						c.mu.Unlock()
						c.invalidate()
					}
				})

			if scanning {
				if slimBtn(ctx.Key("btn-stop"), tk, lucide.Square(), "停止", true, false).Clicked() {
					c.stopScan()
				}
			} else {
				if slimBtn(ctx.Key("btn-refresh"), tk, lucide.RefreshCw(), "刷新", false, false).Clicked() {
					c.startScan(selectedRoot)
				}
			}

			optBtn := slimIconBtn(ctx.Key("btn-options"), tk, lucide.Settings(), c.optionsOpen)
			if optBtn.Clicked() {
				c.optionsOpen = !c.optionsOpen
				c.mu.Lock()
				c.ctxMenu.open = false
				c.mu.Unlock()
			}
			ui.PopoverBase(ctx, optBtn, &c.optionsOpen, func(panel ui.Element) {
				panel.AttachTo(optBtn, ui.AnchorBottomRight, ui.AnchorTopRight).Margin(4, 0, 0, 0)
				panel.Transition(motion.Toward(motion.Popup(), motion.Bottom))
				panel.AttachedOrigin().
					Width(236).
					Padding(6).
					Gap(2).
					Radius(10).
					Background(tk.BgElevated).
					Border(1, tk.Border).
					TextColor(tk.Text)
				tk.Elevate(panel, theme.BoxShadowSecondary)
				panel.Children(func() {
					if popoverToggleRow(ctx.Key("opt-free"), tk, "显示磁盘剩余空间", showFreeSpace).Clicked() {
						c.mu.Lock()
						c.showFreeSpace = !c.showFreeSpace
						c.mu.Unlock()
						c.invalidate()
					}
					if popoverToggleRow(ctx.Key("opt-cloud"), tk, "显示云端 0B 占位", showCloud).Clicked() {
						c.mu.Lock()
						c.showCloud = !c.showCloud
						c.mu.Unlock()
						c.invalidate()
					}
					if popoverToggleRow(ctx.Key("opt-logical"), tk, "按逻辑体积绘制", metric == dr.MetricLogical).Clicked() {
						c.mu.Lock()
						if c.metric == dr.MetricPhysical {
							c.metric = dr.MetricLogical
						} else {
							c.metric = dr.MetricPhysical
						}
						c.mu.Unlock()
						c.invalidate()
					}
					mygoui.DividerH(ctx)
					sparseLabel := "稀疏与云盘详情…"
					if res != nil && (res.SparseFiles > 0 || res.CloudOnlyFiles > 0) {
						sparseLabel = fmt.Sprintf("稀疏 (%d) 与云盘 (%d)…", res.SparseFiles, res.CloudOnlyFiles)
					}
					if ctxMenuRow(ctx.Key("opt-sparse"), tk, lucide.Layers(), sparseLabel, false, false).Clicked() {
						c.optionsOpen = false
						c.mu.Lock()
						c.activeTab = tabSparseCloud
						c.confirmDelete = ""
						c.mu.Unlock()
						c.invalidate()
					}
					if res != nil {
						mygoui.DividerH(ctx)
						ui.Text(ctx, fmt.Sprintf("扫描模式：%s", res.Mode.DisplayName())).
							FontSize(11).TextColor(tk.TextTertiary).Padding(4, 8).SingleLine()
					}
				})
			})
		})
}

func (c *controller) renderScanningPlaceholder(
	ctx *ui.Context,
	tk *theme.Tokens,
	selectedRoot string,
	scanning bool,
	progress dr.ScanProgress,
) {
	ui.Column(ctx).Grow(1).MinHeight(0).Center().Gap(12).AlignSelf(ui.Stretch).Children(func() {
		ui.Box(ctx).Width(56).Height(56).Radius(16).Background(tk.Primary.Alpha(0.1)).Center().Children(func() {
			ui.Icon(ctx, lucide.Radar()).Size(28, 28).TextColor(tk.Primary)
		})
		if scanning {
			ui.Text(ctx, fmt.Sprintf("正在分析 %s …", selectedRoot)).
				FontSize(14.5).FontWeight(600).TextColor(tk.Text).SingleLine()
			if progress.Files > 0 || progress.Dirs > 0 {
				ui.Text(ctx, fmt.Sprintf("已扫描 %d 文件 · %d 目录 · %s", progress.Files, progress.Dirs, formatBytesU64(progress.Bytes))).
					Font("monospace").FontFeatures("tnum").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
			}
		} else {
			ui.Text(ctx, "暂无扫描数据").FontSize(14).TextColor(tk.TextSecondary).SingleLine()
		}
	})
}

func (c *controller) renderDeleteConfirmBar(ctx *ui.Context, tk *theme.Tokens, root *dr.Node, confirmPath string) {
	node := dr.FindNodeByPath(root, confirmPath)
	name := filepath.Base(confirmPath)
	sizeStr := ""
	if node != nil {
		name = node.Name
		sizeStr = " (" + formatBytesU64(node.PhysicalBytes) + ")"
	}

	ui.Row(ctx.Key("del-confirm-overlay")).
		Absolute().
		Bottom(36).
		Left(0).
		Right(0).
		Justify(ui.Center).
		Children(func() {
			ui.Row(ctx).
				Padding(9, 16).
				Gap(10).
				AlignItems(ui.Center).
				Radius(12).
				Background(tk.BgElevated).
				Border(1, tk.ErrorBorder).
				Children(func() {
					ui.Icon(ctx, lucide.Trash2()).Size(15, 15).TextColor(tk.Error).Shrink(0)
					ui.Text(ctx, fmt.Sprintf("将 %s%s 移入回收站？", name, sizeStr)).
						FontSize(12.5).FontWeight(600).TextColor(tk.Text).SingleLine()
					if action.Button(ctx.Key("confirm-del-ok"), "确认移入回收站", action.ButtonProps{
						Variant: action.Primary,
						Size:    theme.Small,
					}).Clicked() {
						c.executeDelete(confirmPath)
					}
					if action.Button(ctx.Key("confirm-del-cancel"), "取消", action.ButtonProps{
						Variant: action.Default,
						Size:    theme.Small,
					}).Clicked() {
						c.cancelDelete()
					}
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

func (c *controller) renderDeletingProgressBar(ctx *ui.Context, tk *theme.Tokens, deleting map[string]deletingItem) {
	first, ok := firstDeletingItem(deleting)
	if !ok {
		return
	}
	elapsed := time.Since(first.startedAt).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	msg := fmt.Sprintf("正在将 %s (%s) 移入回收站… %.1fs", first.name, formatBytesU64(first.bytes), elapsed)
	if len(deleting) > 1 {
		msg = fmt.Sprintf("正在移入回收站 (%d 项，含 %s)… %.1fs", len(deleting), first.name, elapsed)
	}

	ui.Row(ctx.Key("del-progress-overlay")).
		Absolute().
		Bottom(36).
		Left(0).
		Right(0).
		Justify(ui.Center).
		Children(func() {
			pill := ui.Row(ctx).
				Padding(8, 16).
				Gap(8).
				AlignItems(ui.Center).
				Radius(12).
				Background(tk.BgElevated).
				Border(1, tk.WarningBorder)
			tk.Elevate(pill, theme.BoxShadowSecondary)
			pill.Children(func() {
				mygoui.PulseDot(ctx, "del-pill-dot", ui.Hex("#F59E0B"), true)
				ui.Text(ctx, msg).
					Font("monospace").FontFeatures("tnum").
					FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
			})
		})
}

// ---------------------------------------------------------------------------
// Modern GPU Bento Treemap Canvas with 60fps Critically-Damped Animations
// ---------------------------------------------------------------------------

func (c *controller) renderTreemapCanvas(
	ctx *ui.Context,
	tk *theme.Tokens,
	curNode *dr.Node,
	selectedPath string,
	hoveredPath string,
	hoveredRect *dr.NestedTreemapRect,
	hoverX float32,
	hoverY float32,
	hoverActive bool,
	metric dr.TreemapMetric,
	showCloud bool,
	freeBytes uint64,
	maxDepth int,
	expandedDepth map[string]int,
	filterQuery string,
	deleting map[string]deletingItem,
	menuOpen bool,
) {
	canvasBg := modernCanvasBg(tk.Dark)

	canvasBox := ui.Box(ctx.Key("treemap-canvas")).
		Grow(1).
		MinHeight(240).
		AlignSelf(ui.Stretch).
		Background(canvasBg).
		Clip()

	canvasBounds := canvasBox.Bounds()

	_, _, over := canvasBox.PointerPosition()
	if !over && hoverActive {
		c.mu.Lock()
		c.hoverActive = false
		c.hoveredPath = ""
		c.hoveredRect = nil
		c.mu.Unlock()
		hoverActive = false
		hoveredRect = nil
	}

	canvasBox.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputScroll:
			if ev.Mods&ui.Ctrl != 0 && ev.DY != 0 {
				if ev.DY < 0 {
					c.adjustDetailLevel(1)
				} else {
					c.adjustDetailLevel(-1)
				}
				return true
			}
			return false

		case ui.InputPointerMove:
			c.mu.Lock()
			hit := hitTestNestedRects(c.lastRects, ev.X, ev.Y)
			newPath := ""
			if hit != nil && hit.Node != nil {
				newPath = hit.Node.Path
			}
			movedEnough := math.Abs(float64(ev.X-c.hoverX)) >= 2 || math.Abs(float64(ev.Y-c.hoverY)) >= 2
			changed := !c.hoverActive || newPath != c.hoveredPath || (hit != nil && movedEnough)
			c.hoverX = ev.X
			c.hoverY = ev.Y
			c.hoverActive = true
			c.hoveredPath = newPath
			c.hoveredRect = hit
			if c.lastSingleExpandPath != "" {
				if math.Abs(float64(ev.X-c.lastSingleExpandX)) > 6 || math.Abs(float64(ev.Y-c.lastSingleExpandY)) > 6 {
					c.lastSingleExpandPath = ""
				}
			}
			c.mu.Unlock()
			if changed {
				c.invalidate()
			}
			return false

		case ui.InputPointerDown:
			c.mu.Lock()
			rectsCopy := c.lastRects
			orig := canvasBounds
			if orig.W <= 0 || orig.H <= 0 {
				orig = c.lastCanvasR
			}
			c.mu.Unlock()

			hit := hitTestNestedRects(rectsCopy, ev.X, ev.Y)

			if ev.Button == 1 {
				if hit == nil || hit.Node == nil || hit.IsFreeSpace || hit.Node.Synthetic {
					c.mu.Lock()
					c.ctxMenu.open = false
					c.mu.Unlock()
					c.invalidate()
					return true
				}
				wx := orig.X + ev.X
				wy := orig.Y + ev.Y
				c.mu.Lock()
				c.selectedPath = hit.Node.Path
				c.confirmDelete = ""
				c.optionsOpen = false
				c.ctxMenu = contextMenuState{
					open:      true,
					x:         wx,
					y:         wy,
					node:      hit.Node,
					collapsed: hit.Collapsed,
					expanded:  hit.Expanded,
				}
				c.mu.Unlock()
				c.invalidate()
				return true
			}

			if ev.Button == 0 {
				if hit == nil || hit.Node == nil {
					c.mu.Lock()
					c.ctxMenu.open = false
					c.mu.Unlock()
					return false
				}
				if hit.IsFreeSpace {
					c.mu.Lock()
					c.ctxMenu.open = false
					c.mu.Unlock()
					return true
				}

				if ev.Clicks >= 2 {
					c.mu.Lock()
					recentExpand := c.lastSingleExpandPath
					nearRecent := recentExpand != "" &&
						math.Abs(float64(ev.X-c.lastSingleExpandX)) <= 6 &&
						math.Abs(float64(ev.Y-c.lastSingleExpandY)) <= 6
					c.lastSingleExpandPath = ""
					c.ctxMenu.open = false
					c.mu.Unlock()

					if nearRecent {
						c.navigateTo(recentExpand)
						return true
					}
					if hit.Node.IsDir && !hit.Node.Synthetic {
						c.navigateTo(hit.Node.Path)
						return true
					}
					if !hit.Node.IsDir && !hit.Node.Synthetic {
						c.openFolder(hit.Node.Path)
						return true
					}
					return true
				}

				normPath := dr.NormalizePathLower(hit.Node.Path)
				c.mu.Lock()
				c.selectedPath = hit.Node.Path
				c.confirmDelete = ""
				c.ctxMenu.open = false
				c.lastSingleExpandPath = ""
				if hit.Collapsed && normPath != "" {
					if c.expandedDepth == nil {
						c.expandedDepth = make(map[string]int)
					}
					c.expandedDepth[normPath]++
					c.lastSingleExpandPath = hit.Node.Path
					c.lastSingleExpandX = ev.X
					c.lastSingleExpandY = ev.Y
				} else if hit.Expanded && hit.HeaderH > 0 && ev.Y <= hit.Y+hit.HeaderH && normPath != "" {
					if c.expandedDepth[normPath] > 0 {
						c.expandedDepth[normPath]--
						if c.expandedDepth[normPath] <= 0 {
							delete(c.expandedDepth, normPath)
						}
					}
				}
				c.mu.Unlock()
				c.invalidate()
				return true
			}
		}
		return false
	})

	normSel := dr.NormalizePathLower(selectedPath)
	isDark := tk.Dark
	hasFilter := filterQuery != ""

	canvasBox.Draw(func(p *ui.Painter, r ui.Rect) {
		const pad float32 = 8
		innerW := r.W - pad*2
		innerH := r.H - pad*2
		if innerW <= 4 || innerH <= 4 {
			return
		}

		opts := dr.NestedTreemapOptions{
			Metric:                metric,
			ShowCloudPlaceholders: showCloud,
			MaxDepth:              maxDepth,
			ExpandedDepth:         expandedDepth,
			FilterQuery:           filterQuery,
			FreeSpaceBytes:        freeBytes,
		}
		targetRects := dr.ComputeNestedTreemap(curNode, pad, pad, innerW, innerH, opts)

		hoveredKey := ""
		c.mu.Lock()
		c.lastCanvasR = r
		c.lastCanvasW = r.W
		c.lastCanvasH = r.H
		c.lastRects = targetRects
		if c.hoverActive {
			c.hoveredRect = hitTestNestedRects(targetRects, c.hoverX, c.hoverY)
			hoveredRect = c.hoveredRect
			if hoveredRect != nil {
				hoveredKey = rectAnimKey(*hoveredRect)
			}
		}
		rootKey := ""
		if curNode != nil {
			rootKey = dr.NormalizePathLower(curNode.Path)
		}
		drawList, exitingList, animating := c.anim.Step(p.Now(), rootKey, r.W, r.H, targetRects, hoveredKey)
		c.mu.Unlock()

		if animating {
			p.After(12 * time.Millisecond)
		}

		if len(drawList) == 0 && len(exitingList) == 0 {
			p.Text(r.X+18, r.Y+20, "当前目录无可显示的占用块", 12, tk.TextSecondary)
			return
		}

		// Paint all active tiles in painter order with smooth animated coordinates & alpha
		var hoveredDrawItem *animatedTile
		for i := range drawList {
			item := &drawList[i]
			tr := item.rect
			if item.w < 2 || item.h < 2 || tr.Node == nil || item.alpha <= 0.02 {
				continue
			}

			gap := tileGapForDepth(tr.Depth)
			cell := ui.Rect{
				X: r.X + item.x + gap,
				Y: r.Y + item.y + gap,
				W: item.w - gap*2,
				H: item.h - gap*2,
			}
			if cell.W < 1 || cell.H < 1 {
				continue
			}

			normNode := dr.NormalizePathLower(tr.Node.Path)
			isSelected := !tr.IsFreeSpace && !tr.Node.Synthetic && normNode != "" && normNode == normSel
			_, isTileDeleting := deleting[normNode]
			key := rectAnimKey(tr)
			if hoveredKey != "" && key == hoveredKey {
				hoveredDrawItem = item
			}

			vis := modernTileVisual(tr, isDark)
			dimmed := hasFilter && !tr.FilterMatched
			if isTileDeleting {
				pulse := float32(0.55 + 0.20*math.Sin(float64(p.Now().UnixNano())/1e9*5.0))
				vis.fill = vis.fill.Mix(ui.Hex("#F59E0B"), 0.14)
				vis.border = ui.Hex("#F59E0B").Alpha(pulse)
				a := item.alpha * pulse
				item.alpha = a
				p.After(24 * time.Millisecond)
			} else if dimmed {
				vis.fill = vis.fill.Mix(canvasBg, 0.72)
				vis.border = vis.border.Alpha(0.35)
				vis.text = vis.text.Alpha(0.35)
				vis.subText = vis.subText.Alpha(0.35)
				vis.accent = vis.accent.Alpha(0.35)
			} else if item.hoverBlend > 0.01 && !tr.Expanded {
				blendAmt := 0.10 * item.hoverBlend
				if isDark {
					vis.fill = vis.fill.Mix(ui.RGB(255, 255, 255), blendAmt)
				} else {
					vis.fill = vis.fill.Mix(vis.accent, blendAmt*0.7)
				}
			}

			a := item.alpha
			radius := tileRadiusForDepth(tr.Depth, cell)

			// Subtle Bento card drop shadow on top-level expanded cards in light mode
			if tr.Depth == 0 && tr.Expanded && !isDark && cell.W >= 40 && cell.H >= 40 {
				p.Shadow(cell, radius, 0, 1, 4, 0, ui.RGBA(15, 23, 42, 0.05*a))
			}

			p.Fill(cell, vis.fill.Alpha(a), radius)

			// Crisp left semantic accent bar on leaf semantic cards (Linear / Apple Storage touch)
			if vis.showAccentBar && !tr.Expanded && cell.W >= 44 && cell.H >= 24 {
				p.Clip(cell, radius, func() {
					p.Fill(ui.Rect{X: cell.X, Y: cell.Y, W: 3, H: cell.H}, vis.accent.Alpha(a), 0)
				})
			}

			// Border styling
			switch {
			case tr.Node.CloudOnly:
				p.StrokeDashed(cell, vis.border.Alpha(a), radius, 1.3)
			case hasFilter && tr.FilterMatched && !tr.Expanded:
				ring := ui.Hex("#F59E0B")
				if !isDark {
					ring = ui.Hex("#D97706")
				}
				p.Stroke(cell, ring.Alpha(a), radius, 1.8)
			case isSelected:
				selRing := ui.Hex("#2563EB")
				if isDark {
					selRing = ui.Hex("#60A5FA")
				}
				p.Stroke(cell, selRing.Alpha(a), radius, 1.8)
			default:
				p.Stroke(cell, vis.border.Alpha(a), radius, 1)
			}

			// Crisp typography
			if tr.Expanded && tr.HeaderH > 0 {
				drawModernFolderHeader(p, cell, tr, metric, vis, a)
			} else {
				drawModernLeafTile(p, cell, tr, metric, vis, a)
			}
		}

		// Paint smoothly fading exiting (deleted) tiles on top
		for _, ex := range exitingList {
			if ex.w < 2 || ex.h < 2 || ex.rect.Node == nil || ex.alpha <= 0.02 {
				continue
			}
			gap := tileGapForDepth(ex.rect.Depth)
			cell := ui.Rect{
				X: r.X + ex.x + gap,
				Y: r.Y + ex.y + gap,
				W: ex.w - gap*2,
				H: ex.h - gap*2,
			}
			if cell.W < 1 || cell.H < 1 {
				continue
			}
			vis := modernTileVisual(ex.rect, isDark)
			rad := tileRadiusForDepth(ex.rect.Depth, cell)
			p.Fill(cell, vis.fill.Alpha(ex.alpha*0.85), rad)
			p.Stroke(cell, vis.border.Alpha(ex.alpha*0.7), rad, 1)
		}

		// Smooth glowing hover ring + floating frosted tooltip on the exact deepest hovered tile
		if hoverActive && hoveredRect != nil && hoveredDrawItem != nil {
			gap := tileGapForDepth(hoveredRect.Depth)
			hr := ui.Rect{
				X: r.X + hoveredDrawItem.x + gap,
				Y: r.Y + hoveredDrawItem.y + gap,
				W: hoveredDrawItem.w - gap*2,
				H: hoveredDrawItem.h - gap*2,
			}
			if hr.W >= 2 && hr.H >= 2 {
				rad := tileRadiusForDepth(hoveredRect.Depth, hr)
				hovAlpha := hoveredDrawItem.hoverBlend
				if hovAlpha < 0.25 {
					hovAlpha = 0.25
				}
				hovStroke := ui.Hex("#2563EB").Alpha(hovAlpha)
				if isDark {
					hovStroke = ui.Hex("#60A5FA").Alpha(hovAlpha)
				}
				p.Stroke(hr, hovStroke, rad, 2)
			}

			if !menuOpen && hoveredRect.Node != nil {
				drawModernTooltip(p, r, hoverX, hoverY, hoveredRect, curNode, isDark)
			}
		}
	})
}

func tileGapForDepth(depth int) float32 {
	switch depth {
	case 0:
		return 3.0
	case 1:
		return 2.0
	default:
		return 1.5
	}
}

func tileRadiusForDepth(depth int, cell ui.Rect) float32 {
	if cell.W < 12 || cell.H < 12 {
		return 0
	}
	var r float32 = 4.5
	switch depth {
	case 0:
		r = 8.0
	case 1:
		r = 6.0
	}
	if cell.W < 28 || cell.H < 24 {
		r = min(r, 3.0)
	}
	return r
}

func drawModernFolderHeader(p *ui.Painter, cell ui.Rect, tr dr.NestedTreemapRect, metric dr.TreemapMetric, vis tileVisual, alpha float32) {
	if cell.W < 46 || tr.HeaderH < 14 {
		return
	}
	hdrRect := ui.Rect{X: cell.X, Y: cell.Y, W: cell.W, H: tr.HeaderH}
	p.Clip(hdrRect, 4, func() {
		// 6px semantic color dot on left
		dotX := cell.X + 8
		dotY := cell.Y + (tr.HeaderH-6)/2
		p.Fill(ui.Rect{X: dotX, Y: dotY, W: 6, H: 6}, vis.accent.Alpha(alpha), 3)

		sizeStr := formatNodeSizeForMetric(tr.Node, metric)
		sizeW, _ := p.MeasureText(cell.W, ui.Span{Text: sizeStr, Size: 10.5})

		nameX := dotX + 11
		nameText := tr.Node.Name
		if tr.Node.Protected {
			nameText = "🔒 " + nameText
		}

		// Right-align size when there is comfortable room; otherwise show name only
		availForName := cell.W - (nameX - cell.X) - 8
		showSize := cell.W >= 112 && availForName > sizeW+36
		if showSize {
			availForName -= sizeW + 10
		}
		maxChars := int(availForName / 6.8)
		if maxChars < 3 {
			maxChars = 3
		}
		p.Text(nameX, cell.Y+5, truncateRunes(nameText, maxChars), 11, vis.text.Alpha(alpha))

		if showSize {
			p.Text(cell.X+cell.W-sizeW-8, cell.Y+5.5, sizeStr, 10, vis.subText.Alpha(alpha))
		}
	})
}

func drawModernLeafTile(p *ui.Painter, cell ui.Rect, tr dr.NestedTreemapRect, metric dr.TreemapMetric, vis tileVisual, alpha float32) {
	if cell.W < 40 || cell.H < 20 {
		return
	}
	p.Clip(cell, 3, func() {
		padX := float32(8)
		if vis.showAccentBar {
			padX = 10
		}
		availW := cell.W - padX*2
		if availW < 18 {
			return
		}
		maxChars := int(availW / 6.8)
		if maxChars < 3 {
			maxChars = 3
		}

		nameLine := tr.Node.Name
		if tr.IsFreeSpace {
			nameLine = "可用空间"
		} else if tr.Node.Protected {
			nameLine = "🔒 " + nameLine
		}
		nameLine = truncateRunes(nameLine, maxChars)

		sizeLine := ""
		pillLabel := ""
		switch {
		case tr.IsFreeSpace:
			sizeLine = formatBytesU64(tr.Value)
		case tr.Node.CloudOnly:
			sizeLine = "逻辑 " + formatBytesU64(tr.Node.LogicalBytes)
			pillLabel = "云端 0B"
		case tr.Node.Sparse:
			sizeLine = formatBytesU64(tr.Node.PhysicalBytes)
			pillLabel = "稀疏 · 逻辑 " + formatBytesShort(tr.Node.LogicalBytes)
		case tr.Node.DevCacheCategory != "":
			sizeLine = formatNodeSizeForMetric(tr.Node, metric)
			pillLabel = "可清缓存"
		default:
			sizeLine = formatNodeSizeForMetric(tr.Node, metric)
		}

		showSize := cell.H >= 38 && sizeLine != ""
		showPill := cell.H >= 66 && cell.W >= 106 && pillLabel != ""

		// Spacious tiles use sleek top-left Bento typography; compact tiles use centered typography
		if cell.W >= 110 && cell.H >= 52 {
			y := cell.Y + 9
			// Subtle dot for collapsed folder tiles
			nameX := cell.X + padX
			if tr.Node.IsDir && !vis.showAccentBar {
				p.Fill(ui.Rect{X: nameX, Y: y + 4, W: 6, H: 6}, vis.accent.Alpha(alpha), 3)
				nameX += 10
				maxChars = max(3, int((cell.W-(nameX-cell.X)-8)/6.8))
				nameLine = truncateRunes(tr.Node.Name, maxChars)
				if tr.Node.Protected {
					nameLine = truncateRunes("🔒 "+tr.Node.Name, maxChars)
				}
			}
			p.Text(nameX, y, nameLine, 12, vis.text.Alpha(alpha))
			y += 18
			if showSize {
				p.Text(cell.X+padX, y, truncateRunes(sizeLine, maxChars+4), 11, vis.subText.Alpha(alpha))
				y += 20
			}
			if showPill {
				pillW, _ := p.MeasureText(availW, ui.Span{Text: pillLabel, Size: 9.5})
				pw := min(availW, pillW+12)
				pillR := ui.Rect{X: cell.X + padX, Y: y, W: pw, H: 18}
				p.Fill(pillR, vis.pillBg.Alpha(alpha), 9)
				p.Text(pillR.X+6, pillR.Y+3, truncateRunes(pillLabel, maxChars+2), 9.5, vis.pillText.Alpha(alpha))
			}
			return
		}

		// Compact centered layout
		lines := 1
		if showSize {
			lines = 2
		}
		const lineH float32 = 15
		totalH := float32(lines) * lineH
		startY := cell.Y + (cell.H-totalH)/2
		if startY < cell.Y+3 {
			startY = cell.Y + 3
		}
		drawCenteredText(p, cell, startY, nameLine, 11, vis.text.Alpha(alpha))
		if lines >= 2 {
			drawCenteredText(p, cell, startY+lineH, truncateRunes(sizeLine, maxChars+2), 10, vis.subText.Alpha(alpha))
		}
	})
}

func drawCenteredText(p *ui.Painter, cell ui.Rect, y float32, s string, fontSize float32, col ui.Color) {
	tw, _ := p.MeasureText(cell.W-6, ui.Span{Text: s, Size: fontSize, Color: col})
	x := cell.X + (cell.W-tw)/2
	if x < cell.X+4 {
		x = cell.X + 4
	}
	p.Text(x, y, s, fontSize, col)
}

func drawModernTooltip(p *ui.Painter, canvasR ui.Rect, localX, localY float32, tr *dr.NestedTreemapRect, cur *dr.Node, isDark bool) {
	n := tr.Node
	if n == nil {
		return
	}

	vis := modernTileVisual(*tr, isDark)
	title := n.Name
	if tr.IsFreeSpace {
		title = "可用空间"
	}
	var badges []string
	if n.DevCacheCategory != "" {
		badges = append(badges, "可清缓存")
	}
	if n.Sparse {
		badges = append(badges, "稀疏文件")
	}
	if n.CloudOnly {
		badges = append(badges, "云端 0B")
	}
	if n.Protected {
		badges = append(badges, "🔒 受保护")
	}
	if len(badges) > 0 {
		title = title + " · " + strings.Join(badges, " / ")
	}

	pathLine := n.Path
	if tr.IsFreeSpace && cur != nil {
		pathLine = cur.Path
	}

	var sizeLine string
	switch {
	case tr.IsFreeSpace:
		sizeLine = fmt.Sprintf("剩余空间 %s", formatBytesU64(tr.Value))
	case n.CloudOnly:
		sizeLine = fmt.Sprintf("本地 0 B · 云端 %s", formatBytesU64(n.LogicalBytes))
	case n.Sparse:
		saved := uint64(0)
		if n.LogicalBytes > n.PhysicalBytes {
			saved = n.LogicalBytes - n.PhysicalBytes
		}
		sizeLine = fmt.Sprintf("实占 %s · 逻辑 %s（省 %s）", formatBytesU64(n.PhysicalBytes), formatBytesU64(n.LogicalBytes), formatBytesU64(saved))
	default:
		sizeLine = fmt.Sprintf("实占 %s", formatBytesU64(n.PhysicalBytes))
		if n.LogicalBytes != n.PhysicalBytes && n.LogicalBytes > 0 {
			sizeLine += fmt.Sprintf(" · 逻辑 %s", formatBytesU64(n.LogicalBytes))
		}
		if n.IsDir {
			sizeLine += fmt.Sprintf(" · %d 项", n.FileCount)
		}
	}

	const tipW float32 = 308
	const tipH float32 = 66

	tx := canvasR.X + localX + 16
	ty := canvasR.Y + localY + 16
	if tx+tipW > canvasR.X+canvasR.W-8 {
		tx = canvasR.X + localX - tipW - 14
	}
	if ty+tipH > canvasR.Y+canvasR.H-8 {
		ty = canvasR.Y + localY - tipH - 14
	}
	if tx < canvasR.X+8 {
		tx = canvasR.X + 8
	}
	if ty < canvasR.Y+8 {
		ty = canvasR.Y + 8
	}

	tipRect := ui.Rect{X: tx, Y: ty, W: tipW, H: tipH}
	bg := ui.RGBA(255, 255, 255, 0.96)
	bdr := ui.Hex("#E2E8F0")
	fg := ui.Hex("#0F172A")
	sub := ui.Hex("#64748B")
	acc := ui.Hex("#2563EB")
	if isDark {
		bg = ui.RGBA(22, 27, 34, 0.96)
		bdr = ui.Hex("#30363D")
		fg = ui.Hex("#F0F6FC")
		sub = ui.Hex("#8B949E")
		acc = ui.Hex("#60A5FA")
	}

	p.Shadow(tipRect, 10, 0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.18))
	p.Fill(tipRect, bg, 10)
	p.Stroke(tipRect, bdr, 10, 1)

	p.Clip(tipRect, 10, func() {
		p.Fill(ui.Rect{X: tipRect.X + 12, Y: tipRect.Y + 13, W: 7, H: 7}, vis.accent, 3.5)
		p.Text(tipRect.X+24, tipRect.Y+9, truncateRunes(title, 36), 11.5, fg)
		if pathLine != "" {
			p.Text(tipRect.X+12, tipRect.Y+28, truncateRunes(pathLine, 44), 10, sub)
		}
		p.Text(tipRect.X+12, tipRect.Y+45, truncateRunes(sizeLine, 42), 11, acc)
	})
}

// ---------------------------------------------------------------------------
// Slim Bottom Status Bar
// ---------------------------------------------------------------------------

func (c *controller) renderSlimStatusBar(
	ctx *ui.Context,
	tk *theme.Tokens,
	res *dr.ScanResult,
	scanning bool,
	progress dr.ScanProgress,
	deleting map[string]deletingItem,
	sel *dr.Node,
	hov *dr.Node,
	metric dr.TreemapMetric,
) {
	left := ""
	displayNode := hov
	if displayNode == nil {
		displayNode = sel
	}
	if displayNode != nil && displayNode.Path != "" {
		sz := formatNodeSizeForMetric(displayNode, metric)
		if displayNode.Sparse {
			sz = fmt.Sprintf("实占 %s / 逻辑 %s", formatBytesU64(displayNode.PhysicalBytes), formatBytesU64(displayNode.LogicalBytes))
		}
		left = fmt.Sprintf("%s  ·  %s", displayNode.Path, sz)
	} else if scanning {
		left = fmt.Sprintf("正在分析 %s · 已发现 %d 文件 · %s · 实时渲染中…", progress.Root, progress.Files, formatBytesU64(progress.Bytes))
	} else if res != nil {
		left = res.Root
	}

	right := ""
	if firstDel, ok := firstDeletingItem(deleting); ok {
		elapsed := max(0.0, time.Since(firstDel.startedAt).Seconds())
		if len(deleting) > 1 {
			right = fmt.Sprintf("正在移入回收站 (%d 项) · %.1fs", len(deleting), elapsed)
		} else {
			right = fmt.Sprintf("正在移入回收站：%s · %.1fs", firstDel.name, elapsed)
		}
	} else if scanning {
		right = fmt.Sprintf("扫描中 · %d 文件 · %s · %.1fs", progress.Files, formatBytesU64(progress.Bytes), float64(progress.ElapsedMs)/1000.0)
	} else if res != nil {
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
		right = strings.Join(parts, " · ")
	}

	ui.Row(ctx).
		Height(26).
		Padding(0, 12).
		Gap(12).
		AlignItems(ui.Center).
		Background(tk.BgContainer).
		Shrink(0).
		Children(func() {
			ui.Text(ctx, mygoui.SingleLineText(left)).
				Font("monospace").FontSize(11).TextColor(tk.TextSecondary).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Text(ctx, right).
				Font("monospace").FontFeatures("tnum").FontSize(11).TextColor(tk.TextTertiary).
				Shrink(0).SingleLine()
		})
}

// ---------------------------------------------------------------------------
// Floating Right-Click Context Menu
// ---------------------------------------------------------------------------

func (c *controller) renderContextMenu(
	ctx *ui.Context,
	tk *theme.Tokens,
	menu contextMenuState,
	expandedDepth map[string]int,
) {
	node := menu.node
	if node == nil {
		return
	}

	backdrop := ui.Box(ctx.Key("ctx-menu-backdrop")).
		Absolute().
		Top(0).Left(0).Right(0).Bottom(0)
	backdrop.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown {
			c.mu.Lock()
			c.ctxMenu.open = false
			c.mu.Unlock()
			c.invalidate()
			return true
		}
		return false
	})

	const menuW float32 = 228
	menuH := float32(150)
	if node.IsDir {
		menuH = 204
	}

	c.mu.Lock()
	rootW := c.lastRootW
	rootH := c.lastRootH
	c.mu.Unlock()

	mx := menu.x
	my := menu.y
	if rootW > 0 && mx+menuW > rootW-8 {
		mx = rootW - menuW - 8
	}
	if rootH > 0 && my+menuH > rootH-8 {
		my = rootH - menuH - 8
	}
	if mx < 8 {
		mx = 8
	}
	if my < 8 {
		my = 8
	}

	normPath := dr.NormalizePathLower(node.Path)
	locallyExpanded := expandedDepth[normPath] > 0

	menuCard := ui.Column(ctx.Key("ctx-menu-card")).
		Absolute().
		Left(mx).
		Top(my).
		Width(menuW).
		Padding(6).
		Gap(2).
		Radius(10).
		Background(tk.BgElevated).
		Border(1, tk.Border)
	tk.Elevate(menuCard, theme.BoxShadowSecondary)
	menuCard.Children(func() {
		ui.Row(ctx).Padding(4, 8).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
			ui.Text(ctx, mygoui.SingleLineText(node.Name)).FontSize(11.5).FontWeight(700).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Text(ctx, formatBytesU64(node.PhysicalBytes)).Font("monospace").FontFeatures("tnum").FontSize(10.5).TextColor(tk.TextSecondary).Shrink(0).SingleLine()
		})
		mygoui.DividerH(ctx)

		if node.IsDir {
			if ctxMenuRow(ctx.Key("cm-zoom"), tk, lucide.FolderOpen(), "放大进入目录", false, false).Clicked() {
				c.navigateTo(node.Path)
			}
			if locallyExpanded {
				if ctxMenuRow(ctx.Key("cm-collapse"), tk, lucide.Folder(), "收起内部", false, false).Clicked() {
					c.collapseInPlace(node.Path)
				}
			} else if len(node.Children) > 0 {
				if ctxMenuRow(ctx.Key("cm-expand"), tk, lucide.Layers(), "展开内部", false, false).Clicked() {
					c.expandInPlace(node.Path)
				}
			}
		}

		if ctxMenuRow(ctx.Key("cm-reveal"), tk, lucide.FolderOpen(), "在资源管理器中打开", false, false).Clicked() {
			c.mu.Lock()
			c.ctxMenu.open = false
			c.mu.Unlock()
			c.openFolder(node.Path)
			c.invalidate()
		}
		if ctxMenuRow(ctx.Key("cm-copy"), tk, lucide.Copy(), "复制完整路径", false, false).Clicked() {
			c.mu.Lock()
			c.ctxMenu.open = false
			c.mu.Unlock()
			c.copyPath(node.Path)
			c.invalidate()
		}

		mygoui.DividerH(ctx)

		if node.Protected {
			ctxMenuRow(ctx.Key("cm-locked"), tk, lucide.Lock(), "🔒 受安全白名单保护", true, true)
		} else {
			if ctxMenuRow(ctx.Key("cm-delete"), tk, lucide.Trash2(), "移入回收站", false, true).Clicked() {
				c.requestDelete(node.Path)
			}
		}
	})
}

// ---------------------------------------------------------------------------
// Developer Cache Radar Tab
// ---------------------------------------------------------------------------

func (c *controller) renderDevCacheRadar(
	ctx *ui.Context,
	tk *theme.Tokens,
	res *dr.ScanResult,
	activeFilter cacheFilter,
	confirmDelete string,
	deleting map[string]deletingItem,
) {
	if res == nil {
		ui.Column(ctx).Grow(1).MinHeight(0).Center().AlignSelf(ui.Stretch).Children(func() {
			display.Empty(ctx, display.EmptyProps{
				Icon:  lucide.Sparkles(),
				Title: "扫描完成后将自动汇总可清理的开发者缓存",
			})
		})
		return
	}

	var totalReclaim uint64
	filtered := make([]dr.DevCacheEntry, 0, len(res.DevCaches))
	for _, dc := range res.DevCaches {
		if !dc.Protected && !dc.Deleted {
			totalReclaim += dc.PhysicalBytes
		}
		if matchesCacheFilter(dc.Category, activeFilter) {
			filtered = append(filtered, dc)
		}
	}

	protectedHighlights := collectProtectedHighlights(res.Tree)

	ui.Column(ctx).Padding(12, 16).Gap(10).Grow(1).MinHeight(0).AlignSelf(ui.Stretch).Children(func() {
		ui.Row(ctx).
			Padding(12, 16).
			Gap(12).
			AlignItems(ui.Center).
			Wrap().
			Radius(10).
			Background(tk.BgContainer).
			Border(1, tk.BorderSecondary).
			AlignSelf(ui.Stretch).
			Shrink(0).
			Children(func() {
				ui.Column(ctx).Gap(2).Grow(1).MinWidth(220).Children(func() {
					ui.Text(ctx, fmt.Sprintf("可一键释放开发者缓存：%s", formatBytesU64(totalReclaim))).
						FontSize(14).FontWeight(700).TextColor(tk.Text).SingleLine()
					sub := "全部移入回收站，安全白名单（Roaming\\uv、WinGet、config 等）已硬锁保护"
					if res.ReclaimedBytes > 0 {
						sub = fmt.Sprintf("已释放 %s · ", formatBytesU64(res.ReclaimedBytes)) + sub
					}
					ui.Text(ctx, sub).FontSize(11.5).TextColor(tk.TextSecondary).SingleLine().Ellipsis("…")
				})

				ui.Row(ctx).Gap(6).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
					c.renderCacheFilterChip(ctx, filterAll, "全部", activeFilter)
					c.renderCacheFilterChip(ctx, filterCargo, "Cargo", activeFilter)
					c.renderCacheFilterChip(ctx, filterNode, "node_modules", activeFilter)
					c.renderCacheFilterChip(ctx, filterUV, "uv 缓存", activeFilter)
					c.renderCacheFilterChip(ctx, filterBackup, "旧版备份", activeFilter)
					c.renderCacheFilterChip(ctx, filterOtherDev, "其他", activeFilter)
				})
			})

		ui.Column(ctx).
			Grow(1).
			MinHeight(0).
			Radius(10).
			Background(tk.BgContainer).
			Border(1, tk.BorderSecondary).
			AlignSelf(ui.Stretch).
			Clip().
			Children(func() {
				layout.ScrollArea(ctx, layout.ScrollAreaProps{}, func() {
					ui.Column(ctx).Padding(10, 12).Gap(8).AlignSelf(ui.Stretch).Children(func() {
						if len(filtered) == 0 {
							display.Empty(ctx, display.EmptyProps{
								Icon:  lucide.Sparkles(),
								Title: "当前分类下未发现可清理的开发者缓存",
							})
						} else {
							for _, dc := range filtered {
								c.renderDevCacheRow(ctx, tk, dc, confirmDelete, deleting)
							}
						}

						if len(protectedHighlights) > 0 {
							mygoui.DividerH(ctx)
							ui.Row(ctx).Gap(6).AlignItems(ui.Center).Padding(4, 2).Children(func() {
								ui.Icon(ctx, lucide.Shield()).Size(14, 14).TextColor(tk.Error).Shrink(0)
								ui.Text(ctx, "安全白名单锁定目录（已自动排除，禁止删除）").FontSize(12.5).FontWeight(600).TextColor(tk.Text).SingleLine()
							})
							for _, pn := range protectedHighlights {
								c.renderProtectedRow(ctx, tk, pn)
							}
						}
					})
				}).Grow(1).MinHeight(0).AlignSelf(ui.Stretch)
			})
	})
}

func (c *controller) renderCacheFilterChip(ctx *ui.Context, target cacheFilter, label string, active cacheFilter) {
	variant := action.Default
	if target == active {
		variant = action.Primary
	}
	if action.Button(ctx.Key("cf:"+string(target)), label, action.ButtonProps{
		Variant: variant,
		Size:    theme.Small,
	}).Clicked() {
		c.mu.Lock()
		c.catFilter = target
		c.mu.Unlock()
		c.invalidate()
	}
}

func (c *controller) renderDevCacheRow(
	ctx *ui.Context,
	tk *theme.Tokens,
	dc dr.DevCacheEntry,
	confirmDelete string,
	deleting map[string]deletingItem,
) {
	delItem, isDeleting := deleting[dr.NormalizePathLower(dc.Path)]

	rowBg := tk.BgContainerSecondary
	rowBdr := tk.BorderSecondary
	if isDeleting {
		rowBg = tk.WarningBg
		rowBdr = tk.WarningBorder
	}

	ui.Column(ctx.Key("dc:"+dc.Path)).
		Radius(8).
		Background(rowBg).
		Border(1, rowBdr).
		AlignSelf(ui.Stretch).
		Clip().
		Children(func() {
			ui.Row(ctx).
				Padding(10, 12).
				Gap(10).
				AlignItems(ui.Center).
				AlignSelf(ui.Stretch).
				Children(func() {
					ui.Column(ctx).Gap(3).Grow(1).MinWidth(200).Children(func() {
						ui.Row(ctx).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(ctx, mygoui.SingleLineText(dc.Name)).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine()
							display.Tag(ctx, dc.Label, display.TagProps{
								Color: display.TagWarning,
								Size:  theme.Small,
							})
							if dc.Protected {
								display.Tag(ctx, "受安全白名单保护", display.TagProps{
									Color: display.TagRed,
									Size:  theme.Small,
									Icon:  lucide.Lock(),
								})
							}
							if dc.Deleted {
								display.Tag(ctx, "已移入回收站", display.TagProps{
									Color: display.TagSuccess,
									Size:  theme.Small,
								})
							}
						})
						ui.Text(ctx, mygoui.SingleLineText(dc.Path)).Font("monospace").FontSize(11).TextColor(tk.TextSecondary).SingleLine().Ellipsis("…")
					})

					ui.Column(ctx).Gap(2).AlignItems(ui.End).Width(104).Shrink(0).Children(func() {
						ui.Text(ctx, formatBytesU64(dc.PhysicalBytes)).Font("monospace").FontFeatures("tnum").FontSize(13).FontWeight(700).TextColor(tk.Text).SingleLine()
						ui.Text(ctx, fmt.Sprintf("%d 文件", dc.FileCount)).FontSize(11).TextColor(tk.TextSecondary).SingleLine()
					})

					ui.Row(ctx).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
						if isDeleting {
							elapsed := max(0.0, time.Since(delItem.startedAt).Seconds())
							ui.Row(ctx).
								Padding(4, 10).
								Gap(6).
								AlignItems(ui.Center).
								Radius(6).
								Background(tk.BgContainer).
								Border(1, tk.WarningBorder).
								Shrink(0).
								Children(func() {
									mygoui.PulseDot(ctx, "dc-del:"+dc.Path, ui.Hex("#F59E0B"), true)
									ui.Text(ctx, fmt.Sprintf("正在移入回收站… %.1fs", elapsed)).
										Font("monospace").FontFeatures("tnum").
										FontSize(11.5).FontWeight(600).TextColor(tk.WarningText).SingleLine()
								})
							return
						}

						if action.Button(ctx.Key("open:"+dc.Path), "打开", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Clicked() {
							c.openFolder(dc.Path)
						}
						if dc.Protected {
							display.Tag(ctx, "禁止删除", display.TagProps{
								Color: display.TagRed,
								Size:  theme.Small,
								Icon:  lucide.ShieldAlert(),
							})
						} else if !dc.Deleted {
							if confirmDelete == dc.Path {
								if action.Button(ctx.Key("confirm:"+dc.Path), "确认移入回收站", action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Clicked() {
									c.executeDelete(dc.Path)
								}
								if action.Button(ctx.Key("cancel:"+dc.Path), "取消", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Clicked() {
									c.cancelDelete()
								}
							} else {
								if action.Button(ctx.Key("del:"+dc.Path), "移入回收站", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Clicked() {
									c.requestDelete(dc.Path)
								}
							}
						}
					})
				})

			if isDeleting {
				mygoui.ShimmerBar(ctx, "dc-row-shimmer:"+dc.Path, true, ui.Hex("#F59E0B"))
			}
		})
}

func (c *controller) renderProtectedRow(ctx *ui.Context, tk *theme.Tokens, pn *dr.Node) {
	ui.Row(ctx.Key("prot:"+pn.Path)).
		Padding(8, 12).
		Gap(10).
		AlignItems(ui.Center).
		Radius(8).
		Background(tk.ErrorBg).
		Border(1, tk.ErrorBorder).
		AlignSelf(ui.Stretch).
		Children(func() {
			ui.Icon(ctx, lucide.ShieldAlert()).Size(15, 15).TextColor(tk.Error).Shrink(0)
			ui.Column(ctx).Gap(2).Grow(1).MinWidth(180).Children(func() {
				ui.Row(ctx).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(ctx, mygoui.SingleLineText(pn.Name)).FontSize(12.5).FontWeight(600).TextColor(tk.Text).SingleLine()
					display.Tag(ctx, "受安全白名单保护", display.TagProps{
						Color: display.TagRed,
						Size:  theme.Small,
						Icon:  lucide.Lock(),
					})
				})
				ui.Text(ctx, fmt.Sprintf("%s · %s", pn.Path, pn.ProtectedReason)).Font("monospace").FontSize(11).TextColor(tk.TextSecondary).SingleLine().Ellipsis("…")
			})
			ui.Text(ctx, formatBytesU64(pn.PhysicalBytes)).Font("monospace").FontFeatures("tnum").FontSize(12).TextColor(tk.TextSecondary).Shrink(0).SingleLine()
			display.Tag(ctx, "已锁定", display.TagProps{
				Color: display.TagRed,
				Size:  theme.Small,
				Icon:  lucide.Lock(),
			})
		})
}

// ---------------------------------------------------------------------------
// Sparse & Cloud Inspector (Accessed via ⚙ Options Popover)
// ---------------------------------------------------------------------------

func (c *controller) renderSparseCloudPanel(ctx *ui.Context, tk *theme.Tokens, res *dr.ScanResult) {
	if res == nil {
		ui.Column(ctx).Grow(1).MinHeight(0).Center().AlignSelf(ui.Stretch).Children(func() {
			display.Empty(ctx, display.EmptyProps{
				Icon:  lucide.Cloud(),
				Title: "完成扫描后可查看稀疏文件真实体积与云盘占位详情",
			})
		})
		return
	}

	cloudNodes := collectCloudNodes(res.Tree)

	ui.Column(ctx).Padding(12, 16).Gap(10).Grow(1).MinHeight(0).AlignSelf(ui.Stretch).Children(func() {
		ui.Row(ctx).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
			if slimBtn(ctx.Key("back-to-map"), tk, lucide.ChevronLeft(), "返回空间图", false, false).Clicked() {
				c.mu.Lock()
				c.activeTab = tabTreemap
				c.mu.Unlock()
				c.invalidate()
			}
			ui.Text(ctx, "稀疏文件真实体积与云盘占位详情").FontSize(13.5).FontWeight(600).TextColor(tk.Text).SingleLine()
		})

		ui.Row(ctx).Gap(10).Grow(1).MinHeight(0).AlignSelf(ui.Stretch).Children(func() {
			ui.Column(ctx).
				Grow(1).
				Basis(0).
				MinHeight(0).
				Radius(10).
				Background(tk.BgContainer).
				Border(1, tk.BorderSecondary).
				Clip().
				Children(func() {
					ui.Row(ctx).Padding(10, 14).Gap(8).AlignItems(ui.Center).Background(tk.BgContainerSecondary).Shrink(0).Children(func() {
						ui.Icon(ctx, lucide.Layers()).Size(15, 15).TextColor(ui.Hex("#6366F1")).Shrink(0)
						ui.Text(ctx, fmt.Sprintf("稀疏 / 虚拟磁盘文件（%d 项 · 共省 %s）", res.SparseFiles, formatBytesU64(res.SparseSaved))).
							FontSize(13).FontWeight(600).TextColor(tk.Text).Grow(1).SingleLine().Ellipsis("…")
					})
					mygoui.DividerH(ctx)
					layout.ScrollArea(ctx, layout.ScrollAreaProps{}, func() {
						ui.Column(ctx).Padding(10, 12).Gap(8).AlignSelf(ui.Stretch).Children(func() {
							if len(res.LargestSparse) == 0 {
								display.Empty(ctx, display.EmptyProps{
									Icon:  lucide.Layers(),
									Title: "未发现稀疏或虚拟磁盘文件",
								})
								return
							}
							for _, sp := range res.LargestSparse {
								ui.Column(ctx.Key("sp:"+sp.Path)).
									Padding(9, 11).
									Gap(4).
									Radius(8).
									Background(tk.BgContainerSecondary).
									Border(1, tk.BorderSecondary).
									AlignSelf(ui.Stretch).
									Children(func() {
										ui.Row(ctx).Gap(8).AlignItems(ui.Center).Children(func() {
											ui.Text(ctx, sp.Name).FontSize(12.5).FontWeight(600).TextColor(tk.Text).Grow(1).SingleLine().Ellipsis("…")
											display.Tag(ctx, "实占 "+formatBytesU64(sp.PhysicalBytes), display.TagProps{
												Color: display.TagColor("#6366f1"),
												Size:  theme.Small,
											})
											display.Tag(ctx, "逻辑 "+formatBytesU64(sp.LogicalBytes), display.TagProps{
												Size: theme.Small,
											})
										})
										ui.Text(ctx, sp.Path).Font("monospace").FontSize(11).TextColor(tk.TextSecondary).SingleLine().Ellipsis("…")
										ui.Text(ctx, fmt.Sprintf("稀疏节省空间：%s", formatBytesU64(sp.SavedBytes))).FontSize(11.5).TextColor(tk.Success).SingleLine()
									})
							}
						})
					}).Grow(1).MinHeight(0).AlignSelf(ui.Stretch)
				})

			ui.Column(ctx).
				Grow(1).
				Basis(0).
				MinHeight(0).
				Radius(10).
				Background(tk.BgContainer).
				Border(1, tk.BorderSecondary).
				Clip().
				Children(func() {
					ui.Row(ctx).Padding(10, 14).Gap(8).AlignItems(ui.Center).Background(tk.BgContainerSecondary).Shrink(0).Children(func() {
						ui.Icon(ctx, lucide.Cloud()).Size(15, 15).TextColor(ui.Hex("#06B6D4")).Shrink(0)
						ui.Text(ctx, fmt.Sprintf("云盘绝对免疫详情（%d 占位 · 零触发下载）", res.CloudOnlyFiles)).
							FontSize(13).FontWeight(600).TextColor(tk.Text).Grow(1).SingleLine().Ellipsis("…")
					})
					mygoui.DividerH(ctx)
					layout.ScrollArea(ctx, layout.ScrollAreaProps{}, func() {
						ui.Column(ctx).Padding(10, 12).Gap(8).AlignSelf(ui.Stretch).Children(func() {
							ui.Column(ctx).
								Padding(10, 12).
								Gap(4).
								Radius(8).
								Background(tk.FillQuaternary).
								AlignSelf(ui.Stretch).
								Children(func() {
									ui.Text(ctx, "仅读取目录元数据属性，绝不打开或读取云盘占位文件内容。").
										FontSize(12).TextColor(tk.TextSecondary)
									ui.Text(ctx, fmt.Sprintf("已免疫 %d 个云端文件，本地物理占用记为 0 B（省去 %s 误统计）。", res.CloudOnlyFiles, formatBytesU64(res.CloudLogicalSaved))).
										FontSize(12).FontWeight(600).TextColor(tk.Text)
								})

							if len(cloudNodes) == 0 {
								display.Empty(ctx, display.EmptyProps{
									Icon:  lucide.Cloud(),
									Title: "未发现纯云端占位文件",
								})
								return
							}
							for _, cn := range cloudNodes {
								ui.Row(ctx.Key("cl:"+cn.Path)).
									Padding(8, 10).
									Gap(8).
									AlignItems(ui.Center).
									Radius(8).
									Background(tk.BgContainerSecondary).
									Border(1, tk.BorderSecondary).
									AlignSelf(ui.Stretch).
									Children(func() {
										ui.Column(ctx).Gap(2).Grow(1).MinWidth(0).Children(func() {
											ui.Text(ctx, cn.Name).FontSize(12.5).FontWeight(600).TextColor(tk.Text).SingleLine().Ellipsis("…")
											ui.Text(ctx, cn.Path).Font("monospace").FontSize(11).TextColor(tk.TextSecondary).SingleLine().Ellipsis("…")
										})
										display.Tag(ctx, "本地 0 B · 云端 "+formatBytesU64(cn.LogicalBytes), display.TagProps{
											Color: display.TagInfo,
											Size:  theme.Small,
										})
									})
							}
						})
					}).Grow(1).MinHeight(0).AlignSelf(ui.Stretch)
				})
		})
	})
}

// ---------------------------------------------------------------------------
// Crisp Minimal Toolbar & Popover Micro-Components
// ---------------------------------------------------------------------------

func slimBtn(ctx *ui.Context, tk *theme.Tokens, icon *ui.SVG, label string, danger bool, disabled bool) ui.Element {
	el := ui.Row(ctx).
		Height(26).
		Padding(0, 8).
		Gap(5).
		Radius(7).
		AlignItems(ui.Center).
		Shrink(0)

	fg := tk.Text
	iconCol := tk.TextSecondary
	if danger {
		fg = tk.Error
		iconCol = tk.Error
	}
	if disabled {
		fg = tk.TextTertiary
		iconCol = tk.TextTertiary
	} else {
		el.Cursor(ui.CursorPointer)
		if el.Hovered() {
			if danger {
				el.Background(tk.ErrorBg)
			} else {
				el.Background(tk.FillTertiary)
			}
		}
	}

	el.Children(func() {
		if icon != nil {
			ui.Icon(ctx, icon).Size(13, 13).TextColor(iconCol).Shrink(0)
		}
		ui.Text(ctx, label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
	})
	return el
}

func slimIconBtn(ctx *ui.Context, tk *theme.Tokens, icon *ui.SVG, active bool) ui.Element {
	el := ui.Row(ctx).
		Width(26).
		Height(26).
		Radius(7).
		Center().
		Shrink(0).
		Cursor(ui.CursorPointer)

	fg := tk.TextSecondary
	if active {
		el.Background(tk.FillSecondary)
		fg = tk.Primary
	} else if el.Hovered() {
		el.Background(tk.FillTertiary)
		fg = tk.Text
	}
	el.Children(func() {
		ui.Icon(ctx, icon).Size(14, 14).TextColor(fg)
	})
	return el
}

func slimTextBtn(ctx *ui.Context, tk *theme.Tokens, label string, active bool, disabled bool) ui.Element {
	el := ui.Row(ctx).
		Height(22).
		Padding(0, 6).
		Radius(5).
		Center().
		Shrink(0)

	fg := tk.Text
	if disabled {
		fg = tk.TextQuaternary
	} else {
		el.Cursor(ui.CursorPointer)
		if active {
			el.Background(tk.BgContainer)
		} else if el.Hovered() {
			el.Background(tk.FillTertiary)
		}
	}
	el.Children(func() {
		ui.Text(ctx, label).FontSize(12).FontWeight(600).TextColor(fg).SingleLine()
	})
	return el
}

func slimCrumbBtn(ctx *ui.Context, tk *theme.Tokens, label string, current bool) ui.Element {
	el := ui.Row(ctx).
		Height(24).
		Padding(0, 6).
		Radius(6).
		AlignItems(ui.Center).
		Shrink(0).
		Cursor(ui.CursorPointer)

	fg := tk.TextSecondary
	weight := 500
	if current {
		fg = tk.Text
		weight = 700
	}
	if el.Hovered() {
		el.Background(tk.FillTertiary)
		fg = tk.Text
	}
	el.Children(func() {
		ui.Text(ctx, label).FontSize(12.5).FontWeight(weight).TextColor(fg).SingleLine()
	})
	return el
}

func segTabBtn(ctx *ui.Context, tk *theme.Tokens, label string, active bool) ui.Element {
	el := ui.Row(ctx).
		Height(22).
		Padding(0, 9).
		Radius(5).
		AlignItems(ui.Center).
		Shrink(0).
		Cursor(ui.CursorPointer)

	fg := tk.TextSecondary
	weight := 500
	if active {
		el.Background(tk.BgContainer)
		fg = tk.Text
		weight = 600
	} else if el.Hovered() {
		fg = tk.Text
	}
	el.Children(func() {
		ui.Text(ctx, label).FontSize(11.5).FontWeight(weight).TextColor(fg).SingleLine()
	})
	return el
}

func popoverToggleRow(ctx *ui.Context, tk *theme.Tokens, label string, checked bool) ui.Element {
	row := ui.Row(ctx).
		Height(28).
		Padding(0, 8).
		Gap(8).
		Radius(6).
		AlignItems(ui.Center).
		AlignSelf(ui.Stretch).
		Cursor(ui.CursorPointer)

	if row.Hovered() {
		row.Background(tk.FillTertiary)
	}
	row.Children(func() {
		ui.Box(ctx).Width(14).Height(14).Center().Shrink(0).Children(func() {
			if checked {
				ui.Icon(ctx, lucide.Check()).Size(13, 13).TextColor(tk.Primary)
			}
		})
		ui.Text(ctx, label).FontSize(12).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()
	})
	return row
}

func ctxMenuRow(ctx *ui.Context, tk *theme.Tokens, icon *ui.SVG, label string, disabled bool, danger bool) ui.Element {
	row := ui.Row(ctx).
		Height(28).
		Padding(0, 8).
		Gap(8).
		Radius(6).
		AlignItems(ui.Center).
		AlignSelf(ui.Stretch)

	if !disabled {
		row.Cursor(ui.CursorPointer)
		if row.Hovered() {
			if danger {
				row.Background(tk.ErrorBg)
			} else {
				row.Background(tk.FillTertiary)
			}
		}
	}

	fg := tk.Text
	iconCol := tk.TextSecondary
	if danger {
		fg = tk.Error
		iconCol = tk.Error
	}
	if disabled {
		fg = tk.TextTertiary
		iconCol = tk.Error
	}

	row.Children(func() {
		if icon != nil {
			ui.Icon(ctx, icon).Size(13, 13).TextColor(iconCol).Shrink(0)
		}
		ui.Text(ctx, label).FontSize(12).TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
	})
	return row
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
		if n == nil || len(out) >= 100 {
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
