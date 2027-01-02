package notepadui

import (
	"path/filepath"
	"strings"
	"unicode/utf8"

	"fancun/internal/mygoui"
	"fancun/internal/notepad"

	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/syntax"
)

const maxSemanticURLScanBytes = 4 * 1024 * 1024

// tabEditor owns an isolated per-tab rope Buffer and primary editor State,
// giving every tab independent undo/redo history, undo-to-clean Modified() tracking,
// URL SemanticToken highlighting, and Ctrl/Cmd+Click link navigation.
type tabEditor struct {
	tabID         string
	buf           *editor.Buffer
	state         *editor.State
	offEdit       func()
	restoredDirty bool // true if restored already dirty from SQLite before any local edit
	metaDirty     bool // true if encoding or EOL was modified without saving yet
	syncing       bool // guards programmatic Reset() calls from triggering edit callbacks
	urls          []notepad.URLMatch
}

func (te *tabEditor) isDirty() bool {
	if te == nil || te.buf == nil {
		return false
	}
	return te.restoredDirty || te.metaDirty || te.buf.Modified()
}

func (te *tabEditor) markSaved() {
	if te == nil || te.buf == nil {
		return
	}
	te.buf.MarkSaved()
	te.restoredDirty = false
	te.metaDirty = false
}

func (te *tabEditor) close() {
	if te == nil {
		return
	}
	if te.offEdit != nil {
		te.offEdit()
		te.offEdit = nil
	}
}

// resolveEditorLanguage maps Notepad language IDs and filenames to mygo's 35+ native ui/syntax languages.
func resolveEditorLanguage(filePath string, lang notepad.Language) *syntax.Language {
	ext := strings.ToLower(strings.TrimSpace(filepath.Ext(filePath)))
	switch lang {
	case notepad.LangJSON:
		return syntax.LanguageNamed("json")
	case notepad.LangSQL:
		return syntax.LanguageNamed("sql")
	case notepad.LangMarkdown:
		return syntax.LanguageNamed("markdown")
	case notepad.LangHTML:
		return syntax.LanguageNamed("html")
	case notepad.LangXML:
		return syntax.LanguageNamed("xml")
	case notepad.LangYAML:
		return syntax.LanguageNamed("yaml")
	case notepad.LangPython:
		return syntax.LanguageNamed("python")
	case notepad.LangGo:
		return syntax.LanguageNamed("go")
	case notepad.LangJS:
		if ext == ".ts" || ext == ".tsx" || ext == ".mts" || ext == ".cts" || ext == ".jsx" {
			if byPath := syntax.LanguageFor(filePath); byPath != nil {
				return byPath
			}
		}
		return syntax.LanguageNamed("javascript")
	case notepad.LangShell:
		if filePath != "" {
			if byPath := syntax.LanguageFor(filePath); byPath != nil {
				return byPath
			}
		}
		if l := syntax.LanguageNamed("bash"); l != nil {
			return l
		}
		return syntax.LanguageNamed("shell")
	case notepad.LangINI:
		if filePath != "" {
			if byPath := syntax.LanguageFor(filePath); byPath != nil {
				return byPath
			}
		}
		if l := syntax.LanguageNamed("ini"); l != nil {
			return l
		}
		return syntax.LanguageNamed("toml")
	default:
		// For plain-text tabs with a specific code extension (e.g. .rs, .cpp, .java, .css, .rb, .swift),
		// automatically unlock ui/syntax's 35+ built-in languages!
		if filePath != "" && ext != "" && ext != ".txt" && ext != ".log" && ext != ".csv" {
			return syntax.LanguageFor(filePath)
		}
		return nil
	}
}

func (c *controller) newEditorState(buf *editor.Buffer, softWrap bool, label string, te *tabEditor) *editor.State {
	dark := c.isDarkModeFor(c.themeSig.Peek())
	fontSize := c.fontSizeSig.Peek()
	st := &editor.State{
		Buffer:        buf,
		Font:          editor.Font{Family: mygoui.MonoFont, Size: fontSize},
		LineHeight:    1.55,
		TabSize:       4,
		Indent:        editor.IndentAuto,
		SoftWrap:      softWrap,
		LineNumbers:   editor.LineNumbersOn,
		GutterDigits:  3,
		BracketColors: true,
		SmoothCaret:   true,
		Theme:         buildEditorTheme(dark),
		Label:         label,
		OnDefinition: func(offset int) {
			if url := te.urlAtByteOffset(offset); url != "" {
				c.openExternalURL(url)
			}
		},
	}
	return st
}

func (te *tabEditor) urlAtByteOffset(offset int) string {
	if te == nil {
		return ""
	}
	for _, u := range te.urls {
		if offset >= u.StartByte && offset <= u.EndByte {
			return u.URL
		}
	}
	if te.buf != nil && te.buf.Len() <= maxSemanticURLScanBytes {
		return notepad.ExtractURLAtByteOffset(te.buf.String(), offset)
	}
	return ""
}

func computeURLSemanticTokens(text string) ([]notepad.URLMatch, []editor.SemanticToken) {
	if len(text) == 0 || len(text) > maxSemanticURLScanBytes {
		return nil, nil
	}
	urls := notepad.FindURLRanges(text)
	if len(urls) == 0 {
		return nil, nil
	}
	tokens := make([]editor.SemanticToken, len(urls))
	for i, u := range urls {
		tokens[i] = editor.SemanticToken{
			Start: u.StartByte,
			End:   u.EndByte,
			Kind:  editor.TokenLink,
		}
	}
	return urls, tokens
}

func (c *controller) ensureTabEditor(tab notepad.Tab) *tabEditor {
	if tab.ID == "" || tab.Large {
		return nil
	}
	c.mu.Lock()
	te, ok := c.editors[tab.ID]
	c.mu.Unlock()

	lang := resolveEditorLanguage(tab.FilePath, tab.Language)
	if ok && te != nil {
		if te.buf.Language() != lang {
			te.buf.SetLanguage(lang)
			te.state.Refresh()
		}
		if te.state.SoftWrap != tab.WordWrap {
			te.state.SoftWrap = tab.WordWrap
			te.state.Refresh()
		}
		return te
	}

	buf := editor.NewBuffer(tab.Content)
	buf.SetLanguage(lang)
	buf.MarkSaved()

	te = &tabEditor{
		tabID:         tab.ID,
		buf:           buf,
		restoredDirty: tab.Dirty,
	}
	te.state = c.newEditorState(buf, tab.WordWrap, "记事本代码编辑器", te)

	urls, tokens := computeURLSemanticTokens(tab.Content)
	te.urls = urls
	te.state.SemanticTokens = tokens

	if tab.CaretRune > 0 {
		byteOff := runeOffsetToByteOffset(tab.Content, tab.CaretRune)
		te.state.SetSelections(editor.Selection{Anchor: byteOff, Head: byteOff})
	}

	tabID := tab.ID
	te.offEdit = buf.OnEdit(func(_, next editor.Snapshot, _ []editor.Change) {
		c.mu.Lock()
		syncing := te.syncing
		c.mu.Unlock()
		if syncing {
			return
		}
		text := next.String()
		bufMod := buf.Modified()
		c.postUI(func() {
			c.onTabBufferEditedUI(tabID, text, bufMod)
		})
	})

	c.mu.Lock()
	c.editors[tab.ID] = te
	c.mu.Unlock()
	return te
}

func (c *controller) syncTabEditorFromServiceUI(tab notepad.Tab) *tabEditor {
	if tab.ID == "" || tab.Large {
		return nil
	}
	c.mu.Lock()
	te, exists := c.editors[tab.ID]
	c.mu.Unlock()
	if !exists || te == nil {
		return c.ensureTabEditor(tab)
	}

	lang := resolveEditorLanguage(tab.FilePath, tab.Language)
	if te.buf.Language() != lang {
		te.buf.SetLanguage(lang)
	}
	te.state.SoftWrap = tab.WordWrap

	if te.buf.String() != tab.Content {
		c.mu.Lock()
		te.syncing = true
		c.mu.Unlock()
		te.buf.Reset(tab.Content)
		te.buf.MarkSaved()
		te.restoredDirty = tab.Dirty
		te.metaDirty = false
		c.mu.Lock()
		te.syncing = false
		c.mu.Unlock()

		urls, tokens := computeURLSemanticTokens(tab.Content)
		te.urls = urls
		te.state.SemanticTokens = tokens
	} else if !tab.Dirty && te.isDirty() {
		te.markSaved()
	}
	te.state.Refresh()
	c.syncSplitEditorTokensFor(tab.ID, te)
	return te
}

func (c *controller) replaceTabBufferContentUndoableUI(tabID, newContent string) {
	c.mu.Lock()
	te := c.editors[tabID]
	c.mu.Unlock()
	if te == nil || te.buf == nil {
		return
	}
	if te.buf.String() == newContent {
		return
	}
	te.buf.Edit(editor.Edit{Start: 0, End: te.buf.Len(), Text: newContent})
}

func (c *controller) onTabBufferEditedUI(tabID, text string, bufMod bool) {
	c.mu.Lock()
	te := c.editors[tabID]
	c.mu.Unlock()
	if te == nil {
		return
	}

	urls, tokens := computeURLSemanticTokens(text)
	te.urls = urls
	te.state.SemanticTokens = tokens
	te.state.Refresh()
	c.syncSplitEditorTokensFor(tabID, te)

	dirty := te.restoredDirty || te.metaDirty || bufMod

	if c.deps.Notepad != nil {
		updated, changed := c.deps.Notepad.SyncContent(tabID, text, dirty)
		if changed {
			c.replaceTabInCacheUI(updated)
		} else {
			// Still keep cached Dirty aligned if only local flag changed.
			c.updateTabDirtyInCacheUI(tabID, dirty, text)
		}
	}

	if tabID == c.activeTabIDSig.Peek() {
		c.activeContentSig.Set(text)
		c.editorVerSig.Set(c.editorVerSig.Peek() + 1)
	}
	c.updateWindowTitleAndEdited()
}

func (c *controller) syncSplitEditorTokensFor(tabID string, te *tabEditor) {
	c.mu.Lock()
	splitSt := c.splitEdState
	splitID := c.splitEdTabID
	c.mu.Unlock()
	if splitSt != nil && splitID == tabID && te != nil {
		splitSt.SemanticTokens = te.state.SemanticTokens
		splitSt.SoftWrap = te.state.SoftWrap
		splitSt.Refresh()
	}
}

func (c *controller) ensureSplitEditorState(tab notepad.Tab) *editor.State {
	te := c.ensureTabEditor(tab)
	if te == nil {
		return nil
	}
	c.mu.Lock()
	if c.splitEdState != nil && c.splitEdTabID == tab.ID && c.splitEdState.Buffer == te.buf {
		st := c.splitEdState
		c.mu.Unlock()
		return st
	}
	c.mu.Unlock()

	st := c.newEditorState(te.buf, tab.WordWrap, "分栏代码编辑器", te)
	st.SemanticTokens = te.state.SemanticTokens

	c.mu.Lock()
	c.splitEdState = st
	c.splitEdTabID = tab.ID
	c.mu.Unlock()
	return st
}

func (c *controller) refreshAllEditorStyles(dark bool) {
	edTheme := buildEditorTheme(dark)
	fontSize := c.fontSizeSig.Peek()

	c.mu.Lock()
	states := make([]*editor.State, 0, len(c.editors)+1)
	for _, te := range c.editors {
		if te != nil && te.state != nil {
			states = append(states, te.state)
		}
	}
	if c.splitEdState != nil {
		states = append(states, c.splitEdState)
	}
	c.mu.Unlock()

	for _, st := range states {
		st.Theme = edTheme
		st.Font = editor.Font{Family: mygoui.MonoFont, Size: fontSize}
		st.Refresh()
	}
}

func (c *controller) pruneClosedTabEditors(liveIDs map[string]bool) {
	c.mu.Lock()
	var stale []*tabEditor
	for id, te := range c.editors {
		if !liveIDs[id] {
			stale = append(stale, te)
			delete(c.editors, id)
		}
	}
	if c.splitEdTabID != "" && !liveIDs[c.splitEdTabID] {
		c.splitEdTabID = ""
		c.splitEdState = nil
	}
	c.mu.Unlock()
	for _, te := range stale {
		te.close()
	}
}

func (c *controller) activeEditorState() *editor.State {
	id := c.activeTabIDSig.Peek()
	c.mu.Lock()
	te := c.editors[id]
	c.mu.Unlock()
	if te == nil {
		return nil
	}
	return te.state
}

func (c *controller) tabEditorFor(id string) *tabEditor {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.editors[id]
}

// toggleMarkdownTaskLine flips `- [ ]` <-> `- [x]` on the given 1-based Markdown line
// directly inside buf so the toggle is undoable and updates both editor and preview instantaneously.
func toggleMarkdownTaskLine(buf *editor.Buffer, line1Based int, checked bool) bool {
	if buf == nil || line1Based < 1 {
		return false
	}
	snap := buf.Snapshot()
	lineIdx := line1Based - 1
	if lineIdx >= snap.LineCount() {
		return false
	}
	lineText := snap.Line(lineIdx)
	lineStart := snap.LineStart(lineIdx)

	// Skip leading whitespace, optional blockquote markers ('>'), and list bullet/number.
	i := 0
	for i < len(lineText) {
		ch := lineText[i]
		if ch == ' ' || ch == '\t' || ch == '>' {
			i++
			continue
		}
		break
	}
	if i >= len(lineText) {
		return false
	}
	switch lineText[i] {
	case '-', '*', '+':
		i++
	default:
		// Ordered list marker like "1. " or "1) "
		start := i
		for i < len(lineText) && lineText[i] >= '0' && lineText[i] <= '9' {
			i++
		}
		if i == start || i >= len(lineText) || (lineText[i] != '.' && lineText[i] != ')') {
			return false
		}
		i++
	}
	for i < len(lineText) && (lineText[i] == ' ' || lineText[i] == '\t') {
		i++
	}
	if i+2 >= len(lineText) || lineText[i] != '[' || lineText[i+2] != ']' {
		return false
	}
	cur := lineText[i+1]
	if cur != ' ' && cur != 'x' && cur != 'X' {
		return false
	}
	mark := " "
	if checked {
		mark = "x"
	}
	buf.Edit(editor.Edit{
		Start: lineStart + i + 1,
		End:   lineStart + i + 2,
		Text:  mark,
	})
	return true
}

func runeOffsetToByteOffset(s string, runeOff int) int {
	if runeOff <= 0 {
		return 0
	}
	count := 0
	for i := range s {
		if count >= runeOff {
			return i
		}
		count++
	}
	return len(s)
}

func byteOffsetToRuneOffset(s string, byteOff int) int {
	if byteOff <= 0 {
		return 0
	}
	if byteOff > len(s) {
		byteOff = len(s)
	}
	return utf8.RuneCountInString(s[:byteOff])
}
