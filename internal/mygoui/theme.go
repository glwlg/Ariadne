package mygoui

import (
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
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

// ThemeTokens holds Fancun's semantic design tokens for both light and dark modes.
// Attached to *ui.Theme via ui.ThemeKey so components resolve tokens without globals.
type ThemeTokens struct {
	Dark bool

	Primary            s.Color
	PrimaryHover       s.Color
	PrimaryActive      s.Color
	PrimaryForeground  s.Color
	PrimaryBg          s.Color
	PrimaryBgHover     s.Color
	PrimaryBorder      s.Color
	PrimaryBorderHover s.Color
	PrimaryText        s.Color
	Link               s.Color
	LinkHover          s.Color

	BgLayout             s.Color
	BgBase               s.Color
	BgContainer          s.Color
	BgContainerSecondary s.Color
	BgElevated           s.Color

	Fill           s.Color
	FillSecondary  s.Color
	FillTertiary   s.Color
	FillQuaternary s.Color

	Border          s.Color
	BorderSecondary s.Color
	Split           s.Color

	Text           s.Color
	TextHeading    s.Color
	TextSecondary  s.Color
	TextTertiary   s.Color
	TextQuaternary s.Color
	Icon           s.Color
	IconHover      s.Color

	Success       s.Color
	SuccessBg     s.Color
	SuccessBorder s.Color
	Warning       s.Color
	WarningBg     s.Color
	WarningBorder s.Color
	Error         s.Color
	ErrorBg       s.Color
	ErrorBorder   s.Color
	Info          s.Color
	InfoBg        s.Color
	InfoBorder    s.Color
	InfoText      s.Color

	Geekblue s.Color
	Blue     s.Color
	Cyan     s.Color
	Orange   s.Color
	Purple   s.Color
	Red      s.Color

	FontSize       float32
	BorderRadius   float32
	BorderRadiusSM float32
	BorderRadiusLG float32
}

var tokensThemeKey = ui.NewThemeKey[*ThemeTokens]()

type presetSpec struct {
	bgLayout             s.Color
	bgContainerSecondary s.Color
	border               s.Color
	borderSecondary      s.Color
	fill                 s.Color
	fillSecondary        s.Color
	fillTertiary         s.Color
	fillQuaternary       s.Color
	inkPrimary           s.Color
	inkSecondary         s.Color
	inkTertiary          s.Color

	primary            s.Color
	primaryHover       s.Color
	primaryActive      s.Color
	primaryBg          s.Color
	primaryBgHover     s.Color
	primaryBorder      s.Color
	primaryBorderHover s.Color
	primaryText        s.Color
	selectionAlpha     s.Color
	focusAlpha         s.Color

	darkPrimary      s.Color
	darkPrimaryHover s.Color
	darkPrimaryBg    s.Color
	darkSelection    s.Color
}

var presetSpecs = map[ThemePreset]presetSpec{
	PresetDefault: {
		bgLayout:             s.RGB(0xF3, 0xF3, 0xF1),
		bgContainerSecondary: s.RGB(0xF9, 0xF9, 0xF8),
		border:               s.RGB(0xD4, 0xD4, 0xD0),
		borderSecondary:      s.RGB(0xE4, 0xE4, 0xE0),
		fill:                 s.RGB(0xE5, 0xE5, 0xE1),
		fillSecondary:        s.RGB(0xEC, 0xEC, 0xE8),
		fillTertiary:         s.RGB(0xF3, 0xF3, 0xF0),
		fillQuaternary:       s.RGB(0xF9, 0xF9, 0xF7),
		inkPrimary:           s.RGB(0x1C, 0x19, 0x17),
		inkSecondary:         s.RGB(0x44, 0x40, 0x3C),
		inkTertiary:          s.RGB(0x6B, 0x66, 0x61),
		primary:              s.RGB(0x52, 0x4B, 0x9E),
		primaryHover:         s.RGB(0x43, 0x3C, 0x8A),
		primaryActive:        s.RGB(0x37, 0x30, 0x76),
		primaryBg:            s.RGB(0xF3, 0xF2, 0xFC),
		primaryBgHover:       s.RGB(0xE7, 0xE5, 0xF8),
		primaryBorder:        s.RGB(0xC8, 0xC3, 0xEE),
		primaryBorderHover:   s.RGB(0xA5, 0x9E, 0xE0),
		primaryText:          s.RGB(0x43, 0x3C, 0x8A),
		selectionAlpha:       s.RGBA(0x52, 0x4B, 0x9E, 0.20),
		focusAlpha:           s.RGBA(0x52, 0x4B, 0x9E, 0.65),
		darkPrimary:          s.RGB(0x81, 0x8C, 0xF8),
		darkPrimaryHover:     s.RGB(0xA5, 0xB4, 0xFC),
		darkPrimaryBg:        s.RGB(0x23, 0x20, 0x42),
		darkSelection:        s.RGBA(0x81, 0x8C, 0xF8, 0.28),
	},
	PresetWorkDocs: {
		bgLayout:             s.RGB(0xEF, 0xEC, 0xE6),
		bgContainerSecondary: s.RGB(0xF6, 0xF4, 0xEF),
		border:               s.RGB(0xCE, 0xC7, 0xB9),
		borderSecondary:      s.RGB(0xE2, 0xDD, 0xD3),
		fill:                 s.RGB(0xE6, 0xE1, 0xD7),
		fillSecondary:        s.RGB(0xED, 0xE9, 0xE0),
		fillTertiary:         s.RGB(0xF3, 0xF0, 0xE9),
		fillQuaternary:       s.RGB(0xFA, 0xF8, 0xF4),
		inkPrimary:           s.RGB(0x1C, 0x19, 0x17),
		inkSecondary:         s.RGB(0x44, 0x40, 0x3C),
		inkTertiary:          s.RGB(0x70, 0x6A, 0x63),
		primary:              s.RGB(0xB4, 0x69, 0x1E),
		primaryHover:         s.RGB(0x9A, 0x55, 0x16),
		primaryActive:        s.RGB(0x81, 0x46, 0x12),
		primaryBg:            s.RGB(0xFD, 0xF6, 0xEA),
		primaryBgHover:       s.RGB(0xFA, 0xEC, 0xD3),
		primaryBorder:        s.RGB(0xE6, 0xC6, 0x94),
		primaryBorderHover:   s.RGB(0xD4, 0xA6, 0x63),
		primaryText:          s.RGB(0x92, 0x4E, 0x13),
		selectionAlpha:       s.RGBA(0xB4, 0x69, 0x1E, 0.20),
		focusAlpha:           s.RGBA(0xB4, 0x69, 0x1E, 0.65),
		darkPrimary:          s.RGB(0xE0, 0x9B, 0x4A),
		darkPrimaryHover:     s.RGB(0xEC, 0xB3, 0x6D),
		darkPrimaryBg:        s.RGB(0x36, 0x26, 0x16),
		darkSelection:        s.RGBA(0xE0, 0x9B, 0x4A, 0.28),
	},
	PresetNotepad: {
		bgLayout:             s.RGB(0xF0, 0xF2, 0xF5),
		bgContainerSecondary: s.RGB(0xF9, 0xFA, 0xFB),
		border:               s.RGB(0xD0, 0xD7, 0xDE),
		borderSecondary:      s.RGB(0xE1, 0xE6, 0xEB),
		fill:                 s.RGB(0xE5, 0xE8, 0xEC),
		fillSecondary:        s.RGB(0xEC, 0xEF, 0xF3),
		fillTertiary:         s.RGB(0xF3, 0xF5, 0xF8),
		fillQuaternary:       s.RGB(0xF8, 0xF9, 0xFB),
		inkPrimary:           s.RGB(0x1F, 0x23, 0x28),
		inkSecondary:         s.RGB(0x4B, 0x55, 0x63),
		inkTertiary:          s.RGB(0x65, 0x6D, 0x76),
		primary:              s.RGB(0x3B, 0x5B, 0x8A),
		primaryHover:         s.RGB(0x2F, 0x4B, 0x74),
		primaryActive:        s.RGB(0x25, 0x3D, 0x61),
		primaryBg:            s.RGB(0xEE, 0xF2, 0xF7),
		primaryBgHover:       s.RGB(0xE1, 0xE9, 0xF3),
		primaryBorder:        s.RGB(0xBD, 0xCC, 0xDF),
		primaryBorderHover:   s.RGB(0x98, 0xB0, 0xCE),
		primaryText:          s.RGB(0x2F, 0x4B, 0x74),
		selectionAlpha:       s.RGBA(0x3B, 0x5B, 0x8A, 0.20),
		focusAlpha:           s.RGBA(0x3B, 0x5B, 0x8A, 0.65),
		darkPrimary:          s.RGB(0x79, 0xA8, 0xDC),
		darkPrimaryHover:     s.RGB(0x9B, 0xBF, 0xE8),
		darkPrimaryBg:        s.RGB(0x1B, 0x27, 0x38),
		darkSelection:        s.RGBA(0x79, 0xA8, 0xDC, 0.28),
	},
	PresetAPITesting: {
		bgLayout:             s.RGB(0xF2, 0xF4, 0xF5),
		bgContainerSecondary: s.RGB(0xF8, 0xF9, 0xFA),
		border:               s.RGB(0xD2, 0xD8, 0xDC),
		borderSecondary:      s.RGB(0xE3, 0xE7, 0xEA),
		fill:                 s.RGB(0xE4, 0xE9, 0xEB),
		fillSecondary:        s.RGB(0xEB, 0xEF, 0xF1),
		fillTertiary:         s.RGB(0xF2, 0xF5, 0xF6),
		fillQuaternary:       s.RGB(0xF8, 0xFA, 0xFA),
		inkPrimary:           s.RGB(0x18, 0x22, 0x26),
		inkSecondary:         s.RGB(0x41, 0x50, 0x56),
		inkTertiary:          s.RGB(0x64, 0x74, 0x7A),
		primary:              s.RGB(0x0F, 0x76, 0x6E),
		primaryHover:         s.RGB(0x11, 0x5E, 0x59),
		primaryActive:        s.RGB(0x13, 0x4E, 0x4A),
		primaryBg:            s.RGB(0xEF, 0xFA, 0xF8),
		primaryBgHover:       s.RGB(0xDC, 0xF4, 0xF0),
		primaryBorder:        s.RGB(0x99, 0xDF, 0xD5),
		primaryBorderHover:   s.RGB(0x5E, 0xC8, 0xBB),
		primaryText:          s.RGB(0x11, 0x5E, 0x59),
		selectionAlpha:       s.RGBA(0x0F, 0x76, 0x6E, 0.20),
		focusAlpha:           s.RGBA(0x0F, 0x76, 0x6E, 0.65),
		darkPrimary:          s.RGB(0x2D, 0xD4, 0xBF),
		darkPrimaryHover:     s.RGB(0x5E, 0xEA, 0xD4),
		darkPrimaryBg:        s.RGB(0x12, 0x2E, 0x2C),
		darkSelection:        s.RGBA(0x2D, 0xD4, 0xBF, 0.28),
	},
	PresetDiskRadar: {
		bgLayout:             s.RGB(0xF5, 0xF3, 0xEF),
		bgContainerSecondary: s.RGB(0xFA, 0xF8, 0xF5),
		border:               s.RGB(0xD8, 0xD2, 0xC9),
		borderSecondary:      s.RGB(0xE8, 0xE3, 0xDC),
		fill:                 s.RGB(0xEA, 0xE5, 0xDE),
		fillSecondary:        s.RGB(0xF0, 0xEC, 0xE6),
		fillTertiary:         s.RGB(0xF5, 0xF2, 0xEE),
		fillQuaternary:       s.RGB(0xFA, 0xF8, 0xF6),
		inkPrimary:           s.RGB(0x1C, 0x19, 0x17),
		inkSecondary:         s.RGB(0x47, 0x42, 0x3D),
		inkTertiary:          s.RGB(0x70, 0x69, 0x62),
		primary:              s.RGB(0xC8, 0x55, 0x2E),
		primaryHover:         s.RGB(0xAE, 0x45, 0x22),
		primaryActive:        s.RGB(0x93, 0x39, 0x1B),
		primaryBg:            s.RGB(0xFD, 0xF2, 0xEE),
		primaryBgHover:       s.RGB(0xFA, 0xE3, 0xDA),
		primaryBorder:        s.RGB(0xF0, 0xC2, 0xB0),
		primaryBorderHover:   s.RGB(0xE3, 0x9C, 0x82),
		primaryText:          s.RGB(0xAE, 0x45, 0x22),
		selectionAlpha:       s.RGBA(0xC8, 0x55, 0x2E, 0.20),
		focusAlpha:           s.RGBA(0xC8, 0x55, 0x2E, 0.65),
		darkPrimary:          s.RGB(0xEA, 0x7A, 0x54),
		darkPrimaryHover:     s.RGB(0xF3, 0x97, 0x78),
		darkPrimaryBg:        s.RGB(0x38, 0x1F, 0x16),
		darkSelection:        s.RGBA(0xEA, 0x7A, 0x54, 0.28),
	},
	PresetWorkflow: {
		bgLayout:             s.RGB(0xF4, 0xF3, 0xF7),
		bgContainerSecondary: s.RGB(0xFA, 0xF9, 0xFC),
		border:               s.RGB(0xD6, 0xD2, 0xDF),
		borderSecondary:      s.RGB(0xE6, 0xE3, 0xEE),
		fill:                 s.RGB(0xE8, 0xE5, 0xF0),
		fillSecondary:        s.RGB(0xEF, 0xED, 0xF5),
		fillTertiary:         s.RGB(0xF4, 0xF2, 0xF8),
		fillQuaternary:       s.RGB(0xF9, 0xF8, 0xFC),
		inkPrimary:           s.RGB(0x1E, 0x1B, 0x26),
		inkSecondary:         s.RGB(0x47, 0x42, 0x56),
		inkTertiary:          s.RGB(0x6D, 0x67, 0x7D),
		primary:              s.RGB(0x6D, 0x28, 0xD9),
		primaryHover:         s.RGB(0x5B, 0x21, 0xB6),
		primaryActive:        s.RGB(0x4C, 0x1D, 0x95),
		primaryBg:            s.RGB(0xF5, 0xF0, 0xFF),
		primaryBgHover:       s.RGB(0xEB, 0xE1, 0xFE),
		primaryBorder:        s.RGB(0xD2, 0xBC, 0xFA),
		primaryBorderHover:   s.RGB(0xB4, 0x93, 0xF6),
		primaryText:          s.RGB(0x5B, 0x21, 0xB6),
		selectionAlpha:       s.RGBA(0x6D, 0x28, 0xD9, 0.20),
		focusAlpha:           s.RGBA(0x6D, 0x28, 0xD9, 0.65),
		darkPrimary:          s.RGB(0xA7, 0x8B, 0xFA),
		darkPrimaryHover:     s.RGB(0xC4, 0xB5, 0xFD),
		darkPrimaryBg:        s.RGB(0x28, 0x1C, 0x42),
		darkSelection:        s.RGBA(0xA7, 0x8B, 0xFA, 0.28),
	},
	PresetClipboard: {
		bgLayout:             s.RGB(0xF5, 0xF3, 0xF4),
		bgContainerSecondary: s.RGB(0xFA, 0xF9, 0xFA),
		border:               s.RGB(0xDB, 0xD4, 0xD7),
		borderSecondary:      s.RGB(0xEA, 0xE4, 0xE7),
		fill:                 s.RGB(0xEC, 0xE6, 0xE9),
		fillSecondary:        s.RGB(0xF2, 0xED, 0xEF),
		fillTertiary:         s.RGB(0xF6, 0xF3, 0xF4),
		fillQuaternary:       s.RGB(0xFA, 0xF8, 0xF9),
		inkPrimary:           s.RGB(0x1F, 0x1A, 0x1D),
		inkSecondary:         s.RGB(0x4D, 0x42, 0x47),
		inkTertiary:          s.RGB(0x73, 0x67, 0x6D),
		primary:              s.RGB(0xB8, 0x3A, 0x62),
		primaryHover:         s.RGB(0x9D, 0x2E, 0x52),
		primaryActive:        s.RGB(0x83, 0x24, 0x43),
		primaryBg:            s.RGB(0xFD, 0xF2, 0xF5),
		primaryBgHover:       s.RGB(0xFA, 0xE2, 0xEA),
		primaryBorder:        s.RGB(0xEE, 0xBF, 0xCE),
		primaryBorderHover:   s.RGB(0xDF, 0x97, 0xAF),
		primaryText:          s.RGB(0x9D, 0x2E, 0x52),
		selectionAlpha:       s.RGBA(0xB8, 0x3A, 0x62, 0.20),
		focusAlpha:           s.RGBA(0xB8, 0x3A, 0x62, 0.65),
		darkPrimary:          s.RGB(0xF4, 0x72, 0x9B),
		darkPrimaryHover:     s.RGB(0xF9, 0xA0, 0xBC),
		darkPrimaryBg:        s.RGB(0x38, 0x1B, 0x26),
		darkSelection:        s.RGBA(0xF4, 0x72, 0x9B, 0.28),
	},
	PresetSlate: {
		bgLayout:             s.RGB(0xF2, 0xF3, 0xF5),
		bgContainerSecondary: s.RGB(0xF8, 0xF9, 0xFA),
		border:               s.RGB(0xD2, 0xD5, 0xDA),
		borderSecondary:      s.RGB(0xE3, 0xE5, 0xE9),
		fill:                 s.RGB(0xE5, 0xE7, 0xEB),
		fillSecondary:        s.RGB(0xEC, 0xEE, 0xF1),
		fillTertiary:         s.RGB(0xF3, 0xF4, 0xF6),
		fillQuaternary:       s.RGB(0xF8, 0xF9, 0xFA),
		inkPrimary:           s.RGB(0x18, 0x1B, 0x20),
		inkSecondary:         s.RGB(0x43, 0x49, 0x54),
		inkTertiary:          s.RGB(0x68, 0x70, 0x7D),
		primary:              s.RGB(0x33, 0x41, 0x55),
		primaryHover:         s.RGB(0x24, 0x30, 0x41),
		primaryActive:        s.RGB(0x18, 0x22, 0x30),
		primaryBg:            s.RGB(0xF1, 0xF3, 0xF6),
		primaryBgHover:       s.RGB(0xE4, 0xE8, 0xEE),
		primaryBorder:        s.RGB(0xC2, 0xC9, 0xD4),
		primaryBorderHover:   s.RGB(0x9E, 0xA8, 0xB8),
		primaryText:          s.RGB(0x24, 0x30, 0x41),
		selectionAlpha:       s.RGBA(0x33, 0x41, 0x55, 0.18),
		focusAlpha:           s.RGBA(0x33, 0x41, 0x55, 0.62),
		darkPrimary:          s.RGB(0x94, 0xA3, 0xB8),
		darkPrimaryHover:     s.RGB(0xCB, 0xD5, 0xE1),
		darkPrimaryBg:        s.RGB(0x1F, 0x26, 0x33),
		darkSelection:        s.RGBA(0x94, 0xA3, 0xB8, 0.28),
	},
}

type presetPair struct {
	lightTokens *ThemeTokens
	darkTokens  *ThemeTokens
	lightTheme  *ui.Theme
	darkTheme   *ui.Theme
}

var (
	forcedTheme atomic.Int32 // 0 = system, 1 = light, 2 = dark
	presetMu    sync.Mutex
	presetCache = map[ThemePreset]*presetPair{}

	themeWatchersMu sync.Mutex
	nextWatcherID   uint64
	themeWatchers   = map[uint64]func(int32){}
)

func buildPresetPair(spec presetSpec) *presetPair {
	lightTok := &ThemeTokens{
		Dark:                 false,
		Primary:              spec.primary,
		PrimaryHover:         spec.primaryHover,
		PrimaryActive:        spec.primaryActive,
		PrimaryForeground:    s.RGB(0xFF, 0xFF, 0xFF),
		PrimaryBg:            spec.primaryBg,
		PrimaryBgHover:       spec.primaryBgHover,
		PrimaryBorder:        spec.primaryBorder,
		PrimaryBorderHover:   spec.primaryBorderHover,
		PrimaryText:          spec.primaryText,
		Link:                 spec.primary,
		LinkHover:            spec.primaryHover,
		BgLayout:             spec.bgLayout,
		BgBase:               spec.bgLayout,
		BgContainer:          s.RGB(0xFF, 0xFF, 0xFF),
		BgContainerSecondary: spec.bgContainerSecondary,
		BgElevated:           s.RGB(0xFF, 0xFF, 0xFF),
		Fill:                 spec.fill,
		FillSecondary:        spec.fillSecondary,
		FillTertiary:         spec.fillTertiary,
		FillQuaternary:       spec.fillQuaternary,
		Border:               spec.border,
		BorderSecondary:      spec.borderSecondary,
		Split:                spec.borderSecondary,
		Text:                 spec.inkPrimary,
		TextHeading:          spec.inkPrimary,
		TextSecondary:        spec.inkSecondary,
		TextTertiary:         spec.inkTertiary,
		TextQuaternary:       s.RGB(0x9C, 0xA3, 0xAF),
		Icon:                 spec.inkSecondary,
		IconHover:            spec.inkPrimary,
		Success:              s.RGB(0x05, 0x96, 0x69),
		SuccessBg:            s.RGB(0xEC, 0xFD, 0xF5),
		SuccessBorder:        s.RGB(0xA7, 0xF3, 0xD0),
		Warning:              s.RGB(0xB4, 0x53, 0x09),
		WarningBg:            s.RGB(0xFF, 0xFB, 0xEB),
		WarningBorder:        s.RGB(0xFD, 0xE6, 0x8A),
		Error:                s.RGB(0xDC, 0x26, 0x26),
		ErrorBg:              s.RGB(0xFE, 0xF2, 0xF2),
		ErrorBorder:          s.RGB(0xFE, 0xCA, 0xCA),
		Info:                 spec.primary,
		InfoBg:               spec.primaryBg,
		InfoBorder:           spec.primaryBorder,
		InfoText:             spec.primaryText,
		Geekblue:             s.RGB(0x2F, 0x54, 0xEB),
		Blue:                 s.RGB(0x16, 0x77, 0xFF),
		Cyan:                 s.RGB(0x08, 0x91, 0xB2),
		Orange:               s.RGB(0xD9, 0x77, 0x06),
		Purple:               s.RGB(0x7C, 0x3A, 0xED),
		Red:                  s.RGB(0xDC, 0x26, 0x26),
		FontSize:             13,
		BorderRadius:         6,
		BorderRadiusSM:       4,
		BorderRadiusLG:       10,
	}

	darkTok := &ThemeTokens{
		Dark:                 true,
		Primary:              spec.darkPrimary,
		PrimaryHover:         spec.darkPrimaryHover,
		PrimaryActive:        spec.primary,
		PrimaryForeground:    s.RGB(0xFF, 0xFF, 0xFF),
		PrimaryBg:            spec.darkPrimaryBg,
		PrimaryBgHover:       spec.darkPrimaryBg,
		PrimaryBorder:        spec.primary,
		PrimaryBorderHover:   spec.darkPrimary,
		PrimaryText:          spec.darkPrimaryHover,
		Link:                 spec.darkPrimary,
		LinkHover:            spec.darkPrimaryHover,
		BgLayout:             s.RGB(0x14, 0x15, 0x18),
		BgBase:               s.RGB(0x14, 0x15, 0x18),
		BgContainer:          s.RGB(0x1E, 0x20, 0x25),
		BgContainerSecondary: s.RGB(0x19, 0x1B, 0x20),
		BgElevated:           s.RGB(0x22, 0x24, 0x2A),
		Fill:                 s.RGB(0x2D, 0x31, 0x3A),
		FillSecondary:        s.RGB(0x26, 0x29, 0x31),
		FillTertiary:         s.RGB(0x20, 0x23, 0x2A),
		FillQuaternary:       s.RGB(0x1A, 0x1C, 0x22),
		Border:               s.RGB(0x32, 0x36, 0x3F),
		BorderSecondary:      s.RGB(0x28, 0x2B, 0x33),
		Split:                s.RGB(0x28, 0x2B, 0x33),
		Text:                 s.RGB(0xF4, 0xF4, 0xF5),
		TextHeading:          s.RGB(0xF8, 0xFA, 0xFC),
		TextSecondary:        s.RGB(0xC8, 0xCC, 0xD4),
		TextTertiary:         s.RGB(0x94, 0x99, 0xA4),
		TextQuaternary:       s.RGB(0x6B, 0x72, 0x80),
		Icon:                 s.RGB(0xC8, 0xCC, 0xD4),
		IconHover:            s.RGB(0xF8, 0xFA, 0xFC),
		Success:              s.RGB(0x34, 0xD3, 0x99),
		SuccessBg:            s.RGB(0x0F, 0x29, 0x20),
		SuccessBorder:        s.RGB(0x16, 0x65, 0x34),
		Warning:              s.RGB(0xFB, 0xBF, 0x24),
		WarningBg:            s.RGB(0x2D, 0x23, 0x0E),
		WarningBorder:        s.RGB(0x85, 0x4D, 0x0E),
		Error:                s.RGB(0xF8, 0x71, 0x71),
		ErrorBg:              s.RGB(0x2E, 0x16, 0x16),
		ErrorBorder:          s.RGB(0x99, 0x1B, 0x1B),
		Info:                 spec.darkPrimary,
		InfoBg:               spec.darkPrimaryBg,
		InfoBorder:           spec.primary,
		InfoText:             spec.darkPrimaryHover,
		Geekblue:             s.RGB(0x81, 0x8C, 0xF8),
		Blue:                 s.RGB(0x60, 0xA5, 0xFA),
		Cyan:                 s.RGB(0x22, 0xD3, 0xEE),
		Orange:               s.RGB(0xFB, 0x92, 0x3C),
		Purple:               s.RGB(0xC0, 0x84, 0xFC),
		Red:                  s.RGB(0xF8, 0x71, 0x71),
		FontSize:             13,
		BorderRadius:         6,
		BorderRadiusSM:       4,
		BorderRadiusLG:       10,
	}

	lt := *ui.LightTheme()
	lt.Background = lightTok.BgLayout
	lt.Surface = lightTok.BgContainer
	lt.SurfaceHover = lightTok.FillTertiary
	lt.SurfacePressed = lightTok.FillSecondary
	lt.Border = lightTok.Border
	lt.Text = lightTok.Text
	lt.TextMuted = lightTok.TextSecondary
	lt.Accent = lightTok.Primary
	lt.AccentHover = lightTok.PrimaryHover
	lt.AccentPressed = lightTok.PrimaryActive
	lt.AccentText = lightTok.PrimaryForeground
	lt.Danger = lightTok.Error
	lt.Warning = lightTok.Warning
	lt.Success = lightTok.Success
	lt.Selection = spec.selectionAlpha
	lt.Focus = spec.focusAlpha
	lt.Font = UIFont
	lt.FontSize = 13
	lt.Radius = 6
	lt.Spacing = 4
	lt.ControlHeight = 30
	lightTheme := tokensThemeKey.With(&lt, lightTok)

	dt := *ui.DarkTheme()
	dt.Background = darkTok.BgLayout
	dt.Surface = darkTok.BgContainer
	dt.SurfaceHover = darkTok.FillSecondary
	dt.SurfacePressed = darkTok.Fill
	dt.Border = darkTok.Border
	dt.Text = darkTok.Text
	dt.TextMuted = darkTok.TextSecondary
	dt.Accent = darkTok.Primary
	dt.AccentHover = darkTok.PrimaryHover
	dt.AccentPressed = darkTok.PrimaryActive
	dt.AccentText = darkTok.PrimaryForeground
	dt.Danger = darkTok.Error
	dt.Warning = darkTok.Warning
	dt.Success = darkTok.Success
	dt.Selection = spec.darkSelection
	dt.Focus = spec.darkSelection
	dt.Font = UIFont
	dt.FontSize = 13
	dt.Radius = 6
	dt.Spacing = 4
	dt.ControlHeight = 30
	darkTheme := tokensThemeKey.With(&dt, darkTok)

	return &presetPair{
		lightTokens: lightTok,
		darkTokens:  darkTok,
		lightTheme:  lightTheme,
		darkTheme:   darkTheme,
	}
}

func getPresetPair(preset ThemePreset) *presetPair {
	presetMu.Lock()
	defer presetMu.Unlock()
	if pair, ok := presetCache[preset]; ok {
		return pair
	}
	spec, ok := presetSpecs[preset]
	if !ok {
		spec = presetSpecs[PresetDefault]
	}
	pair := buildPresetPair(spec)
	presetCache[preset] = pair
	return pair
}

// PresetTokens returns the static light or dark design tokens for a preset.
func PresetTokens(preset ThemePreset, dark bool) *ThemeTokens {
	pair := getPresetPair(preset)
	if dark {
		return pair.darkTokens
	}
	return pair.lightTokens
}

// BuildTheme returns the *ui.Theme for a preset and dark mode flag.
func BuildTheme(preset ThemePreset, dark bool) *ui.Theme {
	pair := getPresetPair(preset)
	if dark {
		return pair.darkTheme
	}
	return pair.lightTheme
}

// ThemeMode returns the currently active global theme mode ("light", "dark", or "system").
func ThemeMode() string {
	switch forcedTheme.Load() {
	case 2:
		return "dark"
	case 0:
		return "system"
	default:
		return "light"
	}
}

// SetThemeMode updates Fancun's UI theme mode ("light", "dark", or "system"),
// syncs MyGo's native window appearance source, and live-notifies all open windows.
func SetThemeMode(mode string) {
	m := strings.ToLower(strings.TrimSpace(mode))
	var val int32
	var src mygo.ThemeSource
	switch m {
	case "dark", "obsidian", "slate-dark":
		val = 2
		src = mygo.ThemeDark
	case "system", "auto":
		val = 0
		src = mygo.ThemeSystem
	default:
		val = 1
		src = mygo.ThemeLight
	}
	forcedTheme.Store(val)
	if mygo.App.IsReady() {
		mygo.Theme.SetSource(src)
	}
	themeWatchersMu.Lock()
	cbs := make([]func(int32), 0, len(themeWatchers))
	for _, fn := range themeWatchers {
		cbs = append(cbs, fn)
	}
	themeWatchersMu.Unlock()
	for _, fn := range cbs {
		fn(val)
	}
}

// ApplyPreset installs a module's tailored color palette and crisp typography on the
// current retained view and keeps it reactively synchronized with SetThemeMode and
// OS light/dark changes. Call once at the start of a ui.View function.
func ApplyPreset(preset ThemePreset) {
	c := ui.Current()
	pair := getPresetPair(preset)
	modeSig := ui.NewSignal(forcedTheme.Load())

	themeWatchersMu.Lock()
	nextWatcherID++
	wid := nextWatcherID
	themeWatchers[wid] = func(v int32) {
		c.Post(func() {
			modeSig.Set(v)
		})
	}
	themeWatchersMu.Unlock()
	ui.OnCleanup(func() {
		themeWatchersMu.Lock()
		delete(themeWatchers, wid)
		themeWatchersMu.Unlock()
	})

	applyNow := func(mode int32) {
		switch mode {
		case 1:
			c.SetTheme(pair.lightTheme)
		case 2:
			c.SetTheme(pair.darkTheme)
		default:
			c.SetTheme(nil)
			isDark := false
			if mygo.App.IsReady() {
				isDark = mygo.Theme.IsDark()
			} else {
				isDark = ui.Untrack(func() bool {
					if th := c.Theme(); th != nil {
						return th.Dark
					}
					return false
				})
			}
			if isDark {
				c.SetTheme(pair.darkTheme)
			} else {
				c.SetTheme(pair.lightTheme)
			}
		}
	}

	applyNow(modeSig.Peek())
	ui.Effect(func() {
		m := modeSig.Get()
		if m == 0 {
			isDark := false
			if mygo.App.IsReady() {
				isDark = mygo.Theme.IsDark()
			} else if th := c.Theme(); th != nil {
				isDark = th.Dark
			}
			if isDark {
				c.SetTheme(pair.darkTheme)
			} else {
				c.SetTheme(pair.lightTheme)
			}
			return
		}
		if m == 2 {
			c.SetTheme(pair.darkTheme)
		} else {
			c.SetTheme(pair.lightTheme)
		}
	})
}

// Apply installs Fancun's default neutral theme on the current retained view.
func Apply() {
	ApplyPreset(PresetDefault)
}

// Tokens returns the active ThemeTokens for the current view context without
// creating an accidental view-body subscription. For reactive dark/light colors
// in styles, prefer s.Palette.* or s.LightDark(light, dark) or call TokensFrom(c.Theme())
// inside a Memo/Effect/s.Dynamic.
func Tokens() *ThemeTokens {
	th := ui.Untrack(func() *ui.Theme {
		return ui.Current().Theme()
	})
	return TokensFrom(th)
}

// TokensFrom extracts Fancun's ThemeTokens attached to th, falling back cleanly
// to PresetDefault light or dark tokens if th was not built by BuildTheme.
func TokensFrom(th *ui.Theme) *ThemeTokens {
	if th != nil {
		if tk, ok := tokensThemeKey.Lookup(th); ok && tk != nil {
			return tk
		}
		return PresetTokens(PresetDefault, th.Dark)
	}
	return PresetTokens(PresetDefault, false)
}

// Invalidate safely triggers a repaint on win if non-nil and not destroyed.
func Invalidate(win *mygo.Window) {
	if win != nil && !win.IsDestroyed() {
		win.Invalidate()
	}
}
