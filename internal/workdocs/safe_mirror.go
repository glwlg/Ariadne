package workdocs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	Paused         bool   `json:"paused"`
	Migrating      bool   `json:"migrating"`
	MirrorRoot     string `json:"mirrorRoot"`
	RestoreZoneDir string `json:"restoreZoneDir"`
	TotalDocs      int    `json:"totalDocs"`
	ProcessedDocs  int    `json:"processedDocs"`
	CurrentFile    string `json:"currentFile,omitempty"`
	CurrentStage   string `json:"currentStage,omitempty"`
	StartedAt      int64  `json:"startedAt,omitempty"`
	SyncedCount    int    `json:"syncedCount"`
	SkippedCount   int    `json:"skippedCount"`
	RestoredCount  int    `json:"restoredCount"`
	LastSyncAt     int64  `json:"lastSyncAt"`
	LastError      string `json:"lastError,omitempty"`
}

func (s *Service) wakeMirrorSyncLocked() {
	if s.mirrorWakeCh != nil {
		close(s.mirrorWakeCh)
		s.mirrorWakeCh = nil
	}
}

// PauseMirrorSync pauses an active Safe Mirror synchronization loop between files.
func (s *Service) PauseMirrorSync() bool {
	s.mirrorMu.Lock()
	if !s.mirrorStatus.Syncing || s.mirrorPaused || s.mirrorCancelReq {
		s.mirrorMu.Unlock()
		return false
	}
	s.mirrorPaused = true
	s.mirrorStatus.Paused = true
	s.mirrorStatus.CurrentStage = "已暂停，点击「继续」恢复同步"
	s.mirrorMu.Unlock()
	s.notifyUIOnly()
	return true
}

// ResumeMirrorSync resumes a paused Safe Mirror synchronization loop.
func (s *Service) ResumeMirrorSync() bool {
	s.mirrorMu.Lock()
	if !s.mirrorStatus.Syncing || !s.mirrorPaused {
		s.mirrorMu.Unlock()
		return false
	}
	s.mirrorPaused = false
	s.mirrorStatus.Paused = false
	s.mirrorStatus.CurrentStage = "正在继续同步…"
	s.wakeMirrorSyncLocked()
	s.mirrorMu.Unlock()
	s.notifyUIOnly()
	return true
}

// CancelMirrorSync requests cancellation of an active Safe Mirror synchronization loop,
// keeping already-synced files intact so future syncs can reuse them.
func (s *Service) CancelMirrorSync() bool {
	s.mirrorMu.Lock()
	if !s.mirrorStatus.Syncing {
		s.mirrorMu.Unlock()
		return false
	}
	s.mirrorCancelReq = true
	s.mirrorPaused = false
	s.mirrorStatus.Paused = false
	s.mirrorStatus.CurrentStage = "正在取消同步…"
	cancelFn := s.mirrorSyncCancel
	s.wakeMirrorSyncLocked()
	s.mirrorMu.Unlock()
	if cancelFn != nil {
		cancelFn()
	}
	s.notifyUIOnly()
	return true
}

func (s *Service) waitIfMirrorPausedOrCanceled() bool {
	for {
		s.mirrorMu.Lock()
		canceled := s.mirrorCancelReq
		paused := s.mirrorPaused
		var wake chan struct{}
		if paused && !canceled {
			if s.mirrorWakeCh == nil {
				s.mirrorWakeCh = make(chan struct{})
			}
			wake = s.mirrorWakeCh
		}
		s.mirrorMu.Unlock()
		if canceled {
			return true
		}
		if !paused {
			return false
		}
		<-wake
	}
}

func validateMirrorRoot(mirrorRoot string, workspaces []Workspace) error {
	absMirror, err := filepath.Abs(mirrorRoot)
	if err != nil {
		return err
	}
	sep := string(filepath.Separator)
	lowMirror := strings.ToLower(absMirror)
	for _, ws := range workspaces {
		wsAbs, err := filepath.Abs(ws.RootPath)
		if err != nil {
			continue
		}
		lowWS := strings.ToLower(wsAbs)
		if lowMirror == lowWS || strings.HasPrefix(lowMirror+sep, lowWS+sep) {
			return errors.New("副本存放位置不能和原工作目录相同或在它里面，请换一个独立的新文件夹（可点「填入推荐位置」）")
		}
		if strings.HasPrefix(lowWS+sep, lowMirror+sep) {
			return errors.New("副本存放位置不能选在包含原工作目录的上级文件夹（如桌面根目录），请单独建一个子文件夹（可点「填入推荐位置」）")
		}
	}
	return nil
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
	workspaces := append([]Workspace(nil), s.workspaces...)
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
	if err := validateMirrorRoot(cfg.MirrorRoot, workspaces); err != nil {
		s.mirrorStatus.LastError = err.Error()
		s.mirrorMu.Unlock()
		s.notifyUIOnly()
		return
	}

	stopCh := make(chan struct{})
	s.mirrorStopCh = stopCh
	s.mirrorRunning = true
	s.mirrorStatus.Running = true
	s.mirrorStatus.LastError = ""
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
	var cancelFn context.CancelFunc
	if s.mirrorStatus.Syncing {
		s.mirrorCancelReq = true
		s.mirrorPaused = false
		s.mirrorStatus.Paused = false
		cancelFn = s.mirrorSyncCancel
		s.wakeMirrorSyncLocked()
	}
	s.mirrorMu.Unlock()
	if cancelFn != nil {
		cancelFn()
	}
}

// MigrateSafeMirrorRoot moves an existing Safe Mirror folder (all redacted copies, manifest,
// skip list, and 00_AI输出还原区) to a new independent directory, supporting both same-drive
// rename and cross-drive recursive copy, then updates config and resumes sync cleanly.
func (s *Service) MigrateSafeMirrorRoot(newRoot string) (int, error) {
	newRoot = strings.TrimSpace(newRoot)
	if newRoot == "" {
		return 0, errors.New("请先选择目标迁移位置")
	}
	newAbs, err := filepath.Abs(newRoot)
	if err != nil {
		return 0, err
	}

	s.mu.RLock()
	cfg := s.safeDeskCfg
	workspaces := append([]Workspace(nil), s.workspaces...)
	s.mu.RUnlock()

	if err := validateMirrorRoot(newAbs, workspaces); err != nil {
		return 0, err
	}
	oldRoot := strings.TrimSpace(cfg.Mirror.MirrorRoot)
	if oldRoot == "" {
		return 0, errors.New("尚未配置原副本文件夹，请直接填写路径并点击「保存并同步」")
	}
	oldAbs, err := filepath.Abs(oldRoot)
	if err != nil {
		return 0, err
	}
	sep := string(filepath.Separator)
	lowOld, lowNew := strings.ToLower(oldAbs), strings.ToLower(newAbs)
	if lowOld == lowNew {
		return 0, errors.New("新位置与当前副本文件夹相同，无需迁移")
	}
	if strings.HasPrefix(lowNew+sep, lowOld+sep) {
		return 0, errors.New("目标位置不能位于当前副本文件夹内部")
	}
	if strings.HasPrefix(lowOld+sep, lowNew+sep) {
		return 0, errors.New("目标位置不能是当前副本文件夹的上级目录")
	}

	// Stop active runtime & cleanly await any in-flight sync pass via channel signal.
	s.stopMirrorRuntime()
	s.mirrorMu.Lock()
	doneCh := s.mirrorSyncDone
	s.mirrorMu.Unlock()
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-time.After(10 * time.Second):
		}
	}

	s.mirrorMu.Lock()
	if s.mirrorStatus.Syncing || s.mirrorStatus.Migrating {
		s.mirrorMu.Unlock()
		return 0, errors.New("当前同步任务尚未结束，请先取消同步后再迁移")
	}
	s.mirrorStatus.Migrating = true
	s.mirrorStatus.LastError = ""
	s.mirrorStatus.CurrentStage = "正在迁移脱敏副本文件夹…"
	s.mirrorMu.Unlock()
	s.notifyUIOnly()
	defer func() {
		s.mirrorMu.Lock()
		s.mirrorStatus.Migrating = false
		s.mirrorStatus.CurrentStage = ""
		s.mirrorMu.Unlock()
		s.notifyUIOnly()
	}()

	if err := os.MkdirAll(newAbs, 0o755); err != nil {
		return 0, fmt.Errorf("创建目标文件夹失败: %w", err)
	}

	movedFiles := 0
	if info, statErr := os.Stat(oldAbs); statErr == nil && info.IsDir() {
		entries, readErr := os.ReadDir(oldAbs)
		if readErr != nil {
			return 0, fmt.Errorf("读取原副本文件夹失败: %w", readErr)
		}
		for _, entry := range entries {
			srcItem := filepath.Join(oldAbs, entry.Name())
			dstItem := filepath.Join(newAbs, entry.Name())
			n, moveErr := movePathCrossDevice(srcItem, dstItem)
			if moveErr != nil {
				return movedFiles, fmt.Errorf("迁移 %s 失败: %w", entry.Name(), moveErr)
			}
			movedFiles += n
		}
		// Remove old directory only if now empty (never delete unrelated files).
		_ = os.Remove(oldAbs)
	}

	cfg.Mirror.MirrorRoot = newAbs
	if err := s.UpdateSafeDeskConfig(cfg); err != nil {
		return movedFiles, err
	}
	return movedFiles, nil
}

func countRegularFiles(path string) int {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	if !info.IsDir() {
		return 1
	}
	n := 0
	_ = filepath.WalkDir(path, func(_ string, d os.DirEntry, walkErr error) error {
		if walkErr == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

func movePathCrossDevice(src, dst string) (int, error) {
	fileCount := countRegularFiles(src)
	if _, err := os.Stat(dst); os.IsNotExist(err) {
		if err := os.Rename(src, dst); err == nil {
			return fileCount, nil
		}
	}
	info, err := os.Stat(src)
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		if err := copyFileForMigrate(src, dst, info.Mode()); err != nil {
			return 0, err
		}
		_ = os.Remove(src)
		return 1, nil
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return 0, err
	}
	moved := 0
	for _, e := range entries {
		n, mErr := movePathCrossDevice(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()))
		if mErr != nil {
			return moved, mErr
		}
		moved += n
	}
	_ = os.Remove(src)
	return moved, nil
}

func copyFileForMigrate(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".fancun_mig.tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(dst)
		if err2 := os.Rename(tmp, dst); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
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
	if err := validateMirrorRoot(mirrorRoot, workspaces); err != nil {
		s.setMirrorError(err.Error())
		return s.SafeMirrorStatus(), err
	}

	var targetWS []Workspace
	for _, ws := range workspaces {
		if cfg.WorkspaceID == "" || ws.ID == cfg.WorkspaceID {
			targetWS = append(targetWS, ws)
		}
	}
	wsMap := make(map[string]Workspace, len(targetWS))
	for _, ws := range targetWS {
		wsMap[ws.ID] = ws
	}

	s.mu.RLock()
	allDocs := make([]Document, 0, len(s.docs))
	for _, d := range s.docs {
		if _, ok := wsMap[d.WorkspaceID]; ok {
			allDocs = append(allDocs, d)
		}
	}
	s.mu.RUnlock()
	sort.Slice(allDocs, func(i, j int) bool { return allDocs[i].RelPath < allDocs[j].RelPath })

	syncCtx, syncCancel := context.WithCancel(context.Background())
	syncDone := make(chan struct{})
	s.mirrorMu.Lock()
	if s.mirrorStatus.Syncing || s.mirrorStatus.Migrating {
		st := s.mirrorStatus
		s.mirrorMu.Unlock()
		syncCancel()
		return st, nil
	}
	s.mirrorPaused = false
	s.mirrorCancelReq = false
	s.mirrorSyncCancel = syncCancel
	s.mirrorSyncDone = syncDone
	s.mirrorStatus.Syncing = true
	s.mirrorStatus.Paused = false
	s.mirrorStatus.LastError = ""
	s.mirrorStatus.TotalDocs = len(allDocs)
	s.mirrorStatus.ProcessedDocs = 0
	s.mirrorStatus.SyncedCount = 0
	s.mirrorStatus.SkippedCount = 0
	s.mirrorStatus.CurrentFile = ""
	s.mirrorStatus.CurrentStage = "正在清点待同步文档…"
	s.mirrorStatus.StartedAt = time.Now().Unix()
	s.mirrorMu.Unlock()
	s.notifyUIOnly()
	defer func() {
		syncCancel()
		s.mirrorMu.Lock()
		s.mirrorStatus.Syncing = false
		s.mirrorStatus.Paused = false
		s.mirrorPaused = false
		s.mirrorCancelReq = false
		s.mirrorSyncCancel = nil
		s.mirrorSyncDone = nil
		s.mirrorStatus.CurrentFile = ""
		s.mirrorStatus.CurrentStage = ""
		s.wakeMirrorSyncLocked()
		s.mirrorMu.Unlock()
		close(syncDone)
		s.notifyUIOnly()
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

	multiWS := len(targetWS) > 1
	syncedCount := 0
	var skippedLines []string
	usedMirrorRel := make(map[string]string, len(allDocs)) // lower(outRelBase) -> docID

	disambiguateMirrorRel := func(candidate, docID string) string {
		key := strings.ToLower(filepath.ToSlash(candidate))
		if owner, taken := usedMirrorRel[key]; !taken || owner == docID {
			usedMirrorRel[key] = docID
			return candidate
		}
		dir := filepath.Dir(filepath.FromSlash(candidate))
		base := filepath.Base(filepath.FromSlash(candidate))
		extPart := filepath.Ext(base)
		stem := strings.TrimSuffix(base, extPart)
		if strings.HasSuffix(strings.ToLower(base), ".redacted.md") {
			extPart = ".redacted.md"
			stem = base[:len(base)-len(extPart)]
		}
		hashSuffix := shortHex(docID)[:6]
		for attempt := 0; ; attempt++ {
			suf := "_" + hashSuffix
			if attempt > 0 {
				suf = fmt.Sprintf("_%s_%d", hashSuffix, attempt+1)
			}
			var next string
			if dir == "." || dir == "" {
				next = stem + suf + extPart
			} else {
				next = filepath.ToSlash(filepath.Join(dir, stem+suf+extPart))
			}
			nk := strings.ToLower(next)
			if owner, taken := usedMirrorRel[nk]; !taken || owner == docID {
				usedMirrorRel[nk] = docID
				return next
			}
		}
	}

	lastNotify := time.Now()
	publishProgress := func(processed int, curFile, curStage string, force bool) {
		s.mirrorMu.Lock()
		s.mirrorStatus.ProcessedDocs = processed
		s.mirrorStatus.SyncedCount = syncedCount
		s.mirrorStatus.SkippedCount = len(skippedLines)
		if curFile != "" {
			s.mirrorStatus.CurrentFile = curFile
		}
		if curStage != "" {
			s.mirrorStatus.CurrentStage = curStage
		}
		s.mirrorMu.Unlock()
		if force || time.Since(lastNotify) >= 120*time.Millisecond {
			lastNotify = time.Now()
			s.notifyUIOnly()
		}
	}

	canceled := false
	for idx, doc := range allDocs {
		if s.waitIfMirrorPausedOrCanceled() {
			canceled = true
			break
		}
		ws, ok := wsMap[doc.WorkspaceID]
		if !ok {
			continue
		}
		displayFile := s.RedactFilename(filepath.Base(doc.RelPath))
		if s.isPathExcluded(doc.WorkspaceID, doc.DirRel) {
			publishProgress(idx+1, displayFile, "已跳过排除目录", false)
			continue
		}
		if s.ResolveDirAccess(doc.WorkspaceID, doc.DirRel) == AccessDeny {
			skippedLines = append(skippedLines, fmt.Sprintf("[拒绝目录] %s — 目录策略为禁止访问", s.redactMirrorRelPath(doc.RelPath)))
			publishProgress(idx+1, displayFile, "已跳过禁止目录", false)
			continue
		}
		if doc.CloudOnly || isCloudOnlyFile(doc.FullPath, nil) {
			skippedLines = append(skippedLines, fmt.Sprintf("[云端占位] %s — 未同步到本地，已跳过", s.redactMirrorRelPath(doc.RelPath)))
			publishProgress(idx+1, displayFile, "已跳过纯云端占位文件", false)
			continue
		}
		srcInfo, _ := os.Stat(doc.FullPath)
		if srcInfo != nil && isCloudOnlyFile(doc.FullPath, srcInfo) {
			skippedLines = append(skippedLines, fmt.Sprintf("[云端占位] %s — 未同步到本地，已跳过", s.redactMirrorRelPath(doc.RelPath)))
			publishProgress(idx+1, displayFile, "已跳过纯云端占位文件", false)
			continue
		}

		ext := strings.ToLower(doc.Ext)
		if isImageExtension(ext) && !cfg.IncludeImagesOCR {
			skippedLines = append(skippedLines, fmt.Sprintf("[图片跳过] %s — 未开启图片自动打码，为防原图外泄已跳过", s.redactMirrorRelPath(doc.RelPath)))
			publishProgress(idx+1, displayFile, "已跳过图片文件", false)
			continue
		}
		if !isMirrorSupportedExt(ext, cfg.IncludeImagesOCR) {
			skippedLines = append(skippedLines, fmt.Sprintf("[非文本跳过] %s — 类型 %s 不支持安全脱敏，已跳过", s.redactMirrorRelPath(doc.RelPath), ext))
			publishProgress(idx+1, displayFile, "已跳过不支持类型", false)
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
		// Image-containing PDFs output visual redacted .pdf; pure-text PDFs output .redacted.md;
		// OCR-redacted images output .png. Disambiguate colliding redacted filenames deterministically.
		outRel := relRedacted
		if isImageExtension(ext) {
			outRel = strings.TrimSuffix(outRel, filepath.Ext(outRel)) + ".png"
		}
		outRel = disambiguateMirrorRel(outRel, doc.ID)
		dstPath := filepath.Join(mirrorRoot, filepath.FromSlash(outRel))

		// Incremental hit check: reuse existing mirrored file when source & redaction version match.
		if prev, exists := prevManifest.Files[doc.ID]; exists &&
			prev.SrcPath == doc.FullPath &&
			prev.Size == doc.Size &&
			prev.ModTime == doc.ModTime &&
			prev.RedVer == redVer {
			relMatches := prev.MirrorRel == outRel
			if !relMatches && ext == ".pdf" {
				baseNoExt := strings.TrimSuffix(outRel, filepath.Ext(outRel))
				relMatches = prev.MirrorRel == baseNoExt+".pdf" || prev.MirrorRel == baseNoExt+".redacted.md"
			}
			if relMatches {
				prevDst := filepath.Join(mirrorRoot, filepath.FromSlash(prev.MirrorRel))
				if st, err := os.Stat(prevDst); err == nil && st.Size() > 0 {
					usedMirrorRel[strings.ToLower(filepath.ToSlash(prev.MirrorRel))] = doc.ID
					nextManifest.Files[doc.ID] = prev
					syncedCount++
					publishProgress(idx+1, displayFile, "未变更，复用已有副本", false)
					continue
				}
			}
		}

		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			skippedLines = append(skippedLines, fmt.Sprintf("[目录异常] %s — %v", relRedacted, err))
			publishProgress(idx+1, displayFile, "目录创建失败已跳过", false)
			continue
		}
		publishProgress(idx, displayFile, "正在脱敏并生成副本…", false)
		rep, err := s.RedactFileToPathWithContext(syncCtx, doc.FullPath, filepath.Dir(dstPath), dstPath, "mirror", func(ev RedactProgress) {
			if ev.Stage != "" {
				publishProgress(idx, displayFile, ev.Stage, false)
			}
		})
		if errors.Is(err, context.Canceled) || syncCtx.Err() != nil {
			canceled = true
			break
		}
		if err != nil {
			skippedLines = append(skippedLines, fmt.Sprintf("[安全拦截] %s — %v", relRedacted, err))
			publishProgress(idx+1, displayFile, "已按安全策略跳过", false)
			continue
		}
		actualRel := outRel
		if rep.OutputPath != "" {
			if rel, relErr := filepath.Rel(mirrorRoot, rep.OutputPath); relErr == nil && !strings.HasPrefix(rel, "..") {
				actualRel = filepath.ToSlash(rel)
			}
		}
		usedMirrorRel[strings.ToLower(actualRel)] = doc.ID
		nextManifest.Files[doc.ID] = mirrorManifestEntry{
			SrcPath:   doc.FullPath,
			Size:      doc.Size,
			ModTime:   doc.ModTime,
			RedVer:    redVer,
			MirrorRel: actualRel,
			Converted: rep.ConvertedExt,
		}
		syncedCount++
		publishProgress(idx+1, displayFile, "已完成脱敏副本", false)
	}
	if canceled {
		// Merge untouched previous entries with newly finished entries so resuming later
		// reuses everything already generated without deleting unvisited mirrored files.
		for id, prevEntry := range prevManifest.Files {
			if _, exists := nextManifest.Files[id]; !exists {
				nextManifest.Files[id] = prevEntry
			}
		}
		saveMirrorManifest(manifestPath, nextManifest)
		s.mirrorMu.Lock()
		s.mirrorStatus.SyncedCount = syncedCount
		s.mirrorStatus.SkippedCount = len(skippedLines)
		s.mirrorStatus.LastError = ""
		st := s.mirrorStatus
		s.mirrorMu.Unlock()
		return st, nil
	}
	publishProgress(len(allDocs), "", "正在清理过期文件并更新清单…", true)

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
	pruneEmptyMirrorSubdirs(mirrorRoot, filepath.Join(mirrorRoot, RestoreInboxDirName))

	sort.Strings(skippedLines)
	skipPath := filepath.Join(mirrorRoot, MirrorSkipListFile)
	var skipBuf strings.Builder
	skipBuf.WriteString(fmt.Sprintf("# 方寸安全工作台 · 安全镜像跳过清单（更新于 %s）\r\n", time.Now().Format("2006-01-02 15:04:05")))
	skipBuf.WriteString("# 以下文件因安全保护策略（禁止目录 / 扫描件 / 加密 / 未打码图片 / 非文本）未同步到脱敏副本目录：\r\n\r\n")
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
		if !isFileWriteQuiescent(srcPath) {
			continue
		}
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
		s.notifyUIOnly()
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

func isFileWriteQuiescent(path string) bool {
	st1, err := os.Stat(path)
	if err != nil || st1.IsDir() || st1.Size() == 0 {
		return false
	}
	// If modified very recently, wait briefly and confirm size + mtime stopped changing
	// so partially copied drops in 00_AI输出还原区/ are never read mid-write.
	if time.Since(st1.ModTime()) < 1500*time.Millisecond {
		time.Sleep(80 * time.Millisecond)
		st2, err := os.Stat(path)
		if err != nil || st2.Size() != st1.Size() || !st2.ModTime().Equal(st1.ModTime()) {
			return false
		}
	}
	return true
}

func pruneEmptyMirrorSubdirs(mirrorRoot, preserveDir string) {
	absRoot, err := filepath.Abs(mirrorRoot)
	if err != nil {
		return
	}
	absPreserve, _ := filepath.Abs(preserveDir)
	var dirs []string
	_ = filepath.WalkDir(absRoot, func(p string, d os.DirEntry, wErr error) error {
		if wErr != nil || !d.IsDir() || p == absRoot {
			return nil
		}
		if absPreserve != "" && (strings.EqualFold(p, absPreserve) || strings.HasPrefix(strings.ToLower(p), strings.ToLower(absPreserve)+string(filepath.Separator))) {
			return filepath.SkipDir
		}
		dirs = append(dirs, p)
		return nil
	})
	// Remove deepest directories first.
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err == nil && len(entries) == 0 {
			_ = os.Remove(dir)
		}
	}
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
	s.notifyUIOnly()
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
