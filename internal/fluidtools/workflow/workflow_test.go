package workflow

import (
	"path/filepath"
	"strings"
	"testing"

	"fancun/internal/contracts"
	"fancun/internal/workflows"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

type stubExecutor struct{}

func (stubExecutor) Execute(keyword string, query string) []contracts.SearchResult {
	switch keyword {
	case "echo":
		return []contracts.SearchResult{
			{
				ID:     "echo-1",
				Title:  "Echo",
				Detail: "ECHO:" + query,
				Actions: []contracts.PreviewAction{
					contracts.CopyAction("copy", "复制", "ECHO:"+query, ""),
				},
			},
		}
	case "sys":
		return []contracts.SearchResult{
			{
				ID:     "sys-1",
				Title:  "System",
				Detail: "SYS:" + query,
				Actions: []contracts.PreviewAction{
					contracts.CopyAction("copy", "复制", "SYS:"+query, ""),
				},
			},
		}
	default:
		return nil
	}
}

func newTestWorkflowService(t *testing.T) *workflows.Service {
	t.Helper()
	dir := t.TempDir()
	return workflows.NewServiceWithPaths(filepath.Join(dir, "workflows.json"), "", stubExecutor{})
}

func TestNewContentAndTreeMount(t *testing.T) {
	svc := newTestWorkflowService(t)
	content, refresh := NewContent(Deps{
		Workflows:     svc,
		ReadClipboard: func() string { return "clip-val" },
		CopyText:      func(string) bool { return true },
	})
	if content == nil {
		t.Fatal("expected non-nil application.Content")
	}
	if refresh == nil {
		t.Fatal("expected non-nil refresh callback")
	}
	refresh()

	ctrl := newController(Deps{
		Workflows:     svc,
		ReadClipboard: func() string { return "clip-val" },
		CopyText:      func(string) bool { return true },
	})
	ui := fluidui.NewUI()
	if err := ui.AddTree(ctrl.buildTree()); err != nil {
		t.Fatalf("expected FluidUI tree to mount cleanly, got: %v", err)
	}
}

func TestStepsFormatAndParseRoundTrip(t *testing.T) {
	orig := []workflows.Step{
		{Command: "hash {clipboard}", Pick: "MD5"},
		{Command: "timestamp now"},
	}
	formatted := formatSteps(orig)
	parsed := parseSteps(formatted)
	if len(parsed) != 2 {
		t.Fatalf("expected 2 steps, got %d", len(parsed))
	}
	if parsed[0].Command != "hash {clipboard}" || parsed[0].Pick != "MD5" {
		t.Fatalf("unexpected step 0: %#v", parsed[0])
	}
	if parsed[1].Command != "timestamp now" || parsed[1].Pick != "" {
		t.Fatalf("unexpected step 1: %#v", parsed[1])
	}
}

func TestWorkflowCRUDRunnerRiskConfirmAndJSON(t *testing.T) {
	svc := newTestWorkflowService(t)
	var copied string
	ctrl := newController(Deps{
		Workflows:     svc,
		ReadClipboard: func() string { return "from-clip" },
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	})
	defer ctrl.clearArmedFlags()

	// Create and save normal workflow
	ctrl.createWorkflow()
	ctrl.nameProp.Set("测试回显")
	ctrl.keywordProp.Set("test-echo")
	ctrl.descProp.Set("回显输入")
	ctrl.stepsTextProp.Set("echo {input} | Echo")
	if !ctrl.saveDraft() {
		t.Fatalf("expected saveDraft to succeed, banner=%q", ctrl.bannerTextProp.Get())
	}

	// Run workflow & copy output
	ctrl.runInputProp.Set("hello")
	res := ctrl.runSelected()
	if !res.OK || res.Output != "ECHO:hello" {
		t.Fatalf("expected ECHO:hello, got %#v", res)
	}
	ctrl.copyRunOutput()
	if copied != "ECHO:hello" {
		t.Fatalf("expected copied output ECHO:hello, got %q", copied)
	}

	// High-risk workflow requires 2-step confirmation
	ctrl.stepsTextProp.Set("sys lock | System")
	if !ctrl.saveDraft() {
		t.Fatalf("expected high-risk workflow saveDraft to succeed")
	}
	first := ctrl.runSelected()
	if !first.RequiresConfirmation {
		t.Fatalf("expected RequiresConfirmation on first run, got %#v", first)
	}
	if ctrl.runBtnLabelProp.Get() != "确认运行" {
		t.Fatalf("expected armed button label '确认运行', got %q", ctrl.runBtnLabelProp.Get())
	}
	second := ctrl.runSelected()
	if !second.OK || second.Output != "SYS:lock" {
		t.Fatalf("expected confirmed run to succeed with SYS:lock, got %#v", second)
	}

	// Export and Import JSON
	ctrl.exportJSON()
	if !strings.Contains(copied, `"test-echo"`) {
		t.Fatalf("expected exported JSON in clipboard to contain test-echo, got %q", copied)
	}
	ctrl.importJSONProp.Set(copied)
	ctrl.importJSON()
	if !strings.Contains(ctrl.bannerTextProp.Get(), "已导入") {
		t.Fatalf("expected import success banner, got %q", ctrl.bannerTextProp.Get())
	}

	// 2-step delete
	ctrl.deleteSelected()
	if ctrl.deleteBtnLabelProp.Get() != "确认删除" {
		t.Fatalf("expected first delete click to arm delete, got %q", ctrl.deleteBtnLabelProp.Get())
	}
	ctrl.deleteSelected()
	for _, wf := range svc.List() {
		if wf.ID == "test-echo" {
			t.Fatal("expected test-echo to be deleted")
		}
	}
}
