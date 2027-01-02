package hosts

import (
	"fmt"
	"net/netip"
	"sort"
	"strings"
)

type DiagnosticSeverity string

const (
	DiagnosticError   DiagnosticSeverity = "error"
	DiagnosticWarning DiagnosticSeverity = "warning"
)

// Diagnostic describes a line-level syntax or conflict issue in a hosts profile.
type Diagnostic struct {
	Line     int                `json:"line"`     // 0-based line index
	StartCol int                `json:"startCol"` // byte offset within line
	EndCol   int                `json:"endCol"`   // byte offset within line
	Severity DiagnosticSeverity `json:"severity"`
	Code     string             `json:"code"`
	Message  string             `json:"message"`
}

type tokenSpan struct {
	text  string
	start int
	end   int
}

type hostRecordKey struct {
	family string
	host   string
}

type peerEntry struct {
	ip    string
	label string
}

// ParseHostIP validates and canonicalizes an IPv4 or IPv6 address (including IPv6 zone IDs
// such as fe80::1%eth0 and IPv4-mapped IPv6 addresses such as ::ffff:127.0.0.1).
func ParseHostIP(value string) (addr netip.Addr, family string, ok bool) {
	parsed, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil {
		return netip.Addr{}, "", false
	}
	if parsed.Is4() {
		return parsed, "ipv4", true
	}
	return parsed, "ipv6", true
}

func looksLikeIP(value string) bool {
	_, _, ok := ParseHostIP(value)
	return ok
}

func canonicalHost(raw string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	h = strings.TrimSuffix(h, ".")
	return h
}

func isValidHostname(raw string) bool {
	h := canonicalHost(raw)
	if h == "" || len(h) > 253 {
		return false
	}
	if strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") {
		return false
	}
	labels := strings.Split(h, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			ch := label[i]
			ok := (ch >= 'a' && ch <= 'z') ||
				(ch >= '0' && ch <= '9') ||
				ch == '-' || ch == '_'
			if !ok {
				return false
			}
		}
	}
	return true
}

func scanLineTokens(line string) []tokenSpan {
	if idx := strings.IndexByte(line, '#'); idx >= 0 {
		line = line[:idx]
	}
	var out []tokenSpan
	i := 0
	for i < len(line) {
		for i < len(line) && (line[i] == ' ' || line[i] == '\t' || line[i] == '\r') {
			i++
		}
		if i >= len(line) {
			break
		}
		start := i
		for i < len(line) && line[i] != ' ' && line[i] != '\t' && line[i] != '\r' {
			i++
		}
		out = append(out, tokenSpan{
			text:  line[start:i],
			start: start,
			end:   i,
		})
	}
	return out
}

func detectConflicts(content string) []Conflict {
	mapping := map[hostRecordKey]map[string]bool{}
	normalized := strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n")
	for _, raw := range strings.Split(normalized, "\n") {
		tokens := scanLineTokens(raw)
		if len(tokens) < 2 {
			continue
		}
		addr, family, ok := ParseHostIP(tokens[0].text)
		if !ok {
			continue
		}
		canonIP := addr.String()
		for _, tok := range tokens[1:] {
			host := canonicalHost(tok.text)
			if host == "" {
				continue
			}
			key := hostRecordKey{family: family, host: host}
			if mapping[key] == nil {
				mapping[key] = map[string]bool{}
			}
			mapping[key][canonIP] = true
		}
	}
	conflicts := []Conflict{}
	for key, ipsMap := range mapping {
		if len(ipsMap) <= 1 {
			continue
		}
		ips := make([]string, 0, len(ipsMap))
		for ip := range ipsMap {
			ips = append(ips, ip)
		}
		sort.Strings(ips)
		conflicts = append(conflicts, Conflict{
			Host:   key.host,
			Family: key.family,
			IPs:    ips,
		})
	}
	sort.SliceStable(conflicts, func(i, j int) bool {
		if conflicts[i].Host != conflicts[j].Host {
			return conflicts[i].Host < conflicts[j].Host
		}
		return conflicts[i].Family < conflicts[j].Family
	})
	return conflicts
}

// DiagnoseContent validates hosts syntax and intra-file conflicts for content.
func DiagnoseContent(content string) []Diagnostic {
	return DiagnoseProfile(content, nil)
}

// DiagnoseProfile returns line-level syntax errors (invalid IPs, missing hosts, invalid
// hostnames) and IPv4/IPv6-aware conflict diagnostics within content and against peerProfiles.
func DiagnoseProfile(content string, peerProfiles []Profile) []Diagnostic {
	normalized := strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(normalized, "\n")

	// Collect mappings from peer profiles (e.g. other enabled profiles + system base hosts).
	peerMap := map[hostRecordKey][]peerEntry{}
	for _, peer := range peerProfiles {
		peerNorm := strings.ReplaceAll(strings.ReplaceAll(peer.Content, "\r\n", "\n"), "\r", "\n")
		label := strings.TrimSpace(peer.Title)
		if label == "" {
			label = peer.ID
		}
		for _, line := range strings.Split(peerNorm, "\n") {
			toks := scanLineTokens(line)
			if len(toks) < 2 {
				continue
			}
			addr, family, ok := ParseHostIP(toks[0].text)
			if !ok {
				continue
			}
			canonIP := addr.String()
			for _, tok := range toks[1:] {
				host := canonicalHost(tok.text)
				if host == "" {
					continue
				}
				key := hostRecordKey{family: family, host: host}
				peerMap[key] = append(peerMap[key], peerEntry{ip: canonIP, label: label})
			}
		}
	}

	// First pass on current content to gather all intra-file IP mappings per (family, host).
	localIPs := map[hostRecordKey]map[string]bool{}
	for _, line := range lines {
		toks := scanLineTokens(line)
		if len(toks) < 2 {
			continue
		}
		addr, family, ok := ParseHostIP(toks[0].text)
		if !ok {
			continue
		}
		canonIP := addr.String()
		for _, tok := range toks[1:] {
			host := canonicalHost(tok.text)
			if host == "" {
				continue
			}
			key := hostRecordKey{family: family, host: host}
			if localIPs[key] == nil {
				localIPs[key] = map[string]bool{}
			}
			localIPs[key][canonIP] = true
		}
	}

	var diags []Diagnostic
	for lineIdx, line := range lines {
		toks := scanLineTokens(line)
		if len(toks) == 0 {
			continue
		}
		addr, family, ok := ParseHostIP(toks[0].text)
		if !ok {
			diags = append(diags, Diagnostic{
				Line:     lineIdx,
				StartCol: toks[0].start,
				EndCol:   toks[0].end,
				Severity: DiagnosticError,
				Code:     "invalid-ip",
				Message:  fmt.Sprintf("无效的 IP 地址：%s", toks[0].text),
			})
			continue
		}
		if len(toks) < 2 {
			diags = append(diags, Diagnostic{
				Line:     lineIdx,
				StartCol: toks[0].start,
				EndCol:   toks[0].end,
				Severity: DiagnosticWarning,
				Code:     "missing-host",
				Message:  "该行只有 IP 地址，缺少对应的域名",
			})
			continue
		}

		canonIP := addr.String()
		for _, tok := range toks[1:] {
			host := canonicalHost(tok.text)
			if !isValidHostname(tok.text) {
				diags = append(diags, Diagnostic{
					Line:     lineIdx,
					StartCol: tok.start,
					EndCol:   tok.end,
					Severity: DiagnosticWarning,
					Code:     "invalid-host",
					Message:  fmt.Sprintf("域名格式异常：%s", tok.text),
				})
				continue
			}
			key := hostRecordKey{family: family, host: host}
			otherIPSet := map[string]string{}
			for ip := range localIPs[key] {
				if ip != canonIP {
					otherIPSet[ip] = "当前配置"
				}
			}
			for _, pe := range peerMap[key] {
				if pe.ip != canonIP {
					if prev, exists := otherIPSet[pe.ip]; !exists || prev == "当前配置" {
						otherIPSet[pe.ip] = pe.label
					}
				}
			}
			if len(otherIPSet) > 0 {
				ips := make([]string, 0, len(otherIPSet))
				for ip := range otherIPSet {
					ips = append(ips, ip)
				}
				sort.Strings(ips)
				details := make([]string, 0, len(ips))
				for _, ip := range ips {
					details = append(details, fmt.Sprintf("%s (%s)", ip, otherIPSet[ip]))
				}
				diags = append(diags, Diagnostic{
					Line:     lineIdx,
					StartCol: tok.start,
					EndCol:   tok.end,
					Severity: DiagnosticWarning,
					Code:     "conflict",
					Message:  fmt.Sprintf("%s 域名 %s 与其他 %s 规则冲突：%s", strings.ToUpper(family), host, strings.ToUpper(family), strings.Join(details, "、")),
				})
			}
		}
	}
	return diags
}
