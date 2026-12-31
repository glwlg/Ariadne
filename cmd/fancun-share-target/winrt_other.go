//go:build !windows

package main

import (
	"log"

	"fancun/internal/workdocs"
)

func captureWindowsShareTarget(*log.Logger) (*workdocs.ShareStagePayload, bool, error) {
	return nil, false, nil
}

func revealFancunWorkDocs(string, *log.Logger) {}
