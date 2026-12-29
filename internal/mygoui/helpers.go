package mygoui

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// SingleLineText collapses newlines, tabs, and repeated whitespace into a single
// space so SingleLine() labels never bleed vertically across adjacent rows.
func SingleLineText(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	return strings.Join(fields, " ")
}

// DividerH draws a crisp 1px horizontal divider using the active theme token.
func DividerH(c *ui.Context) ui.Element {
	tk := Tokens(c)
	return ui.Box(c).Height(1).AlignSelf(ui.Stretch).Background(tk.BorderSecondary).Shrink(0)
}

// DividerV draws a crisp 1px vertical divider using the active theme token.
func DividerV(c *ui.Context) ui.Element {
	tk := Tokens(c)
	return ui.Box(c).Width(1).AlignSelf(ui.Stretch).Background(tk.BorderSecondary).Shrink(0)
}

// PageHeader renders a modern crisp tool header bar with title, subtitle, and optional right actions.
func PageHeader(c *ui.Context, title, subtitle string, right func()) ui.Element {
	tk := Tokens(c)
	return ui.Row(c).
		Padding(12, 18).
		Gap(12).
		AlignItems(ui.Center).
		Background(tk.BgContainer).
		Shrink(0).
		Children(func() {
			ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, SingleLineText(title)).FontSize(16).FontWeight(700).TextColor(tk.Text).SingleLine()
				if sub := SingleLineText(subtitle); sub != "" {
					ui.Text(c, sub).FontSize(11.5).TextColor(tk.TextSecondary).SingleLine().Ellipsis("…")
				}
			})
			if right != nil {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(right)
			}
		})
}

// SectionCard renders a clean elevated modern surface card with optional title/subtitle.
func SectionCard(c *ui.Context, title, subtitle string, content func()) ui.Element {
	tk := Tokens(c)
	card := ui.Column(c).
		Padding(16).
		Gap(12).
		Radius(10).
		Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).
		AlignSelf(ui.Stretch).
		Shrink(0)
	if !tk.Dark {
		card.Shadow(0, 1, 4, 0, ui.RGBA(15, 23, 42, 0.04))
	}
	return card.Children(func() {
		if title != "" || subtitle != "" {
			ui.Column(c).Gap(3).Children(func() {
				if title != "" {
					ui.Text(c, SingleLineText(title)).FontSize(14).FontWeight(600).TextColor(tk.Text).SingleLine()
				}
				if subtitle != "" {
					ui.Text(c, SingleLineText(subtitle)).FontSize(12).TextColor(tk.TextSecondary)
				}
			})
		}
		if content != nil {
			content()
		}
	})
}

// StatCard renders an equal-width summary KPI card with tabular numbers and subtle elevation.
func StatCard(c *ui.Context, label, value string) ui.Element {
	tk := Tokens(c)
	card := ui.Column(c).
		Padding(10, 14).
		Gap(4).
		Radius(10).
		Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).
		Grow(1).
		Basis(0).
		MinWidth(0)
	if !tk.Dark {
		card.Shadow(0, 1, 3, 0, ui.RGBA(15, 23, 42, 0.035))
	}
	if card.Hovered() {
		card.Border(1, tk.Border)
	}
	return card.Children(func() {
		ui.Text(c, SingleLineText(label)).FontSize(11.5).TextColor(tk.TextSecondary).SingleLine().Ellipsis("…")
		ui.Text(c, SingleLineText(value)).Font("monospace").FontFeatures("tnum").FontSize(15).FontWeight(700).TextColor(tk.Text).SingleLine().Ellipsis("…")
	})
}

// MetaRow renders a compact key/value metadata row inside a detail pane.
func MetaRow(c *ui.Context, label, value string) ui.Element {
	tk := Tokens(c)
	row := ui.Row(c).
		Padding(7, 11).
		Gap(8).
		AlignItems(ui.Center).
		Radius(6).
		Background(tk.FillQuaternary).
		AlignSelf(ui.Stretch).
		Shrink(0)
	if row.Hovered() {
		row.Background(tk.FillTertiary)
	}
	return row.Children(func() {
		ui.Text(c, SingleLineText(label)).FontSize(11.5).TextColor(tk.TextSecondary).Width(84).Shrink(0).SingleLine().Ellipsis("…")
		ui.Text(c, SingleLineText(value)).FontSize(12).FontWeight(500).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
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
