//go:build darwin

package hosts

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

// FlushDNSCache flushes the macOS Directory Service DNS cache.
func FlushDNSCache() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "dscacheutil", "-flushcache").CombinedOutput(); err != nil {
		return fmt.Errorf("刷新 macOS DNS 缓存失败: %w (%s)", err, string(out))
	}
	return nil
}
