package workdocsui

import (
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/syntax"
)

// -----------------------------------------------------------------------------
// Settings Tab: Agent 接入
// -----------------------------------------------------------------------------

func (c *controller) ensureMCPAgentsLoaded() {
	if c.deps.Service == nil || !c.mcpAgentsLoaded.CompareAndSwap(false, true) {
		return
	}
	c.refreshMCPAgents()
}

func (c *controller) refreshMCPAgents() {
	if c.deps.Service == nil {
		return
	}
	agents := c.deps.Service.ListAgentIntegrations()
	hasAO := c.deps.Service.DetectAstrorderInstalled()
	c.mcpAgents.Set(agents)
	c.mcpAstrorderInstalled.Set(hasAO)
}

func (c *controller) renderMCPConnectTab(summaryMemo *ui.Memo[settingsSummaryState]) {
	if !c.mcpAgentsLoaded.Load() {
		c.post(c.ensureMCPAgentsLoaded)
	}

	ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(pal.listBg)).Children(func() {
		ui.Column().Style(s.Padding(22, 28, 28, 28), s.Gap(18), s.AlignSelf(s.Stretch)).Children(func() {
			// Page header
			ui.Column().Style(s.Gap(3), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Text("Agent 接入").Style(s.FontSize(19), s.FontWeight(s.Bold), s.TextColor(pal.inkPrimary))
				ui.Text(func() string {
					if c.mcpAstrorderInstalled.Get() {
						return "支持常用 AI Agent 一键自动接入 MCP + Skill、星序插件接入，以及手动配置 HTTP / Stdio 客户端"
					}
					return "一键向常用 AI Agent 自动写入 MCP 与使用规范 Skill，或手动复制 HTTP / Stdio 配置"
				}).Style(s.FontSize(12), s.TextColor(pal.inkMuted))
			})

			// Card 1: Mainstream Global & Domestic AI Agents One-Click MCP + Skill Auto-Installer
			ui.Column().Style(
				s.Padding(18, 20), s.Gap(14), s.Radius(10),
				s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
				s.Shadow(s.BoxShadow{Y: 2, Blur: 8, Color: s.RGBA(28, 25, 23, 0.05)}),
				s.AlignSelf(s.Stretch),
			).Children(func() {
				agentCounts := ui.NewMemo(func() [2]int {
					det, inst := 0, 0
					for _, ag := range c.mcpAgents.Get() {
						if ag.Detected {
							det++
						}
						if ag.MCPInstalled && ag.SkillInstalled {
							inst++
						}
					}
					return [2]int{det, inst}
				})

				ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Wrap(true), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Row().Style(
						s.Width(30), s.Height(30), s.Radius(8),
						s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder),
						s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					).Children(func() {
						ui.Icon(lucide.Cpu()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
							ui.Text("Agent 自动接入").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
							ui.Row().Style(s.Height(20), s.Padding(0, 8), s.Radius(4), s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder), s.Align(s.Center)).Children(func() {
								ui.Text("MCP + Skill 一键安装").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.accentText), s.NoWrap(true))
							})
							ui.Show(func() bool { return agentCounts.Get()[0] > 0 }, func() {
								ui.Row().Style(s.Height(20), s.Padding(0, 8), s.Radius(4), s.Background(pal.emeraldBg), s.Align(s.Center)).Children(func() {
									ui.Text(func() string {
										cnt := agentCounts.Get()
										return fmt.Sprintf("检测到 %d 个 · 已接入 %d 个", cnt[0], cnt[1])
									}).Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.statusDot), s.NoWrap(true))
								})
							})
						})
						ui.Text("自动增量写入 MCP 端点与 SKILL.md（自动保留原有配置与 .fancun.bak 备份），支持一键更新或移除").
							Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
					})
					ui.Show(func() bool { return agentCounts.Get()[0] > 0 }, func() {
						wdButtonDyn(func() string {
							return fmt.Sprintf("一键接入已检测 (%d)", agentCounts.Get()[0])
						}, func() bool { return true }, nil, func() {
							n, failed := c.deps.Service.InstallAllDetectedAgents()
							c.refreshMCPAgents()
							if len(failed) > 0 {
								c.showToast(fmt.Sprintf("已接入 %d 个 Agent，%d 个失败：%s", n, len(failed), failed[0]))
							} else {
								c.showToast(fmt.Sprintf("已为 %d 个已检测 Agent 自动安装 MCP 与 Skill", n))
							}
						}, s.Height(28))
					})
					wdButton("刷新检测", false, func() {
						c.refreshMCPAgents()
						c.showToast("已重新扫描本机已安装的 AI Agent")
					}, s.Height(28))
				})

				// Region filter tabs
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					for _, rt := range []struct{ id, label string }{
						{"all", "全部"},
						{"global", "国际"},
						{"domestic", "国内"},
					} {
						rt := rt
						isAct := func() bool {
							cur := c.mcpAgentRegion.Get()
							if cur == "" {
								cur = "all"
							}
							return cur == rt.id
						}
						ui.Row().Style(
							s.Height(24), s.Padding(0, 10), s.Radius(5), s.Align(s.Center), s.Cursor(s.CursorPointer),
							s.Dynamic(func() s.Attr {
								if isAct() {
									return s.Of(s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder))
								}
								return s.Background(pal.subtle)
							}),
						).OnClick(func() {
							c.mcpAgentRegion.Set(rt.id)
						}).Children(func() {
							ui.Text(rt.label).Style(
								s.FontSize(11), s.NoWrap(true),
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

				// Filtered 2-column grid of Agent cards
				ui.Dynamic(func() {
					region := c.mcpAgentRegion.Get()
					if region == "" {
						region = "all"
					}
					var filtered []wd.AgentIntegrationStatus
					for _, ag := range c.mcpAgents.Get() {
						if region == "all" || ag.Region == region {
							filtered = append(filtered, ag)
						}
					}
					for i := 0; i < len(filtered); i += 2 {
						ui.Row().Style(s.Gap(10), s.Align(s.Stretch), s.AlignSelf(s.Stretch)).Children(func() {
							c.renderAgentIntegrationCard(filtered[i])
							if i+1 < len(filtered) {
								c.renderAgentIntegrationCard(filtered[i+1])
							} else {
								ui.Box().Style(s.Grow(1), s.MinWidth(0))
							}
						})
					}
				})
			})

			// Card 2: Conditional Astrorder External Plugin Card
			ui.Show(c.mcpAstrorderInstalled, func() {
				pluginDir := c.deps.Service.AstrorderPluginDir()
				effURL := c.deps.Service.AstrorderPluginEffectiveURL()

				ui.Column().Style(
					s.Padding(18, 20), s.Gap(14), s.Radius(10),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.accentBorder),
					s.Shadow(s.BoxShadow{Y: 2, Blur: 8, Color: s.RGBA(180, 105, 30, 0.08)}),
					s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Row().Style(
							s.Width(30), s.Height(30), s.Radius(8),
							s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder),
							s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						).Children(func() {
							ui.Icon(lucide.Sparkles()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
						})
						ui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(2)).Children(func() {
							ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
								ui.Text("星序插件接入").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
								ui.Row().Style(s.Height(20), s.Padding(0, 8), s.Radius(4), s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder), s.Align(s.Center)).Children(func() {
									ui.Text("MCP + Skill 自动同步").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.accentText), s.NoWrap(true))
								})
							})
							ui.Text(fmt.Sprintf("默认端点 %s · 插件包不含明文 Token，凭证由星序保险库原生加密保存", effURL)).
								Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
						})
					})

					ui.Row().Style(s.Gap(10), s.Align(s.Stretch), s.AlignSelf(s.Stretch)).Children(func() {
						stepCard := func(num, title, desc string) {
							ui.Column().Style(
								s.Grow(1), s.MinWidth(0), s.AlignSelf(s.Stretch),
								s.Padding(10, 12), s.Gap(5), s.Radius(8),
								s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border),
							).Children(func() {
								ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
									ui.Row().Style(s.Width(18), s.Height(18), s.Radius(9), s.Background(pal.accent), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
										ui.Text(num).Style(s.Font(mygoui.MonoFont), s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(pal.white), s.NoWrap(true))
									})
									ui.Text(title).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
								})
								ui.Text(desc).Style(s.FontSize(11), s.LineHeight(1.45), s.TextColor(pal.inkSecondary))
							})
						}
						stepCard("1", "本地安装插件", "星序「设置 → 功能与插件 → 本地安装」粘贴下方目录路径或导入 ZIP。")
						stepCard("2", "粘贴 Token 并测连", "打开插件「配置」，确认端点并粘贴 Token，点「测试连接」与「保存配置」。")
						stepCard("3", "开启开关授权", "打开插件开关确认授权，自动向全部 Agent 同步脱敏 MCP 与文档规范 Skill。")
					})

					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Row().Style(
							s.Height(28), s.Padding(0, 10), s.Radius(6),
							s.Background(pal.subtle), s.BorderWidth(1), s.BorderColor(pal.border),
							s.Align(s.Center), s.Grow(1), s.MinWidth(220),
						).Children(func() {
							ui.Text(pluginDir).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkSecondary), s.NoWrap(true), s.Ellipsis("…"))
						})
						wdButton("复制插件目录路径", true, func() {
							dir, err := c.deps.Service.EnsureAstrorderPluginMaterialized()
							if err != nil {
								c.showToast("刷新插件目录失败：" + err.Error())
							} else {
								c.copyText(dir, "已复制星序插件目录路径，请到星序「本地安装」粘贴")
							}
						}, s.Height(28))
						wdButton("导出插件 ZIP", false, func() {
							c.exportAstrorderPluginZIPDialog()
						}, s.Height(28))
						wdButton("复制 Token", false, func() {
							c.copyText(summaryMemo.Peek().mcpStatus.Token, "已复制访问 Token，请在星序插件配置中粘贴")
						}, s.Height(28))
						if c.deps.RevealInExplorer != nil {
							ui.ButtonBase().Tooltip("在资源管理器中打开插件目录").Style(
								s.Width(28), s.Height(28), s.Radius(5),
								s.BorderWidth(1), s.BorderColor(pal.border), s.Background(pal.canvas),
								s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
								s.Hover(s.Background(pal.subtle)),
							).OnClick(func() {
								if dir, err := c.deps.Service.EnsureAstrorderPluginMaterialized(); err == nil {
									_ = c.deps.RevealInExplorer(dir)
								}
							}).Children(func() {
								ui.Icon(lucide.FolderOpen()).Style(s.Width(13), s.Height(13), s.TextColor(pal.inkSecondary))
							})
						}
					})
				})
			})

			// Row 2: Endpoints & Credentials (left) + Manual Client JSON Config (right)
			ui.Row().Style(s.Gap(16), s.Align(s.Stretch), s.AlignSelf(s.Stretch)).Children(func() {
				// Card 2: Endpoints & Token
				ui.Column().Style(
					s.Grow(11), s.MinWidth(0), s.AlignSelf(s.Stretch),
					s.Padding(18, 20), s.Gap(12), s.Radius(10),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
					s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				).Children(func() {
					ui.Row().Style(s.Height(28), s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Text("连接端点与凭证").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
						wdButton("测试连接", false, func() {
							go func() {
								ms, err := c.deps.Service.PingMCPHealth()
								c.post(func() {
									if err != nil {
										c.mcpPingOK.Set(false)
										c.mcpPingStatus.Set("异常：" + err.Error())
									} else {
										c.mcpPingOK.Set(true)
										c.mcpPingStatus.Set(fmt.Sprintf("正常 · %dms", ms))
									}
								})
							}()
						}, s.Height(26))
					})

					ui.Show(func() bool { return c.mcpPingStatus.Get() != "" }, func() {
						ui.Text(c.mcpPingStatus).Style(
							s.Font(mygoui.MonoFont), s.FontSize(11), s.FontWeight(s.Semibold),
							s.Dynamic(func() s.Attr {
								if c.mcpPingOK.Get() {
									return s.TextColor(pal.statusDot)
								}
								return s.TextColor(pal.crimson)
							}),
						)
					})

					c.renderCopyableMonoRow("本机", func() string { return summaryMemo.Get().mcpStatus.Endpoint }, "已复制本机 MCP HTTP 地址")

					ui.Show(func() bool { return summaryMemo.Get().mcpCfg.AllowLAN }, func() {
						c.renderCopyableMonoRow("局域网", func() string {
							st := summaryMemo.Get().mcpStatus
							if st.LANEndpoint == "" {
								return fmt.Sprintf("未检测到局域网 IP（端口 %d）", st.Port)
							}
							return st.LANEndpoint
						}, "已复制局域网 MCP HTTP 地址")

						ui.Dynamic(func() {
							eps := summaryMemo.Get().mcpStatus.LANEndpoints
							if len(eps) <= 1 {
								return
							}
							ui.Row().Style(s.Gap(5), s.Padding(0, 0, 0, 50), s.Wrap(true), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
								ui.Text("其他网卡:").Style(s.FontSize(10), s.TextColor(pal.inkMuted), s.NoWrap(true))
								limit := min(len(eps), 4)
								for i := 1; i < limit; i++ {
									ep := eps[i]
									ui.Row().Style(
										s.Height(20), s.Padding(0, 6), s.Radius(4),
										s.Background(pal.subtle), s.BorderWidth(1), s.BorderColor(pal.border),
										s.Align(s.Center), s.Cursor(s.CursorPointer),
										s.Hover(s.BorderColor(pal.accentBorder)),
									).OnClick(func() {
										c.copyText(ep, "已复制局域网地址："+ep)
									}).Children(func() {
										ui.Text(strings.TrimPrefix(strings.TrimSuffix(ep, "/mcp"), "http://")).
											Style(s.Font(mygoui.MonoFont), s.FontSize(10), s.TextColor(pal.inkSecondary), s.NoWrap(true))
									})
								}
							})
						})
					})

					// Token row
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Text("Token").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.inkMuted), s.Width(44), s.NoShrink(true))
						ui.Row().Style(
							s.Height(28), s.Padding(0, 8), s.Radius(5),
							s.Background(pal.subtle), s.BorderWidth(1), s.BorderColor(pal.border),
							s.Align(s.Center), s.Grow(1), s.MinWidth(0),
						).Children(func() {
							ui.Text(func() string {
								tok := summaryMemo.Get().mcpStatus.Token
								if c.showTokenPlain.Get() {
									return tok
								}
								return maskSecretToken(tok)
							}).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkPrimary), s.NoWrap(true), s.Ellipsis("…"))
						})
						ui.ButtonBase().Tooltip("显示或隐藏 Token").Style(
							s.Width(28), s.Height(28), s.Radius(5),
							s.BorderWidth(1), s.BorderColor(pal.border), s.Background(pal.canvas),
							s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
							s.Hover(s.Background(pal.subtle)),
						).OnClick(func() {
							c.showTokenPlain.Set(!c.showTokenPlain.Peek())
						}).Children(func() {
							ui.Icon(func() *ui.SVG {
								if c.showTokenPlain.Get() {
									return lucide.EyeOff()
								}
								return lucide.Eye()
							}).Style(s.Width(12), s.Height(12), s.TextColor(pal.inkSecondary))
						})
						ui.ButtonBase().Tooltip("复制 Token").Style(
							s.Width(28), s.Height(28), s.Radius(5),
							s.BorderWidth(1), s.BorderColor(pal.border), s.Background(pal.canvas),
							s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
							s.Hover(s.Background(pal.subtle)),
						).OnClick(func() {
							c.copyText(summaryMemo.Peek().mcpStatus.Token, "已复制 Bearer Token")
						}).Children(func() {
							ui.Icon(lucide.Copy()).Style(s.Width(12), s.Height(12), s.TextColor(pal.inkSecondary))
						})
						ui.ButtonBase().Tooltip("重置访问 Token").Style(
							s.Width(28), s.Height(28), s.Radius(5),
							s.BorderWidth(1), s.BorderColor(pal.border), s.Background(pal.canvas),
							s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
							s.Hover(s.Background(pal.subtle)),
						).OnClick(func() {
							next := summaryMemo.Peek().mcpCfg
							next.Token = ""
							_ = c.deps.Service.UpdateMCPConfig(next)
							c.mcpAgentsLoaded.Store(false)
							c.refreshMCPAgents()
							c.showToast("已重置本地 MCP Token（请在上方更新已接入 Agent 的配置）")
						}).Children(func() {
							ui.Icon(lucide.RefreshCw()).Style(s.Width(12), s.Height(12), s.TextColor(pal.inkSecondary))
						})
					})

					c.renderCopyableMonoRow("Stdio", func() string { return summaryMemo.Get().mcpStatus.StdioCommand }, "已复制 Stdio 启动命令")

					ui.Box().Style(s.Grow(1))
					ui.Row().Style(s.Height(26), s.Padding(0, 2), s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Icon(lucide.Lock()).Style(s.Width(12), s.Height(12), s.TextColor(pal.inkMuted))
						ui.Text("HTTP 端点强制校验 Authorization: Bearer Token，并实时执行脱敏与目录隔离").Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
					})
				})

				// Card 3: Manual JSON Client Config
				activeCfgModeMemo := ui.NewMemo(func() string {
					cfg := summaryMemo.Get().mcpCfg
					m := c.mcpConfigTab.Get()
					if m == "" {
						if cfg.AllowLAN {
							return "lan"
						}
						return "http"
					}
					if m == "lan" && !cfg.AllowLAN {
						return "http"
					}
					return m
				})

				ui.Column().Style(
					s.Grow(10), s.MinWidth(0), s.AlignSelf(s.Stretch),
					s.Padding(18, 20), s.Gap(12), s.Radius(10),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
					s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				).Children(func() {
					ui.Row().Style(s.Height(28), s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Text("手动客户端配置").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
						chipPill("本机 HTTP", func() bool { return activeCfgModeMemo.Get() == "http" }, func() { c.mcpConfigTab.Set("http") })
						ui.Show(func() bool { return summaryMemo.Get().mcpCfg.AllowLAN }, func() {
							chipPill("局域网", func() bool { return activeCfgModeMemo.Get() == "lan" }, func() { c.mcpConfigTab.Set("lan") })
						})
						chipPill("Stdio", func() bool { return activeCfgModeMemo.Get() == "stdio" }, func() { c.mcpConfigTab.Set("stdio") })
					})

					ui.Column().Style(
						s.Padding(10, 12), s.Radius(7), s.Background(pal.listBg),
						s.BorderWidth(1), s.BorderColor(pal.border), s.Grow(1), s.MinHeight(124), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Text(func() string {
							mode := activeCfgModeMemo.Get()
							tok := summaryMemo.Get().mcpStatus.Token
							raw := c.deps.Service.ClientConfigJSON(mode)
							if !c.showTokenPlain.Get() && tok != "" {
								return strings.ReplaceAll(raw, tok, maskSecretToken(tok))
							}
							return raw
						}).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.LineHeight(1.45), s.TextColor(pal.inkSecondary))
					})

					ui.Row().Style(s.Height(26), s.Gap(8), s.Align(s.Center), s.Justify(s.End), s.AlignSelf(s.Stretch)).Children(func() {
						wdButtonDyn(func() string {
							if activeCfgModeMemo.Get() == "lan" {
								return "复制局域网配置"
							}
							return "复制配置 JSON"
						}, func() bool { return true }, nil, func() {
							cfgJSON := c.deps.Service.ClientConfigJSON(activeCfgModeMemo.Peek())
							c.copyText(cfgJSON, "已复制 MCP 客户端配置 JSON")
						}, s.Height(26))
					})
				})
			})

			// Card 4: Exposed MCP Tools (8)
			ui.Column().Style(
				s.Padding(18, 20), s.Gap(12), s.Radius(10),
				s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
				s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Icon(lucide.Terminal()).Style(s.Width(14), s.Height(14), s.TextColor(pal.accent))
					ui.Text("已暴露给 Agent 的 MCP 工具 (8)").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1))
					ui.Text("全部读写工具自动执行脱敏、目录隔离与审计留痕").Style(s.FontSize(11), s.TextColor(pal.inkMuted))
				})
				tools := []struct {
					name  string
					desc  string
					tag   string
					write bool
				}{
					{"docs_list_workspaces", "列出已挂载工作区与权限状态", "只读", false},
					{"docs_list_tree", "浏览脱敏目录树并过滤禁止目录", "脱敏", false},
					{"docs_search", "全文 / 拼音 / OCR 跨文档检索", "脱敏", false},
					{"docs_get_outline", "低 Token 读取脱敏大纲与工作表名", "脱敏", false},
					{"docs_read", "分段读取脱敏正文与同实体词组提示", "脱敏", false},
					{"docs_overwrite_file", "接收完整文件 → 还原明文 → 快照覆盖", "覆盖写入", true},
					{"docs_list_snapshots", "查询覆盖前本地历史快照与行级差异", "审计", false},
					{"docs_update_metadata", "写入文档本地标签与摘要备注", "元数据", false},
				}
				for i := 0; i < len(tools); i += 2 {
					ui.Row().Style(s.Gap(10), s.Align(s.Stretch), s.AlignSelf(s.Stretch)).Children(func() {
						for j := i; j < i+2 && j < len(tools); j++ {
							t := tools[j]
							tBg, tFg := pal.subtle, pal.inkSecondary
							if t.write {
								tBg, tFg = pal.accentBg, pal.accentText
							}
							ui.Row().Style(
								s.Grow(1), s.MinWidth(0), s.AlignSelf(s.Stretch),
								s.Padding(9, 12), s.Gap(10), s.Radius(7),
								s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border), s.Align(s.Center),
							).Children(func() {
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
									ui.Text(t.name).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
									ui.Text(t.desc).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
								})
								ui.Row().Style(s.Height(20), s.Padding(0, 7), s.Radius(4), s.Background(tBg), s.Align(s.Center), s.NoShrink(true)).Children(func() {
									ui.Text(t.tag).Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(tFg), s.NoWrap(true))
								})
							})
						}
					})
				}
			})
		})
	})
}

// -----------------------------------------------------------------------------
// Tab: 审计与快照 (Resizable ui.Split + Virtualized Sortable ui.Table + Native editor.DiffView!)
// -----------------------------------------------------------------------------

func (c *controller) renderMCPAuditTab() {
	auditsMemo := ui.NewMemoFunc(func() []wd.AuditEntry {
		_ = c.auditRev.Get()
		_ = c.svcRev.Get()
		return c.deps.Service.Audits(500)
	}, nil)

	ui.Split(c.auditSplitWidth, func() {
		c.renderAuditTimeline(auditsMemo)
	}, func() {
		c.renderSnapshotInspectorPane(auditsMemo)
	}).Limits(ui.SplitLimits{FirstMin: 360, FirstMax: 920, SecondMin: 320}).Reset(560).
		Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0))
}

func (c *controller) renderAuditTimeline(auditsMemo *ui.Memo[[]wd.AuditEntry]) {
	filteredAuditsMemo := ui.NewMemoFunc(func() []wd.AuditEntry {
		audits := auditsMemo.Get()
		filter := c.auditFilter.Get()
		q := strings.ToLower(strings.TrimSpace(c.auditSearch.Get()))
		order := c.auditSort.Get()

		out := make([]wd.AuditEntry, 0, len(audits))
		for _, a := range audits {
			switch filter {
			case "overwrite":
				if a.Tool != "docs_overwrite_file" && a.Tool != "rollback_snapshot" {
					continue
				}
			case "read":
				if a.Tool != "docs_read" && a.Tool != "docs_search" && a.Tool != "docs_list_tree" && a.Tool != "docs_list_workspaces" && a.Tool != "docs_get_outline" {
					continue
				}
			case "denied":
				if a.Status != "denied" && a.Status != "error" {
					continue
				}
			}
			if q != "" &&
				!strings.Contains(strings.ToLower(a.TargetDisplay), q) &&
				!strings.Contains(strings.ToLower(a.ClientName), q) &&
				!strings.Contains(strings.ToLower(a.Tool), q) &&
				!strings.Contains(strings.ToLower(a.Detail), q) {
				continue
			}
			out = append(out, a)
		}

		if order.Column != "" {
			sort.SliceStable(out, func(i, j int) bool {
				a, b := out[i], out[j]
				var less bool
				switch order.Column {
				case "time":
					less = a.Timestamp < b.Timestamp
				case "client":
					less = strings.ToLower(a.ClientName) < strings.ToLower(b.ClientName)
				case "tool":
					less = a.Tool < b.Tool
				case "target":
					less = strings.ToLower(a.TargetDisplay) < strings.ToLower(b.TargetDisplay)
				default:
					return false
				}
				if order.Descending {
					return !less
				}
				return less
			})
		}
		return out
	}, nil)

	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(pal.canvas), s.BorderWidth(0, 1, 0, 0), s.BorderColor(pal.border),
	).Children(func() {
		// Sticky filter bar
		ui.Row().Style(
			s.Height(48), s.Padding(0, 16), s.Gap(6), s.Align(s.Center),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true),
		).Children(func() {
			chipPillText(func() string {
				return fmt.Sprintf("全部 (%d)", len(auditsMemo.Get()))
			}, func() bool { return c.auditFilter.Get() == "all" }, func() { c.auditFilter.Set("all") })
			chipPill("文件覆盖", func() bool { return c.auditFilter.Get() == "overwrite" }, func() { c.auditFilter.Set("overwrite") })
			chipPill("读取检索", func() bool { return c.auditFilter.Get() == "read" }, func() { c.auditFilter.Set("read") })
			chipPill("已拦截", func() bool { return c.auditFilter.Get() == "denied" }, func() { c.auditFilter.Set("denied") })
			ui.Box().Style(s.Grow(1), s.MinWidth(8))
			ui.SearchField(c.auditSearch).Placeholder("过滤文件名 / 客户端 / 工具…").Style(s.Width(200), s.Height(26))
		})

		// Virtualized Sortable Audit Table
		hasAudits := ui.NewMemo(func() bool { return len(filteredAuditsMemo.Get()) > 0 })
		ui.Show(hasAudits, func() {
			cols := []ui.TableColumn{
				{Title: "时间", ID: "time", Width: 76, Sortable: true},
				{Title: "客户端", ID: "client", Width: 96, Sortable: true},
				{Title: "工具", ID: "tool", Width: 146, Sortable: true},
				{Title: "对象与明细", ID: "target", MinWidth: 160, Sortable: true},
				{Title: "结果 / 操作", ID: "ops", Width: 112, Fixed: true, Align: s.End},
			}
			ui.Table(filteredAuditsMemo, func(a wd.AuditEntry) string { return a.ID }, cols, func(a wd.AuditEntry, col int) {
				isDenied := a.Status == "denied" || a.Status == "error"
				isOverwrite := a.Tool == "docs_overwrite_file"
				switch col {
				case 0:
					ui.Text(formatAuditTime(a.Timestamp)).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
				case 1:
					ui.Row().Style(s.Height(19), s.Padding(0, 6), s.Radius(4), s.Background(pal.subtle), s.Align(s.Center)).Children(func() {
						ui.Text(a.ClientName).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.inkSecondary), s.NoWrap(true), s.Ellipsis("…"))
					})
				case 2:
					tBg, tFg := pal.subtle, pal.inkPrimary
					if isDenied {
						tBg, tFg = pal.crimsonBg, pal.crimson
					} else if isOverwrite {
						tBg, tFg = pal.accentBg, pal.accentText
					}
					ui.Row().Style(s.Height(19), s.Padding(0, 6), s.Radius(4), s.Background(tBg), s.Align(s.Center)).Children(func() {
						ui.Text(a.Tool).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(tFg), s.NoWrap(true))
					})
				case 3:
					detailColor := pal.inkSecondary
					if isDenied {
						detailColor = pal.crimson
					}
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
						ui.Text(a.TargetDisplay).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true), s.Ellipsis("…"))
						if a.Detail != "" {
							ui.Text(a.Detail).Style(s.FontSize(11), s.TextColor(detailColor), s.NoWrap(true), s.Ellipsis("…"))
						}
					})
				case 4:
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Justify(s.End)).Children(func() {
						if isOverwrite && a.SnapshotID != "" {
							ui.Row().Style(
								s.Height(22), s.Padding(0, 8), s.Radius(4),
								s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
								s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
								s.Hover(s.Background(pal.accentBg), s.BorderColor(pal.accentBorder)),
							).OnClick(func() {
								if _, err := c.deps.Service.RollbackSnapshot(a.SnapshotID); err != nil {
									c.showToast("回滚失败：" + err.Error())
								} else {
									c.showToast("已恢复覆盖前快照 #" + a.SnapshotID)
								}
							}).Children(func() {
								ui.Text("一键回滚").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.accentText), s.NoWrap(true))
							})
						} else if a.RedactedCount > 0 {
							ui.Text(fmt.Sprintf("脱敏 %d", a.RedactedCount)).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.amber), s.NoWrap(true))
						} else if a.RestoredCount > 0 {
							ui.Text(fmt.Sprintf("还原 %d", a.RestoredCount)).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.accentText), s.NoWrap(true))
						}
					})
				}
			}).
				Sort(c.auditSort).
				Select(c.selectedAuditID).
				RowHeight(46).
				RowLabel(func(a wd.AuditEntry) string { return a.TargetDisplay }).
				Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0))
		}, func() {
			ui.Column().Style(s.Padding(56, 20), s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Grow(1), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Icon(lucide.ScrollText()).Style(s.Width(28), s.Height(28), s.TextColor(pal.borderStrong))
				ui.Text("暂无匹配的 MCP 审计记录").Style(s.FontSize(13), s.TextColor(pal.inkSecondary))
				ui.Text("AI 客户端发起读取、脱敏或覆盖调用后，所有审计轨迹都将实时记录在此。").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
			})
		})
	})
}

func buildSnapshotDiffState(snap wd.OverwriteSnapshot, split bool) *editor.DiffState {
	var oldLines, newLines []string
	for _, line := range strings.Split(snap.DiffPreview, "\n") {
		switch {
		case strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "@@"):
			continue
		case strings.HasPrefix(line, "-"):
			oldLines = append(oldLines, strings.TrimPrefix(line, "-"))
		case strings.HasPrefix(line, "+"):
			newLines = append(newLines, strings.TrimPrefix(line, "+"))
		case strings.HasPrefix(line, " "):
			txt := strings.TrimPrefix(line, " ")
			oldLines = append(oldLines, txt)
			newLines = append(newLines, txt)
		default:
			if line != "" {
				oldLines = append(oldLines, line)
				newLines = append(newLines, line)
			}
		}
	}
	oldBuf := editor.NewBuffer(strings.Join(oldLines, "\n"))
	newBuf := editor.NewBuffer(strings.Join(newLines, "\n"))
	if lang := syntax.LanguageFor(snap.FileName); lang != nil {
		oldBuf.SetLanguage(lang)
		newBuf.SetLanguage(lang)
	}
	layout := editor.DiffUnified
	if split {
		layout = editor.DiffSplit
	}
	return &editor.DiffState{
		Old:             oldBuf,
		New:             newBuf,
		Layout:          layout,
		Indicators:      editor.DiffBars,
		Inline:          editor.DiffInlineWordAlt,
		Wrap:            true,
		ExpandUnchanged: true,
		Font:            editor.Font{Family: mygoui.MonoFont, Size: 11.5},
		LineHeight:      1.5,
	}
}

func (c *controller) renderSnapshotInspectorPane(auditsMemo *ui.Memo[[]wd.AuditEntry]) {
	diffSplitMode := ui.NewSignal(false)

	activeSnapMemo := ui.NewMemoFunc(func() *wd.OverwriteSnapshot {
		audits := auditsMemo.Get()
		selID := c.selectedAuditID.Get()
		if selID != "" {
			for _, a := range audits {
				if a.ID == selID && a.SnapshotID != "" {
					if snap, ok := c.deps.Service.GetSnapshot(a.SnapshotID); ok {
						return &snap
					}
					break
				}
			}
		}
		if allSnaps := c.deps.Service.SnapshotsForDoc(""); len(allSnaps) > 0 {
			cp := allSnaps[0]
			return &cp
		}
		return nil
	}, nil)

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.listBg)).Children(func() {
		ui.Row().Style(
			s.Height(48), s.Padding(0, 18), s.Gap(7), s.Align(s.Center),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.AlignSelf(s.Stretch), s.NoShrink(true),
		).Children(func() {
			ui.Icon(lucide.History()).Style(s.Width(14), s.Height(14), s.TextColor(pal.inkPrimary))
			ui.Text("整文件覆盖回执与差异对比").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1))
			chipPill("统一视图", func() bool { return !diffSplitMode.Get() }, func() { diffSplitMode.Set(false) })
			chipPill("左右对比", func() bool { return diffSplitMode.Get() }, func() { diffSplitMode.Set(true) })
		})

		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(14, 18, 16, 18), s.Gap(12), s.AlignSelf(s.Stretch)).Children(func() {
			ui.DynamicOn(func() string {
				sn := activeSnapMemo.Get()
				if sn == nil {
					return ""
				}
				return fmt.Sprintf("%s|%t", sn.ID, diffSplitMode.Get())
			}, func(key string) {
				if key == "" {
					ui.Column().Style(
						s.Grow(1), s.Padding(28, 20), s.Gap(10), s.Radius(10),
						s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
						s.Align(s.Center), s.Justify(s.Center), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Icon(lucide.FileDiff()).Style(s.Width(28), s.Height(28), s.TextColor(pal.borderStrong))
						ui.Text("暂无整文件覆盖快照").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(pal.inkSecondary))
						ui.Text("当 AI 调用 docs_overwrite_file 覆盖文档时，Fancun 会自动还原明文并在此保留覆盖前快照与逐行差异，支持随时一键回滚。").
							Style(s.FontSize(12), s.TextColor(pal.inkMuted), s.MaxWidth(340))
					})
					return
				}

				snap := *activeSnapMemo.Peek()
				ui.Column().Style(
					s.Grow(1), s.MinHeight(0), s.Padding(14, 16), s.Gap(10), s.Radius(10),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
					s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
					s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
						ui.Text(snap.FileName).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
						ui.Row().Style(s.Height(20), s.Padding(0, 7), s.Radius(4), s.Background(pal.subtle), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							ui.Text("#"+snap.ID).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
						})
					})

					ui.Column().Style(
						s.Padding(10, 12), s.Gap(4), s.Radius(7),
						s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border),
						s.AlignSelf(s.Stretch), s.NoShrink(true),
					).Children(func() {
						ui.Text(fmt.Sprintf("① %s 上传完整脱敏文件（%s → %s）", snap.ClientName, wd.FormatBytes(snap.BeforeBytes), wd.FormatBytes(snap.AfterBytes))).
							Style(s.FontSize(12), s.TextColor(pal.inkPrimary))
						step2 := fmt.Sprintf("② 全局词典自动还原 %d 处真实明文", snap.RestoredTokens)
						if snap.BlockedSecrets > 0 {
							step2 += fmt.Sprintf("（拦截 %d 处高危密钥）", snap.BlockedSecrets)
						}
						ui.Text(step2).Style(s.FontSize(12), s.TextColor(pal.accentText))
						ui.Text(fmt.Sprintf("③ 原文件已备份至快照 #%s 并原子覆盖（+%d / -%d 行）", snap.ID, snap.AddedLines, snap.RemovedLines)).
							Style(s.FontSize(12), s.TextColor(pal.inkSecondary))
					})

					// Native GPU editor.DiffView!
					if strings.TrimSpace(snap.DiffPreview) == "" {
						ui.Column().Style(
							s.Grow(1), s.MinHeight(0), s.Radius(7),
							s.BorderWidth(1), s.BorderColor(pal.border), s.Background(pal.canvas),
							s.Padding(12, 14), s.AlignSelf(s.Stretch),
						).Children(func() {
							ui.Text("二进制文件或无文本行变化（已保存完整原始字节备份）。").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
						})
					} else {
						diffState := buildSnapshotDiffState(snap, diffSplitMode.Peek())
						ui.Box().Style(
							s.Grow(1), s.MinHeight(0), s.Radius(7),
							s.BorderWidth(1), s.BorderColor(pal.border), s.Overflow(s.Clip), s.AlignSelf(s.Stretch),
						).Children(func() {
							editor.DiffView(diffState).Style(s.Width(s.Fill), s.Height(s.Fill))
						})
					}

					ui.Row().Style(s.Gap(8), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
						wdButton("恢复覆盖前快照", true, func() {
							if _, err := c.deps.Service.RollbackSnapshot(snap.ID); err != nil {
								c.showToast("回滚失败：" + err.Error())
							} else {
								c.showToast("已恢复覆盖前快照 #" + snap.ID)
							}
						})
						wdButton("打开当前文件", false, func() {
							if doc, ok := c.deps.Service.GetDocument(snap.DocID); ok {
								c.openDocumentPrimary(doc)
							} else {
								c.showToast("目标文档不在当前索引中")
							}
						})
					})
				})
			})
		})
	})
}

// -----------------------------------------------------------------------------
// Tab: 网络与安全 (Policy, Network, Overwrite, Snapshots & Dir Access Boundaries)
// -----------------------------------------------------------------------------

func (c *controller) renderMCPPolicyTab(summaryMemo *ui.Memo[settingsSummaryState]) {
	if c.mcpPortDraft.Peek() == "" {
		cfg := summaryMemo.Peek().mcpCfg
		c.post(func() {
			if c.mcpPortDraft.Peek() == "" {
				c.mcpPortDraft.Set(strconv.Itoa(cfg.Port))
				c.mcpSnapDraft.Set(strconv.Itoa(cfg.SnapshotKeep))
			}
		})
	}

	policiesMemo := ui.NewMemoFunc(func() []wd.DirPolicy {
		_ = c.svcRev.Get()
		return c.deps.Service.DirPolicies()
	}, nil)

	wsNameMapMemo := ui.NewMemoFunc(func() map[string]string {
		_ = c.svcRev.Get()
		wsList := c.deps.Service.Workspaces()
		m := make(map[string]string, len(wsList))
		for _, ws := range wsList {
			m[ws.ID] = ws.Name
		}
		return m
	}, nil)

	ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(pal.listBg)).Children(func() {
		ui.Column().Style(s.Padding(22, 28, 28, 28), s.Gap(18), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Column().Style(s.Gap(3), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Text("网络与安全").Style(s.FontSize(19), s.FontWeight(s.Bold), s.TextColor(pal.inkPrimary))
				ui.Text("统一管理 MCP 网络监听范围、整文件覆盖写入权限、快照留存策略与目录隔离边界").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
			})

			// Card 1: Network & Service Parameters
			ui.Column().Style(
				s.Padding(18, 20), s.Gap(12), s.Radius(10),
				s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
				s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Row().Style(s.Height(28), s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Icon(lucide.Globe()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
					ui.Text("网络与服务边界").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
				})

				ui.Row().Style(
					s.Padding(10, 0, 0, 0), s.Gap(12), s.Align(s.Center),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text("允许局域网设备连接 (LAN)").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary))
						ui.Text(func() string {
							sm := summaryMemo.Get()
							if sm.mcpCfg.AllowLAN {
								return fmt.Sprintf("已监听 %s · 需携带 Bearer Token · 脱敏与隔离规则同等生效", sm.mcpStatus.ListenAddr)
							}
							return "仅本机 127.0.0.1 可访问 · 开启后监听 0.0.0.0 并强制 Bearer Token 鉴权"
						}).Style(s.FontSize(11), s.TextColor(pal.inkMuted))
					})
					if runtime.GOOS == "windows" {
						ui.Show(func() bool { return summaryMemo.Get().mcpCfg.AllowLAN }, func() {
							wdButton("放行防火墙", false, func() {
								port := summaryMemo.Peek().mcpCfg.Port
								go func() {
									err := c.deps.Service.ConfigureMCPFirewall()
									c.post(func() {
										if err != nil {
											c.showToast("防火墙配置失败：" + err.Error())
										} else {
											c.showToast(fmt.Sprintf("已为端口 %d 放行局域网入站连接", port))
										}
									})
								}()
							}, s.Height(26))
						})
					}
					wdToggle(func() bool { return summaryMemo.Get().mcpCfg.AllowLAN }, nil, func() {
						next := summaryMemo.Peek().mcpCfg
						next.AllowLAN = !next.AllowLAN
						_ = c.deps.Service.UpdateMCPConfig(next)
						if next.AllowLAN {
							if runtime.GOOS == "windows" {
								c.showToast("已开启局域网 MCP 连接（若其他设备无法访问请点击“放行防火墙”）")
							} else {
								c.showToast("已开启局域网 MCP 连接（若系统防火墙拦截请在系统设置中允许入站）")
							}
						} else {
							c.showToast("已切回仅本机 127.0.0.1 监听模式")
						}
					})
				})

				ui.Row().Style(
					s.Padding(10, 0, 0, 0), s.Gap(10), s.Align(s.Center), s.Wrap(true),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(2)).Children(func() {
						ui.Text("监听端口与快照保留份数").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary))
						ui.Text(func() string {
							sm := summaryMemo.Get()
							return fmt.Sprintf("当前监听 %s · 每份文档保留最近 %d 份覆盖前快照", sm.mcpStatus.ListenAddr, sm.mcpCfg.SnapshotKeep)
						}).Style(s.FontSize(11), s.TextColor(pal.inkMuted))
					})
					ui.Text("端口").Style(s.FontSize(12), s.TextColor(pal.inkSecondary))
					ui.TextInput(c.mcpPortDraft).Style(s.Width(80), s.Height(26))
					ui.Text("快照份数").Style(s.FontSize(12), s.TextColor(pal.inkSecondary))
					ui.TextInput(c.mcpSnapDraft).Style(s.Width(64), s.Height(26))
					wdButton("应用", true, func() {
						port, err1 := strconv.Atoi(strings.TrimSpace(c.mcpPortDraft.Peek()))
						keep, err2 := strconv.Atoi(strings.TrimSpace(c.mcpSnapDraft.Peek()))
						if err1 != nil || port < 1024 || port > 65535 {
							c.showToast("端口范围需在 1024 ~ 65535 之间")
						} else if err2 != nil || keep < 1 || keep > 200 {
							c.showToast("快照保留份数需在 1 ~ 200 之间")
						} else {
							next := summaryMemo.Peek().mcpCfg
							next.Port = port
							next.SnapshotKeep = keep
							_ = c.deps.Service.UpdateMCPConfig(next)
							c.showToast(fmt.Sprintf("已更新 MCP 端口 %d / 快照保留 %d 份", port, keep))
						}
					}, s.Height(26))
				})
			})

			// Card 2: Write & Snapshot Protection
			ui.Column().Style(
				s.Padding(18, 20), s.Gap(12), s.Radius(10),
				s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
				s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Row().Style(s.Height(28), s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Icon(lucide.ShieldCheck()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
					ui.Text("写入与快照保护").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
					ui.Row().Style(s.Height(21), s.Padding(0, 8), s.Radius(4), s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder), s.Align(s.Center)).Children(func() {
						ui.Text("整文件传输覆盖模式").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.accentText), s.NoWrap(true))
					})
				})

				ui.Row().Style(
					s.Padding(10, 0, 0, 0), s.Gap(12), s.Align(s.Center),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text("允许 Agent 整文件覆盖写入").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary))
						ui.Text("开启后 AI 传回完整脱敏文件，Fancun 本地自动还原可逆令牌并原子写盘；关闭后仅允许只读与检索").Style(s.FontSize(11), s.TextColor(pal.inkMuted))
					})
					wdToggle(func() bool { return summaryMemo.Get().mcpCfg.AllowOverwrite }, nil, func() {
						next := summaryMemo.Peek().mcpCfg
						next.AllowOverwrite = !next.AllowOverwrite
						_ = c.deps.Service.UpdateMCPConfig(next)
						if next.AllowOverwrite {
							c.showToast("已开启 Agent 整文件覆盖权限")
						} else {
							c.showToast("已切换为全局只读保护模式")
						}
					})
				})

				ui.Row().Style(
					s.Padding(10, 0, 0, 0), s.Gap(12), s.Align(s.Center),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text("覆盖前强制留存本地快照").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary))
						ui.Text("快照独立存放在应用数据目录，不污染工作区文件夹，任何时候均可一键回滚").Style(s.FontSize(11), s.TextColor(pal.inkMuted))
					})
					wdToggle(func() bool { return true }, func() bool { return true }, nil)
				})
			})

			// Card 3: Directory Access Boundaries
			ui.Column().Style(
				s.Padding(18, 20), s.Gap(12), s.Radius(10),
				s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
				s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Row().Style(s.Height(28), s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Icon(lucide.FolderLock()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
					ui.Text(func() string {
						return fmt.Sprintf("目录访问边界 (%d)", len(policiesMemo.Get()))
					}).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
					wdButton("+ 添加目录规则", false, func() {
						c.addPolicyOpen.Set(!c.addPolicyOpen.Peek())
					}, s.Height(26))
				})
				ui.Text("点击任意目录的权限徽章可在「读写 · 脱敏 / 只读 · 脱敏 / 禁止 AI 访问」间循环切换，也可在文档台目录树右键快速设置。").
					Style(s.FontSize(12), s.TextColor(pal.inkMuted))

				ui.Show(c.addPolicyOpen, func() {
					ui.Column().Style(
						s.Padding(12, 14), s.Gap(10), s.Radius(8),
						s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Wrap(true), s.AlignSelf(s.Stretch)).Children(func() {
							ui.TextInput(c.addPolicyRel).
								Placeholder("相对目录路径（如 04_合同报价 或 09_账号与凭证）").
								Style(s.Grow(1), s.MinWidth(240), s.Height(26))
							for _, acc := range []struct {
								v wd.DirAccess
								l string
							}{
								{wd.AccessDeny, "禁止访问"},
								{wd.AccessReadOnly, "只读 · 脱敏"},
								{wd.AccessReadWrite, "读写 · 脱敏"},
							} {
								acc := acc
								chipPill(acc.l, func() bool { return c.addPolicyAccess.Get() == acc.v }, func() {
									c.addPolicyAccess.Set(acc.v)
								})
							}
						})
						ui.Row().Style(s.Gap(8), s.Justify(s.End), s.AlignSelf(s.Stretch)).Children(func() {
							wdButton("取消", false, func() { c.addPolicyOpen.Set(false) }, s.Height(26))
							wdButton("保存规则", true, func() {
								wsID := c.activeWorkspaceID.Peek()
								if wsID == "" {
									if wsList := c.deps.Service.Workspaces(); len(wsList) > 0 {
										wsID = wsList[0].ID
									}
								}
								if wsID == "" {
									c.showToast("请先挂载至少一个工作区")
								} else if _, err := c.deps.Service.SetDirPolicy(wsID, c.addPolicyRel.Peek(), c.addPolicyAccess.Peek()); err != nil {
									c.showToast(err.Error())
								} else {
									c.addPolicyRel.Set("")
									c.addPolicyOpen.Set(false)
									c.showToast("已保存目录访问规则")
								}
							}, s.Height(26))
						})
					})
				})

				hasPolicies := ui.NewMemo(func() bool { return len(policiesMemo.Get()) > 0 })
				ui.Show(hasPolicies, func() {
					ui.For(policiesMemo, func(p wd.DirPolicy) string { return p.ID }, func(pol wd.DirPolicy) {
						badgeLbl, badgeFg, badgeBg, badgeBd := dirAccessStyle(pol.Access)
						ui.Row().Style(
							s.Padding(9, 12), s.Gap(10), s.Radius(7),
							s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border),
							s.Align(s.Center), s.AlignSelf(s.Stretch),
						).Children(func() {
							ui.Icon(lucide.Folder()).Style(s.Width(14), s.Height(14), s.TextColor(pal.inkSecondary), s.NoShrink(true))
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Text(pol.RelPath).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true), s.Ellipsis("…"))
								ui.Text(func() string {
									if name := wsNameMapMemo.Get()[pol.WorkspaceID]; name != "" {
										return name
									}
									return pol.WorkspaceID
								}).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
							})
							ui.Row().Style(
								s.Height(24), s.Padding(0, 9), s.Radius(5),
								s.Background(badgeBg), s.BorderWidth(1), s.BorderColor(badgeBd),
								s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
							).OnClick(func() {
								nextAcc := wd.AccessReadOnly
								if pol.Access == wd.AccessReadOnly {
									nextAcc = wd.AccessDeny
								} else if pol.Access == wd.AccessDeny {
									nextAcc = wd.AccessReadWrite
								}
								_, _ = c.deps.Service.SetDirPolicy(pol.WorkspaceID, pol.RelPath, nextAcc)
							}).Children(func() {
								ui.Text(badgeLbl).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(badgeFg), s.NoWrap(true))
							})
							ui.ButtonBase().Tooltip("移除目录规则").Style(
								s.Width(24), s.Height(24), s.Radius(5),
								s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
								s.Hover(s.Background(pal.crimsonBg)),
							).OnClick(func() {
								_ = c.deps.Service.DeleteDirPolicy(pol.ID)
								c.showToast("已移除目录规则")
							}).Children(func() {
								ui.Icon(lucide.Trash2()).Style(s.Width(13), s.Height(13), s.TextColor(pal.inkMuted))
							})
						})
					})
				}, func() {
					ui.Row().Style(
						s.Padding(12, 14), s.Radius(7),
						s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border),
						s.Align(s.Center), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Text("当前所有已挂载目录默认采用「读写 · 脱敏」策略，暂无单独隔离目录。").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
					})
				})
			})
		})
	})
}

func (c *controller) exportAstrorderPluginZIPDialog() {
	if c.deps.Service == nil {
		return
	}
	defPath := wd.AstrorderPluginZIPFilename
	if dir, err := c.deps.Service.EnsureAstrorderPluginMaterialized(); err == nil && dir != "" {
		defPath = filepath.Join(filepath.Dir(dir), wd.AstrorderPluginZIPFilename)
	}
	win := c.currentWindow()
	go func() {
		dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      win,
			Title:       "导出星序外部插件包（不含明文 Token）",
			DefaultPath: defPath,
			Filters: []mygo.FileFilter{
				{Name: "星序插件包 (*.zip)", Extensions: []string{"zip"}},
			},
		})
		if err != nil || strings.TrimSpace(dest) == "" {
			return
		}
		if err := c.deps.Service.ExportAstrorderPluginZIP(dest); err != nil {
			c.showToast("导出插件包失败：" + err.Error())
			return
		}
		c.showToast("已导出星序插件包：" + filepath.Base(dest))
	}()
}

func (c *controller) renderCopyableMonoRow(label string, value func() string, toast string) {
	ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
		ui.Text(label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.inkMuted), s.Width(44), s.NoShrink(true))
		ui.Row().Style(
			s.Height(28), s.Padding(0, 8), s.Radius(5),
			s.Background(pal.subtle), s.BorderWidth(1), s.BorderColor(pal.border),
			s.Align(s.Center), s.Grow(1), s.MinWidth(0),
		).Children(func() {
			ui.Text(value).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkPrimary), s.NoWrap(true), s.Ellipsis("…"))
		})
		ui.ButtonBase().Tooltip("复制").Style(
			s.Width(28), s.Height(28), s.Radius(5),
			s.BorderWidth(1), s.BorderColor(pal.border), s.Background(pal.canvas),
			s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
			s.Hover(s.Background(pal.subtle)),
		).OnClick(func() {
			c.copyText(ui.Untrack(value), toast)
		}).Children(func() {
			ui.Icon(lucide.Copy()).Style(s.Width(12), s.Height(12), s.TextColor(pal.inkSecondary))
		})
	})
}

func (c *controller) renderAgentIntegrationCard(ag wd.AgentIntegrationStatus) {
	borderCol := pal.border
	bgCol := pal.listBg
	if ag.MCPInstalled && ag.MCPUpToDate && ag.SkillInstalled {
		borderCol = pal.accentBorder
		bgCol = pal.canvas
	} else if ag.Detected {
		bgCol = pal.canvas
	}

	ui.Column().Style(
		s.Grow(1), s.MinWidth(0), s.AlignSelf(s.Stretch),
		s.Padding(11, 13), s.Gap(8), s.Radius(8),
		s.Background(bgCol), s.BorderWidth(1), s.BorderColor(borderCol), s.Justify(s.SpaceBetween),
	).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			dotCol := pal.inkMuted
			if ag.MCPInstalled && ag.MCPUpToDate && ag.SkillInstalled {
				dotCol = pal.statusDot
			} else if ag.Detected {
				dotCol = pal.accent
			}
			ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(dotCol), s.NoShrink(true))
			ui.Text(ag.Name).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
			ui.Text(ag.Vendor).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))

			regBg, regFg := pal.subtle, pal.inkSecondary
			if ag.Region == "domestic" {
				regBg, regFg = pal.accentBg, pal.accentText
			}
			ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(4), s.Background(regBg), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(ag.RegionLabel).Style(s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(regFg), s.NoWrap(true))
			})
			if ag.Detected {
				ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(4), s.Background(pal.emeraldBg), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Text("已检测").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.statusDot), s.NoWrap(true))
				})
			}
		})

		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			statusText := "未接入 · 点击即可写入配置与 Skill"
			statusColor := pal.inkMuted
			btnLabel := "一键安装"
			btnPrimary := ag.Detected
			switch {
			case ag.MCPInstalled && ag.MCPUpToDate && ag.SkillInstalled:
				statusText = "MCP ✓ · Skill ✓（已同步最新凭证）"
				statusColor = pal.statusDot
				btnLabel = "重新同步"
				btnPrimary = false
			case ag.MCPInstalled && !ag.MCPUpToDate:
				statusText = "MCP 凭证已变更 · 建议点击更新"
				statusColor = pal.amber
				btnLabel = "更新配置"
				btnPrimary = true
			case ag.MCPInstalled && !ag.SkillInstalled:
				statusText = "MCP ✓ · 缺少 Skill"
				statusColor = pal.amber
				btnLabel = "补齐 Skill"
				btnPrimary = true
			case !ag.MCPInstalled && ag.SkillInstalled:
				statusText = "Skill ✓ · 未写入 MCP"
				statusColor = pal.amber
				btnLabel = "补齐 MCP"
				btnPrimary = true
			}
			ui.Text(statusText).Style(s.FontSize(11), s.TextColor(statusColor), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))

			wdButton(btnLabel, btnPrimary, func() {
				if _, err := c.deps.Service.InstallAgentIntegration(ag.ID); err != nil {
					c.showToast(fmt.Sprintf("%s 接入失败：%s", ag.Name, err.Error()))
				} else {
					c.refreshMCPAgents()
					c.showToast(fmt.Sprintf("已为 %s 自动安装 MCP 与 Skill（重启 Agent 后生效）", ag.Name))
				}
			}, s.Height(24))
			if ag.MCPInstalled || ag.SkillInstalled {
				wdButton("移除", false, func() {
					if _, err := c.deps.Service.UninstallAgentIntegration(ag.ID); err != nil {
						c.showToast(fmt.Sprintf("移除 %s 失败：%s", ag.Name, err.Error()))
					} else {
						c.refreshMCPAgents()
						c.showToast(fmt.Sprintf("已移除 %s 的工作文档 MCP 与 Skill", ag.Name))
					}
				}, s.Height(24))
			}
		})
	})
}

func maskSecretToken(tok string) string {
	if len(tok) <= 12 {
		return "••••••••••••"
	}
	return tok[:9] + "••••••••••••" + tok[len(tok)-4:]
}

func formatAuditTime(unix int64) string {
	if unix <= 0 {
		return "--:--:--"
	}
	return time.Unix(unix, 0).Format("15:04:05")
}
