package workdocs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"fancun/internal/appdb"
	"fancun/internal/diskradar"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func sanitizeSingleSegmentName(name string) (string, error) {
	clean := strings.TrimSpace(name)
	if clean == "" || clean == "." || clean == ".." {
		return "", errors.New("名称不能为空")
	}
	if strings.ContainsAny(clean, `/\:*?"<>|`) {
		return "", errors.New(`名称不能包含 / \ : * ? " < > | 等非法字符`)
	}
	return clean, nil
}

func (s *Service) lookupWorkspace(workspaceID string) (Workspace, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ws := range s.workspaces {
		if ws.ID == workspaceID {
			return ws, true
		}
	}
	return Workspace{}, false
}

// CreateFolder creates a new subfolder inside a mounted workspace.
func (s *Service) CreateFolder(workspaceID, parentDirRel, folderName string) (string, error) {
	ws, ok := s.lookupWorkspace(workspaceID)
	if !ok {
		return "", errors.New("未找到目标工作区")
	}
	cleanName, err := sanitizeSingleSegmentName(folderName)
	if err != nil {
		return "", err
	}
	parentRel := normalizeRelPath(parentDirRel)
	rel := cleanName
	if parentRel != "" {
		rel = parentRel + "/" + cleanName
	}
	target := filepath.Join(ws.RootPath, filepath.FromSlash(rel))
	if !isPathInsideRoot(target, ws.RootPath) {
		return "", errors.New("拒绝创建越界目录")
	}
	if _, err := os.Stat(target); err == nil {
		return "", errors.New("同名文件夹已存在")
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return "", fmt.Errorf("创建文件夹失败: %w", err)
	}
	s.mu.Lock()
	if s.createdDirs == nil {
		s.createdDirs = make(map[string]map[string]struct{})
	}
	if s.createdDirs[workspaceID] == nil {
		s.createdDirs[workspaceID] = make(map[string]struct{})
	}
	s.createdDirs[workspaceID][rel] = struct{}{}
	s.mu.Unlock()
	s.notifyChange()
	return rel, nil
}

// CreateTextDocument creates a new UTF-8 text/Markdown file inside a workspace folder.
func (s *Service) CreateTextDocument(workspaceID, dirRel, fileName, initialContent string) (Document, error) {
	ws, ok := s.lookupWorkspace(workspaceID)
	if !ok {
		return Document{}, errors.New("未找到目标工作区")
	}
	cleanName, err := sanitizeSingleSegmentName(fileName)
	if err != nil {
		return Document{}, err
	}
	if filepath.Ext(cleanName) == "" {
		cleanName += ".md"
	}
	if !isSafeOverwriteExtension(cleanName) {
		return Document{}, errors.New("禁止创建可执行脚本或系统文件类型")
	}
	if !IsSupportedWorkDoc(cleanName) {
		return Document{}, errors.New("仅支持创建常见文本/Markdown 文档（如 .md / .txt / .json）")
	}
	parentRel := normalizeRelPath(dirRel)
	rel := cleanName
	if parentRel != "" {
		rel = parentRel + "/" + cleanName
	}
	target := filepath.Join(ws.RootPath, filepath.FromSlash(rel))
	if !isPathInsideRoot(target, ws.RootPath) {
		return Document{}, errors.New("拒绝越界写入")
	}
	if _, err := os.Stat(target); err == nil {
		return Document{}, errors.New("同名文件已存在")
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return Document{}, err
	}
	if initialContent == "" && strings.EqualFold(filepath.Ext(cleanName), ".md") {
		stem := strings.TrimSuffix(cleanName, filepath.Ext(cleanName))
		initialContent = "# " + stem + "\n\n"
	}
	if err := os.WriteFile(target, []byte(initialContent), 0o644); err != nil {
		return Document{}, fmt.Errorf("创建文档失败: %w", err)
	}
	return s.reindexSingleDoc(ws, target)
}

// RenameDocument renames a document on disk within its current folder while preserving
// local user metadata (tags, note, star, OCR text, MCP stats).
func (s *Service) RenameDocument(docID, newName string) (Document, error) {
	doc, ok := s.GetDocument(docID)
	if !ok {
		return Document{}, errors.New("文档不存在")
	}
	if doc.CloudOnly {
		return Document{}, errors.New("纯云端占位文件请先同步到本地后再重命名")
	}
	ws, ok := s.lookupWorkspace(doc.WorkspaceID)
	if !ok {
		return Document{}, errors.New("未找到所属工作区")
	}
	cleanName, err := sanitizeSingleSegmentName(newName)
	if err != nil {
		return Document{}, err
	}
	// Preserve original extension if user omitted it.
	if filepath.Ext(cleanName) == "" && doc.Ext != "" {
		cleanName += doc.Ext
	}
	if strings.EqualFold(cleanName, doc.Name) && cleanName == doc.Name {
		return doc, nil
	}
	if !isSafeOverwriteExtension(cleanName) {
		return Document{}, errors.New("禁止重命名为可执行文件类型")
	}

	newRel := cleanName
	if doc.DirRel != "" {
		newRel = doc.DirRel + "/" + cleanName
	}
	newFull := filepath.Join(ws.RootPath, filepath.FromSlash(newRel))
	if !isPathInsideRoot(newFull, ws.RootPath) {
		return Document{}, errors.New("拒绝越界重命名")
	}
	if !strings.EqualFold(newFull, doc.FullPath) {
		if _, err := os.Stat(newFull); err == nil {
			return Document{}, errors.New("目标文件名已存在")
		}
	}
	if err := os.Rename(doc.FullPath, newFull); err != nil {
		return Document{}, fmt.Errorf("重命名失败: %w", err)
	}
	return s.migrateMovedDoc(ws, doc, newRel, newFull)
}

// MoveDocument moves a document to another folder inside the same workspace while
// preserving all local metadata.
func (s *Service) MoveDocument(docID, targetDirRel string) (Document, error) {
	doc, ok := s.GetDocument(docID)
	if !ok {
		return Document{}, errors.New("文档不存在")
	}
	if doc.CloudOnly {
		return Document{}, errors.New("纯云端占位文件请先同步到本地后再移动")
	}
	ws, ok := s.lookupWorkspace(doc.WorkspaceID)
	if !ok {
		return Document{}, errors.New("未找到所属工作区")
	}
	destDir := normalizeRelPath(targetDirRel)
	if destDir == doc.DirRel {
		return doc, nil
	}
	newRel := doc.Name
	if destDir != "" {
		newRel = destDir + "/" + doc.Name
	}
	newFull := filepath.Join(ws.RootPath, filepath.FromSlash(newRel))
	if !isPathInsideRoot(newFull, ws.RootPath) {
		return Document{}, errors.New("拒绝越界移动")
	}
	if _, err := os.Stat(newFull); err == nil {
		return Document{}, errors.New("目标目录已存在同名文件")
	}
	if err := os.MkdirAll(filepath.Dir(newFull), 0o755); err != nil {
		return Document{}, err
	}
	if err := os.Rename(doc.FullPath, newFull); err != nil {
		return Document{}, fmt.Errorf("移动文件失败: %w", err)
	}
	return s.migrateMovedDoc(ws, doc, newRel, newFull)
}

func (s *Service) migrateMovedDoc(ws Workspace, oldDoc Document, newRel, newFull string) (Document, error) {
	info, err := os.Stat(newFull)
	if err != nil {
		return Document{}, err
	}
	name := filepath.Base(newFull)
	kind, ext := ClassifyDocKind(name)
	groupKey, verLabel := ParseVersionStem(name)
	dirRel := normalizeRelPath(filepath.Dir(newRel))
	if dirRel == "." {
		dirRel = ""
	}
	newID := makeDocID(ws.ID, newRel)

	next := oldDoc
	next.ID = newID
	next.RelPath = newRel
	next.FullPath = newFull
	next.Name = name
	next.DirRel = dirRel
	next.Kind = kind
	next.Ext = ext
	next.Size = info.Size()
	next.ModTime = info.ModTime().Unix()
	next.VersionGroupKey = dirRel + "/" + groupKey
	next.VersionLabel = verLabel
	next.IndexedAt = time.Now().Unix()

	s.mu.Lock()
	if oldDoc.ID != newID {
		delete(s.docs, oldDoc.ID)
	}
	s.docs[newID] = next
	s.recountWorkspaceDocsLocked()
	s.mu.Unlock()
	s.invalidateHitDocsCache()

	_ = s.withDB(func(conn *sqlite.Conn) error {
		if oldDoc.ID != newID {
			_ = sqlitex.Execute(conn, `DELETE FROM wd_documents WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{oldDoc.ID}})
		}
		return nil
	})
	_ = s.persistDocument(next)
	s.notifyChange()
	return next, nil
}

// DuplicateDocument creates a copy of docID in the same directory using a clean
// non-colliding suffix (e.g. `方案-副本.docx`).
func (s *Service) DuplicateDocument(docID string) (Document, error) {
	doc, ok := s.GetDocument(docID)
	if !ok {
		return Document{}, errors.New("文档不存在")
	}
	if doc.CloudOnly {
		return Document{}, errors.New("纯云端占位文件请先同步到本地后再复制")
	}
	ws, ok := s.lookupWorkspace(doc.WorkspaceID)
	if !ok {
		return Document{}, errors.New("未找到所属工作区")
	}
	ext := filepath.Ext(doc.Name)
	stem := strings.TrimSuffix(doc.Name, ext)
	dirAbs := filepath.Dir(doc.FullPath)
	destPath := uniqueCopyPath(dirAbs, stem+"-副本", ext)
	if err := copyFileBytes(doc.FullPath, destPath); err != nil {
		return Document{}, fmt.Errorf("创建副本失败: %w", err)
	}
	return s.reindexSingleDoc(ws, destPath)
}

// DeleteDocumentToRecycleBin safely moves the document to the OS Recycle Bin
// (never permanently deleting) and removes it from the index.
func (s *Service) DeleteDocumentToRecycleBin(docID string) error {
	doc, ok := s.GetDocument(docID)
	if !ok {
		return errors.New("文档不存在")
	}
	if err := diskradar.SafeDeleteToRecycleBin(doc.FullPath); err != nil {
		return fmt.Errorf("移入回收站失败: %w", err)
	}
	s.mu.Lock()
	delete(s.docs, docID)
	s.recountWorkspaceDocsLocked()
	s.mu.Unlock()
	s.invalidateHitDocsCache()
	_ = s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `DELETE FROM wd_documents WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{docID}})
	})
	s.notifyChange()
	return nil
}

// ImportExternalFiles copies dropped external files into targetDirRel (never overwriting
// existing files) and immediately indexes them.
func (s *Service) ImportExternalFiles(workspaceID, targetDirRel string, sourcePaths []string) ([]Document, error) {
	ws, ok := s.lookupWorkspace(workspaceID)
	if !ok {
		return nil, errors.New("未找到目标工作区")
	}
	destDirRel := normalizeRelPath(targetDirRel)
	destDirAbs := ws.RootPath
	if destDirRel != "" {
		destDirAbs = filepath.Join(ws.RootPath, filepath.FromSlash(destDirRel))
	}
	if !isPathInsideRoot(destDirAbs, ws.RootPath) {
		return nil, errors.New("目标归档目录无效")
	}
	if err := os.MkdirAll(destDirAbs, 0o755); err != nil {
		return nil, err
	}

	var imported []Document
	for _, rawSrc := range sourcePaths {
		src := strings.TrimSpace(rawSrc)
		if src == "" {
			continue
		}
		info, err := os.Stat(src)
		if err != nil || info.IsDir() {
			continue
		}
		base := filepath.Base(src)
		if !isSafeOverwriteExtension(base) || !IsSupportedWorkDoc(base) {
			continue
		}
		ext := filepath.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		dest := filepath.Join(destDirAbs, base)
		if _, err := os.Stat(dest); err == nil {
			dest = uniqueCopyPath(destDirAbs, stem, ext)
		}
		if err := copyFileBytes(src, dest); err != nil {
			continue
		}
		if doc, err := s.reindexSingleDoc(ws, dest); err == nil {
			imported = append(imported, doc)
		}
	}
	if len(imported) == 0 {
		return nil, errors.New("没有可归档的受支持工作文档（支持 Office / PDF / Markdown / 文本 / 图片）")
	}
	return imported, nil
}

// BatchOCRDirectory runs on-demand OCR for all local un-indexed images inside workspaceID/dirRel.
func (s *Service) BatchOCRDirectory(workspaceID, dirRel string) (processed int, failed int) {
	if s.ocr == nil {
		return 0, 0
	}
	normDir := normalizeRelPath(dirRel)
	s.mu.RLock()
	var targets []string
	for _, d := range s.docs {
		if workspaceID != "" && d.WorkspaceID != workspaceID {
			continue
		}
		isImageTarget := d.Kind == KindImage
		isScannedPDFTarget := d.Kind == KindPDF && strings.TrimSpace(d.ExtractedText) == ""
		if (!isImageTarget && !isScannedPDFTarget) || d.CloudOnly || d.OCRIndexed {
			continue
		}
		if normDir != "" && d.DirRel != normDir && !strings.HasPrefix(d.DirRel, normDir+"/") {
			continue
		}
		targets = append(targets, d.ID)
	}
	s.mu.RUnlock()

	for _, id := range targets {
		if _, err := s.RunDocumentOCR(id); err != nil {
			failed++
		} else {
			processed++
		}
	}
	return processed, failed
}

// DocumentEntitySummary describes a unique sensitive entity detected in a document.
type DocumentEntitySummary struct {
	Token        string
	Plaintext    string
	Category     RedactionCategory
	Rehydratable bool
	Count        int
}

// InspectDocumentEntities aggregates all unique redacted entities detected in docID,
// sorted by occurrence count descending.
func (s *Service) InspectDocumentEntities(docID string) []DocumentEntitySummary {
	doc, ok := s.GetDocument(docID)
	if !ok || strings.TrimSpace(doc.ExtractedText) == "" {
		return nil
	}
	res := s.RedactText(doc.ExtractedText)
	if len(res.Spans) == 0 {
		return nil
	}
	byToken := make(map[string]*DocumentEntitySummary)
	for _, sp := range res.Spans {
		cur, exists := byToken[sp.Token]
		if !exists {
			byToken[sp.Token] = &DocumentEntitySummary{
				Token:        sp.Token,
				Plaintext:    sp.Plaintext,
				Category:     sp.Category,
				Rehydratable: sp.Rehydratable,
				Count:        1,
			}
		} else {
			cur.Count++
		}
	}
	out := make([]DocumentEntitySummary, 0, len(byToken))
	for _, item := range byToken {
		out = append(out, *item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Token < out[j].Token
	})
	return out
}

// AllDirectories returns all known relative directory paths in a workspace (including empty dirs on disk).
func (s *Service) AllDirectories(workspaceID string) []string {
	ws, ok := s.lookupWorkspace(workspaceID)
	if !ok {
		return nil
	}
	set := map[string]struct{}{"": {}}
	s.mu.RLock()
	for _, d := range s.docs {
		if d.WorkspaceID == workspaceID && d.DirRel != "" {
			cur := d.DirRel
			for cur != "" && cur != "." {
				set[cur] = struct{}{}
				parent := normalizeRelPath(filepath.Dir(cur))
				if parent == cur {
					break
				}
				cur = parent
			}
		}
	}
	s.mu.RUnlock()

	// Also walk shallow dirs directly from disk? Fast read of existing dirs in workspace.
	_ = filepath.WalkDir(ws.RootPath, func(p string, entry os.DirEntry, err error) error {
		if err != nil || !entry.IsDir() {
			return nil
		}
		if p == ws.RootPath {
			return nil
		}
		if shouldSkipIndexDir(entry.Name()) {
			return filepath.SkipDir
		}
		if rel, rErr := filepath.Rel(ws.RootPath, p); rErr == nil {
			norm := normalizeRelPath(rel)
			if norm != "" {
				if s.isPathExcluded(workspaceID, norm) {
					return filepath.SkipDir
				}
				set[norm] = struct{}{}
			}
		}
		return nil
	})

	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// -----------------------------------------------------------------------------
// Directory Exclusions & Direct OneDrive Local Hydration
// -----------------------------------------------------------------------------

func (s *Service) isPathExcluded(workspaceID, relPath string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.isPathExcludedLocked(workspaceID, relPath)
}

func (s *Service) isPathExcludedLocked(workspaceID, relPath string) bool {
	norm := normalizeRelPath(relPath)
	if norm == "" {
		return false
	}
	for _, ex := range s.excludedDirs {
		if ex.WorkspaceID != workspaceID {
			continue
		}
		if norm == ex.RelPath || strings.HasPrefix(norm, ex.RelPath+"/") {
			return true
		}
	}
	return false
}

// ExcludedDirectories returns excluded folders for workspaceID (or all if empty).
func (s *Service) ExcludedDirectories(workspaceID string) []ExcludedDir {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []ExcludedDir
	for _, ex := range s.excludedDirs {
		if workspaceID == "" || ex.WorkspaceID == workspaceID {
			out = append(out, ex)
		}
	}
	return out
}

// ExcludeDirectory hides and excludes a folder (and all its descendants) from
// indexing, search, tree display, and MCP without touching files on disk.
func (s *Service) ExcludeDirectory(workspaceID, relPath string) error {
	rel := normalizeRelPath(relPath)
	if workspaceID == "" || rel == "" {
		return errors.New("缺少要排除的目录路径")
	}
	prefix := rel + "/"

	s.mu.Lock()
	exists := false
	for _, ex := range s.excludedDirs {
		if ex.WorkspaceID == workspaceID && ex.RelPath == rel {
			exists = true
			break
		}
	}
	if !exists {
		s.excludedDirs = append(s.excludedDirs, ExcludedDir{
			ID:          "ex_" + shortHex(workspaceID+":"+rel),
			WorkspaceID: workspaceID,
			RelPath:     rel,
			CreatedAt:   time.Now().Unix(),
		})
	}
	excludedSnap := append([]ExcludedDir(nil), s.excludedDirs...)

	var removedDocIDs []string
	for id, d := range s.docs {
		if d.WorkspaceID == workspaceID && (d.DirRel == rel || strings.HasPrefix(d.DirRel, prefix) || d.RelPath == rel) {
			delete(s.docs, id)
			removedDocIDs = append(removedDocIDs, id)
		}
	}
	var removedPinIDs []string
	keptPins := make([]PinnedProject, 0, len(s.pinned))
	for _, p := range s.pinned {
		if p.WorkspaceID == workspaceID && (p.RelPath == rel || strings.HasPrefix(p.RelPath, prefix)) {
			removedPinIDs = append(removedPinIDs, p.ID)
			continue
		}
		keptPins = append(keptPins, p)
	}
	s.pinned = keptPins
	if cset, ok := s.createdDirs[workspaceID]; ok {
		for k := range cset {
			if k == rel || strings.HasPrefix(k, prefix) {
				delete(cset, k)
			}
		}
	}
	s.recountWorkspaceDocsLocked()
	s.mu.Unlock()
	s.invalidateHitDocsCache()

	if err := s.persistConfigValue("excluded_dirs", excludedSnap); err != nil {
		return err
	}
	if len(removedDocIDs) > 0 || len(removedPinIDs) > 0 {
		_ = s.withDB(func(conn *sqlite.Conn) error {
			return appdb.Immediate(conn, func() error {
				for _, id := range removedDocIDs {
					if err := sqlitex.Execute(conn, `DELETE FROM wd_documents WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{id}}); err != nil {
						return err
					}
				}
				for _, id := range removedPinIDs {
					if err := sqlitex.Execute(conn, `DELETE FROM wd_pinned_projects WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{id}}); err != nil {
						return err
					}
				}
				return nil
			})
		})
	}
	s.notifyChange()
	return nil
}

// RestoreExcludedDirectory removes a directory exclusion rule and re-indexes the workspace.
func (s *Service) RestoreExcludedDirectory(workspaceID, relPath string) error {
	rel := normalizeRelPath(relPath)
	s.mu.Lock()
	kept := make([]ExcludedDir, 0, len(s.excludedDirs))
	changed := false
	for _, ex := range s.excludedDirs {
		if ex.WorkspaceID == workspaceID && ex.RelPath == rel {
			changed = true
			continue
		}
		kept = append(kept, ex)
	}
	s.excludedDirs = kept
	s.mu.Unlock()
	if !changed {
		return nil
	}
	if err := s.persistConfigValue("excluded_dirs", kept); err != nil {
		return err
	}
	s.notifyChange()
	return s.IndexWorkspace(workspaceID)
}

// HydrateCloudDocument directly downloads an OneDrive Files-On-Demand cloud-only
// placeholder file to local NTFS storage without opening an external application,
// then immediately extracts and re-indexes it so in-place preview opens seamlessly.
func (s *Service) HydrateCloudDocument(docID string) (Document, error) {
	doc, ok := s.GetDocument(docID)
	if !ok {
		return Document{}, errors.New("文档不存在")
	}
	ws, ok := s.lookupWorkspace(doc.WorkspaceID)
	if !ok {
		return Document{}, errors.New("未找到所属工作区")
	}
	if err := hydrateCloudFile(doc.FullPath); err != nil {
		return doc, err
	}
	return s.reindexSingleDoc(ws, doc.FullPath)
}

// MoveFolder moves an entire directory (and all documents/metadata underneath it)
// to another parent directory inside the same workspace, preventing cycles and
// migrating local metadata (tags, notes, stars, policies, pins) cleanly.
func (s *Service) MoveFolder(workspaceID, srcDirRel, targetParentRel string) (string, error) {
	ws, ok := s.lookupWorkspace(workspaceID)
	if !ok {
		return "", errors.New("未找到目标工作区")
	}
	srcRel := normalizeRelPath(srcDirRel)
	if srcRel == "" {
		return "", errors.New("不能移动工作区根目录")
	}
	dstParent := normalizeRelPath(targetParentRel)
	if dstParent == srcRel || strings.HasPrefix(dstParent, srcRel+"/") {
		return "", errors.New("不能将文件夹移动到自身或其子目录中")
	}
	baseName := filepath.Base(filepath.FromSlash(srcRel))
	newRel := baseName
	if dstParent != "" {
		newRel = dstParent + "/" + baseName
	}
	if newRel == srcRel {
		return srcRel, nil
	}

	srcFull := filepath.Join(ws.RootPath, filepath.FromSlash(srcRel))
	newFull := filepath.Join(ws.RootPath, filepath.FromSlash(newRel))
	if !isPathInsideRoot(srcFull, ws.RootPath) || !isPathInsideRoot(newFull, ws.RootPath) {
		return "", errors.New("拒绝越界移动文件夹")
	}
	if st, err := os.Stat(srcFull); err != nil || !st.IsDir() {
		return "", errors.New("源文件夹不存在")
	}
	if _, err := os.Stat(newFull); err == nil {
		return "", errors.New("目标位置已存在同名文件夹")
	}
	if err := os.MkdirAll(filepath.Dir(newFull), 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(srcFull, newFull); err != nil {
		return "", fmt.Errorf("移动文件夹失败: %w", err)
	}

	rewritePrefix := func(rel string) (string, bool) {
		if rel == srcRel {
			return newRel, true
		}
		if strings.HasPrefix(rel, srcRel+"/") {
			return newRel + strings.TrimPrefix(rel, srcRel), true
		}
		return rel, false
	}

	var migratedDocs []Document
	var oldDocIDs []string
	var pinsToUpdate []PinnedProject
	var policiesToUpdate []DirPolicy
	var excludedChanged bool
	var nextExcluded []ExcludedDir

	s.mu.Lock()
	for id, d := range s.docs {
		if d.WorkspaceID != workspaceID {
			continue
		}
		nextRel, matched := rewritePrefix(d.RelPath)
		if !matched {
			continue
		}
		oldDocIDs = append(oldDocIDs, id)
		delete(s.docs, id)
		nextDir := normalizeRelPath(filepath.Dir(nextRel))
		if nextDir == "." {
			nextDir = ""
		}
		groupKey, _ := ParseVersionStem(d.Name)
		d.ID = makeDocID(ws.ID, nextRel)
		d.RelPath = nextRel
		d.FullPath = filepath.Join(ws.RootPath, filepath.FromSlash(nextRel))
		d.DirRel = nextDir
		d.VersionGroupKey = nextDir + "/" + groupKey
		d.IndexedAt = time.Now().Unix()
		s.docs[d.ID] = d
		migratedDocs = append(migratedDocs, d)
	}

	if dirs := s.createdDirs[workspaceID]; dirs != nil {
		nextDirs := make(map[string]struct{}, len(dirs)+1)
		for rel := range dirs {
			if nr, ok := rewritePrefix(rel); ok {
				nextDirs[nr] = struct{}{}
			} else {
				nextDirs[rel] = struct{}{}
			}
		}
		nextDirs[newRel] = struct{}{}
		s.createdDirs[workspaceID] = nextDirs
	}

	for i := range s.pinned {
		if s.pinned[i].WorkspaceID != workspaceID {
			continue
		}
		if nr, ok := rewritePrefix(s.pinned[i].RelPath); ok {
			s.pinned[i].RelPath = nr
			pinsToUpdate = append(pinsToUpdate, s.pinned[i])
		}
	}
	for i := range s.dirPolicies {
		if s.dirPolicies[i].WorkspaceID != workspaceID {
			continue
		}
		if nr, ok := rewritePrefix(s.dirPolicies[i].RelPath); ok {
			s.dirPolicies[i].RelPath = nr
			policiesToUpdate = append(policiesToUpdate, s.dirPolicies[i])
		}
	}
	for i := range s.excludedDirs {
		if s.excludedDirs[i].WorkspaceID == workspaceID {
			if nr, ok := rewritePrefix(s.excludedDirs[i].RelPath); ok {
				s.excludedDirs[i].RelPath = nr
				excludedChanged = true
			}
		}
	}
	if excludedChanged {
		nextExcluded = append([]ExcludedDir(nil), s.excludedDirs...)
	}
	s.recountWorkspaceDocsLocked()
	s.mu.Unlock()
	s.invalidateHitDocsCache()

	_ = s.withDB(func(conn *sqlite.Conn) error {
		return appdb.Immediate(conn, func() error {
			for _, id := range oldDocIDs {
				_ = sqlitex.Execute(conn, `DELETE FROM wd_documents WHERE id = ?1;`, &sqlitex.ExecOptions{Args: []any{id}})
			}
			for _, p := range pinsToUpdate {
				_ = sqlitex.Execute(conn, `UPDATE wd_pinned_projects SET rel_path = ?1 WHERE id = ?2;`, &sqlitex.ExecOptions{Args: []any{p.RelPath, p.ID}})
			}
			for _, pol := range policiesToUpdate {
				_ = sqlitex.Execute(conn, `UPDATE wd_dir_policies SET rel_path = ?1 WHERE id = ?2;`, &sqlitex.ExecOptions{Args: []any{pol.RelPath, pol.ID}})
			}
			return nil
		})
	})
	for _, d := range migratedDocs {
		_ = s.persistDocument(d)
	}
	if excludedChanged {
		_ = s.persistConfigValue("excluded_dirs", nextExcluded)
	}
	s.notifyChange()
	return newRel, nil
}

// SaveLocalFileContent saves edited diagram/text content (e.g. Draw.io / Mermaid
// edited in-place) safely back to the document on disk and immediately reindexes it.
func (s *Service) SaveLocalFileContent(docID string, data []byte) (Document, error) {
	doc, ok := s.GetDocument(docID)
	if !ok {
		return Document{}, errors.New("文档不存在")
	}
	if doc.CloudOnly {
		return Document{}, errors.New("纯云端文件请先同步到本地后再保存")
	}
	ws, ok := s.lookupWorkspace(doc.WorkspaceID)
	if !ok {
		return Document{}, errors.New("未找到所属工作区")
	}
	if !isPathInsideRoot(doc.FullPath, ws.RootPath) {
		return Document{}, errors.New("拒绝越界写入")
	}
	if err := os.WriteFile(doc.FullPath, data, 0o644); err != nil {
		return Document{}, fmt.Errorf("保存文件失败: %w", err)
	}
	return s.reindexSingleDoc(ws, doc.FullPath)
}

func uniqueCopyPath(dir, stem, ext string) string {
	candidate := filepath.Join(dir, stem+ext)
	if _, err := os.Stat(candidate); os.IsNotExist(err) {
		return candidate
	}
	for i := 2; i < 1000; i++ {
		candidate = filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, i, ext))
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, time.Now().Unix(), ext))
}

func copyFileBytes(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	return closeErr
}
