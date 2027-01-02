package apitesting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const gitCollectionFileName = "fancun-api-collection.json"

var (
	gitCommandTimeout   = 30 * time.Second
	pureTemplatePattern = regexp.MustCompile(`^\{\{\s*[A-Za-z0-9_$.-]+\s*\}\}$`)
)

type GitConfig struct {
	Path   string `json:"path,omitempty"`
	Remote string `json:"remote,omitempty"`
	Branch string `json:"branch,omitempty"`
}

type GitStatus struct {
	OK           bool     `json:"ok"`
	Message      string   `json:"message"`
	CollectionID string   `json:"collectionId,omitempty"`
	Path         string   `json:"path,omitempty"`
	Remote       string   `json:"remote,omitempty"`
	Branch       string   `json:"branch,omitempty"`
	Dirty        bool     `json:"dirty"`
	Files        []string `json:"files,omitempty"`
	Error        string   `json:"error,omitempty"`
}

func (s *Service) ConfigureGit(collectionID string, repoPath string, remote string) GitStatus {
	repoPath = strings.TrimSpace(repoPath)
	if repoPath == "" {
		return GitStatus{OK: false, Message: "请选择 Git 目录"}
	}
	absolutePath, err := filepath.Abs(repoPath)
	if err != nil {
		return GitStatus{OK: false, Message: "Git 目录无效", Error: err.Error()}
	}
	if err := ensureGitRepository(absolutePath, strings.TrimSpace(remote)); err != nil {
		return GitStatus{OK: false, Message: "Git 仓库初始化失败", Path: absolutePath, Error: err.Error()}
	}
	branch := currentGitBranch(absolutePath)

	s.mu.Lock()
	s.ensureActiveLocked()
	index := s.collectionIndexLocked(collectionID)
	if index < 0 {
		s.mu.Unlock()
		return GitStatus{OK: false, Message: "集合不存在", Path: absolutePath}
	}
	s.collections[index].Git = GitConfig{
		Path:   absolutePath,
		Remote: strings.TrimSpace(remote),
		Branch: branch,
	}
	s.collections[index].UpdatedAt = time.Now().Unix()
	collection := cloneCollection(s.collections[index])
	s.saveLockedWithStatus()
	saveErr := s.lastSaveError
	s.mu.Unlock()
	if saveErr != "" {
		return GitStatus{OK: false, Message: "Git 配置保存失败", Path: absolutePath, Error: saveErr}
	}
	if err := writeCollectionToGit(collection); err != nil {
		return GitStatus{OK: false, Message: "集合写入 Git 目录失败", Path: absolutePath, Error: err.Error()}
	}
	status := s.GitStatus(collection.ID)
	if status.OK {
		status.Message = "Git 已绑定"
	}
	return status
}

func (s *Service) GitStatus(collectionID string) GitStatus {
	collection, ok := s.collectionForGit(collectionID)
	if !ok {
		return GitStatus{OK: false, Message: "集合不存在"}
	}
	if strings.TrimSpace(collection.Git.Path) == "" {
		return GitStatus{OK: false, Message: "未绑定 Git 目录", CollectionID: collection.ID}
	}
	return gitStatusForCollection(collection, "Git 状态已更新")
}

func (s *Service) GitPull(collectionID string) GitStatus {
	collection, ok := s.collectionForGit(collectionID)
	if !ok {
		return GitStatus{OK: false, Message: "集合不存在"}
	}
	if strings.TrimSpace(collection.Git.Path) == "" {
		return GitStatus{OK: false, Message: "未绑定 Git 目录", CollectionID: collection.ID}
	}
	if _, err := runGit(collection.Git.Path, "pull", "--ff-only"); err != nil {
		return gitStatusWithError(collection, "拉取失败", err)
	}
	if err := s.loadCollectionFromGit(collection.ID); err != nil {
		return gitStatusWithError(collection, "拉取完成，合集导入失败", err)
	}
	return gitStatusForCollection(collection, "拉取完成")
}

func (s *Service) GitCommitPush(collectionID string, message string) GitStatus {
	collection, ok := s.collectionForGit(collectionID)
	if !ok {
		return GitStatus{OK: false, Message: "集合不存在"}
	}
	if strings.TrimSpace(collection.Git.Path) == "" {
		return GitStatus{OK: false, Message: "未绑定 Git 目录", CollectionID: collection.ID}
	}
	if err := writeCollectionToGit(collection); err != nil {
		return gitStatusWithError(collection, "集合写入 Git 目录失败", err)
	}
	if _, err := runGit(collection.Git.Path, "add", "--", gitCollectionFileName); err != nil {
		return gitStatusWithError(collection, "暂存失败", err)
	}
	status := gitStatusForCollection(collection, "")
	if status.OK && !status.Dirty {
		if strings.TrimSpace(collection.Git.Remote) == "" {
			status.Message = "没有本地修改"
			return status
		}
		if _, err := runGit(collection.Git.Path, "push"); err != nil {
			return gitStatusWithError(collection, "没有本地修改，推送失败", err)
		}
		status.Message = "没有本地修改"
		return status
	}
	message = firstNonEmpty(message, fmt.Sprintf("Update %s", collection.Name))
	if _, err := runGit(collection.Git.Path, "commit", "-m", message); err != nil {
		return gitStatusWithError(collection, "提交失败", err)
	}
	if strings.TrimSpace(collection.Git.Remote) == "" {
		return gitStatusForCollection(collection, "提交完成")
	}
	branch := status.Branch
	if branch == "" {
		branch = currentGitBranch(collection.Git.Path)
	}
	if _, err := runGit(collection.Git.Path, "push", "-u", "origin", branch); err != nil {
		return gitStatusWithError(collection, "提交完成，推送失败", err)
	}
	return gitStatusForCollection(collection, "提交并推送完成")
}

func (s *Service) syncCollectionToGit(collectionID string) error {
	collection, ok := s.collectionForGit(collectionID)
	if !ok || strings.TrimSpace(collection.Git.Path) == "" {
		return nil
	}
	return writeCollectionToGit(collection)
}

func (s *Service) loadCollectionFromGit(collectionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.collectionIndexLocked(collectionID)
	if index < 0 {
		return errors.New("集合不存在")
	}
	path := gitCollectionFilePath(s.collections[index])
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var loaded Collection
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return err
	}
	loaded.ID = s.collections[index].ID
	loaded.Git = s.collections[index].Git
	loaded = normalizeCollection(loaded)
	s.collections[index] = loaded
	s.activeID = loaded.ID
	s.saveLockedWithStatus()
	if s.lastSaveError != "" {
		return errors.New(s.lastSaveError)
	}
	return nil
}

func (s *Service) collectionForGit(collectionID string) (Collection, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	index := s.collectionIndexLocked(collectionID)
	if index < 0 {
		return Collection{}, false
	}
	return cloneCollection(s.collections[index]), true
}

func (s *Service) collectionIndexLocked(collectionID string) int {
	collectionID = strings.TrimSpace(collectionID)
	if collectionID == "" {
		collectionID = s.activeID
	}
	for index := range s.collections {
		if s.collections[index].ID == collectionID {
			return index
		}
	}
	return -1
}

func ensureGitRepository(path string, remote string) error {
	remote = strings.TrimSpace(remote)
	if err := validateGitRemote(remote); err != nil {
		return err
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		if _, err := runGit(path, "init"); err != nil {
			return err
		}
	}
	if remote == "" {
		return nil
	}
	if _, err := runGit(path, "remote", "get-url", "--", "origin"); err == nil {
		_, err = runGit(path, "remote", "set-url", "--", "origin", remote)
		return err
	}
	_, err := runGit(path, "remote", "add", "--", "origin", remote)
	return err
}

func validateGitRemote(remote string) error {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return nil
	}
	if strings.HasPrefix(remote, "-") {
		return errors.New("Git 远程仓库地址不能以 '-' 开头")
	}
	for _, r := range remote {
		if r <= 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return errors.New("Git 远程仓库地址不能包含空白或控制字符")
		}
	}
	lower := strings.ToLower(remote)
	if strings.Contains(lower, "ext::") || strings.HasPrefix(lower, "fd::") {
		return errors.New("不支持不安全的 Git 传输协议")
	}
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "ssh://") {
		parsed, err := url.Parse(remote)
		if err != nil || parsed.Host == "" || strings.HasPrefix(parsed.Host, "-") {
			return errors.New("Git 远程仓库 URL 无效")
		}
		return nil
	}
	if strings.HasPrefix(remote, "git@") {
		rest := strings.TrimPrefix(remote, "git@")
		colon := strings.IndexByte(rest, ':')
		if colon <= 0 || colon == len(rest)-1 {
			return errors.New("Git SSH 远程仓库格式无效")
		}
		host := rest[:colon]
		repoPath := rest[colon+1:]
		if strings.HasPrefix(host, "-") || strings.ContainsAny(host, `/\`) || strings.Contains(host, "::") {
			return errors.New("Git SSH 远程仓库主机无效")
		}
		if strings.HasPrefix(repoPath, "-") || strings.Contains(repoPath, "::") || strings.ContainsRune(repoPath, '\\') {
			return errors.New("Git SSH 远程仓库路径无效")
		}
		return nil
	}
	return errors.New("Git 远程仓库仅支持 https://、http://、ssh:// 或 git@... 格式")
}

func writeCollectionToGit(collection Collection) error {
	if strings.TrimSpace(collection.Git.Path) == "" {
		return nil
	}
	if err := os.MkdirAll(collection.Git.Path, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(gitFileCollection(normalizeCollection(collection)), "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(gitCollectionFilePath(collection), raw, 0o644)
}

type gitFileCollectionPayload struct {
	ID                  string        `json:"id"`
	Name                string        `json:"name"`
	Auth                *AuthConfig   `json:"auth,omitempty"`
	Headers             []Header      `json:"headers,omitempty"`
	Variables           []Variable    `json:"variables"`
	Environments        []Environment `json:"environments"`
	Requests            []Request     `json:"requests"`
	ActiveEnvironmentID string        `json:"activeEnvironmentId"`
	ActiveRequestID     string        `json:"activeRequestId"`
	UpdatedAt           int64         `json:"updatedAt"`
}

func gitFileCollection(collection Collection) gitFileCollectionPayload {
	var headers []Header
	if collection.Headers != nil {
		headers = append([]Header(nil), collection.Headers...)
	}
	return gitFileCollectionPayload{
		ID:                  collection.ID,
		Name:                collection.Name,
		Auth:                redactGitAuth(collection.Auth),
		Headers:             headers,
		Variables:           redactGitVariables(collection.Variables),
		Environments:        redactGitEnvironments(collection.Environments),
		Requests:            redactGitRequests(collection.Requests),
		ActiveEnvironmentID: collection.ActiveEnvironmentID,
		ActiveRequestID:     collection.ActiveRequestID,
		UpdatedAt:           collection.UpdatedAt,
	}
}

func redactGitSecretField(val string) string {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return ""
	}
	if pureTemplatePattern.MatchString(trimmed) {
		return trimmed
	}
	return ""
}

func redactGitAuth(auth *AuthConfig) *AuthConfig {
	if auth == nil {
		return nil
	}
	copied := *auth
	copied.Token = redactGitSecretField(copied.Token)
	copied.Password = redactGitSecretField(copied.Password)
	copied.Value = redactGitSecretField(copied.Value)
	return &copied
}

func redactGitRequests(requests []Request) []Request {
	if requests == nil {
		return nil
	}
	out := make([]Request, len(requests))
	for i, req := range requests {
		copied := req
		copied.Auth = redactGitAuth(req.Auth)
		copied.Settings = cloneSettings(req.Settings)
		if req.FormFields != nil {
			copied.FormFields = append([]FormField(nil), req.FormFields...)
		}
		if req.Params != nil {
			copied.Params = append([]Param(nil), req.Params...)
		}
		if req.Headers != nil {
			copied.Headers = append([]Header(nil), req.Headers...)
		}
		if req.Vars != nil {
			copied.Vars = append([]VarExtract(nil), req.Vars...)
		}
		if req.Assertions != nil {
			copied.Assertions = append([]Assertion(nil), req.Assertions...)
		}
		out[i] = copied
	}
	return out
}

func redactGitVariables(variables []Variable) []Variable {
	if variables == nil {
		return nil
	}
	redacted := make([]Variable, len(variables))
	for i, variable := range variables {
		if variable.Secret {
			variable.Value = ""
		}
		redacted[i] = variable
	}
	return redacted
}

func redactGitEnvironments(environments []Environment) []Environment {
	if environments == nil {
		return nil
	}
	redacted := make([]Environment, len(environments))
	for i, environment := range environments {
		environment.Variables = redactGitVariables(environment.Variables)
		redacted[i] = environment
	}
	return redacted
}

func gitCollectionFilePath(collection Collection) string {
	return filepath.Join(collection.Git.Path, gitCollectionFileName)
}

func gitStatusForCollection(collection Collection, message string) GitStatus {
	output, err := runGit(collection.Git.Path, "status", "--porcelain=v1", "--branch")
	if err != nil {
		return gitStatusWithError(collection, "Git 状态读取失败", err)
	}
	status := GitStatus{
		OK:           true,
		Message:      firstNonEmpty(message, "Git 状态已更新"),
		CollectionID: collection.ID,
		Path:         collection.Git.Path,
		Remote:       collection.Git.Remote,
		Files:        []string{},
	}
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			if status.Branch == "" {
				status.Branch = parsePorcelainBranch(line)
			}
			continue
		}
		status.Dirty = true
		status.Files = append(status.Files, line)
	}
	if status.Branch == "" {
		status.Branch = currentGitBranch(collection.Git.Path)
	}
	return status
}

func parsePorcelainBranch(headerLine string) string {
	branch := strings.TrimSpace(strings.TrimPrefix(headerLine, "## "))
	branch = strings.TrimPrefix(branch, "No commits yet on ")
	branch = strings.TrimPrefix(branch, "Initial commit on ")
	if idx := strings.Index(branch, "..."); idx >= 0 {
		branch = branch[:idx]
	}
	branch = strings.TrimSpace(branch)
	if branch == "HEAD (no branch)" || strings.HasPrefix(branch, "HEAD ") {
		return ""
	}
	return branch
}

func gitStatusWithError(collection Collection, message string, err error) GitStatus {
	return GitStatus{
		OK:           false,
		Message:      message,
		CollectionID: collection.ID,
		Path:         collection.Git.Path,
		Remote:       collection.Git.Remote,
		Branch:       currentGitBranch(collection.Git.Path),
		Error:        err.Error(),
	}
}

func currentGitBranch(path string) string {
	output, err := runGit(path, "branch", "--show-current")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(output)
}

func runGit(path string, args ...string) (string, error) {
	return runGitWithTimeout(path, gitCommandTimeout, args...)
}

func runGitWithTimeout(path string, timeout time.Duration, args ...string) (string, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	command := exec.CommandContext(ctx, "git", append([]string{"-C", path}, args...)...)
	command.WaitDelay = 500 * time.Millisecond
	configureGitCommand(command)
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return strings.TrimSpace(stdout.String()), fmt.Errorf("git 命令超时 (%s)", timeout)
		}
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return strings.TrimSpace(stdout.String()), errors.New(detail)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func cloneCollection(collection Collection) Collection {
	return cloneCollectionValue(collection)
}
