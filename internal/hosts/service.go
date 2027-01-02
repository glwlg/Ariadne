package hosts

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fancun/internal/appdb"
)

const (
	systemProfileID = "system-hosts"
	localProfile    = "local"
	remoteProfile   = "remote"

	maxRemoteHostsBytes = 2 * 1024 * 1024

	fancunStartMarker = "# ================= FANCUN HOSTS START ================="
	fancunEndMarker   = "# ================= FANCUN HOSTS END ================="
	legacyStartMarker = "# ================= X-TOOLS HOSTS START ================="
	legacyEndMarker   = "# ================= X-TOOLS HOSTS END ================="
)

type Profile struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	Enabled   bool   `json:"enabled"`
	Type      string `json:"type"`
	URL       string `json:"url,omitempty"`
	System    bool   `json:"system"`
	UpdatedAt int64  `json:"updatedAt,omitempty"`
}

type Conflict struct {
	Host   string   `json:"host"`
	Family string   `json:"family,omitempty"`
	IPs    []string `json:"ips"`
}

type ApplyPreview struct {
	HostsPath        string       `json:"hostsPath"`
	LineCount        int          `json:"lineCount"`
	AddedLines       int          `json:"addedLines"`
	RemovedLines     int          `json:"removedLines"`
	Changed          bool         `json:"changed"`
	EnabledProfiles  []string     `json:"enabledProfiles"`
	Conflicts        []Conflict   `json:"conflicts"`
	Diagnostics      []Diagnostic `json:"diagnostics,omitempty"`
	CurrentContent   string       `json:"currentContent"`
	FinalContent     string       `json:"finalContent"`
	DiffText         string       `json:"diffText"`
	RequiresConfirm  bool         `json:"requiresConfirm"`
	LastPreviewError string       `json:"lastPreviewError,omitempty"`
}

type ApplyResult struct {
	OK                  bool         `json:"ok"`
	Message             string       `json:"message"`
	RequiresConfirm     bool         `json:"requiresConfirm"`
	Preview             ApplyPreview `json:"preview"`
	LastApplyError      string       `json:"lastApplyError,omitempty"`
	ConfirmationCommand string       `json:"confirmationCommand,omitempty"`
	DNSFlushed          bool         `json:"dnsFlushed,omitempty"`
	DNSFlushError       string       `json:"dnsFlushError,omitempty"`
}

type Status struct {
	ConfigPath        string    `json:"configPath"`
	HostsPath         string    `json:"hostsPath"`
	Count             int       `json:"count"`
	EnabledCount      int       `json:"enabledCount"`
	SystemReadable    bool      `json:"systemReadable"`
	SystemBytes       int64     `json:"systemBytes"`
	LastSaveError     string    `json:"lastSaveError,omitempty"`
	LastReadError     string    `json:"lastReadError,omitempty"`
	LastApplyError    string    `json:"lastApplyError,omitempty"`
	LastRemoteError   string    `json:"lastRemoteError,omitempty"`
	Profiles          []Profile `json:"profiles"`
	VirtualizedPath   string    `json:"virtualizedPath,omitempty"`
	VirtualizedExists bool      `json:"virtualizedExists"`
	VirtualizedBytes  int64     `json:"virtualizedBytes"`
	CanRollback       bool      `json:"canRollback"`
	LastBackupAt      string    `json:"lastBackupAt,omitempty"`
	BackupCount       int       `json:"backupCount"`
}

type Service struct {
	mu                sync.RWMutex
	configPath        string
	hostsPath         string
	profiles          []Profile
	lastSaveError     string
	lastReadError     string
	lastApplyError    string
	lastRemoteError   string
	lastBackup        *Backup
	httpClient        *http.Client
	writeHosts        func(string, string) error
	flushDNS          func() error
	virtualizedKey    string
	virtualizedPath   string
	virtualizedExists bool
	virtualizedBytes  int64
}

func NewService() *Service {
	return NewServiceWithPaths(defaultConfigPath(), defaultHostsPath())
}

func NewServiceWithPaths(configPath string, hostsPath string) *Service {
	service := &Service{
		configPath: configPath,
		hostsPath:  hostsPath,
		httpClient: &http.Client{Timeout: 10 * time.Second},
		writeHosts: writeHostsContent,
		flushDNS:   FlushDNSCache,
	}
	service.load()
	return service
}

func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshSystemProfileLocked()
	return s.statusLocked()
}

func (s *Service) List() []Profile {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshSystemProfileLocked()
	return append([]Profile{}, s.profiles...)
}

// ListBackups returns stored system hosts backups (up to 20, newest first).
func (s *Service) ListBackups() []Backup {
	s.mu.Lock()
	configPath := s.configPath
	last := s.lastBackup
	s.mu.Unlock()

	if configPath != "" {
		if backups, err := listHostsBackupsFromSQLite(configPath, 20); err == nil {
			return backups
		}
	}
	if last != nil {
		return []Backup{*last}
	}
	return nil
}

func (s *Service) Upsert(next Profile) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	rawID := strings.TrimSpace(next.ID)
	rawTitle := strings.TrimSpace(next.Title)
	if next.System || rawID == systemProfileID {
		s.lastSaveError = "系统 Hosts 方案不能直接修改"
		return s.statusLocked()
	}
	if rawTitle == "" {
		s.lastSaveError = "Hosts 方案标题不能为空"
		return s.statusLocked()
	}
	next = normalizeProfile(next)
	if next.ID == "" {
		next.ID = "hosts-" + stableID(next.Title+"|"+strconvUnixNano())
	}
	next.System = false
	next.UpdatedAt = time.Now().Unix()

	replaced := false
	for i := range s.profiles {
		if s.profiles[i].ID == next.ID && !s.profiles[i].System {
			s.profiles[i] = next
			replaced = true
			break
		}
	}
	if !replaced {
		s.profiles = append(s.profiles, next)
	}
	sortProfiles(s.profiles)
	s.upsertLockedWithStatus(next)
	return s.statusLocked()
}

func (s *Service) NewProfile() Status {
	return s.Upsert(Profile{
		Title:   "New Hosts Profile",
		Content: "# Local Hosts\n127.0.0.1 example.local\n",
		Type:    localProfile,
		Enabled: false,
	})
}

func (s *Service) Remove(id string) Status {
	id = strings.TrimSpace(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" || id == systemProfileID {
		return s.statusLocked()
	}
	next := make([]Profile, 0, len(s.profiles))
	for _, profile := range s.profiles {
		if profile.ID != id {
			next = append(next, profile)
		}
	}
	s.profiles = next
	s.deleteLockedWithStatus(id)
	return s.statusLocked()
}

func (s *Service) SetEnabled(id string, enabled bool) Status {
	id = strings.TrimSpace(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	var updatedAt int64
	found := false
	for i := range s.profiles {
		if s.profiles[i].ID == id && !s.profiles[i].System {
			updatedAt = time.Now().Unix()
			s.profiles[i].Enabled = enabled
			s.profiles[i].UpdatedAt = updatedAt
			found = true
			break
		}
	}
	if found {
		s.setEnabledLockedWithStatus(id, enabled, updatedAt)
	}
	return s.statusLocked()
}

func (s *Service) FetchRemote(id string) Status {
	id = strings.TrimSpace(id)
	s.mu.Lock()
	var target Profile
	targetIndex := -1
	for i, profile := range s.profiles {
		if profile.ID == id && !profile.System {
			target = profile
			targetIndex = i
			break
		}
	}
	s.mu.Unlock()

	if targetIndex < 0 {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.lastRemoteError = "未找到 Hosts 方案"
		return s.statusLocked()
	}
	if target.Type != remoteProfile {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.lastRemoteError = "当前方案不是远程拉取模式"
		return s.statusLocked()
	}
	parsed, err := url.Parse(strings.TrimSpace(target.URL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.lastRemoteError = "远程 Hosts URL 只支持 http/https"
		return s.statusLocked()
	}
	content, err := s.fetchURL(parsed.String())
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.lastRemoteError = err.Error()
		return s.statusLocked()
	}
	var updated Profile
	found := false
	for i := range s.profiles {
		if s.profiles[i].ID == id && !s.profiles[i].System {
			s.profiles[i].Content = strings.ToValidUTF8(content, "")
			s.profiles[i].UpdatedAt = time.Now().Unix()
			updated = s.profiles[i]
			found = true
			break
		}
	}
	s.lastRemoteError = ""
	if found {
		s.upsertLockedWithStatus(updated)
	}
	return s.statusLocked()
}

func (s *Service) PreviewApply() ApplyPreview {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshSystemProfileLocked()
	return s.applyPreviewLocked()
}

func (s *Service) ApplyEnabledProfiles(confirmed bool) ApplyResult {
	s.mu.Lock()
	s.refreshSystemProfileLocked()
	preview := s.applyPreviewLocked()
	if !confirmed {
		s.mu.Unlock()
		return ApplyResult{
			OK:              false,
			Message:         "需要确认后写入系统 Hosts",
			RequiresConfirm: true,
			Preview:         preview,
		}
	}
	finalContent := preview.FinalContent
	previousContent, readErr := readHostsBackupContent(s.hostsPath)
	if readErr != nil {
		s.lastApplyError = readErr.Error()
		s.mu.Unlock()
		return ApplyResult{OK: false, Message: "读取当前系统 Hosts 失败", Preview: preview, LastApplyError: s.lastApplyError}
	}
	now := time.Now().UTC()
	backup := Backup{
		CreatedAt:     now.Unix(),
		CreatedAtText: now.Format(time.RFC3339),
		HostsPath:     s.hostsPath,
		Content:       previousContent,
		Reason:        "pre_apply",
	}
	prevBackup := s.lastBackup
	if s.configPath != "" {
		id, err := saveHostsBackupToSQLite(s.configPath, backup)
		if err != nil {
			s.lastApplyError = err.Error()
			s.mu.Unlock()
			return ApplyResult{OK: false, Message: "保存系统 Hosts 备份失败", Preview: preview, LastApplyError: s.lastApplyError}
		}
		backup.ID = id
	}
	s.lastBackup = &backup
	s.mu.Unlock()

	if err := s.writeHostsFile(s.hostsPath, finalContent); err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.configPath != "" && backup.ID > 0 {
			_ = deleteHostsBackupFromSQLite(s.configPath, backup.ID)
		}
		s.lastBackup = prevBackup
		s.lastApplyError = err.Error()
		return ApplyResult{OK: false, Message: "写入系统 Hosts 失败", Preview: preview, LastApplyError: s.lastApplyError}
	}

	dnsErr := s.flushDNSCache()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastApplyError = ""
	s.refreshSystemProfileLocked()
	res := ApplyResult{
		OK:         true,
		Message:    "已写入系统 Hosts 并刷新 DNS 缓存",
		Preview:    preview,
		DNSFlushed: dnsErr == nil,
	}
	if dnsErr != nil {
		res.Message = "已写入系统 Hosts（DNS 缓存刷新未生效）"
		res.DNSFlushError = dnsErr.Error()
	}
	return res
}

func (s *Service) RollbackHosts() ApplyResult {
	s.mu.Lock()
	s.refreshSystemProfileLocked()
	backup, ok := s.latestBackupLocked()
	if !ok {
		s.lastApplyError = "没有可回滚的系统 Hosts 备份"
		preview := s.applyPreviewLocked()
		s.mu.Unlock()
		return ApplyResult{
			OK:             false,
			Message:        "没有可回滚的系统 Hosts 备份",
			Preview:        preview,
			LastApplyError: "没有可回滚的系统 Hosts 备份",
		}
	}
	s.mu.Unlock()
	return s.applyRollbackBackup(backup)
}

// RollbackToBackup restores the system hosts file to a specific stored backup snapshot by ID.
func (s *Service) RollbackToBackup(id int64) ApplyResult {
	s.mu.Lock()
	s.refreshSystemProfileLocked()
	backup, ok := s.backupByIDLocked(id)
	if !ok {
		s.lastApplyError = "未找到指定的系统 Hosts 备份"
		preview := s.applyPreviewLocked()
		s.mu.Unlock()
		return ApplyResult{
			OK:             false,
			Message:        "未找到指定的系统 Hosts 备份",
			Preview:        preview,
			LastApplyError: "未找到指定的系统 Hosts 备份",
		}
	}
	s.mu.Unlock()
	return s.applyRollbackBackup(backup)
}

func (s *Service) applyRollbackBackup(backup Backup) ApplyResult {
	s.mu.Lock()
	s.refreshSystemProfileLocked()
	current := systemContent(s.profiles)
	added, removed := lineDelta(current, backup.Content)
	preview := ApplyPreview{
		HostsPath:       s.hostsPath,
		LineCount:       len(splitLines(backup.Content)),
		AddedLines:      added,
		RemovedLines:    removed,
		Changed:         current != backup.Content,
		Conflicts:       detectConflicts(backup.Content),
		Diagnostics:     DiagnoseContent(backup.Content),
		CurrentContent:  current,
		FinalContent:    backup.Content,
		DiffText:        simpleDiff(current, backup.Content, 240),
		RequiresConfirm: false,
	}
	hostsPath := s.hostsPath
	s.mu.Unlock()

	if err := s.writeHostsFile(hostsPath, backup.Content); err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.lastApplyError = err.Error()
		return ApplyResult{OK: false, Message: "回滚系统 Hosts 失败", Preview: preview, LastApplyError: s.lastApplyError}
	}

	dnsErr := s.flushDNSCache()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastApplyError = ""
	s.refreshSystemProfileLocked()
	res := ApplyResult{
		OK:         true,
		Message:    "已回滚系统 Hosts 并刷新 DNS 缓存",
		Preview:    preview,
		DNSFlushed: dnsErr == nil,
	}
	if dnsErr != nil {
		res.Message = "已回滚系统 Hosts（DNS 缓存刷新未生效）"
		res.DNSFlushError = dnsErr.Error()
	}
	return res
}

func (s *Service) latestBackupLocked() (Backup, bool) {
	if s.configPath != "" {
		if backup, ok, err := loadLatestHostsBackupFromSQLite(s.configPath); err == nil && ok {
			s.lastBackup = &backup
			return backup, true
		}
	}
	if s.lastBackup != nil {
		return *s.lastBackup, true
	}
	return Backup{}, false
}

func (s *Service) backupByIDLocked(id int64) (Backup, bool) {
	if id <= 0 {
		return Backup{}, false
	}
	if s.configPath != "" {
		if backup, ok, err := loadHostsBackupByIDFromSQLite(s.configPath, id); err == nil && ok {
			return backup, true
		}
	}
	if s.lastBackup != nil && s.lastBackup.ID == id {
		return *s.lastBackup, true
	}
	return Backup{}, false
}

func (s *Service) writeHostsFile(path string, content string) error {
	if s.writeHosts != nil {
		return s.writeHosts(path, content)
	}
	return writeHostsContent(path, content)
}

func (s *Service) flushDNSCache() error {
	if s.flushDNS != nil {
		return s.flushDNS()
	}
	return FlushDNSCache()
}

func readHostsBackupContent(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("缺少 Hosts 路径")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return strings.ToValidUTF8(string(raw), ""), nil
}

func (s *Service) fetchURL(rawURL string) (string, error) {
	resp, err := s.httpClient.Get(rawURL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("远程 Hosts 返回状态 %s", resp.Status)
	}
	if resp.ContentLength > maxRemoteHostsBytes {
		return "", fmt.Errorf("远程 Hosts 文件超过 2 MB 大小限制（%d 字节）", resp.ContentLength)
	}
	reader := io.LimitReader(resp.Body, maxRemoteHostsBytes+1)
	data, err := io.ReadAll(reader)
	if err != nil {
		return "", err
	}
	if len(data) > maxRemoteHostsBytes {
		return "", fmt.Errorf("远程 Hosts 文件超过 2 MB 大小限制，已中止拉取")
	}
	return strings.ToValidUTF8(string(data), ""), nil
}

func (s *Service) load() {
	loaded := []Profile{}
	if s.configPath != "" {
		if profiles, ok, err := loadProfilesFromSQLite(s.configPath); err == nil && ok {
			loaded = normalizeProfiles(profiles)
		}
		if backup, ok, err := loadLatestHostsBackupFromSQLite(s.configPath); err == nil && ok {
			s.lastBackup = &backup
		}
	}
	s.profiles = ensureSystemProfile(loaded)
	s.refreshSystemProfileLocked()
	sortProfiles(s.profiles)
}

func (s *Service) statusLocked() Status {
	systemReadable := false
	systemBytes := int64(0)
	if info, err := os.Stat(s.hostsPath); err == nil && !info.IsDir() {
		systemReadable = true
		systemBytes = info.Size()
	}
	storagePath := firstNonEmpty(appdb.DatabasePathForPath(s.configPath), s.configPath)
	virtualizedPath, virtualizedExists, virtualizedBytes := s.virtualizedFileLocked(storagePath)
	status := Status{
		ConfigPath:        storagePath,
		HostsPath:         s.hostsPath,
		Count:             len(s.profiles),
		SystemReadable:    systemReadable,
		SystemBytes:       systemBytes,
		LastSaveError:     s.lastSaveError,
		LastReadError:     s.lastReadError,
		LastApplyError:    s.lastApplyError,
		LastRemoteError:   s.lastRemoteError,
		Profiles:          append([]Profile{}, s.profiles...),
		VirtualizedPath:   virtualizedPath,
		VirtualizedExists: virtualizedExists,
		VirtualizedBytes:  virtualizedBytes,
	}
	if s.configPath != "" {
		if backups, err := listHostsBackupsFromSQLite(s.configPath, 20); err == nil {
			status.BackupCount = len(backups)
			if len(backups) > 0 {
				latest := backups[0]
				s.lastBackup = &latest
			}
		}
	}
	if s.lastBackup != nil {
		status.CanRollback = true
		status.LastBackupAt = s.lastBackup.CreatedAtText
		if status.BackupCount == 0 {
			status.BackupCount = 1
		}
	}
	for _, profile := range s.profiles {
		if profile.Enabled && !profile.System {
			status.EnabledCount++
		}
	}
	return status
}

func (s *Service) virtualizedFileLocked(storagePath string) (string, bool, int64) {
	appData := os.Getenv("APPDATA")
	localAppData := os.Getenv("LOCALAPPDATA")
	cacheKey := storagePath + "|" + appData + "|" + localAppData
	if s.virtualizedKey != cacheKey {
		s.virtualizedPath, s.virtualizedExists, s.virtualizedBytes = findVirtualizedFile(storagePath, appData, localAppData)
		s.virtualizedKey = cacheKey
	} else if s.virtualizedPath != "" {
		if info, err := os.Stat(s.virtualizedPath); err == nil && !info.IsDir() {
			s.virtualizedExists = true
			s.virtualizedBytes = info.Size()
		} else {
			s.virtualizedExists = false
			s.virtualizedBytes = 0
		}
	}
	return s.virtualizedPath, s.virtualizedExists, s.virtualizedBytes
}

func (s *Service) upsertLockedWithStatus(profile Profile) {
	s.lastSaveError = ""
	if s.configPath == "" {
		return
	}
	if err := upsertHostProfileToSQLite(s.configPath, profile); err != nil {
		s.lastSaveError = err.Error()
	}
}

func (s *Service) setEnabledLockedWithStatus(id string, enabled bool, updatedAt int64) {
	s.lastSaveError = ""
	if s.configPath == "" {
		return
	}
	if err := setHostProfileEnabledInSQLite(s.configPath, id, enabled, updatedAt); err != nil {
		s.lastSaveError = err.Error()
	}
}

func (s *Service) deleteLockedWithStatus(id string) {
	s.lastSaveError = ""
	if s.configPath == "" {
		return
	}
	if err := deleteHostProfileFromSQLite(s.configPath, id); err != nil {
		s.lastSaveError = err.Error()
	}
}

func (s *Service) saveLockedWithStatus() {
	s.lastSaveError = ""
	if err := s.saveLocked(); err != nil {
		s.lastSaveError = err.Error()
	}
}

func (s *Service) saveLocked() error {
	if s.configPath == "" {
		return nil
	}
	persisted := []Profile{}
	for _, profile := range s.profiles {
		if profile.System {
			continue
		}
		persisted = append(persisted, normalizeProfile(profile))
	}
	return saveProfilesToSQLite(s.configPath, persisted)
}

func (s *Service) refreshSystemProfileLocked() {
	content := ""
	s.lastReadError = ""
	if s.hostsPath != "" {
		raw, err := os.ReadFile(s.hostsPath)
		if err == nil {
			content = strings.ToValidUTF8(string(raw), "")
		} else {
			s.lastReadError = err.Error()
		}
	}
	system := Profile{
		ID:      systemProfileID,
		Title:   "系统 Hosts",
		Content: content,
		Type:    localProfile,
		System:  true,
	}
	found := false
	for i := range s.profiles {
		if s.profiles[i].System || s.profiles[i].ID == systemProfileID {
			s.profiles[i] = system
			found = true
			break
		}
	}
	if !found {
		s.profiles = append([]Profile{system}, s.profiles...)
	}
}

func (s *Service) applyPreviewLocked() ApplyPreview {
	current := systemContent(s.profiles)
	base := stripManagedBlocks(current)
	enabledProfiles := []Profile{}
	enabledTitles := []string{}
	for _, profile := range s.profiles {
		if profile.System || !profile.Enabled {
			continue
		}
		enabledProfiles = append(enabledProfiles, profile)
		enabledTitles = append(enabledTitles, profile.Title)
	}
	finalContent := buildFinalHosts(base, enabledProfiles)
	added, removed := lineDelta(current, finalContent)
	return ApplyPreview{
		HostsPath:       s.hostsPath,
		LineCount:       len(splitLines(finalContent)),
		AddedLines:      added,
		RemovedLines:    removed,
		Changed:         current != finalContent,
		EnabledProfiles: enabledTitles,
		Conflicts:       detectConflicts(finalContent),
		Diagnostics:     DiagnoseContent(finalContent),
		CurrentContent:  current,
		FinalContent:    finalContent,
		DiffText:        simpleDiff(current, finalContent, 240),
		RequiresConfirm: true,
	}
}

func buildFinalHosts(base string, enabled []Profile) string {
	finalContent := strings.TrimSpace(stripManagedBlocks(base))
	injected := []string{}
	for _, profile := range enabled {
		content := strings.TrimSpace(sanitizeManagedMarkers(profile.Content))
		if content == "" {
			continue
		}
		title := strings.ReplaceAll(strings.ReplaceAll(profile.Title, "\r", " "), "\n", " ")
		injected = append(injected, "# --- Profile: "+title+" ---\n"+content)
	}
	if len(injected) == 0 {
		return normalizeHostsEnding(finalContent)
	}
	if finalContent != "" {
		finalContent += "\n\n"
	}
	finalContent += fancunStartMarker + "\n" + strings.Join(injected, "\n\n") + "\n" + fancunEndMarker
	return normalizeHostsEnding(finalContent)
}

func sanitizeManagedMarkers(content string) string {
	normalized := strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(normalized, "\n")
	changed := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch trimmed {
		case fancunStartMarker, fancunEndMarker, legacyStartMarker, legacyEndMarker:
			neutralized := strings.ReplaceAll(trimmed, "HOSTS START", "HOSTS_START")
			neutralized = strings.ReplaceAll(neutralized, "HOSTS END", "HOSTS_END")
			lines[i] = "# [escaped] " + strings.TrimPrefix(neutralized, "# ")
			changed = true
		}
	}
	if !changed {
		return normalized
	}
	return strings.Join(lines, "\n")
}

func stripManagedBlocks(content string) string {
	content = stripMarkerBlock(content, fancunStartMarker, fancunEndMarker)
	content = stripMarkerBlock(content, legacyStartMarker, legacyEndMarker)
	return strings.TrimSpace(content)
}

// stripMarkerBlock removes managed marker blocks line-by-line, defending against both
// forged/embedded end markers inside a block and truncated blocks missing an end marker.
func stripMarkerBlock(content string, start string, end string) string {
	normalized := strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(normalized, "\n")

	var out []string
	i := 0
	for i < len(lines) {
		if strings.TrimSpace(lines[i]) != start {
			out = append(out, lines[i])
			i++
			continue
		}

		// Trim trailing blank lines immediately before the managed block.
		for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			out = out[:len(out)-1]
		}

		// Locate matching end marker: if another end marker appears before any later
		// start marker, extend through the later end marker so spoofed end comments
		// inside the block cannot leak orphaned lines.
		endIdx := -1
		for j := i + 1; j < len(lines); j++ {
			trimmed := strings.TrimSpace(lines[j])
			if trimmed == start && endIdx >= 0 {
				break
			}
			if trimmed == end {
				endIdx = j
			}
		}

		if endIdx < 0 {
			// Missing end marker: strip through EOF so damaged blocks are never duplicated.
			break
		}

		// Skip past the end marker and any blank lines immediately following it.
		i = endIdx + 1
		for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
			i++
		}
		if len(out) > 0 && i < len(lines) {
			out = append(out, "")
		}
	}

	return strings.TrimSpace(strings.Join(out, "\n"))
}

func simpleDiff(current string, final string, limit int) string {
	currentLines := splitLines(current)
	finalLines := splitLines(final)
	currentSet := countedLines(currentLines)
	finalSet := countedLines(finalLines)
	out := []string{}
	for _, line := range finalLines {
		if currentSet[line] > 0 {
			currentSet[line]--
			continue
		}
		out = append(out, "+ "+line)
		if len(out) >= limit {
			out = append(out, "... diff truncated")
			return strings.Join(out, "\n")
		}
	}
	for _, line := range currentLines {
		if finalSet[line] > 0 {
			finalSet[line]--
			continue
		}
		out = append(out, "- "+line)
		if len(out) >= limit {
			out = append(out, "... diff truncated")
			return strings.Join(out, "\n")
		}
	}
	if len(out) == 0 {
		return "(无差异)"
	}
	return strings.Join(out, "\n")
}

func lineDelta(current string, final string) (int, int) {
	currentLines := countedLines(splitLines(current))
	finalLines := countedLines(splitLines(final))
	added := 0
	removed := 0
	for line, count := range finalLines {
		if diff := count - currentLines[line]; diff > 0 {
			added += diff
		}
	}
	for line, count := range currentLines {
		if diff := count - finalLines[line]; diff > 0 {
			removed += diff
		}
	}
	return added, removed
}

func splitLines(content string) []string {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	return strings.Split(strings.TrimRight(normalized, "\n"), "\n")
}

func countedLines(lines []string) map[string]int {
	counts := map[string]int{}
	for _, line := range lines {
		counts[line]++
	}
	return counts
}

func normalizeProfiles(profiles []Profile) []Profile {
	result := make([]Profile, 0, len(profiles))
	seen := map[string]bool{}
	for _, profile := range profiles {
		profile = normalizeProfile(profile)
		if profile.ID == "" || seen[profile.ID] {
			continue
		}
		seen[profile.ID] = true
		result = append(result, profile)
	}
	return ensureSystemProfile(result)
}

func normalizeProfile(profile Profile) Profile {
	profile.ID = strings.TrimSpace(profile.ID)
	profile.Title = strings.TrimSpace(profile.Title)
	profile.Type = oneOf(profile.Type, localProfile, localProfile, remoteProfile)
	profile.URL = strings.TrimSpace(profile.URL)
	profile.Content = strings.ReplaceAll(profile.Content, "\r\n", "\n")
	profile.Content = strings.ReplaceAll(profile.Content, "\r", "\n")
	if profile.ID == "" && profile.Title != "" {
		profile.ID = "hosts-" + stableID(profile.Title)
	}
	return profile
}

func ensureSystemProfile(profiles []Profile) []Profile {
	hasSystem := false
	result := []Profile{}
	for _, profile := range profiles {
		if profile.System || profile.ID == systemProfileID {
			if hasSystem {
				continue
			}
			hasSystem = true
			profile.ID = systemProfileID
			profile.Title = "系统 Hosts"
			profile.System = true
			profile.Enabled = false
			profile.Type = localProfile
			result = append(result, profile)
			continue
		}
		result = append(result, profile)
	}
	if !hasSystem {
		result = append([]Profile{{ID: systemProfileID, Title: "系统 Hosts", Type: localProfile, System: true}}, result...)
	}
	return result
}

func sortProfiles(profiles []Profile) {
	sort.SliceStable(profiles, func(i, j int) bool {
		if profiles[i].System != profiles[j].System {
			return profiles[i].System
		}
		return strings.ToLower(profiles[i].Title) < strings.ToLower(profiles[j].Title)
	})
}

func systemContent(profiles []Profile) string {
	for _, profile := range profiles {
		if profile.System || profile.ID == systemProfileID {
			return profile.Content
		}
	}
	return ""
}

func normalizeHostsEnding(content string) string {
	content = strings.TrimRight(strings.ReplaceAll(content, "\r\n", "\n"), "\n\t ")
	if content == "" {
		return ""
	}
	return content + "\n"
}

func oneOf(value string, fallback string, allowed ...string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	for _, item := range allowed {
		if normalized == item {
			return normalized
		}
	}
	return fallback
}

func stringValue(value interface{}, fallback string) string {
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return fallback
	}
	return text
}

func boolValue(value interface{}, fallback bool) bool {
	if parsed, ok := value.(bool); ok {
		return parsed
	}
	return fallback
}

func stableID(value string) string {
	sum := sha1.Sum([]byte(strings.ToLower(strings.TrimSpace(value))))
	return hex.EncodeToString(sum[:])[:12]
}

func strconvUnixNano() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

func defaultConfigPath() string {
	base := os.Getenv("APPDATA")
	if base == "" {
		if dir, err := os.UserConfigDir(); err == nil {
			base = dir
		}
	}
	if base == "" {
		base = "."
	}
	return filepath.Join(base, "Fancun", "hosts_profiles.json")
}

func defaultHostsPath() string {
	if strings.EqualFold(os.Getenv("OS"), "Windows_NT") {
		return filepath.Join(os.Getenv("WINDIR"), "System32", "drivers", "etc", "hosts")
	}
	return "/etc/hosts"
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func findVirtualizedFile(path string, appData string, localAppData string) (string, bool, int64) {
	if path == "" || appData == "" || localAppData == "" {
		return "", false, 0
	}
	relative, ok := pathRelativeTo(path, appData)
	if !ok {
		return "", false, 0
	}
	matches, err := filepath.Glob(filepath.Join(localAppData, "Packages", "*", "LocalCache", "Roaming", relative))
	if err != nil || len(matches) == 0 {
		return "", false, 0
	}
	sort.Slice(matches, func(i, j int) bool {
		left, leftErr := os.Stat(matches[i])
		right, rightErr := os.Stat(matches[j])
		if leftErr != nil || rightErr != nil {
			return matches[i] < matches[j]
		}
		return left.ModTime().After(right.ModTime())
	})
	for _, match := range matches {
		info, statErr := os.Stat(match)
		if statErr == nil && !info.IsDir() {
			return match, true, info.Size()
		}
	}
	return "", false, 0
}

func pathRelativeTo(path string, base string) (string, bool) {
	cleanPath := filepath.Clean(path)
	cleanBase := filepath.Clean(base)
	relative, err := filepath.Rel(cleanBase, cleanPath)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return "", false
	}
	return relative, true
}
