package workdocs

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAstrorderPluginMaterializeManifestAndZIP(t *testing.T) {
	dir := t.TempDir()
	svc := NewServiceWithDir(dir, nil)
	defer svc.Close()

	st := svc.MCPStatus()
	if st.Token == "" {
		t.Fatal("expected generated MCP token")
	}

	// 1. Auto-materialized on startup under <storageDir>/astrorder-plugin/fancun-workdocs/
	pluginDir := svc.AstrorderPluginDir()
	manifestPath := filepath.Join(pluginDir, "plugin.json")
	skillPath := filepath.Join(pluginDir, "skills", "fancun-workdocs", "SKILL.md")

	manifestRaw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read materialized plugin.json: %v", err)
	}
	skillRaw, err := os.ReadFile(skillPath)
	if err != nil {
		t.Fatalf("read materialized SKILL.md: %v", err)
	}

	// Security invariant: plaintext token MUST NEVER appear in plugin.json or SKILL.md
	if strings.Contains(string(manifestRaw), st.Token) {
		t.Fatalf("plaintext MCP token leaked into plugin.json!")
	}
	if strings.Contains(string(skillRaw), st.Token) {
		t.Fatalf("plaintext MCP token leaked into SKILL.md!")
	}

	// Validate strict Astrorder external plugin schema
	var m astrorderPluginManifest
	if err := json.Unmarshal(manifestRaw, &m); err != nil {
		t.Fatalf("unmarshal plugin.json: %v", err)
	}
	if m.SchemaVersion != 1 || m.ID != "fancun-workdocs" || m.Backend.Type != "none" {
		t.Fatalf("unexpected plugin identity/backend: %+v", m)
	}
	if m.Settings.Mode != "schema" || m.Settings.TestEndpoint != "_mcp/test" {
		t.Fatalf("unexpected settings block: %+v", m.Settings)
	}
	permSet := make(map[string]bool, len(m.Permissions))
	for _, p := range m.Permissions {
		permSet[p] = true
	}
	for _, reqPerm := range []string{"network:outbound", "agent:capabilities", "storage:kv", "storage:secrets"} {
		if !permSet[reqPerm] {
			t.Fatalf("missing required permission %q in %v", reqPerm, m.Permissions)
		}
	}

	schemaByKey := make(map[string]astrorderPluginSchemaField)
	for _, f := range m.Settings.Schema {
		schemaByKey[f.Key] = f
	}
	if urlField, ok := schemaByKey["mcp_url"]; !ok || urlField.Type != "string" || !urlField.Required || urlField.DefaultValue != "http://127.0.0.1:18765/mcp" {
		t.Fatalf("unexpected mcp_url schema field: %+v", urlField)
	}
	if tokField, ok := schemaByKey["mcp_token"]; !ok || tokField.Type != "secret" || !tokField.Required || tokField.DefaultValue != "" {
		t.Fatalf("unexpected mcp_token schema field (must never have default_value): %+v", tokField)
	}

	if len(m.Contributes.MCPServers) != 1 {
		t.Fatalf("expected 1 contributed MCP server, got %+v", m.Contributes.MCPServers)
	}
	srv := m.Contributes.MCPServers[0]
	if !reAstrorderSlug.MatchString(srv.Slug) || srv.Slug != "fancun-workdocs" || srv.URL != "${mcp_url}" || srv.Headers["Authorization"] != "Bearer ${mcp_token}" || !srv.RequireAuth || !srv.AutoDispatch {
		t.Fatalf("unexpected contributed MCP server: %+v", srv)
	}
	if len(m.Contributes.AgentSkills) != 1 || m.Contributes.AgentSkills[0] != "skills/fancun-workdocs/SKILL.md" {
		t.Fatalf("unexpected contributed agent_skills: %+v", m.Contributes.AgentSkills)
	}

	// Verify SKILL.md documents all 8 real MCP tools and redaction/isolation rules
	skillStr := string(skillRaw)
	for _, toolName := range []string{
		"docs_list_workspaces", "docs_list_tree", "docs_search", "docs_get_outline",
		"docs_read", "docs_overwrite_file", "docs_list_snapshots", "docs_update_metadata",
		"⟪ORG_001⟫", "⟪SECRET_001⟫", "禁止",
	} {
		if !strings.Contains(skillStr, toolName) {
			t.Fatalf("SKILL.md missing required tool/policy reference %q", toolName)
		}
	}

	// 2. Updating MCP port automatically refreshes materialized plugin.json default_value (still zero token!)
	cfg := svc.MCPConfig()
	cfg.Enabled = false // avoid binding a real port in unit test
	cfg.Port = 19876
	if err := svc.UpdateMCPConfig(cfg); err != nil {
		t.Fatalf("UpdateMCPConfig: %v", err)
	}
	manifestUpdated, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(manifestUpdated), `"default_value": "http://127.0.0.1:19876/mcp"`) {
		t.Fatalf("expected plugin.json refreshed with port 19876:\n%s", string(manifestUpdated))
	}
	if strings.Contains(string(manifestUpdated), st.Token) {
		t.Fatalf("plaintext token leaked into refreshed plugin.json!")
	}

	// 3. Export ZIP archive: clean single-root paths, zero path traversal, zero plaintext token
	zipPath := filepath.Join(dir, AstrorderPluginZIPFilename)
	if err := svc.ExportAstrorderPluginZIP(zipPath); err != nil {
		t.Fatalf("ExportAstrorderPluginZIP: %v", err)
	}
	zipBytes, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(zipBytes, []byte(st.Token)) {
		t.Fatal("plaintext token leaked into exported ZIP bytes!")
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("open exported zip: %v", err)
	}
	zipFiles := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		if strings.Contains(f.Name, "..") || strings.HasPrefix(f.Name, "/") || strings.Contains(f.Name, `\`) {
			t.Fatalf("unsafe zip entry path: %q", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(rc)
		_ = rc.Close()
		if strings.Contains(string(data), st.Token) {
			t.Fatalf("plaintext token leaked inside zip entry %q", f.Name)
		}
		zipFiles[f.Name] = string(data)
	}
	if _, ok := zipFiles["fancun-workdocs/plugin.json"]; !ok {
		t.Fatalf("missing fancun-workdocs/plugin.json in zip: %v", zipFiles)
	}
	if _, ok := zipFiles["fancun-workdocs/skills/fancun-workdocs/SKILL.md"]; !ok {
		t.Fatalf("missing fancun-workdocs/skills/fancun-workdocs/SKILL.md in zip: %v", zipFiles)
	}
}

func TestMCPAstrorderInitializeProbeCompatibility(t *testing.T) {
	svc := NewServiceWithDir(t.TempDir(), nil)
	defer svc.Close()

	st := svc.MCPStatus()
	probeBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"astrorder-plugin-probe","version":"1.0"}}}`

	doProbe := func(remoteAddr, authHeader string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(probeBody))
		req.RemoteAddr = remoteAddr
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		rec := httptest.NewRecorder()
		svc.handleMCPHTTP(rec, req)
		return rec
	}

	// 1. Valid Bearer token without any prior session -> HTTP 200 + JSON-RPC result.serverInfo
	recOK := doProbe("127.0.0.1:51234", "Bearer "+st.Token)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 for valid Astrorder _mcp/test probe, got %d: %s", recOK.Code, recOK.Body.String())
	}
	var rpc struct {
		JSONRPC string `json:"jsonrpc"`
		ID      any    `json:"id"`
		Result  struct {
			ProtocolVersion string `json:"protocolVersion"`
			ServerInfo      struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(recOK.Body.Bytes(), &rpc); err != nil {
		t.Fatalf("invalid JSON-RPC probe response: %v (%s)", err, recOK.Body.String())
	}
	if rpc.JSONRPC != "2.0" || rpc.Result.ProtocolVersion != "2025-03-26" || rpc.Result.ServerInfo.Name != "fancun-workdocs" || rpc.Result.ServerInfo.Version == "" {
		t.Fatalf("unexpected initialize probe payload: %+v", rpc)
	}

	// 2. Case-insensitive Bearer scheme -> HTTP 200
	if recLower := doProbe("127.0.0.1:51235", "bearer "+st.Token); recLower.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 for lowercase bearer scheme, got %d", recLower.Code)
	}

	// 3. Missing Authorization header -> HTTP 401
	if recNoAuth := doProbe("127.0.0.1:51236", ""); recNoAuth.Code != http.StatusUnauthorized {
		t.Fatalf("expected HTTP 401 for missing token, got %d", recNoAuth.Code)
	}

	// 4. Invalid Bearer token -> HTTP 401
	if recBadAuth := doProbe("127.0.0.1:51237", "Bearer fc_mcp_wrong_token"); recBadAuth.Code != http.StatusUnauthorized {
		t.Fatalf("expected HTTP 401 for invalid token, got %d", recBadAuth.Code)
	}

	// 5. Remote LAN probe: 403 when AllowLAN=false; 200 with valid token and 401 with bad token when AllowLAN=true
	if recLANOff := doProbe("192.168.1.99:51238", "Bearer "+st.Token); recLANOff.Code != http.StatusForbidden {
		t.Fatalf("expected HTTP 403 from remote IP when AllowLAN=false, got %d", recLANOff.Code)
	}
	cfg := svc.MCPConfig()
	cfg.Enabled = false
	cfg.AllowLAN = true
	if err := svc.UpdateMCPConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if recLANOK := doProbe("192.168.1.99:51239", "Bearer "+st.Token); recLANOK.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 from remote IP with valid token when AllowLAN=true, got %d", recLANOK.Code)
	}
	if recLAN401 := doProbe("192.168.1.99:51240", "Bearer wrong"); recLAN401.Code != http.StatusUnauthorized {
		t.Fatalf("expected HTTP 401 from remote IP with bad token when AllowLAN=true, got %d", recLAN401.Code)
	}
}

func TestAnalyticsSummaryAndTrend(t *testing.T) {
	wsDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(wsDir, "方案.md"), []byte("# 方案\n客户：某核心金融科技部\n手机号 13800138000"), 0o644)
	_ = os.WriteFile(filepath.Join(wsDir, "台账.csv"), []byte("名称,值\nA,1\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(wsDir, "09_账号与凭证"), 0o755)
	_ = os.WriteFile(filepath.Join(wsDir, "09_账号与凭证", "secret.txt"), []byte("admin qweasdf@23412"), 0o644)

	svc := NewServiceWithDir(t.TempDir(), nil)
	defer svc.Close()
	ws, err := svc.AddWorkspace(wsDir, "工作区")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = svc.SetDirPolicy(ws.ID, "09_账号与凭证", AccessDeny)
	_, _ = svc.AddRedactionEntry("某核心金融科技部", CatOrg, true)

	// Trigger real MCP calls (list_tree, read, denied read)
	treeArgs, _ := json.Marshal(map[string]any{"workspace_id": ws.ID})
	_, _ = svc.callMCPTool("docs_list_tree", treeArgs, "Astrorder")

	var mdDocID, denyDocID string
	for _, h := range svc.ListDocuments(ListFilter{WorkspaceID: ws.ID}) {
		if h.Doc.Name == "方案.md" {
			mdDocID = h.Doc.ID
		} else if h.Doc.Name == "secret.txt" {
			denyDocID = h.Doc.ID
		}
	}
	readArgs, _ := json.Marshal(map[string]any{"doc_id": mdDocID})
	_, _ = svc.callMCPTool("docs_read", readArgs, "Astrorder")
	_, _ = svc.callMCPTool("docs_read", readArgs, "Astrorder")
	denyArgs, _ := json.Marshal(map[string]any{"doc_id": denyDocID})
	_, _ = svc.callMCPTool("docs_read", denyArgs, "RemoteBot")

	an := svc.Analytics("7d")
	if len(an.Daily7) != 7 || an.Daily7[6].DateLabel != "今日" || an.Daily7[6].Calls < 4 {
		t.Fatalf("unexpected 7-day trend buckets: %+v", an.Daily7)
	}
	if an.TotalDocs != 3 || an.DeniedDirCount != 1 || an.DictCount != 1 {
		t.Fatalf("unexpected library/privacy posture: docs=%d deniedDirs=%d dict=%d", an.TotalDocs, an.DeniedDirCount, an.DictCount)
	}
	if an.ReadCalls < 3 || an.DeniedCalls < 1 || an.RedactedEntities < 4 {
		t.Fatalf("unexpected call/redaction counts: %+v", an)
	}
	if len(an.Tools) < 2 || len(an.Clients) < 2 || len(an.Kinds) < 2 {
		t.Fatalf("expected populated tools/clients/kinds: tools=%+v clients=%+v kinds=%+v", an.Tools, an.Clients, an.Kinds)
	}
	if len(an.TopReadDocs) != 1 || an.TopReadDocs[0].Name != "方案.md" || an.TopReadDocs[0].MCPReadCount != 2 {
		t.Fatalf("unexpected top read docs: %+v", an.TopReadDocs)
	}
}
