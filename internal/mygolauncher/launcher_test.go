package mygolauncher

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"fancun/internal/contracts"
	"fancun/internal/search"

	"github.com/egoist/mygo/ui"
)

type stubProvider struct {
	results []contracts.SearchResult
}

func (p stubProvider) Search(string) []contracts.SearchResult {
	return p.results
}

func TestControllerSearchSelectionKeyboardAndIME(t *testing.T) {
	provider := stubProvider{
		results: []contracts.SearchResult{
			{
				ID:       "res-1",
				Type:     contracts.ResultFile,
				Title:    "notes.md",
				Subtitle: `C:\work\notes.md`,
				Icon:     "file",
				Preview: contracts.PreviewDescriptor{
					Kind:  contracts.PreviewText,
					Title: "notes.md",
					Text:  `C:\work\notes.md`,
				},
				Actions: []contracts.PreviewAction{
					contracts.CopyAction("copy", "复制路径", `C:\work\notes.md`, ""),
				},
			},
			{
				ID:       "res-2",
				Type:     contracts.ResultCommand,
				Title:    "打开设置",
				Subtitle: "管理应用配置",
				Icon:     "settings",
				Preview: contracts.PreviewDescriptor{
					Kind:  contracts.PreviewSettings,
					Title: "打开设置",
				},
				Actions: []contracts.PreviewAction{
					{ID: "open_tool", Label: "打开设置", Kind: contracts.ActionRun, Payload: map[string]interface{}{"command": "open_settings"}},
				},
			},
		},
	}

	hiddenCount := 0
	openedView := ""
	svc := search.NewServiceWithState(nil, provider)
	ctrl := NewController(Deps{
		Search: svc,
		ActionDeps: ActionDeps{
			OpenToolView: func(view string) bool {
				openedView = view
				return true
			},
		},
		OnRequestHide: func() {
			hiddenCount++
		},
	})

	ctrl.applySearchResponse(0, "notes", contracts.SearchResponse{
		Query:   "notes",
		Results: provider.results,
		Elapsed: 4,
	}, true)

	ctrl.OnShow(false)
	tt := ui.NewTester(ctrl.render, WindowWidth, ExpandedHeight)
	tt.Frame()

	ctrl.mu.Lock()
	expanded := ctrl.expanded
	selID := ctrl.selectedID
	ctrl.mu.Unlock()
	if !expanded {
		t.Fatal("expected launcher to expand when results exist")
	}
	if selID != "res-1" {
		t.Fatalf("expected initial selection res-1, got %q", selID)
	}
	if !tt.HasText("notes.md") || !tt.HasText("打开设置") {
		t.Fatalf("expected rendered results in tester, got %q", tt.Texts())
	}

	// Move down via keyboard in headless tester.
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	ctrl.mu.Lock()
	selID = ctrl.selectedID
	ctrl.mu.Unlock()
	if selID != "res-2" {
		t.Fatalf("expected selection res-2 after KeyDown, got %q", selID)
	}

	// While IME is composing Chinese, Enter and Esc must NOT execute or hide.
	tt.Compose("zhong", 5)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if openedView != "" {
		t.Fatalf("expected Enter during IME composition not to execute action, openedView=%q", openedView)
	}
	if hiddenCount != 0 {
		t.Fatalf("expected Escape during IME composition not to hide launcher, hiddenCount=%d", hiddenCount)
	}

	// Commit / end composition, then Enter executes primary action and Escape hides.
	tt.Compose("", 0)
	tt.Frame()

	ctrl.triggerAction(provider.results[1].Actions[0])
	if openedView != "settings" {
		t.Fatalf("expected settings view to open, got %q", openedView)
	}
	beforeHide := hiddenCount
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if hiddenCount <= beforeHide {
		t.Fatal("expected Escape after composition to trigger hide callback")
	}
}

func TestPluginTriggerEnterCompletesKeyword(t *testing.T) {
	trigger := contracts.SearchResult{
		ID:       "trig-json",
		Type:     contracts.ResultPluginTrigger,
		Title:    "JSON 工具",
		Subtitle: "格式化或校验 JSON",
		Icon:     "plugin_trigger",
		Payload: map[string]interface{}{
			"keyword": "json",
			"commandSchema": map[string]interface{}{
				"usage":    "json <payload>",
				"examples": []string{`json {"a":1}`},
			},
		},
	}

	ctrl := NewController(Deps{})
	ctrl.applySearchResponse(0, "js", contracts.SearchResponse{
		Query:   "js",
		Results: []contracts.SearchResult{trigger},
		Elapsed: 2,
	}, true)
	ctrl.OnShow(false)

	tt := ui.NewTester(ctrl.render, WindowWidth, ExpandedHeight)
	tt.Frame()

	if !tt.HasText("json <payload>") || !tt.HasText(`json {"a":1}`) {
		t.Fatalf("expected command usage and example in preview, got %q", tt.Texts())
	}

	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	ctrl.mu.Lock()
	gotQuery := ctrl.query
	ctrl.mu.Unlock()
	if gotQuery != "json " {
		t.Fatalf("expected plugin trigger Enter to complete query to %q, got %q", "json ", gotQuery)
	}
}

func TestEncodeQRBitmapAndOnHideClearsPreviewBitmaps(t *testing.T) {
	bmp := encodeQRBitmap("https://fancun.local/test")
	if bmp == nil {
		t.Fatal("expected non-nil QR bitmap")
	}
	w, h := bmp.Size()
	if w <= 0 || h <= 0 {
		t.Fatalf("expected positive QR dimensions, got %dx%d", w, h)
	}

	ctrl := NewController(Deps{})
	qrRes := contracts.SearchResult{
		ID:    "qr-1",
		Type:  contracts.ResultPluginResult,
		Title: "二维码预览",
		Payload: map[string]interface{}{
			"qrText": "https://fancun.local/qr",
		},
		Preview: contracts.PreviewDescriptor{
			Kind:  contracts.PreviewImage,
			Title: "二维码预览",
		},
	}
	ctrl.applySearchResponse(0, "qr", contracts.SearchResponse{
		Query:   "qr",
		Results: []contracts.SearchResult{qrRes},
	}, true)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := ctrl.previewBitmaps.Get("qr:https://fancun.local/qr"); ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := ctrl.previewBitmaps.Get("qr:https://fancun.local/qr"); !ok {
		t.Fatal("expected QR preview bitmap to populate previewBitmaps cache")
	}

	ctrl.OnHide()
	if _, ok := ctrl.previewBitmaps.Get("qr:https://fancun.local/qr"); ok {
		t.Fatal("expected OnHide to clear previewBitmaps cache")
	}
}

func TestControllerTwoStepConfirmationForClipboardDelete(t *testing.T) {
	ctrl := NewController(Deps{})
	action := contracts.PreviewAction{
		ID:      "clipboard_delete",
		Label:   "删除",
		Kind:    contracts.ActionDanger,
		Payload: map[string]interface{}{"clipboardId": "clip-1"},
	}

	ctrl.triggerAction(action)
	ctrl.mu.Lock()
	first := ctrl.lastAction
	ctrl.mu.Unlock()
	if first == nil || !first.RequiresConfirmation {
		t.Fatalf("expected first delete click to request confirmation, got %#v", first)
	}

	tt := ui.NewTester(ctrl.render, WindowWidth, ExpandedHeight)
	tt.Frame()
	if !tt.HasText("删除剪贴板记录") {
		t.Fatalf("expected confirmation banner in footer, got %q", tt.Texts())
	}
}

func TestMultilineResultTitleCollapsesToSingleLineInListAndHeader(t *testing.T) {
	formattedJSON := "{\n    \"qwe\": 123\n}"
	res := contracts.SearchResult{
		ID:       "json-format",
		Type:     contracts.ResultPluginResult,
		Title:    "格式化结果: " + formattedJSON,
		Subtitle: "JSON\n扩展",
		Icon:     "code",
		Preview: contracts.PreviewDescriptor{
			Kind:  contracts.PreviewText,
			Title: "格式化结果: " + formattedJSON,
			Text:  formattedJSON,
		},
	}

	ctrl := NewController(Deps{})
	ctrl.applySearchResponse(0, `json {"qwe":123}`, contracts.SearchResponse{
		Query:   `json {"qwe":123}`,
		Results: []contracts.SearchResult{res},
		Elapsed: 3,
	}, true)

	wantTitle := `格式化结果: { "qwe": 123 }`
	ctrl.mu.Lock()
	gotTitle := ctrl.preview.title
	gotSub := ctrl.preview.subtitle
	gotBody := ctrl.preview.text
	ctrl.mu.Unlock()

	if gotTitle != wantTitle {
		t.Fatalf("expected collapsed single-line preview title %q, got %q", wantTitle, gotTitle)
	}
	if gotSub != "JSON 扩展" {
		t.Fatalf("expected collapsed single-line preview subtitle, got %q", gotSub)
	}
	if gotBody != formattedJSON {
		t.Fatalf("expected formatted multiline JSON preserved in preview body, got %q", gotBody)
	}

	tt := ui.NewTester(ctrl.render, WindowWidth, ExpandedHeight)
	tt.Frame()
	if !tt.HasText(wantTitle) {
		t.Fatalf("expected rendered launcher to contain collapsed title %q, got %q", wantTitle, tt.Texts())
	}
	if !tt.HasText("JSON 扩展") {
		t.Fatalf("expected rendered launcher to contain collapsed subtitle, got %q", tt.Texts())
	}
	// Ensure preview body preserves the multiline JSON content.
	foundBody := false
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "\"qwe\": 123") && strings.Contains(txt, "\n") {
			foundBody = true
			break
		}
	}
	if !foundBody {
		t.Fatalf("expected preview body to retain multiline JSON, got %q", tt.Texts())
	}
}

func TestTypingDebouncesSearchAndEnterExecutesPrimaryAction(t *testing.T) {
	openedCh := make(chan string, 1)
	provider := stubProvider{
		results: []contracts.SearchResult{
			{
				ID:       "res-settings",
				Type:     contracts.ResultCommand,
				Title:    "打开设置",
				Subtitle: "管理应用配置",
				Icon:     "settings",
				Actions: []contracts.PreviewAction{
					{ID: "open_tool", Label: "打开设置", Kind: contracts.ActionRun, Payload: map[string]interface{}{"command": "open_settings"}},
				},
			},
		},
	}

	svc := search.NewServiceWithState(nil, provider)
	ctrl := NewController(Deps{
		Search: svc,
		ActionDeps: ActionDeps{
			OpenToolView: func(view string) bool {
				select {
				case openedCh <- view:
				default:
				}
				return true
			},
		},
	})

	ctrl.OnShow(false)
	tt := ui.NewTester(ctrl.render, WindowWidth, ExpandedHeight)
	tt.Frame()

	tt.Type("settings")
	tt.Frame()

	// Wait for debounce (90ms) + SearchWithProgress to populate results.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ctrl.mu.Lock()
		n := len(ctrl.results)
		ctrl.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	tt.Frame()
	if !tt.HasText("打开设置") {
		t.Fatalf("expected debounced search to render result, got %q", tt.Texts())
	}

	// Press Enter to execute primary action.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	select {
	case view := <-openedCh:
		if view != "settings" {
			t.Fatalf("expected Enter to open settings view, got %q", view)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Enter primary action execution")
	}

	// OnShow(true) resets query and collapses launcher.
	ctrl.OnShow(true)
	tt.Frame()
	ctrl.mu.Lock()
	q := ctrl.query
	exp := ctrl.expanded
	ctrl.mu.Unlock()
	if q != "" || exp {
		t.Fatalf("expected OnShow(true) to reset query and collapse launcher, got query=%q expanded=%v", q, exp)
	}
}

func TestLauncherLeftAndRightPanesAreTopAlignedWithSingleAndManyResults(t *testing.T) {
	ctrl := NewController(Deps{})
	single := contracts.SearchResult{
		ID:       "tool-api",
		Type:     contracts.ResultCommand,
		Title:    "打开 API 测试",
		Subtitle: "API 测试",
		Preview: contracts.PreviewDescriptor{
			Kind:     contracts.PreviewText,
			Title:    "打开 API 测试",
			Subtitle: "API 测试",
			Text:     "编辑请求、切换环境变量并查看响应断言结果。",
		},
	}
	ctrl.applySearchResponse(0, "API", contracts.SearchResponse{
		Query:   "API",
		Results: []contracts.SearchResult{single},
		Elapsed: 1,
	}, true)

	tt := ui.NewTester(ctrl.render, WindowWidth, ExpandedHeight)
	tt.Frame()

	// Both the left "搜索结果" header and right preview body must sit near the top,
	// never vertically centered in the 500px body.
	headerInfo, ok := tt.Access("搜索结果")
	if !ok || headerInfo.Bounds.Y >= 130 {
		t.Fatalf("expected 搜索结果 header near top of left pane (Y < 130), got ok=%v info=%+v", ok, headerInfo)
	}
	previewInfo, ok := tt.Access("编辑请求、切换环境变量并查看响应断言结果。")
	if !ok || previewInfo.Bounds.Y >= 240 {
		t.Fatalf("expected preview body near top of right pane (Y < 240), got ok=%v info=%+v", ok, previewInfo)
	}

	// Now populate 30 results and verify the top item ("打开 API 测试") is NOT pushed above the viewport!
	many := make([]contracts.SearchResult, 0, 30)
	many = append(many, single)
	for i := 1; i < 30; i++ {
		many = append(many, contracts.SearchResult{
			ID:       fmt.Sprintf("file-%d", i),
			Type:     contracts.ResultFile,
			Title:    "api",
			Subtitle: fmt.Sprintf(`C:\Users\luwei\workspace\project-%d\api`, i),
		})
	}
	ctrl.applySearchResponse(0, "API", contracts.SearchResponse{
		Query:   "API",
		Results: many,
		Elapsed: 5,
	}, true)
	tt.Frame()

	firstInfo, ok := tt.Access("打开 API 测试")
	if !ok || firstInfo.Bounds.Y < 80 || firstInfo.Bounds.Y >= 200 {
		t.Fatalf("expected first result item to remain visible at top of left pane with 30 results, got ok=%v info=%+v", ok, firstInfo)
	}
}

func TestLauncherSecondaryShortcutsOpenParentAndCopyPath(t *testing.T) {
	copiedCh := make(chan string, 1)
	fileRes := contracts.SearchResult{
		ID:       "file-demo",
		Type:     contracts.ResultFile,
		Title:    "notes.md",
		Subtitle: `C:\work\notes.md`,
		Actions: []contracts.PreviewAction{
			{ID: "open", Label: "打开", Kind: contracts.ActionOpen, Shortcut: "Enter", Payload: map[string]interface{}{"path": `C:\work\notes.md`}},
			{ID: "open_parent", Label: "打开所在文件夹", Kind: contracts.ActionOpenParent, Payload: map[string]interface{}{"path": `C:\work\notes.md`}},
			contracts.CopyAction("copy_path", "复制路径", `C:\work\notes.md`, ""),
		},
	}

	ctrl := NewController(Deps{
		ActionDeps: ActionDeps{
			WriteClipboardText: func(text string) bool {
				select {
				case copiedCh <- text:
				default:
				}
				return true
			},
		},
	})
	ctrl.applySearchResponse(0, "notes", contracts.SearchResponse{
		Query:   "notes",
		Results: []contracts.SearchResult{fileRes},
		Elapsed: 1,
	}, true)
	ctrl.OnShow(false)

	tt := ui.NewTester(ctrl.render, WindowWidth, ExpandedHeight)
	tt.Frame()

	if !tt.HasText("Ctrl+Enter") || !tt.HasText("Ctrl+Shift+C") {
		t.Fatalf("expected footer shortcut hints for open_parent and copy_path, got %q", tt.Texts())
	}

	// Ctrl+Shift+C copies the path even when search input is focused.
	tt.Key(ui.Cmd|ui.Shift, ui.KeyC)
	tt.Frame()
	select {
	case got := <-copiedCh:
		if got != `C:\work\notes.md` {
			t.Fatalf("expected Ctrl+Shift+C to copy path, got %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Ctrl+Shift+C copy_path action")
	}

	// Ctrl+Enter matches open_parent action.
	if !ctrl.runSelectedOpenParent() {
		t.Fatal("expected Ctrl+Enter to match open_parent action")
	}
}
