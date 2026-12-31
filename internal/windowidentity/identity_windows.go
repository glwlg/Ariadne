//go:build windows

package windowidentity

import (
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"fancun/assets"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

var (
	shell32WinID                    = windows.NewLazySystemDLL("shell32.dll")
	user32WinID                     = windows.NewLazySystemDLL("user32.dll")
	procSHGetPropertyStoreForWindow = shell32WinID.NewProc("SHGetPropertyStoreForWindow")
	procIsWindowWinID               = user32WinID.NewProc("IsWindow")
)

var (
	iidIPropertyStore = windows.GUID{
		Data1: 0x886d8eeb,
		Data2: 0x8cf2,
		Data3: 0x4446,
		Data4: [8]byte{0x8d, 0x02, 0xcd, 0xba, 0x1d, 0xbd, 0xcf, 0x99},
	}
	fmtIDAppUserModel = windows.GUID{
		Data1: 0x9f4c2855,
		Data2: 0x9f79,
		Data3: 0x4b39,
		Data4: [8]byte{0xa8, 0xd0, 0xe1, 0xd4, 0x2d, 0xe1, 0xd5, 0xf3},
	}
	pkeyAppUserModelID = propertyKey{
		Format: fmtIDAppUserModel,
		ID:     5,
	}
	pkeyAppUserModelRelaunchCommand = propertyKey{
		Format: fmtIDAppUserModel,
		ID:     2,
	}
	pkeyAppUserModelRelaunchIconResource = propertyKey{
		Format: fmtIDAppUserModel,
		ID:     3,
	}
	pkeyAppUserModelRelaunchDisplayName = propertyKey{
		Format: fmtIDAppUserModel,
		ID:     4,
	}
)

const vtLPWSTR = 31

type propertyKey struct {
	Format windows.GUID
	ID     uint32
}

// propVariant mirrors Win32 PROPVARIANT on 64-bit Windows (24 bytes total).
type propVariant struct {
	VT   uint16
	_    [3]uint16
	Val  uint64
	Val2 uint64
}

type iPropertyStoreVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	GetCount       uintptr
	GetAt          uintptr
	GetValue       uintptr
	SetValue       uintptr
	Commit         uintptr
}

type iPropertyStore struct {
	vtbl *iPropertyStoreVtbl
}

func applyNativeIdentity(win *mygo.Window, id assets.ModuleIdentity) {
	if win == nil || win.IsDestroyed() || strings.TrimSpace(id.AppID) == "" {
		return
	}
	iconRes, relaunchCmd := resolveRelaunchProperties(id, "")
	mygo.RunOnMain(func() {
		if win.IsDestroyed() {
			return
		}
		hwnd := win.NativeHandle()
		if !isValidHWND(hwnd) {
			return
		}
		applyHWNDProperties(hwnd, id.AppID, id.DisplayName, iconRes, relaunchCmd)
	})
}

func isValidHWND(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procIsWindowWinID.Call(hwnd)
	return r != 0
}

func applyHWNDProperties(hwnd uintptr, appID, displayName, iconRes, relaunchCmd string) {
	var store *iPropertyStore
	hr, _, _ := procSHGetPropertyStoreForWindow.Call(
		hwnd,
		uintptr(unsafe.Pointer(&iidIPropertyStore)),
		uintptr(unsafe.Pointer(&store)),
	)
	if int32(hr) < 0 || store == nil || store.vtbl == nil {
		return
	}
	defer syscall.SyscallN(store.vtbl.Release, uintptr(unsafe.Pointer(store)))

	setPropString(store, pkeyAppUserModelID, appID)
	if displayName != "" {
		setPropString(store, pkeyAppUserModelRelaunchDisplayName, displayName)
	}
	if iconRes != "" {
		setPropString(store, pkeyAppUserModelRelaunchIconResource, iconRes)
	}
	if relaunchCmd != "" {
		setPropString(store, pkeyAppUserModelRelaunchCommand, relaunchCmd)
	}
	_, _, _ = syscall.SyscallN(store.vtbl.Commit, uintptr(unsafe.Pointer(store)))
}

func setPropString(store *iPropertyStore, key propertyKey, value string) {
	u16, err := windows.UTF16FromString(value)
	if err != nil || len(u16) == 0 {
		return
	}
	pv := propVariant{
		VT:  vtLPWSTR,
		Val: uint64(uintptr(unsafe.Pointer(&u16[0]))),
	}
	_, _, _ = syscall.SyscallN(
		store.vtbl.SetValue,
		uintptr(unsafe.Pointer(store)),
		uintptr(unsafe.Pointer(&key)),
		uintptr(unsafe.Pointer(&pv)),
	)
	runtime.KeepAlive(u16)
}
