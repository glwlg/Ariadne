package netmon

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"testing"

	"fancun/internal/networkmonitor"

	"github.com/egoist/mygo/ui"
)

func testPNGDataURL(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 50, G: 120, B: 220, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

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

func TestNewViewMiniViewAndCleanup(t *testing.T) {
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

	content, bindWindow, refresh, cleanup := NewView(deps)
	if content == nil || bindWindow == nil || refresh == nil || cleanup == nil {
		t.Fatal("NewView returned nil callback or content")
	}
	bindWindow(nil)
	refresh()
	cleanup()
	cleanup() // idempotent

	miniContent, miniBind, miniRefresh, miniCleanup := NewMiniView(deps)
	if miniContent == nil || miniBind == nil || miniRefresh == nil || miniCleanup == nil {
		t.Fatal("NewMiniView returned nil callback or content")
	}
	miniBind(nil)
	miniRefresh()
	miniCleanup()
	miniCleanup() // idempotent

	ctrl := newController(deps)
	iconURL := testPNGDataURL(t)
	bmp := ctrl.resolveIcon(processRow{PID: 42, Name: "app.exe", IconURL: iconURL})
	if bmp == nil {
		t.Fatal("expected resolveIcon to decode PNG data URL")
	}
	if _, ok := ctrl.icons.Get(iconURL); !ok {
		t.Fatal("expected decoded icon cached in BitmapCache")
	}

	ctrl.toggleMini()
	if !miniOpen || !ctrl.miniOpen {
		t.Fatalf("expected mini open, miniOpen=%v ctrl.miniOpen=%v", miniOpen, ctrl.miniOpen)
	}
	ctrl.toggleMini()
	if miniOpen || ctrl.miniOpen {
		t.Fatalf("expected mini closed, miniOpen=%v ctrl.miniOpen=%v", miniOpen, ctrl.miniOpen)
	}

	ctrl.cleanup()
	if _, ok := ctrl.icons.Get(iconURL); ok {
		t.Fatal("expected cleanup to clear BitmapCache")
	}
	select {
	case <-ctrl.stopCh:
	default:
		t.Fatal("expected cleanup to close stopCh")
	}
}

func TestHeadlessNetmonAndMiniRender(t *testing.T) {
	miniOpen := false
	iconURL := testPNGDataURL(t)
	ctrl := newController(Deps{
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
	})
	defer ctrl.cleanup()

	ctrl.applySnapshot(networkmonitor.ProcessTrafficSnapshot{
		DownloadBytesPerSecond: 2048,
		UploadBytesPerSecond:   512,
		ProcessCount:           2,
		ConnectionCount:        3,
		Processes: []networkmonitor.ProcessTraffic{
			{
				PID:                    101,
				Name:                   "browser.exe",
				Path:                   `C:\Apps\browser.exe`,
				IconURL:                iconURL,
				DownloadBytesPerSecond: 2048,
				UploadBytesPerSecond:   128,
				BytesReceived:          10240,
				BytesSent:              2048,
				Connections:            make([]networkmonitor.ProcessConnection, 2),
			},
			{
				PID:                    202,
				Name:                   "uploader.exe",
				Path:                   `C:\Apps\uploader.exe`,
				DownloadBytesPerSecond: 0,
				UploadBytesPerSecond:   384,
				BytesReceived:          512,
				BytesSent:              8192,
				Connections:            make([]networkmonitor.ProcessConnection, 1),
			},
		},
	})

	tt := ui.NewTester(ctrl.render, 1080, 720)
	for _, want := range []string{"进程网络监控", "实时监控", "下载速度", "上传速度", "累计流量", "活跃进程", "browser.exe", "uploader.exe", "打开迷你浮窗"} {
		if !tt.HasText(want) {
			t.Fatalf("expected rendered text %q; got %q", want, tt.Texts())
		}
	}

	if err := tt.Click("打开迷你浮窗"); err != nil {
		t.Fatalf("failed to click toggle mini: %v", err)
	}
	if !miniOpen || !tt.HasText("关闭迷你浮窗") {
		t.Fatalf("expected mini toggled open, miniOpen=%v texts=%q", miniOpen, tt.Texts())
	}

	if err := tt.Click("上传"); err != nil {
		t.Fatalf("failed to click sort by upload: %v", err)
	}
	if ctrl.sortBy != sortUp || len(ctrl.filtered) != 2 || ctrl.filtered[0].Name != "uploader.exe" {
		t.Fatalf("expected uploader.exe first after upload sort, got sortBy=%s filtered=%+v", ctrl.sortBy, ctrl.filtered)
	}

	mc := &miniController{
		stopCh:   make(chan struct{}),
		downText: "↓ 2.0 KB/s",
		upText:   "↑ 512 B/s",
	}
	defer mc.cleanup()
	mtt := ui.NewTester(mc.render, 220, 44)
	if !mtt.HasText("↓ 2.0 KB/s") || !mtt.HasText("↑ 512 B/s") {
		t.Fatalf("expected mini pill rates rendered, got %q", mtt.Texts())
	}
}
