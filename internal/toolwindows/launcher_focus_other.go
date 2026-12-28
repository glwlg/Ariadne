//go:build !windows

package toolwindows

import "github.com/egoist/mygo"

func windowHWND(window *mygo.Window) uintptr { return 0 }

func captureForegroundWindowHWND() uintptr { return 0 }

func isValidWindowHWND(hwnd uintptr) bool { return false }

func restoreForegroundWindowHWND(hwnd uintptr) {}

func isLauncherOrChildForeground(window *mygo.Window) bool { return false }
