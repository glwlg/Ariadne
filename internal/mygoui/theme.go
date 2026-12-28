package mygoui

import (
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

var forcedTheme atomic.Int32 // 0 = system/light default, 1 = light, 2 = dark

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

// Apply sets the Lobe MyGo theme on the current frame context.
func Apply(c *ui.Context) {
	switch forcedTheme.Load() {
	case 1:
		c.SetTheme(theme.Default().Theme(false))
	case 2:
		c.SetTheme(theme.Default().Theme(true))
	default:
		theme.Apply(c)
	}
}

// Tokens returns the active Lobe MyGo design tokens for the current frame.
func Tokens(c *ui.Context) *theme.Tokens {
	return theme.TokensOf(c)
}

// Invalidate safely triggers a redraw on win if non-nil and not destroyed.
func Invalidate(win *mygo.Window) {
	if win != nil && !win.IsDestroyed() {
		win.Invalidate()
	}
}
