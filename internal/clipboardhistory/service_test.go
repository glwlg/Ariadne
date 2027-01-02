package clipboardhistory

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"fancun/internal/appdb"
	"fancun/internal/capturehistory"
	"fancun/internal/contracts"

	goqrcode "github.com/skip2/go-qrcode"
)

func TestClipboardHistoryPersistsAndSearchesText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clipboard_history.json")
	service := NewServiceWithPath(path)

	status := service.AddText(`{"service":"gateway","status":"degraded"}`, "test")
	if status.LastSaveError != "" {
		t.Fatalf("unexpected save error: %s", status.LastSaveError)
	}

	reloaded := NewServiceWithPath(path)
	results := reloaded.Search("gateway")

	if len(results) != 1 {
		t.Fatalf("expected clipboard search result, got %#v", results)
	}
	result := results[0]
	if result.Type != contracts.ResultClipboard {
		t.Fatalf("expected clipboard result, got %s", result.Type)
	}
	if err := contracts.ValidateActionSurface(result); err != nil {
		t.Fatalf("invalid action surface: %v", err)
	}
	if hasActionKind(result, contracts.ActionOpenParent) {
		t.Fatalf("clipboard result must not expose file-only open_parent: %#v", result.Actions)
	}
}

func TestClipboardHistoryNotifiesEntryObserver(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clipboard_history.json")
	service := NewServiceWithPath(path)
	var observed Entry
	RegisterEntryObserver(service, func(entry Entry) {
		observed = entry
	})

	service.AddText("proactive clipboard memory", "test")

	if observed.ID == "" || observed.Text != "proactive clipboard memory" {
		t.Fatalf("expected observer to receive added clipboard entry, got %#v", observed)
	}
}

func TestClipboardHistoryPersistsAndSearchesImage(t *testing.T) {
	dir := t.TempDir()
	service := NewServiceWithPaths(filepath.Join(dir, "clipboard_history.json"), filepath.Join(dir, "clipboard_images"))

	status := service.AddPNG(testPNG(t, 3, 2), "test")
	if status.LastSaveError != "" {
		t.Fatalf("unexpected save error: %s", status.LastSaveError)
	}
	if status.Count != 1 || status.ImageCount != 1 {
		t.Fatalf("expected one image entry, got %#v", status)
	}

	reloaded := NewServiceWithPaths(filepath.Join(dir, "clipboard_history.json"), filepath.Join(dir, "clipboard_images"))
	results := reloaded.Search("图片")
	if len(results) != 1 {
		t.Fatalf("expected image clipboard search result, got %#v", results)
	}
	result := results[0]
	if result.Type != contracts.ResultClipboard || result.Preview.Kind != contracts.PreviewImage {
		t.Fatalf("expected image clipboard result, got %#v", result)
	}
	if err := contracts.ValidateActionSurface(result); err != nil {
		t.Fatalf("invalid image action surface: %v", err)
	}
	if hasActionKind(result, contracts.ActionOpenParent) {
		t.Fatalf("clipboard image result must not expose file-only open_parent: %#v", result.Actions)
	}
}

func TestClipboardHistoryImageDataURL(t *testing.T) {
	dir := t.TempDir()
	service := NewServiceWithPaths(filepath.Join(dir, "clipboard_history.json"), filepath.Join(dir, "clipboard_images"))
	service.AddPNG(testPNG(t, 3, 2), "test")
	entry := service.List("图片", 10)[0]

	dataURL := service.ImageDataURL(entry.ID)
	if len(dataURL) < len("data:image/png;base64,") || dataURL[:22] != "data:image/png;base64," {
		t.Fatalf("expected png data url, got %q", dataURL)
	}
}

func TestClipboardHistoryCreatesThumbnailAndDeletesItWithImage(t *testing.T) {
	dir := t.TempDir()
	service := NewServiceWithPaths(filepath.Join(dir, "clipboard_history.json"), filepath.Join(dir, "clipboard_images"))
	service.AddPNG(testPNG(t, 900, 600), "test")
	entry := service.List("图片", 10)[0]

	if entry.ThumbnailPath == "" || entry.ThumbnailWidth != 512 || entry.ThumbnailHeight != 341 || entry.ThumbnailBytes <= 0 {
		t.Fatalf("expected thumbnail metadata, got %#v", entry)
	}
	if _, err := os.Stat(entry.ThumbnailPath); err != nil {
		t.Fatalf("expected thumbnail file: %v", err)
	}
	if dataURL := service.ThumbnailDataURL(entry.ID); len(dataURL) < len("data:image/png;base64,") || dataURL[:22] != "data:image/png;base64," {
		t.Fatalf("expected thumbnail data url, got %q", dataURL)
	}
	status := service.Status()
	if status.ThumbnailCount != 1 || status.ThumbnailBytes <= 0 || status.ThumbnailDir == "" {
		t.Fatalf("expected thumbnail status, got %#v", status)
	}

	service.Delete(entry.ID)
	if _, err := os.Stat(entry.ImagePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected image removed, err=%v", err)
	}
	if _, err := os.Stat(entry.ThumbnailPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected thumbnail removed, err=%v", err)
	}
}

func TestClipboardHistoryBackfillsMissingThumbnail(t *testing.T) {
	dir := t.TempDir()
	service := NewServiceWithPaths(filepath.Join(dir, "clipboard_history.json"), filepath.Join(dir, "clipboard_images"))
	service.AddPNG(testPNG(t, 900, 600), "test")
	entry := service.List("图片", 10)[0]
	if err := os.Remove(entry.ThumbnailPath); err != nil {
		t.Fatalf("remove thumbnail: %v", err)
	}
	service.clearThumbnailForTest(entry.ID)

	result := service.ensureThumbnails()
	backfilled := service.Entry(entry.ID)

	if result.Created != 1 || backfilled.ThumbnailPath == "" || backfilled.ThumbnailBytes <= 0 {
		t.Fatalf("expected thumbnail backfill, result=%#v entry=%#v", result, backfilled)
	}
	if _, err := os.Stat(backfilled.ThumbnailPath); err != nil {
		t.Fatalf("expected backfilled thumbnail file: %v", err)
	}
}

func TestClipboardImageResultExposesPinnedImageAction(t *testing.T) {
	dir := t.TempDir()
	service := NewServiceWithPaths(filepath.Join(dir, "clipboard_history.json"), filepath.Join(dir, "clipboard_images"))
	service.AddPNG(testPNG(t, 3, 2), "test")

	results := service.Search("图片")
	if len(results) != 1 {
		t.Fatalf("expected one clipboard image result, got %#v", results)
	}
	if !hasActionID(results[0], "pin_clipboard_image") {
		t.Fatalf("clipboard image result should expose pinned image action: %#v", results[0].Actions)
	}
}

func TestClipboardImageCanBeAddedToCaptureHistory(t *testing.T) {
	dir := t.TempDir()
	captures := capturehistory.NewServiceWithPaths(filepath.Join(dir, "capture_history.json"), filepath.Join(dir, "capture_images"))
	service := NewServiceWithPaths(filepath.Join(dir, "clipboard_history.json"), filepath.Join(dir, "clipboard_images"))
	service.captureSink = captures
	service.AddPNG(testPNG(t, 5, 4), "test")
	entry := service.List("图片", 10)[0]

	status := service.AddImageToCapture(entry.ID)
	if status.LastCaptureError != "" || status.Count != 1 || len(status.Entries) != 1 {
		t.Fatalf("expected image to be added to capture history, got %#v", status)
	}
	capture := status.Entries[0]
	if capture.Source != "clipboard_image" || capture.Width != 5 || capture.Height != 4 {
		t.Fatalf("unexpected capture entry: %#v", capture)
	}
	if _, err := os.Stat(capture.ImagePath); err != nil {
		t.Fatalf("expected capture png to exist: %v", err)
	}
}

func TestClipboardImageQRCodeDecode(t *testing.T) {
	service := NewServiceWithPaths(filepath.Join(t.TempDir(), "clipboard_history.json"), filepath.Join(t.TempDir(), "clipboard_images"))
	pngData, err := goqrcode.Encode("fancun clipboard qr", goqrcode.Medium, 128)
	if err != nil {
		t.Fatalf("encode qr: %v", err)
	}
	service.AddPNG(pngData, "test")
	entry := service.List("图片", 10)[0]

	result := service.DecodeImageQRCode(entry.ID)
	if !result.OK || result.Text != "fancun clipboard qr" || result.Source != "clipboard_history" {
		t.Fatalf("expected clipboard qr decode, got %#v", result)
	}
}

func TestClipboardHistoryDeleteAndClearRemoveImageFiles(t *testing.T) {
	dir := t.TempDir()
	service := NewServiceWithPaths(filepath.Join(dir, "clipboard_history.json"), filepath.Join(dir, "clipboard_images"))
	service.AddPNG(testPNG(t, 2, 2), "test")
	first := service.List("图片", 10)[0]
	if _, err := os.Stat(first.ImagePath); err != nil {
		t.Fatalf("expected image file to exist: %v", err)
	}

	service.Delete(first.ID)
	if _, err := os.Stat(first.ImagePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected deleted image file to be removed, err=%v", err)
	}

	service.AddPNG(testPNG(t, 4, 3), "test")
	second := service.List("图片", 10)[0]
	service.ClearUnpinned()
	if _, err := os.Stat(second.ImagePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected cleared image file to be removed, err=%v", err)
	}
}

func TestClipboardHistoryDeduplicatesAndPreservesPin(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "clipboard_history.json"))
	service.AddText("first", "test")
	service.AddText("second", "test")
	first := service.List("first", 10)[0]
	service.TogglePin(first.ID)

	service.AddText("first", "test")
	entries := service.List("", 10)

	if len(entries) != 2 {
		t.Fatalf("expected duplicate to refresh existing entry, got %#v", entries)
	}
	if entries[0].Text != "first" || !entries[0].Pinned {
		t.Fatalf("expected refreshed pinned duplicate first, got %#v", entries[0])
	}
}

func TestClipboardHistorySearchUnderstandsClipPrefix(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "clipboard_history.json"))
	service.AddText("token value from gateway", "test")

	results := service.Search("clip token")

	if len(results) != 1 {
		t.Fatalf("expected clip-prefixed query to find entry, got %#v", results)
	}
}

func TestClipboardHistoryClearUnpinnedKeepsPinned(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "clipboard_history.json"))
	service.AddText("keep me", "test")
	service.AddText("remove me", "test")
	keep := service.List("keep", 10)[0]
	service.TogglePin(keep.ID)

	status := service.ClearUnpinned()
	entries := service.List("", 10)

	if status.Count != 1 || len(entries) != 1 || entries[0].Text != "keep me" {
		t.Fatalf("expected only pinned entry to remain, status=%#v entries=%#v", status, entries)
	}
}

func TestClipboardHistoryRetentionRemovesOldUnpinnedEntriesAndImages(t *testing.T) {
	dir := t.TempDir()
	service := NewServiceWithPaths(filepath.Join(dir, "clipboard_history.json"), filepath.Join(dir, "clipboard_images"))
	now := time.Now()
	service.AddText("old text", "test")
	oldText := service.List("old text", 10)[0]
	service.AddPNG(testPNG(t, 2, 2), "test")
	oldImage := service.List("图片", 10)[0]
	service.AddText("old pinned", "test")
	oldPinned := service.List("old pinned", 10)[0]
	service.TogglePin(oldPinned.ID)
	service.AddText("recent text", "test")
	recent := service.List("recent text", 10)[0]
	service.setCreatedAtForTest(oldText.ID, now.Add(-40*24*time.Hour).Unix())
	service.setCreatedAtForTest(oldImage.ID, now.Add(-45*24*time.Hour).Unix())
	service.setCreatedAtForTest(oldPinned.ID, now.Add(-50*24*time.Hour).Unix())
	service.setCreatedAtForTest(recent.ID, now.Add(-2*24*time.Hour).Unix())

	result := service.ApplyRetentionPolicy(30, true)

	if !result.OK || result.Removed != 2 || result.RemovedImages != 1 || result.KeptPinned != 1 || result.RemainingCount != 2 {
		t.Fatalf("unexpected retention result: %#v", result)
	}
	if _, err := os.Stat(oldImage.ImagePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old clipboard image should be removed, err=%v", err)
	}
	remaining := service.List("", 10)
	if len(remaining) != 2 {
		t.Fatalf("expected two retained entries, got %#v", remaining)
	}
	if service.Entry(oldText.ID).ID != "" || service.Entry(oldImage.ID).ID != "" {
		t.Fatalf("old unpinned entries should be removed, got %#v", remaining)
	}
	if service.Entry(oldPinned.ID).ID == "" || service.Entry(recent.ID).ID == "" {
		t.Fatalf("pinned and recent entries should remain, got %#v", remaining)
	}
}

func TestClipboardHistoryDirectoryPathPersistsToSQLite(t *testing.T) {
	path := t.TempDir()
	service := NewServiceWithPath(path)

	status := service.AddText("save to sqlite directory path", "test")

	if status.LastSaveError != "" || status.Count != 1 {
		t.Fatalf("expected sqlite save through directory path, got %#v", status)
	}
	if _, err := os.Stat(appdb.DatabasePathForPath(path)); err != nil {
		t.Fatalf("expected sqlite database: %v", err)
	}
}

func TestClipboardWatcherPrimesWithoutRecordingExistingText(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "clipboard_history.json"))
	values := []string{"already on clipboard", "new copied token"}
	index := 0
	service.clipboardReader = func(_ string, source string) (Entry, error) {
		if index >= len(values) {
			return makeTextEntry(values[len(values)-1], source), nil
		}
		value := values[index]
		index++
		return makeTextEntry(value, source), nil
	}

	status := service.pollClipboardOnce(false)
	if status.Count != 0 {
		t.Fatalf("initial clipboard baseline should not be recorded: %#v", status)
	}

	status = service.pollClipboardOnce(true)
	entries := service.List("", 10)
	if status.Count != 1 || len(entries) != 1 {
		t.Fatalf("expected one watched clipboard entry, status=%#v entries=%#v", status, entries)
	}
	if entries[0].Text != "new copied token" || entries[0].Source != "clipboard_watcher" {
		t.Fatalf("unexpected watched entry: %#v", entries[0])
	}
}

func TestClipboardWatcherSkipsUnchangedTextAndReportsErrors(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "clipboard_history.json"))
	service.clipboardReader = func(_ string, source string) (Entry, error) {
		return makeTextEntry("same text", source), nil
	}

	service.pollClipboardOnce(false)
	status := service.pollClipboardOnce(true)
	if status.Count != 0 {
		t.Fatalf("unchanged clipboard should not be recorded: %#v", status)
	}

	service.clipboardReader = func(_ string, _ string) (Entry, error) {
		return Entry{}, errors.New("clipboard locked")
	}
	status = service.pollClipboardOnce(true)
	if status.LastWatcherError == "" {
		t.Fatalf("watcher errors should be reported: %#v", status)
	}
}

func TestClipboardWatcherPrimesImageWithoutRecordingBaseline(t *testing.T) {
	dir := t.TempDir()
	service := NewServiceWithPaths(filepath.Join(dir, "clipboard_history.json"), filepath.Join(dir, "clipboard_images"))
	values := [][]byte{testPNG(t, 1, 1), testPNG(t, 2, 2)}
	index := 0
	service.clipboardReader = func(imageDir string, source string) (Entry, error) {
		if index >= len(values) {
			return makeImageEntryFromPNG(values[len(values)-1], imageDir, source)
		}
		value := values[index]
		index++
		return makeImageEntryFromPNG(value, imageDir, source)
	}

	status := service.pollClipboardOnce(false)
	if status.Count != 0 {
		t.Fatalf("initial image baseline should not be recorded: %#v", status)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "clipboard_images", "*.png"))
	if len(files) != 0 {
		t.Fatalf("baseline image file should be removed, got %#v", files)
	}

	status = service.pollClipboardOnce(true)
	entries := service.List("图片", 10)
	if status.ImageCount != 1 || len(entries) != 1 || entries[0].Type != EntryImage {
		t.Fatalf("expected watched image entry, status=%#v entries=%#v", status, entries)
	}
}

func TestClipboardWatcherSettingsPauseForPrivacyOrDisabledSource(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "clipboard_history.json"))

	status := service.ApplyWatcherSettings(true, true)
	if status.WatcherEnabled || status.WatcherRunning || status.LastWatcherError == "" {
		t.Fatalf("privacy mode should pause watcher with visible reason: %#v", status)
	}

	status = service.ApplyWatcherSettings(false, false)
	if status.WatcherEnabled || status.WatcherRunning {
		t.Fatalf("disabled clipboard source should stop watcher: %#v", status)
	}
}

func TestCollectCurrentReportsEmptyClipboard(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "clipboard_history.json"))
	service.clipboardReader = func(_ string, source string) (Entry, error) {
		return makeTextEntry("", source), nil
	}

	status := service.CollectCurrent("manual")
	if status.LastSaveError == "" || status.Count != 0 {
		t.Fatalf("empty clipboard should report a local error without adding entries: %#v", status)
	}
}

func TestClipboardChangeHandlerNotifiesOnMutationsAndPoll(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "clipboard_history.json"))
	var changes atomic.Int32
	RegisterChangeHandler(service, func() {
		changes.Add(1)
	})

	status := service.AddText("alpha", "test")
	firstID := status.Entries[0].ID
	service.AddText("beta", "test")
	service.TogglePin(firstID)
	service.Delete(firstID)
	service.ClearUnpinned()
	if changes.Load() != 5 {
		t.Fatalf("expected 5 change notifications, got %d", changes.Load())
	}

	pollValues := []string{"baseline-text", "watched-change"}
	pollIdx := 0
	service.clipboardReader = func(_ string, source string) (Entry, error) {
		val := pollValues[min(pollIdx, len(pollValues)-1)]
		pollIdx++
		return makeTextEntry(val, source), nil
	}
	service.pollClipboardOnce(false)
	if changes.Load() != 5 {
		t.Fatalf("priming poll should not emit change notification, got %d", changes.Load())
	}
	service.pollClipboardOnce(true)
	if changes.Load() != 6 {
		t.Fatalf("recorded watcher change should emit notification, got %d", changes.Load())
	}
}

func TestClipboardWatcherRestartDoesNotClobberNewWatcherState(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "clipboard_history.json"))
	service.clipboardReader = func(_ string, _ string) (Entry, error) {
		return Entry{}, nil
	}

	oldStop := make(chan struct{})
	oldDone := make(chan struct{})
	newStop := make(chan struct{})
	service.mu.Lock()
	service.watcherEnabled = true
	service.watcherRunning = true
	service.watcherStop = newStop
	service.mu.Unlock()

	exited := make(chan struct{})
	go func() {
		defer close(exited)
		service.runWatcher(oldStop, oldDone)
	}()
	close(oldStop)
	<-exited

	status := service.Status()
	if !status.WatcherRunning {
		t.Fatalf("old watcher exit must not clear new watcher running state: %#v", status)
	}
}

func TestClipboardSQLiteIncrementalSyncPreservesEntriesAndTags(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clipboard_history.json")
	service := NewServiceWithPath(path)

	s1 := service.AddText("https://example.com/a", "test")
	s2 := service.AddText(`{"k":1}`, "test")
	idA := s1.Entries[0].ID
	idB := s2.Entries[0].ID
	service.setCreatedAtForTest(idA, 100)
	service.setCreatedAtForTest(idB, 200)
	service.TogglePin(idA)
	service.Delete(idB)

	reloaded := NewServiceWithPath(path)
	entries := reloaded.List("", 10)
	if len(entries) != 1 || entries[0].ID != idA || !entries[0].Pinned || len(entries[0].Tags) == 0 {
		t.Fatalf("incremental sync did not preserve pinned entry/tags: %#v", entries)
	}

	reloaded.ClearUnpinned()
	reloaded.Delete(idA)
	empty := NewServiceWithPath(path)
	if empty.Status().Count != 0 {
		t.Fatalf("expected all deleted entries to stay deleted after reload, got %#v", empty.Status())
	}
}

func TestTogglePinDuringDebounceWindowIsNeverOverwritten(t *testing.T) {
	oldDelay := historySaveDebounceDelay
	historySaveDebounceDelay = 80 * time.Millisecond
	t.Cleanup(func() {
		historySaveDebounceDelay = oldDelay
	})

	path := filepath.Join(t.TempDir(), "clipboard_history.json")
	service := NewServiceWithPath(path)
	values := []string{"baseline", "captured-entry"}
	idx := 0
	service.clipboardReader = func(_ string, source string) (Entry, error) {
		val := values[min(idx, len(values)-1)]
		idx++
		return makeTextEntry(val, source), nil
	}

	service.pollClipboardOnce(false)
	service.pollClipboardOnce(true)

	entries := service.List("", 10)
	if len(entries) != 1 {
		t.Fatalf("expected 1 watched entry, got %#v", entries)
	}
	id := entries[0].ID

	// Pin immediately while the 80ms debounced save from pollClipboard is still pending.
	service.TogglePin(id)

	// Wait past the debounce window so any stale scheduled flush would have fired.
	time.Sleep(140 * time.Millisecond)

	reloaded := NewServiceWithPath(path)
	got := reloaded.Entry(id)
	if got.ID != id || !got.Pinned {
		t.Fatalf("expected pinned state to survive debounce flush and reload, got %#v", got)
	}
}

func TestRegisterChangeHandlerWithCleanupUnregisters(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "clipboard_history.json"))
	var count atomic.Int32
	cleanup := RegisterChangeHandlerWithCleanup(service, func() {
		count.Add(1)
	})

	service.AddText("one", "test")
	if count.Load() != 1 {
		t.Fatalf("expected 1 notification, got %d", count.Load())
	}

	cleanup()
	// Idempotent second call must not panic.
	cleanup()

	service.AddText("two", "test")
	if count.Load() != 1 {
		t.Fatalf("expected unregistered handler not to fire, got %d", count.Load())
	}
}

func TestClipboardPreservesCodeIndentationAndRejectsBlankText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clipboard_history.json")
	service := NewServiceWithPath(path)

	// Blank / whitespace-only text must be rejected.
	service.AddText("   \t\r\n  ", "test")
	if service.Status().Count != 0 {
		t.Fatalf("whitespace-only text must be rejected, got %#v", service.List("", 10))
	}

	indented := "    func greet() {\n        println(\"hi\")\n    }\n"
	service.AddText(indented, "test")
	entries := service.List("", 10)
	if len(entries) != 1 || entries[0].Text != indented {
		t.Fatalf("expected exact indentation preserved, got %q", entries[0].Text)
	}

	reloaded := NewServiceWithPath(path)
	got := reloaded.Entry(entries[0].ID)
	if got.Text != indented {
		t.Fatalf("expected indentation preserved across SQLite reload, got %q", got.Text)
	}
}

func TestCopyTextSuppressesWatcherSelfEcho(t *testing.T) {
	service := NewServiceWithPath(filepath.Join(t.TempDir(), "clipboard_history.json"))
	var written string
	service.textWriter = func(text string) error {
		written = text
		return nil
	}

	status := service.AddText("    echoed line", "manual")
	id := status.Entries[0].ID
	service.AddText("newer entry", "manual")

	// Prime watcher with newer entry.
	service.clipboardReader = func(_ string, source string) (Entry, error) {
		return makeTextEntry("newer entry", source), nil
	}
	service.pollClipboardOnce(false)

	var changes atomic.Int32
	cleanup := RegisterChangeHandlerWithCleanup(service, func() { changes.Add(1) })
	defer cleanup()

	res := service.CopyText(id)
	if !res.OK || written != "    echoed line" {
		t.Fatalf("expected CopyText to succeed with exact raw text, res=%#v written=%q", res, written)
	}

	// Watcher polls back the exact text we just copied -> must be suppressed (no self-echo).
	service.clipboardReader = func(_ string, source string) (Entry, error) {
		return makeTextEntry(written, source), nil
	}
	service.pollClipboardOnce(true)
	if changes.Load() != 0 {
		t.Fatalf("expected watcher self-echo to be suppressed, got %d notifications", changes.Load())
	}
}

func TestClipboardDeduplicationPreservesExistingTags(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clipboard_history.json")
	service := NewServiceWithPath(path)

	service.mu.Lock()
	entry := makeTextEntry("reusable snippet", "manual")
	entry.Tags = append(entry.Tags, "custom-tag", "important")
	added := service.addEntryLocked(entry)
	service.mu.Unlock()

	// Re-add duplicate text without custom tags.
	service.AddText("reusable snippet", "watcher")
	got := service.Entry(added.ID)
	if !slices.Contains(got.Tags, "custom-tag") || !slices.Contains(got.Tags, "important") {
		t.Fatalf("expected existing tags to be preserved on deduplication, got %#v", got.Tags)
	}
}

func TestTrimLockedProtectsPinnedEntriesAndSyncsStartupTrimToSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clipboard_history.json")
	service := NewServiceWithPath(path)

	// Add 4 entries and pin all of them while below maxEntries.
	for i := range 4 {
		text := fmt.Sprintf("pinned-%d", i)
		service.AddText(text, "test")
		matches := service.List(text, 10)
		if len(matches) != 1 {
			t.Fatalf("expected entry for %q, got %#v", text, matches)
		}
		service.TogglePin(matches[0].ID)
	}

	// Lower maxEntries below the number of pinned entries: trimLocked must not evict pinned items.
	service.mu.Lock()
	service.maxEntries = 3
	removed := service.trimLocked()
	service.mu.Unlock()
	if len(removed) != 0 || service.Status().Count != 4 || service.Status().PinnedCount != 4 {
		t.Fatalf("all-pinned entries must not be evicted by trimLocked, removed=%v status=%#v", removed, service.Status())
	}

	// Adding an unpinned entry evicts only the unpinned entry while all 4 pinned entries survive.
	service.AddText("unpinned-extra", "test")
	if service.Status().Count != 4 || service.Status().PinnedCount != 4 {
		t.Fatalf("expected unpinned entry evicted and 4 pinned preserved, got %#v", service.Status())
	}

	// Startup trim syncs evicted rows to SQLite.
	path2 := filepath.Join(t.TempDir(), "clipboard_startup_trim.json")
	s2 := NewServiceWithPath(path2)
	for i := range 5 {
		s2.AddText(fmt.Sprintf("item-%d", i), "test")
	}
	// Reload with lower maxEntries (simulated by calling load on a fresh service).
	s3 := &Service{
		path:            path2,
		imageDir:        defaultImageDir(path2),
		thumbnailDir:    defaultThumbnailDir(defaultImageDir(path2)),
		maxEntries:      2,
		clipboardReader: readSystemClipboardEntry,
	}
	s3.load()
	if s3.Status().Count != 2 {
		t.Fatalf("expected startup trim to keep 2 entries, got %d", s3.Status().Count)
	}
	// Reloading from SQLite with default maxEntries must only see the 2 surviving rows.
	s4 := NewServiceWithPath(path2)
	if s4.Status().Count != 2 {
		t.Fatalf("expected startup trim deletions synced to SQLite, got %d rows", s4.Status().Count)
	}
}

func TestSQLClassifierRejectsPlainProseAndMatchesRealSQL(t *testing.T) {
	notSQL := []string{
		"token value from gateway",
		"where are you from today",
		"Select your preferred option from the list below",
		"I copied this from clipboard",
		"update your password soon",
	}
	for _, sample := range notSQL {
		ct, _ := classifyText(sample)
		if ct == "sql" {
			t.Fatalf("false-positive SQL classification for %q", sample)
		}
	}

	realSQL := []string{
		"SELECT * FROM users WHERE id = 1",
		"SELECT id, name\nFROM orders\nORDER BY created_at DESC",
		"INSERT INTO audit_logs (event, ts) VALUES ('login', 123)",
		"UPDATE users SET active = 0 WHERE id = 42",
		"DELETE FROM sessions WHERE expired = 1",
		"CREATE TABLE notes (id TEXT PRIMARY KEY, body TEXT)",
		"WITH recent AS (SELECT id FROM items) SELECT * FROM recent",
		"SELECT name FROM users",
	}
	for _, sample := range realSQL {
		ct, _ := classifyText(sample)
		if ct != "sql" {
			t.Fatalf("expected SQL classification for %q, got %q", sample, ct)
		}
	}
}

func TestDIBToImageBitFieldsAndOverflowGuard(t *testing.T) {
	// 1. BITMAPINFOHEADER (40 bytes) + biBitFields with RGBA masks (R=low byte, B=byte 2).
	dib40 := make([]byte, 40+12+4)
	binary.LittleEndian.PutUint32(dib40[0:4], 40)
	binary.LittleEndian.PutUint32(dib40[4:8], 1)
	binary.LittleEndian.PutUint32(dib40[8:12], 1)
	binary.LittleEndian.PutUint16(dib40[12:14], 1)
	binary.LittleEndian.PutUint16(dib40[14:16], 32)
	binary.LittleEndian.PutUint32(dib40[16:20], biBitFields)
	binary.LittleEndian.PutUint32(dib40[40:44], 0x000000FF) // R
	binary.LittleEndian.PutUint32(dib40[44:48], 0x0000FF00) // G
	binary.LittleEndian.PutUint32(dib40[48:52], 0x00FF0000) // B
	// Pixel: R=0x12, G=0x34, B=0x56, X=0x00
	binary.LittleEndian.PutUint32(dib40[52:56], 0x00563412)

	img, err := dibToImage(dib40)
	if err != nil {
		t.Fatalf("dibToImage(biBitFields v1) failed: %v", err)
	}
	if got := img.RGBAAt(0, 0); got != (color.RGBA{R: 0x12, G: 0x34, B: 0x56, A: 0xFF}) {
		t.Fatalf("unexpected RGBA bitfields pixel: got %#v", got)
	}

	// 2. BITMAPV5HEADER (124 bytes) + biBitFields with explicit alpha mask (top-down height = -1).
	dibV5 := make([]byte, 124+4)
	binary.LittleEndian.PutUint32(dibV5[0:4], 124)
	binary.LittleEndian.PutUint32(dibV5[4:8], 1)
	rawNegOne := int32(-1)
	binary.LittleEndian.PutUint32(dibV5[8:12], uint32(rawNegOne))
	binary.LittleEndian.PutUint16(dibV5[12:14], 1)
	binary.LittleEndian.PutUint16(dibV5[14:16], 32)
	binary.LittleEndian.PutUint32(dibV5[16:20], biBitFields)
	binary.LittleEndian.PutUint32(dibV5[40:44], 0x000000FF) // R
	binary.LittleEndian.PutUint32(dibV5[44:48], 0x0000FF00) // G
	binary.LittleEndian.PutUint32(dibV5[48:52], 0x00FF0000) // B
	binary.LittleEndian.PutUint32(dibV5[52:56], 0xFF000000) // A
	binary.LittleEndian.PutUint32(dibV5[124:128], 0x80AABBCC)

	imgV5, err := dibToImage(dibV5)
	if err != nil {
		t.Fatalf("dibToImage(V5 biBitFields) failed: %v", err)
	}
	if got := imgV5.RGBAAt(0, 0); got != (color.RGBA{R: 0xCC, G: 0xBB, B: 0xAA, A: 0x80}) {
		t.Fatalf("unexpected V5 bitfields pixel: got %#v", got)
	}

	// 3. Overflow guard: huge width*height must fail safely without panic or overflow.
	overflow := make([]byte, 64)
	binary.LittleEndian.PutUint32(overflow[0:4], 40)
	binary.LittleEndian.PutUint32(overflow[4:8], 0x40000000)
	binary.LittleEndian.PutUint32(overflow[8:12], 0x40000000)
	binary.LittleEndian.PutUint16(overflow[12:14], 1)
	binary.LittleEndian.PutUint16(overflow[14:16], 32)
	binary.LittleEndian.PutUint32(overflow[16:20], biRGB)
	if _, err := dibToImage(overflow); err == nil {
		t.Fatal("expected overflow dimensions to be rejected")
	}

	// 4. MinInt32 height must be rejected.
	minHeight := make([]byte, 64)
	binary.LittleEndian.PutUint32(minHeight[0:4], 40)
	binary.LittleEndian.PutUint32(minHeight[4:8], 1)
	minInt32 := int32(math.MinInt32)
	binary.LittleEndian.PutUint32(minHeight[8:12], uint32(minInt32))
	binary.LittleEndian.PutUint16(minHeight[12:14], 1)
	binary.LittleEndian.PutUint16(minHeight[14:16], 32)
	if _, err := dibToImage(minHeight); err == nil {
		t.Fatal("expected MinInt32 height to be rejected")
	}
}

func hasActionKind(result contracts.SearchResult, kind contracts.PreviewActionKind) bool {
	for _, action := range result.Actions {
		if action.Kind == kind {
			return true
		}
	}
	return false
}

func hasActionID(result contracts.SearchResult, id string) bool {
	for _, action := range result.Actions {
		if action.ID == id {
			return true
		}
	}
	return false
}

func (s *Service) setCreatedAtForTest(id string, createdAt int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.entries {
		if s.entries[i].ID == id {
			s.entries[i].CreatedAt = createdAt
		}
	}
}

func (s *Service) clearThumbnailForTest(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.entries {
		if s.entries[i].ID == id {
			clearThumbnailFields(&s.entries[i])
		}
	}
}

func testPNG(t *testing.T, width int, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(20 + x), G: uint8(40 + y), B: 160, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}
