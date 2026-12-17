package settings

import (
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"fancun/internal/appdb"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func loadSettingsFromSQLite(path string) (AppSettings, bool, error) {
	scope := settingsScope(path)
	loaded := defaultSettings()
	hasRows := false
	err := appdb.WithConn(path, "settings", ensureSettingsSchema, func(conn *sqlite.Conn) error {
		var readErr error
		hasRows, readErr = readSettingsRows(conn, scope, &loaded)
		return readErr
	})
	if err != nil {
		return AppSettings{}, false, err
	}
	if hasRows {
		return loaded, true, nil
	}
	var legacy AppSettings
	if ok, err := appdb.LegacyLoadJSON(path, "", &legacy); err != nil || !ok {
		return AppSettings{}, false, err
	}
	if err := saveSettingsToSQLite(path, legacy); err != nil {
		return AppSettings{}, false, err
	}
	_ = appdb.DropLegacyDocument(path, "")
	return legacy, true, nil
}

func saveSettingsToSQLite(path string, value AppSettings) error {
	scope := settingsScope(path)
	return appdb.WithTx(path, "settings", ensureSettingsSchema, func(conn *sqlite.Conn) error {
		for _, stmt := range []string{
			`DELETE FROM settings2_values WHERE scope = ?1`,
			`DELETE FROM settings2_string_lists WHERE scope = ?1`,
			`DELETE FROM settings2_plugins WHERE scope = ?1`,
		} {
			if err := sqlitex.Execute(conn, stmt, &sqlitex.ExecOptions{Args: []any{scope}}); err != nil {
				return err
			}
		}
		if err := writeSettingsScalars(conn, scope, value); err != nil {
			return err
		}
		if err := writeSettingsStringLists(conn, scope, value); err != nil {
			return err
		}
		return writeSettingsPlugins(conn, scope, value.Plugins.Enabled)
	})
}

func ensureSettingsSchema(conn *sqlite.Conn) error {
	return sqlitex.ExecScript(conn, `
CREATE TABLE IF NOT EXISTS settings2_values(
  scope TEXT NOT NULL,
  path TEXT NOT NULL,
  type TEXT NOT NULL,
  text_value TEXT NOT NULL DEFAULT '',
  int_value INTEGER NOT NULL DEFAULT 0,
  bool_value INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(scope, path)
);
CREATE TABLE IF NOT EXISTS settings2_string_lists(
  scope TEXT NOT NULL,
  path TEXT NOT NULL,
  position INTEGER NOT NULL,
  value TEXT NOT NULL,
  PRIMARY KEY(scope, path, position)
);
CREATE TABLE IF NOT EXISTS settings2_plugins(
  scope TEXT NOT NULL,
  plugin_id TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(scope, plugin_id)
);
`)
}

func loadSearchSettingsReadOnlyFromSQLite(path string) (SearchSettings, bool, error) {
	dbPath := appdb.DatabasePathForPath(path)
	if strings.TrimSpace(dbPath) == "" {
		return SearchSettings{}, false, nil
	}
	conn, err := sqlite.OpenConn(dbPath, sqlite.OpenReadOnly)
	if err != nil {
		return SearchSettings{}, false, err
	}
	defer conn.Close()
	conn.SetBusyTimeout(2 * time.Second)
	scope := settingsScope(path)
	lists := map[string][]string{}
	hasRows := false
	err = sqlitex.ExecuteTransient(conn, `SELECT path, value FROM settings2_string_lists WHERE scope = ?1 AND path LIKE 'search.%' ORDER BY path, position`, &sqlitex.ExecOptions{
		Args: []any{scope},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			hasRows = true
			p := stmt.ColumnText(0)
			lists[p] = append(lists[p], stmt.ColumnText(1))
			return nil
		},
	})
	if err != nil {
		return SearchSettings{}, false, err
	}
	search := defaultSettings().Search
	if !hasRows {
		var exists int
		err = sqlitex.ExecuteTransient(conn, `SELECT 1 FROM settings2_values WHERE scope = ?1 LIMIT 1`, &sqlitex.ExecOptions{
			Args: []any{scope},
			ResultFunc: func(stmt *sqlite.Stmt) error {
				exists = stmt.ColumnInt(0)
				return nil
			},
		})
		if err != nil || exists == 0 {
			return search, false, err
		}
	}
	search.FileExcludeFolders = nonNilStrings(lists["search.fileExcludeFolders"])
	search.FileExcludePatterns = nonNilStrings(lists["search.fileExcludePatterns"])
	search.FileIncludeExtensions = nonNilStrings(lists["search.fileIncludeExtensions"])
	search.FileExcludeExtensions = nonNilStrings(lists["search.fileExcludeExtensions"])
	return search, true, nil
}

func nonNilStrings(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	return values
}

func writeSettingsScalars(conn *sqlite.Conn, scope string, value AppSettings) error {
	return walkSettings(reflect.ValueOf(value), "", func(path string, value reflect.Value) error {
		switch value.Kind() {
		case reflect.String:
			return insertSettingValue(conn, scope, path, "string", value.String(), 0, false)
		case reflect.Bool:
			return insertSettingValue(conn, scope, path, "bool", "", 0, value.Bool())
		case reflect.Int:
			return insertSettingValue(conn, scope, path, "int", "", value.Int(), false)
		default:
			return nil
		}
	})
}

func writeSettingsStringLists(conn *sqlite.Conn, scope string, value AppSettings) error {
	lists := map[string][]string{
		"screenshot.redactKeywords":    value.Screenshot.RedactKeywords,
		"search.fileExcludeFolders":    value.Search.FileExcludeFolders,
		"search.fileExcludePatterns":   value.Search.FileExcludePatterns,
		"search.fileIncludeExtensions": value.Search.FileIncludeExtensions,
		"search.fileExcludeExtensions": value.Search.FileExcludeExtensions,
	}
	paths := make([]string, 0, len(lists))
	for path := range lists {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		for position, item := range lists[path] {
			if err := sqlitex.Execute(conn, `INSERT INTO settings2_string_lists(scope, path, position, value) VALUES (?1, ?2, ?3, ?4)`, &sqlitex.ExecOptions{
				Args: []any{scope, path, position, item},
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeSettingsPlugins(conn *sqlite.Conn, scope string, plugins map[string]bool) error {
	ids := make([]string, 0, len(plugins))
	for id := range plugins {
		if id != "" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := sqlitex.Execute(conn, `INSERT INTO settings2_plugins(scope, plugin_id, enabled) VALUES (?1, ?2, ?3)`, &sqlitex.ExecOptions{
			Args: []any{scope, id, appdb.BoolInt(plugins[id])},
		}); err != nil {
			return err
		}
	}
	return nil
}

func insertSettingValue(conn *sqlite.Conn, scope string, path string, kind string, text string, integer int64, boolean bool) error {
	return sqlitex.Execute(conn, `INSERT INTO settings2_values(scope, path, type, text_value, int_value, bool_value) VALUES (?1, ?2, ?3, ?4, ?5, ?6)`, &sqlitex.ExecOptions{
		Args: []any{scope, path, kind, text, integer, appdb.BoolInt(boolean)},
	})
}

func readSettingsRows(conn *sqlite.Conn, scope string, target *AppSettings) (bool, error) {
	legacyHistoryPaths := map[string]string{
		"workMemory.sourceClipboard":      "history.clipboardEnabled",
		"workMemory.privacyMode":          "history.privacyMode",
		"workMemory.retentionDays":        "history.retentionDays",
		"workMemory.maxStorageMb":         "history.maxStorageMb",
		"workMemory.keepFavoritesForever": "history.keepFavoritesForever",
	}
	type deferredScalar struct {
		path    string
		kind    string
		text    string
		integer int64
		boolean bool
	}
	hasRows := false
	seenCanonical := map[string]bool{}
	var legacyScalars []deferredScalar
	legacyBaseURL := ""
	if err := sqlitex.Execute(conn, `SELECT path, type, text_value, int_value, bool_value FROM settings2_values WHERE scope = ?1`, &sqlitex.ExecOptions{
		Args: []any{scope},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			hasRows = true
			path := stmt.ColumnText(0)
			kind := stmt.ColumnText(1)
			text := stmt.ColumnText(2)
			integer := stmt.ColumnInt64(3)
			boolean := stmt.ColumnInt(4) != 0
			if path == "ai.baseUrl" {
				legacyBaseURL = text
			}
			if migrated, ok := legacyHistoryPaths[path]; ok {
				legacyScalars = append(legacyScalars, deferredScalar{
					path: migrated, kind: kind, text: text, integer: integer, boolean: boolean,
				})
				return nil
			}
			seenCanonical[path] = true
			return setSettingScalar(target, path, kind, text, integer, boolean)
		},
	}); err != nil {
		return false, err
	}
	for _, item := range legacyScalars {
		if seenCanonical[item.path] {
			continue
		}
		if err := setSettingScalar(target, item.path, item.kind, item.text, item.integer, item.boolean); err != nil {
			return false, err
		}
	}
	if target.AI.OCRBaseURL == "" && target.AI.OCRProvider != "ollama" && target.AI.OCRProvider != "ollama-generate" && target.AI.OCRProvider != "ollama_generate" {
		target.AI.OCRBaseURL = legacyBaseURL
	}
	lists := map[string][]string{}
	if err := sqlitex.Execute(conn, `SELECT path, value FROM settings2_string_lists WHERE scope = ?1 ORDER BY path, position`, &sqlitex.ExecOptions{
		Args: []any{scope},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			hasRows = true
			path := stmt.ColumnText(0)
			lists[path] = append(lists[path], stmt.ColumnText(1))
			return nil
		},
	}); err != nil {
		return false, err
	}
	target.Screenshot.RedactKeywords = nonNilStrings(lists["screenshot.redactKeywords"])
	target.Search.FileExcludeFolders = nonNilStrings(lists["search.fileExcludeFolders"])
	target.Search.FileExcludePatterns = nonNilStrings(lists["search.fileExcludePatterns"])
	target.Search.FileIncludeExtensions = nonNilStrings(lists["search.fileIncludeExtensions"])
	target.Search.FileExcludeExtensions = nonNilStrings(lists["search.fileExcludeExtensions"])
	target.Plugins.Enabled = map[string]bool{}
	if err := sqlitex.Execute(conn, `SELECT plugin_id, enabled FROM settings2_plugins WHERE scope = ?1`, &sqlitex.ExecOptions{
		Args: []any{scope},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			hasRows = true
			target.Plugins.Enabled[stmt.ColumnText(0)] = stmt.ColumnInt(1) != 0
			return nil
		},
	}); err != nil {
		return false, err
	}
	return hasRows, nil
}

func walkSettings(value reflect.Value, prefix string, fn func(string, reflect.Value) error) error {
	if value.Kind() == reflect.Pointer {
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return nil
	}
	valueType := value.Type()
	for index := 0; index < value.NumField(); index++ {
		field := valueType.Field(index)
		if !field.IsExported() {
			continue
		}
		name := jsonFieldName(field)
		if name == "" || name == "-" {
			continue
		}
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		fieldValue := value.Field(index)
		switch fieldValue.Kind() {
		case reflect.Struct:
			if err := walkSettings(fieldValue, path, fn); err != nil {
				return err
			}
		case reflect.String, reflect.Bool, reflect.Int:
			if err := fn(path, fieldValue); err != nil {
				return err
			}
		}
	}
	return nil
}

func setSettingScalar(target *AppSettings, path string, kind string, text string, integer int64, boolean bool) error {
	field, ok := settingFieldByPath(reflect.ValueOf(target).Elem(), strings.Split(path, "."))
	if !ok || !field.CanSet() {
		return nil
	}
	switch field.Kind() {
	case reflect.String:
		if kind == "string" {
			field.SetString(text)
		}
	case reflect.Bool:
		if kind == "bool" {
			field.SetBool(boolean)
		}
	case reflect.Int:
		if kind == "int" {
			field.SetInt(integer)
		} else if parsed, err := strconv.ParseInt(text, 10, 64); err == nil {
			field.SetInt(parsed)
		}
	default:
		return fmt.Errorf("unsupported setting field %s", path)
	}
	return nil
}

func settingFieldByPath(value reflect.Value, parts []string) (reflect.Value, bool) {
	if len(parts) == 0 {
		return reflect.Value{}, false
	}
	if value.Kind() == reflect.Pointer {
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return reflect.Value{}, false
	}
	valueType := value.Type()
	for index := 0; index < value.NumField(); index++ {
		fieldType := valueType.Field(index)
		if jsonFieldName(fieldType) != parts[0] {
			continue
		}
		field := value.Field(index)
		if len(parts) == 1 {
			return field, true
		}
		return settingFieldByPath(field, parts[1:])
	}
	return reflect.Value{}, false
}

func jsonFieldName(field reflect.StructField) string {
	tag := field.Tag.Get("json")
	if tag == "" {
		return field.Name
	}
	name, _, _ := strings.Cut(tag, ",")
	return name
}

func settingsScope(path string) string {
	base := filepath.Base(strings.TrimSpace(path))
	ext := filepath.Ext(base)
	scope := strings.TrimSuffix(base, ext)
	scope = strings.TrimSpace(strings.ToLower(scope))
	if scope == "" {
		return "settings"
	}
	return scope
}
