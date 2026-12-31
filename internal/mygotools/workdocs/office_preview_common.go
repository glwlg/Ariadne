package workdocsui

import (
	"path"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// officePreviewState captures the status of the native installed Office Preview Handler.
type officePreviewState struct {
	Supported   bool
	Loading     bool
	Ready       bool
	HandlerName string
	ActivePath  string
	Error       string
}

// isNativeOfficeExt reports whether filePath is an Office document eligible for
// native OS Shell IPreviewHandler embedding (Microsoft Word, Excel, PowerPoint, WPS).
func isNativeOfficeExt(filePath string) bool {
	switch normalizedOfficeExt(filePath) {
	case ".xlsx", ".xls", ".xlsm", ".docx", ".doc", ".pptx", ".ppt":
		return true
	default:
		return false
	}
}

// officeCOMKind returns "word", "excel", "ppt", or "" for files that can be
// rendered to high-fidelity cached PDF via installed Microsoft Office COM.
func officeCOMKind(filePath string) string {
	switch normalizedOfficeExt(filePath) {
	case ".docx", ".doc", ".rtf", ".odt":
		return "word"
	case ".xlsx", ".xls", ".xlsm":
		return "excel"
	case ".pptx", ".ppt":
		return "ppt"
	default:
		return ""
	}
}

func isOfficeCOMExt(filePath string) bool {
	return officeCOMKind(filePath) != ""
}

func normalizedOfficeExt(filePath string) string {
	clean := strings.TrimSpace(filePath)
	if idx := strings.IndexAny(clean, "?#"); idx >= 0 {
		clean = clean[:idx]
	}
	clean = strings.ReplaceAll(clean, `\`, "/")
	return strings.ToLower(path.Ext(clean))
}

// officePreviewRequest describes a local Office file to render using the installed Office handler.
type officePreviewRequest struct {
	FilePath string
	CacheKey string
}

// officePreviewHost embeds Windows Shell IPreviewHandler (Microsoft Word, Excel,
// PowerPoint, WPS) directly inside the right preview pane via an owned borderless
// Win32 container HWND on a dedicated COM STA thread.
// Zero idle overhead: Release() unloads COM and destroys the container immediately.
type officePreviewHost struct {
	mu           sync.Mutex
	win          *mygo.Window
	stageHandle  ui.Handle
	occluded     bool
	activeKey    string
	activePath   string
	handlerName  string
	loading      bool
	ready        bool
	lastErr      string
	gen          uint64
	lastBounds   ui.Rect
	hasBounds    bool
	unsubs       []func()
	platformImpl *officePreviewPlatform
}

func newOfficePreviewHost() *officePreviewHost {
	return &officePreviewHost{}
}
