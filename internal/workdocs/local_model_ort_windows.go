//go:build windows

package workdocs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type windowsORTBackend struct {
	mu      sync.Mutex
	dllPath string
	version string
	api     *ortApiVTable
	env     uintptr
	opts    uintptr
	session uintptr
	memInfo uintptr

	inName0  []byte
	inName1  []byte
	inName2  []byte
	outName0 []byte
}

func (b *windowsORTBackend) statusErr(status uintptr) error {
	if status == 0 {
		return nil
	}
	msgPtr, _, _ := syscall.SyscallN(b.api[ortSlotGetErrorMessage], status)
	msg := readCString(msgPtr)
	_, _, _ = syscall.SyscallN(b.api[ortSlotReleaseStatus], status)
	if msg == "" {
		msg = "unknown ONNX Runtime error"
	}
	return errors.New(msg)
}

// probeWindowsORTDLL checks whether candidatePath is a loadable onnxruntime.dll and returns its version string.
func probeWindowsORTDLL(candidatePath string) (version string, api *ortApiVTable, err error) {
	if candidatePath == "" {
		return "", nil, errors.New("empty onnxruntime.dll path")
	}
	if info, stErr := os.Stat(candidatePath); stErr != nil || info.IsDir() || info.Size() < 100_000 {
		return "", nil, errors.New("onnxruntime.dll not found")
	}
	dll := windows.NewLazyDLL(candidatePath)
	if err := dll.Load(); err != nil {
		return "", nil, fmt.Errorf("load %s: %w", filepath.Base(candidatePath), err)
	}
	proc := dll.NewProc("OrtGetApiBase")
	if err := proc.Find(); err != nil {
		return "", nil, fmt.Errorf("OrtGetApiBase missing: %w", err)
	}
	basePtr, _, _ := proc.Call()
	if basePtr == 0 {
		return "", nil, errors.New("OrtGetApiBase returned NULL")
	}
	base := (*ortApiBaseStruct)(cPtrToUnsafe(basePtr))
	verPtr, _, _ := syscall.SyscallN(base.getVersionString)
	version = readCString(verPtr)

	var apiPtr uintptr
	for _, wantVer := range []uintptr{20, 17, 16, 14, 12, 10, 1} {
		ptr, _, _ := syscall.SyscallN(base.getApi, wantVer)
		if ptr != 0 {
			apiPtr = ptr
			break
		}
	}
	if apiPtr == 0 {
		return version, nil, fmt.Errorf("ONNX Runtime %s returned NULL OrtApi", version)
	}
	return version, (*ortApiVTable)(cPtrToUnsafe(apiPtr)), nil
}

// detectORTDLLCandidates returns the pinned onnxruntime.dll path inside modelDir.
// We intentionally avoid loading C:\Windows\System32\onnxruntime.dll (typically 1.17.x),
// which rejects AstrLink Guard's ai.onnx.ml opset 5 and would lock the DLL basename in-process.
func detectORTDLLCandidates(modelDir string) []string {
	if modelDir == "" {
		return nil
	}
	return []string{filepath.Join(modelDir, "onnxruntime.dll")}
}

func probeLocalORTRuntime(modelDir string) (dllPath string, version string, ok bool) {
	for _, cand := range detectORTDLLCandidates(modelDir) {
		ver, _, err := probeWindowsORTDLL(cand)
		if err != nil {
			continue
		}
		maj, min := parseORTVersionMinor(ver)
		if maj > 1 || (maj == 1 && min >= 19) {
			return cand, ver, true
		}
	}
	return "", "", false
}

func openPlatformORTBackend(modelDir, modelONNXPath string) (localNERBackend, string, error) {
	var lastErr error
	for _, cand := range detectORTDLLCandidates(modelDir) {
		ver, api, err := probeWindowsORTDLL(cand)
		if err != nil {
			lastErr = err
			continue
		}
		maj, min := parseORTVersionMinor(ver)
		if !(maj > 1 || (maj == 1 && min >= 19)) {
			lastErr = fmt.Errorf("ONNX Runtime (%s) 版本偏低，需要 >= 1.19", ver)
			continue
		}
		b, initErr := newWindowsORTBackend(cand, ver, api, modelONNXPath)
		if initErr == nil {
			return b, ver, nil
		}
		lastErr = initErr
	}
	if lastErr == nil {
		lastErr = errors.New("尚未安装 ONNX Runtime 1.20 推理引擎，请点击下载模型自动补齐")
	}
	return nil, "", lastErr
}

func newWindowsORTBackend(dllPath, version string, api *ortApiVTable, modelONNXPath string) (*windowsORTBackend, error) {
	b := &windowsORTBackend{
		dllPath:  dllPath,
		version:  version,
		api:      api,
		inName0:  cStringBytes("input_ids"),
		inName1:  cStringBytes("attention_mask"),
		inName2:  cStringBytes("token_type_ids"),
		outName0: cStringBytes("logits"),
	}

	logID := cStringBytes("fancun-guard")
	var env uintptr
	st, _, _ := syscall.SyscallN(api[ortSlotCreateEnv], ortLogLevelError, uintptr(unsafe.Pointer(&logID[0])), uintptr(unsafe.Pointer(&env)))
	runtime.KeepAlive(logID)
	if err := b.statusErr(st); err != nil {
		return nil, fmt.Errorf("CreateEnv: %w", err)
	}
	b.env = env

	var opts uintptr
	st, _, _ = syscall.SyscallN(api[ortSlotCreateSessionOptions], uintptr(unsafe.Pointer(&opts)))
	if err := b.statusErr(st); err != nil {
		b.Close()
		return nil, fmt.Errorf("CreateSessionOptions: %w", err)
	}
	b.opts = opts

	threads := runtime.NumCPU() / 2
	if threads < 1 {
		threads = 1
	}
	if threads > 4 {
		threads = 4
	}
	st, _, _ = syscall.SyscallN(api[ortSlotSetIntraOpNumThreads], opts, uintptr(threads))
	if err := b.statusErr(st); err != nil {
		b.Close()
		return nil, fmt.Errorf("SetIntraOpNumThreads: %w", err)
	}
	st, _, _ = syscall.SyscallN(api[ortSlotSetInterOpNumThreads], opts, 1)
	if err := b.statusErr(st); err != nil {
		b.Close()
		return nil, fmt.Errorf("SetInterOpNumThreads: %w", err)
	}
	st, _, _ = syscall.SyscallN(api[ortSlotSetSessionGraphOptimizationLvl], opts, ortGraphOptEnableAll)
	if err := b.statusErr(st); err != nil {
		b.Close()
		return nil, fmt.Errorf("SetSessionGraphOptimizationLevel: %w", err)
	}

	modelUTF16, err := windows.UTF16PtrFromString(modelONNXPath)
	if err != nil {
		b.Close()
		return nil, err
	}
	var session uintptr
	st, _, _ = syscall.SyscallN(api[ortSlotCreateSession], env, uintptr(unsafe.Pointer(modelUTF16)), opts, uintptr(unsafe.Pointer(&session)))
	runtime.KeepAlive(modelUTF16)
	if err := b.statusErr(st); err != nil {
		b.Close()
		return nil, fmt.Errorf("CreateSession: %w", err)
	}
	b.session = session

	var memInfo uintptr
	st, _, _ = syscall.SyscallN(api[ortSlotCreateCpuMemoryInfo], ortArenaAllocator, ortMemTypeDefault, uintptr(unsafe.Pointer(&memInfo)))
	if err := b.statusErr(st); err != nil {
		b.Close()
		return nil, fmt.Errorf("CreateCpuMemoryInfo: %w", err)
	}
	b.memInfo = memInfo

	return b, nil
}

func (b *windowsORTBackend) Run(inputIDs, attentionMask, tokenTypeIDs []int64) ([]float32, int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.session == 0 || b.api == nil {
		return nil, 0, errors.New("ONNX 会话未初始化")
	}
	seqLen := len(inputIDs)
	if seqLen == 0 || len(attentionMask) != seqLen || len(tokenTypeIDs) != seqLen {
		return nil, 0, errors.New("模型输入张量长度不一致")
	}

	shape := [2]int64{1, int64(seqLen)}
	dataBytes := uintptr(seqLen * 8)

	createInt64Tensor := func(buf []int64) (uintptr, error) {
		var val uintptr
		st, _, _ := syscall.SyscallN(
			b.api[ortSlotCreateTensorWithDataAsOrtValue],
			b.memInfo,
			uintptr(unsafe.Pointer(&buf[0])),
			dataBytes,
			uintptr(unsafe.Pointer(&shape[0])),
			2,
			onnxTensorElemTypeInt64,
			uintptr(unsafe.Pointer(&val)),
		)
		if err := b.statusErr(st); err != nil {
			return 0, err
		}
		return val, nil
	}

	t0, err := createInt64Tensor(inputIDs)
	if err != nil {
		return nil, 0, fmt.Errorf("create input_ids tensor: %w", err)
	}
	defer syscall.SyscallN(b.api[ortSlotReleaseValue], t0)

	t1, err := createInt64Tensor(attentionMask)
	if err != nil {
		return nil, 0, fmt.Errorf("create attention_mask tensor: %w", err)
	}
	defer syscall.SyscallN(b.api[ortSlotReleaseValue], t1)

	t2, err := createInt64Tensor(tokenTypeIDs)
	if err != nil {
		return nil, 0, fmt.Errorf("create token_type_ids tensor: %w", err)
	}
	defer syscall.SyscallN(b.api[ortSlotReleaseValue], t2)

	inNames := [3]uintptr{
		uintptr(unsafe.Pointer(&b.inName0[0])),
		uintptr(unsafe.Pointer(&b.inName1[0])),
		uintptr(unsafe.Pointer(&b.inName2[0])),
	}
	inVals := [3]uintptr{t0, t1, t2}
	outNames := [1]uintptr{uintptr(unsafe.Pointer(&b.outName0[0]))}
	outVals := [1]uintptr{0}

	st, _, _ := syscall.SyscallN(
		b.api[ortSlotRun],
		b.session,
		0, // default OrtRunOptions
		uintptr(unsafe.Pointer(&inNames[0])),
		uintptr(unsafe.Pointer(&inVals[0])),
		3,
		uintptr(unsafe.Pointer(&outNames[0])),
		1,
		uintptr(unsafe.Pointer(&outVals[0])),
	)
	runtime.KeepAlive(inputIDs)
	runtime.KeepAlive(attentionMask)
	runtime.KeepAlive(tokenTypeIDs)
	runtime.KeepAlive(shape)
	runtime.KeepAlive(inNames)
	runtime.KeepAlive(inVals)
	runtime.KeepAlive(outNames)
	if err := b.statusErr(st); err != nil {
		return nil, 0, fmt.Errorf("ORT Run: %w", err)
	}
	outVal := outVals[0]
	if outVal == 0 {
		return nil, 0, errors.New("ORT Run returned empty output tensor")
	}
	defer syscall.SyscallN(b.api[ortSlotReleaseValue], outVal)

	var shapeInfo uintptr
	st, _, _ = syscall.SyscallN(b.api[ortSlotGetTensorTypeAndShape], outVal, uintptr(unsafe.Pointer(&shapeInfo)))
	if err := b.statusErr(st); err != nil {
		return nil, 0, fmt.Errorf("GetTensorTypeAndShape: %w", err)
	}
	defer syscall.SyscallN(b.api[ortSlotReleaseTensorTypeAndShapeInfo], shapeInfo)

	var ndims uintptr
	st, _, _ = syscall.SyscallN(b.api[ortSlotGetDimensionsCount], shapeInfo, uintptr(unsafe.Pointer(&ndims)))
	if err := b.statusErr(st); err != nil {
		return nil, 0, fmt.Errorf("GetDimensionsCount: %w", err)
	}
	if ndims < 3 || ndims > 8 {
		return nil, 0, fmt.Errorf("unexpected logits rank %d", ndims)
	}
	dims := make([]int64, ndims)
	st, _, _ = syscall.SyscallN(b.api[ortSlotGetDimensions], shapeInfo, uintptr(unsafe.Pointer(&dims[0])), ndims)
	if err := b.statusErr(st); err != nil {
		return nil, 0, fmt.Errorf("GetDimensions: %w", err)
	}
	var elemCount uintptr
	st, _, _ = syscall.SyscallN(b.api[ortSlotGetTensorShapeElementCount], shapeInfo, uintptr(unsafe.Pointer(&elemCount)))
	if err := b.statusErr(st); err != nil {
		return nil, 0, fmt.Errorf("GetTensorShapeElementCount: %w", err)
	}
	numLabels := int(dims[ndims-1])
	expected := uintptr(seqLen * numLabels)
	if numLabels <= 0 || elemCount < expected {
		return nil, 0, fmt.Errorf("unexpected logits shape %v (count=%d)", dims, elemCount)
	}

	var rawPtr uintptr
	st, _, _ = syscall.SyscallN(b.api[ortSlotGetTensorMutableData], outVal, uintptr(unsafe.Pointer(&rawPtr)))
	if err := b.statusErr(st); err != nil {
		return nil, 0, fmt.Errorf("GetTensorMutableData: %w", err)
	}
	if rawPtr == 0 {
		return nil, 0, errors.New("GetTensorMutableData returned NULL")
	}

	srcSlice := unsafe.Slice((*float32)(cPtrToUnsafe(rawPtr)), int(expected))
	logits := make([]float32, int(expected))
	copy(logits, srcSlice)
	return logits, numLabels, nil
}

func (b *windowsORTBackend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.api == nil {
		return nil
	}
	if b.session != 0 {
		_, _, _ = syscall.SyscallN(b.api[ortSlotReleaseSession], b.session)
		b.session = 0
	}
	if b.memInfo != 0 {
		_, _, _ = syscall.SyscallN(b.api[ortSlotReleaseMemoryInfo], b.memInfo)
		b.memInfo = 0
	}
	if b.opts != 0 {
		_, _, _ = syscall.SyscallN(b.api[ortSlotReleaseSessionOptions], b.opts)
		b.opts = 0
	}
	if b.env != 0 {
		_, _, _ = syscall.SyscallN(b.api[ortSlotReleaseEnv], b.env)
		b.env = 0
	}
	return nil
}

func platformORTLibFilename() string {
	return "onnxruntime.dll"
}

func platformORTArchHints() []string {
	return []string{"win-x64", "lib/"}
}

func platformNeedsORTDownload(modelDir string) bool {
	_, _, ok := probeLocalORTRuntime(modelDir)
	return !ok
}

func platformORTDownloadCandidates() []string {
	return []string{
		"https://api.nuget.org/v3-flatcontainer/microsoft.ml.onnxruntime/1.20.1/microsoft.ml.onnxruntime.1.20.1.nupkg",
		"https://github.com/microsoft/onnxruntime/releases/download/v1.20.1/onnxruntime-win-x64-1.20.1.zip",
	}
}
