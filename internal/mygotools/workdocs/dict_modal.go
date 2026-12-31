package workdocsui

import (
	"fmt"
	"strings"

	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

func (c *controller) openAddDictModal(prefill string, cat wd.RedactionCategory) {
	if cat == "" {
		cat = wd.CatOrg
	}
	c.overflowOpen = false
	c.entitiesPopoverOpen = false
	c.closeAllTopMenus()

	c.editingDictID = ""
	c.addDictPlain = strings.TrimSpace(prefill)
	c.addDictAlias = ""
	c.addDictCat = cat
	c.addDictRehyd = cat != wd.CatSecret
	c.addDictGroupBase = ""
	c.addDictGroupAllLines = false
	c.addDictFocusNext = true
	c.addDictOpen = true
	c.invalidate()
}

func (c *controller) openEditDictModal(e wd.RedactionEntry) {
	c.overflowOpen = false
	c.entitiesPopoverOpen = false
	c.closeAllTopMenus()

	c.editingDictID = e.ID
	c.addDictPlain = e.Plaintext
	c.addDictAlias = ""
	if wd.IsSemanticToken(e.Token) {
		c.addDictAlias = wd.TokenInnerLabel(e.Token)
	}
	c.addDictCat = e.Category
	if c.addDictCat == "" {
		c.addDictCat = wd.CatTerm
	}
	c.addDictRehyd = e.Rehydratable && c.addDictCat != wd.CatSecret
	c.addDictGroupBase = ""
	c.addDictGroupAllLines = false
	c.addDictFocusNext = true
	c.addDictOpen = true
	c.invalidate()
}

func (c *controller) closeDictModal() {
	if !c.addDictOpen {
		return
	}
	c.addDictOpen = false
	c.editingDictID = ""
	c.addDictGroupBase = ""
	c.addDictGroupAllLines = false
	c.addDictFocusNext = false
	c.invalidate()
}

func (c *controller) submitDictModal() {
	if c.deps.Service == nil {
		return
	}
	if c.editingDictID != "" {
		entry, err := c.deps.Service.UpdateRedactionEntryWithAlias(c.editingDictID, c.addDictPlain, c.addDictCat, c.addDictAlias, c.addDictRehyd, true)
		if err != nil {
			c.showToast(err.Error())
			return
		}
		c.addDictPlain = ""
		c.addDictAlias = ""
		c.closeDictModal()
		c.showToast("已更新词条 " + entry.Token)
		return
	}

	// Single-item semantic alias entry path
	if strings.TrimSpace(c.addDictAlias) != "" && !strings.ContainsAny(c.addDictPlain, "\r\n|｜;；") {
		entry, err := c.deps.Service.AddRedactionEntryWithOptions(c.addDictPlain, c.addDictCat, c.addDictAlias, "personal", c.addDictRehyd)
		if err != nil {
			c.showToast(err.Error())
			return
		}
		c.addDictPlain = ""
		c.addDictAlias = ""
		c.closeDictModal()
		c.showToast("已添加语义脱敏词 → " + entry.Token)
		return
	}

	added, err := c.deps.Service.BatchAddRedactionLines(
		c.addDictPlain,
		c.addDictCat,
		c.addDictRehyd,
		c.addDictGroupAllLines,
		c.addDictGroupBase,
	)
	if err != nil {
		c.showToast(err.Error())
		return
	}
	groupMode := c.addDictGroupBase != "" || c.addDictGroupAllLines
	c.addDictPlain = ""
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

func (c *controller) renderDictEntryModal(ctx *ui.Context) {
	if !c.addDictOpen || c.deps.Service == nil {
		return
	}
	isEdit := c.editingDictID != ""
	entries := c.deps.Service.RedactionEntries()

	// Parse multi-line preview stats for live feedback in Add mode.
	var parsedLines []wd.RedactionBatchLine
	totalItems := 0
	inlineGroupLines := 0
	if !isEdit {
		parsedLines = wd.ParseRedactionBatchLines(c.addDictPlain, c.addDictCat)
		for _, ln := range parsedLines {
			totalItems += len(ln.Aliases)
			if len(ln.Aliases) > 1 {
				inlineGroupLines++
			}
		}
	}

	// Collect existing same-category groups (hoisting any substring-matched group first).
	type groupOption struct {
		base    string
		preview string
		matched bool
	}
	var sameCatGroups []groupOption
	if !isEdit && c.addDictCat != wd.CatSecret {
		qLow := ""
		if len(parsedLines) == 1 && len(parsedLines[0].Aliases) == 1 {
			if cand := strings.ToLower(strings.TrimSpace(parsedLines[0].Aliases[0])); len([]rune(cand)) >= 2 {
				qLow = cand
			}
		}
		seen := make(map[string]bool)
		var matchedOpts []groupOption
		var restOpts []groupOption
		for _, e := range entries {
			if e.Category != c.addDictCat || e.GroupKey == "" || seen[e.GroupKey] {
				continue
			}
			seen[e.GroupKey] = true
			opt := groupOption{base: e.GroupKey, preview: e.Plaintext}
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
		sameCatGroups = append(matchedOpts, restOpts...)
	}

	backdrop := ui.Box(ctx.Key("dict-modal-backdrop")).
		Absolute().Top(0).Right(0).Bottom(0).Left(0).
		Background(ui.RGBA(28, 25, 23, 0.42)).
		AlignItems(ui.Center).Justify(ui.Center)
	backdrop.Children(func() {
		modal := ui.Column(ctx.Key("dict-modal-dialog")).
			Width(580).MaxHeight(620).Radius(10).
			Background(pal.canvas).Border(1, pal.borderStrong).
			Shadow(0, 18, 48, 0, ui.RGBA(28, 25, 23, 0.24))

		modal.Children(func() {
			// 1. Header
			headerTitle := "新增敏感词"
			headerSub := "支持单条输入或批量粘贴，一行一个敏感词"
			if isEdit {
				headerTitle = "编辑敏感词"
				headerSub = "修改明文、分类或还原策略，切换分类将自动同步令牌前缀"
			}
			ui.Row(ctx).
				Padding(14, 18, 12, 18).Gap(10).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					ui.Row(ctx).
						Size(28, 28).Radius(7).
						Background(pal.accentBg).Border(1, pal.accentBorder).
						AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
						Children(func() {
							ui.Icon(ctx, lucide.ShieldPlus()).Size(14, 14).TextColor(pal.accentText)
						})
					ui.Column(ctx).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(ctx, headerTitle).FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).SingleLine()
						ui.Text(ctx, headerSub).FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
					})
					closeBtn := ui.ButtonBase(ctx.Key("dict-modal-close-x")).
						Size(26, 26).Radius(5).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if closeBtn.Hovered() {
						closeBtn.Background(pal.hover)
					}
					closeBtn.Children(func() {
						ui.Icon(ctx, lucide.X()).Size(14, 14).TextColor(pal.inkSecondary)
					})
					if closeBtn.Clicked() {
						c.closeDictModal()
					}
				})

			// 2. Body
			ui.Column(ctx).Padding(16, 18).Gap(14).AlignSelf(ui.Stretch).Children(func() {
				if isEdit {
					// Single-line edit input
					ui.Column(ctx).Gap(6).AlignSelf(ui.Stretch).Children(func() {
						ui.Text(ctx, "真实明文").FontSize(12).FontWeight(600).TextColor(pal.inkPrimary)
						inp := field.Input(ctx.Key("dict-modal-edit-inp"), &c.addDictPlain, field.InputProps{
							Size:        theme.Middle,
							Placeholder: "输入需要保护的真实明文",
						}).AlignSelf(ui.Stretch)
						if c.addDictFocusNext {
							inp.Focus()
							c.addDictFocusNext = false
						}
						if inp.Submitted() {
							c.submitDictModal()
						}
						if inp.Changed() {
							c.invalidate()
						}
					})
				} else {
					// Multi-line batch input (one sensitive word per line)
					ui.Column(ctx).Gap(6).AlignSelf(ui.Stretch).Children(func() {
						ui.Row(ctx).AlignItems(ui.Center).Gap(8).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, "敏感词列表（一行一个）").FontSize(12).FontWeight(600).TextColor(pal.inkPrimary).Grow(1)
							if totalItems > 0 {
								badgeTxt := fmt.Sprintf("将添加 %d 条", totalItems)
								if c.addDictGroupBase != "" {
									badgeTxt = fmt.Sprintf("将并入 %s · %d 条", c.addDictGroupBase, totalItems)
								} else if c.addDictGroupAllLines && totalItems >= 2 {
									badgeTxt = fmt.Sprintf("归为同一词组 · %d 个别名", totalItems)
								} else if inlineGroupLines > 0 {
									badgeTxt = fmt.Sprintf("共 %d 行 · %d 条（含 %d 组别名）", len(parsedLines), totalItems, inlineGroupLines)
								} else if len(parsedLines) > 1 {
									badgeTxt = fmt.Sprintf("将批量添加 %d 条", totalItems)
								}
								ui.Row(ctx).
									Height(20).Padding(0, 7).Radius(4).
									Background(pal.accentBg).Border(1, pal.accentBorder).
									AlignItems(ui.Center).Shrink(0).
									Children(func() {
										ui.Text(ctx, badgeTxt).FontSize(11).FontWeight(600).TextColor(pal.accentText).SingleLine()
									})
							}
						})

						taWrap := ui.Column(ctx.Key("dict-modal-ta-wrap")).
							Padding(8, 10).Radius(6).
							Background(pal.canvas).Border(1, pal.borderStrong).
							Cursor(ui.CursorText).AlignSelf(ui.Stretch)
						var ta ui.Element
						taWrap.Children(func() {
							ta = ui.TextAreaBase(ctx.Key("dict-modal-ta"), &c.addDictPlain).
								Lines(6, 10).
								FontSize(13).
								LineHeight(1.5).
								TextColor(pal.inkPrimary).
								FocusRing(false).
								Placeholder("每行输入一个敏感词，可直接批量粘贴，例如：\n示例科技有限公司\n星云数据中心\n北斗核心项目\n同一行用 | 分隔多个别名将自动归为同一词组").
								PlaceholderColor(pal.inkMuted).
								AlignSelf(ui.Stretch)
						})
						if ta.Focused() {
							taWrap.BorderColor(pal.accent)
						} else if taWrap.Hovered() {
							taWrap.BorderColor(pal.inkMuted)
						}
						if c.addDictFocusNext {
							ta.Focus()
							c.addDictFocusNext = false
						}
						if taWrap.Clicked() {
							ta.Focus()
						}
						if ta.Changed() {
							c.invalidate()
						}

						ui.Text(ctx, "自动忽略空行与重复词条；支持「词条,分类」逐行覆盖，同实体别名可用 | 分隔或勾选下方归为同组。").
							FontSize(11).TextColor(pal.inkMuted)
					})
				}

				// Category selector
				ui.Column(ctx).Gap(6).AlignSelf(ui.Stretch).Children(func() {
					ui.Text(ctx, "敏感词分类").FontSize(12).FontWeight(600).TextColor(pal.inkPrimary)
					ui.Row(ctx).Gap(6).Wrap().AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						for _, cat := range []wd.RedactionCategory{wd.CatOrg, wd.CatPerson, wd.CatTerm, wd.CatHost, wd.CatIP, wd.CatSecret} {
							if chipPill(ctx.Key("dmcat-"+string(cat)), wd.CategoryDisplayName(cat), c.addDictCat == cat).Clicked() {
								prevSecret := c.addDictCat == wd.CatSecret
								c.addDictCat = cat
								c.addDictGroupBase = ""
								if cat == wd.CatSecret {
									c.addDictRehyd = false
									c.addDictGroupAllLines = false
								} else if prevSecret {
									c.addDictRehyd = true
								}
								c.invalidate()
							}
						}
					})
				})

				// Optional word-group controls (Add mode, non-secret)
				if !isEdit && c.addDictCat != wd.CatSecret && (len(parsedLines) >= 2 || len(sameCatGroups) > 0) {
					ui.Column(ctx).
						Padding(10, 12).Gap(8).Radius(7).
						Background(pal.chrome).Border(1, pal.border).AlignSelf(ui.Stretch).
						Children(func() {
							if len(parsedLines) >= 2 && c.addDictGroupBase == "" {
								grpAllRow := ui.Row(ctx.Key("dict-modal-grp-all")).
									Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).AlignSelf(ui.Stretch)
								grpAllRow.Children(func() {
									chk := ui.Row(ctx).
										Size(15, 15).Radius(3).AlignItems(ui.Center).Justify(ui.Center).
										Border(1, pal.borderStrong).Background(pal.canvas).Shrink(0)
									if c.addDictGroupAllLines {
										chk.Background(pal.accent).BorderColor(pal.accent)
									}
									chk.Children(func() {
										if c.addDictGroupAllLines {
											ui.Icon(ctx, lucide.Check()).Size(10, 10).TextColor(pal.white)
										}
									})
									ui.Text(ctx, fmt.Sprintf("将以上 %d 行归为同一敏感词组（共享主编号前缀，供 AI 识别为同一实体）", len(parsedLines))).
										FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).Grow(1).MinWidth(0)
								})
								if grpAllRow.Clicked() {
									c.addDictGroupAllLines = !c.addDictGroupAllLines
									c.invalidate()
								}
							}

							if len(sameCatGroups) > 0 {
								ui.Row(ctx).Gap(6).AlignItems(ui.Center).Wrap().AlignSelf(ui.Stretch).Children(func() {
									ui.Text(ctx, "归属已有词组：").FontSize(11).TextColor(pal.inkSecondary)
									if chipPill(ctx.Key("dmgrp-new"), "新建独立编号", c.addDictGroupBase == "").Clicked() {
										c.addDictGroupBase = ""
										c.invalidate()
									}
									maxShow := 6
									if len(sameCatGroups) < maxShow {
										maxShow = len(sameCatGroups)
									}
									for i := 0; i < maxShow; i++ {
										g := sameCatGroups[i]
										lbl := fmt.Sprintf("%s · %s", g.base, clipRunesUI(g.preview, 10))
										if chipPill(ctx.Key("dmgrp-"+g.base), lbl, c.addDictGroupBase == g.base).Clicked() {
											c.addDictGroupBase = g.base
											c.addDictGroupAllLines = false
											c.invalidate()
										}
									}
								})
							}
						})
				}

				// Semantic delimited alias input (e.g. "集团总部" -> "⟪集团总部⟫", optional)
				if c.addDictCat != wd.CatSecret && (isEdit || totalItems <= 1) {
					ui.Column(ctx).Gap(5).AlignSelf(ui.Stretch).Children(func() {
						ui.Text(ctx, "语义代号（选填，留空则自动编号 ⟪ORG_001⟫）").FontSize(12).FontWeight(600).TextColor(pal.inkPrimary)
						aliasInp := field.Input(ctx.Key("dict-modal-alias-inp"), &c.addDictAlias, field.InputProps{
							Size:        theme.Middle,
							Placeholder: "例如 集团总部、子公司A、人员_P01（自动包裹为 ⟪...⟫）",
						}).AlignSelf(ui.Stretch)
						if aliasInp.Changed() {
							c.invalidate()
						}
					})
				}

				// Rehydration policy row
				ui.Row(ctx).AlignItems(ui.Center).Gap(8).AlignSelf(ui.Stretch).Children(func() {
					if c.addDictCat != wd.CatSecret {
						rehydRow := ui.Row(ctx.Key("dict-modal-rehyd")).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer)
						rehydRow.Children(func() {
							obsidianToggle(ctx.Key("dict-modal-rehyd-sw"), c.addDictRehyd, false)
							ui.Text(ctx, "AI 整文件覆盖落盘时自动还原为明文").FontSize(12).TextColor(pal.inkPrimary).SingleLine()
						})
						if rehydRow.Clicked() {
							c.addDictRehyd = !c.addDictRehyd
							c.invalidate()
						}
					} else {
						ui.Row(ctx).Height(24).Padding(0, 9).Gap(5).Radius(5).Background(pal.crimsonBg).Border(1, pal.crimsonBorder).AlignItems(ui.Center).Children(func() {
							ui.Icon(ctx, lucide.Lock()).Size(11, 11).TextColor(pal.crimson)
							ui.Text(ctx, "高危密钥强制仅脱敏 · 严禁自动还原落盘").FontSize(11).FontWeight(500).TextColor(pal.crimson).SingleLine()
						})
					}
				})
			})

			// 3. Footer
			ui.Row(ctx).
				Padding(11, 18).Gap(8).AlignItems(ui.Center).
				Background(pal.chrome).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					ui.Text(ctx, "按 Esc 关闭").FontSize(11).TextColor(pal.inkMuted).Grow(1).SingleLine()
					if obsidianButton(ctx.Key("dict-modal-cancel"), "取消", false).Height(28).Clicked() {
						c.closeDictModal()
					}
					saveLbl := "添加敏感词"
					canSubmit := true
					if isEdit {
						saveLbl = "保存修改"
						canSubmit = strings.TrimSpace(c.addDictPlain) != ""
					} else {
						canSubmit = totalItems > 0
						switch {
						case totalItems == 0:
							saveLbl = "确认添加"
						case c.addDictGroupBase != "" && totalItems == 1:
							saveLbl = "并入词组"
						case (c.addDictGroupBase != "" || c.addDictGroupAllLines) && totalItems > 1:
							saveLbl = fmt.Sprintf("添加同组词条 (%d)", totalItems)
						case totalItems > 1:
							saveLbl = fmt.Sprintf("批量添加 (%d 条)", totalItems)
						default:
							saveLbl = "添加敏感词"
						}
					}
					if obsidianButton(ctx.Key("dict-modal-save"), saveLbl, canSubmit).Height(28).Clicked() {
						c.submitDictModal()
					}
				})
		})
	})
}
