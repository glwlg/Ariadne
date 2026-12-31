package workdocs

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// SniffedCandidate represents a high-frequency candidate sensitive term discovered locally
// across filenames, document headers/sign-offs, and Excel sheet names.
type SniffedCandidate struct {
	Plaintext      string            `json:"plaintext"`
	Category       RedactionCategory `json:"category"`
	SuggestedAlias string            `json:"suggestedAlias"`
	HitCount       int               `json:"hitCount"`
	SampleSource   string            `json:"sampleSource"`
}

var (
	reSniffOrg    = regexp.MustCompile(`[\p{Han}A-Za-z0-9]{2,16}(?:有限责任公司|集团有限公司|股份有限公司|有限公司|集团|控股|科技|研究院|大数据中心|数据中心|数据集团|子公司|分公司|事业部)`)
	reSniffSystem = regexp.MustCompile(`[\p{Han}A-Za-z0-9]{2,12}(?:中台|平台|核心系统|业务系统|底座|项目|工程)`)
	reSniffPerson = regexp.MustCompile(`(?:负责人|联系人|作者|拟稿人|拟稿|审核人|审批人|编制人|签发人|汇报人|项目经理|客户经理)\s*[:：]\s*([\p{Han}]{2,4})`)
	reSniffHost   = regexp.MustCompile(`\b([a-zA-Z0-9](?:[a-zA-Z0-9\-]{0,30}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9\-]+)*\.(?:corp|internal|local|lan|intra|intranet)(?:\.[a-zA-Z0-9\-]+)*)\b`)
)

var sniffStopwords = map[string]struct{}{
	"有限公司": {}, "有限责任公司": {}, "集团有限公司": {}, "股份有限公司": {},
	"子公司": {}, "分公司": {}, "事业部": {}, "大数据中心": {}, "数据中心": {},
	"信息系统": {}, "业务系统": {}, "核心系统": {}, "管理系统": {}, "数据平台": {},
	"数字平台": {}, "应用平台": {}, "工作平台": {}, "基础平台": {}, "综合平台": {},
	"数据中台": {}, "业务中台": {}, "技术中台": {}, "智慧平台": {}, "测试项目": {},
	"建设项目": {}, "重点项目": {}, "研发项目": {}, "核心项目": {}, "工程项目": {},
	"公司集团": {}, "本集团": {}, "本公司": {}, "总公司": {},
}

// SniffWorkspaceCandidates performs a fast offline scan across filenames, Excel sheet names,
// document headers (first 600 runes), and footers/sign-offs (last 300 runes) to propose
// high-frequency organization names, project/system codenames, people, and internal hosts
// for 1-click onboarding.
func (s *Service) SniffWorkspaceCandidates(workspaceID string, limit int) []SniffedCandidate {
	if limit <= 0 {
		limit = 24
	}
	s.mu.RLock()
	existing := make(map[string]struct{}, len(s.dictEntries))
	for _, e := range s.dictEntries {
		existing[strings.ToLower(strings.TrimSpace(e.Plaintext))] = struct{}{}
	}
	docs := make([]Document, 0, len(s.docs))
	for _, d := range s.docs {
		if workspaceID != "" && d.WorkspaceID != workspaceID {
			continue
		}
		docs = append(docs, d)
	}
	s.mu.RUnlock()

	type acc struct {
		plain  string
		cat    RedactionCategory
		hits   int
		source string
	}
	stats := make(map[string]*acc)
	record := func(raw string, cat RedactionCategory, source string, weight int) {
		val := strings.TrimSpace(raw)
		runes := []rune(val)
		if len(runes) < 2 || len(runes) > 32 {
			return
		}
		lower := strings.ToLower(val)
		if _, stop := sniffStopwords[val]; stop {
			return
		}
		if _, exists := existing[lower]; exists {
			return
		}
		if strings.Contains(val, "⟪") || strings.Contains(val, "⟫") {
			return
		}
		if item, ok := stats[lower]; ok {
			item.hits += weight
			if !strings.Contains(item.source, source) {
				item.source += " / " + source
			}
			return
		}
		stats[lower] = &acc{plain: val, cat: cat, hits: weight, source: source}
	}

	scanText := func(text, source string, weight int) {
		if strings.TrimSpace(text) == "" {
			return
		}
		for _, m := range reSniffOrg.FindAllString(text, 16) {
			record(m, CatOrg, source, weight)
		}
		for _, m := range reSniffSystem.FindAllString(text, 12) {
			// Skip if already matched as org suffix.
			if reSniffOrg.MatchString(m) {
				continue
			}
			record(m, CatTerm, source, weight)
		}
		for _, sm := range reSniffPerson.FindAllStringSubmatch(text, 8) {
			if len(sm) >= 2 {
				record(sm[1], CatPerson, source, weight)
			}
		}
		for _, sm := range reSniffHost.FindAllStringSubmatch(text, 8) {
			if len(sm) >= 2 {
				record(sm[1], CatHost, source, weight)
			}
		}
	}

	for _, d := range docs {
		stem := strings.TrimSuffix(d.Name, filepath.Ext(d.Name))
		scanText(stem, "文件名", 2)
		for _, sheet := range d.SheetNames {
			scanText(sheet, "工作表名", 2)
		}
		if d.ExtractedText != "" {
			runes := []rune(d.ExtractedText)
			headEnd := len(runes)
			if headEnd > 600 {
				headEnd = 600
			}
			scanText(string(runes[:headEnd]), "文档抬头", 1)
			if len(runes) > 600 {
				tailStart := len(runes) - 300
				if tailStart < headEnd {
					tailStart = headEnd
				}
				scanText(string(runes[tailStart:]), "落款/正文", 1)
			}
		}
	}

	list := make([]*acc, 0, len(stats))
	for _, a := range stats {
		if a.hits >= 2 || a.cat == CatOrg || a.cat == CatHost {
			list = append(list, a)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].hits != list[j].hits {
			return list[i].hits > list[j].hits
		}
		return len([]rune(list[i].plain)) > len([]rune(list[j].plain))
	})
	if len(list) > limit {
		list = list[:limit]
	}

	// Assign readable suggested semantic aliases (公司A, 系统A, 人员_P01, 域名A...)
	orgIdx, sysIdx, personIdx, hostIdx := 0, 0, 0, 0
	alphaLabel := func(idx int) string {
		if idx < 26 {
			return string(rune('A' + idx))
		}
		return fmt.Sprintf("%02d", idx+1)
	}
	out := make([]SniffedCandidate, 0, len(list))
	for _, a := range list {
		alias := ""
		switch a.cat {
		case CatOrg:
			alias = "组织" + alphaLabel(orgIdx)
			orgIdx++
		case CatTerm:
			alias = "系统" + alphaLabel(sysIdx)
			sysIdx++
		case CatPerson:
			personIdx++
			alias = fmt.Sprintf("人员_P%02d", personIdx)
		case CatHost:
			hostIdx++
			alias = fmt.Sprintf("内网域名_%02d", hostIdx)
		}
		out = append(out, SniffedCandidate{
			Plaintext:      a.plain,
			Category:       a.cat,
			SuggestedAlias: alias,
			HitCount:       a.hits,
			SampleSource:   a.source,
		})
	}
	return out
}
