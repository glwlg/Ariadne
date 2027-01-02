package mygoui

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSingleLineTextAndFormatters(t *testing.T) {
	if got := SingleLineText("格式化结果:\n  \"qwe\": 123\r\n"); got != `格式化结果: "qwe": 123` {
		t.Fatalf("unexpected SingleLineText: %q", got)
	}
	if got := FormatBytes(1536); got != "1.5 KB" {
		t.Fatalf("unexpected FormatBytes: %q", got)
	}
	if got := FormatRate(2048); got != "2.0 KB/s" {
		t.Fatalf("unexpected FormatRate: %q", got)
	}
}

func TestHeadlessMyGo10RenderAndToast(t *testing.T) {
	ui.TakeTurn(t)

	var toasts ToastQueue
	toasts.Info(nil, "测试浮窗提示")

	tt := ui.NewTester(func() {
		Apply()
		toasts.Bind()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			PageHeader("标题", "副标题", nil)
			DividerH()
			ui.Row().Style(s.Gap(8), s.Padding(12)).Children(func() {
				StatCard("项目数", "42")
				StatCard("状态", "正常")
			})
			Button("确认", ButtonProps{Variant: BtnPrimary})
			Tag("已开启", TagSuccess)
		})
	}, 640, 400)
	t.Cleanup(tt.Close)
	tt.Frame()

	if !tt.HasText("标题") || !tt.HasText("42") || !tt.HasText("测试浮窗提示") || !tt.HasText("确认") {
		t.Fatalf("expected rendered header, stat card, button, and toast; got texts %q", tt.Texts())
	}
	if issues := tt.Untracked(); len(issues) > 0 {
		t.Fatalf("unexpected untracked reads: %v", issues)
	}
	if issues := tt.OwnedWrites(); len(issues) > 0 {
		t.Fatalf("unexpected owned writes: %v", issues)
	}
	if issues := tt.DisposedMemos(); len(issues) > 0 {
		t.Fatalf("unexpected disposed memos: %v", issues)
	}
}
