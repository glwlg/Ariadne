package captureoverlay

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"fancun/internal/capturehistory"
	"fancun/internal/clipboardhistory"
	"fancun/internal/nativecapture"
	"fancun/internal/ocr"
	"fancun/internal/pinnedimage"
	"fancun/internal/qrscan"

	"github.com/egoist/mygo"
)

type CaptureSink interface {
	AddPNG(data []byte, width int, height int, source string, savedPath string, actions []string) capturehistory.Status
}

type PinService interface {
	OpenCapture(id string) pinnedimage.OpenResult
}

type OCRProvider interface {
	RecognizeImagePath(path string) ocr.Result
	RecognizeImageRegions(path string) ocr.Result
}

type PositionedPinService interface {
	OpenCaptureAt(id string, x int, y int) pinnedimage.OpenResult
}

type PhysicalPositionedPinService interface {
	OpenCaptureAtPhysical(id string, x int, y int, physX int, physY int) pinnedimage.OpenResult
}

type ScreenshotPolicy struct {
	AutoCopy         bool
	AutoPin          bool
	AutoSave         bool
	SaveDir          string
	FilenameTemplate string
	Quality          int
	AutoRedact       bool
	RedactPhones     bool
	RedactKeywords   []string
}

type OpenResult struct {
	OK        bool                        `json:"ok"`
	Message   string                      `json:"message"`
	SessionID string                      `json:"sessionId,omitempty"`
	Bounds    capturehistory.ScreenBounds `json:"bounds,omitempty"`
	Native    capturehistory.ScreenBounds `json:"nativeBounds,omitempty"`
}

type SelectionRequest struct {
	SessionID       string                `json:"sessionId"`
	X               int                   `json:"x"`
	Y               int                   `json:"y"`
	Width           int                   `json:"width"`
	Height          int                   `json:"height"`
	CoordinateSpace string                `json:"coordinateSpace,omitempty"`
	DisplayWidth    int                   `json:"displayWidth,omitempty"`
	DisplayHeight   int                   `json:"displayHeight,omitempty"`
	Action          string                `json:"action"`
	SavedPath       string                `json:"savedPath,omitempty"`
	PinPositioned   bool                  `json:"pinPositioned,omitempty"`
	PinX            int                   `json:"pinX,omitempty"`
	PinY            int                   `json:"pinY,omitempty"`
	Operations      []AnnotationOperation `json:"operations,omitempty"`
	RenderedImage   string                `json:"renderedImage,omitempty"`
}

type AnnotationPoint struct {
	X int `json:"x"`
	Y int `json:"y"`
}

type AnnotationOperation struct {
	Kind        string            `json:"kind"`
	X           int               `json:"x"`
	Y           int               `json:"y"`
	Width       int               `json:"width,omitempty"`
	Height      int               `json:"height,omitempty"`
	EndX        int               `json:"endX,omitempty"`
	EndY        int               `json:"endY,omitempty"`
	Color       string            `json:"color,omitempty"`
	StrokeWidth int               `json:"strokeWidth,omitempty"`
	PixelSize   int               `json:"pixelSize,omitempty"`
	Points      []AnnotationPoint `json:"points,omitempty"`
	Text        string            `json:"text,omitempty"`
	FontSize    int               `json:"fontSize,omitempty"`
	Number      int               `json:"number,omitempty"`
}

type CaptureResult struct {
	OK        bool                    `json:"ok"`
	Message   string                  `json:"message"`
	CaptureID string                  `json:"captureId,omitempty"`
	ImagePath string                  `json:"imagePath,omitempty"`
	SavedPath string                  `json:"savedPath,omitempty"`
	Width     int                     `json:"width,omitempty"`
	Height    int                     `json:"height,omitempty"`
	QR        *qrscan.Result          `json:"qr,omitempty"`
	Pin       *pinnedimage.OpenResult `json:"pin,omitempty"`
}

var writeImageToClipboard = clipboardhistory.WriteImageToSystemClipboard
var writePNGToClipboard = clipboardhistory.WritePNGToSystemClipboard
var writeTextToClipboard = clipboardhistory.WriteTextToSystemClipboard

var mobilePhonePattern = regexp.MustCompile(`1[3-9]\d{9}`)


// SensitiveSpan represents a UTF-8 byte offset span [Start, End) of sensitive text detected
// by an external unified redaction engine (e.g. workdocs dictionary + regex + local AI).
type SensitiveSpan struct {
	Start int
	End   int
}

// SensitiveMatcherFunc detects sensitive text spans in a line or text block.
type SensitiveMatcherFunc func(text string) []SensitiveSpan

type Service struct {
	mu               sync.RWMutex
	attached         bool
	captures         CaptureSink
	pins             PinService
	ocr              OCRProvider
	native           *nativecapture.Manager
	policy           ScreenshotPolicy
	opening          bool
	suspend          func(bool)
	sensitiveMatcher SensitiveMatcherFunc
	onRedactionAudit func(redactedRegions int, blockedReason string)
}

func NewService(captures CaptureSink, pins PinService, ocrProviders ...OCRProvider) *Service {
	var provider OCRProvider
	if len(ocrProviders) > 0 {
		provider = ocrProviders[0]
	}
	return &Service{
		captures: captures,
		pins:     pins,
		ocr:      provider,
	}
}

func NewServiceWithNative(captures CaptureSink, pins PinService, native *nativecapture.Manager, ocrProviders ...OCRProvider) *Service {
	service := NewService(captures, pins, ocrProviders...)
	service.native = native
	if native != nil {
		native.SetPinActionHandler(service.handleNativePinAction)
	}
	return service
}

func (s *Service) SetFocusSuspension(suspend func(bool)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.suspend = suspend
}

// SetSensitiveMatcher connects the unified redaction engine (workdocs global dictionary +
// company pack + built-in secret/PII rules + local ONNX NER) so screenshot auto-redaction
// shares the exact same sensitive rules as document and clipboard redaction.
func (s *Service) SetSensitiveMatcher(fn SensitiveMatcherFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sensitiveMatcher = fn
}

// SetOnRedactionAudit registers a zero-plaintext compliance audit callback for screenshot redaction.
func (s *Service) SetOnRedactionAudit(fn func(redactedRegions int, blockedReason string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onRedactionAudit = fn
}

func (s *Service) getSensitiveMatcher() SensitiveMatcherFunc {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sensitiveMatcher
}

func (s *Service) emitRedactionAudit(regions int, blockedReason string) {
	s.mu.RLock()
	cb := s.onRedactionAudit
	s.mu.RUnlock()
	if cb != nil {
		cb(regions, blockedReason)
	}
}

func (s *Service) redactionPolicyActive(policy ScreenshotPolicy) bool {
	policy = normalizeScreenshotPolicy(policy)
	if !policy.AutoRedact {
		return false
	}
	return policy.RedactPhones || len(policy.RedactKeywords) > 0 || s.getSensitiveMatcher() != nil
}

func (s *Service) redactionPolicyForActionOnService(action string, policy ScreenshotPolicy) (ScreenshotPolicy, bool) {
	policy = normalizeScreenshotPolicy(policy)
	if action == "redact_copy" {
		policy.AutoRedact = true
	}
	return policy, shouldRedactSelection(action, policy) && s.redactionPolicyActive(policy)
}

func (s *Service) Attach() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attached = true
}

func (s *Service) ApplyScreenshotPolicy(policy ScreenshotPolicy) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policy = normalizeScreenshotPolicy(policy)
}

func (s *Service) Open() OpenResult {
	s.mu.RLock()
	native := s.native
	s.mu.RUnlock()
	if native == nil {
		return OpenResult{OK: false, Message: "原生截图宿主未就绪，请检查 Fancun.CaptureHost.exe"}
	}
	if !s.tryBeginOpen() {
		return OpenResult{OK: true, Message: "截图覆盖层正在打开"}
	}
	defer s.finishOpen()
	return s.openNative(native)
}

func (s *Service) openNative(manager *nativecapture.Manager) OpenResult {
	policy := s.screenshotPolicy()
	req := nativeCaptureRequest(policy)
	req.DirectClipboardCopy = !s.redactionPolicyActive(policy)
	response, err := manager.Capture(context.Background(), req)
	if err != nil {
		return OpenResult{OK: false, Message: err.Error()}
	}
	if response.Canceled {
		return OpenResult{OK: true, Message: firstNonEmpty(response.Message, "已取消截图")}
	}
	if os.Getenv("FANCUN_CAPTURE_DEBUG") == "1" {
		log.Printf("native capture response action=%s clipboardWritten=%t renderMs=%d clipboardMs=%d totalMs=%d pngBytes=%d", response.Action, response.ClipboardWritten, response.RenderMS, response.ClipboardMS, response.TotalMS, len(response.PNGBase64))
	}
	result := s.captureNativeSelection(response, policy)
	return OpenResult{OK: result.OK, Message: result.Message}
}

func nativeCaptureRequest(policy ScreenshotPolicy) nativecapture.Request {
	policy = normalizeScreenshotPolicy(policy)
	return nativecapture.Request{
		Command:             "capture",
		AutoCopy:            policy.AutoCopy,
		AutoPin:             policy.AutoPin,
		DirectClipboardCopy: !redactionPolicyEnabled(policy),
		Quality:             policy.Quality,
		SaveDir:             policy.SaveDir,
	}
}


func (s *Service) tryBeginOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.opening {
		return false
	}
	s.opening = true
	return true
}

func (s *Service) finishOpen() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opening = false
}


func (s *Service) captureNativeSelection(response nativecapture.Response, policy ScreenshotPolicy) CaptureResult {
	if !response.OK {
		return CaptureResult{OK: false, Message: firstNonEmpty(response.Message, "原生截图失败")}
	}

	action := normalizeAction(response.Action)
	if action == "ocr" && strings.TrimSpace(response.PNGBase64) == "" {
		return CaptureResult{OK: true, Message: firstNonEmpty(response.Message, "OCR 文本已复制")}
	}
	if action == "color" && response.ClipboardWritten {
		return CaptureResult{OK: true, Message: firstNonEmpty(response.Message, "颜色已复制")}
	}
	if action == "live_pin" {
		return CaptureResult{
			OK:      true,
			Message: firstNonEmpty(response.Message, "已创建实时浮窗"),
			Width:   response.Width,
			Height:  response.Height,
		}
	}
	if action == "record" {
		return CaptureResult{
			OK:      true,
			Message: firstNonEmpty(response.Message, "已进入区域录屏"),
			Width:   response.Width,
			Height:  response.Height,
		}
	}
	if action == "scroll" {
		return CaptureResult{
			OK:      true,
			Message: firstNonEmpty(response.Message, "已开始滚动截图"),
			Width:   response.Width,
			Height:  response.Height,
		}
	}

	shouldPin := action != "qr" && (action == "pin" || policy.AutoPin || response.Pinned)
	pngBytes, err := base64.StdEncoding.DecodeString(response.PNGBase64)
	if err != nil || len(pngBytes) == 0 {
		if !shouldPin && s.nativeClipboardSatisfied(response, action, policy) {
			return CaptureResult{OK: true, Message: firstNonEmpty(response.Message, "已复制截图"), Width: response.Width, Height: response.Height}
		}
		return CaptureResult{OK: false, Message: "原生截图结果无效"}
	}
	width, height := response.Width, response.Height
	if width <= 0 || height <= 0 {
		config, decodeErr := png.DecodeConfig(bytes.NewReader(pngBytes))
		if decodeErr != nil {
			if !shouldPin && s.nativeClipboardSatisfied(response, action, policy) {
				return CaptureResult{OK: true, Message: firstNonEmpty(response.Message, "已复制截图"), Width: response.Width, Height: response.Height}
			}
			return CaptureResult{OK: false, Message: "原生截图尺寸无效"}
		}
		width, height = config.Width, config.Height
	}

	operations := nativeAnnotationOperations(response.Operations)
	shouldCopy := action != "qr" && (action == "copy" || action == "redact_copy" || policy.AutoCopy)
	if action == "qr" && response.ClipboardWritten {
		if s.captures != nil {
			go s.captures.AddPNG(append([]byte(nil), pngBytes...), width, height, "native_overlay_selection", "", actionTags(action, operations, []string{"qr"}))
		}
		return CaptureResult{OK: true, Message: firstNonEmpty(response.Message, "二维码已复制"), Width: width, Height: height}
	}
	if !shouldPin && s.nativeClipboardSatisfied(response, action, policy) {
		go s.persistNativeCopiedSelection(response, policy, append([]byte(nil), pngBytes...), width, height, operations)
		message := firstNonEmpty(response.Message, selectionResultMessage(action, len(operations), ""))
		if action == "copy" && !strings.Contains(message, "复制") {
			message = appendResultMessage(message, "已复制截图")
		}
		return CaptureResult{OK: true, Message: message, Width: width, Height: height}
	}

	if s.captures == nil {
		return CaptureResult{OK: false, Message: "截图历史服务不可用"}
	}

	if response.Pinned && action == "pin" && shouldPin {
		go s.persistNativePinnedSelection(response, policy, append([]byte(nil), pngBytes...), width, height, action, operations, shouldCopy)
		pin := nativePinnedOpenResult(firstNonEmpty(response.NativePinID, "pending"), width, height)
		message := firstNonEmpty(response.Message, selectionResultMessage(action, len(operations), ""))
		message = appendResultMessage(message, "已创建贴图")
		return CaptureResult{
			OK:      true,
			Message: message,
			Width:   width,
			Height:  height,
			Pin:     &pin,
		}
	}

	redactedCount := 0
	if !response.Redacted {
		if redactionPolicy, ok := s.redactionPolicyForActionOnService(action, policy); ok {
			var redactErr error
			pngBytes, redactedCount, redactErr = s.redactSelectionPNG(pngBytes, redactionPolicy)
			if redactErr != nil {
				s.emitRedactionAudit(0, redactErr.Error())
				return CaptureResult{OK: false, Message: "自动打码失败: " + redactErr.Error()}
			}
			s.emitRedactionAudit(redactedCount, "")
		}
	}

	jpegSaveAs := action == "save_as" && isJPEGPath(response.SavedPath)
	if action != "qr" && !jpegSaveAs {
		pngBytes, width, height = optimizeNativePNG(pngBytes, width, height, policy.Quality, !shouldPin)
	}

	sideEffects := []string{}
	if redactedCount > 0 || response.Redacted {
		sideEffects = append(sideEffects, "redacted")
	}
	savedPath := ""
	autoSaveError := ""
	if action == "save_as" {
		savedPath, err = writeExternalScreenshot(response.SavedPath, pngBytes, policy.Quality, false)
		if err != nil {
			return CaptureResult{OK: false, Message: err.Error()}
		}
		sideEffects = append(sideEffects, "save")
		if jpegSaveAs {
			pngBytes, width, height = optimizeNativePNG(pngBytes, width, height, policy.Quality, true)
		}
	} else if action != "qr" && policy.AutoSave {
		autoSavePath, err := autoSavePath(policy, time.Now())
		if err != nil {
			autoSaveError = err.Error()
		} else {
			savedPath, err = writeExternalScreenshot(autoSavePath, pngBytes, policy.Quality, true)
			if err != nil {
				autoSaveError = err.Error()
				savedPath = ""
			} else {
				sideEffects = append(sideEffects, "save")
			}
		}
	}

	if shouldCopy {
		sideEffects = append(sideEffects, "copy")
	}
	if shouldPin {
		sideEffects = append(sideEffects, "pin")
	}
	clipboardWritten := response.ClipboardWritten && (!s.redactionPolicyActive(policy) || response.Redacted || action == "redact_copy")
	if shouldCopy && !clipboardWritten {
		if err := writePNGToClipboard(pngBytes); err != nil {
			return CaptureResult{OK: false, Message: "复制失败: " + err.Error()}
		}
		clipboardWritten = true
	}

	status := s.captures.AddPNG(pngBytes, width, height, "native_overlay_selection", savedPath, actionTags(action, operations, sideEffects))
	if status.LastCaptureError != "" || status.LastSaveError != "" || len(status.Entries) == 0 {
		return CaptureResult{OK: false, Message: firstNonEmpty(status.LastCaptureError, status.LastSaveError, "截图保存失败")}
	}
	entry := status.Entries[0]
	message := firstNonEmpty(response.Message, selectionResultMessage(action, len(operations), autoSaveError))
	if autoSaveError != "" && !strings.Contains(message, autoSaveError) {
		message = appendResultMessage(message, "自动保存失败: "+autoSaveError)
	}
	if redactedCount > 0 {
		message = appendResultMessage(message, "已打码")
	}
	result := CaptureResult{
		OK:        true,
		Message:   message,
		CaptureID: entry.ID,
		ImagePath: entry.ImagePath,
		SavedPath: entry.SavedPath,
		Width:     entry.Width,
		Height:    entry.Height,
	}

	if shouldCopy {
		if clipboardWritten {
			if action == "copy" {
				result.Message = appendResultMessage(result.Message, "已复制截图")
			} else if policy.AutoCopy || action == "redact_copy" {
				result.Message = appendResultMessage(result.Message, "已复制")
			}
		} else if err := writeImageToClipboard(entry.ImagePath); err != nil {
			result.OK = false
			result.Message = "已保存截图，复制失败: " + err.Error()
		} else if action == "copy" {
			result.Message = appendResultMessage(result.Message, "已复制截图")
		} else if policy.AutoCopy {
			result.Message = appendResultMessage(result.Message, "已复制")
		}
	}
	if shouldPin {
		if response.Pinned {
			pin := nativePinnedOpenResult(entry.ID, width, height)
			result.Pin = &pin
			if action == "pin" {
				result.Message = appendResultMessage(result.Message, "已创建贴图")
			} else if policy.AutoPin || response.Pinned {
				result.Message = appendResultMessage(result.Message, "已贴图")
			}
		} else if s.pins == nil {
			result.OK = false
			result.Message = "已保存截图，但贴图服务不可用"
		} else {
			pin := s.openPinnedSelection(entry.ID, nativeResponseSelection(response, width, height), nativePinRequest(response, action))
			result.Pin = &pin
			if pin.OK {
				if action == "pin" {
					result.Message = appendResultMessage(result.Message, "已创建贴图")
				} else if policy.AutoPin || response.Pinned {
					result.Message = appendResultMessage(result.Message, "已贴图")
				}
			} else {
				result.OK = false
				result.Message = "已保存截图，贴图失败: " + pin.Message
			}
		}
	}

	if action == "qr" {
		qr := qrscan.DecodeImagePath(entry.ImagePath)
		qr.Source = "capture_overlay"
		qr.CaptureID = entry.ID
		qr.ImagePath = entry.ImagePath
		qr.Width = entry.Width
		qr.Height = entry.Height
		result.QR = &qr
		if qr.OK {
			result.Message = "已识别二维码"
			if strings.TrimSpace(qr.Text) != "" {
				if err := writeTextToClipboard(qr.Text); err != nil {
					result.Message = "已识别二维码，复制失败: " + err.Error()
				} else {
					result.Message = "二维码已复制"
				}
			}
		} else {
			result.OK = false
			result.Message = qr.Error
		}
	}
	return result
}

func (s *Service) nativeClipboardSatisfied(response nativecapture.Response, action string, policy ScreenshotPolicy) bool {
	if !response.ClipboardWritten {
		return false
	}
	if action == "redact_copy" || (action == "copy" && response.Redacted) {
		return true
	}
	return action == "copy" && !s.redactionPolicyActive(policy)
}

func (s *Service) persistNativeCopiedSelection(response nativecapture.Response, policy ScreenshotPolicy, pngBytes []byte, width int, height int, operations []AnnotationOperation) {
	if s.captures == nil || len(pngBytes) == 0 {
		return
	}
	pngBytes, width, height = optimizeNativePNG(pngBytes, width, height, policy.Quality, true)
	savedPath := ""
	action := normalizeAction(response.Action)
	sideEffects := []string{"copy"}
	if action == "redact_copy" || response.Redacted {
		sideEffects = append(sideEffects, "redacted")
	}
	if policy.AutoSave {
		if autoSavePath, err := autoSavePath(policy, time.Now()); err == nil {
			if path, err := writeExternalScreenshot(autoSavePath, pngBytes, policy.Quality, true); err == nil {
				savedPath = path
				sideEffects = append(sideEffects, "save")
			}
		}
	}
	s.captures.AddPNG(pngBytes, width, height, "native_overlay_selection", savedPath, actionTags(action, operations, sideEffects))
}

func (s *Service) persistNativePinnedSelection(response nativecapture.Response, policy ScreenshotPolicy, pngBytes []byte, width int, height int, action string, operations []AnnotationOperation, shouldCopy bool) {
	redactedCount := 0
	if !response.Redacted {
		if redactionPolicy, ok := s.redactionPolicyForActionOnService(action, policy); ok {
			redacted, count, err := s.redactSelectionPNG(pngBytes, redactionPolicy)
			if err != nil {
				s.emitRedactionAudit(0, err.Error())
				log.Printf("persistNativePinnedSelection blocked (fail-closed): %v", err)
				return
			}
			pngBytes = redacted
			redactedCount = count
			s.emitRedactionAudit(redactedCount, "")
		}
	}

	pngBytes, width, height = optimizeNativePNG(pngBytes, width, height, policy.Quality, true)
	sideEffects := []string{"pin"}
	if redactedCount > 0 || response.Redacted {
		sideEffects = append(sideEffects, "redacted")
	}
	savedPath := ""
	if action != "qr" && policy.AutoSave {
		if autoSavePath, err := autoSavePath(policy, time.Now()); err == nil {
			if path, err := writeExternalScreenshot(autoSavePath, pngBytes, policy.Quality, true); err == nil {
				savedPath = path
				sideEffects = append(sideEffects, "save")
			}
		}
	}
	if shouldCopy {
		sideEffects = append(sideEffects, "copy")
	}

	status := s.captures.AddPNG(pngBytes, width, height, "native_overlay_selection", savedPath, actionTags(action, operations, sideEffects))
	if shouldCopy && !response.ClipboardWritten && len(status.Entries) > 0 {
		_ = writeImageToClipboard(status.Entries[0].ImagePath)
	}
}

func nativePinnedOpenResult(nativeID string, width int, height int) pinnedimage.OpenResult {
	return pinnedimage.OpenResult{
		OK:      true,
		Message: "已创建贴图",
		PinID:   "native-" + strings.TrimSpace(nativeID),
		Title:   "截图贴图",
		Width:   width,
		Height:  height,
	}
}

func (s *Service) handleNativePinAction(request nativecapture.PinActionRequest) nativecapture.PinActionResponse {
	switch strings.TrimSpace(strings.ToLower(request.Action)) {
	case "ocr_text":
		provider := s.ocrProvider()
		if provider == nil {
			return nativecapture.PinActionResponse{OK: false, Message: "OCR 服务不可用"}
		}
		result := provider.RecognizeImagePath(request.ImagePath)
		if !result.OK {
			return nativecapture.PinActionResponse{OK: false, Message: firstNonEmpty(result.Error, "OCR 识别失败")}
		}
		return nativecapture.PinActionResponse{OK: true, Message: "OCR 已完成", Text: strings.TrimSpace(result.Text)}
	case "redact_copy":
		return s.handleNativeRedactCopyAction(request)
	case "qr_copy":
		return s.handleNativeQRCopyAction(request)
	case "scroll_save":
		return s.handleNativeScrollSaveAction(request)
	case "pin_image":
		return s.handleNativePinImageAction(request)
	default:
		return nativecapture.PinActionResponse{OK: false, Message: "不支持的贴图动作"}
	}
}

func (s *Service) handleNativePinImageAction(request nativecapture.PinActionRequest) nativecapture.PinActionResponse {
	if s.pins == nil {
		return nativecapture.PinActionResponse{OK: false, Message: "贴图服务不可用"}
	}
	captureID := strings.TrimSpace(request.CaptureID)
	width, height := request.Width, request.Height
	if captureID == "" {
		imagePath := strings.TrimSpace(request.ImagePath)
		if imagePath == "" {
			return nativecapture.PinActionResponse{OK: false, Message: "缺少贴图图片数据"}
		}
		if s.captures == nil {
			return nativecapture.PinActionResponse{OK: false, Message: "截图历史服务不可用"}
		}
		pngBytes, err := os.ReadFile(imagePath)
		if err != nil || len(pngBytes) == 0 {
			if err == nil {
				err = errors.New("贴图图片数据为空")
			}
			return nativecapture.PinActionResponse{OK: false, Message: "读取贴图图片失败: " + err.Error()}
		}
		config, err := png.DecodeConfig(bytes.NewReader(pngBytes))
		if err != nil || config.Width <= 0 || config.Height <= 0 {
			return nativecapture.PinActionResponse{OK: false, Message: "贴图图片尺寸无效"}
		}
		width, height = config.Width, config.Height
		policy := s.screenshotPolicy()
		pngBytes, width, height = optimizeNativePNG(pngBytes, width, height, policy.Quality, false)
		status := s.captures.AddPNG(pngBytes, width, height, "native_pin_action", "", []string{"overlay", "pin"})
		if status.LastCaptureError != "" || status.LastSaveError != "" || len(status.Entries) == 0 {
			return nativecapture.PinActionResponse{OK: false, Message: firstNonEmpty(status.LastCaptureError, status.LastSaveError, "保存贴图图片失败")}
		}
		captureID = status.Entries[0].ID
	}
	selection := image.Rect(request.X, request.Y, request.X+max(1, width), request.Y+max(1, height))
	pin := s.openPinnedSelection(captureID, selection, SelectionRequest{Action: "pin"})
	if !pin.OK {
		return nativecapture.PinActionResponse{OK: false, Message: firstNonEmpty(pin.Message, "创建贴图失败"), CaptureID: captureID}
	}
	return nativecapture.PinActionResponse{
		OK:        true,
		Message:   "已创建贴图",
		CaptureID: captureID,
		Width:     width,
		Height:    height,
	}
}

func (s *Service) handleNativeScrollSaveAction(request nativecapture.PinActionRequest) nativecapture.PinActionResponse {
	imagePath := strings.TrimSpace(request.ImagePath)
	if imagePath == "" {
		return nativecapture.PinActionResponse{OK: false, Message: "缺少滚动截图数据"}
	}
	pngBytes, err := os.ReadFile(imagePath)
	if err != nil || len(pngBytes) == 0 {
		if err == nil {
			err = errors.New("滚动截图数据为空")
		}
		return nativecapture.PinActionResponse{OK: false, Message: "读取滚动截图失败: " + err.Error()}
	}
	config, err := png.DecodeConfig(bytes.NewReader(pngBytes))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return nativecapture.PinActionResponse{OK: false, Message: "滚动截图尺寸无效"}
	}

	policy := s.screenshotPolicy()
	width, height := config.Width, config.Height
	redactedCount := 0
	redactionActive := false
	if redactionPolicy, ok := s.redactionPolicyForActionOnService("scroll", policy); ok {
		redactionActive = true
		redacted, count, redactErr := s.redactSelectionPNG(pngBytes, redactionPolicy)
		if redactErr != nil {
			s.emitRedactionAudit(0, redactErr.Error())
			return nativecapture.PinActionResponse{OK: false, Message: "自动打码失败: " + redactErr.Error()}
		}
		pngBytes = redacted
		redactedCount = count
		s.emitRedactionAudit(redactedCount, "")
	}
	pngBytes, width, height = optimizeNativePNG(pngBytes, width, height, policy.Quality, true)

	savedPath := ""
	tags := []string{"overlay", "scroll", "copy"}
	if redactedCount > 0 {
		tags = appendUnique(tags, "redacted")
		if err := writePNGToClipboard(pngBytes); err != nil {
			return nativecapture.PinActionResponse{OK: false, Message: "打码滚动截图复制失败: " + err.Error()}
		}
	} else if redactionActive {
		_ = writePNGToClipboard(pngBytes)
	}
	if policy.AutoSave {
		if targetPath, err := autoSavePath(policy, time.Now()); err == nil {
			if path, err := writeExternalScreenshot(targetPath, pngBytes, policy.Quality, true); err == nil {
				savedPath = path
				tags = appendUnique(tags, "save")
			}
		}
	}
	captureID := ""
	if s.captures != nil {
		status := s.captures.AddPNG(append([]byte(nil), pngBytes...), width, height, "native_scroll_capture", savedPath, tags)
		if len(status.Entries) > 0 {
			captureID = status.Entries[0].ID
		}
	}
	message := "已保存滚动截图"
	if redactedCount > 0 {
		message = "已打码保存滚动截图"
	}
	return nativecapture.PinActionResponse{
		OK:               true,
		Message:          message,
		CaptureID:        captureID,
		Width:            width,
		Height:           height,
		ClipboardWritten: true,
	}
}

func (s *Service) handleNativeRedactCopyAction(request nativecapture.PinActionRequest) nativecapture.PinActionResponse {
	imagePath := strings.TrimSpace(request.ImagePath)
	if imagePath == "" {
		return nativecapture.PinActionResponse{OK: false, Message: "缺少截图数据"}
	}
	pngBytes, err := os.ReadFile(imagePath)
	if err != nil || len(pngBytes) == 0 {
		if err == nil {
			err = errors.New("截图数据为空")
		}
		return nativecapture.PinActionResponse{OK: false, Message: "读取截图失败: " + err.Error()}
	}

	policy := s.screenshotPolicy()
	policy.AutoRedact = true
	pngBytes, redactedCount, err := s.redactSelectionPNG(pngBytes, policy)
	if err != nil {
		s.emitRedactionAudit(0, err.Error())
		return nativecapture.PinActionResponse{OK: false, Message: "自动打码失败: " + err.Error()}
	}
	s.emitRedactionAudit(redactedCount, "")
	pngBytes, width, height := optimizeNativePNG(pngBytes, 0, 0, policy.Quality, true)
	if err := writePNGToClipboard(pngBytes); err != nil {
		return nativecapture.PinActionResponse{OK: false, Message: "复制失败: " + err.Error()}
	}

	if width <= 0 || height <= 0 {
		config, err := png.DecodeConfig(bytes.NewReader(pngBytes))
		if err != nil {
			return nativecapture.PinActionResponse{OK: false, Message: "读取打码截图尺寸失败: " + err.Error()}
		}
		width, height = config.Width, config.Height
	}
	message := "已复制截图"
	if redactedCount > 0 {
		message = "已打码复制"
	}
	return nativecapture.PinActionResponse{
		OK:               true,
		Message:          message,
		PNGBase64:        base64.StdEncoding.EncodeToString(pngBytes),
		Width:            width,
		Height:           height,
		ClipboardWritten: true,
	}
}

func (s *Service) handleNativeQRCopyAction(request nativecapture.PinActionRequest) nativecapture.PinActionResponse {
	imagePath := strings.TrimSpace(request.ImagePath)
	if imagePath == "" {
		return nativecapture.PinActionResponse{OK: false, Message: "缺少截图数据"}
	}
	qr := qrscan.DecodeImagePath(imagePath)
	if !qr.OK {
		return nativecapture.PinActionResponse{OK: false, Message: firstNonEmpty(qr.Error, "未识别到二维码")}
	}
	text := strings.TrimSpace(qr.Text)
	if text == "" {
		return nativecapture.PinActionResponse{OK: false, Message: "未识别到二维码"}
	}
	if err := writeTextToClipboard(text); err != nil {
		return nativecapture.PinActionResponse{OK: false, Message: "复制失败: " + err.Error()}
	}
	return nativecapture.PinActionResponse{
		OK:               true,
		Message:          "二维码已复制",
		Text:             text,
		ClipboardWritten: true,
	}
}

func nativeResponseSelection(response nativecapture.Response, width int, height int) image.Rectangle {
	x, y := response.X, response.Y
	return image.Rect(x, y, x+width, y+height)
}

func nativePinRequest(response nativecapture.Response, action string) SelectionRequest {
	return SelectionRequest{
		Action:        action,
		PinPositioned: response.PinPositioned,
		PinX:          response.PinX,
		PinY:          response.PinY,
	}
}

func nativeAnnotationOperations(operations []nativecapture.AnnotationOperation) []AnnotationOperation {
	if len(operations) == 0 {
		return nil
	}
	result := make([]AnnotationOperation, 0, len(operations))
	for _, operation := range operations {
		points := make([]AnnotationPoint, 0, len(operation.Points))
		for _, point := range operation.Points {
			points = append(points, AnnotationPoint{X: point.X, Y: point.Y})
		}
		result = append(result, AnnotationOperation{
			Kind:        operation.Kind,
			X:           operation.X,
			Y:           operation.Y,
			Width:       operation.Width,
			Height:      operation.Height,
			EndX:        operation.EndX,
			EndY:        operation.EndY,
			Color:       operation.Color,
			StrokeWidth: operation.StrokeWidth,
			PixelSize:   operation.PixelSize,
			Points:      points,
			Text:        operation.Text,
			FontSize:    operation.FontSize,
			Number:      operation.Number,
		})
	}
	return result
}

func (s *Service) openPinnedSelection(captureID string, selection image.Rectangle, request SelectionRequest) pinnedimage.OpenResult {
	if request.PinPositioned {
		if positioned, ok := s.pins.(PositionedPinService); ok {
			return positioned.OpenCaptureAt(captureID, request.PinX, request.PinY)
		}
		return s.pins.OpenCapture(captureID)
	}
	physX, physY := selection.Min.X, selection.Min.Y
	dipX, dipY := physX, physY
	s.mu.RLock()
	attached := s.attached
	s.mu.RUnlock()
	if attached {
		point := displayPointForNative(mygo.Point{X: physX, Y: physY})
		dipX, dipY = point.X, point.Y
	}
	if physical, ok := s.pins.(PhysicalPositionedPinService); ok {
		return physical.OpenCaptureAtPhysical(captureID, dipX, dipY, physX, physY)
	}
	if positioned, ok := s.pins.(PositionedPinService); ok {
		return positioned.OpenCaptureAt(captureID, dipX, dipY)
	}
	return s.pins.OpenCapture(captureID)
}

func (s *Service) screenshotPolicy() ScreenshotPolicy {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return normalizeScreenshotPolicy(s.policy)
}

func (s *Service) ocrProvider() OCRProvider {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ocr
}

func shouldRedactSelection(action string, policy ScreenshotPolicy) bool {
	switch action {
	case "qr":
		return false
	case "redact_copy":
		return true
	default:
		return policy.AutoRedact
	}
}

func redactionPolicyForAction(action string, policy ScreenshotPolicy) (ScreenshotPolicy, bool) {
	policy = normalizeScreenshotPolicy(policy)
	if action == "redact_copy" {
		policy.AutoRedact = true
	}
	return policy, shouldRedactSelection(action, policy) && redactionPolicyEnabled(policy)
}

func redactionPolicyEnabled(policy ScreenshotPolicy) bool {
	policy = normalizeScreenshotPolicy(policy)
	return policy.AutoRedact && (policy.RedactPhones || len(policy.RedactKeywords) > 0)
}

func (s *Service) redactSelectionPNG(data []byte, policy ScreenshotPolicy) ([]byte, int, error) {
	policy = normalizeScreenshotPolicy(policy)
	if !s.redactionPolicyActive(policy) {
		return data, 0, nil
	}
	rects, missingGeometry, err := s.redactionRectsForPNG(data, policy)
	if err != nil {
		return nil, 0, err
	}
	if missingGeometry {
		return nil, 0, errors.New("OCR 未返回可打码位置")
	}
	return applyRedactionRectsToPNG(data, rects)
}

func (s *Service) redactionRectsForPNG(data []byte, policy ScreenshotPolicy) ([]image.Rectangle, bool, error) {
	return redactionRectsForImageWithProvider(data, s.ocrProvider(), policy, s.getSensitiveMatcher())
}

// RedactImageBytesWithOCR is the shared Fail-Closed visual image redaction pipeline used
// by both screenshot redaction and workdocs image/right-click redaction. It re-encodes
// input PNG/JPEG/GIF bytes to clean metadata-free PNG, runs OCR region recognition,
// matches spans via the unified matcher, and fails closed if OCR fails or lacks geometry.
func RedactImageBytesWithOCR(imgBytes []byte, provider OCRProvider, matcher SensitiveMatcherFunc) ([]byte, int, error) {
	if provider == nil {
		return nil, 0, errors.New("OCR 服务未配置或不可用")
	}
	decoded, _, err := image.Decode(bytes.NewReader(imgBytes))
	if err != nil {
		return nil, 0, fmt.Errorf("解码图片失败: %w", err)
	}
	rgba := imageToRGBA(decoded)
	cleanPNG, err := encodeOpaqueBestPNG(rgba)
	if err != nil {
		return nil, 0, fmt.Errorf("重编码图片失败: %w", err)
	}
	policy := ScreenshotPolicy{AutoRedact: true, RedactPhones: true}
	rects, missingGeometry, err := redactionRectsForImageWithProvider(cleanPNG, provider, policy, matcher)
	if err != nil {
		return nil, 0, err
	}
	if missingGeometry {
		return nil, 0, errors.New("识图未返回文字位置，为避免原图外泄已自动拦截")
	}
	return applyRedactionRectsToPNG(cleanPNG, rects)
}

func imageToRGBA(src image.Image) *image.RGBA {
	if rgba, ok := src.(*image.RGBA); ok {
		out := image.NewRGBA(rgba.Bounds())
		copy(out.Pix, rgba.Pix)
		return out
	}
	b := src.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			out.Set(x, y, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return out
}

func redactionRectsForImageWithProvider(data []byte, provider OCRProvider, policy ScreenshotPolicy, extraMatcher SensitiveMatcherFunc) ([]image.Rectangle, bool, error) {
	if provider == nil {
		return nil, false, errors.New("OCR 服务不可用")
	}
	temp, err := os.CreateTemp("", "fancun-capture-redact-*.png")
	if err != nil {
		return nil, false, err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return nil, false, err
	}
	if err := temp.Close(); err != nil {
		return nil, false, err
	}

	result := provider.RecognizeImageRegions(tempPath)
	if !result.OK {
		return nil, false, errors.New(firstNonEmpty(result.Error, "OCR 识别失败"))
	}
	rects, missingGeometry := redactionRectsWithMatcher(result, policy, extraMatcher)
	return rects, missingGeometry, nil
}

func applyRedactionRectsToPNG(data []byte, rects []image.Rectangle) ([]byte, int, error) {
	if len(rects) == 0 {
		return data, 0, nil
	}
	img, err := decodePNGToRGBA(data)
	if err != nil {
		return nil, 0, err
	}
	for _, rect := range rects {
		redactTextRect(img, rect)
	}
	encoded, err := encodeOpaqueBestPNG(img)
	if err != nil {
		return nil, 0, err
	}
	return encoded, len(rects), nil
}

func redactionRects(result ocr.Result, policy ScreenshotPolicy) ([]image.Rectangle, bool) {
	return redactionRectsWithMatcher(result, policy, nil)
}

func redactionRectsWithMatcher(result ocr.Result, policy ScreenshotPolicy, extraMatcher SensitiveMatcherFunc) ([]image.Rectangle, bool) {
	rects := []image.Rectangle{}
	missingGeometry := false
	lines := make([]redactionOCRLine, 0, len(result.Lines))
	for _, line := range result.Lines {
		lineText := strings.TrimSpace(line.Text)
		matches := redactionMatchesWithMatcher(lineText, policy, extraMatcher)
		rect := ocrRectToImageRect(line.Rect)
		if lineText != "" && !rect.Empty() {
			lines = append(lines, redactionOCRLine{text: lineText, rect: rect})
		}
		if len(matches) == 0 {
			continue
		}
		if rect.Empty() {
			missingGeometry = true
			continue
		}
		for _, match := range matches {
			rects = appendUniqueRect(rects, textSegmentRect(rect, lineText, match.start, match.end))
		}
	}
	rects = appendCrossLineKeywordRects(rects, lines, policy.RedactKeywords)
	rects = appendCrossLineMatcherRects(rects, lines, extraMatcher)
	if len(result.Lines) == 0 && len(redactionMatchesWithMatcher(result.Text, policy, extraMatcher)) > 0 {
		missingGeometry = true
	}
	return rects, missingGeometry
}

type redactionOCRLine struct {
	text string
	rect image.Rectangle
}

func lineNeedsRedaction(text string, policy ScreenshotPolicy) bool {
	return len(redactionMatches(text, policy)) > 0
}

type textMatchRange struct {
	start int
	end   int
}

type mappedOCRRune struct {
	line   int
	offset int
}

type lineMatchRange struct {
	line  int
	start int
	end   int
}

func redactionMatches(text string, policy ScreenshotPolicy) []textMatchRange {
	return redactionMatchesWithMatcher(text, policy, nil)
}

func redactionMatchesWithMatcher(text string, policy ScreenshotPolicy, extraMatcher SensitiveMatcherFunc) []textMatchRange {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	matches := []textMatchRange{}
	if policy.RedactPhones {
		matches = append(matches, phoneMatchRanges(text)...)
	}
	for _, keyword := range policy.RedactKeywords {
		matches = append(matches, keywordMatchRanges(text, keyword)...)
	}
	if extraMatcher != nil {
		for _, sp := range extraMatcher(text) {
			if sp.Start < 0 || sp.End <= sp.Start || sp.End > len(text) {
				continue
			}
			runeStart := len([]rune(text[:sp.Start]))
			runeEnd := runeStart + len([]rune(text[sp.Start:sp.End]))
			if runeEnd > runeStart {
				matches = append(matches, textMatchRange{start: runeStart, end: runeEnd})
			}
		}
	}
	return mergeTextMatchRanges(matches)
}

func keywordMatchRanges(text string, keyword string) []textMatchRange {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil
	}
	textRunes := []rune(strings.ToLower(text))
	keywordRunes := []rune(strings.ToLower(keyword))
	if len(keywordRunes) == 0 || len(keywordRunes) > len(textRunes) {
		return nil
	}
	matches := []textMatchRange{}
	for i := 0; i <= len(textRunes)-len(keywordRunes); i++ {
		matched := true
		for j := range keywordRunes {
			if textRunes[i+j] != keywordRunes[j] {
				matched = false
				break
			}
		}
		if matched {
			matches = append(matches, textMatchRange{start: i, end: i + len(keywordRunes)})
			i += len(keywordRunes) - 1
		}
	}
	return matches
}

func appendCrossLineKeywordRects(rects []image.Rectangle, lines []redactionOCRLine, keywords []string) []image.Rectangle {
	if len(lines) < 2 || len(keywords) == 0 {
		return rects
	}
	for _, keyword := range keywords {
		keyword = strings.TrimSpace(keyword)
		if keyword == "" {
			continue
		}
		for startLine := range lines {
			combined := []rune{}
			mapping := []mappedOCRRune{}
			for lineIndex := startLine; lineIndex < len(lines) && lineIndex < startLine+4; lineIndex++ {
				if lineIndex > startLine && !ocrLineRectsAdjacent(lines[lineIndex-1].rect, lines[lineIndex].rect) {
					break
				}
				lineRunes := []rune(lines[lineIndex].text)
				for offset, r := range lineRunes {
					combined = append(combined, r)
					mapping = append(mapping, mappedOCRRune{line: lineIndex, offset: offset})
				}
				if lineIndex == startLine {
					continue
				}
				for _, match := range keywordMatchRanges(string(combined), keyword) {
					rects = appendCrossLineMatchRects(rects, lines, mapping, match)
				}
			}
		}
	}
	return rects
}

func appendCrossLineMatcherRects(rects []image.Rectangle, lines []redactionOCRLine, extraMatcher SensitiveMatcherFunc) []image.Rectangle {
	if len(lines) < 2 || extraMatcher == nil {
		return rects
	}
	for start := 0; start < len(lines); {
		end := start + 1
		for end < len(lines) && ocrLineRectsAdjacent(lines[end-1].rect, lines[end].rect) {
			end++
		}
		if end-start >= 2 {
			combined := make([]rune, 0, 128)
			mapping := make([]mappedOCRRune, 0, 128)
			for idx := start; idx < end; idx++ {
				lineRunes := []rune(lines[idx].text)
				if len(lineRunes) == 0 {
					continue
				}
				if len(combined) > 0 && isASCIIAlphaNumRune(combined[len(combined)-1]) && isASCIIAlphaNumRune(lineRunes[0]) {
					combined = append(combined, ' ')
					mapping = append(mapping, mappedOCRRune{line: -1, offset: -1})
				}
				for offset, r := range lineRunes {
					combined = append(combined, r)
					mapping = append(mapping, mappedOCRRune{line: idx, offset: offset})
				}
			}
			combinedText := string(combined)
			for _, sp := range extraMatcher(combinedText) {
				if sp.Start < 0 || sp.End <= sp.Start || sp.End > len(combinedText) {
					continue
				}
				runeStart := len([]rune(combinedText[:sp.Start]))
				runeEnd := runeStart + len([]rune(combinedText[sp.Start:sp.End]))
				if runeEnd > runeStart {
					rects = appendCrossLineMatchRects(rects, lines, mapping, textMatchRange{start: runeStart, end: runeEnd})
				}
			}
		}
		start = end
	}
	return rects
}

func isASCIIAlphaNumRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func appendCrossLineMatchRects(rects []image.Rectangle, lines []redactionOCRLine, mapping []mappedOCRRune, match textMatchRange) []image.Rectangle {
	if match.start < 0 || match.start >= len(mapping) || match.end <= match.start {
		return rects
	}
	if match.end > len(mapping) {
		match.end = len(mapping)
	}
	ranges := []lineMatchRange{}
	for index := match.start; index < match.end; index++ {
		position := mapping[index]
		if position.line < 0 {
			continue
		}
		if len(ranges) == 0 || ranges[len(ranges)-1].line != position.line {
			ranges = append(ranges, lineMatchRange{line: position.line, start: position.offset, end: position.offset + 1})
			continue
		}
		current := &ranges[len(ranges)-1]
		if position.offset < current.start {
			current.start = position.offset
		}
		if position.offset+1 > current.end {
			current.end = position.offset + 1
		}
	}
	if len(ranges) < 2 {
		return rects
	}
	for _, item := range ranges {
		if item.line < 0 || item.line >= len(lines) {
			continue
		}
		line := lines[item.line]
		rects = appendUniqueRect(rects, textSegmentRect(line.rect, line.text, item.start, item.end))
	}
	return rects
}

func ocrLineRectsAdjacent(a image.Rectangle, b image.Rectangle) bool {
	if a.Empty() || b.Empty() {
		return false
	}
	minHeight := max(1, min(a.Dy(), b.Dy()))
	lineHeight := max(a.Dy(), b.Dy())
	xOverlap := intervalOverlap(a.Min.X, a.Max.X, b.Min.X, b.Max.X)
	yOverlap := intervalOverlap(a.Min.Y, a.Max.Y, b.Min.Y, b.Max.Y)
	horizontalGap := b.Min.X - a.Max.X
	verticalGap := b.Min.Y - a.Max.Y
	sameTextRow := yOverlap*2 >= minHeight && b.Min.X >= a.Min.X-lineHeight && horizontalGap <= max(lineHeight*4, 24)
	nextWrappedRow := b.Min.Y >= a.Min.Y-lineHeight && verticalGap <= max(lineHeight*3, 24) && xOverlap*3 >= min(a.Dx(), b.Dx())
	return sameTextRow || nextWrappedRow
}

func intervalOverlap(aMin int, aMax int, bMin int, bMax int) int {
	overlap := min(aMax, bMax) - max(aMin, bMin)
	if overlap < 0 {
		return 0
	}
	return overlap
}

func phoneMatchRanges(text string) []textMatchRange {
	runes := []rune(text)
	matches := []textMatchRange{}
	for i := 0; i < len(runes); i++ {
		if !isASCIIDigit(runes[i]) {
			continue
		}
		var digits strings.Builder
		end := i
		for j := i; j < len(runes) && digits.Len() < 11; j++ {
			r := runes[j]
			if isASCIIDigit(r) {
				digits.WriteRune(r)
				end = j + 1
				continue
			}
			if (r == ' ' || r == '-' || r == '\t') && digits.Len() > 0 {
				end = j + 1
				continue
			}
			break
		}
		if digits.Len() == 11 && mobilePhonePattern.MatchString(digits.String()) {
			matches = append(matches, textMatchRange{start: i, end: end})
			i = end - 1
		}
	}
	return matches
}

func isASCIIDigit(r rune) bool {
	return r >= '0' && r <= '9'
}

func mergeTextMatchRanges(matches []textMatchRange) []textMatchRange {
	if len(matches) <= 1 {
		return matches
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].start == matches[j].start {
			return matches[i].end < matches[j].end
		}
		return matches[i].start < matches[j].start
	})
	merged := []textMatchRange{matches[0]}
	for _, match := range matches[1:] {
		last := &merged[len(merged)-1]
		if match.start <= last.end {
			if match.end > last.end {
				last.end = match.end
			}
			continue
		}
		merged = append(merged, match)
	}
	return merged
}

func ocrRectToImageRect(rect ocr.Rect) image.Rectangle {
	return image.Rect(rect.X, rect.Y, rect.X+rect.Width, rect.Y+rect.Height)
}

func textSegmentRect(lineRect image.Rectangle, text string, start int, end int) image.Rectangle {
	runes := []rune(text)
	total := len(runes)
	if total == 0 {
		return lineRect
	}
	start = clampInt(start, 0, total-1, 0)
	end = clampInt(end, start+1, total, start+1)
	adv := ocr.ComputeRuneAdvances(runes)
	width := float64(lineRect.Dx())
	left := lineRect.Min.X + int(math.Floor(width*adv[start]))
	right := lineRect.Min.X + int(math.Ceil(width*adv[end]))
	if right <= left {
		right = left + max(4, lineRect.Dx()/max(1, total))
	}
	return image.Rect(left, lineRect.Min.Y, min(right, lineRect.Max.X), lineRect.Max.Y)
}

func appendUniqueRect(rects []image.Rectangle, rect image.Rectangle) []image.Rectangle {
	for _, item := range rects {
		if item == rect {
			return rects
		}
	}
	return append(rects, rect)
}

func decodePNGToRGBA(data []byte) (*image.RGBA, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("截图打码解码失败: %w", err)
	}
	rgba := image.NewRGBA(img.Bounds())
	draw.Draw(rgba, rgba.Bounds(), img, img.Bounds().Min, draw.Src)
	return rgba, nil
}

func redactTextRect(img *image.RGBA, rect image.Rectangle) {
	rect = rect.Inset(-4).Intersect(img.Bounds())
	if rect.Empty() {
		return
	}
	draw.Draw(img, rect, &image.Uniform{C: color.RGBA{R: 24, G: 26, B: 30, A: 255}}, image.Point{}, draw.Src)
}

func displayPointForNative(point mygo.Point) mygo.Point {
	if !mygo.App.IsReady() {
		return point
	}
	displays := mygo.Screen.Displays()
	if len(displays) == 0 {
		return point
	}
	return physicalToDIPPoint(displays, point)
}

func physicalToDIPPoint(displays []mygo.Display, point mygo.Point) mygo.Point {
	if len(displays) == 0 {
		return point
	}
	// In MyGo's mixed-DPI screen space, display origins are anchored at
	// originPhys / minScale while each display's interior uses its own ScaleFactor.
	minScale := math.MaxFloat64
	for i := range displays {
		sc := displays[i].ScaleFactor
		if sc <= 0 {
			sc = 1
		}
		if sc < minScale {
			minScale = sc
		}
	}
	if minScale <= 0 || minScale == math.MaxFloat64 {
		minScale = 1
	}

	var best *mygo.Display
	var bestPhysX, bestPhysY, bestScale float64
	bestDist := math.MaxFloat64
	for i := range displays {
		d := &displays[i]
		scale := d.ScaleFactor
		if scale <= 0 {
			scale = 1
		}
		physX := float64(d.Bounds.X) * minScale
		physY := float64(d.Bounds.Y) * minScale
		physW := float64(d.Bounds.Width) * scale
		physH := float64(d.Bounds.Height) * scale
		if float64(point.X) >= physX && float64(point.X) < physX+physW && float64(point.Y) >= physY && float64(point.Y) < physY+physH {
			best = d
			bestPhysX, bestPhysY, bestScale = physX, physY, scale
			break
		}
		dx := math.Max(math.Max(physX-float64(point.X), 0), float64(point.X)-(physX+physW))
		dy := math.Max(math.Max(physY-float64(point.Y), 0), float64(point.Y)-(physY+physH))
		if dist := dx*dx + dy*dy; dist < bestDist {
			bestDist = dist
			best = d
			bestPhysX, bestPhysY, bestScale = physX, physY, scale
		}
	}
	if best == nil {
		return point
	}
	return mygo.Point{
		X: best.Bounds.X + int(math.Round((float64(point.X)-bestPhysX)/bestScale)),
		Y: best.Bounds.Y + int(math.Round((float64(point.Y)-bestPhysY)/bestScale)),
	}
}

func normalizeAction(action string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "copy", "clipboard":
		return "copy"
	case "redact_copy", "redacted_copy":
		return "redact_copy"
	case "pin":
		return "pin"
	case "live_pin", "pip":
		return "live_pin"
	case "record", "region_record":
		return "record"
	case "scroll", "scroll_capture":
		return "scroll"
	case "qr":
		return "qr"
	case "ocr":
		return "ocr"
	case "color":
		return "color"
	case "save_as":
		return "save_as"
	default:
		return "capture"
	}
}

func actionTags(action string, operations []AnnotationOperation, sideEffects []string) []string {
	tags := []string{"overlay", "selection"}
	if action != "capture" {
		tags = appendUnique(tags, action)
	}
	for _, sideEffect := range sideEffects {
		tags = appendUnique(tags, sideEffect)
	}
	if len(operations) > 0 {
		tags = appendUnique(tags, "annotated")
	}
	for _, operation := range operations {
		tags = appendUnique(tags, normalizeOperationKind(operation.Kind))
	}
	return tags
}

func appendUnique(items []string, value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return items
	}
	for _, item := range items {
		if item == value {
			return items
		}
	}
	return append(items, value)
}

func normalizeScreenshotPolicy(policy ScreenshotPolicy) ScreenshotPolicy {
	policy.SaveDir = strings.TrimSpace(policy.SaveDir)
	policy.FilenameTemplate = strings.TrimSpace(policy.FilenameTemplate)
	if policy.FilenameTemplate == "" {
		policy.FilenameTemplate = "fancun_{date}_{time}"
	}
	policy.Quality = normalizeScreenshotQuality(policy.Quality)
	policy.RedactKeywords = cleanStringList(policy.RedactKeywords)
	return policy
}

func cleanStringList(items []string) []string {
	seen := map[string]bool{}
	result := []string{}
	for _, item := range items {
		text := strings.TrimSpace(item)
		if text == "" {
			continue
		}
		key := strings.ToLower(text)
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, text)
	}
	return result
}

func autoSavePath(policy ScreenshotPolicy, now time.Time) (string, error) {
	policy = normalizeScreenshotPolicy(policy)
	if policy.SaveDir == "" {
		return "", errors.New("未配置截图自动保存目录")
	}
	return filepath.Join(policy.SaveDir, screenshotFilename(policy.FilenameTemplate, now)), nil
}

func screenshotFilename(template string, now time.Time) string {
	name := strings.TrimSpace(template)
	if name == "" {
		name = "fancun_{date}_{time}"
	}
	replacements := map[string]string{
		"{date}":     now.Format("20060102"),
		"{time}":     now.Format("150405"),
		"{datetime}": now.Format("20060102_150405"),
	}
	for token, value := range replacements {
		name = strings.ReplaceAll(name, token, value)
	}
	for _, ch := range `<>:"/\|?*` {
		name = strings.ReplaceAll(name, string(ch), "_")
	}
	name = strings.Trim(strings.TrimSpace(name), ".")
	if name == "" {
		name = "fancun_" + now.Format("20060102_150405")
	}
	ext := strings.ToLower(filepath.Ext(name))
	if ext != ".png" && ext != ".jpg" && ext != ".jpeg" {
		name += ".png"
	}
	return name
}

func selectionResultMessage(action string, operationCount int, autoSaveError string) string {
	message := "已保存选区截图"
	if operationCount > 0 {
		message = "已保存标注截图"
	}
	switch action {
	case "copy":
		message = "已复制截图"
	case "redact_copy":
		message = "已打码复制"
	case "pin":
		message = "已保存选区截图"
	case "save_as":
		message = "已另存截图"
	}
	if strings.TrimSpace(autoSaveError) != "" {
		message += "，自动保存失败: " + autoSaveError
	}
	return message
}

func appendResultMessage(message string, addition string) string {
	message = strings.TrimSpace(message)
	addition = strings.TrimSpace(addition)
	if addition == "" || strings.Contains(message, addition) {
		return message
	}
	if message == "" {
		return addition
	}
	return message + "，" + addition
}

func normalizeOperationKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "rect", "rectangle":
		return "rect"
	case "line":
		return "line"
	case "arrow":
		return "arrow"
	case "pen", "brush":
		return "pen"
	case "highlight", "highlighter", "marker":
		return "highlight"
	case "mosaic", "pixelate":
		return "mosaic"
	case "text":
		return "text"
	case "number":
		return "number"
	case "eraser":
		return "eraser"
	default:
		return ""
	}
}

func clampInt(value int, minValue int, maxValue int, fallback int) int {
	if value == 0 {
		value = fallback
	}
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
