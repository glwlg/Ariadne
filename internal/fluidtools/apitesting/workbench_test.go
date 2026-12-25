package apitestingui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fancun/internal/apitesting"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

func TestKeyValueParsingAndFormatting(t *testing.T) {
	t.Run("params roundtrip and id preservation", func(t *testing.T) {
		existing := []apitesting.Param{
			{ID: "p-id", Name: "id", Value: "42", Type: "path", Enabled: true},
			{ID: "p-page", Name: "page", Value: "1", Type: "query", Enabled: true},
		}
		text := "id=99\npage=2\n# debug=true\ntoken=a=b==c\n\n"
		parsed := ParseParamsText(text, existing)
		if len(parsed) != 4 {
			t.Fatalf("expected 4 params, got %d", len(parsed))
		}
		if parsed[0].ID != "p-id" || parsed[0].Type != "path" || parsed[0].Value != "99" || !parsed[0].Enabled {
			t.Fatalf("unexpected param[0]: %+v", parsed[0])
		}
		if parsed[1].ID != "p-page" || parsed[1].Type != "query" || parsed[1].Value != "2" {
			t.Fatalf("unexpected param[1]: %+v", parsed[1])
		}
		if parsed[2].Name != "debug" || parsed[2].Value != "true" || parsed[2].Enabled {
			t.Fatalf("expected disabled debug param, got %+v", parsed[2])
		}
		if parsed[3].Name != "token" || parsed[3].Value != "a=b==c" {
			t.Fatalf("expected value with '=' preserved, got %+v", parsed[3])
		}
		formatted := FormatParamsText(parsed)
		if formatted != "id=99\npage=2\n# debug=true\ntoken=a=b==c" {
			t.Fatalf("unexpected formatted params:\n%s", formatted)
		}
	})

	t.Run("headers parsing with colon and disabled prefix", func(t *testing.T) {
		existing := []apitesting.Header{
			{ID: "h-auth", Name: "Authorization", Value: "Bearer old", Enabled: true},
		}
		text := "Authorization: Bearer new:token\n# X-Trace: 123\nAccept=application/json\n"
		parsed := ParseHeadersText(text, existing)
		if len(parsed) != 3 {
			t.Fatalf("expected 3 headers, got %d", len(parsed))
		}
		if parsed[0].ID != "h-auth" || parsed[0].Value != "Bearer new:token" || !parsed[0].Enabled {
			t.Fatalf("unexpected header[0]: %+v", parsed[0])
		}
		if parsed[1].Name != "X-Trace" || parsed[1].Value != "123" || parsed[1].Enabled {
			t.Fatalf("expected disabled header[1], got %+v", parsed[1])
		}
		if parsed[2].Name != "Accept" || parsed[2].Value != "application/json" {
			t.Fatalf("unexpected header[2]: %+v", parsed[2])
		}
		formatted := FormatHeadersText(parsed)
		if !strings.Contains(formatted, "Authorization: Bearer new:token") || !strings.Contains(formatted, "# X-Trace: 123") {
			t.Fatalf("unexpected formatted headers:\n%s", formatted)
		}
	})

	t.Run("variables preserve secret flag and id", func(t *testing.T) {
		existing := []apitesting.Variable{
			{ID: "v-secret", Name: "apiKey", Value: "old", Enabled: true, Secret: true},
		}
		parsed := ParseVariablesText("apiKey=new-secret\n# region=cn\n", existing)
		if len(parsed) != 2 {
			t.Fatalf("expected 2 variables, got %d", len(parsed))
		}
		if parsed[0].ID != "v-secret" || !parsed[0].Secret || parsed[0].Value != "new-secret" {
			t.Fatalf("expected preserved secret variable, got %+v", parsed[0])
		}
		if parsed[1].Name != "region" || parsed[1].Enabled {
			t.Fatalf("expected disabled variable, got %+v", parsed[1])
		}
		if got := FormatVariablesText(parsed); got != "apiKey=new-secret\n# region=cn" {
			t.Fatalf("unexpected formatted variables: %q", got)
		}
	})
}

func TestFormatJSONAndFilterRequests(t *testing.T) {
	pretty, err := FormatJSON(`{"b":1,"a":{"x":"y"}}`)
	if err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	if !strings.Contains(pretty, "\n  \"a\": {") {
		t.Fatalf("expected indented JSON, got:\n%s", pretty)
	}
	if _, err := FormatJSON(`{bad json`); err == nil {
		t.Fatalf("expected error for invalid JSON")
	}

	reqs := []apitesting.Request{
		{ID: "1", Name: "List Users", Method: "GET", URL: "{{baseUrl}}/users", Folder: "Auth"},
		{ID: "2", Name: "Create Order", Method: "POST", URL: "{{baseUrl}}/orders", Folder: "Billing"},
	}
	if got := FilterRequests(reqs, "post"); len(got) != 1 || got[0].ID != "2" {
		t.Fatalf("expected method filter match, got %+v", got)
	}
	if got := FilterRequests(reqs, "auth"); len(got) != 1 || got[0].ID != "1" {
		t.Fatalf("expected folder filter match, got %+v", got)
	}
	if got := FilterRequests(reqs, ""); len(got) != 2 {
		t.Fatalf("expected all requests for empty filter, got %d", len(got))
	}
}

func TestWorkbenchRequestEditingAndRunner(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Test-Header", r.Header.Get("X-Client"))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":    true,
				"url":   "https://example.test/get",
				"query": r.URL.Query().Get("q"),
			})
		case "/fail":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	storePath := filepath.Join(t.TempDir(), "api_testing.json")
	svc := apitesting.NewServiceWithPath(storePath, srv.Client())

	var copied string
	wb := newWorkbench(Deps{
		API: svc,
		CopyText: func(text string) bool {
			copied = text
			return true
		},
	})
	defer wb.dispose()

	// Verify buildTree creates a valid element without panicking.
	tree := wb.buildTree()
	if tree.Widget == nil {
		t.Fatalf("expected buildTree to return non-nil widget")
	}

	// Update collection variables to point baseUrl to our httptest server.
	wb.colVarsTextProp.Set("baseUrl=" + srv.URL)
	wb.envVarsTextProp.Set("clientName=fancun-test")

	// Edit initial request.
	wb.reqNameProp.Set("健康检查")
	wb.methodProp.Set("GET")
	wb.urlProp.Set("{{baseUrl}}/ok")
	wb.paramsTextProp.Set("q=hello")
	wb.headersTextProp.Set("X-Client: {{clientName}}")

	if !wb.dirty {
		t.Fatalf("expected workbench draft to be dirty after edits")
	}
	if !wb.saveCollection() {
		t.Fatalf("expected saveCollection to succeed")
	}
	if wb.dirty {
		t.Fatalf("expected dirty flag to clear after save")
	}

	// Send single request and wait for async completion.
	wb.sendRequest()
	waitUntil(t, 3*time.Second, func() bool {
		wb.mu.Lock()
		defer wb.mu.Unlock()
		return !wb.runningReq && len(wb.responses) > 0
	})

	if !strings.Contains(wb.respStatusProp.Get(), "200") {
		t.Fatalf("expected 200 status, got %q", wb.respStatusProp.Get())
	}
	if !strings.Contains(wb.respBodyProp.Get(), `"hello"`) {
		t.Fatalf("expected response body to contain query echo, got %q", wb.respBodyProp.Get())
	}
	if !strings.Contains(wb.respHeadersProp.Get(), "X-Test-Header: fancun-test") {
		t.Fatalf("expected resolved header in response headers, got %q", wb.respHeadersProp.Get())
	}

	wb.copyResponseBody()
	if copied == "" || !strings.Contains(copied, `"hello"`) {
		t.Fatalf("expected CopyText to receive response body, got %q", copied)
	}

	// Add a second failing request and run collection batch runner.
	wb.addRequest()
	wb.reqNameProp.Set("错误接口")
	wb.urlProp.Set("{{baseUrl}}/fail")
	if !wb.saveCollection() {
		t.Fatalf("expected saveCollection after adding request to succeed")
	}

	wb.runCollectionBatch()
	waitUntil(t, 3*time.Second, func() bool {
		wb.mu.Lock()
		defer wb.mu.Unlock()
		return !wb.runningCollection && wb.runnerResult != nil
	})

	wb.mu.Lock()
	runRes := wb.runnerResult
	wb.mu.Unlock()
	if runRes == nil {
		t.Fatalf("expected runnerResult to be populated")
	}
	if runRes.Total != 2 || runRes.Passed != 1 || runRes.Failed != 1 {
		t.Fatalf("expected 2 total / 1 passed / 1 failed, got %+v", runRes)
	}
	rows := wb.runnerRowsProp.Get()
	if len(rows) != 2 {
		t.Fatalf("expected 2 runner rows, got %d", len(rows))
	}
	if wb.runnerEmptyVisProp.Get() {
		t.Fatalf("expected runnerEmptyVisProp to be false after batch run")
	}
	if !strings.Contains(wb.runnerSummaryProp.Get(), "通过 1 / 失败 1 / 共 2") {
		t.Fatalf("unexpected runner summary: %q", wb.runnerSummaryProp.Get())
	}

	// Verify NewContent and idempotent cleanup.
	content, cleanup := NewContent(Deps{API: svc})
	if content == nil || cleanup == nil {
		t.Fatalf("expected non-nil content and cleanup from NewContent")
	}
	cleanup()
	cleanup()
}

func TestWorkbenchSSEStreamingAndFloatingTipNoLayoutShift(t *testing.T) {
	releaseChunk2 := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("data: chunk-1\n\n"))
		flusher.Flush()
		select {
		case <-releaseChunk2:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte("data: chunk-2\n\n"))
		flusher.Flush()
	}))
	defer srv.Close()

	storePath := filepath.Join(t.TempDir(), "api_testing_sse.json")
	svc := apitesting.NewServiceWithPath(storePath, srv.Client())
	wb := newWorkbench(Deps{API: svc})
	defer wb.dispose()

	// 1. Verify floating tip causes zero layout shift on the URL bar.
	ui := fluidui.NewUI()
	if err := ui.AddTree(wb.buildTree()); err != nil {
		t.Fatalf("AddTree failed: %v", err)
	}
	viewport := fluidui.Rect{W: 1120, H: 760}
	if err := ui.Layout(viewport); err != nil {
		t.Fatalf("initial Layout failed: %v", err)
	}
	beforeURL, ok := ui.Bounds(idURLInput)
	if !ok {
		t.Fatalf("expected URL input widget %q in layout tree", idURLInput)
	}
	wb.showFeedback("已保存集合", false)
	if err := ui.Layout(viewport); err != nil {
		t.Fatalf("Layout with floating tip failed: %v", err)
	}
	afterURL, ok := ui.Bounds(idURLInput)
	if !ok {
		t.Fatalf("expected URL input widget %q after showing feedback", idURLInput)
	}
	if beforeURL != afterURL {
		t.Fatalf("floating tip shifted URL bar layout: before=%+v after=%+v", beforeURL, afterURL)
	}

	// 2. Verify SSE endpoint streams chunk-1 BEFORE chunk-2 is released and stream closes.
	wb.urlProp.Set(srv.URL + "/stream")
	wb.sendRequest()

	waitUntil(t, 3*time.Second, func() bool {
		return strings.Contains(wb.respBodyProp.Get(), "chunk-1")
	})
	if !wb.runningVisProp.Get() {
		t.Fatalf("expected request to still be running while SSE stream is open")
	}
	if !strings.Contains(wb.respStatusProp.Get(), "流式接收中") {
		t.Fatalf("expected streaming status badge while SSE is active, got %q", wb.respStatusProp.Get())
	}

	close(releaseChunk2)
	waitUntil(t, 3*time.Second, func() bool {
		wb.mu.Lock()
		defer wb.mu.Unlock()
		return !wb.runningReq
	})
	body := wb.respBodyProp.Get()
	if !strings.Contains(body, "chunk-1") || !strings.Contains(body, "chunk-2") {
		t.Fatalf("expected complete SSE output with both chunks, got %q", body)
	}
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("condition not met within %v", timeout)
}
