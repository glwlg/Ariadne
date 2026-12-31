package workdocs

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

// ComplianceLogEntry is a zero-plaintext local compliance proof record covering
// every redaction, rehydration, image OCR mask, safe-mirror sync, and Fail-Closed block.
type ComplianceLogEntry struct {
	ID               string         `json:"id"`
	Timestamp        int64          `json:"timestamp"`
	Channel          string         `json:"channel"`          // right_click, quick_drop, hotkey_paste, hotkey_restore, mirror, restore_zone, screenshot, mcp, export
	Action           string         `json:"action"`           // redact_file, redact_text, restore_text, restore_file, redact_image, mirror_sync, blocked
	TargetName       string         `json:"targetName"`       // redacted basename or channel label (never raw sensitive text)
	HitTotal         int            `json:"hitTotal"`
	CategoryCounts   map[string]int `json:"categoryCounts,omitempty"`
	ScrubbedMetadata int            `json:"scrubbedMetadata"`
	AuditStatus      string         `json:"auditStatus"` // passed, blocked, skipped
	Reason           string         `json:"reason,omitempty"`
}

// ComplianceSummary aggregates local zero-plaintext compliance metrics.
type ComplianceSummary struct {
	TotalEvents       int            `json:"totalEvents"`
	PassedEvents      int            `json:"passedEvents"`
	BlockedEvents     int            `json:"blockedEvents"`
	TotalRedactedHits int            `json:"totalRedactedHits"`
	TotalScrubbedMeta int            `json:"totalScrubbedMeta"`
	ByChannel         map[string]int `json:"byChannel"`
}

func (s *Service) recordCompliance(channel, action, targetName string, hitTotal int, catCounts map[string]int, scrubbedMeta int, auditStatus, reason string) {
	if s == nil {
		return
	}
	entry := ComplianceLogEntry{
		ID:               "cmp_" + randomHex(6),
		Timestamp:        time.Now().Unix(),
		Channel:          strings.TrimSpace(channel),
		Action:           strings.TrimSpace(action),
		TargetName:       strings.TrimSpace(targetName),
		HitTotal:         hitTotal,
		CategoryCounts:   catCounts,
		ScrubbedMetadata: scrubbedMeta,
		AuditStatus:      strings.TrimSpace(auditStatus),
		Reason:           strings.TrimSpace(reason),
	}
	if entry.Channel == "" {
		entry.Channel = "workbench"
	}
	if entry.AuditStatus == "" {
		entry.AuditStatus = "passed"
	}
	catsJSON, _ := json.Marshal(entry.CategoryCounts)
	if len(catsJSON) == 0 || string(catsJSON) == "null" {
		catsJSON = []byte("{}")
	}

	s.mu.Lock()
	s.complianceLogs = append([]ComplianceLogEntry{entry}, s.complianceLogs...)
	if len(s.complianceLogs) > 1000 {
		s.complianceLogs = s.complianceLogs[:1000]
	}
	s.mu.Unlock()

	_ = s.withDB(func(conn *sqlite.Conn) error {
		return sqlitex.Execute(conn, `
INSERT INTO wd_compliance_logs(id, timestamp, channel, action, target_name, hit_total, category_counts_json, scrubbed_metadata, audit_status, reason)
VALUES(?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10);`, &sqlitex.ExecOptions{
			Args: []any{
				entry.ID, entry.Timestamp, entry.Channel, entry.Action, entry.TargetName,
				entry.HitTotal, string(catsJSON), entry.ScrubbedMetadata, entry.AuditStatus, entry.Reason,
			},
		})
	})
	s.notifyChange()
}

// ComplianceLogs returns the most recent zero-plaintext compliance audit records.
func (s *Service) ComplianceLogs(limit int) []ComplianceLogEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 || limit > len(s.complianceLogs) {
		limit = len(s.complianceLogs)
	}
	out := make([]ComplianceLogEntry, limit)
	copy(out, s.complianceLogs[:limit])
	return out
}

// ComplianceSummary computes aggregate compliance metrics across stored records.
func (s *Service) ComplianceSummary() ComplianceSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sum := ComplianceSummary{ByChannel: make(map[string]int)}
	for _, e := range s.complianceLogs {
		sum.TotalEvents++
		sum.TotalRedactedHits += e.HitTotal
		sum.TotalScrubbedMeta += e.ScrubbedMetadata
		sum.ByChannel[e.Channel]++
		switch e.AuditStatus {
		case "blocked":
			sum.BlockedEvents++
		case "passed":
			sum.PassedEvents++
		}
	}
	return sum
}

// ExportComplianceLogsCSV renders zero-plaintext compliance proof logs as UTF-8 BOM CSV.
func (s *Service) ExportComplianceLogsCSV() ([]byte, error) {
	logs := s.ComplianceLogs(1000)
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF}) // UTF-8 BOM for Excel friendliness
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"时间", "入口渠道", "操作", "目标对象(已脱敏)", "命中脱敏数", "类别明细", "洗白元数据数", "回扫状态", "说明"})
	for _, e := range logs {
		ts := time.Unix(e.Timestamp, 0).Format("2006-01-02 15:04:05")
		cats, _ := json.Marshal(e.CategoryCounts)
		_ = w.Write([]string{
			ts, e.Channel, e.Action, e.TargetName,
			strconv.Itoa(e.HitTotal), string(cats),
			strconv.Itoa(e.ScrubbedMetadata), e.AuditStatus, e.Reason,
		})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ExportComplianceLogsJSON renders zero-plaintext compliance proof logs as pretty JSON.
func (s *Service) ExportComplianceLogsJSON() ([]byte, error) {
	payload := map[string]any{
		"exportedAt": time.Now().Format(time.RFC3339),
		"summary":    s.ComplianceSummary(),
		"records":    s.ComplianceLogs(1000),
	}
	return json.MarshalIndent(payload, "", "  ")
}

// ComplianceChannelLabel returns a concise Chinese display label for each channel code.
func ComplianceChannelLabel(ch string) string {
	switch ch {
	case "right_click":
		return "右键脱敏"
	case "quick_drop":
		return "悬浮投递"
	case "hotkey_paste":
		return "安全粘贴"
	case "hotkey_restore":
		return "还原粘贴"
	case "mirror":
		return "安全镜像"
	case "restore_zone":
		return "AI还原区"
	case "screenshot":
		return "打码截图"
	case "mcp":
		return "MCP工具"
	case "export":
		return "副本导出"
	default:
		return fmt.Sprintf("工作台(%s)", ch)
	}
}
