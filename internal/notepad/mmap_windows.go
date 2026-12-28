//go:build windows

package notepad

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

type mappedFile struct {
	file    *os.File
	mapping windows.Handle
	addr    uintptr
	data    []byte
}

func openMappedFile(path string) (*mappedFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	size := info.Size()
	if size == 0 {
		return &mappedFile{file: f}, nil
	}

	low := uint32(size)
	high := uint32(size >> 32)
	mapping, err := windows.CreateFileMapping(windows.Handle(f.Fd()), nil, windows.PAGE_READONLY, high, low, nil)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("CreateFileMapping: %w", err)
	}
	addr, err := windows.MapViewOfFile(mapping, windows.FILE_MAP_READ, 0, 0, uintptr(size))
	if err != nil {
		_ = windows.CloseHandle(mapping)
		_ = f.Close()
		return nil, fmt.Errorf("MapViewOfFile: %w", err)
	}

	data := unsafe.Slice((*byte)(unsafe.Pointer(addr)), int(size))
	return &mappedFile{
		file:    f,
		mapping: mapping,
		addr:    addr,
		data:    data,
	}, nil
}

func (m *mappedFile) Bytes() []byte {
	if m == nil {
		return nil
	}
	return m.data
}

func (m *mappedFile) Close() error {
	if m == nil {
		return nil
	}
	var firstErr error
	if m.addr != 0 {
		if err := windows.UnmapViewOfFile(m.addr); err != nil && firstErr == nil {
			firstErr = err
		}
		m.addr = 0
		m.data = nil
	}
	if m.mapping != 0 {
		if err := windows.CloseHandle(m.mapping); err != nil && firstErr == nil {
			firstErr = err
		}
		m.mapping = 0
	}
	if m.file != nil {
		if err := m.file.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		m.file = nil
	}
	return firstErr
}
