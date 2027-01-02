package jsoncompare

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func TestCompareIgnoresObjectKeyOrder(t *testing.T) {
	result := CompareJSONText(CompareRequest{
		LeftText:       `{"b":2,"a":1}`,
		RightText:      `{"a":1,"b":2}`,
		SortKeys:       true,
		MaxReportItems: 500,
	})

	if !result.OK {
		t.Fatalf("expected ok result, got error %q", result.Error)
	}
	if len(result.Differences) != 0 || result.TotalDifferences != 0 {
		t.Fatalf("expected no differences, got %#v (total=%d)", result.Differences, result.TotalDifferences)
	}
	if result.Summary != "两个 JSON 语义一致" {
		t.Fatalf("unexpected summary: %s", result.Summary)
	}
	if !strings.Contains(result.UnifiedDiff, "没有行差异") {
		t.Fatalf("expected no line diff marker, got %q", result.UnifiedDiff)
	}
}

func TestCompareReportsAddedRemovedAndChangedPaths(t *testing.T) {
	left := `{"name":"same","meta":{"enabled":true,"drop":1},"items":[1,2]}`
	right := `{"name":"same","meta":{"enabled":true,"add":2},"items":[1,3,4]}`

	result := CompareJSONText(CompareRequest{LeftText: left, RightText: right, SortKeys: true})

	if !result.OK {
		t.Fatalf("expected ok result, got error %q", result.Error)
	}
	if result.Summary != "发现 4 处差异：新增 2，删除 1，变更 1" {
		t.Fatalf("unexpected summary: %s", result.Summary)
	}
	for _, expected := range []string{
		"- $.meta.drop: 1",
		"+ $.meta.add: 2",
		"~ $.items[1]: 2 -> 3",
		"+ $.items[2]: 4",
	} {
		if !strings.Contains(result.Report, expected) {
			t.Fatalf("expected report to contain %q, got:\n%s", expected, result.Report)
		}
	}
	if result.Added != 2 || result.Removed != 1 || result.Changed != 1 || result.TotalDifferences != 4 {
		t.Fatalf("unexpected counters: added=%d removed=%d changed=%d total=%d", result.Added, result.Removed, result.Changed, result.TotalDifferences)
	}
}

func TestCompareNumericEquivalenceAndArbitraryPrecision(t *testing.T) {
	// 1 == 1.0 == 1e0 == 1.000; -0 == 0
	eq := CompareJSONText(CompareRequest{
		LeftText:  `{"a":1,"b":1.0,"c":-0,"d":1500,"e":1e99999999}`,
		RightText: `{"a":1.0,"b":1e0,"c":0.0,"d":1.5e3,"e":1.0e99999999}`,
	})
	if !eq.OK || eq.TotalDifferences != 0 {
		t.Fatalf("expected numerically equal JSONs to match, got ok=%v diffs=%+v", eq.OK, eq.Differences)
	}

	// Arbitrary precision beyond float64 53-bit mantissa must NOT falsely match
	prec := CompareJSONText(CompareRequest{
		LeftText:  `{"id":9007199254740993,"tiny":1.00000000000000000001}`,
		RightText: `{"id":9007199254740992,"tiny":1}`,
	})
	if !prec.OK || prec.TotalDifferences != 2 {
		t.Fatalf("expected 2 precision diffs, got ok=%v total=%d diffs=%+v", prec.OK, prec.TotalDifferences, prec.Differences)
	}
}

func TestCompareReturnsParseErrorWithUntrimmedLineAndColumn(t *testing.T) {
	// Leading blank lines and spaces must NOT shift reported line/column!
	badRight := "\n\n    {\"bad\": }"
	result := CompareJSONText(CompareRequest{
		LeftText:  `{"ok": true}`,
		RightText: badRight,
		SortKeys:  true,
	})

	if result.OK {
		t.Fatalf("expected parse failure")
	}
	if result.Summary != "解析失败" {
		t.Fatalf("unexpected summary: %s", result.Summary)
	}
	if !strings.Contains(result.Error, "右侧 JSON 解析失败") {
		t.Fatalf("expected right-side parse error, got %q", result.Error)
	}
	if !strings.Contains(result.Error, "第 3 行，第 13 列") {
		t.Fatalf("expected untrimmed line 3 col 13, got %q", result.Error)
	}
	if len(result.Diagnostics) == 0 || result.Diagnostics[0].Side != "right" || result.Diagnostics[0].Line != 3 || result.Diagnostics[0].Column != 13 {
		t.Fatalf("unexpected structured diagnostics: %+v", result.Diagnostics)
	}
}

func TestCompareDetectsDuplicateObjectKeys(t *testing.T) {
	left := "{\n  \"a\": 1,\n  \"b\": 2,\n  \"a\": 3\n}"
	right := "{\n  \"a\": 3,\n  \"b\": 2\n}"

	res := CompareJSONText(CompareRequest{
		LeftText:  left,
		RightText: right,
	})
	if !res.OK {
		t.Fatalf("expected duplicate-key JSON to parse with warning, got error %q", res.Error)
	}
	if res.TotalDifferences != 0 {
		t.Fatalf("expected last-write-wins match (0 diffs), got %+v", res.Differences)
	}
	if len(res.Warnings) != 1 {
		t.Fatalf("expected 1 duplicate key warning, got %+v", res.Warnings)
	}
	if !strings.Contains(res.Warnings[0], "$.a") || !strings.Contains(res.Warnings[0], "第 4 行") {
		t.Fatalf("unexpected duplicate key warning: %q", res.Warnings[0])
	}
	if len(res.Diagnostics) != 1 || res.Diagnostics[0].Severity != "warning" || res.Diagnostics[0].Side != "left" || res.Diagnostics[0].Line != 4 {
		t.Fatalf("unexpected diagnostics: %+v", res.Diagnostics)
	}
}

func TestCompareIgnoreArrayOrderTrueMultiset(t *testing.T) {
	// Equal bags with nested objects, nested arrays, and numeric equivalence
	same := CompareJSONText(CompareRequest{
		LeftText:         `{"tags":["b","a","c"],"items":[{"k":1.0,"sub":[2,1]},{"k":2}]}`,
		RightText:        `{"tags":["c","a","b"],"items":[{"k":2},{"sub":[1,2],"k":1e0}]}`,
		IgnoreArrayOrder: true,
	})
	if !same.OK || same.TotalDifferences != 0 {
		t.Fatalf("expected 0 diffs for equal multiset arrays, got ok=%v diffs=%+v", same.OK, same.Differences)
	}

	// Multiplicities must be respected: [1,1,2] vs [1,2,2] -> 1 removed (1), 1 added (2)
	mult := CompareJSONText(CompareRequest{
		LeftText:         `[1, 1, 2]`,
		RightText:        `[1, 2, 2]`,
		IgnoreArrayOrder: true,
	})
	if !mult.OK || mult.Removed != 1 || mult.Added != 1 || mult.Changed != 0 {
		t.Fatalf("expected 1 removed and 1 added for multiset mismatch, got +%d/-%d/~%d diffs=%+v", mult.Added, mult.Removed, mult.Changed, mult.Differences)
	}

	// Non-matching element should NOT create bogus shifted positional mutations
	// [1, 2, 3] vs [1, 4, 3] -> removed 2, added 4 (not 2->3 and 3->4!)
	sub := CompareJSONText(CompareRequest{
		LeftText:         `[1, 2, 3]`,
		RightText:        `[1, 4, 3]`,
		IgnoreArrayOrder: true,
	})
	if !sub.OK || sub.Removed != 1 || sub.Added != 1 || sub.Changed != 0 {
		t.Fatalf("expected exact bag symmetric difference (removed=1 added=1 changed=0), got %+v", sub.Differences)
	}
	if fmt.Sprint(sub.Differences[0].Left) != "2" || fmt.Sprint(sub.Differences[1].Right) != "4" {
		t.Fatalf("unexpected bag difference values: %+v", sub.Differences)
	}
}

func TestBuildJSONPatchRFC6902(t *testing.T) {
	left := `{"keep":1,"a/b~c":"old","drop":true,"nullify":"x","zeroify":9,"falsify":true,"arr":[1,2,3,4]}`
	right := `{"keep":1.0,"a/b~c":"new","add":"v","nullify":null,"zeroify":0,"falsify":false,"arr":[1,20]}`

	patchText, err := BuildJSONPatch(left, right)
	if err != nil {
		t.Fatalf("BuildJSONPatch error: %v", err)
	}
	var ops []map[string]any
	if err := json.Unmarshal([]byte(patchText), &ops); err != nil {
		t.Fatalf("invalid patch JSON: %v\n%s", err, patchText)
	}
	// Verify JSON Pointer escaping and explicit null/0/false values
	foundEscaped := false
	foundNull := false
	foundFalse := false
	foundZero := false
	for _, op := range ops {
		path := op["path"].(string)
		if path == "/a~1b~0c" && op["op"] == "replace" {
			foundEscaped = true
		}
		if path == "/nullify" {
			if _, ok := op["value"]; !ok || op["value"] != nil {
				t.Fatalf("expected explicit null value on /nullify, got %+v", op)
			}
			foundNull = true
		}
		if path == "/falsify" {
			if v, ok := op["value"]; !ok || v != false {
				t.Fatalf("expected explicit false value on /falsify, got %+v", op)
			}
			foundFalse = true
		}
		if path == "/zeroify" {
			if _, ok := op["value"]; !ok {
				t.Fatalf("expected explicit 0 value on /zeroify, got %+v", op)
			}
			foundZero = true
		}
		if op["op"] == "remove" {
			if _, hasVal := op["value"]; hasVal {
				t.Fatalf("remove op must not have value field: %+v", op)
			}
		}
	}
	if !foundEscaped || !foundNull || !foundFalse || !foundZero {
		t.Fatalf("missing expected RFC 6902 patch ops (escaped=%v null=%v false=%v zero=%v):\n%s", foundEscaped, foundNull, foundFalse, foundZero, patchText)
	}

	// Apply patch mathematically and assert exact semantic equality with right!
	leftVal, _ := parseJSONText(left, "L")
	rightVal, _ := parseJSONText(right, "R")
	applied, err := applyTestJSONPatch(leftVal, ops)
	if err != nil {
		t.Fatalf("applyTestJSONPatch failed: %v\npatch:\n%s", err, patchText)
	}
	if !valuesEqual(applied, rightVal, false) {
		t.Fatalf("patched result does not match right:\ngot:  %s\nwant: %s", marshalCompact(applied), marshalCompact(rightVal))
	}
}

func applyTestJSONPatch(doc any, ops []map[string]any) (any, error) {
	// Re-decode values via parseJSONText so numbers are json.Number consistently.
	for _, op := range ops {
		kind := op["op"].(string)
		path := op["path"].(string)
		var val any
		if rawVal, hasVal := op["value"]; hasVal {
			b, _ := json.Marshal(rawVal)
			var err error
			val, err = parseJSONText(string(b), "val")
			if err != nil {
				return nil, err
			}
		}
		if path == "" {
			if kind == "replace" || kind == "add" {
				doc = val
			}
			continue
		}
		parts := strings.Split(path[1:], "/")
		for i := range parts {
			parts[i] = strings.ReplaceAll(strings.ReplaceAll(parts[i], "~1", "/"), "~0", "~")
		}
		parent := doc
		for _, tok := range parts[:len(parts)-1] {
			switch p := parent.(type) {
			case map[string]any:
				parent = p[tok]
			case []any:
				idx, _ := strconv.Atoi(tok)
				parent = p[idx]
			}
		}
		last := parts[len(parts)-1]
		switch p := parent.(type) {
		case map[string]any:
			switch kind {
			case "add", "replace":
				p[last] = val
			case "remove":
				delete(p, last)
			}
		case []any:
			idx, _ := strconv.Atoi(last)
			switch kind {
			case "replace":
				p[idx] = val
			case "remove":
				updated := append(append([]any{}, p[:idx]...), p[idx+1:]...)
				doc = setAtParent(doc, parts[:len(parts)-1], updated)
			case "add":
				updated := make([]any, 0, len(p)+1)
				updated = append(updated, p[:idx]...)
				updated = append(updated, val)
				updated = append(updated, p[idx:]...)
				doc = setAtParent(doc, parts[:len(parts)-1], updated)
			}
		}
	}
	return doc, nil
}

func setAtParent(doc any, parts []string, newVal any) any {
	if len(parts) == 0 {
		return newVal
	}
	cur := doc
	for _, tok := range parts[:len(parts)-1] {
		switch p := cur.(type) {
		case map[string]any:
			cur = p[tok]
		case []any:
			idx, _ := strconv.Atoi(tok)
			cur = p[idx]
		}
	}
	last := parts[len(parts)-1]
	switch p := cur.(type) {
	case map[string]any:
		p[last] = newVal
	case []any:
		idx, _ := strconv.Atoi(last)
		p[idx] = newVal
	}
	return doc
}

func TestLocatePathLine(t *testing.T) {
	src := "{\n  \"app\": \"Fancun\",\n  \"bad-key\": 1,\n  \"window\": {\n    \"width\": 1200,\n    \"items\": [\n      \"a\",\n      \"b\"\n    ]\n  }\n}"
	cases := map[string]int{
		"$":               1,
		"$.app":           2,
		`$["bad-key"]`:    3,
		"$.window.width":  5,
		"$.window.items[1]": 8,
		"$.missing":       0,
	}
	for path, want := range cases {
		if got := LocatePathLine(src, path); got != want {
			t.Fatalf("LocatePathLine(%q) = %d, want %d", path, got, want)
		}
	}
}

func TestCompareFormatsNonIdentifierObjectPath(t *testing.T) {
	result := CompareJSONText(CompareRequest{
		LeftText:  `{"bad-key":1}`,
		RightText: `{"bad-key":2}`,
		SortKeys:  true,
	})

	if !result.OK {
		t.Fatalf("expected ok result, got error %q", result.Error)
	}
	if !strings.Contains(result.Report, `~ $["bad-key"]: 1 -> 2`) {
		t.Fatalf("expected quoted path, got:\n%s", result.Report)
	}
}

func TestFormatAndMinifyPreserveOrderAndReportUntrimmedErrors(t *testing.T) {
	svc := NewService()
	result := svc.Format(FormatRequest{
		Text:     `{"b":2,"a":1}`,
		SortKeys: false,
		Label:    "左侧 JSON",
	})

	if !result.OK {
		t.Fatalf("expected ok format, got error %q", result.Error)
	}
	if !strings.Contains(result.Text, `"b": 2`) || !strings.Contains(result.Text, `"a": 1`) {
		t.Fatalf("unexpected formatted text: %s", result.Text)
	}
	if strings.Index(result.Text, `"b": 2`) > strings.Index(result.Text, `"a": 1`) {
		t.Fatalf("expected original key order when sortKeys is false, got:\n%s", result.Text)
	}

	minRes := svc.Minify(FormatRequest{
		Text:     "{\n  \"b\": 2,\n  \"a\": 1\n}",
		SortKeys: false,
		Label:    "左侧 JSON",
	})
	if !minRes.OK || minRes.Text != `{"b":2,"a":1}` {
		t.Fatalf("unexpected minify result: %+v", minRes)
	}

	bad := svc.Format(FormatRequest{Text: "\n\n  {invalid}", Label: "左侧 JSON"})
	if bad.OK || !strings.Contains(bad.Error, "第 3 行") {
		t.Fatalf("expected untrimmed line 3 format error, got %+v", bad)
	}
}

func TestCompareSkipsLargeUnifiedDiffButKeepsSemanticReport(t *testing.T) {
	leftItems := make([]string, 1100)
	rightItems := make([]string, 1100)
	for index := range leftItems {
		leftItems[index] = fmt.Sprintf("%d", index)
		rightItems[index] = fmt.Sprintf("%d", index)
	}
	rightItems[len(rightItems)-1] = "999999"

	result := CompareJSONText(CompareRequest{
		LeftText:  "[" + strings.Join(leftItems, ",") + "]",
		RightText: "[" + strings.Join(rightItems, ",") + "]",
		SortKeys:  true,
	})

	if !result.OK {
		t.Fatalf("expected ok result, got %q", result.Error)
	}
	if !result.DiffTruncated {
		t.Fatalf("expected large unified diff to be skipped")
	}
	if !strings.Contains(result.UnifiedDiff, "行级 diff 已跳过") {
		t.Fatalf("expected skip message, got %q", result.UnifiedDiff)
	}
	if result.Changed != 1 || result.TotalDifferences != 1 || !strings.Contains(result.Report, "~ $[1099]: 1099 -> 999999") {
		t.Fatalf("expected semantic report to remain useful, changed=%d total=%d report=%q", result.Changed, result.TotalDifferences, result.Report)
	}
	if !strings.Contains(result.PerformanceNote, "行级 diff") {
		t.Fatalf("expected performance note, got %q", result.PerformanceNote)
	}
}

func TestCompareTruncatesHugeFormattedPreview(t *testing.T) {
	largeValue := strings.Repeat("x", maxFormattedPreviewBytes+4096)
	payload := fmt.Sprintf(`{"payload":%q}`, largeValue)

	result := CompareJSONText(CompareRequest{
		LeftText:  payload,
		RightText: payload,
		SortKeys:  true,
	})

	if !result.OK {
		t.Fatalf("expected ok result, got %q", result.Error)
	}
	if !result.FormattedTruncated {
		t.Fatalf("expected formatted preview to be truncated")
	}
	if !strings.Contains(result.LeftFormatted, "已截断格式化预览") || !strings.Contains(result.RightFormatted, "已截断格式化预览") {
		t.Fatalf("expected truncation marker in previews")
	}
	if result.DiffTruncated {
		t.Fatalf("identical truncated previews should not need diff truncation")
	}
	if result.Summary != "两个 JSON 语义一致" {
		t.Fatalf("unexpected semantic summary: %s", result.Summary)
	}
}

func TestCompareTruncatesReturnedDifferencesButKeepsCounters(t *testing.T) {
	leftItems := make([]string, maxReturnedDifferences+250)
	rightItems := make([]string, maxReturnedDifferences+250)
	for index := range leftItems {
		leftItems[index] = fmt.Sprintf("%d", index)
		rightItems[index] = fmt.Sprintf("%d", index+100000)
	}

	result := CompareJSONText(CompareRequest{
		LeftText:       "[" + strings.Join(leftItems, ",") + "]",
		RightText:      "[" + strings.Join(rightItems, ",") + "]",
		SortKeys:       true,
		MaxReportItems: 10,
	})

	if !result.OK {
		t.Fatalf("expected ok result, got %q", result.Error)
	}
	if !result.DifferencesTruncated {
		t.Fatalf("expected returned differences to be truncated")
	}
	if len(result.Differences) != maxReturnedDifferences {
		t.Fatalf("expected %d returned differences, got %d", maxReturnedDifferences, len(result.Differences))
	}
	wantTotal := maxReturnedDifferences + 250
	if result.Changed != wantTotal || result.TotalDifferences != wantTotal || result.Added+result.Removed+result.Changed != wantTotal {
		t.Fatalf("expected full changed/total counter %d, got changed=%d total=%d", wantTotal, result.Changed, result.TotalDifferences)
	}
	if !strings.Contains(result.Summary, fmt.Sprintf("发现 %d 处差异", wantTotal)) {
		t.Fatalf("expected full count summary, got %q", result.Summary)
	}
	if !strings.Contains(result.PerformanceNote, "差异明细") {
		t.Fatalf("expected differences truncation note, got %q", result.PerformanceNote)
	}
}
