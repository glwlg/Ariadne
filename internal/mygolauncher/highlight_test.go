package mygolauncher

import (
	"testing"
)

func TestHighlightTitleSpansLiteralMultiTokenAndPinyin(t *testing.T) {
	// Multi-token Chinese literal highlight
	spans := highlightTitleSpans("数据治理架构.xmind", "数据 架构", nil)
	if len(spans) != 4 {
		t.Fatalf("expected 4 spans (数据|治理|架构|.xmind), got %#v", spans)
	}
	if spans[0].Text != "数据" || spans[0].Weight != 700 ||
		spans[1].Text != "治理" || spans[1].Weight != 600 ||
		spans[2].Text != "架构" || spans[2].Weight != 700 ||
		spans[3].Text != ".xmind" || spans[3].Weight != 600 {
		t.Fatalf("unexpected multi-token spans: %#v", spans)
	}

	// Pinyin initial highlight ("sjzl" -> highlights "数据治理")
	pySpans := highlightTitleSpans("数据治理架构.xmind", "sjzl", nil)
	if len(pySpans) != 2 || pySpans[0].Text != "数据治理" || pySpans[0].Weight != 700 || pySpans[1].Text != "架构.xmind" {
		t.Fatalf("expected pinyin highlight on 数据治理, got %#v", pySpans)
	}

	// No match returns nil
	if got := highlightTitleSpans("README.md", "zzzz", nil); got != nil {
		t.Fatalf("expected nil when nothing matches, got %#v", got)
	}
}
