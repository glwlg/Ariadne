package workdocs

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	RestoreInboxDirName   = "00_AI输出还原区"
	RestoredOutputSubdir  = "_已还原"
	MirrorSkipListFile    = "_跳过清单.txt"
	mirrorManifestFile    = ".fancun_mirror_manifest.json"
	restoreReadmeFilename = "_使用说明.txt"
)

// SafeMirrorStatus reports live status for the zero-driver user-space Safe Mirror & Restore Zone.
type SafeMirrorStatus struct {
	Enabled        bool   `json:"enabled"`
	Running        bool   `json:"running"`
	Syncing        bool   `json:"syncing"`
	MirrorRoot     string `json:"mirrorRoot"`
	RestoreZoneDir string `json:"restoreZoneDir"`
	SyncedCount    int    `json:"syncedCount"`
	SkippedCount   int    `json:"skippedCount"`
	RestoredCount  int    `json:"restoredCount"`
	LastSyncAt     int64  `json:"lastSyncAt"`
	LastError      string `json:"lastError,omitempty"`
}

// FileRestoreReport describes a single rehydrated output file produced from AI redacted output.
type FileRestoreReport struct {
	SourcePath     string `json:"sourcePath"`
	OutputPath     string `json:"outputPath"`
	OutputName     string `json:"outputName"`
	RestoredTokens int    `json:"restoredTokens"`
	BlockedSecrets int    `json:"blockedSecrets"`
}

type mirrorManifestEntry struct {
	SrcPath    string `json:"srcPath"`
	Size       int64  `json:"size"`
	ModTime    int64  `json:"modTime"`
	RedVer     string `json:"redVer"`
	MirrorRel  string `json:"mirrorRel"`
	Converted  string `json:"converted,omitempty"`
}

type mirrorManifest struct {
	Version int                            `json:"version"`
	Files   map[string]mirrorManifestEntry `json:"files"`
}

// SetOnMirrorNotify registers an optional user notification callback for mirror/restore events.
func (s *Service) SetOnMirrorNotify(fn func(title, body string)) {
	s.mu.Lock()
	s.onMirrorNotify = fn
	s.mu.Unlock()
}

// SafeMirrorStatus returns a snapshot of the current Safe Mirror & Restore Zone state.
func (s *Service) SafeMirrorStatus() SafeMirrorStatus {
	s.mu.RLock()
	cfg := s.safeDeskCfg.Mirror
	s.mu.RUnlock()

	s.mirrorMu.Lock()
	st := s.mirrorStatus
	st.Enabled = cfg.Enabled
	st.MirrorRoot = cfg.MirrorRoot
	if cfg.MirrorRoot != "" {
		st.RestoreZoneDir = filepath.Join(cfg.MirrorRoot, RestoreInboxDirName)
	}
	s.mirrorMu.Unlock()
	return st
}

func (s *Service) syncMirrorRuntimeState() {
	s.mu.RLock()
	cfg := s.safeDeskCfg.Mirror
	closed := s.closed
	s.mu.RUnlock()

	s.mirrorMu.Lock()
	if s.mirrorStopCh != nil {
		close(s.mirrorStopCh)
		s.mirrorStopCh = nil
	}
	s.mirrorRunning = false
	s.mirrorStatus.Running = false
	if closed || !cfg.Enabled || strings.TrimSpace(cfg.MirrorRoot) == "" {
		s.mirrorMu.Unlock()
		return
	}

	stopCh := make(chan struct{})
	s.mirrorStopCh = stopCh
	s.mirrorRunning = true
	s.mirrorStatus.Running = true
	s.mirrorStatus.MirrorRoot = cfg.MirrorRoot
	s.mirrorStatus.RestoreZoneDir = filepath.Join(cfg.MirrorRoot, RestoreInboxDirName)
	s.mirrorMu.Unlock()

	_ = s.ensureRestoreZoneScaffold(cfg.MirrorRoot)

	// Kick off initial incremental sync + lightweight restore-inbox poll (2s) & mirror reconciliation (30s).
	go func() {
		_, _ = s.SyncSafeMirrorOnce()
		if s.SafeDeskConfig().Mirror.AutoRestoreInbox {
			_, _ = s.ProcessRestoreInboxOnce()
		}
		restoreTicker := time.NewTicker(2 * time.Second)
		syncTicker := time.NewTicker(30 * time.Second)
		defer restoreTicker.Stop()
		defer syncTicker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-restoreTicker.C:
				if s.SafeDeskConfig().Mirror.AutoRestoreInbox {
					_, _ = s.ProcessRestoreInboxOnce()
				}
			case <-syncTicker.C:
				_, _ = s.SyncSafeMirrorOnce()
			}
		}
	}()
}

func (s *Service) stopMirrorRuntime() {
	s.mirrorMu.Lock()
	if s.mirrorStopCh != nil {
		close(s.mirrorStopCh)
		s.mirrorStopCh = nil
	}
	s.mirrorRunning = false
	s.mirrorStatus.Running = false
	s.mirrorMu.Unlock()
}

func (s *Service) ensureRestoreZoneScaffold(mirrorRoot string) error {
	restoreDir := filepath.Join(mirrorRoot, RestoreInboxDirName)
	outDir := filepath.Join(restoreDir, RestoredOutputSubdir)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	readmePath := filepath.Join(restoreDir, restoreReadmeFilename)
	if _, err := os.Stat(readmePath); os.IsNotExist(err) {
		readme := strings.Join([]string{
			"方寸安全工作台 · 00_AI输出还原区 使用说明",
			"================================================",
			"",
			"1. 将 AI 生成或修改后的脱敏文件（.docx / .xlsx / .pptx / .xmind / .md / .txt 等）直接拖入本目录。",
			"2. 方寸安全工作台会自动把脱敏代号（如 ⟪集团总部⟫ / ⟪ORG_001⟫）无损还原为真实名称。",
			"3. 正式交付版会自动输出到本目录下的「_已还原」子目录，绝不覆盖你的原始底稿。",
			"4. 高危密钥令牌（⟪SECRET_*⟫）出于安全底线永远不会自动还原。",
		}, "\r\n")
		_ = os.WriteFile(readmePath, []byte(readme), 0o644)
	}
	return nil
}

// SyncSafeMirrorOnce performs one incremental Fail-Closed synchronization pass from
// configured workspace(s) into the physical Safe Mirror root directory.
func (s *Service) SyncSafeMirrorOnce() (SafeMirrorStatus, error) {
	s.mu.RLock()
	cfg := s.safeDeskCfg.Mirror
	workspaces := append([]Workspace(nil), s.workspaces...)
	s.mu.RUnlock()

	if strings.TrimSpace(cfg.MirrorRoot) == "" {
		return s.SafeMirrorStatus(), errors.New("请先设置安全镜像目录路径")
	}
	mirrorRoot, err := filepath.Abs(cfg.MirrorRoot)
	if err != nil {
		return s.SafeMirrorStatus(), err
	}
	// Safety check: mirror root must never be inside or equal to any source workspace root.
	for _, ws := range workspaces {
		wsAbs, err := filepath.Abs(ws.RootPath)
		if err != nil {
			continue
		}
		if strings.EqualFold(mirrorRoot, wsAbs) || strings.HasPrefix(strings.ToLower(mirrorRoot)+string(filepath.Separator), strings.ToLower(wsAbs)+string(filepath.Separator)) {
			err := errors.New("安全镜像目录不能位于源工作区内部（请选独立目录）")
			s.setMirrorError(err.Error())
			return s.SafeMirrorStatus(), err
		}
	}

	s.mirrorMu.Lock()
	if s.mirrorStatus.Syncing {
		st := s.mirrorStatus
		s.mirrorMu.Unlock()
		return st, nil
	}
	s.mirrorStatus.Syncing = true
	s.mirrorStatus.LastError = ""
	s.mirrorMu.Unlock()
	defer func() {
		s.mirrorMu.Lock()
		s.mirrorStatus.Syncing = false
		s.mirrorMu.Unlock()
		s.notifyChange()
	}()

	if err := os.MkdirAll(mirrorRoot, 0o755); err != nil {
		s.setMirrorError(err.Error())
		return s.SafeMirrorStatus(), err
	}
	if err := s.ensureRestoreZoneScaffold(mirrorRoot); err != nil {
		s.setMirrorError(err.Error())
		return s.SafeMirrorStatus(), err
	}

	manifestPath := filepath.Join(mirrorRoot, mirrorManifestFile)
	prevManifest := loadMirrorManifest(manifestPath)
	nextManifest := mirrorManifest{Version: 1, Files: make(map[string]mirrorManifestEntry)}
	redVer := s.RedactionVersion()

	var targetWS []Workspace
	for _, ws := range workspaces {
		if cfg.WorkspaceID == "" || ws.ID == cfg.WorkspaceID {
			targetWS = append(targetWS, ws)
		}
	}

	multiWS := len(targetWS) > 1
	syncedCount := 0
	var skippedLines []string

	s.mu.RLock()
	allDocs := make([]Document, 0, len(s.docs))
	for _, d := range s.docs {
		allDocs = append(allDocs, d)
	}
	s.mu.RUnlock()

	wsMap := make(map[string]Workspace, len(targetWS))
	for _, ws := range targetWS {
		wsMap[ws.ID] = ws
	}

	for _, doc := range allDocs {
		ws, ok := wsMap[doc.WorkspaceID]
		if !ok {
			continue
		}
		if s.isPathExcluded(doc.WorkspaceID, doc.DirRel) {
			continue
		}
		if s.ResolveDirAccess(doc.WorkspaceID, doc.DirRel) == AccessDeny {
			skippedLines = append(skippedLines, fmt.Sprintf("[拒绝目录] %s — 目录策略为禁止访问", s.redactMirrorRelPath(doc.RelPath)))
			continue
		}
		srcInfo, _ := os.Stat(doc.FullPath)
		if doc.CloudOnly || (srcInfo != nil && isCloudOnlyFile(doc.FullPath, srcInfo)) {
			skippedLines = append(skippedLines, fmt.Sprintf("[云端占位] %s — 未同步到本地，已跳过", s.redactMirrorRelPath(doc.RelPath)))
			continue
		}

		ext := strings.ToLower(doc.Ext)
		if isImageExtension(ext) && !cfg.IncludeImagesOCR {
			skippedLines = append(skippedLines, fmt.Sprintf("[图片跳过] %s — 未开启图片 OCR 自动打码，已按 Fail-Closed 跳过", s.redactMirrorRelPath(doc.RelPath)))
			continue
		}
		if !isMirrorSupportedExt(ext, cfg.IncludeImagesOCR) {
			skippedLines = append(skippedLines, fmt.Sprintf("[非文本跳过] %s — 类型 %s 不支持安全脱敏，已跳过", s.redactMirrorRelPath(doc.RelPath), ext))
			continue
		}

		relRedacted := s.redactMirrorRelPath(doc.RelPath)
		if multiWS {
			wsSafeName := sanitizeFilenameSegment(s.RedactText(ws.Name).RedactedText)
			if wsSafeName == "" {
				wsSafeName = "workspace_" + ws.ID
			}
			relRedacted = filepath.ToSlash(filepath.Join(wsSafeName, relRedacted))
		}
		// PDF converts to .redacted.md; OCR-redacted image converts to .png
		outRel := relRedacted
		if ext == ".pdf" {
			outRel = strings.TrimSuffix(outRel, filepath.Ext(outRel)) + ".redacted.md"
		} else if isImageExtension(ext) {
			outRel = strings.TrimSuffix(outRel, filepath.Ext(outRel)) + ".png"
		}
		dstPath := filepath.Join(mirrorRoot, filepath.FromSlash(outRel))

		// Incremental hit check: reuse existing mirrored file when source & redaction version match.
		if prev, exists := prevManifest.Files[doc.ID]; exists &&
			prev.SrcPath == doc.FullPath &&
			prev.Size == doc.Size &&
			prev.ModTime == doc.ModTime &&
			prev.RedVer == redVer &&
			prev.MirrorRel == outRel {
			if st, err := os.Stat(dstPath); err == nil && st.Size() > 0 {
				nextManifest.Files[doc.ID] = prev
				syncedCount++
				continue
			}
		}

		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			skippedLines = append(skippedLines, fmt.Sprintf("[目录异常] %s — %v", relRedacted, err))
			continue
		}
		rep, err := s.RedactFileToPath(doc.FullPath, filepath.Dir(dstPath), dstPath, "mirror")
		if err != nil {
			skippedLines = append(skippedLines, fmt.Sprintf("[安全拦截] %s — %v", relRedacted, err))
			continue
		}
		nextManifest.Files[doc.ID] = mirrorManifestEntry{
			SrcPath:   doc.FullPath,
			Size:      doc.Size,
			ModTime:   doc.ModTime,
			RedVer:    redVer,
			MirrorRel: outRel,
			Converted: rep.ConvertedExt,
		}
		syncedCount++
	}

	// Prune stale mirrored files whose source was removed, denied, or renamed.
	activeRel := make(map[string]struct{}, len(nextManifest.Files))
	for _, entry := range nextManifest.Files {
		activeRel[filepath.Clean(entry.MirrorRel)] = struct{}{}
	}
	for _, old := range prevManifest.Files {
		if _, kept := activeRel[filepath.Clean(old.MirrorRel)]; !kept && old.MirrorRel != "" {
			_ = os.Remove(filepath.Join(mirrorRoot, filepath.FromSlash(old.MirrorRel)))
		}
	}

	sort.Strings(skippedLines)
	skipPath := filepath.Join(mirrorRoot, MirrorSkipListFile)
	var skipBuf strings.Builder
	skipBuf.WriteString(fmt.Sprintf("# 方寸安全工作台 · 安全镜像跳过清单（更新于 %s）\r\n", time.Now().Format("2006-01-02 15:04:05")))
	skipBuf.WriteString("# 以下文件因 Fail-Closed 安全策略（拒绝目录 / 扫描件 / 加密 / 未打码图片 / 非文本）未同步进安全视图：\r\n\r\n")
	if len(skippedLines) == 0 {
		skipBuf.WriteString("（无跳过项，全部白名单文档已完成安全脱敏与二次回扫）\r\n")
	} else {
		for _, line := range skippedLines {
			skipBuf.WriteString(line + "\r\n")
		}
	}
	_ = writeFileAtomic(skipPath, []byte(skipBuf.String()))
	saveMirrorManifest(manifestPath, nextManifest)

	s.mirrorMu.Lock()
	s.mirrorStatus.SyncedCount = syncedCount
	s.mirrorStatus.SkippedCount = len(skippedLines)
	s.mirrorStatus.LastSyncAt = time.Now().Unix()
	s.mirrorStatus.LastError = ""
	st := s.mirrorStatus
	s.mirrorMu.Unlock()
	return st, nil
}

func (s *Service) redactMirrorRelPath(relPath string) string {
	clean := normalizeRelPath(relPath)
	if clean == "" {
		return clean
	}
	parts := strings.Split(clean, "/")
	out := make([]string, len(parts))
	for i, part := range parts {
		if i == len(parts)-1 {
			out[i] = s.RedactFilename(part)
		} else {
			seg := sanitizeFilenameSegment(s.redactor.redactText(part, false, true).RedactedText)
			if seg == "" {
				seg = "dir"
			}
			out[i] = seg
		}
	}
	return strings.Join(out, "/")
}

func isMirrorSupportedExt(ext string, includeImagesOCR bool) bool {
	switch strings.ToLower(ext) {
	case ".docx", ".xlsx", ".xlsm", ".pptx", ".xmind", ".pdf":
		return true
	}
	if isUTF8TextExtension(ext) {
		return true
	}
	if includeImagesOCR && isImageExtension(ext) {
		return true
	}
	return false
}

// ProcessRestoreInboxOnce scans `00_AI输出还原区/` for dropped AI-modified redacted files
// and writes restored deliverable copies into `00_AI输出还原区/_已还原/` without touching originals.
func (s *Service) ProcessRestoreInboxOnce() ([]FileRestoreReport, error) {
	s.mu.RLock()
	cfg := s.safeDeskCfg.Mirror
	notify := s.onMirrorNotify
	s.mu.RUnlock()

	if strings.TrimSpace(cfg.MirrorRoot) == "" {
		return nil, nil
	}
	restoreDir := filepath.Join(cfg.MirrorRoot, RestoreInboxDirName)
	outDir := filepath.Join(restoreDir, RestoredOutputSubdir)
	if _, err := os.Stat(restoreDir); err != nil {
		return nil, nil
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(restoreDir)
	if err != nil {
		return nil, err
	}
	var reports []FileRestoreReport
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == restoreReadmeFilename || strings.HasPrefix(name, "~$") || strings.HasPrefix(name, ".") ||
			strings.HasSuffix(strings.ToLower(name), ".tmp") || strings.HasSuffix(strings.ToLower(name), ".part") ||
			strings.HasSuffix(strings.ToLower(name), ".crdownload") {
			continue
		}
		srcPath := filepath.Join(restoreDir, name)
		rep, err := s.RestoreFileToDir(srcPath, outDir, "restore_zone")
		if err != nil {
			continue
		}
		reports = append(reports, rep)
		// Move processed redacted input into an archive subdir or keep? Keep input untouched unless already matched by stamp.
		// To avoid re-processing the same unmodified drop forever, move consumed input into `_已处理原稿`?
		// Better: move consumed redacted copy into `_已处理输入` so inbox stays clean & zero loop!
		doneInDir := filepath.Join(restoreDir, "_已处理输入")
		if os.MkdirAll(doneInDir, 0o755) == nil {
			_ = os.Rename(srcPath, uniqueMirrorDestPath(doneInDir, name))
		}
	}
	if len(reports) > 0 {
		s.mirrorMu.Lock()
		s.mirrorStatus.RestoredCount += len(reports)
		s.mirrorMu.Unlock()
		s.notifyChange()
		if notify != nil {
			notify("AI 输出还原完成", fmt.Sprintf("已自动还原 %d 份文件至 %s\\%s", len(reports), RestoreInboxDirName, RestoredOutputSubdir))
		}
	}
	return reports, nil
}

// RestoreFileToDir restores reversible tokens (both coded ⟪ORG_001⟫ and semantic ⟪集团总部⟫)
// in any supported Office/XMind/text file into outDir without overwriting source files.
func (s *Service) RestoreFileToDir(srcPath, outDir, channel string) (FileRestoreReport, error) {
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return FileRestoreReport{}, err
	}
	restored, restoredCount, blockedSecrets, err := s.RehydrateBinaryPayload(srcPath, raw)
	if err != nil {
		s.recordCompliance(channel, "blocked", filepath.Base(srcPath), 0, nil, 0, "blocked", err.Error())
		return FileRestoreReport{}, err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return FileRestoreReport{}, err
	}

	origName := filepath.Base(srcPath)
	ext := filepath.Ext(origName)
	stem := strings.TrimSuffix(origName, ext)
	stem = strings.TrimSuffix(stem, ".redacted")
	restoredNameRes := s.RehydrateText(stem)
	outStem := sanitizeFilenameSegment(restoredNameRes.RestoredText)
	if outStem == "" {
		outStem = "restored"
	}
	if restoredNameRes.RestoredCount == 0 && !strings.HasSuffix(outStem, "_已还原") {
		outStem += "_已还原"
	}
	dstPath := uniqueMirrorDestPath(outDir, outStem+ext)
	if err := writeFileAtomic(dstPath, restored); err != nil {
		return FileRestoreReport{}, err
	}

	totalRestored := restoredCount + restoredNameRes.RestoredCount
	reason := fmt.Sprintf("还原令牌 %d 处", totalRestored)
	if blockedSecrets > 0 {
		reason += fmt.Sprintf("（已阻断 %d 处高危密钥）", blockedSecrets)
	}
	s.recordCompliance(channel, "restore_file", s.RedactFilename(filepath.Base(dstPath)), totalRestored, nil, 0, "passed", reason)
	return FileRestoreReport{
		SourcePath:     srcPath,
		OutputPath:     dstPath,
		OutputName:     filepath.Base(dstPath),
		RestoredTokens: totalRestored,
		BlockedSecrets: blockedSecrets,
	}, nil
}

func uniqueMirrorDestPath(dir, name string) string {
	cand := filepath.Join(dir, name)
	if _, err := os.Stat(cand); os.IsNotExist(err) {
		return cand
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		next := filepath.Join(dir, fmt.Sprintf("%s_%d%s", stem, i, ext))
		if _, err := os.Stat(next); os.IsNotExist(err) {
			return next
		}
	}
}

func (s *Service) setMirrorError(msg string) {
	s.mirrorMu.Lock()
	s.mirrorStatus.LastError = msg
	s.mirrorMu.Unlock()
	s.notifyChange()
}

func loadMirrorManifest(path string) mirrorManifest {
	m := mirrorManifest{Version: 1, Files: make(map[string]mirrorManifestEntry)}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return m
	}
	_ = json.Unmarshal(raw, &m)
	if m.Files == nil {
		m.Files = make(map[string]mirrorManifestEntry)
	}
	return m
}

func saveMirrorManifest(path string, m mirrorManifest) {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return
	}
	_ = writeFileAtomic(path, raw)
}
