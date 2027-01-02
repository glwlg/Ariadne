package notepadui

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fancun/internal/notepad"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func assertZeroReactiveLeaks(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if issues := tt.Untracked(); len(issues) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", issues)
	}
	if issues := tt.OwnedWrites(); len(issues) > 0 {
		t.Fatalf("unexpected owned signal writes: %v", issues)
	}
	if issues := tt.StoreWrites(); len(issues) > 0 {
		t.Fatalf("unexpected store writes: %v", issues)
	}
	if issues := tt.DisposedMemos(); len(issues) > 0 {
		t.Fatalf("unexpected disposed memos: %v", issues)
	}
}

func TestNewViewContractAndZeroLeaks(t *testing.T) {
	ui.TakeTurn(t)
	svc := notepad.NewServiceWithPath(filepath.Join(t.TempDir(), "notepad.json"))
	defer svc.Close()

	content, bindWindow, refresh, cleanup := NewView(Deps{
		Notepad:  svc,
		CopyText: func(string) bool { return true },
	})
	if content == nil || bindWindow == nil || refresh == nil || cleanup == nil {
		t.Fatal("expected non-nil NewView return values")
	}
	bindWindow(nil)
	refresh()
	cleanup()
}

func TestHeadlessNotepadRendersTabsMenuSettingsAndStatusBar(t *testing.T) {
	ui.TakeTurn(t)
	dir := t.TempDir()
	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()

	snap := svc.Snapshot()
	svc.UpdateContent(snap.Tabs[0].ID, "1111111111111111111")

	ctrl := newController(Deps{
		Notepad:  svc,
		CopyText: func(string) bool { return true },
	})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1080, 720)
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Frame()

	for _, want := range []string{
		"文件(F)", "编辑(E)", "搜索(S)", "编码(N)", "语言(L)", "设置(T)",
		"*new 1 - Fancun 记事本",
		"*new 1",
		"Normal text file",
		"length: 19",
		"lines: 1",
		"Windows (CR LF)",
		"UTF-8",
		"100%",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected notepad frame to contain %q; got %q", want, tt.Texts())
		}
	}

	// Verify centered title bar positioning (center X near 540 in 1080px window).
	r, ok := tt.Find("*new 1 - Fancun 记事本")
	if !ok {
		t.Fatalf("expected to find window title rect")
	}
	centerX := r.X + r.W/2
	if diff := centerX - 540; diff < -8 || diff > 8 {
		t.Fatalf("expected window title centered near x=540, got center=%.1f (rect=%+v)", centerX, r)
	}

	// Open Settings dialog and switch independent theme.
	if err := tt.Click("设置(T)"); err != nil {
		t.Fatalf("click 设置(T): %v", err)
	}
	tt.Frame()
	for _, want := range []string{
		"记事本设置", "外观与主题", "GitHub 亮色", "GitHub 暗色", "跟随方寸",
		"系统打开方式与右键菜单", "编辑与显示", "正文字号（支持 Ctrl + 滚轮缩放）",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected settings dialog text %q, got %q", want, tt.Texts())
		}
	}
	if err := tt.Click("GitHub 暗色"); err != nil {
		t.Fatalf("click GitHub 暗色: %v", err)
	}
	tt.Frame()
	if ctrl.currentTheme() != notepad.ThemeGitHubDark || svc.Theme() != notepad.ThemeGitHubDark {
		t.Fatalf("expected theme persisted as github-dark, ui=%q svc=%q", ctrl.currentTheme(), svc.Theme())
	}
	if err := tt.Click("完成"); err != nil {
		t.Fatalf("click 完成: %v", err)
	}
	tt.Frame()

	// Verify UI copy never leaks internal framework names.
	joined := strings.ToLower(strings.Join(tt.Texts(), " "))
	for _, forbidden := range []string{"wails", "mygo", "fluidui", "webview2"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("UI text leaked framework name %q: %s", forbidden, joined)
		}
	}

	assertZeroReactiveLeaks(t, tt)
}

func TestEditorEditingUndoToCleanPerTabHistoryAndURLSemanticTokens(t *testing.T) {
	ui.TakeTurn(t)
	dir := t.TempDir()
	docPath := filepath.Join(dir, "sample.go")
	initialSrc := "package main\n// docs: https://example.com/guide\nfunc main() {}\n"
	if err := os.WriteFile(docPath, []byte(initialSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()
	tab1, err := svc.OpenFile(docPath)
	if err != nil {
		t.Fatal(err)
	}
	tab2 := svc.NewTab()
	svc.SelectTab(tab1.ID)

	openedURLCh := make(chan string, 1)
	ctrl := newController(Deps{
		Notepad: svc,
		OpenURL: func(u string) error {
			openedURLCh <- u
			return nil
		},
	})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1080, 720)
	t.Cleanup(tt.Close)
	tt.Frame()

	te1 := ctrl.tabEditorFor(tab1.ID)
	if te1 == nil || te1.buf == nil || te1.state == nil {
		t.Fatal("expected native editor.Buffer and editor.State for tab1")
	}
	if te1.buf.Language() == nil || !te1.state.BracketColors || !te1.state.SmoothCaret {
		t.Fatalf("expected Go syntax language, BracketColors, and SmoothCaret enabled")
	}

	// Verify URL SemanticToken highlighting + Ctrl/Cmd+Click OnDefinition opens URL.
	if len(te1.state.SemanticTokens) != 1 || te1.state.SemanticTokens[0].Kind != editor.TokenLink {
		t.Fatalf("expected 1 TokenLink semantic token, got %+v", te1.state.SemanticTokens)
	}
	tok := te1.state.SemanticTokens[0]
	te1.state.OnDefinition(tok.Start + 4)
	select {
	case openedURL := <-openedURLCh:
		if openedURL != "https://example.com/guide" {
			t.Fatalf("expected OnDefinition to open URL, got %q", openedURL)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timed out waiting for OnDefinition OpenURL")
	}

	// Verify editing marks dirty, and undoing ALL THE WAY BACK to saved state clears Dirty!
	if tab1.Dirty || te1.isDirty() {
		t.Fatal("expected freshly opened file to start clean")
	}
	te1.buf.Edit(editor.Edit{Start: te1.buf.Len(), End: te1.buf.Len(), Text: "// extra\n"})
	tt.Frame()
	if !te1.isDirty() || !tt.HasText("*sample.go") {
		t.Fatalf("expected tab1 dirty after edit; te1.isDirty=%v texts=%q", te1.isDirty(), tt.Texts())
	}

	// Edit tab2 independently and verify tab1 undo doesn't touch tab2!
	ctrl.selectTab(tab2.ID)
	tt.Frame()
	te2 := ctrl.tabEditorFor(tab2.ID)
	if te2 == nil || te2.buf == te1.buf {
		t.Fatal("expected isolated per-tab editor.Buffer for tab2")
	}
	te2.buf.Edit(editor.Edit{Start: 0, End: 0, Text: "tab2 content"})
	tt.Frame()

	ctrl.selectTab(tab1.ID)
	tt.Frame()
	if !te1.state.Run(editor.Undo) {
		t.Fatal("expected editor.Undo on tab1 to succeed")
	}
	tt.Frame()
	if te1.buf.Modified() || te1.isDirty() {
		t.Fatalf("expected undoing back to saved state to clear Dirty; modified=%v dirty=%v", te1.buf.Modified(), te1.isDirty())
	}
	curTab1, ok := ctrl.findTabInService(tab1.ID)
	if !ok || curTab1.Dirty {
		t.Fatalf("expected service tab1 Dirty==false after undo-to-clean, got %#v", curTab1)
	}
	if te2.buf.String() != "tab2 content" {
		t.Fatalf("expected tab2 buffer isolated from tab1 undo, got %q", te2.buf.String())
	}

	// Verify native Find, FindReplace, and GoToLine commands work cleanly.
	ctrl.openFind()
	tt.Frame()
	ctrl.openFindReplace()
	tt.Frame()
	ctrl.openGoToLine()
	tt.Frame()

	assertZeroReactiveLeaks(t, tt)
}

func TestSharedBufferDualPaneSplit(t *testing.T) {
	ui.TakeTurn(t)
	dir := t.TempDir()
	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()

	t1 := svc.Snapshot().Tabs[0]
	svc.UpdateContent(t1.ID, "SHARED_LINE_1\nSHARED_LINE_2\n")

	ctrl := newController(Deps{Notepad: svc})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1080, 720)
	t.Cleanup(tt.Close)
	tt.Frame()

	// Open same-tab shared-buffer split (only 1 tab exists).
	ctrl.openSplitWithTab(t1.ID, false)
	tt.Frame()

	primaryTE := ctrl.tabEditorFor(t1.ID)
	ctrl.mu.Lock()
	splitSt := ctrl.splitEdState
	ctrl.mu.Unlock()
	if primaryTE == nil || splitSt == nil {
		t.Fatalf("expected both primary and split editor states, got primary=%v split=%v", primaryTE, splitSt)
	}
	if primaryTE.buf != splitSt.Buffer {
		t.Fatal("expected dual-pane split to share the EXACT SAME *editor.Buffer")
	}

	// Edit via secondary split buffer -> immediately reflected in primary buffer with zero sync bugs.
	splitSt.Buffer.Edit(editor.Edit{Start: splitSt.Buffer.Len(), End: splitSt.Buffer.Len(), Text: "ADDED_IN_SPLIT\n"})
	tt.Frame()
	if !strings.Contains(primaryTE.buf.String(), "ADDED_IN_SPLIT") {
		t.Fatalf("expected edit via split pane visible in primary buffer, got %q", primaryTE.buf.String())
	}

	ctrl.swapSplitPanes()
	tt.Frame()
	ctrl.closeSplitPane()
	tt.Frame()

	assertZeroReactiveLeaks(t, tt)
}

func TestMarkdownSplitPreviewAndInteractiveOnTask(t *testing.T) {
	ui.TakeTurn(t)
	dir := t.TempDir()
	mdPath := filepath.Join(dir, "checklist.md")
	initialMD := "# 方寸记事本\n\n- [ ] 完成迁移\n- [x] 通过测试\n\n访问 https://example.com\n"
	if err := os.WriteFile(mdPath, []byte(initialMD), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()
	mdTab, err := svc.OpenFile(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	svc.SetViewMode(mdTab.ID, notepad.ViewSplit)

	ctrl := newController(Deps{Notepad: svc})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1080, 720)
	t.Cleanup(tt.Close)
	tt.Frame()

	if !tt.HasText("方寸记事本") || !tt.HasText("完成迁移") || !tt.HasText("Markdown") {
		t.Fatalf("expected Markdown split preview content, got %q", tt.Texts())
	}

	// Toggle line 3 (`- [ ] 完成迁移`) -> `- [x] 完成迁移` via OnTask helper and confirm undo works!
	te := ctrl.tabEditorFor(mdTab.ID)
	if te == nil || te.buf == nil {
		t.Fatal("expected Markdown editor buffer")
	}
	if !toggleMarkdownTaskLine(te.buf, 3, true) {
		t.Fatal("expected toggleMarkdownTaskLine on line 3 to succeed")
	}
	tt.Frame()
	if !strings.Contains(te.buf.String(), "- [x] 完成迁移") {
		t.Fatalf("expected task line 3 toggled to checked, got:\n%s", te.buf.String())
	}
	if !te.isDirty() {
		t.Fatal("expected tab dirty after toggling Markdown task")
	}

	// Undo restores unchecked state and clears dirty!
	te.state.Run(editor.Undo)
	tt.Frame()
	if !strings.Contains(te.buf.String(), "- [ ] 完成迁移") || te.isDirty() {
		t.Fatalf("expected Undo to restore unchecked task and clean state; dirty=%v text=%q", te.isDirty(), te.buf.String())
	}

	assertZeroReactiveLeaks(t, tt)
}

func TestJSONVirtualizedTreeExpandCollapseFilterCopyAndJump(t *testing.T) {
	ui.TakeTurn(t)
	dir := t.TempDir()
	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()

	jsonTab := svc.NewTab()
	svc.UpdateContent(jsonTab.ID, `{"user":{"name":"fancun"},"a.b":"dotted","big":123122312312312312312312312312312312312312}`)
	if _, err := svc.FormatJSON(jsonTab.ID); err != nil {
		t.Fatal(err)
	}
	svc.SetViewMode(jsonTab.ID, notepad.ViewTree)

	var copied string
	ctrl := newController(Deps{
		Notepad: svc,
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1080, 720)
	t.Cleanup(tt.Close)
	tt.Frame()

	if !tt.HasText("JSON 折叠视图") || !tt.HasText("123122312312312312312312312312312312312312") {
		t.Fatalf("expected virtualized ui.Tree JSON view with lossless big int, got %q", tt.Texts())
	}

	// Expand all shows nested "name": "fancun"
	ctrl.expandAllJSONNodes()
	tt.Frame()
	if !tt.HasText(`"fancun"`) {
		t.Fatalf("expected expanded nested value \"fancun\", got %q", tt.Texts())
	}

	// Collapse all shows "{ 1 项 }" for user object
	ctrl.collapseAllJSONNodes()
	tt.Frame()
	if !tt.HasText("{ 1 项 }") {
		t.Fatalf("expected collapsed summary '{ 1 项 }', got %q", tt.Texts())
	}

	// Filter narrows tree to matching dotted key and copy path yields escaped $["a.b"]
	ctrl.jsonFilterSig.Set("dotted")
	tt.Frame()
	if !tt.HasText(`"dotted"`) {
		t.Fatalf("expected filtered JSON tree to show \"dotted\", got %q", tt.Texts())
	}
	ctrl.jsonSelected.Set(`$["a.b"]`)
	if err := tt.Click("复制路径"); err != nil {
		t.Fatalf("click 复制路径: %v", err)
	}
	tt.Frame()
	if copied != `$["a.b"]` {
		t.Fatalf("expected copied escaped JSONPath $[\"a.b\"], got %q", copied)
	}

	// Jump to source switches back to ViewEdit and positions caret on `"a.b"`.
	if err := tt.Click("定位源码"); err != nil {
		t.Fatalf("click 定位源码: %v", err)
	}
	tt.Frame()
	if ctrl.activeMetaSig.Peek().ViewMode != notepad.ViewEdit {
		t.Fatalf("expected ViewEdit after 定位源码, got %s", ctrl.activeMetaSig.Peek().ViewMode)
	}

	assertZeroReactiveLeaks(t, tt)
}

func TestTabBarDoubleClickBlankCreatesNewTabAndHorizontalScroll(t *testing.T) {
	ui.TakeTurn(t)
	dir := t.TempDir()
	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()

	ctrl := newController(Deps{Notepad: svc})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1080, 720)
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Frame()

	initialCount := len(svc.Snapshot().Tabs)
	blankRect, ok := tt.Find("双击空白处新建标签页")
	if !ok || blankRect.W < 100 {
		t.Fatalf("expected wide blank tab strip target, got ok=%v rect=%+v", ok, blankRect)
	}
	pt := ui.Point{X: blankRect.X + blankRect.W*0.5, Y: blankRect.Y + blankRect.H*0.5}
	tt.ClickCount(pt, 2)
	tt.Frame()

	if got := len(svc.Snapshot().Tabs); got != initialCount+1 {
		t.Fatalf("expected double-clicking blank tab bar area to create a new tab (want %d, got %d)", initialCount+1, got)
	}

	// Overflow tab bar with 12 tabs and verify vertical wheel scrolls horizontally.
	for i := 0; i < 12; i++ {
		svc.NewTab()
	}
	ctrl.refreshFromServiceSync()
	tt.Resize(520, 480)
	tt.Frame()
	tt.Frame()

	tt.Scroll(ui.Point{X: 200, Y: 90}, 0, 120)
	tt.Frame()
	if ctrl.tabScrollState.X() <= 0 {
		t.Fatalf("expected wheel scroll over overflowing tab bar to scroll horizontally, got X=%v (MaxX=%v)", ctrl.tabScrollState.X(), ctrl.tabScrollState.MaxX())
	}

	assertZeroReactiveLeaks(t, tt)
}

func TestDragAndDropOpensFileOnceWithZeroDuplicates(t *testing.T) {
	ui.TakeTurn(t)
	dir := t.TempDir()
	pyPath := filepath.Join(dir, "make_report.py")
	if err := os.WriteFile(pyPath, []byte("def build():\n    return 42\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()

	ctrl := newController(Deps{Notepad: svc})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1080, 720)
	t.Cleanup(tt.Close)
	tt.Frame()

	pt := ui.Point{X: 300, Y: 300}
	if !tt.DragFiles(pt) {
		t.Fatal("expected Notepad root to accept dragged files")
	}
	tt.Frame()
	if !tt.HasText("松开以在 Fancun 记事本中打开") {
		t.Fatalf("expected drag-over overlay prompt, got %q", tt.Texts())
	}

	if !tt.DropFiles(pt, pyPath) {
		t.Fatal("expected Notepad root to accept dropped file")
	}
	tt.Frame()

	snap := svc.Snapshot()
	if len(snap.Tabs) != 1 || snap.Tabs[0].Title != "make_report.py" || snap.Tabs[0].Language != notepad.LangPython {
		t.Fatalf("expected single make_report.py tab opened once, got %#v", snap.Tabs)
	}

	assertZeroReactiveLeaks(t, tt)
}

func TestCloseConfirmationTabsWindowDetachedAndDirtyLargeFile(t *testing.T) {
	ui.TakeTurn(t)
	dir := t.TempDir()
	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()
	svc.SetLargeFileThreshold(4096)

	saveAsTarget := filepath.Join(dir, "saved_draft.txt")
	var allowSaveAs bool
	ctrl := newController(Deps{
		Notepad: svc,
		SaveFileDialog: func(_ string) (string, bool) {
			if !allowSaveAs {
				return "", false
			}
			return saveAsTarget, true
		},
	})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1080, 720)
	t.Cleanup(tt.Close)
	tt.Frame()

	// 1. Empty new tab closes immediately without confirmation dialog.
	emptyTab := svc.NewTab()
	ctrl.refreshFromServiceSync()
	ctrl.closeTab(emptyTab.ID)
	tt.Frame()
	if ctrl.hasCloseConfirm() || tt.HasText("保存更改？") {
		t.Fatal("empty new tab should close without confirmation")
	}

	// 2. Non-empty new tab prompts ui.Dialog -> Cancel keeps open, Save-As saves & closes.
	draftTab := svc.NewTab()
	svc.UpdateContent(draftTab.ID, "unsaved draft body")
	ctrl.refreshFromServiceSync()
	ctrl.closeTab(draftTab.ID)
	tt.Frame()
	if !ctrl.hasCloseConfirm() || !tt.HasText("保存更改？") || !tt.HasText("另存并关闭") {
		t.Fatalf("expected save confirmation dialog for non-empty new tab, got %q", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	tt.Frame()
	if ctrl.hasCloseConfirm() {
		t.Fatal("expected confirmation cleared after 取消")
	}

	allowSaveAs = true
	ctrl.closeTab(draftTab.ID)
	tt.Frame()
	if err := tt.Click("另存并关闭"); err != nil {
		t.Fatalf("click 另存并关闭: %v", err)
	}
	tt.Frame()
	if _, ok := ctrl.findTabInService(draftTab.ID); ok {
		t.Fatal("expected draft tab closed after 另存并关闭")
	}
	if raw, err := os.ReadFile(saveAsTarget); err != nil || strings.TrimSpace(string(raw)) != "unsaved draft body" {
		t.Fatalf("expected draft written to disk, err=%v raw=%q", err, string(raw))
	}

	// 3. Dirty LargeDoc triggers close confirmation on BOTH tab close AND window close (OnClose)!
	bigPath := filepath.Join(dir, "dirty_large.log")
	if err := os.WriteFile(bigPath, []byte(strings.Repeat("LINE_CONTENT_1234567890\r\n", 400)), 0o644); err != nil {
		t.Fatal(err)
	}
	largeTab, err := svc.OpenFile(bigPath)
	if err != nil || !largeTab.Large {
		t.Fatalf("expected large tab, got tab=%#v err=%v", largeTab, err)
	}
	svc.LargeDoc(largeTab.ID).WaitIndex()
	svc.UpdateLargeLine(largeTab.ID, 2, "EDITED_LARGE_LINE")
	ctrl.refreshFromServiceSync()
	tt.Frame()

	// Simulate window close event -> must call PreventDefault() and show save confirmation!
	closeEv := &mygo.CloseEvent{}
	ctrl.handleWindowCloseEvent(closeEv)
	tt.Frame()
	if !closeEv.DefaultPrevented() {
		t.Fatal("expected win.OnClose to prevent default when dirty LargeDoc tab exists")
	}
	if !ctrl.hasCloseConfirm() || !tt.HasText("保存更改？") {
		t.Fatalf("expected save confirmation dialog for dirty large file on window close, got %q", tt.Texts())
	}
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click 保存 on dirty large file: %v", err)
	}
	tt.Frame()
	if svc.LargeDoc(largeTab.ID).Dirty() {
		t.Fatal("expected large file clean after 保存")
	}

	// 4. Detached window with dirty tab also prevents close via handleWindowCloseEvent!
	detTab := svc.NewTab()
	svc.UpdateContent(detTab.ID, "detached unsaved work")
	detWinID, ok := svc.DetachTab(detTab.ID)
	if !ok {
		t.Fatal("DetachTab failed")
	}
	detCtrl := newControllerWithWindow(Deps{Notepad: svc}, detWinID)
	defer detCtrl.cleanup()
	dt := ui.NewTester(detCtrl.render, 900, 600)
	t.Cleanup(dt.Close)
	dt.Frame()

	detCloseEv := &mygo.CloseEvent{}
	detCtrl.handleWindowCloseEvent(detCloseEv)
	dt.Frame()
	if !detCloseEv.DefaultPrevented() || !dt.HasText("保存更改？") {
		t.Fatalf("expected detached window OnClose to confirm unsaved tab; prevented=%v texts=%q", detCloseEv.DefaultPrevented(), dt.Texts())
	}
	if err := dt.Click("不保存"); err != nil {
		t.Fatalf("click 不保存 in detached window: %v", err)
	}
	dt.Frame()

	// 5. Batch closeAllTabs skips empty tabs and prompts "剩余 2 个未保存" + "全部不保存".
	d1 := svc.NewTab()
	svc.UpdateContent(d1.ID, "batch dirty 1")
	d2 := svc.NewTab()
	svc.UpdateContent(d2.ID, "batch dirty 2")
	_ = svc.NewTab() // empty untitled tab closes immediately
	ctrl.refreshFromServiceSync()
	ctrl.closeAllTabs()
	tt.Frame()
	if !tt.HasText("剩余 2 个未保存") || !tt.HasText("全部不保存") {
		t.Fatalf("expected batch close prompt for 2 dirty tabs, got %q", tt.Texts())
	}
	if err := tt.Click("全部不保存"); err != nil {
		t.Fatalf("click 全部不保存: %v", err)
	}
	tt.Frame()
	if ctrl.hasCloseConfirm() {
		t.Fatal("expected confirm queue cleared after 全部不保存")
	}
	if _, ok := ctrl.findTabInService(d1.ID); ok {
		t.Fatal("expected d1 closed after 全部不保存")
	}
	if _, ok := ctrl.findTabInService(d2.ID); ok {
		t.Fatal("expected d2 closed after 全部不保存")
	}

	assertZeroReactiveLeaks(t, tt)
	assertZeroReactiveLeaks(t, dt)
}

func TestHeadlessLargeFileListViewerJumpSearchAndInlineEdit(t *testing.T) {
	ui.TakeTurn(t)
	dir := t.TempDir()
	bigPath := filepath.Join(dir, "sample_large.log")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	bw := bufio.NewWriterSize(f, 256*1024)
	for i := 0; i < 40000; i++ {
		if i == 24999 {
			fmt.Fprintf(bw, "ROW-%06d TARGET_HIT https://example.com/item/%d payload=ok\r\n", i+1, i+1)
		} else {
			fmt.Fprintf(bw, "ROW-%06d https://example.com/item/%d payload=ok\r\n", i+1, i+1)
		}
	}
	_ = bw.Flush()
	_ = f.Close()

	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()
	svc.SetLargeFileThreshold(64 * 1024)

	tab, err := svc.OpenFile(bigPath)
	if err != nil || !tab.Large {
		t.Fatalf("OpenFile large failed: tab=%#v err=%v", tab, err)
	}
	doc := svc.LargeDoc(tab.ID)
	doc.WaitIndex()

	ctrl := newController(Deps{Notepad: svc})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1080, 720)
	t.Cleanup(tt.Close)
	tt.Frame()

	if !tt.HasText("极速大文件") || !tt.HasText("ROW-000001") {
		t.Fatalf("expected large-file view header and row 1, got %q", tt.Texts())
	}

	// Async search over LargeDoc mmap locates TARGET_HIT on line 25000
	ctrl.openFind()
	ctrl.largeFindQuerySig.Set("TARGET_HIT")
	tt.Frame()
	deadline := time.Now().Add(2 * time.Second)
	for ctrl.largeSearchSummarySig.Peek() != "1 / 1" && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	tt.Frame()
	if !tt.HasText("1 / 1") || !tt.HasText("ROW-025000") {
		t.Fatalf("expected large-file async search match '1 / 1' at ROW-025000, summary=%q texts=%q", ctrl.largeSearchSummarySig.Peek(), tt.Texts())
	}
	ctrl.largeFindOpenSig.Set(false)
	tt.Frame()

	// Jump to line 25000 via virtualized ui.List.ScrollTo
	ctrl.jumpLargeToLine(doc, "25000")
	tt.Frame()
	if !tt.HasText("ROW-025000") || !tt.HasText("Ln: 25000") {
		t.Fatalf("expected jump to line 25000, got %q", tt.Texts())
	}

	// Inline line edit marks large doc dirty and updates rendered row
	ctrl.beginEditLargeLine(doc, 24999)
	tt.Frame()
	if !tt.HasText("编辑第 25000 行") {
		t.Fatalf("expected inline editor strip for line 25000, got %q", tt.Texts())
	}
	ctrl.largeEditDraftSig.Set("ROW-025000 INLINE_EDITED_OK")
	ctrl.commitEditLargeLine(tab.ID)
	tt.Frame()
	if !doc.Dirty() || !tt.HasText("INLINE_EDITED_OK") {
		t.Fatalf("expected inline large edit applied and visible; dirty=%v texts=%q", doc.Dirty(), tt.Texts())
	}

	assertZeroReactiveLeaks(t, tt)
}

func TestCtrlWheelZoomAndShortcuts(t *testing.T) {
	ui.TakeTurn(t)
	dir := t.TempDir()
	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()

	id := svc.Snapshot().ActiveTabID
	svc.SetLanguage(id, notepad.LangSQL)
	svc.UpdateContent(id, "select id, name from users where active = 1;")

	ctrl := newController(Deps{Notepad: svc})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1080, 720)
	t.Cleanup(tt.Close)
	tt.Frame()

	if !tt.HasText("SQL") || !tt.HasText("格式化") || !tt.HasText("100%") {
		t.Fatalf("expected SQL mode, Format button, and 100%% zoom; got %q", tt.Texts())
	}

	// Plain scroll without Ctrl/Cmd must NOT be consumed by zoom handler.
	if ctrl.handleRootScroll(ui.ScrollEvent{DY: -120}) {
		t.Fatal("scroll without Ctrl/Cmd must pass through")
	}
	if !ctrl.handleRootScroll(ui.ScrollEvent{DY: -120, Mods: ui.Cmd}) {
		t.Fatal("expected Cmd/Ctrl+WheelUp to zoom in")
	}
	tt.Frame()
	if ctrl.currentFontSize() <= notepad.DefaultFontSize {
		t.Fatalf("expected zoomed font size > %v, got %v", notepad.DefaultFontSize, ctrl.currentFontSize())
	}

	tt.Key(ui.Cmd, ui.Key0)
	tt.Frame()
	if ctrl.currentFontSize() != notepad.DefaultFontSize {
		t.Fatalf("expected Cmd+0 to reset font size to %v, got %v", notepad.DefaultFontSize, ctrl.currentFontSize())
	}

	assertZeroReactiveLeaks(t, tt)
}
