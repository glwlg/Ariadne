package fluiduiapp

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image/color"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
)

func DecodeDataURLBitmap(dataURL string) *fluidui.Bitmap {
	trimmed := strings.TrimSpace(dataURL)
	if !strings.HasPrefix(trimmed, "data:image/") {
		return nil
	}
	comma := strings.IndexByte(trimmed, ',')
	if comma <= 0 || comma >= len(trimmed)-1 {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(trimmed[comma+1:])
	if err != nil || len(raw) == 0 {
		return nil
	}
	return DecodePNGBytes(raw)
}

func DecodePNGBytes(raw []byte) *fluidui.Bitmap {
	if len(raw) == 0 {
		return nil
	}
	bmp, err := fluidui.DecodeBitmap(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	return bmp
}

func BindBitmap(ui *fluidui.UI, id string, prop *fluidui.Property[*fluidui.Bitmap]) {
	if ui == nil || prop == nil || id == "" {
		return
	}
	_, _ = fluidui.Bind(ui, id, prop, fluidui.Target[*fluidui.Bitmap]{
		Name:   "bitmap",
		OneWay: true,
		Apply: func(_ *fluidui.UI, w *fluidui.Widget, bmp *fluidui.Bitmap) error {
			w.Image = bmp
			return nil
		},
	})
}

func BindAccentColor(ui *fluidui.UI, id string, prop *fluidui.Property[color.NRGBA]) {
	if ui == nil || prop == nil || id == "" {
		return
	}
	_, _ = fluidui.Bind(ui, id, prop, fluidui.Target[color.NRGBA]{
		Name:   "accent-color",
		OneWay: true,
		Apply: func(_ *fluidui.UI, w *fluidui.Widget, col color.NRGBA) error {
			w.AccentColor = col
			return nil
		},
	})
}

func BindGlyph(ui *fluidui.UI, id string, prop *fluidui.Property[lucide.Icon]) {
	if ui == nil || prop == nil || id == "" {
		return
	}
	_, _ = fluidui.Bind(ui, id, prop, fluidui.Target[lucide.Icon]{
		Name:   "glyph",
		OneWay: true,
		Apply: func(_ *fluidui.UI, w *fluidui.Widget, glyph lucide.Icon) error {
			w.Glyph = glyph
			return nil
		},
	})
}

func DividerH() fluidui.Element {
	return fluidui.FlexRow().Height(fluidui.Px(1)).Background(fluidui.Solid(ColorBorder)).NoShrink()
}

func DividerV() fluidui.Element {
	return fluidui.FlexColumn().Width(fluidui.Px(1)).Background(fluidui.Solid(ColorBorder)).NoShrink()
}

func PageHeader(title, subtitle string, right ...fluidui.Element) fluidui.Element {
	left := fluidui.FlexColumn(
		fluidui.Text(title).FontSize(18).Weight(700).Color(ColorForeground),
		fluidui.Text(subtitle).FontSize(12).Muted(),
	).Gap(2).Grow(1).MinWidth(fluidui.Px(0))

	children := []fluidui.Element{left}
	if len(right) > 0 {
		children = append(children, fluidui.FlexRow(right...).Gap(8).Align(fluidui.AlignCenter).NoShrink())
	}
	return fluidui.FlexRow(children...).
		Padding(14, 20).
		Gap(12).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(ColorSurfaceBg)).
		NoShrink()
}

func StatCard(label string, valueProp *fluidui.Property[string]) fluidui.Element {
	return fluidui.FlexColumn(
		fluidui.Text(label).FontSize(11.5).Muted(),
		fluidui.Text("").BindText(valueProp).FontSize(16).Weight(700).Color(ColorForeground).Truncate(true),
	).
		Padding(10, 14).
		Gap(4).
		Radius(10).
		Background(fluidui.Solid(ColorSurfaceBg)).
		Border(1, fluidui.Solid(ColorBorder)).
		Grow(1).
		Basis(fluidui.Px(0)).
		MinWidth(fluidui.Px(0))
}

func Banner(id string, textProp *fluidui.Property[string], visProp *fluidui.Property[bool]) fluidui.Element {
	return FloatingTip(id, textProp, visProp)
}

// FloatingTip renders a non-layout-shifting toast notification floating over
// the bottom-right corner of its root Fill() container. Mount it as the last
// child of the root element so it draws above siblings without shifting layout.
func FloatingTip(id string, textProp *fluidui.Property[string], visProp *fluidui.Property[bool]) fluidui.Element {
	return floatingTipWithMetrics(id, textProp, visProp, 18, 18, 440)
}

// FloatingTipCompact renders a compact floating toast for narrow windows such
// as pinned image overlays.
func FloatingTipCompact(id string, textProp *fluidui.Property[string], visProp *fluidui.Property[bool]) fluidui.Element {
	return floatingTipWithMetrics(id, textProp, visProp, 10, 10, 280)
}

func floatingTipWithMetrics(id string, textProp *fluidui.Property[string], visProp *fluidui.Property[bool], rightPx, bottomPx, maxWidthPx float64) fluidui.Element {
	return fluidui.FlexRow(
		fluidui.NewIcon(lucide.Info, fluidui.IconOptions{
			Color:       ColorPrimary,
			StrokeWidth: 2,
		}).Width(fluidui.Px(14)).Height(fluidui.Px(14)).NoShrink(),
		fluidui.Text("").
			ID(id).
			BindText(textProp).
			FontSize(12.5).
			Weight(500).
			Color(ColorPrimaryInk).
			Grow(1).
			MinWidth(fluidui.Px(0)).
			Truncate(true),
		fluidui.NewButton("关闭提示", fluidui.ButtonProps{
			Variant:  fluidui.Ghost,
			Icons:    fluidui.IconSlots{Leading: lucide.X},
			IconOnly: true,
			OnClick: func() {
				if visProp != nil {
					visProp.Set(false)
				}
			},
		}).Small().NoShrink(),
	).
		Absolute(fluidui.Length{}, fluidui.Px(rightPx), fluidui.Px(bottomPx), fluidui.Length{}).
		MaxWidth(fluidui.Px(maxWidthPx)).
		Padding(8, 12).
		Gap(8).
		Align(fluidui.AlignCenter).
		Radius(10).
		Background(fluidui.Solid(ColorSurfaceBg)).
		Border(1, fluidui.Solid(ColorBorderStrong)).
		Shadow(fluidui.Elevation(3)...).
		BindVisible(visProp)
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
