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
	ui.TakeTurn(t)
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
	t.Cleanup(tt.Close)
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

func TestPluginTriggerEnterAndTabCompleteKeyword(t *testing.T) {
	ui.TakeTurn(t)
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
	t.Cleanup(tt.Close)
	tt.Frame()

	if !tt.HasText("json <payload>") || !tt.HasText(`json {"a":1}`) {
		t.Fatalf("expected command usage and example in preview, got %q", tt.Texts())
	}

	// Tab completes trigger keyword.
	tt.Key(0, ui.KeyTab)
	tt.Frame()

	ctrl.mu.Lock()
	gotQuery := ctrl.query
	ctrl.mu.Unlock()
	if gotQuery != "json " {
		t.Fatalf("expected plugin trigger Tab to complete query to %q, got %q", "json ", gotQuery)
	}

	// Re-apply and verify Enter also completes keyword.
	ctrl.applySearchResponse(ctrl.searchSeq, "js", contracts.SearchResponse{
		Query:   "js",
		Results: []contracts.SearchResult{trigger},
		Elapsed: 2,
	}, true)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	ctrl.mu.Lock()
	gotQuery = ctrl.query
	ctrl.mu.Unlock()
	if gotQuery != "json " {
		t.Fatalf("expected plugin trigger Enter to complete query to %q, got %q", "json ", gotQuery)
	}
}

func TestPageUpPageDownAndEscapeClearBeforeHide(t *testing.T) {
	ui.TakeTurn(t)
	many := make([]contracts.SearchResult, 0, 20)
	for i := 0; i < 20; i++ {
		many = append(many, contracts.SearchResult{
			ID:       fmt.Sprintf("item-%02d", i),
			Type:     contracts.ResultCommand,
			Title:    fmt.Sprintf("命令项 %02d", i),
			Subtitle: fmt.Sprintf("说明 %02d", i),
		})
	}

	hiddenCount := 0
	ctrl := NewController(Deps{
		OnRequestHide: func() { hiddenCount++ },
	})
	ctrl.mu.Lock()
	ctrl.query = "命令"
	ctrl.queryDirtyFromCode = true
	ctrl.mu.Unlock()
	ctrl.applySearchResponse(0, "命令", contracts.SearchResponse{
		Query:   "命令",
		Results: many,
		Elapsed: 2,
	}, true)
	ctrl.OnShow(false)

	tt := ui.NewTester(ctrl.render, WindowWidth, ExpandedHeight)
	t.Cleanup(tt.Close)
	tt.Frame()

	// PageDown jumps by pageJumpStep.
	tt.Key(0, ui.KeyPageDown)
	tt.Frame()
	ctrl.mu.Lock()
	afterPgDn := ctrl.selectedID
	ctrl.mu.Unlock()
	if afterPgDn != fmt.Sprintf("item-%02d", pageJumpStep) {
		t.Fatalf("expected PageDown to jump to item-%02d, got %q", pageJumpStep, afterPgDn)
	}

	// PageUp returns to item-00 (clamped, never wrapping to bottom).
	tt.Key(0, ui.KeyPageUp)
	tt.Frame()
	ctrl.mu.Lock()
	afterPgUp := ctrl.selectedID
	ctrl.mu.Unlock()
	if afterPgUp != "item-00" {
		t.Fatalf("expected PageUp to return to item-00, got %q", afterPgUp)
	}

	// Escape #1: clears pending confirmation without clearing query or hiding.
	ctrl.setPendingConfirmation("danger-key", 5*time.Second)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	ctrl.mu.Lock()
	confirmAfter1 := ctrl.pendingConfirmKey
	queryAfter1 := ctrl.query
	ctrl.mu.Unlock()
	if confirmAfter1 != "" || queryAfter1 != "命令" || hiddenCount != 0 {
		t.Fatalf("first Escape should clear confirmation only: confirm=%q query=%q hidden=%d", confirmAfter1, queryAfter1, hiddenCount)
	}

	// Escape #2: clears non-empty query without hiding.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	ctrl.mu.Lock()
	queryAfter2 := ctrl.query
	ctrl.mu.Unlock()
	if queryAfter2 != "" || hiddenCount != 0 {
		t.Fatalf("second Escape should clear query without hiding: query=%q hidden=%d", queryAfter2, hiddenCount)
	}

	// Escape #3: query is empty, now hides launcher.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if hiddenCount != 1 {
		t.Fatalf("third Escape with empty query should hide launcher, got hidden=%d", hiddenCount)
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
		time.Sleep(15 * time.Millisecond)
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
	ui.TakeTurn(t)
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
	t.Cleanup(tt.Close)
	tt.Frame()
	if !tt.HasText("删除剪贴板记录") {
		t.Fatalf("expected confirmation banner in footer, got %q", tt.Texts())
	}
}

func TestMultilineResultTitleCollapsesToSingleLineInListAndHeader(t *testing.T) {
	ui.TakeTurn(t)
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
	t.Cleanup(tt.Close)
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
	ui.TakeTurn(t)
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
	t.Cleanup(tt.Close)
	tt.Frame()

	tt.Type("settings")
	tt.Frame()

	// Wait for fast debounce + SearchWithFileDelay to populate results.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ctrl.mu.Lock()
		n := len(ctrl.results)
		ctrl.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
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
	ui.TakeTurn(t)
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
	t.Cleanup(tt.Close)
	tt.Frame()

	// Both the left "搜索结果" header and right preview body must sit near the top,
	// never vertically centered in the 500px body.
	headerInfo, ok := tt.AccessNamed("搜索结果")
	if !ok || headerInfo.Bounds.Y >= 130 {
		t.Fatalf("expected 搜索结果 header near top of left pane (Y < 130), got ok=%v info=%+v", ok, headerInfo)
	}
	previewInfo, ok := tt.AccessNamed("编辑请求、切换环境变量并查看响应断言结果。")
	if !ok || previewInfo.Bounds.Y >= 240 {
		t.Fatalf("expected preview body near top of right pane (Y < 240), got ok=%v info=%+v", ok, previewInfo)
	}

	// Populate 50 results into virtualized ui.List and verify top item stays near top
	// and dark mode renders cleanly without panicking.
	many := make([]contracts.SearchResult, 0, 50)
	many = append(many, single)
	for i := 1; i < 50; i++ {
		many = append(many, contracts.SearchResult{
			ID:       fmt.Sprintf("file-%d", i),
			Type:     contracts.ResultFile,
			Title:    fmt.Sprintf("api-file-%02d", i),
			Subtitle: fmt.Sprintf(`C:\Users\luwei\workspace\project-%d\api`, i),
		})
	}
	ctrl.applySearchResponse(0, "API", contracts.SearchResponse{
		Query:   "API",
		Results: many,
		Elapsed: 5,
	}, true)
	tt.Frame()

	firstInfo, ok := tt.AccessNamed("打开 API 测试")
	if !ok || firstInfo.Bounds.Y < 80 || firstInfo.Bounds.Y >= 200 {
		t.Fatalf("expected first result item to remain visible at top of left pane with 50 results, got ok=%v info=%+v", ok, firstInfo)
	}
	// Virtualization check: bottom-most item (49) should NOT be rendered while at scroll top.
	if tt.HasText("api-file-49") {
		t.Fatal("expected ui.List virtualization to avoid rendering far-offscreen row 49")
	}

	// Dark mode switch should render cleanly.
	tt.SetDark(true)
	tt.Frame()
	if !tt.HasText("打开 API 测试") {
		t.Fatal("expected dark mode launcher to render cleanly")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads in launcher view: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects in launcher view: %v", se)
	}
	if sw := tt.StoreWrites(); len(sw) > 0 {
		t.Fatalf("unexpected store writes during launcher render/effects: %v", sw)
	}
}

func TestLauncherSecondaryShortcutsOpenParentAndCopyPath(t *testing.T) {
	ui.TakeTurn(t)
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
	t.Cleanup(tt.Close)
	tt.Frame()

	wantOpenParent := (ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyEnter}).String()
	wantCopyPath := (ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyC}).String()
	if !tt.HasText(wantOpenParent) || !tt.HasText(wantCopyPath) {
		t.Fatalf("expected footer shortcut hints %q and %q, got %q", wantOpenParent, wantCopyPath, tt.Texts())
	}

	// Cmd+Shift+C copies the path even when search input is focused.
	tt.Key(ui.Cmd|ui.Shift, ui.KeyC)
	tt.Frame()
	select {
	case got := <-copiedCh:
		if got != `C:\work\notes.md` {
			t.Fatalf("expected Cmd+Shift+C to copy path, got %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Cmd+Shift+C copy_path action")
	}

	// Cmd+Enter matches open_parent action.
	if !ctrl.runSelectedOpenParent() {
		t.Fatal("expected Cmd+Enter to match open_parent action")
	}
}
