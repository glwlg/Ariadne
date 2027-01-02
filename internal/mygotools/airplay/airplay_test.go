package airplay

import (
	"strings"
	"testing"

	airplaysvc "fancun/internal/airplay"

	"github.com/egoist/mygo/ui"
)

func TestDescribeStatusAndFormatting(t *testing.T) {
	unsupported := airplaysvc.Status{Ready: false, UnsupportedPlatform: true, FrameRate: 30}
	h, _ := describeStatus(unsupported)
	if !strings.Contains(h, "当前仅支持 Windows") {
		t.Fatalf("unexpected unsupported heading: %q", h)
	}

	stopped := airplaysvc.Status{Ready: true, Running: false, FrameRate: 30}
	h, _ = describeStatus(stopped)
	if h != "将 iPhone 画面带到电脑" {
		t.Fatalf("unexpected stopped heading: %q", h)
	}
	if got := formatRuntimeInfo(stopped); got != "30 fps · 未运行" {
		t.Fatalf("unexpected runtime info: %q", got)
	}

	mirroring := airplaysvc.Status{
		Ready:      true,
		Running:    true,
		Phase:      "mirroring",
		ClientName: "Lu's iPhone",
		Width:      1170,
		Height:     2532,
		FrameRate:  60,
		ProcessID:  4321,
		Control: airplaysvc.ControlStatus{
			Phase:            "direct",
			Running:          true,
			Advertising:      true,
			ConnectedDevices: 1,
			TargetName:       "Lu's iPhone",
		},
	}
	h, _ = describeStatus(mirroring)
	if h != "Lu's iPhone" {
		t.Fatalf("unexpected mirroring heading: %q", h)
	}
	if got := formatStreamInfo(mirroring); !strings.Contains(got, "1170 × 2532") {
		t.Fatalf("expected resolution in stream info, got %q", got)
	}
	if got := formatRuntimeInfo(mirroring); got != "60 fps · PID 4321" {
		t.Fatalf("unexpected running runtime info: %q", got)
	}
	if got := controlPhaseLabel(mirroring); got != "可直接操作投屏画面" {
		t.Fatalf("unexpected control label: %q", got)
	}
	if got := controlDetailText(mirroring.Control); !strings.Contains(got, "广播中") || !strings.Contains(got, "Lu's iPhone") {
		t.Fatalf("unexpected control detail: %q", got)
	}
}

func TestSplitLogEntries(t *testing.T) {
	if got := splitLogEntries("   \n\t "); len(got) != 0 {
		t.Fatalf("expected empty entries, got %d", len(got))
	}
	entries := splitLogEntries("line one\r\n\r\nline two\n")
	if len(entries) != 2 || entries[0].Line != 1 || entries[1].Text != "line two" {
		t.Fatalf("unexpected log entries: %+v", entries)
	}
}

func TestNewViewCopyAndCleanup(t *testing.T) {
	ui.TakeTurn(t)
	var copied string
	deps := Deps{
		AirPlay: airplaysvc.NewService(),
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	}

	content, bindWindow, refresh, cleanup := NewView(deps)
	if content == nil || bindWindow == nil || refresh == nil || cleanup == nil {
		t.Fatal("NewView returned nil callback or content")
	}
	bindWindow(nil)
	refresh()
	cleanup()
	cleanup() // idempotent

	ctrl := newController(deps)
	ctrl.applyState(airplaysvc.Status{
		Ready:        true,
		Running:      true,
		ReceiverName: "Fancun · Test",
		PIN:          "4829",
		FrameRate:    60,
		Phase:        "waiting",
	}, "started uxplay\nlistening on port 7000")

	if ctrl.status.PIN != "4829" || len(ctrl.logEntries) != 2 || !strings.Contains(ctrl.logBuf.String(), "listening on port 7000") {
		t.Fatalf("expected pin 4829 and synced editor log buffer, got pin=%q entries=%d buf=%q", ctrl.status.PIN, len(ctrl.logEntries), ctrl.logBuf.String())
	}
	ctrl.copyText(ctrl.status.PIN, "配对码")
	if copied != "4829" {
		t.Fatalf("expected copied pin 4829, got %q", copied)
	}

	ctrl.cleanup()
	select {
	case <-ctrl.stopCh:
	default:
		t.Fatal("expected cleanup to close stopCh")
	}
}

func TestHeadlessAirPlayRenderInteractionsAndZeroLeaks(t *testing.T) {
	ui.TakeTurn(t)
	var copied string
	ctrl := newController(Deps{
		AirPlay: airplaysvc.NewService(),
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	})
	defer ctrl.cleanup()

	ctrl.applyState(airplaysvc.Status{
		Ready:        true,
		ControlReady: true,
		Running:      true,
		ReceiverName: "Fancun · Studio",
		PIN:          "7391",
		FrameRate:    60,
		ProcessID:    8801,
		Phase:        "waiting",
		LogPath:      `C:\Users\Demo\AppData\Roaming\Fancun\airplay\uxplay.log`,
		Control: airplaysvc.ControlStatus{
			Phase:            "waiting",
			Running:          true,
			Advertising:      true,
			ConnectedDevices: 1,
			TargetName:       "Demo iPhone",
			LastError:        "蓝牙配对超时，请重试",
		},
	}, "uxplay started\nlistening on 7000")

	tt := ui.NewTester(ctrl.render, 1080, 820)
	t.Cleanup(tt.Close)
	tt.Frame()

	for _, want := range []string{
		"iPhone 投屏",
		"停止接收",
		"刷新状态",
		"复制诊断",
		"Fancun · Studio",
		"7391",
		"允许局域网投屏",
		"连接步骤指引",
		"接收运行日志",
		"iPhone 蓝牙反控 (BLE HID)",
		"蓝牙配对超时，请重试",
		"打开手机控制设置",
		"接收器名称",
		"保存名称",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected rendered text %q; got %q", want, tt.Texts())
		}
	}
	if !strings.Contains(ctrl.logBuf.String(), "uxplay started") || !ctrl.logEdState.ReadOnly {
		t.Fatalf("expected read-only editor log buffer to contain logs, got %q", ctrl.logBuf.String())
	}

	if err := tt.Click("复制配对码"); err != nil {
		t.Fatalf("failed to click copy pin: %v", err)
	}
	tt.Frame()
	if copied != "7391" {
		t.Fatalf("expected copied PIN 7391, got %q", copied)
	}

	if err := tt.Click("收起日志"); err != nil {
		t.Fatalf("failed to click collapse logs: %v", err)
	}
	tt.Frame()
	if ctrl.logsExpandedSig.Peek() {
		t.Fatal("expected logs collapsed")
	}

	if err := tt.Click("展开日志"); err != nil {
		t.Fatalf("failed to click expand logs: %v", err)
	}
	tt.Frame()
	if !ctrl.logsExpandedSig.Peek() {
		t.Fatal("expected logs re-expanded")
	}

	// Verify transitioning to mirroring and stopped updates cleanly (auto-pausing RippleSpinner)
	ctrl.applyState(airplaysvc.Status{
		Ready:        true,
		ControlReady: true,
		Running:      true,
		ReceiverName: "Fancun · Studio",
		PIN:          "7391",
		FrameRate:    60,
		ProcessID:    8801,
		Phase:        "mirroring",
		ClientName:   "Demo iPhone",
		Width:        1170,
		Height:       2532,
	}, "uxplay started\nlistening on 7000\nmirroring active")
	tt.Frame()
	if !tt.HasText("正在投屏") || !tt.HasText("1170 × 2532") {
		t.Fatalf("expected mirroring status update, got texts: %q", tt.Texts())
	}

	// Verify non-Windows unsupported platform messaging
	ctrl.applyState(airplaysvc.Status{
		Ready:               false,
		UnsupportedPlatform: true,
		ReceiverName:        "Fancun · Linux",
		Phase:               "stopped",
		FrameRate:           30,
	}, "")
	tt.Frame()
	if !tt.HasText("当前仅支持 Windows 端 AirPlay 接收") {
		t.Fatalf("expected clear non-Windows platform message, got texts: %q", tt.Texts())
	}

	if issues := tt.Untracked(); len(issues) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", issues)
	}
	if issues := tt.OwnedWrites(); len(issues) > 0 {
		t.Fatalf("unexpected owned signal writes: %v", issues)
	}
	if issues := tt.DisposedMemos(); len(issues) > 0 {
		t.Fatalf("unexpected disposed memos: %v", issues)
	}
}
