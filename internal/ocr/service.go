package ocr

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"fancun/internal/capturehistory"
	"fancun/internal/clipboardhistory"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

const localOCRProvider = "rapidocr_onnxruntime"
const defaultOCRTimeout = 120 * time.Second

//go:embed rapidocr_bridge.py
var bridgeFS embed.FS

type CaptureProvider interface {
	Entry(id string) capturehistory.Entry
	CaptureScreen(source string) capturehistory.Status
}

type ClipboardProvider interface {
	Entry(id string) clipboardhistory.Entry
}

type Rect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type Line struct {
	Text       string  `json:"text"`
	Confidence float64 `json:"confidence"`
	Rect       Rect    `json:"rect,omitempty"`
}

type Status struct {
	Available  bool   `json:"available"`
	Provider   string `json:"provider"`
	Mode       string `json:"mode"`
	PythonPath string `json:"pythonPath,omitempty"`
	BridgePath string `json:"bridgePath,omitempty"`
	LastError  string `json:"lastError,omitempty"`
	LastRunAt  int64  `json:"lastRunAt,omitempty"`
}

type Result struct {
	OK           bool   `json:"ok"`
	Text         string `json:"text,omitempty"`
	Lines        []Line `json:"lines,omitempty"`
	Source       string `json:"source,omitempty"`
	CaptureID    string `json:"captureId,omitempty"`
	ClipboardID  string `json:"clipboardId,omitempty"`
	ImagePath    string `json:"imagePath,omitempty"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	Provider     string `json:"provider,omitempty"`
	ElapsedMs    int    `json:"elapsedMs,omitempty"`
	Sensitive    bool   `json:"sensitive"`
	Error        string `json:"error,omitempty"`
	RecognizedAt int64  `json:"recognizedAt,omitempty"`
}

type bridgeOutput struct {
	OK        bool   `json:"ok"`
	Provider  string `json:"provider"`
	Text      string `json:"text"`
	Lines     []Line `json:"lines"`
	ElapsedMs int    `json:"elapsedMs"`
	Error     string `json:"error"`
}

type bridgeRunner func(context.Context, string) (bridgeOutput, Status)

type AIOCRPolicy struct {
	Enabled  bool
	Provider string
	BaseURL  string
	Model    string
	APIKey   string
}

type AIOCRJob struct {
	Provider    string
	BaseURL     string
	Model       string
	APIKey      string
	ImagePath   string
	NeedRegions bool
}

type AIResult struct {
	Provider  string
	Text      string
	Lines     []Line
	ElapsedMs int
}

type AIClient interface {
	RecognizeImageOCR(context.Context, AIOCRJob) (AIResult, error)
}

type warmBridgeProcess struct {
	pythonPath  string
	bridgePath  string
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	stdout      *bufio.Reader
	stderr      *lockedBuffer
	cleanupTree func()
	idleTimer   *time.Timer
	waitDone    chan error
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() > 64*1024 {
		b.buf.Reset()
	}
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type Service struct {
	mu               sync.RWMutex
	captures         CaptureProvider
	clipboard        ClipboardProvider
	runner           bridgeRunner
	aiClient         AIClient
	aiPolicy         AIOCRPolicy
	last             Result
	status           Status
	now              func() time.Time
	timeout          time.Duration
	detectMu         sync.Mutex
	detectCacheKey   string
	detectCacheAt    time.Time
	detectCacheValue Status
	warmMu           sync.Mutex
	warm             *warmBridgeProcess
	warmIdleTimeout  time.Duration
}

const defaultWarmIdleTimeout = 120 * time.Second

func NewService(captures CaptureProvider, clipboard ClipboardProvider) *Service {
	service := &Service{
		captures:        captures,
		clipboard:       clipboard,
		now:             time.Now,
		timeout:         defaultOCRTimeout,
		warmIdleTimeout: defaultWarmIdleTimeout,
	}
	service.runner = service.runLocalOCRBridge
	return service
}

// Close shuts down any persistent warm RapidOCR worker process cleanly.
func (s *Service) Close() {
	if s == nil {
		return
	}
	s.warmMu.Lock()
	defer s.warmMu.Unlock()
	s.stopWarmWorkerLocked()
}

func RegisterAIClient(service *Service, client AIClient) {
	if service == nil {
		return
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	service.aiClient = client
}

func (s *Service) ApplyAIOCRPolicy(policy AIOCRPolicy) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.aiPolicy = normalizeAIOCRPolicy(policy)
}

func (s *Service) Status() Status {
	s.mu.RLock()
	aiConfigured := s.aiOCRConfiguredLocked()
	policy := s.aiPolicy
	lastErr := s.status.LastError
	lastRunAt := s.status.LastRunAt
	s.mu.RUnlock()
	if aiConfigured {
		return Status{
			Available: true,
			Provider:  firstNonEmpty(policy.Provider, "openai-compatible") + ":" + policy.Model,
			Mode:      "vision_model+rapidocr_fallback",
			LastError: lastErr,
			LastRunAt: lastRunAt,
		}
	}
	status := s.detectStatus()
	if lastErr != "" {
		status.LastError = lastErr
	}
	if lastRunAt != 0 {
		status.LastRunAt = lastRunAt
	}
	return status
}

// LocalStatus reports availability and provider for local-only RapidOCR without remote AI fallback.
func (s *Service) LocalStatus() Status {
	status := s.detectStatus()
	s.mu.RLock()
	if s.status.LastError != "" && !status.Available {
		status.LastError = s.status.LastError
	}
	if s.status.LastRunAt != 0 {
		status.LastRunAt = s.status.LastRunAt
	}
	s.mu.RUnlock()
	return status
}

func (s *Service) LastResult() Result {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.last
}

func (s *Service) RecognizeCapture(captureID string) Result {
	return s.recognizeCaptureWithPolicy(captureID, "capture_history", s.defaultPolicy())
}

// RecognizeCaptureLocal runs OCR strictly locally without sending screenshots to remote AI endpoints.
func (s *Service) RecognizeCaptureLocal(captureID string) Result {
	return s.recognizeCaptureWithPolicy(captureID, "capture_history", AIOCRPolicy{})
}

func (s *Service) recognizeCaptureWithPolicy(captureID string, source string, policy AIOCRPolicy) Result {
	captureID = strings.TrimSpace(captureID)
	if captureID == "" {
		return s.record(Result{OK: false, Source: source, Error: "缺少截图记录 ID"})
	}
	if s.captures == nil {
		return s.record(Result{OK: false, Source: source, CaptureID: captureID, Error: "截图历史服务不可用"})
	}
	entry := s.captures.Entry(captureID)
	if entry.ID == "" || strings.TrimSpace(entry.ImagePath) == "" {
		return s.record(Result{OK: false, Source: source, CaptureID: captureID, Error: "未找到截图记录"})
	}
	result := s.recognizeImageWithPolicy(entry.ImagePath, source, policy)
	result.CaptureID = entry.ID
	result.Width = entry.Width
	result.Height = entry.Height
	return s.record(result)
}

func (s *Service) RecognizeCurrentScreen() Result {
	if s.captures == nil {
		return s.record(Result{OK: false, Source: "current_screen", Error: "截图历史服务不可用"})
	}
	status := s.captures.CaptureScreen("ocr_current_screen")
	if status.LastCaptureError != "" {
		return s.record(Result{OK: false, Source: "current_screen", Error: status.LastCaptureError})
	}
	capture, ok := latestCapture(status.Entries, "ocr_current_screen")
	if !ok {
		return s.record(Result{OK: false, Source: "current_screen", Error: "截图服务未返回 OCR 记录"})
	}
	result := s.recognizeImage(capture.ImagePath, "current_screen")
	result.CaptureID = capture.ID
	result.Width = capture.Width
	result.Height = capture.Height
	return s.record(result)
}

func (s *Service) RecognizeClipboardImage(clipboardID string) Result {
	return s.recognizeClipboardImageWithPolicy(clipboardID, "clipboard_history", s.defaultPolicy())
}

// RecognizeClipboardImageLocal runs OCR strictly locally without sending clipboard images to remote AI endpoints.
func (s *Service) RecognizeClipboardImageLocal(clipboardID string) Result {
	return s.recognizeClipboardImageWithPolicy(clipboardID, "clipboard_history", AIOCRPolicy{})
}

func (s *Service) recognizeClipboardImageWithPolicy(clipboardID string, source string, policy AIOCRPolicy) Result {
	clipboardID = strings.TrimSpace(clipboardID)
	if clipboardID == "" {
		return s.record(Result{OK: false, Source: source, Error: "缺少剪贴板记录 ID"})
	}
	if s.clipboard == nil {
		return s.record(Result{OK: false, Source: source, ClipboardID: clipboardID, Error: "剪贴板历史服务不可用"})
	}
	entry := s.clipboard.Entry(clipboardID)
	if entry.ID == "" || entry.Type != clipboardhistory.EntryImage || strings.TrimSpace(entry.ImagePath) == "" {
		return s.record(Result{OK: false, Source: source, ClipboardID: clipboardID, Error: "未找到剪贴板图片"})
	}
	result := s.recognizeImageWithPolicy(entry.ImagePath, source, policy)
	result.ClipboardID = entry.ID
	result.Width = entry.Width
	result.Height = entry.Height
	return s.record(result)
}

func (s *Service) RecognizePinnedCapture(captureID string) Result {
	captureID = strings.TrimSpace(captureID)
	if captureID == "" {
		return s.record(Result{OK: false, Source: "pinned_capture", Error: "缺少截图记录 ID"})
	}
	if s.captures == nil {
		return s.record(Result{OK: false, Source: "pinned_capture", CaptureID: captureID, Error: "截图历史服务不可用"})
	}
	entry := s.captures.Entry(captureID)
	if entry.ID == "" || strings.TrimSpace(entry.ImagePath) == "" {
		return s.record(Result{OK: false, Source: "pinned_capture", CaptureID: captureID, Error: "未找到截图记录"})
	}
	result := s.recognizeImageWithOptions(entry.ImagePath, "pinned_capture", s.defaultPolicy(), regionPrefer)
	result.CaptureID = entry.ID
	if entry.Width > 0 && entry.Height > 0 {
		result.Width = entry.Width
		result.Height = entry.Height
	}
	return s.record(result)
}

func (s *Service) RecognizePinnedClipboardImage(clipboardID string) Result {
	clipboardID = strings.TrimSpace(clipboardID)
	if clipboardID == "" {
		return s.record(Result{OK: false, Source: "pinned_clipboard", Error: "缺少剪贴板记录 ID"})
	}
	if s.clipboard == nil {
		return s.record(Result{OK: false, Source: "pinned_clipboard", ClipboardID: clipboardID, Error: "剪贴板历史服务不可用"})
	}
	entry := s.clipboard.Entry(clipboardID)
	if entry.ID == "" || entry.Type != clipboardhistory.EntryImage || strings.TrimSpace(entry.ImagePath) == "" {
		return s.record(Result{OK: false, Source: "pinned_clipboard", ClipboardID: clipboardID, Error: "未找到剪贴板图片"})
	}
	result := s.recognizeImageWithOptions(entry.ImagePath, "pinned_clipboard", s.defaultPolicy(), regionPrefer)
	result.ClipboardID = entry.ID
	if entry.Width > 0 && entry.Height > 0 {
		result.Width = entry.Width
		result.Height = entry.Height
	}
	return s.record(result)
}

func (s *Service) RecognizePinnedImagePath(path string) Result {
	return s.record(s.recognizeImageWithOptions(path, "pinned_image", s.defaultPolicy(), regionPrefer))
}

func (s *Service) RecognizeImagePath(path string) Result {
	return s.record(s.recognizeImage(path, "image_path"))
}

func (s *Service) RecognizeImageRegions(path string) Result {
	policy := s.defaultPolicy()
	if aiOCRPolicySupportsRegions(policy) {
		return s.record(s.recognizeImageWithOptions(path, "image_regions", policy, regionRequire))
	}
	// Generic vision models return plain text; keep local OCR for coordinate redaction.
	return s.record(s.recognizeImageWithOptions(path, "image_regions", AIOCRPolicy{}, regionNone))
}

type regionMode uint8

const (
	regionNone regionMode = iota
	regionPrefer
	regionRequire
)

func aiOCRPolicySupportsRegions(policy AIOCRPolicy) bool {
	if !aiOCRPolicyReady(policy) {
		return false
	}
	model := strings.ToLower(strings.TrimSpace(policy.Model))
	return strings.Contains(model, "paddle") || strings.Contains(model, "ppocr")
}

func (s *Service) recognizeImage(path string, source string) Result {
	return s.recognizeImageWithOptions(path, source, s.defaultPolicy(), regionNone)
}

func (s *Service) recognizeImageWithPolicy(path string, source string, policy AIOCRPolicy) Result {
	return s.recognizeImageWithOptions(path, source, policy, regionNone)
}

func (s *Service) recognizeImageWithOptions(path string, source string, policy AIOCRPolicy, mode regionMode) Result {
	path = strings.TrimSpace(path)
	if path == "" {
		return Result{OK: false, Source: source, Error: "缺少图片路径"}
	}
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		return Result{OK: false, Source: source, ImagePath: path, Error: "图片文件不存在"}
	}
	timeout := s.timeout
	if timeout <= 0 {
		timeout = defaultOCRTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	output, status := s.runConfiguredOCR(ctx, path, policy, mode)
	result := Result{
		OK:           output.OK,
		Text:         strings.TrimSpace(output.Text),
		Lines:        cleanLines(output.Lines),
		Source:       source,
		ImagePath:    path,
		Provider:     firstNonEmpty(output.Provider, status.Provider, localOCRProvider),
		ElapsedMs:    output.ElapsedMs,
		Error:        strings.TrimSpace(output.Error),
		RecognizedAt: s.now().Unix(),
	}
	if result.OK {
		if w, h := readImageDimensions(path); w > 0 && h > 0 {
			result.Width = w
			result.Height = h
		}
		result.Sensitive = looksSensitiveText(result.Text)
		if result.Text == "" {
			result.Error = ""
		}
	} else if result.Error == "" {
		result.Error = firstNonEmpty(status.LastError, "OCR 不可用")
	}
	s.mu.Lock()
	s.status = status
	s.status.LastRunAt = result.RecognizedAt
	if !result.OK {
		s.status.LastError = result.Error
	} else {
		s.status.LastError = ""
	}
	s.mu.Unlock()
	return result
}

func (s *Service) runConfiguredOCR(ctx context.Context, imagePath string, policy AIOCRPolicy, mode regionMode) (bridgeOutput, Status) {
	s.mu.RLock()
	client := s.aiClient
	runner := s.runner
	s.mu.RUnlock()
	if runner == nil {
		runner = s.runLocalOCRBridge
	}
	if !aiOCRPolicyReady(policy) || client == nil {
		return runner(ctx, imagePath)
	}

	needRegions := mode == regionRequire || (mode == regionPrefer && aiOCRPolicySupportsRegions(policy))
	requireRegions := mode == regionRequire

	started := time.Now()
	result, err := client.RecognizeImageOCR(ctx, AIOCRJob{
		Provider:    policy.Provider,
		BaseURL:     policy.BaseURL,
		Model:       policy.Model,
		APIKey:      policy.APIKey,
		ImagePath:   imagePath,
		NeedRegions: needRegions,
	})
	lines := cleanLines(result.Lines)
	if err == nil && strings.TrimSpace(result.Text) != "" && (!requireRegions || linesHaveGeometry(lines)) {
		return buildAIBridgeOutput(policy, result, lines, started)
	}

	// If region-preferred prompting failed or returned empty text, retry once
	// with standard OCR prompting before falling back to local OCR.
	if mode == regionPrefer && needRegions {
		fallbackRes, fallbackErr := client.RecognizeImageOCR(ctx, AIOCRJob{
			Provider:    policy.Provider,
			BaseURL:     policy.BaseURL,
			Model:       policy.Model,
			ImagePath:   imagePath,
			NeedRegions: false,
		})
		fallbackLines := cleanLines(fallbackRes.Lines)
		if fallbackErr == nil && strings.TrimSpace(fallbackRes.Text) != "" {
			return buildAIBridgeOutput(policy, fallbackRes, fallbackLines, started)
		}
		if fallbackErr != nil && err == nil {
			err = fallbackErr
		}
	}

	aiError := "大模型 OCR 返回空内容"
	if err != nil {
		aiError = err.Error()
	} else if requireRegions && !linesHaveGeometry(lines) {
		aiError = "大模型 OCR 未返回文字坐标"
	}
	localCtx := ctx
	var localCancel context.CancelFunc
	if !errors.Is(ctx.Err(), context.Canceled) {
		// Always give local RapidOCR fallback a fresh 30s timeout budget when
		// remote AI fails or times out so remaining deadline exhaustion never
		// starves local OCR.
		localCtx, localCancel = context.WithTimeout(context.Background(), 30*time.Second)
		defer localCancel()
	}
	output, status := runner(localCtx, imagePath)
	if !output.OK {
		output.Error = firstNonEmpty(output.Error, status.LastError, "本地 OCR 不可用")
		output.Error = fmt.Sprintf("大模型 OCR 失败: %s；已尝试本地 OCR: %s", aiError, output.Error)
		status.LastError = output.Error
	}
	return output, status
}

func buildAIBridgeOutput(policy AIOCRPolicy, result AIResult, lines []Line, started time.Time) (bridgeOutput, Status) {
	elapsed := result.ElapsedMs
	if elapsed <= 0 {
		elapsed = int(time.Since(started) / time.Millisecond)
	}
	provider := firstNonEmpty(result.Provider, policy.Provider+":"+policy.Model)
	return bridgeOutput{
			OK:        true,
			Provider:  provider,
			Text:      strings.TrimSpace(result.Text),
			Lines:     lines,
			ElapsedMs: elapsed,
		}, Status{
			Available: true,
			Provider:  provider,
			Mode:      "vision_model",
		}
}

func readImageDimensions(path string) (int, int) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

func linesHaveGeometry(lines []Line) bool {
	for _, line := range lines {
		if line.Rect.Width > 0 && line.Rect.Height > 0 {
			return true
		}
	}
	return false
}

func (s *Service) defaultPolicy() AIOCRPolicy {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.aiPolicy
}

func (s *Service) runLocalOCRBridge(ctx context.Context, imagePath string) (bridgeOutput, Status) {
	status := s.detectStatus()
	if !status.Available {
		return bridgeOutput{OK: false, Provider: status.Provider, Error: status.LastError}, status
	}
	bridgePath, err := writeBridgeFile()
	if err != nil {
		status.Available = false
		status.LastError = err.Error()
		return bridgeOutput{OK: false, Provider: status.Provider, Error: status.LastError}, status
	}
	status.BridgePath = bridgePath

	if out, nextStatus, handled := s.runWarmOCRBridge(ctx, status, bridgePath, imagePath); handled {
		return out, nextStatus
	}
	return s.runSingleShotOCRBridge(ctx, status, bridgePath, imagePath)
}

func (s *Service) stopWarmWorkerLocked() {
	w := s.warm
	if w == nil {
		return
	}
	s.warm = nil
	if w.idleTimer != nil {
		w.idleTimer.Stop()
		w.idleTimer = nil
	}
	if w.stdin != nil {
		_ = w.stdin.Close()
	}
	if w.cmd != nil {
		if w.cmd.Cancel != nil {
			_ = w.cmd.Cancel()
		} else if w.cmd.Process != nil {
			_ = w.cmd.Process.Kill()
		}
	}
	if w.cleanupTree != nil {
		w.cleanupTree()
	}
	if w.waitDone != nil {
		select {
		case <-w.waitDone:
		case <-time.After(2 * time.Second):
		}
	}
}

func (s *Service) startWarmWorkerLocked(pythonPath, bridgePath string) (*warmBridgeProcess, error) {
	idleSec := int(s.warmIdleTimeout / time.Second)
	if idleSec <= 0 {
		idleSec = int(defaultWarmIdleTimeout / time.Second)
	}
	cmd := exec.Command(pythonPath, bridgePath, "--serve", "--idle-timeout", fmt.Sprintf("%d", idleSec))
	cmd.Env = ocrCommandEnv(os.Environ())
	configureOCRCommand(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderrBuf := &lockedBuffer{}
	cmd.Stderr = stderrBuf
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	cleanupTree := attachOCRProcessTree(cmd)
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()
	w := &warmBridgeProcess{
		pythonPath:  pythonPath,
		bridgePath:  bridgePath,
		cmd:         cmd,
		stdin:       stdin,
		stdout:      bufio.NewReaderSize(stdoutPipe, 64*1024),
		stderr:      stderrBuf,
		cleanupTree: cleanupTree,
		waitDone:    waitDone,
	}
	s.warm = w
	return w, nil
}

func (s *Service) resetWarmIdleTimerLocked(w *warmBridgeProcess) {
	if w == nil {
		return
	}
	if w.idleTimer != nil {
		w.idleTimer.Stop()
	}
	idle := s.warmIdleTimeout
	if idle <= 0 {
		idle = defaultWarmIdleTimeout
	}
	w.idleTimer = time.AfterFunc(idle, func() {
		s.warmMu.Lock()
		defer s.warmMu.Unlock()
		if s.warm == w {
			s.stopWarmWorkerLocked()
		}
	})
}

func (s *Service) runWarmOCRBridge(ctx context.Context, status Status, bridgePath, imagePath string) (bridgeOutput, Status, bool) {
	s.warmMu.Lock()
	defer s.warmMu.Unlock()

	if s.warm != nil {
		select {
		case <-s.warm.waitDone:
			s.stopWarmWorkerLocked()
		default:
		}
		if s.warm != nil && (s.warm.pythonPath != status.PythonPath || s.warm.bridgePath != bridgePath) {
			s.stopWarmWorkerLocked()
		}
	}

	w := s.warm
	if w == nil {
		var err error
		w, err = s.startWarmWorkerLocked(status.PythonPath, bridgePath)
		if err != nil {
			return bridgeOutput{}, status, false
		}
	}
	if w.idleTimer != nil {
		w.idleTimer.Stop()
	}

	reqBytes, err := json.Marshal(struct {
		ImagePath string `json:"imagePath"`
	}{ImagePath: imagePath})
	if err != nil {
		return bridgeOutput{}, status, false
	}
	reqBytes = append(reqBytes, '\n')
	if _, err := w.stdin.Write(reqBytes); err != nil {
		s.stopWarmWorkerLocked()
		return bridgeOutput{}, status, false
	}

	type readResult struct {
		line []byte
		err  error
	}
	lineCh := make(chan readResult, 1)
	go func() {
		line, readErr := w.stdout.ReadBytes('\n')
		lineCh <- readResult{line: line, err: readErr}
	}()

	select {
	case <-ctx.Done():
		s.stopWarmWorkerLocked()
		if errors.Is(ctx.Err(), context.Canceled) {
			status.LastError = "OCR 已取消"
		} else {
			status.LastError = "OCR 执行超时"
		}
		return bridgeOutput{OK: false, Provider: status.Provider, Error: status.LastError}, status, true

	case res := <-lineCh:
		if res.err != nil {
			s.stopWarmWorkerLocked()
			return bridgeOutput{}, status, false
		}
		raw := bytes.TrimSpace(res.line)
		var output bridgeOutput
		if err := json.Unmarshal(raw, &output); err != nil {
			s.stopWarmWorkerLocked()
			return bridgeOutput{}, status, false
		}
		if output.Provider == "" {
			output.Provider = status.Provider
		}
		if !output.OK && output.Error != "" {
			status.LastError = output.Error
		}
		s.resetWarmIdleTimerLocked(w)
		return output, status, true
	}
}

func (s *Service) runSingleShotOCRBridge(ctx context.Context, status Status, bridgePath, imagePath string) (bridgeOutput, Status) {
	cmd := exec.CommandContext(ctx, status.PythonPath, bridgePath, imagePath)
	cmd.Env = ocrCommandEnv(os.Environ())
	configureOCRCommand(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		status.LastError = err.Error()
		return bridgeOutput{OK: false, Provider: status.Provider, Error: status.LastError}, status
	}
	cleanupTree := attachOCRProcessTree(cmd)
	defer cleanupTree()
	err := cmd.Wait()
	if err != nil {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				status.LastError = "OCR 已取消"
			} else {
				status.LastError = "OCR 执行超时"
			}
		} else if trimmed := strings.TrimSpace(stderr.String()); trimmed != "" {
			status.LastError = trimmed
		} else {
			status.LastError = err.Error()
		}
		return bridgeOutput{OK: false, Provider: status.Provider, Error: status.LastError}, status
	}
	raw := stdout.Bytes()
	var output bridgeOutput
	if err := json.Unmarshal(raw, &output); err != nil {
		status.LastError = "OCR 输出解析失败: " + err.Error()
		return bridgeOutput{OK: false, Provider: status.Provider, Error: status.LastError}, status
	}
	if output.Provider == "" {
		output.Provider = status.Provider
	}
	if !output.OK && output.Error != "" {
		status.LastError = output.Error
	}
	return output, status
}

func (s *Service) aiOCRConfiguredLocked() bool {
	return aiOCRPolicyReady(s.aiPolicy) && s.aiClient != nil
}

func normalizeAIOCRPolicy(policy AIOCRPolicy) AIOCRPolicy {
	policy.Provider = strings.TrimSpace(policy.Provider)
	if policy.Provider == "" {
		policy.Provider = "openai-compatible"
	}
	policy.BaseURL = strings.TrimSpace(policy.BaseURL)
	policy.Model = strings.TrimSpace(policy.Model)
	policy.APIKey = strings.TrimSpace(policy.APIKey)
	return policy
}

func aiOCRPolicyReady(policy AIOCRPolicy) bool {
	if !policy.Enabled {
		return false
	}
	provider := strings.ToLower(strings.TrimSpace(policy.Provider))
	return strings.TrimSpace(policy.Model) != "" && provider != "" && provider != "disabled" && provider != "none" && provider != "off"
}

func (s *Service) detectStatus() Status {
	cacheKey := os.Getenv("FANCUN_OCR_PYTHON") + "|" + os.Getenv("FANCUN_OCR_ALLOW_DEV_FALLBACK") + "|" + os.Getenv("LOCALAPPDATA")
	now := s.now()
	s.detectMu.Lock()
	if s.detectCacheKey == cacheKey && !s.detectCacheAt.IsZero() && now.Sub(s.detectCacheAt) < 15*time.Second {
		cached := s.detectCacheValue
		s.detectMu.Unlock()
		return cached
	}
	s.detectMu.Unlock()

	status := detectStatusUncached()

	s.detectMu.Lock()
	s.detectCacheKey = cacheKey
	s.detectCacheAt = now
	s.detectCacheValue = status
	s.detectMu.Unlock()
	return status
}

func detectStatusUncached() Status {
	status := Status{Provider: localOCRProvider, Mode: "python"}
	if env := strings.TrimSpace(os.Getenv("FANCUN_OCR_PYTHON")); env != "" {
		status.PythonPath = env
		status.Available = fileExists(env)
		if !status.Available {
			status.LastError = "FANCUN_OCR_PYTHON 指向的 Python 不存在"
		}
		return status
	}
	if path := findFancunOCRPython(); path != "" {
		status.PythonPath = path
		status.Available = true
		return status
	}
	lookups := []string{"python3", "python"}
	if runtime.GOOS == "windows" {
		lookups = []string{"python", "python3"}
	}
	for _, bin := range lookups {
		if pyPath, err := exec.LookPath(bin); err == nil && pyPath != "" {
			status.PythonPath = pyPath
			status.Available = true
			return status
		}
	}
	status.LastError = "未找到 Fancun OCR Python。请配置 FANCUN_OCR_PYTHON，或安装 Fancun 专用 OCR runtime 到 %LOCALAPPDATA%\\Fancun\\ocr-python。"
	return status
}

func (s *Service) record(result Result) Result {
	if result.RecognizedAt == 0 {
		result.RecognizedAt = s.now().Unix()
	}
	if result.Provider == "" {
		result.Provider = localOCRProvider
	}
	if result.OK && result.Text == "" && result.Error == "" {
		result.Error = "未识别到文字"
	}
	if !result.OK && result.Error == "" {
		result.Error = "OCR 不可用"
	}
	s.mu.Lock()
	s.last = result
	s.mu.Unlock()
	return result
}

var (
	bridgeWriteMu   sync.Mutex
	bridgeWritePath string
)

func writeBridgeFile() (string, error) {
	bridgeWriteMu.Lock()
	defer bridgeWriteMu.Unlock()
	if bridgeWritePath != "" && fileExists(bridgeWritePath) {
		return bridgeWritePath, nil
	}
	raw, err := bridgeFS.ReadFile("rapidocr_bridge.py")
	if err != nil {
		return "", err
	}
	sum := sha1.Sum(raw)
	name := "fancun-rapidocr-" + hex.EncodeToString(sum[:6]) + ".py"
	path := filepath.Join(os.TempDir(), name)
	if existing, err := os.ReadFile(path); err == nil && string(existing) == string(raw) {
		bridgeWritePath = path
		return path, nil
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return "", err
	}
	bridgeWritePath = path
	return path, nil
}

func ocrCommandEnv(base []string) []string {
	env := make([]string, 0, len(base)+3)
	skip := map[string]bool{
		"PYTHONIOENCODING": true,
		"PYTHONUTF8":       true,
	}
	for _, item := range base {
		key, _, ok := strings.Cut(item, "=")
		if !ok || skip[strings.ToUpper(key)] {
			continue
		}
		env = append(env, item)
	}
	env = append(env,
		"PYTHONIOENCODING=utf-8",
		"PYTHONUTF8=1",
		"FANCUN_OCR_BRIDGE=1",
	)
	return env
}

func findFancunOCRPython() string {
	candidates := []string{}
	if env := strings.TrimSpace(os.Getenv("FANCUN_OCR_HOME")); env != "" {
		candidates = append(candidates, pythonCandidatesIn(env)...)
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		exeDir := filepath.Dir(exe)
		for _, rel := range []string{
			filepath.Join("ocr-python"),
			filepath.Join("runtime", "ocr-python"),
			filepath.Join("runtime", "python"),
			filepath.Join("python"),
		} {
			candidates = append(candidates, pythonCandidatesIn(filepath.Join(exeDir, rel))...)
		}
	}
	if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
		candidates = append(candidates, pythonCandidatesIn(filepath.Join(local, "Fancun", "ocr-python"))...)
		candidates = append(candidates, pythonCandidatesIn(filepath.Join(local, "Fancun", "runtime", "ocr-python"))...)
	}
	if appdata := strings.TrimSpace(os.Getenv("APPDATA")); appdata != "" {
		candidates = append(candidates, pythonCandidatesIn(filepath.Join(appdata, "Fancun", "ocr-python"))...)
	}
	if cacheDir, err := os.UserCacheDir(); err == nil && strings.TrimSpace(cacheDir) != "" {
		candidates = append(candidates, pythonCandidatesIn(filepath.Join(cacheDir, "Fancun", "ocr-python"))...)
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(cfgDir) != "" {
		candidates = append(candidates, pythonCandidatesIn(filepath.Join(cfgDir, "Fancun", "ocr-python"))...)
	}
	for _, candidate := range candidates {
		if fileExists(candidate) {
			return candidate
		}
	}
	return ""
}

func pythonCandidatesIn(root string) []string {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil
	}
	return []string{
		filepath.Join(root, "python.exe"),
		filepath.Join(root, "Scripts", "python.exe"),
		filepath.Join(root, "bin", "python3"),
		filepath.Join(root, "bin", "python"),
		filepath.Join(root, "python3"),
	}
}

func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func latestCapture(entries []capturehistory.Entry, source string) (capturehistory.Entry, bool) {
	var newest capturehistory.Entry
	for _, entry := range entries {
		if source != "" && entry.Source != source {
			continue
		}
		if newest.ID == "" || entry.CreatedAt > newest.CreatedAt {
			newest = entry
		}
	}
	return newest, newest.ID != ""
}

func cleanLines(lines []Line) []Line {
	result := make([]Line, 0, len(lines))
	for _, line := range lines {
		line.Text = strings.TrimSpace(line.Text)
		if line.Text == "" {
			continue
		}
		if line.Confidence < 0 {
			line.Confidence = 0
		}
		result = append(result, line)
	}
	return result
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			return value
		}
	}
	return ""
}

func RuntimeAvailable() bool {
	service := NewService(nil, nil)
	return service.detectStatus().Available
}

func RuntimeNote() string {
	service := NewService(nil, nil)
	status := service.detectStatus()
	if status.Available {
		return fmt.Sprintf("使用 Fancun 本地 RapidOCR bridge，Python=%s；图片不外发。", status.PythonPath)
	}
	return status.LastError
}
