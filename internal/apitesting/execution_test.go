package apitesting

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunSupportsAuthInheritBearerBasicAPIKeyAndDraftVariables(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"auth":   r.Header.Get("Authorization"),
			"apiKey": r.Header.Get("X-API-Key"),
			"qKey":   r.URL.Query().Get("api_key"),
			"host":   r.Host,
		})
	}))
	defer server.Close()

	service := NewServiceWithPath(filepath.Join(t.TempDir(), "api_testing.json"), server.Client())
	col := Collection{
		ID:   "col-auth",
		Name: "Auth Col",
		Auth: &AuthConfig{Type: "bearer", Token: "{{token}}"},
		Variables: []Variable{
			{ID: "v1", Name: "token", Value: "saved-token", Enabled: true},
		},
		Environments: []Environment{{ID: "env-1", Name: "Dev"}},
		Requests:     []Request{{ID: "r1", Name: "Inherit", Method: http.MethodGet, URL: server.URL, Auth: &AuthConfig{Type: "inherit"}}},
	}
	service.UpsertCollection(col)

	// Inherited Bearer auth + draft variable override (unsaved edit takes effect immediately).
	res := service.Run(RunRequest{
		CollectionID:  "col-auth",
		EnvironmentID: "env-1",
		Request:       col.Requests[0],
		Variables:     map[string]string{"token": "draft-token"},
	})
	if !res.OK || !strings.Contains(res.Body, "Bearer draft-token") {
		t.Fatalf("expected inherited bearer with draft token, got %#v", res)
	}
	if len(res.SentHeaders) == 0 {
		t.Fatalf("expected SentHeaders to be recorded for timeline inspector")
	}

	// Basic auth.
	resBasic := service.Run(RunRequest{
		Request: Request{
			ID:     "r2",
			Name:   "Basic",
			Method: http.MethodGet,
			URL:    server.URL,
			Auth:   &AuthConfig{Type: "basic", Username: "alice", Password: "secret"},
		},
	})
	wantBasic := "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:secret"))
	if !resBasic.OK || !strings.Contains(resBasic.Body, wantBasic) {
		t.Fatalf("expected basic auth %q, got %s", wantBasic, resBasic.Body)
	}

	// API Key in query.
	resKey := service.Run(RunRequest{
		Request: Request{
			ID:     "r3",
			Name:   "ApiKeyQuery",
			Method: http.MethodGet,
			URL:    server.URL,
			Auth:   &AuthConfig{Type: "apikey", Key: "api_key", Value: "k-123", In: "query"},
		},
	})
	if !resKey.OK || !strings.Contains(resKey.Body, `"qKey":"k-123"`) {
		t.Fatalf("expected api_key query param, got %s", resKey.Body)
	}
}

func TestRunSupportsFormMultipartGraphQLAndRegexAssertions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ct := r.Header.Get("Content-Type")
		switch r.URL.Path {
		case "/form":
			_ = r.ParseForm()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ct": ct, "user": r.Form.Get("user"), "role": r.Form.Get("role")})
		case "/upload":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			f, hdr, err := r.FormFile("file")
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			defer f.Close()
			raw, _ := io.ReadAll(f)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"field":    r.FormValue("note"),
				"filename": hdr.Filename,
				"content":  string(raw),
			})
		case "/graphql":
			raw, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(raw)
		}
	}))
	defer server.Close()

	service := NewServiceWithPath(filepath.Join(t.TempDir(), "api_testing.json"), server.Client())

	// Form URL encoded.
	formRes := service.Run(RunRequest{
		Request: Request{
			ID:       "r-form",
			Name:     "Form",
			Method:   http.MethodPost,
			URL:      server.URL + "/form",
			BodyType: "form",
			FormFields: []FormField{
				{ID: "f1", Name: "user", Value: "luwei", Type: "text", Enabled: true},
				{ID: "f2", Name: "role", Value: "admin", Type: "text", Enabled: true},
			},
			Assertions: []Assertion{
				{ID: "a1", Kind: "json", Target: "user", Operator: "matches", Expected: "^lu.*", Enabled: true},
				{ID: "a2", Kind: "json", Target: "role", Operator: "not_contains", Expected: "guest", Enabled: true},
			},
		},
	})
	if !formRes.OK || formRes.Failed != 0 || formRes.Passed != 2 || !strings.Contains(formRes.Body, "application/x-www-form-urlencoded") {
		t.Fatalf("unexpected form result: %#v", formRes)
	}

	// Multipart file upload.
	uploadFile := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(uploadFile, []byte("hello-multipart"), 0o644); err != nil {
		t.Fatal(err)
	}
	mpRes := service.Run(RunRequest{
		Request: Request{
			ID:       "r-mp",
			Name:     "Upload",
			Method:   http.MethodPost,
			URL:      server.URL + "/upload",
			BodyType: "multipart",
			FormFields: []FormField{
				{ID: "m1", Name: "note", Value: "demo", Type: "text", Enabled: true},
				{ID: "m2", Name: "file", Value: uploadFile, Type: "file", Enabled: true},
			},
		},
	})
	if !mpRes.OK || !strings.Contains(mpRes.Body, `"filename":"sample.txt"`) || !strings.Contains(mpRes.Body, `"content":"hello-multipart"`) {
		t.Fatalf("unexpected multipart result: %#v", mpRes)
	}

	// GraphQL.
	gqlRes := service.Run(RunRequest{
		Request: Request{
			ID:               "r-gql",
			Name:             "GQL",
			Method:           http.MethodPost,
			URL:              server.URL + "/graphql",
			BodyType:         "graphql",
			Body:             "query($id: ID!) { user(id: $id) { name } }",
			GraphQLVariables: `{"id": 7}`,
		},
	})
	if !gqlRes.OK || !strings.Contains(gqlRes.Body, `"variables":{"id":7}`) {
		t.Fatalf("unexpected graphql result: %#v", gqlRes)
	}
}

func TestRunRespectsRedirectAndTLSRequestSettings(t *testing.T) {
	redirServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/end", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("arrived"))
	}))
	defer redirServer.Close()

	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("secure-ok"))
	}))
	defer tlsServer.Close()

	service := NewServiceWithPath(filepath.Join(t.TempDir(), "api_testing.json"), nil)
	noFollow := false
	res := service.Run(RunRequest{
		Request: Request{
			ID:       "r-redir",
			Name:     "NoRedirect",
			Method:   http.MethodGet,
			URL:      redirServer.URL + "/start",
			Settings: &RequestSettings{FollowRedirects: &noFollow},
		},
	})
	if !res.OK || res.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 when followRedirects=false, got %#v", res)
	}

	tlsRes := service.Run(RunRequest{
		Request: Request{
			ID:       "r-tls",
			Name:     "SelfSigned",
			Method:   http.MethodGet,
			URL:      tlsServer.URL,
			Settings: &RequestSettings{InsecureSkipVerify: true},
		},
	})
	if !tlsRes.OK || tlsRes.Body != "secure-ok" {
		t.Fatalf("expected insecureSkipVerify TLS request to succeed, got %#v", tlsRes)
	}
}

func TestRunCollectionChainsPostResponseExtractedVariables(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/login":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"token": "tok-xyz"}})
		case "/profile":
			if r.Header.Get("Authorization") != "Bearer tok-xyz" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"user": "master"})
		}
	}))
	defer server.Close()

	service := NewServiceWithPath(filepath.Join(t.TempDir(), "api_testing.json"), server.Client())
	col := Collection{
		ID:           "col-chain",
		Name:         "Chain",
		Variables:    []Variable{{ID: "v-base", Name: "baseUrl", Value: server.URL, Enabled: true}},
		Environments: []Environment{{ID: "env-dev", Name: "Dev"}},
		Requests: []Request{
			{
				ID:     "req-login",
				Name:   "Login",
				Folder: "Auth",
				Method: http.MethodPost,
				URL:    "{{baseUrl}}/login",
				Vars: []VarExtract{
					{ID: "ext-1", Name: "authToken", Source: "json", Target: "data.token", Scope: "environment", Enabled: true},
				},
				Assertions: []Assertion{{ID: "a1", Kind: "status", Operator: "equals", Expected: "200", Enabled: true}},
			},
			{
				ID:     "req-profile",
				Name:   "Profile",
				Folder: "Auth",
				Method: http.MethodGet,
				URL:    "{{baseUrl}}/profile",
				Auth:   &AuthConfig{Type: "bearer", Token: "{{authToken}}"},
				Assertions: []Assertion{
					{ID: "a2", Kind: "status", Operator: "equals", Expected: "200", Enabled: true},
					{ID: "a3", Kind: "json", Target: "user", Operator: "equals", Expected: "master", Enabled: true},
				},
			},
		},
		ActiveEnvironmentID: "env-dev",
		ActiveRequestID:     "req-login",
	}
	service.UpsertCollection(col)

	runResult := service.RunCollection(CollectionRunRequest{
		CollectionID:  "col-chain",
		EnvironmentID: "env-dev",
		Folder:        "Auth",
	})
	if !runResult.OK || runResult.Total != 2 || runResult.Passed != 2 || runResult.Failed != 0 {
		t.Fatalf("expected chained collection run to pass 2/2, got %#v", runResult)
	}

	// Verify extracted variable persisted into active environment.
	vars := service.variablesForRun("col-chain", "env-dev")
	if vars["authToken"] != "tok-xyz" {
		t.Fatalf("expected authToken=tok-xyz persisted in environment, got %#v", vars)
	}
}

func TestImportBruFileAndExportCollectionRoundTrip(t *testing.T) {
	dir := t.TempDir()
	bruDir := filepath.Join(dir, "sample-collection", "Users")
	if err := os.MkdirAll(bruDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bruContent := `meta {
  name: Get User
  type: http
  seq: 1
}

post {
  url: {{baseUrl}}/users/:id
  body: json
  auth: bearer
}

params:query {
  expand: profile
  ~debug: true
}

params:path {
  id: 42
}

headers {
  X-Client: fancun
}

auth:bearer {
  token: {{token}}
}

body:json {
  {
    "active": true
  }
}

vars:post-response {
  lastId: res.body.data.id
}

assert {
  res.status: eq 200
  res.body.data.id: isDefined
}
`
	bruFile := filepath.Join(bruDir, "get-user.bru")
	if err := os.WriteFile(bruFile, []byte(bruContent), 0o644); err != nil {
		t.Fatal(err)
	}

	service := NewServiceWithPath(filepath.Join(dir, "api_testing.json"), nil)
	imported := service.ImportRequests(filepath.Join(dir, "sample-collection"), "")
	if !imported.OK || imported.ImportedCount != 1 {
		t.Fatalf("expected 1 .bru request imported from directory, got %#v", imported)
	}
	reqs := imported.Status.Collections[0].Requests
	got := reqs[len(reqs)-1]
	if got.Name != "Get User" || got.Folder != "Users" || got.Method != http.MethodPost || got.BodyType != "json" {
		t.Fatalf("unexpected imported .bru request: %#v", got)
	}
	if got.Auth == nil || got.Auth.Type != "bearer" || got.Auth.Token != "{{token}}" {
		t.Fatalf("expected bearer auth parsed from .bru, got %#v", got.Auth)
	}
	if len(got.Params) != 3 || len(got.Vars) != 1 || got.Vars[0].Name != "lastId" || len(got.Assertions) != 2 {
		t.Fatalf("expected params/vars/assertions parsed from .bru, got %#v", got)
	}

	exportPath := filepath.Join(dir, "exported.json")
	exported := service.ExportCollection(imported.Status.ActiveCollectionID, exportPath)
	if !exported.OK || exported.Path != exportPath {
		t.Fatalf("expected export ok, got %#v", exported)
	}
	if _, err := os.Stat(exportPath); err != nil {
		t.Fatalf("exported file missing: %v", err)
	}
}

func TestRunCollectionHeadersBinaryMediaAndTiming(t *testing.T) {
	audioBytes := []byte("ID3fake-mp3-audio-payload")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tts" {
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(audioBytes)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"app":      r.Header.Get("X-App"),
			"override": r.Header.Get("X-Mode"),
		})
	}))
	defer server.Close()

	dir := t.TempDir()
	service := NewServiceWithPath(filepath.Join(dir, "api_testing.json"), server.Client())
	res := service.Run(RunRequest{
		Request: Request{
			ID:     "r-hdr",
			Name:   "Headers",
			Method: http.MethodGet,
			URL:    server.URL + "/check",
			Headers: []Header{
				{ID: "h1", Name: "X-Mode", Value: "request-wins", Enabled: true},
			},
		},
		CollectionHeaders: []Header{
			{ID: "ch1", Name: "X-App", Value: "opscore", Enabled: true},
			{ID: "ch2", Name: "X-Mode", Value: "collection-default", Enabled: true},
		},
	})
	if !res.OK || !strings.Contains(res.Body, `"app":"opscore"`) || !strings.Contains(res.Body, `"override":"request-wins"`) {
		t.Fatalf("expected collection header inherited and request header overriding, got %#v", res)
	}
	if res.Timing == nil || res.Timing.TotalMs < 0 {
		t.Fatalf("expected Timing breakdown populated, got %#v", res.Timing)
	}

	ttsRes := service.Run(RunRequest{
		Request: Request{ID: "r-tts", Name: "TTS", Method: http.MethodPost, URL: server.URL + "/tts"},
	})
	if !ttsRes.OK || ttsRes.BodyBase64 == "" {
		t.Fatalf("expected BodyBase64 for audio/mpeg response, got %#v", ttsRes)
	}
	savedPath := filepath.Join(dir, "tts.mp3")
	saveRes := service.SaveResponseBinary(savedPath, ttsRes.BodyBase64)
	if !saveRes.OK {
		t.Fatalf("expected SaveResponseBinary ok, got %#v", saveRes)
	}
	gotBytes, err := os.ReadFile(savedPath)
	if err != nil || string(gotBytes) != string(audioBytes) {
		t.Fatalf("expected saved audio bytes %q, got %q (%v)", string(audioBytes), string(gotBytes), err)
	}
}
