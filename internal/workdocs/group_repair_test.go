package workdocs

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func TestRedactionEntryIfMissingAndGroupSyncRepair(t *testing.T) {
	dir := t.TempDir()
	svc := NewServiceWithDir(dir, nil)

	root, err := svc.AddRedactionEntryWithOptions("星河", CatOrg, "", "personal", true)
	if err != nil {
		t.Fatal(err)
	}
	a1, err := svc.AddRedactionEntryWithOptions("无锡星河集团", CatOrg, "", "personal", true)
	if err != nil {
		t.Fatal(err)
	}
	a2, err := svc.AddRedactionEntryWithOptions("星河集团", CatOrg, "", "personal", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GroupRedactionEntries([]string{root.ID, a1.ID, a2.ID}, ""); err != nil {
		t.Fatalf("GroupRedactionEntries: %v", err)
	}

	// 1. AddRedactionEntryIfMissing MUST NOT overwrite existing CatOrg entry with CatTerm!
	kept, added, err := svc.AddRedactionEntryIfMissing("星河", CatTerm, "personal", true)
	if err != nil || added || kept.Category != CatOrg || kept.Token != "⟪ORG_001⟫" {
		t.Fatalf("expected existing CatOrg entry untouched, got added=%v entry=%+v err=%v", added, kept, err)
	}

	// 2. Updating a group root's category synchronizes root AND all child aliases together.
	updated, err := svc.UpdateRedactionEntry(root.ID, "星河", CatTerm, true)
	if err != nil {
		t.Fatalf("UpdateRedactionEntry to CatTerm: %v", err)
	}
	termBase := TokenGroupBase(updated.Token)
	if !strings.HasPrefix(termBase, "TERM_") {
		t.Fatalf("expected root moved to TERM_xxx, got %s", updated.Token)
	}
	for _, e := range svc.RedactionEntries() {
		if e.ID == a1.ID || e.ID == a2.ID {
			if e.Category != CatTerm || TokenGroupBase(e.Token) != termBase || !TokenIsGroupAlias(e.Token) {
				t.Fatalf("expected child alias synced to %s_xxx, got %+v", termBase, e)
			}
		}
	}

	// Move group back to CatOrg cleanly.
	updatedBack, err := svc.UpdateRedactionEntry(root.ID, "星河", CatOrg, true)
	if err != nil {
		t.Fatalf("UpdateRedactionEntry back to CatOrg: %v", err)
	}
	orgBase := TokenGroupBase(updatedBack.Token)
	if !strings.HasPrefix(orgBase, "ORG_") {
		t.Fatalf("expected group restored to ORG_xxx, got %s", updatedBack.Token)
	}

	// 3. Simulate pre-existing drifted DB state: root drifted to ⟪ORG_021⟫ while aliases remain ⟪ORG_001_001⟫/002.
	if err := svc.withDB(func(conn *sqlite.Conn) error {
		if err := sqlitex.Execute(conn, `UPDATE wd_redaction_entries SET token = '⟪ORG_021⟫' WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{root.ID}}); err != nil {
			return err
		}
		if err := sqlitex.Execute(conn, `UPDATE wd_redaction_entries SET token = '⟪ORG_001_001⟫' WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{a1.ID}}); err != nil {
			return err
		}
		return sqlitex.Execute(conn, `UPDATE wd_redaction_entries SET token = '⟪ORG_001_002⟫' WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{a2.ID}})
	}); err != nil {
		t.Fatal(err)
	}
	svc.Close()

	// Reload from SQLite: startup auto-repair must snap root back to ⟪ORG_001⟫!
	svc2 := NewServiceWithDir(dir, nil)
	defer svc2.Close()
	var repairedRoot RedactionEntry
	for _, e := range svc2.RedactionEntries() {
		if e.ID == root.ID {
			repairedRoot = e
			break
		}
	}
	if repairedRoot.Token != "⟪ORG_001⟫" {
		t.Fatalf("expected startup auto-repair to restore root token to ⟪ORG_001⟫, got %+v", repairedRoot)
	}

	// 4. Setting semantic alias "集团总部" on group root must auto-number root to ⟪集团总部_001⟫
	// and synchronize all children to ⟪集团总部_002⟫, ⟪集团总部_003⟫ in exact grouped sort order!
	semRoot, err := svc2.UpdateRedactionEntryWithAlias(root.ID, "星河", CatOrg, "集团总部", true, true)
	if err != nil {
		t.Fatalf("UpdateRedactionEntryWithAlias semantic failed: %v", err)
	}
	if semRoot.Token != "⟪集团总部_001⟫" || semRoot.GroupKey != "集团总部" || semRoot.IsGroupAlias {
		t.Fatalf("expected root token ⟪集团总部_001⟫, got %+v", semRoot)
	}
	all := svc2.RedactionEntries()
	if len(all) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(all))
	}
	if all[0].Token != "⟪集团总部_001⟫" || all[1].Token != "⟪集团总部_002⟫" || all[2].Token != "⟪集团总部_003⟫" {
		t.Fatalf("expected ordered semantic group _001/_002/_003, got %q, %q, %q", all[0].Token, all[1].Token, all[2].Token)
	}
	if all[0].IsGroupAlias || !all[1].IsGroupAlias || !all[2].IsGroupAlias {
		t.Fatalf("expected root IsGroupAlias=false and children true, got %+v", all)
	}

	// 5. Simulate pre-existing user state: root has bare semantic `⟪集团总部⟫` while children
	// are orphaned `⟪ORG_001_001⟫`, `⟪ORG_001_002⟫` -> startup auto-repair must unify them under `集团总部_001..003`!
	if err := svc2.withDB(func(conn *sqlite.Conn) error {
		if err := sqlitex.Execute(conn, `UPDATE wd_redaction_entries SET token = '⟪集团总部⟫' WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{root.ID}}); err != nil {
			return err
		}
		if err := sqlitex.Execute(conn, `UPDATE wd_redaction_entries SET token = '⟪ORG_001_001⟫' WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{a1.ID}}); err != nil {
			return err
		}
		return sqlitex.Execute(conn, `UPDATE wd_redaction_entries SET token = '⟪ORG_001_002⟫' WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{a2.ID}})
	}); err != nil {
		t.Fatal(err)
	}
	svc2.Close()

	svc3 := NewServiceWithDir(dir, nil)
	defer svc3.Close()
	repairedAll := svc3.RedactionEntries()
	if len(repairedAll) != 3 || repairedAll[0].Token != "⟪集团总部_001⟫" || repairedAll[1].Token != "⟪集团总部_002⟫" || repairedAll[2].Token != "⟪集团总部_003⟫" {
		t.Fatalf("expected startup repair to preserve semantic alias and re-attach children as _001/_002/_003, got %+v", repairedAll)
	}
}

func TestAgentMCPPromptAndDenyGuardrail(t *testing.T) {
	storageDir := t.TempDir()
	wsDir := t.TempDir()
	svc := NewServiceWithDir(storageDir, nil)
	defer svc.Close()

	if _, err := svc.AddRedactionEntryWithOptions("星河集团", CatOrg, "", "personal", true); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wsDir, "星河集团", "09_secret"), 0o755); err != nil {
		t.Fatal(err)
	}
	pubPath := filepath.Join(wsDir, "星河集团", "方案.md")
	secPath := filepath.Join(wsDir, "星河集团", "09_secret", "keys.txt")
	_ = os.WriteFile(pubPath, []byte("# 方案"), 0o644)
	_ = os.WriteFile(secPath, []byte("secret"), 0o644)

	ws, err := svc.AddWorkspace(wsDir, "测试")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetDirPolicy(ws.ID, "星河集团/09_secret", AccessDeny); err != nil {
		t.Fatal(err)
	}

	var pubDoc, secDoc Document
	for _, h := range svc.ListDocuments(ListFilter{WorkspaceID: ws.ID}) {
		if strings.HasSuffix(h.Doc.RelPath, "方案.md") {
			pubDoc = h.Doc
		} else if strings.HasSuffix(h.Doc.RelPath, "keys.txt") {
			secDoc = h.Doc
		}
	}
	prompt := svc.BuildAgentMCPPrompt(pubDoc)
	if strings.Contains(prompt, "星河集团") || !strings.Contains(prompt, pubDoc.ID) || !strings.Contains(prompt, "⟪ORG_001⟫") {
		t.Fatalf("expected redacted MCP prompt with doc_id, got: %s", prompt)
	}
	if _, err := svc.SendDocumentToAgent(AgentWindowTarget{}, secDoc); err == nil {
		t.Fatal("expected AccessDeny document to be blocked from SendDocumentToAgent")
	}
}

func TestWriteRedactedOOXMLCleansCustomXMLAndThumbnailReferences(t *testing.T) {
	dir := t.TempDir()
	svc := NewServiceWithDir(dir, nil)
	defer svc.Close()

	if _, err := svc.AddRedactionEntryWithOptions("星河集团", CatOrg, "", "personal", true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddRedactionEntryWithOptions("portal.xinghe.local", CatHost, "", "personal", true); err != nil {
		t.Fatal(err)
	}

	// Build a realistic Word .docx containing customXml, thumbnail, word/_rels/document.xml.rels
	// referencing ../customXml/item1.xml, [Content_Types].xml overrides, and an external hyperlink.
	srcPath := filepath.Join(dir, "real_word.docx")
	dstPath := filepath.Join(dir, "real_word_redacted.docx")
	zipFiles := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
  <Override PartName="/customXml/itemProps1.xml" ContentType="application/vnd.openxmlformats-officedocument.customXmlProperties+xml"/>
  <Override PartName="/docProps/thumbnail.wmf" ContentType="image/x-wmf"/>
</Types>`,
		"_rels/.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/thumbnail" Target="docProps/thumbnail.wmf"/>
</Relationships>`,
		"word/_rels/document.xml.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId5" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/customXml" Target="../customXml/item1.xml"/>
  <Relationship Id="rId6" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://portal.xinghe.local/doc" TargetMode="External"/>
</Relationships>`,
		"customXml/item1.xml":          `<root>星河集团</root>`,
		"customXml/itemProps1.xml":     `<ds:datastoreItem xmlns:ds="http://schemas.openxmlformats.org/officeDocument/2006/customXml"/>`,
		"docProps/thumbnail.wmf":       `FAKEWMF`,
		"word/document.xml":            `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>星河集团年度总结</w:t></w:r></w:p></w:body></w:document>`,
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range zipFiles {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := svc.WriteRedactedOOXMLWithAudit(srcPath, dstPath)
	if err != nil {
		t.Fatalf("WriteRedactedOOXMLWithAudit failed: %v", err)
	}
	if !rep.AuditPassed || rep.HitTotal < 2 {
		t.Fatalf("unexpected redact report: %+v", rep)
	}
	outBytes, err := os.ReadFile(dstPath)
	if err != nil {
		t.Fatal(err)
	}
	ct := readZipEntryText(t, outBytes, "[Content_Types].xml")
	if strings.Contains(strings.ToLower(ct), "customxml") || strings.Contains(strings.ToLower(ct), "thumbnail") {
		t.Fatalf("[Content_Types].xml still references stripped parts:\n%s", ct)
	}
	docRels := readZipEntryText(t, outBytes, "word/_rels/document.xml.rels")
	if strings.Contains(strings.ToLower(docRels), "customxml") {
		t.Fatalf("word/_rels/document.xml.rels still has dangling customXml relationship:\n%s", docRels)
	}
	if strings.Contains(docRels, "portal.xinghe.local") || strings.Contains(docRels, "⟪") || strings.Contains(docRels, "⟫") {
		t.Fatalf("expected RFC 3986 ASCII-safe redacted hyperlink target, got:\n%s", docRels)
	}
}
