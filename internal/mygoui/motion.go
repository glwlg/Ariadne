package mygoui

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/plugins/loading"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ShimmerBar renders a 2.5px GPU gliding progress bar while active,
// or collapses cleanly into a 1px divider hairline when idle (0% idle CPU,
// zero view rebuilds via Painter.AnimationFrameRate).
func ShimmerBar[V ui.BoolValue](active V, accent s.Color) ui.Element {
	if !accent.IsSet() {
		accent = s.Palette.Accent
	}
	return ui.Box().Style(s.Width(s.Fill), s.NoShrink(true)).Children(func() {
		ui.Show(active, func() {
			ui.Box().
				Style(
					s.Height(2.5),
					s.Width(s.Fill),
					s.Background(accent.Alpha(0.14)),
					s.Overflow(s.Clip),
				).
				Draw(func(p *ui.Painter, r ui.Rect) {
					if r.W <= 0 || r.H <= 0 {
						return
					}
					col := p.Theme().Resolve(accent)
					segW := r.W * 0.28
					if segW < 72 {
						segW = 72
					}
					if segW > r.W*0.65 {
						segW = r.W * 0.65
					}
					var x float32
					if p.ReduceMotion() {
						x = r.X + (r.W-segW)*0.5
					} else {
						sec := float64(p.Now().UnixNano()) / 1e9
						phase := math.Mod(sec*0.78, 1.0)
						eased := 0.5 - 0.5*math.Cos(phase*math.Pi*2)
						x = r.X - segW*0.25 + float32(eased)*(r.W-segW*0.5)
						p.AnimationFrameRate(30)
					}
					p.Fill(ui.Rect{X: x, Y: r.Y, W: segW, H: r.H}, col, 2)
				})
		}, func() {
			DividerH()
		})
	})
}

// PulseDot draws a crisp status indicator dot with a softly breathing halo ring
// while active (using Painter.AnimationFrameRate without rebuilding any elements).
func PulseDot(color s.Color, active *ui.Signal[bool]) ui.Element {
	if !color.IsSet() {
		color = s.Palette.Success
	}
	var box ui.Element
	box = ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		cx := r.X + r.W*0.5
		cy := r.Y + r.H*0.5
		col := p.Theme().Resolve(color)
		if active != nil && active.Peek() && !p.ReduceMotion() {
			sec := float64(p.Now().UnixNano()) / 1e9
			t := float32(math.Mod(sec*0.62, 1.0))
			ease := 1 - (1-t)*(1-t)
			ringR := float32(3.2) + ease*3.8
			ringAlpha := (1 - ease) * 0.48
			if ringAlpha > 0.02 {
				p.Fill(
					ui.Rect{X: cx - ringR, Y: cy - ringR, W: ringR * 2, H: ringR * 2},
					col.Alpha(ringAlpha),
					ringR,
				)
			}
			p.AnimationFrameRate(24)
		}
		const coreR float32 = 3.2
		p.Fill(
			ui.Rect{X: cx - coreR, Y: cy - coreR, W: coreR * 2, H: coreR * 2},
			col,
			coreR,
		)
	})
	if active != nil {
		ui.Effect(func() {
			_ = active.Get()
			box.Repaint()
		})
	}
	return box
}

// Spinner renders a smooth GPU-drawn loading.Arc indicator (0 layout/binding cost).
func Spinner(size float32, color s.Color) ui.Element {
	if size <= 0 {
		size = 16
	}
	if !color.IsSet() {
		color = s.Palette.Accent
	}
	return loading.Arc(loading.Options{
		Size:      size,
		Color:     color,
		Easing:    loading.EaseInOut,
		FrameRate: 30,
	})
}

// RadarSpinner renders a radar sweep loading indicator (ideal for Disk Radar / scanning).
func RadarSpinner(size float32, color s.Color) ui.Element {
	if size <= 0 {
		size = 18
	}
	if !color.IsSet() {
		color = s.Palette.Accent
	}
	return loading.Radar(loading.Options{
		Size:      size,
		Color:     color,
		FrameRate: 30,
	})
}

// RippleSpinner renders an expanding discovery ripple (ideal for AirPlay / LAN discovery).
func RippleSpinner(size float32, color s.Color) ui.Element {
	if size <= 0 {
		size = 18
	}
	if !color.IsSet() {
		color = s.Palette.Accent
	}
	return loading.Ripple(loading.Options{
		Size:      size,
		Color:     color,
		FrameRate: 30,
	})
}

// LoadingDots renders compact bouncing progress dots.
func LoadingDots(size float32, color s.Color) ui.Element {
	if size <= 0 {
		size = 12
	}
	if !color.IsSet() {
		color = s.Palette.Accent
	}
	return loading.BouncingDots(loading.Options{
		Size:      size,
		Color:     color,
		FrameRate: 30,
	})
}

// PopupMotion returns declarative mygo 1.0 enter/exit spring motion attributes for popovers & menus.
func PopupMotion(fromTop bool) s.Attr {
	dy := float32(-6)
	if !fromTop {
		dy = 6
	}
	return s.Of(
		ui.Animate(&ui.Transition{Animation: ui.Snappy, Opacity: true, Pose: true}),
		s.Enter(s.Opacity(0), s.Y(dy), s.Scale(0.97)),
		s.Exit(s.Opacity(0), s.Y(dy), s.Scale(0.97)),
	)
}

// AccentPill draws a sleek 3px vertical rounded active indicator bar for selected sidebar/list items.
func AccentPill(color s.Color, height float32) ui.Element {
	if height <= 0 {
		height = 18
	}
	if !color.IsSet() {
		color = s.Palette.Accent
	}
	return ui.Box().Style(
		s.Width(3),
		s.Height(height),
		s.Radius(2),
		s.Background(color),
		s.NoShrink(true),
	)
}

// KbdChip renders a refined modern keyboard shortcut keycap pill.
func KbdChip(label string, inverted bool) ui.Element {
	var bg, bdr, fg s.Color
	if inverted {
		bg = s.RGBA(255, 255, 255, 0.18)
		bdr = s.RGBA(255, 255, 255, 0.25)
		fg = s.RGBA(255, 255, 255, 0.92)
	} else {
		bg = s.LightDark(s.RGBA(0, 0, 0, 0.045), s.RGBA(255, 255, 255, 0.08))
		bdr = s.Palette.Border
		fg = s.Palette.TextMuted
	}
	return ui.Row().Style(
		s.Padding(1, 5),
		s.Radius(4),
		s.Background(bg),
		s.BorderWidth(1),
		s.BorderColor(bdr),
		s.Align(s.Center),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(label).Style(
			s.Font(MonoFont),
			s.FontSize(10),
			s.FontWeight(s.Semibold),
			s.TextColor(fg),
			s.NoWrap(true),
		)
	})
}

// DualSparkline renders a GPU dual-channel live throughput chart using StrokePolyline
// and ShapeText (zero-rebuild reactive updates via signals).
func DualSparkline(
	downSamples *ui.Signal[[]float64],
	upSamples *ui.Signal[[]float64],
	downColor s.Color,
	upColor s.Color,
) ui.Element {
	var canvas ui.Element
	canvas = ui.Box().Style(
		s.Height(74),
		s.Width(s.Fill),
		s.Radius(8),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Overflow(s.Clip),
	).Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W < 24 || r.H < 24 {
			return
		}
		tk := TokensFrom(p.Theme())
		const padL, padR, padT, padB float32 = 10, 10, 12, 10
		plotW := r.W - padL - padR
		plotH := r.H - padT - padB
		if plotW <= 4 || plotH <= 4 {
			return
		}
		baseY := r.Y + padT + plotH

		gridCol := tk.BorderSecondary.Alpha(0.55)
		for _, frac := range []float32{0.0, 0.5, 1.0} {
			gy := r.Y + padT + plotH*frac
			p.Line(r.X+padL, gy, r.X+padL+plotW, gy, 1, gridCol)
		}

		var down, up []float64
		if downSamples != nil {
			down = downSamples.Peek()
		}
		if upSamples != nil {
			up = upSamples.Peek()
		}

		peak := 16 * 1024.0
		for _, v := range down {
			if v > peak {
				peak = v
			}
		}
		for _, v := range up {
			if v > peak {
				peak = v
			}
		}
		peak *= 1.15

		drawSeries := func(samples []float64, col s.Color, fillAlpha float32) {
			n := len(samples)
			if n < 2 {
				return
			}
			resolved := p.Theme().Resolve(col)
			stepX := plotW / float32(n-1)
			pts := make([][2]float32, n)
			var area ui.Path
			for i := 0; i < n; i++ {
				v := samples[i]
				if v < 0 {
					v = 0
				}
				ratio := float32(v / peak)
				if ratio > 1 {
					ratio = 1
				}
				x := r.X + padL + float32(i)*stepX
				y := baseY - ratio*plotH
				pts[i] = [2]float32{x, y}
				if i == 0 {
					area.MoveTo(x, baseY)
					area.LineTo(x, y)
				} else {
					area.LineTo(x, y)
				}
			}
			area.LineTo(pts[n-1][0], baseY)
			area.Close()
			p.FillPath(&area, resolved.Alpha(fillAlpha))
			p.StrokePolyline(pts, 1.8, resolved)
			last := pts[n-1]
			p.Fill(ui.Rect{X: last[0] - 3, Y: last[1] - 3, W: 6, H: 6}, resolved, 3)
		}

		drawSeries(up, upColor, 0.10)
		drawSeries(down, downColor, 0.16)

		peakLabel := fmt.Sprintf("峰值 %s", FormatRate(peak/1.15))
		layout := p.ShapeText(peakLabel, s.Of(s.Font(MonoFont), s.FontSize(9.5)), plotW)
		if layout != nil {
			p.Text(layout, r.X+padL+plotW-layout.Width, r.Y+2, tk.TextTertiary)
		}
	})

	ui.Effect(func() {
		if downSamples != nil {
			_ = downSamples.Get()
		}
		if upSamples != nil {
			_ = upSamples.Get()
		}
		canvas.Repaint()
	})
	return canvas
}
