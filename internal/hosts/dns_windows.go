//go:build windows

package hosts

import (
	"fmt"

	"golang.org/x/sys/windows"
)

var (
	dnsapiDLL                 = windows.NewLazySystemDLL("dnsapi.dll")
	procDnsFlushResolverCache = dnsapiDLL.NewProc("DnsFlushResolverCache")
)

// FlushDNSCache flushes the Windows DNS resolver cache via dnsapi.dll!DnsFlushResolverCache.
func FlushDNSCache() error {
	if err := procDnsFlushResolverCache.Find(); err != nil {
		return fmt.Errorf("加载 DnsFlushResolverCache 失败: %w", err)
	}
	ret, _, callErr := procDnsFlushResolverCache.Call()
	if ret == 0 {
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			return fmt.Errorf("刷新 Windows DNS 缓存失败: %w", callErr)
		}
		return fmt.Errorf("刷新 Windows DNS 缓存失败")
	}
	return nil
}
