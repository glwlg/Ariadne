package workdocs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// NativeDocParseResult holds the structured output from the native Rust `anydoc` library
// (fancun_docparse.dll / libfancun_docparse.dylib / libfancun_docparse.so).
type NativeDocParseResult struct {
	OK            bool   `json:"ok"`
	Format        string `json:"format,omitempty"`
	Markdown      string `json:"markdown,omitempty"`
	ErrorKind     string `json:"error_kind,omitempty"`
	Error         string `json:"error,omitempty"`
	NeedsOCRPages []int  `json:"needs_ocr_pages,omitempty"`
	PageCount     int    `json:"page_count,omitempty"`
}

func docParseLibFileName() string {
	switch runtime.GOOS {
	case "windows":
		return "fancun_docparse.dll"
	case "darwin":
		return "libfancun_docparse.dylib"
	default:
		return "libfancun_docparse.so"
	}
}

func findDocParseLibPath() string {
	if env := strings.TrimSpace(os.Getenv("FANCUN_DOCPARSE_LIB")); env != "" {
		if info, err := os.Stat(env); err == nil && !info.IsDir() {
			return env
		}
	}
	name := docParseLibFileName()
	var candidates []string
	if exe, err := os.Executable(); err == nil && exe != "" {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "doc-parse", name),
			filepath.Join(dir, name),
			filepath.Join(dir, "..", "Frameworks", name),
			filepath.Join(dir, "..", "Resources", "doc-parse", name),
		)
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		candidates = append(candidates,
			filepath.Join(wd, "bin", "doc-parse", name),
			filepath.Join(wd, "native", "fancun-docparse", "target", "release", name),
			filepath.Join(wd, "..", "..", "native", "fancun-docparse", "target", "release", name),
			filepath.Join(wd, "..", "..", "bin", "doc-parse", name),
		)
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

func decodeNativeDocParseJSON(raw []byte) (NativeDocParseResult, error) {
	var res NativeDocParseResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return NativeDocParseResult{}, err
	}
	return res, nil
}
