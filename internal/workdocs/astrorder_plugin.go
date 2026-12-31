package workdocs

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

//go:embed astrorderplugin/fancun-workdocs/plugin.json
var embeddedAstrorderPluginManifest []byte

//go:embed astrorderplugin/fancun-workdocs/skills/fancun-workdocs/SKILL.md
var embeddedAstrorderPluginSkill []byte

const (
	AstrorderPluginID          = "fancun-workdocs"
	AstrorderPluginZIPFilename = "fancun-workdocs-astrorder-plugin.zip"
)

var reAstrorderSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,47}$`)

type astrorderPluginManifest struct {
	SchemaVersion int                       `json:"schema_version"`
	ID            string                    `json:"id"`
	Name          string                    `json:"name"`
	Version       string                    `json:"version"`
	Category      string                    `json:"category"`
	Description   string                    `json:"description"`
	Icon          string                    `json:"icon"`
	Permissions   []string                  `json:"permissions"`
	Backend       astrorderPluginBackend    `json:"backend"`
	Settings      astrorderPluginSettings   `json:"settings"`
	Contributes   astrorderPluginContribute `json:"contributes"`
}

type astrorderPluginBackend struct {
	Type string `json:"type"`
}

type astrorderPluginSettings struct {
	Mode         string                       `json:"mode"`
	TestEndpoint string                       `json:"test_endpoint"`
	Schema       []astrorderPluginSchemaField `json:"schema"`
}

type astrorderPluginSchemaField struct {
	Key          string `json:"key"`
	Label        string `json:"label"`
	Description  string `json:"description,omitempty"`
	Type         string `json:"type"`
	Required     bool   `json:"required"`
	DefaultValue string `json:"default_value,omitempty"`
	Placeholder  string `json:"placeholder,omitempty"`
}

type astrorderPluginContribute struct {
	MCPServers  []astrorderPluginMCPServer `json:"mcp_servers"`
	AgentSkills []string                   `json:"agent_skills"`
}

type astrorderPluginMCPServer struct {
	Slug         string            `json:"slug"`
	DisplayName  string            `json:"display_name"`
	Description  string            `json:"description"`
	URL          string            `json:"url"`
	Headers      map[string]string `json:"headers,omitempty"`
	RequireAuth  bool              `json:"require_auth"`
	AutoDispatch bool              `json:"auto_dispatch"`
}

// AstrorderPluginDir returns the local materialized Astrorder external plugin directory
// under Fancun's application data folder: `<storageDir>/astrorder-plugin/fancun-workdocs`.
func (s *Service) AstrorderPluginDir() string {
	return filepath.Join(s.storageDir, "astrorder-plugin", AstrorderPluginID)
}

// AstrorderPluginEffectiveURL returns the recommended MCP Streamable-HTTP URL written as
// the non-secret `mcp_url` default value in plugin.json (uses primary LAN endpoint when LAN
// access is enabled and available, otherwise local loopback).
func (s *Service) AstrorderPluginEffectiveURL() string {
	st := s.MCPStatus()
	if st.AllowLAN && strings.TrimSpace(st.LANEndpoint) != "" {
		return strings.TrimSpace(st.LANEndpoint)
	}
	if strings.TrimSpace(st.Endpoint) != "" {
		return strings.TrimSpace(st.Endpoint)
	}
	return "http://127.0.0.1:18765/mcp"
}

// RenderAstrorderPluginManifest renders a spec-compliant Astrorder external plugin.json
// with `mcp_url.default_value` updated to the current Fancun MCP endpoint.
// It NEVER embeds any plaintext token into plugin.json.
func (s *Service) RenderAstrorderPluginManifest() ([]byte, error) {
	return renderAstrorderPluginManifestForURL(s.AstrorderPluginEffectiveURL())
}

func renderAstrorderPluginManifestForURL(mcpURL string) ([]byte, error) {
	var manifest astrorderPluginManifest
	if err := json.Unmarshal(embeddedAstrorderPluginManifest, &manifest); err != nil {
		return nil, fmt.Errorf("解析内置星序插件模板失败: %w", err)
	}
	mcpURL = strings.TrimSpace(mcpURL)
	if mcpURL == "" {
		mcpURL = "http://127.0.0.1:18765/mcp"
	}
	for i := range manifest.Settings.Schema {
		switch manifest.Settings.Schema[i].Key {
		case "mcp_url":
			manifest.Settings.Schema[i].DefaultValue = mcpURL
			manifest.Settings.Schema[i].Placeholder = mcpURL
		case "mcp_token":
			// Security invariant: never persist plaintext token inside plugin.json.
			manifest.Settings.Schema[i].DefaultValue = ""
		}
	}
	for _, srv := range manifest.Contributes.MCPServers {
		if !reAstrorderSlug.MatchString(srv.Slug) {
			return nil, fmt.Errorf("非法插件 MCP slug: %q", srv.Slug)
		}
	}
	out, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// AstrorderPluginSkillMarkdown returns the embedded SKILL.md content for fancun-workdocs.
func AstrorderPluginSkillMarkdown() []byte {
	return append([]byte(nil), embeddedAstrorderPluginSkill...)
}

// EnsureAstrorderPluginMaterialized writes or refreshes `<storageDir>/astrorder-plugin/fancun-workdocs/`
// with the latest `plugin.json` (reflecting the active MCP endpoint, zero plaintext token) and `SKILL.md`.
func (s *Service) EnsureAstrorderPluginMaterialized() (string, error) {
	pluginDir := s.AstrorderPluginDir()
	skillDir := filepath.Join(pluginDir, "skills", AstrorderPluginID)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		return "", fmt.Errorf("创建星序插件目录失败: %w", err)
	}
	manifestBytes, err := s.RenderAstrorderPluginManifest()
	if err != nil {
		return "", err
	}
	if err := atomicWriteBytes(filepath.Join(pluginDir, "plugin.json"), manifestBytes, 0o644); err != nil {
		return "", fmt.Errorf("写入 plugin.json 失败: %w", err)
	}
	if err := atomicWriteBytes(filepath.Join(skillDir, "SKILL.md"), embeddedAstrorderPluginSkill, 0o644); err != nil {
		return "", fmt.Errorf("写入 SKILL.md 失败: %w", err)
	}
	return pluginDir, nil
}

// BuildAstrorderPluginZIPBytes builds a standard single-root-folder ZIP archive containing
// `fancun-workdocs/plugin.json` and `fancun-workdocs/skills/fancun-workdocs/SKILL.md`
// with zero path traversal and zero plaintext token.
func (s *Service) BuildAstrorderPluginZIPBytes() ([]byte, error) {
	manifestBytes, err := s.RenderAstrorderPluginManifest()
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	entries := []struct {
		name string
		data []byte
	}{
		{name: AstrorderPluginID + "/plugin.json", data: manifestBytes},
		{name: AstrorderPluginID + "/skills/" + AstrorderPluginID + "/SKILL.md", data: embeddedAstrorderPluginSkill},
	}
	for _, entry := range entries {
		if strings.Contains(entry.name, "..") || strings.HasPrefix(entry.name, "/") {
			_ = zw.Close()
			return nil, errors.New("非法的 ZIP 归档路径")
		}
		w, err := zw.Create(entry.name)
		if err != nil {
			_ = zw.Close()
			return nil, err
		}
		if _, err := w.Write(entry.data); err != nil {
			_ = zw.Close()
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ExportAstrorderPluginZIP writes `fancun-workdocs-astrorder-plugin.zip` atomically to destPath.
func (s *Service) ExportAstrorderPluginZIP(destPath string) error {
	destPath = strings.TrimSpace(destPath)
	if destPath == "" {
		return errors.New("缺少导出文件路径")
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	raw, err := s.BuildAstrorderPluginZIPBytes()
	if err != nil {
		return err
	}
	return atomicWriteBytes(destPath, raw, 0o644)
}

func atomicWriteBytes(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		// Windows rename over existing file fallback
		if wErr := os.WriteFile(path, data, perm); wErr != nil {
			_ = os.Remove(tmp)
			return wErr
		}
		_ = os.Remove(tmp)
	}
	return nil
}
