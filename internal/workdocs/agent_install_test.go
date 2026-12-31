package workdocs

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentIntegrationsGlobalAndDomesticAndAstrorderDetection(t *testing.T) {
	home := t.TempDir()
	appData := filepath.Join(home, "AppData")
	localApp := filepath.Join(home, "LocalAppData")
	_ = os.MkdirAll(appData, 0o755)
	_ = os.MkdirAll(localApp, 0o755)

	svc := NewServiceWithDir(t.TempDir(), nil)
	defer svc.Close()

	// Seed synthetic host with Claude Code, Codex, WorkBuddy, 千问办公, Trae CN, Qwen Code — WITHOUT Astrorder.
	_ = os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"existing":{"url":"http://localhost:9999"}}}`), 0o644)
	_ = os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("model = \"gpt-5\"\n\n[mcp_servers.other]\nurl = \"http://localhost:1111\"\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(home, ".workbuddy"), 0o755)
	_ = os.MkdirAll(filepath.Join(home, ".qoderwork"), 0o755)
	_ = os.MkdirAll(filepath.Join(appData, "Trae CN", "User"), 0o755)
	_ = os.MkdirAll(filepath.Join(home, ".qwen"), 0o755)

	env := &agentHostEnv{
		goos:       "windows",
		homeDir:    home,
		appDataDir: appData,
		localApp:   localApp,
		lookPath:   func(string) (string, error) { return "", os.ErrNotExist },
	}
	svc.mu.Lock()
	svc.agentEnvOverride = env
	svc.mu.Unlock()

	// 1. Astrorder is NOT installed -> must return false.
	if svc.DetectAstrorderInstalled() {
		t.Fatal("expected DetectAstrorderInstalled() == false when Astrorder is absent")
	}

	// 2. Listing agents returns 6 global + 8 domestic (14 total) and detects the 6 seeded ones.
	list := svc.ListAgentIntegrations()
	if len(list) != 14 {
		t.Fatalf("expected 14 agents (6 global + 8 domestic), got %d", len(list))
	}
	detected := map[string]bool{}
	for _, it := range list {
		if it.RegionLabel != "国际" && it.RegionLabel != "国内" {
			t.Fatalf("unexpected region label %q for %s", it.RegionLabel, it.ID)
		}
		if it.Detected {
			detected[it.ID] = true
		}
	}
	for _, want := range []string{"claude-code", "codex", "workbuddy", "qianwen-office", "trae", "qwen-code"} {
		if !detected[want] {
			t.Fatalf("expected %q detected, got %+v", want, detected)
		}
	}
	if detected["cursor"] || detected["kimi"] {
		t.Fatalf("unexpected false-positive detections: %+v", detected)
	}

	// 3. InstallAllDetectedAgents configures all 6 without clobbering existing MCP servers!
	count, failed := svc.InstallAllDetectedAgents()
	if count != 6 || len(failed) != 0 {
		t.Fatalf("InstallAllDetectedAgents: count=%d failed=%v", count, failed)
	}
	if !pathExists(filepath.Join(home, ".workbuddy", "mcp.json")) || !pathExists(filepath.Join(home, ".workbuddy", "skills", agentMCPServerKey, "SKILL.md")) {
		t.Fatal("missing WorkBuddy mcp.json or SKILL.md")
	}
	if !pathExists(filepath.Join(home, ".qoderwork", "mcp.json")) || !pathExists(filepath.Join(home, ".qoderwork", "skills", agentMCPServerKey, "SKILL.md")) {
		t.Fatal("missing 千问办公 (.qoderwork) mcp.json or SKILL.md")
	}

	// Verify Claude Code JSON kept `existing` server AND added `fancun-workdocs` + SKILL.md
	claudeRaw, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	var claudeObj map[string]any
	if err := json.Unmarshal(claudeRaw, &claudeObj); err != nil {
		t.Fatalf("invalid claude json: %v", err)
	}
	servers := claudeObj["mcpServers"].(map[string]any)
	if servers["existing"] == nil || servers[agentMCPServerKey] == nil {
		t.Fatalf("expected both existing and fancun-workdocs in claude.json: %s", string(claudeRaw))
	}
	if !pathExists(filepath.Join(home, ".claude", "skills", agentMCPServerKey, "SKILL.md")) {
		t.Fatal("missing Claude Code SKILL.md")
	}

	// Verify Codex TOML kept `model = "gpt-5"` and `[mcp_servers.other]` AND added fancun-workdocs
	codexRaw, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	codexStr := string(codexRaw)
	if !strings.Contains(codexStr, `model = "gpt-5"`) || !strings.Contains(codexStr, `[mcp_servers.other]`) || !strings.Contains(codexStr, `[mcp_servers."fancun-workdocs"]`) {
		t.Fatalf("unexpected codex config.toml:\n%s", codexStr)
	}

	// Verify Trae CN & Qwen Code
	if !pathExists(filepath.Join(appData, "Trae CN", "User", "mcp.json")) || !pathExists(filepath.Join(home, ".trae-cn", "skills", agentMCPServerKey, "SKILL.md")) {
		t.Fatal("missing Trae CN mcp.json or SKILL.md")
	}
	qwenRaw, _ := os.ReadFile(filepath.Join(home, ".qwen", "settings.json"))
	if !strings.Contains(string(qwenRaw), `"httpUrl"`) {
		t.Fatalf("expected Qwen Code httpUrl key, got: %s", string(qwenRaw))
	}

	// Verify inspection reports installed + up-to-date
	for _, it := range svc.ListAgentIntegrations() {
		if detected[it.ID] && (!it.MCPInstalled || !it.MCPUpToDate || !it.SkillInstalled) {
			t.Fatalf("expected %s installed & up-to-date, got %+v", it.ID, it)
		}
	}

	// 4. Uninstall cleanly removes only fancun-workdocs while keeping existing entries intact
	if _, err := svc.UninstallAgentIntegration("claude-code"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UninstallAgentIntegration("codex"); err != nil {
		t.Fatal(err)
	}
	claudeAfter, _ := os.ReadFile(filepath.Join(home, ".claude.json"))
	if !strings.Contains(string(claudeAfter), `"existing"`) || strings.Contains(string(claudeAfter), agentMCPServerKey) {
		t.Fatalf("unexpected claude.json after uninstall: %s", string(claudeAfter))
	}
	codexAfter, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if !strings.Contains(string(codexAfter), `[mcp_servers.other]`) || strings.Contains(string(codexAfter), agentMCPServerKey) {
		t.Fatalf("unexpected codex config.toml after uninstall:\n%s", string(codexAfter))
	}

	// 5. Once Astrorder directory appears, DetectAstrorderInstalled flips to true!
	_ = os.MkdirAll(filepath.Join(appData, "Astrorder"), 0o755)
	if !svc.DetectAstrorderInstalled() {
		t.Fatal("expected DetectAstrorderInstalled() == true after creating Astrorder dir")
	}
}

func TestExtractORTLibraryMacOSTarGzAndNuPkg(t *testing.T) {
	dir := t.TempDir()
	fakePayload := bytes.Repeat([]byte("ORTDYLIB"), 20_000) // 160 KB > 100 KB threshold

	// 1. Official GitHub macOS .tgz archive (with symlink + versioned real dylib)
	tgzPath := filepath.Join(dir, "onnxruntime-osx-arm64-1.20.1.tgz")
	var tgzBuf bytes.Buffer
	gzw := gzip.NewWriter(&tgzBuf)
	tw := tar.NewWriter(gzw)
	_ = tw.WriteHeader(&tar.Header{
		Name:     "onnxruntime-osx-arm64-1.20.1/lib/libonnxruntime.dylib",
		Typeflag: tar.TypeSymlink,
		Linkname: "libonnxruntime.1.20.1.dylib",
	})
	_ = tw.WriteHeader(&tar.Header{
		Name:     "onnxruntime-osx-arm64-1.20.1/lib/libonnxruntime.1.20.1.dylib",
		Typeflag: tar.TypeReg,
		Mode:     0o755,
		Size:     int64(len(fakePayload)),
	})
	_, _ = tw.Write(fakePayload)
	_ = tw.Close()
	_ = gzw.Close()
	_ = os.WriteFile(tgzPath, tgzBuf.Bytes(), 0o644)

	dstFromTgz := filepath.Join(dir, "from_tgz_libonnxruntime.dylib")
	if err := extractORTLibraryFromArchive(tgzPath, "https://github.com/.../onnxruntime-osx-arm64-1.20.1.tgz", dstFromTgz, "libonnxruntime.dylib", []string{"osx-arm64"}); err != nil {
		t.Fatalf("extract from tgz failed: %v", err)
	}
	gotTgz, _ := os.ReadFile(dstFromTgz)
	if !bytes.Equal(gotTgz, fakePayload) {
		t.Fatalf("extracted tgz dylib mismatch: len=%d", len(gotTgz))
	}

	// 2. NuGet .nupkg (.zip) containing both osx-x64 and osx-arm64 dylibs -> arch hint selects exact arch!
	armBytes := bytes.Repeat([]byte("ARM64LIB"), 20_000)
	x64Bytes := bytes.Repeat([]byte("X8664LIB"), 20_000)
	nupkgPath := filepath.Join(dir, "microsoft.ml.onnxruntime.1.20.1.nupkg")
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	w1, _ := zw.Create("runtimes/osx-x64/native/libonnxruntime.dylib")
	_, _ = w1.Write(x64Bytes)
	w2, _ := zw.Create("runtimes/osx-arm64/native/libonnxruntime.dylib")
	_, _ = w2.Write(armBytes)
	_ = zw.Close()
	_ = os.WriteFile(nupkgPath, zipBuf.Bytes(), 0o644)

	dstArm := filepath.Join(dir, "arm64_libonnxruntime.dylib")
	if err := extractORTLibraryFromArchive(nupkgPath, "https://api.nuget.org/.../ort.nupkg", dstArm, "libonnxruntime.dylib", []string{"osx-arm64", "osx/native"}); err != nil {
		t.Fatalf("extract arm64 from nupkg failed: %v", err)
	}
	gotArm, _ := os.ReadFile(dstArm)
	if !bytes.Equal(gotArm, armBytes) {
		t.Fatal("expected arm64 dylib selected by arch hint")
	}
}
