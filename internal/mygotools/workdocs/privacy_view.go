package workdocsui

import (
	"fmt"
	"math"
	"strings"

	"fancun/internal/mygoui"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// -----------------------------------------------------------------------------
// Settings Tab: 脱敏词典 (Full-width Dictionary Card + Aligned 3-Column Live Sandbox)
// -----------------------------------------------------------------------------

func (c *controller) renderSettingsDictTab(ctx *ui.Context) {
	if c.deps.Service == nil {
		return
	}
	entries := c.deps.Service.RedactionEntries()

	ui.Column(ctx).Fill().Grow(1).MinHeight(0).Padding(22, 28, 20, 28).Gap(14).Background(pal.listBg).Children(func() {
		// Unified Page Header
		ui.Row(ctx).Gap(10).AlignItems(ui.Center).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
			ui.Column(ctx).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(ctx).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(ctx, "脱敏词典").FontSize(19).FontWeight(700).TextColor(pal.inkPrimary).SingleLine()
					ui.Row(ctx).Height(21).Padding(0, 8).Radius(10).Background(pal.accentBg).Border(1, pal.accentBorder).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(ctx, fmt.Sprintf("%d 条", len(entries))).Font(mygoui.MonoFont).FontSize(11).FontWeight(600).TextColor(pal.accentText).SingleLine()
					})
				})
				ui.Text(ctx, "维护手动添加的专有词条与同实体词组（如 ⟪ORG_001⟫、⟪ORG_001_001⟫），全局工作区与 MCP 统一生效").FontSize(12).TextColor(pal.inkMuted)
			})
			if obsidianButton(ctx.Key("dict-sniff-btn"), "目录嗅探", false).Height(28).Clicked() {
				c.openSnifferModal(c.activeWorkspaceID)
			}
			if obsidianButton(ctx.Key("dict-import-pack"), "导入配置包", false).Height(28).Clicked() {
				c.importEnterprisePackDialog()
			}
			if obsidianButton(ctx.Key("dict-export-pack"), "导出配置包", false).Height(28).Clicked() {
				c.exportEnterprisePackDialog()
			}
			if c.deps.ReadClipboard != nil {
				if obsidianButton(ctx.Key("dict-clip-btn"), "从剪贴板添加", false).Height(28).Clicked() {
					clip := strings.TrimSpace(c.deps.ReadClipboard())
					if clip == "" {
						c.showToast("剪贴板为空，请先复制需要脱敏的文字")
					} else {
						c.openAddDictModal(clip, c.addDictCat)
					}
				}
			}
			if obsidianButton(ctx.Key("dict-add-btn"), "+ 新增敏感词", true).Height(28).Clicked() {
				c.openAddDictModal("", wd.CatOrg)
			}
		})

		// Main Dictionary Card
		c.renderGlobalDictPanel(ctx, entries)

		// Live Bidirectional Verification Sandbox Card
		c.renderRedactionSandbox(ctx)
	})
}

// -----------------------------------------------------------------------------
// Settings Tab: 识别与本地 AI (Spacious Local Model Card + Equal-Height 2-Column Rules)
// -----------------------------------------------------------------------------

func (c *controller) renderSettingsRulesAITab(ctx *ui.Context) {
	if c.deps.Service == nil {
		return
	}
	rules := c.deps.Service.BuiltInRules()

	ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Background(pal.listBg).Children(func() {
		ui.Column(ctx).Padding(22, 28, 28, 28).Gap(18).AlignSelf(ui.Stretch).Children(func() {
			// Page Header
			ui.Column(ctx).Gap(3).AlignSelf(ui.Stretch).Children(func() {
				ui.Text(ctx, "识别与本地 AI").FontSize(19).FontWeight(700).TextColor(pal.inkPrimary)
				ui.Text(ctx, "配置离线本地语义模型、内置敏感实体自动识别规则以及路径/图片保护策略").FontSize(12).TextColor(pal.inkMuted)
			})

			// Card 1: Full-width spacious Local Model (AstrLink Guard) card
			c.renderLocalModelCard(ctx)

			// Row 2: Built-in Auto Detectors (left) + Path & Image Protection (right) — strictly equal height
			ui.Row(ctx).Gap(16).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
				// Left Card: Built-in Detectors
				ui.Column(ctx).
					Grow(12).MinWidth(0).AlignSelf(ui.Stretch).Padding(18, 20).Gap(10).Radius(10).
					Background(pal.canvas).Border(1, pal.border).
					Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
					Children(func() {
						ui.Row(ctx).Height(26).AlignItems(ui.Center).Gap(7).AlignSelf(ui.Stretch).Children(func() {
							ui.Icon(ctx, lucide.ScanSearch()).Size(15, 15).TextColor(pal.accent)
							ui.Text(ctx, "内置敏感实体自动识别").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
						})
						ui.Text(ctx, "AI 读取文档时自动识别并替换为确定性占位符，整文件覆盖写回时自动还原（高危密钥除外）。").
							FontSize(12).TextColor(pal.inkMuted)

						ruleRow := func(key, title, sub string, enabled bool, highRisk bool, onToggle func()) {
							ui.Row(ctx.Key(key)).
								Padding(9, 0).Gap(12).AlignItems(ui.Center).AlignSelf(ui.Stretch).
								BorderWidth(1, 0, 0, 0).BorderColor(pal.border).
								Children(func() {
									ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
										ui.Row(ctx).Gap(6).AlignItems(ui.Center).Children(func() {
											ui.Text(ctx, title).FontSize(13).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
											if highRisk {
												ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.crimsonBg).Border(1, pal.crimsonBorder).AlignItems(ui.Center).Children(func() {
													ui.Text(ctx, "高危 · 禁止还原").FontSize(10).FontWeight(600).TextColor(pal.crimson).SingleLine()
												})
											}
										})
										ui.Text(ctx, sub).FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
									})
									if obsidianToggle(ctx.Key(key+"-sw"), enabled, false).Clicked() {
										onToggle()
									}
								})
						}

						ruleRow("rule-phone", "手机号 / 固话", "自动替换为 ⟪PHONE_001⟫", rules.Phone, false, func() {
							next := rules
							next.Phone = !next.Phone
							_ = c.deps.Service.UpdateBuiltInRules(next)
						})
						ruleRow("rule-idcard", "身份证 / 证件号", "自动替换为 ⟪ID_001⟫", rules.IDCard, false, func() {
							next := rules
							next.IDCard = !next.IDCard
							_ = c.deps.Service.UpdateBuiltInRules(next)
						})
						ruleRow("rule-ip", "内网与公网 IP", "自动替换为 ⟪IP_001⟫", rules.IP, false, func() {
							next := rules
							next.IP = !next.IP
							_ = c.deps.Service.UpdateBuiltInRules(next)
						})
						ruleRow("rule-email", "邮箱地址", "自动替换为 ⟪EMAIL_001⟫", rules.Email, false, func() {
							next := rules
							next.Email = !next.Email
							_ = c.deps.Service.UpdateBuiltInRules(next)
						})
						ruleRow("rule-secret", "密钥 / Token / 数据库串", "仅脱敏为 ⟪SECRET_001⟫，严禁还原落盘", rules.Secret, true, func() {
							next := rules
							next.Secret = !next.Secret
							_ = c.deps.Service.UpdateBuiltInRules(next)
						})
					})

				// Right Card: Path & Image Protection + 3-Layer Defense Overview
				ui.Column(ctx).
					Grow(10).MinWidth(0).AlignSelf(ui.Stretch).Padding(18, 20).Gap(10).Radius(10).
					Background(pal.canvas).Border(1, pal.border).
					Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
					Children(func() {
						ui.Row(ctx).Height(26).AlignItems(ui.Center).Gap(7).AlignSelf(ui.Stretch).Children(func() {
							ui.Icon(ctx, lucide.ShieldCheck()).Size(15, 15).TextColor(pal.accent)
							ui.Text(ctx, "路径与图片脱敏保护").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
						})
						ui.Text(ctx, "在正文脱敏之外阻断文件路径、目录名及截图原始图片中的敏感信息泄漏。").
							FontSize(12).TextColor(pal.inkMuted)

						ui.Row(ctx.Key("prot-paths")).Padding(9, 0).Gap(12).AlignItems(ui.Center).AlignSelf(ui.Stretch).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).Children(func() {
							ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(ctx, "目录名与文件名同步脱敏").FontSize(13).FontWeight(500).TextColor(pal.inkPrimary)
								ui.Text(ctx, "避免客户名、项目代号通过路径泄漏给 Agent").FontSize(11).TextColor(pal.inkMuted)
							})
							if obsidianToggle(ctx.Key("prot-paths-sw"), rules.RedactPaths, false).Clicked() {
								next := rules
								next.RedactPaths = !next.RedactPaths
								_ = c.deps.Service.UpdateBuiltInRules(next)
							}
						})

						ui.Row(ctx.Key("prot-img")).Padding(9, 0).Gap(12).AlignItems(ui.Center).AlignSelf(ui.Stretch).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).Children(func() {
							ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(ctx, "MCP 仅返回图片脱敏 OCR 文本").FontSize(13).FontWeight(500).TextColor(pal.inkPrimary)
								ui.Text(ctx, "不下发原始图片二进制，杜绝截图隐私外泄").FontSize(11).TextColor(pal.inkMuted)
							})
							if obsidianToggle(ctx.Key("prot-img-sw"), rules.ImageOCROnly, false).Clicked() {
								next := rules
								next.ImageOCROnly = !next.ImageOCROnly
								_ = c.deps.Service.UpdateBuiltInRules(next)
							}
						})

						ui.Box(ctx).Grow(1)

						// Clean 3-layer defense summary callout pinned to card bottom
						ui.Column(ctx).Padding(12, 14).Gap(6).Radius(8).Background(pal.listBg).Border(1, pal.border).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, "三层串联脱敏顺序").FontSize(12).FontWeight(600).TextColor(pal.inkPrimary)
							ui.Text(ctx, "1. 全局脱敏词典（最高优先级，支持同实体词组前缀）").FontSize(11).TextColor(pal.inkSecondary)
							ui.Text(ctx, "2. 内置正则与表格列感知（手机号 / IP / 账号密码 / 密钥）").FontSize(11).TextColor(pal.inkSecondary)
							ui.Text(ctx, "3. 本地 AI 语义兜底（离线识别上下文人名、口令与地址）").FontSize(11).TextColor(pal.inkSecondary)
						})
					})
			})
		})
	})
}

func (c *controller) renderGlobalDictPanel(ctx *ui.Context, entries []wd.RedactionEntry) {
	if c.dictSelectedIDs == nil {
		c.dictSelectedIDs = make(map[string]bool)
	}
	validIDs := make(map[string]bool, len(entries))
	groupCounts := make(map[string]int, len(entries))
	for _, e := range entries {
		validIDs[e.ID] = true
		if e.GroupKey != "" {
			groupCounts[e.GroupKey]++
		}
	}
	var selectedValidIDs []string
	for id, on := range c.dictSelectedIDs {
		if on && validIDs[id] {
			selectedValidIDs = append(selectedValidIDs, id)
		} else if !validIDs[id] {
			delete(c.dictSelectedIDs, id)
		}
	}

	suggestions := c.deps.Service.AutoSuggestRedactionGroups()

	// Filter entries
	q := strings.ToLower(strings.TrimSpace(c.dictSearch))
	filtered := make([]wd.RedactionEntry, 0, len(entries))
	for _, e := range entries {
		if c.dictCatFilter != "" && e.Category != c.dictCatFilter {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(e.Plaintext), q) && !strings.Contains(strings.ToLower(e.Token), q) && !strings.Contains(strings.ToLower(e.GroupKey), q) {
			continue
		}
		filtered = append(filtered, e)
	}

	ui.Column(ctx).
		Fill().Grow(1).MinHeight(0).Radius(10).
		Background(pal.canvas).Border(1, pal.border).
		Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
		Clip().AlignSelf(ui.Stretch).
		Children(func() {
			// Filter & Action bar inside card
			ui.Column(ctx).
				Padding(12, 18, 10, 18).Gap(9).
				Background(pal.canvas).BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					// Search & category filter pills
					ui.Row(ctx).Gap(8).AlignItems(ui.Center).Wrap().AlignSelf(ui.Stretch).Children(func() {
						inp := field.Input(ctx.Key("dict-search"), &c.dictSearch, field.InputProps{
							Size:        theme.Small,
							Placeholder: "搜索明文或令牌…",
							Prefix:      lucide.Search(),
						}).Width(220)
						if inp.Changed() {
							c.invalidate()
						}

						cats := []struct {
							c wd.RedactionCategory
							l string
						}{
							{"", "全部"},
							{wd.CatOrg, "组织/客户"},
							{wd.CatPerson, "人名"},
							{wd.CatTerm, "系统/项目代号"},
							{wd.CatHost, "内网域名"},
							{wd.CatIP, "内网 IP"},
							{wd.CatSecret, "高危密钥"},
						}
						for _, item := range cats {
							if chipPill(ctx.Key("dcat-"+string(item.c)), item.l, c.dictCatFilter == item.c).Clicked() {
								c.dictCatFilter = item.c
								c.invalidate()
							}
						}
					})

					// Auto-detected alias group suggestion banner
					if len(suggestions) > 0 {
						first := suggestions[0]
						sampleNames := make([]string, 0, min(len(first.Entries), 4))
						for i := 0; i < len(first.Entries) && i < 4; i++ {
							sampleNames = append(sampleNames, first.Entries[i].Plaintext)
						}
						sampleStr := strings.Join(sampleNames, " / ")
						if len(first.Entries) > 4 {
							sampleStr += " 等"
						}
						msg := fmt.Sprintf("发现 %d 组关联敏感词（%s），归为同组后共享实体前缀 %s，避免 AI 误判为不同对象", len(suggestions), sampleStr, first.BaseKey)
						ui.Row(ctx.Key("dict-suggest-bar")).
							Padding(7, 11).Gap(8).Radius(6).AlignItems(ui.Center).Wrap().
							Background(pal.amberBg).Border(1, pal.amberBorder).AlignSelf(ui.Stretch).
							Children(func() {
								ui.Icon(ctx, lucide.Layers()).Size(14, 14).TextColor(pal.amber)
								ui.Text(ctx, msg).FontSize(12).TextColor(pal.amber).Grow(1).MinWidth(220)
								mergeAllBtn := ui.Row(ctx.Key("dict-suggest-merge-all")).
									Height(24).Padding(0, 10).Radius(4).
									Background(pal.amber).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
								mergeAllBtn.Children(func() {
									ui.Text(ctx, "一键归为同组").FontSize(11).FontWeight(600).TextColor(pal.white).SingleLine()
								})
								if mergeAllBtn.Clicked() {
									mergedGroups := 0
									for _, sg := range suggestions {
										ids := make([]string, 0, len(sg.Entries))
										for _, item := range sg.Entries {
											ids = append(ids, item.ID)
										}
										if _, err := c.deps.Service.GroupRedactionEntries(ids, ""); err == nil {
											mergedGroups++
										}
									}
									c.dictSelectedIDs = make(map[string]bool)
									c.showToast(fmt.Sprintf("已将 %d 组关联敏感词归入统一前缀", mergedGroups))
								}
							})
					}

					// Multi-select merge action bar
					if len(selectedValidIDs) >= 2 {
						ui.Row(ctx.Key("dict-sel-bar")).
							Padding(7, 11).Gap(8).Radius(6).AlignItems(ui.Center).Wrap().
							Background(pal.accentBg).Border(1, pal.accentBorder).AlignSelf(ui.Stretch).
							Children(func() {
								ui.Icon(ctx, lucide.Link2()).Size(14, 14).TextColor(pal.accentText)
								ui.Text(ctx, fmt.Sprintf("已勾选 %d 条敏感词，可合并为同一实体词组（共享主编号前缀）", len(selectedValidIDs))).
									FontSize(12).FontWeight(500).TextColor(pal.accentText).Grow(1).MinWidth(200)
								if obsidianButton(ctx.Key("dict-merge-sel"), "合并为同组词条", true).Height(24).Clicked() {
									if base, err := c.deps.Service.GroupRedactionEntries(selectedValidIDs, ""); err != nil {
										c.showToast(err.Error())
									} else {
										c.dictSelectedIDs = make(map[string]bool)
										c.showToast(fmt.Sprintf("已合并为敏感词组 %s", base))
									}
								}
								if obsidianButton(ctx.Key("dict-clear-sel"), "取消勾选", false).Height(24).Clicked() {
									c.dictSelectedIDs = make(map[string]bool)
									c.invalidate()
								}
							})
					}
				})

			// Table Header
			ui.Row(ctx).
				Height(34).Padding(0, 18).Gap(10).AlignItems(ui.Center).
				Background(pal.toolbar).BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					ui.Box(ctx).Width(16).Shrink(0)
					ui.Text(ctx, "真实明文").FontSize(12).FontWeight(600).TextColor(pal.inkSecondary).Grow(2).MinWidth(0)
					ui.Text(ctx, "分类").FontSize(12).FontWeight(600).TextColor(pal.inkSecondary).Width(92).Shrink(0)
					ui.Text(ctx, "确定性令牌").FontSize(12).FontWeight(600).TextColor(pal.inkSecondary).Width(158).Shrink(0)
					ui.Text(ctx, "覆盖回写策略").FontSize(12).FontWeight(600).TextColor(pal.inkSecondary).Width(132).Shrink(0)
					ui.Text(ctx, "命中文档").FontSize(12).FontWeight(600).TextColor(pal.inkSecondary).Width(60).Shrink(0)
					ui.Text(ctx, "操作").FontSize(12).FontWeight(600).TextColor(pal.inkSecondary).Width(116).Shrink(0)
				})

			// Table Body
			ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Children(func() {
				ui.Column(ctx).AlignSelf(ui.Stretch).Children(func() {
					if len(filtered) == 0 {
						ui.Column(ctx).Padding(36, 20).AlignItems(ui.Center).Gap(6).AlignSelf(ui.Stretch).Children(func() {
							ui.Icon(ctx, lucide.Shield()).Size(26, 26).TextColor(pal.borderStrong)
							ui.Text(ctx, "暂无匹配的脱敏词条，点击右上角「+ 新增敏感词」开始保护敏感信息。").FontSize(13).TextColor(pal.inkMuted)
						})
						return
					}

					for _, e := range filtered {
						e := e
						isSecret := !e.Rehydratable || e.Category == wd.CatSecret
						catFg, catBg, dotColor := categoryBadgeStyle(e.Category)
						checked := c.dictSelectedIDs[e.ID]
						grpSize := groupCounts[e.GroupKey]

						row := ui.Row(ctx.Key("drow-"+e.ID)).
							MinHeight(40).Padding(6, 18).Gap(10).AlignItems(ui.Center).AlignSelf(ui.Stretch).
							BorderWidth(0, 0, 1, 0).BorderColor(pal.border)
						if checked {
							row.Background(pal.accentBg)
						} else if row.Hovered() {
							row.Background(pal.listBg)
						}
						row.Children(func() {
							// Checkbox for multi-select grouping
							chk := ui.Row(ctx.Key("dchk-"+e.ID)).
								Size(16, 16).Radius(3).AlignItems(ui.Center).Justify(ui.Center).
								Border(1, pal.borderStrong).Background(pal.canvas).Cursor(ui.CursorPointer).Shrink(0)
							if checked {
								chk.Background(pal.accent).BorderColor(pal.accent)
							}
							chk.Children(func() {
								if checked {
									ui.Icon(ctx, lucide.Check()).Size(10, 10).TextColor(pal.white)
								}
							})
							if chk.Clicked() {
								if c.dictSelectedIDs[e.ID] {
									delete(c.dictSelectedIDs, e.ID)
								} else {
									c.dictSelectedIDs[e.ID] = true
								}
								c.invalidate()
							}

							// Plaintext + group hierarchy indicator
							ui.Row(ctx).Grow(2).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
								if e.IsGroupAlias {
									ui.Box(ctx).Width(10).Shrink(0)
									ui.Text(ctx, "↳").FontSize(12).TextColor(pal.inkMuted).Shrink(0)
								}
								ui.Text(ctx, e.Plaintext).FontSize(13).FontWeight(500).TextColor(pal.inkPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								if !e.IsGroupAlias && grpSize > 1 {
									ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.accentBg).Border(1, pal.accentBorder).AlignItems(ui.Center).Shrink(0).Children(func() {
										ui.Text(ctx, fmt.Sprintf("同组 %d", grpSize)).FontSize(10).FontWeight(600).TextColor(pal.accentText).SingleLine()
									})
								}
							})

							// Category badge
							ui.Row(ctx).Width(92).Shrink(0).Children(func() {
								ui.Row(ctx).Height(21).Padding(0, 7).Radius(4).Background(catBg).AlignItems(ui.Center).Children(func() {
									ui.Text(ctx, wd.CategoryDisplayName(e.Category)).FontSize(11).FontWeight(500).TextColor(catFg).SingleLine()
								})
							})

							// Deterministic Token pill
							ui.Row(ctx).Width(158).Shrink(0).Children(func() {
								tokBg := pal.subtle
								tokBd := pal.borderStrong
								tokFg := pal.inkPrimary
								if isSecret {
									tokBg = pal.crimsonBg
									tokBd = pal.crimsonBorder
									tokFg = pal.crimson
								} else if grpSize > 1 {
									tokBg = pal.amberBg
									tokBd = pal.amberBorder
									tokFg = pal.amber
								}
								ui.Row(ctx).Height(22).Padding(0, 7).Gap(5).Radius(4).Background(tokBg).Border(1, tokBd).AlignItems(ui.Center).Children(func() {
									if isSecret {
										ui.Icon(ctx, lucide.Lock()).Size(10, 10).TextColor(pal.crimson)
									} else {
										ui.Box(ctx).Size(5, 5).Radius(3).Background(dotColor)
									}
									ui.Text(ctx, e.Token).Font(mygoui.MonoFont).FontSize(12).FontWeight(500).TextColor(tokFg).SingleLine()
								})
							})

							// Rehydration policy
							ui.Row(ctx).Width(132).Shrink(0).Children(func() {
								if isSecret {
									ui.Text(ctx, "仅脱敏 · 禁止还原").FontSize(12).FontWeight(500).TextColor(pal.crimson).SingleLine()
								} else {
									ui.Text(ctx, "整文件覆盖自动还原").FontSize(12).TextColor(pal.inkSecondary).SingleLine()
								}
							})

							// Hit docs count
							ui.Text(ctx, fmt.Sprintf("%d 份", e.HitDocs)).Font(mygoui.MonoFont).FontSize(12).TextColor(pal.inkMuted).Width(60).Shrink(0).SingleLine()

							// Actions
							ui.Row(ctx).Width(116).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
								if e.IsGroupAlias {
									ungBtn := ui.Row(ctx.Key("dung-"+e.ID)).Padding(3, 5).Radius(4).Cursor(ui.CursorPointer)
									if ungBtn.Hovered() {
										ungBtn.Background(pal.hover)
									}
									ungBtn.Children(func() {
										ui.Text(ctx, "拆出").FontSize(12).TextColor(pal.amber).SingleLine()
									})
									if ungBtn.Clicked() {
										if updated, err := c.deps.Service.UngroupRedactionEntry(e.ID); err != nil {
											c.showToast(err.Error())
										} else {
											c.showToast("已拆出为独立令牌 " + updated.Token)
										}
									}
								}

								editBtn := ui.Row(ctx.Key("dedit-"+e.ID)).Padding(3, 5).Radius(4).Cursor(ui.CursorPointer)
								if editBtn.Hovered() {
									editBtn.Background(pal.hover)
								}
								editBtn.Children(func() {
									ui.Text(ctx, "编辑").FontSize(12).TextColor(pal.accentText).SingleLine()
								})
								if editBtn.Clicked() {
									c.openEditDictModal(e)
								}

								delBtn := ui.Row(ctx.Key("ddel-"+e.ID)).Padding(3, 5).Radius(4).Cursor(ui.CursorPointer)
								if delBtn.Hovered() {
									delBtn.Background(pal.crimsonBg)
								}
								delBtn.Children(func() {
									ui.Text(ctx, "删除").FontSize(12).TextColor(pal.crimson).SingleLine()
								})
								if delBtn.Clicked() {
									delete(c.dictSelectedIDs, e.ID)
									_ = c.deps.Service.DeleteRedactionEntry(e.ID)
									c.showToast("已删除词条 " + e.Token)
								}
							})
						})
					}
				})
			})
		})
}

func clipRunesUI(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes]) + "…"
}

func (c *controller) renderRedactionSandbox(ctx *ui.Context) {
	red := c.deps.Service.RedactText(c.sandboxInput)
	rehyd := c.deps.Service.RehydrateText(red.RedactedText)

	ui.Column(ctx).
		Height(178).
		Padding(14, 18).
		Gap(10).
		Radius(10).
		Background(pal.canvas).
		Border(1, pal.border).
		Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
		AlignSelf(ui.Stretch).
		Shrink(0).
		Children(func() {
			ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
				ui.Icon(ctx, lucide.FlaskConical()).Size(14, 14).TextColor(pal.accent)
				ui.Text(ctx, "实时双向脱敏与还原验证台").FontSize(13).FontWeight(600).TextColor(pal.inkPrimary)
				ui.Row(ctx).Height(20).Padding(0, 7).Radius(4).Background(pal.amberBg).Border(1, pal.amberBorder).AlignItems(ui.Center).Children(func() {
					ui.Text(ctx, fmt.Sprintf("脱敏命中 %d 处", red.HitCount)).FontSize(11).FontWeight(500).TextColor(pal.amber).SingleLine()
				})
				ui.Row(ctx).Height(20).Padding(0, 7).Radius(4).Background(pal.accentBg).Border(1, pal.accentBorder).AlignItems(ui.Center).Children(func() {
					ui.Text(ctx, fmt.Sprintf("落盘可还原 %d 处", rehyd.RestoredCount)).FontSize(11).FontWeight(500).TextColor(pal.accentText).SingleLine()
				})
				if rehyd.BlockedSecrets > 0 {
					ui.Row(ctx).Height(20).Padding(0, 7).Radius(4).Background(pal.crimsonBg).Border(1, pal.crimsonBorder).AlignItems(ui.Center).Children(func() {
						ui.Text(ctx, fmt.Sprintf("已拦截高危密钥 %d 处", rehyd.BlockedSecrets)).FontSize(11).FontWeight(500).TextColor(pal.crimson).SingleLine()
					})
				}
			})

			// 3 strictly stretched columns with identical top & bottom edges
			ui.Row(ctx).Gap(12).Fill().Grow(1).MinHeight(0).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
				// Col 1: Original Input
				ui.Column(ctx).Grow(1).MinWidth(0).Gap(4).FillHeight().AlignSelf(ui.Stretch).Children(func() {
					ui.Text(ctx, "① 本地原文输入（可任意编辑测试）").FontSize(11).FontWeight(500).TextColor(pal.inkMuted)
					ta := ui.TextArea(ctx.Key("sandbox-input"), &c.sandboxInput).
						FontSize(12).Grow(1).FillHeight().AlignSelf(ui.Stretch)
					if ta.Changed() {
						c.invalidate()
					}
				})

				// Col 2: Agent Redacted Output
				ui.Column(ctx).Grow(1).MinWidth(0).Gap(4).FillHeight().AlignSelf(ui.Stretch).Children(func() {
					ui.Text(ctx, "② Agent 实际读取（自动脱敏）").FontSize(11).FontWeight(500).TextColor(pal.inkMuted)
					ui.Scroll(ctx).Grow(1).FillHeight().AlignSelf(ui.Stretch).Radius(6).Background(pal.listBg).Border(1, pal.border).Children(func() {
						ui.Column(ctx).Padding(8, 10).AlignSelf(ui.Stretch).Children(func() {
							c.renderSandboxTokens(ctx, red.RedactedText)
						})
					})
				})

				// Col 3: Restored on Local Overwrite
				ui.Column(ctx).Grow(1).MinWidth(0).Gap(4).FillHeight().AlignSelf(ui.Stretch).Children(func() {
					ui.Text(ctx, "③ AI 整文件覆盖落盘（本地自动还原）").FontSize(11).FontWeight(500).TextColor(pal.inkMuted)
					ui.Scroll(ctx).Grow(1).FillHeight().AlignSelf(ui.Stretch).Radius(6).Background(pal.listBg).Border(1, pal.border).Children(func() {
						ui.Column(ctx).Padding(8, 10).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, rehyd.RestoredText).FontSize(12).LineHeight(1.55).TextColor(pal.inkPrimary)
						})
					})
				})
			})
		})
}

func (c *controller) renderSandboxTokens(ctx *ui.Context, redacted string) {
	segs := splitTokenSegments(redacted)
	ui.Row(ctx).Gap(3).Wrap().AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
		for _, seg := range segs {
			if !seg.isToken {
				if seg.text != "" {
					ui.Text(ctx, seg.text).FontSize(12).LineHeight(1.55).TextColor(pal.inkPrimary)
				}
				continue
			}
			isSecret := strings.HasPrefix(seg.text, "⟪SECRET_")
			bg, bd, fg := pal.subtle, pal.borderStrong, pal.inkPrimary
			if isSecret {
				bg, bd, fg = pal.crimsonBg, pal.crimsonBorder, pal.crimson
			}
			ui.Row(ctx).Height(20).Padding(0, 6).Radius(4).Background(bg).Border(1, bd).AlignItems(ui.Center).Children(func() {
				ui.Text(ctx, seg.text).Font(mygoui.MonoFont).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
			})
		}
	})
}

func dirAccessStyle(acc wd.DirAccess) (label string, fg, bg, border ui.Color) {
	switch acc {
	case wd.AccessDeny:
		return "禁止 Agent 访问", pal.crimson, pal.crimsonBg, pal.crimsonBorder
	case wd.AccessReadOnly:
		return "只读 · 脱敏", pal.amber, pal.amberBg, pal.amberBorder
	default:
		return "读写 · 脱敏", pal.accentText, pal.accentBg, pal.accentBorder
	}
}

func (c *controller) renderLocalModelCard(ctx *ui.Context) {
	if c.deps.Service == nil {
		return
	}
	st := c.deps.Service.LocalModelStatus()
	cfg := c.deps.Service.LocalModelConfig()

	ui.Column(ctx).
		Padding(18, 20).Gap(12).Radius(10).
		Background(pal.canvas).Border(1, pal.border).
		Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
		AlignSelf(ui.Stretch).
		Children(func() {
			// Card Header
			ui.Row(ctx).Gap(10).AlignItems(ui.Center).Wrap().AlignSelf(ui.Stretch).Children(func() {
				ui.Row(ctx).Size(30, 30).Radius(8).Background(pal.amberBg).Border(1, pal.amberBorder).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
					ui.Icon(ctx, lucide.Sparkles()).Size(15, 15).TextColor(pal.amber)
				})
				ui.Column(ctx).Grow(1).MinWidth(200).Gap(2).Children(func() {
					ui.Row(ctx).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(ctx, "本地语义脱敏模型").FontSize(15).FontWeight(700).TextColor(pal.inkPrimary).SingleLine()
						ui.Row(ctx).Height(20).Padding(0, 8).Radius(4).Background(pal.amberBg).Border(1, pal.amberBorder).AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Text(ctx, "AstrLink Guard").FontSize(10).FontWeight(600).TextColor(pal.amber).SingleLine()
						})
					})
					ui.Text(ctx, "39 MB 离线中英文小模型（Apache-2.0）。开启实时兜底后在线拦截人名/口令/地址/账号，不自动入词库；关闭实时后仍可用「AI 扫描敏感词」手动筛选。").
						FontSize(11.5).TextColor(pal.inkMuted)
				})
			})

			// Install / Download status bar (horizontal aligned layout)
			ui.Column(ctx).Padding(12, 14).Gap(8).Radius(8).Background(pal.listBg).Border(1, pal.border).AlignSelf(ui.Stretch).Children(func() {
				if st.Downloading {
					c.renderLocalModelProgressBlock(ctx, st, 420)
				} else if st.Ready {
					sizeStr := "39 MB"
					if st.ModelSizeBytes > 0 {
						sizeStr = wd.FormatBytes(st.ModelSizeBytes)
					}
					statusTxt := fmt.Sprintf("模型已就绪（%s · 离线本地）", sizeStr)
					if st.RuntimeVersion != "" {
						statusTxt = fmt.Sprintf("已就绪（%s · ORT %s）", sizeStr, st.RuntimeVersion)
					}
					ui.Row(ctx).Gap(8).AlignItems(ui.Center).Wrap().AlignSelf(ui.Stretch).Children(func() {
						ui.Box(ctx).Size(8, 8).Radius(4).Background(pal.statusDot).Shrink(0)
						ui.Text(ctx, statusTxt).FontSize(12).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).MinWidth(180).SingleLine().Ellipsis("…")
						if obsidianButton(ctx.Key("lm-scan-sandbox"), "扫描验证台文本", false).Height(26).Clicked() {
							c.openSmartScanForText("验证台测试文本", c.sandboxInput)
						}
						delBtn := ui.Row(ctx.Key("lm-delete")).Height(26).Padding(0, 10).Radius(6).Border(1, pal.crimsonBorder).Background(pal.crimsonBg).AlignItems(ui.Center).Cursor(ui.CursorPointer)
						delBtn.Children(func() {
							ui.Text(ctx, "删除模型").FontSize(11.5).FontWeight(500).TextColor(pal.crimson).SingleLine()
						})
						if delBtn.Clicked() {
							if err := c.deps.Service.DeleteLocalModel(); err != nil {
								c.showToast("删除模型失败：" + err.Error())
							} else {
								c.showToast("已删除本地 AstrLink Guard 模型")
							}
						}
					})
				} else {
					ui.Row(ctx).Gap(10).AlignItems(ui.Center).Wrap().AlignSelf(ui.Stretch).Children(func() {
						ui.Column(ctx).Grow(1).MinWidth(220).Gap(2).Children(func() {
							if st.ModelInstalled && !st.RuntimeInstalled {
								ui.Text(ctx, "权重已就绪，缺少推理引擎（点击下载自动补齐）").FontSize(12).FontWeight(500).TextColor(pal.amber)
							} else {
								ui.Text(ctx, "尚未下载模型（按需下载，不占安装包体积）").FontSize(12).FontWeight(500).TextColor(pal.inkSecondary)
							}
							if st.LastError != "" {
								ui.Text(ctx, st.LastError).FontSize(11).TextColor(pal.crimson)
							}
						})
						if obsidianButton(ctx.Key("lm-dl-btn"), "下载模型 (39 MB)", true).Height(28).Clicked() {
							if err := c.deps.Service.DownloadLocalModel(); err != nil {
								c.showToast(err.Error())
							}
						}
						if obsidianButton(ctx.Key("lm-import-btn"), "导入本地目录", false).Height(28).Clicked() {
							c.pickAndImportLocalModelDir()
						}
					})
				}
			})

			// Real-time fallback switch row
			ui.Row(ctx.Key("lm-realtime-row")).
				Padding(10, 0, 0, 0).Gap(12).AlignItems(ui.Center).AlignSelf(ui.Stretch).
				BorderWidth(1, 0, 0, 0).BorderColor(pal.border).
				Children(func() {
					ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(ctx, "开启实时兜底脱敏").FontSize(13).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
						ui.Text(ctx, "文档脱敏视图与 MCP 读取时，在词典和正则规则之外自动由本地模型语义兜底识别").FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
					})
					if obsidianToggle(ctx.Key("lm-realtime-sw"), cfg.Enabled, !st.Ready && !cfg.Enabled).Clicked() {
						if !st.Ready && !cfg.Enabled {
							c.showToast("请先点击上方「下载模型 (39 MB)」后再开启实时兜底")
						} else {
							next := cfg
							next.Enabled = !next.Enabled
							_ = c.deps.Service.UpdateLocalModelConfig(next)
							if next.Enabled {
								c.showToast("已开启 AstrLink Guard 实时兜底脱敏")
							} else {
								c.showToast("已关闭实时兜底并释放模型内存")
							}
						}
					}
				})

			// Confidence threshold row (horizontal aligned)
			ui.Row(ctx).
				Padding(10, 0, 0, 0).Gap(12).AlignItems(ui.Center).Wrap().
				BorderWidth(1, 0, 0, 0).BorderColor(pal.border).AlignSelf(ui.Stretch).
				Children(func() {
					ui.Column(ctx).Grow(1).MinWidth(200).Gap(2).Children(func() {
						ui.Text(ctx, "置信度阈值").FontSize(13).FontWeight(500).TextColor(pal.inkPrimary)
						ui.Text(ctx, fmt.Sprintf("当前阈值 %.2f · 数值越高误判越少，数值越低覆盖越广", cfg.Threshold)).FontSize(11).TextColor(pal.inkMuted)
					})
					ui.Row(ctx).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
						for _, th := range []float64{0.65, 0.75, 0.80, 0.85, 0.90} {
							lbl := fmt.Sprintf("%.2f", th)
							active := math.Abs(cfg.Threshold-th) < 0.015
							if chipPill(ctx.Key("lm-th-"+lbl), lbl, active).Clicked() {
								next := cfg
								next.Threshold = th
								_ = c.deps.Service.UpdateLocalModelConfig(next)
							}
						}
					})
				})
		})
}
