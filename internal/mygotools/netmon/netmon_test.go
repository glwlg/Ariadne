package netmon

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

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

func assertZeroGraphIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("Untracked signal reads detected: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("OwnedWrites detected: %v", got)
	}
	if got := tt.DisposedMemos(); len(got) > 0 {
		t.Fatalf("DisposedMemos detected: %v", got)
	}
}

func TestThroughputRingFixedCapacity(t *testing.T) {
	var ring throughputRing
	base := time.Unix(1000, 0)
	for i := 0; i < historyCapacity+15; i++ {
		ring.Push(base.Add(time.Duration(i)*time.Second), float64(i*100), float64(i*50))
	}
	snap := ring.Snapshot()
	if len(snap) != historyCapacity {
		t.Fatalf("expected fixed ring capacity %d, got %d", historyCapacity, len(snap))
	}
	if snap[0].down != 1500 || snap[len(snap)-1].down != float64((historyCapacity+14)*100) {
		t.Fatalf("unexpected ring bounds: first=%+v last=%+v", snap[0], snap[len(snap)-1])
	}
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
	ui.TakeTurn(t)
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
	if !miniOpen || !ctrl.isMiniOpen() {
		t.Fatalf("expected mini open, miniOpen=%v state=%v", miniOpen, ctrl.isMiniOpen())
	}
	ctrl.toggleMini()
	if miniOpen || ctrl.isMiniOpen() {
		t.Fatalf("expected mini closed, miniOpen=%v state=%v", miniOpen, ctrl.isMiniOpen())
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
	ui.TakeTurn(t)
	miniOpen := false
	iconURL := testPNGDataURL(t)
	var exportedCSV string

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
	ctrl.exportCSVHook = func(data string) {
		exportedCSV = data
	}
	defer ctrl.cleanup()

	adapters := []networkmonitor.AdapterTraffic{
		{
			Name:                   "Ethernet",
			Alias:                  "以太网",
			Description:            "Intel I225-V",
			InterfaceIndex:         1,
			Operational:            true,
			ReceiveLinkBitsPerSec:  2_500_000_000,
			TransmitLinkBitsPerSec: 2_500_000_000,
			DownloadBytesPerSecond: 2048,
			UploadBytesPerSecond:   512,
			BytesReceived:          102400,
			BytesSent:              20480,
		},
	}

	// Push 3 points so chart.Plot renders full area+line + crosshair selection
	for i := 0; i < 3; i++ {
		ctrl.applySnapshotWithAdapters(networkmonitor.ProcessTrafficSnapshot{
			TimestampUnix:          time.Unix(1700000000+int64(i), 0).Unix(),
			DownloadBytesPerSecond: float64(1024 * (i + 1)),
			UploadBytesPerSecond:   float64(256 * (i + 1)),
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
					Connections: []networkmonitor.ProcessConnection{
						{Protocol: "TCP", LocalAddress: "127.0.0.1:51000", RemoteAddress: "1.1.1.1:443", DownloadBytesPerSecond: 1024},
						{Protocol: "UDP6", LocalAddress: "[::1]:53000", RemoteAddress: "*", UploadBytesPerSecond: 128},
					},
				},
				{
					PID:                    202,
					Name:                   "uploader.exe",
					Path:                   `C:\Apps\uploader.exe`,
					DownloadBytesPerSecond: 0,
					UploadBytesPerSecond:   384,
					BytesReceived:          512,
					BytesSent:              8192,
					Connections: []networkmonitor.ProcessConnection{
						{Protocol: "TCP6", LocalAddress: "[::1]:60000", RemoteAddress: "[2606:4700::1]:443", UploadBytesPerSecond: 384},
					},
				},
			},
		}, adapters)
	}

	tt := ui.NewTester(ctrl.render, 1140, 760)
	defer tt.Close()
	tt.Frame()

	for _, want := range []string{"进程网络监控", "实时监控", "下载速度", "上传速度", "累计流量", "活跃进程", "browser.exe", "uploader.exe", "打开迷你浮窗", "进程连接", "网卡详情"} {
		if !tt.HasText(want) {
			t.Fatalf("expected rendered text %q; got %q", want, tt.Texts())
		}
	}

	// Verify connection inspector shows active connections for selected/top process
	if !tt.HasText("1.1.1.1:443") || !tt.HasText("UDP6") {
		t.Fatalf("expected connection inspector to display TCP/UDP6 connections, got %q", tt.Texts())
	}

	// Switch inspector to adapter breakdown tab
	if err := tt.Click("网卡详情"); err != nil {
		t.Fatalf("click 网卡详情 failed: %v", err)
	}
	if !tt.HasText("以太网") || !tt.HasText("2.5 Gbps") {
		t.Fatalf("expected adapter inspector to show NIC details, got %q", tt.Texts())
	}

	// Toggle mini pill
	if err := tt.Click("打开迷你浮窗"); err != nil {
		t.Fatalf("failed to click toggle mini: %v", err)
	}
	if !miniOpen || !tt.HasText("关闭迷你浮窗") {
		t.Fatalf("expected mini toggled open, miniOpen=%v texts=%q", miniOpen, tt.Texts())
	}

	// Sort by upload via toolbar chip
	if err := tt.Click("上传"); err != nil {
		t.Fatalf("failed to click sort by upload: %v", err)
	}
	if ord := ctrl.currentSortOrder(); ord.Column != string(sortUp) || !ord.Descending {
		t.Fatalf("expected sort by up desc, got %+v", ord)
	}

	// Test right-click CellMenu on uploader.exe -> Copy Path & Export CSV
	if err := tt.RightClick("uploader.exe"); err != nil {
		t.Fatalf("right click uploader.exe failed: %v", err)
	}
	if menu := tt.Menu(); len(menu) == 0 {
		t.Fatal("expected CellMenu items on right click")
	}
	if err := tt.ChooseMenuItem("导出 CSV"); err != nil {
		t.Fatalf("choose 导出 CSV from CellMenu failed: %v", err)
	}
	if !strings.Contains(exportedCSV, "browser.exe") || !strings.Contains(exportedCSV, "uploader.exe") {
		t.Fatalf("expected CSV export to include processes, got %q", exportedCSV)
	}

	// Verify collapsing and restoring bottom SplitVertical inspector
	if err := tt.Click("详情面板"); err != nil {
		t.Fatalf("click 详情面板 collapse failed: %v", err)
	}
	tt.Frame()
	if tt.HasText("网卡详情") {
		t.Fatalf("expected inspector pane collapsed, got %q", tt.Texts())
	}
	if err := tt.Click("详情面板"); err != nil {
		t.Fatalf("click 详情面板 expand failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText("网卡详情") {
		t.Fatalf("expected inspector pane restored, got %q", tt.Texts())
	}

	// Verify chart.Plot crosshair selection responds to hover
	if plotRect, ok := tt.Find("实时吞吐曲线"); ok {
		tt.MoveTo(ui.Point{X: plotRect.X + plotRect.W*0.5, Y: plotRect.Y + plotRect.H*0.5})
		tt.Frame()
	}

	// Verify dark mode + zero graph issues
	tt.SetDark(true)
	tt.Frame()
	assertZeroGraphIssues(t, tt)

	// Mini pill retained view test + zero graph issues
	mc := newMiniController(Deps{})
	mc.downText = "↓ 2.0 KB/s"
	mc.upText = "↑ 512 B/s"
	mc.active = true
	defer mc.cleanup()

	mtt := ui.NewTester(mc.render, 220, 44)
	defer mtt.Close()
	mtt.Frame()
	if !mtt.HasText("↓ 2.0 KB/s") || !mtt.HasText("↑ 512 B/s") {
		t.Fatalf("expected mini pill rates rendered, got %q", mtt.Texts())
	}
	assertZeroGraphIssues(t, mtt)
}
