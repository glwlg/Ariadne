package apitestingui

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"fmt"
	"mime"
	"sort"
	"strings"
	"time"

	"fancun/internal/apitesting"
	"fancun/internal/mygoui"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/syntax"
)

var httpMethods = []string{
	"GET",
	"POST",
	"PUT",
	"PATCH",
	"DELETE",
	"HEAD",
	"OPTIONS",
}

var bodyModes = []struct {
	Value string
	Label string
}{
	{Value: "none", Label: "无 (none)"},
	{Value: "json", Label: "JSON (application/json)"},
	{Value: "text", Label: "纯文本 (text/plain)"},
	{Value: "form", Label: "表单 (form-urlencoded)"},
	{Value: "multipart", Label: "多部分表单 (multipart/form-data)"},
	{Value: "xml", Label: "XML (application/xml)"},
	{Value: "graphql", Label: "GraphQL"},
}

var bodyModeValues = []string{"none", "json", "text", "form", "multipart", "xml", "graphql"}

var authModes = []struct {
	Value string
	Label string
}{
	{Value: "none", Label: "无认证"},
	{Value: "inherit", Label: "继承集合"},
	{Value: "bearer", Label: "Bearer Token"},
	{Value: "basic", Label: "Basic Auth"},
	{Value: "apikey", Label: "API Key"},
}

var authModeValues = []string{"none", "inherit", "bearer", "basic", "apikey"}
var colAuthModeValues = []string{"none", "bearer", "basic", "apikey"}

var apiKeyLocations = []struct {
	Value string
	Label string
}{
	{Value: "header", Label: "Header"},
	{Value: "query", Label: "Query 参数"},
}

var apiKeyInValues = []string{"header", "query"}

var paramTypeValues = []string{"query", "path"}
var formFieldTypeValues = []string{"text", "file"}
var assertionKindValues = []string{"status", "json", "header", "body", "response_time"}
var assertionOpValues = []string{"equals", "not_equals", "contains", "not_contains", "matches", "exists", "less_than", "greater_than"}
var varExtractSourceValues = []string{"json", "header", "body", "status"}
var varExtractScopeValues = []string{"environment", "collection"}

func bodyModeLabel(v string) string {
	for _, m := range bodyModes {
		if m.Value == v {
			return m.Label
		}
	}
	return v
}

func authModeLabel(v string) string {
	for _, m := range authModes {
		if m.Value == v {
			return m.Label
		}
	}
	return v
}

func apiKeyInLabel(v string) string {
	for _, m := range apiKeyLocations {
		if m.Value == v {
			return m.Label
		}
	}
	return v
}

func paramTypeLabel(v string) string {
	if v == "path" {
		return "Path"
	}
	return "Query"
}

func formFieldTypeLabel(v string) string {
	if v == "file" {
		return "文件"
	}
	return "文本"
}

func assertionKindLabel(v string) string {
	switch v {
	case "status":
		return "状态码"
	case "json":
		return "JSON 路径"
	case "header":
		return "响应头"
	case "body":
		return "响应体"
	case "response_time":
		return "耗时(ms)"
	default:
		return v
	}
}

func assertionOpLabel(v string) string {
	switch v {
	case "equals":
		return "等于"
	case "not_equals":
		return "不等于"
	case "contains":
		return "包含"
	case "not_contains":
		return "不包含"
	case "matches":
		return "正则匹配"
	case "exists":
		return "存在"
	case "less_than":
		return "小于"
	case "greater_than":
		return "大于"
	default:
		return v
	}
}

func varExtractSourceLabel(v string) string {
	switch v {
	case "json":
		return "JSON"
	case "header":
		return "Header"
	case "body":
		return "Body"
	case "status":
		return "Status"
	default:
		return v
	}
}

func varExtractScopeLabel(v string) string {
	if v == "collection" {
		return "集合"
	}
	return "环境"
}

func normalizeMethod(method string) string {
	upper := strings.ToUpper(strings.TrimSpace(method))
	for _, m := range httpMethods {
		if upper == m {
			return m
		}
	}
	return "GET"
}

func normalizeBodyMode(mode string) string {
	lower := strings.ToLower(strings.TrimSpace(mode))
	switch lower {
	case "json", "text", "form", "multipart", "xml", "graphql":
		return lower
	case "form-urlencoded", "urlencoded":
		return "form"
	case "multipart-form", "form-data", "formdata":
		return "multipart"
	case "raw":
		return "text"
	default:
		return "none"
	}
}

func normalizeAuthType(authType string) string {
	lower := strings.ToLower(strings.TrimSpace(authType))
	switch lower {
	case "inherit", "bearer", "basic", "apikey", "none":
		return lower
	case "api-key":
		return "apikey"
	default:
		return "none"
	}
}

func normalizeAPIKeyIn(in string) string {
	if strings.EqualFold(strings.TrimSpace(in), "query") {
		return "query"
	}
	return "header"
}

// methodTagColor maps an HTTP method to a mygoui.TagColor preset.
func methodTagColor(method string) mygoui.TagColor {
	switch normalizeMethod(method) {
	case "GET":
		return mygoui.TagBlue
	case "POST":
		return mygoui.TagCyan
	case "PUT", "PATCH":
		return mygoui.TagOrange
	case "DELETE":
		return mygoui.TagError
	default:
		return mygoui.TagDefault
	}
}

// responseStatusSummary returns a concise status pill label and mygoui.TagColor.
func responseStatusSummary(res *apitesting.RunResult, running bool) (label string, color mygoui.TagColor) {
	if running {
		if res != nil && res.StatusCode > 0 {
			if res.Streaming {
				return fmt.Sprintf("%d · 流式接收中", res.StatusCode), mygoui.TagInfo
			}
			return fmt.Sprintf("%d · 接收中...", res.StatusCode), mygoui.TagInfo
		}
		return "请求中...", mygoui.TagInfo
	}
	if res == nil {
		return "就绪", mygoui.TagDefault
	}
	if !res.OK && res.StatusCode == 0 {
		if strings.TrimSpace(res.Message) != "" {
			return res.Message, mygoui.TagError
		}
		return "请求失败", mygoui.TagError
	}
	text := strings.TrimSpace(res.StatusText)
	if text == "" && res.StatusCode > 0 {
		text = fmt.Sprintf("%d", res.StatusCode)
	}
	if text == "" {
		text = "已完成"
	}
	switch {
	case !res.OK || res.Failed > 0 || res.StatusCode >= 500:
		return text, mygoui.TagError
	case res.StatusCode >= 400:
		return text, mygoui.TagWarning
	case res.StatusCode >= 300:
		return text, mygoui.TagInfo
	case res.StatusCode >= 200:
		return text, mygoui.TagSuccess
	default:
		return text, mygoui.TagDefault
	}
}

// FormatParamsText serializes query/path params to `key=value` lines.
// Disabled entries are prefixed with `# `.
func FormatParamsText(params []apitesting.Param) string {
	lines := make([]string, 0, len(params))
	for _, p := range params {
		name := strings.TrimSpace(p.Name)
		if name == "" && strings.TrimSpace(p.Value) == "" {
			continue
		}
		line := name + "=" + p.Value
		if !p.Enabled {
			line = "# " + line
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// ParseParamsText parses `key=value` lines into apitesting.Param entries, preserving
// existing IDs and non-query param types where names match.
func ParseParamsText(text string, existing []apitesting.Param) []apitesting.Param {
	existingByName := make(map[string]apitesting.Param, len(existing))
	for _, p := range existing {
		if key := strings.TrimSpace(p.Name); key != "" {
			if _, exists := existingByName[key]; !exists {
				existingByName[key] = p
			}
		}
	}

	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]apitesting.Param, 0, len(rawLines))
	for _, rawLine := range rawLines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		enabled := true
		if strings.HasPrefix(trimmed, "#") {
			enabled = false
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
			if trimmed == "" {
				continue
			}
		}
		key, val, ok := strings.Cut(trimmed, "=")
		key = strings.TrimSpace(key)
		if !ok {
			if key == "" {
				continue
			}
			val = ""
		}
		if key == "" {
			continue
		}
		param := apitesting.Param{
			ID:      newLocalID("param"),
			Name:    key,
			Value:   val,
			Type:    "query",
			Enabled: enabled,
		}
		if prev, found := existingByName[key]; found {
			if prev.ID != "" {
				param.ID = prev.ID
			}
			if prev.Type == "path" {
				param.Type = "path"
			}
		}
		out = append(out, param)
	}
	return out
}

// FormatHeadersText serializes headers to `Key: Value` lines.
// Disabled entries are prefixed with `# `.
func FormatHeadersText(headers []apitesting.Header) string {
	lines := make([]string, 0, len(headers))
	for _, h := range headers {
		name := strings.TrimSpace(h.Name)
		if name == "" && strings.TrimSpace(h.Value) == "" {
			continue
		}
		line := name + ": " + h.Value
		if !h.Enabled {
			line = "# " + line
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// ParseHeadersText parses `Key: Value` lines into apitesting.Header entries.
// Falls back to `Key=Value` if no colon is found on a line.
func ParseHeadersText(text string, existing []apitesting.Header) []apitesting.Header {
	existingByName := make(map[string]apitesting.Header, len(existing))
	for _, h := range existing {
		if key := strings.ToLower(strings.TrimSpace(h.Name)); key != "" {
			if _, exists := existingByName[key]; !exists {
				existingByName[key] = h
			}
		}
	}

	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]apitesting.Header, 0, len(rawLines))
	for _, rawLine := range rawLines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		enabled := true
		if strings.HasPrefix(trimmed, "#") {
			enabled = false
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
			if trimmed == "" {
				continue
			}
		}
		key, val, ok := strings.Cut(trimmed, ":")
		if !ok {
			key, val, ok = strings.Cut(trimmed, "=")
			if !ok {
				continue
			}
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		val = strings.TrimSpace(val)
		hdr := apitesting.Header{
			ID:      newLocalID("hdr"),
			Name:    key,
			Value:   val,
			Enabled: enabled,
		}
		if prev, found := existingByName[strings.ToLower(key)]; found && prev.ID != "" {
			hdr.ID = prev.ID
		}
		out = append(out, hdr)
	}
	return out
}

// FormatVariablesText serializes environment/collection variables to `KEY=VALUE` lines.
func FormatVariablesText(vars []apitesting.Variable) string {
	lines := make([]string, 0, len(vars))
	for _, v := range vars {
		name := strings.TrimSpace(v.Name)
		if name == "" && strings.TrimSpace(v.Value) == "" {
			continue
		}
		line := name + "=" + v.Value
		if !v.Enabled {
			line = "# " + line
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// ParseVariablesText parses `KEY=VALUE` lines into apitesting.Variable entries,
// preserving existing IDs and Secret flags where variable names match.
func ParseVariablesText(text string, existing []apitesting.Variable) []apitesting.Variable {
	existingByName := make(map[string]apitesting.Variable, len(existing))
	for _, v := range existing {
		if key := strings.TrimSpace(v.Name); key != "" {
			if _, exists := existingByName[key]; !exists {
				existingByName[key] = v
			}
		}
	}

	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]apitesting.Variable, 0, len(rawLines))
	for _, rawLine := range rawLines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		enabled := true
		if strings.HasPrefix(trimmed, "#") {
			enabled = false
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
			if trimmed == "" {
				continue
			}
		}
		key, val, ok := strings.Cut(trimmed, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			continue
		}
		variable := apitesting.Variable{
			ID:      newLocalID("var"),
			Name:    key,
			Value:   val,
			Enabled: enabled,
		}
		if prev, found := existingByName[key]; found {
			if prev.ID != "" {
				variable.ID = prev.ID
			}
			variable.Secret = prev.Secret
		}
		out = append(out, variable)
	}
	return out
}

// FormatAssertionsText serializes assertions to concise per-line expressions.
func FormatAssertionsText(assertions []apitesting.Assertion) string {
	lines := make([]string, 0, len(assertions))
	for _, a := range assertions {
		kind := strings.TrimSpace(a.Kind)
		op := strings.TrimSpace(a.Operator)
		if kind == "" && op == "" {
			continue
		}
		var parts []string
		parts = append(parts, kind)
		if t := strings.TrimSpace(a.Target); t != "" {
			parts = append(parts, t)
		}
		if op != "" {
			parts = append(parts, op)
		}
		if a.Expected != "" {
			parts = append(parts, a.Expected)
		}
		line := strings.Join(parts, " ")
		if !a.Enabled {
			line = "# " + line
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// ParseAssertionsText parses per-line assertion expressions into apitesting.Assertion entries.
func ParseAssertionsText(text string, existing []apitesting.Assertion) []apitesting.Assertion {
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]apitesting.Assertion, 0, len(rawLines))
	for i, rawLine := range rawLines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		enabled := true
		if strings.HasPrefix(trimmed, "#") {
			enabled = false
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
			if trimmed == "" {
				continue
			}
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		kind := strings.ToLower(fields[0])
		var target, op, expected string
		switch kind {
		case "status", "response_time", "body":
			op = strings.ToLower(fields[1])
			if len(fields) > 2 {
				expected = strings.Join(fields[2:], " ")
			}
		case "header", "json":
			if len(fields) < 3 {
				continue
			}
			target = fields[1]
			op = strings.ToLower(fields[2])
			if len(fields) > 3 {
				expected = strings.Join(fields[3:], " ")
			}
		default:
			continue
		}
		id := newLocalID("assert")
		if i < len(existing) && existing[i].ID != "" {
			id = existing[i].ID
		}
		out = append(out, apitesting.Assertion{
			ID:       id,
			Kind:     kind,
			Target:   target,
			Operator: op,
			Expected: expected,
			Enabled:  enabled,
		})
	}
	return out
}

// FormatVarExtractsText serializes post-response variable extractions as:
// `varName = source:target [scope]` (with `# ` prefix when disabled).
func FormatVarExtractsText(extracts []apitesting.VarExtract) string {
	lines := make([]string, 0, len(extracts))
	for _, ex := range extracts {
		name := strings.TrimSpace(ex.Name)
		if name == "" {
			continue
		}
		src := firstNonEmpty(ex.Source, "json")
		rhs := src
		if t := strings.TrimSpace(ex.Target); t != "" {
			rhs += ":" + t
		}
		scope := firstNonEmpty(ex.Scope, "environment")
		line := fmt.Sprintf("%s = %s [%s]", name, rhs, scope)
		if !ex.Enabled {
			line = "# " + line
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// ParseVarExtractsText parses `varName = source:target [scope]` lines into apitesting.VarExtract.
func ParseVarExtractsText(text string, existing []apitesting.VarExtract) []apitesting.VarExtract {
	existingByName := make(map[string]apitesting.VarExtract, len(existing))
	for _, ex := range existing {
		if k := strings.TrimSpace(ex.Name); k != "" {
			if _, ok := existingByName[k]; !ok {
				existingByName[k] = ex
			}
		}
	}
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]apitesting.VarExtract, 0, len(rawLines))
	for _, rawLine := range rawLines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		enabled := true
		if strings.HasPrefix(trimmed, "#") {
			enabled = false
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
			if trimmed == "" {
				continue
			}
		}
		name, rhs, ok := strings.Cut(trimmed, "=")
		name = strings.TrimSpace(name)
		rhs = strings.TrimSpace(rhs)
		if !ok || name == "" || rhs == "" {
			continue
		}
		scope := "environment"
		if idx := strings.LastIndex(rhs, "["); idx >= 0 && strings.HasSuffix(rhs, "]") {
			candidate := strings.ToLower(strings.TrimSpace(rhs[idx+1 : len(rhs)-1]))
			if candidate == "collection" || candidate == "environment" {
				scope = candidate
			}
			rhs = strings.TrimSpace(rhs[:idx])
		}
		source, target, hasColon := strings.Cut(rhs, ":")
		source = strings.ToLower(strings.TrimSpace(source))
		target = strings.TrimSpace(target)
		if !hasColon {
			switch source {
			case "body", "status":
				target = ""
			default:
				target = source
				source = "json"
			}
		}
		switch source {
		case "json", "header", "body", "status":
		default:
			source = "json"
		}
		item := apitesting.VarExtract{
			ID:      newLocalID("ext"),
			Name:    name,
			Source:  source,
			Target:  target,
			Scope:   scope,
			Enabled: enabled,
		}
		if prev, found := existingByName[name]; found && prev.ID != "" {
			item.ID = prev.ID
		}
		out = append(out, item)
	}
	return out
}

// FormatResponseHeaders formats response headers as `Name: Value` lines.
func FormatResponseHeaders(headers []apitesting.Header) string {
	if len(headers) == 0 {
		return ""
	}
	lines := make([]string, 0, len(headers))
	for _, h := range headers {
		name := strings.TrimSpace(h.Name)
		if name == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s: %s", name, h.Value))
	}
	return strings.Join(lines, "\n")
}

// FormatJSON pretty-prints a JSON document with 2-space indentation while
// preserving exact numeric precision (avoiding float64 scientific notation).
func FormatJSON(raw string) (string, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "\uFEFF"))
	if trimmed == "" {
		return "", nil
	}
	val := jsontext.Value(trimmed)
	if err := val.Indent(jsontext.WithIndent("  ")); err != nil {
		return raw, err
	}
	return string(val), nil
}

// MinifyJSON compacts a JSON document while preserving exact numeric precision.
func MinifyJSON(raw string) (string, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "\uFEFF"))
	if trimmed == "" {
		return "", nil
	}
	val := jsontext.Value(trimmed)
	if err := val.Compact(); err != nil {
		return raw, err
	}
	return string(val), nil
}

// BuildCurlCommand delegates to apitesting.BuildCurlCommand for consistent cURL generation.
func BuildCurlCommand(req apitesting.Request, vars map[string]string, colAuth *apitesting.AuthConfig, colHeaders []apitesting.Header) string {
	return apitesting.BuildCurlCommand(req, vars, colAuth, colHeaders)
}

// FilterRequests filters requests case-insensitively across name, method, URL, and folder.
func FilterRequests(requests []apitesting.Request, query string) []apitesting.Request {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		out := make([]apitesting.Request, len(requests))
		copy(out, requests)
		return out
	}
	out := make([]apitesting.Request, 0, len(requests))
	for _, req := range requests {
		if strings.Contains(strings.ToLower(req.Name), q) ||
			strings.Contains(strings.ToLower(req.Method), q) ||
			strings.Contains(strings.ToLower(req.URL), q) ||
			strings.Contains(strings.ToLower(req.Folder), q) {
			out = append(out, req)
		}
	}
	return out
}

// FormatRunnerSummary builds a concise one-line summary of a batch collection run.
func FormatRunnerSummary(res *apitesting.CollectionRunResult, running bool) string {
	if running {
		if res != nil && res.Total > 0 {
			return fmt.Sprintf("正在批量运行 (%d/%d) · 通过 %d / 失败 %d...", len(res.Items), res.Total, res.Passed, res.Failed)
		}
		return "正在批量运行集合中的请求..."
	}
	if res == nil {
		return "点击左侧「批量运行」可按顺序执行当前集合中的所有请求。"
	}
	if res.Total == 0 {
		if strings.TrimSpace(res.Message) != "" {
			return res.Message
		}
		return "没有可运行的请求"
	}
	return fmt.Sprintf("%s · 通过 %d / 失败 %d / 共 %d · 耗时 %d ms",
		firstNonEmpty(res.Message, "批量运行完成"),
		res.Passed,
		res.Failed,
		res.Total,
		res.DurationMs,
	)
}

// FormatGitStatusSummary builds a readable multi-line status report for the Git panel.
func FormatGitStatusSummary(st *apitesting.GitStatus, busy bool) string {
	if busy {
		return "正在执行 Git 同步操作..."
	}
	if st == nil {
		return "尚未绑定 Git 仓库。选择或填写本地目录并点击「保存配置」即可将集合同步到 Git。"
	}
	var parts []string
	state := "已同步"
	if !st.OK {
		state = "异常"
	} else if st.Dirty {
		state = fmt.Sprintf("有 %d 项未提交变更", len(st.Files))
	}
	branch := firstNonEmpty(st.Branch, "-")
	parts = append(parts, fmt.Sprintf("状态：%s · 分支：%s", state, branch))
	if st.Message != "" {
		parts = append(parts, "消息："+st.Message)
	}
	if st.Error != "" {
		parts = append(parts, "错误："+st.Error)
	}
	if len(st.Files) > 0 {
		preview := st.Files
		if len(preview) > 5 {
			preview = preview[:5]
		}
		parts = append(parts, "变更文件："+strings.Join(preview, ", "))
	}
	return strings.Join(parts, "\n")
}

func detectResponseLanguage(res *apitesting.RunResult) string {
	if res == nil {
		return ""
	}
	mediaType, _, err := mime.ParseMediaType(res.ContentType)
	if err != nil {
		mediaType = strings.TrimSpace(strings.Split(res.ContentType, ";")[0])
	}
	ct := strings.ToLower(strings.TrimSpace(mediaType))
	switch {
	case strings.Contains(ct, "json"):
		return "json"
	case strings.Contains(ct, "html"):
		return "html"
	case strings.Contains(ct, "xml"):
		return "xml"
	case strings.Contains(ct, "javascript") || strings.Contains(ct, "ecmascript"):
		return "javascript"
	case strings.Contains(ct, "yaml"):
		return "yaml"
	case strings.Contains(ct, "graphql"):
		return "graphql"
	case strings.Contains(ct, "css"):
		return "css"
	}
	trimmed := strings.TrimSpace(res.Body)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return "json"
	}
	if strings.HasPrefix(trimmed, "<!DOCTYPE html") || strings.HasPrefix(strings.ToLower(trimmed), "<html") {
		return "html"
	}
	if strings.HasPrefix(trimmed, "<") {
		return "xml"
	}
	return ""
}

func syntaxLanguageForBodyMode(mode string) *syntax.Language {
	switch normalizeBodyMode(mode) {
	case "json":
		return syntax.LanguageNamed("json")
	case "xml":
		return syntax.LanguageNamed("xml")
	case "graphql":
		if lang := syntax.LanguageNamed("graphql"); lang != nil {
			return lang
		}
		return syntax.LanguageNamed("javascript")
	default:
		return nil
	}
}

func syntaxLanguageForResponse(res *apitesting.RunResult) *syntax.Language {
	langName := detectResponseLanguage(res)
	if langName == "" {
		return nil
	}
	if lang := syntax.LanguageNamed(langName); lang != nil {
		return lang
	}
	if langName == "graphql" {
		return syntax.LanguageNamed("javascript")
	}
	return nil
}

func parsedMediaType(ct string) string {
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		mediaType = strings.TrimSpace(strings.Split(ct, ";")[0])
	}
	return strings.ToLower(strings.TrimSpace(mediaType))
}

func isSVGResponse(res *apitesting.RunResult) bool {
	if res == nil {
		return false
	}
	return parsedMediaType(res.ContentType) == "image/svg+xml"
}

func isImageResponse(res *apitesting.RunResult) bool {
	if res == nil {
		return false
	}
	mt := parsedMediaType(res.ContentType)
	return strings.HasPrefix(mt, "image/")
}

func isOpaqueBinaryResponse(res *apitesting.RunResult) bool {
	if res == nil {
		return false
	}
	return res.BodyBase64 != "" && !isImageResponse(res)
}

func decodeResponseImage(res *apitesting.RunResult) (ui.ImageSource, bool) {
	if res == nil {
		return nil, false
	}
	if isSVGResponse(res) {
		if strings.TrimSpace(res.Body) == "" {
			return nil, false
		}
		if svg, err := ui.ParseSVG([]byte(res.Body)); err == nil && svg != nil {
			return svg, true
		}
		return nil, false
	}
	if isImageResponse(res) && res.BodyBase64 != "" {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(res.BodyBase64))
		if err != nil || len(raw) == 0 {
			return nil, false
		}
		if bmp := mygoui.DecodeImageBytes(raw); bmp != nil {
			return bmp, true
		}
	}
	return nil, false
}

func defaultResponseFilename(res *apitesting.RunResult) string {
	if res == nil {
		return "response.txt"
	}
	mt := parsedMediaType(res.ContentType)
	switch {
	case strings.Contains(mt, "json"):
		return "response.json"
	case mt == "image/svg+xml":
		return "response.svg"
	case mt == "image/png":
		return "response.png"
	case mt == "image/jpeg":
		return "response.jpg"
	case mt == "image/gif":
		return "response.gif"
	case mt == "image/webp":
		return "response.webp"
	case mt == "image/bmp":
		return "response.bmp"
	case strings.Contains(mt, "html"):
		return "response.html"
	case strings.Contains(mt, "xml"):
		return "response.xml"
	case strings.Contains(mt, "yaml"):
		return "response.yaml"
	case strings.Contains(mt, "javascript"):
		return "response.js"
	case mt == "audio/mpeg":
		return "response.mp3"
	case mt == "application/pdf":
		return "response.pdf"
	case res.BodyBase64 != "":
		return "response.bin"
	default:
		return "response.txt"
	}
}

// reqTreeNode represents either a folder group or a request leaf in the sidebar ui.Tree.
type reqTreeNode struct {
	Key      string
	IsFolder bool
	Folder   string
	Label    string
	Method   string
	ReqID    string
	Count    int
	Children []reqTreeNode
}

func (n reqTreeNode) Equal(other reqTreeNode) bool {
	if n.Key != other.Key || n.IsFolder != other.IsFolder || n.Folder != other.Folder ||
		n.Label != other.Label || n.Method != other.Method || n.ReqID != other.ReqID || n.Count != other.Count {
		return false
	}
	if len(n.Children) != len(other.Children) {
		return false
	}
	for i := range n.Children {
		if !n.Children[i].Equal(other.Children[i]) {
			return false
		}
	}
	return true
}

func buildRequestTree(requests []apitesting.Request, query string) ([]reqTreeNode, []string) {
	filtered := FilterRequests(requests, query)
	if len(filtered) == 0 {
		return nil, nil
	}

	folderOrder := make([]string, 0)
	byFolder := make(map[string][]reqTreeNode)
	rootLeaves := make([]reqTreeNode, 0)

	for _, req := range filtered {
		leaf := reqTreeNode{
			Key:      req.ID,
			IsFolder: false,
			Folder:   strings.TrimSpace(req.Folder),
			Label:    mygoui.SingleLineText(firstNonEmpty(req.Name, req.URL, "未命名请求")),
			Method:   normalizeMethod(req.Method),
			ReqID:    req.ID,
		}
		folder := strings.TrimSpace(req.Folder)
		if folder == "" {
			rootLeaves = append(rootLeaves, leaf)
			continue
		}
		if _, exists := byFolder[folder]; !exists {
			folderOrder = append(folderOrder, folder)
		}
		byFolder[folder] = append(byFolder[folder], leaf)
	}

	sort.Strings(folderOrder)
	roots := make([]reqTreeNode, 0, len(folderOrder)+len(rootLeaves))
	folderKeys := make([]string, 0, len(folderOrder))
	for _, folder := range folderOrder {
		kids := byFolder[folder]
		fKey := "folder:" + folder
		folderKeys = append(folderKeys, fKey)
		roots = append(roots, reqTreeNode{
			Key:      fKey,
			IsFolder: true,
			Folder:   folder,
			Label:    mygoui.SingleLineText(folder),
			Count:    len(kids),
			Children: kids,
		})
	}
	roots = append(roots, rootLeaves...)
	return roots, folderKeys
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func newLocalID(prefix string) string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err == nil {
		return fmt.Sprintf("%s-%s", prefix, hex.EncodeToString(b[:]))
	}
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
}

func cloneCollection(col apitesting.Collection) apitesting.Collection {
	out := col
	if col.Auth != nil {
		a := *col.Auth
		out.Auth = &a
	}
	if col.Headers != nil {
		out.Headers = append([]apitesting.Header(nil), col.Headers...)
	}
	if col.Variables != nil {
		out.Variables = append([]apitesting.Variable(nil), col.Variables...)
	}
	if col.Environments != nil {
		out.Environments = make([]apitesting.Environment, len(col.Environments))
		for i, env := range col.Environments {
			copiedEnv := env
			if env.Variables != nil {
				copiedEnv.Variables = append([]apitesting.Variable(nil), env.Variables...)
			}
			out.Environments[i] = copiedEnv
		}
	}
	if col.Requests != nil {
		out.Requests = make([]apitesting.Request, len(col.Requests))
		for i, req := range col.Requests {
			out.Requests[i] = cloneRequest(req)
		}
	}
	return out
}

func cloneRequest(req apitesting.Request) apitesting.Request {
	out := req
	if req.Auth != nil {
		a := *req.Auth
		out.Auth = &a
	}
	if req.Settings != nil {
		st := *req.Settings
		if req.Settings.FollowRedirects != nil {
			v := *req.Settings.FollowRedirects
			st.FollowRedirects = &v
		}
		out.Settings = &st
	}
	if req.Params != nil {
		out.Params = append([]apitesting.Param(nil), req.Params...)
	}
	if req.Headers != nil {
		out.Headers = append([]apitesting.Header(nil), req.Headers...)
	}
	if req.FormFields != nil {
		out.FormFields = append([]apitesting.FormField(nil), req.FormFields...)
	}
	if req.Vars != nil {
		out.Vars = append([]apitesting.VarExtract(nil), req.Vars...)
	}
	if req.Assertions != nil {
		out.Assertions = append([]apitesting.Assertion(nil), req.Assertions...)
	}
	return out
}
