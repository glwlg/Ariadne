package workdocs

import (
	"path/filepath"
	"strings"
)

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
