//go:build !windows

package pinned

import (
	"fancun/internal/pinnedimage"

	"github.com/egoist/mygo"
)

func detectMonitorMetrics(pin pinnedimage.PinnedImage) monitorMetrics {
	if m, ok := detectMonitorMetricsFromDisplays(pin); ok {
		return m
	}
	return monitorMetrics{
		Scale:   1.0,
		Monitor: physRect{Width: 1920, Height: 1080},
		Work:    physRect{Width: 1920, Height: 1080},
	}
}

func attachNativeHost(_ *mygo.Window, _ *controller) nativeHost {
	return nil
}
