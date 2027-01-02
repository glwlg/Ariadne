//go:build windows

package notepad

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

const replaceFileIgnoreMergeErrors = 0x00000002

var (
	kernel32ReplaceDLL = windows.NewLazySystemDLL("kernel32.dll")
	procReplaceFileW   = kernel32ReplaceDLL.NewProc("ReplaceFileW")
)

// replaceFile atomically replaces dst with src on Windows without ever deleting dst first.
// Uses ReplaceFileW when dst already exists (preserving metadata/ACLs) and falls back to
// MoveFileExW(MOVEFILE_REPLACE_EXISTING|MOVEFILE_WRITE_THROUGH) when dst does not yet exist
// or ReplaceFileW is unsupported on the target volume.
func replaceFile(src, dst string) error {
	srcPtr, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	dstPtr, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}

	r1, _, callErr := procReplaceFileW.Call(
		uintptr(unsafe.Pointer(dstPtr)),
		uintptr(unsafe.Pointer(srcPtr)),
		0,
		uintptr(replaceFileIgnoreMergeErrors),
		0,
		0,
	)
	if r1 != 0 {
		return nil
	}

	// If dst does not yet exist (or volume does not support ReplaceFileW), use atomic MoveFileExW.
	if errors.Is(callErr, windows.ERROR_FILE_NOT_FOUND) ||
		errors.Is(callErr, windows.ERROR_PATH_NOT_FOUND) ||
		errors.Is(callErr, windows.ERROR_INVALID_FUNCTION) ||
		errors.Is(callErr, windows.ERROR_NOT_SUPPORTED) {
		return windows.MoveFileEx(
			srcPtr,
			dstPtr,
			windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH,
		)
	}
	return callErr
}
