package imageviewerui

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"fancun/assets"
	"fancun/internal/imageviewer"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/glass"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Deps configures external host callbacks and optional initial image paths for the viewer.
type Deps struct {
	InitialPaths   []string
	OpenURL        func(string) error
	CopyImage      func(image.Image) error
	OpenFileDialog func(parent *mygo.Window, multiple bool) ([]string, error)
	SaveFileDialog func(parent *mygo.Window, defaultPath string) (string, error)
	OnTitleChange  func(string)
	TrashItem      func(string) error
	RevealItem     func(string) error
}

// WindowOptions returns the standard macOS/Windows-aware custom-titlebar window configuration
// for Fancun Image Viewer.
func WindowOptions(title string, content mygo.Content) mygo.WindowOptions {
	if strings.TrimSpace(title) == "" {
		title = "Fancun 看图"
	}
	opts := mygo.WindowOptions{
		Title:             title,
		Content:           content,
		TitleBarStyle:     mygo.TitleBarHidden,
		TitleBarHeight:    34,
		HideWindowButtons: true,
		Width:             1120,
		Height:            760,
		MinWidth:          520,
		MinHeight:         380,
	}
	if runtime.GOOS == "darwin" {
		opts.TitleBarStyle = mygo.TitleBarHiddenInset
		opts.TitleBarHeight = 36
		opts.HideWindowButtons = false
	}
	return opts
}

// NewView builds the native GPU Image Viewer view matching Fancun's tool window contract.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	ctrl := NewController(deps)
	content = ui.View(ctrl.Render)
	bindWindow = ctrl.BindWindow
	refresh = ctrl.Refresh
	cleanup = ctrl.Cleanup
	return content, bindWindow, refresh, cleanup
}

// Controller drives the Image Viewer state, async preloader, Liquid Glass HUD,
// annotations (rect/ellipse/arrow/mosaic/blur + undo/redo), EXIF info, trash, and curtain compare.
type Controller struct {
	deps Deps

	mu        sync.Mutex
	sigMu     sync.Mutex
	uiCtx     *ui.Context
	win       *mygo.Window
	stop      bool
	maximized bool
	current   *imageviewer.DecodedImage
	compareB  *imageviewer.DecodedImage
	loadErr   string
	loadSeq   uint64

	nav    *imageviewer.Navigator
	cache  *imageviewer.PreloadCache
	thumbs *imageviewer.ThumbnailCache

	// Bottom filmstrip thumbnail navigation bar
	showThumbnails bool
	thumbScroll    *ui.ScrollState
	thumbStripRect ui.Rect
	thumbStripEl   ui.Element

	// GPU pixel-release & periodic OS memory return tracking
	renderedCurrentSeq uint64
	releasedCurrentSeq uint64
	lastGCHint         time.Time

	// Viewport transform (UI thread)
	fitMode   bool
	zoom      float32
	panX      float32
	panY      float32
	rotateDeg int
	flipH     bool
	flipV     bool

	// Smooth 60fps viewport animation state (UI thread)
	animZoom   float32
	animPanX   float32
	animPanY   float32
	animRotDeg float32
	animSeq    uint64
	animInit   bool
	frameLoop  *ui.FrameLoop
	viewportEl ui.Element

	// Window & theme state
	alwaysOnTop  bool
	darkTheme    bool
	settingsOpen bool
	infoOpen     bool
	assocStatus  imageviewer.ShellIntegrationStatus
	assocLoaded  bool

	// Dual-image curtain compare
	compareMode     bool
	compareSplit    float32
	draggingDivider bool

	// Lightweight vector & mosaic/blur annotations
	annotateMode bool
	activeTool   imageviewer.AnnotationTool
	activeColor  color.RGBA
	activeStroke float32
	annotations  imageviewer.AnnotationStack
	draftAnn     *imageviewer.Annotation

	// Animated GIF / APNG state
	gifFrameIdx int
	gifLastTick time.Time

	// Canvas pointer tracking
	canvasRect    ui.Rect
	panning       bool
	panStartX     float32
	panStartY     float32
	panOriginX    float32
	panOriginY    float32
	hoverX        float32
	hoverY        float32
	canvasHovered bool

	// Retained reactive signals
	darkThemeSig      *ui.Signal[bool]
	maximizedSig      *ui.Signal[bool]
	alwaysOnTopSig    *ui.Signal[bool]
	settingsOpenSig   *ui.Signal[bool]
	infoOpenSig       *ui.Signal[bool]
	assocStatusSig    *ui.Signal[imageviewer.ShellIntegrationStatus]
	currentSig        *ui.Signal[*imageviewer.DecodedImage]
	loadingSig        *ui.Signal[bool]
	loadErrSig        *ui.Signal[string]
	siblingsSig       *ui.Signal[[]string]
	activeIdxSig      *ui.Signal[int]
	zoomPctSig        *ui.Signal[int]
	fitModeSig        *ui.Signal[bool]
	flipHSig          *ui.Signal[bool]
	flipVSig          *ui.Signal[bool]
	showThumbnailsSig *ui.Signal[bool]
	thumbTickSig      *ui.Signal[uint64]
	annotateModeSig   *ui.Signal[bool]
	activeToolSig     *ui.Signal[imageviewer.AnnotationTool]
	activeColorSig    *ui.Signal[color.RGBA]
	activeStrokeSig   *ui.Signal[float32]
	annCountSig       *ui.Signal[int]
	redoCountSig      *ui.Signal[int]
	compareModeSig    *ui.Signal[bool]
	dragOverSig       *ui.Signal[bool]
	canvasCursorSig   *ui.Signal[s.CursorShape]

	toasts mygoui.ToastQueue
}

// NewController creates a viewer controller and immediately starts loading any InitialPaths.
func NewController(deps Deps) *Controller {
	c := &Controller{
		deps:              deps,
		nav:               imageviewer.NewNavigator(),
		cache:             imageviewer.NewPreloadCache(imageviewer.DefaultPreloadCapacity, imageviewer.DecodeFile),
		showThumbnails:    true,
		thumbScroll:       ui.NewScrollState(),
		fitMode:           true,
		zoom:              1.0,
		darkTheme:         true,
		compareSplit:      0.5,
		activeTool:        imageviewer.ToolArrow,
		activeColor:       imageviewer.PaletteColors[0],
		activeStroke:      4,
		darkThemeSig:      ui.NewSignal(true),
		maximizedSig:      ui.NewSignal(false),
		alwaysOnTopSig:    ui.NewSignal(false),
		settingsOpenSig:   ui.NewSignal(false),
		infoOpenSig:       ui.NewSignal(false),
		assocStatusSig:    ui.NewSignalFunc(imageviewer.ShellIntegrationStatus{}, nil),
		currentSig:        ui.NewSignalFunc[*imageviewer.DecodedImage](nil, nil),
		loadingSig:        ui.NewSignal(false),
		loadErrSig:        ui.NewSignal(""),
		siblingsSig:       ui.NewSignalFunc([]string(nil), nil),
		activeIdxSig:      ui.NewSignal(-1),
		zoomPctSig:        ui.NewSignal(100),
		fitModeSig:        ui.NewSignal(true),
		flipHSig:          ui.NewSignal(false),
		flipVSig:          ui.NewSignal(false),
		showThumbnailsSig: ui.NewSignal(true),
		thumbTickSig:      ui.NewSignal(uint64(0)),
		annotateModeSig:   ui.NewSignal(false),
		activeToolSig:     ui.NewSignal(imageviewer.ToolArrow),
		activeColorSig:    ui.NewSignal(imageviewer.PaletteColors[0]),
		activeStrokeSig:   ui.NewSignal(float32(4)),
		annCountSig:       ui.NewSignal(0),
		redoCountSig:      ui.NewSignal(0),
		compareModeSig:    ui.NewSignal(false),
		dragOverSig:       ui.NewSignal(false),
		canvasCursorSig:   ui.NewSignal(s.CursorDefault),
	}
	c.thumbs = imageviewer.NewThumbnailCache(
		imageviewer.DefaultThumbnailCapacity,
		imageviewer.DefaultThumbnailMaxSide,
		imageviewer.DefaultThumbnailWorkers,
		c.onThumbnailReady,
	)
	if len(deps.InitialPaths) > 0 {
		c.OpenPaths(deps.InitialPaths)
	}
	return c
}

func (c *Controller) onThumbnailReady() {
	c.runOnUI(func() {
		c.thumbTickSig.Update(func(v uint64) uint64 { return v + 1 })
	})
}

func (c *Controller) runOnUI(fn func()) {
	c.sigMu.Lock()
	ctx := c.uiCtx
	if ctx == nil {
		c.mu.Lock()
		stopped := c.stop
		c.mu.Unlock()
		if !stopped {
			fn()
		}
		c.sigMu.Unlock()
		return
	}
	c.sigMu.Unlock()
	ctx.Post(func() {
		c.mu.Lock()
		stopped := c.stop
		c.mu.Unlock()
		if stopped {
			return
		}
		fn()
	})
}

func (c *Controller) repaintCanvas() {
	if c.viewportEl.Valid() {
		c.viewportEl.Repaint()
	}
}

func (c *Controller) startFrameLoop() {
	if c.frameLoop != nil && !c.frameLoop.Running() {
		c.frameLoop.Start()
	}
}

// BindWindow attaches a mygo.Window to handle maximize state, always-on-top, and OS file drops.
func (c *Controller) BindWindow(w *mygo.Window) {
	c.mu.Lock()
	if !c.stop {
		c.win = w
	}
	onTop := c.alwaysOnTop
	c.mu.Unlock()

	if w != nil {
		c.setMaximized(w.IsMaximized())
		w.OnMaximize(func() { c.setMaximized(true) })
		w.OnUnmaximize(func() { c.setMaximized(false) })
		w.OnFileDrop(func(e *mygo.FileDropEvent) {
			if e != nil && len(e.Paths) > 0 {
				c.HandleDroppedFiles(e.Paths)
			}
		})
		if onTop {
			w.SetAlwaysOnTop(true)
		}
	}
	c.updateWindowTitle()
}

// Refresh forces a repaint of the viewer canvas and window.
func (c *Controller) Refresh() {
	c.runOnUI(func() {
		c.repaintCanvas()
	})
	mygoui.Invalidate(c.currentWindow())
}

// Cleanup releases cached bitmaps and stops background preloads.
func (c *Controller) Cleanup() {
	c.mu.Lock()
	c.stop = true
	c.win = nil
	c.current = nil
	c.compareB = nil
	c.mu.Unlock()
	if c.frameLoop != nil {
		c.frameLoop.Stop()
	}
	if c.thumbs != nil {
		c.thumbs.Close()
	}
	if c.cache != nil {
		c.cache.Close()
	}
}

func (c *Controller) currentWindow() *mygo.Window {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.win
}

func (c *Controller) currentImage() *imageviewer.DecodedImage {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}

func (c *Controller) compareImage() *imageviewer.DecodedImage {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.compareB
}

func (c *Controller) setMaximized(v bool) {
	c.mu.Lock()
	changed := c.maximized != v
	c.maximized = v
	c.mu.Unlock()
	if changed {
		c.runOnUI(func() { c.maximizedSig.Set(v) })
	}
}

func (c *Controller) isMaximized() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.maximized
}

// OpenPaths opens 1 image in standard view mode or 2+ images directly in Dual-Image Curtain Compare mode.
func (c *Controller) OpenPaths(paths []string) {
	valid := filterValidPaths(paths)
	if len(valid) == 0 {
		return
	}
	if len(valid) >= 2 {
		c.openComparePair(valid[0], valid[1])
		return
	}
	c.openSinglePath(valid[0], false)
}

// HandleDroppedFiles processes OS drag-and-drop paths:
//   - 2+ images: immediately opens Dual-Image Curtain Compare mode (A vs B)
//   - 1 image while already in Compare mode with Image A loaded: sets Image B
//   - 1 image otherwise: opens as the primary image and preloads siblings
func (c *Controller) HandleDroppedFiles(paths []string) {
	valid := filterValidPaths(paths)
	if len(valid) == 0 {
		c.toasts.Warning(c.currentWindow(), "未检测到支持的图片文件")
		return
	}
	if len(valid) >= 2 {
		c.openComparePair(valid[0], valid[1])
		c.toasts.Info(c.currentWindow(), "已进入双图卷帘对比模式")
		return
	}
	if c.compareMode && c.currentImage() != nil {
		c.loadCompareImageB(valid[0])
		c.toasts.Info(c.currentWindow(), "已载入对比图 B："+filepath.Base(valid[0]))
		return
	}
	c.openSinglePath(valid[0], false)
}

func filterValidPaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(strings.Trim(p, `"`))
		if p == "" {
			continue
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			if imageviewer.IsSupportedImage(p) || len(paths) == 1 {
				out = append(out, filepath.Clean(p))
			}
		}
	}
	return out
}

func (c *Controller) openSinglePath(path string, keepCompare bool) {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if cleaned == "" {
		return
	}
	_, idx, _, _ := c.nav.Open(cleaned)
	siblings, activeIdx := c.nav.Siblings()
	c.cache.Pin(cleaned)

	// Fast 0ms path if already cached.
	if cached, hit := c.cache.Peek(cleaned); hit && cached != nil {
		c.commitLoadedImage(cached, nil, siblings, activeIdx, keepCompare, 0)
		return
	}

	// Cache miss: decode asynchronously so the UI thread NEVER stalls!
	c.mu.Lock()
	c.loadSeq++
	seq := c.loadSeq
	if !keepCompare {
		c.compareMode = false
		c.compareB = nil
	}
	c.mu.Unlock()

	c.runOnUI(func() {
		c.loadingSig.Set(true)
		c.loadErrSig.Set("")
		c.siblingsSig.Set(siblings)
		c.activeIdxSig.Set(activeIdx)
		if !keepCompare {
			c.compareModeSig.Set(false)
		}
	})

	go func() {
		img, err := c.cache.Get(cleaned)
		c.mu.Lock()
		stale := c.stop || c.loadSeq != seq
		c.mu.Unlock()
		if stale {
			return
		}
		c.commitLoadedImage(img, err, siblings, idx, keepCompare, seq)
	}()
}

func (c *Controller) commitLoadedImage(
	img *imageviewer.DecodedImage,
	err error,
	siblings []string,
	idx int,
	keepCompare bool,
	expectedSeq uint64,
) {
	c.runOnUI(func() {
		c.mu.Lock()
		if c.stop || (expectedSeq != 0 && c.loadSeq != expectedSeq) {
			c.mu.Unlock()
			return
		}
		prev := c.current
		if expectedSeq == 0 {
			c.loadSeq++
		}
		if err != nil {
			c.loadErr = err.Error()
		} else {
			c.current = img
			c.loadErr = ""
		}
		if !keepCompare {
			c.compareMode = false
			c.compareB = nil
		}
		loadErr := c.loadErr
		cur := c.current
		c.mu.Unlock()

		if prev != nil && prev != img {
			prev.DropPixelated()
			prev.DropRawRGBA()
		}

		c.resetViewportForNewImageOnUI()
		c.loadingSig.Set(false)
		c.loadErrSig.Set(loadErr)
		c.currentSig.Set(cur)
		c.siblingsSig.Set(siblings)
		c.activeIdxSig.Set(idx)
		if !keepCompare {
			c.compareModeSig.Set(false)
		}
		c.ensureActiveThumbVisible(siblings, idx)
		c.syncZoomBadgeOnUI()
		c.syncCanvasCursor()

		if err == nil && len(siblings) > 1 && idx >= 0 {
			c.cache.PreloadAround(siblings, idx)
		}
		c.maybeFreeOSMemory()
		c.updateWindowTitle()
		c.repaintCanvas()
		if cur != nil && cur.IsAnimated() {
			c.startFrameLoop()
		}
	})
}

func (c *Controller) openComparePair(pathA, pathB string) {
	c.openSinglePath(pathA, true)
	c.loadCompareImageB(pathB)
	c.runOnUI(func() {
		c.annotateMode = false
		c.draftAnn = nil
		c.compareMode = true
		c.compareSplit = 0.5
		c.annotateModeSig.Set(false)
		c.compareModeSig.Set(true)
		c.syncCanvasCursor()
		c.updateWindowTitle()
		c.repaintCanvas()
	})
}

func (c *Controller) loadCompareImageB(pathB string) {
	cleaned := filepath.Clean(strings.TrimSpace(pathB))
	if cleaned == "" {
		return
	}
	if cached, hit := c.cache.Peek(cleaned); hit && cached != nil {
		c.mu.Lock()
		c.compareB = cached
		c.mu.Unlock()
		c.Refresh()
		return
	}
	go func() {
		imgB, err := c.cache.Get(cleaned)
		c.mu.Lock()
		stopped := c.stop
		c.mu.Unlock()
		if stopped {
			return
		}
		if err != nil {
			c.toasts.Error(c.currentWindow(), "无法载入对比图 B："+err.Error())
			return
		}
		c.mu.Lock()
		c.compareB = imgB
		c.mu.Unlock()
		c.Refresh()
	}()
}

func (c *Controller) stepSibling(delta int) {
	nextPath, idx, total, ok := c.nav.Step(delta)
	if !ok || total <= 1 {
		return
	}
	c.loadSiblingAt(nextPath, idx)
}

func (c *Controller) jumpToIndex(targetIdx int) {
	nextPath, idx, total, ok := c.nav.SetIndex(targetIdx)
	if !ok || total == 0 {
		return
	}
	if cur := c.currentImage(); cur != nil && cur.Path == nextPath {
		siblings, _ := c.nav.Siblings()
		c.runOnUI(func() {
			c.ensureActiveThumbVisible(siblings, idx)
		})
		return
	}
	c.loadSiblingAt(nextPath, idx)
}

func (c *Controller) loadSiblingAt(nextPath string, idx int) {
	siblings, _ := c.nav.Siblings()
	c.cache.Pin(nextPath)

	// 0ms preloaded cache hit
	if cached, hit := c.cache.Peek(nextPath); hit && cached != nil {
		c.commitLoadedImage(cached, nil, siblings, idx, true, 0)
		return
	}

	// Cache miss: decode asynchronously off the UI thread!
	c.mu.Lock()
	c.loadSeq++
	seq := c.loadSeq
	c.mu.Unlock()

	c.runOnUI(func() {
		c.loadingSig.Set(true)
		c.activeIdxSig.Set(idx)
		c.ensureActiveThumbVisible(siblings, idx)
	})

	go func() {
		img, err := c.cache.Get(nextPath)
		c.mu.Lock()
		stale := c.stop || c.loadSeq != seq
		c.mu.Unlock()
		if stale {
			return
		}
		c.commitLoadedImage(img, err, siblings, idx, true, seq)
	}()
}

func (c *Controller) maybeFreeOSMemory() {
	if c.cache == nil {
		return
	}
	evicted := c.cache.TakeEvictedBytes()
	if evicted < 16<<20 {
		return
	}
	now := time.Now()
	if !c.lastGCHint.IsZero() && now.Sub(c.lastGCHint) < time.Second {
		return
	}
	c.lastGCHint = now
	go debug.FreeOSMemory()
}

func (c *Controller) toggleThumbnails() {
	c.showThumbnails = !c.showThumbnails
	show := c.showThumbnails
	c.runOnUI(func() {
		c.showThumbnailsSig.Set(show)
		if show {
			siblings, idx := c.nav.Siblings()
			c.ensureActiveThumbVisible(siblings, idx)
		}
	})
}

func (c *Controller) resetViewportForNewImageOnUI() {
	c.fitMode = true
	c.zoom = 1.0
	c.panX = 0
	c.panY = 0
	c.rotateDeg = 0
	c.flipH = false
	c.flipV = false
	c.annotations.Clear()
	c.draftAnn = nil
	c.gifFrameIdx = 0
	c.gifLastTick = time.Time{}
	c.animInit = false
	c.fitModeSig.Set(true)
	c.flipHSig.Set(false)
	c.flipVSig.Set(false)
	c.syncAnnotationSignalsOnUI()
}

func (c *Controller) syncZoomBadgeOnUI() {
	img := c.currentImage()
	pct := 100
	if img != nil {
		pct = int(math.Round(float64(c.effectiveZoom(c.canvasRect, img)) * 100))
	}
	c.zoomPctSig.Set(pct)
	c.fitModeSig.Set(c.fitMode)
}

func (c *Controller) syncAnnotationSignalsOnUI() {
	c.annCountSig.Set(c.annotations.Len())
	c.redoCountSig.Set(c.annotations.RedoLen())
}

func (c *Controller) toggleFitOrActual() {
	if c.currentImage() == nil {
		return
	}
	if c.fitMode {
		c.fitMode = false
		c.zoom = 1.0
		c.panX = 0
		c.panY = 0
	} else {
		c.fitMode = true
		c.panX = 0
		c.panY = 0
	}
	c.syncZoomBadgeOnUI()
	c.startFrameLoop()
	c.repaintCanvas()
}

func (c *Controller) setFitMode() {
	c.fitMode = true
	c.panX = 0
	c.panY = 0
	c.syncZoomBadgeOnUI()
	c.startFrameLoop()
	c.repaintCanvas()
}

func (c *Controller) zoomByStep(factor float32) {
	if c.currentImage() == nil {
		return
	}
	cx := c.canvasRect.W * 0.5
	cy := c.canvasRect.H * 0.5
	c.zoomAroundCanvasLocal(factor, cx, cy)
}

func (c *Controller) rotateBy(deg int) {
	if c.currentImage() == nil {
		return
	}
	c.rotateDeg = (((c.rotateDeg + deg) % 360) + 360) % 360
	c.syncZoomBadgeOnUI()
	c.startFrameLoop()
	c.repaintCanvas()
}

func (c *Controller) toggleFlipH() {
	if c.currentImage() == nil {
		return
	}
	c.flipH = !c.flipH
	c.flipHSig.Set(c.flipH)
	c.repaintCanvas()
}

func (c *Controller) toggleFlipV() {
	if c.currentImage() == nil {
		return
	}
	c.flipV = !c.flipV
	c.flipVSig.Set(c.flipV)
	c.repaintCanvas()
}

// ToggleAlwaysOnTop toggles window always-on-top state and notifies the native window.
func (c *Controller) ToggleAlwaysOnTop() {
	c.alwaysOnTop = !c.alwaysOnTop
	onTop := c.alwaysOnTop
	if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
		win.SetAlwaysOnTop(onTop)
	}
	c.runOnUI(func() { c.alwaysOnTopSig.Set(onTop) })
	if onTop {
		c.toasts.Info(c.currentWindow(), "窗口已置顶")
	} else {
		c.toasts.Info(c.currentWindow(), "已取消置顶")
	}
}

func (c *Controller) toggleTheme() {
	c.darkTheme = !c.darkTheme
	dark := c.darkTheme
	c.runOnUI(func() {
		c.darkThemeSig.Set(dark)
		c.sigMu.Lock()
		ctx := c.uiCtx
		c.sigMu.Unlock()
		applyViewerThemeToContext(ctx, dark)
		c.repaintCanvas()
	})
}

func (c *Controller) toggleAnnotateMode() {
	if c.currentImage() == nil {
		c.toasts.Warning(c.currentWindow(), "请先打开图片后再标注")
		return
	}
	c.annotateMode = !c.annotateMode
	if c.annotateMode {
		c.compareMode = false
		if c.activeTool == imageviewer.ToolNone {
			c.activeTool = imageviewer.ToolArrow
		}
		c.compareModeSig.Set(false)
		c.activeToolSig.Set(c.activeTool)
	} else {
		c.draftAnn = nil
	}
	c.annotateModeSig.Set(c.annotateMode)
	c.syncCanvasCursor()
	c.repaintCanvas()
}

func (c *Controller) toggleCompareMode() {
	if c.currentImage() == nil {
		c.toasts.Warning(c.currentWindow(), "请先打开图片后再进入对比模式")
		return
	}
	c.compareMode = !c.compareMode
	if c.compareMode {
		c.annotateMode = false
		c.draftAnn = nil
		c.annotateModeSig.Set(false)
		if c.compareSplit <= 0.05 || c.compareSplit >= 0.95 {
			c.compareSplit = 0.5
		}
		if c.compareImage() == nil {
			siblings, idx := c.nav.Siblings()
			if len(siblings) > 1 && idx >= 0 {
				nextIdx := (idx + 1) % len(siblings)
				if siblings[nextIdx] != c.currentImage().Path {
					c.loadCompareImageB(siblings[nextIdx])
				}
			}
		}
	}
	c.compareModeSig.Set(c.compareMode)
	c.syncCanvasCursor()
	c.repaintCanvas()
}

func (c *Controller) undoAnnotation() {
	if c.annotations.Undo() {
		c.syncAnnotationSignalsOnUI()
		c.toasts.Info(c.currentWindow(), "已撤销上一步标注")
		c.repaintCanvas()
	}
}

func (c *Controller) redoAnnotation() {
	if c.annotations.Redo() {
		c.syncAnnotationSignalsOnUI()
		c.toasts.Info(c.currentWindow(), "已重做标注")
		c.repaintCanvas()
	}
}

func (c *Controller) clearAnnotations() {
	if c.annotations.Len() > 0 {
		c.annotations.Clear()
		c.syncAnnotationSignalsOnUI()
		c.repaintCanvas()
	}
}

func (c *Controller) compositeCurrentImage() *image.RGBA {
	img := c.currentImage()
	if img == nil {
		return nil
	}
	var raw *image.RGBA
	if img.IsSVG && img.SVG != nil {
		w := max(1, img.Width)
		h := max(1, img.Height)
		raw = img.SVG.Image(w, h, nil)
	} else {
		var err error
		raw, err = img.EnsureRawRGBA()
		if err != nil {
			return nil
		}
	}
	if raw == nil {
		return nil
	}
	out := imageviewer.RenderAnnotated(raw, c.annotations.Clone())
	if c.hasTransform() {
		out = imageviewer.TransformImage(out, c.rotateDeg, c.flipH, c.flipV)
	}
	return out
}

func (c *Controller) copyCurrentImage() {
	out := c.compositeCurrentImage()
	if out == nil {
		c.toasts.Warning(c.currentWindow(), "当前图片暂不支持像素复制")
		return
	}
	copyFn := c.deps.CopyImage
	if copyFn == nil {
		copyFn = imageviewer.CopyImageToClipboard
	}
	if err := copyFn(out); err != nil {
		c.toasts.Error(c.currentWindow(), "复制失败："+err.Error())
		return
	}
	if c.annotations.Len() > 0 {
		c.toasts.Success(c.currentWindow(), "已复制标注图片到剪贴板")
	} else {
		c.toasts.Success(c.currentWindow(), "已复制图片到剪贴板")
	}
}

func (c *Controller) revealCurrentInFolder() {
	img := c.currentImage()
	if img == nil || strings.TrimSpace(img.Path) == "" {
		return
	}
	path := img.Path
	if c.deps.RevealItem != nil {
		if err := c.deps.RevealItem(path); err != nil {
			c.toasts.Error(c.currentWindow(), "打开所在目录失败："+err.Error())
		}
		return
	}
	go func() {
		if err := mygo.Shell.RevealItem(path); err != nil {
			mygo.Shell.ShowItemInFolder(path)
		}
	}()
}

// deleteCurrentToTrash moves the current image to the OS trash, evicts it from caches,
// removes it from the folder navigator, and advances smoothly to the next sibling.
func (c *Controller) deleteCurrentToTrash() {
	img := c.currentImage()
	if img == nil || strings.TrimSpace(img.Path) == "" {
		return
	}
	target := img.Path
	base := filepath.Base(target)

	trashFn := c.deps.TrashItem
	if trashFn == nil {
		trashFn = mygo.Shell.TrashItem
	}
	if err := trashFn(target); err != nil {
		c.toasts.Error(c.currentWindow(), "移至回收站失败："+err.Error())
		return
	}

	c.cache.Evict(target)
	if c.thumbs != nil {
		c.thumbs.Evict(target)
	}
	nextPath, nextIdx, _, hasNext := c.nav.Remove(target)
	c.toasts.Success(c.currentWindow(), "已移至回收站："+base)

	if hasNext && nextPath != "" {
		c.loadSiblingAt(nextPath, nextIdx)
		return
	}

	// No remaining images in folder: clear to empty state cleanly.
	c.mu.Lock()
	c.loadSeq++
	c.current = nil
	c.compareB = nil
	c.compareMode = false
	c.annotateMode = false
	c.loadErr = ""
	c.mu.Unlock()
	c.runOnUI(func() {
		c.resetViewportForNewImageOnUI()
		c.currentSig.Set(nil)
		c.siblingsSig.Set(nil)
		c.activeIdxSig.Set(-1)
		c.compareModeSig.Set(false)
		c.annotateModeSig.Set(false)
		c.infoOpenSig.Set(false)
		c.syncCanvasCursor()
		c.updateWindowTitle()
		c.repaintCanvas()
	})
}

func (c *Controller) openFileDialog(forCompareB bool) {
	go func() {
		var paths []string
		var err error
		if c.deps.OpenFileDialog != nil {
			paths, err = c.deps.OpenFileDialog(c.currentWindow(), !forCompareB)
		} else {
			title := "打开图片"
			if forCompareB {
				title = "选择对比图片 B"
			}
			paths, err = mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:   c.currentWindow(),
				Title:    title,
				Multiple: !forCompareB,
				Filters: []mygo.FileFilter{
					{
						Name:       "图片文件",
						Extensions: []string{"png", "jpg", "jpeg", "webp", "avif", "heic", "heif", "gif", "svg", "bmp", "ico", "tif", "tiff", "jfif"},
					},
				},
			})
		}
		if err != nil || len(paths) == 0 {
			return
		}
		if forCompareB {
			c.loadCompareImageB(paths[0])
			c.runOnUI(func() {
				c.compareMode = true
				c.compareModeSig.Set(true)
				c.repaintCanvas()
			})
			return
		}
		c.OpenPaths(paths)
	}()
}

func (c *Controller) saveCopyDialog() {
	out := c.compositeCurrentImage()
	if out == nil {
		c.toasts.Warning(c.currentWindow(), "当前图片暂不支持保存副本")
		return
	}
	img := c.currentImage()
	defaultName := "image_copy.png"
	if img != nil && img.Path != "" {
		ext := filepath.Ext(img.Path)
		stem := strings.TrimSuffix(filepath.Base(img.Path), ext)
		outExt := ".png"
		if strings.EqualFold(ext, ".jpg") || strings.EqualFold(ext, ".jpeg") {
			outExt = ".jpg"
		}
		suffix := "_copy" + outExt
		if c.annotations.Len() > 0 {
			suffix = "_annotated" + outExt
		}
		defaultName = filepath.Join(filepath.Dir(img.Path), stem+suffix)
	}

	go func() {
		var dest string
		var err error
		if c.deps.SaveFileDialog != nil {
			dest, err = c.deps.SaveFileDialog(c.currentWindow(), defaultName)
		} else {
			dest, err = mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:      c.currentWindow(),
				Title:       "保存图片副本",
				DefaultPath: defaultName,
				Filters: []mygo.FileFilter{
					{Name: "PNG 图片", Extensions: []string{"png"}},
					{Name: "JPEG 图片", Extensions: []string{"jpg", "jpeg"}},
				},
			})
		}
		if err != nil || strings.TrimSpace(dest) == "" {
			return
		}
		ext := strings.ToLower(filepath.Ext(dest))
		var encoded []byte
		var encErr error
		switch ext {
		case ".jpg", ".jpeg":
			encoded, encErr = imageviewer.EncodeJPEG(out, 92)
		case ".png":
			encoded, encErr = imageviewer.EncodePNG(out)
		default:
			dest += ".png"
			encoded, encErr = imageviewer.EncodePNG(out)
		}
		if encErr != nil {
			c.toasts.Error(c.currentWindow(), "编码失败："+encErr.Error())
			return
		}
		if writeErr := os.WriteFile(dest, encoded, 0o644); writeErr != nil {
			c.toasts.Error(c.currentWindow(), "保存失败："+writeErr.Error())
			return
		}
		c.toasts.Success(c.currentWindow(), "已保存副本："+filepath.Base(dest))
	}()
}

func (c *Controller) windowTitleText() string {
	img := c.currentImage()
	if img == nil {
		return "Fancun 看图"
	}
	name := filepath.Base(img.Path)
	if name == "" || name == "." {
		name = "图片"
	}
	return name + " - Fancun 看图"
}

func (c *Controller) updateWindowTitle() {
	title := c.windowTitleText()
	if c.deps.OnTitleChange != nil {
		c.deps.OnTitleChange(title)
	}
	if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
		win.SetTitle(title)
	}
}

func (c *Controller) refreshShellAssocStatus() {
	st := imageviewer.QueryShellIntegration()
	c.assocStatus = st
	c.assocLoaded = true
	c.runOnUI(func() { c.assocStatusSig.Set(st) })
}

func (c *Controller) openExternalURL(u string) {
	if c.deps.OpenURL != nil {
		_ = c.deps.OpenURL(u)
		return
	}
	go func() { _ = mygo.Shell.OpenExternal(u) }()
}

func (c *Controller) buildViewportContextMenu(m *ui.Menu) {
	img := c.currentImage()
	hasImg := img != nil

	m.Item("打开图片...").Shortcut(ui.Cmd, ui.KeyO).OnClick(func() {
		c.openFileDialog(false)
	})
	m.Separator()

	m.Item("复制图片").Shortcut(ui.Cmd, ui.KeyC).Disabled(!hasImg).OnClick(c.copyCurrentImage)
	m.Item("另存为 PNG / JPEG...").Shortcut(ui.Cmd, ui.KeyS).Disabled(!hasImg).OnClick(c.saveCopyDialog)
	m.Item("在文件夹中显示").Disabled(!hasImg || strings.TrimSpace(img.Path) == "").OnClick(c.revealCurrentInFolder)
	m.Item("图片信息 / EXIF").Shortcut(0, ui.KeyI).Disabled(!hasImg).OnClick(func() {
		c.infoOpen = !c.infoOpen
		c.infoOpenSig.Set(c.infoOpen)
	})

	m.Separator()
	m.Submenu("缩放", func(sub *ui.Menu) {
		sub.Item("适应窗口").Shortcut(0, ui.Key0).Disabled(!hasImg).OnClick(c.setFitMode)
		sub.Item("原始像素 (1:1)").Shortcut(0, ui.Key1).Disabled(!hasImg).OnClick(c.toggleFitOrActual)
		sub.Item("放大").Shortcut(ui.Cmd, ui.KeyEqual).Disabled(!hasImg).OnClick(func() { c.zoomByStep(1.25) })
		sub.Item("缩小").Shortcut(ui.Cmd, ui.KeyMinus).Disabled(!hasImg).OnClick(func() { c.zoomByStep(0.8) })
	})
	m.Submenu("旋转与翻转", func(sub *ui.Menu) {
		sub.Item("顺时针旋转 90°").Shortcut(0, ui.KeyR).Disabled(!hasImg).OnClick(func() { c.rotateBy(90) })
		sub.Item("逆时针旋转 90°").Shortcut(ui.Shift, ui.KeyR).Disabled(!hasImg).OnClick(func() { c.rotateBy(-90) })
		sub.Item("水平翻转").Checked(c.flipH).Disabled(!hasImg).OnClick(c.toggleFlipH)
		sub.Item("垂直翻转").Checked(c.flipV).Disabled(!hasImg).OnClick(c.toggleFlipV)
	})

	m.Separator()
	m.Item("标注模式").Checked(c.annotateMode).Shortcut(0, ui.KeyA).Disabled(!hasImg).OnClick(c.toggleAnnotateMode)
	m.Item("双图对比").Checked(c.compareMode).Shortcut(0, ui.KeyC).Disabled(!hasImg).OnClick(c.toggleCompareMode)
	m.Item("窗口置顶").Checked(c.alwaysOnTop).Shortcut(0, ui.KeyT).OnClick(c.ToggleAlwaysOnTop)

	m.Separator()
	m.Item("移至回收站").Shortcut(0, ui.KeyDelete).Danger().Disabled(!hasImg || strings.TrimSpace(img.Path) == "").OnClick(c.deleteCurrentToTrash)
}

func (c *Controller) registerShortcuts() {
	ui.Shortcut(ui.Cmd, ui.KeyO, func() { c.openFileDialog(false) })
	ui.Shortcut(ui.Cmd, ui.KeyS, c.saveCopyDialog)
	ui.Shortcut(ui.Cmd, ui.KeyC, c.copyCurrentImage)
	ui.Shortcut(ui.Cmd, ui.KeyZ, c.undoAnnotation)
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyZ, c.redoAnnotation)
	ui.Shortcut(ui.Cmd, ui.KeyY, c.redoAnnotation)
	ui.Shortcut(ui.Cmd, ui.KeyEqual, func() { c.zoomByStep(1.25) })
	ui.Shortcut(ui.Cmd, ui.KeyMinus, func() { c.zoomByStep(0.8) })
	ui.Shortcut(ui.Cmd, ui.KeyBackspace, c.deleteCurrentToTrash)

	ui.Shortcut(0, ui.KeyDelete, c.deleteCurrentToTrash)
	ui.Shortcut(0, ui.KeyLeft, func() { c.stepSibling(-1) })
	ui.Shortcut(0, ui.KeyBackspace, func() { c.stepSibling(-1) })
	ui.Shortcut(0, ui.KeyRight, func() { c.stepSibling(1) })
	ui.Shortcut(0, ui.KeySpace, func() { c.stepSibling(1) })
	ui.Shortcut(0, ui.Key1, c.toggleFitOrActual)
	ui.Shortcut(0, ui.Key0, c.setFitMode)
	ui.Shortcut(0, ui.KeyEqual, func() { c.zoomByStep(1.25) })
	ui.Shortcut(0, ui.KeyMinus, func() { c.zoomByStep(0.8) })
	ui.Shortcut(ui.Shift, ui.KeyR, func() { c.rotateBy(-90) })
	ui.Shortcut(0, ui.KeyR, func() { c.rotateBy(90) })
	ui.Shortcut(0, ui.KeyT, c.ToggleAlwaysOnTop)
	ui.Shortcut(0, ui.KeyB, c.toggleThumbnails)
	ui.Shortcut(0, ui.KeyA, c.toggleAnnotateMode)
	ui.Shortcut(0, ui.KeyC, c.toggleCompareMode)
	ui.Shortcut(0, ui.KeyI, func() {
		if c.currentImage() == nil {
			return
		}
		c.infoOpen = !c.infoOpen
		c.infoOpenSig.Set(c.infoOpen)
	})
	ui.Shortcut(0, ui.KeyEscape, func() {
		switch {
		case c.infoOpen:
			c.infoOpen = false
			c.infoOpenSig.Set(false)
		case c.settingsOpen:
			c.settingsOpen = false
			c.settingsOpenSig.Set(false)
		case c.annotateMode:
			c.annotateMode = false
			c.draftAnn = nil
			c.annotateModeSig.Set(false)
			c.syncCanvasCursor()
			c.repaintCanvas()
		case c.compareMode:
			c.compareMode = false
			c.compareModeSig.Set(false)
			c.syncCanvasCursor()
			c.repaintCanvas()
		}
	})
}

// Render mounts the retained mygo 1.0 Image Viewer view (runs once per mount).
// Signature matches ui.View(ctrl.Render) used by cmd/fancun-viewer and NewView.
func (c *Controller) Render() {
	ctx := ui.Current()
	applyViewerThemeToContext(ctx, c.darkThemeSig.Peek())

	c.sigMu.Lock()
	c.uiCtx = ctx
	c.sigMu.Unlock()

	c.frameLoop = ui.OnFrame(c.stepFrameAnimation)
	if cur := c.currentImage(); cur != nil && cur.IsAnimated() {
		c.frameLoop.Start()
	}

	ui.OnCleanup(func() {
		if c.frameLoop != nil {
			c.frameLoop.Stop()
		}
		c.sigMu.Lock()
		if c.uiCtx == ctx {
			c.uiCtx = nil
		}
		c.sigMu.Unlock()
	})

	// Keep settingsOpen/infoOpen fields synced when popover closes via outside click/Escape.
	ui.Watch(func() bool { return c.settingsOpenSig.Get() }, func(open, _ bool) {
		c.settingsOpen = open
		if open && !c.assocLoaded {
			c.refreshShellAssocStatus()
		}
	})
	ui.Watch(func() bool { return c.infoOpenSig.Get() }, func(open, _ bool) {
		c.infoOpen = open
	})

	c.registerShortcuts()

	ui.Column().
		OnFileDragOver(func(over bool) { c.dragOverSig.Set(over) }).
		OnFileDrop(c.HandleDroppedFiles).
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Dynamic(func() s.Attr {
				return s.Background(paletteFor(c.darkThemeSig.Get()).canvasBg)
			}),
		).
		Children(func() {
			c.buildTitleBar(ctx)
			c.buildHairline()
			c.buildViewportWithFloatingHUD()
			c.buildFilmstrip()
			c.toasts.Bind()
		})
}

func (c *Controller) buildHairline() {
	ui.Box().Style(
		s.Height(1),
		s.Width(s.Fill),
		s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			return s.Background(paletteFor(c.darkThemeSig.Get()).border)
		}),
	)
}

var (
	viewerBrandSVG    = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round"><rect x="2" y="2.5" width="12" height="11" rx="2"/><circle cx="5.75" cy="6" r="1.25"/><path d="M14 10.5 10.75 7.25 4.5 13.5"/></svg>`))
	winMinSVG         = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.2"><line x1="1.5" y1="6" x2="10.5" y2="6"/></svg>`))
	winMaxSVG         = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.2"><rect x="1.75" y="1.75" width="8.5" height="8.5" rx="1"/></svg>`))
	winRestSVG        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.15"><rect x="1.75" y="3.5" width="6.75" height="6.75" rx="0.9"/><path d="M3.75 3.5V2.25a.75.75 0 0 1 .75-.75h5a.75.75 0 0 1 .75.75v5a.75.75 0 0 1-.75.75H8.5"/></svg>`))
	winCloseSVG       = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linecap="round"><line x1="2.2" y1="2.2" x2="9.8" y2="9.8"/><line x1="9.8" y1="2.2" x2="2.2" y2="9.8"/></svg>`))
	viewerBrandOnce   sync.Once
	viewerBrandBitmap *ui.Bitmap
)

func getViewerBrandBitmap() *ui.Bitmap {
	viewerBrandOnce.Do(func() {
		viewerBrandBitmap = mygoui.DecodeImageBytes(assets.ImageViewerLogoPNG)
	})
	return viewerBrandBitmap
}

func (c *Controller) buildTitleBar(ctx *ui.Context) {
	ui.Row().Style(
		s.Align(s.Center),
		s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			p := paletteFor(c.darkThemeSig.Get())
			tb := ctx.TitleBar().Get()
			h := float32(34)
			if tb.Height > h {
				h = tb.Height
			}
			padLeft := float32(10)
			if tb.Left > 0 {
				padLeft = tb.Left + 8
			}
			padRight := float32(0)
			if runtime.GOOS == "darwin" || tb.Right > 0 {
				padRight = max(float32(10), tb.Right)
			}
			return s.Of(
				s.Height(h),
				s.Padding(0, padRight, 0, padLeft),
				s.Background(p.chromeBg),
			)
		}),
	).Children(func() {
		// Left: brand icon + filename + metadata pills
		ui.Dynamic(func() {
			p := paletteFor(c.darkThemeSig.Get())
			img := c.currentSig.Get()
			siblings := c.siblingsSig.Get()
			idx := c.activeIdxSig.Get()
			total := len(siblings)
			zoomPct := c.zoomPctSig.Get()

			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Box().DragWindow().Style(
					s.Width(20), s.Height(20),
					s.Align(s.Center), s.Justify(s.Center),
				).Children(func() {
					if bmp := getViewerBrandBitmap(); bmp != nil {
						ui.Image(bmp).Fit(ui.Contain).Style(s.Width(18), s.Height(18))
					} else {
						ui.Icon(viewerBrandSVG).Style(s.Width(15), s.Height(15), s.TextColor(p.accent))
					}
				})

				name := "Fancun 看图"
				if img != nil && img.Path != "" {
					name = filepath.Base(img.Path)
				}
				ui.Text(name).DragWindow().Style(
					s.FontSize(12.5),
					s.FontWeight(s.Semibold),
					s.TextColor(p.text),
					s.NoWrap(true),
					s.Ellipsis("…"),
					s.MaxWidth(260),
				)

				if img != nil {
					if total > 0 && idx >= 0 {
						metaPill(p, fmt.Sprintf("%d / %d", idx+1, total), true)
					}
					metaPill(p, fmt.Sprintf("%d×%d", img.Width, img.Height), false)
					if img.FileSize > 0 {
						metaPill(p, imageviewer.FormatFileSize(img.FileSize), false)
					}
					metaPill(p, fmt.Sprintf("%d%%", zoomPct), true)
					if img.Format != "" {
						metaPill(p, img.Format, false)
					}
				}
			})
		})

		// Draggable titlebar spacer
		ui.Box().DragWindow().Style(s.Grow(1), s.MinWidth(20), s.Height(s.Fill))

		// Right: Info/EXIF popover, Pin Always-On-Top, Theme toggle, Settings popover, Win/Linux caption controls
		ui.Row().Style(s.Height(s.Fill), s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
			// Info / EXIF popover trigger
			infoBtn := ui.ButtonBase().
				Label("图片信息").
				Tooltip("图片信息与 EXIF (I)").
				OnClick(func() {
					if c.currentImage() == nil {
						return
					}
					c.infoOpenSig.Set(!c.infoOpenSig.Peek())
				}).
				Style(
					s.Width(28), s.Height(24), s.Radius(5),
					s.Align(s.Center), s.Justify(s.Center),
					s.NoShrink(true),
					s.Cursor(s.CursorPointer),
					s.Dynamic(func() s.Attr {
						p := paletteFor(c.darkThemeSig.Get())
						if c.infoOpenSig.Get() {
							return s.Of(s.Background(p.activeBg), s.TextColor(p.accent))
						}
						return s.Of(s.TextColor(p.textMuted), s.Hover(s.Background(p.hoverBg), s.TextColor(p.text)))
					}),
				)
			infoBtn.Children(func() {
				ui.Icon(lucide.Info()).Style(s.Width(14), s.Height(14))
			})
			ui.Popover(infoBtn, c.infoOpenSig, func(panel ui.Element) {
				p := paletteFor(c.darkThemeSig.Peek())
				panel.Style(
					s.Width(320),
					s.Padding(14),
					s.Gap(8),
					s.Radius(10),
					s.Background(p.chromeBg),
					s.BorderWidth(1),
					s.BorderColor(p.border),
					s.TextColor(p.text),
					mygoui.PopupMotion(true),
				)
				c.buildInfoPopoverContent(p)
			}, ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4})

			// Pin Always-On-Top (T)
			ui.Dynamic(func() {
				p := paletteFor(c.darkThemeSig.Get())
				onTop := c.alwaysOnTopSig.Get()
				pinColor := p.textMuted
				pinLabel := "置顶"
				btnStyle := s.Of(
					s.Height(24),
					s.Padding(0, 8),
					s.Gap(4),
					s.Radius(5),
					s.Margin(0, 2, 0, 2),
					s.Align(s.Center),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
				)
				if onTop {
					pinColor = p.pinActiveText
					pinLabel = "已置顶"
					btnStyle = s.Of(btnStyle, s.Background(p.pinActiveBg), s.BorderWidth(1), s.BorderColor(p.pinActiveText))
				} else {
					btnStyle = s.Of(btnStyle, s.Hover(s.Background(p.hoverBg)))
				}
				weight := s.Weight(400)
				if onTop {
					weight = s.Semibold
				}
				ui.ButtonBase().OnClick(c.ToggleAlwaysOnTop).Style(btnStyle).Children(func() {
					ui.Icon(lucide.Pin()).Style(s.Width(13), s.Height(13), s.TextColor(pinColor))
					ui.Text(pinLabel).Style(s.FontSize(11.5), s.FontWeight(weight), s.TextColor(pinColor), s.NoWrap(true))
				})
			})

			// Dark / Light theme toggle
			ui.Dynamic(func() {
				p := paletteFor(c.darkThemeSig.Get())
				icon := lucide.Sun()
				label := "切换浅色背景"
				if !p.dark {
					icon = lucide.Moon()
					label = "切换深色背景"
				}
				titleIconBtn(p, icon, label, false, c.toggleTheme)
			})

			// Settings / Default Photo Viewer popover
			settingsBtn := ui.ButtonBase().
				Label("默认看图设置").
				Tooltip("默认看图设置").
				OnClick(func() {
					next := !c.settingsOpenSig.Peek()
					if next {
						c.refreshShellAssocStatus()
					}
					c.settingsOpenSig.Set(next)
				}).
				Style(
					s.Width(28), s.Height(24), s.Radius(5),
					s.Align(s.Center), s.Justify(s.Center),
					s.NoShrink(true),
					s.Cursor(s.CursorPointer),
					s.Dynamic(func() s.Attr {
						p := paletteFor(c.darkThemeSig.Get())
						if c.settingsOpenSig.Get() {
							return s.Of(s.Background(p.activeBg), s.TextColor(p.accent))
						}
						return s.Of(s.TextColor(p.textMuted), s.Hover(s.Background(p.hoverBg), s.TextColor(p.text)))
					}),
				)
			settingsBtn.Children(func() {
				ui.Icon(lucide.Settings()).Style(s.Width(14), s.Height(14))
			})
			ui.Popover(settingsBtn, c.settingsOpenSig, func(panel ui.Element) {
				p := paletteFor(c.darkThemeSig.Peek())
				panel.Style(
					s.Width(340),
					s.Padding(14),
					s.Gap(10),
					s.Radius(10),
					s.Background(p.chromeBg),
					s.BorderWidth(1),
					s.BorderColor(p.border),
					s.TextColor(p.text),
					mygoui.PopupMotion(true),
				)
				c.buildSettingsPopoverContent(p)
			}, ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4})

			// Show custom Windows/Linux caption controls only when macOS native traffic lights aren't active.
			ui.Show(func() bool {
				tb := ctx.TitleBar().Get()
				return runtime.GOOS != "darwin" && tb.Left == 0 && tb.Right == 0
			}, func() {
				ui.Dynamic(func() {
					p := paletteFor(c.darkThemeSig.Get())
					isMax := c.maximizedSig.Get()

					ui.Box().Style(s.Width(1), s.Height(16), s.Margin(0, 4, 0, 6), s.Background(p.border), s.NoShrink(true))

					captionBtn(p, winMinSVG, "最小化", false, func() {
						if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
							win.Minimize()
						}
					})

					maxIcon, maxLabel := winMaxSVG, "最大化"
					if isMax {
						maxIcon, maxLabel = winRestSVG, "还原"
					}
					captionBtn(p, maxIcon, maxLabel, false, func() {
						if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
							if isMax {
								win.Unmaximize()
								c.setMaximized(false)
							} else {
								win.Maximize()
								c.setMaximized(true)
							}
						}
					}).MaximizeButton()

					captionBtn(p, winCloseSVG, "关闭", true, func() {
						if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
							win.Close()
						}
					})
				})
			})
		})
	})
}

func (c *Controller) buildInfoPopoverContent(p *viewerPalette) {
	img := c.currentImage()
	ui.Row().Style(s.Align(s.Center), s.Width(s.Fill)).Children(func() {
		ui.Text("图片信息与 EXIF").Style(s.FontSize(13.5), s.FontWeight(s.Bold), s.TextColor(p.text), s.Grow(1))
		titleIconBtn(p, lucide.X(), "关闭", false, func() { c.infoOpenSig.Set(false) })
	})
	ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.border))

	if img == nil {
		ui.Text("尚未打开图片").Style(s.FontSize(12), s.TextColor(p.textMuted))
		return
	}

	meta := imageviewer.ExtractImageMeta(img.Path, img)
	infoRow := func(label, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		ui.Row().Style(
			s.Padding(5, 8),
			s.Gap(8),
			s.Radius(6),
			s.Background(p.surfaceBg),
			s.Width(s.Fill),
			s.Align(s.Center),
		).Children(func() {
			ui.Text(label).Style(s.Width(72), s.FontSize(11.5), s.TextColor(p.textMuted), s.NoShrink(true), s.NoWrap(true))
			ui.Text(value).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(p.text), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
		})
	}

	dimVal := fmt.Sprintf("%d × %d", meta.Width, meta.Height)
	if meta.Megapixels != "" {
		dimVal += " (" + meta.Megapixels + ")"
	}
	fileName := filepath.Base(meta.Path)
	if fileName == "." || fileName == "" {
		fileName = "图片"
	}
	infoRow("文件名", fileName)
	infoRow("分辨率", dimVal)
	infoRow("宽高比", meta.AspectRatio)
	infoRow("格式", meta.Format)
	if meta.FileSize > 0 {
		infoRow("文件大小", imageviewer.FormatFileSize(meta.FileSize))
	}
	if meta.FrameCount > 1 {
		infoRow("动图帧数", fmt.Sprintf("%d 帧", meta.FrameCount))
	}
	if !meta.ModTime.IsZero() {
		infoRow("修改时间", meta.ModTime.Format("2006-01-02 15:04:05"))
	}
	if meta.CameraMake != "" || meta.CameraModel != "" {
		infoRow("拍摄设备", strings.TrimSpace(meta.CameraMake+" "+meta.CameraModel))
	}
	if meta.DateTime != "" {
		infoRow("拍摄时间", meta.DateTime)
	}
	if meta.Software != "" {
		infoRow("处理软件", meta.Software)
	}
	if meta.Orientation != "" {
		infoRow("EXIF 方向", meta.Orientation)
	}
	infoRow("文件路径", meta.Path)
}

func (c *Controller) buildSettingsPopoverContent(p *viewerPalette) {
	ui.Dynamic(func() {
		st := c.assocStatusSig.Get()

		ui.Row().Style(s.Align(s.Center), s.Width(s.Fill)).Children(func() {
			ui.Text("看图与系统默认应用").Style(s.FontSize(13.5), s.FontWeight(s.Bold), s.TextColor(p.text), s.Grow(1))
			titleIconBtn(p, lucide.X(), "关闭", false, func() { c.settingsOpenSig.Set(false) })
		})
		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.border))

		if !st.Supported {
			ui.Text("仅在 Windows 系统上支持注册资源管理器右键菜单与默认照片查看器。").
				Style(s.FontSize(12), s.TextColor(p.textMuted))
			return
		}

		// Row 1: Explorer Right-Click Menu
		ui.Row().Style(
			s.Padding(8, 10), s.Gap(8), s.Radius(6),
			s.Background(p.surfaceBg), s.BorderWidth(1), s.BorderColor(p.border),
			s.Align(s.Center), s.Width(s.Fill),
		).Children(func() {
			ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text("图片右键菜单").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.text), s.NoWrap(true))
				ui.Text("显示「使用 Fancun 看图打开」").Style(s.FontSize(11), s.TextColor(p.textMuted), s.NoWrap(true))
			})
			lbl, v := "启用", mygoui.BtnPrimary
			if st.ContextMenuRegistered {
				lbl, v = "移除", mygoui.BtnDefault
			}
			mygoui.Button(lbl, mygoui.ButtonProps{
				Size:    mygoui.SizeSmall,
				Variant: v,
				OnClick: func() {
					var err error
					if st.ContextMenuRegistered {
						err = imageviewer.UnregisterShellIntegration(true, false)
					} else {
						err = imageviewer.RegisterShellIntegration("", "", true, false)
					}
					c.refreshShellAssocStatus()
					if err != nil {
						c.toasts.Error(c.currentWindow(), "操作失败："+err.Error())
					} else if c.assocStatus.ContextMenuRegistered {
						c.toasts.Success(c.currentWindow(), "已启用图片右键菜单")
					} else {
						c.toasts.Info(c.currentWindow(), "已移除图片右键菜单")
					}
				},
			})
		})

		// Row 2: Open With & Default Photo Viewer Registration
		ui.Row().Style(
			s.Padding(8, 10), s.Gap(8), s.Radius(6),
			s.Background(p.surfaceBg), s.BorderWidth(1), s.BorderColor(p.border),
			s.Align(s.Center), s.Width(s.Fill),
		).Children(func() {
			ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text("默认看图 / 打开方式").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(p.text), s.NoWrap(true))
				ui.Text("注册 PNG/JPG/WebP/AVIF/HEIC/SVG 等").Style(s.FontSize(11), s.TextColor(p.textMuted), s.NoWrap(true))
			})
			lbl, v := "注册", mygoui.BtnPrimary
			if st.DefaultAppRegistered {
				lbl, v = "移除", mygoui.BtnDefault
			}
			mygoui.Button(lbl, mygoui.ButtonProps{
				Size:    mygoui.SizeSmall,
				Variant: v,
				OnClick: func() {
					var err error
					if st.DefaultAppRegistered {
						err = imageviewer.UnregisterShellIntegration(false, true)
					} else {
						err = imageviewer.RegisterShellIntegration("", "", false, true)
					}
					c.refreshShellAssocStatus()
					if err != nil {
						c.toasts.Error(c.currentWindow(), "操作失败："+err.Error())
					} else if c.assocStatus.DefaultAppRegistered {
						c.toasts.Success(c.currentWindow(), "已注册到 Windows 默认应用列表")
					} else {
						c.toasts.Info(c.currentWindow(), "已移除默认应用注册")
					}
				},
			})
		})

		// Row 3: Open Windows Default Apps settings
		mygoui.Button("打开系统默认应用设置", mygoui.ButtonProps{
			Size:    mygoui.SizeSmall,
			Variant: mygoui.BtnDefault,
			OnClick: func() {
				if !st.DefaultAppRegistered {
					_ = imageviewer.RegisterShellIntegration("", "", false, true)
					c.refreshShellAssocStatus()
				}
				c.openExternalURL("ms-settings:defaultapps")
			},
		}).Style(s.Width(s.Fill))
	})
}

func (c *Controller) buildViewportWithFloatingHUD() {
	ui.ZStack().Style(
		s.Grow(1),
		s.Width(s.Fill),
		s.MinHeight(0),
		s.Overflow(s.Clip),
	).Children(func() {
		// Layer 1: GPU image canvas
		c.viewportEl = ui.Box().
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Overflow(s.Clip),
				s.Dynamic(func() s.Attr {
					return s.Cursor(c.canvasCursorSig.Get())
				}),
			).
			OnScroll(c.handleCanvasScroll).
			OnPinch(c.handleCanvasPinch).
			OnPointer(c.handleCanvasPointer).
			OnPointerMove(func(x, y float32) {
				c.hoverX, c.hoverY = x, y
				c.canvasHovered = true
				c.syncCanvasCursor()
			}).
			OnHover(func(in bool) {
				c.canvasHovered = in
				c.syncCanvasCursor()
			}).
			ContextMenu(c.buildViewportContextMenu).
			Draw(c.drawCanvas)

		// Layer 2: Empty state when no image is loaded and not loading
		ui.Show(func() bool {
			return c.currentSig.Get() == nil && !c.loadingSig.Get()
		}, func() {
			ui.Dynamic(func() {
				p := paletteFor(c.darkThemeSig.Get())
				errMsg := c.loadErrSig.Get()
				ui.Column().Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Gap(12),
					s.Padding(0, 0, 56, 0),
				).Children(func() {
					ui.Box().Style(
						s.Width(64), s.Height(64), s.Radius(16),
						s.Background(p.surfaceBg),
						s.BorderWidth(1), s.BorderColor(p.border),
						s.Align(s.Center), s.Justify(s.Center),
					).Children(func() {
						ui.Icon(lucide.Image()).Style(s.Width(30), s.Height(30), s.TextColor(p.accent))
					})

					ui.Text("拖放图片到此处，或点击打开").
						Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(p.text))

					ui.Text("支持 PNG / JPG / WebP / AVIF / HEIC / GIF / SVG / BMP / ICO / TIFF · 拖放 2 张图片立即双图对比").
						Style(s.FontSize(12), s.TextColor(p.textMuted))

					if errMsg != "" {
						ui.Text("加载失败："+errMsg).Style(s.FontSize(12), s.TextColor(s.RGB(0xF8, 0x51, 0x49)))
					}

					mygoui.Button("打开图片", mygoui.ButtonProps{
						Variant: mygoui.BtnPrimary,
						OnClick: func() { c.openFileDialog(false) },
					})
				})
			})
		})

		// Layer 3: Subtle Liquid Glass loading pill during async cache-miss decode
		ui.Show(c.loadingSig, func() {
			ui.Column().
				PassThrough(true).
				Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).
				Children(func() {
					ui.Row().
						Material(glass.Glass{Style: glass.Clear}).
						Style(
							s.Padding(8, 14),
							s.Gap(8),
							s.Radius(14),
							s.Align(s.Center),
						).
						Children(func() {
							mygoui.Spinner(16, s.Palette.Accent)
							ui.Text("正在解码图片...").Style(
								s.FontSize(12),
								s.FontWeight(s.Medium),
								s.Dynamic(func() s.Attr {
									return s.TextColor(paletteFor(c.darkThemeSig.Get()).text)
								}),
								s.NoWrap(true),
							)
						})
				})
		})

		// Layer 4: File drag-over drop target feedback
		ui.Show(c.dragOverSig, func() {
			ui.Dynamic(func() {
				p := paletteFor(c.darkThemeSig.Get())
				hint := "松开以打开图片 · 拖入 2 张图片进入双图卷帘对比"
				if c.compareModeSig.Get() && c.currentSig.Get() != nil {
					hint = "松开以替换对比图 B（拖入 2 张可同时替换 A / B）"
				}
				ui.Column().
					PassThrough(true).
					Style(
						s.Width(s.Fill),
						s.Height(s.Fill),
						s.Padding(12),
					).
					Children(func() {
						ui.Column().
							PassThrough(true).
							Style(
								s.Width(s.Fill),
								s.Height(s.Fill),
								s.Radius(12),
								s.Background(s.RGBA(0x2F, 0x81, 0xF7, 0.12)),
								s.BorderWidth(2),
								s.BorderColor(p.accent),
								s.Align(s.Center),
								s.Justify(s.Center),
							).
							Children(func() {
								ui.Box().
									Material(glass.Glass{Style: glass.Clear}).
									Style(s.Padding(10, 18), s.Radius(10), s.BorderWidth(1), s.BorderColor(p.accent)).
									Children(func() {
										ui.Text(hint).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(p.text), s.NoWrap(true))
									})
							})
					})
			})
		})

		// Layer 5: Floating Liquid Glass HUD Dock (annotation toolbar + main action toolbar)
		ui.Column().
			PassThrough(true).
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Align(s.Center),
				s.Justify(s.End),
				s.Padding(0, 12, 12, 12),
				s.Gap(8),
			).
			Children(func() {
				ui.Show(c.annotateModeSig, func() {
					c.buildFloatingAnnotationHUD()
				})
				c.buildFloatingBottomHUD()
			})
	})
}

func (c *Controller) buildFloatingAnnotationHUD() {
	ui.Dynamic(func() {
		p := paletteFor(c.darkThemeSig.Get())
		activeTool := c.activeToolSig.Get()
		activeColor := c.activeColorSig.Get()
		activeStroke := c.activeStrokeSig.Get()
		annCount := c.annCountSig.Get()
		redoCount := c.redoCountSig.Get()

		g := glass.NewGroup(glass.Group{
			Style:  glass.Clear,
			Tint:   p.glassTint,
			Radius: 14,
		})
		g.Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			g.Pane(
				ui.Row().Style(
					s.Height(38),
					s.Padding(0, 10),
					s.Gap(6),
					s.Radius(14),
					s.Align(s.Center),
					s.BorderWidth(1),
					s.BorderColor(p.border.Alpha(0.65)),
				).Children(func() {
					tools := []struct {
						tool  imageviewer.AnnotationTool
						icon  *ui.SVG
						label string
					}{
						{imageviewer.ToolRect, lucide.Square(), "矩形"},
						{imageviewer.ToolCircle, lucide.Circle(), "椭圆"},
						{imageviewer.ToolArrow, lucide.ArrowUpRight(), "箭头"},
						{imageviewer.ToolMosaic, lucide.Grid3X3(), "马赛克"},
						{imageviewer.ToolBlur, lucide.Sparkles(), "模糊"},
					}
					for _, item := range tools {
						it := item
						toolTextBtn(p, it.icon, it.label, activeTool == it.tool, func() {
							c.activeTool = it.tool
							c.activeToolSig.Set(it.tool)
							c.syncCanvasCursor()
						})
					}

					barDivider(p)

					// Color dots (using colorFromRGBA - never zero struct Color literal!)
					ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						for _, col := range imageviewer.PaletteColors {
							col := col
							selected := col == activeColor
							bdrW := float32(1)
							bdrCol := p.border
							if selected {
								bdrW = 2
								bdrCol = p.accent
							}
							ui.ButtonBase().
								OnClick(func() {
									c.activeColor = col
									c.activeColorSig.Set(col)
								}).
								Style(
									s.Width(18), s.Height(18), s.Radius(9),
									s.Background(colorFromRGBA(col)),
									s.BorderWidth(bdrW), s.BorderColor(bdrCol),
									s.Cursor(s.CursorPointer),
									s.NoShrink(true),
								)
						}
					})

					barDivider(p)

					// Stroke thickness presets
					ui.Row().Style(s.Gap(3), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						for _, sw := range imageviewer.StrokeWidthPresets {
							sw := sw
							active := activeStroke == sw
							st := s.Of(
								s.Width(24), s.Height(24), s.Radius(5),
								s.Align(s.Center), s.Justify(s.Center),
								s.Cursor(s.CursorPointer),
								s.NoShrink(true),
							)
							if active {
								st = s.Of(st, s.Background(p.activeBg), s.BorderWidth(1), s.BorderColor(p.accent))
							} else {
								st = s.Of(st, s.Hover(s.Background(p.hoverBg)))
							}
							ui.ButtonBase().OnClick(func() {
								c.activeStroke = sw
								c.activeStrokeSig.Set(sw)
							}).Style(st).Children(func() {
								dotSize := sw + 3
								ui.Box().Style(s.Width(dotSize), s.Height(dotSize), s.Radius(dotSize*0.5), s.Background(p.text))
							})
						}
					})

					barDivider(p)

					// Undo, Redo & Clear
					barIconBtn(p, lucide.Undo2(), fmt.Sprintf("撤销 (%d)", annCount), false, annCount == 0, c.undoAnnotation)
					barIconBtn(p, lucide.Redo2(), fmt.Sprintf("重做 (%d)", redoCount), false, redoCount == 0, c.redoAnnotation)
					barIconBtn(p, lucide.Trash2(), "清空标注", false, annCount == 0, c.clearAnnotations)

					barDivider(p)

					toolTextBtn(p, lucide.Check(), "完成", true, func() {
						c.annotateMode = false
						c.draftAnn = nil
						c.annotateModeSig.Set(false)
						c.syncCanvasCursor()
						c.repaintCanvas()
					})
				}),
			)
		})
	})
}

func (c *Controller) buildFloatingBottomHUD() {
	ui.Dynamic(func() {
		p := paletteFor(c.darkThemeSig.Get())
		img := c.currentSig.Get()
		hasImg := img != nil
		siblings := c.siblingsSig.Get()
		canNav := len(siblings) > 1
		fitMode := c.fitModeSig.Get()
		flipH := c.flipHSig.Get()
		flipV := c.flipVSig.Get()
		showThumbs := c.showThumbnailsSig.Get()
		annotate := c.annotateModeSig.Get()
		compare := c.compareModeSig.Get()

		g := glass.NewGroup(glass.Group{
			Style:  glass.Clear,
			Tint:   p.glassTint,
			Radius: 16,
		})
		g.Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			// Primary floating Liquid Glass control bar
			g.Pane(
				ui.Row().Style(
					s.Height(40),
					s.Padding(0, 10),
					s.Gap(4),
					s.Radius(16),
					s.Align(s.Center),
					s.BorderWidth(1),
					s.BorderColor(p.border.Alpha(0.65)),
				).Children(func() {
					// Prev / Next
					barIconBtn(p, lucide.ChevronLeft(), "上一张", false, !canNav, func() { c.stepSibling(-1) })
					barIconBtn(p, lucide.ChevronRight(), "下一张", false, !canNav, func() { c.stepSibling(1) })

					barDivider(p)

					// Zoom out / Fit <-> 1:1 / Zoom in
					barIconBtn(p, lucide.ZoomOut(), "缩小", false, !hasImg, func() { c.zoomByStep(0.8) })
					fitLabel := "1:1"
					if !fitMode {
						fitLabel = "适应"
					}
					toolTextBtn(p, nil, fitLabel, !fitMode, func() {
						if hasImg {
							c.toggleFitOrActual()
						}
					})
					barIconBtn(p, lucide.ZoomIn(), "放大", false, !hasImg, func() { c.zoomByStep(1.25) })

					barDivider(p)

					// Rotate & Flip
					barIconBtn(p, lucide.RotateCcw(), "逆时针旋转 90°", false, !hasImg, func() { c.rotateBy(-90) })
					barIconBtn(p, lucide.RotateCw(), "顺时针旋转 90°", false, !hasImg, func() { c.rotateBy(90) })
					barIconBtn(p, lucide.FlipHorizontal2(), "水平翻转", flipH, !hasImg, c.toggleFlipH)
					barIconBtn(p, lucide.FlipVertical2(), "垂直翻转", flipV, !hasImg, c.toggleFlipV)

					barDivider(p)

					// Filmstrip Thumbnails (B), Annotate (A), Compare (C)
					toolTextBtn(p, lucide.Images(), "缩略图", showThumbs, c.toggleThumbnails)
					toolTextBtn(p, lucide.Pencil(), "标注", annotate, c.toggleAnnotateMode)
					toolTextBtn(p, lucide.Columns2(), "对比", compare, c.toggleCompareMode)
					if compare {
						toolTextBtn(p, lucide.FolderOpen(), "选择图 B", false, func() { c.openFileDialog(true) })
					}

					barDivider(p)

					// Copy, Save Copy (PNG/JPG), Open, Trash
					barIconBtn(p, lucide.Copy(), "复制图片", false, !hasImg, c.copyCurrentImage)
					barIconBtn(p, lucide.Save(), "保存副本", false, !hasImg, c.saveCopyDialog)
					barIconBtn(p, lucide.FolderOpen(), "打开图片", false, false, func() { c.openFileDialog(false) })
					barIconBtn(p, lucide.Trash2(), "移至回收站", false, !hasImg || strings.TrimSpace(img.Path) == "", c.deleteCurrentToTrash)
				}),
			)
		})
	})
}

func metaPill(p *viewerPalette, text string, highlight bool) {
	fg := p.textMuted
	if highlight {
		fg = p.text
	}
	ui.Box().DragWindow().Style(
		s.Height(20),
		s.Padding(0, 6),
		s.Radius(4),
		s.Background(p.surfaceBg),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(text).Style(
			s.Font(mygoui.MonoFont),
			s.FontSize(11),
			s.TextColor(fg),
			s.NoWrap(true),
		)
	})
}

func barDivider(p *viewerPalette) {
	ui.Box().Style(s.Width(1), s.Height(18), s.Margin(0, 2), s.Background(p.border), s.NoShrink(true))
}

func titleIconBtn(p *viewerPalette, icon *ui.SVG, label string, active bool, onClick func()) ui.Element {
	st := s.Of(
		s.Width(28), s.Height(24), s.Radius(5),
		s.Align(s.Center), s.Justify(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
	)
	if active {
		st = s.Of(st, s.Background(p.activeBg), s.TextColor(p.accent))
	} else {
		st = s.Of(st, s.TextColor(p.textMuted), s.Hover(s.Background(p.hoverBg), s.TextColor(p.text)))
	}
	btn := ui.ButtonBase().Label(label).Tooltip(label).Style(st)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Children(func() {
		ui.Icon(icon).Style(s.Width(14), s.Height(14))
	})
	return btn
}

func barIconBtn(p *viewerPalette, icon *ui.SVG, label string, active, disabled bool, onClick func()) ui.Element {
	st := s.Of(
		s.Width(30), s.Height(28), s.Radius(8),
		s.Align(s.Center), s.Justify(s.Center),
		s.NoShrink(true),
	)
	if disabled {
		st = s.Of(st, s.TextColor(p.border))
	} else if active {
		st = s.Of(st, s.Cursor(s.CursorPointer), s.Background(p.activeBg), s.BorderWidth(1), s.BorderColor(p.accent), s.TextColor(p.accent))
	} else {
		st = s.Of(st, s.Cursor(s.CursorPointer), s.TextColor(p.text), s.Hover(s.Background(p.hoverBg)))
	}
	btn := ui.ButtonBase().Disabled(disabled).Label(label).Tooltip(label).Style(st)
	if onClick != nil && !disabled {
		btn.OnClick(onClick)
	}
	btn.Children(func() {
		ui.Icon(icon).Style(s.Width(15), s.Height(15))
	})
	return btn
}

func toolTextBtn(p *viewerPalette, icon *ui.SVG, label string, active bool, onClick func()) ui.Element {
	st := s.Of(
		s.Height(28),
		s.Padding(0, 9),
		s.Gap(5),
		s.Radius(8),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
	)
	weight := s.Weight(400)
	if active {
		weight = s.Semibold
		st = s.Of(st, s.Background(p.activeBg), s.BorderWidth(1), s.BorderColor(p.accent), s.TextColor(p.accent))
	} else {
		st = s.Of(st, s.TextColor(p.text), s.Hover(s.Background(p.hoverBg)))
	}
	btn := ui.ButtonBase().Label(label).Style(st)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(14), s.Height(14))
		}
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(weight), s.NoWrap(true))
	})
	return btn
}

func captionBtn(p *viewerPalette, icon *ui.SVG, label string, danger bool, onClick func()) ui.Element {
	st := s.Of(
		s.Width(44),
		s.Height(s.Fill),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.TextColor(p.text),
	)
	if danger {
		st = s.Of(st, s.Hover(s.Background(s.RGB(0xE8, 0x11, 0x23)), s.TextColor(s.RGB(0xFF, 0xFF, 0xFF))))
	} else {
		st = s.Of(st, s.Hover(s.Background(p.hoverBg)))
	}
	btn := ui.ButtonBase().Label(label).Style(st)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Children(func() {
		ui.Icon(icon).Style(s.Width(11), s.Height(11))
	})
	return btn
}
