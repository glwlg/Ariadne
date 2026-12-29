package mygoui

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

// ShimmerBar renders a 2.5px modern animated sinusoidal gliding progress bar when active,
// or collapses cleanly into a 1px divider hairline when idle (0% idle CPU).
func ShimmerBar(c *ui.Context, key string, active bool, accent ui.Color) ui.Element {
	if !active {
		return DividerH(c)
	}
	tk := Tokens(c)
	if accent.A == 0 {
		accent = tk.Primary
	}
	bar := ui.Box(c.Key("shimmer:" + key)).
		Height(2.5).
		FillWidth().
		Background(accent.Alpha(0.14)).
		Shrink(0).
		Clip()
	bar.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		sec := float64(p.Now().UnixNano()) / 1e9
		phase := math.Mod(sec*0.78, 1.0)
		eased := 0.5 - 0.5*math.Cos(phase*math.Pi*2)
		segW := r.W * 0.28
		if segW < 72 {
			segW = 72
		}
		if segW > r.W*0.65 {
			segW = r.W * 0.65
		}
		x := r.X - segW*0.25 + float32(eased)*(r.W-segW*0.5)
		p.Fill(ui.Rect{X: x, Y: r.Y, W: segW, H: r.H}, accent, 2)
		p.After(14 * time.Millisecond)
	})
	return bar
}

// PulseDot draws a crisp status indicator dot with a softly breathing halo ring when active.
// When inactive it renders a static solid dot and schedules zero frames.
func PulseDot(c *ui.Context, key string, color ui.Color, active bool) ui.Element {
	box := ui.Box(c.Key("pulse:" + key)).Size(14, 14).Shrink(0)
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		cx := r.X + r.W*0.5
		cy := r.Y + r.H*0.5
		if active {
			sec := float64(p.Now().UnixNano()) / 1e9
			// 1.6s smooth expanding & fading ring cycle
			t := float32(math.Mod(sec*0.62, 1.0))
			ease := 1 - (1-t)*(1-t)
			ringR := float32(3.2) + ease*3.8
			ringAlpha := (1 - ease) * 0.48
			if ringAlpha > 0.02 {
				p.Fill(
					ui.Rect{X: cx - ringR, Y: cy - ringR, W: ringR * 2, H: ringR * 2},
					color.Alpha(ringAlpha),
					ringR,
				)
			}
			p.After(24 * time.Millisecond)
		}
		const coreR float32 = 3.2
		p.Fill(
			ui.Rect{X: cx - coreR, Y: cy - coreR, W: coreR * 2, H: coreR * 2},
			color,
			coreR,
		)
	})
	return box
}

// AccentPill draws a sleek 3px vertical rounded active indicator bar for selected sidebar/list items.
func AccentPill(c *ui.Context, color ui.Color, height float32) ui.Element {
	if height <= 0 {
		height = 18
	}
	return ui.Box(c).
		Width(3).
		Height(height).
		Radius(2).
		Background(color).
		Shrink(0)
}

// KbdChip renders a refined modern keyboard shortcut keycap pill.
func KbdChip(c *ui.Context, label string, inverted bool) ui.Element {
	tk := Tokens(c)
	bg := tk.FillTertiary
	bdr := tk.BorderSecondary
	fg := tk.TextSecondary
	if inverted {
		bg = ui.RGBA(255, 255, 255, 0.18)
		bdr = ui.RGBA(255, 255, 255, 0.25)
		fg = ui.RGBA(255, 255, 255, 0.92)
	}
	return ui.Row(c).
		Padding(1, 5).
		Radius(4).
		Background(bg).
		Border(1, bdr).
		AlignItems(ui.Center).
		Shrink(0).
		Children(func() {
			ui.Text(c, label).
				Font("monospace").
				FontSize(10).
				FontWeight(600).
				TextColor(fg).
				SingleLine()
		})
}

// DualSparkline renders a modern GPU dual-channel live throughput chart (e.g. Download + Upload)
// with soft guide lines, smooth curves, shaded area fill, and live endpoint markers.
func DualSparkline(
	c *ui.Context,
	key string,
	downSamples []float64,
	upSamples []float64,
	downColor ui.Color,
	upColor ui.Color,
) ui.Element {
	tk := Tokens(c)
	canvas := ui.Box(c.Key("sparkline:" + key)).
		Height(74).
		FillWidth().
		Radius(8).
		Background(tk.BgContainerSecondary).
		Border(1, tk.BorderSecondary).
		Clip()

	canvas.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W < 24 || r.H < 24 {
			return
		}
		const padL, padR, padT, padB float32 = 10, 10, 12, 10
		plotW := r.W - padL - padR
		plotH := r.H - padT - padB
		if plotW <= 4 || plotH <= 4 {
			return
		}
		baseY := r.Y + padT + plotH

		// Subtle horizontal grid hairlines
		gridCol := tk.BorderSecondary.Alpha(0.55)
		for _, frac := range []float32{0.0, 0.5, 1.0} {
			gy := r.Y + padT + plotH*frac
			p.Line(r.X+padL, gy, r.X+padL+plotW, gy, 1, gridCol)
		}

		// Compute shared Y scale with comfortable headroom (floor = 16 KB/s)
		peak := 16 * 1024.0
		for _, v := range downSamples {
			if v > peak {
				peak = v
			}
		}
		for _, v := range upSamples {
			if v > peak {
				peak = v
			}
		}
		peak *= 1.15

		drawSeries := func(samples []float64, col ui.Color, fillAlpha float32) {
			n := len(samples)
			if n < 2 {
				return
			}
			stepX := plotW / float32(n-1)
			var lastX, lastY float32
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
				if i > 0 {
					// Subtle vertical column fill under segment for soft translucent area feel
					midY := (lastY + y) * 0.5
					segH := baseY - midY
					if segH > 1 {
						p.Fill(ui.Rect{X: lastX, Y: midY, W: stepX + 0.5, H: segH}, col.Alpha(fillAlpha), 0)
					}
					p.Line(lastX, lastY, x, y, 1.8, col)
				}
				lastX, lastY = x, y
			}
			// Crisp live endpoint dot
			p.Fill(ui.Rect{X: lastX - 3, Y: lastY - 3, W: 6, H: 6}, col, 3)
		}

		drawSeries(upSamples, upColor, 0.08)
		drawSeries(downSamples, downColor, 0.13)

		// Peak scale label in top-right corner
		peakLabel := fmt.Sprintf("峰值 %s", FormatRate(peak/1.15))
		tw, _ := p.MeasureText(plotW, ui.Span{Text: peakLabel, Size: 9.5})
		p.Text(r.X+padL+plotW-tw, r.Y+2, peakLabel, 9.5, tk.TextTertiary)
	})
	return canvas
}
