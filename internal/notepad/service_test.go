package notepad

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutoSaveUnsavedNewTabsAndRecentFilesPersistAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "notepad.json")

	svc := NewServiceWithPath(storePath)
	snap := svc.Snapshot()
	if len(snap.Tabs) != 1 || snap.Tabs[0].Title != "new 1" {
		t.Fatalf("expected initial new 1 tab, got %#v", snap.Tabs)
	}

	tab1 := snap.Tabs[0]
	if _, ok := svc.UpdateContent(tab1.ID, "草稿内容 https://example.com/docs"); !ok {
		t.Fatal("expected UpdateContent to mark modified")
	}
	tab2 := svc.NewTab()
	if tab2.Title != "new 2" {
		t.Fatalf("expected second tab new 2, got %q", tab2.Title)
	}
	svc.UpdateContent(tab2.ID, `{"big":123122312312312312312312312312312312312312}`)
	svc.Flush()

	// Open a real markdown file and verify recent list records it.
	mdPath := filepath.Join(dir, "guide.md")
	if err := os.WriteFile(mdPath, []byte("# 标题\r\n正文内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	mdTab, err := svc.OpenFile(mdPath)
	if err != nil {
		t.Fatalf("OpenFile failed: %v", err)
	}
	if mdTab.Language != LangMarkdown || mdTab.EOL != EOLCRLF || mdTab.Encoding != EncodingUTF8 {
		t.Fatalf("unexpected mdTab metadata: %#v", mdTab)
	}
	svc.Flush()

	// Reload from SQLite in a fresh service instance.
	reloaded := NewServiceWithPath(storePath)
	rSnap := reloaded.Snapshot()
	if len(rSnap.Tabs) != 3 {
		t.Fatalf("expected 3 restored tabs, got %d", len(rSnap.Tabs))
	}
	if rSnap.Tabs[0].Content != "草稿内容 https://example.com/docs" || !rSnap.Tabs[0].Dirty {
		t.Fatalf("expected restored unsaved draft in tab 0, got %#v", rSnap.Tabs[0])
	}
	if rSnap.Tabs[1].Title != "new 2" || !strings.Contains(rSnap.Tabs[1].Content, "123122312312312312312312312312312312312312") {
		t.Fatalf("expected restored tab 1, got %#v", rSnap.Tabs[1])
	}
	if rSnap.ActiveTabID != mdTab.ID {
		t.Fatalf("expected active tab %q, got %q", mdTab.ID, rSnap.ActiveTabID)
	}
	if len(rSnap.RecentFiles) != 1 || rSnap.RecentFiles[0].Path != mdPath {
		t.Fatalf("expected recent file %q, got %#v", mdPath, rSnap.RecentFiles)
	}
}

func TestEncodingsRoundTripAndReopen(t *testing.T) {
	sample := "第一行：方寸记事本\n第二行：GBK/UTF-16 转换测试"
	for _, enc := range AllEncodings {
		raw, err := Encode(sample, enc, EOLCRLF)
		if err != nil {
			t.Fatalf("Encode(%s) failed: %v", enc, err)
		}
		gotText, gotEnc, gotEOL := DetectAndDecode(raw)
		if gotText != sample {
			t.Fatalf("DetectAndDecode(%s) text=%q want %q", enc, gotText, sample)
		}
		if gotEnc != enc {
			t.Fatalf("DetectAndDecode(%s) detected=%s", enc, gotEnc)
		}
		if gotEOL != EOLCRLF {
			t.Fatalf("DetectAndDecode(%s) eol=%s want CRLF", enc, gotEOL)
		}
	}

	// Verify ReloadWithEncoding recovers GBK file cleanly on disk.
	dir := t.TempDir()
	gbkPath := filepath.Join(dir, "legacy.txt")
	gbkRaw, err := Encode("中文内容\n第二行", EncodingGBK, EOLCRLF)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gbkPath, gbkRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	svc := NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	tab, err := svc.OpenFile(gbkPath)
	if err != nil {
		t.Fatal(err)
	}
	if tab.Encoding != EncodingGBK || tab.Content != "中文内容\n第二行" {
		t.Fatalf("expected GBK auto-detect, got enc=%s content=%q", tab.Encoding, tab.Content)
	}

	// Convert to UTF-8 and save back to disk.
	if _, err := svc.ConvertEncoding(tab.ID, EncodingUTF8); err != nil {
		t.Fatal(err)
	}
	saved, err := svc.SaveTab(tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Dirty || saved.Encoding != EncodingUTF8 {
		t.Fatalf("expected saved UTF-8 clean tab, got %#v", saved)
	}
	onDisk, err := os.ReadFile(gbkPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != "中文内容\r\n第二行" {
		t.Fatalf("expected UTF-8 CRLF bytes on disk, got %q", string(onDisk))
	}
}

func TestJSONLosslessFormatMinifyAndTree(t *testing.T) {
	raw := `{"id":123122312312312312312312312312312312312312,"meta":{"ok":true,"tags":["a","b"],"empty":null}}`
	formatted, err := FormatJSONLossless(raw)
	if err != nil {
		t.Fatalf("FormatJSONLossless failed: %v", err)
	}
	if !strings.Contains(formatted, "123122312312312312312312312312312312312312") {
		t.Fatalf("big integer precision lost: %s", formatted)
	}
	minified, err := MinifyJSONLossless(formatted)
	if err != nil {
		t.Fatalf("MinifyJSONLossless failed: %v", err)
	}
	if minified != raw {
		t.Fatalf("MinifyJSONLossless=%q want %q", minified, raw)
	}

	tree, err := ParseJSONTree(raw)
	if err != nil {
		t.Fatalf("ParseJSONTree failed: %v", err)
	}
	if tree.Kind != JSONObject || len(tree.Children) != 2 {
		t.Fatalf("unexpected tree root: %#v", tree)
	}
	if tree.Children[0].Key != "id" || tree.Children[0].RawValue != "123122312312312312312312312312312312312312" {
		t.Fatalf("unexpected big int node: %#v", tree.Children[0])
	}
	meta := tree.Children[1]
	if meta.Path != "$.meta" || len(meta.Children) != 3 {
		t.Fatalf("unexpected meta node: %#v", meta)
	}
	if meta.Children[1].Path != "$.meta.tags" || meta.Children[1].CollapsedSummary() != "[ 2 项 ]" {
		t.Fatalf("unexpected tags summary: %#v", meta.Children[1])
	}
}

func TestComputeStatsMatchesNotepadPlusPlus(t *testing.T) {
	// Matches user's Notepad++ screenshot: 19 '1' chars at end of line 1.
	st := ComputeStats("1111111111111111111", EOLCRLF, 19, 19)
	if st.Length != 19 || st.Lines != 1 || st.Line != 1 || st.Col != 20 || st.Pos != 20 {
		t.Fatalf("unexpected stats: %#v", st)
	}

	// Multi-line CRLF: "ab\ncd" -> length 6 (2 + 2 + 2), caret at index 4 ('d') -> Ln 2, Col 2, Pos 6.
	st2 := ComputeStats("ab\ncd", EOLCRLF, 4, 4)
	if st2.Length != 6 || st2.Lines != 2 || st2.Line != 2 || st2.Col != 2 || st2.Pos != 6 {
		t.Fatalf("unexpected multiline stats: %#v", st2)
	}
}

func TestExtractURLAtRuneOffset(t *testing.T) {
	text := "文档地址：https://example.com/path_(v1)?a=1&b=2，以及 http://localhost:8080/health。"
	matches := FindURLRanges(text)
	if len(matches) != 2 {
		t.Fatalf("expected 2 URL matches, got %#v", matches)
	}
	if matches[0].URL != "https://example.com/path_(v1)?a=1&b=2" {
		t.Fatalf("unexpected first URL: %q", matches[0].URL)
	}
	if matches[1].URL != "http://localhost:8080/health" {
		t.Fatalf("unexpected second URL: %q", matches[1].URL)
	}
	if got := ExtractURLAtRuneOffset(text, matches[0].StartRune+5, matches[0].StartRune+5); got != matches[0].URL {
		t.Fatalf("ExtractURLAtRuneOffset=%q want %q", got, matches[0].URL)
	}
	if got := ExtractURLAtRuneOffset(text, 1, 1); got != "" {
		t.Fatalf("expected no URL at rune 1, got %q", got)
	}
}

func TestSQLFormatMinifyAndFontSizePersist(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "notepad.json")

	if got := DetectLanguageFromPath("query.sql"); got != LangSQL {
		t.Fatalf("expected LangSQL for .sql, got %s", got)
	}

	rawSQL := `select id, name, 'select from where' as note from users left join orders on users.id = orders.user_id where users.active = 1 and orders.total > 100 order by users.id desc;`
	formatted, err := FormatSQL(rawSQL)
	if err != nil {
		t.Fatalf("FormatSQL failed: %v", err)
	}
	if !strings.Contains(formatted, "SELECT") || !strings.Contains(formatted, "\nFROM ") || !strings.Contains(formatted, "\nLEFT JOIN ") || !strings.Contains(formatted, "'select from where'") {
		t.Fatalf("unexpected formatted SQL:\n%s", formatted)
	}
	minified, err := MinifySQL(formatted)
	if err != nil {
		t.Fatalf("MinifySQL failed: %v", err)
	}
	if strings.Contains(minified, "\n") || !strings.Contains(minified, "'select from where'") {
		t.Fatalf("unexpected minified SQL: %q", minified)
	}

	svc := NewServiceWithPath(storePath)
	defer svc.Close()
	if got := svc.SetFontSize(18); got != 18 {
		t.Fatalf("expected font size 18, got %v", got)
	}
	svc.Flush()

	reloaded := NewServiceWithPath(storePath)
	defer reloaded.Close()
	if got := reloaded.FontSize(); got != 18 {
		t.Fatalf("expected persisted font size 18, got %v", got)
	}
}

func TestIndependentThemeDefaultAndPersistence(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "notepad.json")

	svc := NewServiceWithPath(storePath)
	if got := svc.Theme(); got != ThemeGitHubLight {
		t.Fatalf("expected default theme %q, got %q", ThemeGitHubLight, got)
	}
	if snap := svc.Snapshot(); snap.Theme != ThemeGitHubLight {
		t.Fatalf("expected snapshot default theme %q, got %q", ThemeGitHubLight, snap.Theme)
	}
	if got := svc.SetTheme(ThemeGitHubDark); got != ThemeGitHubDark {
		t.Fatalf("SetTheme returned %q, want %q", got, ThemeGitHubDark)
	}
	svc.Flush()
	svc.Close()

	reloaded := NewServiceWithPath(storePath)
	defer reloaded.Close()
	if got := reloaded.Theme(); got != ThemeGitHubDark {
		t.Fatalf("expected persisted theme %q after reload, got %q", ThemeGitHubDark, got)
	}
	if got := reloaded.SetTheme(Theme("unknown")); got != ThemeGitHubLight {
		t.Fatalf("expected invalid theme to normalize to %q, got %q", ThemeGitHubLight, got)
	}
}

func TestTabPinReorderDetachAndReattach(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "notepad.json")

	svc := NewServiceWithPath(storePath)
	t1 := svc.Snapshot().Tabs[0]
	svc.UpdateContent(t1.ID, "first")
	t2 := svc.NewTab()
	svc.UpdateContent(t2.ID, "second")
	t3 := svc.NewTab()
	svc.UpdateContent(t3.ID, "third")

	// Pin t3 -> should move to index 0 (ahead of unpinned t1, t2)
	pinned, ok := svc.TogglePinTab(t3.ID)
	if !ok || !pinned.Pinned {
		t.Fatalf("expected t3 to become pinned, got ok=%v tab=%#v", ok, pinned)
	}
	tabs := svc.Snapshot().Tabs
	if len(tabs) != 3 || tabs[0].ID != t3.ID || !tabs[0].Pinned || tabs[1].ID != t1.ID || tabs[2].ID != t2.ID {
		t.Fatalf("unexpected order after pinning t3: %#v", tabs)
	}

	// MoveTab unpinned t2 -> index 0 should clamp to index 1 (never cross pinned t3)
	if !svc.MoveTab(t2.ID, 0) {
		t.Fatal("expected MoveTab(t2, 0) to succeed within unpinned partition")
	}
	tabs = svc.Snapshot().Tabs
	if tabs[0].ID != t3.ID || tabs[1].ID != t2.ID || tabs[2].ID != t1.ID {
		t.Fatalf("expected [t3(pinned), t2, t1], got [%s, %s, %s]", tabs[0].ID, tabs[1].ID, tabs[2].ID)
	}

	// Persist & reload verifies pinned flag and reordered sequence survive restart
	svc.Flush()
	svc.Close()
	reloaded := NewServiceWithPath(storePath)
	defer reloaded.Close()
	rtabs := reloaded.Snapshot().Tabs
	if len(rtabs) != 3 || rtabs[0].ID != t3.ID || !rtabs[0].Pinned || rtabs[1].ID != t2.ID || rtabs[2].ID != t1.ID {
		t.Fatalf("pinned/reordered state not persisted cleanly: %#v", rtabs)
	}

	// Detach t2 into independent window, then reattach back to main window
	winID, ok := reloaded.DetachTab(t2.ID)
	if !ok || winID == "" {
		t.Fatalf("expected DetachTab to succeed, got winID=%q ok=%v", winID, ok)
	}
	foundDetached := false
	for _, tab := range reloaded.Snapshot().Tabs {
		if tab.ID == t2.ID {
			foundDetached = tab.WindowID == winID
		}
	}
	if !foundDetached {
		t.Fatalf("expected t2 to belong to detached window %q", winID)
	}
	if !reloaded.ReattachTab(t2.ID) {
		t.Fatal("expected ReattachTab to succeed")
	}
	for _, tab := range reloaded.Snapshot().Tabs {
		if tab.ID == t2.ID && tab.WindowID != "" {
			t.Fatalf("expected t2 reattached to main window, got %q", tab.WindowID)
		}
	}

	// CloseAllTabs preserves pinned t3 while closing unpinned t1 & t2
	reloaded.CloseAllTabs()
	afterClose := reloaded.Snapshot().Tabs
	if len(afterClose) != 1 || afterClose[0].ID != t3.ID || !afterClose[0].Pinned {
		t.Fatalf("expected CloseAllTabs to preserve pinned t3, got %#v", afterClose)
	}
}

func TestSaveCopySaveAllRenameCloseAllAndReopenClosed(t *testing.T) {
	dir := t.TempDir()
	svc := NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()

	p1 := filepath.Join(dir, "alpha.txt")
	if err := os.WriteFile(p1, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	tab1, err := svc.OpenFile(p1)
	if err != nil {
		t.Fatal(err)
	}
	svc.UpdateContent(tab1.ID, "hello updated")

	// SaveCopy keeps tab1 path unchanged
	copyPath := filepath.Join(dir, "alpha_copy.txt")
	if err := svc.SaveTabCopy(tab1.ID, copyPath); err != nil {
		t.Fatalf("SaveTabCopy failed: %v", err)
	}
	copyBytes, err := os.ReadFile(copyPath)
	if err != nil || string(copyBytes) != "hello updated" {
		t.Fatalf("unexpected copy contents: %q err=%v", string(copyBytes), err)
	}

	// SaveAll saves dirty disk file & skips unsaved new tab
	draft := svc.NewTab()
	svc.UpdateContent(draft.ID, "unsaved draft")
	saved, skipped, err := svc.SaveAll()
	if err != nil || saved != 1 || skipped != 1 {
		t.Fatalf("SaveAll got saved=%d skipped=%d err=%v", saved, skipped, err)
	}

	// Rename disk file updates path, title, and detected language
	renamed, err := svc.RenameTab(tab1.ID, "alpha.sql")
	if err != nil {
		t.Fatalf("RenameTab failed: %v", err)
	}
	if renamed.Title != "alpha.sql" || renamed.Language != LangSQL {
		t.Fatalf("unexpected renamed tab: %#v", renamed)
	}

	// CloseAllTabs + ReopenLastClosed restores draft then renamed file
	svc.CloseAllTabs()
	if len(svc.Snapshot().Tabs) != 1 || svc.Snapshot().Tabs[0].FilePath != "" {
		t.Fatalf("expected fresh empty tab after CloseAllTabs, got %#v", svc.Snapshot().Tabs)
	}
	restored1, ok, err := svc.ReopenLastClosed()
	if err != nil || !ok || restored1.Content != "unsaved draft" {
		t.Fatalf("expected draft restored first, got ok=%v err=%v tab=%#v", ok, err, restored1)
	}
	restored2, ok, err := svc.ReopenLastClosed()
	if err != nil || !ok || restored2.Title != "alpha.sql" {
		t.Fatalf("expected alpha.sql restored second, got ok=%v err=%v tab=%#v", ok, err, restored2)
	}
}

func BenchmarkNotepadCoreOperations(b *testing.B) {
	largeText := strings.Repeat("日志行：访问 https://example.com/api/v1/items?page=1 处理完成 200 OK\n", 2000) // ~140 KB, 2000 lines

	var jb strings.Builder
	jb.WriteString(`{"items":[`)
	for i := 0; i < 300; i++ {
		if i > 0 {
			jb.WriteByte(',')
		}
		jb.WriteString(`{"id":123122312312312312312312312312312312312312,"name":"item","ok":true,"tags":["alpha","beta"]}`)
	}
	jb.WriteString(`]}`)
	largeJSON := jb.String() // ~30 KB, 1800+ AST nodes

	gbkBytes, _ := Encode(strings.Repeat("中文编码测试内容，包含标点符号和数字1234567890。\n", 500), EncodingGBK, EOLCRLF)

	b.Run("ComputeStats_140KB_2kLines", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = ComputeStats(largeText, EOLCRLF, 50000, 50000)
		}
	})

	b.Run("FindURLRanges_140KB_2kURLs", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = FindURLRanges(largeText)
		}
	})

	b.Run("FormatJSONLossless_30KB", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := FormatJSONLossless(largeJSON); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("MinifyJSONLossless_30KB", func(b *testing.B) {
		pretty, _ := FormatJSONLossless(largeJSON)
		b.ResetTimer()
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := MinifyJSONLossless(pretty); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("ParseJSONTree_30KB_1800Nodes", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := ParseJSONTree(largeJSON); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("DetectAndDecode_GBK_25KB", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _, _ = DetectAndDecode(gbkBytes)
		}
	})

	b.Run("SQLiteSessionRestore_10Tabs", func(b *testing.B) {
		dir := b.TempDir()
		storePath := filepath.Join(dir, "notepad.json")
		svc := NewServiceWithPath(storePath)
		for i := 0; i < 9; i++ {
			tab := svc.NewTab()
			svc.UpdateContent(tab.ID, strings.Repeat("草稿行内容\n", 100))
		}
		svc.Flush()
		b.ResetTimer()
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = NewServiceWithPath(storePath)
		}
	})

	b.Run("SQLiteSingleTabFlush", func(b *testing.B) {
		dir := b.TempDir()
		svc := NewServiceWithPath(filepath.Join(dir, "notepad.json"))
		id := svc.Snapshot().ActiveTabID
		payload := strings.Repeat("自动存档内容行\n", 200)
		b.ResetTimer()
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if i%2 == 0 {
				svc.UpdateContent(id, payload+"a")
			} else {
				svc.UpdateContent(id, payload+"b")
			}
			svc.Flush()
		}
	})
}
