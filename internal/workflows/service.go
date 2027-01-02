package workflows

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fancun/internal/appdb"
	"fancun/internal/contracts"
)

var workflowIDPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
var simpleIdentifierPattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]*$`)

var defaultRunTimeout = 30 * time.Second

var workflowKeywords = map[string]bool{
	"wf":       true,
	"workflow": true,
	"flow":     true,
	"macro":    true,
	"工作流":      true,
	"宏":        true,
}

var allowedVariables = map[string]bool{
	"clipboard": true,
	"input":     true,
	"prev":      true,
	"date":      true,
	"time":      true,
	"uuid":      true,
}

// knownCommandKeywords mirrors built-in Fancun plugin keywords for live editor diagnostics.
var knownCommandKeywords = map[string]bool{
	"c": true, "calc": true, "calculate": true,
	"t": true, "ts": true, "time": true, "timestamp": true,
	"b": true, "base64": true, "b64": true,
	"h": true, "hash": true,
	"j": true, "json": true,
	"jd": true, "jsondiff": true, "jsoncompare": true, "json对比": true,
	"api": true, "http": true, "接口": true, "接口测试": true, "apitest": true,
	"note": true, "notepad": true, "记事本": true, "草稿": true, "markdown": true, "md": true,
	"disk": true, "space": true, "radar": true, "du": true, "磁盘": true, "磁盘雷达": true, "空间": true, "缓存": true, "清理": true, "spacesniffer": true,
	"img": true, "view": true, "viewer": true, "image": true, "photo": true, "pic": true, "看图": true, "图片": true, "imageglass": true,
	"doc": true, "docs": true, "workdocs": true, "wendang": true, "工作文档": true, "文档": true, "脱敏": true, "mcp": true,
	"u": true, "url": true,
	"uuid": true, "guid": true,
	"launch": true, "start": true, "启动项": true,
	"qr": true, "qrcode": true,
	"qrscan": true, "scanqr": true, "识别二维码": true, "二维码识别": true,
	"sys": true, "system": true,
	"hosts": true, "host": true,
	"clip": true, "clipboard": true,
	"shot": true, "screenshot": true, "screen": true, "region": true, "截图": true, "区域截图": true,
	"cap": true, "capture": true, "截图历史": true, "捕获历史": true,
	"net": true, "network": true, "traffic": true, "网速": true, "网络监控": true,
	"airplay": true, "uxplay": true, "mirror": true, "投屏": true, "手机投屏": true, "iphone": true,
}

type CommandExecutor interface {
	Execute(keyword string, query string) []contracts.SearchResult
}

// ContextCommandExecutor is an optional extension of CommandExecutor that supports cancellation and deadlines.
type ContextCommandExecutor interface {
	ExecuteContext(ctx context.Context, keyword string, query string) []contracts.SearchResult
}

type Step struct {
	Command string `json:"command"`
	Pick    string `json:"pick,omitempty"`
}

type Workflow struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Steps       []Step `json:"steps"`
	Enabled     bool   `json:"enabled"`
	UpdatedAt   int64  `json:"updatedAt,omitempty"`
}

// UnmarshalJSON defaults Enabled to true when absent in legacy JSON payloads.
func (w *Workflow) UnmarshalJSON(data []byte) error {
	type alias Workflow
	aux := struct {
		*alias
		Enabled *bool `json:"enabled"`
	}{
		alias: (*alias)(w),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	if aux.Enabled == nil {
		w.Enabled = true
	} else {
		w.Enabled = *aux.Enabled
	}
	return nil
}

type Status struct {
	Path          string     `json:"path"`
	Count         int        `json:"count"`
	LastSaveError string     `json:"lastSaveError,omitempty"`
	Workflows     []Workflow `json:"workflows"`
}

type RunRequest struct {
	WorkflowID    string `json:"workflowId"`
	Input         string `json:"input,omitempty"`
	ClipboardText string `json:"clipboardText,omitempty"`
	Confirmed     bool   `json:"confirmed,omitempty"`
}

type StepRun struct {
	Index           int    `json:"index"`
	Command         string `json:"command"`
	RenderedCommand string `json:"renderedCommand"`
	Pick            string `json:"pick,omitempty"`
	PickedTitle     string `json:"pickedTitle,omitempty"`
	Output          string `json:"output,omitempty"`
	OK              bool   `json:"ok"`
	Message         string `json:"message,omitempty"`
}

type RunResult struct {
	OK                   bool      `json:"ok"`
	Message              string    `json:"message"`
	WorkflowID           string    `json:"workflowId"`
	WorkflowName         string    `json:"workflowName"`
	Output               string    `json:"output,omitempty"`
	Steps                []StepRun `json:"steps"`
	RequiresConfirmation bool      `json:"requiresConfirmation,omitempty"`
	RiskReasons          []string  `json:"riskReasons,omitempty"`
}

type ExportResult struct {
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
	Path       string `json:"path,omitempty"`
	JSON       string `json:"json,omitempty"`
	Count      int    `json:"count"`
	Bytes      int64  `json:"bytes,omitempty"`
	ExportedAt int64  `json:"exportedAt,omitempty"`
}

type ImportResult struct {
	OK            bool   `json:"ok"`
	Message       string `json:"message"`
	ImportedCount int    `json:"importedCount"`
	Status        Status `json:"status"`
}

type Service struct {
	mu            sync.RWMutex
	path          string
	workflows     []Workflow
	removed       map[string]bool
	executor      CommandExecutor
	lastSaveError string
}

type workflowExportPayload struct {
	Version    int        `json:"version"`
	ExportedBy string     `json:"exportedBy,omitempty"`
	ExportedAt int64      `json:"exportedAt,omitempty"`
	Workflows  []Workflow `json:"workflows"`
}

func NewService(executor CommandExecutor) *Service {
	return NewServiceWithPath(defaultPath(), executor)
}

func NewServiceWithPath(path string, executor CommandExecutor) *Service {
	service := &Service{
		path:      path,
		workflows: defaultWorkflows(),
		removed:   map[string]bool{},
		executor:  executor,
	}
	service.load()
	return service
}

func (s *Service) Search(query string) []contracts.SearchResult {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}

	needle, forced := workflowQuery(query)
	if !forced && len([]rune(needle)) < 2 {
		return nil
	}

	workflows := s.List()
	results := make([]contracts.SearchResult, 0, len(workflows))
	first, input := splitFirst(needle)
	for _, workflow := range workflows {
		if !workflow.Enabled || len(workflow.Steps) == 0 {
			continue
		}
		actionInput := ""
		score := workflowScore(workflow, needle)
		if forced && first != "" && first == strings.ToLower(workflow.ID) {
			score = 96
			actionInput = input
		}
		if forced && needle == "" {
			score = 82
		}
		if score <= 0 {
			continue
		}
		results = append(results, workflowToResult(workflow, actionInput, score))
	}
	sort.SliceStable(results, func(i, j int) bool {
		return results[i].Score > results[j].Score
	})
	return results
}

func (s *Service) List() []Workflow {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneWorkflows(s.workflows)
}

func (s *Service) Status() Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.statusLocked()
}

func (s *Service) NewWorkflow() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := uniqueID(s.workflows, "new-workflow")
	s.workflows = append(s.workflows, Workflow{
		ID:          id,
		Name:        "新工作流",
		Description: "描述这个命令链的用途",
		Steps:       []Step{{Command: "hash {input}", Pick: "MD5"}},
		Enabled:     true,
		UpdatedAt:   time.Now().Unix(),
	})
	sortWorkflows(s.workflows)
	s.lastSaveError = ""
	if err := s.saveLocked(); err != nil {
		s.lastSaveError = err.Error()
	}
	return s.statusLocked()
}

func (s *Service) Upsert(next Workflow) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.upsertLocked("", next)
}

// Rename saves next while renaming originalID to next.ID atomically.
// If originalID differs from next.ID and next.ID already exists, it fails with a collision error
// rather than overwriting the existing workflow.
func (s *Service) Rename(originalID string, next Workflow) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.upsertLocked(originalID, next)
}

func (s *Service) upsertLocked(originalID string, next Workflow) Status {
	normalized, ok := normalizeWorkflow(next)
	if !ok {
		s.lastSaveError = "工作流 ID、名称或步骤无效"
		return s.statusLocked()
	}
	oldID := strings.TrimSpace(strings.ToLower(originalID))
	if oldID != "" && oldID != normalized.ID {
		for _, wf := range s.workflows {
			if wf.ID == normalized.ID {
				s.lastSaveError = fmt.Sprintf("工作流 ID %q 已存在，无法重命名覆盖", normalized.ID)
				return s.statusLocked()
			}
		}
		filtered := make([]Workflow, 0, len(s.workflows))
		for _, wf := range s.workflows {
			if wf.ID != oldID {
				filtered = append(filtered, wf)
			}
		}
		s.workflows = filtered
		s.removed[oldID] = true
	}

	normalized.UpdatedAt = time.Now().Unix()

	replaced := false
	for i := range s.workflows {
		if s.workflows[i].ID == normalized.ID {
			s.workflows[i] = normalized
			replaced = true
			break
		}
	}
	if !replaced {
		s.workflows = append(s.workflows, normalized)
	}
	delete(s.removed, normalized.ID)
	sortWorkflows(s.workflows)
	s.lastSaveError = ""
	if err := s.saveLocked(); err != nil {
		s.lastSaveError = err.Error()
	}
	return s.statusLocked()
}

// SetEnabled updates and persists a workflow's Enabled state in SQLite.
func (s *Service) SetEnabled(id string, enabled bool) Status {
	id = strings.TrimSpace(strings.ToLower(id))
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" {
		s.lastSaveError = "缺少工作流 ID"
		return s.statusLocked()
	}
	found := false
	for i := range s.workflows {
		if s.workflows[i].ID == id {
			s.workflows[i].Enabled = enabled
			s.workflows[i].UpdatedAt = time.Now().Unix()
			found = true
			break
		}
	}
	if !found {
		s.lastSaveError = "未找到对应工作流"
		return s.statusLocked()
	}
	s.lastSaveError = ""
	if err := s.saveLocked(); err != nil {
		s.lastSaveError = err.Error()
	}
	return s.statusLocked()
}

func (s *Service) Remove(id string) Status {
	id = strings.TrimSpace(strings.ToLower(id))
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make([]Workflow, 0, len(s.workflows))
	for _, workflow := range s.workflows {
		if workflow.ID != id {
			next = append(next, workflow)
		}
	}
	s.workflows = next
	if id != "" {
		s.removed[id] = true
	}
	s.lastSaveError = ""
	if err := s.saveLocked(); err != nil {
		s.lastSaveError = err.Error()
	}
	return s.statusLocked()
}

func (s *Service) ExportData() ExportResult {
	workflows := s.List()
	exportedAt := time.Now()
	payload := workflowExportPayload{
		Version:    1,
		ExportedBy: "Fancun",
		ExportedAt: exportedAt.Unix(),
		Workflows:  workflows,
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return ExportResult{OK: false, Message: err.Error(), Count: len(workflows), ExportedAt: exportedAt.Unix()}
	}
	path := workflowExportPath(s.path, exportedAt)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return ExportResult{OK: false, Message: err.Error(), Path: path, JSON: string(raw), Count: len(workflows), ExportedAt: exportedAt.Unix()}
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return ExportResult{OK: false, Message: err.Error(), Path: path, JSON: string(raw), Count: len(workflows), ExportedAt: exportedAt.Unix()}
	}
	bytes := int64(len(raw))
	if info, err := os.Stat(path); err == nil {
		bytes = info.Size()
	}
	return ExportResult{
		OK:         true,
		Message:    "工作流已导出",
		Path:       path,
		JSON:       string(raw),
		Count:      len(workflows),
		Bytes:      bytes,
		ExportedAt: exportedAt.Unix(),
	}
}

func (s *Service) ImportData(raw string) ImportResult {
	workflows, err := parseWorkflowImport(raw)
	if err != nil {
		s.mu.RLock()
		status := s.statusLocked()
		s.mu.RUnlock()
		return ImportResult{OK: false, Message: err.Error(), Status: status}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	imported := 0
	for _, workflow := range workflows {
		normalized, ok := normalizeWorkflow(workflow)
		if !ok {
			continue
		}
		replaced := false
		for index := range s.workflows {
			if s.workflows[index].ID == normalized.ID {
				s.workflows[index] = normalized
				replaced = true
				break
			}
		}
		if !replaced {
			s.workflows = append(s.workflows, normalized)
		}
		delete(s.removed, normalized.ID)
		imported++
	}
	if imported == 0 {
		s.lastSaveError = "导入内容没有合法工作流"
		return ImportResult{OK: false, Message: s.lastSaveError, Status: s.statusLocked()}
	}
	sortWorkflows(s.workflows)
	s.lastSaveError = ""
	if err := s.saveLocked(); err != nil {
		s.lastSaveError = err.Error()
		return ImportResult{OK: false, Message: "导入后保存失败: " + err.Error(), ImportedCount: imported, Status: s.statusLocked()}
	}
	return ImportResult{OK: true, Message: fmt.Sprintf("已导入 %d 个工作流", imported), ImportedCount: imported, Status: s.statusLocked()}
}

// Run executes a workflow with a default timeout via RunContext.
func (s *Service) Run(request RunRequest) RunResult {
	ctx, cancel := context.WithTimeout(context.Background(), defaultRunTimeout)
	defer cancel()
	return s.RunContext(ctx, request)
}

// RunContext executes a workflow honoring context cancellation and deadlines.
func (s *Service) RunContext(ctx context.Context, request RunRequest) RunResult {
	if ctx == nil {
		ctx = context.Background()
	}
	workflowID := strings.TrimSpace(strings.ToLower(request.WorkflowID))
	if workflowID == "" {
		return RunResult{OK: false, Message: "缺少工作流 ID"}
	}
	workflow, ok := s.find(workflowID)
	if !ok {
		return RunResult{OK: false, Message: "未找到对应工作流", WorkflowID: workflowID}
	}
	if !workflow.Enabled {
		return RunResult{OK: false, Message: "工作流已停用", WorkflowID: workflow.ID, WorkflowName: workflow.Name}
	}
	if s.executor == nil {
		return RunResult{OK: false, Message: "工作流执行器未接入", WorkflowID: workflow.ID, WorkflowName: workflow.Name}
	}

	now := time.Now()
	vars := map[string]string{
		"clipboard": strings.TrimSpace(request.ClipboardText),
		"input":     strings.TrimSpace(request.Input),
		"prev":      "",
		"date":      now.Format("2006-01-02"),
		"time":      now.Format("15:04:05"),
		"uuid":      generateUUIDv4(),
	}
	if risks := workflowRiskReasons(workflow, vars); len(risks) > 0 && !request.Confirmed {
		return RunResult{
			OK:                   false,
			Message:              "工作流包含高风险步骤，需要再次确认",
			WorkflowID:           workflow.ID,
			WorkflowName:         workflow.Name,
			RequiresConfirmation: true,
			RiskReasons:          risks,
		}
	}
	steps := make([]StepRun, 0, len(workflow.Steps))
	for index, step := range workflow.Steps {
		if err := ctx.Err(); err != nil {
			msg := contextFailureMessage(err)
			steps = append(steps, StepRun{Index: index + 1, Command: step.Command, Pick: step.Pick, Message: msg})
			return failedRun(workflow, msg, steps)
		}

		run := StepRun{Index: index + 1, Command: step.Command, Pick: step.Pick}
		unknown := unknownPlaceholders(step.Command + " " + step.Pick)
		if len(unknown) > 0 {
			run.Message = "未知变量: " + strings.Join(unknown, ", ")
			steps = append(steps, run)
			return failedRun(workflow, "工作流失败: 第"+strconv.Itoa(index+1)+"步包含未知变量", steps)
		}

		rendered := renderTemplate(step.Command, vars)
		run.RenderedCommand = rendered
		keyword, args := splitFirst(rendered)
		if keyword == "" {
			run.Message = "命令为空"
			steps = append(steps, run)
			return failedRun(workflow, "工作流失败: 第"+strconv.Itoa(index+1)+"步命令为空", steps)
		}
		if workflowKeywords[keyword] {
			run.Message = "不允许递归运行工作流"
			steps = append(steps, run)
			return failedRun(workflow, "工作流失败: 第"+strconv.Itoa(index+1)+"步禁止递归工作流", steps)
		}

		// Re-evaluate risk rules AFTER rendering EVERY step to catch dynamic {prev} injection
		// and variable-controlled command keywords.
		if !request.Confirmed {
			if reason := stepRenderedRiskReason(step.Command, keyword, args); reason != "" {
				stepReason := "第 " + strconv.Itoa(index+1) + " 步: " + reason
				run.Message = "高风险步骤需要确认: " + reason
				steps = append(steps, run)
				return RunResult{
					OK:                   false,
					Message:              "工作流包含高风险步骤，需要再次确认",
					WorkflowID:           workflow.ID,
					WorkflowName:         workflow.Name,
					Steps:                steps,
					RequiresConfirmation: true,
					RiskReasons:          []string{stepReason},
				}
			}
		}

		results, execErr := s.executeStep(ctx, keyword, args)
		if execErr != nil {
			msg := contextFailureMessage(execErr)
			run.Message = msg
			steps = append(steps, run)
			return failedRun(workflow, msg, steps)
		}

		if errMsg, failed := resultsOnlyErrors(results); failed {
			run.Message = errMsg
			steps = append(steps, run)
			return failedRun(workflow, "工作流失败: 第"+strconv.Itoa(index+1)+"步 "+errMsg, steps)
		}

		renderedPick := renderTemplate(step.Pick, vars)
		chosen := pickResult(results, renderedPick)
		if chosen == nil {
			if strings.TrimSpace(renderedPick) != "" {
				run.Message = fmt.Sprintf("未匹配到标题包含 %q 的结果", renderedPick)
			} else {
				run.Message = "未匹配到结果"
			}
			steps = append(steps, run)
			return failedRun(workflow, "工作流失败: 第"+strconv.Itoa(index+1)+"步"+run.Message, steps)
		}
		if errMsg, isErr := resultErrorOrDisabledReason(*chosen); isErr {
			run.Message = errMsg
			steps = append(steps, run)
			return failedRun(workflow, "工作流失败: 第"+strconv.Itoa(index+1)+"步 "+errMsg, steps)
		}
		if risks := resultRiskReasons(*chosen); len(risks) > 0 && !request.Confirmed {
			run.Message = "命中结果需要确认: " + strings.Join(risks, "；")
			steps = append(steps, run)
			return RunResult{
				OK:                   false,
				Message:              "工作流命中高风险结果，需要再次确认",
				WorkflowID:           workflow.ID,
				WorkflowName:         workflow.Name,
				Steps:                steps,
				RequiresConfirmation: true,
				RiskReasons:          risks,
			}
		}
		output := resultOutput(*chosen)
		if output == "" {
			run.Message = "结果为空"
			steps = append(steps, run)
			return failedRun(workflow, "工作流失败: 第"+strconv.Itoa(index+1)+"步结果为空", steps)
		}

		run.OK = true
		run.PickedTitle = chosen.Title
		run.Output = output
		steps = append(steps, run)
		vars["prev"] = output
	}

	if vars["prev"] == "" {
		return failedRun(workflow, "工作流失败: 没有可复制结果", steps)
	}
	return RunResult{
		OK:           true,
		Message:      fmt.Sprintf("工作流完成：%s（共 %d 步）", workflow.Name, len(workflow.Steps)),
		WorkflowID:   workflow.ID,
		WorkflowName: workflow.Name,
		Output:       vars["prev"],
		Steps:        steps,
	}
}

func (s *Service) executeStep(ctx context.Context, keyword string, args string) ([]contracts.SearchResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ctxExec, ok := s.executor.(ContextCommandExecutor); ok {
		results := ctxExec.ExecuteContext(ctx, keyword, args)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return results, nil
	}
	done := make(chan []contracts.SearchResult, 1)
	go func() {
		done <- s.executor.Execute(keyword, args)
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case results := <-done:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return results, nil
	}
}

func contextFailureMessage(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "工作流执行超时"
	}
	return "工作流已取消"
}

func (s *Service) find(id string) (Workflow, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, workflow := range s.workflows {
		if workflow.ID == id {
			return workflow, true
		}
	}
	return Workflow{}, false
}

func (s *Service) statusLocked() Status {
	return Status{
		Path:          firstNonEmpty(appdb.DatabasePathForPath(s.path), s.path),
		Count:         len(s.workflows),
		LastSaveError: s.lastSaveError,
		Workflows:     cloneWorkflows(s.workflows),
	}
}

func (s *Service) load() {
	if s.path == "" {
		sortWorkflows(s.workflows)
		return
	}

	if state, ok, err := loadWorkflowStateFromSQLite(s.path); err == nil && ok {
		removedIDs := make([]string, 0, len(state.Removed))
		for id := range state.Removed {
			removedIDs = append(removedIDs, id)
		}
		s.applyState(state.Workflows, removedIDs)
		return
	}

	sortWorkflows(s.workflows)
}

func (s *Service) applyState(workflows []Workflow, removedIDs []string) {
	for _, id := range removedIDs {
		id = strings.TrimSpace(strings.ToLower(id))
		if id != "" {
			s.removed[id] = true
		}
	}
	merged := map[string]Workflow{}
	for _, workflow := range s.workflows {
		workflow, ok := normalizeWorkflow(workflow)
		if ok && !s.removed[workflow.ID] {
			merged[workflow.ID] = workflow
		}
	}
	for _, workflow := range workflows {
		workflow, ok := normalizeWorkflow(workflow)
		if ok {
			merged[workflow.ID] = workflow
		}
	}
	s.workflows = make([]Workflow, 0, len(merged))
	for _, workflow := range merged {
		s.workflows = append(s.workflows, workflow)
	}
	sortWorkflows(s.workflows)
}

func (s *Service) saveLocked() error {
	if s.path == "" {
		return nil
	}
	return saveWorkflowStateToSQLite(s.path, workflowState{Workflows: cloneWorkflows(s.workflows), Removed: s.removed})
}

func defaultWorkflows() []Workflow {
	return []Workflow{
		{
			ID:          "clip-md5",
			Name:        "剪贴板文本 -> MD5",
			Description: "读取剪贴板文本并复制其 MD5 值",
			Steps:       []Step{{Command: "hash {clipboard}", Pick: "MD5"}},
			Enabled:     true,
		},
		{
			ID:          "clip-url-encode",
			Name:        "剪贴板文本 -> URL 编码",
			Description: "读取剪贴板文本并复制 URL 编码结果",
			Steps:       []Step{{Command: "url {clipboard}", Pick: "编码结果"}},
			Enabled:     true,
		},
		{
			ID:          "clip-base64-encode",
			Name:        "剪贴板文本 -> Base64 编码",
			Description: "读取剪贴板文本并复制 Base64 编码结果",
			Steps:       []Step{{Command: "base64 {clipboard}", Pick: "编码结果"}},
			Enabled:     true,
		},
		{
			ID:          "now-timestamp",
			Name:        "当前时间 -> 时间戳",
			Description: "生成当前 Unix 时间戳并复制到剪贴板",
			Steps:       []Step{{Command: "timestamp now", Pick: "当前时间戳"}},
			Enabled:     true,
		},
	}
}

func normalizeWorkflow(workflow Workflow) (Workflow, bool) {
	id := strings.TrimSpace(strings.ToLower(workflow.ID))
	name := strings.TrimSpace(workflow.Name)
	if !workflowIDPattern.MatchString(id) || name == "" {
		return Workflow{}, false
	}
	steps := make([]Step, 0, len(workflow.Steps))
	for _, step := range workflow.Steps {
		command := strings.TrimSpace(step.Command)
		pick := strings.TrimSpace(step.Pick)
		if command == "" {
			continue
		}
		steps = append(steps, Step{Command: command, Pick: pick})
	}
	if len(steps) == 0 {
		return Workflow{}, false
	}
	return Workflow{
		ID:          id,
		Name:        name,
		Description: strings.TrimSpace(workflow.Description),
		Steps:       steps,
		Enabled:     workflow.Enabled,
		UpdatedAt:   workflow.UpdatedAt,
	}, true
}

func slugIDPart(value string) string {
	var builder strings.Builder
	lastHyphen := false
	for _, char := range strings.ToLower(strings.TrimSpace(value)) {
		if char >= 'a' && char <= 'z' || char >= '0' && char <= '9' {
			builder.WriteRune(char)
			lastHyphen = false
			continue
		}
		if !lastHyphen {
			builder.WriteRune('-')
			lastHyphen = true
		}
	}
	cleaned := strings.Trim(builder.String(), "-")
	if cleaned == "" {
		return stableID(value)
	}
	return cleaned
}

func cleanDraftStrings(items []string) []string {
	cleaned := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item != "" {
			cleaned = append(cleaned, item)
		}
	}
	return cleaned
}

func uniqueStrings(items []string) []string {
	seen := map[string]bool{}
	result := []string{}
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		key := strings.ToLower(item)
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, item)
	}
	return result
}

func workflowQuery(query string) (string, bool) {
	keyword, rest := splitFirst(query)
	if workflowKeywords[keyword] {
		if restKeyword, restRest := splitFirst(rest); restKeyword == "run" {
			return strings.TrimSpace(restRest), true
		}
		return strings.TrimSpace(rest), true
	}
	return strings.TrimSpace(strings.ToLower(query)), false
}

func workflowScore(workflow Workflow, needle string) float64 {
	needle = strings.ToLower(strings.TrimSpace(needle))
	if needle == "" {
		return 0
	}
	if needle == strings.ToLower(workflow.ID) {
		return 92
	}
	if strings.HasPrefix(strings.ToLower(workflow.ID), needle) {
		return 84
	}
	haystack := strings.ToLower(strings.Join([]string{workflow.ID, workflow.Name, workflow.Description, stepsText(workflow.Steps)}, " "))
	if strings.Contains(haystack, needle) {
		return 70
	}
	return 0
}

func workflowToResult(workflow Workflow, input string, score float64) contracts.SearchResult {
	command := workflow.ID
	if strings.TrimSpace(input) != "" {
		command += " " + strings.TrimSpace(input)
	}
	stepLines := make([]string, 0, len(workflow.Steps))
	for i, step := range workflow.Steps {
		line := strconv.Itoa(i+1) + ". " + step.Command
		if step.Pick != "" {
			line += " | " + step.Pick
		}
		stepLines = append(stepLines, line)
	}
	risks := workflowRiskReasons(workflow, map[string]string{"clipboard": "", "input": strings.TrimSpace(input), "prev": ""})
	runKind := contracts.ActionRun
	runLabel := "运行工作流"
	if len(risks) > 0 {
		runKind = contracts.ActionDanger
		runLabel = "确认运行工作流"
	}
	runPayload := map[string]interface{}{
		"workflowId": workflow.ID,
		"input":      strings.TrimSpace(input),
		"command":    "wf " + command,
	}
	if len(risks) > 0 {
		runPayload["requiresConfirmation"] = true
		runPayload["riskReasons"] = risks
	}
	return contracts.SearchResult{
		ID:       "workflow-" + stableID(command),
		Type:     contracts.ResultWorkflow,
		Title:    "执行工作流: " + workflow.Name,
		Subtitle: "工作流 · " + workflow.ID,
		Detail:   workflow.Description,
		Icon:     "workflow",
		Score:    score,
		Tags:     []string{"工作流", workflow.ID},
		Payload: map[string]interface{}{
			"workflowId": workflow.ID,
			"input":      strings.TrimSpace(input),
		},
		Preview: contracts.PreviewDescriptor{
			Kind:     contracts.PreviewWorkflow,
			Title:    workflow.Name,
			Subtitle: workflow.ID,
			Text:     strings.Join(stepLines, "\n"),
			Meta: []contracts.LabelValue{
				{Label: "步骤", Value: strconv.Itoa(len(workflow.Steps))},
				{Label: "变量", Value: "{{clipboard}}, {{input}}, {{prev}}, {{date}}, {{time}}, {{uuid}}"},
				{Label: "说明", Value: workflow.Description},
			},
		},
		Actions: []contracts.PreviewAction{
			{
				ID:       "run_workflow",
				Label:    runLabel,
				Icon:     "run",
				Kind:     runKind,
				Shortcut: "Enter",
				Payload:  runPayload,
				Feedback: &contracts.ActionFeedback{SuccessLabel: "已运行", DurationMS: 1800},
			},
			contracts.PluginAction("open_tool", "编辑步骤", "open_workflow_center"),
			contracts.CopyAction("copy_workflow_command", "复制命令", "wf "+command, ""),
		},
	}
}

func splitFirst(value string) (string, string) {
	parts := strings.Fields(strings.TrimSpace(value))
	if len(parts) == 0 {
		return "", ""
	}
	keyword := strings.ToLower(parts[0])
	rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(value), parts[0]))
	return keyword, rest
}

// templateSpan describes a parsed template placeholder within a command/pick string.
type templateSpan struct {
	start   int
	end     int
	name    string
	allowed bool
}

// scanTemplateSpans parses `{{var}}` and single-brace variable placeholders without colliding
// with literal JSON objects like `{ "a": 1 }` or `{"key": "{{input}}"}`.
func scanTemplateSpans(text string) []templateSpan {
	var spans []templateSpan
	n := len(text)
	for i := 0; i < n; {
		if text[i] != '{' {
			i++
			continue
		}
		// 1. Double-brace placeholder `{{ ... }}`
		if i+1 < n && text[i+1] == '{' {
			j := i + 2
			foundClose := -1
			for j+1 < n {
				if text[j] == '{' {
					break
				}
				if text[j] == '}' && text[j+1] == '}' {
					foundClose = j
					break
				}
				j++
			}
			if foundClose >= i+2 {
				token := strings.TrimSpace(text[i+2 : foundClose])
				if token != "" {
					spans = append(spans, templateSpan{
						start:   i,
						end:     foundClose + 2,
						name:    token,
						allowed: allowedVariables[token],
					})
					i = foundClose + 2
					continue
				}
			}
			i++
			continue
		}

		// 2. Single-brace placeholder `{var}`: match only allowlisted variables or standalone
		// bare identifiers (`^[a-zA-Z_][a-zA-Z0-9_-]*$`), leaving JSON objects (`{"a": 1}`) untouched.
		j := i + 1
		for j < n && text[j] != '{' && text[j] != '}' {
			j++
		}
		if j < n && text[j] == '}' {
			inner := text[i+1 : j]
			trimmed := strings.TrimSpace(inner)
			if allowedVariables[trimmed] {
				spans = append(spans, templateSpan{
					start:   i,
					end:     j + 1,
					name:    trimmed,
					allowed: true,
				})
				i = j + 1
				continue
			}
			if simpleIdentifierPattern.MatchString(inner) {
				spans = append(spans, templateSpan{
					start:   i,
					end:     j + 1,
					name:    inner,
					allowed: false,
				})
				i = j + 1
				continue
			}
		}
		// Literal `{` (e.g. start of JSON object); advance by 1 so nested `{{var}}`/`{var}` still parse.
		i++
	}
	return spans
}

func renderTemplate(template string, vars map[string]string) string {
	spans := scanTemplateSpans(template)
	if len(spans) == 0 {
		return strings.TrimSpace(template)
	}
	var b strings.Builder
	pos := 0
	for _, sp := range spans {
		if !sp.allowed {
			continue
		}
		b.WriteString(template[pos:sp.start])
		b.WriteString(vars[sp.name])
		pos = sp.end
	}
	b.WriteString(template[pos:])
	return strings.TrimSpace(b.String())
}

func unknownPlaceholders(text string) []string {
	spans := scanTemplateSpans(text)
	unknown := map[string]bool{}
	for _, sp := range spans {
		if !sp.allowed && sp.name != "" {
			unknown[sp.name] = true
		}
	}
	items := make([]string, 0, len(unknown))
	for token := range unknown {
		items = append(items, token)
	}
	sort.Strings(items)
	return items
}

// UnknownPlaceholders returns sorted unknown template variable names in text.
func UnknownPlaceholders(text string) []string {
	return unknownPlaceholders(text)
}

// IsKnownCommandKeyword reports whether keyword matches a built-in Fancun plugin command.
func IsKnownCommandKeyword(keyword string) bool {
	return knownCommandKeywords[strings.ToLower(strings.TrimSpace(keyword))]
}

// IsRecursiveCommand reports whether a step command attempts to invoke a workflow recursively.
func IsRecursiveCommand(command string) bool {
	kw, _ := splitFirst(command)
	return workflowKeywords[kw]
}

// InspectCommandRisk returns a human-readable risk reason if a step command is high-risk
// or uses a variable-controlled command keyword.
func InspectCommandRisk(command string) string {
	if commandKeywordUsesVariable(command) {
		return "命令关键词由变量动态控制，需要确认"
	}
	kw, args := splitFirst(command)
	return commandRiskReason(kw, args)
}

// ValidateImportJSON validates raw workflow export/import JSON and returns a descriptive error if invalid.
func ValidateImportJSON(raw string) error {
	_, err := parseWorkflowImport(raw)
	return err
}

func commandKeywordUsesVariable(command string) bool {
	fields := strings.Fields(strings.TrimSpace(command))
	if len(fields) == 0 {
		return false
	}
	firstToken := fields[0]
	return len(scanTemplateSpans(firstToken)) > 0
}

func pickResult(results []contracts.SearchResult, pick string) *contracts.SearchResult {
	if len(results) == 0 {
		return nil
	}
	pick = strings.ToLower(strings.TrimSpace(pick))
	if pick != "" {
		for i := range results {
			title := strings.ToLower(strings.TrimSpace(results[i].Title))
			previewTitle := strings.ToLower(strings.TrimSpace(results[i].Preview.Title))
			if strings.HasPrefix(title, pick) || strings.HasPrefix(previewTitle, pick) || strings.Contains(title, pick) {
				return &results[i]
			}
		}
		return nil
	}
	return &results[0]
}

func resultErrorOrDisabledReason(res contracts.SearchResult) (string, bool) {
	id := strings.ToLower(strings.TrimSpace(res.ID))
	title := strings.TrimSpace(res.Title)
	detail := strings.TrimSpace(res.Detail)
	if strings.HasPrefix(id, "plugin-disabled-") || strings.HasSuffix(title, "已停用") {
		if title != "" {
			return "插件已停用：" + title, true
		}
		return "目标插件已停用", true
	}
	if id == "plugin-unknown" {
		if sub := strings.TrimSpace(res.Subtitle); sub != "" {
			return fmt.Sprintf("未找到插件 %q", sub), true
		}
		return "未找到插件", true
	}
	if strings.EqualFold(strings.TrimSpace(res.Icon), "error") || strings.HasSuffix(id, "-error") {
		if title != "" && detail != "" && detail != title {
			return title + "：" + detail, true
		}
		if title != "" {
			return title, true
		}
		if detail != "" {
			return detail, true
		}
		return "插件返回错误", true
	}
	return "", false
}

func resultsOnlyErrors(results []contracts.SearchResult) (string, bool) {
	if len(results) == 0 {
		return "", false
	}
	var firstMsg string
	for _, res := range results {
		msg, isErr := resultErrorOrDisabledReason(res)
		if !isErr {
			return "", false
		}
		if firstMsg == "" {
			firstMsg = msg
		}
	}
	return firstMsg, firstMsg != ""
}

func resultOutput(result contracts.SearchResult) string {
	for _, action := range result.Actions {
		if action.Kind == contracts.ActionCopy {
			if text, ok := action.Payload["text"].(string); ok && strings.TrimSpace(text) != "" {
				return strings.TrimSpace(text)
			}
		}
	}
	for _, value := range []string{result.Detail, result.Preview.Text, result.Title} {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func failedRun(workflow Workflow, message string, steps []StepRun) RunResult {
	return RunResult{
		OK:           false,
		Message:      message,
		WorkflowID:   workflow.ID,
		WorkflowName: workflow.Name,
		Steps:        steps,
	}
}

func parseWorkflowImport(raw string) ([]Workflow, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("导入内容为空")
	}
	var payload workflowExportPayload
	if err := json.Unmarshal([]byte(raw), &payload); err == nil && len(payload.Workflows) > 0 {
		normalized := normalizeWorkflows(payload.Workflows)
		if len(normalized) == 0 {
			return nil, fmt.Errorf("导入内容没有合法工作流")
		}
		return normalized, nil
	}
	var workflows []Workflow
	if err := json.Unmarshal([]byte(raw), &workflows); err == nil && len(workflows) > 0 {
		normalized := normalizeWorkflows(workflows)
		if len(normalized) == 0 {
			return nil, fmt.Errorf("导入内容没有合法工作流")
		}
		return normalized, nil
	}
	return nil, fmt.Errorf("导入内容不是 Fancun 工作流 JSON")
}

func workflowExportPath(configPath string, exportedAt time.Time) string {
	base := filepath.Dir(configPath)
	if strings.TrimSpace(base) == "" || base == "." {
		base = defaultExportBase()
	}
	return filepath.Join(base, "exports", "fancun-workflows-"+exportedAt.Format("20060102-150405")+".json")
}

func defaultExportBase() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = os.Getenv("APPDATA")
	}
	if base == "" {
		base = "."
	}
	return filepath.Join(base, "Fancun")
}

func workflowRiskReasons(workflow Workflow, vars map[string]string) []string {
	reasons := []string{}
	for index, step := range workflow.Steps {
		rendered := renderTemplate(step.Command, vars)
		keyword, args := splitFirst(rendered)
		if reason := stepRenderedRiskReason(step.Command, keyword, args); reason != "" {
			reasons = append(reasons, "第 "+strconv.Itoa(index+1)+" 步: "+reason)
		}
	}
	return reasons
}

func stepRenderedRiskReason(rawCommand string, renderedKeyword string, renderedArgs string) string {
	if reason := commandRiskReason(renderedKeyword, renderedArgs); reason != "" {
		return reason
	}
	if commandKeywordUsesVariable(rawCommand) {
		return "命令关键词由变量动态控制，需要确认"
	}
	return ""
}

func commandRiskReason(keyword string, args string) string {
	keyword = strings.ToLower(strings.TrimSpace(keyword))
	args = strings.ToLower(strings.TrimSpace(args))
	switch keyword {
	case "sys", "system":
		command, _ := splitFirst(args)
		if command == "" {
			return "系统命令需要确认"
		}
		return "系统命令 `" + command + "` 需要确认"
	case "clip", "clipboard":
		if args == "clear" || args == "清空" {
			return "清理剪贴板历史需要确认"
		}
	case "cap", "capture", "截图历史", "捕获历史":
		if args == "clear" || args == "清空" {
			return "清理截图历史需要确认"
		}
	case "shot", "screenshot", "screen", "region", "截图", "区域截图":
		if args == "clear" || args == "清空" {
			return "清理截图历史需要确认"
		}
		return "触发屏幕截图需要确认"
	case "hosts", "host":
		if strings.Contains(args, "apply") || strings.Contains(args, "write") || strings.Contains(args, "启用") || strings.Contains(args, "写入") {
			return "写入 Hosts 需要确认"
		}
	case "launch", "start", "启动项":
		return "启动外部程序或启动项需要确认"
	case "airplay", "uxplay", "mirror", "投屏", "手机投屏", "iphone":
		return "投屏控制操作需要确认"
	case "api", "http", "接口", "接口测试", "apitest":
		return "发送外部网络 / API 请求需要确认"
	}
	return ""
}

func resultRiskReasons(result contracts.SearchResult) []string {
	reasons := []string{}
	for _, action := range result.Actions {
		if action.Kind == contracts.ActionDanger {
			reasons = append(reasons, result.Title+" -> "+action.Label)
			continue
		}
		if action.Payload != nil {
			if value, ok := action.Payload["requiresConfirmation"].(bool); ok && value {
				reasons = append(reasons, result.Title+" -> "+action.Label)
			}
		}
	}
	return reasons
}

func normalizeWorkflows(workflows []Workflow) []Workflow {
	seen := map[string]bool{}
	result := make([]Workflow, 0, len(workflows))
	for _, workflow := range workflows {
		workflow, ok := normalizeWorkflow(workflow)
		if !ok || seen[workflow.ID] {
			continue
		}
		seen[workflow.ID] = true
		result = append(result, workflow)
	}
	sortWorkflows(result)
	return result
}

func sortWorkflows(workflows []Workflow) {
	sort.SliceStable(workflows, func(i, j int) bool {
		return workflows[i].ID < workflows[j].ID
	})
}

func cloneWorkflows(workflows []Workflow) []Workflow {
	result := make([]Workflow, len(workflows))
	for i, workflow := range workflows {
		result[i] = workflow
		result[i].Steps = append([]Step{}, workflow.Steps...)
	}
	return result
}

func stepsText(steps []Step) string {
	lines := make([]string, 0, len(steps))
	for _, step := range steps {
		lines = append(lines, step.Command, step.Pick)
	}
	return strings.Join(lines, " ")
}

func uniqueID(workflows []Workflow, base string) string {
	used := map[string]bool{}
	for _, workflow := range workflows {
		used[workflow.ID] = true
	}
	if !used[base] {
		return base
	}
	for i := 2; i < 1000; i++ {
		id := base + "-" + strconv.Itoa(i)
		if !used[id] {
			return id
		}
	}
	return base + "-" + stableID(strconv.FormatInt(time.Now().UnixNano(), 10))[:8]
}

func stableID(value string) string {
	sum := sha1.Sum([]byte(strings.ToLower(strings.TrimSpace(value))))
	return hex.EncodeToString(sum[:])[:12]
}

func generateUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return stableID(strconv.FormatInt(time.Now().UnixNano(), 10))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func defaultPath() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = os.Getenv("APPDATA")
	}
	if base == "" {
		base = "."
	}
	return filepath.Join(base, "Fancun", "workflows.json")
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
