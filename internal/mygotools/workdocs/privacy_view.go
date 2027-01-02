package workdocsui

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// -----------------------------------------------------------------------------
// Settings Tab: 脱敏词典 (Virtualized Sortable ui.Table + Aligned 3-Column Live Sandbox)
// -----------------------------------------------------------------------------

func (c *controller) renderSettingsDictTab() {
	if c.deps.Service == nil {
		return
	}

	entriesMemo := ui.NewMemoFunc(func() []wd.RedactionEntry {
		_ = c.svcRev.Get()
		return c.deps.Service.RedactionEntries()
	}, nil)

	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
		s.Padding(22, 28, 20, 28), s.Gap(14), s.Background(pal.listBg),
	).Children(func() {
		// Unified Page Header
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text("脱敏词典").Style(s.FontSize(19), s.FontWeight(s.Bold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
					ui.Row().Style(
						s.Height(21), s.Padding(0, 8), s.Radius(10),
						s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder),
						s.Align(s.Center), s.NoShrink(true),
					).Children(func() {
						ui.Text(func() string {
							return fmt.Sprintf("%d 条", len(entriesMemo.Get()))
						}).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.accentText), s.NoWrap(true))
					})
				})
				ui.Text("维护手动添加的专有词条与同实体词组（如 ⟪ORG_001⟫、⟪ORG_001_001⟫），全局工作区与 MCP 统一生效").
					Style(s.FontSize(12), s.TextColor(pal.inkMuted))
			})
			wdButton("目录嗅探", false, func() {
				c.openSnifferModal(c.activeWorkspaceID.Peek())
			}, s.Height(28))
			wdButton("导入配置包", false, func() {
				c.importEnterprisePackDialog()
			}, s.Height(28))
			wdButton("导出配置包", false, func() {
				c.exportEnterprisePackDialog()
			}, s.Height(28))
			if c.deps.ReadClipboard != nil {
				wdButton("从剪贴板添加", false, func() {
					clip := strings.TrimSpace(c.deps.ReadClipboard())
					if clip == "" {
						c.showToast("剪贴板为空，请先复制需要脱敏的文字")
					} else {
						c.openAddDictModal(clip, c.addDictCat.Peek())
					}
				}, s.Height(28))
			}
			wdButton("+ 新增敏感词", true, func() {
				c.openAddDictModal("", wd.CatOrg)
			}, s.Height(28))
		})

		// Main Dictionary Card with virtualized sortable ui.Table
		c.renderGlobalDictPanel(entriesMemo)

		// Live Bidirectional Verification Sandbox Card
		c.renderRedactionSandbox()
	})
}

// -----------------------------------------------------------------------------
// Settings Tab: 识别与本地 AI (Spacious Local Model Card + Equal-Height 2-Column Rules)
// -----------------------------------------------------------------------------

func (c *controller) renderSettingsRulesAITab() {
	if c.deps.Service == nil {
		return
	}

	rulesMemo := ui.NewMemo(func() wd.BuiltInRulesConfig {
		_ = c.svcRev.Get()
		return c.deps.Service.BuiltInRules()
	})

	ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(pal.listBg)).Children(func() {
		ui.Column().Style(s.Padding(22, 28, 28, 28), s.Gap(18), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Column().Style(s.Gap(3), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Text("识别与本地 AI").Style(s.FontSize(19), s.FontWeight(s.Bold), s.TextColor(pal.inkPrimary))
				ui.Text("配置离线本地语义模型、内置敏感实体自动识别规则以及路径/图片保护策略").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
			})

			// Card 1: Local Model (AstrLink Guard)
			c.renderLocalModelCard()

			// Row 2: Built-in Auto Detectors (left) + Path & Image Protection (right)
			ui.Row().Style(s.Gap(16), s.Align(s.Stretch), s.AlignSelf(s.Stretch)).Children(func() {
				// Left Card: Built-in Detectors
				ui.Column().Style(
					s.Grow(12), s.MinWidth(0), s.AlignSelf(s.Stretch),
					s.Padding(18, 20), s.Gap(10), s.Radius(10),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
					s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				).Children(func() {
					ui.Row().Style(s.Height(26), s.Align(s.Center), s.Gap(7), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Icon(lucide.ScanSearch()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
						ui.Text("内置敏感实体自动识别").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
					})
					ui.Text("AI 读取文档时自动识别并替换为确定性占位符，整文件覆盖写回时自动还原（高危密钥除外）。").
						Style(s.FontSize(12), s.TextColor(pal.inkMuted))

					ruleRow := func(title, sub string, highRisk bool, get func(wd.BuiltInRulesConfig) bool, toggle func(*wd.BuiltInRulesConfig)) {
						ui.Row().Style(
							s.Padding(9, 0), s.Gap(12), s.Align(s.Center), s.AlignSelf(s.Stretch),
							s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border),
						).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
									ui.Text(title).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true))
									if highRisk {
										ui.Row().Style(
											s.Height(18), s.Padding(0, 6), s.Radius(4),
											s.Background(pal.crimsonBg), s.BorderWidth(1), s.BorderColor(pal.crimsonBorder), s.Align(s.Center),
										).Children(func() {
											ui.Text("高危 · 禁止还原").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.crimson), s.NoWrap(true))
										})
									}
								})
								ui.Text(sub).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
							})
							wdToggle(func() bool { return get(rulesMemo.Get()) }, nil, func() {
								next := rulesMemo.Peek()
								toggle(&next)
								_ = c.deps.Service.UpdateBuiltInRules(next)
							})
						})
					}

					ruleRow("手机号 / 固话", "自动替换为 ⟪PHONE_001⟫", false, func(r wd.BuiltInRulesConfig) bool { return r.Phone }, func(r *wd.BuiltInRulesConfig) { r.Phone = !r.Phone })
					ruleRow("身份证 / 证件号", "自动替换为 ⟪ID_001⟫", false, func(r wd.BuiltInRulesConfig) bool { return r.IDCard }, func(r *wd.BuiltInRulesConfig) { r.IDCard = !r.IDCard })
					ruleRow("内网与公网 IP", "自动替换为 ⟪IP_001⟫", false, func(r wd.BuiltInRulesConfig) bool { return r.IP }, func(r *wd.BuiltInRulesConfig) { r.IP = !r.IP })
					ruleRow("邮箱地址", "自动替换为 ⟪EMAIL_001⟫", false, func(r wd.BuiltInRulesConfig) bool { return r.Email }, func(r *wd.BuiltInRulesConfig) { r.Email = !r.Email })
					ruleRow("密钥 / Token / 数据库串", "仅脱敏为 ⟪SECRET_001⟫，严禁还原落盘", true, func(r wd.BuiltInRulesConfig) bool { return r.Secret }, func(r *wd.BuiltInRulesConfig) { r.Secret = !r.Secret })
				})

				// Right Card: Path & Image Protection + 3-Layer Defense Overview
				ui.Column().Style(
					s.Grow(10), s.MinWidth(0), s.AlignSelf(s.Stretch),
					s.Padding(18, 20), s.Gap(10), s.Radius(10),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
					s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				).Children(func() {
					ui.Row().Style(s.Height(26), s.Align(s.Center), s.Gap(7), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Icon(lucide.ShieldCheck()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
						ui.Text("路径与图片脱敏保护").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
					})
					ui.Text("在正文脱敏之外阻断文件路径、目录名及截图原始图片中的敏感信息泄漏。").
						Style(s.FontSize(12), s.TextColor(pal.inkMuted))

					ui.Row().Style(
						s.Padding(9, 0), s.Gap(12), s.Align(s.Center), s.AlignSelf(s.Stretch),
						s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border),
					).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("目录名与文件名同步脱敏").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary))
							ui.Text("避免客户名、项目代号通过路径泄漏给 Agent").Style(s.FontSize(11), s.TextColor(pal.inkMuted))
						})
						wdToggle(func() bool { return rulesMemo.Get().RedactPaths }, nil, func() {
							next := rulesMemo.Peek()
							next.RedactPaths = !next.RedactPaths
							_ = c.deps.Service.UpdateBuiltInRules(next)
						})
					})

					ui.Row().Style(
						s.Padding(9, 0), s.Gap(12), s.Align(s.Center), s.AlignSelf(s.Stretch),
						s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border),
					).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("MCP 仅返回图片脱敏 OCR 文本").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary))
							ui.Text("不下发原始图片二进制，杜绝截图隐私外泄").Style(s.FontSize(11), s.TextColor(pal.inkMuted))
						})
						wdToggle(func() bool { return rulesMemo.Get().ImageOCROnly }, nil, func() {
							next := rulesMemo.Peek()
							next.ImageOCROnly = !next.ImageOCROnly
							_ = c.deps.Service.UpdateBuiltInRules(next)
						})
					})

					ui.Box().Style(s.Grow(1))

					ui.Column().Style(
						s.Padding(12, 14), s.Gap(6), s.Radius(8),
						s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Text("三层串联脱敏顺序").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
						ui.Text("1. 全局脱敏词典（最高优先级，支持同实体词组前缀）").Style(s.FontSize(11), s.TextColor(pal.inkSecondary))
						ui.Text("2. 内置正则与表格列感知（手机号 / IP / 账号密码 / 密钥）").Style(s.FontSize(11), s.TextColor(pal.inkSecondary))
						ui.Text("3. 本地 AI 语义兜底（离线识别上下文人名、口令与地址）").Style(s.FontSize(11), s.TextColor(pal.inkSecondary))
					})
				})
			})
		})
	})
}

type dictTableRow struct {
	entry     wd.RedactionEntry
	groupSize int
}

func (c *controller) renderGlobalDictPanel(entriesMemo *ui.Memo[[]wd.RedactionEntry]) {
	suggestionsMemo := ui.NewMemoFunc(func() []wd.RedactionGroupSuggestion {
		_ = c.svcRev.Get()
		return c.deps.Service.AutoSuggestRedactionGroups()
	}, nil)

	filteredRowsMemo := ui.NewMemoFunc(func() []dictTableRow {
		entries := entriesMemo.Get()
		catFilter := c.dictCatFilter.Get()
		q := strings.ToLower(strings.TrimSpace(c.dictSearch.Get()))
		order := c.dictSort.Get()

		groupCounts := make(map[string]int, len(entries))
		for _, e := range entries {
			if e.GroupKey != "" {
				groupCounts[e.GroupKey]++
			}
		}

		rows := make([]dictTableRow, 0, len(entries))
		for _, e := range entries {
			if catFilter != "" && e.Category != catFilter {
				continue
			}
			if q != "" &&
				!strings.Contains(strings.ToLower(e.Plaintext), q) &&
				!strings.Contains(strings.ToLower(e.Token), q) &&
				!strings.Contains(strings.ToLower(e.GroupKey), q) {
				continue
			}
			rows = append(rows, dictTableRow{entry: e, groupSize: groupCounts[e.GroupKey]})
		}

		if order.Column != "" {
			sort.SliceStable(rows, func(i, j int) bool {
				a, b := rows[i].entry, rows[j].entry
				var less bool
				switch order.Column {
				case "plaintext":
					less = strings.ToLower(a.Plaintext) < strings.ToLower(b.Plaintext)
				case "category":
					less = wd.CategoryDisplayName(a.Category) < wd.CategoryDisplayName(b.Category)
				case "token":
					less = a.Token < b.Token
				case "hits":
					less = a.HitDocs < b.HitDocs
				default:
					return false
				}
				if order.Descending {
					return !less
				}
				return less
			})
		}
		return rows
	}, nil)

	validSelectedCountMemo := ui.NewMemo(func() int {
		entries := entriesMemo.Get()
		valid := make(map[string]bool, len(entries))
		for _, e := range entries {
			valid[e.ID] = true
		}
		n := 0
		for _, id := range c.dictSelectedIDs.Keys() {
			if valid[id] {
				n++
			}
		}
		return n
	})

	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
		s.Radius(10), s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
		s.Overflow(s.Clip), s.AlignSelf(s.Stretch),
	).Children(func() {
		// Filter & Action bar inside card
		ui.Column().Style(
			s.Padding(12, 18, 10, 18), s.Gap(9),
			s.Background(pal.canvas), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true), s.AlignSelf(s.Stretch)).Children(func() {
				ui.SearchField(c.dictSearch).Placeholder("搜索明文或令牌…").Style(s.Width(220), s.Height(26))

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
					item := item
					chipPill(item.l, func() bool { return c.dictCatFilter.Get() == item.c }, func() {
						c.dictCatFilter.Set(item.c)
					})
				}
			})

			// Auto-detected alias group suggestion banner
			hasSuggestions := ui.NewMemo(func() bool { return len(suggestionsMemo.Get()) > 0 })
			ui.Show(hasSuggestions, func() {
				ui.Row().Style(
					s.Padding(7, 11), s.Gap(8), s.Radius(6), s.Align(s.Center), s.Wrap(true),
					s.Background(pal.amberBg), s.BorderWidth(1), s.BorderColor(pal.amberBorder), s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Icon(lucide.Layers()).Style(s.Width(14), s.Height(14), s.TextColor(pal.amber))
					ui.Text(func() string {
						suggestions := suggestionsMemo.Get()
						if len(suggestions) == 0 {
							return ""
						}
						first := suggestions[0]
						sampleNames := make([]string, 0, min(len(first.Entries), 4))
						for i := 0; i < len(first.Entries) && i < 4; i++ {
							sampleNames = append(sampleNames, first.Entries[i].Plaintext)
						}
						sampleStr := strings.Join(sampleNames, " / ")
						if len(first.Entries) > 4 {
							sampleStr += " 等"
						}
						return fmt.Sprintf("发现 %d 组关联敏感词（%s），归为同组后共享实体前缀 %s，避免 AI 误判为不同对象", len(suggestions), sampleStr, first.BaseKey)
					}).Style(s.FontSize(12), s.TextColor(pal.amber), s.Grow(1), s.MinWidth(220))
					ui.Row().Style(
						s.Height(24), s.Padding(0, 10), s.Radius(4),
						s.Background(pal.amber), s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
					).OnClick(func() {
						suggestions := suggestionsMemo.Peek()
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
						c.dictSelectedIDs.Clear()
						c.showToast(fmt.Sprintf("已将 %d 组关联敏感词归入统一前缀", mergedGroups))
					}).Children(func() {
						ui.Text("一键归为同组").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.white), s.NoWrap(true))
					})
				})
			})

			// Multi-select merge action bar
			hasMulti := ui.NewMemo(func() bool { return validSelectedCountMemo.Get() >= 2 })
			ui.Show(hasMulti, func() {
				ui.Row().Style(
					s.Padding(7, 11), s.Gap(8), s.Radius(6), s.Align(s.Center), s.Wrap(true),
					s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder), s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Icon(lucide.Link2()).Style(s.Width(14), s.Height(14), s.TextColor(pal.accentText))
					ui.Text(func() string {
						return fmt.Sprintf("已勾选 %d 条敏感词，可合并为同一实体词组（共享主编号前缀）", validSelectedCountMemo.Get())
					}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.accentText), s.Grow(1), s.MinWidth(200))
					wdButton("合并为同组词条", true, func() {
						entries := entriesMemo.Peek()
						valid := make(map[string]bool, len(entries))
						for _, e := range entries {
							valid[e.ID] = true
						}
						var ids []string
						for _, id := range c.dictSelectedIDs.PeekKeys() {
							if valid[id] {
								ids = append(ids, id)
							}
						}
						if base, err := c.deps.Service.GroupRedactionEntries(ids, ""); err != nil {
							c.showToast(err.Error())
						} else {
							c.dictSelectedIDs.Clear()
							c.showToast(fmt.Sprintf("已合并为敏感词组 %s", base))
						}
					}, s.Height(24))
					wdButton("取消勾选", false, func() {
						c.dictSelectedIDs.Clear()
					}, s.Height(24))
				})
			})
		})

		// Virtualized Sortable ui.Table (replaces hand-rolled non-virtualized scroll table)
		hasRows := ui.NewMemo(func() bool { return len(filteredRowsMemo.Get()) > 0 })
		ui.Show(hasRows, func() {
			cols := []ui.TableColumn{
				{Title: "", ID: "sel", Width: 36, Fixed: true, Align: s.Center},
				{Title: "真实明文", ID: "plaintext", MinWidth: 160, Sortable: true},
				{Title: "分类", ID: "category", Width: 96, Sortable: true},
				{Title: "确定性令牌", ID: "token", Width: 164, Sortable: true},
				{Title: "覆盖回写策略", ID: "policy", Width: 136},
				{Title: "命中文档", ID: "hits", Width: 76, Sortable: true, Align: s.End},
				{Title: "操作", ID: "actions", Width: 124, Fixed: true},
			}

			ui.Table(filteredRowsMemo, func(r dictTableRow) string { return r.entry.ID }, cols, func(row dictTableRow, col int) {
				e := row.entry
				isSecret := !e.Rehydratable || e.Category == wd.CatSecret
				catFg, catBg, dotColor := categoryBadgeStyle(e.Category)
				grpSize := row.groupSize

				switch col {
				case 0:
					checked := func() bool { return c.dictSelectedIDs.Has(e.ID) }
					ui.Row().Style(
						s.Width(16), s.Height(16), s.Radius(3),
						s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
						s.Dynamic(func() s.Attr {
							if checked() {
								return s.Of(s.Background(pal.accent), s.BorderWidth(1), s.BorderColor(pal.accent))
							}
							return s.Of(s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.borderStrong))
						}),
					).OnClick(func() {
						c.dictSelectedIDs.Toggle(e.ID)
					}).Children(func() {
						ui.Show(checked, func() {
							ui.Icon(lucide.Check()).Style(s.Width(10), s.Height(10), s.TextColor(pal.white))
						})
					})
				case 1:
					ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(6), s.Align(s.Center)).Children(func() {
						if e.IsGroupAlias {
							ui.Box().Style(s.Width(10), s.NoShrink(true))
							ui.Text("↳").Style(s.FontSize(12), s.TextColor(pal.inkMuted), s.NoShrink(true))
						}
						ui.Text(e.Plaintext).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
						if !e.IsGroupAlias && grpSize > 1 {
							ui.Row().Style(
								s.Height(18), s.Padding(0, 6), s.Radius(4),
								s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder),
								s.Align(s.Center), s.NoShrink(true),
							).Children(func() {
								ui.Text(fmt.Sprintf("同组 %d", grpSize)).Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.accentText), s.NoWrap(true))
							})
						}
					})
				case 2:
					ui.Row().Style(s.Height(21), s.Padding(0, 7), s.Radius(4), s.Background(catBg), s.Align(s.Center)).Children(func() {
						ui.Text(wd.CategoryDisplayName(e.Category)).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(catFg), s.NoWrap(true))
					})
				case 3:
					tokBg, tokBd, tokFg := pal.subtle, pal.borderStrong, pal.inkPrimary
					if isSecret {
						tokBg, tokBd, tokFg = pal.crimsonBg, pal.crimsonBorder, pal.crimson
					} else if grpSize > 1 {
						tokBg, tokBd, tokFg = pal.amberBg, pal.amberBorder, pal.amber
					}
					ui.Row().Style(
						s.Height(22), s.Padding(0, 7), s.Gap(5), s.Radius(4),
						s.Background(tokBg), s.BorderWidth(1), s.BorderColor(tokBd), s.Align(s.Center),
					).Children(func() {
						if isSecret {
							ui.Icon(lucide.Lock()).Style(s.Width(10), s.Height(10), s.TextColor(pal.crimson))
						} else {
							ui.Box().Style(s.Width(5), s.Height(5), s.Radius(3), s.Background(dotColor))
						}
						ui.Text(e.Token).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(tokFg), s.NoWrap(true))
					})
				case 4:
					if isSecret {
						ui.Text("仅脱敏 · 禁止还原").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.crimson), s.NoWrap(true))
					} else {
						ui.Text("整文件覆盖自动还原").Style(s.FontSize(12), s.TextColor(pal.inkSecondary), s.NoWrap(true))
					}
				case 5:
					ui.Text(fmt.Sprintf("%d 份", e.HitDocs)).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.TextColor(pal.inkMuted), s.NoWrap(true))
				case 6:
					ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						if e.IsGroupAlias {
							ui.Row().Style(s.Padding(3, 5), s.Radius(4), s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.hover))).OnClick(func() {
								if updated, err := c.deps.Service.UngroupRedactionEntry(e.ID); err != nil {
									c.showToast(err.Error())
								} else {
									c.showToast("已拆出为独立令牌 " + updated.Token)
								}
							}).Children(func() {
								ui.Text("拆出").Style(s.FontSize(12), s.TextColor(pal.amber), s.NoWrap(true))
							})
						}
						ui.Row().Style(s.Padding(3, 5), s.Radius(4), s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.hover))).OnClick(func() {
							c.openEditDictModal(e)
						}).Children(func() {
							ui.Text("编辑").Style(s.FontSize(12), s.TextColor(pal.accentText), s.NoWrap(true))
						})
						ui.Row().Style(s.Padding(3, 5), s.Radius(4), s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.crimsonBg))).OnClick(func() {
							c.dictSelectedIDs.Delete(e.ID)
							_ = c.deps.Service.DeleteRedactionEntry(e.ID)
							c.showToast("已删除词条 " + e.Token)
						}).Children(func() {
							ui.Text("删除").Style(s.FontSize(12), s.TextColor(pal.crimson), s.NoWrap(true))
						})
					})
				}
			}).
				Sort(c.dictSort).
				RowHeight(40).
				RowLabel(func(r dictTableRow) string { return r.entry.Plaintext }).
				Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0))
		}, func() {
			ui.Column().Style(s.Padding(36, 20), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Grow(1), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Icon(lucide.Shield()).Style(s.Width(26), s.Height(26), s.TextColor(pal.borderStrong))
				ui.Text("暂无匹配的脱敏词条，点击右上角「+ 新增敏感词」开始保护敏感信息。").Style(s.FontSize(13), s.TextColor(pal.inkMuted))
			})
		})
	})
}

func clipRunesUI(str string, maxRunes int) string {
	r := []rune(strings.TrimSpace(str))
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes]) + "…"
}

func (c *controller) renderRedactionSandbox() {
	sandboxMemo := ui.NewMemoFunc(func() struct {
		red   wd.RedactResult
		rehyd wd.RehydrateResult
	} {
		_ = c.svcRev.Get()
		in := c.sandboxInput.Get()
		red := c.deps.Service.RedactText(in)
		rehyd := c.deps.Service.RehydrateText(red.RedactedText)
		return struct {
			red   wd.RedactResult
			rehyd wd.RehydrateResult
		}{red: red, rehyd: rehyd}
	}, nil)

	ui.Column().Style(
		s.Height(178), s.Padding(14, 18), s.Gap(10), s.Radius(10),
		s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
		s.AlignSelf(s.Stretch), s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Icon(lucide.FlaskConical()).Style(s.Width(14), s.Height(14), s.TextColor(pal.accent))
			ui.Text("实时双向脱敏与还原验证台").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
			ui.Row().Style(s.Height(20), s.Padding(0, 7), s.Radius(4), s.Background(pal.amberBg), s.BorderWidth(1), s.BorderColor(pal.amberBorder), s.Align(s.Center)).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("脱敏命中 %d 处", sandboxMemo.Get().red.HitCount)
				}).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.amber), s.NoWrap(true))
			})
			ui.Row().Style(s.Height(20), s.Padding(0, 7), s.Radius(4), s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder), s.Align(s.Center)).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("落盘可还原 %d 处", sandboxMemo.Get().rehyd.RestoredCount)
				}).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.accentText), s.NoWrap(true))
			})
			ui.Show(func() bool { return sandboxMemo.Get().rehyd.BlockedSecrets > 0 }, func() {
				ui.Row().Style(s.Height(20), s.Padding(0, 7), s.Radius(4), s.Background(pal.crimsonBg), s.BorderWidth(1), s.BorderColor(pal.crimsonBorder), s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						return fmt.Sprintf("已拦截高危密钥 %d 处", sandboxMemo.Get().rehyd.BlockedSecrets)
					}).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.crimson), s.NoWrap(true))
				})
			})
		})

		ui.Row().Style(s.Gap(12), s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Stretch), s.AlignSelf(s.Stretch)).Children(func() {
			// Col 1: Original Input
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Height(s.Fill), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Text("① 本地原文输入（可任意编辑测试）").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.inkMuted))
				ui.TextArea(c.sandboxInput).Style(s.FontSize(12), s.Grow(1), s.Height(s.Fill), s.AlignSelf(s.Stretch))
			})

			// Col 2: Agent Redacted Output
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Height(s.Fill), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Text("② Agent 实际读取（自动脱敏）").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.inkMuted))
				ui.ScrollView().Style(
					s.Grow(1), s.Height(s.Fill), s.AlignSelf(s.Stretch),
					s.Radius(6), s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border),
				).Children(func() {
					ui.Column().Style(s.Padding(8, 10), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Dynamic(func() {
							c.renderSandboxTokens(sandboxMemo.Get().red.RedactedText)
						})
					})
				})
			})

			// Col 3: Restored on Local Overwrite
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Height(s.Fill), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Text("③ AI 整文件覆盖落盘（本地自动还原）").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.inkMuted))
				ui.ScrollView().Style(
					s.Grow(1), s.Height(s.Fill), s.AlignSelf(s.Stretch),
					s.Radius(6), s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border),
				).Children(func() {
					ui.Column().Style(s.Padding(8, 10), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Text(func() string { return sandboxMemo.Get().rehyd.RestoredText }).
							Style(s.FontSize(12), s.LineHeight(1.55), s.TextColor(pal.inkPrimary))
					})
				})
			})
		})
	})
}

func (c *controller) renderSandboxTokens(redacted string) {
	segs := splitTokenSegments(redacted)
	ui.Row().Style(s.Gap(3), s.Wrap(true), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
		for _, seg := range segs {
			if !seg.isToken {
				if seg.text != "" {
					ui.Text(seg.text).Style(s.FontSize(12), s.LineHeight(1.55), s.TextColor(pal.inkPrimary))
				}
				continue
			}
			isSecret := strings.HasPrefix(seg.text, "⟪SECRET_")
			bg, bd, fg := pal.subtle, pal.borderStrong, pal.inkPrimary
			if isSecret {
				bg, bd, fg = pal.crimsonBg, pal.crimsonBorder, pal.crimson
			}
			ui.Row().Style(s.Height(20), s.Padding(0, 6), s.Radius(4), s.Background(bg), s.BorderWidth(1), s.BorderColor(bd), s.Align(s.Center)).Children(func() {
				ui.Text(seg.text).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
			})
		}
	})
}

func (c *controller) renderLocalModelCard() {
	if c.deps.Service == nil {
		return
	}
	lmMemo := ui.NewMemoFunc(func() struct {
		st  wd.LocalModelStatus
		cfg wd.LocalModelConfig
	} {
		_ = c.svcRev.Get()
		return struct {
			st  wd.LocalModelStatus
			cfg wd.LocalModelConfig
		}{
			st:  c.deps.Service.LocalModelStatus(),
			cfg: c.deps.Service.LocalModelConfig(),
		}
	}, nil)

	ui.Column().Style(
		s.Padding(18, 20), s.Gap(12), s.Radius(10),
		s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
		s.AlignSelf(s.Stretch),
	).Children(func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Wrap(true), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Row().Style(
				s.Width(30), s.Height(30), s.Radius(8),
				s.Background(pal.amberBg), s.BorderWidth(1), s.BorderColor(pal.amberBorder),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			).Children(func() {
				ui.Icon(lucide.Sparkles()).Style(s.Width(15), s.Height(15), s.TextColor(pal.amber))
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text("本地语义脱敏模型").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
					ui.Row().Style(
						s.Height(20), s.Padding(0, 8), s.Radius(4),
						s.Background(pal.amberBg), s.BorderWidth(1), s.BorderColor(pal.amberBorder),
						s.Align(s.Center), s.NoShrink(true),
					).Children(func() {
						ui.Text("AstrLink Guard").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.amber), s.NoWrap(true))
					})
				})
				ui.Text("39 MB 离线中英文小模型（Apache-2.0）。开启实时兜底后在线拦截人名/口令/地址/账号，不自动入词库；关闭实时后仍可用「AI 扫描敏感词」手动筛选。").
					Style(s.FontSize(11.5), s.TextColor(pal.inkMuted))
			})
		})

		// Install / Download status bar
		ui.Column().Style(
			s.Padding(12, 14), s.Gap(8), s.Radius(8),
			s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
		).Children(func() {
			ui.Dynamic(func() {
				st := lmMemo.Get().st
				if st.Downloading {
					c.renderLocalModelProgressBlock(st, 420)
					return
				}
				if st.Ready {
					sizeStr := "39 MB"
					if st.ModelSizeBytes > 0 {
						sizeStr = wd.FormatBytes(st.ModelSizeBytes)
					}
					statusTxt := fmt.Sprintf("模型已就绪（%s · 离线本地）", sizeStr)
					if st.RuntimeVersion != "" {
						statusTxt = fmt.Sprintf("已就绪（%s · 推理引擎 %s）", sizeStr, st.RuntimeVersion)
					}
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(pal.statusDot), s.NoShrink(true))
						ui.Text(statusTxt).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.MinWidth(180), s.NoWrap(true), s.Ellipsis("…"))
						wdButton("扫描验证台文本", false, func() {
							c.openSmartScanForText("验证台测试文本", c.sandboxInput.Peek())
						}, s.Height(26))
						ui.Row().Style(
							s.Height(26), s.Padding(0, 10), s.Radius(6),
							s.BorderWidth(1), s.BorderColor(pal.crimsonBorder), s.Background(pal.crimsonBg),
							s.Align(s.Center), s.Cursor(s.CursorPointer),
						).OnClick(func() {
							if err := c.deps.Service.DeleteLocalModel(); err != nil {
								c.showToast("删除模型失败：" + err.Error())
							} else {
								c.showToast("已删除本地 AstrLink Guard 模型")
							}
						}).Children(func() {
							ui.Text("删除模型").Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(pal.crimson), s.NoWrap(true))
						})
					})
					return
				}

				ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Wrap(true), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(2)).Children(func() {
						if st.ModelInstalled && !st.RuntimeInstalled {
							ui.Text("权重已就绪，缺少推理引擎（点击下载自动补齐）").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.amber))
						} else {
							ui.Text("尚未下载模型（按需下载，不占安装包体积）").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkSecondary))
						}
						if st.LastError != "" {
							ui.Text(st.LastError).Style(s.FontSize(11), s.TextColor(pal.crimson))
						}
					})
					wdButton("下载模型 (39 MB)", true, func() {
						if err := c.deps.Service.DownloadLocalModel(); err != nil {
							c.showToast(err.Error())
						}
					}, s.Height(28))
					wdButton("导入本地目录", false, func() {
						c.pickAndImportLocalModelDir()
					}, s.Height(28))
				})
			})
		})

		// Real-time fallback switch row
		ui.Row().Style(
			s.Padding(10, 0, 0, 0), s.Gap(12), s.Align(s.Center), s.AlignSelf(s.Stretch),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border),
		).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text("开启实时兜底脱敏").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true))
				ui.Text("文档脱敏视图与 MCP 读取时，在词典和正则规则之外自动由本地模型语义兜底识别").Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
			})
			wdToggle(
				func() bool { return lmMemo.Get().cfg.Enabled },
				func() bool {
					lm := lmMemo.Get()
					return !lm.st.Ready && !lm.cfg.Enabled
				},
				func() {
					lm := lmMemo.Peek()
					if !lm.st.Ready && !lm.cfg.Enabled {
						c.showToast("请先点击上方「下载模型 (39 MB)」后再开启实时兜底")
						return
					}
					next := lm.cfg
					next.Enabled = !next.Enabled
					_ = c.deps.Service.UpdateLocalModelConfig(next)
					if next.Enabled {
						c.showToast("已开启 AstrLink Guard 实时兜底脱敏")
					} else {
						c.showToast("已关闭实时兜底并释放模型内存")
					}
				},
			)
		})

		// Confidence threshold row
		ui.Row().Style(
			s.Padding(10, 0, 0, 0), s.Gap(12), s.Align(s.Center), s.Wrap(true),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
		).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(2)).Children(func() {
				ui.Text("置信度阈值").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary))
				ui.Text(func() string {
					return fmt.Sprintf("当前阈值 %.2f · 数值越高误判越少，数值越低覆盖越广", lmMemo.Get().cfg.Threshold)
				}).Style(s.FontSize(11), s.TextColor(pal.inkMuted))
			})
			ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				for _, th := range []float64{0.65, 0.75, 0.80, 0.85, 0.90} {
					th := th
					lbl := fmt.Sprintf("%.2f", th)
					chipPill(lbl, func() bool {
						return math.Abs(lmMemo.Get().cfg.Threshold-th) < 0.015
					}, func() {
						next := lmMemo.Peek().cfg
						next.Threshold = th
						_ = c.deps.Service.UpdateLocalModelConfig(next)
					})
				}
			})
		})
	})
}
