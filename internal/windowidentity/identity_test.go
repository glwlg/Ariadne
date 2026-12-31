package windowidentity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fancun/assets"
)

func TestModuleIdentityCoversFourDedicatedModulesOnly(t *testing.T) {
	cases := []struct {
		view     string
		wantID   string
		wantFile string
	}{
		{"notepad", "Fancun.Notepad", "logo-notepad.ico"},
		{"image-viewer", "Fancun.ImageViewer", "logo-image-viewer.ico"},
		{"disk-radar", "Fancun.DiskRadar", "logo-disk-radar.ico"},
		{"api-testing", "Fancun.APITesting", "logo-api-testing.ico"},
		{"work-docs", "Fancun.WorkDocs", "logo-work-docs.ico"},
	}
	for _, tc := range cases {
		id, ok := assets.ModuleIdentityForView(tc.view)
		if !ok {
			t.Fatalf("expected dedicated identity for %q", tc.view)
		}
		if id.AppID != tc.wantID || id.IconFile != tc.wantFile || len(id.IconPNG) == 0 || id.DisplayName == "" {
			t.Fatalf("unexpected identity for %q: %+v", tc.view, id)
		}
		icon := assets.WindowIconForView(tc.view, assets.LogoPNG)
		if len(icon) != len(id.IconPNG) {
			t.Fatalf("expected module PNG icon for %q", tc.view)
		}
	}

	for _, shared := range []string{"settings", "clipboard", "capture", "hosts", "workflow", "json-compare", "network-monitor", "airplay"} {
		if _, ok := assets.ModuleIdentityForView(shared); ok {
			t.Fatalf("expected %q to share main Fancun identity", shared)
		}
		icon := assets.WindowIconForView(shared, assets.LogoPNG)
		if len(icon) != len(assets.LogoPNG) {
			t.Fatalf("expected main logo fallback for %q", shared)
		}
	}
}

func TestResolveRelaunchPropertiesUsesCompanionICOAndViewerBinary(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "fancun.exe")
	viewerExe := filepath.Join(dir, "fancun-viewer.exe")
	notepadICO := filepath.Join(dir, "logo-notepad.ico")
	viewerICO := filepath.Join(dir, "logo-image-viewer.ico")
	for _, p := range []string{exePath, viewerExe, notepadICO, viewerICO} {
		if err := os.WriteFile(p, []byte("stub"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	npID, _ := assets.ModuleIdentityForView("notepad")
	iconRes, cmd := resolveRelaunchProperties(npID, exePath)
	if iconRes != notepadICO+",0" {
		t.Fatalf("expected notepad icon resource %q, got %q", notepadICO+",0", iconRes)
	}
	if !strings.Contains(cmd, "--view notepad") {
		t.Fatalf("expected notepad relaunch cmd with --view notepad, got %q", cmd)
	}

	ivID, _ := assets.ModuleIdentityForView("image-viewer")
	ivIcon, ivCmd := resolveRelaunchProperties(ivID, exePath)
	if ivIcon != viewerICO+",0" {
		t.Fatalf("expected viewer icon resource %q, got %q", viewerICO+",0", ivIcon)
	}
	if ivCmd != `"`+viewerExe+`"` {
		t.Fatalf("expected viewer relaunch cmd to prefer fancun-viewer.exe, got %q", ivCmd)
	}
}
