//go:build windows

package setupstub

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
)

const rpcEChangedMode = 0x80010106

var (
	shell32SetupStub            = windows.NewLazySystemDLL("shell32.dll")
	procSHChangeNotifySetupStub = shell32SetupStub.NewProc("SHChangeNotify")

	clsidShellLink  = ole.NewGUID("{00021401-0000-0000-C000-000000000046}")
	iidIShellLinkW  = ole.NewGUID("{000214F9-0000-0000-C000-000000000046}")
	iidIPersistFile = ole.NewGUID("{0000010B-0000-0000-C000-000000000046}")
)

type iShellLinkW struct {
	vtbl *iShellLinkWVtbl
}

type iShellLinkWVtbl struct {
	QueryInterface      uintptr
	AddRef              uintptr
	Release             uintptr
	GetPath             uintptr
	GetIDList           uintptr
	SetIDList           uintptr
	GetDescription      uintptr
	SetDescription      uintptr
	GetWorkingDirectory uintptr
	SetWorkingDirectory uintptr
	GetArguments        uintptr
	SetArguments        uintptr
	GetHotkey           uintptr
	SetHotkey           uintptr
	GetShowCmd          uintptr
	SetShowCmd          uintptr
	GetIconLocation     uintptr
	SetIconLocation     uintptr
	SetRelativePath     uintptr
	Resolve             uintptr
	SetPath             uintptr
}

type iPersistFile struct {
	vtbl *iPersistFileVtbl
}

type iPersistFileVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	GetClassID     uintptr
	IsDirty        uintptr
	Load           uintptr
	Save           uintptr
	SaveCompleted  uintptr
	GetCurFile     uintptr
}

func checkShortcutHR(hr uintptr, action string) error {
	if int32(hr) < 0 {
		return fmt.Errorf("%s: %w", action, ole.NewError(hr))
	}
	return nil
}

func parseShortcutIconLocation(iconPath string) (string, int32) {
	trimmed := strings.TrimSpace(iconPath)
	if idx := strings.LastIndex(trimmed, ","); idx > 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(trimmed[idx+1:])); err == nil {
			return strings.TrimSpace(trimmed[:idx]), int32(n)
		}
	}
	return trimmed, 0
}

// createShortcut creates a Windows .lnk file using native Unicode COM interfaces
// (IShellLinkW + IPersistFile) so non-ASCII shortcut names such as "方寸工作文档.lnk"
// succeed regardless of the Windows system ANSI code page.
func createShortcut(targetPath string, shortcutPath string, iconPath string, arguments string) error {
	if err := os.MkdirAll(filepath.Dir(shortcutPath), 0o755); err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	uninitCOM := true
	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
		if oleErr, ok := err.(*ole.OleError); ok {
			switch oleErr.Code() {
			case installerCoInitSFalse:
				// S_FALSE still increments the thread COM init count.
			case rpcEChangedMode:
				uninitCOM = false
			default:
				return fmt.Errorf("initialize COM for shortcut: %w", err)
			}
		} else {
			return fmt.Errorf("initialize COM for shortcut: %w", err)
		}
	}
	if uninitCOM {
		defer ole.CoUninitialize()
	}

	unk, err := ole.CreateInstance(clsidShellLink, iidIShellLinkW)
	if err != nil {
		return fmt.Errorf("create IShellLinkW: %w", err)
	}
	defer unk.Release()

	link := (*iShellLinkW)(unsafe.Pointer(unk))

	targetPtr, err := windows.UTF16PtrFromString(targetPath)
	if err != nil {
		return fmt.Errorf("encode shortcut target: %w", err)
	}
	hr, _, _ := syscall.SyscallN(
		link.vtbl.SetPath,
		uintptr(unsafe.Pointer(link)),
		uintptr(unsafe.Pointer(targetPtr)),
	)
	if err := checkShortcutHR(hr, "set shortcut target"); err != nil {
		return err
	}

	workDirPtr, err := windows.UTF16PtrFromString(filepath.Dir(targetPath))
	if err != nil {
		return fmt.Errorf("encode shortcut working directory: %w", err)
	}
	hr, _, _ = syscall.SyscallN(
		link.vtbl.SetWorkingDirectory,
		uintptr(unsafe.Pointer(link)),
		uintptr(unsafe.Pointer(workDirPtr)),
	)
	if err := checkShortcutHR(hr, "set shortcut working directory"); err != nil {
		return err
	}

	if arguments != "" {
		argsPtr, err := windows.UTF16PtrFromString(arguments)
		if err != nil {
			return fmt.Errorf("encode shortcut arguments: %w", err)
		}
		hr, _, _ = syscall.SyscallN(
			link.vtbl.SetArguments,
			uintptr(unsafe.Pointer(link)),
			uintptr(unsafe.Pointer(argsPtr)),
		)
		if err := checkShortcutHR(hr, "set shortcut arguments"); err != nil {
			return err
		}
	}

	if iconPath != "" {
		iconFile, iconIndex := parseShortcutIconLocation(iconPath)
		iconPtr, err := windows.UTF16PtrFromString(iconFile)
		if err != nil {
			return fmt.Errorf("encode shortcut icon: %w", err)
		}
		hr, _, _ = syscall.SyscallN(
			link.vtbl.SetIconLocation,
			uintptr(unsafe.Pointer(link)),
			uintptr(unsafe.Pointer(iconPtr)),
			uintptr(iconIndex),
		)
		if err := checkShortcutHR(hr, "set shortcut icon"); err != nil {
			return err
		}
	}

	var persist *iPersistFile
	hr, _, _ = syscall.SyscallN(
		link.vtbl.QueryInterface,
		uintptr(unsafe.Pointer(link)),
		uintptr(unsafe.Pointer(iidIPersistFile)),
		uintptr(unsafe.Pointer(&persist)),
	)
	if err := checkShortcutHR(hr, "query IPersistFile"); err != nil {
		return err
	}
	defer syscall.SyscallN(persist.vtbl.Release, uintptr(unsafe.Pointer(persist)))

	shortcutPtr, err := windows.UTF16PtrFromString(shortcutPath)
	if err != nil {
		return fmt.Errorf("encode shortcut path: %w", err)
	}
	hr, _, _ = syscall.SyscallN(
		persist.vtbl.Save,
		uintptr(unsafe.Pointer(persist)),
		uintptr(unsafe.Pointer(shortcutPtr)),
		1,
	)
	if err := checkShortcutHR(hr, "save shortcut"); err != nil {
		return err
	}
	return nil
}

func refreshShell() {
	procSHChangeNotifySetupStub.Call(0x08000000, 0, 0, 0)
}
