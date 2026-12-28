package workflowui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fancun/internal/contracts"
	"fancun/internal/workflows"

	"github.com/egoist/mygo/ui"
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

func TestNewViewContractAndCleanup(t *testing.T) {
	svc := newTestWorkflowService(t)
	content, bindWindow, refresh, cleanup := NewView(Deps{
		Workflows:     svc,
		ReadClipboard: func() string { return "clip-val" },
		CopyText:      func(string) bool { return true },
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

func TestWorkflowCRUDAsyncRunnerRiskConfirmAndJSON(t *testing.T) {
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
	defer ctrl.cleanup()

	// Create and save normal workflow
	ctrl.createWorkflow()
	ctrl.setDraftName("测试回显")
	ctrl.setDraftKeyword("test-echo")
	ctrl.setDraftDesc("回显输入")
	ctrl.setDraftStepsText("echo {input} | Echo")
	if !ctrl.saveDraft() {
		t.Fatal("expected saveDraft to succeed")
	}

	// Filter helper check
	matched := filterWorkflows(svc.List(), "test-echo")
	if len(matched) != 1 || matched[0].ID != "test-echo" {
		t.Fatalf("expected filterWorkflows to find test-echo, got %#v", matched)
	}

	// Async run workflow & copy output
	ctrl.setRunInput("hello")
	done := ctrl.runSelectedAsync()
	var res workflows.RunResult
	select {
	case res = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for async workflow execution")
	}
	if !res.OK || res.Output != "ECHO:hello" {
		t.Fatalf("expected ECHO:hello, got %#v", res)
	}
	ctrl.copyRunOutput()
	if copied != "ECHO:hello" {
		t.Fatalf("expected copied output ECHO:hello, got %q", copied)
	}

	// High-risk workflow requires 2-step confirmation
	ctrl.setDraftStepsText("sys lock | System")
	if !ctrl.saveDraft() {
		t.Fatal("expected high-risk workflow saveDraft to succeed")
	}
	first := ctrl.runSelectedSync()
	if !first.RequiresConfirmation {
		t.Fatalf("expected RequiresConfirmation on first run, got %#v", first)
	}
	ctrl.mu.Lock()
	armedRisk := ctrl.runRiskArmedID
	ctrl.mu.Unlock()
	if armedRisk != "test-echo" {
		t.Fatalf("expected armed risk workflow 'test-echo', got %q", armedRisk)
	}
	second := ctrl.runSelectedSync()
	if !second.OK || second.Output != "SYS:lock" {
		t.Fatalf("expected confirmed run to succeed with SYS:lock, got %#v", second)
	}

	// Export and Import JSON
	ctrl.exportJSON()
	if !strings.Contains(copied, `"test-echo"`) {
		t.Fatalf("expected exported JSON in clipboard to contain test-echo, got %q", copied)
	}
	ctrl.setImportJSON(copied)
	ctrl.importJSON()

	// 2-step delete
	ctrl.deleteSelected()
	ctrl.mu.Lock()
	armedDel := ctrl.deleteArmedID
	ctrl.mu.Unlock()
	if armedDel != "test-echo" {
		t.Fatalf("expected first delete click to arm delete for 'test-echo', got %q", armedDel)
	}
	ctrl.deleteSelected()
	for _, wf := range svc.List() {
		if wf.ID == "test-echo" {
			t.Fatal("expected test-echo to be deleted")
		}
	}
}

func TestWorkflowHeadlessRenderAndInteractions(t *testing.T) {
	svc := newTestWorkflowService(t)
	ctrl := newController(Deps{
		Workflows:     svc,
		ReadClipboard: func() string { return "clip" },
		CopyText:      func(string) bool { return true },
	})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1040, 760)
	if !tt.HasText("工作流中心") {
		t.Fatalf("expected header title, got texts: %q", tt.Texts())
	}
	if !tt.HasText("新建工作流") || !tt.HasText("刷新") {
		t.Fatalf("expected header action buttons, got texts: %q", tt.Texts())
	}

	// Click 新建工作流 via headless tester
	if err := tt.Click("新建工作流"); err != nil {
		t.Fatalf("click 新建工作流: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已新建工作流") {
		t.Fatalf("expected toast after creating workflow, got texts: %q", tt.Texts())
	}

	// Configure a runnable echo workflow and render step results
	ctrl.setDraftName("测试渲染")
	ctrl.setDraftKeyword("render-echo")
	ctrl.setDraftStepsText("echo {input} | Echo")
	if !ctrl.saveDraft() {
		t.Fatal("expected saveDraft to succeed")
	}
	ctrl.setRunInput("world")
	res := ctrl.runSelectedSync()
	if !res.OK || res.Output != "ECHO:world" {
		t.Fatalf("expected ECHO:world, got %#v", res)
	}
	tt.Frame()
	if !tt.HasText("最终输出") || !tt.HasText("ECHO:world") {
		t.Fatalf("expected rendered runner output, got texts: %q", tt.Texts())
	}

	// Click 删除 to verify 2-step confirmation button state
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除: %v", err)
	}
	tt.Frame()
	if !tt.HasText("确认删除") {
		t.Fatalf("expected armed delete button, got texts: %q", tt.Texts())
	}
}
