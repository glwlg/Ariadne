package mygolauncher

import (
	"testing"

	"fancun/internal/mygoui"
)

func TestHighlightTitleSpansLiteralMultiTokenAndPinyin(t *testing.T) {
	// Multi-token Chinese literal highlight
	spans := highlightTitleSpans("数据治理架构.xmind", "数据 架构", nil)
	if len(spans) != 4 {
		t.Fatalf("expected 4 spans (数据|治理|架构|.xmind), got %#v", spans)
	}
	if spans[0].Text != "数据" ||
		spans[1].Text != "治理" ||
		spans[2].Text != "架构" ||
		spans[3].Text != ".xmind" {
		t.Fatalf("unexpected multi-token spans: %#v", spans)
	}
	if spans[0].Style == spans[1].Style || spans[0].Style != spans[2].Style || spans[1].Style != spans[3].Style {
		t.Fatalf("expected hit spans and normal spans to carry distinct styles: %#v", spans)
	}

	// Pinyin initial highlight ("sjzl" -> highlights "数据治理")
	pySpans := highlightTitleSpans("数据治理架构.xmind", "sjzl", nil)
	if len(pySpans) != 2 || pySpans[0].Text != "数据治理" || pySpans[1].Text != "架构.xmind" || pySpans[0].Style == pySpans[1].Style {
		t.Fatalf("expected pinyin highlight on 数据治理, got %#v", pySpans)
	}

	// Cache returns identical slice on repeated calls and separates dark/light token styles.
	lightTk := mygoui.PresetTokens(mygoui.PresetDefault, false)
	darkTk := mygoui.PresetTokens(mygoui.PresetDefault, true)
	cached1 := highlightTitleSpans("数据治理架构.xmind", "数据", lightTk)
	cached2 := highlightTitleSpans("数据治理架构.xmind", "数据", lightTk)
	darkSpans := highlightTitleSpans("数据治理架构.xmind", "数据", darkTk)
	if len(cached1) != 2 || len(cached2) != 2 || len(darkSpans) != 2 {
		t.Fatalf("expected 2 spans for cached/dark lookups")
	}
	if cached1[0].Style != cached2[0].Style {
		t.Fatalf("expected cache hit to preserve span style")
	}
	if cached1[0].Style == darkSpans[0].Style {
		t.Fatalf("expected dark theme token spans to differ from light theme token spans")
	}

	// No match returns nil
	if got := highlightTitleSpans("README.md", "zzzz", nil); got != nil {
		t.Fatalf("expected nil when nothing matches, got %#v", got)
	}
}
