//go:build windows

package pinned

import (
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"fancun/internal/pinnedimage"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

var (
	pinUser32   = windows.NewLazySystemDLL("user32.dll")
	pinComctl32 = windows.NewLazySystemDLL("comctl32.dll")
	pinDwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
	pinShcore   = windows.NewLazySystemDLL("shcore.dll")

	procSetWindowSubclass    = pinComctl32.NewProc("SetWindowSubclass")
	procRemoveWindowSubclass = pinComctl32.NewProc("RemoveWindowSubclass")
	procDefSubclassProc      = pinComctl32.NewProc("DefSubclassProc")

	procGetWindowRect       = pinUser32.NewProc("GetWindowRect")
	procGetClientRect       = pinUser32.NewProc("GetClientRect")
	procFindWindowExW       = pinUser32.NewProc("FindWindowExW")
	procGetWindow           = pinUser32.NewProc("GetWindow")
	procSetWindowPos        = pinUser32.NewProc("SetWindowPos")
	procGetDpiForWindow     = pinUser32.NewProc("GetDpiForWindow")
	procGetCursorPos        = pinUser32.NewProc("GetCursorPos")
	procMonitorFromPoint    = pinUser32.NewProc("MonitorFromPoint")
	procGetMonitorInfoW     = pinUser32.NewProc("GetMonitorInfoW")
	procSetFocus            = pinUser32.NewProc("SetFocus")
	procSetForegroundWindow = pinUser32.NewProc("SetForegroundWindow")
	procSetCapture          = pinUser32.NewProc("SetCapture")
	procReleaseCapture      = pinUser32.NewProc("ReleaseCapture")
	procLoadCursorW         = pinUser32.NewProc("LoadCursorW")
	procSetCursor           = pinUser32.NewProc("SetCursor")
	procPostMessageW        = pinUser32.NewProc("PostMessageW")
	procGetDoubleClickTime  = pinUser32.NewProc("GetDoubleClickTime")
	procGetSystemMetrics    = pinUser32.NewProc("GetSystemMetrics")
	procGetKeyState         = pinUser32.NewProc("GetKeyState")
	procCreatePopupMenu     = pinUser32.NewProc("CreatePopupMenu")
	procAppendMenuW         = pinUser32.NewProc("AppendMenuW")
	procTrackPopupMenuEx    = pinUser32.NewProc("TrackPopupMenuEx")
	procDestroyMenu         = pinUser32.NewProc("DestroyMenu")
	procDwmSetWindowAttr    = pinDwmapi.NewProc("DwmSetWindowAttribute")
	procGetDpiForMonitor    = pinShcore.NewProc("GetDpiForMonitor")

	pinSubclassCallback uintptr
	pinHosts            sync.Map // hwnd(uintptr) -> *winPinHost
)

func init() {
	pinSubclassCallback = windows.NewCallback(pinSubclassProc)
}

const (
	pinSubclassID        = 0x4643504E // "FCPN" (top-level frame HWND)
	pinSurfaceSubclassID = 0x46435053 // "FCPS" (child MyGoSurface HWND)

	gwChild = 5

	wmNull           = 0x0000
	wmCancelMode     = 0x001F
	wmSetCursor      = 0x0020
	wmContextMenu    = 0x007B
	wmNCDestroy      = 0x0082
	wmNCHitTest      = 0x0084
	wmKeyDown        = 0x0100
	wmMouseMove      = 0x0200
	wmLButtonDown    = 0x0201
	wmLButtonUp      = 0x0202
	wmLButtonDblClk  = 0x0203
	wmRButtonDown    = 0x0204
	wmRButtonUp      = 0x0205
	wmMouseWheel     = 0x020A
	wmCaptureChanged = 0x0215

	htClient   = 1
	idcIBeam   = 32513
	idcSizeAll = 32646

	dragThresholdPx = 3

	mkControl = 0x0008

	vkEscape  = 0x1B
	vkControl = 0x11
	vk0       = 0x30
	vkA       = 0x41
	vkC       = 0x43
	vkOemPlus = 0xBB
	vkOemMin  = 0xBD
	vkAdd     = 0x6B
	vkSub     = 0x6D

	smCXDoubleClk = 36
	smCYDoubleClk = 37

	swpNoSize     = 0x0001
	swpNoMove     = 0x0002
	swpNoZOrder   = 0x0004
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

	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfDisabled  = 0x00000002
	mfChecked   = 0x00000008
	mfPopup     = 0x00000010
	mfSeparator = 0x00000800

	tpmLeftAlign   = 0x0000
	tpmTopAlign    = 0x0000
	tpmRightButton = 0x0002
	tpmReturnCmd   = 0x0100
)

const (
	cmdCopySource = 1001 + iota
	cmdCopyOCRSelection
	cmdRunOCR
	cmdToggleOCROverlay
	cmdSelectAllOCR
	cmdCopyOCRText
	cmdToggleOCRDrawer
	cmdZoomIn
	cmdZoomOut
	cmdZoomReset
	cmdFitScrollWidth
	cmdOpacity100
	cmdOpacity85
	cmdOpacity70
	cmdOpacity50
	cmdOpacity30
	cmdToggleShadow
	cmdToggleTopMost
	cmdClosePin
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

func detectMonitorMetrics(pin pinnedimage.PinnedImage) monitorMetrics {
	fallback := monitorMetrics{
		Scale:   1.0,
		Monitor: physRect{Width: 1920, Height: 1080},
		Work:    physRect{Width: 1920, Height: 1080},
	}

	var pt winPoint
	switch {
	case pin.PhysicalPositioned:
		pt = winPoint{X: int32(pin.PhysicalX), Y: int32(pin.PhysicalY)}
	default:
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	}

	packed := uintptr(uint32(pt.X)) | (uintptr(uint32(pt.Y)) << 32)
	hMon, _, _ := procMonitorFromPoint.Call(packed, monitorDefaultToNearest)
	if hMon == 0 {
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

type winPinHost struct {
	hwnd        atomic.Uintptr
	surfaceHwnd atomic.Uintptr
	win         *mygo.Window
	ctrl        *controller
	detached    atomic.Bool

	menuOpen atomic.Bool

	// Accessed only on the Win32 UI thread inside pinSubclassProc.
	dragging        bool
	dragMoved       bool
	dragStartCursor winPoint
	dragStartWin    physRect
	selectingOCR    bool
	ocrDragMoved    bool
	ocrDragStart    winPoint
	lastClickAt     time.Time
	lastClickPos    winPoint
	clickCount      int
	lastClickOnOCR  bool
}

func findSurfaceChild(parentHwnd uintptr) uintptr {
	if parentHwnd == 0 {
		return 0
	}
	if cls, err := windows.UTF16PtrFromString("MyGoSurface"); err == nil {
		if child, _, _ := procFindWindowExW.Call(parentHwnd, 0, uintptr(unsafe.Pointer(cls)), 0); child != 0 {
			return child
		}
	}
	child, _, _ := procGetWindow.Call(parentHwnd, gwChild)
	return child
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
			pinHosts.Store(hwnd, h)
			applyBorderlessDWM(hwnd)
			procSetWindowSubclass.Call(hwnd, pinSubclassCallback, pinSubclassID, 0)
			if s := h.CurrentScale(); s > 0 {
				ctrl.mu.Lock()
				ctrl.scale = s
				ctrl.mu.Unlock()
			}
			ctrl.placeInitialNativeWindow()
		}
		if h.surfaceHwnd.Load() == 0 {
			if surf := findSurfaceChild(hwnd); surf != 0 && surf != hwnd {
				if h.surfaceHwnd.CompareAndSwap(0, surf) {
					pinHosts.Store(surf, h)
					procSetWindowSubclass.Call(surf, pinSubclassCallback, pinSurfaceSubclassID, 0)
				}
			}
		}
	}
	mygo.RunOnMain(setup)
	if h.hwnd.Load() == 0 || h.surfaceHwnd.Load() == 0 {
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

func (h *winPinHost) closeAsync() {
	if h.win != nil && !h.win.IsDestroyed() {
		h.win.Update(func() {
			h.ctrl.closePin()
		})
		return
	}
	go mygo.RunOnMain(func() {
		h.ctrl.closePin()
	})
}

func (h *winPinHost) Detach() {
	if !h.detached.CompareAndSwap(false, true) {
		return
	}
	surf := h.surfaceHwnd.Swap(0)
	hwnd := h.hwnd.Swap(0)
	if surf != 0 {
		pinHosts.Delete(surf)
	}
	if hwnd != 0 {
		pinHosts.Delete(hwnd)
	}
	if surf == 0 && hwnd == 0 {
		return
	}
	mygo.RunOnMain(func() {
		if surf != 0 {
			procRemoveWindowSubclass.Call(surf, pinSubclassCallback, pinSurfaceSubclassID)
		}
		if hwnd != 0 {
			procRemoveWindowSubclass.Call(hwnd, pinSubclassCallback, pinSubclassID)
		}
	})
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

func pinSubclassProc(hwnd uintptr, msg uint32, wParam, lParam, uIdSubclass, dwRefData uintptr) uintptr {
	if msg == wmNCDestroy {
		if raw, ok := pinHosts.LoadAndDelete(hwnd); ok {
			if host, ok := raw.(*winPinHost); ok {
				if uIdSubclass == pinSubclassID {
					host.detached.Store(true)
					host.hwnd.CompareAndSwap(hwnd, 0)
				} else {
					host.surfaceHwnd.CompareAndSwap(hwnd, 0)
				}
			}
		}
		procRemoveWindowSubclass.Call(hwnd, pinSubclassCallback, uIdSubclass)
		ret, _, _ := procDefSubclassProc.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}

	raw, ok := pinHosts.Load(hwnd)
	if !ok {
		ret, _, _ := procDefSubclassProc.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
	h := raw.(*winPinHost)
	if h.detached.Load() || h.ctrl == nil || h.ctrl.closed.Load() {
		ret, _, _ := procDefSubclassProc.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}

	switch msg {
	case wmNCHitTest:
		return htClient

	case wmLButtonDblClk, wmLButtonDown:
		cx := int(int16(lParam & 0xFFFF))
		cy := int(int16((lParam >> 16) & 0xFFFF))
		clientW, clientH := clientSize(hwnd)
		if h.ctrl.isInsideOCRDrawer(cy, clientH) {
			h.ctrl.clearOCRSelection()
			if parentHwnd := h.hwnd.Load(); parentHwnd != 0 {
				procSetForegroundWindow.Call(parentHwnd)
			}
			break
		}
		if h.ctrl.isInsideScrollbar(cx, clientW) {
			break
		}
		if h.handleLeftDown(hwnd, cx, cy, clientW, clientH) {
			return 0
		}

	case wmMouseMove:
		if h.selectingOCR {
			var cursor winPoint
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&cursor)))
			if !h.ocrDragMoved && (absInt32(cursor.X-h.ocrDragStart.X) >= 2 || absInt32(cursor.Y-h.ocrDragStart.Y) >= 2) {
				h.ocrDragMoved = true
				h.lastClickAt = time.Time{}
				h.clickCount = 0
			}
			if h.ocrDragMoved {
				cx := int(int16(lParam & 0xFFFF))
				cy := int(int16((lParam >> 16) & 0xFFFF))
				clientW, clientH := clientSize(hwnd)
				h.ctrl.updateOCRSelect(cx, cy, clientW, clientH)
			}
			if cur, _, _ := procLoadCursorW.Call(0, idcIBeam); cur != 0 {
				procSetCursor.Call(cur)
			}
			return 0
		}
		if h.dragging {
			h.updateDrag()
			return 0
		}
		cx := int(int16(lParam & 0xFFFF))
		cy := int(int16((lParam >> 16) & 0xFFFF))
		clientW, clientH := clientSize(hwnd)
		if h.ctrl.isInsideOCRDrawer(cy, clientH) || h.ctrl.isInsideScrollbar(cx, clientW) {
			h.ctrl.clearOCRHover()
		} else if h.ctrl.ocrHoverAt(cx, cy, clientW, clientH) {
			if cur, _, _ := procLoadCursorW.Call(0, idcIBeam); cur != 0 {
				procSetCursor.Call(cur)
			}
		}

	case wmLButtonUp:
		if h.selectingOCR {
			h.finishOCRSelect(true)
			return 0
		}
		if h.dragging {
			h.finishDrag(true)
			return 0
		}

	case wmCaptureChanged, wmCancelMode:
		if h.selectingOCR {
			h.finishOCRSelect(false)
		}
		if h.dragging {
			h.finishDrag(false)
		}

	case wmSetCursor:
		if h.dragging && h.dragMoved {
			if cur, _, _ := procLoadCursorW.Call(0, idcSizeAll); cur != 0 {
				procSetCursor.Call(cur)
				return 1
			}
		}
		if h.selectingOCR || h.ctrl.isHoveringOCRLine() {
			if cur, _, _ := procLoadCursorW.Call(0, idcIBeam); cur != 0 {
				procSetCursor.Call(cur)
				return 1
			}
		}

	case wmRButtonDown:
		cy := int(int16((lParam >> 16) & 0xFFFF))
		_, clientH := clientSize(hwnd)
		if h.ctrl.isInsideOCRDrawer(cy, clientH) {
			break
		}
		if h.selectingOCR {
			h.finishOCRSelect(true)
		}
		if h.dragging {
			h.finishDrag(true)
		}
		procSetFocus.Call(hwnd)
		return 0

	case wmRButtonUp:
		cy := int(int16((lParam >> 16) & 0xFFFF))
		_, clientH := clientSize(hwnd)
		if h.ctrl.isInsideOCRDrawer(cy, clientH) {
			break
		}
		h.showContextMenu()
		return 0

	case wmContextMenu:
		if lParam == ^uintptr(0) {
			h.showContextMenu()
			return 0
		}
		if rect, ok := h.CurrentWindowRect(); ok {
			screenY := int(int16((lParam >> 16) & 0xFFFF))
			if !h.ctrl.isInsideOCRDrawer(screenY-rect.Y, rect.Height) {
				// Already handled on WM_RBUTTONUP; swallow to avoid duplicate menus.
				return 0
			}
		}

	case wmMouseWheel:
		delta := int(int16((wParam >> 16) & 0xFFFF))
		keys := uint16(wParam & 0xFFFF)
		ctrlDown := (keys & mkControl) != 0
		screenX := int(int16(lParam & 0xFFFF))
		screenY := int(int16((lParam >> 16) & 0xFFFF))

		if rect, ok := h.CurrentWindowRect(); ok {
			relY := screenY - rect.Y
			if h.ctrl.isInsideOCRDrawer(relY, rect.Height) {
				break
			}
		}

		if h.ctrl.scrollable && !ctrlDown {
			// Let MyGo ScrollBoth scroll vertically on long images.
			break
		}
		if !h.ctrl.scrollable && ctrlDown {
			if delta > 0 {
				h.ctrl.adjustOpacity(opacityStep)
			} else if delta < 0 {
				h.ctrl.adjustOpacity(-opacityStep)
			}
			return 0
		}
		if delta != 0 {
			factor := wheelZoomFactor
			if delta < 0 {
				factor = 1.0 / wheelZoomFactor
			}
			anchor := [2]int{screenX, screenY}
			h.ctrl.zoomByFactor(factor, &anchor)
			return 0
		}

	case wmKeyDown:
		if wParam == vkEscape {
			if h.selectingOCR {
				h.finishOCRSelect(true)
			}
			if h.dragging {
				h.finishDrag(true)
			}
		}
		if h.handleKeyDown(wParam) {
			return 0
		}
	}

	ret, _, _ := procDefSubclassProc.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func (h *winPinHost) handleLeftDown(targetHwnd uintptr, cx, cy, clientW, clientH int) bool {
	if h.selectingOCR {
		h.finishOCRSelect(true)
	}
	if h.dragging {
		h.finishDrag(true)
	}

	var cursor winPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&cursor)))
	now := time.Now()

	dblMs, _, _ := procGetDoubleClickTime.Call()
	if dblMs == 0 {
		dblMs = 500
	}
	cxDbl, _, _ := procGetSystemMetrics.Call(smCXDoubleClk)
	cyDbl, _, _ := procGetSystemMetrics.Call(smCYDoubleClk)
	if cxDbl < 4 {
		cxDbl = 4
	}
	if cyDbl < 4 {
		cyDbl = 4
	}

	onOCR := h.ctrl.isPointOnOCRLine(cx, cy, clientW, clientH)
	withinDbl := !h.lastClickAt.IsZero() &&
		onOCR == h.lastClickOnOCR &&
		now.Sub(h.lastClickAt) <= time.Duration(dblMs)*time.Millisecond &&
		absInt32(cursor.X-h.lastClickPos.X) <= int32(cxDbl) &&
		absInt32(cursor.Y-h.lastClickPos.Y) <= int32(cyDbl)
	if withinDbl {
		h.clickCount++
	} else {
		h.clickCount = 1
	}
	h.lastClickAt = now
	h.lastClickPos = cursor
	h.lastClickOnOCR = onOCR

	if onOCR {
		if parentHwnd := h.hwnd.Load(); parentHwnd != 0 {
			procSetForegroundWindow.Call(parentHwnd)
		}
		procSetFocus.Call(targetHwnd)
		switch {
		case h.clickCount == 2:
			h.ctrl.selectOCRLineAt(cx, cy, clientW, clientH)
			return true
		case h.clickCount >= 3:
			h.lastClickAt = time.Time{}
			h.clickCount = 0
			h.ctrl.selectAllOCR()
			return true
		default:
			if h.ctrl.beginOCRSelect(cx, cy, clientW, clientH) {
				procSetCapture.Call(targetHwnd)
				h.selectingOCR = true
				h.ocrDragMoved = false
				h.ocrDragStart = cursor
				if cur, _, _ := procLoadCursorW.Call(0, idcIBeam); cur != 0 {
					procSetCursor.Call(cur)
				}
				return true
			}
		}
	}

	if h.clickCount >= 2 {
		h.lastClickAt = time.Time{}
		h.clickCount = 0
		h.closeAsync()
		return true
	}

	h.ctrl.clearOCRSelection()

	winRect, ok := h.CurrentWindowRect()
	if !ok {
		return false
	}

	if parentHwnd := h.hwnd.Load(); parentHwnd != 0 {
		procSetForegroundWindow.Call(parentHwnd)
	}
	procSetFocus.Call(targetHwnd)
	procSetCapture.Call(targetHwnd)
	h.dragging = true
	h.dragMoved = false
	h.dragStartCursor = cursor
	h.dragStartWin = winRect
	return true
}

func (h *winPinHost) finishOCRSelect(releaseCapture bool) {
	if !h.selectingOCR {
		return
	}
	moved := h.ocrDragMoved
	h.selectingOCR = false
	h.ocrDragMoved = false
	if releaseCapture {
		procReleaseCapture.Call()
	}
	if moved {
		h.lastClickAt = time.Time{}
		h.clickCount = 0
	}
}

func (h *winPinHost) updateDrag() {
	if !h.dragging {
		return
	}
	parentHwnd := h.hwnd.Load()
	if parentHwnd == 0 {
		return
	}
	var cursor winPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&cursor)))
	dx := cursor.X - h.dragStartCursor.X
	dy := cursor.Y - h.dragStartCursor.Y
	if !h.dragMoved {
		if absInt32(dx) < dragThresholdPx && absInt32(dy) < dragThresholdPx {
			return
		}
		h.dragMoved = true
		// Clear click history so finishing a drag never triggers a double-click close.
		h.lastClickAt = time.Time{}
		h.clickCount = 0
		if cur, _, _ := procLoadCursorW.Call(0, idcSizeAll); cur != 0 {
			procSetCursor.Call(cur)
		}
	}
	newX := h.dragStartWin.X + int(dx)
	newY := h.dragStartWin.Y + int(dy)
	procSetWindowPos.Call(
		parentHwnd,
		0,
		uintptr(int32(newX)),
		uintptr(int32(newY)),
		0,
		0,
		swpNoSize|swpNoZOrder|swpNoActivate,
	)
}

func (h *winPinHost) finishDrag(releaseCapture bool) {
	if !h.dragging {
		return
	}
	moved := h.dragMoved
	h.dragging = false
	h.dragMoved = false
	if releaseCapture {
		procReleaseCapture.Call()
	}
	if moved {
		h.lastClickAt = time.Time{}
		h.clickCount = 0
		if afterRect, ok := h.CurrentWindowRect(); ok {
			h.ctrl.syncMovedPosition(afterRect)
		}
	}
}

func (h *winPinHost) handleKeyDown(vk uintptr) bool {
	if vk == vkEscape {
		if h.ctrl.handleEscapeShortcut() {
			return true
		}
		h.closeAsync()
		return true
	}
	ctrlState, _, _ := procGetKeyState.Call(vkControl)
	ctrlDown := (uint16(ctrlState) & 0x8000) != 0
	if !ctrlDown {
		return false
	}
	switch vk {
	case vkC:
		if h.ctrl.isOCRDrawerOpen() && !h.ctrl.hasOCRSelection() {
			return false
		}
		h.ctrl.handleCopyShortcut()
		return true
	case vkA:
		if h.ctrl.isOCRDrawerOpen() && !h.ctrl.hasOCRSelection() {
			return false
		}
		return h.ctrl.selectAllOCR()
	case vk0:
		h.ctrl.resetZoom()
		return true
	case vkOemPlus, vkAdd:
		h.ctrl.zoomByFactor(wheelZoomFactor, nil)
		return true
	case vkOemMin, vkSub:
		h.ctrl.zoomByFactor(1.0/wheelZoomFactor, nil)
		return true
	}
	return false
}

func (h *winPinHost) showContextMenu() {
	if !h.menuOpen.CompareAndSwap(false, true) {
		return
	}
	defer h.menuOpen.Store(false)

	state := h.ctrl.menuState()
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	if state.HasOCRSelection {
		appendMenuItem(hMenu, mfString, cmdCopyOCRSelection, "复制选中文字\tCtrl+C")
		appendMenuSeparator(hMenu)
	}

	appendMenuItem(hMenu, mfString, cmdCopySource, state.CopyLabel)

	ocrFlags := uintptr(mfString)
	ocrLabel := "OCR 文字识别"
	if state.OCRRunning {
		ocrLabel = "OCR 识别中..."
		ocrFlags |= mfGrayed | mfDisabled
	} else if !state.CanOCR {
		ocrFlags |= mfGrayed | mfDisabled
	}
	appendMenuItem(hMenu, ocrFlags, cmdRunOCR, ocrLabel)

	if state.HasOCRLines {
		overlayFlags := uintptr(mfString)
		if state.OCROverlayActive {
			overlayFlags |= mfChecked
		}
		appendMenuItem(hMenu, overlayFlags, cmdToggleOCROverlay, "图上划选文字")
		appendMenuItem(hMenu, mfString, cmdSelectAllOCR, "全选 OCR 文字\tCtrl+A")
	}

	copyOCRFlags := uintptr(mfString)
	if !state.HasOCRText {
		copyOCRFlags |= mfGrayed | mfDisabled
	}
	appendMenuItem(hMenu, copyOCRFlags, cmdCopyOCRText, "复制 OCR 全文")

	if state.HasOCRText {
		drawerLabel := "查看 OCR 文本"
		drawerFlags := uintptr(mfString)
		if state.OCRDrawerOpen {
			drawerLabel = "隐藏 OCR 文本"
			drawerFlags |= mfChecked
		}
		appendMenuItem(hMenu, drawerFlags, cmdToggleOCRDrawer, drawerLabel)
	}

	appendMenuSeparator(hMenu)

	zoomInFlags := uintptr(mfString)
	if state.Zoom >= maxZoom-0.001 {
		zoomInFlags |= mfGrayed | mfDisabled
	}
	appendMenuItem(hMenu, zoomInFlags, cmdZoomIn, "放大")

	zoomOutFlags := uintptr(mfString)
	if state.Zoom <= minZoom+0.001 {
		zoomOutFlags |= mfGrayed | mfDisabled
	}
	appendMenuItem(hMenu, zoomOutFlags, cmdZoomOut, "缩小")

	zoomResetFlags := uintptr(mfString)
	if math.Abs(state.Zoom-1.0) < 0.001 {
		zoomResetFlags |= mfGrayed | mfDisabled
	}
	appendMenuItem(hMenu, zoomResetFlags, cmdZoomReset, "原始比例 (100%)")

	if state.Scrollable {
		appendMenuItem(hMenu, mfString, cmdFitScrollWidth, "适应窗口宽度")
	}

	hOpacityMenu, _, _ := procCreatePopupMenu.Call()
	if hOpacityMenu != 0 {
		opacityPresets := []struct {
			cmd   uintptr
			val   float64
			label string
		}{
			{cmdOpacity100, 1.00, "100% (不透明)"},
			{cmdOpacity85, 0.85, "85%"},
			{cmdOpacity70, 0.70, "70%"},
			{cmdOpacity50, 0.50, "50%"},
			{cmdOpacity30, 0.30, "30%"},
		}
		for _, preset := range opacityPresets {
			flags := uintptr(mfString)
			if math.Abs(state.Opacity-preset.val) < 0.03 {
				flags |= mfChecked
			}
			appendMenuItem(hOpacityMenu, flags, preset.cmd, preset.label)
		}
		appendMenuSubmenu(hMenu, hOpacityMenu, "透明度")
	}

	shadowLabel := "关闭阴影"
	if !state.ShadowEnabled {
		shadowLabel = "打开阴影"
	}
	appendMenuItem(hMenu, mfString, cmdToggleShadow, shadowLabel)

	topFlags := uintptr(mfString)
	if state.AlwaysOnTop {
		topFlags |= mfChecked
	}
	appendMenuItem(hMenu, topFlags, cmdToggleTopMost, "置顶显示")

	appendMenuSeparator(hMenu)
	appendMenuItem(hMenu, mfString, cmdClosePin, "关闭贴图")

	hwnd := h.hwnd.Load()
	if hwnd == 0 {
		return
	}

	var pt winPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(hwnd)

	cmd, _, _ := procTrackPopupMenuEx.Call(
		hMenu,
		tpmLeftAlign|tpmTopAlign|tpmRightButton|tpmReturnCmd,
		uintptr(pt.X),
		uintptr(pt.Y),
		hwnd,
		0,
	)
	procPostMessageW.Call(hwnd, wmNull, 0, 0)
	h.menuOpen.Store(false)

	if cmd == 0 || h.detached.Load() || h.ctrl == nil || h.ctrl.closed.Load() {
		return
	}

	switch cmd {
	case cmdCopyOCRSelection:
		h.ctrl.copySelectedOCRText()
	case cmdCopySource:
		h.ctrl.copySource()
	case cmdRunOCR:
		h.ctrl.runOCR()
	case cmdToggleOCROverlay:
		h.ctrl.toggleOCROverlay()
	case cmdSelectAllOCR:
		h.ctrl.selectAllOCR()
	case cmdCopyOCRText:
		h.ctrl.copyOCRText()
	case cmdToggleOCRDrawer:
		h.ctrl.setOCRDrawerOpen(!state.OCRDrawerOpen)
	case cmdZoomIn:
		h.ctrl.zoomByFactor(wheelZoomFactor, nil)
	case cmdZoomOut:
		h.ctrl.zoomByFactor(1.0/wheelZoomFactor, nil)
	case cmdZoomReset:
		h.ctrl.resetZoom()
	case cmdFitScrollWidth:
		h.ctrl.fitScrollableWidth()
	case cmdOpacity100:
		h.ctrl.setOpacity(1.00)
	case cmdOpacity85:
		h.ctrl.setOpacity(0.85)
	case cmdOpacity70:
		h.ctrl.setOpacity(0.70)
	case cmdOpacity50:
		h.ctrl.setOpacity(0.50)
	case cmdOpacity30:
		h.ctrl.setOpacity(0.30)
	case cmdToggleShadow:
		h.ctrl.toggleShadow()
	case cmdToggleTopMost:
		h.ctrl.toggleAlwaysOnTop()
	case cmdClosePin:
		h.closeAsync()
	}
}

func appendMenuItem(hMenu, flags, id uintptr, label string) {
	ptr, err := windows.UTF16PtrFromString(label)
	if err != nil {
		return
	}
	procAppendMenuW.Call(hMenu, flags, id, uintptr(unsafe.Pointer(ptr)))
}

func appendMenuSubmenu(hMenu, hSubmenu uintptr, label string) {
	ptr, err := windows.UTF16PtrFromString(label)
	if err != nil {
		return
	}
	procAppendMenuW.Call(hMenu, mfPopup|mfString, hSubmenu, uintptr(unsafe.Pointer(ptr)))
}

func appendMenuSeparator(hMenu uintptr) {
	procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
}

func clientSize(hwnd uintptr) (int, int) {
	var rc winRect
	if r, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc))); r == 0 {
		return 0, 0
	}
	return int(rc.Right - rc.Left), int(rc.Bottom - rc.Top)
}

func absInt32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}
