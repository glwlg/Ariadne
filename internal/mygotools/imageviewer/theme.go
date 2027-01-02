package imageviewerui

import (
	"fancun/internal/mygoui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type viewerPalette struct {
	dark          bool
	canvasBg      s.Color
	chromeBg      s.Color
	surfaceBg     s.Color
	hoverBg       s.Color
	activeBg      s.Color
	thumbActiveBg s.Color
	border        s.Color
	text          s.Color
	textMuted     s.Color
	accent        s.Color
	accentSoft    s.Color
	pinActiveBg   s.Color
	pinActiveText s.Color
	badgeBg       s.Color
	badgeText     s.Color
	checkerA      s.Color
	checkerB      s.Color
	dividerLine   s.Color
	handleBg      s.Color
	handleFg      s.Color
	glassTint     s.Color
}

var (
	darkViewerPalette = viewerPalette{
		dark:          true,
		canvasBg:      s.RGB(0x0D, 0x11, 0x17),
		chromeBg:      s.RGB(0x16, 0x1B, 0x22),
		surfaceBg:     s.RGB(0x21, 0x26, 0x2D),
		hoverBg:       s.RGB(0x29, 0x30, 0x3B),
		activeBg:      s.RGBA(0x2F, 0x81, 0xF7, 0.24),
		thumbActiveBg: s.RGBA(0x2F, 0x81, 0xF7, 0.28),
		border:        s.RGB(0x30, 0x36, 0x3D),
		text:          s.RGB(0xE6, 0xED, 0xF3),
		textMuted:     s.RGB(0x8B, 0x94, 0x9E),
		accent:        s.RGB(0x2F, 0x81, 0xF7),
		accentSoft:    s.RGBA(0x2F, 0x81, 0xF7, 0.18),
		pinActiveBg:   s.RGBA(0xF0, 0x88, 0x3E, 0.20),
		pinActiveText: s.RGB(0xFF, 0xA6, 0x57),
		badgeBg:       s.RGBA(0x16, 0x1B, 0x22, 0.84),
		badgeText:     s.RGB(0xE6, 0xED, 0xF3),
		checkerA:      s.RGB(0x1B, 0x20, 0x28),
		checkerB:      s.RGB(0x25, 0x2B, 0x35),
		dividerLine:   s.RGBA(0xFF, 0xFF, 0xFF, 0.92),
		handleBg:      s.RGB(0x16, 0x1B, 0x22),
		handleFg:      s.RGB(0xFF, 0xFF, 0xFF),
		glassTint:     s.RGBA(0x16, 0x1B, 0x22, 0.45),
	}

	lightViewerPalette = viewerPalette{
		dark:          false,
		canvasBg:      s.RGB(0xF3, 0xF5, 0xF8),
		chromeBg:      s.RGB(0xFF, 0xFF, 0xFF),
		surfaceBg:     s.RGB(0xEA, 0xEE, 0xF2),
		hoverBg:       s.RGB(0xE1, 0xE6, 0xEC),
		activeBg:      s.RGBA(0x09, 0x69, 0xDA, 0.16),
		thumbActiveBg: s.RGBA(0x09, 0x69, 0xDA, 0.16),
		border:        s.RGB(0xD0, 0xD7, 0xDE),
		text:          s.RGB(0x1F, 0x23, 0x28),
		textMuted:     s.RGB(0x59, 0x63, 0x6E),
		accent:        s.RGB(0x09, 0x69, 0xDA),
		accentSoft:    s.RGBA(0x09, 0x69, 0xDA, 0.12),
		pinActiveBg:   s.RGBA(0xD9, 0x77, 0x06, 0.15),
		pinActiveText: s.RGB(0xB4, 0x53, 0x09),
		badgeBg:       s.RGBA(0xFF, 0xFF, 0xFF, 0.86),
		badgeText:     s.RGB(0x1F, 0x23, 0x28),
		checkerA:      s.RGB(0xE6, 0xE9, 0xED),
		checkerB:      s.RGB(0xF6, 0xF8, 0xFA),
		dividerLine:   s.RGBA(0x09, 0x69, 0xDA, 0.94),
		handleBg:      s.RGB(0xFF, 0xFF, 0xFF),
		handleFg:      s.RGB(0x09, 0x69, 0xDA),
		glassTint:     s.RGBA(0xFF, 0xFF, 0xFF, 0.55),
	}
)

func paletteFor(dark bool) *viewerPalette {
	if dark {
		return &darkViewerPalette
	}
	return &lightViewerPalette
}

func applyViewerThemeToContext(ctx *ui.Context, dark bool) {
	if ctx == nil {
		return
	}
	ctx.SetTheme(mygoui.BuildTheme(mygoui.PresetSlate, dark))
}
