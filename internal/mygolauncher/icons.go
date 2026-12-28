package mygolauncher

import (
	"path/filepath"
	"strings"

	"fancun/internal/contracts"
	"fancun/internal/mygoui"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
	"github.com/skip2/go-qrcode"
)

type iconVisual struct {
	glyph *ui.SVG
	color ui.Color
}

func resultIconVisual(r contracts.SearchResult, tk *theme.Tokens) iconVisual {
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

func fileIconVisual(r contracts.SearchResult, tk *theme.Tokens) iconVisual {
	if r.Icon == "folder" {
		return iconVisual{glyph: lucide.FolderOpen(), color: ui.Hex("#D97706")}
	}
	if r.Payload != nil {
		if isDir, ok := r.Payload["isDirectory"].(bool); ok && isDir {
			return iconVisual{glyph: lucide.FolderOpen(), color: ui.Hex("#D97706")}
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

func extensionIconVisual(ext string, tk *theme.Tokens) iconVisual {
	switch ext {
	// Programming languages & web code
	case "go":
		return iconVisual{glyph: lucide.FileCode(), color: ui.Hex("#0891B2")}
	case "rs":
		return iconVisual{glyph: lucide.FileCode(), color: ui.Hex("#EA580C")}
	case "ts", "tsx":
		return iconVisual{glyph: lucide.FileCode(), color: ui.Hex("#2563EB")}
	case "js", "jsx", "mjs", "cjs":
		return iconVisual{glyph: lucide.FileCode(), color: ui.Hex("#CA8A04")}
	case "py", "pyw", "ipynb":
		return iconVisual{glyph: lucide.FileCode(), color: ui.Hex("#3B82F6")}
	case "java", "kt", "kts", "scala", "groovy":
		return iconVisual{glyph: lucide.FileCode(), color: ui.Hex("#DC2626")}
	case "c", "cc", "cpp", "cxx", "h", "hpp", "cs", "swift", "dart":
		return iconVisual{glyph: lucide.FileCode(), color: ui.Hex("#4F46E5")}
	case "vue":
		return iconVisual{glyph: lucide.FileCode(), color: ui.Hex("#16A34A")}
	case "html", "htm", "xml", "xhtml", "xaml", "svelte", "astro":
		return iconVisual{glyph: lucide.CodeXml(), color: ui.Hex("#EA580C")}
	case "css", "scss", "sass", "less":
		return iconVisual{glyph: lucide.FileCode2(), color: ui.Hex("#0284C7")}
	case "php", "rb", "lua", "r", "zig", "nim":
		return iconVisual{glyph: lucide.FileCode(), color: ui.Hex("#7C3AED")}

	// Structured data & config
	case "json", "jsonc", "json5":
		return iconVisual{glyph: lucide.FileJson(), color: ui.Hex("#7C3AED")}
	case "yaml", "yml", "toml", "ini", "cfg", "conf", "env", "properties", "reg", "editorconfig":
		return iconVisual{glyph: lucide.FileCog(), color: ui.Hex("#475569")}

	// Shell & scripts
	case "sh", "bash", "zsh", "fish", "bat", "cmd", "ps1", "psm1":
		return iconVisual{glyph: lucide.FileTerminal(), color: ui.Hex("#059669")}

	// Documents & text
	case "pdf":
		return iconVisual{glyph: lucide.BookOpenText(), color: ui.Hex("#DC2626")}
	case "doc", "docx", "odt", "rtf", "wps":
		return iconVisual{glyph: lucide.FileText(), color: ui.Hex("#2563EB")}
	case "md", "mdx", "rst", "txt", "log":
		return iconVisual{glyph: lucide.FileText(), color: ui.Hex("#0284C7")}
	case "epub", "mobi", "azw3", "chm":
		return iconVisual{glyph: lucide.BookOpen(), color: ui.Hex("#0D9488")}

	// Spreadsheets, presentations & diagrams
	case "xls", "xlsx", "xlsm", "csv", "tsv", "ods", "et":
		return iconVisual{glyph: lucide.FileSpreadsheet(), color: ui.Hex("#16A34A")}
	case "ppt", "pptx", "odp", "dps", "key":
		return iconVisual{glyph: lucide.FileChartColumn(), color: ui.Hex("#EA580C")}
	case "xmind", "drawio", "mm", "excalidraw", "vsdx", "puml", "mmd":
		return iconVisual{glyph: lucide.Workflow(), color: ui.Hex("#0D9488")}

	// Databases
	case "db", "sqlite", "sqlite3", "sql", "mdb", "accdb", "parquet", "duckdb":
		return iconVisual{glyph: lucide.Database(), color: ui.Hex("#4F46E5")}

	// Images & design
	case "png", "jpg", "jpeg", "gif", "webp", "svg", "bmp", "ico", "tif", "tiff", "avif", "heic", "psd", "ai", "fig", "sketch":
		return iconVisual{glyph: lucide.FileImage(), color: ui.Hex("#DB2777")}

	// Video
	case "mp4", "mkv", "mov", "avi", "webm", "flv", "wmv", "m4v", "mpeg", "mpg":
		return iconVisual{glyph: lucide.FileVideo(), color: ui.Hex("#9333EA")}

	// Audio
	case "mp3", "wav", "flac", "aac", "ogg", "m4a", "wma", "opus", "mid":
		return iconVisual{glyph: lucide.FileMusic(), color: ui.Hex("#E11D48")}

	// Archives & disk images
	case "zip", "7z", "rar", "tar", "gz", "tgz", "bz2", "xz", "zst", "iso", "cab", "whl", "jar", "war":
		return iconVisual{glyph: lucide.FileArchive(), color: ui.Hex("#B45309")}

	// Executables & installers
	case "exe", "msi", "msix", "appx", "lnk", "com":
		return iconVisual{glyph: lucide.AppWindow(), color: ui.Hex("#0284C7")}
	case "dll", "sys", "so", "dylib", "lib", "a", "o", "wasm":
		return iconVisual{glyph: lucide.Binary(), color: ui.Hex("#64748B")}

	// Certificates & keys
	case "pem", "crt", "cer", "pfx", "p12", "pub", "jks", "ppk", "asc":
		return iconVisual{glyph: lucide.FileKey(), color: ui.Hex("#CA8A04")}

	// Fonts
	case "ttf", "otf", "woff", "woff2", "eot":
		return iconVisual{glyph: lucide.FileType(), color: ui.Hex("#6366F1")}

	default:
		color := ui.Hex("#3B82F6")
		if tk != nil {
			color = tk.InfoText
		}
		return iconVisual{glyph: lucide.File(), color: color}
	}
}

func appIconVisual(name string, tk *theme.Tokens) iconVisual {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	// Browsers
	case strings.Contains(lower, "chrome"):
		return iconVisual{glyph: lucide.Globe(), color: ui.Hex("#2563EB")}
	case strings.Contains(lower, "edge"):
		return iconVisual{glyph: lucide.Globe(), color: ui.Hex("#0284C7")}
	case strings.Contains(lower, "firefox"):
		return iconVisual{glyph: lucide.Globe(), color: ui.Hex("#EA580C")}
	case strings.Contains(lower, "brave"), strings.Contains(lower, "arc"), strings.Contains(lower, "opera"), strings.Contains(lower, "browser"), strings.Contains(lower, "浏览器"):
		return iconVisual{glyph: lucide.Compass(), color: ui.Hex("#2563EB")}

	// IDEs & editors
	case strings.Contains(lower, "visual studio code"), strings.Contains(lower, "vscode"), strings.Contains(lower, "cursor"), strings.Contains(lower, "trae"), strings.Contains(lower, "windsurf"), strings.Contains(lower, "zed"), strings.Contains(lower, "sublime"), strings.Contains(lower, "notepad"):
		return iconVisual{glyph: lucide.Code2(), color: ui.Hex("#2563EB")}
	case strings.Contains(lower, "idea"), strings.Contains(lower, "goland"), strings.Contains(lower, "pycharm"), strings.Contains(lower, "webstorm"), strings.Contains(lower, "clion"), strings.Contains(lower, "datagrip"), strings.Contains(lower, "jetbrains"), strings.Contains(lower, "visual studio"):
		return iconVisual{glyph: lucide.Code2(), color: ui.Hex("#7C3AED")}

	// Terminals & SSH
	case strings.Contains(lower, "terminal"), strings.Contains(lower, "powershell"), strings.Contains(lower, "cmd"), strings.Contains(lower, "命令提示符"), strings.Contains(lower, "wsl"), strings.Contains(lower, "git bash"), strings.Contains(lower, "xshell"), strings.Contains(lower, "finalshell"), strings.Contains(lower, "putty"), strings.Contains(lower, "tabby"), strings.Contains(lower, "wezterm"):
		return iconVisual{glyph: lucide.Terminal(), color: ui.Hex("#059669")}

	// IM & collaboration
	case strings.Contains(lower, "wechat"), strings.Contains(lower, "微信"):
		return iconVisual{glyph: lucide.MessageCircle(), color: ui.Hex("#16A34A")}
	case strings.Contains(lower, "dingtalk"), strings.Contains(lower, "钉钉"):
		return iconVisual{glyph: lucide.MessageCircle(), color: ui.Hex("#2563EB")}
	case strings.Contains(lower, "feishu"), strings.Contains(lower, "飞书"), strings.Contains(lower, "lark"):
		return iconVisual{glyph: lucide.MessageCircle(), color: ui.Hex("#0D9488")}
	case strings.Contains(lower, "qq"), strings.Contains(lower, "telegram"), strings.Contains(lower, "teams"):
		return iconVisual{glyph: lucide.MessageCircle(), color: ui.Hex("#0284C7")}
	case strings.Contains(lower, "discord"), strings.Contains(lower, "slack"):
		return iconVisual{glyph: lucide.MessageCircle(), color: ui.Hex("#4F46E5")}

	// Notes & Office
	case strings.Contains(lower, "excel"):
		return iconVisual{glyph: lucide.FileSpreadsheet(), color: ui.Hex("#16A34A")}
	case strings.Contains(lower, "word"):
		return iconVisual{glyph: lucide.FileText(), color: ui.Hex("#2563EB")}
	case strings.Contains(lower, "powerpoint"):
		return iconVisual{glyph: lucide.FileChartColumn(), color: ui.Hex("#EA580C")}
	case strings.Contains(lower, "wps"), strings.Contains(lower, "notion"), strings.Contains(lower, "obsidian"), strings.Contains(lower, "typora"), strings.Contains(lower, "onenote"):
		return iconVisual{glyph: lucide.BookOpen(), color: ui.Hex("#4F46E5")}

	// DevOps / Databases / API
	case strings.Contains(lower, "docker"):
		return iconVisual{glyph: lucide.Box(), color: ui.Hex("#0284C7")}
	case strings.Contains(lower, "navicat"), strings.Contains(lower, "dbeaver"), strings.Contains(lower, "redis"), strings.Contains(lower, "mysql"), strings.Contains(lower, "postgres"):
		return iconVisual{glyph: lucide.Database(), color: ui.Hex("#4F46E5")}
	case strings.Contains(lower, "postman"), strings.Contains(lower, "apifox"), strings.Contains(lower, "insomnia"):
		return iconVisual{glyph: lucide.Wrench(), color: ui.Hex("#EA580C")}
	case strings.Contains(lower, "mail"), strings.Contains(lower, "outlook"), strings.Contains(lower, "foxmail"), strings.Contains(lower, "thunderbird"):
		return iconVisual{glyph: lucide.Mail(), color: ui.Hex("#0284C7")}

	// System tools
	case strings.Contains(lower, "calculator"), strings.Contains(lower, "计算器"):
		return iconVisual{glyph: lucide.Calculator(), color: ui.Hex("#0891B2")}
	case strings.Contains(lower, "explorer"), strings.Contains(lower, "资源管理器"):
		return iconVisual{glyph: lucide.FolderOpen(), color: ui.Hex("#D97706")}
	case strings.Contains(lower, "setting"), strings.Contains(lower, "设置"), strings.Contains(lower, "控制面板"):
		return iconVisual{glyph: lucide.Settings(), color: ui.Hex("#475569")}
	case strings.Contains(lower, "task manager"), strings.Contains(lower, "任务管理器"):
		return iconVisual{glyph: lucide.Cpu(), color: ui.Hex("#059669")}
	case strings.Contains(lower, "music"), strings.Contains(lower, "spotify"), strings.Contains(lower, "音乐"):
		return iconVisual{glyph: lucide.FileMusic(), color: ui.Hex("#E11D48")}
	case strings.Contains(lower, "vlc"), strings.Contains(lower, "potplayer"), strings.Contains(lower, "obs"), strings.Contains(lower, "剪映"):
		return iconVisual{glyph: lucide.FileVideo(), color: ui.Hex("#9333EA")}
	case strings.Contains(lower, "ai"), strings.Contains(lower, "chatgpt"), strings.Contains(lower, "claude"), strings.Contains(lower, "gemini"), strings.Contains(lower, "豆包"):
		return iconVisual{glyph: lucide.Bot(), color: ui.Hex("#7C3AED")}
	}

	color := ui.Hex("#4F46E5")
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

func sourceTint(tk *theme.Tokens, resultType contracts.SearchResultType) ui.Color {
	if tk == nil {
		switch resultType {
		case contracts.ResultClipboard:
			return ui.Hex("#D97706")
		case contracts.ResultFile:
			return ui.Hex("#2563EB")
		case contracts.ResultWorkflow:
			return ui.Hex("#4F46E5")
		default:
			return ui.Hex("#64748B")
		}
	}
	switch resultType {
	case contracts.ResultClipboard:
		return tk.WarningText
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
