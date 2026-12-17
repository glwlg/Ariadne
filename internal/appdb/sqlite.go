package appdb

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func OpenForPath(path string) (*sqlite.Conn, error) {
	dbPath := DatabasePathForPath(path)
	if strings.TrimSpace(dbPath) == "" {
		return nil, errors.New("sqlite path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	conn, err := sqlite.OpenConn(dbPath, sqlite.OpenReadWrite, sqlite.OpenCreate)
	if err != nil {
		return nil, err
	}
	if err := prepareConnection(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := initializeDatabaseOnce(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func Immediate(conn *sqlite.Conn, fn func() error) (err error) {
	end, err := sqlitex.ImmediateTransaction(conn)
	if err != nil {
		return err
	}
	defer end(&err)
	return fn()
}

func DeleteByKey(conn *sqlite.Conn, table string, keyColumn string, key any) error {
	return sqlitex.Execute(conn, "DELETE FROM "+table+" WHERE "+keyColumn+" = ?1", &sqlitex.ExecOptions{
		Args: []any{key},
	})
}

func LegacyLoadJSON(path string, key string, target any) (bool, error) {
	if strings.TrimSpace(path) != "" {
		raw, ok, err := readLegacyRawFile(path)
		if err != nil {
			return false, err
		}
		if ok {
			if err := json.Unmarshal(raw, target); err != nil {
				return false, err
			}
			return true, nil
		}
	}
	raw, ok, err := readLegacyDocumentPayload(path, key)
	if err != nil || !ok {
		return ok, err
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return false, err
	}
	return true, nil
}

func DropLegacyDocument(path string, key string) error {
	key = strings.TrimSpace(strings.ToLower(key))
	if key == "" {
		key = documentKeyForPath(path)
	}
	return WithConn(path, "state_documents", ensureSchema, func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `DELETE FROM state_documents WHERE key = ?1`, &sqlitex.ExecOptions{
			Args: []any{key},
		})
	})
}

func readLegacyDocumentPayload(path string, key string) ([]byte, bool, error) {
	if strings.TrimSpace(path) == "" {
		return nil, false, nil
	}
	dbPath := DatabasePathForPath(path)
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if strings.TrimSpace(key) != "" {
		key = strings.TrimSpace(strings.ToLower(key))
	} else {
		key = documentKeyForPath(path)
	}
	var raw []byte
	var ok bool
	err := WithConn(path, "state_documents", ensureSchema, func(conn *sqlite.Conn) error {
		var readErr error
		raw, ok, readErr = readStateDocumentPayload(conn, key)
		return readErr
	})
	return raw, ok, err
}

func BoolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func IntBool(value int) bool {
	return value != 0
}
