package notepad

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fancun/internal/appdb"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

const (
	maxRecentFiles    = 30
	autoSaveDelay     = 350 * time.Millisecond
	notepadSchemaName = "notepad_v2"
	DefaultFontSize   = float32(13.5)
	MinFontSize       = float32(9.0)
	MaxFontSize       = float32(36.0)
)

type Tab struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	FilePath   string   `json:"filePath,omitempty"`
	Content    string   `json:"content"`
	Encoding   Encoding `json:"encoding"`
	EOL        EOL      `json:"eol"`
	Language   Language `json:"language"`
	ViewMode   ViewMode `json:"viewMode"`
	WordWrap   bool     `json:"wordWrap"`
	Pinned     bool     `json:"pinned,omitempty"`
	WindowID   string   `json:"windowId,omitempty"`
	Dirty      bool     `json:"dirty"`
	Large      bool     `json:"large,omitempty"`
	FileSize   int64    `json:"fileSize,omitempty"`
	CaretRune  int      `json:"caretRune"`
	ScrollY    float32  `json:"scrollY"`
	ScrollLine int      `json:"scrollLine,omitempty"`
	OrderIndex int      `json:"orderIndex"`
	UpdatedAt  int64    `json:"updatedAt"`
}

type RecentFile struct {
	Path       string `json:"path"`
	Title      string `json:"title"`
	LastOpened int64  `json:"lastOpened"`
}

type Theme string

const (
	ThemeGitHubLight Theme = "github-light"
	ThemeGitHubDark  Theme = "github-dark"
	ThemeFollowApp   Theme = "follow-app"
)

func NormalizeTheme(t Theme) Theme {
	switch Theme(strings.ToLower(strings.TrimSpace(string(t)))) {
	case ThemeGitHubDark:
		return ThemeGitHubDark
	case ThemeFollowApp:
		return ThemeFollowApp
	default:
		return ThemeGitHubLight
	}
}

func (t Theme) Label() string {
	switch NormalizeTheme(t) {
	case ThemeGitHubDark:
		return "GitHub 暗色"
	case ThemeFollowApp:
		return "跟随方寸"
	default:
		return "GitHub 亮色"
	}
}

type SessionSnapshot struct {
	Tabs            []Tab        `json:"tabs"`
	ActiveTabID     string       `json:"activeTabId"`
	NextNewIndex    int          `json:"nextNewIndex"`
	FontSize        float32      `json:"fontSize"`
	Theme           Theme        `json:"theme"`
	DefaultWordWrap bool         `json:"defaultWordWrap"`
	DefaultEOL      EOL          `json:"defaultEol"`
	CanReopenClosed bool         `json:"canReopenClosed"`
	RecentFiles     []RecentFile `json:"recentFiles"`
	LastError       string       `json:"lastError,omitempty"`
}

type Service struct {
	mu              sync.Mutex
	storePath       string
	largeThreshold  int64
	tabs            []Tab
	activeTabID     string
	nextNewIndex    int
	fontSize        float32
	theme           Theme
	defaultWordWrap bool
	defaultEOL      EOL
	recentFiles     []RecentFile
	closedTabs      []Tab
	lastError       string

	largeDocs       map[string]*LargeDoc
	onChange        func()
	listeners       map[int]func()
	nextListenerID  int

	dirtyTabs map[string]bool
	metaDirty bool
	saveTimer *time.Timer
	seq       int64
}

func NewService() *Service {
	return NewServiceWithPath(defaultStorePath())
}

func NewServiceWithPath(path string) *Service {
	s := &Service{
		storePath:       strings.TrimSpace(path),
		largeThreshold:  LargeFileThresholdBytes,
		nextNewIndex:    1,
		fontSize:        DefaultFontSize,
		theme:           ThemeGitHubLight,
		defaultWordWrap: true,
		defaultEOL:      EOLCRLF,
		largeDocs:       make(map[string]*LargeDoc),
		listeners:       make(map[int]func()),
		dirtyTabs:       make(map[string]bool),
	}
	s.loadLocked()
	if len(s.tabs) == 0 {
		s.createNewTabLocked()
		s.persistAllLocked()
	} else if s.findTabIndexLocked(s.activeTabID) < 0 {
		s.activeTabID = s.tabs[0].ID
	}
	return s
}

func (s *Service) SetOnChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// AddOnChange registers a change listener and returns an unsubscribe function.
func (s *Service) AddOnChange(fn func()) func() {
	if fn == nil {
		return func() {}
	}
	s.mu.Lock()
	if s.listeners == nil {
		s.listeners = make(map[int]func())
	}
	s.nextListenerID++
	id := s.nextListenerID
	s.listeners[id] = fn
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.listeners, id)
		s.mu.Unlock()
	}
}

func (s *Service) emitChange() {
	s.mu.Lock()
	cb := s.onChange
	var cbs []func()
	for _, fn := range s.listeners {
		cbs = append(cbs, fn)
	}
	s.mu.Unlock()
	if cb != nil {
		cb()
	}
	for _, fn := range cbs {
		fn()
	}
}

func defaultStorePath() string {
	if dir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(dir) != "" {
		return filepath.Join(dir, "Fancun", "notepad.json")
	}
	return "notepad.json"
}

func ensureSchema(conn *sqlite.Conn) error {
	if err := sqlitex.ExecScript(conn, `
CREATE TABLE IF NOT EXISTS notepad_tabs (
  id TEXT PRIMARY KEY,
  title TEXT NOT NULL,
  file_path TEXT NOT NULL DEFAULT '',
  content TEXT NOT NULL DEFAULT '',
  encoding TEXT NOT NULL DEFAULT 'UTF-8',
  eol TEXT NOT NULL DEFAULT 'CRLF',
  language TEXT NOT NULL DEFAULT 'text',
  view_mode TEXT NOT NULL DEFAULT 'edit',
  word_wrap INTEGER NOT NULL DEFAULT 1,
  pinned INTEGER NOT NULL DEFAULT 0,
  dirty INTEGER NOT NULL DEFAULT 0,
  large INTEGER NOT NULL DEFAULT 0,
  file_size INTEGER NOT NULL DEFAULT 0,
  caret_rune INTEGER NOT NULL DEFAULT 0,
  scroll_y REAL NOT NULL DEFAULT 0,
  scroll_line INTEGER NOT NULL DEFAULT 0,
  order_index INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS notepad_meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS notepad_recent (
  path TEXT PRIMARY KEY,
  title TEXT NOT NULL,
  last_opened INTEGER NOT NULL
);
`); err != nil {
		return err
	}
	cols := map[string]bool{}
	if err := sqlitex.Execute(conn, `PRAGMA table_info(notepad_tabs);`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			cols[strings.ToLower(stmt.ColumnText(1))] = true
			return nil
		},
	}); err != nil {
		return err
	}
	for _, alter := range []struct {
		col string
		sql string
	}{
		{"large", `ALTER TABLE notepad_tabs ADD COLUMN large INTEGER NOT NULL DEFAULT 0;`},
		{"file_size", `ALTER TABLE notepad_tabs ADD COLUMN file_size INTEGER NOT NULL DEFAULT 0;`},
		{"scroll_line", `ALTER TABLE notepad_tabs ADD COLUMN scroll_line INTEGER NOT NULL DEFAULT 0;`},
		{"pinned", `ALTER TABLE notepad_tabs ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0;`},
	} {
		if !cols[alter.col] {
			if err := sqlitex.Execute(conn, alter.sql, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) Snapshot() SessionSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	tabs := make([]Tab, len(s.tabs))
	copy(tabs, s.tabs)
	recent := make([]RecentFile, len(s.recentFiles))
	copy(recent, s.recentFiles)
	return SessionSnapshot{
		Tabs:            tabs,
		ActiveTabID:     s.activeTabID,
		NextNewIndex:    s.nextNewIndex,
		FontSize:        s.fontSize,
		Theme:           NormalizeTheme(s.theme),
		DefaultWordWrap: s.defaultWordWrap,
		DefaultEOL:      s.defaultEOL,
		CanReopenClosed: len(s.closedTabs) > 0,
		RecentFiles:     recent,
		LastError:       s.lastError,
	}
}

func (s *Service) Theme() Theme {
	s.mu.Lock()
	defer s.mu.Unlock()
	return NormalizeTheme(s.theme)
}

func (s *Service) SetTheme(t Theme) Theme {
	norm := NormalizeTheme(t)
	changed := false
	s.mu.Lock()
	if s.theme != norm {
		s.theme = norm
		s.metaDirty = true
		s.scheduleAutoSaveLocked()
		changed = true
	}
	s.mu.Unlock()
	if changed {
		s.emitChange()
	}
	return norm
}

func (s *Service) SetDefaultWordWrap(wrap bool) {
	s.mu.Lock()
	if s.defaultWordWrap != wrap {
		s.defaultWordWrap = wrap
		s.metaDirty = true
		s.scheduleAutoSaveLocked()
	}
	s.mu.Unlock()
}

func (s *Service) SetDefaultEOL(eol EOL) {
	eol = NormalizeEOL(eol)
	if eol == EOLMixed {
		eol = EOLCRLF
	}
	s.mu.Lock()
	if s.defaultEOL != eol {
		s.defaultEOL = eol
		s.metaDirty = true
		s.scheduleAutoSaveLocked()
	}
	s.mu.Unlock()
}

// SetLargeFileThreshold overrides the size threshold (in bytes) above which OpenFile uses LargeDoc.
// Values <= 0 restore LargeFileThresholdBytes.
func (s *Service) SetLargeFileThreshold(bytes int64) {
	s.mu.Lock()
	if bytes <= 0 {
		s.largeThreshold = LargeFileThresholdBytes
	} else {
		s.largeThreshold = bytes
	}
	s.mu.Unlock()
}

func ClampFontSize(size float32) float32 {
	if size <= 0 {
		return DefaultFontSize
	}
	if size < MinFontSize {
		return MinFontSize
	}
	if size > MaxFontSize {
		return MaxFontSize
	}
	return size
}

func (s *Service) FontSize() float32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ClampFontSize(s.fontSize)
}

func (s *Service) SetFontSize(size float32) float32 {
	clamped := ClampFontSize(size)
	s.mu.Lock()
	if s.fontSize != clamped {
		s.fontSize = clamped
		s.metaDirty = true
		s.scheduleAutoSaveLocked()
	}
	s.mu.Unlock()
	return clamped
}

func (s *Service) ActiveTab() (Tab, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(s.activeTabID)
	if idx < 0 {
		return Tab{}, false
	}
	return s.tabs[idx], true
}

func (s *Service) NewTab() Tab {
	return s.NewTabInWindow("")
}

func (s *Service) NewTabInWindow(windowID string) Tab {
	s.mu.Lock()
	tab := s.createNewTabInWindowLocked(windowID)
	s.persistAllLocked()
	s.mu.Unlock()
	s.emitChange()
	return tab
}

func (s *Service) createNewTabLocked() Tab {
	return s.createNewTabInWindowLocked("")
}

func (s *Service) createNewTabInWindowLocked(windowID string) Tab {
	n := s.allocateNewNumberLocked()
	s.seq++
	id := fmt.Sprintf("tab-%d-%d", time.Now().UnixNano(), s.seq)
	tab := Tab{
		ID:         id,
		Title:      fmt.Sprintf("new %d", n),
		Encoding:   EncodingUTF8,
		EOL:        NormalizeEOL(s.defaultEOL),
		Language:   LangText,
		ViewMode:   ViewEdit,
		WordWrap:   s.defaultWordWrap,
		WindowID:   windowID,
		OrderIndex: len(s.tabs),
		UpdatedAt:  time.Now().UnixMilli(),
	}
	s.tabs = append(s.tabs, tab)
	if windowID == "" {
		s.activeTabID = tab.ID
	}
	return tab
}

func (s *Service) allocateNewNumberLocked() int {
	used := make(map[int]bool, len(s.tabs))
	for _, tab := range s.tabs {
		if tab.FilePath == "" && strings.HasPrefix(tab.Title, "new ") {
			if n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(tab.Title, "new "))); err == nil && n > 0 {
				used[n] = true
			}
		}
	}
	if s.nextNewIndex < 1 {
		s.nextNewIndex = 1
	}
	candidate := s.nextNewIndex
	for used[candidate] {
		candidate++
	}
	s.nextNewIndex = candidate + 1
	return candidate
}

func (s *Service) SelectTab(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.findTabIndexLocked(id) < 0 {
		return false
	}
	if s.activeTabID == id {
		return true
	}
	s.activeTabID = id
	s.metaDirty = true
	s.scheduleAutoSaveLocked()
	return true
}

func (s *Service) CloseTab(id string) Tab {
	s.mu.Lock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		if len(s.tabs) == 0 {
			tab := s.createNewTabLocked()
			s.persistAllLocked()
			s.mu.Unlock()
			s.emitChange()
			return tab
		}
		res := s.tabs[0]
		s.mu.Unlock()
		return res
	}
	closed := s.tabs[idx]
	winID := closed.WindowID
	if closed.FilePath != "" || strings.TrimSpace(closed.Content) != "" {
		s.pushClosedTabLocked(closed)
	}
	if doc := s.largeDocs[id]; doc != nil {
		delete(s.largeDocs, id)
		_ = doc.Close()
	}
	s.tabs = append(s.tabs[:idx], s.tabs[idx+1:]...)
	delete(s.dirtyTabs, id)
	s.reindexOrderLocked()

	// Ensure main window always has at least one tab.
	if winID == "" && s.countTabsInWindowLocked("") == 0 {
		tab := s.createNewTabLocked()
		s.persistAllLocked()
		s.mu.Unlock()
		s.emitChange()
		return tab
	}
	if s.activeTabID == id {
		s.activeTabID = s.pickFallbackActiveLocked("", idx)
	}
	s.persistAllLocked()
	var res Tab
	if activeIdx := s.findTabIndexLocked(s.activeTabID); activeIdx >= 0 {
		res = s.tabs[activeIdx]
	} else if len(s.tabs) > 0 {
		res = s.tabs[0]
	}
	s.mu.Unlock()
	s.emitChange()
	return res
}

func (s *Service) pushClosedTabLocked(tab Tab) {
	tab.WindowID = ""
	tab.Pinned = false
	s.closedTabs = append(s.closedTabs, tab)
	if len(s.closedTabs) > 20 {
		s.closedTabs = s.closedTabs[len(s.closedTabs)-20:]
	}
}

// CloseAllTabs closes every unpinned tab in the main window, records them for ReopenLastClosed,
// releases mmap handles, and ensures at least one tab remains open.
func (s *Service) CloseAllTabs() Tab {
	return s.CloseAllTabsInWindow("")
}

func (s *Service) CloseAllTabsInWindow(windowID string) Tab {
	s.mu.Lock()
	var kept []Tab
	for _, tab := range s.tabs {
		if tab.WindowID != windowID || tab.Pinned {
			kept = append(kept, tab)
			continue
		}
		if tab.FilePath != "" || strings.TrimSpace(tab.Content) != "" {
			s.pushClosedTabLocked(tab)
		}
		if doc := s.largeDocs[tab.ID]; doc != nil {
			_ = doc.Close()
			delete(s.largeDocs, tab.ID)
		}
		delete(s.dirtyTabs, tab.ID)
	}
	s.tabs = kept
	s.reindexOrderLocked()

	var res Tab
	if windowID == "" && s.countTabsInWindowLocked("") == 0 {
		res = s.createNewTabLocked()
	} else {
		if s.findTabIndexLocked(s.activeTabID) < 0 {
			s.activeTabID = s.pickFallbackActiveLocked("", 0)
		}
		if activeIdx := s.findTabIndexLocked(s.activeTabID); activeIdx >= 0 {
			res = s.tabs[activeIdx]
		}
	}
	s.persistAllLocked()
	s.mu.Unlock()
	s.emitChange()
	return res
}

// CloseOtherTabs closes all unpinned tabs in the same window except keepID.
func (s *Service) CloseOtherTabs(keepID string) {
	s.mu.Lock()
	keepIdx := s.findTabIndexLocked(keepID)
	if keepIdx < 0 {
		s.mu.Unlock()
		return
	}
	winID := s.tabs[keepIdx].WindowID
	var kept []Tab
	for _, tab := range s.tabs {
		if tab.WindowID != winID || tab.ID == keepID || tab.Pinned {
			kept = append(kept, tab)
			continue
		}
		if tab.FilePath != "" || strings.TrimSpace(tab.Content) != "" {
			s.pushClosedTabLocked(tab)
		}
		if doc := s.largeDocs[tab.ID]; doc != nil {
			_ = doc.Close()
			delete(s.largeDocs, tab.ID)
		}
		delete(s.dirtyTabs, tab.ID)
	}
	s.tabs = kept
	s.reindexOrderLocked()
	if winID == "" {
		s.activeTabID = keepID
	}
	s.persistAllLocked()
	s.mu.Unlock()
	s.emitChange()
}

// CloseTabsToRight closes all unpinned tabs to the right of anchorID within the same window.
func (s *Service) CloseTabsToRight(anchorID string) {
	s.mu.Lock()
	anchorIdx := s.findTabIndexLocked(anchorID)
	if anchorIdx < 0 {
		s.mu.Unlock()
		return
	}
	winID := s.tabs[anchorIdx].WindowID
	seenAnchor := false
	var kept []Tab
	for _, tab := range s.tabs {
		if tab.WindowID != winID {
			kept = append(kept, tab)
			continue
		}
		if tab.ID == anchorID {
			seenAnchor = true
			kept = append(kept, tab)
			continue
		}
		if !seenAnchor || tab.Pinned {
			kept = append(kept, tab)
			continue
		}
		if tab.FilePath != "" || strings.TrimSpace(tab.Content) != "" {
			s.pushClosedTabLocked(tab)
		}
		if doc := s.largeDocs[tab.ID]; doc != nil {
			_ = doc.Close()
			delete(s.largeDocs, tab.ID)
		}
		delete(s.dirtyTabs, tab.ID)
	}
	s.tabs = kept
	s.reindexOrderLocked()
	if s.findTabIndexLocked(s.activeTabID) < 0 {
		s.activeTabID = s.pickFallbackActiveLocked("", anchorIdx)
	}
	s.persistAllLocked()
	s.mu.Unlock()
	s.emitChange()
}

// TogglePinTab toggles a tab's pinned state and moves it into the pinned/unpinned partition.
func (s *Service) TogglePinTab(id string) (Tab, bool) {
	s.mu.Lock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return Tab{}, false
	}
	next := !s.tabs[idx].Pinned
	s.mu.Unlock()
	return s.SetPinned(id, next)
}

// SetPinned pins or unpins a tab, grouping pinned tabs at the left of their window.
func (s *Service) SetPinned(id string, pinned bool) (Tab, bool) {
	s.mu.Lock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return Tab{}, false
	}
	if s.tabs[idx].Pinned == pinned {
		res := s.tabs[idx]
		s.mu.Unlock()
		return res, true
	}
	tab := s.tabs[idx]
	tab.Pinned = pinned
	tab.UpdatedAt = time.Now().UnixMilli()
	s.tabs = append(s.tabs[:idx], s.tabs[idx+1:]...)

	// Insert right after the last pinned tab in the same window.
	insertAt := 0
	lastPinned := -1
	firstWin := -1
	for i := range s.tabs {
		if s.tabs[i].WindowID == tab.WindowID {
			if firstWin < 0 {
				firstWin = i
			}
			if s.tabs[i].Pinned {
				lastPinned = i
			}
		}
	}
	if lastPinned >= 0 {
		insertAt = lastPinned + 1
	} else if firstWin >= 0 {
		insertAt = firstWin
	} else {
		insertAt = len(s.tabs)
	}
	s.tabs = append(s.tabs, Tab{})
	copy(s.tabs[insertAt+1:], s.tabs[insertAt:])
	s.tabs[insertAt] = tab
	s.reindexOrderLocked()
	s.persistAllLocked()
	s.mu.Unlock()
	s.emitChange()
	return tab, true
}

// MoveTab reorders a tab to toWindowIdx within its window, clamped to its pinned/unpinned group.
func (s *Service) MoveTab(id string, toWindowIdx int) bool {
	s.mu.Lock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return false
	}
	winID := s.tabs[idx].WindowID
	isPinned := s.tabs[idx].Pinned

	// Collect global indices of tabs belonging to this window.
	var winGlobals []int
	fromWinIdx := -1
	pinnedCount := 0
	for i := range s.tabs {
		if s.tabs[i].WindowID == winID {
			if i == idx {
				fromWinIdx = len(winGlobals)
			}
			if s.tabs[i].Pinned {
				pinnedCount++
			}
			winGlobals = append(winGlobals, i)
		}
	}
	if fromWinIdx < 0 || len(winGlobals) <= 1 {
		s.mu.Unlock()
		return false
	}

	minIdx, maxIdx := pinnedCount, len(winGlobals)-1
	if isPinned {
		minIdx, maxIdx = 0, pinnedCount-1
	}
	if toWindowIdx < minIdx {
		toWindowIdx = minIdx
	}
	if toWindowIdx > maxIdx {
		toWindowIdx = maxIdx
	}
	if toWindowIdx == fromWinIdx {
		s.mu.Unlock()
		return false
	}

	// Reorder the window's slice of tabs and write them back into the exact global slots.
	winTabs := make([]Tab, len(winGlobals))
	for i, g := range winGlobals {
		winTabs[i] = s.tabs[g]
	}
	moving := winTabs[fromWinIdx]
	winTabs = append(winTabs[:fromWinIdx], winTabs[fromWinIdx+1:]...)
	winTabs = append(winTabs, Tab{})
	copy(winTabs[toWindowIdx+1:], winTabs[toWindowIdx:])
	winTabs[toWindowIdx] = moving
	for i, g := range winGlobals {
		s.tabs[g] = winTabs[i]
	}
	s.reindexOrderLocked()
	s.persistAllLocked()
	s.mu.Unlock()
	s.emitChange()
	return true
}

// DetachTab moves a tab into a new independent detached window ID.
// If the main window would become empty, a fresh blank tab is created in the main window.
func (s *Service) DetachTab(id string) (string, bool) {
	s.mu.Lock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return "", false
	}
	srcWin := s.tabs[idx].WindowID
	// Don't detach the sole tab of an already detached window.
	if srcWin != "" && s.countTabsInWindowLocked(srcWin) <= 1 {
		s.mu.Unlock()
		return "", false
	}
	s.seq++
	newWinID := fmt.Sprintf("detach-%d-%d", time.Now().UnixNano(), s.seq)
	s.tabs[idx].WindowID = newWinID
	s.tabs[idx].Pinned = false
	if srcWin == "" {
		if s.countTabsInWindowLocked("") == 0 {
			s.createNewTabLocked()
		} else if s.activeTabID == id {
			s.activeTabID = s.pickFallbackActiveLocked("", idx)
		}
	}
	s.reindexOrderLocked()
	s.persistAllLocked()
	s.mu.Unlock()
	s.emitChange()
	return newWinID, true
}

// ReattachTab merges a detached tab back into the main Notepad window.
func (s *Service) ReattachTab(id string) bool {
	return s.MoveTabToWindow(id, "", -1)
}

// MoveTabToWindow transfers tab id into targetWindowID at visual index toWindowIdx
// (-1 appends to the end of its pinned/unpinned group).
func (s *Service) MoveTabToWindow(id string, targetWindowID string, toWindowIdx int) bool {
	s.mu.Lock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return false
	}
	srcWin := s.tabs[idx].WindowID
	if srcWin == targetWindowID {
		s.mu.Unlock()
		if toWindowIdx >= 0 {
			return s.MoveTab(id, toWindowIdx)
		}
		return false
	}

	tab := s.tabs[idx]
	tab.WindowID = targetWindowID
	tab.UpdatedAt = time.Now().UnixMilli()
	s.tabs = append(s.tabs[:idx], s.tabs[idx+1:]...)

	// Collect current tabs in targetWindowID to compute insertion position respecting pinned partition.
	var targetGlobals []int
	pinnedCount := 0
	for i := range s.tabs {
		if s.tabs[i].WindowID == targetWindowID {
			if s.tabs[i].Pinned {
				pinnedCount++
			}
			targetGlobals = append(targetGlobals, i)
		}
	}

	minIdx, maxIdx := pinnedCount, len(targetGlobals)
	if tab.Pinned {
		minIdx, maxIdx = 0, pinnedCount
	}
	if toWindowIdx < 0 || toWindowIdx > maxIdx {
		toWindowIdx = maxIdx
	}
	if toWindowIdx < minIdx {
		toWindowIdx = minIdx
	}

	insertGlobal := len(s.tabs)
	if toWindowIdx < len(targetGlobals) {
		insertGlobal = targetGlobals[toWindowIdx]
	} else if len(targetGlobals) > 0 {
		insertGlobal = targetGlobals[len(targetGlobals)-1] + 1
	}

	s.tabs = append(s.tabs, Tab{})
	copy(s.tabs[insertGlobal+1:], s.tabs[insertGlobal:])
	s.tabs[insertGlobal] = tab

	if targetWindowID == "" {
		s.activeTabID = tab.ID
	}
	if srcWin == "" {
		if s.countTabsInWindowLocked("") == 0 {
			s.createNewTabLocked()
		} else if s.activeTabID == id {
			s.activeTabID = s.pickFallbackActiveLocked("", idx)
		}
	}

	s.reindexOrderLocked()
	s.persistAllLocked()
	s.mu.Unlock()
	s.emitChange()
	return true
}

// CloseWindowTabs closes every tab owned by a detached windowID (called when the detached window closes).
func (s *Service) CloseWindowTabs(windowID string) {
	if windowID == "" {
		return
	}
	s.mu.Lock()
	var kept []Tab
	changed := false
	for _, tab := range s.tabs {
		if tab.WindowID != windowID {
			kept = append(kept, tab)
			continue
		}
		changed = true
		if tab.FilePath != "" || strings.TrimSpace(tab.Content) != "" {
			s.pushClosedTabLocked(tab)
		}
		if doc := s.largeDocs[tab.ID]; doc != nil {
			_ = doc.Close()
			delete(s.largeDocs, tab.ID)
		}
		delete(s.dirtyTabs, tab.ID)
	}
	if !changed {
		s.mu.Unlock()
		return
	}
	s.tabs = kept
	s.reindexOrderLocked()
	s.persistAllLocked()
	s.mu.Unlock()
	s.emitChange()
}

func (s *Service) countTabsInWindowLocked(windowID string) int {
	n := 0
	for i := range s.tabs {
		if s.tabs[i].WindowID == windowID {
			n++
		}
	}
	return n
}

func (s *Service) pickFallbackActiveLocked(windowID string, nearIdx int) string {
	var best string
	for i := range s.tabs {
		if s.tabs[i].WindowID != windowID {
			continue
		}
		best = s.tabs[i].ID
		if i >= nearIdx {
			return best
		}
	}
	return best
}

func (s *Service) reindexOrderLocked() {
	for i := range s.tabs {
		s.tabs[i].OrderIndex = i
	}
}

// ReopenLastClosed restores the most recently closed file or unsaved draft tab (Ctrl+Shift+T).
func (s *Service) ReopenLastClosed() (Tab, bool, error) {
	s.mu.Lock()
	if len(s.closedTabs) == 0 {
		s.mu.Unlock()
		return Tab{}, false, nil
	}
	last := s.closedTabs[len(s.closedTabs)-1]
	s.closedTabs = s.closedTabs[:len(s.closedTabs)-1]
	s.mu.Unlock()

	if last.FilePath != "" {
		tab, err := s.OpenFile(last.FilePath)
		if err != nil {
			return Tab{}, true, err
		}
		return tab, true, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	last.ID = fmt.Sprintf("tab-%d-%d", time.Now().UnixNano(), s.seq)
	last.OrderIndex = len(s.tabs)
	last.UpdatedAt = time.Now().UnixMilli()
	s.tabs = append(s.tabs, last)
	s.activeTabID = last.ID
	s.persistAllLocked()
	return last, true, nil
}

func (s *Service) OpenFile(path string) (Tab, error) {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return Tab{}, errors.New("文件路径为空")
	}
	if abs, err := filepath.Abs(cleanPath); err == nil {
		cleanPath = abs
	}

	info, err := os.Stat(cleanPath)
	if err != nil {
		return Tab{}, err
	}
	if info.IsDir() {
		return Tab{}, errors.New("不能打开目录")
	}

	s.mu.Lock()
	threshold := s.largeThreshold
	s.mu.Unlock()
	if threshold <= 0 {
		threshold = LargeFileThresholdBytes
	}

	if info.Size() > threshold {
		return s.openLargeFile(cleanPath, info.Size())
	}

	raw, err := os.ReadFile(cleanPath)
	if err != nil {
		return Tab{}, err
	}
	text, enc, eol := DetectAndDecode(raw)
	lang := DetectLanguage(cleanPath, text)

	s.mu.Lock()
	defer s.mu.Unlock()

	if existingIdx := s.findTabByPathLocked(cleanPath); existingIdx >= 0 {
		tab := &s.tabs[existingIdx]
		if !tab.Dirty {
			tab.Content = text
			tab.Encoding = enc
			tab.EOL = eol
			tab.Language = lang
			tab.Large = false
			tab.FileSize = info.Size()
			tab.UpdatedAt = time.Now().UnixMilli()
		}
		s.activeTabID = tab.ID
		s.recordRecentLocked(cleanPath)
		s.persistAllLocked()
		res := *tab
		s.mu.Unlock()
		s.emitChange()
		s.mu.Lock()
		return res, nil
	}

	// Replace a single pristine empty "new N" tab so opening a file feels effortless like Notepad++.
	if len(s.tabs) == 1 && s.tabs[0].FilePath == "" && s.tabs[0].Content == "" && !s.tabs[0].Dirty {
		tab := &s.tabs[0]
		tab.Title = filepath.Base(cleanPath)
		tab.FilePath = cleanPath
		tab.Content = text
		tab.Encoding = enc
		tab.EOL = eol
		tab.Language = lang
		tab.ViewMode = defaultViewModeForLanguage(lang)
		tab.Dirty = false
		tab.Large = false
		tab.FileSize = info.Size()
		tab.CaretRune = 0
		tab.ScrollY = 0
		tab.ScrollLine = 0
		tab.UpdatedAt = time.Now().UnixMilli()
		s.activeTabID = tab.ID
		s.recordRecentLocked(cleanPath)
		s.persistAllLocked()
		res := *tab
		s.mu.Unlock()
		s.emitChange()
		s.mu.Lock()
		return res, nil
	}

	s.seq++
	tab := Tab{
		ID:         fmt.Sprintf("tab-%d-%d", time.Now().UnixNano(), s.seq),
		Title:      filepath.Base(cleanPath),
		FilePath:   cleanPath,
		Content:    text,
		Encoding:   enc,
		EOL:        eol,
		Language:   lang,
		ViewMode:   defaultViewModeForLanguage(lang),
		WordWrap:   s.defaultWordWrap,
		Dirty:      false,
		Large:      false,
		FileSize:   info.Size(),
		OrderIndex: len(s.tabs),
		UpdatedAt:  time.Now().UnixMilli(),
	}
	s.tabs = append(s.tabs, tab)
	s.activeTabID = tab.ID
	s.recordRecentLocked(cleanPath)
	s.persistAllLocked()
	s.mu.Unlock()
	s.emitChange()
	s.mu.Lock()
	return tab, nil
}

func (s *Service) openLargeFile(cleanPath string, fileSize int64) (Tab, error) {
	doc, err := OpenLargeDoc(cleanPath, s.emitChange)
	if err != nil {
		return Tab{}, err
	}
	lang := DetectLanguage(cleanPath, doc.SampleHead(8192))

	s.mu.Lock()
	defer s.mu.Unlock()

	if existingIdx := s.findTabByPathLocked(cleanPath); existingIdx >= 0 {
		tab := &s.tabs[existingIdx]
		if old := s.largeDocs[tab.ID]; old != nil {
			_ = doc.Close()
		} else {
			s.largeDocs[tab.ID] = doc
		}
		tab.Large = true
		tab.FileSize = fileSize
		tab.Content = ""
		tab.Encoding = s.largeDocs[tab.ID].Encoding()
		tab.EOL = s.largeDocs[tab.ID].EOL()
		tab.Language = lang
		tab.UpdatedAt = time.Now().UnixMilli()
		s.activeTabID = tab.ID
		s.recordRecentLocked(cleanPath)
		s.persistAllLocked()
		res := *tab
		s.mu.Unlock()
		s.emitChange()
		s.mu.Lock()
		return res, nil
	}

	if len(s.tabs) == 1 && s.tabs[0].FilePath == "" && s.tabs[0].Content == "" && !s.tabs[0].Dirty {
		tab := &s.tabs[0]
		tab.Title = filepath.Base(cleanPath)
		tab.FilePath = cleanPath
		tab.Content = ""
		tab.Encoding = doc.Encoding()
		tab.EOL = doc.EOL()
		tab.Language = lang
		tab.ViewMode = ViewEdit
		tab.WordWrap = false
		tab.Dirty = false
		tab.Large = true
		tab.FileSize = fileSize
		tab.CaretRune = 0
		tab.ScrollY = 0
		tab.ScrollLine = 0
		tab.UpdatedAt = time.Now().UnixMilli()
		s.largeDocs[tab.ID] = doc
		s.activeTabID = tab.ID
		s.recordRecentLocked(cleanPath)
		s.persistAllLocked()
		res := *tab
		s.mu.Unlock()
		s.emitChange()
		s.mu.Lock()
		return res, nil
	}

	s.seq++
	tab := Tab{
		ID:         fmt.Sprintf("tab-%d-%d", time.Now().UnixNano(), s.seq),
		Title:      filepath.Base(cleanPath),
		FilePath:   cleanPath,
		Content:    "",
		Encoding:   doc.Encoding(),
		EOL:        doc.EOL(),
		Language:   lang,
		ViewMode:   ViewEdit,
		WordWrap:   false,
		Dirty:      false,
		Large:      true,
		FileSize:   fileSize,
		OrderIndex: len(s.tabs),
		UpdatedAt:  time.Now().UnixMilli(),
	}
	s.largeDocs[tab.ID] = doc
	s.tabs = append(s.tabs, tab)
	s.activeTabID = tab.ID
	s.recordRecentLocked(cleanPath)
	s.persistAllLocked()
	s.mu.Unlock()
	s.emitChange()
	s.mu.Lock()
	return tab, nil
}

// LargeDoc returns (and lazily memory-maps if restored from SQLite) the LargeDoc for tabID.
func (s *Service) LargeDoc(tabID string) *LargeDoc {
	s.mu.Lock()
	if doc, ok := s.largeDocs[tabID]; ok && doc != nil {
		s.mu.Unlock()
		return doc
	}
	idx := s.findTabIndexLocked(tabID)
	if idx < 0 || !s.tabs[idx].Large || s.tabs[idx].FilePath == "" {
		s.mu.Unlock()
		return nil
	}
	path := s.tabs[idx].FilePath
	enc := s.tabs[idx].Encoding
	eol := s.tabs[idx].EOL
	s.mu.Unlock()

	doc, err := OpenLargeDoc(path, s.emitChange)
	if err != nil {
		return nil
	}
	doc.SetEncoding(enc)
	doc.SetEOL(eol)

	s.mu.Lock()
	if existing, ok := s.largeDocs[tabID]; ok && existing != nil {
		s.mu.Unlock()
		_ = doc.Close()
		return existing
	}
	if s.findTabIndexLocked(tabID) < 0 {
		s.mu.Unlock()
		_ = doc.Close()
		return nil
	}
	s.largeDocs[tabID] = doc
	s.mu.Unlock()
	return doc
}

func (s *Service) UpdateLargeLine(tabID string, lineIdx int, text string) (Tab, bool) {
	doc := s.LargeDoc(tabID)
	if doc == nil {
		return Tab{}, false
	}
	doc.SetLineEdit(lineIdx, text)
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(tabID)
	if idx < 0 {
		return Tab{}, false
	}
	s.tabs[idx].Dirty = doc.Dirty()
	s.tabs[idx].UpdatedAt = time.Now().UnixMilli()
	return s.tabs[idx], true
}

func (s *Service) UpdateScrollLine(tabID string, line int) {
	if line < 0 {
		line = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(tabID)
	if idx < 0 || s.tabs[idx].ScrollLine == line {
		return
	}
	s.tabs[idx].ScrollLine = line
	s.dirtyTabs[tabID] = true
	s.scheduleAutoSaveLocked()
}

func defaultViewModeForLanguage(lang Language) ViewMode {
	return ViewEdit
}

func (s *Service) UpdateContent(id string, content string) (Tab, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, false
	}
	tab := &s.tabs[idx]
	normalized := NormalizeNewlinesToLF(content)
	if tab.Content == normalized {
		return *tab, false
	}
	tab.Content = normalized
	tab.Dirty = true
	tab.UpdatedAt = time.Now().UnixMilli()
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
	return *tab, true
}

// SyncContent updates tab content and its explicit dirty flag (allowing undo back to saved
// state in ui/editor.Buffer to clear Dirty cleanly without losing persistence).
func (s *Service) SyncContent(id string, content string, dirty bool) (Tab, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, false
	}
	tab := &s.tabs[idx]
	normalized := NormalizeNewlinesToLF(content)
	if tab.Content == normalized && tab.Dirty == dirty {
		return *tab, false
	}
	tab.Content = normalized
	tab.Dirty = dirty
	tab.UpdatedAt = time.Now().UnixMilli()
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
	return *tab, true
}

func (s *Service) UpdateCursor(id string, caretRune int, scrollY float32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		return
	}
	tab := &s.tabs[idx]
	if tab.CaretRune == caretRune && tab.ScrollY == scrollY {
		return
	}
	tab.CaretRune = caretRune
	tab.ScrollY = scrollY
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
}

func (s *Service) SaveTab(id string) (Tab, error) {
	s.mu.Lock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return Tab{}, errors.New("未找到标签页")
	}
	tab := s.tabs[idx]
	s.mu.Unlock()

	if strings.TrimSpace(tab.FilePath) == "" {
		return tab, errors.New("未指定保存路径")
	}
	return s.SaveTabAs(id, tab.FilePath)
}

func (s *Service) SaveTabAs(id string, path string) (Tab, error) {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return Tab{}, errors.New("保存路径为空")
	}
	if abs, err := filepath.Abs(cleanPath); err == nil {
		cleanPath = abs
	}

	s.mu.Lock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return Tab{}, errors.New("未找到标签页")
	}
	tabCopy := s.tabs[idx]
	s.mu.Unlock()

	if tabCopy.Large {
		doc := s.LargeDoc(id)
		if doc == nil {
			return Tab{}, errors.New("大文件未打开")
		}
		if err := doc.Save(cleanPath); err != nil {
			return Tab{}, err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		idx = s.findTabIndexLocked(id)
		if idx < 0 {
			return Tab{}, errors.New("未找到标签页")
		}
		tab := &s.tabs[idx]
		tab.FilePath = cleanPath
		tab.Title = filepath.Base(cleanPath)
		tab.Encoding = doc.Encoding()
		tab.EOL = doc.EOL()
		tab.FileSize = doc.SizeBytes()
		tab.Dirty = doc.Dirty()
		tab.UpdatedAt = time.Now().UnixMilli()
		s.recordRecentLocked(cleanPath)
		s.persistAllLocked()
		return *tab, nil
	}

	raw, err := Encode(tabCopy.Content, tabCopy.Encoding, tabCopy.EOL)
	if err != nil {
		return Tab{}, err
	}
	if err := writeFileAtomic(cleanPath, raw); err != nil {
		return Tab{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	idx = s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, errors.New("未找到标签页")
	}
	tab := &s.tabs[idx]
	tab.FilePath = cleanPath
	tab.Title = filepath.Base(cleanPath)
	if detected := DetectLanguageFromPath(cleanPath); detected != LangText {
		tab.Language = detected
	}
	tab.Dirty = false
	tab.UpdatedAt = time.Now().UnixMilli()
	s.recordRecentLocked(cleanPath)
	s.persistAllLocked()
	return *tab, nil
}

// SaveTabCopy writes a copy of tab id to targetPath without changing the active tab's path or dirty state.
func (s *Service) SaveTabCopy(id string, path string) error {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return errors.New("保存路径为空")
	}
	if abs, err := filepath.Abs(cleanPath); err == nil {
		cleanPath = abs
	}

	s.mu.Lock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return errors.New("未找到标签页")
	}
	tabCopy := s.tabs[idx]
	s.mu.Unlock()

	if tabCopy.Large {
		doc := s.LargeDoc(id)
		if doc == nil {
			return errors.New("大文件未打开")
		}
		// Stream large file copy directly from LargeDoc (including unsaved edits & encoding conversion).
		return doc.SaveCopy(cleanPath)
	}

	raw, err := Encode(tabCopy.Content, tabCopy.Encoding, tabCopy.EOL)
	if err != nil {
		return err
	}
	return writeFileAtomic(cleanPath, raw)
}

// SaveAll saves every dirty disk-backed tab and returns how many were saved and how many unsaved new tabs were skipped.
func (s *Service) SaveAll() (int, int, error) {
	s.mu.Lock()
	tabsCopy := append([]Tab(nil), s.tabs...)
	s.mu.Unlock()

	saved := 0
	skippedUnsaved := 0
	for _, tab := range tabsCopy {
		if !tab.Dirty {
			continue
		}
		if strings.TrimSpace(tab.FilePath) == "" {
			skippedUnsaved++
			continue
		}
		if _, err := s.SaveTab(tab.ID); err != nil {
			return saved, skippedUnsaved, err
		}
		saved++
	}
	return saved, skippedUnsaved, nil
}

// RenameTab renames a disk-backed file on disk (safely unmapping/remapping large files) or renames an unsaved tab title.
func (s *Service) RenameTab(id string, newName string) (Tab, error) {
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return Tab{}, errors.New("文件名不能为空")
	}
	if strings.ContainsAny(newName, `/\:*?"<>|`) {
		return Tab{}, errors.New("文件名包含非法字符")
	}

	s.mu.Lock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return Tab{}, errors.New("未找到标签页")
	}
	tabCopy := s.tabs[idx]
	if tabCopy.FilePath == "" {
		s.tabs[idx].Title = newName
		if detected := DetectLanguageFromPath(newName); detected != LangText {
			s.tabs[idx].Language = detected
		}
		s.tabs[idx].UpdatedAt = time.Now().UnixMilli()
		s.dirtyTabs[id] = true
		s.persistAllLocked()
		res := s.tabs[idx]
		s.mu.Unlock()
		return res, nil
	}

	newPath := filepath.Join(filepath.Dir(tabCopy.FilePath), newName)
	if samePath(tabCopy.FilePath, newPath) {
		s.mu.Unlock()
		return tabCopy, nil
	}
	if _, err := os.Stat(newPath); err == nil {
		s.mu.Unlock()
		return Tab{}, errors.New("目标文件名已存在")
	}

	largeDoc := s.largeDocs[id]
	s.mu.Unlock()

	if tabCopy.Large && largeDoc != nil {
		// Rename safely via LargeDoc (unmaps for Windows, renames, remaps, and preserves all unsaved edits).
		if err := largeDoc.Rename(newPath); err != nil {
			return Tab{}, err
		}
	} else {
		if err := os.Rename(tabCopy.FilePath, newPath); err != nil {
			return Tab{}, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	idx = s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, errors.New("未找到标签页")
	}
	tab := &s.tabs[idx]
	tab.FilePath = newPath
	tab.Title = filepath.Base(newPath)
	if detected := DetectLanguageFromPath(newPath); detected != LangText {
		tab.Language = detected
	}
	tab.UpdatedAt = time.Now().UnixMilli()
	s.recordRecentLocked(newPath)
	s.persistAllLocked()
	return *tab, nil
}

// ConvertEncoding changes the target encoding without re-reading from disk.
func (s *Service) ConvertEncoding(id string, enc Encoding) (Tab, error) {
	enc = NormalizeEncoding(enc)
	s.mu.Lock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return Tab{}, errors.New("未找到标签页")
	}
	isLarge := s.tabs[idx].Large
	s.mu.Unlock()

	if isLarge {
		doc := s.LargeDoc(id)
		if doc != nil {
			doc.SetTargetEncoding(enc)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		idx = s.findTabIndexLocked(id)
		if idx < 0 {
			return Tab{}, errors.New("未找到标签页")
		}
		tab := &s.tabs[idx]
		tab.Encoding = enc
		if doc != nil {
			tab.Dirty = doc.Dirty()
		} else {
			tab.Dirty = true
		}
		tab.UpdatedAt = time.Now().UnixMilli()
		s.dirtyTabs[id] = true
		s.scheduleAutoSaveLocked()
		return *tab, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	idx = s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, errors.New("未找到标签页")
	}
	tab := &s.tabs[idx]
	if tab.Encoding == enc {
		return *tab, nil
	}
	tab.Encoding = enc
	tab.Dirty = true
	tab.UpdatedAt = time.Now().UnixMilli()
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
	return *tab, nil
}

// ReloadWithEncoding re-reads the backing file on disk and decodes it with enc (fixing mojibake).
func (s *Service) ReloadWithEncoding(id string, enc Encoding) (Tab, error) {
	enc = NormalizeEncoding(enc)
	s.mu.Lock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return Tab{}, errors.New("未找到标签页")
	}
	isLarge := s.tabs[idx].Large
	path := s.tabs[idx].FilePath
	s.mu.Unlock()

	if isLarge {
		doc := s.LargeDoc(id)
		if doc != nil {
			doc.ReloadEncoding(enc)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		idx = s.findTabIndexLocked(id)
		if idx < 0 {
			return Tab{}, errors.New("未找到标签页")
		}
		s.tabs[idx].Encoding = enc
		if doc != nil {
			s.tabs[idx].Dirty = doc.Dirty()
		}
		s.tabs[idx].UpdatedAt = time.Now().UnixMilli()
		s.dirtyTabs[id] = true
		s.scheduleAutoSaveLocked()
		return s.tabs[idx], nil
	}

	if strings.TrimSpace(path) == "" {
		return s.ConvertEncoding(id, enc)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Tab{}, err
	}
	decoded, err := DecodeWithEncoding(raw, enc)
	if err != nil {
		return Tab{}, err
	}
	eol := DetectEOL(decoded)
	content := NormalizeNewlinesToLF(decoded)

	s.mu.Lock()
	defer s.mu.Unlock()
	idx = s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, errors.New("未找到标签页")
	}
	tab := &s.tabs[idx]
	tab.Content = content
	tab.Encoding = enc
	tab.EOL = eol
	tab.Dirty = false
	tab.UpdatedAt = time.Now().UnixMilli()
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
	return *tab, nil
}

func (s *Service) SetEOL(id string, eol EOL) (Tab, bool) {
	eol = NormalizeEOL(eol)
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, false
	}
	tab := &s.tabs[idx]
	if tab.Large {
		if doc := s.largeDocs[id]; doc != nil {
			doc.SetEOL(eol)
		}
	}
	if tab.EOL == eol {
		return *tab, true
	}
	tab.EOL = eol
	tab.Dirty = true
	tab.UpdatedAt = time.Now().UnixMilli()
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
	return *tab, true
}

func (s *Service) SetLanguage(id string, lang Language) (Tab, bool) {
	lang = NormalizeLanguage(lang)
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, false
	}
	tab := &s.tabs[idx]
	tab.Language = lang
	if lang != LangMarkdown && (tab.ViewMode == ViewSplit || tab.ViewMode == ViewPreview) {
		tab.ViewMode = ViewEdit
	}
	if lang != LangJSON && tab.ViewMode == ViewTree {
		tab.ViewMode = ViewEdit
	}
	tab.UpdatedAt = time.Now().UnixMilli()
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
	return *tab, true
}

func (s *Service) SetViewMode(id string, mode ViewMode) (Tab, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, false
	}
	tab := &s.tabs[idx]
	tab.ViewMode = mode
	tab.UpdatedAt = time.Now().UnixMilli()
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
	return *tab, true
}

func (s *Service) SetWordWrap(id string, wrap bool) (Tab, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, false
	}
	tab := &s.tabs[idx]
	tab.WordWrap = wrap
	tab.UpdatedAt = time.Now().UnixMilli()
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
	return *tab, true
}

func (s *Service) FormatJSON(id string) (Tab, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, errors.New("未找到标签页")
	}
	tab := &s.tabs[idx]
	if tab.Large {
		return *tab, errors.New("超大文件暂不支持整文件 JSON 格式化")
	}
	formatted, err := FormatJSONLossless(tab.Content)
	if err != nil {
		return *tab, err
	}
	tab.Content = formatted
	tab.Language = LangJSON
	tab.Dirty = true
	tab.UpdatedAt = time.Now().UnixMilli()
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
	return *tab, nil
}

func (s *Service) MinifyJSON(id string) (Tab, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, errors.New("未找到标签页")
	}
	tab := &s.tabs[idx]
	if tab.Large {
		return *tab, errors.New("超大文件暂不支持整文件 JSON 压缩")
	}
	minified, err := MinifyJSONLossless(tab.Content)
	if err != nil {
		return *tab, err
	}
	tab.Content = minified
	tab.Language = LangJSON
	tab.Dirty = true
	tab.UpdatedAt = time.Now().UnixMilli()
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
	return *tab, nil
}

func (s *Service) FormatSQL(id string) (Tab, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, errors.New("未找到标签页")
	}
	tab := &s.tabs[idx]
	if tab.Large {
		return *tab, errors.New("超大文件暂不支持整文件 SQL 格式化")
	}
	formatted, err := FormatSQL(tab.Content)
	if err != nil {
		return *tab, err
	}
	tab.Content = formatted
	tab.Language = LangSQL
	tab.Dirty = true
	tab.UpdatedAt = time.Now().UnixMilli()
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
	return *tab, nil
}

func (s *Service) MinifySQL(id string) (Tab, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, errors.New("未找到标签页")
	}
	tab := &s.tabs[idx]
	if tab.Large {
		return *tab, errors.New("超大文件暂不支持整文件 SQL 压缩")
	}
	minified, err := MinifySQL(tab.Content)
	if err != nil {
		return *tab, err
	}
	tab.Content = minified
	tab.Language = LangSQL
	tab.Dirty = true
	tab.UpdatedAt = time.Now().UnixMilli()
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
	return *tab, nil
}

func (s *Service) FormatXML(id string) (Tab, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, errors.New("未找到标签页")
	}
	tab := &s.tabs[idx]
	if tab.Large {
		return *tab, errors.New("超大文件暂不支持整文件 XML 格式化")
	}
	formatted, err := FormatXML(tab.Content)
	if err != nil {
		return *tab, err
	}
	tab.Content = formatted
	tab.Language = LangXML
	tab.Dirty = true
	tab.UpdatedAt = time.Now().UnixMilli()
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
	return *tab, nil
}

func (s *Service) MinifyXML(id string) (Tab, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findTabIndexLocked(id)
	if idx < 0 {
		return Tab{}, errors.New("未找到标签页")
	}
	tab := &s.tabs[idx]
	if tab.Large {
		return *tab, errors.New("超大文件暂不支持整文件 XML 压缩")
	}
	minified, err := MinifyXML(tab.Content)
	if err != nil {
		return *tab, err
	}
	tab.Content = minified
	tab.Language = LangXML
	tab.Dirty = true
	tab.UpdatedAt = time.Now().UnixMilli()
	s.dirtyTabs[id] = true
	s.scheduleAutoSaveLocked()
	return *tab, nil
}

func (s *Service) ClearRecentFiles() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recentFiles = nil
	s.persistAllLocked()
}

// Close flushes pending state and unmaps all open large-file views (releasing Windows file handles).
func (s *Service) Close() {
	s.Flush()
	s.mu.Lock()
	docs := s.largeDocs
	s.largeDocs = make(map[string]*LargeDoc)
	s.mu.Unlock()
	for _, doc := range docs {
		if doc != nil {
			_ = doc.Close()
		}
	}
}

// Flush immediately persists any pending debounced edits to SQLite.
func (s *Service) Flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveTimer != nil {
		s.saveTimer.Stop()
		s.saveTimer = nil
	}
	if len(s.dirtyTabs) == 0 && !s.metaDirty {
		return
	}
	s.persistDirtyLocked()
}

func (s *Service) scheduleAutoSaveLocked() {
	if s.storePath == "" {
		return
	}
	if s.saveTimer != nil {
		s.saveTimer.Reset(autoSaveDelay)
		return
	}
	s.saveTimer = time.AfterFunc(autoSaveDelay, func() {
		s.Flush()
	})
}

func (s *Service) recordRecentLocked(path string) {
	now := time.Now().UnixMilli()
	next := make([]RecentFile, 0, len(s.recentFiles)+1)
	next = append(next, RecentFile{
		Path:       path,
		Title:      filepath.Base(path),
		LastOpened: now,
	})
	for _, item := range s.recentFiles {
		if samePath(item.Path, path) {
			continue
		}
		next = append(next, item)
		if len(next) >= maxRecentFiles {
			break
		}
	}
	s.recentFiles = next
}

func (s *Service) findTabIndexLocked(id string) int {
	for i := range s.tabs {
		if s.tabs[i].ID == id {
			return i
		}
	}
	return -1
}

func (s *Service) findTabByPathLocked(path string) int {
	for i := range s.tabs {
		if s.tabs[i].FilePath != "" && samePath(s.tabs[i].FilePath, path) {
			return i
		}
	}
	return -1
}

func samePath(a, b string) bool {
	ca := filepath.Clean(strings.TrimSpace(a))
	cb := filepath.Clean(strings.TrimSpace(b))
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func (s *Service) loadLocked() {
	if s.storePath == "" {
		return
	}
	err := appdb.WithConn(s.storePath, notepadSchemaName, ensureSchema, func(conn *sqlite.Conn) error {
		var tabs []Tab
		if err := sqlitex.Execute(conn, `
SELECT id, title, file_path, content, encoding, eol, language, view_mode, word_wrap, pinned, dirty, large, file_size, caret_rune, scroll_y, scroll_line, order_index, updated_at
FROM notepad_tabs
ORDER BY pinned DESC, order_index ASC, updated_at ASC;`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				tab := Tab{
					ID:         stmt.ColumnText(0),
					Title:      stmt.ColumnText(1),
					FilePath:   stmt.ColumnText(2),
					Content:    stmt.ColumnText(3),
					Encoding:   NormalizeEncoding(Encoding(stmt.ColumnText(4))),
					EOL:        NormalizeEOL(EOL(stmt.ColumnText(5))),
					Language:   NormalizeLanguage(Language(stmt.ColumnText(6))),
					ViewMode:   ViewMode(stmt.ColumnText(7)),
					WordWrap:   stmt.ColumnInt(8) != 0,
					Pinned:     stmt.ColumnInt(9) != 0,
					Dirty:      stmt.ColumnInt(10) != 0,
					Large:      stmt.ColumnInt(11) != 0,
					FileSize:   stmt.ColumnInt64(12),
					CaretRune:  stmt.ColumnInt(13),
					ScrollY:    float32(stmt.ColumnFloat(14)),
					ScrollLine: stmt.ColumnInt(15),
					OrderIndex: stmt.ColumnInt(16),
					UpdatedAt:  stmt.ColumnInt64(17),
				}
				if tab.ViewMode == "" {
					tab.ViewMode = ViewEdit
				}
				// Refresh disk-backed tabs cleanly; never read large files into SQLite/heap.
				if tab.FilePath != "" {
					if info, err := os.Stat(tab.FilePath); err == nil && !info.IsDir() {
						tab.FileSize = info.Size()
						if info.Size() > s.largeThreshold {
							tab.Large = true
							tab.Content = ""
							tab.Dirty = false
						} else if !tab.Dirty && !tab.Large {
							if raw, err := os.ReadFile(tab.FilePath); err == nil {
								if decoded, err := DecodeWithEncoding(raw, tab.Encoding); err == nil {
									tab.Content = NormalizeNewlinesToLF(decoded)
								}
							}
						}
					}
				}
				tabs = append(tabs, tab)
				return nil
			},
		}); err != nil {
			return err
		}

		if err := sqlitex.Execute(conn, `SELECT key, value FROM notepad_meta;`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				k := stmt.ColumnText(0)
				v := stmt.ColumnText(1)
				switch k {
				case "active_tab_id":
					s.activeTabID = v
				case "next_new_index":
					if n, err := strconv.Atoi(v); err == nil && n > 0 {
						s.nextNewIndex = n
					}
				case "font_size":
					if f, err := strconv.ParseFloat(v, 32); err == nil && f > 0 {
						s.fontSize = ClampFontSize(float32(f))
					}
				case "theme":
					s.theme = NormalizeTheme(Theme(v))
				case "default_word_wrap":
					s.defaultWordWrap = v != "0" && !strings.EqualFold(v, "false")
				case "default_eol":
					s.defaultEOL = NormalizeEOL(EOL(v))
				}
				return nil
			},
		}); err != nil {
			return err
		}

		var recent []RecentFile
		if err := sqlitex.Execute(conn, `SELECT path, title, last_opened FROM notepad_recent ORDER BY last_opened DESC LIMIT ?1;`, &sqlitex.ExecOptions{
			Args: []any{maxRecentFiles},
			ResultFunc: func(stmt *sqlite.Stmt) error {
				recent = append(recent, RecentFile{
					Path:       stmt.ColumnText(0),
					Title:      stmt.ColumnText(1),
					LastOpened: stmt.ColumnInt64(2),
				})
				return nil
			},
		}); err != nil {
			return err
		}

		s.tabs = tabs
		s.recentFiles = recent
		return nil
	})
	if err != nil {
		s.lastError = err.Error()
	}
}

func (s *Service) persistDirtyLocked() {
	if s.storePath == "" {
		clear(s.dirtyTabs)
		s.metaDirty = false
		return
	}
	err := appdb.WithTx(s.storePath, notepadSchemaName, ensureSchema, func(conn *sqlite.Conn) error {
		for id := range s.dirtyTabs {
			idx := s.findTabIndexLocked(id)
			if idx < 0 {
				continue
			}
			if err := upsertTab(conn, s.tabs[idx]); err != nil {
				return err
			}
		}
		if s.metaDirty {
			if err := upsertMeta(conn, "active_tab_id", s.activeTabID); err != nil {
				return err
			}
			if err := upsertMeta(conn, "next_new_index", strconv.Itoa(s.nextNewIndex)); err != nil {
				return err
			}
			if err := upsertMeta(conn, "font_size", strconv.FormatFloat(float64(ClampFontSize(s.fontSize)), 'f', 1, 32)); err != nil {
				return err
			}
			if err := upsertMeta(conn, "theme", string(NormalizeTheme(s.theme))); err != nil {
				return err
			}
			wrapVal := "1"
			if !s.defaultWordWrap {
				wrapVal = "0"
			}
			if err := upsertMeta(conn, "default_word_wrap", wrapVal); err != nil {
				return err
			}
			if err := upsertMeta(conn, "default_eol", string(NormalizeEOL(s.defaultEOL))); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.lastError = err.Error()
		return
	}
	s.lastError = ""
	clear(s.dirtyTabs)
	s.metaDirty = false
}

func (s *Service) persistAllLocked() {
	if s.saveTimer != nil {
		s.saveTimer.Stop()
		s.saveTimer = nil
	}
	if s.storePath == "" {
		clear(s.dirtyTabs)
		s.metaDirty = false
		return
	}
	err := appdb.WithTx(s.storePath, notepadSchemaName, ensureSchema, func(conn *sqlite.Conn) error {
		if err := sqlitex.Execute(conn, `DELETE FROM notepad_tabs;`, nil); err != nil {
			return err
		}
		for i := range s.tabs {
			s.tabs[i].OrderIndex = i
			if err := upsertTab(conn, s.tabs[i]); err != nil {
				return err
			}
		}
		if err := upsertMeta(conn, "active_tab_id", s.activeTabID); err != nil {
			return err
		}
		if err := upsertMeta(conn, "next_new_index", strconv.Itoa(s.nextNewIndex)); err != nil {
			return err
		}
		if err := upsertMeta(conn, "font_size", strconv.FormatFloat(float64(ClampFontSize(s.fontSize)), 'f', 1, 32)); err != nil {
			return err
		}
		if err := upsertMeta(conn, "theme", string(NormalizeTheme(s.theme))); err != nil {
			return err
		}
		wrapVal := "1"
		if !s.defaultWordWrap {
			wrapVal = "0"
		}
		if err := upsertMeta(conn, "default_word_wrap", wrapVal); err != nil {
			return err
		}
		if err := upsertMeta(conn, "default_eol", string(NormalizeEOL(s.defaultEOL))); err != nil {
			return err
		}
		if err := sqlitex.Execute(conn, `DELETE FROM notepad_recent;`, nil); err != nil {
			return err
		}
		recent := append([]RecentFile(nil), s.recentFiles...)
		sort.Slice(recent, func(i, j int) bool { return recent[i].LastOpened > recent[j].LastOpened })
		for _, r := range recent {
			if err := sqlitex.Execute(conn, `INSERT OR REPLACE INTO notepad_recent(path, title, last_opened) VALUES (?1, ?2, ?3);`, &sqlitex.ExecOptions{
				Args: []any{r.Path, r.Title, r.LastOpened},
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.lastError = err.Error()
		return
	}
	s.lastError = ""
	clear(s.dirtyTabs)
	s.metaDirty = false
}

func upsertTab(conn *sqlite.Conn, tab Tab) error {
	wordWrap := 0
	if tab.WordWrap {
		wordWrap = 1
	}
	pinned := 0
	if tab.Pinned {
		pinned = 1
	}
	dirty := 0
	if tab.Dirty && !tab.Large {
		dirty = 1
	}
	large := 0
	content := tab.Content
	if tab.Large {
		large = 1
		content = "" // Never persist multi-MB file bodies into SQLite.
	}
	return sqlitex.Execute(conn, `
INSERT INTO notepad_tabs(id, title, file_path, content, encoding, eol, language, view_mode, word_wrap, pinned, dirty, large, file_size, caret_rune, scroll_y, scroll_line, order_index, updated_at)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17, ?18)
ON CONFLICT(id) DO UPDATE SET
  title = excluded.title,
  file_path = excluded.file_path,
  content = excluded.content,
  encoding = excluded.encoding,
  eol = excluded.eol,
  language = excluded.language,
  view_mode = excluded.view_mode,
  word_wrap = excluded.word_wrap,
  pinned = excluded.pinned,
  dirty = excluded.dirty,
  large = excluded.large,
  file_size = excluded.file_size,
  caret_rune = excluded.caret_rune,
  scroll_y = excluded.scroll_y,
  scroll_line = excluded.scroll_line,
  order_index = excluded.order_index,
  updated_at = excluded.updated_at;`, &sqlitex.ExecOptions{
		Args: []any{
			tab.ID,
			tab.Title,
			tab.FilePath,
			content,
			string(tab.Encoding),
			string(tab.EOL),
			string(tab.Language),
			string(tab.ViewMode),
			wordWrap,
			pinned,
			dirty,
			large,
			tab.FileSize,
			tab.CaretRune,
			float64(tab.ScrollY),
			tab.ScrollLine,
			tab.OrderIndex,
			tab.UpdatedAt,
		},
	})
}

func upsertMeta(conn *sqlite.Conn, key, value string) error {
	return sqlitex.Execute(conn, `
INSERT INTO notepad_meta(key, value) VALUES (?1, ?2)
ON CONFLICT(key) DO UPDATE SET value = excluded.value;`, &sqlitex.ExecOptions{
		Args: []any{key, value},
	})
}
