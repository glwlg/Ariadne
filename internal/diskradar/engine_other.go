//go:build !windows

package diskradar

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/egoist/mygo"
)

// trashRename is a package-level indirection around os.Rename so tests can deterministically
// simulate cross-device (EXDEV) rename failures without deleting files.
var trashRename = os.Rename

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
// then moves the path into the OS Trash via mygo.Shell.TrashItem (or FreeDesktop/macOS
// Trash when running headless without a mygo app loop). It NEVER falls back to
// permanent deletion (os.RemoveAll) if trashing or renaming fails.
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

	if mygo.App.IsReady() {
		if err := mygo.Shell.TrashItem(abs); err != nil {
			return fmt.Errorf("移入回收站失败（已保留原文件）: %w", err)
		}
		return nil
	}

	return moveToPlatformTrash(abs)
}

func moveToPlatformTrash(abs string) error {
	home, homeErr := os.UserHomeDir()
	base := filepath.Base(abs)
	stamp := fmt.Sprintf("%d-%s", time.Now().UnixNano(), base)

	var primaryErr error
	if homeErr == nil && strings.TrimSpace(home) != "" {
		if runtime.GOOS == "darwin" {
			trashDir := filepath.Join(home, ".Trash")
			if mkErr := os.MkdirAll(trashDir, 0o700); mkErr == nil {
				dest := filepath.Join(trashDir, stamp)
				if err := trashRename(abs, dest); err == nil {
					return nil
				} else {
					primaryErr = err
				}
			} else {
				primaryErr = mkErr
			}
		} else {
			xdgData := strings.TrimSpace(os.Getenv("XDG_DATA_HOME"))
			if xdgData == "" {
				xdgData = filepath.Join(home, ".local", "share")
			}
			trashBase := filepath.Join(xdgData, "Trash")
			filesDir := filepath.Join(trashBase, "files")
			infoDir := filepath.Join(trashBase, "info")
			if mkErr := os.MkdirAll(filesDir, 0o700); mkErr == nil {
				if mkInfoErr := os.MkdirAll(infoDir, 0o700); mkInfoErr == nil {
					dest := filepath.Join(filesDir, stamp)
					infoPath := filepath.Join(infoDir, stamp+".trashinfo")
					meta := fmt.Sprintf("[Trash Info]\nPath=%s\nDeletionDate=%s\n",
						escapeTrashPath(abs),
						time.Now().Format("2006-01-02T15:04:05"),
					)
					_ = os.WriteFile(infoPath, []byte(meta), 0o600)
					if err := trashRename(abs, dest); err == nil {
						return nil
					} else {
						_ = os.Remove(infoPath)
						primaryErr = err
					}
				} else {
					primaryErr = mkInfoErr
				}
			} else {
				primaryErr = mkErr
			}
		}
	}

	// If target lives under os.TempDir() and the user home Trash is on a different mount (EXDEV),
	// move into a same-device trash directory inside os.TempDir() — NEVER hard-delete via os.RemoveAll.
	if primaryErr == nil || errors.Is(primaryErr, syscall.EXDEV) {
		tmpRoot := filepath.Clean(os.TempDir())
		if tmpRoot != "" && isSubpath(abs, tmpRoot) {
			trashRoot := filepath.Join(tmpRoot, "fancun-trash")
			if mkErr := os.MkdirAll(trashRoot, 0o700); mkErr == nil {
				dest := filepath.Join(trashRoot, stamp)
				if err := trashRename(abs, dest); err == nil {
					return nil
				} else {
					primaryErr = err
				}
			} else if primaryErr == nil {
				primaryErr = mkErr
			}
		}
	}

	if primaryErr == nil {
		primaryErr = errors.New("无法定位系统回收站目录")
	}
	return fmt.Errorf("移入回收站失败（已保留原文件，未执行永久删除）: %w", primaryErr)
}

func escapeTrashPath(p string) string {
	parts := strings.Split(filepath.ToSlash(p), "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func isSubpath(target, root string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// RevealInExplorer reveals the target file or directory in the OS file manager via mygo.Shell.
func RevealInExplorer(path string) error {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return errors.New("路径为空")
	}
	abs, err := filepath.Abs(clean)
	if err != nil {
		abs = clean
	}
	if mygo.App.IsReady() {
		mygo.Shell.ShowItemInFolder(abs)
	}
	return nil
}
