//go:build windows

package workdocs

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	cfUnicodeText = 13
	cfHDrop       = 15
	gmemMoveable  = 0x0002
	gmemZeroInit  = 0x0040
	vkControl     = 0x11
	vkLControl    = 0xA2
	vkRControl    = 0xA3
	vkShift       = 0x10
	vkLShift      = 0xA0
	vkRShift      = 0xA1
	vkMenu        = 0x12
	vkLMenu       = 0xA4
	vkRMenu       = 0xA5
	vkV           = 0x56
	inputKeyboard = 1
	keyeventfUp   = 0x0002
)

var (
	user32WD              = syscall.NewLazyDLL("user32.dll")
	procOpenClipboardWD   = user32WD.NewProc("OpenClipboard")
	procCloseClipboardWD  = user32WD.NewProc("CloseClipboard")
	procEmptyClipboardWD  = user32WD.NewProc("EmptyClipboard")
	procSetClipboardWD    = user32WD.NewProc("SetClipboardData")
	procGetClipboardWD    = user32WD.NewProc("GetClipboardData")
	procSendInputWD               = user32WD.NewProc("SendInput")
	procGetAsyncKeyWD             = user32WD.NewProc("GetAsyncKeyState")
	procRegisterClipboardFormatWD = user32WD.NewProc("RegisterClipboardFormatW")
	procGlobalAllocWD             = kernel32WorkDocs.NewProc("GlobalAlloc")
	procGlobalLockWD              = kernel32WorkDocs.NewProc("GlobalLock")
	procGlobalUnlockWD            = kernel32WorkDocs.NewProc("GlobalUnlock")
	procGlobalFreeWD              = kernel32WorkDocs.NewProc("GlobalFree")
	procGlobalSizeWD              = kernel32WorkDocs.NewProc("GlobalSize")

	clipPrivacyFmtOnce    sync.Once
	clipFmtExcludeMonitor uintptr
	clipFmtCanIncludeHist uintptr
	clipFmtCanUploadCloud uintptr
)

func initClipboardPrivacyFormats() {
	clipPrivacyFmtOnce.Do(func() {
		if p, err := syscall.UTF16PtrFromString("ExcludeClipboardContentFromMonitorProcessing"); err == nil {
			clipFmtExcludeMonitor, _, _ = procRegisterClipboardFormatWD.Call(uintptr(unsafe.Pointer(p)))
			runtime.KeepAlive(p)
		}
		if p, err := syscall.UTF16PtrFromString("CanIncludeInClipboardHistory"); err == nil {
			clipFmtCanIncludeHist, _, _ = procRegisterClipboardFormatWD.Call(uintptr(unsafe.Pointer(p)))
			runtime.KeepAlive(p)
		}
		if p, err := syscall.UTF16PtrFromString("CanUploadToCloudClipboard"); err == nil {
			clipFmtCanUploadCloud, _, _ = procRegisterClipboardFormatWD.Call(uintptr(unsafe.Pointer(p)))
			runtime.KeepAlive(p)
		}
	})
}

func setClipboardDWORDZero(format uintptr) {
	if format == 0 {
		return
	}
	hMem, _, _ := procGlobalAllocWD.Call(gmemMoveable|gmemZeroInit, 4)
	if hMem == 0 {
		return
	}
	if r, _, _ := procSetClipboardWD.Call(format, hMem); r == 0 {
		procGlobalFreeWD.Call(hMem)
	}
}

// winDropFiles matches Win32 DROPFILES (20 bytes).
type winDropFiles struct {
	pFiles uint32
	ptX    int32
	ptY    int32
	fNC    int32
	fWide  int32
}

// winKeyboardInput matches Win32 INPUT on amd64 (40 bytes).
type winKeyboardInput struct {
	inputType uint32
	_pad0     uint32
	wVk       uint16
	wScan     uint16
	dwFlags   uint32
	time      uint32
	_pad1     uint32
	extraInfo uintptr
	_pad2     [8]byte
}

func ptrFromUintptr(p uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}

func openClipboardWithRetry() error {
	for i := 0; i < 12; i++ {
		r, _, _ := procOpenClipboardWD.Call(0)
		if r != 0 {
			return nil
		}
		time.Sleep(15 * time.Millisecond)
	}
	return errors.New("无法打开系统剪贴板（可能正被其他应用占用）")
}

// WriteFilesToSystemClipboard places one or more file paths onto the Windows clipboard
// as standard CF_HDROP so browsers (Chrome/Edge/豆包/DeepSeek/Kimi/ChatGPT) and Explorer
// accept immediate Ctrl+V upload/paste.
func WriteFilesToSystemClipboard(paths []string) error {
	if len(paths) == 0 {
		return errors.New("文件列表为空")
	}
	var utf16Buf []uint16
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		utf16Buf = append(utf16Buf, utf16.Encode([]rune(abs))...)
		utf16Buf = append(utf16Buf, 0)
	}
	utf16Buf = append(utf16Buf, 0) // double NUL terminator

	headerSize := uint32(unsafe.Sizeof(winDropFiles{}))
	totalBytes := uintptr(headerSize) + uintptr(len(utf16Buf))*2

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hMem, _, err := procGlobalAllocWD.Call(gmemMoveable|gmemZeroInit, totalBytes)
	if hMem == 0 {
		return fmt.Errorf("GlobalAlloc: %w", err)
	}
	ptr, _, err := procGlobalLockWD.Call(hMem)
	if ptr == 0 {
		procGlobalFreeWD.Call(hMem)
		return fmt.Errorf("GlobalLock: %w", err)
	}
	dst := unsafe.Slice((*byte)(ptrFromUintptr(ptr)), totalBytes)
	hdr := winDropFiles{pFiles: headerSize, fWide: 1}
	copy(dst[:headerSize], unsafe.Slice((*byte)(unsafe.Pointer(&hdr)), headerSize))
	if len(utf16Buf) > 0 {
		srcBytes := unsafe.Slice((*byte)(unsafe.Pointer(&utf16Buf[0])), len(utf16Buf)*2)
		copy(dst[headerSize:], srcBytes)
	}
	runtime.KeepAlive(&hdr)
	runtime.KeepAlive(utf16Buf)
	procGlobalUnlockWD.Call(hMem)

	if err := openClipboardWithRetry(); err != nil {
		procGlobalFreeWD.Call(hMem)
		return err
	}
	defer procCloseClipboardWD.Call()

	procEmptyClipboardWD.Call()
	if r, _, setErr := procSetClipboardWD.Call(cfHDrop, hMem); r == 0 {
		procGlobalFreeWD.Call(hMem)
		return fmt.Errorf("SetClipboardData(CF_HDROP): %w", setErr)
	}
	return nil
}

// ReadSystemClipboardText reads plain UTF-16 text from the Windows clipboard.
func ReadSystemClipboardText() (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := openClipboardWithRetry(); err != nil {
		return "", err
	}
	defer procCloseClipboardWD.Call()

	hMem, _, _ := procGetClipboardWD.Call(cfUnicodeText)
	if hMem == 0 {
		return "", nil
	}
	byteSize, _, _ := procGlobalSizeWD.Call(hMem)
	words := int(byteSize / 2)
	if words <= 0 {
		return "", nil
	}
	const maxWords = 1 << 20
	if words > maxWords {
		words = maxWords
	}
	ptr, _, _ := procGlobalLockWD.Call(hMem)
	if ptr == 0 {
		return "", nil
	}
	defer procGlobalUnlockWD.Call(hMem)
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(ptrFromUintptr(ptr)), words)), nil
}

// WriteSystemClipboardText writes plain UTF-16 text onto the Windows clipboard and
// marks it excluded from Windows Clipboard History, Cloud Clipboard, and local
// clipboard monitors so restored sensitive text is never persisted to clipboard history.
func WriteSystemClipboardText(text string) error {
	initClipboardPrivacyFormats()
	encoded := append(utf16.Encode([]rune(text)), 0)
	totalBytes := uintptr(len(encoded)) * 2

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hMem, _, err := procGlobalAllocWD.Call(gmemMoveable|gmemZeroInit, totalBytes)
	if hMem == 0 {
		return fmt.Errorf("GlobalAlloc: %w", err)
	}
	ptr, _, err := procGlobalLockWD.Call(hMem)
	if ptr == 0 {
		procGlobalFreeWD.Call(hMem)
		return fmt.Errorf("GlobalLock: %w", err)
	}
	copy(unsafe.Slice((*byte)(ptrFromUintptr(ptr)), totalBytes), unsafe.Slice((*byte)(unsafe.Pointer(&encoded[0])), totalBytes))
	runtime.KeepAlive(encoded)
	procGlobalUnlockWD.Call(hMem)

	if err := openClipboardWithRetry(); err != nil {
		procGlobalFreeWD.Call(hMem)
		return err
	}
	defer procCloseClipboardWD.Call()

	procEmptyClipboardWD.Call()
	if r, _, setErr := procSetClipboardWD.Call(cfUnicodeText, hMem); r == 0 {
		procGlobalFreeWD.Call(hMem)
		return fmt.Errorf("SetClipboardData(CF_UNICODETEXT): %w", setErr)
	}
	setClipboardDWORDZero(clipFmtExcludeMonitor)
	setClipboardDWORDZero(clipFmtCanIncludeHist)
	setClipboardDWORDZero(clipFmtCanUploadCloud)
	return nil
}

func isKeyPressed(vk uint16) bool {
	state, _, _ := procGetAsyncKeyWD.Call(uintptr(vk))
	return state&0x8000 != 0
}

// SimulatePasteKeystroke waits briefly for physical hotkey modifiers (Shift/Alt/Ctrl)
// to release or explicitly releases Shift/Alt, then injects a clean Ctrl+V into the active window.
func SimulatePasteKeystroke() error {
	// Wait up to 320ms for user's fingers to lift from Shift/Alt so target receives clean Ctrl+V.
	deadline := time.Now().Add(320 * time.Millisecond)
	for time.Now().Before(deadline) {
		if !isKeyPressed(vkShift) && !isKeyPressed(vkMenu) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	inputs := []winKeyboardInput{
		{inputType: inputKeyboard, wVk: vkLShift, dwFlags: keyeventfUp},
		{inputType: inputKeyboard, wVk: vkRShift, dwFlags: keyeventfUp},
		{inputType: inputKeyboard, wVk: vkLMenu, dwFlags: keyeventfUp},
		{inputType: inputKeyboard, wVk: vkRMenu, dwFlags: keyeventfUp},
		{inputType: inputKeyboard, wVk: vkLControl},
		{inputType: inputKeyboard, wVk: vkV},
		{inputType: inputKeyboard, wVk: vkV, dwFlags: keyeventfUp},
		{inputType: inputKeyboard, wVk: vkLControl, dwFlags: keyeventfUp},
	}
	procSendInputWD.Call(
		uintptr(len(inputs)),
		uintptr(unsafe.Pointer(&inputs[0])),
		unsafe.Sizeof(inputs[0]),
	)
	runtime.KeepAlive(inputs)
	return nil
}
