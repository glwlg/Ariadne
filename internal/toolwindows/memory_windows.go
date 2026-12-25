//go:build windows

package toolwindows

import (
	"runtime"
	"runtime/debug"

	"golang.org/x/sys/windows"
)

var (
	memoryKernel32              = windows.NewLazySystemDLL("kernel32.dll")
	procSetProcessWorkingSetSz  = memoryKernel32.NewProc("SetProcessWorkingSetSize")
)

func reclaimProcessMemory() {
	runtime.GC()
	debug.FreeOSMemory()
	handle := windows.CurrentProcess()
	trim := ^uintptr(0)
	_, _, _ = procSetProcessWorkingSetSz.Call(uintptr(handle), trim, trim)
}
