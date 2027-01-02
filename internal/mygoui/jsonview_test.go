package mygoui

import (
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestJSONSpansDistinguishesKeysStringsNumbersBooleansAndNull(t *testing.T) {
	tk := PresetTokens(PresetDefault, false)
	src := `{"id": 9007199254740993123456789, "name": "fancun", "ok": true, "err": null}`
	spans := JSONSpans(tk, src)

	var seenKey, seenStr, seenNum, seenBool, seenNull bool
	var rebuilt strings.Builder
	for _, sp := range spans {
		rebuilt.WriteString(sp.Text)
		switch sp.Text {
		case `"id"`:
			seenKey = sp.Style != (s.Attr{})
		case `"fancun"`:
			seenStr = sp.Style != (s.Attr{})
		case "9007199254740993123456789":
			seenNum = sp.Style != (s.Attr{})
		case "true":
			seenBool = sp.Style != (s.Attr{})
		case "null":
			seenNull = sp.Style != (s.Attr{})
		}
	}
	if rebuilt.String() != src {
		t.Fatalf("spans lost characters: got %q want %q", rebuilt.String(), src)
	}
	if !seenKey || !seenStr || !seenNum || !seenBool || !seenNull {
		t.Fatalf("missing semantic JSON tokens: key=%v str=%v num=%v bool=%v null=%v", seenKey, seenStr, seenNum, seenBool, seenNull)
	}
}

func TestJSONBlockHeadlessRenderAndLosslessFormat(t *testing.T) {
	ui.TakeTurn(t)

	pretty, ok := FormatJSONLossless(`{"big":123122312312312312312312312312312312312312,"ok":true}`)
	if !ok || !strings.Contains(pretty, "123122312312312312312312312312312312312312") {
		t.Fatalf("expected lossless big int formatting, got ok=%v pretty=%q", ok, pretty)
	}

	tt := ui.NewTester(func() {
		Apply()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			JSONBlock(func() string { return pretty }, 12.5)
		})
	}, 480, 260)
	t.Cleanup(tt.Close)

	tt.Frame()
	if !tt.HasText("123122312312312312312312312312312312312312") || !tt.HasText("true") {
		t.Fatalf("expected JSONBlock to render formatted content, got %q", tt.Texts())
	}
}
