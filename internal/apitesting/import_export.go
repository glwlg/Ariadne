package apitesting

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type ExportResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Path    string `json:"path,omitempty"`
	Error   string `json:"error,omitempty"`
}

func (s *Service) ExportCollection(collectionID string, targetPath string) ExportResult {
	targetPath = strings.TrimSpace(targetPath)
	if targetPath == "" {
		return ExportResult{OK: false, Message: "请选择导出路径"}
	}
	s.mu.RLock()
	colIdx := s.collectionIndexLocked(collectionID)
	if colIdx < 0 {
		s.mu.RUnlock()
		return ExportResult{OK: false, Message: "集合不存在"}
	}
	col := cloneCollectionValue(s.collections[colIdx])
	s.mu.RUnlock()

	if filepath.Ext(targetPath) == "" {
		targetPath += ".json"
	}
	raw, err := json.MarshalIndent(col, "", "  ")
	if err != nil {
		return ExportResult{OK: false, Message: "导出序列化失败", Error: err.Error()}
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return ExportResult{OK: false, Message: "创建导出目录失败", Error: err.Error()}
	}
	if err := os.WriteFile(targetPath, append(raw, '\n'), 0o644); err != nil {
		return ExportResult{OK: false, Message: "写入导出文件失败", Error: err.Error()}
	}
	return ExportResult{OK: true, Message: "集合已导出", Path: targetPath}
}

func (s *Service) SaveResponseBody(targetPath string, content string) ExportResult {
	targetPath = strings.TrimSpace(targetPath)
	if targetPath == "" {
		return ExportResult{OK: false, Message: "请选择保存路径"}
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return ExportResult{OK: false, Message: "创建目录失败", Error: err.Error()}
	}
	if err := os.WriteFile(targetPath, []byte(content), 0o644); err != nil {
		return ExportResult{OK: false, Message: "保存响应失败", Error: err.Error()}
	}
	return ExportResult{OK: true, Message: "响应已保存", Path: targetPath}
}

func (s *Service) SaveResponseBinary(targetPath string, contentBase64 string) ExportResult {
	targetPath = strings.TrimSpace(targetPath)
	if targetPath == "" {
		return ExportResult{OK: false, Message: "请选择保存路径"}
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(contentBase64))
	if err != nil {
		return ExportResult{OK: false, Message: "二进制内容解码失败", Error: err.Error()}
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return ExportResult{OK: false, Message: "创建目录失败", Error: err.Error()}
	}
	if err := os.WriteFile(targetPath, raw, 0o644); err != nil {
		return ExportResult{OK: false, Message: "保存文件失败", Error: err.Error()}
	}
	return ExportResult{OK: true, Message: "媒体文件已保存", Path: targetPath}
}

// decodeBrunoDirectory walks a .bru collection directory and parses every request file.
func decodeBrunoDirectory(root string) ([]Request, error) {
	var requests []Request
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			base := strings.ToLower(d.Name())
			if base == ".git" || base == "node_modules" || base == "environments" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(d.Name()), ".bru") {
			return nil
		}
		lowerName := strings.ToLower(d.Name())
		if lowerName == "collection.bru" || lowerName == "folder.bru" {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		req, ok := parseBruRequest(string(raw), strings.TrimSuffix(d.Name(), filepath.Ext(d.Name())))
		if !ok {
			return nil
		}
		relDir, relErr := filepath.Rel(root, filepath.Dir(p))
		if relErr == nil && relDir != "." && relDir != "" {
			req.Folder = filepath.ToSlash(relDir)
		}
		requests = append(requests, req)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(requests, func(i, j int) bool {
		if requests[i].Folder != requests[j].Folder {
			return requests[i].Folder < requests[j].Folder
		}
		return requests[i].Name < requests[j].Name
	})
	return requests, nil
}

var bruBlockHeaderPattern = regexp.MustCompile(`^([a-z][a-z0-9:_-]*)\s*\{\s*$`)

// parseBruRequest parses plain-text .bru request files without external dependencies.
func parseBruRequest(source string, fallbackName string) (Request, bool) {
	blocks := parseBruBlocks(source)
	if len(blocks) == 0 {
		return Request{}, false
	}

	req := Request{
		ID:         newID("req"),
		Name:       firstNonEmpty(fallbackName, "导入请求"),
		Method:     http.MethodGet,
		BodyType:   "none",
		Params:     []Param{},
		Headers:    []Header{},
		Assertions: []Assertion{},
		UpdatedAt:  time.Now().Unix(),
	}

	if meta, ok := blocks["meta"]; ok {
		kv := parseBruKV(meta)
		if name := kv["name"]; name != "" {
			req.Name = name
		}
	}

	foundMethod := false
	authMode := ""
	bodyMode := ""
	for _, method := range []string{"get", "post", "put", "patch", "delete", "head", "options"} {
		body, ok := blocks[method]
		if !ok {
			continue
		}
		foundMethod = true
		req.Method = strings.ToUpper(method)
		kv := parseBruKV(body)
		if kv["url"] != "" {
			req.URL = kv["url"]
		}
		bodyMode = strings.ToLower(strings.TrimSpace(kv["body"]))
		authMode = strings.ToLower(strings.TrimSpace(kv["auth"]))
		break
	}
	if !foundMethod && req.URL == "" {
		return Request{}, false
	}

	for _, kv := range parseBruKVList(blocks["params:query"]) {
		req.Params = append(req.Params, Param{ID: newID("param"), Name: kv.key, Value: kv.val, Type: "query", Enabled: kv.enabled})
	}
	for _, kv := range parseBruKVList(blocks["params:path"]) {
		req.Params = append(req.Params, Param{ID: newID("param"), Name: kv.key, Value: kv.val, Type: "path", Enabled: kv.enabled})
	}
	for _, kv := range parseBruKVList(blocks["headers"]) {
		req.Headers = append(req.Headers, Header{ID: newID("hdr"), Name: kv.key, Value: kv.val, Enabled: kv.enabled})
	}

	switch authMode {
	case "inherit":
		req.Auth = &AuthConfig{Type: "inherit"}
	case "bearer":
		kv := parseBruKV(blocks["auth:bearer"])
		req.Auth = &AuthConfig{Type: "bearer", Token: kv["token"]}
	case "basic":
		kv := parseBruKV(blocks["auth:basic"])
		req.Auth = &AuthConfig{Type: "basic", Username: kv["username"], Password: kv["password"]}
	case "apikey":
		kv := parseBruKV(blocks["auth:apikey"])
		in := "header"
		if strings.EqualFold(kv["placement"], "queryparams") || strings.EqualFold(kv["placement"], "query") {
			in = "query"
		}
		req.Auth = &AuthConfig{Type: "apikey", Key: kv["key"], Value: kv["value"], In: in}
	}

	switch bodyMode {
	case "json":
		req.BodyType = "json"
		req.Body = strings.TrimSpace(blocks["body:json"])
	case "xml":
		req.BodyType = "xml"
		req.Body = strings.TrimSpace(blocks["body:xml"])
	case "text":
		req.BodyType = "text"
		req.Body = strings.TrimSpace(blocks["body:text"])
	case "graphql":
		req.BodyType = "graphql"
		req.Body = strings.TrimSpace(blocks["body:graphql"])
		req.GraphQLVariables = strings.TrimSpace(blocks["body:graphql:vars"])
	case "formurlencoded", "form-urlencoded":
		req.BodyType = "form"
		for _, kv := range parseBruKVList(blocks["body:form-urlencoded"]) {
			req.FormFields = append(req.FormFields, FormField{ID: newID("fld"), Name: kv.key, Value: kv.val, Type: "text", Enabled: kv.enabled})
		}
	case "multipartform", "multipart-form":
		req.BodyType = "multipart"
		for _, kv := range parseBruKVList(blocks["body:multipart-form"]) {
			ftype := "text"
			val := kv.val
			if strings.HasPrefix(val, "@file(") && strings.HasSuffix(val, ")") {
				ftype = "file"
				val = strings.TrimSuffix(strings.TrimPrefix(val, "@file("), ")")
			}
			req.FormFields = append(req.FormFields, FormField{ID: newID("fld"), Name: kv.key, Value: val, Type: ftype, Enabled: kv.enabled})
		}
	}

	for _, kv := range parseBruKVList(blocks["vars:post-response"]) {
		source, target := parseBruVarExpr(kv.val)
		req.Vars = append(req.Vars, VarExtract{ID: newID("ext"), Name: kv.key, Source: source, Target: target, Scope: "environment", Enabled: kv.enabled})
	}
	for _, kv := range parseBruKVList(blocks["assert"]) {
		if a, ok := parseBruAssertion(kv.key, kv.val, kv.enabled); ok {
			req.Assertions = append(req.Assertions, a)
		}
	}
	return req, true
}

func parseBruBlocks(source string) map[string]string {
	blocks := map[string]string{}
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	currentName := ""
	depth := 0
	var currentLines []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if currentName == "" {
			if m := bruBlockHeaderPattern.FindStringSubmatch(trimmed); len(m) == 2 {
				currentName = m[1]
				depth = 1
				currentLines = nil
			}
			continue
		}
		if trimmed == "}" && depth == 1 {
			blocks[currentName] = dedentLines(currentLines)
			currentName = ""
			depth = 0
			continue
		}
		if strings.HasSuffix(trimmed, "{") {
			depth++
		}
		if trimmed == "}" && depth > 1 {
			depth--
		}
		currentLines = append(currentLines, line)
	}
	return blocks
}

func dedentLines(lines []string) string {
	minIndent := -1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		indent := len(l) - len(strings.TrimLeft(l, " \t"))
		if minIndent < 0 || indent < minIndent {
			minIndent = indent
		}
	}
	if minIndent <= 0 {
		return strings.Join(lines, "\n")
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		if len(l) >= minIndent {
			out[i] = l[minIndent:]
		} else {
			out[i] = strings.TrimSpace(l)
		}
	}
	return strings.Join(out, "\n")
}

type bruKVItem struct {
	key     string
	val     string
	enabled bool
}

func parseBruKVList(block string) []bruKVItem {
	if strings.TrimSpace(block) == "" {
		return nil
	}
	var items []bruKVItem
	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		enabled := true
		if strings.HasPrefix(line, "~") {
			enabled = false
			line = strings.TrimSpace(line[1:])
		}
		colon := strings.Index(line, ":")
		if colon <= 0 {
			continue
		}
		items = append(items, bruKVItem{
			key:     strings.TrimSpace(line[:colon]),
			val:     strings.TrimSpace(line[colon+1:]),
			enabled: enabled,
		})
	}
	return items
}

func parseBruKV(block string) map[string]string {
	out := map[string]string{}
	for _, item := range parseBruKVList(block) {
		if item.enabled {
			out[item.key] = item.val
		}
	}
	return out
}

func parseBruVarExpr(expr string) (string, string) {
	expr = strings.TrimSpace(expr)
	switch {
	case strings.HasPrefix(expr, "res.body."):
		return "json", strings.TrimPrefix(expr, "res.body.")
	case expr == "res.body":
		return "body", ""
	case expr == "res.status":
		return "status", ""
	case strings.HasPrefix(expr, "res.headers"):
		target := strings.TrimPrefix(expr, "res.headers")
		target = strings.TrimPrefix(target, ".")
		target = strings.Trim(target, "[]'\"")
		return "header", target
	default:
		return "json", expr
	}
}

func parseBruAssertion(lhs string, rhs string, enabled bool) (Assertion, bool) {
	kind, target := parseBruVarExpr(lhs)
	if lhs == "res.responseTime" {
		kind, target = "response_time", ""
	}
	parts := strings.SplitN(strings.TrimSpace(rhs), " ", 2)
	opToken := strings.ToLower(parts[0])
	expected := ""
	if len(parts) == 2 {
		expected = strings.Trim(strings.TrimSpace(parts[1]), `"'`)
	}
	op := "equals"
	switch opToken {
	case "eq", "==":
		op = "equals"
	case "neq", "!=":
		op = "not_equals"
	case "contains":
		op = "contains"
	case "notcontains":
		op = "not_contains"
	case "matches":
		op = "matches"
	case "isdefined", "exists":
		op = "exists"
	case "lt", "<":
		op = "less_than"
	case "gt", ">":
		op = "greater_than"
	default:
		expected = strings.Trim(strings.TrimSpace(rhs), `"'`)
	}
	return Assertion{
		ID:       newID("ast"),
		Kind:     kind,
		Target:   target,
		Operator: op,
		Expected: expected,
		Enabled:  enabled,
	}, true
}
