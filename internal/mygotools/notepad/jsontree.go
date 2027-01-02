package notepadui

import (
	"fmt"
	"strconv"
	"strings"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	"fancun/internal/notepad"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type parsedJSONView struct {
	root     *notepad.JSONNode
	parseErr string
	byPath   map[string]*notepad.JSONNode
}

func parseJSONForTree(src string) parsedJSONView {
	root, err := notepad.ParseJSONTree(src)
	if err != nil {
		return parsedJSONView{parseErr: err.Error()}
	}
	byPath := make(map[string]*notepad.JSONNode, 64)
	var assign func(n *notepad.JSONNode)
	assign = func(n *notepad.JSONNode) {
		if n == nil {
			return
		}
		// Ensure unique ui.Tree keys even on non-standard JSON with duplicate object keys.
		if _, dup := byPath[n.Path]; dup {
			suffix := 2
			for {
				cand := fmt.Sprintf("%s#%d", n.Path, suffix)
				if _, exists := byPath[cand]; !exists {
					n.Path = cand
					break
				}
				suffix++
			}
		}
		byPath[n.Path] = n
		for _, ch := range n.Children {
			assign(ch)
		}
	}
	assign(root)
	return parsedJSONView{root: root, byPath: byPath}
}

func filterJSONNode(n *notepad.JSONNode, lowerQuery string) *notepad.JSONNode {
	if n == nil {
		return nil
	}
	if lowerQuery == "" {
		return n
	}
	selfMatch := strings.Contains(strings.ToLower(n.Key), lowerQuery) ||
		strings.Contains(strings.ToLower(n.Path), lowerQuery) ||
		strings.Contains(strings.ToLower(n.RawValue), lowerQuery)

	if !n.IsContainer() {
		if selfMatch {
			return n
		}
		return nil
	}
	if selfMatch {
		return n
	}
	var matchedKids []*notepad.JSONNode
	for _, ch := range n.Children {
		if kept := filterJSONNode(ch, lowerQuery); kept != nil {
			matchedKids = append(matchedKids, kept)
		}
	}
	if len(matchedKids) == 0 {
		return nil
	}
	clone := *n
	clone.Children = matchedKids
	return &clone
}

func (c *controller) expandAllJSONNodes() {
	parsed := parseJSONForTree(c.activeContentSig.Peek())
	if parsed.root == nil {
		return
	}
	var keys []string
	var walk func(n *notepad.JSONNode)
	walk = func(n *notepad.JSONNode) {
		if n == nil {
			return
		}
		if n.IsContainer() && len(n.Children) > 0 {
			keys = append(keys, n.Path)
			for _, ch := range n.Children {
				walk(ch)
			}
		}
	}
	walk(parsed.root)
	c.jsonExpanded.Replace(keys...)
}

func (c *controller) collapseAllJSONNodes() {
	// Keep only root "$" expanded so top-level entries remain immediately visible with collapsed summaries.
	c.jsonExpanded.Replace("$")
}

func (c *controller) ensureJSONTreeRootExpanded() {
	if !c.jsonExpanded.PeekHas("$") {
		c.jsonExpanded.Add("$")
	}
}

func (c *controller) renderJSONTreePane() {
	parsedMemo := ui.NewMemoFunc(func() parsedJSONView {
		return parseJSONForTree(c.activeContentSig.Get())
	}, nil)

	rootsMemo := ui.NewMemoFunc(func() []*notepad.JSONNode {
		p := parsedMemo.Get()
		if p.root == nil {
			return nil
		}
		q := strings.ToLower(strings.TrimSpace(c.jsonFilterSig.Get()))
		filtered := filterJSONNode(p.root, q)
		if filtered == nil {
			return nil
		}
		return []*notepad.JSONNode{filtered}
	}, nil)

	// Automatically expand root when JSON parses or filter narrows results.
	ui.Watch(func() string {
		return strings.TrimSpace(c.jsonFilterSig.Get())
	}, func(q, _ string) {
		if q == "" {
			c.ensureJSONTreeRootExpanded()
			return
		}
		p := parsedMemo.Peek()
		if p.root == nil {
			return
		}
		filtered := filterJSONNode(p.root, strings.ToLower(q))
		if filtered == nil {
			return
		}
		var keys []string
		var walk func(n *notepad.JSONNode)
		walk = func(n *notepad.JSONNode) {
			if n != nil && n.IsContainer() && len(n.Children) > 0 {
				keys = append(keys, n.Path)
				for _, ch := range n.Children {
					walk(ch)
				}
			}
		}
		walk(filtered)
		c.jsonExpanded.Replace(keys...)
	})

	ui.Column().Style(
		s.Grow(1),
		s.MinHeight(0),
		s.MinWidth(0),
		s.AlignSelf(s.Stretch),
		s.Background(npEditorBg),
	).Children(func() {
		// Header bar with search/filter, expand/collapse, copy path/value, jump to source
		ui.Row().Style(
			s.Padding(6, 12),
			s.Gap(8),
			s.Align(s.Center),
			s.Background(npChromeBg),
			s.NoShrink(true),
		).Children(func() {
			ui.Text("JSON 折叠视图").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(npTextMuted), s.NoWrap(true))

			ui.TextInput(c.jsonFilterSig).
				Placeholder("筛选键名 / 路径 / 值…").
				Style(s.Width(210), s.Height(26), s.FontSize(12))

			ui.Box().Style(s.Grow(1))

			npToolBtn(lucide.Maximize2(), "全部展开", false, c.expandAllJSONNodes)
			npToolBtn(lucide.Minimize2(), "全部收起", false, c.collapseAllJSONNodes)
			npDividerV()
			npToolBtn(lucide.Copy(), "复制路径", false, func() {
				if node := c.selectedJSONNode(parsedMemo.Peek()); node != nil {
					c.copyNodePath(node)
				}
			})
			npToolBtn(lucide.Copy(), "复制值", false, func() {
				if node := c.selectedJSONNode(parsedMemo.Peek()); node != nil {
					c.copyNodeValue(node)
				}
			})
			npToolBtn(lucide.Code(), "定位源码", false, func() {
				if node := c.selectedJSONNode(parsedMemo.Peek()); node != nil {
					c.jumpEditorToJSONNode(node)
				}
			})
		})
		npDividerH()

		ui.Show(func() bool {
			return parsedMemo.Get().parseErr != ""
		}, func() {
			ui.Column().Style(
				s.Grow(1),
				s.Padding(24),
				s.Gap(10),
				s.Align(s.Center),
				s.Justify(s.Center),
			).Children(func() {
				ui.Text("当前内容不是有效的 JSON").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(npDirtyDot))
				ui.Text(func() string { return parsedMemo.Get().parseErr }).Style(s.FontSize(12), s.TextColor(npTextMuted))
				mygoui.Button("返回编辑", mygoui.ButtonProps{
					Size:    mygoui.SizeSmall,
					Variant: mygoui.BtnDefault,
					OnClick: func() { c.setActiveViewMode(notepad.ViewEdit) },
				})
			})
		}, func() {
			ui.Show(func() bool {
				return len(rootsMemo.Get()) == 0
			}, func() {
				ui.Column().Style(
					s.Grow(1),
					s.Padding(24),
					s.Gap(8),
					s.Align(s.Center),
					s.Justify(s.Center),
				).Children(func() {
					ui.Text("没有匹配的 JSON 字段").Style(s.FontSize(13), s.TextColor(npTextMuted))
				})
			}, func() {
				rowHeight := max(float32(24), c.fontSizeSig.Peek()*1.75)
				ui.Tree(
					rootsMemo,
					func(n *notepad.JSONNode) string { return n.Path },
					func(n *notepad.JSONNode) []*notepad.JSONNode {
						if !n.IsContainer() || len(n.Children) == 0 {
							return nil
						}
						return n.Children
					},
					func(node *notepad.JSONNode, r ui.TreeRow) {
						c.renderJSONTreeRow(node, r)
					},
				).
					Expanded(c.jsonExpanded).
					Select(c.jsonSelected).
					RowHeight(rowHeight).
					Indent(18).
					OnActivate(func(node *notepad.JSONNode) {
						if node == nil {
							return
						}
						if node.IsContainer() && len(node.Children) > 0 {
							c.jsonExpanded.Toggle(node.Path)
							return
						}
						c.jumpEditorToJSONNode(node)
					}).
					Style(
						s.Grow(1),
						s.MinHeight(0),
						s.MinWidth(0),
						s.Width(s.Fill),
						s.Height(s.Fill),
						s.Padding(6, 10),
					)
			})
		})
	})
}

func (c *controller) renderJSONTreeRow(node *notepad.JSONNode, r ui.TreeRow) {
	if node == nil {
		return
	}
	r.Element().ContextMenu(func(m *ui.Menu) {
		m.Item("定位到源码").OnClick(func() { c.jumpEditorToJSONNode(node) })
		m.Item("复制 JSONPath").OnClick(func() { c.copyNodePath(node) })
		m.Item("复制字段值").OnClick(func() { c.copyNodeValue(node) })
		if node.IsContainer() && len(node.Children) > 0 {
			m.Separator()
			m.Item("全部展开").OnClick(c.expandAllJSONNodes)
			m.Item("全部收起").OnClick(c.collapseAllJSONNodes)
		}
	})

	fontSize := func() float32 { return c.fontSizeSig.Get() }
	ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
		if node.Key != "" {
			ui.Text(fmt.Sprintf("%q:", node.Key)).Style(
				s.Font(mygoui.MonoFont),
				s.FontSize(fontSize),
				s.FontWeight(s.Medium),
				s.TextColor(npSynTag),
				s.NoWrap(true),
				s.NoShrink(true),
			)
		} else if node.Path == "$" {
			ui.Text("$").Style(
				s.Font(mygoui.MonoFont),
				s.FontSize(fontSize),
				s.FontWeight(s.Semibold),
				s.TextColor(npTextMuted),
				s.NoWrap(true),
				s.NoShrink(true),
			)
		}

		if node.IsContainer() {
			summary := node.CollapsedSummary()
			if len(node.Children) == 0 {
				ui.Text(summary).Style(
					s.Font(mygoui.MonoFont),
					s.FontSize(fontSize),
					s.TextColor(npTextMuted),
					s.NoWrap(true),
				)
			} else {
				openSym := "{"
				if node.Kind == notepad.JSONArray {
					openSym = "["
				}
				ui.Show(func() bool { return r.Expanded() }, func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(openSym).Style(s.Font(mygoui.MonoFont), s.FontSize(fontSize), s.TextColor(npTextMuted), s.NoWrap(true))
						ui.Text(fmt.Sprintf("// %d 项", len(node.Children))).Style(
							s.Font(mygoui.MonoFont),
							s.FontSize(func() float32 { return max(11, c.fontSizeSig.Get()-2) }),
							s.TextColor(npSynComment),
							s.NoWrap(true),
						)
					})
				}, func() {
					ui.Text(summary).Style(
						s.Font(mygoui.MonoFont),
						s.FontSize(fontSize),
						s.TextColor(npTextMuted),
						s.NoWrap(true),
					)
				})
			}
		} else {
			valCol, weight := jsonValueStyleColor(node.Kind)
			ui.Text(node.RawValue).Style(
				s.Font(mygoui.MonoFont),
				s.FontSize(fontSize),
				s.FontWeight(weight),
				s.TextColor(valCol),
				s.NoWrap(true),
				s.Ellipsis("…"),
				s.Grow(1),
				s.MinWidth(0),
			)
		}
	})
}

func jsonValueStyleColor(kind notepad.JSONKind) (s.Color, s.Weight) {
	switch kind {
	case notepad.JSONString:
		return npSynString, s.Regular
	case notepad.JSONNumber:
		return npSynNumber, s.Regular
	case notepad.JSONBool, notepad.JSONNull:
		return npSynConst, s.Semibold
	default:
		return npText, s.Regular
	}
}

func (c *controller) selectedJSONNode(p parsedJSONView) *notepad.JSONNode {
	if p.root == nil {
		return nil
	}
	sel := c.jsonSelected.Peek()
	if sel != "" {
		if n, ok := p.byPath[sel]; ok {
			return n
		}
	}
	return p.root
}

func (c *controller) copyNodePath(node *notepad.JSONNode) {
	if node == nil || c.deps.CopyText == nil {
		return
	}
	if c.deps.CopyText(node.Path) {
		c.toasts.Success(c.currentWindow(), "已复制路径 "+node.Path)
	}
}

func (c *controller) copyNodeValue(node *notepad.JSONNode) {
	if node == nil || c.deps.CopyText == nil {
		return
	}
	text := node.RawValue
	if node.IsContainer() {
		text = node.CollapsedSummary()
	} else if node.Kind == notepad.JSONString {
		if unq, err := strconv.Unquote(text); err == nil {
			text = unq
		}
	}
	if c.deps.CopyText(text) {
		c.toasts.Success(c.currentWindow(), "已复制字段值")
	}
}

// jumpEditorToJSONNode switches to editor mode and moves the editor caret to the matching key/value in source.
func (c *controller) jumpEditorToJSONNode(node *notepad.JSONNode) {
	if node == nil {
		return
	}
	tab, ok := c.activeTabCopy()
	if !ok || tab.Large {
		return
	}
	te := c.ensureTabEditor(tab)
	if te == nil || te.buf == nil {
		return
	}
	src := te.buf.String()
	offset := 0
	if node.Key != "" {
		quotedKey := strconv.Quote(node.Key)
		if idx := strings.Index(src, quotedKey+":"); idx >= 0 {
			offset = idx
		} else if idx := strings.Index(src, quotedKey+" :"); idx >= 0 {
			offset = idx
		} else if idx := strings.Index(src, quotedKey); idx >= 0 {
			offset = idx
		}
	} else if node.RawValue != "" {
		if idx := strings.Index(src, node.RawValue); idx >= 0 {
			offset = idx
		}
	}
	pos := te.buf.Pos(offset)
	c.setActiveViewMode(notepad.ViewEdit)
	te.state.GoTo(editor.Pos{Line: pos.Line, Col: pos.Col})
}
