//go:build !windows

package toolwindows

import "github.com/egoist/mygo"

func networkMiniCursorPoint() (mygo.Point, bool) {
	return mygo.Point{}, false
}
