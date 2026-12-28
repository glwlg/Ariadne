//go:build windows

package toolwindows

import "github.com/egoist/mygo"

var (
	procIsChildToolWindows             = user32ToolWindows.NewProc("IsChild")
	procGetAncestorToolWindows         = user32ToolWindows.NewProc("GetAncestor")
	procGetForegroundWindowToolWindows = user32ToolWindows.NewProc("GetForegroundWindow")
	procIsWindowToolWindows            = user32ToolWindows.NewProc("IsWindow")
	procSetForegroundWindowToolWindows = user32ToolWindows.NewProc("SetForegroundWindow")
)

const gaRootOwner = 3

func windowHWND(window *mygo.Window) uintptr {
	if window == nil || window.IsDestroyed() {
		return 0
	}
	return window.NativeHandle()
}

func captureForegroundWindowHWND() uintptr {
	hwnd, _, _ := procGetForegroundWindowToolWindows.Call()
	return hwnd
}

func isValidWindowHWND(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	ret, _, _ := procIsWindowToolWindows.Call(hwnd)
	return ret != 0
}

func restoreForegroundWindowHWND(hwnd uintptr) {
	if isValidWindowHWND(hwnd) {
		procSetForegroundWindowToolWindows.Call(hwnd)
	}
}

func isLauncherOrChildForeground(window *mygo.Window) bool {
	hwnd := windowHWND(window)
	if hwnd == 0 {
		return false
	}
	fg := captureForegroundWindowHWND()
	if fg == 0 {
		return false
	}
	if fg == hwnd {
		return true
	}
	if child, _, _ := procIsChildToolWindows.Call(hwnd, fg); child != 0 {
		return true
	}
	if rootOwner, _, _ := procGetAncestorToolWindows.Call(fg, gaRootOwner); rootOwner == hwnd {
		return true
	}
	return false
}
