package workflows

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fancun/internal/appdb"
	"fancun/internal/contracts"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

type fakeExecutor struct{}

func (fakeExecutor) Execute(keyword string, query string) []contracts.SearchResult {
	switch keyword {
	case "hash":
		sum := md5.Sum([]byte(query))
		value := hex.EncodeToString(sum[:])
		return []contracts.SearchResult{copyResult("MD5: "+value, value)}
	case "url":
		return []contracts.SearchResult{copyResult("编码结果: hello+world", "hello+world")}
	case "base64":
		return []contracts.SearchResult{copyResult("编码结果: aGVsbG8=", "aGVsbG8=")}
	case "json":
		return []contracts.SearchResult{copyResult("格式化 JSON", query)}
	case "emit":
		return []contracts.SearchResult{copyResult("Output", query)}
	default:
		return nil
	}
}

type countingExecutor struct {
	calls int
	lastK string
	lastQ string
}

func (executor *countingExecutor) Execute(keyword string, query string) []contracts.SearchResult {
	executor.calls++
	executor.lastK = keyword
	executor.lastQ = query
	return []contracts.SearchResult{copyResult("ok", keyword+" "+query)}
}

type funcExecutor func(keyword, query string) []contracts.SearchResult

func (fn funcExecutor) Execute(keyword, query string) []contracts.SearchResult {
	return fn(keyword, query)
}

func TestWorkflowRunChainsContextAndPicksCopyOutput(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "workflows.json"), fakeExecutor{})
	service.Upsert(Workflow{
		ID:      "chain-test",
		Name:    "链式测试",
		Enabled: true,
		Steps: []Step{
			{Command: "hash {input}", Pick: "MD5"},
			{Command: "url {prev}", Pick: "编码结果"},
		},
	})

	result := service.Run(RunRequest{WorkflowID: "chain-test", Input: "hello world", ClipboardText: "ignored"})

	if !result.OK {
		t.Fatalf("expected workflow to pass, got %#v", result)
	}
	if result.Output != "hello+world" {
		t.Fatalf("expected final output from second step, got %q", result.Output)
	}
	if len(result.Steps) != 2 || !strings.Contains(result.Steps[1].RenderedCommand, "url ") {
		t.Fatalf("expected rendered step chain, got %#v", result.Steps)
	}
}

func TestWorkflowRunRequiresConfirmationForHighRiskCommands(t *testing.T) {
	executor := &countingExecutor{}
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "workflows.json"), executor)
	service.Upsert(Workflow{
		ID:      "risky-flow",
		Name:    "Risky Flow",
		Enabled: true,
		Steps:   []Step{{Command: "sys shutdown", Pick: "ok"}},
	})

	result := service.Run(RunRequest{WorkflowID: "risky-flow"})
	if result.OK || !result.RequiresConfirmation {
		t.Fatalf("expected confirmation boundary, got %#v", result)
	}
	if len(result.RiskReasons) == 0 || !strings.Contains(result.RiskReasons[0], "shutdown") {
		t.Fatalf("expected shutdown risk reason, got %#v", result.RiskReasons)
	}
	if executor.calls != 0 {
		t.Fatalf("risk preview should not execute steps, got %d calls", executor.calls)
	}

	confirmed := service.Run(RunRequest{WorkflowID: "risky-flow", Confirmed: true})
	if !confirmed.OK {
		t.Fatalf("confirmed run should execute fake result, got %#v", confirmed)
	}
	if executor.calls != 1 {
		t.Fatalf("confirmed run should execute once, got %d", executor.calls)
	}
}

func TestWorkflowRiskCheckCatchesDynamicPrevInjectionAndVariableKeywordsAndExpandedRules(t *testing.T) {
	// 1. Dynamic {prev} injection: step 1 outputs "clear", step 2 renders "clip clear".
	var executed []string
	exec := funcExecutor(func(keyword, query string) []contracts.SearchResult {
		executed = append(executed, keyword+" "+query)
		if keyword == "emit" {
			return []contracts.SearchResult{copyResult("Output", query)}
		}
		return []contracts.SearchResult{copyResult("ok", "done")}
	})
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "workflows.json"), exec)
	service.Upsert(Workflow{
		ID:      "prev-inject",
		Name:    "Prev Inject",
		Enabled: true,
		Steps: []Step{
			{Command: "emit clear", Pick: "Output"},
			{Command: "clip {prev}", Pick: "ok"},
		},
	})
	res := service.Run(RunRequest{WorkflowID: "prev-inject"})
	if res.OK || !res.RequiresConfirmation {
		t.Fatalf("expected post-render risk check to catch `clip {prev}` -> `clip clear`, got %#v", res)
	}
	if len(executed) != 1 {
		t.Fatalf("dangerous step 2 must NOT have executed, executed=%v", executed)
	}

	// 2. Variable-controlled command keyword (`{{prev}}` or `{input}`) must require confirmation.
	counter := &countingExecutor{}
	svc2 := NewServiceWithPath(filepath.Join(t.TempDir(), "workflows2.json"), counter)
	svc2.Upsert(Workflow{
		ID:      "var-kw",
		Name:    "Variable Keyword",
		Enabled: true,
		Steps:   []Step{{Command: "{{input}} hello", Pick: "ok"}},
	})
	res2 := svc2.Run(RunRequest{WorkflowID: "var-kw", Input: "hash"})
	if res2.OK || !res2.RequiresConfirmation {
		t.Fatalf("expected variable-controlled command keyword to require confirmation, got %#v", res2)
	}
	if counter.calls != 0 {
		t.Fatalf("unconfirmed variable-controlled command must not execute, calls=%d", counter.calls)
	}

	// 3. Expanded risk rules: launch, airplay, shot, api.
	for _, cmd := range []string{"launch notepad", "airplay start", "shot", "api https://example.com"} {
		counter.calls = 0
		svc2.Upsert(Workflow{
			ID:      "expanded-risk",
			Name:    "Expanded Risk",
			Enabled: true,
			Steps:   []Step{{Command: cmd, Pick: "ok"}},
		})
		r := svc2.Run(RunRequest{WorkflowID: "expanded-risk"})
		if r.OK || !r.RequiresConfirmation || len(r.RiskReasons) == 0 {
			t.Fatalf("command %q should require confirmation, got %#v", cmd, r)
		}
		if counter.calls != 0 {
			t.Fatalf("command %q should not execute before confirmation", cmd)
		}
	}
}

func TestWorkflowTemplateSupportsDoubleBracesBuiltinsAndLiteralJSON(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "workflows.json"), fakeExecutor{})
	service.Upsert(Workflow{
		ID:      "json-step",
		Name:    "JSON Step",
		Enabled: true,
		Steps: []Step{
			{Command: `json { "a": 1, "msg": "{{input}}", "d": "{date}", "t": "{time}", "u": "{uuid}" }`, Pick: "格式化 JSON"},
		},
	})

	res := service.Run(RunRequest{WorkflowID: "json-step", Input: "hi"})
	if !res.OK {
		t.Fatalf("literal JSON with {{input}}/{date}/{time}/{uuid} should succeed, got %#v", res)
	}
	if !strings.Contains(res.Output, `"a": 1`) || !strings.Contains(res.Output, `"msg": "hi"`) {
		t.Fatalf("unexpected rendered JSON output: %q", res.Output)
	}
	if strings.Contains(res.Output, "{date}") || strings.Contains(res.Output, "{time}") || strings.Contains(res.Output, "{uuid}") {
		t.Fatalf("expected date/time/uuid placeholders expanded, got %q", res.Output)
	}

	// Unknown double-brace variable must still fail.
	service.Upsert(Workflow{
		ID:      "bad-double",
		Name:    "Bad Double",
		Enabled: true,
		Steps:   []Step{{Command: `json {"x": "{{nope}}"}`, Pick: "格式化 JSON"}},
	})
	badRes := service.Run(RunRequest{WorkflowID: "bad-double"})
	if badRes.OK || len(badRes.Steps) == 0 || !strings.Contains(badRes.Steps[0].Message, "nope") {
		t.Fatalf("expected unknown double-brace variable error, got %#v", badRes)
	}
}

func TestWorkflowPickFailureAndErrorOrDisabledPluginDetection(t *testing.T) {
	// 1. step.Pick matches nothing -> MUST fail instead of falling back to results[0].
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "workflows.json"), fakeExecutor{})
	service.Upsert(Workflow{
		ID:      "missing-pick",
		Name:    "Missing Pick",
		Enabled: true,
		Steps:   []Step{{Command: "hash hello", Pick: "SHA512"}},
	})
	res := service.Run(RunRequest{WorkflowID: "missing-pick"})
	if res.OK {
		t.Fatalf("expected step to fail when Pick matches nothing, got %#v", res)
	}
	if len(res.Steps) == 0 || !strings.Contains(res.Steps[0].Message, "SHA512") {
		t.Fatalf("expected clear missing-pick error message, got %#v", res)
	}

	// 2. Disabled plugin result must fail the step.
	disabledExec := funcExecutor(func(keyword, query string) []contracts.SearchResult {
		return []contracts.SearchResult{{
			ID:     "plugin-disabled-hash",
			Type:   contracts.ResultPluginResult,
			Title:  "Hash 生成器 已停用",
			Detail: "可以在设置中心的插件区域重新启用。",
			Icon:   "plugin",
		}}
	})
	svcDisabled := NewServiceWithPath(filepath.Join(t.TempDir(), "wf-disabled.json"), disabledExec)
	svcDisabled.Upsert(Workflow{
		ID:      "uses-disabled",
		Name:    "Uses Disabled",
		Enabled: true,
		Steps:   []Step{{Command: "hash abc"}},
	})
	resDis := svcDisabled.Run(RunRequest{WorkflowID: "uses-disabled"})
	if resDis.OK || !strings.Contains(resDis.Message, "已停用") {
		t.Fatalf("expected disabled plugin result to fail step, got %#v", resDis)
	}

	// 3. Error plugin result (`plugin-unknown` / `Icon: "error"`) must fail the step.
	errExec := funcExecutor(func(keyword, query string) []contracts.SearchResult {
		return []contracts.SearchResult{{
			ID:       "plugin-unknown",
			Type:     contracts.ResultPluginResult,
			Title:    "未找到插件",
			Subtitle: keyword,
			Detail:   "请确认插件关键词是否正确。",
			Icon:     "error",
		}}
	})
	svcErr := NewServiceWithPath(filepath.Join(t.TempDir(), "wf-err.json"), errExec)
	svcErr.Upsert(Workflow{
		ID:      "uses-unknown",
		Name:    "Uses Unknown",
		Enabled: true,
		Steps:   []Step{{Command: "nonexistent foo"}},
	})
	resErr := svcErr.Run(RunRequest{WorkflowID: "uses-unknown"})
	if resErr.OK || !strings.Contains(resErr.Message, "未找到插件") {
		t.Fatalf("expected unknown/error plugin result to fail step, got %#v", resErr)
	}
}

func TestWorkflowEnabledPersistenceMigrationAndEnforcement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflows.json")

	// Simulate an older SQLite DB created BEFORE the `enabled` column existed.
	err := appdb.WithTx(path, "legacy-wf-setup", nil, func(conn *sqlite.Conn) error {
		return sqlitex.ExecScript(conn, `
CREATE TABLE workflows(
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE workflow_steps(
  workflow_id TEXT NOT NULL,
  position INTEGER NOT NULL,
  command TEXT NOT NULL,
  pick TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(workflow_id, position)
);
CREATE TABLE workflow_removed(id TEXT PRIMARY KEY);
INSERT INTO workflows(id, name, description, updated_at) VALUES ('legacy-flow', 'Legacy Flow', 'old schema', 100);
INSERT INTO workflow_steps(workflow_id, position, command, pick) VALUES ('legacy-flow', 0, 'hash {input}', 'MD5');
`)
	})
	if err != nil {
		t.Fatalf("seed legacy sqlite schema: %v", err)
	}

	// Opening the service must migrate `enabled` column defaulting existing rows to true.
	svc := NewServiceWithPath(path, fakeExecutor{})
	var legacy Workflow
	for _, wf := range svc.List() {
		if wf.ID == "legacy-flow" {
			legacy = wf
		}
	}
	if legacy.ID != "legacy-flow" || !legacy.Enabled {
		t.Fatalf("expected migrated legacy workflow to default Enabled=true, got %#v", legacy)
	}

	// Disable and reload -> must persist as Enabled=false and block Search & Run.
	st := svc.SetEnabled("legacy-flow", false)
	if st.LastSaveError != "" {
		t.Fatalf("SetEnabled failed: %s", st.LastSaveError)
	}

	reloaded := NewServiceWithPath(path, fakeExecutor{})
	if results := reloaded.Search("wf legacy-flow"); len(results) != 0 {
		t.Fatalf("disabled workflow must not appear in Search, got %#v", results)
	}
	runRes := reloaded.Run(RunRequest{WorkflowID: "legacy-flow", Input: "abc"})
	if runRes.OK || !strings.Contains(runRes.Message, "停用") {
		t.Fatalf("disabled workflow must fail Run, got %#v", runRes)
	}

	// Re-enable -> appears in Search and runs again.
	reloaded.SetEnabled("legacy-flow", true)
	if results := reloaded.Search("wf legacy-flow"); len(results) == 0 {
		t.Fatal("re-enabled workflow should appear in Search")
	}
	runRes2 := reloaded.Run(RunRequest{WorkflowID: "legacy-flow", Input: "abc"})
	if !runRes2.OK {
		t.Fatalf("re-enabled workflow should run, got %#v", runRes2)
	}
}

func TestWorkflowRunContextTimeoutAndCancellation(t *testing.T) {
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	slowExec := funcExecutor(func(keyword, query string) []contracts.SearchResult {
		<-block
		return []contracts.SearchResult{copyResult("ok", "late")}
	})

	svc := NewServiceWithPath(filepath.Join(t.TempDir(), "workflows.json"), slowExec)
	svc.Upsert(Workflow{
		ID:      "slow-flow",
		Name:    "Slow Flow",
		Enabled: true,
		Steps:   []Step{{Command: "hash slow", Pick: "ok"}},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	res := svc.RunContext(ctx, RunRequest{WorkflowID: "slow-flow"})
	if res.OK || !strings.Contains(res.Message, "超时") {
		t.Fatalf("expected timeout failure from RunContext, got %#v", res)
	}

	cancelCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	resCancel := svc.RunContext(cancelCtx, RunRequest{WorkflowID: "slow-flow"})
	if resCancel.OK || !strings.Contains(resCancel.Message, "取消") {
		t.Fatalf("expected cancellation failure from RunContext, got %#v", resCancel)
	}
}

func TestWorkflowRenameChecksIDCollision(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflows.json")
	svc := NewServiceWithPath(path, fakeExecutor{})
	svc.Upsert(Workflow{ID: "flow-a", Name: "Flow A", Enabled: true, Steps: []Step{{Command: "hash {input}", Pick: "MD5"}}})
	svc.Upsert(Workflow{ID: "flow-b", Name: "Flow B", Enabled: true, Steps: []Step{{Command: "url {input}", Pick: "编码结果"}}})

	// Attempting to rename flow-a to flow-b must fail with collision error and preserve both.
	st := svc.Rename("flow-a", Workflow{ID: "flow-b", Name: "Collision", Enabled: true, Steps: []Step{{Command: "hash {input}", Pick: "MD5"}}})
	if st.LastSaveError == "" || !strings.Contains(st.LastSaveError, "已存在") {
		t.Fatalf("expected rename collision error, got %#v", st)
	}
	byID := map[string]Workflow{}
	for _, wf := range svc.List() {
		byID[wf.ID] = wf
	}
	if byID["flow-b"].Name != "Flow B" || byID["flow-a"].Name != "Flow A" {
		t.Fatalf("collision must not overwrite existing workflows: %#v", byID)
	}

	// Valid rename flow-a -> flow-c succeeds cleanly and persists.
	stOK := svc.Rename("flow-a", Workflow{ID: "flow-c", Name: "Flow C", Enabled: true, Steps: []Step{{Command: "hash {input}", Pick: "MD5"}}})
	if stOK.LastSaveError != "" {
		t.Fatalf("valid rename failed: %s", stOK.LastSaveError)
	}
	reloaded := NewServiceWithPath(path, fakeExecutor{})
	foundA, foundC := false, false
	for _, wf := range reloaded.List() {
		if wf.ID == "flow-a" {
			foundA = true
		}
		if wf.ID == "flow-c" {
			foundC = true
		}
	}
	if foundA || !foundC {
		t.Fatalf("expected flow-a renamed to flow-c after reload, foundA=%v foundC=%v", foundA, foundC)
	}
}

func TestWorkflowSearchReturnsExplicitWorkflowActions(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "workflows.json"), fakeExecutor{})
	results := service.Search("wf clip-md5 custom input")

	if len(results) == 0 {
		t.Fatal("expected workflow search results")
	}
	result := results[0]
	if result.Type != contracts.ResultWorkflow {
		t.Fatalf("expected workflow result, got %s", result.Type)
	}
	if err := contracts.ValidateActionSurface(result); err != nil {
		t.Fatal(err)
	}
	if result.Payload["workflowId"] != "clip-md5" || result.Payload["input"] != "custom input" {
		t.Fatalf("expected workflow payload with input suffix, got %#v", result.Payload)
	}
	if !hasAction(result.Actions, "run_workflow") || !hasAction(result.Actions, "open_tool") {
		t.Fatalf("expected run and editor actions, got %#v", result.Actions)
	}
}

func TestWorkflowSearchMarksRiskyWorkflowAction(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "workflows.json"), fakeExecutor{})
	service.Upsert(Workflow{
		ID:      "risky-flow",
		Name:    "Risky Flow",
		Enabled: true,
		Steps:   []Step{{Command: "sys restart", Pick: "ok"}},
	})

	results := service.Search("wf risky-flow")
	if len(results) == 0 {
		t.Fatal("expected risky workflow search result")
	}
	action := findAction(results[0].Actions, "run_workflow")
	if action == nil || action.Kind != contracts.ActionDanger {
		t.Fatalf("expected danger action, got %#v", action)
	}
	if action.Payload["requiresConfirmation"] != true {
		t.Fatalf("expected requiresConfirmation payload, got %#v", action.Payload)
	}
}

func TestWorkflowRunRejectsUnknownPlaceholder(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "workflows.json"), fakeExecutor{})
	service.Upsert(Workflow{
		ID:      "bad-variable",
		Name:    "Bad Variable",
		Enabled: true,
		Steps:   []Step{{Command: "hash {secret}", Pick: "MD5"}},
	})

	result := service.Run(RunRequest{WorkflowID: "bad-variable"})

	if result.OK {
		t.Fatalf("expected workflow to fail, got %#v", result)
	}
	if !strings.Contains(result.Steps[0].Message, "secret") {
		t.Fatalf("expected unknown placeholder evidence, got %#v", result.Steps)
	}
}

func TestWorkflowRemovePersistsTombstoneForDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflows.json")
	service := NewServiceWithPath(path, fakeExecutor{})
	service.Remove("clip-md5")

	reloaded := NewServiceWithPath(path, fakeExecutor{})
	for _, workflow := range reloaded.List() {
		if workflow.ID == "clip-md5" {
			t.Fatalf("default workflow should stay removed after reload: %#v", reloaded.List())
		}
	}
}

func TestWorkflowExportAndImportData(t *testing.T) {
	root := t.TempDir()
	service := NewServiceWithPath(filepath.Join(root, "workflows.json"), fakeExecutor{})
	service.Upsert(Workflow{
		ID:          "export-flow",
		Name:        "Export Flow",
		Description: "round trip",
		Enabled:     true,
		Steps:       []Step{{Command: "hash {input}", Pick: "MD5"}},
	})

	exported := service.ExportData()
	if !exported.OK || exported.Path == "" || exported.JSON == "" || exported.Count == 0 {
		t.Fatalf("expected export metadata, got %#v", exported)
	}
	if _, err := os.Stat(exported.Path); err != nil {
		t.Fatalf("expected export file: %v", err)
	}

	importedService := NewServiceWithPath(filepath.Join(root, "imported", "workflows.json"), fakeExecutor{})
	result := importedService.ImportData(exported.JSON)
	if !result.OK || result.ImportedCount == 0 {
		t.Fatalf("expected import success, got %#v", result)
	}
	found := false
	for _, workflow := range result.Status.Workflows {
		if workflow.ID == "export-flow" && workflow.Description == "round trip" && workflow.Enabled {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected exported workflow after import, got %#v", result.Status.Workflows)
	}

	// Legacy JSON export without `"enabled"` field should import with Enabled=true.
	legacyJSON := `[{"id":"legacy-imp","name":"Legacy Import","description":"no enabled field","steps":[{"command":"hash {input}","pick":"MD5"}]}]`
	legacyRes := importedService.ImportData(legacyJSON)
	if !legacyRes.OK {
		t.Fatalf("legacy import failed: %#v", legacyRes)
	}
	var importedLegacy Workflow
	for _, wf := range importedService.List() {
		if wf.ID == "legacy-imp" {
			importedLegacy = wf
		}
	}
	if importedLegacy.ID != "legacy-imp" || !importedLegacy.Enabled {
		t.Fatalf("expected omitted enabled field in legacy JSON to default true, got %#v", importedLegacy)
	}
}

func TestWorkflowBatchLoadPreservesStepOrderAcrossMultipleWorkflows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflows.json")
	service := NewServiceWithPath(path, fakeExecutor{})

	service.Upsert(Workflow{
		ID:          "flow-zeta",
		Name:        "Zeta",
		Description: "last id",
		Enabled:     true,
		Steps: []Step{
			{Command: "hash {input}", Pick: "MD5"},
			{Command: "url {prev}", Pick: "编码结果"},
			{Command: "base64 {prev}", Pick: "编码结果"},
		},
	})
	service.Upsert(Workflow{
		ID:          "flow-alpha",
		Name:        "Alpha",
		Description: "first id",
		Enabled:     true,
		Steps: []Step{
			{Command: "base64 {input}", Pick: "p1"},
			{Command: "hash {prev}", Pick: "p2"},
		},
	})

	reloaded := NewServiceWithPath(path, fakeExecutor{})
	byID := map[string]Workflow{}
	for _, wf := range reloaded.List() {
		byID[wf.ID] = wf
	}
	alpha, ok := byID["flow-alpha"]
	if !ok || len(alpha.Steps) != 2 || alpha.Steps[0].Command != "base64 {input}" || alpha.Steps[0].Pick != "p1" || alpha.Steps[1].Command != "hash {prev}" || alpha.Steps[1].Pick != "p2" {
		t.Fatalf("flow-alpha steps mismatch after batch reload: %#v", alpha)
	}
	zeta, ok := byID["flow-zeta"]
	if !ok || len(zeta.Steps) != 3 || zeta.Steps[0].Command != "hash {input}" || zeta.Steps[1].Command != "url {prev}" || zeta.Steps[2].Command != "base64 {prev}" {
		t.Fatalf("flow-zeta steps mismatch after batch reload: %#v", zeta)
	}
}

func copyResult(title string, value string) contracts.SearchResult {
	return contracts.SearchResult{
		ID:      "fake-" + stableID(title),
		Type:    contracts.ResultPluginResult,
		Title:   title,
		Icon:    "plugin",
		Preview: contracts.PreviewDescriptor{Kind: contracts.PreviewText, Title: title, Text: value},
		Actions: []contracts.PreviewAction{
			contracts.CopyAction("copy_value", "复制结果", value, ""),
		},
	}
}

func hasAction(actions []contracts.PreviewAction, id string) bool {
	for _, action := range actions {
		if action.ID == id {
			return true
		}
	}
	return false
}

func findAction(actions []contracts.PreviewAction, id string) *contracts.PreviewAction {
	for i := range actions {
		if actions[i].ID == id {
			return &actions[i]
		}
	}
	return nil
}
