//go:build !windows

package capturehistory

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/screencapture"
)

type ScreenBounds struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

const crossPlatformCaptureTimeout = 10 * time.Second

func captureScreenPNG() ([]byte, int, int, error) {
	data, bounds, err := CaptureScreenPNG()
	if err != nil {
		return nil, 0, 0, err
	}
	return data, bounds.Width, bounds.Height, nil
}

func CaptureScreenPNG() ([]byte, ScreenBounds, error) {
	return captureSourcePNG(screencapture.Source{}, png.BestCompression)
}

func CaptureScreenPNGFast() ([]byte, ScreenBounds, error) {
	return captureSourcePNG(screencapture.Source{}, png.BestSpeed)
}

func CaptureRegionPNG(x int, y int, width int, height int) ([]byte, int, int, error) {
	return captureRegionPNGWithCompression(x, y, width, height, png.BestCompression)
}

func CaptureRegionPNGFast(x int, y int, width int, height int) ([]byte, int, int, error) {
	return captureRegionPNGWithCompression(x, y, width, height, png.BestSpeed)
}

func captureSourcePNG(src screencapture.Source, compression png.CompressionLevel) ([]byte, ScreenBounds, error) {
	ctx, cancel := context.WithTimeout(context.Background(), crossPlatformCaptureTimeout)
	defer cancel()
	img, err := screencapture.Capture(ctx, src, screencapture.Options{})
	if err != nil {
		return nil, ScreenBounds{}, err
	}
	if img == nil || img.Bounds().Empty() {
		return nil, ScreenBounds{}, fmt.Errorf("屏幕捕获返回空图像")
	}
	data, err := encodeCapturedRGBA(img, compression)
	if err != nil {
		return nil, ScreenBounds{}, err
	}
	b := img.Bounds()
	return data, ScreenBounds{X: b.Min.X, Y: b.Min.Y, Width: b.Dx(), Height: b.Dy()}, nil
}

func captureRegionPNGWithCompression(x int, y int, width int, height int, compression png.CompressionLevel) ([]byte, int, int, error) {
	if width <= 0 || height <= 0 {
		return nil, 0, 0, fmt.Errorf("截图区域尺寸无效")
	}
	ctx, cancel := context.WithTimeout(context.Background(), crossPlatformCaptureTimeout)
	defer cancel()
	img, err := screencapture.Capture(ctx, screencapture.Source{}, screencapture.Options{})
	if err != nil {
		return nil, 0, 0, err
	}
	if img == nil || img.Bounds().Empty() {
		return nil, 0, 0, fmt.Errorf("屏幕捕获返回空图像")
	}
	b := img.Bounds()
	region := image.Rect(x, y, x+width, y+height).Intersect(b)
	if region.Empty() {
		return nil, 0, 0, fmt.Errorf("截图区域不在屏幕范围内")
	}
	cropped := image.NewRGBA(image.Rect(0, 0, region.Dx(), region.Dy()))
	draw.Draw(cropped, cropped.Bounds(), img, region.Min, draw.Src)
	data, err := encodeCapturedRGBA(cropped, compression)
	if err != nil {
		return nil, 0, 0, err
	}
	return data, region.Dx(), region.Dy(), nil
}

func captureScreenPNGs(options CaptureOptions) ([]capturedScreen, error) {
	options = normalizeCaptureOptions(options)
	ctx, cancel := context.WithTimeout(context.Background(), crossPlatformCaptureTimeout)
	defer cancel()

	switch {
	case options.CaptureScope == "active_window":
		if wins, err := screencapture.Windows(ctx); err == nil && len(wins) > 0 {
			win := wins[0]
			img, capErr := screencapture.Capture(ctx, win.Source(), screencapture.Options{})
			if capErr == nil && img != nil && !img.Bounds().Empty() {
				data, encErr := encodeCapturedRGBA(img, png.BestCompression)
				if encErr != nil {
					return nil, encErr
				}
				bound := ScreenBounds{X: win.Bounds.X, Y: win.Bounds.Y, Width: img.Bounds().Dx(), Height: img.Bounds().Dy()}
				return []capturedScreen{{
					Data:    data,
					Width:   bound.Width,
					Height:  bound.Height,
					Bounds:  bound,
					Actions: captureActionTags(options, 0, 1),
					Tags:    captureMetadataTags(options, bound, 0, 1),
				}}, nil
			}
		}
		data, bound, err := captureSourcePNG(screencapture.Source{}, png.BestCompression)
		if err != nil {
			return nil, err
		}
		return []capturedScreen{{
			Data:    data,
			Width:   bound.Width,
			Height:  bound.Height,
			Bounds:  bound,
			Actions: captureActionTags(options, 0, 1),
			Tags:    captureMetadataTags(options, bound, 0, 1),
		}}, nil

	case options.MultiMonitor == "per_monitor" && mygo.App.IsReady():
		displays := mygo.Screen.Displays()
		if len(displays) > 0 {
			captures := make([]capturedScreen, 0, len(displays))
			for idx, d := range displays {
				img, err := screencapture.Capture(ctx, screencapture.DisplaySource(d.ID), screencapture.Options{})
				if err != nil {
					return nil, err
				}
				if img == nil || img.Bounds().Empty() {
					continue
				}
				data, err := encodeCapturedRGBA(img, png.BestCompression)
				if err != nil {
					return nil, err
				}
				bound := displayPhysicalBounds(d)
				bound.Width = img.Bounds().Dx()
				bound.Height = img.Bounds().Dy()
				captures = append(captures, capturedScreen{
					Data:    data,
					Width:   bound.Width,
					Height:  bound.Height,
					Bounds:  bound,
					Actions: captureActionTags(options, idx, len(displays)),
					Tags:    captureMetadataTags(options, bound, idx, len(displays)),
				})
			}
			if len(captures) > 0 {
				return captures, nil
			}
		}
	}

	var src screencapture.Source
	if (options.CaptureScope == "primary_screen" || options.MultiMonitor == "primary_only") && mygo.App.IsReady() {
		if primary := mygo.Screen.PrimaryDisplay(); primary.ID != 0 {
			src = screencapture.DisplaySource(primary.ID)
		}
	}
	data, bound, err := captureSourcePNG(src, png.BestCompression)
	if err != nil {
		return nil, err
	}
	return []capturedScreen{{
		Data:    data,
		Width:   bound.Width,
		Height:  bound.Height,
		Bounds:  bound,
		Actions: captureActionTags(options, 0, 1),
		Tags:    captureMetadataTags(options, bound, 0, 1),
	}}, nil
}

func encodeCapturedRGBA(img *image.RGBA, compression png.CompressionLevel) ([]byte, error) {
	if img == nil {
		return nil, fmt.Errorf("空图像")
	}
	// Ensure opaque alpha on screen captures.
	outImg := image.NewRGBA(image.Rect(0, 0, img.Bounds().Dx(), img.Bounds().Dy()))
	draw.Draw(outImg, outImg.Bounds(), img, img.Bounds().Min, draw.Src)
	for i := 3; i < len(outImg.Pix); i += 4 {
		outImg.Pix[i] = 255
	}
	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: compression}
	if err := enc.Encode(&out, outImg); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func displayPhysicalBounds(d mygo.Display) ScreenBounds {
	scale := d.ScaleFactor
	if scale <= 0 {
		scale = 1
	}
	return ScreenBounds{
		X:      int(math.Round(float64(d.Bounds.X) * scale)),
		Y:      int(math.Round(float64(d.Bounds.Y) * scale)),
		Width:  int(math.Round(float64(d.Bounds.Width) * scale)),
		Height: int(math.Round(float64(d.Bounds.Height) * scale)),
	}
}

func VirtualScreenBounds() ScreenBounds {
	bounds := monitorBounds()
	if len(bounds) == 0 {
		return ScreenBounds{}
	}
	minX, minY := bounds[0].X, bounds[0].Y
	maxX, maxY := bounds[0].X+bounds[0].Width, bounds[0].Y+bounds[0].Height
	for _, b := range bounds[1:] {
		if b.X < minX {
			minX = b.X
		}
		if b.Y < minY {
			minY = b.Y
		}
		if b.X+b.Width > maxX {
			maxX = b.X + b.Width
		}
		if b.Y+b.Height > maxY {
			maxY = b.Y + b.Height
		}
	}
	return ScreenBounds{X: minX, Y: minY, Width: maxX - minX, Height: maxY - minY}
}

func MonitorBounds() []ScreenBounds {
	return monitorBounds()
}

func primaryScreenBounds() ScreenBounds {
	if !mygo.App.IsReady() {
		return ScreenBounds{}
	}
	return displayPhysicalBounds(mygo.Screen.PrimaryDisplay())
}

func activeWindowBounds() (ScreenBounds, error) {
	ctx, cancel := context.WithTimeout(context.Background(), crossPlatformCaptureTimeout)
	defer cancel()
	wins, err := screencapture.Windows(ctx)
	if err != nil {
		return ScreenBounds{}, err
	}
	if len(wins) == 0 {
		return ScreenBounds{}, fmt.Errorf("未找到可捕获的前台窗口")
	}
	b := wins[0].Bounds
	if b.Width <= 0 || b.Height <= 0 {
		return ScreenBounds{}, fmt.Errorf("前台窗口尺寸无效")
	}
	return ScreenBounds{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}, nil
}

func monitorBounds() []ScreenBounds {
	if !mygo.App.IsReady() {
		return nil
	}
	displays := mygo.Screen.Displays()
	if len(displays) == 0 {
		return nil
	}
	out := make([]ScreenBounds, 0, len(displays))
	for _, d := range displays {
		b := displayPhysicalBounds(d)
		if b.Width > 0 && b.Height > 0 {
			out = append(out, b)
		}
	}
	return out
}

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}
