//go:build windows

package toolwindows

import (
	"unsafe"

	"github.com/egoist/mygo"
)

var procGetCursorPosToolWindows = user32ToolWindows.NewProc("GetCursorPos")

func networkMiniCursorPoint() (mygo.Point, bool) {
	var pt networkMiniTaskbarWatchPoint
	ret, _, _ := procGetCursorPosToolWindows.Call(uintptr(unsafe.Pointer(&pt)))
	return mygo.Point{X: int(pt.X), Y: int(pt.Y)}, ret != 0
}
