//go:build !windows

package windowidentity

import (
	"fancun/assets"

	"github.com/egoist/mygo"
)

func applyNativeIdentity(_ *mygo.Window, _ assets.ModuleIdentity) {}
