package apitesting

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultTimeoutSeconds    = 30
	maxTimeoutSeconds        = 120
	maxResponseBodyBytes     = 5 * 1024 * 1024
	maxEventStreamBodyBytes  = 4 * 1024 * 1024
	maxVariableResolvePasses = 4
	maxHistoryEntries        = 200
	maxHistoryBodyBytes      = 256 * 1024
)

// SSEEvent represents a single parsed Server-Sent Event emitted incrementally while streaming.
type SSEEvent struct {
	Seq        int       `json:"seq"`
	Event      string    `json:"event"`
	ID         string    `json:"id,omitempty"`
	Data       string    `json:"data"`
	Retry      int       `json:"retry,omitempty"`
	Bytes      int       `json:"bytes"`
	ReceivedAt time.Time `json:"receivedAt"`
}

// HistoryEntry records a completed or failed request execution in SQLite history.
type HistoryEntry struct {
	ID           string    `json:"id"`
	CollectionID string    `json:"collectionId,omitempty"`
	RequestID    string    `json:"requestId,omitempty"`
	RequestName  string    `json:"requestName,omitempty"`
	Method       string    `json:"method"`
	URL          string    `json:"url"`
	StatusCode   int       `json:"statusCode"`
	StatusText   string    `json:"statusText,omitempty"`
	DurationMs   int64     `json:"durationMs"`
	BodySize     int       `json:"bodySize"`
	OK           bool      `json:"ok"`
	Error        string    `json:"error,omitempty"`
	CreatedAt    int64     `json:"createdAt"`
	Request      Request   `json:"request"`
	Result       RunResult `json:"result"`
}

var (
	templateTokenPattern  = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_$.-]+)\s*\}\}`)
	eventStreamURLPattern = regexp.MustCompile(`(?i)(^|[/?&#._-])(sse|stream)([/?&#._-]|$)|event-stream`)
)

type Header struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Value   string `json:"value"`
	Enabled bool   `json:"enabled"`
}

type Param struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Value   string `json:"value"`
	Type    string `json:"type"`
	Enabled bool   `json:"enabled"`
}

type Variable struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Value   string `json:"value"`
	Enabled bool   `json:"enabled"`
	Secret  bool   `json:"secret,omitempty"`
}

type Assertion struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Target   string `json:"target"`
	Operator string `json:"operator"`
	Expected string `json:"expected"`
	Enabled  bool   `json:"enabled"`
}

type Request struct {
	ID               string           `json:"id"`
	Name             string           `json:"name"`
	Folder           string           `json:"folder"`
	Method           string           `json:"method"`
	URL              string           `json:"url"`
	Auth             *AuthConfig      `json:"auth,omitempty"`
	BodyType         string           `json:"bodyType"`
	Body             string           `json:"body"`
	FormFields       []FormField      `json:"formFields,omitempty"`
	GraphQLVariables string           `json:"graphqlVariables,omitempty"`
	Params           []Param          `json:"params"`
	Headers          []Header         `json:"headers"`
	Vars             []VarExtract     `json:"vars,omitempty"`
	Assertions       []Assertion      `json:"assertions"`
	Settings         *RequestSettings `json:"settings,omitempty"`
	Notes            string           `json:"notes,omitempty"`
	UpdatedAt        int64            `json:"updatedAt"`
}

type Environment struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Variables []Variable `json:"variables"`
	UpdatedAt int64      `json:"updatedAt"`
}

type Collection struct {
	ID                  string        `json:"id"`
	Name                string        `json:"name"`
	Auth                *AuthConfig   `json:"auth,omitempty"`
	Headers             []Header      `json:"headers,omitempty"`
	Variables           []Variable    `json:"variables"`
	Environments        []Environment `json:"environments"`
	Requests            []Request     `json:"requests"`
	Git                 GitConfig     `json:"git,omitempty"`
	ActiveEnvironmentID string        `json:"activeEnvironmentId"`
	ActiveRequestID     string        `json:"activeRequestId"`
	UpdatedAt           int64         `json:"updatedAt"`
}

type Status struct {
	Path               string       `json:"path"`
	DatabasePath       string       `json:"databasePath"`
	Collections        []Collection `json:"collections"`
	ActiveCollectionID string       `json:"activeCollectionId"`
	CollectionCount    int          `json:"collectionCount"`
	RequestCount       int          `json:"requestCount"`
	LastSaveError      string       `json:"lastSaveError,omitempty"`
	LastLoadError      string       `json:"lastLoadError,omitempty"`
}

type RunRequest struct {
	Context           context.Context   `json:"-"`
	CollectionID      string            `json:"collectionId"`
	EnvironmentID     string            `json:"environmentId"`
	Request           Request           `json:"request"`
	TimeoutSeconds    int               `json:"timeoutSeconds"`
	RunID             string            `json:"runId,omitempty"`
	Stream            bool              `json:"stream,omitempty"`
	Variables         map[string]string `json:"variables,omitempty"`
	CollectionAuth    *AuthConfig       `json:"collectionAuth,omitempty"`
	CollectionHeaders []Header          `json:"collectionHeaders,omitempty"`
	OnResponseHeaders func(RunResult)   `json:"-"`
	OnSSEEvent        func(SSEEvent)    `json:"-"`
}

type RunStopResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

type RunSnapshot struct {
	OK        bool      `json:"ok"`
	Running   bool      `json:"running"`
	Message   string    `json:"message"`
	UpdatedAt int64     `json:"updatedAt,omitempty"`
	Result    RunResult `json:"result"`
}

type AssertionResult struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Target   string `json:"target"`
	Operator string `json:"operator"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	Passed   bool   `json:"passed"`
	Message  string `json:"message"`
}

type RunResult struct {
	OK                 bool                `json:"ok"`
	Message            string              `json:"message"`
	Method             string              `json:"method"`
	RequestURL         string              `json:"requestUrl"`
	StatusCode         int                 `json:"statusCode"`
	StatusText         string              `json:"statusText"`
	DurationMs         int64               `json:"durationMs"`
	Headers            []Header            `json:"headers"`
	SentHeaders        []Header            `json:"sentHeaders,omitempty"`
	SentBody           string              `json:"sentBody,omitempty"`
	Body               string              `json:"body"`
	BodyBase64         string              `json:"bodyBase64,omitempty"`
	BodySize           int                 `json:"bodySize"`
	BodyTruncated      bool                `json:"bodyTruncated"`
	ContentType        string              `json:"contentType"`
	Timing             *ResponseTiming     `json:"timing,omitempty"`
	Streaming          bool                `json:"streaming,omitempty"`
	AssertionResults   []AssertionResult   `json:"assertionResults"`
	Passed             int                 `json:"passed"`
	Failed             int                 `json:"failed"`
	ExtractedVariables []ExtractedVariable `json:"extractedVariables,omitempty"`
	Error              string              `json:"error,omitempty"`
	MissingVariables   []string            `json:"missingVariables,omitempty"`
}

type ImportResult struct {
	OK            bool   `json:"ok"`
	Message       string `json:"message"`
	ImportedCount int    `json:"importedCount"`
	Error         string `json:"error,omitempty"`
	Status        Status `json:"status"`
}

type state struct {
	Version            int          `json:"version"`
	ActiveCollectionID string       `json:"activeCollectionId"`
	Collections        []Collection `json:"collections"`
}

type Service struct {
	mu                    sync.RWMutex
	runningMu             sync.Mutex
	insecureTransportMu   sync.Mutex
	insecureTransportBase http.RoundTripper
	insecureTransport     *http.Transport
	path                  string
	collections           []Collection
	activeID              string
	lastSaveError         string
	lastLoadError         string
	client                *http.Client
	defaultTimeout        time.Duration
	running               map[string]*runningRun
}

type runningRun struct {
	mu            sync.RWMutex
	cancel        context.CancelFunc
	stopped       bool
	result        RunResult
	streamBuf     bytes.Buffer
	streamTrunc   bool
	streamContent string
	hasStreamBuf  bool
	updatedAt     int64
}

func NewService() *Service {
	return NewServiceWithPath(defaultPath(), nil)
}

func NewServiceWithPath(path string, client *http.Client) *Service {
	if client == nil {
		client = &http.Client{}
	}
	service := &Service{
		path:           path,
		client:         client,
		defaultTimeout: defaultTimeoutSeconds * time.Second,
		running:        map[string]*runningRun{},
	}
	service.load()
	return service
}

func (s *Service) Status() Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.statusLocked()
}

func (s *Service) UpsertCollection(next Collection) Status {
	s.mu.Lock()
	next = normalizeCollection(next)
	now := time.Now().Unix()
	next.UpdatedAt = now
	replaced := false
	for index := range s.collections {
		if s.collections[index].ID == next.ID {
			s.collections[index] = next
			replaced = true
			break
		}
	}
	if !replaced {
		s.collections = append(s.collections, next)
	}
	if s.activeID == "" {
		s.activeID = next.ID
	}
	s.ensureActiveLocked()
	s.saveLockedWithStatus()
	status := s.statusLocked()
	s.mu.Unlock()
	if status.LastSaveError == "" {
		if err := s.syncCollectionToGit(next.ID); err != nil {
			s.mu.Lock()
			s.lastSaveError = err.Error()
			status = s.statusLocked()
			s.mu.Unlock()
		}
	}
	return status
}

func (s *Service) NewCollection() Status {
	collection := normalizeCollection(Collection{
		Name: "新 API 集合",
		Variables: []Variable{
			{ID: newID("var"), Name: "baseUrl", Value: "https://httpbin.org", Enabled: true},
		},
		Environments: []Environment{
			{ID: newID("env"), Name: "默认环境", Variables: []Variable{}, UpdatedAt: time.Now().Unix()},
		},
		Requests: []Request{
			{
				ID:       newID("req"),
				Name:     "GET 示例",
				Folder:   "示例",
				Method:   "GET",
				URL:      "{{baseUrl}}/get",
				BodyType: "none",
				Params:   []Param{},
				Headers:  []Header{{ID: newID("hdr"), Name: "Accept", Value: "application/json", Enabled: true}},
				Assertions: []Assertion{
					{ID: newID("ast"), Kind: "status", Operator: "equals", Expected: "200", Enabled: true},
				},
				UpdatedAt: time.Now().Unix(),
			},
		},
	})
	collection.ActiveRequestID = collection.Requests[0].ID
	collection.ActiveEnvironmentID = collection.Environments[0].ID
	s.mu.Lock()
	defer s.mu.Unlock()
	s.collections = append(s.collections, collection)
	s.activeID = collection.ID
	s.ensureActiveLocked()
	s.saveLockedWithStatus()
	return s.statusLocked()
}

func (s *Service) RemoveCollection(id string) Status {
	id = strings.TrimSpace(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" {
		return s.statusLocked()
	}
	next := make([]Collection, 0, len(s.collections))
	for _, collection := range s.collections {
		if collection.ID != id {
			next = append(next, collection)
		}
	}
	s.collections = next
	if s.activeID == id {
		s.activeID = ""
	}
	s.ensureActiveLocked()
	s.saveLockedWithStatus()
	return s.statusLocked()
}

func (s *Service) SetActiveCollection(id string) Status {
	id = strings.TrimSpace(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.activeID
	for _, collection := range s.collections {
		if collection.ID == id {
			s.activeID = id
			break
		}
	}
	s.ensureActiveLocked()
	if s.activeID != prev {
		s.lastSaveError = ""
		if err := saveActiveCollectionIDToSQLite(s.path, s.activeID); err != nil {
			s.lastSaveError = err.Error()
		}
	}
	return s.statusLocked()
}

func (s *Service) ImportRequests(path string, collectionID string) ImportResult {
	path = strings.TrimSpace(path)
	if path == "" {
		return ImportResult{OK: false, Message: "请选择要导入的文件", Status: s.Status()}
	}
	var requests []Request
	var err error
	if info, statErr := os.Stat(path); statErr == nil && info.IsDir() {
		requests, err = decodeBrunoDirectory(path)
	} else {
		var raw []byte
		raw, err = os.ReadFile(path)
		if err == nil {
			if strings.EqualFold(filepath.Ext(path), ".bru") {
				if parsed, ok := parseBruRequest(string(raw), strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))); ok {
					requests = []Request{parsed}
				} else {
					err = errors.New("无法解析 Bruno .bru 文件")
				}
			} else {
				requests, err = decodeImportedRequests(raw)
			}
		}
	}
	if err != nil {
		return ImportResult{OK: false, Message: "导入失败", Error: err.Error(), Status: s.Status()}
	}
	if len(requests) == 0 {
		return ImportResult{OK: false, Message: "没有可导入的请求", Status: s.Status()}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureActiveLocked()
	targetIndex := -1
	collectionID = strings.TrimSpace(collectionID)
	for index := range s.collections {
		if collectionID != "" && s.collections[index].ID == collectionID {
			targetIndex = index
			break
		}
		if targetIndex < 0 && s.collections[index].ID == s.activeID {
			targetIndex = index
		}
	}
	if targetIndex < 0 {
		targetIndex = 0
	}

	now := time.Now().Unix()
	for index := range requests {
		request := normalizeRequest(reidentifyRequest(requests[index], now))
		s.collections[targetIndex].Requests = append(s.collections[targetIndex].Requests, request)
		s.collections[targetIndex].ActiveRequestID = request.ID
	}
	s.collections[targetIndex].UpdatedAt = now
	s.activeID = s.collections[targetIndex].ID
	s.saveLockedWithStatus()
	status := s.statusLocked()
	return ImportResult{
		OK:            s.lastSaveError == "",
		Message:       fmt.Sprintf("已导入 %d 个请求", len(requests)),
		ImportedCount: len(requests),
		Error:         s.lastSaveError,
		Status:        status,
	}
}

func (s *Service) StopRun(runID string) RunStopResult {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return RunStopResult{OK: false, Message: "没有正在运行的请求"}
	}
	s.runningMu.Lock()
	run := s.running[runID]
	s.runningMu.Unlock()
	if run == nil {
		return RunStopResult{OK: false, Message: "请求已结束"}
	}
	run.stop()
	return RunStopResult{OK: true, Message: "正在停止请求"}
}

func (s *Service) RunSnapshot(runID string) RunSnapshot {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return RunSnapshot{OK: false, Running: false, Message: "没有正在运行的请求"}
	}
	s.runningMu.Lock()
	run := s.running[runID]
	s.runningMu.Unlock()
	if run == nil {
		return RunSnapshot{OK: false, Running: false, Message: "请求已结束"}
	}
	return run.snapshot()
}

func (s *Service) Run(request RunRequest) RunResult {
	normalized := normalizeRequest(request.Request)
	method := normalized.Method
	if method == "" {
		method = http.MethodGet
	}

	variables := s.variablesForRun(request.CollectionID, request.EnvironmentID)
	for key, val := range request.Variables {
		if trimmed := strings.TrimSpace(key); trimmed != "" {
			variables[trimmed] = val
		}
	}
	resolvedURL, missingURL := resolveRequestURL(normalized.URL, normalized.Params, variables)
	missing := append([]string{}, missingURL...)

	headers := make([]Header, 0, len(normalized.Headers)+4)
	reqHeaderNames := map[string]struct{}{}
	for _, header := range normalized.Headers {
		if !header.Enabled || strings.TrimSpace(header.Name) == "" {
			continue
		}
		resolvedName, missingName := applyVariables(header.Name, variables)
		resolvedValue, missingValue := applyVariables(header.Value, variables)
		missing = append(missing, missingName...)
		missing = append(missing, missingValue...)
		reqHeaderNames[strings.ToLower(strings.TrimSpace(resolvedName))] = struct{}{}
		headers = append(headers, Header{ID: header.ID, Name: resolvedName, Value: resolvedValue, Enabled: true})
	}
	for _, colHeader := range s.collectionHeadersForRun(request.CollectionID, request.CollectionHeaders) {
		if !colHeader.Enabled || strings.TrimSpace(colHeader.Name) == "" {
			continue
		}
		resolvedName, missingName := applyVariables(colHeader.Name, variables)
		if _, exists := reqHeaderNames[strings.ToLower(strings.TrimSpace(resolvedName))]; exists {
			continue
		}
		resolvedValue, missingValue := applyVariables(colHeader.Value, variables)
		missing = append(missing, missingName...)
		missing = append(missing, missingValue...)
		headers = append(headers, Header{ID: colHeader.ID, Name: resolvedName, Value: resolvedValue, Enabled: true})
	}

	effectiveAuth := resolveEffectiveAuth(normalized.Auth, s.collectionAuthForRun(request.CollectionID, request.CollectionAuth))
	var missingAuth []string
	resolvedURL, headers, missingAuth = applyAuthToRequest(effectiveAuth, resolvedURL, headers, variables)
	missing = append(missing, missingAuth...)

	bodyReader, defaultContentType, sentBody, missingBody, bodyErr := buildRequestBody(normalized, variables)
	missing = append(missing, missingBody...)
	missing = uniqueStrings(missing)
	if bodyErr != nil {
		return RunResult{
			OK:               false,
			Message:          "请求体构建失败",
			Method:           method,
			RequestURL:       resolvedURL,
			SentHeaders:      headers,
			Error:            bodyErr.Error(),
			MissingVariables: missing,
		}
	}

	parentCtx := request.Context
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()
	runID := strings.TrimSpace(request.RunID)
	var running *runningRun
	if runID != "" {
		running = s.registerRun(runID, cancel)
		defer s.unregisterRun(runID, running)
	}

	effectiveTimeoutSec := request.TimeoutSeconds
	if effectiveTimeoutSec <= 0 && normalized.Settings != nil && normalized.Settings.TimeoutSeconds > 0 {
		effectiveTimeoutSec = normalized.Settings.TimeoutSeconds
	}
	timeout := timeoutDuration(effectiveTimeoutSec, s.defaultTimeout)
	var timerMu sync.Mutex
	timerArmed := true
	timedOut := false
	timeoutTimer := time.AfterFunc(timeout, func() {
		timerMu.Lock()
		if !timerArmed {
			timerMu.Unlock()
			return
		}
		timedOut = true
		timerMu.Unlock()
		cancel()
	})
	defer func() {
		timerMu.Lock()
		timerArmed = false
		timerMu.Unlock()
		timeoutTimer.Stop()
	}()

	httpRequest, err := http.NewRequestWithContext(ctx, method, resolvedURL, bodyReader)
	if err != nil {
		out := RunResult{
			OK:               false,
			Message:          "请求创建失败",
			Method:           method,
			RequestURL:       resolvedURL,
			SentHeaders:      headers,
			SentBody:         sentBody,
			Error:            err.Error(),
			MissingVariables: missing,
		}
		s.recordRunHistory(request.CollectionID, normalized, out)
		return out
	}
	for _, header := range headers {
		if strings.EqualFold(header.Name, "Host") {
			httpRequest.Host = header.Value
			continue
		}
		httpRequest.Header.Add(header.Name, header.Value)
	}
	if defaultContentType != "" {
		if normalized.BodyType == "multipart" {
			// Always overwrite any stale/user Content-Type so the generated multipart boundary is preserved.
			for k := range httpRequest.Header {
				if strings.EqualFold(k, "Content-Type") {
					delete(httpRequest.Header, k)
				}
			}
			httpRequest.Header.Set("Content-Type", defaultContentType)
		} else if httpRequest.Header.Get("Content-Type") == "" {
			httpRequest.Header.Set("Content-Type", defaultContentType)
		}
	}
	sentHeaders := responseHeaders(httpRequest.Header)
	if httpRequest.Host != "" {
		sentHeaders = append([]Header{{ID: newID("hdr"), Name: "Host", Value: httpRequest.Host, Enabled: true}}, sentHeaders...)
	}

	start := time.Now()
	traceCtx, timingRec := newTimingContext(httpRequest.Context())
	httpRequest = httpRequest.WithContext(traceCtx)
	client := s.httpClientWithSettings(normalized.Settings)
	response, err := client.Do(httpRequest)
	duration := time.Since(start)
	if err != nil {
		timerMu.Lock()
		wasTimeout := timedOut
		timerMu.Unlock()
		message := "请求失败"
		if running != nil && running.wasStopped() {
			message = "请求已停止"
		} else if wasTimeout {
			message = "请求超时"
		}
		out := RunResult{
			OK:               false,
			Message:          message,
			Method:           method,
			RequestURL:       resolvedURL,
			DurationMs:       duration.Milliseconds(),
			SentHeaders:      sentHeaders,
			SentBody:         sentBody,
			Timing:           timingRec.finish(time.Now()),
			Error:            err.Error(),
			MissingVariables: missing,
		}
		s.recordRunHistory(request.CollectionID, normalized, out)
		return out
	}
	defer response.Body.Close()

	contentType := response.Header.Get("Content-Type")
	streaming := isEventStreamResponse(contentType)
	if streaming {
		// Disarm initial connect/response-header timeout once SSE headers arrive so long-lived streams stay open.
		timerMu.Lock()
		timerArmed = false
		timerMu.Unlock()
		timeoutTimer.Stop()
	}
	result := RunResult{
		OK:               true,
		Message:          "正在接收响应",
		Method:           method,
		RequestURL:       resolvedURL,
		StatusCode:       response.StatusCode,
		StatusText:       response.Status,
		DurationMs:       duration.Milliseconds(),
		Headers:          responseHeaders(response.Header),
		SentHeaders:      sentHeaders,
		SentBody:         sentBody,
		Body:             "",
		BodySize:         0,
		BodyTruncated:    false,
		ContentType:      contentType,
		Streaming:        streaming,
		MissingVariables: missing,
	}
	if streaming && running != nil {
		running.updateResult(result)
	}
	if request.OnResponseHeaders != nil {
		request.OnResponseHeaders(result)
	}
	var body []byte
	var truncated bool
	var readErr error
	if streaming {
		body, truncated, readErr = readEventStreamBody(ctx, response.Body, func(chunk []byte, partialTruncated bool) {
			if running == nil {
				return
			}
			running.appendStreamChunk(chunk, partialTruncated, contentType, time.Since(start).Milliseconds())
		}, request.OnSSEEvent)
	} else {
		body, truncated, readErr = readResponseBody(response.Body)
	}
	result.OK = readErr == nil
	doneAt := time.Now()
	result.DurationMs = doneAt.Sub(start).Milliseconds()
	result.Timing = timingRec.finish(doneAt)
	if isBinaryMediaContentType(contentType) && len(body) > 0 {
		result.BodyBase64 = base64.StdEncoding.EncodeToString(body)
		result.Body = fmt.Sprintf("[%s · %.1f KB]", strings.TrimSpace(strings.Split(contentType, ";")[0]), float64(len(body))/1024.0)
	} else if !isInspectableTextContentType(contentType) && len(body) > 0 {
		result.BodyBase64 = base64.StdEncoding.EncodeToString(body)
		result.Body = responseText(body, contentType)
	} else {
		result.Body = responseText(body, contentType)
	}
	result.BodySize = len(body)
	result.BodyTruncated = truncated
	if readErr != nil {
		result.Message = "响应读取失败"
		result.Error = readErr.Error()
		s.recordRunHistory(request.CollectionID, normalized, result)
		return result
	}
	result.AssertionResults = evaluateAssertions(normalized.Assertions, result)
	result.Passed, result.Failed = countAssertionResults(result.AssertionResults)
	result.ExtractedVariables = extractPostResponseVars(normalized.Vars, result)
	s.applyExtractedVariables(request.CollectionID, request.EnvironmentID, result.ExtractedVariables)
	if streaming {
		if running != nil && running.wasStopped() {
			result.Message = "SSE 已停止"
		} else {
			result.Message = "SSE 已结束"
		}
	} else if result.Failed > 0 {
		result.Message = fmt.Sprintf("请求完成，断言 %d/%d 通过", result.Passed, len(result.AssertionResults))
	} else if len(result.AssertionResults) > 0 {
		result.Message = "请求完成，断言全部通过"
	} else {
		result.Message = "请求完成"
	}
	s.recordRunHistory(request.CollectionID, normalized, result)
	return result
}

// RecordHistory persists a single HistoryEntry in SQLite (with automatic cap pruning).
func (s *Service) RecordHistory(entry HistoryEntry) error {
	if strings.TrimSpace(entry.ID) == "" {
		entry.ID = newID("hist")
	}
	if entry.CreatedAt <= 0 {
		entry.CreatedAt = time.Now().UnixMilli()
	}
	return insertHistoryToSQLite(s.path, entry, maxHistoryEntries)
}

// ListHistory returns the most recent request executions stored in SQLite.
func (s *Service) ListHistory(limit int) []HistoryEntry {
	items, err := listHistoryFromSQLite(s.path, limit)
	if err != nil {
		return []HistoryEntry{}
	}
	return items
}

// GetHistory fetches a single stored HistoryEntry by ID.
func (s *Service) GetHistory(id string) (HistoryEntry, bool) {
	entry, ok, err := getHistoryFromSQLite(s.path, id)
	if err != nil || !ok {
		return HistoryEntry{}, false
	}
	return entry, true
}

// DeleteHistory removes a single history record by ID.
func (s *Service) DeleteHistory(id string) error {
	return deleteHistoryFromSQLite(s.path, id)
}

// ClearHistory deletes all stored request history entries.
func (s *Service) ClearHistory() error {
	return clearHistoryFromSQLite(s.path)
}

func (s *Service) recordRunHistory(collectionID string, req Request, res RunResult) {
	if strings.TrimSpace(s.path) == "" {
		return
	}
	storedRes := res
	if len(storedRes.Body) > maxHistoryBodyBytes {
		storedRes.Body = storedRes.Body[:maxHistoryBodyBytes] + "\n... (history truncated)"
		storedRes.BodyTruncated = true
	}
	if len(storedRes.BodyBase64) > maxHistoryBodyBytes {
		storedRes.BodyBase64 = ""
	}
	if len(storedRes.SentBody) > maxHistoryBodyBytes {
		storedRes.SentBody = storedRes.SentBody[:maxHistoryBodyBytes] + "\n... (history truncated)"
	}
	entry := HistoryEntry{
		ID:           newID("hist"),
		CollectionID: collectionID,
		RequestID:    req.ID,
		RequestName:  req.Name,
		Method:       firstNonEmpty(res.Method, req.Method),
		URL:          firstNonEmpty(res.RequestURL, req.URL),
		StatusCode:   res.StatusCode,
		StatusText:   res.StatusText,
		DurationMs:   res.DurationMs,
		BodySize:     res.BodySize,
		OK:           res.OK,
		Error:        res.Error,
		CreatedAt:    time.Now().UnixMilli(),
		Request:      req,
		Result:       storedRes,
	}
	_ = insertHistoryToSQLite(s.path, entry, maxHistoryEntries)
}

func (s *Service) load() {
	loaded, ok, err := loadStateFromSQLite(s.path)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.lastLoadError = err.Error()
	}
	if ok {
		s.collections = normalizeCollections(loaded.Collections)
		s.activeID = strings.TrimSpace(loaded.ActiveCollectionID)
	} else {
		s.collections = defaultCollections()
		s.activeID = s.collections[0].ID
		if err := saveStateToSQLite(s.path, s.stateLocked()); err != nil {
			s.lastSaveError = err.Error()
		}
	}
	s.ensureActiveLocked()
}

func (s *Service) statusLocked() Status {
	collections := cloneCollections(s.collections)
	requestCount := 0
	for _, collection := range collections {
		requestCount += len(collection.Requests)
	}
	return Status{
		Path:               s.path,
		DatabasePath:       databasePath(s.path),
		Collections:        collections,
		ActiveCollectionID: s.activeID,
		CollectionCount:    len(collections),
		RequestCount:       requestCount,
		LastSaveError:      s.lastSaveError,
		LastLoadError:      s.lastLoadError,
	}
}

func (s *Service) saveLockedWithStatus() {
	s.lastSaveError = ""
	if err := saveStateToSQLite(s.path, s.stateLocked()); err != nil {
		s.lastSaveError = err.Error()
	}
}

func (s *Service) stateLocked() state {
	return state{
		Version:            1,
		ActiveCollectionID: s.activeID,
		Collections:        cloneCollections(s.collections),
	}
}

func (s *Service) ensureActiveLocked() {
	s.collections = normalizeCollections(s.collections)
	if len(s.collections) == 0 {
		s.collections = defaultCollections()
	}
	if s.activeID == "" || !collectionExists(s.collections, s.activeID) {
		s.activeID = s.collections[0].ID
	}
}

func (s *Service) variablesForRun(collectionID string, environmentID string) map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var target Collection
	for _, collection := range s.collections {
		if collection.ID == collectionID {
			target = collection
			break
		}
	}
	if target.ID == "" && len(s.collections) > 0 {
		target = s.collections[0]
	}
	variables := map[string]string{}
	for _, variable := range target.Variables {
		if variable.Enabled && strings.TrimSpace(variable.Name) != "" {
			variables[strings.TrimSpace(variable.Name)] = variable.Value
		}
	}
	if environmentID == "" {
		environmentID = target.ActiveEnvironmentID
	}
	for _, environment := range target.Environments {
		if environment.ID != environmentID {
			continue
		}
		for _, variable := range environment.Variables {
			if variable.Enabled && strings.TrimSpace(variable.Name) != "" {
				variables[strings.TrimSpace(variable.Name)] = variable.Value
			}
		}
		break
	}
	return variables
}

func (s *Service) registerRun(runID string, cancel context.CancelFunc) *runningRun {
	run := &runningRun{cancel: cancel}
	s.runningMu.Lock()
	if s.running == nil {
		s.running = map[string]*runningRun{}
	}
	previous := s.running[runID]
	s.running[runID] = run
	s.runningMu.Unlock()
	if previous != nil {
		previous.stop()
	}
	return run
}

func (s *Service) unregisterRun(runID string, run *runningRun) {
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	if s.running[runID] == run {
		delete(s.running, runID)
	}
}

func (run *runningRun) stop() {
	run.mu.Lock()
	run.stopped = true
	cancel := run.cancel
	run.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (run *runningRun) wasStopped() bool {
	run.mu.RLock()
	defer run.mu.RUnlock()
	return run.stopped
}

func (run *runningRun) updateResult(result RunResult) {
	run.mu.Lock()
	run.result = result
	run.updatedAt = time.Now().UnixMilli()
	run.mu.Unlock()
}

func (run *runningRun) appendStreamChunk(chunk []byte, truncated bool, contentType string, durationMs int64) {
	run.mu.Lock()
	if len(chunk) > 0 && run.streamBuf.Len() < maxEventStreamBodyBytes {
		remaining := maxEventStreamBodyBytes - run.streamBuf.Len()
		if len(chunk) > remaining {
			run.streamBuf.Write(chunk[:remaining])
			run.streamTrunc = true
		} else {
			run.streamBuf.Write(chunk)
		}
	}
	if truncated {
		run.streamTrunc = true
	}
	run.hasStreamBuf = true
	run.streamContent = contentType
	run.result.DurationMs = durationMs
	run.result.BodySize = run.streamBuf.Len()
	run.result.BodyTruncated = run.streamTrunc
	run.result.Message = "正在接收响应"
	run.updatedAt = time.Now().UnixMilli()
	run.mu.Unlock()
}

func (run *runningRun) snapshot() RunSnapshot {
	run.mu.RLock()
	defer run.mu.RUnlock()
	if run.result.RequestURL == "" && run.result.Method == "" {
		return RunSnapshot{OK: true, Running: true, Message: "请求中", UpdatedAt: run.updatedAt}
	}
	res := run.result
	if run.hasStreamBuf {
		res.Body = responseText(run.streamBuf.Bytes(), run.streamContent)
		res.BodySize = run.streamBuf.Len()
		res.BodyTruncated = run.streamTrunc
	}
	return RunSnapshot{
		OK:        true,
		Running:   true,
		Message:   res.Message,
		UpdatedAt: run.updatedAt,
		Result:    res,
	}
}

func (s *Service) httpClientForRun() *http.Client {
	client := *s.client
	client.Timeout = 0
	return &client
}

func timeoutDuration(seconds int, fallback time.Duration) time.Duration {
	if seconds <= 0 {
		return fallback
	}
	if seconds > maxTimeoutSeconds {
		seconds = maxTimeoutSeconds
	}
	return time.Duration(seconds) * time.Second
}

func defaultCollections() []Collection {
	now := time.Now().Unix()
	envID := newID("env")
	reqID := newID("req")
	collection := normalizeCollection(Collection{
		ID:   newID("col"),
		Name: "默认集合",
		Variables: []Variable{
			{ID: newID("var"), Name: "baseUrl", Value: "https://httpbin.org", Enabled: true},
		},
		Environments: []Environment{
			{
				ID:        envID,
				Name:      "默认环境",
				Variables: []Variable{{ID: newID("var"), Name: "traceId", Value: "fancun-{{$timestamp}}", Enabled: false}},
				UpdatedAt: now,
			},
		},
		Requests: []Request{
			{
				ID:       reqID,
				Name:     "GET 示例",
				Folder:   "示例",
				Method:   http.MethodGet,
				URL:      "{{baseUrl}}/get",
				BodyType: "none",
				Params:   []Param{},
				Headers: []Header{
					{ID: newID("hdr"), Name: "Accept", Value: "application/json", Enabled: true},
				},
				Assertions: []Assertion{
					{ID: newID("ast"), Kind: "status", Operator: "equals", Expected: "200", Enabled: true},
					{ID: newID("ast"), Kind: "json", Target: "url", Operator: "contains", Expected: "/get", Enabled: true},
				},
				UpdatedAt: now,
			},
		},
		ActiveEnvironmentID: envID,
		ActiveRequestID:     reqID,
		UpdatedAt:           now,
	})
	return []Collection{collection}
}

type importRequestSet struct {
	Requests []Request `json:"requests"`
}

type postmanCollection struct {
	Info struct {
		Name string `json:"name"`
	} `json:"info"`
	Item []postmanItem `json:"item"`
}

type postmanItem struct {
	Name    string          `json:"name"`
	Request *postmanRequest `json:"request"`
	Item    []postmanItem   `json:"item"`
}

type postmanRequest struct {
	Method string          `json:"method"`
	Auth   *postmanAuth    `json:"auth"`
	Header []postmanHeader `json:"header"`
	URL    interface{}     `json:"url"`
	Body   *postmanBody    `json:"body"`
}

type postmanAuth struct {
	Type   string            `json:"type"`
	Bearer []postmanAuthItem `json:"bearer"`
	Basic  []postmanAuthItem `json:"basic"`
	Apikey []postmanAuthItem `json:"apikey"`
}

type postmanAuthItem struct {
	Key   string      `json:"key"`
	Value interface{} `json:"value"`
}

type postmanHeader struct {
	Key      string `json:"key"`
	Value    string `json:"value"`
	Disabled bool   `json:"disabled"`
}

type postmanBody struct {
	Mode       string             `json:"mode"`
	Raw        string             `json:"raw"`
	URLEncoded []postmanFormField `json:"urlencoded"`
	FormData   []postmanFormField `json:"formdata"`
	GraphQL    *postmanGraphQL    `json:"graphql"`
}

type postmanFormField struct {
	Key      string `json:"key"`
	Value    string `json:"value"`
	Src      string `json:"src"`
	Type     string `json:"type"`
	Disabled bool   `json:"disabled"`
}

type postmanGraphQL struct {
	Query     string `json:"query"`
	Variables string `json:"variables"`
}

func decodeImportedRequests(raw []byte) ([]Request, error) {
	var collection Collection
	if err := json.Unmarshal(raw, &collection); err == nil && len(collection.Requests) > 0 {
		return collection.Requests, nil
	}

	var state state
	if err := json.Unmarshal(raw, &state); err == nil && len(state.Collections) > 0 {
		requests := []Request{}
		for _, collection := range state.Collections {
			for _, request := range collection.Requests {
				if strings.TrimSpace(request.Folder) == "" {
					request.Folder = collection.Name
				}
				requests = append(requests, request)
			}
		}
		if len(requests) > 0 {
			return requests, nil
		}
	}

	var set importRequestSet
	if err := json.Unmarshal(raw, &set); err == nil && len(set.Requests) > 0 {
		return set.Requests, nil
	}

	var requests []Request
	if err := json.Unmarshal(raw, &requests); err == nil && len(requests) > 0 {
		return requests, nil
	}

	var postman postmanCollection
	if err := json.Unmarshal(raw, &postman); err == nil && len(postman.Item) > 0 {
		requests := postmanRequests(postman.Item, "")
		if len(requests) > 0 {
			return requests, nil
		}
	}

	if parsed, ok := parseBruRequest(string(raw), "导入请求"); ok {
		return []Request{parsed}, nil
	}

	return nil, errors.New("未识别到可导入的请求")
}

func postmanRequests(items []postmanItem, folder string) []Request {
	requests := []Request{}
	for _, item := range items {
		name := strings.TrimSpace(item.Name)
		if item.Request != nil {
			requests = append(requests, postmanToRequest(name, folder, *item.Request))
			continue
		}
		childFolder := folder
		if name != "" {
			if childFolder != "" {
				childFolder += "/"
			}
			childFolder += name
		}
		requests = append(requests, postmanRequests(item.Item, childFolder)...)
	}
	return requests
}

func postmanToRequest(name string, folder string, request postmanRequest) Request {
	headers := make([]Header, 0, len(request.Header))
	for _, header := range request.Header {
		if strings.TrimSpace(header.Key) == "" {
			continue
		}
		headers = append(headers, Header{
			ID:      newID("hdr"),
			Name:    header.Key,
			Value:   header.Value,
			Enabled: !header.Disabled,
		})
	}

	bodyType := "none"
	body := ""
	var formFields []FormField
	graphqlVars := ""
	if request.Body != nil {
		body = request.Body.Raw
		switch strings.ToLower(strings.TrimSpace(request.Body.Mode)) {
		case "raw":
			bodyType = "text"
			if looksLikeJSON(body) {
				bodyType = "json"
			} else if strings.HasPrefix(strings.TrimSpace(body), "<") {
				bodyType = "xml"
			}
		case "urlencoded":
			bodyType = "form"
			for _, field := range request.Body.URLEncoded {
				if strings.TrimSpace(field.Key) == "" {
					continue
				}
				formFields = append(formFields, FormField{ID: newID("fld"), Name: field.Key, Value: field.Value, Type: "text", Enabled: !field.Disabled})
			}
		case "formdata":
			bodyType = "multipart"
			for _, field := range request.Body.FormData {
				if strings.TrimSpace(field.Key) == "" {
					continue
				}
				ftype := "text"
				val := field.Value
				if strings.EqualFold(field.Type, "file") {
					ftype = "file"
					val = firstNonEmpty(field.Src, field.Value)
				}
				formFields = append(formFields, FormField{ID: newID("fld"), Name: field.Key, Value: val, Type: ftype, Enabled: !field.Disabled})
			}
		case "graphql":
			bodyType = "graphql"
			if request.Body.GraphQL != nil {
				body = request.Body.GraphQL.Query
				graphqlVars = request.Body.GraphQL.Variables
			}
		}
	}

	return Request{
		ID:               newID("req"),
		Name:             firstNonEmpty(name, "导入请求"),
		Folder:           folder,
		Method:           request.Method,
		URL:              postmanURLString(request.URL),
		Auth:             postmanToAuth(request.Auth),
		BodyType:         bodyType,
		Body:             body,
		FormFields:       formFields,
		GraphQLVariables: graphqlVars,
		Params:           []Param{},
		Headers:          headers,
		Assertions: []Assertion{
			{ID: newID("ast"), Kind: "status", Operator: "equals", Expected: "200", Enabled: true},
		},
		UpdatedAt: time.Now().Unix(),
	}
}

func postmanToAuth(auth *postmanAuth) *AuthConfig {
	if auth == nil {
		return nil
	}
	get := func(items []postmanAuthItem, key string) string {
		for _, item := range items {
			if strings.EqualFold(item.Key, key) {
				if s, ok := item.Value.(string); ok {
					return s
				}
			}
		}
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(auth.Type)) {
	case "bearer":
		return &AuthConfig{Type: "bearer", Token: get(auth.Bearer, "token")}
	case "basic":
		return &AuthConfig{Type: "basic", Username: get(auth.Basic, "username"), Password: get(auth.Basic, "password")}
	case "apikey":
		in := "header"
		if strings.EqualFold(get(auth.Apikey, "in"), "query") {
			in = "query"
		}
		return &AuthConfig{Type: "apikey", Key: get(auth.Apikey, "key"), Value: get(auth.Apikey, "value"), In: in}
	default:
		return nil
	}
}

func postmanURLString(value interface{}) string {
	switch typed := value.(type) {
	case string:
		return typed
	case map[string]interface{}:
		if raw, ok := typed["raw"].(string); ok && strings.TrimSpace(raw) != "" {
			return raw
		}
		protocol, _ := typed["protocol"].(string)
		host := postmanStringSlice(typed["host"])
		path := postmanStringSlice(typed["path"])
		if len(host) == 0 {
			return ""
		}
		result := strings.Join(host, ".")
		if protocol != "" {
			result = protocol + "://" + result
		}
		if len(path) > 0 {
			result += "/" + strings.Join(path, "/")
		}
		return result
	default:
		return ""
	}
}

func postmanStringSlice(value interface{}) []string {
	items, ok := value.([]interface{})
	if !ok {
		if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
			return []string{text}
		}
		return nil
	}
	result := []string{}
	for _, item := range items {
		if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
			result = append(result, text)
		}
	}
	return result
}

func looksLikeJSON(value string) bool {
	value = strings.TrimSpace(value)
	return strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[")
}

func reidentifyRequest(request Request, now int64) Request {
	request.ID = newID("req")
	if request.UpdatedAt == 0 {
		request.UpdatedAt = now
	}
	for index := range request.Headers {
		request.Headers[index].ID = newID("hdr")
	}
	for index := range request.Params {
		request.Params[index].ID = newID("param")
	}
	for index := range request.FormFields {
		request.FormFields[index].ID = newID("fld")
	}
	for index := range request.Vars {
		request.Vars[index].ID = newID("ext")
	}
	for index := range request.Assertions {
		request.Assertions[index].ID = newID("ast")
	}
	return request
}

func normalizeCollections(collections []Collection) []Collection {
	next := make([]Collection, 0, len(collections))
	seen := map[string]bool{}
	for _, collection := range collections {
		collection = normalizeCollection(collection)
		if collection.ID == "" || seen[collection.ID] {
			continue
		}
		seen[collection.ID] = true
		next = append(next, collection)
	}
	return next
}

func normalizeCollection(collection Collection) Collection {
	if strings.TrimSpace(collection.ID) == "" {
		collection.ID = newID("col")
	}
	collection.ID = strings.TrimSpace(collection.ID)
	collection.Name = firstNonEmpty(collection.Name, "API 集合")
	collection.Auth = normalizeAuth(collection.Auth)
	collection.Headers = normalizeHeaders(collection.Headers)
	collection.Variables = normalizeVariables(collection.Variables)
	collection.Environments = normalizeEnvironments(collection.Environments)
	collection.Requests = normalizeRequests(collection.Requests)
	if len(collection.Environments) == 0 {
		collection.Environments = []Environment{{ID: newID("env"), Name: "默认环境", Variables: []Variable{}, UpdatedAt: time.Now().Unix()}}
	}
	if len(collection.Requests) == 0 {
		collection.Requests = []Request{normalizeRequest(Request{Name: "新请求", Method: http.MethodGet, URL: "https://example.com", BodyType: "none"})}
	}
	if collection.ActiveEnvironmentID == "" || !environmentExists(collection.Environments, collection.ActiveEnvironmentID) {
		collection.ActiveEnvironmentID = collection.Environments[0].ID
	}
	if collection.ActiveRequestID == "" || !requestExists(collection.Requests, collection.ActiveRequestID) {
		collection.ActiveRequestID = collection.Requests[0].ID
	}
	if collection.UpdatedAt == 0 {
		collection.UpdatedAt = time.Now().Unix()
	}
	return collection
}

func normalizeRequests(requests []Request) []Request {
	next := make([]Request, 0, len(requests))
	seen := map[string]bool{}
	for _, request := range requests {
		request = normalizeRequest(request)
		if request.ID == "" || seen[request.ID] {
			continue
		}
		seen[request.ID] = true
		next = append(next, request)
	}
	return next
}

func normalizeRequest(request Request) Request {
	if strings.TrimSpace(request.ID) == "" {
		request.ID = newID("req")
	}
	request.ID = strings.TrimSpace(request.ID)
	request.Name = firstNonEmpty(request.Name, "新请求")
	request.Folder = strings.TrimSpace(request.Folder)
	request.Method = normalizeMethod(request.Method)
	request.URL = strings.TrimSpace(request.URL)
	if request.URL == "" {
		request.URL = "https://example.com"
	}
	request.Auth = normalizeAuth(request.Auth)
	request.BodyType = normalizeBodyType(request.BodyType)
	request.FormFields = normalizeFormFields(request.FormFields)
	request.Params = normalizeParams(request.Params)
	request.Headers = normalizeHeaders(request.Headers)
	request.Vars = normalizeVarExtracts(request.Vars)
	request.Assertions = normalizeAssertions(request.Assertions)
	request.Settings = cloneSettings(request.Settings)
	if request.UpdatedAt == 0 {
		request.UpdatedAt = time.Now().Unix()
	}
	return request
}

func normalizeEnvironments(environments []Environment) []Environment {
	next := make([]Environment, 0, len(environments))
	seen := map[string]bool{}
	for _, environment := range environments {
		if strings.TrimSpace(environment.ID) == "" {
			environment.ID = newID("env")
		}
		environment.ID = strings.TrimSpace(environment.ID)
		if seen[environment.ID] {
			continue
		}
		seen[environment.ID] = true
		environment.Name = firstNonEmpty(environment.Name, "环境")
		environment.Variables = normalizeVariables(environment.Variables)
		if environment.UpdatedAt == 0 {
			environment.UpdatedAt = time.Now().Unix()
		}
		next = append(next, environment)
	}
	return next
}

func normalizeVariables(variables []Variable) []Variable {
	next := make([]Variable, 0, len(variables))
	for _, variable := range variables {
		if strings.TrimSpace(variable.ID) == "" {
			variable.ID = newID("var")
			variable.Enabled = true
		}
		variable.ID = strings.TrimSpace(variable.ID)
		variable.Name = strings.TrimSpace(variable.Name)
		next = append(next, variable)
	}
	return next
}

func normalizeHeaders(headers []Header) []Header {
	next := make([]Header, 0, len(headers))
	for _, header := range headers {
		if strings.TrimSpace(header.ID) == "" {
			header.ID = newID("hdr")
			header.Enabled = true
		}
		header.ID = strings.TrimSpace(header.ID)
		header.Name = strings.TrimSpace(header.Name)
		next = append(next, header)
	}
	return next
}

func normalizeParams(params []Param) []Param {
	next := make([]Param, 0, len(params))
	for _, param := range params {
		if strings.TrimSpace(param.ID) == "" {
			param.ID = newID("param")
			param.Enabled = true
		}
		param.ID = strings.TrimSpace(param.ID)
		param.Name = strings.TrimSpace(param.Name)
		param.Type = normalizeParamType(param.Type)
		next = append(next, param)
	}
	return next
}

func normalizeAssertions(assertions []Assertion) []Assertion {
	next := make([]Assertion, 0, len(assertions))
	for _, assertion := range assertions {
		if strings.TrimSpace(assertion.ID) == "" {
			assertion.ID = newID("ast")
			assertion.Enabled = true
		}
		assertion.ID = strings.TrimSpace(assertion.ID)
		assertion.Kind = normalizeAssertionKind(assertion.Kind)
		assertion.Operator = normalizeOperator(assertion.Operator)
		assertion.Target = strings.TrimSpace(assertion.Target)
		next = append(next, assertion)
	}
	return next
}

func normalizeMethod(method string) string {
	method = strings.ToUpper(strings.TrimSpace(method))
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions:
		return method
	default:
		if isHTTPToken(method) {
			return method
		}
		return http.MethodGet
	}
}

func isHTTPToken(method string) bool {
	if method == "" {
		return false
	}
	for _, r := range method {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", r) {
			continue
		}
		return false
	}
	return true
}

func normalizeBodyType(bodyType string) string {
	switch strings.ToLower(strings.TrimSpace(bodyType)) {
	case "json", "text", "xml", "form", "multipart", "graphql", "none":
		return strings.ToLower(strings.TrimSpace(bodyType))
	default:
		return "none"
	}
}

func normalizeParamType(paramType string) string {
	switch strings.ToLower(strings.TrimSpace(paramType)) {
	case "path":
		return "path"
	default:
		return "query"
	}
}

func normalizeAssertionKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "status", "header", "body", "json", "response_time":
		return strings.ToLower(strings.TrimSpace(kind))
	default:
		return "status"
	}
}

func normalizeOperator(operator string) string {
	switch strings.ToLower(strings.TrimSpace(operator)) {
	case "equals", "not_equals", "contains", "not_contains", "matches", "exists", "less_than", "greater_than":
		return strings.ToLower(strings.TrimSpace(operator))
	default:
		return "equals"
	}
}

func applyVariables(text string, variables map[string]string) (string, []string) {
	current := text
	var lastMissing []string
	for pass := 0; pass < maxVariableResolvePasses; pass++ {
		missing := []string{}
		changed := false
		next := templateTokenPattern.ReplaceAllStringFunc(current, func(match string) string {
			groups := templateTokenPattern.FindStringSubmatch(match)
			if len(groups) != 2 {
				return match
			}
			name := groups[1]
			if dynamic, ok := dynamicVariableValue(name); ok {
				changed = true
				return dynamic
			}
			if value, ok := variables[name]; ok {
				if value != match {
					changed = true
				}
				return value
			}
			missing = append(missing, name)
			return match
		})
		current = next
		lastMissing = missing
		if !changed {
			break
		}
	}
	return current, lastMissing
}

var bracedPathParamPattern = regexp.MustCompile(`\{([^{}/]+)\}`)

func replaceURLPathParams(rawURL string, pathValues map[string]string) string {
	if len(pathValues) == 0 || rawURL == "" {
		return rawURL
	}
	// Separate query/fragment suffix so path param substitution never touches query or fragment.
	suffixIdx := len(rawURL)
	if qIdx := strings.IndexAny(rawURL, "?#"); qIdx >= 0 {
		suffixIdx = qIdx
	}
	beforeSuffix := rawURL[:suffixIdx]
	suffix := rawURL[suffixIdx:]

	// Separate scheme://authority prefix so port numbers (e.g. :8080) or host are never touched.
	prefix := ""
	pathPart := beforeSuffix
	if schemeIdx := strings.Index(beforeSuffix, "://"); schemeIdx >= 0 {
		rest := beforeSuffix[schemeIdx+3:]
		slashIdx := strings.IndexByte(rest, '/')
		if slashIdx < 0 {
			// URL has no path component at all.
			return rawURL
		}
		splitAt := schemeIdx + 3 + slashIdx
		prefix = beforeSuffix[:splitAt]
		pathPart = beforeSuffix[splitAt:]
	}

	if pathPart == "" {
		return rawURL
	}
	segments := strings.Split(pathPart, "/")
	for i, seg := range segments {
		if seg == "" {
			continue
		}
		if strings.HasPrefix(seg, ":") {
			if val, ok := pathValues[seg[1:]]; ok {
				segments[i] = val
				continue
			}
		}
		if strings.ContainsRune(seg, '{') {
			segments[i] = bracedPathParamPattern.ReplaceAllStringFunc(seg, func(match string) string {
				key := match[1 : len(match)-1]
				if val, ok := pathValues[key]; ok {
					return val
				}
				return match
			})
		}
	}
	return prefix + strings.Join(segments, "/") + suffix
}

func resolveRequestURL(rawURL string, params []Param, variables map[string]string) (string, []string) {
	resolvedURL, missing := applyVariables(rawURL, variables)
	pathValues := make(map[string]string)
	for _, param := range params {
		if !param.Enabled || param.Type != "path" || strings.TrimSpace(param.Name) == "" {
			continue
		}
		name, missingName := applyVariables(param.Name, variables)
		value, missingValue := applyVariables(param.Value, variables)
		missing = append(missing, missingName...)
		missing = append(missing, missingValue...)
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		pathValues[name] = url.PathEscape(value)
	}
	resolvedURL = replaceURLPathParams(resolvedURL, pathValues)

	type queryKV struct{ k, v string }
	var extraQuery []queryKV
	for _, param := range params {
		if !param.Enabled || param.Type != "query" || strings.TrimSpace(param.Name) == "" {
			continue
		}
		name, missingName := applyVariables(param.Name, variables)
		value, missingValue := applyVariables(param.Value, variables)
		missing = append(missing, missingName...)
		missing = append(missing, missingValue...)
		if strings.TrimSpace(name) == "" {
			continue
		}
		extraQuery = append(extraQuery, queryKV{k: name, v: value})
	}
	if len(extraQuery) == 0 {
		return resolvedURL, missing
	}

	// Update only the query string without re-encoding or corrupting percent-encoded path params (e.g. %2F).
	baseAndQuery := resolvedURL
	fragment := ""
	if hashIdx := strings.IndexByte(resolvedURL, '#'); hashIdx >= 0 {
		baseAndQuery = resolvedURL[:hashIdx]
		fragment = resolvedURL[hashIdx:]
	}
	basePart := baseAndQuery
	rawQuery := ""
	if qIdx := strings.IndexByte(baseAndQuery, '?'); qIdx >= 0 {
		basePart = baseAndQuery[:qIdx]
		rawQuery = baseAndQuery[qIdx+1:]
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return resolvedURL, missing
	}
	for _, kv := range extraQuery {
		query.Add(kv.k, kv.v)
	}
	encoded := query.Encode()
	if encoded == "" {
		return basePart + fragment, missing
	}
	return basePart + "?" + encoded + fragment, missing
}

func isEventStreamResponse(contentType string) bool {
	mediaType, _, _ := mime.ParseMediaType(contentType)
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	return mediaType == "text/event-stream" || strings.Contains(strings.ToLower(contentType), "event-stream")
}

func requestLooksLikeEventStream(resolvedURL string, headers []Header) bool {
	if eventStreamURLPattern.MatchString(resolvedURL) {
		return true
	}
	for _, header := range headers {
		name := strings.ToLower(strings.TrimSpace(header.Name))
		value := strings.ToLower(strings.TrimSpace(header.Value))
		if name == "accept" && strings.Contains(value, "event-stream") {
			return true
		}
	}
	return false
}

func readEventStreamBody(ctx context.Context, body io.ReadCloser, onChunk func([]byte, bool), onEvent func(SSEEvent)) ([]byte, bool, error) {
	var buffer bytes.Buffer
	reader := bufio.NewReader(body)
	truncated := false

	var (
		seq       int
		curEvent  string
		curID     string
		curRetry  int
		dataLines []string
		hasFields bool
	)

	flushEvent := func() {
		if !hasFields {
			return
		}
		seq++
		evName := strings.TrimSpace(curEvent)
		if evName == "" {
			evName = "message"
		}
		data := strings.Join(dataLines, "\n")
		ev := SSEEvent{
			Seq:        seq,
			Event:      evName,
			ID:         strings.TrimSpace(curID),
			Data:       data,
			Retry:      curRetry,
			Bytes:      len(data),
			ReceivedAt: time.Now(),
		}
		curEvent = ""
		curID = ""
		curRetry = 0
		dataLines = nil
		hasFields = false
		if onEvent != nil {
			onEvent(ev)
		}
	}

	feedLine := func(rawLine string) {
		line := strings.TrimRight(rawLine, "\r\n")
		if line == "" {
			flushEvent()
			return
		}
		if strings.HasPrefix(line, ":") {
			return
		}
		fieldName := line
		fieldVal := ""
		if idx := strings.IndexByte(line, ':'); idx >= 0 {
			fieldName = line[:idx]
			fieldVal = line[idx+1:]
			if strings.HasPrefix(fieldVal, " ") {
				fieldVal = fieldVal[1:]
			}
		}
		switch fieldName {
		case "event":
			curEvent = fieldVal
			hasFields = true
		case "data":
			dataLines = append(dataLines, fieldVal)
			hasFields = true
		case "id":
			curID = fieldVal
			hasFields = true
		case "retry":
			if n, err := strconv.Atoi(strings.TrimSpace(fieldVal)); err == nil && n >= 0 {
				curRetry = n
			}
			hasFields = true
		}
	}

	for {
		line, err := reader.ReadString('\n')
		if line != "" {
			var appended []byte
			if buffer.Len() < maxEventStreamBodyBytes {
				remaining := maxEventStreamBodyBytes - buffer.Len()
				if len(line) > remaining {
					appended = []byte(line[:remaining])
					buffer.Write(appended)
					truncated = true
				} else {
					appended = []byte(line)
					buffer.Write(appended)
				}
			} else {
				truncated = true
			}
			if onChunk != nil && (len(appended) > 0 || truncated) {
				onChunk(appended, truncated)
			}
			feedLine(line)
		}
		if err == nil {
			continue
		}
		flushEvent()
		if errors.Is(err, io.EOF) {
			return eventStreamBytes(buffer), truncated, nil
		}
		if ctx.Err() != nil {
			if buffer.Len() > 0 {
				return buffer.Bytes(), truncated, nil
			}
			return []byte("SSE 连接已建立，暂未收到事件"), false, nil
		}
		return eventStreamBytes(buffer), truncated, err
	}
}

func eventStreamBytes(buffer bytes.Buffer) []byte {
	if buffer.Len() == 0 {
		return []byte("SSE 连接已建立，暂未收到事件")
	}
	return buffer.Bytes()
}

func readResponseBody(reader io.Reader) ([]byte, bool, error) {
	limited := io.LimitReader(reader, maxResponseBodyBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, false, err
	}
	if len(body) > maxResponseBodyBytes {
		return body[:maxResponseBodyBytes], true, nil
	}
	return body, false, nil
}

func isInspectableTextContentType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.TrimSpace(strings.Split(contentType, ";")[0])
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	switch {
	case mediaType == "",
		strings.HasPrefix(mediaType, "text/"),
		strings.Contains(mediaType, "json"),
		strings.Contains(mediaType, "xml"),
		mediaType == "application/javascript",
		mediaType == "application/ecmascript",
		mediaType == "application/yaml",
		mediaType == "application/x-yaml",
		mediaType == "application/x-www-form-urlencoded",
		mediaType == "application/graphql",
		strings.HasSuffix(mediaType, "+yaml"):
		return true
	default:
		return false
	}
}

func responseText(body []byte, contentType string) string {
	if isInspectableTextContentType(contentType) {
		return strings.ToValidUTF8(string(body), "")
	}
	return fmt.Sprintf("<%d bytes binary response>", len(body))
}

func responseHeaders(headers http.Header) []Header {
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	result := make([]Header, 0, len(names))
	for _, name := range names {
		result = append(result, Header{
			ID:      newID("hdr"),
			Name:    name,
			Value:   strings.Join(headers.Values(name), ", "),
			Enabled: true,
		})
	}
	return result
}

type assertionEvalCache struct {
	parsedJSONReady bool
	parsedJSON      interface{}
	parsedJSONErr   error
}

func evaluateAssertions(assertions []Assertion, result RunResult) []AssertionResult {
	results := []AssertionResult{}
	var cache assertionEvalCache
	for _, assertion := range assertions {
		if !assertion.Enabled {
			continue
		}
		results = append(results, evaluateAssertionWithCache(assertion, result, &cache))
	}
	return results
}

func evaluateAssertion(assertion Assertion, result RunResult) AssertionResult {
	var cache assertionEvalCache
	return evaluateAssertionWithCache(assertion, result, &cache)
}

func evaluateAssertionWithCache(assertion Assertion, result RunResult, cache *assertionEvalCache) AssertionResult {
	assertion = normalizeAssertions([]Assertion{assertion})[0]
	actual, exists, err := assertionActualWithCache(assertion, result, cache)
	passed := false
	message := ""
	if err != nil {
		message = err.Error()
	} else {
		passed, message = compareActual(assertion, actual, exists)
	}
	return AssertionResult{
		ID:       assertion.ID,
		Kind:     assertion.Kind,
		Target:   assertion.Target,
		Operator: assertion.Operator,
		Expected: assertion.Expected,
		Actual:   actual,
		Passed:   passed,
		Message:  message,
	}
}

func assertionActual(assertion Assertion, result RunResult) (string, bool, error) {
	var cache assertionEvalCache
	return assertionActualWithCache(assertion, result, &cache)
}

func assertionActualWithCache(assertion Assertion, result RunResult, cache *assertionEvalCache) (string, bool, error) {
	switch assertion.Kind {
	case "status":
		return strconv.Itoa(result.StatusCode), true, nil
	case "response_time":
		return strconv.FormatInt(result.DurationMs, 10), true, nil
	case "header":
		name := strings.TrimSpace(assertion.Target)
		if name == "" {
			return "", false, errors.New("响应头断言需要名称")
		}
		for _, header := range result.Headers {
			if strings.EqualFold(header.Name, name) {
				return header.Value, true, nil
			}
		}
		return "", false, nil
	case "body":
		return result.Body, result.Body != "", nil
	case "json":
		if cache == nil || !cache.parsedJSONReady {
			var parsed interface{}
			var parseErr error
			if strings.TrimSpace(result.Body) == "" {
				parseErr = errors.New("响应体不是 JSON")
			} else {
				decoder := json.NewDecoder(strings.NewReader(result.Body))
				decoder.UseNumber()
				if err := decoder.Decode(&parsed); err != nil {
					parseErr = fmt.Errorf("响应体不是有效 JSON: %w", err)
				}
			}
			if cache != nil {
				cache.parsedJSONReady = true
				cache.parsedJSON = parsed
				cache.parsedJSONErr = parseErr
			}
			if parseErr != nil {
				return "", false, parseErr
			}
			value, ok := jsonPathValue(parsed, assertion.Target)
			if !ok {
				return "", false, nil
			}
			return stringifyValue(value), true, nil
		}
		if cache.parsedJSONErr != nil {
			return "", false, cache.parsedJSONErr
		}
		value, ok := jsonPathValue(cache.parsedJSON, assertion.Target)
		if !ok {
			return "", false, nil
		}
		return stringifyValue(value), true, nil
	default:
		return "", false, errors.New("未知断言类型")
	}
}

func compareActual(assertion Assertion, actual string, exists bool) (bool, string) {
	if assertion.Operator == "exists" {
		if exists {
			return true, "存在"
		}
		return false, "不存在"
	}
	if !exists && (assertion.Kind == "json" || assertion.Kind == "header") {
		if assertion.Kind == "json" {
			return false, "JSON 路径不存在"
		}
		return false, "响应头不存在"
	}
	switch assertion.Operator {
	case "equals":
		if assertion.Kind == "json" && semanticJSONEqual(actual, assertion.Expected) {
			return true, "相等"
		}
		if actual == assertion.Expected {
			return true, "相等"
		}
		return false, "不相等"
	case "not_equals":
		if assertion.Kind == "json" && semanticJSONEqual(actual, assertion.Expected) {
			return false, "相等"
		}
		if actual != assertion.Expected {
			return true, "不相等"
		}
		return false, "相等"
	case "contains":
		if strings.Contains(actual, assertion.Expected) {
			return true, "已包含"
		}
		return false, "未包含"
	case "not_contains":
		if !strings.Contains(actual, assertion.Expected) {
			return true, "不包含"
		}
		return false, "仍包含"
	case "matches":
		re, err := regexp.Compile(assertion.Expected)
		if err != nil {
			return false, "正则表达式无效"
		}
		if re.MatchString(actual) {
			return true, "匹配"
		}
		return false, "不匹配"
	case "less_than":
		return compareNumber(actual, assertion.Expected, func(left, right float64) bool { return left < right }, "小于")
	case "greater_than":
		return compareNumber(actual, assertion.Expected, func(left, right float64) bool { return left > right }, "大于")
	default:
		return false, "未知断言操作"
	}
}

func compareNumber(actual string, expected string, compare func(float64, float64) bool, label string) (bool, string) {
	left, leftErr := strconv.ParseFloat(strings.TrimSpace(actual), 64)
	right, rightErr := strconv.ParseFloat(strings.TrimSpace(expected), 64)
	if leftErr != nil || rightErr != nil {
		return false, "无法按数字比较"
	}
	if compare(left, right) {
		return true, label
	}
	return false, "数字比较未通过"
}

func semanticJSONEqual(actual string, expected string) bool {
	var left interface{}
	var right interface{}
	leftDecoder := json.NewDecoder(strings.NewReader(actual))
	leftDecoder.UseNumber()
	rightDecoder := json.NewDecoder(strings.NewReader(expected))
	rightDecoder.UseNumber()
	if leftDecoder.Decode(&left) != nil || rightDecoder.Decode(&right) != nil {
		return false
	}
	// Reject trailing garbage after the first JSON value.
	var extra interface{}
	if !errors.Is(leftDecoder.Decode(&extra), io.EOF) || !errors.Is(rightDecoder.Decode(&extra), io.EOF) {
		return false
	}
	return reflect.DeepEqual(left, right)
}

type jsonPathStep struct {
	isIndex bool
	key     string
	index   int
}

func parseJSONPath(path string) ([]jsonPathStep, bool) {
	path = strings.TrimSpace(path)
	if path == "" || path == "$" {
		return nil, true
	}
	i := 0
	if path[0] == '$' {
		i = 1
	}
	var steps []jsonPathStep
	for i < len(path) {
		switch path[i] {
		case '.':
			i++
			start := i
			for i < len(path) && path[i] != '.' && path[i] != '[' {
				i++
			}
			if i == start {
				return nil, false
			}
			steps = append(steps, jsonPathStep{key: path[start:i]})
		case '[':
			i++
			for i < len(path) && (path[i] == ' ' || path[i] == '\t') {
				i++
			}
			if i >= len(path) {
				return nil, false
			}
			if path[i] == '"' || path[i] == '\'' {
				quote := path[i]
				i++
				var sb strings.Builder
				closed := false
				for i < len(path) {
					ch := path[i]
					i++
					if ch == '\\' && i < len(path) {
						sb.WriteByte(path[i])
						i++
						continue
					}
					if ch == quote {
						closed = true
						break
					}
					sb.WriteByte(ch)
				}
				if !closed {
					return nil, false
				}
				for i < len(path) && (path[i] == ' ' || path[i] == '\t') {
					i++
				}
				if i >= len(path) || path[i] != ']' {
					return nil, false
				}
				i++
				steps = append(steps, jsonPathStep{key: sb.String()})
			} else {
				closeIdx := strings.IndexByte(path[i:], ']')
				if closeIdx <= 0 {
					return nil, false
				}
				rawIdx := strings.TrimSpace(path[i : i+closeIdx])
				idx, err := strconv.Atoi(rawIdx)
				if err != nil {
					return nil, false
				}
				i += closeIdx + 1
				steps = append(steps, jsonPathStep{isIndex: true, index: idx})
			}
		default:
			if i != 0 {
				return nil, false
			}
			start := i
			for i < len(path) && path[i] != '.' && path[i] != '[' {
				i++
			}
			if i == start {
				return nil, false
			}
			steps = append(steps, jsonPathStep{key: path[start:i]})
		}
	}
	return steps, true
}

func jsonPathValue(value interface{}, path string) (interface{}, bool) {
	steps, ok := parseJSONPath(path)
	if !ok {
		return nil, false
	}
	current := value
	for _, step := range steps {
		if step.isIndex {
			array, ok := current.([]interface{})
			if !ok || step.index < 0 || step.index >= len(array) {
				return nil, false
			}
			current = array[step.index]
		} else {
			object, ok := current.(map[string]interface{})
			if !ok {
				return nil, false
			}
			current, ok = object[step.key]
			if !ok {
				return nil, false
			}
		}
	}
	return current, true
}

func stringifyValue(value interface{}) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return typed
	case json.Number:
		return typed.String()
	case bool:
		return strconv.FormatBool(typed)
	default:
		var buffer bytes.Buffer
		encoder := json.NewEncoder(&buffer)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(value); err != nil {
			return fmt.Sprint(value)
		}
		return strings.TrimSpace(buffer.String())
	}
}

func countAssertionResults(results []AssertionResult) (int, int) {
	passed := 0
	failed := 0
	for _, result := range results {
		if result.Passed {
			passed++
		} else {
			failed++
		}
	}
	return passed, failed
}

func cloneCollections(collections []Collection) []Collection {
	if len(collections) == 0 {
		return []Collection{}
	}
	cloned := make([]Collection, len(collections))
	for i, col := range collections {
		cloned[i] = cloneCollectionValue(col)
	}
	return cloned
}

func cloneCollectionValue(col Collection) Collection {
	out := col
	out.Auth = cloneAuth(col.Auth)
	if col.Headers != nil {
		out.Headers = append([]Header(nil), col.Headers...)
	}
	if col.Variables != nil {
		out.Variables = append([]Variable(nil), col.Variables...)
	}
	if col.Environments != nil {
		out.Environments = make([]Environment, len(col.Environments))
		for i, env := range col.Environments {
			out.Environments[i] = env
			if env.Variables != nil {
				out.Environments[i].Variables = append([]Variable(nil), env.Variables...)
			}
		}
	}
	if col.Requests != nil {
		out.Requests = make([]Request, len(col.Requests))
		for i, req := range col.Requests {
			out.Requests[i] = req
			out.Requests[i].Auth = cloneAuth(req.Auth)
			out.Requests[i].Settings = cloneSettings(req.Settings)
			if req.FormFields != nil {
				out.Requests[i].FormFields = append([]FormField(nil), req.FormFields...)
			}
			if req.Params != nil {
				out.Requests[i].Params = append([]Param(nil), req.Params...)
			}
			if req.Headers != nil {
				out.Requests[i].Headers = append([]Header(nil), req.Headers...)
			}
			if req.Vars != nil {
				out.Requests[i].Vars = append([]VarExtract(nil), req.Vars...)
			}
			if req.Assertions != nil {
				out.Requests[i].Assertions = append([]Assertion(nil), req.Assertions...)
			}
		}
	}
	return out
}

func collectionExists(collections []Collection, id string) bool {
	for _, collection := range collections {
		if collection.ID == id {
			return true
		}
	}
	return false
}

func environmentExists(environments []Environment, id string) bool {
	for _, environment := range environments {
		if environment.ID == id {
			return true
		}
	}
	return false
}

func requestExists(requests []Request, id string) bool {
	for _, request := range requests {
		if request.ID == id {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	next := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		next = append(next, value)
	}
	sort.Strings(next)
	return next
}

func newID(prefix string) string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + hex.EncodeToString(raw[:])
}

func defaultPath() string {
	if dir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(dir) != "" {
		return filepath.Join(dir, "Fancun", "api_testing.json")
	}
	return filepath.Join(".", "api_testing.json")
}
