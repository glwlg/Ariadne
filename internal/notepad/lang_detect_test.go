package notepad

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetectLanguageByExtensionAndExtensionlessContent(t *testing.T) {
	extCases := map[string]Language{
		"app.py":        LangPython,
		"main.go":       LangGo,
		"pom.xml":       LangXML,
		"config.yaml":   LangYAML,
		"index.ts":      LangJS,
		"deploy.sh":     LangShell,
		"settings.ini":  LangINI,
		"query.sql":     LangSQL,
		"Makefile":      LangShell,
		"hosts":         LangINI,
		"readme.md":     LangMarkdown,
		"payload.json":  LangJSON,
		"page.html":     LangHTML,
	}
	for path, want := range extCases {
		if got := DetectLanguage(path, ""); got != want {
			t.Fatalf("DetectLanguage(%q) = %s, want %s", path, got, want)
		}
	}

	contentCases := []struct {
		name    string
		content string
		want    Language
	}{
		{"shebang-python", "#!/usr/bin/env python3\nprint('hi')\n", LangPython},
		{"python-code", "from pathlib import Path\n\ndef run(x):\n    return x + 1\n", LangPython},
		{"go-code", "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(1)\n}\n", LangGo},
		{"json-obj", "{\"ok\": true, \"items\": [1, 2, 3]}", LangJSON},
		{"xml-doc", "<?xml version=\"1.0\"?>\n<root><item id=\"1\">hi</item></root>", LangXML},
		{"xml-no-decl", "<configuration>\n  <appSettings/>\n</configuration>", LangXML},
		{"html-doc", "<!DOCTYPE html><html><body><div>hello</div></body></html>", LangHTML},
		{"sql-doc", "-- comment\nSELECT id, name FROM users WHERE active = 1;", LangSQL},
		{"js-doc", "import fs from 'fs';\nexport const run = () => console.log(1);\n", LangJS},
		{"yaml-doc", "server:\n  host: 127.0.0.1\n  port: 8080\n  debug: true\n", LangYAML},
		{"ini-doc", "[database]\nhost = 127.0.0.1\nport = 5432\n", LangINI},
		{"shell-doc", "#!/bin/bash\nset -euo pipefail\necho $HOME\n", LangShell},
		{"markdown-doc", "# Title\n\nSee [docs](https://example.com)\n\n```go\nfunc main(){}\n```\n", LangMarkdown},
		{"plain-text", "Just some random Chinese notes 随手记一点内容。", LangText},
	}

	dir := t.TempDir()
	svc := NewServiceWithPath(filepath.Join(dir, "notepad.json"))
	defer svc.Close()

	for _, tc := range contentCases {
		t.Run(tc.name, func(t *testing.T) {
			// Save WITHOUT any file extension!
			p := filepath.Join(dir, tc.name)
			if err := os.WriteFile(p, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			tab, err := svc.OpenFile(p)
			if err != nil {
				t.Fatalf("OpenFile(%q) failed: %v", p, err)
			}
			if tab.Language != tc.want {
				t.Fatalf("extensionless file %q detected as %s, want %s", tc.name, tab.Language, tc.want)
			}
		})
	}
}

func TestXMLFormatAndMinify(t *testing.T) {
	raw := `<root><user id="1"><name>Fancun</name></user></root>`
	pretty, err := FormatXML(raw)
	if err != nil {
		t.Fatalf("FormatXML failed: %v", err)
	}
	if !strings.Contains(pretty, "\n  <user id=\"1\">") {
		t.Fatalf("unexpected formatted XML:\n%s", pretty)
	}
	mini, err := MinifyXML(pretty)
	if err != nil {
		t.Fatalf("MinifyXML failed: %v", err)
	}
	if strings.Contains(mini, "\n") || mini != raw {
		t.Fatalf("unexpected minified XML: %q", mini)
	}
}
