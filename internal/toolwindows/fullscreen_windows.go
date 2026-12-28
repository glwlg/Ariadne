//go:build windows

package toolwindows

import "unsafe"

var (
	procGetDesktopWindowToolWindows = user32ToolWindows.NewProc("GetDesktopWindow")
	procGetShellWindowToolWindows   = user32ToolWindows.NewProc("GetShellWindow")
	procGetWindowRectToolWindows    = user32ToolWindows.NewProc("GetWindowRect")
	procMonitorFromWindowToolWin    = user32ToolWindows.NewProc("MonitorFromWindow")
	procGetMonitorInfoWToolWindows  = user32ToolWindows.NewProc("GetMonitorInfoW")
)

const monitorDefaultToNearest = 2

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type winMonitorInfo struct {
	Size    uint32
	Monitor winRect
	Work    winRect
	Flags   uint32
}

func defaultFullscreenDetector() (bool, error) {
	hwnd, _, _ := procGetForegroundWindowToolWindows.Call()
	desktop, _, _ := procGetDesktopWindowToolWindows.Call()
	shell, _, _ := procGetShellWindowToolWindows.Call()
	if hwnd == 0 || hwnd == desktop || hwnd == shell {
		return false, nil
	}
	var wndRect winRect
	if ret, _, _ := procGetWindowRectToolWindows.Call(hwnd, uintptr(unsafe.Pointer(&wndRect))); ret == 0 {
		return false, nil
	}
	mon, _, _ := procMonitorFromWindowToolWin.Call(hwnd, monitorDefaultToNearest)
	if mon == 0 {
		return false, nil
	}
	info := winMonitorInfo{Size: uint32(unsafe.Sizeof(winMonitorInfo{}))}
	if ret, _, _ := procGetMonitorInfoWToolWindows.Call(mon, uintptr(unsafe.Pointer(&info))); ret == 0 {
		return false, nil
	}
	return wndRect.Left <= info.Monitor.Left &&
		wndRect.Top <= info.Monitor.Top &&
		wndRect.Right >= info.Monitor.Right &&
		wndRect.Bottom >= info.Monitor.Bottom, nil
}
