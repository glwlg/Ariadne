package workdocs

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxMCPOverwriteBytes = 100 << 20 // 100 MiB ceiling for controlled path / binary upload overwrite
	mcpUploadTTL         = 30 * time.Minute
	mcpUploadsSubdir     = "mcp_uploads"
)

var (
	reValidUploadID = regexp.MustCompile(`^up_[0-9a-f]{16}$`)
	reValidSHA256   = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

type stagedMCPUploadMeta struct {
	UploadID  string `json:"upload_id"`
	FileName  string `json:"filename,omitempty"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	CreatedAt int64  `json:"created_at"`
}

func (s *Service) mcpUploadsDir() string {
	return filepath.Join(s.storageDir, mcpUploadsSubdir)
}

// handleMCPUpload accepts authenticated raw binary or multipart file uploads for
// large document overwrites (`POST /mcp/upload`), returning an opaque `upload_id`
// and `sha256` to pass into `docs_overwrite_file` without inline Base64 encoding.
func (s *Service) handleMCPUpload(w http.ResponseWriter, r *http.Request) {
	remoteIP := remoteHostIP(r.RemoteAddr)
	fromRemote := remoteIP != "" && !isLoopbackIPString(remoteIP)

	s.mu.RLock()
	token := s.mcpConfig.Token
	allowLAN := s.mcpConfig.AllowLAN
	allowOverwrite := s.mcpConfig.AllowOverwrite
	s.mu.RUnlock()

	if !validateAndSetMCPCORS(w, r, allowLAN) {
		return
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if fromRemote && !allowLAN {
		writeJSONError(w, http.StatusForbidden, "forbidden: lan access disabled")
		return
	}
	if token != "" && !matchesBearerToken(r.Header.Get("Authorization"), token) {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !allowOverwrite {
		writeJSONError(w, http.StatusForbidden, "当前已关闭 Agent 整文件覆盖写入权限")
		return
	}

	s.pruneExpiredMCPUploads()

	r.Body = http.MaxBytesReader(w, r.Body, maxMCPOverwriteBytes+2<<20)
	var src io.Reader = r.Body
	fileName := strings.TrimSpace(r.URL.Query().Get("filename"))
	if fileName == "" {
		fileName = strings.TrimSpace(r.Header.Get("X-File-Name"))
	}

	if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" {
		if mediaType, _, err := mime.ParseMediaType(ct); err == nil && strings.HasPrefix(mediaType, "multipart/") {
			if err := r.ParseMultipartForm(8 << 20); err != nil {
				writeJSONError(w, http.StatusBadRequest, "解析 multipart 表单失败: "+err.Error())
				return
			}
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
			f, hdr, err := r.FormFile("file")
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "缺少 multipart 文件字段 file: "+err.Error())
				return
			}
			defer f.Close()
			src = f
			if fileName == "" && hdr != nil {
				fileName = strings.TrimSpace(hdr.Filename)
			}
		}
	}

	fileName = sanitizeUploadFileName(fileName)
	meta, err := s.stageMCPUpload(src, fileName)
	if err != nil {
		status := http.StatusBadRequest
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			status = http.StatusRequestEntityTooLarge
		}
		writeJSONError(w, status, err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":        true,
		"upload_id": meta.UploadID,
		"filename":  meta.FileName,
		"size":      meta.Size,
		"sha256":    meta.SHA256,
	})
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":    false,
		"error": msg,
	})
}

func sanitizeUploadFileName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	if name == "." || name == "/" || name == ".." {
		return ""
	}
	return name
}

func (s *Service) stageMCPUpload(r io.Reader, fileName string) (stagedMCPUploadMeta, error) {
	dir := s.mcpUploadsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return stagedMCPUploadMeta{}, fmt.Errorf("创建暂存目录失败: %w", err)
	}

	uploadID := "up_" + randomHex(8)
	tmpPath := filepath.Join(dir, uploadID+".tmp")
	binPath := filepath.Join(dir, uploadID+".bin")
	metaPath := filepath.Join(dir, uploadID+".json")

	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return stagedMCPUploadMeta{}, fmt.Errorf("创建暂存文件失败: %w", err)
	}

	hasher := sha256.New()
	limited := io.LimitReader(r, maxMCPOverwriteBytes+1)
	written, copyErr := io.Copy(io.MultiWriter(f, hasher), limited)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return stagedMCPUploadMeta{}, fmt.Errorf("写入暂存文件失败: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return stagedMCPUploadMeta{}, fmt.Errorf("关闭暂存文件失败: %w", closeErr)
	}
	if written == 0 {
		_ = os.Remove(tmpPath)
		return stagedMCPUploadMeta{}, errors.New("上传内容为空")
	}
	if written > maxMCPOverwriteBytes {
		_ = os.Remove(tmpPath)
		return stagedMCPUploadMeta{}, fmt.Errorf("上传文件超过大小上限（%d MB）", maxMCPOverwriteBytes>>20)
	}

	if err := os.Rename(tmpPath, binPath); err != nil {
		_ = os.Remove(tmpPath)
		return stagedMCPUploadMeta{}, fmt.Errorf("落盘暂存文件失败: %w", err)
	}

	meta := stagedMCPUploadMeta{
		UploadID:  uploadID,
		FileName:  fileName,
		Size:      written,
		SHA256:    hex.EncodeToString(hasher.Sum(nil)),
		CreatedAt: time.Now().Unix(),
	}
	if rawMeta, err := json.Marshal(meta); err == nil {
		_ = os.WriteFile(metaPath, rawMeta, 0o600)
	}
	return meta, nil
}

func (s *Service) readStagedMCPUpload(uploadID string) ([]byte, stagedMCPUploadMeta, error) {
	uploadID = strings.TrimSpace(uploadID)
	if !reValidUploadID.MatchString(uploadID) {
		return nil, stagedMCPUploadMeta{}, errors.New("无效的 upload_id 格式")
	}
	dir := s.mcpUploadsDir()
	binPath := filepath.Join(dir, uploadID+".bin")
	metaPath := filepath.Join(dir, uploadID+".json")

	info, err := os.Lstat(binPath)
	if err != nil {
		return nil, stagedMCPUploadMeta{}, errors.New("upload_id 不存在或已过期消费，请重新通过 POST /mcp/upload 上传")
	}
	if !info.Mode().IsRegular() {
		return nil, stagedMCPUploadMeta{}, errors.New("暂存上传文件状态异常")
	}
	if time.Since(info.ModTime()) > mcpUploadTTL {
		s.deleteStagedMCPUpload(uploadID)
		return nil, stagedMCPUploadMeta{}, errors.New("upload_id 已过期，请重新上传")
	}
	if info.Size() > maxMCPOverwriteBytes {
		return nil, stagedMCPUploadMeta{}, fmt.Errorf("上传文件超过大小上限（%d MB）", maxMCPOverwriteBytes>>20)
	}

	var meta stagedMCPUploadMeta
	if rawMeta, err := os.ReadFile(metaPath); err == nil {
		_ = json.Unmarshal(rawMeta, &meta)
	}
	data, err := os.ReadFile(binPath)
	if err != nil {
		return nil, stagedMCPUploadMeta{}, fmt.Errorf("读取暂存文件失败: %w", err)
	}
	if meta.UploadID == "" {
		meta.UploadID = uploadID
	}
	if meta.SHA256 == "" {
		sum := sha256.Sum256(data)
		meta.SHA256 = hex.EncodeToString(sum[:])
	}
	meta.Size = int64(len(data))
	return data, meta, nil
}

func (s *Service) deleteStagedMCPUpload(uploadID string) {
	uploadID = strings.TrimSpace(uploadID)
	if !reValidUploadID.MatchString(uploadID) {
		return
	}
	dir := s.mcpUploadsDir()
	_ = os.Remove(filepath.Join(dir, uploadID+".bin"))
	_ = os.Remove(filepath.Join(dir, uploadID+".json"))
}

func (s *Service) pruneExpiredMCPUploads() {
	dir := s.mcpUploadsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-mcpUploadTTL)
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

// resolveOverwriteTargetPath resolves the intended destination path & extension before
// reading any local source file, so extension & access guardrails can fail closed early.
func (s *Service) resolveOverwriteTargetPath(docID, workspaceID, relPath string) (string, error) {
	if docID != "" {
		doc, ok := s.GetDocument(docID)
		if !ok {
			return "", errors.New("未找到目标文档 doc_id")
		}
		if s.isPathExcluded(doc.WorkspaceID, doc.RelPath) {
			return "", errors.New("目标文档位于已排除目录，禁止写入")
		}
		return doc.FullPath, nil
	}
	var foundWS Workspace
	ok := false
	for _, ws := range s.Workspaces() {
		if ws.ID == workspaceID {
			foundWS = ws
			ok = true
			break
		}
	}
	if !ok {
		return "", errors.New("未找到目标工作区 workspace_id")
	}
	cleanRel := normalizeRelPath(relPath)
	if cleanRel == "" || strings.HasPrefix(cleanRel, "..") || filepath.IsAbs(relPath) {
		return "", errors.New("非法相对路径")
	}
	if s.isPathExcluded(foundWS.ID, cleanRel) {
		return "", errors.New("目标路径位于已排除目录，禁止写入")
	}
	joined := filepath.Join(foundWS.RootPath, filepath.FromSlash(cleanRel))
	absTarget, err := filepath.Abs(joined)
	if err != nil || !isPathInsideRoot(absTarget, foundWS.RootPath) {
		return "", errors.New("拒绝写入工作区范围外路径")
	}
	return absTarget, nil
}

// translateControlledSourcePath normalizes file:// URIs and WSL `/mnt/<drive>/...` paths
// on Windows so local/WSL2 Agents can hand off generated binary files directly.
func translateControlledSourcePath(raw string, isWindows bool) (string, bool) {
	p := strings.TrimSpace(raw)
	p = strings.Trim(p, `"'`)
	if strings.HasPrefix(strings.ToLower(p), "file://") {
		if u, err := url.Parse(p); err == nil && u.Path != "" {
			if unesc, err := url.PathUnescape(u.Path); err == nil {
				p = unesc
			} else {
				p = u.Path
			}
			if isWindows && len(p) >= 3 && p[0] == '/' && isASCIIAlpha(p[1]) && p[2] == ':' {
				p = p[1:]
			}
		}
	}
	if isWindows {
		// Map WSL mounted Windows drives: `/mnt/c/Users/...` -> `C:\Users\...`
		if len(p) >= 7 && strings.HasPrefix(strings.ToLower(p), "/mnt/") && isASCIIAlpha(p[5]) && p[6] == '/' {
			drive := strings.ToUpper(string(p[5]))
			rest := strings.ReplaceAll(p[7:], "/", `\`)
			return drive + `:\` + rest, false
		}
		// Detect unmapped WSL Linux-only path (e.g. `/tmp/foo.docx`, `/home/user/foo.docx`)
		if strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") {
			return p, true
		}
	}
	return p, false
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// readControlledSourceFile enforces Fail-Closed security guardrails on `source_file_path`
// so Agents can hand off large local generated files (.docx/.xlsx/.pptx/.pdf/.md) without
// inline Base64 corruption while preventing exfiltration of app vault/keys/denied folders.
func (s *Service) readControlledSourceFile(rawPath, targetPath string) ([]byte, string, error) {
	translated, isWSLInternal := translateControlledSourcePath(rawPath, runtime.GOOS == "windows")
	if translated == "" {
		return nil, "", errors.New("source_file_path 不能为空")
	}
	if isWSLInternal {
		return nil, "", errors.New("Windows 端无法直接读取 WSL Linux 内部路径（如 /tmp 或 /home），请先将文件写到 /mnt/<盘符>/... 目录，或调用 POST /mcp/upload 上传后传入 upload_id")
	}
	if !filepath.IsAbs(translated) {
		return nil, "", errors.New("source_file_path 必须是绝对路径")
	}
	cleanPath := filepath.Clean(translated)

	resolvedPath, err := filepath.EvalSymlinks(cleanPath)
	if err != nil {
		return nil, "", fmt.Errorf("无法访问 source_file_path: %w", err)
	}
	resolvedPath, err = filepath.Abs(resolvedPath)
	if err != nil {
		return nil, "", fmt.Errorf("解析 source_file_path 失败: %w", err)
	}

	info, err := os.Stat(resolvedPath)
	if err != nil {
		return nil, "", fmt.Errorf("读取 source_file_path 信息失败: %w", err)
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return nil, "", errors.New("source_file_path 必须是普通文件")
	}
	if info.Size() > maxMCPOverwriteBytes {
		return nil, "", fmt.Errorf("source_file_path 超过大小上限（%d MB）", maxMCPOverwriteBytes>>20)
	}
	if !isSafeOverwriteExtension(resolvedPath) {
		return nil, "", errors.New("安全护栏拒绝读取可执行或脚本类源文件")
	}
	if err := validateMatchingSourceExtension(resolvedPath, targetPath); err != nil {
		return nil, "", err
	}
	if err := s.validateSourcePathNotRestricted(resolvedPath); err != nil {
		return nil, "", err
	}

	data, err := os.ReadFile(resolvedPath)
	if err != nil {
		return nil, "", fmt.Errorf("读取 source_file_path 失败: %w", err)
	}
	if int64(len(data)) > maxMCPOverwriteBytes {
		return nil, "", fmt.Errorf("source_file_path 超过大小上限（%d MB）", maxMCPOverwriteBytes>>20)
	}
	return data, resolvedPath, nil
}

func canonicalExtensionGroup(ext string) string {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".markdown":
		return ".md"
	case ".htm":
		return ".html"
	case ".jpeg":
		return ".jpg"
	default:
		return strings.ToLower(strings.TrimSpace(ext))
	}
}

func validateMatchingSourceExtension(sourcePath, targetPath string) error {
	srcExt := canonicalExtensionGroup(filepath.Ext(sourcePath))
	tgtExt := canonicalExtensionGroup(filepath.Ext(targetPath))
	if srcExt == "" || tgtExt == "" {
		return errors.New("安全护栏要求源文件与目标文档均具备明确扩展名")
	}
	if srcExt != tgtExt {
		return fmt.Errorf("安全护栏拒绝跨类型覆盖：源文件扩展名 %s 与目标文档 %s 不一致", srcExt, tgtExt)
	}
	return nil
}

func (s *Service) validateSourcePathNotRestricted(resolvedPath string) error {
	// 1. Block Fancun / SafeDesk own storage directory (vault.kek, fancun.sqlite, snapshots, etc.)
	if s.storageDir != "" {
		storageAbs, _ := filepath.Abs(s.storageDir)
		storageReal := storageAbs
		if eval, err := filepath.EvalSymlinks(storageAbs); err == nil {
			storageReal = eval
		}
		if isPathInsideRootCI(resolvedPath, storageAbs) || isPathInsideRootCI(resolvedPath, storageReal) {
			return errors.New("安全护栏禁止读取 Fancun 应用内部数据目录中的文件")
		}
	}

	// 2. Block well-known credential / OS system directories and sensitive filenames.
	baseLower := strings.ToLower(filepath.Base(resolvedPath))
	switch baseLower {
	case "vault.kek", "fancun.sqlite", "fancun.sqlite-wal", "fancun.sqlite-shm",
		".env", "id_rsa", "id_ed25519", "id_ecdsa", "known_hosts", "authorized_keys",
		"credentials", "shadow", "passwd", "sam", "system":
		return errors.New("安全护栏禁止读取敏感凭证或系统文件")
	}

	blockedDirs := sensitiveSystemDirs()
	for _, dir := range blockedDirs {
		if dir != "" && isPathInsideRootCI(resolvedPath, dir) {
			return errors.New("安全护栏禁止读取系统或密钥目录中的文件")
		}
	}

	// 3. Block reading from any workspace directory marked AccessDeny.
	for _, ws := range s.Workspaces() {
		wsRoot := ws.RootPath
		if eval, err := filepath.EvalSymlinks(wsRoot); err == nil {
			wsRoot = eval
		}
		if isPathInsideRootCI(resolvedPath, ws.RootPath) || isPathInsideRootCI(resolvedPath, wsRoot) {
			rel, err := filepath.Rel(wsRoot, resolvedPath)
			if err != nil {
				rel, err = filepath.Rel(ws.RootPath, resolvedPath)
			}
			if err == nil {
				normRel := normalizeRelPath(rel)
				if s.isPathExcluded(ws.ID, normRel) {
					return errors.New("安全护栏禁止从已排除目录读取源文件")
				}
				if s.ResolveDirAccess(ws.ID, normRel) == AccessDeny {
					return errors.New("安全护栏禁止从隔离目录读取源文件")
				}
			}
		}
	}
	return nil
}

func sensitiveSystemDirs() []string {
	var dirs []string
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		dirs = append(dirs,
			filepath.Join(home, ".ssh"),
			filepath.Join(home, ".gnupg"),
			filepath.Join(home, ".aws"),
			filepath.Join(home, ".kube"),
			filepath.Join(home, ".config", "gcloud"),
		)
	}
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		dirs = append(dirs,
			filepath.Join(appData, "Fancun"),
			filepath.Join(appData, "FancunWorkDocs"),
		)
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(cfgDir) != "" {
		dirs = append(dirs,
			filepath.Join(cfgDir, "Fancun"),
			filepath.Join(cfgDir, "FancunWorkDocs"),
		)
	}
	if runtime.GOOS == "windows" {
		if winDir := strings.TrimSpace(os.Getenv("SystemRoot")); winDir != "" {
			dirs = append(dirs, winDir)
		} else {
			dirs = append(dirs, `C:\Windows`)
		}
	} else {
		dirs = append(dirs, "/etc", "/proc", "/sys", "/dev")
	}
	return dirs
}

func isPathInsideRootCI(target, root string) bool {
	if strings.TrimSpace(target) == "" || strings.TrimSpace(root) == "" {
		return false
	}
	absRoot, err1 := filepath.Abs(root)
	absTarget, err2 := filepath.Abs(target)
	if err1 != nil || err2 != nil {
		return false
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		absRoot = strings.ToLower(absRoot)
		absTarget = strings.ToLower(absTarget)
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func stripBase64Whitespace(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case ' ', '\t', '\r', '\n':
			continue
		default:
			b.WriteByte(raw[i])
		}
	}
	return b.String()
}

func verifyExpectedSHA256(payload []byte, expected string) (string, error) {
	sum := sha256.Sum256(payload)
	actual := hex.EncodeToString(sum[:])
	expected = strings.ToLower(strings.TrimSpace(expected))
	if expected == "" {
		return actual, nil
	}
	if !reValidSHA256.MatchString(expected) {
		return actual, errors.New("expected_sha256 格式无效（需为 64 位十六进制 SHA-256）")
	}
	if actual != expected {
		return actual, fmt.Errorf("字节校验失败（expected_sha256=%s，实际=%s），已拦截写入以防损坏目标文档", expected, actual)
	}
	return actual, nil
}

// validateOverwritePayloadIntegrity catches truncated/corrupted binary uploads or
// Base64 payloads before touching the target document.
func validateOverwritePayloadIntegrity(targetPath string, payload []byte) error {
	ext := strings.ToLower(filepath.Ext(targetPath))
	switch ext {
	case ".docx", ".xlsx", ".xlsm", ".pptx":
		if len(payload) == 0 {
			return errors.New("Office 二进制文件内容为空，已拦截写入")
		}
		zr, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
		if err != nil {
			return fmt.Errorf("Office 文件 ZIP 结构损坏（可能由传输截断导致），已拦截写入: %w", err)
		}
		hasOOXMLEntry := false
		for _, f := range zr.File {
			n := strings.ToLower(normalizeOOXMLZipName(f.Name))
			if n == "[content_types].xml" ||
				strings.HasPrefix(n, "word/") ||
				strings.HasPrefix(n, "xl/") ||
				strings.HasPrefix(n, "ppt/") ||
				strings.HasPrefix(n, "_rels/") {
				hasOOXMLEntry = true
				break
			}
		}
		if !hasOOXMLEntry {
			return errors.New("无效的 Office OOXML 压缩包（未发现标准文档结构），已拦截写入")
		}
	case ".xmind":
		if len(payload) == 0 {
			return errors.New("XMind 文件内容为空，已拦截写入")
		}
		if _, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload))); err != nil {
			return fmt.Errorf("XMind ZIP 结构损坏，已拦截写入: %w", err)
		}
	case ".pdf":
		if len(payload) < 5 || !bytes.HasPrefix(payload, []byte("%PDF-")) {
			return errors.New("无效的 PDF 文件头（缺少 %PDF- 标识），已拦截写入")
		}
	}
	return nil
}

func payloadShouldBeBinary(targetPath string, payload []byte) bool {
	ext := strings.ToLower(filepath.Ext(targetPath))
	if isUTF8TextExtension(ext) && utf8.Valid(payload) {
		return false
	}
	return true
}

func (s *Service) mcpUploadEndpoint() string {
	st := s.MCPStatus()
	base := st.Endpoint
	if st.AllowLAN && strings.TrimSpace(st.LANEndpoint) != "" {
		base = strings.TrimSpace(st.LANEndpoint)
	}
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return "http://127.0.0.1:18765/mcp/upload"
	}
	if strings.HasSuffix(base, "/mcp") {
		return base + "/upload"
	}
	return base + "/mcp/upload"
}
