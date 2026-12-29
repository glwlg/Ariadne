package diskradar

import (
	"math"
	"path/filepath"
	"time"

	dr "fancun/internal/diskradar"
)

// animTileState holds the smoothly interpolated visual coordinates and opacity of one treemap tile.
type animTileState struct {
	x      float32
	y      float32
	w      float32
	h      float32
	alpha  float32
	target dr.NestedTreemapRect
}

// exitingTile represents a removed/deleted tile smoothly shrinking and fading out while
// surrounding tiles fluidly glide into the reclaimed space.
type exitingTile struct {
	x          float32
	y          float32
	w          float32
	h          float32
	alpha      float32
	ageSec     float32
	rect       dr.NestedTreemapRect
}

// animatedTile is emitted in painter order for smooth 60fps GPU rendering.
type animatedTile struct {
	rect       dr.NestedTreemapRect
	x          float32
	y          float32
	w          float32
	h          float32
	alpha      float32
	hoverBlend float32
}

// treemapAnimator performs critically-damped exponential morphing across live scan updates,
// folder expand/collapse, zoom transitions, filtering, and deletions.
type treemapAnimator struct {
	tiles       map[string]*animTileState
	exiting     []*exitingTile
	hoverBlend  map[string]float32
	lastTick    time.Time
	lastCanvasW float32
	lastCanvasH float32
	lastRootKey string
}

func newTreemapAnimator() *treemapAnimator {
	return &treemapAnimator{
		tiles:      make(map[string]*animTileState),
		hoverBlend: make(map[string]float32),
	}
}

func (a *treemapAnimator) Reset() {
	if a == nil {
		return
	}
	a.tiles = make(map[string]*animTileState)
	a.exiting = nil
	a.hoverBlend = make(map[string]float32)
	a.lastTick = time.Time{}
	a.lastRootKey = ""
}

func rectAnimKey(tr dr.NestedTreemapRect) string {
	if tr.IsFreeSpace {
		return "__free_space__"
	}
	if tr.Node == nil {
		return ""
	}
	if tr.Node.Synthetic {
		return "__syn__:" + dr.NormalizePathLower(tr.Node.Path) + ":" + tr.Node.Name
	}
	return dr.NormalizePathLower(tr.Node.Path)
}

func parentAnimKey(tr dr.NestedTreemapRect) string {
	if tr.IsFreeSpace || tr.Node == nil || tr.Node.Path == "" {
		return ""
	}
	dir := filepath.Dir(tr.Node.Path)
	if dir == "" || dir == "." || dir == tr.Node.Path {
		return ""
	}
	return dr.NormalizePathLower(dir)
}

// Step advances all tile positions, enter/exit transitions, and hover blends using `now`.
// Returns the ordered draw list, any exiting tiles, and whether another animation frame is needed.
func (a *treemapAnimator) Step(
	now time.Time,
	rootKey string,
	canvasW, canvasH float32,
	targets []dr.NestedTreemapRect,
	hoveredKey string,
) ([]animatedTile, []*exitingTile, bool) {
	if a.tiles == nil {
		a.tiles = make(map[string]*animTileState)
	}
	if a.hoverBlend == nil {
		a.hoverBlend = make(map[string]float32)
	}

	// Compute clamped frame delta time. When waking from idle (>100ms since last frame),
	// start smoothly with a single frame step instead of jumping 50% on frame 1.
	dt := float64(0.012)
	if !a.lastTick.IsZero() && now.After(a.lastTick) {
		rawDt := now.Sub(a.lastTick).Seconds()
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
	a.lastTick = now

	resized := a.lastCanvasW > 0 && a.lastCanvasH > 0 &&
		(math.Abs(float64(canvasW-a.lastCanvasW)) > 2 || math.Abs(float64(canvasH-a.lastCanvasH)) > 2)
	rootChanged := a.lastRootKey != "" && a.lastRootKey != rootKey
	firstPop := len(a.tiles) == 0

	a.lastCanvasW = canvasW
	a.lastCanvasH = canvasH
	a.lastRootKey = rootKey

	// Smooth critically-damped exponential easing (~250ms glide, silky 60–120fps)
	posFactor := float32(1.0 - math.Exp(-11.5*dt))
	alphaFactor := float32(1.0 - math.Exp(-14.0*dt))
	hoverFactor := float32(1.0 - math.Exp(-16.0*dt))

	animating := false
	seen := make(map[string]struct{}, len(targets))
	drawList := make([]animatedTile, 0, len(targets))

	// When window resizes, snap existing coordinates cleanly without rubbery lag.
	if resized {
		for _, tr := range targets {
			key := rectAnimKey(tr)
			if key == "" {
				continue
			}
			if st, ok := a.tiles[key]; ok {
				st.x, st.y, st.w, st.h = tr.X, tr.Y, tr.W, tr.H
				st.target = tr
			}
		}
	}

	// If user zoomed into a different directory, clear old exiting ghosts so transitions stay crisp.
	if rootChanged {
		a.exiting = nil
	}

	for _, tr := range targets {
		key := rectAnimKey(tr)
		if key == "" {
			continue
		}
		seen[key] = struct{}{}

		st, exists := a.tiles[key]
		if !exists {
			// Freshly entering tile: gentle scale-up & fade-in
			inset := float32(0.04)
			if rootChanged {
				inset = 0.06
			}
			sx := tr.X + tr.W*inset
			sy := tr.Y + tr.H*inset
			sw := tr.W * (1 - inset*2)
			sh := tr.H * (1 - inset*2)
			startAlpha := float32(0.0)

			if !firstPop && !rootChanged {
				if pKey := parentAnimKey(tr); pKey != "" {
					if pst, ok := a.tiles[pKey]; ok && pst.w > 4 && pst.h > 4 {
						// Slight subtle glide from inside parent container
						sx = tr.X + (pst.x+pst.w*0.5-(tr.X+tr.W*0.5))*0.08
						sy = tr.Y + (pst.y+pst.h*0.5-(tr.Y+tr.H*0.5))*0.08
					}
				}
			}
			st = &animTileState{
				x:      sx,
				y:      sy,
				w:      sw,
				h:      sh,
				alpha:  startAlpha,
				target: tr,
			}
			a.tiles[key] = st
		}

		// Lerp toward target geometry
		dx := tr.X - st.x
		dy := tr.Y - st.y
		dw := tr.W - st.w
		dh := tr.H - st.h
		da := float32(1.0) - st.alpha

		if abs32(dx) < 0.35 && abs32(dy) < 0.35 && abs32(dw) < 0.35 && abs32(dh) < 0.35 {
			st.x, st.y, st.w, st.h = tr.X, tr.Y, tr.W, tr.H
		} else {
			st.x += dx * posFactor
			st.y += dy * posFactor
			st.w += dw * posFactor
			st.h += dh * posFactor
			animating = true
		}

		if abs32(da) < 0.015 {
			st.alpha = 1.0
		} else {
			st.alpha += da * alphaFactor
			animating = true
		}
		st.target = tr

		// Smooth hover blend per tile
		hb := a.hoverBlend[key]
		targetHover := float32(0.0)
		if hoveredKey != "" && key == hoveredKey {
			targetHover = 1.0
		}
		dhb := targetHover - hb
		if abs32(dhb) < 0.02 {
			hb = targetHover
		} else {
			hb += dhb * hoverFactor
			animating = true
		}
		if hb > 0 {
			a.hoverBlend[key] = hb
		} else {
			delete(a.hoverBlend, key)
		}

		drawList = append(drawList, animatedTile{
			rect:       tr,
			x:          st.x,
			y:          st.y,
			w:          st.w,
			h:          st.h,
			alpha:      st.alpha,
			hoverBlend: hb,
		})
	}

	// Retire disappeared tiles (e.g., deleted blocks!) into smooth 200ms fade-out + shrink animation
	for key, old := range a.tiles {
		if _, ok := seen[key]; ok {
			continue
		}
		delete(a.tiles, key)
		delete(a.hoverBlend, key)
		if !rootChanged && !resized && old.w >= 12 && old.h >= 12 && old.alpha > 0.15 && len(a.exiting) < 24 {
			a.exiting = append(a.exiting, &exitingTile{
				x:      old.x,
				y:      old.y,
				w:      old.w,
				h:      old.h,
				alpha:  old.alpha,
				ageSec: 0,
				rect:   old.target,
			})
		}
	}

	// Advance active exiting tiles
	if len(a.exiting) > 0 {
		const exitDuration float32 = 0.20
		kept := a.exiting[:0]
		for _, ex := range a.exiting {
			ex.ageSec += float32(dt)
			if ex.ageSec >= exitDuration {
				continue
			}
			prog := ex.ageSec / exitDuration
			ease := 1 - (1-prog)*(1-prog)
			shrink := float32(0.05) * ease
			ex.x += ex.w * shrink * 0.25
			ex.y += ex.h * shrink * 0.25
			ex.w *= (1 - shrink*0.5)
			ex.h *= (1 - shrink*0.5)
			ex.alpha = 1 - ease
			if ex.alpha > 0.02 && ex.w > 2 && ex.h > 2 {
				kept = append(kept, ex)
				animating = true
			}
		}
		a.exiting = kept
	}

	return drawList, a.exiting, animating
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
