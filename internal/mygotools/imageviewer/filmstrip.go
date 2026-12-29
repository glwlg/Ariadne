package imageviewerui

import (
	"math"
	"path/filepath"

	"fancun/internal/imageviewer"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
)

const (
	thumbStripHeight   float32 = 84
	thumbStripPadX     float32 = 10
	thumbTileW         float32 = 78
	thumbTileH         float32 = 72
	thumbTileGap       float32 = 6
	thumbTileStep      float32 = thumbTileW + thumbTileGap
	thumbImageW        float32 = 68
	thumbImageH        float32 = 46
	thumbLabelH        float32 = 16
	thumbOverscan              = 6
	thumbLabelMaxRunes         = 10
)

func (c *Controller) filmstripVisible() bool {
	return c.showThumbnails && c.nav.Len() > 1
}

func (c *Controller) handleFilmstripInput(ev ui.InputEvent) bool {
	if ev.Kind != ui.InputScroll {
		return false
	}
	if ev.Mods&ui.Ctrl != 0 {
		return false
	}
	delta := ev.DX
	if delta == 0 {
		delta = ev.DY
	}
	if delta == 0 {
		return false
	}
	next := c.thumbScroll.X + delta
	if next < 0 {
		next = 0
	}
	if next > c.thumbScroll.MaxX {
		next = c.thumbScroll.MaxX
	}
	c.thumbScroll.X = next
	// Always consume wheel input over the filmstrip so it never zooms the main canvas.
	return true
}

func (c *Controller) renderFilmstrip(ctx *ui.Context, pal *viewerPalette) {
	siblings, activeIdx := c.nav.Siblings()
	n := len(siblings)
	if n <= 1 {
		return
	}

	viewW := c.thumbStripRect.W
	if viewW <= 0 {
		viewW = c.canvasRect.W
	}
	if viewW <= 0 {
		viewW = 1120
	}

	itemsTotalW := float32(n)*thumbTileW + float32(n-1)*thumbTileGap
	totalContentW := itemsTotalW + thumbStripPadX*2
	fitsInViewport := totalContentW <= viewW

	// Auto-center/reveal active thumbnail whenever the active image changes or filmstrip opens.
	if activeIdx >= 0 && activeIdx < n && (c.thumbEnsureVisible || activeIdx != c.thumbLastTrackedIdx) {
		if fitsInViewport {
			c.thumbScroll.X = 0
		} else {
			maxScroll := max(float32(0), totalContentW-viewW)
			tileCenter := thumbStripPadX + float32(activeIdx)*thumbTileStep + thumbTileW*0.5
			targetX := tileCenter - viewW*0.5
			if targetX < 0 {
				targetX = 0
			}
			if targetX > maxScroll {
				targetX = maxScroll
			}
			c.thumbScroll.X = targetX
		}
		c.thumbLastTrackedIdx = activeIdx
		if c.thumbStripRect.W > 0 {
			c.thumbEnsureVisible = false
		}
	}

	// Determine visible tile window (+ overscan) so directories with thousands of images
	// only decode & lay out thumbnails near the viewport.
	scrollX := c.thumbScroll.X
	if fitsInViewport || scrollX < 0 {
		scrollX = 0
	}
	firstVisible := int(math.Floor(float64((scrollX - thumbStripPadX) / thumbTileStep)))
	lastVisible := int(math.Ceil(float64((scrollX + viewW - thumbStripPadX) / thumbTileStep)))
	startIdx := max(0, firstVisible-thumbOverscan)
	endIdx := min(n-1, lastVisible+thumbOverscan)
	if startIdx > endIdx {
		startIdx, endIdx = 0, min(n-1, 16)
	}

	scroll := ui.ScrollHorizontal(ctx.Key("filmstrip-scroll")).
		Height(thumbStripHeight).
		FillWidth().
		Padding(0, thumbStripPadX).
		AlignItems(ui.Center).
		Background(pal.chromeBg).
		Scrollbars(false).
		TrackScroll(&c.thumbScroll).
		HandleInput(c.handleFilmstripInput).
		Shrink(0)
	if fitsInViewport {
		scroll.Justify(ui.Center)
	} else {
		scroll.Justify(ui.Start)
	}

	scroll.Children(func() {
		if startIdx > 0 {
			ui.Box(ctx.Key("filmstrip-pad-l")).
				Width(float32(startIdx) * thumbTileStep).
				Height(1).
				Shrink(0)
		}

		for i := startIdx; i <= endIdx; i++ {
			idx := i
			path := siblings[idx]
			active := idx == activeIdx
			baseName := filepath.Base(path)
			label := imageviewer.MiddleTruncateFilename(baseName, thumbLabelMaxRunes)

			tile := ui.Column(ctx.Key(idx)).
				Width(thumbTileW).
				Height(thumbTileH).
				Padding(4).
				Gap(2).
				Radius(6).
				AlignItems(ui.Center).
				Justify(ui.Center).
				Shrink(0).
				Cursor(ui.CursorPointer).
				Tooltip(baseName)
			if idx < endIdx {
				tile.Margin(0, thumbTileGap, 0, 0)
			}

			if active {
				tile.Background(pal.thumbActiveBg).Border(1.5, pal.accent).
					Shadow(0, 1, 4, 0, pal.accent.Alpha(0.22))
			} else if tile.Hovered() {
				tile.Background(pal.hoverBg).Border(1, pal.border)
			} else {
				tile.Border(1, ui.Transparent)
			}

			var thumbSrc ui.ImageSource
			if c.thumbs != nil {
				thumbSrc, _ = c.thumbs.GetOrRequest(path)
			}

			tile.Children(func() {
				// Top thumbnail preview frame (68×46)
				ui.Box(ctx).
					Width(thumbImageW).
					Height(thumbImageH).
					Radius(4).
					Background(pal.surfaceBg).
					AlignItems(ui.Center).
					Justify(ui.Center).
					Clip().
					Shrink(0).
					Children(func() {
						if thumbSrc != nil {
							ui.Image(ctx, thumbSrc).
								Size(thumbImageW, thumbImageH).
								Fit(ui.Contain)
						} else {
							ui.Icon(ctx, lucide.Image()).
								Size(18, 18).
								TextColor(pal.textMuted)
						}
					})

				// Bottom compact filename label (16px)
				labelColor := pal.textMuted
				if active {
					labelColor = pal.text
				}
				ui.Box(ctx).
					Height(thumbLabelH).
					Width(thumbTileW-8).
					AlignItems(ui.Center).
					Justify(ui.Center).
					Shrink(0).
					Children(func() {
						ui.Text(ctx, label).
							FontSize(10.5).
							FontWeight(boolWeight(active, 600, 400)).
							TextColor(labelColor).
							TextAlign(ui.Center).
							SingleLine().
							Ellipsis("…").
							MaxWidth(thumbTileW - 8)
					})
			})

			if tile.Clicked() {
				c.jumpToIndex(idx)
			}
		}

		if endIdx < n-1 {
			ui.Box(ctx.Key("filmstrip-pad-r")).
				Width(float32(n-1-endIdx) * thumbTileStep).
				Height(1).
				Shrink(0)
		}
	})

	if b := scroll.Bounds(); b.W > 0 {
		c.thumbStripRect = b
	}
}
