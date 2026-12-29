package diskradar

import "errors"

// ErrProtectedPath is returned whenever an operation attempts to delete a path
// matched by the built-in safety whitelist.
var ErrProtectedPath = errors.New("该路径受安全白名单保护，禁止删除")

// ErrScanCancelled is returned when a scan is cancelled mid-flight.
var ErrScanCancelled = errors.New("扫描已取消")

// ScanMode indicates which backend scanner executed the scan.
type ScanMode string

const (
	ModeNTFSMFT       ScanMode = "ntfs_mft"
	ModeParallelWin32 ScanMode = "parallel_win32"
	ModeGoFallback    ScanMode = "go_fallback"
)

// DisplayName returns the user-facing Chinese label for a scan mode.
func (m ScanMode) DisplayName() string {
	switch m {
	case ModeNTFSMFT:
		return "NTFS MFT 极速"
	case ModeParallelWin32:
		return "多线程元数据"
	case ModeGoFallback:
		return "并行元数据"
	default:
		return "高速扫描"
	}
}

// Node represents a directory, file, or synthetic small-files aggregate bucket in the scan tree.
type Node struct {
	Name             string  `json:"name"`
	Path             string  `json:"path"`
	IsDir            bool    `json:"is_dir,omitempty"`
	PhysicalBytes    uint64  `json:"physical_bytes"`
	LogicalBytes     uint64  `json:"logical_bytes"`
	FileCount        uint64  `json:"file_count,omitempty"`
	DirCount         uint64  `json:"dir_count,omitempty"`
	CloudOnly        bool    `json:"cloud_only,omitempty"`
	Sparse           bool    `json:"sparse,omitempty"`
	DevCacheCategory string  `json:"dev_cache_category,omitempty"`
	DevCacheLabel    string  `json:"dev_cache_label,omitempty"`
	Protected        bool    `json:"protected,omitempty"`
	ProtectedReason  string  `json:"protected_reason,omitempty"`
	Synthetic        bool    `json:"synthetic,omitempty"`
	Children         []*Node `json:"children,omitempty"`
}

// DevCacheEntry represents a discovered developer cache directory eligible for review/cleanup.
type DevCacheEntry struct {
	Path            string `json:"path"`
	Name            string `json:"name"`
	Category        string `json:"category"`
	Label           string `json:"label"`
	PhysicalBytes   uint64 `json:"physical_bytes"`
	LogicalBytes    uint64 `json:"logical_bytes"`
	FileCount       uint64 `json:"file_count"`
	Protected       bool   `json:"protected,omitempty"`
	ProtectedReason string `json:"protected_reason,omitempty"`
	Deleted         bool   `json:"deleted,omitempty"`
}

// SparseEntry represents a sparse or compressed file whose physical allocation is smaller than logical size.
type SparseEntry struct {
	Path          string `json:"path"`
	Name          string `json:"name"`
	PhysicalBytes uint64 `json:"physical_bytes"`
	LogicalBytes  uint64 `json:"logical_bytes"`
	SavedBytes    uint64 `json:"saved_bytes"`
}

// ScanResult holds the full summary, pruned tree, dev cache radar list, and sparse file list.
type ScanResult struct {
	Root              string          `json:"root"`
	Mode              ScanMode        `json:"mode"`
	ElapsedMs         uint64          `json:"elapsed_ms"`
	Partial           bool            `json:"partial,omitempty"`
	TotalPhysical     uint64          `json:"total_physical"`
	TotalLogical      uint64          `json:"total_logical"`
	TotalFiles        uint64          `json:"total_files"`
	TotalDirs         uint64          `json:"total_dirs"`
	CloudOnlyFiles    uint64          `json:"cloud_only_files"`
	CloudLogicalSaved uint64          `json:"cloud_logical_saved"`
	SparseFiles       uint64          `json:"sparse_files"`
	SparseSaved       uint64          `json:"sparse_saved"`
	Tree              *Node           `json:"tree"`
	DevCaches         []DevCacheEntry `json:"dev_caches"`
	LargestSparse     []SparseEntry   `json:"largest_sparse"`
	ReclaimedBytes    uint64          `json:"reclaimed_bytes,omitempty"`
}

// DriveInfo describes a mounted disk volume shown in the top drive picker.
type DriveInfo struct {
	Path       string `json:"path"`
	Label      string `json:"label"`
	FSType     string `json:"fs_type"`
	TotalBytes uint64 `json:"total_bytes"`
	FreeBytes  uint64 `json:"free_bytes"`
	UsedBytes  uint64 `json:"used_bytes"`
}

// ScanProgress reports live scanning counters for UI updates.
type ScanProgress struct {
	Scanning  bool
	Root      string
	Files     uint64
	Dirs      uint64
	Bytes     uint64
	ElapsedMs uint64
	Mode      ScanMode
}

// TreemapMetric controls whether treemap rectangle area represents physical or logical size.
type TreemapMetric int

const (
	MetricPhysical TreemapMetric = iota
	MetricLogical
)

// TreemapRect is a single laid-out rectangle produced by ComputeTreemap.
type TreemapRect struct {
	Node  *Node
	X     float32
	Y     float32
	W     float32
	H     float32
	Value uint64
	Share float64
}
