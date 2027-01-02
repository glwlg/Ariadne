package diskradar

import (
	"os"
	"strings"
)

// NormalizePathLower converts path separators to '\', lowercases, and trims trailing slashes
// (preserving drive roots like `c:\`).
func NormalizePathLower(path string) string {
	s := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(path), "/", `\`))
	for len(s) > 3 && strings.HasSuffix(s, `\`) {
		s = s[:len(s)-1]
	}
	if len(s) == 2 && isASCIIAlpha(s[0]) && s[1] == ':' {
		s += `\`
	}
	return s
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isSystemDrive(norm string) bool {
	if len(norm) >= 2 && isASCIIAlpha(norm[0]) && norm[1] == ':' {
		sysDrive := strings.TrimSpace(os.Getenv("SystemDrive"))
		if sysDrive == "" {
			sysDrive = strings.TrimSpace(os.Getenv("SYSTEMDRIVE"))
		}
		var sysLetter byte = 'c'
		if len(sysDrive) >= 2 && isASCIIAlpha(sysDrive[0]) && sysDrive[1] == ':' {
			sysLetter = strings.ToLower(sysDrive[:1])[0]
		}
		return strings.ToLower(norm[:1])[0] == sysLetter
	}
	return true
}

// IsProtectedPath enforces the hardcoded safety whitelist mirroring the Rust core.
//
// Protected paths include:
//   - Drive roots (`C:\`, `/`) and user profile roots (`C:\Users\<name>`)
//   - Core OS directories (`Windows`, `Program Files`, `Program Files (x86)`, `ProgramData`, `$Recycle.Bin`)
//   - `AppData\Roaming\uv` (while permitting `AppData\Local\uv\cache`)
//   - `WinGet` (`AppData\Local\Microsoft\WinGet`, `Microsoft.DesktopAppInstaller*`)
//   - `AppData\Roaming\Fancun`, `.config`, `config`, `configs`, `config.json`, `*.config`
//   - `.git`, `.ssh`, `.gnupg`
//
// Whitelist checks ALWAYS take strict precedence over developer cache classification and deletion.
func IsProtectedPath(path string) (bool, string) {
	norm := NormalizePathLower(path)
	if norm == "" || norm == `\` {
		return true, "系统根目录"
	}

	// Drive root like "c:\"
	if len(norm) == 3 && isASCIIAlpha(norm[0]) && norm[1] == ':' && norm[2] == '\\' {
		return true, "磁盘卷根目录"
	}

	rest := norm
	if len(rest) >= 2 && isASCIIAlpha(rest[0]) && rest[1] == ':' {
		rest = rest[2:]
	}
	trimmed := strings.TrimLeft(rest, `\`)
	if trimmed == "" {
		return true, "系统根目录"
	}

	rawParts := strings.Split(trimmed, `\`)
	segments := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if p != "" {
			segments = append(segments, p)
		}
	}
	if len(segments) == 0 {
		return true, "系统根目录"
	}

	hasDriveLetter := len(norm) >= 2 && isASCIIAlpha(norm[0]) && norm[1] == ':'
	onSysDrive := isSystemDrive(norm)

	// Volume-wide reserved OS directories (protected on every drive)
	switch segments[0] {
	case "$recycle.bin", "system volume information":
		return true, "系统保留目录"
	}

	// macOS / Linux system root directories (non-drive-letter POSIX roots)
	if !hasDriveLetter {
		switch segments[0] {
		case "system", "library", "usr", "etc", "applications", "bin", "sbin", "boot", "dev", "proc", "sys":
			return true, "系统目录"
		case "home":
			if len(segments) <= 2 {
				return true, "用户主目录"
			}
		}
	}

	// OS installation directories & user profile root: ONLY protected on the system drive (C:\ or /)
	if onSysDrive {
		switch segments[0] {
		case "windows":
			return true, "Windows 系统目录"
		case "program files", "program files (x86)":
			return true, "系统程序目录"
		case "programdata":
			return true, "系统 ProgramData 目录"
		case "users":
			if len(segments) <= 2 {
				return true, "用户主目录"
			}
		}
	}

	// Specifically protect AppData\Roaming\uv (while allowing AppData\Local\uv\cache!)
	if containsSubseq(segments, []string{"appdata", "roaming", "uv"}) ||
		containsSubseq(segments, []string{"roaming", "uv"}) {
		return true, `uv 配置目录 (Roaming\uv)`
	}

	// Protect Fancun / Ariadne user data
	if containsSubseq(segments, []string{"appdata", "roaming", "fancun"}) ||
		containsSubseq(segments, []string{"appdata", "roaming", "ariadne"}) {
		return true, "应用配置数据目录"
	}

	// Protect WinGet directories
	if containsSubseq(segments, []string{"appdata", "local", "microsoft", "winget"}) {
		return true, "WinGet 包管理目录"
	}
	for i, seg := range segments {
		if seg == "winget" {
			return true, "WinGet 包管理目录"
		}
		if seg == "packages" && i+1 < len(segments) && strings.HasPrefix(segments[i+1], "microsoft.desktopappinstaller") {
			return true, "WinGet 包管理目录"
		}
		if strings.HasPrefix(seg, "microsoft.desktopappinstaller") {
			return true, "WinGet 包管理目录"
		}
	}

	// Protect VCS, SSH, GPG, and user/project config directories/files.
	// Skip locking `config`/`configs` inside build/dependency/cache output trees (e.g.
	// build/config, dist/config, target/debug/.../config, node_modules/.../config)
	// to avoid false-positive locking of cleanable build artifacts.
	for i, seg := range segments {
		switch seg {
		case ".git", ".ssh", ".gnupg":
			return true, "版本控制或安全密钥目录"
		case ".config", "config", "configs":
			if !hasBuildOrCacheAncestor(segments[:i]) {
				return true, "配置目录"
			}
		case "config.json":
			if !hasBuildOrCacheAncestor(segments[:i]) {
				return true, "配置文件"
			}
		default:
			if strings.HasSuffix(seg, ".config") && !hasBuildOrCacheAncestor(segments[:i]) {
				return true, "配置文件"
			}
		}
	}

	return false, ""
}

func hasBuildOrCacheAncestor(ancestors []string) bool {
	for _, seg := range ancestors {
		switch seg {
		case "node_modules", "target", "build", "dist", "out",
			".next", ".nuxt", "obj", "__pycache__",
			".pytest_cache", ".mypy_cache", ".ruff_cache",
			".gradle", "cache", "caches", "go-build",
			"npm-cache", "pnpm-store", ".pnpm-store", "vendor":
			return true
		default:
			if strings.HasPrefix(seg, "cmake-build-") || strings.HasPrefix(seg, "build-") {
				return true
			}
		}
	}
	return false
}

func containsSubseq(haystack, needle []string) bool {
	if len(needle) == 0 || len(haystack) < len(needle) {
		return false
	}
	for i := 0; i <= len(haystack)-len(needle); i++ {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// ClassifyDevCache classifies a directory into a developer cache category.
// Safety whitelist always takes strict precedence: protected paths return ("", "").
func ClassifyDevCache(path, name string, childNames, siblingNames []string) (category string, label string) {
	if protected, _ := IsProtectedPath(path); protected {
		return "", ""
	}
	norm := NormalizePathLower(path)
	lowerName := strings.ToLower(strings.TrimSpace(name))
	if lowerName == "" {
		return "", ""
	}

	if lowerName == "node_modules" {
		return "node_modules", "Node 依赖 (node_modules)"
	}

	if strings.Contains(lowerName, ".previous-") {
		return "app_backup", "旧版升级备份 (*.previous-*)"
	}

	if strings.HasSuffix(norm, `\uv\cache`) || strings.HasSuffix(norm, `\uv-cache`) {
		return "uv_cache", "uv 包缓存"
	}

	if strings.HasSuffix(norm, `\cargo\target`) || strings.HasSuffix(norm, `\.cargo\target`) {
		return "cargo_target", "Cargo 构建缓存"
	}
	if lowerName == "target" {
		hasMarker := false
		for _, c := range childNames {
			if strings.EqualFold(c, ".rustc_info.json") || strings.EqualFold(c, "CACHEDIR.TAG") {
				hasMarker = true
				break
			}
		}
		hasSiblingCargo := false
		for _, s := range siblingNames {
			if strings.EqualFold(s, "Cargo.toml") {
				hasSiblingCargo = true
				break
			}
		}
		if hasMarker || hasSiblingCargo {
			return "cargo_target", "Cargo 构建缓存"
		}
	}

	if strings.HasSuffix(norm, `\go\pkg\mod\cache`) || lowerName == "go-build" {
		return "go_cache", "Go 构建与模块缓存"
	}

	if strings.HasSuffix(norm, `\.gradle\caches`) {
		return "gradle_cache", "Gradle 缓存"
	}

	if strings.HasSuffix(norm, `\pip\cache`) ||
		lowerName == "__pycache__" ||
		lowerName == ".pytest_cache" ||
		lowerName == ".ruff_cache" ||
		lowerName == ".mypy_cache" {
		return "python_cache", "Python 缓存"
	}

	if lowerName == ".next" || lowerName == ".nuxt" {
		return "frontend_build", "前端框架构建缓存"
	}
	if lowerName == "dist" || lowerName == "build" {
		for _, s := range siblingNames {
			if strings.EqualFold(s, "package.json") {
				return "frontend_build", "前端构建产物"
			}
		}
	}

	if lowerName == "bin" || lowerName == "obj" {
		for _, s := range siblingNames {
			ls := strings.ToLower(s)
			if strings.HasSuffix(ls, ".csproj") || strings.HasSuffix(ls, ".fsproj") {
				return "dotnet_build", ".NET 构建产物"
			}
		}
	}

	if lowerName == "npm-cache" ||
		lowerName == "pnpm-store" ||
		lowerName == ".pnpm-store" ||
		strings.HasSuffix(norm, `\yarn\cache`) ||
		strings.HasSuffix(norm, `\nuget\packages`) ||
		strings.HasSuffix(norm, `\.nuget\packages`) {
		return "pkg_cache", "包管理器缓存"
	}

	return "", ""
}

// HasVirtualDiskExt checks if a file name has a common sparse virtual disk extension.
func HasVirtualDiskExt(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".vhdx") ||
		strings.HasSuffix(lower, ".vhd") ||
		strings.HasSuffix(lower, ".vmdk") ||
		strings.HasSuffix(lower, ".qcow2") ||
		strings.HasSuffix(lower, ".img")
}
