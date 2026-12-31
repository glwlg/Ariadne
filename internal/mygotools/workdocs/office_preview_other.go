//go:build !windows

package workdocsui

import (
	"github.com/egoist/mygo"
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

func (h *officePreviewHost) Render(c *ui.Context, _ officePreviewRequest) officePreviewState {
	if c != nil {
		ui.Box(c).Fill()
	}
	return officePreviewState{Supported: false}
}

func (h *officePreviewHost) Reload() {}

func (h *officePreviewHost) Release() {}

func (h *officePreviewHost) Close() {}
