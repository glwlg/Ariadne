package captureoverlay

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const defaultScreenshotQuality = 90

// 1 MiB raw stays around 1.33 MiB after base64 encoding, well under agent upload limits.
var targetMaxScreenshotBytes = 1024 * 1024
var autoSaveJPEGFallbackBytes = 512 * 1024
var minQuantizePNGBytes = 8 * 1024

const minQuantizePSNR = 33.0

var screenshotMaxLongEdgeSteps = []int{2048, 1600, 1280}

func normalizeScreenshotQuality(quality int) int {
	if quality <= 0 {
		return defaultScreenshotQuality
	}
	if quality < 1 {
		return 1
	}
	if quality > 100 {
		return 100
	}
	return quality
}

func isJPEGPath(path string) bool {
	ext := strings.ToLower(strings.TrimSpace(filepath.Ext(path)))
	return ext == ".jpg" || ext == ".jpeg"
}

func ensureOpaqueRGBA(src image.Image) *image.RGBA {
	bounds := src.Bounds()
	if rgba, ok := src.(*image.RGBA); ok && bounds.Min == (image.Point{}) && rgba.Opaque() {
		return rgba
	}
	dst := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), src, bounds.Min, draw.Src)
	for i := 3; i < len(dst.Pix); i += 4 {
		dst.Pix[i] = 255
	}
	return dst
}

func encodeBestPNG(src image.Image) ([]byte, error) {
	var out bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestCompression}
	if err := encoder.Encode(&out, src); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func encodeOpaqueBestPNG(src image.Image) ([]byte, error) {
	if pal, ok := src.(*image.Paletted); ok {
		return encodeBestPNG(pal)
	}
	return encodeBestPNG(ensureOpaqueRGBA(src))
}

type quantHistEntry struct {
	bucket  int
	r, g, b uint8
	count   uint32
}

type quantColorBox struct {
	entries                            []quantHistEntry
	rMin, rMax, gMin, gMax, bMin, bMax uint8
	total                              uint64
}

func makeQuantBox(entries []quantHistEntry) quantColorBox {
	box := quantColorBox{entries: entries, rMin: 255, gMin: 255, bMin: 255}
	for _, e := range entries {
		if e.r < box.rMin {
			box.rMin = e.r
		}
		if e.r > box.rMax {
			box.rMax = e.r
		}
		if e.g < box.gMin {
			box.gMin = e.g
		}
		if e.g > box.gMax {
			box.gMax = e.g
		}
		if e.b < box.bMin {
			box.bMin = e.b
		}
		if e.b > box.bMax {
			box.bMax = e.b
		}
		box.total += uint64(e.count)
	}
	return box
}

func (b quantColorBox) maxSpan() int {
	dr, dg, db := int(b.rMax-b.rMin), int(b.gMax-b.gMin), int(b.bMax-b.bMin)
	if dg >= dr && dg >= db {
		return dg
	}
	if dr >= db {
		return dr
	}
	return db
}

func (b quantColorBox) split() (quantColorBox, quantColorBox) {
	dr, dg, db := int(b.rMax-b.rMin), int(b.gMax-b.gMin), int(b.bMax-b.bMin)
	entries := b.entries
	switch {
	case dg >= dr && dg >= db:
		sort.Slice(entries, func(i, j int) bool { return entries[i].g < entries[j].g })
	case dr >= db:
		sort.Slice(entries, func(i, j int) bool { return entries[i].r < entries[j].r })
	default:
		sort.Slice(entries, func(i, j int) bool { return entries[i].b < entries[j].b })
	}
	half := b.total / 2
	var acc uint64
	mid := 1
	for i := 0; i < len(entries)-1; i++ {
		acc += uint64(entries[i].count)
		mid = i + 1
		if acc >= half {
			break
		}
	}
	return makeQuantBox(entries[:mid]), makeQuantBox(entries[mid:])
}

// quantizeMedianCut produces an undithered 256-color paletted image and its PSNR in dB.
func quantizeMedianCut(src *image.RGBA) (*image.Paletted, float64) {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return nil, 0
	}
	const bits = 6
	const shift = 8 - bits
	const bucketCount = 1 << (bits * 3)

	counts := make([]uint32, bucketCount)
	rSums := make([]uint64, bucketCount)
	gSums := make([]uint64, bucketCount)
	bSums := make([]uint64, bucketCount)
	used := make([]int, 0, 4096)

	for y := 0; y < h; y++ {
		row := src.Pix[y*src.Stride : y*src.Stride+w*4]
		for x := 0; x < w; x++ {
			p := x * 4
			r, g, b := row[p], row[p+1], row[p+2]
			idx := (int(r>>shift) << (bits * 2)) | (int(g>>shift) << bits) | int(b>>shift)
			if counts[idx] == 0 {
				used = append(used, idx)
			}
			counts[idx]++
			rSums[idx] += uint64(r)
			gSums[idx] += uint64(g)
			bSums[idx] += uint64(b)
		}
	}

	entries := make([]quantHistEntry, len(used))
	for i, bucket := range used {
		c := uint64(counts[bucket])
		entries[i] = quantHistEntry{
			bucket: bucket,
			r:      uint8((rSums[bucket] + c/2) / c),
			g:      uint8((gSums[bucket] + c/2) / c),
			b:      uint8((bSums[bucket] + c/2) / c),
			count:  counts[bucket],
		}
	}

	boxes := []quantColorBox{makeQuantBox(entries)}
	for len(boxes) < 256 {
		best := -1
		var bestScore float64
		prioritizeSpread := len(boxes) >= 192
		for i, box := range boxes {
			span := box.maxSpan()
			if len(box.entries) <= 1 || span == 0 {
				continue
			}
			var score float64
			if prioritizeSpread {
				score = float64(span)
			} else {
				score = float64(span*span) * math.Sqrt(float64(box.total))
			}
			if score > bestScore {
				bestScore = score
				best = i
			}
		}
		if best < 0 {
			break
		}
		left, right := boxes[best].split()
		boxes[best] = left
		boxes = append(boxes, right)
	}

	pal := make(color.Palette, len(boxes))
	pr := make([]int, len(boxes))
	pg := make([]int, len(boxes))
	pb := make([]int, len(boxes))
	lut := make([]uint8, bucketCount)
	for i, box := range boxes {
		var rSum, gSum, bSum, total uint64
		for _, e := range box.entries {
			c := uint64(e.count)
			rSum += uint64(e.r) * c
			gSum += uint64(e.g) * c
			bSum += uint64(e.b) * c
			total += c
			lut[e.bucket] = uint8(i)
		}
		var cr, cg, cb uint8
		if total > 0 {
			cr = uint8((rSum + total/2) / total)
			cg = uint8((gSum + total/2) / total)
			cb = uint8((bSum + total/2) / total)
		}
		pal[i] = color.RGBA{R: cr, G: cg, B: cb, A: 255}
		pr[i], pg[i], pb[i] = int(cr), int(cg), int(cb)
	}

	for _, e := range entries {
		r, g, b := int(e.r), int(e.g), int(e.b)
		bestIdx := int(lut[e.bucket])
		dr0, dg0, db0 := r-pr[bestIdx], g-pg[bestIdx], b-pb[bestIdx]
		bestDist := dr0*dr0*2 + dg0*dg0*4 + db0*db0
		for j := range pal {
			dr, dg, db := r-pr[j], g-pg[j], b-pb[j]
			d := dr*dr*2 + dg*dg*4 + db*db
			if d < bestDist {
				bestDist = d
				bestIdx = j
				if d == 0 {
					break
				}
			}
		}
		lut[e.bucket] = uint8(bestIdx)
	}

	dst := image.NewPaletted(image.Rect(0, 0, w, h), pal)
	var sse uint64
	for y := 0; y < h; y++ {
		row := src.Pix[y*src.Stride : y*src.Stride+w*4]
		dstRow := dst.Pix[y*dst.Stride : y*dst.Stride+w]
		for x := 0; x < w; x++ {
			p := x * 4
			r, g, b := row[p], row[p+1], row[p+2]
			idx := (int(r>>shift) << (bits * 2)) | (int(g>>shift) << bits) | int(b>>shift)
			pi := lut[idx]
			dstRow[x] = pi
			dr := int(r) - pr[pi]
			dg := int(g) - pg[pi]
			db := int(b) - pb[pi]
			sse += uint64(dr*dr + dg*dg + db*db)
		}
	}

	mse := float64(sse) / float64(w*h*3)
	psnr := 99.9
	if mse > 0 {
		psnr = 10 * math.Log10(255.0*255.0/mse)
	}
	return dst, psnr
}

func encodeOptimizedPNG(src image.Image, allowQuantize bool) ([]byte, error) {
	if pal, ok := src.(*image.Paletted); ok {
		return encodeBestPNG(pal)
	}
	opaque := ensureOpaqueRGBA(src)
	pixels := opaque.Bounds().Dx() * opaque.Bounds().Dy()
	if allowQuantize && pixels >= 65536 {
		if pal, psnr := quantizeMedianCut(opaque); pal != nil && psnr >= minQuantizePSNR {
			return encodeBestPNG(pal)
		}
		return encodeBestPNG(opaque)
	}

	png24, err := encodeBestPNG(opaque)
	if err != nil {
		return nil, err
	}
	if !allowQuantize || len(png24) < minQuantizePNGBytes {
		return png24, nil
	}
	if pal, psnr := quantizeMedianCut(opaque); pal != nil && psnr >= minQuantizePSNR {
		if png8, encErr := encodeBestPNG(pal); encErr == nil && len(png8) < len(png24) {
			return png8, nil
		}
	}
	return png24, nil
}

func fitLongEdge(width int, height int, maxLongEdge int) (int, int) {
	if width <= 0 || height <= 0 || maxLongEdge <= 0 {
		return max(1, width), max(1, height)
	}
	longEdge := max(width, height)
	if longEdge <= maxLongEdge {
		return width, height
	}
	scale := float64(maxLongEdge) / float64(longEdge)
	return max(1, int(math.Round(float64(width)*scale))), max(1, int(math.Round(float64(height)*scale)))
}

// resizeAreaOpaque downscales using area averaging so UI text remains crisp without external image libraries.
func resizeAreaOpaque(src *image.RGBA, maxLongEdge int) *image.RGBA {
	srcW := src.Bounds().Dx()
	srcH := src.Bounds().Dy()
	dstW, dstH := fitLongEdge(srcW, srcH, maxLongEdge)
	if dstW >= srcW && dstH >= srcH {
		return src
	}

	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	scaleX := float64(srcW) / float64(dstW)
	scaleY := float64(srcH) / float64(dstH)

	for dy := 0; dy < dstH; dy++ {
		sy0 := float64(dy) * scaleY
		sy1 := float64(dy+1) * scaleY
		iy0 := int(math.Floor(sy0))
		iy1 := min(srcH-1, int(math.Ceil(sy1))-1)

		for dx := 0; dx < dstW; dx++ {
			sx0 := float64(dx) * scaleX
			sx1 := float64(dx+1) * scaleX
			ix0 := int(math.Floor(sx0))
			ix1 := min(srcW-1, int(math.Ceil(sx1))-1)

			var rSum, gSum, bSum, wSum float64
			for iy := iy0; iy <= iy1; iy++ {
				wy := min(float64(iy+1), sy1) - max(float64(iy), sy0)
				if wy <= 0 {
					continue
				}
				rowOff := iy * src.Stride
				for ix := ix0; ix <= ix1; ix++ {
					wx := min(float64(ix+1), sx1) - max(float64(ix), sx0)
					if wx <= 0 {
						continue
					}
					w := wx * wy
					p := rowOff + ix*4
					rSum += float64(src.Pix[p]) * w
					gSum += float64(src.Pix[p+1]) * w
					bSum += float64(src.Pix[p+2]) * w
					wSum += w
				}
			}

			dstOff := dy*dst.Stride + dx*4
			if wSum > 0 {
				dst.Pix[dstOff] = uint8(min(255, max(0, int(math.Round(rSum/wSum)))))
				dst.Pix[dstOff+1] = uint8(min(255, max(0, int(math.Round(gSum/wSum)))))
				dst.Pix[dstOff+2] = uint8(min(255, max(0, int(math.Round(bSum/wSum)))))
			}
			dst.Pix[dstOff+3] = 255
		}
	}
	return dst
}

func optimizeScreenshotImage(img image.Image, quality int, compressForSize bool) ([]byte, int, int, error) {
	allowOptimize := compressForSize && normalizeScreenshotQuality(quality) < 100
	encoded, err := encodeOptimizedPNG(img, allowOptimize)
	if err != nil {
		return nil, 0, 0, err
	}
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	if !allowOptimize || len(encoded) <= targetMaxScreenshotBytes {
		return encoded, width, height, nil
	}

	opaque := ensureOpaqueRGBA(img)
	for _, maxEdge := range screenshotMaxLongEdgeSteps {
		if max(width, height) <= maxEdge {
			continue
		}
		scaled := resizeAreaOpaque(opaque, maxEdge)
		candidate, encodeErr := encodeOptimizedPNG(scaled, true)
		if encodeErr != nil {
			break
		}
		encoded = candidate
		width = scaled.Bounds().Dx()
		height = scaled.Bounds().Dy()
		if len(encoded) <= targetMaxScreenshotBytes {
			break
		}
	}
	return encoded, width, height, nil
}

func optimizeScreenshotPNG(data []byte, quality int, compressForSize bool) ([]byte, int, int, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, 0, 0, err
	}
	origW, origH := img.Bounds().Dx(), img.Bounds().Dy()
	optimized, w, h, err := optimizeScreenshotImage(img, quality, compressForSize)
	if err != nil {
		return data, origW, origH, err
	}
	if len(data) <= len(optimized) && (!compressForSize || normalizeScreenshotQuality(quality) >= 100 || len(data) <= targetMaxScreenshotBytes) {
		return data, origW, origH, nil
	}
	return optimized, w, h, nil
}

func optimizeNativePNG(data []byte, width int, height int, quality int, compressForSize bool) ([]byte, int, int) {
	optimized, w, h, err := optimizeScreenshotPNG(data, quality, compressForSize)
	if err != nil || len(optimized) == 0 {
		return data, width, height
	}
	if w > 0 && h > 0 {
		return optimized, w, h
	}
	return optimized, width, height
}

func encodeScreenshotJPEG(pngBytes []byte, quality int) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, fmt.Errorf("截图解码失败: %w", err)
	}
	q := normalizeScreenshotQuality(quality)
	opaque := ensureOpaqueRGBA(img)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, opaque, &jpeg.Options{Quality: q}); err != nil {
		return nil, fmt.Errorf("JPEG 编码失败: %w", err)
	}
	if q < 100 && out.Len() > targetMaxScreenshotBytes && max(opaque.Bounds().Dx(), opaque.Bounds().Dy()) > screenshotMaxLongEdgeSteps[0] {
		scaled := resizeAreaOpaque(opaque, screenshotMaxLongEdgeSteps[0])
		var smaller bytes.Buffer
		if err := jpeg.Encode(&smaller, scaled, &jpeg.Options{Quality: q}); err == nil && smaller.Len() < out.Len() {
			return smaller.Bytes(), nil
		}
	}
	return out.Bytes(), nil
}

func writeExternalScreenshot(path string, pngBytes []byte, quality int, autoFallbackJPEG bool) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("未选择保存路径")
	}
	if strings.TrimSpace(filepath.Ext(path)) == "" {
		path += ".png"
	}

	q := normalizeScreenshotQuality(quality)
	data := pngBytes
	if isJPEGPath(path) {
		jpegBytes, err := encodeScreenshotJPEG(pngBytes, q)
		if err != nil {
			return "", err
		}
		data = jpegBytes
	} else if autoFallbackJPEG && q < 100 && len(pngBytes) > autoSaveJPEGFallbackBytes {
		if jpegBytes, err := encodeScreenshotJPEG(pngBytes, q); err == nil && len(jpegBytes) < len(pngBytes) {
			path = strings.TrimSuffix(path, filepath.Ext(path)) + ".jpg"
			data = jpegBytes
		}
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建保存目录失败: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", fmt.Errorf("另存截图失败: %w", err)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return path, nil
	}
	return absolute, nil
}
