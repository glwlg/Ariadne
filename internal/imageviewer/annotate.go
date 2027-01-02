package imageviewer

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

// AnnotationTool identifies the active annotation primitive.
type AnnotationTool uint8

const (
	ToolNone AnnotationTool = iota
	ToolRect
	ToolCircle
	ToolArrow
	ToolMosaic
	ToolBlur
)

// Label returns the user-facing Chinese label for the tool.
func (t AnnotationTool) Label() string {
	switch t {
	case ToolRect:
		return "矩形"
	case ToolCircle:
		return "椭圆"
	case ToolArrow:
		return "箭头"
	case ToolMosaic:
		return "马赛克"
	case ToolBlur:
		return "模糊"
	default:
		return "浏览"
	}
}

// PaletteColors are the built-in crisp annotation stroke colors.
var PaletteColors = []color.RGBA{
	{R: 0xFF, G: 0x3B, B: 0x30, A: 0xFF}, // Red #FF3B30
	{R: 0xFF, G: 0x95, B: 0x00, A: 0xFF}, // Orange #FF9500
	{R: 0xFF, G: 0xCC, B: 0x00, A: 0xFF}, // Yellow #FFCC00
	{R: 0x34, G: 0xC7, B: 0x59, A: 0xFF}, // Green #34C759
	{R: 0x00, G: 0x7A, B: 0xFF, A: 0xFF}, // Blue #007AFF
	{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}, // White #FFFFFF
}

// StrokeWidthPresets are the default stroke thickness choices in pixels.
var StrokeWidthPresets = []float32{2, 4, 6}

// DefaultMosaicBlock is the default privacy mosaic block size in source pixels.
const DefaultMosaicBlock = 14

// Annotation represents a single vector or mosaic markup in original image pixel coordinates.
type Annotation struct {
	Tool        AnnotationTool
	X0, Y0      float32
	X1, Y1      float32
	Color       color.RGBA
	StrokeWidth float32
	MosaicBlock int
}

// IsDegenerate reports whether the annotation is too small to commit.
func (a Annotation) IsDegenerate() bool {
	dx := math.Abs(float64(a.X1 - a.X0))
	dy := math.Abs(float64(a.Y1 - a.Y0))
	return dx < 2 && dy < 2
}

// NormalizedRect returns (minX, minY, maxX, maxY).
func (a Annotation) NormalizedRect() (float32, float32, float32, float32) {
	x0, x1 := a.X0, a.X1
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	y0, y1 := a.Y0, a.Y1
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	return x0, y0, x1, y1
}

// AnnotationStack holds an ordered list of annotations with Undo, Redo, and Clear support.
type AnnotationStack struct {
	Items []Annotation
	redo  []Annotation
}

// Add appends a valid annotation to the stack and clears any redo history.
func (s *AnnotationStack) Add(a Annotation) {
	if a.Tool == ToolNone || a.IsDegenerate() {
		return
	}
	if a.StrokeWidth <= 0 {
		a.StrokeWidth = 4
	}
	if a.MosaicBlock <= 0 {
		a.MosaicBlock = DefaultMosaicBlock
	}
	if a.Color.A == 0 {
		a.Color = PaletteColors[0]
	}
	s.Items = append(s.Items, a)
	s.redo = s.redo[:0]
}

// Undo removes the most recent annotation and pushes it onto the redo stack.
func (s *AnnotationStack) Undo() bool {
	if len(s.Items) == 0 {
		return false
	}
	last := s.Items[len(s.Items)-1]
	s.Items = s.Items[:len(s.Items)-1]
	s.redo = append(s.redo, last)
	return true
}

// Redo re-applies the most recently undone annotation.
func (s *AnnotationStack) Redo() bool {
	if len(s.redo) == 0 {
		return false
	}
	last := s.redo[len(s.redo)-1]
	s.redo = s.redo[:len(s.redo)-1]
	s.Items = append(s.Items, last)
	return true
}

// CanRedo reports whether there is at least one undone annotation available to redo.
func (s *AnnotationStack) CanRedo() bool {
	return len(s.redo) > 0
}

// RedoLen returns the number of annotations on the redo stack.
func (s *AnnotationStack) RedoLen() int {
	return len(s.redo)
}

// Clear removes all annotations and resets redo history.
func (s *AnnotationStack) Clear() {
	s.Items = s.Items[:0]
	s.redo = s.redo[:0]
}

// Len returns the number of annotations.
func (s *AnnotationStack) Len() int {
	return len(s.Items)
}

// Clone returns a shallow copy of the annotation slice.
func (s *AnnotationStack) Clone() []Annotation {
	if len(s.Items) == 0 {
		return nil
	}
	out := make([]Annotation, len(s.Items))
	copy(out, s.Items)
	return out
}

// RenderAnnotated composites all annotations onto a full-resolution copy of base.
func RenderAnnotated(base image.Image, anns []Annotation) *image.RGBA {
	dst := ToRGBA(base)
	for _, a := range anns {
		if a.Tool == ToolNone || a.IsDegenerate() {
			continue
		}
		sw := float64(a.StrokeWidth)
		if sw <= 0 {
			sw = 4
		}
		col := a.Color
		if col.A == 0 {
			col = PaletteColors[0]
		}
		switch a.Tool {
		case ToolMosaic:
			applyMosaic(dst, a)
		case ToolBlur:
			applyBlur(dst, a)
		case ToolRect:
			drawRoundedRectOutline(dst, a, sw, col)
		case ToolCircle:
			drawEllipseOutline(dst, a, sw, col)
		case ToolArrow:
			drawArrow(dst, a, sw, col)
		}
	}
	return dst
}

// TransformImage applies 90-degree clockwise rotation (0, 90, 180, 270) and optional horizontal/vertical flip.
func TransformImage(base image.Image, rotateDeg int, flipH, flipV bool) *image.RGBA {
	src := ToRGBA(base)
	deg := ((rotateDeg % 360) + 360) % 360
	if deg == 0 && !flipH && !flipV {
		return src
	}

	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	// First apply flips in source space
	if flipH || flipV {
		flipped := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			sy := y
			if flipV {
				sy = h - 1 - y
			}
			for x := 0; x < w; x++ {
				sx := x
				if flipH {
					sx = w - 1 - x
				}
				copy(flipped.Pix[y*flipped.Stride+x*4:y*flipped.Stride+x*4+4], src.Pix[sy*src.Stride+sx*4:])
			}
		}
		src = flipped
	}

	switch deg {
	case 90:
		dst := image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dx, dy := h-1-y, x
				copy(dst.Pix[dy*dst.Stride+dx*4:dy*dst.Stride+dx*4+4], src.Pix[y*src.Stride+x*4:])
			}
		}
		return dst
	case 180:
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dx, dy := w-1-x, h-1-y
				copy(dst.Pix[dy*dst.Stride+dx*4:dy*dst.Stride+dx*4+4], src.Pix[y*src.Stride+x*4:])
			}
		}
		return dst
	case 270:
		dst := image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dx, dy := y, w-1-x
				copy(dst.Pix[dy*dst.Stride+dx*4:dy*dst.Stride+dx*4+4], src.Pix[y*src.Stride+x*4:])
			}
		}
		return dst
	default:
		return src
	}
}

func applyMosaic(dst *image.RGBA, a Annotation) {
	b := dst.Bounds()
	fx0, fy0, fx1, fy1 := a.NormalizedRect()
	x0 := clampInt(int(math.Floor(float64(fx0))), b.Min.X, b.Max.X)
	y0 := clampInt(int(math.Floor(float64(fy0))), b.Min.Y, b.Max.Y)
	x1 := clampInt(int(math.Ceil(float64(fx1))), b.Min.X, b.Max.X)
	y1 := clampInt(int(math.Ceil(float64(fy1))), b.Min.Y, b.Max.Y)
	if x1 <= x0 || y1 <= y0 {
		return
	}
	block := a.MosaicBlock
	if block < 4 {
		block = DefaultMosaicBlock
	}

	for by := y0; by < y1; by += block {
		byEnd := min(by+block, y1)
		for bx := x0; bx < x1; bx += block {
			bxEnd := min(bx+block, x1)
			var sr, sg, sb, sa uint64
			var cnt uint64
			for y := by; y < byEnd; y++ {
				row := dst.Pix[y*dst.Stride:]
				for x := bx; x < bxEnd; x++ {
					o := x * 4
					sr += uint64(row[o])
					sg += uint64(row[o+1])
					sb += uint64(row[o+2])
					sa += uint64(row[o+3])
					cnt++
				}
			}
			if cnt == 0 {
				continue
			}
			r := uint8((sr + cnt/2) / cnt)
			g := uint8((sg + cnt/2) / cnt)
			bl := uint8((sb + cnt/2) / cnt)
			al := uint8((sa + cnt/2) / cnt)
			for y := by; y < byEnd; y++ {
				row := dst.Pix[y*dst.Stride:]
				for x := bx; x < bxEnd; x++ {
					o := x * 4
					row[o] = r
					row[o+1] = g
					row[o+2] = bl
					row[o+3] = al
				}
			}
		}
	}
}

// applyBlur applies a smooth 2-pass separable box blur (Gaussian approximation) over the annotated region.
func applyBlur(dst *image.RGBA, a Annotation) {
	b := dst.Bounds()
	fx0, fy0, fx1, fy1 := a.NormalizedRect()
	x0 := clampInt(int(math.Floor(float64(fx0))), b.Min.X, b.Max.X)
	y0 := clampInt(int(math.Floor(float64(fy0))), b.Min.Y, b.Max.Y)
	x1 := clampInt(int(math.Ceil(float64(fx1))), b.Min.X, b.Max.X)
	y1 := clampInt(int(math.Ceil(float64(fy1))), b.Min.Y, b.Max.Y)
	w, h := x1-x0, y1-y0
	if w <= 1 || h <= 1 {
		return
	}
	radius := max(4, a.MosaicBlock/2)
	if radius > 24 {
		radius = 24
	}
	tmp := make([]uint8, w*h*4)
	for pass := 0; pass < 2; pass++ {
		// Horizontal pass: dst -> tmp
		for y := 0; y < h; y++ {
			row := dst.Pix[(y0+y)*dst.Stride:]
			for x := 0; x < w; x++ {
				lx0 := max(0, x-radius)
				lx1 := min(w-1, x+radius)
				var sr, sg, sb, sa uint64
				cnt := uint64(lx1 - lx0 + 1)
				for sx := lx0; sx <= lx1; sx++ {
					o := (x0 + sx) * 4
					sr += uint64(row[o])
					sg += uint64(row[o+1])
					sb += uint64(row[o+2])
					sa += uint64(row[o+3])
				}
				to := (y*w + x) * 4
				tmp[to] = uint8((sr + cnt/2) / cnt)
				tmp[to+1] = uint8((sg + cnt/2) / cnt)
				tmp[to+2] = uint8((sb + cnt/2) / cnt)
				tmp[to+3] = uint8((sa + cnt/2) / cnt)
			}
		}
		// Vertical pass: tmp -> dst
		for x := 0; x < w; x++ {
			for y := 0; y < h; y++ {
				ly0 := max(0, y-radius)
				ly1 := min(h-1, y+radius)
				var sr, sg, sb, sa uint64
				cnt := uint64(ly1 - ly0 + 1)
				for sy := ly0; sy <= ly1; sy++ {
					to := (sy*w + x) * 4
					sr += uint64(tmp[to])
					sg += uint64(tmp[to+1])
					sb += uint64(tmp[to+2])
					sa += uint64(tmp[to+3])
				}
				do := (y0+y)*dst.Stride + (x0+x)*4
				dst.Pix[do] = uint8((sr + cnt/2) / cnt)
				dst.Pix[do+1] = uint8((sg + cnt/2) / cnt)
				dst.Pix[do+2] = uint8((sb + cnt/2) / cnt)
				dst.Pix[do+3] = uint8((sa + cnt/2) / cnt)
			}
		}
	}
}

func drawRoundedRectOutline(dst *image.RGBA, a Annotation, strokeWidth float64, col color.RGBA) {
	fx0, fy0, fx1, fy1 := a.NormalizedRect()
	x0, y0, x1, y1 := float64(fx0), float64(fy0), float64(fx1), float64(fy1)
	cx := (x0 + x1) * 0.5
	cy := (y0 + y1) * 0.5
	hx := (x1 - x0) * 0.5
	hy := (y1 - y0) * 0.5
	if hx < 0.5 || hy < 0.5 {
		return
	}
	rad := math.Min(math.Min(hx, hy)*0.2, math.Max(4.0, strokeWidth*1.2))
	halfStroke := strokeWidth * 0.5

	b := dst.Bounds()
	pad := int(math.Ceil(halfStroke + 2))
	minX := clampInt(int(math.Floor(x0))-pad, b.Min.X, b.Max.X)
	minY := clampInt(int(math.Floor(y0))-pad, b.Min.Y, b.Max.Y)
	maxX := clampInt(int(math.Ceil(x1))+pad, b.Min.X, b.Max.X)
	maxY := clampInt(int(math.Ceil(y1))+pad, b.Min.Y, b.Max.Y)

	for y := minY; y < maxY; y++ {
		py := float64(y) + 0.5
		qy := math.Abs(py-cy) - (hy - rad)
		for x := minX; x < maxX; x++ {
			px := float64(x) + 0.5
			qx := math.Abs(px-cx) - (hx - rad)
			dx := math.Max(qx, 0)
			dy := math.Max(qy, 0)
			sdf := math.Hypot(dx, dy) + math.Min(math.Max(qx, qy), 0) - rad
			dist := math.Abs(sdf) - halfStroke
			cov := clamp01(0.5 - dist)
			if cov > 0 {
				blendPixel(dst, x, y, col, cov)
			}
		}
	}
}

func drawEllipseOutline(dst *image.RGBA, a Annotation, strokeWidth float64, col color.RGBA) {
	fx0, fy0, fx1, fy1 := a.NormalizedRect()
	x0, y0, x1, y1 := float64(fx0), float64(fy0), float64(fx1), float64(fy1)
	cx := (x0 + x1) * 0.5
	cy := (y0 + y1) * 0.5
	rx := (x1 - x0) * 0.5
	ry := (y1 - y0) * 0.5
	if rx < 0.5 || ry < 0.5 {
		return
	}
	halfStroke := strokeWidth * 0.5

	b := dst.Bounds()
	pad := int(math.Ceil(halfStroke + 2))
	minX := clampInt(int(math.Floor(x0))-pad, b.Min.X, b.Max.X)
	minY := clampInt(int(math.Floor(y0))-pad, b.Min.Y, b.Max.Y)
	maxX := clampInt(int(math.Ceil(x1))+pad, b.Min.X, b.Max.X)
	maxY := clampInt(int(math.Ceil(y1))+pad, b.Min.Y, b.Max.Y)

	invRx2 := 1.0 / (rx * rx)
	invRy2 := 1.0 / (ry * ry)

	for y := minY; y < maxY; y++ {
		dy := (float64(y) + 0.5) - cy
		for x := minX; x < maxX; x++ {
			dx := (float64(x) + 0.5) - cx
			// Implicit ellipse f(x,y) = (dx/rx)^2 + (dy/ry)^2 - 1
			// First-order Euclidean distance approximation: |f| / |grad(f)|
			f := dx*dx*invRx2 + dy*dy*invRy2 - 1.0
			gx := 2.0 * dx * invRx2
			gy := 2.0 * dy * invRy2
			gMag := math.Hypot(gx, gy)
			if gMag < 1e-6 {
				continue
			}
			signedDist := math.Abs(f) / gMag
			cov := clamp01(0.5 - (signedDist - halfStroke))
			if cov > 0 {
				blendPixel(dst, x, y, col, cov)
			}
		}
	}
}

func drawArrow(dst *image.RGBA, a Annotation, strokeWidth float64, col color.RGBA) {
	x0, y0 := float64(a.X0), float64(a.Y0)
	x1, y1 := float64(a.X1), float64(a.Y1)
	dx, dy := x1-x0, y1-y0
	length := math.Hypot(dx, dy)
	if length < 1 {
		return
	}
	ux, uy := dx/length, dy/length
	px, py := -uy, ux

	headLen := math.Max(14.0, strokeWidth*4.2)
	if headLen > length*0.65 {
		headLen = length * 0.65
	}
	headHalfW := headLen * 0.46
	shaftEndX := x1 - ux*(headLen*0.72)
	shaftEndY := y1 - uy*(headLen*0.72)

	// Draw anti-aliased shaft capsule
	drawSegmentAA(dst, x0, y0, shaftEndX, shaftEndY, strokeWidth*0.5, col)

	// Filled arrowhead triangle: tip (x1, y1), left wing, right wing
	lx := x1 - ux*headLen + px*headHalfW
	ly := y1 - uy*headLen + py*headHalfW
	rx := x1 - ux*headLen - px*headHalfW
	ry := y1 - uy*headLen - py*headHalfW
	fillTriangleAA(dst, x1, y1, lx, ly, rx, ry, col)
}

func drawSegmentAA(dst *image.RGBA, x0, y0, x1, y1, radius float64, col color.RGBA) {
	b := dst.Bounds()
	pad := int(math.Ceil(radius + 2))
	minX := clampInt(int(math.Floor(math.Min(x0, x1)))-pad, b.Min.X, b.Max.X)
	minY := clampInt(int(math.Floor(math.Min(y0, y1)))-pad, b.Min.Y, b.Max.Y)
	maxX := clampInt(int(math.Ceil(math.Max(x0, x1)))+pad, b.Min.X, b.Max.X)
	maxY := clampInt(int(math.Ceil(math.Max(y0, y1)))+pad, b.Min.Y, b.Max.Y)

	vx, vy := x1-x0, y1-y0
	lenSq := vx*vx + vy*vy
	for y := minY; y < maxY; y++ {
		py := float64(y) + 0.5
		for x := minX; x < maxX; x++ {
			px := float64(x) + 0.5
			var dist float64
			if lenSq < 1e-6 {
				dist = math.Hypot(px-x0, py-y0)
			} else {
				t := ((px-x0)*vx + (py-y0)*vy) / lenSq
				if t < 0 {
					t = 0
				} else if t > 1 {
					t = 1
				}
				dist = math.Hypot(px-(x0+t*vx), py-(y0+t*vy))
			}
			cov := clamp01(0.5 - (dist - radius))
			if cov > 0 {
				blendPixel(dst, x, y, col, cov)
			}
		}
	}
}

func fillTriangleAA(dst *image.RGBA, ax, ay, bx, by, cx, cy float64, col color.RGBA) {
	bounds := dst.Bounds()
	minX := clampInt(int(math.Floor(math.Min(ax, math.Min(bx, cx))))-1, bounds.Min.X, bounds.Max.X)
	minY := clampInt(int(math.Floor(math.Min(ay, math.Min(by, cy))))-1, bounds.Min.Y, bounds.Max.Y)
	maxX := clampInt(int(math.Ceil(math.Max(ax, math.Max(bx, cx))))+1, bounds.Min.X, bounds.Max.X)
	maxY := clampInt(int(math.Ceil(math.Max(ay, math.Max(by, cy))))+1, bounds.Min.Y, bounds.Max.Y)

	// Ensure consistent winding
	area := (bx-ax)*(cy-ay) - (by-ay)*(cx-ax)
	if math.Abs(area) < 1e-4 {
		return
	}
	if area < 0 {
		bx, by, cx, cy = cx, cy, bx, by
	}

	edgeDist := func(px, py, x0, y0, x1, y1 float64) float64 {
		ex, ey := x1-x0, y1-y0
		l := math.Hypot(ex, ey)
		if l < 1e-6 {
			return -1e6
		}
		return ((px-x0)*ey - (py-y0)*ex) / l
	}

	for y := minY; y < maxY; y++ {
		py := float64(y) + 0.5
		for x := minX; x < maxX; x++ {
			px := float64(x) + 0.5
			d0 := edgeDist(px, py, ax, ay, bx, by)
			d1 := edgeDist(px, py, bx, by, cx, cy)
			d2 := edgeDist(px, py, cx, cy, ax, ay)
			// Inside when all edge distances <= 0
			outside := math.Max(d0, math.Max(d1, d2))
			cov := clamp01(0.5 - outside)
			if cov > 0 {
				blendPixel(dst, x, y, col, cov)
			}
		}
	}
}

func blendPixel(dst *image.RGBA, x, y int, src color.RGBA, coverage float64) {
	alpha := (float64(src.A) / 255.0) * coverage
	if alpha <= 0 {
		return
	}
	if alpha > 1 {
		alpha = 1
	}
	o := y*dst.Stride + x*4
	inv := 1.0 - alpha

	// dst.Pix is premultiplied RGBA
	dr := float64(dst.Pix[o])
	dg := float64(dst.Pix[o+1])
	db := float64(dst.Pix[o+2])
	da := float64(dst.Pix[o+3]) / 255.0

	sr := float64(src.R) * alpha
	sg := float64(src.G) * alpha
	sb := float64(src.B) * alpha

	outA := alpha + da*inv
	dst.Pix[o] = clampByte(sr + dr*inv)
	dst.Pix[o+1] = clampByte(sg + dg*inv)
	dst.Pix[o+2] = clampByte(sb + db*inv)
	dst.Pix[o+3] = clampByte(outA * 255.0)
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// EncodePNG encodes img as PNG bytes.
func EncodePNG(img image.Image) ([]byte, error) {
	if img == nil {
		return nil, errors.New("imageviewer: nil image")
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// EncodeJPEG composites img onto an opaque white background and encodes it as JPEG bytes.
func EncodeJPEG(img image.Image, quality int) ([]byte, error) {
	if img == nil {
		return nil, errors.New("imageviewer: nil image")
	}
	if quality <= 0 || quality > 100 {
		quality = 92
	}
	rgba := ToRGBA(img)
	b := rgba.Bounds()
	for i := 0; i < len(rgba.Pix); i += 4 {
		a := uint16(rgba.Pix[i+3])
		if a < 255 {
			inv := 255 - a
			rgba.Pix[i] = uint8(min(255, int(rgba.Pix[i])+int(inv)))
			rgba.Pix[i+1] = uint8(min(255, int(rgba.Pix[i+1])+int(inv)))
			rgba.Pix[i+2] = uint8(min(255, int(rgba.Pix[i+2])+int(inv)))
			rgba.Pix[i+3] = 255
		}
	}
	_ = b
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, rgba, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ImageMeta holds file and EXIF metadata displayed in the viewer's info popover.
type ImageMeta struct {
	Path        string
	Format      string
	Width       int
	Height      int
	FileSize    int64
	ModTime     time.Time
	Megapixels  string
	AspectRatio string
	Orientation string
	CameraMake  string
	CameraModel string
	DateTime    string
	Software    string
	FrameCount  int
}

// ExtractImageMeta gathers filesystem stats and lightweight JPEG EXIF tags without external deps.
func ExtractImageMeta(path string, dec *DecodedImage) ImageMeta {
	meta := ImageMeta{Path: path}
	if dec != nil {
		meta.Format = dec.Format
		meta.Width = dec.Width
		meta.Height = dec.Height
		meta.FileSize = dec.FileSize
		meta.FrameCount = dec.FrameCount()
	}
	if meta.Width > 0 && meta.Height > 0 {
		mp := float64(meta.Width*meta.Height) / 1e6
		if mp >= 0.1 {
			meta.Megapixels = fmt.Sprintf("%.2f MP", mp)
		} else {
			meta.Megapixels = fmt.Sprintf("%d px", meta.Width*meta.Height)
		}
		g := gcdInt(meta.Width, meta.Height)
		if g > 0 {
			meta.AspectRatio = fmt.Sprintf("%d:%d", meta.Width/g, meta.Height/g)
		}
	}
	if path != "" {
		if info, err := os.Stat(path); err == nil {
			meta.FileSize = info.Size()
			meta.ModTime = info.ModTime()
		}
		if f, err := os.Open(path); err == nil {
			head := make([]byte, 64*1024)
			n, _ := f.Read(head)
			_ = f.Close()
			if n > 16 {
				parseJPEGExifSummary(head[:n], &meta)
			}
		}
	}
	return meta
}

func gcdInt(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func parseJPEGExifSummary(jpg []byte, meta *ImageMeta) {
	if len(jpg) < 4 || jpg[0] != 0xff || jpg[1] != 0xd8 {
		return
	}
	for i := 2; i+4 <= len(jpg); {
		if jpg[i] != 0xff {
			return
		}
		marker := jpg[i+1]
		size := int(binary.BigEndian.Uint16(jpg[i+2 : i+4]))
		if marker == 0xda || size < 2 || i+2+size > len(jpg) {
			return
		}
		seg := jpg[i+4 : i+2+size]
		if marker == 0xe1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			t := seg[6:]
			var bo binary.ByteOrder
			switch string(t[:2]) {
			case "II":
				bo = binary.LittleEndian
			case "MM":
				bo = binary.BigEndian
			default:
				return
			}
			ifd := int(bo.Uint32(t[4:8]))
			if ifd < 8 || ifd+2 > len(t) {
				return
			}
			readASCII := func(cnt uint32, valOff int) string {
				if cnt == 0 || cnt > 256 {
					return ""
				}
				start := valOff
				if cnt > 4 {
					if valOff+4 > len(t) {
						return ""
					}
					start = int(bo.Uint32(t[valOff : valOff+4]))
				}
				if start < 0 || start+int(cnt) > len(t) {
					return ""
				}
				return strings.TrimSpace(strings.TrimRight(string(t[start:start+int(cnt)]), "\x00"))
			}
			n := int(bo.Uint16(t[ifd : ifd+2]))
			for e := ifd + 2; e+12 <= len(t) && n > 0; e, n = e+12, n-1 {
				tag := bo.Uint16(t[e : e+2])
				typ := bo.Uint16(t[e+2 : e+4])
				cnt := bo.Uint32(t[e+4 : e+8])
				switch tag {
				case 0x010F: // Make
					if typ == 2 {
						meta.CameraMake = readASCII(cnt, e+8)
					}
				case 0x0110: // Model
					if typ == 2 {
						meta.CameraModel = readASCII(cnt, e+8)
					}
				case 0x0131: // Software
					if typ == 2 {
						meta.Software = readASCII(cnt, e+8)
					}
				case 0x0132: // DateTime
					if typ == 2 {
						meta.DateTime = readASCII(cnt, e+8)
					}
				case 0x0112: // Orientation
					if typ == 3 {
						o := int(bo.Uint16(t[e+8 : e+10]))
						if o >= 1 && o <= 8 {
							meta.Orientation = fmt.Sprintf("%d", o)
						}
					}
				}
			}
			return
		}
		i += 2 + size
	}
}

// clipboardWriteFn allows unit tests to intercept clipboard writes cleanly.
var clipboardWriteFn = func(data transfer.Data) error {
	return mygo.Clipboard.Write(data)
}

// CopyImageToClipboard encodes img to PNG and writes it to the OS clipboard via mygo.Clipboard.Write.
func CopyImageToClipboard(img image.Image) error {
	pngBytes, err := EncodePNG(img)
	if err != nil {
		return err
	}
	data := transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes)))
	return clipboardWriteFn(data)
}
