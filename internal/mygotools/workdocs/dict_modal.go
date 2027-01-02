package workdocsui

import (
	"fmt"
	"strings"

	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (c *controller) openAddDictModal(prefill string, cat wd.RedactionCategory) {
	if cat == "" {
		cat = wd.CatOrg
	}
	c.overflowOpen.Set(false)
	c.entitiesPopoverOpen.Set(false)
	c.closeAllTopMenus()

	c.editingDictID.Set("")
	c.addDictPlain.Set(strings.TrimSpace(prefill))
	c.addDictAlias.Set("")
	c.addDictCat.Set(cat)
	c.addDictRehyd.Set(cat != wd.CatSecret)
	c.addDictGroupBase.Set("")
	c.addDictGroupAllLines.Set(false)
	c.addDictOpen.Set(true)
}

func (c *controller) openEditDictModal(e wd.RedactionEntry) {
	c.overflowOpen.Set(false)
	c.entitiesPopoverOpen.Set(false)
	c.closeAllTopMenus()

	alias := ""
	if wd.IsSemanticToken(e.Token) {
		if base, seq, ok := wd.ParseSemanticTokenParts(e.Token); ok && seq == 1 {
			alias = base
		} else {
			alias = wd.TokenInnerLabel(e.Token)
		}
	}
	cat := e.Category
	if cat == "" {
		cat = wd.CatTerm
	}

	c.editingDictID.Set(e.ID)
	c.addDictPlain.Set(e.Plaintext)
	c.addDictAlias.Set(alias)
	c.addDictCat.Set(cat)
	c.addDictRehyd.Set(e.Rehydratable && cat != wd.CatSecret)
	c.addDictGroupBase.Set("")
	c.addDictGroupAllLines.Set(false)
	c.addDictOpen.Set(true)
}

func (c *controller) closeDictModal() {
	if !c.addDictOpen.Peek() {
		return
	}
	c.addDictOpen.Set(false)
	c.editingDictID.Set("")
	c.addDictGroupBase.Set("")
	c.addDictGroupAllLines.Set(false)
}

func (c *controller) submitDictModal() {
	if c.deps.Service == nil {
		return
	}
	editID := c.editingDictID.Peek()
	plain := c.addDictPlain.Peek()
	alias := c.addDictAlias.Peek()
	cat := c.addDictCat.Peek()
	rehyd := c.addDictRehyd.Peek()
	groupBase := c.addDictGroupBase.Peek()
	groupAll := c.addDictGroupAllLines.Peek()

	if editID != "" {
		entry, err := c.deps.Service.UpdateRedactionEntryWithAlias(editID, plain, cat, alias, rehyd, true)
		if err != nil {
			c.showToast(err.Error())
			return
		}
		c.addDictPlain.Set("")
		c.addDictAlias.Set("")
		c.closeDictModal()
		c.showToast("已更新词条 " + entry.Token)
		return
	}

	// Single-item semantic alias entry path
	if strings.TrimSpace(alias) != "" && !strings.ContainsAny(plain, "\r\n|｜;；") {
		entry, err := c.deps.Service.AddRedactionEntryWithOptions(plain, cat, alias, "personal", rehyd)
		if err != nil {
			c.showToast(err.Error())
			return
		}
		c.addDictPlain.Set("")
		c.addDictAlias.Set("")
		c.closeDictModal()
		c.showToast("已添加语义脱敏词 → " + entry.Token)
		return
	}

	added, err := c.deps.Service.BatchAddRedactionLines(
		plain,
		cat,
		rehyd,
		groupAll,
		groupBase,
	)
	if err != nil {
		c.showToast(err.Error())
		return
	}
	groupMode := groupBase != "" || groupAll
	c.addDictPlain.Set("")
	c.closeDictModal()

	switch {
	case len(added) == 1 && groupMode:
		c.showToast("已加入词组 → " + added[0].Token)
	case len(added) == 1:
		c.showToast("已添加敏感词 → " + added[0].Token)
	case groupMode && len(added) > 1:
		c.showToast(fmt.Sprintf("已添加 %d 条同组敏感词 → %s", len(added), added[0].GroupKey))
	default:
		c.showToast(fmt.Sprintf("已批量添加 %d 条敏感词", len(added)))
	}
}

type dictGroupOption struct {
	base    string
	preview string
	matched bool
}

type dictBatchPreview struct {
	isEdit           bool
	parsedLines      []wd.RedactionBatchLine
	totalItems       int
	inlineGroupLines int
	sameCatGroups    []dictGroupOption
}

func (c *controller) renderDictEntryModal() {
	if c.deps.Service == nil {
		return
	}
	ui.Dialog(c.addDictOpen, func(panel ui.Element) {
		panel.Style(
			s.Width(580),
			s.MaxHeight(640),
			s.Padding(0),
			s.Gap(0),
			s.Radius(10),
			s.Background(pal.canvas),
			s.BorderWidth(1),
			s.BorderColor(pal.borderStrong),
			s.Shadow(s.BoxShadow{Y: 18, Blur: 48, Color: s.RGBA(28, 25, 23, 0.24)}),
			s.Overflow(s.Clip),
		)

		entriesMemo := ui.NewMemoFunc(func() []wd.RedactionEntry {
			_ = c.svcRev.Get()
			return c.deps.Service.RedactionEntries()
		}, nil)

		previewMemo := ui.NewMemoFunc(func() dictBatchPreview {
			isEdit := c.editingDictID.Get() != ""
			plain := c.addDictPlain.Get()
			cat := c.addDictCat.Get()
			out := dictBatchPreview{isEdit: isEdit}
			if isEdit {
				return out
			}
			out.parsedLines = wd.ParseRedactionBatchLines(plain, cat)
			for _, ln := range out.parsedLines {
				out.totalItems += len(ln.Aliases)
				if len(ln.Aliases) > 1 {
					out.inlineGroupLines++
				}
			}
			if cat != wd.CatSecret {
				qLow := ""
				if len(out.parsedLines) == 1 && len(out.parsedLines[0].Aliases) == 1 {
					if cand := strings.ToLower(strings.TrimSpace(out.parsedLines[0].Aliases[0])); len([]rune(cand)) >= 2 {
						qLow = cand
					}
				}
				seen := make(map[string]bool)
				var matchedOpts []dictGroupOption
				var restOpts []dictGroupOption
				for _, e := range entriesMemo.Get() {
					if e.Category != cat || e.GroupKey == "" || seen[e.GroupKey] {
						continue
					}
					seen[e.GroupKey] = true
					opt := dictGroupOption{base: e.GroupKey, preview: e.Plaintext}
					if qLow != "" {
						pLow := strings.ToLower(strings.TrimSpace(e.Plaintext))
						if len([]rune(pLow)) >= 2 && pLow != qLow && (strings.Contains(qLow, pLow) || strings.Contains(pLow, qLow)) {
							opt.matched = true
						}
					}
					if opt.matched {
						matchedOpts = append(matchedOpts, opt)
					} else {
						restOpts = append(restOpts, opt)
					}
				}
				out.sameCatGroups = append(matchedOpts, restOpts...)
			}
			return out
		}, nil)

		// 1. Header
		ui.Row().Style(
			s.Padding(14, 18, 12, 18), s.Gap(10), s.Align(s.Center),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true), s.AlignSelf(s.Stretch),
		).Children(func() {
			ui.Row().Style(
				s.Width(28), s.Height(28), s.Radius(7),
				s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			).Children(func() {
				ui.Icon(lucide.ShieldPlus()).Style(s.Width(14), s.Height(14), s.TextColor(pal.accentText))
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text(func() string {
					if c.editingDictID.Get() != "" {
						return "编辑敏感词"
					}
					return "新增敏感词"
				}).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
				ui.Text(func() string {
					if c.editingDictID.Get() != "" {
						return "修改明文、分类或还原策略，切换分类将自动同步代号前缀"
					}
					return "支持单条输入或批量粘贴，一行一个敏感词"
				}).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
			})
			ui.ButtonBase().Style(
				s.Width(26), s.Height(26), s.Radius(5),
				s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(pal.hover)),
			).OnClick(c.closeDictModal).Children(func() {
				ui.Icon(lucide.X()).Style(s.Width(14), s.Height(14), s.TextColor(pal.inkSecondary))
			})
		})

		// 2. Body
		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Padding(16, 18), s.Gap(14), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Show(func() bool { return c.editingDictID.Get() != "" }, func() {
					// Single-line edit input
					ui.Column().Style(s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Text("真实明文").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
						ui.TextInput(c.addDictPlain).
							Placeholder("输入需要保护的真实明文").
							OnSubmit(c.submitDictModal).
							Style(s.Width(s.Fill), s.Height(34), s.FontSize(13))
					})
				}, func() {
					// Multi-line batch input (one sensitive word per line)
					ui.Column().Style(s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
							ui.Text("敏感词列表（一行一个）").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1))
							ui.Show(func() bool { return previewMemo.Get().totalItems > 0 }, func() {
								ui.Row().Style(
									s.Height(20), s.Padding(0, 7), s.Radius(4),
									s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder),
									s.Align(s.Center), s.NoShrink(true),
								).Children(func() {
									ui.Text(func() string {
										pv := previewMemo.Get()
										gb := c.addDictGroupBase.Get()
										ga := c.addDictGroupAllLines.Get()
										switch {
										case gb != "":
											return fmt.Sprintf("将并入 %s · %d 条", gb, pv.totalItems)
										case ga && pv.totalItems >= 2:
											return fmt.Sprintf("归为同一词组 · %d 个别名", pv.totalItems)
										case pv.inlineGroupLines > 0:
											return fmt.Sprintf("共 %d 行 · %d 条（含 %d 组别名）", len(pv.parsedLines), pv.totalItems, pv.inlineGroupLines)
										case len(pv.parsedLines) > 1:
											return fmt.Sprintf("将批量添加 %d 条", pv.totalItems)
										default:
											return fmt.Sprintf("将添加 %d 条", pv.totalItems)
										}
									}).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.accentText), s.NoWrap(true))
								})
							})
						})

						ui.TextArea(c.addDictPlain).
							Lines(6, 10).
							Placeholder("每行输入一个敏感词，可直接批量粘贴，例如：\n示例科技有限公司\n星云数据中心\n北斗核心项目\n同一行用 | 分隔多个别名将自动归为同一词组").
							Style(s.Width(s.Fill), s.FontSize(13), s.LineHeight(1.5))

						ui.Text("自动忽略空行与重复词条；支持「词条,分类」逐行覆盖，同实体别名可用 | 分隔或勾选下方归为同组。").
							Style(s.FontSize(11), s.TextColor(pal.inkMuted))
					})
				})

				// Category selector
				ui.Column().Style(s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Text("敏感词分类").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
					ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						for _, cat := range []wd.RedactionCategory{wd.CatOrg, wd.CatPerson, wd.CatTerm, wd.CatHost, wd.CatIP, wd.CatSecret} {
							cat := cat
							chipPill(wd.CategoryDisplayName(cat), func() bool {
								return c.addDictCat.Get() == cat
							}, func() {
								prevSecret := c.addDictCat.Peek() == wd.CatSecret
								c.addDictCat.Set(cat)
								c.addDictGroupBase.Set("")
								if cat == wd.CatSecret {
									c.addDictRehyd.Set(false)
									c.addDictGroupAllLines.Set(false)
								} else if prevSecret {
									c.addDictRehyd.Set(true)
								}
							})
						}
					})
				})

				// Optional word-group controls (Add mode, non-secret)
				ui.Show(func() bool {
					pv := previewMemo.Get()
					return !pv.isEdit && c.addDictCat.Get() != wd.CatSecret && (len(pv.parsedLines) >= 2 || len(pv.sameCatGroups) > 0)
				}, func() {
					ui.Column().Style(
						s.Padding(10, 12), s.Gap(8), s.Radius(7),
						s.Background(pal.chrome), s.BorderWidth(1), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Show(func() bool {
							return len(previewMemo.Get().parsedLines) >= 2 && c.addDictGroupBase.Get() == ""
						}, func() {
							ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Cursor(s.CursorPointer), s.AlignSelf(s.Stretch)).
								OnClick(func() {
									c.addDictGroupAllLines.Set(!c.addDictGroupAllLines.Peek())
								}).Children(func() {
								ui.Row().Style(
									s.Width(15), s.Height(15), s.Radius(3), s.Align(s.Center), s.Justify(s.Center),
									s.BorderWidth(1), s.NoShrink(true),
									s.Dynamic(func() s.Attr {
										if c.addDictGroupAllLines.Get() {
											return s.Of(s.Background(pal.accent), s.BorderColor(pal.accent))
										}
										return s.Of(s.Background(pal.canvas), s.BorderColor(pal.borderStrong))
									}),
								).Children(func() {
									ui.Show(c.addDictGroupAllLines, func() {
										ui.Icon(lucide.Check()).Style(s.Width(10), s.Height(10), s.TextColor(pal.white))
									})
								})
								ui.Text(func() string {
									return fmt.Sprintf("将以上 %d 行归为同一敏感词组（共享主编号前缀，供 AI 识别为同一实体）", len(previewMemo.Get().parsedLines))
								}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.Grow(1), s.MinWidth(0))
							})
						})

						ui.Show(func() bool { return len(previewMemo.Get().sameCatGroups) > 0 }, func() {
							ui.Dynamic(func() {
								groups := previewMemo.Get().sameCatGroups
								if len(groups) > 6 {
									groups = groups[:6]
								}
								ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true), s.AlignSelf(s.Stretch)).Children(func() {
									ui.Text("归属已有词组：").Style(s.FontSize(11), s.TextColor(pal.inkSecondary))
									chipPill("新建独立编号", func() bool { return c.addDictGroupBase.Get() == "" }, func() {
										c.addDictGroupBase.Set("")
									})
									for _, g := range groups {
										g := g
										lbl := fmt.Sprintf("%s · %s", g.base, clipRunesUI(g.preview, 10))
										chipPill(lbl, func() bool { return c.addDictGroupBase.Get() == g.base }, func() {
											c.addDictGroupBase.Set(g.base)
											c.addDictGroupAllLines.Set(false)
										})
									}
								})
							})
						})
					})
				})

				// Semantic delimited alias input (e.g. "集团总部" -> "⟪集团总部_001⟫", optional)
				ui.Show(func() bool {
					pv := previewMemo.Get()
					return c.addDictCat.Get() != wd.CatSecret && (pv.isEdit || pv.totalItems <= 1)
				}, func() {
					ui.Column().Style(s.Gap(5), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Text("语义代号（选填，留空则自动编号 ⟪ORG_001⟫）").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
						ui.TextInput(c.addDictAlias).
							Placeholder("例如 集团总部（自动编号为 ⟪集团总部_001⟫，同组词条自动同步为 _002、_003）").
							OnSubmit(c.submitDictModal).
							Style(s.Width(s.Fill), s.Height(34), s.FontSize(12.5))
					})
				})

				// Rehydration policy row
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Show(func() bool { return c.addDictCat.Get() != wd.CatSecret }, func() {
						ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Cursor(s.CursorPointer)).
							OnClick(func() {
								c.addDictRehyd.Set(!c.addDictRehyd.Peek())
							}).Children(func() {
							wdToggle(c.addDictRehyd.Get, nil, nil)
							ui.Text("AI 整文件覆盖落盘时自动还原为明文").Style(s.FontSize(12), s.TextColor(pal.inkPrimary), s.NoWrap(true))
						})
					}, func() {
						ui.Row().Style(
							s.Height(24), s.Padding(0, 9), s.Gap(5), s.Radius(5),
							s.Background(pal.crimsonBg), s.BorderWidth(1), s.BorderColor(pal.crimsonBorder),
							s.Align(s.Center),
						).Children(func() {
							ui.Icon(lucide.Lock()).Style(s.Width(11), s.Height(11), s.TextColor(pal.crimson))
							ui.Text("高危密钥强制仅脱敏 · 严禁自动还原落盘").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.crimson), s.NoWrap(true))
						})
					})
				})
			})
		})

		// 3. Footer
		ui.Row().Style(
			s.Padding(11, 18), s.Gap(8), s.Align(s.Center),
			s.Background(pal.chrome), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border),
			s.NoShrink(true), s.AlignSelf(s.Stretch),
		).Children(func() {
			ui.Text("按 Esc 关闭").Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.Grow(1), s.NoWrap(true))
			wdButton("取消", false, c.closeDictModal, s.Height(28))
			wdButtonDyn(
				func() string {
					pv := previewMemo.Get()
					if pv.isEdit {
						return "保存修改"
					}
					gb := c.addDictGroupBase.Get()
					ga := c.addDictGroupAllLines.Get()
					switch {
					case pv.totalItems == 0:
						return "确认添加"
					case gb != "" && pv.totalItems == 1:
						return "并入词组"
					case (gb != "" || ga) && pv.totalItems > 1:
						return fmt.Sprintf("添加同组词条 (%d)", pv.totalItems)
					case pv.totalItems > 1:
						return fmt.Sprintf("批量添加 (%d 条)", pv.totalItems)
					default:
						return "添加敏感词"
					}
				},
				func() bool { return true },
				func() bool {
					pv := previewMemo.Get()
					if pv.isEdit {
						return strings.TrimSpace(c.addDictPlain.Get()) == ""
					}
					return pv.totalItems == 0
				},
				c.submitDictModal,
				s.Height(28),
			)
		})
	})
}
