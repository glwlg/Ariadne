package workdocs

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// EnterpriseConfigPack is a shareable JSON configuration bundle for distributing
// company-level redaction dictionaries and intranet OCR settings via manual import/export
// without ever embedding sensitive organizational data in source code.
type EnterpriseConfigPack struct {
	SchemaVersion int                   `json:"schemaVersion"`
	PackName      string                `json:"packName"`
	PackVersion   string                `json:"packVersion,omitempty"`
	Description   string                `json:"description,omitempty"`
	ExportedAt    string                `json:"exportedAt,omitempty"`
	Rules         *BuiltInRulesConfig   `json:"rules,omitempty"`
	OCR           *EnterpriseOCRConfig  `json:"ocr,omitempty"`
	Entries       []EnterpriseDictEntry `json:"entries,omitempty"`
}

// EnterpriseOCRConfig holds optional intranet OCR service parameters imported/exported
// with an EnterpriseConfigPack. APIKey is stripped on export by default.
type EnterpriseOCRConfig struct {
	Enabled  bool   `json:"enabled"`
	Provider string `json:"provider"` // "openai-compatible" | "ollama" | "local"
	BaseURL  string `json:"baseUrl"`
	Model    string `json:"model"`
	APIKey   string `json:"apiKey,omitempty"`
}

// EnterpriseDictEntry defines one company dictionary item (optionally with a semantic
// alias such as "集团总部" -> ⟪集团总部⟫ and co-referenced aliases).
type EnterpriseDictEntry struct {
	Plaintext     string            `json:"plaintext"`
	Category      RedactionCategory `json:"category"`
	SemanticAlias string            `json:"semanticAlias,omitempty"`
	GroupAliases  []string          `json:"groupAliases,omitempty"`
	Rehydratable  *bool             `json:"rehydratable,omitempty"`
}

// EnterpriseImportResult summarizes the outcome of importing a company pack or CSV dictionary.
type EnterpriseImportResult struct {
	PackName        string `json:"packName"`
	PackVersion     string `json:"packVersion,omitempty"`
	ImportedEntries int    `json:"importedEntries"`
	SkippedEntries  int    `json:"skippedEntries"`
	ReplacedCompany int    `json:"replacedCompany"`
	AppliedRules    bool   `json:"appliedRules"`
	AppliedOCR      bool   `json:"appliedOcr"`
}

// ExportEnterprisePackJSON exports a clean EnterpriseConfigPack JSON bundle.
// When includePersonal is false, only company-layer entries are exported; when true,
// all curated dictionary entries are included. API keys are never exported by default.
func (s *Service) ExportEnterprisePackJSON(packName string, includePersonal bool, includeOCR bool) ([]byte, error) {
	if strings.TrimSpace(packName) == "" {
		packName = "企业脱敏配置包"
	}
	s.mu.RLock()
	rules := s.rules
	entries := append([]RedactionEntry(nil), s.dictEntries...)
	safeCfg := s.safeDeskCfg
	s.mu.RUnlock()

	pack := EnterpriseConfigPack{
		SchemaVersion: 1,
		PackName:      strings.TrimSpace(packName),
		PackVersion:   time.Now().Format("2006.01.02"),
		ExportedAt:    time.Now().Format(time.RFC3339),
		Rules:         &rules,
	}
	if includeOCR {
		pack.OCR = &EnterpriseOCRConfig{
			Enabled:  safeCfg.OCR.Enabled,
			Provider: safeCfg.OCR.Provider,
			BaseURL:  safeCfg.OCR.BaseURL,
			Model:    safeCfg.OCR.Model,
		}
	}
	for _, e := range entries {
		if !includePersonal && e.Source != "company" {
			continue
		}
		rehyd := e.Rehydratable
		item := EnterpriseDictEntry{
			Plaintext:    e.Plaintext,
			Category:     e.Category,
			Rehydratable: &rehyd,
		}
		if IsSemanticToken(e.Token) {
			item.SemanticAlias = TokenInnerLabel(e.Token)
		}
		pack.Entries = append(pack.Entries, item)
	}
	return json.MarshalIndent(pack, "", "  ")
}

// ImportEnterprisePack imports either a JSON EnterpriseConfigPack or a UTF-8 CSV
// (`明文,分类,语义代号`). When replaceCompanyLayer is true, previous `company` layer entries
// are replaced cleanly while preserving all `personal` entries untouched.
func (s *Service) ImportEnterprisePack(raw []byte, replaceCompanyLayer bool) (EnterpriseImportResult, error) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return EnterpriseImportResult{}, errors.New("导入内容为空")
	}

	var pack EnterpriseConfigPack
	if trimmed[0] == '{' {
		if err := json.Unmarshal(trimmed, &pack); err != nil {
			return EnterpriseImportResult{}, fmt.Errorf("解析企业配置包 JSON 失败: %w", err)
		}
	} else {
		// Parse CSV: columns = plaintext, category (optional), semanticAlias (optional)
		parsed, err := parseEnterpriseDictCSV(trimmed)
		if err != nil {
			return EnterpriseImportResult{}, err
		}
		pack = EnterpriseConfigPack{
			SchemaVersion: 1,
			PackName:      "CSV 词库导入",
			Entries:       parsed,
		}
	}

	res := EnterpriseImportResult{
		PackName:    pack.PackName,
		PackVersion: pack.PackVersion,
	}

	if replaceCompanyLayer {
		res.ReplacedCompany = s.removeCompanyLayerEntries()
	}

	for _, item := range pack.Entries {
		plain := strings.TrimSpace(item.Plaintext)
		if plain == "" {
			continue
		}
		cat := normalizeRedactionCategory(item.Category)
		rehyd := cat != CatSecret
		if item.Rehydratable != nil && cat != CatSecret {
			rehyd = *item.Rehydratable
		}
		alias := strings.TrimSpace(item.SemanticAlias)
		lead, err := s.AddRedactionEntryWithOptions(plain, cat, alias, "company", rehyd)
		if err != nil {
			res.SkippedEntries++
			continue
		}
		res.ImportedEntries++

		for idx, extra := range item.GroupAliases {
			extra = strings.TrimSpace(extra)
			if extra == "" || extra == plain {
				continue
			}
			subAlias := ""
			if alias != "" {
				subAlias = fmt.Sprintf("%s_%d", alias, idx+1)
			}
			if _, err := s.AddRedactionEntryWithOptions(extra, cat, subAlias, "company", rehyd); err == nil {
				res.ImportedEntries++
			} else {
				res.SkippedEntries++
			}
			_ = lead
		}
	}

	if pack.Rules != nil {
		if err := s.UpdateBuiltInRules(*pack.Rules); err == nil {
			res.AppliedRules = true
		}
	}
	if pack.OCR != nil {
		cfg := s.SafeDeskConfig()
		cfg.OCR.Enabled = pack.OCR.Enabled
		if strings.TrimSpace(pack.OCR.Provider) != "" {
			cfg.OCR.Provider = strings.TrimSpace(pack.OCR.Provider)
		}
		cfg.OCR.BaseURL = strings.TrimSpace(pack.OCR.BaseURL)
		cfg.OCR.Model = strings.TrimSpace(pack.OCR.Model)
		if strings.TrimSpace(pack.OCR.APIKey) != "" {
			cfg.OCR.APIKey = strings.TrimSpace(pack.OCR.APIKey)
		}
		if err := s.UpdateSafeDeskConfig(cfg); err == nil {
			res.AppliedOCR = true
		}
	}

	s.recordCompliance("enterprise_pack", "import_pack", pack.PackName, res.ImportedEntries, nil, 0, "passed",
		fmt.Sprintf("导入公司词条 %d 条，规则更新=%t，OCR配置=%t", res.ImportedEntries, res.AppliedRules, res.AppliedOCR))
	return res, nil
}

func parseEnterpriseDictCSV(raw []byte) ([]EnterpriseDictEntry, error) {
	r := csv.NewReader(bytes.NewReader(raw))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("解析 CSV 词库失败: %w", err)
	}
	out := make([]EnterpriseDictEntry, 0, len(rows))
	for i, row := range rows {
		if len(row) == 0 {
			continue
		}
		plain := strings.TrimSpace(row[0])
		if plain == "" {
			continue
		}
		if i == 0 && (strings.EqualFold(plain, "plaintext") || plain == "明文" || plain == "敏感词") {
			continue
		}
		cat := CatTerm
		if len(row) >= 2 && strings.TrimSpace(row[1]) != "" {
			cat = parseCategoryString(row[1])
		}
		alias := ""
		if len(row) >= 3 {
			alias = strings.TrimSpace(row[2])
		}
		out = append(out, EnterpriseDictEntry{
			Plaintext:     plain,
			Category:      cat,
			SemanticAlias: alias,
		})
	}
	return out, nil
}

func normalizeRedactionCategory(cat RedactionCategory) RedactionCategory {
	switch cat {
	case CatOrg, CatPerson, CatTerm, CatHost, CatIP, CatPhone, CatEmail, CatIDCard, CatSecret:
		return cat
	default:
		return CatTerm
	}
}

func parseCategoryString(raw string) RedactionCategory {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "org", "组织", "公司", "客户", "组织/客户":
		return CatOrg
	case "person", "人名", "姓名", "人员":
		return CatPerson
	case "host", "域名", "内网域名", "主机":
		return CatHost
	case "ip", "内网 ip", "内网ip":
		return CatIP
	case "phone", "手机号", "电话":
		return CatPhone
	case "email", "邮箱":
		return CatEmail
	case "id_card", "id", "身份证":
		return CatIDCard
	case "secret", "密钥", "密码", "高危密钥":
		return CatSecret
	default:
		return CatTerm
	}
}
