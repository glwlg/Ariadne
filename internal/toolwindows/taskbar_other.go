//go:build !windows

package toolwindows

import "github.com/egoist/mygo"

func applyNetworkMiniTaskbarOwner(window *mygo.Window) {}

func refreshNetworkMiniTaskbarLayer(window *mygo.Window) {}

func networkMiniTaskbarForegroundActive() bool { return false }

func watchNetworkMiniTaskbarForeground(stop <-chan struct{}, onTaskbarForeground func()) error {
	<-stop
	return nil
}

func isOrdinaryWindowAlive(window *mygo.Window) bool { return window != nil && !window.IsDestroyed() }

func releaseOrdinaryWindowIcons() {}

func enableOrdinaryWindowTaskbarToggle(window *mygo.Window) {}

func setOrdinaryWindowIcon(window *mygo.Window, icon []byte) {}
