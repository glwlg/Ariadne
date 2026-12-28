package notepadui

import (
	"fancun/internal/mygoui"
	"fancun/internal/notepad"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// notepadPalette holds the active Notepad theme colors (default: GitHub Primer Light).
type notepadPalette struct {
	key string

	editorBg    ui.Color
	chromeBg    ui.Color
	border      ui.Color
	hoverBg     ui.Color
	activeBg    ui.Color
	text        ui.Color
	textMuted   ui.Color
	lineNum     ui.Color
	lineNumCur  ui.Color
	dirtyDot    ui.Color
	cleanDot    ui.Color

	// Syntax tokens
	synKeyword  ui.Color
	synString   ui.Color
	synNumber   ui.Color
	synTag      ui.Color
	synKey      ui.Color
	synConst    ui.Color
	synAccent   ui.Color
	synComment  ui.Color
	synPunct    ui.Color
	synLink     ui.Color
	findMatch   ui.Color
	findActive  ui.Color
}

var githubLightPalette = notepadPalette{
	key:        "github-light",
	editorBg:   ui.RGB(0xFF, 0xFF, 0xFF), // #FFFFFF
	chromeBg:   ui.RGB(0xF6, 0xF8, 0xFA), // #F6F8FA GitHub canvas subtle
	border:     ui.RGB(0xD0, 0xD7, 0xDE), // #D0D7DE GitHub border default
	hoverBg:    ui.RGB(0xEA, 0xEE, 0xF2), // #EAEEF2
	activeBg:   ui.RGB(0xDD, 0xF4, 0xFF), // #DDF4FF GitHub accent subtle
	text:       ui.RGB(0x1F, 0x23, 0x28), // #1F2328 GitHub fg default
	textMuted:  ui.RGB(0x65, 0x6D, 0x76), // #656D76 GitHub fg muted
	lineNum:    ui.RGB(0x8C, 0x95, 0x9F), // #8C959F
	lineNumCur: ui.RGB(0x1F, 0x23, 0x28),
	dirtyDot:   ui.RGB(0xCF, 0x22, 0x2E), // #CF222E
	cleanDot:   ui.RGB(0x09, 0x69, 0xDA), // #0969DA

	// GitHub Primer Light syntax highlighting
	synKeyword: ui.RGB(0xCF, 0x22, 0x2E), // #CF222E crimson red
	synString:  ui.RGB(0x0A, 0x30, 0x69), // #0A3069 deep navy
	synNumber:  ui.RGB(0x05, 0x50, 0xAE), // #0550AE royal blue
	synTag:     ui.RGB(0x11, 0x63, 0x29), // #116329 forest green
	synKey:     ui.RGB(0x05, 0x50, 0xAE), // #0550AE royal blue
	synConst:   ui.RGB(0x05, 0x50, 0xAE), // #0550AE royal blue
	synAccent:  ui.RGB(0x82, 0x50, 0xDF), // #8250DF purple
	synComment: ui.RGB(0x6E, 0x77, 0x81), // #6E7781 muted gray
	synPunct:   ui.RGB(0x57, 0x60, 0x6A), // #57606A
	synLink:    ui.RGB(0x09, 0x69, 0xDA), // #0969DA GitHub link blue
	findMatch:  ui.RGB(0xBF, 0x87, 0x00), // #BF8700 attention amber
	findActive: ui.RGB(0xCF, 0x22, 0x2E), // #CF222E danger red
}

var githubDarkPalette = notepadPalette{
	key:        "github-dark",
	editorBg:   ui.RGB(0x0D, 0x11, 0x17), // #0D1117 GitHub Dark canvas default
	chromeBg:   ui.RGB(0x16, 0x1B, 0x22), // #161B22 GitHub Dark canvas subtle
	border:     ui.RGB(0x30, 0x36, 0x3D), // #30363D
	hoverBg:    ui.RGB(0x21, 0x26, 0x2D), // #21262D
	activeBg:   ui.RGB(0x1F, 0x2D, 0x3D), // #1F2D3D
	text:       ui.RGB(0xE6, 0xED, 0xF3), // #E6EDF3
	textMuted:  ui.RGB(0x8B, 0x94, 0x9E), // #8B949E
	lineNum:    ui.RGB(0x6E, 0x76, 0x81), // #6E7681
	lineNumCur: ui.RGB(0xE6, 0xED, 0xF3),
	dirtyDot:   ui.RGB(0xF8, 0x51, 0x49), // #F85149
	cleanDot:   ui.RGB(0x58, 0xA6, 0xFF), // #58A6FF

	// GitHub Primer Dark syntax highlighting
	synKeyword: ui.RGB(0xFF, 0x7B, 0x72), // #FF7B72 coral red
	synString:  ui.RGB(0xA5, 0xD6, 0xFF), // #A5D6FF ice blue
	synNumber:  ui.RGB(0x79, 0xC0, 0xFF), // #79C0FF sky blue
	synTag:     ui.RGB(0x7E, 0xE7, 0x87), // #7EE787 mint green
	synKey:     ui.RGB(0x79, 0xC0, 0xFF), // #79C0FF sky blue
	synConst:   ui.RGB(0x79, 0xC0, 0xFF), // #79C0FF sky blue
	synAccent:  ui.RGB(0xD2, 0xA8, 0xFF), // #D2A8FF lavender
	synComment: ui.RGB(0x8B, 0x94, 0x9E), // #8B949E
	synPunct:   ui.RGB(0x8B, 0x94, 0x9E), // #8B949E
	synLink:    ui.RGB(0x58, 0xA6, 0xFF), // #58A6FF link blue
	findMatch:  ui.RGB(0xD2, 0x99, 0x22), // #D29922
	findActive: ui.RGB(0xF8, 0x51, 0x49), // #F85149
}

func applyNotepadTheme(ctx *ui.Context, mode notepad.Theme) (*theme.Tokens, *notepadPalette) {
	switch notepad.NormalizeTheme(mode) {
	case notepad.ThemeGitHubDark:
		ctx.SetTheme(theme.Default().Theme(true))
		return mygoui.Tokens(ctx), &githubDarkPalette
	case notepad.ThemeFollowApp:
		mygoui.Apply(ctx)
		tk := mygoui.Tokens(ctx)
		if tk.Dark {
			p := githubDarkPalette
			p.key = "follow-dark"
			p.editorBg = tk.BgContainer
			p.chromeBg = tk.BgLayout
			p.border = tk.BorderSecondary
			return tk, &p
		}
		p := githubLightPalette
		p.key = "follow-light"
		p.editorBg = tk.BgContainer
		p.chromeBg = tk.BgLayout
		p.border = tk.BorderSecondary
		return tk, &p
	default:
		ctx.SetTheme(theme.Default().Theme(false))
		return mygoui.Tokens(ctx), &githubLightPalette
	}
}

func notepadDividerH(ctx *ui.Context, pal *notepadPalette) {
	ui.Box(ctx).Height(1).AlignSelf(ui.Stretch).Background(pal.border).Shrink(0)
}

func notepadDividerV(ctx *ui.Context, pal *notepadPalette) {
	ui.Box(ctx).Width(1).Height(16).Background(pal.border).Shrink(0)
}

func notepadDividerVFull(ctx *ui.Context, pal *notepadPalette) {
	ui.Box(ctx).Width(1).AlignSelf(ui.Stretch).Background(pal.border).Shrink(0)
}
