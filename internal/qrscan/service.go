package qrscan

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"strings"
	"sync"
	"time"

	"fancun/internal/capturehistory"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

type CaptureProvider interface {
	Entry(id string) capturehistory.Entry
	CaptureScreen(source string) capturehistory.Status
}

type Result struct {
	OK        bool   `json:"ok"`
	Text      string `json:"text,omitempty"`
	Format    string `json:"format,omitempty"`
	Source    string `json:"source,omitempty"`
	CaptureID string `json:"captureId,omitempty"`
	ImagePath string `json:"imagePath,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	Error     string `json:"error,omitempty"`
	DecodedAt int64  `json:"decodedAt,omitempty"`
}

type Service struct {
	mu       sync.RWMutex
	captures CaptureProvider
	last     Result
}

var captureCurrentScreenForQR = capturehistory.CaptureScreenPNGFast

func NewService(captures CaptureProvider) *Service {
	return &Service{captures: captures}
}

func (s *Service) LastResult() Result {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.last
}

func (s *Service) DecodeCapture(captureID string) Result {
	captureID = strings.TrimSpace(captureID)
	if captureID == "" {
		return s.record(Result{OK: false, Error: "缺少截图记录 ID", DecodedAt: time.Now().Unix()})
	}
	if s.captures == nil {
		return s.record(Result{OK: false, CaptureID: captureID, Error: "截图历史服务不可用", DecodedAt: time.Now().Unix()})
	}
	entry := s.captures.Entry(captureID)
	if entry.ID == "" || entry.ImagePath == "" {
		return s.record(Result{OK: false, CaptureID: captureID, Error: "未找到截图记录", DecodedAt: time.Now().Unix()})
	}
	result := decodeImagePath(entry.ImagePath)
	result.Source = "capture_history"
	result.CaptureID = entry.ID
	result.ImagePath = entry.ImagePath
	result.Width = entry.Width
	result.Height = entry.Height
	return s.record(result)
}

// DecodeCurrentScreen captures the current screen directly in memory without
// polluting capturehistory with transient scan screenshots.
func (s *Service) DecodeCurrentScreen() Result {
	raw, bounds, err := captureCurrentScreenForQR()
	if err != nil {
		return s.record(Result{OK: false, Source: "current_screen", Error: err.Error(), DecodedAt: time.Now().Unix()})
	}
	if len(raw) == 0 {
		return s.record(Result{OK: false, Source: "current_screen", Error: "屏幕捕获返回空图像", DecodedAt: time.Now().Unix()})
	}
	result := decodeImageBytes(raw)
	result.Source = "current_screen"
	if result.Width == 0 {
		result.Width = bounds.Width
	}
	if result.Height == 0 {
		result.Height = bounds.Height
	}
	return s.record(result)
}

func DecodeImagePath(path string) Result {
	return decodeImagePath(path)
}

func (s *Service) record(result Result) Result {
	if result.DecodedAt == 0 {
		result.DecodedAt = time.Now().Unix()
	}
	if result.OK && result.Format == "" {
		result.Format = "QR_CODE"
	}
	if !result.OK && result.Error == "" {
		result.Error = "未识别到二维码"
	}
	s.mu.Lock()
	s.last = result
	s.mu.Unlock()
	return result
}

func decodeImagePath(path string) Result {
	path = strings.TrimSpace(path)
	if path == "" {
		return Result{OK: false, Error: "缺少图片路径", DecodedAt: time.Now().Unix()}
	}
	file, err := os.Open(path)
	if err != nil {
		return Result{OK: false, ImagePath: path, Error: err.Error(), DecodedAt: time.Now().Unix()}
	}
	defer file.Close()

	img, _, err := image.Decode(file)
	if err != nil {
		return Result{OK: false, ImagePath: path, Error: "图片解码失败: " + err.Error(), DecodedAt: time.Now().Unix()}
	}
	res := decodeQRImage(img)
	res.ImagePath = path
	return res
}

func decodeImageBytes(data []byte) Result {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return Result{OK: false, Error: "图片解码失败: " + err.Error(), DecodedAt: time.Now().Unix()}
	}
	return decodeQRImage(img)
}

func decodeQRImage(img image.Image) Result {
	b := img.Bounds()
	hints := map[gozxing.DecodeHintType]any{
		gozxing.DecodeHintType_TRY_HARDER:    true,
		gozxing.DecodeHintType_CHARACTER_SET: "UTF-8",
	}

	lum := gozxing.NewLuminanceSourceFromImage(img)
	invLum := gozxing.NewInvertedLuminanceSource(lum)

	// Try standard HybridBinarizer, then GlobalHistogramBinarizer, then inverted
	// luminance variants so dark-mode / light-on-dark QR codes decode reliably.
	binarizers := []gozxing.Binarizer{
		gozxing.NewHybridBinarizer(lum),
		gozxing.NewGlobalHistgramBinarizer(lum),
		gozxing.NewHybridBinarizer(invLum),
		gozxing.NewGlobalHistgramBinarizer(invLum),
	}

	reader := qrcode.NewQRCodeReader()
	for _, bin := range binarizers {
		bitmap, err := gozxing.NewBinaryBitmap(bin)
		if err != nil {
			continue
		}
		reader.Reset()
		decoded, err := reader.Decode(bitmap, hints)
		if err != nil || decoded == nil {
			continue
		}
		text := strings.TrimSpace(decoded.GetText())
		if text == "" {
			return Result{OK: false, Width: b.Dx(), Height: b.Dy(), Error: "二维码内容为空", DecodedAt: time.Now().Unix()}
		}
		return Result{
			OK:        true,
			Text:      text,
			Format:    fmt.Sprint(decoded.GetBarcodeFormat()),
			Width:     b.Dx(),
			Height:    b.Dy(),
			DecodedAt: time.Now().Unix(),
		}
	}

	return Result{
		OK:        false,
		Width:     b.Dx(),
		Height:    b.Dy(),
		Error:     "未识别到二维码",
		DecodedAt: time.Now().Unix(),
	}
}
