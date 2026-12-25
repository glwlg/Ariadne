package netmon

import (
	"testing"

	"fancun/internal/networkmonitor"
)

func TestFilterAndSortProcesses(t *testing.T) {
	sample := []networkmonitor.ProcessTraffic{
		{PID: 100, Name: "chrome.exe", Path: `C:\Apps\chrome.exe`, DownloadBytesPerSecond: 500, UploadBytesPerSecond: 100, BytesReceived: 1000, BytesSent: 200},
		{PID: 200, Name: "code.exe", Path: `C:\Tools\code.exe`, DownloadBytesPerSecond: 1200, UploadBytesPerSecond: 50, BytesReceived: 500, BytesSent: 100},
		{PID: 300, Name: "sync.exe", Path: `D:\Cloud\sync.exe`, DownloadBytesPerSecond: 100, UploadBytesPerSecond: 900, BytesReceived: 2000, BytesSent: 3000},
	}

	byDown := filterAndSortProcesses(sample, "", sortDown, true)
	if len(byDown) != 3 || byDown[0].Name != "code.exe" || byDown[2].Name != "sync.exe" {
		t.Fatalf("unexpected down sort order: %+v", byDown)
	}

	byUp := filterAndSortProcesses(sample, "", sortUp, true)
	if byUp[0].Name != "sync.exe" || byUp[2].Name != "code.exe" {
		t.Fatalf("unexpected up sort order: %+v", byUp)
	}

	byTotal := filterAndSortProcesses(sample, "", sortTotal, true)
	if byTotal[0].Name != "sync.exe" || byTotal[0].TotalBytes != 5000 {
		t.Fatalf("unexpected total sort order: %+v", byTotal)
	}

	byNameAsc := filterAndSortProcesses(sample, "", sortName, false)
	if byNameAsc[0].Name != "chrome.exe" || byNameAsc[2].Name != "sync.exe" {
		t.Fatalf("unexpected name asc sort order: %+v", byNameAsc)
	}

	filtered := filterAndSortProcesses(sample, "200", sortDown, true)
	if len(filtered) != 1 || filtered[0].PID != 200 {
		t.Fatalf("expected PID filter to match 200, got %+v", filtered)
	}

	filteredPath := filterAndSortProcesses(sample, "cloud", sortDown, true)
	if len(filteredPath) != 1 || filteredPath[0].Name != "sync.exe" {
		t.Fatalf("expected path filter to match sync.exe, got %+v", filteredPath)
	}
}

func TestNewContentAndMiniContent(t *testing.T) {
	miniOpen := false
	deps := Deps{
		Monitor: networkmonitor.NewServiceWithReader(nil),
		OpenMini: func() bool {
			miniOpen = true
			return true
		},
		CloseMini: func() bool {
			miniOpen = false
			return true
		},
		MiniVisible: func() bool { return miniOpen },
	}

	content, refresh := NewContent(deps)
	if content == nil || refresh == nil {
		t.Fatal("NewContent returned nil content or refresh")
	}
	refresh()

	miniContent, miniRefresh := NewMiniContent(deps)
	if miniContent == nil || miniRefresh == nil {
		t.Fatal("NewMiniContent returned nil content or refresh")
	}
	miniRefresh()

	ctrl := newController(deps)
	ctrl.toggleMini()
	if !miniOpen || ctrl.miniBtnTextProp.Get() != "关闭迷你浮窗" {
		t.Fatalf("expected mini window open, open=%v label=%q", miniOpen, ctrl.miniBtnTextProp.Get())
	}
	ctrl.toggleMini()
	if miniOpen || ctrl.miniBtnTextProp.Get() != "打开迷你浮窗" {
		t.Fatalf("expected mini window closed, open=%v label=%q", miniOpen, ctrl.miniBtnTextProp.Get())
	}
	ctrl.stop()
	ctrl.stop() // idempotent
}
