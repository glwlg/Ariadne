package imagepreview

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"

	xdraw "golang.org/x/image/draw"
)

const DefaultMaxSide = 512

func CreatePNGThumbnail(pngBytes []byte, maxSide int) ([]byte, int, int, bool, error) {
	if len(pngBytes) == 0 {
		return nil, 0, 0, false, fmt.Errorf("empty png")
	}
	src, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, 0, 0, false, err
	}
	return CreatePNGThumbnailFromImage(src, maxSide)
}

func CreatePNGThumbnailFromImage(src image.Image, maxSide int) ([]byte, int, int, bool, error) {
	if src == nil {
		return nil, 0, 0, false, fmt.Errorf("nil image")
	}
	if maxSide <= 0 {
		maxSide = DefaultMaxSide
	}
	bounds := src.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()
	if width <= 0 || height <= 0 {
		return nil, 0, 0, false, fmt.Errorf("invalid image size")
	}
	if width <= maxSide && height <= maxSide {
		return nil, 0, 0, false, nil
	}

	scale := float64(maxSide) / float64(max(width, height))
	thumbWidth := max(1, int(math.Round(float64(width)*scale)))
	thumbHeight := max(1, int(math.Round(float64(height)*scale)))
	dst := image.NewNRGBA(image.Rect(0, 0, thumbWidth, thumbHeight))

	xdraw.BiLinear.Scale(dst, dst.Bounds(), src, bounds, draw.Src, nil)

	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, 0, 0, false, err
	}
	return out.Bytes(), thumbWidth, thumbHeight, true, nil
}
