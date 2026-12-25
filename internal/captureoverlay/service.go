package captureoverlay

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fancun/internal/capturehistory"
	"fancun/internal/clipboardhistory"
	"fancun/internal/nativecapture"
	"fancun/internal/ocr"
	"fancun/internal/pinnedimage"
	"fancun/internal/qrscan"

	"github.com/wailsapp/wails/v3/pkg/application"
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

type Session struct {
	ID        string                      `json:"id"`
	Bounds    capturehistory.ScreenBounds `json:"bounds"`
	Native    capturehistory.ScreenBounds `json:"nativeBounds,omitempty"`
	ImageURL  string                      `json:"imageUrl"`
	CreatedAt int64                       `json:"createdAt"`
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

type overlaySession struct {
	Session
	pngBytes           []byte
	groupID            string
	windowName         string
	restoreMain        bool
	restoreWindowNames []string
}

type redactionCacheEntry struct {
	done            chan struct{}
	rects           []image.Rectangle
	missingGeometry bool
	err             string
	createdAt       time.Time
}

var writeImageToClipboard = clipboardhistory.WriteImageToSystemClipboard
var writePNGToClipboard = clipboardhistory.WritePNGToSystemClipboard
var writeTextToClipboard = clipboardhistory.WriteTextToSystemClipboard

const captureOverlayImagePathPrefix = "/capture-overlay-image/"

var captureOverlayRegionPNG = capturehistory.CaptureRegionPNGFast
var mobilePhonePattern = regexp.MustCompile(`1[3-9]\d{9}`)

type Service struct {
	mu       sync.RWMutex
	app      *application.App
	captures CaptureSink
	pins     PinService
	ocr      OCRProvider
	native   *nativecapture.Manager
	sessions map[string]overlaySession
	redact   map[string]*redactionCacheEntry
	policy   ScreenshotPolicy
	opening  bool
	suspend  func(bool)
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
		sessions: map[string]overlaySession{},
		redact:   map[string]*redactionCacheEntry{},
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

func (s *Service) Attach(app *application.App) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.app = app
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
	if native != nil {
		if !s.tryBeginOpen() {
			return OpenResult{OK: true, Message: "截图覆盖层正在打开"}
		}
		defer s.finishOpen()
		return s.openNative(native)
	}

	s.suspendFocus(true)
	defer s.suspendFocus(false)
	s.mu.RLock()
	app := s.app
	s.mu.RUnlock()
	if app == nil {
		return OpenResult{OK: false, Message: "截图覆盖层服务尚未就绪"}
	}
	if !s.tryBeginOpen() {
		return OpenResult{OK: true, Message: "截图覆盖层正在打开"}
	}
	defer s.finishOpen()

	bounds := capturehistory.VirtualScreenBounds()
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return OpenResult{OK: false, Message: "虚拟屏幕尺寸无效"}
	}

	sessions, err := s.overlaySessionsForCapturedDisplays(app, displayNativeBounds(bounds, capturehistory.MonitorBounds()), false)
	if err != nil {
		return OpenResult{OK: false, Message: err.Error()}
	}
	if len(sessions) == 0 {
		return OpenResult{OK: false, Message: "未找到可用显示器"}
	}

	s.mu.Lock()
	for _, session := range sessions {
		s.sessions[session.ID] = session
	}
	s.trimSessionsLocked(16)
	s.mu.Unlock()

	for _, session := range sessions {
		if err := s.openOverlayWindow(app, session.Session); err != nil {
			s.finishSession(session.ID)
			return OpenResult{OK: false, Message: err.Error()}
		}
	}
	first := sessions[0]
	message := "已打开截图覆盖层"
	if len(sessions) > 1 {
		message = fmt.Sprintf("已打开截图覆盖层（%d 个显示器）", len(sessions))
	}
	return OpenResult{OK: true, Message: message, SessionID: first.ID, Bounds: first.Bounds, Native: first.Native}
}

func (s *Service) openNative(manager *nativecapture.Manager) OpenResult {
	policy := s.screenshotPolicy()
	response, err := manager.Capture(context.Background(), nativeCaptureRequest(policy))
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

func (s *Service) suspendFocus(suspended bool) {
	s.mu.RLock()
	suspend := s.suspend
	s.mu.RUnlock()
	if suspend != nil {
		suspend(suspended)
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

func (s *Service) GetSession(id string) Session {
	id = strings.TrimSpace(id)
	s.mu.RLock()
	defer s.mu.RUnlock()
	session := s.sessions[id]
	return session.Session
}

func (s *Service) Cancel(id string) CaptureResult {
	id = strings.TrimSpace(id)
	if id == "" {
		return CaptureResult{OK: false, Message: "缺少截图会话 ID"}
	}
	s.finishSession(id)
	return CaptureResult{OK: true, Message: "已取消截图"}
}

func (s *Service) PrepareSelectionRedaction(request SelectionRequest) CaptureResult {
	session, ok := s.session(request.SessionID)
	if !ok {
		return CaptureResult{OK: false, Message: "截图覆盖层会话已失效"}
	}
	cropSelection, cropBounds, _, err := resolveSelection(request, session)
	if err != nil {
		return CaptureResult{OK: false, Message: err.Error()}
	}
	if cropSelection.Empty() || cropSelection.Dx() < 2 || cropSelection.Dy() < 2 {
		return CaptureResult{OK: false, Message: "截图区域太小"}
	}
	policy := normalizeScreenshotPolicy(s.screenshotPolicy())
	policy.AutoRedact = true
	if !redactionPolicyEnabled(policy) {
		return CaptureResult{OK: true, Message: "无需准备打码"}
	}
	key := redactionCacheKey(request.SessionID, cropSelection, policy)
	entry, started := s.beginRedactionPrepare(key)
	if !started {
		return CaptureResult{OK: true, Message: "正在准备打码"}
	}
	source := append([]byte(nil), session.pngBytes...)
	go s.runRedactionPrepare(key, entry, source, cropSelection, cropBounds, policy)
	return CaptureResult{OK: true, Message: "正在准备打码"}
}

func CaptureOverlayAssetHandler(service *Service, next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if service != nil && strings.HasPrefix(r.URL.Path, captureOverlayImagePathPrefix) {
			service.serveCaptureOverlayImage(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Service) CaptureSelection(request SelectionRequest) CaptureResult {
	session, ok := s.session(request.SessionID)
	if !ok {
		return CaptureResult{OK: false, Message: "截图覆盖层会话已失效"}
	}
	if s.captures == nil {
		s.finishSession(request.SessionID)
		return CaptureResult{OK: false, Message: "截图历史服务不可用"}
	}
	cropSelection, cropBounds, pinSelection, err := resolveSelection(request, session)
	if err != nil {
		return CaptureResult{OK: false, Message: err.Error()}
	}
	if cropSelection.Empty() || cropSelection.Dx() < 2 || cropSelection.Dy() < 2 {
		return CaptureResult{OK: false, Message: "截图区域太小"}
	}

	action := normalizeAction(request.Action)
	policy := s.screenshotPolicy()
	jpegSaveAs := action == "save_as" && isJPEGPath(request.SavedPath)
	compressForSize := action != "qr" && !jpegSaveAs
	pngBytes, width, height, err := renderSelectionPNG(session.pngBytes, cropSelection, cropBounds, request.Operations, request.RenderedImage, policy.Quality, compressForSize)
	if err != nil {
		return CaptureResult{OK: false, Message: err.Error()}
	}
	redactedCount := 0
	if redactionPolicy, ok := redactionPolicyForAction(action, policy); ok {
		var redactErr error
		pngBytes, redactedCount, redactErr = s.redactSelectionPNGWithCache(pngBytes, request.SessionID, cropSelection, redactionPolicy)
		if redactErr != nil {
			return CaptureResult{OK: false, Message: "自动打码失败: " + redactErr.Error()}
		}
		if redactedCount > 0 && compressForSize {
			pngBytes, width, height = optimizeNativePNG(pngBytes, width, height, policy.Quality, true)
		}
	}
	savedPath := ""
	sideEffects := []string{}
	if redactedCount > 0 {
		sideEffects = append(sideEffects, "redacted")
	}
	autoSaveError := ""
	if action == "save_as" {
		var err error
		savedPath, err = writeExternalScreenshot(request.SavedPath, pngBytes, policy.Quality, false)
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
			var writeErr error
			savedPath, writeErr = writeExternalScreenshot(autoSavePath, pngBytes, policy.Quality, true)
			if writeErr != nil {
				autoSaveError = writeErr.Error()
				savedPath = ""
			} else {
				sideEffects = append(sideEffects, "save")
			}
		}
	}
	shouldCopy := action != "qr" && (action == "copy" || action == "redact_copy" || policy.AutoCopy)
	shouldPin := action != "qr" && (action == "pin" || policy.AutoPin)
	if shouldCopy {
		sideEffects = append(sideEffects, "copy")
	}
	if shouldPin {
		sideEffects = append(sideEffects, "pin")
	}
	clipboardWritten := false
	if shouldCopy {
		if err := writePNGToClipboard(pngBytes); err != nil {
			return CaptureResult{OK: false, Message: "复制失败: " + err.Error()}
		}
		clipboardWritten = true
	}

	status := s.captures.AddPNG(pngBytes, width, height, "overlay_selection", savedPath, actionTags(action, request.Operations, sideEffects))
	if status.LastCaptureError != "" || status.LastSaveError != "" || len(status.Entries) == 0 {
		return CaptureResult{OK: false, Message: firstNonEmpty(status.LastCaptureError, status.LastSaveError, "截图保存失败")}
	}
	entry := status.Entries[0]
	message := selectionResultMessage(action, len(request.Operations), autoSaveError)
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
		if s.pins == nil {
			result.OK = false
			result.Message = "已保存截图，但贴图服务不可用"
		} else {
			pin := s.openPinnedSelection(entry.ID, pinSelection, request)
			result.Pin = &pin
			if pin.OK {
				if action == "pin" {
					result.Message = appendResultMessage(result.Message, "已创建贴图")
				} else if policy.AutoPin {
					result.Message = appendResultMessage(result.Message, "已贴图")
				}
			} else {
				result.OK = false
				result.Message = "已保存截图，贴图失败: " + pin.Message
			}
		}
	}

	switch action {
	case "qr":
		qr := qrscan.DecodeImagePath(entry.ImagePath)
		qr.Source = "capture_overlay"
		qr.CaptureID = entry.ID
		qr.ImagePath = entry.ImagePath
		qr.Width = entry.Width
		qr.Height = entry.Height
		result.QR = &qr
		if qr.OK {
			result.Message = "已识别二维码"
		} else {
			result.OK = false
			result.Message = qr.Error
		}
	}

	if result.OK || action == "pin" || action == "qr" {
		s.finishSession(request.SessionID)
	}
	return result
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
		if !shouldPin && nativeClipboardSatisfied(response, action, policy) {
			return CaptureResult{OK: true, Message: firstNonEmpty(response.Message, "已复制截图"), Width: response.Width, Height: response.Height}
		}
		return CaptureResult{OK: false, Message: "原生截图结果无效"}
	}
	width, height := response.Width, response.Height
	if width <= 0 || height <= 0 {
		config, decodeErr := png.DecodeConfig(bytes.NewReader(pngBytes))
		if decodeErr != nil {
			if !shouldPin && nativeClipboardSatisfied(response, action, policy) {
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
	if !shouldPin && nativeClipboardSatisfied(response, action, policy) {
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
		if redactionPolicy, ok := redactionPolicyForAction(action, policy); ok {
			var redactErr error
			pngBytes, redactedCount, redactErr = s.redactSelectionPNG(pngBytes, redactionPolicy)
			if redactErr != nil {
				return CaptureResult{OK: false, Message: "自动打码失败: " + redactErr.Error()}
			}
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
	clipboardWritten := response.ClipboardWritten && (!redactionPolicyEnabled(policy) || response.Redacted || action == "redact_copy")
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

func nativeClipboardSatisfied(response nativecapture.Response, action string, policy ScreenshotPolicy) bool {
	if !response.ClipboardWritten {
		return false
	}
	if action == "redact_copy" || (action == "copy" && response.Redacted) {
		return true
	}
	return action == "copy" && !redactionPolicyEnabled(policy)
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
		if redactionPolicy, ok := redactionPolicyForAction(action, policy); ok {
			redacted, count, err := s.redactSelectionPNG(pngBytes, redactionPolicy)
			if err == nil {
				pngBytes = redacted
				redactedCount = count
			}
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
	savedPath := ""
	tags := []string{"overlay", "scroll", "copy"}
	if policy.AutoSave {
		if targetPath, err := autoSavePath(policy, time.Now()); err == nil {
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err == nil {
				if err := os.WriteFile(targetPath, pngBytes, 0o644); err == nil {
					savedPath = targetPath
					tags = appendUnique(tags, "save")
				}
			}
		}
	}
	captureID := ""
	if s.captures != nil {
		status := s.captures.AddPNG(append([]byte(nil), pngBytes...), config.Width, config.Height, "native_scroll_capture", savedPath, tags)
		if len(status.Entries) > 0 {
			captureID = status.Entries[0].ID
		}
	}
	return nativecapture.PinActionResponse{
		OK:               true,
		Message:          "已保存滚动截图",
		CaptureID:        captureID,
		Width:            config.Width,
		Height:           config.Height,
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
		return nativecapture.PinActionResponse{OK: false, Message: "自动打码失败: " + err.Error()}
	}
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
	app := s.app
	s.mu.RUnlock()
	if app != nil {
		point := displayPointForNative(app, application.Point{X: physX, Y: physY})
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

func (s *Service) session(id string) (overlaySession, bool) {
	id = strings.TrimSpace(id)
	s.mu.RLock()
	defer s.mu.RUnlock()
	session, ok := s.sessions[id]
	return session, ok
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

func (s *Service) redactSelectionPNGWithCache(data []byte, sessionID string, selection image.Rectangle, policy ScreenshotPolicy) ([]byte, int, error) {
	policy = normalizeScreenshotPolicy(policy)
	if !redactionPolicyEnabled(policy) {
		return data, 0, nil
	}
	key := redactionCacheKey(sessionID, selection, policy)
	if rects, missingGeometry, err, ok := s.waitRedactionCache(key); ok {
		if err != nil {
			return nil, 0, err
		}
		if missingGeometry {
			return nil, 0, errors.New("OCR 未返回可打码位置")
		}
		return applyRedactionRectsToPNG(data, rects)
	}
	return s.redactSelectionPNG(data, policy)
}

func (s *Service) redactSelectionPNG(data []byte, policy ScreenshotPolicy) ([]byte, int, error) {
	policy = normalizeScreenshotPolicy(policy)
	if !redactionPolicyEnabled(policy) {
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
	provider := s.ocrProvider()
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
	rects, missingGeometry := redactionRects(result, policy)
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

func (s *Service) beginRedactionPrepare(key string) (*redactionCacheEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.redact == nil {
		s.redact = map[string]*redactionCacheEntry{}
	}
	if entry, ok := s.redact[key]; ok {
		return entry, false
	}
	entry := &redactionCacheEntry{done: make(chan struct{}), createdAt: time.Now()}
	s.redact[key] = entry
	s.trimRedactionCacheLocked(32)
	return entry, true
}

func (s *Service) runRedactionPrepare(key string, entry *redactionCacheEntry, source []byte, selection image.Rectangle, bounds capturehistory.ScreenBounds, policy ScreenshotPolicy) {
	pngBytes, _, _, err := renderSelectionPNG(source, selection, bounds, nil, "", policy.Quality, false)
	var rects []image.Rectangle
	missingGeometry := false
	if err == nil {
		rects, missingGeometry, err = s.redactionRectsForPNG(pngBytes, policy)
	}
	errText := ""
	if err != nil {
		errText = err.Error()
	}
	s.mu.Lock()
	if current := s.redact[key]; current == entry {
		entry.rects = append([]image.Rectangle(nil), rects...)
		entry.missingGeometry = missingGeometry
		entry.err = errText
	}
	s.mu.Unlock()
	close(entry.done)
}

func (s *Service) waitRedactionCache(key string) ([]image.Rectangle, bool, error, bool) {
	s.mu.RLock()
	entry := s.redact[key]
	s.mu.RUnlock()
	if entry == nil {
		return nil, false, nil, false
	}
	<-entry.done
	s.mu.RLock()
	defer s.mu.RUnlock()
	rects := append([]image.Rectangle(nil), entry.rects...)
	missingGeometry := entry.missingGeometry
	errText := entry.err
	if errText != "" {
		return nil, false, errors.New(errText), true
	}
	return rects, missingGeometry, nil, true
}

func redactionRects(result ocr.Result, policy ScreenshotPolicy) ([]image.Rectangle, bool) {
	rects := []image.Rectangle{}
	missingGeometry := false
	lines := make([]redactionOCRLine, 0, len(result.Lines))
	for _, line := range result.Lines {
		matches := redactionMatches(line.Text, policy)
		lineText := strings.TrimSpace(line.Text)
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
			rects = appendUniqueRect(rects, textSegmentRect(rect, line.Text, match.start, match.end))
		}
	}
	rects = appendCrossLineKeywordRects(rects, lines, policy.RedactKeywords)
	if len(result.Lines) == 0 && lineNeedsRedaction(result.Text, policy) {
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
	start = clampInt(start, 0, total, 0)
	end = clampInt(end, start+1, total, start+1)
	width := float64(lineRect.Dx())
	left := lineRect.Min.X + int(math.Floor(width*float64(start)/float64(total)))
	right := lineRect.Min.X + int(math.Ceil(width*float64(end)/float64(total)))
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

func (s *Service) finishSession(id string) {
	id = strings.TrimSpace(id)
	s.mu.Lock()
	session, ok := s.sessions[id]
	groupID := session.groupID
	toClose := []string{}
	restoreMain := ok && session.restoreMain
	restoreWindowNames := []string{}
	if ok {
		for _, name := range session.restoreWindowNames {
			restoreWindowNames = appendUnique(restoreWindowNames, name)
		}
	}
	if ok && groupID != "" {
		for candidateID, candidate := range s.sessions {
			if candidate.groupID != groupID {
				continue
			}
			delete(s.sessions, candidateID)
			s.deleteRedactionCacheForSessionLocked(candidateID)
			if candidateID != id && candidate.windowName != "" {
				toClose = append(toClose, candidate.windowName)
			}
			restoreMain = restoreMain || candidate.restoreMain
			for _, name := range candidate.restoreWindowNames {
				restoreWindowNames = appendUnique(restoreWindowNames, name)
			}
		}
	} else {
		delete(s.sessions, id)
		s.deleteRedactionCacheForSessionLocked(id)
	}
	app := s.app
	s.mu.Unlock()
	if app != nil {
		for _, name := range toClose {
			if window, exists := app.Window.Get(name); exists {
				window.Close()
			}
		}
	}
	if ok && app != nil {
		if restoreMain {
			restoreWindowNames = appendUnique(restoreWindowNames, "main")
		}
		restoreCaptureWindows(app, restoreWindowNames)
	}
}

func (s *Service) openOverlayWindow(app *application.App, session Session) error {
	return errors.New("原生截图宿主未就绪，请检查 Fancun.CaptureHost.exe")
}

func (s *Service) overlaySessionsForDisplays(app *application.App, data []byte, bounds capturehistory.ScreenBounds, restoreMain bool) ([]overlaySession, error) {
	return s.overlaySessionsForDisplayBounds(app, data, bounds, displayNativeBounds(bounds, capturehistory.MonitorBounds()), restoreMain)
}

func (s *Service) overlaySessionsForCapturedDisplays(app *application.App, displays []capturehistory.ScreenBounds, restoreMain bool) ([]overlaySession, error) {
	groupID := newSessionID()
	createdAt := time.Now().Unix()
	sessions := make([]overlaySession, 0, len(displays))
	for index, display := range displays {
		captured, width, height, err := captureOverlayRegionPNG(display.X, display.Y, display.Width, display.Height)
		if err != nil {
			return nil, err
		}
		native := display
		native.Width = width
		native.Height = height
		id := newSessionID()
		session := overlaySession{
			Session: Session{
				ID:        id,
				Bounds:    displayBoundsForNative(app, native),
				Native:    native,
				ImageURL:  captureOverlayImageURL(id),
				CreatedAt: createdAt,
			},
			pngBytes:    captured,
			groupID:     groupID,
			windowName:  "capture-overlay-" + id,
			restoreMain: restoreMain && index == 0,
		}
		sessions = append(sessions, session)
	}
	return sessions, nil
}

func (s *Service) overlaySessionsForDisplayBounds(app *application.App, data []byte, bounds capturehistory.ScreenBounds, displays []capturehistory.ScreenBounds, restoreMain bool) ([]overlaySession, error) {
	groupID := newSessionID()
	createdAt := time.Now().Unix()
	sessions := make([]overlaySession, 0, len(displays))
	for index, display := range displays {
		cropped, err := displayPNG(data, display, bounds)
		if err != nil {
			return nil, err
		}
		id := newSessionID()
		session := overlaySession{
			Session: Session{
				ID:        id,
				Bounds:    displayBoundsForNative(app, display),
				Native:    display,
				ImageURL:  captureOverlayImageURL(id),
				CreatedAt: createdAt,
			},
			pngBytes:    cropped,
			groupID:     groupID,
			windowName:  "capture-overlay-" + id,
			restoreMain: restoreMain && index == 0,
		}
		sessions = append(sessions, session)
	}
	return sessions, nil
}

func captureOverlayImageURL(id string) string {
	return captureOverlayImagePathPrefix + url.PathEscape(id) + ".png"
}

func captureOverlayImageID(path string) string {
	value := strings.TrimPrefix(path, captureOverlayImagePathPrefix)
	value = strings.TrimSuffix(value, ".png")
	id, err := url.PathUnescape(value)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(id)
}

func (s *Service) serveCaptureOverlayImage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := captureOverlayImageID(r.URL.Path)
	if id == "" {
		http.NotFound(w, r)
		return
	}
	s.mu.RLock()
	session, ok := s.sessions[id]
	data := session.pngBytes
	createdAt := session.CreatedAt
	s.mu.RUnlock()
	if !ok || len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, id+".png", time.Unix(createdAt, 0), bytes.NewReader(data))
}

func displayPNG(source []byte, display capturehistory.ScreenBounds, bounds capturehistory.ScreenBounds) ([]byte, error) {
	if sameScreenBounds(display, bounds) {
		return source, nil
	}
	return cropPNG(source, image.Rect(display.X, display.Y, display.X+display.Width, display.Y+display.Height), bounds)
}

func sameScreenBounds(a capturehistory.ScreenBounds, b capturehistory.ScreenBounds) bool {
	return a.X == b.X && a.Y == b.Y && a.Width == b.Width && a.Height == b.Height
}

func displayNativeBounds(bounds capturehistory.ScreenBounds, monitors []capturehistory.ScreenBounds) []capturehistory.ScreenBounds {
	virtualRect := image.Rect(bounds.X, bounds.Y, bounds.X+bounds.Width, bounds.Y+bounds.Height)
	if virtualRect.Empty() {
		return nil
	}
	displays := make([]capturehistory.ScreenBounds, 0, len(monitors))
	for _, monitor := range monitors {
		rect := image.Rect(monitor.X, monitor.Y, monitor.X+monitor.Width, monitor.Y+monitor.Height).Intersect(virtualRect)
		if rect.Empty() {
			continue
		}
		displays = append(displays, capturehistory.ScreenBounds{
			X:      rect.Min.X,
			Y:      rect.Min.Y,
			Width:  rect.Dx(),
			Height: rect.Dy(),
		})
	}
	if len(displays) == 0 {
		displays = append(displays, bounds)
	}
	sort.SliceStable(displays, func(i int, j int) bool {
		if displays[i].Y == displays[j].Y {
			return displays[i].X < displays[j].X
		}
		return displays[i].Y < displays[j].Y
	})
	return displays
}

func cropPNG(source []byte, selection image.Rectangle, bounds capturehistory.ScreenBounds) ([]byte, error) {
	cropped, err := cropImage(source, selection, bounds)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := png.Encode(&out, cropped); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func hideCaptureWindows(app *application.App) []string {
	if app == nil {
		return nil
	}
	names := []string{}
	for _, window := range app.Window.GetAll() {
		if window == nil || !captureWindowShouldHide(window.Name()) || !window.IsVisible() {
			continue
		}
		window.Hide()
		names = appendUnique(names, window.Name())
	}
	if len(names) > 0 {
		time.Sleep(120 * time.Millisecond)
	}
	return names
}

func restoreCaptureWindows(app *application.App, names []string) {
	if app == nil || len(names) == 0 {
		return
	}
	var mainWindow application.Window
	for _, name := range names {
		window, ok := app.Window.Get(name)
		if !ok || window == nil {
			continue
		}
		window.Show()
		if name == "main" {
			mainWindow = window
		}
	}
	if mainWindow != nil {
		mainWindow.Focus()
	}
}

func captureWindowShouldHide(name string) bool {
	return false
}

func stringSliceContains(items []string, value string) bool {
	for _, item := range items {
		if item == value {
			return true
		}
	}
	return false
}

func (s *Service) trimSessionsLocked(limit int) {
	if len(s.sessions) <= limit {
		return
	}
	oldestID := ""
	oldestAt := time.Now().Unix() + 1
	for id, session := range s.sessions {
		if session.CreatedAt < oldestAt {
			oldestID = id
			oldestAt = session.CreatedAt
		}
	}
	if oldestID != "" {
		delete(s.sessions, oldestID)
		s.deleteRedactionCacheForSessionLocked(oldestID)
	}
}

func (s *Service) trimRedactionCacheLocked(limit int) {
	if len(s.redact) <= limit {
		return
	}
	oldestKey := ""
	oldestAt := time.Now().Add(time.Second)
	for key, entry := range s.redact {
		if entry.createdAt.Before(oldestAt) {
			oldestKey = key
			oldestAt = entry.createdAt
		}
	}
	if oldestKey != "" {
		delete(s.redact, oldestKey)
	}
}

func (s *Service) deleteRedactionCacheForSessionLocked(sessionID string) {
	prefix := strings.TrimSpace(sessionID) + "\x1e"
	for key := range s.redact {
		if strings.HasPrefix(key, prefix) {
			delete(s.redact, key)
		}
	}
}

func normalizedSelection(request SelectionRequest, bounds capturehistory.ScreenBounds) image.Rectangle {
	x1 := min(request.X, request.X+request.Width)
	x2 := max(request.X, request.X+request.Width)
	y1 := min(request.Y, request.Y+request.Height)
	y2 := max(request.Y, request.Y+request.Height)
	return image.Rect(x1, y1, x2, y2).Intersect(image.Rect(bounds.X, bounds.Y, bounds.X+bounds.Width, bounds.Y+bounds.Height))
}

func resolveSelection(request SelectionRequest, session overlaySession) (image.Rectangle, capturehistory.ScreenBounds, image.Rectangle, error) {
	nativeBounds := sessionNativeBounds(session)
	switch strings.ToLower(strings.TrimSpace(request.CoordinateSpace)) {
	case "visual":
		imageBounds, err := pngImageBounds(session.pngBytes)
		if err != nil {
			return image.Rectangle{}, capturehistory.ScreenBounds{}, image.Rectangle{}, err
		}
		localBounds := capturehistory.ScreenBounds{
			X:      imageBounds.Min.X,
			Y:      imageBounds.Min.Y,
			Width:  imageBounds.Dx(),
			Height: imageBounds.Dy(),
		}
		displayWidth := firstPositiveInt(request.DisplayWidth, session.Bounds.Width, imageBounds.Dx())
		displayHeight := firstPositiveInt(request.DisplayHeight, session.Bounds.Height, imageBounds.Dy())
		localSelection := visualSelectionToImageRect(request, imageBounds, displayWidth, displayHeight)
		pinSelection := localSelection.Add(image.Pt(nativeBounds.X, nativeBounds.Y))
		return localSelection, localBounds, pinSelection, nil
	case "session":
		imageBounds, err := pngImageBounds(session.pngBytes)
		if err != nil {
			return image.Rectangle{}, capturehistory.ScreenBounds{}, image.Rectangle{}, err
		}
		localBounds := capturehistory.ScreenBounds{
			X:      imageBounds.Min.X,
			Y:      imageBounds.Min.Y,
			Width:  imageBounds.Dx(),
			Height: imageBounds.Dy(),
		}
		localSelection := normalizedSelection(request, localBounds)
		pinSelection := localSelection.Add(image.Pt(nativeBounds.X, nativeBounds.Y))
		return localSelection, localBounds, pinSelection, nil
	}
	selection := normalizedSelection(request, nativeBounds)
	return selection, nativeBounds, selection, nil
}

func visualSelectionToImageRect(request SelectionRequest, imageBounds image.Rectangle, displayWidth int, displayHeight int) image.Rectangle {
	displayWidth = max(displayWidth, 1)
	displayHeight = max(displayHeight, 1)
	x1 := min(request.X, request.X+request.Width)
	x2 := max(request.X, request.X+request.Width)
	y1 := min(request.Y, request.Y+request.Height)
	y2 := max(request.Y, request.Y+request.Height)
	scaleX := float64(imageBounds.Dx()) / float64(displayWidth)
	scaleY := float64(imageBounds.Dy()) / float64(displayHeight)
	left := imageBounds.Min.X + int(math.Floor(float64(x1)*scaleX))
	top := imageBounds.Min.Y + int(math.Floor(float64(y1)*scaleY))
	right := imageBounds.Min.X + int(math.Ceil(float64(x2)*scaleX))
	bottom := imageBounds.Min.Y + int(math.Ceil(float64(y2)*scaleY))
	rect := image.Rect(left, top, right, bottom).Intersect(imageBounds)
	if rect.Empty() {
		return rect
	}
	if rect.Dx() < 1 && rect.Min.X < imageBounds.Max.X {
		rect.Max.X = rect.Min.X + 1
	}
	if rect.Dy() < 1 && rect.Min.Y < imageBounds.Max.Y {
		rect.Max.Y = rect.Min.Y + 1
	}
	return rect
}

func firstPositiveInt(values ...int) int {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 1
}

func pngImageBounds(data []byte) (image.Rectangle, error) {
	img, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return image.Rectangle{}, fmt.Errorf("截图背景解码失败: %w", err)
	}
	return image.Rect(0, 0, img.Width, img.Height), nil
}

func sessionNativeBounds(session overlaySession) capturehistory.ScreenBounds {
	if session.Native.Width > 0 && session.Native.Height > 0 {
		return session.Native
	}
	return session.Bounds
}

func displayBoundsForNative(app *application.App, bounds capturehistory.ScreenBounds) capturehistory.ScreenBounds {
	if app == nil || app.Screen == nil || len(app.Screen.GetAll()) == 0 {
		return bounds
	}
	rect := app.Screen.PhysicalToDipRect(screenBoundsToApplicationRect(bounds))
	if rect.Width <= 0 || rect.Height <= 0 {
		return bounds
	}
	return screenBoundsFromApplicationRect(rect)
}

func displayPointForNative(app *application.App, point application.Point) application.Point {
	if app == nil || app.Screen == nil || len(app.Screen.GetAll()) == 0 {
		return point
	}
	return app.Screen.PhysicalToDipPoint(point)
}

func screenBoundsToApplicationRect(bounds capturehistory.ScreenBounds) application.Rect {
	return application.Rect{
		X:      bounds.X,
		Y:      bounds.Y,
		Width:  bounds.Width,
		Height: bounds.Height,
	}
}

func screenBoundsFromApplicationRect(rect application.Rect) capturehistory.ScreenBounds {
	return capturehistory.ScreenBounds{
		X:      rect.X,
		Y:      rect.Y,
		Width:  rect.Width,
		Height: rect.Height,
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

func redactionCacheKey(sessionID string, selection image.Rectangle, policy ScreenshotPolicy) string {
	policy = normalizeScreenshotPolicy(policy)
	return strings.Join([]string{
		strings.TrimSpace(sessionID),
		strconv.Itoa(selection.Min.X),
		strconv.Itoa(selection.Min.Y),
		strconv.Itoa(selection.Dx()),
		strconv.Itoa(selection.Dy()),
		strconv.FormatBool(policy.RedactPhones),
		strings.Join(policy.RedactKeywords, "\x1f"),
	}, "\x1e")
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

func renderSelectionPNG(source []byte, selection image.Rectangle, bounds capturehistory.ScreenBounds, operations []AnnotationOperation, renderedImage string, quality int, compressForSize bool) ([]byte, int, int, error) {
	if strings.TrimSpace(renderedImage) != "" {
		return decodeRenderedPNG(renderedImage, selection.Dx(), selection.Dy(), quality, compressForSize)
	}
	cropped, err := cropImage(source, selection, bounds)
	if err != nil {
		return nil, 0, 0, err
	}
	applyAnnotationOperations(cropped, operations)
	return optimizeScreenshotImage(cropped, quality, compressForSize)
}

func decodeRenderedPNG(value string, expectedWidth int, expectedHeight int, quality int, compressForSize bool) ([]byte, int, int, error) {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "data:image/png;base64,")
	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("标注截图解码失败: %w", err)
	}
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("标注截图无效: %w", err)
	}
	if format != "png" {
		return nil, 0, 0, errors.New("标注截图必须是 PNG")
	}
	if img.Bounds().Dx() != expectedWidth || img.Bounds().Dy() != expectedHeight {
		return nil, 0, 0, fmt.Errorf("标注截图尺寸不匹配: %dx%d != %dx%d", img.Bounds().Dx(), img.Bounds().Dy(), expectedWidth, expectedHeight)
	}
	return optimizeScreenshotImage(img, quality, compressForSize)
}

func cropImage(source []byte, selection image.Rectangle, bounds capturehistory.ScreenBounds) (*image.RGBA, error) {
	img, _, err := image.Decode(bytes.NewReader(source))
	if err != nil {
		return nil, fmt.Errorf("截图背景解码失败: %w", err)
	}
	offset := image.Rect(selection.Min.X-bounds.X, selection.Min.Y-bounds.Y, selection.Max.X-bounds.X, selection.Max.Y-bounds.Y)
	if offset.Empty() || !offset.In(img.Bounds()) {
		return nil, fmt.Errorf("截图区域超出背景范围")
	}
	cropped := image.NewRGBA(image.Rect(0, 0, offset.Dx(), offset.Dy()))
	draw.Draw(cropped, cropped.Bounds(), img, offset.Min, draw.Src)
	return cropped, nil
}

func applyAnnotationOperations(img *image.RGBA, operations []AnnotationOperation) {
	base := cloneRGBA(img)
	for _, operation := range operations {
		switch normalizeOperationKind(operation.Kind) {
		case "rect":
			drawRect(img, normalizeRect(operation, img.Bounds()), annotationColor(operation.Color), clampInt(operation.StrokeWidth, 2, 12, 3))
		case "line":
			drawSimpleLine(img, operation, annotationColor(operation.Color), clampInt(operation.StrokeWidth, 1, 24, 3))
		case "arrow":
			drawArrow(img, operation, annotationColor(operation.Color), clampInt(operation.StrokeWidth, 2, 24, 4))
		case "pen":
			drawPolyline(img, operation.Points, annotationColor(operation.Color), clampInt(operation.StrokeWidth, 1, 24, 3))
		case "highlight":
			drawHighlightPolyline(img, operation.Points, annotationColor(operation.Color), max(10, clampInt(operation.StrokeWidth, 1, 24, 3)*4))
		case "mosaic":
			if len(operation.Points) > 1 {
				applyMosaicPath(img, operation.Points, clampInt(operation.PixelSize, 6, 48, 12))
			} else {
				applyMosaic(img, normalizeRect(operation, img.Bounds()), clampInt(operation.PixelSize, 6, 48, 12))
			}
		case "eraser":
			applyEraserPath(img, base, operation.Points, clampInt(operation.StrokeWidth, 1, 24, 3))
		case "number":
			drawNumberMarker(img, operation, annotationColor(operation.Color), clampInt(operation.StrokeWidth, 1, 24, 3))
		}
	}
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

func normalizeRect(operation AnnotationOperation, bounds image.Rectangle) image.Rectangle {
	x1 := operation.X
	x2 := operation.X + operation.Width
	y1 := operation.Y
	y2 := operation.Y + operation.Height
	if operation.Width < 0 {
		x1, x2 = x2, x1
	}
	if operation.Height < 0 {
		y1, y2 = y2, y1
	}
	return image.Rect(x1, y1, x2, y2).Intersect(bounds)
}

func drawRect(img *image.RGBA, rect image.Rectangle, col color.RGBA, stroke int) {
	if rect.Empty() {
		return
	}
	for i := 0; i < stroke; i++ {
		drawLine(img, rect.Min.X, rect.Min.Y+i, rect.Max.X-1, rect.Min.Y+i, col, 1)
		drawLine(img, rect.Min.X, rect.Max.Y-1-i, rect.Max.X-1, rect.Max.Y-1-i, col, 1)
		drawLine(img, rect.Min.X+i, rect.Min.Y, rect.Min.X+i, rect.Max.Y-1, col, 1)
		drawLine(img, rect.Max.X-1-i, rect.Min.Y, rect.Max.X-1-i, rect.Max.Y-1, col, 1)
	}
}

func drawSimpleLine(img *image.RGBA, operation AnnotationOperation, col color.RGBA, stroke int) {
	startX := clampInt(operation.X, img.Bounds().Min.X, img.Bounds().Max.X-1, img.Bounds().Min.X)
	startY := clampInt(operation.Y, img.Bounds().Min.Y, img.Bounds().Max.Y-1, img.Bounds().Min.Y)
	endX := clampInt(operation.EndX, img.Bounds().Min.X, img.Bounds().Max.X-1, img.Bounds().Min.X)
	endY := clampInt(operation.EndY, img.Bounds().Min.Y, img.Bounds().Max.Y-1, img.Bounds().Min.Y)
	drawLine(img, startX, startY, endX, endY, col, stroke)
}

func drawArrow(img *image.RGBA, operation AnnotationOperation, col color.RGBA, stroke int) {
	startX := clampInt(operation.X, img.Bounds().Min.X, img.Bounds().Max.X-1, img.Bounds().Min.X)
	startY := clampInt(operation.Y, img.Bounds().Min.Y, img.Bounds().Max.Y-1, img.Bounds().Min.Y)
	endX := clampInt(operation.EndX, img.Bounds().Min.X, img.Bounds().Max.X-1, img.Bounds().Min.X)
	endY := clampInt(operation.EndY, img.Bounds().Min.Y, img.Bounds().Max.Y-1, img.Bounds().Min.Y)
	if abs(endX-startX)+abs(endY-startY) < 4 {
		return
	}
	drawLine(img, startX, startY, endX, endY, col, stroke)
	angle := math.Atan2(float64(endY-startY), float64(endX-startX))
	headLength := float64(max(12, stroke*4))
	for _, delta := range []float64{math.Pi * 0.82, -math.Pi * 0.82} {
		headX := endX + int(math.Cos(angle+delta)*headLength)
		headY := endY + int(math.Sin(angle+delta)*headLength)
		drawLine(img, endX, endY, headX, headY, col, stroke)
	}
}

func drawPolyline(img *image.RGBA, points []AnnotationPoint, col color.RGBA, stroke int) {
	if len(points) == 0 {
		return
	}
	if len(points) == 1 {
		paintBrush(img, points[0].X, points[0].Y, col, stroke)
		return
	}
	for i := 1; i < len(points); i++ {
		drawLine(img, points[i-1].X, points[i-1].Y, points[i].X, points[i].Y, col, stroke)
	}
}

func drawHighlightPolyline(img *image.RGBA, points []AnnotationPoint, col color.RGBA, stroke int) {
	if len(points) == 0 {
		return
	}
	col.A = 108
	if len(points) == 1 {
		paintBrushBlended(img, points[0].X, points[0].Y, col, stroke)
		return
	}
	for i := 1; i < len(points); i++ {
		drawHighlightLine(img, points[i-1].X, points[i-1].Y, points[i].X, points[i].Y, col, stroke)
	}
}

func drawHighlightLine(img *image.RGBA, x1 int, y1 int, x2 int, y2 int, col color.RGBA, stroke int) {
	dx := x2 - x1
	dy := y2 - y1
	steps := max(abs(dx), abs(dy))
	if steps == 0 {
		paintBrushBlended(img, x1, y1, col, stroke)
		return
	}
	for i := 0; i <= steps; i++ {
		x := x1 + int(math.Round(float64(dx)*float64(i)/float64(steps)))
		y := y1 + int(math.Round(float64(dy)*float64(i)/float64(steps)))
		paintBrushBlended(img, x, y, col, stroke)
	}
}

func drawLine(img *image.RGBA, x1 int, y1 int, x2 int, y2 int, col color.RGBA, stroke int) {
	dx := x2 - x1
	dy := y2 - y1
	steps := max(abs(dx), abs(dy))
	if steps == 0 {
		paintBrush(img, x1, y1, col, stroke)
		return
	}
	for i := 0; i <= steps; i++ {
		x := x1 + int(math.Round(float64(dx)*float64(i)/float64(steps)))
		y := y1 + int(math.Round(float64(dy)*float64(i)/float64(steps)))
		paintBrush(img, x, y, col, stroke)
	}
}

func paintBrush(img *image.RGBA, x int, y int, col color.RGBA, stroke int) {
	radius := max(1, stroke/2)
	for py := y - radius; py <= y+radius; py++ {
		for px := x - radius; px <= x+radius; px++ {
			if !image.Pt(px, py).In(img.Bounds()) {
				continue
			}
			if (px-x)*(px-x)+(py-y)*(py-y) <= radius*radius {
				img.SetRGBA(px, py, col)
			}
		}
	}
}

func paintBrushBlended(img *image.RGBA, x int, y int, col color.RGBA, stroke int) {
	radius := max(1, stroke/2)
	alpha := float64(col.A) / 255
	for py := y - radius; py <= y+radius; py++ {
		for px := x - radius; px <= x+radius; px++ {
			if !image.Pt(px, py).In(img.Bounds()) {
				continue
			}
			if (px-x)*(px-x)+(py-y)*(py-y) > radius*radius {
				continue
			}
			base := img.RGBAAt(px, py)
			img.SetRGBA(px, py, color.RGBA{
				R: uint8(math.Round(float64(col.R)*alpha + float64(base.R)*(1-alpha))),
				G: uint8(math.Round(float64(col.G)*alpha + float64(base.G)*(1-alpha))),
				B: uint8(math.Round(float64(col.B)*alpha + float64(base.B)*(1-alpha))),
				A: base.A,
			})
		}
	}
}

func cloneRGBA(img *image.RGBA) *image.RGBA {
	clone := image.NewRGBA(img.Bounds())
	draw.Draw(clone, clone.Bounds(), img, img.Bounds().Min, draw.Src)
	return clone
}

func applyMosaic(img *image.RGBA, rect image.Rectangle, blockSize int) {
	if rect.Empty() {
		return
	}
	for y := rect.Min.Y; y < rect.Max.Y; y += blockSize {
		for x := rect.Min.X; x < rect.Max.X; x += blockSize {
			block := image.Rect(x, y, min(x+blockSize, rect.Max.X), min(y+blockSize, rect.Max.Y))
			col := averageColor(img, block)
			draw.Draw(img, block, &image.Uniform{C: col}, image.Point{}, draw.Src)
		}
	}
}

func applyMosaicPath(img *image.RGBA, points []AnnotationPoint, blockSize int) {
	if len(points) == 0 {
		return
	}
	radius := max(blockSize, 6)
	forEachPathPoint(points, max(2, blockSize/2), func(point AnnotationPoint) {
		applyMosaic(img, image.Rect(point.X-radius, point.Y-radius, point.X+radius, point.Y+radius).Intersect(img.Bounds()), blockSize)
	})
}

func applyEraserPath(img *image.RGBA, base *image.RGBA, points []AnnotationPoint, stroke int) {
	if base == nil || len(points) == 0 {
		return
	}
	radius := max(4, stroke*2)
	forEachPathPoint(points, max(2, radius/2), func(point AnnotationPoint) {
		restoreCircle(img, base, point.X, point.Y, radius)
	})
}

func restoreCircle(img *image.RGBA, base *image.RGBA, x int, y int, radius int) {
	for py := y - radius; py <= y+radius; py++ {
		for px := x - radius; px <= x+radius; px++ {
			if !image.Pt(px, py).In(img.Bounds()) || (px-x)*(px-x)+(py-y)*(py-y) > radius*radius {
				continue
			}
			img.SetRGBA(px, py, base.RGBAAt(px, py))
		}
	}
}

func forEachPathPoint(points []AnnotationPoint, step int, callback func(AnnotationPoint)) {
	if len(points) == 0 {
		return
	}
	callback(points[0])
	for i := 1; i < len(points); i++ {
		start := points[i-1]
		end := points[i]
		dx := end.X - start.X
		dy := end.Y - start.Y
		distance := max(abs(dx), abs(dy))
		samples := max(1, int(math.Ceil(float64(distance)/float64(max(1, step)))))
		for sample := 1; sample <= samples; sample++ {
			callback(AnnotationPoint{
				X: start.X + int(math.Round(float64(dx)*float64(sample)/float64(samples))),
				Y: start.Y + int(math.Round(float64(dy)*float64(sample)/float64(samples))),
			})
		}
	}
}

func drawNumberMarker(img *image.RGBA, operation AnnotationOperation, col color.RGBA, stroke int) {
	radius := max(10, clampInt(operation.FontSize, 10, 48, 18))
	centerX := clampInt(operation.X, img.Bounds().Min.X, img.Bounds().Max.X-1, img.Bounds().Min.X)
	centerY := clampInt(operation.Y, img.Bounds().Min.Y, img.Bounds().Max.Y-1, img.Bounds().Min.Y)
	fillCircle(img, centerX, centerY, radius, color.RGBA{R: 255, G: 255, B: 255, A: 235})
	for i := 0; i < max(1, stroke); i++ {
		drawCircleOutline(img, centerX, centerY, radius-i, col)
	}
}

func fillCircle(img *image.RGBA, x int, y int, radius int, col color.RGBA) {
	for py := y - radius; py <= y+radius; py++ {
		for px := x - radius; px <= x+radius; px++ {
			if !image.Pt(px, py).In(img.Bounds()) || (px-x)*(px-x)+(py-y)*(py-y) > radius*radius {
				continue
			}
			img.SetRGBA(px, py, col)
		}
	}
}

func drawCircleOutline(img *image.RGBA, x int, y int, radius int, col color.RGBA) {
	if radius <= 0 {
		return
	}
	steps := max(24, radius*8)
	for i := 0; i < steps; i++ {
		angle := 2 * math.Pi * float64(i) / float64(steps)
		paintBrush(img, x+int(math.Round(math.Cos(angle)*float64(radius))), y+int(math.Round(math.Sin(angle)*float64(radius))), col, 1)
	}
}

func averageColor(img *image.RGBA, rect image.Rectangle) color.RGBA {
	var r, g, b, a uint32
	count := uint32(0)
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			col := img.RGBAAt(x, y)
			r += uint32(col.R)
			g += uint32(col.G)
			b += uint32(col.B)
			a += uint32(col.A)
			count++
		}
	}
	if count == 0 {
		return color.RGBA{}
	}
	return color.RGBA{R: uint8(r / count), G: uint8(g / count), B: uint8(b / count), A: uint8(a / count)}
}

func annotationColor(value string) color.RGBA {
	value = strings.TrimPrefix(strings.TrimSpace(value), "#")
	if len(value) != 6 {
		return color.RGBA{R: 220, G: 38, B: 38, A: 255}
	}
	raw, err := strconv.ParseUint(value, 16, 32)
	if err != nil {
		return color.RGBA{R: 220, G: 38, B: 38, A: 255}
	}
	return color.RGBA{R: uint8(raw >> 16), G: uint8(raw >> 8), B: uint8(raw), A: 255}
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

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func newSessionID() string {
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("overlay-%d", time.Now().UnixNano())
	}
	return fmt.Sprintf("overlay-%d-%s", time.Now().UnixNano(), base64.RawURLEncoding.EncodeToString(raw[:]))
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
