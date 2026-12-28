package mygolauncher

import (
	"testing"

	"fancun/internal/contracts"
)

func TestResultIconVisualMatchesExtensionsAndCommonApps(t *testing.T) {
	fileCases := []struct {
		name  string
		title string
		icon  string
		ext   string
	}{
		{name: "folder", title: "workspace", icon: "folder"},
		{name: "go", title: "main.go", icon: "file", ext: "go"},
		{name: "rust", title: "lib.rs", icon: "file", ext: "rs"},
		{name: "pdf", title: "report.pdf", icon: "file", ext: "pdf"},
		{name: "xlsx", title: "budget.xlsx", icon: "file", ext: "xlsx"},
		{name: "json", title: "config.json", icon: "file", ext: "json"},
		{name: "zip", title: "archive.zip", icon: "file", ext: "zip"},
		{name: "png", title: "shot.png", icon: "file", ext: "png"},
		{name: "mp4", title: "demo.mp4", icon: "file", ext: "mp4"},
	}

	for _, tc := range fileCases {
		r := contracts.SearchResult{
			Type:  contracts.ResultFile,
			Title: tc.title,
			Icon:  tc.icon,
			Payload: map[string]interface{}{
				"extension":   tc.ext,
				"isDirectory": tc.icon == "folder",
			},
		}
		vis := resultIconVisual(r, nil)
		if vis.glyph == nil {
			t.Fatalf("%s: expected non-nil SVG glyph", tc.name)
		}
	}

	folderVis := resultIconVisual(contracts.SearchResult{Type: contracts.ResultFile, Title: "api", Icon: "folder"}, nil)
	pdfVis := resultIconVisual(contracts.SearchResult{Type: contracts.ResultFile, Title: "a.pdf", Icon: "file"}, nil)
	if folderVis.color == pdfVis.color {
		t.Fatalf("folder and pdf should have distinct built-in colors")
	}

	wechatVis := resultIconVisual(contracts.SearchResult{Type: contracts.ResultApp, Title: "微信"}, nil)
	chromeVis := resultIconVisual(contracts.SearchResult{Type: contracts.ResultApp, Title: "Google Chrome"}, nil)
	if wechatVis.glyph == nil || chromeVis.glyph == nil || wechatVis.color == chromeVis.color {
		t.Fatalf("common apps should resolve to distinct built-in brand icons/colors")
	}
}
