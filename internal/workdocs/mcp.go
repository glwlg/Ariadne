package workdocs

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const mcpProtocolVersion = "2025-03-26"

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id,omitempty"`
	Result  any       `json:"result,omitempty"`
	Error   *mcpError `json:"error,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func marshalJSON(v any) ([]byte, error) {
	return json.Marshal(v)
}

// StartMCP launches the Streamable HTTP MCP endpoint on loopback (127.0.0.1) or
// all interfaces (0.0.0.0) when LAN access is explicitly enabled.
func (s *Service) StartMCP() error {
	s.mu.Lock()
	cfg := s.mcpConfig
	if !cfg.Enabled {
		s.mcpRunning = false
		s.mcpLastErr = ""
		s.mu.Unlock()
		return nil
	}
	if s.mcpRunning && s.mcpServer != nil {
		s.mu.Unlock()
		return nil
	}
	port := cfg.Port
	if port <= 0 || port > 65535 {
		port = 18765
	}
	allowLAN := cfg.AllowLAN
	s.mu.Unlock()

	bindHost := "127.0.0.1"
	if allowLAN {
		bindHost = "0.0.0.0"
	}
	addr := fmt.Sprintf("%s:%d", bindHost, port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.mu.Lock()
		s.mcpRunning = false
		s.mcpLastErr = err.Error()
		s.mu.Unlock()
		s.notifyChange()
		return err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", s.handleMCPHTTP)
	mux.HandleFunc("/mcp/upload", s.handleMCPUpload)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		lan := s.mcpConfig.AllowLAN
		s.mu.RUnlock()
		if !validateAndSetMCPCORS(w, r, lan) {
			return
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ok":true,"service":"fancun-workdocs-mcp","lan":%t}`, lan)
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	s.mu.Lock()
	s.mcpServer = srv
	s.mcpRunning = true
	s.mcpLastErr = ""
	s.mu.Unlock()
	s.notifyChange()

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.mu.Lock()
			s.mcpRunning = false
			s.mcpLastErr = err.Error()
			s.mu.Unlock()
			s.notifyChange()
		}
	}()
	return nil
}

func (s *Service) StopMCP() {
	s.mu.Lock()
	srv := s.mcpServer
	s.mcpServer = nil
	s.mcpRunning = false
	s.mu.Unlock()
	if srv != nil {
		ctx, cancel := shutdownContext()
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
	s.notifyChange()
}

func isAllowedMCPOrigin(origin string, allowLAN bool) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") || isLoopbackIPString(host) {
		return true
	}
	if !allowLAN {
		return false
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		for _, localIP := range DiscoverLANIPv4s() {
			if localIP == ip4.String() {
				return true
			}
		}
		return ip4.IsPrivate()
	}
	return ip.IsPrivate()
}

// validateAndSetMCPCORS enforces strict Origin checks (anti-DNS-rebinding & no wildcard "*")
// while allowing non-browser MCP clients (empty Origin) and loopback/authorized LAN origins.
func validateAndSetMCPCORS(w http.ResponseWriter, r *http.Request, allowLAN bool) bool {
	w.Header().Add("Vary", "Origin")
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" {
		if !isAllowedMCPOrigin(origin, allowLAN) {
			http.Error(w, "forbidden: unauthorized origin", http.StatusForbidden)
			return false
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
	}
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-MCP-Client, X-File-Name, Mcp-Session-Id")
	w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id")
	return true
}

func remoteHostIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		return strings.TrimSpace(remoteAddr)
	}
	return strings.TrimSpace(host)
}

func isLoopbackIPString(host string) bool {
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func matchesBearerToken(authHeader, expectedToken string) bool {
	authHeader = strings.TrimSpace(authHeader)
	if len(authHeader) < 7 || !strings.EqualFold(authHeader[:7], "Bearer ") {
		return false
	}
	got := strings.TrimSpace(authHeader[7:])
	return len(got) == len(expectedToken) && subtle.ConstantTimeCompare([]byte(got), []byte(expectedToken)) == 1
}

func (s *Service) handleMCPHTTP(w http.ResponseWriter, r *http.Request) {
	remoteIP := remoteHostIP(r.RemoteAddr)
	fromRemote := remoteIP != "" && !isLoopbackIPString(remoteIP)

	s.mu.RLock()
	token := s.mcpConfig.Token
	allowLAN := s.mcpConfig.AllowLAN
	s.mu.RUnlock()

	if !validateAndSetMCPCORS(w, r, allowLAN) {
		return
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if fromRemote && !allowLAN {
		http.Error(w, "forbidden: lan access disabled", http.StatusForbidden)
		return
	}

	if r.Method == http.MethodDelete {
		if token != "" && !matchesBearerToken(r.Header.Get("Authorization"), token) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if r.Method == http.MethodGet {
		if fromRemote && token != "" {
			if !matchesBearerToken(r.Header.Get("Authorization"), token) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"protocol":"` + mcpProtocolVersion + `","transport":"streamable-http"}`))
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if token != "" {
		if !matchesBearerToken(r.Header.Get("Authorization"), token) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}

	if sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id")); sid != "" {
		w.Header().Set("Mcp-Session-Id", sid)
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}
	clientName := firstNonEmpty(r.Header.Get("X-MCP-Client"), r.Header.Get("User-Agent"), "MCP Client")
	if len(clientName) > 36 {
		clientName = clientName[:36]
	}
	if fromRemote {
		clientName = fmt.Sprintf("%s @ %s", clientName, remoteIP)
		if len(clientName) > 54 {
			clientName = clientName[:54]
		}
	}

	var req mcpRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeMCPJSON(w, mcpResponse{
			JSONRPC: "2.0",
			Error:   &mcpError{Code: -32700, Message: "parse error: " + err.Error()},
		})
		return
	}

	if req.Method == "initialize" && strings.TrimSpace(r.Header.Get("Mcp-Session-Id")) == "" {
		w.Header().Set("Mcp-Session-Id", "mcp_"+randomHex(12))
	}

	resp, respond := s.HandleMCPRequest(req, clientName)
	if !respond {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeMCPJSON(w, resp)
}

func writeMCPJSON(w http.ResponseWriter, resp mcpResponse) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(resp)
}

// RunStdioMCPBridge proxies MCP JSON-RPC frames over stdio directly to a remote
// LAN Streamable HTTP MCP endpoint (e.g. `fancun.exe mcp-docs --url http://<ip>:18765/mcp --token ...`).
func RunStdioMCPBridge(ctx context.Context, stdin io.Reader, stdout io.Writer, endpoint, token string) error {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return errors.New("缺少远程 MCP 地址")
	}
	scanner := bufio.NewScanner(stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 32*1024*1024)
	enc := json.NewEncoder(stdout)
	clientName := "LAN Stdio Bridge"
	httpClient := &http.Client{Timeout: 45 * time.Second}

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req mcpRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(mcpResponse{
				JSONRPC: "2.0",
				Error:   &mcpError{Code: -32700, Message: "invalid json: " + err.Error()},
			})
			continue
		}
		if req.Method == "initialize" {
			var initParams struct {
				ClientInfo struct {
					Name string `json:"name"`
				} `json:"clientInfo"`
			}
			if json.Unmarshal(req.Params, &initParams) == nil && strings.TrimSpace(initParams.ClientInfo.Name) != "" {
				clientName = strings.TrimSpace(initParams.ClientInfo.Name)
			}
		}
		forwarded, ok := tryForwardToLocalHTTP(ctx, httpClient, endpoint, token, clientName, []byte(line))
		if !ok {
			if !strings.HasPrefix(req.Method, "notifications/") {
				_ = enc.Encode(mcpResponse{
					JSONRPC: "2.0",
					ID:      req.ID,
					Error:   &mcpError{Code: -32000, Message: "连接局域网 MCP 服务失败，请检查 IP、端口、Token 与防火墙放行"},
				})
			}
			continue
		}
		if len(forwarded) > 0 {
			_, _ = stdout.Write(append(bytes.TrimSpace(forwarded), '\n'))
		}
	}
	return scanner.Err()
}

// RunStdioMCP runs an MCP stdio server (invoked by `fancun.exe mcp-docs`).
// If FANCUN_MCP_URL is set, requests are bridged directly to that remote HTTP MCP server.
// Otherwise, if the resident Fancun HTTP MCP server is running, requests are transparently
// forwarded to it so live indexing & desktop audit logs stay unified; otherwise
// it serves directly against the local SQLite database.
func RunStdioMCP(ctx context.Context, stdin io.Reader, stdout io.Writer, svc *Service) error {
	if remoteURL := strings.TrimSpace(os.Getenv("FANCUN_MCP_URL")); remoteURL != "" {
		return RunStdioMCPBridge(ctx, stdin, stdout, remoteURL, strings.TrimSpace(os.Getenv("FANCUN_MCP_TOKEN")))
	}
	if svc == nil {
		svc = NewServiceHeadless("", nil)
		defer svc.Close()
	}
	scanner := bufio.NewScanner(stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 32*1024*1024)
	enc := json.NewEncoder(stdout)
	clientName := "Stdio Agent"

	cfg := svc.MCPConfig()
	httpEndpoint := fmt.Sprintf("http://127.0.0.1:%d/mcp", cfg.Port)
	httpClient := &http.Client{Timeout: 45 * time.Second}

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req mcpRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(mcpResponse{
				JSONRPC: "2.0",
				Error:   &mcpError{Code: -32700, Message: "invalid json: " + err.Error()},
			})
			continue
		}
		if req.Method == "initialize" {
			var initParams struct {
				ClientInfo struct {
					Name string `json:"name"`
				} `json:"clientInfo"`
			}
			if json.Unmarshal(req.Params, &initParams) == nil && strings.TrimSpace(initParams.ClientInfo.Name) != "" {
				clientName = strings.TrimSpace(initParams.ClientInfo.Name)
			}
		}

		// Try forwarding to resident desktop HTTP server first.
		if cfg.Enabled {
			if forwarded, ok := tryForwardToLocalHTTP(ctx, httpClient, httpEndpoint, cfg.Token, clientName, []byte(line)); ok {
				if len(forwarded) > 0 {
					_, _ = stdout.Write(append(bytes.TrimSpace(forwarded), '\n'))
				}
				continue
			}
		}

		resp, respond := svc.HandleMCPRequest(req, clientName)
		if respond {
			_ = enc.Encode(resp)
		}
	}
	return scanner.Err()
}

func tryForwardToLocalHTTP(ctx context.Context, client *http.Client, endpoint, token, clientName string, payload []byte) ([]byte, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, false
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("X-MCP-Client", clientName)
	resp, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusAccepted {
		return nil, true
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, false
	}
	return body, true
}

func (s *Service) HandleMCPRequest(req mcpRequest, clientName string) (mcpResponse, bool) {
	if strings.HasPrefix(req.Method, "notifications/") {
		return mcpResponse{}, false
	}
	switch req.Method {
	case "initialize":
		return mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": mcpProtocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    "fancun-workdocs",
					"version": "1.0.0",
				},
			},
		}, true
	case "ping":
		return mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true
	case "tools/list":
		return mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": mcpToolDefinitions()},
		}, true
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return mcpResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &mcpError{Code: -32602, Message: "invalid params: " + err.Error()},
			}, true
		}
		resultPayload, isErr := s.callMCPTool(params.Name, params.Arguments, clientName)
		textBytes, _ := json.MarshalIndent(resultPayload, "", "  ")
		return mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": string(textBytes)},
				},
				"isError": isErr,
			},
		}, true
	default:
		return mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &mcpError{Code: -32601, Message: "method not found: " + req.Method},
		}, true
	}
}

func mcpToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "docs_list_workspaces",
			"description": "List authorized Fancun work document workspaces and overwrite permissions.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "docs_list_tree",
			"description": "List folders and documents inside a workspace with automatic path/filename redaction and denied-directory filtering.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "description": "Optional workspace ID"},
					"dir_rel":      map[string]any{"type": "string", "description": "Optional relative directory prefix"},
					"kind":         map[string]any{"type": "string", "description": "Optional file kind filter (word/excel/ppt/pdf/markdown/text/image)"},
					"limit":        map[string]any{"type": "integer", "description": "Max documents to return (default 100)"},
				},
			},
		},
		{
			"name":        "docs_search",
			"description": "Full-text, filename, tag, OCR, and pinyin search across authorized work documents. All returned paths, titles, and snippets are automatically redacted.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":        map[string]any{"type": "string", "description": "Search keywords (plain or tokenized)"},
					"workspace_id": map[string]any{"type": "string"},
					"kind":         map[string]any{"type": "string"},
					"limit":        map[string]any{"type": "integer"},
				},
				"required": []string{"query"},
			},
		},
		{
			"name":        "docs_read",
			"description": "Read a work document by doc_id with automatic deterministic redaction. All sensitive entities are replaced with stable tokens such as ⟪ORG_001⟫, ⟪PERSON_001⟫, ⟪IP_001⟫. Tokens sharing the same base prefix (e.g. ⟪ORG_001⟫, ⟪ORG_001_001⟫, ⟪ORG_001_002⟫) are aliases/variants of the SAME entity (such as short name vs full name) and must each be preserved verbatim when overwriting files.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"doc_id": map[string]any{"type": "string", "description": "Stable document ID returned by docs_list_tree or docs_search"},
					"offset": map[string]any{"type": "integer", "description": "Optional rune offset for large documents"},
					"limit":  map[string]any{"type": "integer", "description": "Optional max runes to return (default 24000)"},
				},
				"required": []string{"doc_id"},
			},
		},
		{
			"name":        "docs_overwrite_file",
			"description": "Full-file overwrite: overwrite an existing document by doc_id or create/overwrite at workspace_id + rel_path. Fancun automatically rehydrates reversible ⟪TOKEN⟫ placeholders locally, creates a rollback snapshot, and writes atomically. For large binary documents (.docx/.xlsx/.pptx/.pdf), DO NOT inline large base64 strings; pass `source_file_path` (controlled local or WSL `/mnt/<drive>/...` file path) or upload raw bytes via authenticated `POST /mcp/upload` and pass `upload_id` (optionally with `expected_sha256` for byte-level integrity verification).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"doc_id":           map[string]any{"type": "string", "description": "Target existing document ID to overwrite"},
					"workspace_id":     map[string]any{"type": "string", "description": "Workspace ID when creating/overwriting by rel_path"},
					"rel_path":         map[string]any{"type": "string", "description": "Relative path within workspace when doc_id is omitted"},
					"source_file_path": map[string]any{"type": "string", "description": "RECOMMENDED for local/WSL2 large binary files (.docx/.xlsx/.pptx/.pdf): absolute local path (or WSL `/mnt/<drive>/...` path on Windows) to the complete generated file. Subject to strict extension-match & vault/denied-dir security guardrails."},
					"upload_id":        map[string]any{"type": "string", "description": "RECOMMENDED for remote/LAN/container/WSL-internal binary files: opaque upload ID returned by authenticated `POST /mcp/upload` raw binary upload."},
					"expected_sha256":  map[string]any{"type": "string", "description": "Optional 64-hex SHA-256 checksum of the raw input payload (before local token rehydration). Overwrite fails closed if checksum differs."},
					"content":          map[string]any{"type": "string", "description": "Complete UTF-8 text file content to write (reversible ⟪TOKEN⟫ placeholders will be rehydrated locally)"},
					"content_base64":   map[string]any{"type": "string", "description": "Small binary file fallback only (avoid for files >24KB; prefer source_file_path or upload_id to prevent LLM base64 corruption)"},
				},
			},
		},
		{
			"name":        "docs_update_metadata",
			"description": "Update local Fancun tags or summary note for a document without modifying the underlying file.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"doc_id": map[string]any{"type": "string"},
					"tags":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"note":   map[string]any{"type": "string"},
				},
				"required": []string{"doc_id"},
			},
		},
		{
			"name":        "docs_get_outline",
			"description": "Get redacted structural outline (headings, Excel sheet names, PDF page count, tags, entity count) for a document without fetching full content.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"doc_id": map[string]any{"type": "string", "description": "Document ID"},
				},
				"required": []string{"doc_id"},
			},
		},
		{
			"name":        "docs_list_snapshots",
			"description": "List recent local pre-overwrite snapshots created before docs_overwrite_file mutations.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"doc_id": map[string]any{"type": "string", "description": "Optional filter by doc_id"},
					"limit":  map[string]any{"type": "integer", "description": "Max snapshots to return (default 20)"},
				},
			},
		},
	}
}

func (s *Service) redactTagsForMCP(tags []string) ([]string, int) {
	if len(tags) == 0 {
		return nil, 0
	}
	out := make([]string, len(tags))
	hits := 0
	for i, t := range tags {
		r := s.RedactText(t)
		out[i] = r.RedactedText
		hits += r.HitCount
	}
	return out, hits
}

func (s *Service) callMCPTool(name string, rawArgs json.RawMessage, clientName string) (any, bool) {
	switch name {
	case "docs_list_workspaces":
		wsList := s.Workspaces()
		cfg := s.MCPConfig()
		items := make([]map[string]any, 0, len(wsList))
		for _, ws := range wsList {
			items = append(items, map[string]any{
				"workspace_id":    ws.ID,
				"name":            s.redactor.RedactRelPath(ws.Name),
				"doc_count":       ws.DocCount,
				"is_onedrive":     ws.IsOneDrive,
				"allow_overwrite": cfg.AllowOverwrite,
			})
		}
		s.recordAudit(AuditEntry{
			ClientName:    clientName,
			Tool:          "docs_list_workspaces",
			TargetDisplay: fmt.Sprintf("%d 个工作区", len(items)),
			Status:        "ok",
		})
		return map[string]any{
			"workspaces":      items,
			"upload_endpoint": s.mcpUploadEndpoint(),
		}, false

	case "docs_list_tree":
		var args struct {
			WorkspaceID string `json:"workspace_id"`
			DirRel      string `json:"dir_rel"`
			Kind        string `json:"kind"`
			Limit       int    `json:"limit"`
		}
		_ = json.Unmarshal(rawArgs, &args)
		if args.Limit <= 0 || args.Limit > 300 {
			args.Limit = 100
		}
		restoredDirRel := normalizeRelPath(s.RehydrateText(args.DirRel).RestoredText)
		hits := s.ListDocuments(ListFilter{
			WorkspaceID: args.WorkspaceID,
			DirRel:      restoredDirRel,
			Kind:        DocKind(strings.ToLower(strings.TrimSpace(args.Kind))),
		})
		items := make([]map[string]any, 0, min(len(hits), args.Limit))
		redactedHits := 0
		for _, h := range hits {
			if s.ResolveDirAccess(h.Doc.WorkspaceID, h.Doc.RelPath) == AccessDeny {
				continue
			}
			redPath := s.redactor.RedactRelPath(h.Doc.RelPath)
			redName := s.redactor.RedactRelPath(h.Doc.Name)
			redExc := s.RedactText(h.Doc.Excerpt)
			redTags, tagHits := s.redactTagsForMCP(h.Doc.Tags)
			redVer := s.RedactText(h.Doc.VersionLabel)
			redactedHits += redExc.HitCount + tagHits + redVer.HitCount
			items = append(items, map[string]any{
				"doc_id":        h.Doc.ID,
				"workspace_id":  h.Doc.WorkspaceID,
				"name":          redName,
				"virtual_path":  redPath,
				"kind":          h.Doc.Kind,
				"size":          h.Doc.Size,
				"mod_time":      h.Doc.ModTime,
				"cloud_only":    h.Doc.CloudOnly,
				"tags":          redTags,
				"version_label": redVer.RedactedText,
				"excerpt":       redExc.RedactedText,
				"access":        s.ResolveDirAccess(h.Doc.WorkspaceID, h.Doc.RelPath),
			})
			if len(items) >= args.Limit {
				break
			}
		}
		s.recordAudit(AuditEntry{
			ClientName:    clientName,
			Tool:          "docs_list_tree",
			TargetDisplay: firstNonEmpty(args.DirRel, "全部目录"),
			Status:        "ok",
			RedactedCount: redactedHits,
			Detail:        fmt.Sprintf("返回 %d 份文档（已过滤隔离目录）", len(items)),
		})
		return map[string]any{"documents": items, "count": len(items)}, false

	case "docs_search":
		var args struct {
			Query       string `json:"query"`
			WorkspaceID string `json:"workspace_id"`
			Kind        string `json:"kind"`
			Limit       int    `json:"limit"`
		}
		_ = json.Unmarshal(rawArgs, &args)
		if args.Limit <= 0 || args.Limit > 100 {
			args.Limit = 20
		}
		// Allow agent to search using either plain words OR redacted tokens (e.g. `防越权 ⟪IP_001⟫`).
		localQuery := s.RehydrateText(args.Query).RestoredText
		hits := s.ListDocuments(ListFilter{
			WorkspaceID: args.WorkspaceID,
			Kind:        DocKind(strings.ToLower(strings.TrimSpace(args.Kind))),
			Query:       localQuery,
		})
		results := make([]map[string]any, 0, min(len(hits), args.Limit))
		totalRedacted := 0
		for _, h := range hits {
			if s.ResolveDirAccess(h.Doc.WorkspaceID, h.Doc.RelPath) == AccessDeny {
				continue
			}
			redSnip := s.RedactText(h.Snippet)
			redTags, tagHits := s.redactTagsForMCP(h.Doc.Tags)
			redLoc := s.RedactText(h.LocationTag)
			totalRedacted += redSnip.HitCount + tagHits + redLoc.HitCount
			results = append(results, map[string]any{
				"doc_id":       h.Doc.ID,
				"workspace_id": h.Doc.WorkspaceID,
				"name":         s.redactor.RedactRelPath(h.Doc.Name),
				"virtual_path": s.redactor.RedactRelPath(h.Doc.RelPath),
				"kind":         h.Doc.Kind,
				"match_kind":   h.MatchKind,
				"location":     redLoc.RedactedText,
				"snippet":      redSnip.RedactedText,
				"tags":         redTags,
			})
			if len(results) >= args.Limit {
				break
			}
		}
		s.recordAudit(AuditEntry{
			ClientName:    clientName,
			Tool:          "docs_search",
			TargetDisplay: fmt.Sprintf("查询 %q（命中 %d 份）", args.Query, len(results)),
			Status:        "ok",
			RedactedCount: totalRedacted,
			Detail:        "路径与摘要片段已脱敏",
		})
		return map[string]any{"query": args.Query, "results": results, "count": len(results)}, false

	case "docs_read":
		var args struct {
			DocID  string `json:"doc_id"`
			Offset int    `json:"offset"`
			Limit  int    `json:"limit"`
		}
		_ = json.Unmarshal(rawArgs, &args)
		if args.Limit <= 0 || args.Limit > 60000 {
			args.Limit = 24000
		}
		doc, ok := s.GetDocument(strings.TrimSpace(args.DocID))
		if !ok {
			return map[string]any{"error": "文档不存在: " + args.DocID}, true
		}
		if s.ResolveDirAccess(doc.WorkspaceID, doc.RelPath) == AccessDeny {
			s.recordAudit(AuditEntry{
				ClientName:    clientName,
				Tool:          "docs_read",
				DocID:         doc.ID,
				TargetDisplay: doc.RelPath,
				RelPath:       doc.RelPath,
				Status:        "denied",
				Detail:        "命中目录隔离黑名单 · 已拦截",
			})
			return map[string]any{"error": "该文档位于隔离目录，禁止 Agent 访问"}, true
		}
		if doc.CloudOnly {
			return map[string]any{"error": "该文件为 OneDrive 仅云端占位文件，尚未同步至本地"}, true
		}
		content := doc.ExtractedText
		if doc.Kind == KindImage && content == "" && s.BuiltInRules().ImageOCROnly {
			if ocrDoc, err := s.RunDocumentOCR(doc.ID); err == nil {
				doc = ocrDoc
				content = doc.ExtractedText
			} else {
				content = "（图片未建立 OCR 索引；出于脱敏保护不返回原始图片二进制，请在 Fancun 中先执行 OCR）"
			}
		} else if doc.Kind == KindPDF && strings.TrimSpace(content) == "" && !doc.OCRIndexed && s.ocr != nil {
			if ocrDoc, err := s.RunDocumentOCR(doc.ID); err == nil {
				doc = ocrDoc
				content = doc.ExtractedText
			}
		}
		red := s.RedactText(content)
		runes := []rune(red.RedactedText)
		start := args.Offset
		if start < 0 {
			start = 0
		}
		if start > len(runes) {
			start = len(runes)
		}
		end := start + args.Limit
		if end > len(runes) {
			end = len(runes)
		}

		// Increment MCP read counter.
		s.mu.Lock()
		if cur, exists := s.docs[doc.ID]; exists {
			cur.MCPReadCount++
			s.docs[doc.ID] = cur
			go func(d Document) { _ = s.persistDocument(d) }(cur)
		}
		s.mu.Unlock()

		s.recordAudit(AuditEntry{
			ClientName:    clientName,
			Tool:          "docs_read",
			DocID:         doc.ID,
			TargetDisplay: doc.Name,
			RelPath:       doc.RelPath,
			Status:        "ok",
			RedactedCount: red.HitCount,
			Detail:        fmt.Sprintf("自动脱敏 %d 处敏感实体", red.HitCount),
		})
		chunkText := string(runes[start:end])
		redTags, _ := s.redactTagsForMCP(doc.Tags)
		resp := map[string]any{
			"doc_id":         doc.ID,
			"name":           s.redactor.RedactRelPath(doc.Name),
			"virtual_path":   s.redactor.RedactRelPath(doc.RelPath),
			"kind":           doc.Kind,
			"access":         s.ResolveDirAccess(doc.WorkspaceID, doc.RelPath),
			"total_runes":    len(runes),
			"offset":         start,
			"has_more":       end < len(runes),
			"redacted_count": red.HitCount,
			"content":        chunkText,
			"tags":           redTags,
			"note":           s.RedactText(doc.Note).RedactedText,
		}
		if groups := ExtractSameEntityGroups(chunkText); len(groups) > 0 {
			resp["same_entity_groups"] = groups
			resp["entity_group_hint"] = "Tokens sharing a base prefix (e.g. ⟪ORG_001⟫, ⟪ORG_001_001⟫) refer to aliases of the SAME entity; keep each exact token intact on overwrite."
		}
		return resp, false

	case "docs_overwrite_file":
		var args struct {
			DocID          string  `json:"doc_id"`
			WorkspaceID    string  `json:"workspace_id"`
			RelPath        string  `json:"rel_path"`
			Content        *string `json:"content"`
			ContentBase64  string  `json:"content_base64"`
			SourceFilePath string  `json:"source_file_path"`
			UploadID       string  `json:"upload_id"`
			ExpectedSHA256 string  `json:"expected_sha256"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]any{"error": "参数解析失败: " + err.Error()}, true
		}

		docID := strings.TrimSpace(args.DocID)
		workspaceID := strings.TrimSpace(args.WorkspaceID)
		relPath := strings.TrimSpace(args.RelPath)
		if relPath != "" {
			relPath = s.RehydrateText(relPath).RestoredText
		}
		sourcePath := strings.TrimSpace(args.SourceFilePath)
		uploadID := strings.TrimSpace(args.UploadID)
		contentB64 := strings.TrimSpace(args.ContentBase64)
		hasContent := args.Content != nil

		inputModes := 0
		if sourcePath != "" {
			inputModes++
		}
		if uploadID != "" {
			inputModes++
		}
		if contentB64 != "" {
			inputModes++
		}
		if hasContent {
			inputModes++
		}
		if inputModes == 0 {
			return map[string]any{"error": "缺少写入载荷：请提供 source_file_path、upload_id、content 或 content_base64 之一"}, true
		}
		if inputModes > 1 {
			return map[string]any{"error": "source_file_path、upload_id、content_base64、content 每次仅能提供一种输入方式"}, true
		}

		targetPath, err := s.resolveOverwriteTargetPath(docID, workspaceID, relPath)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}

		var payload []byte
		isBinary := false
		transferMode := "content"
		consumedUploadID := ""

		switch {
		case sourcePath != "":
			transferMode = "source_file_path"
			data, _, err := s.readControlledSourceFile(sourcePath, targetPath)
			if err != nil {
				return map[string]any{"error": err.Error()}, true
			}
			payload = data
			isBinary = payloadShouldBeBinary(targetPath, payload)
		case uploadID != "":
			transferMode = "upload_id"
			data, meta, err := s.readStagedMCPUpload(uploadID)
			if err != nil {
				return map[string]any{"error": err.Error()}, true
			}
			if meta.FileName != "" && filepath.Ext(meta.FileName) != "" {
				if err := validateMatchingSourceExtension(meta.FileName, targetPath); err != nil {
					return map[string]any{"error": err.Error()}, true
				}
			}
			payload = data
			isBinary = payloadShouldBeBinary(targetPath, payload)
			consumedUploadID = uploadID
		case contentB64 != "":
			transferMode = "content_base64"
			decoded, err := base64.StdEncoding.DecodeString(stripBase64Whitespace(contentB64))
			if err != nil {
				return map[string]any{"error": "content_base64 解码失败: " + err.Error()}, true
			}
			payload = decoded
			isBinary = true
		default:
			transferMode = "content"
			payload = []byte(*args.Content)
			isBinary = false
		}

		payloadSHA256, err := verifyExpectedSHA256(payload, args.ExpectedSHA256)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		if err := validateOverwritePayloadIntegrity(targetPath, payload); err != nil {
			return map[string]any{"error": err.Error()}, true
		}

		doc, snap, err := s.OverwriteDocumentFile(
			docID,
			workspaceID,
			relPath,
			payload,
			isBinary,
			clientName,
		)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		if consumedUploadID != "" {
			s.deleteStagedMCPUpload(consumedUploadID)
		}
		return map[string]any{
			"ok":              true,
			"doc_id":          doc.ID,
			"virtual_path":    s.redactor.RedactRelPath(doc.RelPath),
			"snapshot_id":     snap.ID,
			"restored_tokens": snap.RestoredTokens,
			"blocked_secrets": snap.BlockedSecrets,
			"after_bytes":     snap.AfterBytes,
			"added_lines":     snap.AddedLines,
			"removed_lines":   snap.RemovedLines,
			"transfer_mode":   transferMode,
			"payload_sha256":  payloadSHA256,
		}, false

	case "docs_update_metadata":
		var args struct {
			DocID string   `json:"doc_id"`
			Tags  []string `json:"tags"`
			Note  *string  `json:"note"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]any{"error": "参数解析失败: " + err.Error()}, true
		}
		docID := strings.TrimSpace(args.DocID)
		if existing, ok := s.GetDocument(docID); ok {
			if s.ResolveDirAccess(existing.WorkspaceID, existing.RelPath) == AccessDeny {
				s.recordAudit(AuditEntry{
					ClientName:    clientName,
					Tool:          "docs_update_metadata",
					DocID:         existing.ID,
					TargetDisplay: existing.Name,
					RelPath:       existing.RelPath,
					Status:        "denied",
					Detail:        "目标文档位于隔离目录，已拦截修改元数据",
				})
				return map[string]any{"error": "该文档位于禁止 Agent 访问的隔离目录"}, true
			}
		}
		var restoredTags []string
		if args.Tags != nil {
			restoredTags = make([]string, len(args.Tags))
			for i, t := range args.Tags {
				restoredTags[i] = s.RehydrateText(t).RestoredText
			}
		}
		var restoredNote *string
		if args.Note != nil {
			v := s.RehydrateText(*args.Note).RestoredText
			restoredNote = &v
		}
		doc, err := s.UpdateMetadata(docID, restoredTags, restoredNote)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		s.recordAudit(AuditEntry{
			ClientName:    clientName,
			Tool:          "docs_update_metadata",
			DocID:         doc.ID,
			TargetDisplay: doc.Name,
			RelPath:       doc.RelPath,
			Status:        "ok",
			Detail:        "已更新本地标签与摘要备注",
		})
		redTags, _ := s.redactTagsForMCP(doc.Tags)
		return map[string]any{"ok": true, "doc_id": doc.ID, "tags": redTags}, false

	case "docs_get_outline":
		var args struct {
			DocID string `json:"doc_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]any{"error": "参数解析失败: " + err.Error()}, true
		}
		doc, ok := s.GetDocument(strings.TrimSpace(args.DocID))
		if !ok {
			return map[string]any{"error": "文档不存在"}, true
		}
		if s.ResolveDirAccess(doc.WorkspaceID, doc.RelPath) == AccessDeny {
			s.recordAudit(AuditEntry{
				ClientName:    clientName,
				Tool:          "docs_get_outline",
				DocID:         doc.ID,
				TargetDisplay: doc.Name,
				RelPath:       doc.RelPath,
				Status:        "denied",
				Detail:        "目标文档位于隔离目录，已拦截访问",
			})
			return map[string]any{"error": "目标文档位于禁止 Agent 访问的隔离目录"}, true
		}
		redOutline := make([]OutlineItem, 0, len(doc.Outline))
		redHits := 0
		for _, item := range doc.Outline {
			r := s.redactor.RedactText(item.Title)
			redHits += r.HitCount
			redOutline = append(redOutline, OutlineItem{Level: item.Level, Title: r.RedactedText})
		}
		redSheets := make([]string, 0, len(doc.SheetNames))
		for _, sh := range doc.SheetNames {
			r := s.redactor.RedactText(sh)
			redHits += r.HitCount
			redSheets = append(redSheets, r.RedactedText)
		}
		redTags, tagHits := s.redactTagsForMCP(doc.Tags)
		redHits += tagHits
		s.recordAudit(AuditEntry{
			ClientName:    clientName,
			Tool:          "docs_get_outline",
			DocID:         doc.ID,
			TargetDisplay: doc.Name,
			RelPath:       doc.RelPath,
			Status:        "ok",
			RedactedCount: redHits,
			Detail:        fmt.Sprintf("返回结构大纲（%d 项）", len(redOutline)),
		})
		return map[string]any{
			"doc_id":       doc.ID,
			"virtual_path": s.redactor.RedactRelPath(doc.RelPath),
			"kind":         doc.Kind,
			"size":         doc.Size,
			"cloud_only":   doc.CloudOnly,
			"page_count":   doc.PageCount,
			"sheet_names":  redSheets,
			"outline":      redOutline,
			"tags":         redTags,
		}, false

	case "docs_list_snapshots":
		var args struct {
			DocID string `json:"doc_id"`
			Limit int    `json:"limit"`
		}
		_ = json.Unmarshal(rawArgs, &args)
		if args.Limit <= 0 || args.Limit > 50 {
			args.Limit = 20
		}
		snaps := s.SnapshotsForDoc(strings.TrimSpace(args.DocID))
		items := make([]map[string]any, 0, min(len(snaps), args.Limit))
		for _, sn := range snaps {
			if s.ResolveDirAccess(sn.WorkspaceID, sn.RelPath) == AccessDeny {
				continue
			}
			items = append(items, map[string]any{
				"snapshot_id":     sn.ID,
				"doc_id":          sn.DocID,
				"virtual_path":    s.redactor.RedactRelPath(sn.RelPath),
				"before_bytes":    sn.BeforeBytes,
				"after_bytes":     sn.AfterBytes,
				"restored_tokens": sn.RestoredTokens,
				"added_lines":     sn.AddedLines,
				"removed_lines":   sn.RemovedLines,
				"client_name":     sn.ClientName,
				"created_at":      sn.CreatedAt,
			})
			if len(items) >= args.Limit {
				break
			}
		}
		return map[string]any{"snapshots": items}, false

	default:
		return map[string]any{"error": "未知 MCP 工具: " + name}, true
	}
}

var (
	lanIPCacheMu sync.Mutex
	lanIPCache   []string
	lanIPCacheAt time.Time
)

const lanIPCacheTTL = 30 * time.Second

// DiscoverLANIPv4s detects active non-loopback IPv4 addresses on this machine,
// placing the default-route physical LAN address first and virtual adapters last.
// Results are cached with a 30s TTL to avoid live UDP dials on frequent status reads.
func DiscoverLANIPv4s() []string {
	lanIPCacheMu.Lock()
	if !lanIPCacheAt.IsZero() && time.Since(lanIPCacheAt) < lanIPCacheTTL {
		out := append([]string(nil), lanIPCache...)
		lanIPCacheMu.Unlock()
		return out
	}
	lanIPCacheMu.Unlock()

	type cand struct {
		ip    string
		score int
	}

	preferred := detectPreferredOutboundIPv4()
	seen := make(map[string]bool)
	var list []cand

	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			ifaceScore := scoreLANInterfaceName(iface.Name)
			for _, a := range addrs {
				var ip net.IP
				switch v := a.(type) {
				case *net.IPNet:
					ip = v.IP
				case *net.IPAddr:
					ip = v.IP
				}
				ip4 := ip.To4()
				if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsLinkLocalMulticast() || ip4.IsUnspecified() {
					continue
				}
				s := ip4.String()
				if seen[s] {
					continue
				}
				seen[s] = true
				score := ifaceScore + scoreLANIPv4(ip4)
				if s == preferred {
					score += 500
				}
				list = append(list, cand{ip: s, score: score})
			}
		}
	}

	if preferred != "" && !seen[preferred] {
		list = append(list, cand{ip: preferred, score: 1000})
	}

	sort.Slice(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		return list[i].ip < list[j].ip
	})

	out := make([]string, 0, len(list))
	for _, c := range list {
		out = append(out, c.ip)
	}

	lanIPCacheMu.Lock()
	lanIPCache = append([]string(nil), out...)
	lanIPCacheAt = time.Now()
	lanIPCacheMu.Unlock()
	return out
}

func detectPreferredOutboundIPv4() string {
	for _, target := range []string{"223.5.5.5:53", "1.1.1.1:53"} {
		conn, err := net.DialTimeout("udp4", target, 120*time.Millisecond)
		if err != nil {
			continue
		}
		addr, ok := conn.LocalAddr().(*net.UDPAddr)
		_ = conn.Close()
		if ok && addr.IP != nil {
			if ip4 := addr.IP.To4(); ip4 != nil && !ip4.IsLoopback() && !ip4.IsLinkLocalUnicast() && !ip4.IsUnspecified() {
				return ip4.String()
			}
		}
	}
	return ""
}

func scoreLANInterfaceName(name string) int {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, virt := range []string{"vethernet", "wsl", "hyper-v", "docker", "vmnet", "vmware", "virtualbox", "vbox", "loopback", "teredo", "isatap", "br-", "virbr"} {
		if strings.Contains(lower, virt) {
			return -200
		}
	}
	for _, vpn := range []string{"tailscale", "zerotier", "wireguard", "wg", "utun", "tun", "tap"} {
		if strings.Contains(lower, vpn) {
			return -40
		}
	}
	for _, phys := range []string{"wi-fi", "wifi", "wlan", "ethernet", "以太网", "本地连接", "en0", "eth0"} {
		if strings.Contains(lower, phys) {
			return 120
		}
	}
	return 40
}

func scoreLANIPv4(ip4 net.IP) int {
	switch {
	case ip4[0] == 192 && ip4[1] == 168:
		return 100
	case ip4[0] == 10:
		return 90
	case ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31:
		return 75
	case ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127:
		return 50
	default:
		return 20
	}
}

// ClientConfigJSON generates ready-to-paste MCP client configuration JSON.
// Supported modes: "stdio", "http" (loopback), "lan" (primary LAN IP).
func (s *Service) ClientConfigJSON(mode string) string {
	st := s.MCPStatus()
	exe := "fancun.exe"
	if p, err := os.Executable(); err == nil && p != "" {
		exe = filepath.Clean(p)
	}
	var payload any
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "http":
		payload = map[string]any{
			"mcpServers": map[string]any{
				"fancun-workdocs": map[string]any{
					"url": st.Endpoint,
					"headers": map[string]string{
						"Authorization": "Bearer " + st.Token,
					},
				},
			},
		}
	case "lan":
		ep := st.LANEndpoint
		if ep == "" {
			ep = fmt.Sprintf("http://<本机局域网IP>:%d/mcp", st.Port)
		}
		payload = map[string]any{
			"mcpServers": map[string]any{
				"fancun-workdocs": map[string]any{
					"url": ep,
					"headers": map[string]string{
						"Authorization": "Bearer " + st.Token,
					},
				},
			},
		}
	default:
		payload = map[string]any{
			"mcpServers": map[string]any{
				"fancun-workdocs": map[string]any{
					"command": exe,
					"args":    []string{"mcp-docs"},
				},
			},
		}
	}
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(payload)
	return strings.TrimRight(buf.String(), "\n")
}

// PingMCPHealth probes the live MCP health endpoint (and LAN IP when enabled) and returns latency in milliseconds.
func (s *Service) PingMCPHealth() (int64, error) {
	st := s.MCPStatus()
	if !st.Running {
		return 0, errors.New("MCP 服务未运行")
	}
	healthURL := fmt.Sprintf("http://127.0.0.1:%d/health", st.Port)
	if st.AllowLAN && st.LANEndpoint != "" {
		if u, err := url.Parse(st.LANEndpoint); err == nil && u.Host != "" {
			healthURL = fmt.Sprintf("http://%s/health", u.Host)
		}
	}
	start := time.Now()
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(healthURL)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return time.Since(start).Milliseconds(), nil
}
