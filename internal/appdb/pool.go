package appdb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

const (
	defaultPoolSize      = 3
	defaultBusyTimeout   = 5 * time.Second
	currentSchemaVersion = 1
)

type managedPool struct {
	dbPath   string
	pool     *sqlitex.Pool
	schemaMu sync.Mutex
	schemas  map[string]bool
}

var (
	poolsMu              sync.Mutex
	pools                = map[string]*managedPool{}
	forcePoolDuringTests bool
)

func shouldUsePool() bool {
	if forcePoolDuringTests {
		return true
	}
	// On Windows, Go's t.TempDir() cleanup fails if a pooled handle stays open
	// after unrelated package tests exit. Always pool in production and on Linux.
	if runtime.GOOS == "windows" && testing.Testing() {
		return false
	}
	return true
}

func normalizePoolKey(dbPath string) string {
	clean := filepath.Clean(strings.TrimSpace(dbPath))
	if runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func prepareConnection(conn *sqlite.Conn) error {
	conn.SetBusyTimeout(defaultBusyTimeout)
	for _, pragma := range []string{
		`PRAGMA foreign_keys = ON`,
		`PRAGMA synchronous = NORMAL`,
		`PRAGMA temp_store = MEMORY`,
		`PRAGMA cache_size = -8000`,
		`PRAGMA journal_size_limit = 16777216`,
	} {
		if err := sqlitex.ExecuteTransient(conn, pragma, nil); err != nil {
			return err
		}
	}
	return nil
}

func initializeDatabaseOnce(conn *sqlite.Conn) error {
	if err := sqlitex.ExecuteTransient(conn, `PRAGMA journal_mode = WAL`, nil); err != nil {
		return err
	}
	var userVersion int
	if err := sqlitex.ExecuteTransient(conn, `PRAGMA user_version`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			userVersion = stmt.ColumnInt(0)
			return nil
		},
	}); err != nil {
		return err
	}
	if userVersion < currentSchemaVersion {
		if err := Immediate(conn, func() error {
			for _, stmt := range []string{
				`DROP INDEX IF EXISTS idx_hosts_backups_created_at`,
				`DROP INDEX IF EXISTS idx_api_testing_state_updated_at`,
				`DROP INDEX IF EXISTS idx_state_documents_updated_at`,
				`DROP INDEX IF EXISTS idx_clipboard_entries_type`,
				`DROP INDEX IF EXISTS idx_capture_entries_source`,
				`DROP INDEX IF EXISTS idx_image_index_indexed_at`,
				`DROP INDEX IF EXISTS idx_search_usage_last_used_at`,
				`DROP INDEX IF EXISTS idx_hosts_profiles_enabled`,
				`DROP INDEX IF EXISTS idx_launchers_name`,
			} {
				if err := sqlitex.ExecuteTransient(conn, stmt, nil); err != nil {
					return err
				}
			}
			return sqlitex.ExecuteTransient(conn, `PRAGMA user_version = 1`, nil)
		}); err != nil {
			return err
		}
	}
	_ = sqlitex.ExecuteTransient(conn, `PRAGMA optimize = 0x10002`, nil)
	return nil
}

func getOrCreatePool(dbPath string) (*managedPool, error) {
	key := normalizePoolKey(dbPath)
	poolsMu.Lock()
	if existing, ok := pools[key]; ok {
		poolsMu.Unlock()
		return existing, nil
	}
	poolsMu.Unlock()

	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	pool, err := sqlitex.NewPool(dbPath, sqlitex.PoolOptions{
		Flags:       sqlite.OpenReadWrite | sqlite.OpenCreate,
		PoolSize:    defaultPoolSize,
		PrepareConn: prepareConnection,
	})
	if err != nil {
		return nil, err
	}
	conn, err := pool.Take(context.Background())
	if err != nil {
		_ = pool.Close()
		return nil, err
	}
	initErr := initializeDatabaseOnce(conn)
	pool.Put(conn)
	if initErr != nil {
		_ = pool.Close()
		return nil, initErr
	}

	created := &managedPool{
		dbPath:  dbPath,
		pool:    pool,
		schemas: map[string]bool{},
	}

	poolsMu.Lock()
	if existing, ok := pools[key]; ok {
		poolsMu.Unlock()
		_ = pool.Close()
		return existing, nil
	}
	pools[key] = created
	poolsMu.Unlock()
	return created, nil
}

func (m *managedPool) ensureSchemaOnce(conn *sqlite.Conn, schemaName string, ensure func(*sqlite.Conn) error) error {
	if ensure == nil {
		return nil
	}
	if schemaName == "" {
		return ensure(conn)
	}
	m.schemaMu.Lock()
	defer m.schemaMu.Unlock()
	if m.schemas[schemaName] {
		return nil
	}
	if err := ensure(conn); err != nil {
		return err
	}
	m.schemas[schemaName] = true
	return nil
}

// WithConn borrows a pooled connection for the database associated with path,
// ensures schemaName once per pool lifetime, and invokes fn.
func WithConn(path string, schemaName string, ensure func(*sqlite.Conn) error, fn func(*sqlite.Conn) error) error {
	dbPath := DatabasePathForPath(path)
	if strings.TrimSpace(dbPath) == "" {
		return errors.New("sqlite path is empty")
	}
	if !shouldUsePool() {
		conn, err := OpenForPath(path)
		if err != nil {
			return err
		}
		defer conn.Close()
		if ensure != nil {
			if err := ensure(conn); err != nil {
				return err
			}
		}
		return fn(conn)
	}
	mp, err := getOrCreatePool(dbPath)
	if err != nil {
		return err
	}
	conn, err := mp.pool.Take(context.Background())
	if err != nil {
		return err
	}
	defer mp.pool.Put(conn)
	if err := mp.ensureSchemaOnce(conn, schemaName, ensure); err != nil {
		return err
	}
	return fn(conn)
}

// WithTx borrows a pooled connection, ensures schemaName once, and runs fn
// inside a BEGIN IMMEDIATE transaction.
func WithTx(path string, schemaName string, ensure func(*sqlite.Conn) error, fn func(*sqlite.Conn) error) error {
	return WithConn(path, schemaName, ensure, func(conn *sqlite.Conn) error {
		return Immediate(conn, func() error {
			return fn(conn)
		})
	})
}

// Maintain performs incremental vacuum (upgrading legacy auto_vacuum=NONE once),
// truncates the WAL, and updates SQLite query planner statistics.
func Maintain(path string) error {
	dbPath := DatabasePathForPath(path)
	if strings.TrimSpace(dbPath) == "" {
		return nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return WithConn(path, "", nil, func(conn *sqlite.Conn) error {
		var autoVacuum, pageCount, freelistCount int
		_ = sqlitex.ExecuteTransient(conn, `PRAGMA auto_vacuum`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error { autoVacuum = stmt.ColumnInt(0); return nil },
		})
		_ = sqlitex.ExecuteTransient(conn, `PRAGMA page_count`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error { pageCount = stmt.ColumnInt(0); return nil },
		})
		_ = sqlitex.ExecuteTransient(conn, `PRAGMA freelist_count`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error { freelistCount = stmt.ColumnInt(0); return nil },
		})
		if autoVacuum == 0 {
			if err := sqlitex.ExecuteTransient(conn, `PRAGMA auto_vacuum = INCREMENTAL`, nil); err == nil {
				_ = sqlitex.ExecuteTransient(conn, `VACUUM`, nil)
			}
		} else if freelistCount > 1024 && pageCount > 0 && freelistCount*4 >= pageCount {
			_ = sqlitex.ExecuteTransient(conn, `VACUUM`, nil)
		} else if freelistCount > 0 {
			_ = sqlitex.ExecuteTransient(conn, `PRAGMA incremental_vacuum(200)`, nil)
		}
		_ = sqlitex.ExecuteTransient(conn, `PRAGMA wal_checkpoint(TRUNCATE)`, nil)
		_ = sqlitex.ExecuteTransient(conn, `PRAGMA optimize`, nil)
		return nil
	})
}

func closeManagedPool(mp *managedPool) {
	if mp == nil || mp.pool == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	if conn, err := mp.pool.Take(ctx); err == nil {
		_ = sqlitex.ExecuteTransient(conn, `PRAGMA optimize`, nil)
		_ = sqlitex.ExecuteTransient(conn, `PRAGMA wal_checkpoint(TRUNCATE)`, nil)
		mp.pool.Put(conn)
	}
	cancel()
	_ = mp.pool.Close()
}

// CloseForPath flushes and closes the pooled database associated with path.
func CloseForPath(path string) {
	dbPath := DatabasePathForPath(path)
	if strings.TrimSpace(dbPath) == "" {
		return
	}
	key := normalizePoolKey(dbPath)
	poolsMu.Lock()
	mp, ok := pools[key]
	if ok {
		delete(pools, key)
	}
	poolsMu.Unlock()
	if ok {
		closeManagedPool(mp)
	}
}

// CloseUnderDir flushes and closes any pooled database stored inside dir.
func CloseUnderDir(dir string) {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		return
	}
	cleanDir = filepath.Clean(cleanDir)
	var toClose []*managedPool
	poolsMu.Lock()
	for key, mp := range pools {
		if pathWithinDir(mp.dbPath, cleanDir) {
			toClose = append(toClose, mp)
			delete(pools, key)
		}
	}
	poolsMu.Unlock()
	for _, mp := range toClose {
		closeManagedPool(mp)
	}
}

// CloseAll flushes and closes all open SQLite pools.
func CloseAll() {
	poolsMu.Lock()
	all := make([]*managedPool, 0, len(pools))
	for key, mp := range pools {
		all = append(all, mp)
		delete(pools, key)
	}
	poolsMu.Unlock()
	for _, mp := range all {
		closeManagedPool(mp)
	}
}

func pathWithinDir(target string, dir string) bool {
	rel, err := filepath.Rel(dir, filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}
