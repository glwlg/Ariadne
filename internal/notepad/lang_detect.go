package notepad

import (
	"encoding/json/jsontext"
	"path/filepath"
	"strings"
	"unicode"
)

// DetectLanguageFromPath returns the language implied by path's file extension or well-known filename.
// Returns LangText if the extension is absent or unrecognized.
func DetectLanguageFromPath(path string) Language {
	base := strings.ToLower(strings.TrimSpace(filepath.Base(path)))
	switch base {
	case "makefile", "dockerfile", "bashrc", ".bashrc", ".zshrc", ".profile", ".bash_profile":
		return LangShell
	case ".env", ".gitconfig", ".editorconfig", ".npmrc", "hosts":
		return LangINI
	}

	switch strings.ToLower(strings.TrimSpace(filepath.Ext(path))) {
	case ".json", ".jsonc", ".geojson", ".jsonl", ".ndjson":
		return LangJSON
	case ".sql", ".ddl", ".dml":
		return LangSQL
	case ".md", ".markdown", ".mdown", ".mkd":
		return LangMarkdown
	case ".html", ".htm", ".xhtml":
		return LangHTML
	case ".xml", ".xsd", ".xsl", ".xslt", ".svg", ".plist", ".csproj", ".vbproj", ".fsproj", ".vcxproj", ".pom", ".config", ".manifest", ".xaml":
		return LangXML
	case ".yaml", ".yml":
		return LangYAML
	case ".py", ".pyw", ".pyi":
		return LangPython
	case ".go":
		return LangGo
	case ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts":
		return LangJS
	case ".sh", ".bash", ".zsh", ".fish", ".ps1", ".psm1", ".bat", ".cmd":
		return LangShell
	case ".ini", ".conf", ".cfg", ".cnf", ".env", ".properties", ".toml", ".inf":
		return LangINI
	default:
		return LangText
	}
}

// DetectLanguage determines the best language from path first, and falls back to content-based
// detection whenever the file has no extension or an unrecognized extension (excluding explicit .txt/.log).
func DetectLanguage(path, sample string) Language {
	if byPath := DetectLanguageFromPath(path); byPath != LangText {
		return byPath
	}
	ext := strings.ToLower(strings.TrimSpace(filepath.Ext(path)))
	if ext == ".txt" || ext == ".log" || ext == ".csv" {
		return LangText
	}
	return DetectLanguageFromContent(sample)
}

// DetectLanguageFromContent inspects up to the first 8 KB of text to infer a supported language.
func DetectLanguageFromContent(content string) Language {
	if len(content) > 8192 {
		content = content[:8192]
	}
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return LangText
	}

	lines := splitSampleLines(trimmed, 80)
	firstLine := strings.TrimSpace(lines[0])
	lowerTrim := strings.ToLower(trimmed)

	// 1. Shebang detection (highest confidence for extensionless scripts)
	if strings.HasPrefix(firstLine, "#!") {
		sb := strings.ToLower(firstLine)
		switch {
		case strings.Contains(sb, "python"):
			return LangPython
		case strings.Contains(sb, "node") || strings.Contains(sb, "deno") || strings.Contains(sb, "bun"):
			return LangJS
		case strings.Contains(sb, "sh") || strings.Contains(sb, "bash") || strings.Contains(sb, "zsh") || strings.Contains(sb, "pwsh"):
			return LangShell
		}
	}

	// 2. JSON detection (strict validation or clean object/array prefix for truncated large-file samples)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		v := jsontext.Value(trimmed)
		if v.IsValid() {
			return LangJSON
		}
		// Truncated large JSON file: check first line / prefix structure
		if looksLikeJSONPrefix(trimmed) {
			return LangJSON
		}
	}

	// 3. HTML vs XML detection
	if strings.HasPrefix(lowerTrim, "<!doctype html") || strings.HasPrefix(lowerTrim, "<html") {
		return LangHTML
	}
	if strings.HasPrefix(lowerTrim, "<?xml") {
		return LangXML
	}
	if strings.HasPrefix(trimmed, "<") && strings.Contains(trimmed, ">") {
		if strings.Contains(lowerTrim, "<head") || strings.Contains(lowerTrim, "<body") ||
			strings.Contains(lowerTrim, "<div") || strings.Contains(lowerTrim, "<script") ||
			strings.Contains(lowerTrim, "<style") || strings.Contains(lowerTrim, "<span") {
			return LangHTML
		}
		if looksLikeXML(trimmed) {
			return LangXML
		}
	}

	// 4. Go source detection
	if looksLikeGo(lines) {
		return LangGo
	}

	// 5. Python source detection
	if looksLikePython(lines) {
		return LangPython
	}

	// 6. JavaScript / TypeScript detection
	if looksLikeJS(lines) {
		return LangJS
	}

	// 7. SQL detection
	if looksLikeSQLDocument(lines) {
		return LangSQL
	}

	// 8. Shell script detection
	if looksLikeShell(lines) {
		return LangShell
	}

	// 9. INI / properties config detection
	if looksLikeINI(lines) {
		return LangINI
	}

	// 10. YAML detection
	if looksLikeYAML(lines) {
		return LangYAML
	}

	// 11. Markdown detection
	if looksLikeMarkdown(lines) {
		return LangMarkdown
	}

	return LangText
}

func splitSampleLines(s string, maxLines int) []string {
	var out []string
	start := 0
	for i := 0; i < len(s) && len(out) < maxLines; i++ {
		if s[i] == '\n' {
			out = append(out, strings.TrimRight(s[start:i], "\r"))
			start = i + 1
		}
	}
	if start <= len(s) && len(out) < maxLines {
		out = append(out, strings.TrimRight(s[start:], "\r"))
	}
	return out
}

func looksLikeJSONPrefix(trimmed string) bool {
	if len(trimmed) < 4 {
		return false
	}
	rest := strings.TrimSpace(trimmed[1:])
	if trimmed[0] == '{' {
		if !strings.HasPrefix(rest, `"`) {
			return false
		}
		closeQuote := strings.IndexByte(rest[1:], '"')
		if closeQuote < 0 {
			return false
		}
		after := strings.TrimSpace(rest[closeQuote+2:])
		return strings.HasPrefix(after, ":")
	}
	if trimmed[0] == '[' {
		return strings.HasPrefix(rest, "{") || strings.HasPrefix(rest, `"`) || strings.HasPrefix(rest, "[")
	}
	return false
}

func looksLikeXML(trimmed string) bool {
	// Extract first tag name after '<'
	i := 1
	if i < len(trimmed) && (trimmed[i] == '?' || trimmed[i] == '!') {
		return strings.Contains(trimmed, "</") || strings.Contains(trimmed, "/>")
	}
	start := i
	for i < len(trimmed) && (unicode.IsLetter(rune(trimmed[i])) || unicode.IsDigit(rune(trimmed[i])) || trimmed[i] == ':' || trimmed[i] == '_' || trimmed[i] == '-') {
		i++
	}
	if i == start || i >= len(trimmed) {
		return false
	}
	tag := trimmed[start:i]
	return strings.Contains(trimmed, "</"+tag+">") || strings.Contains(trimmed, "/>")
}

func looksLikeGo(lines []string) bool {
	hasPackage := false
	hasGoConstruct := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		if strings.HasPrefix(line, "package ") && len(strings.Fields(line)) == 2 {
			hasPackage = true
		}
		if strings.HasPrefix(line, "func ") || strings.HasPrefix(line, "import (") ||
			(strings.HasPrefix(line, `import "`) && strings.HasSuffix(line, `"`)) ||
			strings.HasPrefix(line, "type ") && (strings.Contains(line, " struct") || strings.Contains(line, " interface")) ||
			strings.Contains(line, ":=") {
			hasGoConstruct = true
		}
	}
	return hasPackage && hasGoConstruct
}

func looksLikePython(lines []string) bool {
	score := 0
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		switch {
		case strings.HasPrefix(line, "def ") && strings.HasSuffix(line, ":"):
			score += 3
		case strings.HasPrefix(line, "async def ") && strings.HasSuffix(line, ":"):
			score += 3
		case strings.HasPrefix(line, "class ") && strings.HasSuffix(line, ":"):
			score += 2
		case strings.HasPrefix(line, "from ") && strings.Contains(line, " import "):
			score += 3
		case strings.HasPrefix(line, "import ") && !strings.Contains(line, ";") && !strings.Contains(line, "{"):
			score += 2
		case strings.Contains(line, `if __name__ == "__main__"`) || strings.Contains(line, `if __name__ == '__main__'`):
			score += 4
		case strings.HasPrefix(line, "elif ") && strings.HasSuffix(line, ":"):
			score += 2
		case strings.HasPrefix(line, "except ") && strings.HasSuffix(line, ":"):
			score += 2
		}
		if score >= 3 {
			return true
		}
	}
	return false
}

func looksLikeJS(lines []string) bool {
	score := 0
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		switch {
		case strings.HasPrefix(line, "import ") && strings.Contains(line, " from "):
			score += 3
		case strings.HasPrefix(line, "export default ") || strings.HasPrefix(line, "export function ") || strings.HasPrefix(line, "export const ") || strings.HasPrefix(line, "export interface "):
			score += 3
		case strings.HasPrefix(line, "const ") && (strings.Contains(line, "=>") || strings.Contains(line, "require(") || strings.HasSuffix(line, ";")):
			score += 2
		case strings.HasPrefix(line, "function ") && strings.Contains(line, "(") && strings.Contains(line, "{"):
			score += 2
		case strings.HasPrefix(line, "console.log("):
			score += 2
		case strings.HasPrefix(line, "module.exports"):
			score += 3
		}
		if score >= 3 {
			return true
		}
	}
	return false
}

func looksLikeSQLDocument(lines []string) bool {
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "--") || strings.HasPrefix(line, "/*") {
			continue
		}
		return LooksLikeSQL(line)
	}
	return false
}

func looksLikeShell(lines []string) bool {
	score := 0
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		switch {
		case strings.HasPrefix(line, "set -e") || strings.HasPrefix(line, "set -euo"):
			score += 3
		case strings.HasPrefix(line, "export ") && strings.Contains(line, "="):
			score += 2
		case line == "fi" || line == "esac" || line == "done":
			score += 2
		case strings.HasPrefix(line, "if [") || strings.HasPrefix(line, "if [["):
			score += 2
		case strings.HasPrefix(line, "echo ") && strings.Contains(line, "$"):
			score += 1
		}
		if score >= 3 {
			return true
		}
	}
	return false
}

func looksLikeINI(lines []string) bool {
	sections := 0
	kvPairs := 0
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") && len(line) > 2 && !strings.ContainsAny(line, ",\"'") {
			sections++
			continue
		}
		if eq := strings.IndexByte(line, '='); eq > 0 {
			key := strings.TrimSpace(line[:eq])
			if isSimpleConfigKey(key) {
				kvPairs++
			}
		}
	}
	return (sections >= 1 && kvPairs >= 1) || kvPairs >= 3
}

func looksLikeYAML(lines []string) bool {
	hasDocSep := false
	kvCount := 0
	nonEmpty := 0
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		nonEmpty++
		if line == "---" {
			hasDocSep = true
			continue
		}
		if strings.HasPrefix(line, "- ") && strings.Contains(line, ": ") {
			kvCount++
			continue
		}
		if colon := strings.IndexByte(line, ':'); colon > 0 {
			key := strings.TrimSpace(line[:colon])
			rest := line[colon+1:]
			if isSimpleConfigKey(key) && (rest == "" || strings.HasPrefix(rest, " ")) && !strings.Contains(line, "://") {
				kvCount++
			}
		}
	}
	if hasDocSep && kvCount >= 1 {
		return true
	}
	return kvCount >= 3 && kvCount*2 >= nonEmpty
}

func looksLikeMarkdown(lines []string) bool {
	score := 0
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "### "):
			score += 2
		case strings.HasPrefix(line, "```"):
			score += 2
		case strings.Contains(line, "](") && strings.Contains(line, "["):
			score += 2
		case strings.HasPrefix(line, "- [ ] ") || strings.HasPrefix(line, "- [x] "):
			score += 2
		case strings.HasPrefix(line, "| ") && strings.HasSuffix(line, " |"):
			score += 1
		}
		if score >= 3 {
			return true
		}
	}
	return false
}

func isSimpleConfigKey(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' && r != '.' {
			return false
		}
	}
	return true
}
