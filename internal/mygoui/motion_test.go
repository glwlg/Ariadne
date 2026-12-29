package mygoui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestMotionWidgetsRenderHeadless(t *testing.T) {
	active := true
	tt := ui.NewTester(func(c *ui.Context) {
		Apply(c)
		tk := Tokens(c)
		ui.Column(c).Fill().Padding(12).Gap(8).Children(func() {
			ShimmerBar(c, "scan", active, tk.Primary)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				PulseDot(c, "live", tk.Success, active)
				AccentPill(c, tk.Primary, 18)
				KbdChip(c, "Ctrl+Enter", false)
				KbdChip(c, "Enter", true)
			})
			DualSparkline(
				c,
				"net",
				[]float64{1024, 4096, 65536, 131072, 32768},
				[]float64{512, 2048, 8192, 16384, 4096},
				tk.Primary,
				tk.Success,
			)
		})
	}, 640, 320)

	if !tt.HasText("Ctrl+Enter") || !tt.HasText("Enter") {
		t.Fatalf("expected KbdChip text rendered, got %q", tt.Texts())
	}
	tt.Advance(20 * time.Millisecond)
	tt.Frame()

	active = false
	tt.SetDark(true)
	tt.Frame()
}
