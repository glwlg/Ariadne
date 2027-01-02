//go:build !windows

package notepad

import "os"

// replaceFile atomically replaces dst with src on Unix filesystems.
func replaceFile(src, dst string) error {
	return os.Rename(src, dst)
}
