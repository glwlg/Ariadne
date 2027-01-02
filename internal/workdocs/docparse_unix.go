//go:build darwin || linux

package workdocs

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

type nativeDocParseHandle struct {
	parseSym uintptr
	freeSym  uintptr
	libPath  string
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
			docParseErr = errors.New("fancun_docparse native library not found")
			return
		}
		handle, err := purego.Dlopen(libPath, purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			docParseErr = fmt.Errorf("dlopen %s: %w", libPath, err)
			return
		}
		parseSym, err := purego.Dlsym(handle, "fancun_docparse_bytes")
		if err != nil || parseSym == 0 {
			docParseErr = fmt.Errorf("dlsym fancun_docparse_bytes: %w", err)
			return
		}
		freeSym, err := purego.Dlsym(handle, "fancun_docparse_free")
		if err != nil || freeSym == 0 {
			docParseErr = fmt.Errorf("dlsym fancun_docparse_free: %w", err)
			return
		}
		docParseInst = &nativeDocParseHandle{
			parseSym: parseSym,
			freeSym:  freeSym,
			libPath:  libPath,
		}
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
	ptr, _, _ := purego.SyscallN(
		h.parseSym,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		uintptr(unsafe.Pointer(&nameBytes[0])),
	)
	runtime.KeepAlive(data)
	runtime.KeepAlive(nameBytes)
	if ptr == 0 {
		return NativeDocParseResult{}, false
	}
	defer func() {
		_, _, _ = purego.SyscallN(h.freeSym, ptr)
	}()

	raw := readUnixCStringBytes(ptr)
	res, err := decodeNativeDocParseJSON(raw)
	if err != nil {
		return NativeDocParseResult{}, false
	}
	return res, true
}

func readUnixCStringBytes(ptr uintptr) []byte {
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
