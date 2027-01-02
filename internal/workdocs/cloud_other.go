//go:build !windows && !darwin

package workdocs

import (
	"io"
	"os"
)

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
	return false
}

func hydrateCloudFile(path string) error {
	if hydrateCloudHook != nil {
		return hydrateCloudHook(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(io.Discard, f)
	return err
}
