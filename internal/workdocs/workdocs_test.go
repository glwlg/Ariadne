package workdocs

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func createTestDOCX(t *testing.T, path string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	docXML := `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>1. 建设背景与风险盘点</w:t></w:r></w:p>
    <w:p><w:r><w:t>面向某核心金融科技部的开放数据服务，网关 api.prod.internal (10.20.30.40) 由路炜负责。</w:t></w:r></w:p>
    <w:tbl>
      <w:tr><w:tc><w:p><w:r><w:t>鉴权层级</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>负责人</w:t></w:r></w:p></w:tc></w:tr>
      <w:tr><w:tc><w:p><w:r><w:t>接口网关</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>路炜</w:t></w:r></w:p></w:tc></w:tr>
    </w:tbl>
  </w:body>
</w:document>`
	if _, err := w.Write([]byte(docXML)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestVersionStemAndDOCXExtractionAndCloudOnlySkip(t *testing.T) {
	g1, l1 := ParseVersionStem("数据API防越权保障成果说明-1.0.docx")
	g2, l2 := ParseVersionStem("数据API防越权保障成果说明-0.9.docx")
	g3, l3 := ParseVersionStem("数据API防越权保障成果说明-终版.docx")
	if g1 != g2 || g2 != g3 {
		t.Fatalf("expected identical version group keys, got %q / %q / %q", g1, g2, g3)
	}
	if l1 != "1.0" || l2 != "0.9" || l3 != "终版" {
		t.Fatalf("unexpected version labels: %q / %q / %q", l1, l2, l3)
	}

	wsDir := t.TempDir()
	docxPath := filepath.Join(wsDir, "项目", "中后台架构", "2. 数据中台", "02_技术方案", "数据API防越权保障成果说明-1.0.docx")
	createTestDOCX(t, docxPath)
	cloudPath := filepath.Join(wsDir, "项目", "中后台架构", "2. 数据中台", "02_技术方案", "历史归档方案-2025.docx")
	if err := os.WriteFile(cloudPath, []byte("not a valid zip and should never be opened"), 0o644); err != nil {
		t.Fatal(err)
	}

	cloudOnlyProbeHook = func(p string, _ os.FileInfo) (bool, bool) {
		return strings.HasSuffix(p, "历史归档方案-2025.docx"), true
	}
	defer func() { cloudOnlyProbeHook = nil }()

	svc := NewServiceWithDir(t.TempDir(), nil)
	defer svc.Close()
	ws, err := svc.AddWorkspace(wsDir, "工作")
	if err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	if ws.DocCount != 2 {
		t.Fatalf("expected 2 docs indexed, got %d", ws.DocCount)
	}

	hits := svc.ListDocuments(ListFilter{WorkspaceID: ws.ID, Query: "防越权 10.20"})
	if len(hits) != 1 || !strings.Contains(hits[0].Doc.ExtractedText, "api.prod.internal") {
		t.Fatalf("expected DOCX full-text hit, got %+v", hits)
	}
	if len(hits[0].Doc.Outline) != 1 || hits[0].Doc.Outline[0].Title != "1. 建设背景与风险盘点" {
		t.Fatalf("expected DOCX heading outline, got %+v", hits[0].Doc.Outline)
	}

	all := svc.ListDocuments(ListFilter{WorkspaceID: ws.ID})
	foundCloud := false
	for _, h := range all {
		if h.Doc.Name == "历史归档方案-2025.docx" {
			foundCloud = true
			if !h.Doc.CloudOnly || h.Doc.ExtractedText != "" {
				t.Fatalf("expected cloud-only doc to skip reading content, got %+v", h.Doc)
			}
		}
	}
	if !foundCloud {
		t.Fatal("expected cloud-only file to be listed by metadata")
	}

	// Auto-collapsed folder tree should compress single-child intermediate dirs.
	tree := svc.FolderTree(ws.ID)
	if len(tree) != 1 || !strings.Contains(tree[0].DisplayName, " / ") {
		t.Fatalf("expected collapsed folder tree node, got %+v", tree)
	}
}

func TestGlobalRedactionBidirectionalAndSecretProtection(t *testing.T) {
	svc := NewServiceWithDir(t.TempDir(), nil)
	defer svc.Close()

	_, err := svc.AddRedactionEntry("某核心金融科技部", CatOrg, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.AddRedactionEntry("路炜", CatPerson, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.AddRedactionEntry("api.prod.internal", CatHost, true)
	if err != nil {
		t.Fatal(err)
	}

	src := "负责人路炜已将 api.prod.internal (10.20.30.40) 接入某核心金融科技部，密钥 sk-prod-1234567890abcdef1234。"
	red := svc.RedactText(src)
	if red.HitCount < 5 {
		t.Fatalf("expected >=5 redacted entities, got %d (%q)", red.HitCount, red.RedactedText)
	}
	for _, secret := range []string{"路炜", "api.prod.internal", "10.20.30.40", "某核心金融科技部", "sk-prod-1234567890abcdef1234"} {
		if strings.Contains(red.RedactedText, secret) {
			t.Fatalf("plaintext %q leaked into redacted output: %q", secret, red.RedactedText)
		}
	}

	// Deterministic across repeated calls.
	red2 := svc.RedactText(src)
	if red.RedactedText != red2.RedactedText {
		t.Fatalf("redaction must be deterministic:\n1: %s\n2: %s", red.RedactedText, red2.RedactedText)
	}

	// Rehydration restores reversible entities while strictly blocking high-risk SECRET tokens!
	rehyd := svc.RehydrateText(red.RedactedText)
	if rehyd.BlockedSecrets != 1 {
		t.Fatalf("expected 1 blocked secret token, got %+v", rehyd)
	}
	for _, expected := range []string{"路炜", "api.prod.internal", "10.20.30.40", "某核心金融科技部"} {
		if !strings.Contains(rehyd.RestoredText, expected) {
			t.Fatalf("expected reversible entity %q restored, got %q", expected, rehyd.RestoredText)
		}
	}
	if strings.Contains(rehyd.RestoredText, "sk-prod-1234567890abcdef1234") {
		t.Fatalf("high-risk secret must NEVER be rehydrated back from AI write: %q", rehyd.RestoredText)
	}
}

func TestMCPOverwriteFullFileSnapshotRollbackAndDirIsolation(t *testing.T) {
	wsDir := t.TempDir()
	mdPath := filepath.Join(wsDir, "02_技术方案", "权限模型设计.md")
	secretPath := filepath.Join(wsDir, "09_账号密钥", "生产库口令.txt")
	if err := os.MkdirAll(filepath.Dir(mdPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(secretPath), 0o755); err != nil {
		t.Fatal(err)
	}
	origContent := "# 权限模型\n\n负责人：路炜\n网关：10.20.30.40\n"
	if err := os.WriteFile(mdPath, []byte(origContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secretPath, []byte("root:supersecret"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := NewServiceWithDir(t.TempDir(), nil)
	defer svc.Close()
	_, _ = svc.AddRedactionEntry("路炜", CatPerson, true)
	ws, err := svc.AddWorkspace(wsDir, "工作")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetDirPolicy(ws.ID, "09_账号密钥", AccessDeny); err != nil {
		t.Fatal(err)
	}

	// MCP list_tree must filter out denied directory!
	listResp, ok := svc.HandleMCPRequest(mcpRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "tools/call",
		Params:  mustRawJSON(map[string]any{"name": "docs_list_tree", "arguments": map[string]any{"workspace_id": ws.ID}}),
	}, "Cursor Agent")
	if !ok || listResp.Error != nil {
		t.Fatalf("list_tree failed: %+v", listResp)
	}
	rawList := mustMarshalText(listResp.Result)
	if strings.Contains(rawList, "生产库口令") {
		t.Fatalf("denied directory file leaked into docs_list_tree: %s", rawList)
	}

	// Locate doc_id of 权限模型设计.md and read via MCP -> redacted!
	hits := svc.ListDocuments(ListFilter{WorkspaceID: ws.ID, Query: "权限模型"})
	if len(hits) != 1 {
		t.Fatalf("expected 1 markdown doc, got %d", len(hits))
	}
	docID := hits[0].Doc.ID

	readResp, _ := svc.HandleMCPRequest(mcpRequest{
		JSONRPC: "2.0",
		ID:      2,
		Method:  "tools/call",
		Params:  mustRawJSON(map[string]any{"name": "docs_read", "arguments": map[string]any{"doc_id": docID}}),
	}, "Cursor Agent")
	readBody := extractMCPToolJSON(t, readResp)
	redContent, _ := readBody["content"].(string)
	if strings.Contains(redContent, "路炜") || strings.Contains(redContent, "10.20.30.40") {
		t.Fatalf("MCP docs_read leaked plaintext: %q", redContent)
	}

	// Agent transmits COMPLETE written file using redacted tokens -> Fancun rehydrates, snapshots, and atomically overwrites!
	newRedactedFile := redContent + "\n## 新增章节\n由 " + "⟪PERSON_001⟫" + " 完成双向校验压测。\n"
	owResp, _ := svc.HandleMCPRequest(mcpRequest{
		JSONRPC: "2.0",
		ID:      3,
		Method:  "tools/call",
		Params: mustRawJSON(map[string]any{
			"name": "docs_overwrite_file",
			"arguments": map[string]any{
				"doc_id":  docID,
				"content": newRedactedFile,
			},
		}),
	}, "Cursor Agent")
	owBody := extractMCPToolJSON(t, owResp)
	snapID, _ := owBody["snapshot_id"].(string)
	if snapID == "" {
		t.Fatalf("expected snapshot_id on overwrite, got %+v", owBody)
	}

	onDisk, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(onDisk), "由 路炜 完成双向校验压测") || !strings.Contains(string(onDisk), "10.20.30.40") {
		t.Fatalf("expected tokens rehydrated on disk after full-file overwrite, got:\n%s", string(onDisk))
	}

	// 1-click Rollback restores exact pre-overwrite file!
	if _, err := svc.RollbackSnapshot(snapID); err != nil {
		t.Fatalf("RollbackSnapshot: %v", err)
	}
	restored, _ := os.ReadFile(mdPath)
	if string(restored) != origContent {
		t.Fatalf("expected exact original content after rollback, got:\n%s", string(restored))
	}

	// Direct MCP read against denied doc_id must be blocked & logged as denied!
	secretDocID := makeDocID(ws.ID, "09_账号密钥/生产库口令.txt")
	denyResp, _ := svc.HandleMCPRequest(mcpRequest{
		JSONRPC: "2.0",
		ID:      4,
		Method:  "tools/call",
		Params:  mustRawJSON(map[string]any{"name": "docs_read", "arguments": map[string]any{"doc_id": secretDocID}}),
	}, "星序 Agent")
	if resMap, _ := denyResp.Result.(map[string]any); resMap["isError"] != true {
		t.Fatalf("expected denied read to return isError=true, got %+v", denyResp)
	}

	// Stdio MCP protocol round-trip smoke check.
	var stdout bytes.Buffer
	in := strings.NewReader(`{"jsonrpc":"2.0","id":10,"method":"tools/list"}` + "\n")
	if err := RunStdioMCP(context.Background(), in, &stdout, svc); err != nil {
		t.Fatalf("RunStdioMCP: %v", err)
	}
	if !strings.Contains(stdout.String(), "docs_overwrite_file") {
		t.Fatalf("expected docs_overwrite_file in stdio tools/list, got %s", stdout.String())
	}
}

func TestSyncWorkspacePathLiveAddModifyDeleteAndExcerpt(t *testing.T) {
	storeDir := t.TempDir()
	wsDir := t.TempDir()
	subDir := filepath.Join(wsDir, "绩效考核", "2026")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initFile := filepath.Join(subDir, "初始文档.md")
	if err := os.WriteFile(initFile, []byte("## 考核表\n| 姓名 | 得分 | 备注 |\n| --- | --- | --- |\n| 张三 | 95 | 优秀 |\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := NewServiceWithDir(storeDir, nil)
	defer svc.Close()

	ws, err := svc.AddWorkspace(wsDir, "工作目录")
	if err != nil {
		t.Fatal(err)
	}
	if ws.DocCount != 1 {
		t.Fatalf("expected 1 initial doc, got %d", ws.DocCount)
	}
	// Verify buildExcerpt stripped noisy markdown table pipes/separators
	initialHits := svc.ListDocuments(ListFilter{WorkspaceID: ws.ID})
	if strings.Contains(initialHits[0].Doc.Excerpt, "---") || strings.Contains(initialHits[0].Doc.Excerpt, "|") {
		t.Fatalf("expected clean excerpt without pipe/separator noise, got %q", initialHits[0].Doc.Excerpt)
	}

	// Simulate user dropping a brand-new file into the mounted folder AFTER initial indexing!
	addedPath := filepath.Join(subDir, "2026年度工作总结-郭路伟.md")
	if err := os.WriteFile(addedPath, []byte("# 2026年度工作总结\n新增实时检测测试。"), 0o644); err != nil {
		t.Fatal(err)
	}
	revBefore := svc.Revision()
	svc.SyncWorkspacePath(ws.ID, "绩效考核/2026/2026年度工作总结-郭路伟.md")
	if svc.Revision() <= revBefore {
		t.Fatal("expected Revision to increment on live file add")
	}
	hits := svc.ListDocuments(ListFilter{WorkspaceID: ws.ID})
	if len(hits) != 2 {
		t.Fatalf("expected 2 docs after live file add, got %d", len(hits))
	}

	// Simulate deleting that file -> immediately disappears from index!
	if err := os.Remove(addedPath); err != nil {
		t.Fatal(err)
	}
	svc.SyncWorkspacePath(ws.ID, "绩效考核/2026/2026年度工作总结-郭路伟.md")
	hits = svc.ListDocuments(ListFilter{WorkspaceID: ws.ID})
	if len(hits) != 1 {
		t.Fatalf("expected 1 doc after live file delete, got %d", len(hits))
	}
}

func TestFileOpsCreateRenameDuplicateMoveImportAndNewMCPTools(t *testing.T) {
	storeDir := t.TempDir()
	wsDir := t.TempDir()
	extDir := t.TempDir()

	svc := NewServiceWithDir(storeDir, nil)
	defer svc.Close()

	ws, err := svc.AddWorkspace(wsDir, "工作空间")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Create folder -> immediately appears in FolderTree even while empty
	relDir, err := svc.CreateFolder(ws.ID, "", "01_技术方案")
	if err != nil || relDir != "01_技术方案" {
		t.Fatalf("CreateFolder: rel=%q err=%v", relDir, err)
	}
	if _, err := svc.CreateFolder(ws.ID, "", "02_历史归档"); err != nil {
		t.Fatal(err)
	}
	tree := svc.FolderTree(ws.ID)
	if len(tree) < 2 {
		t.Fatalf("expected newly created empty folders in FolderTree, got %d", len(tree))
	}

	// 2. Create Markdown document with sensitive entity
	_, _ = svc.AddRedactionEntry("星河科技集团", CatOrg, true)
	doc, err := svc.CreateTextDocument(ws.ID, "01_技术方案", "设计草案", "# 架构设计\n\n服务对象：星河科技集团，联系人：13900139000。\n")
	if err != nil {
		t.Fatalf("CreateTextDocument: %v", err)
	}
	if doc.Name != "设计草案.md" {
		t.Fatalf("expected auto .md extension, got %q", doc.Name)
	}
	_, _ = svc.UpdateMetadata(doc.ID, []string{"重要"}, nil)

	// 3. InspectDocumentEntities detects both custom dict & built-in phone
	entities := svc.InspectDocumentEntities(doc.ID)
	if len(entities) < 2 {
		t.Fatalf("expected >=2 redacted entities, got %+v", entities)
	}

	// 4. Rename preserves tags & updates disk/index
	renamed, err := svc.RenameDocument(doc.ID, "设计定稿")
	if err != nil {
		t.Fatalf("RenameDocument: %v", err)
	}
	if renamed.Name != "设计定稿.md" || len(renamed.Tags) != 1 || renamed.Tags[0] != "重要" {
		t.Fatalf("rename failed to preserve ext/tags: %+v", renamed)
	}

	// 5. Duplicate creates non-colliding copy
	dup, err := svc.DuplicateDocument(renamed.ID)
	if err != nil {
		t.Fatalf("DuplicateDocument: %v", err)
	}
	if dup.Name != "设计定稿-副本.md" {
		t.Fatalf("unexpected duplicate name: %q", dup.Name)
	}

	// 6. Move shifts file to target folder while preserving metadata
	moved, err := svc.MoveDocument(renamed.ID, "02_历史归档")
	if err != nil {
		t.Fatalf("MoveDocument: %v", err)
	}
	if moved.DirRel != "02_历史归档" || len(moved.Tags) != 1 {
		t.Fatalf("unexpected moved doc: %+v", moved)
	}

	// 7. ImportExternalFiles copies dropped external file into target dir
	droppedSrc := filepath.Join(extDir, "外部资料.txt")
	if err := os.WriteFile(droppedSrc, []byte("拖入归档正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	imported, err := svc.ImportExternalFiles(ws.ID, "01_技术方案", []string{droppedSrc})
	if err != nil || len(imported) != 1 || imported[0].DirRel != "01_技术方案" {
		t.Fatalf("ImportExternalFiles: imported=%+v err=%v", imported, err)
	}

	// 8. MCP docs_get_outline + docs_list_snapshots
	outResp, _ := svc.HandleMCPRequest(mcpRequest{
		JSONRPC: "2.0",
		ID:      20,
		Method:  "tools/call",
		Params:  mustRawJSON(map[string]any{"name": "docs_get_outline", "arguments": map[string]any{"doc_id": moved.ID}}),
	}, "OutlineAgent")
	outBody := extractMCPToolJSON(t, outResp)
	if outBody["doc_id"] != moved.ID {
		t.Fatalf("unexpected docs_get_outline payload: %+v", outBody)
	}

	snapResp, _ := svc.HandleMCPRequest(mcpRequest{
		JSONRPC: "2.0",
		ID:      21,
		Method:  "tools/call",
		Params:  mustRawJSON(map[string]any{"name": "docs_list_snapshots", "arguments": map[string]any{}}),
	}, "SnapAgent")
	snapBody := extractMCPToolJSON(t, snapResp)
	if _, ok := snapBody["snapshots"]; !ok {
		t.Fatalf("expected snapshots key in docs_list_snapshots, got %+v", snapBody)
	}

	// 9. Safe soft delete removes document cleanly
	if err := svc.DeleteDocumentToRecycleBin(dup.ID); err != nil {
		t.Fatalf("DeleteDocumentToRecycleBin: %v", err)
	}
	if _, ok := svc.GetDocument(dup.ID); ok {
		t.Fatal("expected deleted document removed from index")
	}
}

func TestExcludeRestoreDirectoryAndDirectCloudHydration(t *testing.T) {
	storeDir := t.TempDir()
	wsDir := t.TempDir()

	oldDir := filepath.Join(wsDir, "2023旧资料")
	curDir := filepath.Join(wsDir, "2026当前")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(curDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(oldDir, "历史周报.md")
	curFile := filepath.Join(curDir, "云端方案.md")
	if err := os.WriteFile(oldFile, []byte("# 历史周报"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(curFile, []byte("# 2026云端方案\n同步后可立即阅读。"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate curFile initially being an OneDrive cloud-only placeholder.
	cloudMap := map[string]bool{curFile: true}
	cloudOnlyProbeHook = func(path string, _ os.FileInfo) (bool, bool) {
		return cloudMap[path], true
	}
	hydratedCalled := false
	hydrateCloudHook = func(path string) error {
		hydratedCalled = true
		cloudMap[path] = false
		return nil
	}
	t.Cleanup(func() {
		cloudOnlyProbeHook = nil
		hydrateCloudHook = nil
	})

	svc := NewServiceWithDir(storeDir, nil)
	defer svc.Close()

	ws, err := svc.AddWorkspace(wsDir, "OneDrive工作区")
	if err != nil {
		t.Fatal(err)
	}
	if ws.DocCount != 2 {
		t.Fatalf("expected 2 initial docs, got %d", ws.DocCount)
	}

	// 1. Exclude old directory -> purges from docs & tree without deleting file on disk!
	if err := svc.ExcludeDirectory(ws.ID, "2023旧资料"); err != nil {
		t.Fatalf("ExcludeDirectory: %v", err)
	}
	if _, err := os.Stat(oldFile); err != nil {
		t.Fatalf("excluded folder's files on disk MUST remain untouched: %v", err)
	}
	if hits := svc.ListDocuments(ListFilter{WorkspaceID: ws.ID}); len(hits) != 1 {
		t.Fatalf("expected 1 doc remaining after excluding 2023旧资料, got %d", len(hits))
	}
	// Re-indexing & live SyncWorkspacePath MUST keep skipping excluded directory!
	if err := svc.IndexWorkspace(ws.ID); err != nil {
		t.Fatal(err)
	}
	svc.SyncWorkspacePath(ws.ID, "2023旧资料/历史周报.md")
	if hits := svc.ListDocuments(ListFilter{WorkspaceID: ws.ID}); len(hits) != 1 {
		t.Fatalf("expected excluded dir skipped on rescan/sync, got %d", len(hits))
	}

	// Persistence across service reload
	svc.Close()
	svc2 := NewServiceWithDir(storeDir, nil)
	defer svc2.Close()
	if ex := svc2.ExcludedDirectories(ws.ID); len(ex) != 1 || ex[0].RelPath != "2023旧资料" {
		t.Fatalf("expected persisted excluded dir, got %+v", ex)
	}

	// 2. Direct local hydration of OneDrive cloud-only document
	cloudDocID := makeDocID(ws.ID, "2026当前/云端方案.md")
	beforeDoc, ok := svc2.GetDocument(cloudDocID)
	if !ok || !beforeDoc.CloudOnly {
		t.Fatalf("expected cloud-only doc before hydration, got %+v", beforeDoc)
	}
	afterDoc, err := svc2.HydrateCloudDocument(cloudDocID)
	if err != nil {
		t.Fatalf("HydrateCloudDocument: %v", err)
	}
	if !hydratedCalled || afterDoc.CloudOnly || !strings.Contains(afterDoc.ExtractedText, "同步后可立即阅读") {
		t.Fatalf("expected hydrated local doc with extracted text, got %+v", afterDoc)
	}

	// 3. Restore excluded directory -> folder and its docs reappear cleanly!
	if err := svc2.RestoreExcludedDirectory(ws.ID, "2023旧资料"); err != nil {
		t.Fatalf("RestoreExcludedDirectory: %v", err)
	}
	if hits := svc2.ListDocuments(ListFilter{WorkspaceID: ws.ID}); len(hits) != 2 {
		t.Fatalf("expected 2 docs after restoring excluded dir, got %d", len(hits))
	}
}

func TestExtraFileFormatsClassificationExtractionAndSpreadsheets(t *testing.T) {
	tmp := t.TempDir()

	// 1. HTML report
	htmlPath := filepath.Join(tmp, "安全专题_20261229.html")
	htmlRaw := `<!DOCTYPE html><html><head><title>安全审查专题</title><style>.x{color:red}</style></head><body><h1>渗透汇总</h1><p>核心网关测试完成</p><script>console.log('ignored')</script></body></html>`
	if err := os.WriteFile(htmlPath, []byte(htmlRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	if k, _ := ClassifyDocKind(htmlPath); k != KindHTML {
		t.Fatalf("expected KindHTML for .html, got %q", k)
	}
	hDoc := ExtractDocumentContent(htmlPath, KindHTML)
	if !strings.Contains(hDoc.Text, "核心网关测试完成") || strings.Contains(hDoc.Text, "console.log") || strings.Contains(hDoc.Text, ".x{color") {
		t.Fatalf("unexpected HTML extraction: %+v", hDoc)
	}
	if len(hDoc.Outline) < 2 {
		t.Fatalf("expected HTML outline from title/h1, got %+v", hDoc.Outline)
	}

	// 2. SVG vector diagram
	svgPath := filepath.Join(tmp, "架构图.svg")
	svgRaw := `<svg xmlns="http://www.w3.org/2000/svg"><title>中台架构</title><text x="10" y="20">数据中台网关</text></svg>`
	if err := os.WriteFile(svgPath, []byte(svgRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	if k, _ := ClassifyDocKind(svgPath); k != KindHTML {
		t.Fatalf("expected KindHTML for .svg, got %q", k)
	}
	sDoc := ExtractDocumentContent(svgPath, KindHTML)
	if !strings.Contains(sDoc.Text, "数据中台网关") {
		t.Fatalf("unexpected SVG extraction: %+v", sDoc)
	}

	// 3. CSV & TSV tables + ParseSpreadsheetSheets
	csvPath := filepath.Join(tmp, "考核明细.csv")
	if err := os.WriteFile(csvPath, []byte("姓名,部门,得分\n路炜,架构部,98\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if k, _ := ClassifyDocKind(csvPath); k != KindTable {
		t.Fatalf("expected KindTable for .csv, got %q", k)
	}
	sheets := ParseSpreadsheetSheets(csvPath)
	if len(sheets) != 1 || len(sheets[0].Rows) != 2 || sheets[0].Rows[1][0] != "路炜" {
		t.Fatalf("unexpected CSV sheets: %+v", sheets)
	}
	cDoc := ExtractDocumentContent(csvPath, KindTable)
	if !strings.Contains(cDoc.Text, "| 路炜 | 架构部 | 98 |") {
		t.Fatalf("unexpected CSV markdown table: %+v", cDoc)
	}

	// 4. EML email
	emlPath := filepath.Join(tmp, "审批通知.eml")
	emlRaw := "From: ops@example.com\r\nTo: dev@example.com\r\nSubject: Q4 Deployment\r\n\r\n<html><body><p>Release approved for cluster A.</p></body></html>"
	if err := os.WriteFile(emlPath, []byte(emlRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	if k, _ := ClassifyDocKind(emlPath); k != KindText {
		t.Fatalf("expected KindText for .eml, got %q", k)
	}
	eDoc := ExtractDocumentContent(emlPath, KindText)
	if !strings.Contains(eDoc.Text, "Q4 Deployment") || !strings.Contains(eDoc.Text, "Release approved") {
		t.Fatalf("unexpected EML extraction: %+v", eDoc)
	}

	// 5. XMind (content.json inside ZIP) -> classified as KindDiagram with structured mindmap tree
	xmindPath := filepath.Join(tmp, "系统规划.xmind")
	writeTestZip(t, xmindPath, map[string]string{
		"content.json": `[{"title":"Sheet 1","rootTopic":{"title":"数据中台规划","children":{"attached":[{"title":"安全治理","children":{"attached":[{"title":"零信任网关"}]}}]}}}]`,
	})
	if k, _ := ClassifyDocKind(xmindPath); k != KindDiagram {
		t.Fatalf("expected KindDiagram for .xmind, got %q", k)
	}
	xmDoc := ExtractDocumentContent(xmindPath, KindDiagram)
	if !strings.Contains(xmDoc.Text, "数据中台规划") || !strings.Contains(xmDoc.Text, "零信任网关") {
		t.Fatalf("unexpected XMind extraction: %+v", xmDoc)
	}
	xmSheets := ParseXMindSheets(xmindPath)
	if len(xmSheets) != 1 || xmSheets[0].Root.Title != "数据中台规划" || len(xmSheets[0].Root.Children) != 1 {
		t.Fatalf("unexpected ParseXMindSheets: %+v", xmSheets)
	}

	// 6. OFD (Chinese GB/T 33190 ZIP)
	ofdPath := filepath.Join(tmp, "电子公文.ofd")
	writeTestZip(t, ofdPath, map[string]string{
		"Doc_0/Pages/Page_0/Content.xml": `<ofd:Page><ofd:TextObject><ofd:TextCode>红头通知正文</ofd:TextCode></ofd:TextObject></ofd:Page>`,
	})
	if k, _ := ClassifyDocKind(ofdPath); k != KindText {
		t.Fatalf("expected KindText for .ofd, got %q", k)
	}
	oDoc := ExtractDocumentContent(ofdPath, KindText)
	if !strings.Contains(oDoc.Text, "红头通知正文") || oDoc.PageCount != 1 {
		t.Fatalf("unexpected OFD extraction: %+v", oDoc)
	}

	// 7. ZIP archive listing
	zipPath := filepath.Join(tmp, "交付物.zip")
	writeTestZip(t, zipPath, map[string]string{
		"docs/readme.txt": "hello",
		"data/out.csv":    "a,b\n1,2\n",
	})
	if k, _ := ClassifyDocKind(zipPath); k != KindArchive {
		t.Fatalf("expected KindArchive for .zip, got %q", k)
	}
	zDoc := ExtractDocumentContent(zipPath, KindArchive)
	if !strings.Contains(zDoc.Text, "docs/readme.txt") || !strings.Contains(zDoc.Text, "共 2 个文件") {
		t.Fatalf("unexpected ZIP listing: %+v", zDoc)
	}

	// 8. RTF & Media classification
	rtfPath := filepath.Join(tmp, "备忘.rtf")
	if err := os.WriteFile(rtfPath, []byte(`{\rtf1\ansi Hello\par World}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if k, _ := ClassifyDocKind(rtfPath); k != KindWord {
		t.Fatalf("expected KindWord for .rtf, got %q", k)
	}
	if rDoc := ExtractDocumentContent(rtfPath, KindWord); !strings.Contains(rDoc.Text, "Hello") || !strings.Contains(rDoc.Text, "World") {
		t.Fatalf("unexpected RTF extraction: %+v", rDoc)
	}
	kMP4, _ := ClassifyDocKind("demo.mp4")
	kM4A, _ := ClassifyDocKind("meeting.m4a")
	if kMP4 != KindMedia || kM4A != KindMedia {
		t.Fatalf("expected KindMedia for .mp4 and .m4a, got %q / %q", kMP4, kM4A)
	}
}

func writeTestZip(t *testing.T, dst string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func mustRawJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func mustMarshalText(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func extractMCPToolJSON(t *testing.T, resp mcpResponse) map[string]any {
	t.Helper()
	res, ok := resp.Result.(map[string]any)
	if !ok {
		t.Fatalf("unexpected MCP result: %#v", resp)
	}
	content, _ := res["content"].([]map[string]any)
	if len(content) == 0 {
		t.Fatalf("empty MCP content: %#v", res)
	}
	txt, _ := content[0]["text"].(string)
	var out map[string]any
	if err := json.Unmarshal([]byte(txt), &out); err != nil {
		t.Fatalf("unmarshal tool JSON %q: %v", txt, err)
	}
	return out
}

func TestDiagramAnd3DExtractionAndMoveFolder(t *testing.T) {
	tmp := t.TempDir()

	// 1. Draw.io uncompressed + deflate-raw compressed multi-page extraction
	page2XML := `<mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="2" value="&lt;b&gt;监控告警中心&lt;/b&gt;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="140" height="50" as="geometry"/></mxCell></root></mxGraphModel>`
	var compBuf bytes.Buffer
	fw, err := flate.NewWriter(&compBuf, flate.DefaultCompression)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte(url.QueryEscape(page2XML)))
	_ = fw.Close()
	compB64 := base64.StdEncoding.EncodeToString(compBuf.Bytes())

	drawioRaw := `<mxfile host="app.diagrams.net"><diagram name="总体架构" id="p1"><mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="2" value="统一运维门户" vertex="1" parent="1"><mxGeometry x="10" y="10" width="120" height="40" as="geometry"/></mxCell></root></mxGraphModel></diagram><diagram name="监控拓扑" id="p2">` + compB64 + `</diagram></mxfile>`
	drawioPath := filepath.Join(tmp, "IT运维体系架构.drawio")
	if err := os.WriteFile(drawioPath, []byte(drawioRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	if k, ext := ClassifyDocKind(drawioPath); k != KindDiagram || ext != ".drawio" {
		t.Fatalf("expected KindDiagram/.drawio, got %q/%q", k, ext)
	}
	if k, ext := ClassifyDocKind("sys.drawio.xml"); k != KindDiagram || ext != ".drawio.xml" {
		t.Fatalf("expected KindDiagram/.drawio.xml, got %q/%q", k, ext)
	}
	dDoc := ExtractDocumentContent(drawioPath, KindDiagram)
	if !strings.Contains(dDoc.Text, "统一运维门户") || !strings.Contains(dDoc.Text, "监控告警中心") || dDoc.PageCount != 2 {
		t.Fatalf("unexpected drawio extraction: %+v", dDoc)
	}
	if strings.Contains(dDoc.Excerpt, "<mxfile") {
		t.Fatalf("drawio excerpt must not leak raw XML: %q", dDoc.Excerpt)
	}

	// 2. Excalidraw & Mermaid & 3D classification + extraction
	excalPath := filepath.Join(tmp, "board.excalidraw")
	_ = os.WriteFile(excalPath, []byte(`{"type":"excalidraw","elements":[{"type":"rectangle","x":0,"y":0,"width":100,"height":50},{"type":"text","text":"服务网格拓扑"}]}`), 0o644)
	if k, _ := ClassifyDocKind(excalPath); k != KindDiagram {
		t.Fatalf("expected KindDiagram for .excalidraw, got %q", k)
	}
	if exDoc := ExtractDocumentContent(excalPath, KindDiagram); !strings.Contains(exDoc.Text, "服务网格拓扑") {
		t.Fatalf("unexpected excalidraw extraction: %+v", exDoc)
	}

	mmdPath := filepath.Join(tmp, "flow.mmd")
	_ = os.WriteFile(mmdPath, []byte("flowchart LR\n  A[入口网关] --> B[核心集群]\n"), 0o644)
	if k, _ := ClassifyDocKind(mmdPath); k != KindDiagram {
		t.Fatalf("expected KindDiagram for .mmd, got %q", k)
	}
	if mDoc := ExtractDocumentContent(mmdPath, KindDiagram); !strings.Contains(mDoc.Excerpt, "Mermaid") {
		t.Fatalf("unexpected mermaid excerpt: %+v", mDoc)
	}

	objPath := filepath.Join(tmp, "rack.obj")
	_ = os.WriteFile(objPath, []byte("v 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n"), 0o644)
	if k, _ := ClassifyDocKind(objPath); k != Kind3D {
		t.Fatalf("expected Kind3D for .obj, got %q", k)
	}
	if objDoc := ExtractDocumentContent(objPath, Kind3D); !strings.Contains(objDoc.Excerpt, "3 顶点") {
		t.Fatalf("unexpected obj excerpt: %+v", objDoc)
	}

	// 3. MoveFolder (migrates docs + prevents cycles) & SaveLocalFileContent
	wsDir := filepath.Join(tmp, "WS")
	srcDir := filepath.Join(wsDir, "项目A", "设计图")
	dstDir := filepath.Join(wsDir, "归档库")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "架构.drawio"), []byte(drawioRaw), 0o644)

	svc := NewServiceWithDir(filepath.Join(tmp, "db"), nil)
	defer svc.Close()
	ws, err := svc.AddWorkspace(wsDir, "测试工作区")
	if err != nil {
		t.Fatal(err)
	}

	// Reject moving a folder into itself or a descendant
	if _, err := svc.MoveFolder(ws.ID, "项目A", "项目A/设计图"); err == nil {
		t.Fatal("expected cycle error when moving folder into descendant")
	}

	// Valid folder move
	newRel, err := svc.MoveFolder(ws.ID, "项目A/设计图", "归档库")
	if err != nil {
		t.Fatalf("MoveFolder failed: %v", err)
	}
	if newRel != "归档库/设计图" {
		t.Fatalf("expected 归档库/设计图, got %q", newRel)
	}
	hits := svc.ListDocuments(ListFilter{WorkspaceID: ws.ID, DirRel: "归档库/设计图"})
	if len(hits) != 1 || hits[0].Doc.Name != "架构.drawio" {
		t.Fatalf("expected moved doc under 归档库/设计图, got %+v", hits)
	}

	// SaveLocalFileContent writes & reindexes
	updatedXML := `<mxfile><diagram name="新版架构"><mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="2" value="全新双活容灾架构" vertex="1" parent="1"/></root></mxGraphModel></diagram></mxfile>`
	saved, err := svc.SaveLocalFileContent(hits[0].Doc.ID, []byte(updatedXML))
	if err != nil {
		t.Fatalf("SaveLocalFileContent failed: %v", err)
	}
	if !strings.Contains(saved.ExtractedText, "全新双活容灾架构") {
		t.Fatalf("expected reindexed text after save, got %+v", saved)
	}
}

func TestRedactionCategoryChangeUpdatesTokenAndAutoRepairsDB(t *testing.T) {
	dbDir := t.TempDir()
	svc := NewServiceWithDir(dbDir, nil)

	// 1. Add entry under CatTerm -> ⟪TERM_001⟫
	e1, err := svc.AddRedactionEntry("无锡数据运营", CatTerm, true)
	if err != nil {
		t.Fatalf("add term entry: %v", err)
	}
	if e1.Token != "⟪TERM_001⟫" {
		t.Fatalf("expected ⟪TERM_001⟫, got %q", e1.Token)
	}

	// 2. Edit category to CatOrg -> token MUST update to ⟪ORG_001⟫
	e2, err := svc.UpdateRedactionEntry(e1.ID, "无锡数据运营", CatOrg, true)
	if err != nil {
		t.Fatalf("update entry category: %v", err)
	}
	if e2.Token != "⟪ORG_001⟫" {
		t.Fatalf("expected token to switch to ⟪ORG_001⟫ after category change, got %q", e2.Token)
	}
	if res := svc.RedactText("无锡数据运营有限公司"); res.RedactedText != "⟪ORG_001⟫有限公司" {
		t.Fatalf("expected redacted text ⟪ORG_001⟫有限公司, got %q", res.RedactedText)
	}

	// 3. Re-adding existing plaintext under a different category also updates token prefix
	e3, err := svc.AddRedactionEntry("无锡数据运营", CatPerson, true)
	if err != nil {
		t.Fatalf("re-add with new category: %v", err)
	}
	if e3.Token != "⟪PERSON_001⟫" {
		t.Fatalf("expected ⟪PERSON_001⟫ on category change via AddRedactionEntry, got %q", e3.Token)
	}

	// 4. Simulate pre-existing stale DB row (category=org, token=⟪TERM_099⟫) and verify auto-repair on reload
	stale := e3
	stale.Category = CatOrg
	stale.Token = "⟪TERM_099⟫"
	if err := svc.persistRedactionEntry(stale); err != nil {
		t.Fatalf("persist stale entry: %v", err)
	}
	svc.Close()

	reloaded := NewServiceWithDir(dbDir, nil)
	defer reloaded.Close()
	if res := reloaded.RedactText("无锡数据运营有限公司"); res.RedactedText != "⟪ORG_001⟫有限公司" {
		t.Fatalf("expected auto-repaired token ⟪ORG_001⟫ after reload, got %q", res.RedactedText)
	}
}

func TestExtractDOCXSkipsInstrTextAndLosslessOOXMLRedaction(t *testing.T) {
	tmp := t.TempDir()
	wsDir := filepath.Join(tmp, "ws")
	_ = os.MkdirAll(wsDir, 0o755)

	// 1. Build a .docx containing TOC PAGEREF instrText, deleted text, mc:Fallback,
	//    a sensitive entity split across multiple <w:r><w:t> runs, and a binary media file.
	docxPath := filepath.Join(wsDir, "架构方案.docx")
	{
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, _ := zw.Create("word/document.xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006">
  <w:body>
    <w:p>
      <w:r><w:t>4.1 高可用设计</w:t></w:r>
      <w:r><w:fldChar w:fldCharType="begin"/></w:r>
      <w:r><w:instrText xml:space="preserve"> PAGEREF _Toc249133353 \h </w:instrText></w:r>
      <w:r><w:fldChar w:fldCharType="separate"/></w:r>
      <w:r><w:t>14</w:t></w:r>
      <w:r><w:fldChar w:fldCharType="end"/></w:r>
    </w:p>
    <w:p>
      <w:r><w:t>项目归属：</w:t></w:r>
      <w:r><w:t>无锡</w:t></w:r>
      <w:r><w:t>数据运营</w:t></w:r>
      <w:r><w:t>有限公司</w:t></w:r>
      <w:del><w:r><w:delText>已废弃旧段落</w:delText></w:r></w:del>
      <mc:Fallback><w:r><w:t>重复回退文本</w:t></w:r></mc:Fallback>
    </w:p>
  </w:body>
</w:document>`))
		img, _ := zw.Create("word/media/logo.bin")
		_, _ = img.Write([]byte{0x89, 0x50, 0x4E, 0x47, 0x01, 0x02, 0x03})
		_ = zw.Close()
		_ = os.WriteFile(docxPath, buf.Bytes(), 0o644)
	}

	// Verify extractDOCX skips PAGEREF instrText, delText, and mc:Fallback.
	extRes := ExtractDocumentContent(docxPath, KindWord)
	if strings.Contains(extRes.Text, "PAGEREF") || strings.Contains(extRes.Text, "_Toc249133353") {
		t.Fatalf("extractDOCX leaked TOC field instruction: %q", extRes.Text)
	}
	if strings.Contains(extRes.Text, "已废弃旧段落") || strings.Contains(extRes.Text, "重复回退文本") {
		t.Fatalf("extractDOCX leaked delText or mc:Fallback: %q", extRes.Text)
	}
	if !strings.Contains(extRes.Text, "4.1 高可用设计") || !strings.Contains(extRes.Text, "无锡数据运营有限公司") {
		t.Fatalf("extractDOCX missing visible text: %q", extRes.Text)
	}

	// 2. Build a .pptx and .xlsx to test cross-run & sharedStrings lossless OOXML redaction.
	pptxPath := filepath.Join(wsDir, "汇报.pptx")
	{
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, _ := zw.Create("ppt/slides/slide1.xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>无锡</a:t></a:r><a:r><a:t>数据运营汇报</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`))
		_ = zw.Close()
		_ = os.WriteFile(pptxPath, buf.Bytes(), 0o644)
	}
	xlsxPath := filepath.Join(wsDir, "台账.xlsx")
	{
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, _ := zw.Create("xl/sharedStrings.xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>无锡数据运营中心</t></si></sst>`))
		_ = zw.Close()
		_ = os.WriteFile(xlsxPath, buf.Bytes(), 0o644)
	}

	svc := NewServiceWithDir(filepath.Join(tmp, "db"), nil)
	defer svc.Close()
	if _, err := svc.AddRedactionEntry("无锡数据运营", CatOrg, true); err != nil {
		t.Fatal(err)
	}
	ws, err := svc.AddWorkspace(wsDir, "脱敏测试")
	if err != nil {
		t.Fatal(err)
	}

	// Verify lossless .docx redaction across split runs + verbatim media preservation.
	var docxDoc Document
	for _, h := range svc.ListDocuments(ListFilter{WorkspaceID: ws.ID}) {
		if h.Doc.Name == "架构方案.docx" {
			docxDoc = h.Doc
		}
	}
	if docxDoc.ID == "" {
		t.Fatal("missing indexed 架构方案.docx")
	}
	redCopyPath, hits, err := svc.EnsureRedactedOfficeCopy(docxDoc.ID)
	if err != nil {
		t.Fatalf("EnsureRedactedOfficeCopy: %v", err)
	}
	if hits == 0 {
		t.Fatalf("expected redaction hits > 0")
	}
	redExtracted := ExtractDocumentContent(redCopyPath, KindWord)
	if strings.Contains(redExtracted.Text, "无锡数据运营") || !strings.Contains(redExtracted.Text, "⟪ORG_001⟫有限公司") {
		t.Fatalf("redacted .docx text mismatch: %q", redExtracted.Text)
	}
	// Verify original file untouched and binary media preserved verbatim in redacted copy.
	origExtracted := ExtractDocumentContent(docxPath, KindWord)
	if !strings.Contains(origExtracted.Text, "无锡数据运营有限公司") {
		t.Fatalf("original .docx was modified!")
	}
	zr, err := zip.OpenReader(redCopyPath)
	if err != nil {
		t.Fatal(err)
	}
	mediaOK := false
	for _, f := range zr.File {
		if f.Name == "word/media/logo.bin" {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			_ = rc.Close()
			mediaOK = bytes.Equal(b, []byte{0x89, 0x50, 0x4E, 0x47, 0x01, 0x02, 0x03})
		}
	}
	_ = zr.Close()
	if !mediaOK {
		t.Fatal("binary media part was not preserved verbatim in redacted .docx")
	}

	// Verify .pptx and .xlsx lossless redaction.
	redPPTX := filepath.Join(tmp, "out_脱敏.pptx")
	if _, err := svc.WriteRedactedOOXML(pptxPath, redPPTX); err != nil {
		t.Fatalf("WriteRedactedOOXML pptx: %v", err)
	}
	if pTxt := ExtractDocumentContent(redPPTX, KindPPT).Text; strings.Contains(pTxt, "无锡数据运营") || !strings.Contains(pTxt, "⟪ORG_001⟫汇报") {
		t.Fatalf("redacted .pptx mismatch: %q", pTxt)
	}
	redXLSX := filepath.Join(tmp, "out_脱敏.xlsx")
	if _, err := svc.WriteRedactedOOXML(xlsxPath, redXLSX); err != nil {
		t.Fatalf("WriteRedactedOOXML xlsx: %v", err)
	}
	zrX, err := zip.OpenReader(redXLSX)
	if err != nil {
		t.Fatal(err)
	}
	var ssRaw []byte
	for _, f := range zrX.File {
		if f.Name == "xl/sharedStrings.xml" {
			rc, _ := f.Open()
			ssRaw, _ = io.ReadAll(rc)
			_ = rc.Close()
		}
	}
	_ = zrX.Close()
	if strings.Contains(string(ssRaw), "无锡数据运营") || !strings.Contains(string(ssRaw), "⟪ORG_001⟫中心") {
		t.Fatalf("redacted .xlsx sharedStrings mismatch: %q", string(ssRaw))
	}

	// Verify ExportRedactedDocument rejects overwriting source and succeeds to new path.
	if _, err := svc.ExportRedactedDocument(docxDoc.ID, docxDoc.FullPath); err == nil {
		t.Fatal("expected error when exporting redacted copy over source path")
	}
	exportedDocx := filepath.Join(tmp, "架构方案_脱敏.docx")
	if _, err := svc.ExportRedactedDocument(docxDoc.ID, exportedDocx); err != nil {
		t.Fatalf("ExportRedactedDocument: %v", err)
	}
	if st, err := os.Stat(exportedDocx); err != nil || st.Size() == 0 {
		t.Fatalf("exported docx missing or empty: %v", err)
	}

	// Verify RedactHTMLDocument redacts visible text, <script>, <style>, comments, and data-* attributes.
	htmlIn := `<html><head><style>.a{content:"无锡数据运营"}</style></head><body><!-- 无锡数据运营内部注释 --><h1 data-org="无锡数据运营">无锡数据运营平台</h1><script>var k="无锡数据运营";</script></body></html>`
	htmlOut, hHits := svc.RedactHTMLDocument(htmlIn)
	if hHits < 4 || strings.Contains(htmlOut, "无锡数据运营") || !strings.Contains(htmlOut, "⟪ORG_001⟫平台</h1>") {
		t.Fatalf("unexpected RedactHTMLDocument result (hits=%d): %s", hHits, htmlOut)
	}

	// Verify RedactDrawioXML handles both raw and deflate-compressed diagrams.
	rawModel := `<mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="2" value="无锡数据运营网关" vertex="1" parent="1"/></root></mxGraphModel>`
	var compBuf bytes.Buffer
	fw, _ := flate.NewWriter(&compBuf, flate.DefaultCompression)
	_, _ = fw.Write([]byte(url.QueryEscape(rawModel)))
	_ = fw.Close()
	drawioXML := `<mxfile><diagram name="主图">` + rawModel + `</diagram><diagram name="压缩图">` + base64.StdEncoding.EncodeToString(compBuf.Bytes()) + `</diagram></mxfile>`
	redDrawio, dHits := svc.RedactDrawioXML(drawioXML)
	if dHits < 2 || strings.Contains(redDrawio, "无锡数据运营") || !strings.Contains(redDrawio, "⟪ORG_001⟫网关") {
		t.Fatalf("unexpected RedactDrawioXML result (hits=%d): %s", dHits, redDrawio)
	}

	// Verify RedactExcalidrawJSON.
	exOut, exHits := svc.RedactExcalidrawJSON(`{"elements":[{"type":"text","text":"无锡数据运营节点","originalText":"无锡数据运营节点"}]}`)
	if exHits < 2 || strings.Contains(exOut, "无锡数据运营") || !strings.Contains(exOut, "⟪ORG_001⟫节点") {
		t.Fatalf("unexpected RedactExcalidrawJSON result (hits=%d): %s", exHits, exOut)
	}
}

func TestMCPLANBindingAuthCORSAndStdioBridge(t *testing.T) {
	tmp := t.TempDir()
	svc := NewServiceWithDir(filepath.Join(tmp, "db"), nil)
	defer svc.Close()

	// Pick an ephemeral free port so parallel runs never collide.
	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probeLn.Addr().(*net.TCPAddr).Port
	_ = probeLn.Close()

	cfg := svc.MCPConfig()
	cfg.Enabled = true
	cfg.Port = port
	cfg.AllowLAN = false
	if err := svc.UpdateMCPConfig(cfg); err != nil {
		t.Fatalf("UpdateMCPConfig loopback: %v", err)
	}
	defer svc.StopMCP()

	st := svc.MCPStatus()
	if st.AllowLAN || st.ListenAddr != fmt.Sprintf("127.0.0.1:%d", port) {
		t.Fatalf("expected loopback listen addr, got %+v", st)
	}

	// Direct handler test: remote IP must receive 403 Forbidden when AllowLAN is false.
	req403 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req403.RemoteAddr = "192.168.1.88:54321"
	req403.Header.Set("Authorization", "Bearer "+st.Token)
	rec403 := httptest.NewRecorder()
	svc.handleMCPHTTP(rec403, req403)
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for remote IP when AllowLAN=false, got %d", rec403.Code)
	}

	// Enable LAN mode -> restarts on 0.0.0.0:<port>.
	cfg.AllowLAN = true
	if err := svc.UpdateMCPConfig(cfg); err != nil {
		t.Fatalf("UpdateMCPConfig LAN: %v", err)
	}
	stLAN := svc.MCPStatus()
	if !stLAN.AllowLAN || !stLAN.Running || stLAN.ListenAddr != fmt.Sprintf("0.0.0.0:%d", port) {
		t.Fatalf("expected running 0.0.0.0 listen addr, got %+v", stLAN)
	}

	// Verify /health returns lan:true and strict CORS (no wildcard "*", echoes loopback Origin, rejects evil Origin).
	healthReq, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/health", port), nil)
	healthReq.Header.Set("Origin", "http://127.0.0.1:3000")
	healthResp, err := http.DefaultClient.Do(healthReq)
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	healthBody, _ := io.ReadAll(healthResp.Body)
	_ = healthResp.Body.Close()
	if healthResp.StatusCode != http.StatusOK || !strings.Contains(string(healthBody), `"lan":true`) {
		t.Fatalf("unexpected /health response: status=%d body=%s", healthResp.StatusCode, string(healthBody))
	}
	if healthResp.Header.Get("Access-Control-Allow-Origin") != "http://127.0.0.1:3000" {
		t.Fatalf("expected echoed loopback Origin, got %q", healthResp.Header.Get("Access-Control-Allow-Origin"))
	}
	evilReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	evilReq.Header.Set("Origin", "https://evil.example")
	evilReq.Header.Set("Authorization", "Bearer "+stLAN.Token)
	evilRec := httptest.NewRecorder()
	svc.handleMCPHTTP(evilRec, evilReq)
	if evilRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized browser Origin, got %d", evilRec.Code)
	}

	// Verify OPTIONS preflight returns 204.
	optReq := httptest.NewRequest(http.MethodOptions, "/mcp", nil)
	optRec := httptest.NewRecorder()
	svc.handleMCPHTTP(optRec, optReq)
	if optRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for OPTIONS /mcp, got %d", optRec.Code)
	}

	// Verify remote LAN POST without Bearer token returns 401.
	req401 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"ping"}`))
	req401.RemoteAddr = "192.168.1.88:54322"
	rec401 := httptest.NewRecorder()
	svc.handleMCPHTTP(rec401, req401)
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without Bearer token, got %d", rec401.Code)
	}

	// Verify remote LAN POST with valid Bearer token succeeds and tags remote IP in audit log.
	reqOK := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"docs_list_workspaces","arguments":{}}}`))
	reqOK.RemoteAddr = "192.168.1.88:54323"
	reqOK.Header.Set("Authorization", "Bearer "+stLAN.Token)
	reqOK.Header.Set("X-MCP-Client", "RemoteAgent")
	recOK := httptest.NewRecorder()
	svc.handleMCPHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for authorized LAN request, got %d: %s", recOK.Code, recOK.Body.String())
	}
	audits := svc.Audits(5)
	if len(audits) == 0 || !strings.Contains(audits[0].ClientName, "192.168.1.88") {
		t.Fatalf("expected remote LAN IP tagged in audit log, got %+v", audits)
	}

	// Verify ClientConfigJSON("lan") contains Authorization header & port.
	lanJSON := svc.ClientConfigJSON("lan")
	if !strings.Contains(lanJSON, "Bearer "+stLAN.Token) || !strings.Contains(lanJSON, fmt.Sprintf(":%d/mcp", port)) {
		t.Fatalf("unexpected ClientConfigJSON(lan): %s", lanJSON)
	}

	// Verify RunStdioMCPBridge forwards stdio JSON-RPC to the live HTTP endpoint.
	in := strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"ping"}` + "\n")
	var out bytes.Buffer
	if err := RunStdioMCPBridge(context.Background(), in, &out, fmt.Sprintf("http://127.0.0.1:%d/mcp", port), stLAN.Token); err != nil {
		t.Fatalf("RunStdioMCPBridge: %v", err)
	}
	if !strings.Contains(out.String(), `"id":9`) {
		t.Fatalf("unexpected bridge output: %s", out.String())
	}
}

func TestShareInboxStageArchiveCollisionAndWeChatHeal(t *testing.T) {
	// 1. WeChat 4.x TransferTarget sample stub detection & process path guard
	if !IsWeChatTransferTargetStub("Win32 TransferTarget Sample", "Shared via TransferTargetWatcher", "Hello from a Win32 app using TransferTarget.", "", "", 0) {
		t.Fatal("expected WeChat TransferTarget sample stub to be detected")
	}
	if IsWeChatTransferTargetStub("正常文档", "", "Hello from a Win32 app using TransferTarget.", "", "", 1) {
		t.Fatal("must not classify payload with real files as stub")
	}
	if !IsWeChatShareSenderImagePath("shareSender.exe", `C:\Users\luwei\AppData\Roaming\Tencent\xwechat\plugins\WinWeixinShare\shareSender.exe`) {
		t.Fatal("expected WinWeixinShare shareSender.exe path match")
	}
	if IsWeChatShareSenderImagePath("notepad.exe", `C:\Windows\notepad.exe`) {
		t.Fatal("must not match unrelated executable")
	}

	// 2. Stage incoming WeChat batch (file + text + URL) and archive into target subfolder with collision safety
	tmp := t.TempDir()
	wsDir := filepath.Join(tmp, "WorkWS")
	targetSub := filepath.Join(wsDir, "项目A", "需求文档")
	_ = os.MkdirAll(targetSub, 0o755)
	// Pre-populate same-named file to verify collision-safe naming (no silent clobber!)
	_ = os.WriteFile(filepath.Join(targetSub, "会议纪要.md"), []byte("已有原文件内容"), 0o644)

	svc := NewServiceWithDir(filepath.Join(tmp, "db"), nil)
	defer svc.Close()
	ws, err := svc.AddWorkspace(wsDir, "工作区")
	if err != nil {
		t.Fatal(err)
	}

	staged, err := StageSharePayload(svc.ShareInboxDir(), ShareStagePayload{
		SourceApp: "微信",
		Title:     "Q1 评审纪要",
		Text:      "本周评审结论：先落地工作文档微信转发归档。",
		URL:       "https://docs.example.internal/q1",
		Files: []ShareStageFile{
			{Name: "会议纪要.md", Data: []byte("# 新转发的会议纪要\n内容来自微信")},
			{Name: "预算表.csv", Data: []byte("项目,预算\n文档台,100\n")},
		},
	})
	if err != nil {
		t.Fatalf("StageSharePayload: %v", err)
	}
	if len(staged.Files) != 2 {
		t.Fatalf("expected 2 staged files, got %d", len(staged.Files))
	}

	svc.NotifyShareInboxArrived(staged.ID)
	if focus := svc.ConsumePendingShareFocus(); focus != staged.ID {
		t.Fatalf("expected focus %q, got %q", staged.ID, focus)
	}
	if focus2 := svc.ConsumePendingShareFocus(); focus2 != "" {
		t.Fatalf("expected empty second consume, got %q", focus2)
	}

	pending := svc.PendingShareItems()
	if len(pending) != 1 || pending[0].ID != staged.ID {
		t.Fatalf("unexpected pending items: %+v", pending)
	}

	archived, err := svc.ArchiveShareItem(
		staged.ID,
		ws.ID,
		"项目A/需求文档",
		[]string{staged.Files[0].ID, staged.Files[1].ID},
		true,
		"微信评审链接.md",
	)
	if err != nil {
		t.Fatalf("ArchiveShareItem: %v", err)
	}
	if len(archived) != 3 {
		t.Fatalf("expected 3 archived docs (2 files + 1 markdown note), got %d", len(archived))
	}

	// Verify existing file was preserved and colliding file got renamed to "会议纪要 (2).md"
	origRaw, _ := os.ReadFile(filepath.Join(targetSub, "会议纪要.md"))
	if string(origRaw) != "已有原文件内容" {
		t.Fatalf("existing file was overwritten: %q", string(origRaw))
	}
	renamedRaw, err := os.ReadFile(filepath.Join(targetSub, "会议纪要 (2).md"))
	if err != nil || !strings.Contains(string(renamedRaw), "内容来自微信") {
		t.Fatalf("expected collision-safe 会议纪要 (2).md, err=%v raw=%q", err, string(renamedRaw))
	}
	noteRaw, err := os.ReadFile(filepath.Join(targetSub, "微信评审链接.md"))
	if err != nil || !strings.Contains(string(noteRaw), "https://docs.example.internal/q1") {
		t.Fatalf("expected archived markdown note, err=%v raw=%q", err, string(noteRaw))
	}
	if len(svc.PendingShareItems()) != 0 {
		t.Fatalf("expected staged share batch cleaned up after archive")
	}
}

func TestRedactionWordGroupsMergeUngroupSuggestAndMCPHint(t *testing.T) {
	tmp := t.TempDir()
	dbDir := filepath.Join(tmp, "db")
	wsDir := filepath.Join(tmp, "ws")
	_ = os.MkdirAll(wsDir, 0o755)
	_ = os.WriteFile(filepath.Join(wsDir, "合作说明.md"), []byte("无锡国联集团下属无锡国联与国联集团共同由国联控股。"), 0o644)

	svc := NewServiceWithDir(dbDir, nil)
	ws, err := svc.AddWorkspace(wsDir, "工作区")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Add four related org names individually (reproducing user's dictionary)
	e1, _ := svc.AddRedactionEntry("国联", CatOrg, true)
	e2, _ := svc.AddRedactionEntry("无锡国联集团", CatOrg, true)
	e3, _ := svc.AddRedactionEntry("国联集团", CatOrg, true)
	e4, _ := svc.AddRedactionEntry("无锡国联", CatOrg, true)
	if e1.Token != "⟪ORG_001⟫" || e2.Token != "⟪ORG_002⟫" || e3.Token != "⟪ORG_003⟫" || e4.Token != "⟪ORG_004⟫" {
		t.Fatalf("unexpected initial tokens: %s %s %s %s", e1.Token, e2.Token, e3.Token, e4.Token)
	}

	// 2. AutoSuggestRedactionGroups discovers all 4 as 1 cluster rooted at ORG_001
	sugs := svc.AutoSuggestRedactionGroups()
	if len(sugs) != 1 || len(sugs[0].Entries) != 4 || sugs[0].BaseKey != "ORG_001" {
		t.Fatalf("unexpected group suggestions: %+v", sugs)
	}

	// 3. Merge into one sensitive word group -> ORG_001, ORG_001_001, ORG_001_002, ORG_001_003
	base, err := svc.GroupRedactionEntries([]string{e1.ID, e2.ID, e3.ID, e4.ID}, "")
	if err != nil {
		t.Fatalf("GroupRedactionEntries: %v", err)
	}
	if base != "ORG_001" {
		t.Fatalf("expected group base ORG_001, got %q", base)
	}
	if len(svc.AutoSuggestRedactionGroups()) != 0 {
		t.Fatalf("expected no remaining suggestions after merge")
	}

	byPlain := make(map[string]RedactionEntry)
	for _, e := range svc.RedactionEntries() {
		byPlain[e.Plaintext] = e
	}
	if byPlain["国联"].Token != "⟪ORG_001⟫" || byPlain["国联"].IsGroupAlias {
		t.Fatalf("unexpected lead entry: %+v", byPlain["国联"])
	}
	for _, alias := range []string{"无锡国联集团", "国联集团", "无锡国联"} {
		ent := byPlain[alias]
		if ent.GroupKey != "ORG_001" || !ent.IsGroupAlias || !strings.HasPrefix(ent.Token, "⟪ORG_001_") {
			t.Fatalf("expected alias token under ORG_001 for %s, got %+v", alias, ent)
		}
	}

	// 4. Longest-first redaction + 100% lossless round-trip rehydration
	orig := "无锡国联集团下属无锡国联与国联集团共同由国联控股。"
	red := svc.RedactText(orig)
	if strings.Contains(red.RedactedText, "国联") {
		t.Fatalf("redaction leaked plaintext: %q", red.RedactedText)
	}
	if red.HitCount != 4 {
		t.Fatalf("expected 4 hits, got %d (%q)", red.HitCount, red.RedactedText)
	}
	rehyd := svc.RehydrateText(red.RedactedText)
	if rehyd.RestoredText != orig || rehyd.RestoredCount != 4 {
		t.Fatalf("rehydration mismatch: restored=%q count=%d", rehyd.RestoredText, rehyd.RestoredCount)
	}

	// 5. MCP docs_read emits same_entity_groups without exposing plaintext
	hits := svc.ListDocuments(ListFilter{WorkspaceID: ws.ID})
	if len(hits) != 1 {
		t.Fatalf("expected 1 doc, got %d", len(hits))
	}
	argsJSON, _ := json.Marshal(map[string]any{"doc_id": hits[0].Doc.ID})
	resPayload, isErr := svc.callMCPTool("docs_read", argsJSON, "TestAgent")
	if isErr {
		t.Fatalf("docs_read failed: %+v", resPayload)
	}
	resMap := resPayload.(map[string]any)
	groups, ok := resMap["same_entity_groups"].([][]string)
	if !ok || len(groups) != 1 || len(groups[0]) != 4 || groups[0][0] != "⟪ORG_001⟫" {
		t.Fatalf("expected same_entity_groups with 4 ORG_001 tokens, got %#v", resMap["same_entity_groups"])
	}

	// 6. Bulk import with `|` creates a brand-new group automatically
	addedN := svc.BulkImportRedactionLines("星河银行 | 星河金融集团,org", CatTerm)
	if addedN != 2 {
		t.Fatalf("expected 2 grouped entries from bulk import, got %d", addedN)
	}

	// 7. Ungroup detaches an alias cleanly into its own standalone token
	detached, err := svc.UngroupRedactionEntry(byPlain["无锡国联"].ID)
	if err != nil {
		t.Fatalf("UngroupRedactionEntry: %v", err)
	}
	if detached.IsGroupAlias || detached.GroupKey == "ORG_001" {
		t.Fatalf("expected detached standalone token, got %+v", detached)
	}

	// 8. Reopen SQLite DB -> verify alias tokens persist untouched (not overwritten by auto-repair)
	svc.Close()
	reloaded := NewServiceWithDir(dbDir, nil)
	defer reloaded.Close()
	redAfter := reloaded.RedactText("无锡国联集团与国联")
	if !strings.Contains(redAfter.RedactedText, "⟪ORG_001_") || !strings.Contains(redAfter.RedactedText, "⟪ORG_001⟫") {
		t.Fatalf("alias tokens not preserved across DB reload: %q", redAfter.RedactedText)
	}
	if restored := reloaded.RehydrateText(redAfter.RedactedText).RestoredText; restored != "无锡国联集团与国联" {
		t.Fatalf("rehydrate after reload failed: %q", restored)
	}
}

func TestRenderDOCXAndPPTXToRichHTMLRedacted(t *testing.T) {
	tmp := t.TempDir()
	svc := NewServiceWithDir(filepath.Join(tmp, "db"), nil)
	defer svc.Close()

	if _, err := svc.AddRedactionGroup([]string{"国联", "无锡国联集团", "国联集团"}, CatOrg, true, ""); err != nil {
		t.Fatal(err)
	}

	// 1x1 transparent PNG
	pngBytes, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=")

	// Build a rich .docx with styles, split-run entity, instrText PAGEREF, colspan/rowspan/shading table, and PNG image
	docxPath := filepath.Join(tmp, "方案.docx")
	{
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)

		wStyles, _ := zw.Create("word/styles.xml")
		_, _ = wStyles.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:style w:type="paragraph" w:styleId="a1"><w:name w:val="heading 1"/><w:pPr><w:outlineLvl w:val="0"/></w:pPr></w:style>
</w:styles>`))

		wRels, _ := zw.Create("word/_rels/document.xml.rels")
		_, _ = wRels.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rIdImg1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/chart.png"/>
</Relationships>`))

		wImg, _ := zw.Create("word/media/chart.png")
		_, _ = wImg.Write(pngBytes)

		wDoc, _ := zw.Create("word/document.xml")
		_, _ = wDoc.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"
            xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"
            xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"
            xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006">
  <w:body>
    <w:p>
      <w:pPr><w:pStyle w:val="a1"/></w:pPr>
      <w:r><w:t>一、无锡国联集团总览</w:t></w:r>
      <w:r><w:instrText> PAGEREF _Toc123 \h </w:instrText></w:r>
    </w:p>
    <w:p>
      <w:r><w:rPr><w:b/></w:rPr><w:t>无锡</w:t></w:r>
      <w:r><w:t>国联集团</w:t></w:r>
      <w:r><w:t>携手国联推进数字化。</w:t></w:r>
      <mc:Fallback><w:r><w:t>回退重复文本</w:t></w:r></mc:Fallback>
    </w:p>
    <w:p>
      <w:r><w:drawing><a:blip r:embed="rIdImg1"/></w:drawing></w:r>
    </w:p>
    <w:tbl>
      <w:tr>
        <w:trPr><w:tblHeader/></w:trPr>
        <w:tc><w:tcPr><w:gridSpan w:val="2"/><w:shd w:fill="E5E7EB"/></w:tcPr><w:p><w:r><w:t>国联集团架构表</w:t></w:r></w:p></w:tc>
      </w:tr>
      <w:tr>
        <w:tc><w:tcPr><w:vMerge w:val="restart"/></w:tcPr><w:p><w:r><w:t>核心模块</w:t></w:r></w:p></w:tc>
        <w:tc><w:p><w:r><w:t>行一</w:t></w:r></w:p></w:tc>
      </w:tr>
      <w:tr>
        <w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p/></w:tc>
        <w:tc><w:p><w:r><w:t>行二</w:t></w:r></w:p></w:tc>
      </w:tr>
    </w:tbl>
  </w:body>
</w:document>`))
		_ = zw.Close()
		_ = os.WriteFile(docxPath, buf.Bytes(), 0o644)
	}

	docHTML, err := svc.RenderDOCXToRichHTML(docxPath, true)
	if err != nil {
		t.Fatalf("RenderDOCXToRichHTML: %v", err)
	}
	if docHTML.Kind != "word" || docHTML.HitCount < 4 || docHTML.ImageCount != 1 {
		t.Fatalf("unexpected docx rich meta: kind=%s hits=%d imgs=%d", docHTML.Kind, docHTML.HitCount, docHTML.ImageCount)
	}
	if strings.Contains(docHTML.BodyHTML, "国联") || strings.Contains(docHTML.BodyHTML, "PAGEREF") || strings.Contains(docHTML.BodyHTML, "回退重复文本") {
		t.Fatalf("docx rich HTML leaked plaintext or instrText: %s", docHTML.BodyHTML)
	}
	for _, want := range []string{`<h1 id="h-0"`, `⟪ORG_001_001⟫`, `⟪ORG_001⟫`, `⟪ORG_001_002⟫`, `colspan="2"`, `rowspan="2"`, `background:#E5E7EB`, `data:image/png;base64,`} {
		if !strings.Contains(docHTML.BodyHTML, want) {
			t.Fatalf("docx rich HTML missing %q:\n%s", want, docHTML.BodyHTML)
		}
	}
	if len(docHTML.TOC) != 1 || strings.Contains(docHTML.TOC[0].Title, "国联") || !strings.Contains(docHTML.TOC[0].Title, "⟪ORG_001_001⟫") {
		t.Fatalf("unexpected docx TOC: %+v", docHTML.TOC)
	}

	// Build a .pptx with slide title, table & speaker notes
	pptxPath := filepath.Join(tmp, "汇报.pptx")
	{
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		wPres, _ := zw.Create("ppt/presentation.xml")
		_, _ = wPres.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><p:presentation xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><p:sldIdLst><p:sldId id="256" r:id="rId1"/></p:sldIdLst></p:presentation>`))
		wPRels, _ := zw.Create("ppt/_rels/presentation.xml.rels")
		_, _ = wPRels.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`))
		wSRels, _ := zw.Create("ppt/slides/_rels/slide1.xml.rels")
		_, _ = wSRels.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rIdNote" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide" Target="../notesSlides/notesSlide1.xml"/></Relationships>`))
		wSlide, _ := zw.Create("ppt/slides/slide1.xml")
		_, _ = wSlide.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:spTree><p:sp><p:nvSpPr><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>无锡国联集团年度汇报</a:t></a:r></a:p></p:txBody></p:sp><p:sp><p:txBody><a:p><a:r><a:t>由国联集团统筹建设</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`))
		wNote, _ := zw.Create("ppt/notesSlides/notesSlide1.xml")
		_, _ = wNote.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><p:notes xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>仅限国联内部讨论</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:notes>`))
		_ = zw.Close()
		_ = os.WriteFile(pptxPath, buf.Bytes(), 0o644)
	}

	pptHTML, err := svc.RenderPPTXToRichHTML(pptxPath, true)
	if err != nil {
		t.Fatalf("RenderPPTXToRichHTML: %v", err)
	}
	if pptHTML.Kind != "ppt" || pptHTML.SlideCount != 1 || pptHTML.HitCount < 3 {
		t.Fatalf("unexpected pptx rich meta: %+v", pptHTML)
	}
	if strings.Contains(pptHTML.BodyHTML, "国联") {
		t.Fatalf("pptx rich HTML leaked plaintext: %s", pptHTML.BodyHTML)
	}
	for _, want := range []string{`fc-slide`, `⟪ORG_001_001⟫`, `⟪ORG_001_002⟫`, `⟪ORG_001⟫`, `演讲者备注`} {
		if !strings.Contains(pptHTML.BodyHTML, want) {
			t.Fatalf("pptx rich HTML missing %q:\n%s", want, pptHTML.BodyHTML)
		}
	}
}

func TestBatchAddRedactionLines(t *testing.T) {
	svc := NewServiceWithDir(t.TempDir(), nil)
	defer svc.Close()

	// 1. One-per-line batch add ignores blanks, # comments, duplicates, preserves commas inside plaintexts,
	//    and supports optional trailing `,分类` / `，分类` overrides + inline `|` aliases.
	raw := "\n  国联物业  \n# 注释行\n无锡产交所\n国联物业\n张三，人名\nAcme, Inc.\n星河银行 | 星河金融\n"
	added, err := svc.BatchAddRedactionLines(raw, CatOrg, true, false, "")
	if err != nil {
		t.Fatalf("BatchAddRedactionLines: %v", err)
	}
	if len(added) != 6 {
		t.Fatalf("expected 6 deduplicated entries, got %d: %+v", len(added), added)
	}
	byPlain := make(map[string]RedactionEntry, len(added))
	for _, e := range added {
		byPlain[e.Plaintext] = e
	}
	if byPlain["国联物业"].Category != CatOrg || byPlain["无锡产交所"].Category != CatOrg {
		t.Fatalf("expected default CatOrg for plain lines: %+v", byPlain)
	}
	if byPlain["国联物业"].GroupKey == byPlain["无锡产交所"].GroupKey {
		t.Fatalf("independent lines must get distinct tokens: %+v vs %+v", byPlain["国联物业"], byPlain["无锡产交所"])
	}
	if byPlain["张三"].Category != CatPerson {
		t.Fatalf("expected Chinese comma override to CatPerson, got %+v", byPlain["张三"])
	}
	if byPlain["Acme, Inc."].Category != CatOrg {
		t.Fatalf("expected comma inside company name preserved under CatOrg, got %+v", byPlain["Acme, Inc."])
	}
	if byPlain["星河银行"].GroupKey == "" || byPlain["星河银行"].GroupKey != byPlain["星河金融"].GroupKey {
		t.Fatalf("expected inline | aliases to share GroupKey: %+v vs %+v", byPlain["星河银行"], byPlain["星河金融"])
	}

	// 2. groupAllLines merges multi-line aliases into a single shared entity group
	grouped, err := svc.BatchAddRedactionLines("国联\n无锡国联\n无锡国联集团", CatOrg, true, true, "")
	if err != nil {
		t.Fatalf("BatchAddRedactionLines groupAllLines: %v", err)
	}
	if len(grouped) != 3 {
		t.Fatalf("expected 3 grouped entries, got %d", len(grouped))
	}
	baseKey := grouped[0].GroupKey
	if baseKey == "" {
		t.Fatalf("expected non-empty GroupKey on grouped lead: %+v", grouped[0])
	}
	for _, e := range grouped {
		if e.GroupKey != baseKey {
			t.Fatalf("expected all groupAllLines entries to share %s, got %+v", baseKey, e)
		}
	}

	// 3. targetGroupBase appends additional lines onto an existing group
	more, err := svc.BatchAddRedactionLines("国联集团\n国联发展", CatOrg, true, false, baseKey)
	if err != nil {
		t.Fatalf("BatchAddRedactionLines targetGroupBase: %v", err)
	}
	if len(more) != 2 || more[0].GroupKey != baseKey || more[1].GroupKey != baseKey {
		t.Fatalf("expected appended lines in group %s, got %+v", baseKey, more)
	}
}

func TestEnhancedCredentialTableHostAndBoundaryRedaction(t *testing.T) {
	svc := NewServiceWithDir(t.TempDir(), nil)
	defer svc.Close()

	// Even if a short prefix like "qweasdf@" is in the global dict, Pass 1.8 protects the ENTIRE password token!
	if _, err := svc.AddRedactionEntry("qweasdf@", CatTerm, true); err != nil {
		t.Fatal(err)
	}

	// 1. Exact test.txt with trailing `!` AND without trailing `!` -> zero partial leaks, zero misses!
	testTxtWithBang := "admin qweasdf@23412\ntest 1as#68asfga!\n18079143312"
	res1 := svc.RedactText(testTxtWithBang)
	for _, leak := range []string{"qweasdf", "23412", "1as#68asfga", "!", "18079143312"} {
		if strings.Contains(res1.RedactedText, leak) {
			t.Fatalf("test.txt (with !) leaked %q in: %q", leak, res1.RedactedText)
		}
	}
	if !strings.Contains(res1.RedactedText, "admin ⟪SECRET_") || !strings.Contains(res1.RedactedText, "test ⟪SECRET_") || !strings.Contains(res1.RedactedText, "⟪PHONE_") {
		t.Fatalf("expected full SECRET/PHONE tokens for test.txt, got: %q", res1.RedactedText)
	}

	testTxtNoBang := "admin qweasdf@23412\ntest 1as#68asfga\n18079143312"
	res2 := svc.RedactText(testTxtNoBang)
	for _, leak := range []string{"qweasdf", "23412", "1as#68asfga", "18079143312"} {
		if strings.Contains(res2.RedactedText, leak) {
			t.Fatalf("test.txt (without !) leaked %q in: %q", leak, res2.RedactedText)
		}
	}

	// 2. Standalone complex passwords without username prefix
	resStandalone := svc.RedactText("1as#68asfga\nqweasdf@23412\nP@ss<123>?[x]")
	for _, leak := range []string{"1as#68asfga", "qweasdf", "23412", "P@ss", "<123>", "[x]"} {
		if strings.Contains(resStandalone.RedactedText, leak) {
			t.Fatalf("standalone password leaked %q in: %q", leak, resStandalone.RedactedText)
		}
	}

	// 3. URL inline credentials, GitLab token, slash user/pass, standalone line after account, SQL, Base64 user:pass, 32/64 hex, internal domain
	credDoc := strings.Join([]string{
		"git clone http://root:glpat-AbCdEf1234567890@10.20.30.40/team/repo.git",
		"https://deploy:P@ss<123>?@git.corp.local/app.git",
		"admin/Abc<123>?~^",
		"root / P@ss(2026){!}",
		"postgres",
		"Xk9mP2qL7vR4",
		`ALTER USER 'app'@'%' IDENTIFIED BY "My#Pass!2026";`,
		"Authorization: Basic YWRtaW46UCNzc3cwcmQh",
		"单独Base64: YWRtaW46UCNzc3cwcmQh",
		"AK: a1b2c3d4e5f60718293a4b5c6d7e8f90",
		"sha256: 535fe3a0c827075b4c323bfad5b2cec0271892f150cc2cb303477825aa88e7be",
		"10.20.30.40  grafana.guolian.cn",
		"公开链接 https://github.com/glwlg/Ariadne 文件 test.txt",
	}, "\n")
	resCred := svc.RedactText(credDoc)
	for _, leak := range []string{
		"glpat-AbCdEf1234567890", "10.20.30.40", "P@ss<123>?", "git.corp.local",
		"Abc<123>?~^", "P@ss(2026){!}", "Xk9mP2qL7vR4", "My#Pass!2026",
		"YWRtaW46UCNzc3cwcmQh", "a1b2c3d4e5f60718293a4b5c6d7e8f90", "grafana.guolian.cn",
	} {
		if strings.Contains(resCred.RedactedText, leak) {
			t.Fatalf("credential doc leaked %q in:\n%s", leak, resCred.RedactedText)
		}
	}
	// Verify benign sha256 checksum & public URL/filename are NOT falsely redacted
	for _, keep := range []string{"535fe3a0c827075b4c323bfad5b2cec0271892f150cc2cb303477825aa88e7be", "github.com", "test.txt"} {
		if !strings.Contains(resCred.RedactedText, keep) {
			t.Fatalf("benign value %q was falsely redacted in:\n%s", keep, resCred.RedactedText)
		}
	}
	// Verify high-risk secrets are NEVER rehydrated back
	rehyd := svc.RehydrateText(resCred.RedactedText)
	for _, secret := range []string{"glpat-AbCdEf1234567890", "My#Pass!2026", "Xk9mP2qL7vR4", "Abc<123>?~^"} {
		if strings.Contains(rehyd.RestoredText, secret) {
			t.Fatalf("secret %q must never rehydrate: %s", secret, rehyd.RestoredText)
		}
	}

	// 4. Markdown pipe-table & Spreadsheet whole-cell redaction by column header
	mdTable := strings.Join([]string{
		"| 系统 | 用户名 | 密码 | Access Key | 密码策略 |",
		"| --- | --- | --- | --- | --- |",
		"| Grafana | admin | <a?b[c](d){e}/~^> | 9f8e7d6c5b4a3210fedcba9876543210 | 至少8位 |",
		"| Harbor | ops | simplepass | - | 定期更换 |",
	}, "\n")
	resTbl := svc.RedactText(mdTable)
	for _, leak := range []string{"<a?b[c](d){e}/~^>", "9f8e7d6c5b4a3210fedcba9876543210", "simplepass"} {
		if strings.Contains(resTbl.RedactedText, leak) {
			t.Fatalf("table cell leaked %q in:\n%s", leak, resTbl.RedactedText)
		}
	}
	if !strings.Contains(resTbl.RedactedText, "至少8位") || !strings.Contains(resTbl.RedactedText, "定期更换") {
		t.Fatalf("non-secret policy column should remain intact:\n%s", resTbl.RedactedText)
	}

	redSheets, sheetHits := svc.RedactSpreadsheetSheets([]SpreadsheetSheet{
		{
			Name: "账号表",
			Rows: [][]string{
				{"系统", "账号", "密码", "SecretKey"},
				{"Redis", "default", "plainword", "sk_live_abc123"},
				{"Nginx", "ops", "-", "无"},
			},
		},
	})
	if sheetHits < 2 || !strings.HasPrefix(redSheets[0].Rows[1][2], "⟪SECRET_") || !strings.HasPrefix(redSheets[0].Rows[1][3], "⟪SECRET_") {
		t.Fatalf("spreadsheet sensitive columns not fully redacted: hits=%d rows=%+v", sheetHits, redSheets[0].Rows)
	}
	if redSheets[0].Rows[2][2] != "-" || redSheets[0].Rows[2][3] != "无" {
		t.Fatalf("spreadsheet benign placeholders should stay intact: %+v", redSheets[0].Rows[2])
	}

	// 5. NER span boundary expansion never leaves trailing digits or `!` outside tokens & promotes password-like `account`
	line1 := "admin qweasdf@23412"
	sp1, ok1 := finalizeLocalModelSpan(line1, 6, 14, "account", 0.95) // partial "qweasdf@"
	if !ok1 || sp1.Text != "qweasdf@23412" || sp1.Category != CatSecret || sp1.Rehydratable {
		t.Fatalf("expected expanded CatSecret span for qweasdf@23412, got ok=%v sp=%+v", ok1, sp1)
	}
	line2 := "test 1as#68asfga!"
	sp2, ok2 := finalizeLocalModelSpan(line2, 5, 16, "common_secret", 0.95) // partial "1as#68asfga" missing "!"
	if !ok2 || sp2.Text != "1as#68asfga!" || sp2.Category != CatSecret {
		t.Fatalf("expected expanded span including trailing '!', got ok=%v sp=%+v", ok2, sp2)
	}

	// 6. Technical prose false-positive safety check
	prose := "平台基于 ACP 4.3 构建，Kubernetes 1.28 + RocketMQ + Kyverno + qiankun，版本 v3.2.1-beta.1，日期 2026-12-30 14:30:00，路径 src/main.go 与 /var/log/nginx/access.log，容量 4.20 GB / 354 / 202 个，密码策略：长度不少于 8 位。"
	if resProse := svc.RedactText(prose); resProse.HitCount != 0 {
		t.Fatalf("unexpected false positives on normal technical prose (hits=%d): %q", resProse.HitCount, resProse.RedactedText)
	}

	// 7. MCP AccessDeny enforcement across case-insensitive paths, docs_update_metadata, and docs_list_snapshots
	wsDir := t.TempDir()
	credFile := filepath.Join(wsDir, "09_账号与凭证", "test.txt")
	_ = os.MkdirAll(filepath.Dir(credFile), 0o755)
	_ = os.WriteFile(credFile, []byte(testTxtWithBang), 0o644)
	ws, err := svc.AddWorkspace(wsDir, "工作区")
	if err != nil {
		t.Fatal(err)
	}
	hits := svc.ListDocuments(ListFilter{WorkspaceID: ws.ID})
	if len(hits) != 1 {
		t.Fatalf("expected 1 doc, got %d", len(hits))
	}
	if _, err := svc.SetDirPolicy(ws.ID, "09_账号与凭证", AccessDeny); err != nil {
		t.Fatal(err)
	}
	metaArgs, _ := json.Marshal(map[string]any{"doc_id": hits[0].Doc.ID, "tags": []string{"x"}})
	if _, isErr := svc.callMCPTool("docs_update_metadata", metaArgs, "TestAgent"); !isErr {
		t.Fatal("expected docs_update_metadata denied on AccessDeny directory")
	}
	readArgs, _ := json.Marshal(map[string]any{"doc_id": hits[0].Doc.ID})
	if _, isErr := svc.callMCPTool("docs_read", readArgs, "TestAgent"); !isErr {
		t.Fatal("expected docs_read denied on AccessDeny directory")
	}
}

func buildMinimalTestXLSX(t *testing.T, sheetName string, sharedStrings []string, inlineCellText string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	wWB, _ := zw.Create("xl/workbook.xml")
	_, _ = fmt.Fprintf(wWB, `<?xml version="1.0" encoding="UTF-8"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheets><sheet name="%s" sheetId="1" r:id="rId1"/></sheets></workbook>`, xmlEscapeString(sheetName))

	wSS, _ := zw.Create("xl/sharedStrings.xml")
	var ss strings.Builder
	ss.WriteString(`<?xml version="1.0" encoding="UTF-8"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	for _, item := range sharedStrings {
		ss.WriteString(`<si><t>`)
		ss.WriteString(xmlEscapeString(item))
		ss.WriteString(`</t></si>`)
	}
	ss.WriteString(`</sst>`)
	_, _ = wSS.Write([]byte(ss.String()))

	wSh, _ := zw.Create("xl/worksheets/sheet1.xml")
	var sh strings.Builder
	sh.WriteString(`<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	for i := range sharedStrings {
		fmt.Fprintf(&sh, `<row r="%d"><c r="A%d" t="s"><v>%d</v></c></row>`, i+1, i+1, i)
	}
	if inlineCellText != "" {
		r := len(sharedStrings) + 1
		fmt.Fprintf(&sh, `<row r="%d"><c r="A%d" t="inlineStr"><is><t>%s</t></is></c></row>`, r, r, xmlEscapeString(inlineCellText))
	}
	sh.WriteString(`</sheetData></worksheet>`)
	_, _ = wSh.Write([]byte(sh.String()))

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestOverwriteBinaryOOXMLAndRestartRehydration(t *testing.T) {
	dbDir := t.TempDir()
	wsDir := t.TempDir()
	xlsxPath := filepath.Join(wsDir, "可信空间地址.xlsx")
	origXLSX := buildMinimalTestXLSX(t, "节点地址", []string{"门户", "10.10.1.1:5680", "路由节点", "10.10.1.4:8443", "本地连接器", "10.10.1.15:8443"}, "")
	if err := os.WriteFile(xlsxPath, origXLSX, 0o644); err != nil {
		t.Fatal(err)
	}

	svc := NewServiceWithDir(dbDir, nil)
	ws, err := svc.AddWorkspace(wsDir, "工作区")
	if err != nil {
		t.Fatal(err)
	}
	orgEntry, err := svc.AddRedactionEntry("国联&数据<部>", CatOrg, true)
	if err != nil {
		t.Fatal(err)
	}
	dictSecretEntry, err := svc.AddRedactionEntry("TopSecret!9988", CatSecret, true)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Read via MCP -> generates deterministic runtime IP tokens (10.10.1.1, 10.10.1.4, 10.10.1.15) & blocks secrets
	hits := svc.ListDocuments(ListFilter{WorkspaceID: ws.ID})
	if len(hits) != 1 {
		t.Fatalf("expected 1 xlsx doc, got %d", len(hits))
	}
	docID := hits[0].Doc.ID
	readArgs, _ := json.Marshal(map[string]any{"doc_id": docID})
	readRes, isErr := svc.callMCPTool("docs_read", readArgs, "Antigravity")
	if isErr {
		t.Fatalf("docs_read failed: %+v", readRes)
	}
	content := readRes.(map[string]any)["content"].(string)
	if strings.Contains(content, "10.10.1.4") || strings.Contains(content, "10.10.1.15") {
		t.Fatalf("expected IPs redacted in docs_read: %s", content)
	}
	// Resolve the assigned tokens for each IP and a blocked secret
	redCheck := svc.RedactText("10.10.1.1 | 10.10.1.4 | 10.10.1.15 | sk-prod-1234567890abcdef1234")
	var ip1Tok, ip4Tok, ip15Tok, secretTok string
	for _, sp := range redCheck.Spans {
		switch sp.Plaintext {
		case "10.10.1.1":
			ip1Tok = sp.Token
		case "10.10.1.4":
			ip4Tok = sp.Token
		case "10.10.1.15":
			ip15Tok = sp.Token
		case "sk-prod-1234567890abcdef1234":
			secretTok = sp.Token
		}
	}
	if ip1Tok == "" || ip4Tok == "" || ip15Tok == "" || secretTok == "" {
		t.Fatalf("missing expected tokens from RedactText: %+v", redCheck.Spans)
	}

	// 2. Restart Fancun Service (simulating app restart between docs_read and docs_overwrite_file!)
	svc.Close()
	svc2 := NewServiceWithDir(dbDir, nil)
	defer svc2.Close()
	// Runtime IP tokens MUST survive restart without appearing in Global Dictionary UI!
	if len(svc2.RedactionEntries()) != 2 {
		t.Fatalf("Global Dictionary must still contain only user entries (2), got %+v", svc2.RedactionEntries())
	}

	// 3. Agent constructs complete .xlsx using redacted tokens (sharedStrings, inlineStr, sheet name, AND blocked secrets!)
	//    and writes it back via MCP `docs_overwrite_file` with `content_base64`.
	agentXLSX := buildMinimalTestXLSX(
		t,
		orgEntry.Token+"地址",
		[]string{
			"门户", ip1Tok + ":5680",
			"连接器路由节点", "https://" + ip4Tok + ":8443",
			"归属", orgEntry.Token + "云",
			"禁止还原运行时密钥", secretTok,
			"禁止还原词典密钥", dictSecretEntry.Token,
		},
		"http://"+ip15Tok+":8392",
	)
	owArgs, _ := json.Marshal(map[string]any{
		"doc_id":         docID,
		"content_base64": base64.StdEncoding.EncodeToString(agentXLSX),
	})
	owRes, isErr := svc2.callMCPTool("docs_overwrite_file", owArgs, "Antigravity")
	if isErr {
		t.Fatalf("docs_overwrite_file binary xlsx failed: %+v", owRes)
	}
	owMap := owRes.(map[string]any)
	restoredN := owMap["restored_tokens"].(int)
	blockedN := owMap["blocked_secrets"].(int)
	if restoredN < 5 || blockedN != 1 {
		t.Fatalf("expected >=5 restored tokens and 1 blocked dict secret in binary .xlsx overwrite, got %+v", owMap)
	}
	snapID := owMap["snapshot_id"].(string)

	// 4. Verify on-disk .xlsx is valid OOXML ZIP with real plaintext IPs + XML-escaped org name (ZERO reversible placeholders!)
	diskBytes, err := os.ReadFile(xlsxPath)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(diskBytes), int64(len(diskBytes)))
	if err != nil {
		t.Fatalf("rehydrated .xlsx is not valid zip: %v", err)
	}
	var allXML strings.Builder
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		allXML.Write(b)
	}
	xmlDump := allXML.String()
	for _, want := range []string{"10.10.1.1:5680", "https://10.10.1.4:8443", "http://10.10.1.15:8392", "国联&amp;数据&lt;部&gt;"} {
		if !strings.Contains(xmlDump, want) {
			t.Fatalf("rehydrated .xlsx missing expected plaintext %q:\n%s", want, xmlDump)
		}
	}
	for _, leakedTok := range []string{ip1Tok, ip4Tok, ip15Tok, orgEntry.Token} {
		if strings.Contains(xmlDump, leakedTok) {
			t.Fatalf("reversible token %q remained unrestored in .xlsx:\n%s", leakedTok, xmlDump)
		}
	}
	if strings.Contains(xmlDump, "sk-prod-1234567890abcdef1234") || strings.Contains(xmlDump, "TopSecret!9988") {
		t.Fatalf("high-risk secret must NEVER be rehydrated into .xlsx!")
	}

	// 5. Immediately calling docs_read after overwrite re-redacts the restored IPs/org (NOT redacted_count: 0!)
	readAfter, isErr := svc2.callMCPTool("docs_read", readArgs, "Antigravity")
	if isErr {
		t.Fatalf("docs_read after overwrite failed: %+v", readAfter)
	}
	afterMap := readAfter.(map[string]any)
	if afterMap["redacted_count"].(int) < 4 {
		t.Fatalf("expected docs_read after overwrite to re-redact >=4 entities, got %+v", afterMap)
	}

	// 6. Verify snapshot has readable diff preview and 1-click Rollback restores exact original bytes
	snap, ok := svc2.GetSnapshot(snapID)
	if !ok || snap.RestoredTokens < 5 || !strings.Contains(snap.DiffPreview, "@@") {
		t.Fatalf("expected rich diff preview on binary xlsx snapshot, got ok=%v snap=%+v", ok, snap)
	}
	if _, err := svc2.RollbackSnapshot(snapID); err != nil {
		t.Fatalf("RollbackSnapshot: %v", err)
	}
	rolledBack, _ := os.ReadFile(xlsxPath)
	if !bytes.Equal(rolledBack, origXLSX) {
		t.Fatalf("rollback bytes did not match original .xlsx")
	}

	// 7. Verify cross-run split token inside .docx (`<w:t>⟪ORG_</w:t><w:t>001⟫</w:t>`), XML numeric entities (`&#10218;`),
	//    and `.rels` hyperlink targets (literal & percent-encoded) all rehydrate cleanly!
	docxPath := filepath.Join(wsDir, "跨Run测试.docx")
	var docxBuf bytes.Buffer
	dzw := zip.NewWriter(&docxBuf)
	dw, _ := dzw.Create("word/document.xml")
	tokRunes := []rune(orgEntry.Token)
	partA, partB := string(tokRunes[:4]), string(tokRunes[4:])
	ip4Body := strings.TrimSuffix(strings.TrimPrefix(ip4Tok, "⟪"), "⟫")
	ip15Body := strings.TrimSuffix(strings.TrimPrefix(ip15Tok, "⟪"), "⟫")
	_, _ = fmt.Fprintf(dw, `<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>%s</w:t></w:r><w:r><w:t>%s</w:t></w:r></w:p><w:p><w:r><w:t>&#10218;%s&#10219;</w:t></w:r></w:p></w:body></w:document>`, xmlEscapeString(partA), xmlEscapeString(partB), ip4Body)
	rw, _ := dzw.Create("word/_rels/document.xml.rels")
	_, _ = fmt.Fprintf(rw, `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Target="https://%%E2%%9F%%AA%s%%E2%%9F%%AB:8392" TargetMode="External"/></Relationships>`, ip15Body)
	_ = dzw.Close()
	outDocx, rDocx, _, err := svc2.RehydrateBinaryPayload(docxPath, docxBuf.Bytes())
	if err != nil || rDocx != 3 {
		t.Fatalf("expected 3 docx rehydrations (cross-run + entity + rels), got r=%d err=%v", rDocx, err)
	}
	dzr, _ := zip.NewReader(bytes.NewReader(outDocx), int64(len(outDocx)))
	var docxDump strings.Builder
	for _, f := range dzr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		docxDump.Write(b)
	}
	for _, want := range []string{"国联&amp;数据&lt;部&gt;", "10.10.1.4", "https://10.10.1.15:8392"} {
		if !strings.Contains(docxDump.String(), want) {
			t.Fatalf("docx rehydration missing %q: %s", want, docxDump.String())
		}
	}
}

func TestPDFToUnicodeCMapExtractionAndGarbledFilter(t *testing.T) {
	// 1. Build a synthetic PDF with a ToUnicode CMap (beginbfchar + beginbfrange) and TJ hex/paren glyphs
	cmapStream := `
/CIDInit /ProcSet findresource begin
begincmap
1 beginbfchar
<0001> <6E17>
endbfchar
1 beginbfrange
<0002> <0003> [<900F> <62A5>]
endbfrange
1 beginbfchar
<0004> <544A>
endbfchar
endcmap`
	contentStream := "BT\n/F1 12 Tf\n[<00010002> -20 <00030004>] TJ\n0 -16 Td\n(10.20.30.40) Tj\nET\n"
	pdfRaw := fmt.Sprintf("%%PDF-1.4\n1 0 obj\n<< /Type /Page /Resources << /Font << /F1 2 0 R >> >> >>\nendobj\n2 0 obj\n<< /Type /Font /Subtype /Type0 /ToUnicode 3 0 R >>\nendobj\n3 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\n4 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\n%%%%EOF\n",
		len(cmapStream), cmapStream, len(contentStream), contentStream)

	pdfPath := filepath.Join(t.TempDir(), "360渗透报告.pdf")
	if err := os.WriteFile(pdfPath, []byte(pdfRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	ext := extractPDF(pdfPath)
	if !strings.Contains(ext.Text, "渗透报告") || !strings.Contains(ext.Text, "10.20.30.40") {
		t.Fatalf("expected ToUnicode CMap decoded Chinese + IP from PDF, got %+v", ext)
	}

	// 2. Verify unmapped custom-CID mojibake like `- L$ \ ! #` is filtered out cleanly
	if !looksLikeGarbledPDFLine(`- L$ \ ! # ) *`) {
		t.Fatal("expected garbled custom-CID noise filtered out")
	}
	if looksLikeGarbledPDFLine("渗透复测报告 10.20.30.40") || looksLikeGarbledPDFLine("https://10.20.30.40:8443/api") {
		t.Fatal("legitimate Chinese/URL lines must NOT be filtered as garbled")
	}
}

func TestWriteRedactedOOXMLCanonicalZipAndAtomicSafety(t *testing.T) {
	dbDir := t.TempDir()
	outDir := t.TempDir()
	svc := NewServiceWithDir(dbDir, nil)
	defer svc.Close()

	// Build a tricky Apache-POI / DBeaver-style .xlsx with:
	// - directory entries (xl/, xl/worksheets/)
	// - stale ZIP64 / UT Extra fields + Flags=0x08 data descriptors
	// - backslash/leading-slash entry path and duplicate entry
	// - CDATA cell & multiline SQL containing & < > and sensitive IP
	srcPath := filepath.Join(outDir, "数据中台任务情况.xlsx")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	poiExtra := []byte{0x01, 0x00, 0x10, 0x00, 99, 0, 0, 0, 0, 0, 0, 0, 88, 0, 0, 0, 0, 0, 0, 0}
	addPart := func(name, content string) {
		hdr := &zip.FileHeader{
			Name:     name,
			Method:   zip.Deflate,
			Flags:    0x0808,
			Extra:    append([]byte(nil), poiExtra...),
			Modified: time.Now(),
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, content)
	}
	_, _ = zw.Create("xl/")
	_, _ = zw.Create("xl/worksheets/")
	addPart("[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>
  <Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
  <Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/>
</Types>`)
	addPart("_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>
</Relationships>`)
	addPart("xl/workbook.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets><sheet name="ResultSet" sheetId="1" r:id="rId1"/></sheets>
</workbook>`)
	addPart("xl/_rels/workbook.xml.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/>
</Relationships>`)
	addPart("xl/sharedStrings.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="2" uniqueCount="2">
  <si><t>员工数据开发应用</t></si>
  <si><t>SELECT * FROM t WHERE ip='10.20.30.40' &amp; a&lt;b</t></si>
</sst>`)
	addPart("xl/worksheets/sheet1.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <sheetData>
    <row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row>
    <row r="2"><c r="A2" t="inlineStr"><is><t><![CDATA[host=10.20.30.41 && a < b]]></t></is></c></row>
    <row r="3"><c r="A3" t="inlineStr"><is><t>员工数据开发应用</t></is></c></row>
  </sheetData>
</worksheet>`)
	// Duplicate part should be deduplicated cleanly
	addPart("xl/workbook.xml", `<dup/>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	dstPath := filepath.Join(outDir, "数据中台任务情况_脱敏.xlsx")
	hits, err := svc.WriteRedactedOOXML(srcPath, dstPath)
	if err != nil {
		t.Fatalf("WriteRedactedOOXML failed: %v", err)
	}
	if hits < 2 {
		t.Fatalf("expected >=2 redacted hits, got %d", hits)
	}

	// Verify output archive has canonical PKZIP 2.0 headers (no data descriptor, no stale Extra, no dirs, no dups)
	// and every XML part is strictly well-formed.
	zr, err := zip.OpenReader(dstPath)
	if err != nil {
		t.Fatalf("output xlsx unreadable: %v", err)
	}
	defer zr.Close()
	names := make(map[string]bool)
	var allXML strings.Builder
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			t.Fatalf("unexpected directory entry in canonical xlsx: %q", f.Name)
		}
		if names[f.Name] {
			t.Fatalf("duplicate zip entry in output xlsx: %q", f.Name)
		}
		names[f.Name] = true
		if f.Flags&0x08 != 0 {
			t.Fatalf("entry %q still has data descriptor flag 0x08: flags=0x%x", f.Name, f.Flags)
		}
		if f.ReaderVersion != 20 {
			t.Fatalf("entry %q ReaderVersion=%d, want 20", f.Name, f.ReaderVersion)
		}
		if len(f.Extra) != 0 {
			t.Fatalf("entry %q retained stale Extra bytes: %x", f.Name, f.Extra)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open entry %q: %v", f.Name, err)
		}
		raw, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read entry %q: %v", f.Name, err)
		}
		if strings.HasSuffix(strings.ToLower(f.Name), ".xml") || strings.HasSuffix(strings.ToLower(f.Name), ".rels") {
			if err := validateXMLBytes(raw); err != nil {
				t.Fatalf("entry %q invalid XML: %v\n%s", f.Name, err, string(raw))
			}
		}
		allXML.Write(raw)
	}
	dump := allXML.String()
	if strings.Contains(dump, "10.20.30.40") || strings.Contains(dump, "10.20.30.41") {
		t.Fatalf("sensitive IPs leaked into redacted xlsx:\n%s", dump)
	}
	if !strings.Contains(dump, "⟪IP_") || !strings.Contains(dump, "&amp;&amp; a &lt; b") {
		t.Fatalf("expected redacted IP token and XML-escaped CDATA content:\n%s", dump)
	}

	// Verify no leftover temp files in outDir
	ents, _ := os.ReadDir(outDir)
	for _, e := range ents {
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file in export dir: %s", e.Name())
		}
	}

	// Verify atomic safety: corrupt source must never leave a partial destination file behind.
	badSrc := filepath.Join(outDir, "bad.xlsx")
	badDst := filepath.Join(outDir, "bad_out.xlsx")
	_ = os.WriteFile(badSrc, []byte("not a zip"), 0o644)
	if _, err := svc.WriteRedactedOOXML(badSrc, badDst); err == nil {
		t.Fatal("expected error for corrupt source xlsx")
	}
	if _, err := os.Stat(badDst); !os.IsNotExist(err) {
		t.Fatalf("corrupt source must not create destination file, stat err=%v", err)
	}
}

func makeTestZipBytes(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestShareInboxWeChatZipAutoUnpackAndSmartSelection(t *testing.T) {
	tmp := t.TempDir()
	wsDir := filepath.Join(tmp, "WorkRoot")
	_ = os.MkdirAll(filepath.Join(wsDir, "交付"), 0o755)
	svc := NewServiceWithDir(filepath.Join(tmp, "state"), nil)
	defer svc.Close()
	ws, err := svc.AddWorkspace(wsDir, "工作")
	if err != nil {
		t.Fatal(err)
	}

	// Build a realistic minimal .xlsx (itself a PKZIP) + WeChat transcript bundled inside 聊天记录_20261231_111616.zip
	xlsxBytes := makeTestZipBytes(t, map[string][]byte{
		"[Content_Types].xml": []byte(`<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`),
		"xl/workbook.xml":     []byte(`<?xml version="1.0" encoding="UTF-8"?><workbook/>`),
	})
	wechatZip := makeTestZipBytes(t, map[string][]byte{
		"聊天记录.txt":           []byte("·郭路伟\n2026年12月31日 09:58\n[文件] 数据中台任务情况.xlsx\n[文件] 接口说明.txt\n"),
		"files/数据中台任务情况.xlsx": xlsxBytes,
		"files/接口说明.txt":      []byte("这是一份真实转发的接口说明文本文档"),
		"__MACOSX/._junk":    []byte("ignore"),
	})

	staged, err := StageSharePayload(svc.ShareInboxDir(), ShareStagePayload{
		SourceApp: "微信",
		Files: []ShareStageFile{
			{Name: "聊天记录_20261231_111616.zip", Data: wechatZip},
		},
	})
	if err != nil {
		t.Fatalf("StageSharePayload: %v", err)
	}
	if !staged.ExtractedFromZip || !staged.ZipUnpacked {
		t.Fatalf("expected ExtractedFromZip=true and ZipUnpacked=true, got %+v", staged)
	}
	if !strings.Contains(staged.Text, "数据中台任务情况.xlsx") {
		t.Fatalf("expected chat transcript extracted into Text, got %q", staged.Text)
	}
	// Expect 3 staged entries: 2 extracted real docs FIRST (xlsx + txt), plus original wrapper .zip last;
	// synthetic 聊天记录.txt and __MACOSX junk must NOT be staged as files.
	if len(staged.Files) != 3 {
		t.Fatalf("expected 3 staged files (2 extracted + 1 wrapper zip), got %d: %+v", len(staged.Files), staged.Files)
	}
	extractedNames := make(map[string]bool)
	for _, f := range staged.Files {
		if f.FromArchive {
			extractedNames[f.Name] = true
		}
	}
	if !extractedNames["数据中台任务情况.xlsx"] || !extractedNames["接口说明.txt"] {
		t.Fatalf("expected extracted xlsx and txt attachments, got %+v", staged.Files)
	}
	if staged.Files[len(staged.Files)-1].FromArchive || staged.Files[len(staged.Files)-1].Name != "聊天记录_20261231_111616.zip" {
		t.Fatalf("expected wrapper zip placed last as fallback, got %+v", staged.Files)
	}

	// Smart default selection selects ONLY the 2 extracted docs, leaving the wrapper .zip unchecked!
	defIDs := staged.DefaultSelectedFileIDs()
	if len(defIDs) != 2 {
		t.Fatalf("expected 2 default selected IDs (excluding wrapper zip), got %v", defIDs)
	}
	for _, id := range defIDs {
		if id == staged.Files[len(staged.Files)-1].ID {
			t.Fatal("wrapper .zip must NOT be checked by default when inner files were unpacked")
		}
	}

	// Archiving with nil selectedFileIDs uses smart defaults: ONLY real files land in workspace!
	archived, err := svc.ArchiveShareItem(staged.ID, ws.ID, "交付", nil, false, "")
	if err != nil {
		t.Fatalf("ArchiveShareItem: %v", err)
	}
	if len(archived) != 2 {
		t.Fatalf("expected 2 archived docs, got %d: %+v", len(archived), archived)
	}
	gotXlsx, err := os.ReadFile(filepath.Join(wsDir, "交付", "数据中台任务情况.xlsx"))
	if err != nil || !bytes.Equal(gotXlsx, xlsxBytes) {
		t.Fatalf("archived xlsx mismatch: err=%v len=%d", err, len(gotXlsx))
	}
	if _, err := os.Stat(filepath.Join(wsDir, "交付", "聊天记录_20261231_111616.zip")); !os.IsNotExist(err) {
		t.Fatalf("wrapper zip should not have been copied to workspace")
	}

	// Also verify backward-compatible lazy unpacking for legacy pre-upgrade staged .zip items!
	legacyDir := filepath.Join(svc.ShareInboxDir(), "sh_legacy_001")
	legacyFilesDir := filepath.Join(legacyDir, "files")
	_ = os.MkdirAll(legacyFilesDir, 0o755)
	legacyZipPath := filepath.Join(legacyFilesDir, "聊天记录_legacy.zip")
	_ = os.WriteFile(legacyZipPath, wechatZip, 0o644)
	legacyItem := ShareInboxItem{
		ID:        "sh_legacy_001",
		CreatedAt: time.Now().Unix(),
		SourceApp: "微信",
		Files: []ShareInboxFile{
			{ID: "f1", Name: "聊天记录_legacy.zip", StagedPath: legacyZipPath, Size: int64(len(wechatZip))},
		},
	}
	if err := writeShareInboxMeta(legacyDir, legacyItem); err != nil {
		t.Fatal(err)
	}
	pending := svc.PendingShareItems()
	if len(pending) != 1 || !pending[0].ExtractedFromZip || len(pending[0].Files) != 3 {
		t.Fatalf("expected PendingShareItems to lazily unpack legacy zip batch, got %+v", pending)
	}
}

func TestParseSpreadsheetRelsCaseInsensitiveAndMarkdownFallback(t *testing.T) {
	tmp := t.TempDir()
	xlsxPath := filepath.Join(tmp, "2026年度绩效考核表-员工&子企业中层-测试.xlsx")
	// Simulate non-standard OOXML zip: mixed-case SharedStrings + custom rel target xl/worksheets/eval_2026.xml
	raw := makeTestZipBytes(t, map[string][]byte{
		"XL/SharedStrings.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?>
<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <si><t>无锡数据集团有限公司 2026年度考核表</t></si>
  <si><t>姓名</t></si>
  <si><t>张三</t></si>
</sst>`),
		"xl/workbook.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets><sheet name="员工-年度" sheetId="1" r:id="rIdCustom1"/></sheets>
</workbook>`),
		"xl/_rels/workbook.xml.rels": []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rIdCustom1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="/xl/Worksheets/eval_2026.xml"/>
</Relationships>`),
		"xl/Worksheets/eval_2026.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <sheetData>
    <row r="1"><c r="A1" t="s"><v>0</v></c></row>
    <row r="2"><c r="A2" t="s"><v>1</v></c><c r="B2" t="s"><v>2</v></c></row>
  </sheetData>
</worksheet>`),
	})
	if err := os.WriteFile(xlsxPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	sheets := ParseSpreadsheetSheets(xlsxPath)
	if len(sheets) != 1 || sheets[0].Name != "员工-年度" || len(sheets[0].Rows) != 2 {
		t.Fatalf("expected 1 sheet 员工-年度 with 2 rows, got %+v", sheets)
	}
	if sheets[0].Rows[1][0] != "姓名" || sheets[0].Rows[1][1] != "张三" {
		t.Fatalf("unexpected sheet cells: %+v", sheets[0].Rows)
	}

	ext := ExtractDocumentContent(xlsxPath, KindExcel)
	if !strings.Contains(ext.Text, "## 员工-年度") || !strings.Contains(ext.Text, "无锡数据集团有限公司") {
		t.Fatalf("unexpected extracted markdown: %q", ext.Text)
	}

	// Verify Markdown fallback parser reconstructs identical sheet structure when file is locked on disk
	rebuilt := ParseSpreadsheetSheetsFromMarkdown(ext.Text, ext.SheetNames)
	if len(rebuilt) != 1 || rebuilt[0].Name != "员工-年度" || len(rebuilt[0].Rows) != 2 {
		t.Fatalf("markdown fallback mismatch: %+v", rebuilt)
	}
	if rebuilt[0].Rows[1][1] != "张三" {
		t.Fatalf("expected 张三 in rebuilt row, got %+v", rebuilt[0].Rows)
	}
}
