package apitestingui

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fancun/internal/apitesting"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func assertNoReactiveLeaks(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if issues := tt.Untracked(); len(issues) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", issues)
	}
	if issues := tt.OwnedWrites(); len(issues) > 0 {
		t.Fatalf("unexpected owned signal writes: %v", issues)
	}
	if issues := tt.StoreWrites(); len(issues) > 0 {
		t.Fatalf("unexpected store signal writes: %v", issues)
	}
	if issues := tt.DisposedMemos(); len(issues) > 0 {
		t.Fatalf("unexpected disposed memos: %v", issues)
	}
}

func waitUntilFrame(t *testing.T, tt *ui.Tester, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if tt != nil {
			tt.Frame()
		}
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("condition not met within %v", timeout)
}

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
	})

	t.Run("variables preserve secret flag and id", func(t *testing.T) {
		existing := []apitesting.Variable{
			{ID: "v-secret", Name: "apiKey", Value: "old", Enabled: true, Secret: true},
		}
		parsed := ParseVariablesText("apiKey=new-secret\n# region=cn\n", existing)
		if len(parsed) != 2 || parsed[0].ID != "v-secret" || !parsed[0].Secret || parsed[0].Value != "new-secret" {
			t.Fatalf("expected preserved secret variable, got %+v", parsed)
		}
	})

	t.Run("assertions and var extracts roundtrip", func(t *testing.T) {
		assertText := "status equals 200\njson $.ok equals true\n# response_time less_than 500\n"
		parsedAsserts := ParseAssertionsText(assertText, nil)
		if len(parsedAsserts) != 3 || parsedAsserts[1].Target != "$.ok" || parsedAsserts[2].Enabled {
			t.Fatalf("unexpected parsed assertions: %+v", parsedAsserts)
		}
		extractText := "token = json:$.data.token [environment]\n# trace = header:X-Trace [collection]\n"
		parsedEx := ParseVarExtractsText(extractText, nil)
		if len(parsedEx) != 2 || parsedEx[0].Name != "token" || parsedEx[1].Scope != "collection" || parsedEx[1].Enabled {
			t.Fatalf("unexpected parsed extracts: %+v", parsedEx)
		}
	})
}

func TestLosslessFormatMinifyJSONFilterAndCurl(t *testing.T) {
	raw := `{"id":9007199254740993123456789,"u64":18446744073709551615,"nested":{"b":1,"a":"x"}}`
	pretty, err := FormatJSON(raw)
	if err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	if !strings.Contains(pretty, `"id": 9007199254740993123456789`) || !strings.Contains(pretty, "\n  \"nested\": {") {
		t.Fatalf("unexpected formatted JSON:\n%s", pretty)
	}
	minified, err := MinifyJSON(pretty)
	if err != nil || strings.Contains(minified, "\n") || !strings.Contains(minified, "9007199254740993123456789") {
		t.Fatalf("unexpected minified JSON: %q err=%v", minified, err)
	}
	if normalizeBodyMode("multipart") != "multipart" {
		t.Fatalf("expected multipart body mode to be supported")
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

func TestParseSSEEventsAndPingFilter(t *testing.T) {
	raw := "event: message\nid: 1\ndata: {\"ok\":true}\n\nevent: ping\ndata: {\"ts\":\"15:37:36\"}\n\nevent: message\ndata: line1\ndata: line2\n\n"
	events := ParseSSEEvents(raw)
	if len(events) != 3 || events[0].ID != "1" || events[1].Event != "ping" || events[2].Data != "line1\nline2" {
		t.Fatalf("unexpected parsed SSE events: %+v", events)
	}
}

func TestWorkbenchHeadless3PaneTreeHistoryMultipartDialogsAndZeroLeaks(t *testing.T) {
	ui.TakeTurn(t)

	// Prepare a tiny valid 2x2 PNG for image preview testing.
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 15, G: 118, B: 110, A: 255})
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Echo-App", r.Header.Get("X-App"))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":    true,
				"token": "extracted-tok-999",
			})
		case "/img":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBuf.Bytes())
		case "/svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24"><circle cx="12" cy="12" r="10"/></svg>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	storeDir := t.TempDir()
	svc := apitesting.NewServiceWithPath(filepath.Join(storeDir, "api_testing.json"), srv.Client())
	// Seed a second collection so we can test unsaved collection switch dialog.
	svc.NewCollection()

	var copied string
	savedRespPath := filepath.Join(storeDir, "saved-img.png")
	pickedUploadFile := filepath.Join(storeDir, "upload.txt")
	_ = os.WriteFile(pickedUploadFile, []byte("hello"), 0o644)

	wb := newWorkbench(Deps{
		API: svc,
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	})
	wb.pickOpenFile = func(opts mygo.OpenDialogOptions) ([]string, error) {
		return []string{pickedUploadFile}, nil
	}
	wb.pickSaveFile = func(opts mygo.SaveDialogOptions) (string, error) {
		return savedRespPath, nil
	}
	defer wb.dispose()

	tt := ui.NewTester(wb.render, 1280, 820)
	t.Cleanup(tt.Close)
	tt.Frame()

	// 1. Verify 3-pane layout renders Sidebar (folder tree), Request Builder, and Response Inspector.
	if !tt.HasText("API 测试") || !tt.HasText("集合请求") || !tt.HasText("历史记录") || !tt.HasText("发送") {
		t.Fatalf("expected 3-pane workbench texts, got: %q", tt.Texts())
	}
	// Default collection has request "GET 示例" in folder "示例".
	if !tt.HasText("示例") || !tt.HasText("GET 示例") {
		t.Fatalf("expected folder tree to display folder and request, got: %q", tt.Texts())
	}

	// 2. Test cURL Import Modal
	if err := tt.Click("导入 cURL"); err != nil {
		t.Fatalf("click 导入 cURL: %v", err)
	}
	tt.Frame()
	if !tt.HasText("从 cURL 导入请求") {
		t.Fatalf("expected cURL import dialog to open, got: %q", tt.Texts())
	}
	wb.curlInputSig.Set(`curl -X POST '` + srv.URL + `/ok' -H 'X-App: curl-app' --data-raw '{"hello":"world"}'`)
	tt.Frame()
	if err := tt.Click("新建请求并导入"); err != nil {
		t.Fatalf("click 新建请求并导入: %v", err)
	}
	tt.Frame()
	if wb.curlDialogOpenSig.Peek() {
		t.Fatalf("expected cURL import dialog to close after import")
	}
	if wb.urlSig.Peek() != srv.URL+"/ok" || wb.methodSig.Peek() != "POST" {
		t.Fatalf("expected imported cURL request active, got method=%q url=%q", wb.methodSig.Peek(), wb.urlSig.Peek())
	}

	// 3. Test Dirty Draft Variable Extraction Preservation!
	// Add a post-response variable extractor AND make an unsaved request edit (dirty=true), then Send.
	wb.mutateActiveRequestUI(func(req *apitesting.Request) {
		req.Name = "Unsaved Dirty Draft Name"
		req.Vars = []apitesting.VarExtract{
			{ID: "ext-tok", Name: "sessionTok", Source: "json", Target: "$.token", Scope: "environment", Enabled: true},
		}
		req.Assertions = []apitesting.Assertion{
			{ID: "ast-200", Kind: "status", Operator: "equals", Expected: "200", Enabled: true},
		}
	}, true)
	wb.reqNameSig.Set("Unsaved Dirty Draft Name")
	wb.sendRequest()
	waitUntilFrame(t, tt, 3*time.Second, func() bool {
		return !wb.runningReqSig.Peek() && wb.activeRespSig.Peek() != nil
	})
	tt.Frame()

	// Unsaved request edit MUST still be preserved AND extracted variable MUST be merged into draft!
	if wb.reqNameSig.Peek() != "Unsaved Dirty Draft Name" || !wb.dirtySig.Peek() {
		t.Fatalf("expected dirty draft edits preserved after variable extraction, name=%q dirty=%v", wb.reqNameSig.Peek(), wb.dirtySig.Peek())
	}
	foundExtracted := false
	for _, vr := range wb.envVarRowsSig.Peek() {
		if vr.Key.Peek() == "sessionTok" && vr.Value.Peek() == "extracted-tok-999" {
			foundExtracted = true
		}
	}
	if !foundExtracted {
		t.Fatalf("expected extracted variable sessionTok=extracted-tok-999 merged into env vars")
	}

	// 4. Test Timing Waterfall, Sent Request, Response Headers, and Assertions tabs.
	for _, rtab := range []int{respTabHeaders, respTabTiming, respTabSent, respTabAssertions, respTabBody} {
		wb.respTabSig.Set(rtab)
		tt.Frame()
		switch rtab {
		case respTabTiming:
			if !tt.HasText("请求耗时瀑布图") || !tt.HasText("总耗时 (Total)") {
				t.Fatalf("expected Timing Waterfall UI, got: %q", tt.Texts())
			}
		case respTabSent:
			if !tt.HasText("实际发送请求头") || !tt.HasText(srv.URL+"/ok") {
				t.Fatalf("expected Sent Request tab UI, got: %q", tt.Texts())
			}
		case respTabAssertions:
			if !tt.HasText("断言结果 (1/1 通过)") || !tt.HasText("sessionTok") {
				t.Fatalf("expected Assertions & Extracted Vars tab UI, got: %q", tt.Texts())
			}
		}
	}

	// 5. Test Undoable Format & Minify on Request Body editor.
	wb.editorTabSig.Set(editorTabBody)
	tt.Frame()
	wb.formatRequestJSONUI()
	tt.Frame()
	if !strings.Contains(wb.reqBodyBuf.String(), "\n  \"hello\": \"world\"") {
		t.Fatalf("expected formatted JSON in reqBodyBuf, got %q", wb.reqBodyBuf.String())
	}
	if !wb.reqBodyBuf.CanUndo() {
		t.Fatalf("expected FormatJSON edit to be undoable via Buffer.Undo")
	}
	wb.reqBodyBuf.Undo()
	if strings.Contains(wb.reqBodyBuf.String(), "\n  ") {
		t.Fatalf("expected Undo to restore compact JSON, got %q", wb.reqBodyBuf.String())
	}
	wb.minifyRequestJSONUI()
	tt.Frame()

	// 6. Test Multipart & FormFields UI (including file picker!).
	wb.bodyModeSig.Set("multipart")
	wb.mutateActiveRequestUI(func(req *apitesting.Request) { req.BodyType = "multipart" }, false)
	wb.addFormFieldRowUI("file")
	tt.Frame()
	if !tt.HasText("多部分表单") || !tt.HasText("选择文件") {
		t.Fatalf("expected multipart editor with file picker button, got: %q", tt.Texts())
	}
	wb.pickMultipartFile(wb.formFieldsRowsSig.Peek()[0])
	waitUntilFrame(t, tt, 2*time.Second, func() bool {
		return wb.formFieldsRowsSig.Peek()[0].Value.Peek() == pickedUploadFile
	})

	// 7. Test Request Settings tab, Auth tab, Variables tab, Sync tab, and Collection Settings modal.
	for _, etab := range []int{editorTabParams, editorTabHeaders, editorTabAuth, editorTabAssertions, editorTabEnv, editorTabSettings, editorTabGitIO} {
		wb.editorTabSig.Set(etab)
		tt.Frame()
	}
	wb.editorTabSig.Set(editorTabSettings)
	tt.Frame()
	if !tt.HasText("请求执行设置") || !tt.HasText("自动跟随 HTTP 重定向") || !tt.HasText("跳过 TLS/HTTPS 证书校验") {
		t.Fatalf("expected Request Settings controls, got: %q", tt.Texts())
	}

	// Open Collection Settings dialog (Collection Auth & Headers)
	wb.colSettingsOpenSig.Set(true)
	tt.Frame()
	if !tt.HasText("集合配置（默认认证与公共请求头）") {
		t.Fatalf("expected Collection Settings modal, got: %q", tt.Texts())
	}
	wb.addCollectionHeaderRowUI()
	wb.colAuthTypeSig.Set("bearer")
	wb.colAuthTokenSig.Set("{{sessionTok}}")
	wb.commitCollectionSettingsUI()
	wb.colSettingsOpenSig.Set(false)
	tt.Frame()

	// 8. Test Unsaved Changes Dialog when switching collections (Cancel, then Discard).
	cols := wb.collectionsSig.Peek()
	var otherColID string
	for _, col := range cols {
		if col.ID != wb.activeCollectionSig.Peek() {
			otherColID = col.ID
			break
		}
	}
	if otherColID == "" {
		t.Fatalf("expected at least 2 collections")
	}
	wb.requestSwitchCollectionUI(otherColID)
	tt.Frame()
	if !wb.unsavedDialogOpenSig.Peek() || !tt.HasText("存在未保存的修改") || !tt.HasText("保存并切换") || !tt.HasText("放弃修改") {
		t.Fatalf("expected unsaved changes dialog when switching dirty collection, got: %q", tt.Texts())
	}
	// Cancel keeps current collection.
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if wb.unsavedDialogOpenSig.Peek() || wb.activeCollectionSig.Peek() == otherColID {
		t.Fatalf("expected Cancel to stay on current collection")
	}
	// Trigger again and click 保存并切换.
	wb.requestSwitchCollectionUI(otherColID)
	tt.Frame()
	if err := tt.Click("保存并切换"); err != nil {
		t.Fatalf("click 保存并切换: %v", err)
	}
	tt.Frame()
	if wb.activeCollectionSig.Peek() != otherColID || wb.dirtySig.Peek() {
		t.Fatalf("expected collection switch to complete and dirty cleared, active=%q dirty=%v", wb.activeCollectionSig.Peek(), wb.dirtySig.Peek())
	}

	// 9. Test History Tab (SQLite history populated from earlier run!).
	wb.sidebarTabSig.Set(sidebarTabHistory)
	tt.Frame()
	if len(wb.historySig.Peek()) == 0 || !tt.HasText("Unsaved Dirty Draft Name") {
		t.Fatalf("expected History tab to show recorded SQLite request history, got len=%d texts=%q", len(wb.historySig.Peek()), tt.Texts())
	}

	// 10. Test Native Image Preview (PNG + SVG) & Save Response button!
	wb.sidebarTabSig.Set(sidebarTabCollections)
	wb.mutateActiveRequestUI(func(req *apitesting.Request) {
		req.Method = http.MethodGet
		req.URL = srv.URL + "/img"
		req.BodyType = "none"
	}, false)
	wb.sendRequest()
	waitUntilFrame(t, tt, 3*time.Second, func() bool {
		return !wb.runningReqSig.Peek() && wb.activeRespSig.Peek() != nil && wb.respImageSig.Peek() != nil
	})
	tt.Frame()
	if !tt.HasText("图片预览") || !tt.HasText("保存图片") {
		t.Fatalf("expected image preview UI for PNG response, got: %q", tt.Texts())
	}
	wb.saveResponseToFile()
	waitUntilFrame(t, tt, 2*time.Second, func() bool {
		_, err := os.Stat(savedRespPath)
		return err == nil
	})

	// Test SVG preview + XML inspectability
	wb.mutateActiveRequestUI(func(req *apitesting.Request) {
		req.URL = srv.URL + "/svg"
	}, false)
	wb.sendRequest()
	waitUntilFrame(t, tt, 3*time.Second, func() bool {
		res := wb.activeRespSig.Peek()
		return !wb.runningReqSig.Peek() && res != nil && isSVGResponse(res)
	})
	tt.Frame()
	if !tt.HasText("image/svg+xml") || wb.respImageSig.Peek() == nil {
		t.Fatalf("expected SVG response preview & parsed SVG image source")
	}

	// Copy cURL sanity check
	wb.copyCurlCommand()
	if !strings.Contains(copied, srv.URL+"/svg") {
		t.Fatalf("expected copied cURL to contain /svg, got %q", copied)
	}

	assertNoReactiveLeaks(t, tt)
}

func TestWorkbenchIncrementalSSEListAndBatchRunnerCancel(t *testing.T) {
	ui.TakeTurn(t)

	releaseChunk2 := make(chan struct{})
	slowStarted := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			flusher, ok := w.(http.Flusher)
			if !ok {
				http.Error(w, "no flusher", 500)
				return
			}
			_, _ = w.Write([]byte("event: message\nid: 1\ndata: {\"step\":\"chunk-1\"}\n\n"))
			flusher.Flush()
			select {
			case <-releaseChunk2:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte("event: message\nid: 2\ndata: {\"step\":\"chunk-2\"}\n\n"))
			flusher.Flush()
		case "/fast":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/slow":
			select {
			case <-slowStarted:
			default:
				close(slowStarted)
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(4 * time.Second):
			}
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	svc := apitesting.NewServiceWithPath(filepath.Join(t.TempDir(), "api_sse_batch.json"), srv.Client())
	wb := newWorkbench(Deps{API: svc})
	defer wb.dispose()

	tt := ui.NewTester(wb.render, 1180, 760)
	t.Cleanup(tt.Close)
	tt.Frame()

	// 1. Incremental SSE streaming via OnSSEEvent push callback (zero polling!)
	wb.mutateActiveRequestUI(func(req *apitesting.Request) {
		req.Name = "SSE Stream"
		req.URL = srv.URL + "/stream"
	}, true)
	wb.sendRequest()

	waitUntilFrame(t, tt, 3*time.Second, func() bool {
		return len(wb.sseEventsSig.Peek()) == 1
	})
	tt.Frame()
	if !wb.runningReqSig.Peek() {
		t.Fatalf("expected SSE request to remain active before chunk-2 release")
	}
	if !tt.HasText("SSE 实时接收中 · 已收 1 条事件") || !tt.HasText("chunk-1") {
		t.Fatalf("expected incremental SSE card #1 in virtualized ui.List, got texts: %q", tt.Texts())
	}

	close(releaseChunk2)
	waitUntilFrame(t, tt, 3*time.Second, func() bool {
		return !wb.runningReqSig.Peek() && len(wb.sseEventsSig.Peek()) == 2
	})
	tt.Frame()
	if !tt.HasText("SSE 已结束 · 共 2 条事件") || !tt.HasText("chunk-2") {
		t.Fatalf("expected completed SSE view with 2 incremental events, got texts: %q", tt.Texts())
	}

	// 2. Batch Collection Runner with Cancel button!
	svc.UpsertCollection(apitesting.Collection{
		ID:           "col-batch-cancel",
		Name:         "BatchCancel",
		Environments: []apitesting.Environment{{ID: "env-1", Name: "dev"}},
		Requests: []apitesting.Request{
			{ID: "b1", Name: "Step 1 Fast", Method: http.MethodGet, URL: srv.URL + "/fast"},
			{ID: "b2", Name: "Step 2 Slow", Method: http.MethodGet, URL: srv.URL + "/slow"},
			{ID: "b3", Name: "Step 3 Never", Method: http.MethodGet, URL: srv.URL + "/fast"},
		},
	})
	wb.applyServiceStatusUI(svc.Status(), "col-batch-cancel", "b1", "env-1")
	tt.Frame()

	wb.runCollectionBatch()
	waitUntilFrame(t, tt, 3*time.Second, func() bool {
		select {
		case <-slowStarted:
			return wb.runningCollectionSig.Peek()
		default:
			return false
		}
	})
	tt.Frame()

	if !tt.HasText("取消批量运行") {
		t.Fatalf("expected Cancel button while batch runner is active, got texts: %q", tt.Texts())
	}
	if err := tt.Click("取消批量运行"); err != nil {
		t.Fatalf("click 取消批量运行: %v", err)
	}
	waitUntilFrame(t, tt, 3*time.Second, func() bool {
		return !wb.runningCollectionSig.Peek() && wb.runnerResultSig.Peek() != nil
	})
	tt.Frame()

	res := wb.runnerResultSig.Peek()
	if res == nil || len(res.Items) >= 3 || !strings.Contains(res.Message, "取消") {
		t.Fatalf("expected canceled batch runner result with <3 items, got %#v", res)
	}

	assertNoReactiveLeaks(t, tt)
}

func TestNewViewContractAndCleanup(t *testing.T) {
	ui.TakeTurn(t)
	svc := apitesting.NewServiceWithPath(filepath.Join(t.TempDir(), "contract.json"), nil)
	content, bindWindow, refresh, cleanup := NewView(Deps{
		API:      svc,
		CopyText: func(string) bool { return true },
	})
	if content == nil || bindWindow == nil || refresh == nil || cleanup == nil {
		t.Fatalf("expected all NewView return values non-nil")
	}
	bindWindow(nil)
	refresh()
	cleanup()
	cleanup()
}
