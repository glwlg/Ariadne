package workdocsui

import (
	"strings"
	"sync"

	"fancun/assets"
	"fancun/internal/mygoui"
	wd "fancun/internal/workdocs"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Warm Linen Stone + Burnished Amber-Gold palette matching the Work Docs
// graphite folder + parchment pages + golden shield logo, automatically adapting
// to both Light and Dark themes via style.LightDark and style.Palette.
type obsidianPalette struct {
	canvas       s.Color
	toolbar      s.Color
	chrome       s.Color
	rail         s.Color
	listBg       s.Color
	subtle       s.Color
	hover        s.Color
	selected     s.Color
	border       s.Color
	borderStrong s.Color

	inkPrimary   s.Color
	inkSecondary s.Color
	inkMuted     s.Color
	white        s.Color

	accent       s.Color
	accentHover  s.Color
	accentText   s.Color
	accentBg     s.Color
	accentBorder s.Color

	cobalt       s.Color
	cobaltHover  s.Color
	cobaltText   s.Color
	cobaltBg     s.Color
	cobaltBorder s.Color

	indigo   s.Color
	indigoBg s.Color

	amber       s.Color
	amberBg     s.Color
	amberBorder s.Color

	emerald       s.Color
	emeraldBg     s.Color
	emeraldBorder s.Color

	crimson       s.Color
	crimsonBg     s.Color
	crimsonBorder s.Color

	searchHitBg s.Color
	diffAddBg   s.Color
	diffAddText s.Color
	diffDelBg   s.Color
	diffDelText s.Color
	statusDot   s.Color
}

var pal = obsidianPalette{
	canvas:       s.LightDark(s.RGB(0xFF, 0xFF, 0xFF), s.RGB(0x1E, 0x20, 0x25)),
	toolbar:      s.LightDark(s.RGB(0xFA, 0xF8, 0xF4), s.RGB(0x1A, 0x1C, 0x21)),
	chrome:       s.LightDark(s.RGB(0xEF, 0xEC, 0xE6), s.RGB(0x14, 0x15, 0x18)),
	rail:         s.LightDark(s.RGB(0xF6, 0xF4, 0xEF), s.RGB(0x18, 0x1A, 0x1F)),
	listBg:       s.LightDark(s.RGB(0xFA, 0xF8, 0xF4), s.RGB(0x17, 0x19, 0x1E)),
	subtle:       s.LightDark(s.RGB(0xF2, 0xEF, 0xE9), s.RGB(0x25, 0x28, 0x30)),
	hover:        s.LightDark(s.RGB(0xE8, 0xE3, 0xDA), s.RGB(0x2C, 0x30, 0x3A)),
	selected:     s.LightDark(s.RGB(0xFB, 0xF2, 0xE1), s.RGB(0x36, 0x28, 0x18)),
	border:       s.LightDark(s.RGB(0xE2, 0xDD, 0xD3), s.RGB(0x2B, 0x2F, 0x38)),
	borderStrong: s.LightDark(s.RGB(0xCE, 0xC7, 0xB9), s.RGB(0x3A, 0x3F, 0x4B)),

	inkPrimary:   s.LightDark(s.RGB(0x1C, 0x19, 0x17), s.RGB(0xF4, 0xF4, 0xF5)),
	inkSecondary: s.LightDark(s.RGB(0x44, 0x40, 0x3C), s.RGB(0xC8, 0xCC, 0xD4)),
	inkMuted:     s.LightDark(s.RGB(0x73, 0x6C, 0x65), s.RGB(0x94, 0x99, 0xA4)),
	white:        s.RGB(0xFF, 0xFF, 0xFF),

	accent:       s.LightDark(s.RGB(0xB4, 0x69, 0x1E), s.RGB(0xE0, 0x9B, 0x4A)),
	accentHover:  s.LightDark(s.RGB(0x9A, 0x55, 0x16), s.RGB(0xEC, 0xB3, 0x6D)),
	accentText:   s.LightDark(s.RGB(0x8C, 0x4A, 0x12), s.RGB(0xF0, 0xBC, 0x7A)),
	accentBg:     s.LightDark(s.RGB(0xFD, 0xF6, 0xEA), s.RGB(0x34, 0x25, 0x15)),
	accentBorder: s.LightDark(s.RGB(0xE6, 0xC6, 0x94), s.RGB(0x78, 0x4F, 0x24)),

	cobalt:       s.LightDark(s.RGB(0x25, 0x63, 0xEB), s.RGB(0x60, 0xA5, 0xFA)),
	cobaltHover:  s.LightDark(s.RGB(0x1D, 0x4E, 0xD8), s.RGB(0x93, 0xC5, 0xFD)),
	cobaltText:   s.LightDark(s.RGB(0x1E, 0x40, 0xAF), s.RGB(0x93, 0xC5, 0xFD)),
	cobaltBg:     s.LightDark(s.RGB(0xEF, 0xF6, 0xFF), s.RGB(0x17, 0x25, 0x54)),
	cobaltBorder: s.LightDark(s.RGB(0xBF, 0xDB, 0xFE), s.RGB(0x1E, 0x3A, 0x8A)),

	indigo:   s.LightDark(s.RGB(0x4F, 0x46, 0xE5), s.RGB(0xA5, 0xB4, 0xFC)),
	indigoBg: s.LightDark(s.RGB(0xEE, 0xF2, 0xFF), s.RGB(0x1E, 0x1B, 0x4B)),

	amber:       s.LightDark(s.RGB(0xB4, 0x53, 0x09), s.RGB(0xFB, 0xBF, 0x24)),
	amberBg:     s.LightDark(s.RGB(0xFF, 0xFB, 0xEB), s.RGB(0x2D, 0x23, 0x0E)),
	amberBorder: s.LightDark(s.RGB(0xFD, 0xE6, 0x8A), s.RGB(0x78, 0x35, 0x0F)),

	emerald:       s.LightDark(s.RGB(0x04, 0x78, 0x57), s.RGB(0x34, 0xD3, 0x99)),
	emeraldBg:     s.LightDark(s.RGB(0xEC, 0xFD, 0xF5), s.RGB(0x0F, 0x29, 0x20)),
	emeraldBorder: s.LightDark(s.RGB(0xA7, 0xF3, 0xD0), s.RGB(0x16, 0x65, 0x34)),

	crimson:       s.LightDark(s.RGB(0xBE, 0x12, 0x3C), s.RGB(0xFB, 0x71, 0x85)),
	crimsonBg:     s.LightDark(s.RGB(0xFF, 0xF1, 0xF2), s.RGB(0x2E, 0x16, 0x1A)),
	crimsonBorder: s.LightDark(s.RGB(0xFE, 0xCD, 0xD3), s.RGB(0x88, 0x13, 0x37)),

	searchHitBg: s.LightDark(s.RGB(0xFE, 0xF0, 0x8A), s.RGB(0x66, 0x4D, 0x03)),
	diffAddBg:   s.LightDark(s.RGB(0xF0, 0xFD, 0xF4), s.RGB(0x0F, 0x29, 0x1A)),
	diffAddText: s.LightDark(s.RGB(0x16, 0x65, 0x34), s.RGB(0x86, 0xEF, 0xAC)),
	diffDelBg:   s.LightDark(s.RGB(0xFE, 0xF2, 0xF2), s.RGB(0x2D, 0x14, 0x16)),
	diffDelText: s.LightDark(s.RGB(0x99, 0x1B, 0x1B), s.RGB(0xFC, 0xA5, 0xA5)),
	statusDot:   s.LightDark(s.RGB(0x10, 0xB9, 0x81), s.RGB(0x34, 0xD3, 0x99)),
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

func kindBadgeStyle(kind wd.DocKind) (label string, fg s.Color, bg s.Color) {
	switch kind {
	case wd.KindWord:
		return "W", s.LightDark(s.RGB(0x1D, 0x4E, 0xD8), s.RGB(0x93, 0xC5, 0xFD)), s.LightDark(s.RGB(0xDB, 0xEA, 0xFE), s.RGB(0x17, 0x25, 0x54))
	case wd.KindExcel:
		return "X", s.LightDark(s.RGB(0x04, 0x78, 0x57), s.RGB(0x6E, 0xE7, 0xB7)), s.LightDark(s.RGB(0xD1, 0xFA, 0xE5), s.RGB(0x06, 0x3A, 0x2C))
	case wd.KindTable:
		return "CSV", s.LightDark(s.RGB(0x0F, 0x76, 0x6E), s.RGB(0x5E, 0xEA, 0xD4)), s.LightDark(s.RGB(0xCC, 0xFB, 0xF1), s.RGB(0x11, 0x3A, 0x38))
	case wd.KindPPT:
		return "P", s.LightDark(s.RGB(0xC2, 0x41, 0x0C), s.RGB(0xFD, 0xBA, 0x74)), s.LightDark(s.RGB(0xFF, 0xED, 0xD5), s.RGB(0x43, 0x1E, 0x0E))
	case wd.KindPDF:
		return "PDF", s.LightDark(s.RGB(0xB9, 0x1C, 0x1C), s.RGB(0xFC, 0xA5, 0xA5)), s.LightDark(s.RGB(0xFE, 0xE2, 0xE2), s.RGB(0x45, 0x15, 0x15))
	case wd.KindHTML:
		return "HTML", s.LightDark(s.RGB(0x03, 0x69, 0xA1), s.RGB(0x7D, 0xD3, 0xFC)), s.LightDark(s.RGB(0xE0, 0xF2, 0xFE), s.RGB(0x0C, 0x32, 0x4B))
	case wd.KindMarkdown:
		return "MD", s.LightDark(s.RGB(0x4F, 0x46, 0xE5), s.RGB(0xA5, 0xB4, 0xFC)), s.LightDark(s.RGB(0xEE, 0xF2, 0xFF), s.RGB(0x1E, 0x1B, 0x4B))
	case wd.KindDiagram:
		return "图", s.LightDark(s.RGB(0x0F, 0x76, 0x6E), s.RGB(0x5E, 0xEA, 0xD4)), s.LightDark(s.RGB(0xCC, 0xFB, 0xF1), s.RGB(0x11, 0x3A, 0x38))
	case wd.Kind3D:
		return "3D", s.LightDark(s.RGB(0x6D, 0x28, 0xD9), s.RGB(0xC4, 0xB5, 0xFD)), s.LightDark(s.RGB(0xED, 0xE9, 0xFE), s.RGB(0x2E, 0x10, 0x65))
	case wd.KindImage:
		return "IMG", s.LightDark(s.RGB(0x6D, 0x28, 0xD9), s.RGB(0xC4, 0xB5, 0xFD)), s.LightDark(s.RGB(0xED, 0xE9, 0xFE), s.RGB(0x2E, 0x10, 0x65))
	case wd.KindMedia:
		return "AV", s.LightDark(s.RGB(0x93, 0x33, 0xEA), s.RGB(0xD8, 0xB4, 0xFE)), s.LightDark(s.RGB(0xF3, 0xE8, 0xFF), s.RGB(0x3B, 0x07, 0x64))
	case wd.KindArchive:
		return "ZIP", s.LightDark(s.RGB(0xB4, 0x53, 0x09), s.RGB(0xFC, 0xD3, 0x4D)), s.LightDark(s.RGB(0xFE, 0xF3, 0xC7), s.RGB(0x42, 0x26, 0x0B))
	default:
		return "TXT", s.LightDark(s.RGB(0x33, 0x41, 0x55), s.RGB(0xCB, 0xD5, 0xE1)), s.LightDark(s.RGB(0xE2, 0xE8, 0xF0), s.RGB(0x27, 0x2E, 0x3A))
	}
}

func docBadgeStyle(d wd.Document) (label string, fg s.Color, bg s.Color) {
	if d.Kind == wd.KindDiagram {
		lower := strings.ToLower(d.Name)
		switch {
		case strings.HasSuffix(lower, ".drawio") || strings.HasSuffix(lower, ".dio") || strings.HasSuffix(lower, ".drawio.xml") || strings.HasSuffix(lower, ".drawio.svg"):
			return "DRAW", s.LightDark(s.RGB(0x0F, 0x76, 0x6E), s.RGB(0x5E, 0xEA, 0xD4)), s.LightDark(s.RGB(0xCC, 0xFB, 0xF1), s.RGB(0x11, 0x3A, 0x38))
		case strings.HasSuffix(lower, ".xmind"):
			return "MIND", s.LightDark(s.RGB(0x04, 0x78, 0x57), s.RGB(0x6E, 0xE7, 0xB7)), s.LightDark(s.RGB(0xD1, 0xFA, 0xE5), s.RGB(0x06, 0x3A, 0x2C))
		case strings.HasSuffix(lower, ".mmd") || strings.HasSuffix(lower, ".mermaid"):
			return "MMD", s.LightDark(s.RGB(0x4F, 0x46, 0xE5), s.RGB(0xA5, 0xB4, 0xFC)), s.LightDark(s.RGB(0xEE, 0xF2, 0xFF), s.RGB(0x1E, 0x1B, 0x4B))
		case strings.HasSuffix(lower, ".excalidraw") || strings.HasSuffix(lower, ".excalidraw.json") || strings.HasSuffix(lower, ".excalidraw.svg"):
			return "白板", s.LightDark(s.RGB(0xB4, 0x53, 0x09), s.RGB(0xFC, 0xD3, 0x4D)), s.LightDark(s.RGB(0xFE, 0xF3, 0xC7), s.RGB(0x42, 0x26, 0x0B))
		}
	}
	if d.Kind == wd.KindText && (d.Ext == ".json" || d.Ext == ".jsonc") {
		return "JSON", pal.accentText, pal.accentBg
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

func categoryBadgeStyle(cat wd.RedactionCategory) (fg, bg, dot s.Color) {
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

func dirAccessStyle(acc wd.DirAccess) (label string, fg, bg, border s.Color) {
	switch acc {
	case wd.AccessDeny:
		return "禁止 AI 访问", pal.crimson, pal.crimsonBg, pal.crimsonBorder
	case wd.AccessReadOnly:
		return "只读 · 脱敏", pal.amber, pal.amberBg, pal.amberBorder
	default:
		return "读写 · 脱敏", pal.accentText, pal.accentBg, pal.accentBorder
	}
}

// wdButton creates a warm-stone or amber-accent button using declarative mygo 1.0 hover/press states.
func wdButton(label string, primary bool, onClick func(), extra ...s.Attr) ui.Element {
	attrs := []s.Attr{
		s.Height(28),
		s.Padding(0, 12),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
	}
	var textColor s.Color
	var fw s.Weight
	if primary {
		attrs = append(attrs,
			s.Background(pal.accent),
			s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(0xB4, 0x69, 0x1E, 0.24)}),
			s.Hover(s.Background(pal.accentHover)),
			s.Pressed(s.Opacity(0.92)),
		)
		textColor = pal.white
		fw = s.Semibold
	} else {
		attrs = append(attrs,
			s.Background(pal.canvas),
			s.BorderWidth(1),
			s.BorderColor(pal.borderStrong),
			s.Hover(s.Background(pal.subtle), s.BorderColor(pal.accentBorder)),
			s.Pressed(s.Background(pal.hover)),
		)
		textColor = pal.inkPrimary
		fw = s.Medium
	}
	attrs = append(attrs, extra...)
	btn := ui.ButtonBase().Style(attrs...)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(fw), s.TextColor(textColor), s.NoWrap(true))
	})
	return btn
}

// wdButtonDyn creates a button whose label and primary/enabled state react to signals.
func wdButtonDyn(label func() string, primary func() bool, disabled func() bool, onClick func(), extra ...s.Attr) ui.Element {
	attrs := []s.Attr{
		s.Height(28),
		s.Padding(0, 12),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			isDis := disabled != nil && disabled()
			isPri := primary != nil && primary()
			if isDis {
				return s.Of(
					s.Background(pal.subtle),
					s.BorderWidth(1),
					s.BorderColor(pal.border),
					s.Cursor(s.CursorDefault),
				)
			}
			if isPri {
				return s.Of(
					s.Background(pal.accent),
					s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(0xB4, 0x69, 0x1E, 0.24)}),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.accentHover)),
				)
			}
			return s.Of(
				s.Background(pal.canvas),
				s.BorderWidth(1),
				s.BorderColor(pal.borderStrong),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.subtle), s.BorderColor(pal.accentBorder)),
			)
		}),
	}
	attrs = append(attrs, extra...)
	btn := ui.ButtonBase()
	if disabled != nil {
		btn.Disabled(disabled)
	}
	btn.Style(attrs...)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Children(func() {
		ui.Text(label).Style(
			s.FontSize(12),
			s.NoWrap(true),
			s.Dynamic(func() s.Attr {
				if disabled != nil && disabled() {
					return s.Of(s.TextColor(pal.inkMuted), s.FontWeight(s.Medium))
				}
				if primary != nil && primary() {
					return s.Of(s.TextColor(pal.white), s.FontWeight(s.Semibold))
				}
				return s.Of(s.TextColor(pal.inkPrimary), s.FontWeight(s.Medium))
			}),
		)
	})
	return btn
}

// wdToggle renders a compact retained toggle switch.
func wdToggle(on func() bool, locked func() bool, onClick func()) ui.Element {
	track := ui.Row().Style(
		s.Width(34),
		s.Height(19),
		s.Radius(10),
		s.Padding(2),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			isOn := on != nil && on()
			isLocked := locked != nil && locked()
			if isOn {
				bg := pal.accent
				if isLocked {
					bg = pal.inkMuted
				}
				return s.Of(s.Background(bg), s.Justify(s.End))
			}
			return s.Of(s.Background(pal.borderStrong), s.Justify(s.Start))
		}),
	)
	if onClick != nil {
		track.OnClick(onClick)
	}
	track.Children(func() {
		ui.Box().Style(s.Width(15), s.Height(15), s.Radius(8), s.Background(pal.white))
	})
	return track
}

// chipPill renders a static or reactive filter chip pill.
func chipPill(label string, active func() bool, onClick func()) ui.Element {
	el := ui.Row().Style(
		s.Height(24),
		s.Padding(0, 9),
		s.Radius(5),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			if active != nil && active() {
				return s.Background(pal.accent)
			}
			return s.Of(s.Background(pal.chrome), s.Hover(s.Background(pal.hover)))
		}),
	)
	if onClick != nil {
		el.OnClick(onClick)
	}
	el.Children(func() {
		ui.Text(label).Style(
			s.FontSize(12),
			s.NoWrap(true),
			s.Dynamic(func() s.Attr {
				if active != nil && active() {
					return s.Of(s.FontWeight(s.Semibold), s.TextColor(pal.white))
				}
				return s.Of(s.FontWeight(s.Regular), s.TextColor(pal.inkSecondary))
			}),
		)
	})
	return el
}

func chipPillText(label func() string, active func() bool, onClick func()) ui.Element {
	el := ui.Row().Style(
		s.Height(24),
		s.Padding(0, 9),
		s.Radius(5),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			if active != nil && active() {
				return s.Background(pal.accent)
			}
			return s.Of(s.Background(pal.chrome), s.Hover(s.Background(pal.hover)))
		}),
	)
	if onClick != nil {
		el.OnClick(onClick)
	}
	el.Children(func() {
		ui.Text(label).Style(
			s.FontSize(12),
			s.NoWrap(true),
			s.Dynamic(func() s.Attr {
				if active != nil && active() {
					return s.Of(s.FontWeight(s.Semibold), s.TextColor(pal.white))
				}
				return s.Of(s.FontWeight(s.Regular), s.TextColor(pal.inkSecondary))
			}),
		)
	})
	return el
}

func fileDocBadge(d wd.Document) {
	label, fg, bg := docBadgeStyle(d)
	ui.Row().Style(
		s.Height(20),
		s.MinWidth(24),
		s.Padding(0, 5),
		s.Radius(4),
		s.Background(bg),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(label).Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(fg), s.NoWrap(true))
	})
}

func fileKindBadge(kind wd.DocKind) {
	label, fg, bg := kindBadgeStyle(kind)
	ui.Row().Style(
		s.Height(20),
		s.MinWidth(24),
		s.Padding(0, 5),
		s.Radius(4),
		s.Background(bg),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(label).Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(fg), s.NoWrap(true))
	})
}
