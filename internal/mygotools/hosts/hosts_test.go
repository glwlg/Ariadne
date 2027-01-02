package hostsui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	hostsservice "fancun/internal/hosts"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/syntax"
)

func newTestHostsService(t *testing.T) (*hostsservice.Service, string) {
	t.Helper()
	t.Setenv("OS", "test")
	dir := t.TempDir()
	hostsFile := filepath.Join(dir, "hosts")
	if err := os.WriteFile(hostsFile, []byte("127.0.0.1 localhost\n"), 0o644); err != nil {
		t.Fatalf("write temp hosts: %v", err)
	}
	configFile := filepath.Join(dir, "hosts_profiles.json")
	svc := hostsservice.NewServiceWithPaths(configFile, hostsFile)
	return svc, hostsFile
}

func TestHostsSyntaxTokenizerCoversIPHostCommentAndMarkers(t *testing.T) {
	tok := hostsLanguage().Tokenizer
	cases := []struct {
		line string
		want syntax.TokenKind
	}{
		{markerFancunStart, syntax.TokenMeta},
		{"# --- Profile: Dev ---", syntax.TokenMeta},
		{"# plain comment", syntax.TokenComment},
		{"127.0.0.1 localhost # inline", syntax.TokenNumber},
		{"fe80::1%eth0 link.local", syntax.TokenNumber},
		{"999.999.999.999 bad.local", syntax.TokenInvalid},
	}
	for _, tc := range cases {
		toks, state := tok.Tokenize(tc.line, 0, nil)
		if state != 0 || len(toks) == 0 {
			t.Fatalf("unexpected tokenize output for %q: toks=%+v state=%d", tc.line, toks, state)
		}
		if toks[0].Kind != tc.want {
			t.Fatalf("line %q first token kind=%v want=%v", tc.line, toks[0].Kind, tc.want)
		}
		if toks[len(toks)-1].End != len(tc.line) {
			t.Fatalf("line %q did not tokenize to full length: lastEnd=%d len=%d", tc.line, toks[len(toks)-1].End, len(tc.line))
		}
	}
}

func TestNewViewContractAndCleanup(t *testing.T) {
	ui.TakeTurn(t)
	svc, _ := newTestHostsService(t)
	content, bindWindow, refresh, cleanup := NewView(Deps{
		Hosts:    svc,
		CopyText: func(string) bool { return true },
	})
	if content == nil {
		t.Fatal("expected non-nil mygo.Content")
	}
	if bindWindow == nil || refresh == nil || cleanup == nil {
		t.Fatal("expected non-nil bindWindow, refresh, and cleanup callbacks")
	}
	bindWindow(nil)
	refresh()
	cleanup()
}

func TestHostsCreateEditDiagnosticsPreviewApplyRollbackAndDelete(t *testing.T) {
	ui.TakeTurn(t)
	svc, hostsFile := newTestHostsService(t)
	var copied string
	ctrl := newController(Deps{
		Hosts: svc,
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	})
	defer ctrl.cleanup()

	// Create a new profile and edit it with an invalid IP to verify live diagnostics.
	ctrl.createProfile()
	ctrl.setDraftTitle("Dev Local")
	ctrl.setDraftContent("999.999.999.999 bad.local\n127.0.0.1 dev.fancun.local\n")
	if len(ctrl.edState.Diagnostics()) == 0 || ctrl.diagSig.Peek().Errors != 1 {
		t.Fatalf("expected live invalid-ip diagnostic, got diags=%+v summary=%+v", ctrl.edState.Diagnostics(), ctrl.diagSig.Peek())
	}

	// Fix content and verify diagnostics clear.
	ctrl.setDraftContent("127.0.0.1 dev.fancun.local\n::1 dev.fancun.local\n")
	if len(ctrl.edState.Diagnostics()) != 0 || ctrl.diagSig.Peek().Errors != 0 {
		t.Fatalf("expected zero diagnostics for valid dual-stack hosts, got %+v", ctrl.edState.Diagnostics())
	}

	ctrl.handleEnabledToggled(true)
	if !ctrl.saveDraft() {
		t.Fatal("expected saveDraft to succeed")
	}

	filtered := filterProfiles(svc.List(), "dev.fancun")
	if len(filtered) != 1 || filtered[0].Title != "Dev Local" {
		t.Fatalf("expected filterProfiles to match Dev Local, got %#v", filtered)
	}

	// Preview apply and verify DiffView buffers + layout toggle.
	if !ctrl.previewApply() {
		t.Fatal("expected previewApply to succeed")
	}
	if !ctrl.showPreviewSig.Peek() {
		t.Fatal("expected preview panel to be visible")
	}
	if !strings.Contains(ctrl.previewNewBuf.String(), "dev.fancun.local") {
		t.Fatalf("expected preview diff buffer to contain dev.fancun.local, got %q", ctrl.previewNewBuf.String())
	}
	ctrl.setDiffLayoutUI(editor.DiffUnified)
	if ctrl.previewDiff.Layout != editor.DiffUnified {
		t.Fatalf("expected DiffUnified layout, got %v", ctrl.previewDiff.Layout)
	}
	ctrl.copyPreview()
	if !strings.Contains(copied, "dev.fancun.local") {
		t.Fatalf("expected copied preview to contain dev.fancun.local, got %q", copied)
	}

	// 2-step confirmation for ApplyEnabledProfiles
	ctrl.applyHosts()
	if !ctrl.applyArmedSig.Peek() {
		t.Fatal("expected first applyHosts click to arm 2-step confirmation")
	}

	// Execute confirmed apply synchronously for deterministic testing
	ctrl.disarmApplyUI()
	ctrl.applyConfirmedSync()

	written, err := os.ReadFile(hostsFile)
	if err != nil {
		t.Fatalf("read applied hosts: %v", err)
	}
	if !strings.Contains(string(written), "dev.fancun.local") {
		t.Fatalf("expected applied hosts file to contain dev.fancun.local, got:\n%s", string(written))
	}
	if !ctrl.statusSig.Peek().CanRollback || len(ctrl.backupsSig.Peek()) != 1 {
		t.Fatalf("expected rollback backup after apply, got status=%+v backups=%d", ctrl.statusSig.Peek(), len(ctrl.backupsSig.Peek()))
	}

	// Open backup history & restore specific backup ID
	ctrl.openBackupHistory()
	if !ctrl.showBackupsSig.Peek() || ctrl.selectedBackupIDSig.Peek() <= 0 {
		t.Fatalf("expected backup history dialog with selected backup, got open=%v id=%d", ctrl.showBackupsSig.Peek(), ctrl.selectedBackupIDSig.Peek())
	}
	ctrl.rollbackToBackupSync(ctrl.selectedBackupIDSig.Peek())
	rolledBack, err := os.ReadFile(hostsFile)
	if err != nil {
		t.Fatalf("read rolled back hosts: %v", err)
	}
	if strings.Contains(string(rolledBack), "dev.fancun.local") {
		t.Fatalf("expected rollback to remove dev.fancun.local, got:\n%s", string(rolledBack))
	}

	// 2-step delete
	idBefore := ctrl.currentSelectedID()
	ctrl.deleteSelected()
	if ctrl.deleteArmedIDSig.Peek() != idBefore {
		t.Fatalf("expected first delete click to arm delete for %q, got %q", idBefore, ctrl.deleteArmedIDSig.Peek())
	}
	ctrl.deleteSelected()
	for _, p := range svc.List() {
		if p.ID == idBefore {
			t.Fatalf("expected profile %q to be deleted", idBefore)
		}
	}
}

func TestHostsHeadlessRenderUnsavedWarningAndZeroLeaks(t *testing.T) {
	ui.TakeTurn(t)
	svc, _ := newTestHostsService(t)
	ctrl := newController(Deps{
		Hosts:    svc,
		CopyText: func(string) bool { return true },
	})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1120, 740)
	t.Cleanup(tt.Close)
	tt.Frame()

	if !tt.HasText("Hosts 管理中心") {
		t.Fatalf("expected header title, got texts: %q", tt.Texts())
	}
	if !tt.HasText("新建配置") || !tt.HasText("预览差异") || !tt.HasText("应用到系统 Hosts") || !tt.HasText("备份历史") {
		t.Fatalf("expected header/sidebar action buttons, got texts: %q", tt.Texts())
	}

	// Click 新建配置 via headless tester
	if err := tt.Click("新建配置"); err != nil {
		t.Fatalf("click 新建配置: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已新建 Hosts 配置") {
		t.Fatalf("expected toast after creating profile, got texts: %q", tt.Texts())
	}

	// Edit draft without saving, then attempt to switch to 系统 Hosts -> should trigger unsaved edits warning dialog!
	ctrl.setDraftContent("10.0.0.8 unsaved.local\n")
	tt.Frame()
	if !tt.HasText("未保存") {
		t.Fatalf("expected 未保存 badge for dirty draft, got texts: %q", tt.Texts())
	}
	if err := tt.Click("系统 Hosts"); err != nil {
		t.Fatalf("click 系统 Hosts: %v", err)
	}
	tt.Frame()
	if !tt.HasText("存在未保存的修改") || !tt.HasText("放弃修改并切换") {
		t.Fatalf("expected unsaved edits confirmation dialog, got texts: %q", tt.Texts())
	}
	// Cancel switch so we stay on the newly created profile
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()

	// Click 预览差异 -> DiffView panel appears with Split/Unified toggles
	if err := tt.Click("预览差异"); err != nil {
		t.Fatalf("click 预览差异: %v", err)
	}
	tt.Frame()
	if !tt.HasText("生效预览 / 差异对比") || !tt.HasText("分栏对比") || !tt.HasText("统一视图") {
		t.Fatalf("expected preview DiffView panel, got texts: %q", tt.Texts())
	}

	// Click 应用到系统 Hosts to arm 2-step admin confirmation
	if err := tt.Click("应用到系统 Hosts"); err != nil {
		t.Fatalf("click 应用到系统 Hosts: %v", err)
	}
	tt.Frame()
	if !tt.HasText("确认写入系统 Hosts") {
		t.Fatalf("expected armed apply confirmation button, got texts: %q", tt.Texts())
	}

	// Click 删除 to arm 2-step delete confirmation
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除: %v", err)
	}
	tt.Frame()
	if !tt.HasText("确认删除") {
		t.Fatalf("expected armed delete button, got texts: %q", tt.Texts())
	}

	if issues := tt.Untracked(); len(issues) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", issues)
	}
	if issues := tt.OwnedWrites(); len(issues) > 0 {
		t.Fatalf("unexpected owned signal writes: %v", issues)
	}
	if issues := tt.DisposedMemos(); len(issues) > 0 {
		t.Fatalf("unexpected disposed memos: %v", issues)
	}
}
