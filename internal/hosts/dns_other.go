//go:build !windows && !darwin

package hosts

import (
	"context"
	"os/exec"
	"time"
)

// FlushDNSCache attempts a best-effort DNS resolver cache flush on Linux/Unix systems.
func FlushDNSCache() error {
	path, err := exec.LookPath("resolvectl")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, path, "flush-caches").Run()
	return nil
}
