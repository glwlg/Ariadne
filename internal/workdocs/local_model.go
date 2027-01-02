package workdocs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// LocalModelConfig controls the optional on-device AstrLink Guard NER model.
type LocalModelConfig struct {
	Enabled   bool    `json:"enabled"`   // Real-time fallback redaction inside RedactText / MCP docs_read
	Threshold float64 `json:"threshold"` // Confidence threshold (0.50..0.95, default 0.80)
}

func DefaultLocalModelConfig() LocalModelConfig {
	return LocalModelConfig{
		Enabled:   false,
		Threshold: 0.80,
	}
}

// LocalModelStatus reports installation, download, and runtime status of AstrLink Guard.
type LocalModelStatus struct {
	ModelID          string  `json:"modelId"`
	ModelName        string  `json:"modelName"`
	ModelDir         string  `json:"modelDir"`
	ModelInstalled   bool    `json:"modelInstalled"`
	RuntimeInstalled bool    `json:"runtimeInstalled"`
	Ready            bool    `json:"ready"`
	Loaded           bool    `json:"loaded"`
	Enabled          bool    `json:"enabled"`
	Threshold        float64 `json:"threshold"`
	ModelSizeBytes   int64   `json:"modelSizeBytes"`
	RuntimeVersion   string  `json:"runtimeVersion,omitempty"`
	Downloading      bool    `json:"downloading"`
	DownloadStage    string  `json:"downloadStage,omitempty"`
	DownloadProgress float64 `json:"downloadProgress"`
	DownloadBytes    int64   `json:"downloadBytes"`
	TotalBytes       int64   `json:"totalBytes"`
	LastError        string  `json:"lastError,omitempty"`
}

// LocalModelFinding is a deduplicated entity candidate returned by Smart Scan.
type LocalModelFinding struct {
	Plaintext          string            `json:"plaintext"`
	Label              string            `json:"label"`
	LabelCN            string            `json:"labelCn"`
	Category           RedactionCategory `json:"category"`
	Rehydratable       bool              `json:"rehydratable"`
	Score              float64           `json:"score"`
	Occurrences        int               `json:"occurrences"`
	Context            string            `json:"context"`
	AlreadyInDict      bool              `json:"alreadyInDict"`
	SuggestedGroupBase string            `json:"suggestedGroupBase,omitempty"`
	SuggestedGroupName string            `json:"suggestedGroupName,omitempty"`
}

type localNERBackend interface {
	Run(inputIDs, attentionMask, tokenTypeIDs []int64) (logits []float32, numLabels int, err error)
	Close() error
}

type astrLinkModelFileSpec struct {
	Name   string
	Size   int64
	SHA256 string
}

// Pinned official QuantumNous/astrlink-guard INT8 release files (Apache-2.0).
var astrLinkGuardFiles = []astrLinkModelFileSpec{
	{
		Name:   "config.json",
		Size:   1804,
		SHA256: "2c20003590d642e273c03c4c7c82d9849fa75f64bf29a71ec0a0c9a20ba4a150",
	},
	{
		Name:   "labels.json",
		Size:   768,
		SHA256: "1a81b6cdcedbc8481b956109df303a84fbbef84cc2229bf3a26c80237dc1f120",
	},
	{
		Name:   "tokenizer.json",
		Size:   1502881,
		SHA256: "0cf3b235ef125658015a6c8026a5fe6f28088bf825101a990ec18a10200feef4",
	},
	{
		Name:   "model_int8.onnx",
		Size:   330781,
		SHA256: "0a070d3113615e33ba3b84d6bd486f663a377c04c4b056e7381732179f51832a",
	},
	{
		Name:   "model_int8.onnx_data",
		Size:   37124608,
		SHA256: "0ba34216ceead01e0ae2dfd8e46d52b67e7aee80b04f722d9b758613a91c0067",
	},
}

var astrLinkMirrorBases = []string{
	"https://hf-mirror.com/QuantumNous/astrlink-guard/resolve/main/int8/",
	"https://huggingface.co/QuantumNous/astrlink-guard/resolve/main/int8/",
}

type localModelCacheEntry struct {
	spans []LocalModelSpan
	at    int64
}

type localModelManager struct {
	mu       sync.Mutex
	beMu     sync.RWMutex // protects ORT backend across concurrent Detect/Run vs Unload/Close
	modelDir string
	onChange func()

	// Loaded inference assets (nil when unloaded -> 0 MB RAM)
	tok            *unigramTokenizer
	labels         *labelTable
	backend        localNERBackend
	runtimeVersion string
	backendFactory func(modelDir, modelPath string) (localNERBackend, string, error)

	// Download state
	downloading      bool
	downloadCancel   context.CancelFunc
	downloadStage    string
	downloadProgress float64
	downloadBytes    int64
	totalBytes       int64
	lastError        string

	// Inference result cache keyed by sha256(text) + quantized threshold
	cache map[string]localModelCacheEntry
}

func newLocalModelManager(storageDir string, onChange func()) *localModelManager {
	return &localModelManager{
		modelDir:       filepath.Join(storageDir, "models", "astrlink-guard"),
		onChange:       onChange,
		backendFactory: openPlatformORTBackend,
		cache:          make(map[string]localModelCacheEntry),
	}
}

func (m *localModelManager) notify() {
	if m.onChange != nil {
		m.onChange()
	}
}

func (m *localModelManager) modelFilesPresent() (installed bool, totalSize int64) {
	for _, spec := range astrLinkGuardFiles {
		info, err := os.Stat(filepath.Join(m.modelDir, spec.Name))
		if err != nil || info.IsDir() || info.Size() == 0 {
			return false, totalSize
		}
		totalSize += info.Size()
	}
	return true, totalSize
}

func (m *localModelManager) Status(cfg LocalModelConfig) LocalModelStatus {
	m.mu.Lock()
	defer m.mu.Unlock()

	modelOK, modelSize := m.modelFilesPresent()
	rtVer := m.runtimeVersion
	rtOK := m.backend != nil
	if !rtOK {
		if _, v, ok := probeLocalORTRuntime(m.modelDir); ok {
			rtOK = true
			rtVer = v
		}
	}
	if libName := platformORTLibFilename(); libName != "" {
		if rtInfo, err := os.Stat(filepath.Join(m.modelDir, libName)); err == nil && !rtInfo.IsDir() {
			modelSize += rtInfo.Size()
		}
	}
	return LocalModelStatus{
		ModelID:          "astrlink-guard",
		ModelName:        "AstrLink Guard (INT8 中英文)",
		ModelDir:         m.modelDir,
		ModelInstalled:   modelOK,
		RuntimeInstalled: rtOK,
		Ready:            modelOK && rtOK,
		Loaded:           m.backend != nil && m.tok != nil && m.labels != nil,
		Enabled:          cfg.Enabled,
		Threshold:        clampModelThreshold(cfg.Threshold),
		ModelSizeBytes:   modelSize,
		RuntimeVersion:   rtVer,
		Downloading:      m.downloading,
		DownloadStage:    m.downloadStage,
		DownloadProgress: m.downloadProgress,
		DownloadBytes:    m.downloadBytes,
		TotalBytes:       m.totalBytes,
		LastError:        m.lastError,
	}
}

func clampModelThreshold(v float64) float64 {
	if v <= 0 {
		return 0.80
	}
	if v < 0.50 {
		return 0.50
	}
	if v > 0.95 {
		return 0.95
	}
	return v
}

// ensureLoaded lazily loads tokenizer, label map, and ONNX session on first inference.
func (m *localModelManager) ensureLoaded() (*unigramTokenizer, *labelTable, localNERBackend, error) {
	m.mu.Lock()
	if m.tok != nil && m.labels != nil && m.backend != nil {
		tok, lbl, be := m.tok, m.labels, m.backend
		m.mu.Unlock()
		return tok, lbl, be, nil
	}
	modelDir := m.modelDir
	factory := m.backendFactory
	m.mu.Unlock()

	if ok, _ := m.modelFilesPresent(); !ok {
		return nil, nil, nil, errors.New("尚未下载本地脱敏模型 AstrLink Guard")
	}

	tok, err := loadUnigramTokenizerFile(filepath.Join(modelDir, "tokenizer.json"))
	if err != nil {
		m.setError("加载分词器失败: " + err.Error())
		return nil, nil, nil, err
	}
	lbl, err := loadLabelTableFile(filepath.Join(modelDir, "labels.json"))
	if err != nil {
		m.setError("加载标签配置失败: " + err.Error())
		return nil, nil, nil, err
	}
	if factory == nil {
		return nil, nil, nil, errors.New("模型推理后端未配置")
	}
	be, rtVer, err := factory(modelDir, filepath.Join(modelDir, "model_int8.onnx"))
	if err != nil {
		m.setError("加载本地模型失败: " + err.Error())
		return nil, nil, nil, err
	}

	m.mu.Lock()
	// Close any rival session created concurrently
	if m.backend != nil {
		m.mu.Unlock()
		_ = be.Close()
		m.mu.Lock()
		tok2, lbl2, be2 := m.tok, m.labels, m.backend
		m.mu.Unlock()
		return tok2, lbl2, be2, nil
	}
	m.tok = tok
	m.labels = lbl
	m.backend = be
	m.runtimeVersion = rtVer
	m.lastError = ""
	m.mu.Unlock()
	m.notify()
	return tok, lbl, be, nil
}

func (m *localModelManager) setError(msg string) {
	m.mu.Lock()
	m.lastError = msg
	m.mu.Unlock()
	m.notify()
}

// Unload releases the loaded ONNX session and tokenizer immediately so idle RAM drops to zero.
func (m *localModelManager) Unload() {
	m.beMu.Lock()
	m.mu.Lock()
	be := m.backend
	m.backend = nil
	m.tok = nil
	m.labels = nil
	m.cache = make(map[string]localModelCacheEntry)
	m.mu.Unlock()
	if be != nil {
		_ = be.Close()
	}
	m.beMu.Unlock()
	m.notify()
}

func (m *localModelManager) Close() {
	m.mu.Lock()
	cancel := m.downloadCancel
	m.downloadCancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.Unload()
}

// Detect runs cached local NER detection over input UTF-8 text.
func (m *localModelManager) Detect(input string, threshold float64, maxWindows int) ([]LocalModelSpan, error) {
	if strings.TrimSpace(input) == "" {
		return nil, nil
	}
	threshold = clampModelThreshold(threshold)
	keySum := sha256.Sum256([]byte(fmt.Sprintf("%.2f|%d|%s", threshold, maxWindows, input)))
	cacheKey := hex.EncodeToString(keySum[:16])

	m.mu.Lock()
	if ent, ok := m.cache[cacheKey]; ok {
		out := append([]LocalModelSpan(nil), ent.spans...)
		m.mu.Unlock()
		return out, nil
	}
	m.mu.Unlock()

	if _, _, _, err := m.ensureLoaded(); err != nil {
		return nil, err
	}

	m.beMu.RLock()
	m.mu.Lock()
	tok, lbl, be := m.tok, m.labels, m.backend
	m.mu.Unlock()
	if tok == nil || lbl == nil || be == nil {
		m.beMu.RUnlock()
		return nil, errors.New("本地脱敏模型已卸载")
	}

	encoded := tok.encode(input)
	if len(encoded) == 0 {
		m.beMu.RUnlock()
		return nil, nil
	}
	windows := tok.buildWindows(encoded, 512, 128, maxWindows)
	var allSpans []LocalModelSpan
	for _, w := range windows {
		logits, numLabels, err := be.Run(w.inputIDs, w.attentionMask, w.tokenTypeIDs)
		if err != nil {
			m.beMu.RUnlock()
			return nil, err
		}
		spans := decodeWindowBIO(input, w, logits, numLabels, lbl, threshold)
		allSpans = append(allSpans, spans...)
	}
	m.beMu.RUnlock()
	merged := mergeOverlappingModelSpans(allSpans)

	m.mu.Lock()
	if len(m.cache) >= 256 {
		// Evict oldest half
		type kv struct {
			k  string
			at int64
		}
		items := make([]kv, 0, len(m.cache))
		for k, v := range m.cache {
			items = append(items, kv{k: k, at: v.at})
		}
		sort.Slice(items, func(i, j int) bool { return items[i].at < items[j].at })
		for i := 0; i < len(items)/2; i++ {
			delete(m.cache, items[i].k)
		}
	}
	m.cache[cacheKey] = localModelCacheEntry{
		spans: append([]LocalModelSpan(nil), merged...),
		at:    time.Now().UnixNano(),
	}
	m.mu.Unlock()

	return merged, nil
}

// StartDownload asynchronously fetches AstrLink Guard INT8 weights + (if needed on Windows) onnxruntime.dll.
func (m *localModelManager) StartDownload() error {
	m.mu.Lock()
	if m.downloading {
		m.mu.Unlock()
		return errors.New("正在下载本地模型，请稍候")
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.downloading = true
	m.downloadCancel = cancel
	m.downloadStage = "准备下载 AstrLink Guard (INT8)…"
	m.downloadProgress = 0
	m.downloadBytes = 0
	m.totalBytes = 0
	m.lastError = ""
	m.mu.Unlock()
	m.notify()

	go func() {
		err := m.runDownload(ctx)
		m.mu.Lock()
		m.downloading = false
		m.downloadCancel = nil
		if err != nil {
			m.lastError = err.Error()
			m.downloadStage = ""
		} else {
			m.lastError = ""
			m.downloadProgress = 1
			m.downloadStage = "下载完成，已就绪"
		}
		m.mu.Unlock()
		m.notify()
	}()
	return nil
}

func (m *localModelManager) CancelDownload() {
	m.mu.Lock()
	cancel := m.downloadCancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *localModelManager) runDownload(ctx context.Context) error {
	if err := os.MkdirAll(m.modelDir, 0o755); err != nil {
		return fmt.Errorf("创建模型目录失败: %w", err)
	}

	var expectedTotal int64
	for _, spec := range astrLinkGuardFiles {
		expectedTotal += spec.Size
	}
	needsORT := platformNeedsORTDownload(m.modelDir)
	if needsORT {
		expectedTotal += 16 << 20 // ~16 MB archive estimate
	}

	m.mu.Lock()
	m.totalBytes = expectedTotal
	m.mu.Unlock()

	client := &http.Client{Timeout: 0}
	var doneBefore int64

	for _, spec := range astrLinkGuardFiles {
		dstPath := filepath.Join(m.modelDir, spec.Name)
		if fileMatchesSHA256(dstPath, spec.SHA256) {
			doneBefore += spec.Size
			m.updateProgress(fmt.Sprintf("已校验 %s", spec.Name), doneBefore, expectedTotal)
			continue
		}
		var lastErr error
		downloaded := false
		for _, baseURL := range astrLinkMirrorBases {
			if ctx.Err() != nil {
				return errors.New("已取消模型下载")
			}
			m.updateProgress(fmt.Sprintf("正在下载 %s…", spec.Name), doneBefore, expectedTotal)
			err := downloadFileWithProgress(ctx, client, baseURL+spec.Name, dstPath, spec.SHA256, func(cur int64) {
				m.updateProgress(fmt.Sprintf("正在下载 %s…", spec.Name), doneBefore+cur, expectedTotal)
			})
			if err == nil {
				downloaded = true
				break
			}
			lastErr = err
		}
		if !downloaded {
			return fmt.Errorf("下载 %s 失败: %v", spec.Name, lastErr)
		}
		doneBefore += spec.Size
	}

	if needsORT {
		if err := m.downloadPlatformORTRuntime(ctx, client, doneBefore, expectedTotal); err != nil {
			return err
		}
	}

	return nil
}

func (m *localModelManager) downloadPlatformORTRuntime(ctx context.Context, client *http.Client, doneBefore, expectedTotal int64) error {
	urls := platformORTDownloadCandidates()
	libName := platformORTLibFilename()
	if len(urls) == 0 || libName == "" {
		return nil
	}
	tmpPkg := filepath.Join(m.modelDir, "onnxruntime_pkg.part")
	defer os.Remove(tmpPkg)

	var lastErr error
	var downloadedURL string
	for _, u := range urls {
		if ctx.Err() != nil {
			return errors.New("已取消下载")
		}
		m.updateProgress("正在下载 ONNX Runtime 推理引擎…", doneBefore, expectedTotal)
		if err := downloadFileWithProgress(ctx, client, u, tmpPkg, "", func(cur int64) {
			m.updateProgress("正在下载 ONNX Runtime 推理引擎…", doneBefore+cur, expectedTotal)
		}); err == nil {
			downloadedURL = u
			break
		} else {
			lastErr = err
		}
	}
	if downloadedURL == "" {
		return fmt.Errorf("下载 ONNX Runtime 失败: %v", lastErr)
	}

	m.updateProgress("正在解压 ONNX Runtime…", expectedTotal, expectedTotal)
	dstLib := filepath.Join(m.modelDir, libName)
	return extractORTLibraryFromArchive(tmpPkg, downloadedURL, dstLib, libName, platformORTArchHints())
}

func (m *localModelManager) updateProgress(stage string, done, total int64) {
	prog := 0.0
	if total > 0 {
		prog = float64(done) / float64(total)
		if prog > 0.99 && done < total {
			prog = 0.99
		}
		if prog > 1 {
			prog = 1
		}
	}
	m.mu.Lock()
	changed := m.downloadStage != stage || (prog-m.downloadProgress >= 0.01) || done >= total
	m.downloadStage = stage
	m.downloadBytes = done
	if total > 0 {
		m.totalBytes = total
	}
	m.downloadProgress = prog
	m.mu.Unlock()
	if changed {
		m.notify()
	}
}

// ImportModelDir copies required AstrLink Guard files (and optional onnxruntime.dll) from a local directory.
func (m *localModelManager) ImportModelDir(srcDir string) error {
	srcDir = strings.TrimSpace(srcDir)
	if srcDir == "" {
		return errors.New("请选择模型所在文件夹")
	}
	// Accept either the int8/ folder directly or its parent repo folder
	if _, err := os.Stat(filepath.Join(srcDir, "model_int8.onnx")); err != nil {
		if _, subErr := os.Stat(filepath.Join(srcDir, "int8", "model_int8.onnx")); subErr == nil {
			srcDir = filepath.Join(srcDir, "int8")
		}
	}
	for _, spec := range astrLinkGuardFiles {
		if _, err := os.Stat(filepath.Join(srcDir, spec.Name)); err != nil {
			return fmt.Errorf("所选目录缺少必需文件 %s", spec.Name)
		}
	}
	m.Unload()
	if err := os.MkdirAll(m.modelDir, 0o755); err != nil {
		return err
	}
	for _, spec := range astrLinkGuardFiles {
		if err := copyFileAtomic(filepath.Join(srcDir, spec.Name), filepath.Join(m.modelDir, spec.Name)); err != nil {
			return err
		}
	}
	if libName := platformORTLibFilename(); libName != "" {
		if _, err := os.Stat(filepath.Join(srcDir, libName)); err == nil {
			_ = copyFileAtomic(filepath.Join(srcDir, libName), filepath.Join(m.modelDir, libName))
		}
	}
	m.mu.Lock()
	m.lastError = ""
	m.mu.Unlock()
	m.notify()
	return nil
}

// DeleteModel unloads the session and removes all downloaded model weights from disk.
func (m *localModelManager) DeleteModel() error {
	m.CancelDownload()
	m.Unload()
	var firstDelErr error
	for _, spec := range astrLinkGuardFiles {
		p := filepath.Join(m.modelDir, spec.Name)
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) && firstDelErr == nil {
			firstDelErr = err
		}
	}
	// Best-effort remove platform ONNX Runtime library and directory; on Windows a mapped DLL stays locked until process exit.
	if libName := platformORTLibFilename(); libName != "" {
		_ = os.Remove(filepath.Join(m.modelDir, libName))
	}
	_ = os.Remove(m.modelDir)
	m.mu.Lock()
	m.runtimeVersion = ""
	m.lastError = ""
	m.downloadProgress = 0
	m.downloadStage = ""
	m.mu.Unlock()
	m.notify()
	return firstDelErr
}

func fileMatchesSHA256(path, wantHex string) bool {
	if wantHex == "" {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false
	}
	return strings.EqualFold(hex.EncodeToString(h.Sum(nil)), wantHex)
}

func downloadFileWithProgress(ctx context.Context, client *http.Client, rawURL, dstPath, wantSHA256 string, onBytes func(int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Fancun-WorkDocs/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	tmpPath := dstPath + ".part"
	out, err := os.Create(tmpPath)
	if err != nil {
		return err
	}
	h := sha256.New()
	buf := make([]byte, 64*1024)
	var written int64
	lastReport := time.Now()
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				_ = out.Close()
				_ = os.Remove(tmpPath)
				return wErr
			}
			_, _ = h.Write(buf[:n])
			written += int64(n)
			if onBytes != nil && time.Since(lastReport) >= 120*time.Millisecond {
				onBytes(written)
				lastReport = time.Now()
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			_ = out.Close()
			_ = os.Remove(tmpPath)
			return rErr
		}
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if onBytes != nil {
		onBytes(written)
	}
	if wantSHA256 != "" {
		got := hex.EncodeToString(h.Sum(nil))
		if !strings.EqualFold(got, wantSHA256) {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("校验和不一致 (%s)", filepath.Base(dstPath))
		}
	}
	return os.Rename(tmpPath, dstPath)
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

func extractSnippetAround(input string, start, end int, radiusRunes int) string {
	if start < 0 {
		start = 0
	}
	if end > len(input) {
		end = len(input)
	}
	left := start
	for r := 0; r < radiusRunes && left > 0; r++ {
		_, sz := utf8.DecodeLastRuneInString(input[:left])
		if sz <= 0 {
			break
		}
		left -= sz
	}
	right := end
	for r := 0; r < radiusRunes && right < len(input); r++ {
		_, sz := utf8.DecodeRuneInString(input[right:])
		if sz <= 0 {
			break
		}
		right += sz
	}
	snip := strings.Join(strings.Fields(input[left:right]), " ")
	if left > 0 {
		snip = "…" + snip
	}
	if right < len(input) {
		snip = snip + "…"
	}
	return snip
}

// -----------------------------------------------------------------------------
// Service Integration: Local Model Lifecycle, Real-Time Fallback & Smart Scan
// -----------------------------------------------------------------------------

func (s *Service) LocalModelConfig() LocalModelConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cfg := s.localModelCfg
	cfg.Threshold = clampModelThreshold(cfg.Threshold)
	return cfg
}

func (s *Service) LocalModelStatus() LocalModelStatus {
	cfg := s.LocalModelConfig()
	if s.localModel == nil {
		return LocalModelStatus{
			ModelID:   "astrlink-guard",
			ModelName: "AstrLink Guard (INT8 中英文)",
			Enabled:   cfg.Enabled,
			Threshold: cfg.Threshold,
		}
	}
	return s.localModel.Status(cfg)
}

func (s *Service) UpdateLocalModelConfig(cfg LocalModelConfig) error {
	cfg.Threshold = clampModelThreshold(cfg.Threshold)
	s.mu.Lock()
	prevEnabled := s.localModelCfg.Enabled
	s.localModelCfg = cfg
	s.mu.Unlock()

	if prevEnabled && !cfg.Enabled && s.localModel != nil {
		// Reclaim session RAM immediately when real-time detection is turned off.
		s.localModel.Unload()
	}
	err := s.persistConfigValue("local_model_config", cfg)
	s.notifyChange()
	return err
}

func (s *Service) DownloadLocalModel() error {
	if s.localModel == nil {
		return errors.New("本地模型管理器未初始化")
	}
	return s.localModel.StartDownload()
}

func (s *Service) CancelLocalModelDownload() {
	if s.localModel != nil {
		s.localModel.CancelDownload()
	}
}

func (s *Service) ImportLocalModelDir(srcDir string) error {
	if s.localModel == nil {
		return errors.New("本地模型管理器未初始化")
	}
	return s.localModel.ImportModelDir(srcDir)
}

func (s *Service) DeleteLocalModel() error {
	if s.localModel == nil {
		return nil
	}
	if err := s.localModel.DeleteModel(); err != nil {
		return err
	}
	cfg := s.LocalModelConfig()
	if cfg.Enabled {
		cfg.Enabled = false
		_ = s.UpdateLocalModelConfig(cfg)
	}
	return nil
}

// ScanTextWithLocalModel runs AstrLink Guard over input text and returns deduplicated
// entity candidates sorted by uncatalogued-first, confidence descending, and frequency.
func (s *Service) ScanTextWithLocalModel(input string, threshold float64) ([]LocalModelFinding, error) {
	if s.localModel == nil {
		return nil, errors.New("本地模型管理器未初始化")
	}
	if threshold <= 0 {
		threshold = s.LocalModelConfig().Threshold
	}
	threshold = clampModelThreshold(threshold)
	spans, err := s.localModel.Detect(input, threshold, 128)
	if err != nil {
		return nil, err
	}
	if len(spans) == 0 {
		return nil, nil
	}

	s.mu.RLock()
	rules := s.rules
	existing := make([]RedactionEntry, len(s.dictEntries))
	copy(existing, s.dictEntries)
	s.mu.RUnlock()

	existingPlain := make(map[string]bool, len(existing))
	for _, e := range existing {
		existingPlain[strings.TrimSpace(e.Plaintext)] = true
	}

	type aggKey struct {
		plain string
		cat   RedactionCategory
	}
	byKey := make(map[aggKey]*LocalModelFinding)
	for _, sp := range spans {
		// Skip entities already handled automatically by enabled built-in regex rules
		// (so manual Smart Scan never floods the user with individual IPs/phones/emails).
		if (sp.Label == "ip_address" && rules.IP) ||
			(sp.Label == "phone" && rules.Phone) ||
			(sp.Label == "email" && rules.Email) {
			continue
		}
		pt := strings.TrimSpace(sp.Text)
		if pt == "" {
			continue
		}
		k := aggKey{plain: pt, cat: sp.Category}
		if cur, ok := byKey[k]; ok {
			cur.Occurrences++
			if sp.Score > cur.Score {
				cur.Score = sp.Score
				cur.Label = sp.Label
				cur.LabelCN = sp.LabelCN
				cur.Context = extractSnippetAround(input, sp.Start, sp.End, 18)
			}
			continue
		}
		f := &LocalModelFinding{
			Plaintext:     pt,
			Label:         sp.Label,
			LabelCN:       sp.LabelCN,
			Category:      sp.Category,
			Rehydratable:  sp.Rehydratable,
			Score:         sp.Score,
			Occurrences:   1,
			Context:       extractSnippetAround(input, sp.Start, sp.End, 18),
			AlreadyInDict: existingPlain[pt],
		}
		// Suggest existing same-category sensitive word group if substring-related.
		if sp.Category != CatSecret && len([]rune(pt)) >= 2 {
			ptLow := strings.ToLower(pt)
			for _, e := range existing {
				if e.Category != sp.Category || e.GroupKey == "" {
					continue
				}
				eLow := strings.ToLower(strings.TrimSpace(e.Plaintext))
				if len([]rune(eLow)) >= 2 && eLow != ptLow && (strings.Contains(ptLow, eLow) || strings.Contains(eLow, ptLow)) {
					f.SuggestedGroupBase = e.GroupKey
					f.SuggestedGroupName = e.Plaintext
					break
				}
			}
		}
		byKey[k] = f
	}

	out := make([]LocalModelFinding, 0, len(byKey))
	for _, f := range byKey {
		out = append(out, *f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AlreadyInDict != out[j].AlreadyInDict {
			return !out[i].AlreadyInDict
		}
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].Occurrences != out[j].Occurrences {
			return out[i].Occurrences > out[j].Occurrences
		}
		return out[i].Plaintext < out[j].Plaintext
	})
	return out, nil
}

// ScanDocumentWithLocalModel scans a document's extracted text with AstrLink Guard
// to discover uncatalogued PII, names, addresses, accounts, and credentials.
func (s *Service) ScanDocumentWithLocalModel(docID string, threshold float64) ([]LocalModelFinding, error) {
	doc, ok := s.GetDocument(strings.TrimSpace(docID))
	if !ok {
		return nil, errors.New("文档不存在")
	}
	if doc.CloudOnly {
		return nil, errors.New("纯云端文件请先同步到本地后再扫描")
	}
	text := doc.ExtractedText
	if strings.TrimSpace(text) == "" && doc.FullPath != "" {
		extDoc := ExtractDocumentContent(doc.FullPath, doc.Kind)
		text = extDoc.Text
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	return s.ScanTextWithLocalModel(text, threshold)
}
