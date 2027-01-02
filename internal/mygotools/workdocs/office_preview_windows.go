//go:build windows

package workdocsui

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	previewHandlerShellExGUID = `{8895b1c6-b41f-4c1c-a562-0d564250836f}`

	hkeyClassesRoot = uintptr(0x80000000)
	keyRead         = 0x20019

	coinitApartmentThreaded = 0x2
	clsctxInprocServer      = 0x1
	clsctxLocalServer       = 0x4
	stgmRead                = 0x00000000

	wsPopup        = 0x80000000
	wsClipSiblings = 0x04000000
	wsClipChildren = 0x02000000
	wsExToolWindow = 0x00000080

	swHide   = 0
	swShowNA = 8

	swpNoZOrder   = 0x0004
	swpNoActivate = 0x0010

	wmEraseBkgnd = 0x0014
	wmSize       = 0x0005
	wmQuit       = 0x0012
	wmApp        = 0x8000
	wmWakeWorker = wmApp + 73
)

type winGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type winRECT struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type winPOINT struct {
	X int32
	Y int32
}

type winMSG struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPOINT
}

type winWNDCLASSEXW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

var (
	iidIPreviewHandler        = winGUID{0x8895b1c6, 0xb41f, 0x4c1c, [8]byte{0xa5, 0x62, 0x0d, 0x56, 0x42, 0x50, 0x83, 0x6f}}
	iidIPreviewHandlerVisuals = winGUID{0x196bf9a5, 0xb346, 0x4ef0, [8]byte{0xaa, 0x1e, 0x5d, 0xcd, 0xb7, 0x67, 0x68, 0xb1}}
	iidIInitializeWithFile    = winGUID{0xb7d14566, 0x0509, 0x4cce, [8]byte{0xa7, 0x1f, 0x0a, 0x55, 0x42, 0x33, 0xbd, 0x9b}}
	iidIInitializeWithStream  = winGUID{0xb824b49d, 0x22ac, 0x4161, [8]byte{0xac, 0x8a, 0x99, 0x16, 0xe8, 0xfa, 0x3f, 0x7f}}
	iidIInitializeWithItem    = winGUID{0x7f73be3f, 0xfb79, 0x493c, [8]byte{0xa6, 0xc7, 0x7e, 0xe1, 0x4e, 0x24, 0x58, 0x41}}
	iidIShellItem             = winGUID{0x43826d1e, 0xe718, 0x42ee, [8]byte{0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe}}

	dllKernel32 = syscall.NewLazyDLL("kernel32.dll")
	dllUser32   = syscall.NewLazyDLL("user32.dll")
	dllGdi32    = syscall.NewLazyDLL("gdi32.dll")
	dllAdvapi32 = syscall.NewLazyDLL("advapi32.dll")
	dllOle32    = syscall.NewLazyDLL("ole32.dll")
	dllShlwapi  = syscall.NewLazyDLL("shlwapi.dll")
	dllShell32  = syscall.NewLazyDLL("shell32.dll")

	procGetModuleHandleW        = dllKernel32.NewProc("GetModuleHandleW")
	procGetCurrentThreadId      = dllKernel32.NewProc("GetCurrentThreadId")
	procRegisterClassExW        = dllUser32.NewProc("RegisterClassExW")
	procCreateWindowExW         = dllUser32.NewProc("CreateWindowExW")
	procDestroyWindow           = dllUser32.NewProc("DestroyWindow")
	procDefWindowProcW          = dllUser32.NewProc("DefWindowProcW")
	procShowWindow              = dllUser32.NewProc("ShowWindow")
	procSetWindowPos            = dllUser32.NewProc("SetWindowPos")
	procGetClientRect           = dllUser32.NewProc("GetClientRect")
	procClientToScreen          = dllUser32.NewProc("ClientToScreen")
	procGetDpiForWindow         = dllUser32.NewProc("GetDpiForWindow")
	procIsWindow                = dllUser32.NewProc("IsWindow")
	procIsWindowVisible         = dllUser32.NewProc("IsWindowVisible")
	procIsIconic                = dllUser32.NewProc("IsIconic")
	procGetMessageW             = dllUser32.NewProc("GetMessageW")
	procPeekMessageW            = dllUser32.NewProc("PeekMessageW")
	procTranslateMessage        = dllUser32.NewProc("TranslateMessage")
	procDispatchMessageW        = dllUser32.NewProc("DispatchMessageW")
	procPostThreadMessageW      = dllUser32.NewProc("PostThreadMessageW")
	procFillRect                = dllUser32.NewProc("FillRect")
	procCreateSolidBrush        = dllGdi32.NewProc("CreateSolidBrush")
	procDeleteObject            = dllGdi32.NewProc("DeleteObject")
	procRegOpenKeyExW           = dllAdvapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueExW        = dllAdvapi32.NewProc("RegQueryValueExW")
	procRegCloseKey             = dllAdvapi32.NewProc("RegCloseKey")
	procCoInitializeEx          = dllOle32.NewProc("CoInitializeEx")
	procCoUninitialize          = dllOle32.NewProc("CoUninitialize")
	procCLSIDFromString         = dllOle32.NewProc("CLSIDFromString")
	procCoCreateInstance        = dllOle32.NewProc("CoCreateInstance")
	procSHCreateMemStream       = dllShlwapi.NewProc("SHCreateMemStream")
	procSHCreateItemFromParsing = dllShell32.NewProc("SHCreateItemFromParsingName")

	handlerRegMu    sync.RWMutex
	handlerRegCache = map[string]previewHandlerInfo{}

	officeHostClassOnce sync.Once
	officeHostClassName *uint16

	officeHostInstMu sync.RWMutex
	officeHostByHWND = map[uintptr]*officePreviewPlatform{}
)

type previewHandlerInfo struct {
	clsid string
	name  string
	found bool
}

func regReadDefaultString(root uintptr, subKey string) (string, bool) {
	subPtr, err := syscall.UTF16PtrFromString(subKey)
	if err != nil {
		return "", false
	}
	var hKey uintptr
	r, _, _ := procRegOpenKeyExW.Call(root, uintptr(unsafe.Pointer(subPtr)), 0, keyRead, uintptr(unsafe.Pointer(&hKey)))
	runtime.KeepAlive(subPtr)
	if r != 0 {
		return "", false
	}
	defer procRegCloseKey.Call(hKey)

	var valType uint32
	var bufLen uint32
	r, _, _ = procRegQueryValueExW.Call(hKey, 0, 0, uintptr(unsafe.Pointer(&valType)), 0, uintptr(unsafe.Pointer(&bufLen)))
	if r != 0 || bufLen == 0 || (valType != 1 && valType != 2) {
		return "", false
	}
	buf := make([]uint16, (bufLen+1)/2)
	r, _, _ = procRegQueryValueExW.Call(hKey, 0, 0, uintptr(unsafe.Pointer(&valType)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bufLen)))
	if r != 0 {
		return "", false
	}
	s := strings.TrimSpace(syscall.UTF16ToString(buf))
	return s, s != ""
}

func lookupPreviewHandlerInfo(filePath string) previewHandlerInfo {
	ext := normalizedOfficeExt(filePath)
	if ext == "" || !isNativeOfficeExt(ext) {
		return previewHandlerInfo{}
	}
	handlerRegMu.RLock()
	if cached, ok := handlerRegCache[ext]; ok {
		handlerRegMu.RUnlock()
		return cached
	}
	handlerRegMu.RUnlock()

	var clsid string
	if v, ok := regReadDefaultString(hkeyClassesRoot, ext+`\ShellEx\`+previewHandlerShellExGUID); ok {
		clsid = v
	}
	if clsid == "" {
		if progID, ok := regReadDefaultString(hkeyClassesRoot, ext); ok && progID != "" {
			if v, ok2 := regReadDefaultString(hkeyClassesRoot, progID+`\ShellEx\`+previewHandlerShellExGUID); ok2 {
				clsid = v
			}
		}
	}
	if clsid == "" {
		if v, ok := regReadDefaultString(hkeyClassesRoot, `SystemFileAssociations\`+ext+`\ShellEx\`+previewHandlerShellExGUID); ok {
			clsid = v
		}
	}

	info := previewHandlerInfo{}
	if strings.HasPrefix(clsid, "{") && strings.HasSuffix(clsid, "}") {
		info.clsid = clsid
		info.found = true
		if name, ok := regReadDefaultString(hkeyClassesRoot, `CLSID\`+clsid); ok {
			info.name = name
		} else {
			info.name = "本机 Office 预览器"
		}
	}

	handlerRegMu.Lock()
	handlerRegCache[ext] = info
	handlerRegMu.Unlock()
	return info
}

func hasOfficePreviewHandler(filePath string) (string, bool) {
	info := lookupPreviewHandlerInfo(filePath)
	return info.name, info.found
}

func stageTempCopyIfNeeded(winPath string, data []byte) (path string, cleanupDir string) {
	if !strings.HasPrefix(winPath, `\\`) || len(data) == 0 {
		return winPath, ""
	}
	sum := sha256.Sum256([]byte(winPath))
	dir := filepath.Join(os.TempDir(), "fancun-office-preview", hex.EncodeToString(sum[:8]))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return winPath, ""
	}
	outPath := filepath.Join(dir, filepath.Base(winPath))
	if err := os.WriteFile(outPath, data, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return winPath, ""
	}
	return outPath, dir
}

func (h *officePreviewHost) Supported() bool {
	if h == nil || !mygo.App.IsReady() {
		return false
	}
	h.mu.Lock()
	win := h.win
	h.mu.Unlock()
	return win != nil && !win.IsDestroyed() && win.NativeHandle() != 0
}

func (h *officePreviewHost) SetWindow(win *mygo.Window) {
	if h == nil {
		return
	}
	h.mu.Lock()
	prev := h.win
	oldUnsubs := h.unsubs
	h.unsubs = nil
	h.win = win
	h.mu.Unlock()

	for _, u := range oldUnsubs {
		if u != nil {
			u()
		}
	}
	if prev != nil && prev != win {
		h.Release()
	}
	if win == nil {
		return
	}

	var unsubs []func()
	unsubs = append(unsubs, win.OnMove(func() { h.syncBoundsFromWindow() }))
	unsubs = append(unsubs, win.OnResize(func() { h.syncBoundsFromWindow() }))
	unsubs = append(unsubs, win.OnMinimize(func() { h.setWindowHidden(true) }))
	unsubs = append(unsubs, win.OnHide(func() { h.setWindowHidden(true) }))
	unsubs = append(unsubs, win.OnRestore(func() { h.setWindowHidden(false); h.syncBoundsFromWindow() }))
	unsubs = append(unsubs, win.OnShow(func() { h.setWindowHidden(false); h.syncBoundsFromWindow() }))
	unsubs = append(unsubs, win.OnClosed(func() { h.Close() }))

	h.mu.Lock()
	if h.win == win {
		h.unsubs = unsubs
	} else {
		h.mu.Unlock()
		for _, u := range unsubs {
			if u != nil {
				u()
			}
		}
		return
	}
	h.mu.Unlock()
}

func (h *officePreviewHost) SetOverlayOccluded(occluded bool) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.occluded == occluded {
		h.mu.Unlock()
		return
	}
	h.occluded = occluded
	p := h.platformImpl
	ready := h.ready
	h.mu.Unlock()
	if p != nil && ready {
		p.post(func() {
			p.applyVisibilityLocked(!occluded && !p.winHidden)
		})
	}
}

func (h *officePreviewHost) setWindowHidden(hidden bool) {
	if h == nil {
		return
	}
	h.mu.Lock()
	p := h.platformImpl
	occluded := h.occluded
	ready := h.ready
	h.mu.Unlock()
	if p != nil {
		p.post(func() {
			p.winHidden = hidden
			if ready {
				p.applyVisibilityLocked(!hidden && !occluded)
			}
		})
	}
}

func (h *officePreviewHost) syncBoundsFromWindow() {
	if h == nil {
		return
	}
	h.mu.Lock()
	win := h.win
	p := h.platformImpl
	b := h.lastBounds
	hasB := h.hasBounds
	occluded := h.occluded
	ready := h.ready
	h.mu.Unlock()
	if win == nil || win.IsDestroyed() || p == nil || !hasB || !ready {
		return
	}
	parentHWND := win.NativeHandle()
	if parentHWND == 0 {
		return
	}
	scrX, scrY, pxW, pxH, ok := computeScreenRect(parentHWND, b)
	if !ok {
		return
	}
	p.post(func() {
		p.repositionLocked(parentHWND, scrX, scrY, pxW, pxH, !occluded && !p.winHidden)
	})
}

func (h *officePreviewHost) State() officePreviewState {
	if h == nil {
		return officePreviewState{}
	}
	sup := h.Supported()
	h.mu.Lock()
	defer h.mu.Unlock()
	return officePreviewState{
		Supported:   sup,
		Loading:     h.loading,
		Ready:       h.ready,
		HandlerName: h.handlerName,
		ActivePath:  h.activePath,
		Error:       h.lastErr,
	}
}

func (h *officePreviewHost) updateStageBounds(b ui.Rect) {
	if h == nil || b.W <= 2 || b.H <= 2 {
		return
	}
	h.mu.Lock()
	prev := h.lastBounds
	hasPrev := h.hasBounds
	h.lastBounds = b
	h.hasBounds = true
	win := h.win
	p := h.platformImpl
	ready := h.ready
	occluded := h.occluded
	h.mu.Unlock()

	if !ready || win == nil || win.IsDestroyed() || p == nil || (hasPrev && !rectChanged(prev, b)) {
		return
	}
	parentHWND := win.NativeHandle()
	if parentHWND == 0 {
		return
	}
	if scrX, scrY, pxW, pxH, ok := computeScreenRect(parentHWND, b); ok {
		p.post(func() {
			p.repositionLocked(parentHWND, scrX, scrY, pxW, pxH, !occluded && !p.winHidden)
		})
	}
}

func (h *officePreviewHost) MountStage() {
	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0)).Draw(func(_ *ui.Painter, r ui.Rect) {
		h.updateStageBounds(r)
	})
}

func (h *officePreviewHost) EnsureTarget(req officePreviewRequest) {
	if h == nil || !h.Supported() {
		return
	}
	info := lookupPreviewHandlerInfo(req.FilePath)
	if !info.found {
		h.Release()
		h.mu.Lock()
		h.lastErr = "本机未注册该文件类型的 Office 预览程序"
		h.mu.Unlock()
		h.dispatch(func() {
			h.loadingSig.Set(false)
			h.readySig.Set(false)
			h.errSig.Set("本机未注册该文件类型的 Office 预览程序")
		})
		return
	}

	reqKey := strings.TrimSpace(req.CacheKey)
	if reqKey == "" {
		reqKey = strings.TrimSpace(req.FilePath)
	}

	h.mu.Lock()
	win := h.win
	if h.activeKey == reqKey || reqKey == "" {
		h.mu.Unlock()
		return
	}
	h.gen++
	gen := h.gen
	h.activeKey = reqKey
	h.activePath = req.FilePath
	h.handlerName = info.name
	h.loading = true
	h.ready = false
	h.lastErr = ""
	useBounds := h.lastBounds
	if useBounds.W <= 2 || useBounds.H <= 2 {
		useBounds = ui.Rect{X: 620, Y: 120, W: 640, H: 600}
	}
	p := h.ensurePlatformLocked()
	h.mu.Unlock()

	if win == nil || win.IsDestroyed() {
		return
	}
	parentHWND := win.NativeHandle()
	if parentHWND == 0 {
		return
	}
	h.dispatch(func() {
		h.loadingSig.Set(true)
		h.readySig.Set(false)
		h.errSig.Set("")
	})
	go h.loadDocumentAsync(gen, parentHWND, win, p, info, req.FilePath, useBounds)
}

func rectChanged(a, b ui.Rect) bool {
	return math.Abs(float64(a.X-b.X)) > 0.5 ||
		math.Abs(float64(a.Y-b.Y)) > 0.5 ||
		math.Abs(float64(a.W-b.W)) > 0.5 ||
		math.Abs(float64(a.H-b.H)) > 0.5
}

// Pure white #FFFFFF in COLORREF (0x00BBGGRR) matching the Fancun Obsidian Ink canvas.
const officePreviewBGColor uint32 = 0x00FFFFFF

func computeScreenRect(parentHWND uintptr, b ui.Rect) (scrX, scrY, pxW, pxH int32, ok bool) {
	if parentHWND == 0 || b.W <= 2 || b.H <= 2 {
		return 0, 0, 0, 0, false
	}
	dpi := float64(96)
	if procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(parentHWND); d >= 48 && d <= 480 {
			dpi = float64(d)
		}
	}
	scale := dpi / 96.0
	pt := winPOINT{
		X: int32(math.Round(float64(b.X) * scale)),
		Y: int32(math.Round(float64(b.Y) * scale)),
	}
	r, _, _ := procClientToScreen.Call(parentHWND, uintptr(unsafe.Pointer(&pt)))
	if r == 0 {
		return 0, 0, 0, 0, false
	}
	w := int32(math.Round(float64(b.W) * scale))
	h := int32(math.Round(float64(b.H) * scale))
	if w < 10 || h < 10 {
		return 0, 0, 0, 0, false
	}
	return pt.X, pt.Y, w, h, true
}

func (h *officePreviewHost) loadDocumentAsync(
	gen uint64,
	parentHWND uintptr,
	win *mygo.Window,
	p *officePreviewPlatform,
	info previewHandlerInfo,
	filePath string,
	initialBounds ui.Rect,
) {
	winPath := filepath.Clean(filePath)
	var fileBytes []byte
	var stagedDir string
	if data, err := os.ReadFile(winPath); err == nil && len(data) > 0 {
		fileBytes = data
		winPath, stagedDir = stageTempCopyIfNeeded(winPath, data)
	}

	h.mu.Lock()
	if h.gen != gen {
		h.mu.Unlock()
		if stagedDir != "" {
			_ = os.RemoveAll(stagedDir)
		}
		return
	}
	curBounds := h.lastBounds
	if curBounds.W <= 2 || curBounds.H <= 2 {
		curBounds = initialBounds
	}
	occluded := h.occluded
	h.mu.Unlock()

	scrX, scrY, pxW, pxH, ok := computeScreenRect(parentHWND, curBounds)
	if !ok {
		scrX, scrY, pxW, pxH = 200, 120, 640, 560
	}

	errCh := make(chan error, 1)
	p.post(func() {
		h.mu.Lock()
		stale := h.gen != gen
		h.mu.Unlock()
		if stale {
			if stagedDir != "" {
				_ = os.RemoveAll(stagedDir)
			}
			errCh <- nil
			return
		}
		errCh <- p.mountPreviewLocked(parentHWND, info.clsid, winPath, stagedDir, fileBytes, scrX, scrY, pxW, pxH, officePreviewBGColor, !occluded)
	})
	err := <-errCh

	h.mu.Lock()
	if h.gen != gen {
		h.mu.Unlock()
		return
	}
	h.loading = false
	var errMsg string
	if err != nil {
		h.ready = false
		h.lastErr = err.Error()
		errMsg = err.Error()
	} else {
		h.ready = true
		h.lastErr = ""
	}
	latestBounds := h.lastBounds
	latestOccluded := h.occluded
	h.mu.Unlock()

	if err == nil && latestBounds.W > 2 && latestBounds.H > 2 {
		if sx, sy, sw, sh, ok2 := computeScreenRect(parentHWND, latestBounds); ok2 {
			p.post(func() {
				p.repositionLocked(parentHWND, sx, sy, sw, sh, !latestOccluded && !p.winHidden)
			})
		}
	}
	h.dispatch(func() {
		h.loadingSig.Set(false)
		h.readySig.Set(err == nil)
		h.errSig.Set(errMsg)
	})
}

func (h *officePreviewHost) Reload() {
	if h == nil {
		return
	}
	h.mu.Lock()
	req := officePreviewRequest{FilePath: h.activePath}
	h.activeKey = ""
	h.mu.Unlock()
	if req.FilePath != "" {
		h.EnsureTarget(req)
	}
}

func (h *officePreviewHost) Release() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.activeKey == "" && !h.loading && !h.ready && h.platformImpl == nil {
		h.mu.Unlock()
		return
	}
	h.gen++
	h.activeKey = ""
	h.activePath = ""
	h.loading = false
	h.ready = false
	h.lastErr = ""
	p := h.platformImpl
	h.mu.Unlock()

	if p != nil {
		done := make(chan struct{})
		p.post(func() {
			p.unloadLocked()
			close(done)
		})
		select {
		case <-done:
		case <-time.After(1500 * time.Millisecond):
		}
	}
	h.dispatch(func() {
		h.loadingSig.Set(false)
		h.readySig.Set(false)
		h.errSig.Set("")
	})
}

func (h *officePreviewHost) Close() {
	if h == nil {
		return
	}
	h.Release()
	h.mu.Lock()
	unsubs := h.unsubs
	h.unsubs = nil
	p := h.platformImpl
	h.platformImpl = nil
	h.mu.Unlock()

	for _, u := range unsubs {
		if u != nil {
			u()
		}
	}
	if p != nil {
		p.stop()
	}
}

func (h *officePreviewHost) ensurePlatformLocked() *officePreviewPlatform {
	if h.platformImpl == nil {
		h.platformImpl = newOfficePreviewPlatform()
	}
	return h.platformImpl
}

type officePreviewPlatform struct {
	mu      sync.Mutex
	tid     uint32
	closed  bool
	queue   []func()
	readyCh chan struct{}

	hostHWND  uintptr
	ownerHWND uintptr
	ph        *comUnknown
	stream    *comUnknown
	stagedDir string
	bgColor   uint32
	winHidden bool
}

func newOfficePreviewPlatform() *officePreviewPlatform {
	p := &officePreviewPlatform{
		readyCh: make(chan struct{}),
		bgColor: officePreviewBGColor,
	}
	go p.staLoop()
	<-p.readyCh
	return p
}

func (p *officePreviewPlatform) post(fn func()) {
	if p == nil || fn == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.queue = append(p.queue, fn)
	tid := p.tid
	p.mu.Unlock()
	if tid != 0 {
		procPostThreadMessageW.Call(uintptr(tid), wmWakeWorker, 0, 0)
	}
}

func (p *officePreviewPlatform) stop() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	tid := p.tid
	p.mu.Unlock()
	if tid != 0 {
		procPostThreadMessageW.Call(uintptr(tid), wmQuit, 0, 0)
	}
}

func (p *officePreviewPlatform) drainQueue() {
	for {
		p.mu.Lock()
		if len(p.queue) == 0 {
			p.mu.Unlock()
			return
		}
		batch := p.queue
		p.queue = nil
		p.mu.Unlock()
		for _, fn := range batch {
			fn()
		}
	}
}

func (p *officePreviewPlatform) staLoop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	coInited := hr == 0 || hr == 1
	if coInited {
		defer procCoUninitialize.Call()
	}

	tidRet, _, _ := procGetCurrentThreadId.Call()
	p.mu.Lock()
	p.tid = uint32(tidRet)
	p.mu.Unlock()

	var msg winMSG
	// Force-create the Win32 thread message queue BEFORE signalling readyCh so
	// concurrent PostThreadMessageW calls never drop messages or deadlock startup.
	procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 0)
	procPostThreadMessageW.Call(tidRet, wmWakeWorker, 0, 0)
	close(p.readyCh)

	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		if msg.Message == wmWakeWorker {
			p.drainQueue()
			continue
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		p.drainQueue()
	}
	p.unloadLocked()
}

func ensureOfficeHostWindowClass() *uint16 {
	officeHostClassOnce.Do(func() {
		name, _ := syscall.UTF16PtrFromString("FancunWorkDocsOfficePreviewHost")
		hInst, _, _ := procGetModuleHandleW.Call(0)
		wc := winWNDCLASSEXW{
			CbSize:        uint32(unsafe.Sizeof(winWNDCLASSEXW{})),
			LpfnWndProc:   syscall.NewCallback(officeHostWndProc),
			HInstance:     hInst,
			LpszClassName: name,
		}
		procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		officeHostClassName = name
	})
	return officeHostClassName
}

func officeHostWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch uint32(msg) {
	case wmEraseBkgnd:
		officeHostInstMu.RLock()
		inst := officeHostByHWND[hwnd]
		officeHostInstMu.RUnlock()
		if inst != nil {
			var rc winRECT
			procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
			brush, _, _ := procCreateSolidBrush.Call(uintptr(inst.bgColor))
			if brush != 0 {
				procFillRect.Call(wParam, uintptr(unsafe.Pointer(&rc)), brush)
				procDeleteObject.Call(brush)
				return 1
			}
		}
	case wmSize:
		officeHostInstMu.RLock()
		inst := officeHostByHWND[hwnd]
		officeHostInstMu.RUnlock()
		if inst != nil && inst.ph != nil {
			var rc winRECT
			procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
			if rc.Right > 0 && rc.Bottom > 0 {
				_ = comPreviewSetRect(inst.ph, &rc)
			}
		}
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}

func (p *officePreviewPlatform) mountPreviewLocked(
	ownerHWND uintptr,
	clsidStr string,
	winPath string,
	stagedDir string,
	fileBytes []byte,
	scrX, scrY, pxW, pxH int32,
	bgColor uint32,
	visible bool,
) error {
	p.unloadLocked()
	p.stagedDir = stagedDir
	p.bgColor = bgColor

	cls := ensureOfficeHostWindowClass()
	hInst, _, _ := procGetModuleHandleW.Call(0)
	hwnd, _, lastErr := procCreateWindowExW.Call(
		wsExToolWindow,
		uintptr(unsafe.Pointer(cls)),
		0,
		wsPopup|wsClipChildren|wsClipSiblings,
		uintptr(scrX),
		uintptr(scrY),
		uintptr(pxW),
		uintptr(pxH),
		ownerHWND,
		0,
		hInst,
		0,
	)
	if hwnd == 0 {
		return fmt.Errorf("创建本机预览容器窗口失败: %v", lastErr)
	}
	p.hostHWND = hwnd
	p.ownerHWND = ownerHWND
	officeHostInstMu.Lock()
	officeHostByHWND[hwnd] = p
	officeHostInstMu.Unlock()

	clsidPtr, err := syscall.UTF16PtrFromString(clsidStr)
	if err != nil {
		p.unloadLocked()
		return err
	}
	var clsid winGUID
	if hr, _, _ := procCLSIDFromString.Call(uintptr(unsafe.Pointer(clsidPtr)), uintptr(unsafe.Pointer(&clsid))); int32(hr) < 0 {
		runtime.KeepAlive(clsidPtr)
		p.unloadLocked()
		return fmt.Errorf("无效的预览器 CLSID %s (0x%08x)", clsidStr, uint32(hr))
	}
	runtime.KeepAlive(clsidPtr)

	var ph *comUnknown
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsid)),
		0,
		clsctxLocalServer|clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIPreviewHandler)),
		uintptr(unsafe.Pointer(&ph)),
	)
	if int32(hr) < 0 || ph == nil {
		p.unloadLocked()
		return fmt.Errorf("启动本机 Office 预览组件失败 (0x%08x)", uint32(hr))
	}
	p.ph = ph

	if initErr := p.initializeHandlerLocked(ph, winPath, fileBytes); initErr != nil {
		p.unloadLocked()
		return initErr
	}

	if vis := comQueryInterface(ph, &iidIPreviewHandlerVisuals); vis != nil {
		_ = comCall1(vis, 3, uintptr(bgColor))
		comRelease(vis)
	}

	clientRC := winRECT{Left: 0, Top: 0, Right: pxW, Bottom: pxH}
	if hr := comPreviewSetWindow(ph, hwnd, &clientRC); int32(hr) < 0 {
		p.unloadLocked()
		return fmt.Errorf("绑定 Office 预览窗口失败 (0x%08x)", uint32(hr))
	}
	if visible && isParentWindowActiveAndVisible(ownerHWND) {
		procShowWindow.Call(hwnd, swShowNA)
	}
	if hr := comPreviewDoPreview(ph); int32(hr) < 0 {
		p.unloadLocked()
		return fmt.Errorf("Office 渲染预览失败 (0x%08x)", uint32(hr))
	}
	_ = comPreviewSetRect(ph, &clientRC)
	return nil
}

func (p *officePreviewPlatform) initializeHandlerLocked(ph *comUnknown, winPath string, fileBytes []byte) error {
	// 1. Prefer IInitializeWithStream so the source file on disk is never locked while previewed.
	if len(fileBytes) > 0 {
		if initStream := comQueryInterface(ph, &iidIInitializeWithStream); initStream != nil {
			streamAddr, _, _ := procSHCreateMemStream.Call(uintptr(unsafe.Pointer(&fileBytes[0])), uintptr(len(fileBytes)))
			runtime.KeepAlive(fileBytes)
			if streamAddr != 0 {
				hr := comCall2(initStream, 3, streamAddr, stgmRead)
				comRelease(initStream)
				if int32(hr) >= 0 {
					var stObj *comUnknown
					*(*uintptr)(unsafe.Pointer(&stObj)) = streamAddr
					p.stream = stObj
					return nil
				}
				var stObj *comUnknown
				*(*uintptr)(unsafe.Pointer(&stObj)) = streamAddr
				comRelease(stObj)
			} else {
				comRelease(initStream)
			}
		}
	}

	// 2. Fallback: IInitializeWithFile
	if winPath != "" {
		if initFile := comQueryInterface(ph, &iidIInitializeWithFile); initFile != nil {
			pathPtr, err := syscall.UTF16PtrFromString(winPath)
			if err == nil {
				hr := comCall2(initFile, 3, uintptr(unsafe.Pointer(pathPtr)), stgmRead)
				runtime.KeepAlive(pathPtr)
				comRelease(initFile)
				if int32(hr) >= 0 {
					return nil
				}
			} else {
				comRelease(initFile)
			}
		}
	}

	// 3. Fallback: IInitializeWithItem via SHCreateItemFromParsingName
	if winPath != "" {
		if initItem := comQueryInterface(ph, &iidIInitializeWithItem); initItem != nil {
			pathPtr, err := syscall.UTF16PtrFromString(winPath)
			if err == nil {
				var shellItem *comUnknown
				hrCreate, _, _ := procSHCreateItemFromParsing.Call(
					uintptr(unsafe.Pointer(pathPtr)),
					0,
					uintptr(unsafe.Pointer(&iidIShellItem)),
					uintptr(unsafe.Pointer(&shellItem)),
				)
				runtime.KeepAlive(pathPtr)
				if int32(hrCreate) >= 0 && shellItem != nil {
					hr := comCall2(initItem, 3, uintptr(unsafe.Pointer(shellItem)), stgmRead)
					comRelease(shellItem)
					comRelease(initItem)
					if int32(hr) >= 0 {
						return nil
					}
				} else {
					comRelease(initItem)
				}
			} else {
				comRelease(initItem)
			}
		}
	}

	return fmt.Errorf("Office 预览组件无法加载该文档，可点击右上角用桌面 Office 打开")
}

func isParentWindowActiveAndVisible(ownerHWND uintptr) bool {
	if ownerHWND == 0 {
		return false
	}
	vis, _, _ := procIsWindowVisible.Call(ownerHWND)
	iconic, _, _ := procIsIconic.Call(ownerHWND)
	return vis != 0 && iconic == 0
}

func (p *officePreviewPlatform) repositionLocked(ownerHWND uintptr, scrX, scrY, pxW, pxH int32, visible bool) {
	if p.hostHWND == 0 {
		return
	}
	procSetWindowPos.Call(
		p.hostHWND,
		0,
		uintptr(scrX),
		uintptr(scrY),
		uintptr(pxW),
		uintptr(pxH),
		swpNoZOrder|swpNoActivate,
	)
	if p.ph != nil {
		rc := winRECT{Left: 0, Top: 0, Right: pxW, Bottom: pxH}
		_ = comPreviewSetRect(p.ph, &rc)
	}
	p.applyVisibilityLocked(visible && isParentWindowActiveAndVisible(ownerHWND))
}

func (p *officePreviewPlatform) applyVisibilityLocked(show bool) {
	if p.hostHWND == 0 {
		return
	}
	if show {
		procShowWindow.Call(p.hostHWND, swShowNA)
	} else {
		procShowWindow.Call(p.hostHWND, swHide)
	}
}

func (p *officePreviewPlatform) unloadLocked() {
	if p.ph != nil {
		_ = comPreviewUnload(p.ph)
		comRelease(p.ph)
		p.ph = nil
	}
	if p.stream != nil {
		comRelease(p.stream)
		p.stream = nil
	}
	if p.hostHWND != 0 {
		hwnd := p.hostHWND
		p.hostHWND = 0
		p.ownerHWND = 0
		officeHostInstMu.Lock()
		delete(officeHostByHWND, hwnd)
		officeHostInstMu.Unlock()
		if ok, _, _ := procIsWindow.Call(hwnd); ok != 0 {
			procDestroyWindow.Call(hwnd)
		}
	}
	if p.stagedDir != "" {
		_ = os.RemoveAll(p.stagedDir)
		p.stagedDir = ""
	}
}

type comUnknown struct {
	vtbl *[16]uintptr
}

func comQueryInterface(obj *comUnknown, iid *winGUID) *comUnknown {
	if obj == nil || obj.vtbl == nil || iid == nil {
		return nil
	}
	var out *comUnknown
	hr, _, _ := syscall.SyscallN(obj.vtbl[0], uintptr(unsafe.Pointer(obj)), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	if int32(hr) < 0 {
		return nil
	}
	return out
}

func comRelease(obj *comUnknown) {
	if obj == nil || obj.vtbl == nil {
		return
	}
	_, _, _ = syscall.SyscallN(obj.vtbl[2], uintptr(unsafe.Pointer(obj)))
}

func comCall1(obj *comUnknown, idx int, a1 uintptr) uintptr {
	hr, _, _ := syscall.SyscallN(obj.vtbl[idx], uintptr(unsafe.Pointer(obj)), a1)
	return hr
}

func comCall2(obj *comUnknown, idx int, a1, a2 uintptr) uintptr {
	hr, _, _ := syscall.SyscallN(obj.vtbl[idx], uintptr(unsafe.Pointer(obj)), a1, a2)
	return hr
}

func comPreviewSetWindow(ph *comUnknown, hwnd uintptr, rc *winRECT) uintptr {
	return comCall2(ph, 3, hwnd, uintptr(unsafe.Pointer(rc)))
}

func comPreviewSetRect(ph *comUnknown, rc *winRECT) uintptr {
	return comCall1(ph, 4, uintptr(unsafe.Pointer(rc)))
}

func comPreviewDoPreview(ph *comUnknown) uintptr {
	hr, _, _ := syscall.SyscallN(ph.vtbl[5], uintptr(unsafe.Pointer(ph)))
	return hr
}

func comPreviewUnload(ph *comUnknown) uintptr {
	hr, _, _ := syscall.SyscallN(ph.vtbl[6], uintptr(unsafe.Pointer(ph)))
	return hr
}
