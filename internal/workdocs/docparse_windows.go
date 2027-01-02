//go:build windows

package workdocs

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

type nativeDocParseHandle struct {
	dll       *windows.LazyDLL
	parseFn   *windows.LazyProc
	freeFn    *windows.LazyProc
	libPath   string
}

var (
	docParseOnce sync.Once
	docParseInst *nativeDocParseHandle
	docParseErr  error
)

func loadNativeDocParse() (*nativeDocParseHandle, error) {
	docParseOnce.Do(func() {
		libPath := findDocParseLibPath()
		if libPath == "" {
			docParseErr = errors.New("fancun_docparse.dll not found")
			return
		}
		dll := windows.NewLazyDLL(libPath)
		if err := dll.Load(); err != nil {
			docParseErr = fmt.Errorf("load %s: %w", libPath, err)
			return
		}
		h := &nativeDocParseHandle{
			dll:     dll,
			parseFn: dll.NewProc("fancun_docparse_bytes"),
			freeFn:  dll.NewProc("fancun_docparse_free"),
			libPath: libPath,
		}
		if err := h.parseFn.Find(); err != nil {
			docParseErr = fmt.Errorf("resolve fancun_docparse_bytes: %w", err)
			return
		}
		if err := h.freeFn.Find(); err != nil {
			docParseErr = fmt.Errorf("resolve fancun_docparse_free: %w", err)
			return
		}
		docParseInst = h
	})
	return docParseInst, docParseErr
}

// ParseDocumentBytesWithAnydoc parses PDF / DOC / XLS / PPT / DOCX / XLSX / PPTX / RTF / ODT / ODS / ODP / EPUB
// via the native Rust `anydoc` library. Returns (result, true) when the native library is available and ran.
func ParseDocumentBytesWithAnydoc(data []byte, fileName string) (NativeDocParseResult, bool) {
	if len(data) == 0 {
		return NativeDocParseResult{}, false
	}
	h, err := loadNativeDocParse()
	if err != nil || h == nil {
		return NativeDocParseResult{}, false
	}
	nameBytes := append([]byte(fileName), 0)
	ptr, _, _ := h.parseFn.Call(
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		uintptr(unsafe.Pointer(&nameBytes[0])),
	)
	runtime.KeepAlive(data)
	runtime.KeepAlive(nameBytes)
	if ptr == 0 {
		return NativeDocParseResult{}, false
	}
	defer h.freeFn.Call(ptr)

	raw := readCStringBytes(ptr)
	res, err := decodeNativeDocParseJSON(raw)
	if err != nil {
		return NativeDocParseResult{}, false
	}
	return res, true
}

func readCStringBytes(ptr uintptr) []byte {
	if ptr == 0 {
		return nil
	}
	base := cPtrToUnsafe(ptr)
	const maxLen = 64 << 20
	n := 0
	for n < maxLen {
		if *(*byte)(unsafe.Add(base, n)) == 0 {
			break
		}
		n++
	}
	if n == 0 {
		return nil
	}
	out := make([]byte, n)
	copy(out, unsafe.Slice((*byte)(base), n))
	return out
}
