package apitesting

import (
	"encoding/json"
	"strings"
	"time"

	"fancun/internal/appdb"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

const (
	stateKey          = "api_testing"
	activeMetaKey     = "active_collection_id"
	apiTestingSchema  = "api_testing"
)

func loadStateFromSQLite(path string) (state, bool, error) {
	var loaded state
	found := false
	err := appdb.WithConn(path, apiTestingSchema, ensureAPITestingSchema, func(conn *sqlite.Conn) error {
		var collections []Collection
		if err := sqlitex.Execute(conn, `SELECT payload FROM api_testing_collections ORDER BY position ASC, id ASC`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				raw := make([]byte, stmt.ColumnLen(0))
				stmt.ColumnBytes(0, raw)
				var col Collection
				if err := json.Unmarshal(raw, &col); err != nil {
					return err
				}
				collections = append(collections, col)
				return nil
			},
		}); err != nil {
			return err
		}
		if len(collections) > 0 {
			activeID := ""
			if err := sqlitex.Execute(conn, `SELECT value FROM api_testing_meta WHERE key = ?1`, &sqlitex.ExecOptions{
				Args: []any{activeMetaKey},
				ResultFunc: func(stmt *sqlite.Stmt) error {
					activeID = stmt.ColumnText(0)
					return nil
				},
			}); err != nil {
				return err
			}
			loaded = state{Version: 1, ActiveCollectionID: activeID, Collections: collections}
			found = true
			return nil
		}
		// Fallback to legacy single-row api_testing_state BLOB and migrate once.
		var raw []byte
		legacyOK := false
		if err := sqlitex.Execute(conn, `SELECT payload FROM api_testing_state WHERE key = ?1`, &sqlitex.ExecOptions{
			Args: []any{stateKey},
			ResultFunc: func(stmt *sqlite.Stmt) error {
				raw = make([]byte, stmt.ColumnLen(0))
				stmt.ColumnBytes(0, raw)
				legacyOK = true
				return nil
			},
		}); err != nil || !legacyOK {
			return err
		}
		if err := json.Unmarshal(raw, &loaded); err != nil {
			return err
		}
		found = true
		return nil
	})
	if err != nil || !found {
		return state{}, false, err
	}
	return loaded, true, nil
}

func saveStateToSQLite(path string, next state) error {
	now := time.Now().Unix()
	encoded := make([][]byte, len(next.Collections))
	for i, col := range next.Collections {
		raw, err := json.Marshal(col)
		if err != nil {
			return err
		}
		encoded[i] = raw
	}
	return appdb.WithTx(path, apiTestingSchema, ensureAPITestingSchema, func(conn *sqlite.Conn) error {
		keep := make(map[string]struct{}, len(next.Collections))
		for i, col := range next.Collections {
			keep[col.ID] = struct{}{}
			if err := sqlitex.Execute(conn, `INSERT INTO api_testing_collections(id, position, payload, updated_at)
VALUES (?1, ?2, ?3, ?4)
ON CONFLICT(id) DO UPDATE SET
  position = excluded.position,
  payload = excluded.payload,
  updated_at = excluded.updated_at`, &sqlitex.ExecOptions{
				Args: []any{col.ID, i, encoded[i], now},
			}); err != nil {
				return err
			}
		}
		var staleIDs []string
		if err := sqlitex.Execute(conn, `SELECT id FROM api_testing_collections`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				id := stmt.ColumnText(0)
				if _, ok := keep[id]; !ok {
					staleIDs = append(staleIDs, id)
				}
				return nil
			},
		}); err != nil {
			return err
		}
		for _, id := range staleIDs {
			if err := appdb.DeleteByKey(conn, "api_testing_collections", "id", id); err != nil {
				return err
			}
		}
		if err := sqlitex.Execute(conn, `INSERT INTO api_testing_meta(key, value) VALUES (?1, ?2) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, &sqlitex.ExecOptions{
			Args: []any{activeMetaKey, next.ActiveCollectionID},
		}); err != nil {
			return err
		}
		return sqlitex.Execute(conn, `DELETE FROM api_testing_state WHERE key = ?1`, &sqlitex.ExecOptions{Args: []any{stateKey}})
	})
}

func saveActiveCollectionIDToSQLite(path string, activeID string) error {
	return appdb.WithTx(path, apiTestingSchema, ensureAPITestingSchema, func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `INSERT INTO api_testing_meta(key, value) VALUES (?1, ?2) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, &sqlitex.ExecOptions{
			Args: []any{activeMetaKey, activeID},
		})
	})
}

func ensureAPITestingSchema(conn *sqlite.Conn) error {
	return sqlitex.ExecScript(conn, `
CREATE TABLE IF NOT EXISTS api_testing_state(
  key TEXT PRIMARY KEY,
  payload BLOB NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS api_testing_collections(
  id TEXT PRIMARY KEY,
  position INTEGER NOT NULL DEFAULT 0,
  payload BLOB NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS api_testing_meta(
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL DEFAULT ''
);
`)
}

func databasePath(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	return appdb.DatabasePathForPath(path)
}
