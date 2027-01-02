//go:build darwin

package workdocs

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const darwinUFDataless uint32 = 0x40000000 // UF_DATALESS on macOS APFS / FileProvider (iCloud Drive, OneDrive)

var (
	cloudOnlyProbeHook func(path string, info os.FileInfo) (bool, bool)
	hydrateCloudHook   func(path string) error
)

func isCloudOnlyFile(path string, info os.FileInfo) bool {
	if cloudOnlyProbeHook != nil {
		if v, ok := cloudOnlyProbeHook(path, info); ok {
			return v
		}
	}
	base := filepath.Base(path)
	if strings.HasSuffix(strings.ToLower(base), ".icloud") {
		return true
	}
	if info == nil {
		var err error
		info, err = os.Lstat(path)
		if err != nil {
			return false
		}
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
		if st.Flags&darwinUFDataless != 0 {
			return true
		}
	}
	return false
}

func hydrateCloudFile(path string) error {
	if hydrateCloudHook != nil {
		return hydrateCloudHook(path)
	}
	if strings.HasSuffix(strings.ToLower(filepath.Base(path)), ".icloud") {
		_ = exec.Command("brctl", "download", path).Run()
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(io.Discard, f)
	return err
}
