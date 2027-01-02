package clipboardhistory

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"math/bits"
)

const (
	biRGB       = 0
	biBitFields = 3

	maxDIBPixels = 100_000_000
)

type bitFieldChannel struct {
	mask  uint32
	shift uint
	bits  uint
}

func newBitFieldChannel(mask uint32) bitFieldChannel {
	if mask == 0 {
		return bitFieldChannel{}
	}
	shift := uint(bits.TrailingZeros32(mask))
	n := uint(bits.OnesCount32(mask >> shift))
	return bitFieldChannel{mask: mask, shift: shift, bits: n}
}

func (c bitFieldChannel) extract(pixel uint32) uint8 {
	if c.mask == 0 || c.bits == 0 {
		return 0
	}
	v := (pixel & c.mask) >> c.shift
	if c.bits == 8 {
		return uint8(v)
	}
	if c.bits > 8 {
		return uint8(v >> (c.bits - 8))
	}
	maxVal := uint32((1 << c.bits) - 1)
	return uint8((v*255 + maxVal/2) / maxVal)
}

func dibToPNG(dib []byte) ([]byte, error) {
	img, err := dibToImage(dib)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestCompression}
	if err := encoder.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func dibToImage(dib []byte) (*image.RGBA, error) {
	if len(dib) < 40 {
		return nil, fmt.Errorf("剪贴板图片数据太短")
	}
	headerSizeU32 := binary.LittleEndian.Uint32(dib[0:4])
	if headerSizeU32 < 40 || uint64(headerSizeU32) > uint64(len(dib)) {
		return nil, fmt.Errorf("不支持的剪贴板图片头")
	}
	headerSize := int(headerSizeU32)

	width32 := int32(binary.LittleEndian.Uint32(dib[4:8]))
	rawHeight32 := int32(binary.LittleEndian.Uint32(dib[8:12]))
	if width32 <= 0 || rawHeight32 == 0 || rawHeight32 == math.MinInt32 {
		return nil, fmt.Errorf("剪贴板图片尺寸无效")
	}
	width := int(width32)
	topDown := rawHeight32 < 0
	height := int(rawHeight32)
	if height < 0 {
		height = -height
	}
	if int64(width)*int64(height) > maxDIBPixels {
		return nil, fmt.Errorf("剪贴板图片尺寸过大")
	}

	bpp := int(binary.LittleEndian.Uint16(dib[14:16]))
	compression := binary.LittleEndian.Uint32(dib[16:20])
	if bpp != 24 && bpp != 32 {
		return nil, fmt.Errorf("暂不支持 %d-bit 剪贴板图片", bpp)
	}
	if compression != biRGB && compression != biBitFields {
		return nil, fmt.Errorf("暂不支持压缩剪贴板图片")
	}
	if compression == biBitFields && bpp != 32 {
		return nil, fmt.Errorf("暂不支持 %d-bit BitFields 剪贴板图片", bpp)
	}

	offset := int64(headerSize)
	var rCh, gCh, bCh, aCh bitFieldChannel
	useBitFields := compression == biBitFields
	if useBitFields {
		if headerSize == 40 {
			if len(dib) < 52 {
				return nil, fmt.Errorf("剪贴板图片位掩码数据不完整")
			}
			offset += 12
		} else if headerSize < 52 {
			return nil, fmt.Errorf("不支持的剪贴板图片头")
		}
		rMask := binary.LittleEndian.Uint32(dib[40:44])
		gMask := binary.LittleEndian.Uint32(dib[44:48])
		bMask := binary.LittleEndian.Uint32(dib[48:52])
		var aMask uint32
		if headerSize >= 56 {
			aMask = binary.LittleEndian.Uint32(dib[52:56])
		}
		if rMask == 0 && gMask == 0 && bMask == 0 {
			// Fallback to standard BGRX when header omits explicit channel masks.
			rMask = 0x00FF0000
			gMask = 0x0000FF00
			bMask = 0x000000FF
		}
		rCh = newBitFieldChannel(rMask)
		gCh = newBitFieldChannel(gMask)
		bCh = newBitFieldChannel(bMask)
		aCh = newBitFieldChannel(aMask)
	}

	dibLen := int64(len(dib))
	if offset >= dibLen {
		return nil, fmt.Errorf("剪贴板图片像素数据缺失")
	}
	stride64 := ((int64(width)*int64(bpp) + 31) / 32) * 4
	if stride64 <= 0 || int64(height) > (dibLen-offset)/stride64 {
		return nil, fmt.Errorf("剪贴板图片像素数据不完整")
	}
	stride := int(stride64)
	pixelOffset := int(offset)

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	hasAlpha := false
	step := bpp / 8
	for y := 0; y < height; y++ {
		sourceY := y
		if !topDown {
			sourceY = height - 1 - y
		}
		rowStart := pixelOffset + sourceY*stride
		row := dib[rowStart : rowStart+stride]
		dstRow := img.Pix[y*img.Stride : y*img.Stride+width*4]
		if useBitFields {
			for x := 0; x < width; x++ {
				srcOff := x * 4
				dstOff := x * 4
				px := binary.LittleEndian.Uint32(row[srcOff : srcOff+4])
				dstRow[dstOff] = rCh.extract(px)
				dstRow[dstOff+1] = gCh.extract(px)
				dstRow[dstOff+2] = bCh.extract(px)
				if aCh.mask != 0 {
					a := aCh.extract(px)
					if a != 0 {
						hasAlpha = true
					}
					dstRow[dstOff+3] = a
				} else {
					dstRow[dstOff+3] = 255
				}
			}
			continue
		}
		for x := 0; x < width; x++ {
			srcOff := x * step
			dstOff := x * 4
			dstRow[dstOff] = row[srcOff+2]
			dstRow[dstOff+1] = row[srcOff+1]
			dstRow[dstOff+2] = row[srcOff]
			if bpp == 32 {
				a := row[srcOff+3]
				if a != 0 {
					hasAlpha = true
				}
				dstRow[dstOff+3] = a
			} else {
				dstRow[dstOff+3] = 255
			}
		}
	}
	if bpp == 32 && (!useBitFields || aCh.mask != 0) && !hasAlpha {
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 255
		}
	}
	return img, nil
}

func imageToDIB(src image.Image) []byte {
	bounds := src.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()
	rgba := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(rgba, rgba.Bounds(), src, bounds.Min, draw.Src)

	stride := width * 4
	pixelBytes := stride * height
	dib := make([]byte, 40+pixelBytes)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(width))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(height))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	binary.LittleEndian.PutUint32(dib[16:20], biRGB)
	binary.LittleEndian.PutUint32(dib[20:24], uint32(pixelBytes))

	offset := 40
	for y := 0; y < height; y++ {
		sourceY := height - 1 - y
		srcRow := rgba.Pix[sourceY*rgba.Stride : sourceY*rgba.Stride+width*4]
		dstRow := dib[offset+y*stride : offset+(y+1)*stride]
		for x := 0; x < width; x++ {
			i := x * 4
			dstRow[i] = srcRow[i+2]
			dstRow[i+1] = srcRow[i+1]
			dstRow[i+2] = srcRow[i]
			dstRow[i+3] = srcRow[i+3]
		}
	}
	return dib
}
