package search

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fancun/internal/contracts"
	"fancun/internal/pinyin"
)

const searchPerformanceSampleLimit = 200
const searchPerformanceTargetP95Ms int64 = 100
const searchResultLimit = 40
const searchProviderResultLimit = 60
const searchProgressThrottleInterval = 30 * time.Millisecond

type Service struct {
	results       []contracts.SearchResult
	providers     []ResultProvider
	providerSlots []chan struct{}
	state         *StateStore
	performance   searchPerformanceRecorder
	onProgress    func(Progress)
}

type Progress struct {
	RequestID string                   `json:"requestId"`
	Response  contracts.SearchResponse `json:"response"`
}

// RegisterProgressHandler is called during startup before requests are accepted.
func RegisterProgressHandler(service *Service, handler func(Progress)) {
	service.onProgress = handler
}

type ResultProvider interface {
	Search(query string) []contracts.SearchResult
}

type ContextResultProvider interface {
	SearchContext(ctx context.Context, query string) []contracts.SearchResult
}

type pluginStateProvider interface {
	IsEnabled(id string) bool
}

type PerformanceStatus struct {
	SampleCount     int    `json:"sampleCount"`
	TargetP95Ms     int64  `json:"targetP95Ms"`
	LastQuery       string `json:"lastQuery,omitempty"`
	LastElapsedMs   int64  `json:"lastElapsedMs"`
	LastResultCount int    `json:"lastResultCount"`
	AverageMs       int64  `json:"averageMs"`
	P95Ms           int64  `json:"p95Ms"`
	MaxMs           int64  `json:"maxMs"`
	WithinTarget    bool   `json:"withinTarget"`
	LastUpdatedAt   int64  `json:"lastUpdatedAt,omitempty"`
}

type searchSample struct {
	query       string
	elapsedMs   int64
	resultCount int
	createdAt   int64
}

type searchPerformanceRecorder struct {
	mu      sync.Mutex
	samples []searchSample
}

func NewService(providers ...ResultProvider) *Service {
	return NewServiceWithState(NewStateStore(defaultStatePath()), providers...)
}

func NewServiceWithState(state *StateStore, providers ...ResultProvider) *Service {
	slots := make([]chan struct{}, len(providers))
	for i := range slots {
		slots[i] = make(chan struct{}, 1)
	}
	return &Service{results: seedResults(), providers: providers, providerSlots: slots, state: state}
}

func (s *Service) Search(ctx context.Context, query string) contracts.SearchResponse {
	return s.search(ctx, query, 0, nil)
}

func (s *Service) SearchProgressively(ctx context.Context, query, requestID string) contracts.SearchResponse {
	return s.search(ctx, query, 0, func(response contracts.SearchResponse) {
		if s.onProgress != nil {
			s.onProgress(Progress{RequestID: requestID, Response: response})
		}
	})
}

func (s *Service) SearchWithProgress(ctx context.Context, query string, onProgress func(contracts.SearchResponse)) contracts.SearchResponse {
	return s.search(ctx, query, 0, onProgress)
}

// SearchWithFileDelay runs fast in-memory providers immediately while delaying
// cancellable disk/file providers (ContextResultProvider) by fileDelay so rapid
// typing shows instant local matches without thrashing disk search.
func (s *Service) SearchWithFileDelay(ctx context.Context, query string, fileDelay time.Duration, onProgress func(contracts.SearchResponse)) contracts.SearchResponse {
	return s.search(ctx, query, fileDelay, onProgress)
}

func (s *Service) search(ctx context.Context, query string, fileDelay time.Duration, progress func(contracts.SearchResponse)) contracts.SearchResponse {
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()
	normalized := strings.ToLower(strings.TrimSpace(query))
	if normalized == "" {
		return newSearchResponse(query, []contracts.SearchResult{}, started)
	}
	if ctx.Err() != nil {
		return newSearchResponse(query, []contracts.SearchResult{}, started)
	}

	results := make([]contracts.SearchResult, 0, len(s.results))
	seedSeen := make(map[string]struct{}, len(s.results))
	var pluginChecker pluginStateProvider
	for _, p := range s.providers {
		if checker, ok := p.(pluginStateProvider); ok {
			pluginChecker = checker
			break
		}
	}

	for _, result := range s.results {
		if ctx.Err() != nil {
			return newSearchResponse(query, results, started)
		}
		if pluginChecker != nil && result.Type == contracts.ResultPluginTrigger {
			// When a real plugin service is registered, defer plugin triggers to it so
			// disabled plugins are never surfaced via stale seed entries or duplicated.
			continue
		}
		if matches(result, normalized) {
			if _, exists := seedSeen[result.ID]; !exists {
				seedSeen[result.ID] = struct{}{}
				results = append(results, result)
			}
		}
	}
	seedMatches := append([]contracts.SearchResult(nil), results...)
	var lastProgressAt time.Time
	if progress != nil && len(results) > 0 {
		progress(s.rankedResponse(query, results, started))
		lastProgressAt = time.Now()
	}
	type providerResponse struct {
		index   int
		results []contracts.SearchResult
	}
	completed := make(chan providerResponse, len(s.providers))
	for i, provider := range s.providers {
		idx := i
		prov := provider
		_, isContextual := prov.(ContextResultProvider)
		go func() {
			if fileDelay > 0 && isContextual {
				timer := time.NewTimer(fileDelay)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return
				}
			}
			// One active call per provider also bounds legacy providers that cannot be cancelled.
			select {
			case s.providerSlots[idx] <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-s.providerSlots[idx] }()
			providerResults := searchProvider(ctx, prov, query)
			completed <- providerResponse{idx, limitSearchResults(providerResults, searchProviderResultLimit)}
		}()
	}
	providerResults := make([][]contracts.SearchResult, len(s.providers))
	completedCount := 0
	dirty := false
	var throttleTimer *time.Timer
	var throttleC <-chan time.Time
	stopThrottleTimer := func() {
		if throttleTimer != nil {
			throttleTimer.Stop()
			throttleTimer = nil
			throttleC = nil
		}
	}
	defer stopThrottleTimer()

	emitProgress := func() {
		if progress == nil || !dirty {
			return
		}
		merged := mergeProviderResults(seedMatches, providerResults)
		progress(s.rankedResponse(query, merged, started))
		dirty = false
		lastProgressAt = time.Now()
		stopThrottleTimer()
	}

	for completedCount < len(s.providers) {
		select {
		case <-ctx.Done():
			return newSearchResponse(query, nil, started)
		case response := <-completed:
			completedCount++
			providerResults[response.index] = response.results
			if len(response.results) > 0 {
				dirty = true
			}
			if ctx.Err() != nil {
				return newSearchResponse(query, nil, started)
			}
			if progress != nil && dirty && completedCount < len(s.providers) {
				elapsedSinceLast := time.Since(lastProgressAt)
				if lastProgressAt.IsZero() || elapsedSinceLast >= searchProgressThrottleInterval {
					emitProgress()
				} else if throttleTimer == nil {
					throttleTimer = time.NewTimer(searchProgressThrottleInterval - elapsedSinceLast)
					throttleC = throttleTimer.C
				}
			}
		case <-throttleC:
			throttleTimer = nil
			throttleC = nil
			if ctx.Err() != nil {
				return newSearchResponse(query, nil, started)
			}
			if completedCount < len(s.providers) {
				emitProgress()
			}
		}
	}
	stopThrottleTimer()
	if ctx.Err() != nil {
		return newSearchResponse(query, nil, started)
	}
	results = mergeProviderResults(seedMatches, providerResults)
	response := s.rankedResponse(query, results, started)
	s.recordPerformance(query, response.Elapsed, len(response.Results))
	return response
}

func (s *Service) rankedResponse(query string, results []contracts.SearchResult, started time.Time) contracts.SearchResponse {
	results = append([]contracts.SearchResult{}, results...)
	results = s.applyUsageState(results)
	sort.SliceStable(results, func(i, j int) bool {
		return results[i].Score > results[j].Score
	})

	return newSearchResponse(query, results, started)
}

func searchProvider(ctx context.Context, provider ResultProvider, query string) []contracts.SearchResult {
	if ctx.Err() != nil {
		return nil
	}
	if contextualProvider, ok := provider.(ContextResultProvider); ok {
		return contextualProvider.SearchContext(ctx, query)
	}
	return provider.Search(query)
}

func newSearchResponse(query string, results []contracts.SearchResult, started time.Time) contracts.SearchResponse {
	if results == nil {
		results = []contracts.SearchResult{}
	}
	totalResults := len(results)
	results = limitSearchResults(results, searchResultLimit)
	return contracts.SearchResponse{
		Query:        query,
		Results:      results,
		Elapsed:      time.Since(started).Milliseconds(),
		TotalResults: totalResults,
	}
}

func limitSearchResults(results []contracts.SearchResult, limit int) []contracts.SearchResult {
	if limit <= 0 {
		return nil
	}
	if len(results) <= limit {
		return results
	}
	return results[:limit]
}

func (s *Service) PerformanceStatus() PerformanceStatus {
	return s.performance.status()
}

func (s *Service) RecordUse(resultID string) (UsageRecord, error) {
	if s.state == nil {
		return UsageRecord{}, nil
	}
	return s.state.RecordUse(resultID)
}

func (s *Service) SetFavorite(resultID string, favorite bool) (UsageRecord, error) {
	if s.state == nil {
		return UsageRecord{}, nil
	}
	return s.state.SetFavorite(resultID, favorite)
}

func (s *Service) UsageStatus() UsageStatus {
	if s.state == nil {
		return UsageStatus{}
	}
	return s.state.Status()
}

func (s *Service) PruneUsage(maxNonFavorite int, maxAge time.Duration) int {
	if s.state == nil {
		return 0
	}
	return s.state.Prune(maxNonFavorite, maxAge)
}

func (s *Service) ClearUsage() ClearUsageResult {
	if s.state == nil {
		return ClearUsageResult{OK: true, Message: "没有可清理的搜索收藏或最近使用记录"}
	}
	return s.state.Clear()
}

func (s *Service) recordPerformance(query string, elapsedMs int64, resultCount int) {
	s.performance.record(searchSample{
		query:       strings.TrimSpace(query),
		elapsedMs:   elapsedMs,
		resultCount: resultCount,
		createdAt:   time.Now().Unix(),
	})
}

func (r *searchPerformanceRecorder) record(sample searchSample) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.samples = append(r.samples, sample)
	if overflow := len(r.samples) - searchPerformanceSampleLimit; overflow > 0 {
		r.samples = append([]searchSample(nil), r.samples[overflow:]...)
	}
}

func (r *searchPerformanceRecorder) status() PerformanceStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.samples) == 0 {
		return PerformanceStatus{TargetP95Ms: searchPerformanceTargetP95Ms, WithinTarget: true}
	}
	values := make([]int64, 0, len(r.samples))
	var total int64
	var max int64
	for _, sample := range r.samples {
		values = append(values, sample.elapsedMs)
		total += sample.elapsedMs
		if sample.elapsedMs > max {
			max = sample.elapsedMs
		}
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	last := r.samples[len(r.samples)-1]
	p95Index := (95*len(values) + 99) / 100
	if p95Index < 1 {
		p95Index = 1
	}
	p95 := values[p95Index-1]
	return PerformanceStatus{
		SampleCount:     len(r.samples),
		TargetP95Ms:     searchPerformanceTargetP95Ms,
		LastQuery:       last.query,
		LastElapsedMs:   last.elapsedMs,
		LastResultCount: last.resultCount,
		AverageMs:       total / int64(len(r.samples)),
		P95Ms:           p95,
		MaxMs:           max,
		WithinTarget:    p95 <= searchPerformanceTargetP95Ms,
		LastUpdatedAt:   last.createdAt,
	}
}

func mergeProviderResults(seedMatches []contracts.SearchResult, providerResults [][]contracts.SearchResult) []contracts.SearchResult {
	total := len(seedMatches)
	for _, batch := range providerResults {
		total += len(batch)
	}
	results := make([]contracts.SearchResult, 0, total)
	seen := make(map[string]struct{}, total)
	for _, result := range seedMatches {
		if _, exists := seen[result.ID]; exists {
			continue
		}
		seen[result.ID] = struct{}{}
		results = append(results, result)
	}
	// Preserve provider order so completion timing never changes duplicate selection or score ties.
	for _, batch := range providerResults {
		for _, result := range batch {
			if _, exists := seen[result.ID]; exists {
				continue
			}
			seen[result.ID] = struct{}{}
			results = append(results, result)
		}
	}
	return results
}

func matches(result contracts.SearchResult, query string) bool {
	parts := []string{
		string(result.Type),
		result.Title,
		result.Subtitle,
		result.Detail,
		result.Preview.Title,
		result.Preview.Subtitle,
		result.Preview.Text,
	}
	parts = append(parts, result.Tags...)

	for _, item := range result.Preview.Meta {
		parts = append(parts, item.Label, item.Value)
	}
	for _, item := range result.Preview.Evidence {
		parts = append(parts, item.Label, item.Value)
	}

	haystack := strings.ToLower(strings.Join(parts, " "))
	titlePy := pinyin.Initials(result.Title)
	if strings.Contains(haystack, query) || (titlePy != "" && strings.Contains(titlePy, query)) {
		return true
	}
	tokens := strings.Fields(query)
	if len(tokens) < 2 {
		return false
	}
	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) && (titlePy == "" || !strings.Contains(titlePy, tok)) {
			return false
		}
	}
	return true
}

func (s *Service) applyUsageState(results []contracts.SearchResult) []contracts.SearchResult {
	if s.state == nil || len(results) == 0 {
		return results
	}
	ids := make([]string, len(results))
	for i := range results {
		ids[i] = results[i].ID
	}
	records := s.state.LookupBatch(ids)
	now := time.Now()
	for i := range results {
		record := records[results[i].ID]
		results[i].Score += usageBoost(record, now)
		results[i].Actions = append([]contracts.PreviewAction(nil), results[i].Actions...)
		results[i].Tags = append([]string(nil), results[i].Tags...)
		results[i].Actions = appendFavoriteAction(results[i].Actions, results[i].ID, record.Favorite)
		if record.Favorite {
			results[i].Tags = appendTag(results[i].Tags, "收藏")
		}
		if record.UseCount > 0 {
			results[i].Tags = appendTag(results[i].Tags, "最近使用")
		}
	}
	return results
}

func appendFavoriteAction(actions []contracts.PreviewAction, resultID string, favorite bool) []contracts.PreviewAction {
	for _, action := range actions {
		if action.ID == "favorite" || action.ID == "unfavorite" {
			return actions
		}
	}
	label := "收藏"
	id := "favorite"
	success := "已收藏"
	if favorite {
		label = "取消收藏"
		id = "unfavorite"
		success = "已取消收藏"
	}
	return append(actions, contracts.PreviewAction{
		ID:    id,
		Label: label,
		Icon:  "pin",
		Kind:  contracts.ActionPin,
		Payload: map[string]interface{}{
			"targetId": resultID,
			"favorite": !favorite,
		},
		Feedback: &contracts.ActionFeedback{SuccessLabel: success, DurationMS: 1400},
	})
}

func appendTag(tags []string, next string) []string {
	for _, tag := range tags {
		if tag == next {
			return tags
		}
	}
	return append(tags, next)
}

func resolveExistingSeedFile(name string) (string, bool) {
	info, err := os.Stat(name)
	if err != nil || info.IsDir() {
		return "", false
	}
	abs, err := filepath.Abs(name)
	if err != nil || strings.TrimSpace(abs) == "" {
		return "", false
	}
	return abs, true
}

func seedResults() []contracts.SearchResult {
	results := make([]contracts.SearchResult, 0, 3)
	if readmePath, ok := resolveExistingSeedFile("README.md"); ok {
		results = append(results, contracts.SearchResult{
			ID:       "file-readme",
			Type:     contracts.ResultFile,
			Title:    "README.md",
			Subtitle: "Fancun",
			Detail:   "项目说明、插件列表、截图贴图和桌面工具说明。",
			Icon:     "file",
			Tags:     []string{"Markdown", "文件"},
			Preview: contracts.PreviewDescriptor{
				Kind:     contracts.PreviewText,
				Title:    "README.md",
				Subtitle: "本地文件",
				Text:     "方寸（Fancun）是一款专为 Windows 打造的本地搜索与效率工具，集成了命令启动器、截图贴图、插件和桌面工具。",
				Meta: []contracts.LabelValue{
					{Label: "路径", Value: readmePath},
					{Label: "默认操作", Value: "打开文件 / 复制路径"},
				},
			},
			Actions: []contracts.PreviewAction{
				{ID: "open", Label: "打开文件", Icon: "open", Kind: contracts.ActionOpen, Shortcut: "Enter", Payload: map[string]interface{}{"path": readmePath}},
				{ID: "open_parent", Label: "打开所在文件夹", Icon: "folder", Kind: contracts.ActionOpenParent, Shortcut: "Ctrl+Enter", Payload: map[string]interface{}{"path": readmePath}},
				contracts.CopyAction("copy_path", "复制路径", readmePath, "Ctrl+Shift+C"),
			},
		})
	}
	results = append(results,
		contracts.SearchResult{
			ID:       "plugin-uuid",
			Type:     contracts.ResultPluginTrigger,
			Title:    "UUID 生成器",
			Subtitle: "插件 · uuid / guid",
			Detail:   "生成随机 UUID，结果只提供复制动作，不显示文件动作。",
			Icon:     "plugin",
			Tags:     []string{"插件", "复制结果"},
			Payload: map[string]interface{}{
				"pluginId": "uuid",
				"keyword":  "uuid",
				"commandSchema": map[string]interface{}{
					"usage":    "uuid [count]",
					"examples": []string{"uuid", "uuid 10", "guid 3"},
					"params": []map[string]interface{}{
						{"name": "count", "label": "数量", "placeholder": "默认 5，最大 50", "required": false},
					},
				},
			},
			Preview: contracts.PreviewDescriptor{
				Kind:     contracts.PreviewText,
				Title:    "UUID 生成器",
				Subtitle: "uuid [count]",
				Text:     "输入 uuid 或 guid 后生成 UUID，结果可直接复制。",
				Meta: []contracts.LabelValue{
					{Label: "示例", Value: "uuid 5"},
					{Label: "结果动作", Value: "生成后复制"},
				},
			},
			Actions: []contracts.PreviewAction{
				contracts.RunAction("prepare_command", "补全命令", "uuid", "Enter"),
				contracts.CopyAction("copy_command", "复制用法", "uuid [count]", ""),
			},
		},
		contracts.SearchResult{
			ID:       "settings-center",
			Type:     contracts.ResultSettings,
			Title:    "设置中心",
			Subtitle: "配置 / 主题 / 快捷键",
			Detail:   "打开设置中心，管理浅色/深色模式、快捷键、启动项、OCR 与截图设置。",
			Icon:     "settings",
			Score:    120,
			Tags:     []string{"设置", "配置", "偏好", "theme", "hotkey", "settings", "config"},
			Preview: contracts.PreviewDescriptor{
				Kind:     contracts.PreviewSettings,
				Title:    "设置中心",
				Subtitle: "配置入口",
				Text:     "从启动器打开设置中心；默认浅色，深色仅作为显式模式保留。",
				Meta: []contracts.LabelValue{
					{Label: "入口", Value: "Alt+Q -> 设置"},
					{Label: "主题", Value: "light / dark / system"},
				},
			},
			Actions: []contracts.PreviewAction{
				{
					ID:       "open_tool",
					Label:    "打开设置",
					Icon:     "settings",
					Kind:     contracts.ActionPlugin,
					Shortcut: "Enter",
					Payload: map[string]interface{}{
						"command": "open_settings",
					},
					Feedback: &contracts.ActionFeedback{SuccessLabel: "设置已打开", DurationMS: 1200},
				},
			},
		},
	)
	return results
}
