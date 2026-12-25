//go:build !windows

package pinned

import (
	"fancun/internal/pinnedimage"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func detectMonitorMetrics(_ pinnedimage.PinnedImage) monitorMetrics {
	return monitorMetrics{
		Scale:   1.0,
		Monitor: physRect{Width: 1920, Height: 1080},
		Work:    physRect{Width: 1920, Height: 1080},
	}
}

func attachNativeHost(_ application.Window, _ *controller) nativeHost {
	return nil
}
