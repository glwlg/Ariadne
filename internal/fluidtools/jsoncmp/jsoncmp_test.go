package jsoncmp

import (
	"encoding/json"
	"strings"
	"testing"

	"fancun/internal/jsoncompare"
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

func TestControllerActions(t *testing.T) {
	var copied string
	deps := Deps{
		Compare: jsoncompare.NewService(),
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	}

	content, refresh := NewContent(deps)
	if content == nil || refresh == nil {
		t.Fatal("NewContent returned nil content or refresh")
	}
	refresh()

	ctrl := newController(deps)
	ctrl.leftProp.Set(`{"b":1,"a":"hello"}`)
	ctrl.rightProp.Set(`{"a":"world","c":true}`)

	ctrl.compare()
	rows := ctrl.diffsProp.Get()
	if len(rows) != 3 {
		t.Fatalf("expected 3 differences, got %d: %+v", len(rows), rows)
	}

	ctrl.formatSide(true)
	if !strings.Contains(ctrl.leftProp.Get(), "\n") {
		t.Fatalf("expected formatted multiline JSON on left, got %q", ctrl.leftProp.Get())
	}

	prevLeft := ctrl.leftProp.Get()
	prevRight := ctrl.rightProp.Get()
	ctrl.swapSides()
	if ctrl.leftProp.Get() != prevRight || ctrl.rightProp.Get() != prevLeft {
		t.Fatal("swapSides did not swap left and right JSON")
	}

	ctrl.copySummary()
	if !strings.Contains(copied, "发现") {
		t.Fatalf("expected diff summary copied, got %q", copied)
	}

	ctrl.clearAll()
	if ctrl.leftProp.Get() != "" || ctrl.rightProp.Get() != "" || len(ctrl.diffsProp.Get()) != 0 {
		t.Fatal("clearAll did not reset state")
	}

	// Parse error handling
	ctrl.leftProp.Set(`{invalid`)
	ctrl.rightProp.Set(`{}`)
	ctrl.compare()
	if ctrl.statusBadge.Get() != "解析失败" {
		t.Fatalf("expected parse failure badge, got %q", ctrl.statusBadge.Get())
	}
}
