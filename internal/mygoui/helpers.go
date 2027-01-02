package mygoui

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// SingleLineText collapses newlines, tabs, and repeated whitespace into a single
// space so single-line labels never bleed vertically across adjacent rows.
func SingleLineText(str string) string {
	fields := strings.Fields(str)
	if len(fields) == 0 {
		return ""
	}
	return strings.Join(fields, " ")
}

// DividerH draws a crisp 1px horizontal divider using the active theme token.
func DividerH() ui.Element {
	return ui.Box().Style(
		s.Height(1),
		s.AlignSelf(s.Stretch),
		s.Background(s.Palette.Border),
		s.Opacity(0.65),
		s.NoShrink(true),
	)
}

// DividerV draws a crisp 1px vertical divider using the active theme token.
func DividerV() ui.Element {
	return ui.Box().Style(
		s.Width(1),
		s.AlignSelf(s.Stretch),
		s.Background(s.Palette.Border),
		s.Opacity(0.65),
		s.NoShrink(true),
	)
}

// PageHeader renders a crisp tool header bar with title, subtitle, and optional right actions.
func PageHeader(title, subtitle string, right func()) ui.Element {
	return ui.Row().Style(
		s.Padding(12, 18),
		s.Gap(12),
		s.Align(s.Center),
		s.Background(s.Palette.Surface),
		s.NoShrink(true),
	).Children(func() {
		ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text(SingleLineText(title)).Style(
				s.FontSize(16),
				s.FontWeight(s.Bold),
				s.TextColor(s.Palette.Text),
				s.NoWrap(true),
			)
			if sub := SingleLineText(subtitle); sub != "" {
				ui.Text(sub).Style(
					s.FontSize(12),
					s.TextColor(s.Palette.TextMuted),
					s.NoWrap(true),
					s.Ellipsis("…"),
				)
			}
		})
		if right != nil {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(right)
		}
	})
}

// SectionCard renders a clean elevated modern surface card with optional title/subtitle.
func SectionCard(title, subtitle string, content func()) ui.Element {
	return ui.Column().Style(
		s.Padding(16),
		s.Gap(12),
		s.Radius(10),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 4, Color: s.LightDark(s.RGBA(15, 23, 42, 0.04), s.RGBA(0, 0, 0, 0.18))}),
	).Children(func() {
		if title != "" || subtitle != "" {
			ui.Column().Style(s.Gap(3)).Children(func() {
				if title != "" {
					ui.Text(SingleLineText(title)).Style(
						s.FontSize(14),
						s.FontWeight(s.Semibold),
						s.TextColor(s.Palette.Text),
						s.NoWrap(true),
					)
				}
				if subtitle != "" {
					ui.Text(SingleLineText(subtitle)).Style(
						s.FontSize(12),
						s.TextColor(s.Palette.TextMuted),
					)
				}
			})
		}
		if content != nil {
			content()
		}
	})
}

// StatCard renders an equal-width summary KPI card with tabular numbers and reactive hover.
func StatCard[V ui.StringValue](label string, value V) ui.Element {
	return ui.Column().Style(
		s.Padding(10, 14),
		s.Gap(4),
		s.Radius(10),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Grow(1),
		s.Basis(0),
		s.MinWidth(0),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.LightDark(s.RGBA(15, 23, 42, 0.035), s.RGBA(0, 0, 0, 0.15))}),
		s.Hover(s.BorderColor(s.Palette.Accent)),
	).Children(func() {
		ui.Text(SingleLineText(label)).Style(
			s.FontSize(12),
			s.TextColor(s.Palette.TextMuted),
			s.NoWrap(true),
			s.Ellipsis("…"),
		)
		ui.Text(value).Style(
			s.Font(MonoFont),
			s.FontFeatures("tnum"),
			s.FontSize(15),
			s.FontWeight(s.Bold),
			s.TextColor(s.Palette.Text),
			s.NoWrap(true),
			s.Ellipsis("…"),
		)
	})
}

// MetaRow renders a compact key/value metadata row inside a detail pane.
func MetaRow[V ui.StringValue](label string, value V) ui.Element {
	return ui.Row().Style(
		s.Padding(7, 11),
		s.Gap(8),
		s.Align(s.Center),
		s.Radius(6),
		s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.025), s.RGBA(255, 255, 255, 0.03))),
		s.Hover(s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.05), s.RGBA(255, 255, 255, 0.06)))),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(SingleLineText(label)).Style(
			s.FontSize(12),
			s.TextColor(s.Palette.TextMuted),
			s.Width(84),
			s.NoShrink(true),
			s.NoWrap(true),
			s.Ellipsis("…"),
		)
		ui.Text(value).Style(
			s.FontSize(12),
			s.FontWeight(s.Medium),
			s.TextColor(s.Palette.Text),
			s.Grow(1),
			s.MinWidth(0),
			s.NoWrap(true),
			s.Ellipsis("…"),
		)
	})
}

func FormatBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case n < kb:
		return fmt.Sprintf("%d B", n)
	case n < mb:
		return fmt.Sprintf("%.1f KB", float64(n)/float64(kb))
	case n < gb:
		return fmt.Sprintf("%.2f MB", float64(n)/float64(mb))
	default:
		return fmt.Sprintf("%.2f GB", float64(n)/float64(gb))
	}
}

func FormatRate(bytesPerSec float64) string {
	if bytesPerSec < 0 {
		bytesPerSec = 0
	}
	const (
		kb = 1024.0
		mb = 1024.0 * kb
	)
	switch {
	case bytesPerSec < kb:
		return fmt.Sprintf("%.0f B/s", bytesPerSec)
	case bytesPerSec < mb:
		return fmt.Sprintf("%.1f KB/s", bytesPerSec/kb)
	default:
		return fmt.Sprintf("%.2f MB/s", bytesPerSec/mb)
	}
}

func FormatTimestamp(unixMs int64) string {
	if unixMs <= 0 {
		return "-"
	}
	t := time.UnixMilli(unixMs)
	if unixMs < 1e12 {
		t = time.Unix(unixMs, 0)
	}
	return t.Format("2006-01-02 15:04:05")
}
