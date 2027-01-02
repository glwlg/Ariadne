package jsoncompare

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const (
	defaultMaxReportItems     = 500
	maxReturnedDifferences    = 2000
	maxFormattedPreviewBytes  = 240 * 1024
	maxUnifiedDiffLineProduct = 900000
	maxBigRatExponent         = 10000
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

// Diagnostic represents a structured parse error or warning (e.g. duplicate object key)
// with 1-based line and column coordinates relative to the untrimmed input text.
type Diagnostic struct {
	Side     string `json:"side,omitempty"` // "left" | "right"
	Severity string `json:"severity"`       // "error" | "warning"
	Line     int    `json:"line"`           // 1-based
	Column   int    `json:"column"`         // 1-based
	Path     string `json:"path,omitempty"`
	Message  string `json:"message"`
}

// PatchOp represents a single RFC 6902 JSON Patch operation.
type PatchOp struct {
	Op       string      `json:"op"`
	Path     string      `json:"path"`
	Value    interface{} `json:"-"`
	HasValue bool        `json:"-"`
}

// MarshalJSON encodes PatchOp strictly per RFC 6902, omitting "value" only when
// HasValue is false (e.g. "remove") and preserving null/false/0/"" values for "add"/"replace".
func (p PatchOp) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(`{"op":`)
	opBytes, err := json.Marshal(p.Op)
	if err != nil {
		return nil, err
	}
	buf.Write(opBytes)
	buf.WriteString(`,"path":`)
	pathBytes, err := json.Marshal(p.Path)
	if err != nil {
		return nil, err
	}
	buf.Write(pathBytes)
	if p.HasValue || p.Op == "add" || p.Op == "replace" || p.Op == "test" {
		buf.WriteString(`,"value":`)
		valBytes, err := jsonv2.Marshal(p.Value, jsonv2.Deterministic(true))
		if err != nil {
			return nil, err
		}
		buf.Write(valBytes)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

type CompareRequest struct {
	LeftText         string `json:"leftText"`
	RightText        string `json:"rightText"`
	SortKeys         bool   `json:"sortKeys"`
	IgnoreArrayOrder bool   `json:"ignoreArrayOrder,omitempty"`
	MaxReportItems   int    `json:"maxReportItems"`
}

type CompareResult struct {
	OK                   bool         `json:"ok"`
	Summary              string       `json:"summary"`
	Differences          []Difference `json:"differences"`
	TotalDifferences     int          `json:"totalDifferences"`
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
	Warnings             []string     `json:"warnings,omitempty"`
	Diagnostics          []Diagnostic `json:"diagnostics,omitempty"`
}

type FormatRequest struct {
	Text     string `json:"text"`
	SortKeys bool   `json:"sortKeys"`
	Label    string `json:"label"`
}

type FormatResult struct {
	OK          bool         `json:"ok"`
	Text        string       `json:"text"`
	Error       string       `json:"error,omitempty"`
	Warnings    []string     `json:"warnings,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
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
	parsed, diags, err := parseJSONWithDiagnostics(request.Text, label, "")
	if err != nil {
		return FormatResult{
			OK:          false,
			Error:       err.Error(),
			Diagnostics: diags,
		}
	}
	warnings := warningMessages(diags)
	if !request.SortKeys {
		raw := strings.TrimSpace(request.Text)
		val := jsontext.Value(append([]byte(nil), raw...))
		if err := val.Indent(jsontext.WithIndent("  "), jsontext.AllowDuplicateNames(true)); err != nil {
			perr, diag := jsonParseErrorWithDiag(request.Text, label, "", err)
			return FormatResult{
				OK:          false,
				Error:       perr.Error(),
				Diagnostics: append(diags, diag),
			}
		}
		return FormatResult{
			OK:          true,
			Text:        string(val),
			Warnings:    warnings,
			Diagnostics: diags,
		}
	}
	formatted, err := formatJSONText(request.Text, parsed, true)
	if err != nil {
		return FormatResult{OK: false, Error: err.Error(), Warnings: warnings, Diagnostics: diags}
	}
	return FormatResult{
		OK:          true,
		Text:        formatted,
		Warnings:    warnings,
		Diagnostics: diags,
	}
}

// Minify compacts valid JSON into single-line minimal form while preserving key order
// and reporting exact untrimmed line/column errors or duplicate-key warnings.
func (s *Service) Minify(request FormatRequest) FormatResult {
	label := strings.TrimSpace(request.Label)
	if label == "" {
		label = "JSON"
	}
	parsed, diags, err := parseJSONWithDiagnostics(request.Text, label, "")
	if err != nil {
		return FormatResult{
			OK:          false,
			Error:       err.Error(),
			Diagnostics: diags,
		}
	}
	warnings := warningMessages(diags)
	if request.SortKeys {
		compact := marshalCompact(parsed)
		return FormatResult{
			OK:          true,
			Text:        compact,
			Warnings:    warnings,
			Diagnostics: diags,
		}
	}
	raw := strings.TrimSpace(request.Text)
	val := jsontext.Value(append([]byte(nil), raw...))
	if err := val.Compact(jsontext.AllowDuplicateNames(true)); err != nil {
		perr, diag := jsonParseErrorWithDiag(request.Text, label, "", err)
		return FormatResult{
			OK:          false,
			Error:       perr.Error(),
			Diagnostics: append(diags, diag),
		}
	}
	return FormatResult{
		OK:          true,
		Text:        string(val),
		Warnings:    warnings,
		Diagnostics: diags,
	}
}

// Validate parses text and returns any syntax error and/or duplicate-key warning diagnostics
// with 1-based line and column offsets on the untrimmed input.
func (s *Service) Validate(text string, label string, side string) []Diagnostic {
	if strings.TrimSpace(label) == "" {
		label = "JSON"
	}
	_, diags, _ := parseJSONWithDiagnostics(text, label, side)
	return diags
}

// BuildJSONPatch generates an indented RFC 6902 JSON Patch document transforming leftText into rightText.
func (s *Service) BuildJSONPatch(leftText string, rightText string) (string, error) {
	return BuildJSONPatch(leftText, rightText)
}

// BuildJSONPatch generates an indented RFC 6902 JSON Patch document transforming leftText into rightText.
func BuildJSONPatch(leftText string, rightText string) (string, error) {
	leftVal, _, err := parseJSONWithDiagnostics(leftText, "左侧 JSON", "left")
	if err != nil {
		return "", err
	}
	rightVal, _, err := parseJSONWithDiagnostics(rightText, "右侧 JSON", "right")
	if err != nil {
		return "", err
	}
	ops := BuildPatchOps(leftVal, rightVal)
	if ops == nil {
		ops = []PatchOp{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(ops); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

// BuildPatchOps computes the RFC 6902 patch operations transforming left into right.
func BuildPatchOps(left interface{}, right interface{}) []PatchOp {
	return buildPatchOpsAt(left, right, "")
}

func buildPatchOpsAt(left interface{}, right interface{}, ptr string) []PatchOp {
	if valuesEqual(left, right, false) {
		return nil
	}
	if left == nil || right == nil {
		return []PatchOp{{Op: "replace", Path: ptr, Value: right, HasValue: true}}
	}
	switch l := left.(type) {
	case map[string]interface{}:
		r, ok := right.(map[string]interface{})
		if !ok {
			return []PatchOp{{Op: "replace", Path: ptr, Value: right, HasValue: true}}
		}
		var ops []PatchOp
		for _, k := range sortedKeys(l) {
			if _, exists := r[k]; !exists {
				ops = append(ops, PatchOp{Op: "remove", Path: joinJSONPointer(ptr, k)})
			}
		}
		for _, k := range sortedKeys(r) {
			if _, exists := l[k]; !exists {
				ops = append(ops, PatchOp{Op: "add", Path: joinJSONPointer(ptr, k), Value: r[k], HasValue: true})
			}
		}
		for _, k := range sortedKeys(l) {
			if rv, exists := r[k]; exists {
				ops = append(ops, buildPatchOpsAt(l[k], rv, joinJSONPointer(ptr, k))...)
			}
		}
		return ops
	case []interface{}:
		r, ok := right.([]interface{})
		if !ok {
			return []PatchOp{{Op: "replace", Path: ptr, Value: right, HasValue: true}}
		}
		var ops []PatchOp
		common := len(l)
		if len(r) < common {
			common = len(r)
		}
		for i := 0; i < common; i++ {
			ops = append(ops, buildPatchOpsAt(l[i], r[i], joinJSONPointer(ptr, strconv.Itoa(i)))...)
		}
		// Remove extra elements from highest index down to avoid shifting indices.
		for i := len(l) - 1; i >= len(r); i-- {
			ops = append(ops, PatchOp{Op: "remove", Path: joinJSONPointer(ptr, strconv.Itoa(i))})
		}
		for i := len(l); i < len(r); i++ {
			ops = append(ops, PatchOp{Op: "add", Path: joinJSONPointer(ptr, strconv.Itoa(i)), Value: r[i], HasValue: true})
		}
		return ops
	default:
		return []PatchOp{{Op: "replace", Path: ptr, Value: right, HasValue: true}}
	}
}

// JSONPointerEscape escapes a single RFC 6901 JSON Pointer reference token.
func JSONPointerEscape(token string) string {
	token = strings.ReplaceAll(token, "~", "~0")
	token = strings.ReplaceAll(token, "/", "~1")
	return token
}

func joinJSONPointer(base string, token string) string {
	return base + "/" + JSONPointerEscape(token)
}

func CompareJSONText(request CompareRequest) CompareResult {
	maxItems := request.MaxReportItems
	if maxItems <= 0 {
		maxItems = defaultMaxReportItems
	}

	leftValue, leftDiags, leftErr := parseJSONWithDiagnostics(request.LeftText, "左侧 JSON", "left")
	rightValue, rightDiags, rightErr := parseJSONWithDiagnostics(request.RightText, "右侧 JSON", "right")
	allDiags := make([]Diagnostic, 0, len(leftDiags)+len(rightDiags))
	allDiags = append(allDiags, leftDiags...)
	allDiags = append(allDiags, rightDiags...)

	if leftErr != nil {
		return parseErrorResult(leftErr, allDiags)
	}
	if rightErr != nil {
		return parseErrorResult(rightErr, allDiags)
	}

	differences := compareValues(leftValue, rightValue, "$", request.IgnoreArrayOrder)
	leftFormatted, leftPreviewTruncated := formatJSONPreview(request.LeftText, leftValue, request.SortKeys)
	rightFormatted, rightPreviewTruncated := formatJSONPreview(request.RightText, rightValue, request.SortKeys)
	unifiedDiff, diffTruncated := buildUnifiedDiff(leftFormatted, rightFormatted)
	formattedTruncated := leftPreviewTruncated || rightPreviewTruncated
	added, removed, changed := countDifferences(differences)
	total := added + removed + changed
	summary := buildSummaryCounts(total, added, removed, changed)
	returnedDifferences, differencesTruncated := truncateDifferences(differences)
	performanceNote := buildPerformanceNote(formattedTruncated, diffTruncated, differencesTruncated)
	warnings := warningMessages(allDiags)

	return CompareResult{
		OK:                   true,
		Summary:              summary,
		Differences:          returnedDifferences,
		TotalDifferences:     total,
		Report:               buildDifferenceReport(differences, summary, maxItems, warnings),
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
		Warnings:             warnings,
		Diagnostics:          allDiags,
	}
}

func parseErrorResult(err error, diags []Diagnostic) CompareResult {
	message := err.Error()
	return CompareResult{
		OK:          false,
		Summary:     "解析失败",
		Differences: []Difference{},
		Report:      message,
		Error:       message,
		Warnings:    warningMessages(diags),
		Diagnostics: diags,
	}
}

func warningMessages(diags []Diagnostic) []string {
	var warnings []string
	for _, d := range diags {
		if d.Severity == "warning" && d.Message != "" {
			warnings = append(warnings, d.Message)
		}
	}
	return warnings
}

func parseJSONText(text string, label string) (interface{}, error) {
	val, _, err := parseJSONWithDiagnostics(text, label, "")
	return val, err
}

func parseJSONWithDiagnostics(text string, label string, side string) (interface{}, []Diagnostic, error) {
	if strings.TrimSpace(text) == "" {
		msg := fmt.Sprintf("%s 不能为空", label)
		return nil, []Diagnostic{{
			Side:     side,
			Severity: "error",
			Line:     1,
			Column:   1,
			Message:  msg,
		}}, errors.New(msg)
	}

	dec := jsonDecoderPool.Get().(*jsontext.Decoder)
	dec.Reset(strings.NewReader(text), jsontext.AllowDuplicateNames(true))
	defer func() {
		dec.Reset(strings.NewReader(""))
		jsonDecoderPool.Put(dec)
	}()

	var diags []Diagnostic
	value, err := decodeAnyValue(dec, text, label, side, "$", &diags)
	if err != nil {
		perr, diag := jsonParseErrorWithDiag(text, label, side, err)
		diags = append(diags, diag)
		return nil, diags, perr
	}
	beforeTrailing := dec.InputOffset()
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		if err == nil {
			tokOff := nextTokenOffset(text, beforeTrailing)
			line, col := lineColumn(text, tokOff+1)
			msg := fmt.Sprintf("%s 解析失败: 第 %d 行，第 %d 列，包含多个 JSON 值", label, line, col)
			diags = append(diags, Diagnostic{
				Side:     side,
				Severity: "error",
				Line:     line,
				Column:   col,
				Message:  msg,
			})
			return nil, diags, errors.New(msg)
		}
		perr, diag := jsonParseErrorWithDiag(text, label, side, err)
		diags = append(diags, diag)
		return nil, diags, perr
	}
	return value, diags, nil
}

func decodeAnyValue(dec *jsontext.Decoder, raw string, label string, side string, path string, diags *[]Diagnostic) (interface{}, error) {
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
		for i := 0; dec.PeekKind() != ']'; i++ {
			elem, err := decodeAnyValue(dec, raw, label, side, fmt.Sprintf("%s[%d]", path, i), diags)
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
		seen := make(map[string]int)
		for dec.PeekKind() != '}' {
			beforeKey := dec.InputOffset()
			keyTok, err := dec.ReadToken()
			if err != nil {
				return nil, err
			}
			key := keyTok.String()
			childPath := joinObjectPath(path, key)
			keyOff := nextTokenOffset(raw, beforeKey)
			keyLine, keyCol := lineColumn(raw, keyOff+1)
			if firstLine, dup := seen[key]; dup {
				*diags = append(*diags, Diagnostic{
					Side:     side,
					Severity: "warning",
					Line:     keyLine,
					Column:   keyCol,
					Path:     childPath,
					Message:  fmt.Sprintf("%s 存在重复键 %s（第 %d 行，第 %d 列；首次出现于第 %d 行）", label, childPath, keyLine, keyCol, firstLine),
				})
			} else {
				seen[key] = keyLine
			}
			val, err := decodeAnyValue(dec, raw, label, side, childPath, diags)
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

// LocatePathLine returns the 1-based line number of targetPath (e.g. "$.window.width",
// "$.features[2]", "$[\"bad-key\"]") in raw JSON text, or 0 if not found.
func LocatePathLine(raw string, targetPath string) int {
	if strings.TrimSpace(raw) == "" || targetPath == "" {
		return 0
	}
	dec := jsonDecoderPool.Get().(*jsontext.Decoder)
	dec.Reset(strings.NewReader(raw), jsontext.AllowDuplicateNames(true))
	defer func() {
		dec.Reset(strings.NewReader(""))
		jsonDecoderPool.Put(dec)
	}()

	foundLine := 0
	_ = walkLocatePath(dec, raw, "$", targetPath, &foundLine)
	return foundLine
}

func walkLocatePath(dec *jsontext.Decoder, raw string, path string, target string, foundLine *int) error {
	beforeTok := dec.InputOffset()
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if path == target {
		tokOff := nextTokenOffset(raw, beforeTok)
		line, _ := lineColumn(raw, tokOff+1)
		*foundLine = line
	}
	switch tok.Kind() {
	case '[':
		for i := 0; dec.PeekKind() != ']'; i++ {
			childPath := fmt.Sprintf("%s[%d]", path, i)
			if err := walkLocatePath(dec, raw, childPath, target, foundLine); err != nil {
				return err
			}
		}
		_, err = dec.ReadToken()
		return err
	case '{':
		for dec.PeekKind() != '}' {
			beforeKey := dec.InputOffset()
			keyTok, err := dec.ReadToken()
			if err != nil {
				return err
			}
			childPath := joinObjectPath(path, keyTok.String())
			if childPath == target {
				keyOff := nextTokenOffset(raw, beforeKey)
				line, _ := lineColumn(raw, keyOff+1)
				*foundLine = line
			}
			// Always descend so nested paths (and last duplicate key) are matched accurately.
			if childPath == target {
				if err := dec.SkipValue(); err != nil {
					return err
				}
			} else if isPathPrefix(childPath, target) {
				if err := walkLocatePath(dec, raw, childPath, target, foundLine); err != nil {
					return err
				}
			} else {
				if err := dec.SkipValue(); err != nil {
					return err
				}
			}
		}
		_, err = dec.ReadToken()
		return err
	default:
		return nil
	}
}

func isPathPrefix(prefix string, target string) bool {
	if !strings.HasPrefix(target, prefix) {
		return false
	}
	if len(target) == len(prefix) {
		return true
	}
	next := target[len(prefix)]
	return next == '.' || next == '['
}

func nextTokenOffset(raw string, start int64) int64 {
	i := int(start)
	if i < 0 {
		i = 0
	}
	for i < len(raw) {
		switch raw[i] {
		case ' ', '\t', '\r', '\n', ',', ':':
			i++
		default:
			return int64(i)
		}
	}
	return int64(len(raw))
}

func jsonParseError(raw string, label string, err error) error {
	perr, _ := jsonParseErrorWithDiag(raw, label, "", err)
	return perr
}

func jsonParseErrorWithDiag(raw string, label string, side string, err error) (error, Diagnostic) {
	var synErr *jsontext.SyntacticError
	if errors.As(err, &synErr) {
		line, column := lineColumn(raw, synErr.ByteOffset+1)
		msg := fmt.Sprintf("%s 解析失败: 第 %d 行，第 %d 列，%s", label, line, column, err.Error())
		return errors.New(msg), Diagnostic{
			Side:     side,
			Severity: "error",
			Line:     line,
			Column:   column,
			Message:  msg,
		}
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		line, column := lineColumn(raw, syntaxErr.Offset)
		msg := fmt.Sprintf("%s 解析失败: 第 %d 行，第 %d 列，%s", label, line, column, err.Error())
		return errors.New(msg), Diagnostic{
			Side:     side,
			Severity: "error",
			Line:     line,
			Column:   column,
			Message:  msg,
		}
	}
	msg := fmt.Sprintf("%s 解析失败: %s", label, err.Error())
	return errors.New(msg), Diagnostic{
		Side:     side,
		Severity: "error",
		Line:     1,
		Column:   1,
		Message:  msg,
	}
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
		if r == '\r' {
			continue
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
		if err := val.Indent(jsontext.WithIndent("  "), jsontext.AllowDuplicateNames(true)); err == nil {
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

func buildDifferenceReport(differences []Difference, summary string, maxItems int, warnings []string) string {
	var lines []string
	if len(differences) == 0 {
		lines = append(lines, "两个 JSON 语义一致。对象字段顺序不会被判定为差异。")
	} else {
		limit := maxItems
		if limit > len(differences) {
			limit = len(differences)
		}
		lines = make([]string, 0, limit+4+len(warnings))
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
	}
	if len(warnings) > 0 {
		lines = append(lines, "", "警告:")
		for _, w := range warnings {
			lines = append(lines, "! "+w)
		}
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

func numbersEqual(a, b json.Number) bool {
	sa, sb := string(a), string(b)
	if sa == sb {
		return true
	}
	if ra, ok := parseBigRat(sa); ok {
		if rb, ok := parseBigRat(sb); ok {
			return ra.Cmp(rb) == 0
		}
	}
	return canonicalExtremeNumber(sa) == canonicalExtremeNumber(sb)
}

func parseBigRat(s string) (*big.Rat, bool) {
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		exp, err := strconv.ParseInt(s[idx+1:], 10, 64)
		if err != nil || exp > maxBigRatExponent || exp < -maxBigRatExponent {
			return nil, false
		}
	}
	r, ok := new(big.Rat).SetString(s)
	return r, ok
}

func canonicalNumberKey(n json.Number) string {
	s := string(n)
	if r, ok := parseBigRat(s); ok {
		return r.RatString()
	}
	return canonicalExtremeNumber(s)
}

// canonicalExtremeNumber normalizes arbitrary-precision JSON numbers with huge exponents
// into a unique canonical scientific string without blowing up memory.
func canonicalExtremeNumber(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	neg := false
	if s[0] == '-' {
		neg = true
		s = s[1:]
	} else if s[0] == '+' {
		s = s[1:]
	}
	var exp big.Int
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		if _, ok := exp.SetString(s[idx+1:], 10); !ok {
			return s
		}
		s = s[:idx]
	}
	fracDigits := int64(0)
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		fracDigits = int64(len(s) - dot - 1)
		s = s[:dot] + s[dot+1:]
	}
	s = strings.TrimLeft(s, "0")
	if s == "" {
		return "0"
	}
	trailingZeros := int64(0)
	for len(s) > 0 && s[len(s)-1] == '0' {
		s = s[:len(s)-1]
		trailingZeros++
	}
	// Adjust exponent so mantissa is d.ddd (1 digit before decimal point).
	// Value = int(s) * 10^(exp - fracDigits + trailingZeros)
	//       = (s[0].s[1:]) * 10^(exp - fracDigits + trailingZeros + len(s) - 1)
	adj := big.NewInt(-fracDigits + trailingZeros + int64(len(s)-1))
	exp.Add(&exp, adj)
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	b.WriteByte(s[0])
	if len(s) > 1 {
		b.WriteByte('.')
		b.WriteString(s[1:])
	}
	if exp.Sign() != 0 {
		b.WriteByte('e')
		b.WriteString(exp.String())
	}
	return b.String()
}

func canonicalValueKey(v interface{}, ignoreArrayOrder bool) string {
	var b strings.Builder
	writeCanonicalValueKey(&b, v, ignoreArrayOrder)
	return b.String()
}

func writeCanonicalValueKey(b *strings.Builder, v interface{}, ignoreArrayOrder bool) {
	if v == nil {
		b.WriteString("null")
		return
	}
	switch t := v.(type) {
	case bool:
		if t {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		raw, _ := json.Marshal(t)
		b.Write(raw)
	case json.Number:
		b.WriteString("num:")
		b.WriteString(canonicalNumberKey(t))
	case map[string]interface{}:
		keys := sortedKeys(t)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			raw, _ := json.Marshal(k)
			b.Write(raw)
			b.WriteByte(':')
			writeCanonicalValueKey(b, t[k], ignoreArrayOrder)
		}
		b.WriteByte('}')
	case []interface{}:
		if !ignoreArrayOrder {
			b.WriteByte('[')
			for i, elem := range t {
				if i > 0 {
					b.WriteByte(',')
				}
				writeCanonicalValueKey(b, elem, false)
			}
			b.WriteByte(']')
			return
		}
		parts := make([]string, len(t))
		for i, elem := range t {
			parts[i] = canonicalValueKey(elem, true)
		}
		sort.Strings(parts)
		b.WriteString("[bag:")
		for i, part := range parts {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(part)
		}
		b.WriteByte(']')
	default:
		b.WriteString(fmt.Sprintf("%T:%v", v, v))
	}
}

func valuesEqual(left interface{}, right interface{}, ignoreArrayOrder bool) bool {
	if left == nil && right == nil {
		return true
	}
	if left == nil || right == nil {
		return false
	}
	switch l := left.(type) {
	case map[string]interface{}:
		r, ok := right.(map[string]interface{})
		if !ok || len(l) != len(r) {
			return false
		}
		for k, lv := range l {
			rv, exists := r[k]
			if !exists || !valuesEqual(lv, rv, ignoreArrayOrder) {
				return false
			}
		}
		return true
	case []interface{}:
		r, ok := right.([]interface{})
		if !ok || len(l) != len(r) {
			return false
		}
		if !ignoreArrayOrder {
			for i := range l {
				if !valuesEqual(l[i], r[i], false) {
					return false
				}
			}
			return true
		}
		counts := make(map[string]int, len(l))
		for _, item := range l {
			counts[canonicalValueKey(item, true)]++
		}
		for _, item := range r {
			k := canonicalValueKey(item, true)
			if counts[k] == 0 {
				return false
			}
			counts[k]--
		}
		return true
	case string:
		r, ok := right.(string)
		return ok && l == r
	case json.Number:
		r, ok := right.(json.Number)
		return ok && numbersEqual(l, r)
	case bool:
		r, ok := right.(bool)
		return ok && l == r
	default:
		return left == right
	}
}

func compareValues(left interface{}, right interface{}, path string, ignoreArrayOrder bool) []Difference {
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
		return compareObjects(l, r, path, ignoreArrayOrder)
	case []interface{}:
		r, ok := right.([]interface{})
		if !ok {
			return []Difference{{Kind: "changed", Path: path, Left: left, Right: right}}
		}
		if ignoreArrayOrder {
			return compareArraysUnordered(l, r, path)
		}
		return compareArrays(l, r, path, false)
	case string:
		r, ok := right.(string)
		if !ok || l != r {
			return []Difference{{Kind: "changed", Path: path, Left: left, Right: right}}
		}
		return nil
	case json.Number:
		r, ok := right.(json.Number)
		if !ok || !numbersEqual(l, r) {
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

func compareObjects(left map[string]interface{}, right map[string]interface{}, path string, ignoreArrayOrder bool) []Difference {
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
			differences = append(differences, compareValues(left[key], rightVal, joinObjectPath(path, key), ignoreArrayOrder)...)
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

func compareArrays(left []interface{}, right []interface{}, path string, ignoreArrayOrder bool) []Difference {
	differences := []Difference{}
	commonLength := len(left)
	if len(right) < commonLength {
		commonLength = len(right)
	}
	for index := 0; index < commonLength; index++ {
		differences = append(differences, compareValues(left[index], right[index], fmt.Sprintf("%s[%d]", path, index), ignoreArrayOrder)...)
	}
	for index := commonLength; index < len(left); index++ {
		differences = append(differences, Difference{Kind: "removed", Path: fmt.Sprintf("%s[%d]", path, index), Left: left[index]})
	}
	for index := commonLength; index < len(right); index++ {
		differences = append(differences, Difference{Kind: "added", Path: fmt.Sprintf("%s[%d]", path, index), Right: right[index]})
	}
	return differences
}

// compareArraysUnordered performs true multiset / canonical bag comparison so reordered
// equal elements (including nested objects/arrays and numerically equal JSON numbers)
// match 1-to-1 while unmatched elements report exact removed/added entries at their real indices.
func compareArraysUnordered(left []interface{}, right []interface{}, path string) []Difference {
	rightBuckets := make(map[string][]int, len(right))
	for j, item := range right {
		k := canonicalValueKey(item, true)
		rightBuckets[k] = append(rightBuckets[k], j)
	}
	leftMatched := make([]bool, len(left))
	rightMatched := make([]bool, len(right))
	for i, item := range left {
		k := canonicalValueKey(item, true)
		if q := rightBuckets[k]; len(q) > 0 {
			j := q[0]
			rightBuckets[k] = q[1:]
			leftMatched[i] = true
			rightMatched[j] = true
		}
	}
	differences := []Difference{}
	for i, item := range left {
		if !leftMatched[i] {
			differences = append(differences, Difference{
				Kind: "removed",
				Path: fmt.Sprintf("%s[%d]", path, i),
				Left: item,
			})
		}
	}
	for j, item := range right {
		if !rightMatched[j] {
			differences = append(differences, Difference{
				Kind:  "added",
				Path:  fmt.Sprintf("%s[%d]", path, j),
				Right: item,
			})
		}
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
