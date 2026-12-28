package airplay

import (
	"strings"
	"testing"

	airplaysvc "fancun/internal/airplay"

	"github.com/egoist/mygo/ui"
)

func TestDescribeStatusAndFormatting(t *testing.T) {
	stopped := airplaysvc.Status{Ready: true, Running: false, FrameRate: 30}
	h, _ := describeStatus(stopped)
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

	if ctrl.status.PIN != "4829" || len(ctrl.logEntries) != 2 {
		t.Fatalf("expected pin 4829 and 2 log entries, got pin=%q entries=%d", ctrl.status.PIN, len(ctrl.logEntries))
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

func TestHeadlessAirPlayRenderAndInteractions(t *testing.T) {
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
		"uxplay started",
		"iPhone 蓝牙反控 (BLE HID)",
		"蓝牙配对超时，请重试",
		"打开手机控制设置",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected rendered text %q; got %q", want, tt.Texts())
		}
	}

	if err := tt.Click("复制配对码"); err != nil {
		t.Fatalf("failed to click copy pin: %v", err)
	}
	if copied != "7391" {
		t.Fatalf("expected copied PIN 7391, got %q", copied)
	}

	if err := tt.Click("收起日志"); err != nil {
		t.Fatalf("failed to click collapse logs: %v", err)
	}
	if ctrl.logsExpanded || tt.HasText("uxplay started") {
		t.Fatalf("expected logs collapsed, expanded=%v texts=%q", ctrl.logsExpanded, tt.Texts())
	}

	if err := tt.Click("展开日志"); err != nil {
		t.Fatalf("failed to click expand logs: %v", err)
	}
	if !ctrl.logsExpanded || !tt.HasText("uxplay started") {
		t.Fatalf("expected logs re-expanded, expanded=%v", ctrl.logsExpanded)
	}
}
