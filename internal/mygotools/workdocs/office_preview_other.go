//go:build !windows

package workdocsui

import (
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type officePreviewPlatform struct{}

func hasOfficePreviewHandler(_ string) (string, bool) { return "", false }

func (h *officePreviewHost) Supported() bool { return false }

func (h *officePreviewHost) SetWindow(_ *mygo.Window) {}

func (h *officePreviewHost) SetOverlayOccluded(_ bool) {}

func (h *officePreviewHost) State() officePreviewState {
	return officePreviewState{Supported: false}
}

func (h *officePreviewHost) EnsureTarget(_ officePreviewRequest) {}

func (h *officePreviewHost) MountStage() {
	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
}

func (h *officePreviewHost) Reload() {}

func (h *officePreviewHost) Release() {}

func (h *officePreviewHost) Close() {}
