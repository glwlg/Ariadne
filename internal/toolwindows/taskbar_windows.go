//go:build windows

package toolwindows

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

var (
	user32ToolWindows                  = windows.NewLazySystemDLL("user32.dll")
	kernel32ToolWindows                = windows.NewLazySystemDLL("kernel32.dll")
	procSetWinEventHookToolWindows     = user32ToolWindows.NewProc("SetWinEventHook")
	procUnhookWinEventToolWindows      = user32ToolWindows.NewProc("UnhookWinEvent")
	procGetMessageToolWindows          = user32ToolWindows.NewProc("GetMessageW")
	procTranslateMessageToolWindows    = user32ToolWindows.NewProc("TranslateMessage")
	procDispatchMessageToolWindows     = user32ToolWindows.NewProc("DispatchMessageW")
	procPostThreadMessageToolWindows   = user32ToolWindows.NewProc("PostThreadMessageW")
	procGetCurrentThreadIDToolWindows  = kernel32ToolWindows.NewProc("GetCurrentThreadId")
	procGetWindowLongPtrWToolWindows   = user32ToolWindows.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrWToolWindows   = user32ToolWindows.NewProc("SetWindowLongPtrW")
	procSetWindowPosToolWindows        = user32ToolWindows.NewProc("SetWindowPos")
	procGetClassNameWToolWindows       = user32ToolWindows.NewProc("GetClassNameW")
	procFindWindowWToolWindows         = user32ToolWindows.NewProc("FindWindowW")
	networkMiniTaskbarForegroundHooks  sync.Map
	networkMiniTaskbarForegroundHookCB = windows.NewCallback(networkMiniTaskbarForegroundWinEventProc)
)

const (
	networkMiniEventSystemForeground = 0x0003
	networkMiniWinEventOutOfContext  = 0x0000
	networkMiniWinEventSkipOwnProc   = 0x0002
	networkMiniWMQuit                = 0x0012

	twGwlStyle       = ^uintptr(15) // -16
	twGwlExStyle     = ^uintptr(19) // -20
	twGwlpHwndParent = ^uintptr(7)  // -8

	twHwndTopmost   = ^uintptr(0) // -1
	twHwndNoTopmost = ^uintptr(1) // -2

	twWsVisible          uint = 0x10000000
	twWsPopup            uint = 0x80000000
	twWsCaption          uint = 0x00C00000
	twWsSysMenu          uint = 0x00080000
	twWsThickFrame       uint = 0x00040000
	twWsMinimizeBox      uint = 0x00020000
	twWsMaximizeBox      uint = 0x00010000
	twWsOverlappedWindow uint = 0x00CF0000

	twWsExTopmost    uint = 0x00000008
	twWsExToolWindow uint = 0x00000080
	twWsExAppWindow  uint = 0x00040000
	twWsExNoActivate uint = 0x08000000

	twSwpNoSize        uint = 0x0001
	twSwpNoMove        uint = 0x0002
	twSwpNoActivate    uint = 0x0010
	twSwpFrameChanged  uint = 0x0020
	twSwpShowWindow    uint = 0x0040
	twSwpNoOwnerZOrder uint = 0x0200
)

type networkMiniTaskbarWatchPoint struct {
	X int32
	Y int32
}

type networkMiniTaskbarWatchMessage struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      networkMiniTaskbarWatchPoint
}

func applyNetworkMiniTaskbarOwner(window *mygo.Window) {
	setNetworkMiniTaskbarLayer(window, true)
}

func refreshNetworkMiniTaskbarLayer(window *mygo.Window) {
	setNetworkMiniTaskbarLayer(window, false)
}

func networkMiniTaskbarForegroundActive() bool {
	return isNetworkMiniTaskbarWindow(captureForegroundWindowHWND())
}

func watchNetworkMiniTaskbarForeground(stop <-chan struct{}, onTaskbarForeground func()) error {
	if onTaskbarForeground == nil {
		onTaskbarForeground = func() {}
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	threadID, _, _ := procGetCurrentThreadIDToolWindows.Call()
	hook, _, callErr := procSetWinEventHookToolWindows.Call(
		uintptr(networkMiniEventSystemForeground),
		uintptr(networkMiniEventSystemForeground),
		0,
		networkMiniTaskbarForegroundHookCB,
		0,
		0,
		uintptr(networkMiniWinEventOutOfContext|networkMiniWinEventSkipOwnProc),
	)
	if hook == 0 {
		return fmt.Errorf("set taskbar foreground event hook: %w", callErr)
	}
	networkMiniTaskbarForegroundHooks.Store(hook, onTaskbarForeground)
	done := make(chan struct{})
	go func() {
		select {
		case <-stop:
			procPostThreadMessageToolWindows.Call(threadID, uintptr(networkMiniWMQuit), 0, 0)
		case <-done:
		}
	}()
	defer close(done)
	defer networkMiniTaskbarForegroundHooks.Delete(hook)
	defer procUnhookWinEventToolWindows.Call(hook)

	var msg networkMiniTaskbarWatchMessage
	for {
		ret, _, err := procGetMessageToolWindows.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) == -1 {
			return fmt.Errorf("read taskbar foreground event message: %w", err)
		}
		if ret == 0 {
			return nil
		}
		procTranslateMessageToolWindows.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageToolWindows.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func networkMiniTaskbarForegroundWinEventProc(hook uintptr, event uint32, hwnd uintptr, idObject int32, idChild int32, eventThread uint32, eventTime uint32) uintptr {
	if event == networkMiniEventSystemForeground && hwnd != 0 {
		if callback, ok := networkMiniTaskbarForegroundHooks.Load(hook); ok {
			callback.(func())()
		}
	}
	return 0
}

func isOrdinaryWindowAlive(window *mygo.Window) bool {
	hwnd := windowHWND(window)
	return isValidWindowHWND(hwnd)
}

func enableOrdinaryWindowTaskbarToggle(window *mygo.Window) {
	hwnd := windowHWND(window)
	if !isValidWindowHWND(hwnd) {
		return
	}
	frameChanged := false

	style, _, _ := procGetWindowLongPtrWToolWindows.Call(hwnd, twGwlStyle)
	targetStyle := ordinaryWindowTaskbarStyle(style)
	if targetStyle != style {
		procSetWindowLongPtrWToolWindows.Call(hwnd, twGwlStyle, targetStyle)
		frameChanged = true
	}

	exStyle, _, _ := procGetWindowLongPtrWToolWindows.Call(hwnd, twGwlExStyle)
	targetExStyle := ordinaryWindowTaskbarExStyle(exStyle)
	if targetExStyle != exStyle {
		procSetWindowLongPtrWToolWindows.Call(hwnd, twGwlExStyle, targetExStyle)
		frameChanged = true
	}

	procSetWindowLongPtrWToolWindows.Call(hwnd, twGwlpHwndParent, 0)
	procSetWindowPosToolWindows.Call(hwnd, twHwndNoTopmost, 0, 0, 0, 0, uintptr(ordinaryWindowTaskbarSetWindowPosFlags(frameChanged)))
}

func releaseOrdinaryWindowIcons() {}

func setOrdinaryWindowIcon(window *mygo.Window, icon []byte) {
	if len(icon) == 0 || !isOrdinaryWindowAlive(window) {
		return
	}
	_ = window.SetIcon(icon)
}

func ordinaryWindowTaskbarStyle(style uintptr) uintptr {
	return (style &^ uintptr(twWsPopup)) | uintptr(twWsOverlappedWindow|twWsVisible)
}

func ordinaryWindowTaskbarExStyle(exStyle uintptr) uintptr {
	exStyle |= uintptr(twWsExAppWindow)
	exStyle &^= uintptr(twWsExToolWindow | twWsExNoActivate | twWsExTopmost)
	return exStyle
}

func ordinaryWindowTaskbarSetWindowPosFlags(frameChanged bool) uint {
	flags := twSwpNoMove | twSwpNoSize | twSwpNoOwnerZOrder | twSwpShowWindow
	if frameChanged {
		flags |= twSwpFrameChanged
	}
	return flags
}

func setNetworkMiniTaskbarLayer(window *mygo.Window, show bool) {
	setNetworkMiniTaskbarLayerMode(window, true, show)
}

func setNetworkMiniTaskbarLayerMode(window *mygo.Window, topmost bool, show bool) {
	hwnd := windowHWND(window)
	if !isValidWindowHWND(hwnd) {
		return
	}
	flags := twSwpNoMove | twSwpNoSize | twSwpNoActivate
	if show {
		flags |= twSwpShowWindow
	}
	exStyle, _, _ := procGetWindowLongPtrWToolWindows.Call(hwnd, twGwlExStyle)
	targetExStyle := exStyle | uintptr(twWsExToolWindow|twWsExNoActivate)
	targetExStyle &^= uintptr(twWsExAppWindow)
	insertAfter := twHwndNoTopmost
	if topmost {
		targetExStyle |= uintptr(twWsExTopmost)
		insertAfter = twHwndTopmost
	} else {
		targetExStyle &^= uintptr(twWsExTopmost)
	}
	if targetExStyle != exStyle {
		procSetWindowLongPtrWToolWindows.Call(hwnd, twGwlExStyle, targetExStyle)
		flags |= twSwpFrameChanged
	}
	procSetWindowLongPtrWToolWindows.Call(hwnd, twGwlpHwndParent, 0)
	procSetWindowPosToolWindows.Call(hwnd, insertAfter, 0, 0, 0, 0, uintptr(flags))
}

func isNetworkMiniTaskbarWindow(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	var buf [256]uint16
	n, _, _ := procGetClassNameWToolWindows.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n > 0 && isNetworkMiniTaskbarClassName(syscall.UTF16ToString(buf[:n])) {
		return true
	}
	className, err := syscall.UTF16PtrFromString("Shell_TrayWnd")
	if err != nil {
		return false
	}
	taskbar, _, _ := procFindWindowWToolWindows.Call(uintptr(unsafe.Pointer(className)), 0)
	return taskbar != 0 && hwnd == taskbar
}
