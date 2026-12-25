package apitestingui

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image/color"
	"strings"
	"time"

	"fancun/internal/apitesting"
	"fancun/internal/fluiduiapp"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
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
	{Value: "form", Label: "表单 (form)"},
}

func httpMethodOptions() []fluidui.SelectOption {
	opts := make([]fluidui.SelectOption, len(httpMethods))
	for i, m := range httpMethods {
		opts[i] = fluidui.SelectOption{Value: m, Label: m}
	}
	return opts
}

func bodyModeOptions() []fluidui.SelectOption {
	opts := make([]fluidui.SelectOption, len(bodyModes))
	for i, m := range bodyModes {
		opts[i] = fluidui.SelectOption{Value: m.Value, Label: m.Label}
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
	case "json", "text", "form":
		return lower
	default:
		return "none"
	}
}

// methodBadgeColors returns foreground and background colors for HTTP method pills.
// Strictly uses fluiduiapp tokens (no green).
func methodBadgeColors(method string) (fg color.NRGBA, bg color.NRGBA) {
	switch normalizeMethod(method) {
	case "GET":
		return fluiduiapp.ColorPrimaryInk, fluiduiapp.ColorPrimarySoft
	case "POST":
		return fluiduiapp.ColorInfo, fluiduiapp.ColorInfoSoft
	case "PUT", "PATCH":
		return fluiduiapp.ColorWarning, fluiduiapp.ColorWarningSoft
	case "DELETE":
		return fluiduiapp.ColorDanger, fluiduiapp.ColorDangerSoft
	default:
		return fluiduiapp.ColorMuted, fluiduiapp.ColorSubtleBg
	}
}

// responseStatusSummary returns a concise status pill label and accent color using fluiduiapp tokens.
func responseStatusSummary(res *apitesting.RunResult, running bool) (label string, fg color.NRGBA) {
	if running {
		if res != nil && res.StatusCode > 0 {
			if res.Streaming {
				return fmt.Sprintf("%d · 流式接收中", res.StatusCode), fluiduiapp.ColorPrimaryInk
			}
			return fmt.Sprintf("%d · 接收中...", res.StatusCode), fluiduiapp.ColorPrimaryInk
		}
		return "请求中...", fluiduiapp.ColorPrimaryInk
	}
	if res == nil {
		return "就绪", fluiduiapp.ColorMuted
	}
	if !res.OK && res.StatusCode == 0 {
		if strings.TrimSpace(res.Message) != "" {
			return res.Message, fluiduiapp.ColorDanger
		}
		return "请求失败", fluiduiapp.ColorDanger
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
		return text, fluiduiapp.ColorDanger
	case res.StatusCode >= 400:
		return text, fluiduiapp.ColorWarning
	case res.StatusCode >= 300:
		return text, fluiduiapp.ColorInfo
	case res.StatusCode >= 200:
		return text, fluiduiapp.ColorPrimaryInk
	default:
		return text, fluiduiapp.ColorMuted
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

// FormatJSON pretty-prints a JSON document with 2-space indentation.
func FormatJSON(raw string) (string, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "\uFEFF"))
	if trimmed == "" {
		return "", nil
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return raw, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(parsed); err != nil {
		return raw, err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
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
