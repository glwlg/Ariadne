package apps

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"fancun/internal/contracts"
)

func TestSearchReturnsStartMenuShortcutResults(t *testing.T) {
	root := t.TempDir()
	shortcutPath := filepath.Join(root, "Tools", "Fancun Notes.lnk")
	if err := os.MkdirAll(filepath.Dir(shortcutPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shortcutPath, []byte("shortcut"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithRoots(root)

	results := service.Search("fancun")

	if len(results) != 1 {
		t.Fatalf("expected one app result, got %#v", results)
	}
	result := results[0]
	if result.Type != contracts.ResultApp {
		t.Fatalf("expected app result, got %s", result.Type)
	}
	if result.Title != "Fancun Notes" {
		t.Fatalf("unexpected app title: %q", result.Title)
	}
	if result.Score <= 0 {
		t.Fatalf("expected positive score: %#v", result)
	}
	if err := contracts.ValidateActionSurface(result); err != nil {
		t.Fatalf("invalid action surface: %v", err)
	}
	if hasActionKind(result, contracts.ActionOpenParent) {
		t.Fatal("app result must not expose open_parent")
	}
	if result.Actions[0].Label != "打开应用" {
		t.Fatalf("expected app launch action, got %#v", result.Actions[0])
	}
}

func TestSearchDoesNotReturnAppsForEmptyQuery(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Calculator.lnk"), []byte("shortcut"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithRoots(root)

	results := service.Search("")

	if len(results) != 0 {
		t.Fatalf("empty query should not return app shortcuts: %#v", results)
	}
}

func TestSearchSortsExactAppNameBeforePathMatches(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"Calculator.lnk", "Utility Calc Helper.lnk"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("shortcut"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	service := NewServiceWithRoots(root)

	results := service.Search("calculator")

	if len(results) == 0 || results[0].Title != "Calculator" {
		t.Fatalf("expected exact app name first: %#v", results)
	}
}

func TestSearchSupportsPinyinInitialsForChineseApps(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"微信.lnk", "钉钉.lnk", "网易云音乐.lnk"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("shortcut"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	service := NewServiceWithRoots(root)

	if hits := service.Search("wx"); len(hits) != 1 || hits[0].Title != "微信" {
		t.Fatalf("expected wx -> 微信, got %#v", hits)
	}
	if hits := service.Search("dd"); len(hits) != 1 || hits[0].Title != "钉钉" {
		t.Fatalf("expected dd -> 钉钉, got %#v", hits)
	}
	if hits := service.Search("wyy"); len(hits) != 1 || hits[0].Title != "网易云音乐" {
		t.Fatalf("expected wyy -> 网易云音乐, got %#v", hits)
	}
}

func TestWarmupPreloadsAppIconsForCachedLookup(t *testing.T) {
	root := t.TempDir()
	shortcutPath := filepath.Join(root, "Visual Studio Code.lnk")
	if err := os.WriteFile(shortcutPath, []byte("shortcut"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithRoots(root)
	var mu sync.Mutex
	cache := map[string]*contracts.IconAsset{}
	preloaded := make(chan struct{}, 1)
	service.SetIconHandlers(
		func(path string) *contracts.IconAsset {
			mu.Lock()
			defer mu.Unlock()
			return cache[path]
		},
		func(path string) *contracts.IconAsset {
			asset := &contracts.IconAsset{URL: "/fancun-file-icons/test.png", CacheKey: "test", Kind: "windows-shell"}
			mu.Lock()
			cache[path] = asset
			mu.Unlock()
			select {
			case preloaded <- struct{}{}:
			default:
			}
			return asset
		},
	)

	service.Warmup()
	select {
	case <-preloaded:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for app icon preload")
	}

	results := service.Search("visual studio")
	if len(results) != 1 || results[0].IconAsset == nil || results[0].IconAsset.CacheKey != "test" {
		t.Fatalf("expected preloaded icon asset on app search result, got %#v", results)
	}
}

func hasActionKind(result contracts.SearchResult, kind contracts.PreviewActionKind) bool {
	for _, action := range result.Actions {
		if action.Kind == kind {
			return true
		}
	}
	return false
}
