//go:build windows

package workdocs

import (
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

const (
	winAttrOffline            = 0x00001000
	winAttrRecallOnOpen       = 0x00040000
	winAttrRecallOnDataAccess = 0x00400000
	winAttrUnpinned           = 0x00100000
	winCloudPlaceholderMask   = winAttrRecallOnDataAccess | winAttrRecallOnOpen | winAttrOffline
)

// cloudOnlyProbeHook & hydrateCloudHook let unit tests override placeholder behavior.
var (
	cloudOnlyProbeHook func(path string, info os.FileInfo) (bool, bool)
	hydrateCloudHook   func(path string) error
)

// isCloudOnlyFile checks Windows OneDrive / Cloud Files placeholder attributes
// WITHOUT opening the file handle, preventing accidental hydration/download.
func isCloudOnlyFile(path string, info os.FileInfo) bool {
	if cloudOnlyProbeHook != nil {
		if v, ok := cloudOnlyProbeHook(path, info); ok {
			return v
		}
	}
	u16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(u16)
	if err != nil || attrs == windows.INVALID_FILE_ATTRIBUTES {
		return false
	}
	if attrs&winCloudPlaceholderMask != 0 {
		return true
	}
	return false
}

// hydrateCloudFile downloads a Windows OneDrive Files-On-Demand placeholder directly
// to local NTFS storage by streaming its bytes through the Cloud Files filter driver
// (cldflt.sys), without launching any external application.
func hydrateCloudFile(path string) error {
	if hydrateCloudHook != nil {
		return hydrateCloudHook(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("打开云端文件失败: %w", err)
	}
	buf := make([]byte, 256*1024)
	_, copyErr := io.CopyBuffer(io.Discard, f, buf)
	closeErr := f.Close()
	if copyErr != nil {
		return fmt.Errorf("从 OneDrive 同步到本地失败: %w", copyErr)
	}
	if closeErr != nil {
		return closeErr
	}
	// Give OneDrive's filter driver a short window to clear placeholder attributes.
	for i := 0; i < 15; i++ {
		if info, statErr := os.Stat(path); statErr == nil && !isCloudOnlyFile(path, info) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}
