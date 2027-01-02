package plugins

import (
	"strings"
	"testing"

	"fancun/internal/contracts"
)

func TestListIncludesMigratedBuiltins(t *testing.T) {
	service := NewService()
	got := map[string]bool{}
	for _, plugin := range service.List() {
		got[plugin.ID] = true
	}

	want := []string{
		"calculator",
		"timestamp",
		"base64",
		"hash",
		"json",
		"json_compare",
		"url",
		"uuid",
		"custom_launch",
		"qr",
		"qr_scan",
		"system_commands",
		"hosts",
		"clipboard",
		"capture_overlay",
		"capture_history",
		"network_monitor",
		"workflow",
	}
	for _, id := range want {
		if !got[id] {
			t.Fatalf("missing plugin manifest %q", id)
		}
	}
}

func TestTextPluginsExecuteOnGoPath(t *testing.T) {
	service := NewService()
	cases := []struct {
		name  string
		query string
		want  string
	}{
		{name: "calculator", query: "calc 12*(8+3)", want: "132"},
		{name: "base64", query: "base64 hello", want: "aGVsbG8="},
		{name: "hash", query: "hash hello", want: "SHA256"},
		{name: "json", query: `json {"service":"fancun","ok":true}`, want: `"service": "fancun"`},
		{name: "url", query: "url hello world", want: "hello%20world"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			results := service.Search(tc.query)
			if len(results) == 0 {
				t.Fatalf("expected results for %s", tc.query)
			}
			if err := contracts.ValidateActionSurfaces(results); err != nil {
				t.Fatalf("invalid action surface: %v", err)
			}
			joined := joinResultText(results)
			if !strings.Contains(joined, tc.want) {
				t.Fatalf("expected %q in results:\n%s", tc.want, joined)
			}
		})
	}
}

func TestURLPluginMatchesLegacyQuoteSemantics(t *testing.T) {
	service := NewService()
	cases := []struct {
		name    string
		query   string
		want    string
		notWant string
	}{
		{name: "spaces use percent20", query: "url hello world", want: "编码结果: hello%20world"},
		{name: "slashes stay safe", query: "url https://a.com?q=中文", want: "https%3A//a.com%3Fq%3D%E4%B8%AD%E6%96%87"},
		{name: "percent escapes decode", query: "url hello%20world", want: "解码结果: hello world"},
		{name: "plus decodes as space via QueryUnescape", query: "url a+b", want: "解码结果: a b"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			results := service.Search(tc.query)
			if len(results) == 0 {
				t.Fatalf("expected results for %s", tc.query)
			}
			if err := contracts.ValidateActionSurfaces(results); err != nil {
				t.Fatalf("invalid action surface: %v", err)
			}
			joined := joinResultText(results)
			if !strings.Contains(joined, tc.want) {
				t.Fatalf("expected %q in results:\n%s", tc.want, joined)
			}
			if tc.notWant != "" && strings.Contains(joined, tc.notWant) {
				t.Fatalf("did not expect %q in results:\n%s", tc.notWant, joined)
			}
		})
	}
}

func TestJSONPluginMatchesLegacyDumpSemantics(t *testing.T) {
	service := NewService()
	results := service.Search(`json {"name":"阿里阿德涅","html":"<tag>&","items":[1,2]}`)
	if len(results) < 2 {
		t.Fatalf("expected format and minify results, got %#v", results)
	}
	if err := contracts.ValidateActionSurfaces(results); err != nil {
		t.Fatalf("invalid action surface: %v", err)
	}
	joined := joinResultText(results)
	for _, want := range []string{
		"\n    \"name\": \"阿里阿德涅\"",
		"\"html\": \"<tag>&\"",
		"压缩结果: {\"html\":\"<tag>&\",\"items\":[1,2],\"name\":\"阿里阿德涅\"}",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in results:\n%s", want, joined)
		}
	}
	for _, notWant := range []string{"\\u003c", "\\u003e", "\\u0026", "\\u963f"} {
		if strings.Contains(joined, notWant) {
			t.Fatalf("did not expect escaped value %q in results:\n%s", notWant, joined)
		}
	}
}

func TestJSONPluginPreservesLargeIntegerWithoutScientificNotation(t *testing.T) {
	service := NewService()
	bigInt := "123122312312312312312321312312312312312312321"
	results := service.Search(`json {"qwe":` + bigInt + `,"snowflake":1827364519283746519}`)
	if len(results) < 2 {
		t.Fatalf("expected format and minify results, got %#v", results)
	}
	joined := joinResultText(results)
	for _, want := range []string{
		`"qwe": ` + bigInt,
		`"snowflake": 1827364519283746519`,
		`{"qwe":` + bigInt + `,"snowflake":1827364519283746519}`,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected exact integer %q in results:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "e+") || strings.Contains(joined, "E+") {
		t.Fatalf("did not expect scientific notation in results:\n%s", joined)
	}
}

func TestBase64PluginMatchesLegacyUTF8DecodeSemantics(t *testing.T) {
	service := NewService()
	textResults := service.Search("base64 5L2g5aW9")
	textJoined := joinResultText(textResults)
	if !strings.Contains(textJoined, "解码结果: 你好") {
		t.Fatalf("expected UTF-8 base64 decode result:\n%s", textJoined)
	}

	binaryResults := service.Search("base64 /w==")
	if err := contracts.ValidateActionSurfaces(binaryResults); err != nil {
		t.Fatalf("invalid action surface: %v", err)
	}
	binaryJoined := joinResultText(binaryResults)
	if strings.Contains(binaryJoined, "解码结果:") {
		t.Fatalf("binary base64 should not expose decode result like legacy Python:\n%s", binaryJoined)
	}
	if !strings.Contains(binaryJoined, "编码结果:") {
		t.Fatalf("expected encode result to remain available:\n%s", binaryJoined)
	}
}

func TestCopyOnlyPluginResultsDoNotExposeFileActions(t *testing.T) {
	service := NewService()
	for _, query := range []string{"uuid 2", "qr https://example.test", "base64 hello", `json {"ok":true}`} {
		t.Run(query, func(t *testing.T) {
			results := service.Search(query)
			if len(results) == 0 {
				t.Fatal("expected results")
			}
			if err := contracts.ValidateActionSurfaces(results); err != nil {
				t.Fatalf("invalid action surface: %v", err)
			}
			for _, result := range results {
				for _, action := range result.Actions {
					if action.Kind == contracts.ActionOpenParent {
						t.Fatalf("%s exposed open_parent action", result.ID)
					}
					if action.Label == "打开文件" || action.Label == "打开所在文件夹" {
						t.Fatalf("%s exposed file-only label %q", result.ID, action.Label)
					}
				}
			}
		})
	}
}

func TestPluginTriggersExposeCommandSchemaForCompletion(t *testing.T) {
	service := NewService()
	results := service.triggerResults("")
	if len(results) == 0 {
		t.Fatal("expected plugin trigger results")
	}

	for _, result := range results {
		t.Run(result.ID, func(t *testing.T) {
			if result.Type != contracts.ResultPluginTrigger {
				t.Fatalf("expected plugin trigger, got %s", result.Type)
			}
			if err := contracts.ValidateActionSurface(result); err != nil {
				t.Fatalf("invalid action surface: %v", err)
			}
			schema, ok := result.Payload["commandSchema"].(CommandSchema)
			if !ok {
				t.Fatalf("expected commandSchema payload, got %#v", result.Payload["commandSchema"])
			}
			if strings.TrimSpace(schema.Usage) == "" {
				t.Fatal("command schema must expose usage for completion panel")
			}
			keyword, ok := result.Payload["keyword"].(string)
			if !ok || keyword == "" {
				t.Fatalf("expected keyword payload, got %#v", result.Payload["keyword"])
			}
			action := result.Actions[0]
			if action.ID != "prepare_command" || action.Kind != contracts.ActionRun {
				t.Fatalf("expected prepare command action, got %#v", action)
			}
			if action.Payload["command"] != keyword {
				t.Fatalf("prepare command should use completion keyword %q, got %#v", keyword, action.Payload)
			}
		})
	}
}

func TestPluginTriggerCompletionPrefersUsageKeyword(t *testing.T) {
	service := NewService()
	results := service.Search("calculator")
	if len(results) == 0 {
		t.Fatal("expected calculator trigger")
	}
	if results[0].Payload["keyword"] != "calc" {
		t.Fatalf("calculator completion should prefer usage keyword calc, got %#v", results[0].Payload["keyword"])
	}
	if results[0].Actions[0].Payload["command"] != "calc" {
		t.Fatalf("prepare action should fill calc, got %#v", results[0].Actions[0].Payload)
	}
}

func TestPluginEnabledSettingsHideTriggersAndBlockExecution(t *testing.T) {
	service := NewService()
	service.ApplyEnabled(map[string]bool{"uuid": false})

	for _, result := range service.triggerResults("") {
		if result.Payload["pluginId"] == "uuid" {
			t.Fatalf("disabled uuid plugin should not be listed in triggers: %#v", result)
		}
	}

	results := service.Search("uuid")
	if len(results) != 1 {
		t.Fatalf("expected disabled plugin feedback, got %#v", results)
	}
	if results[0].ID != "plugin-disabled-uuid" {
		t.Fatalf("expected disabled plugin result, got %#v", results[0])
	}

	service.ApplyEnabled(map[string]bool{"uuid": true})
	results = service.Search("uuid")
	if len(results) == 0 || results[0].ID == "plugin-disabled-uuid" {
		t.Fatalf("re-enabled uuid plugin should return normal results, got %#v", results)
	}
}

func TestSystemCommandsMarkDangerousActions(t *testing.T) {
	service := NewService()
	lockResults := service.Search("sys lock")
	if len(lockResults) != 1 {
		t.Fatalf("expected lock result, got %d", len(lockResults))
	}
	lockAction := lockResults[0].Actions[0]
	if lockAction.ID != "run_system" || lockAction.Kind != contracts.ActionRun || lockAction.Payload["requiresConfirmation"] != true {
		t.Fatalf("expected lock to be a guarded system action, got %#v", lockAction)
	}

	results := service.Search("sys shutdown")
	if len(results) != 1 {
		t.Fatalf("expected shutdown result, got %d", len(results))
	}
	shutdownAction := results[0].Actions[0]
	if shutdownAction.ID != "run_system" || shutdownAction.Kind != contracts.ActionDanger || shutdownAction.Payload["requiresConfirmation"] != true {
		t.Fatalf("expected shutdown to be a dangerous guarded system action, got %#v", shutdownAction)
	}
}

func TestNetworkMonitorOpensToolCenter(t *testing.T) {
	service := NewService()
	results := service.Search("net")
	if len(results) != 1 {
		t.Fatalf("expected one network monitor result, got %d", len(results))
	}
	action := results[0].Actions[0]
	if action.ID != "open_tool" || action.Payload["command"] != "open_network_monitor" {
		t.Fatalf("expected network monitor open_tool action, got %#v", action)
	}
	if len(results[0].Actions) < 2 || results[0].Actions[1].Payload["command"] != "open_network_mini" {
		t.Fatalf("expected network monitor to expose mini-window action, got %#v", results[0].Actions)
	}
}

func TestNetworkMonitorMiniOpensCompactToolWindow(t *testing.T) {
	service := NewService()
	results := service.Search("net mini")
	if len(results) != 1 {
		t.Fatalf("expected one network mini result, got %d", len(results))
	}
	if results[0].ID != "network-mini" {
		t.Fatalf("expected network-mini result, got %#v", results[0])
	}
	action := results[0].Actions[0]
	if action.ID != "open_tool" || action.Payload["command"] != "open_network_mini" {
		t.Fatalf("expected network mini open_tool action, got %#v", action)
	}
}

func TestCustomLaunchPluginOpensSettingsManager(t *testing.T) {
	service := NewService()
	results := service.Search("launch code")
	if len(results) != 1 {
		t.Fatalf("expected one custom launch manager result, got %#v", results)
	}
	if results[0].ID != "custom-launch-manager" {
		t.Fatalf("expected custom launch manager result, got %#v", results[0])
	}
	if err := contracts.ValidateActionSurface(results[0]); err != nil {
		t.Fatalf("invalid action surface: %v", err)
	}
	action := results[0].Actions[0]
	if action.ID != "open_tool" || action.Payload["command"] != "open_settings" {
		t.Fatalf("expected settings open_tool action, got %#v", action)
	}
	for _, action := range results[0].Actions {
		if action.Kind == contracts.ActionOpenParent || action.Label == "打开文件" || action.Label == "打开所在文件夹" {
			t.Fatalf("custom launch manager should not expose file-only action: %#v", action)
		}
	}
	if !strings.Contains(joinResultText(results), "code") {
		t.Fatalf("query should be reflected in preview text: %s", joinResultText(results))
	}
}

func TestCaptureOverlayOpensFromShotQuery(t *testing.T) {
	service := NewService()
	results := service.Search("shot")
	if len(results) < 1 || results[0].ID != "capture-overlay" {
		t.Fatalf("expected capture overlay first, got %#v", results)
	}
	action := results[0].Actions[0]
	if action.ID != "open_tool" || action.Payload["command"] != "open_capture_overlay" {
		t.Fatalf("expected capture overlay open_tool action, got %#v", action)
	}
}

func TestSystemCommandsOrderIsDeterministic(t *testing.T) {
	service := NewService()
	wantIDs := []string{"system-lock", "system-sleep", "system-empty", "system-shutdown", "system-restart"}
	for range 20 {
		results := service.Search("sys")
		if len(results) != len(wantIDs) {
			t.Fatalf("expected %d system commands, got %d", len(wantIDs), len(results))
		}
		for i, want := range wantIDs {
			if results[i].ID != want {
				t.Fatalf("index %d: got %q, want %q", i, results[i].ID, want)
			}
		}
	}
}

func TestTimestampPluginSupports13DigitMilliseconds(t *testing.T) {
	service := NewService()
	results := service.Search("ts 1710000000123")
	if len(results) == 0 {
		t.Fatal("expected millisecond timestamp result")
	}
	joined := joinResultText(results)
	if !strings.Contains(joined, "2024-03-") || !strings.Contains(joined, ".123") {
		t.Fatalf("expected 13-digit ms timestamp formatted with .123, got:\n%s", joined)
	}
}

func TestBase64PluginSupportsURLSafeAndUnpadded(t *testing.T) {
	service := NewService()
	// Unpadded standard base64 of "hello" is "aGVsbG8"
	unpadded := joinResultText(service.Search("base64 aGVsbG8"))
	if !strings.Contains(unpadded, "解码结果: hello") {
		t.Fatalf("expected unpadded base64 decode, got:\n%s", unpadded)
	}
	// URL-safe unpadded base64 of "hello?world/1+2" is "aGVsbG8_d29ybGQvMSsy"
	urlSafe := joinResultText(service.Search("base64 aGVsbG8_d29ybGQvMSsy"))
	if !strings.Contains(urlSafe, "解码结果: hello?world/1+2") {
		t.Fatalf("expected URL-safe unpadded base64 decode, got:\n%s", urlSafe)
	}
}

func TestImplicitMathExpressionEvaluatesWithoutKeyword(t *testing.T) {
	service := NewService()
	results := service.Search("12*(8+3)")
	if len(results) == 0 || results[0].ID != "calc-result" || !strings.Contains(results[0].Title, "132") {
		t.Fatalf("expected implicit math result 132, got %#v", results)
	}
	// Plain date must NOT evaluate as subtraction.
	dateResults := service.Search("2026-03-01")
	for _, r := range dateResults {
		if r.ID == "calc-result" {
			t.Fatalf("date query should not trigger implicit calculator: %#v", r)
		}
	}
	// Disabled calculator must NOT fire implicit math.
	service.ApplyEnabled(map[string]bool{"calculator": false})
	disabledResults := service.Search("12*(8+3)")
	for _, r := range disabledResults {
		if r.ID == "calc-result" {
			t.Fatalf("disabled calculator should not trigger implicit math: %#v", r)
		}
	}
}

func joinResultText(results []contracts.SearchResult) string {
	var builder strings.Builder
	for _, result := range results {
		builder.WriteString(result.Title)
		builder.WriteString("\n")
		builder.WriteString(result.Detail)
		builder.WriteString("\n")
		builder.WriteString(result.Preview.Text)
		builder.WriteString("\n")
	}
	return builder.String()
}
