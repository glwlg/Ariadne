package apitesting

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"mime/multipart"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ResponseTiming struct {
	DNSMs      int64 `json:"dnsMs"`
	ConnectMs  int64 `json:"connectMs"`
	TLSMs      int64 `json:"tlsMs"`
	TTFBMs     int64 `json:"ttfbMs"`
	DownloadMs int64 `json:"downloadMs"`
	TotalMs    int64 `json:"totalMs"`
}

type timingRecorder struct {
	mu           sync.Mutex
	start        time.Time
	dnsStart     time.Time
	dnsMs        int64
	connectStart time.Time
	connectMs    int64
	tlsStart     time.Time
	tlsMs        int64
	firstByteAt  time.Time
}

func newTimingContext(ctx context.Context) (context.Context, *timingRecorder) {
	rec := &timingRecorder{start: time.Now()}
	trace := &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) {
			rec.mu.Lock()
			rec.dnsStart = time.Now()
			rec.mu.Unlock()
		},
		DNSDone: func(httptrace.DNSDoneInfo) {
			rec.mu.Lock()
			if !rec.dnsStart.IsZero() {
				rec.dnsMs = time.Since(rec.dnsStart).Milliseconds()
			}
			rec.mu.Unlock()
		},
		ConnectStart: func(string, string) {
			rec.mu.Lock()
			rec.connectStart = time.Now()
			rec.mu.Unlock()
		},
		ConnectDone: func(string, string, error) {
			rec.mu.Lock()
			if !rec.connectStart.IsZero() {
				rec.connectMs = time.Since(rec.connectStart).Milliseconds()
			}
			rec.mu.Unlock()
		},
		TLSHandshakeStart: func() {
			rec.mu.Lock()
			rec.tlsStart = time.Now()
			rec.mu.Unlock()
		},
		TLSHandshakeDone: func(tls.ConnectionState, error) {
			rec.mu.Lock()
			if !rec.tlsStart.IsZero() {
				rec.tlsMs = time.Since(rec.tlsStart).Milliseconds()
			}
			rec.mu.Unlock()
		},
		GotFirstResponseByte: func() {
			rec.mu.Lock()
			if rec.firstByteAt.IsZero() {
				rec.firstByteAt = time.Now()
			}
			rec.mu.Unlock()
		},
	}
	return httptrace.WithClientTrace(ctx, trace), rec
}

func (rec *timingRecorder) finish(responseDone time.Time) *ResponseTiming {
	rec.mu.Lock()
	start := rec.start
	dnsMs := rec.dnsMs
	connectMs := rec.connectMs
	tlsMs := rec.tlsMs
	firstByteAt := rec.firstByteAt
	rec.mu.Unlock()

	total := responseDone.Sub(start).Milliseconds()
	if total < 0 {
		total = 0
	}
	ttfb := total
	download := int64(0)
	if !firstByteAt.IsZero() {
		ttfb = firstByteAt.Sub(start).Milliseconds()
		if ttfb < 0 {
			ttfb = 0
		}
		download = responseDone.Sub(firstByteAt).Milliseconds()
		if download < 0 {
			download = 0
		}
	}
	return &ResponseTiming{
		DNSMs:      dnsMs,
		ConnectMs:  connectMs,
		TLSMs:      tlsMs,
		TTFBMs:     ttfb,
		DownloadMs: download,
		TotalMs:    total,
	}
}

func isBinaryMediaContentType(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if ct == "image/svg+xml" {
		return false
	}
	return strings.HasPrefix(ct, "image/") || strings.HasPrefix(ct, "audio/")
}

func (s *Service) collectionHeadersForRun(collectionID string, override []Header) []Header {
	if override != nil {
		return normalizeHeaders(override)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, col := range s.collections {
		if col.ID == collectionID {
			return normalizeHeaders(col.Headers)
		}
	}
	return nil
}

type AuthConfig struct {
	Type     string `json:"type"`
	Token    string `json:"token,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Key      string `json:"key,omitempty"`
	Value    string `json:"value,omitempty"`
	In       string `json:"in,omitempty"`
}

type FormField struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Value   string `json:"value"`
	Type    string `json:"type"`
	Enabled bool   `json:"enabled"`
}

type VarExtract struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Source  string `json:"source"`
	Target  string `json:"target"`
	Scope   string `json:"scope"`
	Enabled bool   `json:"enabled"`
}

type RequestSettings struct {
	TimeoutSeconds     int   `json:"timeoutSeconds,omitempty"`
	FollowRedirects    *bool `json:"followRedirects,omitempty"`
	InsecureSkipVerify bool  `json:"insecureSkipVerify,omitempty"`
}

type ExtractedVariable struct {
	Name    string `json:"name"`
	Value   string `json:"value"`
	Scope   string `json:"scope"`
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

type CollectionRunRequest struct {
	CollectionID   string            `json:"collectionId"`
	EnvironmentID  string            `json:"environmentId"`
	Folder         string            `json:"folder,omitempty"`
	TimeoutSeconds int               `json:"timeoutSeconds,omitempty"`
	StopOnFailure  bool              `json:"stopOnFailure,omitempty"`
	Variables      map[string]string `json:"variables,omitempty"`
	CollectionAuth *AuthConfig       `json:"collectionAuth,omitempty"`
}

type CollectionRunItem struct {
	RequestID          string              `json:"requestId"`
	Name               string              `json:"name"`
	Folder             string              `json:"folder"`
	Method             string              `json:"method"`
	RequestURL         string              `json:"requestUrl"`
	OK                 bool                `json:"ok"`
	StatusCode         int                 `json:"statusCode"`
	StatusText         string              `json:"statusText"`
	DurationMs         int64               `json:"durationMs"`
	Passed             int                 `json:"passed"`
	Failed             int                 `json:"failed"`
	Error              string              `json:"error,omitempty"`
	ExtractedVariables []ExtractedVariable `json:"extractedVariables,omitempty"`
}

type CollectionRunResult struct {
	OK                 bool                `json:"ok"`
	Message            string              `json:"message"`
	CollectionID       string              `json:"collectionId"`
	Folder             string              `json:"folder,omitempty"`
	Total              int                 `json:"total"`
	Passed             int                 `json:"passed"`
	Failed             int                 `json:"failed"`
	DurationMs         int64               `json:"durationMs"`
	Items              []CollectionRunItem `json:"items"`
	ExtractedVariables []ExtractedVariable `json:"extractedVariables,omitempty"`
}

func normalizeAuth(auth *AuthConfig) *AuthConfig {
	if auth == nil {
		return nil
	}
	next := *auth
	switch strings.ToLower(strings.TrimSpace(next.Type)) {
	case "inherit", "bearer", "basic", "apikey", "none":
		next.Type = strings.ToLower(strings.TrimSpace(next.Type))
	default:
		next.Type = "none"
	}
	switch strings.ToLower(strings.TrimSpace(next.In)) {
	case "query":
		next.In = "query"
	default:
		next.In = "header"
	}
	return &next
}

func normalizeFormFields(fields []FormField) []FormField {
	if len(fields) == 0 {
		return nil
	}
	next := make([]FormField, 0, len(fields))
	for _, field := range fields {
		if strings.TrimSpace(field.ID) == "" {
			field.ID = newID("fld")
			field.Enabled = true
		}
		field.ID = strings.TrimSpace(field.ID)
		field.Name = strings.TrimSpace(field.Name)
		if strings.ToLower(strings.TrimSpace(field.Type)) == "file" {
			field.Type = "file"
		} else {
			field.Type = "text"
		}
		next = append(next, field)
	}
	return next
}

func normalizeVarExtracts(extracts []VarExtract) []VarExtract {
	if len(extracts) == 0 {
		return nil
	}
	next := make([]VarExtract, 0, len(extracts))
	for _, item := range extracts {
		if strings.TrimSpace(item.ID) == "" {
			item.ID = newID("ext")
			item.Enabled = true
		}
		item.ID = strings.TrimSpace(item.ID)
		item.Name = strings.TrimSpace(item.Name)
		item.Target = strings.TrimSpace(item.Target)
		switch strings.ToLower(strings.TrimSpace(item.Source)) {
		case "json", "header", "body", "status":
			item.Source = strings.ToLower(strings.TrimSpace(item.Source))
		default:
			item.Source = "json"
		}
		switch strings.ToLower(strings.TrimSpace(item.Scope)) {
		case "collection":
			item.Scope = "collection"
		default:
			item.Scope = "environment"
		}
		next = append(next, item)
	}
	return next
}

func cloneAuth(auth *AuthConfig) *AuthConfig {
	if auth == nil {
		return nil
	}
	copied := *auth
	return &copied
}

func cloneSettings(settings *RequestSettings) *RequestSettings {
	if settings == nil {
		return nil
	}
	copied := *settings
	if settings.FollowRedirects != nil {
		v := *settings.FollowRedirects
		copied.FollowRedirects = &v
	}
	return &copied
}

func (s *Service) collectionAuthForRun(collectionID string, override *AuthConfig) *AuthConfig {
	if override != nil {
		return normalizeAuth(override)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, collection := range s.collections {
		if collection.ID == collectionID {
			return normalizeAuth(collection.Auth)
		}
	}
	return nil
}

func resolveEffectiveAuth(reqAuth *AuthConfig, collectionAuth *AuthConfig) *AuthConfig {
	eff := normalizeAuth(reqAuth)
	if eff == nil || eff.Type == "none" {
		return nil
	}
	if eff.Type == "inherit" {
		col := normalizeAuth(collectionAuth)
		if col == nil || col.Type == "none" || col.Type == "inherit" {
			return nil
		}
		return col
	}
	return eff
}

func applyAuthToRequest(auth *AuthConfig, resolvedURL string, headers []Header, variables map[string]string) (string, []Header, []string) {
	if auth == nil || auth.Type == "" || auth.Type == "none" {
		return resolvedURL, headers, nil
	}
	var missing []string
	hasHeader := func(name string) bool {
		for _, h := range headers {
			if strings.EqualFold(strings.TrimSpace(h.Name), name) {
				return true
			}
		}
		return false
	}

	switch auth.Type {
	case "bearer":
		token, m := applyVariables(auth.Token, variables)
		missing = append(missing, m...)
		if strings.TrimSpace(token) != "" && !hasHeader("Authorization") {
			headers = append(headers, Header{ID: newID("hdr"), Name: "Authorization", Value: "Bearer " + token, Enabled: true})
		}
	case "basic":
		user, m1 := applyVariables(auth.Username, variables)
		pass, m2 := applyVariables(auth.Password, variables)
		missing = append(missing, m1...)
		missing = append(missing, m2...)
		if (user != "" || pass != "") && !hasHeader("Authorization") {
			encoded := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
			headers = append(headers, Header{ID: newID("hdr"), Name: "Authorization", Value: "Basic " + encoded, Enabled: true})
		}
	case "apikey":
		key, m1 := applyVariables(auth.Key, variables)
		val, m2 := applyVariables(auth.Value, variables)
		missing = append(missing, m1...)
		missing = append(missing, m2...)
		key = strings.TrimSpace(key)
		if key == "" {
			return resolvedURL, headers, missing
		}
		if auth.In == "query" {
			if parsed, err := url.Parse(resolvedURL); err == nil {
				q := parsed.Query()
				q.Set(key, val)
				parsed.RawQuery = q.Encode()
				resolvedURL = parsed.String()
			}
		} else if !hasHeader(key) {
			headers = append(headers, Header{ID: newID("hdr"), Name: key, Value: val, Enabled: true})
		}
	}
	return resolvedURL, headers, missing
}

func buildRequestBody(req Request, variables map[string]string) (io.Reader, string, string, []string, error) {
	method := req.Method
	if method == http.MethodGet || method == http.MethodHead {
		return nil, "", "", nil, nil
	}
	switch req.BodyType {
	case "none", "":
		return nil, "", "", nil, nil
	case "json":
		body, missing := applyVariables(req.Body, variables)
		if body == "" {
			return nil, "", "", missing, nil
		}
		return strings.NewReader(body), "application/json", truncateSentBody(body), missing, nil
	case "xml":
		body, missing := applyVariables(req.Body, variables)
		if body == "" {
			return nil, "", "", missing, nil
		}
		return strings.NewReader(body), "application/xml", truncateSentBody(body), missing, nil
	case "text":
		body, missing := applyVariables(req.Body, variables)
		if body == "" {
			return nil, "", "", missing, nil
		}
		return strings.NewReader(body), "text/plain; charset=utf-8", truncateSentBody(body), missing, nil
	case "graphql":
		queryText, m1 := applyVariables(req.Body, variables)
		varsText, m2 := applyVariables(req.GraphQLVariables, variables)
		missing := append(m1, m2...)
		payload := map[string]any{"query": queryText}
		if trimmed := strings.TrimSpace(varsText); trimmed != "" {
			var parsedVars any
			if err := json.Unmarshal([]byte(trimmed), &parsedVars); err != nil {
				return nil, "", "", missing, fmt.Errorf("GraphQL 变量不是有效 JSON: %w", err)
			}
			payload["variables"] = parsedVars
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, "", "", missing, err
		}
		return bytes.NewReader(raw), "application/json", truncateSentBody(string(raw)), missing, nil
	case "form":
		if len(req.FormFields) > 0 {
			values := url.Values{}
			var missing []string
			for _, field := range req.FormFields {
				if !field.Enabled || strings.TrimSpace(field.Name) == "" {
					continue
				}
				name, m1 := applyVariables(field.Name, variables)
				val, m2 := applyVariables(field.Value, variables)
				missing = append(missing, m1...)
				missing = append(missing, m2...)
				values.Add(name, val)
			}
			encoded := values.Encode()
			return strings.NewReader(encoded), "application/x-www-form-urlencoded", truncateSentBody(encoded), missing, nil
		}
		body, missing := applyVariables(req.Body, variables)
		if body == "" {
			return nil, "", "", missing, nil
		}
		return strings.NewReader(body), "application/x-www-form-urlencoded", truncateSentBody(body), missing, nil
	case "multipart":
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)
		var missing []string
		var previewLines []string
		for _, field := range req.FormFields {
			if !field.Enabled || strings.TrimSpace(field.Name) == "" {
				continue
			}
			name, m1 := applyVariables(field.Name, variables)
			val, m2 := applyVariables(field.Value, variables)
			missing = append(missing, m1...)
			missing = append(missing, m2...)
			if field.Type == "file" {
				filePath := strings.TrimSpace(val)
				if filePath == "" {
					continue
				}
				file, err := os.Open(filePath)
				if err != nil {
					return nil, "", "", missing, fmt.Errorf("无法读取上传文件 %s: %w", filePath, err)
				}
				part, err := writer.CreateFormFile(name, filepath.Base(filePath))
				if err != nil {
					_ = file.Close()
					return nil, "", "", missing, err
				}
				_, copyErr := io.Copy(part, file)
				_ = file.Close()
				if copyErr != nil {
					return nil, "", "", missing, copyErr
				}
				previewLines = append(previewLines, fmt.Sprintf("%s=@%s", name, filepath.Base(filePath)))
			} else {
				if err := writer.WriteField(name, val); err != nil {
					return nil, "", "", missing, err
				}
				previewLines = append(previewLines, fmt.Sprintf("%s=%s", name, val))
			}
		}
		if err := writer.Close(); err != nil {
			return nil, "", "", missing, err
		}
		return bytes.NewReader(buf.Bytes()), writer.FormDataContentType(), truncateSentBody(strings.Join(previewLines, "\n")), missing, nil
	default:
		return nil, "", "", nil, nil
	}
}

func truncateSentBody(body string) string {
	const limit = 64 * 1024
	if len(body) <= limit {
		return body
	}
	return body[:limit] + "\n... (truncated)"
}

func (s *Service) httpClientWithSettings(settings *RequestSettings) *http.Client {
	client := *s.client
	client.Timeout = 0
	if settings != nil && settings.FollowRedirects != nil && !*settings.FollowRedirects {
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	if settings != nil && settings.InsecureSkipVerify {
		client.Transport = s.cachedInsecureTransport(client.Transport)
	}
	return &client
}

func (s *Service) cachedInsecureTransport(base http.RoundTripper) *http.Transport {
	s.insecureTransportMu.Lock()
	defer s.insecureTransportMu.Unlock()
	if s.insecureTransport != nil && s.insecureTransportBase == base {
		return s.insecureTransport
	}
	var transport *http.Transport
	if existing, ok := base.(*http.Transport); ok && existing != nil {
		transport = existing.Clone()
	} else if def, ok := http.DefaultTransport.(*http.Transport); ok && def != nil {
		transport = def.Clone()
	} else {
		transport = &http.Transport{}
	}
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{}
	} else {
		transport.TLSClientConfig = transport.TLSClientConfig.Clone()
	}
	transport.TLSClientConfig.InsecureSkipVerify = true
	s.insecureTransportBase = base
	s.insecureTransport = transport
	return transport
}

func dynamicVariableValue(name string) (string, bool) {
	switch name {
	case "$timestamp":
		return strconv.FormatInt(time.Now().Unix(), 10), true
	case "$isoTimestamp":
		return time.Now().UTC().Format(time.RFC3339), true
	case "$uuid", "$guid":
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return fmt.Sprintf("00000000-0000-4000-8000-%012x", time.Now().UnixNano()), true
		}
		b[6] = (b[6] & 0x0f) | 0x40
		b[8] = (b[8] & 0x3f) | 0x80
		return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), true
	case "$randomInt":
		n, err := rand.Int(rand.Reader, big.NewInt(1000))
		if err != nil {
			return strconv.FormatInt(time.Now().UnixNano()%1000, 10), true
		}
		return n.String(), true
	default:
		return "", false
	}
}

func extractPostResponseVars(extracts []VarExtract, result RunResult) []ExtractedVariable {
	if len(extracts) == 0 {
		return nil
	}
	var cache assertionEvalCache
	extracted := make([]ExtractedVariable, 0, len(extracts))
	for _, item := range normalizeVarExtracts(extracts) {
		if !item.Enabled || item.Name == "" {
			continue
		}
		actual, exists, err := assertionActualWithCache(Assertion{Kind: item.Source, Target: item.Target}, result, &cache)
		if err != nil {
			extracted = append(extracted, ExtractedVariable{Name: item.Name, Scope: item.Scope, OK: false, Message: err.Error()})
			continue
		}
		if !exists {
			extracted = append(extracted, ExtractedVariable{Name: item.Name, Scope: item.Scope, OK: false, Message: "未匹配到值"})
			continue
		}
		extracted = append(extracted, ExtractedVariable{Name: item.Name, Value: actual, Scope: item.Scope, OK: true})
	}
	return extracted
}

func (s *Service) applyExtractedVariables(collectionID string, environmentID string, extracted []ExtractedVariable) {
	if len(extracted) == 0 || strings.TrimSpace(collectionID) == "" {
		return
	}
	valid := make([]ExtractedVariable, 0, len(extracted))
	for _, item := range extracted {
		if item.OK && item.Name != "" {
			valid = append(valid, item)
		}
	}
	if len(valid) == 0 {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	colIdx := -1
	for i := range s.collections {
		if s.collections[i].ID == collectionID {
			colIdx = i
			break
		}
	}
	if colIdx < 0 {
		return
	}
	col := &s.collections[colIdx]
	envID := strings.TrimSpace(environmentID)
	if envID == "" {
		envID = col.ActiveEnvironmentID
	}
	envIdx := -1
	for i := range col.Environments {
		if col.Environments[i].ID == envID {
			envIdx = i
			break
		}
	}
	changed := false
	for _, item := range valid {
		if item.Scope == "collection" || envIdx < 0 {
			col.Variables = upsertVariableList(col.Variables, item.Name, item.Value)
			changed = true
		} else {
			col.Environments[envIdx].Variables = upsertVariableList(col.Environments[envIdx].Variables, item.Name, item.Value)
			col.Environments[envIdx].UpdatedAt = time.Now().Unix()
			changed = true
		}
	}
	if changed {
		col.UpdatedAt = time.Now().Unix()
		s.saveLockedWithStatus()
	}
}

func upsertVariableList(vars []Variable, name string, value string) []Variable {
	for i := range vars {
		if strings.TrimSpace(vars[i].Name) == name {
			vars[i].Value = value
			vars[i].Enabled = true
			return vars
		}
	}
	return append(vars, Variable{ID: newID("var"), Name: name, Value: value, Enabled: true})
}

func (s *Service) RunCollection(req CollectionRunRequest) CollectionRunResult {
	return s.RunCollectionContext(context.Background(), req, nil)
}

func (s *Service) RunCollectionContext(ctx context.Context, req CollectionRunRequest, onProgress func(CollectionRunResult)) CollectionRunResult {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()
	s.mu.RLock()
	colIdx := s.collectionIndexLocked(req.CollectionID)
	if colIdx < 0 {
		s.mu.RUnlock()
		return CollectionRunResult{OK: false, Message: "集合不存在"}
	}
	col := cloneCollectionValue(s.collections[colIdx])
	s.mu.RUnlock()

	envID := strings.TrimSpace(req.EnvironmentID)
	if envID == "" {
		envID = col.ActiveEnvironmentID
	}
	folderFilter := strings.TrimSpace(req.Folder)

	requests := make([]Request, 0, len(col.Requests))
	for _, item := range col.Requests {
		if folderFilter != "" {
			itemFolder := strings.TrimSpace(item.Folder)
			if itemFolder == "" {
				itemFolder = "未分组"
			}
			if itemFolder != folderFilter && !strings.HasPrefix(itemFolder, folderFilter+"/") {
				continue
			}
		}
		requests = append(requests, item)
	}
	if len(requests) == 0 {
		return CollectionRunResult{OK: false, Message: "没有可运行的请求", CollectionID: col.ID, Folder: folderFilter}
	}

	runtimeVars := s.variablesForRun(col.ID, envID)
	for k, v := range req.Variables {
		runtimeVars[k] = v
	}
	colAuth := req.CollectionAuth
	if colAuth == nil {
		colAuth = col.Auth
	}

	out := CollectionRunResult{
		OK:           true,
		CollectionID: col.ID,
		Folder:       folderFilter,
		Total:        len(requests),
		Items:        make([]CollectionRunItem, 0, len(requests)),
	}

	canceled := false
	for _, item := range requests {
		if ctx.Err() != nil {
			canceled = true
			out.OK = false
			break
		}
		runRes := s.Run(RunRequest{
			Context:           ctx,
			CollectionID:      col.ID,
			EnvironmentID:     envID,
			Request:           item,
			TimeoutSeconds:    req.TimeoutSeconds,
			Variables:         runtimeVars,
			CollectionAuth:    colAuth,
			CollectionHeaders: col.Headers,
		})
		if ctx.Err() != nil {
			canceled = true
		}
		itemPassed := runRes.OK && runRes.Failed == 0 && (runRes.StatusCode < 400 || len(runRes.AssertionResults) > 0)
		if itemPassed {
			out.Passed++
		} else {
			out.Failed++
			out.OK = false
		}
		for _, ext := range runRes.ExtractedVariables {
			if ext.OK {
				runtimeVars[ext.Name] = ext.Value
			}
			out.ExtractedVariables = append(out.ExtractedVariables, ext)
		}
		out.Items = append(out.Items, CollectionRunItem{
			RequestID:          item.ID,
			Name:               item.Name,
			Folder:             item.Folder,
			Method:             runRes.Method,
			RequestURL:         runRes.RequestURL,
			OK:                 itemPassed,
			StatusCode:         runRes.StatusCode,
			StatusText:         runRes.StatusText,
			DurationMs:         runRes.DurationMs,
			Passed:             runRes.Passed,
			Failed:             runRes.Failed,
			Error:              runRes.Error,
			ExtractedVariables: runRes.ExtractedVariables,
		})
		if onProgress != nil {
			snap := out
			snap.DurationMs = time.Since(start).Milliseconds()
			snap.Items = append([]CollectionRunItem(nil), out.Items...)
			snap.ExtractedVariables = append([]ExtractedVariable(nil), out.ExtractedVariables...)
			onProgress(snap)
		}
		if canceled || (req.StopOnFailure && !itemPassed) {
			break
		}
	}

	out.DurationMs = time.Since(start).Milliseconds()
	if canceled {
		out.Message = fmt.Sprintf("批量运行已取消：已完成 %d/%d（通过 %d）", len(out.Items), out.Total, out.Passed)
	} else {
		out.Message = fmt.Sprintf("批量运行完成：%d/%d 通过", out.Passed, len(out.Items))
	}
	return out
}
