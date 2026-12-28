//go:build !windows

package pinned

import (
	"fancun/internal/pinnedimage"

	"github.com/egoist/mygo"
)

func detectMonitorMetrics(_ pinnedimage.PinnedImage) monitorMetrics {
	return monitorMetrics{
		Scale:   1.0,
		Monitor: physRect{Width: 1920, Height: 1080},
		Work:    physRect{Width: 1920, Height: 1080},
	}
}

func attachNativeHost(_ *mygo.Window, _ *controller) nativeHost {
	return nil
}
