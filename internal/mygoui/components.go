package mygoui

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/syntax"
)

type ButtonVariant uint8

const (
	BtnDefault ButtonVariant = iota
	BtnPrimary
	BtnFilled
	BtnText
	BtnDanger
)

type ControlSize uint8

const (
	SizeMiddle ControlSize = iota
	SizeSmall
	SizeLarge
)

type ButtonProps struct {
	Variant  ButtonVariant
	Size     ControlSize
	Icon     *ui.SVG
	Disabled bool
	OnClick  func()
}

// Button renders a theme-aware retained mygo 1.0 button with declarative hover/press states.
func Button(label string, props ButtonProps) ui.Element {
	padY, padX, fontSize, iconSize := float32(6), float32(12), float32(13), float32(14)
	switch props.Size {
	case SizeSmall:
		padY, padX, fontSize, iconSize = 4, 9, 12, 13
	case SizeLarge:
		padY, padX, fontSize, iconSize = 8, 16, 14, 15
	}

	var baseStyle s.Attr
	switch props.Variant {
	case BtnPrimary:
		baseStyle = s.Of(
			s.Background(s.Palette.Accent),
			s.TextColor(s.Palette.AccentText),
			s.Hover(s.Background(s.Palette.AccentHover)),
			s.Pressed(s.Background(s.Palette.AccentPressed)),
		)
	case BtnDanger:
		baseStyle = s.Of(
			s.Background(s.Palette.Danger),
			s.TextColor(s.RGB(255, 255, 255)),
			s.Hover(s.Opacity(0.9)),
			s.Pressed(s.Opacity(0.8)),
		)
	case BtnFilled:
		baseStyle = s.Of(
			s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.05), s.RGBA(255, 255, 255, 0.08))),
			s.TextColor(s.Palette.Text),
			s.Hover(s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.09), s.RGBA(255, 255, 255, 0.13)))),
			s.Pressed(s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.13), s.RGBA(255, 255, 255, 0.18)))),
		)
	case BtnText:
		baseStyle = s.Of(
			s.Background(s.Transparent),
			s.TextColor(s.Palette.TextMuted),
			s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
			s.Pressed(s.Background(s.Palette.SurfacePressed)),
		)
	default:
		baseStyle = s.Of(
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
			s.TextColor(s.Palette.Text),
			s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.Accent)),
			s.Pressed(s.Background(s.Palette.SurfacePressed)),
		)
	}

	btn := ui.ButtonBase().
		Disabled(props.Disabled).
		Style(
			s.Padding(padY, padX),
			s.Gap(6),
			s.Radius(6),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.FontSize(fontSize),
			s.FontWeight(s.Medium),
			s.NoShrink(true),
			s.Cursor(s.CursorPointer),
			baseStyle,
		)
	if props.OnClick != nil {
		btn.OnClick(props.OnClick)
	}
	btn.Children(func() {
		if props.Icon != nil {
			ui.Icon(props.Icon).Style(s.Width(iconSize), s.Height(iconSize), s.NoShrink(true))
		}
		if label != "" {
			ui.Text(label).Style(s.NoWrap(true))
		}
	})
	return btn
}

type ActionIconProps struct {
	Size    ControlSize
	Title   string
	Danger  bool
	OnClick func()
}

// ActionIcon renders a compact square icon button with tooltip and hover highlight.
func ActionIcon(svg *ui.SVG, props ActionIconProps) ui.Element {
	boxSize, iconSize := float32(28), float32(15)
	switch props.Size {
	case SizeSmall:
		boxSize, iconSize = 24, 13
	case SizeLarge:
		boxSize, iconSize = 34, 17
	}
	fg := s.Palette.TextMuted
	hoverFg := s.Palette.Text
	if props.Danger {
		hoverFg = s.Palette.Danger
	}
	btn := ui.ButtonBase().Style(
		s.Width(boxSize),
		s.Height(boxSize),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Background(s.Transparent),
		s.TextColor(fg),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(hoverFg)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
	if props.Title != "" {
		btn.Label(props.Title).Tooltip(props.Title)
	}
	if props.OnClick != nil {
		btn.OnClick(props.OnClick)
	}
	btn.Children(func() {
		if svg != nil {
			ui.Icon(svg).Style(s.Width(iconSize), s.Height(iconSize))
		}
	})
	return btn
}

type TagColor uint8

const (
	TagDefault TagColor = iota
	TagPrimary
	TagSuccess
	TagWarning
	TagError
	TagInfo
	TagPurple
	TagCyan
	TagOrange
	TagBlue
)

// Tag renders a compact semantic pill badge that automatically adapts to light/dark themes.
func Tag(label string, color TagColor, icon ...*ui.SVG) ui.Element {
	var bg, bdr, fg s.Color
	switch color {
	case TagPrimary, TagInfo:
		bg = s.Palette.Accent.Alpha(0.12)
		bdr = s.Palette.Accent.Alpha(0.32)
		fg = s.Palette.Accent
	case TagSuccess:
		bg = s.LightDark(s.RGB(0xEC, 0xFD, 0xF5), s.RGB(0x0F, 0x29, 0x20))
		bdr = s.LightDark(s.RGB(0xA7, 0xF3, 0xD0), s.RGB(0x16, 0x65, 0x34))
		fg = s.Palette.Success
	case TagWarning:
		bg = s.LightDark(s.RGB(0xFF, 0xFB, 0xEB), s.RGB(0x2D, 0x23, 0x0E))
		bdr = s.LightDark(s.RGB(0xFD, 0xE6, 0x8A), s.RGB(0x85, 0x4D, 0x0E))
		fg = s.Palette.Warning
	case TagError:
		bg = s.LightDark(s.RGB(0xFE, 0xF2, 0xF2), s.RGB(0x2E, 0x16, 0x16))
		bdr = s.LightDark(s.RGB(0xFE, 0xCA, 0xCA), s.RGB(0x99, 0x1B, 0x1B))
		fg = s.Palette.Danger
	case TagPurple:
		fg = s.LightDark(s.RGB(0x7C, 0x3A, 0xED), s.RGB(0xC0, 0x84, 0xFC))
		bg = s.LightDark(s.RGBA(0x7C, 0x3A, 0xED, 0.10), s.RGBA(0xC0, 0x84, 0xFC, 0.14))
		bdr = s.LightDark(s.RGBA(0x7C, 0x3A, 0xED, 0.28), s.RGBA(0xC0, 0x84, 0xFC, 0.34))
	case TagCyan:
		fg = s.LightDark(s.RGB(0x08, 0x91, 0xB2), s.RGB(0x22, 0xD3, 0xEE))
		bg = s.LightDark(s.RGBA(0x08, 0x91, 0xB2, 0.10), s.RGBA(0x22, 0xD3, 0xEE, 0.14))
		bdr = s.LightDark(s.RGBA(0x08, 0x91, 0xB2, 0.28), s.RGBA(0x22, 0xD3, 0xEE, 0.34))
	case TagOrange:
		fg = s.LightDark(s.RGB(0xD9, 0x77, 0x06), s.RGB(0xFB, 0x92, 0x3C))
		bg = s.LightDark(s.RGBA(0xD9, 0x77, 0x06, 0.10), s.RGBA(0xFB, 0x92, 0x3C, 0.14))
		bdr = s.LightDark(s.RGBA(0xD9, 0x77, 0x06, 0.28), s.RGBA(0xFB, 0x92, 0x3C, 0.34))
	case TagBlue:
		fg = s.LightDark(s.RGB(0x16, 0x77, 0xFF), s.RGB(0x60, 0xA5, 0xFA))
		bg = s.LightDark(s.RGBA(0x16, 0x77, 0xFF, 0.10), s.RGBA(0x60, 0xA5, 0xFA, 0.14))
		bdr = s.LightDark(s.RGBA(0x16, 0x77, 0xFF, 0.28), s.RGBA(0x60, 0xA5, 0xFA, 0.34))
	default:
		bg = s.LightDark(s.RGBA(0, 0, 0, 0.04), s.RGBA(255, 255, 255, 0.07))
		bdr = s.Palette.Border
		fg = s.Palette.TextMuted
	}
	return ui.Row().Style(
		s.Padding(2, 7),
		s.Gap(4),
		s.Radius(5),
		s.Background(bg),
		s.BorderWidth(1),
		s.BorderColor(bdr),
		s.Align(s.Center),
		s.NoShrink(true),
	).Children(func() {
		if len(icon) > 0 && icon[0] != nil {
			ui.Icon(icon[0]).Style(s.Width(11), s.Height(11), s.TextColor(fg), s.NoShrink(true))
		}
		ui.Text(SingleLineText(label)).Style(
			s.FontSize(11),
			s.FontWeight(s.Medium),
			s.TextColor(fg),
			s.NoWrap(true),
		)
	})
}

type AlertKind uint8

const (
	AlertInfo AlertKind = iota
	AlertSuccess
	AlertWarning
	AlertError
)

// Alert renders a soft contextual callout box that adapts to light/dark themes.
func Alert(kind AlertKind, title, description string) ui.Element {
	var bg, bdr, fg s.Color
	switch kind {
	case AlertSuccess:
		bg = s.LightDark(s.RGB(0xEC, 0xFD, 0xF5), s.RGB(0x0F, 0x29, 0x20))
		bdr = s.LightDark(s.RGB(0xA7, 0xF3, 0xD0), s.RGB(0x16, 0x65, 0x34))
		fg = s.Palette.Success
	case AlertWarning:
		bg = s.LightDark(s.RGB(0xFF, 0xFB, 0xEB), s.RGB(0x2D, 0x23, 0x0E))
		bdr = s.LightDark(s.RGB(0xFD, 0xE6, 0x8A), s.RGB(0x85, 0x4D, 0x0E))
		fg = s.Palette.Warning
	case AlertError:
		bg = s.LightDark(s.RGB(0xFE, 0xF2, 0xF2), s.RGB(0x2E, 0x16, 0x16))
		bdr = s.LightDark(s.RGB(0xFE, 0xCA, 0xCA), s.RGB(0x99, 0x1B, 0x1B))
		fg = s.Palette.Danger
	default:
		bg = s.Palette.Accent.Alpha(0.10)
		bdr = s.Palette.Accent.Alpha(0.30)
		fg = s.Palette.Accent
	}
	return ui.Column().Style(
		s.Padding(10, 12),
		s.Gap(4),
		s.Radius(8),
		s.Background(bg),
		s.BorderWidth(1),
		s.BorderColor(bdr),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
	).Children(func() {
		if title != "" {
			ui.Text(title).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(fg))
		}
		if description != "" {
			ui.Text(description).Style(s.FontSize(12), s.TextColor(s.Palette.Text))
		}
	})
}

// EmptyState renders a centered empty-view placeholder with icon, title, subtitle, and optional CTA.
func EmptyState(icon *ui.SVG, title, description string, action func()) ui.Element {
	return ui.Column().Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.Padding(24),
		s.Gap(8),
		s.Align(s.Center),
		s.Justify(s.Center),
	).Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(32), s.Height(32), s.TextColor(s.Palette.TextMuted), s.Opacity(0.6))
		}
		if title != "" {
			ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
		}
		if description != "" {
			ui.Text(description).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		}
		if action != nil {
			ui.Box().Style(s.Padding(6, 0, 0, 0)).Children(action)
		}
	})
}

// SyntaxSpans tokenizes code using mygo 1.0's built-in ui/syntax package.
func SyntaxSpans(tk *ThemeTokens, langName, src string) []ui.Span {
	if src == "" {
		return nil
	}
	if tk == nil {
		tk = PresetTokens(PresetDefault, false)
	}
	lang := syntax.LanguageNamed(strings.ToLower(strings.TrimSpace(langName)))
	if lang == nil {
		lang = syntax.LanguageFor(langName)
	}
	if lang == nil || lang.Tokenizer == nil {
		return []ui.Span{{Text: src, Style: s.TextColor(tk.Text)}}
	}
	lines := strings.Split(src, "\n")
	spans := make([]ui.Span, 0, len(lines)*4)
	var state uint64
	var toks []syntax.Token
	for li, line := range lines {
		toks, state = lang.Tokenizer.Tokenize(line, state, toks[:0])
		pos := 0
		for _, tok := range toks {
			if tok.End > len(line) {
				tok.End = len(line)
			}
			if tok.End <= pos {
				continue
			}
			spans = append(spans, ui.Span{
				Text:  line[pos:tok.End],
				Style: syntaxTokenStyle(tk, tok.Kind),
			})
			pos = tok.End
		}
		if pos < len(line) {
			spans = append(spans, ui.Span{Text: line[pos:], Style: s.TextColor(tk.Text)})
		}
		if li < len(lines)-1 {
			spans = append(spans, ui.Span{Text: "\n", Style: s.TextColor(tk.Text)})
		}
	}
	return spans
}

func syntaxTokenStyle(tk *ThemeTokens, kind syntax.TokenKind) s.Attr {
	switch kind {
	case syntax.TokenKeyword, syntax.TokenMeta:
		return s.Of(s.TextColor(tk.Purple), s.FontWeight(s.Medium))
	case syntax.TokenType, syntax.TokenTag:
		return s.TextColor(tk.Geekblue)
	case syntax.TokenFunction:
		return s.TextColor(tk.Blue)
	case syntax.TokenProperty, syntax.TokenAttribute:
		return s.TextColor(tk.Cyan)
	case syntax.TokenString, syntax.TokenEscape, syntax.TokenInserted:
		return s.TextColor(tk.Success)
	case syntax.TokenNumber, syntax.TokenConstant:
		return s.TextColor(tk.Orange)
	case syntax.TokenComment:
		return s.Of(s.TextColor(tk.TextTertiary), s.Italic(true))
	case syntax.TokenDeleted, syntax.TokenInvalid:
		return s.TextColor(tk.Error)
	case syntax.TokenPunctuation, syntax.TokenOperator:
		return s.TextColor(tk.TextSecondary)
	default:
		return s.TextColor(tk.Text)
	}
}

// CodeBlock renders a syntax-highlighted read-only monospace code box using ui/syntax.
func CodeBlock(langName string, src func() string, fontSize float32) ui.Element {
	if fontSize <= 0 {
		fontSize = 12
	}
	c := ui.Current()
	spans := ui.NewMemoFunc(func() []ui.Span {
		tk := TokensFrom(c.Theme())
		return SyntaxSpans(tk, langName, src())
	}, nil)
	return ui.Column().Style(
		s.Padding(10, 12),
		s.Radius(6),
		s.Background(s.Palette.Background),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
	).Children(func() {
		ui.Spans(spans).Style(
			s.Font(MonoFont),
			s.FontSize(fontSize),
			s.LineHeight(1.55),
			s.AlignSelf(s.Stretch),
		)
	})
}
