package imageviewerui

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"fancun/assets"
	"fancun/internal/imageviewer"
	"fancun/internal/mygoui"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/motion"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// Deps configures external host callbacks and optional initial image paths for the viewer.
type Deps struct {
	InitialPaths   []string
	OpenURL        func(string) error
	CopyImage      func(image.Image) error
	OpenFileDialog func(parent *mygo.Window, multiple bool) ([]string, error)
	SaveFileDialog func(parent *mygo.Window, defaultPath string) (string, error)
	OnTitleChange  func(string)
}

// WindowOptions returns the standard custom-titlebar window configuration for Fancun Image Viewer.
func WindowOptions(title string, content mygo.Content) mygo.WindowOptions {
	if strings.TrimSpace(title) == "" {
		title = "Fancun 看图"
	}
	return mygo.WindowOptions{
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

// Controller drives the Image Viewer state, preloader, annotations, and dual-image compare mode.
type Controller struct {
	deps Deps

	mu        sync.Mutex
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
	showThumbnails      bool
	thumbScroll         ui.ScrollState
	thumbStripRect      ui.Rect
	thumbEnsureVisible  bool
	thumbLastTrackedIdx int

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
	animZoom     float32
	animPanX     float32
	animPanY     float32
	animRotDeg   float32
	animSeq      uint64
	animInit     bool
	animLastTick time.Time

	// Window & theme state
	alwaysOnTop  bool
	darkTheme    bool
	settingsOpen bool
	assocStatus  imageviewer.ShellIntegrationStatus
	assocLoaded  bool

	// Dual-image curtain compare
	compareMode     bool
	compareSplit    float32
	draggingDivider bool

	// Lightweight vector & mosaic annotations
	annotateMode bool
	activeTool   imageviewer.AnnotationTool
	activeColor  color.RGBA
	activeStroke float32
	annotations  imageviewer.AnnotationStack
	draftAnn     *imageviewer.Annotation

	// Animated GIF state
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

	toasts mygoui.ToastQueue
}

// NewController creates a viewer controller and immediately starts loading any InitialPaths.
func NewController(deps Deps) *Controller {
	c := &Controller{
		deps:                deps,
		nav:                 imageviewer.NewNavigator(),
		cache:               imageviewer.NewPreloadCache(imageviewer.DefaultPreloadCapacity, imageviewer.DecodeFile),
		showThumbnails:      true,
		thumbEnsureVisible:  true,
		thumbLastTrackedIdx: -1,
		fitMode:             true,
		zoom:                1.0,
		darkTheme:           true,
		compareSplit:        0.5,
		activeTool:          imageviewer.ToolArrow,
		activeColor:         imageviewer.PaletteColors[0],
		activeStroke:        4,
	}
	c.thumbs = imageviewer.NewThumbnailCache(
		imageviewer.DefaultThumbnailCapacity,
		imageviewer.DefaultThumbnailMaxSide,
		imageviewer.DefaultThumbnailWorkers,
		c.Refresh,
	)
	if len(deps.InitialPaths) > 0 {
		c.OpenPaths(deps.InitialPaths)
	}
	return c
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

// Refresh forces a repaint of the viewer window.
func (c *Controller) Refresh() {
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
	win := c.win
	c.mu.Unlock()
	if changed {
		mygoui.Invalidate(win)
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
	prev := c.currentImage()
	_, idx, _, _ := c.nav.Open(cleaned)
	siblings, _ := c.nav.Siblings()

	c.cache.Pin(cleaned)
	// Fast synchronous cache hit or immediate decode
	img, err := c.cache.Get(cleaned)
	c.mu.Lock()
	c.loadSeq++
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
	c.mu.Unlock()

	if prev != nil && prev != img {
		prev.DropPixelated()
		prev.DropRawRGBA()
	}
	c.resetViewportForNewImage()
	c.thumbEnsureVisible = true
	if err == nil && len(siblings) > 1 && idx >= 0 {
		c.cache.PreloadAround(siblings, idx)
	}
	c.maybeFreeOSMemory()
	c.updateWindowTitle()
	c.Refresh()
}

func (c *Controller) openComparePair(pathA, pathB string) {
	c.openSinglePath(pathA, true)
	c.loadCompareImageB(pathB)
	c.annotateMode = false
	c.draftAnn = nil
	c.compareMode = true
	c.compareSplit = 0.5
	c.updateWindowTitle()
	c.Refresh()
}

func (c *Controller) loadCompareImageB(pathB string) {
	cleaned := filepath.Clean(strings.TrimSpace(pathB))
	if cleaned == "" {
		return
	}
	imgB, err := c.cache.Get(cleaned)
	if err != nil {
		c.toasts.Error(c.currentWindow(), "无法载入对比图 B："+err.Error())
		return
	}
	c.mu.Lock()
	c.compareB = imgB
	c.mu.Unlock()
	c.Refresh()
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
		c.thumbEnsureVisible = true
		c.Refresh()
		return
	}
	c.loadSiblingAt(nextPath, idx)
}

func (c *Controller) loadSiblingAt(nextPath string, idx int) {
	prev := c.currentImage()
	siblings, _ := c.nav.Siblings()
	c.cache.Pin(nextPath)

	// Check 0ms preloaded cache first
	if cached, hit := c.cache.Peek(nextPath); hit {
		c.mu.Lock()
		c.loadSeq++
		c.current = cached
		c.loadErr = ""
		c.mu.Unlock()
		if prev != nil && prev != cached {
			prev.DropPixelated()
			prev.DropRawRGBA()
		}
		c.resetViewportForNewImage()
		c.thumbEnsureVisible = true
		c.cache.PreloadAround(siblings, idx)
		c.maybeFreeOSMemory()
		c.updateWindowTitle()
		c.Refresh()
		return
	}

	// Cache miss: decode now (still fast) and trigger preloads
	img, err := c.cache.Get(nextPath)
	c.mu.Lock()
	c.loadSeq++
	if err != nil {
		c.loadErr = err.Error()
	} else {
		c.current = img
		c.loadErr = ""
	}
	c.mu.Unlock()
	if prev != nil && prev != img {
		prev.DropPixelated()
		prev.DropRawRGBA()
	}
	c.resetViewportForNewImage()
	c.thumbEnsureVisible = true
	c.cache.PreloadAround(siblings, idx)
	c.maybeFreeOSMemory()
	c.updateWindowTitle()
	c.Refresh()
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
	if c.showThumbnails {
		c.thumbEnsureVisible = true
	}
	c.Refresh()
}

func (c *Controller) resetViewportForNewImage() {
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
	c.Refresh()
}

func (c *Controller) setFitMode() {
	c.fitMode = true
	c.panX = 0
	c.panY = 0
	c.Refresh()
}

func (c *Controller) zoomByStep(factor float32) {
	if c.currentImage() == nil {
		return
	}
	cx := c.canvasRect.W * 0.5
	cy := c.canvasRect.H * 0.5
	c.zoomAroundCanvasLocal(factor, cx, cy)
	c.Refresh()
}

func (c *Controller) rotateBy(deg int) {
	if c.currentImage() == nil {
		return
	}
	c.rotateDeg = (((c.rotateDeg + deg) % 360) + 360) % 360
	c.Refresh()
}

func (c *Controller) toggleFlipH() {
	if c.currentImage() == nil {
		return
	}
	c.flipH = !c.flipH
	c.Refresh()
}

func (c *Controller) toggleFlipV() {
	if c.currentImage() == nil {
		return
	}
	c.flipV = !c.flipV
	c.Refresh()
}

// ToggleAlwaysOnTop toggles window always-on-top state and notifies the native window.
func (c *Controller) ToggleAlwaysOnTop() {
	c.alwaysOnTop = !c.alwaysOnTop
	if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
		win.SetAlwaysOnTop(c.alwaysOnTop)
	}
	if c.alwaysOnTop {
		c.toasts.Info(c.currentWindow(), "窗口已置顶")
	} else {
		c.toasts.Info(c.currentWindow(), "已取消置顶")
	}
	c.Refresh()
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
	} else {
		c.draftAnn = nil
	}
	c.Refresh()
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
		if c.compareSplit <= 0.05 || c.compareSplit >= 0.95 {
			c.compareSplit = 0.5
		}
		// If no Image B chosen yet and a next sibling exists, pre-fill B with the next sibling for instant compare!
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
	c.Refresh()
}

func (c *Controller) compositeCurrentImage() *image.RGBA {
	img := c.currentImage()
	if img == nil {
		return nil
	}
	raw, err := img.EnsureRawRGBA()
	if err != nil || raw == nil {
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
						Extensions: []string{"png", "jpg", "jpeg", "webp", "avif", "heic", "gif", "svg", "bmp", "ico", "tif", "tiff", "jfif"},
					},
				},
			})
		}
		if err != nil || len(paths) == 0 {
			return
		}
		if forCompareB {
			c.loadCompareImageB(paths[0])
			c.compareMode = true
			c.Refresh()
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
		suffix := "_copy.png"
		if c.annotations.Len() > 0 {
			suffix = "_annotated.png"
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
				},
			})
		}
		if err != nil || strings.TrimSpace(dest) == "" {
			return
		}
		if !strings.EqualFold(filepath.Ext(dest), ".png") {
			dest += ".png"
		}
		pngBytes, encErr := imageviewer.EncodePNG(out)
		if encErr != nil {
			c.toasts.Error(c.currentWindow(), "编码失败："+encErr.Error())
			return
		}
		if writeErr := os.WriteFile(dest, pngBytes, 0o644); writeErr != nil {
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
	c.assocStatus = imageviewer.QueryShellIntegration()
	c.assocLoaded = true
}

func (c *Controller) openExternalURL(u string) {
	if c.deps.OpenURL != nil {
		_ = c.deps.OpenURL(u)
		return
	}
	go func() { _ = mygo.Shell.OpenExternal(u) }()
}

func (c *Controller) handleShortcuts(ctx *ui.Context) {
	if ctx.Shortcut(ui.Ctrl, ui.KeyO) {
		c.openFileDialog(false)
	}
	if ctx.Shortcut(ui.Ctrl, ui.KeyS) {
		c.saveCopyDialog()
	}
	if ctx.Shortcut(ui.Ctrl, ui.KeyC) {
		c.copyCurrentImage()
	}
	if ctx.Shortcut(ui.Ctrl, ui.KeyZ) {
		if c.annotations.Undo() {
			c.toasts.Info(c.currentWindow(), "已撤销上一步标注")
			c.Refresh()
		}
	}
	if ctx.Shortcut(0, ui.KeyLeft) || ctx.Shortcut(0, ui.KeyBackspace) {
		c.stepSibling(-1)
	}
	if ctx.Shortcut(0, ui.KeyRight) || ctx.Shortcut(0, ui.KeySpace) {
		c.stepSibling(1)
	}
	if ctx.Shortcut(0, ui.Key1) {
		c.toggleFitOrActual()
	}
	if ctx.Shortcut(0, ui.Key0) {
		c.setFitMode()
	}
	if ctx.Shortcut(0, ui.KeyEqual) || ctx.Shortcut(ui.Ctrl, ui.KeyEqual) {
		c.zoomByStep(1.25)
	}
	if ctx.Shortcut(0, ui.KeyMinus) || ctx.Shortcut(ui.Ctrl, ui.KeyMinus) {
		c.zoomByStep(0.8)
	}
	if ctx.Shortcut(ui.Shift, ui.KeyR) {
		c.rotateBy(-90)
	} else if ctx.Shortcut(0, ui.KeyR) {
		c.rotateBy(90)
	}
	if ctx.Shortcut(0, ui.KeyT) {
		c.ToggleAlwaysOnTop()
	}
	if ctx.Shortcut(0, ui.KeyB) {
		c.toggleThumbnails()
	}
	if ctx.Shortcut(0, ui.KeyA) {
		c.toggleAnnotateMode()
	}
	if ctx.Shortcut(0, ui.KeyC) {
		c.toggleCompareMode()
	}
	if ctx.Shortcut(0, ui.KeyEscape) {
		switch {
		case c.settingsOpen:
			c.settingsOpen = false
		case c.annotateMode:
			c.annotateMode = false
			c.draftAnn = nil
		case c.compareMode:
			c.compareMode = false
		}
	}
}

// Render builds a single UI frame of the Image Viewer.
func (c *Controller) Render(ctx *ui.Context) {
	tk, pal := applyViewerTheme(ctx, c.darkTheme)
	c.handleShortcuts(ctx)

	root := ui.Column(ctx).Fill().Background(pal.canvasBg)
	dragOver := root.FileDragOver()
	if dropped := root.DroppedFiles(); len(dropped) > 0 {
		c.HandleDroppedFiles(dropped)
	}

	root.Children(func() {
		c.renderTitleBar(ctx, tk, pal)
		ui.Box(ctx).Height(1).FillWidth().Background(pal.border).Shrink(0)
		c.renderViewport(ctx, pal, dragOver)
		ui.Box(ctx).Height(1).FillWidth().Background(pal.border).Shrink(0)
		if c.annotateMode {
			c.renderAnnotationBar(ctx, pal)
			ui.Box(ctx).Height(1).FillWidth().Background(pal.border).Shrink(0)
		}
		if c.filmstripVisible() {
			c.renderFilmstrip(ctx, pal)
			ui.Box(ctx).Height(1).FillWidth().Background(pal.border).Shrink(0)
		}
		c.renderBottomBar(ctx, pal)
	})

	c.toasts.FlushAndRender(ctx)
}

var (
	viewerBrandSVG = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round"><rect x="2" y="2.5" width="12" height="11" rx="2"/><circle cx="5.75" cy="6" r="1.25"/><path d="M14 10.5 10.75 7.25 4.5 13.5"/></svg>`))
	winMinSVG      = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.2"><line x1="1.5" y1="6" x2="10.5" y2="6"/></svg>`))
	winMaxSVG      = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.2"><rect x="1.75" y="1.75" width="8.5" height="8.5" rx="1"/></svg>`))
	winRestSVG     = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.15"><rect x="1.75" y="3.5" width="6.75" height="6.75" rx="0.9"/><path d="M3.75 3.5V2.25a.75.75 0 0 1 .75-.75h5a.75.75 0 0 1 .75.75v5a.75.75 0 0 1-.75.75H8.5"/></svg>`))
	winCloseSVG    = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linecap="round"><line x1="2.2" y1="2.2" x2="9.8" y2="9.8"/><line x1="9.8" y1="2.2" x2="2.2" y2="9.8"/></svg>`))
	viewerBrandOnce   sync.Once
	viewerBrandBitmap *ui.Bitmap
)

func getViewerBrandBitmap() *ui.Bitmap {
	viewerBrandOnce.Do(func() {
		viewerBrandBitmap = mygoui.DecodeImageBytes(assets.ImageViewerLogoPNG)
	})
	return viewerBrandBitmap
}

func (c *Controller) renderTitleBar(ctx *ui.Context, tk *theme.Tokens, pal *viewerPalette) {
	img := c.currentImage()
	_, idx, total := c.nav.Current()
	isMax := c.isMaximized()
	zoomPct := int(math.Round(float64(c.effectiveZoom(c.canvasRect, img)) * 100))

	bar := ui.Row(ctx).
		Height(34).
		Padding(0, 0, 0, 10).
		AlignItems(ui.Center).
		Background(pal.chromeBg).
		Shrink(0)

	bar.Children(func() {
		// Left: brand icon + filename + metadata pills
		ui.Row(ctx).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Box(ctx).
				Width(20).Height(20).
				AlignItems(ui.Center).Justify(ui.Center).
				DragWindow().
				Children(func() {
					if bmp := getViewerBrandBitmap(); bmp != nil {
						ui.Image(ctx, bmp).Size(18, 18).Fit(ui.Contain)
					} else {
						ui.Icon(ctx, viewerBrandSVG).Size(15, 15).TextColor(pal.accent)
					}
				})

			name := "Fancun 看图"
			if img != nil && img.Path != "" {
				name = filepath.Base(img.Path)
			}
			ui.Text(ctx, name).
				FontSize(12.5).
				FontWeight(600).
				TextColor(pal.text).
				SingleLine().
				Ellipsis("…").
				MaxWidth(260).
				DragWindow()

			if img != nil {
				if total > 0 && idx >= 0 {
					metaPill(ctx, pal, fmt.Sprintf("%d / %d", idx+1, total), true)
				}
				metaPill(ctx, pal, fmt.Sprintf("%d×%d", img.Width, img.Height), false)
				if img.FileSize > 0 {
					metaPill(ctx, pal, imageviewer.FormatFileSize(img.FileSize), false)
				}
				metaPill(ctx, pal, fmt.Sprintf("%d%%", zoomPct), true)
				if img.Format != "" {
					metaPill(ctx, pal, img.Format, false)
				}
			}
		})

		// Draggable spacer
		ui.Box(ctx).Grow(1).MinWidth(20).FillHeight().DragWindow()

		// Right: Quick Pin Always-On-Top (T), Theme toggle, Settings popover, Win11 caption controls
		ui.Row(ctx).FillHeight().AlignItems(ui.Center).Shrink(0).Children(func() {
			// Pin Always-On-Top (T)
			pinEl := ui.Row(ctx).
				Height(24).
				Padding(0, 8).
				Gap(4).
				Radius(5).
				Margin(0, 4, 0, 0).
				AlignItems(ui.Center).
				Cursor(ui.CursorPointer)
			pinColor := pal.textMuted
			pinLabel := "置顶"
			if c.alwaysOnTop {
				pinEl.Background(pal.pinActiveBg)
				pinEl.Border(1, pal.pinActiveText)
				pinColor = pal.pinActiveText
				pinLabel = "已置顶"
			} else if pinEl.Hovered() {
				pinEl.Background(pal.hoverBg)
				pinColor = pal.text
			}
			pinEl.Children(func() {
				icon := lucide.Pin()
				ui.Icon(ctx, icon).Size(13, 13).TextColor(pinColor)
				ui.Text(ctx, pinLabel).FontSize(11.5).FontWeight(boolWeight(c.alwaysOnTop, 600, 400)).TextColor(pinColor).SingleLine()
			})
			if pinEl.Clicked() {
				c.ToggleAlwaysOnTop()
			}

			// Dark / Light theme toggle
			themeIcon := lucide.Sun()
			themeLabel := "切换浅色背景"
			if !c.darkTheme {
				themeIcon = lucide.Moon()
				themeLabel = "切换深色背景"
			}
			if titleIconBtn(ctx, pal, themeIcon, themeLabel, false).Clicked() {
				c.darkTheme = !c.darkTheme
			}

			// Settings / Default Photo Viewer popover
			settingsBtn := titleIconBtn(ctx, pal, lucide.Settings(), "默认看图设置", c.settingsOpen)
			if settingsBtn.Clicked() {
				c.settingsOpen = !c.settingsOpen
				if c.settingsOpen {
					c.refreshShellAssocStatus()
				}
			}
			ui.PopoverBase(ctx, settingsBtn, &c.settingsOpen, func(panel ui.Element) {
				panel.AttachTo(settingsBtn, ui.AnchorBottomRight, ui.AnchorTopRight).Margin(4, 0, 0, 0)
				panel.Transition(motion.Toward(motion.Popup(), motion.Bottom))
				panel.AttachedOrigin().
					Width(340).
					Padding(14).
					Gap(10).
					Radius(8).
					Background(pal.chromeBg).
					Border(1, pal.border).
					TextColor(pal.text)
				tk.Elevate(panel, theme.BoxShadowSecondary)
				panel.Children(func() {
					c.renderSettingsPopoverContent(ctx, pal)
				})
			})

			// Small divider before window controls
			ui.Box(ctx).Width(1).Height(16).Margin(0, 4, 0, 6).Background(pal.border).Shrink(0)

			// Minimize
			if captionBtn(ctx, pal, winMinSVG, "最小化", false).Clicked() {
				if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
					win.Minimize()
				}
			}

			// Maximize / Restore (with Windows 11 Snap Layouts)
			maxIcon, maxLabel := winMaxSVG, "最大化"
			if isMax {
				maxIcon, maxLabel = winRestSVG, "还原"
			}
			if captionBtn(ctx, pal, maxIcon, maxLabel, false).MaximizeButton().Clicked() {
				if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
					if isMax {
						win.Unmaximize()
						c.setMaximized(false)
					} else {
						win.Maximize()
						c.setMaximized(true)
					}
				}
			}

			// Close
			if captionBtn(ctx, pal, winCloseSVG, "关闭", true).Clicked() {
				if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
					win.Close()
				}
			}
		})
	})
}

func (c *Controller) renderSettingsPopoverContent(ctx *ui.Context, pal *viewerPalette) {
	if !c.assocLoaded {
		c.refreshShellAssocStatus()
	}
	st := c.assocStatus

	ui.Row(ctx).AlignItems(ui.Center).Children(func() {
		ui.Text(ctx, "看图与系统默认应用").FontSize(13.5).FontWeight(700).TextColor(pal.text).Grow(1)
		if titleIconBtn(ctx, pal, lucide.X(), "关闭", false).Clicked() {
			c.settingsOpen = false
		}
	})
	ui.Box(ctx).Height(1).FillWidth().Background(pal.border)

	if !st.Supported {
		ui.Text(ctx, "仅在 Windows 系统上支持注册资源管理器右键菜单与默认照片查看器。").
			FontSize(12).TextColor(pal.textMuted)
		return
	}

	// Row 1: Explorer Right-Click Menu
	ui.Row(ctx).Padding(8, 10).Gap(8).Radius(6).Background(pal.surfaceBg).Border(1, pal.border).AlignItems(ui.Center).Children(func() {
		ui.Column(ctx).Gap(2).Grow(1).MinWidth(0).Children(func() {
			ui.Text(ctx, "图片右键菜单").FontSize(12.5).FontWeight(600).TextColor(pal.text).SingleLine()
			ui.Text(ctx, "显示「使用 Fancun 看图打开」").FontSize(11).TextColor(pal.textMuted).SingleLine()
		})
		lbl, v := "启用", action.Primary
		if st.ContextMenuRegistered {
			lbl, v = "移除", action.Default
		}
		if action.Button(ctx, lbl, action.ButtonProps{Size: theme.Small, Variant: v}).Clicked() {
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
		}
	})

	// Row 2: Open With & Default Photo Viewer Registration
	ui.Row(ctx).Padding(8, 10).Gap(8).Radius(6).Background(pal.surfaceBg).Border(1, pal.border).AlignItems(ui.Center).Children(func() {
		ui.Column(ctx).Gap(2).Grow(1).MinWidth(0).Children(func() {
			ui.Text(ctx, "默认看图 / 打开方式").FontSize(12.5).FontWeight(600).TextColor(pal.text).SingleLine()
			ui.Text(ctx, "注册 PNG/JPG/WebP/AVIF/SVG 等").FontSize(11).TextColor(pal.textMuted).SingleLine()
		})
		lbl, v := "注册", action.Primary
		if st.DefaultAppRegistered {
			lbl, v = "移除", action.Default
		}
		if action.Button(ctx, lbl, action.ButtonProps{Size: theme.Small, Variant: v}).Clicked() {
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
		}
	})

	// Row 3: Open Windows Default Apps settings
	if action.Button(ctx, "打开系统默认应用设置", action.ButtonProps{
		Size:    theme.Small,
		Variant: action.Default,
	}).FillWidth().Clicked() {
		if !st.DefaultAppRegistered {
			_ = imageviewer.RegisterShellIntegration("", "", false, true)
			c.refreshShellAssocStatus()
		}
		c.openExternalURL("ms-settings:defaultapps")
	}
}

func (c *Controller) renderViewport(ctx *ui.Context, pal *viewerPalette, dragOver bool) {
	img := c.currentImage()

	// Determine contextual cursor for the canvas
	cursor := ui.CursorDefault
	if c.draggingDivider || (c.compareMode && c.canvasHovered && c.nearCompareDivider(c.hoverX)) {
		cursor = ui.CursorResizeEW
	} else if c.annotateMode && c.activeTool != imageviewer.ToolNone && img != nil {
		cursor = ui.CursorCrosshair
	} else if c.panning {
		cursor = ui.CursorGrabbing
	} else if img != nil {
		cursor = ui.CursorGrab
	}

	viewport := ui.Box(ctx).
		Grow(1).
		FillWidth().
		Clip().
		Cursor(cursor).
		HandleInput(c.handleCanvasInput).
		Draw(func(p *ui.Painter, bounds ui.Rect) {
			c.drawCanvas(p, bounds, pal)
		})

	viewport.Children(func() {
		// Empty state when no image is loaded
		if img == nil {
			ui.Column(ctx).
				Absolute().Top(0).Bottom(0).Left(0).Right(0).
				AlignItems(ui.Center).
				Justify(ui.Center).
				Gap(12).
				Children(func() {
					ui.Box(ctx).
						Width(64).Height(64).Radius(16).
						Background(pal.surfaceBg).
						Border(1, pal.border).
						AlignItems(ui.Center).Justify(ui.Center).
						Children(func() {
							ui.Icon(ctx, lucide.Image()).Size(30, 30).TextColor(pal.accent)
						})

					ui.Text(ctx, "拖放图片到此处，或点击打开").
						FontSize(15).FontWeight(600).TextColor(pal.text)

					ui.Text(ctx, "支持 PNG / JPG / WebP / AVIF / GIF / SVG / BMP / ICO / TIFF · 拖放 2 张图片立即双图对比").
						FontSize(12).TextColor(pal.textMuted)

					if c.loadErr != "" {
						ui.Text(ctx, "加载失败："+c.loadErr).FontSize(12).TextColor(ui.RGB(0xF8, 0x51, 0x49))
					}

					if action.Button(ctx, "打开图片", action.ButtonProps{
						Variant: action.Primary,
					}).Clicked() {
						c.openFileDialog(false)
					}
				})
		}

		// File drag-over visual drop target feedback
		if dragOver {
			ui.Column(ctx).
				Absolute().Top(12).Bottom(12).Left(12).Right(12).
				Radius(12).
				Background(ui.RGBA(0x2F, 0x81, 0xF7, 0.12)).
				Border(2, pal.accent).
				AlignItems(ui.Center).
				Justify(ui.Center).
				PassThrough().
				Children(func() {
					hint := "松开以打开图片 · 拖入 2 张图片进入双图卷帘对比"
					if c.compareMode && img != nil {
						hint = "松开以替换对比图 B（拖入 2 张可同时替换 A / B）"
					}
					ui.Box(ctx).Padding(10, 18).Radius(8).Background(pal.badgeBg).Border(1, pal.accent).Children(func() {
						ui.Text(ctx, hint).FontSize(13).FontWeight(600).TextColor(pal.text).SingleLine()
					})
				})
		}
	})
}

func (c *Controller) renderAnnotationBar(ctx *ui.Context, pal *viewerPalette) {
	ui.Row(ctx).
		Height(40).
		Padding(0, 12).
		Gap(8).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Background(pal.chromeBg).
		Shrink(0).
		Children(func() {
			// Tool buttons
			tools := []struct {
				tool  imageviewer.AnnotationTool
				icon  *ui.SVG
				label string
			}{
				{imageviewer.ToolRect, lucide.Square(), "矩形"},
				{imageviewer.ToolCircle, lucide.Circle(), "椭圆"},
				{imageviewer.ToolArrow, lucide.ArrowUpRight(), "箭头"},
				{imageviewer.ToolMosaic, lucide.Grid3X3(), "马赛克"},
			}
			for _, item := range tools {
				item := item
				if toolTextBtn(ctx, pal, item.icon, item.label, c.activeTool == item.tool).Clicked() {
					c.activeTool = item.tool
				}
			}

			barDivider(ctx, pal)

			// Color dots
			ui.Row(ctx).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				for _, col := range imageviewer.PaletteColors {
					col := col
					selected := col == c.activeColor
					dot := ui.Box(ctx).
						Width(18).Height(18).Radius(9).
						Background(ui.Color{R: col.R, G: col.G, B: col.B, A: col.A}).
						Cursor(ui.CursorPointer)
					if selected {
						dot.Border(2, pal.accent)
					} else {
						dot.Border(1, pal.border)
					}
					if dot.Clicked() {
						c.activeColor = col
					}
				}
			})

			barDivider(ctx, pal)

			// Stroke thickness presets
			ui.Row(ctx).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				for _, sw := range imageviewer.StrokeWidthPresets {
					sw := sw
					active := c.activeStroke == sw
					el := ui.Box(ctx).
						Width(26).Height(24).Radius(5).
						AlignItems(ui.Center).Justify(ui.Center).
						Cursor(ui.CursorPointer)
					if active {
						el.Background(pal.activeBg).Border(1, pal.accent)
					} else if el.Hovered() {
						el.Background(pal.hoverBg)
					}
					el.Children(func() {
						dotSize := sw + 3
						ui.Box(ctx).Width(dotSize).Height(dotSize).Radius(dotSize * 0.5).Background(pal.text)
					})
					if el.Clicked() {
						c.activeStroke = sw
					}
				}
			})

			barDivider(ctx, pal)

			// Undo & Clear
			hasAnn := c.annotations.Len() > 0
			undoBtn := toolTextBtn(ctx, pal, lucide.Undo2(), fmt.Sprintf("撤销 (%d)", c.annotations.Len()), false)
			if undoBtn.Clicked() && hasAnn {
				c.annotations.Undo()
			}
			if toolTextBtn(ctx, pal, lucide.Trash2(), "清空", false).Clicked() && hasAnn {
				c.annotations.Clear()
			}

			barDivider(ctx, pal)

			if toolTextBtn(ctx, pal, lucide.Copy(), "复制图片", false).Clicked() {
				c.copyCurrentImage()
			}
			if toolTextBtn(ctx, pal, lucide.Save(), "保存副本", false).Clicked() {
				c.saveCopyDialog()
			}
			if toolTextBtn(ctx, pal, lucide.Check(), "完成", true).Clicked() {
				c.annotateMode = false
				c.draftAnn = nil
			}
		})
}

func (c *Controller) renderBottomBar(ctx *ui.Context, pal *viewerPalette) {
	img := c.currentImage()
	hasImg := img != nil
	_, _, total := c.nav.Current()
	canNav := total > 1

	ui.Row(ctx).
		Height(42).
		Padding(0, 12).
		Gap(6).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Background(pal.chromeBg).
		Shrink(0).
		Children(func() {
			// Prev / Next
			if barIconBtn(ctx, pal, lucide.ChevronLeft(), "上一张", false, !canNav).Clicked() && canNav {
				c.stepSibling(-1)
			}
			if barIconBtn(ctx, pal, lucide.ChevronRight(), "下一张", false, !canNav).Clicked() && canNav {
				c.stepSibling(1)
			}

			barDivider(ctx, pal)

			// Zoom out / Fit <-> 1:1 / Zoom in
			if barIconBtn(ctx, pal, lucide.ZoomOut(), "缩小", false, !hasImg).Clicked() && hasImg {
				c.zoomByStep(0.8)
			}
			fitLabel := "1:1"
			if !c.fitMode {
				fitLabel = "适应"
			}
			if toolTextBtn(ctx, pal, nil, fitLabel, !c.fitMode).Clicked() && hasImg {
				c.toggleFitOrActual()
			}
			if barIconBtn(ctx, pal, lucide.ZoomIn(), "放大", false, !hasImg).Clicked() && hasImg {
				c.zoomByStep(1.25)
			}

			barDivider(ctx, pal)

			// Rotate & Flip
			if barIconBtn(ctx, pal, lucide.RotateCcw(), "逆时针旋转 90°", false, !hasImg).Clicked() && hasImg {
				c.rotateBy(-90)
			}
			if barIconBtn(ctx, pal, lucide.RotateCw(), "顺时针旋转 90°", false, !hasImg).Clicked() && hasImg {
				c.rotateBy(90)
			}
			if barIconBtn(ctx, pal, lucide.FlipHorizontal2(), "水平翻转", c.flipH, !hasImg).Clicked() && hasImg {
				c.toggleFlipH()
			}
			if barIconBtn(ctx, pal, lucide.FlipVertical2(), "垂直翻转", c.flipV, !hasImg).Clicked() && hasImg {
				c.toggleFlipV()
			}

			barDivider(ctx, pal)

			// Filmstrip Thumbnails toggle (B)
			if toolTextBtn(ctx, pal, lucide.Images(), "缩略图", c.showThumbnails).Clicked() {
				c.toggleThumbnails()
			}

			// Annotate Mode (A)
			if toolTextBtn(ctx, pal, lucide.Pencil(), "标注", c.annotateMode).Clicked() {
				c.toggleAnnotateMode()
			}

			// Dual-Image Curtain Compare Mode (C)
			if toolTextBtn(ctx, pal, lucide.Columns2(), "对比", c.compareMode).Clicked() {
				c.toggleCompareMode()
			}
			if c.compareMode {
				if toolTextBtn(ctx, pal, lucide.FolderOpen(), "选择图 B", false).Clicked() {
					c.openFileDialog(true)
				}
			}

			barDivider(ctx, pal)

			// Copy & Save Copy & Open
			if barIconBtn(ctx, pal, lucide.Copy(), "复制图片", false, !hasImg).Clicked() && hasImg {
				c.copyCurrentImage()
			}
			if barIconBtn(ctx, pal, lucide.Save(), "保存副本", false, !hasImg).Clicked() && hasImg {
				c.saveCopyDialog()
			}
			if barIconBtn(ctx, pal, lucide.FolderOpen(), "打开图片", false, false).Clicked() {
				c.openFileDialog(false)
			}
		})
}

func metaPill(ctx *ui.Context, pal *viewerPalette, text string, highlight bool) {
	bg := pal.surfaceBg
	fg := pal.textMuted
	if highlight {
		fg = pal.text
	}
	ui.Box(ctx).
		Height(20).
		Padding(0, 6).
		Radius(4).
		Background(bg).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Shrink(0).
		DragWindow().
		Children(func() {
			ui.Text(ctx, text).Font("monospace").FontSize(11).TextColor(fg).SingleLine()
		})
}

func barDivider(ctx *ui.Context, pal *viewerPalette) {
	ui.Box(ctx).Width(1).Height(18).Margin(0, 2).Background(pal.border).Shrink(0)
}

func titleIconBtn(ctx *ui.Context, pal *viewerPalette, icon *ui.SVG, label string, active bool) ui.Element {
	btn := ui.ButtonBase(ctx).
		Width(28).Height(24).Radius(5).
		Label(label).
		AlignItems(ui.Center).Justify(ui.Center).
		Shrink(0).
		Cursor(ui.CursorPointer)
	fg := pal.textMuted
	if active {
		btn.Background(pal.activeBg)
		fg = pal.accent
	} else if btn.Hovered() {
		btn.Background(pal.hoverBg)
		fg = pal.text
	}
	btn.Children(func() {
		ui.Icon(ctx, icon).Size(14, 14).TextColor(fg)
	})
	return btn
}

func barIconBtn(ctx *ui.Context, pal *viewerPalette, icon *ui.SVG, label string, active, disabled bool) ui.Element {
	btn := ui.ButtonBase(ctx).
		Width(30).Height(28).Radius(6).
		Label(label).
		AlignItems(ui.Center).Justify(ui.Center).
		Shrink(0)
	fg := pal.text
	if disabled {
		fg = pal.border
	} else {
		btn.Cursor(ui.CursorPointer)
		if active {
			btn.Background(pal.activeBg).Border(1, pal.accent)
			fg = pal.accent
		} else if btn.Hovered() {
			btn.Background(pal.hoverBg)
		}
	}
	btn.Children(func() {
		ui.Icon(ctx, icon).Size(15, 15).TextColor(fg)
	})
	return btn
}

func toolTextBtn(ctx *ui.Context, pal *viewerPalette, icon *ui.SVG, label string, active bool) ui.Element {
	btn := ui.ButtonBase(ctx).
		Height(28).
		Padding(0, 9).
		Gap(5).
		Radius(6).
		Label(label).
		AlignItems(ui.Center).Justify(ui.Center).
		Shrink(0).
		Cursor(ui.CursorPointer)
	fg := pal.text
	if active {
		btn.Background(pal.activeBg).Border(1, pal.accent)
		fg = pal.accent
	} else if btn.Hovered() {
		btn.Background(pal.hoverBg)
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(ctx, icon).Size(14, 14).TextColor(fg)
		}
		ui.Text(ctx, label).FontSize(12).FontWeight(boolWeight(active, 600, 400)).TextColor(fg).SingleLine()
	})
	return btn
}

func captionBtn(ctx *ui.Context, pal *viewerPalette, icon *ui.SVG, label string, danger bool) ui.Element {
	btn := ui.ButtonBase(ctx).
		Width(44).
		FillHeight().
		Label(label).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Shrink(0)
	fg := pal.text
	if btn.Hovered() {
		if danger {
			btn.Background(ui.RGB(0xE8, 0x11, 0x23))
			fg = ui.RGB(0xFF, 0xFF, 0xFF)
		} else {
			btn.Background(pal.hoverBg)
		}
	}
	btn.Children(func() {
		ui.Icon(ctx, icon).Size(11, 11).TextColor(fg)
	})
	return btn
}

func boolWeight(cond bool, whenTrue, whenFalse int) int {
	if cond {
		return whenTrue
	}
	return whenFalse
}
