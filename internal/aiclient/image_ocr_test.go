package aiclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"

	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"fancun/internal/ocr"
)

func writeTestPNG(t *testing.T, width int, height int) string {
	t.Helper()
	imagePath := filepath.Join(t.TempDir(), "screen.png")
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x % 255), G: uint8(y % 255), B: 180, A: 255})
		}
	}
	file, err := os.Create(imagePath)
	if err != nil {
		t.Fatalf("create image: %v", err)
	}
	defer file.Close()
	if err := png.Encode(file, img); err != nil {
		t.Fatalf("encode image: %v", err)
	}
	return imagePath
}

func TestOpenAICompatibleImageOCRPostsVisionChatCompletion(t *testing.T) {
	t.Setenv("FANCUN_OCR_API_KEY", "ocr-key")
	imagePath := filepath.Join(t.TempDir(), "screen.png")
	if err := os.WriteFile(imagePath, []byte("fake png bytes"), 0o600); err != nil {
		t.Fatalf("write image: %v", err)
	}
	var captured visionChatCompletionRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer ocr-key" {
			t.Fatalf("unexpected authorization header: %s", got)
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"第一行\n第二行"}}]}`))
	}))
	defer server.Close()

	client := &OpenAICompatibleImageOCR{HTTPClient: server.Client(), APIKeyEnv: []string{"FANCUN_OCR_API_KEY"}}
	result, err := client.RecognizeImageOCR(context.Background(), ocr.AIOCRJob{
		Provider:  "openai-compatible",
		BaseURL:   server.URL + "/v1",
		Model:     "vision-model",
		ImagePath: imagePath,
	})
	if err != nil {
		t.Fatalf("recognize image OCR: %v", err)
	}
	if captured.Model != "vision-model" || len(captured.Messages) != 2 {
		t.Fatalf("unexpected request payload: %#v", captured)
	}
	parts, ok := captured.Messages[1].Content.([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("expected multimodal content parts, got %#v", captured.Messages[1].Content)
	}
	imagePart, ok := parts[1].(map[string]any)
	if !ok || imagePart["type"] != "image_url" {
		t.Fatalf("expected image_url part, got %#v", parts[1])
	}
	imageURL, ok := imagePart["image_url"].(map[string]any)
	if !ok || !strings.HasPrefix(fmt.Sprint(imageURL["url"]), "data:image/png;base64,") {
		t.Fatalf("expected data URL image payload, got %#v", imagePart)
	}
	if result.Provider != "vision:vision-model" || result.Text != "第一行\n第二行" || len(result.Lines) != 2 {
		t.Fatalf("unexpected OCR result: %#v", result)
	}
}

func TestOCRImagePayloadDownscalesOversizedPNG(t *testing.T) {
	imagePath := writeTestPNG(t, 3840, 2099)
	payload, err := readOCRImagePayload(imagePath)
	if err != nil {
		t.Fatalf("read OCR image payload: %v", err)
	}
	if !payload.Resized {
		t.Fatalf("expected oversized OCR image to be resized")
	}
	if payload.MimeType != "image/png" {
		t.Fatalf("expected resized OCR payload to stay png, got %s", payload.MimeType)
	}
	config, err := png.DecodeConfig(bytes.NewReader(payload.Data))
	if err != nil {
		t.Fatalf("decode resized payload: %v", err)
	}
	if config.Width != ocrUploadMaxSide || config.Height > ocrUploadMaxSide {
		t.Fatalf("unexpected resized dimensions: %dx%d", config.Width, config.Height)
	}
	if config.Width != payload.Width || config.Height != payload.Height {
		t.Fatalf("payload dimensions not updated: payload=%dx%d config=%dx%d", payload.Width, payload.Height, config.Width, config.Height)
	}
}

func TestOpenAICompatibleImageOCRParsesStructuredOCRResponseWithoutAPIKey(t *testing.T) {
	imagePath := filepath.Join(t.TempDir(), "screen.png")
	if err := os.WriteFile(imagePath, []byte("fake png bytes"), 0o600); err != nil {
		t.Fatalf("write image: %v", err)
	}
	var captured visionChatCompletionRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Fatalf("local OCR-compatible endpoint should allow no authorization header, got %s", got)
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		content := `{"text":"第一行\n第二行","images":[{"pages":[{"lines":[{"text":"第一行","score":0.98,"box":[10,20,110,40]},{"text":"第二行","confidence":0.87,"rect":{"x":12,"y":50,"width":128,"height":24}}]}]}]}`
		_ = json.NewEncoder(w).Encode(chatCompletionResponse{Choices: []chatCompletionChoice{{Message: chatMessage{Role: "assistant", Content: content}}}})
	}))
	defer server.Close()

	client := &OpenAICompatibleImageOCR{HTTPClient: server.Client(), APIKeyEnv: []string{"FANCUN_TEST_EMPTY_OCR_KEY"}}
	result, err := client.RecognizeImageOCR(context.Background(), ocr.AIOCRJob{
		Provider:  "openai-compatible",
		BaseURL:   server.URL + "/v1",
		Model:     "ppocrv6-medium-ocr",
		ImagePath: imagePath,
	})
	if err != nil {
		t.Fatalf("recognize image OCR: %v", err)
	}
	if captured.Model != "ppocrv6-medium-ocr" {
		t.Fatalf("unexpected request payload: %#v", captured)
	}
	if len(captured.Messages) != 2 {
		t.Fatalf("expected system plus user messages, got %#v", captured.Messages)
	}
	parts, ok := captured.Messages[1].Content.([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("expected multimodal user content, got %#v", captured.Messages[1].Content)
	}
	textPart, ok := parts[0].(map[string]any)
	if !ok || textPart["text"] != "ocr this image" {
		t.Fatalf("expected OCR prompt for GPU endpoint, got %#v", parts[0])
	}
	if result.Provider != "vision:ppocrv6-medium-ocr" || result.Text != "第一行\n第二行" || len(result.Lines) != 2 {
		t.Fatalf("unexpected OCR result: %#v", result)
	}
	if result.Lines[0].Rect.Width != 100 || result.Lines[1].Rect.Height != 24 {
		t.Fatalf("structured OCR lines lost geometry: %#v", result.Lines)
	}
}

func TestOllamaGenerateImageOCRPostsBase64Images(t *testing.T) {
	imagePath := filepath.Join(t.TempDir(), "screen.png")
	if err := os.WriteFile(imagePath, []byte("fake png bytes"), 0o600); err != nil {
		t.Fatalf("write image: %v", err)
	}
	var captured ollamaGenerateRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/generate" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Fatalf("ollama generate should not require authorization header, got %s", got)
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		_, _ = w.Write([]byte(`{"model":"glm-ocr:latest","response":"第一行\n第二行","done":true}`))
	}))
	defer server.Close()

	client := &OpenAICompatibleImageOCR{HTTPClient: server.Client()}
	result, err := client.RecognizeImageOCR(context.Background(), ocr.AIOCRJob{
		Provider:  "ollama-generate",
		BaseURL:   server.URL,
		Model:     "glm-ocr:latest",
		ImagePath: imagePath,
	})
	if err != nil {
		t.Fatalf("recognize image OCR: %v", err)
	}
	if captured.Model != "glm-ocr:latest" || captured.Stream || len(captured.Images) != 1 {
		t.Fatalf("unexpected ollama request payload: %#v", captured)
	}
	if strings.HasPrefix(captured.Images[0], "data:") || !strings.Contains(captured.Prompt, "请识别图片中所有可见文字") {
		t.Fatalf("unexpected ollama image/prompt payload: %#v", captured)
	}
	if result.Provider != "ollama-generate:glm-ocr:latest" || result.Text != "第一行\n第二行" || len(result.Lines) != 2 {
		t.Fatalf("unexpected OCR result: %#v", result)
	}
}

func TestOllamaGenerateEndpointAcceptsRootAPIAndFullPath(t *testing.T) {
	cases := map[string]string{
		"":                                       "http://localhost:11434/api/generate",
		"http://192.168.1.11:11434":              "http://192.168.1.11:11434/api/generate",
		"http://192.168.1.11:11434/api":          "http://192.168.1.11:11434/api/generate",
		"http://192.168.1.11:11434/api/generate": "http://192.168.1.11:11434/api/generate",
	}
	for input, want := range cases {
		if got := ollamaGenerateEndpoint(input); got != want {
			t.Fatalf("ollama endpoint for %q = %q, want %q", input, got, want)
		}
	}
}

func TestCleanAPIKeyAcceptsEnvAssignmentBlocks(t *testing.T) {
	cases := map[string]string{
		`"test-key"`:       "test-key",
		"test\x00-key\r\n": "test-key",
		"OPENAI__API_KEY=\"test-key\"\r\nOPENAI__BASE_URL=\"http://host\"": "test-key",
		"EMBED__API_KEY='embed-key' # comment":                             "embed-key",
	}
	for input, expected := range cases {
		if got := cleanAPIKey(input); got != expected {
			t.Fatalf("cleanAPIKey(%q)=%q want %q", input, got, expected)
		}
	}
}

func TestAPIKeySourcePrefersFancunCredentialOverGenericEnv(t *testing.T) {
	t.Setenv("FANCUN_AI_API_KEY", "")
	t.Setenv("OPENAI__API_KEY", "generic-env-key")
	t.Setenv("OPENAI_API_KEY", "")
	read := func(target string) (string, bool, error) {
		if target == "Fancun/OpenAI/APIKey" {
			return "stored-ai-key", true, nil
		}
		return "", false, nil
	}

	got := apiKeyFromSourcesWithReader(
		[]string{"FANCUN_AI_API_KEY", "OPENAI__API_KEY", "OPENAI_API_KEY"},
		[]string{"Fancun/OpenAI/APIKey"},
		read,
	)
	if got != "stored-ai-key" {
		t.Fatalf("generic OpenAI env should not override stored Fancun credential, got %q", got)
	}
}

func TestAPIKeySourcePrefersFancunEnvOverCredential(t *testing.T) {
	t.Setenv("FANCUN_AI_API_KEY", "fancun-env-key")
	t.Setenv("OPENAI__API_KEY", "generic-env-key")
	read := func(target string) (string, bool, error) {
		if target == "Fancun/OpenAI/APIKey" {
			return "stored-ai-key", true, nil
		}
		return "", false, nil
	}

	got := apiKeyFromSourcesWithReader(
		[]string{"FANCUN_AI_API_KEY", "OPENAI__API_KEY", "OPENAI_API_KEY"},
		[]string{"Fancun/OpenAI/APIKey"},
		read,
	)
	if got != "fancun-env-key" {
		t.Fatalf("app-specific Fancun env should override stored credential, got %q", got)
	}
}

func TestAPIKeySourceFallsBackToGenericEnv(t *testing.T) {
	t.Setenv("FANCUN_AI_API_KEY", "")
	t.Setenv("OPENAI__API_KEY", "generic-env-key")
	read := func(target string) (string, bool, error) {
		return "", false, nil
	}

	got := apiKeyFromSourcesWithReader(
		[]string{"FANCUN_AI_API_KEY", "OPENAI__API_KEY", "OPENAI_API_KEY"},
		[]string{"Fancun/OpenAI/APIKey"},
		read,
	)
	if got != "generic-env-key" {
		t.Fatalf("generic env should be used when no Fancun env or credential exists, got %q", got)
	}
}

func TestOpenAICompatibleImageOCRParsesPaddleSpottingCoordinates(t *testing.T) {
	imagePath := writeTestPNG(t, 520, 200)
	var captured visionChatCompletionRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		content := "FANCUN<|LOC_50|><|LOC_133|><|LOC_456|><|LOC_133|><|LOC_456|><|LOC_333|><|LOC_50|><|LOC_333|>\n12345<|LOC_56|><|LOC_483|><|LOC_388|><|LOC_483|><|LOC_388|><|LOC_690|><|LOC_56|><|LOC_690|>"
		_ = json.NewEncoder(w).Encode(chatCompletionResponse{Choices: []chatCompletionChoice{{Message: chatMessage{Role: "assistant", Content: content}}}})
	}))
	defer server.Close()

	client := &OpenAICompatibleImageOCR{HTTPClient: server.Client(), APIKeyEnv: []string{"FANCUN_TEST_EMPTY_OCR_KEY"}}
	res, err := client.RecognizeImageOCR(context.Background(), ocr.AIOCRJob{
		Provider:    "openai-compatible",
		BaseURL:     server.URL + "/v1",
		Model:       "PaddleOCR",
		ImagePath:   imagePath,
		NeedRegions: true,
	})
	if err != nil {
		t.Fatalf("RecognizeImageOCR failed: %v", err)
	}
	if len(captured.Messages) != 1 {
		t.Fatalf("expected Spotting user-only message for PaddleOCR NeedRegions, got %d messages", len(captured.Messages))
	}
	if res.Text != "FANCUN\n12345" || len(res.Lines) != 2 {
		t.Fatalf("unexpected spotting result: %#v", res)
	}
	if res.Lines[0].Rect.X != 26 || res.Lines[0].Rect.Y != 27 || res.Lines[0].Rect.Width != 211 || res.Lines[0].Rect.Height != 40 {
		t.Fatalf("unexpected pixel rect for line 0: %+v", res.Lines[0].Rect)
	}
}

func TestOpenAICompatibleImageOCRAutoTilesOnTruncatedLength(t *testing.T) {
	imagePath := writeTestPNG(t, 600, 400)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var req visionChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if req.MaxTokens != paddleSpottingMaxTokens {
			t.Fatalf("expected MaxTokens=%d for spotting, got %d", paddleSpottingMaxTokens, req.MaxTokens)
		}
		if n == 1 {
			// Full image hits max_tokens -> triggers automatic 2-strip horizontal split!
			_ = json.NewEncoder(w).Encode(chatCompletionResponse{
				Choices: []chatCompletionChoice{{
					Message:      chatMessage{Role: "assistant", Content: "TOP<|LOC_10|><|LOC_10|><|LOC_200|><|LOC_10|><|LOC_200|><|LOC_100|><|LOC_10|><|LOC_100|>"},
					FinishReason: "length",
				}},
			})
			return
		}
		// Each strip succeeds cleanly with finish_reason="stop".
		content := fmt.Sprintf("STRIP_%d<|LOC_50|><|LOC_200|><|LOC_400|><|LOC_200|><|LOC_400|><|LOC_350|><|LOC_50|><|LOC_350|>", n)
		_ = json.NewEncoder(w).Encode(chatCompletionResponse{
			Choices: []chatCompletionChoice{{
				Message:      chatMessage{Role: "assistant", Content: content},
				FinishReason: "stop",
			}},
		})
	}))
	defer server.Close()

	client := &OpenAICompatibleImageOCR{HTTPClient: server.Client(), APIKeyEnv: []string{"FANCUN_TEST_EMPTY_OCR_KEY"}}
	res, err := client.RecognizeImageOCR(context.Background(), ocr.AIOCRJob{
		Provider:    "openai-compatible",
		BaseURL:     server.URL + "/v1",
		Model:       "PaddleOCR",
		ImagePath:   imagePath,
		NeedRegions: true,
	})
	if err != nil {
		t.Fatalf("auto-tiled RecognizeImageOCR failed: %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected 1 full + 2 strip calls = 3, got %d", calls.Load())
	}
	if len(res.Lines) != 2 {
		t.Fatalf("expected 2 merged lines from top+bottom strips, got %#v", res.Lines)
	}
	// Top strip line has Y around 20% of 232px (~46); bottom strip starts at Y=168 -> remapped Y around 214!
	if res.Lines[0].Rect.Y >= 120 || res.Lines[1].Rect.Y < 180 {
		t.Fatalf("expected remapped Y coordinates across top & bottom strips, got top=%+v bot=%+v", res.Lines[0].Rect, res.Lines[1].Rect)
	}
}

func TestOpenAICompatibleImageOCRFailsClosedWhenStillTruncatedAtMaxDepth(t *testing.T) {
	imagePath := writeTestPNG(t, 600, 600)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(chatCompletionResponse{
			Choices: []chatCompletionChoice{{
				Message:      chatMessage{Role: "assistant", Content: "X<|LOC_10|><|LOC_10|><|LOC_50|><|LOC_10|><|LOC_50|><|LOC_50|><|LOC_10|><|LOC_50|>"},
				FinishReason: "length",
			}},
		})
	}))
	defer server.Close()

	client := &OpenAICompatibleImageOCR{HTTPClient: server.Client(), APIKeyEnv: []string{"FANCUN_TEST_EMPTY_OCR_KEY"}}
	if _, err := client.RecognizeImageOCR(context.Background(), ocr.AIOCRJob{
		Provider:    "openai-compatible",
		BaseURL:     server.URL + "/v1",
		Model:       "PaddleOCR",
		ImagePath:   imagePath,
		NeedRegions: true,
	}); err == nil {
		t.Fatalf("expected Fail-Closed error when OCR still hits max_tokens at max split depth")
	}
}

func TestCleanAPIKeyPreservesHashCharacter(t *testing.T) {
	cases := map[string]string{
		"sk-abc#123#xyz":                    "sk-abc#123#xyz",
		`"sk-quoted#secret" # trailing`:     "sk-quoted#secret",
		`OPENAI_API_KEY="sk-val#42" # note`: "sk-val#42",
	}
	for input, want := range cases {
		if got := cleanAPIKey(input); got != want {
			t.Fatalf("cleanAPIKey(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestParseImageOCRContentRescalesResizedBBoxToOriginalDimensions(t *testing.T) {
	raw := `{"text":"Hello","lines":[{"text":"Hello","bbox":[100,50,300,150]}]}`
	text, lines := parseImageOCRContentWithScale(raw, 1000, 500, 2000, 1000)
	if text != "Hello" || len(lines) != 1 {
		t.Fatalf("unexpected parse result: text=%q lines=%+v", text, lines)
	}
	if lines[0].Rect.X != 200 || lines[0].Rect.Y != 100 || lines[0].Rect.Width != 400 || lines[0].Rect.Height != 200 {
		t.Fatalf("expected bbox rescaled 2x to original 2000x1000, got %+v", lines[0].Rect)
	}
}

func TestOpenAICompatibleImageOCRRetriesTransientHTTP503(t *testing.T) {
	imagePath := writeTestPNG(t, 120, 80)
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(chatCompletionResponse{
			Choices: []chatCompletionChoice{{Message: chatMessage{Role: "assistant", Content: "recovered text"}}},
		})
	}))
	defer server.Close()

	client := &OpenAICompatibleImageOCR{HTTPClient: server.Client(), APIKeyEnv: []string{"FANCUN_TEST_EMPTY_OCR_KEY"}}
	res, err := client.RecognizeImageOCR(context.Background(), ocr.AIOCRJob{
		Provider:  "openai-compatible",
		BaseURL:   server.URL + "/v1",
		Model:     "test-ocr",
		ImagePath: imagePath,
	})
	if err != nil {
		t.Fatalf("expected retry on 503 to succeed, got %v", err)
	}
	if attempts.Load() != 2 || res.Text != "recovered text" {
		t.Fatalf("expected 2 attempts and recovered text, got attempts=%d res=%+v", attempts.Load(), res)
	}
}
