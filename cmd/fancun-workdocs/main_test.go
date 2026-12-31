package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestStandaloneStorageDirRespectsEnvAndIsolation(t *testing.T) {
	t.Setenv("FANCUN_WORKDOCS_DIR", "")
	dir := standaloneStorageDir()
	if !strings.Contains(dir, appDataDirName) && !strings.Contains(dir, ".fancun-workdocs") {
		t.Fatalf("expected isolated standalone storage dir containing %q, got %q", appDataDirName, dir)
	}
	if filepath.Base(dir) == "Fancun" {
		t.Fatalf("standalone storage dir must NOT collide with main Fancun dir: %q", dir)
	}

	custom := filepath.Join(t.TempDir(), "custom-wd")
	t.Setenv("FANCUN_WORKDOCS_DIR", custom)
	if got := standaloneStorageDir(); got != custom {
		t.Fatalf("expected env override %q, got %q", custom, got)
	}
}

func TestWindowStatePersistence(t *testing.T) {
	dir := t.TempDir()
	def := loadWindowState(dir)
	if def.Width != 1360 || def.Height != 860 || def.Maximized {
		t.Fatalf("unexpected default window state: %+v", def)
	}
	want := savedWindowState{Width: 1480, Height: 920, Maximized: true}
	saveWindowState(dir, want)
	got := loadWindowState(dir)
	if got != want {
		t.Fatalf("saved/loaded window state mismatch: got %+v, want %+v", got, want)
	}
}

func TestParseMCPArgs(t *testing.T) {
	u, tok := parseMCPArgs([]string{"--url", "http://192.168.1.10:18765/mcp", "--token=fc_tok_123"})
	if u != "http://192.168.1.10:18765/mcp" || tok != "fc_tok_123" {
		t.Fatalf("unexpected parsed mcp args: url=%q token=%q", u, tok)
	}
}
