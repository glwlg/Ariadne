//go:build windows

package workdocs

import (
	"archive/zip"
	"io"
	"os"

	"golang.org/x/sys/windows"
)

// openFileSharedRead opens a file on Windows with FILE_SHARE_READ|WRITE|DELETE so
// reading succeeds even while Office / WPS / OneDrive holds a handle with DELETE sharing.
func openFileSharedRead(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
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
