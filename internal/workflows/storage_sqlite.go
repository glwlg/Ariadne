package workflows

import (
	"slices"
	"sort"
	"strings"

	"fancun/internal/appdb"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

type workflowState struct {
	Workflows []Workflow
	Removed   map[string]bool
}

func loadWorkflowStateFromSQLite(path string) (workflowState, bool, error) {
	var state workflowState
	var ok bool
	err := appdb.WithConn(path, "workflows", ensureWorkflowSchema, func(conn *sqlite.Conn) error {
		var readErr error
		state, ok, readErr = readWorkflowState(conn)
		return readErr
	})
	if err != nil || ok {
		return state, ok, err
	}
	var legacy struct {
		Version    int        `json:"version"`
		Workflows  []Workflow `json:"workflows"`
		RemovedIDs []string   `json:"removedIds,omitempty"`
	}
	if loaded, err := appdb.LegacyLoadJSON(path, "workflows", &legacy); err != nil || !loaded {
		return workflowState{}, false, err
	}
	state = workflowState{Workflows: legacy.Workflows, Removed: map[string]bool{}}
	for _, id := range legacy.RemovedIDs {
		if id != "" {
			state.Removed[id] = true
		}
	}
	if err := saveWorkflowStateToSQLite(path, state); err != nil {
		return workflowState{}, false, err
	}
	_ = appdb.DropLegacyDocument(path, "workflows")
	return state, true, nil
}

func saveWorkflowStateToSQLite(path string, state workflowState) error {
	desired := make([]Workflow, 0, len(state.Workflows))
	desiredByID := make(map[string]Workflow, len(state.Workflows))
	for _, wf := range state.Workflows {
		norm, ok := normalizeWorkflow(wf)
		if !ok {
			continue
		}
		if _, dup := desiredByID[norm.ID]; dup {
			continue
		}
		desired = append(desired, norm)
		desiredByID[norm.ID] = norm
	}

	desiredRemoved := make(map[string]bool, len(state.Removed))
	for id, active := range state.Removed {
		id = strings.TrimSpace(strings.ToLower(id))
		if id != "" && active {
			desiredRemoved[id] = true
		}
	}

	return appdb.WithTx(path, "workflows", ensureWorkflowSchema, func(conn *sqlite.Conn) error {
		existingState, _, err := readWorkflowState(conn)
		if err != nil {
			return err
		}
		existingByID := make(map[string]Workflow, len(existingState.Workflows))
		for _, wf := range existingState.Workflows {
			existingByID[wf.ID] = wf
		}

		// Delete workflows no longer present.
		for id := range existingByID {
			if _, keep := desiredByID[id]; keep {
				continue
			}
			if err := deleteWorkflowByID(conn, id); err != nil {
				return err
			}
		}

		// Upsert new or changed workflows.
		for _, wf := range desired {
			prev, exists := existingByID[wf.ID]
			if exists && workflowPersistedEqual(prev, wf) {
				continue
			}
			stepsChanged := !exists || !slices.Equal(prev.Steps, wf.Steps)
			if err := upsertWorkflow(conn, wf, stepsChanged); err != nil {
				return err
			}
		}

		// Diff tombstones cleanly without wiping the table.
		for id := range existingState.Removed {
			if !desiredRemoved[id] {
				if err := sqlitex.Execute(conn, `DELETE FROM workflow_removed WHERE id = ?1`, &sqlitex.ExecOptions{
					Args: []any{id},
				}); err != nil {
					return err
				}
			}
		}
		toInsertRemoved := make([]string, 0, len(desiredRemoved))
		for id := range desiredRemoved {
			if !existingState.Removed[id] {
				toInsertRemoved = append(toInsertRemoved, id)
			}
		}
		sort.Strings(toInsertRemoved)
		for _, id := range toInsertRemoved {
			if err := sqlitex.Execute(conn, `INSERT OR IGNORE INTO workflow_removed(id) VALUES (?1)`, &sqlitex.ExecOptions{
				Args: []any{id},
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func ensureWorkflowSchema(conn *sqlite.Conn) error {
	if err := sqlitex.ExecScript(conn, `
CREATE TABLE IF NOT EXISTS workflows(
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1,
  updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS workflow_steps(
  workflow_id TEXT NOT NULL,
  position INTEGER NOT NULL,
  command TEXT NOT NULL,
  pick TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(workflow_id, position),
  FOREIGN KEY(workflow_id) REFERENCES workflows(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS workflow_removed(
  id TEXT PRIMARY KEY
);
`); err != nil {
		return err
	}

	hasEnabled := false
	if err := sqlitex.Execute(conn, `PRAGMA table_info(workflows)`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			if strings.EqualFold(stmt.ColumnText(1), "enabled") {
				hasEnabled = true
			}
			return nil
		},
	}); err != nil {
		return err
	}
	if !hasEnabled {
		if err := sqlitex.Execute(conn, `ALTER TABLE workflows ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1`, nil); err != nil {
			return err
		}
	}
	return nil
}

func readWorkflowState(conn *sqlite.Conn) (workflowState, bool, error) {
	state := workflowState{Workflows: []Workflow{}, Removed: map[string]bool{}}
	err := sqlitex.Execute(conn, `SELECT id, name, description, enabled, updated_at FROM workflows`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			state.Workflows = append(state.Workflows, Workflow{
				ID:          stmt.ColumnText(0),
				Name:        stmt.ColumnText(1),
				Description: stmt.ColumnText(2),
				Enabled:     stmt.ColumnInt(3) != 0,
				UpdatedAt:   stmt.ColumnInt64(4),
			})
			return nil
		},
	})
	if err != nil {
		return workflowState{}, false, err
	}
	if err := sqlitex.Execute(conn, `SELECT id FROM workflow_removed`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			state.Removed[stmt.ColumnText(0)] = true
			return nil
		},
	}); err != nil {
		return workflowState{}, false, err
	}
	if len(state.Workflows) == 0 && len(state.Removed) == 0 {
		return workflowState{}, false, nil
	}
	if len(state.Workflows) > 0 {
		stepsByWorkflow, err := readAllWorkflowSteps(conn)
		if err != nil {
			return workflowState{}, false, err
		}
		for index := range state.Workflows {
			if steps, ok := stepsByWorkflow[state.Workflows[index].ID]; ok {
				state.Workflows[index].Steps = steps
			} else {
				state.Workflows[index].Steps = []Step{}
			}
		}
		sortWorkflows(state.Workflows)
	}
	return state, true, nil
}

func deleteWorkflowByID(conn *sqlite.Conn, workflowID string) error {
	if err := sqlitex.Execute(conn, `DELETE FROM workflow_steps WHERE workflow_id = ?1`, &sqlitex.ExecOptions{
		Args: []any{workflowID},
	}); err != nil {
		return err
	}
	return sqlitex.Execute(conn, `DELETE FROM workflows WHERE id = ?1`, &sqlitex.ExecOptions{
		Args: []any{workflowID},
	})
}

func upsertWorkflow(conn *sqlite.Conn, workflow Workflow, replaceSteps bool) error {
	workflow, ok := normalizeWorkflow(workflow)
	if !ok {
		return nil
	}
	if err := sqlitex.Execute(conn, `INSERT INTO workflows(id, name, description, enabled, updated_at)
VALUES (?1, ?2, ?3, ?4, ?5)
ON CONFLICT(id) DO UPDATE SET
  name = excluded.name,
  description = excluded.description,
  enabled = excluded.enabled,
  updated_at = excluded.updated_at`, &sqlitex.ExecOptions{
		Args: []any{workflow.ID, workflow.Name, workflow.Description, appdb.BoolInt(workflow.Enabled), workflow.UpdatedAt},
	}); err != nil {
		return err
	}
	if !replaceSteps {
		return nil
	}
	if err := sqlitex.Execute(conn, `DELETE FROM workflow_steps WHERE workflow_id = ?1`, &sqlitex.ExecOptions{
		Args: []any{workflow.ID},
	}); err != nil {
		return err
	}
	for position, step := range workflow.Steps {
		if step.Command == "" {
			continue
		}
		if err := sqlitex.Execute(conn, `INSERT INTO workflow_steps(workflow_id, position, command, pick) VALUES (?1, ?2, ?3, ?4)`, &sqlitex.ExecOptions{
			Args: []any{workflow.ID, position, step.Command, step.Pick},
		}); err != nil {
			return err
		}
	}
	return nil
}

func workflowPersistedEqual(a Workflow, b Workflow) bool {
	return a.ID == b.ID &&
		a.Name == b.Name &&
		a.Description == b.Description &&
		a.Enabled == b.Enabled &&
		a.UpdatedAt == b.UpdatedAt &&
		slices.Equal(a.Steps, b.Steps)
}

func readAllWorkflowSteps(conn *sqlite.Conn) (map[string][]Step, error) {
	stepsByWorkflow := map[string][]Step{}
	err := sqlitex.Execute(conn, `SELECT workflow_id, command, pick FROM workflow_steps ORDER BY workflow_id, position`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			workflowID := stmt.ColumnText(0)
			stepsByWorkflow[workflowID] = append(stepsByWorkflow[workflowID], Step{
				Command: stmt.ColumnText(1),
				Pick:    stmt.ColumnText(2),
			})
			return nil
		},
	})
	return stepsByWorkflow, err
}
