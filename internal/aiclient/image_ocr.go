package aiclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"fancun/internal/ocr"
	"fancun/internal/securestore"

	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

type OpenAICompatibleImageOCR struct {
	HTTPClient    *http.Client
	APIKeyEnv     []string
	SecretTargets []string

	credMu      sync.Mutex
	credCached  string
	credCachedT time.Time
}

const (
	ocrUploadMaxSide          = 2600
	paddleSpottingMaxSide     = 1800
	paddleSpottingMaxTokens   = 3072
	paddleSpottingMaxDepth    = 2
	paddleSpottingMinSplitH   = 160
	paddleSpottingJPEGMinByte = 64 * 1024
)

func NewOpenAICompatibleImageOCR() *OpenAICompatibleImageOCR {
	return &OpenAICompatibleImageOCR{
		HTTPClient:    &http.Client{Timeout: 120 * time.Second},
		APIKeyEnv:     []string{"FANCUN_OCR_API_KEY", "FANCUN_AI_API_KEY", "OPENAI__API_KEY", "OPENAI_API_KEY"},
		SecretTargets: []string{securestore.TargetOpenAIAPIKey},
	}
}

func (o *OpenAICompatibleImageOCR) RecognizeImageOCR(ctx context.Context, job ocr.AIOCRJob) (ocr.AIResult, error) {
	provider := strings.TrimSpace(strings.ToLower(job.Provider))
	if isOllamaGenerateProvider(provider) {
		return o.recognizeImageOllamaGenerate(ctx, job)
	}
	if !isOpenAICompatibleProvider(provider) {
		return ocr.AIResult{}, fmt.Errorf("不支持的大模型 OCR provider: %s", firstNonEmpty(job.Provider, "disabled"))
	}
	model := strings.TrimSpace(job.Model)
	if model == "" {
		return ocr.AIResult{}, errors.New("大模型 OCR model 未配置")
	}
	imagePath := strings.TrimSpace(job.ImagePath)
	if imagePath == "" {
		return ocr.AIResult{}, errors.New("大模型 OCR 图片路径为空")
	}
	rawImage, err := os.ReadFile(imagePath)
	if err != nil {
		return ocr.AIResult{}, fmt.Errorf("读取 OCR 图片失败: %w", err)
	}
	if len(rawImage) == 0 {
		return ocr.AIResult{}, errors.New("OCR 图片为空")
	}
	apiKey := cleanAPIKey(job.APIKey)
	if apiKey == "" {
		apiKey = o.apiKey()
	}
	endpoint := openAIChatCompletionsEndpoint(job.BaseURL)
	if apiKey == "" && strings.HasPrefix(endpoint, "https://api.openai.com/") {
		return ocr.AIResult{}, errors.New("未检测到 FANCUN_OCR_API_KEY、FANCUN_AI_API_KEY 或 OPENAI_API_KEY")
	}

	started := time.Now()
	if job.NeedRegions && isPaddleVLModel(model) {
		text, lines, err := o.recognizePaddleSpottingWithAutoTile(ctx, endpoint, apiKey, model, rawImage, imageMimeType(imagePath), 0)
		if err != nil {
			return ocr.AIResult{}, err
		}
		if text == "" {
			return ocr.AIResult{}, errors.New("大模型 OCR provider 返回空内容")
		}
		return ocr.AIResult{
			Provider:  "vision:" + model,
			Text:      text,
			Lines:     lines,
			ElapsedMs: int(time.Since(started) / time.Millisecond),
		}, nil
	}

	imagePayload, err := buildOCRImagePayload(rawImage, imageMimeType(imagePath))
	if err != nil {
		return ocr.AIResult{}, err
	}
	text, lines, _, err := o.postVisionOCRPayload(ctx, endpoint, apiKey, model, false, imagePayload)
	if err != nil {
		return ocr.AIResult{}, err
	}
	if text == "" {
		return ocr.AIResult{}, errors.New("大模型 OCR provider 返回空内容")
	}
	return ocr.AIResult{
		Provider:  "vision:" + model,
		Text:      text,
		Lines:     lines,
		ElapsedMs: int(time.Since(started) / time.Millisecond),
	}, nil
}

func (o *OpenAICompatibleImageOCR) recognizePaddleSpottingWithAutoTile(
	ctx context.Context,
	endpoint, apiKey, model string,
	rawImage []byte,
	mimeType string,
	depth int,
) (string, []ocr.Line, error) {
	payload := preparePaddleSpottingPayload(rawImage, mimeType)
	text, lines, finishReason, err := o.postVisionOCRPayload(ctx, endpoint, apiKey, model, true, payload)
	if err != nil {
		return "", nil, err
	}
	if !strings.EqualFold(finishReason, "length") {
		return text, lines, nil
	}

	// Output hit max_tokens (e.g. ultra-dense table screenshot). Automatically split into
	// two overlapping horizontal strips and run both concurrently to avoid truncation/timeouts.
	if depth >= paddleSpottingMaxDepth {
		return "", nil, errors.New("图片文字过于密集，分片识别仍超限，为防漏打码已自动拦截")
	}
	srcImg, _, decErr := image.Decode(bytes.NewReader(rawImage))
	if decErr != nil {
		return "", nil, errors.New("图片识图结果不完整且无法分片重试，为防漏打码已自动拦截")
	}
	b := srcImg.Bounds()
	w, h := b.Dx(), b.Dy()
	if h < paddleSpottingMinSplitH || w <= 0 {
		return "", nil, errors.New("图片识图结果不完整且尺寸过小无法继续分片，为防漏打码已自动拦截")
	}

	overlap := min(32, max(16, h/10))
	mid := h / 2
	topY0, topY1 := 0, min(h, mid+overlap)
	botY0, botY1 := max(0, mid-overlap), h

	topBytes, err1 := encodeSubImageJPEG(srcImg, image.Rect(b.Min.X, b.Min.Y+topY0, b.Max.X, b.Min.Y+topY1))
	botBytes, err2 := encodeSubImageJPEG(srcImg, image.Rect(b.Min.X, b.Min.Y+botY0, b.Max.X, b.Min.Y+botY1))
	if err1 != nil || err2 != nil {
		return "", nil, fmt.Errorf("构造 OCR 分片失败: %v / %v", err1, err2)
	}

	type tileRes struct {
		lines []ocr.Line
		err   error
	}
	topCh := make(chan tileRes, 1)
	botCh := make(chan tileRes, 1)
	go func() {
		_, l, e := o.recognizePaddleSpottingWithAutoTile(ctx, endpoint, apiKey, model, topBytes, "image/jpeg", depth+1)
		topCh <- tileRes{lines: l, err: e}
	}()
	go func() {
		_, l, e := o.recognizePaddleSpottingWithAutoTile(ctx, endpoint, apiKey, model, botBytes, "image/jpeg", depth+1)
		botCh <- tileRes{lines: l, err: e}
	}()

	rTop := <-topCh
	rBot := <-botCh
	if rTop.err != nil {
		return "", nil, rTop.err
	}
	if rBot.err != nil {
		return "", nil, rBot.err
	}

	merged := make([]ocr.Line, 0, len(rTop.lines)+len(rBot.lines))
	merged = append(merged, rTop.lines...)
	for _, bl := range rBot.lines {
		if bl.Rect.Width > 0 && bl.Rect.Height > 0 {
			bl.Rect.Y += botY0
		}
		if isDuplicateOverlapLine(merged, bl) {
			continue
		}
		merged = append(merged, bl)
	}
	parts := make([]string, 0, len(merged))
	for _, l := range merged {
		if t := strings.TrimSpace(l.Text); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n"), merged, nil
}

func isDuplicateOverlapLine(existing []ocr.Line, cand ocr.Line) bool {
	candText := strings.TrimSpace(cand.Text)
	if candText == "" || cand.Rect.Width <= 0 || cand.Rect.Height <= 0 {
		return false
	}
	candCY := cand.Rect.Y + cand.Rect.Height/2
	candCX := cand.Rect.X + cand.Rect.Width/2
	for _, ex := range existing {
		if strings.TrimSpace(ex.Text) != candText || ex.Rect.Width <= 0 || ex.Rect.Height <= 0 {
			continue
		}
		exCY := ex.Rect.Y + ex.Rect.Height/2
		exCX := ex.Rect.X + ex.Rect.Width/2
		dy := candCY - exCY
		if dy < 0 {
			dy = -dy
		}
		dx := candCX - exCX
		if dx < 0 {
			dx = -dx
		}
		yTol := max(12, max(ex.Rect.Height, cand.Rect.Height)/2)
		xTol := max(24, max(ex.Rect.Width, cand.Rect.Width)/3)
		if dy <= yTol && dx <= xTol {
			return true
		}
	}
	return false
}

func encodeSubImageJPEG(src image.Image, rect image.Rectangle) ([]byte, error) {
	w, h := rect.Dx(), rect.Dy()
	if w <= 0 || h <= 0 {
		return nil, errors.New("empty crop rect")
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBAModel.Convert(src.At(rect.Min.X+x, rect.Min.Y+y)).(color.RGBA)
			if c.A < 255 {
				// Composite onto white background before JPEG encoding.
				a := uint32(c.A)
				inv := 255 - a
				c.R = uint8((uint32(c.R)*a + 255*inv) / 255)
				c.G = uint8((uint32(c.G)*a + 255*inv) / 255)
				c.B = uint8((uint32(c.B)*a + 255*inv) / 255)
				c.A = 255
			}
			dst.SetRGBA(x, y, c)
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 90}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func preparePaddleSpottingPayload(rawImage []byte, mimeType string) ocrImagePayload {
	payload := ocrImagePayload{
		Data:     rawImage,
		MimeType: mimeType,
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(rawImage))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return payload
	}
	payload.Width = cfg.Width
	payload.Height = cfg.Height
	payload.OrigWidth = cfg.Width
	payload.OrigHeight = cfg.Height

	needResize := cfg.Width > paddleSpottingMaxSide || cfg.Height > paddleSpottingMaxSide
	needJPEG := mimeType != "image/jpeg" && len(rawImage) > paddleSpottingJPEGMinByte
	if !needResize && !needJPEG {
		return payload
	}
	src, _, err := image.Decode(bytes.NewReader(rawImage))
	if err != nil {
		return payload
	}
	bounds := src.Bounds()
	dstW, dstH := cfg.Width, cfg.Height
	if needResize {
		scale := float64(paddleSpottingMaxSide) / float64(max(cfg.Width, cfg.Height))
		dstW = max(1, int(math.Round(float64(cfg.Width)*scale)))
		dstH = max(1, int(math.Round(float64(cfg.Height)*scale)))
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.RGBA{R: 255, G: 255, B: 255, A: 255}}, image.Point{}, draw.Src)
	xdraw.BiLinear.Scale(dst, dst.Bounds(), src, bounds, draw.Over, nil)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 90}); err != nil {
		return payload
	}
	payload.Data = out.Bytes()
	payload.MimeType = "image/jpeg"
	payload.Width = dstW
	payload.Height = dstH
	payload.Resized = needResize
	return payload
}

func (o *OpenAICompatibleImageOCR) postVisionOCRPayload(
	ctx context.Context,
	endpoint, apiKey, model string,
	spotting bool,
	imagePayload ocrImagePayload,
) (string, []ocr.Line, string, error) {
	detail := "high"
	if spotting {
		// Omit detail="high" for PaddleOCR-VL Spotting so dynamic resolution avoids over-tiling timeouts.
		detail = ""
	}
	imageURLPart := visionContentPart{
		Type: "image_url",
		ImageURL: &visionImageURL{
			URL:    "data:" + imagePayload.MimeType + ";base64," + base64.StdEncoding.EncodeToString(imagePayload.Data),
			Detail: detail,
		},
	}
	var messages []visionChatMessage
	var maxTokens int
	if spotting {
		maxTokens = paddleSpottingMaxTokens
		messages = []visionChatMessage{
			{
				Role: "user",
				Content: []visionContentPart{
					{Type: "text", Text: "Spotting:"},
					imageURLPart,
				},
			},
		}
	} else {
		messages = []visionChatMessage{
			{
				Role:    "system",
				Content: "你是 Fancun 的视觉 OCR 引擎。只识别图片中实际可见的文字，保持原文语言，按阅读顺序输出纯文本；不要解释、不要 Markdown、不要编造不可见内容，密钥和 token 只输出占位符 [REDACTED]。",
			},
			{
				Role: "user",
				Content: []visionContentPart{
					{Type: "text", Text: "ocr this image"},
					imageURLPart,
				},
			},
		}
	}
	payload := visionChatCompletionRequest{
		Model:       model,
		Temperature: 0,
		MaxTokens:   maxTokens,
		Messages:    messages,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", nil, "", err
	}
	client := o.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	statusCode, body, err := doHTTPWithRetry(ctx, client, func() (*http.Request, error) {
		request, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if reqErr != nil {
			return nil, reqErr
		}
		request.Header.Set("Content-Type", "application/json")
		if apiKey != "" {
			request.Header.Set("Authorization", "Bearer "+apiKey)
		}
		return request, nil
	})
	if err != nil {
		return "", nil, "", err
	}
	if statusCode < 200 || statusCode >= 300 {
		return "", nil, "", fmt.Errorf("大模型 OCR provider 返回 HTTP %d: %s", statusCode, truncate(string(body), 240))
	}

	var result chatCompletionResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return "", nil, "", err
	}
	if len(result.Choices) == 0 {
		return "", nil, "", errors.New("大模型 OCR provider 未返回 choices")
	}
	choice := result.Choices[0]
	text, lines := parseImageOCRContentWithScale(
		choice.Message.Content,
		imagePayload.Width,
		imagePayload.Height,
		imagePayload.OrigWidth,
		imagePayload.OrigHeight,
	)
	return text, lines, strings.TrimSpace(choice.FinishReason), nil
}

func (o *OpenAICompatibleImageOCR) recognizeImageOllamaGenerate(ctx context.Context, job ocr.AIOCRJob) (ocr.AIResult, error) {
	model := strings.TrimSpace(job.Model)
	if model == "" {
		return ocr.AIResult{}, errors.New("Ollama OCR model 未配置")
	}
	imagePath := strings.TrimSpace(job.ImagePath)
	if imagePath == "" {
		return ocr.AIResult{}, errors.New("Ollama OCR 图片路径为空")
	}
	imagePayload, err := readOCRImagePayload(imagePath)
	if err != nil {
		return ocr.AIResult{}, err
	}

	payload := ollamaGenerateRequest{
		Model:  model,
		Prompt: imageOCRPrompt(),
		Images: []string{base64.StdEncoding.EncodeToString(imagePayload.Data)},
		Stream: false,
		Options: map[string]any{
			"temperature": 0,
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ocr.AIResult{}, err
	}
	client := o.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	started := time.Now()
	endpoint := ollamaGenerateEndpoint(job.BaseURL)
	statusCode, body, err := doHTTPWithRetry(ctx, client, func() (*http.Request, error) {
		request, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if reqErr != nil {
			return nil, reqErr
		}
		request.Header.Set("Content-Type", "application/json")
		return request, nil
	})
	if err != nil {
		return ocr.AIResult{}, err
	}
	if statusCode < 200 || statusCode >= 300 {
		return ocr.AIResult{}, fmt.Errorf("Ollama OCR 返回 HTTP %d: %s", statusCode, truncate(string(body), 240))
	}

	var result ollamaGenerateResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return ocr.AIResult{}, err
	}
	if strings.TrimSpace(result.Error) != "" {
		return ocr.AIResult{}, errors.New("Ollama OCR 返回错误: " + strings.TrimSpace(result.Error))
	}
	text := strings.TrimSpace(result.Response)
	if text == "" {
		return ocr.AIResult{}, errors.New("Ollama OCR 返回空内容")
	}
	return ocr.AIResult{
		Provider:  "ollama-generate:" + model,
		Text:      text,
		Lines:     textToOCRLines(text),
		ElapsedMs: int(time.Since(started) / time.Millisecond),
	}, nil
}

func (o *OpenAICompatibleImageOCR) apiKey() string {
	envs := o.APIKeyEnv
	if len(envs) == 0 {
		envs = []string{"FANCUN_OCR_API_KEY", "FANCUN_AI_API_KEY", "OPENAI__API_KEY", "OPENAI_API_KEY"}
	}
	if token := apiKeyFromEnv(envs, true); token != "" {
		return token
	}
	if token := o.cachedCredentialKey(o.SecretTargets); token != "" {
		return token
	}
	return apiKeyFromEnv(envs, false)
}

func (o *OpenAICompatibleImageOCR) cachedCredentialKey(targets []string) string {
	if len(targets) == 0 {
		return ""
	}
	o.credMu.Lock()
	if !o.credCachedT.IsZero() && time.Since(o.credCachedT) < 30*time.Second {
		cached := o.credCached
		o.credMu.Unlock()
		return cached
	}
	o.credMu.Unlock()

	token := apiKeyFromCredentialManagerWithReader(targets, securestore.Read)

	o.credMu.Lock()
	o.credCached = token
	o.credCachedT = time.Now()
	o.credMu.Unlock()
	return token
}

type credentialReadFunc func(target string) (string, bool, error)

func apiKeyFromSources(envs []string, targets []string) string {
	return apiKeyFromSourcesWithReader(envs, targets, securestore.Read)
}

func apiKeyFromSourcesWithReader(envs []string, targets []string, read credentialReadFunc) string {
	if token := apiKeyFromEnv(envs, true); token != "" {
		return token
	}
	if token := apiKeyFromCredentialManagerWithReader(targets, read); token != "" {
		return token
	}
	return apiKeyFromEnv(envs, false)
}

func apiKeyFromEnv(envs []string, fancunOnly bool) string {
	for _, name := range envs {
		if isFancunAPIKeyEnv(name) != fancunOnly {
			continue
		}
		if value := cleanAPIKey(os.Getenv(name)); value != "" {
			return value
		}
	}
	return ""
}

func apiKeyFromCredentialManagerWithReader(targets []string, read credentialReadFunc) string {
	if read == nil {
		return ""
	}
	for _, target := range targets {
		value, ok, err := read(target)
		if err == nil && ok {
			if token := cleanAPIKey(value); token != "" {
				return token
			}
		}
	}
	return ""
}

func isFancunAPIKeyEnv(name string) bool {
	return strings.HasPrefix(strings.ToUpper(strings.TrimSpace(name)), "FANCUN_")
}

var (
	ocrRetryMaxAttempts = 3
	ocrRetryBaseDelay   = 300 * time.Millisecond
	ocrRetryMaxDelay    = 5 * time.Second
)

func isRetryableHTTPStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func retryDelayForResponse(resp *http.Response, attempt int) time.Duration {
	if resp != nil {
		if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
			if secs, err := strconv.Atoi(ra); err == nil && secs > 0 {
				d := time.Duration(secs) * time.Second
				if d > ocrRetryMaxDelay {
					d = ocrRetryMaxDelay
				}
				return d
			}
		}
	}
	delay := ocrRetryBaseDelay * time.Duration(1<<uint(attempt))
	if delay > ocrRetryMaxDelay {
		delay = ocrRetryMaxDelay
	}
	return delay
}

func doHTTPWithRetry(ctx context.Context, client *http.Client, makeReq func() (*http.Request, error)) (int, []byte, error) {
	maxAttempts := ocrRetryMaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	var lastStatus int
	var lastBody []byte
	for attempt := 0; attempt < maxAttempts; attempt++ {
		req, err := makeReq()
		if err != nil {
			return 0, nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, err
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
		_ = resp.Body.Close()
		if readErr != nil {
			return 0, nil, readErr
		}
		lastStatus = resp.StatusCode
		lastBody = body
		if !isRetryableHTTPStatus(resp.StatusCode) || attempt == maxAttempts-1 {
			return lastStatus, lastBody, nil
		}
		delay := retryDelayForResponse(resp, attempt)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0, nil, ctx.Err()
		case <-timer.C:
		}
	}
	return lastStatus, lastBody, nil
}

func cleanAPIKey(value string) string {
	value = strings.ReplaceAll(value, "\x00", "")
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	fromAssignment := false
	for _, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if key, candidate, ok := strings.Cut(line, "="); ok {
			normalized := strings.ToUpper(strings.TrimSpace(key))
			if strings.Contains(normalized, "API_KEY") || strings.Contains(normalized, "TOKEN") {
				value = strings.TrimSpace(candidate)
				fromAssignment = true
				break
			}
		}
	}
	value = strings.TrimSpace(value)
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') {
		quote := value[0]
		if end := strings.IndexByte(value[1:], quote); end >= 0 {
			value = value[1 : 1+end]
		} else {
			value = strings.Trim(value, `"'`)
		}
	} else if fromAssignment {
		// In dotenv assignment blocks, strip trailing shell comments (" # ...")
		// without corrupting '#' characters that appear inside unquoted keys.
		for _, sep := range []string{" #", "\t#"} {
			if idx := strings.Index(value, sep); idx >= 0 {
				value = value[:idx]
				break
			}
		}
	}
	value = strings.ReplaceAll(value, "\r", "")
	value = strings.ReplaceAll(value, "\n", "")
	value = strings.ReplaceAll(value, "\x00", "")
	return strings.TrimSpace(value)
}

func imageOCRPrompt() string {
	return `请识别图片中所有可见文字。

要求：
1. 按屏幕阅读顺序输出纯文本，尽量保持换行。
2. 中文、英文、路径、命令和数字都要保留。
3. 删除明显的装饰噪声，不要输出图像描述。
4. 不要输出 Markdown、JSON、前言或解释。
5. 如果看不清或没有文字，只输出“未识别到文字”。`
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func truncate(value string, max int) string {
	value = strings.TrimSpace(value)
	if len(value) <= max {
		return value
	}
	return value[:max] + "..."
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatCompletionChoice struct {
	Message      chatMessage `json:"message"`
	FinishReason string      `json:"finish_reason,omitempty"`
}

type chatCompletionResponse struct {
	Choices []chatCompletionChoice `json:"choices"`
}

type visionChatCompletionRequest struct {
	Model       string              `json:"model"`
	Messages    []visionChatMessage `json:"messages"`
	Temperature float64             `json:"temperature"`
	MaxTokens   int                 `json:"max_tokens,omitempty"`
}

type visionChatMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type visionContentPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL *visionImageURL `json:"image_url,omitempty"`
}

type visionImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

type ollamaGenerateRequest struct {
	Model   string         `json:"model"`
	Prompt  string         `json:"prompt"`
	Images  []string       `json:"images,omitempty"`
	Stream  bool           `json:"stream"`
	Options map[string]any `json:"options,omitempty"`
}

type ollamaGenerateResponse struct {
	Model    string `json:"model"`
	Response string `json:"response"`
	Done     bool   `json:"done"`
	Error    string `json:"error,omitempty"`
}

type ocrImagePayload struct {
	Data       []byte
	MimeType   string
	Width      int
	Height     int
	OrigWidth  int
	OrigHeight int
	Resized    bool
}

func imageMimeType(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	default:
		return "image/png"
	}
}

func readOCRImagePayload(imagePath string) (ocrImagePayload, error) {
	rawImage, err := os.ReadFile(imagePath)
	if err != nil {
		return ocrImagePayload{}, fmt.Errorf("读取 OCR 图片失败: %w", err)
	}
	return buildOCRImagePayload(rawImage, imageMimeType(imagePath))
}

func buildOCRImagePayload(rawImage []byte, mimeType string) (ocrImagePayload, error) {
	if len(rawImage) == 0 {
		return ocrImagePayload{}, errors.New("OCR 图片为空")
	}
	payload := ocrImagePayload{
		Data:     rawImage,
		MimeType: mimeType,
	}
	resized, width, height, origW, origH, ok, err := resizeOCRImageForUpload(rawImage, ocrUploadMaxSide)
	if err != nil {
		return payload, nil
	}
	payload.Width = width
	payload.Height = height
	payload.OrigWidth = origW
	payload.OrigHeight = origH
	if ok {
		payload.Data = resized
		payload.MimeType = "image/png"
		payload.Resized = true
	}
	return payload, nil
}

func resizeOCRImageForUpload(rawImage []byte, maxSide int) ([]byte, int, int, int, int, bool, error) {
	if maxSide <= 0 {
		maxSide = ocrUploadMaxSide
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(rawImage))
	if err != nil {
		return nil, 0, 0, 0, 0, false, err
	}
	width := cfg.Width
	height := cfg.Height
	if width <= 0 || height <= 0 {
		return nil, 0, 0, 0, 0, false, fmt.Errorf("OCR 图片尺寸无效")
	}
	if width <= maxSide && height <= maxSide {
		return nil, width, height, width, height, false, nil
	}
	src, _, err := image.Decode(bytes.NewReader(rawImage))
	if err != nil {
		return nil, 0, 0, 0, 0, false, err
	}
	bounds := src.Bounds()
	scale := float64(maxSide) / float64(max(width, height))
	resizedWidth := max(1, int(math.Round(float64(width)*scale)))
	resizedHeight := max(1, int(math.Round(float64(height)*scale)))
	dst := image.NewNRGBA(image.Rect(0, 0, resizedWidth, resizedHeight))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), src, bounds, draw.Src, nil)

	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, width, height, width, height, false, err
	}
	return out.Bytes(), resizedWidth, resizedHeight, width, height, true, nil
}

func openAIChatCompletionsEndpoint(baseURL string) string {
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if endpoint == "" {
		return "https://api.openai.com/v1/chat/completions"
	}
	if strings.HasSuffix(strings.ToLower(endpoint), "/chat/completions") {
		return endpoint
	}
	return endpoint + "/chat/completions"
}

func isOpenAICompatibleProvider(provider string) bool {
	provider = strings.TrimSpace(strings.ToLower(provider))
	return provider == "openai-compatible" || provider == "openai"
}

func isOllamaGenerateProvider(provider string) bool {
	switch strings.TrimSpace(strings.ToLower(provider)) {
	case "ollama", "ollama-generate", "ollama_generate":
		return true
	default:
		return false
	}
}

func ollamaGenerateEndpoint(baseURL string) string {
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if endpoint == "" {
		return "http://localhost:11434/api/generate"
	}
	lower := strings.ToLower(endpoint)
	if strings.HasSuffix(lower, "/api/generate") {
		return endpoint
	}
	if strings.HasSuffix(lower, "/api") {
		return endpoint + "/generate"
	}
	return endpoint + "/api/generate"
}

func textToOCRLines(text string) []ocr.Line {
	lines := []ocr.Line{}
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lines = append(lines, ocr.Line{Text: line, Confidence: 1})
	}
	return lines
}

var paddleLocTokenPattern = regexp.MustCompile(`<\|LOC_(\d+)\|>`)

func isPaddleVLModel(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	return strings.Contains(lower, "paddle") || strings.Contains(lower, "ppocr")
}

func parseImageOCRContent(content string) (string, []ocr.Line) {
	return parseImageOCRContentWithSize(content, 0, 0)
}

func parseImageOCRContentWithSize(content string, origWidth int, origHeight int) (string, []ocr.Line) {
	return parseImageOCRContentWithScale(content, origWidth, origHeight, origWidth, origHeight)
}

func parseImageOCRContentWithScale(content string, uploadWidth, uploadHeight, origWidth, origHeight int) (string, []ocr.Line) {
	content = strings.TrimSpace(content)
	if content == "" {
		return "", nil
	}
	if strings.Contains(content, "<|LOC_") {
		if text, lines, ok := parsePaddleSpottingContent(content, origWidth, origHeight); ok {
			return text, lines
		}
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(content), &payload); err != nil {
		return content, textToOCRLines(content)
	}

	lines := extractStructuredOCRLines(payload)
	if uploadWidth > 0 && uploadHeight > 0 && origWidth > 0 && origHeight > 0 && (uploadWidth != origWidth || uploadHeight != origHeight) {
		scaleX := float64(origWidth) / float64(uploadWidth)
		scaleY := float64(origHeight) / float64(uploadHeight)
		for i := range lines {
			r := lines[i].Rect
			if r.Width <= 0 && r.Height <= 0 {
				continue
			}
			x1 := int(math.Round(float64(r.X) * scaleX))
			y1 := int(math.Round(float64(r.Y) * scaleY))
			x2 := int(math.Round(float64(r.X+r.Width) * scaleX))
			y2 := int(math.Round(float64(r.Y+r.Height) * scaleY))
			lines[i].Rect = ocr.Rect{
				X:      x1,
				Y:      y1,
				Width:  maxInt(0, x2-x1),
				Height: maxInt(0, y2-y1),
			}
		}
	}
	text := strings.TrimSpace(stringFromAny(payload["text"]))
	if text == "" {
		parts := make([]string, 0, len(lines))
		for _, line := range lines {
			if strings.TrimSpace(line.Text) != "" {
				parts = append(parts, strings.TrimSpace(line.Text))
			}
		}
		text = strings.Join(parts, "\n")
	}
	if len(lines) == 0 {
		lines = textToOCRLines(text)
	}
	return text, lines
}

func parsePaddleSpottingContent(content string, origWidth int, origHeight int) (string, []ocr.Line, bool) {
	rawLines := strings.Split(content, "\n")
	lines := make([]ocr.Line, 0, len(rawLines))
	textParts := make([]string, 0, len(rawLines))
	for _, rawLine := range rawLines {
		rawLine = strings.TrimSpace(rawLine)
		if rawLine == "" {
			continue
		}
		matches := paddleLocTokenPattern.FindAllStringSubmatch(rawLine, -1)
		cleaned := strings.TrimSpace(paddleLocTokenPattern.ReplaceAllString(rawLine, ""))
		if cleaned == "" {
			continue
		}
		line := ocr.Line{Text: cleaned, Confidence: 1}
		if len(matches) >= 4 && len(matches)%2 == 0 && origWidth > 0 && origHeight > 0 {
			minX, minY := 1000, 1000
			maxX, maxY := 0, 0
			valid := true
			for i := 0; i < len(matches); i += 2 {
				xv, err1 := strconv.Atoi(matches[i][1])
				yv, err2 := strconv.Atoi(matches[i+1][1])
				if err1 != nil || err2 != nil {
					valid = false
					break
				}
				if xv < minX {
					minX = xv
				}
				if xv > maxX {
					maxX = xv
				}
				if yv < minY {
					minY = yv
				}
				if yv > maxY {
					maxY = yv
				}
			}
			if valid && maxX > minX && maxY > minY {
				x1 := int(math.Round(float64(minX) * float64(origWidth) / 1000.0))
				y1 := int(math.Round(float64(minY) * float64(origHeight) / 1000.0))
				x2 := int(math.Round(float64(maxX) * float64(origWidth) / 1000.0))
				y2 := int(math.Round(float64(maxY) * float64(origHeight) / 1000.0))
				if x2 > x1 && y2 > y1 {
					line.Rect = ocr.Rect{X: x1, Y: y1, Width: x2 - x1, Height: y2 - y1}
				}
			}
		}
		lines = append(lines, line)
		textParts = append(textParts, cleaned)
	}
	if len(lines) == 0 {
		return "", nil, false
	}
	return strings.Join(textParts, "\n"), lines, true
}

func extractStructuredOCRLines(payload map[string]any) []ocr.Line {
	lines := []ocr.Line{}
	appendLineItems := func(value any) {
		for _, item := range listFromAny(value) {
			if line, ok := ocrLineFromAny(item); ok {
				lines = append(lines, line)
			}
		}
	}
	appendPageLines := func(page any) {
		if pageMap, ok := page.(map[string]any); ok {
			appendLineItems(pageMap["lines"])
		}
	}

	appendLineItems(payload["lines"])
	for _, page := range listFromAny(payload["pages"]) {
		appendPageLines(page)
	}
	for _, image := range listFromAny(payload["images"]) {
		imageMap, ok := image.(map[string]any)
		if !ok {
			continue
		}
		appendLineItems(imageMap["lines"])
		for _, page := range listFromAny(imageMap["pages"]) {
			appendPageLines(page)
		}
	}
	return lines
}

func ocrLineFromAny(value any) (ocr.Line, bool) {
	switch item := value.(type) {
	case string:
		text := strings.TrimSpace(item)
		return ocr.Line{Text: text, Confidence: 1}, text != ""
	case map[string]any:
		text := firstStringField(item, "text", "content", "transcription", "value")
		if text == "" {
			return ocr.Line{}, false
		}
		line := ocr.Line{
			Text:       text,
			Confidence: firstFloatField(item, "confidence", "score", "prob"),
			Rect:       rectFromOCRMap(item),
		}
		if line.Confidence == 0 {
			line.Confidence = 1
		}
		return line, true
	case []any:
		return ocrLineFromArray(item)
	default:
		return ocr.Line{}, false
	}
}

func ocrLineFromArray(items []any) (ocr.Line, bool) {
	if len(items) == 0 {
		return ocr.Line{}, false
	}
	if len(items) >= 2 {
		if text := strings.TrimSpace(stringFromAny(items[1])); text != "" {
			confidence := floatFromAny(nil)
			if len(items) >= 3 {
				confidence = floatFromAny(items[2])
			}
			if confidence == 0 {
				confidence = 1
			}
			return ocr.Line{Text: text, Confidence: confidence, Rect: rectFromAny(items[0])}, true
		}
	}
	if text := strings.TrimSpace(stringFromAny(items[0])); text != "" {
		confidence := 1.0
		if len(items) >= 2 {
			if value := floatFromAny(items[1]); value > 0 {
				confidence = value
			}
		}
		return ocr.Line{Text: text, Confidence: confidence}, true
	}
	return ocr.Line{}, false
}

func rectFromOCRMap(item map[string]any) ocr.Rect {
	for _, key := range []string{"rect", "bbox", "box", "points", "poly", "polygon"} {
		if rect := rectFromAny(item[key]); rect.Width > 0 || rect.Height > 0 {
			return rect
		}
	}
	return ocr.Rect{}
}

func rectFromAny(value any) ocr.Rect {
	if item, ok := value.(map[string]any); ok {
		return ocr.Rect{
			X:      int(firstFloatField(item, "x", "left")),
			Y:      int(firstFloatField(item, "y", "top")),
			Width:  int(firstFloatField(item, "width", "w")),
			Height: int(firstFloatField(item, "height", "h")),
		}
	}
	values := listFromAny(value)
	if len(values) >= 4 && allNumberLike(values[:4]) {
		x1 := floatFromAny(values[0])
		y1 := floatFromAny(values[1])
		x2 := floatFromAny(values[2])
		y2 := floatFromAny(values[3])
		return ocr.Rect{
			X:      int(x1),
			Y:      int(y1),
			Width:  maxInt(0, int(x2-x1)),
			Height: maxInt(0, int(y2-y1)),
		}
	}
	xs := []float64{}
	ys := []float64{}
	for _, point := range values {
		coords := listFromAny(point)
		if len(coords) < 2 {
			continue
		}
		xs = append(xs, floatFromAny(coords[0]))
		ys = append(ys, floatFromAny(coords[1]))
	}
	if len(xs) == 0 || len(ys) == 0 {
		return ocr.Rect{}
	}
	minX, maxX := minMax(xs)
	minY, maxY := minMax(ys)
	return ocr.Rect{
		X:      int(minX),
		Y:      int(minY),
		Width:  maxInt(0, int(maxX-minX)),
		Height: maxInt(0, int(maxY-minY)),
	}
}

func firstStringField(item map[string]any, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(stringFromAny(item[key])); value != "" {
			return value
		}
	}
	return ""
}

func firstFloatField(item map[string]any, keys ...string) float64 {
	for _, key := range keys {
		if value := floatFromAny(item[key]); value > 0 {
			return value
		}
	}
	return 0
}

func listFromAny(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []string:
		result := make([]any, 0, len(typed))
		for _, item := range typed {
			result = append(result, item)
		}
		return result
	default:
		return nil
	}
}

func stringFromAny(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	default:
		return ""
	}
}

func floatFromAny(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case float32:
		return float64(typed)
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case json.Number:
		result, _ := typed.Float64()
		return result
	default:
		return 0
	}
}

func allNumberLike(values []any) bool {
	for _, value := range values {
		if floatFromAny(value) == 0 && fmt.Sprint(value) != "0" {
			return false
		}
	}
	return true
}

func minMax(values []float64) (float64, float64) {
	minValue := values[0]
	maxValue := values[0]
	for _, value := range values[1:] {
		if value < minValue {
			minValue = value
		}
		if value > maxValue {
			maxValue = value
		}
	}
	return minValue, maxValue
}

func maxInt(left int, right int) int {
	if left > right {
		return left
	}
	return right
}
