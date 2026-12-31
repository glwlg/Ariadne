package workdocs

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

const (
	maxShareZipEntries           = 60
	maxShareZipSingleEntrySize   = 100 * 1024 * 1024 // 100 MiB per document inside WeChat archive
	maxShareZipUncompressedTotal = 200 * 1024 * 1024 // 200 MiB total extracted per archive
	maxShareExtractedTextBytes   = 256 * 1024
)

// ShareStageFile holds one raw incoming file captured by FancunShareTarget.exe.
type ShareStageFile struct {
	Name       string `json:"name"`
	MediaType  string `json:"mediaType,omitempty"`
	SourcePath string `json:"sourcePath,omitempty"`
	Data       []byte `json:"-"`
}

// ShareStagePayload is the raw payload passed into StageSharePayload.
type ShareStagePayload struct {
	SourceApp        string           `json:"sourceApp,omitempty"`
	Title            string           `json:"title,omitempty"`
	Description      string           `json:"description,omitempty"`
	Text             string           `json:"text,omitempty"`
	URL              string           `json:"url,omitempty"`
	HTML             string           `json:"html,omitempty"`
	AvailableFormats []string         `json:"availableFormats,omitempty"`
	Files            []ShareStageFile `json:"files,omitempty"`
	WeChatSelfHealed bool             `json:"wechatSelfHealed,omitempty"`
	WeChatHealDetail string           `json:"wechatHealDetail,omitempty"`
}

// ShareInboxFile describes one staged file waiting to be archived into a workspace folder.
type ShareInboxFile struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	StagedPath  string `json:"stagedPath"`
	SourcePath  string `json:"sourcePath,omitempty"`
	MediaType   string `json:"mediaType,omitempty"`
	Size        int64  `json:"size"`
	FromArchive bool   `json:"fromArchive,omitempty"`
	ArchiveName string `json:"archiveName,omitempty"`
}

// ShareInboxItem represents one forwarded batch waiting for user folder selection.
type ShareInboxItem struct {
	ID               string           `json:"id"`
	CreatedAt        int64            `json:"createdAt"`
	SourceApp        string           `json:"sourceApp"`
	Title            string           `json:"title,omitempty"`
	Description      string           `json:"description,omitempty"`
	Text             string           `json:"text,omitempty"`
	URL              string           `json:"url,omitempty"`
	HTML             string           `json:"html,omitempty"`
	Files            []ShareInboxFile `json:"files,omitempty"`
	ExtractedFromZip bool             `json:"extractedFromZip,omitempty"`
	ZipUnpacked      bool             `json:"zipUnpacked,omitempty"`
	WeChatSelfHealed bool             `json:"wechatSelfHealed,omitempty"`
	WeChatHealDetail string           `json:"wechatHealDetail,omitempty"`
}

// ShareTargetStatus describes Windows ShareTarget registration state.
type ShareTargetStatus struct {
	Supported       bool   `json:"supported"`
	Registered      bool   `json:"registered"`
	PackageFullName string `json:"packageFullName,omitempty"`
	ExecutablePath  string `json:"executablePath,omitempty"`
	ManifestPath    string `json:"manifestPath,omitempty"`
	Message         string `json:"message"`
}

// DefaultShareInboxDir returns the shared staging drop-box used by FancunShareTarget.exe.
func DefaultShareInboxDir() string {
	return filepath.Join(defaultStorageDir(), "workdocs-share-inbox")
}

// ShareInboxDir returns the staging drop-box for this Service instance.
func (s *Service) ShareInboxDir() string {
	return filepath.Join(s.storageDir, "workdocs-share-inbox")
}

var (
	reShareHTMLTag      = regexp.MustCompile(`(?s)<(?:script|style)[^>]*>.*?</(?:script|style)>|<[^>]+>`)
	reShareMultiBlank   = regexp.MustCompile(`\n{3,}`)
	reWeChatLogDate     = regexp.MustCompile(`\d{4}年\d{1,2}月\d{1,2}日\s+\d{1,2}:\d{2}`)
	reWeChatFileMention = regexp.MustCompile(`\[文件\]\s*([^\r\n]+)`)
)

// StageSharePayload writes an incoming Windows ShareTarget payload atomically into inboxDir.
// Any bundled WeChat .zip archive is automatically unpacked so real attachments (Excel/Word/PDF/etc.)
// are immediately ready for 1-click archiving while preserving the original .zip as an optional fallback.
func StageSharePayload(inboxDir string, payload ShareStagePayload) (ShareInboxItem, error) {
	if strings.TrimSpace(inboxDir) == "" {
		inboxDir = DefaultShareInboxDir()
	}
	if err := os.MkdirAll(inboxDir, 0o755); err != nil {
		return ShareInboxItem{}, err
	}

	now := time.Now()
	batchID := fmt.Sprintf("sh_%d_%s", now.UnixMilli(), randomHex(3))
	batchDir := filepath.Join(inboxDir, batchID)
	filesDir := filepath.Join(batchDir, "files")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		return ShareInboxItem{}, err
	}

	sourceApp := strings.TrimSpace(payload.SourceApp)
	if sourceApp == "" {
		sourceApp = "系统共享"
	}

	text := strings.TrimSpace(payload.Text)
	if text == "" && strings.TrimSpace(payload.HTML) != "" {
		text = stripShareHTMLToText(payload.HTML)
	}

	var (
		extractedFiles   []ShareInboxFile
		directFiles      []ShareInboxFile
		wrapperZipFiles  []ShareInboxFile
		extractedTexts   []string
		extractedFromZip bool
	)
	usedNames := make(map[string]int)
	nextID := 0

	stageOne := func(rawName, sourcePath, mediaType string, data []byte, fromArchive bool, archiveName string) (ShareInboxFile, error) {
		nextID++
		name := sanitizeShareFileName(rawName, nextID)
		lower := strings.ToLower(name)
		usedNames[lower]++
		if usedNames[lower] > 1 {
			ext := filepath.Ext(name)
			stem := strings.TrimSuffix(name, ext)
			name = fmt.Sprintf("%s (%d)%s", stem, usedNames[lower], ext)
		}
		dst := filepath.Join(filesDir, name)
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return ShareInboxFile{}, err
		}
		return ShareInboxFile{
			ID:          fmt.Sprintf("f%d", nextID),
			Name:        name,
			StagedPath:  dst,
			SourcePath:  strings.TrimSpace(sourcePath),
			MediaType:   strings.TrimSpace(mediaType),
			Size:        int64(len(data)),
			FromArchive: fromArchive,
			ArchiveName: archiveName,
		}, nil
	}

	for _, f := range payload.Files {
		data := f.Data
		if len(data) == 0 && strings.TrimSpace(f.SourcePath) != "" {
			if raw, err := os.ReadFile(f.SourcePath); err == nil {
				data = raw
			}
		}
		if len(data) == 0 {
			continue
		}

		origFile, err := stageOne(f.Name, f.SourcePath, f.MediaType, data, false, "")
		if err != nil {
			_ = os.RemoveAll(batchDir)
			return ShareInboxItem{}, err
		}

		unpackedAny := false
		if isShareZipPayload(origFile.Name, origFile.MediaType, data) {
			unpacked := unpackShareZipArchive(origFile.Name, data)
			if unpacked.Text != "" {
				extractedTexts = append(extractedTexts, unpacked.Text)
				extractedFromZip = true
			}
			for _, inner := range unpacked.Files {
				stagedInner, innerErr := stageOne(inner.Name, "", inner.MediaType, inner.Data, true, origFile.Name)
				if innerErr != nil {
					continue
				}
				extractedFiles = append(extractedFiles, stagedInner)
				unpackedAny = true
				extractedFromZip = true
			}
		}

		if unpackedAny {
			wrapperZipFiles = append(wrapperZipFiles, origFile)
		} else {
			directFiles = append(directFiles, origFile)
		}
	}

	if text == "" && len(extractedTexts) > 0 {
		text = strings.TrimSpace(strings.Join(extractedTexts, "\n\n"))
		if len(text) > maxShareExtractedTextBytes {
			text = strings.TrimSpace(text[:maxShareExtractedTextBytes])
		}
	}

	// Put unpacked real attachments first so users immediately see the Excel/Word/PDF document,
	// followed by direct files and finally the original wrapper .zip as an unchecked fallback.
	stagedFiles := make([]ShareInboxFile, 0, len(extractedFiles)+len(directFiles)+len(wrapperZipFiles))
	stagedFiles = append(stagedFiles, extractedFiles...)
	stagedFiles = append(stagedFiles, directFiles...)
	stagedFiles = append(stagedFiles, wrapperZipFiles...)

	item := ShareInboxItem{
		ID:               batchID,
		CreatedAt:        now.Unix(),
		SourceApp:        sourceApp,
		Title:            strings.TrimSpace(payload.Title),
		Description:      strings.TrimSpace(payload.Description),
		Text:             text,
		URL:              strings.TrimSpace(payload.URL),
		HTML:             strings.TrimSpace(payload.HTML),
		Files:            stagedFiles,
		ExtractedFromZip: extractedFromZip,
		ZipUnpacked:      true,
		WeChatSelfHealed: payload.WeChatSelfHealed,
		WeChatHealDetail: strings.TrimSpace(payload.WeChatHealDetail),
	}

	if err := writeShareInboxMeta(batchDir, item); err != nil {
		_ = os.RemoveAll(batchDir)
		return ShareInboxItem{}, err
	}
	return item, nil
}

func writeShareInboxMeta(batchDir string, item ShareInboxItem) error {
	rawJSON, err := json.MarshalIndent(item, "", "  ")
	if err != nil {
		return err
	}
	metaPath := filepath.Join(batchDir, "item.json")
	tmpPath := metaPath + ".tmp"
	if err := os.WriteFile(tmpPath, rawJSON, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, metaPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// ensureShareItemZipUnpacked transparently unpacks any legacy already-staged .zip batch on disk
// so pending shares captured before the auto-extract upgrade still yield real extracted files.
func ensureShareItemZipUnpacked(batchDir string, item *ShareInboxItem) bool {
	if item == nil || item.ZipUnpacked {
		return false
	}
	for _, f := range item.Files {
		if f.FromArchive {
			item.ZipUnpacked = true
			return false
		}
	}

	filesDir := filepath.Join(batchDir, "files")
	_ = os.MkdirAll(filesDir, 0o755)

	usedNames := make(map[string]int, len(item.Files)+8)
	usedIDs := make(map[string]bool, len(item.Files)+8)
	for _, f := range item.Files {
		usedNames[strings.ToLower(f.Name)]++
		usedIDs[f.ID] = true
	}
	nextIDNum := len(item.Files)
	allocID := func() string {
		for {
			nextIDNum++
			cand := fmt.Sprintf("f%d", nextIDNum)
			if !usedIDs[cand] {
				usedIDs[cand] = true
				return cand
			}
		}
	}

	var (
		extractedFiles  []ShareInboxFile
		directFiles     []ShareInboxFile
		wrapperZipFiles []ShareInboxFile
		extractedTexts  []string
		changed         bool
	)

	for _, f := range item.Files {
		unpackedAny := false
		if strings.EqualFold(filepath.Ext(f.Name), ".zip") {
			if raw, err := os.ReadFile(f.StagedPath); err == nil && isShareZipPayload(f.Name, f.MediaType, raw) {
				unpacked := unpackShareZipArchive(f.Name, raw)
				if unpacked.Text != "" {
					extractedTexts = append(extractedTexts, unpacked.Text)
					item.ExtractedFromZip = true
					changed = true
				}
				for _, inner := range unpacked.Files {
					id := allocID()
					name := sanitizeShareFileName(inner.Name, nextIDNum)
					lower := strings.ToLower(name)
					usedNames[lower]++
					if usedNames[lower] > 1 {
						ext := filepath.Ext(name)
						stem := strings.TrimSuffix(name, ext)
						name = fmt.Sprintf("%s (%d)%s", stem, usedNames[lower], ext)
					}
					dst := filepath.Join(filesDir, name)
					if wErr := os.WriteFile(dst, inner.Data, 0o644); wErr != nil {
						continue
					}
					extractedFiles = append(extractedFiles, ShareInboxFile{
						ID:          id,
						Name:        name,
						StagedPath:  dst,
						MediaType:   inner.MediaType,
						Size:        int64(len(inner.Data)),
						FromArchive: true,
						ArchiveName: f.Name,
					})
					unpackedAny = true
					item.ExtractedFromZip = true
					changed = true
				}
			}
		}
		if unpackedAny {
			wrapperZipFiles = append(wrapperZipFiles, f)
		} else {
			directFiles = append(directFiles, f)
		}
	}

	item.ZipUnpacked = true
	if changed {
		if strings.TrimSpace(item.Text) == "" && len(extractedTexts) > 0 {
			item.Text = strings.TrimSpace(strings.Join(extractedTexts, "\n\n"))
		}
		reordered := make([]ShareInboxFile, 0, len(extractedFiles)+len(directFiles)+len(wrapperZipFiles))
		reordered = append(reordered, extractedFiles...)
		reordered = append(reordered, directFiles...)
		reordered = append(reordered, wrapperZipFiles...)
		item.Files = reordered
	}
	_ = writeShareInboxMeta(batchDir, *item)
	return changed
}

// PendingShareItems returns all staged incoming share batches sorted newest-first.
func (s *Service) PendingShareItems() []ShareInboxItem {
	inboxDir := s.ShareInboxDir()
	entries, err := os.ReadDir(inboxDir)
	if err != nil {
		return nil
	}
	var items []ShareInboxItem
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		batchDir := filepath.Join(inboxDir, ent.Name())
		metaPath := filepath.Join(batchDir, "item.json")
		raw, err := os.ReadFile(metaPath)
		if err != nil {
			continue
		}
		var item ShareInboxItem
		if err := json.Unmarshal(raw, &item); err != nil || strings.TrimSpace(item.ID) == "" {
			continue
		}
		// Keep only staged files that still exist on disk.
		validFiles := make([]ShareInboxFile, 0, len(item.Files))
		for _, f := range item.Files {
			if info, stErr := os.Stat(f.StagedPath); stErr == nil && !info.IsDir() {
				f.Size = info.Size()
				validFiles = append(validFiles, f)
			}
		}
		item.Files = validFiles
		ensureShareItemZipUnpacked(batchDir, &item)
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].CreatedAt != items[j].CreatedAt {
			return items[i].CreatedAt > items[j].CreatedAt
		}
		return items[i].ID > items[j].ID
	})
	return items
}

// NotifyShareInboxArrived wakes Work Docs UI subscribers to pop up the archive picker for focusItemID.
func (s *Service) NotifyShareInboxArrived(focusItemID string) {
	s.mu.Lock()
	if strings.TrimSpace(focusItemID) != "" {
		s.pendingShareFocusID = strings.TrimSpace(focusItemID)
	} else {
		s.pendingShareFocusID = "__latest__"
	}
	s.mu.Unlock()
	s.notifyChange()
}

// ConsumePendingShareFocus returns and clears any newly arrived share batch focus request.
func (s *Service) ConsumePendingShareFocus() string {
	s.mu.Lock()
	id := s.pendingShareFocusID
	s.pendingShareFocusID = ""
	s.mu.Unlock()
	return id
}

// HasShareTextContent reports whether item carries meaningful text or link content that can be saved as Markdown.
func (item ShareInboxItem) HasTextContent() bool {
	return !item.WeChatSelfHealed && (strings.TrimSpace(item.Text) != "" || strings.TrimSpace(item.URL) != "")
}

// DefaultSelectedFileIDs returns the smart default selection for a share batch:
// when real files were extracted from a WeChat wrapper .zip, select only the extracted/non-zip files
// and leave the wrapper .zip unchecked.
func (item ShareInboxItem) DefaultSelectedFileIDs() []string {
	if len(item.Files) == 0 {
		return nil
	}
	hasExtracted := false
	for _, f := range item.Files {
		if f.FromArchive {
			hasExtracted = true
			break
		}
	}
	if hasExtracted {
		out := make([]string, 0, len(item.Files))
		for _, f := range item.Files {
			if f.FromArchive || !strings.EqualFold(filepath.Ext(f.Name), ".zip") {
				out = append(out, f.ID)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	out := make([]string, 0, len(item.Files))
	for _, f := range item.Files {
		out = append(out, f.ID)
	}
	return out
}

// SuggestedNoteFilename builds a clean default Markdown filename for forwarded text/link shares.
func (item ShareInboxItem) SuggestedNoteFilename() string {
	base := strings.TrimSpace(item.Title)
	if base == "" && strings.TrimSpace(item.Text) != "" {
		firstLine := strings.TrimSpace(strings.SplitN(strings.ReplaceAll(item.Text, "\r\n", "\n"), "\n", 2)[0])
		runes := []rune(firstLine)
		if len(runes) > 28 {
			runes = runes[:28]
		}
		base = strings.TrimSpace(string(runes))
	}
	base = sanitizeShareFileStem(base)
	if base == "" {
		ts := time.Unix(item.CreatedAt, 0)
		if item.CreatedAt <= 0 {
			ts = time.Now()
		}
		prefix := "微信转发"
		if item.SourceApp != "" && !strings.Contains(item.SourceApp, "微信") {
			prefix = sanitizeShareFileStem(item.SourceApp)
			if prefix == "" {
				prefix = "系统共享"
			}
		}
		base = fmt.Sprintf("%s_%s", prefix, ts.Format("20060102_1504"))
	}
	if !strings.HasSuffix(strings.ToLower(base), ".md") {
		base += ".md"
	}
	return base
}

// ArchiveShareItem saves selected forwarded files (and optional Markdown note for text/links)
// into targetDirRel within workspaceID, indexes them immediately, and cleans up the staged batch.
func (s *Service) ArchiveShareItem(
	itemID string,
	workspaceID string,
	targetDirRel string,
	selectedFileIDs []string,
	saveTextNote bool,
	noteFilename string,
) ([]Document, error) {
	itemID = strings.TrimSpace(itemID)
	if itemID == "" {
		return nil, errors.New("缺少转发批次 ID")
	}
	var targetItem *ShareInboxItem
	for _, it := range s.PendingShareItems() {
		if it.ID == itemID {
			cp := it
			targetItem = &cp
			break
		}
	}
	if targetItem == nil {
		return nil, errors.New("该转发记录已处理或不存在")
	}

	ws, ok := s.workspaceByID(workspaceID)
	if !ok {
		return nil, errors.New("请先挂载并选择目标工作区")
	}

	cleanRel := normalizeRelPath(targetDirRel)
	if strings.HasPrefix(cleanRel, "..") || filepath.IsAbs(targetDirRel) {
		return nil, errors.New("目标目录路径非法")
	}
	targetDir := ws.RootPath
	if cleanRel != "" {
		targetDir = filepath.Join(ws.RootPath, filepath.FromSlash(cleanRel))
	}
	absTargetDir, err := filepath.Abs(targetDir)
	if err != nil || !isPathInsideRoot(absTargetDir, ws.RootPath) {
		return nil, errors.New("拒绝归档到工作区范围之外")
	}
	if err := os.MkdirAll(absTargetDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建目标目录失败: %w", err)
	}

	// nil means caller wants smart defaults; non-nil empty slice means user unchecked all files.
	if selectedFileIDs == nil {
		selectedFileIDs = targetItem.DefaultSelectedFileIDs()
	}
	selectedSet := make(map[string]bool, len(selectedFileIDs))
	for _, fid := range selectedFileIDs {
		selectedSet[fid] = true
	}

	var toCopy []ShareInboxFile
	for _, f := range targetItem.Files {
		if selectedSet[f.ID] {
			toCopy = append(toCopy, f)
		}
	}
	if len(toCopy) == 0 && !(saveTextNote && targetItem.HasTextContent()) {
		return nil, errors.New("请至少选择一个文件或勾选保存文本内容")
	}

	var archived []Document
	for _, f := range toCopy {
		dstPath := uniqueDestPath(absTargetDir, sanitizeShareFileName(f.Name, 1))
		if err := copyFileAtomic(f.StagedPath, dstPath); err != nil {
			return archived, fmt.Errorf("归档文件 %s 失败: %w", f.Name, err)
		}
		if doc, err := s.reindexSingleDoc(ws, dstPath); err == nil {
			archived = append(archived, doc)
		}
	}

	if saveTextNote && targetItem.HasTextContent() {
		fname := strings.TrimSpace(noteFilename)
		if fname == "" {
			fname = targetItem.SuggestedNoteFilename()
		}
		fname = sanitizeShareFileName(fname, 1)
		if !strings.HasSuffix(strings.ToLower(fname), ".md") && !strings.HasSuffix(strings.ToLower(fname), ".txt") {
			fname += ".md"
		}
		dstPath := uniqueDestPath(absTargetDir, fname)
		md := formatShareMarkdownNote(*targetItem)
		if err := os.WriteFile(dstPath, []byte(md), 0o644); err != nil {
			return archived, fmt.Errorf("写入文本记录失败: %w", err)
		}
		if doc, err := s.reindexSingleDoc(ws, dstPath); err == nil {
			archived = append(archived, doc)
		}
	}

	if cleanRel != "" {
		s.mu.Lock()
		if s.createdDirs == nil {
			s.createdDirs = make(map[string]map[string]struct{})
		}
		if s.createdDirs[ws.ID] == nil {
			s.createdDirs[ws.ID] = make(map[string]struct{})
		}
		s.createdDirs[ws.ID][cleanRel] = struct{}{}
		s.mu.Unlock()
	}

	_ = os.RemoveAll(filepath.Join(s.ShareInboxDir(), targetItem.ID))
	s.notifyChange()
	return archived, nil
}

// DismissShareItem permanently deletes a pending staged share batch.
func (s *Service) DismissShareItem(itemID string) error {
	itemID = strings.TrimSpace(itemID)
	if itemID == "" || strings.Contains(itemID, "/") || strings.Contains(itemID, "\\") || strings.Contains(itemID, "..") {
		return errors.New("非法的转发批次 ID")
	}
	err := os.RemoveAll(filepath.Join(s.ShareInboxDir(), itemID))
	s.notifyChange()
	return err
}

func (s *Service) workspaceByID(id string) (Workspace, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ws := range s.workspaces {
		if ws.ID == id {
			return ws, true
		}
	}
	return Workspace{}, false
}

func formatShareMarkdownNote(item ShareInboxItem) string {
	var b strings.Builder
	title := strings.TrimSpace(item.Title)
	if title == "" {
		title = "微信转发记录"
		if item.SourceApp != "" && !strings.Contains(item.SourceApp, "微信") {
			title = item.SourceApp + " 转发记录"
		}
	}
	ts := time.Unix(item.CreatedAt, 0)
	if item.CreatedAt <= 0 {
		ts = time.Now()
	}
	b.WriteString("# ")
	b.WriteString(title)
	b.WriteString("\n\n")
	b.WriteString(fmt.Sprintf("> 来源：%s · 归档时间：%s\n\n", firstNonEmpty(item.SourceApp, "系统共享"), ts.Format("2006-01-02 15:04")))
	if strings.TrimSpace(item.URL) != "" {
		b.WriteString("- 链接：")
		b.WriteString(strings.TrimSpace(item.URL))
		b.WriteString("\n\n")
	}
	if strings.TrimSpace(item.Text) != "" {
		b.WriteString(strings.TrimSpace(item.Text))
		b.WriteString("\n")
	}
	return b.String()
}

func uniqueDestPath(dir, filename string) string {
	candidate := filepath.Join(dir, filename)
	if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
		return candidate
	}
	ext := filepath.Ext(filename)
	stem := strings.TrimSuffix(filename, ext)
	for i := 2; i <= 999; i++ {
		next := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, err := os.Stat(next); errors.Is(err, os.ErrNotExist) {
			return next
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s_%s%s", stem, randomHex(3), ext))
}

func copyFileAtomic(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".fancun-tmp-" + randomHex(3)
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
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
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func sanitizeShareFileName(raw string, fallbackIdx int) string {
	base := filepath.Base(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"))
	if base == "" || base == "." || base == ".." {
		return fmt.Sprintf("微信文件_%d.bin", fallbackIdx)
	}
	ext := filepath.Ext(base)
	stem := sanitizeShareFileStem(strings.TrimSuffix(base, ext))
	if stem == "" {
		stem = fmt.Sprintf("微信文件_%d", fallbackIdx)
	}
	return stem + ext
}

func sanitizeShareFileStem(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*', '\r', '\n', '\t':
			return '_'
		default:
			if r < 0x20 {
				return -1
			}
			return r
		}
	}, strings.TrimSpace(raw))
	cleaned = strings.Trim(cleaned, ". ")
	return cleaned
}

func stripShareHTMLToText(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	if idx := strings.Index(raw, "<!--StartFragment-->"); idx >= 0 {
		frag := raw[idx+len("<!--StartFragment-->"):]
		if end := strings.Index(frag, "<!--EndFragment-->"); end >= 0 {
			raw = frag[:end]
		}
	}
	withBreaks := strings.NewReplacer(
		"<br>", "\n", "<br/>", "\n", "<br />", "\n",
		"</p>", "\n", "</div>", "\n", "</li>", "\n", "</tr>", "\n",
	).Replace(raw)
	stripped := reShareHTMLTag.ReplaceAllString(withBreaks, "")
	unescaped := html.UnescapeString(stripped)
	lines := strings.Split(strings.ReplaceAll(unescaped, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, strings.TrimSpace(line))
	}
	return reShareMultiBlank.ReplaceAllString(strings.TrimSpace(strings.Join(out, "\n")), "\n\n")
}

// -----------------------------------------------------------------------------
// Automatic WeChat / Share ZIP Archive Unpacking
// -----------------------------------------------------------------------------

type shareZipExtracted struct {
	Text  string
	Files []ShareStageFile
}

type shareZipEntryData struct {
	relPath string
	base    string
	ext     string
	content []byte
}

func isShareZipPayload(name, mediaType string, data []byte) bool {
	if len(data) < 4 || !bytes.Equal(data[:4], []byte{'P', 'K', 0x03, 0x04}) {
		return false
	}
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	// Never unpack Office OpenXML or package ZIP containers as chat archives.
	switch ext {
	case ".docx", ".xlsx", ".xlsm", ".pptx", ".odt", ".ods", ".odp", ".xmind", ".epub", ".jar", ".apk", ".msix", ".vsix":
		return false
	case ".zip":
		return true
	}
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	return mt == "application/zip" || mt == "application/x-zip-compressed"
}

func decodeShareZipEntryName(f *zip.File) string {
	raw := f.Name
	if raw == "" {
		return ""
	}
	if !f.NonUTF8 && utf8.ValidString(raw) {
		return raw
	}
	if utf8.ValidString(raw) {
		return raw
	}
	if decoded, err := simplifiedchinese.GB18030.NewDecoder().String(raw); err == nil && strings.TrimSpace(decoded) != "" {
		return decoded
	}
	return strings.ToValidUTF8(raw, "")
}

func cleanShareZipEntryName(raw string) string {
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	normalized = strings.TrimPrefix(normalized, "/")
	cleaned := path.Clean(normalized)
	if cleaned == "." || cleaned == "" || strings.HasPrefix(cleaned, "../") || cleaned == ".." {
		return ""
	}
	return cleaned
}

func isWeChatTranscriptFilename(archiveName, relPath, base string) bool {
	if strings.Contains(relPath, "/") {
		// Nested files inside subfolders (e.g. files/notes.txt) are real attachments, not root transcripts.
		return false
	}
	lowerBase := strings.ToLower(strings.TrimSpace(base))
	stem := strings.TrimSuffix(lowerBase, strings.ToLower(path.Ext(lowerBase)))
	archiveStem := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(archiveName), filepath.Ext(archiveName)))
	switch {
	case strings.Contains(stem, "聊天记录"),
		strings.Contains(stem, "chat_record"),
		strings.Contains(stem, "chatrecord"),
		stem == "chat" || stem == "message" || stem == "messages" || stem == "transcript",
		archiveStem != "" && stem == archiveStem:
		return true
	}
	return false
}

func looksLikeWeChatTranscriptContent(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if reWeChatLogDate.MatchString(trimmed) {
		return true
	}
	if strings.Contains(trimmed, "[文件]") || strings.Contains(trimmed, "[图片]") || strings.Contains(trimmed, "[语音]") || strings.Contains(trimmed, "[视频]") {
		for _, line := range strings.Split(trimmed, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "·") {
				return true
			}
		}
	}
	return false
}

func unpackShareZipArchive(archiveName string, data []byte) shareZipExtracted {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return shareZipExtracted{}
	}

	var (
		entries    []shareZipEntryData
		totalBytes int64
		count      int
	)
	for _, entry := range zr.File {
		if count >= maxShareZipEntries {
			break
		}
		if entry.FileInfo().IsDir() {
			continue
		}
		decodedName := decodeShareZipEntryName(entry)
		cleanRel := cleanShareZipEntryName(decodedName)
		if cleanRel == "" {
			continue
		}
		base := path.Base(cleanRel)
		lowerBase := strings.ToLower(base)
		if strings.HasPrefix(base, ".") || strings.HasPrefix(cleanRel, "__MACOSX/") || lowerBase == "thumbs.db" || lowerBase == "desktop.ini" {
			continue
		}
		if entry.UncompressedSize64 > maxShareZipSingleEntrySize {
			continue
		}
		rc, openErr := entry.Open()
		if openErr != nil {
			continue
		}
		limit := int64(maxShareZipSingleEntrySize)
		if rem := int64(maxShareZipUncompressedTotal) - totalBytes; rem < limit {
			limit = rem
		}
		if limit <= 0 {
			_ = rc.Close()
			break
		}
		content, readErr := io.ReadAll(io.LimitReader(rc, limit+1))
		_ = rc.Close()
		if readErr != nil || int64(len(content)) > limit || len(content) == 0 {
			continue
		}
		totalBytes += int64(len(content))
		count++
		entries = append(entries, shareZipEntryData{
			relPath: cleanRel,
			base:    base,
			ext:     strings.ToLower(path.Ext(base)),
			content: content,
		})
	}

	if len(entries) == 0 {
		return shareZipExtracted{}
	}

	// Pass 1: Identify WeChat chat transcript file(s) and collect any explicitly referenced [文件] names
	// so real user-forwarded .txt/.html documents are never misclassified as synthetic transcripts.
	isTranscript := make([]bool, len(entries))
	mentionedFiles := make(map[string]bool)
	var textParts []string

	for i, e := range entries {
		if e.ext != ".txt" && e.ext != ".html" && e.ext != ".htm" {
			continue
		}
		if len(e.content) > 512*1024 {
			continue
		}
		decoded := decodeTextBytes(e.content)
		if e.ext == ".html" || e.ext == ".htm" {
			decoded = stripShareHTMLToText(decoded)
		}
		decoded = strings.TrimSpace(decoded)
		if decoded == "" {
			continue
		}
		if isWeChatTranscriptFilename(archiveName, e.relPath, e.base) || (!strings.Contains(e.relPath, "/") && len(e.content) <= 64*1024 && looksLikeWeChatTranscriptContent(decoded)) {
			isTranscript[i] = true
			textParts = append(textParts, decoded)
			for _, m := range reWeChatFileMention.FindAllStringSubmatch(decoded, -1) {
				if len(m) >= 2 {
					fn := strings.ToLower(strings.TrimSpace(m[1]))
					if fn != "" {
						mentionedFiles[fn] = true
					}
				}
			}
		}
	}

	// If a file was explicitly referenced by `[文件] <name>` inside the transcript, ensure it is kept as an attachment.
	for i, e := range entries {
		if isTranscript[i] && mentionedFiles[strings.ToLower(e.base)] && !isWeChatTranscriptFilename(archiveName, e.relPath, e.base) {
			isTranscript[i] = false
		}
	}

	// Pass 2: Emit all non-transcript files as extracted real attachments ready to archive.
	var outFiles []ShareStageFile
	for i, e := range entries {
		if isTranscript[i] {
			continue
		}
		outFiles = append(outFiles, ShareStageFile{
			Name: e.base,
			Data: e.content,
		})
	}

	joined := strings.TrimSpace(strings.Join(textParts, "\n\n"))
	if len(joined) > maxShareExtractedTextBytes {
		joined = strings.TrimSpace(joined[:maxShareExtractedTextBytes])
	}
	return shareZipExtracted{
		Text:  joined,
		Files: outFiles,
	}
}
