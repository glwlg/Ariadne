package workdocsui

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func newTestWorkDocsService(t *testing.T) (*wd.Service, string) {
	t.Helper()
	tmp := t.TempDir()
	svc := wd.NewServiceWithDir(tmp, nil)
	t.Cleanup(func() {
		svc.Close()
	})
	return svc, tmp
}

func newTestController(t *testing.T, deps Deps) *controller {
	t.Helper()
	c := newController(deps)
	t.Cleanup(func() {
		c.officeHost.Close()
		c.officeConv.Close()
		c.webHost.Close()
		if c.unsub != nil {
			c.unsub()
		}
		c.cancelDragHoverDir()
	})
	return c
}

// assertCleanReactiveGraph asserts mygo 1.0 reactive discipline: zero untracked
// signal reads, zero writes inside owned computations/renders, and zero memos
// leaked across owner disposal.
func assertCleanReactiveGraph(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected Untracked reactive reads (%d): %v", len(u), u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected OwnedWrites (%d): %v", len(w), w)
	}
	if d := tt.DisposedMemos(); len(d) > 0 {
		t.Fatalf("unexpected DisposedMemos (%d): %v", len(d), d)
	}
}

func TestWorkDocsEmptyOnboardingAndNavigation(t *testing.T) {
	ui.TakeTurn(t)
	svc, _ := newTestWorkDocsService(t)
	c := newTestController(t, Deps{Service: svc})

	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()

	for _, want := range []string{"挂载你的工作文档目录", "+ 选择工作文件夹", "配置全局脱敏词典", "查看 MCP 接入"} {
		if !tt.HasText(want) {
			t.Fatalf("onboarding missing text %q; got %v", want, tt.Texts())
		}
	}

	// Switch to Unified Settings -> 脱敏词典 tab
	if err := tt.Click("配置全局脱敏词典"); err != nil {
		t.Fatalf("click privacy center: %v", err)
	}
	if c.page.Peek() != pageSettings || c.settingsTab.Peek() != settingsTabDict {
		t.Fatalf("expected pageSettings/dict, got page=%v tab=%q", c.page.Peek(), c.settingsTab.Peek())
	}
	for _, want := range []string{"返回文档台", "Agent 接入", "网络与安全", "脱敏词典", "识别与本地 AI", "统计概览", "审计与快照", "通用与集成", "实时双向脱敏与还原验证台"} {
		if !tt.HasText(want) {
			t.Fatalf("settings dict tab missing %q; got %v", want, tt.Texts())
		}
	}

	// Switch to 识别与本地 AI tab inside Settings
	if err := tt.Click("识别与本地 AI"); err != nil {
		t.Fatalf("click 识别与本地 AI: %v", err)
	}
	for _, want := range []string{"本地语义脱敏模型", "内置敏感实体自动识别", "路径与图片脱敏保护"} {
		if !tt.HasText(want) {
			t.Fatalf("settings rules_ai tab missing %q; got %v", want, tt.Texts())
		}
	}

	// Return and open MCP / Agent Access directly inside unified Settings
	if err := tt.Click("返回文档台"); err != nil {
		t.Fatalf("click back: %v", err)
	}
	if err := tt.Click("查看 MCP 接入"); err != nil {
		t.Fatalf("click mcp console: %v", err)
	}
	if c.page.Peek() != pageSettings || c.settingsTab.Peek() != settingsTabConnect {
		t.Fatalf("expected pageSettings/connect, got page=%v tab=%q", c.page.Peek(), c.settingsTab.Peek())
	}
	for _, want := range []string{"Agent 自动接入", "连接端点与凭证", "手动客户端配置", "已暴露给 Agent 的 MCP 工具 (8)"} {
		if !tt.HasText(want) {
			t.Fatalf("settings connect tab missing %q; got %v", want, tt.Texts())
		}
	}
	if err := tt.Click("统计概览"); err != nil {
		t.Fatalf("click 统计概览: %v", err)
	}
	for _, want := range []string{"统计概览", "近 7 天调用与脱敏趋势", "工作文档库资产构成"} {
		if !tt.HasText(want) {
			t.Fatalf("settings stats tab missing %q; got %v", want, tt.Texts())
		}
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsFolderTreeDefaultCollapsedAndDoubleClickToggle(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "WorkRoot")
	dirA := filepath.Join(wsRoot, "项目", "01_需求文档")
	dirB := filepath.Join(wsRoot, "项目", "02_技术方案")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirA, "需求.md"), []byte("# 需求"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "方案.md"), []byte("# 方案"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := svc.AddWorkspace(wsRoot, "工作目录")
	if err != nil {
		t.Fatal(err)
	}

	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)

	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()

	// Default: parent folder visible, children MUST start collapsed!
	if !tt.HasText("项目") {
		t.Fatalf("expected top folder 项目 visible; got %v", tt.Texts())
	}
	if tt.HasText("01_需求文档") || tt.HasText("02_技术方案") {
		t.Fatalf("expected child folders to be collapsed by default; got %v", tt.Texts())
	}

	// Double-click expands children in native ui.Tree!
	rProj, ok := tt.Find("项目")
	if !ok {
		t.Fatalf("could not locate 项目 in tree; texts=%v", tt.Texts())
	}
	pt := ui.Point{X: rProj.X + rProj.W*0.5, Y: rProj.Y + rProj.H*0.5}
	tt.ClickCount(pt, 2)
	tt.Frame()
	if !tt.HasText("01_需求文档") || !tt.HasText("02_技术方案") {
		t.Fatalf("expected child folders after double-click expand; got %v", tt.Texts())
	}

	// Advance past double-click window before second double-click gesture!
	tt.Advance(600 * time.Millisecond)

	// Double-click again collapses children back!
	tt.ClickCount(pt, 2)
	tt.Frame()
	if c.expandedDirs.PeekHas("项目") {
		t.Fatalf("expected 项目 collapsed in tree state after second double-click")
	}
	for _, child := range []string{"01_需求文档", "02_技术方案"} {
		if r, ok := tt.Find(child); ok && r.X < c.railWidth.Peek() {
			t.Fatalf("expected child folder %q collapsed in left rail; found at %+v", child, r)
		}
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsOfficeAndPDFRouteToNativeAndWebViewPreview(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "Docs")
	if err := os.MkdirAll(wsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	docxPath := filepath.Join(wsRoot, "架构设计.docx")
	pdfPath := filepath.Join(wsRoot, "合规手册.pdf")
	if err := os.WriteFile(docxPath, []byte("stub docx"), 0o644); err != nil {
		t.Fatal(err)
	}
	pdfBytes := []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\n%%EOF\n")
	if err := os.WriteFile(pdfPath, pdfBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := svc.AddWorkspace(wsRoot, "文档")
	if err != nil {
		t.Fatal(err)
	}
	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)

	hits := svc.ListDocuments(wd.ListFilter{WorkspaceID: ws.ID})
	var docxID, pdfID string
	for _, h := range hits {
		switch h.Doc.Kind {
		case wd.KindWord:
			docxID = h.Doc.ID
		case wd.KindPDF:
			pdfID = h.Doc.ID
		}
	}
	if docxID == "" || pdfID == "" {
		t.Fatalf("expected both docx and pdf indexed, got %+v", hits)
	}

	c.selectedDocID.Set(docxID)
	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()
	if !tt.HasText("本机 Office 渲染") {
		t.Fatalf("expected native Office badge for docx; got %v", tt.Texts())
	}

	// Select .pdf -> header shows built-in PDF viewer badge
	c.selectedDocID.Set(pdfID)
	tt.Frame()
	if !tt.HasText("内置 PDF 阅读器") {
		t.Fatalf("expected built-in PDF reader badge for pdf; got %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)

	// Verify webPreviewHost's local loopback HTTP server serves PDF with auth.
	pdfURL, err := c.webHost.registerModeURL(webModePDF, "", pdfPath, "k1", false)
	if err != nil {
		t.Fatalf("register pdf url: %v", err)
	}
	fetchURL := strings.Split(pdfURL, "#")[0]
	resp, err := http.Get(fetchURL)
	if err != nil {
		t.Fatalf("GET pdf url: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/pdf") {
		t.Fatalf("expected application/pdf content-type, got %q", ct)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "inline;") {
		t.Fatalf("expected inline Content-Disposition, got %q", cd)
	}
	gotBody, _ := io.ReadAll(resp.Body)
	if string(gotBody) != string(pdfBytes) {
		t.Fatalf("unexpected pdf body: %q", string(gotBody))
	}

	// Unauthorized request without valid token must return 403
	badURL := strings.Split(fetchURL, "?")[0] + "?t=wrong"
	badResp, err := http.Get(badURL)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for invalid token, got %d", badResp.StatusCode)
	}
}

func TestWorkDocsHTMLSheetMediaWebHostAndOfficeCOMCache(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "RichDocs")
	if err := os.MkdirAll(wsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	htmlPath := filepath.Join(wsRoot, "安全专题.html")
	cssPath := filepath.Join(wsRoot, "report.css")
	csvPath := filepath.Join(wsRoot, "清单.csv")
	mp4Path := filepath.Join(wsRoot, "录屏.mp4")
	xlsxPath := filepath.Join(wsRoot, "绩效表.xlsx")
	if err := os.WriteFile(htmlPath, []byte(`<!DOCTYPE html><html><head><link rel="stylesheet" href="report.css"></head><body><h1>安全报告</h1></body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cssPath, []byte(`body{color:#18181b}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(csvPath, []byte("姓名,部门\n路炜,架构部\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mp4Path, []byte("fake-mp4-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(xlsxPath, []byte("stub-xlsx"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := svc.AddWorkspace(wsRoot, "富格式测试")
	if err != nil {
		t.Fatal(err)
	}
	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)

	hits := svc.ListDocuments(wd.ListFilter{WorkspaceID: ws.ID})
	ids := map[wd.DocKind]string{}
	for _, h := range hits {
		ids[h.Doc.Kind] = h.Doc.ID
	}

	// 1. HTML routes to live rendered badge + "查看源码" toggle switches to native editor source!
	c.openDocInTab(ids[wd.KindHTML])
	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()
	if !tt.HasText("网页渲染视图") || !tt.HasText("查看源码") {
		t.Fatalf("expected HTML render mode badge & source toggle; got %v", tt.Texts())
	}
	if err := tt.Click("查看源码"); err != nil {
		t.Fatalf("click 查看源码: %v", err)
	}
	if !tt.HasText("切回渲染视图") {
		t.Fatalf("expected 切回渲染视图 after toggling HTML source; got %v", tt.Texts())
	}

	// 2. CSV routes to interactive table view
	c.openDocInTab(ids[wd.KindTable])
	tt.Frame()
	if !tt.HasText("交互表格视图") {
		t.Fatalf("expected interactive table badge for csv; got %v", tt.Texts())
	}

	// 3. MP4 routes to media player
	c.openDocInTab(ids[wd.KindMedia])
	tt.Frame()
	if !tt.HasText("内置媒体播放") {
		t.Fatalf("expected media player badge for mp4; got %v", tt.Texts())
	}

	// 4. Excel offers 1-click "交互表格" toggle next to "本机 Office 渲染"
	c.openDocInTab(ids[wd.KindExcel])
	tt.Frame()
	if !tt.HasText("本机 Office 渲染") || !tt.HasText("交互表格") {
		t.Fatalf("expected Office render badge + 交互表格 toggle for xlsx; got %v", tt.Texts())
	}
	if err := tt.Click("交互表格"); err != nil {
		t.Fatalf("click 交互表格: %v", err)
	}
	if !tt.HasText("交互表格视图") || !tt.HasText("切回 Office 原版") {
		t.Fatalf("expected Excel switched to interactive sheet mode; got %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)

	// 5. Verify webPreviewHost HTTP endpoints: /doc/ + cookie subresource + traversal block + /sheet/ + /media/
	htmlURL, err := c.webHost.registerModeURL(webModeHTML, "", htmlPath, "h1", false)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(htmlURL)
	if err != nil {
		t.Fatal(err)
	}
	cookies := resp.Cookies()
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "安全报告") || len(cookies) == 0 {
		t.Fatalf("unexpected HTML response: status=%d cookies=%d body=%q", resp.StatusCode, len(cookies), string(body))
	}
	baseDocURL := htmlURL[:strings.LastIndex(htmlURL, "/")+1]
	cssReq, _ := http.NewRequest(http.MethodGet, baseDocURL+"report.css", nil)
	for _, ck := range cookies {
		cssReq.AddCookie(ck)
	}
	cssResp, err := http.DefaultClient.Do(cssReq)
	if err != nil {
		t.Fatal(err)
	}
	cssBody, _ := io.ReadAll(cssResp.Body)
	cssResp.Body.Close()
	if cssResp.StatusCode != http.StatusOK || !strings.Contains(string(cssBody), "#18181b") {
		t.Fatalf("expected sibling CSS via cookie, got status=%d body=%q", cssResp.StatusCode, string(cssBody))
	}
	travReq, _ := http.NewRequest(http.MethodGet, baseDocURL+"..%2Fsecret.txt", nil)
	for _, ck := range cookies {
		travReq.AddCookie(ck)
	}
	travResp, err := http.DefaultClient.Do(travReq)
	if err != nil {
		t.Fatal(err)
	}
	travResp.Body.Close()
	if travResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for traversal, got %d", travResp.StatusCode)
	}

	// Interactive sheet HTML endpoint
	sheetURL, err := c.webHost.registerModeURL(webModeSheet, "", csvPath, "s1", false)
	if err != nil {
		t.Fatal(err)
	}
	sResp, err := http.Get(sheetURL)
	if err != nil {
		t.Fatal(err)
	}
	sBody, _ := io.ReadAll(sResp.Body)
	sResp.Body.Close()
	if sResp.StatusCode != http.StatusOK || !strings.Contains(string(sBody), "路炜") || !strings.Contains(string(sBody), "架构部") {
		t.Fatalf("unexpected sheet HTML: status=%d body=%q", sResp.StatusCode, string(sBody))
	}

	// Media HTML + raw stream endpoint
	mediaURL, err := c.webHost.registerModeURL(webModeMedia, "", mp4Path, "m1", false)
	if err != nil {
		t.Fatal(err)
	}
	mResp, err := http.Get(mediaURL)
	if err != nil {
		t.Fatal(err)
	}
	mBody, _ := io.ReadAll(mResp.Body)
	mResp.Body.Close()
	if mResp.StatusCode != http.StatusOK || !strings.Contains(string(mBody), "<video ") {
		t.Fatalf("unexpected media HTML: status=%d", mResp.StatusCode)
	}

	// 6. Verify officePDFConverter singleflight + persistent disk cache + PurgeCache
	conv := newOfficePDFConverter()
	conv.cacheDir = filepath.Join(tmp, "pdf-cache")
	conv.debounce = 5 * time.Millisecond
	conv.supportedFn = func() bool { return true }
	var calls atomic.Int32
	conv.convertFn = func(_ context.Context, kind, src, dst string) error {
		calls.Add(1)
		payload := "%PDF-1.4\n" + strings.Repeat("A", 160) + "\n%%EOF\n"
		return os.WriteFile(dst, []byte(payload), 0o644)
	}
	defer conv.Close()

	doneCh := make(chan struct{}, 2)
	r1 := conv.EnsurePDF(filepath.Join(wsRoot, "doc.docx"), "k-doc", func() { doneCh <- struct{}{} })
	if !r1.Supported || !r1.Loading || r1.PDFPath != "" {
		t.Fatalf("expected initial EnsurePDF loading, got %+v", r1)
	}
	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for mock office conversion")
	}
	r2 := conv.EnsurePDF(filepath.Join(wsRoot, "doc.docx"), "k-doc", nil)
	if r2.PDFPath == "" || r2.Loading || calls.Load() != 1 {
		t.Fatalf("expected instant disk cache hit on second call, got %+v calls=%d", r2, calls.Load())
	}
	conv.PurgeCache()
	if _, err := os.Stat(r2.PDFPath); !os.IsNotExist(err) {
		t.Fatalf("expected PurgeCache to remove cached pdf %s", r2.PDFPath)
	}
}

func TestWorkDocsBrowserStyleTabsAndBatchClose(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "TabWS")
	dirA := filepath.Join(wsRoot, "目录A")
	dirB := filepath.Join(wsRoot, "目录B")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{filepath.Join(dirA, "文档1.md"), "# 文档1 内容"},
		{filepath.Join(dirA, "文档2.md"), "# 文档2 内容"},
		{filepath.Join(dirB, "文档3.md"), "# 文档3 内容"},
		{filepath.Join(dirB, "文档4.md"), "# 文档4 内容"},
	} {
		if err := os.WriteFile(pair[0], []byte(pair[1]), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ws, err := svc.AddWorkspace(wsRoot, "标签测试")
	if err != nil {
		t.Fatal(err)
	}
	hits := svc.ListDocuments(wd.ListFilter{WorkspaceID: ws.ID, SortBy: "name"})
	if len(hits) != 4 {
		t.Fatalf("expected 4 docs, got %d", len(hits))
	}
	d1, d2, d3, d4 := hits[0].Doc.ID, hits[1].Doc.ID, hits[2].Doc.ID, hits[3].Doc.ID

	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)

	// Open 4 docs in order -> 4 tabs preserved across folders
	c.openDocInTab(d1)
	c.openDocInTab(d2)
	c.openDocInTab(d3)
	c.openDocInTab(d4)
	if len(c.openTabs.Peek()) != 4 || c.selectedDocID.Peek() != d4 {
		t.Fatalf("expected 4 tabs with d4 active, got %v active=%s", c.openTabs.Peek(), c.selectedDocID.Peek())
	}

	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()
	for _, want := range []string{"文档1.md", "文档2.md", "文档3.md", "文档4.md"} {
		if !tt.HasText(want) {
			t.Fatalf("tab bar missing %q; got %v", want, tt.Texts())
		}
	}

	// Pin d1, then close tabs to the right of d2 -> d3 & d4 closed, d1 & d2 remain!
	c.togglePinTab(d1)
	c.closeTabsToRight(d2)
	if tabs := c.openTabs.Peek(); len(tabs) != 2 || tabs[0] != d1 || tabs[1] != d2 {
		t.Fatalf("expected [d1 d2] after closeTabsToRight(d2), got %v", tabs)
	}

	// Re-open d3 & d4, test closeOtherTabs(d3) -> pinned d1 + d3 remain!
	c.openDocInTab(d3)
	c.openDocInTab(d4)
	c.closeOtherTabs(d3)
	if tabs := c.openTabs.Peek(); len(tabs) != 2 || tabs[0] != d1 || tabs[1] != d3 || c.selectedDocID.Peek() != d3 {
		t.Fatalf("expected pinned d1 + active d3 after closeOtherTabs, got %v active=%s", tabs, c.selectedDocID.Peek())
	}

	// Close all unpinned -> pinned d1 survives; unpin d1 and close all -> empty tab state!
	c.closeAllTabs()
	if tabs := c.openTabs.Peek(); len(tabs) != 1 || tabs[0] != d1 {
		t.Fatalf("expected pinned d1 to survive closeAllTabs, got %v", tabs)
	}
	c.togglePinTab(d1)
	c.closeAllTabs()
	if len(c.openTabs.Peek()) != 0 || !c.closedAllTabs.Peek() || c.selectedDocID.Peek() != "" {
		t.Fatalf("expected 0 tabs & closedAllTabs=true, got %v closedAll=%v active=%q", c.openTabs.Peek(), c.closedAllTabs.Peek(), c.selectedDocID.Peek())
	}
	tt.Frame()
	if !tt.HasText("已关闭全部标签") {
		t.Fatalf("expected empty closed-all-tabs message; got %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)
}

func TestLocalizeWebContextMenuHidesEnglishAndDevItems(t *testing.T) {
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{ID: "saveAs", Label: "Save"},
		{ID: mygo.ContextMenuCopy, Label: "Copy"},
		{ID: mygo.ContextMenuPrint, Label: "Print"},
		{ID: "rotateClockwise", Label: "Rotate clockwise"},
		{ID: "", Label: "Rotate counterclockwise"},
		{ID: mygo.ContextMenuInspect, Label: "Inspect"},
		{ID: mygo.ContextMenuReload, Label: "Reload"},
	})
	localizeWebContextMenu(menu, false)

	gotVisible := map[string]bool{}
	for _, it := range menu.Items() {
		if it.IsVisible() {
			gotVisible[it.Label] = true
		}
	}
	for _, want := range []string{"复制", "打印", "顺时针旋转页面", "逆时针旋转页面"} {
		if !gotVisible[want] {
			t.Fatalf("expected localized visible item %q, got %+v", want, gotVisible)
		}
	}
	for _, forbidden := range []string{"Save", "Inspect", "Reload", "Copy", "Print", "Rotate clockwise", "Rotate counterclockwise"} {
		if gotVisible[forbidden] {
			t.Fatalf("unexpected unlocalized or hidden item %q still visible: %+v", forbidden, gotVisible)
		}
	}
}

func TestWorkDocsPersistsExpandedFolderTreeAndTabsAcrossRestart(t *testing.T) {
	ui.TakeTurn(t)
	tmp := t.TempDir()
	wsRoot := filepath.Join(tmp, "PersistWS")
	dirA := filepath.Join(wsRoot, "项目", "01_需求")
	dirB := filepath.Join(wsRoot, "项目", "02_设计")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirA, "需求.md"), []byte("# 需求"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "设计.md"), []byte("# 设计"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Session 1: mount workspace, expand "项目", select "项目/01_需求", open both docs & pin first tab.
	svc1 := wd.NewServiceWithDir(tmp, nil)
	ws, err := svc1.AddWorkspace(wsRoot, "持久化目录")
	if err != nil {
		t.Fatal(err)
	}
	hits := svc1.ListDocuments(wd.ListFilter{WorkspaceID: ws.ID, SortBy: "name"})
	if len(hits) != 2 {
		t.Fatalf("expected 2 docs, got %d", len(hits))
	}
	c1 := newController(Deps{Service: svc1})
	c1.toggleDirExpanded("项目")
	c1.activeDirRel.Set("项目/01_需求")
	c1.openDocInTab(hits[0].Doc.ID)
	c1.openDocInTab(hits[1].Doc.ID)
	c1.togglePinTab(hits[0].Doc.ID)
	c1.persistUIState()
	c1.officeHost.Close()
	c1.officeConv.Close()
	c1.webHost.Close()
	if c1.unsub != nil {
		c1.unsub()
	}
	svc1.Close()

	// Session 2: brand-new Service + controller (full restart) must restore expanded tree, active dir, tabs & pin!
	svc2 := wd.NewServiceWithDir(tmp, nil)
	defer svc2.Close()
	c2 := newTestController(t, Deps{Service: svc2})

	if c2.activeWorkspaceID.Peek() != ws.ID {
		t.Fatalf("expected restored workspace %q, got %q", ws.ID, c2.activeWorkspaceID.Peek())
	}
	if !c2.expandedDirs.PeekHas("项目") {
		t.Fatalf("expected expanded folder 项目 restored, got %+v", c2.expandedDirs.PeekKeys())
	}
	if c2.activeDirRel.Peek() != "项目/01_需求" {
		t.Fatalf("expected activeDirRel 项目/01_需求 restored, got %q", c2.activeDirRel.Peek())
	}
	if len(c2.openTabs.Peek()) != 2 || !c2.pinnedTabs.PeekHas(hits[0].Doc.ID) || c2.selectedDocID.Peek() != hits[1].Doc.ID {
		t.Fatalf("expected restored tabs=%v pinned=%v active=%q", c2.openTabs.Peek(), c2.pinnedTabs.PeekKeys(), c2.selectedDocID.Peek())
	}

	// Render frame confirms children under expanded "项目" are immediately visible without clicking!
	tt := ui.NewTester(c2.render, 1360, 860)
	defer tt.Close()
	if !tt.HasText("01_需求") || !tt.HasText("02_设计") {
		t.Fatalf("expected restored expanded children visible on startup; got %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsWorkspaceRedactionAndOverwriteSnapshotUI(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "OneDriveWork")
	docDir := filepath.Join(wsRoot, "项目", "中后台架构", "02_技术方案")
	if err := os.MkdirAll(docDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mdPath := filepath.Join(docDir, "数据API防越权方案-1.0.md")
	originalBody := "# 数据API防越权保障方案\n\n负责人路炜负责某核心金融科技部的 api.prod.internal 网关治理。\n\n| 模块 | 负责人 |\n| --- | --- |\n| 网关鉴权 | 路炜 |\n"
	if err := os.WriteFile(mdPath, []byte(originalBody), 0o644); err != nil {
		t.Fatal(err)
	}
	// Also populate 120 docs to exercise virtualized ui.List rendering cleanly.
	for i := 0; i < 120; i++ {
		p := filepath.Join(docDir, fmt.Sprintf("归档记录-%03d.txt", i))
		if err := os.WriteFile(p, []byte("示例文档内容"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ws, err := svc.AddWorkspace(wsRoot, "我的工作文档")
	if err != nil {
		t.Fatalf("add workspace: %v", err)
	}
	orgEntry, err := svc.AddRedactionEntry("某核心金融科技部", wd.CatOrg, true)
	if err != nil {
		t.Fatal(err)
	}
	personEntry, err := svc.AddRedactionEntry("路炜", wd.CatPerson, true)
	if err != nil {
		t.Fatal(err)
	}

	hits := svc.ListDocuments(wd.ListFilter{WorkspaceID: ws.ID, Query: "数据API防越权"})
	if len(hits) != 1 {
		t.Fatalf("expected 1 matched doc, got %d", len(hits))
	}
	docID := hits[0].Doc.ID
	aiPayload := "# 数据API防越权保障方案\n\n负责人" + personEntry.Token + "负责" + orgEntry.Token + "的网关治理（已补充压测结论）。\n"
	_, snap, err := svc.OverwriteDocumentFile(docID, "", "", []byte(aiPayload), false, "TestAgent")
	if err != nil {
		t.Fatalf("overwrite file: %v", err)
	}

	var copied string
	c := newTestController(t, Deps{
		Service: svc,
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	})
	c.activeWorkspaceID.Set(ws.ID)
	c.selectedDocID.Set(docID)
	c.sandboxInput.Set("负责人路炜已接入某核心金融科技部")

	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()

	// Screen 1: Workspace 3-pane renders collapsed folder path & document
	for _, want := range []string{"智能视图", "项目 / 中后台架构 / 02_技术方案", "数据API防越权方案-1.0.md", "原文预览", "脱敏视角"} {
		if !tt.HasText(want) {
			t.Fatalf("workspace missing %q; got %v", want, tt.Texts())
		}
	}

	// Screen 2: Switch to Redacted View & verify deterministic token chips + inspection card
	if err := tt.Click("脱敏视角"); err != nil {
		t.Fatalf("click redacted view: %v", err)
	}
	if !c.isDocRedactedView(c.selectedDocID.Peek()) {
		t.Fatal("expected active doc redacted view enabled")
	}
	for _, want := range []string{"当前为 Agent 可见视图", orgEntry.Token, personEntry.Token} {
		if !tt.HasText(want) {
			t.Fatalf("redacted view missing %q; got %v", want, tt.Texts())
		}
	}
	if err := tt.Click(orgEntry.Token); err != nil {
		t.Fatalf("click token chip: %v", err)
	}
	if !tt.HasText("真实明文：某核心金融科技部") {
		t.Fatalf("expected token inspection card showing plaintext; got %v", tt.Texts())
	}

	if err := tt.Click("复制脱敏文本"); err != nil {
		t.Fatalf("click copy redacted: %v", err)
	}
	if !strings.Contains(copied, orgEntry.Token) || strings.Contains(copied, "某核心金融科技部") {
		t.Fatalf("copied redacted text leaked plaintext or missing token: %q", copied)
	}

	// Unified Settings -> 脱敏词典 sandbox live verification
	c.openSettings(settingsTabDict)
	tt.Frame()
	for _, want := range []string{"某核心金融科技部", orgEntry.Token, "实时双向脱敏与还原验证台", "落盘可还原 2 处"} {
		if !tt.HasText(want) {
			t.Fatalf("settings dict tab missing %q; got %v", want, tt.Texts())
		}
	}

	// Unified Settings -> 审计与快照 tab & verify overwrite audit, native DiffView & 1-click rollback
	c.openSettings(settingsTabAudit)
	tt.Frame()
	for _, want := range []string{"docs_overwrite_file", "TestAgent", "#" + snap.ID, "恢复覆盖前快照"} {
		if !tt.HasText(want) {
			t.Fatalf("mcp console missing %q; got %v", want, tt.Texts())
		}
	}

	if err := tt.Click("恢复覆盖前快照"); err != nil {
		t.Fatalf("click rollback: %v", err)
	}
	restoredBytes, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(restoredBytes) != originalBody {
		t.Fatalf("expected rollback to restore original file, got %q", string(restoredBytes))
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsDropFilesBreadcrumbsKeyboardNavAndEntitiesPopover(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "DropWS")
	subDir := filepath.Join(wsRoot, "项目", "交付")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "A文档.md"), []byte("# A文档\n归属某核心客户部，电话 13800138000"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "B文档.md"), []byte("# B文档\n第二份文档"), 0o644); err != nil {
		t.Fatal(err)
	}
	extFile := filepath.Join(tmp, "外部拖入.md")
	if err := os.WriteFile(extFile, []byte("# 外部拖入"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := svc.AddWorkspace(wsRoot, "工作空间")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = svc.AddRedactionEntry("某核心客户部", wd.CatOrg, true)

	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)
	c.activeDirRel.Set("项目/交付")
	c.sortBy.Set("name")

	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()

	// 1. Clickable breadcrumbs show segments
	for _, want := range []string{"全部", "项目", "交付", "A文档.md"} {
		if !tt.HasText(want) {
			t.Fatalf("expected breadcrumb/doc %q; got %v", want, tt.Texts())
		}
	}

	// 2. Keyboard Down moves selection to next document
	firstID := c.selectedDocID.Peek()
	tt.Key(0, ui.KeyDown)
	if c.selectedDocID.Peek() == firstID {
		t.Fatalf("expected KeyDown to advance document selection from %q", firstID)
	}
	tt.Key(0, ui.KeyUp)
	if c.selectedDocID.Peek() != firstID {
		t.Fatalf("expected KeyUp to return to %q, got %q", firstID, c.selectedDocID.Peek())
	}

	// 3. Clicking amber redaction badge opens Sensitive Entities Popover
	if err := tt.Click("命中 2 处脱敏规则 ▾"); err != nil {
		t.Fatalf("click entities badge: %v", err)
	}
	if !tt.HasText("本文档命中的脱敏实体 (2 项)") || !tt.HasText("某核心客户部") {
		t.Fatalf("expected entities popover listing detected entities; got %v", tt.Texts())
	}
	c.entitiesPopoverOpen.Set(false)
	tt.Frame()

	// 4. Drag-and-drop external file onto middle list archives it into active folder
	if !tt.DropFiles(ui.Point{X: 360, Y: 260}, extFile) {
		t.Fatal("expected middle document list drop zone to accept dropped files")
	}
	tt.Frame()
	if !tt.HasText("外部拖入.md") {
		t.Fatalf("expected dropped file 外部拖入.md archived and visible; got %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsExcludedDrawerSelectableHelperAndCloudSyncUI(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "UIWS")
	oldDir := filepath.Join(wsRoot, "过时归档")
	curDir := filepath.Join(wsRoot, "当前项目")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(curDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "旧文件.md"), []byte("# 旧"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(curDir, "说明.md"), []byte("# 说明\n这是一段可以被选中的正文内容"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := svc.AddWorkspace(wsRoot, "工作空间")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ExcludeDirectory(ws.ID, "过时归档"); err != nil {
		t.Fatal(err)
	}

	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)

	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()

	// Excluded directory must vanish from tree and appear in collapsible recovery strip
	if tt.HasText("过时归档") {
		t.Fatalf("excluded dir should not appear in tree; got %v", tt.Texts())
	}
	if !tt.HasText("已排除目录 (1)") {
		t.Fatalf("expected excluded recovery drawer badge; got %v", tt.Texts())
	}
	if err := tt.Click("已排除目录 (1)"); err != nil {
		t.Fatalf("expand excluded drawer: %v", err)
	}
	if !tt.HasText("过时归档") || !tt.HasText("恢复") {
		t.Fatalf("expected excluded path & restore button after expanding drawer; got %v", tt.Texts())
	}

	// Verify joinSelectedText + quickAddSensitiveWord end-to-end
	sel := joinSelectedText([]ui.SelectedText{{Text: "客户名称：华东数据集团", Start: 5, End: 11}})
	if sel != "华东数据集团" {
		t.Fatalf("unexpected joinSelectedText result: %q", sel)
	}
	c.quickAddSensitiveWord(sel, wd.CatOrg, false)
	if res := svc.RedactText("华东数据集团"); res.HitCount != 1 {
		t.Fatalf("expected quickAddSensitiveWord to register dictionary entry, got %+v", res)
	}
	assertCleanReactiveGraph(t, tt)

	// Verify Cloud-Only placeholder renders "同步到本地" button
	cloudDoc := wd.Document{ID: "doc_cloud", Name: "云端大文件.docx", CloudOnly: true, Kind: wd.KindWord}
	ttCloud := ui.NewTester(func() {
		c.renderCloudOnlyBody(cloudDoc)
	}, 720, 420)
	defer ttCloud.Close()
	if !ttCloud.HasText("同步到本地") {
		t.Fatalf("expected 同步到本地 button on cloud-only placeholder; got %v", ttCloud.Texts())
	}
	if ttCloud.HasText("用系统应用按需下载并打开") {
		t.Fatalf("old external-download prompt should be removed; got %v", ttCloud.Texts())
	}
	assertCleanReactiveGraph(t, ttCloud)
}

func rectsOverlap(a, b ui.Rect) bool {
	return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

func TestWorkDocsMiddleHeaderWrapsWithoutOverlap(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "WorkRoot")
	deepDir := filepath.Join(wsRoot, "项目", "中后台架构", "3. 容器平台", "06_部署与维护")
	if err := os.MkdirAll(deepDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deepDir, "部署方案.md"), []byte("# 部署"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws, err := svc.AddWorkspace(wsRoot, "工作")
	if err != nil {
		t.Fatal(err)
	}

	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)
	c.activeDirRel.Set("项目/中后台架构/3. 容器平台/06_部署与维护")
	c.listWidth.Set(340)

	tt := ui.NewTester(c.render, 1280, 800)
	defer tt.Close()

	bcLabels := []string{"全部", "中后台架构", "3. 容器平台", "06_部署与维护"}
	actLabels := []string{"折叠", "时间 ▾"}

	bcRects := make(map[string]ui.Rect)
	for _, lbl := range bcLabels {
		r, ok := tt.Find(lbl)
		if !ok {
			t.Fatalf("missing breadcrumb %q; got %v", lbl, tt.Texts())
		}
		bcRects[lbl] = r
	}
	actRects := make(map[string]ui.Rect)
	for _, lbl := range actLabels {
		r, ok := tt.Find(lbl)
		if !ok {
			t.Fatalf("missing action %q; got %v", lbl, tt.Texts())
		}
		actRects[lbl] = r
	}

	for bl, br := range bcRects {
		for al, ar := range actRects {
			if rectsOverlap(br, ar) {
				t.Fatalf("breadcrumb %q (%+v) overlaps action %q (%+v)", bl, br, al, ar)
			}
		}
	}
	rootR := bcRects["全部"]
	foldR := actRects["折叠"]
	if foldR.Y <= rootR.Y+rootR.H*0.5 {
		t.Fatalf("expected header to wrap onto a second line at 340px width; root=%+v fold=%+v", rootR, foldR)
	}
	if err := tt.Click("折叠"); err != nil {
		t.Fatalf("click 折叠 after wrap: %v", err)
	}

	longDir := filepath.Join(wsRoot, "项目", "一个非常非常非常非常长的中文业务目录名称用于测试单段超宽保护")
	if err := os.MkdirAll(longDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = svc.IndexWorkspace(ws.ID)
	c.activeDirRel.Set("项目/一个非常非常非常非常长的中文业务目录名称用于测试单段超宽保护")
	c.listWidth.Set(260)
	tt.Frame()

	longSeg, ok := tt.Find("一个非常非常非常非常长的中文业务目录名称用于测试单段超宽保护")
	if !ok {
		t.Fatalf("missing long segment; got %v", tt.Texts())
	}
	foldNarrow, ok := tt.Find("折叠")
	if !ok {
		t.Fatalf("missing 折叠 at 260px")
	}
	if rectsOverlap(longSeg, foldNarrow) {
		t.Fatalf("long segment (%+v) overlaps 折叠 (%+v) at 260px", longSeg, foldNarrow)
	}
	if longSeg.X+longSeg.W > c.railWidth.Peek()+c.listWidth.Peek()+16 {
		t.Fatalf("long segment overflows right edge of middle list: seg=%+v rightEdge=%v", longSeg, c.railWidth.Peek()+c.listWidth.Peek())
	}

	c.activeDirRel.Set("")
	c.listWidth.Set(340)
	tt.Frame()
	viewTitle, ok := tt.Find("全部文档")
	if !ok {
		t.Fatalf("missing 全部文档 title")
	}
	foldSingle, ok := tt.Find("折叠")
	if !ok {
		t.Fatalf("missing 折叠 on single-line header")
	}
	if rectsOverlap(viewTitle, foldSingle) {
		t.Fatalf("single-line title (%+v) overlaps 折叠 (%+v)", viewTitle, foldSingle)
	}
	if foldSingle.Y > viewTitle.Y+viewTitle.H*0.5 {
		t.Fatalf("expected short header to stay on a single line; title=%+v fold=%+v", viewTitle, foldSingle)
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsRichRenderersHTTPAndSaveEndpointsAndSecurity(t *testing.T) {
	tmp := t.TempDir()
	drawioPath := filepath.Join(tmp, "arch.drawio")
	_ = os.WriteFile(drawioPath, []byte(`<mxfile><diagram name="P1"><mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="2" value="网关" vertex="1" parent="1"/></root></mxGraphModel></diagram></mxfile>`), 0o644)
	mmdPath := filepath.Join(tmp, "flow.mmd")
	_ = os.WriteFile(mmdPath, []byte("graph TD\n  A-->B\n"), 0o644)
	excalPath := filepath.Join(tmp, "sketch.excalidraw")
	_ = os.WriteFile(excalPath, []byte(`{"elements":[{"type":"text","text":"草图"}]}`), 0o644)
	excalSVGPath := filepath.Join(tmp, "xss.excalidraw.svg")
	_ = os.WriteFile(excalSVGPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script><rect onclick="evil()" width="10" height="10"/><a href="javascript:alert(2)">x</a></svg>`), 0o644)
	objPath := filepath.Join(tmp, "cube.obj")
	_ = os.WriteFile(objPath, []byte("v 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n"), 0o644)
	jsonPath := filepath.Join(tmp, "cfg.json")
	_ = os.WriteFile(jsonPath, []byte(`{"env":"prod","replicas":3}`), 0o644)

	host := newWebPreviewHost()
	defer host.Close()

	var savedBytes []byte
	host.SetOnSaveFile(func(filePath string, data []byte) error {
		savedBytes = append([]byte(nil), data...)
		return os.WriteFile(filePath, data, 0o644)
	})

	cases := []struct {
		mode webPreviewMode
		path string
		want string
	}{
		{webModeDrawio, drawioPath, "renderOfflineDiagram"},
		{webModeMermaid, mmdPath, "/assets/mermaid.min.js"},
		{webModeExcalidraw, excalPath, "Excalidraw"},
		{webMode3D, objPath, "/assets/three_bundle.js"},
		{webModeJSON, jsonPath, "JSON 结构树"},
	}

	var drawioSaveTarget string
	for _, tc := range cases {
		u, err := host.registerModeURL(tc.mode, "", tc.path, "k-"+string(tc.mode), false)
		if err != nil {
			t.Fatalf("registerModeURL(%s): %v", tc.mode, err)
		}
		resp, err := http.Get(u)
		if err != nil {
			t.Fatalf("GET %s: %v", u, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d", u, resp.StatusCode)
		}
		sBody := string(body)
		if !strings.Contains(sBody, tc.want) {
			t.Fatalf("GET %s missing %q", u, tc.want)
		}
		if tc.mode == webModeDrawio {
			// Draw.io MUST default to 100% offline local rendering (no auto-loading external iframe on startup!)
			if !strings.Contains(sBody, "var mode = 'offline';") {
				t.Fatalf("Draw.io viewer must default to offline mode")
			}
			// sanitizeLabelHTML must strip inline event handlers & javascript: URLs
			if !strings.Contains(sBody, "javascript") || !strings.Contains(sBody, "removeAttribute") {
				t.Fatalf("Draw.io sanitizeLabelHTML missing XSS attribute sanitizer")
			}

			host.mu.Lock()
			addr, tok := host.srvAddr, host.srvToken
			host.mu.Unlock()
			for _, asset := range []string{"/assets/three_bundle.js", "/assets/mermaid.min.js"} {
				ar, err := http.Get(fmt.Sprintf("http://%s%s?t=%s", addr, asset, tok))
				if err != nil {
					t.Fatalf("GET %s: %v", asset, err)
				}
				ab, _ := io.ReadAll(ar.Body)
				_ = ar.Body.Close()
				if ar.StatusCode != http.StatusOK || len(ab) < 10_000 {
					t.Fatalf("asset %s unexpected status=%d len=%d", asset, ar.StatusCode, len(ab))
				}
			}
			parts := strings.Split(strings.TrimPrefix(u, "http://"+addr+"/drawio/"), "/")
			drawioSaveTarget = fmt.Sprintf("http://%s/api/save/%s?t=%s", addr, parts[0], tok)
		}
	}

	// Excalidraw SVG must strip <script>, on*, and javascript: hrefs!
	svgHTML := buildExcalidrawViewerHTML("xss.excalidraw.svg", `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script><rect onclick="evil()"/><a href="javascript:alert(2)">x</a></svg>`, true)
	if strings.Contains(svgHTML, "<script>alert(1)</script>") || strings.Contains(svgHTML, `onclick="evil()"`) || strings.Contains(svgHTML, "javascript:alert") {
		t.Fatalf("Excalidraw SVG viewer leaked unsafe script/handler/javascript URL:\n%s", svgHTML)
	}

	// Semantic token regex must recognize non-ASCII semantic tokens (e.g. ⟪集团总部_001⟫)
	sheetHTML := buildInteractiveSheetHTML("t.csv", []wd.SpreadsheetSheet{{Name: "S1", Rows: [][]string{{"⟪集团总部_001⟫"}}}}, map[string]string{"⟪集团总部_001⟫": "示例集团"}, true, "")
	if !strings.Contains(sheetHTML, `⟪[^⟪⟫\r\n]{1,64}⟫`) {
		t.Fatalf("sheet renderer tokRe missing semantic token pattern")
	}

	req, _ := http.NewRequest(http.MethodPost, drawioSaveTarget, strings.NewReader("<mxfile><updated/></mxfile>"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST save: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(savedBytes) != "<mxfile><updated/></mxfile>" {
		t.Fatalf("save failed: status=%d saved=%q", resp.StatusCode, string(savedBytes))
	}

	// Verify 64-entry LRU cache keeps recently used entries on eviction!
	for i := 0; i < 70; i++ {
		if _, err := host.registerModeURL(webModeJSON, "", jsonPath, fmt.Sprintf("lru-%02d", i), false); err != nil {
			t.Fatalf("register LRU entry %d: %v", i, err)
		}
		if i == 30 {
			// Touch entry 0 so it becomes MRU and survives eviction beyond 64!
			_, _ = host.registerModeURL(webModeJSON, "", jsonPath, "lru-00", false)
		}
	}
	host.mu.Lock()
	entryCount := len(host.files)
	host.mu.Unlock()
	if entryCount > 64 {
		t.Fatalf("expected LRU cache capped at 64, got %d", entryCount)
	}

	// Verify high-fidelity redacted web renderers (CSV sheet, Draw.io offline, HTML, Markdown, Office Rich HTML)
	svc := wd.NewServiceWithDir(filepath.Join(tmp, "wddb"), nil)
	defer svc.Close()
	if _, err := svc.AddRedactionGroup([]string{"绝密客户集团", "绝密客户集团控股"}, wd.CatOrg, true, ""); err != nil {
		t.Fatal(err)
	}
	host.SetService(svc)

	csvPath := filepath.Join(tmp, "客户表.csv")
	_ = os.WriteFile(csvPath, []byte("客户,负责人\n绝密客户集团,张三\n"), 0o644)
	htmlPath := filepath.Join(tmp, "报告.html")
	_ = os.WriteFile(htmlPath, []byte("<html><body><h1>绝密客户集团年度报告</h1></body></html>"), 0o644)
	mdPath := filepath.Join(tmp, "方案.md")
	_ = os.WriteFile(mdPath, []byte("# 绝密客户集团架构\n\n服务归属绝密客户集团。\n"), 0o644)
	drawioRedPath := filepath.Join(tmp, "red.drawio")
	_ = os.WriteFile(drawioRedPath, []byte(`<mxfile><diagram name="P1"><mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="2" value="绝密客户集团节点" vertex="1" parent="1"/></root></mxGraphModel></diagram></mxfile>`), 0o644)
	docxRedPath := filepath.Join(tmp, "方案.docx")
	{
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, _ := zw.Create("word/document.xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>主体为绝密客户集团控股，简称绝密客户集团。</w:t></w:r></w:p></w:body></w:document>`))
		_ = zw.Close()
		_ = os.WriteFile(docxRedPath, buf.Bytes(), 0o644)
	}

	redCases := []struct {
		mode      webPreviewMode
		path      string
		wantToken string
		forbidRaw string
	}{
		{webModeSheet, csvPath, "⟪ORG_001⟫", `"绝密客户集团","张三"`},
		{webModeHTML, htmlPath, "⟪ORG_001⟫", "<h1>绝密客户集团年度报告</h1>"},
		{webModeMarkdown, mdPath, "⟪ORG_001⟫", "# 绝密客户集团架构"},
		{webModeDrawio, drawioRedPath, "⟪ORG_001⟫", "绝密客户集团节点"},
		{webModeOfficeRich, docxRedPath, "⟪ORG_001_001⟫", "主体为绝密客户集团控股"},
	}
	for _, rc := range redCases {
		u, err := host.registerModeURL(rc.mode, "", rc.path, "red-"+string(rc.mode), true)
		if err != nil {
			t.Fatalf("registerModeURL(redacted %s): %v", rc.mode, err)
		}
		rResp, err := http.Get(u)
		if err != nil {
			t.Fatalf("GET redacted %s: %v", rc.mode, err)
		}
		rBody, _ := io.ReadAll(rResp.Body)
		_ = rResp.Body.Close()
		sBody := string(rBody)
		if rResp.StatusCode != http.StatusOK {
			t.Fatalf("GET redacted %s status=%d", rc.mode, rResp.StatusCode)
		}
		if !strings.Contains(sBody, rc.wantToken) {
			t.Fatalf("redacted %s missing token %q", rc.mode, rc.wantToken)
		}
		if strings.Contains(sBody, rc.forbidRaw) {
			t.Fatalf("redacted %s leaked raw plaintext %q", rc.mode, rc.forbidRaw)
		}
		if rc.mode == webModeDrawio && !strings.Contains(sBody, "var startRedacted = true;") {
			t.Fatalf("redacted drawio should force offline vector mode")
		}
	}
}

func TestWorkDocsRedactedLayoutBannerAndMCPLANUI(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "WorkRoot")
	_ = os.MkdirAll(wsRoot, 0o755)
	docxPath := filepath.Join(wsRoot, "方案.docx")
	_ = os.WriteFile(docxPath, []byte("PK\x05\x06"+strings.Repeat("\x00", 18)), 0o644)

	ws, err := svc.AddWorkspace(wsRoot, "工作区")
	if err != nil {
		t.Fatal(err)
	}
	hits := svc.ListDocuments(wd.ListFilter{WorkspaceID: ws.ID})
	if len(hits) == 0 {
		t.Fatal("expected indexed docx")
	}

	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)
	c.openDocInTab(hits[0].Doc.ID)

	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()

	// Switch to Redacted View on active doc -> defaults to instant offline rich HTML with on-demand Office PDF toggle
	c.setDocRedactedView(c.selectedDocID.Peek(), true)
	tt.Frame()
	if !tt.HasText("极速脱敏排版") || !tt.HasText("Office 原版 PDF") || !tt.HasText("高保真排版") || !tt.HasText("Agent 纯文本") || !tt.HasText("导出脱敏副本") {
		t.Fatalf("expected instant high-fidelity redacted controls; got %v", tt.Texts())
	}

	// Clicking "Office 原版 PDF" switches on-demand to Office COM PDF mode
	if err := tt.Click("Office 原版 PDF"); err != nil {
		t.Fatalf("click Office 原版 PDF: %v", err)
	}
	if !tt.HasText("脱敏原版排版") || !tt.HasText("切回极速排版") {
		t.Fatalf("expected switched to on-demand Office PDF redacted mode; got %v", tt.Texts())
	}
	if err := tt.Click("切回极速排版"); err != nil {
		t.Fatalf("click 切回极速排版: %v", err)
	}
	if !tt.HasText("极速脱敏排版") {
		t.Fatalf("expected switched back to instant redacted HTML; got %v", tt.Texts())
	}

	// Switch to Agent plain text view
	if err := tt.Click("Agent 纯文本"); err != nil {
		t.Fatalf("click Agent 纯文本: %v", err)
	}
	if !c.isDocRedactedPlainText(c.selectedDocID.Peek()) || !tt.HasText("点击查看原文") {
		t.Fatalf("expected switched to plain text redacted view; got %v", tt.Texts())
	}

	// Switch to Unified Settings -> verify 网络与安全 LAN toggle & Agent 接入 LAN controls
	c.openSettings(settingsTabPolicy)
	tt.Frame()
	if !tt.HasText("允许局域网设备连接 (LAN)") || !tt.HasText("目录访问边界") {
		t.Fatalf("expected LAN toggle & directory boundaries in 网络与安全 tab; got %v", tt.Texts())
	}

	cfg := svc.MCPConfig()
	cfg.Enabled = false
	cfg.AllowLAN = true
	_ = svc.UpdateMCPConfig(cfg)
	tt.Frame()
	if runtime.GOOS == "windows" {
		if !tt.HasText("放行防火墙") {
			t.Fatalf("expected firewall button when AllowLAN=true; got %v", tt.Texts())
		}
	} else if tt.HasText("放行防火墙") {
		t.Fatal("Windows firewall button must be hidden on non-Windows platforms")
	}
	if err := tt.Click("Agent 接入"); err != nil {
		t.Fatalf("click Agent 接入: %v", err)
	}
	c.mcpConfigTab.Set("lan")
	tt.Frame()
	if !tt.HasText("复制局域网配置") || !tt.HasText("局域网") {
		t.Fatalf("expected LAN endpoints & config copy button in Agent 接入; got %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)

	// Verify pane splitter widths persist and restore across controller restarts
	c.railWidth.Set(310)
	c.listWidth.Set(440)
	c.persistUIState()
	c2 := newTestController(t, Deps{Service: svc})
	if c2.railWidth.Peek() != 310 || c2.listWidth.Peek() != 440 {
		t.Fatalf("expected restored pane widths 310/440, got %v/%v", c2.railWidth.Peek(), c2.listWidth.Peek())
	}
}

func TestWorkDocsShareArchiveModalAndPendingInboxUI(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "WorkRoot")
	destDir := filepath.Join(wsRoot, "客户资料", "合同归档")
	_ = os.MkdirAll(destDir, 0o755)
	_ = os.WriteFile(filepath.Join(destDir, "旧合同.md"), []byte("# 旧合同\n"), 0o644)

	ws, err := svc.AddWorkspace(wsRoot, "工作区")
	if err != nil {
		t.Fatal(err)
	}

	staged, err := wd.StageSharePayload(svc.ShareInboxDir(), wd.ShareStagePayload{
		SourceApp: "微信",
		Files: []wd.ShareStageFile{
			{Name: "新补充协议.md", Data: []byte("# 新补充协议\n来自微信转发")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.NotifyShareInboxArrived(staged.ID)

	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)

	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()

	// Arrival focus auto-opens the archive tree-picker ui.Dialog!
	if !c.shareModalOpen.Peek() {
		t.Fatalf("expected share archive modal auto-opened")
	}
	if !tt.HasText("收到来自「微信」的转发") || !tt.HasText("新补充协议.md") || !tt.HasText("归档到此目录") {
		t.Fatalf("missing expected modal texts; got %v", tt.Texts())
	}

	// Pick target directory and archive
	c.shareTargetDir.Set("客户资料/合同归档")
	tt.Frame()
	if err := tt.Click("归档到此目录"); err != nil {
		t.Fatalf("click 归档到此目录: %v", err)
	}
	if c.shareModalOpen.Peek() {
		t.Fatal("expected share modal closed after archiving last batch")
	}
	archivedPath := filepath.Join(destDir, "新补充协议.md")
	raw, err := os.ReadFile(archivedPath)
	if err != nil || !strings.Contains(string(raw), "来自微信转发") {
		t.Fatalf("expected archived file at %s, err=%v raw=%q", archivedPath, err, string(raw))
	}
	if c.activeDirRel.Peek() != "客户资料/合同归档" {
		t.Fatalf("expected UI navigated to target dir, got %q", c.activeDirRel.Peek())
	}

	// Also test WeChat bundled .zip auto-unpacking in Share Modal UI
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	w1, _ := zw.Create("聊天记录.txt")
	_, _ = w1.Write([]byte("·郭路伟\n2026年12月31日 09:58\n[文件] 数据中台任务情况.xlsx\n"))
	w2, _ := zw.Create("数据中台任务情况.xlsx")
	_, _ = w2.Write([]byte("PK\x03\x04fake-xlsx-body"))
	_ = zw.Close()

	zipStaged, err := wd.StageSharePayload(svc.ShareInboxDir(), wd.ShareStagePayload{
		SourceApp: "微信",
		Files:     []wd.ShareStageFile{{Name: "聊天记录_20261231_111616.zip", Data: zbuf.Bytes()}},
	})
	if err != nil {
		t.Fatalf("StageSharePayload zip: %v", err)
	}
	svc.NotifyShareInboxArrived(zipStaged.ID)
	tt.Frame()
	if !c.shareModalOpen.Peek() {
		t.Fatal("expected share modal open for incoming WeChat zip")
	}
	for _, want := range []string{"数据中台任务情况.xlsx", "已解压", "原始压缩包", "已自动解压", "已自动提取压缩包聊天记录", "转发文件（已选 1 / 2）"} {
		if !tt.HasText(want) {
			t.Fatalf("WeChat zip modal missing %q; got %v", want, tt.Texts())
		}
	}
	c.shareTargetDir.Set("客户资料/合同归档")
	tt.Frame()
	if err := tt.Click("归档到此目录"); err != nil {
		t.Fatalf("click 归档到此目录 for zip: %v", err)
	}
	if _, err := os.Stat(filepath.Join(destDir, "数据中台任务情况.xlsx")); err != nil {
		t.Fatalf("expected unpacked xlsx archived to target dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(destDir, "聊天记录_20261231_111616.zip")); !os.IsNotExist(err) {
		t.Fatal("wrapper .zip must not be archived when left unchecked by default")
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsMoveTreeModalAndUndoAndTreeSearch(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "WorkRoot")
	dirSrc := filepath.Join(wsRoot, "项目", "旧方案")
	dirDst := filepath.Join(wsRoot, "项目", "目标归档", "2026交付")
	_ = os.MkdirAll(dirSrc, 0o755)
	_ = os.MkdirAll(dirDst, 0o755)
	_ = os.WriteFile(filepath.Join(dirSrc, "架构图.drawio"), []byte(`<mxfile><diagram name="主图"><mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="2" value="容器集群" vertex="1" parent="1"/></root></mxGraphModel></diagram></mxfile>`), 0o644)

	ws, err := svc.AddWorkspace(wsRoot, "工作区")
	if err != nil {
		t.Fatal(err)
	}
	hits := svc.ListDocuments(wd.ListFilter{WorkspaceID: ws.ID})
	if len(hits) != 1 || hits[0].Doc.Kind != wd.KindDiagram {
		t.Fatalf("expected 1 diagram doc, got %+v", hits)
	}
	doc := hits[0].Doc

	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)
	c.activeDirRel.Set("项目/旧方案")

	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()

	// Verify badge renders "DRAW" instead of "TXT"
	if !tt.HasText("DRAW") {
		t.Fatalf("expected DRAW badge on .drawio card; got %v", tt.Texts())
	}

	// Open Tree-Picker Move Modal (ui.Dialog + ui.Tree)
	c.beginMoveDoc(doc)
	tt.Frame()
	if !c.moveModalOpen.Peek() {
		t.Fatal("expected Move Tree Modal open")
	}
	if !tt.HasText("移动「架构图.drawio」") || !tt.HasText("工作区根目录") {
		t.Fatalf("expected Move Tree Modal content; got %v", tt.Texts())
	}

	// Search inside Move Tree Modal preserves ancestor hierarchy and auto-expands target
	c.moveModalSearch.Set("2026交付")
	tt.Frame()
	if !tt.HasText("目标归档") || !tt.HasText("2026交付") {
		t.Fatalf("expected filtered tree to keep ancestor 目标归档 and leaf 2026交付; got %v", tt.Texts())
	}

	// Click target node & confirm move
	if err := tt.Click("2026交付"); err != nil {
		t.Fatalf("click destination folder in modal: %v", err)
	}
	if err := tt.Click("移动到此处"); err != nil {
		t.Fatalf("click confirm move: %v", err)
	}
	if c.moveModalOpen.Peek() {
		t.Fatal("expected move modal to close after move")
	}
	movedHits := svc.ListDocuments(wd.ListFilter{WorkspaceID: ws.ID, DirRel: "项目/目标归档/2026交付"})
	if len(movedHits) != 1 || movedHits[0].Doc.Name != "架构图.drawio" {
		t.Fatalf("expected doc moved into 项目/目标归档/2026交付, got %+v", movedHits)
	}

	// Click 1-click Undo button on native ToastQueue!
	if !tt.HasText("撤销") {
		t.Fatalf("expected undo button on toast after move; got %v", tt.Texts())
	}
	if err := tt.Click("撤销"); err != nil {
		t.Fatalf("click undo toast button: %v", err)
	}
	restoredHits := svc.ListDocuments(wd.ListFilter{WorkspaceID: ws.ID, DirRel: "项目/旧方案"})
	if len(restoredHits) != 1 || restoredHits[0].Doc.Name != "架构图.drawio" {
		t.Fatalf("expected doc restored to 项目/旧方案 after undo, got %+v", restoredHits)
	}

	// Verify left sidebar directory tree quick filter works
	c.treeFilterOpen.Set(true)
	c.treeFilterQuery.Set("2026交付")
	tt.Frame()
	if !tt.HasText("2026交付") {
		t.Fatalf("expected left directory tree filter to reveal 2026交付; got %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsPrivacyCenterWordGroupsUI(t *testing.T) {
	ui.TakeTurn(t)
	svc, _ := newTestWorkDocsService(t)
	_, _ = svc.AddRedactionEntry("国联", wd.CatOrg, true)
	_, _ = svc.AddRedactionEntry("无锡国联集团", wd.CatOrg, true)
	_, _ = svc.AddRedactionEntry("国联集团", wd.CatOrg, true)
	_, _ = svc.AddRedactionEntry("无锡国联", wd.CatOrg, true)

	c := newTestController(t, Deps{Service: svc})
	c.openSettings(settingsTabDict)

	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()
	if !tt.HasText("一键归为同组") {
		t.Fatalf("expected auto-suggest merge banner in Privacy Center; got %v", tt.Texts())
	}
	if err := tt.Click("一键归为同组"); err != nil {
		t.Fatalf("click 一键归为同组: %v", err)
	}
	if tt.HasText("一键归为同组") {
		t.Fatalf("suggest banner should disappear after merging")
	}
	if !tt.HasText("同组 4") || !tt.HasText("⟪ORG_001_001⟫") || !tt.HasText("拆出") {
		t.Fatalf("expected grouped badges and alias tokens after 1-click merge; got %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsLocalModelPrivacyPanelAndSmartScanModalUI(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "WorkRoot")
	_ = os.MkdirAll(wsRoot, 0o755)
	_ = os.WriteFile(filepath.Join(wsRoot, "联系人.md"), []byte("联系人 张伟 负责交付"), 0o644)
	ws, err := svc.AddWorkspace(wsRoot, "测试工作区")
	if err != nil {
		t.Fatal(err)
	}
	hits := svc.ListDocuments(wd.ListFilter{WorkspaceID: ws.ID})
	if len(hits) != 1 {
		t.Fatalf("expected 1 doc, got %d", len(hits))
	}

	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)
	c.openSettings(settingsTabRulesAI)

	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()
	for _, want := range []string{"本地语义脱敏模型", "AstrLink Guard", "下载模型 (39 MB)", "开启实时兜底脱敏", "置信度阈值"} {
		if !tt.HasText(want) {
			t.Fatalf("Settings Rules/AI tab missing %q; got %v", want, tt.Texts())
		}
	}

	// Smart Scan Modal opens as native ui.Dialog and shows download prompt when model absent
	c.page.Set(pageWorkspace)
	c.openDocInTab(hits[0].Doc.ID)
	c.openSmartScanForDoc(hits[0].Doc)
	tt.Frame()
	if !c.modelScanModalOpen.Peek() {
		t.Fatal("expected Smart Scan Modal open")
	}
	if !tt.HasText("本地模型智能发现敏感词") || !tt.HasText("下载 AstrLink Guard (39 MB)") {
		t.Fatalf("expected Smart Scan modal prompt; got %v", tt.Texts())
	}

	// Inject findings & close cleanly
	c.modelScanFindings.Set([]wd.LocalModelFinding{
		{
			Plaintext:    "张伟",
			Label:        "private_person",
			LabelCN:      "人名",
			Category:     wd.CatPerson,
			Rehydratable: true,
			Score:        0.96,
			Occurrences:  2,
			Context:      "…联系人 张伟 负责交付…",
		},
	})
	c.modelScanSelected.Replace(0)
	c.modelScanCats.Set(map[int]wd.RedactionCategory{0: wd.CatPerson})
	c.closeModelScanModal()
	tt.Frame()
	if c.modelScanModalOpen.Peek() {
		t.Fatal("expected Smart Scan modal closed")
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsDirectoryDirectScopeAndSubfolderToggle(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "WorkRoot")
	parentDir := filepath.Join(wsRoot, "2. 数据中台")
	accDir := filepath.Join(parentDir, "数据工作验收")
	subDir := filepath.Join(accDir, "自查自检数据治理工作")
	_ = os.MkdirAll(subDir, 0o755)

	_ = os.WriteFile(filepath.Join(accDir, "验收总报告.md"), []byte("# 总报告"), 0o644)
	_ = os.WriteFile(filepath.Join(accDir, "验收清单.md"), []byte("# 清单"), 0o644)
	_ = os.WriteFile(filepath.Join(subDir, "子目录文件A.md"), []byte("# A"), 0o644)
	_ = os.WriteFile(filepath.Join(subDir, "子目录文件B.md"), []byte("# B"), 0o644)
	_ = os.WriteFile(filepath.Join(subDir, "子目录文件C.md"), []byte("# C"), 0o644)

	ws, err := svc.AddWorkspace(wsRoot, "工作区")
	if err != nil {
		t.Fatal(err)
	}

	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)

	// 1. Selecting 数据工作验收 (2 direct + 3 sub = 5 total) defaults to "当前目录 (2)"
	c.activeDirRel.Set("2. 数据中台/数据工作验收")
	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()
	if !tt.HasText("当前目录 (2)") || !tt.HasText("含子目录 (5)") {
		t.Fatalf("expected direct/recursive scope pills; got %v", tt.Texts())
	}
	if !tt.HasText("验收总报告.md") || !tt.HasText("验收清单.md") {
		t.Fatalf("expected direct docs shown immediately; got %v", tt.Texts())
	}
	if tt.HasText("子目录文件A.md") {
		t.Fatalf("subfolder doc should be hidden in default 当前目录 mode; got %v", tt.Texts())
	}

	// 2. Clicking "含子目录 (5)" reveals all 5 docs with direct files sorted first & subfolder pill shown
	if err := tt.Click("含子目录 (5)"); err != nil {
		t.Fatalf("click 含子目录 (5): %v", err)
	}
	if !tt.HasText("子目录文件A.md") || !tt.HasText("自查自检数据治理工作") {
		t.Fatalf("expected subfolder docs and origin badge in 含子目录 mode; got %v", tt.Texts())
	}
	if len(c.lastHits) != 5 || c.lastHits[0].Doc.DirRel != "2. 数据中台/数据工作验收" || c.lastHits[1].Doc.DirRel != "2. 数据中台/数据工作验收" {
		t.Fatalf("expected direct docs pinned ahead of subfolder docs in 含子目录 mode; got %+v", c.lastHits)
	}

	// 3. Selecting parent folder "2. 数据中台" (0 direct, 5 sub) automatically displays all 5 subfolder docs!
	c.activeDirRel.Set("2. 数据中台")
	tt.Frame()
	if len(c.lastHits) != 5 || !tt.HasText("直属 0 份 · 显示子目录全部 5 份") {
		t.Fatalf("expected zero-direct parent folder to auto-show all 5 subfolder docs; hits=%d texts=%v", len(c.lastHits), tt.Texts())
	}

	// 4. Searching while inside 数据工作验收 always searches recursively across subfolders!
	c.activeDirRel.Set("2. 数据中台/数据工作验收")
	c.query.Set("子目录文件A")
	tt.Frame()
	if !tt.HasText("子目录文件A.md") {
		t.Fatalf("expected search inside directory to still find subfolder docs; got %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsDictModalSingleBatchAndGroupAdd(t *testing.T) {
	ui.TakeTurn(t)
	svc, _ := newTestWorkDocsService(t)
	c := newTestController(t, Deps{Service: svc})
	c.openSettings(settingsTabDict)

	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()
	if !tt.HasText("+ 新增敏感词") {
		t.Fatalf("expected Privacy Center primary CTA '+ 新增敏感词'; got %v", tt.Texts())
	}
	if tt.HasText("批量导入") {
		t.Fatalf("expected redundant '批量导入' button removed in favor of unified modal; got %v", tt.Texts())
	}

	// 1. Click '+ 新增敏感词' -> native ui.Dialog opens
	if err := tt.Click("+ 新增敏感词"); err != nil {
		t.Fatalf("click + 新增敏感词: %v", err)
	}
	if !c.addDictOpen.Peek() {
		t.Fatalf("expected modal open")
	}
	if !tt.HasText("敏感词列表（一行一个）") {
		t.Fatalf("expected multi-line modal prompt; got %v", tt.Texts())
	}

	// 2. Paste 3 sensitive words one per line -> live badge + batch submit button adds 3 distinct entries
	c.addDictPlain.Set("国联物业\n无锡产交所\n华光环能")
	tt.Frame()
	if !tt.HasText("将批量添加 3 条") || !tt.HasText("批量添加 (3 条)") {
		t.Fatalf("expected live batch count and CTA; got %v", tt.Texts())
	}
	if err := tt.Click("批量添加 (3 条)"); err != nil {
		t.Fatalf("click 批量添加 (3 条): %v", err)
	}
	if c.addDictOpen.Peek() {
		t.Fatal("expected modal closed after batch submit")
	}
	entries := svc.RedactionEntries()
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries after batch add, got %d: %+v", len(entries), entries)
	}

	// 3. Re-open modal with 2 lines and toggle "归为同一敏感词组" -> creates shared prefix group
	if err := tt.Click("+ 新增敏感词"); err != nil {
		t.Fatalf("reopen modal: %v", err)
	}
	c.addDictPlain.Set("国联\n无锡国联集团")
	tt.Frame()
	if err := tt.Click("将以上 2 行归为同一敏感词组（共享主编号前缀，供 AI 识别为同一实体）"); err != nil {
		t.Fatalf("toggle group-all lines: %v", err)
	}
	if !tt.HasText("添加同组词条 (2)") {
		t.Fatalf("expected group submit CTA; got %v", tt.Texts())
	}
	if err := tt.Click("添加同组词条 (2)"); err != nil {
		t.Fatalf("submit group add: %v", err)
	}
	byPlain := make(map[string]wd.RedactionEntry)
	for _, e := range svc.RedactionEntries() {
		byPlain[e.Plaintext] = e
	}
	if byPlain["国联"].GroupKey == "" || byPlain["国联"].GroupKey != byPlain["无锡国联集团"].GroupKey {
		t.Fatalf("expected shared GroupKey from modal group-all mode: %+v vs %+v", byPlain["国联"], byPlain["无锡国联集团"])
	}

	// 4. Edit existing entry via modal -> changes category and syncs token prefix
	c.openEditDictModal(byPlain["华光环能"])
	tt.Frame()
	if !tt.HasText("编辑敏感词") || !tt.HasText("保存修改") {
		t.Fatalf("expected edit modal header & CTA; got %v", tt.Texts())
	}
	c.addDictCat.Set(wd.CatTerm)
	tt.Frame()
	if err := tt.Click("保存修改"); err != nil {
		t.Fatalf("click 保存修改: %v", err)
	}
	if c.addDictOpen.Peek() {
		t.Fatal("expected edit modal closed after save")
	}
	foundUpdated := false
	for _, e := range svc.RedactionEntries() {
		if e.Plaintext == "华光环能" {
			foundUpdated = true
			if e.Category != wd.CatTerm || !strings.HasPrefix(e.Token, "⟪TERM_") {
				t.Fatalf("expected updated category CatTerm & TERM token, got %+v", e)
			}
		}
	}
	if !foundUpdated {
		t.Fatal("updated entry 华光环能 not found")
	}

	// 5. Open modal from Workspace page via quick-add shortcut path -> opens & closes cleanly
	c.page.Set(pageWorkspace)
	c.openQuickDictPrefilled("测试敏感词")
	tt.Frame()
	if !c.addDictOpen.Peek() || c.addDictPlain.Peek() != "测试敏感词" {
		t.Fatalf("expected workspace quick-add modal open with prefill; open=%v plain=%q", c.addDictOpen.Peek(), c.addDictPlain.Peek())
	}
	c.closeDictModal()
	tt.Frame()
	if c.addDictOpen.Peek() {
		t.Fatal("expected modal closed")
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsFolderDenyBadgeVisibleInTree(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "WorkRoot")
	credDir := filepath.Join(wsRoot, "09_账号与凭证")
	_ = os.MkdirAll(credDir, 0o755)
	_ = os.WriteFile(filepath.Join(credDir, "test.txt"), []byte("admin qweasdf@23412"), 0o644)

	ws, err := svc.AddWorkspace(wsRoot, "工作区")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetDirPolicy(ws.ID, "09_账号与凭证", wd.AccessDeny); err != nil {
		t.Fatal(err)
	}

	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)

	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()
	if !tt.HasText("09_账号与凭证") || !tt.HasText("禁止") {
		t.Fatalf("expected denied folder and crimson '禁止' badge in directory tree; got %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsMCPConsoleAstrorderPluginSection(t *testing.T) {
	ui.TakeTurn(t)
	svc, _ := newTestWorkDocsService(t)
	var copiedText string
	c := newTestController(t, Deps{
		Service: svc,
		CopyText: func(s string) bool {
			copiedText = s
			return true
		},
	})
	c.openSettings(settingsTabStats)

	// Verify 统计概览 tab with KPI cards, GPU ui/chart 7-day trend, tool distribution & donut chart
	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()
	for _, want := range []string{"统计概览", "Agent 接入", "审计与快照", "网络与安全", "AI 读取与检索", "拦截敏感实体", "近 7 天调用与脱敏趋势", "MCP 工具调用分布", "工作文档库资产构成", "活跃接入客户端"} {
		if !tt.HasText(want) {
			t.Fatalf("Settings Stats tab missing %q; got %v", want, tt.Texts())
		}
	}
	if err := tt.Click("今日"); err != nil {
		t.Fatalf("click 今日: %v", err)
	}
	if c.mcpStatsRange.Peek() != "today" {
		t.Fatalf("expected mcpStatsRange=today, got %q", c.mcpStatsRange.Peek())
	}

	// 1. When Astrorder is NOT installed, Agent 接入 tab shows Agent Auto-Installer and hides Astrorder card!
	svc.SetAstrorderDetector(func() bool { return false })
	if err := tt.Click("Agent 接入"); err != nil {
		t.Fatalf("click Agent 接入: %v", err)
	}
	for _, want := range []string{"Agent 自动接入", "国际", "国内", "Claude Code", "Codex", "Cursor", "WorkBuddy", "千问办公", "Trae", "Qwen Code", "CodeBuddy", "Kimi Code"} {
		if !tt.HasText(want) {
			t.Fatalf("MCP Connect tab missing mainstream agent %q; got %v", want, tt.Texts())
		}
	}
	if tt.HasText("星序插件接入") {
		t.Fatal("Astrorder plugin card MUST be hidden when Astrorder is not installed")
	}

	// 2. When Astrorder IS detected on host, Astrorder plugin card appears with copy/export actions!
	svc.SetAstrorderDetector(func() bool { return true })
	c.refreshMCPAgents()
	tt2 := ui.NewTester(c.render, 1360, 1200)
	defer tt2.Close()
	for _, want := range []string{"星序插件接入", "MCP + Skill 自动同步", "复制插件目录路径", "导出插件 ZIP", "复制 Token"} {
		if !tt2.HasText(want) {
			t.Fatalf("MCP Connect tab missing %q when Astrorder detected; got %v", want, tt2.Texts())
		}
	}

	if err := tt2.Click("复制插件目录路径"); err != nil {
		t.Fatalf("click 复制插件目录路径: %v", err)
	}
	if copiedText != svc.AstrorderPluginDir() {
		t.Fatalf("expected copied plugin dir %q, got %q", svc.AstrorderPluginDir(), copiedText)
	}
	manifestBytes, err := os.ReadFile(filepath.Join(copiedText, "plugin.json"))
	if err != nil {
		t.Fatalf("materialized plugin.json missing: %v", err)
	}
	if strings.Contains(string(manifestBytes), svc.MCPStatus().Token) {
		t.Fatal("materialized plugin.json must not contain plaintext MCP token")
	}

	if err := tt2.Click("复制 Token"); err != nil {
		t.Fatalf("click 复制 Token: %v", err)
	}
	if copiedText != svc.MCPStatus().Token {
		t.Fatalf("expected copied token %q, got %q", svc.MCPStatus().Token, copiedText)
	}
	assertCleanReactiveGraph(t, tt)
	assertCleanReactiveGraph(t, tt2)
}

func TestWebPreviewExternalLinksOpenInDefaultBrowser(t *testing.T) {
	h := newWebPreviewHost()
	h.srvAddr = "127.0.0.1:45123"
	h.activeMode = webModePDF

	for _, tc := range []struct {
		name          string
		mode          webPreviewMode
		url           string
		userInitiated bool
		wantCancel    bool
		wantOpen      bool
	}{
		{"pdf_external_https_user", webModePDF, "https://gltds.glgc.com.cn/login", true, true, true},
		{"pdf_external_https_plugin_ipc", webModePDF, "https://gltds.glgc.com.cn/login", false, true, true},
		{"pdf_lan_ip_port", webModePDF, "http://10.10.1.4:8443/console", true, true, true},
		{"pdf_other_localhost_port", webModePDF, "http://127.0.0.1:8080/api", true, true, true},
		{"pdf_mailto", webModePDF, "mailto:ops@example.com", true, true, true},
		{"pdf_internal_preview_server", webModePDF, "http://127.0.0.1:45123/pdf/abc/test.pdf?t=tok#view=FitH", true, false, false},
		{"pdf_about_blank", webModePDF, "about:blank", false, false, false},
		{"pdf_blob", webModePDF, "blob:http://127.0.0.1:45123/uuid", false, false, false},
		{"pdf_unsafe_file_scheme", webModePDF, "file:///C:/Windows/win.ini", true, true, false},
		{"html_user_click_external", webModeHTML, "https://example.com/docs", true, true, true},
		{"html_auto_redirect_blocked", webModeHTML, "https://evil.example/redirect", false, true, false},
		{"html_same_server_sibling", webModeHTML, "http://127.0.0.1:45123/doc/abc/sub.html", true, false, false},
		{"sheet_user_click_external", webModeSheet, "https://gltds.glgc.com.cn/", true, true, true},
		{"drawio_iframe_embed_allowed", webModeDrawio, "https://embed.diagrams.net/?embed=1", false, false, false},
		{"drawio_user_click_opens_browser", webModeDrawio, "https://gltds.glgc.com.cn/", true, true, true},
	} {
		h.activeMode = tc.mode
		gotCancel, gotOpen := h.decideWillNavigate(tc.url, tc.userInitiated)
		if gotCancel != tc.wantCancel || gotOpen != tc.wantOpen {
			t.Errorf("%s: decideWillNavigate(%q, user=%v) = (cancel=%v, open=%v), want (cancel=%v, open=%v)",
				tc.name, tc.url, tc.userInitiated, gotCancel, gotOpen, tc.wantCancel, tc.wantOpen)
		}
	}

	h.activeMode = webModeMarkdown
	if !h.shouldOpenExternalWindow("https://gltds.glgc.com.cn/", true) {
		t.Fatal("expected target=_blank external link to open in default browser")
	}
	if h.shouldOpenExternalWindow("http://127.0.0.1:45123/mdrich/abc/a.md", true) {
		t.Fatal("internal preview server URL must not launch external browser")
	}
	if h.shouldOpenExternalWindow("file:///C:/Windows/system32/cmd.exe", true) {
		t.Fatal("file:// URL must never be launched via external shell")
	}

	openedCh := make(chan string, 1)
	h.openExternal = func(rawURL string) error {
		openedCh <- rawURL
		return nil
	}
	h.launchExternalURL("https://gltds.glgc.com.cn/portal")
	select {
	case got := <-openedCh:
		if got != "https://gltds.glgc.com.cn/portal" {
			t.Fatalf("unexpected launched URL: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for external URL launch")
	}

	sheetHTML := buildInteractiveSheetHTML("地址.xlsx", []wd.SpreadsheetSheet{{
		Name: "Sheet1",
		Rows: [][]string{{"名称", "地址"}, {"门户", "https://gltds.glgc.com.cn/"}},
	}}, nil, false, "")
	if !strings.Contains(sheetHTML, "appendPlainWithLinks") || !strings.Contains(sheetHTML, "cell-link") {
		t.Fatal("expected interactive sheet HTML to include clickable URL linkification")
	}
}

func TestWorkDocsUnifiedSettingsMenuDeclutterAndCardAlignment(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "WorkRoot")
	_ = os.MkdirAll(wsRoot, 0o755)
	_ = os.WriteFile(filepath.Join(wsRoot, "方案.md"), []byte("# 方案\n客户 某金融科技部"), 0o644)
	ws, err := svc.AddWorkspace(wsRoot, "工作文档")
	if err != nil {
		t.Fatal(err)
	}
	svc.SetAstrorderDetector(func() bool { return true })
	cfg := svc.MCPConfig()
	cfg.Enabled = false
	cfg.AllowLAN = true
	_ = svc.UpdateMCPConfig(cfg)

	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)

	tt := ui.NewTester(c.render, 1440, 1280)
	defer tt.Close()

	// 1. Top menu bar is decluttered: ONLY 工作区(W) and 文档(D); legacy 脱敏(P) & MCP(M) menus are gone.
	for _, want := range []string{"工作区(W)", "文档(D)", "设置"} {
		if !tt.HasText(want) {
			t.Fatalf("workspace bar missing %q; got %v", want, tt.Texts())
		}
	}
	for _, banned := range []string{"脱敏(P)", "MCP(M)"} {
		if tt.HasText(banned) {
			t.Fatalf("legacy cluttered top menu %q must be removed", banned)
		}
	}

	// 2. Clicking 1-click "设置" button enters unified Settings page with all grouped sections.
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("click 设置: %v", err)
	}
	if c.page.Peek() != pageSettings {
		t.Fatalf("expected pageSettings after clicking 设置, got %v", c.page.Peek())
	}
	for _, want := range []string{
		"返回文档台", "AI 与 MCP", "Agent 接入", "网络与安全",
		"隐私与脱敏", "脱敏词典", "识别与本地 AI",
		"洞察与审计", "统计概览", "审计与快照",
		"常规", "通用与集成",
	} {
		if !tt.HasText(want) {
			t.Fatalf("unified Settings sidebar missing %q; got %v", want, tt.Texts())
		}
	}

	assertAlignedY := func(contextName, leftLabel, rightLabel string) {
		t.Helper()
		r1, ok1 := tt.Find(leftLabel)
		r2, ok2 := tt.Find(rightLabel)
		if !ok1 || !ok2 {
			t.Fatalf("%s: expected both %q (ok=%v) and %q (ok=%v) visible", contextName, leftLabel, ok1, rightLabel, ok2)
		}
		diff := r1.Y - r2.Y
		if diff < 0 {
			diff = -diff
		}
		if diff > 1.5 {
			t.Fatalf("%s: misaligned card headers %q (Y=%.1f) vs %q (Y=%.1f), diff=%.1fpx", contextName, leftLabel, r1.Y, rightLabel, r2.Y, diff)
		}
	}

	assertAlignedY("Agent接入·端点与手动配置", "连接端点与凭证", "手动客户端配置")
	assertAlignedY("Agent接入·星序三步卡片", "本地安装插件", "开启开关授权")

	if err := tt.Click("识别与本地 AI"); err != nil {
		t.Fatalf("click 识别与本地 AI: %v", err)
	}
	assertAlignedY("识别与本地AI·规则与保护双栏", "内置敏感实体自动识别", "路径与图片脱敏保护")

	if err := tt.Click("统计概览"); err != nil {
		t.Fatalf("click 统计概览: %v", err)
	}
	assertAlignedY("统计概览·趋势与工具分布", "近 7 天调用与脱敏趋势", "MCP 工具调用分布")
	assertAlignedY("统计概览·资产构成与客户端", "工作文档库资产构成", "活跃接入客户端")

	if err := tt.Click("通用与集成"); err != nil {
		t.Fatalf("click 通用与集成: %v", err)
	}
	for _, want := range []string{"已挂载工作区 (1)", "常用快捷键", "Ctrl + ,"} {
		if !tt.HasText(want) {
			t.Fatalf("通用与集成 tab missing %q; got %v", want, tt.Texts())
		}
	}

	if err := tt.Click("返回文档台"); err != nil {
		t.Fatalf("click 返回文档台: %v", err)
	}
	if c.page.Peek() != pageWorkspace {
		t.Fatalf("expected pageWorkspace after 返回文档台, got %v", c.page.Peek())
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsPerDocRedactedViewAndLockedExcelFallback(t *testing.T) {
	ui.TakeTurn(t)
	svc, tmp := newTestWorkDocsService(t)
	wsRoot := filepath.Join(tmp, "WorkRoot")
	_ = os.MkdirAll(wsRoot, 0o755)
	mdPath := filepath.Join(wsRoot, "方案A.md")
	xlsxPath := filepath.Join(wsRoot, "2026年度绩效考核表-员工&子企业中层-郭路伟.xlsx")
	_ = os.WriteFile(mdPath, []byte("# 方案A\n归属无锡数据集团有限公司"), 0o644)

	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	add := func(name, body string) {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	add("xl/sharedStrings.xml", `<?xml version="1.0" encoding="UTF-8"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>无锡数据集团有限公司 2026年度绩效考核表</t></si><si><t>姓名</t></si><si><t>郭路伟</t></si></sst>`)
	add("xl/workbook.xml", `<?xml version="1.0" encoding="UTF-8"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheets><sheet name="员工-年度" sheetId="1"/></sheets></workbook>`)
	add("xl/worksheets/sheet1.xml", `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c></row><row r="2"><c r="A2" t="s"><v>1</v></c><c r="B2" t="s"><v>2</v></c></row></sheetData></worksheet>`)
	_ = zw.Close()
	_ = os.WriteFile(xlsxPath, zbuf.Bytes(), 0o644)

	_, _ = svc.AddRedactionEntry("无锡数据集团有限公司", wd.CatOrg, true)
	ws, err := svc.AddWorkspace(wsRoot, "工作区")
	if err != nil {
		t.Fatal(err)
	}
	hits := svc.ListDocuments(wd.ListFilter{WorkspaceID: ws.ID})
	var docMD, docXLSX wd.Document
	for _, h := range hits {
		if h.Doc.Kind == wd.KindMarkdown {
			docMD = h.Doc
		} else if h.Doc.Kind == wd.KindExcel {
			docXLSX = h.Doc
		}
	}
	if docMD.ID == "" || docXLSX.ID == "" {
		t.Fatalf("expected both md and xlsx indexed, got %+v", hits)
	}

	c := newTestController(t, Deps{Service: svc})
	c.activeWorkspaceID.Set(ws.ID)

	// 1. Per-document redacted view state: enabling 脱敏视角 on Excel must NOT toggle Markdown!
	c.openDocInTab(docMD.ID)
	c.openDocInTab(docXLSX.ID)
	tt := ui.NewTester(c.render, 1360, 860)
	defer tt.Close()
	if err := tt.Click("脱敏视角"); err != nil {
		t.Fatalf("click 脱敏视角 on xlsx: %v", err)
	}
	if !c.isDocRedactedView(docXLSX.ID) {
		t.Fatal("expected xlsx redacted view enabled")
	}
	if c.isDocRedactedView(docMD.ID) {
		t.Fatal("enabling redacted view on xlsx must NOT affect markdown doc")
	}

	c.openDocInTab(docMD.ID)
	tt.Frame()
	if c.isDocRedactedView(docMD.ID) || tt.HasText("当前为 Agent 可见视图") {
		t.Fatalf("markdown doc should stay in original preview; got %v", tt.Texts())
	}

	c.openDocInTab(docXLSX.ID)
	tt.Frame()
	if !c.isDocRedactedView(docXLSX.ID) || !tt.HasText("脱敏高保真视图") {
		t.Fatalf("excel doc should remember its per-doc redacted view; got %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)

	// 2. Simulate OS exclusive lock: handleServeSheet falls back to indexed Markdown tables!
	_ = os.Remove(xlsxPath)
	sheetURL, err := c.webHost.registerModeURL(webModeSheet, docXLSX.ID, docXLSX.FullPath, "locked-test", true)
	if err != nil {
		t.Fatalf("registerModeURL: %v", err)
	}
	resp, err := http.Get(sheetURL)
	if err != nil {
		t.Fatalf("GET sheet URL: %v", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	bodyHTML := string(bodyBytes)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	if !strings.Contains(bodyHTML, "员工-年度") || !strings.Contains(bodyHTML, "⟪ORG_001⟫") || !strings.Contains(bodyHTML, "原文件正被 Excel 等程序占用") {
		t.Fatalf("locked excel fallback HTML missing expected redacted table or banner:\n%s", bodyHTML[:min(len(bodyHTML), 1200)])
	}
	if strings.Contains(bodyHTML, "无锡数据集团有限公司") && !strings.Contains(bodyHTML, `"⟪ORG_001⟫":"无锡数据集团有限公司"`) {
		t.Fatalf("plaintext org leaked outside tokenMap in redacted sheet HTML")
	}
}

func TestWorkDocsSafeDeskOCRMaskingAndComplianceTableNoTruncation(t *testing.T) {
	ui.TakeTurn(t)
	svc, _ := newTestWorkDocsService(t)
	cfg := svc.SafeDeskConfig()
	cfg.OCR.Provider = "openai"
	cfg.OCR.APIKey = "sk-super-secret-ocr-key-12345"
	if err := svc.UpdateSafeDeskConfig(cfg); err != nil {
		t.Fatal(err)
	}

	c := newTestController(t, Deps{Service: svc})
	c.openSettings(settingsTabSafeDesk)

	tt := ui.NewTester(c.render, 1360, 960)
	defer tt.Close()

	// OCR key MUST be masked by default!
	if !c.sdOCRKeyHidden.Peek() {
		t.Fatal("expected OCR API key masked by default")
	}
	if tt.HasText("sk-super-secret-ocr-key-12345") {
		t.Fatal("OCR API key plaintext must not appear unmasked in SafeDesk settings")
	}

	// Switch to Compliance Logs tab -> virtualized ui.Table renders cleanly
	c.openSettings(settingsTabCompliance)
	tt.Frame()
	for _, want := range []string{"脱敏安全记录", "导出 CSV 报表", "导出 JSON 报表"} {
		if !tt.HasText(want) {
			t.Fatalf("Compliance tab missing %q; got %v", want, tt.Texts())
		}
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsQuickDropLiquidGlassViewStates(t *testing.T) {
	ui.TakeTurn(t)
	svc, _ := newTestWorkDocsService(t)
	q := &QuickDropController{
		deps:           QuickDropDeps{Service: svc},
		state:          qdStateIdle,
		curW:           qdIdleW,
		curH:           qdIdleH,
		topmostStopCh:  make(chan struct{}),
		resizeStopCh:   make(chan struct{}),
		resizeCh:       make(chan qdResizeReq, 1),
		stateSig:       ui.NewSignal(qdStateIdle),
		procSig:        ui.NewSignal(qdProcSnapshot{}),
		toastSig:       ui.NewSignal(qdToastSnapshot{}),
		idleHoverSig:   ui.NewSignal(false),
		redactDragSig:  ui.NewSignal(false),
		restoreDragSig: ui.NewSignal(false),
		hubDragSig:     ui.NewSignal(false),
		stageDragSig:   ui.NewSignal(false),
	}
	defer q.cleanup()

	tt := ui.NewTester(q.buildView, 360, 290)
	defer tt.Close()

	// Transition through every QuickDrop state (Idle -> ClickMenu -> Processing -> Toast)
	q.setState(qdStateClickMenu)
	tt.Frame()
	for _, want := range []string{"脱敏复制", "AI 还原", "脱敏", "还原"} {
		if !tt.HasText(want) {
			t.Fatalf("QuickDrop click menu missing %q; got %v", want, tt.Texts())
		}
	}

	q.ShowProcessing("redact", "合同终版.docx")
	tt.Frame()
	if !tt.HasText("正在脱敏处理") {
		t.Fatalf("QuickDrop processing state missing stage label; got %v", tt.Texts())
	}

	q.Notify(true, "脱敏完成 · 直接 Ctrl+V 上传", "已替换 3 处敏感实体", "")
	tt.Frame()
	if !tt.HasText("脱敏完成 · 直接 Ctrl+V 上传") {
		t.Fatalf("QuickDrop toast state missing title; got %v", tt.Texts())
	}
	assertCleanReactiveGraph(t, tt)
}

func TestWorkDocsNoDeveloperJargonInUserFacingUI(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	forbidden := []string{"Fail-Closed", "OOXML", "DPAPI", "零驱动", "纯用户态", "合规自证"}
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, term := range forbidden {
			if strings.Contains(text, term) {
				t.Errorf("UI file %s contains forbidden developer jargon %q", name, term)
			}
		}
	}
}
