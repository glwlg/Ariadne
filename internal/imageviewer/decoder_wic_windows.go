//go:build windows

package imageviewer

import (
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// Windows Imaging Component (WIC) COM fallback decoder for AVIF, HEIC, WebP, TIFF, RAW, etc.
// Uses ole32.dll + windowscodecs.dll directly via syscall with zero CGo overhead.

var (
	ole32DLL           = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx = ole32DLL.NewProc("CoInitializeEx")
	procCoUninitialize = ole32DLL.NewProc("CoUninitialize")
	procCoCreateInst   = ole32DLL.NewProc("CoCreateInstance")
)

type comGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	// CLSID_WICImagingFactory {CACAF262-9370-4615-A13B-9F5539DA4C0A}
	clsidWICImagingFactory = comGUID{0xCACAF262, 0x9370, 0x4615, [8]byte{0xA1, 0x3B, 0x9F, 0x55, 0x39, 0xDA, 0x4C, 0x0A}}
	// IID_IWICImagingFactory {EC5EC8A9-C395-4314-9C77-54D7A935FF70}
	iidIWICImagingFactory = comGUID{0xEC5EC8A9, 0xC395, 0x4314, [8]byte{0x9C, 0x77, 0x54, 0xD7, 0xA9, 0x35, 0xFF, 0x70}}
	// GUID_WICPixelFormat32bppRGBA {F5C7AD2D-6A8D-43DD-A7A8-A29935261AE9}
	guidWICPixelFormat32bppRGBA = comGUID{0xF5C7AD2D, 0x6A8D, 0x43DD, [8]byte{0xA7, 0xA8, 0xA2, 0x99, 0x35, 0x26, 0x1A, 0xE9}}
	// GUID_WICPixelFormat32bppBGRA {6FDDC324-4E03-4BFE-B185-3D77768DC90F}
	guidWICPixelFormat32bppBGRA = comGUID{0x6FDDC324, 0x4E03, 0x4BFE, [8]byte{0xB1, 0x85, 0x3D, 0x77, 0x76, 0x8D, 0xC9, 0x0F}}
)

const (
	coinitApartmentThreaded = 0x2
	coinitMultiThreaded     = 0x0
	clsctxInprocServer      = 0x1
	sOK                     = 0x00000000
	sFalse                  = 0x00000001
	rpcEChangedMode         = 0x80010106
	wicDecodeMetadataOnLoad = 0x00000001
	wicBitmapDitherNone     = 0
	wicBitmapPaletteCustom  = 0
)

type comObject struct {
	vtbl *[64]uintptr
}

func comRelease(obj *comObject) {
	if obj == nil || obj.vtbl == nil {
		return
	}
	// IUnknown::Release is vtable index 2
	_, _, _ = syscall.SyscallN(obj.vtbl[2], uintptr(unsafe.Pointer(obj)))
}

func decodeWithWIC(data []byte, pathHint string) (*image.RGBA, string, error) {
	if len(data) == 0 {
		return nil, "", ErrEmptyData
	}
	defer runtime.KeepAlive(data)

	// Initialize COM on this goroutine's thread if not already initialized.
	hr, _, _ := procCoInitializeEx.Call(0, coinitMultiThreaded)
	hr32 := uint32(hr)
	needUninit := hr32 == sOK || hr32 == sFalse
	if hr32 != sOK && hr32 != sFalse && hr32 != rpcEChangedMode {
		// Retry apartment threaded in case caller is a UI thread.
		hr, _, _ = procCoInitializeEx.Call(0, coinitApartmentThreaded)
		hr32 = uint32(hr)
		needUninit = hr32 == sOK || hr32 == sFalse
		if hr32 != sOK && hr32 != sFalse && hr32 != rpcEChangedMode {
			return nil, "", fmt.Errorf("wic: CoInitializeEx failed: 0x%08x", hr32)
		}
	}
	if needUninit {
		defer procCoUninitialize.Call()
	}

	var factory *comObject
	hr, _, _ = procCoCreateInst.Call(
		uintptr(unsafe.Pointer(&clsidWICImagingFactory)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIWICImagingFactory)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if int32(hr) < 0 || factory == nil {
		return nil, "", fmt.Errorf("wic: CoCreateInstance factory failed: 0x%08x", uint32(hr))
	}
	defer comRelease(factory)

	// IWICImagingFactory::CreateStream is vtable index 14
	var stream *comObject
	hr, _, _ = syscall.SyscallN(factory.vtbl[14], uintptr(unsafe.Pointer(factory)), uintptr(unsafe.Pointer(&stream)))
	if int32(hr) < 0 || stream == nil {
		return nil, "", fmt.Errorf("wic: CreateStream failed: 0x%08x", uint32(hr))
	}
	defer comRelease(stream)

	// IWICStream::InitializeFromMemory is vtable index 16 (IStream has 14 methods, IWICStream adds 14=InitializeFromIStream, 15=InitializeFromFilename, 16=InitializeFromMemory)
	hr, _, _ = syscall.SyscallN(
		stream.vtbl[16],
		uintptr(unsafe.Pointer(stream)),
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
	)
	if int32(hr) < 0 {
		return nil, "", fmt.Errorf("wic: InitializeFromMemory failed: 0x%08x", uint32(hr))
	}

	// IWICImagingFactory::CreateDecoderFromStream is vtable index 4
	var decoder *comObject
	hr, _, _ = syscall.SyscallN(
		factory.vtbl[4],
		uintptr(unsafe.Pointer(factory)),
		uintptr(unsafe.Pointer(stream)),
		0, // pguidVendor = NULL
		wicDecodeMetadataOnLoad,
		uintptr(unsafe.Pointer(&decoder)),
	)
	if int32(hr) < 0 || decoder == nil {
		return nil, "", fmt.Errorf("wic: CreateDecoderFromStream failed: 0x%08x", uint32(hr))
	}
	defer comRelease(decoder)

	// IWICBitmapDecoder::GetFrame is vtable index 13
	var frame *comObject
	hr, _, _ = syscall.SyscallN(
		decoder.vtbl[13],
		uintptr(unsafe.Pointer(decoder)),
		0,
		uintptr(unsafe.Pointer(&frame)),
	)
	if int32(hr) < 0 || frame == nil {
		return nil, "", fmt.Errorf("wic: GetFrame failed: 0x%08x", uint32(hr))
	}
	defer comRelease(frame)

	// IWICImagingFactory::CreateFormatConverter is vtable index 10
	var converter *comObject
	hr, _, _ = syscall.SyscallN(
		factory.vtbl[10],
		uintptr(unsafe.Pointer(factory)),
		uintptr(unsafe.Pointer(&converter)),
	)
	if int32(hr) < 0 || converter == nil {
		return nil, "", fmt.Errorf("wic: CreateFormatConverter failed: 0x%08x", uint32(hr))
	}
	defer comRelease(converter)

	// IWICFormatConverter::Initialize is vtable index 8
	// Try 32bppRGBA first, fall back to universally-supported 32bppBGRA.
	useBGRA := false
	hr, _, _ = syscall.SyscallN(
		converter.vtbl[8],
		uintptr(unsafe.Pointer(converter)),
		uintptr(unsafe.Pointer(frame)),
		uintptr(unsafe.Pointer(&guidWICPixelFormat32bppRGBA)),
		wicBitmapDitherNone,
		0, // pIPalette
		0, // alphaThresholdPercent (0.0)
		wicBitmapPaletteCustom,
	)
	if int32(hr) < 0 {
		useBGRA = true
		hr, _, _ = syscall.SyscallN(
			converter.vtbl[8],
			uintptr(unsafe.Pointer(converter)),
			uintptr(unsafe.Pointer(frame)),
			uintptr(unsafe.Pointer(&guidWICPixelFormat32bppBGRA)),
			wicBitmapDitherNone,
			0,
			0,
			wicBitmapPaletteCustom,
		)
		if int32(hr) < 0 {
			return nil, "", fmt.Errorf("wic: FormatConverter.Initialize failed: 0x%08x", uint32(hr))
		}
	}

	// IWICBitmapSource::GetSize is vtable index 3
	var w, h uint32
	hr, _, _ = syscall.SyscallN(
		converter.vtbl[3],
		uintptr(unsafe.Pointer(converter)),
		uintptr(unsafe.Pointer(&w)),
		uintptr(unsafe.Pointer(&h)),
	)
	if int32(hr) < 0 || w == 0 || h == 0 || w > 32768 || h > 32768 {
		return nil, "", errors.New("wic: invalid decoded dimensions")
	}

	stride := int(w) * 4
	bufSize := stride * int(h)
	rgba := image.NewRGBA(image.Rect(0, 0, int(w), int(h)))

	// IWICBitmapSource::CopyPixels is vtable index 7
	hr, _, _ = syscall.SyscallN(
		converter.vtbl[7],
		uintptr(unsafe.Pointer(converter)),
		0, // prc = NULL (entire image)
		uintptr(stride),
		uintptr(bufSize),
		uintptr(unsafe.Pointer(&rgba.Pix[0])),
	)
	if int32(hr) < 0 {
		return nil, "", fmt.Errorf("wic: CopyPixels failed: 0x%08x", uint32(hr))
	}

	// Convert straight BGRA/RGBA to premultiplied *image.RGBA
	pix := rgba.Pix
	for i := 0; i < len(pix); i += 4 {
		var r, g, b, a uint8
		if useBGRA {
			b, g, r, a = pix[i], pix[i+1], pix[i+2], pix[i+3]
		} else {
			r, g, b, a = pix[i], pix[i+1], pix[i+2], pix[i+3]
		}
		if a == 0 {
			pix[i], pix[i+1], pix[i+2], pix[i+3] = 0, 0, 0, 0
		} else if a < 255 {
			pix[i] = uint8((uint16(r)*uint16(a) + 127) / 255)
			pix[i+1] = uint8((uint16(g)*uint16(a) + 127) / 255)
			pix[i+2] = uint8((uint16(b)*uint16(a) + 127) / 255)
			pix[i+3] = a
		} else {
			pix[i], pix[i+1], pix[i+2], pix[i+3] = r, g, b, 255
		}
	}

	fmtName := strings.ToUpper(strings.TrimPrefix(filepath.Ext(strings.TrimSpace(pathHint)), "."))
	if fmtName == "" {
		fmtName = "WIC"
	}
	return rgba, fmtName, nil
}
