package workdocs

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"
)

// Verified ABI-frozen OrtApi vtable indices from Microsoft onnxruntime_c_api.h (v1.0..v1.20+).
const (
	ortSlotGetErrorMessage                = 2
	ortSlotCreateEnv                      = 3
	ortSlotCreateSession                  = 7
	ortSlotRun                            = 9
	ortSlotCreateSessionOptions           = 10
	ortSlotSetSessionGraphOptimizationLvl = 23
	ortSlotSetIntraOpNumThreads           = 24
	ortSlotSetInterOpNumThreads           = 25
	ortSlotCreateTensorWithDataAsOrtValue = 49
	ortSlotGetTensorMutableData           = 51
	ortSlotGetDimensionsCount             = 61
	ortSlotGetDimensions                  = 62
	ortSlotGetTensorShapeElementCount     = 64
	ortSlotGetTensorTypeAndShape          = 65
	ortSlotCreateCpuMemoryInfo            = 69
	ortSlotReleaseEnv                     = 92
	ortSlotReleaseStatus                  = 93
	ortSlotReleaseMemoryInfo              = 94
	ortSlotReleaseSession                 = 95
	ortSlotReleaseValue                   = 96
	ortSlotReleaseTensorTypeAndShapeInfo  = 99
	ortSlotReleaseSessionOptions          = 100

	ortLogLevelError          = 3
	ortGraphOptEnableAll      = 99
	ortArenaAllocator         = 1
	ortMemTypeDefault         = 0
	onnxTensorElemTypeFloat32 = 1
	onnxTensorElemTypeInt64   = 7
)

type ortApiBaseStruct struct {
	getApi           uintptr
	getVersionString uintptr
}

type ortApiVTable [102]uintptr

func cStringBytes(s string) []byte {
	b := make([]byte, len(s)+1)
	copy(b, s)
	return b
}

// cPtrToUnsafe converts a C/native library-owned address (never pointing into the Go heap)
// returned by FFI calls into an unsafe.Pointer cleanly for go vet.
func cPtrToUnsafe(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

func readCString(ptr uintptr) string {
	if ptr == 0 {
		return ""
	}
	base := cPtrToUnsafe(ptr)
	var buf []byte
	for i := uintptr(0); i < 4096; i++ {
		b := *(*byte)(unsafe.Add(base, i))
		if b == 0 {
			break
		}
		buf = append(buf, b)
	}
	return string(buf)
}

func parseORTVersionMinor(ver string) (major, minor int) {
	parts := strings.Split(strings.TrimSpace(ver), ".")
	if len(parts) >= 1 {
		major, _ = strconv.Atoi(parts[0])
	}
	if len(parts) >= 2 {
		minor, _ = strconv.Atoi(parts[1])
	}
	return major, minor
}

// extractORTLibraryFromArchive extracts the platform ONNX Runtime shared library
// (onnxruntime.dll on Windows, libonnxruntime.dylib on macOS) from either a
// NuGet .nupkg / .zip archive or a Microsoft GitHub release .tgz / .tar.gz archive.
func extractORTLibraryFromArchive(archivePath, archiveURL, dstPath, wantLibName string, archHints []string) error {
	if wantLibName == "" {
		return errors.New("当前平台未配置 ONNX Runtime 库文件名")
	}
	lowerURL := strings.ToLower(archiveURL)
	if strings.HasSuffix(lowerURL, ".tgz") || strings.HasSuffix(lowerURL, ".tar.gz") {
		return extractORTLibraryFromTarGz(archivePath, dstPath, wantLibName)
	}
	// Try ZIP first (covers .nupkg and .zip); fall back to tar.gz if magic bytes are gzip.
	if err := extractORTLibraryFromZip(archivePath, dstPath, wantLibName, archHints); err == nil {
		return nil
	} else {
		if gzErr := extractORTLibraryFromTarGz(archivePath, dstPath, wantLibName); gzErr == nil {
			return nil
		}
		return err
	}
}

func matchesORTLibBasename(base, wantLibName string) bool {
	lb := strings.ToLower(base)
	lw := strings.ToLower(wantLibName)
	if lb == lw {
		return true
	}
	// Handle versioned macOS dylibs such as libonnxruntime.1.20.1.dylib.
	if lw == "libonnxruntime.dylib" && strings.HasPrefix(lb, "libonnxruntime") && strings.HasSuffix(lb, ".dylib") {
		return true
	}
	return false
}

func scoreORTArchivePath(normPath string, archHints []string) int {
	for i, hint := range archHints {
		if strings.Contains(normPath, strings.ToLower(hint)) {
			return 100 - i*10
		}
	}
	if strings.Contains(normPath, "/native/") || strings.Contains(normPath, "/lib/") {
		return 10
	}
	return 1
}

func extractORTLibraryFromZip(archivePath, dstPath, wantLibName string, archHints []string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("解压 ONNX Runtime 失败: %w", err)
	}
	defer zr.Close()

	var best *zip.File
	bestScore := -1
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || f.UncompressedSize64 < 100_000 {
			continue
		}
		norm := strings.ToLower(strings.ReplaceAll(f.Name, "\\", "/"))
		base := filepath.Base(norm)
		if !matchesORTLibBasename(base, wantLibName) {
			continue
		}
		sc := scoreORTArchivePath(norm, archHints)
		if sc > bestScore {
			bestScore = sc
			best = f
		}
	}
	if best == nil {
		return fmt.Errorf("压缩包中未找到 %s", wantLibName)
	}
	rc, err := best.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	return writeORTLibraryAtomic(rc, dstPath, wantLibName)
}

func extractORTLibraryFromTarGz(archivePath, dstPath, wantLibName string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("解压 ONNX Runtime tar.gz 失败: %w", err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("读取 ONNX Runtime tar 失败: %w", err)
		}
		// Skip symlinks (e.g. libonnxruntime.dylib -> libonnxruntime.1.20.1.dylib) and tiny stubs.
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		if hdr.Size < 100_000 {
			continue
		}
		base := filepath.Base(strings.ReplaceAll(hdr.Name, "\\", "/"))
		if !matchesORTLibBasename(base, wantLibName) {
			continue
		}
		return writeORTLibraryAtomic(tr, dstPath, wantLibName)
	}
	return fmt.Errorf("压缩包中未找到 %s", wantLibName)
}

func writeORTLibraryAtomic(r io.Reader, dstPath, libName string) error {
	tmpPath := dstPath + ".part"
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, r)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("写入 %s 失败: %v", libName, firstErr(copyErr, closeErr))
	}
	return os.Rename(tmpPath, dstPath)
}
