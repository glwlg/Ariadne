package notepad

import (
	"os"
	"path/filepath"
	"strings"
)

// ExtractOpenFileArgs extracts file paths intended to be opened in Fancun Notepad from
// command-line arguments (either via `--open-notepad <path>` or direct positional file paths).
// Known internal flags and subcommands are skipped so normal app launches stay unaffected.
func ExtractOpenFileArgs(args []string, cwd string) []string {
	if len(args) == 0 {
		return nil
	}
	var files []string
	seen := make(map[string]bool)

	addPath := func(raw string) {
		p := strings.TrimSpace(strings.Trim(raw, `"`))
		if p == "" {
			return
		}
		if !filepath.IsAbs(p) && strings.TrimSpace(cwd) != "" {
			p = filepath.Join(cwd, p)
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			return
		}
		key := strings.ToLower(filepath.Clean(p))
		if seen[key] {
			return
		}
		seen[key] = true
		files = append(files, p)
	}

	skipNext := false
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "" {
			continue
		}
		if skipNext {
			skipNext = false
			continue
		}
		lower := strings.ToLower(arg)

		// Skip internal service subcommands completely
		if i == 0 && (lower == "filesearch-service" || lower == "filesearch-service-install" || lower == "filesearch-service-remove") {
			return nil
		}

		// Explicit notepad open flag
		if lower == "--open-notepad" || lower == "-open-notepad" {
			if i+1 < len(args) {
				addPath(args[i+1])
				i++
			}
			continue
		}
		if strings.HasPrefix(lower, "--open-notepad=") {
			addPath(arg[len("--open-notepad="):])
			continue
		}

		// Skip known Fancun flags (with or without following value)
		if lower == "--restart-wait-pid" || lower == "--settings-config" || lower == "--view" || lower == "-view" || lower == "--share-inbox" || lower == "-share-inbox" {
			skipNext = true
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}

		// Positional file argument (e.g., Windows "Open With" invoking `fancun.exe "C:\foo.py"`)
		addPath(arg)
	}
	return files
}
