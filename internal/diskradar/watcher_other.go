//go:build !windows

package diskradar

const (
	fsActionAdded      uint32 = 1
	fsActionRemoved    uint32 = 2
	fsActionModified   uint32 = 3
	fsActionRenamedOld uint32 = 4
	fsActionRenamedNew uint32 = 5
)

type fsWatchEvent struct {
	Action uint32
	Path   string
}

func startFSWatcher(_ string, _ func(fsWatchEvent)) func() {
	return func() {}
}
