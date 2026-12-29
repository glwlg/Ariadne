package imageviewerui

import (
	"fancun/internal/mygoui"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

type viewerPalette struct {
	dark          bool
	canvasBg      ui.Color
	chromeBg      ui.Color
	surfaceBg     ui.Color
	hoverBg       ui.Color
	activeBg      ui.Color
	thumbActiveBg ui.Color
	border        ui.Color
	text          ui.Color
	textMuted     ui.Color
	accent        ui.Color
	accentSoft    ui.Color
	pinActiveBg   ui.Color
	pinActiveText ui.Color
	badgeBg       ui.Color
	badgeText     ui.Color
	checkerA      ui.Color
	checkerB      ui.Color
	dividerLine   ui.Color
	handleBg      ui.Color
	handleFg      ui.Color
}

var (
	darkViewerPalette = viewerPalette{
		dark:          true,
		canvasBg:      ui.RGB(0x0D, 0x11, 0x17),
		chromeBg:      ui.RGB(0x16, 0x1B, 0x22),
		surfaceBg:     ui.RGB(0x21, 0x26, 0x2D),
		hoverBg:       ui.RGB(0x29, 0x30, 0x3B),
		activeBg:      ui.RGBA(0x2F, 0x81, 0xF7, 0.22),
		thumbActiveBg: ui.RGBA(0x2F, 0x81, 0xF7, 0.28),
		border:        ui.RGB(0x30, 0x36, 0x3D),
		text:          ui.RGB(0xE6, 0xED, 0xF3),
		textMuted:     ui.RGB(0x8B, 0x94, 0x9E),
		accent:        ui.RGB(0x2F, 0x81, 0xF7),
		accentSoft:    ui.RGBA(0x2F, 0x81, 0xF7, 0.18),
		pinActiveBg:   ui.RGBA(0xF0, 0x88, 0x3E, 0.20),
		pinActiveText: ui.RGB(0xFF, 0xA6, 0x57),
		badgeBg:       ui.RGBA(0x16, 0x1B, 0x22, 0.85),
		badgeText:     ui.RGB(0xE6, 0xED, 0xF3),
		checkerA:      ui.RGB(0x1B, 0x20, 0x28),
		checkerB:      ui.RGB(0x25, 0x2B, 0x35),
		dividerLine:   ui.RGBA(0xFF, 0xFF, 0xFF, 0.92),
		handleBg:      ui.RGB(0x16, 0x1B, 0x22),
		handleFg:      ui.RGB(0xFF, 0xFF, 0xFF),
	}

	lightViewerPalette = viewerPalette{
		dark:          false,
		canvasBg:      ui.RGB(0xF3, 0xF5, 0xF8),
		chromeBg:      ui.RGB(0xFF, 0xFF, 0xFF),
		surfaceBg:     ui.RGB(0xEA, 0xEE, 0xF2),
		hoverBg:       ui.RGB(0xE1, 0xE6, 0xEC),
		activeBg:      ui.RGBA(0x09, 0x69, 0xDA, 0.14),
		thumbActiveBg: ui.RGBA(0x09, 0x69, 0xDA, 0.16),
		border:        ui.RGB(0xD0, 0xD7, 0xDE),
		text:          ui.RGB(0x1F, 0x23, 0x28),
		textMuted:     ui.RGB(0x59, 0x63, 0x6E),
		accent:        ui.RGB(0x09, 0x69, 0xDA),
		accentSoft:    ui.RGBA(0x09, 0x69, 0xDA, 0.12),
		pinActiveBg:   ui.RGBA(0xD9, 0x77, 0x06, 0.15),
		pinActiveText: ui.RGB(0xB4, 0x53, 0x09),
		badgeBg:       ui.RGBA(0xFF, 0xFF, 0xFF, 0.86),
		badgeText:     ui.RGB(0x1F, 0x23, 0x28),
		checkerA:      ui.RGB(0xE6, 0xE9, 0xED),
		checkerB:      ui.RGB(0xF6, 0xF8, 0xFA),
		dividerLine:   ui.RGBA(0x09, 0x69, 0xDA, 0.94),
		handleBg:      ui.RGB(0xFF, 0xFF, 0xFF),
		handleFg:      ui.RGB(0x09, 0x69, 0xDA),
	}
)

func applyViewerTheme(ctx *ui.Context, dark bool) (*theme.Tokens, *viewerPalette) {
	ctx.SetTheme(theme.Default().Theme(dark))
	if dark {
		return mygoui.Tokens(ctx), &darkViewerPalette
	}
	return mygoui.Tokens(ctx), &lightViewerPalette
}
