package workdocs

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func buildTestZipBytes(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func readZipMemberString(t *testing.T, zipPath, member string) (string, bool) {
	t.Helper()
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if strings.EqualFold(normalizeOOXMLZipName(f.Name), member) {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(rc)
			_ = rc.Close()
			return string(raw), true
		}
	}
	return "", false
}

func TestSemanticTokensTolerantRestoreAndEncryptedSQLiteVault(t *testing.T) {
	dir := t.TempDir()
	svc := NewServiceWithDir(dir, nil)

	e1, err := svc.AddRedactionEntryWithOptions("星云控股集团有限公司", CatOrg, "集团总部", "company", true)
	if err != nil || e1.Token != "⟪集团总部_001⟫" || e1.Source != "company" {
		t.Fatalf("unexpected semantic company entry: %+v err=%v", e1, err)
	}
	e2, err := svc.AddRedactionEntryWithOptions("星云数科子公司", CatOrg, "子公司A", "company", true)
	if err != nil || e2.Token != "⟪子公司A_001⟫" {
		t.Fatalf("unexpected semantic sub-org entry: %+v err=%v", e2, err)
	}
	eSec, err := svc.AddRedactionEntryWithOptions("super-secret-key-9988", CatSecret, "", "personal", false)
	if err != nil || eSec.Rehydratable {
		t.Fatalf("secret must not be rehydratable: %+v err=%v", eSec, err)
	}

	red := svc.RedactText("由星云控股集团有限公司统筹，星云数科子公司负责交付，密钥 super-secret-key-9988。")
	if !strings.Contains(red.RedactedText, "⟪集团总部_001⟫") || !strings.Contains(red.RedactedText, "⟪子公司A_001⟫") {
		t.Fatalf("expected semantic delimited tokens in %q", red.RedactedText)
	}
	if strings.Contains(red.RedactedText, "星云控股") || strings.Contains(red.RedactedText, "super-secret-key-9988") {
		t.Fatalf("plaintext leaked in redacted output: %q", red.RedactedText)
	}

	// Tolerant rehydration handles AI delimiter drift (<<...>> and 【...】) while blocking SECRET
	// and ignoring unknown brackets like 【通知】.
	aiReply := "【通知】建议<<集团总部_001>>与【子公司A_001】联合评审，切勿泄露 " + eSec.Token
	restored := svc.RehydrateText(aiReply)
	if !strings.Contains(restored.RestoredText, "【通知】") {
		t.Fatalf("unknown bracketed text must remain untouched: %q", restored.RestoredText)
	}
	if !strings.Contains(restored.RestoredText, "星云控股集团有限公司") || !strings.Contains(restored.RestoredText, "星云数科子公司") {
		t.Fatalf("expected tolerant semantic restore: %q", restored.RestoredText)
	}
	if strings.Contains(restored.RestoredText, "super-secret-key-9988") || restored.BlockedSecrets != 1 {
		t.Fatalf("secret token must stay blocked: %+v", restored)
	}

	// Verify SQLite stores AES-256-GCM ciphertext (never raw plaintext).
	var storedPlains []string
	if err := svc.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `SELECT plaintext FROM wd_redaction_entries;`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				storedPlains = append(storedPlains, stmt.ColumnText(0))
				return nil
			},
		})
	}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range storedPlains {
		if !strings.HasPrefix(raw, encryptedValuePrefix) || strings.Contains(raw, "星云") {
			t.Fatalf("expected encrypted SQLite column, got %q", raw)
		}
	}
	svc.Close()

	// Re-open fresh Service against the same encrypted DB and verify full round-trip.
	svc2 := NewServiceWithDir(dir, nil)
	defer svc2.Close()
	vault := svc2.VaultStatus()
	if !vault.Encrypted || vault.CompanyEntries != 2 || vault.PersonalEntries != 1 {
		t.Fatalf("unexpected vault status after reload: %+v", vault)
	}
	re2 := svc2.RehydrateText("⟪集团总部_001⟫ 协作 ⟪子公司A_001⟫")
	if re2.RestoredText != "星云控股集团有限公司 协作 星云数科子公司" {
		t.Fatalf("reloaded encrypted vault restore mismatch: %q", re2.RestoredText)
	}
}

func TestOfficeStealthScrubEmbeddingsAndPostAuditFailClosed(t *testing.T) {
	dir := t.TempDir()
	svc := NewServiceWithDir(dir, nil)
	defer svc.Close()

	_, _ = svc.AddRedactionEntryWithOptions("星河集团", CatOrg, "集团A", "company", true)
	_, _ = svc.AddRedactionEntryWithOptions("张伟", CatPerson, "人员_P01", "company", true)

	// 1. Word DOCX with split runs, tracked deletion (<w:delText>), author attr, core.xml, thumbnail, and embedded XLSX
	embeddedXlsx := buildTestZipBytes(t, map[string][]byte{
		"xl/sharedStrings.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?><sst><si><t>星河集团内部预算</t></si></sst>`),
		"xl/workbook.xml":      []byte(`<?xml version="1.0" encoding="UTF-8"?><workbook><sheets><sheet name="星河集团明细" sheetId="1" r:id="rId1"/></sheets></workbook>`),
	})
	docxBytes := buildTestZipBytes(t, map[string][]byte{
		"[Content_Types].xml": []byte(`<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"></Types>`),
		"_rels/.rels":         []byte(`<?xml version="1.0"?><Relationships><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/thumbnail" Target="docProps/thumbnail.jpeg"/></Relationships>`),
		"docProps/core.xml":   []byte(`<?xml version="1.0"?><cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:creator>张伟</dc:creator><cp:lastModifiedBy>星河集团</cp:lastModifiedBy></cp:coreProperties>`),
		"docProps/app.xml":    []byte(`<?xml version="1.0"?><Properties><Company>星河集团</Company><Manager>张伟</Manager></Properties>`),
		"docProps/thumbnail.jpeg": []byte{0xFF, 0xD8, 0xFF, 0xD9},
		"word/document.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
			`<w:p><w:r><w:t>星</w:t></w:r><w:r><w:t>河集团</w:t></w:r></w:p>` +
			`<w:p><w:del w:id="1" w:author="张伟"><w:r><w:delText>星河集团旧机密</w:delText></w:r></w:del></w:p>` +
			`</w:body></w:document>`),
		"word/embeddings/chart1.xlsx": embeddedXlsx,
	})
	srcDocx := filepath.Join(dir, "星河集团方案.docx")
	if err := os.WriteFile(srcDocx, docxBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(dir, "out")
	rep, err := svc.RedactFileToPath(srcDocx, outDir, "", "right_click")
	if err != nil {
		t.Fatalf("RedactFileToPath docx failed: %v", err)
	}
	if !rep.AuditPassed || rep.ScrubbedMetadata == 0 || !strings.Contains(rep.OutputName, "⟪集团A_001⟫") {
		t.Fatalf("unexpected docx report: %+v", rep)
	}
	if _, hasThumb := readZipMemberString(t, rep.OutputPath, "docProps/thumbnail.jpeg"); hasThumb {
		t.Fatal("thumbnail must be stripped")
	}
	docXML, _ := readZipMemberString(t, rep.OutputPath, "word/document.xml")
	if strings.Contains(docXML, "星河集团") || strings.Contains(docXML, "张伟") {
		t.Fatalf("word/document.xml leaked split run, delText or author: %s", docXML)
	}
	coreXML, _ := readZipMemberString(t, rep.OutputPath, "docProps/core.xml")
	if strings.Contains(coreXML, "张伟") || strings.Contains(coreXML, "星河集团") {
		t.Fatalf("core.xml not scrubbed: %s", coreXML)
	}

	// Verify embedded .xlsx was recursively redacted!
	embRaw, ok := readZipMemberString(t, rep.OutputPath, "word/embeddings/chart1.xlsx")
	if !ok {
		t.Fatal("expected embedded xlsx preserved after recursive redaction")
	}
	embZR, err := zip.NewReader(strings.NewReader(embRaw), int64(len(embRaw)))
	if err != nil {
		t.Fatalf("re-packed embedded xlsx invalid: %v", err)
	}
	for _, f := range embZR.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		if strings.Contains(string(b), "星河集团") {
			t.Fatalf("embedded xlsx member %s leaked plaintext: %s", f.Name, string(b))
		}
	}

	// 2. Opaque binary embedding MUST trigger Fail-Closed error
	opaqueDocx := buildTestZipBytes(t, map[string][]byte{
		"word/document.xml":             []byte(`<?xml version="1.0"?><w:document><w:body><w:p><w:r><w:t>ok</w:t></w:r></w:p></w:body></w:document>`),
		"word/embeddings/oleObject1.bin": []byte("opaque ole binary"),
	})
	opaquePath := filepath.Join(dir, "opaque.docx")
	_ = os.WriteFile(opaquePath, opaqueDocx, 0o644)
	if _, err := svc.RedactFileToPath(opaquePath, outDir, "", "right_click"); err == nil {
		t.Fatal("expected Fail-Closed block for opaque .bin embedded object")
	}

	// 3. Excel sheet names, formula literals + cached value, and pivotCache records
	xlsxBytes := buildTestZipBytes(t, map[string][]byte{
		"xl/workbook.xml": []byte(`<?xml version="1.0"?><workbook><sheets><sheet name="星河集团报表" sheetId="1" r:id="rId1"/></sheets></workbook>`),
		"xl/worksheets/sheet1.xml": []byte(`<?xml version="1.0"?><worksheet><sheetData><row r="1"><c r="A1"><f>IF(B1="星河集团",1,0)</f><v>星河集团</v></c></row></sheetData></worksheet>`),
		"xl/pivotCache/pivotCacheRecords1.xml": []byte(`<?xml version="1.0"?><pivotCacheRecords><r><s v="星河集团"/></r></pivotCacheRecords>`),
	})
	srcXlsx := filepath.Join(dir, "budget.xlsx")
	_ = os.WriteFile(srcXlsx, xlsxBytes, 0o644)
	repX, err := svc.RedactFileToPath(srcXlsx, outDir, "", "export")
	if err != nil {
		t.Fatalf("RedactFileToPath xlsx failed: %v", err)
	}
	wbXML, _ := readZipMemberString(t, repX.OutputPath, "xl/workbook.xml")
	shXML, _ := readZipMemberString(t, repX.OutputPath, "xl/worksheets/sheet1.xml")
	pvXML, _ := readZipMemberString(t, repX.OutputPath, "xl/pivotCache/pivotCacheRecords1.xml")
	if strings.Contains(wbXML+shXML+pvXML, "星河集团") {
		t.Fatalf("xlsx stealth surfaces leaked plaintext:\nwb=%s\nsh=%s\npv=%s", wbXML, shXML, pvXML)
	}
}

func TestEnterprisePackSnifferSafeMirrorAndRestoreZone(t *testing.T) {
	dir := t.TempDir()
	wsDir := filepath.Join(dir, "work")
	mirrorDir := filepath.Join(dir, "work_safe_mirror")
	_ = os.MkdirAll(filepath.Join(wsDir, "方案"), 0o755)
	_ = os.MkdirAll(filepath.Join(wsDir, "机密凭证"), 0o755)

	_ = os.WriteFile(filepath.Join(wsDir, "方案", "天枢科技有限公司架构方案.md"),
		[]byte("# 天枢科技有限公司 架构设计\n负责人：陈默\n系统：北斗核心系统\n内网地址：api.tianshu.corp\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wsDir, "方案", "北斗核心系统对接.md"),
		[]byte("天枢科技有限公司 负责北斗核心系统上线，负责人：陈默。\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wsDir, "方案", "archive.zip"), []byte("PK\x03\x04"), 0o644)
	_ = os.WriteFile(filepath.Join(wsDir, "机密凭证", "db.txt"), []byte("root password=abc"), 0o644)

	svc := NewServiceWithDir(filepath.Join(dir, "appdata"), nil)
	defer svc.Close()

	// Personal entry must survive company pack replacement.
	_, _ = svc.AddRedactionEntryWithOptions("我的个人词", CatTerm, "个人词1", "personal", true)

	// 1. Enterprise Pack JSON Import & Export (strips API key on export)
	packJSON := `{
		"schemaVersion": 1,
		"packName": "测试企业包",
		"ocr": {"enabled": true, "provider": "openai-compatible", "baseUrl": "http://ocr.internal/v1", "model": "ocr-v1", "apiKey": "secret-api-key"},
		"entries": [
			{"plaintext": "天枢科技有限公司", "category": "org", "semanticAlias": "集团总部"}
		]
	}`
	impRes, err := svc.ImportEnterprisePack([]byte(packJSON), true)
	if err != nil || impRes.ImportedEntries != 1 || !impRes.AppliedOCR {
		t.Fatalf("ImportEnterprisePack failed: %+v err=%v", impRes, err)
	}
	exported, err := svc.ExportEnterprisePackJSON("导出包", true, true)
	if err != nil {
		t.Fatal(err)
	}
	var parsedPack EnterpriseConfigPack
	if err := json.Unmarshal(exported, &parsedPack); err != nil {
		t.Fatal(err)
	}
	if parsedPack.OCR == nil || parsedPack.OCR.APIKey != "" {
		t.Fatalf("exported pack must strip APIKey: %+v", parsedPack.OCR)
	}

	// 2. Mount workspace & Sniff candidates (already-imported 天枢科技有限公司 excluded; 陈默 / 北斗核心系统 / api.tianshu.corp discovered!)
	ws, err := svc.AddWorkspace(wsDir, "工作目录")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = svc.SetDirPolicy(ws.ID, "机密凭证", AccessDeny)
	cands := svc.SniffWorkspaceCandidates(ws.ID, 20)
	found := map[string]bool{}
	for _, c := range cands {
		found[c.Plaintext] = true
	}
	if found["天枢科技有限公司"] {
		t.Fatal("sniffer should exclude already registered dictionary entries")
	}
	if !found["陈默"] || !found["api.tianshu.corp"] {
		t.Fatalf("expected sniffer to discover person & internal host, got %+v", cands)
	}

	// 3. Zero-Driver Safe Mirror Sync + _跳过清单.txt + 00_AI输出还原区
	cfg := svc.SafeDeskConfig()
	cfg.Mirror.Enabled = false // drive manually for deterministic test
	cfg.Mirror.MirrorRoot = mirrorDir
	_ = svc.UpdateSafeDeskConfig(cfg)

	st, err := svc.SyncSafeMirrorOnce()
	if err != nil {
		t.Fatalf("SyncSafeMirrorOnce failed: %v", err)
	}
	if st.SyncedCount != 2 || st.SkippedCount < 2 {
		t.Fatalf("expected 2 synced md files and >=2 skipped (denied dir + zip), got %+v", st)
	}
	skipRaw, err := os.ReadFile(filepath.Join(mirrorDir, MirrorSkipListFile))
	if err != nil || !strings.Contains(string(skipRaw), "archive.zip") || !strings.Contains(string(skipRaw), "拒绝目录") {
		t.Fatalf("unexpected skip list content: %s err=%v", string(skipRaw), err)
	}

	// 4. Drop AI-edited redacted file into 00_AI输出还原区/ -> auto-restored into _已还原/
	restoreInbox := filepath.Join(mirrorDir, RestoreInboxDirName)
	dropped := filepath.Join(restoreInbox, "⟪集团总部_001⟫评审结论.md")
	_ = os.WriteFile(dropped, []byte("评审意见：由<<集团总部_001>>牵头，关联⟪个人词1_001⟫推进。"), 0o644)
	reps, err := svc.ProcessRestoreInboxOnce()
	if err != nil || len(reps) != 1 {
		t.Fatalf("ProcessRestoreInboxOnce failed: reps=%+v err=%v", reps, err)
	}
	restoredBody, err := os.ReadFile(reps[0].OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(restoredBody), "天枢科技有限公司") || !strings.Contains(string(restoredBody), "我的个人词") {
		t.Fatalf("restored deliverable missing restored plaintexts: %s", string(restoredBody))
	}
	if !strings.Contains(reps[0].OutputName, "天枢科技有限公司") {
		t.Fatalf("expected restored filename, got %q", reps[0].OutputName)
	}

	// 5. Compliance Proof Logs contain zero sensitive plaintext & export to CSV/JSON
	csvBytes, err := svc.ExportComplianceLogsCSV()
	if err != nil || len(csvBytes) == 0 {
		t.Fatalf("ExportComplianceLogsCSV failed: %v", err)
	}
	if strings.Contains(string(csvBytes), "天枢科技有限公司") || strings.Contains(string(csvBytes), "我的个人词") {
		t.Fatalf("compliance CSV must NEVER store sensitive plaintext: %s", string(csvBytes))
	}

	// 6. Parent directory containing source workspace MUST be rejected
	if err := validateMirrorRoot(filepath.Dir(wsDir), svc.Workspaces()); err == nil {
		t.Fatalf("expected parent directory of source workspace to be rejected as mirror root")
	}

	// 7. MigrateSafeMirrorRoot moves all mirrored files, manifest & restore zone cleanly
	migratedDir := filepath.Join(t.TempDir(), "migrated_mirror")
	moved, err := svc.MigrateSafeMirrorRoot(migratedDir)
	if err != nil {
		t.Fatalf("MigrateSafeMirrorRoot failed: %v", err)
	}
	if moved < 3 {
		t.Fatalf("expected >=3 files moved during migration, got %d", moved)
	}
	if got := svc.SafeDeskConfig().Mirror.MirrorRoot; got != migratedDir {
		t.Fatalf("expected config MirrorRoot updated to %q, got %q", migratedDir, got)
	}
	if _, err := os.Stat(filepath.Join(migratedDir, MirrorSkipListFile)); err != nil {
		t.Fatalf("expected skip list migrated to new root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(migratedDir, RestoreInboxDirName)); err != nil {
		t.Fatalf("expected restore zone migrated to new root: %v", err)
	}
}
