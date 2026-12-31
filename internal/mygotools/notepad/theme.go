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

	editorBg   ui.Color
	toolbarBg  ui.Color
	gutterBg   ui.Color
	chromeBg   ui.Color
	border     ui.Color
	hoverBg    ui.Color
	activeBg   ui.Color
	text       ui.Color
	textMuted  ui.Color
	lineNum    ui.Color
	lineNumCur ui.Color
	dirtyDot   ui.Color
	cleanDot   ui.Color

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
	editorBg:   ui.RGB(0xFF, 0xFF, 0xFF), // #FFFFFF crisp editor canvas
	toolbarBg:  ui.RGB(0xF9, 0xFA, 0xFB), // #F9FAFB airy neutral GitHub toolbar
	gutterBg:   ui.RGB(0xF6, 0xF8, 0xFA), // #F6F8FA authentic GitHub subtle gutter
	chromeBg:   ui.RGB(0xF0, 0xF2, 0xF5), // #F0F2F5 clean neutral ash title, tab strip & status bar (zero blue cast)
	border:     ui.RGB(0xD0, 0xD7, 0xDE), // #D0D7DE authentic GitHub Primer border
	hoverBg:    ui.RGB(0xE5, 0xE8, 0xEC), // #E5E8EC neutral hover state
	activeBg:   ui.RGB(0xED, 0xF2, 0xF8), // #EDF2F8 restrained literary steel active tint
	text:       ui.RGB(0x1F, 0x23, 0x28), // #1F2328 GitHub Primer high-contrast ink
	textMuted:  ui.RGB(0x57, 0x60, 0x6A), // #57606A crisp GitHub muted ink
	lineNum:    ui.RGB(0x6E, 0x77, 0x81), // #6E7781 crisp gutter numbers
	lineNumCur: ui.RGB(0x1F, 0x23, 0x28),
	dirtyDot:   ui.RGB(0xCF, 0x22, 0x2E), // #CF222E GitHub crimson
	cleanDot:   ui.RGB(0x3B, 0x5B, 0x8A), // #3B5B8A calm fountain-pen steel ink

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
	toolbarBg:  ui.RGB(0x16, 0x1B, 0x22), // #161B22 elevated toolbar
	gutterBg:   ui.RGB(0x11, 0x16, 0x1D), // #11161D subtle dark gutter
	chromeBg:   ui.RGB(0x18, 0x20, 0x2A), // #18202A cool dark slate chrome
	border:     ui.RGB(0x30, 0x36, 0x3D), // #30363D
	hoverBg:    ui.RGB(0x21, 0x26, 0x2D), // #21262D
	activeBg:   ui.RGB(0x1F, 0x2D, 0x3D), // #1F2D3D
	text:       ui.RGB(0xE6, 0xED, 0xF3), // #E6EDF3
	textMuted:  ui.RGB(0x94, 0xA3, 0xB8), // #94A3B8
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
	cfg := mygoui.PresetConfig(mygoui.PresetNotepad)
	switch notepad.NormalizeTheme(mode) {
	case notepad.ThemeGitHubDark:
		ctx.SetTheme(cfg.Theme(true))
		return mygoui.Tokens(ctx), &githubDarkPalette
	case notepad.ThemeFollowApp:
		mygoui.ApplyPreset(ctx, mygoui.PresetNotepad)
		tk := mygoui.Tokens(ctx)
		if tk.Dark {
			p := githubDarkPalette
			p.key = "follow-dark"
			p.editorBg = tk.BgContainer
			p.toolbarBg = tk.BgContainerSecondary
			p.gutterBg = tk.BgContainerSecondary
			p.chromeBg = tk.BgLayout
			p.border = tk.BorderSecondary
			return tk, &p
		}
		p := githubLightPalette
		p.key = "follow-light"
		p.editorBg = tk.BgContainer
		p.toolbarBg = tk.BgContainerSecondary
		p.chromeBg = tk.BgLayout
		p.border = tk.Border
		return tk, &p
	default:
		ctx.SetTheme(cfg.Theme(false))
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
