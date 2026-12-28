//go:build !windows

package filesearch

import "errors"

type rustFileIndex struct{}

func openRustFileIndex(string) (fileIndex, error) {
	return nil, errors.New("rust search DLL is only used on Windows")
}

func buildRustNTFSIndex(string, FileSearchPolicy) (fileIndex, error) {
	return nil, errors.New("rust search DLL is only used on Windows")
}
