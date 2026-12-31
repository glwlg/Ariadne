package workdocs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

const agentMCPServerKey = "fancun-workdocs"

// AgentIntegrationStatus describes detection and MCP/Skill installation state for one AI Agent.
type AgentIntegrationStatus struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Vendor         string `json:"vendor"`
	Region         string `json:"region"`      // "global" or "domestic"
	RegionLabel    string `json:"regionLabel"` // "国际" or "国内"
	Detected       bool   `json:"detected"`
	MCPConfigPath  string `json:"mcpConfigPath"`
	SkillPath      string `json:"skillPath"`
	ConfigFormat   string `json:"configFormat"` // "json" or "toml"
	MCPInstalled   bool   `json:"mcpInstalled"`
	MCPUpToDate    bool   `json:"mcpUpToDate"`
	SkillInstalled bool   `json:"skillInstalled"`
}

// agentHostEnv abstracts host filesystem/PATH lookup so unit tests stay 100% isolated.
type agentHostEnv struct {
	goos       string
	homeDir    string
	appDataDir string // Windows %APPDATA%, macOS ~/Library/Application Support, Linux ~/.config
	localApp   string // Windows %LOCALAPPDATA%
	lookPath   func(file string) (string, error)
}

func defaultAgentHostEnv() agentHostEnv {
	home, _ := os.UserHomeDir()
	appData := strings.TrimSpace(os.Getenv("APPDATA"))
	if appData == "" {
		if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
			appData = cfg
		} else if home != "" {
			appData = filepath.Join(home, ".config")
		}
	}
	localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	return agentHostEnv{
		goos:       runtime.GOOS,
		homeDir:    home,
		appDataDir: appData,
		localApp:   localApp,
		lookPath:   exec.LookPath,
	}
}

func (s *Service) currentAgentEnv() agentHostEnv {
	s.mu.RLock()
	ov := s.agentEnvOverride
	s.mu.RUnlock()
	if ov != nil {
		return *ov
	}
	return defaultAgentHostEnv()
}

// SetAstrorderDetector allows tests or callers to override Astrorder installation detection.
func (s *Service) SetAstrorderDetector(fn func() bool) {
	s.mu.Lock()
	s.astrorderDetector = fn
	s.mu.Unlock()
}

// DetectAstrorderInstalled reports whether Astrorder (星序) appears installed on the current host.
func (s *Service) DetectAstrorderInstalled() bool {
	s.mu.RLock()
	custom := s.astrorderDetector
	s.mu.RUnlock()
	if custom != nil {
		return custom()
	}
	return detectAstrorderInEnv(s.currentAgentEnv())
}

func detectAstrorderInEnv(env agentHostEnv) bool {
	var paths []string
	if env.homeDir != "" {
		paths = append(paths, filepath.Join(env.homeDir, ".astrorder"))
	}
	if env.appDataDir != "" {
		paths = append(paths, filepath.Join(env.appDataDir, "Astrorder"))
	}
	switch env.goos {
	case "windows":
		if env.localApp != "" {
			paths = append(paths,
				filepath.Join(env.localApp, "Programs", "Astrorder", "Astrorder.exe"),
				filepath.Join(env.localApp, "Programs", "Astrorder", "astrorder.exe"),
				filepath.Join(env.localApp, "Astrorder", "Astrorder.exe"),
			)
		}
	case "darwin":
		paths = append(paths,
			"/Applications/Astrorder.app",
			"/Applications/星序.app",
		)
		if env.homeDir != "" {
			paths = append(paths,
				filepath.Join(env.homeDir, "Applications", "Astrorder.app"),
				filepath.Join(env.homeDir, "Applications", "星序.app"),
			)
		}
	}
	for _, p := range paths {
		if pathExists(p) {
			return true
		}
	}
	if env.lookPath != nil {
		for _, bin := range []string{"aoa", "astrorderctl"} {
			if _, err := env.lookPath(bin); err == nil {
				return true
			}
		}
	}
	return false
}

type agentSpec struct {
	id           string
	name         string
	vendor       string
	region       string
	regionLabel  string
	configFormat string // "json" or "toml"
	urlField     string // "url", "serverUrl", or "httpUrl"
	includeType  string // optional "http" for Claude Code
	resolve      func(env agentHostEnv) (mcpPath, skillPath string, detected bool)
}

func buildAgentSpecs() []agentSpec {
	return []agentSpec{
		// ── 国际 (5) ──
		{
			id: "claude-code", name: "Claude Code", vendor: "Anthropic",
			region: "global", regionLabel: "国际",
			configFormat: "json", urlField: "url", includeType: "http",
			resolve: func(env agentHostEnv) (string, string, bool) {
				mcpPath := filepath.Join(env.homeDir, ".claude.json")
				skillPath := filepath.Join(env.homeDir, ".claude", "skills", agentMCPServerKey, "SKILL.md")
				det := pathExists(mcpPath) || pathExists(filepath.Join(env.homeDir, ".claude")) || binInPath(env, "claude")
				return mcpPath, skillPath, det
			},
		},
		{
			id: "claude-desktop", name: "Claude Desktop", vendor: "Anthropic",
			region: "global", regionLabel: "国际",
			configFormat: "json", urlField: "url",
			resolve: func(env agentHostEnv) (string, string, bool) {
				dir := filepath.Join(env.appDataDir, "Claude")
				mcpPath := filepath.Join(dir, "claude_desktop_config.json")
				skillPath := filepath.Join(env.homeDir, ".claude", "skills", agentMCPServerKey, "SKILL.md")
				det := pathExists(dir) ||
					(env.goos == "darwin" && pathExists("/Applications/Claude.app")) ||
					(env.goos == "windows" && env.localApp != "" && pathExists(filepath.Join(env.localApp, "AnthropicClaude")))
				return mcpPath, skillPath, det
			},
		},
		{
			id: "codex", name: "Codex", vendor: "OpenAI",
			region: "global", regionLabel: "国际",
			configFormat: "toml", urlField: "url",
			resolve: func(env agentHostEnv) (string, string, bool) {
				dir := filepath.Join(env.homeDir, ".codex")
				mcpPath := filepath.Join(dir, "config.toml")
				skillPath := filepath.Join(dir, "skills", agentMCPServerKey, "SKILL.md")
				det := pathExists(dir) || binInPath(env, "codex")
				return mcpPath, skillPath, det
			},
		},
		{
			id: "cursor", name: "Cursor", vendor: "Anysphere",
			region: "global", regionLabel: "国际",
			configFormat: "json", urlField: "url",
			resolve: func(env agentHostEnv) (string, string, bool) {
				dir := filepath.Join(env.homeDir, ".cursor")
				mcpPath := filepath.Join(dir, "mcp.json")
				skillPath := filepath.Join(dir, "skills", agentMCPServerKey, "SKILL.md")
				det := pathExists(dir) || binInPath(env, "cursor") ||
					(env.goos == "darwin" && pathExists("/Applications/Cursor.app")) ||
					(env.goos == "windows" && env.localApp != "" && pathExists(filepath.Join(env.localApp, "Programs", "cursor", "Cursor.exe")))
				return mcpPath, skillPath, det
			},
		},
		{
			id: "windsurf", name: "Windsurf", vendor: "Codeium",
			region: "global", regionLabel: "国际",
			configFormat: "json", urlField: "serverUrl",
			resolve: func(env agentHostEnv) (string, string, bool) {
				dir := filepath.Join(env.homeDir, ".codeium", "windsurf")
				mcpPath := filepath.Join(dir, "mcp_config.json")
				skillPath := filepath.Join(dir, "skills", agentMCPServerKey, "SKILL.md")
				det := pathExists(dir) ||
					(env.goos == "darwin" && pathExists("/Applications/Windsurf.app")) ||
					(env.goos == "windows" && env.localApp != "" && pathExists(filepath.Join(env.localApp, "Programs", "windsurf", "Windsurf.exe")))
				return mcpPath, skillPath, det
			},
		},
		{
			id: "antigravity", name: "Antigravity", vendor: "Google",
			region: "global", regionLabel: "国际",
			configFormat: "json", urlField: "serverUrl",
			resolve: func(env agentHostEnv) (string, string, bool) {
				agDir := filepath.Join(env.homeDir, ".gemini", "antigravity")
				agCLIDir := filepath.Join(env.homeDir, ".gemini", "antigravity-cli")
				cfgSkillsDir := filepath.Join(env.homeDir, ".gemini", "config")
				mcpPath := filepath.Join(agDir, "mcp_config.json")
				skillPath := filepath.Join(agDir, "skills", agentMCPServerKey, "SKILL.md")
				if !pathExists(agDir) && pathExists(agCLIDir) {
					mcpPath = filepath.Join(agCLIDir, "mcp_config.json")
				}
				if pathExists(cfgSkillsDir) && !pathExists(filepath.Join(agDir, "skills")) {
					skillPath = filepath.Join(cfgSkillsDir, "skills", agentMCPServerKey, "SKILL.md")
				}
				det := pathExists(agDir) || pathExists(agCLIDir) || binInPath(env, "agy")
				return mcpPath, skillPath, det
			},
		},

		// ── 国内 (7) ──
		{
			id: "workbuddy", name: "WorkBuddy", vendor: "腾讯",
			region: "domestic", regionLabel: "国内",
			configFormat: "json", urlField: "url",
			resolve: func(env agentHostEnv) (string, string, bool) {
				root := filepath.Join(env.homeDir, ".workbuddy")
				if custom := strings.TrimSpace(os.Getenv("WORKBUDDY_HOME")); custom != "" && env.homeDir == defaultAgentHostEnv().homeDir {
					root = custom
				}
				mcpPath := filepath.Join(root, "mcp.json")
				skillPath := filepath.Join(root, "skills", agentMCPServerKey, "SKILL.md")
				det := pathExists(root) ||
					(env.appDataDir != "" && pathExists(filepath.Join(env.appDataDir, "WorkBuddy"))) ||
					(env.goos == "windows" && env.localApp != "" && pathExists(filepath.Join(env.localApp, "Programs", "WorkBuddy"))) ||
					(env.goos == "darwin" && pathExists("/Applications/WorkBuddy.app"))
				return mcpPath, skillPath, det
			},
		},
		{
			id: "qianwen-office", name: "千问办公", vendor: "阿里巴巴",
			region: "domestic", regionLabel: "国内",
			configFormat: "json", urlField: "url",
			resolve: func(env agentHostEnv) (string, string, bool) {
				root := filepath.Join(env.homeDir, ".qoderwork")
				altRoot := filepath.Join(env.homeDir, ".qianwen-work")
				if !pathExists(root) && pathExists(altRoot) {
					root = altRoot
				}
				mcpPath := filepath.Join(root, "mcp.json")
				skillPath := filepath.Join(root, "skills", agentMCPServerKey, "SKILL.md")
				det := pathExists(root) || pathExists(altRoot) ||
					(env.appDataDir != "" && (pathExists(filepath.Join(env.appDataDir, "QoderWork")) || pathExists(filepath.Join(env.appDataDir, "千问办公")))) ||
					(env.goos == "windows" && env.localApp != "" && (pathExists(filepath.Join(env.localApp, "Programs", "QoderWork")) || pathExists(filepath.Join(env.localApp, "Programs", "千问办公")))) ||
					(env.goos == "darwin" && (pathExists("/Applications/QoderWork.app") || pathExists("/Applications/千问办公.app")))
				return mcpPath, skillPath, det
			},
		},
		{
			id: "trae", name: "Trae", vendor: "字节跳动",
			region: "domestic", regionLabel: "国内",
			configFormat: "json", urlField: "url",
			resolve: func(env agentHostEnv) (string, string, bool) {
				// Auto-select Trae CN vs international Trae depending on which is installed.
				cnAppDir := filepath.Join(env.appDataDir, "Trae CN")
				intlAppDir := filepath.Join(env.appDataDir, "Trae")
				cnHomeDir := filepath.Join(env.homeDir, ".trae-cn")
				intlHomeDir := filepath.Join(env.homeDir, ".trae")

				useIntl := (pathExists(intlAppDir) || pathExists(intlHomeDir)) && !(pathExists(cnAppDir) || pathExists(cnHomeDir))
				appDir := cnAppDir
				skillRoot := cnHomeDir
				if useIntl {
					appDir = intlAppDir
					skillRoot = intlHomeDir
				}
				mcpPath := filepath.Join(appDir, "User", "mcp.json")
				skillPath := filepath.Join(skillRoot, "skills", agentMCPServerKey, "SKILL.md")
				det := pathExists(cnAppDir) || pathExists(intlAppDir) || pathExists(cnHomeDir) || pathExists(intlHomeDir) ||
					(env.goos == "darwin" && (pathExists("/Applications/Trae.app") || pathExists("/Applications/Trae CN.app")))
				return mcpPath, skillPath, det
			},
		},
		{
			id: "qwen-code", name: "Qwen Code", vendor: "阿里通义",
			region: "domestic", regionLabel: "国内",
			configFormat: "json", urlField: "httpUrl",
			resolve: func(env agentHostEnv) (string, string, bool) {
				dir := filepath.Join(env.homeDir, ".qwen")
				mcpPath := filepath.Join(dir, "settings.json")
				skillPath := filepath.Join(dir, "skills", agentMCPServerKey, "SKILL.md")
				det := pathExists(dir) || binInPath(env, "qwen")
				return mcpPath, skillPath, det
			},
		},
		{
			id: "qoder", name: "Qoder", vendor: "阿里巴巴",
			region: "domestic", regionLabel: "国内",
			configFormat: "json", urlField: "url",
			resolve: func(env agentHostEnv) (string, string, bool) {
				dir := filepath.Join(env.homeDir, ".qoder")
				mcpPath := filepath.Join(dir, "mcp.json")
				skillPath := filepath.Join(dir, "skills", agentMCPServerKey, "SKILL.md")
				det := pathExists(dir) ||
					(env.appDataDir != "" && pathExists(filepath.Join(env.appDataDir, "Qoder"))) ||
					(env.goos == "darwin" && pathExists("/Applications/Qoder.app")) ||
					binInPath(env, "qoder")
				return mcpPath, skillPath, det
			},
		},
		{
			id: "codebuddy", name: "CodeBuddy", vendor: "腾讯",
			region: "domestic", regionLabel: "国内",
			configFormat: "json", urlField: "url",
			resolve: func(env agentHostEnv) (string, string, bool) {
				dir := filepath.Join(env.homeDir, ".codebuddy")
				mcpPath := filepath.Join(dir, "mcp.json")
				skillPath := filepath.Join(dir, "skills", agentMCPServerKey, "SKILL.md")
				det := pathExists(dir) ||
					(env.appDataDir != "" && pathExists(filepath.Join(env.appDataDir, "CodeBuddy"))) ||
					(env.goos == "darwin" && pathExists("/Applications/CodeBuddy.app")) ||
					binInPath(env, "codebuddy")
				return mcpPath, skillPath, det
			},
		},
		{
			id: "cherry-studio", name: "Cherry Studio", vendor: "CherryHQ",
			region: "domestic", regionLabel: "国内",
			configFormat: "json", urlField: "url",
			resolve: func(env agentHostEnv) (string, string, bool) {
				appDir := filepath.Join(env.appDataDir, "CherryStudio")
				homeDir := filepath.Join(env.homeDir, ".cherrystudio")
				mcpPath := filepath.Join(appDir, "mcp.json")
				if !pathExists(appDir) && pathExists(homeDir) {
					mcpPath = filepath.Join(homeDir, "mcp.json")
				}
				skillPath := filepath.Join(homeDir, "skills", agentMCPServerKey, "SKILL.md")
				det := pathExists(appDir) || pathExists(homeDir) ||
					(env.goos == "darwin" && pathExists("/Applications/Cherry Studio.app")) ||
					(env.goos == "windows" && env.localApp != "" && pathExists(filepath.Join(env.localApp, "Programs", "Cherry Studio")))
				return mcpPath, skillPath, det
			},
		},
		{
			id: "kimi", name: "Kimi Code", vendor: "月之暗面",
			region: "domestic", regionLabel: "国内",
			configFormat: "json", urlField: "url",
			resolve: func(env agentHostEnv) (string, string, bool) {
				dir := filepath.Join(env.homeDir, ".kimi")
				mcpPath := filepath.Join(dir, "mcp.json")
				skillPath := filepath.Join(dir, "skills", agentMCPServerKey, "SKILL.md")
				det := pathExists(dir) || binInPath(env, "kimi")
				return mcpPath, skillPath, det
			},
		},
	}
}

func pathExists(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

func binInPath(env agentHostEnv, name string) bool {
	if env.lookPath == nil || strings.TrimSpace(name) == "" {
		return false
	}
	_, err := env.lookPath(name)
	return err == nil
}

// ListAgentIntegrations inspects all mainstream global and domestic AI Agents on the host
// and reports their detection, MCP configuration, and Skill synchronization status.
func (s *Service) ListAgentIntegrations() []AgentIntegrationStatus {
	env := s.currentAgentEnv()
	st := s.MCPStatus()
	endpoint := st.Endpoint
	token := st.Token

	specs := buildAgentSpecs()
	out := make([]AgentIntegrationStatus, 0, len(specs))
	for _, sp := range specs {
		out = append(out, inspectAgentSpec(sp, env, endpoint, token))
	}
	// Sort within each region: detected first, preserving curated order otherwise.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Region != out[j].Region {
			return out[i].Region == "global"
		}
		if out[i].Detected != out[j].Detected {
			return out[i].Detected
		}
		return false
	})
	return out
}

func findAgentSpec(agentID string) (agentSpec, bool) {
	for _, sp := range buildAgentSpecs() {
		if sp.id == agentID {
			return sp, true
		}
	}
	return agentSpec{}, false
}

func inspectAgentSpec(sp agentSpec, env agentHostEnv, endpoint, token string) AgentIntegrationStatus {
	mcpPath, skillPath, detected := sp.resolve(env)
	mcpInstalled, mcpUpToDate := inspectAgentMCPFile(sp, mcpPath, endpoint, token)
	skillInstalled := inspectAgentSkillFile(skillPath)
	return AgentIntegrationStatus{
		ID:             sp.id,
		Name:           sp.name,
		Vendor:         sp.vendor,
		Region:         sp.region,
		RegionLabel:    sp.regionLabel,
		Detected:       detected,
		MCPConfigPath:  mcpPath,
		SkillPath:      skillPath,
		ConfigFormat:   sp.configFormat,
		MCPInstalled:   mcpInstalled,
		MCPUpToDate:    mcpUpToDate,
		SkillInstalled: skillInstalled,
	}
}

func inspectAgentSkillFile(skillPath string) bool {
	if skillPath == "" {
		return false
	}
	raw, err := os.ReadFile(skillPath)
	if err != nil || len(raw) == 0 {
		return false
	}
	return bytes.Contains(raw, []byte("fancun-workdocs"))
}

func inspectAgentMCPFile(sp agentSpec, mcpPath, endpoint, token string) (installed, upToDate bool) {
	raw, err := os.ReadFile(mcpPath)
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return false, false
	}
	wantAuth := "Bearer " + token
	if sp.configFormat == "toml" {
		body, ok := extractTOMLSection(string(raw), "mcp_servers."+agentMCPServerKey)
		if !ok {
			return false, false
		}
		up := strings.Contains(body, strconv.Quote(endpoint)) && (token == "" || strings.Contains(body, wantAuth))
		return true, up
	}

	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return false, false
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok {
		return false, false
	}
	entry, ok := servers[agentMCPServerKey].(map[string]any)
	if !ok {
		return false, false
	}
	gotURL, _ := entry[sp.urlField].(string)
	if gotURL == "" {
		gotURL, _ = entry["url"].(string)
	}
	var gotAuth string
	if hdrs, ok := entry["headers"].(map[string]any); ok {
		gotAuth, _ = hdrs["Authorization"].(string)
	}
	return true, gotURL == endpoint && (token == "" || gotAuth == wantAuth)
}

// InstallAgentIntegration writes/updates the `fancun-workdocs` MCP config and SKILL.md
// for the target AI Agent atomically without disturbing existing user entries.
func (s *Service) InstallAgentIntegration(agentID string) (AgentIntegrationStatus, error) {
	sp, ok := findAgentSpec(agentID)
	if !ok {
		return AgentIntegrationStatus{}, fmt.Errorf("未知的 Agent：%s", agentID)
	}
	env := s.currentAgentEnv()
	if strings.TrimSpace(env.homeDir) == "" {
		return AgentIntegrationStatus{}, errors.New("无法定位当前用户主目录")
	}
	st := s.MCPStatus()
	endpoint := st.Endpoint
	token := st.Token
	mcpPath, skillPath, _ := sp.resolve(env)

	if sp.configFormat == "toml" {
		if err := upsertTOMLMCPServer(mcpPath, endpoint, token); err != nil {
			return AgentIntegrationStatus{}, err
		}
	} else {
		if err := upsertJSONMCPServer(mcpPath, sp, endpoint, token); err != nil {
			return AgentIntegrationStatus{}, err
		}
	}

	if skillPath != "" {
		if err := writeFileAtomic(skillPath, embeddedAstrorderPluginSkill); err != nil {
			return AgentIntegrationStatus{}, fmt.Errorf("写入 Skill 失败: %w", err)
		}
	}
	return inspectAgentSpec(sp, env, endpoint, token), nil
}

// UninstallAgentIntegration removes only the `fancun-workdocs` MCP entry and its SKILL.md
// directory for the target Agent, leaving all other user configurations untouched.
func (s *Service) UninstallAgentIntegration(agentID string) (AgentIntegrationStatus, error) {
	sp, ok := findAgentSpec(agentID)
	if !ok {
		return AgentIntegrationStatus{}, fmt.Errorf("未知的 Agent：%s", agentID)
	}
	env := s.currentAgentEnv()
	st := s.MCPStatus()
	mcpPath, skillPath, _ := sp.resolve(env)

	if sp.configFormat == "toml" {
		if err := removeTOMLMCPServer(mcpPath); err != nil {
			return AgentIntegrationStatus{}, err
		}
	} else {
		if err := removeJSONMCPServer(mcpPath); err != nil {
			return AgentIntegrationStatus{}, err
		}
	}

	if skillPath != "" {
		_ = os.Remove(skillPath)
		skillDir := filepath.Dir(skillPath)
		if filepath.Base(skillDir) == agentMCPServerKey {
			_ = os.Remove(skillDir)
		}
	}
	return inspectAgentSpec(sp, env, st.Endpoint, st.Token), nil
}

// InstallAllDetectedAgents installs or updates MCP + Skill for every Agent detected on the host.
func (s *Service) InstallAllDetectedAgents() (installed int, failed []string) {
	for _, item := range s.ListAgentIntegrations() {
		if !item.Detected {
			continue
		}
		if _, err := s.InstallAgentIntegration(item.ID); err != nil {
			failed = append(failed, item.Name+": "+err.Error())
		} else {
			installed++
		}
	}
	return installed, failed
}

func backupConfigOnce(path string, existing []byte) {
	if len(existing) == 0 {
		return
	}
	bakPath := path + ".fancun.bak"
	if !pathExists(bakPath) {
		_ = os.WriteFile(bakPath, existing, 0o600)
	}
}

func upsertJSONMCPServer(path string, sp agentSpec, endpoint, token string) error {
	root := make(map[string]any)
	if raw, err := os.ReadFile(path); err == nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &root); err != nil {
			return fmt.Errorf("解析现有配置文件 %s 失败: %w", filepath.Base(path), err)
		}
		backupConfigOnce(path, raw)
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok || servers == nil {
		servers = make(map[string]any)
	}
	entry := map[string]any{
		sp.urlField: endpoint,
		"headers": map[string]string{
			"Authorization": "Bearer " + token,
		},
	}
	if sp.includeType != "" {
		entry["type"] = sp.includeType
	}
	servers[agentMCPServerKey] = entry
	root["mcpServers"] = servers

	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(path, data)
}

func removeJSONMCPServer(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return fmt.Errorf("解析配置文件 %s 失败: %w", filepath.Base(path), err)
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok {
		return nil
	}
	if _, exists := servers[agentMCPServerKey]; !exists {
		return nil
	}
	delete(servers, agentMCPServerKey)
	root["mcpServers"] = servers
	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(path, data)
}

func isMatchingTOMLSectionHeader(line, sectionName string) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "[") || !strings.HasSuffix(trimmed, "]") {
		return false
	}
	inner := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	if inner == sectionName {
		return true
	}
	// Handle quoted key forms like [mcp_servers."fancun-workdocs"]
	parts := strings.SplitN(sectionName, ".", 2)
	if len(parts) == 2 && inner == parts[0]+`."`+parts[1]+`"` {
		return true
	}
	return false
}

func isSubSectionOf(line, sectionName string) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "[") || !strings.HasSuffix(trimmed, "]") {
		return false
	}
	inner := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	if strings.HasPrefix(inner, sectionName+".") {
		return true
	}
	parts := strings.SplitN(sectionName, ".", 2)
	if len(parts) == 2 && strings.HasPrefix(inner, parts[0]+`."`+parts[1]+`".`) {
		return true
	}
	return false
}

func extractTOMLSection(content, sectionName string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	inTarget := false
	var buf strings.Builder
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if isMatchingTOMLSectionHeader(trimmed, sectionName) || isSubSectionOf(trimmed, sectionName) {
				inTarget = true
				buf.WriteString(line)
				buf.WriteByte('\n')
				continue
			}
			inTarget = false
			continue
		}
		if inTarget {
			buf.WriteString(line)
			buf.WriteByte('\n')
		}
	}
	if buf.Len() == 0 {
		return "", false
	}
	return buf.String(), true
}

func stripTOMLSection(content, sectionName string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	skipping := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if isMatchingTOMLSectionHeader(trimmed, sectionName) || isSubSectionOf(trimmed, sectionName) {
				skipping = true
				continue
			}
			skipping = false
		}
		if !skipping {
			out = append(out, line)
		}
	}
	cleaned := strings.TrimRight(strings.Join(out, "\n"), "\n")
	if cleaned == "" {
		return ""
	}
	return cleaned + "\n"
}

func upsertTOMLMCPServer(path, endpoint, token string) error {
	var existing string
	if raw, err := os.ReadFile(path); err == nil {
		backupConfigOnce(path, raw)
		existing = string(raw)
	}
	section := "mcp_servers." + agentMCPServerKey
	base := stripTOMLSection(existing, section)
	block := fmt.Sprintf("[mcp_servers.%q]\nurl = %s\nhttp_headers = { Authorization = %s }\n",
		agentMCPServerKey,
		strconv.Quote(endpoint),
		strconv.Quote("Bearer "+token),
	)
	var out string
	if strings.TrimSpace(base) == "" {
		out = block
	} else {
		out = base + "\n" + block
	}
	return writeFileAtomic(path, []byte(out))
}

func removeTOMLMCPServer(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	section := "mcp_servers." + agentMCPServerKey
	if _, ok := extractTOMLSection(string(raw), section); !ok {
		return nil
	}
	out := stripTOMLSection(string(raw), section)
	return writeFileAtomic(path, []byte(out))
}
