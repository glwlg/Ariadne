package fluiduiapp

import (
	"image/color"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

var (
	ColorShellBg      = fluidui.RGB(0xF8FAFC)
	ColorSurfaceBg    = fluidui.RGB(0xFFFFFF)
	ColorSubtleBg     = fluidui.RGB(0xF1F5F9)
	ColorBorder       = fluidui.RGB(0xE2E8F0)
	ColorBorderStrong = fluidui.RGB(0xCBD5E1)
	ColorForeground   = fluidui.RGB(0x0F172A)
	ColorMuted        = fluidui.RGB(0x64748B)
	ColorPrimary      = fluidui.RGB(0x2563EB)
	ColorPrimarySoft  = fluidui.RGB(0xEFF6FF)
	ColorPrimaryInk   = fluidui.RGB(0x1D4ED8)
	ColorWarning      = fluidui.RGB(0xB45309)
	ColorWarningSoft  = fluidui.RGB(0xFEF3C7)
	ColorDanger       = fluidui.RGB(0xDC2626)
	ColorDangerSoft   = fluidui.RGB(0xFEE2E2)
	ColorInfo         = fluidui.RGB(0x0284C7)
	ColorInfoSoft     = fluidui.RGB(0xE0F2FE)
	ColorDarkSurface  = fluidui.RGB(0x0F172A)
	ColorDarkMuted    = fluidui.RGB(0x1E293B)
)

// LightTheme returns Fancun's standard calm light workbench theme (Cloud Blue accent, opaque background).
func LightTheme() fluidui.Theme {
	theme := fluidui.NeutralLight()
	theme.Background = ColorShellBg
	theme.Foreground = ColorForeground
	theme.Card = ColorSurfaceBg
	theme.CardForeground = ColorForeground
	theme.Popover = ColorSurfaceBg
	theme.PopoverForeground = ColorForeground
	theme.Primary = ColorPrimary
	theme.PrimaryForeground = fluidui.RGB(0xFFFFFF)
	theme.Secondary = ColorSubtleBg
	theme.SecondaryForeground = fluidui.RGB(0x1E293B)
	theme.Muted = ColorSubtleBg
	theme.MutedForeground = ColorMuted
	theme.Accent = ColorPrimarySoft
	theme.AccentForeground = ColorPrimaryInk
	theme.Destructive = ColorDanger
	theme.DestructiveForeground = fluidui.RGB(0xFFFFFF)
	theme.Border = ColorBorder
	theme.Input = ColorBorderStrong
	theme.Ring = fluidui.RGB(0x3B82F6)
	theme.Sidebar = ColorShellBg
	theme.SidebarForeground = ColorForeground
	theme.SidebarPrimary = ColorPrimary
	theme.SidebarPrimaryForeground = fluidui.RGB(0xFFFFFF)
	theme.SidebarAccent = ColorPrimarySoft
	theme.SidebarAccentForeground = ColorPrimaryInk
	theme.SidebarBorder = ColorBorder
	theme.SidebarRing = fluidui.RGB(0x3B82F6)
	theme.Radius = 8
	theme.Dark = false
	return theme
}

// TransparentTheme returns Fancun's light theme with a fully transparent page background
// for frameless floating windows (launcher, pinned image, network mini).
func TransparentTheme() fluidui.Theme {
	theme := LightTheme()
	theme.Background = color.NRGBA{R: 0, G: 0, B: 0, A: 0}
	return theme
}
