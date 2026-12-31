//go:build windows

package workdocs

import (
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type workspaceWatcher struct {
	wsID      string
	rootPath  string
	stopEvent windows.Handle
	doneCh    chan struct{}
	once      sync.Once
}

func startWorkspaceWatcher(s *Service, ws Workspace) *workspaceWatcher {
	if s == nil || strings.TrimSpace(ws.RootPath) == "" {
		return nil
	}
	stopEvt, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil
	}
	w := &workspaceWatcher{
		wsID:      ws.ID,
		rootPath:  ws.RootPath,
		stopEvent: stopEvt,
		doneCh:    make(chan struct{}),
	}
	go w.run(s)
	return w
}

func (w *workspaceWatcher) Stop() {
	if w == nil {
		return
	}
	w.once.Do(func() {
		if w.stopEvent != 0 {
			_ = windows.SetEvent(w.stopEvent)
		}
		select {
		case <-w.doneCh:
		case <-time.After(1500 * time.Millisecond):
		}
		if w.stopEvent != 0 {
			_ = windows.CloseHandle(w.stopEvent)
			w.stopEvent = 0
		}
	})
}

func (w *workspaceWatcher) run(s *Service) {
	defer close(w.doneCh)

	rootPtr, err := windows.UTF16PtrFromString(w.rootPath)
	if err != nil {
		return
	}
	hDir, err := windows.CreateFile(
		rootPtr,
		windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED,
		0,
	)
	if err != nil {
		return
	}
	defer windows.CloseHandle(hDir)

	ioEvt, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return
	}
	defer windows.CloseHandle(ioEvt)

	const notifyFilter = windows.FILE_NOTIFY_CHANGE_FILE_NAME |
		windows.FILE_NOTIFY_CHANGE_DIR_NAME |
		windows.FILE_NOTIFY_CHANGE_SIZE |
		windows.FILE_NOTIFY_CHANGE_LAST_WRITE |
		windows.FILE_NOTIFY_CHANGE_ATTRIBUTES

	buf := make([]byte, 64*1024)
	handles := []windows.Handle{ioEvt, w.stopEvent}

	for {
		_ = windows.ResetEvent(ioEvt)
		var ov windows.Overlapped
		ov.HEvent = ioEvt

		err := windows.ReadDirectoryChanges(
			hDir,
			&buf[0],
			uint32(len(buf)),
			true, // recursive watch over entire workspace tree with a single handle
			notifyFilter,
			nil,
			&ov,
			0,
		)
		if err != nil && err != windows.ERROR_IO_PENDING {
			return
		}

		waitRes, err := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
		if err != nil || waitRes == windows.WAIT_OBJECT_0+1 {
			_ = windows.CancelIoEx(hDir, &ov)
			return
		}

		var bytesReturned uint32
		if err := windows.GetOverlappedResult(hDir, &ov, &bytesReturned, false); err != nil {
			if err == windows.ERROR_OPERATION_ABORTED {
				return
			}
			// Buffer overflow or transient error -> trigger incremental rescan
			s.queueWatchOverflow(w.wsID)
			time.Sleep(300 * time.Millisecond)
			continue
		}
		if bytesReturned == 0 {
			s.queueWatchOverflow(w.wsID)
			continue
		}

		offset := uint32(0)
		for offset < bytesReturned {
			info := (*windows.FileNotifyInformation)(unsafe.Pointer(&buf[offset]))
			nameLen := int(info.FileNameLength / 2)
			if nameLen > 0 {
				nameSlice := unsafe.Slice(&info.FileName, nameLen)
				rel := normalizeRelPath(syscall.UTF16ToString(nameSlice))
				if rel != "" && !isIgnoredWatchRel(rel) {
					s.queueWatchPath(w.wsID, rel)
				}
			}
			if info.NextEntryOffset == 0 {
				break
			}
			offset += info.NextEntryOffset
		}
	}
}

func isIgnoredWatchRel(rel string) bool {
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		if i < len(parts)-1 && shouldSkipIndexDir(part) {
			return true
		}
	}
	base := filepath.Base(rel)
	if strings.HasPrefix(base, "~$") || strings.HasPrefix(base, ".") {
		return true
	}
	lower := strings.ToLower(base)
	if strings.HasSuffix(lower, ".tmp") || strings.HasSuffix(lower, ".part") || strings.HasSuffix(lower, ".crdownload") || lower == "desktop.ini" || lower == "thumbs.db" {
		return true
	}
	return false
}
