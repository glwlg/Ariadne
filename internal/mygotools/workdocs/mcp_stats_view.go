package workdocsui

import (
	"fmt"
	"math"
	"strings"

	"fancun/internal/mygoui"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
)

func (c *controller) renderMCPStatsTab(ctx *ui.Context, st wd.MCPStatus, cfg wd.MCPConfig) {
	if c.mcpStatsRange == "" {
		c.mcpStatsRange = "7d"
	}
	an := c.deps.Service.Analytics(c.mcpStatsRange)

	ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Background(pal.listBg).Children(func() {
		ui.Column(ctx).Padding(22, 28, 28, 28).Gap(18).AlignSelf(ui.Stretch).Children(func() {
			// 1. Page Header + Time-Range Segmented Control
			ui.Row(ctx).Gap(12).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
				ui.Column(ctx).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Text(ctx, "统计概览").FontSize(19).FontWeight(700).TextColor(pal.inkPrimary)
					ui.Text(ctx, "实时汇聚 AI 读写调用、隐私脱敏拦截与工作文档库资产分布").FontSize(12).TextColor(pal.inkMuted)
				})

				// Segmented range switcher
				ui.Row(ctx).
					Padding(3).Gap(2).Radius(7).
					Background(pal.chrome).Border(1, pal.border).Shrink(0).
					Children(func() {
						ranges := []struct {
							id    string
							label string
						}{
							{"today", "今日"},
							{"7d", "近 7 天"},
							{"all", "全部"},
						}
						for _, rg := range ranges {
							active := c.mcpStatsRange == rg.id
							btn := ui.Row(ctx.Key("st-rng-"+rg.id)).
								Height(24).Padding(0, 11).Radius(5).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							if active {
								btn.Background(pal.canvas).Border(1, pal.border)
							} else if btn.Hovered() {
								btn.Background(pal.hover)
							}
							btn.Children(func() {
								fg := pal.inkSecondary
								fw := 500
								if active {
									fg = pal.accentText
									fw = 600
								}
								ui.Text(ctx, rg.label).FontSize(12).FontWeight(fw).TextColor(fg).SingleLine()
							})
							if btn.Clicked() {
								c.mcpStatsRange = rg.id
								c.invalidate()
							}
						}
					})
			})

			// 2. Hero 4-KPI Row (strictly stretched equal-height cards)
			ui.Row(ctx).Gap(14).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
				c.renderStatsKPICard(
					ctx, "kpi-calls", "AI 读取与检索",
					formatCompactInt(an.ReadCalls),
					fmt.Sprintf("总调用 %d 次 · 检索 %d 次", an.TotalCalls, an.SearchCalls),
					lucide.BookOpen(), pal.accent, pal.accentBg, pal.accentBorder,
				)
				c.renderStatsKPICard(
					ctx, "kpi-redact", "拦截敏感实体",
					formatCompactInt(an.RedactedEntities),
					fmt.Sprintf("拦截率 100%% · 拒访隔离 %d 次", an.DeniedCalls),
					lucide.ShieldCheck(), ui.RGB(0x0F, 0x76, 0x6E), ui.RGB(0xEC, 0xFD, 0xF5), ui.RGB(0xA7, 0xF3, 0xD0),
				)
				c.renderStatsKPICard(
					ctx, "kpi-overwrite", "整文件覆盖",
					formatCompactInt(an.OverwriteCalls),
					fmt.Sprintf("本地快照 %d 份 · 还原 %d 处", an.SnapshotCount, an.RestoredEntities),
					lucide.FileDiff(), ui.RGB(0x25, 0x63, 0xEB), ui.RGB(0xEF, 0xF6, 0xFF), ui.RGB(0xBF, 0xDB, 0xFE),
				)
				c.renderStatsKPICard(
					ctx, "kpi-docs", "已索引文档资产",
					formatCompactInt(an.TotalDocs),
					fmt.Sprintf("总容量 %s · 词典 %d 条", wd.FormatBytes(an.TotalBytes), an.DictCount),
					lucide.Files(), ui.RGB(0x7C, 0x3A, 0xED), ui.RGB(0xF5, 0xF3, 0xFF), ui.RGB(0xDD, 0xD6, 0xFE),
				)
			})

			// 3. Row 2: 7-Day Trend Bar Chart (left) + MCP Tool Distribution (right)
			ui.Row(ctx).Gap(16).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
				c.renderStats7DayChartCard(ctx, an.Daily7)
				c.renderStatsToolDistCard(ctx, an.Tools, an.TotalCalls)
			})

			// 4. Row 3: Document Library Composition (left) + Active Clients & Top Docs (right)
			ui.Row(ctx).Gap(16).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
				c.renderStatsLibraryCard(ctx, an)
				c.renderStatsClientsAndTopDocsCard(ctx, an, st, cfg)
			})
		})
	})
}

func (c *controller) renderStatsKPICard(
	ctx *ui.Context,
	key, title, value, subtitle string,
	icon *ui.SVG,
	iconFg, iconBg, iconBd ui.Color,
) {
	ui.Column(ctx.Key(key)).
		Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Padding(16, 18).Gap(10).Radius(10).
		Background(pal.canvas).Border(1, pal.border).
		Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
		Children(func() {
			ui.Row(ctx).AlignItems(ui.Center).Gap(8).AlignSelf(ui.Stretch).Children(func() {
				ui.Text(ctx, title).FontSize(12).FontWeight(500).TextColor(pal.inkSecondary).Grow(1).SingleLine()
				ui.Row(ctx).Size(30, 30).Radius(8).Background(iconBg).Border(1, iconBd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
					ui.Icon(ctx, icon).Size(15, 15).TextColor(iconFg)
				})
			})
			ui.Text(ctx, value).Font(mygoui.MonoFont).FontSize(26).FontWeight(700).TextColor(pal.inkPrimary).SingleLine()
			ui.Text(ctx, subtitle).FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
		})
}

func (c *controller) renderStats7DayChartCard(ctx *ui.Context, days []wd.AnalyticsDayBucket) {
	maxCalls := 1
	maxRedact := 1
	total7Calls := 0
	total7Redact := 0
	for _, d := range days {
		total7Calls += d.Calls
		total7Redact += d.Redacted
		if d.Calls > maxCalls {
			maxCalls = d.Calls
		}
		if d.Redacted > maxRedact {
			maxRedact = d.Redacted
		}
	}

	callColor := pal.accent
	redactColor := ui.RGB(0x0F, 0x76, 0x6E) // crisp deep teal

	ui.Column(ctx.Key("stats-7d-card")).
		Grow(13).MinWidth(0).AlignSelf(ui.Stretch).Padding(18, 20).Gap(14).Radius(10).
		Background(pal.canvas).Border(1, pal.border).
		Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
		Children(func() {
			// Header + Legend
			ui.Row(ctx).Gap(10).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
				ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(ctx, "近 7 天调用与脱敏趋势").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary)
					ui.Text(ctx, fmt.Sprintf("累计 %d 次调用 · 累计拦截 %d 处敏感实体", total7Calls, total7Redact)).
						FontSize(11).TextColor(pal.inkMuted)
				})
				ui.Row(ctx).Gap(12).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Row(ctx).Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Box(ctx).Size(8, 8).Radius(2).Background(callColor)
						ui.Text(ctx, "调用次数").FontSize(11).TextColor(pal.inkSecondary).SingleLine()
					})
					ui.Row(ctx).Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Box(ctx).Size(8, 8).Radius(2).Background(redactColor)
						ui.Text(ctx, "脱敏实体").FontSize(11).TextColor(pal.inkSecondary).SingleLine()
					})
				})
			})

			// Chart Plot Area
			const barMaxH = float32(118)
			ui.Column(ctx).Grow(1).Justify(ui.End).Gap(8).AlignSelf(ui.Stretch).Children(func() {
				ui.Row(ctx).
					Height(barMaxH+24).
					Padding(4, 6, 0, 6).
					Gap(10).
					AlignItems(ui.End).
					BorderWidth(0, 0, 1, 0).BorderColor(pal.border).
					AlignSelf(ui.Stretch).
					Children(func() {
						for i, d := range days {
							callH := float32(4)
							if d.Calls > 0 {
								callH = float32(math.Round(float64(d.Calls) / float64(maxCalls) * float64(barMaxH)))
								if callH < 10 {
									callH = 10
								}
							}
							redH := float32(4)
							if d.Redacted > 0 {
								redH = float32(math.Round(float64(d.Redacted) / float64(maxRedact) * float64(barMaxH)))
								if redH < 10 {
									redH = 10
								}
							}

							ui.Column(ctx.Key(fmt.Sprintf("d7-%d", i))).
								Grow(1).MinWidth(0).AlignItems(ui.Center).Justify(ui.End).FillHeight().
								Children(func() {
									ui.Row(ctx).Gap(5).AlignItems(ui.End).Justify(ui.Center).Children(func() {
										// Calls bar
										ui.Column(ctx).Gap(3).AlignItems(ui.Center).Justify(ui.End).Children(func() {
											if d.Calls > 0 {
												ui.Text(ctx, fmt.Sprintf("%d", d.Calls)).Font(mygoui.MonoFont).FontSize(10).FontWeight(600).TextColor(callColor).SingleLine()
											}
											bg := pal.subtle
											if d.Calls > 0 {
												bg = callColor
											}
											ui.Box(ctx).Width(16).Height(callH).Radius(4, 4, 0, 0).Background(bg)
										})
										// Redacted entities bar
										ui.Column(ctx).Gap(3).AlignItems(ui.Center).Justify(ui.End).Children(func() {
											if d.Redacted > 0 {
												ui.Text(ctx, fmt.Sprintf("%d", d.Redacted)).Font(mygoui.MonoFont).FontSize(10).FontWeight(600).TextColor(redactColor).SingleLine()
											}
											bg := pal.subtle
											if d.Redacted > 0 {
												bg = redactColor
											}
											ui.Box(ctx).Width(16).Height(redH).Radius(4, 4, 0, 0).Background(bg)
										})
									})
								})
						}
					})

				// Date labels row
				ui.Row(ctx).Padding(0, 6).Gap(10).AlignSelf(ui.Stretch).Children(func() {
					for i, d := range days {
						isToday := i == len(days)-1
						fg := pal.inkMuted
						fw := 400
						if isToday {
							fg = pal.inkPrimary
							fw = 600
						}
						ui.Row(ctx).Grow(1).Justify(ui.Center).Children(func() {
							ui.Text(ctx, d.DateLabel).Font(mygoui.MonoFont).FontSize(11).FontWeight(fw).TextColor(fg).SingleLine()
						})
					}
				})
			})
		})
}

func (c *controller) renderStatsToolDistCard(ctx *ui.Context, tools []wd.AnalyticsToolStat, totalCalls int) {
	ui.Column(ctx.Key("stats-tools-card")).
		Grow(10).MinWidth(0).AlignSelf(ui.Stretch).Padding(18, 20).Gap(12).Radius(10).
		Background(pal.canvas).Border(1, pal.border).
		Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
		Children(func() {
			ui.Row(ctx).AlignItems(ui.Center).Gap(8).AlignSelf(ui.Stretch).Children(func() {
				ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(ctx, "MCP 工具调用分布").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary)
					ui.Text(ctx, "按所选时段统计各接口调用频次与脱敏占比").FontSize(11).TextColor(pal.inkMuted)
				})
				if totalCalls > 0 {
					ui.Row(ctx).Height(22).Padding(0, 8).Radius(5).Background(pal.subtle).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(ctx, fmt.Sprintf("%d 次", totalCalls)).Font(mygoui.MonoFont).FontSize(11).FontWeight(600).TextColor(pal.inkSecondary).SingleLine()
					})
				}
			})

			if len(tools) == 0 {
				ui.Column(ctx).Grow(1).MinHeight(140).AlignItems(ui.Center).Justify(ui.Center).Gap(6).AlignSelf(ui.Stretch).Children(func() {
					ui.Icon(ctx, lucide.BarChart3()).Size(24, 24).TextColor(pal.borderStrong)
					ui.Text(ctx, "当前时段暂无 MCP 调用记录").FontSize(12).TextColor(pal.inkMuted)
				})
				return
			}

			maxCnt := tools[0].Count
			if maxCnt < 1 {
				maxCnt = 1
			}
			limit := len(tools)
			if limit > 6 {
				limit = 6
			}
			ui.Column(ctx).Gap(10).AlignSelf(ui.Stretch).Children(func() {
				for i := 0; i < limit; i++ {
					t := tools[i]
					pct := 0
					if totalCalls > 0 {
						pct = int(math.Round(float64(t.Count) * 100.0 / float64(totalCalls)))
					}
					ratio := float32(t.Count) / float32(maxCnt)
					barColor := pal.accent
					if t.Tool == "docs_overwrite_file" {
						barColor = ui.RGB(0x25, 0x63, 0xEB)
					} else if t.Tool == "docs_search" {
						barColor = ui.RGB(0x0F, 0x76, 0x6E)
					}

					ui.Column(ctx.Key("tbar-"+t.Tool)).Gap(4).AlignSelf(ui.Stretch).Children(func() {
						ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, t.Label).FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
							ui.Text(ctx, t.Tool).Font(mygoui.MonoFont).FontSize(10).TextColor(pal.inkMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if t.Redacted > 0 {
								ui.Text(ctx, fmt.Sprintf("脱敏 %d", t.Redacted)).FontSize(10).TextColor(pal.amber).SingleLine().Shrink(0)
							}
							ui.Text(ctx, fmt.Sprintf("%d (%d%%)", t.Count, pct)).Font(mygoui.MonoFont).FontSize(11).FontWeight(600).TextColor(pal.inkSecondary).SingleLine().Shrink(0)
						})
						// Proportional track
						fillGrow := ratio * 100
						if fillGrow < 4 {
							fillGrow = 4
						}
						remGrow := 100 - fillGrow
						if remGrow < 0 {
							remGrow = 0
						}
						ui.Row(ctx).Height(7).Radius(4).Background(pal.subtle).Clip().AlignSelf(ui.Stretch).Children(func() {
							ui.Box(ctx).Grow(fillGrow).FillHeight().Radius(4).Background(barColor)
							if remGrow > 0 {
								ui.Box(ctx).Grow(remGrow).FillHeight()
							}
						})
					})
				}
			})
		})
}

func kindChartColor(kind wd.DocKind) ui.Color {
	switch kind {
	case wd.KindWord:
		return ui.RGB(0x25, 0x63, 0xEB) // royal blue
	case wd.KindExcel, wd.KindTable:
		return ui.RGB(0x05, 0x96, 0x69) // emerald
	case wd.KindPPT:
		return ui.RGB(0xEA, 0x58, 0x0C) // burnt orange
	case wd.KindPDF:
		return ui.RGB(0xDC, 0x26, 0x26) // crimson
	case wd.KindMarkdown:
		return ui.RGB(0x7C, 0x3A, 0xED) // violet
	case wd.KindImage:
		return ui.RGB(0x0D, 0x94, 0x88) // teal
	case wd.KindDiagram:
		return ui.RGB(0xD9, 0x77, 0x06) // amber
	case wd.KindHTML:
		return ui.RGB(0x02, 0x84, 0xC7) // sky
	case wd.KindText:
		return ui.RGB(0x64, 0x74, 0x8B) // slate
	default:
		return ui.RGB(0xA8, 0xA2, 0x9E) // warm stone
	}
}

func (c *controller) renderStatsLibraryCard(ctx *ui.Context, an wd.AnalyticsSummary) {
	ui.Column(ctx.Key("stats-lib-card")).
		Grow(12).MinWidth(0).AlignSelf(ui.Stretch).Padding(18, 20).Gap(14).Radius(10).
		Background(pal.canvas).Border(1, pal.border).
		Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
		Children(func() {
			ui.Row(ctx).AlignItems(ui.Center).Gap(8).AlignSelf(ui.Stretch).Children(func() {
				ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(ctx, "工作文档库资产构成").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary)
					ui.Text(ctx, fmt.Sprintf("共 %s 份文档 · 总计 %s", formatCompactInt(an.TotalDocs), wd.FormatBytes(an.TotalBytes))).
						FontSize(11).TextColor(pal.inkMuted)
				})
			})

			if len(an.Kinds) == 0 || an.TotalDocs == 0 {
				ui.Column(ctx).Grow(1).MinHeight(120).AlignItems(ui.Center).Justify(ui.Center).Gap(6).AlignSelf(ui.Stretch).Children(func() {
					ui.Icon(ctx, lucide.Files()).Size(24, 24).TextColor(pal.borderStrong)
					ui.Text(ctx, "挂载工作区后将展示文档类型与容量分布").FontSize(12).TextColor(pal.inkMuted)
				})
				return
			}

			// Stacked proportional composition bar
			ui.Row(ctx).Height(12).Gap(2).Radius(6).Background(pal.subtle).Clip().AlignSelf(ui.Stretch).Children(func() {
				for idx, ks := range an.Kinds {
					if ks.Count <= 0 {
						continue
					}
					w := float32(ks.Count) * 100 / float32(an.TotalDocs)
					if w < 1.2 {
						w = 1.2
					}
					ui.Box(ctx.Key(fmt.Sprintf("kseg-%d", idx))).Grow(w).FillHeight().Background(kindChartColor(ks.Kind))
				}
			})

			// 2-column legend grid (up to 8 top kinds)
			limit := len(an.Kinds)
			if limit > 8 {
				limit = 8
			}
			ui.Column(ctx).Gap(8).AlignSelf(ui.Stretch).Children(func() {
				for i := 0; i < limit; i += 2 {
					ui.Row(ctx).Gap(10).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
						for j := i; j < i+2; j++ {
							if j >= limit {
								ui.Box(ctx).Grow(1).MinWidth(0)
								continue
							}
							ks := an.Kinds[j]
							pct := float64(ks.Count) * 100.0 / float64(an.TotalDocs)
							ui.Row(ctx.Key("kl-"+string(ks.Kind))).
								Grow(1).MinWidth(0).Padding(8, 10).Gap(8).Radius(7).
								Background(pal.listBg).Border(1, pal.border).AlignItems(ui.Center).
								Children(func() {
									ui.Box(ctx).Size(9, 9).Radius(3).Background(kindChartColor(ks.Kind)).Shrink(0)
									ui.Column(ctx).Grow(1).MinWidth(0).Gap(1).Children(func() {
										ui.Text(ctx, ks.Label).FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).SingleLine().Ellipsis("…")
										ui.Text(ctx, fmt.Sprintf("%s · %.1f%%", wd.FormatBytes(ks.TotalBytes), pct)).FontSize(10).TextColor(pal.inkMuted).SingleLine()
									})
									ui.Text(ctx, fmt.Sprintf("%d", ks.Count)).Font(mygoui.MonoFont).FontSize(13).FontWeight(600).TextColor(pal.inkPrimary).SingleLine().Shrink(0)
								})
						}
					})
				}
			})

			ui.Box(ctx).Grow(1)

			// Bottom sync / OCR / security posture pills
			ui.Row(ctx).
				Padding(10, 0, 0, 0).Gap(8).Wrap().AlignItems(ui.Center).
				BorderWidth(1, 0, 0, 0).BorderColor(pal.border).AlignSelf(ui.Stretch).
				Children(func() {
					posturePill := func(label string, accent bool) {
						bg, fg := pal.subtle, pal.inkSecondary
						if accent {
							bg, fg = pal.crimsonBg, pal.crimson
						}
						ui.Row(ctx).Height(21).Padding(0, 8).Radius(4).Background(bg).AlignItems(ui.Center).Children(func() {
							ui.Text(ctx, label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
						})
					}
					posturePill(fmt.Sprintf("本地已同步 %d", an.LocalDocs), false)
					if an.CloudOnlyDocs > 0 {
						posturePill(fmt.Sprintf("云端占位 %d", an.CloudOnlyDocs), false)
					}
					posturePill(fmt.Sprintf("OCR 已索引 %d", an.OCRIndexedDocs), false)
					posturePill(fmt.Sprintf("禁止 AI 目录 %d", an.DeniedDirCount), an.DeniedDirCount > 0)
				})
		})
}

func (c *controller) renderStatsClientsAndTopDocsCard(ctx *ui.Context, an wd.AnalyticsSummary, st wd.MCPStatus, cfg wd.MCPConfig) {
	ui.Column(ctx.Key("stats-clients-docs")).
		Grow(11).MinWidth(0).AlignSelf(ui.Stretch).Padding(18, 20).Gap(14).Radius(10).
		Background(pal.canvas).Border(1, pal.border).
		Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
		Children(func() {
			// Section A: Active MCP Clients
			ui.Column(ctx).Gap(8).AlignSelf(ui.Stretch).Children(func() {
				ui.Row(ctx).AlignItems(ui.Center).Gap(6).AlignSelf(ui.Stretch).Children(func() {
					ui.Icon(ctx, lucide.Laptop()).Size(14, 14).TextColor(pal.accent)
					ui.Text(ctx, "活跃接入客户端").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1)
					if len(an.Clients) > 0 {
						ui.Text(ctx, fmt.Sprintf("%d 个客户端", len(an.Clients))).FontSize(11).TextColor(pal.inkMuted).SingleLine()
					}
				})

				if len(an.Clients) == 0 {
					ui.Row(ctx).Padding(12, 12).Radius(7).Background(pal.listBg).Border(1, pal.border).AlignItems(ui.Center).Gap(8).AlignSelf(ui.Stretch).Children(func() {
						ui.Text(ctx, "暂无客户端调用记录，可前往「Agent 接入」一键接入常用 AI Agent。").FontSize(12).TextColor(pal.inkMuted).Grow(1)
						if obsidianButton(ctx.Key("st-go-connect"), "去接入 →", false).Height(24).Clicked() {
							c.settingsTab = settingsTabConnect
							c.invalidate()
						}
					})
				} else {
					limit := len(an.Clients)
					if limit > 4 {
						limit = 4
					}
					for i := 0; i < limit; i++ {
						cl := an.Clients[i]
						ui.Row(ctx.Key(fmt.Sprintf("cl-%d", i))).
							Padding(8, 10).Gap(8).Radius(7).
							Background(pal.listBg).Border(1, pal.border).
							AlignItems(ui.Center).AlignSelf(ui.Stretch).
							Children(func() {
								ui.Box(ctx).Size(7, 7).Radius(4).Background(pal.statusDot).Shrink(0)
								ui.Column(ctx).Grow(1).MinWidth(0).Gap(1).Children(func() {
									ui.Text(ctx, cl.ClientName).FontSize(12).FontWeight(600).TextColor(pal.inkPrimary).SingleLine().Ellipsis("…")
									ui.Text(ctx, "最近活跃 "+formatAuditTime(cl.LastSeen)).Font(mygoui.MonoFont).FontSize(10).TextColor(pal.inkMuted).SingleLine()
								})
								if cl.Redacted > 0 {
									ui.Row(ctx).Height(20).Padding(0, 6).Radius(4).Background(pal.amberBg).AlignItems(ui.Center).Shrink(0).Children(func() {
										ui.Text(ctx, fmt.Sprintf("脱敏 %d", cl.Redacted)).FontSize(10).FontWeight(500).TextColor(pal.amber).SingleLine()
									})
								}
								ui.Row(ctx).Height(20).Padding(0, 7).Radius(4).Background(pal.canvas).Border(1, pal.border).AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Text(ctx, fmt.Sprintf("%d 次", cl.Calls)).Font(mygoui.MonoFont).FontSize(11).FontWeight(600).TextColor(pal.inkPrimary).SingleLine()
								})
							})
					}
				}
			})

			// Divider
			ui.Box(ctx).Height(1).Background(pal.border).AlignSelf(ui.Stretch)

			// Section B: Top AI-Read Documents
			ui.Column(ctx).Gap(8).AlignSelf(ui.Stretch).Children(func() {
				ui.Row(ctx).AlignItems(ui.Center).Gap(6).AlignSelf(ui.Stretch).Children(func() {
					ui.Icon(ctx, lucide.TrendingUp()).Size(14, 14).TextColor(pal.accent)
					ui.Text(ctx, "AI 最常读取文档").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1)
					if len(an.TopReadDocs) > 0 {
						ui.Text(ctx, "点击直达文档").FontSize(11).TextColor(pal.inkMuted).SingleLine()
					}
				})

				if len(an.TopReadDocs) == 0 {
					ui.Text(ctx, "AI 通过 docs_read 读取文档后，热门引用文档将自动展示于此。").
						FontSize(12).TextColor(pal.inkMuted).Padding(6, 0)
				} else {
					limit := len(an.TopReadDocs)
					if limit > 5 {
						limit = 5
					}
					for i := 0; i < limit; i++ {
						d := an.TopReadDocs[i]
						row := ui.Row(ctx.Key("topdoc-"+d.DocID)).
							Padding(7, 10).Gap(8).Radius(7).
							Background(pal.listBg).Border(1, pal.border).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).AlignSelf(ui.Stretch)
						if row.Hovered() {
							row.Background(pal.hover).BorderColor(pal.accentBorder)
						}
						row.Children(func() {
							ui.Box(ctx).Size(8, 8).Radius(2).Background(kindChartColor(d.Kind)).Shrink(0)
							ui.Column(ctx).Grow(1).MinWidth(0).Gap(1).Children(func() {
								ui.Text(ctx, d.Name).FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).SingleLine().Ellipsis("…")
								ui.Text(ctx, d.RelPath).FontSize(10).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
							})
							ui.Row(ctx).Height(20).Padding(0, 7).Radius(4).Background(pal.accentBg).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Text(ctx, fmt.Sprintf("×%d", d.MCPReadCount)).Font(mygoui.MonoFont).FontSize(11).FontWeight(600).TextColor(pal.accentText).SingleLine()
							})
						})
						if row.Clicked() {
							c.page = pageWorkspace
							c.openDocInTab(d.DocID)
							c.invalidate()
						}
					}
				}
			})
		})
}

func formatCompactInt(n int) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var out strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		out.WriteString(s[:rem])
		if len(s) > rem {
			out.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			out.WriteByte(',')
		}
		out.WriteString(s[i : i+3])
	}
	return out.String()
}
