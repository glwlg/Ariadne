package search

import (
	"fancun/internal/appdb"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func loadUsageRecordsFromSQLite(path string) (map[string]UsageRecord, bool, error) {
	var records map[string]UsageRecord
	var ok bool
	err := appdb.WithConn(path, "search_usage", ensureSearchUsageSchema, func(conn *sqlite.Conn) error {
		var readErr error
		records, ok, readErr = readUsageRecords(conn)
		return readErr
	})
	if err != nil || ok {
		return records, ok, err
	}
	var legacy struct {
		Version int                    `json:"version"`
		Records map[string]UsageRecord `json:"records"`
	}
	if loaded, err := appdb.LegacyLoadJSON(path, "search_state", &legacy); err != nil || !loaded || legacy.Records == nil {
		return nil, false, err
	}
	records = map[string]UsageRecord{}
	for id, record := range legacy.Records {
		record = normalizeUsageRecord(id, record)
		if !isEmptyUsageRecord(record) {
			records[record.ResultID] = record
		}
	}
	if err := saveUsageRecordsToSQLite(path, records); err != nil {
		return nil, false, err
	}
	_ = appdb.DropLegacyDocument(path, "search_state")
	return records, true, nil
}

func saveUsageRecordsToSQLite(path string, records map[string]UsageRecord) error {
	return appdb.WithTx(path, "search_usage", ensureSearchUsageSchema, func(conn *sqlite.Conn) error {
		if err := sqlitex.Execute(conn, `DELETE FROM search_usage`, nil); err != nil {
			return err
		}
		for id, record := range records {
			record = normalizeUsageRecord(id, record)
			if isEmptyUsageRecord(record) {
				continue
			}
			if err := sqlitex.Execute(conn, `INSERT INTO search_usage(result_id, favorite, use_count, last_used_at) VALUES (?1, ?2, ?3, ?4)`, &sqlitex.ExecOptions{
				Args: []any{record.ResultID, appdb.BoolInt(record.Favorite), record.UseCount, record.LastUsedAt},
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func saveUsageRecordToSQLite(path string, record UsageRecord) error {
	return appdb.WithTx(path, "search_usage", ensureSearchUsageSchema, func(conn *sqlite.Conn) error {
		if isEmptyUsageRecord(record) {
			return appdb.DeleteByKey(conn, "search_usage", "result_id", record.ResultID)
		}
		return sqlitex.Execute(conn, `INSERT INTO search_usage(result_id, favorite, use_count, last_used_at)
VALUES (?1, ?2, ?3, ?4) ON CONFLICT(result_id) DO UPDATE SET
favorite=excluded.favorite, use_count=excluded.use_count, last_used_at=excluded.last_used_at`, &sqlitex.ExecOptions{
			Args: []any{record.ResultID, appdb.BoolInt(record.Favorite), record.UseCount, record.LastUsedAt},
		})
	})
}

func deleteUsageRecordsFromSQLite(path string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return appdb.WithTx(path, "search_usage", ensureSearchUsageSchema, func(conn *sqlite.Conn) error {
		for _, id := range ids {
			if id == "" {
				continue
			}
			if err := appdb.DeleteByKey(conn, "search_usage", "result_id", id); err != nil {
				return err
			}
		}
		return nil
	})
}

func ensureSearchUsageSchema(conn *sqlite.Conn) error {
	return sqlitex.ExecScript(conn, `
CREATE TABLE IF NOT EXISTS search_usage(
  result_id TEXT PRIMARY KEY,
  favorite INTEGER NOT NULL DEFAULT 0,
  use_count INTEGER NOT NULL DEFAULT 0,
  last_used_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_search_usage_favorite_last_used ON search_usage(favorite, last_used_at DESC);
`)
}

func readUsageRecords(conn *sqlite.Conn) (map[string]UsageRecord, bool, error) {
	records := map[string]UsageRecord{}
	err := sqlitex.Execute(conn, `SELECT result_id, favorite, use_count, last_used_at FROM search_usage`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			record := normalizeUsageRecord(stmt.ColumnText(0), UsageRecord{
				Favorite:   stmt.ColumnInt(1) != 0,
				UseCount:   stmt.ColumnInt(2),
				LastUsedAt: stmt.ColumnInt64(3),
			})
			if !isEmptyUsageRecord(record) {
				records[record.ResultID] = record
			}
			return nil
		},
	})
	return records, err == nil && len(records) > 0, err
}
