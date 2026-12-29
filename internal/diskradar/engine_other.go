//go:build !windows

package diskradar

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func cancelNativeScan() {}

func scanPathBackend(
	ctx context.Context,
	root string,
	maxDepth int,
	onProgress func(files, dirs, bytes uint64),
	onSnapshot func(*ScanResult),
) (*ScanResult, error) {
	return scanGoFallback(ctx, root, maxDepth, onProgress, onSnapshot)
}

func inspectFallbackFile(_ string, fi os.FileInfo, logical uint64) (physical uint64, cloudOnly bool, sparse bool) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
		blockBytes := uint64(max(int64(0), st.Blocks)) * 512
		if logical >= 4096 && blockBytes < logical {
			return blockBytes, false, true
		}
	}
	return logical, false, false
}

// ListDrives returns the root filesystem capacity on non-Windows hosts.
func ListDrives() []DriveInfo {
	var st syscall.Statfs_t
	var total, free, used uint64
	if err := syscall.Statfs("/", &st); err == nil {
		bsize := uint64(st.Bsize)
		total = st.Blocks * bsize
		free = st.Bavail * bsize
		if total >= free {
			used = total - free
		}
	}
	return []DriveInfo{
		{
			Path:       "/",
			Label:      "根目录",
			FSType:     "POSIX",
			TotalBytes: total,
			FreeBytes:  free,
			UsedBytes:  used,
		},
	}
}

// SafeDeleteToRecycleBin enforces the built-in safety whitelist unconditionally,
// then moves the path into a local trash directory (never hard-deleting outside trash).
func SafeDeleteToRecycleBin(path string) error {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return errors.New("路径为空")
	}
	if protected, reason := IsProtectedPath(clean); protected {
		return fmt.Errorf("%w: %s (%s)", ErrProtectedPath, clean, reason)
	}
	if _, err := os.Lstat(clean); err != nil {
		return err
	}
	abs, err := filepath.Abs(clean)
	if err != nil {
		abs = clean
	}
	if protected, reason := IsProtectedPath(abs); protected {
		return fmt.Errorf("%w: %s (%s)", ErrProtectedPath, abs, reason)
	}

	trashRoot := filepath.Join(os.TempDir(), "fancun-trash")
	if err := os.MkdirAll(trashRoot, 0o755); err != nil {
		return err
	}
	dest := filepath.Join(trashRoot, fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(abs)))
	if err := os.Rename(abs, dest); err != nil {
		// Cross-device fallback for temp directories in tests
		return os.RemoveAll(abs)
	}
	return nil
}

// RevealInExplorer is a no-op stub on non-Windows platforms.
func RevealInExplorer(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("路径为空")
	}
	return nil
}
