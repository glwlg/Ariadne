//go:build windows

package diskradar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"fancun/internal/platform"

	"golang.org/x/sys/windows"
)

const rustDiskRadarDLLName = "fancun_diskradar.dll"

type rustDiskRadarDLL struct {
	dll          *windows.LazyDLL
	scanFn       *windows.LazyProc
	scanStreamFn *windows.LazyProc
	cancelFn     *windows.LazyProc
	freeFn       *windows.LazyProc
}

var (
	diskRadarDLLOnce sync.Once
	diskRadarDLLInst *rustDiskRadarDLL
	diskRadarDLLErr  error

	// nativeScanMu serializes all native DLL invocations because fancun_diskradar.dll
	// uses a single global CANCEL_FLAG and Go binds single global progress/snapshot callbacks.
	// A newly started scan waits for any canceled prior scan to exit before overwriting
	// callbacks or letting the DLL reset CANCEL_FLAG.
	nativeScanMu sync.Mutex

	activeProgressMu sync.Mutex
	activeProgressCb func(files, dirs, bytes uint64)
	rustProgressOnce sync.Once
	rustProgressPtr  uintptr

	activeSnapshotMu sync.Mutex
	activeSnapshotCb func(*ScanResult)
	rustSnapshotOnce sync.Once
	rustSnapshotPtr  uintptr
)

func loadRustDiskRadarDLL() (*rustDiskRadarDLL, error) {
	diskRadarDLLOnce.Do(func() {
		dllPath := findRustDiskRadarDLLPath()
		if dllPath == "" {
			diskRadarDLLErr = errors.New("fancun_diskradar.dll not found")
			return
		}
		dll := windows.NewLazyDLL(dllPath)
		if err := dll.Load(); err != nil {
			diskRadarDLLErr = fmt.Errorf("load %s: %w", dllPath, err)
			return
		}
		inst := &rustDiskRadarDLL{
			dll:          dll,
			scanFn:       dll.NewProc("fancun_diskradar_scan"),
			scanStreamFn: dll.NewProc("fancun_diskradar_scan_stream"),
			cancelFn:     dll.NewProc("fancun_diskradar_cancel"),
			freeFn:       dll.NewProc("fancun_diskradar_free"),
		}
		for _, proc := range []*windows.LazyProc{inst.scanFn, inst.cancelFn, inst.freeFn} {
			if err := proc.Find(); err != nil {
				diskRadarDLLErr = fmt.Errorf("resolve symbol in %s: %w", dllPath, err)
				return
			}
		}
		if err := inst.scanStreamFn.Find(); err != nil {
			inst.scanStreamFn = nil
		}
		diskRadarDLLInst = inst
	})
	return diskRadarDLLInst, diskRadarDLLErr
}

func findRustDiskRadarDLLPath() string {
	var candidates []string
	if envPath := strings.TrimSpace(os.Getenv("FANCUN_DISKRADAR_DLL")); envPath != "" {
		candidates = append(candidates, envPath)
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "disk-radar", rustDiskRadarDLLName),
			filepath.Join(dir, rustDiskRadarDLLName),
		)
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		candidates = append(candidates,
			filepath.Join(wd, "bin", "disk-radar", rustDiskRadarDLLName),
			filepath.Join(wd, "native", "fancun-diskradar", "target", "x86_64-pc-windows-msvc", "release", rustDiskRadarDLLName),
		)
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

func getRustProgressCallbackPtr() uintptr {
	rustProgressOnce.Do(func() {
		rustProgressPtr = windows.NewCallback(func(files, dirs, bytes uintptr) uintptr {
			activeProgressMu.Lock()
			cb := activeProgressCb
			activeProgressMu.Unlock()
			if cb != nil {
				cb(uint64(files), uint64(dirs), uint64(bytes))
			}
			return 0
		})
	})
	return rustProgressPtr
}

func getRustSnapshotCallbackPtr() uintptr {
	rustSnapshotOnce.Do(func() {
		rustSnapshotPtr = windows.NewCallback(func(ptr, length uintptr) uintptr {
			if ptr == 0 || length == 0 {
				return 0
			}
			activeSnapshotMu.Lock()
			cb := activeSnapshotCb
			activeSnapshotMu.Unlock()
			if cb == nil {
				return 0
			}
			raw := unsafe.Slice((*byte)(unsafe.Pointer(ptr)), int(length))
			var snap ScanResult
			if err := json.Unmarshal(raw, &snap); err == nil && snap.Tree != nil {
				snap.Partial = true
				cb(&snap)
			}
			return 0
		})
	})
	return rustSnapshotPtr
}

func cancelNativeScan() {
	if dll, err := loadRustDiskRadarDLL(); err == nil && dll != nil {
		_, _, _ = dll.cancelFn.Call()
	}
}

func scanPathBackend(
	ctx context.Context,
	root string,
	maxDepth int,
	onProgress func(files, dirs, bytes uint64),
	onSnapshot func(*ScanResult),
) (*ScanResult, error) {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" {
		return nil, errors.New("扫描路径为空")
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, ErrScanCancelled
	}

	dll, err := loadRustDiskRadarDLL()
	if err != nil {
		return scanGoFallback(ctx, trimmed, maxDepth, onProgress, onSnapshot)
	}

	if maxDepth <= 0 {
		maxDepth = 8
	}

	res, fallback, err := runNativeDLLScan(ctx, dll, trimmed, maxDepth, onProgress, onSnapshot)
	if fallback {
		return scanGoFallback(ctx, trimmed, maxDepth, onProgress, onSnapshot)
	}
	return res, err
}

func runNativeDLLScan(
	ctx context.Context,
	dll *rustDiskRadarDLL,
	trimmed string,
	maxDepth int,
	onProgress func(files, dirs, bytes uint64),
	onSnapshot func(*ScanResult),
) (*ScanResult, bool, error) {
	nativeScanMu.Lock()
	defer nativeScanMu.Unlock()

	if ctx != nil && ctx.Err() != nil {
		return nil, false, ErrScanCancelled
	}

	rootBytes := []byte(trimmed)

	activeProgressMu.Lock()
	activeProgressCb = onProgress
	activeProgressMu.Unlock()
	activeSnapshotMu.Lock()
	activeSnapshotCb = onSnapshot
	activeSnapshotMu.Unlock()
	defer func() {
		activeProgressMu.Lock()
		activeProgressCb = nil
		activeProgressMu.Unlock()
		activeSnapshotMu.Lock()
		activeSnapshotCb = nil
		activeSnapshotMu.Unlock()
	}()

	stopCancel := make(chan struct{})
	cancelDone := make(chan struct{})
	if ctx != nil {
		go func() {
			defer close(cancelDone)
			select {
			case <-ctx.Done():
				_, _, _ = dll.cancelFn.Call()
			case <-stopCancel:
			}
		}()
	} else {
		close(cancelDone)
	}
	defer func() {
		close(stopCancel)
		<-cancelDone
	}()

	var outPtr uintptr
	var outLen uintptr
	cbPtr := getRustProgressCallbackPtr()

	var ret uintptr
	if dll.scanStreamFn != nil && onSnapshot != nil {
		snapPtr := getRustSnapshotCallbackPtr()
		ret, _, _ = dll.scanStreamFn.Call(
			uintptr(unsafe.Pointer(&rootBytes[0])),
			uintptr(len(rootBytes)),
			uintptr(uint32(maxDepth)),
			cbPtr,
			snapPtr,
			uintptr(unsafe.Pointer(&outPtr)),
			uintptr(unsafe.Pointer(&outLen)),
		)
	} else {
		ret, _, _ = dll.scanFn.Call(
			uintptr(unsafe.Pointer(&rootBytes[0])),
			uintptr(len(rootBytes)),
			uintptr(uint32(maxDepth)),
			cbPtr,
			uintptr(unsafe.Pointer(&outPtr)),
			uintptr(unsafe.Pointer(&outLen)),
		)
	}

	code := int32(ret)
	if outPtr != 0 && outLen > 0 {
		defer dll.freeFn.Call(outPtr, outLen)
	}

	switch code {
	case 0:
		if outPtr == 0 || outLen == 0 {
			if ctx != nil && ctx.Err() != nil {
				return nil, false, ErrScanCancelled
			}
			return nil, true, nil
		}
		raw := unsafe.Slice((*byte)(unsafe.Pointer(outPtr)), int(outLen))
		var result ScanResult
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, false, fmt.Errorf("解析扫描结果失败: %w", err)
		}
		return &result, false, nil
	case 1:
		return nil, false, ErrScanCancelled
	case -1:
		return nil, false, fmt.Errorf("扫描参数无效: %s", trimmed)
	case -2:
		if ctx != nil && ctx.Err() != nil {
			return nil, false, ErrScanCancelled
		}
		if info, statErr := os.Lstat(trimmed); statErr != nil {
			return nil, false, statErr
		} else if !info.IsDir() {
			return nil, false, fmt.Errorf("扫描路径不是目录: %s", trimmed)
		}
		return nil, false, fmt.Errorf("无法扫描路径: %s", trimmed)
	default:
		if ctx != nil && ctx.Err() != nil {
			return nil, false, ErrScanCancelled
		}
		return nil, true, nil
	}
}

func inspectFallbackFile(path string, fi os.FileInfo, logical uint64) (physical uint64, cloudOnly bool, sparse bool) {
	const (
		attrSparse             = 0x00000200
		attrCompressed         = 0x00000800
		attrOffline            = 0x00001000
		attrRecallOnOpen       = 0x00040000
		attrPinned             = 0x00080000
		attrUnpinned           = 0x00100000
		attrRecallOnDataAccess = 0x00400000
	)
	var attrs uint32
	if sys, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && sys != nil {
		attrs = sys.FileAttributes
	}
	if attrs&(attrOffline|attrRecallOnOpen|attrRecallOnDataAccess) != 0 {
		return 0, true, false
	}
	if attrs&attrUnpinned != 0 && attrs&attrPinned == 0 {
		return 0, true, false
	}
	if attrs&(attrSparse|attrCompressed) != 0 || HasVirtualDiskExt(fi.Name()) {
		if comp, ok := queryCompressedFileSizeWin(path); ok {
			return comp, false, attrs&attrSparse != 0 || (logical > 0 && comp < logical)
		}
	}
	return logical, false, attrs&attrSparse != 0
}

var (
	kernel32DLL             = windows.NewLazySystemDLL("kernel32.dll")
	procGetCompressedSizeW  = kernel32DLL.NewProc("GetCompressedFileSizeW")
	shell32DLL              = windows.NewLazySystemDLL("shell32.dll")
	procSHFileOperationW    = shell32DLL.NewProc("SHFileOperationW")
)

func queryCompressedFileSizeWin(path string) (uint64, bool) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	var high uint32
	low, _, callErr := procGetCompressedSizeW.Call(
		uintptr(unsafe.Pointer(ptr)),
		uintptr(unsafe.Pointer(&high)),
	)
	if uint32(low) == 0xFFFFFFFF && callErr != nil && callErr != syscall.Errno(0) {
		return 0, false
	}
	return (uint64(high) << 32) | uint64(uint32(low)), true
}

// ListDrives enumerates mounted Windows drives along with label, filesystem type, and capacity.
func ListDrives() []DriveInfo {
	mask, err := windows.GetLogicalDrives()
	if err != nil || mask == 0 {
		return nil
	}
	drives := make([]DriveInfo, 0, 8)
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := fmt.Sprintf("%c:\\", 'A'+i)
		rootPtr, err := windows.UTF16PtrFromString(root)
		if err != nil {
			continue
		}
		driveType := windows.GetDriveType(rootPtr)
		// Include fixed, removable, and network drives (skip CD-ROM / no-root / unknown)
		if driveType != windows.DRIVE_FIXED && driveType != windows.DRIVE_REMOVABLE {
			continue
		}

		var volName [128]uint16
		var fsName [64]uint16
		_ = windows.GetVolumeInformation(
			rootPtr,
			&volName[0], uint32(len(volName)),
			nil, nil, nil,
			&fsName[0], uint32(len(fsName)),
		)
		label := windows.UTF16ToString(volName[:])
		fsType := windows.UTF16ToString(fsName[:])

		var freeAvail, totalBytes, totalFree uint64
		_ = windows.GetDiskFreeSpaceEx(rootPtr, &freeAvail, &totalBytes, &totalFree)
		var used uint64
		if totalBytes >= totalFree {
			used = totalBytes - totalFree
		}
		drives = append(drives, DriveInfo{
			Path:       root,
			Label:      label,
			FSType:     fsType,
			TotalBytes: totalBytes,
			FreeBytes:  totalFree,
			UsedBytes:  used,
		})
	}
	return drives
}

type shFileOpStructW struct {
	hwnd                  uintptr
	wFunc                 uint32
	pFrom                 *uint16
	pTo                   *uint16
	fFlags                uint16
	fAnyOperationsAborted int32
	hNameMappings         uintptr
	lpszProgressTitle     *uint16
}

// SafeDeleteToRecycleBin enforces the built-in safety whitelist unconditionally,
// then moves the target file or directory to the Windows Recycle Bin via SHFileOperationW.
func SafeDeleteToRecycleBin(path string) error {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return errors.New("路径为空")
	}
	if protected, reason := IsProtectedPath(clean); protected {
		return fmt.Errorf("%w: %s (%s)", ErrProtectedPath, clean, reason)
	}
	if _, err := os.Lstat(clean); err != nil {
		return err
	}

	abs, err := filepath.Abs(clean)
	if err != nil {
		abs = clean
	}
	// Re-check absolute path against whitelist before deletion
	if protected, reason := IsProtectedPath(abs); protected {
		return fmt.Errorf("%w: %s (%s)", ErrProtectedPath, abs, reason)
	}

	// SHFileOperationW requires double-null-terminated UTF-16 string
	encoded := utf16.Encode([]rune(abs))
	encoded = append(encoded, 0, 0)

	const (
		foDelete          = 0x0003
		fofSilent         = 0x0004
		fofNoConfirmation = 0x0010
		fofAllowUndo      = 0x0040
		fofNoErrorUI      = 0x0400
	)
	op := shFileOpStructW{
		wFunc:  foDelete,
		pFrom:  &encoded[0],
		fFlags: fofAllowUndo | fofNoConfirmation | fofSilent | fofNoErrorUI,
	}
	ret, _, _ := procSHFileOperationW.Call(uintptr(unsafe.Pointer(&op)))
	if ret != 0 {
		return fmt.Errorf("移入回收站失败 (SHFileOperationW=%d)", ret)
	}
	if op.fAnyOperationsAborted != 0 {
		return errors.New("移入回收站操作被取消")
	}
	return nil
}

// RevealInExplorer opens Windows Explorer and selects the target file or directory
// via SHOpenFolderAndSelectItems (with properly-quoted explorer.exe CmdLine fallback).
func RevealInExplorer(path string) error {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" {
		return errors.New("路径为空")
	}
	return platform.RevealInExplorer(clean)
}
