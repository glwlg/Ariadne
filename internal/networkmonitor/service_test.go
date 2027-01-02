package networkmonitor

import (
	"errors"
	"testing"
	"time"
)

func TestSnapshotComputesTrafficRates(t *testing.T) {
	now := time.Unix(100, 0)
	calls := 0
	service := NewServiceWithReader(func() ([]interfaceCounter, error) {
		calls++
		if calls == 1 {
			return []interfaceCounter{counterFixture(1000, 5000)}, nil
		}
		return []interfaceCounter{counterFixture(3048, 7048)}, nil
	})
	service.now = func() time.Time { return now }

	first := service.Snapshot()
	if first.UploadBytesPerSecond != 0 || first.DownloadBytesPerSecond != 0 {
		t.Fatalf("first snapshot should not invent rates: %#v", first)
	}

	now = now.Add(2 * time.Second)
	second := service.Snapshot()

	if second.BytesSent != 3048 || second.BytesReceived != 7048 {
		t.Fatalf("unexpected totals: %#v", second)
	}
	if second.UploadBytesPerSecond != 1024 || second.DownloadBytesPerSecond != 1024 {
		t.Fatalf("expected 1024 B/s rates, got %#v", second)
	}
	if second.ActiveAdapterCount != 1 || len(second.Adapters) != 1 {
		t.Fatalf("expected active adapter summary: %#v", second)
	}
}

func TestSnapshotKeepsCounterErrorsVisible(t *testing.T) {
	service := NewServiceWithReader(func() ([]interfaceCounter, error) {
		return nil, errors.New("counter unavailable")
	})

	snapshot := service.Snapshot()

	if snapshot.LastError != "counter unavailable" {
		t.Fatalf("expected counter error in snapshot, got %#v", snapshot)
	}
}

func TestBytesPerSecondIgnoresCounterReset(t *testing.T) {
	if got := bytesPerSecond(10, 20, 1); got != 0 {
		t.Fatalf("counter reset should produce zero rate, got %f", got)
	}
}

func TestProcessSnapshotUsesAdapterTotalAndKeepsUnattributedTrafficVisible(t *testing.T) {
	now := time.Unix(100, 0)
	adapterCalls := 0
	service := NewServiceWithReader(func() ([]interfaceCounter, error) {
		adapterCalls++
		if adapterCalls == 1 {
			return []interfaceCounter{counterFixture(1000, 5000)}, nil
		}
		return []interfaceCounter{counterFixture(3048, 9096)}, nil
	})
	service.now = func() time.Time { return now }
	processCalls := 0
	service.processReader = func() ([]processCounter, error) {
		processCalls++
		sent := uint64(1000)
		received := uint64(2000)
		if processCalls > 1 {
			sent += 1024
			received += 2048
		}
		return []processCounter{
			{
				pid: 7, name: "browser.exe", path: `C:\browser.exe`,
				bytesSent: sent, bytesReceived: received,
				connections: []ProcessConnection{
					{LocalAddress: "127.0.0.1:1", RemoteAddress: "127.0.0.1:2"},
					{LocalAddress: "127.0.0.1:3", RemoteAddress: "127.0.0.1:4"},
				},
			},
		}, nil
	}
	service.SetProcessIconResolver(func(path string) string { return "/icons/browser.png" })

	first := service.ProcessSnapshot()
	if first.ProcessCount != 1 || first.ConnectionCount != 2 || first.DownloadBytesPerSecond != 0 {
		t.Fatalf("first snapshot should keep connections without inventing adapter rates: %#v", first)
	}

	now = now.Add(2 * time.Second)
	second := service.ProcessSnapshot()
	if second.DownloadBytesPerSecond != 2048 || second.UploadBytesPerSecond != 1024 {
		t.Fatalf("expected authoritative adapter rates, got %#v", second)
	}
	if len(second.Processes) != 2 || second.Processes[0].Name != "browser.exe" || len(second.Processes[0].Connections) != 2 {
		t.Fatalf("expected process plus unattributed residual, got %#v", second)
	}
	if second.Processes[0].IconURL != "/icons/browser.png" || second.Processes[1].Name != "系统/其他" {
		t.Fatalf("expected real icon and explicit residual, got %#v", second.Processes)
	}
}

func TestSnapshotAndProcessSnapshotShareUnifiedAdapterBaseline(t *testing.T) {
	now := time.Unix(200, 0)
	adapterCalls := 0
	service := NewServiceWithReader(func() ([]interfaceCounter, error) {
		adapterCalls++
		switch adapterCalls {
		case 1:
			return []interfaceCounter{counterFixture(1000, 2000)}, nil
		default:
			return []interfaceCounter{counterFixture(5096, 10192)}, nil
		}
	})
	service.now = func() time.Time { return now }
	service.processReader = func() ([]processCounter, error) {
		return []processCounter{
			{pid: 42, createTime: 9001, name: "app.exe", bytesSent: 500, bytesReceived: 1000},
		}, nil
	}

	// Prime baseline via Snapshot()
	first := service.Snapshot()
	if first.UploadBytesPerSecond != 0 || first.DownloadBytesPerSecond != 0 {
		t.Fatalf("expected zero initial rates, got %#v", first)
	}

	// Advance 2 seconds: call ProcessSnapshot() first, then Snapshot() within coalesce TTL.
	// Both must report identical rates from the unified baseline with only 2 total adapter reads!
	now = now.Add(2 * time.Second)
	procSnap := service.ProcessSnapshot()
	now = now.Add(100 * time.Millisecond)
	trafficSnap := service.Snapshot()

	if adapterCalls != 2 {
		t.Fatalf("expected unified adapter reads to coalesce to 2 calls, got %d", adapterCalls)
	}
	if procSnap.UploadBytesPerSecond != trafficSnap.UploadBytesPerSecond ||
		procSnap.DownloadBytesPerSecond != trafficSnap.DownloadBytesPerSecond {
		t.Fatalf("rates diverged: process=(up=%v, down=%v) vs traffic=(up=%v, down=%v)",
			procSnap.UploadBytesPerSecond, procSnap.DownloadBytesPerSecond,
			trafficSnap.UploadBytesPerSecond, trafficSnap.DownloadBytesPerSecond)
	}
	if trafficSnap.UploadBytesPerSecond != 2048 || trafficSnap.DownloadBytesPerSecond != 4096 {
		t.Fatalf("expected unified rates up=2048 down=4096, got %#v", trafficSnap)
	}
}

func TestProcessSnapshotDoesNotMisattributeRecycledPID(t *testing.T) {
	now := time.Unix(300, 0)
	service := NewServiceWithReader(func() ([]interfaceCounter, error) {
		return []interfaceCounter{counterFixture(1000, 1000)}, nil
	})
	service.now = func() time.Time { return now }

	call := 0
	service.processReader = func() ([]processCounter, error) {
		call++
		if call == 1 {
			return []processCounter{
				{pid: 88, createTime: 1000, name: "old.exe", bytesSent: 1000, bytesReceived: 1000},
			}, nil
		}
		// Same PID 88, brand-new createTime 2000 with higher cumulative counter: must NOT attribute delta from old.exe!
		return []processCounter{
			{pid: 88, createTime: 2000, name: "new.exe", bytesSent: 5000, bytesReceived: 9000},
		}, nil
	}

	_ = service.ProcessSnapshot()
	now = now.Add(2 * time.Second)
	second := service.ProcessSnapshot()
	if len(second.Processes) != 1 || second.Processes[0].Name != "new.exe" {
		t.Fatalf("expected new.exe, got %#v", second.Processes)
	}
	if second.Processes[0].DownloadBytesPerSecond != 0 || second.Processes[0].UploadBytesPerSecond != 0 {
		t.Fatalf("recycled PID misattributed old process counters: %#v", second.Processes[0])
	}
}

func counterFixture(sent uint64, received uint64) interfaceCounter {
	return interfaceCounter{
		name:                   "Ethernet",
		alias:                  "Ethernet",
		description:            "Test adapter",
		interfaceIndex:         7,
		operational:            true,
		transmitLinkBitsPerSec: 1_000_000_000,
		receiveLinkBitsPerSec:  1_000_000_000,
		bytesSent:              sent,
		bytesReceived:          received,
	}
}
