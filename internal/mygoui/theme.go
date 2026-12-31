package mygoui

import (
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

const (
	// UIFont prioritizes Noto Sans SC (modern Source Han Sans with true Regular/Medium/Bold
	// weights and unified Latin+CJK baseline) before Windows/system sans-serif fallbacks.
	UIFont = "Noto Sans SC, Microsoft YaHei UI, Segoe UI Variable Text, Segoe UI"

	// MonoFont pairs modern crisp monospace faces with Noto Sans SC for razor-sharp
	// Chinese comments/labels inside code editors, JSON viewers, and status bars.
	MonoFont = "JetBrainsMono NF, Cascadia Mono, Consolas, Noto Sans SC, Microsoft YaHei UI, monospace"
)

// ThemePreset selects a module-specific signature color palette while preserving
// unified typography, crisp borders, and balanced contrast across Fancun.
type ThemePreset int

const (
	PresetDefault ThemePreset = iota
	PresetWorkDocs
	PresetNotepad
	PresetAPITesting
	PresetDiskRadar
	PresetWorkflow
	PresetClipboard
	PresetSlate
)

type presetSpec struct {
	// Light surface layers (neutral/warm — never blue-washed)
	bgLayout             ui.Color
	bgContainerSecondary ui.Color
	border               ui.Color
	borderSecondary      ui.Color
	fill                 ui.Color
	fillSecondary        ui.Color
	fillTertiary         ui.Color
	fillQuaternary       ui.Color
	inkPrimary           ui.Color
	inkSecondary         ui.Color
	inkTertiary          ui.Color

	// Light primary accent
	primary            ui.Color
	primaryHover       ui.Color
	primaryActive      ui.Color
	primaryBg          ui.Color
	primaryBgHover     ui.Color
	primaryBorder      ui.Color
	primaryBorderHover ui.Color
	primaryText        ui.Color
	selectionAlpha     ui.Color
	focusAlpha         ui.Color

	// Dark primary accent
	darkPrimary      ui.Color
	darkPrimaryHover ui.Color
	darkPrimaryBg    ui.Color
	darkSelection    ui.Color
}

var presetSpecs = map[ThemePreset]presetSpec{
	// Default / Settings / Launcher: Warm neutral alabaster + Refined Iris Slate
	PresetDefault: {
		bgLayout:             ui.RGB(0xF3, 0xF3, 0xF1),
		bgContainerSecondary: ui.RGB(0xF9, 0xF9, 0xF8),
		border:               ui.RGB(0xD4, 0xD4, 0xD0),
		borderSecondary:      ui.RGB(0xE4, 0xE4, 0xE0),
		fill:                 ui.RGB(0xE5, 0xE5, 0xE1),
		fillSecondary:        ui.RGB(0xEC, 0xEC, 0xE8),
		fillTertiary:         ui.RGB(0xF3, 0xF3, 0xF0),
		fillQuaternary:       ui.RGB(0xF9, 0xF9, 0xF7),
		inkPrimary:           ui.RGB(0x1C, 0x19, 0x17),
		inkSecondary:         ui.RGB(0x44, 0x40, 0x3C),
		inkTertiary:          ui.RGB(0x6B, 0x66, 0x61),
		primary:              ui.RGB(0x52, 0x4B, 0x9E), // #524B9E refined iris indigo
		primaryHover:         ui.RGB(0x43, 0x3C, 0x8A),
		primaryActive:        ui.RGB(0x37, 0x30, 0x76),
		primaryBg:            ui.RGB(0xF3, 0xF2, 0xFC),
		primaryBgHover:       ui.RGB(0xE7, 0xE5, 0xF8),
		primaryBorder:        ui.RGB(0xC8, 0xC3, 0xEE),
		primaryBorderHover:   ui.RGB(0xA5, 0x9E, 0xE0),
		primaryText:          ui.RGB(0x43, 0x3C, 0x8A),
		selectionAlpha:       ui.RGBA(0x52, 0x4B, 0x9E, 0.20),
		focusAlpha:           ui.RGBA(0x52, 0x4B, 0x9E, 0.65),
		darkPrimary:          ui.RGB(0x81, 0x8C, 0xF8),
		darkPrimaryHover:     ui.RGB(0xA5, 0xB4, 0xFC),
		darkPrimaryBg:        ui.RGB(0x23, 0x20, 0x42),
		darkSelection:        ui.RGBA(0x81, 0x8C, 0xF8, 0.28),
	},

	// Work Docs: Warm Linen Stone + Burnished Amber-Gold (echoing graphite folder + gold shield logo)
	PresetWorkDocs: {
		bgLayout:             ui.RGB(0xEF, 0xEC, 0xE6),
		bgContainerSecondary: ui.RGB(0xF6, 0xF4, 0xEF),
		border:               ui.RGB(0xCE, 0xC7, 0xB9),
		borderSecondary:      ui.RGB(0xE2, 0xDD, 0xD3),
		fill:                 ui.RGB(0xE6, 0xE1, 0xD7),
		fillSecondary:        ui.RGB(0xED, 0xE9, 0xE0),
		fillTertiary:         ui.RGB(0xF3, 0xF0, 0xE9),
		fillQuaternary:       ui.RGB(0xFA, 0xF8, 0xF4),
		inkPrimary:           ui.RGB(0x1C, 0x19, 0x17),
		inkSecondary:         ui.RGB(0x44, 0x40, 0x3C),
		inkTertiary:          ui.RGB(0x70, 0x6A, 0x63),
		primary:              ui.RGB(0xB4, 0x69, 0x1E), // #B4691E burnished amber-bronze
		primaryHover:         ui.RGB(0x9A, 0x55, 0x16),
		primaryActive:        ui.RGB(0x81, 0x46, 0x12),
		primaryBg:            ui.RGB(0xFD, 0xF6, 0xEA),
		primaryBgHover:       ui.RGB(0xFA, 0xEC, 0xD3),
		primaryBorder:        ui.RGB(0xE6, 0xC6, 0x94),
		primaryBorderHover:   ui.RGB(0xD4, 0xA6, 0x63),
		primaryText:          ui.RGB(0x92, 0x4E, 0x13),
		selectionAlpha:       ui.RGBA(0xB4, 0x69, 0x1E, 0.20),
		focusAlpha:           ui.RGBA(0xB4, 0x69, 0x1E, 0.65),
		darkPrimary:          ui.RGB(0xE0, 0x9B, 0x4A),
		darkPrimaryHover:     ui.RGB(0xEC, 0xB3, 0x6D),
		darkPrimaryBg:        ui.RGB(0x36, 0x26, 0x16),
		darkSelection:        ui.RGBA(0xE0, 0x9B, 0x4A, 0.28),
	},

	// Notepad: Authentic GitHub Primer Neutral + Literary Fountain Ink
	PresetNotepad: {
		bgLayout:             ui.RGB(0xF0, 0xF2, 0xF5),
		bgContainerSecondary: ui.RGB(0xF9, 0xFA, 0xFB),
		border:               ui.RGB(0xD0, 0xD7, 0xDE),
		borderSecondary:      ui.RGB(0xE1, 0xE6, 0xEB),
		fill:                 ui.RGB(0xE5, 0xE8, 0xEC),
		fillSecondary:        ui.RGB(0xEC, 0xEF, 0xF3),
		fillTertiary:         ui.RGB(0xF3, 0xF5, 0xF8),
		fillQuaternary:       ui.RGB(0xF8, 0xF9, 0xFB),
		inkPrimary:           ui.RGB(0x1F, 0x23, 0x28),
		inkSecondary:         ui.RGB(0x4B, 0x55, 0x63),
		inkTertiary:          ui.RGB(0x65, 0x6D, 0x76),
		primary:              ui.RGB(0x3B, 0x5B, 0x8A), // #3B5B8A calm fountain-pen steel ink
		primaryHover:         ui.RGB(0x2F, 0x4B, 0x74),
		primaryActive:        ui.RGB(0x25, 0x3D, 0x61),
		primaryBg:            ui.RGB(0xEE, 0xF2, 0xF7),
		primaryBgHover:       ui.RGB(0xE1, 0xE9, 0xF3),
		primaryBorder:        ui.RGB(0xBD, 0xCC, 0xDF),
		primaryBorderHover:   ui.RGB(0x98, 0xB0, 0xCE),
		primaryText:          ui.RGB(0x2F, 0x4B, 0x74),
		selectionAlpha:       ui.RGBA(0x3B, 0x5B, 0x8A, 0.20),
		focusAlpha:           ui.RGBA(0x3B, 0x5B, 0x8A, 0.65),
		darkPrimary:          ui.RGB(0x79, 0xA8, 0xDC),
		darkPrimaryHover:     ui.RGB(0x9B, 0xBF, 0xE8),
		darkPrimaryBg:        ui.RGB(0x1B, 0x27, 0x38),
		darkSelection:        ui.RGBA(0x79, 0xA8, 0xDC, 0.28),
	},

	// API Testing: Crisp Neutral Mist + Deep Ocean Teal (echoing teal-gold lightning logo)
	PresetAPITesting: {
		bgLayout:             ui.RGB(0xF2, 0xF4, 0xF5),
		bgContainerSecondary: ui.RGB(0xF8, 0xF9, 0xFA),
		border:               ui.RGB(0xD2, 0xD8, 0xDC),
		borderSecondary:      ui.RGB(0xE3, 0xE7, 0xEA),
		fill:                 ui.RGB(0xE4, 0xE9, 0xEB),
		fillSecondary:        ui.RGB(0xEB, 0xEF, 0xF1),
		fillTertiary:         ui.RGB(0xF2, 0xF5, 0xF6),
		fillQuaternary:       ui.RGB(0xF8, 0xFA, 0xFA),
		inkPrimary:           ui.RGB(0x18, 0x22, 0x26),
		inkSecondary:         ui.RGB(0x41, 0x50, 0x56),
		inkTertiary:          ui.RGB(0x64, 0x74, 0x7A),
		primary:              ui.RGB(0x0F, 0x76, 0x6E), // #0F766E deep ocean teal
		primaryHover:         ui.RGB(0x11, 0x5E, 0x59),
		primaryActive:        ui.RGB(0x13, 0x4E, 0x4A),
		primaryBg:            ui.RGB(0xEF, 0xFA, 0xF8),
		primaryBgHover:       ui.RGB(0xDC, 0xF4, 0xF0),
		primaryBorder:        ui.RGB(0x99, 0xDF, 0xD5),
		primaryBorderHover:   ui.RGB(0x5E, 0xC8, 0xBB),
		primaryText:          ui.RGB(0x11, 0x5E, 0x59),
		selectionAlpha:       ui.RGBA(0x0F, 0x76, 0x6E, 0.20),
		focusAlpha:           ui.RGBA(0x0F, 0x76, 0x6E, 0.65),
		darkPrimary:          ui.RGB(0x2D, 0xD4, 0xBF),
		darkPrimaryHover:     ui.RGB(0x5E, 0xEA, 0xD4),
		darkPrimaryBg:        ui.RGB(0x12, 0x2E, 0x2C),
		darkSelection:        ui.RGBA(0x2D, 0xD4, 0xBF, 0.28),
	},

	// Disk Radar: Warm Sand + Burnt Terracotta Coral (echoing coral-amber radar logo)
	PresetDiskRadar: {
		bgLayout:             ui.RGB(0xF5, 0xF3, 0xEF),
		bgContainerSecondary: ui.RGB(0xFA, 0xF8, 0xF5),
		border:               ui.RGB(0xD8, 0xD2, 0xC9),
		borderSecondary:      ui.RGB(0xE8, 0xE3, 0xDC),
		fill:                 ui.RGB(0xEA, 0xE5, 0xDE),
		fillSecondary:        ui.RGB(0xF0, 0xEC, 0xE6),
		fillTertiary:         ui.RGB(0xF5, 0xF2, 0xEE),
		fillQuaternary:       ui.RGB(0xFA, 0xF8, 0xF6),
		inkPrimary:           ui.RGB(0x1C, 0x19, 0x17),
		inkSecondary:         ui.RGB(0x47, 0x42, 0x3D),
		inkTertiary:          ui.RGB(0x70, 0x69, 0x62),
		primary:              ui.RGB(0xC8, 0x55, 0x2E), // #C8552E burnt terracotta coral
		primaryHover:         ui.RGB(0xAE, 0x45, 0x22),
		primaryActive:        ui.RGB(0x93, 0x39, 0x1B),
		primaryBg:            ui.RGB(0xFD, 0xF2, 0xEE),
		primaryBgHover:       ui.RGB(0xFA, 0xE3, 0xDA),
		primaryBorder:        ui.RGB(0xF0, 0xC2, 0xB0),
		primaryBorderHover:   ui.RGB(0xE3, 0x9C, 0x82),
		primaryText:          ui.RGB(0xAE, 0x45, 0x22),
		selectionAlpha:       ui.RGBA(0xC8, 0x55, 0x2E, 0.20),
		focusAlpha:           ui.RGBA(0xC8, 0x55, 0x2E, 0.65),
		darkPrimary:          ui.RGB(0xEA, 0x7A, 0x54),
		darkPrimaryHover:     ui.RGB(0xF3, 0x97, 0x78),
		darkPrimaryBg:        ui.RGB(0x38, 0x1F, 0x16),
		darkSelection:        ui.RGBA(0xEA, 0x7A, 0x54, 0.28),
	},

	// Workflow: Soft Lavender Mist + Deep Plum Violet
	PresetWorkflow: {
		bgLayout:             ui.RGB(0xF4, 0xF3, 0xF7),
		bgContainerSecondary: ui.RGB(0xFA, 0xF9, 0xFC),
		border:               ui.RGB(0xD6, 0xD2, 0xDF),
		borderSecondary:      ui.RGB(0xE6, 0xE3, 0xEE),
		fill:                 ui.RGB(0xE8, 0xE5, 0xF0),
		fillSecondary:        ui.RGB(0xEF, 0xED, 0xF5),
		fillTertiary:         ui.RGB(0xF4, 0xF2, 0xF8),
		fillQuaternary:       ui.RGB(0xF9, 0xF8, 0xFC),
		inkPrimary:           ui.RGB(0x1E, 0x1B, 0x26),
		inkSecondary:         ui.RGB(0x47, 0x42, 0x56),
		inkTertiary:          ui.RGB(0x6D, 0x67, 0x7D),
		primary:              ui.RGB(0x6D, 0x28, 0xD9), // #6D28D9 royal plum violet
		primaryHover:         ui.RGB(0x5B, 0x21, 0xB6),
		primaryActive:        ui.RGB(0x4C, 0x1D, 0x95),
		primaryBg:            ui.RGB(0xF5, 0xF0, 0xFF),
		primaryBgHover:       ui.RGB(0xEB, 0xE1, 0xFE),
		primaryBorder:        ui.RGB(0xD2, 0xBC, 0xFA),
		primaryBorderHover:   ui.RGB(0xB4, 0x93, 0xF6),
		primaryText:          ui.RGB(0x5B, 0x21, 0xB6),
		selectionAlpha:       ui.RGBA(0x6D, 0x28, 0xD9, 0.20),
		focusAlpha:           ui.RGBA(0x6D, 0x28, 0xD9, 0.65),
		darkPrimary:          ui.RGB(0xA7, 0x8B, 0xFA),
		darkPrimaryHover:     ui.RGB(0xC4, 0xB5, 0xFD),
		darkPrimaryBg:        ui.RGB(0x28, 0x1C, 0x42),
		darkSelection:        ui.RGBA(0xA7, 0x8B, 0xFA, 0.28),
	},

	// Clipboard: Warm Neutral + Muted Berry Rose
	PresetClipboard: {
		bgLayout:             ui.RGB(0xF5, 0xF3, 0xF4),
		bgContainerSecondary: ui.RGB(0xFA, 0xF9, 0xFA),
		border:               ui.RGB(0xDB, 0xD4, 0xD7),
		borderSecondary:      ui.RGB(0xEA, 0xE4, 0xE7),
		fill:                 ui.RGB(0xEC, 0xE6, 0xE9),
		fillSecondary:        ui.RGB(0xF2, 0xED, 0xEF),
		fillTertiary:         ui.RGB(0xF6, 0xF3, 0xF4),
		fillQuaternary:       ui.RGB(0xFA, 0xF8, 0xF9),
		inkPrimary:           ui.RGB(0x1F, 0x1A, 0x1D),
		inkSecondary:         ui.RGB(0x4D, 0x42, 0x47),
		inkTertiary:          ui.RGB(0x73, 0x67, 0x6D),
		primary:              ui.RGB(0xB8, 0x3A, 0x62), // #B83A62 muted berry rose
		primaryHover:         ui.RGB(0x9D, 0x2E, 0x52),
		primaryActive:        ui.RGB(0x83, 0x24, 0x43),
		primaryBg:            ui.RGB(0xFD, 0xF2, 0xF5),
		primaryBgHover:       ui.RGB(0xFA, 0xE2, 0xEA),
		primaryBorder:        ui.RGB(0xEE, 0xBF, 0xCE),
		primaryBorderHover:   ui.RGB(0xDF, 0x97, 0xAF),
		primaryText:          ui.RGB(0x9D, 0x2E, 0x52),
		selectionAlpha:       ui.RGBA(0xB8, 0x3A, 0x62, 0.20),
		focusAlpha:           ui.RGBA(0xB8, 0x3A, 0x62, 0.65),
		darkPrimary:          ui.RGB(0xF4, 0x72, 0x9B),
		darkPrimaryHover:     ui.RGB(0xF9, 0xA0, 0xBC),
		darkPrimaryBg:        ui.RGB(0x38, 0x1B, 0x26),
		darkSelection:        ui.RGBA(0xF4, 0x72, 0x9B, 0.28),
	},

	// Hosts / JSON Compare / Netmon: Crisp Graphite Neutral + Deep Charcoal Slate
	PresetSlate: {
		bgLayout:             ui.RGB(0xF2, 0xF3, 0xF5),
		bgContainerSecondary: ui.RGB(0xF8, 0xF9, 0xFA),
		border:               ui.RGB(0xD2, 0xD5, 0xDA),
		borderSecondary:      ui.RGB(0xE3, 0xE5, 0xE9),
		fill:                 ui.RGB(0xE5, 0xE7, 0xEB),
		fillSecondary:        ui.RGB(0xEC, 0xEE, 0xF1),
		fillTertiary:         ui.RGB(0xF3, 0xF4, 0xF6),
		fillQuaternary:       ui.RGB(0xF8, 0xF9, 0xFA),
		inkPrimary:           ui.RGB(0x18, 0x1B, 0x20),
		inkSecondary:         ui.RGB(0x43, 0x49, 0x54),
		inkTertiary:          ui.RGB(0x68, 0x70, 0x7D),
		primary:              ui.RGB(0x33, 0x41, 0x55), // #334155 refined graphite charcoal
		primaryHover:         ui.RGB(0x24, 0x30, 0x41),
		primaryActive:        ui.RGB(0x18, 0x22, 0x30),
		primaryBg:            ui.RGB(0xF1, 0xF3, 0xF6),
		primaryBgHover:       ui.RGB(0xE4, 0xE8, 0xEE),
		primaryBorder:        ui.RGB(0xC2, 0xC9, 0xD4),
		primaryBorderHover:   ui.RGB(0x9E, 0xA8, 0xB8),
		primaryText:          ui.RGB(0x24, 0x30, 0x41),
		selectionAlpha:       ui.RGBA(0x33, 0x41, 0x55, 0.18),
		focusAlpha:           ui.RGBA(0x33, 0x41, 0x55, 0.62),
		darkPrimary:          ui.RGB(0x94, 0xA3, 0xB8),
		darkPrimaryHover:     ui.RGB(0xCB, 0xD5, 0xE1),
		darkPrimaryBg:        ui.RGB(0x1F, 0x26, 0x33),
		darkSelection:        ui.RGBA(0x94, 0xA3, 0xB8, 0.28),
	},
}

var (
	forcedTheme atomic.Int32 // 0 = system/light default, 1 = light, 2 = dark
	presetMu    sync.Mutex
	presetCache = map[ThemePreset]*theme.Config{}
)

func buildPresetConfig(spec presetSpec) *theme.Config {
	light := *theme.Light()
	light.Primary = spec.primary
	light.PrimaryHover = spec.primaryHover
	light.PrimaryActive = spec.primaryActive
	light.PrimaryForeground = ui.RGB(0xFF, 0xFF, 0xFF)
	light.PrimaryBg = spec.primaryBg
	light.PrimaryBgHover = spec.primaryBgHover
	light.PrimaryBorder = spec.primaryBorder
	light.PrimaryBorderHover = spec.primaryBorderHover
	light.PrimaryText = spec.primaryText
	light.PrimaryTextHover = spec.primaryHover
	light.PrimaryTextActive = spec.primaryActive
	light.Link = spec.primary
	light.LinkHover = spec.primaryHover
	light.LinkActive = spec.primaryActive
	light.Info = spec.primary
	light.InfoBg = spec.primaryBg
	light.InfoBorder = spec.primaryBorder
	light.InfoText = spec.primaryText

	light.BgLayout = spec.bgLayout
	light.BgBase = spec.bgLayout
	light.BgContainer = ui.RGB(0xFF, 0xFF, 0xFF)
	light.BgContainerSecondary = spec.bgContainerSecondary
	light.BgElevated = ui.RGB(0xFF, 0xFF, 0xFF)
	light.Fill = spec.fill
	light.FillSecondary = spec.fillSecondary
	light.FillTertiary = spec.fillTertiary
	light.FillQuaternary = spec.fillQuaternary
	light.Border = spec.border
	light.BorderSecondary = spec.borderSecondary
	light.Split = spec.borderSecondary

	light.Text = spec.inkPrimary
	light.TextHeading = spec.inkPrimary
	light.TextBase = spec.inkPrimary
	light.TextSecondary = spec.inkSecondary
	light.TextDescription = spec.inkSecondary
	light.TextTertiary = spec.inkTertiary
	light.TextQuaternary = ui.RGB(0x9C, 0xA3, 0xAF)
	light.Icon = spec.inkSecondary
	light.IconHover = spec.inkPrimary

	light.Success = ui.RGB(0x05, 0x96, 0x69)
	light.SuccessBg = ui.RGB(0xEC, 0xFD, 0xF5)
	light.SuccessBorder = ui.RGB(0xA7, 0xF3, 0xD0)
	light.Warning = ui.RGB(0xB4, 0x53, 0x09)
	light.WarningBg = ui.RGB(0xFF, 0xFB, 0xEB)
	light.WarningBorder = ui.RGB(0xFD, 0xE6, 0x8A)
	light.Error = ui.RGB(0xDC, 0x26, 0x26)
	light.ErrorBg = ui.RGB(0xFE, 0xF2, 0xF2)
	light.ErrorBorder = ui.RGB(0xFE, 0xCA, 0xCA)
	light.FontSize = 13

	dark := *theme.Dark()
	dark.Primary = spec.darkPrimary
	dark.PrimaryHover = spec.darkPrimaryHover
	dark.PrimaryActive = spec.primary
	dark.PrimaryForeground = ui.RGB(0xFF, 0xFF, 0xFF)
	dark.PrimaryBg = spec.darkPrimaryBg
	dark.PrimaryBgHover = spec.darkPrimaryBg
	dark.PrimaryBorder = spec.primary
	dark.Link = spec.darkPrimary
	dark.LinkHover = spec.darkPrimaryHover
	dark.BgLayout = ui.RGB(0x14, 0x15, 0x18)
	dark.BgBase = ui.RGB(0x14, 0x15, 0x18)
	dark.BgContainer = ui.RGB(0x1E, 0x20, 0x25)
	dark.BgContainerSecondary = ui.RGB(0x19, 0x1B, 0x20)
	dark.BgElevated = ui.RGB(0x22, 0x24, 0x2A)
	dark.Border = ui.RGB(0x32, 0x36, 0x3F)
	dark.BorderSecondary = ui.RGB(0x28, 0x2B, 0x33)
	dark.Text = ui.RGB(0xF4, 0xF4, 0xF5)
	dark.TextHeading = ui.RGB(0xF8, 0xFA, 0xFC)
	dark.TextSecondary = ui.RGB(0xC8, 0xCC, 0xD4)
	dark.TextTertiary = ui.RGB(0x94, 0x99, 0xA4)
	dark.FontSize = 13

	cfg := theme.NewConfig(light, dark)
	// Configure crisp typography and selection colors directly on the cached *ui.Theme
	// instances so theme.TokensOf(c) retains its exact pointer lookup.
	for _, isDark := range []bool{false, true} {
		th := cfg.Theme(isDark)
		th.Font = UIFont
		th.FontSize = 13
		if !isDark {
			th.Border = light.Border
			th.Selection = spec.selectionAlpha
			th.Focus = spec.focusAlpha
		} else {
			th.Border = dark.Border
			th.Selection = spec.darkSelection
			th.Focus = spec.darkSelection
		}
	}
	return cfg
}

// PresetConfig returns the cached theme.Config for a specific Fancun module preset.
func PresetConfig(preset ThemePreset) *theme.Config {
	presetMu.Lock()
	defer presetMu.Unlock()
	if cfg, ok := presetCache[preset]; ok {
		return cfg
	}
	spec, ok := presetSpecs[preset]
	if !ok {
		spec = presetSpecs[PresetDefault]
	}
	cfg := buildPresetConfig(spec)
	presetCache[preset] = cfg
	return cfg
}

// ThemeConfig returns Fancun's default theme configuration.
func ThemeConfig() *theme.Config {
	return PresetConfig(PresetDefault)
}

// SetThemeMode updates Fancun's UI theme mode ("light", "dark", or "system")
// and syncs MyGo's native window appearance source.
func SetThemeMode(mode string) {
	m := strings.ToLower(strings.TrimSpace(mode))
	var src mygo.ThemeSource
	switch m {
	case "dark", "obsidian", "slate-dark":
		forcedTheme.Store(2)
		src = mygo.ThemeDark
	case "system", "auto":
		forcedTheme.Store(0)
		src = mygo.ThemeSystem
	default:
		forcedTheme.Store(1)
		src = mygo.ThemeLight
	}
	if mygo.App.IsReady() {
		mygo.Theme.SetSource(src)
	}
}

// ApplyPreset sets a module's tailored color palette and crisp typography on the frame.
func ApplyPreset(c *ui.Context, preset ThemePreset) {
	cfg := PresetConfig(preset)
	switch forcedTheme.Load() {
	case 1:
		c.SetTheme(cfg.Theme(false))
	case 2:
		c.SetTheme(cfg.Theme(true))
	default:
		cfg.Apply(c)
	}
}

// Apply sets Fancun's default refined neutral theme and crisp typography on the frame.
func Apply(c *ui.Context) {
	ApplyPreset(c, PresetDefault)
}

// Tokens returns the active design tokens for the current frame.
func Tokens(c *ui.Context) *theme.Tokens {
	return theme.TokensOf(c)
}

// Invalidate safely triggers a redraw on win if non-nil and not destroyed.
func Invalidate(win *mygo.Window) {
	if win != nil && !win.IsDestroyed() {
		win.Invalidate()
	}
}
