//go:build windows

package diskradar

import (
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	fsActionAdded      uint32 = windows.FILE_ACTION_ADDED
	fsActionRemoved    uint32 = windows.FILE_ACTION_REMOVED
	fsActionModified   uint32 = windows.FILE_ACTION_MODIFIED
	fsActionRenamedOld uint32 = windows.FILE_ACTION_RENAMED_OLD_NAME
	fsActionRenamedNew uint32 = windows.FILE_ACTION_RENAMED_NEW_NAME
)

type fsWatchEvent struct {
	Action uint32
	Path   string
}

// startFSWatcher starts a lightweight recursive Windows ReadDirectoryChangesW watcher
// using overlapped I/O so Stop() cancels in <1ms with zero goroutine or handle leaks.
func startFSWatcher(root string, onEvent func(fsWatchEvent)) func() {
	cleanRoot := filepath.Clean(strings.TrimSpace(root))
	if cleanRoot == "" || onEvent == nil {
		return func() {}
	}
	rootPtr, err := windows.UTF16PtrFromString(cleanRoot)
	if err != nil {
		return func() {}
	}

	dirHandle, err := windows.CreateFile(
		rootPtr,
		windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED,
		0,
	)
	if err != nil || dirHandle == windows.InvalidHandle {
		return func() {}
	}

	stopEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(dirHandle)
		return func() {}
	}
	ioEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(stopEvent)
		_ = windows.CloseHandle(dirHandle)
		return func() {}
	}

	doneCh := make(chan struct{})
	var stopOnce sync.Once

	go func() {
		defer close(doneCh)
		defer windows.CloseHandle(ioEvent)
		defer windows.CloseHandle(stopEvent)
		defer windows.CloseHandle(dirHandle)

		const notifyFilter = windows.FILE_NOTIFY_CHANGE_FILE_NAME |
			windows.FILE_NOTIFY_CHANGE_DIR_NAME |
			windows.FILE_NOTIFY_CHANGE_SIZE

		buf := make([]byte, 64*1024)
		waitHandles := []windows.Handle{stopEvent, ioEvent}

		for {
			_ = windows.ResetEvent(ioEvent)
			var ov windows.Overlapped
			ov.HEvent = ioEvent

			err := windows.ReadDirectoryChanges(
				dirHandle,
				&buf[0],
				uint32(len(buf)),
				true,
				notifyFilter,
				nil,
				&ov,
				0,
			)
			if err != nil && err != windows.ERROR_IO_PENDING {
				return
			}

			waitRes, waitErr := windows.WaitForMultipleObjects(waitHandles, false, windows.INFINITE)
			if waitErr != nil || waitRes == windows.WAIT_OBJECT_0 {
				// Stop signaled: cancel pending overlapped I/O before releasing buffer/handles.
				_ = windows.CancelIoEx(dirHandle, &ov)
				var ignored uint32
				_ = windows.GetOverlappedResult(dirHandle, &ov, &ignored, true)
				return
			}
			if waitRes != windows.WAIT_OBJECT_0+1 {
				_ = windows.CancelIoEx(dirHandle, &ov)
				return
			}

			var bytesReturned uint32
			if err := windows.GetOverlappedResult(dirHandle, &ov, &bytesReturned, false); err != nil {
				return
			}
			if bytesReturned == 0 {
				continue
			}

			offset := uint32(0)
			for offset < bytesReturned {
				fni := (*windows.FileNotifyInformation)(unsafe.Pointer(&buf[offset]))
				nameLen := fni.FileNameLength / 2
				if nameLen > 0 {
					nameSlice := unsafe.Slice(&fni.FileName, int(nameLen))
					rel := windows.UTF16ToString(nameSlice)
					if rel != "" {
						onEvent(fsWatchEvent{
							Action: fni.Action,
							Path:   filepath.Join(cleanRoot, rel),
						})
					}
				}
				if fni.NextEntryOffset == 0 {
					break
				}
				offset += fni.NextEntryOffset
			}
		}
	}()

	return func() {
		stopOnce.Do(func() {
			_ = windows.SetEvent(stopEvent)
			<-doneCh
		})
	}
}
