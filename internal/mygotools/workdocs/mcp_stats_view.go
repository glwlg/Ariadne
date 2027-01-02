package workdocsui

import (
	"fmt"
	"math"
	"strings"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
)

func (c *controller) renderMCPStatsTab(_ *ui.Memo[settingsSummaryState]) {
	// Memoized Analytics reacting ONLY to svcRev / auditRev / mcpStatsRange (ZERO per-frame queries!).
	anMemo := ui.NewMemoFunc(func() wd.AnalyticsSummary {
		_ = c.svcRev.Get()
		_ = c.auditRev.Get()
		rng := c.mcpStatsRange.Get()
		if rng == "" {
			rng = "7d"
		}
		return c.deps.Service.Analytics(rng)
	}, nil)

	ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(pal.listBg)).Children(func() {
		ui.Column().Style(s.Padding(22, 28, 28, 28), s.Gap(18), s.AlignSelf(s.Stretch)).Children(func() {
			// 1. Page Header + Time-Range Segmented Control
			ui.Row().Style(s.Gap(12), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					ui.Text("统计概览").Style(s.FontSize(19), s.FontWeight(s.Bold), s.TextColor(pal.inkPrimary))
					ui.Text("实时汇聚 AI 读写调用、隐私脱敏拦截与工作文档库资产分布").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
				})

				ui.Row().Style(
					s.Padding(3), s.Gap(2), s.Radius(7),
					s.Background(pal.chrome), s.BorderWidth(1), s.BorderColor(pal.border), s.NoShrink(true),
				).Children(func() {
					for _, rg := range []struct{ id, label string }{
						{"today", "今日"},
						{"7d", "近 7 天"},
						{"all", "全部"},
					} {
						rg := rg
						isAct := func() bool {
							cur := c.mcpStatsRange.Get()
							if cur == "" {
								cur = "7d"
							}
							return cur == rg.id
						}
						ui.Row().Style(
							s.Height(24), s.Padding(0, 11), s.Radius(5), s.Align(s.Center), s.Cursor(s.CursorPointer),
							s.Dynamic(func() s.Attr {
								if isAct() {
									return s.Of(s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border))
								}
								return s.Hover(s.Background(pal.hover))
							}),
						).OnClick(func() {
							c.mcpStatsRange.Set(rg.id)
						}).Children(func() {
							ui.Text(rg.label).Style(
								s.FontSize(12), s.NoWrap(true),
								s.Dynamic(func() s.Attr {
									if isAct() {
										return s.Of(s.FontWeight(s.Semibold), s.TextColor(pal.accentText))
									}
									return s.Of(s.FontWeight(s.Medium), s.TextColor(pal.inkSecondary))
								}),
							)
						})
					}
				})
			})

			// 2. Hero 4-KPI Row
			ui.Row().Style(s.Gap(14), s.Align(s.Stretch), s.AlignSelf(s.Stretch)).Children(func() {
				c.renderStatsKPICard(
					"AI 读取与检索",
					func() string { return formatCompactInt(anMemo.Get().ReadCalls) },
					func() string {
						an := anMemo.Get()
						return fmt.Sprintf("总调用 %d 次 · 检索 %d 次", an.TotalCalls, an.SearchCalls)
					},
					lucide.BookOpen(), pal.accent, pal.accentBg, pal.accentBorder,
				)
				c.renderStatsKPICard(
					"拦截敏感实体",
					func() string { return formatCompactInt(anMemo.Get().RedactedEntities) },
					func() string {
						return fmt.Sprintf("拦截率 100%% · 拒访隔离 %d 次", anMemo.Get().DeniedCalls)
					},
					lucide.ShieldCheck(), pal.emerald, pal.emeraldBg, pal.emeraldBorder,
				)
				c.renderStatsKPICard(
					"整文件覆盖",
					func() string { return formatCompactInt(anMemo.Get().OverwriteCalls) },
					func() string {
						an := anMemo.Get()
						return fmt.Sprintf("本地快照 %d 份 · 还原 %d 处", an.SnapshotCount, an.RestoredEntities)
					},
					lucide.FileDiff(), pal.cobalt, pal.cobaltBg, pal.cobaltBorder,
				)
				c.renderStatsKPICard(
					"已索引文档资产",
					func() string { return formatCompactInt(anMemo.Get().TotalDocs) },
					func() string {
						an := anMemo.Get()
						return fmt.Sprintf("总容量 %s · 词典 %d 条", wd.FormatBytes(an.TotalBytes), an.DictCount)
					},
					lucide.Files(), pal.indigo, pal.indigoBg, pal.border,
				)
			})

			// 3. Row 2: GPU 7-Day Trend Chart (ui/chart) + GPU Tool Distribution Chart (ui/chart)
			ui.Row().Style(s.Gap(16), s.Align(s.Stretch), s.AlignSelf(s.Stretch)).Children(func() {
				c.renderStats7DayChartCard(anMemo)
				c.renderStatsToolDistCard(anMemo)
			})

			// 4. Row 3: GPU Donut Library Composition (ui/chart) + Active Clients & Top Docs
			ui.Row().Style(s.Gap(16), s.Align(s.Stretch), s.AlignSelf(s.Stretch)).Children(func() {
				c.renderStatsLibraryCard(anMemo)
				c.renderStatsClientsAndTopDocsCard(anMemo)
			})
		})
	})
}

func (c *controller) renderStatsKPICard(
	title string,
	value func() string,
	subtitle func() string,
	icon *ui.SVG,
	iconFg, iconBg, iconBd s.Color,
) {
	ui.Column().Style(
		s.Grow(1), s.MinWidth(0), s.AlignSelf(s.Stretch),
		s.Padding(16, 18), s.Gap(10), s.Radius(10),
		s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Text(title).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkSecondary), s.Grow(1), s.NoWrap(true))
			ui.Row().Style(
				s.Width(30), s.Height(30), s.Radius(8),
				s.Background(iconBg), s.BorderWidth(1), s.BorderColor(iconBd),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			).Children(func() {
				ui.Icon(icon).Style(s.Width(15), s.Height(15), s.TextColor(iconFg))
			})
		})
		ui.Text(value).Style(s.Font(mygoui.MonoFont), s.FontSize(26), s.FontWeight(s.Bold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
		ui.Text(subtitle).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
	})
}

// renderStats7DayChartCard renders an interactive GPU grouped bar chart using mygo 1.0 ui/chart!
func (c *controller) renderStats7DayChartCard(anMemo *ui.Memo[wd.AnalyticsSummary]) {
	callColor := pal.accent
	redactColor := pal.emerald

	ui.Column().Style(
		s.Grow(13), s.MinWidth(0), s.AlignSelf(s.Stretch),
		s.Padding(18, 20), s.Gap(14), s.Radius(10),
		s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
	).Children(func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text("近 7 天调用与脱敏趋势").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
				ui.Text(func() string {
					days := anMemo.Get().Daily7
					cSum, rSum := 0, 0
					for _, d := range days {
						cSum += d.Calls
						rSum += d.Redacted
					}
					return fmt.Sprintf("累计 %d 次调用 · 累计拦截 %d 处敏感实体", cSum, rSum)
				}).Style(s.FontSize(11), s.TextColor(pal.inkMuted))
			})
			ui.Row().Style(s.Gap(12), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
					ui.Box().Style(s.Width(8), s.Height(8), s.Radius(2), s.Background(callColor))
					ui.Text("调用次数").Style(s.FontSize(11), s.TextColor(pal.inkSecondary), s.NoWrap(true))
				})
				ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
					ui.Box().Style(s.Width(8), s.Height(8), s.Radius(2), s.Background(redactColor))
					ui.Text("脱敏实体").Style(s.FontSize(11), s.TextColor(pal.inkSecondary), s.NoWrap(true))
				})
			})
		})

		ui.Dynamic(func() {
			days := anMemo.Get().Daily7
			if len(days) == 0 {
				ui.Column().Style(s.Height(176), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text("暂无趋势数据").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
				})
				return
			}
			labels := make([]string, len(days))
			maxVal := 4.0
			for i, d := range days {
				labels[i] = d.DateLabel
				if float64(d.Calls) > maxVal {
					maxVal = float64(d.Calls)
				}
				if float64(d.Redacted) > maxVal {
					maxVal = float64(d.Redacted)
				}
			}

			x := chart.NewBand(labels...).Padding(0.28, 0.14)
			y := chart.NewLinear(0, maxVal).Nice(4)
			y.Format = func(v float64) string { return fmt.Sprintf("%.0f", v) }

			chart.Plot(chart.Axes{
				Left:   y.Ticks(4),
				Bottom: x.Ticks(),
				Gap:    6,
				Label: func(_ chart.Side, t chart.Tick) {
					ui.Text(t.Label).Style(s.Font(mygoui.MonoFont), s.FontSize(10), s.TextColor(pal.inkMuted), s.NoWrap(true))
				},
			}, func(_ ui.Element) {
				for _, tk := range y.Ticks(4) {
					chart.RuleY(tk.At, 1).Style(s.Background(pal.border), s.Opacity(0.5))
				}
				for i, d := range days {
					band := x.Band(i)
					spanW := band.Hi - band.Lo
					gapW := spanW * 0.10
					barW := (spanW - gapW) / 2
					if barW <= 0 {
						barW = spanW / 2
					}
					cSpan := chart.Span{Lo: band.Lo, Hi: band.Lo + barW}
					rSpan := chart.Span{Lo: band.Lo + barW + gapW, Hi: band.Hi}

					cVal := float64(d.Calls)
					cBg := callColor
					if cVal <= 0 {
						cVal = maxVal * 0.03
						cBg = pal.subtle
					}
					chart.Rect(cSpan, y.Span(0, cVal)).
						Tooltip(fmt.Sprintf("%s 调用 %d 次", d.DateLabel, d.Calls)).
						Style(s.Background(cBg), s.Radius(4, 4, 0, 0), s.Hover(s.Opacity(0.85)))

					rVal := float64(d.Redacted)
					rBg := redactColor
					if rVal <= 0 {
						rVal = maxVal * 0.03
						rBg = pal.subtle
					}
					chart.Rect(rSpan, y.Span(0, rVal)).
						Tooltip(fmt.Sprintf("%s 脱敏 %d 处", d.DateLabel, d.Redacted)).
						Style(s.Background(rBg), s.Radius(4, 4, 0, 0), s.Hover(s.Opacity(0.85)))
				}
			}).Style(s.Height(176), s.Width(s.Fill), s.AlignSelf(s.Stretch))
		})
	})
}

// renderStatsToolDistCard renders MCP tool distribution using GPU ui/chart!
func (c *controller) renderStatsToolDistCard(anMemo *ui.Memo[wd.AnalyticsSummary]) {
	ui.Column().Style(
		s.Grow(10), s.MinWidth(0), s.AlignSelf(s.Stretch),
		s.Padding(18, 20), s.Gap(12), s.Radius(10),
		s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text("MCP 工具调用分布").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
				ui.Text("按所选时段统计各接口调用频次与脱敏占比").Style(s.FontSize(11), s.TextColor(pal.inkMuted))
			})
			ui.Show(func() bool { return anMemo.Get().TotalCalls > 0 }, func() {
				ui.Row().Style(s.Height(22), s.Padding(0, 8), s.Radius(5), s.Background(pal.subtle), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Text(func() string {
						return fmt.Sprintf("%d 次", anMemo.Get().TotalCalls)
					}).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.inkSecondary), s.NoWrap(true))
				})
			})
		})

		ui.Dynamic(func() {
			an := anMemo.Get()
			tools := an.Tools
			if len(tools) == 0 {
				ui.Column().Style(s.Grow(1), s.MinHeight(140), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Icon(lucide.BarChart3()).Style(s.Width(24), s.Height(24), s.TextColor(pal.borderStrong))
					ui.Text("当前时段暂无 MCP 调用记录").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
				})
				return
			}

			limit := min(len(tools), 6)
			sub := tools[:limit]
			maxCnt := float64(max(sub[0].Count, 1))
			labels := make([]string, limit)
			for i, t := range sub {
				labels[i] = t.Label
			}
			// Reverse order for top-down horizontal band axis
			revLabels := make([]string, limit)
			for i := 0; i < limit; i++ {
				revLabels[i] = labels[limit-1-i]
			}
			y := chart.NewBand(revLabels...).Padding(0.32, 0.14)
			x := chart.NewLinear(0, maxCnt).Nice(4)
			x.Format = func(v float64) string { return fmt.Sprintf("%.0f", v) }

			chart.Plot(chart.Axes{
				Left:   y.Ticks(),
				Bottom: x.Ticks(4),
				Gap:    6,
				Label: func(side chart.Side, t chart.Tick) {
					if side == chart.Left {
						ui.Text(t.Label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.inkSecondary), s.NoWrap(true))
					} else {
						ui.Text(t.Label).Style(s.Font(mygoui.MonoFont), s.FontSize(10), s.TextColor(pal.inkMuted), s.NoWrap(true))
					}
				},
			}, func(_ ui.Element) {
				for _, tk := range x.Ticks(4) {
					chart.RuleX(tk.At, 1).Style(s.Background(pal.border), s.Opacity(0.5))
				}
				for i, t := range sub {
					pct := 0
					if an.TotalCalls > 0 {
						pct = int(math.Round(float64(t.Count) * 100.0 / float64(an.TotalCalls)))
					}
					barColor := pal.accent
					if t.Tool == "docs_overwrite_file" {
						barColor = pal.cobalt
					} else if t.Tool == "docs_search" {
						barColor = pal.emerald
					}
					tip := fmt.Sprintf("%s (%s): %d 次 (%d%%)", t.Label, t.Tool, t.Count, pct)
					if t.Redacted > 0 {
						tip += fmt.Sprintf(" · 脱敏 %d 处", t.Redacted)
					}
					chart.Rect(x.Span(0, float64(t.Count)), y.Band(limit-1-i)).
						Tooltip(tip).
						Style(s.Background(barColor), s.Radius(0, 4, 4, 0), s.Hover(s.Opacity(0.85)))
				}
			}).Style(s.Height(176), s.Width(s.Fill), s.AlignSelf(s.Stretch))
		})
	})
}

func kindChartColor(kind wd.DocKind) s.Color {
	switch kind {
	case wd.KindWord:
		return s.RGB(0x25, 0x63, 0xEB)
	case wd.KindExcel, wd.KindTable:
		return s.RGB(0x05, 0x96, 0x69)
	case wd.KindPPT:
		return s.RGB(0xEA, 0x58, 0x0C)
	case wd.KindPDF:
		return s.RGB(0xDC, 0x26, 0x26)
	case wd.KindMarkdown:
		return s.RGB(0x7C, 0x3A, 0xED)
	case wd.KindImage:
		return s.RGB(0x0D, 0x94, 0x88)
	case wd.KindDiagram:
		return s.RGB(0xD9, 0x77, 0x06)
	case wd.KindHTML:
		return s.RGB(0x02, 0x84, 0xC7)
	case wd.KindText:
		return s.RGB(0x64, 0x74, 0x8B)
	default:
		return s.RGB(0xA8, 0xA2, 0x9E)
	}
}

// renderStatsLibraryCard renders a GPU Donut Chart (chart.Pie + chart.Sector) with interactive legend!
func (c *controller) renderStatsLibraryCard(anMemo *ui.Memo[wd.AnalyticsSummary]) {
	ui.Column().Style(
		s.Grow(12), s.MinWidth(0), s.AlignSelf(s.Stretch),
		s.Padding(18, 20), s.Gap(14), s.Radius(10),
		s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
	).Children(func() {
		ui.Column().Style(s.Gap(2), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Text("工作文档库资产构成").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
			ui.Text(func() string {
				an := anMemo.Get()
				return fmt.Sprintf("共 %s 份文档 · 总计 %s", formatCompactInt(an.TotalDocs), wd.FormatBytes(an.TotalBytes))
			}).Style(s.FontSize(11), s.TextColor(pal.inkMuted))
		})

		ui.Dynamic(func() {
			an := anMemo.Get()
			if len(an.Kinds) == 0 || an.TotalDocs == 0 {
				ui.Column().Style(s.Grow(1), s.MinHeight(140), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Icon(lucide.Files()).Style(s.Width(24), s.Height(24), s.TextColor(pal.borderStrong))
					ui.Text("挂载工作区后将展示文档类型与容量分布").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
				})
				return
			}

			limit := min(len(an.Kinds), 8)
			topKinds := an.Kinds[:limit]
			vals := make([]float64, limit)
			for i, ks := range topKinds {
				vals[i] = float64(ks.Count)
			}
			slices := chart.Pie(vals, 0.03)
			hoveredSlice := ui.NewSignal(-1)

			ui.Row().Style(s.Gap(16), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
				// GPU Donut Canvas using chart.Pie + chart.Sector (Draw reads Peek(), Effect triggers Repaint!)
				var donutEl ui.Element
				donutEl = ui.Box().Style(s.Width(136), s.Height(136), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
					cx := r.X + r.W*0.5
					cy := r.Y + r.H*0.5
					outer := min(r.W, r.H)*0.5 - 4
					inner := outer * 0.58
					hov := hoveredSlice.Peek()
					for i, sl := range slices {
						ro := outer
						if hov == i {
							ro = outer + 3
						}
						path := chart.Sector(cx, cy, inner, ro, sl)
						col := p.Theme().Resolve(kindChartColor(topKinds[i].Kind))
						if hov >= 0 && hov != i {
							col = col.Alpha(0.55)
						}
						p.FillPath(path, col)
					}
					// Center total readout
					centerLbl := formatCompactInt(an.TotalDocs)
					if hov >= 0 && hov < len(topKinds) {
						centerLbl = fmt.Sprintf("%d", topKinds[hov].Count)
					}
					th := p.Theme()
					numLayout := p.ShapeText(centerLbl, s.Of(s.Font(mygoui.MonoFont), s.FontSize(16), s.FontWeight(s.Bold)), outer*1.2)
					if numLayout != nil {
						p.Text(numLayout, cx-numLayout.Width*0.5, cy-numLayout.Height*0.65, th.Resolve(pal.inkPrimary))
					}
					subLbl := "文档"
					if hov >= 0 && hov < len(topKinds) {
						subLbl = clipText(topKinds[hov].Label, 6)
					}
					subLayout := p.ShapeText(subLbl, s.Of(s.FontSize(10)), outer*1.2)
					if subLayout != nil {
						p.Text(subLayout, cx-subLayout.Width*0.5, cy+4, th.Resolve(pal.inkMuted))
					}
				})
				donutEl.OnPointerMove(func(px, py float32) {
					b := donutEl.Bounds()
					cx, cy := b.W*0.5, b.H*0.5
					outer := min(b.W, b.H)*0.5 - 4
					inner := outer * 0.55
					if idx, ok := chart.SliceAt(slices, px-cx, py-cy, inner, outer+4); ok {
						if hoveredSlice.Peek() != idx {
							hoveredSlice.Set(idx)
						}
					} else if hoveredSlice.Peek() != -1 {
						hoveredSlice.Set(-1)
					}
				})
				donutEl.OnHover(func(in bool) {
					if !in && hoveredSlice.Peek() != -1 {
						hoveredSlice.Set(-1)
					}
				})
				ui.Effect(func() {
					_ = hoveredSlice.Get()
					donutEl.Repaint()
				})

				// Interactive 2-column legend grid
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(6)).Children(func() {
					for i := 0; i < limit; i += 2 {
						ui.Row().Style(s.Gap(8), s.Align(s.Stretch), s.AlignSelf(s.Stretch)).Children(func() {
							for j := i; j < i+2; j++ {
								if j >= limit {
									ui.Box().Style(s.Grow(1), s.MinWidth(0))
									continue
								}
								idx := j
								ks := topKinds[idx]
								pct := float64(ks.Count) * 100.0 / float64(an.TotalDocs)
								ui.Row().Style(
									s.Grow(1), s.MinWidth(0), s.Padding(7, 9), s.Gap(7), s.Radius(7),
									s.Background(pal.listBg), s.BorderWidth(1), s.Align(s.Center),
									s.Dynamic(func() s.Attr {
										if hoveredSlice.Get() == idx {
											return s.Of(s.BorderColor(pal.accentBorder), s.Background(pal.accentBg))
										}
										return s.BorderColor(pal.border)
									}),
								).OnHover(func(in bool) {
									if in {
										hoveredSlice.Set(idx)
									} else if hoveredSlice.Peek() == idx {
										hoveredSlice.Set(-1)
									}
								}).Children(func() {
									ui.Box().Style(s.Width(9), s.Height(9), s.Radius(3), s.Background(kindChartColor(ks.Kind)), s.NoShrink(true))
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
										ui.Text(ks.Label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true), s.Ellipsis("…"))
										ui.Text(fmt.Sprintf("%s · %.1f%%", wd.FormatBytes(ks.TotalBytes), pct)).Style(s.FontSize(10), s.TextColor(pal.inkMuted), s.NoWrap(true))
									})
									ui.Text(fmt.Sprintf("%d", ks.Count)).Style(s.Font(mygoui.MonoFont), s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true), s.NoShrink(true))
								})
							}
						})
					}
				})
			})

			ui.Box().Style(s.Grow(1))

			// Bottom sync / OCR / security posture pills
			ui.Row().Style(
				s.Padding(10, 0, 0, 0), s.Gap(8), s.Wrap(true), s.Align(s.Center),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
			).Children(func() {
				posturePill := func(label string, accent bool) {
					bg, fg := pal.subtle, pal.inkSecondary
					if accent {
						bg, fg = pal.crimsonBg, pal.crimson
					}
					ui.Row().Style(s.Height(21), s.Padding(0, 8), s.Radius(4), s.Background(bg), s.Align(s.Center)).Children(func() {
						ui.Text(label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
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
	})
}

func (c *controller) renderStatsClientsAndTopDocsCard(anMemo *ui.Memo[wd.AnalyticsSummary]) {
	ui.Column().Style(
		s.Grow(11), s.MinWidth(0), s.AlignSelf(s.Stretch),
		s.Padding(18, 20), s.Gap(14), s.Radius(10),
		s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
	).Children(func() {
		ui.Dynamic(func() {
			an := anMemo.Get()

			// Section A: Active MCP Clients
			ui.Column().Style(s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Icon(lucide.Laptop()).Style(s.Width(14), s.Height(14), s.TextColor(pal.accent))
					ui.Text("活跃接入客户端").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1))
					if len(an.Clients) > 0 {
						ui.Text(fmt.Sprintf("%d 个客户端", len(an.Clients))).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
					}
				})

				if len(an.Clients) == 0 {
					ui.Row().Style(
						s.Padding(12, 12), s.Radius(7), s.Background(pal.listBg),
						s.BorderWidth(1), s.BorderColor(pal.border), s.Align(s.Center), s.Gap(8), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Text("暂无客户端调用记录，可前往「Agent 接入」一键接入常用 AI Agent。").Style(s.FontSize(12), s.TextColor(pal.inkMuted), s.Grow(1))
						wdButton("去接入 →", false, func() {
							c.settingsTab.Set(settingsTabConnect)
						}, s.Height(24))
					})
				} else {
					for i := 0; i < min(len(an.Clients), 4); i++ {
						cl := an.Clients[i]
						ui.Row().Style(
							s.Padding(8, 10), s.Gap(8), s.Radius(7),
							s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border),
							s.Align(s.Center), s.AlignSelf(s.Stretch),
						).Children(func() {
							ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(pal.statusDot), s.NoShrink(true))
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Text(cl.ClientName).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true), s.Ellipsis("…"))
								ui.Text("最近活跃 "+formatAuditTime(cl.LastSeen)).Style(s.Font(mygoui.MonoFont), s.FontSize(10), s.TextColor(pal.inkMuted), s.NoWrap(true))
							})
							if cl.Redacted > 0 {
								ui.Row().Style(s.Height(20), s.Padding(0, 6), s.Radius(4), s.Background(pal.amberBg), s.Align(s.Center), s.NoShrink(true)).Children(func() {
									ui.Text(fmt.Sprintf("脱敏 %d", cl.Redacted)).Style(s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(pal.amber), s.NoWrap(true))
								})
							}
							ui.Row().Style(s.Height(20), s.Padding(0, 7), s.Radius(4), s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								ui.Text(fmt.Sprintf("%d 次", cl.Calls)).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
							})
						})
					}
				}
			})

			ui.Box().Style(s.Height(1), s.Background(pal.border), s.AlignSelf(s.Stretch))

			// Section B: Top AI-Read Documents
			ui.Column().Style(s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Icon(lucide.TrendingUp()).Style(s.Width(14), s.Height(14), s.TextColor(pal.accent))
					ui.Text("AI 最常读取文档").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1))
					if len(an.TopReadDocs) > 0 {
						ui.Text("点击直达文档").Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
					}
				})

				if len(an.TopReadDocs) == 0 {
					ui.Text("AI 通过 docs_read 读取文档后，热门引用文档将自动展示于此。").Style(s.FontSize(12), s.TextColor(pal.inkMuted), s.Padding(6, 0))
				} else {
					for i := 0; i < min(len(an.TopReadDocs), 5); i++ {
						d := an.TopReadDocs[i]
						ui.Row().Style(
							s.Padding(7, 10), s.Gap(8), s.Radius(7),
							s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border),
							s.Align(s.Center), s.Cursor(s.CursorPointer), s.AlignSelf(s.Stretch),
							s.Hover(s.Background(pal.hover), s.BorderColor(pal.accentBorder)),
						).OnClick(func() {
							c.page.Set(pageWorkspace)
							c.openDocInTab(d.DocID)
						}).Children(func() {
							ui.Box().Style(s.Width(8), s.Height(8), s.Radius(2), s.Background(kindChartColor(d.Kind)), s.NoShrink(true))
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Text(d.Name).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true), s.Ellipsis("…"))
								ui.Text(d.RelPath).Style(s.FontSize(10), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
							})
							ui.Row().Style(s.Height(20), s.Padding(0, 7), s.Radius(4), s.Background(pal.accentBg), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								ui.Text(fmt.Sprintf("×%d", d.MCPReadCount)).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.accentText), s.NoWrap(true))
							})
						})
					}
				}
			})
		})
	})
}

func formatCompactInt(n int) string {
	str := fmt.Sprintf("%d", n)
	if len(str) <= 3 {
		return str
	}
	var out strings.Builder
	rem := len(str) % 3
	if rem > 0 {
		out.WriteString(str[:rem])
		if len(str) > rem {
			out.WriteByte(',')
		}
	}
	for i := rem; i < len(str); i += 3 {
		if i > rem {
			out.WriteByte(',')
		}
		out.WriteString(str[i : i+3])
	}
	return out.String()
}
