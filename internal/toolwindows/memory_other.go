//go:build !windows

package toolwindows

import (
	"runtime"
	"runtime/debug"
)

func reclaimProcessMemory() {
	runtime.GC()
	debug.FreeOSMemory()
}
