package jsoncompare

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

const (
	defaultMaxReportItems     = 500
	maxReturnedDifferences    = 2000
	maxFormattedPreviewBytes  = 240 * 1024
	maxUnifiedDiffLineProduct = 900000
)

var jsonDecoderPool = sync.Pool{
	New: func() any {
		return jsontext.NewDecoder(strings.NewReader(""))
	},
}

type Difference struct {
	Kind  string      `json:"kind"`
	Path  string      `json:"path"`
	Left  interface{} `json:"left,omitempty"`
	Right interface{} `json:"right,omitempty"`
}

type CompareRequest struct {
	LeftText       string `json:"leftText"`
	RightText      string `json:"rightText"`
	SortKeys       bool   `json:"sortKeys"`
	MaxReportItems int    `json:"maxReportItems"`
}

type CompareResult struct {
	OK                   bool         `json:"ok"`
	Summary              string       `json:"summary"`
	Differences          []Difference `json:"differences"`
	Report               string       `json:"report"`
	UnifiedDiff          string       `json:"unifiedDiff"`
	LeftFormatted        string       `json:"leftFormatted"`
	RightFormatted       string       `json:"rightFormatted"`
	DiffTruncated        bool         `json:"diffTruncated"`
	DifferencesTruncated bool         `json:"differencesTruncated"`
	FormattedTruncated   bool         `json:"formattedTruncated"`
	PerformanceNote      string       `json:"performanceNote,omitempty"`
	Error                string       `json:"error,omitempty"`
	Added                int          `json:"added"`
	Removed              int          `json:"removed"`
	Changed              int          `json:"changed"`
}

type FormatRequest struct {
	Text     string `json:"text"`
	SortKeys bool   `json:"sortKeys"`
	Label    string `json:"label"`
}

type FormatResult struct {
	OK    bool   `json:"ok"`
	Text  string `json:"text"`
	Error string `json:"error,omitempty"`
}

type Service struct{}

func NewService() *Service {
	return &Service{}
}

func (s *Service) Compare(request CompareRequest) CompareResult {
	return CompareJSONText(request)
}

func (s *Service) Format(request FormatRequest) FormatResult {
	label := strings.TrimSpace(request.Label)
	if label == "" {
		label = "JSON"
	}
	if !request.SortKeys {
		raw := strings.TrimSpace(request.Text)
		if raw == "" {
			return FormatResult{OK: false, Error: fmt.Sprintf("%s 不能为空", label)}
		}
		// Validate & indent directly via jsontext without full any-tree decode.
		val := jsontext.Value(append([]byte(nil), raw...))
		if err := val.Indent(jsontext.WithIndent("  ")); err != nil {
			// Fall back to parseJSONText for consistent error/trailing-token reporting.
			if _, parseErr := parseJSONText(request.Text, label); parseErr != nil {
				return FormatResult{OK: false, Error: parseErr.Error()}
			}
			return FormatResult{OK: false, Error: jsonParseError(raw, label, err).Error()}
		}
		return FormatResult{OK: true, Text: string(val)}
	}
	parsed, err := parseJSONText(request.Text, label)
	if err != nil {
		return FormatResult{OK: false, Error: err.Error()}
	}
	formatted, err := formatJSONText(request.Text, parsed, true)
	if err != nil {
		return FormatResult{OK: false, Error: err.Error()}
	}
	return FormatResult{OK: true, Text: formatted}
}

func CompareJSONText(request CompareRequest) CompareResult {
	maxItems := request.MaxReportItems
	if maxItems <= 0 {
		maxItems = defaultMaxReportItems
	}

	leftValue, err := parseJSONText(request.LeftText, "左侧 JSON")
	if err != nil {
		return parseErrorResult(err)
	}
	rightValue, err := parseJSONText(request.RightText, "右侧 JSON")
	if err != nil {
		return parseErrorResult(err)
	}

	differences := compareValues(leftValue, rightValue, "$")
	leftFormatted, leftPreviewTruncated := formatJSONPreview(request.LeftText, leftValue, request.SortKeys)
	rightFormatted, rightPreviewTruncated := formatJSONPreview(request.RightText, rightValue, request.SortKeys)
	unifiedDiff, diffTruncated := buildUnifiedDiff(leftFormatted, rightFormatted)
	formattedTruncated := leftPreviewTruncated || rightPreviewTruncated
	added, removed, changed := countDifferences(differences)
	summary := buildSummaryCounts(len(differences), added, removed, changed)
	returnedDifferences, differencesTruncated := truncateDifferences(differences)
	performanceNote := buildPerformanceNote(formattedTruncated, diffTruncated, differencesTruncated)

	return CompareResult{
		OK:                   true,
		Summary:              summary,
		Differences:          returnedDifferences,
		Report:               buildDifferenceReport(differences, summary, maxItems),
		UnifiedDiff:          unifiedDiff,
		LeftFormatted:        leftFormatted,
		RightFormatted:       rightFormatted,
		DiffTruncated:        diffTruncated,
		DifferencesTruncated: differencesTruncated,
		FormattedTruncated:   formattedTruncated,
		PerformanceNote:      performanceNote,
		Added:                added,
		Removed:              removed,
		Changed:              changed,
	}
}

func parseErrorResult(err error) CompareResult {
	message := err.Error()
	return CompareResult{
		OK:          false,
		Summary:     "解析失败",
		Differences: []Difference{},
		Report:      message,
		Error:       message,
	}
}

func parseJSONText(text string, label string) (interface{}, error) {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return nil, fmt.Errorf("%s 不能为空", label)
	}

	dec := jsonDecoderPool.Get().(*jsontext.Decoder)
	dec.Reset(strings.NewReader(raw))
	defer func() {
		dec.Reset(strings.NewReader(""))
		jsonDecoderPool.Put(dec)
	}()

	value, err := decodeAnyValue(dec)
	if err != nil {
		return nil, jsonParseError(raw, label, err)
	}
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, fmt.Errorf("%s 解析失败: 包含多个 JSON 值", label)
		}
		return nil, jsonParseError(raw, label, err)
	}
	return value, nil
}

func decodeAnyValue(dec *jsontext.Decoder) (interface{}, error) {
	tok, err := dec.ReadToken()
	if err != nil {
		return nil, err
	}
	switch tok.Kind() {
	case 'n':
		return nil, nil
	case 't':
		return true, nil
	case 'f':
		return false, nil
	case '"':
		return tok.String(), nil
	case '0':
		return json.Number(tok.String()), nil
	case '[':
		arr := []interface{}{}
		for dec.PeekKind() != ']' {
			elem, err := decodeAnyValue(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, elem)
		}
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		return arr, nil
	case '{':
		obj := map[string]interface{}{}
		for dec.PeekKind() != '}' {
			keyTok, err := dec.ReadToken()
			if err != nil {
				return nil, err
			}
			key := keyTok.String()
			val, err := decodeAnyValue(dec)
			if err != nil {
				return nil, err
			}
			obj[key] = val
		}
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		return obj, nil
	default:
		return nil, fmt.Errorf("unexpected token %v", tok.Kind())
	}
}

func jsonParseError(raw string, label string, err error) error {
	var synErr *jsontext.SyntacticError
	if errors.As(err, &synErr) {
		line, column := lineColumn(raw, synErr.ByteOffset+1)
		return fmt.Errorf("%s 解析失败: 第 %d 行，第 %d 列，%s", label, line, column, err.Error())
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		line, column := lineColumn(raw, syntaxErr.Offset)
		return fmt.Errorf("%s 解析失败: 第 %d 行，第 %d 列，%s", label, line, column, err.Error())
	}
	return fmt.Errorf("%s 解析失败: %s", label, err.Error())
}

func lineColumn(raw string, offset int64) (int, int) {
	if offset < 1 {
		return 1, 1
	}
	line := 1
	column := 1
	for index, r := range raw {
		if int64(index) >= offset-1 {
			break
		}
		if r == '\n' {
			line++
			column = 1
			continue
		}
		column++
	}
	return line, column
}

func formatJSONText(raw string, value interface{}, sortKeys bool) (string, error) {
	if !sortKeys {
		trimmed := strings.TrimSpace(raw)
		val := jsontext.Value(append([]byte(nil), trimmed...))
		if err := val.Indent(jsontext.WithIndent("  ")); err == nil {
			return string(val), nil
		}
	}
	return marshalIndented(value)
}

func formatJSONPreview(raw string, value interface{}, sortKeys bool) (string, bool) {
	formatted, err := formatJSONText(raw, value, sortKeys)
	if err != nil {
		formatted = strings.TrimSpace(raw)
	}
	return truncatePreview(formatted, maxFormattedPreviewBytes)
}

func truncatePreview(text string, maxBytes int) (string, bool) {
	if len(text) <= maxBytes {
		return text, false
	}
	cut := maxBytes
	for cut > 0 && (text[cut]&0xC0) == 0x80 {
		cut--
	}
	if cut <= 0 {
		cut = maxBytes
	}
	return text[:cut] + fmt.Sprintf("\n\n... 已截断格式化预览，完整输入为 %d bytes", len(text)), true
}

func marshalIndented(value interface{}) (string, error) {
	raw, err := jsonv2.Marshal(value, jsonv2.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func buildSummaryCounts(total int, added int, removed int, changed int) string {
	if total == 0 {
		return "两个 JSON 语义一致"
	}
	return fmt.Sprintf("发现 %d 处差异：新增 %d，删除 %d，变更 %d", total, added, removed, changed)
}

func countDifferences(differences []Difference) (int, int, int) {
	added := 0
	removed := 0
	changed := 0
	for _, difference := range differences {
		switch difference.Kind {
		case "added":
			added++
		case "removed":
			removed++
		case "changed":
			changed++
		}
	}
	return added, removed, changed
}

func truncateDifferences(differences []Difference) ([]Difference, bool) {
	if len(differences) <= maxReturnedDifferences {
		return differences, false
	}
	return differences[:maxReturnedDifferences], true
}

func buildDifferenceReport(differences []Difference, summary string, maxItems int) string {
	if len(differences) == 0 {
		return "两个 JSON 语义一致。对象字段顺序不会被判定为差异。"
	}
	limit := maxItems
	if limit > len(differences) {
		limit = len(differences)
	}
	lines := make([]string, 0, limit+4)
	lines = append(lines, summary, "")
	for _, difference := range differences[:limit] {
		switch difference.Kind {
		case "added":
			lines = append(lines, fmt.Sprintf("+ %s: %s", difference.Path, summarizeValue(difference.Right, 160)))
		case "removed":
			lines = append(lines, fmt.Sprintf("- %s: %s", difference.Path, summarizeValue(difference.Left, 160)))
		default:
			lines = append(lines, fmt.Sprintf("~ %s: %s -> %s", difference.Path, summarizeValue(difference.Left, 160), summarizeValue(difference.Right, 160)))
		}
	}
	if remaining := len(differences) - limit; remaining > 0 {
		lines = append(lines, "", fmt.Sprintf("... 还有 %d 处差异未展示", remaining))
	}
	return strings.Join(lines, "\n")
}

func summarizeValue(value interface{}, limit int) string {
	text := marshalCompact(value)
	if len(text) <= limit {
		return text
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit-3]) + "..."
}

func marshalCompact(value interface{}) string {
	raw, err := jsonv2.Marshal(value, jsonv2.Deterministic(true))
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(raw)
}

func buildUnifiedDiff(leftFormatted string, rightFormatted string) (string, bool) {
	if leftFormatted == rightFormatted {
		return "(规范化格式后没有行差异)", false
	}
	leftLines := strings.Split(leftFormatted, "\n")
	rightLines := strings.Split(rightFormatted, "\n")
	if shouldSkipUnifiedDiff(leftLines, rightLines) {
		return fmt.Sprintf("行级 diff 已跳过：左侧 %d 行，右侧 %d 行，超过当前性能预算。语义差异统计和报告仍可用。", len(leftLines), len(rightLines)), true
	}
	ops := diffLines(leftLines, rightLines)
	lines := make([]string, 0, len(ops)+3)
	lines = append(lines, "--- left.json", "+++ right.json", "@@")
	lines = append(lines, ops...)
	return strings.Join(lines, "\n"), false
}

func shouldSkipUnifiedDiff(leftLines []string, rightLines []string) bool {
	if len(leftLines) == 0 || len(rightLines) == 0 {
		return false
	}
	return len(leftLines) > maxUnifiedDiffLineProduct/len(rightLines)
}

func buildPerformanceNote(formattedTruncated bool, diffTruncated bool, differencesTruncated bool) string {
	notes := []string{}
	if formattedTruncated {
		notes = append(notes, fmt.Sprintf("格式化预览已按 %d KiB 截断", maxFormattedPreviewBytes/1024))
	}
	if diffTruncated {
		notes = append(notes, "行级 diff 超过预算已跳过")
	}
	if differencesTruncated {
		notes = append(notes, fmt.Sprintf("差异明细已按 %d 条截断", maxReturnedDifferences))
	}
	if len(notes) == 0 {
		return ""
	}
	return strings.Join(notes, "；")
}

// diffLines trims common prefix/suffix and runs Myers O((N+M)*D) shortest-edit-script diff.
func diffLines(left []string, right []string) []string {
	prefix := 0
	for prefix < len(left) && prefix < len(right) && left[prefix] == right[prefix] {
		prefix++
	}
	lEnd := len(left)
	rEnd := len(right)
	for lEnd > prefix && rEnd > prefix && left[lEnd-1] == right[rEnd-1] {
		lEnd--
		rEnd--
	}

	out := make([]string, 0, len(left)+len(right))
	for i := 0; i < prefix; i++ {
		out = append(out, " "+left[i])
	}
	if lEnd > prefix || rEnd > prefix {
		out = append(out, myersDiff(left[prefix:lEnd], right[prefix:rEnd])...)
	}
	for i := lEnd; i < len(left); i++ {
		out = append(out, " "+left[i])
	}
	return out
}

func myersDiff(a []string, b []string) []string {
	n := len(a)
	m := len(b)
	if n == 0 {
		out := make([]string, m)
		for i, s := range b {
			out[i] = "+" + s
		}
		return out
	}
	if m == 0 {
		out := make([]string, n)
		for i, s := range a {
			out[i] = "-" + s
		}
		return out
	}
	maxD := n + m
	offset := maxD
	v := make([]int, 2*maxD+1)
	trace := make([][]int, 0, min(maxD+1, 256))

	for d := 0; d <= maxD; d++ {
		snap := make([]int, 2*d+1)
		copy(snap, v[offset-d:offset+d+1])
		trace = append(trace, snap)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				return backtrackMyers(a, b, trace)
			}
		}
	}
	return nil
}

func backtrackMyers(a []string, b []string, trace [][]int) []string {
	x := len(a)
	y := len(b)
	rev := make([]string, 0, x+y)
	for d := len(trace) - 1; d > 0; d-- {
		v := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && v[d+k-1] < v[d+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := v[d+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			rev = append(rev, " "+a[x-1])
			x--
			y--
		}
		if x == prevX {
			rev = append(rev, "+"+b[prevY])
		} else {
			rev = append(rev, "-"+a[prevX])
		}
		x, y = prevX, prevY
	}
	for x > 0 && y > 0 {
		rev = append(rev, " "+a[x-1])
		x--
		y--
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func compareValues(left interface{}, right interface{}, path string) []Difference {
	if left == nil && right == nil {
		return nil
	}
	if left == nil || right == nil {
		return []Difference{{Kind: "changed", Path: path, Left: left, Right: right}}
	}
	switch l := left.(type) {
	case map[string]interface{}:
		r, ok := right.(map[string]interface{})
		if !ok {
			return []Difference{{Kind: "changed", Path: path, Left: left, Right: right}}
		}
		return compareObjects(l, r, path)
	case []interface{}:
		r, ok := right.([]interface{})
		if !ok {
			return []Difference{{Kind: "changed", Path: path, Left: left, Right: right}}
		}
		return compareArrays(l, r, path)
	case string:
		r, ok := right.(string)
		if !ok || l != r {
			return []Difference{{Kind: "changed", Path: path, Left: left, Right: right}}
		}
		return nil
	case json.Number:
		r, ok := right.(json.Number)
		if !ok || l != r {
			return []Difference{{Kind: "changed", Path: path, Left: left, Right: right}}
		}
		return nil
	case bool:
		r, ok := right.(bool)
		if !ok || l != r {
			return []Difference{{Kind: "changed", Path: path, Left: left, Right: right}}
		}
		return nil
	default:
		if left != right {
			return []Difference{{Kind: "changed", Path: path, Left: left, Right: right}}
		}
		return nil
	}
}

func compareObjects(left map[string]interface{}, right map[string]interface{}, path string) []Difference {
	differences := []Difference{}
	leftKeys := sortedKeys(left)
	rightKeys := sortedKeys(right)
	for _, key := range leftKeys {
		if _, exists := right[key]; !exists {
			differences = append(differences, Difference{Kind: "removed", Path: joinObjectPath(path, key), Left: left[key]})
		}
	}
	for _, key := range rightKeys {
		if _, exists := left[key]; !exists {
			differences = append(differences, Difference{Kind: "added", Path: joinObjectPath(path, key), Right: right[key]})
		}
	}
	for _, key := range leftKeys {
		if rightVal, exists := right[key]; exists {
			differences = append(differences, compareValues(left[key], rightVal, joinObjectPath(path, key))...)
		}
	}
	return differences
}

func sortedKeys(values map[string]interface{}) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func compareArrays(left []interface{}, right []interface{}, path string) []Difference {
	differences := []Difference{}
	commonLength := len(left)
	if len(right) < commonLength {
		commonLength = len(right)
	}
	for index := 0; index < commonLength; index++ {
		differences = append(differences, compareValues(left[index], right[index], fmt.Sprintf("%s[%d]", path, index))...)
	}
	for index := commonLength; index < len(left); index++ {
		differences = append(differences, Difference{Kind: "removed", Path: fmt.Sprintf("%s[%d]", path, index), Left: left[index]})
	}
	for index := commonLength; index < len(right); index++ {
		differences = append(differences, Difference{Kind: "added", Path: fmt.Sprintf("%s[%d]", path, index), Right: right[index]})
	}
	return differences
}

func isSimpleIdentifier(key string) bool {
	if len(key) == 0 {
		return false
	}
	c0 := key[0]
	if !((c0 >= 'A' && c0 <= 'Z') || (c0 >= 'a' && c0 <= 'z') || c0 == '_') {
		return false
	}
	for i := 1; i < len(key); i++ {
		c := key[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func joinObjectPath(path string, key string) string {
	if isSimpleIdentifier(key) {
		return path + "." + key
	}
	return path + "[" + marshalCompact(key) + "]"
}
