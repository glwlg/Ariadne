package imageviewerui

import (
	"image"
	"image/color"
	"math"
	"path/filepath"
	"time"

	"fancun/internal/imageviewer"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	minZoomFactor     = 0.05 // 5%
	maxZoomFactor     = 32.0 // 3200%
	pixelatedZoomGate = 2.5  // >= 250% switches to pixelated sampling
	dividerHitMargin  = 14.0
)

func clampZoom(z float32) float32 {
	if z < minZoomFactor {
		return minZoomFactor
	}
	if z > maxZoomFactor {
		return maxZoomFactor
	}
	return z
}

func clamp01f(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func colorFromRGBA(c color.RGBA) s.Color {
	return s.RGBA(c.R, c.G, c.B, float32(c.A)/255.0)
}

func (c *Controller) orientedSize(img *imageviewer.DecodedImage) (float32, float32) {
	if img == nil || img.Width <= 0 || img.Height <= 0 {
		return 1, 1
	}
	w, h := float32(img.Width), float32(img.Height)
	deg := ((c.rotateDeg % 360) + 360) % 360
	if deg == 90 || deg == 270 {
		return h, w
	}
	return w, h
}

func (c *Controller) fitScaleFor(canvas ui.Rect, img *imageviewer.DecodedImage) float32 {
	if img == nil || canvas.W <= 0 || canvas.H <= 0 {
		return 1.0
	}
	ow, oh := c.orientedSize(img)
	availW := max(float32(32), canvas.W-36)
	availH := max(float32(32), canvas.H-36)
	sc := min(availW/ow, availH/oh)
	if sc > 8.0 {
		sc = 8.0
	}
	return clampZoom(sc)
}

func (c *Controller) effectiveZoom(canvas ui.Rect, img *imageviewer.DecodedImage) float32 {
	if c.fitMode {
		return c.fitScaleFor(canvas, img)
	}
	return clampZoom(c.zoom)
}

// viewTransformForAngle builds a projective transform starting strictly from ui.Identity
// (in mygo 1.0 a zero ui.Matrix collapses the plane!).
func (c *Controller) viewTransformForAngle(rotDeg float32) ui.Matrix {
	m := ui.Identity
	sx, sy := float32(1), float32(1)
	if c.flipH {
		sx = -1
	}
	if c.flipV {
		sy = -1
	}
	if sx != 1 || sy != 1 {
		m = m.Then(ui.Scaling(sx, sy))
	}
	normRot := float32(math.Mod(float64(rotDeg), 360.0))
	if math.Abs(float64(normRot)) > 0.05 && math.Abs(float64(math.Abs(float64(normRot))-360.0)) > 0.05 {
		m = m.Then(ui.Rotation(rotDeg))
	}
	return m
}

func (c *Controller) hasTransformForAngle(rotDeg float32) bool {
	if c.flipH || c.flipV {
		return true
	}
	normRot := math.Mod(float64(rotDeg), 360.0)
	if normRot < 0 {
		normRot += 360
	}
	return normRot > 0.05 && normRot < 359.95
}

func (c *Controller) hasTransform() bool {
	return c.flipH || c.flipV || (((c.rotateDeg % 360) + 360) % 360) != 0
}

// localToImageCoords converts canvas-local pointer coordinates (lx, ly) into original
// unrotated image pixel coordinates (ix, iy).
func (c *Controller) localToImageCoords(lx, ly float32) (float32, float32, bool) {
	img := c.currentImage()
	if img == nil || c.canvasRect.W <= 0 || c.canvasRect.H <= 0 {
		return 0, 0, false
	}
	zoom := c.effectiveZoom(c.canvasRect, img)
	if zoom <= 0 {
		return 0, 0, false
	}
	dx := lx - (c.canvasRect.W*0.5 + c.panX)
	dy := ly - (c.canvasRect.H*0.5 + c.panY)

	deg := ((c.rotateDeg % 360) + 360) % 360
	switch deg {
	case 90:
		dx, dy = dy, -dx
	case 180:
		dx, dy = -dx, -dy
	case 270:
		dx, dy = -dy, dx
	}
	if c.flipH {
		dx = -dx
	}
	if c.flipV {
		dy = -dy
	}

	ix := dx/zoom + float32(img.Width)*0.5
	iy := dy/zoom + float32(img.Height)*0.5
	return ix, iy, true
}

func (c *Controller) nearCompareDivider(lx float32) bool {
	if !c.compareMode || c.canvasRect.W <= 0 {
		return false
	}
	divX := c.canvasRect.W * c.compareSplit
	return math.Abs(float64(lx-divX)) <= dividerHitMargin
}

func (c *Controller) currentCanvasCursor() s.CursorShape {
	img := c.currentImage()
	switch {
	case c.draggingDivider || (c.compareMode && c.canvasHovered && c.nearCompareDivider(c.hoverX)):
		return s.CursorResizeEW
	case c.annotateMode && c.activeTool != imageviewer.ToolNone && img != nil:
		return s.CursorCrosshair
	case c.panning:
		return s.CursorGrabbing
	case img != nil:
		return s.CursorGrab
	default:
		return s.CursorDefault
	}
}

func (c *Controller) syncCanvasCursor() {
	c.canvasCursorSig.Set(c.currentCanvasCursor())
}

func (c *Controller) handleCanvasScroll(ev ui.ScrollEvent) bool {
	img := c.currentImage()
	if img == nil {
		return false
	}
	// Precision trackpad (macOS / Windows Precision Touchpad):
	// 2-finger drag pans smoothly, while Ctrl/Cmd+scroll zooms around cursor!
	if ev.Precise && (ev.Mods&(ui.Ctrl|ui.Cmd)) == 0 {
		if ev.DX == 0 && ev.DY == 0 {
			return false
		}
		if c.fitMode {
			c.zoom = c.effectiveZoom(c.canvasRect, img)
			c.fitMode = false
		}
		c.panX += ev.DX
		c.panY += ev.DY
		c.animPanX = c.panX
		c.animPanY = c.panY
		c.syncZoomBadgeOnUI()
		c.repaintCanvas()
		return true
	}

	if ev.DY == 0 {
		return false
	}
	// Plain discrete mouse wheel (or Ctrl/Cmd+precise scroll) zooms smoothly around cursor!
	factor := float32(math.Pow(1.15, float64(-ev.DY)/40.0))
	c.zoomAroundCanvasLocal(factor, ev.X, ev.Y)
	return true
}

func (c *Controller) handleCanvasPinch(ev ui.Pinch) {
	img := c.currentImage()
	if img == nil || ev.Scale <= 0 {
		return
	}
	c.zoomAroundCanvasLocal(ev.Scale, ev.X, ev.Y)
}

func (c *Controller) handleCanvasPointer(ev ui.PointerEvent) {
	img := c.currentImage()

	switch ev.Kind {
	case ui.PointerMove:
		c.hoverX, c.hoverY = ev.X, ev.Y
		c.canvasHovered = true

		if c.draggingDivider {
			if c.canvasRect.W > 0 {
				c.compareSplit = clamp01f(ev.X / c.canvasRect.W)
				c.repaintCanvas()
			}
			c.syncCanvasCursor()
			return
		}
		if c.draftAnn != nil {
			if ix, iy, ok := c.localToImageCoords(ev.X, ev.Y); ok {
				c.draftAnn.X1 = ix
				c.draftAnn.Y1 = iy
				c.repaintCanvas()
			}
			c.syncCanvasCursor()
			return
		}
		if c.panning {
			c.panX = c.panOriginX + (ev.X - c.panStartX)
			c.panY = c.panOriginY + (ev.Y - c.panStartY)
			c.animPanX = c.panX
			c.animPanY = c.panY
			c.repaintCanvas()
			c.syncCanvasCursor()
			return
		}
		c.syncCanvasCursor()

	case ui.PointerPress:
		if ev.Button != 0 {
			return
		}
		c.hoverX, c.hoverY = ev.X, ev.Y
		c.canvasHovered = true

		if c.compareMode && c.nearCompareDivider(ev.X) {
			c.draggingDivider = true
			c.syncCanvasCursor()
			return
		}
		if img == nil {
			return
		}

		// Annotate mode starts a live stroke
		if c.annotateMode && c.activeTool != imageviewer.ToolNone && !c.compareMode {
			if ix, iy, ok := c.localToImageCoords(ev.X, ev.Y); ok {
				c.draftAnn = &imageviewer.Annotation{
					Tool:        c.activeTool,
					X0:          ix,
					Y0:          iy,
					X1:          ix,
					Y1:          iy,
					Color:       c.activeColor,
					StrokeWidth: c.activeStroke,
					MosaicBlock: imageviewer.DefaultMosaicBlock,
				}
				c.repaintCanvas()
				return
			}
		}

		// Double-click toggles Fit-to-Window <-> 1:1 original pixels
		if ev.Clicks >= 2 {
			c.toggleFitOrActual()
			return
		}

		// Left-drag pans the canvas
		c.panning = true
		c.panStartX = ev.X
		c.panStartY = ev.Y
		c.panOriginX = c.panX
		c.panOriginY = c.panY
		if c.fitMode {
			c.zoom = c.effectiveZoom(c.canvasRect, img)
			c.fitMode = false
			c.syncZoomBadgeOnUI()
		}
		c.syncCanvasCursor()

	case ui.PointerRelease, ui.PointerCancel:
		canceled := ev.Kind == ui.PointerCancel
		if c.draggingDivider {
			c.draggingDivider = false
			c.syncCanvasCursor()
			return
		}
		if c.draftAnn != nil {
			ann := *c.draftAnn
			c.draftAnn = nil
			if !canceled && !ann.IsDegenerate() {
				c.annotations.Add(ann)
				c.syncAnnotationSignalsOnUI()
			}
			c.repaintCanvas()
			return
		}
		if c.panning {
			c.panning = false
			c.syncCanvasCursor()
		}
	}
}

// zoomAroundCanvasLocal zooms smoothly around canvas-local cursor point (lx, ly)
// so the exact pixel under the cursor remains stationary.
func (c *Controller) zoomAroundCanvasLocal(factor, lx, ly float32) {
	img := c.currentImage()
	if img == nil || factor <= 0 {
		return
	}
	oldZoom := c.effectiveZoom(c.canvasRect, img)
	newZoom := clampZoom(oldZoom * factor)
	if math.Abs(float64(newZoom-oldZoom)) < 1e-4 {
		c.fitMode = false
		c.zoom = newZoom
		c.syncZoomBadgeOnUI()
		c.startFrameLoop()
		return
	}
	ratio := newZoom / oldZoom
	centerX := c.canvasRect.W * 0.5
	centerY := c.canvasRect.H * 0.5
	dx := lx - (centerX + c.panX)
	dy := ly - (centerY + c.panY)
	c.panX = lx - centerX - dx*ratio
	c.panY = ly - centerY - dy*ratio
	c.zoom = newZoom
	c.fitMode = false
	c.syncZoomBadgeOnUI()
	c.startFrameLoop()
	c.repaintCanvas()
}

// stepFrameAnimation advances smooth logarithmic zoom/pan/rotation interpolation and
// animated GIF / streaming APNG frame playback inside ui.OnFrame (0% idle CPU when settled).
func (c *Controller) stepFrameAnimation(f ui.Frame) bool {
	c.mu.Lock()
	img := c.current
	curSeq := c.loadSeq
	c.mu.Unlock()
	if img == nil {
		return false
	}

	needMore := false
	needRepaint := false

	// Deferred CPU pixel release 1 frame after GPU texture upload so resident RAM stays minimal.
	if !img.IsSVG && curSeq > 0 && c.renderedCurrentSeq == curSeq && c.releasedCurrentSeq != curSeq {
		if !c.annotateMode {
			img.ReleasePixels()
			c.releasedCurrentSeq = curSeq
		}
	}

	// Animated GIF / streaming GIF & APNG playback
	if img.IsAnimated() {
		now := f.Now
		if c.gifLastTick.IsZero() {
			c.gifLastTick = now
		}
		var delay time.Duration
		if img.IsStreamingAnimated() {
			delay = img.CurrentFrameDelay()
			if delay < 20*time.Millisecond {
				delay = 100 * time.Millisecond
			}
			if now.Sub(c.gifLastTick) >= delay {
				if _, ok := img.StepAnimationFrame(); ok {
					c.gifFrameIdx++
					needRepaint = true
				}
				c.gifLastTick = now
			}
		} else if len(img.Delays) > 0 {
			idx := c.gifFrameIdx % len(img.Delays)
			delay = img.Delays[idx]
			if delay < 20*time.Millisecond {
				delay = 100 * time.Millisecond
			}
			if now.Sub(c.gifLastTick) >= delay {
				c.gifFrameIdx = (c.gifFrameIdx + 1) % len(img.Delays)
				c.gifLastTick = now
				needRepaint = true
			}
		}
		needMore = true
	}

	// Smooth critically-damped viewport interpolation (logarithmic zoom, pan, 90° rotation)
	bounds := c.canvasRect
	if bounds.W > 0 && bounds.H > 0 {
		targetZoom := c.effectiveZoom(bounds, img)
		targetPanX := c.panX
		targetPanY := c.panY
		targetRot := float32(c.rotateDeg)

		if !c.animInit || c.animSeq != curSeq {
			c.animZoom = targetZoom
			c.animPanX = targetPanX
			c.animPanY = targetPanY
			c.animRotDeg = targetRot
			c.animSeq = curSeq
			c.animInit = true
			needRepaint = true
		} else {
			dt := f.Delta.Seconds()
			if dt <= 0 || dt > 0.05 {
				dt = 0.016
			}
			k := float64(1.0 - math.Exp(-18.0*dt))
			kf := float32(k)

			if c.panning {
				c.animPanX = targetPanX
				c.animPanY = targetPanY
			}

			// Logarithmic zoom interpolation feels perceptually uniform from 5% to 3200%!
			if c.animZoom <= 0 {
				c.animZoom = targetZoom
			}
			lnCur := math.Log(float64(c.animZoom))
			lnTgt := math.Log(float64(targetZoom))
			if math.Abs(lnTgt-lnCur) < 0.001 {
				if c.animZoom != targetZoom {
					c.animZoom = targetZoom
					needRepaint = true
				}
			} else {
				c.animZoom = float32(math.Exp(lnCur + (lnTgt-lnCur)*k))
				needMore = true
				needRepaint = true
			}

			dpx := targetPanX - c.animPanX
			dpy := targetPanY - c.animPanY
			if math.Abs(float64(dpx)) < 0.35 && math.Abs(float64(dpy)) < 0.35 {
				if c.animPanX != targetPanX || c.animPanY != targetPanY {
					c.animPanX = targetPanX
					c.animPanY = targetPanY
					needRepaint = true
				}
			} else {
				c.animPanX += dpx * kf
				c.animPanY += dpy * kf
				needMore = true
				needRepaint = true
			}

			dRot := targetRot - c.animRotDeg
			for dRot > 180 {
				dRot -= 360
			}
			for dRot < -180 {
				dRot += 360
			}
			if math.Abs(float64(dRot)) < 0.25 {
				if c.animRotDeg != targetRot {
					c.animRotDeg = targetRot
					needRepaint = true
				}
			} else {
				c.animRotDeg += dRot * kf
				needMore = true
				needRepaint = true
			}
		}
	}

	if needRepaint {
		c.repaintCanvas()
	}
	return needMore
}

// drawCanvas paints the viewport using ONLY non-subscribing state (zero signal .Get() calls!).
func (c *Controller) drawCanvas(p *ui.Painter, bounds ui.Rect) {
	c.canvasRect = bounds
	pal := paletteFor(c.darkThemeSig.Peek())
	p.Fill(bounds, pal.canvasBg, 0)

	c.mu.Lock()
	imgA := c.current
	curSeq := c.loadSeq
	c.mu.Unlock()
	if imgA == nil {
		return
	}

	if !imgA.IsSVG && curSeq > 0 && c.renderedCurrentSeq != curSeq {
		c.renderedCurrentSeq = curSeq
	}

	targetZoom := c.effectiveZoom(bounds, imgA)
	if !c.animInit || c.animSeq != curSeq {
		c.animZoom = targetZoom
		c.animPanX = c.panX
		c.animPanY = c.panY
		c.animRotDeg = float32(c.rotateDeg)
		c.animSeq = curSeq
		c.animInit = true
	}

	zoom := c.animZoom
	if zoom <= 0 {
		zoom = targetZoom
	}
	w := float32(imgA.Width) * zoom
	h := float32(imgA.Height) * zoom
	cx := bounds.X + bounds.W*0.5 + c.animPanX
	cy := bounds.Y + bounds.H*0.5 + c.animPanY
	dstA := ui.Rect{
		X: cx - w*0.5,
		Y: cy - h*0.5,
		W: w,
		H: h,
	}
	pixelated := zoom >= pixelatedZoomGate

	if c.compareMode {
		c.drawCompareCanvas(p, bounds, imgA, dstA, cx, cy, zoom, pixelated, pal)
		return
	}

	c.drawSingleImage(p, bounds, imgA, dstA, cx, cy, zoom, pixelated, pal, true)
}

func (c *Controller) drawSingleImage(
	p *ui.Painter,
	clipRect ui.Rect,
	img *imageviewer.DecodedImage,
	dst ui.Rect,
	cx, cy, zoom float32,
	pixelated bool,
	pal *viewerPalette,
	drawAnnotations bool,
) {
	renderInner := func() {
		drawCheckerboard(p, dst, clipRect, pal.checkerA, pal.checkerB)

		if img.IsSVG && img.SVG != nil {
			p.Image(img.SVG, dst, ui.FillBox)
		} else if bmp := img.BitmapForFrame(c.gifFrameIdx, pixelated); bmp != nil {
			p.Image(bmp, dst, ui.FillBox)
		}

		if drawAnnotations {
			for _, ann := range c.annotations.Items {
				drawAnnotationOverlay(p, dst, zoom, img, ann)
			}
			if c.draftAnn != nil {
				drawAnnotationOverlay(p, dst, zoom, img, *c.draftAnn)
			}
		}
	}

	p.Clip(clipRect, 0, func() {
		if c.hasTransformForAngle(c.animRotDeg) {
			p.Transform(c.viewTransformForAngle(c.animRotDeg).Around(cx, cy), renderInner)
		} else {
			renderInner()
		}
	})
}

func (c *Controller) drawCompareCanvas(
	p *ui.Painter,
	bounds ui.Rect,
	imgA *imageviewer.DecodedImage,
	dstA ui.Rect,
	cx, cy, zoom float32,
	pixelated bool,
	pal *viewerPalette,
) {
	divX := bounds.X + bounds.W*clamp01f(c.compareSplit)
	leftClip := ui.Rect{X: bounds.X, Y: bounds.Y, W: max(0, divX-bounds.X), H: bounds.H}
	rightClip := ui.Rect{X: divX, Y: bounds.Y, W: max(0, bounds.X+bounds.W-divX), H: bounds.H}

	if leftClip.W > 0 {
		c.drawSingleImage(p, leftClip, imgA, dstA, cx, cy, zoom, pixelated, pal, false)
	}

	imgB := c.compareImage()
	if rightClip.W > 0 {
		if imgB != nil {
			dstB := fitRectInside(dstA, float32(imgB.Width), float32(imgB.Height))
			c.drawSingleImage(p, rightClip, imgB, dstB, cx, cy, zoom, pixelated, pal, false)
		} else {
			p.Clip(rightClip, 0, func() {
				p.Fill(rightClip, pal.canvasBg, 0)
			})
		}
	}

	// Vertical curtain divider line (vertical so p.Line is exact)
	p.Line(divX, bounds.Y, divX, bounds.Y+bounds.H, 2, pal.dividerLine)

	handleR := float32(16)
	handleBox := ui.Rect{
		X: divX - handleR,
		Y: bounds.Y + bounds.H*0.5 - handleR,
		W: handleR * 2,
		H: handleR * 2,
	}
	p.Shadow(handleBox, handleR, 0, 2, 8, 0, s.RGBA(0, 0, 0, 0.44))
	p.Fill(handleBox, pal.handleBg, handleR)
	p.Border(handleBox, pal.dividerLine, 1.5, handleR)

	midY := bounds.Y + bounds.H*0.5
	var leftChev, rightChev ui.Path
	leftChev.MoveTo(divX-4, midY-4).LineTo(divX-8, midY).LineTo(divX-4, midY+4)
	rightChev.MoveTo(divX+4, midY-4).LineTo(divX+8, midY).LineTo(divX+4, midY+4)
	p.StrokePath(&leftChev, 1.75, pal.handleFg)
	p.StrokePath(&rightChev, 1.75, pal.handleFg)

	nameA := "图 A"
	if imgA.Path != "" {
		nameA = "A · " + filepath.Base(imgA.Path)
	}
	drawCornerBadge(p, bounds.X+12, bounds.Y+12, nameA, false, pal)

	nameB := "B · 拖入或点击「选择图 B」"
	if imgB != nil && imgB.Path != "" {
		nameB = "B · " + filepath.Base(imgB.Path)
	} else if imgB != nil {
		nameB = "图 B"
	}
	drawCornerBadge(p, bounds.X+bounds.W-12, bounds.Y+12, nameB, true, pal)
}

func fitRectInside(outer ui.Rect, w, h float32) ui.Rect {
	if w <= 0 || h <= 0 || outer.W <= 0 || outer.H <= 0 {
		return outer
	}
	sc := min(outer.W/w, outer.H/h)
	rw, rh := w*sc, h*sc
	return ui.Rect{
		X: outer.X + (outer.W-rw)*0.5,
		Y: outer.Y + (outer.H-rh)*0.5,
		W: rw,
		H: rh,
	}
}

func drawCornerBadge(p *ui.Painter, anchorX, anchorY float32, label string, alignRight bool, pal *viewerPalette) {
	layout := p.ShapeText(label, s.Of(s.FontSize(12)), 260)
	textW := float32(48)
	textH := float32(14)
	if layout != nil {
		textW = layout.Width
		textH = layout.Height
	}
	boxW := min(float32(280), max(float32(64), textW+18))
	boxH := float32(24)
	x := anchorX
	if alignRight {
		x = anchorX - boxW
	}
	r := ui.Rect{X: x, Y: anchorY, W: boxW, H: boxH}
	p.Fill(r, pal.badgeBg, 6)
	p.Border(r, pal.border, 1, 6)
	if layout != nil {
		p.Text(layout, r.X+9, r.Y+(boxH-textH)*0.5, pal.badgeText)
	}
}

func drawCheckerboard(p *ui.Painter, dst, clip ui.Rect, colA, colB s.Color) {
	ix0 := max(dst.X, clip.X)
	iy0 := max(dst.Y, clip.Y)
	ix1 := min(dst.X+dst.W, clip.X+clip.W)
	iy1 := min(dst.Y+dst.H, clip.Y+clip.H)
	if ix1 <= ix0 || iy1 <= iy0 {
		return
	}
	vis := ui.Rect{X: ix0, Y: iy0, W: ix1 - ix0, H: iy1 - iy0}
	p.Fill(vis, colA, 0)

	const tile float32 = 12
	startCol := int(math.Floor(float64((ix0 - dst.X) / tile)))
	endCol := int(math.Ceil(float64((ix1 - dst.X) / tile)))
	startRow := int(math.Floor(float64((iy0 - dst.Y) / tile)))
	endRow := int(math.Ceil(float64((iy1 - dst.Y) / tile)))

	if (endCol-startCol)*(endRow-startRow) > 25000 {
		return
	}
	for row := startRow; row < endRow; row++ {
		ty0 := max(iy0, dst.Y+float32(row)*tile)
		ty1 := min(iy1, dst.Y+float32(row+1)*tile)
		if ty1 <= ty0 {
			continue
		}
		for col := startCol; col < endCol; col++ {
			if (row+col)&1 == 0 {
				continue
			}
			tx0 := max(ix0, dst.X+float32(col)*tile)
			tx1 := min(ix1, dst.X+float32(col+1)*tile)
			if tx1 <= tx0 {
				continue
			}
			p.Fill(ui.Rect{X: tx0, Y: ty0, W: tx1 - tx0, H: ty1 - ty0}, colB, 0)
		}
	}
}

func drawAnnotationOverlay(p *ui.Painter, dst ui.Rect, zoom float32, img *imageviewer.DecodedImage, a imageviewer.Annotation) {
	if a.Tool == imageviewer.ToolNone || a.IsDegenerate() {
		return
	}
	toScreen := func(ix, iy float32) (float32, float32) {
		return dst.X + ix*zoom, dst.Y + iy*zoom
	}
	col := colorFromRGBA(a.Color)
	if a.Color.A == 0 {
		col = colorFromRGBA(imageviewer.PaletteColors[0])
	}
	sw := max(float32(1.5), a.StrokeWidth*zoom)

	switch a.Tool {
	case imageviewer.ToolRect:
		x0, y0, x1, y1 := a.NormalizedRect()
		sx0, sy0 := toScreen(x0, y0)
		sx1, sy1 := toScreen(x1, y1)
		r := ui.Rect{X: sx0, Y: sy0, W: sx1 - sx0, H: sy1 - sy0}
		rad := min(min(r.W, r.H)*0.2, max(float32(3), sw*1.1))
		p.Border(r, col, sw, rad)

	case imageviewer.ToolCircle:
		x0, y0, x1, y1 := a.NormalizedRect()
		sx0, sy0 := toScreen(x0, y0)
		sx1, sy1 := toScreen(x1, y1)
		cx := (sx0 + sx1) * 0.5
		cy := (sy0 + sy1) * 0.5
		rx := (sx1 - sx0) * 0.5
		ry := (sy1 - sy0) * 0.5
		if rx < 1 || ry < 1 {
			return
		}
		const k = 0.55228475
		var path ui.Path
		path.MoveTo(cx+rx, cy)
		path.CubeTo(cx+rx, cy+ry*k, cx+rx*k, cy+ry, cx, cy+ry)
		path.CubeTo(cx-rx*k, cy+ry, cx-rx, cy+ry*k, cx-rx, cy)
		path.CubeTo(cx-rx, cy-ry*k, cx-rx*k, cy-ry, cx, cy-ry)
		path.CubeTo(cx+rx*k, cy-ry, cx+rx, cy-ry*k, cx+rx, cy)
		path.Close()
		p.StrokePath(&path, sw, col)

	case imageviewer.ToolArrow:
		sx0, sy0 := toScreen(a.X0, a.Y0)
		sx1, sy1 := toScreen(a.X1, a.Y1)
		dx, dy := sx1-sx0, sy1-sy0
		length := float32(math.Hypot(float64(dx), float64(dy)))
		if length < 1 {
			return
		}
		ux, uy := dx/length, dy/length
		px, py := -uy, ux
		headLen := max(float32(12), sw*4.0)
		if headLen > length*0.65 {
			headLen = length * 0.65
		}
		headHalfW := headLen * 0.46
		shaftEndX := sx1 - ux*(headLen*0.72)
		shaftEndY := sy1 - uy*(headLen*0.72)
		// p.Line is horizontal/vertical only in mygo 1.0 -> use StrokePolyline for diagonal arrow shafts!
		p.StrokePolyline([][2]float32{{sx0, sy0}, {shaftEndX, shaftEndY}}, sw, col)

		var head ui.Path
		head.MoveTo(sx1, sy1)
		head.LineTo(sx1-ux*headLen+px*headHalfW, sy1-uy*headLen+py*headHalfW)
		head.LineTo(sx1-ux*headLen-px*headHalfW, sy1-uy*headLen-py*headHalfW)
		head.Close()
		p.FillPath(&head, col)

	case imageviewer.ToolMosaic:
		var raw *image.RGBA
		if img != nil {
			raw, _ = img.EnsureRawRGBA()
		}
		drawMosaicPreview(p, dst, zoom, raw, a, false)

	case imageviewer.ToolBlur:
		var raw *image.RGBA
		if img != nil {
			raw, _ = img.EnsureRawRGBA()
		}
		drawMosaicPreview(p, dst, zoom, raw, a, true)
	}
}

func drawMosaicPreview(p *ui.Painter, dst ui.Rect, zoom float32, raw *image.RGBA, a imageviewer.Annotation, softBlur bool) {
	fx0, fy0, fx1, fy1 := a.NormalizedRect()
	block := a.MosaicBlock
	if block < 4 {
		block = imageviewer.DefaultMosaicBlock
	}
	if softBlur {
		block = max(4, block/2)
	}
	if raw == nil {
		sx0, sy0 := dst.X+fx0*zoom, dst.Y+fy0*zoom
		sx1, sy1 := dst.X+fx1*zoom, dst.Y+fy1*zoom
		r := ui.Rect{X: sx0, Y: sy0, W: sx1 - sx0, H: sy1 - sy0}
		if softBlur {
			p.Fill(r, s.RGBA(0x94, 0xA3, 0xB8, 0.72), 4)
			p.Border(r, s.RGBA(0xFF, 0xFF, 0xFF, 0.45), 1, 4)
		} else {
			p.Fill(r, s.RGBA(0x60, 0x60, 0x68, 0.85), 2)
		}
		return
	}
	b := raw.Bounds()
	x0 := max(b.Min.X, int(math.Floor(float64(fx0))))
	y0 := max(b.Min.Y, int(math.Floor(float64(fy0))))
	x1 := min(b.Max.X, int(math.Ceil(float64(fx1))))
	y1 := min(b.Max.Y, int(math.Ceil(float64(fy1))))
	if x1 <= x0 || y1 <= y0 {
		return
	}

	step := block
	for ((x1-x0)/step)*((y1-y0)/step) > 1600 {
		step *= 2
	}
	rad := float32(0)
	if softBlur {
		rad = min(6, float32(step)*zoom*0.35)
	}
	for by := y0; by < y1; by += step {
		byEnd := min(by+step, y1)
		for bx := x0; bx < x1; bx += step {
			bxEnd := min(bx+step, x1)
			col := sampleBlockAverage(raw, bx, by, bxEnd, byEnd)
			rect := ui.Rect{
				X: dst.X + float32(bx)*zoom,
				Y: dst.Y + float32(by)*zoom,
				W: float32(bxEnd-bx) * zoom,
				H: float32(byEnd-by) * zoom,
			}
			p.Fill(rect, colorFromRGBA(col), rad)
		}
	}
	if softBlur {
		outer := ui.Rect{
			X: dst.X + float32(x0)*zoom,
			Y: dst.Y + float32(y0)*zoom,
			W: float32(x1-x0) * zoom,
			H: float32(y1-y0) * zoom,
		}
		p.Border(outer, s.RGBA(255, 255, 255, 0.32), 1, 2)
	}
}

func sampleBlockAverage(raw *image.RGBA, x0, y0, x1, y1 int) color.RGBA {
	var sr, sg, sb, sa uint64
	var cnt uint64
	stepX := max(1, (x1-x0)/4)
	stepY := max(1, (y1-y0)/4)
	for y := y0; y < y1; y += stepY {
		row := raw.Pix[y*raw.Stride:]
		for x := x0; x < x1; x += stepX {
			o := x * 4
			sr += uint64(row[o])
			sg += uint64(row[o+1])
			sb += uint64(row[o+2])
			sa += uint64(row[o+3])
			cnt++
		}
	}
	if cnt == 0 {
		return color.RGBA{R: 128, G: 128, B: 128, A: 255}
	}
	return color.RGBA{
		R: uint8(sr / cnt),
		G: uint8(sg / cnt),
		B: uint8(sb / cnt),
		A: uint8(sa / cnt),
	}
}
