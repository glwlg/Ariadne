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

	tab, err := svc.OpenFile(bigPath)
	if err != nil {
		t.Fatalf("OpenFile large failed: %v", err)
	}
	if !tab.Large || tab.Content != "" || tab.FileSize < LargeFileThresholdBytes {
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
