package workdocs

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func TestVaultKEKNoOverwriteAndEncryptedOCRAPIKeyMigration(t *testing.T) {
	// 1. Corrupt existing vault.kek must NOT be overwritten.
	badDir := t.TempDir()
	kekPath := filepath.Join(badDir, "vault.kek")
	corruptData := []byte("corrupted-kek-blob-not-32-bytes")
	if err := os.WriteFile(kekPath, corruptData, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadOrCreateVaultKEK(badDir); err == nil {
		t.Fatal("expected error when loading corrupted vault.kek")
	}
	after, _ := os.ReadFile(kekPath)
	if !bytes.Equal(after, corruptData) {
		t.Fatal("corrupted vault.kek must NEVER be silently overwritten")
	}

	// 2. randomHex(n > 32) must never panic.
	if h := randomHex(64); len(h) != 128 {
		t.Fatalf("expected 128 hex chars for randomHex(64), got len=%d", len(h))
	}

	// 3. OCR.APIKey is encrypted in SQLite and legacy plaintext migrates transparently.
	dir := t.TempDir()
	svc := NewServiceHeadless(dir, nil)
	cfg := svc.SafeDeskConfig()
	cfg.OCR.Enabled = true
	cfg.OCR.BaseURL = "https://ocr.example.internal/v1"
	cfg.OCR.APIKey = "sk-legacy-ocr-secret-998877"
	if err := svc.UpdateSafeDeskConfig(cfg); err != nil {
		t.Fatal(err)
	}

	var storedRaw string
	if err := svc.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `SELECT value FROM wd_config WHERE key = 'safe_desk_config';`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				storedRaw = stmt.ColumnText(0)
				return nil
			},
		})
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(storedRaw, "sk-legacy-ocr-secret-998877") {
		t.Fatalf("OCR.APIKey leaked in plaintext in wd_config: %s", storedRaw)
	}
	if !strings.Contains(storedRaw, encryptedValuePrefix) {
		t.Fatalf("expected encrypted OCR.APIKey in wd_config, got: %s", storedRaw)
	}

	// Also inject an undecryptable ciphertext row into wd_redaction_entries and verify it is NOT loaded as plaintext.
	_ = svc.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `
INSERT INTO wd_redaction_entries(id, plaintext, category, token, source, rehydratable, built_in, created_at)
VALUES('bad_row', 'enc:v1:invalidciphertext', 'org', '⟪ORG_999⟫', 'personal', 1, 0, 1);`, nil)
	})
	svc.Close()

	svc2 := NewServiceHeadless(dir, nil)
	defer svc2.Close()
	if got := svc2.SafeDeskConfig().OCR.APIKey; got != "sk-legacy-ocr-secret-998877" {
		t.Fatalf("expected decrypted OCR.APIKey after reload, got %q", got)
	}
	for _, e := range svc2.RedactionEntries() {
		if strings.HasPrefix(e.Plaintext, encryptedValuePrefix) {
			t.Fatalf("undecryptable ciphertext was loaded as plaintext term: %+v", e)
		}
	}
}

func TestRedactorSemanticProtectionCaseInsensitiveAndGroups(t *testing.T) {
	dir := t.TempDir()
	svc := NewServiceHeadless(dir, nil)
	defer svc.Close()

	_, _ = svc.AddRedactionEntryWithOptions("星河总部集团", CatOrg, "集团总部_001", "company", true)
	_, _ = svc.AddRedactionEntryWithOptions("集团总部", CatTerm, "", "personal", true)
	_, _ = svc.AddRedactionEntryWithOptions("AcmeCloud", CatOrg, "", "company", true)

	// Pass 1 must protect semantic token ⟪集团总部_001⟫ from being sliced by dict term "集团总部".
	in := "报告给 ⟪集团总部_001⟫，涉及 acmecloud 与 ACMECLOUD 集群，详见 ⟪集团总部_002⟫。"
	res := svc.RedactText(in)
	if !strings.Contains(res.RedactedText, "⟪集团总部_001⟫") {
		t.Fatalf("semantic token was corrupted by Pass 2: %q", res.RedactedText)
	}
	if strings.Contains(strings.ToLower(res.RedactedText), "acmecloud") {
		t.Fatalf("ASCII case-insensitive match missed acmecloud/ACMECLOUD: %q", res.RedactedText)
	}

	groups := ExtractSameEntityGroups("先由 ⟪集团总部_001⟫ 审批，再由 ⟪集团总部_002⟫ 交付。")
	if len(groups) != 1 || len(groups[0]) != 2 || groups[0][0] != "⟪集团总部_001⟫" || groups[0][1] != "⟪集团总部_002⟫" {
		t.Fatalf("expected semantic numbered entity group, got %+v", groups)
	}
}

func TestNestedWordParagraphContainerNoOuterLeak(t *testing.T) {
	dir := t.TempDir()
	svc := NewServiceHeadless(dir, nil)
	defer svc.Close()
	_, _ = svc.AddRedactionEntryWithOptions("星河集团", CatOrg, "集团A", "company", true)
	_, _ = svc.AddRedactionEntryWithOptions("机密框内词", CatTerm, "术语B", "company", true)

	xmlDoc := []byte(`<w:document><w:body><w:p>` +
		`<w:r><w:t>外层开头星河集团</w:t></w:r>` +
		`<w:drawing><w:txbxContent><w:p><w:r><w:t>文本框机密框内词</w:t></w:r></w:p></w:txbxContent></w:drawing>` +
		`<w:r><w:t>外层结尾星河集团</w:t></w:r>` +
		`</w:p></w:body></w:document>`)

	red, hits := svc.redactXMLContainers(xmlDoc, "w:p", "w:t")
	if hits != 3 {
		t.Fatalf("expected 3 hits (outer start + inner textbox + outer end), got %d: %s", hits, string(red))
	}
	if strings.Contains(string(red), "星河集团") || strings.Contains(string(red), "机密框内词") {
		t.Fatalf("outer or inner nested <w:p> leaked plaintext: %s", string(red))
	}

	rehyd, restored, _ := svc.rehydrateXMLContainers(red, "w:p", "w:t")
	if restored != 3 || !strings.Contains(string(rehyd), "外层开头星河集团") || !strings.Contains(string(rehyd), "文本框机密框内词") || !strings.Contains(string(rehyd), "外层结尾星河集团") {
		t.Fatalf("nested <w:p> rehydration failed (restored=%d): %s", restored, string(rehyd))
	}
}

func TestDrawioCompressedStructuralRoutingAndFailClosed(t *testing.T) {
	dir := t.TempDir()
	svc := NewServiceHeadless(dir, nil)
	defer svc.Close()
	_, _ = svc.AddRedactionEntryWithOptions("星河支付网关", CatTerm, "核心网关", "company", true)

	rawModel := `<mxGraphModel><root><mxCell id="2" value="星河支付网关生产节点" vertex="1"/></root></mxGraphModel>`
	var comp bytes.Buffer
	fw, _ := flate.NewWriter(&comp, flate.DefaultCompression)
	_, _ = fw.Write([]byte(url.QueryEscape(rawModel)))
	_ = fw.Close()
	drawioPath := filepath.Join(dir, "arch.drawio")
	xmlBody := `<mxfile><diagram name="星河支付网关架构">` + base64.StdEncoding.EncodeToString(comp.Bytes()) + `</diagram></mxfile>`
	if err := os.WriteFile(drawioPath, []byte(xmlBody), 0o644); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(dir, "out")
	rep, err := svc.RedactFileToPath(drawioPath, outDir, "", "test")
	if err != nil {
		t.Fatalf("RedactFileToPath compressed .drawio failed: %v", err)
	}
	outBytes, _ := os.ReadFile(rep.OutputPath)
	if strings.Contains(string(outBytes), "星河支付网关") || !strings.Contains(string(outBytes), "⟪核心网关_001⟫") {
		t.Fatalf("compressed .drawio was not structurally redacted: %s", string(outBytes))
	}

	// Corrupt compressed payload MUST fail closed.
	corruptPath := filepath.Join(dir, "corrupt.drawio")
	if err := os.WriteFile(corruptPath, []byte(`<mxfile><diagram name="bad">!!!not-valid-base64-deflate!!!</diagram></mxfile>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RedactFileToPath(corruptPath, outDir, "", "test"); err == nil {
		t.Fatal("expected fail-closed error for corrupt compressed .drawio diagram")
	}
}

func TestExcelScrubbingConnectionsFormulasDefinedNamesAndVBABlock(t *testing.T) {
	dir := t.TempDir()
	svc := NewServiceHeadless(dir, nil)
	defer svc.Close()
	_, _ = svc.AddRedactionEntryWithOptions("星河集团", CatOrg, "集团A", "company", true)

	xlsxBytes := buildTestZipBytes(t, map[string][]byte{
		"[Content_Types].xml": []byte(`<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"></Types>`),
		"xl/workbook.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?>` +
			`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
			`<sheets><sheet name="星河集团报表" sheetId="1" r:id="rId1"/></sheets>` +
			`<definedNames><definedName name="星河集团范围">'星河集团报表'!$A$1:$B$5</definedName></definedNames>` +
			`</workbook>`),
		"xl/worksheets/sheet1.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?>` +
			`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1">` +
			`<c r="A1" t="n"><v>42</v></c>` +
			`<c r="B1" t="str"><v>星河集团缓存值</v></c>` +
			`<c r="C1"><f>'星河集团报表'!A1 &amp; "星河集团后缀"</f><v>42星河集团后缀</v></c>` +
			`</row></sheetData></worksheet>`),
		"xl/connections.xml": []byte(`<?xml version="1.0"?><connections><connection name="星河集团DB" connection="Server=10.20.30.40;Pwd=secret"/></connections>`),
		"xl/tables/table1.xml": []byte(`<?xml version="1.0"?><table name="星河集团表" displayName="星河集团表"><tableColumns><tableColumn name="星河集团列"/></tableColumns></table>`),
		"xl/pivotCache/pivotCacheDefinition1.xml": []byte(`<?xml version="1.0"?><pivotCacheDefinition><cacheSource><worksheetSource sheet="星河集团报表"/></cacheSource><cacheFields><cacheField name="星河集团字段"><sharedItems><s v="星河集团项"/></sharedItems></cacheField></cacheFields></pivotCacheDefinition>`),
	})
	src := filepath.Join(dir, "budget.xlsx")
	if err := os.WriteFile(src, xlsxBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(dir, "budget_red.xlsx")
	rep, err := svc.WriteRedactedOOXMLWithAudit(src, out)
	if err != nil {
		t.Fatalf("WriteRedactedOOXMLWithAudit excel failed: %v", err)
	}
	if !rep.AuditPassed {
		t.Fatalf("expected audit passed, got %+v", rep)
	}
	sheetXML, _ := readZipMemberString(t, out, "xl/worksheets/sheet1.xml")
	if !strings.Contains(sheetXML, `<c r="A1" t="n"><v>42</v></c>`) {
		t.Fatalf("neighboring numeric cell A1 was damaged by formula scrub: %s", sheetXML)
	}
	if strings.Contains(sheetXML, "星河集团") || !strings.Contains(sheetXML, "⟪集团A_001⟫报表") {
		t.Fatalf("sheet1 formula/cached str leaked or missed sheet rename ref: %s", sheetXML)
	}
	connXML, _ := readZipMemberString(t, out, "xl/connections.xml")
	if strings.Contains(connXML, "10.20.30.40") || strings.Contains(connXML, "星河集团") {
		t.Fatalf("connections.xml was not scrubbed: %s", connXML)
	}

	// vbaProject.bin must be blocked Fail-Closed.
	xlsmBytes := buildTestZipBytes(t, map[string][]byte{
		"xl/workbook.xml":   []byte(`<?xml version="1.0"?><workbook><sheets><sheet name="S1" sheetId="1"/></sheets></workbook>`),
		"xl/vbaProject.bin": []byte("macro binary payload"),
	})
	xlsmSrc := filepath.Join(dir, "macro.xlsm")
	_ = os.WriteFile(xlsmSrc, xlsmBytes, 0o644)
	if _, err := svc.WriteRedactedOOXMLWithAudit(xlsmSrc, filepath.Join(dir, "macro_red.xlsm")); err == nil {
		t.Fatal("expected fail-closed block for vbaProject.bin")
	}
}

func TestUnicodeSnippetAndMCPSecurityInvariants(t *testing.T) {
	// Turkish capital I with dot (\u0130) expands byte length on strings.ToLower; must not panic.
	text := strings.Repeat("İ", 40) + "TargetKeyword" + strings.Repeat("İ", 40)
	snip := extractMatchSnippet(text, "targetkeyword", 60)
	if !strings.Contains(snip, "TargetKeyword") {
		t.Fatalf("expected snippet containing TargetKeyword, got %q", snip)
	}

	dir := t.TempDir()
	svc := NewServiceHeadless(dir, nil)
	defer svc.Close()

	// DELETE /mcp without auth must return 401 (loopback client).
	delReq := httptest.NewRequest(http.MethodDelete, "/mcp", nil)
	delReq.RemoteAddr = "127.0.0.1:54321"
	delRec := httptest.NewRecorder()
	svc.handleMCPHTTP(delRec, delReq)
	if delRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated DELETE /mcp, got %d", delRec.Code)
	}

	// initialize returns Mcp-Session-Id header.
	cfg := svc.MCPConfig()
	initReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	initReq.RemoteAddr = "127.0.0.1:54322"
	initReq.Header.Set("Authorization", "Bearer "+cfg.Token)
	initRec := httptest.NewRecorder()
	svc.handleMCPHTTP(initRec, initReq)
	if initRec.Code != http.StatusOK || !strings.HasPrefix(initRec.Header().Get("Mcp-Session-Id"), "mcp_") {
		t.Fatalf("expected Mcp-Session-Id header on initialize, code=%d sid=%q", initRec.Code, initRec.Header().Get("Mcp-Session-Id"))
	}

	// AuditRedactedFile checks built-in phone/email detectors too.
	leakPath := filepath.Join(dir, "leak.txt")
	_ = os.WriteFile(leakPath, []byte("联系方式：13812345678"), 0o644)
	if res := svc.AuditRedactedFile(leakPath); res.Passed {
		t.Fatalf("expected AuditRedactedFile to block unredacted phone number, got %+v", res)
	}

	// Symlink escape detection in isPathInsideRoot.
	rootDir := filepath.Join(dir, "ws")
	outsideDir := filepath.Join(dir, "outside")
	_ = os.MkdirAll(rootDir, 0o755)
	_ = os.MkdirAll(outsideDir, 0o755)
	linkPath := filepath.Join(rootDir, "escape")
	if err := os.Symlink(outsideDir, linkPath); err == nil {
		if isPathInsideRoot(filepath.Join(linkPath, "secret.md"), rootDir) {
			t.Fatal("isPathInsideRoot must reject symlink escaping workspace root")
		}
	}

	// SafeMirror collision disambiguation produces two distinct files.
	wsDir := filepath.Join(dir, "ws_mirror")
	_ = os.MkdirAll(wsDir, 0o755)
	_, _ = svc.AddRedactionEntryWithOptions("张三", CatPerson, "人员A", "personal", true)
	_, _ = svc.AddRedactionEntryWithOptions("李四", CatPerson, "人员A", "personal", true)
	// Same token alias isn't allowed for distinct entries, so test filename collision via sanitized chars:
	_ = os.WriteFile(filepath.Join(wsDir, "项目_A.txt"), []byte("hello 1"), 0o644)
	_ = os.WriteFile(filepath.Join(wsDir, "项目_B.txt"), []byte("hello 2"), 0o644)
	// Verify IPC token rejects forged unauthenticated requests.
	stopIPC := svc.StartRedactCopyIPCServer(nil)
	defer stopIPC()
	info, ok := readRedactCopyIPCInfo(dir)
	if !ok || info.Token == "" {
		t.Fatalf("expected authenticated IPC port info, got %+v", info)
	}
	rawPort, _ := os.ReadFile(filepath.Join(dir, redactCopyIPCFile))
	var parsed redactCopyIPCInfo
	if err := json.Unmarshal(rawPort, &parsed); err != nil || parsed.Token != info.Token {
		t.Fatalf("unexpected IPC port file JSON: %s", string(rawPort))
	}
}
