package workdocs

import "time"

type DocKind string

const (
	KindWord     DocKind = "word"
	KindExcel    DocKind = "excel"
	KindPPT      DocKind = "ppt"
	KindPDF      DocKind = "pdf"
	KindHTML     DocKind = "html"
	KindTable    DocKind = "table"
	KindMarkdown DocKind = "markdown"
	KindDiagram  DocKind = "diagram"
	Kind3D       DocKind = "model3d"
	KindText     DocKind = "text"
	KindImage    DocKind = "image"
	KindMedia    DocKind = "media"
	KindArchive  DocKind = "archive"
	KindOther    DocKind = "other"
)

type DirAccess string

const (
	AccessReadWrite DirAccess = "read_write"
	AccessReadOnly  DirAccess = "read_only"
	AccessDeny      DirAccess = "deny"
)

type RedactionCategory string

const (
	CatOrg    RedactionCategory = "org"
	CatPerson RedactionCategory = "person"
	CatTerm   RedactionCategory = "term"
	CatHost   RedactionCategory = "host"
	CatIP     RedactionCategory = "ip"
	CatPhone  RedactionCategory = "phone"
	CatEmail  RedactionCategory = "email"
	CatIDCard RedactionCategory = "id_card"
	CatSecret RedactionCategory = "secret"
)

type OutlineItem struct {
	Level int    `json:"level"`
	Title string `json:"title"`
}

type Workspace struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	RootPath      string `json:"rootPath"`
	CreatedAt     int64  `json:"createdAt"`
	LastIndexedAt int64  `json:"lastIndexedAt"`
	DocCount      int    `json:"docCount"`
	IsOneDrive    bool   `json:"isOneDrive"`
}

type PinnedProject struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspaceId"`
	Name        string `json:"name"`
	RelPath     string `json:"relPath"`
	CreatedAt   int64  `json:"createdAt"`
}

type Document struct {
	ID              string        `json:"id"`
	WorkspaceID     string        `json:"workspaceId"`
	RelPath         string        `json:"relPath"`
	FullPath        string        `json:"fullPath"`
	Name            string        `json:"name"`
	DirRel          string        `json:"dirRel"`
	Kind            DocKind       `json:"kind"`
	Ext             string        `json:"ext"`
	Size            int64         `json:"size"`
	ModTime         int64         `json:"modTime"`
	CloudOnly       bool          `json:"cloudOnly"`
	ExtractedText   string        `json:"extractedText,omitempty"`
	Excerpt         string        `json:"excerpt,omitempty"`
	Outline         []OutlineItem `json:"outline,omitempty"`
	OCRIndexed      bool          `json:"ocrIndexed"`
	PageCount       int           `json:"pageCount,omitempty"`
	SheetNames      []string      `json:"sheetNames,omitempty"`
	Tags            []string      `json:"tags,omitempty"`
	Note            string        `json:"note,omitempty"`
	Starred         bool          `json:"starred"`
	VersionGroupKey string        `json:"versionGroupKey"`
	VersionLabel    string        `json:"versionLabel,omitempty"`
	MCPReadCount    int           `json:"mcpReadCount"`
	IndexedAt       int64         `json:"indexedAt"`
}

type FolderNode struct {
	WorkspaceID    string        `json:"workspaceId"`
	RelPath        string        `json:"relPath"`
	DisplayName    string        `json:"displayName"`
	Depth          int           `json:"depth"`
	DocCount       int           `json:"docCount"`
	DirectDocCount int           `json:"directDocCount,omitempty"`
	Access         DirAccess     `json:"access"`
	ExplicitDeny   bool          `json:"explicitDeny"`
	Children       []*FolderNode `json:"children,omitempty"`
}

type RedactionEntry struct {
	ID           string            `json:"id"`
	Plaintext    string            `json:"plaintext"`
	Category     RedactionCategory `json:"category"`
	Token        string            `json:"token"`
	Source       string            `json:"source,omitempty"` // "company" | "personal" (empty treated as "personal")
	GroupKey     string            `json:"groupKey,omitempty"`
	IsGroupAlias bool              `json:"isGroupAlias,omitempty"`
	Rehydratable bool              `json:"rehydratable"`
	BuiltIn      bool              `json:"builtIn"`
	HitDocs      int               `json:"hitDocs"`
	CreatedAt    int64             `json:"createdAt"`
}

type RedactionGroupSuggestion struct {
	Category RedactionCategory `json:"category"`
	BaseKey  string            `json:"baseKey"`
	Entries  []RedactionEntry  `json:"entries"`
}

type BuiltInRulesConfig struct {
	Phone        bool `json:"phone"`
	IDCard       bool `json:"idCard"`
	IP           bool `json:"ip"`
	Email        bool `json:"email"`
	Secret       bool `json:"secret"`
	RedactPaths  bool `json:"redactPaths"`
	ImageOCROnly bool `json:"imageOcrOnly"`
}

func DefaultBuiltInRules() BuiltInRulesConfig {
	return BuiltInRulesConfig{
		Phone:        true,
		IDCard:       true,
		IP:           true,
		Email:        true,
		Secret:       true,
		RedactPaths:  true,
		ImageOCROnly: true,
	}
}

type DirPolicy struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspaceId"`
	RelPath     string    `json:"relPath"`
	Access      DirAccess `json:"access"`
	CreatedAt   int64     `json:"createdAt"`
}

type ExcludedDir struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspaceId"`
	RelPath     string `json:"relPath"`
	CreatedAt   int64  `json:"createdAt"`
}

type RedactionSpan struct {
	Start        int               `json:"start"`
	End          int               `json:"end"`
	OrigStart    int               `json:"origStart,omitempty"`
	OrigEnd      int               `json:"origEnd,omitempty"`
	Token        string            `json:"token"`
	Plaintext    string            `json:"plaintext"`
	Category     RedactionCategory `json:"category"`
	Rehydratable bool              `json:"rehydratable"`
}

type RedactResult struct {
	RedactedText string          `json:"redactedText"`
	Spans        []RedactionSpan `json:"spans,omitempty"`
	HitCount     int             `json:"hitCount"`
}

type RehydrateResult struct {
	RestoredText   string `json:"restoredText"`
	RestoredCount  int    `json:"restoredCount"`
	BlockedSecrets int    `json:"blockedSecrets"`
}

type MCPConfig struct {
	Enabled        bool   `json:"enabled"`
	Port           int    `json:"port"`
	Token          string `json:"token"`
	AllowLAN       bool   `json:"allowLan"`
	AllowOverwrite bool   `json:"allowOverwrite"`
	SnapshotKeep   int    `json:"snapshotKeep"`
}

func DefaultMCPConfig() MCPConfig {
	return MCPConfig{
		Enabled:        true,
		Port:           18765,
		AllowLAN:       false,
		AllowOverwrite: true,
		SnapshotKeep:   20,
	}
}

type MCPStatus struct {
	Running         bool     `json:"running"`
	Enabled         bool     `json:"enabled"`
	AllowLAN        bool     `json:"allowLan"`
	ListenAddr      string   `json:"listenAddr"`
	Endpoint        string   `json:"endpoint"`
	LANEndpoint     string   `json:"lanEndpoint,omitempty"`
	LANEndpoints    []string `json:"lanEndpoints,omitempty"`
	Port            int      `json:"port"`
	Token           string   `json:"token"`
	AllowOverwrite  bool     `json:"allowOverwrite"`
	SnapshotKeep    int      `json:"snapshotKeep"`
	StdioCommand    string   `json:"stdioCommand"`
	TodayReads      int      `json:"todayReads"`
	TodayOverwrites int      `json:"todayOverwrites"`
	TodayRedacted   int      `json:"todayRedacted"`
	LastError       string   `json:"lastError,omitempty"`
}

type OverwriteSnapshot struct {
	ID             string `json:"id"`
	DocID          string `json:"docId"`
	WorkspaceID    string `json:"workspaceId"`
	RelPath        string `json:"relPath"`
	FileName       string `json:"fileName"`
	BackupPath     string `json:"backupPath"`
	BeforeBytes    int64  `json:"beforeBytes"`
	AfterBytes     int64  `json:"afterBytes"`
	RestoredTokens int    `json:"restoredTokens"`
	BlockedSecrets int    `json:"blockedSecrets"`
	DiffPreview    string `json:"diffPreview"`
	AddedLines     int    `json:"addedLines"`
	RemovedLines   int    `json:"removedLines"`
	ClientName     string `json:"clientName"`
	CreatedAt      int64  `json:"createdAt"`
}

type AuditEntry struct {
	ID            string `json:"id"`
	Timestamp     int64  `json:"timestamp"`
	ClientName    string `json:"clientName"`
	Tool          string `json:"tool"`
	DocID         string `json:"docId,omitempty"`
	TargetDisplay string `json:"targetDisplay"`
	RelPath       string `json:"relPath,omitempty"`
	Status        string `json:"status"` // "ok", "denied", "error"
	RedactedCount int    `json:"redactedCount"`
	RestoredCount int    `json:"restoredCount"`
	SnapshotID    string `json:"snapshotId,omitempty"`
	Detail        string `json:"detail,omitempty"`
}

type SearchHit struct {
	Doc         Document `json:"doc"`
	MatchKind   string   `json:"matchKind"` // "filename", "content", "ocr", "tag"
	Snippet     string   `json:"snippet"`
	Highlights  []string `json:"highlights,omitempty"`
	Score       int      `json:"score"`
	LocationTag string   `json:"locationTag,omitempty"`
}

type VersionGroup struct {
	GroupKey string     `json:"groupKey"`
	Primary  Document   `json:"primary"`
	Members  []Document `json:"members"`
}

type ListFilter struct {
	WorkspaceID string
	SmartView   string // "all", "recent", "starred", "versions"
	DirRel      string
	DirectOnly  bool // when true with DirRel != "", include only files directly inside DirRel (exclude subfolders)
	Kind        DocKind
	Tag         string
	Query       string
	SearchScope string // "all", "content", "ocr", "filename"
	SortBy      string // "modified", "name", "size"
	FoldVersion bool
}

type OCRProvider interface {
	RecognizeImagePath(path string) OCRTextResult
}

type OCRTextResult struct {
	OK    bool
	Text  string
	Error string
}

type ServiceStats struct {
	TotalDocs       int
	RecentDocs      int
	StarredDocs     int
	VersionGroups   int
	CloudOnlyDocs   int
	IndexedDocs     int
	Indexing        bool
	LastIndexedAt   time.Time
	KindCounts      map[DocKind]int
	TagCounts       map[string]int
	DictionaryCount int
}

// UIState persists desktop workspace UI layout/navigation state (expanded folder
// tree paths, active workspace/folder, open tabs, pinned tabs) across restarts.
type UIState struct {
	ActiveWorkspaceID string              `json:"active_workspace_id,omitempty"`
	ActiveDirByWS     map[string]string   `json:"active_dir_by_ws,omitempty"`
	ExpandedDirsByWS  map[string][]string `json:"expanded_dirs_by_ws,omitempty"`
	OpenTabsByWS      map[string][]string `json:"open_tabs_by_ws,omitempty"`
	ActiveDocByWS     map[string]string   `json:"active_doc_by_ws,omitempty"`
	PinnedTabs        []string            `json:"pinned_tabs,omitempty"`
	RailWidth         float32             `json:"rail_width,omitempty"`
	ListWidth         float32             `json:"list_width,omitempty"`
}
