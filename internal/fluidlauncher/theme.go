package fluidlauncher

import (
	"image/color"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

var (
	colorShellBg       = fluidui.RGB(0xF8FAFC)
	colorSurfaceBg     = fluidui.RGB(0xFFFFFF)
	colorBorder        = fluidui.RGB(0xE2E8F0)
	colorBorderStrong  = fluidui.RGB(0xCBD5E1)
	colorForeground    = fluidui.RGB(0x0F172A)
	colorMutedText     = fluidui.RGB(0x64748B)
	colorSubtleSurface = fluidui.RGB(0xF1F5F9)
	colorPrimary       = fluidui.RGB(0x2563EB)
	colorPrimarySoft   = fluidui.RGB(0xEFF6FF)
	colorWarning       = fluidui.RGB(0xB45309)
	colorDanger        = fluidui.RGB(0xDC2626)
	colorInfo          = fluidui.RGB(0x0284C7)
)

func fancunLightTheme() fluidui.Theme {
	theme := fluidui.NeutralLight()
	theme.Background = color.NRGBA{R: 0, G: 0, B: 0, A: 0}
	theme.Foreground = colorForeground
	theme.Card = colorSurfaceBg
	theme.CardForeground = colorForeground
	theme.Popover = colorSurfaceBg
	theme.PopoverForeground = colorForeground
	theme.Primary = colorPrimary
	theme.PrimaryForeground = fluidui.RGB(0xFFFFFF)
	theme.Secondary = colorSubtleSurface
	theme.SecondaryForeground = fluidui.RGB(0x1E293B)
	theme.Muted = colorSubtleSurface
	theme.MutedForeground = colorMutedText
	theme.Accent = colorPrimarySoft
	theme.AccentForeground = fluidui.RGB(0x1D4ED8)
	theme.Destructive = colorDanger
	theme.DestructiveForeground = fluidui.RGB(0xFFFFFF)
	theme.Border = colorBorder
	theme.Input = colorBorderStrong
	theme.Ring = fluidui.RGB(0x3B82F6)
	theme.Sidebar = colorShellBg
	theme.SidebarForeground = colorForeground
	theme.SidebarPrimary = colorPrimary
	theme.SidebarPrimaryForeground = fluidui.RGB(0xFFFFFF)
	theme.SidebarAccent = colorPrimarySoft
	theme.SidebarAccentForeground = fluidui.RGB(0x1D4ED8)
	theme.SidebarBorder = colorBorder
	theme.SidebarRing = fluidui.RGB(0x3B82F6)
	theme.Radius = 10
	theme.Dark = false
	return theme
}
