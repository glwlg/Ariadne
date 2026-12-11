//go:build windows

package clipboardhistory

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfDIB         = 8
	cfUnicodeText = 13
	cfDIBV5       = 17

	biRGB       = 0
	biBitFields = 3

	gmemMoveable = 0x0002

	wmClose           = 0x0010
	wmDestroy         = 0x0002
	wmClipboardUpdate = 0x031D

	errorClassAlreadyExists = 1410
)

type clipboardProc interface {
	Call(...uintptr) (uintptr, uintptr, error)
}

var (
	user32                                        = windows.NewLazySystemDLL("user32.dll")
	kernel32                                      = windows.NewLazySystemDLL("kernel32.dll")
	procOpenClipboard               clipboardProc = user32.NewProc("OpenClipboard")
	procCloseClipboard              clipboardProc = user32.NewProc("CloseClipboard")
	procEmptyClipboard              clipboardProc = user32.NewProc("EmptyClipboard")
	procGetClipboardData            clipboardProc = user32.NewProc("GetClipboardData")
	procIsFormatAvailable           clipboardProc = user32.NewProc("IsClipboardFormatAvailable")
	procRegisterClipboardFormatW    clipboardProc = user32.NewProc("RegisterClipboardFormatW")
	procSetClipboardData            clipboardProc = user32.NewProc("SetClipboardData")
	procAddClipboardFormatListener                = user32.NewProc("AddClipboardFormatListener")
	procRemoveClipboardFormatListen               = user32.NewProc("RemoveClipboardFormatListener")
	procCreateWindowExW                           = user32.NewProc("CreateWindowExW")
	procDefWindowProcW                            = user32.NewProc("DefWindowProcW")
	procDestroyWindow                             = user32.NewProc("DestroyWindow")
	procDispatchMessageW                          = user32.NewProc("DispatchMessageW")
	procGetMessageW                               = user32.NewProc("GetMessageW")
	procPostMessageW                              = user32.NewProc("PostMessageW")
	procPostQuitMessage                           = user32.NewProc("PostQuitMessage")
	procRegisterClassExW                          = user32.NewProc("RegisterClassExW")
	procTranslateMessage                          = user32.NewProc("TranslateMessage")
	procGetModuleHandleW                          = kernel32.NewProc("GetModuleHandleW")
	procGlobalAlloc                 clipboardProc = kernel32.NewProc("GlobalAlloc")
	procGlobalFree                  clipboardProc = kernel32.NewProc("GlobalFree")
	procGlobalLock                  clipboardProc = kernel32.NewProc("GlobalLock")
	procGlobalUnlock                clipboardProc = kernel32.NewProc("GlobalUnlock")
	procGlobalSize                  clipboardProc = kernel32.NewProc("GlobalSize")

	pngFormatName             = windows.StringToUTF16Ptr("PNG")
	excludeMonitorFormatName  = windows.StringToUTF16Ptr("ExcludeClipboardContentFromMonitorProcessing")
	canIncludeHistoryName     = windows.StringToUTF16Ptr("CanIncludeInClipboardHistory")
	clipboardWatcherClassName = windows.StringToUTF16Ptr("FancunClipboardWatcherWindow")
	clipboardWatcherWndProc   = syscall.NewCallback(clipboardWatcherWindowProc)
	clipboardWatcherCallbacks sync.Map
	clipboardWriteSleep       = time.Sleep
	clipboardAccess           sync.Mutex
	pngSignature              = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
)

const clipboardWriteAttempts = 12

type point struct {
	X int32
	Y int32
}

type message struct {
	HWnd    windows.Handle
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

func watchSystemClipboard(stop <-chan struct{}, onChange func()) error {
	if onChange == nil {
		return nil
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hwnd, err := createClipboardWatcherWindow(onChange)
	if err != nil {
		return err
	}
	defer func() {
		clipboardWatcherCallbacks.Delete(hwnd)
		procRemoveClipboardFormatListen.Call(uintptr(hwnd))
		procDestroyWindow.Call(uintptr(hwnd))
	}()
	added, _, addErr := procAddClipboardFormatListener.Call(uintptr(hwnd))
	if added == 0 {
		return fmt.Errorf("add clipboard listener: %w", addErr)
	}

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-stop:
			procPostMessageW.Call(uintptr(hwnd), wmClose, 0, 0)
		case <-done:
		}
	}()

	var msg message
	for {
		result, _, getErr := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if result == ^uintptr(0) {
			return fmt.Errorf("clipboard listener message loop: %w", getErr)
		}
		if result == 0 {
			return nil
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func createClipboardWatcherWindow(onChange func()) (windows.Handle, error) {
	module, _, moduleErr := procGetModuleHandleW.Call(0)
	if module == 0 {
		return 0, fmt.Errorf("get module handle: %w", moduleErr)
	}
	class := wndClassEx{
		Size:      uint32(unsafe.Sizeof(wndClassEx{})),
		WndProc:   clipboardWatcherWndProc,
		Instance:  windows.Handle(module),
		ClassName: clipboardWatcherClassName,
	}
	atom, _, registerErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&class)))
	if atom == 0 && registerErr != windows.Errno(errorClassAlreadyExists) {
		return 0, fmt.Errorf("register clipboard listener window: %w", registerErr)
	}
	const hwndMessage = ^uintptr(2)
	hwnd, _, createErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clipboardWatcherClassName)),
		uintptr(unsafe.Pointer(clipboardWatcherClassName)),
		0,
		0,
		0,
		0,
		0,
		hwndMessage,
		0,
		module,
		0,
	)
	if hwnd == 0 {
		return 0, fmt.Errorf("create clipboard listener window: %w", createErr)
	}
	handle := windows.Handle(hwnd)
	clipboardWatcherCallbacks.Store(handle, onChange)
	return handle, nil
}

func clipboardWatcherWindowProc(hwnd windows.Handle, msg uint32, wParam uintptr, lParam uintptr) uintptr {
	switch msg {
	case wmClipboardUpdate:
		if callback, ok := clipboardWatcherCallbacks.Load(hwnd); ok {
			callback.(func())()
		}
		return 0
	case wmClose:
		procDestroyWindow.Call(uintptr(hwnd))
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	default:
		result, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
		return result
	}
}

func readSystemClipboardEntry(imageDir string, source string) (Entry, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		entry, err := readSystemClipboardEntryOnce(imageDir, source)
		if err == nil {
			return entry, nil
		}
		lastErr = err
		time.Sleep(15 * time.Millisecond)
	}
	return Entry{}, lastErr
}

func readSystemClipboardText() (string, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		text, err := readSystemClipboardTextOnce()
		if err == nil {
			return text, nil
		}
		lastErr = err
		time.Sleep(15 * time.Millisecond)
	}
	return "", lastErr
}

func readSystemClipboardEntryOnce(imageDir string, source string) (Entry, error) {
	var pngData []byte
	var dib []byte
	var text string
	imageAvailable := false
	excluded := false
	err := withOpenClipboard(func() error {
		if isClipboardCaptureExcluded() {
			excluded = true
			return nil
		}
		if pngFmt, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(pngFormatName))); pngFmt != 0 {
			if available, _, _ := procIsFormatAvailable.Call(pngFmt); available != 0 {
				rawPNG, readErr := copyClipboardData(pngFmt)
				if readErr == nil && hasPNGSignature(rawPNG) {
					pngData = rawPNG
					return nil
				}
			}
		}
		for _, format := range []uintptr{cfDIBV5, cfDIB} {
			if available, _, _ := procIsFormatAvailable.Call(format); available != 0 {
				imageAvailable = true
				var err error
				dib, err = copyClipboardData(format)
				return err
			}
		}
		var err error
		text, err = readUnicodeTextFromOpenClipboard()
		return err
	})
	if err != nil {
		return Entry{}, err
	}
	if excluded {
		return Entry{}, nil
	}
	if len(pngData) > 0 {
		return makeImageEntryFromPNG(pngData, imageDir, source)
	}
	if imageAvailable {
		return makeImageEntryFromDIB(dib, imageDir, source)
	}
	return makeTextEntry(text, source), nil
}

func hasPNGSignature(data []byte) bool {
	return len(data) >= len(pngSignature) && bytes.Equal(data[:len(pngSignature)], pngSignature)
}

func isClipboardCaptureExcluded() bool {
	if excludeFmt, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(excludeMonitorFormatName))); excludeFmt != 0 {
		if available, _, _ := procIsFormatAvailable.Call(excludeFmt); available != 0 {
			return true
		}
	}
	if historyFmt, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(canIncludeHistoryName))); historyFmt != 0 {
		if available, _, _ := procIsFormatAvailable.Call(historyFmt); available != 0 {
			data, err := copyClipboardData(historyFmt)
			if err == nil {
				if len(data) >= 4 && binary.LittleEndian.Uint32(data[:4]) == 0 {
					return true
				}
				if len(data) > 0 && len(data) < 4 && data[0] == 0 {
					return true
				}
			}
		}
	}
	return false
}

func readSystemClipboardTextOnce() (string, error) {
	var text string
	err := withOpenClipboard(func() error {
		var err error
		text, err = readUnicodeTextFromOpenClipboard()
		return err
	})
	return text, err
}

func withOpenClipboard(operation func() error) error {
	// OpenClipboard(NULL) can be reopened by another thread in this process.
	clipboardAccess.Lock()
	defer clipboardAccess.Unlock()
	// Windows requires the opening thread to close the clipboard.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	opened, _, err := procOpenClipboard.Call(0)
	if opened == 0 {
		return fmt.Errorf("open clipboard: %w", err)
	}
	defer procCloseClipboard.Call()
	return operation()
}

func readUnicodeTextFromOpenClipboard() (string, error) {
	available, _, _ := procIsFormatAvailable.Call(cfUnicodeText)
	if available == 0 {
		return "", nil
	}

	handle, _, err := procGetClipboardData.Call(cfUnicodeText)
	if handle == 0 {
		return "", fmt.Errorf("get clipboard data: %w", err)
	}

	ptr, _, err := procGlobalLock.Call(handle)
	if ptr == 0 {
		return "", fmt.Errorf("lock clipboard data: %w", err)
	}
	defer procGlobalUnlock.Call(handle)

	size, _, _ := procGlobalSize.Call(handle)
	if size == 0 {
		return "", nil
	}
	words := int(size / 2)
	if words <= 0 {
		return "", nil
	}
	data := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), words)
	end := 0
	for end < len(data) && data[end] != 0 {
		end++
	}
	return strings.TrimSpace(windows.UTF16ToString(data[:end])), nil
}

func copyClipboardData(format uintptr) ([]byte, error) {
	handle, _, err := procGetClipboardData.Call(format)
	if handle == 0 {
		return nil, fmt.Errorf("get clipboard image: %w", err)
	}
	ptr, _, err := procGlobalLock.Call(handle)
	if ptr == 0 {
		return nil, fmt.Errorf("lock clipboard image: %w", err)
	}
	defer procGlobalUnlock.Call(handle)

	size, _, _ := procGlobalSize.Call(handle)
	if size == 0 {
		return nil, nil
	}
	return append([]byte{}, unsafe.Slice((*byte)(unsafe.Pointer(ptr)), int(size))...), nil
}

func makeImageEntryFromDIB(dib []byte, imageDir string, source string) (Entry, error) {
	if len(dib) == 0 {
		return Entry{}, nil
	}
	img, err := dibToImage(dib)
	if err != nil {
		return Entry{}, err
	}
	var out bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestCompression}
	if err := encoder.Encode(&out, img); err != nil {
		return Entry{}, err
	}
	return makeImageEntryFromImage(img, out.Bytes(), imageDir, source)
}

func writeImageToSystemClipboard(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取剪贴板图片失败: %w", err)
	}
	return writePNGToSystemClipboard(raw)
}

func writePNGToSystemClipboard(data []byte) error {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("解码剪贴板图片失败: %w", err)
	}
	dib := imageToDIB(img)

	return writeClipboardWithRetry(func() error {
		return writeImageToSystemClipboardOnce(dib, data)
	})
}

func writeImageToSystemClipboardOnce(dib []byte, pngData []byte) error {
	return withOpenClipboard(func() error {
		if ok, _, emptyErr := procEmptyClipboard.Call(); ok == 0 {
			return fmt.Errorf("empty clipboard: %w", emptyErr)
		}

		// Provide compressed PNG bytes alongside CF_DIB so Chromium/Electron clients paste without re-encoding raw DIB.
		if len(pngData) > 0 {
			if pngFmt, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(pngFormatName))); pngFmt != 0 {
				if err := setClipboardBytes(pngFmt, pngData); err != nil {
					return err
				}
			}
		}

		if err := setClipboardBytes(cfDIB, dib); err != nil {
			return err
		}
		if available, _, _ := procIsFormatAvailable.Call(cfDIB); available == 0 {
			return fmt.Errorf("set clipboard image: image format unavailable after write")
		}
		return nil
	})
}

func setClipboardBytes(format uintptr, payload []byte) error {
	handle, _, allocErr := procGlobalAlloc.Call(gmemMoveable, uintptr(len(payload)))
	if handle == 0 {
		return fmt.Errorf("alloc clipboard image: %w", allocErr)
	}
	ptr, _, lockErr := procGlobalLock.Call(handle)
	if ptr == 0 {
		procGlobalFree.Call(handle)
		return fmt.Errorf("lock clipboard image: %w", lockErr)
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(ptr)), len(payload)), payload)
	procGlobalUnlock.Call(handle)

	if result, _, setErr := procSetClipboardData.Call(format, handle); result == 0 {
		procGlobalFree.Call(handle)
		return fmt.Errorf("set clipboard image: %w", setErr)
	}
	return nil
}

func writeTextToSystemClipboard(text string) error {
	data := windows.StringToUTF16(text)
	if len(data) == 0 || data[len(data)-1] != 0 {
		data = append(data, 0)
	}
	size := len(data) * 2

	return writeClipboardWithRetry(func() error {
		return writeTextToSystemClipboardOnce(data, size)
	})
}

func writeTextToSystemClipboardOnce(data []uint16, size int) error {
	return withOpenClipboard(func() error {
		if ok, _, emptyErr := procEmptyClipboard.Call(); ok == 0 {
			return fmt.Errorf("empty clipboard: %w", emptyErr)
		}

		handle, _, allocErr := procGlobalAlloc.Call(gmemMoveable, uintptr(size))
		if handle == 0 {
			return fmt.Errorf("alloc clipboard text: %w", allocErr)
		}
		ptr, _, lockErr := procGlobalLock.Call(handle)
		if ptr == 0 {
			procGlobalFree.Call(handle)
			return fmt.Errorf("lock clipboard text: %w", lockErr)
		}
		copy(unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), len(data)), data)
		procGlobalUnlock.Call(handle)

		if result, _, setErr := procSetClipboardData.Call(cfUnicodeText, handle); result == 0 {
			procGlobalFree.Call(handle)
			return fmt.Errorf("set clipboard text: %w", setErr)
		}
		if available, _, _ := procIsFormatAvailable.Call(cfUnicodeText); available == 0 {
			return fmt.Errorf("set clipboard text: text format unavailable after write")
		}
		return nil
	})
}

func writeClipboardWithRetry(operation func() error) error {
	var lastErr error
	for attempt := 0; attempt < clipboardWriteAttempts; attempt++ {
		if err := operation(); err != nil {
			lastErr = err
			clipboardWriteSleep(time.Duration(15+attempt*10) * time.Millisecond)
			continue
		}
		return nil
	}
	return lastErr
}

func dibToPNG(dib []byte) ([]byte, error) {
	img, err := dibToImage(dib)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestCompression}
	if err := encoder.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func dibToImage(dib []byte) (*image.RGBA, error) {
	if len(dib) < 40 {
		return nil, fmt.Errorf("剪贴板图片数据太短")
	}
	headerSize := int(binary.LittleEndian.Uint32(dib[0:4]))
	if headerSize < 40 || headerSize > len(dib) {
		return nil, fmt.Errorf("不支持的剪贴板图片头")
	}
	width := int(int32(binary.LittleEndian.Uint32(dib[4:8])))
	rawHeight := int(int32(binary.LittleEndian.Uint32(dib[8:12])))
	if width <= 0 || rawHeight == 0 {
		return nil, fmt.Errorf("剪贴板图片尺寸无效")
	}
	topDown := rawHeight < 0
	height := rawHeight
	if height < 0 {
		height = -height
	}
	bpp := int(binary.LittleEndian.Uint16(dib[14:16]))
	compression := binary.LittleEndian.Uint32(dib[16:20])
	if bpp != 24 && bpp != 32 {
		return nil, fmt.Errorf("暂不支持 %d-bit 剪贴板图片", bpp)
	}
	if compression != biRGB && compression != biBitFields {
		return nil, fmt.Errorf("暂不支持压缩剪贴板图片")
	}

	offset := headerSize
	if headerSize == 40 && compression == biBitFields {
		offset += 12
	}
	if offset >= len(dib) {
		return nil, fmt.Errorf("剪贴板图片像素数据缺失")
	}
	stride := ((width*bpp + 31) / 32) * 4
	if offset+stride*height > len(dib) {
		return nil, fmt.Errorf("剪贴板图片像素数据不完整")
	}

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	hasAlpha := false
	step := bpp / 8
	for y := 0; y < height; y++ {
		sourceY := y
		if !topDown {
			sourceY = height - 1 - y
		}
		row := dib[offset+sourceY*stride : offset+(sourceY+1)*stride]
		dstRow := img.Pix[y*img.Stride : y*img.Stride+width*4]
		for x := 0; x < width; x++ {
			srcOff := x * step
			dstOff := x * 4
			dstRow[dstOff] = row[srcOff+2]
			dstRow[dstOff+1] = row[srcOff+1]
			dstRow[dstOff+2] = row[srcOff]
			if bpp == 32 {
				a := row[srcOff+3]
				if a != 0 {
					hasAlpha = true
				}
				dstRow[dstOff+3] = a
			} else {
				dstRow[dstOff+3] = 255
			}
		}
	}
	if bpp == 32 && !hasAlpha {
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 255
		}
	}
	return img, nil
}

func imageToDIB(src image.Image) []byte {
	bounds := src.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()
	rgba := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(rgba, rgba.Bounds(), src, bounds.Min, draw.Src)

	stride := width * 4
	pixelBytes := stride * height
	dib := make([]byte, 40+pixelBytes)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(width))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(height))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	binary.LittleEndian.PutUint32(dib[16:20], biRGB)
	binary.LittleEndian.PutUint32(dib[20:24], uint32(pixelBytes))

	offset := 40
	for y := 0; y < height; y++ {
		sourceY := height - 1 - y
		srcRow := rgba.Pix[sourceY*rgba.Stride : sourceY*rgba.Stride+width*4]
		dstRow := dib[offset+y*stride : offset+(y+1)*stride]
		for x := 0; x < width; x++ {
			i := x * 4
			dstRow[i] = srcRow[i+2]
			dstRow[i+1] = srcRow[i+1]
			dstRow[i+2] = srcRow[i]
			dstRow[i+3] = srcRow[i+3]
		}
	}
	return dib
}
