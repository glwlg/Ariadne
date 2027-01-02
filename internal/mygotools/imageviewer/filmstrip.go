package imageviewerui

import (
	"math"
	"path/filepath"

	"fancun/internal/imageviewer"
	"fancun/internal/mygoui/lucide"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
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

func (c *Controller) handleFilmstripScroll(ev ui.ScrollEvent) bool {
	if (ev.Mods & (ui.Ctrl | ui.Cmd)) != 0 {
		return false
	}
	delta := ev.DX
	if delta == 0 {
		delta = ev.DY
	}
	if delta == 0 {
		return false
	}
	if c.thumbScroll == nil {
		return true
	}
	next := c.thumbScroll.X() + delta
	maxX := c.thumbScroll.MaxX()
	if next < 0 {
		next = 0
	}
	if maxX > 0 && next > maxX {
		next = maxX
	}
	c.thumbScroll.ScrollTo(next, 0)
	// Always consume wheel input over the filmstrip so it never zooms the main canvas.
	return true
}

func (c *Controller) ensureActiveThumbVisible(siblings []string, activeIdx int) {
	n := len(siblings)
	if n <= 1 || activeIdx < 0 || activeIdx >= n || c.thumbScroll == nil {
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
	if totalContentW <= viewW {
		c.thumbScroll.ScrollTo(0, 0)
		return
	}
	maxScroll := max(float32(0), totalContentW-viewW)
	tileCenter := thumbStripPadX + float32(activeIdx)*thumbTileStep + thumbTileW*0.5
	targetX := tileCenter - viewW*0.5
	if targetX < 0 {
		targetX = 0
	}
	if targetX > maxScroll {
		targetX = maxScroll
	}
	c.thumbScroll.ScrollTo(targetX, 0)
}

func (c *Controller) buildFilmstrip() {
	ui.Show(func() bool {
		return c.showThumbnailsSig.Get() && len(c.siblingsSig.Get()) > 1
	}, func() {
		pal := func() *viewerPalette { return paletteFor(c.darkThemeSig.Get()) }

		var stripEl ui.Element
		stripEl = ui.Row().
			TrackScroll(c.thumbScroll).
			Scrollbars(false).
			OnScroll(c.handleFilmstripScroll).
			Style(
				s.Height(thumbStripHeight),
				s.Width(s.Fill),
				s.Padding(0, thumbStripPadX),
				s.Align(s.Center),
				s.Overflow(s.ScrollX),
				s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					p := pal()
					siblings := c.siblingsSig.Get()
					n := len(siblings)
					viewW := c.thumbStripRect.W
					if viewW <= 0 {
						viewW = c.canvasRect.W
					}
					if viewW <= 0 {
						viewW = 1120
					}
					itemsTotalW := float32(n)*thumbTileW + float32(n-1)*thumbTileGap
					totalW := itemsTotalW + thumbStripPadX*2
					justify := s.Start
					if totalW <= viewW {
						justify = s.Center
					}
					return s.Of(
						s.Background(p.chromeBg),
						s.Justify(justify),
						s.BorderWidth(1, 0, 0, 0),
						s.BorderColor(p.border),
					)
				}),
			)

		stripEl.Children(func() {
			ui.Dynamic(func() {
				p := pal()
				siblings := c.siblingsSig.Get()
				activeIdx := c.activeIdxSig.Get()
				_ = c.thumbTickSig.Get()
				scrollX := c.thumbScroll.X()

				if b := stripEl.Bounds(); b.W > 0 {
					c.thumbStripRect = b
				}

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

				if startIdx > 0 {
					ui.Box().Style(s.Width(float32(startIdx)*thumbTileStep), s.Height(1), s.NoShrink(true))
				}

				for i := startIdx; i <= endIdx; i++ {
					idx := i
					path := siblings[idx]
					active := idx == activeIdx
					baseName := filepath.Base(path)
					label := imageviewer.MiddleTruncateFilename(baseName, thumbLabelMaxRunes)

					var thumbSrc ui.ImageSource
					if c.thumbs != nil {
						thumbSrc, _ = c.thumbs.GetOrRequest(path)
					}

					var marginR float32
					if idx < endIdx {
						marginR = thumbTileGap
					}

					tileStyle := s.Of(
						s.Width(thumbTileW),
						s.Height(thumbTileH),
						s.Padding(4),
						s.Gap(2),
						s.Radius(6),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.NoShrink(true),
						s.Cursor(s.CursorPointer),
						s.Margin(0, marginR, 0, 0),
					)
					if active {
						tileStyle = s.Of(
							tileStyle,
							s.Background(p.thumbActiveBg),
							s.BorderWidth(1.5),
							s.BorderColor(p.accent),
							s.Shadow(s.BoxShadow{Y: 1, Blur: 4, Color: p.accent.Alpha(0.22)}),
						)
					} else {
						tileStyle = s.Of(
							tileStyle,
							s.BorderWidth(1),
							s.BorderColor(s.Transparent),
							s.Hover(s.Background(p.hoverBg), s.BorderColor(p.border)),
						)
					}

					ui.Column().
						Style(tileStyle).
						Tooltip(baseName).
						OnClick(func() {
							c.jumpToIndex(idx)
						}).
						Children(func() {
							ui.Box().Style(
								s.Width(thumbImageW),
								s.Height(thumbImageH),
								s.Radius(4),
								s.Background(p.surfaceBg),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Overflow(s.Clip),
								s.NoShrink(true),
							).Children(func() {
								if thumbSrc != nil {
									src := thumbSrc
									ui.Image(func() ui.ImageSource { return src }).
										Fit(ui.Contain).
										Style(s.Width(thumbImageW), s.Height(thumbImageH))
								} else {
									ui.Icon(lucide.Image()).Style(s.Width(18), s.Height(18), s.TextColor(p.textMuted))
								}
							})

							labelColor := p.textMuted
							weight := s.Weight(400)
							if active {
								labelColor = p.text
								weight = s.Semibold
							}
							ui.Box().Style(
								s.Height(thumbLabelH),
								s.Width(thumbTileW-8),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.NoShrink(true),
							).Children(func() {
								ui.Text(label).Style(
									s.FontSize(10.5),
									s.FontWeight(weight),
									s.TextColor(labelColor),
									s.TextAlign(s.Center),
									s.NoWrap(true),
									s.Ellipsis("…"),
									s.MaxWidth(thumbTileW-8),
								)
							})
						})
				}

				if endIdx < n-1 {
					ui.Box().Style(s.Width(float32(n-1-endIdx)*thumbTileStep), s.Height(1), s.NoShrink(true))
				}
			})
		})
		c.thumbStripEl = stripEl
	})
}
