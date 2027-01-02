package mygolauncher

import (
	"path/filepath"
	"strings"

	"fancun/internal/contracts"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
)

type iconVisual struct {
	glyph *ui.SVG
	color s.Color
}

func resultIconVisual(r contracts.SearchResult, tk *mygoui.ThemeTokens) iconVisual {
	switch r.Type {
	case contracts.ResultFile:
		return fileIconVisual(r, tk)
	case contracts.ResultApp:
		return appIconVisual(r.Title, tk)
	}
	return iconVisual{
		glyph: resultGlyph(r.Type, r.Icon),
		color: sourceTint(tk, r.Type),
	}
}

func fileIconVisual(r contracts.SearchResult, tk *mygoui.ThemeTokens) iconVisual {
	if r.Icon == "folder" {
		return iconVisual{glyph: lucide.FolderOpen(), color: s.LightDark(s.Hex("#D97706"), s.Hex("#F59E0B"))}
	}
	if r.Payload != nil {
		if isDir, ok := r.Payload["isDirectory"].(bool); ok && isDir {
			return iconVisual{glyph: lucide.FolderOpen(), color: s.LightDark(s.Hex("#D97706"), s.Hex("#F59E0B"))}
		}
	}

	ext := ""
	if r.Payload != nil {
		if v, ok := r.Payload["extension"].(string); ok {
			ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(v), "."))
		}
	}
	if ext == "" {
		ext = strings.ToLower(strings.TrimPrefix(filepath.Ext(strings.TrimSpace(r.Title)), "."))
	}
	return extensionIconVisual(ext, tk)
}

func extensionIconVisual(ext string, tk *mygoui.ThemeTokens) iconVisual {
	switch ext {
	// Programming languages & web code
	case "go":
		return iconVisual{glyph: lucide.FileCode(), color: s.LightDark(s.Hex("#0891B2"), s.Hex("#22D3EE"))}
	case "rs":
		return iconVisual{glyph: lucide.FileCode(), color: s.LightDark(s.Hex("#EA580C"), s.Hex("#FB923C"))}
	case "ts", "tsx":
		return iconVisual{glyph: lucide.FileCode(), color: s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))}
	case "js", "jsx", "mjs", "cjs":
		return iconVisual{glyph: lucide.FileCode(), color: s.LightDark(s.Hex("#CA8A04"), s.Hex("#FACC15"))}
	case "py", "pyw", "ipynb":
		return iconVisual{glyph: lucide.FileCode(), color: s.LightDark(s.Hex("#3B82F6"), s.Hex("#60A5FA"))}
	case "java", "kt", "kts", "scala", "groovy":
		return iconVisual{glyph: lucide.FileCode(), color: s.LightDark(s.Hex("#DC2626"), s.Hex("#F87171"))}
	case "c", "cc", "cpp", "cxx", "h", "hpp", "cs", "swift", "dart":
		return iconVisual{glyph: lucide.FileCode(), color: s.LightDark(s.Hex("#4F46E5"), s.Hex("#818CF8"))}
	case "vue":
		return iconVisual{glyph: lucide.FileCode(), color: s.LightDark(s.Hex("#16A34A"), s.Hex("#4ADE80"))}
	case "html", "htm", "xml", "xhtml", "xaml", "svelte", "astro":
		return iconVisual{glyph: lucide.CodeXml(), color: s.LightDark(s.Hex("#EA580C"), s.Hex("#FB923C"))}
	case "css", "scss", "sass", "less":
		return iconVisual{glyph: lucide.FileCode2(), color: s.LightDark(s.Hex("#0284C7"), s.Hex("#38BDF8"))}
	case "php", "rb", "lua", "r", "zig", "nim":
		return iconVisual{glyph: lucide.FileCode(), color: s.LightDark(s.Hex("#7C3AED"), s.Hex("#A78BFA"))}

	// Structured data & config
	case "json", "jsonc", "json5":
		return iconVisual{glyph: lucide.FileJson(), color: s.LightDark(s.Hex("#7C3AED"), s.Hex("#C084FC"))}
	case "yaml", "yml", "toml", "ini", "cfg", "conf", "env", "properties", "reg", "editorconfig":
		return iconVisual{glyph: lucide.FileCog(), color: s.LightDark(s.Hex("#475569"), s.Hex("#94A3B8"))}

	// Shell & scripts
	case "sh", "bash", "zsh", "fish", "bat", "cmd", "ps1", "psm1":
		return iconVisual{glyph: lucide.FileTerminal(), color: s.LightDark(s.Hex("#059669"), s.Hex("#34D399"))}

	// Documents & text
	case "pdf":
		return iconVisual{glyph: lucide.BookOpenText(), color: s.LightDark(s.Hex("#DC2626"), s.Hex("#F87171"))}
	case "doc", "docx", "odt", "rtf", "wps":
		return iconVisual{glyph: lucide.FileText(), color: s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))}
	case "md", "mdx", "rst", "txt", "log":
		return iconVisual{glyph: lucide.FileText(), color: s.LightDark(s.Hex("#0284C7"), s.Hex("#38BDF8"))}
	case "epub", "mobi", "azw3", "chm":
		return iconVisual{glyph: lucide.BookOpen(), color: s.LightDark(s.Hex("#0D9488"), s.Hex("#2DD4BF"))}

	// Spreadsheets, presentations & diagrams
	case "xls", "xlsx", "xlsm", "csv", "tsv", "ods", "et":
		return iconVisual{glyph: lucide.FileSpreadsheet(), color: s.LightDark(s.Hex("#16A34A"), s.Hex("#4ADE80"))}
	case "ppt", "pptx", "odp", "dps", "key":
		return iconVisual{glyph: lucide.FileChartColumn(), color: s.LightDark(s.Hex("#EA580C"), s.Hex("#FB923C"))}
	case "xmind", "drawio", "mm", "excalidraw", "vsdx", "puml", "mmd":
		return iconVisual{glyph: lucide.Workflow(), color: s.LightDark(s.Hex("#0D9488"), s.Hex("#2DD4BF"))}

	// Databases
	case "db", "sqlite", "sqlite3", "sql", "mdb", "accdb", "parquet", "duckdb":
		return iconVisual{glyph: lucide.Database(), color: s.LightDark(s.Hex("#4F46E5"), s.Hex("#818CF8"))}

	// Images & design
	case "png", "jpg", "jpeg", "gif", "webp", "svg", "bmp", "ico", "tif", "tiff", "avif", "heic", "psd", "ai", "fig", "sketch":
		return iconVisual{glyph: lucide.FileImage(), color: s.LightDark(s.Hex("#DB2777"), s.Hex("#F472B6"))}

	// Video
	case "mp4", "mkv", "mov", "avi", "webm", "flv", "wmv", "m4v", "mpeg", "mpg":
		return iconVisual{glyph: lucide.FileVideo(), color: s.LightDark(s.Hex("#9333EA"), s.Hex("#C084FC"))}

	// Audio
	case "mp3", "wav", "flac", "aac", "ogg", "m4a", "wma", "opus", "mid":
		return iconVisual{glyph: lucide.FileMusic(), color: s.LightDark(s.Hex("#E11D48"), s.Hex("#FB7185"))}

	// Archives & disk images
	case "zip", "7z", "rar", "tar", "gz", "tgz", "bz2", "xz", "zst", "iso", "cab", "whl", "jar", "war":
		return iconVisual{glyph: lucide.FileArchive(), color: s.LightDark(s.Hex("#B45309"), s.Hex("#F59E0B"))}

	// Executables & installers
	case "exe", "msi", "msix", "appx", "lnk", "com":
		return iconVisual{glyph: lucide.AppWindow(), color: s.LightDark(s.Hex("#0284C7"), s.Hex("#38BDF8"))}
	case "dll", "sys", "so", "dylib", "lib", "a", "o", "wasm":
		return iconVisual{glyph: lucide.Binary(), color: s.LightDark(s.Hex("#64748B"), s.Hex("#94A3B8"))}

	// Certificates & keys
	case "pem", "crt", "cer", "pfx", "p12", "pub", "jks", "ppk", "asc":
		return iconVisual{glyph: lucide.FileKey(), color: s.LightDark(s.Hex("#CA8A04"), s.Hex("#FACC15"))}

	// Fonts
	case "ttf", "otf", "woff", "woff2", "eot":
		return iconVisual{glyph: lucide.FileType(), color: s.LightDark(s.Hex("#6366F1"), s.Hex("#818CF8"))}

	default:
		color := s.LightDark(s.Hex("#3B82F6"), s.Hex("#60A5FA"))
		if tk != nil {
			color = tk.InfoText
		}
		return iconVisual{glyph: lucide.File(), color: color}
	}
}

func appIconVisual(name string, tk *mygoui.ThemeTokens) iconVisual {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	// Browsers
	case strings.Contains(lower, "chrome"):
		return iconVisual{glyph: lucide.Globe(), color: s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))}
	case strings.Contains(lower, "edge"):
		return iconVisual{glyph: lucide.Globe(), color: s.LightDark(s.Hex("#0284C7"), s.Hex("#38BDF8"))}
	case strings.Contains(lower, "firefox"):
		return iconVisual{glyph: lucide.Globe(), color: s.LightDark(s.Hex("#EA580C"), s.Hex("#FB923C"))}
	case strings.Contains(lower, "brave"), strings.Contains(lower, "arc"), strings.Contains(lower, "opera"), strings.Contains(lower, "browser"), strings.Contains(lower, "浏览器"):
		return iconVisual{glyph: lucide.Compass(), color: s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))}

	// IDEs & editors
	case strings.Contains(lower, "visual studio code"), strings.Contains(lower, "vscode"), strings.Contains(lower, "cursor"), strings.Contains(lower, "trae"), strings.Contains(lower, "windsurf"), strings.Contains(lower, "zed"), strings.Contains(lower, "sublime"), strings.Contains(lower, "notepad"):
		return iconVisual{glyph: lucide.Code2(), color: s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))}
	case strings.Contains(lower, "idea"), strings.Contains(lower, "goland"), strings.Contains(lower, "pycharm"), strings.Contains(lower, "webstorm"), strings.Contains(lower, "clion"), strings.Contains(lower, "datagrip"), strings.Contains(lower, "jetbrains"), strings.Contains(lower, "visual studio"):
		return iconVisual{glyph: lucide.Code2(), color: s.LightDark(s.Hex("#7C3AED"), s.Hex("#A78BFA"))}

	// Terminals & SSH
	case strings.Contains(lower, "terminal"), strings.Contains(lower, "powershell"), strings.Contains(lower, "cmd"), strings.Contains(lower, "命令提示符"), strings.Contains(lower, "wsl"), strings.Contains(lower, "git bash"), strings.Contains(lower, "xshell"), strings.Contains(lower, "finalshell"), strings.Contains(lower, "putty"), strings.Contains(lower, "tabby"), strings.Contains(lower, "wezterm"):
		return iconVisual{glyph: lucide.Terminal(), color: s.LightDark(s.Hex("#059669"), s.Hex("#34D399"))}

	// IM & collaboration
	case strings.Contains(lower, "wechat"), strings.Contains(lower, "微信"):
		return iconVisual{glyph: lucide.MessageCircle(), color: s.LightDark(s.Hex("#16A34A"), s.Hex("#4ADE80"))}
	case strings.Contains(lower, "dingtalk"), strings.Contains(lower, "钉钉"):
		return iconVisual{glyph: lucide.MessageCircle(), color: s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))}
	case strings.Contains(lower, "feishu"), strings.Contains(lower, "飞书"), strings.Contains(lower, "lark"):
		return iconVisual{glyph: lucide.MessageCircle(), color: s.LightDark(s.Hex("#0D9488"), s.Hex("#2DD4BF"))}
	case strings.Contains(lower, "qq"), strings.Contains(lower, "telegram"), strings.Contains(lower, "teams"):
		return iconVisual{glyph: lucide.MessageCircle(), color: s.LightDark(s.Hex("#0284C7"), s.Hex("#38BDF8"))}
	case strings.Contains(lower, "discord"), strings.Contains(lower, "slack"):
		return iconVisual{glyph: lucide.MessageCircle(), color: s.LightDark(s.Hex("#4F46E5"), s.Hex("#818CF8"))}

	// Notes & Office
	case strings.Contains(lower, "excel"):
		return iconVisual{glyph: lucide.FileSpreadsheet(), color: s.LightDark(s.Hex("#16A34A"), s.Hex("#4ADE80"))}
	case strings.Contains(lower, "word"):
		return iconVisual{glyph: lucide.FileText(), color: s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))}
	case strings.Contains(lower, "powerpoint"):
		return iconVisual{glyph: lucide.FileChartColumn(), color: s.LightDark(s.Hex("#EA580C"), s.Hex("#FB923C"))}
	case strings.Contains(lower, "wps"), strings.Contains(lower, "notion"), strings.Contains(lower, "obsidian"), strings.Contains(lower, "typora"), strings.Contains(lower, "onenote"):
		return iconVisual{glyph: lucide.BookOpen(), color: s.LightDark(s.Hex("#4F46E5"), s.Hex("#818CF8"))}

	// DevOps / Databases / API
	case strings.Contains(lower, "docker"):
		return iconVisual{glyph: lucide.Box(), color: s.LightDark(s.Hex("#0284C7"), s.Hex("#38BDF8"))}
	case strings.Contains(lower, "navicat"), strings.Contains(lower, "dbeaver"), strings.Contains(lower, "redis"), strings.Contains(lower, "mysql"), strings.Contains(lower, "postgres"):
		return iconVisual{glyph: lucide.Database(), color: s.LightDark(s.Hex("#4F46E5"), s.Hex("#818CF8"))}
	case strings.Contains(lower, "postman"), strings.Contains(lower, "apifox"), strings.Contains(lower, "insomnia"):
		return iconVisual{glyph: lucide.Wrench(), color: s.LightDark(s.Hex("#EA580C"), s.Hex("#FB923C"))}
	case strings.Contains(lower, "mail"), strings.Contains(lower, "outlook"), strings.Contains(lower, "foxmail"), strings.Contains(lower, "thunderbird"):
		return iconVisual{glyph: lucide.Mail(), color: s.LightDark(s.Hex("#0284C7"), s.Hex("#38BDF8"))}

	// System tools
	case strings.Contains(lower, "calculator"), strings.Contains(lower, "计算器"):
		return iconVisual{glyph: lucide.Calculator(), color: s.LightDark(s.Hex("#0891B2"), s.Hex("#22D3EE"))}
	case strings.Contains(lower, "explorer"), strings.Contains(lower, "资源管理器"):
		return iconVisual{glyph: lucide.FolderOpen(), color: s.LightDark(s.Hex("#D97706"), s.Hex("#F59E0B"))}
	case strings.Contains(lower, "setting"), strings.Contains(lower, "设置"), strings.Contains(lower, "控制面板"):
		return iconVisual{glyph: lucide.Settings(), color: s.LightDark(s.Hex("#475569"), s.Hex("#94A3B8"))}
	case strings.Contains(lower, "task manager"), strings.Contains(lower, "任务管理器"):
		return iconVisual{glyph: lucide.Cpu(), color: s.LightDark(s.Hex("#059669"), s.Hex("#34D399"))}
	case strings.Contains(lower, "music"), strings.Contains(lower, "spotify"), strings.Contains(lower, "音乐"):
		return iconVisual{glyph: lucide.FileMusic(), color: s.LightDark(s.Hex("#E11D48"), s.Hex("#FB7185"))}
	case strings.Contains(lower, "vlc"), strings.Contains(lower, "potplayer"), strings.Contains(lower, "obs"), strings.Contains(lower, "剪映"):
		return iconVisual{glyph: lucide.FileVideo(), color: s.LightDark(s.Hex("#9333EA"), s.Hex("#C084FC"))}
	case strings.Contains(lower, "ai"), strings.Contains(lower, "chatgpt"), strings.Contains(lower, "claude"), strings.Contains(lower, "gemini"), strings.Contains(lower, "豆包"):
		return iconVisual{glyph: lucide.Bot(), color: s.LightDark(s.Hex("#7C3AED"), s.Hex("#A78BFA"))}
	}

	color := s.Palette.Accent
	if tk != nil {
		color = tk.Primary
	}
	return iconVisual{glyph: lucide.AppWindow(), color: color}
}

func resultGlyph(resultType contracts.SearchResultType, iconName string) *ui.SVG {
	switch iconName {
	case "app":
		return lucide.AppWindow()
	case "capture":
		return lucide.Camera()
	case "clipboard":
		return lucide.Clipboard()
	case "command":
		return lucide.Terminal()
	case "file":
		return lucide.FileText()
	case "folder":
		return lucide.FolderOpen()
	case "open":
		return lucide.ExternalLink()
	case "pin":
		return lucide.Pin()
	case "plugin", "plugin_result", "plugin_trigger", "code":
		return lucide.Code()
	case "settings":
		return lucide.Settings()
	case "workflow":
		return lucide.Workflow()
	}
	switch resultType {
	case contracts.ResultApp:
		return lucide.AppWindow()
	case contracts.ResultCapture:
		return lucide.Camera()
	case contracts.ResultClipboard:
		return lucide.Clipboard()
	case contracts.ResultCommand:
		return lucide.Terminal()
	case contracts.ResultFile:
		return lucide.FileText()
	case contracts.ResultPluginTrigger, contracts.ResultPluginResult:
		return lucide.Code()
	case contracts.ResultSettings:
		return lucide.Settings()
	case contracts.ResultWorkflow:
		return lucide.Workflow()
	default:
		return lucide.FileText()
	}
}

func sourceTint(tk *mygoui.ThemeTokens, resultType contracts.SearchResultType) s.Color {
	if tk == nil {
		switch resultType {
		case contracts.ResultClipboard:
			return s.Palette.Warning
		case contracts.ResultFile:
			return s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))
		case contracts.ResultWorkflow:
			return s.Palette.Accent
		default:
			return s.Palette.TextMuted
		}
	}
	switch resultType {
	case contracts.ResultClipboard:
		return tk.Warning
	case contracts.ResultFile:
		return tk.InfoText
	case contracts.ResultWorkflow:
		return tk.Primary
	default:
		return tk.TextSecondary
	}
}

func encodeQRBitmap(text string) *ui.Bitmap {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	pngBytes, err := qrcode.Encode(trimmed, qrcode.Medium, 192)
	if err != nil || len(pngBytes) == 0 {
		return nil
	}
	return mygoui.DecodeImageBytes(pngBytes)
}
