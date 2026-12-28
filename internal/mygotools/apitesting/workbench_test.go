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

	"github.com/egoist/mygo/ui"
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

	t.Run("assertions and var extracts roundtrip", func(t *testing.T) {
		assertText := "status equals 200\njson $.ok equals true\n# response_time less_than 500\n"
		parsedAsserts := ParseAssertionsText(assertText, nil)
		if len(parsedAsserts) != 3 {
			t.Fatalf("expected 3 assertions, got %d", len(parsedAsserts))
		}
		if parsedAsserts[0].Kind != "status" || parsedAsserts[0].Operator != "equals" || parsedAsserts[0].Expected != "200" {
			t.Fatalf("unexpected assertion[0]: %+v", parsedAsserts[0])
		}
		if parsedAsserts[1].Kind != "json" || parsedAsserts[1].Target != "$.ok" || parsedAsserts[1].Expected != "true" {
			t.Fatalf("unexpected assertion[1]: %+v", parsedAsserts[1])
		}
		if parsedAsserts[2].Enabled {
			t.Fatalf("expected disabled assertion[2], got %+v", parsedAsserts[2])
		}
		if got := FormatAssertionsText(parsedAsserts); !strings.Contains(got, "json $.ok equals true") || !strings.Contains(got, "# response_time less_than 500") {
			t.Fatalf("unexpected formatted assertions:\n%s", got)
		}

		extractText := "token = json:$.data.token [environment]\n# trace = header:X-Trace [collection]\n"
		parsedEx := ParseVarExtractsText(extractText, nil)
		if len(parsedEx) != 2 {
			t.Fatalf("expected 2 var extracts, got %d", len(parsedEx))
		}
		if parsedEx[0].Name != "token" || parsedEx[0].Source != "json" || parsedEx[0].Target != "$.data.token" || parsedEx[0].Scope != "environment" || !parsedEx[0].Enabled {
			t.Fatalf("unexpected extract[0]: %+v", parsedEx[0])
		}
		if parsedEx[1].Name != "trace" || parsedEx[1].Source != "header" || parsedEx[1].Scope != "collection" || parsedEx[1].Enabled {
			t.Fatalf("unexpected extract[1]: %+v", parsedEx[1])
		}
	})
}

func TestLosslessFormatJSONFilterAndCurl(t *testing.T) {
	// Big integers MUST NOT degrade to float64 scientific notation!
	raw := `{"id":9007199254740993123456789,"u64":18446744073709551615,"nested":{"b":1,"a":"x"}}`
	pretty, err := FormatJSON(raw)
	if err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	if !strings.Contains(pretty, `"id": 9007199254740993123456789`) {
		t.Fatalf("expected lossless big integer preservation, got:\n%s", pretty)
	}
	if !strings.Contains(pretty, `"u64": 18446744073709551615`) {
		t.Fatalf("expected lossless uint64 preservation, got:\n%s", pretty)
	}
	if strings.Contains(strings.ToLower(pretty), "e+") {
		t.Fatalf("scientific notation detected in lossless FormatJSON output:\n%s", pretty)
	}
	if !strings.Contains(pretty, "\n  \"nested\": {") {
		t.Fatalf("expected 2-space indented JSON, got:\n%s", pretty)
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

	curlCmd := BuildCurlCommand(apitesting.Request{
		Method:   "POST",
		URL:      "{{baseUrl}}/items",
		BodyType: "json",
		Body:     `{"name":"demo"}`,
		Params:   []apitesting.Param{{Name: "dry", Value: "1", Type: "query", Enabled: true}},
		Auth:     &apitesting.AuthConfig{Type: "bearer", Token: "{{tok}}"},
	}, map[string]string{
		"baseUrl": "https://api.example.test",
		"tok":     "sec-123",
	}, nil, nil)
	if !strings.Contains(curlCmd, "curl -X POST") ||
		!strings.Contains(curlCmd, "Authorization: Bearer sec-123") ||
		!strings.Contains(curlCmd, "https://api.example.test/items?dry=1") ||
		!strings.Contains(curlCmd, `--data-raw '{"name":"demo"}'`) {
		t.Fatalf("unexpected curl command: %s", curlCmd)
	}
}

func TestWorkbenchRequestEditingAuthAssertionsAndRunner(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Test-Header", r.Header.Get("X-Client"))
			w.Header().Set("X-Auth-Seen", r.Header.Get("Authorization"))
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

	// Update variables & edit request through model mutations.
	wb.setCollectionVars("baseUrl=" + srv.URL)
	wb.setActiveEnvVars("clientName=fancun-test\napiToken=tok-xyz")

	wb.mutateActiveRequest(func(req *apitesting.Request) {
		req.Name = "健康检查"
		req.Method = "GET"
		req.URL = "{{baseUrl}}/ok"
		req.Params = ParseParamsText("q=hello", req.Params)
		req.Headers = ParseHeadersText("X-Client: {{clientName}}", req.Headers)
		req.Auth = &apitesting.AuthConfig{Type: "bearer", Token: "{{apiToken}}"}
		req.Assertions = ParseAssertionsText("status equals 200\njson $.ok equals true", req.Assertions)
	}, true)

	if !wb.dirty {
		t.Fatalf("expected workbench draft to be dirty after edits")
	}
	if !wb.saveCollection() {
		t.Fatalf("expected saveCollection to succeed")
	}
	if wb.dirty {
		t.Fatalf("expected dirty flag to clear after save")
	}

	// Copy cURL command
	wb.copyCurlCommand()
	if !strings.Contains(copied, "Bearer tok-xyz") || !strings.Contains(copied, srv.URL+"/ok?q=hello") {
		t.Fatalf("unexpected copied cURL: %q", copied)
	}

	// Send single request and wait for async completion.
	wb.sendRequest()
	waitUntil(t, 3*time.Second, func() bool {
		wb.mu.Lock()
		defer wb.mu.Unlock()
		return !wb.runningReq && len(wb.responses) > 0
	})

	snap := wb.snapshot()
	if snap.response == nil {
		t.Fatalf("expected response to be populated")
	}
	statusLabel, _ := responseStatusSummary(snap.response, snap.runningReq)
	if !strings.Contains(statusLabel, "200") {
		t.Fatalf("expected 200 status, got %q", statusLabel)
	}
	if !strings.Contains(snap.response.Body, `"hello"`) {
		t.Fatalf("expected response body to contain query echo, got %q", snap.response.Body)
	}
	hdrs := FormatResponseHeaders(snap.response.Headers)
	if !strings.Contains(hdrs, "X-Test-Header: fancun-test") || !strings.Contains(hdrs, "X-Auth-Seen: Bearer tok-xyz") {
		t.Fatalf("expected resolved headers in response headers, got %q", hdrs)
	}
	if snap.response.Passed != 2 || snap.response.Failed != 0 {
		t.Fatalf("expected 2/2 assertions passed, got %+v", snap.response.AssertionResults)
	}

	// Copy response body
	copied = ""
	wb.copyResponseBody()
	if copied == "" || !strings.Contains(copied, `"hello"`) {
		t.Fatalf("expected CopyText to receive response body, got %q", copied)
	}

	// Verify lossless JSON formatting on request body preserves large integers.
	wb.mutateActiveRequest(func(req *apitesting.Request) {
		req.BodyType = "none"
		req.Body = `{"bigId":9007199254740993123456789}`
	}, true)
	wb.formatRequestJSON()
	snapAfterFmt := wb.snapshot()
	var activeReq apitesting.Request
	for _, r := range snapAfterFmt.draft.Requests {
		if r.ID == snapAfterFmt.activeRequest {
			activeReq = r
			break
		}
	}
	if activeReq.BodyType != "json" || !strings.Contains(activeReq.Body, "9007199254740993123456789") || !strings.Contains(activeReq.Body, "\n  \"bigId\":") {
		t.Fatalf("expected lossless formatted json body, got mode=%q body=%q", activeReq.BodyType, activeReq.Body)
	}

	// Duplicate request, verify count increases, then delete duplicate.
	wb.duplicateRequest("")
	if len(wb.snapshot().draft.Requests) != 2 {
		t.Fatalf("expected 2 requests after duplicate")
	}
	wb.deleteRequestByID("")
	if len(wb.snapshot().draft.Requests) != 1 {
		t.Fatalf("expected 1 request after delete")
	}

	// Add a second failing request and run collection batch runner.
	wb.addRequest()
	wb.mutateActiveRequest(func(req *apitesting.Request) {
		req.Name = "错误接口"
		req.URL = "{{baseUrl}}/fail"
	}, true)
	if !wb.saveCollection() {
		t.Fatalf("expected saveCollection after adding request to succeed")
	}

	wb.runCollectionBatch()
	waitUntil(t, 3*time.Second, func() bool {
		wb.mu.Lock()
		defer wb.mu.Unlock()
		return !wb.runningCollection && wb.runnerResult != nil
	})

	runRes := wb.snapshot().runnerResult
	if runRes == nil {
		t.Fatalf("expected runnerResult to be populated")
	}
	if runRes.Total != 2 || runRes.Passed != 1 || runRes.Failed != 1 {
		t.Fatalf("expected 2 total / 1 passed / 1 failed, got %+v", runRes)
	}
	if summary := FormatRunnerSummary(runRes, false); !strings.Contains(summary, "通过 1 / 失败 1 / 共 2") {
		t.Fatalf("unexpected runner summary: %q", summary)
	}

	// Verify NewView contract and idempotent cleanup.
	content, bindWindow, refresh, cleanup := NewView(Deps{API: svc})
	if content == nil || bindWindow == nil || refresh == nil || cleanup == nil {
		t.Fatalf("expected all NewView return values to be non-nil")
	}
	bindWindow(nil)
	refresh()
	cleanup()
	cleanup()
}

func TestWorkbenchSSEStreamingAndHeadlessRender(t *testing.T) {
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

	// 1. Headless render via ui.NewTester & verify zero layout shift when showing floating toast.
	const viewW, viewH = 1120, 760
	tt := ui.NewTester(wb.render, viewW, viewH)

	if !tt.HasText("API 测试") || !tt.HasText("发送") {
		t.Fatalf("expected workbench UI to render sidebar and top bar; got texts: %q", tt.Texts())
	}
	beforeURL, ok := tt.AccessByRole(ui.RoleTextField, "请求地址")
	if !ok {
		t.Fatalf("expected URL text field in accessibility tree")
	}
	if beforeURL.Bounds.W < 200 {
		t.Fatalf("expected URL input to stretch generously, got width=%v (%+v)", beforeURL.Bounds.W, beforeURL.Bounds)
	}
	if beforeURL.Bounds.X+beforeURL.Bounds.W > viewW {
		t.Fatalf("URL bar overflows viewport width: %+v (max %d)", beforeURL.Bounds, viewW)
	}

	// Verify Params tab renders structured table by default and switches to bulk text cleanly.
	if !tt.HasText("参数名 (Key)") || !tt.HasText("+ 添加参数") {
		t.Fatalf("expected Params table header and add button, got texts: %q", tt.Texts())
	}

	// Switch to Headers tab and verify structured table + add row + toggle bulk mode.
	wb.setEditorTab(editorTabHeaders)
	tt.Frame()
	if !tt.HasText("请求头名称 (Key)") || !tt.HasText("+ 添加请求头") {
		t.Fatalf("expected Headers table header and add button, got texts: %q", tt.Texts())
	}
	initialHeaders := len(wb.uiHeaderRows)
	if err := tt.Click("+ 添加请求头"); err != nil {
		t.Fatalf("click + 添加请求头 failed: %v", err)
	}
	tt.Frame()
	if len(wb.uiHeaderRows) != initialHeaders+1 {
		t.Fatalf("expected header rows to grow from %d to %d, got %d", initialHeaders, initialHeaders+1, len(wb.uiHeaderRows))
	}
	wb.setEditorTab(editorTabParams)
	tt.Frame()

	respArea, ok := tt.AccessByRole(ui.RoleTextField, "响应正文")
	if !ok {
		t.Fatalf("expected 响应正文 textarea in accessibility tree")
	}
	if respArea.Bounds.W < 200 || respArea.Bounds.X+respArea.Bounds.W > viewW {
		t.Fatalf("unexpected 响应正文 bounds: %+v", respArea.Bounds)
	}

	beforeToastURL, ok := tt.AccessByRole(ui.RoleTextField, "请求地址")
	if !ok {
		t.Fatalf("expected URL text field before toast")
	}
	wb.notifySuccess("已保存集合")
	tt.Frame()
	if !tt.HasText("已保存集合") {
		t.Fatalf("expected floating toast text to render")
	}
	afterURL, ok := tt.AccessByRole(ui.RoleTextField, "请求地址")
	if !ok {
		t.Fatalf("expected URL text field after toast")
	}
	if beforeToastURL.Bounds != afterURL.Bounds {
		t.Fatalf("floating toast shifted URL bar layout: before=%+v after=%+v", beforeToastURL.Bounds, afterURL.Bounds)
	}

	// 2. Render every request editor tab, quick env panel, and response tab cleanly without panic or overflow.
	wb.uiShowEnvQuickPop = true
	tt.Frame()
	if !tt.HasText("快速编辑环境") {
		t.Fatalf("expected quick env panel to render")
	}
	wb.uiShowEnvQuickPop = false

	for _, tab := range []int{
		editorTabParams,
		editorTabHeaders,
		editorTabBody,
		editorTabAuth,
		editorTabAssertions,
		editorTabEnv,
		editorTabGitIO,
	} {
		wb.setEditorTab(tab)
		tt.Frame()
	}
	for _, rtab := range []int{
		respTabBody,
		respTabHeaders,
		respTabAssertions,
		respTabRunner,
	} {
		wb.setResponseTab(rtab)
		tt.Frame()
	}
	wb.setEditorTab(editorTabParams)
	wb.setResponseTab(respTabBody)
	tt.Frame()

	// Verify responsive layout at a narrower width (960x680) has zero overflow on URL input even with a long URL.
	wb.mutateActiveRequest(func(req *apitesting.Request) {
		req.URL = "{{host}}/ops-mg/api/open/dashboard/stream/data-platform/assets?access_key=E2bUfjvA9YfqXiGYcUqzbnxYpeXgMze2&page=1&size=100"
	}, true)
	tt.SetSize(960, 680)
	tt.Frame()
	narrowURL, ok := tt.AccessByRole(ui.RoleTextField, "请求地址")
	if !ok {
		t.Fatalf("expected URL text field at 960x680")
	}
	if narrowURL.Bounds.X+narrowURL.Bounds.W > 960 {
		t.Fatalf("URL bar overflows 960px viewport: %+v", narrowURL.Bounds)
	}
	sendBtn, ok := tt.AccessByRole(ui.RoleButton, "发送")
	if !ok || sendBtn.Bounds.X+sendBtn.Bounds.W > 960 {
		t.Fatalf("发送 button missing or overflows 960px viewport: ok=%v bounds=%+v", ok, sendBtn.Bounds)
	}
	tt.SetSize(viewW, viewH)
	tt.Frame()

	// 3. Verify SSE endpoint streams chunk-1 BEFORE chunk-2 is released and stream closes.
	wb.mutateActiveRequest(func(req *apitesting.Request) {
		req.URL = srv.URL + "/stream"
	}, true)
	wb.sendRequest()

	waitUntil(t, 3*time.Second, func() bool {
		snap := wb.snapshot()
		return snap.response != nil && strings.Contains(snap.response.Body, "chunk-1")
	})

	snap := wb.snapshot()
	if !snap.runningReq {
		t.Fatalf("expected request to still be running while SSE stream is open")
	}
	statusLabel, _ := responseStatusSummary(snap.response, snap.runningReq)
	if !strings.Contains(statusLabel, "流式接收中") {
		t.Fatalf("expected streaming status badge while SSE is active, got %q", statusLabel)
	}

	// Verify headless UI reflects live SSE event stream strip and chunk-1.
	tt.Frame()
	if !tt.HasText("SSE 实时接收中") || !tt.HasText("chunk-1") {
		t.Fatalf("expected rendered UI to show live SSE event stream and chunk-1, got texts: %q", tt.Texts())
	}

	close(releaseChunk2)
	waitUntil(t, 3*time.Second, func() bool {
		wb.mu.Lock()
		defer wb.mu.Unlock()
		return !wb.runningReq
	})
	finalSnap := wb.snapshot()
	if finalSnap.response == nil || !strings.Contains(finalSnap.response.Body, "chunk-1") || !strings.Contains(finalSnap.response.Body, "chunk-2") {
		t.Fatalf("expected complete SSE output with both chunks, got %+v", finalSnap.response)
	}
	tt.Frame()
	if !tt.HasText("SSE 已结束 · 共 2 条事件") || !tt.HasText("chunk-2") {
		t.Fatalf("expected completed SSE view with 2 events, got texts: %q", tt.Texts())
	}
}

func TestParseSSEEventsAndPingFilter(t *testing.T) {
	raw := "event: message\nid: 1\ndata: {\"ok\":true}\n\nevent: ping\ndata: {\"ts\":\"15:37:36\"}\n\nevent: message\ndata: line1\ndata: line2\n\n"
	events := ParseSSEEvents(raw)
	if len(events) != 3 {
		t.Fatalf("expected 3 parsed SSE events, got %d (%+v)", len(events), events)
	}
	if events[0].Event != "message" || events[0].ID != "1" || events[0].Data != `{"ok":true}` || events[0].Partial {
		t.Fatalf("unexpected event[0]: %+v", events[0])
	}
	if events[1].Event != "ping" || events[1].Seq != 2 {
		t.Fatalf("unexpected event[1]: %+v", events[1])
	}
	if events[2].Data != "line1\nline2" || events[2].Seq != 3 {
		t.Fatalf("unexpected multiline event[2]: %+v", events[2])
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
