package apitestingui

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json/jsontext"
	"fmt"
	"net/url"
	"strings"
	"time"

	"fancun/internal/apitesting"

	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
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
	{Value: "json", Label: "JSON (json)"},
	{Value: "text", Label: "纯文本 (text)"},
	{Value: "form", Label: "表单 (form-urlencoded)"},
	{Value: "xml", Label: "XML (xml)"},
	{Value: "graphql", Label: "GraphQL"},
}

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

var apiKeyLocations = []struct {
	Value string
	Label string
}{
	{Value: "header", Label: "Header"},
	{Value: "query", Label: "Query 参数"},
}

func httpMethodOptions() []field.SelectOption {
	opts := make([]field.SelectOption, len(httpMethods))
	for i, m := range httpMethods {
		opts[i] = field.SelectOption{Value: m, Label: m}
	}
	return opts
}

func bodyModeOptions() []field.SelectOption {
	opts := make([]field.SelectOption, len(bodyModes))
	for i, m := range bodyModes {
		opts[i] = field.SelectOption{Value: m.Value, Label: m.Label}
	}
	return opts
}

func authModeOptions() []field.SelectOption {
	opts := make([]field.SelectOption, len(authModes))
	for i, m := range authModes {
		opts[i] = field.SelectOption{Value: m.Value, Label: m.Label}
	}
	return opts
}

func apiKeyInOptions() []field.SelectOption {
	opts := make([]field.SelectOption, len(apiKeyLocations))
	for i, m := range apiKeyLocations {
		opts[i] = field.SelectOption{Value: m.Value, Label: m.Label}
	}
	return opts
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
	case "json", "text", "form", "xml", "graphql":
		return lower
	case "form-urlencoded", "urlencoded":
		return "form"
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

// methodTagColor maps an HTTP method to a Lobe TagColor preset.
func methodTagColor(method string) display.TagColor {
	switch normalizeMethod(method) {
	case "GET":
		return display.TagBlue
	case "POST":
		return display.TagCyan
	case "PUT", "PATCH":
		return display.TagOrange
	case "DELETE":
		return display.TagRed
	default:
		return display.TagGray
	}
}

// responseStatusSummary returns a concise status pill label and Lobe TagColor.
func responseStatusSummary(res *apitesting.RunResult, running bool) (label string, color display.TagColor) {
	if running {
		if res != nil && res.StatusCode > 0 {
			if res.Streaming {
				return fmt.Sprintf("%d · 流式接收中", res.StatusCode), display.TagProcessing
			}
			return fmt.Sprintf("%d · 接收中...", res.StatusCode), display.TagProcessing
		}
		return "请求中...", display.TagProcessing
	}
	if res == nil {
		return "就绪", display.TagGray
	}
	if !res.OK && res.StatusCode == 0 {
		if strings.TrimSpace(res.Message) != "" {
			return res.Message, display.TagError
		}
		return "请求失败", display.TagError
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
		return text, display.TagError
	case res.StatusCode >= 400:
		return text, display.TagWarning
	case res.StatusCode >= 300:
		return text, display.TagInfo
	case res.StatusCode >= 200:
		return text, display.TagSuccess
	default:
		return text, display.TagGray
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

// FormatAssertionsText serializes assertions to concise per-line expressions:
//   - status equals 200
//   - json $.ok equals true
//   - header Content-Type contains application/json
//   - response_time less_than 1000
// Disabled entries are prefixed with `# `.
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

// BuildCurlCommand constructs a portable curl invocation for req with variable interpolation.
func BuildCurlCommand(req apitesting.Request, vars map[string]string, colAuth *apitesting.AuthConfig, colHeaders []apitesting.Header) string {
	resolve := func(s string) string {
		out := s
		for k, v := range vars {
			out = strings.ReplaceAll(out, "{{"+k+"}}", v)
		}
		return out
	}

	method := normalizeMethod(req.Method)
	rawURL := strings.TrimSpace(resolve(req.URL))
	if rawURL == "" {
		rawURL = "https://example.com"
	}

	// Substitute path params and append enabled query params.
	queryPairs := make([][2]string, 0)
	for _, p := range req.Params {
		if !p.Enabled || strings.TrimSpace(p.Name) == "" {
			continue
		}
		val := resolve(p.Value)
		if p.Type == "path" {
			rawURL = strings.ReplaceAll(rawURL, ":"+p.Name, url.PathEscape(val))
			rawURL = strings.ReplaceAll(rawURL, "{"+p.Name+"}", url.PathEscape(val))
		} else {
			queryPairs = append(queryPairs, [2]string{p.Name, val})
		}
	}
	if len(queryPairs) > 0 {
		if parsed, err := url.Parse(rawURL); err == nil {
			q := parsed.Query()
			for _, kv := range queryPairs {
				q.Add(kv[0], kv[1])
			}
			parsed.RawQuery = q.Encode()
			rawURL = parsed.String()
		}
	}

	var parts []string
	parts = append(parts, "curl", "-X", method)

	// Merge collection headers + request headers (request takes precedence).
	seenHeader := make(map[string]bool)
	appendHeader := func(name, value string) {
		k := strings.ToLower(strings.TrimSpace(name))
		if k == "" || seenHeader[k] {
			return
		}
		seenHeader[k] = true
		parts = append(parts, "-H", shellQuote(fmt.Sprintf("%s: %s", strings.TrimSpace(name), value)))
	}
	for _, h := range req.Headers {
		if h.Enabled {
			appendHeader(h.Name, resolve(h.Value))
		}
	}
	for _, h := range colHeaders {
		if h.Enabled {
			appendHeader(h.Name, resolve(h.Value))
		}
	}

	// Apply effective auth.
	effAuth := req.Auth
	if effAuth != nil && normalizeAuthType(effAuth.Type) == "inherit" {
		effAuth = colAuth
	}
	if effAuth != nil {
		switch normalizeAuthType(effAuth.Type) {
		case "bearer":
			if tok := strings.TrimSpace(resolve(effAuth.Token)); tok != "" {
				appendHeader("Authorization", "Bearer "+tok)
			}
		case "basic":
			u := resolve(effAuth.Username)
			p := resolve(effAuth.Password)
			if u != "" || p != "" {
				parts = append(parts, "-u", shellQuote(u+":"+p))
			}
		case "apikey":
			k := strings.TrimSpace(resolve(effAuth.Key))
			v := resolve(effAuth.Value)
			if k != "" {
				if normalizeAPIKeyIn(effAuth.In) == "query" {
					if parsed, err := url.Parse(rawURL); err == nil {
						q := parsed.Query()
						q.Set(k, v)
						parsed.RawQuery = q.Encode()
						rawURL = parsed.String()
					}
				} else {
					appendHeader(k, v)
				}
			}
		}
	}

	bodyMode := normalizeBodyMode(req.BodyType)
	if bodyMode != "none" && method != "GET" && method != "HEAD" {
		body := resolve(req.Body)
		if body != "" {
			switch bodyMode {
			case "json":
				appendHeader("Content-Type", "application/json")
			case "xml":
				appendHeader("Content-Type", "application/xml")
			case "form":
				appendHeader("Content-Type", "application/x-www-form-urlencoded")
			case "text":
				appendHeader("Content-Type", "text/plain; charset=utf-8")
			}
			parts = append(parts, "--data-raw", shellQuote(body))
		}
	}

	parts = append(parts, shellQuote(rawURL))
	return strings.Join(parts, " ")
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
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
		return "尚未绑定 Git 仓库。填写本地目录并点击「保存配置」即可将集合同步到 Git。"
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
	ct := strings.ToLower(strings.TrimSpace(res.ContentType))
	switch {
	case strings.Contains(ct, "json"):
		return "json"
	case strings.Contains(ct, "xml"):
		return "xml"
	case strings.Contains(ct, "html"):
		return "html"
	}
	trimmed := strings.TrimSpace(res.Body)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return "json"
	}
	return ""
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
		s := *req.Settings
		if req.Settings.FollowRedirects != nil {
			v := *req.Settings.FollowRedirects
			s.FollowRedirects = &v
		}
		out.Settings = &s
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
