package workdocsui

import (
	"container/list"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	wdassets "fancun/internal/mygotools/workdocs/assets"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type webPreviewMode string

const (
	webModePDF        webPreviewMode = "pdf"
	webModeHTML       webPreviewMode = "html"
	webModeSheet      webPreviewMode = "sheet"
	webModeMedia      webPreviewMode = "media"
	webModeDrawio     webPreviewMode = "drawio"
	webModeMermaid    webPreviewMode = "mermaid"
	webModeExcalidraw webPreviewMode = "excalidraw"
	webModeXMind      webPreviewMode = "xmind"
	webMode3D         webPreviewMode = "model3d"
	webModeMarkdown   webPreviewMode = "mdrich"
	webModeJSON       webPreviewMode = "jsontree"
	webModeOfficeRich webPreviewMode = "officerich"
)

// webPreviewState captures the status of the lazy embedded rich preview host.
type webPreviewState struct {
	Supported  bool
	Loading    bool
	Ready      bool
	ActivePath string
	Mode       webPreviewMode
	Error      string
}

type webServedFile struct {
	DocID    string
	Path     string
	Dir      string
	Mode     webPreviewMode
	Redacted bool
}

// webPreviewHost lazily spins up a single ephemeral loopback HTTP server (127.0.0.1,
// per-session 128-bit auth token + HttpOnly cookie) and a single *mygo.WebView so
// PDFs, Office-rendered PDFs (Word/Excel/PPT), HTML/SVG reports, interactive
// spreadsheets (CSV/TSV/XLSX), and local audio/video render natively with full
// text selection, Ctrl+F search, and right-click sensitive-word tagging.
// Zero processes or ports exist until needed; Release() destroys the view when idle.
type webPreviewHost struct {
	mu sync.Mutex

	win        *mygo.Window
	wv         *mygo.WebView
	creating   bool
	gen        uint64
	activeKey  string
	activePath string
	activeMode webPreviewMode
	currentURL string
	lastErr    string

	srv            *http.Server
	srvAddr        string
	srvToken       string
	files          map[string]*list.Element // fileID -> LRU list element (*webServedEntry)
	fileLRU        *list.List
	svc            *wd.Service
	onAddSensitive func(text string, cat wd.RedactionCategory, openEdit bool)
	onSaveFile     func(filePath string, data []byte) error
	openExternal   func(rawURL string) error
	postFn         func(func())

	wvSig      *ui.Signal[*mygo.WebView]
	loadingSig *ui.Signal[bool]
	errSig     *ui.Signal[string]
}

type webServedEntry struct {
	id   string
	file webServedFile
}

const maxWebServedLRU = 64

func newWebPreviewHost() *webPreviewHost {
	return &webPreviewHost{
		files:      make(map[string]*list.Element),
		fileLRU:    list.New(),
		wvSig:      ui.NewSignal[*mygo.WebView](nil),
		loadingSig: ui.NewSignal(false),
		errSig:     ui.NewSignal(""),
	}
}

func (h *webPreviewHost) SetPost(fn func(func())) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.postFn = fn
	h.mu.Unlock()
}

func (h *webPreviewHost) dispatch(fn func()) {
	h.mu.Lock()
	p := h.postFn
	win := h.win
	h.mu.Unlock()
	if p != nil {
		p(fn)
		return
	}
	fn()
	if win != nil && !win.IsDestroyed() {
		win.Invalidate()
	}
}

func (h *webPreviewHost) SetService(svc *wd.Service) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.svc = svc
	h.mu.Unlock()
}

func (h *webPreviewHost) SetOnAddSensitive(fn func(text string, cat wd.RedactionCategory, openEdit bool)) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.onAddSensitive = fn
	h.mu.Unlock()
}

func (h *webPreviewHost) SetOnSaveFile(fn func(filePath string, data []byte) error) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.onSaveFile = fn
	h.mu.Unlock()
}

func (h *webPreviewHost) Supported() bool {
	if h == nil || !mygo.App.IsReady() {
		return false
	}
	h.mu.Lock()
	win := h.win
	h.mu.Unlock()
	if win == nil || win.IsDestroyed() {
		return false
	}
	return mygo.WebViewAvailable()
}

func (h *webPreviewHost) SetWindow(win *mygo.Window) {
	if h == nil {
		return
	}
	h.mu.Lock()
	prev := h.win
	if prev == win {
		h.mu.Unlock()
		return
	}
	h.gen++
	h.creating = false
	oldWV := h.wv
	h.wv = nil
	h.activeKey = ""
	h.activePath = ""
	h.activeMode = ""
	h.currentURL = ""
	h.lastErr = ""
	h.win = win
	h.mu.Unlock()

	if oldWV != nil && !oldWV.IsDestroyed() {
		oldWV.Destroy()
	}
	h.dispatch(func() {
		h.wvSig.Set(nil)
		h.loadingSig.Set(false)
		h.errSig.Set("")
	})
}

// HasActivePage reports whether a live embedded page is currently mounted.
func (h *webPreviewHost) HasActivePage() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	wv := h.wv
	h.mu.Unlock()
	return wv != nil && !wv.IsDestroyed() && wv.Page() != nil
}

// ReadSelection evaluates window.getSelection() inside the active embedded page
// (works for HTML, SVG, interactive spreadsheets, and media pages).
func (h *webPreviewHost) ReadSelection(timeout time.Duration) string {
	if h == nil {
		return ""
	}
	h.mu.Lock()
	wv := h.wv
	h.mu.Unlock()
	if wv == nil || wv.IsDestroyed() {
		return ""
	}
	pg := wv.Page()
	if pg == nil {
		return ""
	}
	if timeout <= 0 {
		timeout = 200 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	val, err := pg.EvalContext(ctx, `(function(){ try { return String(window.getSelection ? window.getSelection() : '').trim(); } catch (e) { return ''; } })()`)
	if err != nil {
		return ""
	}
	if s, ok := val.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func (h *webPreviewHost) ensureFileServerLocked() (addr string, token string, err error) {
	if h.srv != nil && h.srvAddr != "" {
		return h.srvAddr, h.srvToken, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", err
	}
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	tok := hex.EncodeToString(raw[:])

	mux := http.NewServeMux()
	mux.HandleFunc("/assets/three_bundle.js", h.handleServeGzipAsset(wdassets.ThreeBundleGzip))
	mux.HandleFunc("/assets/mermaid.min.js", h.handleServeGzipAsset(wdassets.MermaidGzip))
	mux.HandleFunc("/pdf/", h.handleServePDF)
	mux.HandleFunc("/doc/", h.handleServeHTML)
	mux.HandleFunc("/sheet/", h.handleServeSheet)
	mux.HandleFunc("/media/", h.handleServeMediaPage)
	mux.HandleFunc("/raw/", h.handleServeRawMedia)
	mux.HandleFunc("/drawio/", h.handleServeDrawio)
	mux.HandleFunc("/mermaid/", h.handleServeMermaid)
	mux.HandleFunc("/excalidraw/", h.handleServeExcalidraw)
	mux.HandleFunc("/xmind/", h.handleServeXMind)
	mux.HandleFunc("/model3d/", h.handleServe3DPage)
	mux.HandleFunc("/model3d-raw/", h.handleServe3DRaw)
	mux.HandleFunc("/mdrich/", h.handleServeMarkdownRich)
	mux.HandleFunc("/jsontree/", h.handleServeJSONTree)
	mux.HandleFunc("/officerich/", h.handleServeOfficeRich)
	mux.HandleFunc("/api/save/", h.handleSaveEditedFile)
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	h.srv = srv
	h.srvAddr = ln.Addr().String()
	h.srvToken = tok
	go func() {
		_ = srv.Serve(ln)
	}()
	return h.srvAddr, h.srvToken, nil
}

func (h *webPreviewHost) checkAuth(r *http.Request, allowCookie bool) bool {
	h.mu.Lock()
	tok := h.srvToken
	h.mu.Unlock()
	if tok == "" {
		return false
	}
	if r.URL.Query().Get("t") == tok {
		return true
	}
	if allowCookie {
		if ck, err := r.Cookie("fc_wd_tok"); err == nil && ck.Value == tok {
			return true
		}
	}
	return false
}

func (h *webPreviewHost) lookupServed(id string) (webServedFile, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	el, ok := h.files[id]
	if !ok || el == nil {
		return webServedFile{}, false
	}
	if h.fileLRU != nil {
		h.fileLRU.MoveToFront(el)
	}
	return el.Value.(*webServedEntry).file, true
}

func (h *webPreviewHost) handleServePDF(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, false) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/pdf/")
	id := rest
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		id = rest[:slash]
	}
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}
	baseName := filepath.Base(sf.Path)
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename*=UTF-8''%s`, url.PathEscape(baseName)))
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, sf.Path)
}

func (h *webPreviewHost) handleServeHTML(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, true) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/doc/")
	slash := strings.IndexByte(rest, '/')
	id := rest
	subPath := ""
	if slash >= 0 {
		id = rest[:slash]
		subPath = rest[slash+1:]
	}
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}

	// Set scoped session cookie when opening entry HTML so relative sibling CSS/JS/images load securely.
	if qTok := r.URL.Query().Get("t"); qTok != "" {
		http.SetCookie(w, &http.Cookie{
			Name:     "fc_wd_tok",
			Value:    qTok,
			Path:     "/doc/" + id + "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
		})
	}

	target := sf.Path
	if subPath != "" && subPath != filepath.Base(sf.Path) {
		// Reject explicit path traversal attempts before joining.
		if strings.Contains(subPath, "..") || strings.Contains(subPath, `\`) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		candidate := filepath.Clean(filepath.Join(sf.Dir, filepath.FromSlash(subPath)))
		if !isPathWithinDir(sf.Dir, candidate) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		target = candidate
	}

	ext := strings.ToLower(filepath.Ext(target))
	switch ext {
	case ".svg":
		w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	case ".mht", ".mhtml":
		w.Header().Set("Content-Type", "multipart/related")
	case ".html", ".htm":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	default:
		if ct := mime.TypeByExtension(ext); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	if sf.Redacted && target == sf.Path {
		h.mu.Lock()
		svc := h.svc
		h.mu.Unlock()
		if svc != nil && (ext == ".html" || ext == ".htm" || ext == ".svg") {
			if raw, err := os.ReadFile(target); err == nil {
				redHTML, _ := svc.RedactHTMLDocument(string(raw))
				if ext != ".svg" {
					redHTML = injectRedactedHTMLTokenHighlighter(redHTML, svc.TokenPlaintextMap())
				}
				_, _ = w.Write([]byte(redHTML))
				return
			}
		}
	}
	http.ServeFile(w, r, target)
}

func (h *webPreviewHost) handleServeSheet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, false) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/sheet/")
	if slash := strings.IndexByte(id, '/'); slash >= 0 {
		id = id[:slash]
	}
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}

	h.mu.Lock()
	svc := h.svc
	h.mu.Unlock()

	sheets := wd.ParseSpreadsheetSheets(sf.Path)
	fallbackNote := ""
	if len(sheets) == 0 && svc != nil && sf.DocID != "" {
		if doc, docOK := svc.GetDocument(sf.DocID); docOK && strings.TrimSpace(doc.ExtractedText) != "" {
			if mdSheets := wd.ParseSpreadsheetSheetsFromMarkdown(doc.ExtractedText, doc.SheetNames); len(mdSheets) > 0 {
				sheets = mdSheets
				fallbackNote = "原文件正被 Excel 等程序占用，当前基于已索引内容渲染"
			}
		}
	}

	var tokenMap map[string]string
	if sf.Redacted && svc != nil {
		sheets, _ = svc.RedactSpreadsheetSheets(sheets)
		tokenMap = svc.TokenPlaintextMap()
	}
	pageHTML := buildInteractiveSheetHTML(filepath.Base(sf.Path), sheets, tokenMap, sf.Redacted, fallbackNote)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(pageHTML))
}

func (h *webPreviewHost) handleServeMediaPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, false) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/media/")
	id := rest
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		id = rest[:slash]
	}
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}
	h.mu.Lock()
	tok := h.srvToken
	h.mu.Unlock()

	baseName := filepath.Base(sf.Path)
	rawURL := fmt.Sprintf("/raw/%s/%s?t=%s", id, url.PathEscape(baseName), url.QueryEscape(tok))
	var sizeText string
	if fi, err := os.Stat(sf.Path); err == nil {
		sizeText = wd.FormatBytes(fi.Size())
	}
	isAudio := isAudioFileExt(sf.Path)
	pageHTML := buildMediaPlayerHTML(baseName, sizeText, rawURL, isAudio)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(pageHTML))
}

func (h *webPreviewHost) handleServeRawMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, false) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/raw/")
	id := rest
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		id = rest[:slash]
	}
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, sf.Path)
}

func (h *webPreviewHost) handleServeGzipAsset(gzBytes []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !h.checkAuth(r, true) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		_, _ = w.Write(gzBytes)
	}
}

func (h *webPreviewHost) extractIDFromPrefix(path, prefix string) (id, subPath string) {
	rest := strings.TrimPrefix(path, prefix)
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		return rest[:slash], rest[slash+1:]
	}
	return rest, ""
}

func (h *webPreviewHost) handleServeDrawio(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, false) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id, _ := h.extractIDFromPrefix(r.URL.Path, "/drawio/")
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}
	raw, err := os.ReadFile(sf.Path)
	if err != nil {
		http.Error(w, "read failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.mu.Lock()
	tok := h.srvToken
	canSave := h.onSaveFile != nil
	svc := h.svc
	h.mu.Unlock()
	xmlStr := string(raw)
	saveURL := ""
	if sf.Redacted && svc != nil {
		xmlStr, _ = svc.RedactDrawioXML(xmlStr)
	} else if canSave && !strings.HasSuffix(strings.ToLower(sf.Path), ".svg") {
		saveURL = fmt.Sprintf("/api/save/%s?t=%s", id, url.QueryEscape(tok))
	}
	pageHTML := buildDrawioViewerHTML(filepath.Base(sf.Path), xmlStr, saveURL, sf.Redacted)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(pageHTML))
}

func (h *webPreviewHost) handleServeMermaid(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, false) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id, _ := h.extractIDFromPrefix(r.URL.Path, "/mermaid/")
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}
	raw, err := os.ReadFile(sf.Path)
	if err != nil {
		http.Error(w, "read failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.mu.Lock()
	tok := h.srvToken
	canSave := h.onSaveFile != nil
	svc := h.svc
	h.mu.Unlock()
	code := string(raw)
	saveURL := ""
	if sf.Redacted && svc != nil {
		code = svc.RedactText(code).RedactedText
	} else if canSave {
		saveURL = fmt.Sprintf("/api/save/%s?t=%s", id, url.QueryEscape(tok))
	}
	scriptURL := fmt.Sprintf("/assets/mermaid.min.js?t=%s", url.QueryEscape(tok))
	pageHTML := buildMermaidViewerHTML(filepath.Base(sf.Path), code, scriptURL, saveURL)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(pageHTML))
}

func (h *webPreviewHost) handleServeExcalidraw(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, false) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id, _ := h.extractIDFromPrefix(r.URL.Path, "/excalidraw/")
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}
	raw, err := os.ReadFile(sf.Path)
	if err != nil {
		http.Error(w, "read failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	isSVG := strings.HasSuffix(strings.ToLower(sf.Path), ".svg")
	content := string(raw)
	if sf.Redacted {
		h.mu.Lock()
		svc := h.svc
		h.mu.Unlock()
		if svc != nil {
			if isSVG {
				content, _ = svc.RedactHTMLDocument(content)
			} else {
				content, _ = svc.RedactExcalidrawJSON(content)
			}
		}
	}
	pageHTML := buildExcalidrawViewerHTML(filepath.Base(sf.Path), content, isSVG)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(pageHTML))
}

func (h *webPreviewHost) handleServeXMind(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, false) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id, _ := h.extractIDFromPrefix(r.URL.Path, "/xmind/")
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}
	sheets := wd.ParseXMindSheets(sf.Path)
	var tokenMap map[string]string
	if sf.Redacted {
		h.mu.Lock()
		svc := h.svc
		h.mu.Unlock()
		if svc != nil {
			sheets, _ = svc.RedactXMindSheets(sheets)
			tokenMap = svc.TokenPlaintextMap()
		}
	}
	pageHTML := buildXMindViewerHTML(filepath.Base(sf.Path), sheets, tokenMap)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(pageHTML))
}

func (h *webPreviewHost) handleServe3DPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, false) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id, _ := h.extractIDFromPrefix(r.URL.Path, "/model3d/")
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}
	h.mu.Lock()
	tok := h.srvToken
	h.mu.Unlock()

	http.SetCookie(w, &http.Cookie{
		Name:     "fc_wd_tok",
		Value:    tok,
		Path:     "/model3d-raw/" + id + "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	baseName := filepath.Base(sf.Path)
	rawURL := fmt.Sprintf("/model3d-raw/%s/%s?t=%s", id, url.PathEscape(baseName), url.QueryEscape(tok))
	threeURL := fmt.Sprintf("/assets/three_bundle.js?t=%s", url.QueryEscape(tok))
	pageHTML := buildThreeViewerHTML(baseName, filepath.Ext(baseName), rawURL, threeURL)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(pageHTML))
}

func (h *webPreviewHost) handleServe3DRaw(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, true) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id, subPath := h.extractIDFromPrefix(r.URL.Path, "/model3d-raw/")
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}
	target := sf.Path
	if subPath != "" && subPath != filepath.Base(sf.Path) {
		if strings.Contains(subPath, "..") || strings.Contains(subPath, `\`) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		candidate := filepath.Clean(filepath.Join(sf.Dir, filepath.FromSlash(subPath)))
		if !isPathWithinDir(sf.Dir, candidate) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		target = candidate
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, target)
}

func (h *webPreviewHost) handleServeMarkdownRich(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, false) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id, _ := h.extractIDFromPrefix(r.URL.Path, "/mdrich/")
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}
	raw, err := os.ReadFile(sf.Path)
	if err != nil {
		http.Error(w, "read failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.mu.Lock()
	tok := h.srvToken
	svc := h.svc
	h.mu.Unlock()
	mdText := string(raw)
	var tokenMap map[string]string
	if sf.Redacted && svc != nil {
		mdText = svc.RedactText(mdText).RedactedText
		tokenMap = svc.TokenPlaintextMap()
	}
	scriptURL := fmt.Sprintf("/assets/mermaid.min.js?t=%s", url.QueryEscape(tok))
	pageHTML := buildMarkdownRichHTML(filepath.Base(sf.Path), mdText, scriptURL, tokenMap)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(pageHTML))
}

func (h *webPreviewHost) handleServeJSONTree(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, false) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id, _ := h.extractIDFromPrefix(r.URL.Path, "/jsontree/")
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}
	raw, err := os.ReadFile(sf.Path)
	if err != nil {
		http.Error(w, "read failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	jsonText := string(raw)
	if sf.Redacted {
		h.mu.Lock()
		svc := h.svc
		h.mu.Unlock()
		if svc != nil {
			jsonText = svc.RedactText(jsonText).RedactedText
		}
	}
	pageHTML := buildJSONTreeHTML(filepath.Base(sf.Path), jsonText)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(pageHTML))
}

func (h *webPreviewHost) handleServeOfficeRich(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, false) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id, _ := h.extractIDFromPrefix(r.URL.Path, "/officerich/")
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}
	h.mu.Lock()
	svc := h.svc
	h.mu.Unlock()
	if svc == nil {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	doc, err := svc.RenderOfficeToRichHTML(sf.Path, sf.Redacted)
	if err != nil {
		if sf.DocID != "" {
			if indexed, docOK := svc.GetDocument(sf.DocID); docOK && strings.TrimSpace(indexed.ExtractedText) != "" {
				kindStr := "word"
				if indexed.Kind == wd.KindPPT {
					kindStr = "ppt"
				}
				doc = svc.RenderFallbackOfficeRichHTML(filepath.Base(sf.Path), kindStr, indexed.ExtractedText, sf.Redacted)
				err = nil
			}
		}
	}
	if err != nil {
		http.Error(w, "render failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	var tokenMap map[string]string
	if sf.Redacted {
		tokenMap = svc.TokenPlaintextMap()
	}
	pageHTML := buildOfficeRichHTML(filepath.Base(sf.Path), doc, tokenMap, sf.Redacted)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(pageHTML))
}

func (h *webPreviewHost) handleSaveEditedFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkAuth(r, false) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id, _ := h.extractIDFromPrefix(r.URL.Path, "/api/save/")
	sf, ok := h.lookupServed(id)
	if !ok || sf.Path == "" {
		http.NotFound(w, r)
		return
	}
	h.mu.Lock()
	cb := h.onSaveFile
	h.mu.Unlock()
	if cb == nil {
		http.Error(w, "save unsupported", http.StatusForbidden)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}
	if err := cb(sf.Path, body); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func (h *webPreviewHost) registerModeURL(mode webPreviewMode, docID, filePath, cacheKey string, redacted bool) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	addr, tok, err := h.ensureFileServerLocked()
	if err != nil {
		return "", err
	}
	cleanPath := filepath.Clean(filePath)
	redFlag := "0"
	if redacted {
		redFlag = "1"
	}
	sum := sha256.Sum256([]byte(string(mode) + "|" + redFlag + "|" + docID + "|" + cacheKey + "|" + cleanPath))
	id := hex.EncodeToString(sum[:8])
	if h.files == nil {
		h.files = make(map[string]*list.Element)
	}
	if h.fileLRU == nil {
		h.fileLRU = list.New()
	}
	sf := webServedFile{
		DocID:    docID,
		Path:     cleanPath,
		Dir:      filepath.Dir(cleanPath),
		Mode:     mode,
		Redacted: redacted,
	}
	if el, ok := h.files[id]; ok {
		el.Value.(*webServedEntry).file = sf
		h.fileLRU.MoveToFront(el)
	} else {
		el = h.fileLRU.PushFront(&webServedEntry{id: id, file: sf})
		h.files[id] = el
		for h.fileLRU.Len() > maxWebServedLRU {
			oldest := h.fileLRU.Back()
			if oldest == nil {
				break
			}
			h.fileLRU.Remove(oldest)
			delete(h.files, oldest.Value.(*webServedEntry).id)
		}
	}
	fileName := url.PathEscape(filepath.Base(cleanPath))
	switch mode {
	case webModeHTML:
		return fmt.Sprintf("http://%s/doc/%s/%s?t=%s", addr, id, fileName, tok), nil
	case webModeSheet:
		return fmt.Sprintf("http://%s/sheet/%s?t=%s", addr, id, tok), nil
	case webModeMedia:
		return fmt.Sprintf("http://%s/media/%s/%s?t=%s", addr, id, fileName, tok), nil
	case webModeDrawio:
		return fmt.Sprintf("http://%s/drawio/%s/%s?t=%s", addr, id, fileName, tok), nil
	case webModeMermaid:
		return fmt.Sprintf("http://%s/mermaid/%s/%s?t=%s", addr, id, fileName, tok), nil
	case webModeExcalidraw:
		return fmt.Sprintf("http://%s/excalidraw/%s/%s?t=%s", addr, id, fileName, tok), nil
	case webModeXMind:
		return fmt.Sprintf("http://%s/xmind/%s/%s?t=%s", addr, id, fileName, tok), nil
	case webMode3D:
		return fmt.Sprintf("http://%s/model3d/%s/%s?t=%s", addr, id, fileName, tok), nil
	case webModeMarkdown:
		return fmt.Sprintf("http://%s/mdrich/%s/%s?t=%s", addr, id, fileName, tok), nil
	case webModeJSON:
		return fmt.Sprintf("http://%s/jsontree/%s/%s?t=%s", addr, id, fileName, tok), nil
	case webModeOfficeRich:
		return fmt.Sprintf("http://%s/officerich/%s/%s?t=%s", addr, id, fileName, tok), nil
	default:
		return fmt.Sprintf("http://%s/pdf/%s/%s?t=%s#view=FitH", addr, id, fileName, tok), nil
	}
}

// EnsureTarget navigates (or lazily creates) the embedded WebView for the requested
// mode/document. Thanks to mygo 1.0's hole-punched ui.WebView compositing, popovers,
// menus, dialogs, tooltips, and toasts automatically paint above the WebView with no
// occlusion hack needed.
func (h *webPreviewHost) EnsureTarget(mode webPreviewMode, docID, filePath, cacheKey string, redacted bool) {
	if h == nil || !h.Supported() {
		return
	}

	redTag := "orig"
	if redacted {
		redTag = "red"
	}
	reqKey := string(mode) + "::" + redTag + "::" + strings.TrimSpace(cacheKey)
	if strings.TrimSpace(cacheKey) == "" {
		reqKey = string(mode) + "::" + redTag + "::" + strings.TrimSpace(filePath)
	}

	h.mu.Lock()
	win := h.win
	activeKey := h.activeKey
	h.mu.Unlock()

	if win == nil || win.IsDestroyed() || activeKey == reqKey {
		return
	}

	targetURL, err := h.registerModeURL(mode, docID, filePath, reqKey, redacted)
	if err != nil {
		h.mu.Lock()
		h.lastErr = err.Error()
		h.mu.Unlock()
		errMsg := err.Error()
		h.dispatch(func() {
			h.loadingSig.Set(false)
			h.errSig.Set(errMsg)
		})
		return
	}

	h.mu.Lock()
	h.activeKey = reqKey
	h.activePath = filePath
	h.activeMode = mode
	h.lastErr = ""
	h.gen++
	gen := h.gen
	wv := h.wv
	if wv != nil && !wv.IsDestroyed() {
		h.currentURL = targetURL
		h.creating = false
		h.mu.Unlock()
		if pg := wv.Page(); pg != nil {
			_ = pg.LoadURL(targetURL)
		}
		h.dispatch(func() {
			h.wvSig.Set(wv)
			h.loadingSig.Set(false)
			h.errSig.Set("")
		})
		return
	}
	h.creating = true
	h.currentURL = targetURL
	h.mu.Unlock()

	h.dispatch(func() {
		h.loadingSig.Set(true)
		h.errSig.Set("")
	})
	go h.createWebViewAsync(gen, win, targetURL)
}

// MountWebView mounts the retained hole-punched ui.WebView element inside the active container.
func (h *webPreviewHost) MountWebView(loadingOverlay func(), errorOverlay func(errText string)) {
	if h == nil {
		return
	}
	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(s.Palette.Surface)).Children(func() {
		ui.Dynamic(func() {
			errMsg := h.errSig.Get()
			if errMsg != "" {
				if errorOverlay != nil {
					errorOverlay(errMsg)
				}
				return
			}
			wv := h.wvSig.Get()
			if wv != nil && !wv.IsDestroyed() {
				ui.WebView(wv).Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1))
				return
			}
			if loadingOverlay != nil {
				loadingOverlay()
			}
		})
	})
}

func (h *webPreviewHost) createWebViewAsync(gen uint64, win *mygo.Window, targetURL string) {
	created, err := win.NewWebView(mygo.WebViewOptions{
		URL:             targetURL,
		BackgroundColor: "#FFFFFF",
	})
	if err != nil {
		h.mu.Lock()
		matched := h.gen == gen
		if matched {
			h.creating = false
			h.lastErr = err.Error()
		}
		h.mu.Unlock()
		if matched {
			errMsg := err.Error()
			h.dispatch(func() {
				h.loadingSig.Set(false)
				h.errSig.Set(errMsg)
			})
		}
		return
	}

	h.mu.Lock()
	if h.gen != gen || h.win != win {
		h.mu.Unlock()
		created.Destroy()
		return
	}
	h.wv = created
	h.creating = false
	h.lastErr = ""
	h.mu.Unlock()

	if pg := created.Page(); pg != nil {
		pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
			if e == nil {
				return
			}
			cancel, openExt := h.decideWillNavigate(e.URL, e.UserInitiated)
			if cancel {
				e.PreventDefault()
			}
			if openExt {
				h.launchExternalURL(e.URL)
			}
		})
		pg.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
			if h.shouldOpenExternalWindow(req.URL, req.UserInitiated) {
				h.launchExternalURL(req.URL)
			}
			return nil
		})
		pg.OnContextMenu(func(e *mygo.ContextMenuEvent) {
			if e == nil || e.Menu == nil {
				return
			}
			// Hide developer/irrelevant browser actions and localize all kept items to Chinese.
			localizeWebContextMenu(e.Menu, e.Editable)

			linkURL := strings.TrimSpace(e.LinkURL)
			if linkURL != "" && h.shouldOpenExternalWindow(linkURL, true) {
				e.Menu.Insert(0, mygo.Separator())
				e.Menu.Insert(0, &mygo.MenuItem{
					Label: "在默认浏览器中打开链接",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						h.launchExternalURL(linkURL)
					},
				})
			}

			sel := strings.TrimSpace(e.SelectionText)
			h.mu.Lock()
			cb := h.onAddSensitive
			h.mu.Unlock()
			if cb == nil {
				return
			}
			if sel == "" {
				e.Menu.Insert(0, mygo.Separator())
				e.Menu.Insert(0, &mygo.MenuItem{
					Label: "添加敏感词到全局词典…",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						cb("", wd.CatTerm, true)
					},
				})
				return
			}
			short := clipText(strings.Join(strings.Fields(sel), " "), 18)
			cats := []struct {
				cat   wd.RedactionCategory
				label string
			}{
				{wd.CatOrg, "组织 / 客户"},
				{wd.CatPerson, "人名"},
				{wd.CatTerm, "系统 / 项目代号"},
				{wd.CatHost, "内网域名"},
				{wd.CatIP, "内网 IP"},
				{wd.CatSecret, "高危密钥（禁止还原）"},
			}
			subItems := make([]*mygo.MenuItem, 0, len(cats))
			for _, item := range cats {
				cat := item.cat
				subItems = append(subItems, &mygo.MenuItem{
					Label: item.label,
					Click: func(*mygo.MenuItem, *mygo.Window) {
						cb(sel, cat, false)
					},
				})
			}
			e.Menu.Insert(0, mygo.Separator())
			e.Menu.Insert(0, &mygo.MenuItem{
				Label: "自定义添加敏感词…",
				Click: func(*mygo.MenuItem, *mygo.Window) {
					cb(sel, wd.CatTerm, true)
				},
			})
			e.Menu.Insert(0, &mygo.MenuItem{
				Label:   "按分类添加为敏感词",
				Submenu: subItems,
			})
			e.Menu.Insert(0, &mygo.MenuItem{
				Label: "添加为敏感词：「" + short + "」",
				Click: func(*mygo.MenuItem, *mygo.Window) {
					cb(sel, wd.CatTerm, false)
				},
			})
		})
		pg.OnDidFailLoad(func(loadErr *mygo.LoadError) {
			if loadErr == nil {
				return
			}
			h.mu.Lock()
			srvAddr := h.srvAddr
			if loadErr.URL != "" && !isInternalPreviewURL(loadErr.URL, srvAddr) {
				h.mu.Unlock()
				return
			}
			matched := h.gen == gen && h.wv == created
			if matched {
				h.lastErr = loadErr.Description
			}
			h.mu.Unlock()
			if matched {
				desc := loadErr.Description
				h.dispatch(func() {
					h.errSig.Set(desc)
				})
			}
		})
	}
	h.dispatch(func() {
		h.wvSig.Set(created)
		h.loadingSig.Set(false)
		h.errSig.Set("")
	})
}

// Release destroys the active embedded view immediately so memory is reclaimed
// whenever the user switches to non-web previews or closes the view.
func (h *webPreviewHost) Release() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.wv == nil && !h.creating && h.activeKey == "" {
		h.mu.Unlock()
		return
	}
	h.gen++
	h.creating = false
	oldWV := h.wv
	h.wv = nil
	h.activeKey = ""
	h.activePath = ""
	h.activeMode = ""
	h.currentURL = ""
	h.lastErr = ""
	h.mu.Unlock()

	if oldWV != nil && !oldWV.IsDestroyed() {
		oldWV.Destroy()
	}
	h.dispatch(func() {
		h.wvSig.Set(nil)
		h.loadingSig.Set(false)
		h.errSig.Set("")
	})
}

// Close releases the embedded view and shuts down the ephemeral local HTTP server.
func (h *webPreviewHost) Close() {
	if h == nil {
		return
	}
	h.Release()
	h.mu.Lock()
	srv := h.srv
	h.srv = nil
	h.srvAddr = ""
	h.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
}

func (h *webPreviewHost) decideWillNavigate(rawURL string, userInitiated bool) (cancel bool, openExternal bool) {
	h.mu.Lock()
	srvAddr := h.srvAddr
	mode := h.activeMode
	h.mu.Unlock()

	if isInternalPreviewURL(rawURL, srvAddr) {
		return false, false
	}
	// Do not interfere with non-user-initiated online diagram iframe navigations (e.g. WebKitGTK).
	if !userInitiated && (mode == webModeDrawio || mode == webModeExcalidraw) {
		return false, false
	}
	// Cancel all external top-level navigations so the preview stays on the document,
	// and delegate allowed external URLs to the OS default browser.
	// Note: Edge's built-in PDF viewer extension (used for PDF and Office-exported Excel/Word/PPT)
	// can dispatch link clicks via plugin IPC with UserInitiated == false.
	if isAllowedExternalBrowserURL(rawURL) && (userInitiated || mode == webModePDF) {
		return true, true
	}
	return true, false
}

func (h *webPreviewHost) shouldOpenExternalWindow(rawURL string, userInitiated bool) bool {
	h.mu.Lock()
	srvAddr := h.srvAddr
	mode := h.activeMode
	h.mu.Unlock()

	if isInternalPreviewURL(rawURL, srvAddr) {
		return false
	}
	return isAllowedExternalBrowserURL(rawURL) && (userInitiated || mode == webModePDF)
}

func (h *webPreviewHost) launchExternalURL(rawURL string) {
	target := strings.TrimSpace(rawURL)
	if !isAllowedExternalBrowserURL(target) {
		return
	}
	h.mu.Lock()
	fn := h.openExternal
	h.mu.Unlock()
	if fn != nil {
		go func() { _ = fn(target) }()
		return
	}
	go func() { _ = mygo.Shell.OpenExternal(target) }()
}

// isInternalPreviewURL reports whether rawURL belongs to Fancun's own ephemeral preview server
// or an internal browser/viewer pseudo-URL that should stay inside the embedded view.
func isInternalPreviewURL(rawURL, srvAddr string) bool {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "", "about", "blob", "data", "javascript", "chrome-extension", "extension", "edge":
		return true
	case "http":
		return srvAddr != "" && strings.EqualFold(u.Host, srvAddr)
	default:
		return false
	}
}

// isAllowedExternalBrowserURL strictly allowlists safe web/mail links for Shell.OpenExternal.
func isAllowedExternalBrowserURL(rawURL string) bool {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return strings.TrimSpace(u.Host) != ""
	case "mailto":
		return strings.TrimSpace(u.Opaque) != "" || strings.TrimSpace(u.Path) != ""
	default:
		return false
	}
}

func isPathWithinDir(baseDir, candidate string) bool {
	rel, err := filepath.Rel(baseDir, candidate)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func isAudioFileExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp3", ".wav", ".m4a", ".ogg", ".flac":
		return true
	default:
		return false
	}
}

// localizeWebContextMenu allowlists only clean document-reading actions from
// the embedded browser's native menu (hiding developer/redundant entries like
// Inspect, Save, Back/Forward/Reload, QR code, etc.) and localizes every kept
// label into concise Chinese.
func localizeWebContextMenu(menu *mygo.Menu, editable bool) {
	if menu == nil {
		return
	}
	for _, it := range menu.Items() {
		if it == nil || it.Type == mygo.MenuItemSeparator {
			continue
		}
		zh, keep := mapWebContextMenuItem(it.ID, it.Label, editable)
		if !keep {
			it.SetVisible(false)
			continue
		}
		if zh != "" {
			it.SetLabel(zh)
		}
	}
}

func mapWebContextMenuItem(id, label string, editable bool) (string, bool) {
	normID := strings.ToLower(strings.TrimSpace(id))
	normLabel := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(label, "&", "")))

	switch normID {
	case strings.ToLower(mygo.ContextMenuCopy):
		return "复制", true
	case strings.ToLower(mygo.ContextMenuSelectAll):
		return "全选", true
	case strings.ToLower(mygo.ContextMenuPrint):
		return "打印", true
	case strings.ToLower(mygo.ContextMenuCopyLink):
		return "复制链接", true
	case strings.ToLower(mygo.ContextMenuCopyImage):
		return "复制图片", true
	case strings.ToLower(mygo.ContextMenuMediaLoop):
		return "循环播放", true
	case strings.ToLower(mygo.ContextMenuPictureInPicture):
		return "画中画", true
	case strings.ToLower(mygo.ContextMenuCut):
		return "剪切", editable
	case strings.ToLower(mygo.ContextMenuPaste), strings.ToLower(mygo.ContextMenuPasteAndMatchStyle):
		return "粘贴", editable
	case strings.ToLower(mygo.ContextMenuUndo):
		return "撤销", editable
	case strings.ToLower(mygo.ContextMenuRedo):
		return "重做", editable
	case strings.ToLower(mygo.ContextMenuDelete):
		return "删除", editable
	case "rotateclockwise":
		return "顺时针旋转页面", true
	case "rotatecounterclockwise":
		return "逆时针旋转页面", true
	}

	// Fallback match by English label (some PDF viewer plugin items have custom or empty IDs).
	switch normLabel {
	case "copy":
		return "复制", true
	case "select all":
		return "全选", true
	case "print", "print...":
		return "打印", true
	case "rotate clockwise":
		return "顺时针旋转页面", true
	case "rotate counterclockwise", "rotate counter-clockwise":
		return "逆时针旋转页面", true
	case "copy link", "copy link address":
		return "复制链接", true
	case "copy image":
		return "复制图片", true
	case "cut":
		return "剪切", editable
	case "paste":
		return "粘贴", editable
	case "undo":
		return "撤销", editable
	case "redo":
		return "重做", editable
	case "delete":
		return "删除", editable
	case "loop":
		return "循环播放", true
	case "picture in picture":
		return "画中画", true
	default:
		// Hide Inspect, Save, Save as, Back, Forward, Reload, View source, Web capture, etc.
		return "", false
	}
}

func buildInteractiveSheetHTML(title string, sheets []wd.SpreadsheetSheet, tokenMap map[string]string, redacted bool, fallbackNote string) string {
	type payloadSheet struct {
		Name  string     `json:"name"`
		Rows  [][]string `json:"rows"`
		Total int        `json:"total"`
	}
	const maxDisplayRows = 2000
	data := make([]payloadSheet, 0, len(sheets))
	for _, sh := range sheets {
		rows := sh.Rows
		total := len(rows)
		if len(rows) > maxDisplayRows {
			rows = rows[:maxDisplayRows]
		}
		name := sh.Name
		if strings.TrimSpace(name) == "" {
			name = "Sheet1"
		}
		data = append(data, payloadSheet{Name: name, Rows: rows, Total: total})
	}
	rawJSON, _ := json.Marshal(data)
	// Prevent closing </script> inside JSON payload.
	safeJSON := strings.ReplaceAll(string(rawJSON), "</", `<\/`)
	tokMapJSON := safeInlineJSON(tokenMap)
	isRedacted := redacted || len(tokenMap) > 0
	fallbackBanner := ""
	if strings.TrimSpace(fallbackNote) != "" {
		fallbackBanner = fmt.Sprintf(`<div class="fallback-banner">%s</div>`, html.EscapeString(strings.TrimSpace(fallbackNote)))
	}

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" />
<meta name="viewport" content="width=device-width, initial-scale=1.0" />
<title>%s</title>
<style>
  * { box-sizing: border-box; }
  html, body { margin: 0; padding: 0; height: 100%%; background: #FFFFFF; color: #1C1917; font-family: "Noto Sans SC", "Segoe UI Variable Text", "Microsoft YaHei UI", sans-serif; font-size: 13px; }
  body { display: flex; flex-direction: column; overflow: hidden; }
  .fallback-banner { padding: 6px 14px; background: #FFFBEB; border-bottom: 1px solid #FDE68A; color: #92400E; font-size: 11.5px; flex-shrink: 0; }
  .toolbar { display: flex; align-items: center; gap: 10px; padding: 8px 14px; background: #EFECE6; border-bottom: 1px solid #E2DDD3; flex-shrink: 0; flex-wrap: wrap; }
  .tabs { display: flex; align-items: center; gap: 4px; overflow-x: auto; max-width: 55%%; }
  .tab { border: 1px solid #CEC7B9; background: #FFFFFF; color: #44403C; font-size: 12px; font-weight: 500; padding: 4px 10px; border-radius: 6px; cursor: pointer; white-space: nowrap; }
  .tab:hover { background: #F2EFE9; color: #1C1917; }
  .tab.active { background: #B4691E; border-color: #B4691E; color: #FFFFFF; }
  .filter { flex: 1; min-width: 160px; max-width: 300px; height: 28px; padding: 0 10px; border: 1px solid #CEC7B9; border-radius: 6px; background: #FFFFFF; color: #1C1917; font-size: 12px; outline: none; }
  .filter:focus { border-color: #B4691E; box-shadow: 0 0 0 2px rgba(180, 105, 30, 0.16); }
  .meta { font-size: 12px; color: #736C65; white-space: nowrap; margin-left: auto; }
  .wrap { flex: 1; overflow: auto; background: #FFFFFF; }
  table { border-collapse: separate; border-spacing: 0; width: max-content; min-width: 100%%; }
  th, td { border-right: 1px solid #E7E2D8; border-bottom: 1px solid #E7E2D8; padding: 7px 11px; text-align: left; vertical-align: top; max-width: 380px; word-break: break-word; white-space: pre-wrap; user-select: text; -webkit-user-select: text; line-height: 1.45; }
  thead th { position: sticky; top: 0; z-index: 2; background: #F6F4EF; font-weight: 600; color: #1C1917; border-bottom: 1px solid #CEC7B9; }
  tbody tr:hover td { background: #FAF8F4; }
  .rownum { position: sticky; left: 0; z-index: 1; background: #F6F4EF; color: #736C65; font-family: "JetBrainsMono NF", "Cascadia Mono", Consolas, monospace; font-size: 11px; text-align: right; min-width: 40px; width: 40px; user-select: none; }
  thead .rownum { z-index: 3; }
  .empty { padding: 48px 24px; text-align: center; color: #71717A; font-size: 13px; }
  .fc-tok { display: inline-flex; align-items: center; gap: 3px; padding: 0 6px; margin: 0 1px; border-radius: 4px; background: #FFFBEB; border: 1px solid #F59E0B; color: #92400E; font-family: "JetBrainsMono NF", Consolas, monospace; font-size: 11.5px; font-weight: 600; cursor: pointer; }
  .fc-tok:hover { background: #FEF3C7; }
  .fc-tok.revealed { background: #EEF2FF; border-color: #6366F1; color: #312E81; font-family: inherit; }
  .cell-link { color: #1D4ED8; text-decoration: underline; text-underline-offset: 2px; cursor: pointer; }
  .cell-link:hover { color: #1E40AF; }
</style>
</head>
<body>
  %s
  <div class="toolbar">
    <div id="tabs" class="tabs"></div>
    <input id="filter" class="filter" type="search" placeholder="筛选表格内容…" />
    <span id="meta" class="meta"></span>
  </div>
  <div id="wrap" class="wrap"></div>
<script>
(function() {
  var sheets = %s;
  var tokenMap = %s || {};
  var isRedacted = %t;
  var activeIdx = 0;
  var tabsEl = document.getElementById('tabs');
  var filterEl = document.getElementById('filter');
  var metaEl = document.getElementById('meta');
  var wrapEl = document.getElementById('wrap');
  var tokRe = /(⟪[^⟪⟫\r\n]{1,64}⟫)/g;
  var urlRe = /(https?:\/\/[^\s<>"'，。；、）)》】]+)/g;

  function appendPlainWithLinks(el, text) {
    if (!text) return;
    if (text.indexOf('http://') < 0 && text.indexOf('https://') < 0) {
      el.appendChild(document.createTextNode(text));
      return;
    }
    var last = 0;
    urlRe.lastIndex = 0;
    var m;
    while ((m = urlRe.exec(text)) !== null) {
      if (m.index > last) {
        el.appendChild(document.createTextNode(text.slice(last, m.index)));
      }
      var raw = m[1];
      var trimmed = raw.replace(/[.,;:!?]+$/, '');
      var trail = raw.slice(trimmed.length);
      var a = document.createElement('a');
      a.className = 'cell-link';
      a.href = trimmed;
      a.target = '_blank';
      a.rel = 'noopener noreferrer';
      a.textContent = trimmed;
      el.appendChild(a);
      if (trail) {
        el.appendChild(document.createTextNode(trail));
      }
      last = m.index + raw.length;
    }
    if (last < text.length) {
      el.appendChild(document.createTextNode(text.slice(last)));
    }
  }

  function fillCell(el, text) {
    var str = String(text || '');
    if (!isRedacted || str.indexOf('⟪') < 0) {
      if (!isRedacted) {
        appendPlainWithLinks(el, str);
      } else {
        el.textContent = str;
      }
      return;
    }
    var parts = str.split(tokRe);
    parts.forEach(function(part) {
      if (!part) return;
      if (part.charAt(0) === '⟪' && part.charAt(part.length - 1) === '⟫') {
        var sp = document.createElement('span');
        sp.className = 'fc-tok';
        sp.textContent = part;
        var orig = tokenMap[part] || '';
        if (orig) {
          sp.title = '真实明文：' + orig + '（点击切换显示）';
          sp.onclick = function() {
            var shown = sp.classList.toggle('revealed');
            sp.textContent = shown ? orig : part;
          };
        }
        el.appendChild(sp);
      } else {
        el.appendChild(document.createTextNode(part));
      }
    });
  }

  function renderTabs() {
    tabsEl.innerHTML = '';
    sheets.forEach(function(sh, idx) {
      var btn = document.createElement('button');
      btn.className = 'tab' + (idx === activeIdx ? ' active' : '');
      btn.textContent = sh.name;
      btn.onclick = function() { activeIdx = idx; renderTabs(); renderGrid(); };
      tabsEl.appendChild(btn);
    });
  }

  function renderGrid() {
    wrapEl.innerHTML = '';
    if (!sheets || sheets.length === 0) {
      wrapEl.innerHTML = '<div class="empty">当前表格没有可展示的数据行</div>';
      metaEl.textContent = '0 行';
      return;
    }
    var sh = sheets[activeIdx];
    var rows = sh.rows || [];
    if (rows.length === 0) {
      wrapEl.innerHTML = '<div class="empty">当前工作表为空</div>';
      metaEl.textContent = '0 行';
      return;
    }
    var q = (filterEl.value || '').trim().toLowerCase();
    var maxCols = 0;
    for (var i = 0; i < rows.length; i++) {
      if (rows[i].length > maxCols) maxCols = rows[i].length;
    }
    if (maxCols === 0) maxCols = 1;

    var headerRow = rows[0];
    var bodyRows = [];
    for (var r = 1; r < rows.length; r++) {
      if (!q) {
        bodyRows.push({num: r + 1, cells: rows[r]});
      } else {
        var hit = false;
        for (var c = 0; c < rows[r].length; c++) {
          if (String(rows[r][c] || '').toLowerCase().indexOf(q) >= 0) { hit = true; break; }
        }
        if (hit) bodyRows.push({num: r + 1, cells: rows[r]});
      }
    }

    var table = document.createElement('table');
    var thead = document.createElement('thead');
    var htr = document.createElement('tr');
    var corner = document.createElement('th');
    corner.className = 'rownum';
    corner.textContent = '1';
    htr.appendChild(corner);
    for (var c = 0; c < maxCols; c++) {
      var th = document.createElement('th');
      fillCell(th, (c < headerRow.length && headerRow[c] !== '') ? headerRow[c] : ('列 ' + (c + 1)));
      htr.appendChild(th);
    }
    thead.appendChild(htr);
    table.appendChild(thead);

    var tbody = document.createElement('tbody');
    var frag = document.createDocumentFragment();
    for (var b = 0; b < bodyRows.length; b++) {
      var item = bodyRows[b];
      var tr = document.createElement('tr');
      var numTd = document.createElement('td');
      numTd.className = 'rownum';
      numTd.textContent = String(item.num);
      tr.appendChild(numTd);
      for (var c = 0; c < maxCols; c++) {
        var td = document.createElement('td');
        fillCell(td, c < item.cells.length ? item.cells[c] : '');
        tr.appendChild(td);
      }
      frag.appendChild(tr);
    }
    tbody.appendChild(frag);
    table.appendChild(tbody);
    wrapEl.appendChild(table);

    var suffix = sh.total > rows.length ? ('（共 ' + sh.total + ' 行，已显示前 ' + rows.length + ' 行）') : '';
    metaEl.textContent = (bodyRows.length + 1) + ' 行 · ' + maxCols + ' 列' + suffix + (isRedacted ? ' · 点击脱敏令牌可查原文' : '');
  }

  filterEl.addEventListener('input', renderGrid);
  renderTabs();
  renderGrid();
})();
</script>
</body>
</html>`, html.EscapeString(title), fallbackBanner, safeJSON, tokMapJSON, isRedacted)
}

func buildMediaPlayerHTML(name, sizeText, rawURL string, isAudio bool) string {
	safeName := html.EscapeString(name)
	safeSize := html.EscapeString(sizeText)
	safeURL := html.EscapeString(rawURL)
	playerTag := fmt.Sprintf(`<video controls preload="metadata" src="%s"></video>`, safeURL)
	badge := "视频播放"
	if isAudio {
		playerTag = fmt.Sprintf(`<audio controls preload="metadata" src="%s"></audio>`, safeURL)
		badge = "音频播放"
	}
	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" />
<title>%s</title>
<style>
  html, body { margin: 0; padding: 0; height: 100%%; background: #EFECE6; color: #1C1917; font-family: "Noto Sans SC", "Segoe UI Variable Text", "Microsoft YaHei UI", sans-serif; }
  body { display: flex; flex-direction: column; align-items: center; justify-content: center; padding: 28px; box-sizing: border-box; gap: 16px; }
  .card { width: 100%%; max-width: 920px; background: #FFFFFF; border: 1px solid #E2DDD3; border-radius: 10px; padding: 20px; display: flex; flex-direction: column; align-items: center; gap: 14px; box-shadow: 0 2px 10px rgba(28, 25, 23, 0.05); }
  .meta { width: 100%%; display: flex; align-items: center; gap: 8px; }
  .badge { font-size: 11px; font-weight: 600; color: #8C4A12; background: #FDF6EA; border: 1px solid #E6C694; padding: 2px 8px; border-radius: 4px; }
  .title { font-size: 14px; font-weight: 600; color: #1C1917; flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .size { font-size: 12px; color: #736C65; font-family: "JetBrainsMono NF", "Cascadia Mono", Consolas, monospace; }
  video { width: 100%%; max-height: 70vh; border-radius: 6px; background: #09090B; outline: none; }
  audio { width: 100%%; outline: none; }
</style>
</head>
<body>
  <div class="card">
    <div class="meta">
      <span class="badge">%s</span>
      <span class="title">%s</span>
      <span class="size">%s</span>
    </div>
    %s
  </div>
</body>
</html>`, safeName, badge, safeName, safeSize, playerTag)
}
