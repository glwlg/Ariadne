package ocr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fancun/internal/capturehistory"
	"fancun/internal/clipboardhistory"
)

func TestRecognizeCaptureUsesExplicitCaptureImage(t *testing.T) {
	imagePath := testImage(t)
	service := NewService(
		fakeCaptures{entry: capturehistory.Entry{ID: "cap-1", ImagePath: imagePath, Width: 120, Height: 80}},
		nil,
	)
	service.runner = func(_ context.Context, path string) (bridgeOutput, Status) {
		if path != imagePath {
			t.Fatalf("expected image path %q, got %q", imagePath, path)
		}
		return bridgeOutput{OK: true, Provider: "test-ocr", Text: "hello OCR"}, Status{Available: true, Provider: "test-ocr"}
	}

	result := service.RecognizeCapture("cap-1")

	if !result.OK || result.Text != "hello OCR" || result.CaptureID != "cap-1" || result.Width != 120 || result.Height != 80 {
		t.Fatalf("unexpected OCR result: %#v", result)
	}
}

func TestRecognizeClipboardImageRejectsTextEntries(t *testing.T) {
	service := NewService(nil, fakeClipboard{entry: clipboardhistory.Entry{ID: "clip-1", Type: clipboardhistory.EntryText, Text: "not image"}})

	result := service.RecognizeClipboardImage("clip-1")

	if result.OK || result.Error == "" {
		t.Fatalf("expected text clipboard entry to be rejected: %#v", result)
	}
}

func TestRecognizeImagePrefersConfiguredAIOCR(t *testing.T) {
	imagePath := testImage(t)
	service := NewService(nil, nil)
	service.runner = func(_ context.Context, _ string) (bridgeOutput, Status) {
		t.Fatal("local OCR runner should not run when AI OCR succeeds")
		return bridgeOutput{}, Status{}
	}
	RegisterAIClient(service, &fakeAIClient{
		result: AIResult{Provider: "vision:test-model", Text: "视觉 OCR 文本", Lines: []Line{{Text: "视觉 OCR 文本", Confidence: 0.99}}},
	})
	service.ApplyAIOCRPolicy(AIOCRPolicy{Enabled: true, Provider: "openai-compatible", BaseURL: "http://127.0.0.1:4000/v1", Model: "vision-model"})

	result := service.RecognizeImagePath(imagePath)

	if !result.OK || result.Text != "视觉 OCR 文本" || result.Provider != "vision:test-model" {
		t.Fatalf("expected AI OCR result, got %#v", result)
	}
	if len(result.Lines) != 1 || result.Lines[0].Text != "视觉 OCR 文本" {
		t.Fatalf("expected AI OCR lines, got %#v", result.Lines)
	}
}

func TestRecognizeImageRegionsUsesLocalOCREvenWhenAIIsConfigured(t *testing.T) {
	for _, localOK := range []bool{true, false} {
		t.Run(fmt.Sprint(localOK), func(t *testing.T) {
			imagePath := testImage(t)
			service := NewService(nil, nil)
			rect := Rect{X: 10, Y: 20, Width: 100, Height: 30}
			service.runner = func(_ context.Context, path string) (bridgeOutput, Status) {
				if path != imagePath {
					t.Fatalf("unexpected image path %q", path)
				}
				return bridgeOutput{OK: localOK, Text: "local text", Lines: []Line{{Text: "local text", Rect: rect}}, Error: "local error"}, Status{Provider: localOCRProvider}
			}
			client := &fakeAIClient{result: AIResult{Text: "text without coordinates"}}
			RegisterAIClient(service, client)
			service.ApplyAIOCRPolicy(AIOCRPolicy{Enabled: true, Provider: "openai-compatible", Model: "vision-model"})

			result := service.RecognizeImageRegions(imagePath)

			if len(client.jobs) != 0 || result.OK != localOK || result.Provider != localOCRProvider {
				t.Fatalf("region recognition must use local OCR: %#v, AI calls=%d", result, len(client.jobs))
			}
			if localOK && (len(result.Lines) != 1 || result.Lines[0].Rect != rect) {
				t.Fatalf("OCR must preserve pixel coordinates: %#v", result)
			}
			if !localOK && result.Error != "local error" {
				t.Fatalf("local failure must remain visible: %#v", result)
			}
		})
	}
}

func TestRecognizeCaptureLocalAndClipboardLocalIgnoreRemoteAIPolicy(t *testing.T) {
	imagePath := testImage(t)
	service := NewService(
		fakeCaptures{entry: capturehistory.Entry{ID: "cap-1", ImagePath: imagePath, Width: 120, Height: 80}},
		fakeClipboard{entry: clipboardhistory.Entry{ID: "clip-1", Type: clipboardhistory.EntryImage, ImagePath: imagePath, Width: 80, Height: 60}},
	)
	client := &fakeAIClient{result: AIResult{Provider: "remote:model", Text: "remote text"}}
	RegisterAIClient(service, client)
	service.ApplyAIOCRPolicy(AIOCRPolicy{Enabled: true, Provider: "openai-compatible", BaseURL: "https://remote.example/v1", Model: "vision-model"})
	service.runner = func(_ context.Context, path string) (bridgeOutput, Status) {
		if path != imagePath {
			t.Fatalf("unexpected image path %q", path)
		}
		return bridgeOutput{OK: true, Provider: localOCRProvider, Text: "local only text"}, Status{Available: true, Provider: localOCRProvider}
	}

	if localStatus := service.LocalStatus(); localStatus.Provider != localOCRProvider {
		t.Fatalf("expected LocalStatus provider %q, got %#v", localOCRProvider, localStatus)
	}
	capRes := service.RecognizeCaptureLocal("cap-1")
	if !capRes.OK || capRes.Text != "local only text" || capRes.Provider != localOCRProvider {
		t.Fatalf("expected local capture OCR result, got %#v", capRes)
	}
	clipRes := service.RecognizeClipboardImageLocal("clip-1")
	if !clipRes.OK || clipRes.Text != "local only text" || clipRes.Provider != localOCRProvider {
		t.Fatalf("expected local clipboard OCR result, got %#v", clipRes)
	}
	if len(client.jobs) != 0 {
		t.Fatalf("local-only OCR methods must never invoke remote AI client, got %#v", client.jobs)
	}
}

func TestRecognitionEntryPointsShareOCRPolicy(t *testing.T) {
	imagePath := testImage(t)
	service := NewService(
		fakeCaptures{entry: capturehistory.Entry{ID: "cap-1", ImagePath: imagePath, Width: 120, Height: 80}},
		fakeClipboard{entry: clipboardhistory.Entry{ID: "clip-1", Type: clipboardhistory.EntryImage, ImagePath: imagePath, Width: 120, Height: 80}},
	)
	client := &fakeAIClient{result: AIResult{Text: "共用模型文字"}}
	RegisterAIClient(service, client)
	service.runner = func(_ context.Context, _ string) (bridgeOutput, Status) {
		return bridgeOutput{OK: true, Text: "本地文字"}, Status{Provider: localOCRProvider}
	}
	for _, enabled := range []bool{true, false} {
		service.ApplyAIOCRPolicy(AIOCRPolicy{Enabled: enabled, Provider: "openai-compatible", BaseURL: "http://shared.test/v1", Model: "shared-model"})
		for _, entry := range []struct {
			source string
			call   func() Result
		}{
			{"capture_history", func() Result { return service.RecognizeCapture("cap-1") }},
			{"current_screen", service.RecognizeCurrentScreen},
			{"clipboard_history", func() Result { return service.RecognizeClipboardImage("clip-1") }},
			{"pinned_capture", func() Result { return service.RecognizePinnedCapture("cap-1") }},
			{"pinned_clipboard", func() Result { return service.RecognizePinnedClipboardImage("clip-1") }},
			{"image_path", func() Result { return service.RecognizeImagePath(imagePath) }},
		} {
			t.Run(fmt.Sprintf("%s/model=%t", entry.source, enabled), func(t *testing.T) {
				client.jobs = nil
				result := entry.call()
				if !result.OK || result.Source != entry.source {
					t.Fatalf("recognition failed: %#v", result)
				}
				if enabled {
					if result.Text != "共用模型文字" || len(client.jobs) != 1 || client.jobs[0] != (AIOCRJob{Provider: "openai-compatible", BaseURL: "http://shared.test/v1", Model: "shared-model", ImagePath: imagePath}) {
						t.Fatalf("entry point must use shared model: result=%#v jobs=%#v", result, client.jobs)
					}
				} else if result.Text != "本地文字" || len(client.jobs) != 0 {
					t.Fatalf("shared model switch must disable AI for all entry points: result=%#v jobs=%#v", result, client.jobs)
				}
				if strings.Contains(entry.source, "capture") && (result.CaptureID != "cap-1" || result.Width != 120 || result.Height != 80) {
					t.Fatalf("capture metadata changed: %#v", result)
				}
				if strings.Contains(entry.source, "clipboard") && (result.ClipboardID != "clip-1" || result.Width != 120 || result.Height != 80) {
					t.Fatalf("clipboard metadata changed: %#v", result)
				}
			})
		}
	}
}

func TestRecognizeImageFallsBackToLocalOCRWhenAIFails(t *testing.T) {
	imagePath := testImage(t)
	service := NewService(nil, nil)
	localCalled := false
	service.runner = func(_ context.Context, path string) (bridgeOutput, Status) {
		localCalled = true
		if path != imagePath {
			t.Fatalf("expected image path %q, got %q", imagePath, path)
		}
		return bridgeOutput{OK: true, Provider: localOCRProvider, Text: "本地 OCR 文本"}, Status{Available: true, Provider: localOCRProvider}
	}
	RegisterAIClient(service, &fakeAIClient{err: errors.New("vision provider unavailable")})
	service.ApplyAIOCRPolicy(AIOCRPolicy{Enabled: true, Provider: "openai-compatible", Model: "vision-model"})

	result := service.RecognizeImagePath(imagePath)

	if !localCalled || !result.OK || result.Text != "本地 OCR 文本" || result.Provider != localOCRProvider {
		t.Fatalf("expected local OCR fallback, got result=%#v localCalled=%v", result, localCalled)
	}
}

func TestRecognizeImageUsesLocalOCRWhenAIOCRIsNotConfigured(t *testing.T) {
	imagePath := testImage(t)
	service := NewService(nil, nil)
	localCalled := false
	service.runner = func(_ context.Context, _ string) (bridgeOutput, Status) {
		localCalled = true
		return bridgeOutput{OK: true, Provider: localOCRProvider, Text: "本地 OCR 文本"}, Status{Available: true, Provider: localOCRProvider}
	}
	RegisterAIClient(service, &fakeAIClient{
		result: AIResult{Provider: "vision:test-model", Text: "不应该使用"},
	})
	service.ApplyAIOCRPolicy(AIOCRPolicy{Enabled: true, Provider: "openai-compatible"})

	result := service.RecognizeImagePath(imagePath)

	if !localCalled || !result.OK || result.Text != "本地 OCR 文本" {
		t.Fatalf("expected local OCR when AI model is missing, got result=%#v localCalled=%v", result, localCalled)
	}
}

func TestRecognizeImageSensitiveFlagRequiresCredentialShape(t *testing.T) {
	imagePath := testImage(t)
	service := NewService(nil, nil)
	service.runner = func(_ context.Context, _ string) (bridgeOutput, Status) {
		return bridgeOutput{OK: true, Provider: "test-ocr", Text: "登录页包含密码输入框、验证码按钮和 token 配置说明"}, Status{Available: true, Provider: "test-ocr"}
	}

	normal := service.RecognizeImagePath(imagePath)
	if !normal.OK || normal.Sensitive {
		t.Fatalf("plain security wording should not mark OCR result sensitive: %#v", normal)
	}

	service.runner = func(_ context.Context, _ string) (bridgeOutput, Status) {
		return bridgeOutput{OK: true, Provider: "test-ocr", Text: "Authorization: Bearer abcdefghijklmnop"}, Status{Available: true, Provider: "test-ocr"}
	}
	secret := service.RecognizeImagePath(imagePath)
	if !secret.OK || !secret.Sensitive {
		t.Fatalf("credential-shaped OCR text should be sensitive: %#v", secret)
	}
}

func TestOCRCommandEnvForcesUTF8(t *testing.T) {
	env := ocrCommandEnv([]string{
		"PATH=C:\\Windows",
		"PYTHONIOENCODING=gbk",
		"PYTHONUTF8=0",
	})
	joined := "\n" + strings.Join(env, "\n") + "\n"
	if !strings.Contains(joined, "\nPYTHONIOENCODING=utf-8\n") || !strings.Contains(joined, "\nPYTHONUTF8=1\n") {
		t.Fatalf("OCR Python env should force UTF-8, got %#v", env)
	}
	if strings.Contains(joined, "\nPYTHONIOENCODING=gbk\n") || strings.Contains(joined, "\nPYTHONUTF8=0\n") {
		t.Fatalf("OCR Python env should replace inherited Python encoding settings, got %#v", env)
	}
}

func TestDetectStatusPrefersFancunOCRRuntime(t *testing.T) {
	root := t.TempDir()
	localPython := filepath.Join(root, "local", "Fancun", "ocr-python", "python.exe")
	writeFile(t, localPython, "")
	t.Setenv("PATH", "")
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "local"))
	t.Setenv("APPDATA", filepath.Join(root, "roaming"))
	t.Setenv("FANCUN_OCR_HOME", "")
	t.Setenv("FANCUN_OCR_PYTHON", "")

	status := NewService(nil, nil).detectStatus()
	if !status.Available || !strings.EqualFold(status.PythonPath, localPython) {
		t.Fatalf("Fancun OCR runtime should be preferred, got %#v want %s", status, localPython)
	}
}

func TestRecognizePinnedPrefersRegionsForPaddleModelsAndAcceptsPlainText(t *testing.T) {
	imagePath := testImage(t)
	rect := Rect{X: 12, Y: 18, Width: 88, Height: 24}

	t.Run("requests regions for ppocr model and keeps bounding boxes", func(t *testing.T) {
		service := NewService(
			fakeCaptures{entry: capturehistory.Entry{ID: "cap-1", ImagePath: imagePath, Width: 200, Height: 100}},
			nil,
		)
		service.runner = func(_ context.Context, _ string) (bridgeOutput, Status) {
			t.Fatal("local OCR should not run when AI succeeds")
			return bridgeOutput{}, Status{}
		}
		client := &fakeAIClient{
			result: AIResult{
				Provider: "vision:ppocrv6-medium-ocr",
				Text:     "第一行",
				Lines:    []Line{{Text: "第一行", Confidence: 0.99, Rect: rect}},
			},
		}
		RegisterAIClient(service, client)
		service.ApplyAIOCRPolicy(AIOCRPolicy{
			Enabled:  true,
			Provider: "openai-compatible",
			BaseURL:  "http://127.0.0.1:18000/v1",
			Model:    "ppocrv6-medium-ocr",
		})

		res := service.RecognizePinnedCapture("cap-1")
		if !res.OK || len(client.jobs) != 1 || !client.jobs[0].NeedRegions {
			t.Fatalf("expected NeedRegions=true for ppocr pinned capture, res=%#v jobs=%#v", res, client.jobs)
		}
		if len(res.Lines) != 1 || res.Lines[0].Rect != rect {
			t.Fatalf("expected geometry preserved, got %#v", res.Lines)
		}
	})

	t.Run("accepts plain text without geometry instead of failing to missing local OCR", func(t *testing.T) {
		service := NewService(nil, nil)
		service.runner = func(_ context.Context, _ string) (bridgeOutput, Status) {
			t.Fatal("local OCR should not run when AI returned valid plain text in regionPrefer mode")
			return bridgeOutput{}, Status{}
		}
		client := &fakeAIClient{
			result: AIResult{
				Provider: "vision:ppocrv6-medium-ocr",
				Text:     "无坐标文本",
				Lines:    []Line{{Text: "无坐标文本", Confidence: 1}},
			},
		}
		RegisterAIClient(service, client)
		service.ApplyAIOCRPolicy(AIOCRPolicy{
			Enabled:  true,
			Provider: "openai-compatible",
			BaseURL:  "http://127.0.0.1:18000/v1",
			Model:    "ppocrv6-medium-ocr",
		})

		res := service.RecognizePinnedImagePath(imagePath)
		if !res.OK || res.Text != "无坐标文本" || len(client.jobs) != 1 || !client.jobs[0].NeedRegions {
			t.Fatalf("expected plain text accepted without local fallback, res=%#v jobs=%#v", res, client.jobs)
		}
	})

	t.Run("retries without NeedRegions if spotting prompt errors", func(t *testing.T) {
		service := NewService(nil, nil)
		service.runner = func(_ context.Context, _ string) (bridgeOutput, Status) {
			t.Fatal("local OCR should not run when standard prompt retry succeeds")
			return bridgeOutput{}, Status{}
		}
		client := &sequenceAIClient{
			responses: []struct {
				res AIResult
				err error
			}{
				{err: errors.New("spotting unsupported")},
				{res: AIResult{Provider: "vision:ppocrv6-medium-ocr", Text: "回退普通模式成功"}},
			},
		}
		RegisterAIClient(service, client)
		service.ApplyAIOCRPolicy(AIOCRPolicy{
			Enabled:  true,
			Provider: "openai-compatible",
			BaseURL:  "http://127.0.0.1:18000/v1",
			Model:    "ppocrv6-medium-ocr",
		})

		res := service.RecognizePinnedImagePath(imagePath)
		if !res.OK || res.Text != "回退普通模式成功" {
			t.Fatalf("expected standard-prompt retry to succeed, got %#v", res)
		}
		if len(client.jobs) != 2 || !client.jobs[0].NeedRegions || client.jobs[1].NeedRegions {
			t.Fatalf("expected first job NeedRegions=true then NeedRegions=false, got %#v", client.jobs)
		}
	})
}

type sequenceAIClient struct {
	jobs      []AIOCRJob
	responses []struct {
		res AIResult
		err error
	}
}

func (s *sequenceAIClient) RecognizeImageOCR(_ context.Context, job AIOCRJob) (AIResult, error) {
	idx := len(s.jobs)
	s.jobs = append(s.jobs, job)
	if idx >= len(s.responses) {
		return AIResult{}, errors.New("unexpected extra call")
	}
	return s.responses[idx].res, s.responses[idx].err
}

func testImage(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "image.png")
	if err := osWriteFile(path, []byte("not actually decoded by fake OCR")); err != nil {
		t.Fatal(err)
	}
	return path
}

var osWriteFile = func(name string, data []byte) error {
	return os.WriteFile(name, data, 0o600)
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

type fakeCaptures struct {
	entry capturehistory.Entry
}

func (f fakeCaptures) Entry(id string) capturehistory.Entry {
	if id == f.entry.ID {
		return f.entry
	}
	return capturehistory.Entry{}
}

func (f fakeCaptures) CaptureScreen(source string) capturehistory.Status {
	entry := f.entry
	entry.Source = source
	return capturehistory.Status{Entries: []capturehistory.Entry{entry}}
}

type fakeClipboard struct {
	entry clipboardhistory.Entry
}

func (f fakeClipboard) Entry(id string) clipboardhistory.Entry {
	if id == f.entry.ID {
		return f.entry
	}
	return clipboardhistory.Entry{}
}

type fakeAIClient struct {
	result AIResult
	err    error
	jobs   []AIOCRJob
}

func (f *fakeAIClient) RecognizeImageOCR(_ context.Context, job AIOCRJob) (AIResult, error) {
	f.jobs = append(f.jobs, job)
	return f.result, f.err
}

func TestRunConfiguredOCRFallbackGetsFreshLocalTimeoutBudget(t *testing.T) {
	imagePath := testImage(t)
	service := NewService(nil, nil)

	var fallbackDeadline time.Time
	var fallbackHasDeadline bool
	service.runner = func(ctx context.Context, _ string) (bridgeOutput, Status) {
		if ctx.Err() != nil {
			return bridgeOutput{OK: false, Error: ctx.Err().Error()}, Status{Available: true, Provider: "local-rapidocr"}
		}
		fallbackDeadline, fallbackHasDeadline = ctx.Deadline()
		return bridgeOutput{OK: true, Provider: "local-rapidocr", Text: "fallback ok"}, Status{Available: true, Provider: "local-rapidocr"}
	}

	RegisterAIClient(service, &fakeAIClient{err: context.DeadlineExceeded})
	policy := AIOCRPolicy{
		Enabled:  true,
		Provider: "openai-compatible",
		BaseURL:  "http://127.0.0.1:18000/v1",
		Model:    "test-vision",
	}
	service.ApplyAIOCRPolicy(policy)

	// Simulate an already nearly-expired parent context that would fail local OCR unless refreshed.
	parentCtx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	time.Sleep(10 * time.Millisecond)

	out, _ := service.runConfiguredOCR(parentCtx, imagePath, policy, regionNone)
	if !out.OK || out.Text != "fallback ok" {
		t.Fatalf("expected fresh-budget local fallback to succeed, got %#v", out)
	}
	if !fallbackHasDeadline || time.Until(fallbackDeadline) < 20*time.Second {
		t.Fatalf("expected ~30s local fallback deadline, got remaining=%v", time.Until(fallbackDeadline))
	}
}

func TestComputeRuneAdvancesWeightsCJKWiderThanASCII(t *testing.T) {
	adv := ComputeRuneAdvances([]rune("中文ab"))
	if len(adv) != 5 {
		t.Fatalf("expected len(adv)=5, got %d", len(adv))
	}
	cjkWidth := adv[1] - adv[0]
	asciiWidth := adv[3] - adv[2]
	if cjkWidth <= asciiWidth*1.4 {
		t.Fatalf("expected CJK rune width (%f) > 1.4x ASCII width (%f)", cjkWidth, asciiWidth)
	}
}
