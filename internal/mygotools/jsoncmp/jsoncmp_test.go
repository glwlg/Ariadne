package jsoncmp

import (
	"encoding/json"
	"strings"
	"testing"

	"fancun/internal/jsoncompare"

	"github.com/egoist/mygo/ui"
)

func TestClassifyKindAndBuildDiffRows(t *testing.T) {
	diffs := []jsoncompare.Difference{
		{Kind: "added", Path: "$.extra", Right: true},
		{Kind: "removed", Path: "$.old", Left: "legacy"},
		{Kind: "changed", Path: "$.name", Left: "a", Right: "b"},
		{Kind: "changed", Path: "$.version", Left: "1.0", Right: json.Number("2")},
	}

	rows := buildDiffRows(diffs)
	if len(rows) != 4 {
		t.Fatalf("expected 4 diff rows, got %d", len(rows))
	}
	if rows[0].Kind != "added" || rows[0].LeftValue != "-" || rows[0].RightValue != "true" {
		t.Fatalf("unexpected added row: %+v", rows[0])
	}
	if rows[1].Kind != "removed" || rows[1].LeftValue != `"legacy"` || rows[1].RightValue != "-" {
		t.Fatalf("unexpected removed row: %+v", rows[1])
	}
	if rows[2].Kind != "changed" || rows[2].LeftValue != `"a"` || rows[2].RightValue != `"b"` {
		t.Fatalf("unexpected changed row: %+v", rows[2])
	}
	if rows[3].Kind != "type" || kindLabel(rows[3].Kind) != "类型" {
		t.Fatalf("expected type diff row, got %+v", rows[3])
	}
}

func TestNormalizeArraysAndParseUnifiedDiff(t *testing.T) {
	left, ok := normalizeArraysInJSON(`{"tags":["b","a","c"],"items":[{"k":2},{"k":1}]}`)
	if !ok {
		t.Fatal("expected normalizeArraysInJSON to succeed on left")
	}
	right, ok := normalizeArraysInJSON(`{"tags":["c","a","b"],"items":[{"k":1},{"k":2}]}`)
	if !ok {
		t.Fatal("expected normalizeArraysInJSON to succeed on right")
	}
	res := jsoncompare.NewService().Compare(jsoncompare.CompareRequest{
		LeftText:  left,
		RightText: right,
		SortKeys:  true,
	})
	if !res.OK || len(res.Differences) != 0 {
		t.Fatalf("expected zero diffs after array normalization, got ok=%v diffs=%+v", res.OK, res.Differences)
	}

	lines := parseUnifiedDiff("--- left.json\n+++ right.json\n@@\n {\n-  \"a\": 1\n+  \"a\": 2\n }\n")
	if len(lines) != 7 {
		t.Fatalf("expected 7 unified lines, got %d: %+v", len(lines), lines)
	}
	if lines[0].Kind != "meta" || lines[4].Kind != "removed" || lines[5].Kind != "added" {
		t.Fatalf("unexpected unified line kinds: %+v", lines)
	}
}

func TestNewViewAndControllerActions(t *testing.T) {
	var copied string
	deps := Deps{
		Compare: jsoncompare.NewService(),
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	}

	content, bindWindow, refresh, cleanup := NewView(deps)
	if content == nil || bindWindow == nil || refresh == nil || cleanup == nil {
		t.Fatal("NewView returned nil callback or content")
	}
	bindWindow(nil)
	refresh()
	cleanup()
	cleanup() // idempotent

	ctrl := newController(deps)
	ctrl.leftText = `{"b":1,"a":"hello","arr":[2,1]}`
	ctrl.rightText = `{"a":"world","c":true,"arr":[1,2]}`

	ctrl.compare(true)
	if len(ctrl.diffRows) != 5 {
		t.Fatalf("expected 5 differences (a, b, c, arr[0], arr[1]), got %d: %+v", len(ctrl.diffRows), ctrl.diffRows)
	}

	ctrl.ignoreArrayOrder = true
	ctrl.compare(false)
	if len(ctrl.diffRows) != 3 {
		t.Fatalf("expected 3 differences when ignoring array order, got %d: %+v", len(ctrl.diffRows), ctrl.diffRows)
	}

	ctrl.formatBoth()
	if !strings.Contains(ctrl.leftText, "\n") || !strings.Contains(ctrl.rightText, "\n") {
		t.Fatalf("expected formatted multiline JSON on both sides, got left=%q right=%q", ctrl.leftText, ctrl.rightText)
	}

	prevLeft := ctrl.leftText
	prevRight := ctrl.rightText
	ctrl.swapSides()
	if ctrl.leftText != prevRight || ctrl.rightText != prevLeft {
		t.Fatal("swapSides did not swap left and right JSON")
	}

	ctrl.copySummary()
	if !strings.Contains(copied, "发现") {
		t.Fatalf("expected diff summary copied, got %q", copied)
	}

	ctrl.clearAll()
	if ctrl.leftText != "" || ctrl.rightText != "" || len(ctrl.diffRows) != 0 {
		t.Fatal("clearAll did not reset state")
	}

	ctrl.loadSample()
	if ctrl.leftText == "" || len(ctrl.diffRows) == 0 {
		t.Fatal("loadSample did not restore sample comparison")
	}

	ctrl.leftText = `{invalid`
	ctrl.rightText = `{}`
	ctrl.compare(true)
	if ctrl.statusBadge != "解析失败" {
		t.Fatalf("expected parse failure badge, got %q", ctrl.statusBadge)
	}
}

func TestHeadlessRenderAndInteractions(t *testing.T) {
	var copied string
	ctrl := newController(Deps{
		Compare: jsoncompare.NewService(),
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1080, 760)
	for _, want := range []string{"JSON 对比与格式化", "格式化两侧", "忽略数组顺序", "左侧 JSON", "右侧 JSON", "语义差异", "规范化行差异"} {
		if !tt.HasText(want) {
			t.Fatalf("expected rendered text %q; got %q", want, tt.Texts())
		}
	}

	if err := tt.Click("规范化行差异"); err != nil {
		t.Fatalf("failed to click line diff tab: %v", err)
	}
	if ctrl.activeTab != 1 || !tt.HasText("复制行差异") {
		t.Fatalf("expected line diff tab active, tab=%d texts=%q", ctrl.activeTab, tt.Texts())
	}

	if err := tt.Click("复制差异摘要"); err != nil {
		t.Fatalf("failed to click copy summary: %v", err)
	}
	if !strings.Contains(copied, "发现") {
		t.Fatalf("expected copied summary, got %q", copied)
	}
	if !tt.HasText("已复制差异摘要到剪贴板") {
		t.Fatalf("expected toast feedback after copy, got %q", tt.Texts())
	}

	if err := tt.Click("清空"); err != nil {
		t.Fatalf("failed to click clear: %v", err)
	}
	if ctrl.leftText != "" || ctrl.rightText != "" {
		t.Fatal("expected clear button to empty both editors")
	}

	if err := tt.Click("示例"); err != nil {
		t.Fatalf("failed to click sample: %v", err)
	}
	if ctrl.leftText == "" || len(ctrl.diffRows) == 0 {
		t.Fatal("expected sample button to restore sample JSON and diff rows")
	}
}
