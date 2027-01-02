//go:build windows

package networkmonitor

import (
	"testing"
	"unsafe"
)

func TestSocketTableLayoutsMatchWindowsABI(t *testing.T) {
	if size := unsafe.Sizeof(mibTCPRowOwnerPID{}); size != 24 {
		t.Fatalf("unexpected MIB_TCPROW_OWNER_PID size: %d", size)
	}
	if size := unsafe.Sizeof(mibTCP6RowOwnerPID{}); size != 56 {
		t.Fatalf("unexpected MIB_TCP6ROW_OWNER_PID size: %d", size)
	}
	if size := unsafe.Sizeof(mibUDPRowOwnerPID{}); size != 12 {
		t.Fatalf("unexpected MIB_UDPROW_OWNER_PID size: %d", size)
	}
	if size := unsafe.Sizeof(mibUDP6RowOwnerPID{}); size != 28 {
		t.Fatalf("unexpected MIB_UDP6ROW_OWNER_PID size: %d", size)
	}
	if port := networkPort(0x5000); port != 80 {
		t.Fatalf("expected network-order port 80, got %d", port)
	}
	var loopback6 [16]byte
	loopback6[15] = 1
	if got := ipv6HostPort(loopback6, 443); got != "[::1]:443" {
		t.Fatalf("unexpected ipv6HostPort: %q", got)
	}
}
