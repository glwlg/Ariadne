package workdocsui

import (
	"strings"
	"sync"

	"fancun/assets"
	"fancun/internal/mygoui"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo/ui"
)

// Warm Linen Stone + Burnished Amber-Gold palette matching the Work Docs
// graphite folder + parchment pages + golden shield logo.
type obsidianPalette struct {
	canvas       ui.Color
	toolbar      ui.Color
	chrome       ui.Color
	rail         ui.Color
	listBg       ui.Color
	subtle       ui.Color
	hover        ui.Color
	selected     ui.Color
	border       ui.Color
	borderStrong ui.Color

	inkPrimary   ui.Color
	inkSecondary ui.Color
	inkMuted     ui.Color
	white        ui.Color

	accent       ui.Color
	accentHover  ui.Color
	accentText   ui.Color
	accentBg     ui.Color
	accentBorder ui.Color

	cobalt       ui.Color
	cobaltHover  ui.Color
	cobaltText   ui.Color
	cobaltBg     ui.Color
	cobaltBorder ui.Color

	indigo   ui.Color
	indigoBg ui.Color

	amber       ui.Color
	amberBg     ui.Color
	amberBorder ui.Color

	emerald       ui.Color
	emeraldBg     ui.Color
	emeraldBorder ui.Color

	crimson       ui.Color
	crimsonBg     ui.Color
	crimsonBorder ui.Color

	searchHitBg ui.Color
	diffAddBg   ui.Color
	diffAddText ui.Color
	diffDelBg   ui.Color
	diffDelText ui.Color
	statusDot   ui.Color
}

var pal = obsidianPalette{
	canvas:       ui.RGB(0xFF, 0xFF, 0xFF), // #FFFFFF crisp reading paper & active tabs
	toolbar:      ui.RGB(0xFA, 0xF8, 0xF4), // #FAF8F4 warm alabaster toolbar
	chrome:       ui.RGB(0xEF, 0xEC, 0xE6), // #EFECE6 warm linen stone title, tab bar & footer
	rail:         ui.RGB(0xF6, 0xF4, 0xEF), // #F6F4EF soft parchment navigation sidebar
	listBg:       ui.RGB(0xFA, 0xF8, 0xF4), // #FAF8F4 warm ivory document list backdrop
	subtle:       ui.RGB(0xF2, 0xEF, 0xE9), // #F2EFE9 stone pill / code block surface
	hover:        ui.RGB(0xE8, 0xE3, 0xDA), // #E8E3DA tactile warm stone hover
	selected:     ui.RGB(0xFB, 0xF2, 0xE1), // #FBF2E1 soft champagne selection highlight
	border:       ui.RGB(0xE2, 0xDD, 0xD3), // #E2DDD3 warm linen hairline
	borderStrong: ui.RGB(0xCE, 0xC7, 0xB9), // #CEC7B9 emphasized warm stone border

	inkPrimary:   ui.RGB(0x1C, 0x19, 0x17), // #1C1917 deep rich espresso-stone ink
	inkSecondary: ui.RGB(0x44, 0x40, 0x3C), // #44403C solid legible warm charcoal
	inkMuted:     ui.RGB(0x73, 0x6C, 0x65), // #736C65 clear warm muted ink
	white:        ui.RGB(0xFF, 0xFF, 0xFF),

	accent:       ui.RGB(0xB4, 0x69, 0x1E), // #B4691E burnished amber-bronze
	accentHover:  ui.RGB(0x9A, 0x55, 0x16), // #9A5516 deeper bronze hover
	accentText:   ui.RGB(0x8C, 0x4A, 0x12), // #8C4A12 high-contrast amber-bronze text
	accentBg:     ui.RGB(0xFD, 0xF6, 0xEA), // #FDF6EA sunlit parchment tint
	accentBorder: ui.RGB(0xE6, 0xC6, 0x94), // #E6C694 warm champagne border

	cobalt:       ui.RGB(0x25, 0x63, 0xEB),
	cobaltHover:  ui.RGB(0x1D, 0x4E, 0xD8),
	cobaltText:   ui.RGB(0x1E, 0x40, 0xAF),
	cobaltBg:     ui.RGB(0xEF, 0xF6, 0xFF),
	cobaltBorder: ui.RGB(0xBF, 0xDB, 0xFE),

	indigo:   ui.RGB(0x4F, 0x46, 0xE5),
	indigoBg: ui.RGB(0xEE, 0xF2, 0xFF),

	amber:       ui.RGB(0xB4, 0x53, 0x09),
	amberBg:     ui.RGB(0xFF, 0xFB, 0xEB),
	amberBorder: ui.RGB(0xFD, 0xE6, 0x8A),

	emerald:       ui.RGB(0x04, 0x78, 0x57),
	emeraldBg:     ui.RGB(0xEC, 0xFD, 0xF5),
	emeraldBorder: ui.RGB(0xA7, 0xF3, 0xD0),

	crimson:       ui.RGB(0xBE, 0x12, 0x3C),
	crimsonBg:     ui.RGB(0xFF, 0xF1, 0xF2),
	crimsonBorder: ui.RGB(0xFE, 0xCD, 0xD3),

	searchHitBg: ui.RGB(0xFE, 0xF0, 0x8A),
	diffAddBg:   ui.RGB(0xF0, 0xFD, 0xF4),
	diffAddText: ui.RGB(0x16, 0x65, 0x34),
	diffDelBg:   ui.RGB(0xFE, 0xF2, 0xF2),
	diffDelText: ui.RGB(0x99, 0x1B, 0x1B),
	statusDot:   ui.RGB(0x10, 0xB9, 0x81),
}

var (
	winMinSVG   = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.2"><line x1="1.5" y1="6" x2="10.5" y2="6"/></svg>`))
	winMaxSVG   = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.2"><rect x="1.75" y="1.75" width="8.5" height="8.5" rx="1"/></svg>`))
	winRestSVG  = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.15"><rect x="1.75" y="3.5" width="6.75" height="6.75" rx="0.9"/><path d="M3.75 3.5V2.25a.75.75 0 0 1 .75-.75h5a.75.75 0 0 1 .75.75v5a.75.75 0 0 1-.75.75H8.5"/></svg>`))
	winCloseSVG = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linecap="round"><line x1="2.2" y1="2.2" x2="9.8" y2="9.8"/><line x1="9.8" y1="2.2" x2="2.2" y2="9.8"/></svg>`))

	workDocsBrandOnce   sync.Once
	workDocsBrandBitmap *ui.Bitmap
)

func getWorkDocsBrandBitmap() *ui.Bitmap {
	workDocsBrandOnce.Do(func() {
		workDocsBrandBitmap = mygoui.DecodeImageBytes(assets.WorkDocsLogoPNG)
	})
	return workDocsBrandBitmap
}

func kindBadgeStyle(kind wd.DocKind) (label string, fg ui.Color, bg ui.Color) {
	switch kind {
	case wd.KindWord:
		return "W", ui.RGB(0x1D, 0x4E, 0xD8), ui.RGB(0xDB, 0xEA, 0xFE)
	case wd.KindExcel:
		return "X", ui.RGB(0x04, 0x78, 0x57), ui.RGB(0xD1, 0xFA, 0xE5)
	case wd.KindTable:
		return "CSV", ui.RGB(0x0F, 0x76, 0x6E), ui.RGB(0xCC, 0xFB, 0xF1)
	case wd.KindPPT:
		return "P", ui.RGB(0xC2, 0x41, 0x0C), ui.RGB(0xFF, 0xED, 0xD5)
	case wd.KindPDF:
		return "PDF", ui.RGB(0xB9, 0x1C, 0x1C), ui.RGB(0xFE, 0xE2, 0xE2)
	case wd.KindHTML:
		return "HTML", ui.RGB(0x03, 0x69, 0xA1), ui.RGB(0xE0, 0xF2, 0xFE)
	case wd.KindMarkdown:
		return "MD", ui.RGB(0x4F, 0x46, 0xE5), ui.RGB(0xEE, 0xF2, 0xFF)
	case wd.KindDiagram:
		return "图", ui.RGB(0x0F, 0x76, 0x6E), ui.RGB(0xCC, 0xFB, 0xF1)
	case wd.Kind3D:
		return "3D", ui.RGB(0x6D, 0x28, 0xD9), ui.RGB(0xED, 0xE9, 0xFE)
	case wd.KindImage:
		return "IMG", ui.RGB(0x6D, 0x28, 0xD9), ui.RGB(0xED, 0xE9, 0xFE)
	case wd.KindMedia:
		return "AV", ui.RGB(0x93, 0x33, 0xEA), ui.RGB(0xF3, 0xE8, 0xFF)
	case wd.KindArchive:
		return "ZIP", ui.RGB(0xB4, 0x53, 0x09), ui.RGB(0xFE, 0xF3, 0xC7)
	default:
		return "TXT", ui.RGB(0x33, 0x41, 0x55), ui.RGB(0xE2, 0xE8, 0xF0)
	}
}

func docBadgeStyle(d wd.Document) (label string, fg ui.Color, bg ui.Color) {
	if d.Kind == wd.KindDiagram {
		lower := strings.ToLower(d.Name)
		switch {
		case strings.HasSuffix(lower, ".drawio") || strings.HasSuffix(lower, ".dio") || strings.HasSuffix(lower, ".drawio.xml") || strings.HasSuffix(lower, ".drawio.svg"):
			return "DRAW", ui.RGB(0x0F, 0x76, 0x6E), ui.RGB(0xCC, 0xFB, 0xF1)
		case strings.HasSuffix(lower, ".xmind"):
			return "MIND", ui.RGB(0x04, 0x78, 0x57), ui.RGB(0xD1, 0xFA, 0xE5)
		case strings.HasSuffix(lower, ".mmd") || strings.HasSuffix(lower, ".mermaid"):
			return "MMD", ui.RGB(0x4F, 0x46, 0xE5), ui.RGB(0xEE, 0xF2, 0xFF)
		case strings.HasSuffix(lower, ".excalidraw") || strings.HasSuffix(lower, ".excalidraw.json") || strings.HasSuffix(lower, ".excalidraw.svg"):
			return "白板", ui.RGB(0xB4, 0x53, 0x09), ui.RGB(0xFE, 0xF3, 0xC7)
		}
	}
	if d.Kind == wd.KindText && (d.Ext == ".json" || d.Ext == ".jsonc") {
		return "JSON", ui.RGB(0x8C, 0x4A, 0x12), ui.RGB(0xFD, 0xF6, 0xEA)
	}
	return kindBadgeStyle(d.Kind)
}

func docKindDisplayName(d wd.Document) string {
	if d.Kind == wd.KindDiagram {
		lower := strings.ToLower(d.Name)
		switch {
		case strings.HasSuffix(lower, ".drawio") || strings.HasSuffix(lower, ".dio") || strings.HasSuffix(lower, ".drawio.xml") || strings.HasSuffix(lower, ".drawio.svg"):
			return "Draw.io 架构图"
		case strings.HasSuffix(lower, ".xmind"):
			return "XMind 思维导图"
		case strings.HasSuffix(lower, ".mmd") || strings.HasSuffix(lower, ".mermaid"):
			return "Mermaid 图表"
		case strings.HasSuffix(lower, ".excalidraw") || strings.HasSuffix(lower, ".excalidraw.json") || strings.HasSuffix(lower, ".excalidraw.svg"):
			return "Excalidraw 白板"
		}
	}
	if d.Kind == wd.Kind3D {
		return "3D 模型 (" + strings.ToUpper(strings.TrimPrefix(d.Ext, ".")) + ")"
	}
	return kindDisplayName(d.Kind)
}

func kindDisplayName(kind wd.DocKind) string {
	switch kind {
	case wd.KindWord:
		return "Word 文档"
	case wd.KindExcel:
		return "Excel 表格"
	case wd.KindTable:
		return "数据表格"
	case wd.KindPPT:
		return "PPT 演示"
	case wd.KindPDF:
		return "PDF 文档"
	case wd.KindHTML:
		return "网页 / SVG"
	case wd.KindMarkdown:
		return "Markdown"
	case wd.KindDiagram:
		return "架构 / 思维导图"
	case wd.Kind3D:
		return "3D 模型"
	case wd.KindImage:
		return "图片"
	case wd.KindMedia:
		return "音视频文件"
	case wd.KindArchive:
		return "压缩归档"
	default:
		return "文本文档"
	}
}

func categoryBadgeStyle(cat wd.RedactionCategory) (fg, bg, dot ui.Color) {
	switch cat {
	case wd.CatOrg:
		return pal.indigo, pal.indigoBg, pal.indigo
	case wd.CatPerson:
		return pal.cobalt, pal.cobaltBg, pal.cobalt
	case wd.CatHost, wd.CatIP:
		return pal.amber, pal.amberBg, pal.amber
	case wd.CatSecret:
		return pal.crimson, pal.crimsonBg, pal.crimson
	default:
		return pal.inkSecondary, pal.subtle, pal.inkPrimary
	}
}

func obsidianButton(ctx *ui.Context, label string, primary bool) ui.Element {
	btn := ui.ButtonBase(ctx).
		Height(28).
		Padding(0, 12).
		Radius(6).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Cursor(ui.CursorPointer).
		Shrink(0)
	if primary {
		btn.Background(pal.accent).Shadow(0, 1, 3, 0, ui.RGBA(0xB4, 0x69, 0x1E, 0.24))
		if btn.Hovered() {
			btn.Background(pal.accentHover)
		}
		btn.Children(func() {
			ui.Text(ctx, label).FontSize(12).FontWeight(600).TextColor(pal.white).SingleLine()
		})
	} else {
		btn.Background(pal.canvas).Border(1, pal.borderStrong)
		if btn.Hovered() {
			btn.Background(pal.subtle).BorderColor(pal.accentBorder)
		}
		btn.Children(func() {
			ui.Text(ctx, label).FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
		})
	}
	return btn
}

func obsidianToggle(ctx *ui.Context, on bool, locked bool) ui.Element {
	track := ui.Row(ctx).
		Width(34).
		Height(19).
		Radius(10).
		Padding(2).
		AlignItems(ui.Center).
		Cursor(ui.CursorPointer).
		Shrink(0)
	if on {
		if locked {
			track.Background(pal.inkMuted)
		} else {
			track.Background(pal.accent)
		}
		track.Justify(ui.End)
	} else {
		track.Background(pal.borderStrong).Justify(ui.Start)
	}
	track.Children(func() {
		ui.Box(ctx).Size(15, 15).Radius(8).Background(pal.white)
	})
	return track
}

func chipPill(ctx *ui.Context, label string, active bool) ui.Element {
	el := ui.Row(ctx).
		Height(24).
		Padding(0, 9).
		Radius(5).
		AlignItems(ui.Center).
		Cursor(ui.CursorPointer).
		Shrink(0)
	if active {
		el.Background(pal.accent)
		el.Children(func() {
			ui.Text(ctx, label).FontSize(12).FontWeight(600).TextColor(pal.white).SingleLine()
		})
	} else {
		el.Background(pal.chrome)
		if el.Hovered() {
			el.Background(pal.hover)
		}
		el.Children(func() {
			ui.Text(ctx, label).FontSize(12).TextColor(pal.inkSecondary).SingleLine()
		})
	}
	return el
}

func fileDocBadge(ctx *ui.Context, d wd.Document) {
	label, fg, bg := docBadgeStyle(d)
	ui.Row(ctx).
		Height(20).
		MinWidth(24).
		Padding(0, 5).
		Radius(4).
		Background(bg).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Shrink(0).
		Children(func() {
			ui.Text(ctx, label).FontSize(11).FontWeight(700).TextColor(fg).SingleLine()
		})
}

func fileKindBadge(ctx *ui.Context, kind wd.DocKind) {
	label, fg, bg := kindBadgeStyle(kind)
	ui.Row(ctx).
		Height(20).
		MinWidth(24).
		Padding(0, 5).
		Radius(4).
		Background(bg).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Shrink(0).
		Children(func() {
			ui.Text(ctx, label).FontSize(11).FontWeight(700).TextColor(fg).SingleLine()
		})
}
