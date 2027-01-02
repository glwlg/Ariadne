package workdocs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// RedactCopyResult summarizes one batch of files redacted and placed on the OS file clipboard.
type RedactCopyResult struct {
	StagedPaths      []string           `json:"stagedPaths"`
	Reports          []FileRedactReport `json:"reports"`
	TotalHits        int                `json:"totalHits"`
	TotalScrubbed    int                `json:"totalScrubbed"`
	SkippedOrBlocked []string           `json:"skippedOrBlocked,omitempty"`
}

// CopyRedactedFilesToClipboard redacts one or more local files into an auto-pruned
// staging directory (`clipboard_stage/<batch>/`) with redacted filenames, metadata scrubbing,
// and Post-Redaction Audit, then writes them to the OS file clipboard (`CF_HDROP` on Windows /
// `NSPasteboard` on macOS) so the user can immediately press Ctrl+V / Cmd+V in any browser AI.
func (s *Service) CopyRedactedFilesToClipboard(srcPaths []string, channel string) (RedactCopyResult, error) {
	return s.CopyRedactedFilesToClipboardWithProgress(srcPaths, channel, nil)
}

// CopyRedactedFilesToClipboardWithProgress is CopyRedactedFilesToClipboard with real-time progress reporting.
func (s *Service) CopyRedactedFilesToClipboardWithProgress(srcPaths []string, channel string, onProgress RedactProgressFunc) (RedactCopyResult, error) {
	if len(srcPaths) == 0 {
		return RedactCopyResult{}, errors.New("未指定需要脱敏的文件")
	}
	if strings.TrimSpace(channel) == "" {
		channel = "right_click"
	}
	stageRoot := filepath.Join(s.storageDir, "clipboard_stage")
	batchDir := filepath.Join(stageRoot, fmt.Sprintf("%d_%s", time.Now().UnixMilli(), randomHex(3)))
	if err := os.MkdirAll(batchDir, 0o755); err != nil {
		return RedactCopyResult{}, err
	}

	validPaths := make([]string, 0, len(srcPaths))
	for _, raw := range srcPaths {
		if p := strings.TrimSpace(raw); p != "" {
			validPaths = append(validPaths, p)
		}
	}

	res := RedactCopyResult{}
	var firstErr error
	totalFiles := len(validPaths)
	for idx, p := range validPaths {
		var fileCB RedactProgressFunc
		if onProgress != nil {
			basePct := float32(idx) * 95.0 / float32(max(1, totalFiles))
			spanPct := 95.0 / float32(max(1, totalFiles))
			filePrefix := ""
			if totalFiles > 1 {
				filePrefix = fmt.Sprintf("[%d/%d] ", idx+1, totalFiles)
			}
			fileCB = func(ev RedactProgress) {
				onProgress(RedactProgress{
					Stage:   filePrefix + ev.Stage,
					Detail:  ev.Detail,
					Percent: basePct + (ev.Percent/100.0)*spanPct,
				})
			}
		}
		rep, err := s.RedactFileToPathWithProgress(p, batchDir, "", channel, fileCB)
		if err != nil {
			res.SkippedOrBlocked = append(res.SkippedOrBlocked, fmt.Sprintf("%s: %v", filepath.Base(p), err))
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		res.StagedPaths = append(res.StagedPaths, rep.OutputPath)
		res.Reports = append(res.Reports, rep)
		res.TotalHits += rep.HitTotal
		res.TotalScrubbed += rep.ScrubbedMetadata
	}

	if len(res.StagedPaths) == 0 {
		_ = os.RemoveAll(batchDir)
		if firstErr != nil {
			return res, firstErr
		}
		return res, errors.New("没有可安全脱敏的文件")
	}

	emitRedactProgress(onProgress, "正在写入系统剪贴板", "马上就绪，可直接 Ctrl+V 上传", 98)
	if err := WriteFilesToSystemClipboard(res.StagedPaths); err != nil {
		return res, fmt.Errorf("写入系统文件剪贴板失败: %w", err)
	}
	pruneClipboardStage(stageRoot, 24*time.Hour, 30)
	return res, nil
}

// FormatReceiptSummary returns a concise user-facing safety receipt message (zero plaintext).
func (r RedactCopyResult) FormatReceiptSummary() string {
	n := len(r.StagedPaths)
	metaNote := ""
	if r.TotalScrubbed > 0 {
		metaNote = fmt.Sprintf(" · 洗白 %d 项元数据", r.TotalScrubbed)
	}
	if n == 1 {
		return fmt.Sprintf("已脱敏 %d 处%s · 二次回扫通过 · 直接 Ctrl+V 上传", r.TotalHits, metaNote)
	}
	return fmt.Sprintf("已脱敏 %d 份文件（共 %d 处%s）· 直接 Ctrl+V 上传", n, r.TotalHits, metaNote)
}

func pruneClipboardStage(stageRoot string, maxAge time.Duration, maxBatches int) {
	entries, err := os.ReadDir(stageRoot)
	if err != nil {
		return
	}
	type batch struct {
		path string
		mod  time.Time
	}
	now := time.Now()
	var kept []batch
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(stageRoot, e.Name())
		info, err := e.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) > maxAge {
			_ = os.RemoveAll(p)
			continue
		}
		kept = append(kept, batch{path: p, mod: info.ModTime()})
	}
	if len(kept) <= maxBatches {
		return
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].mod.After(kept[j].mod) })
	for _, old := range kept[maxBatches:] {
		_ = os.RemoveAll(old.path)
	}
}
