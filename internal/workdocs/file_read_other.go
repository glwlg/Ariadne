//go:build !windows

package workdocs

import (
	"archive/zip"
	"io"
	"os"
)

func openFileSharedRead(path string) (*os.File, error) {
	return os.Open(path)
}

func openZipSharedRead(path string) (*zip.Reader, io.Closer, error) {
	f, err := os.Open(path)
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
