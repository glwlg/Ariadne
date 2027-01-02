package notepadui

import (
	"fancun/internal/mygoui"
	"fancun/internal/notepad"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

// Reactive GitHub Primer Light / Dark tokens for Notepad chrome and accents.
var (
	npEditorBg     = s.LightDark(s.RGB(0xFF, 0xFF, 0xFF), s.RGB(0x0D, 0x11, 0x17))
	npToolbarBg    = s.LightDark(s.RGB(0xF9, 0xFA, 0xFB), s.RGB(0x16, 0x1B, 0x22))
	npGutterBg     = s.LightDark(s.RGB(0xF6, 0xF8, 0xFA), s.RGB(0x11, 0x16, 0x1D))
	npChromeBg     = s.LightDark(s.RGB(0xF0, 0xF2, 0xF5), s.RGB(0x18, 0x20, 0x2A))
	npBorder       = s.LightDark(s.RGB(0xD0, 0xD7, 0xDE), s.RGB(0x30, 0x36, 0x3D))
	npHoverBg      = s.LightDark(s.RGB(0xE5, 0xE8, 0xEC), s.RGB(0x21, 0x26, 0x2D))
	npActiveBg     = s.LightDark(s.RGB(0xED, 0xF2, 0xF8), s.RGB(0x1F, 0x2D, 0x3D))
	npText         = s.LightDark(s.RGB(0x1F, 0x23, 0x28), s.RGB(0xE6, 0xED, 0xF3))
	npTextMuted    = s.LightDark(s.RGB(0x57, 0x60, 0x6A), s.RGB(0x94, 0xA3, 0xB8))
	npLineNum      = s.LightDark(s.RGB(0x6E, 0x77, 0x81), s.RGB(0x6E, 0x76, 0x81))
	npDirtyDot     = s.LightDark(s.RGB(0xCF, 0x22, 0x2E), s.RGB(0xF8, 0x51, 0x49))
	npCleanDot     = s.LightDark(s.RGB(0x3B, 0x5B, 0x8A), s.RGB(0x58, 0xA6, 0xFF))
	npLink         = s.LightDark(s.RGB(0x09, 0x69, 0xDA), s.RGB(0x58, 0xA6, 0xFF))
	npSynTag       = s.LightDark(s.RGB(0x11, 0x63, 0x29), s.RGB(0x7E, 0xE7, 0x87))
	npSynString    = s.LightDark(s.RGB(0x0A, 0x30, 0x69), s.RGB(0xA5, 0xD6, 0xFF))
	npSynNumber    = s.LightDark(s.RGB(0x05, 0x50, 0xAE), s.RGB(0x79, 0xC0, 0xFF))
	npSynConst     = s.LightDark(s.RGB(0x82, 0x50, 0xDF), s.RGB(0xD2, 0xA8, 0xFF))
	npSynComment   = s.LightDark(s.RGB(0x6E, 0x77, 0x81), s.RGB(0x8B, 0x94, 0x9E))
	npFindMatchBg  = s.LightDark(s.RGBA(0xBF, 0x87, 0x00, 0.22), s.RGBA(0xD2, 0x99, 0x22, 0.28))
	npFindActiveBg = s.LightDark(s.RGBA(0xCF, 0x22, 0x2E, 0.26), s.RGBA(0xF8, 0x51, 0x49, 0.34))
	npOverlayMask  = s.LightDark(s.RGBA(15, 23, 42, 0.32), s.RGBA(0, 0, 0, 0.56))
)

func (c *controller) isDarkModeFor(mode notepad.Theme) bool {
	switch notepad.NormalizeTheme(mode) {
	case notepad.ThemeGitHubDark:
		return true
	case notepad.ThemeFollowApp:
		switch mygoui.ThemeMode() {
		case "dark":
			return true
		case "light":
			return false
		default:
			if mygo.App.IsReady() {
				return mygo.Theme.IsDark()
			}
			return false
		}
	default:
		return false
	}
}

func (c *controller) installNotepadTheme() {
	mygoui.ApplyPreset(mygoui.PresetNotepad)

	ctx := ui.Current()
	ui.Watch(func() notepad.Theme {
		return c.themeSig.Get()
	}, func(mode, _ notepad.Theme) {
		dark := c.isDarkModeFor(mode)
		ctx.SetTheme(mygoui.BuildTheme(mygoui.PresetNotepad, dark))
		c.refreshAllEditorStyles(dark)
	})
}

// buildEditorTheme returns a GitHub Primer Light/Dark theme for ui/editor.View
// with underlined TokenLink styling and 4-depth bracket pair colorization.
func buildEditorTheme(dark bool) *editor.Theme {
	uiTheme := mygoui.BuildTheme(mygoui.PresetNotepad, dark)
	th := *editor.DefaultTheme(uiTheme)
	if dark {
		th.Background = s.RGB(0x0D, 0x11, 0x17)
		th.Text = s.RGB(0xE6, 0xED, 0xF3)
		th.LineNumber = s.RGB(0x6E, 0x76, 0x81)
		th.ActiveLineNumber = s.RGB(0xE6, 0xED, 0xF3)
		th.ActiveLine = s.RGBA(0x58, 0xA6, 0xFF, 0.07)
		th.ActiveLineGutter = s.RGBA(0x58, 0xA6, 0xFF, 0.09)
		th.GutterBorder = s.RGB(0x21, 0x26, 0x2D)
		th.Selection = s.RGBA(0x58, 0xA6, 0xFF, 0.28)
		th.InactiveSelection = s.RGBA(0x58, 0xA6, 0xFF, 0.14)
		th.Cursor = s.RGB(0x58, 0xA6, 0xFF)
		th.MatchingBracket = s.RGBA(0x58, 0xA6, 0xFF, 0.45)
		th.Brackets = [4]s.Color{
			s.RGB(0x79, 0xC0, 0xFF),
			s.RGB(0x7E, 0xE7, 0x87),
			s.RGB(0xD2, 0xA8, 0xFF),
			s.RGB(0xFF, 0xA6, 0x57),
		}
		th.Match = s.RGBA(0xD2, 0x99, 0x22, 0.32)
		th.CurrentMatch = s.RGBA(0xF8, 0x51, 0x49, 0.44)
		th.Tokens[editor.TokenKeyword] = editor.TokenStyle{Color: s.RGB(0xFF, 0x7B, 0x72), Bold: true}
		th.Tokens[editor.TokenType] = editor.TokenStyle{Color: s.RGB(0xFF, 0xA6, 0x57)}
		th.Tokens[editor.TokenFunction] = editor.TokenStyle{Color: s.RGB(0xD2, 0xA8, 0xFF)}
		th.Tokens[editor.TokenProperty] = editor.TokenStyle{Color: s.RGB(0x79, 0xC0, 0xFF)}
		th.Tokens[editor.TokenConstant] = editor.TokenStyle{Color: s.RGB(0x79, 0xC0, 0xFF)}
		th.Tokens[editor.TokenNumber] = editor.TokenStyle{Color: s.RGB(0x79, 0xC0, 0xFF)}
		th.Tokens[editor.TokenString] = editor.TokenStyle{Color: s.RGB(0xA5, 0xD6, 0xFF)}
		th.Tokens[editor.TokenEscape] = editor.TokenStyle{Color: s.RGB(0x7E, 0xE7, 0x87)}
		th.Tokens[editor.TokenComment] = editor.TokenStyle{Color: s.RGB(0x8B, 0x94, 0x9E), Italic: true}
		th.Tokens[editor.TokenTag] = editor.TokenStyle{Color: s.RGB(0x7E, 0xE7, 0x87)}
		th.Tokens[editor.TokenAttribute] = editor.TokenStyle{Color: s.RGB(0x79, 0xC0, 0xFF)}
		th.Tokens[editor.TokenLink] = editor.TokenStyle{Color: s.RGB(0x58, 0xA6, 0xFF), Underline: true}
		return &th
	}

	th.Background = s.RGB(0xFF, 0xFF, 0xFF)
	th.Text = s.RGB(0x1F, 0x23, 0x28)
	th.LineNumber = s.RGB(0x6E, 0x77, 0x81)
	th.ActiveLineNumber = s.RGB(0x1F, 0x23, 0x28)
	th.ActiveLine = s.RGBA(0x3B, 0x5B, 0x8A, 0.05)
	th.ActiveLineGutter = s.RGBA(0x3B, 0x5B, 0x8A, 0.07)
	th.GutterBorder = s.RGB(0xE1, 0xE6, 0xEB)
	th.Selection = s.RGBA(0x09, 0x69, 0xDA, 0.20)
	th.InactiveSelection = s.RGBA(0x09, 0x69, 0xDA, 0.10)
	th.Cursor = s.RGB(0x09, 0x69, 0xDA)
	th.MatchingBracket = s.RGBA(0x09, 0x69, 0xDA, 0.38)
	th.Brackets = [4]s.Color{
		s.RGB(0x05, 0x50, 0xAE),
		s.RGB(0x11, 0x63, 0x29),
		s.RGB(0x82, 0x50, 0xDF),
		s.RGB(0x95, 0x38, 0x00),
	}
	th.Match = s.RGBA(0xBF, 0x87, 0x00, 0.26)
	th.CurrentMatch = s.RGBA(0xCF, 0x22, 0x2E, 0.34)
	th.Tokens[editor.TokenKeyword] = editor.TokenStyle{Color: s.RGB(0xCF, 0x22, 0x2E), Bold: true}
	th.Tokens[editor.TokenType] = editor.TokenStyle{Color: s.RGB(0x95, 0x38, 0x00)}
	th.Tokens[editor.TokenFunction] = editor.TokenStyle{Color: s.RGB(0x82, 0x50, 0xDF)}
	th.Tokens[editor.TokenProperty] = editor.TokenStyle{Color: s.RGB(0x05, 0x50, 0xAE)}
	th.Tokens[editor.TokenConstant] = editor.TokenStyle{Color: s.RGB(0x05, 0x50, 0xAE)}
	th.Tokens[editor.TokenNumber] = editor.TokenStyle{Color: s.RGB(0x05, 0x50, 0xAE)}
	th.Tokens[editor.TokenString] = editor.TokenStyle{Color: s.RGB(0x0A, 0x30, 0x69)}
	th.Tokens[editor.TokenEscape] = editor.TokenStyle{Color: s.RGB(0x11, 0x63, 0x29)}
	th.Tokens[editor.TokenComment] = editor.TokenStyle{Color: s.RGB(0x6E, 0x77, 0x81), Italic: true}
	th.Tokens[editor.TokenTag] = editor.TokenStyle{Color: s.RGB(0x11, 0x63, 0x29)}
	th.Tokens[editor.TokenAttribute] = editor.TokenStyle{Color: s.RGB(0x05, 0x50, 0xAE)}
	th.Tokens[editor.TokenLink] = editor.TokenStyle{Color: s.RGB(0x09, 0x69, 0xDA), Underline: true}
	return &th
}

func buildMarkdownTheme(fontSize float32) *markdown.Theme {
	return &markdown.Theme{
		Font:                mygoui.UIFont,
		CodeFont:            mygoui.MonoFont,
		FontSize:            fontSize + 0.5,
		LineHeight:          1.68,
		CodeLineHeight:      1.5,
		Text:                npText,
		Muted:               npTextMuted,
		Link:                npLink,
		LinkUnderline:       true,
		CodeBlockBackground: npToolbarBg,
		CodeBlockBorder:     npBorder,
		TableBorder:         npBorder,
		TableHeader:         npToolbarBg,
		TableFill:           true,
		Checkbox:            npCleanDot,
	}
}

func npDividerH() ui.Element {
	return ui.Box().Style(
		s.Height(1),
		s.AlignSelf(s.Stretch),
		s.Background(npBorder),
		s.NoShrink(true),
	)
}

func npDividerV() ui.Element {
	return ui.Box().Style(
		s.Width(1),
		s.Height(16),
		s.Background(npBorder),
		s.NoShrink(true),
	)
}

func npDividerVFull() ui.Element {
	return ui.Box().Style(
		s.Width(1),
		s.AlignSelf(s.Stretch),
		s.Background(npBorder),
		s.NoShrink(true),
	)
}

func npToolBtn(icon *ui.SVG, label string, active bool, onClick func()) ui.Element {
	fg := npTextMuted
	bg := s.Transparent
	weight := s.Medium
	if active {
		fg = npCleanDot
		bg = npActiveBg
		weight = s.Semibold
	}
	btn := ui.ButtonBase().Style(
		s.Height(26),
		s.Padding(0, 8),
		s.Gap(5),
		s.Radius(5),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Background(bg),
		s.TextColor(fg),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(npHoverBg), s.TextColor(npText)),
		s.Pressed(s.Background(npActiveBg)),
	)
	if label != "" {
		btn.Label(label)
	}
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(14), s.Height(14), s.NoShrink(true))
		}
		if label != "" {
			ui.Text(label).Style(s.FontSize(12), s.FontWeight(weight), s.NoWrap(true))
		}
	})
	return btn
}

func npToolBtnDynamic(icon *ui.SVG, label string, active func() bool, onClick func()) ui.Element {
	btn := ui.ButtonBase().Style(
		s.Height(26),
		s.Padding(0, 8),
		s.Gap(5),
		s.Radius(5),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Dynamic(func() s.Attr {
			if active != nil && active() {
				return s.Of(s.Background(npActiveBg), s.TextColor(npCleanDot))
			}
			return s.Of(
				s.Background(s.Transparent),
				s.TextColor(npTextMuted),
				s.Hover(s.Background(npHoverBg), s.TextColor(npText)),
			)
		}),
	)
	if label != "" {
		btn.Label(label)
	}
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(14), s.Height(14), s.NoShrink(true))
		}
		if label != "" {
			ui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.NoWrap(true))
		}
	})
	return btn
}

func npStatusPill[V ui.StringValue](label V, onClick func()) ui.Element {
	btn := ui.ButtonBase().Style(
		s.Padding(2, 6),
		s.Radius(4),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Background(s.Transparent),
		s.TextColor(npTextMuted),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(npHoverBg), s.TextColor(npText)),
	)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.NoWrap(true))
	})
	return btn
}
