//go:build windows

package setupstub

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
)

func readShortcutForTest(t *testing.T, shortcutPath string) (target, workDir, args, icon string) {
	t.Helper()
	unk, err := ole.CreateInstance(clsidShellLink, iidIShellLinkW)
	if err != nil {
		t.Fatalf("create IShellLinkW reader: %v", err)
	}
	defer unk.Release()
	link := (*iShellLinkW)(unsafe.Pointer(unk))

	var persist *iPersistFile
	hr, _, _ := syscall.SyscallN(
		link.vtbl.QueryInterface,
		uintptr(unsafe.Pointer(link)),
		uintptr(unsafe.Pointer(iidIPersistFile)),
		uintptr(unsafe.Pointer(&persist)),
	)
	if err := checkShortcutHR(hr, "query IPersistFile reader"); err != nil {
		t.Fatal(err)
	}
	defer syscall.SyscallN(persist.vtbl.Release, uintptr(unsafe.Pointer(persist)))

	pathPtr, err := windows.UTF16PtrFromString(shortcutPath)
	if err != nil {
		t.Fatal(err)
	}
	hr, _, _ = syscall.SyscallN(persist.vtbl.Load, uintptr(unsafe.Pointer(persist)), uintptr(unsafe.Pointer(pathPtr)), 0)
	if err := checkShortcutHR(hr, "load shortcut"); err != nil {
		t.Fatal(err)
	}

	buf := make([]uint16, 1024)
	hr, _, _ = syscall.SyscallN(link.vtbl.GetPath, uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0)
	if err := checkShortcutHR(hr, "get shortcut target"); err != nil {
		t.Fatal(err)
	}
	target = windows.UTF16ToString(buf)

	buf = make([]uint16, 1024)
	hr, _, _ = syscall.SyscallN(link.vtbl.GetWorkingDirectory, uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if err := checkShortcutHR(hr, "get shortcut working dir"); err != nil {
		t.Fatal(err)
	}
	workDir = windows.UTF16ToString(buf)

	buf = make([]uint16, 1024)
	hr, _, _ = syscall.SyscallN(link.vtbl.GetArguments, uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if err := checkShortcutHR(hr, "get shortcut arguments"); err != nil {
		t.Fatal(err)
	}
	args = windows.UTF16ToString(buf)

	buf = make([]uint16, 1024)
	var iconIdx int32
	hr, _, _ = syscall.SyscallN(link.vtbl.GetIconLocation, uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&iconIdx)))
	if err := checkShortcutHR(hr, "get shortcut icon"); err != nil {
		t.Fatal(err)
	}
	icon = windows.UTF16ToString(buf)
	return target, workDir, args, icon
}

func TestCreateShortcutOnInitializedCOMThread(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !initializeInstallerCOM() {
		t.Fatal("initialize COM for test")
	}
	defer ole.CoUninitialize()

	dir := t.TempDir()
	exe := filepath.Join(dir, "fancun.exe")
	ico := filepath.Join(dir, "logo.ico")
	if err := os.WriteFile(exe, []byte("stub"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Fancun.lnk", "Uninstall Fancun.lnk", "方寸工作文档.lnk", "Uninstall 方寸工作文档.lnk"} {
		shortcut := filepath.Join(dir, name)
		if err := createShortcut(exe, shortcut, ico, "--uninstall"); err != nil {
			t.Fatalf("create %s on initialized COM thread: %v", name, err)
		}
		if _, err := os.Stat(shortcut); err != nil {
			t.Fatalf("shortcut missing: %v", err)
		}
		gotTarget, gotWorkDir, gotArgs, gotIcon := readShortcutForTest(t, shortcut)
		if !strings.EqualFold(filepath.Base(gotTarget), "fancun.exe") {
			t.Fatalf("shortcut %s target mismatch: got %q", name, gotTarget)
		}
		if gotWorkDir == "" {
			t.Fatalf("shortcut %s working dir empty", name)
		}
		if gotArgs != "--uninstall" {
			t.Fatalf("shortcut %s args mismatch: got %q", name, gotArgs)
		}
		if !strings.EqualFold(filepath.Base(gotIcon), "logo.ico") {
			t.Fatalf("shortcut %s icon mismatch: got %q", name, gotIcon)
		}
	}
}
