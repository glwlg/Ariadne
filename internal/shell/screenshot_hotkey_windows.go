//go:build windows

package shell

import (
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	whKeyboardLL                 = 13
	wmKeydown                    = 0x0100
	wmKeyup                      = 0x0101
	wmSyskeydown                 = 0x0104
	wmSyskeyup                   = 0x0105
	screenshotKeyboardHookQuit   = 0x0012
	screenshotKeyboardHookThread = "fancun-screenshot-hotkey"
)

var (
	user32ScreenshotHook                = windows.NewLazySystemDLL("user32.dll")
	kernel32ScreenshotHook              = windows.NewLazySystemDLL("kernel32.dll")
	procSetWindowsHookEx                = user32ScreenshotHook.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx             = user32ScreenshotHook.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx                  = user32ScreenshotHook.NewProc("CallNextHookEx")
	procGetMessageScreenshotHook        = user32ScreenshotHook.NewProc("GetMessageW")
	procTranslateMessageScreenshotHook  = user32ScreenshotHook.NewProc("TranslateMessage")
	procDispatchMessageScreenshotHook   = user32ScreenshotHook.NewProc("DispatchMessageW")
	procPostThreadMessageScreenshotHook = user32ScreenshotHook.NewProc("PostThreadMessageW")
	procGetCurrentThreadScreenshotHook  = kernel32ScreenshotHook.NewProc("GetCurrentThreadId")
	procGetAsyncKeyState                = user32ScreenshotHook.NewProc("GetAsyncKeyState")
	screenshotKeyboardHookCallback      = windows.NewCallback(screenshotKeyboardHookProc)
	screenshotKeyboardHooks             sync.Map
	screenshotKeyboardHookInstalled     atomic.Bool
)

type screenshotKeyboardHookState struct {
	spec   HotkeySpec
	freeze func()
	down   atomic.Bool
}

type screenshotKeyboardHookPoint struct {
	X int32
	Y int32
}

type screenshotKeyboardHookMessage struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      screenshotKeyboardHookPoint
}

type screenshotLowLevelKeyboard struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type windowsScreenshotHotkeyHook struct {
	spec     HotkeySpec
	freeze   func()
	ready    chan struct{}
	stopOnce sync.Once
	stopped  chan struct{}
	threadID uint32
	hook     uintptr
	startErr error
}

func startWindowsScreenshotHotkeyHook(spec HotkeySpec, freeze func()) (*windowsScreenshotHotkeyHook, error) {
	hook := &windowsScreenshotHotkeyHook{
		spec:    spec,
		freeze:  freeze,
		ready:   make(chan struct{}),
		stopped: make(chan struct{}),
	}
	go hook.loop()
	<-hook.ready
	if hook.startErr != nil {
		<-hook.stopped
		return nil, hook.startErr
	}
	return hook, nil
}

func (h *windowsScreenshotHotkeyHook) loop() {
	runtimeThread(screenshotKeyboardHookThread)
	defer close(h.stopped)

	threadID, _, _ := procGetCurrentThreadScreenshotHook.Call()
	h.threadID = uint32(threadID)
	handle, _, callErr := procSetWindowsHookEx.Call(
		whKeyboardLL,
		screenshotKeyboardHookCallback,
		0,
		0,
	)
	if handle == 0 {
		h.startErr = callErr
		close(h.ready)
		return
	}
	h.hook = handle
	screenshotKeyboardHooks.Store(handle, &screenshotKeyboardHookState{spec: h.spec, freeze: h.freeze})
	screenshotKeyboardHookInstalled.Store(true)
	close(h.ready)
	defer func() {
		screenshotKeyboardHooks.Delete(handle)
		screenshotKeyboardHookInstalled.Store(false)
		procUnhookWindowsHookEx.Call(handle)
	}()

	var message screenshotKeyboardHookMessage
	for {
		result, _, _ := procGetMessageScreenshotHook.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if int32(result) <= 0 || message.Message == screenshotKeyboardHookQuit {
			return
		}
		procTranslateMessageScreenshotHook.Call(uintptr(unsafe.Pointer(&message)))
		procDispatchMessageScreenshotHook.Call(uintptr(unsafe.Pointer(&message)))
	}
}

func (h *windowsScreenshotHotkeyHook) stop() {
	if h == nil {
		return
	}
	h.stopOnce.Do(func() {
		if h.threadID != 0 {
			procPostThreadMessageScreenshotHook.Call(uintptr(h.threadID), screenshotKeyboardHookQuit, 0, 0)
		}
		<-h.stopped
	})
}

func (h *windowsScreenshotHotkeyHook) active() bool {
	return h != nil && h.hook != 0
}

func startScreenshotHotkeyHook(spec HotkeySpec, freeze func()) (screenshotHotkeyHook, error) {
	return startWindowsScreenshotHotkeyHook(spec, freeze)
}

func callNextScreenshotHook(code int32, wParam, lParam uintptr) uintptr {
	next, _, _ := procCallNextHookEx.Call(0, uintptr(code), wParam, lParam)
	return next
}

func screenshotKeyboardHookProc(code int32, wParam, lParam uintptr) uintptr {
	if code < 0 || lParam == 0 {
		return callNextScreenshotHook(code, wParam, lParam)
	}
	info := (*screenshotLowLevelKeyboard)(unsafe.Pointer(lParam))
	keyDown := wParam == wmKeydown || wParam == wmSyskeydown
	keyUp := wParam == wmKeyup || wParam == wmSyskeyup
	if !keyDown && !keyUp {
		return callNextScreenshotHook(code, wParam, lParam)
	}
	pressedMods := currentScreenshotModifiersDown(info.VkCode)
	consumed := false
	screenshotKeyboardHooks.Range(func(_, value any) bool {
		state, ok := value.(*screenshotKeyboardHookState)
		if !ok || state.spec.KeyCode != info.VkCode {
			return true
		}
		decision := evaluateScreenshotKeyEvent(state.spec, &state.down, info.VkCode, keyDown, keyUp, pressedMods)
		if decision.Freeze && state.freeze != nil {
			go state.freeze()
		}
		if decision.Consume {
			consumed = true
		}
		return true
	})
	if consumed {
		return 1
	}
	return callNextScreenshotHook(code, wParam, lParam)
}

func isAsyncKeyDown(vk uint32) bool {
	state, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
	return state&0x8000 != 0
}

func currentScreenshotModifiersDown(excludeVK uint32) uint32 {
	var pressed uint32
	modifierGroups := []struct {
		bit  uint32
		keys [3]uint32
	}{
		{modAlt, [3]uint32{0x12, 0xA4, 0xA5}},     // VK_MENU, VK_LMENU, VK_RMENU
		{modControl, [3]uint32{0x11, 0xA2, 0xA3}}, // VK_CONTROL, VK_LCONTROL, VK_RCONTROL
		{modShift, [3]uint32{0x10, 0xA0, 0xA1}},   // VK_SHIFT, VK_LSHIFT, VK_RSHIFT
		{modWin, [3]uint32{0x5B, 0x5C, 0}},        // VK_LWIN, VK_RWIN
	}
	for _, group := range modifierGroups {
		for _, vk := range group.keys {
			if vk == 0 || vk == excludeVK {
				continue
			}
			if isAsyncKeyDown(vk) {
				pressed |= group.bit
				break
			}
		}
	}
	return pressed
}

func runtimeThread(name string) {
	runtime.LockOSThread()
	_ = name
}
