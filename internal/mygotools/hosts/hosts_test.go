package hostsui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	hostsservice "fancun/internal/hosts"

	"github.com/egoist/mygo/ui"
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
	svc := hostsservice.NewServiceWithPaths(configFile, hostsFile, "")
	return svc, hostsFile
}

func TestNewViewContractAndCleanup(t *testing.T) {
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

func TestHostsCreateEditPreviewApplyRollbackAndDelete(t *testing.T) {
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

	// Create a new profile and edit it
	ctrl.createProfile()
	ctrl.setDraftTitle("Dev Local")
	ctrl.setDraftContent("127.0.0.1 dev.fancun.local\n")
	ctrl.handleEnabledToggled(true)
	if !ctrl.saveDraft() {
		t.Fatal("expected saveDraft to succeed")
	}

	// Verify profile filter helper
	filtered := filterProfiles(svc.List(), "dev.fancun")
	if len(filtered) != 1 || filtered[0].Title != "Dev Local" {
		t.Fatalf("expected filterProfiles to match Dev Local, got %#v", filtered)
	}

	// Preview apply
	if !ctrl.previewApply() {
		t.Fatal("expected previewApply to succeed")
	}
	ctrl.mu.Lock()
	showPrev := ctrl.showPreview
	prevDetail := ctrl.previewDetail
	ctrl.mu.Unlock()
	if !showPrev {
		t.Fatal("expected preview panel to be visible")
	}
	if !strings.Contains(prevDetail, "dev.fancun.local") {
		t.Fatalf("expected preview detail to mention dev.fancun.local, got %q", prevDetail)
	}
	ctrl.copyPreview()
	if !strings.Contains(copied, "dev.fancun.local") {
		t.Fatalf("expected copied preview to contain dev.fancun.local, got %q", copied)
	}

	// 2-step confirmation for ApplyEnabledProfiles
	ctrl.applyHosts()
	ctrl.mu.Lock()
	armed := ctrl.applyArmed
	ctrl.mu.Unlock()
	if !armed {
		t.Fatal("expected first applyHosts click to arm 2-step confirmation")
	}

	// Execute confirmed apply synchronously for deterministic testing
	ctrl.disarmApply()
	ctrl.applyConfirmedSync()

	written, err := os.ReadFile(hostsFile)
	if err != nil {
		t.Fatalf("read applied hosts: %v", err)
	}
	if !strings.Contains(string(written), "dev.fancun.local") {
		t.Fatalf("expected applied hosts file to contain dev.fancun.local, got:\n%s", string(written))
	}

	ctrl.mu.Lock()
	canRollback := ctrl.status.CanRollback
	ctrl.mu.Unlock()
	if !canRollback {
		t.Fatal("expected CanRollback to be true after apply")
	}

	// Rollback hosts
	ctrl.rollbackConfirmedSync()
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
	ctrl.mu.Lock()
	armedDel := ctrl.deleteArmedID
	ctrl.mu.Unlock()
	if armedDel != idBefore {
		t.Fatalf("expected first delete click to arm delete for %q, got %q", idBefore, armedDel)
	}
	ctrl.deleteSelected()
	for _, p := range svc.List() {
		if p.ID == idBefore {
			t.Fatalf("expected profile %q to be deleted", idBefore)
		}
	}
}

func TestHostsHeadlessRenderAndInteractions(t *testing.T) {
	svc, _ := newTestHostsService(t)
	ctrl := newController(Deps{
		Hosts:    svc,
		CopyText: func(string) bool { return true },
	})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1040, 720)
	if !tt.HasText("Hosts 管理中心") {
		t.Fatalf("expected header title, got texts: %q", tt.Texts())
	}
	if !tt.HasText("新建配置") || !tt.HasText("预览差异") || !tt.HasText("应用到系统 Hosts") {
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

	// Click 预览差异 via headless tester
	if err := tt.Click("预览差异"); err != nil {
		t.Fatalf("click 预览差异: %v", err)
	}
	tt.Frame()
	if !tt.HasText("生效预览 / 差异对比") {
		t.Fatalf("expected preview panel after clicking 预览差异, got texts: %q", tt.Texts())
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
}
