package notepadui

import (
	"fmt"
	"strings"

	"fancun/internal/mygoui"
	"fancun/internal/notepad"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

type jsonTreeState struct {
	src       string
	root      *notepad.JSONNode
	parseErr  string
	collapsed map[string]bool
}

func (s *jsonTreeState) ensureParsed(src string) {
	if s.src == src && (s.root != nil || s.parseErr != "") {
		return
	}
	s.src = src
	if s.collapsed == nil {
		s.collapsed = make(map[string]bool)
	}
	root, err := notepad.ParseJSONTree(src)
	if err != nil {
		s.root = nil
		s.parseErr = err.Error()
		return
	}
	s.root = root
	s.parseErr = ""
}

func (s *jsonTreeState) expandAll() {
	clear(s.collapsed)
}

func (s *jsonTreeState) collapseAll() {
	if s.collapsed == nil {
		s.collapsed = make(map[string]bool)
	}
	clear(s.collapsed)
	if s.root == nil {
		return
	}
	var walk func(n *notepad.JSONNode, depth int)
	walk = func(n *notepad.JSONNode, depth int) {
		if n.IsContainer() && depth > 0 {
			s.collapsed[n.Path] = true
		}
		for _, child := range n.Children {
			walk(child, depth+1)
		}
	}
	walk(s.root, 0)
}

func (c *controller) renderJSONTree(ctx *ui.Context, pal *notepadPalette) {
	c.jsonTree.ensureParsed(c.activeContent)

	ui.Column(ctx).Grow(1).MinHeight(0).AlignSelf(ui.Stretch).Background(pal.editorBg).Children(func() {
		// Mini header bar for tree folding controls
		ui.Row(ctx).Padding(6, 12).Gap(8).AlignItems(ui.Center).Background(pal.chromeBg).Shrink(0).Children(func() {
			ui.Text(ctx, "JSON 折叠视图").FontSize(12).FontWeight(600).TextColor(pal.textMuted)
			ui.Box(ctx).Grow(1)
			if toolBtn(ctx, pal, lucide.Maximize2(), "全部展开", false).Clicked() {
				c.jsonTree.expandAll()
			}
			if toolBtn(ctx, pal, lucide.Minimize2(), "全部收起", false).Clicked() {
				c.jsonTree.collapseAll()
			}
		})
		notepadDividerH(ctx, pal)

		if c.jsonTree.parseErr != "" {
			ui.Column(ctx).Grow(1).Padding(24).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Text(ctx, "当前内容不是有效的 JSON").FontSize(14).FontWeight(600).TextColor(pal.dirtyDot)
				ui.Text(ctx, c.jsonTree.parseErr).FontSize(12).TextColor(pal.textMuted)
				if action.Button(ctx, "返回编辑", action.ButtonProps{
					Size:    theme.Small,
					Variant: action.Default,
				}).Clicked() {
					c.setActiveViewMode(notepad.ViewEdit)
				}
			})
			return
		}

		ui.Scroll(ctx).Grow(1).MinHeight(0).AlignSelf(ui.Stretch).Padding(10, 14).Children(func() {
			ui.Column(ctx).Gap(2).AlignSelf(ui.Stretch).Children(func() {
				c.renderJSONNode(ctx, pal, c.jsonTree.root, 0, true)
			})
		})
	})
}

func (c *controller) renderJSONNode(ctx *ui.Context, pal *notepadPalette, node *notepad.JSONNode, depth int, isLast bool) {
	if node == nil {
		return
	}
	indent := float32(depth * 18)
	comma := ","
	if isLast {
		comma = ""
	}

	fontSize := c.currentFontSize()
	if !node.IsContainer() {
		row := ui.Row(ctx).
			Padding(2, 6, 2, indent+22).
			Gap(4).
			AlignItems(ui.Center).
			Radius(4).
			AlignSelf(ui.Stretch).
			Cursor(ui.CursorPointer)
		if row.Hovered() {
			row.Background(pal.hoverBg)
		}
		row.Children(func() {
			if node.Key != "" {
				ui.Text(ctx, fmt.Sprintf("%q:", node.Key)).Font(mygoui.MonoFont).FontSize(fontSize).FontWeight(500).TextColor(pal.synTag).SingleLine()
			}
			valCol, weight := jsonValueStyle(pal, node.Kind)
			ui.Text(ctx, node.RawValue+comma).Font(mygoui.MonoFont).FontSize(fontSize).FontWeight(weight).TextColor(valCol)
		})
		if row.Clicked() {
			c.copyNodeValue(node)
		}
		return
	}

	openDelim, closeDelim := "{", "}"
	if node.Kind == notepad.JSONArray {
		openDelim, closeDelim = "[", "]"
	}
	isEmpty := len(node.Children) == 0
	collapsed := c.jsonTree.collapsed[node.Path]

	header := ui.Row(ctx).
		Padding(2, 6, 2, indent+4).
		Gap(4).
		AlignItems(ui.Center).
		Radius(4).
		AlignSelf(ui.Stretch).
		Cursor(ui.CursorPointer)
	if header.Hovered() {
		header.Background(pal.hoverBg)
	}
	header.Children(func() {
		if !isEmpty {
			chev := lucide.ChevronDown()
			if collapsed {
				chev = lucide.ChevronRight()
			}
			ui.Icon(ctx, chev).Size(14, 14).TextColor(pal.textMuted)
		} else {
			ui.Box(ctx).Width(14).Height(14)
		}
		if node.Key != "" {
			ui.Text(ctx, fmt.Sprintf("%q:", node.Key)).Font(mygoui.MonoFont).FontSize(fontSize).FontWeight(500).TextColor(pal.synTag).SingleLine()
		}
		if isEmpty {
			ui.Text(ctx, openDelim+closeDelim+comma).Font(mygoui.MonoFont).FontSize(fontSize).TextColor(pal.synPunct).SingleLine()
		} else if collapsed {
			ui.Text(ctx, node.CollapsedSummary()+comma).Font(mygoui.MonoFont).FontSize(fontSize).TextColor(pal.textMuted).SingleLine()
		} else {
			ui.Text(ctx, openDelim).Font(mygoui.MonoFont).FontSize(fontSize).TextColor(pal.synPunct).SingleLine()
			ui.Text(ctx, fmt.Sprintf("// %d 项", len(node.Children))).Font(mygoui.MonoFont).FontSize(max(11, fontSize-2)).TextColor(pal.synComment).SingleLine()
		}
	})
	if header.Clicked() && !isEmpty {
		c.jsonTree.collapsed[node.Path] = !collapsed
	}

	if !isEmpty && !collapsed {
		for idx, child := range node.Children {
			c.renderJSONNode(ctx, pal, child, depth+1, idx == len(node.Children)-1)
		}
		ui.Row(ctx).Padding(1, 6, 1, indent+22).AlignSelf(ui.Stretch).Children(func() {
			ui.Text(ctx, closeDelim+comma).Font(mygoui.MonoFont).FontSize(fontSize).TextColor(pal.synPunct).SingleLine()
		})
	}
}

func jsonValueStyle(pal *notepadPalette, kind notepad.JSONKind) (ui.Color, int) {
	switch kind {
	case notepad.JSONString:
		return pal.synString, 0
	case notepad.JSONNumber:
		return pal.synNumber, 0
	case notepad.JSONBool, notepad.JSONNull:
		return pal.synConst, 600
	default:
		return pal.text, 0
	}
}

func (c *controller) copyNodeValue(node *notepad.JSONNode) {
	if node == nil || c.deps.CopyText == nil {
		return
	}
	text := node.RawValue
	if node.Kind == notepad.JSONString && strings.HasPrefix(text, `"`) && strings.HasSuffix(text, `"`) && len(text) >= 2 {
		text = strings.TrimSuffix(strings.TrimPrefix(text, `"`), `"`)
	}
	if c.deps.CopyText(text) {
		c.toasts.Success(c.currentWindow(), "已复制字段值")
	}
}
