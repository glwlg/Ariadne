package toolwindows

import (
	"strings"
	"time"

	"fancun/internal/appdb"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

const toolWindowSchemaVersion = "toolwindows_v3"

// WindowSizeState stores the last normal (non-maximized) size and maximized state
// of a resizable tool window.
type WindowSizeState struct {
	Width     int  `json:"width"`
	Height    int  `json:"height"`
	Maximized bool `json:"maximized"`
}

func loadNetworkMiniConfigFromSQLite(path string, fallback networkMiniConfig) (networkMiniConfig, bool, error) {
	config := fallback
	ok := false
	err := appdb.WithConn(path, toolWindowSchemaVersion, ensureToolWindowSchema, func(conn *sqlite.Conn) error {
		var readErr error
		config, ok, readErr = readNetworkMiniConfig(conn, fallback)
		return readErr
	})
	if err != nil || ok {
		return config, ok, err
	}
	var legacy struct {
		Anchor             string `json:"anchor"`
		ScreenMode         string `json:"screenMode,omitempty"`
		ScreenID           string `json:"screenId,omitempty"`
		AutoHideFullscreen *bool  `json:"autoHideFullscreen"`
		Visible            *bool  `json:"visible"`
	}
	if loaded, err := appdb.LegacyLoadJSON(path, "network_mini_window", &legacy); err != nil || !loaded {
		return fallback, false, err
	}
	config = fallback
	if anchor := normalizeNetworkMiniAnchor(legacy.Anchor); anchor != "" {
		config.Anchor = anchor
	}
	config.ScreenID = strings.TrimSpace(legacy.ScreenID)
	if strings.TrimSpace(legacy.ScreenMode) != "" {
		if mode := normalizeNetworkMiniScreenMode(legacy.ScreenMode); mode != "" {
			config.ScreenMode = mode
		}
	} else if strings.TrimSpace(legacy.ScreenID) != "" {
		config.ScreenMode = "screen"
	}
	if legacy.AutoHideFullscreen != nil {
		config.AutoHideFullscreen = *legacy.AutoHideFullscreen
	}
	if legacy.Visible != nil {
		config.Visible = *legacy.Visible
	}
	if err := saveNetworkMiniConfigToSQLite(path, config); err != nil {
		return fallback, false, err
	}
	_ = appdb.DropLegacyDocument(path, "network_mini_window")
	return config, true, nil
}

func saveNetworkMiniConfigToSQLite(path string, config networkMiniConfig) error {
	return appdb.WithTx(path, toolWindowSchemaVersion, ensureToolWindowSchema, func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `INSERT INTO tool_window_network_mini(id, anchor, screen_mode, screen_id, auto_hide_fullscreen, visible)
VALUES (1, ?1, ?2, ?3, ?4, ?5)
ON CONFLICT(id) DO UPDATE SET
  anchor = excluded.anchor,
  screen_mode = excluded.screen_mode,
  screen_id = excluded.screen_id,
  auto_hide_fullscreen = excluded.auto_hide_fullscreen,
  visible = excluded.visible`, &sqlitex.ExecOptions{
			Args: []any{config.Anchor, config.ScreenMode, config.ScreenID, appdb.BoolInt(config.AutoHideFullscreen), appdb.BoolInt(config.Visible)},
		})
	})
}

func loadRestorableOpenViewsFromSQLite(path string) (map[string]bool, error) {
	out := make(map[string]bool)
	err := appdb.WithConn(path, toolWindowSchemaVersion, ensureToolWindowSchema, func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `SELECT view, open FROM tool_window_session`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				view := normalizeView(stmt.ColumnText(0))
				if isRestorableToolView(view) && stmt.ColumnInt(1) != 0 {
					out[view] = true
				}
				return nil
			},
		})
	})
	return out, err
}

func saveRestorableOpenViewToSQLite(path string, view string, open bool) error {
	view = normalizeView(view)
	if !isRestorableToolView(view) {
		return nil
	}
	return appdb.WithTx(path, toolWindowSchemaVersion, ensureToolWindowSchema, func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `INSERT INTO tool_window_session(view, open, updated_at)
VALUES (?1, ?2, ?3)
ON CONFLICT(view) DO UPDATE SET
  open = excluded.open,
  updated_at = excluded.updated_at`, &sqlitex.ExecOptions{
			Args: []any{view, appdb.BoolInt(open), time.Now().Unix()},
		})
	})
}

func loadWindowSizesFromSQLite(path string) (map[string]WindowSizeState, error) {
	out := make(map[string]WindowSizeState)
	err := appdb.WithConn(path, toolWindowSchemaVersion, ensureToolWindowSchema, func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `SELECT view, width, height, maximized FROM tool_window_bounds`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				view := normalizeView(stmt.ColumnText(0))
				if view == "" || disableResize(view) {
					return nil
				}
				w := stmt.ColumnInt(1)
				h := stmt.ColumnInt(2)
				maxed := stmt.ColumnInt(3) != 0
				if w > 0 && h > 0 {
					out[view] = WindowSizeState{Width: w, Height: h, Maximized: maxed}
				}
				return nil
			},
		})
	})
	return out, err
}

func saveWindowSizeToSQLite(path string, view string, state WindowSizeState) error {
	view = normalizeView(view)
	if view == "" || disableResize(view) || state.Width <= 0 || state.Height <= 0 {
		return nil
	}
	return appdb.WithTx(path, toolWindowSchemaVersion, ensureToolWindowSchema, func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `INSERT INTO tool_window_bounds(view, width, height, maximized, updated_at)
VALUES (?1, ?2, ?3, ?4, ?5)
ON CONFLICT(view) DO UPDATE SET
  width = excluded.width,
  height = excluded.height,
  maximized = excluded.maximized,
  updated_at = excluded.updated_at`, &sqlitex.ExecOptions{
			Args: []any{view, state.Width, state.Height, appdb.BoolInt(state.Maximized), time.Now().Unix()},
		})
	})
}

func ensureToolWindowSchema(conn *sqlite.Conn) error {
	return sqlitex.ExecScript(conn, `
CREATE TABLE IF NOT EXISTS tool_window_network_mini(
  id INTEGER PRIMARY KEY CHECK(id = 1),
  anchor TEXT NOT NULL,
  screen_mode TEXT NOT NULL DEFAULT '',
  screen_id TEXT NOT NULL DEFAULT '',
  auto_hide_fullscreen INTEGER NOT NULL DEFAULT 1,
  visible INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS tool_window_session(
  view TEXT PRIMARY KEY,
  open INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS tool_window_bounds(
  view TEXT PRIMARY KEY,
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  maximized INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);
`)
}

func readNetworkMiniConfig(conn *sqlite.Conn, fallback networkMiniConfig) (networkMiniConfig, bool, error) {
	config := fallback
	ok := false
	err := sqlitex.Execute(conn, `SELECT anchor, screen_mode, screen_id, auto_hide_fullscreen, visible FROM tool_window_network_mini WHERE id = 1`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			ok = true
			if anchor := normalizeNetworkMiniAnchor(stmt.ColumnText(0)); anchor != "" {
				config.Anchor = anchor
			}
			if mode := normalizeNetworkMiniScreenMode(stmt.ColumnText(1)); mode != "" {
				config.ScreenMode = mode
			}
			config.ScreenID = strings.TrimSpace(stmt.ColumnText(2))
			config.AutoHideFullscreen = stmt.ColumnInt(3) != 0
			config.Visible = stmt.ColumnInt(4) != 0
			return nil
		},
	})
	return config, ok, err
}
