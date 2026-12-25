package fluidlauncher

import (
	"testing"

	"fancun/internal/contracts"
	"fancun/internal/search"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

type stubProvider struct {
	results []contracts.SearchResult
}

func (p stubProvider) Search(string) []contracts.SearchResult {
	return p.results
}

func TestControllerSearchSelectionAndKeyboardNavigation(t *testing.T) {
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

	if !ctrl.expandedProp.Get() {
		t.Fatal("expected launcher to expand when results exist")
	}
	if ctrl.selectedProp.Get().ID != "res-1" {
		t.Fatalf("expected initial selection res-1, got %q", ctrl.selectedProp.Get().ID)
	}

	// Move down via keyboard handler
	if !ctrl.handleKey(fluidui.KeyDown, fluidui.Modifiers{}) {
		t.Fatal("expected KeyDown to be handled")
	}
	if ctrl.selectedProp.Get().ID != "res-2" {
		t.Fatalf("expected selection res-2 after KeyDown, got %q", ctrl.selectedProp.Get().ID)
	}

	// Trigger open_tool directly
	ctrl.triggerAction(provider.results[1].Actions[0])
	if openedView != "settings" {
		t.Fatalf("expected settings view to open, got %q", openedView)
	}

	// Escape requests hide
	if !ctrl.handleKey(fluidui.KeyEscape, fluidui.Modifiers{}) {
		t.Fatal("expected KeyEscape to be handled")
	}
	if hiddenCount == 0 {
		t.Fatal("expected Escape to trigger hide callback")
	}
}

func TestEncodeQRBitmapProducesValidBitmap(t *testing.T) {
	bmp := encodeQRBitmap("https://fancun.local/test")
	if bmp == nil {
		t.Fatal("expected non-nil QR bitmap")
	}
	w, h := bmp.Size()
	if w <= 0 || h <= 0 {
		t.Fatalf("expected positive QR dimensions, got %dx%d", w, h)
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
}
