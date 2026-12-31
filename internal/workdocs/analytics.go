package workdocs

import (
	"sort"
	"strings"
	"time"
)

// AnalyticsDayBucket aggregates one calendar day's MCP activity for trend charts.
type AnalyticsDayBucket struct {
	DateLabel  string `json:"dateLabel"`
	Calls      int    `json:"calls"`
	Reads      int    `json:"reads"`
	Overwrites int    `json:"overwrites"`
	Denied     int    `json:"denied"`
	Redacted   int    `json:"redacted"`
}

// AnalyticsToolStat tracks invocation frequency & redacted entity counts per MCP tool.
type AnalyticsToolStat struct {
	Tool     string `json:"tool"`
	Label    string `json:"label"`
	Count    int    `json:"count"`
	Redacted int    `json:"redacted"`
}

// AnalyticsClientStat tracks activity per connected MCP client.
type AnalyticsClientStat struct {
	ClientName string `json:"clientName"`
	Calls      int    `json:"calls"`
	Redacted   int    `json:"redacted"`
	LastSeen   int64  `json:"lastSeen"`
}

// AnalyticsDocStat represents a top AI-read document.
type AnalyticsDocStat struct {
	DocID        string  `json:"docId"`
	Name         string  `json:"name"`
	RelPath      string  `json:"relPath"`
	Kind         DocKind `json:"kind"`
	MCPReadCount int     `json:"mcpReadCount"`
	Size         int64   `json:"size"`
}

// AnalyticsKindStat aggregates document library composition by document kind.
type AnalyticsKindStat struct {
	Kind       DocKind `json:"kind"`
	Label      string  `json:"label"`
	Count      int     `json:"count"`
	TotalBytes int64   `json:"totalBytes"`
}

// AnalyticsSummary provides real-time telemetry for the WorkDocs & MCP Analytics page.
type AnalyticsSummary struct {
	Range            string `json:"range"` // "today", "7d", "all"
	TotalCalls       int    `json:"totalCalls"`
	ReadCalls        int    `json:"readCalls"`
	SearchCalls      int    `json:"searchCalls"`
	OverwriteCalls   int    `json:"overwriteCalls"`
	DeniedCalls      int    `json:"deniedCalls"`
	RedactedEntities int    `json:"redactedEntities"`
	RestoredEntities int    `json:"restoredEntities"`
	SnapshotCount    int    `json:"snapshotCount"`

	Daily7  []AnalyticsDayBucket  `json:"daily7"`
	Tools   []AnalyticsToolStat   `json:"tools"`
	Clients []AnalyticsClientStat `json:"clients"`

	TotalDocs        int                       `json:"totalDocs"`
	TotalBytes       int64                     `json:"totalBytes"`
	LocalDocs        int                       `json:"localDocs"`
	CloudOnlyDocs    int                       `json:"cloudOnlyDocs"`
	OCRIndexedDocs   int                       `json:"ocrIndexedDocs"`
	StarredDocs      int                       `json:"starredDocs"`
	DictCount        int                       `json:"dictCount"`
	DictByCategory   map[RedactionCategory]int `json:"dictByCategory"`
	DeniedDirCount   int                       `json:"deniedDirCount"`
	ReadOnlyDirCount int                       `json:"readOnlyDirCount"`
	Kinds            []AnalyticsKindStat       `json:"kinds"`
	TopReadDocs      []AnalyticsDocStat        `json:"topReadDocs"`
}

func mcpToolChineseLabel(tool string) string {
	switch tool {
	case "docs_read":
		return "读取文档"
	case "docs_search":
		return "检索文档"
	case "docs_list_tree":
		return "浏览目录树"
	case "docs_list_workspaces":
		return "列出工作区"
	case "docs_get_outline":
		return "读取大纲"
	case "docs_overwrite_file":
		return "整文件覆盖"
	case "docs_list_snapshots":
		return "查询快照"
	case "docs_update_metadata":
		return "更新元数据"
	case "rollback_snapshot":
		return "回滚快照"
	default:
		return tool
	}
}

func docKindChineseLabel(kind DocKind) string {
	switch kind {
	case KindWord:
		return "Word 文档"
	case KindExcel, KindTable:
		return "表格 / Excel"
	case KindPPT:
		return "PPT 演示"
	case KindPDF:
		return "PDF 文档"
	case KindMarkdown:
		return "Markdown"
	case KindImage:
		return "图片资料"
	case KindHTML:
		return "网页 HTML"
	case KindDiagram:
		return "流程图 / 脑图"
	case KindText:
		return "纯文本 / 代码"
	case KindArchive:
		return "压缩归档"
	case KindMedia:
		return "音视频"
	case Kind3D:
		return "3D 模型"
	default:
		return "其他文件"
	}
}

// Analytics computes live WorkDocs asset & MCP audit/redaction statistics for the requested window ("today", "7d", or "all").
func (s *Service) Analytics(rangeKey string) AnalyticsSummary {
	switch rangeKey {
	case "today", "7d", "all":
	default:
		rangeKey = "7d"
	}

	now := time.Now()
	loc := now.Location()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	var cutoff int64
	switch rangeKey {
	case "today":
		cutoff = todayStart.Unix()
	case "7d":
		cutoff = todayStart.AddDate(0, 0, -6).Unix()
	default:
		cutoff = 0
	}

	// Build 7 calendar day buckets: oldest (today-6) .. today
	daily := make([]AnalyticsDayBucket, 7)
	dayStarts := make([]int64, 7)
	for i := 0; i < 7; i++ {
		d := todayStart.AddDate(0, 0, i-6)
		dayStarts[i] = d.Unix()
		lbl := d.Format("01/02")
		if i == 6 {
			lbl = "今日"
		}
		daily[i] = AnalyticsDayBucket{DateLabel: lbl}
	}

	s.mu.RLock()
	audits := append([]AuditEntry(nil), s.audits...)
	snapshotsCount := len(s.snapshots)
	docs := make([]Document, 0, len(s.docs))
	for _, d := range s.docs {
		docs = append(docs, d)
	}
	dictEntries := append([]RedactionEntry(nil), s.dictEntries...)
	policies := append([]DirPolicy(nil), s.dirPolicies...)
	s.mu.RUnlock()

	out := AnalyticsSummary{
		Range:          rangeKey,
		SnapshotCount:  snapshotsCount,
		Daily7:         daily,
		DictCount:      len(dictEntries),
		DictByCategory: make(map[RedactionCategory]int),
	}

	// Aggregate 7-day trend & filtered-range MCP telemetry
	toolMap := make(map[string]*AnalyticsToolStat)
	clientMap := make(map[string]*AnalyticsClientStat)
	for _, a := range audits {
		ts := a.Timestamp
		// 7-day daily buckets
		if ts >= dayStarts[0] {
			idx := int((ts - dayStarts[0]) / 86400)
			if idx >= 0 && idx < 7 {
				out.Daily7[idx].Calls++
				out.Daily7[idx].Redacted += a.RedactedCount
				switch {
				case a.Status == "denied":
					out.Daily7[idx].Denied++
				case a.Tool == "docs_overwrite_file":
					out.Daily7[idx].Overwrites++
				default:
					out.Daily7[idx].Reads++
				}
			}
		}

		if cutoff > 0 && ts < cutoff {
			continue
		}
		out.TotalCalls++
		out.RedactedEntities += a.RedactedCount
		out.RestoredEntities += a.RestoredCount
		switch {
		case a.Status == "denied":
			out.DeniedCalls++
		case a.Tool == "docs_overwrite_file" && a.Status == "ok":
			out.OverwriteCalls++
		case a.Tool == "docs_search":
			out.SearchCalls++
			out.ReadCalls++
		case a.Tool == "docs_read" || a.Tool == "docs_list_tree" || a.Tool == "docs_get_outline" || a.Tool == "docs_list_workspaces":
			out.ReadCalls++
		}

		if a.Tool != "" {
			st := toolMap[a.Tool]
			if st == nil {
				st = &AnalyticsToolStat{Tool: a.Tool, Label: mcpToolChineseLabel(a.Tool)}
				toolMap[a.Tool] = st
			}
			st.Count++
			st.Redacted += a.RedactedCount
		}

		cn := strings.TrimSpace(a.ClientName)
		if cn == "" {
			cn = "MCP Client"
		}
		cs := clientMap[cn]
		if cs == nil {
			cs = &AnalyticsClientStat{ClientName: cn}
			clientMap[cn] = cs
		}
		cs.Calls++
		cs.Redacted += a.RedactedCount
		if ts > cs.LastSeen {
			cs.LastSeen = ts
		}
	}

	for _, t := range toolMap {
		out.Tools = append(out.Tools, *t)
	}
	sort.Slice(out.Tools, func(i, j int) bool {
		if out.Tools[i].Count != out.Tools[j].Count {
			return out.Tools[i].Count > out.Tools[j].Count
		}
		return out.Tools[i].Tool < out.Tools[j].Tool
	})

	for _, cl := range clientMap {
		out.Clients = append(out.Clients, *cl)
	}
	sort.Slice(out.Clients, func(i, j int) bool {
		if out.Clients[i].Calls != out.Clients[j].Calls {
			return out.Clients[i].Calls > out.Clients[j].Calls
		}
		return out.Clients[i].LastSeen > out.Clients[j].LastSeen
	})

	// Aggregate dictionary categories & directory access policies
	for _, e := range dictEntries {
		out.DictByCategory[e.Category]++
	}
	for _, p := range policies {
		switch p.Access {
		case AccessDeny:
			out.DeniedDirCount++
		case AccessReadOnly:
			out.ReadOnlyDirCount++
		}
	}

	// Aggregate document library composition & top AI-read documents
	kindMap := make(map[DocKind]*AnalyticsKindStat)
	var topDocs []AnalyticsDocStat
	for _, d := range docs {
		out.TotalDocs++
		out.TotalBytes += d.Size
		if d.CloudOnly {
			out.CloudOnlyDocs++
		} else {
			out.LocalDocs++
		}
		if d.OCRIndexed {
			out.OCRIndexedDocs++
		}
		if d.Starred {
			out.StarredDocs++
		}
		// Fold KindTable into KindExcel for cleaner composition chart
		k := d.Kind
		if k == KindTable {
			k = KindExcel
		}
		ks := kindMap[k]
		if ks == nil {
			ks = &AnalyticsKindStat{Kind: k, Label: docKindChineseLabel(k)}
			kindMap[k] = ks
		}
		ks.Count++
		ks.TotalBytes += d.Size

		if d.MCPReadCount > 0 {
			topDocs = append(topDocs, AnalyticsDocStat{
				DocID:        d.ID,
				Name:         d.Name,
				RelPath:      d.RelPath,
				Kind:         d.Kind,
				MCPReadCount: d.MCPReadCount,
				Size:         d.Size,
			})
		}
	}

	for _, ks := range kindMap {
		out.Kinds = append(out.Kinds, *ks)
	}
	sort.Slice(out.Kinds, func(i, j int) bool {
		if out.Kinds[i].Count != out.Kinds[j].Count {
			return out.Kinds[i].Count > out.Kinds[j].Count
		}
		return out.Kinds[i].TotalBytes > out.Kinds[j].TotalBytes
	})

	sort.Slice(topDocs, func(i, j int) bool {
		if topDocs[i].MCPReadCount != topDocs[j].MCPReadCount {
			return topDocs[i].MCPReadCount > topDocs[j].MCPReadCount
		}
		return topDocs[i].Name < topDocs[j].Name
	})
	if len(topDocs) > 6 {
		topDocs = topDocs[:6]
	}
	out.TopReadDocs = topDocs

	return out
}
