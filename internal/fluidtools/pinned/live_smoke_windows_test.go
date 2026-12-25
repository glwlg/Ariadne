//go:build windows

package pinned

import (
	"os"
	"testing"
	"time"

	"fancun/internal/fluiduiapp"
	"fancun/internal/pinnedimage"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	fluidwin "github.com/wailsapp/wails/v3/pkg/fluidui/window"
)

func TestLiveSmokeTwoPins(t *testing.T) {
	if os.Getenv("FANCUN_PIN_SMOKE") != "1" {
		t.Skip("set FANCUN_PIN_SMOKE=1 to run live Windows smoke test")
	}

	app := application.New(application.Options{
		Name: "FancunPinSmoke",
		Windows: application.WindowsOptions{
			DisableQuitOnLastWindowClosed: true,
		},
	})

	app.Window.NewFluidUIWindow(application.FluidUIWindowOptions{
		Name:             "main",
		Title:            "main",
		Width:            320,
		Height:           200,
		Hidden:           true,
		Frameless:        true,
		BackgroundType:   application.BackgroundTypeTransparent,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		Content: fluidwin.Content(func() fluidui.Element {
			return fluidui.FlexColumn(fluidui.Text("hidden")).Fill()
		}, fluidwin.WithView(func(v *fluidwin.View) {
			v.ShowTheme(fluiduiapp.TransparentTheme())
		})),
	})

	dataURL1 := makeTestDataURL(t, 240, 160)
	dataURL2 := makeTestDataURL(t, 300, 180)
	svc := pinnedimage.NewService(nil, nil)

	openTracked := func(pin pinnedimage.PinnedImage) (*controller, application.Window) {
		metrics := detectMonitorMetrics(pin)
		ctrl := newControllerWithMetrics(Deps{Pinned: svc}, pin, metrics)
		content := fluidwin.Content(
			ctrl.buildTree,
			fluidwin.WithView(func(v *fluidwin.View) {
				v.ShowTheme(fluiduiapp.TransparentTheme())
				v.WindowChrome = &fluidwin.WindowChrome{
					Frameless: func() bool { return false },
					Drag:      func(x, y float64) bool { return false },
				}
				ctrl.attachView(v)
			}),
		)
		opts := windowOptionsWithMetrics(windowName(pin.ID), pin, metrics, ctrl.shadowEnabled, content)
		win := app.Window.NewFluidUIWindow(opts)
		ctrl.attachWindow(win)
		return ctrl, win
	}

	go func() {
		time.Sleep(500 * time.Millisecond)

		t.Log("1. open pin 1")
		c1, _ := openTracked(pinnedimage.PinnedImage{
			ID: "smoke-1", Source: "capture", Title: "smoke-1", DataURL: dataURL1,
			Width: 240, Height: 160, WindowW: 240, WindowH: 160,
			WindowX: 100, WindowY: 100, Positioned: true,
			PhysicalX: 150, PhysicalY: 150, PhysicalPositioned: true,
		})
		time.Sleep(400 * time.Millisecond)

		t.Log("2. pin 1 toggleShadow OFF")
		application.InvokeSync(func() { c1.toggleShadow() })
		time.Sleep(300 * time.Millisecond)

		t.Log("3. pin 1 zoom + opacity")
		application.InvokeSync(func() {
			c1.zoomByFactor(wheelZoomFactor, nil)
			c1.setOpacity(0.6)
		})
		time.Sleep(300 * time.Millisecond)

		t.Log("4. pin 1 toggleShadow ON")
		application.InvokeSync(func() { c1.toggleShadow() })
		time.Sleep(300 * time.Millisecond)

		t.Log("5. open pin 2 while pin 1 open")
		c2, _ := openTracked(pinnedimage.PinnedImage{
			ID: "smoke-2", Source: "capture", Title: "smoke-2", DataURL: dataURL2,
			Width: 300, Height: 180, WindowW: 300, WindowH: 180,
			WindowX: 400, WindowY: 100, Positioned: true,
			PhysicalX: 600, PhysicalY: 150, PhysicalPositioned: true,
		})
		time.Sleep(400 * time.Millisecond)

		t.Log("6. pin 2 toggleShadow OFF + close pin 1 via closePin")
		application.InvokeSync(func() { c2.toggleShadow() })
		time.Sleep(200 * time.Millisecond)
		application.InvokeAsync(func() { c1.closePin() })
		time.Sleep(400 * time.Millisecond)

		t.Log("7. close pin 2 via closePin")
		application.InvokeAsync(func() { c2.closePin() })
		time.Sleep(400 * time.Millisecond)

		t.Log("8. open pin 3 after both closed")
		c3, _ := openTracked(pinnedimage.PinnedImage{
			ID: "smoke-3", Source: "capture", Title: "smoke-3", DataURL: dataURL1,
			Width: 240, Height: 160, WindowW: 240, WindowH: 160,
			WindowX: 200, WindowY: 200, Positioned: true,
			PhysicalX: 300, PhysicalY: 300, PhysicalPositioned: true,
		})
		time.Sleep(400 * time.Millisecond)
		application.InvokeSync(func() { c3.toggleShadow() })
		time.Sleep(300 * time.Millisecond)
		application.InvokeAsync(func() { c3.closePin() })
		time.Sleep(300 * time.Millisecond)

		app.Quit()
	}()

	if err := app.Run(); err != nil {
		t.Fatalf("app.Run failed: %v", err)
	}
}
