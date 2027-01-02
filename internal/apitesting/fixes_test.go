package apitesting

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMultipartOverwritesStaleContentTypeHeader(t *testing.T) {
	var seenCT string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCT = r.Header.Get("Content-Type")
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "parse multipart failed: "+err.Error(), http.StatusBadRequest)
			return
		}
		f, hdr, err := r.FormFile("doc")
		if err != nil {
			http.Error(w, "missing file: "+err.Error(), http.StatusBadRequest)
			return
		}
		defer f.Close()
		raw, _ := io.ReadAll(f)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"title":    r.FormValue("title"),
			"filename": hdr.Filename,
			"content":  string(raw),
		})
	}))
	defer server.Close()

	uploadFile := filepath.Join(t.TempDir(), "hello.txt")
	if err := os.WriteFile(uploadFile, []byte("boundary-ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := NewServiceWithPath(filepath.Join(t.TempDir(), "api_testing.json"), server.Client())
	res := svc.Run(RunRequest{
		Request: Request{
			ID:       "req-mp-ct",
			Name:     "Multipart with stale CT",
			Method:   http.MethodPost,
			URL:      server.URL + "/upload",
			BodyType: "multipart",
			Headers: []Header{
				{ID: "h1", Name: "content-type", Value: "application/json", Enabled: true},
			},
			FormFields: []FormField{
				{ID: "f1", Name: "title", Value: "report", Type: "text", Enabled: true},
				{ID: "f2", Name: "doc", Value: uploadFile, Type: "file", Enabled: true},
			},
		},
		CollectionHeaders: []Header{
			{ID: "ch1", Name: "Content-Type", Value: "multipart/form-data", Enabled: true},
		},
	})
	if !res.OK || res.StatusCode != http.StatusOK {
		t.Fatalf("expected multipart upload to succeed despite stale Content-Type, got %#v", res)
	}
	if !strings.HasPrefix(seenCT, "multipart/form-data; boundary=") {
		t.Fatalf("expected server to receive generated multipart boundary, got %q", seenCT)
	}
	if !strings.Contains(res.Body, `"content":"boundary-ok"`) || !strings.Contains(res.Body, `"filename":"hello.txt"`) {
		t.Fatalf("unexpected multipart response body: %s", res.Body)
	}
	foundSentCT := ""
	for _, h := range res.SentHeaders {
		if strings.EqualFold(h.Name, "Content-Type") {
			foundSentCT = h.Value
		}
	}
	if !strings.HasPrefix(foundSentCT, "multipart/form-data; boundary=") {
		t.Fatalf("expected SentHeaders to record boundary Content-Type, got %q", foundSentCT)
	}
}

func TestTimingRecorderConcurrentRace(t *testing.T) {
	ctx, rec := newTimingContext(context.Background())
	trace := httptrace.ContextClientTrace(ctx)
	if trace == nil {
		t.Fatal("expected httptrace.ClientTrace in context")
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				trace.DNSStart(httptrace.DNSStartInfo{Host: "example.com"})
				trace.DNSDone(httptrace.DNSDoneInfo{})
				trace.ConnectStart("tcp", "127.0.0.1:80")
				trace.ConnectDone("tcp", "127.0.0.1:80", nil)
				trace.TLSHandshakeStart()
				trace.TLSHandshakeDone(tls.ConnectionState{}, nil)
				trace.GotFirstResponseByte()
				tm := rec.finish(time.Now())
				if tm == nil || tm.TotalMs < 0 {
					t.Errorf("invalid timing: %#v", tm)
				}
			}
		}()
	}
	wg.Wait()
}

func TestInsecureSkipVerifyTransportCachedAndReused(t *testing.T) {
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("tls-reused"))
	}))
	defer tlsServer.Close()

	svc := NewServiceWithPath(filepath.Join(t.TempDir(), "api_testing.json"), nil)
	settings := &RequestSettings{InsecureSkipVerify: true}
	c1 := svc.httpClientWithSettings(settings)
	c2 := svc.httpClientWithSettings(settings)
	if c1.Transport == nil || c1.Transport != c2.Transport {
		t.Fatalf("expected cached insecure transport pointer to be reused, got %p vs %p", c1.Transport, c2.Transport)
	}
	tr, ok := c1.Transport.(*http.Transport)
	if !ok || tr.TLSClientConfig == nil || !tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatalf("expected *http.Transport with InsecureSkipVerify=true, got %#v", c1.Transport)
	}

	res := svc.Run(RunRequest{
		Request: Request{
			ID:       "r-tls-reuse",
			Name:     "TLS",
			Method:   http.MethodGet,
			URL:      tlsServer.URL,
			Settings: settings,
		},
	})
	if !res.OK || res.Body != "tls-reused" {
		t.Fatalf("expected TLS request to succeed, got %#v", res)
	}
}

func TestNestedDynamicVariablesMultiPassAndCycleBound(t *testing.T) {
	vars := map[string]string{
		"traceId":  "fancun-{{$timestamp}}",
		"host":     "https://api.example.test",
		"apiRoot":  "{{host}}/v2",
		"endpoint": "{{apiRoot}}/users",
		"cycleA":   "{{cycleB}}",
		"cycleB":   "{{cycleA}}",
		"self":     "{{self}}",
	}

	gotTrace, missing := applyVariables("{{traceId}}", vars)
	if len(missing) != 0 || strings.Contains(gotTrace, "{{") || !strings.HasPrefix(gotTrace, "fancun-") {
		t.Fatalf("expected nested dynamic timestamp to resolve, got %q missing=%v", gotTrace, missing)
	}

	gotChain, missing := applyVariables("{{endpoint}}/profile", vars)
	if len(missing) != 0 || gotChain != "https://api.example.test/v2/users/profile" {
		t.Fatalf("expected chained variables to resolve, got %q missing=%v", gotChain, missing)
	}

	// Self-referential and cyclic variables must terminate cleanly without hanging.
	gotCycle, _ := applyVariables("{{cycleA}}-{{self}}", vars)
	if gotCycle == "" {
		t.Fatalf("expected cyclic variable resolution to terminate cleanly")
	}
}

func TestPathParamReplacementSegmentBoundaries(t *testing.T) {
	raw := "http://localhost:8080/users/:id/:id_2/{id}/{id_2}?ref=:id#sec:id"
	params := []Param{
		{ID: "p1", Name: "id", Value: "a/b", Type: "path", Enabled: true},
		{ID: "p2", Name: "8080", Value: "9999", Type: "path", Enabled: true},
		{ID: "p3", Name: "q", Value: "ok", Type: "query", Enabled: true},
	}
	got, missing := resolveRequestURL(raw, params, nil)
	if len(missing) != 0 {
		t.Fatalf("unexpected missing vars: %v", missing)
	}
	if !strings.HasPrefix(got, "http://localhost:8080/users/a%2Fb/:id_2/a%2Fb/%7Bid_2%7D") &&
		!strings.HasPrefix(got, "http://localhost:8080/users/a%2Fb/:id_2/a%2Fb/{id_2}") {
		t.Fatalf("path param replacement corrupted host/port or sibling segment: %s", got)
	}
	if !strings.Contains(got, "ref=%3Aid") && !strings.Contains(got, "ref=:id") {
		t.Fatalf("query string :id was corrupted: %s", got)
	}
	if !strings.HasSuffix(got, "#sec:id") {
		t.Fatalf("fragment :id was corrupted: %s", got)
	}
}

func TestGitSyncPreservesCollectionAuthHeadersRedactsSecretsAndTimesOut(t *testing.T) {
	original := Collection{
		ID:   "col-auth-git",
		Name: "AuthGit",
		Auth: &AuthConfig{Type: "bearer", Token: "literal-col-secret"},
		Headers: []Header{
			{ID: "ch1", Name: "X-Org", Value: "fancun", Enabled: true},
		},
		Environments: []Environment{{ID: "env-1", Name: "dev"}},
		Requests: []Request{
			{
				ID:     "r1",
				Name:   "BasicReq",
				Method: http.MethodGet,
				URL:    "https://api.test/basic",
				Auth:   &AuthConfig{Type: "basic", Username: "alice", Password: "literal-password"},
			},
			{
				ID:     "r2",
				Name:   "KeyReq",
				Method: http.MethodGet,
				URL:    "https://api.test/key",
				Auth:   &AuthConfig{Type: "apikey", Key: "X-API-Key", Value: "literal-apikey", In: "header"},
			},
			{
				ID:     "r3",
				Name:   "TemplateReq",
				Method: http.MethodGet,
				URL:    "https://api.test/tpl",
				Auth:   &AuthConfig{Type: "bearer", Token: "{{apiToken}}"},
			},
		},
	}

	payload := gitFileCollection(original)
	if payload.Auth == nil || payload.Auth.Type != "bearer" || payload.Auth.Token != "" {
		t.Fatalf("expected Collection.Auth type preserved and literal token redacted, got %#v", payload.Auth)
	}
	if len(payload.Headers) != 1 || payload.Headers[0].Name != "X-Org" || payload.Headers[0].Value != "fancun" {
		t.Fatalf("expected Collection.Headers preserved in git payload, got %#v", payload.Headers)
	}
	if payload.Requests[0].Auth.Password != "" || payload.Requests[0].Auth.Username != "alice" {
		t.Fatalf("expected Basic password redacted and username kept, got %#v", payload.Requests[0].Auth)
	}
	if payload.Requests[1].Auth.Value != "" || payload.Requests[1].Auth.Key != "X-API-Key" {
		t.Fatalf("expected API key value redacted and key name kept, got %#v", payload.Requests[1].Auth)
	}
	if payload.Requests[2].Auth.Token != "{{apiToken}}" {
		t.Fatalf("expected pure template reference {{apiToken}} preserved, got %#v", payload.Requests[2].Auth)
	}
	// Original must not be mutated.
	if original.Auth.Token != "literal-col-secret" || original.Requests[0].Auth.Password != "literal-password" || original.Requests[1].Auth.Value != "literal-apikey" {
		t.Fatal("gitFileCollection mutated original collection/request auth secrets")
	}

	// Verify round-trip save & load via git collection file preserves Collection.Auth and Collection.Headers.
	if _, err := exec.LookPath("git"); err == nil {
		dir := t.TempDir()
		svc := NewServiceWithPath(filepath.Join(dir, "api_testing.json"), nil)
		col := original
		col.Auth = &AuthConfig{Type: "bearer", Token: "{{colToken}}"}
		svc.UpsertCollection(col)
		repoPath := filepath.Join(dir, "repo")
		st := svc.ConfigureGit(col.ID, repoPath, "")
		if !st.OK {
			t.Fatalf("ConfigureGit failed: %#v", st)
		}
		if err := svc.loadCollectionFromGit(col.ID); err != nil {
			t.Fatalf("loadCollectionFromGit failed: %v", err)
		}
		reloaded := svc.Status()
		var got *Collection
		for i := range reloaded.Collections {
			if reloaded.Collections[i].ID == col.ID {
				got = &reloaded.Collections[i]
				break
			}
		}
		if got == nil || got.Auth == nil || got.Auth.Type != "bearer" || got.Auth.Token != "{{colToken}}" {
			t.Fatalf("expected Collection.Auth restored from git file, got %#v", got)
		}
		if len(got.Headers) != 1 || got.Headers[0].Name != "X-Org" {
			t.Fatalf("expected Collection.Headers restored from git file, got %#v", got.Headers)
		}

		// Verify runGitWithTimeout aborts promptly on a hung git process.
		_, timeoutErr := runGitWithTimeout(repoPath, 80*time.Millisecond, "-c", "alias.hang=!sleep 5", "hang")
		if timeoutErr == nil || !strings.Contains(timeoutErr.Error(), "超时") {
			t.Fatalf("expected git timeout error, got %v", timeoutErr)
		}
	}
}

func TestSSE4MBCapHeaderTimeoutAndIncrementalOnSSEEvent(t *testing.T) {
	t.Run("200KB SSE payload is not truncated and emits incremental events", func(t *testing.T) {
		chunk := strings.Repeat("a", 20*1024)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			for i := 1; i <= 10; i++ {
				_, _ = fmt.Fprintf(w, "event: chunk\nid: %d\ndata: %s\n\n", i, chunk)
				if flusher != nil {
					flusher.Flush()
				}
			}
		}))
		defer srv.Close()

		svc := NewServiceWithPath(filepath.Join(t.TempDir(), "api_testing.json"), srv.Client())
		var mu sync.Mutex
		var events []SSEEvent
		res := svc.Run(RunRequest{
			Request: Request{ID: "sse-200k", Name: "SSE", Method: http.MethodGet, URL: srv.URL + "/stream"},
			OnSSEEvent: func(ev SSEEvent) {
				mu.Lock()
				events = append(events, ev)
				mu.Unlock()
			},
		})
		if !res.OK || !res.Streaming || res.BodyTruncated {
			t.Fatalf("expected 200KB SSE to succeed without truncation, got ok=%v streaming=%v trunc=%v size=%d", res.OK, res.Streaming, res.BodyTruncated, res.BodySize)
		}
		if res.BodySize < 200*1024 {
			t.Fatalf("expected >200KB body, got %d", res.BodySize)
		}
		mu.Lock()
		gotEvents := len(events)
		mu.Unlock()
		if gotEvents != 10 {
			t.Fatalf("expected 10 incremental SSE events, got %d", gotEvents)
		}
	})

	t.Run("SSE over 4MB caps body while continuing to emit events", func(t *testing.T) {
		bigLine := strings.Repeat("b", 512*1024)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			for i := 1; i <= 10; i++ { // ~5MB > 4MB
				_, _ = fmt.Fprintf(w, "event: big\ndata: %s\n\n", bigLine)
			}
		}))
		defer srv.Close()

		svc := NewServiceWithPath(filepath.Join(t.TempDir(), "api_testing.json"), srv.Client())
		evCount := 0
		res := svc.Run(RunRequest{
			Request: Request{ID: "sse-5m", Name: "SSE5M", Method: http.MethodGet, URL: srv.URL + "/stream"},
			OnSSEEvent: func(ev SSEEvent) {
				evCount++
			},
		})
		if !res.OK || !res.BodyTruncated || res.BodySize != maxEventStreamBodyBytes {
			t.Fatalf("expected 4MB cap with BodyTruncated=true, got ok=%v trunc=%v size=%d", res.OK, res.BodyTruncated, res.BodySize)
		}
		if evCount != 10 {
			t.Fatalf("expected all 10 SSE events emitted even after raw buffer cap, got %d", evCount)
		}
	})

	t.Run("header timeout aborts hung SSE server, but disarms once headers arrive", func(t *testing.T) {
		hungRelease := make(chan struct{})
		defer close(hungRelease)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/stream/hung" {
				select {
				case <-r.Context().Done():
				case <-hungRelease:
				}
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			_, _ = fmt.Fprint(w, "data: first\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(1250 * time.Millisecond)
			_, _ = fmt.Fprint(w, "data: after-timeout\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		}))
		defer srv.Close()

		svc := NewServiceWithPath(filepath.Join(t.TempDir(), "api_testing.json"), srv.Client())

		hungRes := svc.Run(RunRequest{
			TimeoutSeconds: 1,
			Stream:         true,
			Request: Request{
				ID:      "sse-hung",
				Name:    "HungSSE",
				Method:  http.MethodGet,
				URL:     srv.URL + "/stream/hung",
				Headers: []Header{{ID: "h1", Name: "Accept", Value: "text/event-stream", Enabled: true}},
			},
		})
		if hungRes.OK || !strings.Contains(hungRes.Message, "超时") {
			t.Fatalf("expected hung SSE server to hit header timeout, got %#v", hungRes)
		}

		liveEvents := make([]string, 0, 2)
		liveRes := svc.Run(RunRequest{
			TimeoutSeconds: 1,
			Request: Request{
				ID:     "sse-live",
				Name:   "LiveSSE",
				Method: http.MethodGet,
				URL:    srv.URL + "/stream/live",
			},
			OnSSEEvent: func(ev SSEEvent) {
				liveEvents = append(liveEvents, ev.Data)
			},
		})
		if !liveRes.OK || !liveRes.Streaming || len(liveEvents) != 2 || liveEvents[1] != "after-timeout" {
			t.Fatalf("expected SSE stream to stay open past header timeout once headers arrived, got res=%#v events=%v", liveRes, liveEvents)
		}
	})
}

func TestAssertionsMissingPathSemanticNotEqualsAndBracketedJSONPath(t *testing.T) {
	res := RunResult{
		StatusCode: 200,
		Headers:    []Header{{Name: "Content-Type", Value: "application/json"}},
		Body:       `{"obj":{"a":1,"b":2},"a.b":{"items":[{"c.d":"found"}]},"quote'k":"ok"}`,
	}

	assertions := []Assertion{
		// Missing JSON path MUST fail not_equals and not_contains
		{ID: "a1", Kind: "json", Target: "$.missing.path", Operator: "not_equals", Expected: "foo", Enabled: true},
		{ID: "a2", Kind: "json", Target: "$.missing.path", Operator: "not_contains", Expected: "foo", Enabled: true},
		// Missing header MUST fail not_equals and not_contains
		{ID: "a3", Kind: "header", Target: "X-Missing", Operator: "not_equals", Expected: "foo", Enabled: true},
		// Semantic JSON equality on not_equals MUST fail when objects are semantically equal
		{ID: "a4", Kind: "json", Target: "$.obj", Operator: "not_equals", Expected: `{"b": 2, "a": 1}`, Enabled: true},
		{ID: "a5", Kind: "json", Target: "$.obj", Operator: "equals", Expected: `{"b": 2, "a": 1}`, Enabled: true},
		// Bracketed JSONPath keys containing dots & quotes
		{ID: "a6", Kind: "json", Target: `$["a.b"].items[0]["c.d"]`, Operator: "equals", Expected: "found", Enabled: true},
		{ID: "a7", Kind: "json", Target: `$['a.b'].items[0]['c.d']`, Operator: "equals", Expected: "found", Enabled: true},
		{ID: "a8", Kind: "json", Target: `$["quote'k"]`, Operator: "equals", Expected: "ok", Enabled: true},
	}

	results := evaluateAssertions(assertions, res)
	if len(results) != len(assertions) {
		t.Fatalf("expected %d results, got %d", len(assertions), len(results))
	}
	wantPass := []bool{false, false, false, false, true, true, true, true}
	for i, want := range wantPass {
		if results[i].Passed != want {
			t.Fatalf("assertion[%d] (%s %s %s): got passed=%v (%s), want %v", i, results[i].Kind, results[i].Target, results[i].Operator, results[i].Passed, results[i].Message, want)
		}
	}
}

func TestResponseMIMEClassification(t *testing.T) {
	cases := []struct {
		mime        string
		body        string
		inspectable bool
	}{
		{"application/javascript; charset=utf-8", "console.log(1);", true},
		{"text/javascript", "export default 1;", true},
		{"application/yaml", "name: fancun\n", true},
		{"text/yaml", "version: 1\n", true},
		{"application/x-yaml", "items:\n  - a\n", true},
		{"application/x-www-form-urlencoded", "a=1&b=2", true},
		{"image/svg+xml", `<svg xmlns="http://www.w3.org/2000/svg"><circle r="5"/></svg>`, true},
		{"application/octet-stream", "\x00\x01\x02\x03", false},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		idx := r.URL.Query().Get("mime")
		for _, tc := range cases {
			if tc.mime == idx {
				w.Header().Set("Content-Type", tc.mime)
				_, _ = w.Write([]byte(tc.body))
				return
			}
		}
	}))
	defer srv.Close()

	svc := NewServiceWithPath(filepath.Join(t.TempDir(), "api_testing.json"), srv.Client())
	for _, tc := range cases {
		res := svc.Run(RunRequest{
			Request: Request{
				ID:     "mime-" + tc.mime,
				Name:   tc.mime,
				Method: http.MethodGet,
				URL:    srv.URL,
				Params: []Param{{ID: "p1", Name: "mime", Value: tc.mime, Type: "query", Enabled: true}},
			},
		})
		if !res.OK {
			t.Fatalf("mime %s run failed: %#v", tc.mime, res)
		}
		if tc.inspectable {
			if res.Body != tc.body {
				t.Fatalf("mime %s expected inspectable text %q, got %q", tc.mime, tc.body, res.Body)
			}
			if res.BodyBase64 != "" {
				t.Fatalf("mime %s should not be treated as binary, got BodyBase64=%q", tc.mime, res.BodyBase64)
			}
		} else {
			if res.BodyBase64 == "" || !strings.Contains(res.Body, "binary response") {
				t.Fatalf("mime %s expected binary classification + BodyBase64, got body=%q b64=%q", tc.mime, res.Body, res.BodyBase64)
			}
		}
	}
}

func TestSQLiteRequestHistoryCRUDAndPersistence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"path":"` + r.URL.Path + `"}`))
	}))
	defer srv.Close()

	storePath := filepath.Join(t.TempDir(), "api_testing.json")
	svc := NewServiceWithPath(storePath, srv.Client())

	r1 := svc.Run(RunRequest{CollectionID: "col-1", Request: Request{ID: "req-1", Name: "First", Method: http.MethodGet, URL: srv.URL + "/one"}})
	time.Sleep(5 * time.Millisecond)
	r2 := svc.Run(RunRequest{CollectionID: "col-1", Request: Request{ID: "req-2", Name: "Second", Method: http.MethodPost, URL: srv.URL + "/two"}})
	if !r1.OK || !r2.OK {
		t.Fatalf("expected both runs ok")
	}

	items := svc.ListHistory(10)
	if len(items) != 2 {
		t.Fatalf("expected 2 history entries, got %d", len(items))
	}
	if items[0].RequestName != "Second" || items[1].RequestName != "First" {
		t.Fatalf("expected newest-first history ordering, got %+v", items)
	}

	fetched, ok := svc.GetHistory(items[0].ID)
	if !ok || fetched.Result.Body != `{"path":"/two"}` || fetched.Method != http.MethodPost {
		t.Fatalf("unexpected GetHistory result: ok=%v entry=%#v", ok, fetched)
	}

	// Reload service from SQLite and verify history persists.
	reloaded := NewServiceWithPath(storePath, srv.Client())
	persisted := reloaded.ListHistory(10)
	if len(persisted) != 2 {
		t.Fatalf("expected 2 persisted history entries after reload, got %d", len(persisted))
	}

	// Delete one entry.
	if err := reloaded.DeleteHistory(persisted[0].ID); err != nil {
		t.Fatalf("DeleteHistory failed: %v", err)
	}
	if got := reloaded.ListHistory(10); len(got) != 1 || got[0].RequestName != "First" {
		t.Fatalf("unexpected history after delete: %#v", got)
	}

	// Clear all history.
	if err := reloaded.ClearHistory(); err != nil {
		t.Fatalf("ClearHistory failed: %v", err)
	}
	if got := reloaded.ListHistory(10); len(got) != 0 {
		t.Fatalf("expected empty history after ClearHistory, got %d", len(got))
	}
}

func TestParseAndBuildCurlCommand(t *testing.T) {
	t.Run("multiline curl with headers, basic auth, settings, and JSON", func(t *testing.T) {
		raw := `curl -X PATCH \
  -k -L --max-time 15 \
  -u 'alice:p@ss' \
  -H 'Accept: application/json' \
  -H "X-Custom: it's ok" \
  --data-raw '{"name":"fancun"}' \
  'https://api.example.test/v1/items/1'`
		req, err := ParseCurlCommand(raw)
		if err != nil {
			t.Fatalf("ParseCurlCommand failed: %v", err)
		}
		if req.Method != http.MethodPatch || req.URL != "https://api.example.test/v1/items/1" {
			t.Fatalf("unexpected method/url: %#v", req)
		}
		if req.Auth == nil || req.Auth.Type != "basic" || req.Auth.Username != "alice" || req.Auth.Password != "p@ss" {
			t.Fatalf("unexpected basic auth: %#v", req.Auth)
		}
		if req.Settings == nil || !req.Settings.InsecureSkipVerify || req.Settings.FollowRedirects == nil || !*req.Settings.FollowRedirects || req.Settings.TimeoutSeconds != 15 {
			t.Fatalf("unexpected settings: %#v", req.Settings)
		}
		if req.BodyType != "json" || req.Body != `{"name":"fancun"}` {
			t.Fatalf("unexpected body: type=%q body=%q", req.BodyType, req.Body)
		}
		if len(req.Headers) != 2 {
			t.Fatalf("expected 2 headers, got %#v", req.Headers)
		}
	})

	t.Run("GraphQL detection and BuildCurlCommand round-trip", func(t *testing.T) {
		raw := `curl -X POST 'https://api.test/graphql' -H 'Content-Type: application/json' -d '{"query":"query($id:ID!){user(id:$id){name}}","variables":{"id":"42"}}'`
		req, err := ParseCurlCommand(raw)
		if err != nil {
			t.Fatalf("ParseCurlCommand graphql failed: %v", err)
		}
		if req.BodyType != "graphql" || !strings.Contains(req.Body, "user(id:$id)") || !strings.Contains(req.GraphQLVariables, `"id": "42"`) {
			t.Fatalf("expected GraphQL detection, got %#v", req)
		}

		built := BuildCurlCommand(req, nil, nil, nil)
		if !strings.Contains(built, `"query"`) || !strings.Contains(built, `"variables"`) {
			t.Fatalf("expected BuildCurlCommand graphql payload, got %s", built)
		}
	})

	t.Run("form, multipart, and Settings in BuildCurlCommand and ParseCurlCommand", func(t *testing.T) {
		follow := true
		mpReq := Request{
			Method:   http.MethodPost,
			URL:      "http://localhost:8080/upload/:id/:id_2",
			BodyType: "multipart",
			Params:   []Param{{ID: "p1", Name: "id", Value: "7", Type: "path", Enabled: true}},
			Headers:  []Header{{ID: "h1", Name: "Content-Type", Value: "multipart/form-data", Enabled: true}},
			FormFields: []FormField{
				{ID: "f1", Name: "note", Value: "hello", Type: "text", Enabled: true},
				{ID: "f2", Name: "avatar", Value: "/tmp/pic.png", Type: "file", Enabled: true},
			},
			Settings: &RequestSettings{InsecureSkipVerify: true, FollowRedirects: &follow, TimeoutSeconds: 20},
		}
		cmd := BuildCurlCommand(mpReq, nil, nil, nil)
		if strings.Contains(cmd, "Content-Type:") {
			t.Fatalf("multipart curl must not include manual Content-Type header: %s", cmd)
		}
		for _, want := range []string{"-k", "-L", "--max-time 20", "-F 'note=hello'", "-F 'avatar=@/tmp/pic.png'", "http://localhost:8080/upload/7/:id_2"} {
			if !strings.Contains(cmd, want) {
				t.Fatalf("expected %q in built curl command: %s", want, cmd)
			}
		}
		parsedMP, err := ParseCurlCommand(cmd)
		if err != nil {
			t.Fatalf("round-trip ParseCurlCommand multipart failed: %v", err)
		}
		if parsedMP.BodyType != "multipart" || len(parsedMP.FormFields) != 2 || parsedMP.FormFields[1].Type != "file" || parsedMP.FormFields[1].Value != "/tmp/pic.png" {
			t.Fatalf("unexpected round-tripped multipart request: %#v", parsedMP)
		}

		formReq := Request{
			Method:   http.MethodPost,
			URL:      "https://api.test/oauth/token",
			BodyType: "form",
			FormFields: []FormField{
				{ID: "f1", Name: "grant_type", Value: "client_credentials", Type: "text", Enabled: true},
				{ID: "f2", Name: "scope", Value: "read write", Type: "text", Enabled: true},
			},
		}
		formCmd := BuildCurlCommand(formReq, nil, nil, nil)
		if !strings.Contains(formCmd, "--data-urlencode 'grant_type=client_credentials'") || !strings.Contains(formCmd, "--data-urlencode 'scope=read write'") {
			t.Fatalf("unexpected form curl command: %s", formCmd)
		}
		parsedForm, err := ParseCurlCommand(formCmd)
		if err != nil {
			t.Fatalf("round-trip ParseCurlCommand form failed: %v", err)
		}
		if parsedForm.BodyType != "form" || len(parsedForm.FormFields) != 2 || parsedForm.FormFields[1].Value != "read write" {
			t.Fatalf("unexpected round-tripped form request: %#v", parsedForm)
		}
	})
}

func TestRunCollectionContextCancellationAndProgress(t *testing.T) {
	firstStarted := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			select {
			case <-firstStarted:
			default:
				close(firstStarted)
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(3 * time.Second):
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	svc := NewServiceWithPath(filepath.Join(t.TempDir(), "api_testing.json"), srv.Client())
	svc.UpsertCollection(Collection{
		ID:           "col-cancel",
		Name:         "CancelTest",
		Environments: []Environment{{ID: "env-1", Name: "dev"}},
		Requests: []Request{
			{ID: "r1", Name: "Fast", Method: http.MethodGet, URL: srv.URL + "/fast"},
			{ID: "r2", Name: "Slow", Method: http.MethodGet, URL: srv.URL + "/slow"},
			{ID: "r3", Name: "Never", Method: http.MethodGet, URL: srv.URL + "/never"},
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	progressCount := 0
	go func() {
		<-firstStarted
		cancel()
	}()
	res := svc.RunCollectionContext(ctx, CollectionRunRequest{
		CollectionID: "col-cancel",
	}, func(p CollectionRunResult) {
		progressCount++
	})
	if res.OK || len(res.Items) >= 3 || !strings.Contains(res.Message, "取消") {
		t.Fatalf("expected canceled collection run before 3rd item, got %#v", res)
	}
	if progressCount == 0 {
		t.Fatalf("expected progress callback to fire at least once")
	}
}
