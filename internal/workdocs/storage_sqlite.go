package workdocs

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fancun/internal/appdb"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

const workdocsSchemaVersion = "workdocs_v1"

const workdocsSchemaSQL = `
CREATE TABLE IF NOT EXISTS wd_workspaces (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  root_path TEXT NOT NULL UNIQUE,
  is_onedrive INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  last_indexed_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS wd_pinned_projects (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL,
  name TEXT NOT NULL,
  rel_path TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_wd_pinned_ws ON wd_pinned_projects(workspace_id);

CREATE TABLE IF NOT EXISTS wd_documents (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL,
  rel_path TEXT NOT NULL,
  full_path TEXT NOT NULL,
  name TEXT NOT NULL,
  dir_rel TEXT NOT NULL,
  kind TEXT NOT NULL,
  ext TEXT NOT NULL,
  size INTEGER NOT NULL,
  mod_time INTEGER NOT NULL,
  cloud_only INTEGER NOT NULL DEFAULT 0,
  extracted_text TEXT NOT NULL DEFAULT '',
  excerpt TEXT NOT NULL DEFAULT '',
  outline_json TEXT NOT NULL DEFAULT '[]',
  ocr_indexed INTEGER NOT NULL DEFAULT 0,
  page_count INTEGER NOT NULL DEFAULT 0,
  sheet_names_json TEXT NOT NULL DEFAULT '[]',
  tags_json TEXT NOT NULL DEFAULT '[]',
  note TEXT NOT NULL DEFAULT '',
  starred INTEGER NOT NULL DEFAULT 0,
  version_group_key TEXT NOT NULL DEFAULT '',
  version_label TEXT NOT NULL DEFAULT '',
  mcp_read_count INTEGER NOT NULL DEFAULT 0,
  indexed_at INTEGER NOT NULL DEFAULT 0,
  UNIQUE(workspace_id, rel_path)
);
CREATE INDEX IF NOT EXISTS idx_wd_docs_ws_dir ON wd_documents(workspace_id, dir_rel);
CREATE INDEX IF NOT EXISTS idx_wd_docs_group ON wd_documents(workspace_id, version_group_key);

CREATE TABLE IF NOT EXISTS wd_redaction_entries (
  id TEXT PRIMARY KEY,
  plaintext TEXT NOT NULL UNIQUE,
  category TEXT NOT NULL,
  token TEXT NOT NULL UNIQUE,
  source TEXT NOT NULL DEFAULT 'personal',
  rehydratable INTEGER NOT NULL DEFAULT 1,
  built_in INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS wd_runtime_tokens (
  token TEXT PRIMARY KEY,
  plaintext TEXT NOT NULL UNIQUE,
  category TEXT NOT NULL,
  rehydratable INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS wd_dir_policies (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL,
  rel_path TEXT NOT NULL,
  access TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  UNIQUE(workspace_id, rel_path)
);

CREATE TABLE IF NOT EXISTS wd_config (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS wd_snapshots (
  id TEXT PRIMARY KEY,
  doc_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  rel_path TEXT NOT NULL,
  file_name TEXT NOT NULL,
  backup_path TEXT NOT NULL,
  before_bytes INTEGER NOT NULL DEFAULT 0,
  after_bytes INTEGER NOT NULL DEFAULT 0,
  restored_tokens INTEGER NOT NULL DEFAULT 0,
  blocked_secrets INTEGER NOT NULL DEFAULT 0,
  diff_preview TEXT NOT NULL DEFAULT '',
  added_lines INTEGER NOT NULL DEFAULT 0,
  removed_lines INTEGER NOT NULL DEFAULT 0,
  client_name TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_wd_snap_doc ON wd_snapshots(doc_id, created_at DESC);

CREATE TABLE IF NOT EXISTS wd_audit_log (
  id TEXT PRIMARY KEY,
  timestamp INTEGER NOT NULL,
  client_name TEXT NOT NULL DEFAULT '',
  tool TEXT NOT NULL,
  doc_id TEXT NOT NULL DEFAULT '',
  target_display TEXT NOT NULL DEFAULT '',
  rel_path TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'ok',
  redacted_count INTEGER NOT NULL DEFAULT 0,
  restored_count INTEGER NOT NULL DEFAULT 0,
  snapshot_id TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_wd_audit_ts ON wd_audit_log(timestamp DESC);

CREATE TABLE IF NOT EXISTS wd_compliance_logs (
  id TEXT PRIMARY KEY,
  timestamp INTEGER NOT NULL,
  channel TEXT NOT NULL,
  action TEXT NOT NULL,
  target_name TEXT NOT NULL DEFAULT '',
  hit_total INTEGER NOT NULL DEFAULT 0,
  category_counts_json TEXT NOT NULL DEFAULT '{}',
  scrubbed_metadata INTEGER NOT NULL DEFAULT 0,
  audit_status TEXT NOT NULL DEFAULT 'passed',
  reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_wd_compliance_ts ON wd_compliance_logs(timestamp DESC);
`

func ensureWorkdocsSchema(conn *sqlite.Conn) error {
	if err := sqlitex.ExecScript(conn, workdocsSchemaSQL); err != nil {
		return err
	}
	// Backfill `source` column for pre-existing databases without failing if already present.
	_ = sqlitex.Execute(conn, `ALTER TABLE wd_redaction_entries ADD COLUMN source TEXT NOT NULL DEFAULT 'personal';`, nil)
	return nil
}

func defaultStorageDir() string {
	if env := strings.TrimSpace(os.Getenv("FANCUN_WORKDOCS_DIR")); env != "" {
		return env
	}
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		return filepath.Join(appData, "Fancun")
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "Fancun")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".fancun")
}

func shortHex(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])[:8]
}

func randomHex(nBytes int) string {
	if nBytes <= 0 {
		return ""
	}
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		out := make([]byte, 0, nBytes)
		seed := fmt.Sprintf("%d", time.Now().UnixNano())
		for len(out) < nBytes {
			sum := sha256.Sum256([]byte(seed))
			need := nBytes - len(out)
			if need > len(sum) {
				need = len(sum)
			}
			out = append(out, sum[:need]...)
			seed = hex.EncodeToString(sum[:])
		}
		return hex.EncodeToString(out)
	}
	return hex.EncodeToString(buf)
}

func (s *Service) withDB(fn func(conn *sqlite.Conn) error) error {
	return appdb.WithConn(s.dbPath, workdocsSchemaVersion, ensureWorkdocsSchema, fn)
}

func (s *Service) loadAllFromDB() error {
	return s.withDB(func(conn *sqlite.Conn) error {
		// Workspaces
		var workspaces []Workspace
		err := sqlitex.Execute(conn, `SELECT id, name, root_path, is_onedrive, created_at, last_indexed_at FROM wd_workspaces ORDER BY created_at ASC;`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				workspaces = append(workspaces, Workspace{
					ID:            stmt.ColumnText(0),
					Name:          stmt.ColumnText(1),
					RootPath:      stmt.ColumnText(2),
					IsOneDrive:    appdb.IntBool(stmt.ColumnInt(3)),
					CreatedAt:     stmt.ColumnInt64(4),
					LastIndexedAt: stmt.ColumnInt64(5),
				})
				return nil
			},
		})
		if err != nil {
			return err
		}

		// Pinned projects
		var pins []PinnedProject
		err = sqlitex.Execute(conn, `SELECT id, workspace_id, name, rel_path, created_at FROM wd_pinned_projects ORDER BY created_at ASC;`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				pins = append(pins, PinnedProject{
					ID:          stmt.ColumnText(0),
					WorkspaceID: stmt.ColumnText(1),
					Name:        stmt.ColumnText(2),
					RelPath:     stmt.ColumnText(3),
					CreatedAt:   stmt.ColumnInt64(4),
				})
				return nil
			},
		})
		if err != nil {
			return err
		}

		// Documents
		docs := make(map[string]Document)
		err = sqlitex.Execute(conn, `
SELECT id, workspace_id, rel_path, full_path, name, dir_rel, kind, ext, size, mod_time,
       cloud_only, extracted_text, excerpt, outline_json, ocr_indexed, page_count,
       sheet_names_json, tags_json, note, starred, version_group_key, version_label,
       mcp_read_count, indexed_at
FROM wd_documents;`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				d := Document{
					ID:              stmt.ColumnText(0),
					WorkspaceID:     stmt.ColumnText(1),
					RelPath:         stmt.ColumnText(2),
					FullPath:        stmt.ColumnText(3),
					Name:            stmt.ColumnText(4),
					DirRel:          stmt.ColumnText(5),
					Kind:            DocKind(stmt.ColumnText(6)),
					Ext:             stmt.ColumnText(7),
					Size:            stmt.ColumnInt64(8),
					ModTime:         stmt.ColumnInt64(9),
					CloudOnly:       appdb.IntBool(stmt.ColumnInt(10)),
					ExtractedText:   stmt.ColumnText(11),
					Excerpt:         stmt.ColumnText(12),
					OCRIndexed:      appdb.IntBool(stmt.ColumnInt(14)),
					PageCount:       stmt.ColumnInt(15),
					Note:            stmt.ColumnText(18),
					Starred:         appdb.IntBool(stmt.ColumnInt(19)),
					VersionGroupKey: stmt.ColumnText(20),
					VersionLabel:    stmt.ColumnText(21),
					MCPReadCount:    stmt.ColumnInt(22),
					IndexedAt:       stmt.ColumnInt64(23),
				}
				_ = json.Unmarshal([]byte(stmt.ColumnText(13)), &d.Outline)
				_ = json.Unmarshal([]byte(stmt.ColumnText(16)), &d.SheetNames)
				_ = json.Unmarshal([]byte(stmt.ColumnText(17)), &d.Tags)
				docs[d.ID] = d
				return nil
			},
		})
		if err != nil {
			return err
		}

		// Redaction entries (transparently decrypts AES-256-GCM rows & migrates legacy plaintext rows)
		var entries []RedactionEntry
		var legacyMigrateIDs []int
		err = sqlitex.Execute(conn, `SELECT id, plaintext, category, token, source, rehydratable, built_in, created_at FROM wd_redaction_entries ORDER BY created_at ASC;`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				rawPlain := stmt.ColumnText(1)
				plain := rawPlain
				wasLegacy := false
				if strings.HasPrefix(rawPlain, encryptedValuePrefix) {
					if s.cipher == nil {
						log.Printf("workdocs: skipping encrypted redaction entry %s because vault cipher is unavailable", stmt.ColumnText(0))
						return nil
					}
					dec, legacy, decErr := s.cipher.Decrypt(rawPlain)
					if decErr != nil {
						log.Printf("workdocs: failed to decrypt redaction entry %s: %v", stmt.ColumnText(0), decErr)
						return nil
					}
					plain = dec
					wasLegacy = legacy
				} else if s.cipher != nil {
					wasLegacy = true
				}
				src := strings.TrimSpace(stmt.ColumnText(4))
				if src == "" {
					src = "personal"
				}
				e := RedactionEntry{
					ID:           stmt.ColumnText(0),
					Plaintext:    plain,
					Category:     RedactionCategory(stmt.ColumnText(2)),
					Token:        stmt.ColumnText(3),
					Source:       src,
					Rehydratable: appdb.IntBool(stmt.ColumnInt(5)),
					BuiltIn:      appdb.IntBool(stmt.ColumnInt(6)),
					CreatedAt:    stmt.ColumnInt64(7),
				}
				if wasLegacy && s.cipher != nil && !e.BuiltIn {
					legacyMigrateIDs = append(legacyMigrateIDs, len(entries))
				}
				entries = append(entries, e)
				return nil
			},
		})
		if err != nil {
			return err
		}
		if len(legacyMigrateIDs) > 0 && s.cipher != nil {
			for _, idx := range legacyMigrateIDs {
				e := entries[idx]
				enc := s.cipher.Encrypt(e.Plaintext)
				_ = sqlitex.Execute(conn, `UPDATE wd_redaction_entries SET plaintext = ?1 WHERE id = ?2;`, &sqlitex.ExecOptions{
					Args: []any{enc, e.ID},
				})
			}
		}
		// Auto-clean legacy built_in=1 auto-learned rows so the Global Dictionary stays
		// strictly user-curated (real-time regex & local AI interception run directly without
		// duplicating entries into wd_redaction_entries; user-added built_in=0 rows are untouched).
		cleanedEntries := make([]RedactionEntry, 0, len(entries))
		for _, e := range entries {
			if e.BuiltIn {
				_ = sqlitex.Execute(conn, `DELETE FROM wd_redaction_entries WHERE id = ?1;`, &sqlitex.ExecOptions{
					Args: []any{e.ID},
				})
				continue
			}
			cleanedEntries = append(cleanedEntries, e)
		}
		entries = cleanedEntries

		// Auto-repair any entry whose token prefix fell out of sync with its category
		// (e.g. category changed from term -> org while token remained ⟪TERM_001⟫).
		for i := range entries {
			if entries[i].Category != "" && !tokenMatchesCategory(entries[i].Token, entries[i].Category) {
				if reclaimed := findOrphanedGroupRootToken(entries, entries[i].ID, entries[i].Plaintext, entries[i].Category); reclaimed != "" {
					entries[i].Token = reclaimed
				} else {
					entries[i].Token = nextTokenForEntries(entries, entries[i].Category)
				}
				_ = sqlitex.Execute(conn, `UPDATE wd_redaction_entries SET token = ?1 WHERE id = ?2;`, &sqlitex.ExecOptions{
					Args: []any{entries[i].Token, entries[i].ID},
				})
			}
		}
		// Auto-repair any standalone entry whose token drifted away from its orphaned child
		// alias group (e.g. `⟪ORG_021⟫` or `⟪集团总部⟫` alongside orphaned `⟪ORG_001_001⟫/002/003`).
		if repairedIdxs := repairOrphanedGroupRoots(entries); len(repairedIdxs) > 0 {
			for _, idx := range repairedIdxs {
				_ = sqlitex.Execute(conn, `UPDATE wd_redaction_entries SET token = ?1 WHERE id = ?2;`, &sqlitex.ExecOptions{
					Args: []any{"__tmp__" + entries[idx].ID, entries[idx].ID},
				})
			}
			for _, idx := range repairedIdxs {
				_ = sqlitex.Execute(conn, `UPDATE wd_redaction_entries SET token = ?1 WHERE id = ?2;`, &sqlitex.ExecOptions{
					Args: []any{entries[idx].Token, entries[idx].ID},
				})
			}
		}

		// Dir policies
		var policies []DirPolicy
		err = sqlitex.Execute(conn, `SELECT id, workspace_id, rel_path, access, created_at FROM wd_dir_policies ORDER BY created_at ASC;`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				policies = append(policies, DirPolicy{
					ID:          stmt.ColumnText(0),
					WorkspaceID: stmt.ColumnText(1),
					RelPath:     stmt.ColumnText(2),
					Access:      DirAccess(stmt.ColumnText(3)),
					CreatedAt:   stmt.ColumnInt64(4),
				})
				return nil
			},
		})
		if err != nil {
			return err
		}

		// Config (rules, mcp, excluded_dirs, ui_state, local_model_config, safe_desk_config)
		rules := DefaultBuiltInRules()
		mcpCfg := DefaultMCPConfig()
		localModelCfg := DefaultLocalModelConfig()
		safeDeskCfg := DefaultSafeDeskConfig()
		var excludedDirs []ExcludedDir
		var uiState UIState
		_ = sqlitex.Execute(conn, `SELECT key, value FROM wd_config;`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				switch stmt.ColumnText(0) {
				case "builtin_rules":
					_ = json.Unmarshal([]byte(stmt.ColumnText(1)), &rules)
				case "mcp_config":
					_ = json.Unmarshal([]byte(stmt.ColumnText(1)), &mcpCfg)
				case "local_model_config":
					_ = json.Unmarshal([]byte(stmt.ColumnText(1)), &localModelCfg)
				case "safe_desk_config":
					loaded := DefaultSafeDeskConfig()
					loaded.ConfigVersion = 0
					_ = json.Unmarshal([]byte(stmt.ColumnText(1)), &loaded)
					safeDeskCfg = loaded
				case "excluded_dirs":
					_ = json.Unmarshal([]byte(stmt.ColumnText(1)), &excludedDirs)
				case "ui_state":
					_ = json.Unmarshal([]byte(stmt.ColumnText(1)), &uiState)
				}
				return nil
			},
		})
		safeDeskCfg = normalizeSafeDeskConfig(safeDeskCfg)
		// Decrypt OCR.APIKey and transparently migrate legacy plaintext API key to encrypted form.
		if rawKey := safeDeskCfg.OCR.APIKey; rawKey != "" {
			if strings.HasPrefix(rawKey, encryptedValuePrefix) {
				if s.cipher == nil {
					log.Printf("workdocs: vault cipher unavailable; clearing undecryptable OCR.APIKey")
					safeDeskCfg.OCR.APIKey = ""
				} else if dec, _, decErr := s.cipher.Decrypt(rawKey); decErr != nil {
					log.Printf("workdocs: failed to decrypt OCR.APIKey: %v", decErr)
					safeDeskCfg.OCR.APIKey = ""
				} else {
					safeDeskCfg.OCR.APIKey = dec
				}
			} else if s.cipher != nil {
				migratedCfg := safeDeskCfg
				migratedCfg.OCR.APIKey = s.cipher.Encrypt(rawKey)
				if rawJSON, mErr := json.Marshal(migratedCfg); mErr == nil {
					_ = sqlitex.Execute(conn, `INSERT OR REPLACE INTO wd_config(key, value) VALUES('safe_desk_config', ?1);`, &sqlitex.ExecOptions{
						Args: []any{string(rawJSON)},
					})
				}
			}
		}
		localModelCfg.Threshold = clampModelThreshold(localModelCfg.Threshold)
		if mcpCfg.Token == "" {
			mcpCfg.Token = "fc_mcp_" + randomHex(16)
			raw, _ := json.Marshal(mcpCfg)
			_ = sqlitex.Execute(conn, `INSERT OR REPLACE INTO wd_config(key, value) VALUES('mcp_config', ?1);`, &sqlitex.ExecOptions{
				Args: []any{string(raw)},
			})
		}
		if mcpCfg.Port <= 0 {
			mcpCfg.Port = 18765
		}
		if mcpCfg.SnapshotKeep <= 0 {
			mcpCfg.SnapshotKeep = 20
		}

		// Snapshots
		var snaps []OverwriteSnapshot
		err = sqlitex.Execute(conn, `
SELECT id, doc_id, workspace_id, rel_path, file_name, backup_path, before_bytes, after_bytes,
       restored_tokens, blocked_secrets, diff_preview, added_lines, removed_lines, client_name, created_at
FROM wd_snapshots ORDER BY created_at DESC LIMIT 200;`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				snaps = append(snaps, OverwriteSnapshot{
					ID:             stmt.ColumnText(0),
					DocID:          stmt.ColumnText(1),
					WorkspaceID:    stmt.ColumnText(2),
					RelPath:        stmt.ColumnText(3),
					FileName:       stmt.ColumnText(4),
					BackupPath:     stmt.ColumnText(5),
					BeforeBytes:    stmt.ColumnInt64(6),
					AfterBytes:     stmt.ColumnInt64(7),
					RestoredTokens: stmt.ColumnInt(8),
					BlockedSecrets: stmt.ColumnInt(9),
					DiffPreview:    stmt.ColumnText(10),
					AddedLines:     stmt.ColumnInt(11),
					RemovedLines:   stmt.ColumnInt(12),
					ClientName:     stmt.ColumnText(13),
					CreatedAt:      stmt.ColumnInt64(14),
				})
				return nil
			},
		})
		if err != nil {
			return err
		}

		// Audit log
		var audits []AuditEntry
		err = sqlitex.Execute(conn, `
SELECT id, timestamp, client_name, tool, doc_id, target_display, rel_path, status,
       redacted_count, restored_count, snapshot_id, detail
FROM wd_audit_log ORDER BY timestamp DESC LIMIT 300;`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				audits = append(audits, AuditEntry{
					ID:            stmt.ColumnText(0),
					Timestamp:     stmt.ColumnInt64(1),
					ClientName:    stmt.ColumnText(2),
					Tool:          stmt.ColumnText(3),
					DocID:         stmt.ColumnText(4),
					TargetDisplay: stmt.ColumnText(5),
					RelPath:       stmt.ColumnText(6),
					Status:        stmt.ColumnText(7),
					RedactedCount: stmt.ColumnInt(8),
					RestoredCount: stmt.ColumnInt(9),
					SnapshotID:    stmt.ColumnText(10),
					Detail:        stmt.ColumnText(11),
				})
				return nil
			},
		})
		if err != nil {
			return err
		}

		// Persisted reversible runtime tokens (kept completely separate from Global Dictionary UI)
		var runtimeTokens []RedactionEntry
		var legacyRuntime []RedactionEntry
		_ = sqlitex.Execute(conn, `SELECT token, plaintext, category, rehydratable, created_at FROM wd_runtime_tokens ORDER BY created_at ASC;`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				rawPlain := stmt.ColumnText(1)
				plain := rawPlain
				wasLegacy := false
				if strings.HasPrefix(rawPlain, encryptedValuePrefix) {
					if s.cipher == nil {
						log.Printf("workdocs: skipping encrypted runtime token %s because vault cipher is unavailable", stmt.ColumnText(0))
						return nil
					}
					dec, legacy, decErr := s.cipher.Decrypt(rawPlain)
					if decErr != nil {
						log.Printf("workdocs: failed to decrypt runtime token %s: %v", stmt.ColumnText(0), decErr)
						return nil
					}
					plain = dec
					wasLegacy = legacy
				} else if s.cipher != nil {
					wasLegacy = true
				}
				e := RedactionEntry{
					Token:        stmt.ColumnText(0),
					Plaintext:    plain,
					Category:     RedactionCategory(stmt.ColumnText(2)),
					Rehydratable: appdb.IntBool(stmt.ColumnInt(3)),
					BuiltIn:      true,
					CreatedAt:    stmt.ColumnInt64(4),
				}
				if wasLegacy && s.cipher != nil {
					legacyRuntime = append(legacyRuntime, e)
				}
				runtimeTokens = append(runtimeTokens, e)
				return nil
			},
		})
		if len(legacyRuntime) > 0 && s.cipher != nil {
			for _, e := range legacyRuntime {
				_ = sqlitex.Execute(conn, `UPDATE wd_runtime_tokens SET plaintext = ?1 WHERE token = ?2;`, &sqlitex.ExecOptions{
					Args: []any{s.cipher.Encrypt(e.Plaintext), e.Token},
				})
			}
		}

		// Zero-plaintext local compliance proof logs
		var complianceLogs []ComplianceLogEntry
		_ = sqlitex.Execute(conn, `SELECT id, timestamp, channel, action, target_name, hit_total, category_counts_json, scrubbed_metadata, audit_status, reason FROM wd_compliance_logs ORDER BY timestamp DESC LIMIT 1000;`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				var cats map[string]int
				_ = json.Unmarshal([]byte(stmt.ColumnText(6)), &cats)
				complianceLogs = append(complianceLogs, ComplianceLogEntry{
					ID:               stmt.ColumnText(0),
					Timestamp:        stmt.ColumnInt64(1),
					Channel:          stmt.ColumnText(2),
					Action:           stmt.ColumnText(3),
					TargetName:       stmt.ColumnText(4),
					HitTotal:         stmt.ColumnInt(5),
					CategoryCounts:   cats,
					ScrubbedMetadata: stmt.ColumnInt(7),
					AuditStatus:      stmt.ColumnText(8),
					Reason:           stmt.ColumnText(9),
				})
				return nil
			},
		})

		s.mu.Lock()
		s.workspaces = workspaces
		s.pinned = pins
		s.docs = docs
		s.dictEntries = entries
		s.dirPolicies = policies
		s.excludedDirs = excludedDirs
		s.rules = rules
		s.mcpConfig = mcpCfg
		s.localModelCfg = localModelCfg
		s.safeDeskCfg = safeDeskCfg
		s.uiState = uiState
		s.snapshots = snaps
		s.audits = audits
		s.complianceLogs = complianceLogs
		s.recountWorkspaceDocsLocked()
		s.mu.Unlock()

		s.redactor.Reload(rules, entries)
		s.redactor.LoadRuntimeTokens(runtimeTokens)
		return nil
	})
}

func (s *Service) persistDocument(d Document) error {
	outlineJSON, _ := json.Marshal(d.Outline)
	sheetsJSON, _ := json.Marshal(d.SheetNames)
	tagsJSON, _ := json.Marshal(d.Tags)
	return s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `
INSERT OR REPLACE INTO wd_documents(
  id, workspace_id, rel_path, full_path, name, dir_rel, kind, ext, size, mod_time,
  cloud_only, extracted_text, excerpt, outline_json, ocr_indexed, page_count,
  sheet_names_json, tags_json, note, starred, version_group_key, version_label,
  mcp_read_count, indexed_at
) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15,?16,?17,?18,?19,?20,?21,?22,?23,?24);`, &sqlitex.ExecOptions{
			Args: []any{
				d.ID, d.WorkspaceID, d.RelPath, d.FullPath, d.Name, d.DirRel, string(d.Kind), d.Ext, d.Size, d.ModTime,
				appdb.BoolInt(d.CloudOnly), d.ExtractedText, d.Excerpt, string(outlineJSON), appdb.BoolInt(d.OCRIndexed), d.PageCount,
				string(sheetsJSON), string(tagsJSON), d.Note, appdb.BoolInt(d.Starred), d.VersionGroupKey, d.VersionLabel,
				d.MCPReadCount, d.IndexedAt,
			},
		})
	})
}

func (s *Service) persistRedactionEntry(e RedactionEntry) error {
	storedPlain := e.Plaintext
	if s.cipher != nil {
		storedPlain = s.cipher.Encrypt(e.Plaintext)
	}
	src := strings.TrimSpace(e.Source)
	if src == "" {
		src = "personal"
	}
	return s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `
INSERT OR REPLACE INTO wd_redaction_entries(id, plaintext, category, token, source, rehydratable, built_in, created_at)
VALUES(?1,?2,?3,?4,?5,?6,?7,?8);`, &sqlitex.ExecOptions{
			Args: []any{e.ID, storedPlain, string(e.Category), e.Token, src, appdb.BoolInt(e.Rehydratable), appdb.BoolInt(e.BuiltIn), e.CreatedAt},
		})
	})
}

func (s *Service) persistRedactionEntriesBatch(entries []RedactionEntry) error {
	if len(entries) == 0 {
		return nil
	}
	return s.withDB(func(conn *sqlite.Conn) error {
		return appdb.Immediate(conn, func() error {
			// Clear/swap tokens on existing rows first so UNIQUE(token) never trips during renumbering.
			for _, e := range entries {
				if err := sqlitex.Execute(conn, `UPDATE wd_redaction_entries SET token = ?1 WHERE id = ?2;`, &sqlitex.ExecOptions{
					Args: []any{"__tmp__" + e.ID, e.ID},
				}); err != nil {
					return err
				}
			}
			for _, e := range entries {
				storedPlain := e.Plaintext
				if s.cipher != nil {
					storedPlain = s.cipher.Encrypt(e.Plaintext)
				}
				src := strings.TrimSpace(e.Source)
				if src == "" {
					src = "personal"
				}
				if err := sqlitex.Execute(conn, `
INSERT OR REPLACE INTO wd_redaction_entries(id, plaintext, category, token, source, rehydratable, built_in, created_at)
VALUES(?1,?2,?3,?4,?5,?6,?7,?8);`, &sqlitex.ExecOptions{
					Args: []any{e.ID, storedPlain, string(e.Category), e.Token, src, appdb.BoolInt(e.Rehydratable), appdb.BoolInt(e.BuiltIn), e.CreatedAt},
				}); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

func (s *Service) persistConfigValue(key string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	return s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `INSERT OR REPLACE INTO wd_config(key, value) VALUES(?1, ?2);`, &sqlitex.ExecOptions{
			Args: []any{key, string(raw)},
		})
	})
}

func (s *Service) persistSnapshot(snap OverwriteSnapshot) error {
	return s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `
INSERT OR REPLACE INTO wd_snapshots(
  id, doc_id, workspace_id, rel_path, file_name, backup_path, before_bytes, after_bytes,
  restored_tokens, blocked_secrets, diff_preview, added_lines, removed_lines, client_name, created_at
) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15);`, &sqlitex.ExecOptions{
			Args: []any{
				snap.ID, snap.DocID, snap.WorkspaceID, snap.RelPath, snap.FileName, snap.BackupPath,
				snap.BeforeBytes, snap.AfterBytes, snap.RestoredTokens, snap.BlockedSecrets,
				snap.DiffPreview, snap.AddedLines, snap.RemovedLines, snap.ClientName, snap.CreatedAt,
			},
		})
	})
}

func (s *Service) persistRuntimeToken(e RedactionEntry) error {
	if !e.Rehydratable || e.Category == CatSecret || strings.TrimSpace(e.Token) == "" || strings.TrimSpace(e.Plaintext) == "" {
		return nil
	}
	storedPlain := e.Plaintext
	if s.cipher != nil {
		storedPlain = s.cipher.Encrypt(e.Plaintext)
	}
	return s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `
INSERT OR IGNORE INTO wd_runtime_tokens(token, plaintext, category, rehydratable, created_at)
VALUES(?1,?2,?3,?4,?5);`, &sqlitex.ExecOptions{
			Args: []any{e.Token, storedPlain, string(e.Category), appdb.BoolInt(e.Rehydratable), e.CreatedAt},
		})
	})
}

func (s *Service) persistRuntimeTokensBatch(entries []RedactionEntry) error {
	if len(entries) == 0 {
		return nil
	}
	return s.withDB(func(conn *sqlite.Conn) error {
		return appdb.Immediate(conn, func() error {
			for _, e := range entries {
				if !e.Rehydratable || e.Category == CatSecret || strings.TrimSpace(e.Token) == "" || strings.TrimSpace(e.Plaintext) == "" {
					continue
				}
				storedPlain := e.Plaintext
				if s.cipher != nil {
					storedPlain = s.cipher.Encrypt(e.Plaintext)
				}
				if err := sqlitex.Execute(conn, `
INSERT OR IGNORE INTO wd_runtime_tokens(token, plaintext, category, rehydratable, created_at)
VALUES(?1,?2,?3,?4,?5);`, &sqlitex.ExecOptions{
					Args: []any{e.Token, storedPlain, string(e.Category), appdb.BoolInt(e.Rehydratable), e.CreatedAt},
				}); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

func (s *Service) deleteSnapshotsByIDs(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.withDB(func(conn *sqlite.Conn) error {
		return appdb.Immediate(conn, func() error {
			for _, id := range ids {
				if err := sqlitex.Execute(conn, `DELETE FROM wd_snapshots WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{id}}); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

func (s *Service) clearRuntimeTokensDB() error {
	return s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `DELETE FROM wd_runtime_tokens;`, nil)
	})
}

func (s *Service) persistAudit(a AuditEntry) error {
	return s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `
INSERT INTO wd_audit_log(
  id, timestamp, client_name, tool, doc_id, target_display, rel_path, status,
  redacted_count, restored_count, snapshot_id, detail
) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12);`, &sqlitex.ExecOptions{
			Args: []any{
				a.ID, a.Timestamp, a.ClientName, a.Tool, a.DocID, a.TargetDisplay,
				a.RelPath, a.Status, a.RedactedCount, a.RestoredCount, a.SnapshotID, a.Detail,
			},
		})
	})
}
