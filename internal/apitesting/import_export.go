package apitesting

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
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

// ParseCurlCommand parses a shell cURL command (including multiline continuations,
// single/double/ANSI-C quoting, form/multipart, basic auth, settings, and GraphQL)
// into a normalized apitesting.Request.
func ParseCurlCommand(raw string) (Request, error) {
	tokens, err := tokenizeCurlCommand(raw)
	if err != nil {
		return Request{}, err
	}
	if len(tokens) == 0 {
		return Request{}, errors.New("cURL 命令为空")
	}

	idx := 0
	if first := strings.ToLower(strings.TrimSpace(tokens[0])); first == "curl" || first == "curl.exe" {
		idx = 1
	}

	req := Request{
		ID:         newID("req"),
		Method:     "",
		BodyType:   "none",
		Params:     []Param{},
		Headers:    []Header{},
		Assertions: []Assertion{},
		UpdatedAt:  time.Now().Unix(),
	}
	var (
		explicitMethod string
		useGet         bool
		dataParts      []string
		urlEncodeParts []string
		formParts      []string
		settings       RequestSettings
		hasSettings    bool
		contentType    string
	)

	nextArg := func(flag string) (string, error) {
		if idx+1 >= len(tokens) {
			return "", fmt.Errorf("参数 %s 缺少值", flag)
		}
		idx++
		return tokens[idx], nil
	}

	addHeader := func(rawHdr string) {
		k, v, ok := strings.Cut(rawHdr, ":")
		if !ok {
			return
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" {
			return
		}
		if strings.EqualFold(k, "Content-Type") {
			contentType = v
		}
		req.Headers = append(req.Headers, Header{
			ID:      newID("hdr"),
			Name:    k,
			Value:   v,
			Enabled: true,
		})
	}

	for ; idx < len(tokens); idx++ {
		tok := tokens[idx]
		if tok == "" {
			continue
		}

		// Handle --flag=value long options.
		longFlag := tok
		longVal := ""
		hasLongVal := false
		if strings.HasPrefix(tok, "--") {
			if eq := strings.IndexByte(tok, '='); eq > 2 {
				longFlag = tok[:eq]
				longVal = tok[eq+1:]
				hasLongVal = true
			}
		}
		takeLongVal := func() (string, error) {
			if hasLongVal {
				return longVal, nil
			}
			return nextArg(longFlag)
		}

		switch longFlag {
		case "-X", "--request":
			val, err := takeLongVal()
			if err != nil {
				return Request{}, err
			}
			explicitMethod = strings.ToUpper(strings.TrimSpace(val))
		case "--url":
			val, err := takeLongVal()
			if err != nil {
				return Request{}, err
			}
			req.URL = strings.TrimSpace(val)
		case "-H", "--header":
			val, err := takeLongVal()
			if err != nil {
				return Request{}, err
			}
			addHeader(val)
		case "-A", "--user-agent":
			val, err := takeLongVal()
			if err != nil {
				return Request{}, err
			}
			addHeader("User-Agent: " + val)
		case "-e", "--referer":
			val, err := takeLongVal()
			if err != nil {
				return Request{}, err
			}
			addHeader("Referer: " + val)
		case "-b", "--cookie":
			val, err := takeLongVal()
			if err != nil {
				return Request{}, err
			}
			addHeader("Cookie: " + val)
		case "-d", "--data", "--data-raw", "--data-binary", "--data-ascii":
			val, err := takeLongVal()
			if err != nil {
				return Request{}, err
			}
			dataParts = append(dataParts, val)
		case "--data-urlencode":
			val, err := takeLongVal()
			if err != nil {
				return Request{}, err
			}
			urlEncodeParts = append(urlEncodeParts, val)
		case "-F", "--form", "--form-string":
			val, err := takeLongVal()
			if err != nil {
				return Request{}, err
			}
			formParts = append(formParts, val)
		case "-u", "--user":
			val, err := takeLongVal()
			if err != nil {
				return Request{}, err
			}
			user, pass, _ := strings.Cut(val, ":")
			req.Auth = &AuthConfig{Type: "basic", Username: user, Password: pass}
		case "-k", "--insecure":
			settings.InsecureSkipVerify = true
			hasSettings = true
		case "-L", "--location":
			follow := true
			settings.FollowRedirects = &follow
			hasSettings = true
		case "-m", "--max-time":
			val, err := takeLongVal()
			if err != nil {
				return Request{}, err
			}
			if sec, parseErr := strconv.ParseFloat(strings.TrimSpace(val), 64); parseErr == nil && sec > 0 {
				secInt := int(math.Ceil(sec))
				if secInt > maxTimeoutSeconds {
					secInt = maxTimeoutSeconds
				}
				settings.TimeoutSeconds = secInt
				hasSettings = true
			}
		case "-G", "--get":
			useGet = true
		case "-I", "--head":
			if explicitMethod == "" {
				explicitMethod = http.MethodHead
			}
		case "--compressed", "-s", "--silent", "-S", "--show-error", "-i", "--include", "-v", "--verbose", "--http1.1", "--http2", "-f", "--fail", "--globoff", "-g", "-N", "--no-buffer":
			// Known boolean flags that take no argument.
		case "-o", "--output", "-w", "--write-out", "-x", "--proxy", "--connect-timeout", "--cacert", "--cert", "--key", "--resolve":
			// Known value flags ignored in request model.
			if !hasLongVal {
				_, _ = nextArg(longFlag)
			}
		default:
			// Handle attached short flags like -XPOST, -HAccept:..., or clustered bool flags like -sSLk.
			if strings.HasPrefix(tok, "-") && !strings.HasPrefix(tok, "--") && len(tok) > 2 {
				switch tok[1] {
				case 'X':
					explicitMethod = strings.ToUpper(strings.TrimSpace(tok[2:]))
					continue
				case 'H':
					addHeader(tok[2:])
					continue
				case 'd':
					dataParts = append(dataParts, tok[2:])
					continue
				case 'F':
					formParts = append(formParts, tok[2:])
					continue
				case 'u':
					user, pass, _ := strings.Cut(tok[2:], ":")
					req.Auth = &AuthConfig{Type: "basic", Username: user, Password: pass}
					continue
				case 'm':
					if sec, parseErr := strconv.ParseFloat(strings.TrimSpace(tok[2:]), 64); parseErr == nil && sec > 0 {
						secInt := int(math.Ceil(sec))
						if secInt > maxTimeoutSeconds {
							secInt = maxTimeoutSeconds
						}
						settings.TimeoutSeconds = secInt
						hasSettings = true
					}
					continue
				default:
					// Clustered short boolean flags like -sSLk
					allShortBool := true
					for _, ch := range tok[1:] {
						switch ch {
						case 'k':
							settings.InsecureSkipVerify = true
							hasSettings = true
						case 'L':
							follow := true
							settings.FollowRedirects = &follow
							hasSettings = true
						case 'G':
							useGet = true
						case 'I':
							if explicitMethod == "" {
								explicitMethod = http.MethodHead
							}
						case 's', 'S', 'i', 'v', 'f', 'g', 'N':
						default:
							allShortBool = false
						}
					}
					if allShortBool {
						continue
					}
				}
			}
			if !strings.HasPrefix(tok, "-") && req.URL == "" {
				req.URL = strings.TrimSpace(tok)
			}
		}
	}

	if strings.TrimSpace(req.URL) == "" {
		return Request{}, errors.New("未在 cURL 命令中识别到 URL")
	}

	if hasSettings {
		req.Settings = &settings
	}

	// Determine method
	if explicitMethod != "" {
		req.Method = explicitMethod
	} else if useGet {
		req.Method = http.MethodGet
	} else if len(formParts) > 0 || len(dataParts) > 0 || len(urlEncodeParts) > 0 {
		req.Method = http.MethodPost
	} else {
		req.Method = http.MethodGet
	}

	// Handle -G (--get): move data pairs to query params.
	if useGet && (len(dataParts) > 0 || len(urlEncodeParts) > 0) {
		for _, part := range append(dataParts, urlEncodeParts...) {
			for _, pair := range strings.Split(part, "&") {
				if strings.TrimSpace(pair) == "" {
					continue
				}
				k, v, _ := strings.Cut(pair, "=")
				if decK, err := url.QueryUnescape(k); err == nil {
					k = decK
				}
				if decV, err := url.QueryUnescape(v); err == nil {
					v = decV
				}
				req.Params = append(req.Params, Param{ID: newID("param"), Name: k, Value: v, Type: "query", Enabled: true})
			}
		}
	} else if len(formParts) > 0 {
		req.BodyType = "multipart"
		for _, part := range formParts {
			name, val, ok := strings.Cut(part, "=")
			if !ok {
				continue
			}
			name = strings.TrimSpace(name)
			ftype := "text"
			if strings.HasPrefix(val, "@") {
				ftype = "file"
				val = strings.TrimPrefix(val, "@")
				// Strip optional curl metadata like ;type=image/png or ;filename=a.png
				if semi := strings.IndexByte(val, ';'); semi >= 0 {
					val = val[:semi]
				}
				val = strings.Trim(val, `"'`)
			}
			req.FormFields = append(req.FormFields, FormField{
				ID:      newID("fld"),
				Name:    name,
				Value:   val,
				Type:    ftype,
				Enabled: true,
			})
		}
	} else if len(urlEncodeParts) > 0 {
		req.BodyType = "form"
		all := append(append([]string{}, dataParts...), urlEncodeParts...)
		for _, part := range all {
			name, val, ok := strings.Cut(part, "=")
			if !ok {
				req.FormFields = append(req.FormFields, FormField{ID: newID("fld"), Name: part, Value: "", Type: "text", Enabled: true})
				continue
			}
			req.FormFields = append(req.FormFields, FormField{ID: newID("fld"), Name: name, Value: val, Type: "text", Enabled: true})
		}
	} else if len(dataParts) > 0 {
		ctLower := strings.ToLower(contentType)
		joined := strings.Join(dataParts, "&")
		if len(dataParts) == 1 {
			joined = dataParts[0]
		} else if !strings.Contains(ctLower, "x-www-form-urlencoded") {
			joined = strings.Join(dataParts, "\n")
		}

		if strings.Contains(ctLower, "x-www-form-urlencoded") {
			req.BodyType = "form"
			if parsedForm, parseErr := url.ParseQuery(joined); parseErr == nil && len(parsedForm) > 0 {
				keys := make([]string, 0, len(parsedForm))
				for k := range parsedForm {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					for _, v := range parsedForm[k] {
						req.FormFields = append(req.FormFields, FormField{ID: newID("fld"), Name: k, Value: v, Type: "text", Enabled: true})
					}
				}
			} else {
				req.Body = joined
			}
		} else if gqlQuery, gqlVars, isGQL := detectGraphQLPayload(joined, req.URL); isGQL {
			req.BodyType = "graphql"
			req.Body = gqlQuery
			req.GraphQLVariables = gqlVars
		} else if strings.Contains(ctLower, "json") || looksLikeJSON(joined) {
			req.BodyType = "json"
			req.Body = joined
		} else if strings.Contains(ctLower, "xml") || strings.HasPrefix(strings.TrimSpace(joined), "<") {
			req.BodyType = "xml"
			req.Body = joined
		} else {
			req.BodyType = "text"
			req.Body = joined
		}
	}

	req.Name = defaultRequestNameFromURL(req.Method, req.URL)
	return normalizeRequest(req), nil
}

func detectGraphQLPayload(rawBody string, rawURL string) (string, string, bool) {
	trimmed := strings.TrimSpace(rawBody)
	if !strings.HasPrefix(trimmed, "{") {
		return "", "", false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return "", "", false
	}
	rawQuery, ok := obj["query"]
	if !ok {
		return "", "", false
	}
	var queryStr string
	if err := json.Unmarshal(rawQuery, &queryStr); err != nil || strings.TrimSpace(queryStr) == "" {
		return "", "", false
	}
	for k := range obj {
		switch k {
		case "query", "variables", "operationName", "extensions":
		default:
			return "", "", false
		}
	}
	qTrim := strings.TrimSpace(queryStr)
	looksGQL := strings.Contains(strings.ToLower(rawURL), "graphql") ||
		strings.HasPrefix(qTrim, "query") ||
		strings.HasPrefix(qTrim, "mutation") ||
		strings.HasPrefix(qTrim, "subscription") ||
		strings.HasPrefix(qTrim, "{") ||
		strings.HasPrefix(qTrim, "fragment")
	if !looksGQL {
		return "", "", false
	}
	varsStr := ""
	if rawVars, hasVars := obj["variables"]; hasVars && len(rawVars) > 0 && string(rawVars) != "null" {
		var pretty any
		if err := json.Unmarshal(rawVars, &pretty); err == nil {
			if b, err := json.MarshalIndent(pretty, "", "  "); err == nil {
				varsStr = string(b)
			}
		} else {
			varsStr = string(rawVars)
		}
	}
	return queryStr, varsStr, true
}

func defaultRequestNameFromURL(method, rawURL string) string {
	method = normalizeMethod(method)
	if parsed, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
		p := strings.TrimSpace(parsed.Path)
		if p != "" && p != "/" {
			return method + " " + p
		}
		if parsed.Host != "" {
			return method + " " + parsed.Host
		}
	}
	return method + " 导入请求"
}

func tokenizeCurlCommand(input string) ([]string, error) {
	src := strings.ReplaceAll(input, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	var (
		tokens  []string
		cur     strings.Builder
		hasTok  bool
		inSing  bool
		inDoub  bool
		inAnsiC bool
	)
	flush := func() {
		if hasTok {
			tokens = append(tokens, cur.String())
			cur.Reset()
			hasTok = false
		}
	}

	n := len(src)
	for i := 0; i < n; i++ {
		ch := src[i]
		switch {
		case inAnsiC:
			if ch == '\'' {
				inAnsiC = false
				continue
			}
			if ch == '\\' && i+1 < n {
				i++
				switch src[i] {
				case 'n':
					cur.WriteByte('\n')
				case 'r':
					cur.WriteByte('\r')
				case 't':
					cur.WriteByte('\t')
				case '\'':
					cur.WriteByte('\'')
				case '"':
					cur.WriteByte('"')
				case '\\':
					cur.WriteByte('\\')
				default:
					cur.WriteByte('\\')
					cur.WriteByte(src[i])
				}
				continue
			}
			cur.WriteByte(ch)
		case inSing:
			if ch == '\'' {
				inSing = false
				continue
			}
			cur.WriteByte(ch)
		case inDoub:
			if ch == '"' {
				inDoub = false
				continue
			}
			if ch == '\\' && i+1 < n {
				next := src[i+1]
				if next == '\n' {
					i++
					continue
				}
				if next == '"' || next == '\\' || next == '$' || next == '`' {
					i++
					cur.WriteByte(next)
					continue
				}
			}
			cur.WriteByte(ch)
		default:
			if ch == '\\' && i+1 < n {
				if src[i+1] == '\n' {
					i++
					continue
				}
				i++
				cur.WriteByte(src[i])
				hasTok = true
				continue
			}
			// Windows cmd.exe line continuation `^\n`
			if ch == '^' && i+1 < n && src[i+1] == '\n' {
				i++
				continue
			}
			if ch == '$' && i+1 < n && src[i+1] == '\'' {
				inAnsiC = true
				hasTok = true
				i++
				continue
			}
			if ch == '\'' {
				inSing = true
				hasTok = true
				continue
			}
			if ch == '"' {
				inDoub = true
				hasTok = true
				continue
			}
			if ch == ' ' || ch == '\t' || ch == '\n' {
				flush()
				continue
			}
			cur.WriteByte(ch)
			hasTok = true
		}
	}
	if inSing || inDoub || inAnsiC {
		return nil, errors.New("cURL 命令存在未闭合的引号")
	}
	flush()
	return tokens, nil
}

// BuildCurlCommand constructs a portable curl invocation for req with multi-pass
// variable interpolation, segment-bounded path params, auth, form/multipart/graphql bodies,
// and request settings (-k, -L, --max-time).
func BuildCurlCommand(req Request, vars map[string]string, colAuth *AuthConfig, colHeaders []Header) string {
	normalized := normalizeRequest(req)
	resolve := func(s string) string {
		out, _ := applyVariables(s, vars)
		return out
	}

	method := normalized.Method
	resolvedURL, _ := resolveRequestURL(normalized.URL, normalized.Params, vars)
	if strings.TrimSpace(resolvedURL) == "" {
		resolvedURL = "https://example.com"
	}

	var parts []string
	parts = append(parts, "curl", "-X", method)

	// Request Settings flags (-k, -L, --max-time)
	if normalized.Settings != nil {
		if normalized.Settings.InsecureSkipVerify {
			parts = append(parts, "-k")
		}
		if normalized.Settings.FollowRedirects != nil && *normalized.Settings.FollowRedirects {
			parts = append(parts, "-L")
		}
		if normalized.Settings.TimeoutSeconds > 0 {
			parts = append(parts, "--max-time", strconv.Itoa(normalized.Settings.TimeoutSeconds))
		}
	}

	bodyMode := normalized.BodyType

	// Merge collection headers + request headers (request takes precedence).
	seenHeader := make(map[string]bool)
	appendHeader := func(name, value string) {
		k := strings.ToLower(strings.TrimSpace(name))
		if k == "" || seenHeader[k] {
			return
		}
		// Never emit a manual Content-Type for multipart so curl generates the boundary.
		if bodyMode == "multipart" && k == "content-type" {
			return
		}
		seenHeader[k] = true
		parts = append(parts, "-H", curlShellQuote(fmt.Sprintf("%s: %s", strings.TrimSpace(name), value)))
	}
	for _, h := range normalized.Headers {
		if h.Enabled {
			appendHeader(resolve(h.Name), resolve(h.Value))
		}
	}
	for _, h := range colHeaders {
		if h.Enabled {
			appendHeader(resolve(h.Name), resolve(h.Value))
		}
	}

	// Apply effective auth.
	effAuth := resolveEffectiveAuth(normalized.Auth, colAuth)
	if effAuth != nil {
		switch effAuth.Type {
		case "bearer":
			if tok := strings.TrimSpace(resolve(effAuth.Token)); tok != "" {
				appendHeader("Authorization", "Bearer "+tok)
			}
		case "basic":
			u := resolve(effAuth.Username)
			p := resolve(effAuth.Password)
			if u != "" || p != "" {
				parts = append(parts, "-u", curlShellQuote(u+":"+p))
			}
		case "apikey":
			k := strings.TrimSpace(resolve(effAuth.Key))
			v := resolve(effAuth.Value)
			if k != "" {
				if effAuth.In == "query" {
					if parsed, err := url.Parse(resolvedURL); err == nil {
						q := parsed.Query()
						q.Set(k, v)
						parsed.RawQuery = q.Encode()
						resolvedURL = parsed.String()
					}
				} else {
					appendHeader(k, v)
				}
			}
		}
	}

	if bodyMode != "none" && method != http.MethodGet && method != http.MethodHead {
		switch bodyMode {
		case "json":
			if body := resolve(normalized.Body); body != "" {
				appendHeader("Content-Type", "application/json")
				parts = append(parts, "--data-raw", curlShellQuote(body))
			}
		case "xml":
			if body := resolve(normalized.Body); body != "" {
				appendHeader("Content-Type", "application/xml")
				parts = append(parts, "--data-raw", curlShellQuote(body))
			}
		case "text":
			if body := resolve(normalized.Body); body != "" {
				appendHeader("Content-Type", "text/plain; charset=utf-8")
				parts = append(parts, "--data-raw", curlShellQuote(body))
			}
		case "form":
			if len(normalized.FormFields) > 0 {
				hasField := false
				for _, field := range normalized.FormFields {
					if !field.Enabled || strings.TrimSpace(field.Name) == "" {
						continue
					}
					if !hasField {
						appendHeader("Content-Type", "application/x-www-form-urlencoded")
						hasField = true
					}
					parts = append(parts, "--data-urlencode", curlShellQuote(resolve(field.Name)+"="+resolve(field.Value)))
				}
			} else if body := resolve(normalized.Body); body != "" {
				appendHeader("Content-Type", "application/x-www-form-urlencoded")
				parts = append(parts, "--data-raw", curlShellQuote(body))
			}
		case "multipart":
			for _, field := range normalized.FormFields {
				if !field.Enabled || strings.TrimSpace(field.Name) == "" {
					continue
				}
				name := resolve(field.Name)
				val := resolve(field.Value)
				if field.Type == "file" {
					if strings.TrimSpace(val) == "" {
						continue
					}
					parts = append(parts, "-F", curlShellQuote(name+"=@"+strings.TrimSpace(val)))
				} else {
					parts = append(parts, "-F", curlShellQuote(name+"="+val))
				}
			}
		case "graphql":
			queryText := resolve(normalized.Body)
			varsText := resolve(normalized.GraphQLVariables)
			payload := map[string]any{"query": queryText}
			if trimmed := strings.TrimSpace(varsText); trimmed != "" {
				var parsedVars any
				if err := json.Unmarshal([]byte(trimmed), &parsedVars); err == nil {
					payload["variables"] = parsedVars
				}
			}
			if raw, err := json.Marshal(payload); err == nil {
				appendHeader("Content-Type", "application/json")
				parts = append(parts, "--data-raw", curlShellQuote(string(raw)))
			}
		}
	}

	parts = append(parts, curlShellQuote(resolvedURL))
	return strings.Join(parts, " ")
}

func curlShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
