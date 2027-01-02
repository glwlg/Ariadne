package hosts

import (
	"fancun/internal/appdb"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

// Backup represents a point-in-time snapshot of the system hosts file stored in SQLite.
type Backup struct {
	ID            int64  `json:"id"`
	CreatedAt     int64  `json:"createdAt"`
	CreatedAtText string `json:"createdAtText"`
	HostsPath     string `json:"hostsPath"`
	Content       string `json:"content"`
	Reason        string `json:"reason"`
}

func loadProfilesFromSQLite(path string) ([]Profile, bool, error) {
	var profiles []Profile
	var ok bool
	err := appdb.WithConn(path, "hosts", ensureHostsSchema, func(conn *sqlite.Conn) error {
		var readErr error
		profiles, ok, readErr = readProfiles(conn)
		return readErr
	})
	if err != nil || ok {
		return profiles, ok, err
	}
	var legacy struct {
		Version  int       `json:"version"`
		Profiles []Profile `json:"profiles"`
	}
	if loaded, err := appdb.LegacyLoadJSON(path, "hosts_profiles", &legacy); err != nil || !loaded {
		return nil, false, err
	}
	profiles = normalizeProfiles(legacy.Profiles)
	if err := saveProfilesToSQLite(path, profiles); err != nil {
		return nil, false, err
	}
	_ = appdb.DropLegacyDocument(path, "hosts_profiles")
	return profiles, true, nil
}

func saveProfilesToSQLite(path string, profiles []Profile) error {
	return appdb.WithTx(path, "hosts", ensureHostsSchema, func(conn *sqlite.Conn) error {
		if err := sqlitex.Execute(conn, `DELETE FROM hosts_profiles`, nil); err != nil {
			return err
		}
		for _, profile := range profiles {
			profile = normalizeProfile(profile)
			if profile.ID == "" || profile.System || profile.ID == systemProfileID {
				continue
			}
			if err := sqlitex.Execute(conn, `INSERT INTO hosts_profiles(id, title, content, enabled, type, url, updated_at) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7)`, &sqlitex.ExecOptions{
				Args: []any{profile.ID, profile.Title, profile.Content, appdb.BoolInt(profile.Enabled), profile.Type, profile.URL, profile.UpdatedAt},
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func upsertHostProfileToSQLite(path string, profile Profile) error {
	profile = normalizeProfile(profile)
	if profile.ID == "" || profile.System || profile.ID == systemProfileID {
		return nil
	}
	return appdb.WithTx(path, "hosts", ensureHostsSchema, func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `INSERT INTO hosts_profiles(id, title, content, enabled, type, url, updated_at)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7)
ON CONFLICT(id) DO UPDATE SET
  title = excluded.title,
  content = excluded.content,
  enabled = excluded.enabled,
  type = excluded.type,
  url = excluded.url,
  updated_at = excluded.updated_at`, &sqlitex.ExecOptions{
			Args: []any{profile.ID, profile.Title, profile.Content, appdb.BoolInt(profile.Enabled), profile.Type, profile.URL, profile.UpdatedAt},
		})
	})
}

func setHostProfileEnabledInSQLite(path string, id string, enabled bool, updatedAt int64) error {
	if id == "" || id == systemProfileID {
		return nil
	}
	return appdb.WithTx(path, "hosts", ensureHostsSchema, func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `UPDATE hosts_profiles SET enabled = ?2, updated_at = ?3 WHERE id = ?1`, &sqlitex.ExecOptions{
			Args: []any{id, appdb.BoolInt(enabled), updatedAt},
		})
	})
}

func deleteHostProfileFromSQLite(path string, id string) error {
	if id == "" || id == systemProfileID {
		return nil
	}
	return appdb.WithTx(path, "hosts", ensureHostsSchema, func(conn *sqlite.Conn) error {
		return appdb.DeleteByKey(conn, "hosts_profiles", "id", id)
	})
}

func ensureHostsSchema(conn *sqlite.Conn) error {
	return sqlitex.ExecScript(conn, `
CREATE TABLE IF NOT EXISTS hosts_profiles(
  id TEXT PRIMARY KEY,
  title TEXT NOT NULL,
  content TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 0,
  type TEXT NOT NULL DEFAULT 'local',
  url TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS hosts_backups(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  created_at INTEGER NOT NULL,
  created_at_text TEXT NOT NULL,
  hosts_path TEXT NOT NULL DEFAULT '',
  content TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT ''
);
`)
}

func saveHostsBackupToSQLite(path string, backup Backup) (int64, error) {
	var insertedID int64
	err := appdb.WithTx(path, "hosts", ensureHostsSchema, func(conn *sqlite.Conn) error {
		if err := sqlitex.Execute(conn, `INSERT INTO hosts_backups(created_at, created_at_text, hosts_path, content, reason) VALUES (?1, ?2, ?3, ?4, ?5)`, &sqlitex.ExecOptions{
			Args: []any{backup.CreatedAt, backup.CreatedAtText, backup.HostsPath, backup.Content, backup.Reason},
		}); err != nil {
			return err
		}
		insertedID = conn.LastInsertRowID()
		return sqlitex.Execute(conn, `DELETE FROM hosts_backups WHERE id NOT IN (SELECT id FROM hosts_backups ORDER BY id DESC LIMIT 20)`, nil)
	})
	return insertedID, err
}

func deleteHostsBackupFromSQLite(path string, id int64) error {
	if path == "" || id <= 0 {
		return nil
	}
	return appdb.WithTx(path, "hosts", ensureHostsSchema, func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `DELETE FROM hosts_backups WHERE id = ?1`, &sqlitex.ExecOptions{
			Args: []any{id},
		})
	})
}

func loadLatestHostsBackupFromSQLite(path string) (Backup, bool, error) {
	var backup Backup
	found := false
	err := appdb.WithConn(path, "hosts", ensureHostsSchema, func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `SELECT id, created_at, created_at_text, hosts_path, content, reason FROM hosts_backups ORDER BY id DESC LIMIT 1`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				backup = scanBackup(stmt)
				found = true
				return nil
			},
		})
	})
	if err != nil {
		return Backup{}, false, err
	}
	return backup, found, nil
}

func listHostsBackupsFromSQLite(path string, limit int) ([]Backup, error) {
	if limit <= 0 {
		limit = 20
	}
	backups := []Backup{}
	err := appdb.WithConn(path, "hosts", ensureHostsSchema, func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `SELECT id, created_at, created_at_text, hosts_path, content, reason FROM hosts_backups ORDER BY id DESC LIMIT ?1`, &sqlitex.ExecOptions{
			Args: []any{limit},
			ResultFunc: func(stmt *sqlite.Stmt) error {
				backups = append(backups, scanBackup(stmt))
				return nil
			},
		})
	})
	if err != nil {
		return nil, err
	}
	return backups, nil
}

func loadHostsBackupByIDFromSQLite(path string, id int64) (Backup, bool, error) {
	if path == "" || id <= 0 {
		return Backup{}, false, nil
	}
	var backup Backup
	found := false
	err := appdb.WithConn(path, "hosts", ensureHostsSchema, func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `SELECT id, created_at, created_at_text, hosts_path, content, reason FROM hosts_backups WHERE id = ?1 LIMIT 1`, &sqlitex.ExecOptions{
			Args: []any{id},
			ResultFunc: func(stmt *sqlite.Stmt) error {
				backup = scanBackup(stmt)
				found = true
				return nil
			},
		})
	})
	if err != nil {
		return Backup{}, false, err
	}
	return backup, found, nil
}

func scanBackup(stmt *sqlite.Stmt) Backup {
	return Backup{
		ID:            stmt.ColumnInt64(0),
		CreatedAt:     stmt.ColumnInt64(1),
		CreatedAtText: stmt.ColumnText(2),
		HostsPath:     stmt.ColumnText(3),
		Content:       stmt.ColumnText(4),
		Reason:        stmt.ColumnText(5),
	}
}

func readProfiles(conn *sqlite.Conn) ([]Profile, bool, error) {
	profiles := []Profile{}
	err := sqlitex.Execute(conn, `SELECT id, title, content, enabled, type, url, updated_at FROM hosts_profiles`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			id := stmt.ColumnText(0)
			title := stmt.ColumnText(1)
			if title == "" {
				title = id
			}
			profiles = append(profiles, normalizeProfile(Profile{
				ID:        id,
				Title:     title,
				Content:   stmt.ColumnText(2),
				Enabled:   stmt.ColumnInt(3) != 0,
				Type:      stmt.ColumnText(4),
				URL:       stmt.ColumnText(5),
				UpdatedAt: stmt.ColumnInt64(6),
			}))
			return nil
		},
	})
	if err != nil || len(profiles) == 0 {
		return nil, false, err
	}
	return normalizeProfiles(profiles), true, nil
}
