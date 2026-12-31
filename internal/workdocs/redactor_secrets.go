package workdocs

import (
	"encoding/base64"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	rePEMPrivateKey = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]{20,}?-----END [A-Z0-9 ]*PRIVATE KEY-----`)

	// URLs with inline credentials (http/https/ftp/sftp/ssh/git/db/broker/jdbc schemes).
	// Handled programmatically to locate the LAST '@' in the authority so passwords containing
	// '@', ':', '!', '<', '>', '?', '[', ']', '{', '}', '~', '^' are never truncated.
	reSchemePrefix = regexp.MustCompile(`(?i)\b(?:https?|ftp|sftp|ssh|git|mysql|postgres|postgresql|redis|rediss|mongodb(?:\+srv)?|amqp|amqps|kafka|ldap|ldaps|socks5h?|rtsp|jdbc:[a-z0-9:]+)://`)

	// Known API / VCS / Cloud token prefixes (whole token without truncating trailing token chars).
	reKnownTokenPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9\-._~+/]+=*`),
		regexp.MustCompile(`(?i)\bBasic\s+[A-Za-z0-9+/=_\-]{12,}`),
		regexp.MustCompile(`\b(?:glpat|glrt|gldt|glsa|glcbt|gloas)-[A-Za-z0-9_\-]{12,}`),
		regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{16,}`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`\bLTAI[A-Za-z0-9]{12,}\b`),
		regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`),
		regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9\-]{10,}`),
		regexp.MustCompile(`\bAIza[0-9A-Za-z\-_]{35}\b`),
		regexp.MustCompile(`\b(?:npm_[A-Za-z0-9]{20,}|pypi-[A-Za-z0-9_\-]{20,})`),
		regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}`),
	}

	// SQL password clauses: IDENTIFIED [WITH plugin] BY '...' / "..." / token; [WITH] [ENCRYPTED] PASSWORD '...'
	reSQLIdentifiedBy = regexp.MustCompile(`(?i)\bIDENTIFIED\s+(?:WITH\s+\S+\s+)?BY\s+('[^'\r\n]+'|"[^"\r\n]+"|[^\s;,\r\n]+)`)
	reSQLPasswordLit  = regexp.MustCompile(`(?i)\b(?:WITH\s+)?(?:ENCRYPTED\s+)?PASSWORD\s*(?:=|\s)\s*('[^'\r\n]+'|"[^"\r\n]+")`)

	// Explicit key-value secret assignments (English & Chinese keys).
	reKVSecretExplicit = regexp.MustCompile(`(?i)(?:^|[\s,;|(\[{'"` + "`" + `、，；：])(?:password|passwd|pwd|passcode|secret_key|secretkey|access_key|accesskey|api_key|apikey|app_secret|appsecret|client_secret|private_key|auth_token|access_token|refresh_token|secret|pass|token|ak|sk)["'` + "`" + `]?\s*[:=：]\s*(?:"([^"\r\n]{3,160})"|'([^'\r\n]{3,160})'|` + "`([^`" + `\r\n]{3,160})` + "`" + `|([^\s,;|"'` + "`" + `\r\n]{4,160}))`)
	reKVSecretCN       = regexp.MustCompile(`(?:登录密码|初始密码|默认密码|管理员密码|数据库密码|连接密码|访问密钥|安全密钥|私钥|密码|口令|秘钥|密钥|令牌|鉴权码|授权码)\s*(?:[:=：]\s*|\s+)(?:"([^"\r\n]{3,160})"|'([^'\r\n]{3,160})'|` + "`([^`" + `\r\n]{3,160})` + "`" + `|([^\s"'` + "`" + `|，。；、！？（）【】《》\r\n]{4,160}))`)

	// 32-char or 64-char hex keys (AK/SK/secrets).
	reHexKey32or64 = regexp.MustCompile(`(?:^|[^0-9a-fA-F])([0-9a-fA-F]{64}|[0-9a-fA-F]{32})(?:$|[^0-9a-fA-F])`)
	reHexSafeCtx   = regexp.MustCompile(`(?i)(?:sha[-_]?256|sha[-_]?512|sha[-_]?1|md5|commit|checksum|digest|etag|hash|rev|revision|trace[-_]?id|span[-_]?id|request[-_]?id|req[-_]?id|uuid|guid|fingerprint|指纹|校验|摘要)\s*[:=：\s]*$`)

	// Candidate Base64 tokens (checked by decoding to printable `user:pass`).
	reBase64Cand = regexp.MustCompile(`(?:^|[\s:=,"'` + "`" + `(|\[])([A-Za-z0-9+/]{12,256}={0,2})(?:$|[\s,;,"'` + "`" + `)|\]])`)

	// Explicit internal domain TLDs (always redacted when rules.IP is enabled).
	reExplicitInternalHost = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_\-.])([a-z0-9](?:[a-z0-9\-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9\-]{0,61}[a-z0-9])?)*\.(?:svc\.cluster\.local|cluster\.local|localdomain|home\.arpa|internal|intranet|local|corp|lan|intra))(?:$|[^a-z0-9_\-.])`)

	// Generic multi-label FQDN (only applied on lines that also carry an IPv4 address).
	reCoLocatedHost = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_\-.@])([a-z0-9](?:[a-z0-9\-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9\-]{0,61}[a-z0-9])?)+)(?:$|[^a-z0-9_\-.])`)

	// Markdown pipe-table separator row (`| --- | :---: | ---: |`).
	reMDTableSep = regexp.MustCompile(`^\s*\|?\s*:?-{2,}:?\s*(?:\|\s*:?-{2,}:?\s*)+\|?\s*$`)

	// Date / semver / UUID / hex-color guards to keep password heuristics clean.
	reISODateOrVer = regexp.MustCompile(`(?i)^(?:v?\d+(?:\.\d+){1,3}(?:[-+][a-z0-9.\-]+)?|\d{4}[-/.]\d{1,2}[-/.]\d{1,2}(?:[T\s]\d{1,2}:\d{2}(?::\d{2})?(?:Z|[+-]\d{2}:?\d{2})?)?|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|#[0-9a-f]{3,8})$`)
	reFileExtTail  = regexp.MustCompile(`(?i)\.(?:txt|md|markdown|doc|docx|xls|xlsx|xlsm|ppt|pptx|pdf|csv|tsv|json|yaml|yml|xml|html|htm|css|js|ts|jsx|tsx|go|py|java|class|jar|war|c|cpp|h|hpp|cs|rs|rb|php|sh|bash|bat|ps1|sql|ini|conf|cfg|toml|env|log|zip|tar|gz|tgz|bz2|xz|7z|rar|png|jpg|jpeg|gif|svg|webp|bmp|ico|mp4|mp3|wav|exe|dll|so|dylib|pem|crt|cer|key|pub|p12|pfx|bak|tmp|swp|lock|drawio|xmind)$`)
)

// Common enterprise/ops/DB account names that frequently precede passwords (`admin <pass>`, `root/<pass>`, or preceding line).
var knownAccountNames = map[string]bool{
	"admin": true, "administrator": true, "superadmin": true, "sysadmin": true,
	"root": true, "test": true, "tester": true, "user": true, "username": true,
	"guest": true, "ops": true, "devops": true, "deploy": true, "deployer": true,
	"operator": true, "monitor": true, "grafana": true, "kibana": true,
	"zabbix": true, "prometheus": true, "alertmanager": true, "nacos": true,
	"harbor": true, "gitlab": true, "jenkins": true, "minio": true, "redis": true,
	"mysql": true, "postgres": true, "postgresql": true, "oracle": true,
	"mongo": true, "mongodb": true, "es": true, "elastic": true, "elasticsearch": true,
	"kafka": true, "rabbit": true, "rabbitmq": true, "clickhouse": true,
	"doris": true, "starrocks": true, "flink": true, "spark": true, "hive": true,
	"hdfs": true, "yarn": true, "k8s": true, "kube": true, "ssh": true,
	"ftp": true, "sftp": true, "vpn": true, "sa": true, "dba": true,
	"sys": true, "system": true, "readonly": true, "audit": true, "backup": true,
	"sync": true, "app": true, "service": true, "agent": true, "consul": true,
	"etcd": true, "vault": true, "sonar": true, "sonarqube": true, "nexus": true,
	"jira": true, "confluence": true, "jumpserver": true, "bastion": true,
	"rancher": true, "kubesphere": true, "dm": true, "kingbase": true,
	"gaussdb": true, "oceanbase": true, "tidb": true, "polardb": true,
	"dev": true, "prod": true, "uat": true, "sit": true,
	"管理员": true, "超级管理员": true, "测试账号": true, "运维账号": true,
	"只读账号": true, "数据库账号": true, "账号": true, "用户名": true, "登录名": true,
}

var validDomainTLDs = map[string]bool{
	"cn": true, "com": true, "net": true, "org": true, "io": true, "dev": true,
	"cloud": true, "tech": true, "top": true, "gov": true, "edu": true,
	"cc": true, "tv": true, "me": true, "co": true, "biz": true, "info": true,
	"xyz": true, "site": true, "online": true, "app": true, "ai": true,
	"vip": true, "wang": true, "xin": true, "group": true, "work": true,
	"pro": true, "ltd": true, "internal": true, "local": true, "corp": true,
	"lan": true, "intra": true, "intranet": true, "localdomain": true, "arpa": true,
}

var publicDomainSuffixes = []string{
	"github.com", "githubusercontent.com", "gitlab.com", "bitbucket.org",
	"google.com", "googleapis.com", "gstatic.com", "microsoft.com", "windows.net",
	"apple.com", "amazon.com", "amazonaws.com", "aliyun.com", "aliyuncs.com",
	"tencent.com", "myqcloud.com", "huaweicloud.com", "baidu.com", "qq.com",
	"weixin.qq.com", "dingtalk.com", "feishu.cn", "docker.io", "docker.com",
	"k8s.io", "kubernetes.io", "apache.org", "w3.org", "npmjs.org", "pypi.org",
	"golang.org", "go.dev", "rust-lang.org", "python.org", "ubuntu.com",
	"debian.org", "centos.org", "redhat.com", "cloudflare.com", "oracle.com",
	"mysql.com", "postgresql.org", "grafana.com", "prometheus.io", "elastic.co",
	"redis.io", "mongodb.com", "nginx.org", "example.com", "example.org",
	"localhost", "schemas.openxmlformats.org", "schemas.microsoft.com", "purl.org",
}

// -----------------------------------------------------------------------------
// Sensitive Table Column Classification (Shared by Markdown, Excel/CSV, Word/PPT)
// -----------------------------------------------------------------------------

// ClassifySensitiveColumnHeader inspects a table column header (from Excel, CSV,
// Markdown, Word, or PPT) and returns the redaction category when the entire column
// holds sensitive values (passwords, secrets, AK/SK, tokens, ID cards, phones).
func ClassifySensitiveColumnHeader(header string) (RedactionCategory, bool) {
	clean := strings.TrimSpace(header)
	clean = strings.Trim(clean, "*_`#[]()（）【】")
	clean = strings.TrimSpace(clean)
	if clean == "" || len([]rune(clean)) > 36 {
		return "", false
	}
	low := strings.ToLower(clean)

	// Exclude policy/metric/description columns that talk ABOUT passwords or tokens rather than storing them.
	for _, excl := range []string{
		"策略", "复杂度", "长度", "规则", "要求", "有效期", "周期", "过期", "是否",
		"状态", "方式", "类型", "说明", "描述", "消耗", "用量", "数量", "计费",
		"统计", "上限", "额度", "policy", "strength", "length", "expiry", "expire",
		"usage", "count", "cost", "billing", "type", "mode", "status",
	} {
		if strings.Contains(low, excl) {
			return "", false
		}
	}

	// Secret / Password / Credential columns -> whole-cell non-rehydratable CatSecret.
	for _, kw := range []string{
		"密码", "口令", "秘钥", "密钥", "私钥", "鉴权", "凭证", "授权码", "通行证", "加密串",
		"password", "passwd", "passcode", "secret", "access_key", "accesskey", "access key",
		"secret_key", "secretkey", "secret key", "api_key", "apikey", "api key",
		"private_key", "private key", "app_secret", "appsecret", "client_secret",
		"auth_token", "access_token", "credential", "ak/sk", "ak / sk",
	} {
		if strings.Contains(low, kw) {
			return CatSecret, true
		}
	}
	// Short English abbreviations must match as standalone tokens (e.g. "pwd", "ak", "sk", "token").
	for _, tok := range splitHeaderTokens(low) {
		switch tok {
		case "pwd", "pass", "ak", "sk", "token", "key", "auth":
			return CatSecret, true
		}
	}

	// ID Card columns
	for _, kw := range []string{"身份证", "证件号", "id_card", "idcard"} {
		if strings.Contains(low, kw) {
			return CatIDCard, true
		}
	}
	// Phone columns
	for _, kw := range []string{"手机号", "手机号码", "联系电话", "电话号码", "mobile"} {
		if strings.Contains(low, kw) {
			return CatPhone, true
		}
	}
	return "", false
}

func splitHeaderTokens(low string) []string {
	return strings.FieldsFunc(low, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
}

// IsNonSecretCellPlaceholder reports whether a table cell value is a benign empty/placeholder marker.
func IsNonSecretCellPlaceholder(val string) bool {
	s := strings.TrimSpace(val)
	if s == "" || strings.Contains(s, "⟪") {
		return true
	}
	if len([]rune(s)) <= 1 && !((s[0] >= '0' && s[0] <= '9') || (s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) {
		return true
	}
	switch strings.ToLower(s) {
	case "-", "--", "---", "—", "——", "/", "\\", "无", "暂无", "空", "为空",
		"n/a", "na", "null", "none", "nil", "未设置", "未配置", "不涉及",
		"同上", "见备注", "见上", "见下", "默认", "是", "否", "已启用", "未启用",
		"true", "false", "yes", "no", "ok", "正常", "启用", "禁用":
		return true
	}
	return false
}

// RedactForcedCell replaces an entire non-placeholder table cell value under a known sensitive column.
func (r *Redactor) RedactForcedCell(cell string, cat RedactionCategory) (string, bool) {
	trimmed := strings.TrimSpace(cell)
	if IsNonSecretCellPlaceholder(trimmed) {
		return cell, false
	}
	// Preserve outer whitespace (and outer backticks if any).
	inner := strings.Trim(trimmed, "`")
	if IsNonSecretCellPlaceholder(inner) {
		return cell, false
	}
	rehyd := cat != CatSecret
	entry := r.ensureEphemeralEntry(inner, cat, rehyd)
	idx := strings.Index(cell, inner)
	if idx < 0 {
		return entry.Token, true
	}
	return cell[:idx] + entry.Token + cell[idx+len(inner):], true
}

// -----------------------------------------------------------------------------
// Redactor Pass Helpers
// -----------------------------------------------------------------------------

type lineSpan struct {
	start int
	end   int
	text  string
}

func splitLineSpans(input string) []lineSpan {
	var out []lineSpan
	start := 0
	for i := 0; i < len(input); i++ {
		if input[i] == '\n' {
			end := i
			if end > start && input[end-1] == '\r' {
				end--
			}
			out = append(out, lineSpan{start: start, end: end, text: input[start:end]})
			start = i + 1
		}
	}
	if start <= len(input) {
		end := len(input)
		if end > start && input[end-1] == '\r' {
			end--
		}
		out = append(out, lineSpan{start: start, end: end, text: input[start:end]})
	}
	return out
}

type pipeCellSpan struct {
	start int // byte offset in line
	end   int
	text  string
}

func splitMarkdownPipeCells(line string) []pipeCellSpan {
	if !strings.Contains(line, "|") {
		return nil
	}
	// Find all unescaped '|' positions
	var pipes []int
	for i := 0; i < len(line); i++ {
		if line[i] == '|' && (i == 0 || line[i-1] != '\\') {
			pipes = append(pipes, i)
		}
	}
	if len(pipes) == 0 {
		return nil
	}
	trimmed := strings.TrimSpace(line)
	hasLead := strings.HasPrefix(trimmed, "|")
	hasTrail := strings.HasSuffix(trimmed, "|")

	var bounds [][2]int
	prev := 0
	for idx, p := range pipes {
		if idx == 0 && hasLead && strings.TrimSpace(line[:p]) == "" {
			prev = p + 1
			continue
		}
		bounds = append(bounds, [2]int{prev, p})
		prev = p + 1
	}
	if !hasTrail || strings.TrimSpace(line[prev:]) != "" {
		bounds = append(bounds, [2]int{prev, len(line)})
	}

	out := make([]pipeCellSpan, 0, len(bounds))
	for _, b := range bounds {
		out = append(out, pipeCellSpan{start: b[0], end: b[1], text: line[b[0]:b[1]]})
	}
	return out
}

func (r *Redactor) claimMarkdownTableSecrets(
	input string,
	lines []lineSpan,
	rules BuiltInRulesConfig,
	occupied []bool,
	claim func(int, int, RedactionEntry) bool,
) {
	if !strings.Contains(input, "|") {
		return
	}
	allowCat := func(cat RedactionCategory) bool {
		switch cat {
		case CatSecret:
			return rules.Secret
		case CatIDCard:
			return rules.IDCard
		case CatPhone:
			return rules.Phone
		default:
			return false
		}
	}

	claimCell := func(lineStart int, cell pipeCellSpan, cat RedactionCategory) {
		raw := cell.text
		lTrim := 0
		for lTrim < len(raw) && (raw[lTrim] == ' ' || raw[lTrim] == '\t' || raw[lTrim] == '`') {
			lTrim++
		}
		rTrim := len(raw)
		for rTrim > lTrim && (raw[rTrim-1] == ' ' || raw[rTrim-1] == '\t' || raw[rTrim-1] == '`') {
			rTrim--
		}
		if rTrim <= lTrim {
			return
		}
		val := raw[lTrim:rTrim]
		if IsNonSecretCellPlaceholder(val) {
			return
		}
		s := lineStart + cell.start + lTrim
		e := lineStart + cell.start + rTrim
		if !overlaps(occupied, s, e) {
			entry := r.ensureEphemeralEntry(val, cat, cat != CatSecret)
			claim(s, e, entry)
		}
	}

	for i := 0; i < len(lines); i++ {
		// Case 1: Standard Markdown table (`header` followed by `| --- | --- |`)
		if i+1 < len(lines) && reMDTableSep.MatchString(lines[i+1].text) {
			hdrCells := splitMarkdownPipeCells(lines[i].text)
			if len(hdrCells) >= 2 {
				colCats := make(map[int]RedactionCategory)
				for ci, hc := range hdrCells {
					if cat, ok := ClassifySensitiveColumnHeader(hc.text); ok && allowCat(cat) {
						colCats[ci] = cat
					}
				}
				j := i + 2
				for j < len(lines) && strings.Contains(lines[j].text, "|") && !reMDTableSep.MatchString(lines[j].text) {
					rowCells := splitMarkdownPipeCells(lines[j].text)
					// Also support 2-column vertical KV tables (`| 密码 | P@ss!123 |`)
					if len(rowCells) == 2 {
						if kvCat, ok := ClassifySensitiveColumnHeader(rowCells[0].text); ok && allowCat(kvCat) {
							claimCell(lines[j].start, rowCells[1], kvCat)
						}
					}
					for ci, cat := range colCats {
						if ci < len(rowCells) {
							claimCell(lines[j].start, rowCells[ci], cat)
						}
					}
					j++
				}
				i = j - 1
				continue
			}
		}

		// Case 2: Standalone pipe-delimited 2-column KV row (`| 密码 | P@ss!123 |`)
		if strings.Contains(lines[i].text, "|") && !reMDTableSep.MatchString(lines[i].text) {
			cells := splitMarkdownPipeCells(lines[i].text)
			if len(cells) == 2 {
				if kvCat, ok := ClassifySensitiveColumnHeader(cells[0].text); ok && allowCat(kvCat) {
					claimCell(lines[i].start, cells[1], kvCat)
				}
			}
		}
	}
}

func (r *Redactor) claimBuiltInSecrets(
	input string,
	lines []lineSpan,
	occupied []bool,
	claim func(int, int, RedactionEntry) bool,
) {
	claimSecret := func(s, e int) {
		if s < 0 || e <= s || e > len(input) {
			return
		}
		val := strings.TrimSpace(input[s:e])
		if val == "" || strings.Contains(val, "⟪") || overlaps(occupied, s, e) {
			return
		}
		entry := r.ensureEphemeralEntry(val, CatSecret, false)
		claim(s, e, entry)
	}

	// 3.1 PEM private key blocks
	for _, loc := range rePEMPrivateKey.FindAllStringIndex(input, -1) {
		claimSecret(loc[0], loc[1])
	}

	// 3.2 URL inline credentials (`scheme://user:password@host...`)
	for _, loc := range reSchemePrefix.FindAllStringIndex(input, -1) {
		schemeStart := loc[0]
		afterScheme := loc[1]
		// Read until whitespace, quotes, or closing CJK punctuation
		urlEnd := afterScheme
		for urlEnd < len(input) {
			rr, sz := utf8.DecodeRuneInString(input[urlEnd:])
			if unicode.IsSpace(rr) || strings.ContainsRune(`"'`+"`"+`<>()（）[]【】{}《》，。；、！？|`, rr) || unicode.Is(unicode.Han, rr) {
				break
			}
			urlEnd += sz
		}
		// Authority spans from afterScheme up to first '/', '?', '#'
		authEnd := urlEnd
		for k := afterScheme; k < urlEnd; k++ {
			if input[k] == '/' || input[k] == '?' || input[k] == '#' {
				authEnd = k
				break
			}
		}
		authority := input[afterScheme:authEnd]
		atIdx := strings.LastIndexByte(authority, '@')
		if atIdx > 0 {
			userInfo := authority[:atIdx]
			colonIdx := strings.IndexByte(userInfo, ':')
			if colonIdx >= 0 && colonIdx+1 < len(userInfo) {
				// Redact exact password portion (handles passwords containing '@', ':', '!', etc.)
				passStart := afterScheme + colonIdx + 1
				passEnd := afterScheme + atIdx
				claimSecret(passStart, passEnd)
			} else {
				// Token-only userinfo (`https://glpat-xxxx@host`)
				claimSecret(afterScheme, afterScheme+atIdx)
			}
		} else {
			// Preserve legacy behavior for bare `jdbc:` connection strings with inline password params or creds
			schemeLow := strings.ToLower(input[schemeStart:afterScheme])
			if strings.HasPrefix(schemeLow, "jdbc:") && strings.Contains(strings.ToLower(input[afterScheme:urlEnd]), "password") {
				// KV pass below will redact the password param specifically; skip swallowing the whole URL
			}
		}
	}

	// 3.3 Known API / GitLab / GitHub / Cloud / JWT tokens
	for _, re := range reKnownTokenPatterns {
		for _, loc := range re.FindAllStringIndex(input, -1) {
			claimSecret(loc[0], loc[1])
		}
	}

	// 3.4 SQL `IDENTIFIED BY` / `PASSWORD '...'`
	for _, sub := range reSQLIdentifiedBy.FindAllStringSubmatchIndex(input, -1) {
		s, e := stripOuterQuoteSpan(input, sub[2], sub[3])
		if e > s && !isBenignSecretValue(input[s:e]) {
			claimSecret(s, e)
		}
	}
	for _, sub := range reSQLPasswordLit.FindAllStringSubmatchIndex(input, -1) {
		s, e := stripOuterQuoteSpan(input, sub[2], sub[3])
		if e > s && !isBenignSecretValue(input[s:e]) {
			claimSecret(s, e)
		}
	}

	// 3.5 Explicit key-value secret assignments (`password: ...`, `密码：...`, `口令 ...`)
	for _, re := range []*regexp.Regexp{reKVSecretExplicit, reKVSecretCN} {
		for _, sub := range re.FindAllStringSubmatchIndex(input, -1) {
			s, e := firstCapturedGroup(sub)
			if s < 0 || e <= s {
				continue
			}
			// Trim dangling non-password outer punctuation only if unpaired (e.g. JSON trailing comma is already outside quotes)
			val := input[s:e]
			if isBenignSecretValue(val) || containsHanRune(val) {
				continue
			}
			claimSecret(s, e)
		}
	}

	// 3.6 Line-based account+password pairs (`admin qweasdf@23412`, `test 1as#68asfga`, `admin/P@ss!`,
	//     `admin / P@ss!`, `admin: P@ss!`, AND standalone password line after username line).
	prevLineWasAccount := false
	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln.text)
		if trimmed == "" {
			continue
		}
		toks := splitLineWordSpans(ln.text)
		lineClaimedSecret := false

		// 3.6a Standalone password line immediately following an account/username line
		if prevLineWasAccount && len(toks) == 1 {
			t := toks[0]
			if looksLikePasswordInContext(t.text) {
				claimSecret(ln.start+t.start, ln.start+t.end)
				lineClaimedSecret = true
			}
		}

		// 3.6b Same-line `user/password` or `user / password` or `user:password`
		for ti, t := range toks {
			// `user / password` (3 tokens: user, "/", password)
			if ti+2 < len(toks) && toks[ti+1].text == "/" && isAccountPrefixToken(t.text) {
				pw := toks[ti+2]
				if looksLikePasswordInContext(pw.text) {
					claimSecret(ln.start+pw.start, ln.start+pw.end)
					lineClaimedSecret = true
				}
			}
			// `user/password` within a single token (never inside URL or path)
			if slash := strings.IndexByte(t.text, '/'); slash > 0 && slash+1 < len(t.text) {
				lhs := t.text[:slash]
				rhs := t.text[slash+1:]
				if !strings.Contains(t.text, "://") && !strings.HasPrefix(t.text, "/") &&
					!reFileExtTail.MatchString(t.text) &&
					isSlashAccountLHS(lhs, rhs) && looksLikePasswordInContext(rhs) {
					claimSecret(ln.start+t.start+slash+1, ln.start+t.end)
					lineClaimedSecret = true
				}
			}
			// `user:password` where user is a known account name (and not a URL or IP:port or time)
			if colon := strings.IndexByte(t.text, ':'); colon > 0 && colon+1 < len(t.text) && !strings.Contains(t.text, "://") {
				lhs := t.text[:colon]
				rhs := t.text[colon+1:]
				if knownAccountNames[strings.ToLower(lhs)] && looksLikePasswordInContext(rhs) {
					claimSecret(ln.start+t.start+colon+1, ln.start+t.end)
					lineClaimedSecret = true
				}
			}
		}

		// 3.6c Same-line whitespace-separated `account password` (e.g. `admin qweasdf@23412`, `test 1as#68asfga`)
		for ti := 0; ti+1 < len(toks); ti++ {
			lhs := strings.TrimRight(toks[ti].text, ":：,，")
			if !isAccountPrefixToken(lhs) {
				continue
			}
			rhs := toks[ti+1]
			if looksLikePasswordInContext(rhs.text) {
				claimSecret(ln.start+rhs.start, ln.start+rhs.end)
				lineClaimedSecret = true
			}
		}

		// 3.6d Standalone high-complexity password tokens anywhere on the line (zero prefix required!)
		for _, t := range toks {
			s, e := ln.start+t.start, ln.start+t.end
			if overlaps(occupied, s, e) {
				continue
			}
			// Strip matching outer wrappers (`(...)`, `[...]`, `"..."`, `'...'`, `(...)`) only when symmetric
			cs, ce := stripSymmetricWrapperSpan(input, s, e)
			if ce <= cs {
				continue
			}
			if looksLikeStandaloneComplexPassword(input[cs:ce]) {
				claimSecret(cs, ce)
				lineClaimedSecret = true
			}
		}

		// Determine if THIS line introduces a username/account for the next line
		if lineClaimedSecret {
			prevLineWasAccount = false
		} else {
			prevLineWasAccount = isAccountHeaderLine(trimmed, toks)
		}
	}

	// 3.7 Base64-encoded `user:pass` credentials (decoded verification -> ~0 false positives)
	for _, sub := range reBase64Cand.FindAllStringSubmatchIndex(input, -1) {
		s, e := sub[2], sub[3]
		if overlaps(occupied, s, e) {
			continue
		}
		if isBase64UserPass(input[s:e]) {
			claimSecret(s, e)
		}
	}

	// 3.8 32-char or 64-char hex keys (excluding explicit sha256/md5/commit/checksum contexts)
	for _, sub := range reHexKey32or64.FindAllStringSubmatchIndex(input, -1) {
		s, e := sub[2], sub[3]
		if overlaps(occupied, s, e) {
			continue
		}
		cand := input[s:e]
		if !hasMixedHexDigitsAndLetters(cand) {
			continue
		}
		ctxStart := s - 32
		if ctxStart < 0 {
			ctxStart = 0
		}
		if reHexSafeCtx.MatchString(input[ctxStart:s]) {
			continue
		}
		claimSecret(s, e)
	}
}

func (r *Redactor) claimInternalHosts(
	input string,
	lines []lineSpan,
	occupied []bool,
	claim func(int, int, RedactionEntry) bool,
) {
	claimHost := func(s, e int) {
		if s < 0 || e <= s || e > len(input) || overlaps(occupied, s, e) {
			return
		}
		val := input[s:e]
		if isPublicOrIgnoredDomain(val) {
			return
		}
		entry := r.ensureEphemeralEntry(val, CatHost, true)
		claim(s, e, entry)
	}

	// 1. Explicit internal TLDs anywhere (`*.internal`, `*.local`, `*.corp`, `*.lan`, `*.svc.cluster.local`, ...)
	for _, sub := range reExplicitInternalHost.FindAllStringSubmatchIndex(input, -1) {
		claimHost(sub[2], sub[3])
	}

	// 2. Enterprise FQDNs co-located on a line that also contains an IPv4 address (e.g. hosts / ops tables)
	for _, ln := range lines {
		if !reIPv4.MatchString(ln.text) {
			continue
		}
		for _, sub := range reCoLocatedHost.FindAllStringSubmatchIndex(ln.text, -1) {
			s := ln.start + sub[2]
			e := ln.start + sub[3]
			cand := ln.text[sub[2]:sub[3]]
			if !isPlausibleDomainName(cand) {
				continue
			}
			claimHost(s, e)
		}
	}
}

// -----------------------------------------------------------------------------
// Token / Password / Domain Predicates
// -----------------------------------------------------------------------------

type wordSpan struct {
	start int
	end   int
	text  string
}

func splitLineWordSpans(line string) []wordSpan {
	var out []wordSpan
	i := 0
	for i < len(line) {
		for i < len(line) {
			r, sz := utf8.DecodeRuneInString(line[i:])
			if !unicode.IsSpace(r) && r != '|' {
				break
			}
			i += sz
		}
		start := i
		for i < len(line) {
			r, sz := utf8.DecodeRuneInString(line[i:])
			if unicode.IsSpace(r) || r == '|' {
				break
			}
			i += sz
		}
		if i > start {
			out = append(out, wordSpan{start: start, end: i, text: line[start:i]})
		}
	}
	return out
}

func stripOuterQuoteSpan(input string, s, e int) (int, int) {
	if e-s >= 2 {
		if (input[s] == '\'' && input[e-1] == '\'') ||
			(input[s] == '"' && input[e-1] == '"') ||
			(input[s] == '`' && input[e-1] == '`') {
			return s + 1, e - 1
		}
	}
	return s, e
}

func stripSymmetricWrapperSpan(input string, s, e int) (int, int) {
	for e-s >= 2 {
		a, b := input[s], input[e-1]
		if (a == '"' && b == '"') || (a == '\'' && b == '\'') || (a == '`' && b == '`') {
			s++
			e--
			continue
		}
		break
	}
	return s, e
}

func firstCapturedGroup(sub []int) (int, int) {
	for i := 2; i+1 < len(sub); i += 2 {
		if sub[i] >= 0 && sub[i+1] > sub[i] {
			return sub[i], sub[i+1]
		}
	}
	return -1, -1
}

func containsHanRune(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func isBenignSecretValue(val string) bool {
	s := strings.TrimSpace(val)
	if len(s) < 4 || strings.Contains(s, "⟪") {
		return true
	}
	low := strings.ToLower(s)
	switch low {
	case "null", "none", "nil", "true", "false", "empty", "default", "example",
		"password", "passwd", "secret", "token", "changeme", "your_password",
		"your-password", "your_token", "placeholder", "required", "optional",
		"enabled", "disabled", "string", "text", "hidden", "masked", "redacted",
		"****", "******", "********":
		return true
	}
	if strings.HasPrefix(s, "${") || strings.HasPrefix(s, "{{") || strings.HasPrefix(s, "$") && !strings.ContainsAny(s[1:], "!@#%^&*?") {
		// Template/env placeholders like ${DB_PASSWORD} or {{secret}} or $SECRET_KEY
		if strings.HasSuffix(s, "}") || isAllUpperIdent(s[1:]) {
			return true
		}
	}
	if strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") && isSimplePlaceholderWord(s[1:len(s)-1]) {
		return true
	}
	return false
}

func isAllUpperIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func isSimplePlaceholderWord(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func isAccountPrefixToken(tok string) bool {
	clean := strings.Trim(strings.TrimSpace(tok), "：:=()[]\"'`")
	if clean == "" {
		return false
	}
	low := strings.ToLower(clean)
	if knownAccountNames[low] {
		return true
	}
	// Match suffixed ops accounts like `admin_ro`, `ops_user`, `mysql_root`, `monitor01`, `test_user`
	for _, pref := range []string{"admin_", "root_", "ops_", "test_", "user_", "db_", "mysql_", "pg_", "redis_", "monitor_", "deploy_"} {
		if strings.HasPrefix(low, pref) && len(low) <= 28 {
			return true
		}
	}
	for _, suf := range []string{"_admin", "_user", "_ops", "_root", "_ro", "_rw", "账号", "用户名"} {
		if strings.HasSuffix(low, suf) && len(low) <= 28 {
			return true
		}
	}
	return false
}

func isSlashAccountLHS(lhs, rhs string) bool {
	if isAccountPrefixToken(lhs) {
		return true
	}
	// General `username/password` when lhs is a clean ASCII identifier (2..24 chars) and rhs is strongly password-like
	if len(lhs) < 2 || len(lhs) > 24 {
		return false
	}
	for i := 0; i < len(lhs); i++ {
		c := lhs[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	// Avoid matching `http/1.1`, `tcp/8080`, `v1/api`, `2026/12`
	switch strings.ToLower(lhs) {
	case "http", "https", "tcp", "udp", "ssl", "tls", "utf", "cpu", "mem", "gpu", "ram", "ssd", "hdd", "io", "api", "v1", "v2", "v3":
		return false
	}
	if isAllDigits(lhs) {
		return false
	}
	// Require strong password complexity on rhs for non-known usernames so `foo/bar123` paths don't false-trigger.
	return looksLikeStandaloneComplexPassword(rhs)
}

func isAccountHeaderLine(trimmed string, toks []wordSpan) bool {
	if len(toks) == 1 {
		clean := strings.TrimRight(toks[0].text, ":：")
		return isAccountPrefixToken(clean)
	}
	if len(toks) == 2 {
		low0 := strings.ToLower(strings.TrimRight(toks[0].text, ":：="))
		switch low0 {
		case "user", "username", "account", "login", "账号", "用户名", "登录名", "用户":
			return true
		}
	}
	low := strings.ToLower(trimmed)
	for _, pref := range []string{"账号:", "账号：", "用户名:", "用户名：", "user:", "username:", "account:"} {
		if strings.HasPrefix(low, pref) && !strings.Contains(low, "密码") && !strings.Contains(low, "password") {
			return true
		}
	}
	return false
}

func isStrongPasswordSymbol(r rune) bool {
	return strings.ContainsRune("!@#$%^&*~?<>()[]{}+=", r)
}

// looksLikePasswordInContext validates a token that ALREADY appears in an explicit credential
// context (after a username like `admin <tok>`, `user/<tok>`, or on the line right after a username).
func looksLikePasswordInContext(tok string) bool {
	if len(tok) < 6 || len(tok) > 128 {
		return false
	}
	if strings.Contains(tok, "⟪") || containsHanRune(tok) {
		return false
	}
	if isBenignSecretValue(tok) {
		return false
	}
	low := strings.ToLower(tok)
	// Reject URLs, file paths, emails, IPv4, dates, semver, UUIDs, filenames, CLI flags.
	if strings.Contains(low, "://") || strings.HasPrefix(tok, "/") || strings.HasPrefix(tok, "./") ||
		strings.HasPrefix(tok, "../") || strings.HasPrefix(tok, "--") ||
		(len(tok) >= 3 && tok[1] == ':' && (tok[2] == '\\' || tok[2] == '/')) {
		return false
	}
	if reEmail.MatchString(tok) || reIPv4.MatchString(tok) || reISODateOrVer.MatchString(tok) || reFileExtTail.MatchString(tok) {
		return false
	}
	// Reject plain domain names like `api.prod.internal` or `grafana.corp.cn`
	if strings.Contains(tok, ".") && !strings.ContainsAny(tok, "!@#$%^&*~?<>()[]{}+=/") && isPlausibleDomainName(tok) {
		return false
	}

	var hasUpper, hasLower, hasDigit, hasStrongSym, hasOtherSym bool
	for _, r := range tok {
		switch {
		case r >= 'A' && r <= 'Z':
			hasUpper = true
		case r >= 'a' && r <= 'z':
			hasLower = true
		case r >= '0' && r <= '9':
			hasDigit = true
		case isStrongPasswordSymbol(r):
			hasStrongSym = true
		case r >= 33 && r <= 126:
			hasOtherSym = true
		default:
			return false
		}
	}

	hasLetter := hasUpper || hasLower
	hasAnySym := hasStrongSym || hasOtherSym

	// Reject pure numbers (e.g. ports/IDs) unless >=12 digits, and pure letters (plain English words)
	if !hasDigit && !hasAnySym {
		return false
	}
	if isAllDigits(tok) {
		return len(tok) >= 12
	}

	// Strong password symbol + (letter or digit) -> high confidence (`1as#68asfga`, `qweasdf@23412`, `Abc!123`)
	if hasStrongSym && (hasLetter || hasDigit) {
		return true
	}
	// Mixed upper + lower + digit (e.g. `Xk9mP2qL`, `Abc12345`) -> high confidence in account context
	if hasUpper && hasLower && hasDigit {
		return true
	}
	// Letters + digits + punctuation (e.g. `abc_123456`, `pass-2026!`) or >=8 char mixed alphanumeric
	if hasLetter && hasDigit && (hasOtherSym || len(tok) >= 8) {
		// Guard against common tech/version identifiers like `k8s-prod-01`, `mysql8`, `utf-8`, `x86_64`, `node01`
		if !hasStrongSym && looksLikeInfraIdentifier(tok) {
			return false
		}
		return true
	}
	return false
}

// looksLikeStandaloneComplexPassword detects standalone password tokens anywhere in free text
// (zero surrounding label/username required) with strict guards against technical prose false positives.
func looksLikeStandaloneComplexPassword(tok string) bool {
	if len(tok) < 8 || len(tok) > 128 {
		return false
	}
	if strings.Contains(tok, "⟪") || containsHanRune(tok) {
		return false
	}
	if isBenignSecretValue(tok) {
		return false
	}
	low := strings.ToLower(tok)
	if strings.Contains(low, "://") || strings.HasPrefix(tok, "/") || strings.HasPrefix(tok, "./") ||
		strings.HasPrefix(tok, "../") || strings.HasPrefix(tok, "--") || strings.HasPrefix(tok, "-") ||
		(len(tok) >= 3 && tok[1] == ':' && (tok[2] == '\\' || tok[2] == '/')) {
		return false
	}
	if reEmail.MatchString(tok) || reIPv4.MatchString(tok) || reISODateOrVer.MatchString(tok) || reFileExtTail.MatchString(tok) {
		return false
	}
	// Reject HTML/XML tags (`<div...>`, `</tag>`) and JSON/code function calls (`func(a,b)`, `obj.method(1)`)
	if (strings.HasPrefix(tok, "<") && strings.HasSuffix(tok, ">") && !strings.ContainsAny(tok, "!@#$%^&*")) ||
		strings.Contains(tok, "()") || strings.HasPrefix(tok, "http:") || strings.HasPrefix(tok, "https:") {
		return false
	}
	// Reject key=value expressions where LHS is a plain config key (`max_size=1024`, `port=8080`, `v=1.2.3`)
	if eq := strings.IndexByte(tok, '='); eq > 0 && eq+1 < len(tok) && !strings.ContainsAny(tok[:eq], "!@#$%^&*?<>~") {
		if isSimplePlaceholderWord(tok[:eq]) && !strings.ContainsAny(tok[eq+1:], "!@#$%^&*?<>~") {
			return false
		}
	}
	// Reject Markdown links `[text](url)` or bold/code spans
	if strings.Contains(tok, "](") || strings.HasPrefix(tok, "**") || strings.HasSuffix(tok, "**") {
		return false
	}

	var hasUpper, hasLower, hasDigit, hasStrongSym bool
	strongSymCount := 0
	for _, r := range tok {
		switch {
		case r >= 'A' && r <= 'Z':
			hasUpper = true
		case r >= 'a' && r <= 'z':
			hasLower = true
		case r >= '0' && r <= '9':
			hasDigit = true
		case isStrongPasswordSymbol(r):
			hasStrongSym = true
			strongSymCount++
		case r >= 33 && r <= 126:
			// allowed ASCII punctuation
		default:
			return false
		}
	}

	// Require at least one strong password symbol AND both letters and digits!
	// Wait: also reject trailing-only punctuation on ordinary words (like `node01!` or `v2026?` or `test123!`)
	// by requiring either an INTERIOR strong symbol (like `1as#68asfga`, `qweasdf@23412`, `Abc$1234!`)
	// OR >=2 strong symbols OR (upper + lower + digit + strong symbol)!
	if !hasStrongSym || !hasDigit || !(hasUpper || hasLower) {
		return false
	}
	// Check if token contains an interior strong symbol (not just at index 0 or len-1)
	hasInteriorStrongSym := false
	for i := 1; i < len(tok)-1; i++ {
		if isStrongPasswordSymbol(rune(tok[i])) {
			hasInteriorStrongSym = true
			break
		}
	}
	// Reject simple arithmetic/units like `100%+20%`, `500*24`, `3*1024`, `1024*1024`, `a+b=1`
	if !hasUpper && !hasLower {
		return false
	}
	// Reject pure function-call syntax like `foo(123)` or `arr[0]` where `(` / `[` is the only strong symbol
	if !strings.ContainsAny(tok, "!@#$%^&*~?<>") {
		// Only `()[]{}+=` present: require upper+lower+digit and >=2 symbols so `foo(123)` / `a[0]=1` never trigger
		if !(hasUpper && hasLower && hasDigit && strongSymCount >= 2) {
			return false
		}
	}
	return hasInteriorStrongSym || strongSymCount >= 2 || (hasUpper && hasLower && hasDigit)
}

func looksLikeInfraIdentifier(tok string) bool {
	// Patterns like `k8s-prod-01`, `node-01`, `worker01`, `mysql8`, `x86_64`, `utf-8`, `centos7`, `java17`
	low := strings.ToLower(tok)
	for _, pref := range []string{"k8s", "node", "worker", "master", "server", "host", "prod", "dev", "uat", "sit", "test", "app", "svc", "pod", "vm", "ecs", "rds", "mysql", "redis", "mongo", "nginx", "java", "jdk", "python", "go1", "centos", "ubuntu", "linux", "win", "x86", "arm", "utf", "gbk", "ipv", "http", "tls", "ssl", "acp"} {
		if strings.HasPrefix(low, pref) {
			// If remainder is only digits / `-` / `_` / `.`, it's an infra/version tag, not a password.
			rest := low[len(pref):]
			simple := true
			for i := 0; i < len(rest); i++ {
				c := rest[i]
				if !((c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
					simple = false
					break
				}
			}
			if simple {
				return true
			}
		}
	}
	return false
}

func isBase64UserPass(cand string) bool {
	if len(cand) < 12 || len(cand) > 256 {
		return false
	}
	// Must have mixed case or digits/symbols (reject plain English words like `Authentication`)
	hasDigit := false
	hasUpper := false
	hasLower := false
	for i := 0; i < len(cand); i++ {
		c := cand[i]
		if c >= '0' && c <= '9' {
			hasDigit = true
		} else if c >= 'A' && c <= 'Z' {
			hasUpper = true
		} else if c >= 'a' && c <= 'z' {
			hasLower = true
		}
	}
	if !(hasDigit || (hasUpper && hasLower)) {
		return false
	}
	padded := cand
	if rem := len(padded) % 4; rem != 0 {
		if rem == 1 {
			return false
		}
		padded += strings.Repeat("=", 4-rem)
	}
	raw, err := base64.StdEncoding.DecodeString(padded)
	if err != nil || len(raw) < 7 || len(raw) > 160 {
		return false
	}
	for _, b := range raw {
		if b < 0x20 || b > 0x7E {
			return false
		}
	}
	decoded := string(raw)
	colon := strings.IndexByte(decoded, ':')
	if colon < 2 || colon+4 > len(decoded) {
		return false
	}
	user := decoded[:colon]
	pass := decoded[colon+1:]
	// Reject URL schemes or common headers (`http://...`, `https://...`, `urn:...`, `Bearer:...`)
	switch strings.ToLower(user) {
	case "http", "https", "ftp", "ssh", "urn", "data", "mailto", "file", "tcp", "udp", "type", "name", "host", "port":
		return false
	}
	for i := 0; i < len(user); i++ {
		c := user[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' || c == '@') {
			return false
		}
	}
	for i := 0; i < len(pass); i++ {
		if pass[i] == ' ' || pass[i] == '\t' {
			return false
		}
	}
	return true
}

func hasMixedHexDigitsAndLetters(s string) bool {
	digits := 0
	letters := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			digits++
		} else if (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			letters++
		} else {
			return false
		}
	}
	return digits >= 4 && letters >= 4
}

func isPlausibleDomainName(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	if len(low) < 4 || len(low) > 253 || strings.HasPrefix(low, ".") || strings.HasSuffix(low, ".") {
		return false
	}
	if reIPv4.MatchString(low) || reFileExtTail.MatchString(low) {
		return false
	}
	parts := strings.Split(low, ".")
	if len(parts) < 2 {
		return false
	}
	tld := parts[len(parts)-1]
	if !validDomainTLDs[tld] {
		return false
	}
	// At least one non-numeric letter in the host labels
	hasLetter := false
	for _, p := range parts[:len(parts)-1] {
		if p == "" {
			return false
		}
		for i := 0; i < len(p); i++ {
			if p[i] >= 'a' && p[i] <= 'z' {
				hasLetter = true
			}
		}
	}
	return hasLetter
}

func isPublicOrIgnoredDomain(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	for _, pub := range publicDomainSuffixes {
		if low == pub || strings.HasSuffix(low, "."+pub) {
			return true
		}
	}
	return false
}
