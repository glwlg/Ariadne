package imageindex

import (
	"sort"

	"fancun/internal/appdb"
	"fancun/internal/ocr"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func loadImageIndexFromSQLite(path string) ([]Entry, bool, error) {
	var entries []Entry
	var ok bool
	err := appdb.WithConn(path, "imageindex", ensureImageIndexSchema, func(conn *sqlite.Conn) error {
		var readErr error
		entries, ok, readErr = readImageIndexEntries(conn)
		return readErr
	})
	if err != nil || ok {
		return entries, ok, err
	}
	var legacy struct {
		Version int     `json:"version"`
		Entries []Entry `json:"entries"`
	}
	if loaded, err := appdb.LegacyLoadJSON(path, "image_index", &legacy); err != nil || !loaded {
		return nil, false, err
	}
	entries = normalizeEntries(legacy.Entries)
	if err := saveImageIndexToSQLite(path, entries); err != nil {
		return nil, false, err
	}
	_ = appdb.DropLegacyDocument(path, "image_index")
	return entries, true, nil
}

func saveImageIndexToSQLite(path string, entries []Entry) error {
	return appdb.WithTx(path, "imageindex", ensureImageIndexSchema, func(conn *sqlite.Conn) error {
		if err := sqlitex.Execute(conn, `DELETE FROM image_index_lines`, nil); err != nil {
			return err
		}
		if err := sqlitex.Execute(conn, `DELETE FROM image_index_entries`, nil); err != nil {
			return err
		}
		for _, entry := range entries {
			if err := insertImageIndexEntry(conn, entry); err != nil {
				return err
			}
		}
		return nil
	})
}

func upsertImageIndexEntryToSQLite(path string, entry Entry) error {
	entry = normalizeEntry(entry)
	if entry.ID == "" {
		return nil
	}
	return appdb.WithTx(path, "imageindex", ensureImageIndexSchema, func(conn *sqlite.Conn) error {
		if err := sqlitex.Execute(conn, `INSERT INTO image_index_entries(id, source, source_id, image_path, text, provider, created_at, indexed_at, width, height, ok, sensitive, redacted, error, recognized_at)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15)
ON CONFLICT(id) DO UPDATE SET
  source = excluded.source,
  source_id = excluded.source_id,
  image_path = excluded.image_path,
  text = excluded.text,
  provider = excluded.provider,
  created_at = excluded.created_at,
  indexed_at = excluded.indexed_at,
  width = excluded.width,
  height = excluded.height,
  ok = excluded.ok,
  sensitive = excluded.sensitive,
  redacted = excluded.redacted,
  error = excluded.error,
  recognized_at = excluded.recognized_at`, &sqlitex.ExecOptions{
			Args: []any{entry.ID, entry.Source, entry.SourceID, entry.ImagePath, entry.Text, entry.Provider, entry.CreatedAt, entry.IndexedAt, entry.Width, entry.Height, appdb.BoolInt(entry.OK), appdb.BoolInt(entry.Sensitive), appdb.BoolInt(entry.Redacted), entry.Error, entry.RecognizedAt},
		}); err != nil {
			return err
		}
		if err := sqlitex.Execute(conn, `DELETE FROM image_index_lines WHERE entry_id = ?1`, &sqlitex.ExecOptions{
			Args: []any{entry.ID},
		}); err != nil {
			return err
		}
		for position, line := range entry.Lines {
			if err := sqlitex.Execute(conn, `INSERT INTO image_index_lines(entry_id, position, text, confidence, x, y, width, height) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)`, &sqlitex.ExecOptions{
				Args: []any{entry.ID, position, line.Text, line.Confidence, line.Rect.X, line.Rect.Y, line.Rect.Width, line.Rect.Height},
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func deleteImageIndexEntriesFromSQLite(path string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return appdb.WithTx(path, "imageindex", ensureImageIndexSchema, func(conn *sqlite.Conn) error {
		for _, id := range ids {
			if id == "" {
				continue
			}
			if err := appdb.DeleteByKey(conn, "image_index_entries", "id", id); err != nil {
				return err
			}
		}
		return nil
	})
}

func ensureImageIndexSchema(conn *sqlite.Conn) error {
	return sqlitex.ExecScript(conn, `
CREATE TABLE IF NOT EXISTS image_index_entries(
  id TEXT PRIMARY KEY,
  source TEXT NOT NULL,
  source_id TEXT NOT NULL,
  image_path TEXT NOT NULL,
  text TEXT NOT NULL DEFAULT '',
  provider TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL DEFAULT 0,
  indexed_at INTEGER NOT NULL DEFAULT 0,
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  ok INTEGER NOT NULL DEFAULT 0,
  sensitive INTEGER NOT NULL DEFAULT 0,
  redacted INTEGER NOT NULL DEFAULT 0,
  error TEXT NOT NULL DEFAULT '',
  recognized_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_image_index_source ON image_index_entries(source, source_id);
CREATE TABLE IF NOT EXISTS image_index_lines(
  entry_id TEXT NOT NULL,
  position INTEGER NOT NULL,
  text TEXT NOT NULL,
  confidence REAL NOT NULL DEFAULT 0,
  x INTEGER NOT NULL DEFAULT 0,
  y INTEGER NOT NULL DEFAULT 0,
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(entry_id, position),
  FOREIGN KEY(entry_id) REFERENCES image_index_entries(id) ON DELETE CASCADE
);
`)
}

func readImageIndexEntries(conn *sqlite.Conn) ([]Entry, bool, error) {
	entries := []Entry{}
	err := sqlitex.Execute(conn, `SELECT id, source, source_id, image_path, text, provider, created_at, indexed_at, width, height, ok, sensitive, redacted, error, recognized_at FROM image_index_entries`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			entries = append(entries, Entry{
				ID:           stmt.ColumnText(0),
				Source:       stmt.ColumnText(1),
				SourceID:     stmt.ColumnText(2),
				ImagePath:    stmt.ColumnText(3),
				Text:         stmt.ColumnText(4),
				Provider:     stmt.ColumnText(5),
				CreatedAt:    stmt.ColumnInt64(6),
				IndexedAt:    stmt.ColumnInt64(7),
				Width:        stmt.ColumnInt(8),
				Height:       stmt.ColumnInt(9),
				OK:           stmt.ColumnInt(10) != 0,
				Sensitive:    stmt.ColumnInt(11) != 0,
				Redacted:     stmt.ColumnInt(12) != 0,
				Error:        stmt.ColumnText(13),
				RecognizedAt: stmt.ColumnInt64(14),
			})
			return nil
		},
	})
	if err != nil || len(entries) == 0 {
		return nil, false, err
	}
	linesByEntry, err := readAllImageIndexLines(conn)
	if err != nil {
		return nil, false, err
	}
	for index := range entries {
		if lines, ok := linesByEntry[entries[index].ID]; ok {
			entries[index].Lines = lines
		} else {
			entries[index].Lines = []ocr.Line{}
		}
	}
	return normalizeEntries(entries), true, nil
}

func readAllImageIndexLines(conn *sqlite.Conn) (map[string][]ocr.Line, error) {
	linesByEntry := make(map[string][]ocr.Line)
	err := sqlitex.Execute(conn, `SELECT entry_id, text, confidence, x, y, width, height FROM image_index_lines ORDER BY entry_id, position`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			entryID := stmt.ColumnText(0)
			linesByEntry[entryID] = append(linesByEntry[entryID], ocr.Line{
				Text:       stmt.ColumnText(1),
				Confidence: stmt.ColumnFloat(2),
				Rect: ocr.Rect{
					X:      stmt.ColumnInt(3),
					Y:      stmt.ColumnInt(4),
					Width:  stmt.ColumnInt(5),
					Height: stmt.ColumnInt(6),
				},
			})
			return nil
		},
	})
	return linesByEntry, err
}

func insertImageIndexEntry(conn *sqlite.Conn, entry Entry) error {
	entry = normalizeEntry(entry)
	if entry.ID == "" {
		return nil
	}
	if err := sqlitex.Execute(conn, `INSERT INTO image_index_entries(id, source, source_id, image_path, text, provider, created_at, indexed_at, width, height, ok, sensitive, redacted, error, recognized_at)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15)`, &sqlitex.ExecOptions{
		Args: []any{entry.ID, entry.Source, entry.SourceID, entry.ImagePath, entry.Text, entry.Provider, entry.CreatedAt, entry.IndexedAt, entry.Width, entry.Height, appdb.BoolInt(entry.OK), appdb.BoolInt(entry.Sensitive), appdb.BoolInt(entry.Redacted), entry.Error, entry.RecognizedAt},
	}); err != nil {
		return err
	}
	for position, line := range entry.Lines {
		if err := sqlitex.Execute(conn, `INSERT INTO image_index_lines(entry_id, position, text, confidence, x, y, width, height) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)`, &sqlitex.ExecOptions{
			Args: []any{entry.ID, position, line.Text, line.Confidence, line.Rect.X, line.Rect.Y, line.Rect.Width, line.Rect.Height},
		}); err != nil {
			return err
		}
	}
	return nil
}

func normalizeEntries(entries []Entry) []Entry {
	result := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		entry = normalizeEntry(entry)
		if entry.ID != "" {
			result = append(result, entry)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		return result[i].IndexedAt > result[j].IndexedAt
	})
	return result
}
