package mygoui

import (
	"testing"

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

func TestHeadlessMyGoLobeRenderAndToast(t *testing.T) {
	var toasts ToastQueue
	toasts.Info(nil, "测试浮窗提示")

	tt := ui.NewTester(func(c *ui.Context) {
		Apply(c)
		ui.Column(c).Fill().Children(func() {
			PageHeader(c, "标题", "副标题", nil)
			DividerH(c)
			ui.Row(c).Gap(8).Padding(12).Children(func() {
				StatCard(c, "项目数", "42")
				StatCard(c, "状态", "正常")
			})
			toasts.FlushAndRender(c)
		})
	}, 640, 400)

	if !tt.HasText("标题") || !tt.HasText("42") || !tt.HasText("测试浮窗提示") {
		t.Fatalf("expected rendered header, stat card, and toast; got texts %q", tt.Texts())
	}
}
