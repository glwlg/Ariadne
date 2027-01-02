package workdocs

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	reToken            = regexp.MustCompile(`⟪([A-Z]+)_(\d{3,})(?:_(\d{2,}))?⟫`)
	reSemanticNumbered = regexp.MustCompile(`^⟪([^⟪⟫\r\n]+?)_(\d{2,})⟫$`)
	reAnyToken         = regexp.MustCompile(`⟪([^⟪⟫\r\n]{1,48})⟫`)
	reTolerantToken = regexp.MustCompile(`⟪([^⟪⟫\r\n]{1,48})⟫|<<([^<>\r\n]{1,48})>>|【([^【】\r\n]{1,48})】`)
	rePhoneCN       = regexp.MustCompile(`(?:^|[^0-9])(1[3-9]\d{9})(?:$|[^0-9])`)
	reIDCardCN    = regexp.MustCompile(`(?:^|[^0-9A-Za-z])([1-9]\d{5}(?:19|20)\d{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])\d{3}[0-9Xx])(?:$|[^0-9A-Za-z])`)
	reEmail       = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	reIPv4        = regexp.MustCompile(`(?:^|[^0-9.])((?:25[0-5]|2[0-4]\d|1?\d?\d)(?:\.(?:25[0-5]|2[0-4]\d|1?\d?\d)){3})(?:$|[^0-9.])`)
	reSecretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9\-._~+/]+=*\b`),
		regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{16,}\b`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`\bLTAI[A-Za-z0-9]{12,}\b`),
		regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`),
		regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\b`),
		regexp.MustCompile(`(?i)\b(?:mysql|postgres|postgresql|redis|mongodb|amqp)://[^\s"'<>]+`),
		regexp.MustCompile(`(?i)\bjdbc:[a-z0-9:]+//[^\s"'<>]+`),
	}
)

func CategoryTokenPrefix(cat RedactionCategory) string {
	switch cat {
	case CatOrg:
		return "ORG"
	case CatPerson:
		return "PERSON"
	case CatTerm:
		return "TERM"
	case CatHost:
		return "HOST"
	case CatIP:
		return "IP"
	case CatPhone:
		return "PHONE"
	case CatEmail:
		return "EMAIL"
	case CatIDCard:
		return "ID"
	case CatSecret:
		return "SECRET"
	default:
		return "TERM"
	}
}

// ParseTokenParts splits tokens like `⟪ORG_001⟫` (aliasSeq=0) or
// `⟪ORG_001_002⟫` (aliasSeq=2) into their deterministic prefix, base number, and optional alias number.
func ParseTokenParts(token string) (prefix string, baseSeq int, aliasSeq int, ok bool) {
	m := reToken.FindStringSubmatch(token)
	if len(m) != 4 {
		return "", 0, 0, false
	}
	base, err := strconv.Atoi(m[2])
	if err != nil {
		return "", 0, 0, false
	}
	alias := 0
	if m[3] != "" {
		a, err := strconv.Atoi(m[3])
		if err != nil {
			return "", 0, 0, false
		}
		alias = a
	}
	return m[1], base, alias, true
}

// ParseSemanticTokenParts splits numbered semantic tokens like `⟪集团总部_001⟫` (seq=1, root)
// or `⟪集团总部_002⟫` (seq=2, group alias). Returns ok=false for coded tokens (`⟪ORG_001⟫`).
func ParseSemanticTokenParts(token string) (base string, seq int, ok bool) {
	if reToken.MatchString(token) {
		return "", 0, false
	}
	m := reSemanticNumbered.FindStringSubmatch(token)
	if len(m) != 3 {
		return "", 0, false
	}
	b := strings.TrimSpace(m[1])
	n, err := strconv.Atoi(m[2])
	if b == "" || err != nil || n <= 0 {
		return "", 0, false
	}
	return b, n, true
}

// TokenGroupBase returns the shared entity group key for both coded tokens
// (`⟪ORG_001⟫` / `⟪ORG_001_001⟫` -> `"ORG_001"`) and numbered semantic tokens
// (`⟪集团总部_001⟫` / `⟪集团总部_002⟫` -> `"集团总部"`).
func TokenGroupBase(token string) string {
	if m := reToken.FindStringSubmatch(token); len(m) == 4 {
		return m[1] + "_" + m[2]
	}
	if base, _, ok := ParseSemanticTokenParts(token); ok {
		return base
	}
	return ""
}

// TokenIsGroupAlias reports whether token is a sub-alias inside a sensitive word group.
// For coded groups, `_001`/`_002` suffixes after `ORG_001` are aliases.
// For numbered semantic groups, `_001` is the root and `_002`/`_003`... are aliases.
func TokenIsGroupAlias(token string) bool {
	if _, _, aliasSeq, ok := ParseTokenParts(token); ok {
		return aliasSeq > 0
	}
	if _, seq, ok := ParseSemanticTokenParts(token); ok {
		return seq > 1
	}
	return false
}

// TokenGroupSortSeq returns the within-group sort order (0 for root, 1+ for child aliases).
func TokenGroupSortSeq(token string) int {
	if _, _, aliasSeq, ok := ParseTokenParts(token); ok {
		return aliasSeq
	}
	if _, seq, ok := ParseSemanticTokenParts(token); ok {
		if seq <= 1 {
			return 0
		}
		return seq
	}
	return 0
}

func isCodedGroupBase(base string) bool {
	return reToken.MatchString("⟪" + base + "⟫")
}

func groupRootTokenForBase(base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}
	if isCodedGroupBase(base) {
		return "⟪" + base + "⟫"
	}
	return fmt.Sprintf("⟪%s_001⟫", base)
}

func groupAliasTokenForBase(base string, childIdx1Based int) string {
	base = strings.TrimSpace(base)
	if childIdx1Based < 1 {
		childIdx1Based = 1
	}
	if isCodedGroupBase(base) {
		return fmt.Sprintf("⟪%s_%03d⟫", base, childIdx1Based)
	}
	return fmt.Sprintf("⟪%s_%03d⟫", base, childIdx1Based+1)
}

// CategoryForTokenPrefix maps a token prefix ("ORG", "PERSON", ...) back to its category.
func CategoryForTokenPrefix(prefix string) (RedactionCategory, bool) {
	switch strings.ToUpper(strings.TrimSpace(prefix)) {
	case "ORG":
		return CatOrg, true
	case "PERSON":
		return CatPerson, true
	case "TERM":
		return CatTerm, true
	case "HOST":
		return CatHost, true
	case "IP":
		return CatIP, true
	case "PHONE":
		return CatPhone, true
	case "EMAIL":
		return CatEmail, true
	case "ID":
		return CatIDCard, true
	case "SECRET":
		return CatSecret, true
	default:
		return "", false
	}
}

func tokenMatchesCategory(token string, cat RedactionCategory) bool {
	if IsSemanticToken(token) {
		return true
	}
	prefix, _, _, ok := ParseTokenParts(token)
	if !ok {
		return false
	}
	return prefix == CategoryTokenPrefix(cat)
}

// FormatSemanticToken normalizes a user-supplied semantic alias (e.g. "集团总部", "子公司A")
// into a canonical numbered delimited token ("⟪集团总部_001⟫"). If the input already carries
// a numeric suffix (e.g. "集团总部_002") it is preserved cleanly without double-numbering.
func FormatSemanticToken(alias string) string {
	s := strings.TrimSpace(alias)
	for _, pair := range [][2]string{{"⟪", "⟫"}, {"<<", ">>"}, {"【", "】"}, {"[", "]"}} {
		if strings.HasPrefix(s, pair[0]) && strings.HasSuffix(s, pair[1]) {
			s = strings.TrimSpace(s[len(pair[0]) : len(s)-len(pair[1])])
		}
	}
	s = strings.NewReplacer("\r", "", "\n", "", "\t", " ", "⟪", "", "⟫", "").Replace(s)
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) > 44 {
		s = string(runes[:44])
	}
	cand := "⟪" + s + "⟫"
	if reToken.MatchString(cand) || reSemanticNumbered.MatchString(cand) {
		return cand
	}
	return "⟪" + s + "_001⟫"
}

// IsSemanticToken reports whether token is a valid delimited semantic alias (e.g. ⟪集团总部⟫)
// distinct from standard auto-numbered coded tokens (e.g. ⟪ORG_001⟫).
func IsSemanticToken(token string) bool {
	if !strings.HasPrefix(token, "⟪") || !strings.HasSuffix(token, "⟫") {
		return false
	}
	if reToken.MatchString(token) {
		return false
	}
	inner := strings.TrimSpace(token[len("⟪") : len(token)-len("⟫")])
	return inner != "" && !strings.ContainsAny(inner, "\r\n⟪⟫")
}

// TokenInnerLabel strips the outer ⟪⟫ delimiters for concise UI display.
func TokenInnerLabel(token string) string {
	if strings.HasPrefix(token, "⟪") && strings.HasSuffix(token, "⟫") {
		return token[len("⟪") : len(token)-len("⟫")]
	}
	return token
}

func nextTokenForEntries(entries []RedactionEntry, cat RedactionCategory) string {
	prefix := CategoryTokenPrefix(cat)
	used := make(map[string]struct{}, len(entries))
	usedBases := make(map[string]struct{}, len(entries))
	maxSeq := 0
	for _, e := range entries {
		used[e.Token] = struct{}{}
		if base := TokenGroupBase(e.Token); base != "" {
			usedBases[base] = struct{}{}
		}
		if p, baseSeq, _, ok := ParseTokenParts(e.Token); ok && p == prefix && baseSeq > maxSeq {
			maxSeq = baseSeq
		}
	}
	next := maxSeq + 1
	for {
		base := fmt.Sprintf("%s_%03d", prefix, next)
		cand := fmt.Sprintf("⟪%s⟫", base)
		_, tokExists := used[cand]
		_, baseExists := usedBases[base]
		if !tokExists && !baseExists {
			return cand
		}
		next++
	}
}

func nextAliasTokenForGroup(entries []RedactionEntry, base string) string {
	base = strings.TrimSpace(base)
	used := make(map[string]struct{}, len(entries))
	coded := isCodedGroupBase(base)
	maxSeq := 0
	if !coded {
		// Semantic group roots occupy _001, so child aliases start at _002.
		maxSeq = 1
	}
	for _, e := range entries {
		used[e.Token] = struct{}{}
		if TokenGroupBase(e.Token) != base {
			continue
		}
		if coded {
			if _, _, aliasSeq, ok := ParseTokenParts(e.Token); ok && aliasSeq > maxSeq {
				maxSeq = aliasSeq
			}
		} else {
			if _, seq, ok := ParseSemanticTokenParts(e.Token); ok && seq > maxSeq {
				maxSeq = seq
			}
		}
	}
	next := maxSeq + 1
	for {
		cand := fmt.Sprintf("⟪%s_%03d⟫", base, next)
		if _, exists := used[cand]; !exists {
			return cand
		}
		next++
	}
}

// SplitAliasPlaintexts parses user input such as "国联 | 无锡国联 | 国联集团" into deduplicated aliases.
func SplitAliasPlaintexts(raw string) []string {
	replacer := strings.NewReplacer("｜", "|", "\r\n", "|", "\n", "|", "\r", "|", "；", "|", ";", "|")
	normalized := replacer.Replace(raw)
	parts := strings.Split(normalized, "|")
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

// ExtractSameEntityGroups inspects redacted text and returns sorted groups of >=2 distinct tokens
// sharing the same base entity prefix (e.g. ["⟪ORG_001⟫", "⟪ORG_001_001⟫"] or ["⟪集团总部_001⟫", "⟪集团总部_002⟫"]).
// Zero plaintext is ever included; this gives LLMs unambiguous entity co-reference cues.
func ExtractSameEntityGroups(text string) [][]string {
	if text == "" || !strings.Contains(text, "⟪") {
		return nil
	}
	byBase := make(map[string]map[string]struct{})
	for _, tok := range reAnyToken.FindAllString(text, -1) {
		base := TokenGroupBase(tok)
		if base == "" {
			continue
		}
		if _, ok := byBase[base]; !ok {
			byBase[base] = make(map[string]struct{})
		}
		byBase[base][tok] = struct{}{}
	}
	bases := make([]string, 0, len(byBase))
	for base, set := range byBase {
		if len(set) >= 2 {
			bases = append(bases, base)
		}
	}
	if len(bases) == 0 {
		return nil
	}
	sort.Strings(bases)
	groups := make([][]string, 0, len(bases))
	for _, base := range bases {
		toks := make([]string, 0, len(byBase[base]))
		for tok := range byBase[base] {
			toks = append(toks, tok)
		}
		sort.Slice(toks, func(i, j int) bool {
			si := TokenGroupSortSeq(toks[i])
			sj := TokenGroupSortSeq(toks[j])
			if si != sj {
				return si < sj
			}
			return toks[i] < toks[j]
		})
		groups = append(groups, toks)
	}
	return groups
}

func CategoryDisplayName(cat RedactionCategory) string {
	switch cat {
	case CatOrg:
		return "组织/客户"
	case CatPerson:
		return "人名"
	case CatTerm:
		return "系统/项目代号"
	case CatHost:
		return "内网域名"
	case CatIP:
		return "内网 IP"
	case CatPhone:
		return "手机号"
	case CatEmail:
		return "邮箱"
	case CatIDCard:
		return "身份证"
	case CatSecret:
		return "高危密钥"
	default:
		return "自定义"
	}
}

// Redactor performs deterministic bidirectional tokenization against a single
// global dictionary plus built-in structural detectors.
type Redactor struct {
	mu            sync.RWMutex
	rules         BuiltInRulesConfig
	entries       []RedactionEntry
	byPlain       map[string]RedactionEntry
	byToken       map[string]RedactionEntry
	modelByPlain  map[string]RedactionEntry // runtime-only tokens from local NER (never pollute global dict)
	prefixSeq     map[string]int
	onAutoLearn    func(entry RedactionEntry)
	onRuntimeToken func(entry RedactionEntry)
	extraDetector  func(input string) []LocalModelSpan
}

func (r *Redactor) SetExtraDetector(fn func(input string) []LocalModelSpan) {
	r.mu.Lock()
	r.extraDetector = fn
	r.mu.Unlock()
}

func (r *Redactor) SetOnRuntimeToken(fn func(entry RedactionEntry)) {
	r.mu.Lock()
	r.onRuntimeToken = fn
	r.mu.Unlock()
}

// LoadRuntimeTokens restores previously assigned reversible ephemeral tokens (e.g. ⟪IP_004⟫)
// into memory so deterministic token numbering and overwrite rehydration survive app restarts
// without polluting the user-curated Global Dictionary.
func (r *Redactor) LoadRuntimeTokens(entries []RedactionEntry) {
	if len(entries) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.modelByPlain == nil {
		r.modelByPlain = make(map[string]RedactionEntry, len(entries))
	}
	for _, e := range entries {
		e.Plaintext = strings.TrimSpace(e.Plaintext)
		if e.Plaintext == "" || e.Token == "" || !e.Rehydratable || e.Category == CatSecret {
			continue
		}
		if _, inDict := r.byPlain[e.Plaintext]; inDict {
			continue
		}
		if _, tokUsed := r.byToken[e.Token]; tokUsed {
			continue
		}
		e.GroupKey = TokenGroupBase(e.Token)
		e.IsGroupAlias = TokenIsGroupAlias(e.Token)
		e.BuiltIn = true
		r.trackTokenSeqLocked(e.Token)
		r.modelByPlain[e.Plaintext] = e
		r.byToken[e.Token] = e
	}
}

func NewRedactor(rules BuiltInRulesConfig, entries []RedactionEntry, onAutoLearn func(RedactionEntry)) *Redactor {
	r := &Redactor{
		rules:       rules,
		onAutoLearn: onAutoLearn,
	}
	r.Reload(rules, entries)
	return r
}

func (r *Redactor) Reload(rules BuiltInRulesConfig, entries []RedactionEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	prevEphemeral := r.modelByPlain
	r.rules = rules
	r.entries = make([]RedactionEntry, 0, len(entries))
	r.byPlain = make(map[string]RedactionEntry, len(entries))
	r.byToken = make(map[string]RedactionEntry, len(entries))
	r.modelByPlain = make(map[string]RedactionEntry, len(prevEphemeral))
	r.prefixSeq = make(map[string]int)

	for _, e := range entries {
		e.Plaintext = strings.TrimSpace(e.Plaintext)
		if e.Plaintext == "" {
			continue
		}
		if e.Category == CatSecret {
			e.Rehydratable = false
		}
		if e.Token == "" {
			e.Token = r.nextTokenLocked(e.Category)
		} else {
			r.trackTokenSeqLocked(e.Token)
		}
		e.GroupKey = TokenGroupBase(e.Token)
		e.IsGroupAlias = TokenIsGroupAlias(e.Token)
		r.entries = append(r.entries, e)
		r.byPlain[e.Plaintext] = e
		r.byToken[e.Token] = e
	}
	// Preserve session-scoped runtime tokens (built-in regex / local NER) that do not collide
	// with explicit dictionary entries so active MCP overwrite rehydration stays deterministic.
	for plain, ep := range prevEphemeral {
		if _, inDict := r.byPlain[plain]; inDict {
			continue
		}
		if _, tokUsed := r.byToken[ep.Token]; tokUsed {
			continue
		}
		r.trackTokenSeqLocked(ep.Token)
		r.modelByPlain[plain] = ep
		r.byToken[ep.Token] = ep
	}
	// Longest plaintext first prevents partial prefix collisions.
	sort.Slice(r.entries, func(i, j int) bool {
		li, lj := len([]rune(r.entries[i].Plaintext)), len([]rune(r.entries[j].Plaintext))
		if li != lj {
			return li > lj
		}
		return r.entries[i].Plaintext < r.entries[j].Plaintext
	})
}

func (r *Redactor) trackTokenSeqLocked(token string) {
	prefix, baseSeq, _, ok := ParseTokenParts(token)
	if !ok {
		return
	}
	if baseSeq > r.prefixSeq[prefix] {
		r.prefixSeq[prefix] = baseSeq
	}
}

func (r *Redactor) nextTokenLocked(cat RedactionCategory) string {
	prefix := CategoryTokenPrefix(cat)
	next := r.prefixSeq[prefix] + 1
	for {
		cand := fmt.Sprintf("⟪%s_%03d⟫", prefix, next)
		if _, exists := r.byToken[cand]; !exists {
			r.prefixSeq[prefix] = next
			return cand
		}
		next++
	}
}

func (r *Redactor) ensureEntry(plaintext string, cat RedactionCategory, builtIn bool, rehydratable bool) RedactionEntry {
	plaintext = strings.TrimSpace(plaintext)
	r.mu.RLock()
	if existing, ok := r.byPlain[plaintext]; ok {
		r.mu.RUnlock()
		return existing
	}
	r.mu.RUnlock()

	r.mu.Lock()
	if existing, ok := r.byPlain[plaintext]; ok {
		r.mu.Unlock()
		return existing
	}
	if cat == CatSecret {
		rehydratable = false
	}
	tok := r.nextTokenLocked(cat)
	entry := RedactionEntry{
		ID:           "red_" + shortHex(string(cat)+":"+plaintext),
		Plaintext:    plaintext,
		Category:     cat,
		Token:        tok,
		GroupKey:     TokenGroupBase(tok),
		IsGroupAlias: TokenIsGroupAlias(tok),
		Rehydratable: rehydratable,
		BuiltIn:      builtIn,
		CreatedAt:    time.Now().Unix(),
	}
	r.entries = append(r.entries, entry)
	r.byPlain[plaintext] = entry
	r.byToken[tok] = entry
	sort.Slice(r.entries, func(i, j int) bool {
		li, lj := len([]rune(r.entries[i].Plaintext)), len([]rune(r.entries[j].Plaintext))
		if li != lj {
			return li > lj
		}
		return r.entries[i].Plaintext < r.entries[j].Plaintext
	})
	cb := r.onAutoLearn
	r.mu.Unlock()

	if cb != nil {
		cb(entry)
	}
	return entry
}

// ensureEphemeralEntry allocates a deterministic in-memory token for local NER fallback
// detections without adding the plaintext to the global Pass-2 substring dictionary or SQLite.
// That guarantees model detections only replace the exact in-context span (never corrupting
// unrelated cells/numbers across other documents) while still supporting local hover & rehydration.
func (r *Redactor) ensureEphemeralEntry(plaintext string, cat RedactionCategory, rehydratable bool) RedactionEntry {
	plaintext = strings.TrimSpace(plaintext)
	r.mu.RLock()
	if existing, ok := r.byPlain[plaintext]; ok {
		r.mu.RUnlock()
		return existing
	}
	if existing, ok := r.modelByPlain[plaintext]; ok {
		r.mu.RUnlock()
		return existing
	}
	r.mu.RUnlock()

	r.mu.Lock()
	if existing, ok := r.byPlain[plaintext]; ok {
		r.mu.Unlock()
		return existing
	}
	if existing, ok := r.modelByPlain[plaintext]; ok {
		r.mu.Unlock()
		return existing
	}
	if cat == CatSecret {
		rehydratable = false
	}
	tok := r.nextTokenLocked(cat)
	entry := RedactionEntry{
		ID:           "ner_" + shortHex(string(cat)+":"+plaintext),
		Plaintext:    plaintext,
		Category:     cat,
		Token:        tok,
		GroupKey:     TokenGroupBase(tok),
		IsGroupAlias: TokenIsGroupAlias(tok),
		Rehydratable: rehydratable,
		BuiltIn:      true,
		CreatedAt:    time.Now().Unix(),
	}
	if r.modelByPlain == nil {
		r.modelByPlain = make(map[string]RedactionEntry)
	}
	r.modelByPlain[plaintext] = entry
	r.byToken[tok] = entry
	cb := r.onRuntimeToken
	r.mu.Unlock()

	if cb != nil && entry.Rehydratable && entry.Category != CatSecret {
		cb(entry)
	}
	return entry
}

type rawMatch struct {
	start int
	end   int
	entry RedactionEntry
}

func (r *Redactor) RedactText(input string) RedactResult {
	return r.redactText(input, true, false)
}

func (r *Redactor) redactText(input string, allowExtra bool, isPath bool) RedactResult {
	if input == "" {
		return RedactResult{}
	}
	r.mu.RLock()
	rules := r.rules
	custom := make([]RedactionEntry, len(r.entries))
	copy(custom, r.entries)
	extra := r.extraDetector
	r.mu.RUnlock()

	occupied := make([]bool, len(input))
	var matches []rawMatch

	claim := func(start, end int, entry RedactionEntry) bool {
		if start < 0 || end <= start || end > len(input) {
			return false
		}
		for i := start; i < end; i++ {
			if occupied[i] {
				return false
			}
		}
		for i := start; i < end; i++ {
			occupied[i] = true
		}
		matches = append(matches, rawMatch{start: start, end: end, entry: entry})
		return true
	}

	// Pass 1: Protect all already-redacted tokens (coded AND semantic, e.g. ⟪集团总部_001⟫)
	// so Pass 2 dictionary matching never corrupts existing delimited tokens.
	for _, loc := range reAnyToken.FindAllStringIndex(input, -1) {
		for i := loc[0]; i < loc[1]; i++ {
			occupied[i] = true
		}
	}

	var lines []lineSpan
	if !isPath {
		lines = splitLineSpans(input)
		// Pass 1.5: Markdown pipe-table whole-cell redaction for sensitive columns (密码/密钥/Secret/Token/AK/SK/身份证/手机号).
		// Runs before dictionary substring matching so a password cell is never partially sliced by a short dict word.
		r.claimMarkdownTableSecrets(input, lines, rules, occupied, claim)

		// Pass 1.8: Built-in high-risk secrets & credentials (PEM keys, URL user:pass, GitLab/Cloud tokens,
		// SQL passwords, KV assignments, account/password pairs, standalone complex passwords, Base64 user:pass, 32/64 hex keys).
		// Runtime-only (never persisted to user dict & never rehydratable); runs before Pass 2 so short dictionary
		// terms never slice credentials and leak trailing digits/symbols.
		if rules.Secret {
			r.claimBuiltInSecrets(input, lines, occupied, claim)
		}
	}

	// Pass 2: Global dictionary entries (longest-first, ASCII case-insensitive for Latin terms).
	var asciiFolded string
	asciiFoldBuilt := false
	for _, entry := range custom {
		needle := entry.Plaintext
		if needle == "" {
			continue
		}
		if hasASCIILetter(needle) {
			if !asciiFoldBuilt {
				asciiFolded = foldASCIIBytes(input)
				asciiFoldBuilt = true
			}
			foldedNeedle := foldASCIIBytes(needle)
			offset := 0
			for {
				idx := strings.Index(asciiFolded[offset:], foldedNeedle)
				if idx < 0 {
					break
				}
				s := offset + idx
				e := s + len(foldedNeedle)
				claim(s, e, entry)
				offset = e
			}
			continue
		}
		offset := 0
		for {
			idx := strings.Index(input[offset:], needle)
			if idx < 0 {
				break
			}
			s := offset + idx
			e := s + len(needle)
			claim(s, e, entry)
			offset = e
		}
	}

	// Pass 3: Legacy built-in regex fallback patterns (e.g. bare connection URLs without userinfo).
	if rules.Secret && !isPath {
		for _, re := range reSecretPatterns {
			for _, loc := range re.FindAllStringIndex(input, -1) {
				val := input[loc[0]:loc[1]]
				if !overlaps(occupied, loc[0], loc[1]) {
					entry := r.ensureEphemeralEntry(val, CatSecret, false)
					claim(loc[0], loc[1], entry)
				}
			}
		}
	}

	// Pass 4: Built-in structured PII & network addresses (runtime-only tokens; no double-interception in dict).
	if rules.Email {
		for _, loc := range reEmail.FindAllStringIndex(input, -1) {
			if !overlaps(occupied, loc[0], loc[1]) {
				entry := r.ensureEphemeralEntry(input[loc[0]:loc[1]], CatEmail, true)
				claim(loc[0], loc[1], entry)
			}
		}
	}
	if rules.IP {
		for _, loc := range reIPv4.FindAllStringSubmatchIndex(input, -1) {
			s, e := loc[2], loc[3]
			val := input[s:e]
			if val == "0.0.0.0" || val == "127.0.0.1" {
				continue
			}
			if !overlaps(occupied, s, e) {
				entry := r.ensureEphemeralEntry(val, CatIP, true)
				claim(s, e, entry)
			}
		}
		if !isPath {
			r.claimInternalHosts(input, lines, occupied, claim)
		}
	}
	if rules.IDCard {
		for _, loc := range reIDCardCN.FindAllStringSubmatchIndex(input, -1) {
			s, e := loc[2], loc[3]
			if !overlaps(occupied, s, e) {
				entry := r.ensureEphemeralEntry(input[s:e], CatIDCard, true)
				claim(s, e, entry)
			}
		}
	}
	if rules.Phone {
		for _, loc := range rePhoneCN.FindAllStringSubmatchIndex(input, -1) {
			s, e := loc[2], loc[3]
			if !overlaps(occupied, s, e) {
				entry := r.ensureEphemeralEntry(input[s:e], CatPhone, true)
				claim(s, e, entry)
			}
		}
	}

	// Pass 5: Optional on-device NER model fallback (e.g. AstrLink Guard).
	// Uses ephemeral runtime tokens so context-dependent NER spans never pollute the global dictionary.
	if allowExtra && !isPath && extra != nil {
		for _, sp := range extra(input) {
			if sp.Start >= 0 && sp.End > sp.Start && sp.End <= len(input) && !overlaps(occupied, sp.Start, sp.End) {
				val := strings.TrimSpace(input[sp.Start:sp.End])
				if val == "" {
					continue
				}
				entry := r.ensureEphemeralEntry(val, sp.Category, sp.Rehydratable)
				claim(sp.Start, sp.End, entry)
			}
		}
	}

	if len(matches) == 0 {
		return RedactResult{RedactedText: input}
	}

	sort.Slice(matches, func(i, j int) bool {
		return matches[i].start < matches[j].start
	})

	var out strings.Builder
	out.Grow(len(input) + len(matches)*8)
	spans := make([]RedactionSpan, 0, len(matches))
	cursor := 0
	for _, m := range matches {
		if m.start < cursor {
			continue
		}
		out.WriteString(input[cursor:m.start])
		spanStart := out.Len()
		out.WriteString(m.entry.Token)
		spanEnd := out.Len()
		spans = append(spans, RedactionSpan{
			Start:        spanStart,
			End:          spanEnd,
			OrigStart:    m.start,
			OrigEnd:      m.end,
			Token:        m.entry.Token,
			Plaintext:    m.entry.Plaintext,
			Category:     m.entry.Category,
			Rehydratable: m.entry.Rehydratable,
		})
		cursor = m.end
	}
	out.WriteString(input[cursor:])

	return RedactResult{
		RedactedText: out.String(),
		Spans:        spans,
		HitCount:     len(spans),
	}
}

func (r *Redactor) RehydrateText(input string) RehydrateResult {
	if input == "" {
		return RehydrateResult{RestoredText: input}
	}
	if !strings.Contains(input, "⟪") && !strings.Contains(input, "<<") && !strings.Contains(input, "【") {
		return RehydrateResult{RestoredText: input}
	}
	r.mu.RLock()
	byToken := make(map[string]RedactionEntry, len(r.byToken))
	for k, v := range r.byToken {
		byToken[k] = v
	}
	r.mu.RUnlock()

	restoredCount := 0
	blockedSecrets := 0
	replaced := reTolerantToken.ReplaceAllStringFunc(input, func(match string) string {
		inner := ""
		switch {
		case strings.HasPrefix(match, "⟪") && strings.HasSuffix(match, "⟫"):
			inner = match[len("⟪") : len(match)-len("⟫")]
		case strings.HasPrefix(match, "<<") && strings.HasSuffix(match, ">>"):
			inner = match[2 : len(match)-2]
		case strings.HasPrefix(match, "【") && strings.HasSuffix(match, "】"):
			inner = match[len("【") : len(match)-len("】")]
		default:
			return match
		}
		canonical := "⟪" + strings.TrimSpace(inner) + "⟫"
		entry, ok := byToken[canonical]
		if !ok {
			return match
		}
		if !entry.Rehydratable || entry.Category == CatSecret {
			blockedSecrets++
			return match
		}
		restoredCount++
		return entry.Plaintext
	})

	return RehydrateResult{
		RestoredText:   replaced,
		RestoredCount:  restoredCount,
		BlockedSecrets: blockedSecrets,
	}
}

// ClearRuntimeTokens clears session/runtime auto-assigned tokens from memory while keeping
// the curated dictionary intact.
func (r *Redactor) ClearRuntimeTokens() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ep := range r.modelByPlain {
		if existing, ok := r.byToken[ep.Token]; ok && existing.Plaintext == ep.Plaintext {
			if _, inDict := r.byPlain[ep.Plaintext]; !inDict {
				delete(r.byToken, ep.Token)
			}
		}
	}
	r.modelByPlain = make(map[string]RedactionEntry)
}

// RedactFilename redacts sensitive terms in a file basename while preserving its extension
// and sanitizing filesystem-illegal characters across Windows and macOS.
func (r *Redactor) RedactFilename(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return name
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	redactedStem := r.redactText(stem, false, true).RedactedText
	sanitized := sanitizeFilenameSegment(redactedStem)
	if sanitized == "" {
		sanitized = "document"
	}
	return sanitized + ext
}

func sanitizeFilenameSegment(s string) string {
	repl := strings.NewReplacer(
		"/", "_", "\\", "_", ":", "_", "*", "_", "?", "_",
		"\"", "_", "<", "⟪", ">", "⟫", "|", "_", "\r", "", "\n", "",
	)
	out := strings.TrimSpace(repl.Replace(s))
	out = strings.Trim(out, ".")
	return out
}

// FindSensitiveSpans detects all sensitive spans in input using the unified redactor
// (company dictionary + personal dictionary + built-in rules + local ONNX NER).
func (r *Redactor) FindSensitiveSpans(input string) []RedactionSpan {
	if strings.TrimSpace(input) == "" {
		return nil
	}
	res := r.RedactText(input)
	return res.Spans
}

func (r *Redactor) RedactRelPath(relPath string) string {
	r.mu.RLock()
	redactPaths := r.rules.RedactPaths
	r.mu.RUnlock()
	if !redactPaths || relPath == "" {
		return relPath
	}
	return r.redactText(relPath, false, true).RedactedText
}

func (r *Redactor) LookupToken(token string) (RedactionEntry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.byToken[token]
	return e, ok
}

func hasASCIILetter(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			return true
		}
	}
	return false
}

// foldASCIIBytes lowercases only ASCII A-Z bytes, preserving exact 1-to-1 byte offsets
// across arbitrary UTF-8 strings (non-ASCII UTF-8 bytes all have high bit >= 0x80).
func foldASCIIBytes(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if b.Len() == 0 {
				b.Grow(len(s))
				b.WriteString(s[:i])
			}
			b.WriteByte(c + ('a' - 'A'))
		} else if b.Len() > 0 {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return s
	}
	return b.String()
}

// DetectAnySensitive performs a read-only check (no runtime token allocation or DB writes)
// against all built-in sensitive detectors (secrets, emails, private IPs/internal hosts,
// ID cards, phones) for post-redaction audit verification.
func (r *Redactor) DetectAnySensitive(input string) (bool, RedactionCategory) {
	if r == nil || strings.TrimSpace(input) == "" {
		return false, ""
	}
	r.mu.RLock()
	rules := r.rules
	r.mu.RUnlock()

	occupied := make([]bool, len(input))
	for _, loc := range reAnyToken.FindAllStringIndex(input, -1) {
		for i := loc[0]; i < loc[1]; i++ {
			occupied[i] = true
		}
	}

	var foundCat RedactionCategory
	probeClaim := func(start, end int, entry RedactionEntry) bool {
		if start < 0 || end <= start || end > len(input) {
			return false
		}
		if overlaps(occupied, start, end) {
			return false
		}
		if foundCat == "" {
			foundCat = entry.Category
			if foundCat == "" {
				foundCat = CatSecret
			}
		}
		return true
	}

	// Use a detached ephemeral redactor copy so probing never mutates r.modelByPlain or triggers SQLite writes.
	probe := &Redactor{
		rules:        rules,
		byPlain:      map[string]RedactionEntry{},
		byToken:      map[string]RedactionEntry{},
		modelByPlain: map[string]RedactionEntry{},
		prefixSeq:    map[string]int{},
	}
	lines := splitLineSpans(input)
	if rules.Secret {
		probe.claimBuiltInSecrets(input, lines, occupied, probeClaim)
		if foundCat != "" {
			return true, foundCat
		}
		for _, re := range reSecretPatterns {
			for _, loc := range re.FindAllStringIndex(input, -1) {
				if !overlaps(occupied, loc[0], loc[1]) {
					return true, CatSecret
				}
			}
		}
	}
	if rules.Email {
		for _, loc := range reEmail.FindAllStringIndex(input, -1) {
			if !overlaps(occupied, loc[0], loc[1]) {
				return true, CatEmail
			}
		}
	}
	if rules.IP {
		for _, loc := range reIPv4.FindAllStringSubmatchIndex(input, -1) {
			s, e := loc[2], loc[3]
			val := input[s:e]
			if val == "0.0.0.0" || val == "127.0.0.1" {
				continue
			}
			if !overlaps(occupied, s, e) {
				return true, CatIP
			}
		}
		probe.claimInternalHosts(input, lines, occupied, probeClaim)
		if foundCat != "" {
			return true, foundCat
		}
	}
	if rules.IDCard {
		for _, loc := range reIDCardCN.FindAllStringSubmatchIndex(input, -1) {
			if !overlaps(occupied, loc[2], loc[3]) {
				return true, CatIDCard
			}
		}
	}
	if rules.Phone {
		for _, loc := range rePhoneCN.FindAllStringSubmatchIndex(input, -1) {
			if !overlaps(occupied, loc[2], loc[3]) {
				return true, CatPhone
			}
		}
	}
	return false, ""
}

func overlaps(occupied []bool, start, end int) bool {
	for i := start; i < end; i++ {
		if occupied[i] {
			return true
		}
	}
	return false
}

// ComputeUnifiedDiff produces a concise unified diff preview for overwrite audit cards.
func ComputeUnifiedDiff(before, after string) (diffText string, added int, removed int) {
	a := strings.Split(strings.ReplaceAll(before, "\r\n", "\n"), "\n")
	b := strings.Split(strings.ReplaceAll(after, "\r\n", "\n"), "\n")

	// Trim common prefix and suffix for fast, readable desktop diff previews.
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	sa, sb := len(a), len(b)
	for sa > prefix && sb > prefix && a[sa-1] == b[sb-1] {
		sa--
		sb--
	}
	if prefix == sa && prefix == sb {
		return "（内容无变化）", 0, 0
	}

	var out strings.Builder
	ctxStart := prefix - 1
	if ctxStart < 0 {
		ctxStart = 0
	}
	removed = sa - prefix
	added = sb - prefix
	fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", ctxStart+1, removed+1, ctxStart+1, added+1)
	if ctxStart < prefix {
		out.WriteString("  " + clipRunes(a[ctxStart], 120) + "\n")
	}
	maxShow := 12
	shown := 0
	for i := prefix; i < sa; i++ {
		if shown < maxShow {
			out.WriteString("- " + clipRunes(a[i], 120) + "\n")
			shown++
		}
	}
	for i := prefix; i < sb; i++ {
		if shown < maxShow*2 {
			out.WriteString("+ " + clipRunes(b[i], 120) + "\n")
			shown++
		}
	}
	if sa < len(a) {
		out.WriteString("  " + clipRunes(a[sa], 120) + "\n")
	}
	return strings.TrimRight(out.String(), "\n"), added, removed
}
