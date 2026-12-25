package airplay

import (
	"strings"
	"testing"

	airplaysvc "fancun/internal/airplay"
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

func TestNewContentAndCopy(t *testing.T) {
	var copied string
	deps := Deps{
		AirPlay: airplaysvc.NewService(),
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	}
	content, refresh := NewContent(deps)
	if content == nil || refresh == nil {
		t.Fatal("NewContent returned nil content or refresh")
	}
	refresh()

	ctrl := newController(deps)
	ctrl.applyState(airplaysvc.Status{
		Ready:        true,
		Running:      true,
		ReceiverName: "Fancun · Test",
		PIN:          "4829",
		FrameRate:    60,
		Phase:        "waiting",
	}, "started uxplay\nlistening on port 7000")
	if ctrl.pinProp.Get() != "4829" || !ctrl.hasPinProp.Get() {
		t.Fatalf("expected pin 4829, got %q", ctrl.pinProp.Get())
	}
	ctrl.copyText(ctrl.pinProp.Get(), "配对码")
	if copied != "4829" {
		t.Fatalf("expected copied pin 4829, got %q", copied)
	}
	ctrl.stop()
	ctrl.stop()
}
