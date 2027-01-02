package workflowui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fancun/internal/contracts"
	"fancun/internal/workflows"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type stubExecutor struct {
	block <-chan struct{}
}

func (e stubExecutor) Execute(keyword string, query string) []contracts.SearchResult {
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
	case "slow":
		if e.block != nil {
			<-e.block
		}
		return []contracts.SearchResult{
			{
				ID:     "slow-1",
				Title:  "Slow",
				Detail: "SLOW:" + query,
				Actions: []contracts.PreviewAction{
					contracts.CopyAction("copy", "复制", "SLOW:"+query, ""),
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
	return workflows.NewServiceWithPath(filepath.Join(dir, "workflows.json"), stubExecutor{})
}

func assertNoReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if issues := tt.Untracked(); len(issues) > 0 {
		t.Fatalf("unexpected untracked reads: %v", issues)
	}
	if issues := tt.OwnedWrites(); len(issues) > 0 {
		t.Fatalf("unexpected owned writes: %v", issues)
	}
	if issues := tt.DisposedMemos(); len(issues) > 0 {
		t.Fatalf("unexpected disposed memos: %v", issues)
	}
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
	// Idempotent second cleanup must not panic.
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

	// Rename collision check: attempting to rename to existing default ID `clip-md5` must fail.
	ctrl.setDraftKeyword("clip-md5")
	if ctrl.saveDraft() {
		t.Fatal("expected saveDraft rename collision to fail")
	}
	ctrl.setDraftKeyword("test-echo")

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
	if len(ctrl.lastImportDiags) != 0 {
		t.Fatalf("valid exported JSON should produce zero diagnostics, got %#v", ctrl.lastImportDiags)
	}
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

func TestWorkflowDiagnosticsStepReorderEnabledPersistenceAndCancel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflows.json")
	block := make(chan struct{})
	defer close(block)

	svc := workflows.NewServiceWithPath(path, stubExecutor{block: block})
	ctrl := newController(Deps{
		Workflows:     svc,
		ReadClipboard: func() string { return "clip" },
		CopyText:      func(string) bool { return true },
	})
	defer ctrl.cleanup()

	// 1. Live steps diagnostics: unknown variable (error), unknown plugin (warning), risky command (warning).
	ctrl.setDraftStepsText("hash {{badvar}} | MD5\nunknownplug foo\nsys shutdown | OK")
	var hasErr, hasUnknownWarn, hasRiskWarn bool
	for _, d := range ctrl.lastStepsDiags {
		if d.Severity == editor.SeverityError && strings.Contains(d.Message, "badvar") {
			hasErr = true
		}
		if d.Severity == editor.SeverityWarning && strings.Contains(d.Message, "unknownplug") {
			hasUnknownWarn = true
		}
		if d.Severity == editor.SeverityWarning && strings.Contains(d.Message, "高风险") {
			hasRiskWarn = true
		}
	}
	if !hasErr || !hasUnknownWarn || !hasRiskWarn {
		t.Fatalf("expected syntax/unknown/risk diagnostics, got %#v", ctrl.lastStepsDiags)
	}

	// 2. Live JSON import diagnostics for invalid JSON.
	ctrl.setImportJSON(`{"workflows": [`)
	if len(ctrl.lastImportDiags) == 0 || ctrl.lastImportDiags[0].Severity != editor.SeverityError {
		t.Fatalf("expected JSON syntax error diagnostic, got %#v", ctrl.lastImportDiags)
	}

	// 3. Structured step cards reorder (moveDown, moveUp, drag reorder, remove).
	ctrl.setDraftStepsText("hash {input} | MD5\nurl {prev} | 编码结果\nbase64 {prev} | 编码结果")
	ctrl.moveStepDown(0)
	steps := parseSteps(ctrl.draftStepsTextSig.Peek())
	if len(steps) != 3 || steps[0].Command != "url {prev}" || steps[1].Command != "hash {input}" {
		t.Fatalf("unexpected steps after moveStepDown: %#v", steps)
	}
	ctrl.reorderSteps([]int{2}, 0)
	steps = parseSteps(ctrl.draftStepsTextSig.Peek())
	if steps[0].Command != "base64 {prev}" {
		t.Fatalf("unexpected steps after drag reorder: %#v", steps)
	}
	ctrl.removeStepAt(1)
	steps = parseSteps(ctrl.draftStepsTextSig.Peek())
	if len(steps) != 2 {
		t.Fatalf("expected 2 steps after removeStepAt, got %#v", steps)
	}

	// 4. Enable/Disable switch persists directly to SQLite Workflow.Enabled.
	curID := ctrl.selectedIDSig.Peek()
	ctrl.handleEnabledToggled(false)
	reloaded := workflows.NewServiceWithPath(path, stubExecutor{})
	var found workflows.Workflow
	for _, wf := range reloaded.List() {
		if wf.ID == curID {
			found = wf
		}
	}
	if found.ID != curID || found.Enabled {
		t.Fatalf("expected Workflow.Enabled=false persisted in SQLite, got %#v", found)
	}
	ctrl.handleEnabledToggled(true)

	// 5. Async run cancellation via cancelRun().
	ctrl.setDraftStepsText("slow wait | Slow")
	if !ctrl.saveDraft() {
		t.Fatal("saveDraft failed")
	}
	done := ctrl.runSelectedAsync()
	time.Sleep(25 * time.Millisecond)
	ctrl.cancelRun()
	select {
	case res := <-done:
		if res.OK || !strings.Contains(res.Message, "取消") {
			t.Fatalf("expected cancelled run result, got %#v", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for cancelled workflow run")
	}
}

func TestWorkflowHeadlessRenderAndInteractions(t *testing.T) {
	ui.TakeTurn(t)

	svc := newTestWorkflowService(t)
	ctrl := newController(Deps{
		Workflows:     svc,
		ReadClipboard: func() string { return "clip" },
		CopyText:      func(string) bool { return true },
	})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.buildView, 1080, 780)
	t.Cleanup(tt.Close)
	tt.Frame()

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

	// Dirty draft guard when attempting to switch workflows before saving
	ctrl.setDraftName("未保存草稿名称")
	tt.Frame()
	if !tt.HasText("未保存") {
		t.Fatalf("expected unsaved draft badge, got texts: %q", tt.Texts())
	}
	ctrl.selectWorkflow("clip-md5")
	tt.Frame()
	if !tt.HasText("存在未保存的修改") || !tt.HasText("放弃修改") || !tt.HasText("保存并切换") {
		t.Fatalf("expected unsaved draft confirmation dialog, got texts: %q", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消 on discard dialog: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if ctrl.discardDialogOpenSig.Peek() {
		t.Fatal("expected discard dialog to close after clicking 取消")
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

	// Toggle JSON import panel (with ui/editor.View)
	if err := tt.Click("导入 JSON"); err != nil {
		t.Fatalf("click 导入 JSON: %v", err)
	}
	tt.Frame()
	if !tt.HasText("导入工作流 JSON") {
		t.Fatalf("expected JSON import panel, got texts: %q", tt.Texts())
	}

	// Click 删除 to verify 2-step confirmation button state
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除: %v", err)
	}
	tt.Frame()
	if !tt.HasText("确认删除") {
		t.Fatalf("expected armed delete button, got texts: %q", tt.Texts())
	}

	// Dark mode & animation frame check
	tt.SetDark(true)
	tt.Advance(50 * time.Millisecond)
	tt.Frame()

	assertNoReactiveIssues(t, tt)
}
