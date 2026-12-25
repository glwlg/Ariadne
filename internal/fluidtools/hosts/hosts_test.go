package hosts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	hostsservice "fancun/internal/hosts"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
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

func TestNewContentAndTreeMount(t *testing.T) {
	svc, _ := newTestHostsService(t)
	var copied string
	content, refresh := NewContent(Deps{
		Hosts: svc,
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	})
	if content == nil {
		t.Fatal("expected non-nil application.Content")
	}
	if refresh == nil {
		t.Fatal("expected non-nil refresh callback")
	}
	refresh()

	ctrl := newController(Deps{
		Hosts: svc,
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	})
	ui := fluidui.NewUI()
	if err := ui.AddTree(ctrl.buildTree()); err != nil {
		t.Fatalf("expected FluidUI tree to mount cleanly, got: %v", err)
	}
	_ = copied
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
	defer ctrl.clearArmedFlags()

	// Create a new profile and edit it
	ctrl.createProfile()
	ctrl.titleProp.Set("Dev Local")
	ctrl.contentProp.Set("127.0.0.1 dev.fancun.local\n")
	ctrl.enabledProp.Set(true)
	if !ctrl.saveDraft() {
		t.Fatalf("expected saveDraft to succeed, banner=%q", ctrl.bannerTextProp.Get())
	}

	// Remote URL toggles fetch button visibility
	ctrl.urlProp.Set("https://example.com/hosts.txt")
	if !ctrl.showFetchBtnProp.Get() {
		t.Fatal("expected fetch button to become visible when remote URL is set")
	}
	ctrl.urlProp.Set("")
	if ctrl.showFetchBtnProp.Get() {
		t.Fatal("expected fetch button to hide when remote URL is cleared")
	}
	if !ctrl.saveDraft() {
		t.Fatalf("expected second saveDraft to succeed, banner=%q", ctrl.bannerTextProp.Get())
	}

	// Preview apply
	if !ctrl.previewApply() {
		t.Fatalf("expected previewApply to succeed")
	}
	if !ctrl.showPreviewProp.Get() {
		t.Fatal("expected preview panel to be visible")
	}
	if !strings.Contains(ctrl.previewDetailProp.Get(), "dev.fancun.local") {
		t.Fatalf("expected preview detail to mention dev.fancun.local, got %q", ctrl.previewDetailProp.Get())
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
	if ctrl.applyBtnLabelProp.Get() != "确认写入系统 Hosts" {
		t.Fatalf("unexpected armed apply button label: %q", ctrl.applyBtnLabelProp.Get())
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
	if !ctrl.rollbackBtnEnabledProp.Get() {
		t.Fatal("expected rollback button to be enabled after apply")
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
	if ctrl.deleteBtnLabelProp.Get() != "确认删除" {
		t.Fatalf("expected first delete click to arm delete, got %q", ctrl.deleteBtnLabelProp.Get())
	}
	ctrl.deleteSelected()
	for _, p := range svc.List() {
		if p.ID == idBefore {
			t.Fatalf("expected profile %q to be deleted", idBefore)
		}
	}
}
