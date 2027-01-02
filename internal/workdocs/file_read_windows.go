//go:build windows

package workdocs

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// openFileSharedRead opens a file on Windows with FILE_SHARE_READ|WRITE|DELETE so
// reading succeeds even while Office / WPS / OneDrive holds a handle with DELETE sharing.
// Refuses to open OneDrive cloud-only placeholders to prevent unintended auto-downloads.
func openFileSharedRead(path string) (*os.File, error) {
	if isCloudOnlyFile(path, nil) {
		return nil, fmt.Errorf("云端占位文件未同步到本地，已阻止自动下载: %s", filepath.Base(path))
	}
	p, err := windows.UTF16PtrFromString(winLongPath(path))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

func openZipSharedRead(path string) (*zip.Reader, io.Closer, error) {
	f, err := openFileSharedRead(path)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	zr, err := zip.NewReader(f, fi.Size())
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return zr, f, nil
}
