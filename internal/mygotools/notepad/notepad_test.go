package notepadui

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fancun/internal/notepad"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestHeadlessNotepadRendersTabsStatusBarJSONTreeAndMarkdown(t *testing.T) {
	dir := t.TempDir()
	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	snap := svc.Snapshot()
	svc.UpdateContent(snap.Tabs[0].ID, "1111111111111111111")

	ctrl := newController(Deps{
		Notepad:  svc,
		CopyText: func(string) bool { return true },
	})

	tt := ui.NewTester(ctrl.render, 1080, 720)
	tt.Frame()

	for _, want := range []string{"*new 1", "Normal text file", "length: 19", "lines: 1", "Windows (CR LF)", "UTF-8"} {
		if !tt.HasText(want) {
			t.Fatalf("expected notepad frame to contain %q; got %q", want, tt.Texts())
		}
	}

	// Switch to JSON tab and open collapsible tree view.
	jsonTab := svc.NewTab()
	svc.UpdateContent(jsonTab.ID, `{"user":{"name":"fancun"},"big":123122312312312312312312312312312312312312}`)
	if _, err := svc.FormatJSON(jsonTab.ID); err != nil {
		t.Fatal(err)
	}
	svc.SetViewMode(jsonTab.ID, notepad.ViewTree)
	ctrl.refreshFromService()
	tt.Frame()

	if !tt.HasText("JSON 折叠视图") || !tt.HasText("123122312312312312312312312312312312312312") {
		t.Fatalf("expected JSON tree view with lossless big int, got %q", tt.Texts())
	}

	// Collapse all hides nested "name" field and shows collapsed summary.
	ctrl.jsonTree.collapseAll()
	tt.Frame()
	if !tt.HasText("{ 1 项 }") {
		t.Fatalf("expected collapsed object summary '{ 1 项 }', got %q", tt.Texts())
	}

	// Switch to Markdown split preview and verify rendering.
	mdTab := svc.NewTab()
	svc.SetLanguage(mdTab.ID, notepad.LangMarkdown)
	svc.SetViewMode(mdTab.ID, notepad.ViewSplit)
	svc.UpdateContent(mdTab.ID, "# 方寸记事本\n\n访问 https://example.com")
	ctrl.refreshFromService()
	tt.Frame()

	if !tt.HasText("方寸记事本") || !tt.HasText("Markdown") {
		t.Fatalf("expected Markdown split preview, got %q", tt.Texts())
	}

	// Verify UI copy never leaks internal framework names.
	joined := strings.ToLower(strings.Join(tt.Texts(), " "))
	for _, forbidden := range []string{"wails", "mygo", "fluidui", "webview2"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("UI text leaked framework name %q: %s", forbidden, joined)
		}
	}
}

func BenchmarkNotepadUIFrames(b *testing.B) {
	b.Run("SteadyFrame_TextEditor_2000Lines", func(b *testing.B) {
		svc := notepad.NewServiceWithPath(filepath.Join(b.TempDir(), "notepad.json"))
		id := svc.Snapshot().ActiveTabID
		svc.UpdateContent(id, strings.Repeat("普通文本行内容 https://example.com/test\n", 2000))
		ctrl := newController(Deps{Notepad: svc})
		tt := ui.NewTester(ctrl.render, 1080, 720)
		tt.Frame() // warm caches
		b.ResetTimer()
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			tt.Frame()
		}
	})

	b.Run("SteadyFrame_MarkdownSplit_100Sections", func(b *testing.B) {
		svc := notepad.NewServiceWithPath(filepath.Join(b.TempDir(), "notepad.json"))
		id := svc.Snapshot().ActiveTabID
		svc.SetLanguage(id, notepad.LangMarkdown)
		svc.SetViewMode(id, notepad.ViewSplit)
		svc.UpdateContent(id, strings.Repeat("## 章节标题\n\n这是一段 **加粗** 与 `代码` 的 Markdown 正文，包含链接 https://example.com 。\n\n", 50))
		ctrl := newController(Deps{Notepad: svc})
		tt := ui.NewTester(ctrl.render, 1080, 720)
		tt.Frame()
		b.ResetTimer()
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			tt.Frame()
		}
	})

	b.Run("SteadyFrame_JSONTree_300Objects", func(b *testing.B) {
		svc := notepad.NewServiceWithPath(filepath.Join(b.TempDir(), "notepad.json"))
		id := svc.Snapshot().ActiveTabID
		var jb strings.Builder
		jb.WriteString(`{"items":[`)
		for i := 0; i < 100; i++ {
			if i > 0 {
				jb.WriteByte(',')
			}
			jb.WriteString(`{"id":123122312312312312312312312312312312312312,"name":"item","ok":true}`)
		}
		jb.WriteString(`]}`)
		svc.SetLanguage(id, notepad.LangJSON)
		svc.SetViewMode(id, notepad.ViewTree)
		svc.UpdateContent(id, jb.String())
		ctrl := newController(Deps{Notepad: svc})
		tt := ui.NewTester(ctrl.render, 1080, 720)
		tt.Frame()
		b.ResetTimer()
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			tt.Frame()
		}
	})

	b.Run("SteadyFrame_LargeFile_100MB_1.3MLines", func(b *testing.B) {
		dir := b.TempDir()
		bigPath := filepath.Join(dir, "huge_100mb.log")
		f, err := os.Create(bigPath)
		if err != nil {
			b.Fatal(err)
		}
		bw := bufio.NewWriterSize(f, 256*1024)
		for i := 0; i < 1300000; i++ {
			fmt.Fprintf(bw, "LINE-%07d 2026-12-28T20:00:00Z INFO req=https://example.com/trace/%d ok=true\r\n", i+1, i+1)
		}
		_ = bw.Flush()
		_ = f.Close()

		svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
		defer svc.Close()
		tab, err := svc.OpenFile(bigPath)
		if err != nil {
			b.Fatal(err)
		}
		doc := svc.LargeDoc(tab.ID)
		doc.WaitIndex()

		ctrl := newController(Deps{Notepad: svc})
		tt := ui.NewTester(ctrl.render, 1080, 720)
		tt.Frame()
		// Jump right into the middle of the 1.3M-line file!
		ctrl.jumpLargeToLine(doc, "650000")
		tt.Frame()

		b.ResetTimer()
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			tt.Frame()
		}
	})
}

func TestHeadlessLargeFileViewJumpAndDisplay(t *testing.T) {
	dir := t.TempDir()
	bigPath := filepath.Join(dir, "sample_3mb.log")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	bw := bufio.NewWriterSize(f, 256*1024)
	for i := 0; i < 40000; i++ {
		fmt.Fprintf(bw, "ROW-%06d https://example.com/item/%d payload=ok\r\n", i+1, i+1)
	}
	_ = bw.Flush()
	_ = f.Close()

	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()
	tab, err := svc.OpenFile(bigPath)
	if err != nil {
		t.Fatalf("OpenFile large failed: %v", err)
	}
	doc := svc.LargeDoc(tab.ID)
	doc.WaitIndex()

	ctrl := newController(Deps{Notepad: svc})
	tt := ui.NewTester(ctrl.render, 1080, 720)
	tt.Frame()

	if !tt.HasText("极速大文件") || !tt.HasText("ROW-000001") {
		t.Fatalf("expected large-file view header and row 1, got %q", tt.Texts())
	}

	ctrl.jumpLargeToLine(doc, "25000")
	tt.Frame()
	if !tt.HasText("ROW-025000") || !tt.HasText("Ln: 25000") {
		t.Fatalf("expected jump to line 25000, got %q", tt.Texts())
	}
}

func TestLinkHoverShowsPointerCursorInEditor(t *testing.T) {
	dir := t.TempDir()
	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()
	id := svc.Snapshot().ActiveTabID
	svc.UpdateContent(id, "前缀文本 https://example.com/docs 结尾\n第二行纯文本")

	ctrl := newController(Deps{Notepad: svc})
	tt := ui.NewTester(ctrl.render, 1080, 720)
	tt.Frame()

	// Move mouse over the plain text on line 2 -> should be CursorText (I-beam)
	// MenuBar(28) + Divider(1) + TabBar(36) + Divider(1) + Toolbar(40) + Divider(1) = 107
	tt.Move(90, 150)
	tt.Frame()
	if got := tt.Cursor(); got != ui.CursorText {
		t.Fatalf("expected CursorText on non-link text, got %v", got)
	}

	// Scan across line 1 (Y = 126) to verify hovering over https://example.com/docs sets CursorPointer
	sawPointer := false
	for x := float32(100); x <= 340; x += 8 {
		tt.Move(x, 126)
		tt.Frame()
		if tt.Cursor() == ui.CursorPointer {
			sawPointer = true
			break
		}
	}
	if !sawPointer {
		t.Fatalf("expected CursorPointer when hovering over URL in editor; last cursor=%v", tt.Cursor())
	}
}

func TestSQLToolbarAndCtrlWheelZoom(t *testing.T) {
	dir := t.TempDir()
	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()
	id := svc.Snapshot().ActiveTabID
	svc.SetLanguage(id, notepad.LangSQL)
	svc.UpdateContent(id, "select id, name from users where active = 1;")

	ctrl := newController(Deps{Notepad: svc})
	tt := ui.NewTester(ctrl.render, 1080, 720)
	tt.Frame()

	if !tt.HasText("SQL") || !tt.HasText("格式化") || !tt.HasText("100%") {
		t.Fatalf("expected SQL mode, Format button, and 100%% zoom indicator; got %q", tt.Texts())
	}

	// Plain scroll without Ctrl must NOT be consumed by zoom handler
	if ctrl.handleInputEvent(ui.InputEvent{Kind: ui.InputScroll, DY: -120}) {
		t.Fatal("scroll without Ctrl must pass through to editor")
	}
	// Ctrl + Wheel Up (negative DY zooms in) and Ctrl + Wheel Down (positive DY zooms out)
	if !ctrl.handleInputEvent(ui.InputEvent{Kind: ui.InputScroll, DY: -120, Mods: ui.Ctrl}) {
		t.Fatal("expected Ctrl+WheelUp to be consumed")
	}
	tt.Frame()
	if got := ctrl.currentFontSize(); got <= notepad.DefaultFontSize {
		t.Fatalf("expected Ctrl+WheelUp to increase font size above %v, got %v", notepad.DefaultFontSize, got)
	}

	if !ctrl.handleInputEvent(ui.InputEvent{Kind: ui.InputScroll, DY: 120, Mods: ui.Ctrl}) {
		t.Fatal("expected Ctrl+WheelDown to be consumed")
	}
	tt.Frame()
	if got := ctrl.currentFontSize(); got != notepad.DefaultFontSize {
		t.Fatalf("expected Ctrl+WheelDown to return font size to %v, got %v", notepad.DefaultFontSize, got)
	}

	// Verify Ctrl+= and Ctrl+0 shortcuts
	tt.Key(ui.Ctrl, ui.KeyEqual)
	tt.Frame()
	if ctrl.currentFontSize() <= notepad.DefaultFontSize {
		t.Fatalf("expected Ctrl+= to zoom in, got %v", ctrl.currentFontSize())
	}
	tt.Key(ui.Ctrl, ui.Key0)
	tt.Frame()
	if ctrl.currentFontSize() != notepad.DefaultFontSize {
		t.Fatalf("expected Ctrl+0 to reset font size, got %v", ctrl.currentFontSize())
	}
}

func TestDragAndDropOpensArbitraryFileFormat(t *testing.T) {
	dir := t.TempDir()
	pyPath := filepath.Join(dir, "make_report.py")
	if err := os.WriteFile(pyPath, []byte("def build():\n    return 42\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()

	ctrl := newController(Deps{Notepad: svc})
	tt := ui.NewTester(ctrl.render, 1080, 720)
	tt.Frame()

	// Dragging over the window should be accepted (FileDragOver -> true) and show drop overlay.
	if !tt.DragFiles(300, 300) {
		t.Fatal("expected Notepad window to accept dragged files")
	}
	if !tt.HasText("松开以在 Fancun 记事本中打开") {
		t.Fatalf("expected drag-over overlay prompt, got %q", tt.Texts())
	}

	// Dropping make_report.py should open it directly in a tab!
	if !tt.DropFiles(300, 300, pyPath) {
		t.Fatal("expected Notepad window to take dropped file")
	}
	tt.Frame()

	tab, ok := svc.ActiveTab()
	if !ok || tab.Title != "make_report.py" || tab.Language != notepad.LangPython || !strings.Contains(tab.Content, "def build():") {
		t.Fatalf("expected make_report.py opened as Python after drop, got ok=%v tab=%#v", ok, tab)
	}
}

func TestLargeFileViewSupportsMultiLineTextSelectionWithoutGutterNumbers(t *testing.T) {
	dir := t.TempDir()
	bigPath := filepath.Join(dir, "selectable_3mb.log")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	bw := bufio.NewWriterSize(f, 256*1024)
	for i := 0; i < 55000; i++ {
		fmt.Fprintf(bw, "ALPHA-%06d https://example.com/row/%d OMEGA\r\n", i+1, i+1)
	}
	_ = bw.Flush()
	_ = f.Close()

	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()
	tab, err := svc.OpenFile(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	svc.LargeDoc(tab.ID).WaitIndex()

	ctrl := newController(Deps{Notepad: svc})
	tt := ui.NewTester(ctrl.render, 1080, 720)
	tt.Frame()

	// Drag-select across lines 1..3 inside the text area (right of ~64px gutter, below 107px top bars).
	tt.Press(76, 118)
	tt.Move(260, 164)
	tt.Release(260, 164)
	tt.Frame()

	tt.Key(ui.Ctrl, ui.KeyC)
	tt.Frame()
	copied := tt.Clipboard()
	if !strings.Contains(copied, "ALPHA-000001") || !strings.Contains(copied, "ALPHA-000002") {
		t.Fatalf("expected multi-line selection to copy rows 1..2, got %q", copied)
	}
	if strings.HasPrefix(copied, "1\n") || strings.Contains(copied, "\n2\n") {
		t.Fatalf("line numbers from gutter must not be copied into selection: %q", copied)
	}
}

func TestMenuBarAndSettingsModalRender(t *testing.T) {
	dir := t.TempDir()
	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()

	ctrl := newController(Deps{Notepad: svc})
	tt := ui.NewTester(ctrl.render, 1080, 720)
	tt.Frame()

	tt.Frame() // second frame after layout bounds are measured
	for _, menu := range []string{"文件(F)", "编辑(E)", "搜索(S)", "编码(N)", "语言(L)", "设置(T)", "new 1 - Fancun 记事本"} {
		if !tt.HasText(menu) {
			t.Fatalf("expected custom title/menu bar item %q, got %q", menu, tt.Texts())
		}
	}
	// Verify title is truly centered in the 1080px window (center X ≈ 540)
	r, ok := tt.Find("new 1 - Fancun 记事本")
	if !ok {
		t.Fatalf("expected to find window title rect")
	}
	centerX := r.X + r.W/2
	if diff := centerX - 540; diff < -3 || diff > 3 {
		t.Fatalf("expected window title centered near x=540, got center=%.1f (rect=%+v)", centerX, r)
	}

	// Open Settings modal and verify expected sections including independent theme selector
	ctrl.settingsModalOpen = true
	tt.Frame()
	for _, want := range []string{"记事本设置", "外观与主题", "GitHub 亮色", "GitHub 暗色", "跟随方寸", "系统打开方式与右键菜单", "编辑与显示", "正文字号（支持 Ctrl + 滚轮缩放）"} {
		if !tt.HasText(want) {
			t.Fatalf("expected settings modal text %q, got %q", want, tt.Texts())
		}
	}
	if ctrl.currentTheme() != notepad.ThemeGitHubLight {
		t.Fatalf("expected default UI theme to be github-light, got %q", ctrl.currentTheme())
	}
	ctrl.setTheme(notepad.ThemeGitHubDark)
	tt.Frame()
	if ctrl.currentTheme() != notepad.ThemeGitHubDark || svc.Theme() != notepad.ThemeGitHubDark {
		t.Fatalf("expected switched theme to persist as github-dark, ui=%q svc=%q", ctrl.currentTheme(), svc.Theme())
	}
	ctrl.settingsModalOpen = false

	// Open 语言(L) menu and verify clean non-duplicated labels (no "SQL · SQL" or "JSON · JSON")
	ctrl.menuLangOpen = true
	tt.Frame()
	for _, want := range []string{"纯文本", "JSON", "SQL", "Markdown", "Python", "Go", "JavaScript / TS"} {
		if !tt.HasText(want) {
			t.Fatalf("expected clean language menu item %q, got %q", want, tt.Texts())
		}
	}
	for _, bad := range []string{"SQL  ·  SQL", "JSON  ·  JSON", "Python  ·  Python", "Go  ·  Go"} {
		if tt.HasText(bad) {
			t.Fatalf("language menu must not contain duplicated label %q", bad)
		}
	}
}

func TestTabPinReorderSplitAndDetachInteractions(t *testing.T) {
	dir := t.TempDir()
	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()

	t1 := svc.Snapshot().Tabs[0]
	svc.UpdateContent(t1.ID, "PRIMARY_DOC_ALPHA")
	t2 := svc.NewTab()
	svc.UpdateContent(t2.ID, "SECOND_DOC_BETA")
	t3 := svc.NewTab()
	svc.UpdateContent(t3.ID, "THIRD_DOC_GAMMA")

	var detachedWinID string
	deps := Deps{
		Notepad: svc,
		OpenDetachedWindow: func(windowID string, _ *mygo.Point) {
			detachedWinID = windowID
		},
		WindowBounds: func(windowID string) (mygo.Rectangle, bool) {
			if windowID == "" {
				return mygo.Rectangle{X: 1000, Y: 100, Width: 1080, Height: 720}, true
			}
			return mygo.Rectangle{X: 0, Y: 100, Width: 960, Height: 660}, true
		},
	}
	ctrl := newController(deps)
	defer ctrl.cleanup()
	tt := ui.NewTester(ctrl.render, 1080, 720)
	tt.Frame()
	tt.Frame()

	// 1. Drag tab 3 left across tab 1 in the tab bar -> insertion bar (no mid-drag flicker), reorders on release
	r3, ok := tt.Find("*new 3")
	if !ok {
		t.Fatalf("expected *new 3 tab rect, got %q", tt.Texts())
	}
	r1, ok := tt.Find("*new 1")
	if !ok {
		t.Fatalf("expected *new 1 tab rect, got %q", tt.Texts())
	}
	tt.Press(r3.X+12, r3.Y+r3.H/2)
	// Dragging near the left edge inside the window must stay in reorder mode, NEVER accidentally detach!
	tt.Move(4, r1.Y+r1.H/2)
	tt.Frame()
	if ctrl.tabDrag.mode != dragReorder {
		t.Fatalf("expected drag inside window near edge to stay dragReorder, got %v", ctrl.tabDrag.mode)
	}
	tt.Release(r1.X+4, r1.Y+r1.H/2)
	tt.Frame()

	if got := svc.Snapshot().Tabs[0].ID; got != t3.ID {
		t.Fatalf("expected dragged *new 3 to reorder to index 0, got %s (want %s)", got, t3.ID)
	}

	// 2. Right-click tab 3 -> context menu opens with Pin / Split / Detach actions
	r3Now, _ := tt.Find("*new 3")
	tt.RightClickAt(r3Now.X+12, r3Now.Y+r3Now.H/2)
	tt.Frame()
	for _, want := range []string{"固定标签页", "在右侧分栏显示", "独立窗口打开", "关闭其他标签页"} {
		if !tt.HasText(want) {
			t.Fatalf("expected tab context menu item %q, got %q", want, tt.Texts())
		}
	}
	// Click "固定标签页"
	if err := tt.Click("固定标签页"); err != nil {
		t.Fatalf("failed clicking pin action: %v", err)
	}
	tt.Frame()
	if !svc.Snapshot().Tabs[0].Pinned {
		t.Fatal("expected *new 3 to be pinned after clicking context menu")
	}

	// 3. Drag *new 2 down into the right half of the editor -> shows split drop zone & opens split pane
	r2, ok := tt.Find("*new 2")
	if !ok {
		t.Fatalf("expected *new 2 tab rect, got %q", tt.Texts())
	}
	tt.Press(r2.X+12, r2.Y+r2.H/2)
	tt.Move(820, 360)
	tt.Frame()
	if !tt.HasText("松开以在右侧分栏显示") {
		t.Fatalf("expected right split drop-zone hint while dragging over right half, got %q", tt.Texts())
	}
	tt.Release(820, 360)
	tt.Frame()

	if ctrl.split.tabID != t2.ID || ctrl.split.content != "SECOND_DOC_BETA" {
		t.Fatalf("expected split pane tabID=%s content=SECOND_DOC_BETA, got id=%q content=%q", t2.ID, ctrl.split.tabID, ctrl.split.content)
	}
	if !tt.HasText("纯文本") {
		t.Fatalf("expected split pane header language badge, got %q", tt.Texts())
	}

	// 4. Drag *new 2 well outside the window (>36px outside) -> shows detach indicator & spawns detached window
	r2Again, _ := tt.Find("*new 2")
	tt.Press(r2Again.X+12, r2Again.Y+r2Again.H/2)
	tt.Move(-80, 260)
	tt.Frame()
	if !tt.HasText("松开以独立窗口打开") {
		t.Fatalf("expected detach badge while dragging outside window, got %q", tt.Texts())
	}
	tt.Release(-80, 260)
	tt.Frame()

	if detachedWinID == "" {
		t.Fatal("expected dragging tab outside window to invoke OpenDetachedWindow")
	}

	// 5. Render the detached window and drag *new 2 RIGHT BACK into the main window's tab bar!
	detachedCtrl := newControllerWithWindow(deps, detachedWinID)
	defer detachedCtrl.cleanup()
	dt := ui.NewTester(detachedCtrl.render, 960, 660)
	dt.Frame()
	dt.Frame()
	if detachedCtrl.activeContent != "SECOND_DOC_BETA" || !dt.HasText("*new 2") || !dt.HasText("合回主窗口") {
		t.Fatalf("expected detached window to render *new 2 and merge button, got content=%q texts=%q", detachedCtrl.activeContent, dt.Texts())
	}

	dr2, ok := dt.Find("*new 2")
	if !ok {
		t.Fatalf("expected *new 2 in detached window, got %q", dt.Texts())
	}
	// Detached window is at X=0; main window is at X=1000..2080, Y=100..820.
	// Dragging to local (1150, 90) lands at screen (1150, 190) -> main window local (150, 90) inside main tab bar!
	dt.Press(dr2.X+12, dr2.Y+dr2.H/2)
	dt.Move(1150, 90)
	dt.Frame()
	tt.Frame()
	if !tt.HasText("松开以合入此窗口") {
		t.Fatalf("expected main window to display incoming dock preview, got %q", tt.Texts())
	}
	dt.Release(1150, 90)
	dt.Frame()
	tt.Frame()

	for _, tab := range svc.Snapshot().Tabs {
		if tab.ID == t2.ID && tab.WindowID != "" {
			t.Fatalf("expected *new 2 docked back into main window, still has WindowID=%q", tab.WindowID)
		}
	}
}

func TestTabBarHorizontalMouseWheelScroll(t *testing.T) {
	dir := t.TempDir()
	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()
	for i := 0; i < 12; i++ {
		tab := svc.NewTab()
		svc.UpdateContent(tab.ID, fmt.Sprintf("doc %d", i))
	}

	ctrl := newController(Deps{Notepad: svc})
	defer ctrl.cleanup()
	tt := ui.NewTester(ctrl.render, 520, 480)
	tt.Frame()
	tt.Frame()

	if ctrl.tabScroll.X != 0 {
		t.Fatalf("expected initial tabScroll.X == 0, got %v", ctrl.tabScroll.X)
	}
	// Vertical mouse wheel down over tab bar (Y=90) must scroll tabs horizontally right!
	tt.Scroll(200, 90, 0, 120)
	tt.Frame()
	if ctrl.tabScroll.X <= 0 {
		t.Fatalf("expected vertical wheel scroll over overflowing tab bar to scroll horizontally, got tabScroll.X=%v", ctrl.tabScroll.X)
	}
	afterRight := ctrl.tabScroll.X
	// Vertical mouse wheel up scrolls horizontally back left!
	tt.Scroll(200, 90, 0, -120)
	tt.Frame()
	if ctrl.tabScroll.X >= afterRight {
		t.Fatalf("expected wheel up to scroll tab bar back left, before=%v after=%v", afterRight, ctrl.tabScroll.X)
	}
}

func TestTabBarDoubleClickBlankCreatesNewTab(t *testing.T) {
	dir := t.TempDir()
	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()

	ctrl := newController(Deps{Notepad: svc})
	defer ctrl.cleanup()
	tt := ui.NewTester(ctrl.render, 1080, 720)
	tt.Frame()
	tt.Frame()

	initialCount := len(svc.Snapshot().Tabs)
	if ctrl.tabStripBox.W < 400 {
		t.Fatalf("expected wide tab strip box, got %+v", ctrl.tabStripBox)
	}
	// Double-click far out in the blank region of the tab strip (well beyond the first tab).
	blankX := ctrl.tabStripBox.X + ctrl.tabStripBox.W - 120
	blankY := ctrl.tabStripBox.Y + ctrl.tabStripBox.H/2
	tt.Press(blankX, blankY)
	tt.Release(blankX, blankY)
	tt.Frame()
	tt.Press(blankX, blankY)
	tt.Release(blankX, blankY)
	tt.Frame()

	if got := len(svc.Snapshot().Tabs); got != initialCount+1 {
		t.Fatalf("expected double-clicking blank tab strip to create a new tab (want %d, got %d)", initialCount+1, got)
	}
}

func TestCloseTabSaveConfirmation(t *testing.T) {
	dir := t.TempDir()
	svc := notepad.NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()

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
	tt.Frame()

	// 1. Empty new tab (no content ever typed) closes immediately with NO confirmation modal!
	emptyTab := svc.NewTab()
	ctrl.refreshFromService()
	ctrl.closeTab(emptyTab.ID)
	tt.Frame()
	if ctrl.hasCloseConfirm() || tt.HasText("保存更改？") {
		t.Fatalf("empty new tab should close without confirmation modal")
	}
	for _, tab := range svc.Snapshot().Tabs {
		if tab.ID == emptyTab.ID {
			t.Fatalf("expected empty new tab closed immediately")
		}
	}

	// 2. New tab where user typed then deleted all content back to "" ALSO closes without confirmation!
	clearedTab := svc.NewTab()
	svc.UpdateContent(clearedTab.ID, "temporary")
	svc.UpdateContent(clearedTab.ID, "")
	ctrl.refreshFromService()
	ctrl.closeTab(clearedTab.ID)
	tt.Frame()
	if ctrl.hasCloseConfirm() || tt.HasText("保存更改？") {
		t.Fatalf("cleared empty new tab should close without confirmation modal")
	}

	// 3. Non-empty new tab prompts confirmation -> 取消 keeps tab, 另存并关闭 saves + closes!
	draftTab := svc.NewTab()
	svc.UpdateContent(draftTab.ID, "unsaved draft body")
	ctrl.refreshFromService()
	ctrl.closeTab(draftTab.ID)
	tt.Frame()
	if !ctrl.hasCloseConfirm() || !tt.HasText("保存更改？") || !tt.HasText("另存并关闭") {
		t.Fatalf("expected save confirmation modal for non-empty new tab, got %q", tt.Texts())
	}
	// Cancel keeps tab open
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	if ctrl.hasCloseConfirm() {
		t.Fatal("expected confirmation modal closed after 取消")
	}
	if _, ok := ctrl.findTabInService(draftTab.ID); !ok {
		t.Fatal("expected draft tab kept after 取消")
	}

	// Save-As canceled keeps tab open
	allowSaveAs = false
	ctrl.closeTab(draftTab.ID)
	tt.Frame()
	if err := tt.Click("另存并关闭"); err != nil {
		t.Fatalf("click 另存并关闭 (cancel): %v", err)
	}
	if _, ok := ctrl.findTabInService(draftTab.ID); !ok {
		t.Fatal("expected draft tab kept when Save-As dialog is canceled")
	}

	// Save-As confirmed writes file to disk & closes tab!
	allowSaveAs = true
	ctrl.closeTab(draftTab.ID)
	tt.Frame()
	if err := tt.Click("另存并关闭"); err != nil {
		t.Fatalf("click 另存并关闭 (confirm): %v", err)
	}
	if _, ok := ctrl.findTabInService(draftTab.ID); ok {
		t.Fatal("expected draft tab closed after Save-As completed")
	}
	rawSaved, err := os.ReadFile(saveAsTarget)
	if err != nil || strings.TrimSpace(string(rawSaved)) != "unsaved draft body" {
		t.Fatalf("expected draft saved to disk, err=%v raw=%q", err, string(rawSaved))
	}

	// 4. Clean disk file closes immediately with NO confirmation; dirty disk file prompts & saves/discards!
	diskPath := filepath.Join(dir, "existing.txt")
	_ = os.WriteFile(diskPath, []byte("original"), 0o644)
	cleanTab, err := svc.OpenFile(diskPath)
	if err != nil {
		t.Fatal(err)
	}
	ctrl.refreshFromService()
	ctrl.closeTab(cleanTab.ID)
	tt.Frame()
	if ctrl.hasCloseConfirm() {
		t.Fatal("clean disk file should close without confirmation")
	}

	dirtyTab, err := svc.OpenFile(diskPath)
	if err != nil {
		t.Fatal(err)
	}
	svc.UpdateContent(dirtyTab.ID, "updated content")
	ctrl.refreshFromService()
	ctrl.closeTab(dirtyTab.ID)
	tt.Frame()
	if !ctrl.hasCloseConfirm() || !tt.HasText("保存") || !tt.HasText("不保存") {
		t.Fatalf("expected save confirmation for dirty disk file, got %q", tt.Texts())
	}
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click 保存: %v", err)
	}
	if _, ok := ctrl.findTabInService(dirtyTab.ID); ok {
		t.Fatal("expected dirty disk file closed after 保存")
	}
	diskBytes, _ := os.ReadFile(diskPath)
	if string(diskBytes) != "updated content" {
		t.Fatalf("expected updated content written to disk, got %q", string(diskBytes))
	}

	// 5. Dirty disk file + 不保存 closes tab without modifying disk file!
	dirtyTab2, _ := svc.OpenFile(diskPath)
	svc.UpdateContent(dirtyTab2.ID, "discard me")
	ctrl.refreshFromService()
	ctrl.closeTab(dirtyTab2.ID)
	tt.Frame()
	if err := tt.Click("不保存"); err != nil {
		t.Fatalf("click 不保存: %v", err)
	}
	if _, ok := ctrl.findTabInService(dirtyTab2.ID); ok {
		t.Fatal("expected dirty tab closed after 不保存")
	}
	diskBytes2, _ := os.ReadFile(diskPath)
	if string(diskBytes2) != "updated content" {
		t.Fatalf("expected disk file untouched after 不保存, got %q", string(diskBytes2))
	}

	// 6. Batch closeAllTabs closes empty tabs immediately and prompts with "全部不保存" for multiple dirty tabs!
	d1 := svc.NewTab()
	svc.UpdateContent(d1.ID, "dirty 1")
	d2 := svc.NewTab()
	svc.UpdateContent(d2.ID, "dirty 2")
	_ = svc.NewTab() // empty new tab -> closed immediately
	ctrl.refreshFromService()
	ctrl.closeAllTabs()
	tt.Frame()
	if !tt.HasText("剩余 2 个未保存") || !tt.HasText("全部不保存") {
		t.Fatalf("expected batch close prompt for 2 dirty tabs, got %q", tt.Texts())
	}
	if err := tt.Click("全部不保存"); err != nil {
		t.Fatalf("click 全部不保存: %v", err)
	}
	if ctrl.hasCloseConfirm() {
		t.Fatal("expected confirm queue cleared after 全部不保存")
	}
	if _, ok := ctrl.findTabInService(d1.ID); ok {
		t.Fatal("expected d1 closed after 全部不保存")
	}
	if _, ok := ctrl.findTabInService(d2.ID); ok {
		t.Fatal("expected d2 closed after 全部不保存")
	}
}
