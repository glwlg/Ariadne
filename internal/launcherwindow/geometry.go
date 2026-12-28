package launcherwindow

import "github.com/egoist/mygo"

const (
	Width           = 1080
	CollapsedHeight = 96
	ExpandedHeight  = 640
)

func Size(expanded bool) (int, int) {
	if expanded {
		return Width, ExpandedHeight
	}
	return Width, CollapsedHeight
}

func usableWorkRect(display mygo.Display) (mygo.Rectangle, bool) {
	if display.WorkArea.Width > 0 && display.WorkArea.Height > 0 {
		return display.WorkArea, true
	}
	if display.Bounds.Width > 0 && display.Bounds.Height > 0 {
		return display.Bounds, true
	}
	return mygo.Rectangle{}, false
}

// ReservedRelativePosition computes the top-left offset relative to the display work area
// reserving vertical room for ExpandedHeight so expanding never shifts the input bar.
func ReservedRelativePosition(display mygo.Display) (int, int, bool) {
	work, ok := usableWorkRect(display)
	if !ok {
		return 0, 0, false
	}
	x := (work.Width - Width) / 2
	y := (work.Height - ExpandedHeight) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	return x, y, true
}

// ReservedPosition computes the absolute DIP screen coordinates for the launcher on display.
func ReservedPosition(display mygo.Display) (int, int, bool) {
	work, ok := usableWorkRect(display)
	if !ok {
		return 0, 0, false
	}
	rx, ry, ok := ReservedRelativePosition(display)
	if !ok {
		return 0, 0, false
	}
	return work.X + rx, work.Y + ry, true
}

func ApplyPlacement(window *mygo.Window, fallback mygo.Display) {
	if window == nil || window.IsDestroyed() {
		return
	}
	if mygo.App.IsReady() {
		bounds := window.Bounds()
		if bounds.Width > 0 && bounds.Height > 0 {
			if current := mygo.Screen.DisplayMatching(bounds); current.Bounds.Width > 0 && current.Bounds.Height > 0 {
				if x, y, ok := ReservedPosition(current); ok {
					window.SetPosition(x, y)
					return
				}
			}
		}
	}
	if x, y, ok := ReservedPosition(fallback); ok {
		window.SetPosition(x, y)
		return
	}
	window.Center()
}

func ApplyCollapsed(window *mygo.Window, fallback mygo.Display) {
	if window == nil || window.IsDestroyed() {
		return
	}
	window.SetSize(Width, CollapsedHeight)
	ApplyPlacement(window, fallback)
}
