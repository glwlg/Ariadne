package mygoui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

func TestJSONSpansDistinguishesKeysStringsNumbersBooleansAndNull(t *testing.T) {
	tk := theme.Default().Tokens(false)
	src := `{"id": 9007199254740993123456789, "name": "fancun", "ok": true, "err": null}`
	spans := JSONSpans(tk, src)

	var seenKey, seenStr, seenNum, seenBool, seenNull bool
	var rebuilt strings.Builder
	for _, sp := range spans {
		rebuilt.WriteString(sp.Text)
		switch {
		case sp.Text == `"id"` && sp.Color == tk.Geekblue:
			seenKey = true
		case sp.Text == `"fancun"` && sp.Color == tk.Success:
			seenStr = true
		case sp.Text == "9007199254740993123456789" && sp.Color == tk.Orange:
			seenNum = true
		case sp.Text == "true" && sp.Color == tk.Purple && sp.Weight == 600:
			seenBool = true
		case sp.Text == "null" && sp.Color == tk.Purple && sp.Weight == 600:
			seenNull = true
		}
	}
	if rebuilt.String() != src {
		t.Fatalf("spans lost characters: got %q want %q", rebuilt.String(), src)
	}
	if !seenKey || !seenStr || !seenNum || !seenBool || !seenNull {
		t.Fatalf("missing semantic JSON token colors: key=%v str=%v num=%v bool=%v null=%v", seenKey, seenStr, seenNum, seenBool, seenNull)
	}
}

func TestJSONBlockHeadlessRenderAndLosslessFormat(t *testing.T) {
	pretty, ok := FormatJSONLossless(`{"big":123122312312312312312312312312312312312312,"ok":true}`)
	if !ok || !strings.Contains(pretty, "123122312312312312312312312312312312312312") {
		t.Fatalf("expected lossless big int formatting, got ok=%v pretty=%q", ok, pretty)
	}

	tt := ui.NewTester(func(c *ui.Context) {
		Apply(c)
		ui.Column(c).Fill().Padding(12).Children(func() {
			JSONBlock(c, pretty, 12.5)
		})
	}, 480, 260)
	tt.Frame()
	if !tt.HasText("123122312312312312312312312312312312312312") || !tt.HasText("true") {
		t.Fatalf("expected JSONBlock to render formatted content, got %q", tt.Texts())
	}
}
