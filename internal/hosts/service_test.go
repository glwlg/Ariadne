package hosts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fancun/internal/contracts"
)

func TestHostsPreviewMergesEnabledProfilesAndDetectsConflicts(t *testing.T) {
	root := t.TempDir()
	hostsPath := filepath.Join(root, "hosts")
	configPath := filepath.Join(root, "hosts_profiles.json")
	if err := os.WriteFile(hostsPath, []byte("127.0.0.1 localhost\n"+legacyStartMarker+"\n1.1.1.1 old.local\n"+legacyEndMarker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithPaths(configPath, hostsPath)
	service.Upsert(Profile{ID: "alpha", Title: "Alpha", Content: "10.0.0.1 app.local\n10.0.0.2 app.local\n", Enabled: true, Type: localProfile})

	preview := service.PreviewApply()

	if !strings.Contains(preview.FinalContent, fancunStartMarker) || strings.Contains(preview.FinalContent, legacyStartMarker) {
		t.Fatalf("expected fancun marker and stripped legacy marker:\n%s", preview.FinalContent)
	}
	if len(preview.Conflicts) != 1 || preview.Conflicts[0].Host != "app.local" || preview.Conflicts[0].Family != "ipv4" {
		t.Fatalf("expected app.local ipv4 conflict, got %#v", preview.Conflicts)
	}
	if !preview.Changed || preview.AddedLines == 0 {
		t.Fatalf("expected changed preview, got %#v", preview)
	}
}

func TestHostsIPv6AndConflictCanonicalization(t *testing.T) {
	// Dual-stack (IPv4 + IPv6 for same host) MUST NOT be flagged as conflict.
	dualStack := strings.Join([]string{
		"127.0.0.1 localhost",
		"::1 localhost.",
		"0000:0000:0000:0000:0000:0000:0000:0001 LOCALHOST",
		"fe80::1%eth0 link.local",
		"::ffff:127.0.0.1 mapped.local",
	}, "\n")
	if conflicts := detectConflicts(dualStack); len(conflicts) != 0 {
		t.Fatalf("dual-stack IPv4+IPv6 or canonicalized equivalents must not conflict, got %#v", conflicts)
	}

	// Invalid IPv4 like 999.999.999.999 must be rejected by netip.ParseAddr and reported as error diagnostic.
	diags := DiagnoseContent("999.999.999.999 bad.local\nfe80::1%eth0 ok.local\n::ffff:127.0.0.1 mapped.local\n")
	if len(diags) != 1 || diags[0].Code != "invalid-ip" || diags[0].Severity != DiagnosticError || diags[0].Line != 0 {
		t.Fatalf("expected single invalid-ip diagnostic on line 0, got %#v", diags)
	}

	// Cross-profile IPv4 conflict with trailing dot and uppercase.
	peer := Profile{ID: "peer", Title: "Staging", Content: "10.0.0.9 API.LOCAL.\n::1 api.local\n"}
	crossDiags := DiagnoseProfile("10.0.0.1 api.local\n::1 api.local\n", []Profile{peer})
	if len(crossDiags) != 1 || crossDiags[0].Code != "conflict" || crossDiags[0].Line != 0 {
		t.Fatalf("expected IPv4-only cross-profile conflict on line 0, got %#v", crossDiags)
	}
	if !strings.Contains(crossDiags[0].Message, "Staging") || !strings.Contains(crossDiags[0].Message, "10.0.0.9") {
		t.Fatalf("expected conflict diagnostic to mention peer profile and IP, got %q", crossDiags[0].Message)
	}
}

func TestStripMarkerBlockHardenedAgainstSpoofedAndMissingEndMarkers(t *testing.T) {
	// 1. Profile containing forged END marker must be sanitized on build and cleanly stripped on re-apply.
	forgedProfile := Profile{
		ID:      "p1",
		Title:   "Forged",
		Content: "10.0.0.1 one.local\n" + fancunEndMarker + "\n10.0.0.2 two.local\n",
		Enabled: true,
		Type:    localProfile,
	}
	built := buildFinalHosts("127.0.0.1 localhost\n", []Profile{forgedProfile})
	if strings.Count(built, fancunEndMarker) != 1 {
		t.Fatalf("forged end marker inside profile must be neutralized, got:\n%s", built)
	}
	if stripped := stripManagedBlocks(built); stripped != "127.0.0.1 localhost" {
		t.Fatalf("expected clean base after stripping built block, got %q", stripped)
	}

	// 2. Existing hosts file with manually corrupted/spoofed inner END marker.
	corruptedInnerEnd := "127.0.0.1 localhost\n\n" +
		fancunStartMarker + "\n10.0.0.1 a.local\n" + fancunEndMarker + "\n10.0.0.2 b.local\n" + fancunEndMarker + "\n\n# tail comment\n"
	if stripped := stripManagedBlocks(corruptedInnerEnd); stripped != "127.0.0.1 localhost\n\n# tail comment" {
		t.Fatalf("spoofed inner end marker leaked lines: %q", stripped)
	}

	// 3. Existing hosts file with missing END marker (truncated block) must not duplicate blocks forever.
	missingEnd := "127.0.0.1 localhost\n\n" + fancunStartMarker + "\n10.0.0.1 orphan.local\n"
	if stripped := stripManagedBlocks(missingEnd); stripped != "127.0.0.1 localhost" {
		t.Fatalf("missing end marker should strip to EOF, got %q", stripped)
	}

	// 4. Two independent managed blocks with user content between them must keep user content.
	twoBlocks := "127.0.0.1 localhost\n" +
		fancunStartMarker + "\n10.0.0.1 a.local\n" + fancunEndMarker + "\n" +
		"192.168.1.1 router.local\n" +
		fancunStartMarker + "\n10.0.0.2 b.local\n" + fancunEndMarker + "\n"
	if stripped := stripManagedBlocks(twoBlocks); stripped != "127.0.0.1 localhost\n\n192.168.1.1 router.local" {
		t.Fatalf("expected user line between blocks to be preserved, got %q", stripped)
	}
}

func TestHostsProfilesPersistAndSystemProfileIsNotRemoved(t *testing.T) {
	root := t.TempDir()
	hostsPath := filepath.Join(root, "hosts")
	configPath := filepath.Join(root, "hosts_profiles.json")
	if err := os.WriteFile(hostsPath, []byte("127.0.0.1 localhost\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithPaths(configPath, hostsPath)
	service.Upsert(Profile{ID: "dev", Title: "Dev", Content: "127.0.0.1 dev.local", Enabled: true, Type: localProfile})
	service.Remove(systemProfileID)

	reloaded := NewServiceWithPaths(configPath, hostsPath)
	status := reloaded.Status()
	if status.Count != 2 || status.EnabledCount != 1 {
		t.Fatalf("expected system + one enabled profile, got %#v", status)
	}
	if status.Profiles[0].ID != systemProfileID {
		t.Fatalf("expected system profile first, got %#v", status.Profiles)
	}
}

func TestHostsRemoteFetchUpdatesProfileAndRejectsOversizedFiles(t *testing.T) {
	root := t.TempDir()
	hostsPath := filepath.Join(root, "hosts")
	configPath := filepath.Join(root, "hosts_profiles.json")
	if err := os.WriteFile(hostsPath, []byte("127.0.0.1 localhost\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/huge" {
			// Stream > 2MB without Content-Length to test LimitReader rejection as well.
			flusher, _ := w.(http.Flusher)
			chunk := []byte(strings.Repeat("127.0.0.1 a.local\n", 1024))
			for written := 0; written <= maxRemoteHostsBytes+len(chunk); written += len(chunk) {
				_, _ = w.Write(chunk)
				if flusher != nil {
					flusher.Flush()
				}
			}
			return
		}
		_, _ = w.Write([]byte("10.1.2.3 remote.local\n"))
	}))
	defer server.Close()

	service := NewServiceWithPaths(configPath, hostsPath)
	service.Upsert(Profile{ID: "remote", Title: "Remote", Type: remoteProfile, URL: server.URL})
	status := service.FetchRemote("remote")

	if status.LastRemoteError != "" {
		t.Fatalf("remote fetch failed: %s", status.LastRemoteError)
	}
	found := false
	for _, profile := range status.Profiles {
		if profile.ID == "remote" && strings.Contains(profile.Content, "remote.local") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected remote content in status: %#v", status.Profiles)
	}

	// Oversized (>2MB) must report an explicit error instead of silently truncating.
	service.Upsert(Profile{ID: "huge", Title: "Huge", Type: remoteProfile, URL: server.URL + "/huge"})
	hugeStatus := service.FetchRemote("huge")
	if hugeStatus.LastRemoteError == "" || !strings.Contains(hugeStatus.LastRemoteError, "2 MB") {
		t.Fatalf("expected explicit 2 MB size limit error, got %q", hugeStatus.LastRemoteError)
	}
}

func TestHostsApplyRequiresConfirmationBeforeWrite(t *testing.T) {
	root := t.TempDir()
	hostsPath := filepath.Join(root, "hosts")
	configPath := filepath.Join(root, "hosts_profiles.json")
	original := "127.0.0.1 localhost\n"
	if err := os.WriteFile(hostsPath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithPaths(configPath, hostsPath)
	service.Upsert(Profile{ID: "dev", Title: "Dev", Content: "127.0.0.1 dev.local", Enabled: true, Type: localProfile})

	result := service.ApplyEnabledProfiles(false)
	raw, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !result.RequiresConfirm || result.OK {
		t.Fatalf("expected confirmation requirement, got %#v", result)
	}
	if string(raw) != original {
		t.Fatalf("hosts file should not change before confirmation: %q", string(raw))
	}
}

func TestHostsTriggerActionSurface(t *testing.T) {
	result := contracts.SearchResult{
		ID:       "hosts-window",
		Type:     contracts.ResultCommand,
		Title:    "打开 Hosts 管理",
		Subtitle: "Hosts 管理",
		Icon:     "command",
		Preview:  contracts.PreviewDescriptor{Kind: contracts.PreviewText, Title: "Hosts"},
		Actions:  []contracts.PreviewAction{contracts.PluginAction("open_tool", "打开 Hosts 管理", "open_hosts")},
	}
	if err := contracts.ValidateActionSurface(result); err != nil {
		t.Fatalf("invalid action surface: %v", err)
	}
}

func TestHostsUpsertRejectsEmptyTitleWithExplicitError(t *testing.T) {
	root := t.TempDir()
	hostsPath := filepath.Join(root, "hosts")
	configPath := filepath.Join(root, "hosts_profiles.json")
	if err := os.WriteFile(hostsPath, []byte("127.0.0.1 localhost\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithPaths(configPath, hostsPath)

	status := service.Upsert(Profile{Title: "   ", Content: "127.0.0.1 empty.local"})
	if status.LastSaveError == "" {
		t.Fatal("expected explicit LastSaveError for empty title on new profile")
	}
	if status.Count != 1 {
		t.Fatalf("empty title profile must not be saved, got count=%d", status.Count)
	}

	status = service.Upsert(Profile{ID: "dev", Title: "Dev", Content: "127.0.0.1 dev.local"})
	if status.LastSaveError != "" || status.Count != 2 {
		t.Fatalf("valid upsert failed: %#v", status)
	}

	status = service.Upsert(Profile{ID: "dev", Title: "   ", Content: "127.0.0.1 wiped.local"})
	if status.LastSaveError == "" {
		t.Fatal("expected explicit LastSaveError when clearing title on existing profile")
	}
	reloaded := NewServiceWithPaths(configPath, hostsPath)
	for _, profile := range reloaded.List() {
		if profile.ID == "dev" && (profile.Title != "Dev" || profile.Content != "127.0.0.1 dev.local") {
			t.Fatalf("existing profile was overwritten despite empty title: %#v", profile)
		}
	}
}

func TestHostsApplyCreatesBackupListBackupsRollbackToBackupAndFlushesDNS(t *testing.T) {
	root := t.TempDir()
	hostsPath := filepath.Join(root, "hosts")
	configPath := filepath.Join(root, "hosts_profiles.json")
	original := "127.0.0.1 localhost\n# keep comment\n"
	if err := os.WriteFile(hostsPath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	var flushCount atomic.Int32
	service := NewServiceWithPaths(configPath, hostsPath)
	service.flushDNS = func() error {
		flushCount.Add(1)
		return nil
	}
	if status := service.Status(); status.CanRollback || status.LastBackupAt != "" || status.BackupCount != 0 {
		t.Fatalf("expected no rollback available before apply, got %#v", status)
	}
	if emptyRollback := service.RollbackHosts(); emptyRollback.OK || emptyRollback.LastApplyError == "" {
		t.Fatalf("rollback without backup should fail explicitly, got %#v", emptyRollback)
	}

	// Apply #1
	service.Upsert(Profile{ID: "dev", Title: "Dev", Content: "127.0.0.1 dev.local", Enabled: true, Type: localProfile})
	applied1 := service.ApplyEnabledProfiles(true)
	if !applied1.OK || !applied1.DNSFlushed {
		t.Fatalf("expected apply #1 to succeed and flush DNS: %#v", applied1)
	}
	// Apply #2 with updated content
	service.Upsert(Profile{ID: "dev", Title: "Dev", Content: "127.0.0.1 dev2.local", Enabled: true, Type: localProfile})
	applied2 := service.ApplyEnabledProfiles(true)
	if !applied2.OK {
		t.Fatalf("expected apply #2 to succeed: %#v", applied2)
	}

	reloaded := NewServiceWithPaths(configPath, hostsPath)
	reloaded.flushDNS = func() error {
		flushCount.Add(1)
		return nil
	}
	status := reloaded.Status()
	if !status.CanRollback || status.LastBackupAt == "" || status.BackupCount != 2 {
		t.Fatalf("expected 2 persisted backups after two applies, got %#v", status)
	}
	if _, err := time.Parse(time.RFC3339, status.LastBackupAt); err != nil {
		t.Fatalf("expected RFC3339 LastBackupAt, got %q: %v", status.LastBackupAt, err)
	}

	backups := reloaded.ListBackups()
	if len(backups) != 2 {
		t.Fatalf("expected 2 backups from ListBackups, got %d", len(backups))
	}
	// Newest backup (backups[0]) has dev.local, oldest backup (backups[1]) has original.
	if !strings.Contains(backups[0].Content, "dev.local") || backups[1].Content != original {
		t.Fatalf("unexpected backup ordering/contents: %#v", backups)
	}

	// Rollback specifically to the oldest backup by ID!
	rolledBack := reloaded.RollbackToBackup(backups[1].ID)
	if !rolledBack.OK || !rolledBack.DNSFlushed || rolledBack.Preview.FinalContent != original {
		t.Fatalf("rollback to oldest backup failed: %#v", rolledBack)
	}
	restoredRaw, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(restoredRaw) != original {
		t.Fatalf("hosts file mismatch after rollback: got %q want %q", string(restoredRaw), original)
	}
	if flushCount.Load() != 3 {
		t.Fatalf("expected 3 DNS flushes (2 applies + 1 rollback), got %d", flushCount.Load())
	}
	if missing := reloaded.RollbackToBackup(99999); missing.OK || missing.LastApplyError == "" {
		t.Fatalf("expected explicit error for unknown backup ID, got %#v", missing)
	}
}

func TestHostsFailedApplyDoesNotLeaveFalseRollbackBackup(t *testing.T) {
	root := t.TempDir()
	hostsPath := filepath.Join(root, "hosts")
	configPath := filepath.Join(root, "hosts_profiles.json")
	original := "127.0.0.1 localhost\n"
	if err := os.WriteFile(hostsPath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithPaths(configPath, hostsPath)
	service.Upsert(Profile{ID: "dev", Title: "Dev", Content: "127.0.0.1 dev.local", Enabled: true, Type: localProfile})
	service.writeHosts = func(string, string) error {
		return errors.New("用户取消了管理员授权")
	}

	res := service.ApplyEnabledProfiles(true)
	if res.OK || res.LastApplyError == "" {
		t.Fatalf("expected failed apply result, got %#v", res)
	}
	if status := service.Status(); status.CanRollback || status.LastBackupAt != "" {
		t.Fatalf("cancelled/failed apply must not advertise rollback backup: %#v", status)
	}
}

func TestHostsElevatedWriteUsesSelfBinaryWithSHA256AndNoTempPS1(t *testing.T) {
	tmpRoot := filepath.Join(t.TempDir(), "O'Brien & Co")
	if err := os.MkdirAll(tmpRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmpRoot)
	t.Setenv("TEMP", tmpRoot)
	t.Setenv("TMP", tmpRoot)

	origRunas := runasWaitHiddenFn
	origExe := executablePathFn
	t.Cleanup(func() {
		runasWaitHiddenFn = origRunas
		executablePathFn = origExe
	})
	executablePathFn = func() (string, error) { return "/opt/fancun/fancun", nil }

	var gotFile string
	var gotArgs []string
	targetHosts := filepath.Join(tmpRoot, "hosts")
	if err := os.WriteFile(targetHosts, []byte("127.0.0.1 old.local\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	origInfo, err := os.Stat(targetHosts)
	if err != nil {
		t.Fatal(err)
	}

	runasWaitHiddenFn = func(file string, args []string) error {
		gotFile = file
		gotArgs = append([]string{}, args...)
		if len(args) == 0 || args[0] != "--apply-hosts" {
			return errors.New("missing --apply-hosts flag")
		}
		// Execute the real elevated CLI entrypoint in-process to verify end-to-end SHA-256 & write!
		return RunElevatedApplyCLI(args[1:])
	}

	wantContent := "127.0.0.1 localhost\n10.0.0.1 app.local\n"
	if err := writeHostsContentElevated(targetHosts, wantContent); err != nil {
		t.Fatalf("writeHostsContentElevated failed: %v", err)
	}
	if gotFile != "/opt/fancun/fancun" {
		t.Fatalf("expected self binary, got %q", gotFile)
	}
	joined := strings.Join(gotArgs, "|")
	if strings.Contains(strings.ToLower(joined), "powershell") || strings.Contains(strings.ToLower(joined), ".ps1") {
		t.Fatalf("must never invoke PowerShell or temp .ps1 script: %#v", gotArgs)
	}
	// Verify written hosts content and preserved permissions.
	written, err := os.ReadFile(targetHosts)
	if err != nil {
		t.Fatal(err)
	}
	if string(written) != wantContent {
		t.Fatalf("unexpected written hosts content: got %q want %q", string(written), wantContent)
	}
	afterInfo, err := os.Stat(targetHosts)
	if err != nil {
		t.Fatal(err)
	}
	if afterInfo.Mode().Perm() != origInfo.Mode().Perm() {
		t.Fatalf("expected preserved file mode %v, got %v", origInfo.Mode().Perm(), afterInfo.Mode().Perm())
	}
	// Ensure no temp files leaked in tmpRoot (only our targetHosts file should remain).
	entries, err := os.ReadDir(tmpRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "hosts" {
		t.Fatalf("expected zero leaked temp files, got %v", entries)
	}
}

func TestRunElevatedApplyRejectsTamperedPayloadSHA256(t *testing.T) {
	dir := t.TempDir()
	payload := filepath.Join(dir, "payload.tmp")
	target := filepath.Join(dir, "hosts")
	original := "127.0.0.1 localhost\n"
	if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(payload, []byte("127.0.0.1 legitimate.local\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("127.0.0.1 legitimate.local\n"))
	sumHex := hex.EncodeToString(sum[:])

	// Simulate TOCTOU attacker tampering with payload before elevated process runs.
	if err := os.WriteFile(payload, []byte("1.2.3.4 evil.bank.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	err := RunElevatedApply(payload, sumHex, target)
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}
	after, _ := os.ReadFile(target)
	if string(after) != original {
		t.Fatalf("target hosts was modified despite SHA-256 mismatch: %q", string(after))
	}
}

func TestEnsureWindowsCRLF(t *testing.T) {
	got := ensureWindowsCRLF("127.0.0.1 localhost\n10.0.0.1 dev.local\r\n")
	want := "127.0.0.1 localhost\r\n10.0.0.1 dev.local\r\n"
	if got != want {
		t.Fatalf("unexpected CRLF normalization: got %q want %q", got, want)
	}
}
