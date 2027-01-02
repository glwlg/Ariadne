package notepad

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestLargeFile(tb testing.TB, dir, name string, lines int) string {
	tb.Helper()
	p := filepath.Join(dir, name)
	f, err := os.Create(p)
	if err != nil {
		tb.Fatal(err)
	}
	bw := bufio.NewWriterSize(f, 256*1024)
	for i := 0; i < lines; i++ {
		if i == lines/2 {
			fmt.Fprintf(bw, "LINE-%07d NEEDLE_MARKER https://example.com/trace/%d payload=ok\r\n", i+1, i+1)
		} else {
			fmt.Fprintf(bw, "LINE-%07d 2026-12-28T20:00:00Z INFO worker=pool-1 latency=1.42ms status=200\r\n", i+1)
		}
	}
	if err := bw.Flush(); err != nil {
		tb.Fatal(err)
	}
	if err := f.Close(); err != nil {
		tb.Fatal(err)
	}
	return p
}

func TestLargeDocMmapIndexSearchEditAndStreamingSave(t *testing.T) {
	dir := t.TempDir()
	// ~4.5 MB, 60,000 lines (exercises both sync initial window and background chunk indexing)
	filePath := writeTestLargeFile(t, dir, "huge.log", 60000)

	doc, err := OpenLargeDoc(filePath, nil)
	if err != nil {
		t.Fatalf("OpenLargeDoc failed: %v", err)
	}
	defer doc.Close()

	doc.WaitIndex()
	// 60,000 lines ending with \r\n yields 60,001 lines (trailing empty line, matching Notepad++).
	if got := doc.LineCount(); got != 60001 {
		t.Fatalf("LineCount=%d want 60001", got)
	}
	if doc.Encoding() != EncodingUTF8 || doc.EOL() != EOLCRLF {
		t.Fatalf("unexpected encoding/eol: %s / %s", doc.Encoding(), doc.EOL())
	}

	line0, trunc0 := doc.LineText(0, true)
	if trunc0 || !strings.HasPrefix(line0, "LINE-0000001 ") {
		t.Fatalf("unexpected line 0: %q trunc=%v", line0, trunc0)
	}
	midLine, _ := doc.LineText(30000, true)
	if !strings.Contains(midLine, "NEEDLE_MARKER") {
		t.Fatalf("expected NEEDLE_MARKER at line 30000, got %q", midLine)
	}

	// Case-sensitive and case-insensitive search over zero-copy mmap
	matches, capped := doc.Search(context.Background(), "NEEDLE_MARKER", true)
	if capped || len(matches) != 1 || matches[0].Line != 30000 {
		t.Fatalf("exact search unexpected: matches=%#v capped=%v", matches, capped)
	}
	matchesCI, _ := doc.Search(context.Background(), "needle_marker", false)
	if len(matchesCI) != 1 || matchesCI[0].Line != 30000 {
		t.Fatalf("case-insensitive search unexpected: %#v", matchesCI)
	}

	// Sparse line edit + streaming atomic save + remap verification
	doc.SetLineEdit(30000, "LINE-0030001 EDITED_BY_FANCUN")
	if !doc.Dirty() || doc.EditedLineCount() != 1 {
		t.Fatalf("expected dirty state with 1 edited line")
	}
	if err := doc.Save(filePath); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	doc.WaitIndex()
	if doc.Dirty() {
		t.Fatal("expected clean state after Save")
	}
	afterLine, _ := doc.LineText(30000, true)
	if afterLine != "LINE-0030001 EDITED_BY_FANCUN" {
		t.Fatalf("expected persisted edited line, got %q", afterLine)
	}
}

func TestLargeDocGBKAndUTF16(t *testing.T) {
	dir := t.TempDir()

	// GBK large doc
	gbkRaw, err := Encode(strings.Repeat("中文日志第一列：连接正常\n第二行：测试\n", 100), EncodingGBK, EOLCRLF)
	if err != nil {
		t.Fatal(err)
	}
	gbkPath := filepath.Join(dir, "gbk.log")
	if err := os.WriteFile(gbkPath, gbkRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	gbkDoc, err := OpenLargeDoc(gbkPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gbkDoc.Close()
	gbkDoc.WaitIndex()
	if gbkDoc.Encoding() != EncodingGBK {
		t.Fatalf("expected GBK, got %s", gbkDoc.Encoding())
	}
	if got, _ := gbkDoc.LineText(0, true); got != "中文日志第一列：连接正常" {
		t.Fatalf("unexpected GBK line 0: %q", got)
	}

	// UTF-16 LE large doc
	u16Raw, err := Encode("第一行 UTF16\n第二行测试\n第三行结束", EncodingUTF16LE, EOLCRLF)
	if err != nil {
		t.Fatal(err)
	}
	u16Path := filepath.Join(dir, "utf16.txt")
	if err := os.WriteFile(u16Path, u16Raw, 0o644); err != nil {
		t.Fatal(err)
	}
	u16Doc, err := OpenLargeDoc(u16Path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer u16Doc.Close()
	u16Doc.WaitIndex()
	if u16Doc.Encoding() != EncodingUTF16LE || u16Doc.LineCount() != 3 {
		t.Fatalf("unexpected UTF16 meta: enc=%s lines=%d", u16Doc.Encoding(), u16Doc.LineCount())
	}
	if got, _ := u16Doc.LineText(1, true); got != "第二行测试" {
		t.Fatalf("unexpected UTF16 line 1: %q", got)
	}
}

func TestServiceLargeFileLifecycleKeepsSQLiteTinyAndRemapsLazily(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "notepad.json")
	bigPath := writeTestLargeFile(t, dir, "service_big.log", 35000) // ~2.8 MB > 2 MB threshold

	svc := NewServiceWithPath(storePath)
	defer svc.Close()

	// Default 32 MB threshold keeps a 2.8 MB file in full ui/editor mode (not LargeDoc).
	if LargeFileThresholdBytes != 32*1024*1024 {
		t.Fatalf("LargeFileThresholdBytes=%d want %d", LargeFileThresholdBytes, 32*1024*1024)
	}
	normalTab, err := svc.OpenFile(bigPath)
	if err != nil {
		t.Fatalf("OpenFile normal 2.8MB failed: %v", err)
	}
	if normalTab.Large {
		t.Fatalf("expected 2.8 MB file to open in normal editor mode under 32 MB threshold")
	}
	svc.CloseTab(normalTab.ID)

	// Lower threshold for fast large-file lifecycle verification.
	svc.SetLargeFileThreshold(2 * 1024 * 1024)
	tab, err := svc.OpenFile(bigPath)
	if err != nil {
		t.Fatalf("OpenFile large failed: %v", err)
	}
	if !tab.Large || tab.Content != "" || tab.FileSize <= 2*1024*1024 {
		t.Fatalf("expected large tab with empty SQLite content, got %#v", tab)
	}

	// Verify fancun.sqlite did NOT bloat with the 2.8 MB file body.
	dbInfo, err := os.Stat(filepath.Join(dir, "fancun.sqlite"))
	if err != nil {
		t.Fatalf("stat fancun.sqlite: %v", err)
	}
	if dbInfo.Size() > 256*1024 {
		t.Fatalf("fancun.sqlite bloated to %d bytes for a large file!", dbInfo.Size())
	}

	doc := svc.LargeDoc(tab.ID)
	if doc == nil {
		t.Fatal("expected LargeDoc handle")
	}
	doc.WaitIndex()
	if _, ok := svc.UpdateLargeLine(tab.ID, 10, "LINE-0000011 UPDATED_VIA_SERVICE"); !ok {
		t.Fatal("UpdateLargeLine failed")
	}
	saved, err := svc.SaveTab(tab.ID)
	if err != nil || saved.Dirty {
		t.Fatalf("SaveTab large failed: tab=%#v err=%v", saved, err)
	}
	svc.Close()

	// Restore in a fresh service instance and verify lazy mmap remap!
	reloaded := NewServiceWithPath(storePath)
	defer reloaded.Close()
	rTab, ok := reloaded.ActiveTab()
	if !ok || !rTab.Large || rTab.FilePath != bigPath {
		t.Fatalf("expected restored large tab, got ok=%v tab=%#v", ok, rTab)
	}
	rDoc := reloaded.LargeDoc(rTab.ID)
	if rDoc == nil {
		t.Fatal("expected lazy LargeDoc remap after restart")
	}
	rDoc.WaitIndex()
	gotLine, _ := rDoc.LineText(10, true)
	if gotLine != "LINE-0000011 UPDATED_VIA_SERVICE" {
		t.Fatalf("unexpected persisted line 10: %q", gotLine)
	}
}

func TestLargeDocEncodingConversionTranscodesAndRecomputesBOM(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "enc_conv.txt")
	initial := "第一行：你好世界\r\n第二行：编码转换测试\r\n第三行：完成"
	if err := os.WriteFile(path, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	doc, err := OpenLargeDoc(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer doc.Close()
	doc.WaitIndex()

	if doc.SourceEncoding() != EncodingUTF8 || doc.TargetEncoding() != EncodingUTF8 {
		t.Fatalf("expected UTF-8 initial, got src=%s dst=%s", doc.SourceEncoding(), doc.TargetEncoding())
	}

	// Convert UTF-8 -> UTF-16 LE: before Save, LineText must STILL decode cleanly using sourceEncoding!
	doc.SetTargetEncoding(EncodingUTF16LE)
	if !doc.Dirty() {
		t.Fatal("expected Dirty() after SetTargetEncoding")
	}
	if line0, _ := doc.LineText(0, true); line0 != "第一行：你好世界" {
		t.Fatalf("expected clean UTF-8 decode prior to Save, got %q", line0)
	}
	if err := doc.Save(path); err != nil {
		t.Fatalf("Save UTF-16 LE failed: %v", err)
	}
	doc.WaitIndex()
	if doc.Dirty() || doc.SourceEncoding() != EncodingUTF16LE || doc.bomLen != 2 {
		t.Fatalf("post-UTF16LE save meta wrong: dirty=%v src=%s bom=%d", doc.Dirty(), doc.SourceEncoding(), doc.bomLen)
	}
	raw, _ := os.ReadFile(path)
	if len(raw) < 2 || raw[0] != 0xFF || raw[1] != 0xFE {
		t.Fatalf("expected UTF-16 LE BOM on disk, got %x", raw[:min(4, len(raw))])
	}
	if line1, _ := doc.LineText(1, true); line1 != "第二行：编码转换测试" {
		t.Fatalf("post-UTF16LE line 1 mismatch: %q", line1)
	}

	// Convert UTF-16 LE -> GBK
	doc.SetTargetEncoding(EncodingGBK)
	if err := doc.Save(path); err != nil {
		t.Fatalf("Save GBK failed: %v", err)
	}
	doc.WaitIndex()
	if doc.SourceEncoding() != EncodingGBK || doc.bomLen != 0 {
		t.Fatalf("post-GBK meta wrong: src=%s bom=%d", doc.SourceEncoding(), doc.bomLen)
	}
	rawGBK, _ := os.ReadFile(path)
	decodedGBK, gotEnc, _ := DetectAndDecode(rawGBK)
	if gotEnc != EncodingGBK || !strings.Contains(decodedGBK, "第一行：你好世界") {
		t.Fatalf("expected valid GBK on disk, got enc=%s text=%q", gotEnc, decodedGBK)
	}
	if line2, _ := doc.LineText(2, true); line2 != "第三行：完成" {
		t.Fatalf("post-GBK line 2 mismatch: %q", line2)
	}

	// Convert GBK -> UTF-8-BOM -> UTF-8 and verify bomLen switches 3 -> 0 without stray FEFF
	doc.SetTargetEncoding(EncodingUTF8BOM)
	if err := doc.Save(path); err != nil {
		t.Fatalf("Save UTF-8-BOM failed: %v", err)
	}
	doc.WaitIndex()
	if doc.bomLen != 3 || doc.SourceEncoding() != EncodingUTF8BOM {
		t.Fatalf("expected bomLen=3 UTF-8-BOM, got bom=%d src=%s", doc.bomLen, doc.SourceEncoding())
	}
	doc.SetTargetEncoding(EncodingUTF8)
	if err := doc.Save(path); err != nil {
		t.Fatalf("Save UTF-8 failed: %v", err)
	}
	doc.WaitIndex()
	if doc.bomLen != 0 || doc.SourceEncoding() != EncodingUTF8 {
		t.Fatalf("expected bomLen=0 UTF-8, got bom=%d src=%s", doc.bomLen, doc.SourceEncoding())
	}
	rawUTF8, _ := os.ReadFile(path)
	if strings.HasPrefix(string(rawUTF8), "\uFEFF") {
		t.Fatalf("expected UTF-8 BOM stripped on disk, got %q", string(rawUTF8[:min(12, len(rawUTF8))]))
	}
	if line0, _ := doc.LineText(0, true); line0 != "第一行：你好世界" {
		t.Fatalf("expected clean UTF-8 line 0 without BOM, got %q", line0)
	}
}

func TestLargeDocSearchConcurrencyWithSaveAndClose(t *testing.T) {
	dir := t.TempDir()
	// ~9 MB (> 8 MB parallel search threshold) to exercise multi-worker search + concurrent Save & Close under -race.
	filePath := writeTestLargeFile(t, dir, "concurrent_9mb.log", 120000)

	doc, err := OpenLargeDoc(filePath, nil)
	if err != nil {
		t.Fatal(err)
	}
	doc.WaitIndex()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 8)
	doneSearch := make(chan struct{})
	go func() {
		defer close(doneSearch)
		for i := 0; i < 6; i++ {
			_, _ = doc.Search(ctx, "NEEDLE_MARKER", true)
			_, _ = doc.Search(ctx, "worker=pool-1", false)
		}
	}()

	// Concurrently apply edits and Save while searches are running in parallel.
	doc.SetLineEdit(10, "LINE-0000011 CONCURRENT_SAVE_OK")
	if err := doc.Save(filePath); err != nil {
		errCh <- err
	}
	doc.WaitIndex()

	// Now Close while another parallel Search is active.
	search2Done := make(chan struct{})
	go func() {
		defer close(search2Done)
		_, _ = doc.Search(context.Background(), "status=200", true)
	}()
	if err := doc.Close(); err != nil {
		errCh <- err
	}
	<-doneSearch
	<-search2Done
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent large-doc error: %v", err)
		}
	}
}

func TestLargeDocLineTextTruncationRespectsCharacterBoundaries(t *testing.T) {
	dir := t.TempDir()

	// 1. UTF-8: 3-byte CJK + 4-byte emoji crossing maxLineDisplayBytes (16384)
	utf8Line := "a" + strings.Repeat("中", 6000) + strings.Repeat("🚀", 1000)
	utf8Path := filepath.Join(dir, "long_utf8.txt")
	if err := os.WriteFile(utf8Path, []byte(utf8Line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	u8Doc, err := OpenLargeDoc(utf8Path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer u8Doc.Close()
	u8Doc.WaitIndex()
	gotU8, truncU8 := u8Doc.LineText(0, true)
	if !truncU8 {
		t.Fatal("expected UTF-8 long line to be truncated")
	}
	if strings.ContainsRune(gotU8, '\uFFFD') {
		t.Fatalf("UTF-8 truncation split a multibyte character (found U+FFFD)")
	}

	// 2. UTF-16 LE with 4-byte surrogate pairs (emoji) crossing maxLineDisplayBytes
	// Offset by 1 BMP char so surrogate pair straddles byte 16384!
	u16Line := "X" + strings.Repeat("🚀", 5000)
	u16Raw, err := Encode(u16Line+"\n", EncodingUTF16LE, EOLLF)
	if err != nil {
		t.Fatal(err)
	}
	u16Path := filepath.Join(dir, "long_utf16.txt")
	if err := os.WriteFile(u16Path, u16Raw, 0o644); err != nil {
		t.Fatal(err)
	}
	u16Doc, err := OpenLargeDoc(u16Path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer u16Doc.Close()
	u16Doc.WaitIndex()
	gotU16, truncU16 := u16Doc.LineText(0, true)
	if !truncU16 {
		t.Fatal("expected UTF-16 long line to be truncated")
	}
	if strings.ContainsRune(gotU16, '\uFFFD') {
		t.Fatalf("UTF-16 truncation split a surrogate pair (found U+FFFD)")
	}

	// 3. GBK with odd ASCII prefix + 2-byte CJK crossing maxLineDisplayBytes
	gbkLine := "A" + strings.Repeat("汉", 9000)
	gbkRaw, err := Encode(gbkLine+"\n", EncodingGBK, EOLLF)
	if err != nil {
		t.Fatal(err)
	}
	gbkPath := filepath.Join(dir, "long_gbk.txt")
	if err := os.WriteFile(gbkPath, gbkRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	gbkDoc, err := OpenLargeDoc(gbkPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gbkDoc.Close()
	gbkDoc.WaitIndex()
	gotGBK, truncGBK := gbkDoc.LineText(0, true)
	if !truncGBK {
		t.Fatal("expected GBK long line to be truncated")
	}
	if strings.ContainsRune(gotGBK, '\uFFFD') {
		t.Fatalf("GBK truncation split a multibyte character (found U+FFFD)")
	}
}

func TestLargeFileRenamePreservesEditsSaveCopyStreamsAndFormatGuarded(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "notepad.json")
	bigPath := filepath.Join(dir, "big.json")
	if err := os.WriteFile(bigPath, []byte(strings.Repeat("{\"line\":\"中文测试\"}\r\n", 1500)), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := NewServiceWithPath(storePath)
	defer svc.Close()
	svc.SetLargeFileThreshold(1024) // force large mode on small test file

	tab, err := svc.OpenFile(bigPath)
	if err != nil || !tab.Large {
		t.Fatalf("expected large tab, got tab=%#v err=%v", tab, err)
	}
	doc := svc.LargeDoc(tab.ID)
	doc.WaitIndex()

	// Formatters must guard tab.Large cleanly instead of formatting empty tab.Content.
	if _, err := svc.FormatJSON(tab.ID); err == nil {
		t.Fatal("expected FormatJSON error on large file")
	}
	if _, err := svc.MinifyJSON(tab.ID); err == nil {
		t.Fatal("expected MinifyJSON error on large file")
	}
	if _, err := svc.FormatSQL(tab.ID); err == nil {
		t.Fatal("expected FormatSQL error on large file")
	}
	if _, err := svc.FormatXML(tab.ID); err == nil {
		t.Fatal("expected FormatXML error on large file")
	}

	// Edit line 5 and change target encoding to GBK WITHOUT saving yet.
	if _, ok := svc.UpdateLargeLine(tab.ID, 5, `{"line":"UNSAVED_EDIT_PRESERVED"}`); !ok {
		t.Fatal("UpdateLargeLine failed")
	}
	if _, err := svc.ConvertEncoding(tab.ID, EncodingGBK); err != nil {
		t.Fatal(err)
	}

	// SaveTabCopy must stream unsaved edits + GBK encoding conversion without altering original tab!
	copyPath := filepath.Join(dir, "big_copy_gbk.json")
	if err := svc.SaveTabCopy(tab.ID, copyPath); err != nil {
		t.Fatalf("SaveTabCopy large failed: %v", err)
	}
	copyRaw, err := os.ReadFile(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	copyText, copyEnc, _ := DetectAndDecode(copyRaw)
	if copyEnc != EncodingGBK || !strings.Contains(copyText, "UNSAVED_EDIT_PRESERVED") {
		t.Fatalf("SaveTabCopy did not preserve unsaved edits or GBK encoding: enc=%s hasEdit=%v", copyEnc, strings.Contains(copyText, "UNSAVED_EDIT_PRESERVED"))
	}

	// RenameTab must preserve unsaved edits on disk-backed large file!
	renamed, err := svc.RenameTab(tab.ID, "big_renamed.json")
	if err != nil {
		t.Fatalf("RenameTab large failed: %v", err)
	}
	if renamed.Title != "big_renamed.json" || !renamed.Dirty {
		t.Fatalf("expected renamed large tab to stay dirty, got %#v", renamed)
	}
	docAfter := svc.LargeDoc(tab.ID)
	if docAfter == nil {
		t.Fatal("expected LargeDoc handle preserved after RenameTab")
	}
	gotLine, _ := docAfter.LineText(5, true)
	if gotLine != `{"line":"UNSAVED_EDIT_PRESERVED"}` {
		t.Fatalf("RenameTab lost unsaved large-file edit! got %q", gotLine)
	}
}

func TestAtomicSavePreservesOriginalFileOnFailure(t *testing.T) {
	dir := t.TempDir()
	// Attempting to replace a directory path fails atomically without removing the directory.
	targetDir := filepath.Join(dir, "protected_dir")
	if err := os.Mkdir(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(targetDir, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("DO_NOT_DELETE"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(targetDir, []byte("overwrite attempt")); err == nil {
		t.Fatal("expected writeFileAtomic onto directory to fail")
	}
	got, err := os.ReadFile(sentinel)
	if err != nil || string(got) != "DO_NOT_DELETE" {
		t.Fatalf("atomic save failure damaged existing path: err=%v got=%q", err, string(got))
	}
}

func BenchmarkLargeFile100MB(b *testing.B) {
	dir := b.TempDir()
	// ~100 MB (1,300,000 lines × ~79 bytes/line)
	filePath := writeTestLargeFile(b, dir, "bench_100mb.log", 1300000)

	b.Run("OpenSyncWindow_100MB", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			doc, err := OpenLargeDoc(filePath, nil)
			if err != nil {
				b.Fatal(err)
			}
			_ = doc.Close()
		}
	})

	b.Run("FullIndex_100MB_1.3MLines", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			doc, err := OpenLargeDoc(filePath, nil)
			if err != nil {
				b.Fatal(err)
			}
			doc.WaitIndex()
			_ = doc.Close()
		}
	})

	doc, err := OpenLargeDoc(filePath, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer doc.Close()
	doc.WaitIndex()

	b.Run("RandomLineRead_100MB", func(b *testing.B) {
		b.ReportAllocs()
		n := doc.LineCount()
		for i := 0; i < b.N; i++ {
			_, _ = doc.LineText((i*7919)%n, true)
		}
	})

	b.Run("SearchExact_100MB", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			m, _ := doc.Search(context.Background(), "NEEDLE_MARKER", true)
			if len(m) != 1 {
				b.Fatalf("expected 1 match, got %d", len(m))
			}
		}
	})

	b.Run("SearchCaseFoldASCII_100MB", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			m, _ := doc.Search(context.Background(), "needle_marker", false)
			if len(m) != 1 {
				b.Fatalf("expected 1 match, got %d", len(m))
			}
		}
	})
}
