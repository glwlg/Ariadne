package imageviewerui

import (
	"image"
	"image/color"
	"math"
	"path/filepath"
	"time"

	"fancun/internal/imageviewer"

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
	s := min(availW/ow, availH/oh)
	if s > 8.0 {
		s = 8.0
	}
	return clampZoom(s)
}

func (c *Controller) effectiveZoom(canvas ui.Rect, img *imageviewer.DecodedImage) float32 {
	if c.fitMode {
		return c.fitScaleFor(canvas, img)
	}
	return clampZoom(c.zoom)
}

// imagePlacement returns the untransformed image rectangle (centered at cx+panX, cy+panY)
// and the active zoom factor. Rotation/flip is applied around the rectangle's center.
func (c *Controller) imagePlacement(canvas ui.Rect, img *imageviewer.DecodedImage) (dst ui.Rect, cx, cy, zoom float32) {
	zoom = c.effectiveZoom(canvas, img)
	if img == nil {
		return ui.Rect{}, canvas.X + canvas.W*0.5, canvas.Y + canvas.H*0.5, zoom
	}
	w := float32(img.Width) * zoom
	h := float32(img.Height) * zoom
	cx = canvas.X + canvas.W*0.5 + c.panX
	cy = canvas.Y + canvas.H*0.5 + c.panY
	dst = ui.Rect{
		X: cx - w*0.5,
		Y: cy - h*0.5,
		W: w,
		H: h,
	}
	return dst, cx, cy, zoom
}

func (c *Controller) viewTransformForAngle(rotDeg float32) ui.Transform {
	sx, sy := float32(1), float32(1)
	if c.flipH {
		sx = -1
	}
	if c.flipV {
		sy = -1
	}
	var t ui.Transform
	hasScale := sx != 1 || sy != 1
	if hasScale {
		t = ui.Scaling(sx, sy)
	}
	normRot := float32(math.Mod(float64(rotDeg), 360.0))
	if math.Abs(float64(normRot)) > 0.05 && math.Abs(float64(math.Abs(float64(normRot))-360.0)) > 0.05 {
		rot := ui.Rotation(rotDeg)
		if hasScale {
			t = t.Then(rot)
		} else {
			t = rot
		}
	}
	return t
}

func (c *Controller) viewTransform() ui.Transform {
	return c.viewTransformForAngle(float32(((c.rotateDeg % 360) + 360) % 360))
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
	// Offset from image center in canvas-local space
	dx := lx - (c.canvasRect.W*0.5 + c.panX)
	dy := ly - (c.canvasRect.H*0.5 + c.panY)

	// Invert rotation (clockwise deg -> rotate by -deg)
	deg := ((c.rotateDeg % 360) + 360) % 360
	switch deg {
	case 90:
		dx, dy = dy, -dx
	case 180:
		dx, dy = -dx, -dy
	case 270:
		dx, dy = -dy, dx
	}
	// Invert flip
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

func (c *Controller) handleCanvasInput(ev ui.InputEvent) bool {
	img := c.currentImage()

	switch ev.Kind {
	case ui.InputScroll:
		if img == nil || ev.DY == 0 {
			return false
		}
		// Plain mouse wheel zooms smoothly around the exact cursor pixel (no Ctrl required).
		factor := float32(math.Pow(1.15, float64(-ev.DY)/40.0))
		c.zoomAroundCanvasLocal(factor, ev.X, ev.Y)
		return true

	case ui.InputZoom:
		if img == nil || ev.Scale <= 0 {
			return false
		}
		c.zoomAroundCanvasLocal(ev.Scale, ev.X, ev.Y)
		return true

	case ui.InputPointerMove:
		c.hoverX, c.hoverY = ev.X, ev.Y
		c.canvasHovered = true

		if c.draggingDivider {
			if c.canvasRect.W > 0 {
				c.compareSplit = clamp01f(ev.X / c.canvasRect.W)
			}
			return true
		}
		if c.draftAnn != nil {
			if ix, iy, ok := c.localToImageCoords(ev.X, ev.Y); ok {
				c.draftAnn.X1 = ix
				c.draftAnn.Y1 = iy
			}
			return true
		}
		if c.panning {
			c.panX = c.panOriginX + (ev.X - c.panStartX)
			c.panY = c.panOriginY + (ev.Y - c.panStartY)
			return true
		}
		return false

	case ui.InputPointerDown:
		if ev.Button != 0 {
			return false
		}
		c.hoverX, c.hoverY = ev.X, ev.Y
		c.canvasHovered = true

		// Compare mode curtain handle grab has highest priority
		if c.compareMode && c.nearCompareDivider(ev.X) {
			c.draggingDivider = true
			return true
		}

		if img == nil {
			return false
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
				return true
			}
		}

		// Double-click toggles Fit-to-Window <-> 1:1 original pixels
		if ev.Clicks >= 2 {
			c.toggleFitOrActual()
			return true
		}

		// Left-drag pans the canvas
		c.panning = true
		c.panStartX = ev.X
		c.panStartY = ev.Y
		c.panOriginX = c.panX
		c.panOriginY = c.panY
		if c.fitMode {
			// Preserve exact current scale when starting a pan from fit mode
			c.zoom = c.effectiveZoom(c.canvasRect, img)
			c.fitMode = false
		}
		return true

	case ui.InputPointerUp:
		if c.draggingDivider {
			c.draggingDivider = false
			return true
		}
		if c.draftAnn != nil {
			ann := *c.draftAnn
			c.draftAnn = nil
			if !ev.Canceled && !ann.IsDegenerate() {
				c.annotations.Add(ann)
			}
			return true
		}
		if c.panning {
			c.panning = false
			return true
		}
		return false
	}

	return false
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
}

func (c *Controller) drawCanvas(p *ui.Painter, bounds ui.Rect, pal *viewerPalette) {
	c.canvasRect = bounds
	p.Fill(bounds, pal.canvasBg, 0)

	c.mu.Lock()
	imgA := c.current
	curSeq := c.loadSeq
	c.mu.Unlock()
	if imgA == nil {
		return
	}

	// After the first frame uploads the GPU texture, drop CPU pixels on the next frame
	// so resident RAM stays minimal while GPU rendering continues at full frame rate.
	if !imgA.IsSVG && curSeq > 0 {
		if c.renderedCurrentSeq == curSeq && c.releasedCurrentSeq != curSeq {
			imgA.ReleasePixels()
			c.releasedCurrentSeq = curSeq
		} else if c.renderedCurrentSeq != curSeq {
			c.renderedCurrentSeq = curSeq
			p.After(50 * time.Millisecond)
		}
	}

	// Advance animated GIF frame cleanly using Painter.Now() + Painter.After()
	if imgA.IsAnimated() {
		now := p.Now()
		if c.gifLastTick.IsZero() {
			c.gifLastTick = now
		}
		idx := c.gifFrameIdx % len(imgA.Delays)
		delay := imgA.Delays[idx]
		if delay < 20*1e6 { // 20ms safety floor
			delay = 100 * 1e6
		}
		elapsed := now.Sub(c.gifLastTick)
		if elapsed >= delay {
			c.gifFrameIdx = (c.gifFrameIdx + 1) % len(imgA.Delays)
			c.gifLastTick = now
			delay = imgA.Delays[c.gifFrameIdx]
		} else {
			delay = delay - elapsed
		}
		p.After(delay)
	}

	// Advance smooth 60fps critically-damped viewport animation (zoom, pan, 90° rotation)
	now := p.Now()
	targetZoom := c.effectiveZoom(bounds, imgA)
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
		c.animLastTick = now
	} else {
		dt := float64(0.012)
		if !c.animLastTick.IsZero() && now.After(c.animLastTick) {
			rawDt := now.Sub(c.animLastTick).Seconds()
			if rawDt > 0.10 {
				dt = 0.012
			} else if rawDt < 0.001 {
				dt = 0.001
			} else if rawDt > 0.033 {
				dt = 0.033
			} else {
				dt = rawDt
			}
		}
		c.animLastTick = now

		if c.panning {
			// Direct 1:1 zero-latency pan while dragging
			c.animPanX = targetPanX
			c.animPanY = targetPanY
		}

		k := float32(1.0 - math.Exp(-16.0*dt))
		animating := false

		dz := targetZoom - c.animZoom
		if math.Abs(float64(dz)) < 0.0008 {
			c.animZoom = targetZoom
		} else {
			c.animZoom += dz * k
			animating = true
		}

		dpx := targetPanX - c.animPanX
		dpy := targetPanY - c.animPanY
		if math.Abs(float64(dpx)) < 0.35 && math.Abs(float64(dpy)) < 0.35 {
			c.animPanX = targetPanX
			c.animPanY = targetPanY
		} else {
			c.animPanX += dpx * k
			c.animPanY += dpy * k
			animating = true
		}

		dRot := targetRot - c.animRotDeg
		for dRot > 180 {
			dRot -= 360
		}
		for dRot < -180 {
			dRot += 360
		}
		if math.Abs(float64(dRot)) < 0.25 {
			c.animRotDeg = targetRot
		} else {
			c.animRotDeg += dRot * k
			animating = true
		}

		if animating {
			p.After(12 * time.Millisecond)
		}
	}

	zoom := c.animZoom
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
		// Checkerboard transparency backdrop clipped to image rect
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
			p.Transform(c.viewTransformForAngle(c.animRotDeg), cx, cy, renderInner)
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

	// Left side: Image A
	if leftClip.W > 0 {
		c.drawSingleImage(p, leftClip, imgA, dstA, cx, cy, zoom, pixelated, pal, false)
	}

	// Right side: Image B (aligned cleanly to Image A's viewport box for pixel-to-pixel comparison)
	imgB := c.compareImage()
	if rightClip.W > 0 {
		if imgB != nil {
			// Fit Image B into dstA preserving B's aspect ratio if aspect differs
			dstB := fitRectInside(dstA, float32(imgB.Width), float32(imgB.Height))
			c.drawSingleImage(p, rightClip, imgB, dstB, cx, cy, zoom, pixelated, pal, false)
		} else {
			p.Clip(rightClip, 0, func() {
				p.Fill(rightClip, pal.canvasBg, 0)
			})
		}
	}

	// Crisp vertical curtain divider line + centered drag handle
	p.Line(divX, bounds.Y, divX, bounds.Y+bounds.H, 2, pal.dividerLine)

	handleR := float32(16)
	handleBox := ui.Rect{
		X: divX - handleR,
		Y: bounds.Y + bounds.H*0.5 - handleR,
		W: handleR * 2,
		H: handleR * 2,
	}
	p.Shadow(handleBox, handleR, 0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.44))
	p.Fill(handleBox, pal.handleBg, handleR)
	p.Stroke(handleBox, pal.dividerLine, handleR, 1.5)

	// Draw crisp left/right chevrons inside the handle
	midY := bounds.Y + bounds.H*0.5
	var leftChev, rightChev ui.Path
	leftChev.MoveTo(divX-4, midY-4).LineTo(divX-8, midY).LineTo(divX-4, midY+4)
	rightChev.MoveTo(divX+4, midY-4).LineTo(divX+8, midY).LineTo(divX+4, midY+4)
	p.StrokePath(&leftChev, 1.75, pal.handleFg)
	p.StrokePath(&rightChev, 1.75, pal.handleFg)

	// Subtle translucent A / B filename badges at top corners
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
	scale := min(outer.W/w, outer.H/h)
	rw, rh := w*scale, h*scale
	return ui.Rect{
		X: outer.X + (outer.W-rw)*0.5,
		Y: outer.Y + (outer.H-rh)*0.5,
		W: rw,
		H: rh,
	}
}

func drawCornerBadge(p *ui.Painter, anchorX, anchorY float32, label string, alignRight bool, pal *viewerPalette) {
	estW := float32(len([]rune(label)))*7.5 + 18
	if estW < 64 {
		estW = 64
	}
	if estW > 280 {
		estW = 280
	}
	x := anchorX
	if alignRight {
		x = anchorX - estW
	}
	r := ui.Rect{X: x, Y: anchorY, W: estW, H: 24}
	p.Fill(r, pal.badgeBg, 6)
	p.Stroke(r, pal.border, 6, 1)
	p.Text(r.X+9, r.Y+5, label, 12, pal.badgeText)
}

func drawCheckerboard(p *ui.Painter, dst, clip ui.Rect, colA, colB ui.Color) {
	// Intersect dst with clip so large zoomed images only draw visible tiles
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

	// Guard tile count on ultra-high-res viewports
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
	col := ui.Color{R: a.Color.R, G: a.Color.G, B: a.Color.B, A: a.Color.A}
	if a.Color.A == 0 {
		c0 := imageviewer.PaletteColors[0]
		col = ui.Color{R: c0.R, G: c0.G, B: c0.B, A: c0.A}
	}
	sw := max(float32(1.5), a.StrokeWidth*zoom)

	switch a.Tool {
	case imageviewer.ToolRect:
		x0, y0, x1, y1 := a.NormalizedRect()
		sx0, sy0 := toScreen(x0, y0)
		sx1, sy1 := toScreen(x1, y1)
		r := ui.Rect{X: sx0, Y: sy0, W: sx1 - sx0, H: sy1 - sy0}
		rad := min(min(r.W, r.H)*0.2, max(float32(3), sw*1.1))
		p.Stroke(r, col, rad, sw)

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
		p.Line(sx0, sy0, shaftEndX, shaftEndY, sw, col)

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
		drawMosaicPreview(p, dst, zoom, raw, a)
	}
}

func drawMosaicPreview(p *ui.Painter, dst ui.Rect, zoom float32, raw *image.RGBA, a imageviewer.Annotation) {
	fx0, fy0, fx1, fy1 := a.NormalizedRect()
	block := a.MosaicBlock
	if block < 4 {
		block = imageviewer.DefaultMosaicBlock
	}
	if raw == nil {
		// Fallback grid for SVG or missing raw pixels
		sx0, sy0 := dst.X+fx0*zoom, dst.Y+fy0*zoom
		sx1, sy1 := dst.X+fx1*zoom, dst.Y+fy1*zoom
		p.Fill(ui.Rect{X: sx0, Y: sy0, W: sx1 - sx0, H: sy1 - sy0}, ui.RGBA(0x60, 0x60, 0x68, 0.85), 2)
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

	// Keep live preview fast even on huge 8K regions
	step := block
	for ((x1-x0)/step)*((y1-y0)/step) > 1600 {
		step *= 2
	}
	for by := y0; by < y1; by += step {
		byEnd := min(by+step, y1)
		for bx := x0; bx < x1; bx += step {
			bxEnd := min(bx+step, x1)
			c := sampleBlockAverage(raw, bx, by, bxEnd, byEnd)
			rect := ui.Rect{
				X: dst.X + float32(bx)*zoom,
				Y: dst.Y + float32(by)*zoom,
				W: float32(bxEnd-bx) * zoom,
				H: float32(byEnd-by) * zoom,
			}
			p.Fill(rect, ui.Color{R: c.R, G: c.G, B: c.B, A: c.A}, 0)
		}
	}
}

func sampleBlockAverage(raw *image.RGBA, x0, y0, x1, y1 int) color.RGBA {
	var sr, sg, sb, sa uint64
	var cnt uint64
	// Sample up to 4x4 grid per block for ultra-fast live preview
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
		R: uint8((sr + cnt/2) / cnt),
		G: uint8((sg + cnt/2) / cnt),
		B: uint8((sb + cnt/2) / cnt),
		A: uint8((sa + cnt/2) / cnt),
	}
}
