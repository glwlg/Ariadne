package workdocs

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildTestDOCXBytes(t *testing.T, bodyText string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
</Types>`,
		"_rels/.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>`,
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>` + bodyText + `</w:t></w:r></w:p></w:body></w:document>`,
	}
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func readZipEntryText(t *testing.T, raw []byte, name string) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	for _, f := range zr.File {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				t.Fatalf("open entry %s: %v", name, err)
			}
			data, _ := io.ReadAll(rc)
			_ = rc.Close()
			return string(data)
		}
	}
	t.Fatalf("zip entry %s not found", name)
	return ""
}

func callOverwriteTool(t *testing.T, svc *Service, args map[string]any) (map[string]any, bool) {
	t.Helper()
	rawArgs, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	res, isErr := svc.callMCPTool("docs_overwrite_file", rawArgs, "test-agent")
	m, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("unexpected tool result type %T", res)
	}
	return m, isErr
}

func TestTranslateControlledSourcePath(t *testing.T) {
	got, wslInternal := translateControlledSourcePath(`/mnt/c/Users/demo/out.docx`, true)
	if wslInternal || got != `C:\Users\demo\out.docx` {
		t.Fatalf("expected C:\\Users\\demo\\out.docx, got %q (wslInternal=%v)", got, wslInternal)
	}
	got, wslInternal = translateControlledSourcePath(`"file:///D:/work/plan.xlsx"`, true)
	if wslInternal || got != `D:/work/plan.xlsx` {
		t.Fatalf("expected D:/work/plan.xlsx, got %q (wslInternal=%v)", got, wslInternal)
	}
	_, wslInternal = translateControlledSourcePath(`/tmp/out.docx`, true)
	if !wslInternal {
		t.Fatal("expected /tmp/out.docx on Windows to be flagged as WSL-internal path")
	}
	got, wslInternal = translateControlledSourcePath(`/tmp/out.docx`, false)
	if wslInternal || got != `/tmp/out.docx` {
		t.Fatalf("expected /tmp/out.docx on Linux, got %q (wslInternal=%v)", got, wslInternal)
	}
}

func TestMCPOverwriteViaSourceFilePathAndGuardrails(t *testing.T) {
	storageDir := t.TempDir()
	wsDir := t.TempDir()
	outDir := t.TempDir()

	svc := NewServiceWithDir(storageDir, nil)
	defer svc.Close()

	cfg := svc.MCPConfig()
	cfg.Enabled = false
	cfg.AllowOverwrite = true
	if err := svc.UpdateMCPConfig(cfg); err != nil {
		t.Fatalf("UpdateMCPConfig: %v", err)
	}

	entry, err := svc.AddRedactionEntryWithOptions("星海科技有限公司", CatOrg, "", "personal", true)
	if err != nil {
		t.Fatalf("AddRedactionEntry: %v", err)
	}

	// Create initial docx inside workspace and index it.
	targetPath := filepath.Join(wsDir, "proposal.docx")
	initialDocx := buildTestDOCXBytes(t, "初始版本：星海科技有限公司")
	if err := os.WriteFile(targetPath, initialDocx, 0o644); err != nil {
		t.Fatal(err)
	}
	// Also create a denied folder with a secret docx.
	deniedDir := filepath.Join(wsDir, "09_secret_vault")
	if err := os.MkdirAll(deniedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	deniedDocxPath := filepath.Join(deniedDir, "creds.docx")
	if err := os.WriteFile(deniedDocxPath, buildTestDOCXBytes(t, "绝密口令"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := svc.AddWorkspace(wsDir, "测试工作区")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	if _, err := svc.SetDirPolicy(ws.ID, "09_secret_vault", AccessDeny); err != nil {
		t.Fatalf("SetDirPolicy: %v", err)
	}
	docs := svc.ListDocuments(ListFilter{WorkspaceID: ws.ID})
	var docID string
	for _, d := range docs {
		if d.Doc.RelPath == "proposal.docx" {
			docID = d.Doc.ID
			break
		}
	}
	if docID == "" {
		t.Fatal("failed to index proposal.docx")
	}

	// 1. Happy path: overwrite .docx using source_file_path + expected_sha256 + token restoration.
	revisedDocx := buildTestDOCXBytes(t, "修订第二版："+entry.Token+" 正式架构方案")
	srcPath := filepath.Join(outDir, "revised.docx")
	if err := os.WriteFile(srcPath, revisedDocx, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(revisedDocx)
	expectedHash := hex.EncodeToString(sum[:])

	res, isErr := callOverwriteTool(t, svc, map[string]any{
		"doc_id":           docID,
		"source_file_path": srcPath,
		"expected_sha256":  expectedHash,
	})
	if isErr {
		t.Fatalf("expected overwrite via source_file_path to succeed, got error: %v", res)
	}
	if res["transfer_mode"] != "source_file_path" || res["payload_sha256"] != expectedHash {
		t.Fatalf("unexpected metadata: %+v", res)
	}
	if restored, _ := res["restored_tokens"].(int); restored < 1 {
		t.Fatalf("expected token restored inside .docx, got %+v", res)
	}
	diskBytes, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	xmlText := readZipEntryText(t, diskBytes, "word/document.xml")
	if !strings.Contains(xmlText, "修订第二版：星海科技有限公司 正式架构方案") {
		t.Fatalf("expected restored plaintext in word/document.xml, got: %s", xmlText)
	}

	// 2. Checksum mismatch must fail closed without touching target.
	res, isErr = callOverwriteTool(t, svc, map[string]any{
		"doc_id":           docID,
		"source_file_path": srcPath,
		"expected_sha256":  strings.Repeat("0", 64),
	})
	if !isErr || !strings.Contains(res["error"].(string), "字节校验失败") {
		t.Fatalf("expected checksum mismatch error, got isErr=%v res=%v", isErr, res)
	}

	// 3. Extension mismatch must fail closed.
	wrongExtPath := filepath.Join(outDir, "fake.txt")
	_ = os.WriteFile(wrongExtPath, []byte("hello"), 0o644)
	res, isErr = callOverwriteTool(t, svc, map[string]any{
		"doc_id":           docID,
		"source_file_path": wrongExtPath,
	})
	if !isErr || !strings.Contains(res["error"].(string), "扩展名") {
		t.Fatalf("expected extension mismatch rejection, got isErr=%v res=%v", isErr, res)
	}

	// 4. Corrupt ZIP container pretending to be .docx must fail closed.
	corruptDocx := filepath.Join(outDir, "corrupt.docx")
	_ = os.WriteFile(corruptDocx, []byte("NOT A VALID ZIP ARCHIVE"), 0o644)
	res, isErr = callOverwriteTool(t, svc, map[string]any{
		"doc_id":           docID,
		"source_file_path": corruptDocx,
	})
	if !isErr || !strings.Contains(res["error"].(string), "ZIP") {
		t.Fatalf("expected corrupt OOXML rejection, got isErr=%v res=%v", isErr, res)
	}

	// 5. Security guardrail: reading from Fancun storageDir (vault/db dir) MUST be blocked even with matching extension!
	internalTrap := filepath.Join(storageDir, "trap.docx")
	_ = os.WriteFile(internalTrap, revisedDocx, 0o644)
	res, isErr = callOverwriteTool(t, svc, map[string]any{
		"doc_id":           docID,
		"source_file_path": internalTrap,
	})
	if !isErr || !strings.Contains(res["error"].(string), "内部数据目录") {
		t.Fatalf("expected storageDir source rejection, got isErr=%v res=%v", isErr, res)
	}

	// 6. Security guardrail: reading from AccessDeny workspace directory MUST be blocked!
	res, isErr = callOverwriteTool(t, svc, map[string]any{
		"doc_id":           docID,
		"source_file_path": deniedDocxPath,
	})
	if !isErr || !strings.Contains(res["error"].(string), "隔离目录") {
		t.Fatalf("expected AccessDeny source rejection, got isErr=%v res=%v", isErr, res)
	}

	// 7. Reject ambiguous multi-input payloads and missing payloads.
	res, isErr = callOverwriteTool(t, svc, map[string]any{
		"doc_id":           docID,
		"source_file_path": srcPath,
		"content_base64":   base64.StdEncoding.EncodeToString(revisedDocx),
	})
	if !isErr {
		t.Fatalf("expected multi-input rejection, got %v", res)
	}
	res, isErr = callOverwriteTool(t, svc, map[string]any{
		"doc_id": docID,
	})
	if !isErr {
		t.Fatalf("expected missing payload rejection, got %v", res)
	}
}

func TestMCPUploadEndpointAndOverwriteViaUploadID(t *testing.T) {
	storageDir := t.TempDir()
	wsDir := t.TempDir()

	svc := NewServiceWithDir(storageDir, nil)
	defer svc.Close()

	cfg := svc.MCPConfig()
	cfg.Enabled = false
	cfg.AllowOverwrite = true
	if err := svc.UpdateMCPConfig(cfg); err != nil {
		t.Fatalf("UpdateMCPConfig: %v", err)
	}
	token := svc.MCPStatus().Token

	entry, err := svc.AddRedactionEntryWithOptions("清风数据集团", CatOrg, "", "personal", true)
	if err != nil {
		t.Fatal(err)
	}

	ws, err := svc.AddWorkspace(wsDir, "上传测试")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Unauthorized request to /mcp/upload must return 401.
	docxBytes := buildTestDOCXBytes(t, "上传通道验证："+entry.Token)
	req := httptest.NewRequest(http.MethodPost, "/mcp/upload?filename=spec.docx", bytes.NewReader(docxBytes))
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	svc.handleMCPUpload(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 2. Authorized raw binary upload succeeds and returns upload_id + sha256.
	req = httptest.NewRequest(http.MethodPost, "/mcp/upload?filename=spec.docx", bytes.NewReader(docxBytes))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/octet-stream")
	rec = httptest.NewRecorder()
	svc.handleMCPUpload(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on upload, got %d (%s)", rec.Code, rec.Body.String())
	}
	var upResp struct {
		OK       bool   `json:"ok"`
		UploadID string `json:"upload_id"`
		Size     int64  `json:"size"`
		SHA256   string `json:"sha256"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &upResp); err != nil {
		t.Fatalf("unmarshal upload response: %v", err)
	}
	if !upResp.OK || !reValidUploadID.MatchString(upResp.UploadID) || upResp.Size != int64(len(docxBytes)) {
		t.Fatalf("unexpected upload response: %+v", upResp)
	}

	// 3. Overwrite via upload_id + expected_sha256 creates/overwrites target .docx and restores token.
	res, isErr := callOverwriteTool(t, svc, map[string]any{
		"workspace_id":    ws.ID,
		"rel_path":        "docs/spec.docx",
		"upload_id":       upResp.UploadID,
		"expected_sha256": upResp.SHA256,
	})
	if isErr {
		t.Fatalf("expected upload_id overwrite to succeed, got: %v", res)
	}
	if res["transfer_mode"] != "upload_id" || res["payload_sha256"] != upResp.SHA256 {
		t.Fatalf("unexpected overwrite response: %+v", res)
	}
	written, err := os.ReadFile(filepath.Join(wsDir, "docs", "spec.docx"))
	if err != nil {
		t.Fatal(err)
	}
	xmlText := readZipEntryText(t, written, "word/document.xml")
	if !strings.Contains(xmlText, "上传通道验证：清风数据集团") {
		t.Fatalf("expected restored token in uploaded docx, got: %s", xmlText)
	}

	// 4. Staged upload is single-use and cleaned up after successful overwrite.
	res, isErr = callOverwriteTool(t, svc, map[string]any{
		"workspace_id": ws.ID,
		"rel_path":     "docs/spec.docx",
		"upload_id":    upResp.UploadID,
	})
	if !isErr {
		t.Fatalf("expected consumed upload_id to fail on reuse, got %v", res)
	}

	// 5. Multipart form upload also works seamlessly.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "notes.md")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("# 纪要\n客户：" + entry.Token + "\n"))
	_ = mw.Close()

	req = httptest.NewRequest(http.MethodPost, "/mcp/upload", &body)
	req.RemoteAddr = "127.0.0.1:54322"
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	svc.handleMCPUpload(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on multipart upload, got %d (%s)", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &upResp); err != nil {
		t.Fatal(err)
	}
	res, isErr = callOverwriteTool(t, svc, map[string]any{
		"workspace_id":    ws.ID,
		"rel_path":        "docs/notes.md",
		"upload_id":       upResp.UploadID,
		"expected_sha256": upResp.SHA256,
	})
	if isErr {
		t.Fatalf("multipart upload_id overwrite failed: %v", res)
	}
	mdBytes, err := os.ReadFile(filepath.Join(wsDir, "docs", "notes.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mdBytes), "客户：清风数据集团") {
		t.Fatalf("expected restored markdown plaintext, got: %s", string(mdBytes))
	}
}
