package assets

import (
	_ "embed"
	"strings"
)

// LogoPNG holds the embedded Fancun brand icon PNG used for window/taskbar icons.
//
//go:embed logo.png
var LogoPNG []byte

// NotepadLogoPNG holds the embedded dedicated logo for Fancun Notepad.
//
//go:embed logo-notepad.png
var NotepadLogoPNG []byte

// ImageViewerLogoPNG holds the embedded dedicated logo for Fancun Image Viewer.
//
//go:embed logo-image-viewer.png
var ImageViewerLogoPNG []byte

// DiskRadarLogoPNG holds the embedded dedicated logo for Fancun Disk Radar.
//
//go:embed logo-disk-radar.png
var DiskRadarLogoPNG []byte

// APITestingLogoPNG holds the embedded dedicated logo for Fancun API Testing.
//
//go:embed logo-api-testing.png
var APITestingLogoPNG []byte

// WorkDocsLogoPNG holds the embedded dedicated logo for Fancun Work Docs.
//
//go:embed logo-work-docs.png
var WorkDocsLogoPNG []byte

// ModuleIdentity describes a module's dedicated icon and Windows taskbar identity.
type ModuleIdentity struct {
	View        string
	AppID       string
	DisplayName string
	IconPNG     []byte
	IconFile    string
}

// CompanionIconFiles lists the module .ico files shipped alongside logo.ico.
var CompanionIconFiles = []string{
	"logo-notepad.ico",
	"logo-image-viewer.ico",
	"logo-disk-radar.ico",
	"logo-api-testing.ico",
	"logo-work-docs.ico",
}

// ModuleIdentityForView returns the dedicated module identity for views that
// have their own taskbar slot and logo.
func ModuleIdentityForView(view string) (ModuleIdentity, bool) {
	switch strings.ToLower(strings.TrimSpace(view)) {
	case "notepad":
		return ModuleIdentity{
			View:        "notepad",
			AppID:       "Fancun.Notepad",
			DisplayName: "Fancun 记事本",
			IconPNG:     NotepadLogoPNG,
			IconFile:    "logo-notepad.ico",
		}, true
	case "image-viewer":
		return ModuleIdentity{
			View:        "image-viewer",
			AppID:       "Fancun.ImageViewer",
			DisplayName: "Fancun 看图",
			IconPNG:     ImageViewerLogoPNG,
			IconFile:    "logo-image-viewer.ico",
		}, true
	case "disk-radar":
		return ModuleIdentity{
			View:        "disk-radar",
			AppID:       "Fancun.DiskRadar",
			DisplayName: "Fancun 磁盘雷达",
			IconPNG:     DiskRadarLogoPNG,
			IconFile:    "logo-disk-radar.ico",
		}, true
	case "api-testing":
		return ModuleIdentity{
			View:        "api-testing",
			AppID:       "Fancun.APITesting",
			DisplayName: "Fancun API 测试",
			IconPNG:     APITestingLogoPNG,
			IconFile:    "logo-api-testing.ico",
		}, true
	case "work-docs":
		return ModuleIdentity{
			View:        "work-docs",
			AppID:       "Fancun.WorkDocs",
			DisplayName: "Fancun 工作文档",
			IconPNG:     WorkDocsLogoPNG,
			IconFile:    "logo-work-docs.ico",
		}, true
	default:
		return ModuleIdentity{}, false
	}
}

// WindowIconForView returns the module-specific PNG icon if configured, or fallback otherwise.
func WindowIconForView(view string, fallback []byte) []byte {
	if id, ok := ModuleIdentityForView(view); ok && len(id.IconPNG) > 0 {
		return id.IconPNG
	}
	if len(fallback) > 0 {
		return fallback
	}
	return LogoPNG
}
