//go:build windows

package pinned

import (
	"sync/atomic"
	"unsafe"

	"fancun/internal/pinnedimage"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

var (
	pinUser32 = windows.NewLazySystemDLL("user32.dll")
	pinDwmapi = windows.NewLazySystemDLL("dwmapi.dll")
	pinShcore = windows.NewLazySystemDLL("shcore.dll")

	procGetWindowRect    = pinUser32.NewProc("GetWindowRect")
	procSetWindowPos     = pinUser32.NewProc("SetWindowPos")
	procGetDpiForWindow  = pinUser32.NewProc("GetDpiForWindow")
	procGetCursorPos     = pinUser32.NewProc("GetCursorPos")
	procMonitorFromPoint = pinUser32.NewProc("MonitorFromPoint")
	procGetMonitorInfoW  = pinUser32.NewProc("GetMonitorInfoW")
	procDwmSetWindowAttr = pinDwmapi.NewProc("DwmSetWindowAttribute")
	procGetDpiForMonitor = pinShcore.NewProc("GetDpiForMonitor")
)

const (
	swpNoSize     = 0x0001
	swpNoMove     = 0x0002
	swpNoActivate = 0x0010

	hwndTopMost   = ^uintptr(0) // (HWND)-1
	hwndNoTopMost = ^uintptr(1) // (HWND)-2

	monitorDefaultToNearest = 0x00000002
	mdtEffectiveDPI         = 0

	dwmwaNCRenderingPolicy      = 2
	dwmncrpDisabled             = 1
	dwmwaWindowCornerPreference = 33
	dwmwcpDoNotRound            = 1
	dwmwaBorderColor            = 34
	dwmwaColorNone              = 0xFFFFFFFE
)

type winPoint struct {
	X int32
	Y int32
}

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type winMonitorInfo struct {
	CbSize    uint32
	RcMonitor winRect
	RcWork    winRect
	DwFlags   uint32
}

// detectMonitorMetrics queries the exact monitor DPI and physical work area for pin placement.
// Falls back to cross-platform mygo.Screen.Displays() when Win32 monitor lookup is unavailable.
func detectMonitorMetrics(pin pinnedimage.PinnedImage) monitorMetrics {
	if m, ok := detectMonitorMetricsFromDisplays(pin); ok && !pin.PhysicalPositioned {
		return m
	}

	fallback := monitorMetrics{
		Scale:   1.0,
		Monitor: physRect{Width: 1920, Height: 1080},
		Work:    physRect{Width: 1920, Height: 1080},
	}

	var pt winPoint
	if pin.PhysicalPositioned {
		pt = winPoint{X: int32(pin.PhysicalX), Y: int32(pin.PhysicalY)}
	} else {
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	}

	packed := uintptr(uint32(pt.X)) | (uintptr(uint32(pt.Y)) << 32)
	hMon, _, _ := procMonitorFromPoint.Call(packed, monitorDefaultToNearest)
	if hMon == 0 {
		if m, ok := detectMonitorMetricsFromDisplays(pin); ok {
			return m
		}
		return fallback
	}

	var info winMonitorInfo
	info.CbSize = uint32(unsafe.Sizeof(info))
	if r, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&info))); r != 0 {
		fallback.Monitor = physRect{
			X:      int(info.RcMonitor.Left),
			Y:      int(info.RcMonitor.Top),
			Width:  int(info.RcMonitor.Right - info.RcMonitor.Left),
			Height: int(info.RcMonitor.Bottom - info.RcMonitor.Top),
		}
		fallback.Work = physRect{
			X:      int(info.RcWork.Left),
			Y:      int(info.RcWork.Top),
			Width:  int(info.RcWork.Right - info.RcWork.Left),
			Height: int(info.RcWork.Bottom - info.RcWork.Top),
		}
	}

	var dpiX, dpiY uint32
	if hr, _, _ := procGetDpiForMonitor.Call(hMon, mdtEffectiveDPI, uintptr(unsafe.Pointer(&dpiX)), uintptr(unsafe.Pointer(&dpiY))); hr == 0 && dpiX > 0 {
		fallback.Scale = float64(dpiX) / 96.0
	}
	return fallback
}

// winPinHost is a minimal Windows helper for crisp DWM borderless corners and exact
// physical-pixel placement (0px sub-pixel drift across mixed-DPI monitors).
// All pointer, drag, double-click, scroll, pinch, shortcut, and context-menu handling
// now runs natively cross-platform through mygo 1.0 UI APIs!
type winPinHost struct {
	hwnd     atomic.Uintptr
	win      *mygo.Window
	ctrl     *controller
	detached atomic.Bool
}

func attachNativeHost(win *mygo.Window, ctrl *controller) nativeHost {
	if win == nil || ctrl == nil {
		return nil
	}
	h := &winPinHost{
		win:  win,
		ctrl: ctrl,
	}
	setup := func() {
		if ctrl.closed.Load() || h.detached.Load() || win.IsDestroyed() {
			return
		}
		hwnd := win.NativeHandle()
		if hwnd == 0 {
			return
		}
		if h.hwnd.CompareAndSwap(0, hwnd) {
			applyBorderlessDWM(hwnd)
			if sc := h.CurrentScale(); sc > 0 {
				ctrl.mu.Lock()
				ctrl.scale = sc
				ctrl.mu.Unlock()
			}
			ctrl.placeInitialNativeWindow()
		}
	}
	mygo.RunOnMain(setup)
	if h.hwnd.Load() == 0 {
		win.Update(setup)
	}
	return h
}

func applyBorderlessDWM(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	ncPolicy := uint32(dwmncrpDisabled)
	procDwmSetWindowAttr.Call(hwnd, dwmwaNCRenderingPolicy, uintptr(unsafe.Pointer(&ncPolicy)), unsafe.Sizeof(ncPolicy))

	cornerPref := uint32(dwmwcpDoNotRound)
	procDwmSetWindowAttr.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&cornerPref)), unsafe.Sizeof(cornerPref))

	borderNone := uint32(dwmwaColorNone)
	procDwmSetWindowAttr.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&borderNone)), unsafe.Sizeof(borderNone))
}

func (h *winPinHost) Detach() {
	if !h.detached.CompareAndSwap(false, true) {
		return
	}
	h.hwnd.Store(0)
}

func (h *winPinHost) PlacePhysical(contentX, contentY, contentW, contentH, padPhys int, alwaysOnTop bool) {
	mygo.RunOnMain(func() {
		hwnd := h.hwnd.Load()
		if h.detached.Load() || hwnd == 0 {
			return
		}
		winX := contentX - padPhys
		winY := contentY - padPhys
		winW := max(1, contentW) + padPhys*2
		winH := max(1, contentH) + padPhys*2

		zOrder := hwndNoTopMost
		if alwaysOnTop {
			zOrder = hwndTopMost
		}

		procSetWindowPos.Call(
			hwnd,
			zOrder,
			uintptr(int32(winX)),
			uintptr(int32(winY)),
			uintptr(int32(winW)),
			uintptr(int32(winH)),
			swpNoActivate,
		)
	})
}

func (h *winPinHost) SyncAlwaysOnTop(onTop bool) {
	mygo.RunOnMain(func() {
		hwnd := h.hwnd.Load()
		if h.detached.Load() || hwnd == 0 {
			return
		}
		zOrder := hwndNoTopMost
		if onTop {
			zOrder = hwndTopMost
		}
		procSetWindowPos.Call(
			hwnd,
			zOrder,
			0, 0, 0, 0,
			swpNoMove|swpNoSize|swpNoActivate,
		)
	})
}

func (h *winPinHost) CurrentWindowRect() (physRect, bool) {
	hwnd := h.hwnd.Load()
	if h.detached.Load() || hwnd == 0 {
		return physRect{}, false
	}
	var rc winRect
	if r, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc))); r == 0 {
		return physRect{}, false
	}
	return physRect{
		X:      int(rc.Left),
		Y:      int(rc.Top),
		Width:  int(rc.Right - rc.Left),
		Height: int(rc.Bottom - rc.Top),
	}, true
}

func (h *winPinHost) CurrentScale() float64 {
	hwnd := h.hwnd.Load()
	if hwnd == 0 {
		return 1.0
	}
	dpi, _, _ := procGetDpiForWindow.Call(hwnd)
	if dpi == 0 {
		return 1.0
	}
	return float64(dpi) / 96.0
}
