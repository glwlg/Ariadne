package mygoui

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestMotionWidgetsRenderHeadless(t *testing.T) {
	ui.TakeTurn(t)

	active := ui.NewSignal(true)
	down := ui.NewSignalFunc([]float64{1024, 4096, 65536, 131072, 32768}, nil)
	up := ui.NewSignalFunc([]float64{512, 2048, 8192, 16384, 4096}, nil)

	tt := ui.NewTester(func() {
		Apply()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(8)).Children(func() {
			ShimmerBar(active, s.Palette.Accent)
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				PulseDot(s.Palette.Success, active)
				Spinner(16, s.Palette.Accent)
				AccentPill(s.Palette.Accent, 18)
				KbdChip("Ctrl+Enter", false)
				KbdChip("Enter", true)
			})
			DualSparkline(down, up, s.Palette.Accent, s.Palette.Success)
		})
	}, 640, 320)
	t.Cleanup(tt.Close)

	if !tt.HasText("Ctrl+Enter") || !tt.HasText("Enter") {
		t.Fatalf("expected KbdChip text rendered, got %q", tt.Texts())
	}
	tt.Advance(40 * time.Millisecond)
	tt.Frame()

	active.Set(false)
	tt.SetDark(true)
	tt.Frame()
}
